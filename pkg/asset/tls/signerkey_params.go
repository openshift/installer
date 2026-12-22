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
	// Profile is the resolved PKI spec. Only meaningful when
	// ConfigurablePKIEnabled is true.
	Profile configv1alpha1.PKISpec

	// ConfigurablePKIEnabled indicates whether the ConfigurablePKI feature
	// gate is active. When false, cert assets take the legacy code path.
	ConfigurablePKIEnabled bool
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

// KeyConfig returns the resolved key generation parameters for signer
// certificates, for runtime scripts that need to pick a matching algorithm
// without parsing a certificate.
func (s *SignerKeyParams) KeyConfig() configv1alpha1.PKIKeyConfig {
	if !s.ConfigurablePKIEnabled {
		return configv1alpha1.PKIKeyConfig{
			Algorithm: configv1alpha1.PKIKeyAlgorithmRSA,
			RSA:       configv1alpha1.PKIRSAKeyConfig{KeySize: 2048},
		}
	}
	if key := s.Profile.Certificates.CACertificates.Key; key.Algorithm != "" {
		return key
	}
	return s.Profile.Certificates.Defaults.Key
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
	s.Profile, s.ConfigurablePKIEnabled, err = pkidefaults.EffectivePKISpec(base.Config)
	return true, err
}

// ResolveSignerKeyGen resolves the KeyPairGenerator for a signer certificate
// from the profile.
func (s *SignerKeyParams) ResolveSignerKeyGen(certName string) (libcrypto.KeyPairGenerator, error) {
	return s.ResolveKeyGen(libpki.CertificateTypeCA, certName)
}

// ResolveKeyGen resolves the KeyPairGenerator for a certificate of the given
// type from the profile.
func (s *SignerKeyParams) ResolveKeyGen(certType libpki.CertificateType, certName string) (libcrypto.KeyPairGenerator, error) {
	resolved, err := libpki.ResolveCertificateConfig(s.Profile.Certificates, certType, certName)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve PKI config for %s certificate %q: %w", certType, certName, err)
	}
	return resolved.Key.KeyPairGenerator()
}
