package tls

import (
	"context"
	"crypto/mldsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openshift/installer/pkg/asset"
	libpki "github.com/openshift/library-go/pkg/pki"
)

func TestPQCCertificateChain(t *testing.T) {
	params := &SignerKeyParams{PQCEnabled: true}
	require.True(t, params.KeyGenEnabled())

	caKeyGen, err := params.ResolveSignerKeyGen("test-signer")
	require.NoError(t, err)

	// No OU, like the image-based ingress operator signer: the library-go
	// path it replaces only needs a common name.
	ca := &SelfSignedCertKey{}
	err = ca.Generate(context.Background(), &CertCfg{
		Subject:  pkix.Name{CommonName: "test-signer"},
		Validity: ValidityTenYears(),
		IsCA:     true,
	}, "test-signer", caKeyGen)
	require.NoError(t, err)

	caCert := assertMLDSACertKey(t, ca.Cert(), ca.Key())
	assert.True(t, caCert.IsCA)
	assert.Equal(t, x509.KeyUsageDigitalSignature|x509.KeyUsageCertSign, caCert.KeyUsage)

	roots := x509.NewCertPool()
	roots.AddCert(caCert)

	testCases := []struct {
		certType       libpki.CertificateType
		expectExtUsage []x509.ExtKeyUsage
	}{
		{certType: libpki.CertificateTypeServer, expectExtUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}},
		{certType: libpki.CertificateTypeClient, expectExtUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
		{certType: libpki.CertificateTypePeer, expectExtUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}},
	}
	for _, tc := range testCases {
		t.Run(string(tc.certType), func(t *testing.T) {
			keyGen, err := params.ResolveKeyGen(tc.certType, "test-leaf")
			require.NoError(t, err)

			// ExtKeyUsages is left unset to check it is derived from the
			// certificate type, as library-go does.
			leafCfg := &CertCfg{
				Subject:     pkix.Name{CommonName: "system:test", Organization: []string{"test-group"}},
				DNSNames:    []string{"test.example.com"},
				IPAddresses: []net.IP{net.ParseIP("10.0.0.1")},
				Validity:    ValidityTenYears(),
				CertType:    tc.certType,
			}
			leaf := &SignedCertKey{}
			err = leaf.Generate(context.Background(), leafCfg, ca, "test-leaf", AppendParent, keyGen)
			require.NoError(t, err)

			leafCert := assertMLDSACertKey(t, leaf.Cert(), leaf.Key())
			assert.False(t, leafCert.IsCA)
			assert.Equal(t, x509.KeyUsageDigitalSignature, leafCert.KeyUsage)
			assert.Equal(t, tc.expectExtUsage, leafCert.ExtKeyUsage)
			assert.Equal(t, leafCfg.Subject.CommonName, leafCert.Subject.CommonName)

			_, err = leafCert.Verify(x509.VerifyOptions{
				Roots:     roots,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
			})
			assert.NoError(t, err, "leaf certificate does not chain to the ML-DSA CA")

			// Re-signing with the existing key keeps the ML-DSA key.
			keyPEM, certPEM, err := RegenerateSignedCertKey(leafCfg, ca, DoNotAppendParent, leaf.Key())
			require.NoError(t, err)
			assert.Equal(t, leaf.Key(), keyPEM)
			assertMLDSACertKey(t, certPEM, keyPEM)
		})
	}
}

func TestPQCServiceAccountKeyPair(t *testing.T) {
	for _, pqc := range []bool{false, true} {
		parents := asset.Parents{}
		parents.Add(&SignerKeyParams{PQCEnabled: pqc})

		kp := &ServiceAccountKeyPair{}
		require.NoError(t, kp.Generate(context.Background(), parents))

		key, err := PemToPrivateKey(kp.Private())
		require.NoError(t, err)
		_, isMLDSA := key.(*mldsa.PrivateKey)
		assert.Equal(t, pqc, isMLDSA, "PQC=%t: unexpected private key type %T", pqc, key)

		block, _ := pem.Decode(kp.Public())
		require.NotNil(t, block)
		pub, err := x509.ParsePKIXPublicKey(block.Bytes)
		require.NoError(t, err)
		_, isMLDSA = pub.(*mldsa.PublicKey)
		assert.Equal(t, pqc, isMLDSA, "PQC=%t: unexpected public key type %T", pqc, pub)
	}
}

// assertMLDSACertKey checks that certPEM's first certificate uses an
// ML-DSA-65 key that matches keyPEM, and returns it.
func assertMLDSACertKey(t *testing.T, certPEM, keyPEM []byte) *x509.Certificate {
	t.Helper()
	cert, err := PemToCertificate(certPEM)
	require.NoError(t, err)
	assert.Equal(t, x509.MLDSA, cert.PublicKeyAlgorithm)
	assert.Equal(t, x509.MLDSA65, cert.SignatureAlgorithm)
	assert.NotEmpty(t, cert.SubjectKeyId)

	key, err := PemToPrivateKey(keyPEM)
	require.NoError(t, err)
	mldsaKey, ok := key.(*mldsa.PrivateKey)
	require.True(t, ok, "expected an ML-DSA private key, got %T", key)
	assert.True(t, mldsaKey.PublicKey().Equal(cert.PublicKey), "certificate does not match its private key")
	return cert
}
