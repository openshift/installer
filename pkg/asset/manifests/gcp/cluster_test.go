package gcp

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	capg "sigs.k8s.io/cluster-api-provider-gcp/api/v1beta1"

	"github.com/openshift/installer/pkg/asset/installconfig"
	"github.com/openshift/installer/pkg/ipnet"
	"github.com/openshift/installer/pkg/types"
	gcptypes "github.com/openshift/installer/pkg/types/gcp"
)

func validInstallConfig(publish types.PublishingStrategy) *types.InstallConfig {
	return &types.InstallConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "test-cluster"},
		BaseDomain: "example.com",
		Publish:    publish,
		Networking: &types.Networking{
			MachineNetwork: []types.MachineNetworkEntry{
				{CIDR: *ipnet.MustParseCIDR("10.0.0.0/16")},
			},
		},
		ControlPlane: &types.MachinePool{Name: "master"},
		Compute:      []types.MachinePool{{Name: "worker"}},
		Platform: types.Platform{
			GCP: &gcptypes.Platform{
				ProjectID: "test-project",
				Region:    "us-central1",
			},
		},
	}
}

func gcpClusterFrom(t *testing.T, config *types.InstallConfig) *capg.GCPCluster {
	t.Helper()

	output, err := GenerateClusterAssets(installconfig.MakeAsset(config), &installconfig.ClusterID{InfraID: "test-cluster-abcde"})
	if err != nil {
		t.Fatal(err)
	}
	if len(output.Manifests) == 0 {
		t.Fatal("expected CAPI manifests")
	}

	gcpCluster, ok := output.Manifests[0].Object.(*capg.GCPCluster)
	if !ok {
		t.Fatalf("first manifest is %T, want *capg.GCPCluster", output.Manifests[0].Object)
	}

	return gcpCluster
}

// TestGenerateClusterAssetsHealthCheck asserts that the installer configures the
// load balancer health check, rather than relying on the laxer CAPG defaults.
func TestGenerateClusterAssetsHealthCheck(t *testing.T) {
	for _, publish := range []types.PublishingStrategy{types.ExternalPublishingStrategy, types.InternalPublishingStrategy} {
		t.Run(string(publish), func(t *testing.T) {
			healthCheck := gcpClusterFrom(t, validInstallConfig(publish)).Spec.LoadBalancer.HealthCheck
			if healthCheck == nil {
				t.Fatal("loadBalancer.healthCheck is not set")
			}

			if got := healthCheck.CheckIntervalSec; got != 2 {
				t.Errorf("checkIntervalSec = %d, want 2", got)
			}
			if got := healthCheck.TimeoutSec; got != 2 {
				t.Errorf("timeoutSec = %d, want 2", got)
			}
			if got := healthCheck.HealthyThreshold; got != 3 {
				t.Errorf("healthyThreshold = %d, want 3", got)
			}
			if got := healthCheck.UnhealthyThreshold; got != 3 {
				t.Errorf("unhealthyThreshold = %d, want 3", got)
			}

			// Protocol and request path are left to the CAPG defaults: an HTTPS
			// probe of /readyz on the load balancer backend port.
			if healthCheck.Protocol != nil {
				t.Errorf("protocol = %q, want unset", *healthCheck.Protocol)
			}
			if healthCheck.RequestPath != nil {
				t.Errorf("requestPath = %q, want unset", *healthCheck.RequestPath)
			}

			// The timeout must not exceed the interval, which the CRD enforces with
			// a CEL rule that would otherwise reject the manifest.
			if healthCheck.TimeoutSec > healthCheck.CheckIntervalSec {
				t.Errorf("timeoutSec %d exceeds checkIntervalSec %d", healthCheck.TimeoutSec, healthCheck.CheckIntervalSec)
			}
		})
	}
}
