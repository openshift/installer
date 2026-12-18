/*
Copyright 2018 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package scope

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"sort"
	"strconv"
	"strings"

	asonetworkv1api20201101 "github.com/Azure/azure-service-operator/v2/api/network/v1api20201101"
	asonetworkv1api20220701 "github.com/Azure/azure-service-operator/v2/api/network/v1api20220701"
	asoresourcesv1 "github.com/Azure/azure-service-operator/v2/api/resources/v1api20200601"
	"github.com/pkg/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/net"
	"k8s.io/utils/ptr"
	clusterv1beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	v1beta1conditions "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/conditions"
	v1beta1patch "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/patch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	infrav1 "sigs.k8s.io/cluster-api-provider-azure/api/v1beta1"
	"sigs.k8s.io/cluster-api-provider-azure/azure"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/bastionhosts"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/groups"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/loadbalancers"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/natgateways"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/privatedns"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/privateendpoints"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/privatelinks"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/publicips"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/routetables"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/securitygroups"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/subnets"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/virtualnetworks"
	"sigs.k8s.io/cluster-api-provider-azure/azure/services/vnetpeerings"
	"sigs.k8s.io/cluster-api-provider-azure/feature"
	apiinternal "sigs.k8s.io/cluster-api-provider-azure/internal/api/v1beta1"
	"sigs.k8s.io/cluster-api-provider-azure/util/futures"
	"sigs.k8s.io/cluster-api-provider-azure/util/tele"
)

// ClusterScopeParams defines the input parameters used to create a new Scope.
type ClusterScopeParams struct {
	AzureClients
	Client          client.Client
	Cluster         *clusterv1.Cluster
	AzureCluster    *infrav1.AzureCluster
	Cache           *ClusterCache
	Timeouts        azure.AsyncReconciler
	CredentialCache azure.CredentialCache
}

// NewClusterScope creates a new Scope from the supplied parameters.
// This is meant to be called for each reconcile iteration.
func NewClusterScope(ctx context.Context, params ClusterScopeParams) (*ClusterScope, error) {
	ctx, _, done := tele.StartSpanWithLogger(ctx, "azure.clusterScope.NewClusterScope")
	defer done()

	if params.Cluster == nil {
		return nil, errors.New("failed to generate new scope from nil Cluster")
	}
	if params.AzureCluster == nil {
		return nil, errors.New("failed to generate new scope from nil AzureCluster")
	}

	credentialsProvider, err := NewAzureCredentialsProvider(ctx, params.CredentialCache, params.Client, params.AzureCluster.Spec.IdentityRef, params.AzureCluster.Namespace)
	if err != nil {
		return nil, errors.Wrap(err, "failed to init credentials provider")
	}
	err = params.AzureClients.setCredentialsWithProvider(ctx, params.AzureCluster.Spec.SubscriptionID, params.AzureCluster.Spec.AzureEnvironment, credentialsProvider)
	if err != nil {
		return nil, errors.Wrap(err, "failed to configure azure settings and credentials for Identity")
	}

	if params.Cache == nil {
		params.Cache = &ClusterCache{}
	}

	helper, err := v1beta1patch.NewHelper(params.AzureCluster, params.Client)
	if err != nil {
		return nil, errors.Errorf("failed to init patch helper: %v", err)
	}

	return &ClusterScope{
		Client:          params.Client,
		AzureClients:    params.AzureClients,
		Cluster:         params.Cluster,
		AzureCluster:    params.AzureCluster,
		patchHelper:     helper,
		cache:           params.Cache,
		AsyncReconciler: params.Timeouts,
	}, nil
}

// ClusterScope defines the basic context for an actuator to operate upon.
type ClusterScope struct {
	Client      client.Client
	patchHelper *v1beta1patch.Helper
	cache       *ClusterCache

	AzureClients
	Cluster      *clusterv1.Cluster
	AzureCluster *infrav1.AzureCluster
	azure.AsyncReconciler
}

// ClusterCache stores ClusterCache data locally so we don't have to hit the API multiple times within the same reconcile loop.
type ClusterCache struct {
	isVnetManaged *bool
}

// BaseURI returns the Azure ResourceManagerEndpoint.
func (s *ClusterScope) BaseURI() string {
	return s.ResourceManagerEndpoint
}

// GetClient returns the controller-runtime client.
func (s *ClusterScope) GetClient() client.Client {
	return s.Client
}

// GetDeletionTimestamp returns the deletion timestamp of the Cluster.
func (s *ClusterScope) GetDeletionTimestamp() *metav1.Time {
	return s.Cluster.DeletionTimestamp
}

// ASOOwner implements aso.Scope.
func (s *ClusterScope) ASOOwner() client.Object {
	return s.AzureCluster
}

// PublicIPSpecs returns the public IP specs.
func (s *ClusterScope) PublicIPSpecs() []azure.ResourceSpecGetter {
	var publicIPSpecs []azure.ResourceSpecGetter

	// Public IP specs for control plane lb
	var controlPlaneOutboundIPSpecs []azure.ResourceSpecGetter
	if s.IsAPIServerPrivate() {
		// Public IP specs for control plane outbound lb
		if s.ControlPlaneOutboundLB() != nil {
			failureDomains := s.getPublicIPFailureDomains(s.ControlPlaneOutboundLB().AvailabilityZones)
			for _, ip := range s.ControlPlaneOutboundLB().FrontendIPs {
				controlPlaneOutboundIPSpecs = append(controlPlaneOutboundIPSpecs, &publicips.PublicIPSpec{
					Name:             ip.PublicIP.Name,
					ResourceGroup:    s.ResourceGroup(),
					ClusterName:      s.ClusterName(),
					DNSName:          "",    // Set to default value
					IsIPv6:           false, // Set to default value
					Location:         s.Location(),
					ExtendedLocation: s.ExtendedLocation(),
					FailureDomains:   failureDomains,
					AdditionalTags:   s.AdditionalTags(),
				})
			}
		}
	} else {
		if s.ControlPlaneEnabled() {
			failureDomains := s.getPublicIPFailureDomains(s.APIServerLB().AvailabilityZones)
			controlPlaneOutboundIPSpecs = []azure.ResourceSpecGetter{
				&publicips.PublicIPSpec{
					Name:             s.APIServerPublicIP().Name,
					ResourceGroup:    s.ResourceGroup(),
					DNSName:          s.APIServerPublicIP().DNSName,
					IsIPv6:           false, // Currently azure requires an IPv4 lb rule to enable IPv6
					ClusterName:      s.ClusterName(),
					Location:         s.Location(),
					ExtendedLocation: s.ExtendedLocation(),
					FailureDomains:   failureDomains,
					AdditionalTags:   s.AdditionalTags(),
					IPTags:           s.APIServerPublicIP().IPTags,
				},
			}
		}
	}
	publicIPSpecs = append(publicIPSpecs, controlPlaneOutboundIPSpecs...)

	// Public IP specs for node outbound lb
	if s.NodeOutboundLB() != nil {
		failureDomains := s.getPublicIPFailureDomains(s.NodeOutboundLB().AvailabilityZones)
		for _, ip := range s.NodeOutboundLB().FrontendIPs {
			publicIPSpecs = append(publicIPSpecs, &publicips.PublicIPSpec{
				Name:             ip.PublicIP.Name,
				ResourceGroup:    s.ResourceGroup(),
				ClusterName:      s.ClusterName(),
				DNSName:          "",    // Set to default value
				IsIPv6:           false, // Set to default value
				Location:         s.Location(),
				ExtendedLocation: s.ExtendedLocation(),
				FailureDomains:   failureDomains,
				AdditionalTags:   s.AdditionalTags(),
			})
		}
	}

	// Public IP specs for node NAT gateways
	var nodeNatGatewayIPSpecs []azure.ResourceSpecGetter
	for _, subnet := range s.NodeSubnets() {
		if subnet.IsNatGatewayEnabled() {
			nodeNatGatewayIPSpecs = append(nodeNatGatewayIPSpecs, &publicips.PublicIPSpec{
				Name:           subnet.NatGateway.NatGatewayIP.Name,
				ResourceGroup:  s.ResourceGroup(),
				DNSName:        subnet.NatGateway.NatGatewayIP.DNSName,
				IsIPv6:         false, // Public IP is IPv4 by default
				ClusterName:    s.ClusterName(),
				Location:       s.Location(),
				FailureDomains: s.FailureDomains(),
				AdditionalTags: s.AdditionalTags(),
				IPTags:         subnet.NatGateway.NatGatewayIP.IPTags,
			})
		}
		publicIPSpecs = append(publicIPSpecs, nodeNatGatewayIPSpecs...)
	}

	if azureBastion := s.AzureBastion(); azureBastion != nil {
		// public IP for Azure Bastion.
		azureBastionPublicIP := &publicips.PublicIPSpec{
			Name:           azureBastion.PublicIP.Name,
			ResourceGroup:  s.ResourceGroup(),
			DNSName:        azureBastion.PublicIP.DNSName,
			IsIPv6:         false, // Public IP is IPv4 by default
			ClusterName:    s.ClusterName(),
			Location:       s.Location(),
			FailureDomains: s.FailureDomains(),
			AdditionalTags: s.AdditionalTags(),
			IPTags:         azureBastion.PublicIP.IPTags,
		}
		publicIPSpecs = append(publicIPSpecs, azureBastionPublicIP)
	}

	return publicIPSpecs
}

// LBSpecs returns the load balancer specs.
func (s *ClusterScope) LBSpecs() []azure.ResourceSpecGetter {
	var specs []azure.ResourceSpecGetter
	if s.ControlPlaneEnabled() {
		frontendLB := &loadbalancers.LBSpec{
			// API Server LB
			Name:                  s.APIServerLB().Name,
			ResourceGroup:         s.ResourceGroup(),
			SubscriptionID:        s.SubscriptionID(),
			ClusterName:           s.ClusterName(),
			Location:              s.Location(),
			ExtendedLocation:      s.ExtendedLocation(),
			VNetName:              s.Vnet().Name,
			VNetResourceGroup:     s.Vnet().ResourceGroup,
			SubnetName:            s.ControlPlaneSubnet().Name,
			APIServerPort:         s.APIServerPort(),
			APIServerFrontendPort: s.APIServerFrontendPort(),
			Type:                  s.APIServerLB().Type,
			SKU:                   s.APIServerLB().SKU,
			Role:                  infrav1.APIServerRole,
			BackendPoolName:       s.APIServerLB().BackendPool.Name,
			IdleTimeoutInMinutes:  s.APIServerLB().IdleTimeoutInMinutes,
			AdditionalTags:        s.AdditionalTags(),
			AdditionalPorts:       s.AdditionalAPIServerLBPorts(),
			AvailabilityZones:     s.APIServerLB().AvailabilityZones,
		}

		if s.APIServerLB().FrontendIPs != nil {
			for _, frontendIP := range s.APIServerLB().FrontendIPs {
				// save the public IP for the frontend LB
				// or if the LB is of the type internal, save the only IP allowed for the frontend LB
				if frontendIP.PublicIP != nil || frontendLB.Type == infrav1.Internal {
					frontendLB.FrontendIPConfigs = []infrav1.FrontendIP{frontendIP}
					break
				}
			}
		}
		specs = append(specs, frontendLB)
	}

	if s.APIServerLB().Type != infrav1.Internal && feature.Gates.Enabled(feature.APIServerILB) {
		internalLB := &loadbalancers.LBSpec{
			Name:                  s.APIServerLB().Name + "-internal",
			ResourceGroup:         s.ResourceGroup(),
			SubscriptionID:        s.SubscriptionID(),
			ClusterName:           s.ClusterName(),
			Location:              s.Location(),
			ExtendedLocation:      s.ExtendedLocation(),
			VNetName:              s.Vnet().Name,
			VNetResourceGroup:     s.Vnet().ResourceGroup,
			SubnetName:            s.ControlPlaneSubnet().Name,
			APIServerPort:         s.APIServerPort(),
			APIServerFrontendPort: s.APIServerFrontendPort(),
			Type:                  infrav1.Internal,
			SKU:                   s.APIServerLB().SKU,
			Role:                  infrav1.APIServerRoleInternal,
			BackendPoolName:       s.APIServerLB().BackendPool.Name + "-internal",
			IdleTimeoutInMinutes:  s.APIServerLB().IdleTimeoutInMinutes,
			AdditionalTags:        s.AdditionalTags(),
			AdditionalPorts:       s.AdditionalAPIServerLBPorts(),
			AvailabilityZones:     s.APIServerLB().AvailabilityZones,
		}

		privateIPFound := false
		if s.APIServerLB().FrontendIPs != nil {
			for _, frontendIP := range s.APIServerLB().FrontendIPs {
				if frontendIP.PrivateIPAddress != "" {
					internalLB.FrontendIPConfigs = []infrav1.FrontendIP{frontendIP}
					privateIPFound = true
					break
				}
			}
		}

		if !privateIPFound {
			// If no private IP is found, use the default internal LB IP
			// useful for scenarios where the user has not specified a private IP and is upgrading from a version that did not support it
			// TODO: Update the underlying infra prekubeadm command with the new internal IP and trigger a reconcile. https://github.com/kubernetes-sigs/cluster-api-provider-azure/issues/5334
			internalLB.FrontendIPConfigs = []infrav1.FrontendIP{
				{
					Name: s.APIServerLB().Name + "-internal-ip",
					FrontendIPClass: infrav1.FrontendIPClass{
						PrivateIPAddress: apiinternal.DefaultInternalLBIPAddress,
					},
				},
			}
		}
		specs = append(specs, internalLB)
	}

	// Node outbound LB
	if s.NodeOutboundLB() != nil {
		specs = append(specs, &loadbalancers.LBSpec{
			Name:                 s.NodeOutboundLB().Name,
			ResourceGroup:        s.ResourceGroup(),
			SubscriptionID:       s.SubscriptionID(),
			ClusterName:          s.ClusterName(),
			Location:             s.Location(),
			ExtendedLocation:     s.ExtendedLocation(),
			VNetName:             s.Vnet().Name,
			VNetResourceGroup:    s.Vnet().ResourceGroup,
			FrontendIPConfigs:    s.NodeOutboundLB().FrontendIPs,
			Type:                 s.NodeOutboundLB().Type,
			SKU:                  s.NodeOutboundLB().SKU,
			BackendPoolName:      s.NodeOutboundLB().BackendPool.Name,
			IdleTimeoutInMinutes: s.NodeOutboundLB().IdleTimeoutInMinutes,
			Role:                 infrav1.NodeOutboundRole,
			AdditionalTags:       s.AdditionalTags(),
			AvailabilityZones:    s.NodeOutboundLB().AvailabilityZones,
		})
	}

	// Control Plane Outbound LB
	if s.ControlPlaneOutboundLB() != nil {
		specs = append(specs, &loadbalancers.LBSpec{
			Name:                 s.ControlPlaneOutboundLB().Name,
			ResourceGroup:        s.ResourceGroup(),
			SubscriptionID:       s.SubscriptionID(),
			ClusterName:          s.ClusterName(),
			Location:             s.Location(),
			ExtendedLocation:     s.ExtendedLocation(),
			VNetName:             s.Vnet().Name,
			VNetResourceGroup:    s.Vnet().ResourceGroup,
			FrontendIPConfigs:    s.ControlPlaneOutboundLB().FrontendIPs,
			Type:                 s.ControlPlaneOutboundLB().Type,
			SKU:                  s.ControlPlaneOutboundLB().SKU,
			BackendPoolName:      s.ControlPlaneOutboundLB().BackendPool.Name,
			IdleTimeoutInMinutes: s.ControlPlaneOutboundLB().IdleTimeoutInMinutes,
			Role:                 infrav1.ControlPlaneOutboundRole,
			AdditionalTags:       s.AdditionalTags(),
			AvailabilityZones:    s.ControlPlaneOutboundLB().AvailabilityZones,
		})
	}

	return specs
}

// RouteTableSpecs returns the subnet route tables.
func (s *ClusterScope) RouteTableSpecs() []azure.ResourceSpecGetter {
	var specs []azure.ResourceSpecGetter
	// Multiple subnets may reference the same route table (e.g. the control
	// plane and node subnets both share the node route table), so de-duplicate
	// by name to avoid reconciling the same route table more than once.
	seen := make(map[string]struct{})
	for _, subnet := range s.AzureCluster.Spec.NetworkSpec.Subnets {
		if subnet.RouteTable.Name != "" {
			if _, ok := seen[subnet.RouteTable.Name]; ok {
				continue
			}
			seen[subnet.RouteTable.Name] = struct{}{}
			specs = append(specs, &routetables.RouteTableSpec{
				Name:           subnet.RouteTable.Name,
				Location:       s.Location(),
				ResourceGroup:  s.Vnet().ResourceGroup,
				ClusterName:    s.ClusterName(),
				AdditionalTags: s.AdditionalTags(),
			})
		}
	}

	return specs
}

// NatGatewaySpecs returns the node NAT gateway.
func (s *ClusterScope) NatGatewaySpecs() []azure.ASOResourceSpecGetter[*asonetworkv1api20220701.NatGateway] {
	natGatewaySet := make(map[string]struct{})
	var natGateways []azure.ASOResourceSpecGetter[*asonetworkv1api20220701.NatGateway]

	// We ignore the control plane NAT gateway, as we will always use a LB to enable egress on the control plane.
	for _, subnet := range s.NodeSubnets() {
		if subnet.IsNatGatewayEnabled() {
			if _, ok := natGatewaySet[subnet.NatGateway.Name]; !ok {
				natGatewaySet[subnet.NatGateway.Name] = struct{}{} // empty struct to represent hash set
				natGateways = append(natGateways, &natgateways.NatGatewaySpec{
					Name:           subnet.NatGateway.Name,
					ResourceGroup:  s.ResourceGroup(),
					SubscriptionID: s.SubscriptionID(),
					Location:       s.Location(),
					ClusterName:    s.ClusterName(),
					Zones:          subnet.NatGateway.Zones,
					NatGatewayIP: infrav1.PublicIPSpec{
						Name: subnet.NatGateway.NatGatewayIP.Name,
					},
					AdditionalTags: s.AdditionalTags(),
					// We need to know if the VNet is managed to decide if this NAT Gateway was-managed or not.
					IsVnetManaged: s.IsVnetManaged(),
				})
			}
		}
	}

	return natGateways
}

// NSGSpecs returns the security group specs.
func (s *ClusterScope) NSGSpecs() []azure.ResourceSpecGetter {
	nsgspecs := make([]azure.ResourceSpecGetter, len(s.AzureCluster.Spec.NetworkSpec.Subnets))
	for i, subnet := range s.AzureCluster.Spec.NetworkSpec.Subnets {
		nsgspecs[i] = &securitygroups.NSGSpec{
			Name:                     subnet.SecurityGroup.Name,
			SecurityRules:            subnet.SecurityGroup.SecurityRules,
			ResourceGroup:            s.Vnet().ResourceGroup,
			Location:                 s.Location(),
			ClusterName:              s.ClusterName(),
			AdditionalTags:           s.AdditionalTags(),
			LastAppliedSecurityRules: s.getLastAppliedSecurityRules(subnet.SecurityGroup.Name),
		}
	}

	return nsgspecs
}

// SubnetSpecs returns the subnets specs.
func (s *ClusterScope) SubnetSpecs() []azure.ASOResourceSpecGetter[*asonetworkv1api20201101.VirtualNetworksSubnet] {
	numberOfSubnets := len(s.AzureCluster.Spec.NetworkSpec.Subnets)
	if s.IsAzureBastionEnabled() {
		numberOfSubnets++
	}

	ipConfigSubnetNames := make(map[string]struct{})
	if apiServerLB := s.AzureCluster.Spec.NetworkSpec.APIServerLB; apiServerLB != nil {
		for _, privateLink := range s.AzureCluster.Spec.NetworkSpec.APIServerLB.PrivateLinks {
			for _, ipConfig := range privateLink.NATIPConfigurations {
				ipConfigSubnetNames[ipConfig.Subnet] = struct{}{}
			}
		}
	}

	subnetSpecs := make([]azure.ASOResourceSpecGetter[*asonetworkv1api20201101.VirtualNetworksSubnet], 0, numberOfSubnets)
	for _, subnet := range s.AzureCluster.Spec.NetworkSpec.Subnets {
		subnetSpec := &subnets.SubnetSpec{
			Name:              subnet.Name,
			ResourceGroup:     s.ResourceGroup(),
			SubscriptionID:    s.SubscriptionID(),
			CIDRs:             subnet.CIDRBlocks,
			VNetName:          s.Vnet().Name,
			VNetResourceGroup: s.Vnet().ResourceGroup,
			IsVNetManaged:     s.IsVnetManaged(),
			RouteTableName:    subnet.RouteTable.Name,
			SecurityGroupName: subnet.SecurityGroup.Name,
			NatGatewayName:    subnet.NatGateway.Name,
			ServiceEndpoints:  subnet.ServiceEndpoints,
		}
		// Check if subnet is used for the private link NAT IP
		if _, ok := ipConfigSubnetNames[subnet.Name]; ok {
			subnetSpec.UsedForPrivateLinkNATIP = true
		}

		subnetSpecs = append(subnetSpecs, subnetSpec)
	}

	if s.IsAzureBastionEnabled() {
		azureBastionSubnet := s.AzureCluster.Spec.BastionSpec.AzureBastion.Subnet
		subnetSpecs = append(subnetSpecs, &subnets.SubnetSpec{
			Name:              azureBastionSubnet.Name,
			ResourceGroup:     s.ResourceGroup(),
			SubscriptionID:    s.SubscriptionID(),
			CIDRs:             azureBastionSubnet.CIDRBlocks,
			VNetName:          s.Vnet().Name,
			VNetResourceGroup: s.Vnet().ResourceGroup,
			IsVNetManaged:     s.IsVnetManaged(),
			SecurityGroupName: azureBastionSubnet.SecurityGroup.Name,
			RouteTableName:    azureBastionSubnet.RouteTable.Name,
			ServiceEndpoints:  azureBastionSubnet.ServiceEndpoints,
		})
	}

	return subnetSpecs
}

// GroupSpecs returns the resource group spec.
func (s *ClusterScope) GroupSpecs() []azure.ASOResourceSpecGetter[*asoresourcesv1.ResourceGroup] {
	specs := []azure.ASOResourceSpecGetter[*asoresourcesv1.ResourceGroup]{
		&groups.GroupSpec{
			Name:           s.ResourceGroup(),
			AzureName:      s.ResourceGroup(),
			Location:       s.Location(),
			ClusterName:    s.ClusterName(),
			AdditionalTags: s.AdditionalTags(),
		},
	}
	if s.Vnet().ResourceGroup != "" && s.Vnet().ResourceGroup != s.ResourceGroup() {
		specs = append(specs, &groups.GroupSpec{
			Name:           azure.GetNormalizedKubernetesName(s.Vnet().ResourceGroup),
			AzureName:      s.Vnet().ResourceGroup,
			Location:       s.Location(),
			ClusterName:    s.ClusterName(),
			AdditionalTags: s.AdditionalTags(),
		})
	}
	return specs
}

// VnetPeeringSpecs returns the virtual network peering specs.
func (s *ClusterScope) VnetPeeringSpecs() []azure.ResourceSpecGetter {
	peeringSpecs := make([]azure.ResourceSpecGetter, 2*len(s.Vnet().Peerings))
	for i, peering := range s.Vnet().Peerings {
		forwardPeering := &vnetpeerings.VnetPeeringSpec{
			PeeringName:               azure.GenerateVnetPeeringName(s.Vnet().Name, peering.RemoteVnetName),
			SourceVnetName:            s.Vnet().Name,
			SourceResourceGroup:       s.Vnet().ResourceGroup,
			RemoteVnetName:            peering.RemoteVnetName,
			RemoteResourceGroup:       peering.ResourceGroup,
			SubscriptionID:            s.SubscriptionID(),
			AllowForwardedTraffic:     peering.ForwardPeeringProperties.AllowForwardedTraffic,
			AllowGatewayTransit:       peering.ForwardPeeringProperties.AllowGatewayTransit,
			AllowVirtualNetworkAccess: peering.ForwardPeeringProperties.AllowVirtualNetworkAccess,
			UseRemoteGateways:         peering.ForwardPeeringProperties.UseRemoteGateways,
		}
		reversePeering := &vnetpeerings.VnetPeeringSpec{
			PeeringName:               azure.GenerateVnetPeeringName(peering.RemoteVnetName, s.Vnet().Name),
			SourceVnetName:            peering.RemoteVnetName,
			SourceResourceGroup:       peering.ResourceGroup,
			RemoteVnetName:            s.Vnet().Name,
			RemoteResourceGroup:       s.Vnet().ResourceGroup,
			SubscriptionID:            s.SubscriptionID(),
			AllowForwardedTraffic:     peering.ReversePeeringProperties.AllowForwardedTraffic,
			AllowGatewayTransit:       peering.ReversePeeringProperties.AllowGatewayTransit,
			AllowVirtualNetworkAccess: peering.ReversePeeringProperties.AllowVirtualNetworkAccess,
			UseRemoteGateways:         peering.ReversePeeringProperties.UseRemoteGateways,
		}
		peeringSpecs[i*2] = forwardPeering
		peeringSpecs[i*2+1] = reversePeering
	}

	return peeringSpecs
}

// VNetSpec returns the virtual network spec.
func (s *ClusterScope) VNetSpec() azure.ASOResourceSpecGetter[*asonetworkv1api20201101.VirtualNetwork] {
	return &virtualnetworks.VNetSpec{
		ResourceGroup:    s.Vnet().ResourceGroup,
		Name:             s.Vnet().Name,
		CIDRs:            s.Vnet().CIDRBlocks,
		ExtendedLocation: s.ExtendedLocation(),
		Location:         s.Location(),
		ClusterName:      s.ClusterName(),
		AdditionalTags:   s.AdditionalTags(),
	}
}

// PrivateDNSSpec returns the private dns zone spec.
func (s *ClusterScope) PrivateDNSSpec() (zoneSpec azure.ResourceSpecGetter, linkSpec, recordSpec []azure.ResourceSpecGetter) {
	if !strings.EqualFold(s.CloudEnvironment(), azure.AzureStackCloudName) &&
		s.IsAPIServerPrivate() && s.PrivateDNSZoneMode() != infrav1.PrivateDNSZoneModeNone {
		resourceGroup := s.ResourceGroup()
		if s.AzureCluster.Spec.NetworkSpec.PrivateDNSZoneResourceGroup != "" {
			resourceGroup = s.AzureCluster.Spec.NetworkSpec.PrivateDNSZoneResourceGroup
		}
		zone := privatedns.ZoneSpec{
			Name:           s.GetPrivateDNSZoneName(),
			ResourceGroup:  resourceGroup,
			ClusterName:    s.ClusterName(),
			AdditionalTags: s.AdditionalTags(),
		}

		links := make([]azure.ResourceSpecGetter, 1+len(s.Vnet().Peerings))
		links[0] = privatedns.LinkSpec{
			Name:              azure.GenerateVNetLinkName(s.Vnet().Name),
			ZoneName:          s.GetPrivateDNSZoneName(),
			SubscriptionID:    s.SubscriptionID(),
			VNetResourceGroup: s.Vnet().ResourceGroup,
			VNetName:          s.Vnet().Name,
			ResourceGroup:     resourceGroup,
			ClusterName:       s.ClusterName(),
			AdditionalTags:    s.AdditionalTags(),
		}
		for i, peering := range s.Vnet().Peerings {
			links[i+1] = privatedns.LinkSpec{
				Name:              azure.GenerateVNetLinkName(peering.RemoteVnetName),
				ZoneName:          s.GetPrivateDNSZoneName(),
				SubscriptionID:    s.SubscriptionID(),
				VNetResourceGroup: peering.ResourceGroup,
				VNetName:          peering.RemoteVnetName,
				ResourceGroup:     resourceGroup,
				ClusterName:       s.ClusterName(),
				AdditionalTags:    s.AdditionalTags(),
			}
		}

		records := make([]azure.ResourceSpecGetter, 1)
		records[0] = privatedns.RecordSpec{
			Record: infrav1.AddressRecord{
				Hostname: azure.PrivateAPIServerHostname,
				IP:       s.APIServerPrivateIP(),
			},
			ZoneName:      s.GetPrivateDNSZoneName(),
			ResourceGroup: resourceGroup,
		}

		return zone, links, records
	}

	return nil, nil, nil
}

// IsAzureBastionEnabled returns true if the azure bastion is enabled.
func (s *ClusterScope) IsAzureBastionEnabled() bool {
	return s.AzureCluster.Spec.BastionSpec.AzureBastion != nil
}

// AzureBastion returns the cluster AzureBastion.
func (s *ClusterScope) AzureBastion() *infrav1.AzureBastion {
	return s.AzureCluster.Spec.BastionSpec.AzureBastion
}

// AzureBastionSpec returns the bastion spec.
func (s *ClusterScope) AzureBastionSpec() azure.ASOResourceSpecGetter[*asonetworkv1api20220701.BastionHost] {
	if s.IsAzureBastionEnabled() {
		subnetID := azure.SubnetID(s.SubscriptionID(), s.Vnet().ResourceGroup, s.Vnet().Name, s.AzureBastion().Subnet.Name)
		publicIPID := azure.PublicIPID(s.SubscriptionID(), s.ResourceGroup(), s.AzureBastion().PublicIP.Name)

		return &bastionhosts.AzureBastionSpec{
			Name:            s.AzureBastion().Name,
			ResourceGroup:   s.ResourceGroup(),
			Location:        s.Location(),
			ClusterName:     s.ClusterName(),
			SubnetID:        subnetID,
			PublicIPID:      publicIPID,
			Sku:             s.AzureBastion().Sku,
			EnableTunneling: s.AzureBastion().EnableTunneling,
		}
	}

	return nil
}

// Vnet returns the cluster Vnet.
func (s *ClusterScope) Vnet() *infrav1.VnetSpec {
	return &s.AzureCluster.Spec.NetworkSpec.Vnet
}

// IsVnetManaged returns true if the vnet is managed.
func (s *ClusterScope) IsVnetManaged() bool {
	if s.cache.isVnetManaged != nil {
		return ptr.Deref(s.cache.isVnetManaged, false)
	}
	ctx := context.Background()
	ctx, log, done := tele.StartSpanWithLogger(ctx, "scope.ClusterScope.IsVnetManaged")
	defer done()

	vnet := s.VNetSpec().ResourceRef()
	vnet.SetNamespace(s.ASOOwner().GetNamespace())
	err := s.Client.Get(ctx, client.ObjectKeyFromObject(vnet), vnet)
	if err != nil {
		log.Error(err, "Unable to determine if ClusterScope VNET is managed by capz, assuming unmanaged", "AzureCluster", s.ClusterName())
		return false
	}

	isManaged := infrav1.Tags(vnet.Status.Tags).HasOwned(s.ClusterName())
	s.cache.isVnetManaged = ptr.To(isManaged)
	return isManaged
}

// IsIPv6Enabled returns true if IPv6 is enabled.
func (s *ClusterScope) IsIPv6Enabled() bool {
	return slices.ContainsFunc(s.AzureCluster.Spec.NetworkSpec.Vnet.CIDRBlocks, net.IsIPv6CIDRString)
}

// Subnets returns the cluster subnets.
func (s *ClusterScope) Subnets() infrav1.Subnets {
	return s.AzureCluster.Spec.NetworkSpec.Subnets
}

// ControlPlaneSubnet returns the cluster control plane subnet.
func (s *ClusterScope) ControlPlaneSubnet() infrav1.SubnetSpec {
	subnet, _ := s.AzureCluster.Spec.NetworkSpec.GetControlPlaneSubnet()
	return subnet
}

// NodeSubnets returns the subnets with the node role.
func (s *ClusterScope) NodeSubnets() []infrav1.SubnetSpec {
	subnets := []infrav1.SubnetSpec{}
	for _, subnet := range s.AzureCluster.Spec.NetworkSpec.Subnets {
		if subnet.Role == infrav1.SubnetNode || subnet.Role == infrav1.SubnetCluster {
			subnets = append(subnets, subnet)
		}
	}

	return subnets
}

// Subnet returns the subnet with the provided name.
func (s *ClusterScope) Subnet(name string) infrav1.SubnetSpec {
	for _, sn := range s.AzureCluster.Spec.NetworkSpec.Subnets {
		if sn.Name == name {
			return sn
		}
	}

	return infrav1.SubnetSpec{}
}

// SetSubnet sets the subnet spec for the subnet with the same name.
func (s *ClusterScope) SetSubnet(subnetSpec infrav1.SubnetSpec) {
	for i, sn := range s.AzureCluster.Spec.NetworkSpec.Subnets {
		if sn.Name == subnetSpec.Name {
			s.AzureCluster.Spec.NetworkSpec.Subnets[i] = subnetSpec
			return
		}
	}
}

// SetNatGatewayIDInSubnets sets the NAT Gateway ID in the subnets with the same name.
func (s *ClusterScope) SetNatGatewayIDInSubnets(name string, id string) {
	for _, subnet := range s.Subnets() {
		if subnet.NatGateway.Name == name {
			subnet.NatGateway.ID = id
			s.SetSubnet(subnet)
		}
	}
}

// UpdateSubnetCIDRs updates the subnet CIDRs for the subnet with the same name.
func (s *ClusterScope) UpdateSubnetCIDRs(name string, cidrBlocks []string) {
	subnetSpecInfra := s.Subnet(name)
	subnetSpecInfra.CIDRBlocks = cidrBlocks
	s.SetSubnet(subnetSpecInfra)
}

// UpdateSubnetID updates the subnet ID for the subnet with the same name.
func (s *ClusterScope) UpdateSubnetID(name string, id string) {
	subnetSpecInfra := s.Subnet(name)
	subnetSpecInfra.ID = id
	s.SetSubnet(subnetSpecInfra)
}

// ControlPlaneRouteTable returns the cluster controlplane routetable.
func (s *ClusterScope) ControlPlaneRouteTable() infrav1.RouteTable {
	subnet, _ := s.AzureCluster.Spec.NetworkSpec.GetControlPlaneSubnet()
	return subnet.RouteTable
}

// ControlPlaneEnabled returns true if the control plane is enabled.
func (s *ClusterScope) ControlPlaneEnabled() bool {
	return s.AzureCluster.Spec.ControlPlaneEnabled
}

// APIServerLB returns the cluster API Server load balancer.
func (s *ClusterScope) APIServerLB() *infrav1.LoadBalancerSpec {
	return s.AzureCluster.Spec.NetworkSpec.APIServerLB
}

// NodeOutboundLB returns the cluster node outbound load balancer.
func (s *ClusterScope) NodeOutboundLB() *infrav1.LoadBalancerSpec {
	return s.AzureCluster.Spec.NetworkSpec.NodeOutboundLB
}

// ControlPlaneOutboundLB returns the cluster control plane outbound load balancer.
func (s *ClusterScope) ControlPlaneOutboundLB() *infrav1.LoadBalancerSpec {
	return s.AzureCluster.Spec.NetworkSpec.ControlPlaneOutboundLB
}

// AdditionalAPIServerLBPorts returns the additional API server ports list.
func (s *ClusterScope) AdditionalAPIServerLBPorts() []infrav1.LoadBalancerPort {
	return s.AzureCluster.Spec.NetworkSpec.AdditionalAPIServerLBPorts
}

// APIServerLBName returns the API Server LB name.
func (s *ClusterScope) APIServerLBName() string {
	apiServerLB := s.APIServerLB()
	if apiServerLB != nil {
		return apiServerLB.Name
	}
	return ""
}

// IsAPIServerPrivate returns true if the API Server LB is of type Internal.
func (s *ClusterScope) IsAPIServerPrivate() bool {
	return s.APIServerLB() != nil && s.APIServerLB().Type == infrav1.Internal
}

// APIServerPublicIP returns the API Server public IP.
func (s *ClusterScope) APIServerPublicIP() *infrav1.PublicIPSpec {
	return s.APIServerLB().FrontendIPs[0].PublicIP
}

// APIServerPrivateIP returns the API Server private IP.
func (s *ClusterScope) APIServerPrivateIP() string {
	return s.APIServerLB().FrontendIPs[0].PrivateIPAddress
}

// GetPrivateDNSZoneName returns the Private DNS Zone from the spec or generate it from cluster name.
func (s *ClusterScope) GetPrivateDNSZoneName() string {
	if s.AzureCluster.Spec.NetworkSpec.PrivateDNSZoneName != "" {
		return s.AzureCluster.Spec.NetworkSpec.PrivateDNSZoneName
	}
	return azure.GeneratePrivateDNSZoneName(s.ClusterName())
}

// APIServerLBPoolName returns the API Server LB backend pool name.
func (s *ClusterScope) APIServerLBPoolName() string {
	return s.APIServerLB().BackendPool.Name
}

// OutboundLB returns the outbound LB.
func (s *ClusterScope) outboundLB(role string) *infrav1.LoadBalancerSpec {
	if role == infrav1.Node {
		return s.NodeOutboundLB()
	}
	if s.IsAPIServerPrivate() {
		return s.ControlPlaneOutboundLB()
	}
	return s.APIServerLB()
}

// OutboundLBName returns the name of the outbound LB.
func (s *ClusterScope) OutboundLBName(role string) string {
	lb := s.outboundLB(role)
	if lb == nil {
		return ""
	}
	return lb.Name
}

// OutboundPoolName returns the outbound LB backend pool name.
func (s *ClusterScope) OutboundPoolName(role string) string {
	lb := s.outboundLB(role)
	if lb == nil {
		return ""
	}
	return lb.BackendPool.Name
}

// ResourceGroup returns the cluster resource group.
func (s *ClusterScope) ResourceGroup() string {
	return s.AzureCluster.Spec.ResourceGroup
}

// NodeResourceGroup returns the resource group where nodes live.
// For AzureClusters this is the same as the cluster RG.
func (s *ClusterScope) NodeResourceGroup() string {
	return s.ResourceGroup()
}

// ClusterName returns the cluster name.
func (s *ClusterScope) ClusterName() string {
	return s.Cluster.Name
}

// Namespace returns the cluster namespace.
func (s *ClusterScope) Namespace() string {
	return s.Cluster.Namespace
}

// Location returns the cluster location.
func (s *ClusterScope) Location() string {
	return s.AzureCluster.Spec.Location
}

// AvailabilitySetEnabled informs machines that they should be part of an Availability Set.
func (s *ClusterScope) AvailabilitySetEnabled() bool {
	return len(s.AzureCluster.Status.FailureDomains) == 0
}

// CloudProviderConfigOverrides returns the cloud provider config overrides for the cluster.
func (s *ClusterScope) CloudProviderConfigOverrides() *infrav1.CloudProviderConfigOverrides {
	return s.AzureCluster.Spec.CloudProviderConfigOverrides
}

// ExtendedLocationName returns ExtendedLocation name for the cluster.
func (s *ClusterScope) ExtendedLocationName() string {
	if s.ExtendedLocation() == nil {
		return ""
	}
	return s.ExtendedLocation().Name
}

// ExtendedLocationType returns ExtendedLocation type for the cluster.
func (s *ClusterScope) ExtendedLocationType() string {
	if s.ExtendedLocation() == nil {
		return ""
	}
	return s.ExtendedLocation().Type
}

// ExtendedLocation returns the cluster extendedLocation.
func (s *ClusterScope) ExtendedLocation() *infrav1.ExtendedLocationSpec {
	return s.AzureCluster.Spec.ExtendedLocation
}

// GenerateFQDN generates a fully qualified domain name, based on a hash, cluster name and cluster location.
func (s *ClusterScope) GenerateFQDN(ipName string) string {
	h := fnv.New32a()
	if _, err := fmt.Fprintf(h, "%s/%s/%s", s.SubscriptionID(), s.ResourceGroup(), ipName); err != nil {
		return ""
	}
	hash := fmt.Sprintf("%x", h.Sum32())
	return strings.ToLower(fmt.Sprintf("%s-%s.%s.%s", s.ClusterName(), hash, s.Location(), s.AzureClients.ResourceManagerVMDNSSuffix))
}

// GenerateLegacyFQDN generates an IP name and a fully qualified domain name, based on a hash, cluster name and cluster location.
//
// Deprecated: use GenerateFQDN instead.
func (s *ClusterScope) GenerateLegacyFQDN() (ip string, domain string) {
	h := fnv.New32a()
	if _, err := fmt.Fprintf(h, "%s/%s/%s", s.SubscriptionID(), s.ResourceGroup(), s.ClusterName()); err != nil {
		return "", ""
	}
	ipName := fmt.Sprintf("%s-%x", s.ClusterName(), h.Sum32())
	fqdn := fmt.Sprintf("%s.%s.%s", ipName, s.Location(), s.AzureClients.ResourceManagerVMDNSSuffix)
	return ipName, fqdn
}

// ValidateAPIServerDNSName ensures CAPZ can generate a usable API Server public
// DNS name before one is generated via GenerateFQDN/GenerateLegacyFQDN.
//
// The DNS name is built from the resource manager VM DNS suffix. For air-gapped
// clouds such as USSec (IL6) that suffix is discovered at runtime from the
// environment file; when it is missing, GenerateFQDN would produce an unusable
// hostname (e.g. one with a trailing dot and no domain), so return an error
// instead of silently generating it. Clusters with a private API server do not
// need a public DNS name and are therefore exempt, as are clusters whose public
// API server DNS name was supplied explicitly (CAPZ does not generate one).
func (s *ClusterScope) ValidateAPIServerDNSName() error {
	if !s.ControlPlaneEnabled() || s.IsAPIServerPrivate() {
		return nil
	}
	// When a public DNS name was supplied explicitly, CAPZ uses it as-is and does
	// not generate one from the VM DNS suffix (see SetDNSName/GenerateFQDN), so the
	// suffix is not required in that case. Guard the slice/pointer so validation
	// never panics on a not-yet-defaulted spec.
	if lb := s.APIServerLB(); lb != nil && len(lb.FrontendIPs) > 0 {
		if publicIP := lb.FrontendIPs[0].PublicIP; publicIP != nil && publicIP.DNSName != "" {
			return nil
		}
	}
	if s.AzureClients.ResourceManagerVMDNSSuffix == "" {
		return errors.Errorf("cannot generate API Server DNS name: resource manager VM DNS suffix is not set for cloud environment %q", s.CloudEnvironment())
	}
	return nil
}

// ListOptionsLabelSelector returns a ListOptions with a label selector for clusterName.
func (s *ClusterScope) ListOptionsLabelSelector() client.ListOption {
	return client.MatchingLabels(map[string]string{
		clusterv1.ClusterNameLabel: s.Cluster.Name,
	})
}

// PatchObject persists the cluster configuration and status.
func (s *ClusterScope) PatchObject(ctx context.Context) error {
	ctx, _, done := tele.StartSpanWithLogger(ctx, "scope.ClusterScope.PatchObject")
	defer done()

	v1beta1conditions.SetSummary(s.AzureCluster)

	return s.patchHelper.Patch(
		ctx,
		s.AzureCluster,
		v1beta1patch.WithOwnedConditions{Conditions: []clusterv1beta1.ConditionType{
			clusterv1beta1.ReadyCondition,
			infrav1.ResourceGroupReadyCondition,
			infrav1.RouteTablesReadyCondition,
			infrav1.NetworkInfrastructureReadyCondition,
			infrav1.VnetPeeringReadyCondition,
			infrav1.DisksReadyCondition,
			infrav1.NATGatewaysReadyCondition,
			infrav1.LoadBalancersReadyCondition,
			infrav1.BastionHostReadyCondition,
			infrav1.VNetReadyCondition,
			infrav1.SubnetsReadyCondition,
			infrav1.SecurityGroupsReadyCondition,
			infrav1.PrivateDNSZoneReadyCondition,
			infrav1.PrivateDNSLinkReadyCondition,
			infrav1.PrivateDNSRecordReadyCondition,
			infrav1.PrivateEndpointsReadyCondition,
			infrav1.PrivateLinksReadyCondition,
		}})
}

// Close closes the current scope persisting the cluster configuration and status.
func (s *ClusterScope) Close(ctx context.Context) error {
	return s.PatchObject(ctx)
}

// AdditionalTags returns AdditionalTags from the scope's AzureCluster.
func (s *ClusterScope) AdditionalTags() infrav1.Tags {
	tags := make(infrav1.Tags)
	if s.AzureCluster.Spec.AdditionalTags != nil {
		tags = s.AzureCluster.Spec.AdditionalTags.DeepCopy()
	}
	return tags
}

// APIServerPort returns the port the API server binds to.
func (s *ClusterScope) APIServerPort() int32 {
	if s.Cluster.Spec.ClusterNetwork.APIServerPort != 0 {
		return s.Cluster.Spec.ClusterNetwork.APIServerPort
	}
	return 6443
}

// APIServerFrontendPort returns the port used to reach the API server through the load balancer.
func (s *ClusterScope) APIServerFrontendPort() int32 {
	if s.AzureCluster.Spec.ControlPlaneEndpoint.Port != 0 {
		return s.AzureCluster.Spec.ControlPlaneEndpoint.Port
	}
	return s.APIServerPort()
}

// APIServerHost returns the hostname used to reach the API server.
func (s *ClusterScope) APIServerHost() string {
	if s.IsAPIServerPrivate() {
		return azure.GeneratePrivateFQDN(s.GetPrivateDNSZoneName())
	}
	return s.APIServerPublicIP().DNSName
}

// SetFailureDomain sets a failure domain in a cluster's status by its id.
// The provided failure domain spec may be overridden to false by cluster's spec property.
func (s *ClusterScope) SetFailureDomain(id string, spec clusterv1beta1.FailureDomainSpec) {
	if s.AzureCluster.Status.FailureDomains == nil {
		s.AzureCluster.Status.FailureDomains = make(clusterv1beta1.FailureDomains)
	}

	if fd, ok := s.AzureCluster.Spec.FailureDomains[id]; ok && !fd.ControlPlane {
		spec.ControlPlane = false
	}

	s.AzureCluster.Status.FailureDomains[id] = spec
}

// FailureDomains returns the failure domains for the cluster.
func (s *ClusterScope) FailureDomains() []*string {
	fds := make([]*string, len(s.AzureCluster.Status.FailureDomains))
	i := 0
	for id := range s.AzureCluster.Status.FailureDomains {
		fds[i] = ptr.To(id)
		i++
	}

	// sort in increasing order restoring the original sort.Strings(fds) behavior
	sort.Slice(fds, func(i, j int) bool {
		return *fds[i] < *fds[j]
	})

	return fds
}

// getPublicIPFailureDomains returns the failure domains to use for public IP addresses.
// If availability zones are explicitly specified on the load balancer, those zones are used.
// Otherwise, falls back to the cluster's failure domains.
//
// This is important because for public load balancers, zone-redundancy is achieved by setting
// zones on the public IP address resource, NOT on the load balancer's frontend IP configuration.
// Azure returns error "LoadBalancerFrontendIPConfigCannotHaveZoneWhenReferencingPublicIPAddress"
// if zones are specified on a frontend that references a public IP.
//
// See https://learn.microsoft.com/en-us/azure/reliability/reliability-load-balancer for details.
func (s *ClusterScope) getPublicIPFailureDomains(lbAvailabilityZones []string) []*string {
	if len(lbAvailabilityZones) > 0 {
		return azure.PtrSlice(&lbAvailabilityZones)
	}
	return s.FailureDomains()
}

// SetControlPlaneSecurityRules sets the default security rules of the control plane subnet.
// Note that this is not done in a webhook as it requires a valid Cluster object to exist to get the API Server port.
func (s *ClusterScope) SetControlPlaneSecurityRules() {
	if !s.ControlPlaneEnabled() {
		return
	}

	subnet := s.ControlPlaneSubnet()

	missingSSH := subnet.GetSecurityRuleByDestination("22") == nil
	if missingSSH {
		subnet.SecurityGroup.SecurityRules = append(subnet.SecurityGroup.SecurityRules,
			infrav1.SecurityRule{
				Name:             "allow_ssh",
				Description:      "Allow SSH",
				Priority:         2200,
				Protocol:         infrav1.SecurityGroupProtocolTCP,
				Direction:        infrav1.SecurityRuleDirectionInbound,
				Source:           ptr.To("*"),
				SourcePorts:      ptr.To("*"),
				Destination:      ptr.To("*"),
				DestinationPorts: ptr.To("22"),
				Action:           infrav1.SecurityRuleActionAllow,
			})
	}

	port := strconv.Itoa(int(s.APIServerPort()))

	missingAPIPort := subnet.GetSecurityRuleByDestination(port) == nil
	if missingAPIPort {
		subnet.SecurityGroup.SecurityRules = append(subnet.SecurityGroup.SecurityRules, infrav1.SecurityRule{
			Name:             "allow_apiserver",
			Description:      "Allow K8s API Server",
			Priority:         2201,
			Protocol:         infrav1.SecurityGroupProtocolTCP,
			Direction:        infrav1.SecurityRuleDirectionInbound,
			Source:           ptr.To("*"),
			SourcePorts:      ptr.To("*"),
			Destination:      ptr.To("*"),
			DestinationPorts: ptr.To(port),
			Action:           infrav1.SecurityRuleActionAllow,
		})
	}

	if missingSSH || missingAPIPort {
		s.AzureCluster.Spec.NetworkSpec.UpdateControlPlaneSubnet(subnet)
	}
}

// SetDNSName sets the API Server public IP DNS name.
// Note: this logic exists only for purposes of ensuring backwards compatibility for old clusters created without an APIServerLB, and should be removed in the future.
func (s *ClusterScope) SetDNSName() {
	if !s.ControlPlaneEnabled() {
		return
	}
	// for back compat, set the old API Server defaults if no API Server Spec has been set by new webhooks.
	lb := s.APIServerLB()
	if lb == nil || lb.Name == "" {
		lbName := fmt.Sprintf("%s-%s", s.ClusterName(), "public-lb")
		ip, dns := s.GenerateLegacyFQDN()
		lb = &infrav1.LoadBalancerSpec{
			Name: lbName,
			FrontendIPs: []infrav1.FrontendIP{
				{
					Name: azure.GenerateFrontendIPConfigName(lbName),
					PublicIP: &infrav1.PublicIPSpec{
						Name:    ip,
						DNSName: dns,
					},
				},
			},
			LoadBalancerClassSpec: infrav1.LoadBalancerClassSpec{
				SKU:  infrav1.SKUStandard,
				Type: infrav1.Public,
			},
		}
		lb.DeepCopyInto(s.APIServerLB())
	}
	// Generate valid FQDN if not set.
	// Note: this function uses the AzureCluster subscription ID.
	if !s.IsAPIServerPrivate() && s.APIServerPublicIP().DNSName == "" {
		s.APIServerPublicIP().DNSName = s.GenerateFQDN(s.APIServerPublicIP().Name)
	}
}

// SetLongRunningOperationState will set the future on the AzureCluster status to allow the resource to continue
// in the next reconciliation.
func (s *ClusterScope) SetLongRunningOperationState(future *infrav1.Future) {
	futures.Set(s.AzureCluster, future)
}

// GetLongRunningOperationState will get the future on the AzureCluster status.
func (s *ClusterScope) GetLongRunningOperationState(name, service, futureType string) *infrav1.Future {
	return futures.Get(s.AzureCluster, name, service, futureType)
}

// GetLongRunningOperationStates will get the specified futures on the AzureCluster status.
func (s *ClusterScope) GetLongRunningOperationStates(service, futureType string) infrav1.Futures {
	return futures.GetByServiceAndType(s.AzureCluster, service, futureType)
}

// DeleteLongRunningOperationState will delete the future from the AzureCluster status.
func (s *ClusterScope) DeleteLongRunningOperationState(name, service, futureType string) {
	futures.Delete(s.AzureCluster, name, service, futureType)
}

// UpdateDeleteStatus updates a condition on the AzureCluster status after a DELETE operation.
func (s *ClusterScope) UpdateDeleteStatus(condition clusterv1beta1.ConditionType, service string, err error) {
	switch {
	case err == nil:
		v1beta1conditions.MarkFalse(s.AzureCluster, condition, infrav1.DeletedReason, clusterv1beta1.ConditionSeverityInfo, "%s successfully deleted", service)
	case azure.IsOperationNotDoneError(err):
		v1beta1conditions.MarkFalse(s.AzureCluster, condition, infrav1.DeletingReason, clusterv1beta1.ConditionSeverityInfo, "%s deleting", service)
	default:
		v1beta1conditions.MarkFalse(s.AzureCluster, condition, infrav1.DeletionFailedReason, clusterv1beta1.ConditionSeverityError, "%s failed to delete. err: %s", service, err.Error())
	}
}

// UpdatePutStatus updates a condition on the AzureCluster status after a PUT operation.
func (s *ClusterScope) UpdatePutStatus(condition clusterv1beta1.ConditionType, service string, err error) {
	switch {
	case err == nil:
		v1beta1conditions.MarkTrue(s.AzureCluster, condition)
	case azure.IsOperationNotDoneError(err):
		v1beta1conditions.MarkFalse(s.AzureCluster, condition, infrav1.CreatingReason, clusterv1beta1.ConditionSeverityInfo, "%s creating or updating", service)
	default:
		v1beta1conditions.MarkFalse(s.AzureCluster, condition, infrav1.FailedReason, clusterv1beta1.ConditionSeverityError, "%s failed to create or update. err: %s", service, err.Error())
	}
}

// UpdatePatchStatus updates a condition on the AzureCluster status after a PATCH operation.
func (s *ClusterScope) UpdatePatchStatus(condition clusterv1beta1.ConditionType, service string, err error) {
	switch {
	case err == nil:
		v1beta1conditions.MarkTrue(s.AzureCluster, condition)
	case azure.IsOperationNotDoneError(err):
		v1beta1conditions.MarkFalse(s.AzureCluster, condition, infrav1.UpdatingReason, clusterv1beta1.ConditionSeverityInfo, "%s updating", service)
	default:
		v1beta1conditions.MarkFalse(s.AzureCluster, condition, infrav1.FailedReason, clusterv1beta1.ConditionSeverityError, "%s failed to update. err: %s", service, err.Error())
	}
}

// AnnotationJSON returns a map[string]interface from a JSON annotation.
func (s *ClusterScope) AnnotationJSON(annotation string) (map[string]any, error) {
	out := map[string]any{}
	jsonAnnotation := s.AzureCluster.GetAnnotations()[annotation]
	if jsonAnnotation == "" {
		return out, nil
	}
	err := json.Unmarshal([]byte(jsonAnnotation), &out)
	if err != nil {
		return out, err
	}
	return out, nil
}

// UpdateAnnotationJSON updates the `annotation` with
// `content`. `content` in this case should be a `map[string]interface{}`
// suitable for turning into JSON. This `content` map will be marshalled into a
// JSON string before being set as the given `annotation`.
func (s *ClusterScope) UpdateAnnotationJSON(annotation string, content map[string]any) error {
	b, err := json.Marshal(content)
	if err != nil {
		return err
	}
	s.SetAnnotation(annotation, string(b))
	return nil
}

// SetAnnotation sets a key value annotation on the AzureCluster.
func (s *ClusterScope) SetAnnotation(key, value string) {
	if s.AzureCluster.Annotations == nil {
		s.AzureCluster.Annotations = map[string]string{}
	}
	s.AzureCluster.Annotations[key] = value
}

// PrivateEndpointSpecs returns the private endpoint specs.
func (s *ClusterScope) PrivateEndpointSpecs() []azure.ASOResourceSpecGetter[*asonetworkv1api20220701.PrivateEndpoint] {
	subnetsList := s.AzureCluster.Spec.NetworkSpec.Subnets
	numberOfSubnets := len(subnetsList)
	if s.IsAzureBastionEnabled() {
		subnetsList = append(subnetsList, s.AzureCluster.Spec.BastionSpec.AzureBastion.Subnet)
		numberOfSubnets++
	}

	// privateEndpointSpecs will be an empty list if no private endpoints were found.
	// We pre-allocate the list to avoid unnecessary allocations during append.
	privateEndpointSpecs := make([]azure.ASOResourceSpecGetter[*asonetworkv1api20220701.PrivateEndpoint], 0, numberOfSubnets)

	for _, subnet := range subnetsList {
		for _, privateEndpoint := range subnet.PrivateEndpoints {
			privateEndpointSpec := &privateendpoints.PrivateEndpointSpec{
				Name:                       privateEndpoint.Name,
				ResourceGroup:              s.ResourceGroup(),
				Location:                   privateEndpoint.Location,
				CustomNetworkInterfaceName: privateEndpoint.CustomNetworkInterfaceName,
				PrivateIPAddresses:         privateEndpoint.PrivateIPAddresses,
				SubnetID:                   subnet.ID,
				ApplicationSecurityGroups:  privateEndpoint.ApplicationSecurityGroups,
				ManualApproval:             privateEndpoint.ManualApproval,
				ClusterName:                s.ClusterName(),
				AdditionalTags:             s.AdditionalTags(),
			}

			for _, privateLinkServiceConnection := range privateEndpoint.PrivateLinkServiceConnections {
				pl := privateendpoints.PrivateLinkServiceConnection{
					PrivateLinkServiceID: privateLinkServiceConnection.PrivateLinkServiceID,
					Name:                 privateLinkServiceConnection.Name,
					RequestMessage:       privateLinkServiceConnection.RequestMessage,
					GroupIDs:             privateLinkServiceConnection.GroupIDs,
				}
				privateEndpointSpec.PrivateLinkServiceConnections = append(privateEndpointSpec.PrivateLinkServiceConnections, pl)
			}
			privateEndpointSpecs = append(privateEndpointSpecs, privateEndpointSpec)
		}
	}

	return privateEndpointSpecs
}

// PrivateLinkSpecs returns the private link specs.
func (s *ClusterScope) PrivateLinkSpecs() []azure.ASOResourceSpecGetter[*asonetworkv1api20220701.PrivateLinkService] {
	// First we get all private links to API server load balancer.
	// Other load balancers (ControlPlaneOutboundLB and NodeOutboundLB) are outbound, so we cannot create private links
	// for those.
	privateLinksSpecs := make([]azure.ASOResourceSpecGetter[*asonetworkv1api20220701.PrivateLinkService], 0)

	if s.AzureCluster.Spec.NetworkSpec.APIServerLB != nil {
		for _, privateLink := range s.AzureCluster.Spec.NetworkSpec.APIServerLB.PrivateLinks {
			privateLinkSpec := privatelinks.PrivateLinkSpec{
				Name:                      privateLink.Name,
				ResourceGroup:             s.ResourceGroup(),
				SubscriptionID:            s.SubscriptionID(),
				Location:                  s.Location(),
				VNetResourceGroup:         s.Vnet().ResourceGroup,
				VNet:                      s.Vnet().Name,
				LoadBalancerName:          s.APIServerLBName(),
				LBFrontendIPConfigNames:   privateLink.LBFrontendIPConfigNames,
				AllowedSubscriptions:      privateLink.AllowedSubscriptions,
				AutoApprovedSubscriptions: privateLink.AutoApprovedSubscriptions,
				EnableProxyProtocol:       privateLink.EnableProxyProtocol,
				ClusterName:               s.ClusterName(),
				AdditionalTags:            s.AdditionalTags(),
			}
			// Set NAT IP configuration
			for _, natIPConfiguration := range privateLink.NATIPConfigurations {
				privateLinkSpec.NATIPConfiguration = append(privateLinkSpec.NATIPConfiguration, privatelinks.NATIPConfiguration(natIPConfiguration))
			}
			privateLinksSpecs = append(privateLinksSpecs, &privateLinkSpec)
		}
	}

	return privateLinksSpecs
}

func (s *ClusterScope) getLastAppliedSecurityRules(nsgName string) map[string]interface{} {
	// Retrieve the last applied security rules for all NSGs.
	lastAppliedSecurityRulesAll, err := s.AnnotationJSON(azure.SecurityRuleLastAppliedAnnotation)
	if err != nil {
		return map[string]any{}
	}

	// Retrieve the last applied security rules for this NSG.
	lastAppliedSecurityRules, ok := lastAppliedSecurityRulesAll[nsgName].(map[string]any)
	if !ok {
		lastAppliedSecurityRules = map[string]any{}
	}
	return lastAppliedSecurityRules
}

// PrivateDNSZoneMode returns the current Private DNS Zone mode.
// When unconfigured, the method returns the default.
// Returned value is used to determine if the Private DNS Zone should be created.
func (s *ClusterScope) PrivateDNSZoneMode() infrav1.PrivateDNSZoneMode {
	if s.AzureCluster.Spec.NetworkSpec.PrivateDNSZone == nil {
		return infrav1.PrivateDNSZoneModeSystem
	}
	return *s.AzureCluster.Spec.NetworkSpec.PrivateDNSZone
}
