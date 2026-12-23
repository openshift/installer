package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strings"

	aznetwork "github.com/Azure/azure-sdk-for-go/profiles/2020-09-01/network/mgmt/network"
	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	capz "sigs.k8s.io/cluster-api-provider-azure/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/installconfig"
	azic "github.com/openshift/installer/pkg/asset/installconfig/azure"
	capzash "github.com/openshift/installer/pkg/asset/manifests/azure/stack/v1beta1"
	"github.com/openshift/installer/pkg/asset/manifests/capiutils"
	"github.com/openshift/installer/pkg/ipnet"
	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/azure"
	"github.com/openshift/installer/pkg/types/dns"
)

const defaultInternalLBIPAddress = "10.0.0.100"

// GenerateClusterAssets generates the manifests for the cluster-api.
func GenerateClusterAssets(installConfig *installconfig.InstallConfig, clusterID *installconfig.ClusterID) (*capiutils.GenerateClusterAssetsOutput, error) {
	manifests := []*asset.RuntimeFile{}
	resourceGroup := installConfig.Config.Platform.Azure.ClusterResourceGroupName(clusterID.InfraID)
	controlPlaneSubnet := installConfig.Config.Platform.Azure.ControlPlaneSubnetName(clusterID.InfraID)
	computeSubnet := installConfig.Config.Platform.Azure.ComputeSubnetName(clusterID.InfraID)
	networkSecurityGroup := installConfig.Config.Platform.Azure.NetworkSecurityGroupName(clusterID.InfraID)
	securityGroup := capz.SecurityGroup{Name: networkSecurityGroup}

	cidrs := capiutils.CIDRsFromInstallConfig(installConfig)
	addressFamilySubnets, err := azure.GetAddressFamilySubnets(cidrs)
	if err != nil {
		return nil, errors.Wrap(err, "failed to split cidrs into subnets")
	}

	defaultSecurityRules := []capz.SecurityRule{
		{
			Name:             "apiserver_in",
			Protocol:         capz.SecurityGroupProtocolTCP,
			Direction:        capz.SecurityRuleDirectionInbound,
			Priority:         100,
			SourcePorts:      ptr.To("*"),
			DestinationPorts: ptr.To("6443"),
			Source:           ptr.To("*"),
			Destination:      ptr.To("*"),
			Action:           capz.SecurityRuleActionAllow,
			Description:      "API server Inbound Rule",
		},
		{
			Name:             "ssh_in",
			Protocol:         capz.SecurityGroupProtocolTCP,
			Direction:        capz.SecurityRuleDirectionInbound,
			Priority:         220,
			SourcePorts:      ptr.To("*"),
			DestinationPorts: ptr.To("22"),
			Source:           ptr.To("*"),
			Destination:      ptr.To("*"),
			Action:           capz.SecurityRuleActionAllow,
			Description:      "SSH Inbound Rule",
		},
		{
			Name:             "konnectivity_in",
			Protocol:         capz.SecurityGroupProtocolTCP,
			Direction:        capz.SecurityRuleDirectionInbound,
			Priority:         230,
			SourcePorts:      ptr.To("*"),
			DestinationPorts: ptr.To("8091"),
			Source:           ptr.To("*"),
			Destination:      ptr.To("*"),
			Action:           capz.SecurityRuleActionAllow,
			Description:      "Konnectivity Inbound Rule",
		},
	}

	// If we are using Internal publishing, we need a security rule for each CIDR
	var securityRules []capz.SecurityRule
	var securityRulePriority int32 = 100
	if addressFamilySubnets.IPv4Count() > 0 && !installConfig.Config.PublicAPI() {
		for i := 0; i < addressFamilySubnets.IPv4Count(); i++ {
			securityRules = append(securityRules, capz.SecurityRule{
				Name:             fmt.Sprintf("apiserver_in_ipv4_%02d", i),
				Protocol:         capz.SecurityGroupProtocolTCP,
				Direction:        capz.SecurityRuleDirectionInbound,
				SourcePorts:      ptr.To("*"),
				DestinationPorts: ptr.To("6443"),
				Source:           ptr.To(addressFamilySubnets.GetIPv4Subnets()[i].String()),
				Destination:      ptr.To("*"),
				Priority:         securityRulePriority,
				Action:           capz.SecurityRuleActionAllow,
				Description:      "API server inbound rule",
			})
			securityRulePriority += 10

			securityRules = append(securityRules, capz.SecurityRule{
				Name:             fmt.Sprintf("ssh_in_ipv4_%02d", i),
				Protocol:         capz.SecurityGroupProtocolTCP,
				Direction:        capz.SecurityRuleDirectionInbound,
				SourcePorts:      ptr.To("*"),
				DestinationPorts: ptr.To("22"),
				Source:           ptr.To(addressFamilySubnets.GetIPv4Subnets()[i].String()),
				Destination:      ptr.To("*"),
				Priority:         securityRulePriority,
				Action:           capz.SecurityRuleActionAllow,
				Description:      "SSH inbound rule",
			})
			securityRulePriority += 10

			securityRules = append(securityRules, capz.SecurityRule{
				Name:             fmt.Sprintf("konnectivity_in_ipv4_%02d", i),
				Protocol:         capz.SecurityGroupProtocolTCP,
				Direction:        capz.SecurityRuleDirectionInbound,
				SourcePorts:      ptr.To("*"),
				DestinationPorts: ptr.To("8091"),
				Source:           ptr.To(addressFamilySubnets.GetIPv4Subnets()[i].String()),
				Destination:      ptr.To("*"),
				Priority:         securityRulePriority,
				Action:           capz.SecurityRuleActionAllow,
				Description:      "Konnectivity inbound rule",
			})
			securityRulePriority += 10
		}
	}
	if addressFamilySubnets.IPv6Count() > 0 && !installConfig.Config.PublicAPI() {
		for i := 0; i < addressFamilySubnets.IPv6Count(); i++ {
			securityRules = append(securityRules, capz.SecurityRule{
				Name:             fmt.Sprintf("apiserver_in_ipv6_%02d", i),
				Protocol:         capz.SecurityGroupProtocolTCP,
				Direction:        capz.SecurityRuleDirectionInbound,
				SourcePorts:      ptr.To("*"),
				DestinationPorts: ptr.To("6443"),
				Source:           ptr.To(addressFamilySubnets.GetIPv6Subnets()[i].String()),
				Destination:      ptr.To("*"),
				Priority:         securityRulePriority,
				Action:           capz.SecurityRuleActionAllow,
				Description:      "API server inbound rule",
			})
			securityRulePriority += 10

			securityRules = append(securityRules, capz.SecurityRule{
				Name:             fmt.Sprintf("ssh_in_ipv6_%02d", i),
				Protocol:         capz.SecurityGroupProtocolTCP,
				Direction:        capz.SecurityRuleDirectionInbound,
				SourcePorts:      ptr.To("*"),
				DestinationPorts: ptr.To("22"),
				Source:           ptr.To(addressFamilySubnets.GetIPv6Subnets()[i].String()),
				Destination:      ptr.To("*"),
				Priority:         securityRulePriority,
				Action:           capz.SecurityRuleActionAllow,
				Description:      "SSH inbound rule",
			})
			securityRulePriority += 10

			securityRules = append(securityRules, capz.SecurityRule{
				Name:             fmt.Sprintf("konnectivity_in_ipv6_%02d", i),
				Protocol:         capz.SecurityGroupProtocolTCP,
				Direction:        capz.SecurityRuleDirectionInbound,
				SourcePorts:      ptr.To("*"),
				DestinationPorts: ptr.To("8091"),
				Source:           ptr.To(addressFamilySubnets.GetIPv6Subnets()[i].String()),
				Destination:      ptr.To("*"),
				Priority:         securityRulePriority,
				Action:           capz.SecurityRuleActionAllow,
				Description:      "Konnectivity inbound rule",
			})
			securityRulePriority += 10
		}
	}
	if len(securityRules) == 0 {
		securityRules = append(securityRules, defaultSecurityRules...)
	}
	securityGroup.SecurityGroupClass.SecurityRules = securityRules

	session, err := installConfig.Azure.Session()
	if err != nil {
		return nil, errors.Wrap(err, "failed to create Azure session")
	}

	splitLength := 0
	zones := []string{}
	// This is only relevant to IPv4 - v1 NAT gateways do not support IPv6
	if installConfig.Config.Azure.OutboundType == azure.NATGatewayMultiZoneOutboundType {
		numZones, err := installConfig.Azure.GenerateZonesSubnetMap(installConfig.Config.Azure.Subnets, computeSubnet)
		if err != nil {
			return nil, fmt.Errorf("failed to get availability zones: %w", err)
		}
		for key := range numZones {
			zones = append(zones, key)
		}
		sort.Strings(zones)
		// If the splitLength is odd, an even number of subnets will be returned when we split
		// the network. We aren't using VLSM, so we silently "lose" a block of addresses here.
		splitLength = len(zones)
	}

	err = addressFamilySubnets.SplitComputeSubnet(splitLength)
	if err != nil {
		return nil, errors.Wrap(err, "unable to split compute subnet")
	}
	virtualNetworkAddressPrefixes := getVirtualNetworkAddressPrefixes(cidrs)

	// CAPZ expects the capz-system to be created.
	azureNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "capz-system"}}
	azureNamespace.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Namespace"))
	manifests = append(manifests, &asset.RuntimeFile{
		Object: azureNamespace,
		File:   asset.File{Filename: "00_azure-namespace.yaml"},
	})

	// Setting ID on the Subnet disables natgw creation. See:
	// https://github.com/kubernetes-sigs/cluster-api-provider-azure/blob/21479a9a4c640b43e0bef028487c522c55605d06/api/v1beta1/azurecluster_default.go#L160
	// CAPZ enables NAT Gateways by default, so we are using this hack to disable
	// nat gateways when we prefer to use load balancers for node egress.
	nodeSubnetID := ""
	switch installConfig.Config.Platform.Azure.OutboundType {
	// Because the node subnet does not already exist, we are using an arbitrary value.
	// We could populate this with the proper subnet ID in the case of BYO VNET, but
	// the value currently has no practical effect.
	case azure.LoadbalancerOutboundType:
		fallthrough
	case azure.UserDefinedRoutingOutboundType:
		nodeSubnetID = "UNKNOWN"
	}

	lbip4, err := getLBIP(addressFamilySubnets.GetIPv4Subnets(), installConfig)
	if err != nil {
		return nil, errors.Wrap(err, "unable to get IPv4 address for load balancer")
	}
	if lbip4 == "" {
		return nil, errors.New("unable to get IPv4 address for load balancer")
	}

	apiServerLBFrontendConfigName := fmt.Sprintf("%s-internal-frontEnd", clusterID.InfraID)
	apiServerBackendPoolName := fmt.Sprintf("%s-internal", clusterID.InfraID)
	apiServerLB := capz.LoadBalancerSpec{
		Name: fmt.Sprintf("%s-internal", clusterID.InfraID),
		BackendPool: capz.BackendPool{
			Name: apiServerBackendPoolName,
		},
		LoadBalancerClassSpec: capz.LoadBalancerClassSpec{
			Type: capz.Internal,
		},
	}
	apiServerLB.FrontendIPs = []capz.FrontendIP{{
		Name: apiServerLBFrontendConfigName,
		FrontendIPClass: capz.FrontendIPClass{
			PrivateIPAddress: lbip4,
		},
	}}

	controlPlaneBackendPoolName := fmt.Sprintf("%s-outbound-lb-outboundBackendPool", clusterID.InfraID)
	controlPlaneOutboundLB := &capz.LoadBalancerSpec{
		Name:             clusterID.InfraID,
		FrontendIPsCount: ptr.To(int32(1)),
		BackendPool: capz.BackendPool{
			Name: controlPlaneBackendPoolName,
		},
	}

	if installConfig.Config.Platform.Azure.OutboundType == azure.UserDefinedRoutingOutboundType {
		controlPlaneOutboundLB = nil
	}

	virtualNetworkID := ""
	vnetResourceGroup := installConfig.Config.Azure.ResourceGroupName
	if installConfig.Config.Azure.VirtualNetwork != "" {
		virtualNetworkAddressPrefixes = make([]string, 0)
		vnetResourceGroup = installConfig.Config.Azure.NetworkResourceGroupName
		client, err := installConfig.Azure.Client()
		if err != nil {
			return nil, fmt.Errorf("failed to get azure client: %w", err)
		}
		ctx := context.TODO()
		virtualNetwork, err := client.GetVirtualNetwork(ctx, installConfig.Config.Azure.NetworkResourceGroupName, installConfig.Config.Azure.VirtualNetwork)
		if err != nil {
			return nil, fmt.Errorf("failed to get azure virtual network: %w", err)
		}
		if virtualNetwork == nil || virtualNetwork.ID == nil {
			return nil, fmt.Errorf("failed to get azure virtual network: missing virtual network or ID")
		}
		virtualNetworkID = *virtualNetwork.ID
		lbip4, err = getNextAvailableIPForLoadBalancer(ctx, installConfig, cidrs, lbip4)
		if err != nil {
			return nil, err
		}
		apiServerLB.FrontendIPs[0].Name = apiServerLBFrontendConfigName
		apiServerLB.FrontendIPs[0].FrontendIPClass = capz.FrontendIPClass{
			PrivateIPAddress: lbip4,
		}
		if virtualNetwork.AddressSpace != nil && virtualNetwork.AddressSpace.AddressPrefixes != nil {
			virtualNetworkAddressPrefixes = append(virtualNetworkAddressPrefixes, *virtualNetwork.AddressSpace.AddressPrefixes...)
		}
	}

	azEnv := string(installConfig.Azure.CloudName)
	privateDNSZoneMode := capz.PrivateDNSZoneModeSystem
	// When UserProvisionedDNS is enabled, prevent automatic creation of private DNS zone
	// because the cloud DNS will not be used. Instead, an in-cluster DNS will be configured
	// to resolve api, api-int and *apps URLs.
	if installConfig.Config.Azure.UserProvisionedDNS == dns.UserProvisionedDNSEnabled {
		privateDNSZoneMode = capz.PrivateDNSZoneModeNone
	}

	subnetSpec, err := getSubnetSpec(installConfig, controlPlaneSubnet, computeSubnet, securityGroup, &addressFamilySubnets, nodeSubnetID, clusterID.InfraID, zones)
	if err != nil {
		return nil, fmt.Errorf("failed to get subnets: %w", err)
	}
	azureCluster := &capz.AzureCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      clusterID.InfraID,
			Namespace: capiutils.Namespace,
		},
		Spec: capz.AzureClusterSpec{
			ResourceGroup: resourceGroup,
			AzureClusterClassSpec: capz.AzureClusterClassSpec{
				SubscriptionID:   session.Credentials.SubscriptionID,
				Location:         installConfig.Config.Azure.Region,
				AdditionalTags:   installConfig.Config.Platform.Azure.UserTags,
				AzureEnvironment: azEnv,
				IdentityRef: &corev1.ObjectReference{
					APIVersion: capz.GroupVersion.String(),
					Kind:       "AzureClusterIdentity",
					Name:       clusterID.InfraID,
				},
			},
			NetworkSpec: capz.NetworkSpec{
				NetworkClassSpec: capz.NetworkClassSpec{
					PrivateDNSZoneName: installConfig.Config.ClusterDomain(),
				},
				Vnet: capz.VnetSpec{
					ResourceGroup: vnetResourceGroup,
					Name:          installConfig.Config.Azure.VirtualNetwork,
					// The ID is set to virtual network here for existing vnets here. This is to force CAPZ to consider this resource as
					// "not managed" which would prevent the creation of an additional nsg and route table in the network resource group.
					// The ID field is not used for any other purpose in CAPZ except to set the "managed" status.
					// See https://github.com/kubernetes-sigs/cluster-api-provider-azure/blob/main/azure/scope/cluster.go#L585
					// https://github.com/kubernetes-sigs/cluster-api-provider-azure/commit/0f321e4089a3f4dc37f8420bf2ef6762c398c400
					ID: virtualNetworkID,
					VnetClassSpec: capz.VnetClassSpec{
						CIDRBlocks: virtualNetworkAddressPrefixes,
					},
				},
				APIServerLB:            &apiServerLB,
				ControlPlaneOutboundLB: controlPlaneOutboundLB,
				Subnets:                subnetSpec,
				PrivateDNSZone:         &privateDNSZoneMode,
			},
		},
	}

	// We are maintaining a fork of CAPZ for azurestack. The only API difference
	// is the ARMEndpoint field, so we can use the CAPZ cluster object, and if
	// running on ASH convert to the fork API, and add the field.
	var cluster client.Object
	if !strings.EqualFold(azEnv, string(azure.StackCloud)) {
		azureCluster.SetGroupVersionKind(capz.GroupVersion.WithKind("AzureCluster"))
		cluster = azureCluster
	} else {
		var ashCluster capzash.AzureCluster
		if err := deepCopy(azureCluster, &ashCluster); err != nil {
			return nil, fmt.Errorf("failed to convert azureCluster to azure-stack cluster: %w", err)
		}
		ashCluster.Spec.ARMEndpoint = installConfig.Config.Azure.ARMEndpoint
		ashCluster.SetGroupVersionKind(capzash.GroupVersion.WithKind("AzureCluster"))
		cluster = &ashCluster
	}

	manifests = append(manifests, &asset.RuntimeFile{
		Object: cluster,
		File:   asset.File{Filename: "02_azure-cluster.yaml"},
	})

	id := &capz.AzureClusterIdentity{
		ObjectMeta: metav1.ObjectMeta{
			Name:      clusterID.InfraID,
			Namespace: capiutils.Namespace,
		},
		Spec: capz.AzureClusterIdentitySpec{
			AllowedNamespaces: &capz.AllowedNamespaces{}, // Allow all namespaces.
			ClientID:          session.Credentials.ClientID,
			TenantID:          session.Credentials.TenantID,
		},
	}

	switch session.AuthType {
	case azic.ManagedIdentityAuth:
		id.Spec.Type = capz.UserAssignedMSI
	case azic.ClientSecretAuth:
		id.Spec.Type = capz.ServicePrincipal
		azureClientSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      clusterID.InfraID + "-azure-client-secret",
				Namespace: capiutils.Namespace,
			},
			StringData: map[string]string{
				"clientSecret": session.Credentials.ClientSecret,
			},
		}
		azureClientSecret.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
		manifests = append(manifests, &asset.RuntimeFile{
			Object: azureClientSecret,
			File:   asset.File{Filename: "01_azure-client-secret.yaml"},
		})

		id.Spec.ClientSecret = corev1.SecretReference{
			Name:      azureClientSecret.Name,
			Namespace: azureClientSecret.Namespace,
		}
	case azic.ClientCertificateAuth:
		id.Spec.Type = capz.ServicePrincipalCertificate
		id.Spec.CertPath = session.Credentials.ClientCertificatePath
	}

	id.SetGroupVersionKind(capz.GroupVersion.WithKind("AzureClusterIdentity"))
	manifests = append(manifests, &asset.RuntimeFile{
		Object: id,
		File:   asset.File{Filename: "01_azure-cluster-controller-identity-default.yaml"},
	})

	return &capiutils.GenerateClusterAssetsOutput{
		Manifests: manifests,
		InfrastructureRefs: []*corev1.ObjectReference{
			{
				APIVersion: capz.GroupVersion.String(),
				Kind:       "AzureCluster",
				Name:       azureCluster.Name,
				Namespace:  azureCluster.Namespace,
			},
		},
	}, nil
}

func getSubnetSpec(installConfig *installconfig.InstallConfig, controlPlaneSubnet, computeSubnet string, securityGroup capz.SecurityGroup, addressFamilySubnets *azure.AddressFamilySubnets, nodeSubnetID string, infraID string, zones []string) ([]capz.SubnetSpec, error) {
	ipv4Subnets := addressFamilySubnets.GetIPv4AdditionalSubnets()
	ipv6Subnets := addressFamilySubnets.GetIPv6AdditionalSubnets()

	ipv4ComputeSubnets := addressFamilySubnets.GetIPv4ComputeSubnets()
	ipv6ComputeSubnets := addressFamilySubnets.GetIPv6ComputeSubnets()

	ipv4ControlPlaneCIDRBlocks := addressFamilySubnets.GetIPv4ControlPlaneCIDRBlocks()
	var controlPlaneCIDRBlocks []string
	if ipv4ControlPlaneCIDRBlocks != "" {
		controlPlaneCIDRBlocks = append(controlPlaneCIDRBlocks, ipv4ControlPlaneCIDRBlocks)
	}

	ipv6ControlPlaneCIDRBlocks := addressFamilySubnets.GetIPv6ControlPlaneCIDRBlocks()
	if ipv6ControlPlaneCIDRBlocks != "" {
		controlPlaneCIDRBlocks = append(controlPlaneCIDRBlocks, ipv6ControlPlaneCIDRBlocks)
	}

	ipv4ComputeCIDRBlocks := addressFamilySubnets.GetIPv4ComputeCIDRBlocks()
	ipv6ComputeCIDRBlocks := addressFamilySubnets.GetIPv6ComputeCIDRBlocks()
	computeCIDRBlocks := ipv4ComputeCIDRBlocks
	if len(ipv6ComputeCIDRBlocks) > 0 {
		computeCIDRBlocks = append(computeCIDRBlocks, ipv6ComputeCIDRBlocks...)
	}

	// Set default control plane subnets for default installs.
	defaultControlPlaneSubnet := capz.Subnets{
		{
			SubnetClassSpec: capz.SubnetClassSpec{
				Name:       controlPlaneSubnet,
				Role:       capz.SubnetControlPlane,
				CIDRBlocks: controlPlaneCIDRBlocks,
			},
			SecurityGroup: securityGroup,
		},
	}
	defaultComputeSubnetSpec := capz.SubnetSpec{
		ID: nodeSubnetID,
		SubnetClassSpec: capz.SubnetClassSpec{
			Name:       computeSubnet,
			Role:       capz.SubnetNode,
			CIDRBlocks: computeCIDRBlocks,
		},
		SecurityGroup: securityGroup,
	}

	subnetSpec := []capz.SubnetSpec{}
	subnetsCount := max(len(ipv4Subnets), len(ipv6Subnets))
	for i := 0; i < subnetsCount; i++ {
		spec := capz.SubnetSpec{
			SubnetClassSpec: capz.SubnetClassSpec{
				Name: fmt.Sprintf("subnet_%02d", i),
				Role: capz.SubnetNode,
			},
			SecurityGroup: securityGroup,
		}
		if nodeSubnetID != "" {
			spec.ID = nodeSubnetID
		}
		var cidrBlocks []string
		if i < len(ipv4Subnets) {
			cidrBlocks = append(cidrBlocks, ipv4Subnets[i].String())
		}
		if i < len(ipv6Subnets) {
			cidrBlocks = append(cidrBlocks, ipv6Subnets[i].String())
		}
		spec.CIDRBlocks = cidrBlocks
		subnetSpec = append(subnetSpec, spec)
	}

	hasControlPlaneSubnet := false
	hasComputePlaneSubnet := false
	// Add the user specified subnets to the spec.
	// For single zone, alter the compute subnet to have a NATGateway and add default control plane subnet
	// configuration.
	zoneIndex := 0
	singleZoneNatGateway := false
	allSubnets := installConfig.Config.Azure.Subnets
	sort.Slice(allSubnets, func(i, j int) bool {
		return allSubnets[i].Name < allSubnets[j].Name
	})
	// Determine whether a dedicated node subnet exists. A cluster-role subnet is only
	// treated as the node subnet when none does, matching machine selection. This
	// governs NAT gateway attachment below so the cluster subnet never claims a
	// gateway (or a zone slot) ahead of an explicit node subnet.
	hasDedicatedNodeSubnet := false
	for _, spec := range allSubnets {
		if spec.Role == capz.SubnetNode {
			hasDedicatedNodeSubnet = true
			break
		}
	}
	for index, spec := range allSubnets {
		subnet, err := getSubnet(installConfig, spec.Role, spec.Name)
		if err != nil {
			return nil, err
		}
		addresses, err := getSubnetAddressPrefixes(subnet)
		if err != nil {
			return nil, err
		}
		stringAddress := stringifyAddressPrefixes(addresses)
		specGen := capz.SubnetSpec{
			ID: *subnet.ID,
			SubnetClassSpec: capz.SubnetClassSpec{
				Name:       spec.Name,
				Role:       spec.Role,
				CIDRBlocks: stringAddress,
			},
			SecurityGroup: securityGroup,
		}

		// A cluster-role subnet only acts as the node subnet when no dedicated node
		// subnet exists. When a dedicated node subnet is present, the cluster subnet
		// serves the control plane and is excluded from NAT gateway zone assignment,
		// so it does not consume a zone slot and shift the zones assigned to node
		// subnets (which must stay consistent with GenerateZonesSubnetMap worker
		// placement).
		isEffectiveNodeSubnet := spec.Role == capz.SubnetNode || (spec.Role == capz.SubnetCluster && !hasDedicatedNodeSubnet)
		if installConfig.Config.Azure.OutboundType == azure.NATGatewayMultiZoneOutboundType && isEffectiveNodeSubnet {
			specGen.NatGateway = capz.NatGateway{
				NatGatewayIP: capz.PublicIPSpec{
					Name: fmt.Sprintf("%s-publicip-%d", infraID, index),
				},
				NatGatewayClassSpec: capz.NatGatewayClassSpec{Name: fmt.Sprintf("%s-natgw-%d", infraID, index)},
				Zones:               []string{zones[zoneIndex]},
			}
			zoneIndex++
			if zoneIndex == len(zones) {
				zoneIndex = 0
			}
		} else if installConfig.Config.Azure.OutboundType == azure.NATGatewaySingleZoneOutboundType && isEffectiveNodeSubnet && !singleZoneNatGateway {
			specGen.NatGateway = capz.NatGateway{
				NatGatewayIP: capz.PublicIPSpec{
					Name: fmt.Sprintf("%s-publicip-%d", infraID, index),
				},
				NatGatewayClassSpec: capz.NatGatewayClassSpec{Name: fmt.Sprintf("%s-natgw-%d", infraID, index)},
			}
			singleZoneNatGateway = true
		}
		hasControlPlaneSubnet = hasControlPlaneSubnet || spec.Role == capz.SubnetControlPlane || spec.Role == capz.SubnetCluster
		hasComputePlaneSubnet = hasComputePlaneSubnet || spec.Role == capz.SubnetNode || spec.Role == capz.SubnetCluster
		subnetSpec = append(subnetSpec, specGen)
	}
	zoneIndex = 0
	// Make sure there's at least one subnet for compute and control plane.
	// Ordinary installs will get the default setup.
	if !hasComputePlaneSubnet {
		// For single zone, add a NAT gateway to the default value.
		if installConfig.Config.Azure.OutboundType == azure.NATGatewayMultiZoneOutboundType {
			for index, subnet := range ipv4ComputeSubnets {
				name := fmt.Sprintf("%s-%d", computeSubnet, index+1)
				if index == 0 {
					name = computeSubnet
				}
				specSubnet := capz.SubnetSpec{
					SubnetClassSpec: capz.SubnetClassSpec{
						Name: name,
						Role: capz.SubnetNode,
						CIDRBlocks: []string{
							subnet.String(),
						},
					},
					NatGateway: capz.NatGateway{
						NatGatewayClassSpec: capz.NatGatewayClassSpec{Name: fmt.Sprintf("%s-natgw-%d", infraID, index)},
						Zones:               []string{zones[zoneIndex]},
					},
					SecurityGroup: securityGroup,
				}
				if index < len(ipv6ComputeSubnets) {
					specSubnet.SubnetClassSpec.CIDRBlocks = append(specSubnet.SubnetClassSpec.CIDRBlocks, ipv6ComputeSubnets[index].String())
				}
				zoneIndex++
				if zoneIndex == len(zones) {
					zoneIndex = 0
				}
				subnetSpec = append(subnetSpec, specSubnet)
			}
		} else {
			if installConfig.Config.Azure.OutboundType == azure.NATGatewaySingleZoneOutboundType {
				defaultComputeSubnetSpec.NatGateway = capz.NatGateway{
					NatGatewayClassSpec: capz.NatGatewayClassSpec{Name: fmt.Sprintf("%s-natgw", infraID)},
				}
			}
			subnetSpec = append(subnetSpec, defaultComputeSubnetSpec)
		}
	}
	if !hasControlPlaneSubnet {
		subnetSpec = append(subnetSpec, defaultControlPlaneSubnet...)
	}
	return subnetSpec, nil
}

func getLBIP(subnets []*net.IPNet, installConfig *installconfig.InstallConfig) (string, error) {
	lbip := defaultInternalLBIPAddress
	lbip = getIPWithinCIDR(subnets, lbip)

	var controlPlaneSub string
	for _, subnet := range installConfig.Config.Azure.Subnets {
		if subnet.Role == capz.SubnetControlPlane {
			controlPlaneSub = subnet.Name
			break
		}
		if subnet.Role == capz.SubnetCluster {
			controlPlaneSub = subnet.Name
		}
	}

	if controlPlaneSub != "" {
		client, err := installConfig.Azure.Client()
		if err != nil {
			return "", fmt.Errorf("failed to get azure client: %w", err)
		}
		ctx := context.TODO()
		controlPlaneSubnet, err := client.GetControlPlaneSubnet(ctx, installConfig.Config.Azure.NetworkResourceGroupName, installConfig.Config.Azure.VirtualNetwork, controlPlaneSub)
		if err != nil || controlPlaneSubnet == nil {
			return "", fmt.Errorf("failed to get azure control plane subnet: %w", err)
		} else if controlPlaneSubnet.AddressPrefixes == nil && controlPlaneSubnet.AddressPrefix == nil {
			return "", fmt.Errorf("failed to get azure control plane subnet addresses: %w", err)
		}
		subnetList := []*net.IPNet{}
		if controlPlaneSubnet.AddressPrefixes != nil {
			for _, sub := range *controlPlaneSubnet.AddressPrefixes {
				_, ipnet, err := net.ParseCIDR(sub)
				if err != nil {
					return "", fmt.Errorf("failed to get translate azure control plane subnet addresses: %w", err)
				}
				subnetList = append(subnetList, ipnet)
			}
		}

		if controlPlaneSubnet.AddressPrefix != nil {
			_, ipnet, err := net.ParseCIDR(*controlPlaneSubnet.AddressPrefix)
			if err != nil {
				return "", fmt.Errorf("failed to get translate azure control plane subnet address prefix: %w", err)
			}
			subnetList = append(subnetList, ipnet)
		}
		if lbip == "" {
			lbip = defaultInternalLBIPAddress
		}
		lbip = getIPWithinCIDR(subnetList, lbip)
	}
	return lbip, nil
}

func getSubnet(installConfig *installconfig.InstallConfig, subnetType capz.SubnetRole, subnetName string) (*aznetwork.Subnet, error) {
	var subnet *aznetwork.Subnet

	azClient, err := installConfig.Azure.Client()
	if err != nil {
		return nil, fmt.Errorf("failed to get azure client: %w", err)
	}
	ctx := context.TODO()

	switch subnetType {
	case capz.SubnetControlPlane, capz.SubnetCluster:
		subnet, err = azClient.GetControlPlaneSubnet(ctx,
			installConfig.Config.Azure.NetworkResourceGroupName,
			installConfig.Config.Azure.VirtualNetwork,
			subnetName,
		)
	case capz.SubnetNode:
		subnet, err = azClient.GetComputeSubnet(ctx,
			installConfig.Config.Azure.NetworkResourceGroupName,
			installConfig.Config.Azure.VirtualNetwork,
			subnetName,
		)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get subnet: %w", err)
	}
	if subnet == nil {
		return nil, fmt.Errorf("failed to get subnet")
	}
	if subnet.AddressPrefixes == nil && subnet.AddressPrefix == nil {
		return nil, fmt.Errorf("failed to get subnet addresses: %w", err)
	}
	return subnet, nil
}

func getSubnetAddressPrefixes(subnet *aznetwork.Subnet) ([]*net.IPNet, error) {
	subnetList := []*net.IPNet{}
	if subnet.AddressPrefixes != nil {
		for _, sub := range *subnet.AddressPrefixes {
			_, ipnet, err := net.ParseCIDR(sub)
			if err != nil {
				return subnetList, fmt.Errorf("failed to get translate azure subnet addresses: %w", err)
			}
			subnetList = append(subnetList, ipnet)
		}
	}
	if subnet.AddressPrefix != nil {
		_, ipnet, err := net.ParseCIDR(*subnet.AddressPrefix)
		if err != nil {
			return subnetList, fmt.Errorf("failed to get translate azure subnet address prefix: %w", err)
		}
		subnetList = append(subnetList, ipnet)
	}

	return subnetList, nil
}

func stringifyAddressPrefixes(addressPrefixes []*net.IPNet) []string {
	strAddressPrefixes := []string{}
	for _, addressPrefix := range addressPrefixes {
		strAddressPrefixes = append(strAddressPrefixes, addressPrefix.String())
	}
	return strAddressPrefixes
}

func getVirtualNetworkAddressPrefixes(cidrs []ipnet.IPNet) []string {
	virtualNetworkAddressPrefixes := make([]string, 0)
	for _, cidr := range cidrs {
		virtualNetworkAddressPrefixes = append(virtualNetworkAddressPrefixes, cidr.String())
	}

	return virtualNetworkAddressPrefixes
}

// getIPWithinCIDR returns a non-reserved address from a subnet matching ip's
// address family, or an empty string when no matching subnet can provide one.
func getIPWithinCIDR(subnets []*net.IPNet, ip string) string {
	parsed := net.ParseIP(ip)
	if len(subnets) == 0 || parsed == nil {
		return ""
	}
	// Check if default lbip is within control plane network.
	// If not in control plane network, assign the first non-reserved IP in the CIDR to lbip.
	var network *net.IPNet
	for _, subnet := range subnets {
		if subnet == nil || len(subnet.IP) == 0 || !sameIPFamily(parsed, subnet.IP) {
			continue
		}
		if network == nil {
			network = subnet
		}
		if subnet.Contains(parsed) {
			return ip
		}
	}
	if network == nil {
		return ""
	}
	// Since the first 4 IP of the subnets are usually reserved[1], pick the next one that's available in the CIDR.
	// [1] - https://learn.microsoft.com/en-us/azure/virtual-network/ip-services/private-ip-addresses#allocation-method
	ipSubnets, ok := addIPOffset(network.IP, 4)
	if !ok || !network.Contains(ipSubnets) {
		return ""
	}
	return ipSubnets.String()
}

func sameIPFamily(first, second net.IP) bool {
	if first == nil || second == nil {
		return false
	}
	return (first.To4() != nil) == (second.To4() != nil)
}

func addIPOffset(ip net.IP, offset uint64) (net.IP, bool) {
	if len(ip) == 0 {
		return nil, false
	}
	result := append(net.IP(nil), ip...)
	remaining := offset
	for i := len(result) - 1; i >= 0 && remaining > 0; i-- {
		sum := uint64(result[i]) + remaining
		result[i] = byte(sum)
		remaining = sum >> 8
	}
	return result, remaining == 0
}

// getNextAvailableIPForLoadBalancer returns the next available IP address
// for the internal load balancer, based on the control plane subnet's
// address prefixes and the existing load balancer IP.
func getNextAvailableIPForLoadBalancer(ctx context.Context, installConfig *installconfig.InstallConfig, cidrs []ipnet.IPNet, lbip string) (string, error) {
	parsedLBIP := net.ParseIP(lbip)
	if parsedLBIP == nil {
		return "", fmt.Errorf("invalid load balancer IP %q", lbip)
	}

	client, err := installConfig.Azure.Client()
	if err != nil {
		return "", fmt.Errorf("failed to get azure client: %w", err)
	}
	networkResourceGroupName := installConfig.Config.Azure.NetworkResourceGroupName
	virtualNetworkName := installConfig.Config.Azure.VirtualNetwork
	machineCidr := make([]types.MachineNetworkEntry, 0, len(cidrs))
	for _, cidr := range cidrs {
		machineCidr = append(machineCidr, types.MachineNetworkEntry{CIDR: cidr})
	}
	var cpSubnet string
	for _, subnetSpec := range installConfig.Config.Azure.Subnets {
		if subnetSpec.Role == capz.SubnetControlPlane {
			cpSubnet = subnetSpec.Name
		}
	}
	if cpSubnet == "" {
		for _, subnetSpec := range installConfig.Config.Azure.Subnets {
			if subnetSpec.Role == capz.SubnetCluster {
				cpSubnet = subnetSpec.Name
			}
		}
	}
	if cpSubnet != "" {
		controlPlane, err := client.GetControlPlaneSubnet(ctx, networkResourceGroupName, virtualNetworkName, cpSubnet)
		if err != nil {
			return "", fmt.Errorf("failed to get control plane subnet: %w", err)
		}
		if controlPlane.AddressPrefix == nil && controlPlane.AddressPrefixes == nil {
			return "", errors.New("failed to get control plane subnet addresses")
		}
		prefixes := []*ipnet.IPNet{}
		if controlPlane.AddressPrefixes != nil {
			for _, sub := range *controlPlane.AddressPrefixes {
				ipnet, err := ipnet.ParseCIDR(sub)
				if err != nil {
					return "", fmt.Errorf("failed to get translate azure control plane subnet addresses: %w", err)
				}
				prefixes = append(prefixes, ipnet)
			}
		}

		if controlPlane.AddressPrefix != nil {
			ipnet, err := ipnet.ParseCIDR(*controlPlane.AddressPrefix)
			if err != nil {
				return "", fmt.Errorf("failed to get translate azure control plane subnet address prefix: %w", err)
			}
			prefixes = append(prefixes, ipnet)
		}
		cidrRange := []types.MachineNetworkEntry{}
		for _, prefix := range prefixes {
			if prefix != nil {
				cidrRange = append(cidrRange, types.MachineNetworkEntry{CIDR: *prefix})
			}
		}
		machineCidr = cidrRange
	}
	if len(machineCidr) == 0 {
		return "", errors.New("no machine network CIDRs available for load balancer selection")
	}
	sameFamilyCIDRs := make([]types.MachineNetworkEntry, 0, len(machineCidr))
	for _, cidr := range machineCidr {
		if sameIPFamily(parsedLBIP, cidr.CIDR.IP) {
			sameFamilyCIDRs = append(sameFamilyCIDRs, cidr)
		}
	}
	if len(sameFamilyCIDRs) == 0 {
		return "", fmt.Errorf("no machine network CIDRs match the address family of load balancer IP %s", lbip)
	}
	machineCidr = sameFamilyCIDRs

	// AzureStack does not support the call to CheckIPAddressAvailability.
	if installConfig.Azure.CloudName == azure.StackCloud {
		cidr := machineCidr[0]
		if cidr.CIDR.Contains(net.ParseIP(lbip)) {
			return lbip, nil
		}
		ipSubnets, ok := addIPOffset(cidr.CIDR.IP, 4)
		if !ok || !cidr.CIDR.Contains(ipSubnets) {
			return "", fmt.Errorf("unable to select an Azure Stack load balancer IP from machine network CIDR %s", cidr.CIDR.String())
		}
		return ipSubnets.String(), nil
	}
	availableIP, err := client.CheckIPAddressAvailability(ctx, networkResourceGroupName, virtualNetworkName, lbip)
	if err != nil {
		return "", fmt.Errorf("failed to get azure ip availability: %w", err)
	}
	if availableIP == nil {
		return "", errors.New("failed to get available IP in given machine network: this error may be caused by lack of necessary permissions")
	}
	ipAvail := *availableIP
	if ipAvail.Available != nil && *ipAvail.Available {
		for _, cidrRange := range machineCidr {
			if cidrRange.CIDR.Contains(net.ParseIP(lbip)) {
				return lbip, nil
			}
		}
	}
	if ipAvail.AvailableIPAddresses == nil || len(*ipAvail.AvailableIPAddresses) == 0 {
		return "", fmt.Errorf("failed to get an available IP in given virtual network for LB: this error may be caused by lack of necessary permissions")
	}
	for _, ip := range *ipAvail.AvailableIPAddresses {
		parsedIP := net.ParseIP(ip)
		if !sameIPFamily(parsedLBIP, parsedIP) {
			continue
		}
		for _, cidrRange := range machineCidr {
			if cidrRange.CIDR.Contains(parsedIP) {
				return ip, nil
			}
		}
	}
	return "", fmt.Errorf("failed to get an IP that's available and in the given machine network: this error may be caused by lack of necessary permissions")
}

func deepCopy(src, dst interface{}) error {
	bytes, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return json.Unmarshal(bytes, dst)
}
