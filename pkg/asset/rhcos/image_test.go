package rhcos

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openshift/installer/pkg/asset/installconfig"
	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/azure"
)

func TestOSImageAzureClusterOSImage(t *testing.T) {
	const clusterOSImage = "https://storage.example.invalid/vhd/rhcos.vhd"

	cases := []struct {
		name      string
		cloudName azure.CloudEnvironment
	}{
		{
			name:      "Azure Stack uses clusterOSImage",
			cloudName: azure.StackCloud,
		},
		{
			name:      "AzureUSSecCloud uses clusterOSImage",
			cloudName: azure.USSecCloud,
		},
		{
			name:      "AzureUSNatCloud uses clusterOSImage",
			cloudName: azure.USNatCloud,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ic := installconfig.MakeAsset(&types.InstallConfig{
				Platform: types.Platform{
					Azure: &azure.Platform{
						CloudName:      tc.cloudName,
						ClusterOSImage: clusterOSImage,
					},
				},
			})

			image, err := osImage(context.Background(), ic, &types.MachinePool{Architecture: types.ArchitectureAMD64})
			require.NoError(t, err)
			assert.Equal(t, clusterOSImage, image)
		})
	}
}
