package manifests

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	configv1 "github.com/openshift/api/config/v1"
	mcfgv1 "github.com/openshift/api/machineconfiguration/v1"
	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/tls"
)

func TestPQCKubeletConfigGenerate(t *testing.T) {
	t.Run("PQC disabled", func(t *testing.T) {
		parents := asset.Parents{}
		parents.Add(&tls.SignerKeyParams{PQCEnabled: false})

		a := &PQCKubeletConfig{}
		require.NoError(t, a.Generate(context.Background(), parents))
		assert.Empty(t, a.Files())
	})

	t.Run("PQC enabled", func(t *testing.T) {
		parents := asset.Parents{}
		parents.Add(&tls.SignerKeyParams{PQCEnabled: true})

		a := &PQCKubeletConfig{}
		require.NoError(t, a.Generate(context.Background(), parents))

		expected := map[string]string{
			"manifests/99_pqc-kubelet-certs.yaml":        "worker",
			"manifests/99_pqc-kubelet-certs-master.yaml": "master",
		}
		require.Len(t, a.Files(), len(expected))
		for _, f := range a.Files() {
			pool, ok := expected[f.Filename]
			require.True(t, ok, "unexpected file %s", f.Filename)

			kc := &mcfgv1.KubeletConfig{}
			require.NoError(t, yaml.Unmarshal(f.Data, kc))
			assert.Equal(t, "KubeletConfig", kc.Kind)
			assert.Equal(t, "machineconfiguration.openshift.io/v1", kc.APIVersion)
			assert.Equal(t, map[string]string{"pools.operator.machineconfiguration.openshift.io/" + pool: ""},
				kc.Spec.MachineConfigPoolSelector.MatchLabels)
			require.NotNil(t, kc.Spec.TLSSecurityProfile)
			assert.Equal(t, configv1.TLSProfileModernType, kc.Spec.TLSSecurityProfile.Type)

			var kubeletConfig map[string]string
			require.NoError(t, json.Unmarshal(kc.Spec.KubeletConfig.Raw, &kubeletConfig))
			assert.Equal(t, map[string]string{
				"serverCertificateKeyAlgorithm": "ML-DSA-65",
				"clientCertificateKeyAlgorithm": "ML-DSA-65",
			}, kubeletConfig)
		}
	})
}
