package defaults

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openshift/installer/pkg/types/openstack"
)

func TestGetServerGroupPolicy(t *testing.T) {
	cases := []struct {
		name               string
		machinePool        *openstack.MachinePool
		defaultMachinePool *openstack.MachinePool
		expected           openstack.ServerGroupPolicy
	}{
		{
			name:     "nil pools",
			expected: openstack.SGPolicySoftAntiAffinity,
		},
		{
			name:        "unset machine pool with nil default",
			machinePool: &openstack.MachinePool{},
			expected:    openstack.SGPolicySoftAntiAffinity,
		},
		{
			name:               "nil machine pool with unset default",
			defaultMachinePool: &openstack.MachinePool{},
			expected:           openstack.SGPolicySoftAntiAffinity,
		},
		{
			name:               "unset policies",
			machinePool:        &openstack.MachinePool{},
			defaultMachinePool: &openstack.MachinePool{},
			expected:           openstack.SGPolicySoftAntiAffinity,
		},
		{
			name:               "nil machine pool inherits default",
			defaultMachinePool: &openstack.MachinePool{ServerGroupPolicy: openstack.SGPolicyAffinity},
			expected:           openstack.SGPolicyAffinity,
		},
		{
			name:               "unset machine pool inherits default",
			machinePool:        &openstack.MachinePool{},
			defaultMachinePool: &openstack.MachinePool{ServerGroupPolicy: openstack.SGPolicyAntiAffinity},
			expected:           openstack.SGPolicyAntiAffinity,
		},
		{
			name:        "machine pool with nil default",
			machinePool: &openstack.MachinePool{ServerGroupPolicy: openstack.SGPolicySoftAffinity},
			expected:    openstack.SGPolicySoftAffinity,
		},
		{
			name:               "machine pool with unset default",
			machinePool:        &openstack.MachinePool{ServerGroupPolicy: openstack.SGPolicyAntiAffinity},
			defaultMachinePool: &openstack.MachinePool{},
			expected:           openstack.SGPolicyAntiAffinity,
		},
		{
			name:               "machine pool overrides default",
			machinePool:        &openstack.MachinePool{ServerGroupPolicy: openstack.SGPolicyAffinity},
			defaultMachinePool: &openstack.MachinePool{ServerGroupPolicy: openstack.SGPolicyAntiAffinity},
			expected:           openstack.SGPolicyAffinity,
		},
		{
			name:               "explicit soft anti affinity overrides default",
			machinePool:        &openstack.MachinePool{ServerGroupPolicy: openstack.SGPolicySoftAntiAffinity},
			defaultMachinePool: &openstack.MachinePool{ServerGroupPolicy: openstack.SGPolicyAffinity},
			expected:           openstack.SGPolicySoftAntiAffinity,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, GetServerGroupPolicy(tc.machinePool, tc.defaultMachinePool))
		})
	}
}
