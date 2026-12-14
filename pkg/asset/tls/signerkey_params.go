package tls //nolint:revive // pre-existing package name

import (
	"context"
	"fmt"

	configv1alpha1 "github.com/openshift/api/config/v1alpha1"
	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/installconfig"
	pkidefaults "github.com/openshift/installer/pkg/types/pki"
	libcrypto "github.com/openshift/library-go/pkg/crypto"
	libpki "github.com/openshift/library-go/pkg/pki"
)

// SignerKeyParams resolves the effective PKI configuration for certificate
// generation. It has no asset dependencies and reads install-config.yaml
// directly from disk so that signer certs can be generated without triggering
// standard InstallConfig validation. When no install-config is present (e.g.
// agent create certificates, node-joiner add-nodes), Generate() leaves
// ConfigurablePKIEnabled false, which causes all cert assets to take the
// legacy RSA-2048 code path.
type SignerKeyParams struct {
	// Profile is the resolved PKI profile. Only meaningful when
	// ConfigurablePKIEnabled is true.
	Profile configv1alpha1.PKIProfile

	// ConfigurablePKIEnabled indicates whether the ConfigurablePKI feature
	// gate is active. When false, cert assets take the legacy code path.
	ConfigurablePKIEnabled bool

	// UserProvidedProfile indicates whether the user specified a pki stanza in
	// install-config. It selects Custom over Default certificate management so
	// that an explicitly configured profile stays pinned even when it matches
	// the current default. Only meaningful when ConfigurablePKIEnabled is true.
	UserProvidedProfile bool

	// PQCEnabled indicates whether install-config enables post-quantum
	// cryptography. When true, every certificate resolved through
	// ResolveKeyGen gets an ML-DSA key, regardless of the PKI profile.
	PQCEnabled bool
}

// KeyGenEnabled reports whether cert assets should resolve their keys through
// ResolveKeyGen instead of taking the legacy RSA-2048 path.
func (s *SignerKeyParams) KeyGenEnabled() bool {
	return s.ConfigurablePKIEnabled || s.PQCEnabled
}

var _ asset.WritableAsset = (*SignerKeyParams)(nil)

// Name returns a human-friendly name for the asset.
func (*SignerKeyParams) Name() string {
	return "Signer Key Parameters"
}

// Dependencies returns no dependencies. See Load() for why this asset does
// not depend on the standard InstallConfig asset.
func (*SignerKeyParams) Dependencies() []asset.Asset {
	return []asset.Asset{}
}

// Generate is the fallback when Load() finds no install-config on disk
// (e.g. agent flow). It leaves ConfigurablePKIEnabled false so all cert
// assets take the legacy RSA-2048 path.
func (s *SignerKeyParams) Generate(_ context.Context, _ asset.Parents) error {
	return nil
}

// Files returns nil — this asset has no on-disk representation.
func (*SignerKeyParams) Files() []*asset.File {
	return nil
}

// Load reads install-config.yaml through the standard LoadFromFile pipeline
// (strict YAML, deprecated field conversion, defaults) and extracts the
// effective PKI profile. Returns (false, nil) when the file is missing,
// allowing the asset store to fall back to the state file between
// multi-step invocations (e.g. create manifests followed by create cluster).
//
// This asset does not depend on the InstallConfig asset because that would
// pull platform validation and cloud API calls into codepaths that generate
// signer certs without credentials (agent create certificates, node-joiner).
func (s *SignerKeyParams) Load(f asset.FileFetcher) (bool, error) {
	base := &installconfig.AssetBase{}
	found, err := base.LoadFromFile(f)
	if !found || err != nil {
		return found, err
	}
	s.Profile, s.ConfigurablePKIEnabled = pkidefaults.EffectiveProfile(base.Config)
	s.UserProvidedProfile = s.ConfigurablePKIEnabled && base.Config.PKI != nil
	s.PQCEnabled = base.Config.PQCEnabled()
	return true, nil
}

// Spec returns the PKI resource spec the installer writes to the cluster.
//
// It still uses the deprecated certificateManagement shape: library-go
// translates it into spec.certificates for consumers on the new shape, while
// consumers that haven't migrated can still read it. Install-time
// certificates are resolved from this same spec (see ResolveKeyGen), so they
// match what operators resolve after install.
//
//nolint:staticcheck // the old shape stays until all PKI consumers read spec.certificates
func (s *SignerKeyParams) Spec() configv1alpha1.PKISpec {
	// A user-provided pki stanza selects Custom management so the configured
	// profile stays pinned across releases; otherwise Default is used, allowing
	// the profile to track OpenShift best practices as they evolve.
	certMgmt := configv1alpha1.PKICertificateManagement{
		Mode: configv1alpha1.PKICertificateManagementModeDefault,
	}
	if s.UserProvidedProfile {
		certMgmt = configv1alpha1.PKICertificateManagement{
			Mode: configv1alpha1.PKICertificateManagementModeCustom,
			Custom: configv1alpha1.CustomPKIPolicy{
				PKIProfile: s.Profile,
			},
		}
	}
	return configv1alpha1.PKISpec{CertificateManagement: certMgmt}
}

// ResolveSignerKeyGen resolves the KeyPairGenerator for a signer certificate
// from the profile.
func (s *SignerKeyParams) ResolveSignerKeyGen(certName string) (libcrypto.KeyPairGenerator, error) {
	return s.ResolveKeyGen(libpki.CertificateTypeCA, certName)
}

// ResolveKeyGen resolves the KeyPairGenerator for a certificate of the given
// type from the profile, or returns the ML-DSA generator when PQC is enabled.
func (s *SignerKeyParams) ResolveKeyGen(certType libpki.CertificateType, certName string) (libcrypto.KeyPairGenerator, error) {
	if s.PQCEnabled {
		return pqcKeyGen, nil
	}
	spec, err := libpki.NewStaticConfigProvider(s.Spec()).Config()
	if err != nil {
		return nil, fmt.Errorf("failed to read PKI config for %s certificate %q: %w", certType, certName, err)
	}
	resolved, err := libpki.ResolveCertificateConfig(spec.Certificates, certType, certName)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve PKI config for %s certificate %q: %w", certType, certName, err)
	}
	if resolved.Key == nil {
		return nil, fmt.Errorf("no key configuration resolved for %s certificate %q", certType, certName)
	}
	return resolved.Key, nil
}
