package tls

import (
	"crypto"
	"crypto/mldsa"
	"crypto/x509"
	"fmt"

	libcrypto "github.com/openshift/library-go/pkg/crypto"
	libpki "github.com/openshift/library-go/pkg/pki"
)

// mldsaKeyPairGenerator generates ML-DSA key pairs. library-go has no ML-DSA
// support yet (its key encoding and subject key ID helpers reject ML-DSA
// keys), so certificates for keys from this generator are built by the
// installer instead of library-go; see isInstallerLocalKeyGen.
type mldsaKeyPairGenerator struct {
	params mldsa.Parameters
}

var _ libcrypto.KeyPairGenerator = mldsaKeyPairGenerator{}

// pqcKeyGen is the generator used for every certificate when PQC is enabled.
var pqcKeyGen = mldsaKeyPairGenerator{params: mldsa.MLDSA65()}

func (g mldsaKeyPairGenerator) GenerateKeyPair() (crypto.PublicKey, crypto.PrivateKey, error) {
	key, err := mldsa.GenerateKey(g.params)
	if err != nil {
		return nil, nil, fmt.Errorf("error generating %s private key: %w", g.params, err)
	}
	return key.Public(), key, nil
}

func (g mldsaKeyPairGenerator) Matches(pub crypto.PublicKey) error {
	mldsaPub, ok := pub.(*mldsa.PublicKey)
	if !ok {
		return fmt.Errorf("public key is %T, not *mldsa.PublicKey", pub)
	}
	if mldsaPub.Parameters() != g.params {
		return fmt.Errorf("ML-DSA parameter set is %s, not %s", mldsaPub.Parameters(), g.params)
	}
	return nil
}

// isInstallerLocalKeyGen reports whether certificates for keys from keyGen
// must be built by the installer because library-go cannot handle the key type.
func isInstallerLocalKeyGen(keyGen libcrypto.KeyPairGenerator) bool {
	_, ok := keyGen.(mldsaKeyPairGenerator)
	return ok
}

// keyUsageForPublicKey returns the x509.KeyUsage flags for pub. Like ECDSA,
// ML-DSA keys can only sign; other key types defer to library-go.
func keyUsageForPublicKey(pub crypto.PublicKey) x509.KeyUsage {
	if _, ok := pub.(*mldsa.PublicKey); ok {
		return x509.KeyUsageDigitalSignature
	}
	return libcrypto.KeyUsageForPublicKey(pub)
}

// extKeyUsagesForCertType returns the extended key usages library-go would
// set for certType, used when a certificate is built locally without explicit
// ExtKeyUsages.
func extKeyUsagesForCertType(certType libpki.CertificateType) []x509.ExtKeyUsage {
	switch certType {
	case libpki.CertificateTypeServer:
		return []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	case libpki.CertificateTypeClient:
		return []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	case libpki.CertificateTypePeer:
		return []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
	default:
		return nil
	}
}
