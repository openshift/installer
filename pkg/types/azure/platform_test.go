package azure

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSetBaseDomain(t *testing.T) {
	zoneID := "/subscriptions/<subid>/resourceGroups/<rg_name>/providers/Microsoft.Network/dnszones/<zone_name>"
	tests := []struct {
		name          string
		zoneID        string
		wantGroupName string
		wantErr       bool
	}{
		{name: "valid zone ID", zoneID: zoneID, wantGroupName: "<rg_name>"},
		{name: "empty zone ID", zoneID: "", wantErr: true},
		{name: "short zone ID", zoneID: "/subscriptions/sub", wantErr: true},
		{name: "missing resource group", zoneID: "/subscriptions/sub/resourceGroups", wantErr: true},
		{name: "empty resource group", zoneID: "/subscriptions/sub/resourceGroups/", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			platform := Platform{BaseDomainResourceGroupName: "unchanged"}
			err := platform.SetBaseDomain(tc.zoneID)
			if tc.wantErr {
				assert.Error(t, err)
				assert.Equal(t, "unchanged", platform.BaseDomainResourceGroupName)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.wantGroupName, platform.BaseDomainResourceGroupName)
		})
	}
}
