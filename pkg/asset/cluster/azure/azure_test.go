package azure

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openshift/installer/pkg/types"
	azuretypes "github.com/openshift/installer/pkg/types/azure"
)

func TestMetadataIncludesCloudName(t *testing.T) {
	config := &types.InstallConfig{
		Platform: types.Platform{
			Azure: &azuretypes.Platform{
				CloudName:   azuretypes.StackCloud,
				ARMEndpoint: "https://management.ash.example.com/",
			},
		},
	}

	metadata := Metadata(config)
	assert.Equal(t, azuretypes.StackCloud, metadata.CloudName)
	assert.Equal(t, "https://management.ash.example.com/", metadata.ARMEndpoint)
}
