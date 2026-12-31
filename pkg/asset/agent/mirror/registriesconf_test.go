package mirror

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/agent"
	"github.com/openshift/installer/pkg/asset/agent/joiner"
	"github.com/openshift/installer/pkg/asset/agent/workflow"
	"github.com/openshift/installer/pkg/asset/installconfig"
	"github.com/openshift/installer/pkg/asset/mock"
	"github.com/openshift/installer/pkg/asset/releaseimage"
	"github.com/openshift/installer/pkg/types"
)

func TestRegistriesConf_Generate(t *testing.T) {

	cases := []struct {
		name           string
		dependencies   []asset.Asset
		expectedConfig string
		expectedError  string
	}{
		{
			name: "missing-config",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: defaultRegistriesConf,
		},
		{
			name: "default",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{
					Supplied: true,
					AssetBase: installconfig.AssetBase{
						Config: &types.InstallConfig{
							ObjectMeta: v1.ObjectMeta{
								Namespace: "cluster-0",
							},
						},
					},
				},
				&releaseimage.Image{
					PullSpec: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
				},
			},
			expectedConfig: defaultRegistriesConf,
		},
		{
			name: "invalid-config-image-content-source-does-not-match-releaseImage",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{
					Supplied: true,
					AssetBase: installconfig.AssetBase{
						Config: &types.InstallConfig{
							ObjectMeta: v1.ObjectMeta{
								Namespace: "cluster-0",
							},
							DeprecatedImageContentSources: []types.ImageContentSource{
								{
									Source: "registry.ci.openshift.org/origin/release",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
								{
									Source: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
							},
						},
					},
				},
				&releaseimage.Image{
					PullSpec: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
				},
			},
			expectedConfig: "additional-layer-store-auth-helper = \"\"\ncredential-helpers = []\nshort-name-mode = \"\"\nunqualified-search-registries = []\n\n[[registry]]\n  location = \"registry.ci.openshift.org/origin/release\"\n  mirror-by-digest-only = true\n  prefix = \"\"\n\n  [[registry.mirror]]\n    location = \"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image\"\n\n[[registry]]\n  location = \"quay.io/openshift-release-dev/ocp-v4.0-art-dev\"\n  mirror-by-digest-only = true\n  prefix = \"\"\n\n  [[registry.mirror]]\n    location = \"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image\"\n",
		},
		{
			name: "valid-image-content-sources",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{
					Supplied: true,
					AssetBase: installconfig.AssetBase{
						Config: &types.InstallConfig{
							ObjectMeta: v1.ObjectMeta{
								Namespace: "cluster-0",
							},
							DeprecatedImageContentSources: []types.ImageContentSource{
								{
									Source: "registry.ci.openshift.org/ocp/release",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
								{
									Source: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
							},
						},
					},
				},
				&releaseimage.Image{
					PullSpec: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
				},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

[[registry]]
  location = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"
`,
		},
		{
			// OPENSHIFT_INSTALL_RELEASE_IMAGE_OVERRIDE points at the local mirror.
			// The generated registries.conf is unchanged; the mirror match only
			// suppresses the misleading source-mismatch warning.
			name: "release-image-from-configured-mirror",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{
					Supplied: true,
					AssetBase: installconfig.AssetBase{
						Config: &types.InstallConfig{
							ObjectMeta: v1.ObjectMeta{
								Namespace: "cluster-0",
							},
							ImageDigestSources: []types.ImageDigestSource{
								{
									Source: "registry.ci.openshift.org/ocp/release",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
								{
									Source: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
							},
						},
					},
				},
				&releaseimage.Image{
					PullSpec: "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image:4.11.0-0.ci-2022-05-16-202609",
				},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

[[registry]]
  location = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"
`,
		},
		{
			name: "image-digest-sources",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{
					Supplied: true,
					AssetBase: installconfig.AssetBase{
						Config: &types.InstallConfig{
							ObjectMeta: v1.ObjectMeta{
								Namespace: "cluster-0",
							},
							ImageDigestSources: []types.ImageDigestSource{
								{
									Source: "registry.ci.openshift.org/ocp/release",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
								{
									Source: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
							},
						},
					},
				},
				&releaseimage.Image{
					PullSpec: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
				},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

[[registry]]
  location = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"
`,
		},
		{
			name: "image-digest-sources-multiple-mirrors",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{
					Supplied: true,
					AssetBase: installconfig.AssetBase{
						Config: &types.InstallConfig{
							ObjectMeta: v1.ObjectMeta{
								Namespace: "cluster-0",
							},
							ImageDigestSources: []types.ImageDigestSource{
								{
									Source: "registry.ci.openshift.org/ocp/release",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
										"virthost.ostest.test.metalkube.org:5000/localimages/ocp-release",
									},
								},
								{
									Source: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
										"virthost.ostest.test.metalkube.org:5000/localimages/ocp-release",
									},
								},
							},
						},
					},
				},
				&releaseimage.Image{
					PullSpec: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
				},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/ocp-release"

[[registry]]
  location = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/ocp-release"
`,
		},
		{
			name: "add-nodes command - missing-config",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: defaultRegistriesConf,
		},
		{
			name: "add-nodes command - valid image sources",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
								"virthost.ostest.test.metalkube.org:5000/localimages/ocp-release",
							},
						},
						{
							Source: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
								"virthost.ostest.test.metalkube.org:5000/localimages/ocp-release",
							},
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/ocp-release"

[[registry]]
  location = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/ocp-release"
`,
		},
		{
			name: "install command - both ICSP and IDMS present should error",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{
					Supplied: true,
					AssetBase: installconfig.AssetBase{
						Config: &types.InstallConfig{
							ObjectMeta: v1.ObjectMeta{
								Namespace: "cluster-0",
							},
							ImageDigestSources: []types.ImageDigestSource{
								{
									Source: "registry.ci.openshift.org/ocp/release",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
							},
							DeprecatedImageContentSources: []types.ImageContentSource{
								{
									Source: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
									},
								},
							},
						},
					},
				},
				&releaseimage.Image{
					PullSpec: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
				},
			},
			expectedError: "invalid install-config.yaml, cannot set imageContentSources and imageDigestSources at the same time",
		},
		{
			name: "add-nodes command - both ICSP and IDMS present with disjoint sources",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
							},
						},
					},
					DeprecatedImageContentSources: []types.ImageContentSource{
						{
							Source: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
							},
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

[[registry]]
  location = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"
`,
		},
		{
			name: "add-nodes command - overlapping ICSP and IDMS sources are merged",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
							},
						},
					},
					DeprecatedImageContentSources: []types.ImageContentSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/old-icsp-mirror",
							},
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/old-icsp-mirror"
`,
		},
		{
			name: "add-nodes command - overlapping sources with NeverContactSource policy",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
							},
							SourcePolicy: configv1.NeverContactSource,
						},
					},
					DeprecatedImageContentSources: []types.ImageContentSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/old-icsp-mirror",
							},
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  blocked = true
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/old-icsp-mirror"
`,
		},
		{
			name: "add-nodes command - Never and unset IDMS plus ICSP merge to one blocked registry",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m1",
							},
							SourcePolicy: configv1.NeverContactSource,
						},
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m2",
							},
						},
					},
					DeprecatedImageContentSources: []types.ImageContentSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m3",
							},
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  blocked = true
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m1"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m2"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m3"
`,
		},
		{
			name: "add-nodes command - IDMS-only Never and unset merge to one blocked registry",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m1",
							},
							SourcePolicy: configv1.NeverContactSource,
						},
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m2",
							},
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  blocked = true
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m1"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m2"
`,
		},
		{
			name: "add-nodes command - IDMS-only Never and Allow merge to one blocked registry",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m1",
							},
							SourcePolicy: configv1.NeverContactSource,
						},
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m2",
							},
							SourcePolicy: configv1.AllowContactingSource,
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  blocked = true
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m1"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m2"
`,
		},
		{
			name: "add-nodes command - IDMS-only unset and Allow merge to one unblocked registry",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m1",
							},
						},
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m2",
							},
							SourcePolicy: configv1.AllowContactingSource,
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m1"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m2"
`,
		},
		{
			name: "add-nodes command - reversed Never/unset order still blocks",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m2",
							},
						},
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m1",
							},
							SourcePolicy: configv1.NeverContactSource,
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  blocked = true
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m2"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m1"
`,
		},
		{
			name: "add-nodes command - duplicate mirrors across contributors are deduplicated",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m1",
								"virthost.ostest.test.metalkube.org:5000/localimages/shared",
							},
							SourcePolicy: configv1.NeverContactSource,
						},
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/shared",
								"virthost.ostest.test.metalkube.org:5000/localimages/m2",
							},
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  blocked = true
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m1"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/shared"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m2"
`,
		},
		{
			name: "add-nodes command - Never with empty mirrors still blocks when another row has mirrors",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeAddNodes},
				&joiner.ClusterInfo{
					ReleaseImage: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
					ImageDigestSources: []types.ImageDigestSource{
						{
							Source:       "registry.ci.openshift.org/ocp/release",
							SourcePolicy: configv1.NeverContactSource,
						},
						{
							Source: "registry.ci.openshift.org/ocp/release",
							Mirrors: []string{
								"virthost.ostest.test.metalkube.org:5000/localimages/m1",
							},
						},
					},
				},
				&agent.OptionalInstallConfig{},
				&releaseimage.Image{},
			},
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  blocked = true
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m1"
`,
		},
		{
			name: "install command - conflicting IDMS policies for the same source merge to one blocked registry",
			dependencies: []asset.Asset{
				&workflow.AgentWorkflow{Workflow: workflow.AgentWorkflowTypeInstall},
				&joiner.ClusterInfo{},
				&agent.OptionalInstallConfig{
					Supplied: true,
					AssetBase: installconfig.AssetBase{
						Config: &types.InstallConfig{
							ObjectMeta: v1.ObjectMeta{
								Namespace: "cluster-0",
							},
							ImageDigestSources: []types.ImageDigestSource{
								{
									Source: "registry.ci.openshift.org/ocp/release",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/m1",
									},
									SourcePolicy: configv1.NeverContactSource,
								},
								{
									Source: "registry.ci.openshift.org/ocp/release",
									Mirrors: []string{
										"virthost.ostest.test.metalkube.org:5000/localimages/m2",
									},
								},
							},
						},
					},
				},
				&releaseimage.Image{
					PullSpec: "registry.ci.openshift.org/ocp/release:4.11.0-0.ci-2022-05-16-202609",
				},
			},
			// A user-authored install-config with NeverContactSource and an unset
			// policy for the same source must produce one blocked registry entry;
			// two entries with conflicting blocked settings are rejected by
			// containers/image.
			expectedConfig: `additional-layer-store-auth-helper = ""
credential-helpers = []
short-name-mode = ""
unqualified-search-registries = []

[[registry]]
  blocked = true
  location = "registry.ci.openshift.org/ocp/release"
  mirror-by-digest-only = true
  prefix = ""

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m1"

  [[registry.mirror]]
    location = "virthost.ostest.test.metalkube.org:5000/localimages/m2"
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {

			parents := asset.Parents{}
			parents.Add(tc.dependencies...)

			registriesAsset := &RegistriesConf{}
			err := registriesAsset.Generate(context.Background(), parents)

			if tc.expectedError != "" {
				assert.EqualError(t, err, tc.expectedError)
				assert.Nil(t, registriesAsset.File)
				return
			}
			assert.NoError(t, err)

			files := registriesAsset.Files()
			assert.Len(t, files, 1)
			assert.Equal(t, tc.expectedConfig, string(files[0].Data))
		})
	}
}

func TestReleaseImageIsSameInRegistriesConf(t *testing.T) {
	registries := &RegistriesConf{
		MirrorConfig: types.MirrorConfig{
			{
				Location: "registry.ci.openshift.org/ocp/release",
				Mirrors: []string{
					"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
					"virthost.ostest.test.metalkube.org:5000/localimages/ocp-release",
				},
			},
			{
				Location: "quay.io/openshift-release-dev/ocp-v4.0-art-dev",
				Mirrors: []string{
					"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
				},
			},
		},
	}

	cases := []struct {
		name         string
		releaseImage string
		expected     bool
	}{
		{
			name:         "matches-source-by-tag",
			releaseImage: "registry.ci.openshift.org/ocp/release:4.16.0",
			expected:     true,
		},
		{
			name:         "matches-source-by-digest",
			releaseImage: "registry.ci.openshift.org/ocp/release@sha256:300bce8246cf880e792e106607925de0a404484637627edf5f517375517d54a4",
			expected:     true,
		},
		{
			name:         "matches-first-configured-mirror",
			releaseImage: "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image:4.16.0",
			expected:     true,
		},
		{
			name:         "matches-second-configured-mirror",
			releaseImage: "virthost.ostest.test.metalkube.org:5000/localimages/ocp-release@sha256:300bce8246cf880e792e106607925de0a404484637627edf5f517375517d54a4",
			expected:     true,
		},
		{
			name:         "matches-neither-source-nor-mirror",
			releaseImage: "registry.example.com/unrelated/release:4.16.0",
			expected:     false,
		},
		{
			name:         "empty-release-image",
			releaseImage: "",
			expected:     false,
		},
		{
			name:         "malformed-release-image",
			releaseImage: "not-a-pullspec",
			expected:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, registries.releaseImageIsSameInRegistriesConf(tc.releaseImage))
		})
	}
}

func TestGetMirrorFromReleaseIgnoresEmptyMirrorLists(t *testing.T) {
	registries := &RegistriesConf{
		MirrorConfig: types.MirrorConfig{
			{
				Location: "registry.ci.openshift.org/ocp/release",
			},
			{
				Location: "registry.ci.openshift.org/ocp/release",
				Mirrors: []string{
					"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image",
				},
			},
		},
	}

	assert.Equal(
		t,
		"virthost.ostest.test.metalkube.org:5000/localimages/local-release-image:4.16.0",
		GetMirrorFromRelease("registry.ci.openshift.org/ocp/release:4.16.0", registries),
	)
	assert.Empty(t, GetMirrorFromRelease("", registries))
	assert.Empty(t, GetMirrorFromRelease("not-a-pullspec", registries))
}

func TestMergeICSPIntoIDMSPreservesInput(t *testing.T) {
	idms := []types.ImageDigestSource{{
		Source:       "registry.example.com/src",
		Mirrors:      []string{"mirror.example.com/m1"},
		SourcePolicy: configv1.NeverContactSource,
	}}
	icsp := []types.ImageContentSource{{
		Source:  "registry.example.com/src",
		Mirrors: []string{"mirror.example.com/m2"},
	}}
	idmsCopy := append([]types.ImageDigestSource(nil), idms...)
	icspCopy := append([]types.ImageContentSource(nil), icsp...)

	out, cleared := mergeICSPIntoIDMS(idms, icsp)
	assert.Nil(t, cleared)
	assert.Len(t, out, 2)
	assert.Equal(t, idmsCopy, idms)
	assert.Equal(t, icspCopy, icsp)
	assert.Equal(t, configv1.NeverContactSource, out[0].SourcePolicy)
	assert.Equal(t, configv1.MirrorSourcePolicy(""), out[1].SourcePolicy)
}

func TestRegistries_LoadedFromDisk(t *testing.T) {

	cases := []struct {
		name          string
		data          string
		fetchError    error
		expectedFound bool
		expectedError string
	}{
		{
			name: "location-key-not-found-in-config-file",
			data: `
[[registry]]
wrongLocationkey = "registry.ci.openshift.org/origin/release" 
mirror-by-digest-only = false

[[registry.mirror]]
location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

[[registry]]
locations = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
mirror-by-digest-only = false

[[registry.mirror]]
location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"`,
			expectedFound: true,
		},
		{
			name: "valid-config-file",
			data: `
[[registry]]
location = "registry.ci.openshift.org/origin/release" 
mirror-by-digest-only = false

[[registry.mirror]]
location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

[[registry]]
location = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
mirror-by-digest-only = false

[[registry.mirror]]
location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"`,
			expectedFound: true,
			expectedError: "",
		},
		{
			name: "location-does-not-match-with-releaseImage",
			data: `
[[registry]]
location = "registry.ci.openshift.org/ocp/release" 
mirror-by-digest-only = false

[[registry.mirror]]
location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"

[[registry]]
location = "quay.io/openshift-release-dev/ocp-v4.0-art-dev"
mirror-by-digest-only = false

[[registry.mirror]]
location = "virthost.ostest.test.metalkube.org:5000/localimages/local-release-image"`,
			expectedFound: true,
			expectedError: "",
		},
		{
			name:       "file-not-found",
			fetchError: &os.PathError{Err: os.ErrNotExist},
		},
		{
			name:          "error-fetching-file",
			fetchError:    errors.New("fetch failed"),
			expectedError: "failed to load mirror/registries.conf file: fetch failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {

			mockCtrl := gomock.NewController(t)
			defer mockCtrl.Finish()

			fileFetcher := mock.NewMockFileFetcher(mockCtrl)
			fileFetcher.EXPECT().FetchByName(RegistriesConfFilename).
				Return(
					&asset.File{
						Filename: RegistriesConfFilename,
						Data:     []byte(tc.data)},
					tc.fetchError,
				)

			asset := &RegistriesConf{}
			found, err := asset.Load(fileFetcher)
			assert.Equal(t, tc.expectedFound, found, "unexpected found value returned from Load")
			if tc.expectedError != "" {
				assert.Equal(t, tc.expectedError, err.Error())
			} else {
				assert.NoError(t, err)
			}
		})
	}

}
