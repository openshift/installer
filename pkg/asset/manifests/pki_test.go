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
		name                string
		signerKeyParams     *tls.SignerKeyParams
		expectEmpty         bool
		expectMode          configv1alpha1.PKICertificateManagementMode
		expectSignerAlgo    configv1alpha1.KeyAlgorithm
		expectSignerRSA     int32
		expectSignerCurve   configv1alpha1.ECDSACurve
		expectDefaultsAlgo  configv1alpha1.KeyAlgorithm
		expectDefaultsCurve configv1alpha1.ECDSACurve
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
				UserProvidedProfile:    false,
			},
			expectEmpty: false,
			expectMode:  configv1alpha1.PKICertificateManagementModeDefault,
		},
		{
			name: "feature gate enabled, user profile equals default - mode Custom",
			signerKeyParams: &tls.SignerKeyParams{
				Profile:                libpki.DefaultPKIProfile(),
				ConfigurablePKIEnabled: true,
				UserProvidedProfile:    true,
			},
			expectEmpty:         false,
			expectMode:          configv1alpha1.PKICertificateManagementModeCustom,
			expectSignerAlgo:    configv1alpha1.KeyAlgorithmECDSA,
			expectSignerCurve:   configv1alpha1.ECDSACurveP384,
			expectDefaultsAlgo:  configv1alpha1.KeyAlgorithmECDSA,
			expectDefaultsCurve: configv1alpha1.ECDSACurveP256,
		},
		{
			name: "feature gate enabled, pki RSA-4096",
			signerKeyParams: &tls.SignerKeyParams{
				Profile: configv1alpha1.PKIProfile{
					Defaults: configv1alpha1.DefaultCertificateConfig{
						Key: configv1alpha1.KeyConfig{
							Algorithm: configv1alpha1.KeyAlgorithmECDSA,
							ECDSA:     configv1alpha1.ECDSAKeyConfig{Curve: configv1alpha1.ECDSACurveP256},
						},
					},
					SignerCertificates: configv1alpha1.CertificateConfig{
						Key: configv1alpha1.KeyConfig{
							Algorithm: configv1alpha1.KeyAlgorithmRSA,
							RSA:       configv1alpha1.RSAKeyConfig{KeySize: 4096},
						},
					},
				},
				ConfigurablePKIEnabled: true,
				UserProvidedProfile:    true,
			},
			expectEmpty:         false,
			expectMode:          configv1alpha1.PKICertificateManagementModeCustom,
			expectSignerAlgo:    configv1alpha1.KeyAlgorithmRSA,
			expectSignerRSA:     4096,
			expectDefaultsAlgo:  configv1alpha1.KeyAlgorithmECDSA,
			expectDefaultsCurve: configv1alpha1.ECDSACurveP256,
		},
		{
			name: "feature gate enabled, pki ECDSA P-384",
			signerKeyParams: &tls.SignerKeyParams{
				Profile: configv1alpha1.PKIProfile{
					Defaults: configv1alpha1.DefaultCertificateConfig{
						Key: configv1alpha1.KeyConfig{
							Algorithm: configv1alpha1.KeyAlgorithmECDSA,
							ECDSA:     configv1alpha1.ECDSAKeyConfig{Curve: configv1alpha1.ECDSACurveP256},
						},
					},
					SignerCertificates: configv1alpha1.CertificateConfig{
						Key: configv1alpha1.KeyConfig{
							Algorithm: configv1alpha1.KeyAlgorithmECDSA,
							ECDSA:     configv1alpha1.ECDSAKeyConfig{Curve: configv1alpha1.ECDSACurveP384},
						},
					},
				},
				ConfigurablePKIEnabled: true,
				UserProvidedProfile:    true,
			},
			expectEmpty:         false,
			expectMode:          configv1alpha1.PKICertificateManagementModeCustom,
			expectSignerAlgo:    configv1alpha1.KeyAlgorithmECDSA,
			expectSignerCurve:   configv1alpha1.ECDSACurveP384,
			expectDefaultsAlgo:  configv1alpha1.KeyAlgorithmECDSA,
			expectDefaultsCurve: configv1alpha1.ECDSACurveP256,
		},
		{
			name: "feature gate enabled, pki RSA-2048 explicit",
			signerKeyParams: &tls.SignerKeyParams{
				Profile: configv1alpha1.PKIProfile{
					Defaults: configv1alpha1.DefaultCertificateConfig{
						Key: configv1alpha1.KeyConfig{
							Algorithm: configv1alpha1.KeyAlgorithmECDSA,
							ECDSA:     configv1alpha1.ECDSAKeyConfig{Curve: configv1alpha1.ECDSACurveP256},
						},
					},
					SignerCertificates: configv1alpha1.CertificateConfig{
						Key: configv1alpha1.KeyConfig{
							Algorithm: configv1alpha1.KeyAlgorithmRSA,
							RSA:       configv1alpha1.RSAKeyConfig{KeySize: 2048},
						},
					},
				},
				ConfigurablePKIEnabled: true,
				UserProvidedProfile:    true,
			},
			expectEmpty:         false,
			expectMode:          configv1alpha1.PKICertificateManagementModeCustom,
			expectSignerAlgo:    configv1alpha1.KeyAlgorithmRSA,
			expectSignerRSA:     2048,
			expectDefaultsAlgo:  configv1alpha1.KeyAlgorithmECDSA,
			expectDefaultsCurve: configv1alpha1.ECDSACurveP256,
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

			if tc.expectMode != configv1alpha1.PKICertificateManagementModeCustom {
				return
			}

			profile := pkiCR.Spec.CertificateManagement.Custom.PKIProfile

			// Verify defaults. The user cannot configure the defaults section, so
			// it is always the ECDSA library-go default when the CR is emitted.
			assert.Equal(t, tc.expectDefaultsAlgo, profile.Defaults.Key.Algorithm)
			assert.Equal(t, tc.expectDefaultsCurve, profile.Defaults.Key.ECDSA.Curve)

			// Verify signerCertificates
			assert.Equal(t, tc.expectSignerAlgo, profile.SignerCertificates.Key.Algorithm)
			if tc.expectSignerAlgo == configv1alpha1.KeyAlgorithmRSA {
				assert.Equal(t, tc.expectSignerRSA, profile.SignerCertificates.Key.RSA.KeySize)
			}
			if tc.expectSignerAlgo == configv1alpha1.KeyAlgorithmECDSA {
				assert.Equal(t, tc.expectSignerCurve, profile.SignerCertificates.Key.ECDSA.Curve)
			}
		})
	}
}
