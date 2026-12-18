package azure

import (
	"context"
	"net"
	"testing"

	aznetwork "github.com/Azure/azure-sdk-for-go/profiles/2020-09-01/network/mgmt/network"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	capz "sigs.k8s.io/cluster-api-provider-azure/api/v1beta1"

	"github.com/openshift/installer/pkg/asset/installconfig"
	icazure "github.com/openshift/installer/pkg/asset/installconfig/azure"
	"github.com/openshift/installer/pkg/asset/installconfig/azure/mock"
	"github.com/openshift/installer/pkg/asset/manifests/capiutils"
	"github.com/openshift/installer/pkg/ipnet"
	"github.com/openshift/installer/pkg/types"
	azuretypes "github.com/openshift/installer/pkg/types/azure"
)

const (
	testNetworkResourceGroup = "test-network-rg"
	testVirtualNetwork       = "test-vnet"
)

// TestGetNextAvailableIPForLoadBalancer covers
// getNextAvailableIPForLoadBalancer. Add new cases to the table below.
func TestGetNextAvailableIPForLoadBalancer(t *testing.T) {
	controlPlaneSubnet := azuretypes.SubnetSpec{Name: "control-plane-subnet", Role: capz.SubnetControlPlane}

	platform := &azuretypes.Platform{
		CloudName:                azuretypes.PublicCloud,
		NetworkResourceGroupName: testNetworkResourceGroup,
		VirtualNetwork:           testVirtualNetwork,
		Subnets:                  []azuretypes.SubnetSpec{controlPlaneSubnet},
	}
	validInstallConfig := installconfig.MakeAsset(&types.InstallConfig{
		Networking: &types.Networking{
			MachineNetwork: []types.MachineNetworkEntry{
				{CIDR: *ipnet.MustParseCIDR("10.0.0.0/16")},
			},
		},
		Platform: types.Platform{
			Azure: platform,
		},
	})
	validInstallConfig.Azure = icazure.NewMetadata(platform, nil, nil)

	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	azureClient := mock.NewMockAPI(mockCtrl)

	// Control plane subnet without any address prefixes.
	azureClient.EXPECT().
		GetControlPlaneSubnet(gomock.Any(), testNetworkResourceGroup, testVirtualNetwork, controlPlaneSubnet.Name).
		Return(&aznetwork.Subnet{SubnetPropertiesFormat: &aznetwork.SubnetPropertiesFormat{}}, nil).
		AnyTimes()

	tests := []struct {
		name string
		// installConfig is the install config passed to the function.
		installConfig *installconfig.InstallConfig
		// lbip is the default load balancer IP.
		lbip string
		// want is the IP the function is expected to return.
		want string
		// wantErr is the exact error the function is expected to return.
		wantErr string
	}{
		{
			name:          "errors without wrapping a nil error when the control plane subnet has no address prefixes",
			installConfig: validInstallConfig,
			lbip:          "10.0.0.100",
			wantErr:       "failed to get control plane subnet addresses",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.installConfig.Azure.UseMockClient(azureClient)

			cidrs := capiutils.CIDRsFromInstallConfig(tc.installConfig)
			got, err := getNextAvailableIPForLoadBalancer(context.Background(), tc.installConfig, cidrs, tc.lbip)

			if tc.wantErr != "" {
				assert.EqualError(t, err, tc.wantErr)
				assert.Empty(t, got)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGetIPWithinCIDRUsesMatchingAddressFamily(t *testing.T) {
	tests := []struct {
		name   string
		ip     string
		cidrs  []string
		wantIP string
	}{
		{
			name:   "IPv4 fallback skips an earlier IPv6 prefix",
			ip:     "10.0.0.100",
			cidrs:  []string{"fd00::/64", "192.168.1.0/24"},
			wantIP: "192.168.1.4",
		},
		{
			name:   "no same-family prefix returns empty",
			ip:     "10.0.0.100",
			cidrs:  []string{"fd00::/64"},
			wantIP: "",
		},
		{
			name:   "too-small IPv4 prefix returns empty",
			ip:     "192.168.1.1",
			cidrs:  []string{"192.168.1.252/30"},
			wantIP: "",
		},
		{
			name:   "invalid IP returns empty",
			ip:     "",
			cidrs:  []string{"10.0.0.0/16"},
			wantIP: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			subnets := make([]*net.IPNet, 0, len(tc.cidrs))
			for _, cidr := range tc.cidrs {
				_, subnet, err := net.ParseCIDR(cidr)
				if err != nil {
					t.Fatalf("failed to parse CIDR %q: %v", cidr, err)
				}
				subnets = append(subnets, subnet)
			}

			assert.Equal(t, tc.wantIP, getIPWithinCIDR(subnets, tc.ip))
		})
	}
}

func TestGetIPWithinCIDRSkipsNilAndEmptySubnets(t *testing.T) {
	_, validSubnet, err := net.ParseCIDR("10.0.0.0/16")
	if err != nil {
		t.Fatalf("failed to parse valid subnet: %v", err)
	}

	tests := []struct {
		name    string
		subnets []*net.IPNet
		want    string
	}{
		{
			name:    "nil subnet before valid subnet",
			subnets: []*net.IPNet{nil, validSubnet},
			want:    "10.0.0.4",
		},
		{
			name:    "no usable subnet",
			subnets: []*net.IPNet{nil, {}},
			want:    "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, getIPWithinCIDR(tc.subnets, "192.168.1.1"))
		})
	}
}

func TestGetLBIPReseedsCandidateForControlPlaneSubnet(t *testing.T) {
	controlPlaneSubnet := azuretypes.SubnetSpec{Name: "control-plane-subnet", Role: capz.SubnetControlPlane}
	platform := &azuretypes.Platform{
		CloudName:                azuretypes.PublicCloud,
		NetworkResourceGroupName: testNetworkResourceGroup,
		VirtualNetwork:           testVirtualNetwork,
		Subnets:                  []azuretypes.SubnetSpec{controlPlaneSubnet},
	}
	installConfig := installconfig.MakeAsset(&types.InstallConfig{
		Platform: types.Platform{Azure: platform},
	})
	installConfig.Azure = icazure.NewMetadata(platform, nil, nil)

	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	azureClient := mock.NewMockAPI(mockCtrl)
	prefixes := []string{"fd00::/64", "10.1.0.0/25"}
	azureClient.EXPECT().
		GetControlPlaneSubnet(gomock.Any(), testNetworkResourceGroup, testVirtualNetwork, controlPlaneSubnet.Name).
		Return(&aznetwork.Subnet{SubnetPropertiesFormat: &aznetwork.SubnetPropertiesFormat{AddressPrefixes: &prefixes}}, nil)
	installConfig.Azure.UseMockClient(azureClient)

	var machineSubnets []*net.IPNet
	for _, cidr := range []string{"192.168.1.0/30", "10.1.0.0/24"} {
		_, subnet, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatalf("failed to parse CIDR %q: %v", cidr, err)
		}
		machineSubnets = append(machineSubnets, subnet)
	}

	got, err := getLBIP(machineSubnets, installConfig)
	assert.NoError(t, err)
	assert.Equal(t, "10.1.0.4", got)
}

func TestGetNextAvailableIPForLoadBalancerKeepsAddressFamily(t *testing.T) {
	tests := []struct {
		name                 string
		cloudName            azuretypes.CloudEnvironment
		cidrs                []string
		controlPlanePrefixes []string
		availableIPs         []string
		wantIP               string
		wantErr              string
	}{
		{
			name:                 "available IPv4 address skips IPv6 candidate",
			cloudName:            azuretypes.PublicCloud,
			cidrs:                []string{"10.0.0.0/24"},
			controlPlanePrefixes: []string{"fd00::/64", "10.0.0.0/24"},
			availableIPs:         []string{"fd00::4", "10.0.0.4"},
			wantIP:               "10.0.0.4",
		},
		{
			name:                 "no matching family prefix returns an error",
			cloudName:            azuretypes.PublicCloud,
			cidrs:                []string{"10.0.0.0/24"},
			controlPlanePrefixes: []string{"fd00::/64"},
			wantErr:              "no machine network CIDRs match the address family of load balancer IP 10.0.0.100",
		},
		{
			name:      "Azure Stack fallback selects the matching family",
			cloudName: azuretypes.StackCloud,
			cidrs:     []string{"fd00::/64", "192.168.1.0/24"},
			wantIP:    "192.168.1.4",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			platform := &azuretypes.Platform{
				CloudName:                tc.cloudName,
				NetworkResourceGroupName: testNetworkResourceGroup,
				VirtualNetwork:           testVirtualNetwork,
			}
			if len(tc.controlPlanePrefixes) > 0 {
				platform.Subnets = []azuretypes.SubnetSpec{{Name: "control-plane-subnet", Role: capz.SubnetControlPlane}}
			}
			installConfig := installconfig.MakeAsset(&types.InstallConfig{
				Platform: types.Platform{Azure: platform},
			})
			installConfig.Azure = icazure.NewMetadata(platform, nil, nil)

			azureClient := mock.NewMockAPI(gomock.NewController(t))
			installConfig.Azure.UseMockClient(azureClient)
			if len(tc.controlPlanePrefixes) > 0 {
				prefixes := tc.controlPlanePrefixes
				azureClient.EXPECT().
					GetControlPlaneSubnet(gomock.Any(), testNetworkResourceGroup, testVirtualNetwork, "control-plane-subnet").
					Return(&aznetwork.Subnet{SubnetPropertiesFormat: &aznetwork.SubnetPropertiesFormat{AddressPrefixes: &prefixes}}, nil)
			}
			if tc.availableIPs != nil {
				available := false
				availableIPs := tc.availableIPs
				azureClient.EXPECT().
					CheckIPAddressAvailability(gomock.Any(), testNetworkResourceGroup, testVirtualNetwork, "10.0.0.100").
					Return(&aznetwork.IPAddressAvailabilityResult{Available: &available, AvailableIPAddresses: &availableIPs}, nil)
			}

			cidrs := make([]ipnet.IPNet, 0, len(tc.cidrs))
			for _, cidr := range tc.cidrs {
				cidrs = append(cidrs, *ipnet.MustParseCIDR(cidr))
			}

			got, err := getNextAvailableIPForLoadBalancer(context.Background(), installConfig, cidrs, "10.0.0.100")
			if tc.wantErr != "" {
				assert.EqualError(t, err, tc.wantErr)
				assert.Empty(t, got)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.wantIP, got)
		})
	}
}
