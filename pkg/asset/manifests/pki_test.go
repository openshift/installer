//nolint:staticcheck // Tests the deprecated certificateManagement shape still emitted by PKIConfiguration.
package manifests

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/yaml"

	configv1alpha1 "github.com/openshift/api/config/v1alpha1"
	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/tls"
	libpki "github.com/openshift/library-go/pkg/pki"
)

func TestPKIConfigurationGenerate(t *testing.T) {
	testCases := []struct {
		name            string
		signerKeyParams *tls.SignerKeyParams
		expectEmpty     bool
		expectMode      configv1alpha1.PKICertificateManagementMode
	}{
		{
			name: "feature gate disabled - no manifest generated",
			signerKeyParams: &tls.SignerKeyParams{
				ConfigurablePKIEnabled: false,
			},
			expectEmpty: true,
		},
		{
			name: "feature gate enabled, no user profile - mode Default",
			signerKeyParams: &tls.SignerKeyParams{
				Profile:                libpki.DefaultPKIProfile(),
				ConfigurablePKIEnabled: true,
			},
			expectEmpty: false,
			expectMode:  configv1alpha1.PKICertificateManagementModeDefault,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			parents := asset.Parents{}
			parents.Add(tc.signerKeyParams)

			pkiAsset := &PKIConfiguration{}
			err := pkiAsset.Generate(context.Background(), parents)
			if !assert.NoError(t, err) {
				return
			}

			if tc.expectEmpty {
				assert.Empty(t, pkiAsset.Files())
				return
			}

			if !assert.Len(t, pkiAsset.Files(), 1) {
				return
			}
			assert.Equal(t, "manifests/cluster-pki-02-config.yaml", pkiAsset.Files()[0].Filename)

			// Unmarshal and verify the CR structure
			var pkiCR configv1alpha1.PKI
			err = yaml.Unmarshal(pkiAsset.Files()[0].Data, &pkiCR)
			if !assert.NoError(t, err) {
				return
			}

			assert.Equal(t, "config.openshift.io/v1alpha1", pkiCR.APIVersion)
			assert.Equal(t, "PKI", pkiCR.Kind)
			assert.Equal(t, "cluster", pkiCR.Name)
			assert.Equal(t, tc.expectMode, pkiCR.Spec.CertificateManagement.Mode)
		})
	}
}
