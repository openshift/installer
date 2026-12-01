package vsphere

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/stream-metadata-go/stream"
	"github.com/hashicorp/go-version"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"github.com/vmware/govmomi/find"
	"github.com/vmware/govmomi/session"
	vapitags "github.com/vmware/govmomi/vapi/tags"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/mo"
	vim25types "github.com/vmware/govmomi/vim25/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/openshift/api/features"
	"github.com/openshift/installer/pkg/rhcos"
	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/vsphere"
	"github.com/openshift/installer/pkg/types/vsphere/validation"
)

//go:generate mockgen -source=./validation.go -destination=./mock/tagmanager_generated.go -package=mock

// TagManager defines an interface to an implementation of the AuthorizationManager to facilitate mocking.
type TagManager interface {
	ListCategories(ctx context.Context) ([]string, error)
	GetCategories(ctx context.Context) ([]vapitags.Category, error)
	GetCategory(ctx context.Context, id string) (*vapitags.Category, error)
	GetTagsForCategory(ctx context.Context, id string) ([]vapitags.Tag, error)
	GetAttachedTags(ctx context.Context, ref mo.Reference) ([]vapitags.Tag, error)
	GetAttachedTagsOnObjects(ctx context.Context, objectID []mo.Reference) ([]vapitags.AttachedTags, error)
}

var localLogger = logrus.New()

type validationContext struct {
	AuthManager AuthManager
	Finder      Finder
	Client      *vim25.Client
	TagManager  TagManager
	Username    string
	Component   credentialComponent
	// componentGroups holds the privilege matrix for the context's component
	// credentials when it differs from the legacy combined installer matrix in
	// permissions. It is set for machine-management credentials, whose matrix
	// is conditional on failure domain topology; a nil map falls back to the
	// legacy matrix.
	componentGroups map[permissionGroup]PermissionGroupDefinition
	// checkVMGroupReconfiguration reports whether the cluster reconfiguration
	// privilege is validated for HostGroup failure domains. It is only set for
	// component-scoped credentials with the feature gate enabled, so that
	// validation of existing global-credential install configs is unchanged.
	checkVMGroupReconfiguration bool
	regionTagCategoryID         string
	zoneTagCategoryID           string
	rhcosStream                 *stream.Stream
}

// permissionGroup returns the privilege matrix for group from the context's
// component matrix. found is false when the context is for a component that
// has no definition for group; callers must skip the check rather than fall
// back to the installer matrix, which would require privileges a
// least-privilege component account does not need.
func (c *validationContext) permissionGroup(group permissionGroup) (PermissionGroupDefinition, bool) {
	if definition, found := c.componentGroups[group]; found {
		return definition, true
	}
	if c.Component != "" {
		if definition, found := componentPermissionGroup(c.Component, group); found {
			return definition, true
		}
		return PermissionGroupDefinition{}, false
	}
	return permissions[group], true
}

// Validate executes platform-specific validation.
func Validate(ic *types.InstallConfig) error {
	if ic.Platform.VSphere == nil {
		return errors.New(field.Required(field.NewPath("platform", "vsphere"), "vSphere validation requires a vSphere platform configuration").Error())
	}
	return validation.ValidatePlatform(ic.Platform.VSphere, false, field.NewPath("platform").Child("vsphere"), ic).ToAggregate()
}

func getVCenterClient(failureDomain vsphere.FailureDomain, ic *types.InstallConfig) (*validationContext, ClientLogout, error) {
	server := failureDomain.Server
	ctx := context.TODO()
	for _, vcenter := range ic.VSphere.VCenters {
		if vcenter.Server == server {
			credentials, err := ic.VSphere.InstallerCredentialsForVCenter(vcenter.Server)
			if err != nil {
				return nil, nil, err
			}
			vim25Client, vim25RestClient, cleanup, err := CreateVSphereClients(ctx,
				vcenter.Server,
				credentials.User,
				credentials.Password)

			if err != nil {
				return nil, nil, err
			}

			component, componentGroups, checkReconfiguration := mainComponentValidation(ic, vcenter.Server)
			validationCtx := validationContext{
				TagManager:  vapitags.NewManager(vim25RestClient),
				AuthManager: newAuthManager(vim25Client),
				Finder:      find.NewFinder(vim25Client),
				Client:      vim25Client,
				// Component-scoped installations validate the installer account
				// when configured; configurations without one (UPI) fall back
				// to the machine management account. Global credentials keep
				// the legacy installer matrix.
				Component:                   component,
				componentGroups:             componentGroups,
				checkVMGroupReconfiguration: checkReconfiguration,
			}
			return &validationCtx, cleanup, err
		}
	}
	return nil, nil, fmt.Errorf("vcenter %s not defined in vcenters", server)
}

// hostGroupTopologyUsed returns true when any failure domain served by server
// uses HostGroup zoning, which requires VM-group reconfiguration privileges on
// the compute cluster.
func hostGroupTopologyUsed(failureDomains []vsphere.FailureDomain, server string) bool {
	for _, failureDomain := range failureDomains {
		if failureDomain.Server == server && failureDomain.ZoneType == vsphere.HostGroupFailureDomain {
			return true
		}
	}
	return false
}

// machineManagementValidation returns the privilege matrix used to validate
// the credentials for machine management against server, and whether the
// cluster reconfiguration privilege must be checked for HostGroup failure
// domains. HostGroup failure domains require Host.Inventory.EditCluster
// because the installer and CAPV reconfigure cluster VM groups, but the
// requirement is enforced only for component-scoped credentials with the
// feature gate enabled: global-credential install configs keep the legacy
// behavior, including when they enable the gate for another feature.
func machineManagementValidation(ic *types.InstallConfig, server string) (map[permissionGroup]PermissionGroupDefinition, bool) {
	hostGroupTopology := ic.VSphere.CredentialType == vsphere.CredentialTypeComponentScoped &&
		hostGroupTopologyUsed(ic.VSphere.FailureDomains, server) &&
		ic.Enabled(features.FeatureGateVSpherePerComponentScopedCreds)
	return machineManagementPermissions(hostGroupTopology), hostGroupTopology
}

// installerValidation returns the installer privilege matrix for server and
// whether the cluster reconfiguration privilege must be checked for HostGroup
// failure domains.
func installerValidation(ic *types.InstallConfig, server string) (map[permissionGroup]PermissionGroupDefinition, bool) {
	hostGroupTopology := hostGroupTopologyUsed(ic.VSphere.FailureDomains, server) &&
		ic.Enabled(features.FeatureGateVSpherePerComponentScopedCreds)
	return installerPermissions(hostGroupTopology), hostGroupTopology
}

// installerConfigured reports whether server has an installer credential.
func installerConfigured(platform *vsphere.Platform, server string) bool {
	for i := range platform.VCenters {
		if platform.VCenters[i].Server == server {
			return platform.VCenters[i].ComponentCredentials != nil &&
				platform.VCenters[i].ComponentCredentials.Installer != nil
		}
	}
	return false
}

// mainComponentValidation returns the credential component and privilege matrix
// for the installer's main per-server session. Global credentials keep the
// legacy matrix. Component-scoped installations use the installer account when
// configured and fall back to machine management otherwise (UPI).
func mainComponentValidation(ic *types.InstallConfig, server string) (credentialComponent, map[permissionGroup]PermissionGroupDefinition, bool) {
	if ic.VSphere.CredentialType != vsphere.CredentialTypeComponentScoped {
		return "", nil, false
	}
	if installerConfigured(ic.VSphere, server) {
		groups, checkReconfiguration := installerValidation(ic, server)
		return componentInstaller, groups, checkReconfiguration
	}
	groups, checkReconfiguration := machineManagementValidation(ic, server)
	return componentMachineManagement, groups, checkReconfiguration
}

func getComponentVCenterClient(failureDomain vsphere.FailureDomain, ic *types.InstallConfig, component credentialComponent) (*validationContext, ClientLogout, error) {
	for _, vcenter := range ic.VSphere.VCenters {
		if vcenter.Server != failureDomain.Server {
			continue
		}
		if vcenter.ComponentCredentials == nil {
			return nil, nil, fmt.Errorf("vcenter %s is missing componentCredentials", vcenter.Server)
		}

		var credentials vsphere.Credential
		switch component {
		case componentMachineManagement:
			credentials = vcenter.ComponentCredentials.MachineManagement
		case componentMachineConfigOperator:
			credentials = vcenter.ComponentCredentials.MachineConfigOperator
		case componentStorage:
			credentials = vcenter.ComponentCredentials.Storage
		case componentCloudControllerManager:
			credentials = vcenter.ComponentCredentials.CloudControllerManager
		case componentVSphereProblemDetector:
			credentials = vcenter.ComponentCredentials.VSphereProblemDetector
		default:
			return nil, nil, fmt.Errorf("unsupported component credential %q", component)
		}

		client, restClient, cleanup, err := CreateVSphereClients(context.TODO(), vcenter.Server, credentials.User, credentials.Password)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to connect %s credentials to vcenter %s: %w", component, vcenter.Server, err)
		}
		user, err := session.NewManager(client).UserSession(context.TODO())
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		validationCtx := &validationContext{
			AuthManager: newAuthManager(client),
			Client:      client,
			Component:   component,
			Username:    user.UserName,
			TagManager:  vapitags.NewManager(restClient),
		}
		if component == componentMachineManagement {
			validationCtx.componentGroups, validationCtx.checkVMGroupReconfiguration = machineManagementValidation(ic, vcenter.Server)
		}
		return validationCtx, cleanup, nil
	}
	return nil, nil, fmt.Errorf("vcenter %s not defined in vcenters", failureDomain.Server)
}

// ValidateForProvisioning performs platform validation specifically
// for multi-zone installer-provisioned infrastructure. In this case,
// self-hosted networking is a requirement when the installer creates
// infrastructure for vSphere clusters.
func ValidateForProvisioning(ic *types.InstallConfig) error {
	if ic.VSphere.CredentialType == vsphere.CredentialTypeComponentScoped && !ic.Enabled(features.FeatureGateVSpherePerComponentScopedCreds) {
		return fmt.Errorf("vSphere component-scoped credentials require the %s feature gate", features.FeatureGateVSpherePerComponentScopedCreds)
	}
	allErrs := field.ErrorList{}

	// Installer-provisioned infrastructure requires the installer credential.
	// User-provisioned infrastructure does not run this check, so it can omit
	// the installer account and fall back to machine management.
	if ic.VSphere.CredentialType == vsphere.CredentialTypeComponentScoped {
		installerErrs := field.ErrorList{}
		vcentersPath := field.NewPath("platform", "vsphere", "vcenters")
		for i := range ic.VSphere.VCenters {
			componentCredentials := ic.VSphere.VCenters[i].ComponentCredentials
			if componentCredentials == nil || componentCredentials.Installer == nil ||
				componentCredentials.Installer.User == "" || componentCredentials.Installer.Password == "" {
				installerErrs = append(installerErrs, field.Required(
					vcentersPath.Index(i).Child("componentCredentials", "installer"),
					"must specify installer credentials for installer-provisioned infrastructure"))
			}
		}
		if len(installerErrs) > 0 {
			return installerErrs.ToAggregate()
		}
	}

	// If APIVIPs and IngressVIPs is equal to zero
	// then don't validate the VIPs.
	// Instead, ensure there is a configured
	// DNS record for api and test if the load
	// balancer is configured.

	// The VIP parameters within the Infrastructure status object
	// will be empty. This will cause MCO to not deploy
	// the static pods: haproxy, keepalived and coredns.
	// This will allow the use of an external load balancer
	// and RHCOS nodes to be on multiple L2 segments.
	if len(ic.Platform.VSphere.APIVIPs) == 0 && len(ic.Platform.VSphere.IngressVIPs) == 0 {
		allErrs = append(allErrs, ensureDNS(ic, field.NewPath("platform"), nil)...)
		ensureLoadBalancer(ic)
	}

	var clients = make(map[string]*validationContext, 0)

	checkTags := false
	if len(ic.VSphere.FailureDomains) > 1 {
		checkTags = true
	}

	for i, failureDomain := range ic.VSphere.FailureDomains {
		if _, exists := clients[failureDomain.Server]; !exists {
			validationCtx, cleanup, err := getVCenterClient(failureDomain, ic)
			if err != nil {
				return err
			}
			defer cleanup()

			err = getRhcosStream(validationCtx, ic.OSImageStream)
			if err != nil {
				return err
			}

			allErrs = append(allErrs, validateVCenterVersion(validationCtx, field.NewPath("platform").Child("vsphere").Child("vcenters"))...)
			clients[failureDomain.Server] = validationCtx
		}

		validationCtx := clients[failureDomain.Server]
		allErrs = append(allErrs, validateFailureDomain(validationCtx, &ic.VSphere.FailureDomains[i], checkTags)...)
	}

	// Component-scoped credentials require the feature gate; the early return
	// above guarantees the gate is enabled for any config reaching this point.
	// Component clients and their privilege matrices are per (server,
	// component), so reuse one client per pair rather than opening a session
	// for every failure domain and holding them all until this function
	// returns.
	if ic.VSphere.CredentialType == vsphere.CredentialTypeComponentScoped {
		type componentClientKey struct {
			server    string
			component credentialComponent
		}
		componentClients := make(map[componentClientKey]*validationContext)
		for _, failureDomain := range ic.VSphere.FailureDomains {
			machineContext := clients[failureDomain.Server]
			for _, component := range []credentialComponent{
				componentMachineManagement,
				componentMachineConfigOperator,
				componentStorage,
				componentCloudControllerManager,
				componentVSphereProblemDetector,
			} {
				key := componentClientKey{server: failureDomain.Server, component: component}
				componentContext, exists := componentClients[key]
				if !exists {
					var cleanup ClientLogout
					var err error
					componentContext, cleanup, err = getComponentVCenterClient(failureDomain, ic, component)
					if err != nil {
						return err
					}
					defer cleanup()
					componentContext.Finder = machineContext.Finder
					componentClients[key] = componentContext
				}
				allErrs = append(allErrs, validateComponentPrivileges(componentContext, &failureDomain)...)
			}
		}
	}
	return allErrs.ToAggregate()
}

func validateFailureDomain(validationCtx *validationContext, failureDomain *vsphere.FailureDomain, checkTags bool) field.ErrorList {
	allErrs := field.ErrorList{}
	checkDatacenterPrivileges := true
	checkComputeClusterPrivileges := true

	resourcePool := fmt.Sprintf("%s/Resources", failureDomain.Topology.ComputeCluster)
	if len(failureDomain.Topology.ResourcePool) != 0 {
		resourcePool = failureDomain.Topology.ResourcePool
		checkComputeClusterPrivileges = false
	}

	vsphereField := field.NewPath("platform").Child("vsphere")
	failureDomainField := vsphereField.Child("failureDomains")
	topologyField := failureDomainField.Child("topology")

	if checkTags {
		regionTagCategoryID, zoneTagCategoryID, err := validateTagCategories(validationCtx)
		if err != nil {
			allErrs = append(allErrs, field.InternalError(vsphereField, err))
		}

		validationCtx.regionTagCategoryID = regionTagCategoryID
		validationCtx.zoneTagCategoryID = zoneTagCategoryID
		if failureDomain.ZoneType == vsphere.HostGroupFailureDomain {
			allErrs = append(allErrs, validateTagAttachments(validationCtx, clusterComputeResource, failureDomain.Topology.ComputeCluster, region, failureDomain.Zone, topologyField.Child("computeCluster"))...)
			allErrs = append(allErrs, validateTagAttachments(validationCtx, hostSystem, failureDomain.Topology.ComputeCluster, zone, failureDomain.Zone, topologyField.Child("hostGroup"))...)
		} else {
			allErrs = append(allErrs, validateTagAttachments(validationCtx, datacenter, failureDomain.Topology.Datacenter, region, failureDomain.Zone, topologyField.Child("datacenter"))...)
			allErrs = append(allErrs, validateTagAttachments(validationCtx, clusterComputeResource, failureDomain.Topology.ComputeCluster, zone, failureDomain.Zone, topologyField.Child("computeCluster"))...)
		}
	}

	allErrs = append(allErrs, resourcePoolExists(validationCtx, resourcePool, topologyField.Child("resourcePool"))...)

	if len(failureDomain.Topology.Folder) > 0 {
		allErrs = append(allErrs, folderExists(validationCtx, failureDomain.Topology.Folder, topologyField.Child("folder"))...)
		checkDatacenterPrivileges = false
	}

	if failureDomain.ZoneType == vsphere.HostGroupFailureDomain {
		allErrs = append(allErrs, validateHostGroups(validationCtx, failureDomain.Topology.ComputeCluster, failureDomain.Topology.HostGroup, topologyField.Child("hostGroup"))...)
		// A custom resource pool moves the VM placement privilege checks to
		// the pool, but HostGroup failure domains still reconfigure the
		// compute cluster to create VM groups, so the reconfiguration
		// privilege must be checked on the cluster as well. The check only
		// runs when the component-scoped credentials feature gate is enabled
		// (see machineManagementValidation), keeping validation of existing
		// global-credential install configs unchanged.
		if !checkComputeClusterPrivileges && validationCtx.checkVMGroupReconfiguration {
			allErrs = append(allErrs, validateClusterReconfigurationPrivileges(validationCtx, failureDomain.Topology.ComputeCluster, topologyField.Child("computeCluster"))...)
		}
	}

	allErrs = append(allErrs, validateESXiVersion(validationCtx, failureDomain.Topology.ComputeCluster, vsphereField, topologyField.Child("computeCluster"))...)
	allErrs = append(allErrs, validateVcenterPrivileges(validationCtx, topologyField.Child("server"))...)
	allErrs = append(allErrs, computeClusterExists(validationCtx, failureDomain.Topology.ComputeCluster, topologyField.Child("computeCluster"), checkComputeClusterPrivileges, checkTags)...)
	allErrs = append(allErrs, datacenterExists(validationCtx, failureDomain.Topology.Datacenter, topologyField.Child("datacenter"), checkDatacenterPrivileges)...)
	allErrs = append(allErrs, datastoreExists(validationCtx, failureDomain.Topology.Datacenter, failureDomain.Topology.Datastore, topologyField.Child("datastore"))...)

	if failureDomain.Topology.Template != "" {
		allErrs = append(allErrs, validateTemplate(validationCtx, failureDomain.Topology.Template, topologyField.Child("template"))...)
	}

	for _, network := range failureDomain.Topology.Networks {
		allErrs = append(allErrs, validateNetwork(validationCtx, failureDomain.Topology.Datacenter, failureDomain.Topology.ComputeCluster, network, topologyField)...)
	}

	return allErrs
}

func validateComponentPrivileges(validationCtx *validationContext, failureDomain *vsphere.FailureDomain) field.ErrorList {
	allErrs := field.ErrorList{}
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()
	path := field.NewPath("platform", "vsphere", "failureDomains", failureDomain.Name)

	check := func(ref vim25types.ManagedObjectReference, group permissionGroup, objectPath *field.Path) {
		definition, found := validationCtx.permissionGroup(group)
		if !found {
			return
		}
		if err := comparePrivileges(ctx, validationCtx, ref, definition); err != nil {
			allErrs = append(allErrs, field.InternalError(objectPath, errors.Wrapf(err, "%s credentials", validationCtx.Component)))
		}
	}

	rootFolder, err := validationCtx.Finder.Folder(ctx, "/")
	if err != nil {
		return append(allErrs, field.InternalError(path.Child("topology", "server"), err))
	}
	check(rootFolder.Reference(), permissionVcenter, path.Child("topology", "server"))

	datacenter, err := validationCtx.Finder.Datacenter(ctx, failureDomain.Topology.Datacenter)
	if err != nil {
		return append(allErrs, field.InternalError(path.Child("topology", "datacenter"), err))
	}
	// A pre-existing folder moves the placement privileges to the folder; the
	// data center only needs its own role when the installer creates the folder.
	if failureDomain.Topology.Folder != "" {
		folder, err := validationCtx.Finder.Folder(ctx, failureDomain.Topology.Folder)
		if err != nil {
			return append(allErrs, field.InternalError(path.Child("topology", "folder"), err))
		}
		check(folder.Reference(), permissionFolder, path.Child("topology", "folder"))
	} else {
		check(datacenter.Reference(), permissionDatacenter, path.Child("topology", "datacenter"))
	}

	datastores, err := validationCtx.Finder.DatastoreList(ctx, fmt.Sprintf("%s/datastore/...", datacenter.InventoryPath))
	if err != nil {
		return append(allErrs, field.InternalError(path.Child("topology", "datastore"), err))
	}
	for _, datastore := range datastores {
		if datastore.InventoryPath == failureDomain.Topology.Datastore || datastore.Name() == failureDomain.Topology.Datastore {
			check(datastore.Reference(), permissionDatastore, path.Child("topology", "datastore"))
			break
		}
	}

	if failureDomain.Topology.ComputeCluster != "" {
		cluster, err := validationCtx.Finder.ClusterComputeResource(ctx, failureDomain.Topology.ComputeCluster)
		if err != nil {
			return append(allErrs, field.InternalError(path.Child("topology", "computeCluster"), err))
		}
		// A custom resource pool moves the placement privileges to the pool, but
		// HostGroup failure domains still reconfigure the cluster to manage VM
		// groups.
		if failureDomain.Topology.ResourcePool == "" {
			check(cluster.Reference(), permissionCluster, path.Child("topology", "computeCluster"))
		} else if failureDomain.ZoneType == vsphere.HostGroupFailureDomain && validationCtx.checkVMGroupReconfiguration {
			allErrs = append(allErrs, validateClusterReconfigurationPrivileges(validationCtx, failureDomain.Topology.ComputeCluster, path.Child("topology", "computeCluster"))...)
		}
	}
	if failureDomain.Topology.ResourcePool != "" {
		resourcePool, err := validationCtx.Finder.ResourcePool(ctx, failureDomain.Topology.ResourcePool)
		if err != nil {
			return append(allErrs, field.InternalError(path.Child("topology", "resourcePool"), err))
		}
		check(resourcePool.Reference(), permissionResourcePool, path.Child("topology", "resourcePool"))
	}
	if _, found := validationCtx.permissionGroup(permissionPortgroup); found {
		for _, network := range failureDomain.Topology.Networks {
			allErrs = append(allErrs, validateNetwork(validationCtx, failureDomain.Topology.Datacenter, failureDomain.Topology.ComputeCluster, network, path.Child("topology", "networks"))...)
		}
	}
	return allErrs
}

// vmGroupReconfigurationPrivileges are required on the compute cluster of
// HostGroup failure domains: the installer and CAPV create and update cluster
// VM groups by reconfiguring the cluster, even when VM placement uses a custom
// resource pool whose privileges are checked separately.
var vmGroupReconfigurationPrivileges = PermissionGroupDefinition{
	Permissions: []string{"Host.Inventory.EditCluster"},
	Description: "vSphere vCenter Cluster VM group reconfiguration",
}

// validateClusterReconfigurationPrivileges checks that the compute cluster can
// be reconfigured to create VM groups for HostGroup failure domains.
func validateClusterReconfigurationPrivileges(validationCtx *validationContext, computeCluster string, fldPath *field.Path) field.ErrorList {
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	computeClusterMo, err := validationCtx.Finder.ClusterComputeResource(ctx, computeCluster)
	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, computeCluster, err.Error())}
	}
	if err := comparePrivileges(ctx, validationCtx, computeClusterMo.Reference(), vmGroupReconfigurationPrivileges); err != nil {
		return field.ErrorList{field.InternalError(fldPath, err)}
	}
	return field.ErrorList{}
}

func validateHostGroups(validationCtx *validationContext, cluster, hostGroup string, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	ccr, err := validationCtx.Finder.ClusterComputeResource(ctx, cluster)
	if err != nil {
		allErrs = append(allErrs, field.InternalError(fldPath, err))
	}

	configInfoEx, err := ccr.Configuration(ctx)
	if err != nil {
		allErrs = append(allErrs, field.InternalError(fldPath, err))
	}

	for _, g := range configInfoEx.Group {
		if hg, ok := g.(*vim25types.ClusterHostGroup); ok {
			if hg.Name == hostGroup {
				return nil
			}
		}
	}

	// this was originally missed
	// if we reach here there are no vm-host groups by the name specified
	// we need to add an error

	return append(allErrs, field.NotFound(fldPath, hostGroup))
}

/* Support Scenario Notes
 * <7 not supported - validation fail
 * <7.0.2 not supported because of CSI drivers - validation fail
 * >= 7.0.2 <8 - eol warning only - validation pass
 * >=8 - validation pass
 * https://knowledge.broadcom.com/external/article/326316/build-numbers-and-versions-of-vmware-vce.html
 * https://knowledge.broadcom.com/external/article/314608/correlating-vmware-cloud-foundation-vers.html
 */

const (
	eolVSphereVersion int = 7

	// csi driver requirement.
	minimumVCenterBuild    int = 17694817
	minimumEsxiBuildNumber int = 17630552

	supportedVSphereVersion int = 8

	// GA build of vCenter 8, there are no constraints with csi.
	supportedVCenterBuild    int = 20519528
	supportedEsxiBuildNumber int = 20513097

	vSphereCsiMinimumVersion string = "7.0.2"
)

func validateVCenterVersion(validationCtx *validationContext, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	// constraints
	// CSI version constraint
	csiConstraint, err := version.NewConstraint(fmt.Sprintf(">= %d, < %s", eolVSphereVersion, vSphereCsiMinimumVersion))
	if err != nil {
		allErrs = append(allErrs, field.InternalError(fldPath, err))
	}

	eolConstraints, err := version.NewConstraint(fmt.Sprintf(">= %d, < %d", eolVSphereVersion, supportedVSphereVersion))
	if err != nil {
		allErrs = append(allErrs, field.InternalError(fldPath, err))
	}

	// We support vSphere 8 and VVF/VCF 9
	supportedConstraints, err := version.NewConstraint(fmt.Sprintf(">= %d", supportedVSphereVersion))
	if err != nil {
		allErrs = append(allErrs, field.InternalError(fldPath, err))
	}

	vCenterVersion, err := version.NewVersion(validationCtx.Client.ServiceContent.About.Version)
	if err != nil {
		allErrs = append(allErrs, field.InternalError(fldPath, err))
	}

	// Current vCenter Build number
	build, err := strconv.Atoi(validationCtx.Client.ServiceContent.About.Build)
	if err != nil {
		allErrs = append(allErrs, field.InternalError(fldPath, err))
	}

	detail := fmt.Sprintf("The vSphere storage driver requires a minimum of vSphere 7 Update 2. Current vCenter version: %s, build: %s",
		validationCtx.Client.ServiceContent.About.Version, validationCtx.Client.ServiceContent.About.Build)

	switch {
	// case: vCenter < 7.0.2
	case csiConstraint.Check(vCenterVersion):
		// case: < 7.0.2
		logrus.Warnf("VMware vSphere 7 is end of service as of 10/2/2025. Current vCenter version: %s, build: %d", vCenterVersion.String(), build)
		allErrs = append(allErrs, field.Required(fldPath, detail))
	case eolConstraints.Check(vCenterVersion):
		// case: >= 7.0.0 < 8.0.0
		// While vSphere 7 is EOL we can't block installs because a customer could
		// have an extended support and a support exception
		logrus.Warnf("VMware vSphere 7 is end of service as of 10/2/2025. Current vCenter version: %s, build: %d", vCenterVersion.String(), build)

		// Still running vSphere 7 but wrong build to use CSI driver
		if build < minimumVCenterBuild {
			allErrs = append(allErrs, field.Required(fldPath, detail))
		}
	case supportedConstraints.Check(vCenterVersion):
		// case: >= 8.0.0
		// This is currently set to the GA build number, all of vSphere 8 is supported
		if build < supportedVCenterBuild {
			allErrs = append(allErrs, field.Required(fldPath, detail))
		}
	default:
		// case: < 7.0.0
		detail = fmt.Sprintf("Unsupported version of vSphere. Current vCenter version: %s, build: %s",
			validationCtx.Client.ServiceContent.About.Version, validationCtx.Client.ServiceContent.About.Build)
		allErrs = append(allErrs, field.Required(fldPath, detail))
	}

	return allErrs
}

func validateESXiVersion(validationCtx *validationContext, clusterPath string, vSphereFldPath, computeClusterFldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	finder := validationCtx.Finder

	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	csiConstraint, err := version.NewConstraint(fmt.Sprintf(">= %d, < %s", eolVSphereVersion, vSphereCsiMinimumVersion))
	if err != nil {
		allErrs = append(allErrs, field.InternalError(vSphereFldPath, err))
	}

	eolConstraints, err := version.NewConstraint(fmt.Sprintf(">= %d, < %d", eolVSphereVersion, supportedVSphereVersion))
	if err != nil {
		allErrs = append(allErrs, field.InternalError(vSphereFldPath, err))
	}

	// We support vSphere 8 and VVF/VCF 9
	supportedConstraints, err := version.NewConstraint(fmt.Sprintf(">= %d", supportedVSphereVersion))
	if err != nil {
		allErrs = append(allErrs, field.InternalError(vSphereFldPath, err))
	}

	clusters, err := finder.ClusterComputeResourceList(ctx, clusterPath)

	if err != nil {
		var notFoundError *find.NotFoundError
		var defaultNotFoundError *find.DefaultNotFoundError

		/* These error types also exist, but it seems less likely to occur.
		var *find.MultipleFoundError
		var *find.DefaultMultipleFoundError
		*/
		switch {
		case errors.As(err, &notFoundError):
			return field.ErrorList{field.Invalid(computeClusterFldPath, clusterPath, notFoundError.Error())}
		case errors.As(err, &defaultNotFoundError):
			return field.ErrorList{field.Invalid(computeClusterFldPath, clusterPath, defaultNotFoundError.Error())}
		default:
			return append(allErrs, field.InternalError(vSphereFldPath, err))
		}
	}

	hosts, err := clusters[0].Hosts(context.TODO())
	if err != nil {
		err = errors.Wrapf(err, "unable to find hosts from cluster on path: %s", clusterPath)
		return append(allErrs, field.InternalError(vSphereFldPath, err))
	}

	for _, h := range hosts {
		var esxiHostVersion *version.Version
		var mh mo.HostSystem
		err := h.Properties(context.TODO(), h.Reference(), []string{"config.product", "runtime"}, &mh)
		if err != nil {
			return append(allErrs, field.InternalError(vSphereFldPath, err))
		}

		if mh.Runtime.InMaintenanceMode || mh.Runtime.ConnectionState == vim25types.HostSystemConnectionStateDisconnected || mh.Runtime.ConnectionState == vim25types.HostSystemConnectionStateNotResponding {
			continue
		}

		if mh.Config != nil {
			esxiHostVersion, err = version.NewVersion(mh.Config.Product.Version)
			if err != nil {
				return append(allErrs, field.InternalError(vSphereFldPath, err))
			}
		} else {
			return append(allErrs, field.InternalError(vSphereFldPath, errors.Errorf("vCenter is failing to retrieve config product version information for the ESXi host: %s", h.Name())))
		}

		detail := fmt.Sprintf("The vSphere storage driver requires a minimum of vSphere 7 Update 2. The ESXi host: %s is version: %s and build: %s",
			h.Name(), mh.Config.Product.Version, mh.Config.Product.Build)

		build, err := strconv.Atoi(mh.Config.Product.Build)
		if err != nil {
			return append(allErrs, field.InternalError(vSphereFldPath, err))
		}

		switch {
		// case: vCenter < 7.0.2
		case csiConstraint.Check(esxiHostVersion):
			// case: < 7.0.2
			logrus.Warnf("VMware vSphere 7 is end of service as of 10/2/2025. The ESXi host: %s is version: %s and build: %s",
				h.Name(), mh.Config.Product.Version, mh.Config.Product.Build)
			allErrs = append(allErrs, field.Required(vSphereFldPath, detail))
		case eolConstraints.Check(esxiHostVersion):
			logrus.Warnf("VMware vSphere 7 is end of service as of 10/2/2025. The ESXi host: %s is version: %s and build: %s",
				h.Name(), mh.Config.Product.Version, mh.Config.Product.Build)
			// Still running vSphere 7 but wrong build to use CSI driver
			if build < minimumEsxiBuildNumber {
				allErrs = append(allErrs, field.Required(vSphereFldPath, detail))
			}
		case supportedConstraints.Check(esxiHostVersion):
			// case: >= 8.0.0
			// This is currently set to the GA build number, all of vSphere 8 is supported
			if build < supportedEsxiBuildNumber {
				allErrs = append(allErrs, field.Required(vSphereFldPath, detail))
			}
		default:
			// case: < 7.0.0
			detail = fmt.Sprintf("Unsupported version of vSphere.  The ESXi host: %s is version: %s and build: %s",
				h.Name(), mh.Config.Product.Version, mh.Config.Product.Build)
			allErrs = append(allErrs, field.Required(vSphereFldPath, detail))
		}
	}
	return allErrs
}

func validateNetwork(validationCtx *validationContext, datacenterName string, clusterName string, networkName string, fldPath *field.Path) field.ErrorList {
	finder := validationCtx.Finder
	client := validationCtx.Client

	// It's not possible to validate a networkName if datacenterName or clusterName are empty strings
	if datacenterName == "" || clusterName == "" || networkName == "" {
		return field.ErrorList{}
	}
	datacenterPath := datacenterName
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	if !strings.HasPrefix(datacenterName, "/") && !strings.HasPrefix(datacenterName, "./") {
		datacenterPath = "./" + datacenterName
	}

	dataCenter, err := finder.Datacenter(ctx, datacenterPath)
	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, datacenterName, err.Error())}
	}
	// Remove any trailing backslash before getting networkMoID
	trimmedPath := strings.TrimPrefix(dataCenter.InventoryPath, "/")

	network, err := GetNetworkMo(ctx, client, finder, trimmedPath, clusterName, networkName)
	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, networkName, err.Error())}
	}
	permissionGroup, found := validationCtx.permissionGroup(permissionPortgroup)
	if !found {
		return field.ErrorList{}
	}
	err = comparePrivileges(ctx, validationCtx, network.Reference(), permissionGroup)
	if err != nil {
		return field.ErrorList{field.InternalError(fldPath, err)}
	}
	return field.ErrorList{}
}

// resourcePoolExists returns an error if a resourcePool is specified in the vSphere platform but a resourcePool with that name is not found in the datacenter.
func computeClusterExists(validationCtx *validationContext, computeCluster string, fldPath *field.Path, checkPrivileges, checkTagAttachment bool) field.ErrorList {
	if computeCluster == "" {
		return field.ErrorList{field.Required(fldPath, "must specify the cluster")}
	}

	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	computeClusterMo, err := validationCtx.Finder.ClusterComputeResource(ctx, computeCluster)
	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, computeCluster, err.Error())}
	}

	if checkPrivileges {
		permissionGroup, found := validationCtx.permissionGroup(permissionCluster)
		if !found {
			return field.ErrorList{}
		}
		err = comparePrivileges(ctx, validationCtx, computeClusterMo.Reference(), permissionGroup)

		if err != nil {
			return field.ErrorList{field.InternalError(fldPath, err)}
		}
	}

	return field.ErrorList{}
}

// resourcePoolExists returns an error if a resourcePool is specified in the vSphere platform but a resourcePool with that name is not found in the datacenter.
func resourcePoolExists(validationCtx *validationContext, resourcePool string, fldPath *field.Path) field.ErrorList {
	finder := validationCtx.Finder

	// If no resourcePool is specified, skip this check as the root resourcePool will be used.
	if resourcePool == "" {
		return field.ErrorList{}
	}

	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	resourcePoolMo, err := finder.ResourcePool(ctx, resourcePool)
	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, resourcePool, err.Error())}
	}
	permissionGroup, found := validationCtx.permissionGroup(permissionResourcePool)
	if !found {
		return field.ErrorList{}
	}
	err = comparePrivileges(ctx, validationCtx, resourcePoolMo.Reference(), permissionGroup)
	if err != nil {
		return field.ErrorList{field.InternalError(fldPath, err)}
	}

	return field.ErrorList{}
}

// datacenterExists returns an error if a datacenter is specified in the vSphere platform but a datacenter with that
// name is not found in the datacenter or the user does not hold adequate privileges for the datacenter.
func datacenterExists(validationCtx *validationContext, datacenterName string, fldPath *field.Path, checkPrivileges bool) field.ErrorList {
	finder := validationCtx.Finder

	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	dataCenter, err := finder.Datacenter(ctx, datacenterName)
	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, datacenterName, err.Error())}
	}
	if checkPrivileges {
		permissionGroup, found := validationCtx.permissionGroup(permissionDatacenter)
		if !found {
			return field.ErrorList{}
		}
		err = comparePrivileges(ctx, validationCtx, dataCenter.Reference(), permissionGroup)
		if err != nil {
			return field.ErrorList{field.InternalError(fldPath, err)}
		}
	}
	return field.ErrorList{}
}

// datastoreExists returns an error if a datastore is specified in the vSphere platform but a datastore with that
// name is not found in the datacenter or the user does not hold adequate privileges for the datastore.
func datastoreExists(validationCtx *validationContext, datacenterName string, datastoreName string, fldPath *field.Path) field.ErrorList {
	finder := validationCtx.Finder

	if datastoreName == "" {
		return field.ErrorList{field.Required(fldPath, "must specify the datastore")}
	}

	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()
	dataCenter, err := finder.Datacenter(ctx, datacenterName)
	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, datacenterName, errors.Wrapf(err, "unable to find datacenter %s", datacenterName).Error())}
	}

	datastorePath := fmt.Sprintf("%s/datastore/...", dataCenter.InventoryPath)
	datastores, err := finder.DatastoreList(ctx, datastorePath)
	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, datastoreName, err.Error())}
	}

	var datastoreMo *vim25types.ManagedObjectReference
	for _, datastore := range datastores {
		if datastore.InventoryPath == datastoreName || datastore.Name() == datastoreName {
			mo := datastore.Reference()
			datastoreMo = &mo
		}
	}

	if datastoreMo == nil {
		return field.ErrorList{field.Invalid(fldPath, datastoreName, fmt.Sprintf("could not find datastore %s", datastoreName))}
	}
	permissionGroup, found := validationCtx.permissionGroup(permissionDatastore)
	if !found {
		return field.ErrorList{}
	}
	err = comparePrivileges(ctx, validationCtx, datastoreMo.Reference(), permissionGroup)

	if err != nil {
		return field.ErrorList{field.InternalError(fldPath, err)}
	}
	return field.ErrorList{}
}

// validateVcenterPrivileges verifies the privileges associated with
func validateVcenterPrivileges(validationCtx *validationContext, fldPath *field.Path) field.ErrorList {
	finder := validationCtx.Finder
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()
	rootFolder, err := finder.Folder(ctx, "/")
	if err != nil {
		return field.ErrorList{field.InternalError(fldPath, err)}
	}
	permissionGroup, found := validationCtx.permissionGroup(permissionVcenter)
	if !found {
		return field.ErrorList{}
	}
	err = comparePrivileges(ctx, validationCtx, rootFolder.Reference(), permissionGroup)
	if err != nil {
		return field.ErrorList{field.InternalError(fldPath, err)}
	}
	return field.ErrorList{}
}

func ensureDNS(installConfig *types.InstallConfig, fldPath *field.Path, resolver *net.Resolver) field.ErrorList {
	var uris []string
	errList := field.ErrorList{}
	ctx, cancel := context.WithTimeout(context.TODO(), 30*time.Second)
	defer cancel()

	uris = append(uris, fmt.Sprintf("api.%s", installConfig.ClusterDomain()))
	uris = append(uris, fmt.Sprintf("api-int.%s", installConfig.ClusterDomain()))

	if resolver == nil {
		resolver = &net.Resolver{
			PreferGo: true,
		}
	}

	// DNS lookup uri
	for _, u := range uris {
		logrus.Debugf("Performing DNS Lookup: %s", u)
		_, err := resolver.LookupHost(ctx, u)
		// Append error if DNS entry does not exist
		if err != nil {
			errList = append(errList, field.Invalid(fldPath, u, err.Error()))
		}
	}

	return errList
}

func ensureLoadBalancer(installConfig *types.InstallConfig) {
	var lastErr error
	dialTimeout := time.Second
	tcpTimeout := time.Second * 10
	errorCount := 0
	apiURIPort := fmt.Sprintf("api.%s:%s", installConfig.ClusterDomain(), "6443")
	tcpContext, cancel := context.WithTimeout(context.TODO(), tcpTimeout)
	defer cancel()

	// If the load balancer is configured properly even
	// without members we should be available to make
	// a connection to port 6443. Check for 10 seconds
	// emit debug message every 2 failures. If unavailable
	// after timeout emit warning only.
	wait.Until(func() {
		conn, err := net.DialTimeout("tcp", apiURIPort, dialTimeout)
		if err == nil {
			conn.Close()
			cancel()
		} else {
			lastErr = err
			if errorCount == 2 {
				logrus.Debug("Still waiting for load balancer...")
				errorCount = 0
			} else {
				errorCount++
			}
		}
	}, 2*time.Second, tcpContext.Done())

	err := tcpContext.Err()
	if err != nil && !errors.Is(err, context.Canceled) {
		if lastErr != nil {
			localLogger.Warnf("Installation may fail, load balancer not available: %v", lastErr)
		}
	}
}

func validateTagCategories(validationCtx *validationContext) (string, string, error) {
	if validationCtx.TagManager == nil {
		return "", "", nil
	}
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	categories, err := validationCtx.TagManager.GetCategories(ctx)
	if err != nil {
		return "", "", err
	}

	regionTagCategoryID := ""
	zoneTagCategoryID := ""
	for _, category := range categories {
		switch category.Name {
		case vsphere.TagCategoryRegion:
			regionTagCategoryID = category.ID
		case vsphere.TagCategoryZone:
			zoneTagCategoryID = category.ID
		}
		if len(zoneTagCategoryID) > 0 && len(regionTagCategoryID) > 0 {
			break
		}
	}
	if len(zoneTagCategoryID) == 0 || len(regionTagCategoryID) == 0 {
		return "", "", errors.New("tag categories openshift-zone and openshift-region must be created")
	}
	return regionTagCategoryID, zoneTagCategoryID, nil
}

type vsphereObjectType string

const (
	datacenter             vsphereObjectType = "Datacenter"
	clusterComputeResource vsphereObjectType = "ClusterComputeResource"
	hostSystem             vsphereObjectType = "HostSystem"
)

const (
	region string = "region"
	zone   string = "zone"
)

func validateTagAttachments(validationCtx *validationContext, objectType vsphereObjectType, objectPath, objectLocation, locationName string, fldPath *field.Path) field.ErrorList {
	errList := field.ErrorList{}
	var refs []mo.Reference
	regionTagCategoryID := validationCtx.regionTagCategoryID
	zoneTagCategoryID := validationCtx.zoneTagCategoryID
	if validationCtx.TagManager == nil {
		return append(errList, field.InternalError(fldPath, errors.New("Tag manager is unavailable")))
	}
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	switch objectType {
	case datacenter:
		obj, err := validationCtx.Finder.Datacenter(ctx, objectPath)
		if err != nil {
			return field.ErrorList{field.InternalError(fldPath, err)}
		}
		refs = append(refs, obj.Reference())
	case clusterComputeResource:
		obj, err := validationCtx.Finder.ClusterComputeResource(ctx, objectPath)
		if err != nil {
			return field.ErrorList{field.InternalError(fldPath, err)}
		}
		refs = append(refs, obj.Reference())
	case hostSystem:
		ccr, err := validationCtx.Finder.ClusterComputeResource(ctx, objectPath)
		if err != nil {
			errList = append(errList, field.Invalid(fldPath, objectPath, err.Error()))
		}
		if err != nil {
			return field.ErrorList{field.InternalError(fldPath, err)}
		}
		hosts, err := ccr.Hosts(ctx)
		if err != nil {
			errList = append(errList, field.Invalid(fldPath, objectPath, err.Error()))
		}

		for _, o := range hosts {
			refs = append(refs, o.Reference())
		}
	}
	attachedTags, err := validationCtx.TagManager.GetAttachedTagsOnObjects(ctx, refs)
	if err != nil {
		errList = append(errList, field.Invalid(fldPath, objectPath, err.Error()))
	}

	anyHostsTagged := false

taggedHostFound:
	for _, ta := range attachedTags {
		if findReference(refs, ta.ObjectID) {
			for _, tag := range ta.Tags {
				switch objectLocation {
				case region:
					if tag.CategoryID == regionTagCategoryID {
						return nil
					}
				case zone:
					if tag.CategoryID == zoneTagCategoryID {
						if objectType == hostSystem {
							if tag.Name == locationName {
								anyHostsTagged = true
								// since we are getting all hosts from the defined cluster
								// there will be hosts not defined in the failure domain being checked
								// if there is a single host tagged we will continue
								// this could be expanded to include the vm-host group of type HostSystem
								// to confirm each is tagged
								break taggedHostFound
							}
						} else {
							return nil
						}
					}
				}
			}
		}
	}

	if objectType != hostSystem {
		tagCategory := vsphere.TagCategoryRegion
		if objectLocation == zone {
			tagCategory = vsphere.TagCategoryZone
		}

		errList = append(errList, field.Invalid(fldPath, tagCategory, errors.New("tag associated with tag category not attached to this resource or ancestor").Error()))
	} else if !anyHostsTagged {
		errList = append(errList, field.Invalid(fldPath, locationName, errors.New("no tagged attached to host in zone").Error()))
	}

	return errList
}

func findReference(refs []mo.Reference, ref mo.Reference) bool {
	for _, r := range refs {
		if r.Reference().Value == ref.Reference().Value {
			return true
		}
	}
	return false
}

func validateTemplate(validationCtx *validationContext, template string, fldPath *field.Path) field.ErrorList {
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()
	var vmMo mo.VirtualMachine
	var arch stream.Arch
	var platformArtifacts stream.PlatformArtifacts
	var ok bool

	// Not using GetArchitectures() here to make it easier to test
	if arch, ok = validationCtx.rhcosStream.Architectures["x86_64"]; !ok {
		return field.ErrorList{field.InternalError(fldPath, errors.New("unable to find vmware rhcos artifacts"))}
	}

	if platformArtifacts, ok = arch.Artifacts["vmware"]; !ok {
		return field.ErrorList{field.InternalError(fldPath, errors.New("unable to find vmware rhcos artifacts"))}
	}
	rhcosReleaseVersion := platformArtifacts.Release

	vm, err := validationCtx.Finder.VirtualMachine(ctx, template)

	if err != nil {
		return field.ErrorList{field.Invalid(fldPath, template, errors.Wrapf(err, "unable to find template %s", template).Error())}
	}
	err = vm.Properties(ctx, vm.Reference(), nil, &vmMo)
	if err != nil {
		return field.ErrorList{field.InternalError(fldPath, err)}
	}

	if vmMo.Summary.Config.Product != nil {
		templateProductVersion := vmMo.Summary.Config.Product.Version
		if templateProductVersion == "" {
			localLogger.Warnf("unable to determine RHCOS version of virtual machine: %s, installation may fail.", template)
			return nil
		}

		err := compareCurrentToTemplate(templateProductVersion, rhcosReleaseVersion)
		if err != nil {
			return field.ErrorList{field.InternalError(fldPath, fmt.Errorf("current template: %s %w", template, err))}
		}
	} else {
		localLogger.Warnf("unable to determine RHCOS version of virtual machine: %s, installation may fail.", template)
	}

	return nil
}

func compareCurrentToTemplate(templateProductVersion, rhcosStreamVersion string) error {
	if templateProductVersion != rhcosStreamVersion {
		templateVersion, err := strconv.Atoi(strings.Split(templateProductVersion, ".")[0])
		if err != nil {
			return err
		}
		currentRhcosVersion, err := strconv.Atoi(strings.Split(rhcosStreamVersion, ".")[0])
		if err != nil {
			return err
		}

		switch versionDiff := currentRhcosVersion - templateVersion; {
		case versionDiff < 0:
			return fmt.Errorf("rhcos version: %s is too many revisions ahead current version: %s", templateProductVersion, rhcosStreamVersion)
		case versionDiff >= 2:
			return fmt.Errorf("rhcos version: %s is too many revisions behind current version: %s", templateProductVersion, rhcosStreamVersion)
		case versionDiff == 1:
			localLogger.Warnf("rhcos version: %s is behind current version: %s, installation may fail", templateProductVersion, rhcosStreamVersion)
		}
	}
	return nil
}

func getRhcosStream(validationCtx *validationContext, osImageStream types.OSImageStream) error {
	var err error
	ctx, cancel := context.WithTimeout(context.TODO(), 60*time.Second)
	defer cancel()

	validationCtx.rhcosStream, err = rhcos.FetchCoreOSBuild(ctx, osImageStream)

	if err != nil {
		return err
	}
	return nil
}
