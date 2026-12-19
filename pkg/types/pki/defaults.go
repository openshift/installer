//nolint:staticcheck // Builds the deprecated PKIProfile shape still emitted via certificateManagement.
package pki

import (
	configv1alpha1 "github.com/openshift/api/config/v1alpha1"
	features "github.com/openshift/api/features"
	"github.com/openshift/installer/pkg/types"
	libpki "github.com/openshift/library-go/pkg/pki"
)

// EffectiveProfile returns the resolved PKI profile and whether ConfigurablePKI is enabled.
//   - Feature gate off: returns an explicit RSA-2048 profile (legacy behavior) and false.
//   - Feature gate on: returns library-go's DefaultPKIProfile() and true.
func EffectiveProfile(ic *types.InstallConfig) (configv1alpha1.PKIProfile, bool) {
	if ic == nil || !ic.Enabled(features.FeatureGateConfigurablePKI) {
		rsa2048 := configv1alpha1.KeyConfig{
			Algorithm: configv1alpha1.KeyAlgorithmRSA,
			RSA:       configv1alpha1.RSAKeyConfig{KeySize: 2048},
		}
		return configv1alpha1.PKIProfile{
			Defaults: configv1alpha1.DefaultCertificateConfig{
				Key: rsa2048,
			},
			SignerCertificates: configv1alpha1.CertificateConfig{
				Key: rsa2048,
			},
		}, false
	}

	return libpki.DefaultPKIProfile(), true
}
