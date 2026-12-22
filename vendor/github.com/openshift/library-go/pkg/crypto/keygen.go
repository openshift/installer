package crypto

import (
	gocrypto "crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"fmt"
)

// KeyAlgorithm identifies the key generation algorithm.
type KeyAlgorithm string

const (
	// RSAKeyAlgorithm specifies RSA key generation.
	RSAKeyAlgorithm KeyAlgorithm = "RSA"
	// ECDSAKeyAlgorithm specifies ECDSA key generation.
	ECDSAKeyAlgorithm KeyAlgorithm = "ECDSA"
)

// KeyPairGenerator generates a cryptographic key pair. Obtain this package's
// implementations through KeySpec.KeyPairGenerator, or through the
// NewRSAKeyPairGenerator / NewECDSAKeyPairGenerator wrappers over it.
//
// KeyPairGenerator is opaque: it only produces keys. To inspect or compare
// keys against a configuration, use KeySpec.Matches and
// KeySpecFromPublicKey.
type KeyPairGenerator interface {
	GenerateKeyPair() (gocrypto.PublicKey, gocrypto.PrivateKey, error)
}

// keyPairGenerator is the single implementation of KeyPairGenerator produced
// by KeySpec.KeyPairGenerator. All algorithm-specific behavior derives from
// the spec.
type keyPairGenerator struct {
	spec KeySpec
}

var _ KeyPairGenerator = keyPairGenerator{}

// NewRSAKeyPairGenerator returns a KeyPairGenerator for RSA keys of the given
// size in bits. It rejects sizes below MinRSAKeySize; which sizes above the
// floor are allowed is left to the caller's configuration validation. It is
// a thin wrapper over KeySpec.KeyPairGenerator, kept so that existing
// callers do not break.
func NewRSAKeyPairGenerator(bits int) (KeyPairGenerator, error) {
	return KeySpec{Algorithm: RSAKeyAlgorithm, RSABits: bits}.KeyPairGenerator()
}

// NewECDSAKeyPairGenerator returns a KeyPairGenerator for ECDSA keys on the
// given named curve. It is a thin wrapper over KeySpec.KeyPairGenerator,
// kept so that existing callers do not break.
func NewECDSAKeyPairGenerator(curve ECDSACurve) (KeyPairGenerator, error) {
	return KeySpec{Algorithm: ECDSAKeyAlgorithm, ECDSACurve: curve}.KeyPairGenerator()
}

func (g keyPairGenerator) GenerateKeyPair() (gocrypto.PublicKey, gocrypto.PrivateKey, error) {
	pub, priv, err := generateKeyPair(g.spec)
	if err != nil {
		return nil, nil, err
	}
	// Self-check: a generated key must satisfy the spec it was generated
	// for. A failure here is a bug in this package, not in the caller's
	// configuration.
	if err := g.spec.Matches(pub); err != nil {
		return nil, nil, fmt.Errorf("generated key does not match its own spec: %w", err)
	}
	return pub, priv, nil
}

func generateKeyPair(spec KeySpec) (gocrypto.PublicKey, gocrypto.PrivateKey, error) {
	switch spec.Algorithm {
	case RSAKeyAlgorithm:
		return generateRSAKeyPair(spec.RSABits)
	case ECDSAKeyAlgorithm:
		return generateECDSAKeyPair(spec.ECDSACurve)
	default:
		return nil, nil, fmt.Errorf("unknown key algorithm: %q", spec.Algorithm)
	}
}

func generateRSAKeyPair(bits int) (gocrypto.PublicKey, gocrypto.PrivateKey, error) {
	privateKey, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return nil, nil, err
	}
	return &privateKey.PublicKey, privateKey, nil
}

func generateECDSAKeyPair(curve ECDSACurve) (gocrypto.PublicKey, gocrypto.PrivateKey, error) {
	ellipticCurve, err := ellipticCurveFor(curve)
	if err != nil {
		return nil, nil, err
	}
	privateKey, err := ecdsa.GenerateKey(ellipticCurve, rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return &privateKey.PublicKey, privateKey, nil
}

// KeyUsageForPublicKey returns the x509.KeyUsage flags appropriate for the
// given public key type. ECDSA keys use DigitalSignature only; RSA keys also
// include KeyEncipherment.
func KeyUsageForPublicKey(pub gocrypto.PublicKey) x509.KeyUsage {
	switch pub.(type) {
	case *ecdsa.PublicKey:
		return x509.KeyUsageDigitalSignature
	default:
		return x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature
	}
}

// SubjectKeyIDFromPublicKey computes a truncated SHA-256 hash suitable for
// use as a certificate SubjectKeyId from any supported public key type.
// This uses the first 160 bits of the SHA-256 hash per RFC 7093, consistent
// with the Go standard library since Go 1.25 (go.dev/issue/71746) and
// Let's Encrypt. Prior Go versions used SHA-1 which is not FIPS-compatible.
func SubjectKeyIDFromPublicKey(pub gocrypto.PublicKey) ([]byte, error) {
	var rawBytes []byte
	switch pub := pub.(type) {
	case *rsa.PublicKey:
		rawBytes = pub.N.Bytes()
	case *ecdsa.PublicKey:
		ecdhKey, err := pub.ECDH()
		if err != nil {
			return nil, fmt.Errorf("failed to convert ECDSA public key: %w", err)
		}
		rawBytes = ecdhKey.Bytes()
	default:
		return nil, fmt.Errorf("unsupported public key type: %T", pub)
	}
	hash := sha256.Sum256(rawBytes)
	return hash[:20], nil
}
