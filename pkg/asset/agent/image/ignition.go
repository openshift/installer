package image

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/coreos/ignition/v2/config/util"
	igntypes "github.com/coreos/ignition/v2/config/v3_2/types"
	"github.com/coreos/stream-metadata-go/arch"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"gopkg.in/yaml.v2"

	hiveext "github.com/openshift/assisted-service/api/hiveextension/v1beta1"
	"github.com/openshift/assisted-service/api/v1beta1"
	"github.com/openshift/assisted-service/models"
	"github.com/openshift/installer/pkg/asset"
	agentcommon "github.com/openshift/installer/pkg/asset/agent"
	"github.com/openshift/installer/pkg/asset/agent/agentconfig"
	"github.com/openshift/installer/pkg/asset/agent/common"
	"github.com/openshift/installer/pkg/asset/agent/gencrypto"
	"github.com/openshift/installer/pkg/asset/agent/joiner"
	"github.com/openshift/installer/pkg/asset/agent/manifests"
	"github.com/openshift/installer/pkg/asset/agent/mirror"
	"github.com/openshift/installer/pkg/asset/agent/workflow"
	workflowreport "github.com/openshift/installer/pkg/asset/agent/workflow/report"
	"github.com/openshift/installer/pkg/asset/ignition"
	"github.com/openshift/installer/pkg/asset/ignition/bootstrap"
	"github.com/openshift/installer/pkg/asset/password"
	"github.com/openshift/installer/pkg/asset/rhcos"
	"github.com/openshift/installer/pkg/asset/tls"
	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/agent"
	"github.com/openshift/installer/pkg/version"
)

const addNodesEnvPath = "/etc/assisted/add-nodes.env"
const rendezvousHostEnvPath = "/etc/assisted/rendezvous-host.env"
const manifestPath = "/etc/assisted/manifests"
const hostnamesPath = "/etc/assisted/hostnames"
const nmConnectionsPath = "/etc/assisted/network"
const extraManifestPath = "/etc/assisted/extra-manifests"
const registriesConfPath = "/etc/containers/registries.conf"
const registryCABundlePath = "/etc/pki/ca-trust/source/anchors/domain.crt"
const clusterConfigPath = "/etc/assisted/clusterconfig"
const chronyConfPath = "/etc/chrony.conf"

// agentServiceCADir and agentServiceCACertFilename must match
// assisted-service's common.HostCACertPath ("/etc/assisted-service/service-ca-cert.crt").
// assisted-service embeds whatever it finds at SERVICE_CA_CERT_PATH into that
// fixed location in every node's ignition, and assisted-installer-controller's
// Job later hostPath-mounts that same fixed path from the node it lands on. If
// our runtime copy of the CA lived anywhere else, the controller would find
// nothing there once the live ISO environment is gone.
const agentServiceCADir = "/etc/assisted-service"
const agentServiceCACertFilename = "service-ca-cert.crt"

// Ignition is an asset that generates the agent installer ignition file.
type Ignition struct {
	Config       *igntypes.Config
	CPUArch      string
	RendezvousIP string
}

// agentTemplateData is the data used to replace values in agent template
// files.
type agentTemplateData struct {
	ServiceProtocol           string
	PullSecret                string
	ControlPlaneAgents        int
	ArbiterAgents             int
	WorkerAgents              int
	ReleaseImages             string
	ReleaseImage              string
	ReleaseImageMirror        string
	HaveMirrorConfig          bool
	PublicContainerRegistries string
	InfraEnvID                string
	ClusterName               string
	OSImage                   *models.OsImage
	Proxy                     *v1beta1.Proxy
	ConfigImageFiles          string
	ImageTypeISO              string
	PublicKeyPEM              string
	AgentAuthToken            string
	UserAuthToken             string
	WatcherAuthToken          string
	AuthType                  string
	CaBundleMount             string
	DisableImagePolicy        bool
	// DisabledHostValidations is a comma-separated list of assisted-service host
	// validation IDs to disable. Set only for the add-nodes workflow.
	DisabledHostValidations string
	// InstallInvokerSuffix is appended to "agent-installer" for INSTALL_INVOKER.
	InstallInvokerSuffix string
}

// Name returns the human-friendly name of the asset.
func (a *Ignition) Name() string {
	return "Agent Installer Ignition"
}

// Dependencies returns the assets on which the Ignition asset depends.
func (a *Ignition) Dependencies() []asset.Asset {
	return []asset.Asset{
		&workflow.AgentWorkflow{},
		&joiner.ClusterInfo{},
		&joiner.AddNodesConfig{},
		&joiner.ImportClusterConfig{},
		&manifests.AgentManifests{},
		&manifests.ExtraManifests{},
		&agentconfig.FencingCredentials{},
		&tls.KubeAPIServerLBSignerCertKey{},
		&tls.KubeAPIServerLocalhostSignerCertKey{},
		&tls.KubeAPIServerServiceNetworkSignerCertKey{},
		&tls.AdminKubeConfigSignerCertKey{},
		&tls.SignerKeyParams{},
		&tls.AgentServiceCASignerCertKey{},
		&password.KubeadminPassword{},
		&agentconfig.AgentConfig{},
		&agentconfig.AgentHosts{},
		&mirror.RegistriesConf{},
		&mirror.CaBundle{},
		&gencrypto.AuthConfig{},
		&common.InfraEnvID{},
	}
}

// Generate generates the agent installer ignition.
func (a *Ignition) Generate(ctx context.Context, dependencies asset.Parents) error {
	agentWorkflow := &workflow.AgentWorkflow{}
	agentManifests := &manifests.AgentManifests{}
	agentConfigAsset := &agentconfig.AgentConfig{}
	agentHostsAsset := &agentconfig.AgentHosts{}
	extraManifests := &manifests.ExtraManifests{}
	fencingCredentials := &agentconfig.FencingCredentials{}
	authConfig := &gencrypto.AuthConfig{}
	infraEnvAsset := &common.InfraEnvID{}
	dependencies.Get(agentManifests, agentConfigAsset, agentHostsAsset, extraManifests, fencingCredentials, authConfig, agentWorkflow, infraEnvAsset)
	clusterInfo := &joiner.ClusterInfo{}

	if err := workflowreport.GetReport(ctx).Stage(workflow.StageIgnition); err != nil {
		return err
	}

	pwd := &password.KubeadminPassword{}
	dependencies.Get(pwd)
	pwdHash := string(pwd.PasswordHash)

	infraEnv := agentManifests.InfraEnv

	config := igntypes.Config{
		Ignition: igntypes.Ignition{
			Version: igntypes.MaxVersion.String(),
		},
		Passwd: igntypes.Passwd{
			Users: []igntypes.PasswdUser{
				{
					Name: "core",
					SSHAuthorizedKeys: []igntypes.SSHAuthorizedKey{
						igntypes.SSHAuthorizedKey(infraEnv.Spec.SSHAuthorizedKey),
					},
					PasswordHash: &pwdHash,
				},
			},
		},
	}

	clusterName := ""
	imageTypeISO := "full-iso"
	numMasters := 0
	numArbiters := 0
	numWorkers := 0
	enabledServices := getDefaultEnabledServices()
	openshiftVersion := ""
	var err error

	switch agentWorkflow.Workflow {
	case workflow.AgentWorkflowTypeInstall:
		// Set rendezvous IP.
		nodeZeroIP, err := RetrieveRendezvousIP(agentConfigAsset.Config, agentHostsAsset.Hosts, agentManifests.NMStateConfigs)
		if err != nil {
			return err
		}
		a.RendezvousIP = nodeZeroIP
		logrus.Infof("The rendezvous host IP (node0 IP) is %s", a.RendezvousIP)
		// Define cluster name
		clusterName = fmt.Sprintf("%s.%s", agentManifests.ClusterDeployment.Spec.ClusterName, agentManifests.ClusterDeployment.Spec.BaseDomain)
		if (agentConfigAsset.Config != nil && agentConfigAsset.Config.MinimalISO) ||
			(agentManifests.AgentClusterInstall.Spec.PlatformType == hiveext.ExternalPlatformType) {
			// s390x uses the zipl bootloader and does not support minimal ISO
			// (no grub/isolinux to patch for kernel arguments).
			if infraEnv.Spec.CpuArchitecture != types.ArchitectureS390X {
				imageTypeISO = "minimal-iso"
			}
		}
		// Fetch the required number of master and worker nodes.
		numMasters = agentManifests.AgentClusterInstall.Spec.ProvisionRequirements.ControlPlaneAgents
		numArbiters = agentManifests.AgentClusterInstall.Spec.ProvisionRequirements.ArbiterAgents
		numWorkers = agentManifests.AgentClusterInstall.Spec.ProvisionRequirements.WorkerAgents
		// Enable specific install services
		enabledServices = append(enabledServices, "start-cluster-installation.service")
		// Version is retrieved from the embedded data
		openshiftVersion, err = version.Version()
		if err != nil {
			return err
		}

	case workflow.AgentWorkflowTypeAddNodes:
		addNodesConfig := &joiner.AddNodesConfig{}
		importClusterConfig := &joiner.ImportClusterConfig{}
		dependencies.Get(clusterInfo, addNodesConfig, importClusterConfig)

		// In the add-nodes workflow, every node will act independently from the others.
		a.RendezvousIP = "127.0.0.1"
		// Reuse the existing cluster name.
		clusterName = clusterInfo.ClusterName
		// Fetch the required number of master and worker nodes. Currently only adding workers
		// is supported, so forcing the expected number of masters to zero, and assuming implcitly
		// that all the hosts defined are workers.
		numMasters = 0
		numArbiters = 0
		numWorkers = len(addNodesConfig.Config.Hosts)

		// Enable add-nodes specific services
		enabledServices = append(enabledServices, "agent-add-node.service")
		// Generate add-nodes.env file
		addNodesEnvFile := ignition.FileFromString(addNodesEnvPath, "root", 0644, getAddNodesEnv(*clusterInfo, authConfig.AuthTokenExpiry))
		config.Storage.Files = append(config.Storage.Files, addNodesEnvFile)

		// Enable auth token service
		enabledServices = append(enabledServices, "agent-auth-token-status.service")

		// Version matches the source cluster one
		openshiftVersion = clusterInfo.Version
		// If defined, add the ignition endpoints
		if err := addDay2ClusterConfigFiles(&config, *clusterInfo, *importClusterConfig); err != nil {
			return err
		}
		// Configure the live environment with the chrony configuration provided by the
		// cluster, to allow using the same NTP servers.
		if clusterInfo.ChronyConf != nil {
			config.Storage.Files = append(config.Storage.Files, *clusterInfo.ChronyConf)
		}

	default:
		return fmt.Errorf("AgentWorkflowType value not supported: %s", agentWorkflow.Workflow)
	}

	// Default to x86_64
	archName := arch.RpmArch(types.ArchitectureAMD64)
	if infraEnv.Spec.CpuArchitecture != "" {
		archName = infraEnv.Spec.CpuArchitecture
	}
	// Examine the release payload to see if its multi
	releaseArch, err := agentcommon.DetermineReleaseImageArch(agentManifests.GetPullSecretData(), agentManifests.ClusterImageSet.Spec.ReleaseImage)
	if err != nil {
		logrus.Warnf("Unable to validate the release image architecture, using infraEnv.Spec.CpuArchitecture for the release image arch")
		releaseArch = archName
	} else {
		releaseArch = arch.RpmArch(releaseArch)
		logrus.Debugf("Found Release Image Architecture: %s", releaseArch)
	}
	releaseArchs := []string{releaseArch}
	if releaseArch == "multi" {
		releaseArchs = []string{arch.RpmArch(types.ArchitectureARM64), arch.RpmArch(types.ArchitectureAMD64), arch.RpmArch(types.ArchitecturePPC64LE), arch.RpmArch(types.ArchitectureS390X)}
	}
	releaseImageList, err := releaseImageListWithVersion(agentManifests.ClusterImageSet.Spec.ReleaseImage, releaseArch, releaseArchs, openshiftVersion)
	if err != nil {
		return err
	}

	registriesConfig := &mirror.RegistriesConf{}
	registryCABundle := &mirror.CaBundle{}
	dependencies.Get(registriesConfig, registryCABundle)

	publicContainerRegistries := getPublicContainerRegistries(registriesConfig)

	releaseImageMirror := mirror.GetMirrorFromRelease(agentManifests.ClusterImageSet.Spec.ReleaseImage, registriesConfig)

	infraEnvID := infraEnvAsset.ID
	logrus.Debug("Generated random infra-env id ", infraEnvID)

	osImageStream := agentManifests.GetOSImageStream()
	osImage, err := getOSImagesInfo(ctx, archName, openshiftVersion, osImageStream)
	if err != nil {
		return err
	}
	a.CPUArch = *osImage.CPUArchitecture

	caBundleMount := defineCABundleMount(registriesConfig, registryCABundle)
	agentTemplateData := getTemplateData(
		clusterName,
		agentManifests.GetPullSecretData(),
		releaseImageList,
		agentManifests.ClusterImageSet.Spec.ReleaseImage,
		releaseImageMirror,
		publicContainerRegistries,
		imageTypeISO,
		infraEnvID,
		authConfig.PublicKey,
		authConfig.AuthType,
		authConfig.AgentAuthToken,
		authConfig.UserAuthToken,
		authConfig.WatcherAuthToken,
		caBundleMount,
		len(registriesConfig.MirrorConfig) > 0,
		numMasters, numArbiters, numWorkers,
		osImage,
		infraEnv.Spec.Proxy,
	)
	agentTemplateData.DisabledHostValidations = disabledHostValidationsForWorkflow(agentWorkflow.Workflow)

	err = bootstrap.AddStorageFiles(&config, "/", "agent/files", agentTemplateData)
	if err != nil {
		return err
	}

	rendezvousHostFile := ignition.FileFromString(rendezvousHostEnvPath,
		"root", 0600,
		getRendezvousHostEnv(agentTemplateData, a.RendezvousIP, agentWorkflow.Workflow))
	config.Storage.Files = append(config.Storage.Files, rendezvousHostFile)

	err = addBootstrapScripts(&config, agentManifests.ClusterImageSet.Spec.ReleaseImage)
	if err != nil {
		return err
	}

	// add ZTP manifests to manifestPath
	for _, file := range agentManifests.FileList {
		manifestFile := ignition.FileFromBytes(path.Join(manifestPath, filepath.Base(file.Filename)),
			"root", 0600, file.Data)
		config.Storage.Files = append(config.Storage.Files, manifestFile)
	}

	// add AgentConfig if provided
	if agentConfigAsset.Config != nil {
		agentConfigFile := ignition.FileFromBytes(path.Join(manifestPath, filepath.Base(agentConfigAsset.File.Filename)),
			"root", 0600, agentConfigAsset.File.Data)
		config.Storage.Files = append(config.Storage.Files, agentConfigFile)
	}

	addMacAddressToHostnameMappings(&config, agentHostsAsset)

	err = addStaticNetworkConfig(&config, agentManifests.StaticNetworkConfigs)
	if err != nil {
		return err
	}

	// Enable pre-network-manager-config.service only when there are network configs defined
	if len(agentManifests.StaticNetworkConfigs) != 0 {
		enabledServices = append(enabledServices, "pre-network-manager-config.service")
	}

	err = bootstrap.AddSystemdUnits(&config, "agent/systemd/units", agentTemplateData, enabledServices)
	if err != nil {
		return err
	}

	err = addTLSData(&config, dependencies)
	if err != nil {
		return err
	}

	addMirrorData(&config, registriesConfig, registryCABundle)

	err = addHostConfig(&config, agentHostsAsset)
	if err != nil {
		return err
	}

	if err = addFencingCredentialsByHostname(&config, fencingCredentials); err != nil {
		return err
	}

	err = addExtraManifests(&config, extraManifests)
	if err != nil {
		return err
	}

	err = addNTPSources(&config, infraEnv)
	if err != nil {
		return err
	}

	a.Config = &config
	return nil
}

func getDefaultEnabledServices() []string {
	return []string{
		"agent-extract-tui.service",
		"agent-interactive-console.service",
		"agent-interactive-console-serial@.service",
		"agent-register-cluster.service",
		"agent-import-cluster.service",
		"agent-register-infraenv.service",
		"agent-ui.service",
		"agent.service",
		"assisted-service-db.service",
		"assisted-service-pod.service",
		"assisted-service.service",
		"node-zero.service",
		"multipathd.service",
		"selinux.service",
		"install-status.service",
		"oci-eval-user-data.service",
		"iscsistart.service",
		"set-hostname.service",
		"iscsiadm.service",
	}
}

func addBootstrapScripts(config *igntypes.Config, releaseImage string) (err error) {
	// Set up bootstrap service recording
	if err := bootstrap.AddStorageFiles(config,
		"/usr/local/bin/bootstrap-service-record.sh",
		"bootstrap/files/usr/local/bin/bootstrap-service-record.sh",
		nil); err != nil {
		return err
	}

	// Use bootstrap script to get container images
	relImgData := struct{ ReleaseImage string }{
		ReleaseImage: releaseImage,
	}
	for _, script := range []string{"release-image.sh", "release-image-download.sh"} {
		if err := bootstrap.AddStorageFiles(config,
			"/usr/local/bin/"+script,
			"bootstrap/files/usr/local/bin/"+script+".template",
			relImgData); err != nil {
			return err
		}
	}
	return nil
}

// shouldDisableImagePolicy checks the OPENSHIFT_INSTALL_EXPERIMENTAL_DISABLE_IMAGE_POLICY
// environment variable and returns true only if it's explicitly set to a boolean true value.
// This experimental flag allows bypassing image policy validation for testing purposes.
func shouldDisableImagePolicy() bool {
	val, ok := os.LookupEnv("OPENSHIFT_INSTALL_EXPERIMENTAL_DISABLE_IMAGE_POLICY")
	if !ok {
		return false
	}
	parsed, err := strconv.ParseBool(val)
	if err != nil {
		return false
	}
	if parsed {
		logrus.Warn("OPENSHIFT_INSTALL_EXPERIMENTAL_DISABLE_IMAGE_POLICY is set to true, will pass to assisted-service container")
	}
	return parsed
}

func getTemplateData(name, pullSecret, releaseImageList, releaseImage, releaseImageMirror, publicContainerRegistries,
	imageTypeISO, infraEnvID, publicKey, authType, agentAuthToken, userAuthToken, watcherAuthToken, caBundleMount string,
	haveMirrorConfig bool,
	numMasters, numArbiters, numWorkers int,
	osImage *models.OsImage,
	proxy *v1beta1.Proxy) *agentTemplateData {
	return &agentTemplateData{
		ServiceProtocol:           "http",
		PullSecret:                pullSecret,
		ControlPlaneAgents:        numMasters,
		ArbiterAgents:             numArbiters,
		WorkerAgents:              numWorkers,
		ReleaseImages:             releaseImageList,
		ReleaseImage:              releaseImage,
		ReleaseImageMirror:        releaseImageMirror,
		HaveMirrorConfig:          haveMirrorConfig,
		PublicContainerRegistries: publicContainerRegistries,
		InfraEnvID:                infraEnvID,
		ClusterName:               name,
		OSImage:                   osImage,
		Proxy:                     proxy,
		ImageTypeISO:              imageTypeISO,
		PublicKeyPEM:              publicKey,
		AuthType:                  authType,
		AgentAuthToken:            agentAuthToken,
		UserAuthToken:             userAuthToken,
		WatcherAuthToken:          watcherAuthToken,
		CaBundleMount:             caBundleMount,
		DisableImagePolicy:        shouldDisableImagePolicy(),
	}
}

func getRendezvousHostEnvTemplate(data *agentTemplateData, workflowType workflow.AgentWorkflowType) string {
	host := "{{ if $isIPv6 }}{{ printf \"[%s]\" .RendezvousIP }}{{ else }}{{ .RendezvousIP }}{{ end }}"
	serviceBaseURL := fmt.Sprintf("%s://%s:8090/", data.ServiceProtocol, host)
	imageServiceBaseURL := fmt.Sprintf("%s://%s:8888/", data.ServiceProtocol, host)
	uiBaseURL := fmt.Sprintf("%s://%s:3001/", data.ServiceProtocol, host)

	// USER_AUTH_TOKEN is required to authenticate API requests against agent-installer-local auth type
	// and for the endpoints marked with userAuth security definition in assisted-service swagger.yaml.
	// PULL_SECRET_TOKEN contains the AGENT_AUTH_TOKEN and is required for the endpoints marked with agentAuth security definition in assisted-service swagger.yaml.
	// The name PULL_SECRET_TOKEN is used in
	// assisted-installer-agent, which is responsible for authenticating API requests related to agents.
	// Historically, PULL_SECRET_TOKEN was used solely to store the pull secrets.
	// However, as the authentication mechanisms have evolved, PULL_SECRET_TOKEN now
	// stores a JWT (JSON Web Token) in the context of local authentication.
	// Consequently, PULL_SECRET_TOKEN must be set with the value of AGENT_AUTH_TOKEN to maintain compatibility
	// and ensure successful authentication.
	// In the absence of PULL_SECRET_TOKEN, the cluster installation will wait forever.

	rendezvousHostEnvTemplate := fmt.Sprintf(`#{{ $isIPv6 := false }}{{ $host := .RendezvousIP }}{{ range ( len .RendezvousIP ) }}{{if eq ( index ( slice $host . ) 0 ) ':'}}{{ $isIPv6 = true }}{{ end }}{{ end }}
NODE_ZERO_IP={{.RendezvousIP}}
SERVICE_BASE_URL=%s
IMAGE_SERVICE_BASE_URL=%s
PULL_SECRET_TOKEN=%s
USER_AUTH_TOKEN=%s
WORKFLOW_TYPE=%s
AIUI_APP_API_URL=%s
AIUI_URL=%s
`, serviceBaseURL, imageServiceBaseURL, data.AgentAuthToken, data.UserAuthToken, workflowType, serviceBaseURL, uiBaseURL)

	return rendezvousHostEnvTemplate
}

func getRendezvousHostEnvFromTemplate(hostEnvTemplate, nodeZeroIP string) (string, error) {
	tmpl, err := template.New("rendezvous-host.env").Parse(hostEnvTemplate)
	if err != nil {
		return "", err
	}
	buf := &bytes.Buffer{}
	if err := tmpl.Execute(buf, struct{ RendezvousIP string }{nodeZeroIP}); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func getRendezvousHostEnv(data *agentTemplateData, nodeZeroIP string, workflowType workflow.AgentWorkflowType) string {
	env, err := getRendezvousHostEnvFromTemplate(
		getRendezvousHostEnvTemplate(data, workflowType),
		nodeZeroIP)
	if err != nil {
		panic(err)
	}
	return env
}

func getAddNodesEnv(clusterInfo joiner.ClusterInfo, authTokenExpiry string) string {
	return fmt.Sprintf(`CLUSTER_ID=%s
CLUSTER_NAME=%s
CLUSTER_API_VIP_DNS_NAME=%s
AUTH_TOKEN_EXPIRY=%s
`, clusterInfo.ClusterID, clusterInfo.ClusterName, clusterInfo.APIDNSName, authTokenExpiry)
}

// disabledHostValidationsForWorkflow returns assisted-service host validations to
// disable for the given agent workflow. For add-nodes, apps DNS validation is
// skipped because it uses the install-time baseDomain and fails when the live
// ingress domain was changed post-install. Day-1 installs leave this empty.
func disabledHostValidationsForWorkflow(workflowType workflow.AgentWorkflowType) string {
	if workflowType == workflow.AgentWorkflowTypeAddNodes {
		return "apps-domain-name-resolved-correctly"
	}
	return ""
}

func addStaticNetworkConfig(config *igntypes.Config, staticNetworkConfig []*models.HostStaticNetworkConfig) (err error) {
	if len(staticNetworkConfig) == 0 {
		return nil
	}

	// Get the static network configuration from nmstate and generate NetworkManager ignition files
	filesList, err := manifests.GetNMIgnitionFiles(staticNetworkConfig)
	if err != nil {
		return err
	}

	for i := range filesList {
		nmFilePath := path.Join(nmConnectionsPath, filesList[i].FilePath)
		nmStateIgnFile := ignition.FileFromBytes(nmFilePath, "root", 0600, []byte(filesList[i].FileContents))
		config.Storage.Files = append(config.Storage.Files, nmStateIgnFile)
	}

	nmStateScriptFilePath := "/usr/local/bin/pre-network-manager-config.sh"
	// A local version of the assisted-service internal script is currently used
	nmStateScript := ignition.FileFromBytes(nmStateScriptFilePath, "root", 0755, []byte(manifests.PreNetworkConfigScript))
	config.Storage.Files = append(config.Storage.Files, nmStateScript)

	return nil
}

// addAgentServiceCAFiles writes the agent-service CA cert and key into the
// ignition. The cert is renamed to agentServiceCACertFilename so its full
// path matches assisted-service's fixed destination for the CA on every
// installed node; see the comment on agentServiceCADir.
func addAgentServiceCAFiles(config *igntypes.Config, agentServiceCA *tls.AgentServiceCASignerCertKey) {
	for _, d := range agentServiceCA.Files() {
		name := filepath.Base(d.Filename)
		if filepath.Ext(name) == ".crt" {
			name = agentServiceCACertFilename
		}
		f := ignition.FileFromBytes(path.Join(agentServiceCADir, name), "root", 0600, d.Data)
		config.Storage.Files = append(config.Storage.Files, f)
	}
}

func addTLSData(config *igntypes.Config, dependencies asset.Parents) error {
	certKeys := []asset.Asset{
		&tls.KubeAPIServerLBSignerCertKey{},
		&tls.KubeAPIServerLocalhostSignerCertKey{},
		&tls.KubeAPIServerServiceNetworkSignerCertKey{},
		&tls.AdminKubeConfigSignerCertKey{},
	}
	agentServiceCA := &tls.AgentServiceCASignerCertKey{}
	signerKeyParams := &tls.SignerKeyParams{}
	dependencies.Get(append(certKeys, agentServiceCA, signerKeyParams)...)

	for _, ck := range certKeys {
		for _, d := range ck.(asset.WritableAsset).Files() {
			f := ignition.FileFromBytes(path.Join("/opt/agent", d.Filename), "root", 0600, d.Data)
			config.Storage.Files = append(config.Storage.Files, f)
		}
	}
	addAgentServiceCAFiles(config, agentServiceCA)

	pkiJSON, err := json.Marshal(signerKeyParams.KeyConfig())
	if err != nil {
		return err
	}
	config.Storage.Files = append(config.Storage.Files,
		ignition.FileFromBytes("/opt/agent/pki-config.json", "root", 0644, pkiJSON))

	pwd := &password.KubeadminPassword{}
	dependencies.Get(pwd)
	config.Storage.Files = append(config.Storage.Files,
		ignition.FileFromBytes("/opt/agent/tls/kubeadmin-password.hash", "root", 0600, pwd.PasswordHash))
	return nil
}

func addMirrorData(config *igntypes.Config, registriesConfig *mirror.RegistriesConf, registryCABundle *mirror.CaBundle) {

	// This is required for assisted-service to build the ICSP for openshift-install
	if registriesConfig.File != nil {
		registriesFile := ignition.FileFromBytes(registriesConfPath,
			"root", 0644, registriesConfig.File.Data)
		config.Storage.Files = append(config.Storage.Files, registriesFile)
	}

	// This is required for the agent to run the podman commands to the mirror
	if registryCABundle.File != nil && len(registryCABundle.File.Data) > 0 {
		caFile := ignition.FileFromBytes(registryCABundlePath,
			"root", 0600, registryCABundle.File.Data)
		config.Storage.Files = append(config.Storage.Files, caFile)
	}
}

func defineCABundleMount(registriesConfig *mirror.RegistriesConf, registryCABundle *mirror.CaBundle) string {
	// By default, the current host CA bundle is used (it will also contain eventually a user CA bundle, if
	// defined in the AdditionalTrustBundle field of install-config.yaml).
	hostSourceCABundle := "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem"

	// If mirror registry is configured and the user provided a bundle, then let's mount just the user one.
	if len(registriesConfig.MirrorConfig) > 0 && registryCABundle.File != nil && len(registryCABundle.File.Data) > 0 {
		hostSourceCABundle = registryCABundlePath
	}

	return fmt.Sprintf("-v %s:/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem:z", hostSourceCABundle)
}

// Creates a file named with a host's MAC address. The desired hostname
// is the file's content. The files are read by a systemd service that
// sets the hostname using "hostnamectl set-hostname" when the ISO boots.
func addMacAddressToHostnameMappings(
	config *igntypes.Config,
	agentHostsAsset *agentconfig.AgentHosts) {
	if len(agentHostsAsset.Hosts) == 0 {
		return
	}
	for _, host := range agentHostsAsset.Hosts {
		if host.Hostname != "" {
			file := ignition.FileFromBytes(path.Join(hostnamesPath,
				strings.ToLower(filepath.Base(host.Interfaces[0].MacAddress))),
				"root", 0600, []byte(host.Hostname))
			config.Storage.Files = append(config.Storage.Files, file)
		}
	}
}

func addHostConfig(config *igntypes.Config, agentHosts *agentconfig.AgentHosts) error {
	confs, err := agentHosts.HostConfigFiles()
	if err != nil {
		return err
	}

	for pathName, content := range confs {
		hostConfigFile := ignition.FileFromBytes(path.Join("/etc/assisted/hostconfig", pathName), "root", 0644, content)
		config.Storage.Files = append(config.Storage.Files, hostConfigFile)
	}
	return nil
}

// addFencingCredentialsByHostname adds hostname-keyed fencing credentials to the ignition config
// at /etc/assisted/hostconfig/fencing-credentials.yaml. MAC-keyed credentials are handled
// separately through AgentHosts.HostConfigFiles() and addHostConfig().
func addFencingCredentialsByHostname(config *igntypes.Config, fencingCredentials *agentconfig.FencingCredentials) error {
	if fencingCredentials == nil || fencingCredentials.Config == nil || len(fencingCredentials.Config.Credentials) == 0 {
		return nil
	}

	var hostnameCredentials []*types.Credential
	for _, cred := range fencingCredentials.Config.Credentials {
		if cred.HostName != "" {
			hostnameCredentials = append(hostnameCredentials, cred)
		}
	}

	if len(hostnameCredentials) == 0 {
		return nil
	}

	cfg := &agentconfig.FencingCredentialsConfig{Credentials: hostnameCredentials}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return errors.Wrap(err, "failed to marshal hostname fencing credentials")
	}
	config.Storage.Files = append(config.Storage.Files, ignition.FileFromBytes(
		path.Join("/etc/assisted/hostconfig", "fencing-credentials.yaml"),
		"root", 0644, data,
	))
	return nil
}

func addDay2ClusterConfigFiles(config *igntypes.Config, clusterInfo joiner.ClusterInfo, importClusterConfig joiner.ImportClusterConfig) error {
	// Create cluster config folder.
	user := "root"
	mode := 0644
	config.Storage.Directories = append(config.Storage.Directories, igntypes.Directory{
		Node: igntypes.Node{
			Path: clusterConfigPath,
			User: igntypes.NodeUser{
				Name: &user,
			},
			Overwrite: util.BoolToPtr(true),
		},
		DirectoryEmbedded1: igntypes.DirectoryEmbedded1{
			Mode: &mode,
		},
	})

	day2Files := []struct {
		name    string
		rawData interface{}
	}{
		{
			name:    "worker-ignition-endpoint.json",
			rawData: clusterInfo.IgnitionEndpointWorker,
		},
		{
			name:    joiner.ImportClusterConfigFilename,
			rawData: importClusterConfig.Config,
		},
	}
	for _, f := range day2Files {
		if f.rawData == nil {
			continue
		}
		data, err := json.MarshalIndent(f.rawData, "", "  ")
		if err != nil {
			return err
		}
		ignFile := ignition.FileFromBytes(path.Join(clusterConfigPath, f.name), user, mode, data)
		config.Storage.Files = append(config.Storage.Files, ignFile)
	}

	return nil
}

func addExtraManifests(config *igntypes.Config, extraManifests *manifests.ExtraManifests) error {

	user := "root"
	mode := 0644

	config.Storage.Directories = append(config.Storage.Directories, igntypes.Directory{
		Node: igntypes.Node{
			Path: extraManifestPath,
			User: igntypes.NodeUser{
				Name: &user,
			},
			Overwrite: util.BoolToPtr(true),
		},
		DirectoryEmbedded1: igntypes.DirectoryEmbedded1{
			Mode: &mode,
		},
	})

	for _, file := range extraManifests.FileList {

		type unstructured map[string]interface{}

		yamlList, err := manifests.GetMultipleYamls[unstructured](file.Data)
		if err != nil {
			return errors.Wrapf(err, "could not decode YAML for %s", file.Filename)
		}

		for n, manifest := range yamlList {
			m, err := yaml.Marshal(manifest)
			if err != nil {
				return err
			}

			base := filepath.Base(file.Filename)
			ext := filepath.Ext(file.Filename)
			baseWithoutExt := strings.TrimSuffix(base, ext)
			baseFileName := filepath.Join(extraManifestPath, baseWithoutExt)
			fileName := fmt.Sprintf("%s-%d%s", baseFileName, n, ext)

			extraFile := ignition.FileFromBytes(fileName, user, mode, m)
			config.Storage.Files = append(config.Storage.Files, extraFile)
		}
	}

	return nil
}

func getOSImagesInfo(ctx context.Context, cpuArch string, openshiftVersion string, osImageStream types.OSImageStream) (*models.OsImage, error) {
	osImage := &models.OsImage{
		CPUArchitecture: &cpuArch,
	}
	osImage.OpenshiftVersion = &openshiftVersion

	artifacts, err := rhcos.GetMetalArtifact(ctx, cpuArch, osImageStream)
	if err != nil {
		return nil, err
	}

	osImage.Version = &artifacts.Release

	isoFormat, ok := artifacts.Formats["iso"]
	if !ok {
		return nil, fmt.Errorf("failed to retrieve coreos ISO info for architecture %s", cpuArch)
	}
	osImage.URL = &isoFormat.Disk.Location

	return osImage, nil
}

// RetrieveRendezvousIP Returns the Rendezvous IP from either AgentConfig or NMStateConfig
func RetrieveRendezvousIP(agentConfig *agent.Config, hosts []agent.Host, nmStateConfigs []*v1beta1.NMStateConfig) (string, error) {
	var err error
	var rendezvousIP string

	if agentConfig != nil && agentConfig.RendezvousIP != "" {
		rendezvousIP = agentConfig.RendezvousIP
		logrus.Debug("RendezvousIP from the AgentConfig ", rendezvousIP)

	} else {
		rendezvousIP, err = manifests.GetNodeZeroIP(hosts, nmStateConfigs)
		if err != nil {
			return "", errors.Wrap(err, "missing rendezvousIP in agent-config, at least one host networkConfig, or at least one NMStateConfig manifest")
		}
		logrus.Debug("RendezvousIP from the NMStateConfig ", rendezvousIP)
	}

	// Convert IPv6 address to canonical to match host format for comparisons
	addr := net.ParseIP(rendezvousIP)
	if addr == nil {
		err = errors.New(fmt.Sprintf("invalid rendezvous IP: %s", rendezvousIP))
		return "", err
	}
	return addr.String(), err
}

func getPublicContainerRegistries(registriesConfig *mirror.RegistriesConf) string {

	if len(registriesConfig.MirrorConfig) > 0 {
		registries := []string{}
		for _, config := range registriesConfig.MirrorConfig {
			location := strings.SplitN(config.Location, "/", 2)[0]

			allRegs := fmt.Sprint(registries)
			if !strings.Contains(allRegs, location) {
				registries = append(registries, location)
			}
		}
		return strings.Join(registries, ",")
	}

	return "quay.io"
}

func addNTPSources(config *igntypes.Config, infraEnv *v1beta1.InfraEnv) error {
	if len(infraEnv.Spec.AdditionalNTPSources) == 0 {
		return nil
	}

	chronyConfTemplate := `{{ range . }}server {{ . }} iburst
{{ end }}makestep 1.0 3
rtcsync
logdir /var/log/chrony
`
	tmpl, err := template.New("chronyConf").Parse(chronyConfTemplate)
	if err != nil {
		return fmt.Errorf("error while parsing template for %s file: %w", chronyConfPath, err)
	}

	var sb strings.Builder
	err = tmpl.Execute(&sb, infraEnv.Spec.AdditionalNTPSources)
	if err != nil {
		return fmt.Errorf("error while generating %s file: %w", chronyConfPath, err)
	}

	config.Storage.Files = append(config.Storage.Files, ignition.FileFromString(chronyConfPath, "root", 0644, sb.String()))
	return nil
}
