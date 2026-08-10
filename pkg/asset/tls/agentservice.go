package tls

import (
	"context"
	"crypto/x509"
	"crypto/x509/pkix"

	"github.com/openshift/installer/pkg/asset"
)

// AgentServiceCASignerCertKey is a key/cert pair that signs server certs for
// the assisted-service running on the rendezvous host during agent-based
// installs. This CA is deliberately NOT added to the system trust store or the
// CaBundleMount — it must not be trusted by the cluster in general.
type AgentServiceCASignerCertKey struct {
	SelfSignedCertKey
}

var _ asset.WritableAsset = (*AgentServiceCASignerCertKey)(nil)

// Dependencies returns nothing.
func (c *AgentServiceCASignerCertKey) Dependencies() []asset.Asset {
	return []asset.Asset{}
}

// Generate generates the CA key and cert pair.
func (c *AgentServiceCASignerCertKey) Generate(ctx context.Context, parents asset.Parents) error {
	cfg := &CertCfg{
		Subject:   pkix.Name{CommonName: "agent-service-ca", OrganizationalUnit: []string{"openshift"}},
		KeyUsages: x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		Validity:  ValidityTenYears(),
		IsCA:      true,
	}

	return c.SelfSignedCertKey.Generate(ctx, cfg, "agent-service-ca")
}

// Load reads the asset files from disk.
func (c *AgentServiceCASignerCertKey) Load(f asset.FileFetcher) (bool, error) {
	return c.loadCertKey(f, "agent-service-ca")
}

// Name returns the human-friendly name of the asset.
func (c *AgentServiceCASignerCertKey) Name() string {
	return "Certificate (agent-service-ca-signer)"
}
