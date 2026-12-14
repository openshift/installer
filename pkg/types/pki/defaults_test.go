package pki

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/yaml"

	configv1 "github.com/openshift/api/config/v1"
	configv1alpha1 "github.com/openshift/api/config/v1alpha1"
	"github.com/openshift/installer/pkg/types"
)

const expectedDefaultSpec = `certificates:
  caCertificates:
    key:
      algorithm: ECDSA
      ecdsa:
        curve: P384
  defaults:
    key:
      algorithm: ECDSA
      ecdsa:
        curve: P256
`

const expectedLegacySpec = `certificates:
  defaults:
    key:
      algorithm: RSA
      rsa:
        keySize: 2048
  namedCertificates:
  - key:
      algorithm: ECDSA
      ecdsa:
        curve: P256
    name: openshift.io/kubelet-client
  - key:
      algorithm: ECDSA
      ecdsa:
        curve: P256
    name: openshift.io/kubelet-server
  - key:
      algorithm: ECDSA
      ecdsa:
        curve: P256
    name: openshift.io/multus-client
  - key:
      algorithm: ECDSA
      ecdsa:
        curve: P256
    name: openshift.io/ovnkube-client
  - key:
      algorithm: ECDSA
      ecdsa:
        curve: P256
    name: operators.coreos.com/packageserver-service-cert
keys:
  namedKeys:
  - key:
      algorithm: RSA
      rsa:
        keySize: 2048
    name: openshift.io/kube-apiserver.bound-service-account-token-signer
`

func TestSpecForProfile(t *testing.T) {
	for profile, expected := range map[string]string{
		types.PKIProfileDefault: expectedDefaultSpec,
		types.PKIProfileLegacy:  expectedLegacySpec,
	} {
		t.Run(profile, func(t *testing.T) {
			spec, err := SpecForProfile(profile)
			assert.NoError(t, err)
			data, err := yaml.Marshal(spec)
			assert.NoError(t, err)
			assert.Equal(t, expected, string(data))
		})
	}

	_, err := SpecForProfile("Bogus")
	assert.Error(t, err)
}

func TestEffectivePKISpec(t *testing.T) {
	techPreview := func(pki *types.PKIConfig) *types.InstallConfig {
		return &types.InstallConfig{FeatureSet: configv1.TechPreviewNoUpgrade, PKI: pki}
	}
	mustSpec := func(profile string) configv1alpha1.PKISpec {
		s, err := SpecForProfile(profile)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	withCA := func(s configv1alpha1.PKISpec, key configv1alpha1.PKIKeyConfig) configv1alpha1.PKISpec {
		s.Certificates.CACertificates = configv1alpha1.PKICertificateConfig{Key: key}
		return s
	}
	rsa4096 := configv1alpha1.PKIKeyConfig{Algorithm: configv1alpha1.PKIKeyAlgorithmRSA, RSA: configv1alpha1.PKIRSAKeyConfig{KeySize: 4096}}
	signerRSA4096 := &types.CertificateConfig{
		Key: types.KeyConfig{Algorithm: types.KeyAlgorithmRSA, RSA: &types.RSAKeyConfig{KeySize: 4096}},
	}

	testCases := []struct {
		name          string
		ic            *types.InstallConfig
		expectEnabled bool
		expectSpec    configv1alpha1.PKISpec
		expectErr     bool
	}{
		{
			name:          "feature gate off",
			ic:            &types.InstallConfig{FeatureSet: configv1.Default},
			expectEnabled: false,
		},
		{
			name:          "pki nil uses Default profile",
			ic:            techPreview(nil),
			expectEnabled: true,
			expectSpec:    mustSpec(types.PKIProfileDefault),
		},
		{
			name:          "empty profile uses Default profile",
			ic:            techPreview(&types.PKIConfig{}),
			expectEnabled: true,
			expectSpec:    mustSpec(types.PKIProfileDefault),
		},
		{
			name:          "Legacy profile",
			ic:            techPreview(&types.PKIConfig{Profile: types.PKIProfileLegacy}),
			expectEnabled: true,
			expectSpec:    mustSpec(types.PKIProfileLegacy),
		},
		{
			name:          "signerCertificates overrides Default CA key",
			ic:            techPreview(&types.PKIConfig{SignerCertificates: signerRSA4096}),
			expectEnabled: true,
			expectSpec:    withCA(mustSpec(types.PKIProfileDefault), rsa4096),
		},
		{
			name:          "signerCertificates overrides Legacy CA key",
			ic:            techPreview(&types.PKIConfig{Profile: types.PKIProfileLegacy, SignerCertificates: signerRSA4096}),
			expectEnabled: true,
			expectSpec:    withCA(mustSpec(types.PKIProfileLegacy), rsa4096),
		},
		{
			name:          "unsupported profile",
			ic:            techPreview(&types.PKIConfig{Profile: "PostQuantum"}),
			expectEnabled: true,
			expectErr:     true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			spec, enabled, err := EffectivePKISpec(tc.ic)
			assert.Equal(t, tc.expectEnabled, enabled)
			if tc.expectErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.expectSpec, spec)
		})
	}
}
