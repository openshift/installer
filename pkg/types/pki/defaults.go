package pki

import (
	"fmt"

	configv1alpha1 "github.com/openshift/api/config/v1alpha1"
	features "github.com/openshift/api/features"
	"github.com/openshift/installer/pkg/types"
)

var supportedProfiles = []string{
	types.PKIProfileDefault,
	types.PKIProfileLegacy,
}

// EffectivePKISpec returns the resolved PKI spec and whether ConfigurablePKI is enabled.
//   - Feature gate off: returns an empty spec and false; callers take the legacy RSA-2048 path.
//   - Feature gate on, no profile set: returns the Default profile and true.
//   - Feature gate on, profile set: returns the selected profile and true.
//   - signerCertificates, when set, overrides the CA key of the selected profile.
func EffectivePKISpec(ic *types.InstallConfig) (configv1alpha1.PKISpec, bool, error) {
	if ic == nil || !ic.Enabled(features.FeatureGateConfigurablePKI) {
		return configv1alpha1.PKISpec{}, false, nil
	}

	profile := types.PKIProfileDefault
	if ic.PKI != nil && ic.PKI.Profile != "" {
		profile = ic.PKI.Profile
	}

	spec, err := SpecForProfile(profile)
	if err != nil {
		return spec, true, err
	}

	if ic.PKI != nil && ic.PKI.SignerCertificates != nil {
		spec.Certificates.CACertificates = toAPICertificateConfig(*ic.PKI.SignerCertificates)
	}

	return spec, true, nil
}

// SpecForProfile expands a named install-config PKI profile into a fully
// specified PKI spec. Only the installer knows about profile names; the
// cluster PKI resource carries the expanded values only.
func SpecForProfile(profile string) (configv1alpha1.PKISpec, error) {
	rsa2048 := configv1alpha1.PKIKeyConfig{Algorithm: configv1alpha1.PKIKeyAlgorithmRSA, RSA: configv1alpha1.PKIRSAKeyConfig{KeySize: 2048}}
	ecdsa := func(curve configv1alpha1.PKIECDSACurve) configv1alpha1.PKIKeyConfig {
		return configv1alpha1.PKIKeyConfig{Algorithm: configv1alpha1.PKIKeyAlgorithmECDSA, ECDSA: configv1alpha1.PKIECDSAKeyConfig{Curve: curve}}
	}

	switch profile {
	case types.PKIProfileDefault:
		return configv1alpha1.PKISpec{
			Certificates: configv1alpha1.PKICertificatePolicy{
				Defaults:       configv1alpha1.PKIDefaultCertificateConfig{Key: ecdsa(configv1alpha1.PKIECDSACurveP256)},
				CACertificates: configv1alpha1.PKICertificateConfig{Key: ecdsa(configv1alpha1.PKIECDSACurveP384)},
			},
		}, nil
	case types.PKIProfileLegacy:
		// Reproduces pre-ConfigurablePKI behavior: RSA 2048 for all PKI-managed
		// certificates, except the node CSR and OLM packageserver certificates
		// that were already ECDSA P-256, and the RSA 2048 bound service account
		// token signing key.
		// TODO: the named certificate names are placeholders pending
		// registration with the owning components (MCO, CNO, OLM).
		p256 := ecdsa(configv1alpha1.PKIECDSACurveP256)
		named := func(name string) configv1alpha1.PKINamedCertificateConfig {
			return configv1alpha1.PKINamedCertificateConfig{Name: name, PKICertificateConfig: configv1alpha1.PKICertificateConfig{Key: p256}}
		}
		return configv1alpha1.PKISpec{
			Certificates: configv1alpha1.PKICertificatePolicy{
				Defaults: configv1alpha1.PKIDefaultCertificateConfig{Key: rsa2048},
				NamedCertificates: []configv1alpha1.PKINamedCertificateConfig{
					named("openshift.io/kubelet-client"),
					named("openshift.io/kubelet-server"),
					named("openshift.io/multus-client"),
					named("openshift.io/ovnkube-client"),
					named("operators.coreos.com/packageserver-service-cert"),
				},
			},
			Keys: configv1alpha1.PKIKeyPolicy{
				NamedKeys: []configv1alpha1.PKINamedKeyConfig{
					{Name: "openshift.io/kube-apiserver.bound-service-account-token-signer", Key: rsa2048},
				},
			},
		}, nil
	default:
		return configv1alpha1.PKISpec{}, fmt.Errorf("unsupported PKI profile %q", profile)
	}
}

func toAPICertificateConfig(local types.CertificateConfig) configv1alpha1.PKICertificateConfig {
	apiKey := configv1alpha1.PKIKeyConfig{
		Algorithm: configv1alpha1.PKIKeyAlgorithm(local.Key.Algorithm),
	}
	if local.Key.RSA != nil {
		apiKey.RSA = configv1alpha1.PKIRSAKeyConfig{KeySize: local.Key.RSA.KeySize}
	}
	if local.Key.ECDSA != nil {
		apiKey.ECDSA = configv1alpha1.PKIECDSAKeyConfig{Curve: configv1alpha1.PKIECDSACurve(local.Key.ECDSA.Curve)}
	}
	return configv1alpha1.PKICertificateConfig{Key: apiKey}
}
