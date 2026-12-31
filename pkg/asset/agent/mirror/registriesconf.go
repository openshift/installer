package mirror

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	dockerref "go.podman.io/image/v5/docker/reference"
	"go.podman.io/image/v5/pkg/sysregistriesv2"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/agent"
	"github.com/openshift/installer/pkg/asset/agent/joiner"
	"github.com/openshift/installer/pkg/asset/agent/workflow"
	"github.com/openshift/installer/pkg/asset/ignition/bootstrap"
	"github.com/openshift/installer/pkg/asset/releaseimage"
	"github.com/openshift/installer/pkg/types"
)

var (
	// RegistriesConfFilename defines the name of the file on disk
	RegistriesConfFilename = filepath.Join(mirrorConfigDir, "registries.conf")
)

// The default registries.conf file is the podman default as it appears in
// CoreOS, with no unqualified-search-registries.
const defaultRegistriesConf = `
# NOTE: RISK OF USING UNQUALIFIED IMAGE NAMES
# We recommend always using fully qualified image names including the registry
# server (full dns name), namespace, image name, and tag
# (e.g., registry.redhat.io/ubi8/ubi:latest). Pulling by digest (i.e.,
# quay.io/repository/name@digest) further eliminates the ambiguity of tags.
# When using short names, there is always an inherent risk that the image being
# pulled could be spoofed. For example, a user wants to pull an image named
# 'foobar' from a registry and expects it to come from myregistry.com. If
# myregistry.com is not first in the search list, an attacker could place a
# different 'foobar' image at a registry earlier in the search list. The user
# would accidentally pull and run the attacker's image and code rather than the
# intended content. We recommend only adding registries which are completely
# trusted (i.e., registries which don't allow unknown or anonymous users to
# create accounts with arbitrary names). This will prevent an image from being
# spoofed, squatted or otherwise made insecure.  If it is necessary to use one
# of these registries, it should be added at the end of the list.
#
# # An array of host[:port] registries to try when pulling an unqualified image, in order.

unqualified-search-registries = []

# [[registry]]
# # The "prefix" field is used to choose the relevant [[registry]] TOML table;
# # (only) the TOML table with the longest match for the input image name
# # (taking into account namespace/repo/tag/digest separators) is used.
# # 
# # The prefix can also be of the form: *.example.com for wildcard subdomain
# # matching.
# #
# # If the prefix field is missing, it defaults to be the same as the "location" field.
# prefix = "example.com/foo"
#
# # If true, unencrypted HTTP as well as TLS connections with untrusted
# # certificates are allowed.
# insecure = false
#
# # If true, pulling images with matching names is forbidden.
# blocked = false
#
# # The physical location of the "prefix"-rooted namespace.
# #
# # By default, this is equal to "prefix" (in which case "prefix" can be omitted
# # and the [[registry]] TOML table can only specify "location").
# #
# # Example: Given
# #   prefix = "example.com/foo"
# #   location = "internal-registry-for-example.net/bar"
# # requests for the image example.com/foo/myimage:latest will actually work with the
# # internal-registry-for-example.net/bar/myimage:latest image.
#
# # The location can be empty iff prefix is in a
# # wildcarded format: "*.example.com". In this case, the input reference will
# # be used as-is without any rewrite.
# location = internal-registry-for-example.com/bar"
#
# # (Possibly-partial) mirrors for the "prefix"-rooted namespace.
# #
# # The mirrors are attempted in the specified order; the first one that can be
# # contacted and contains the image will be used (and if none of the mirrors contains the image,
# # the primary location specified by the "registry.location" field, or using the unmodified
# # user-specified reference, is tried last).
# #
# # Each TOML table in the "mirror" array can contain the following fields, with the same semantics
# # as if specified in the [[registry]] TOML table directly:
# # - location
# # - insecure
# [[registry.mirror]]
# location = "example-mirror-0.local/mirror-for-foo"
# [[registry.mirror]]
# location = "example-mirror-1.local/mirrors/foo"
# insecure = true
# # Given the above, a pull of example.com/foo/image:latest will try:
# # 1. example-mirror-0.local/mirror-for-foo/image:latest
# # 2. example-mirror-1.local/mirrors/foo/image:latest
# # 3. internal-registry-for-example.net/bar/image:latest
# # in order, and use the first one that exists.
`

// RegistriesConf generates the registries.conf file.
type RegistriesConf struct {
	File         *asset.File
	Config       *sysregistriesv2.V2RegistriesConf
	MirrorConfig types.MirrorConfig
}

var _ asset.WritableAsset = (*RegistriesConf)(nil)

// Name returns a human friendly name for the asset.
func (*RegistriesConf) Name() string {
	return "Mirror Registries Config"
}

// Dependencies returns all of the dependencies directly needed to generate
// the asset.
func (*RegistriesConf) Dependencies() []asset.Asset {
	return []asset.Asset{
		&workflow.AgentWorkflow{},
		&joiner.ClusterInfo{},
		&agent.OptionalInstallConfig{},
		&releaseimage.Image{},
	}
}

// Generate generates the registries.conf file from install-config.
func (i *RegistriesConf) Generate(_ context.Context, dependencies asset.Parents) error {
	agentWorkflow := &workflow.AgentWorkflow{}
	clusterInfo := &joiner.ClusterInfo{}
	installConfig := &agent.OptionalInstallConfig{}
	releaseImage := &releaseimage.Image{}
	dependencies.Get(installConfig, releaseImage, agentWorkflow, clusterInfo)

	var imageDigestSources []types.ImageDigestSource
	var deprecatedImageContentSources []types.ImageContentSource
	var image string

	switch agentWorkflow.Workflow {
	case workflow.AgentWorkflowTypeInstall:
		// Mutual-exclusivity of ICSP and IDMS is an authoring constraint for
		// user-written install-config.
		if installConfig.Supplied {
			imageDigestSources = installConfig.Config.ImageDigestSources
			deprecatedImageContentSources = installConfig.Config.DeprecatedImageContentSources
			if len(deprecatedImageContentSources) != 0 && len(imageDigestSources) != 0 {
				return fmt.Errorf("invalid install-config.yaml, cannot set imageContentSources and imageDigestSources at the same time")
			}
		}
		image = releaseImage.PullSpec

	case workflow.AgentWorkflowTypeAddNodes:
		// Sources come from the live cluster, where ICSP and IDMS may coexist
		// during migration. Combine into one digest-source list and let
		// MergedMirrorSets merge entries per source (NeverContactSource wins).
		imageDigestSources = clusterInfo.ImageDigestSources
		deprecatedImageContentSources = clusterInfo.DeprecatedImageContentSources
		image = clusterInfo.ReleaseImage
		switch {
		case len(deprecatedImageContentSources) != 0 && len(imageDigestSources) != 0:
			imageDigestSources, deprecatedImageContentSources = mergeICSPIntoIDMS(imageDigestSources, deprecatedImageContentSources)
		case len(deprecatedImageContentSources) != 0:
			converted := bootstrap.ContentSourceToDigestMirror(deprecatedImageContentSources)
			imageDigestSources = make([]types.ImageDigestSource, len(converted))
			copy(imageDigestSources, converted)
			deprecatedImageContentSources = nil
		}

	default:
		return fmt.Errorf("AgentWorkflowType value not supported: %s", agentWorkflow.Workflow)
	}

	if len(deprecatedImageContentSources) == 0 && len(imageDigestSources) == 0 {
		return i.generateDefaultRegistriesConf()
	}

	err := i.generateRegistriesConf(imageDigestSources, deprecatedImageContentSources)
	if err != nil {
		return err
	}

	if !i.releaseImageIsSameInRegistriesConf(image) {
		logrus.Warnf("The imageDigestSources configuration should have at least one source or mirror field matching the releaseImage value %s", image)
	}

	registriesData, err := toml.Marshal(i.Config)
	if err != nil {
		return err
	}

	i.File = &asset.File{
		Filename: RegistriesConfFilename,
		Data:     registriesData,
	}

	return nil
}

// mergeICSPIntoIDMS converts ICSP entries to digest mirror entries and appends
// them after IDMS entries. MergedMirrorSets later merges entries that share a
// source when generating the registry configuration.
func mergeICSPIntoIDMS(idms []types.ImageDigestSource, icsp []types.ImageContentSource) ([]types.ImageDigestSource, []types.ImageContentSource) {
	logrus.Warn("Both imageContentSources (ICSP) and imageDigestSources (IDMS) are present; combining configurations")
	convertedICSP := bootstrap.ContentSourceToDigestMirror(icsp)
	out := make([]types.ImageDigestSource, 0, len(idms)+len(convertedICSP))
	out = append(out, idms...)
	out = append(out, convertedICSP...)
	return out, nil
}

func (i *RegistriesConf) generateRegistriesConf(imageDigestSources []types.ImageDigestSource, deprecatedImageContentSources []types.ImageContentSource) error {
	digestMirrorSources := []types.ImageDigestSource{}
	if len(deprecatedImageContentSources) > 0 {
		digestMirrorSources = bootstrap.ContentSourceToDigestMirror(deprecatedImageContentSources)
	} else if len(imageDigestSources) > 0 {
		digestMirrorSources = append(digestMirrorSources, imageDigestSources...)
	}

	registries := &sysregistriesv2.V2RegistriesConf{
		Registries: []sysregistriesv2.Registry{},
	}
	for _, group := range bootstrap.MergedMirrorSets(digestMirrorSources) {
		if len(group.Mirrors) == 0 {
			continue
		}

		registry := sysregistriesv2.Registry{}
		registry.Endpoint.Location = group.Source
		registry.MirrorByDigestOnly = true
		registry.Blocked = group.SourcePolicy == configv1.NeverContactSource
		for _, mirror := range group.Mirrors {
			registry.Mirrors = append(registry.Mirrors, sysregistriesv2.Endpoint{Location: mirror})
		}
		registries.Registries = append(registries.Registries, registry)
	}
	i.Config = registries
	i.setMirrorConfig(i.Config)

	return nil
}

// Files returns the files generated by the asset.
func (i *RegistriesConf) Files() []*asset.File {
	if i.File != nil {
		return []*asset.File{i.File}
	}
	return []*asset.File{}
}

// Load returns RegistriesConf asset from the disk.
func (i *RegistriesConf) Load(f asset.FileFetcher) (bool, error) {
	ctx := context.TODO()

	releaseImage := &releaseimage.Image{}
	if err := releaseImage.Generate(ctx, asset.Parents{}); err != nil {
		return false, fmt.Errorf("failed to generate the release image asset: %w", err)
	}

	file, err := f.FetchByName(RegistriesConfFilename)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, errors.Wrap(err, fmt.Sprintf("failed to load %s file", RegistriesConfFilename))
	}

	registriesConf := &sysregistriesv2.V2RegistriesConf{}
	if err := toml.Unmarshal(file.Data, registriesConf); err != nil {
		return false, errors.Wrapf(err, "failed to unmarshal %s", RegistriesConfFilename)
	}

	i.File, i.Config = file, registriesConf
	i.setMirrorConfig(i.Config)

	if string(i.File.Data) != defaultRegistriesConf {
		if i.validateRegistriesConf() {
			if !i.releaseImageIsSameInRegistriesConf(releaseImage.PullSpec) {
				logrus.Warnf("%s should have a source or mirror entry matching the releaseImage %s", RegistriesConfFilename, releaseImage.PullSpec)
			}
		}
	}

	return true, nil
}

func (i *RegistriesConf) validateRegistriesConf() bool {
	for _, registry := range i.Config.Registries {
		if registry.Endpoint.Location == "" {
			logrus.Warnf("Location key not found in %s", RegistriesConfFilename)
			return false
		}
	}
	return true
}

// releaseImageIsSameInRegistriesConf reports whether releaseImage is covered by
// the mirror configuration. A match on either a configured source or a
// configured mirror is treated as success so disconnected installs that set
// OPENSHIFT_INSTALL_RELEASE_IMAGE_OVERRIDE to a mirrored pullspec do not get a
// false warning.
func (i *RegistriesConf) releaseImageIsSameInRegistriesConf(releaseImage string) bool {
	if GetMirrorFromRelease(releaseImage, i) != "" {
		return true
	}
	return i.releaseImageMatchesConfiguredMirror(releaseImage)
}

func (i *RegistriesConf) releaseImageMatchesConfiguredMirror(releaseImage string) bool {
	repository := releaseImageRepository(releaseImage)
	if repository == "" {
		return false
	}
	for _, config := range i.MirrorConfig {
		for _, mirrorLocation := range config.Mirrors {
			if mirrorLocation == repository {
				return true
			}
		}
	}
	return false
}

func releaseImageRepository(releaseImage string) string {
	ref, err := dockerref.ParseNamed(releaseImage)
	if err != nil {
		return ""
	}
	return ref.Name()
}

func (i *RegistriesConf) generateDefaultRegistriesConf() error {
	i.File = &asset.File{
		Filename: RegistriesConfFilename,
		Data:     []byte(defaultRegistriesConf),
	}
	registriesConf := &sysregistriesv2.V2RegistriesConf{}
	if err := toml.Unmarshal([]byte(defaultRegistriesConf), registriesConf); err != nil {
		return errors.Wrapf(err, "failed to unmarshal %s", RegistriesConfFilename)
	}
	i.Config = registriesConf
	return nil
}

func (i *RegistriesConf) setMirrorConfig(registriesConf *sysregistriesv2.V2RegistriesConf) {
	mirrorConfig := make(types.MirrorConfig, len(registriesConf.Registries))
	for i, reg := range registriesConf.Registries {
		mirrorConfig[i] = types.Mirror{
			Location: reg.Location,
		}
		for _, mirror := range reg.Mirrors {
			mirrorConfig[i].Mirrors = append(mirrorConfig[i].Mirrors, mirror.Location)
		}
	}
	i.MirrorConfig = mirrorConfig
}

// GetMirrorFromRelease gets the matching mirror configured for the releaseImage.
// If multiple mirrors are configured the first one is returned.
func GetMirrorFromRelease(releaseImage string, registriesConfig *RegistriesConf) string {
	ref, err := dockerref.ParseNamed(releaseImage)
	if err != nil {
		return ""
	}
	repository := ref.Name()
	for _, config := range registriesConfig.MirrorConfig {
		if config.Location != repository || len(config.Mirrors) == 0 {
			continue
		}
		mirrorRepository := config.Mirrors[0]
		switch typed := ref.(type) {
		case dockerref.Canonical:
			return fmt.Sprintf("%s@%s", mirrorRepository, typed.Digest().String())
		case dockerref.NamedTagged:
			return fmt.Sprintf("%s:%s", mirrorRepository, typed.Tag())
		default:
			return mirrorRepository
		}
	}

	return ""
}
