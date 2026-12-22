package tls

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"math"
	"math/big"
	"net"
	"time"

	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"

	features "github.com/openshift/api/features"
	"github.com/openshift/installer/pkg/asset/installconfig"
	libcrypto "github.com/openshift/library-go/pkg/crypto"
	libpki "github.com/openshift/library-go/pkg/pki"
)

const (
	// DefaultRSAKeySize is the default RSA key size used when PKI config is not specified.
	DefaultRSAKeySize int32 = 2048
)

// GenerateRSAPrivateKey generates an RSA private key with the specified size.
func GenerateRSAPrivateKey(keySize int32) (*rsa.PrivateKey, error) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, int(keySize))
	if err != nil {
		return nil, fmt.Errorf("error generating RSA private key: %w", err)
	}
	return rsaKey, nil
}

// CertCfg contains all needed fields to configure a new certificate
type CertCfg struct {
	DNSNames     []string
	ExtKeyUsages []x509.ExtKeyUsage
	IPAddresses  []net.IP
	KeyUsages    x509.KeyUsage
	Subject      pkix.Name
	Validity     time.Duration
	IsCA         bool
	CertType     libpki.CertificateType
}

// rsaPublicKey reflects the ASN.1 structure of a PKCS#1 public key.
type rsaPublicKey struct {
	N *big.Int
	E int
}

// PrivateKey generates an RSA private key with default parameters (for leaf certs).
func PrivateKey() (*rsa.PrivateKey, error) {
	return GenerateRSAPrivateKey(DefaultRSAKeySize)
}

// SelfSignedCertificate creates a self signed certificate
func SelfSignedCertificate(cfg *CertCfg, key crypto.Signer) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).SetInt64(math.MaxInt64))
	if err != nil {
		return nil, err
	}
	cert := x509.Certificate{
		BasicConstraintsValid: true,
		IsCA:                  cfg.IsCA,
		KeyUsage:              cfg.KeyUsages,
		NotAfter:              time.Now().Add(cfg.Validity),
		NotBefore:             time.Now(),
		SerialNumber:          serial,
		Subject:               cfg.Subject,
	}
	// verifies that the CN and/or OU for the cert is set
	if len(cfg.Subject.CommonName) == 0 || len(cfg.Subject.OrganizationalUnit) == 0 {
		return nil, errors.Errorf("certification's subject is not set, or invalid")
	}
	pub := key.Public()
	cert.SubjectKeyId, err = generateSubjectKeyID(pub)
	if err != nil {
		return nil, errors.Wrap(err, "failed to set subject key identifier")
	}
	certBytes, err := x509.CreateCertificate(rand.Reader, &cert, &cert, key.Public(), key)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create certificate")
	}
	return x509.ParseCertificate(certBytes)
}

// SignedCertificate creates a new X.509 certificate based on a template.
func SignedCertificate(
	cfg *CertCfg,
	csr *x509.CertificateRequest,
	key crypto.Signer,
	caCert *x509.Certificate,
	caKey crypto.PrivateKey,
) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).SetInt64(math.MaxInt64))
	if err != nil {
		return nil, err
	}

	certTmpl := x509.Certificate{
		DNSNames:              csr.DNSNames,
		ExtKeyUsage:           cfg.ExtKeyUsages,
		IPAddresses:           csr.IPAddresses,
		KeyUsage:              cfg.KeyUsages,
		NotAfter:              time.Now().Add(cfg.Validity),
		NotBefore:             caCert.NotBefore,
		SerialNumber:          serial,
		Subject:               csr.Subject,
		IsCA:                  cfg.IsCA,
		Version:               3,
		BasicConstraintsValid: true,
	}
	pub := key.Public()
	certTmpl.SubjectKeyId, err = generateSubjectKeyID(pub)
	if err != nil {
		return nil, errors.Wrap(err, "failed to set subject key identifier")
	}
	certBytes, err := x509.CreateCertificate(rand.Reader, &certTmpl, caCert, key.Public(), caKey)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create x509 certificate")
	}
	return x509.ParseCertificate(certBytes)
}

// generateSubjectKeyID generates a SHA-1 hash of the subject public key.
func generateSubjectKeyID(pub crypto.PublicKey) ([]byte, error) {
	var publicKeyBytes []byte
	var err error

	switch pub := pub.(type) {
	case *rsa.PublicKey:
		publicKeyBytes, err = asn1.Marshal(rsaPublicKey{N: pub.N, E: pub.E})
		if err != nil {
			return nil, errors.Wrap(err, "failed to Marshal ans1 public key")
		}
	case *ecdsa.PublicKey:
		publicKeyBytes = elliptic.Marshal(pub.Curve, pub.X, pub.Y)
	default:
		return nil, errors.New("only RSA and ECDSA public keys supported")
	}

	hash := sha1.Sum(publicKeyBytes)
	return hash[:], nil
}

// GenerateSignedCertificate generate a key and cert defined by CertCfg and signed by CA.
func GenerateSignedCertificate(caKey crypto.PrivateKey, caCert *x509.Certificate,
	cfg *CertCfg) (*rsa.PrivateKey, *x509.Certificate, error) {
	// create a private key
	key, err := PrivateKey()
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to generate private key")
	}

	cert, err := signCertificate(caKey, caCert, cfg, key)
	if err != nil {
		return nil, nil, err
	}
	return key, cert, nil
}

// signCertificate builds a CSR for the given key and returns a certificate defined
// by CertCfg and signed by the CA. The key may be RSA or ECDSA.
func signCertificate(caKey crypto.PrivateKey, caCert *x509.Certificate, cfg *CertCfg, key crypto.Signer) (*x509.Certificate, error) {
	// create a CSR
	csrTmpl := x509.CertificateRequest{Subject: cfg.Subject, DNSNames: cfg.DNSNames, IPAddresses: cfg.IPAddresses}
	csrBytes, err := x509.CreateCertificateRequest(rand.Reader, &csrTmpl, key)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create certificate request")
	}

	csr, err := x509.ParseCertificateRequest(csrBytes)
	if err != nil {
		logrus.Debugf("Failed to parse x509 certificate request: %s", err)
		return nil, errors.Wrap(err, "error parsing x509 certificate request")
	}

	// create a cert
	cert, err := SignedCertificate(cfg, csr, key, caCert, caKey)
	if err != nil {
		logrus.Debugf("Failed to create a signed certificate: %s", err)
		return nil, errors.Wrap(err, "failed to create a signed certificate")
	}
	return cert, nil
}

// GenerateSelfSignedCertificate generates a key/cert pair defined by CertCfg
// using the specified key spec. cfg.KeyUsages is ignored — KeyUsage is
// set based on the algorithm (ECDSA gets DigitalSignature only; RSA gets
// DigitalSignature|KeyEncipherment) plus CertSign for CAs.
func GenerateSelfSignedCertificate(cfg *CertCfg, spec libcrypto.KeySpec) (crypto.PrivateKey, *x509.Certificate, error) {
	keyGen, err := spec.KeyPairGenerator()
	if err != nil {
		return nil, nil, errors.Wrap(err, "invalid key spec")
	}
	_, key, err := keyGen.GenerateKeyPair()
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to generate private key")
	}

	crt, err := selfSignedCertificateForKey(cfg, key)
	if err != nil {
		return nil, nil, err
	}
	return key, crt, nil
}

// selfSignedCertificateForKey creates a self-signed certificate for an existing
// key, setting KeyUsage based on the key algorithm.
func selfSignedCertificateForKey(cfg *CertCfg, key crypto.PrivateKey) (*x509.Certificate, error) {
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("unsupported private key type: %T", key)
	}

	// Set KeyUsage based on algorithm — ECDSA keys cannot perform key encipherment
	adjustedCfg := *cfg
	adjustedCfg.KeyUsages = libcrypto.KeyUsageForPublicKey(signer.Public())
	if cfg.IsCA {
		adjustedCfg.KeyUsages |= x509.KeyUsageCertSign
	}

	crt, err := SelfSignedCertificate(&adjustedCfg, signer)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create self-signed certificate")
	}
	return crt, nil
}

// hasShortCertRotationEnabled returns true if ShortCertRotation featuregate is enabled.
func hasShortCertRotationEnabled(installConfig *installconfig.InstallConfig) bool {
	fgs := installConfig.Config.EnabledFeatureGates()
	return fgs.Enabled(features.FeatureShortCertRotation)
}

// ValidityOneDay sets the validity of a cert to 24 hours - or 1 hour when ShortRotationEnabled featuregate is enabled.
func ValidityOneDay(installConfig *installconfig.InstallConfig) time.Duration {
	if hasShortCertRotationEnabled(installConfig) {
		return time.Hour * 2
	}
	return time.Hour * 24
}

// ValidityOneYear sets the validity of a cert to 1 year - or two hours when ShortRotationEnabled featuregate is enabled.
func ValidityOneYear(installConfig *installconfig.InstallConfig) time.Duration {
	if hasShortCertRotationEnabled(installConfig) {
		return time.Hour * 4
	}
	return time.Hour * 24 * 365
}

// ValidityTenYears sets the validity of a cert to 10 years.
func ValidityTenYears() time.Duration {
	return time.Hour * 24 * 365 * 10
}
