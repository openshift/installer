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
	Profile configv1alpha1.PKIProfile //nolint:staticcheck // deprecated shape, emitted via certificateManagement

	// ConfigurablePKIEnabled indicates whether the ConfigurablePKI feature
	// gate is active. When false, cert assets take the legacy code path.
	ConfigurablePKIEnabled bool

	// UserProvidedProfile indicates whether the user specified a pki stanza in
	// install-config. It selects Custom over Default certificate management so
	// that an explicitly configured profile stays pinned even when it matches
	// the current default. Only meaningful when ConfigurablePKIEnabled is true.
	UserProvidedProfile bool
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
// (e.g. agent flow). It resolves the profile the same way Load() does for a
// nil InstallConfig, leaving ConfigurablePKIEnabled false so other cert
// assets take the legacy RSA-2048 path, while still populating Profile so
// SignerCertificates.Key reflects that same legacy default.
func (s *SignerKeyParams) Generate(_ context.Context, _ asset.Parents) error {
	s.Profile, s.ConfigurablePKIEnabled = pkidefaults.EffectiveProfile(nil)
	return nil
}

// Files returns nil — this asset has no on-disk representation.
func (*SignerKeyParams) Files() []*asset.File {
	return nil
}

// KeyConfig returns the resolved key generation parameters for signer
// certificates, for runtime scripts that need to pick a matching algorithm
// without parsing a certificate. SignerCertificates.Key is already fully
// resolved by EffectiveProfile — called by both Load and Generate — so it
// can be returned directly.
func (s *SignerKeyParams) KeyConfig() configv1alpha1.KeyConfig { //nolint:staticcheck // deprecated PKIProfile shape, see Profile field above
	return s.Profile.SignerCertificates.Key //nolint:staticcheck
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
	return true, nil
}

// ResolveSignerKeyGen resolves the KeyPairGenerator for a signer certificate
// from the profile.
func (s *SignerKeyParams) ResolveSignerKeyGen(certName string) (libcrypto.KeyPairGenerator, error) {
	return s.ResolveKeyGen(libpki.CertificateTypeSigner, certName)
}

// ResolveKeyGen resolves the KeyPairGenerator for a certificate of the given
// type from the profile.
func (s *SignerKeyParams) ResolveKeyGen(certType libpki.CertificateType, certName string) (libcrypto.KeyPairGenerator, error) {
	provider := libpki.NewStaticPKIProfileProvider(&s.Profile)
	resolved, err := libpki.ResolveCertificateConfig(provider, certType, certName)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve PKI config for %s certificate %q: %w", certType, certName, err)
	}
	if resolved == nil {
		return nil, fmt.Errorf("no PKI config resolved for %s certificate %q", certType, certName)
	}
	return resolved.Key, nil
}
