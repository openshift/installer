package tls

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/mldsa"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"

	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

// PrivateKeyToPem converts a private key to PKCS#8 PEM format.
func PrivateKeyToPem(key crypto.PrivateKey) ([]byte, error) {
	bytes, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal private key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: bytes,
	}), nil
}

// CertToPem converts an x509.Certificate object to a pem string
func CertToPem(cert *x509.Certificate) []byte {
	certInPem := pem.EncodeToMemory(
		&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: cert.Raw,
		},
	)
	return certInPem
}

// CSRToPem converts an x509.CertificateRequest to a pem string
func CSRToPem(cert *x509.CertificateRequest) []byte {
	certInPem := pem.EncodeToMemory(
		&pem.Block{
			Type:  "CERTIFICATE REQUEST",
			Bytes: cert.Raw,
		},
	)
	return certInPem
}

// PublicKeyToPem converts a public key to a PKIX PEM string.
func PublicKeyToPem(key crypto.PublicKey) ([]byte, error) {
	keyInBytes, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		logrus.Debugf("Failed to marshal PKIX public key: %s", err)
		return nil, errors.Wrap(err, "failed to MarshalPKIXPublicKey")
	}
	// RSA keys keep the "RSA PUBLIC KEY" label they have always been written
	// with, even though the bytes are PKIX, so existing output is unchanged.
	blockType := "PUBLIC KEY"
	if _, ok := key.(*rsa.PublicKey); ok {
		blockType = "RSA PUBLIC KEY"
	}
	keyinPem := pem.EncodeToMemory(
		&pem.Block{
			Type:  blockType,
			Bytes: keyInBytes,
		},
	)
	return keyinPem, nil
}

// PemToPrivateKey converts a PEM data block to a private key (RSA, ECDSA or ML-DSA).
// It iterates through all PEM blocks to tolerate non-key blocks such as
// EC PARAMETERS that OpenSSL may prepend to EC private keys.
func PemToPrivateKey(data []byte) (crypto.PrivateKey, error) {
	rest := data
	var parseErr error
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}

		switch block.Type {
		case "RSA PRIVATE KEY":
			key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err != nil {
				parseErr = err
				continue
			}
			return key, nil
		case "EC PRIVATE KEY":
			key, err := x509.ParseECPrivateKey(block.Bytes)
			if err != nil {
				parseErr = err
				continue
			}
			return key, nil
		case "PRIVATE KEY":
			key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				parseErr = err
				continue
			}
			switch key.(type) {
			case *rsa.PrivateKey, *ecdsa.PrivateKey, *mldsa.PrivateKey:
				return key, nil
			default:
				return nil, fmt.Errorf("unsupported PKCS#8 key type: %T", key)
			}
		default:
			continue
		}
	}
	if parseErr != nil {
		return nil, parseErr
	}
	return nil, errors.Errorf("could not find a PEM block with a supported private key type")
}

// PemToPublicKey converts a data block to rsa.PublicKey.
func PemToPublicKey(data []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.Errorf("could not find a PEM block in the public key")
	}
	obji, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	publicKey, ok := obji.(*rsa.PublicKey)
	if !ok {
		return nil, errors.Errorf("invalid public key format, expected RSA")
	}
	return publicKey, nil
}

// PemToCertificate converts a data block to x509.Certificate.
func PemToCertificate(data []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.Errorf("could not find a PEM block in the certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}
