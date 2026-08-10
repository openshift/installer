package tls

import (
	"context"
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

// Dependencies returns SignerKeyParams so the key type respects configurable
// PKI settings without pulling in the full InstallConfig validation chain.
func (c *AgentServiceCASignerCertKey) Dependencies() []asset.Asset {
	return []asset.Asset{&SignerKeyParams{}}
}

// Generate generates the CA key and cert pair.
func (c *AgentServiceCASignerCertKey) Generate(ctx context.Context, parents asset.Parents) error {
	signerKeyParams := &SignerKeyParams{}
	parents.Get(signerKeyParams)
	cfg := &CertCfg{
		Subject:  pkix.Name{CommonName: "agent-service-ca", OrganizationalUnit: []string{"openshift"}},
		Validity: ValidityTenYears(),
		IsCA:     true,
	}

	if !signerKeyParams.ConfigurablePKIEnabled {
		return c.SelfSignedCertKey.Generate(ctx, cfg, "agent-service-ca", nil)
	}

	keyGen, err := signerKeyParams.ResolveSignerKeyGen("agent.agent-service-ca-signer")
	if err != nil {
		return err
	}
	return c.SelfSignedCertKey.Generate(ctx, cfg, "agent-service-ca", keyGen)
}

// Load reads the asset files from disk.
func (c *AgentServiceCASignerCertKey) Load(f asset.FileFetcher) (bool, error) {
	return c.loadCertKey(f, "agent-service-ca")
}

// Name returns the human-friendly name of the asset.
func (c *AgentServiceCASignerCertKey) Name() string {
	return "Certificate (agent-service-ca-signer)"
}
