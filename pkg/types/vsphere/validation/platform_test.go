package validation

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/pointer"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/vsphere"
)

func validPlatform() *vsphere.Platform {
	return &vsphere.Platform{
		VCenters: []vsphere.VCenter{
			{
				Server:   "test-vcenter",
				Port:     443,
				Username: "test-username",
				Password: "test-password",
				Datacenters: []string{
					"test-datacenter",
				},
			},
		},
		FailureDomains: []vsphere.FailureDomain{
			{
				Name:   "test-east-1a",
				Region: "test-east",
				Zone:   "test-east-1a",
				Server: "test-vcenter",
				Topology: vsphere.Topology{
					Datacenter:     "test-datacenter",
					ComputeCluster: "/test-datacenter/host/test-cluster",
					Datastore:      "/test-datacenter/datastore/test-datastore",
					Networks:       []string{"test-portgroup"},
					ResourcePool:   "/test-datacenter/host/test-cluster/Resources/test-resourcepool",
					Folder:         "/test-datacenter/vm/test-folder",
				},
			},
			{
				Name:   "test-east-2a",
				Region: "test-east",
				Zone:   "test-east-2a",
				Server: "test-vcenter",
				Topology: vsphere.Topology{
					Datacenter:     "test-datacenter",
					ComputeCluster: "/test-datacenter/host/test-cluster",
					Datastore:      "/test-datacenter/datastore/test-datastore",
					Networks:       []string{"test-portgroup"},
					Folder:         "/test-datacenter/vm/test-folder",
				},
			},
		},
	}
}

func validHosts() []*vsphere.Host {
	return []*vsphere.Host{
		{
			Role: "bootstrap",
			NetworkDevice: &vsphere.NetworkDeviceSpec{
				IPAddrs: []string{
					"192.168.101.240/24",
				},
				Gateway: "192.168.101.1",
				Nameservers: []string{
					"192.168.101.2",
				},
			},
		},
		{
			Role:          "control-plane",
			FailureDomain: "test-east-1a",
			NetworkDevice: &vsphere.NetworkDeviceSpec{
				IPAddrs: []string{
					"192.168.101.241/24",
				},
				Gateway: "192.168.101.1",
				Nameservers: []string{
					"192.168.101.2",
				},
			},
		},
		{
			Role:          "control-plane",
			FailureDomain: "test-east-2a",
			NetworkDevice: &vsphere.NetworkDeviceSpec{
				IPAddrs: []string{
					"192.168.101.242/24",
				},
				Gateway: "192.168.101.1",
				Nameservers: []string{
					"192.168.101.2",
				},
			},
		},
		{
			Role:          "control-plane",
			FailureDomain: "test-east-1a",
			NetworkDevice: &vsphere.NetworkDeviceSpec{
				IPAddrs: []string{
					"192.168.101.243/24",
				},
				Gateway: "192.168.101.1",
				Nameservers: []string{
					"192.168.101.2",
				},
			},
		},
		{
			Role:          "compute",
			FailureDomain: "test-east-1a",
			NetworkDevice: &vsphere.NetworkDeviceSpec{
				IPAddrs: []string{
					"192.168.101.244/24",
				},
				Gateway: "192.168.101.1",
				Nameservers: []string{
					"192.168.101.2",
				},
			},
		},
		{
			Role:          "compute",
			FailureDomain: "test-east-2a",
			NetworkDevice: &vsphere.NetworkDeviceSpec{
				IPAddrs: []string{
					"192.168.101.245/24",
				},
				Gateway: "192.168.101.1",
				Nameservers: []string{
					"192.168.101.2",
				},
			},
		},
		{
			Role:          "compute",
			FailureDomain: "test-east-1a",
			NetworkDevice: &vsphere.NetworkDeviceSpec{
				IPAddrs: []string{
					"192.168.101.246/24",
				},
				Gateway: "192.168.101.1",
				Nameservers: []string{
					"192.168.101.2",
				},
			},
		},
	}
}

func validStaticIPInstallConfig() *types.InstallConfig {
	return &types.InstallConfig{
		FeatureSet: configv1.TechPreviewNoUpgrade,
		ControlPlane: &types.MachinePool{
			Name:     "master",
			Replicas: pointer.Int64(3),
		},
		Compute: []types.MachinePool{
			{
				Name:     "worker",
				Replicas: pointer.Int64(3),
			},
		},
	}
}

func TestValidatePlatform(t *testing.T) {
	cases := []struct {
		name          string
		config        *types.InstallConfig
		platform      *vsphere.Platform
		expectedError string
	}{
		{
			name: "Valid nodeNetworking",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.NodeNetworking = &configv1.VSpherePlatformNodeNetworking{
					External: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"10.0.0.0/24"},
						ExcludeNetworkSubnetCIDR: []string{"10.8.0.0/24"},
					},
					Internal: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"10.0.0.0/24"},
						ExcludeNetworkSubnetCIDR: []string{"10.8.0.0/24"},
					},
				}
				return p
			}(),
		},
		{
			name: "Valid IPv6 nodeNetworking",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.NodeNetworking = &configv1.VSpherePlatformNodeNetworking{
					External: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"2002::1234:abcd:ffff:c0a8:101/64"},
						ExcludeNetworkSubnetCIDR: []string{"2008::1234:abcd:ffff:c0a8:101/64"},
					},
					Internal: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"2002::1234:abcd:ffff:c0a8:101/64"},
						ExcludeNetworkSubnetCIDR: []string{"2008::1234:abcd:ffff:c0a8:101/64"},
					},
				}
				return p
			}(),
		},
		{
			name: "Invalid nodeNetworking -- invalid NetworkSubnetCIDR",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.NodeNetworking = &configv1.VSpherePlatformNodeNetworking{
					External: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"10..0.0/24"},
						ExcludeNetworkSubnetCIDR: []string{"10.8.0.0/24"},
					},
					Internal: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"10..0.0/24"},
						ExcludeNetworkSubnetCIDR: []string{"10.8.0.0/24"},
					},
				}
				return p
			}(),
			expectedError: `test-path.nodeNetworking.internal.networkSubnetCidr: Invalid value: "10..0.0/24": invalid CIDR address: 10..0.0/24, test-path.nodeNetworking.external.networkSubnetCidr: Invalid value: "10..0.0/24": invalid CIDR address: 10..0.0/24`,
		},
		{
			name: "Invalid nodeNetworking -- invalid IPv6 NetworkSubnetCIDR",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.NodeNetworking = &configv1.VSpherePlatformNodeNetworking{
					External: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"2T02::1234:abcd:ffff:c0a8:101/64"},
						ExcludeNetworkSubnetCIDR: []string{"2008::1234:abcd:ffff:c0a8:101/64"},
					},
					Internal: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"2T02::1234:abcd:ffff:c0a8:101/64"},
						ExcludeNetworkSubnetCIDR: []string{"2008::1234:abcd:ffff:c0a8:101/64"},
					},
				}
				return p
			}(),
			expectedError: `test-path.nodeNetworking.internal.networkSubnetCidr: Invalid value: "2T02::1234:abcd:ffff:c0a8:101/64": invalid CIDR address: 2T02::1234:abcd:ffff:c0a8:101/64, test-path.nodeNetworking.external.networkSubnetCidr: Invalid value: "2T02::1234:abcd:ffff:c0a8:101/64": invalid CIDR address: 2T02::1234:abcd:ffff:c0a8:101/64`,
		},
		{
			name: "Invalid nodeNetworking -- invalid ExcludeNetworkSubnetCIDR",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.NodeNetworking = &configv1.VSpherePlatformNodeNetworking{
					External: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"10.0.0.0/24"},
						ExcludeNetworkSubnetCIDR: []string{"10..0.0/24"},
					},
					Internal: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"10.0.0.0/24"},
						ExcludeNetworkSubnetCIDR: []string{"10..0.0/24"},
					},
				}
				return p
			}(),
			expectedError: `test-path.nodeNetworking.internal.excludeNetworkSubnetCidr: Invalid value: "10..0.0/24": invalid CIDR address: 10..0.0/24, test-path.nodeNetworking.external.excludeNetworkSubnetCidr: Invalid value: "10..0.0/24": invalid CIDR address: 10..0.0/24`,
		},
		{
			name: "Invalid nodeNetworking -- invalid IPv6 ExcludeNetworkSubnetCIDR",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.NodeNetworking = &configv1.VSpherePlatformNodeNetworking{
					External: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"2002::1234:abcd:ffff:c0a8:101/64"},
						ExcludeNetworkSubnetCIDR: []string{"2T08::1234:abcd:ffff:c0a8:101/64"},
					},
					Internal: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup",
						NetworkSubnetCIDR:        []string{"2002::1234:abcd:ffff:c0a8:101/64"},
						ExcludeNetworkSubnetCIDR: []string{"2T08::1234:abcd:ffff:c0a8:101/64"},
					},
				}

				return p
			}(),
			expectedError: `test-path.nodeNetworking.internal.excludeNetworkSubnetCidr: Invalid value: "2T08::1234:abcd:ffff:c0a8:101/64": invalid CIDR address: 2T08::1234:abcd:ffff:c0a8:101/64, test-path.nodeNetworking.external.excludeNetworkSubnetCidr: Invalid value: "2T08::1234:abcd:ffff:c0a8:101/64": invalid CIDR address: 2T08::1234:abcd:ffff:c0a8:101/64`,
		},
		{
			name: "Invalid nodeNetworking -- invalid network name",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.NodeNetworking = &configv1.VSpherePlatformNodeNetworking{
					External: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup-99",
						NetworkSubnetCIDR:        []string{"10.0.0.0/24"},
						ExcludeNetworkSubnetCIDR: []string{"10.8.0.0/24"},
					},
					Internal: configv1.VSpherePlatformNodeNetworkingSpec{
						Network:                  "test-portgroup-99",
						NetworkSubnetCIDR:        []string{"10.0.0.0/24"},
						ExcludeNetworkSubnetCIDR: []string{"10.8.0.0/24"},
					},
				}
				return p
			}(),
			expectedError: `test-path.nodeNetworking.internal.network: Invalid value: "test-portgroup-99": network must be defined in topology, test-path.nodeNetworking.external.network: Invalid value: "test-portgroup-99": network must be defined in topology`,
		},

		{
			name: "Valid diskType",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.DiskType = "eagerZeroedThick"
				return p
			}(),
		},
		{
			name: "Invalid diskType",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.DiskType = "invalidDiskType"
				return p
			}(),
			expectedError: `^test-path\.diskType: Invalid value: "invalidDiskType": diskType must be one of \[eagerZeroedThick thick thin\]$`,
		},
		{
			name: "Additional tag IDs provided",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.TagIDs = []string{
					"urn:vmomi:InventoryServiceTag:5736bf56-49f5-4667-b38c-b97e09dc9578:GLOBAL",
					"urn:vmomi:InventoryServiceTag:5736bf56-49f5-4667-b38c-b97e09dc9579:GLOBAL",
				}
				return p
			}(),
		},
		{
			name: "Datacenter as a child of a folder",
			platform: func() *vsphere.Platform {
				p := validPlatform()

				for i, v := range p.VCenters {
					for j, dc := range v.Datacenters {
						p.VCenters[i].Datacenters[j] = path.Join("/dcfolder", dc)
					}
				}

				for i, fd := range p.FailureDomains {
					dcAsChild := path.Join("/dcfolder", fd.Topology.Datacenter)

					p.FailureDomains[i].Topology.Datacenter = dcAsChild
					p.FailureDomains[i].Topology.ResourcePool = strings.ReplaceAll(fd.Topology.ResourcePool, fd.Topology.Datacenter, dcAsChild)
					p.FailureDomains[i].Topology.Folder = strings.ReplaceAll(fd.Topology.Folder, fd.Topology.Datacenter, dcAsChild)
					p.FailureDomains[i].Topology.ComputeCluster = strings.ReplaceAll(fd.Topology.ComputeCluster, fd.Topology.Datacenter, dcAsChild)
					p.FailureDomains[i].Topology.Datastore = strings.ReplaceAll(fd.Topology.Datastore, fd.Topology.Datacenter, dcAsChild)
				}

				return p
			}(),
		},
		{
			name: "Resources in customized folders",
			platform: func() *vsphere.Platform {
				p := validPlatform()

				for i := range p.FailureDomains {
					p.FailureDomains[i].Topology.ComputeCluster = "/test-datacenter/host/HostClusterFolder/test-cluster"
					p.FailureDomains[i].Topology.ResourcePool = fmt.Sprintf("/test-datacenter/host/HostClusterFolder/test-cluster/Resources/test-resourcepool-%d", i)
					p.FailureDomains[i].Topology.Datastore = "/test-datacenter/datastore/StorageFolder/test-datastore"
					p.FailureDomains[i].Topology.Folder = "/test-datacenter/vm/VMFolder/test-folder"
				}

				return p
			}(),
		},
		{
			name: "Additional invalid tag IDs provided",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.TagIDs = []string{
					"urn:bad:InventoryServiceTag:5736bf56-49f5-4667-b38c-b97e09dc9578:GLOBAL",
					"urn:bad:InventoryServiceTag:5736bf56-49f5-4667-b38c-b97e09dc9579:GLOBAL",
				}
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.topology\.tagIDs\: Invalid value\:.*?: tag ID must be in the format of urn\:vmomi\:InventoryServiceTag\:<UUID>\:GLOBAL$`,
		},

		{
			name:     "Valid Multi-zone platform",
			platform: validPlatform(),
		},
		{
			name: "Multi-zone platform duplicated zone names",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[1].Zone = "test-east-1a"
				return p
			}(),
			expectedError: `^test-path.failureDomains.zone: Invalid value: "test-east-1a": cannot be used more than once for the failure domain region "test-east"`,
		},
		{
			name: "Multi-zone platform missing failureDomains",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains = make([]vsphere.FailureDomain, 0)
				return p
			}(),
			expectedError: `^test-path.failureDomains: Required value: must be defined`,
		},
		{
			name: "Multi-zone platform vCenter missing server",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.VCenters[0].Server = ""
				return p
			}(),
			expectedError: `test-path\.vcenters\[0]\.server: Required value: must be the domain name or IP address of the vCenter(.*)`,
		},
		{
			name: "Multi-zone platform Capital letters in vCenter",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.VCenters[0].Server = "tEsT-vCenter"
				return p
			}(),
			expectedError: `(.*)test-path\.vcenters\[0].server: Invalid value: "tEsT-vCenter": must be the domain name or IP address of the vCenter`,
		},
		{
			name: "Multi-zone platform special characters in vCenter",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.VCenters[0].Server = "44&236-21-251.vmwarevmc.com"
				return p
			}(),
			expectedError: `test-path\.vcenters\[0].server: Invalid value: "44&236-21-251.vmwarevmc.com": must be the domain name or IP address of the vCenter`,
		},
		{
			name: "Multi-zone missing username",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.VCenters[0].Username = ""
				return p
			}(),
			expectedError: `^test-path\.vcenters\[0].user: Required value: must specify the user$`,
		},
		{
			name: "Multi-zone missing password",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.VCenters[0].Password = ""
				return p
			}(),
			expectedError: `^test-path\.vcenters\[0].password: Required value: must specify the password$`,
		},
		{
			name: "Multi-zone missing datacenter",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.VCenters[0].Datacenters = []string{}
				return p
			}(),
			expectedError: `^test-path\.vcenters\[0].datacenters: Required value: must specify at least one datacenter$`,
		},
		{
			name: "Multi-zone platform wrong vCenter name in failureDomain zone",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Server = "bad-vcenter"
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.server: Invalid value: "bad-vcenter": server does not exist in vcenters`,
		},
		{
			name: "Multi-zone platform datacenter not in vCenter datacenters list",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Datacenter = "non-existent-datacenter"
				p.FailureDomains[0].Topology.Datastore = "/non-existent-datacenter/datastore/test-datastore"
				p.FailureDomains[0].Topology.ComputeCluster = "/non-existent-datacenter/host/test-cluster"
				p.FailureDomains[0].Topology.ResourcePool = "/non-existent-datacenter/host/test-cluster/Resources/test-resourcepool"
				p.FailureDomains[0].Topology.Folder = "/non-existent-datacenter/vm/test-folder"
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.topology\.datacenter: Invalid value: "non-existent-datacenter": datacenter must be defined in vCenter test-vcenter datacenters list$`,
		},
		{
			name: "Multi-zone platform failure domain topology cluster relative path",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.ComputeCluster = "incomplete-path"
				p.FailureDomains[0].Topology.ResourcePool = "/test-datacenter/host/incomplete-path/Resources/test-resourcepool"
				return p
			}(),
			expectedError: `(.*)test-path\.failureDomains\.topology\.computeCluster: Invalid value: "incomplete-path": full path of compute cluster must be provided in format /<datacenter>/host/<cluster>`,
		},
		{
			name: "Multi-zone platform datacenter in failure domain topology doesn't match cluster datacenter",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.ComputeCluster = "/other-datacenter/host/cluster"
				return p
			}(),
			expectedError: `^test-path.failureDomains.topology.computeCluster: Invalid value: "/other-datacenter/host/cluster": compute cluster must be in datacenter test-datacenter`,
		},
		{
			name: "Multi-zone platform failureDomain missing name",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Name = ""
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.name: Required value: must specify the name`,
		},
		{
			name: "Multi-zone platform failureDomain region missing name",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Region = ""
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.region: Required value: must specify region tag value`,
		},
		{
			name: "Multi-zone platform failureDomain zone missing name",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Name = ""
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.name: Required value: must specify the name`,
		},
		{
			name: "Multi-zone platform failureDomain duplicate names",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[1].Name = p.FailureDomains[0].Name
				return p
			}(),
			expectedError: `test-path\.failureDomains\.name\[1\]: Duplicate value: "test-east-1a"`,
		},
		{
			name: "Multi-zone platform failureDomain duplicate topology",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				return p
			}(),
			expectedError: `test-path\.failureDomains\[1\]: Invalid value: "test-east-2a": failure domain "test-east-2a" has identical topology .* as "test-east-1a"; this provides no additional fault tolerance`,
		},
		{
			name: "Valid HostGroup failure domains with same topology but different HostGroups",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].RegionType = vsphere.ComputeClusterFailureDomain
				p.FailureDomains[0].ZoneType = vsphere.HostGroupFailureDomain
				p.FailureDomains[0].Topology.HostGroup = "host-group-a"
				p.FailureDomains[0].Topology.ResourcePool = "/test-datacenter/host/test-cluster/Resources/test-resourcepool"

				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].RegionType = vsphere.ComputeClusterFailureDomain
				p.FailureDomains[1].ZoneType = vsphere.HostGroupFailureDomain
				p.FailureDomains[1].Topology.HostGroup = "host-group-b"
				return p
			}(),
		},
		{
			name: "Duplicate topology with same networks same order (multi-net)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Networks = []string{"net-a", "net-b"}
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				return p
			}(),
			expectedError: `test-path\.failureDomains\[1\]: Invalid value: "test-east-2a": failure domain "test-east-2a" has identical topology .* as "test-east-1a"; this provides no additional fault tolerance`,
		},
		{
			name: "Valid: same networks different order (multi-net, order matters)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Networks = []string{"net-a", "net-b"}
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Topology.Networks = []string{"net-b", "net-a"}
				return p
			}(),
		},
		{
			name: "Valid: different networks (multi-net)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Networks = []string{"net-a", "net-b"}
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Topology.Networks = []string{"net-a", "net-c"}
				return p
			}(),
		},
		{
			name: "Valid: subset networks (different length)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Networks = []string{"net-a"}
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Topology.Networks = []string{"net-a", "net-b"}
				return p
			}(),
		},
		{
			name: "Duplicate topology with path normalization (trailing slash)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Topology.ComputeCluster = "/test-datacenter/host/test-cluster/"
				return p
			}(),
			expectedError: `test-path\.failureDomains\[1\]: Invalid value: "test-east-2a": failure domain "test-east-2a" has identical topology .* as "test-east-1a"; this provides no additional fault tolerance`,
		},
		{
			name: "Duplicate topology with path normalization (double slash)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Topology.Datastore = "/test-datacenter/datastore//test-datastore"
				return p
			}(),
			expectedError: `test-path\.failureDomains\[1\]: Invalid value: "test-east-2a": failure domain "test-east-2a" has identical topology .* as "test-east-1a"; this provides no additional fault tolerance`,
		},
		{
			name: "Valid: different datastore (not duplicate)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Topology.Datastore = "/test-datacenter/datastore/other-datastore"
				return p
			}(),
		},
		{
			name: "Valid: different server (not duplicate)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.VCenters = append(p.VCenters, vsphere.VCenter{
					Server:      "other-vcenter",
					Port:        443,
					Username:    "test-username",
					Password:    "test-password",
					Datacenters: []string{"test-datacenter"},
				})
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Server = "other-vcenter"
				return p
			}(),
		},
		{
			name: "Duplicate topology HostGroup zonal same hostGroup",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].RegionType = vsphere.ComputeClusterFailureDomain
				p.FailureDomains[0].ZoneType = vsphere.HostGroupFailureDomain
				p.FailureDomains[0].Topology.HostGroup = "host-group-a"
				p.FailureDomains[0].Topology.ResourcePool = "/test-datacenter/host/test-cluster/Resources/test-resourcepool"

				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].RegionType = vsphere.ComputeClusterFailureDomain
				p.FailureDomains[1].ZoneType = vsphere.HostGroupFailureDomain
				return p
			}(),
			expectedError: `test-path\.failureDomains\[1\]: Invalid value: "test-east-2a": failure domain "test-east-2a" has identical topology .* as "test-east-1a"; this provides no additional fault tolerance`,
		},
		{
			name: "Valid: different resourcePool (not duplicate)",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[1].Server = p.FailureDomains[0].Server
				p.FailureDomains[1].Topology = p.FailureDomains[0].Topology
				p.FailureDomains[1].Topology.ResourcePool = "/test-datacenter/host/test-cluster/Resources/other-pool"
				return p
			}(),
		},
		{
			name: "Multi-zone platform failureDomain zone missing tag category",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Zone = ""
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.zone: Required value: must specify zone tag value`,
		},
		{
			name: "Valid datastore path within a datastore cluster",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Datastore = "/test-datacenter/datastore/DatastoreCluster-NFS/Datastore-NFS-19"
				return p
			}(),
		},
		{
			name: "Multi-zone platform failureDomain topology missing datacenter",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Datacenter = ""
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.topology\.datacenter: Required value: must specify a datacenter$`,
		},
		{
			name: "Multi-zone platform failureDomain topology missing computeCluster",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.ComputeCluster = ""
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.topology\.computeCluster: Required value: must specify a computeCluster$`,
		},
		{
			name: "Multi-zone platform failureDomain topology missing datastore",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Datastore = ""
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.topology\.datastore: Required value: must specify a datastore$`,
		},
		{
			name: "Multi-zone platform failureDomain folder as name not path",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Folder = "test-folder"
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.topology\.folder: Invalid value: "test-folder": full path of folder must be provided in format /<datacenter>/vm/<folder>$`,
		},
		{
			name: "Multi-zone platform failureDomain folder in wrong datacenter",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Folder = "/other-datacenter/vm/test-folder"
				return p
			}(),
			expectedError: `^test-path\.failureDomains\.topology\.folder: Invalid value: "/other-datacenter/vm/test-folder": the folder defined does not exist in the correct datacenter$`,
		},
		{
			name: "Valid HostGroup failure domain",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].RegionType = vsphere.ComputeClusterFailureDomain
				p.FailureDomains[0].ZoneType = vsphere.HostGroupFailureDomain
				p.FailureDomains[0].Topology.HostGroup = "host-group-a"
				p.FailureDomains[1].RegionType = vsphere.ComputeClusterFailureDomain
				p.FailureDomains[1].ZoneType = vsphere.HostGroupFailureDomain
				p.FailureDomains[1].Topology.HostGroup = "host-group-b"
				return p
			}(),
		},
		{
			name: "HostGroup regionType is not allowed",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].RegionType = vsphere.HostGroupFailureDomain
				p.FailureDomains[0].ZoneType = vsphere.HostGroupFailureDomain
				p.FailureDomains[0].Topology.HostGroup = "host-group-a"
				return p
			}(),
			expectedError: `test-path\.failureDomains\.regionType: Required value: region type cannot be used for host group failure domains`,
		},
		{
			name: "HostGroup zoneType requires hostGroup topology field",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].RegionType = vsphere.ComputeClusterFailureDomain
				p.FailureDomains[0].ZoneType = vsphere.HostGroupFailureDomain
				// intentionally leave HostGroup empty
				return p
			}(),
			expectedError: `test-path\.failureDomains\.topology\.hostGroup: Required value: must not be empty if zoneType is HostGroup`,
		},
		{
			name: "ComputeCluster regionType requires HostGroup zoneType",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[1].RegionType = vsphere.ComputeClusterFailureDomain
				p.FailureDomains[1].ZoneType = vsphere.ComputeClusterFailureDomain
				return p
			}(),
			expectedError: `test-path\.failureDomains\[1\]\.regionType: Required value: zoneType must be HostGroup, test-path\.failureDomains\[1\]\.zoneType: Required value: zoneType must be HostGroup when regionType is ComputeCluster`,
		},
		{
			name:     "allowed load balancer field with OpenShift managed default",
			platform: validPlatform(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.LoadBalancer = &configv1.VSpherePlatformLoadBalancer{
							Type: configv1.LoadBalancerTypeOpenShiftManagedDefault,
						}
						return p
					}(),
				},
			},
		},
		{
			name:     "allowed load balancer field with user-managed",
			platform: validPlatform(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.LoadBalancer = &configv1.VSpherePlatformLoadBalancer{
							Type: configv1.LoadBalancerTypeUserManaged,
						}
						return p
					}(),
				},
			},
		},
		{
			name:     "allowed load balancer field invalid type",
			platform: validPlatform(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.LoadBalancer = &configv1.VSpherePlatformLoadBalancer{
							Type: "FooBar",
						}
						return p
					}(),
				},
			},
			expectedError: `^test-path\.loadBalancer.type: Invalid value: "FooBar": invalid load balancer type`,
		},
		{
			name: "external DNS records with user-managed load balancer",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.DNSRecordsType = configv1.DNSRecordsTypeExternal
				p.LoadBalancer = &configv1.VSpherePlatformLoadBalancer{
					Type: configv1.LoadBalancerTypeUserManaged,
				}
				return p
			}(),
		},
		{
			name: "external DNS records without load balancer",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.DNSRecordsType = configv1.DNSRecordsTypeExternal
				return p
			}(),
			expectedError: `^test-path\.dnsRecordsType: Invalid value: "External": external DNS records can only be configured with user-managed loadbalancers$`,
		},
		{
			name: "external DNS records with OpenShift managed load balancer",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.DNSRecordsType = configv1.DNSRecordsTypeExternal
				p.LoadBalancer = &configv1.VSpherePlatformLoadBalancer{
					Type: configv1.LoadBalancerTypeOpenShiftManagedDefault,
				}
				return p
			}(),
			expectedError: `^test-path\.dnsRecordsType: Invalid value: "External": external DNS records can only be configured with user-managed loadbalancers$`,
		},
		{
			name: "Static IP - valid",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				return p
			}(),
			config: validStaticIPInstallConfig(),
		},
		{
			name: "Static IP - no hosts configured",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				return p
			}(),
			config: validStaticIPInstallConfig(),
		},
		{
			name: "Static IP - invalid Role",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].Role = "crazy-uncle"
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `test-path.hosts.role: Unsupported value: "crazy-uncle": supported values: "bootstrap", "compute", "control-plane"`,
		},
		{
			name: "Static IP - invalid FailureDomain",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].FailureDomain = "north-pole"
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.failureDomain: Invalid value: "north-pole": failure domain not found$`,
		},
		{
			name: "Static IP - missing NetworkDevice",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice = nil
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.networkDevice: Required value: must specify networkDevice configuration$`,
		},
		{
			name: "Static IP - missing IP",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.IPAddrs = nil
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.ipAddrs: Required value: must specify a IP$`,
		},
		{
			name: "Static IP - invalid IP",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.IPAddrs[0] = "86.7.5.309/24"
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.ipAddrs: Invalid value: "86.7.5.309/24": invalid CIDR address: 86.7.5.309/24$`,
		},
		{
			name: "Static IP - invalid IP blank",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.IPAddrs[0] = ""
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.ipAddrs: Required value: must specify a IP address with CIDR$`,
		},
		{
			name: "Static IP - invalid IP CIDR",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.IPAddrs[0] = "86.7.5.309/55"
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.ipAddrs: Invalid value: "86.7.5.309/55": invalid CIDR address: 86.7.5.309/55$`,
		},
		{
			name: "Static IP - invalid IP missing CIDR",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.IPAddrs[0] = "86.7.5.309"
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.ipAddrs: Invalid value: "86.7.5.309": invalid CIDR address: 86.7.5.309$`,
		},
		{
			name: "Static IP - valid Gateway IPv4",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.Gateway = "192.168.100.125"
				return p
			}(),
			config: validStaticIPInstallConfig(),
		},
		{
			name: "Static IP - invalid Gateway IPv4",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.Gateway = "86.7.5.309"
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.gateway: Invalid value: "86.7.5.309": "86.7.5.309" is not a valid IP$`,
		},
		{
			name: "Static IP - valid Gateway IPv6",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.Gateway = "2001:db8:3333:4444:5555:6666:7777:8888"
				return p
			}(),
			config: validStaticIPInstallConfig(),
		},
		{
			name: "Static IP - invalid Gateway IPv6",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.Gateway = "8888:666:7777:5555:3333:0000:9999:JENNY"
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.gateway: Invalid value: "8888:666:7777:5555:3333:0000:9999:JENNY": "8888:666:7777:5555:3333:0000:9999:JENNY" is not a valid IP$`,
		},
		{
			name: "Static IP - More than 3 nameservers",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				p.Hosts[1].NetworkDevice.Nameservers = []string{"86.75.30.9", "86.75.30.8", "86.75.30.7", "86.75.30.6"}
				return p
			}(),
			config:        validStaticIPInstallConfig(),
			expectedError: `^test-path.hosts.nameservers: Too many: 4: must have at most 3 items$`,
		},
		{
			name: "Static IP - No bootstrap host",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				return p
			}(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.Hosts = validHosts()[1:]
						return p
					}(),
				},
				ControlPlane: &types.MachinePool{
					Name:     "master",
					Replicas: pointer.Int64(3),
				},
				Compute: []types.MachinePool{
					{
						Name:     "worker",
						Replicas: pointer.Int64(3),
					},
				},
			},
			expectedError: `^test-path.hosts: Invalid value: "bootstrap": a single host with the bootstrap role must be defined$`,
		},
		{
			name: "Static IP - Multiple bootstrap hosts",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				return p
			}(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.Hosts = append(validHosts(), validHosts()[0])
						return p
					}(),
				},
				ControlPlane: &types.MachinePool{
					Name:     "master",
					Replicas: pointer.Int64(3),
				},
				Compute: []types.MachinePool{
					{
						Name:     "worker",
						Replicas: pointer.Int64(3),
					},
				},
			},
			expectedError: `^test-path.hosts: Invalid value: "bootstrap": a single host with the bootstrap role must be defined$`,
		},
		{
			name: "Static IP - Not enough control-planes",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				return p
			}(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.Hosts = validHosts()
						return p
					}(),
				},
				ControlPlane: &types.MachinePool{
					Name:     "master",
					Replicas: pointer.Int64(4),
				},
				Compute: []types.MachinePool{
					{
						Name:     "worker",
						Replicas: pointer.Int64(3),
					},
				},
			},
			expectedError: `^test-path.hosts: Invalid value: "control-plane": not enough hosts found \(3\) to support all the configured control plane replicas \(4\)$`,
		},
		{
			name: "Static IP - Too many control-planes",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				return p
			}(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.Hosts = validHosts()
						return p
					}(),
				},
				ControlPlane: &types.MachinePool{
					Name:     "master",
					Replicas: pointer.Int64(2),
				},
				Compute: []types.MachinePool{
					{
						Name:     "worker",
						Replicas: pointer.Int64(3),
					},
				},
			},
			expectedError: `^test-path.hosts: Invalid value: "control-plane": too many hosts found \(3\) for the configured control plane replicas \(2\)$`,
		},
		{
			name: "Static IP - Not enough workers",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				return p
			}(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.Hosts = validHosts()
						return p
					}(),
				},
				ControlPlane: &types.MachinePool{
					Name:     "master",
					Replicas: pointer.Int64(3),
				},
				Compute: []types.MachinePool{
					{
						Name:     "worker",
						Replicas: pointer.Int64(4),
					},
				},
			},
			expectedError: `^test-path.hosts: Invalid value: "compute": not enough hosts found \(3\) to support all the configured compute replicas \(4\)$`,
		},
		{
			name: "Static IP - Too many workers",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				return p
			}(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.Hosts = validHosts()
						return p
					}(),
				},
				ControlPlane: &types.MachinePool{
					Name:     "master",
					Replicas: pointer.Int64(3),
				},
				Compute: []types.MachinePool{
					{
						Name:     "worker",
						Replicas: pointer.Int64(2),
					},
				},
			},
			expectedError: `^test-path.hosts: Invalid value: "compute": too many hosts found \(3\) for the configured compute replicas \(2\)$`,
		},
		{
			name: "Static IP - Not enough control-plane and workers",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.Hosts = validHosts()
				return p
			}(),
			config: &types.InstallConfig{
				FeatureSet: configv1.TechPreviewNoUpgrade,
				Platform: types.Platform{
					VSphere: func() *vsphere.Platform {
						p := validPlatform()
						p.Hosts = validHosts()
						return p
					}(),
				},
				ControlPlane: &types.MachinePool{
					Name:     "master",
					Replicas: pointer.Int64(4),
				},
				Compute: []types.MachinePool{
					{
						Name:     "worker",
						Replicas: pointer.Int64(4),
					},
				},
			},
			expectedError: `^\[test-path.hosts: Invalid value: "control-plane": not enough hosts found \(3\) to support all the configured control plane replicas \(4\), test-path.hosts: Invalid value: "compute": not enough hosts found \(3\) to support all the configured compute replicas \(4\)]$`,
		},
		{
			name: "Multi NIC - Too many NICs",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Networks = []string{"vlan_1", "vlan_2", "vlan_3", "vlan_4", "vlan_5", "vlan_6", "vlan_7", "vlan_8", "vlan_9", "vlan_10", "vlan_11"}
				return p
			}(),
			expectedError: `test-path.failureDomains.topology.networks: Too many: 11: must have at most 10 items`,
		},
		{
			name: "Multi NIC - Not enough NICs",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Networks = []string{}
				return p
			}(),
			expectedError: `test-path.failureDomains.topology.networks: Required value: must specify a network`,
		},
		{
			name: "Valid - template without clusterOSImage",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Template = "/test-datacenter/vm/test-template"
				return p
			}(),
		},
		{
			name: "Valid - clusterOSImage without template",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.ClusterOSImage = "http://example.com/rhcos.ova"
				return p
			}(),
		},
		{
			name: "Invalid - both template and clusterOSImage",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains[0].Topology.Template = "/test-datacenter/vm/test-template"
				p.ClusterOSImage = "http://example.com/rhcos.ova"
				return p
			}(),
			expectedError: `test-path.failureDomains.topology.template: Invalid value: "/test-datacenter/vm/test-template": cannot be specified when clusterOSImage is set, test-path.clusterOSImage: Invalid value: "http://example.com/rhcos.ova": cannot be specified when failuredomain.topology.template is set`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Build default wrapping installConfig
			if tc.config == nil {
				tc.config = installConfig().build()
				tc.config.VSphere = tc.platform
			}
			if tc.config.VSphere == nil {
				fmt.Printf("Setting vsphere: %v", tc.platform)
				tc.config.VSphere = tc.platform
			}
			err := ValidatePlatform(tc.config.VSphere, false, field.NewPath("test-path"), tc.config).ToAggregate()
			if tc.expectedError == "" {
				assert.NoError(t, err)
			} else {
				assert.Regexp(t, regexp.MustCompile(tc.expectedError), err)
			}
		})
	}
}

type installConfigBuilder struct {
	types.InstallConfig
}

func installConfig() *installConfigBuilder {
	return &installConfigBuilder{
		InstallConfig: types.InstallConfig{},
	}
}

func (icb *installConfigBuilder) build() *types.InstallConfig {
	return &icb.InstallConfig
}

func TestValidateFailureDomainStaleVCenter(t *testing.T) {
	cases := []struct {
		name        string
		platform    *vsphere.Platform
		expectError string
	}{
		{
			name: "second failure domain with invalid server should report error",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains = append(p.FailureDomains, vsphere.FailureDomain{
					Name:   "test-east-3a",
					Region: "test-east",
					Zone:   "test-east-3a",
					Server: "non-existent-vcenter",
					Topology: vsphere.Topology{
						Datacenter:     "test-datacenter",
						ComputeCluster: "/test-datacenter/host/test-cluster",
						Datastore:      "/test-datacenter/datastore/test-datastore",
						Networks:       []string{"test-portgroup"},
						ResourcePool:   "/test-datacenter/host/test-cluster/Resources/test-resourcepool",
						Folder:         "/test-datacenter/vm/test-folder",
					},
				})
				return p
			}(),
			expectError: "server does not exist in vcenters",
		},
		{
			name: "second failure domain with invalid server should not validate datacenter against wrong vcenter",
			platform: func() *vsphere.Platform {
				p := validPlatform()
				p.FailureDomains = append(p.FailureDomains, vsphere.FailureDomain{
					Name:   "test-east-3a",
					Region: "test-east",
					Zone:   "test-east-3a",
					Server: "non-existent-vcenter",
					Topology: vsphere.Topology{
						Datacenter:     "wrong-datacenter",
						ComputeCluster: "/wrong-datacenter/host/test-cluster",
						Datastore:      "/wrong-datacenter/datastore/test-datastore",
						Networks:       []string{"test-portgroup"},
						Folder:         "/wrong-datacenter/vm/test-folder",
					},
				})
				return p
			}(),
			expectError: "server does not exist in vcenters",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fldPath := field.NewPath("platform", "vsphere", "failureDomains")
			platformPath := field.NewPath("platform", "vsphere")
			errs := validateFailureDomains(tc.platform, platformPath, fldPath, false)

			found := false
			for _, e := range errs {
				if strings.Contains(e.Error(), tc.expectError) {
					found = true
				}
			}
			if !found {
				t.Errorf("expected error containing %q but got: %v", tc.expectError, errs)
			}
		})
	}
}
