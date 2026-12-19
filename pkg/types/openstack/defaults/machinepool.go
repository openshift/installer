package defaults

import "github.com/openshift/installer/pkg/types/openstack"

// DefaultRootVolumeAZ returns the default value for Root Volume availability zone.
func DefaultRootVolumeAZ() string {
	return ""
}

// DefaultComputeAZ returns the default value for Compute availability zone.
func DefaultComputeAZ() string {
	return ""
}

// GetServerGroupPolicy returns the server group policy set in the given machine-pool, or in the default one, or falls back to soft-anti-affinity.
func GetServerGroupPolicy(machinePool, defaultMachinePool *openstack.MachinePool) openstack.ServerGroupPolicy {
	if machinePool != nil && machinePool.ServerGroupPolicy.IsSet() {
		return machinePool.ServerGroupPolicy
	}
	if defaultMachinePool != nil && defaultMachinePool.ServerGroupPolicy.IsSet() {
		return defaultMachinePool.ServerGroupPolicy
	}
	return openstack.SGPolicySoftAntiAffinity
}
