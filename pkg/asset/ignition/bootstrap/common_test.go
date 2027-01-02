package bootstrap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/installer/pkg/types"
)

func TestNodeTuningCapabilityEnabled(t *testing.T) {
	cases := []struct {
		name     string
		config   *types.InstallConfig
		expected bool
	}{{
		name:     "no capabilities specified defaults to vCurrent which includes NodeTuning",
		config:   &types.InstallConfig{},
		expected: true,
	}, {
		name: "baseline None without NodeTuning in additional capabilities",
		config: &types.InstallConfig{
			Capabilities: &types.Capabilities{
				BaselineCapabilitySet: configv1.ClusterVersionCapabilitySetNone,
			},
		},
		expected: false,
	}, {
		name: "baseline None with NodeTuning explicitly enabled",
		config: &types.InstallConfig{
			Capabilities: &types.Capabilities{
				BaselineCapabilitySet:         configv1.ClusterVersionCapabilitySetNone,
				AdditionalEnabledCapabilities: []configv1.ClusterVersionCapability{configv1.ClusterVersionCapabilityNodeTuning},
			},
		},
		expected: true,
	}, {
		name: "baseline current includes NodeTuning",
		config: &types.InstallConfig{
			Capabilities: &types.Capabilities{
				BaselineCapabilitySet: configv1.ClusterVersionCapabilitySetCurrent,
			},
		},
		expected: true,
	}, {
		name: "baseline None with other capabilities enabled but not NodeTuning",
		config: &types.InstallConfig{
			Capabilities: &types.Capabilities{
				BaselineCapabilitySet: configv1.ClusterVersionCapabilitySetNone,
				AdditionalEnabledCapabilities: []configv1.ClusterVersionCapability{
					configv1.ClusterVersionCapabilityIngress,
					configv1.ClusterVersionCapabilityConsole,
				},
			},
		},
		expected: false,
	}}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, nodeTuningCapabilityEnabled(tc.config))
		})
	}
}

// TestNodeTuningTemplateRendering renders the real bootkube.sh.template
// through the same readFile path bootstrap uses in production, to make sure
// the NodeTuning capability gate in the template itself (not just the
// helper that computes it) behaves correctly for both the primary
// node-tuning-bootstrap stage and the bootstrap-in-place command-line
// boot stage for the Node Tuning Operator.
func TestNodeTuningTemplateRendering(t *testing.T) {
	templatePath := filepath.Join("..", "..", "..", "..", "data", "data", "bootstrap", "files", "usr", "local", "bin", "bootkube.sh.template")
	raw, err := os.ReadFile(templatePath)
	require.NoError(t, err)

	nodeTuningMarkers := []string{
		"NODE_TUNING_OPERATOR_IMAGE=$(image_for cluster-node-tuning-operator)",
		"Rendering Node Tuning core manifests...",
		"cmdbootline-nto-bootstrap.done",
	}

	cases := []struct {
		name              string
		nodeTuningEnabled bool
		bootstrapInPlace  *types.BootstrapInPlace
	}{
		{name: "enabled, not bootstrap-in-place", nodeTuningEnabled: true, bootstrapInPlace: nil},
		{name: "disabled, not bootstrap-in-place", nodeTuningEnabled: false, bootstrapInPlace: nil},
		{name: "enabled, bootstrap-in-place", nodeTuningEnabled: true, bootstrapInPlace: &types.BootstrapInPlace{}},
		{name: "disabled, bootstrap-in-place", nodeTuningEnabled: false, bootstrapInPlace: &types.BootstrapInPlace{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := &bootstrapTemplateData{
				NodeTuningEnabled: tc.nodeTuningEnabled,
				BootstrapInPlace:  tc.bootstrapInPlace,
			}

			_, rendered, err := readFile("bootkube.sh.template", strings.NewReader(string(raw)), data)
			require.NoError(t, err)
			out := string(rendered)

			for _, marker := range nodeTuningMarkers {
				if tc.nodeTuningEnabled {
					assert.Contains(t, out, marker, "expected NodeTuning marker to be present when the capability is enabled")
				} else {
					assert.NotContains(t, out, marker, "expected NodeTuning marker to be absent when the capability is disabled")
				}
			}
		})
	}
}
