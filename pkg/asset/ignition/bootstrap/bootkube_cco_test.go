package bootstrap

import (
	"bytes"
	"os"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/installer/pkg/types"
)

func TestCloudCredentialCapabilityEnabled(t *testing.T) {
	cases := []struct {
		name string
		ic   *types.InstallConfig
		want bool
	}{{
		name: "default capabilities include CloudCredential",
		ic:   &types.InstallConfig{},
		want: true,
	}, {
		name: "vCurrent includes CloudCredential",
		ic: &types.InstallConfig{Capabilities: &types.Capabilities{
			BaselineCapabilitySet: configv1.ClusterVersionCapabilitySetCurrent,
		}},
		want: true,
	}, {
		name: "None omits CloudCredential",
		ic: &types.InstallConfig{Capabilities: &types.Capabilities{
			BaselineCapabilitySet: configv1.ClusterVersionCapabilitySetNone,
			AdditionalEnabledCapabilities: []configv1.ClusterVersionCapability{
				configv1.ClusterVersionCapabilityConsole,
				configv1.ClusterVersionCapabilityIngress,
			},
		}},
		want: false,
	}, {
		name: "None plus explicit CloudCredential",
		ic: &types.InstallConfig{Capabilities: &types.Capabilities{
			BaselineCapabilitySet: configv1.ClusterVersionCapabilitySetNone,
			AdditionalEnabledCapabilities: []configv1.ClusterVersionCapability{
				configv1.ClusterVersionCapabilityCloudCredential,
			},
		}},
		want: true,
	}, {
		name: "v4.14 predates CloudCredential",
		ic: &types.InstallConfig{Capabilities: &types.Capabilities{
			BaselineCapabilitySet: configv1.ClusterVersionCapabilitySet4_14,
		}},
		want: false,
	}, {
		name: "v4.15 includes CloudCredential",
		ic: &types.InstallConfig{Capabilities: &types.Capabilities{
			BaselineCapabilitySet: configv1.ClusterVersionCapabilitySet4_15,
		}},
		want: true,
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, cloudCredentialCapabilityEnabled(tc.ic))
		})
	}
}

func TestBootkubeSkipsCCORenderWhenCloudCredentialDisabled(t *testing.T) {
	raw, err := os.ReadFile("../../../../data/data/bootstrap/files/usr/local/bin/bootkube.sh.template")
	if !assert.NoError(t, err) {
		return
	}
	tmpl, err := template.New("bootkube.sh").Parse(string(raw))
	if !assert.NoError(t, err) {
		return
	}

	cases := []struct {
		name    string
		enabled bool
	}{{
		name:    "enabled",
		enabled: true,
	}, {
		name:    "disabled",
		enabled: false,
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			err := tmpl.Execute(&buf, &bootstrapTemplateData{
				CloudCredentialEnabled: tc.enabled,
				APIServerURL:           "api.example.com",
				APIIntServerURL:        "api-int.example.com",
			})
			if !assert.NoError(t, err) {
				return
			}
			script := buf.String()
			assert.NotContains(t, script, "{{")
			assert.Contains(t, script, "wait_for_etcd_cluster")
			if tc.enabled {
				assert.Contains(t, script, "Rendering CCO manifests...")
				assert.Contains(t, script, "image_for cloud-credential-operator")
				assert.Contains(t, script, "--name cco-render")
				return
			}
			assert.NotContains(t, script, "Rendering CCO manifests...")
			assert.NotContains(t, script, "cloud-credential-operator")
			assert.NotContains(t, script, "cco-render")
			assert.NotContains(t, script, "cco-bootstrap")
		})
	}
}
