package vsphere

import (
	"testing"

	"github.com/openshift/installer/pkg/types"
	vspheretypes "github.com/openshift/installer/pkg/types/vsphere"
)

func TestMetadataUsesInstallerCredentials(t *testing.T) {
	tests := []struct {
		name      string
		installer *vspheretypes.Credential
		wantUser  string
	}{
		{
			name:      "installer credentials are used for destroy metadata",
			installer: &vspheretypes.Credential{User: "installer-user", Password: "installer-pass"},
			wantUser:  "installer-user",
		},
		{
			name:     "installer credentials fall back to machine management",
			wantUser: "machine-user",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &types.InstallConfig{
				Platform: types.Platform{VSphere: &vspheretypes.Platform{
					CredentialType: vspheretypes.CredentialTypeComponentScoped,
					VCenters: []vspheretypes.VCenter{{
						Server: "vcenter.example.com",
						ComponentCredentials: &vspheretypes.ComponentCredentials{
							MachineManagement: vspheretypes.Credential{User: "machine-user", Password: "machine-pass"},
							Installer:         tt.installer,
						},
					}},
				}},
			}

			metadata, err := Metadata(config)
			if err != nil {
				t.Fatal(err)
			}
			if got := metadata.VCenters[0].Username; got != tt.wantUser {
				t.Errorf("username = %q, want %q", got, tt.wantUser)
			}
		})
	}
}

func TestMetadataReturnsCredentialLookupError(t *testing.T) {
	config := &types.InstallConfig{
		Platform: types.Platform{VSphere: &vspheretypes.Platform{
			CredentialType: vspheretypes.CredentialTypeComponentScoped,
			VCenters: []vspheretypes.VCenter{{
				Server: "vcenter.example.com",
			}},
		}},
	}

	_, err := Metadata(config)
	if err == nil {
		t.Fatal("expected missing component credentials error")
	}
}
