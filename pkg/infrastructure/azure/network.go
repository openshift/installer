package azure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v4"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork/v2"
	capz "sigs.k8s.io/cluster-api-provider-azure/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openshift/installer/pkg/asset/manifests/capiutils"
)

type lbInput struct {
	loadBalancerName       string
	infraID                string
	region                 string
	resourceGroup          string
	subscriptionID         string
	frontendIPConfigName   string
	backendAddressPoolName string
	idPrefix               string
	lbClient               *armnetwork.LoadBalancersClient
	tags                   map[string]*string
	isDualstack            bool
}

type pipInput struct {
	infraID       string
	name          string
	region        string
	resourceGroup string
	pipClient     *armnetwork.PublicIPAddressesClient
	tags          map[string]*string
	ipversion     armnetwork.IPVersion
}

type vmInput struct {
	infraID             string
	resourceGroup       string
	ids                 []string
	backendAddressPools []*armnetwork.BackendAddressPool
	vmClient            *armcompute.VirtualMachinesClient
	nicClient           *armnetwork.InterfacesClient
}

type securityGroupInput struct {
	resourceGroupName    string
	securityGroupName    string
	securityRuleName     string
	securityRulePort     string
	networkClientFactory *armnetwork.ClientFactory
}

type inboundNatRuleInput struct {
	resourceGroupName    string
	loadBalancerName     string
	bootstrapNicName     string
	frontendIPConfigID   string
	inboundNatRuleID     string
	inboundNatRuleName   string
	inboundNatRulePort   int32
	networkClientFactory *armnetwork.ClientFactory
}

func createPublicIP(ctx context.Context, in *pipInput) (*armnetwork.PublicIPAddress, error) {
	properties := &armnetwork.PublicIPAddressPropertiesFormat{
		PublicIPAddressVersion:   to.Ptr(in.ipversion),
		PublicIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodStatic),
	}
	if in.infraID != "" {
		properties.DNSSettings = &armnetwork.PublicIPAddressDNSSettings{
			DomainNameLabel: to.Ptr(in.infraID),
		}
	}
	pollerResp, err := in.pipClient.BeginCreateOrUpdate(
		ctx,
		in.resourceGroup,
		in.name,
		armnetwork.PublicIPAddress{
			Name:     to.Ptr(in.name),
			Location: to.Ptr(in.region),
			SKU: &armnetwork.PublicIPAddressSKU{
				Name: to.Ptr(armnetwork.PublicIPAddressSKUNameStandard),
				Tier: to.Ptr(armnetwork.PublicIPAddressSKUTierRegional),
			},
			Properties: properties,
			Tags:       in.tags,
		},
		nil,
	)
	if err != nil {
		return nil, err
	}

	resp, err := pollerResp.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &resp.PublicIPAddress, nil
}

func createAPILoadBalancer(ctx context.Context, pip, pipv6 *armnetwork.PublicIPAddress, in *lbInput) (*armnetwork.LoadBalancer, error) {
	probeName := "api-probe"
	frontendIPv4Name := to.Ptr(fmt.Sprintf("%s-v4", in.frontendIPConfigName))
	frontendIPv6Name := to.Ptr(fmt.Sprintf("%s-IPv6", in.frontendIPConfigName))
	loadBalancer := armnetwork.LoadBalancer{
		Location: to.Ptr(in.region),
		SKU: &armnetwork.LoadBalancerSKU{
			Name: to.Ptr(armnetwork.LoadBalancerSKUNameStandard),
			Tier: to.Ptr(armnetwork.LoadBalancerSKUTierRegional),
		},
		Properties: &armnetwork.LoadBalancerPropertiesFormat{
			FrontendIPConfigurations: []*armnetwork.FrontendIPConfiguration{
				{
					Name: frontendIPv4Name,
					Properties: &armnetwork.FrontendIPConfigurationPropertiesFormat{
						PrivateIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodDynamic),
						PublicIPAddress:           pip,
					},
				},
			},
			BackendAddressPools: []*armnetwork.BackendAddressPool{
				{
					Name: &in.backendAddressPoolName,
				},
			},
			Probes: []*armnetwork.Probe{
				{
					Name: &probeName,
					Properties: &armnetwork.ProbePropertiesFormat{
						Protocol:          to.Ptr(armnetwork.ProbeProtocolHTTPS),
						Port:              to.Ptr[int32](6443),
						IntervalInSeconds: to.Ptr[int32](5),
						ProbeThreshold:    to.Ptr[int32](2),
						RequestPath:       to.Ptr("/readyz"),
					},
				},
			},
			LoadBalancingRules: []*armnetwork.LoadBalancingRule{
				{
					Name: to.Ptr("api-v4"),
					Properties: &armnetwork.LoadBalancingRulePropertiesFormat{
						Protocol:             to.Ptr(armnetwork.TransportProtocolTCP),
						FrontendPort:         to.Ptr[int32](6443),
						BackendPort:          to.Ptr[int32](6443),
						IdleTimeoutInMinutes: to.Ptr[int32](30),
						EnableFloatingIP:     to.Ptr(false),
						LoadDistribution:     to.Ptr(armnetwork.LoadDistributionDefault),
						FrontendIPConfiguration: &armnetwork.SubResource{
							ID: to.Ptr(fmt.Sprintf("/%s/%s/frontendIPConfigurations/%s", in.idPrefix, in.loadBalancerName, *frontendIPv4Name)),
						},
						BackendAddressPool: &armnetwork.SubResource{
							ID: to.Ptr(fmt.Sprintf("/%s/%s/backendAddressPools/%s", in.idPrefix, in.loadBalancerName, in.backendAddressPoolName)),
						},
						Probe: &armnetwork.SubResource{
							ID: to.Ptr(fmt.Sprintf("/%s/%s/probes/%s", in.idPrefix, in.loadBalancerName, probeName)),
						},
					},
				},
			},
		},
		Tags: in.tags,
	}
	if in.isDualstack {
		loadBalancer.Properties.FrontendIPConfigurations = append(loadBalancer.Properties.FrontendIPConfigurations,
			&armnetwork.FrontendIPConfiguration{
				Name: frontendIPv6Name,
				Properties: &armnetwork.FrontendIPConfigurationPropertiesFormat{
					PrivateIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodDynamic),
					PrivateIPAddressVersion:   to.Ptr(armnetwork.IPVersionIPv6),
					PublicIPAddress:           pipv6,
				},
			})
		backendAddressPoolsv6 := []*armnetwork.BackendAddressPool{
			{Name: to.Ptr(fmt.Sprintf("%s-IPv6", in.backendAddressPoolName))},
			{Name: to.Ptr(fmt.Sprintf("%s-outbound-lb-outboundBackendPool-IPv6", in.backendAddressPoolName))},
		}
		loadBalancer.Properties.BackendAddressPools = append(loadBalancer.Properties.BackendAddressPools, backendAddressPoolsv6...)
		loadBalancerv6Rule := armnetwork.LoadBalancingRule{
			Name: to.Ptr("api-IPv6"),
			Properties: &armnetwork.LoadBalancingRulePropertiesFormat{
				DisableOutboundSnat:  to.Ptr(true),
				Protocol:             to.Ptr(armnetwork.TransportProtocolTCP),
				FrontendPort:         to.Ptr[int32](6443),
				BackendPort:          to.Ptr[int32](6443),
				IdleTimeoutInMinutes: to.Ptr[int32](30),
				EnableFloatingIP:     to.Ptr(false),
				LoadDistribution:     to.Ptr(armnetwork.LoadDistributionDefault),
				FrontendIPConfiguration: &armnetwork.SubResource{
					ID: to.Ptr(fmt.Sprintf("/%s/%s/frontendIPConfigurations/%s", in.idPrefix, in.loadBalancerName, *frontendIPv6Name)),
				},
				BackendAddressPool: &armnetwork.SubResource{
					ID: to.Ptr(fmt.Sprintf("/%s/%s/backendAddressPools/%s", in.idPrefix, in.loadBalancerName, fmt.Sprintf("%s-IPv6", in.backendAddressPoolName))),
				},
				Probe: &armnetwork.SubResource{
					ID: to.Ptr(fmt.Sprintf("/%s/%s/probes/%s", in.idPrefix, in.loadBalancerName, probeName)),
				},
			},
		}
		loadBalancer.Properties.LoadBalancingRules = append(loadBalancer.Properties.LoadBalancingRules, &loadBalancerv6Rule)
		loadBalancer.Properties.OutboundRules = append(loadBalancer.Properties.OutboundRules, &armnetwork.OutboundRule{
			Name: to.Ptr("OutboundNATRulev6"),
			Properties: &armnetwork.OutboundRulePropertiesFormat{
				Protocol: to.Ptr(armnetwork.LoadBalancerOutboundRuleProtocolAll),
				FrontendIPConfigurations: []*armnetwork.SubResource{
					{
						ID: to.Ptr(fmt.Sprintf("/%s/%s/frontendIPConfigurations/%s", in.idPrefix, in.loadBalancerName, *frontendIPv6Name)),
					},
				},
				BackendAddressPool: &armnetwork.SubResource{
					ID: to.Ptr(fmt.Sprintf("/%s/%s/backendAddressPools/%s", in.idPrefix, in.loadBalancerName, fmt.Sprintf("%s-outbound-lb-outboundBackendPool-IPv6", in.backendAddressPoolName))),
				},
			},
		})
	}
	pollerResp, err := in.lbClient.BeginCreateOrUpdate(ctx,
		in.resourceGroup,
		in.loadBalancerName,
		loadBalancer, nil)

	if err != nil {
		return nil, fmt.Errorf("cannot create load balancer: %w", err)
	}

	resp, err := pollerResp.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &resp.LoadBalancer, nil
}

func updateOutboundLoadBalancerToAPILoadBalancer(ctx context.Context, pip, pipv6 *armnetwork.PublicIPAddress, in *lbInput) (*armnetwork.LoadBalancer, error) {
	probeName := "api-probe"

	// Get the CAPI-created outbound load balancer so we can modify it.
	extLB, err := in.lbClient.Get(ctx, in.resourceGroup, in.loadBalancerName, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get external load balancer: %w", err)
	}
	if extLB.Properties == nil {
		return nil, fmt.Errorf("external load balancer %s has no properties", in.loadBalancerName)
	}

	// Get the existing frontend configuration and backend address pool and
	// create an additional frontend configuration and backend address
	// pool. Use the newly created public IP address with the additional
	// configuration so we can setup load balancing rules for the external
	// API server.
	extLB.Properties.FrontendIPConfigurations = append(extLB.Properties.FrontendIPConfigurations,
		&armnetwork.FrontendIPConfiguration{
			Name: to.Ptr(fmt.Sprintf("%s-v4", in.frontendIPConfigName)),
			Properties: &armnetwork.FrontendIPConfigurationPropertiesFormat{
				PrivateIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodDynamic),
				PublicIPAddress:           pip,
			},
		})
	if in.isDualstack {
		extLB.Properties.FrontendIPConfigurations = append(extLB.Properties.FrontendIPConfigurations,
			&armnetwork.FrontendIPConfiguration{
				Name: to.Ptr(fmt.Sprintf("%s-IPv6", in.frontendIPConfigName)),
				Properties: &armnetwork.FrontendIPConfigurationPropertiesFormat{
					PrivateIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodDynamic),
					PublicIPAddress:           pipv6,
				},
			})
	}
	extLB.Properties.BackendAddressPools = append(extLB.Properties.BackendAddressPools,
		&armnetwork.BackendAddressPool{
			Name: &in.backendAddressPoolName,
		})

	// Add IPv4 load balancing rule
	loadBalancerv4Rule := armnetwork.LoadBalancingRule{
		Name: to.Ptr("api-v4"),
		Properties: &armnetwork.LoadBalancingRulePropertiesFormat{
			Protocol:             to.Ptr(armnetwork.TransportProtocolTCP),
			FrontendPort:         to.Ptr[int32](6443),
			BackendPort:          to.Ptr[int32](6443),
			IdleTimeoutInMinutes: to.Ptr[int32](30),
			EnableFloatingIP:     to.Ptr(false),
			LoadDistribution:     to.Ptr(armnetwork.LoadDistributionDefault),
			FrontendIPConfiguration: &armnetwork.SubResource{
				ID: to.Ptr(fmt.Sprintf("/%s/%s/frontendIPConfigurations/%s-v4", in.idPrefix, in.loadBalancerName, in.frontendIPConfigName)),
			},
			BackendAddressPool: &armnetwork.SubResource{
				ID: to.Ptr(fmt.Sprintf("/%s/%s/backendAddressPools/%s", in.idPrefix, in.loadBalancerName, in.backendAddressPoolName)),
			},
			Probe: &armnetwork.SubResource{
				ID: to.Ptr(fmt.Sprintf("/%s/%s/probes/%s", in.idPrefix, in.loadBalancerName, probeName)),
			},
		},
	}
	if in.isDualstack {
		loadBalancerv4Rule.Properties.DisableOutboundSnat = to.Ptr(true)
	}
	extLB.Properties.LoadBalancingRules = append(extLB.Properties.LoadBalancingRules, &loadBalancerv4Rule)

	if in.isDualstack {
		frontendIPv6Name := to.Ptr(fmt.Sprintf("%s-IPv6", in.frontendIPConfigName))
		backendAddressPoolsv6 := []*armnetwork.BackendAddressPool{
			{Name: to.Ptr(fmt.Sprintf("%s-IPv6", in.backendAddressPoolName))},
			{Name: to.Ptr(fmt.Sprintf("%s-outbound-lb-outboundBackendPool-IPv6", in.backendAddressPoolName))},
		}
		extLB.Properties.BackendAddressPools = append(extLB.Properties.BackendAddressPools,
			backendAddressPoolsv6...)
		loadBalancerv6Rule := armnetwork.LoadBalancingRule{
			Name: to.Ptr("api-IPv6"),
			Properties: &armnetwork.LoadBalancingRulePropertiesFormat{
				DisableOutboundSnat:  to.Ptr(true),
				Protocol:             to.Ptr(armnetwork.TransportProtocolTCP),
				FrontendPort:         to.Ptr[int32](6443),
				BackendPort:          to.Ptr[int32](6443),
				IdleTimeoutInMinutes: to.Ptr[int32](30),
				EnableFloatingIP:     to.Ptr(false),
				LoadDistribution:     to.Ptr(armnetwork.LoadDistributionDefault),
				FrontendIPConfiguration: &armnetwork.SubResource{
					ID: to.Ptr(fmt.Sprintf("/%s/%s/frontendIPConfigurations/%s", in.idPrefix, in.loadBalancerName, *frontendIPv6Name)),
				},
				BackendAddressPool: &armnetwork.SubResource{
					ID: to.Ptr(fmt.Sprintf("/%s/%s/backendAddressPools/%s", in.idPrefix, in.loadBalancerName, fmt.Sprintf("%s-IPv6", in.backendAddressPoolName))),
				},
				Probe: &armnetwork.SubResource{
					ID: to.Ptr(fmt.Sprintf("/%s/%s/probes/%s", in.idPrefix, in.loadBalancerName, probeName)),
				},
			},
		}
		extLB.Properties.LoadBalancingRules = append(extLB.Properties.LoadBalancingRules, &loadBalancerv6Rule)
		extLB.Properties.OutboundRules = append(extLB.Properties.OutboundRules, &armnetwork.OutboundRule{
			Name: to.Ptr("OutboundNATRulev6"),
			Properties: &armnetwork.OutboundRulePropertiesFormat{
				Protocol: to.Ptr(armnetwork.LoadBalancerOutboundRuleProtocolAll),
				FrontendIPConfigurations: []*armnetwork.SubResource{
					{
						ID: to.Ptr(fmt.Sprintf("/%s/%s/frontendIPConfigurations/%s", in.idPrefix, in.loadBalancerName, *frontendIPv6Name)),
					},
				},
				BackendAddressPool: &armnetwork.SubResource{
					ID: to.Ptr(fmt.Sprintf("/%s/%s/backendAddressPools/%s", in.idPrefix, in.loadBalancerName, fmt.Sprintf("%s-outbound-lb-outboundBackendPool-IPv6", in.backendAddressPoolName))),
				},
			},
		})
	}

	pollerResp, err := in.lbClient.BeginCreateOrUpdate(ctx,
		in.resourceGroup,
		in.loadBalancerName,
		armnetwork.LoadBalancer{
			Location: to.Ptr(in.region),
			SKU: &armnetwork.LoadBalancerSKU{
				Name: to.Ptr(armnetwork.LoadBalancerSKUNameStandard),
				Tier: to.Ptr(armnetwork.LoadBalancerSKUTierRegional),
			},
			Properties: &armnetwork.LoadBalancerPropertiesFormat{
				FrontendIPConfigurations: extLB.Properties.FrontendIPConfigurations,
				BackendAddressPools:      extLB.Properties.BackendAddressPools,
				Probes: []*armnetwork.Probe{
					{
						Name: &probeName,
						Properties: &armnetwork.ProbePropertiesFormat{
							Protocol:          to.Ptr(armnetwork.ProbeProtocolHTTPS),
							Port:              to.Ptr[int32](6443),
							IntervalInSeconds: to.Ptr[int32](5),
							ProbeThreshold:    to.Ptr[int32](2),
							RequestPath:       to.Ptr("/readyz"),
						},
					},
				},
				LoadBalancingRules: extLB.Properties.LoadBalancingRules,
				OutboundRules:      extLB.Properties.OutboundRules,
			},
			Tags: in.tags,
		}, nil)

	if err != nil {
		return nil, fmt.Errorf("cannot update load balancer: %w", err)
	}

	resp, err := pollerResp.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &resp.LoadBalancer, nil
}

func updateInternalLoadBalancer(ctx context.Context, in *lbInput) (*armnetwork.LoadBalancer, error) {
	mcsProbeName := "sint-probe"

	// Get the CAPI-created internal load balancer so we can modify it.
	lbResp, err := in.lbClient.Get(ctx, in.resourceGroup, in.loadBalancerName, nil)
	if err != nil {
		return nil, fmt.Errorf("could not get internal load balancer: %w", err)
	}
	intLB := lbResp.LoadBalancer

	mcsProbe := &armnetwork.Probe{
		Name: to.Ptr(mcsProbeName),
		Properties: &armnetwork.ProbePropertiesFormat{
			Protocol:          to.Ptr(armnetwork.ProbeProtocolHTTPS),
			Port:              to.Ptr[int32](22623),
			IntervalInSeconds: to.Ptr[int32](5),
			ProbeThreshold:    to.Ptr[int32](2),
			RequestPath:       to.Ptr("/healthz"),
		},
	}

	if intLB.Properties == nil || len(intLB.Properties.FrontendIPConfigurations) == 0 || intLB.Properties.FrontendIPConfigurations[0] == nil || intLB.Properties.FrontendIPConfigurations[0].Name == nil {
		return nil, fmt.Errorf("could not get frontEndIPConfig for internal LB %s", stringValue(intLB.Name))
	}
	existingFrontEndIPConfig := intLB.Properties.FrontendIPConfigurations
	existingFrontEndIPConfigName := *existingFrontEndIPConfig[0].Name

	mcsRule := &armnetwork.LoadBalancingRule{
		Name: to.Ptr("sint-v4"),
		Properties: &armnetwork.LoadBalancingRulePropertiesFormat{
			Protocol:             to.Ptr(armnetwork.TransportProtocolTCP),
			FrontendPort:         to.Ptr[int32](22623),
			BackendPort:          to.Ptr[int32](22623),
			IdleTimeoutInMinutes: to.Ptr[int32](30),
			EnableFloatingIP:     to.Ptr(false),
			LoadDistribution:     to.Ptr(armnetwork.LoadDistributionDefault),
			FrontendIPConfiguration: &armnetwork.SubResource{
				ID: to.Ptr(fmt.Sprintf("/%s/%s/frontendIPConfigurations/%s", in.idPrefix, in.loadBalancerName, existingFrontEndIPConfigName)),
			},
			BackendAddressPool: &armnetwork.SubResource{
				ID: to.Ptr(fmt.Sprintf("/%s/%s/backendAddressPools/%s", in.idPrefix, in.loadBalancerName, in.backendAddressPoolName)),
			},
			Probe: &armnetwork.SubResource{
				ID: to.Ptr(fmt.Sprintf("/%s/%s/probes/%s", in.idPrefix, in.loadBalancerName, mcsProbeName)),
			},
		},
	}

	intLB.Properties.Probes = append(intLB.Properties.Probes, mcsProbe)
	intLB.Properties.LoadBalancingRules = append(intLB.Properties.LoadBalancingRules, mcsRule)

	// For dual-stack, add IPv6 backend pool. The IPv6 frontend, MCS rule (sint-IPv6),
	// and API rule (LBRuleHTTPS-IPv6) are added later by addIPv6InternalLBFrontend
	// and addIPv6InternalLBRule, after this function returns.
	if in.isDualstack {
		// The "-ipv6" suffix is used by cloud-provider-azure at this moment
		// to identify ipv6 backend pools.
		backendPoolV6 := fmt.Sprintf("%s-IPv6", in.backendAddressPoolName)
		intLB.Properties.BackendAddressPools = append(intLB.Properties.BackendAddressPools,
			&armnetwork.BackendAddressPool{
				Name: to.Ptr(backendPoolV6),
			})
	}
	pollerResp, err := in.lbClient.BeginCreateOrUpdate(ctx,
		in.resourceGroup,
		in.loadBalancerName,
		intLB,
		nil)
	if err != nil {
		return nil, fmt.Errorf("cannot update internal load balancer: %w", err)
	}

	resp, err := pollerResp.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &resp.LoadBalancer, nil
}

// addIPv6InternalLBFrontend adds an IPv6 frontend IP configuration to the
// internal load balancer.
func addIPv6InternalLBFrontend(ctx context.Context, in *lbInput) error {
	lbResp, err := in.lbClient.Get(ctx, in.resourceGroup, in.loadBalancerName, nil)
	if err != nil {
		return fmt.Errorf("could not get internal load balancer: %w", err)
	}
	intLB := lbResp.LoadBalancer

	if intLB.Properties == nil || len(intLB.Properties.FrontendIPConfigurations) == 0 || intLB.Properties.FrontendIPConfigurations[0] == nil || intLB.Properties.FrontendIPConfigurations[0].Name == nil {
		return fmt.Errorf("could not get frontEndIPConfig for internal LB %s", stringValue(intLB.Name))
	}
	existingFrontEndIPConfig := intLB.Properties.FrontendIPConfigurations

	var subnetID string
	if existingFrontEndIPConfig[0].Properties != nil && existingFrontEndIPConfig[0].Properties.Subnet != nil && existingFrontEndIPConfig[0].Properties.Subnet.ID != nil {
		subnetID = *existingFrontEndIPConfig[0].Properties.Subnet.ID
	}

	existingFrontEndIPConfigName := *existingFrontEndIPConfig[0].Name
	frontendIPv6Name := fmt.Sprintf("%s-IPv6", existingFrontEndIPConfigName)
	frontendIPv6 := &armnetwork.FrontendIPConfiguration{
		Name: to.Ptr(frontendIPv6Name),
		Properties: &armnetwork.FrontendIPConfigurationPropertiesFormat{
			PrivateIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodDynamic),
			PrivateIPAddressVersion:   to.Ptr(armnetwork.IPVersionIPv6),
		},
	}
	if subnetID != "" {
		frontendIPv6.Properties.Subnet = &armnetwork.Subnet{
			ID: to.Ptr(subnetID),
		}
	}
	intLB.Properties.FrontendIPConfigurations = append(intLB.Properties.FrontendIPConfigurations, frontendIPv6)

	pollerResp, err := in.lbClient.BeginCreateOrUpdate(ctx,
		in.resourceGroup,
		in.loadBalancerName,
		intLB,
		nil)
	if err != nil {
		return fmt.Errorf("cannot update internal load balancer with IPv6 frontend: %w", err)
	}

	_, err = pollerResp.PollUntilDone(ctx, nil)
	if err != nil {
		return err
	}
	return nil
}

func associateVMToBackendPool(ctx context.Context, in vmInput) error {
	for _, id := range in.ids {
		vmName := path.Base(id)
		vm, err := in.vmClient.Get(ctx, in.resourceGroup, vmName, nil)
		if err != nil {
			return fmt.Errorf("failed to get vm %s: %w", vmName, err)
		}

		if vm.Properties == nil || vm.Properties.NetworkProfile == nil {
			return fmt.Errorf("vm %s has no network profile", vmName)
		}
		nics := vm.Properties.NetworkProfile.NetworkInterfaces
		if len(nics) != 1 {
			return fmt.Errorf("vm %s has %d network interfaces, expected exactly one", vmName, len(nics))
		}
		if nics[0] == nil || nics[0].ID == nil {
			return fmt.Errorf("vm %s has a network interface reference without an ID", vmName)
		}
		nicRef := nics[0]

		nicName := path.Base(*nicRef.ID)
		nic, err := in.nicClient.Get(ctx, in.resourceGroup, nicName, nil)
		if err != nil {
			return fmt.Errorf("failed to get nic for vm %s: %w", vmName, err)
		}
		if nic.Properties == nil {
			return fmt.Errorf("nic %s has no properties", nicName)
		}
		for _, ipconfig := range nic.Properties.IPConfigurations {
			if ipconfig == nil || ipconfig.Properties == nil {
				continue
			}
			ipversion := armnetwork.IPVersionIPv4
			if ipconfig.Properties.PrivateIPAddressVersion != nil {
				ipversion = *ipconfig.Properties.PrivateIPAddressVersion
			}
			for _, pool := range in.backendAddressPools {
				if pool == nil {
					return fmt.Errorf("vm %s: backend address pool entry is nil", vmName)
				}
				poolAddressVersion := armnetwork.IPVersionIPv4
				if pool.Name != nil && strings.HasSuffix(strings.ToLower(*pool.Name), "-ipv6") {
					poolAddressVersion = armnetwork.IPVersionIPv6
				}
				if ipversion == poolAddressVersion {
					ipconfig.Properties.LoadBalancerBackendAddressPools = append(
						ipconfig.Properties.LoadBalancerBackendAddressPools,
						pool,
					)
				}
			}
		}
		pollerResp, err := in.nicClient.BeginCreateOrUpdate(ctx, in.resourceGroup, nicName, nic.Interface, nil)
		if err != nil {
			return fmt.Errorf("failed to update nic for %s: %w", vmName, err)
		}
		_, err = pollerResp.PollUntilDone(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to update nic for vm %s: %w", vmName, err)
		}
	}
	return nil
}

func deleteSecurityGroupRule(ctx context.Context, in *securityGroupInput) error {
	securityRulesClient := in.networkClientFactory.NewSecurityRulesClient()
	securityRulesPoller, err := securityRulesClient.BeginDelete(ctx, in.resourceGroupName, in.securityGroupName, in.securityRuleName, nil)
	if err != nil {
		return fmt.Errorf("failed to delete security rule: %w", err)
	}
	_, err = securityRulesPoller.PollUntilDone(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to delete security rule: %w", err)
	}
	return nil
}

func addInboundNatRuleToLoadBalancer(ctx context.Context, in *inboundNatRuleInput) (*armnetwork.InboundNatRule, error) {
	inboundNatRulesClient := in.networkClientFactory.NewInboundNatRulesClient()
	inboundNatRulesPoller, err := inboundNatRulesClient.BeginCreateOrUpdate(ctx,
		in.resourceGroupName,
		in.loadBalancerName,
		in.inboundNatRuleName,
		armnetwork.InboundNatRule{
			Properties: &armnetwork.InboundNatRulePropertiesFormat{
				BackendPort: to.Ptr[int32](in.inboundNatRulePort),
				FrontendIPConfiguration: &armnetwork.SubResource{
					ID: to.Ptr(in.frontendIPConfigID),
				},
				FrontendPort: to.Ptr[int32](in.inboundNatRulePort),
				Protocol:     to.Ptr(armnetwork.TransportProtocolTCP), // assume TCP for now
			},
		},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to add inbound nat rule to load balancer: %w", err)
	}
	inboundNatRuleResp, err := inboundNatRulesPoller.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to add inbound nat rule to load balancer: %w", err)
	}

	return &inboundNatRuleResp.InboundNatRule, nil
}

func deleteInboundNatRule(ctx context.Context, in *inboundNatRuleInput) error {
	inboundNatRulesClient := in.networkClientFactory.NewInboundNatRulesClient()
	inboundNatRulesPoller, err := inboundNatRulesClient.BeginDelete(ctx,
		in.resourceGroupName,
		in.loadBalancerName,
		in.inboundNatRuleName,
		nil,
	)
	if err != nil {
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) && respErr.StatusCode == http.StatusNotFound {
			return nil
		}
		return fmt.Errorf("failed to delete inbound nat rule: %w", err)
	}
	_, err = inboundNatRulesPoller.PollUntilDone(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to delete inbound nat rule: %w", err)
	}
	return nil
}

func associateInboundNatRuleToInterface(ctx context.Context, in *inboundNatRuleInput) (*armnetwork.Interface, error) {
	interfacesClient := in.networkClientFactory.NewInterfacesClient()
	interfaceResp, err := interfacesClient.Get(ctx,
		in.resourceGroupName,
		in.bootstrapNicName,
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get interface: %w", err)
	}
	bootstrapInterface := interfaceResp.Interface

	inboundNatRulesClient := in.networkClientFactory.NewInboundNatRulesClient()
	inboundNatRulesResp, err := inboundNatRulesClient.Get(ctx,
		in.resourceGroupName,
		in.loadBalancerName,
		in.inboundNatRuleName,
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get inbound nat rule: %w", err)
	}
	inboundNatRule := inboundNatRulesResp.InboundNatRule

	// Determine if this is an IPv6 NAT rule by checking the frontend IP config name
	isIPv6NatRule := strings.HasSuffix(strings.ToLower(in.frontendIPConfigID), "-ipv6")

	if !attachInboundNatRule(bootstrapInterface.Properties.IPConfigurations, &inboundNatRule, isIPv6NatRule) {
		return &bootstrapInterface, nil
	}

	interfacesPollerResp, err := interfacesClient.BeginCreateOrUpdate(ctx,
		in.resourceGroupName,
		in.bootstrapNicName,
		bootstrapInterface,
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to add inbound nat rule to interface: %w", err)
	}

	interfacesResp, err := interfacesPollerResp.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to add inbound nat rule to interface: %w", err)
	}
	return &interfacesResp.Interface, nil
}

// attachInboundNatRule adds the rule to the first IP configuration of the same
// IP version, unless already attached, and reports whether anything changed.
func attachInboundNatRule(ipConfigs []*armnetwork.InterfaceIPConfiguration, rule *armnetwork.InboundNatRule, isIPv6Rule bool) bool {
	for _, ipConfig := range ipConfigs {
		if ipConfig.Properties == nil {
			continue
		}
		for _, existing := range ipConfig.Properties.LoadBalancerInboundNatRules {
			if existing != nil && existing.ID != nil && rule.ID != nil && strings.EqualFold(*existing.ID, *rule.ID) {
				return false
			}
		}
	}

	for _, ipConfig := range ipConfigs {
		if ipConfig.Properties == nil {
			continue
		}
		isIPv6Config := ipConfig.Properties.PrivateIPAddressVersion != nil &&
			*ipConfig.Properties.PrivateIPAddressVersion == armnetwork.IPVersionIPv6
		if isIPv6Rule != isIPv6Config {
			continue
		}
		ipConfig.Properties.LoadBalancerInboundNatRules = append(ipConfig.Properties.LoadBalancerInboundNatRules, rule)
		return true
	}
	return false
}

type natGatewayInput struct {
	infraID        string
	cl             client.Client
	subscriptionID string
	creds          azcore.TokenCredential
	cloudConfig    cloud.Configuration
}

func associateNatGatewayToSubnet(ctx context.Context, in natGatewayInput) error {
	clientOpts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: in.cloudConfig,
		},
	}
	subnetsClient, err := armnetwork.NewSubnetsClient(in.subscriptionID, in.creds, clientOpts)
	if err != nil {
		return fmt.Errorf("failed to get subnet client: %w", err)
	}

	azureCluster := &capz.AzureCluster{}
	key := client.ObjectKey{
		Name:      in.infraID,
		Namespace: capiutils.Namespace,
	}
	if err := in.cl.Get(context.Background(), key, azureCluster); err != nil {
		return fmt.Errorf("failed to get AzureCluster: %w", err)
	}

	subnets := azureCluster.Spec.NetworkSpec.Subnets
	for _, existingSubnet := range subnets {
		if existingSubnet.Role == capz.SubnetControlPlane {
			continue
		}
		if existingSubnet.NatGateway.Name == "" {
			continue
		}
		natGatewayID := fmt.Sprintf(
			"/subscriptions/%s/resourceGroups/%s/providers/Microsoft.Network/natGateways/%s",
			in.subscriptionID,
			azureCluster.Spec.ResourceGroup,
			existingSubnet.NatGateway.Name,
		)

		subnet, err := subnetsClient.Get(ctx,
			azureCluster.Spec.NetworkSpec.Vnet.ResourceGroup,
			azureCluster.Spec.NetworkSpec.Vnet.Name,
			existingSubnet.Name,
			nil)
		if err != nil {
			return fmt.Errorf("failed to get subnet: %w", err)
		}

		subnet.Properties.NatGateway = &armnetwork.SubResource{
			ID: &natGatewayID,
		}

		poller, err := subnetsClient.BeginCreateOrUpdate(ctx,
			azureCluster.Spec.NetworkSpec.Vnet.ResourceGroup,
			azureCluster.Spec.NetworkSpec.Vnet.Name,
			*subnet.Name,
			subnet.Subnet,
			nil)
		if err != nil {
			return fmt.Errorf("failed to begin subnet update: %w", err)
		}

		_, err = poller.PollUntilDone(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to update subnet: %w", err)
		}
	}
	return nil
}

func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
