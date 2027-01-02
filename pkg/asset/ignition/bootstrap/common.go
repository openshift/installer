package bootstrap

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	ignutil "github.com/coreos/ignition/v2/config/util"
	igntypes "github.com/coreos/ignition/v2/config/v3_2/types"
	"github.com/sirupsen/logrus"
	"github.com/vincent-petithory/dataurl"
	"go.podman.io/image/v5/pkg/sysregistriesv2"
	utilsnet "k8s.io/utils/net"
	"k8s.io/utils/ptr"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/api/features"
	"github.com/openshift/installer/data"
	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/ignition"
	"github.com/openshift/installer/pkg/asset/ignition/bootstrap/aws"
	"github.com/openshift/installer/pkg/asset/ignition/bootstrap/azure"
	"github.com/openshift/installer/pkg/asset/ignition/bootstrap/baremetal"
	"github.com/openshift/installer/pkg/asset/ignition/bootstrap/gcp"
	"github.com/openshift/installer/pkg/asset/ignition/bootstrap/vsphere"
	mcign "github.com/openshift/installer/pkg/asset/ignition/machine"
	"github.com/openshift/installer/pkg/asset/installconfig"
	"github.com/openshift/installer/pkg/asset/kubeconfig"
	"github.com/openshift/installer/pkg/asset/machines"
	"github.com/openshift/installer/pkg/asset/manifests"
	"github.com/openshift/installer/pkg/asset/releaseimage"
	rhcosAsset "github.com/openshift/installer/pkg/asset/rhcos"
	"github.com/openshift/installer/pkg/asset/tls"
	"github.com/openshift/installer/pkg/types"
	awstypes "github.com/openshift/installer/pkg/types/aws"
	aztypes "github.com/openshift/installer/pkg/types/azure"
	baremetaltypes "github.com/openshift/installer/pkg/types/baremetal"
	gcptypes "github.com/openshift/installer/pkg/types/gcp"
	nonetypes "github.com/openshift/installer/pkg/types/none"
	nutanixtypes "github.com/openshift/installer/pkg/types/nutanix"
	vspheretypes "github.com/openshift/installer/pkg/types/vsphere"
)

const (
	rootDir = "/opt/openshift"
)

var (
	commonEnabledServices = []string{
		"progress.service",
		"kubelet.service",
		"approve-csr.service",
		// baremetal & openstack platform services
		"keepalived.service",
		"coredns.service",
		"ironic.service",
		"master-bmh-update.service",
	}

	rhcosEnabledServices = []string{
		"chown-gatewayd-key.service",
		"systemd-journal-gatewayd.socket",
	}
)

// bootstrapTemplateData is the data to use to replace values in bootstrap
// template files.
type bootstrapTemplateData struct {
	AdditionalTrustBundle  string
	FIPS                   bool
	EtcdCluster            string
	PullSecret             string
	SSHKey                 string
	ReleaseImage           string
	ClusterProfile         string
	Proxy                  *configv1.ProxyStatus
	Registries             []sysregistriesv2.Registry
	BootImage              string
	PlatformData           platformTemplateData
	BootstrapInPlace       *types.BootstrapInPlace
	UseIPv6ForNodeIP       bool
	UseDualForNodeIP       bool
	IsOKD                  bool
	BootstrapNodeIP        string
	APIServerURL           string
	APIIntServerURL        string
	FeatureSet             configv1.FeatureSet
	Invoker                string
	ClusterDomain          string
	OSImageStream          types.OSImageStream
	KonnectivityEnabled    bool
	CloudCredentialEnabled bool
	// ApproveCSRMaxNodes bounds how many kubelet client CSRs approve-csr.sh
	// approves. Zero means no bound.
	ApproveCSRMaxNodes int64
	// MachineNetworks is the space separated list of CIDRs that a kubelet
	// serving certificate may name an address out of: the machine networks,
	// and on baremetal the provisioning network the nodes are also attached
	// to. It holds an entry per IP family, so a dual stack install needs no
	// special handling.
	MachineNetworks string
}

// platformTemplateData is the data to use to replace values in bootstrap
// template files that are specific to one platform.
type platformTemplateData struct {
	AWS       *aws.TemplateData
	Azure     *azure.TemplateData
	BareMetal *baremetal.TemplateData
	VSphere   *vsphere.TemplateData
	GCP       *gcp.TemplateData
}

// Common is an asset that generates the ignition config for bootstrap nodes.
type Common struct {
	Config *igntypes.Config
	File   *asset.File
}

// Dependencies returns the assets on which the Bootstrap asset depends.
func (a *Common) Dependencies() []asset.Asset {
	return []asset.Asset{
		&baremetal.IronicCreds{},
		&CVOIgnore{},
		&installconfig.InstallConfig{},
		&installconfig.ClusterID{},
		&kubeconfig.AdminInternalClient{},
		&kubeconfig.Kubelet{},
		&kubeconfig.LoopbackClient{},
		&mcign.MasterIgnitionCustomizations{},
		&mcign.WorkerIgnitionCustomizations{},
		&machines.Master{},
		&machines.Arbiter{},
		&machines.Worker{},
		&manifests.Manifests{},
		&manifests.Openshift{},
		&manifests.Proxy{},
		&tls.AdminKubeConfigCABundle{},
		&tls.AggregatorCA{},
		&tls.AggregatorCABundle{},
		&tls.AggregatorClientCertKey{},
		&tls.AggregatorSignerCertKey{},
		&tls.APIServerProxyCertKey{},
		&tls.BootstrapSSHKeyPair{},
		&tls.BoundSASigningKey{},
		&tls.CloudProviderCABundle{},
		&tls.JournalCertKey{},
		&tls.KubeAPIServerLBCABundle{},
		&tls.KubeAPIServerExternalLBServerCertKey{},
		&tls.KubeAPIServerInternalLBServerCertKey{},
		&tls.KubeAPIServerLBSignerCertKey{},
		&tls.KubeAPIServerLocalhostCABundle{},
		&tls.KubeAPIServerLocalhostServerCertKey{},
		&tls.KubeAPIServerLocalhostSignerCertKey{},
		&tls.KubeAPIServerServiceNetworkCABundle{},
		&tls.KubeAPIServerServiceNetworkServerCertKey{},
		&tls.KubeAPIServerServiceNetworkSignerCertKey{},
		&tls.KubeAPIServerCompleteCABundle{},
		&tls.KubeAPIServerCompleteClientCABundle{},
		&tls.KubeAPIServerToKubeletCABundle{},
		&tls.KubeAPIServerToKubeletClientCertKey{},
		&tls.KubeAPIServerToKubeletSignerCertKey{},
		&tls.KubeControlPlaneCABundle{},
		&tls.KubeControlPlaneKubeControllerManagerClientCertKey{},
		&tls.KubeControlPlaneKubeSchedulerClientCertKey{},
		&tls.KubeControlPlaneSignerCertKey{},
		&tls.KubeletBootstrapCABundle{},
		&tls.KubeletClientCABundle{},
		&tls.KubeletClientCertKey{},
		&tls.KubeletCSRSignerCertKey{},
		&tls.KubeletServingCABundle{},
		&tls.MCSCertKey{},
		&tls.IRICertKey{},
		&tls.IRIRegistryCredentials{},
		&tls.RootCA{},
		&tls.ServiceAccountKeyPair{},
		&tls.IronicTLSCert{},
		&releaseimage.Image{},
		new(rhcosAsset.Image),
	}
}

// Generate generates the ignition config for the Bootstrap asset.
func (a *Common) generateConfig(dependencies asset.Parents, templateData *bootstrapTemplateData) error {
	installConfig := &installconfig.InstallConfig{}
	bootstrapSSHKeyPair := &tls.BootstrapSSHKeyPair{}
	clusterID := &installconfig.ClusterID{}
	operators := &manifests.Manifests{}
	openshiftManifests := &manifests.Openshift{}
	dependencies.Get(installConfig, bootstrapSSHKeyPair, clusterID, operators, openshiftManifests)

	files := append([]*asset.File{}, operators.Files()...)
	files = append(files, openshiftManifests.Files()...)
	if err := validateTopology(files, installConfig.Config); err != nil {
		return err
	}

	a.Config = &igntypes.Config{
		Ignition: igntypes.Ignition{
			Version: igntypes.MaxVersion.String(),
		},
	}

	if err := AddStorageFiles(a.Config, "/", "bootstrap/files", templateData); err != nil {
		return err
	}
	if err := AddSystemdUnits(a.Config, "bootstrap/systemd/common/units", templateData, commonEnabledServices); err != nil {
		return err
	}
	if !templateData.IsOKD {
		if err := AddSystemdUnits(a.Config, "bootstrap/systemd/rhcos/units", templateData, rhcosEnabledServices); err != nil {
			return err
		}
	}

	// Check for optional platform specific files/units
	platform := installConfig.Config.Platform.Name()
	platformFilePath := fmt.Sprintf("bootstrap/%s/files", platform)
	directory, err := data.Assets.Open(platformFilePath)
	if err == nil {
		directory.Close()
		err = AddStorageFiles(a.Config, "/", platformFilePath, templateData)
		if err != nil {
			return err
		}
	}

	platformUnitPath := fmt.Sprintf("bootstrap/%s/systemd/units", platform)
	directory, err = data.Assets.Open(platformUnitPath)
	if err == nil {
		directory.Close()
		if err = AddSystemdUnits(a.Config, platformUnitPath, templateData, commonEnabledServices); err != nil {
			return err
		}
	}

	a.addParentFiles(dependencies)

	a.Config.Passwd.Users = append(
		a.Config.Passwd.Users,
		igntypes.PasswdUser{Name: "core", SSHAuthorizedKeys: []igntypes.SSHAuthorizedKey{
			igntypes.SSHAuthorizedKey(installConfig.Config.SSHKey),
			igntypes.SSHAuthorizedKey(string(bootstrapSSHKeyPair.Public())),
		}},
	)

	switch platform {
	case nutanixtypes.Name:
		// Inserts the file "/etc/hostname" with the bootstrap machine name to the bootstrap ignition data
		hostname := fmt.Sprintf("%s-bootstrap", clusterID.InfraID)
		hostnameFile := igntypes.File{
			Node: igntypes.Node{
				Path:      "/etc/hostname",
				Overwrite: ptr.To(true),
			},
			FileEmbedded1: igntypes.FileEmbedded1{
				Mode: ptr.To(420),
				Contents: igntypes.Resource{
					Source: ptr.To(dataurl.EncodeBytes([]byte(hostname))),
				},
			},
		}
		a.Config.Storage.Files = append(a.Config.Storage.Files, hostnameFile)
	case aztypes.Name:
		// See https://issues.redhat.com/browse/OCPBUGS-43625
		ignition.AppendVarPartition(a.Config)
	}

	return nil
}

func (a *Common) generateFile(filename string) error {
	data, err := ignition.Marshal(a.Config)
	if err != nil {
		return fmt.Errorf("failed to marshal Ignition config: %w", err)
	}
	a.File = &asset.File{
		Filename: filename,
		Data:     data,
	}
	return nil
}

// Files returns the files generated by the asset.
func (a *Common) Files() []*asset.File {
	if a.File != nil {
		return []*asset.File{a.File}
	}
	return nil
}

// getTemplateData returns the data to use to execute bootstrap templates.
func (a *Common) getTemplateData(dependencies asset.Parents, bootstrapInPlace bool) *bootstrapTemplateData {
	installConfig := &installconfig.InstallConfig{}
	proxy := &manifests.Proxy{}
	releaseImage := &releaseimage.Image{}
	rhcosImage := new(rhcosAsset.Image)
	bootstrapSSHKeyPair := &tls.BootstrapSSHKeyPair{}
	ironicCreds := &baremetal.IronicCreds{}
	dependencies.Get(installConfig, proxy, releaseImage, rhcosImage, bootstrapSSHKeyPair, ironicCreds)

	etcdEndpoints := make([]string, *installConfig.Config.ControlPlane.Replicas)

	for i := range etcdEndpoints {
		etcdEndpoints[i] = fmt.Sprintf("https://etcd-%d.%s:2379", i, installConfig.Config.ClusterDomain())
	}

	registries := []sysregistriesv2.Registry{}
	digestMirrorSources := []types.ImageDigestSource{}
	if len(installConfig.Config.DeprecatedImageContentSources) > 0 {
		digestMirrorSources = ContentSourceToDigestMirror(installConfig.Config.DeprecatedImageContentSources)
	} else if len(installConfig.Config.ImageDigestSources) > 0 {
		digestMirrorSources = append(digestMirrorSources, installConfig.Config.ImageDigestSources...)
	}
	for _, group := range MergedMirrorSets(digestMirrorSources) {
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
		registries = append(registries, registry)
	}

	// Generate platform-specific bootstrap data
	var platformData platformTemplateData

	controlPlaneReplicas := *installConfig.Config.ControlPlane.Replicas
	if installConfig.Config.Arbiter != nil {
		controlPlaneReplicas += *installConfig.Config.Arbiter.Replicas
	}

	// A CSR says nothing about the role of the node that asked for it, so the
	// bootstrap approver is held to a count rather than to a role. On platform
	// none there is no machine-api, so cluster-machine-approver never takes
	// over and the workers have to be approved here too; everywhere else it
	// picks up the workers once it is running, and this service only has to
	// cover the control plane and the arbiter.
	approveCSRMaxNodes := int64(0)
	if installConfig.Config.Platform.Name() != nonetypes.Name {
		approveCSRMaxNodes = controlPlaneReplicas
	}

	machineNetworks := approveCSRNetworks(installConfig.Config)
	switch installConfig.Config.Platform.Name() {
	case awstypes.Name:
		platformData.AWS = aws.GetTemplateData(installConfig.Config.Platform.AWS)
	case aztypes.Name:
		platformData.Azure = azure.GetTemplateData(installConfig.Config.Platform.Azure)
	case baremetaltypes.Name:
		platformData.BareMetal = baremetal.GetTemplateData(
			installConfig.Config.Platform.BareMetal,
			installConfig.Config.MachineNetwork,
			controlPlaneReplicas,
			ironicCreds.Username,
			ironicCreds.Password,
			dependencies,
		)
	case gcptypes.Name:
		platformData.GCP = gcp.GetTemplateData(installConfig.Config.Platform.GCP)
	case vspheretypes.Name:
		platformData.VSphere = vsphere.GetTemplateData(installConfig.Config.Platform.VSphere)
	}

	bootstrapNodeIP := os.Getenv("OPENSHIFT_INSTALL_BOOTSTRAP_NODE_IP")
	if bootstrapNodeIP != "" && net.ParseIP(bootstrapNodeIP) == nil {
		logrus.Warnf("OPENSHIFT_INSTALL_BOOTSTRAP_NODE_IP must have valid ip address, given %s. Skipping it", bootstrapNodeIP)
		bootstrapNodeIP = ""
	}

	var hasIPv4, hasIPv6, ipv6Primary bool
	for i, snet := range installConfig.Config.ServiceNetwork {
		if utilsnet.IsIPv4(snet.IP) {
			hasIPv4 = true
		} else {
			hasIPv6 = true
			if i == 0 {
				ipv6Primary = true
			}
		}
	}

	// Set cluster profile
	clusterProfile := ""
	if cp := os.Getenv("OPENSHIFT_INSTALL_EXPERIMENTAL_CLUSTER_PROFILE"); cp != "" {
		logrus.Warnf("Found override for Cluster Profile: %q", cp)
		clusterProfile = cp
	}
	var bootstrapInPlaceConfig *types.BootstrapInPlace
	if bootstrapInPlace {
		bootstrapInPlaceConfig = installConfig.Config.BootstrapInPlace
	}

	apiURL := fmt.Sprintf("api.%s", installConfig.Config.ClusterDomain())
	apiIntURL := fmt.Sprintf("api-int.%s", installConfig.Config.ClusterDomain())

	openshiftInstallInvoker := os.Getenv("OPENSHIFT_INSTALL_INVOKER")

	pullSecret := installConfig.Config.PullSecret

	// Merge IRI registry credentials into pull secret if available.
	// IRIRegistryCredentials generates credentials when an InternalReleaseImage
	// manifest is present. This ensures kubelet/CRI-O on bootstrap and cluster
	// nodes can authenticate to the IRI registry on master nodes.
	iriAuth := &tls.IRIRegistryCredentials{}
	dependencies.Get(iriAuth)
	if iriAuth.Password != "" {
		iriRegistryHost := fmt.Sprintf("api-int.%s:22625", installConfig.Config.ClusterDomain())
		merged, err := mergeIRIAuthIntoPullSecret(pullSecret, iriAuth.Username, iriAuth.Password, iriRegistryHost)
		if err != nil {
			logrus.Fatalf("Failed to merge IRI registry credentials into pull secret: %v", err)
		}
		pullSecret = merged
	}
	konnectivityFeatureGateEnabled := (installConfig.Config.Enabled(features.FeatureGateCRDCompatibilityRequirementOperator) ||
		installConfig.Config.Enabled(features.FeatureGateClusterAPIMachineManagement) ||
		installConfig.Config.Enabled(features.FeatureGateClusterAPIOperator))
	// Default capability sets include CloudCredential. Skip the renderer
	// only when the install explicitly leaves that capability disabled.
	cloudCredentialEnabled := cloudCredentialCapabilityEnabled(installConfig.Config)

	return &bootstrapTemplateData{
		AdditionalTrustBundle:  installConfig.Config.AdditionalTrustBundle,
		FIPS:                   installConfig.Config.FIPS,
		PullSecret:             pullSecret,
		SSHKey:                 installConfig.Config.SSHKey,
		ReleaseImage:           releaseImage.PullSpec,
		EtcdCluster:            strings.Join(etcdEndpoints, ","),
		Proxy:                  &proxy.Config.Status,
		Registries:             registries,
		BootImage:              rhcosImage.ControlPlane,
		PlatformData:           platformData,
		ClusterProfile:         clusterProfile,
		BootstrapInPlace:       bootstrapInPlaceConfig,
		UseIPv6ForNodeIP:       ipv6Primary,
		UseDualForNodeIP:       hasIPv4 && hasIPv6,
		IsOKD:                  installConfig.Config.IsOKD(),
		BootstrapNodeIP:        bootstrapNodeIP,
		APIServerURL:           apiURL,
		APIIntServerURL:        apiIntURL,
		FeatureSet:             installConfig.Config.FeatureSet,
		Invoker:                openshiftInstallInvoker,
		ClusterDomain:          installConfig.Config.ClusterDomain(),
		ApproveCSRMaxNodes:     approveCSRMaxNodes,
		MachineNetworks:        strings.Join(machineNetworks, " "),
		OSImageStream:          installConfig.Config.OSImageStream,
		KonnectivityEnabled:    konnectivityFeatureGateEnabled && !bootstrapInPlace,
		CloudCredentialEnabled: cloudCredentialEnabled,
	}
}

// cloudCredentialCapabilityEnabled reports whether bootstrap should invoke
// the cloud-credential-operator renderer. The default capability set includes
// CloudCredential. A baseline that omits it, such as None, does not.
func cloudCredentialCapabilityEnabled(ic *types.InstallConfig) bool {
	return ic.GetEnabledCapabilities().Has(configv1.ClusterVersionCapabilityCloudCredential)
}

// mergeIRIAuthIntoPullSecret merges IRI registry authentication credentials
// into the pull secret so that kubelet/CRI-O can authenticate to the IRI registry.
func mergeIRIAuthIntoPullSecret(pullSecret, username, password, registryHost string) (string, error) {
	var pullSecretMap map[string]interface{}
	if err := json.Unmarshal([]byte(pullSecret), &pullSecretMap); err != nil {
		return "", fmt.Errorf("failed to parse pull secret: %w", err)
	}

	auths, ok := pullSecretMap["auths"].(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("pull secret missing 'auths' field")
	}

	authValue := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%s", username, password)))
	auths[registryHost] = map[string]interface{}{
		"auth": authValue,
	}

	mergedBytes, err := json.Marshal(pullSecretMap)
	if err != nil {
		return "", fmt.Errorf("failed to marshal merged pull secret: %w", err)
	}
	return string(mergedBytes), nil
}

// approveCSRNetworks returns the networks a kubelet serving certificate may
// name an address out of. A kubelet serves on an address of the node it runs
// on, so that is the machine networks, and on baremetal also the provisioning
// network the nodes are attached to, which is deliberately kept outside the
// machine networks and so would not otherwise be covered.
func approveCSRNetworks(config *types.InstallConfig) []string {
	if config == nil || config.Networking == nil {
		return nil
	}

	networks := make([]string, 0, len(config.Networking.MachineNetwork)+1)
	for _, network := range config.Networking.MachineNetwork {
		networks = append(networks, network.CIDR.String())
	}

	// There is no provisioning network to allow for when it is disabled.
	if bm := config.Platform.BareMetal; bm != nil &&
		bm.ProvisioningNetwork != baremetaltypes.DisabledProvisioningNetwork &&
		bm.ProvisioningNetworkCIDR != nil {
		networks = append(networks, bm.ProvisioningNetworkCIDR.String())
	}

	return networks
}

// AddStorageFiles adds files to a Ignition config.
// Parameters:
// config - the ignition config to be modified
// base - path were the files are written to in to config
// uri - path under data/data specifying the files to be included
// templateData - struct to used to render templates
func AddStorageFiles(config *igntypes.Config, base string, uri string, templateData interface{}) (err error) {
	file, err := data.Assets.Open(uri)
	if err != nil {
		return err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return err
	}

	if info.IsDir() {
		children, err := file.Readdir(0)
		if err != nil {
			return err
		}
		if err = file.Close(); err != nil {
			return err
		}

		for _, childInfo := range children {
			name := childInfo.Name()
			err = AddStorageFiles(config, path.Join(base, name), path.Join(uri, name), templateData)
			if err != nil {
				return err
			}
		}
		return nil
	}

	name := info.Name()
	_, data, err := readFile(name, file, templateData)
	if err != nil {
		return err
	}

	filename := path.Base(uri)
	filename = strings.TrimSuffix(filename, ".template")
	parentDir := path.Base(path.Dir(uri))

	var mode int
	appendToFile := false
	switch {
	case parentDir == "bin", parentDir == "dispatcher.d", parentDir == "system-generators":
		mode = 0555
	case filename == "motd", filename == "containers.conf":
		mode = 0644
		appendToFile = true
	case filename == "registries.conf":
		// Having the mode be private breaks rpm-ostree, xref
		// https://github.com/openshift/installer/pull/6789
		mode = 0644
	default:
		mode = 0600
	}
	ign := ignition.FileFromBytes(strings.TrimSuffix(base, ".template"), "root", mode, data)
	if appendToFile {
		ignition.ConvertToAppendix(&ign)
	}

	// Replace files that already exist in the slice with ones added later, otherwise append them
	config.Storage.Files = replaceOrAppend(config.Storage.Files, ign)

	return nil
}

// AddSystemdUnits adds systemd units to a Ignition config.
// Parameters:
// config - the ignition config to be modified
// uri - path under data/data specifying the systemd units files to be included
// templateData - struct to used to render templates
// enabledServices - a list of systemd units to be enabled by default
func AddSystemdUnits(config *igntypes.Config, uri string, templateData interface{}, enabledServices []string) (err error) {
	enabled := make(map[string]struct{}, len(enabledServices))
	for _, s := range enabledServices {
		enabled[s] = struct{}{}
	}

	directory, err := data.Assets.Open(uri)
	if err != nil {
		return err
	}
	defer directory.Close()

	children, err := directory.Readdir(0)
	if err != nil {
		return err
	}

	for _, childInfo := range children {
		dir := path.Join(uri, childInfo.Name())
		file, err := data.Assets.Open(dir)
		if err != nil {
			return err
		}
		defer file.Close()

		info, err := file.Stat()
		if err != nil {
			return err
		}

		if info.IsDir() {
			if dir := info.Name(); !strings.HasSuffix(dir, ".d") {
				logrus.Tracef("Ignoring internal asset directory %q while looking for systemd drop-ins", dir)
				continue
			}

			children, err := file.Readdir(0)
			if err != nil {
				return err
			}
			if err = file.Close(); err != nil {
				return err
			}

			dropins := []igntypes.Dropin{}
			for _, childInfo := range children {
				file, err := data.Assets.Open(path.Join(dir, childInfo.Name()))
				if err != nil {
					return err
				}
				defer file.Close()

				childName, contents, err := readFile(childInfo.Name(), file, templateData)
				if err != nil {
					return err
				}

				dropins = append(dropins, igntypes.Dropin{
					Name:     childName,
					Contents: ignutil.StrToPtr(string(contents)),
				})
			}

			name := strings.TrimSuffix(childInfo.Name(), ".d")
			unit := igntypes.Unit{
				Name:    name,
				Dropins: dropins,
			}
			if _, ok := enabled[name]; ok {
				unit.Enabled = ignutil.BoolToPtr(true)
			}
			config.Systemd.Units = append(config.Systemd.Units, unit)
		} else {
			name, contents, err := readFile(childInfo.Name(), file, templateData)
			if err != nil {
				return err
			}

			unit := igntypes.Unit{
				Name:     name,
				Contents: ignutil.StrToPtr(string(contents)),
			}
			if _, ok := enabled[name]; ok {
				unit.Enabled = ignutil.BoolToPtr(true)
			}
			config.Systemd.Units = append(config.Systemd.Units, unit)
		}
	}

	return nil
}

// replace is an utilitary function to do string replacement in templates.
func replace(input, from, to string) string {
	return strings.ReplaceAll(input, from, to)
}

// Read data from the string reader, and, if the name ends with
// '.template', strip that extension from the name and render the
// template.
func readFile(name string, reader io.Reader, templateData interface{}) (finalName string, data []byte, err error) {
	data, err = io.ReadAll(reader)
	if err != nil {
		return name, []byte{}, err
	}

	if filepath.Ext(name) == ".template" {
		name = strings.TrimSuffix(name, ".template")
		tmpl := template.New(name).Funcs(template.FuncMap{"replace": replace})
		tmpl, err := tmpl.Parse(string(data))
		if err != nil {
			return name, data, err
		}
		stringData := applyTemplateData(tmpl, templateData)
		data = []byte(stringData)
	}

	return name, data, nil
}

func (a *Common) addParentFiles(dependencies asset.Parents) {
	// These files are all added with mode 0644, i.e. readable
	// by all processes on the system.
	for _, asset := range []asset.WritableAsset{
		&manifests.Manifests{},
		&manifests.Openshift{},
		&machines.Master{},
		&machines.Arbiter{},
		&machines.Worker{},
		&mcign.MasterIgnitionCustomizations{},
		&mcign.WorkerIgnitionCustomizations{},
		&CVOIgnore{}, // this must come after manifests.Manifests so that it replaces cvo-overrides.yaml
	} {
		dependencies.Get(asset)

		// Replace files that already exist in the slice with ones added later, otherwise append them
		for _, file := range ignition.FilesFromAsset(rootDir, "root", 0644, asset) {
			// We limit read access to the fencing secrets
			match, err := machines.IsFencingCredentialsFile(file.Path)
			if err != nil {
				logrus.Warnf("failed regex scan for fencing secrets during ignition files creation: %s", err.Error())
			} else if match {
				logrus.Debugf("Setting file mode to 0600 for file: %s", file.Path)
				file.Mode = ptr.To(0600)
			}

			a.Config.Storage.Files = replaceOrAppend(a.Config.Storage.Files, file)
		}
	}

	// These files are all added with mode 0600; use for secret keys and the like.
	for _, asset := range []asset.WritableAsset{
		&kubeconfig.AdminInternalClient{},
		&kubeconfig.Kubelet{},
		&kubeconfig.LoopbackClient{},
		&tls.AdminKubeConfigCABundle{},
		&tls.AggregatorCA{},
		&tls.AggregatorCABundle{},
		&tls.AggregatorClientCertKey{},
		&tls.AggregatorSignerCertKey{},
		&tls.APIServerProxyCertKey{},
		&tls.BoundSASigningKey{},
		&tls.CloudProviderCABundle{},
		&tls.KubeAPIServerLBCABundle{},
		&tls.KubeAPIServerExternalLBServerCertKey{},
		&tls.KubeAPIServerInternalLBServerCertKey{},
		&tls.KubeAPIServerLBSignerCertKey{},
		&tls.KubeAPIServerLocalhostCABundle{},
		&tls.KubeAPIServerLocalhostServerCertKey{},
		&tls.KubeAPIServerLocalhostSignerCertKey{},
		&tls.KubeAPIServerServiceNetworkCABundle{},
		&tls.KubeAPIServerServiceNetworkServerCertKey{},
		&tls.KubeAPIServerServiceNetworkSignerCertKey{},
		&tls.KubeAPIServerCompleteCABundle{},
		&tls.KubeAPIServerCompleteClientCABundle{},
		&tls.KubeAPIServerToKubeletCABundle{},
		&tls.KubeAPIServerToKubeletClientCertKey{},
		&tls.KubeAPIServerToKubeletSignerCertKey{},
		&tls.KubeControlPlaneCABundle{},
		&tls.KubeControlPlaneKubeControllerManagerClientCertKey{},
		&tls.KubeControlPlaneKubeSchedulerClientCertKey{},
		&tls.KubeControlPlaneSignerCertKey{},
		&tls.KubeletBootstrapCABundle{},
		&tls.KubeletClientCABundle{},
		&tls.KubeletClientCertKey{},
		&tls.KubeletCSRSignerCertKey{},
		&tls.KubeletServingCABundle{},
		&tls.MCSCertKey{},
		&tls.IRICertKey{},
		&tls.ServiceAccountKeyPair{},
		&tls.JournalCertKey{},
		&tls.IronicTLSCert{},
	} {
		dependencies.Get(asset)

		// Replace files that already exist in the slice with ones added later, otherwise append them
		for _, file := range ignition.FilesFromAsset(rootDir, "root", 0600, asset) {
			a.Config.Storage.Files = replaceOrAppend(a.Config.Storage.Files, file)
		}
	}

	rootCA := &tls.RootCA{}
	dependencies.Get(rootCA)
	a.Config.Storage.Files = replaceOrAppend(a.Config.Storage.Files, ignition.FileFromBytes(path.Join(rootDir, rootCA.CertFile().Filename), "root", 0644, rootCA.Cert()))
}

func replaceOrAppend(files []igntypes.File, file igntypes.File) []igntypes.File {
	for i, f := range files {
		if f.Node.Path == file.Node.Path {
			files[i] = file
			return files
		}
	}
	files = append(files, file)
	return files
}

func applyTemplateData(template *template.Template, templateData interface{}) string {
	buf := &bytes.Buffer{}
	if err := template.Execute(buf, templateData); err != nil {
		panic(err)
	}
	return buf.String()
}

// Load returns the bootstrap ignition from disk.
func (a *Common) load(f asset.FileFetcher, filename string) (found bool, err error) {
	file, err := f.FetchByName(filename)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}

	config := &igntypes.Config{}
	if err := json.Unmarshal(file.Data, config); err != nil {
		return false, fmt.Errorf("failed to unmarshal %s: %w", filename, err)
	}

	a.File, a.Config = file, config
	err = warnIfCertificatesExpired(a.Config)
	if err != nil {
		logrus.Warnf("Please regenerate ignition configuration files in a new directory.")
	}

	return true, err
}

// warnIfCertificatesExpired checks for expired certificates and warns if so
func warnIfCertificatesExpired(config *igntypes.Config) error {
	expiredCerts := 0
	for _, file := range config.Storage.Files {
		if filepath.Ext(file.Path) == ".crt" && file.Contents.Source != nil {
			fileName := path.Base(file.Path)
			decoded, err := dataurl.DecodeString(*file.Contents.Source)
			if err != nil {
				logrus.Debugf("Unable to decode certificate %s: %s", fileName, err.Error())
				continue
			}
			data := decoded.Data
			for {
				block, rest := pem.Decode(data)
				if block == nil {
					break
				}

				cert, err := x509.ParseCertificate(block.Bytes)
				if err == nil {
					if time.Now().UTC().After(cert.NotAfter) {
						logrus.Errorf("Bootstrap Ignition-Config Certificate %s expired at %s.", path.Base(file.Path), cert.NotAfter.Format(time.RFC3339))
						expiredCerts++
					}
				} else {
					logrus.Debugf("Unable to parse certificate %s: %s", fileName, err.Error())
					break
				}

				data = rest
			}
		}
	}

	if expiredCerts > 0 {
		return fmt.Errorf("%d certificates expired", expiredCerts)
	}
	return nil
}
