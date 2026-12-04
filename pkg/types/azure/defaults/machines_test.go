package defaults

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/azure"
)

func TestInstanceTypes(t *testing.T) {
	cases := []struct {
		name                 string
		cloud                azure.CloudEnvironment
		arch                 types.Architecture
		expectedControlPlane string
		expectedCompute      string
	}{
		{
			name:                 "public cloud",
			cloud:                azure.PublicCloud,
			arch:                 types.ArchitectureAMD64,
			expectedControlPlane: "Standard_D8as_v5",
			expectedCompute:      "Standard_D4as_v5",
		},
		{
			name:                 "public cloud arm64",
			cloud:                azure.PublicCloud,
			arch:                 types.ArchitectureARM64,
			expectedControlPlane: "Standard_D8ps_v5",
			expectedCompute:      "Standard_D4ps_v5",
		},
		{
			name:                 "Azure Stack",
			cloud:                azure.StackCloud,
			arch:                 types.ArchitectureAMD64,
			expectedControlPlane: "Standard_DS4_v2",
			expectedCompute:      "Standard_DS3_v2",
		},
		{
			name:                 "AzureUSSecCloud",
			cloud:                azure.USSecCloud,
			arch:                 types.ArchitectureAMD64,
			expectedControlPlane: "Standard_DC8s_v3",
			expectedCompute:      "Standard_DC8s_v3",
		},
		{
			name:                 "AzureUSNatCloud",
			cloud:                azure.USNatCloud,
			arch:                 types.ArchitectureAMD64,
			expectedControlPlane: "Standard_DC8s_v3",
			expectedCompute:      "Standard_DC8s_v3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expectedControlPlane, ControlPlaneInstanceType(tc.cloud, "region", tc.arch))
			assert.Equal(t, tc.expectedCompute, ComputeInstanceType(tc.cloud, "region", tc.arch))
		})
	}
}
