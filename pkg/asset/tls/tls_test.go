package tls

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	libcrypto "github.com/openshift/library-go/pkg/crypto"
)

func TestSelfSignedCertificate(t *testing.T) {
	key, err := PrivateKey()
	if err != nil {
		t.Fatalf("Failed to generate Private Key: %v", err)
	}
	cases := []struct {
		cfg *CertCfg
		err bool
	}{
		{
			cfg: &CertCfg{
				Validity:  time.Hour * 5,
				KeyUsages: x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
				Subject: pkix.Name{
					CommonName:         "root_ca",
					OrganizationalUnit: []string{"openshift"},
				},
				IsCA: true,
			},
			err: false,
		},
		{
			cfg: &CertCfg{
				KeyUsages: x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
				Subject: pkix.Name{
					CommonName: "root_ca",
				},
				IsCA: false,
			},
			err: true,
		},
		{
			cfg: &CertCfg{
				KeyUsages: x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
				Subject: pkix.Name{
					OrganizationalUnit: []string{"openshift"},
				},
			},
			err: true,
		},
	}
	for i, c := range cases {
		if _, err := SelfSignedCertificate(c.cfg, key); (err != nil) != c.err {
			no := "no"
			if c.err {
				no = "an"
			}
			t.Errorf("test case %d: expected %s error, got %v", i, no, err)
		}
	}
}

func TestSignedCertificate(t *testing.T) {
	key, err := PrivateKey()
	if err != nil {
		t.Fatalf("Failed to generate private key: %v", err)
	}

	cases := []struct {
		Subject            pkix.Name
		SignatureAlgorithm x509.SignatureAlgorithm
		err                bool
	}{
		{
			Subject: pkix.Name{
				CommonName:         "csr",
				OrganizationalUnit: []string{"openshift"},
			},
			err: false,
		},
		{
			Subject: pkix.Name{},
			err:     false,
		},
		{
			Subject: pkix.Name{
				CommonName:         "csr-wrong-alg",
				OrganizationalUnit: []string{"openshift"},
			},
			SignatureAlgorithm: 123,
			err:                true,
		},
	}
	for i, c := range cases {
		csrTmpl := x509.CertificateRequest{
			Subject:            c.Subject,
			SignatureAlgorithm: c.SignatureAlgorithm,
		}
		if _, err := x509.CreateCertificateRequest(rand.Reader, &csrTmpl, key); (err != nil) != c.err {
			no := "no"
			if c.err {
				no = "an"
			}
			t.Errorf("test case %d: expected %s error, got %v", i, no, err)
		}
	}
}

func TestGenerateRSAPrivateKey(t *testing.T) {
	cases := []struct {
		name    string
		keySize int32
	}{
		{"RSA 2048", 2048},
		{"RSA 4096", 4096},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key, err := GenerateRSAPrivateKey(tc.keySize)
			assert.NoError(t, err)
			assert.IsType(t, &rsa.PrivateKey{}, key)
			assert.Equal(t, int(tc.keySize), key.N.BitLen())
		})
	}
}

func TestGenerateSelfSignedCertificateWithParams(t *testing.T) {
	cases := []struct {
		name            string
		params          libcrypto.KeySpec
		expectKeyType   interface{}
		expectPubKeyAlg x509.PublicKeyAlgorithm
	}{
		{
			name: "RSA 4096 CA",
			params: libcrypto.KeySpec{
				Algorithm: libcrypto.RSAKeyAlgorithm,
				RSABits:   4096,
			},
			expectKeyType:   &rsa.PrivateKey{},
			expectPubKeyAlg: x509.RSA,
		},
		{
			name: "ECDSA P384 CA",
			params: libcrypto.KeySpec{
				Algorithm:  libcrypto.ECDSAKeyAlgorithm,
				ECDSACurve: libcrypto.P384,
			},
			expectKeyType:   &ecdsa.PrivateKey{},
			expectPubKeyAlg: x509.ECDSA,
		},
		{
			name: "RSA 2048 CA (default)",
			params: libcrypto.KeySpec{
				Algorithm: libcrypto.RSAKeyAlgorithm,
				RSABits:   2048,
			},
			expectKeyType:   &rsa.PrivateKey{},
			expectPubKeyAlg: x509.RSA,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &CertCfg{
				Subject:  pkix.Name{CommonName: "test-ca", OrganizationalUnit: []string{"openshift"}},
				Validity: time.Hour,
				IsCA:     true,
			}
			key, cert, err := GenerateSelfSignedCertificate(cfg, tc.params)
			assert.NoError(t, err)
			assert.IsType(t, tc.expectKeyType, key)

			switch k := key.(type) {
			case *rsa.PrivateKey:
				assert.Equal(t, tc.params.RSABits, k.N.BitLen())
			case *ecdsa.PrivateKey:
				assert.Equal(t, "P-384", k.Curve.Params().Name)
			}

			assert.Equal(t, tc.expectPubKeyAlg, cert.PublicKeyAlgorithm)
			assert.True(t, cert.IsCA)
		})
	}
}

func TestKeyUsageForAlgorithm(t *testing.T) {
	cases := []struct {
		name      string
		params    libcrypto.KeySpec
		isCA      bool
		wantUsage x509.KeyUsage
		notUsage  x509.KeyUsage
	}{
		{
			name:      "RSA signer",
			params:    libcrypto.KeySpec{Algorithm: libcrypto.RSAKeyAlgorithm, RSABits: 2048},
			isCA:      true,
			wantUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		},
		{
			name:      "ECDSA signer",
			params:    libcrypto.KeySpec{Algorithm: libcrypto.ECDSAKeyAlgorithm, ECDSACurve: libcrypto.P256},
			isCA:      true,
			wantUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
			notUsage:  x509.KeyUsageKeyEncipherment,
		},
		{
			name:      "RSA non-CA",
			params:    libcrypto.KeySpec{Algorithm: libcrypto.RSAKeyAlgorithm, RSABits: 2048},
			isCA:      false,
			wantUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			notUsage:  x509.KeyUsageCertSign,
		},
		{
			name:      "ECDSA non-CA",
			params:    libcrypto.KeySpec{Algorithm: libcrypto.ECDSAKeyAlgorithm, ECDSACurve: libcrypto.P384},
			isCA:      false,
			wantUsage: x509.KeyUsageDigitalSignature,
			notUsage:  x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &CertCfg{
				Subject:  pkix.Name{CommonName: "test", OrganizationalUnit: []string{"openshift"}},
				Validity: time.Hour,
				IsCA:     tc.isCA,
			}
			_, cert, err := GenerateSelfSignedCertificate(cfg, tc.params)
			assert.NoError(t, err)
			assert.Equal(t, tc.wantUsage, cert.KeyUsage, "KeyUsage mismatch")
			if tc.notUsage != 0 {
				assert.Zero(t, cert.KeyUsage&tc.notUsage, "unexpected KeyUsage bits set")
			}
		})
	}
}

func TestSignatureAlgorithmAutoDetection(t *testing.T) {
	cases := []struct {
		name     string
		params   libcrypto.KeySpec
		expected x509.SignatureAlgorithm
	}{
		{
			name:     "RSA",
			params:   libcrypto.KeySpec{Algorithm: libcrypto.RSAKeyAlgorithm, RSABits: 2048},
			expected: x509.SHA256WithRSA,
		},
		{
			name:     "ECDSA P256",
			params:   libcrypto.KeySpec{Algorithm: libcrypto.ECDSAKeyAlgorithm, ECDSACurve: libcrypto.P256},
			expected: x509.ECDSAWithSHA256,
		},
		{
			name:     "ECDSA P384",
			params:   libcrypto.KeySpec{Algorithm: libcrypto.ECDSAKeyAlgorithm, ECDSACurve: libcrypto.P384},
			expected: x509.ECDSAWithSHA384,
		},
		{
			name:     "ECDSA P521",
			params:   libcrypto.KeySpec{Algorithm: libcrypto.ECDSAKeyAlgorithm, ECDSACurve: libcrypto.P521},
			expected: x509.ECDSAWithSHA512,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &CertCfg{
				Subject:  pkix.Name{CommonName: "test-sig", OrganizationalUnit: []string{"openshift"}},
				Validity: time.Hour,
				IsCA:     true,
			}
			_, cert, err := GenerateSelfSignedCertificate(cfg, tc.params)
			assert.NoError(t, err)
			assert.Equal(t, tc.expected, cert.SignatureAlgorithm)
		})
	}
}
