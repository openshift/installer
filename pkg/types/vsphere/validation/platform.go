package validation

import (
	"fmt"
	"net"
	"path"
	"regexp"
	goslices "slices"
	"strings"

	"github.com/sirupsen/logrus"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/strings/slices"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/api/features"
	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/vsphere"
	"github.com/openshift/installer/pkg/types/vsphere/conversion"
	"github.com/openshift/installer/pkg/validate"
)

// ValidatePlatform checks that the specified platform is valid.
func ValidatePlatform(p *vsphere.Platform, agentBasedInstallation bool, fldPath *field.Path, c *types.InstallConfig) field.ErrorList {
	isLegacyUpi := false
	// This is to cover existing UPI non-zonal case
	// where neither network or cluster is required.
	// In 4.13 we will warn for this, in later releases this
	// should be removed.

	if p.DeprecatedNetwork == "" && p.DeprecatedCluster == "" && p.DeprecatedVCenter != "" {
		isLegacyUpi = true
	}

	allErrs := field.ErrorList{}
	if p.CredentialType != "" && p.CredentialType != vsphere.CredentialTypeGlobal && p.CredentialType != vsphere.CredentialTypeComponentScoped {
		allErrs = append(allErrs, field.NotSupported(fldPath.Child("credentialType"), p.CredentialType, []string{string(vsphere.CredentialTypeGlobal), string(vsphere.CredentialTypeComponentScoped)}))
	}
	// The component-scoped checks only apply once the feature gate is enabled;
	// a disabled gate is reported by the install config feature gate validation.
	if p.CredentialType == vsphere.CredentialTypeComponentScoped && c.Enabled(features.FeatureGateVSpherePerComponentScopedCreds) {
		if agentBasedInstallation {
			allErrs = append(allErrs, field.Forbidden(fldPath.Child("credentialType"), "component-scoped credentials are not supported for agent-based installations"))
		} else if c.CredentialsMode != types.ManualCredentialsMode {
			allErrs = append(allErrs, field.Forbidden(fldPath.Child("credentialType"), fmt.Sprintf("component-scoped credentials require credentialsMode %q", types.ManualCredentialsMode)))
		}
	}
	// diskType is optional, but if provided should pass validation
	if len(p.DiskType) != 0 {
		allErrs = append(allErrs, validateDiskType(p, fldPath)...)
	}

	if !agentBasedInstallation {
		if len(p.VCenters) == 0 {
			return append(allErrs, field.Required(fldPath.Child("vcenters"), "must be defined"))
		}
		allErrs = append(allErrs, validateVCenters(p, fldPath.Child("vcenters"))...)

		if len(p.FailureDomains) == 0 {
			return append(allErrs, field.Required(fldPath.Child("failureDomains"), "must be defined"))
		}
		allErrs = append(allErrs, validateFailureDomains(p, fldPath, fldPath.Child("failureDomains"), isLegacyUpi)...)

		// Validate hosts if configured for static IP
		if p.Hosts != nil {
			allErrs = append(allErrs, validateHosts(p, c, fldPath.Child("hosts"))...)
		}
	} else {
		// agent-based installation allows the credentials to be optional
		if len(p.VCenters) > 0 {
			if p.CredentialType == vsphere.CredentialTypeComponentScoped ||
				(p.VCenters[0].Username != "" && p.VCenters[0].Password != "" &&
					p.VCenters[0].Server != "" && len(p.VCenters[0].Datacenters) != 0) {
				allErrs = append(allErrs, validateVCenters(p, fldPath.Child("vcenters"))...)
			}
		}

		// Validate the FailureDomain if it is not one that is pregenerated.
		// Pregenerated ones are used if user does not enter any credentials.
		// Pregenerated values do not pass validation.
		if len(p.FailureDomains) > 0 {
			if p.FailureDomains[0].Name != conversion.GeneratedFailureDomainName &&
				p.FailureDomains[0].Zone != conversion.GeneratedFailureDomainZone &&
				p.FailureDomains[0].Region != conversion.GeneratedFailureDomainRegion {
				allErrs = append(allErrs, validateFailureDomains(p, fldPath, fldPath.Child("failureDomains"), isLegacyUpi)...)
			}
		}
	}

	if c.VSphere.NodeNetworking != nil {
		allErrs = append(allErrs, validateNodeNetworking(c.VSphere, fldPath.Child("nodeNetworking"))...)
	}
	if c.VSphere.LoadBalancer != nil {
		if !validateLoadBalancer(c.VSphere.LoadBalancer.Type) {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("loadBalancer", "type"), c.VSphere.LoadBalancer.Type, "invalid load balancer type"))
		}
	}

	if c.VSphere.DNSRecordsType == configv1.DNSRecordsTypeExternal && (c.VSphere.LoadBalancer == nil || c.VSphere.LoadBalancer.Type != configv1.LoadBalancerTypeUserManaged) {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("dnsRecordsType"), c.VSphere.DNSRecordsType, "external DNS records can only be configured with user-managed loadbalancers"))
	}

	return allErrs
}

func validatePlaformNetworking(p *vsphere.Platform, n configv1.VSpherePlatformNodeNetworkingSpec, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	var knownNetworks []string
	for _, fd := range p.FailureDomains {
		knownNetworks = append(knownNetworks, fd.Topology.Networks...)
	}

	for _, cidr := range n.NetworkSubnetCIDR {
		allErrs = append(allErrs, validateIPWithCidr(cidr, true, fldPath.Child("networkSubnetCidr"))...)
	}

	for _, cidr := range n.ExcludeNetworkSubnetCIDR {
		allErrs = append(allErrs, validateIPWithCidr(cidr, true, fldPath.Child("excludeNetworkSubnetCidr"))...)
	}

	if len(n.Network) > 0 {
		found := false
		for _, network := range knownNetworks {
			if network == n.Network {
				found = true
				break
			}
		}
		if !found {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("network"), n.Network, "network must be defined in topology"))
		}
	}

	return allErrs
}

func validateNodeNetworking(p *vsphere.Platform, fldPath *field.Path) field.ErrorList {
	var allErrs field.ErrorList
	nodeNetworking := p.NodeNetworking

	allErrs = validatePlaformNetworking(p, nodeNetworking.Internal, fldPath.Child("internal"))
	allErrs = append(allErrs, validatePlaformNetworking(p, nodeNetworking.External, fldPath.Child("external"))...)

	return allErrs
}

func validateVCenters(p *vsphere.Platform, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	for index, vCenter := range p.VCenters {
		vcenterPath := fldPath.Index(index)
		if len(vCenter.Server) == 0 {
			allErrs = append(allErrs, field.Required(vcenterPath.Child("server"), "must be the domain name or IP address of the vCenter"))
		} else if err := validate.Host(vCenter.Server); err != nil {
			allErrs = append(allErrs, field.Invalid(vcenterPath.Child("server"), vCenter.Server, "must be the domain name or IP address of the vCenter"))
		}

		if p.CredentialType == vsphere.CredentialTypeComponentScoped {
			if vCenter.Username != "" || vCenter.Password != "" {
				allErrs = append(allErrs, field.Forbidden(vcenterPath.Child("user"), "must not be set when credentialType is component-scoped"))
				allErrs = append(allErrs, field.Forbidden(vcenterPath.Child("password"), "must not be set when credentialType is component-scoped"))
			}
			if vCenter.ComponentCredentials == nil {
				allErrs = append(allErrs, field.Required(vcenterPath.Child("componentCredentials"), "must specify credentials for every vSphere component"))
			} else {
				for name, credential := range componentCredentials(vCenter.ComponentCredentials) {
					if credential.User == "" {
						allErrs = append(allErrs, field.Required(vcenterPath.Child("componentCredentials", name, "user"), "must specify the username"))
					}
					if credential.Password == "" {
						allErrs = append(allErrs, field.Required(vcenterPath.Child("componentCredentials", name, "password"), "must specify the password"))
					}
				}
			}
			if len(vCenter.Datacenters) == 0 {
				allErrs = append(allErrs, field.Required(vcenterPath.Child("datacenters"), "must specify at least one datacenter"))
			}
			continue
		}

		if len(vCenter.Username) == 0 {
			allErrs = append(allErrs, field.Required(fldPath.Index(index).Child("user"), "must specify the user"))
		}
		if len(vCenter.Password) == 0 {
			allErrs = append(allErrs, field.Required(vcenterPath.Child("password"), "must specify the password"))
		}
		if vCenter.ComponentCredentials != nil {
			allErrs = append(allErrs, field.Forbidden(vcenterPath.Child("componentCredentials"), "must not be set when credentialType is global"))
		}
		if len(vCenter.Datacenters) == 0 {
			allErrs = append(allErrs, field.Required(vcenterPath.Child("datacenters"), "must specify at least one datacenter"))
		}
	}
	return allErrs
}

func componentCredentials(credentials *vsphere.ComponentCredentials) map[string]vsphere.Credential {
	return map[string]vsphere.Credential{
		"machineManagement":      credentials.MachineManagement,
		"storage":                credentials.Storage,
		"cloudControllerManager": credentials.CloudControllerManager,
		"vsphereProblemDetector": credentials.VSphereProblemDetector,
	}
}

func validateFailureDomains(p *vsphere.Platform, platformFldPath *field.Path, fldPath *field.Path, isLegacyUpi bool) field.ErrorList { //nolint:gocyclo
	var fdNames []string
	tagUrnPattern := regexp.MustCompile(`^(urn):(vmomi):(InventoryServiceTag):([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}):([^:]+)$`)
	allErrs := field.ErrorList{}
	topologyFld := fldPath.Child("topology")
	zoneNames := make(map[string]string)
	type topologyEntry struct {
		name     string
		networks []string
	}
	fdTopologies := make(map[vsphereTopologyKey][]topologyEntry)

	for index, failureDomain := range p.FailureDomains {
		var associatedVCenter *vsphere.VCenter
		if regionName, ok := zoneNames[failureDomain.Zone]; !ok {
			zoneNames[failureDomain.Zone] = failureDomain.Region
		} else if regionName == failureDomain.Region {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("zone"), failureDomain.Zone, fmt.Sprintf("cannot be used more than once for the failure domain region %q", failureDomain.Region)))
		}

		topoKey := normalizedTopologyKey(failureDomain)
		duplicate := false
		for _, entry := range fdTopologies[topoKey] {
			if goslices.Equal(failureDomain.Topology.Networks, entry.networks) {
				allErrs = append(allErrs, field.Invalid(fldPath.Index(index), failureDomain.Name,
					fmt.Sprintf("failure domain %q has identical topology (same server, datacenter, computeCluster, datastore, networks, resourcePool, hostGroup) as %q; this provides no additional fault tolerance", failureDomain.Name, entry.name)))
				duplicate = true
				break
			}
		}
		if !duplicate {
			fdTopologies[topoKey] = append(fdTopologies[topoKey], topologyEntry{name: failureDomain.Name, networks: failureDomain.Topology.Networks})
		}

		if failureDomain.ZoneType == "" && failureDomain.RegionType == "" {
			logrus.Debug("using the defaults regionType is Datacenter and zoneType is ComputeCluster")
		}

		if failureDomain.RegionType == "" && failureDomain.ZoneType != "" {
			allErrs = append(allErrs, field.Required(fldPath.Child("regionType"), "must specify regionType if zoneType is defined"))
		}
		if failureDomain.RegionType != "" && failureDomain.ZoneType == "" {
			allErrs = append(allErrs, field.Required(fldPath.Child("zoneType"), "must specify zoneType if regionType is defined"))
		}

		if failureDomain.RegionType == vsphere.HostGroupFailureDomain {
			return append(allErrs, field.Required(fldPath.Child("regionType"), "region type cannot be used for host group failure domains"))
		}

		if failureDomain.ZoneType == vsphere.HostGroupFailureDomain && failureDomain.Topology.HostGroup == "" {
			allErrs = append(allErrs, field.Required(topologyFld.Child("hostGroup"), "must not be empty if zoneType is HostGroup"))
		}

		if failureDomain.RegionType == vsphere.ComputeClusterFailureDomain {
			if failureDomain.ZoneType != vsphere.HostGroupFailureDomain {
				allErrs = append(allErrs, field.Required(fldPath.Index(index).Child("regionType"), "zoneType must be HostGroup"))
				allErrs = append(allErrs, field.Required(fldPath.Index(index).Child("zoneType"), "zoneType must be HostGroup when regionType is ComputeCluster"))
				return allErrs
			}
		}

		if len(failureDomain.Name) == 0 {
			allErrs = append(allErrs, field.Required(fldPath.Child("name"), "must specify the name"))
		} else {
			// Check and make sure the name is not duplicated w/ any other Failure Domains
			if slices.Contains(fdNames, failureDomain.Name) {
				allErrs = append(allErrs, field.Duplicate(fldPath.Child("name").Index(index), failureDomain.Name))
			} else {
				fdNames = append(fdNames, failureDomain.Name)
			}
		}
		if len(failureDomain.Server) > 0 {
			for i, vcenter := range p.VCenters {
				if vcenter.Server == failureDomain.Server {
					associatedVCenter = &p.VCenters[i]
					break
				}
			}
			if associatedVCenter == nil {
				allErrs = append(allErrs, field.Invalid(fldPath.Child("server"), failureDomain.Server, "server does not exist in vcenters"))
			}
		} else {
			allErrs = append(allErrs, field.Required(fldPath.Child("server"), "must specify a vCenter server"))
		}

		if len(failureDomain.Zone) == 0 {
			allErrs = append(allErrs, field.Required(fldPath.Child("zone"), "must specify zone tag value"))
		}

		if len(failureDomain.Region) == 0 {
			allErrs = append(allErrs, field.Required(fldPath.Child("region"), "must specify region tag value"))
		}

		if len(failureDomain.Topology.Datacenter) == 0 {
			allErrs = append(allErrs, field.Required(topologyFld.Child("datacenter"), "must specify a datacenter"))
		} else if associatedVCenter != nil && len(associatedVCenter.Datacenters) > 0 && !slices.Contains(associatedVCenter.Datacenters, failureDomain.Topology.Datacenter) {
			allErrs = append(allErrs, field.Invalid(topologyFld.Child("datacenter"), failureDomain.Topology.Datacenter, fmt.Sprintf("datacenter must be defined in vCenter %s datacenters list", failureDomain.Server)))
		}
		if len(failureDomain.Topology.Datastore) == 0 {
			allErrs = append(allErrs, field.Required(topologyFld.Child("datastore"), "must specify a datastore"))
		} else {
			datastore := failureDomain.Topology.Datastore

			datastorePathRegexp := regexp.MustCompile(`^/(.*?)/datastore/(.*?)$`)
			datastorePathParts := datastorePathRegexp.FindStringSubmatch(datastore)
			if len(datastorePathParts) < 3 {
				return append(allErrs, field.Invalid(topologyFld.Child("datastore"), datastore, "full path of datastore must be provided in format /<datacenter/datastore/<datastore>"))
			}

			if !strings.Contains(failureDomain.Topology.Datastore, failureDomain.Topology.Datacenter) {
				return append(allErrs, field.Invalid(topologyFld.Child("datastore"), failureDomain.Topology.Datastore, "the datastore defined does not exist in the correct datacenter"))
			}
			p.FailureDomains[index].Topology.Datastore = path.Clean(p.FailureDomains[index].Topology.Datastore)
		}

		if len(failureDomain.Topology.TagIDs) > 10 {
			allErrs = append(allErrs, field.Invalid(topologyFld.Child("tagIDs"), failureDomain.Topology.TagIDs, "a maximum of 10 tags are allowed"))
		}

		for _, tagID := range failureDomain.Topology.TagIDs {
			if tagUrnPattern.FindStringSubmatch(tagID) == nil {
				allErrs = append(allErrs, field.Invalid(topologyFld.Child("tagIDs"), failureDomain.Topology.TagIDs, "tag ID must be in the format of urn:vmomi:InventoryServiceTag:<UUID>:GLOBAL"))
			}
		}

		switch networkCount := len(failureDomain.Topology.Networks); {
		case networkCount == 0:
			if isLegacyUpi {
				logrus.Warn("network field empty is now deprecated, in later releases this field will be required.")
			} else {
				allErrs = append(allErrs, field.Required(topologyFld.Child("networks"), "must specify a network"))
			}
		case networkCount > 10:
			allErrs = append(allErrs, field.TooMany(topologyFld.Child("networks"), networkCount, 10))
		}

		// Folder in failuredomain is optional
		if len(failureDomain.Topology.Folder) != 0 {
			folderPathRegexp := regexp.MustCompile(`^/(.*?)/vm/(.*?)$`)
			folderPathParts := folderPathRegexp.FindStringSubmatch(failureDomain.Topology.Folder)
			if len(folderPathParts) < 3 {
				return append(allErrs, field.Invalid(topologyFld.Child("folder"), failureDomain.Topology.Folder, "full path of folder must be provided in format /<datacenter>/vm/<folder>"))
			}

			if !strings.Contains(failureDomain.Topology.Folder, failureDomain.Topology.Datacenter) {
				return append(allErrs, field.Invalid(topologyFld.Child("folder"), failureDomain.Topology.Folder, "the folder defined does not exist in the correct datacenter"))
			}
		}

		if len(failureDomain.Topology.ComputeCluster) == 0 {
			if isLegacyUpi {
				logrus.Warn("cluster field empty is not deprecated, in later releases this field will be required.")
			} else {
				allErrs = append(allErrs, field.Required(topologyFld.Child("computeCluster"), "must specify a computeCluster"))
			}
		} else {
			computeCluster := failureDomain.Topology.ComputeCluster
			clusterPathRegexp := regexp.MustCompile(`^/(.*?)/host/(.*?)$`)
			clusterPathParts := clusterPathRegexp.FindStringSubmatch(computeCluster)
			if len(clusterPathParts) < 3 {
				return append(allErrs, field.Invalid(topologyFld.Child("computeCluster"), computeCluster, "full path of compute cluster must be provided in format /<datacenter>/host/<cluster>"))
			}
			datacenterName := clusterPathParts[1]

			if len(failureDomain.Topology.Datacenter) != 0 && !strings.Contains(failureDomain.Topology.Datacenter, datacenterName) {
				return append(allErrs, field.Invalid(topologyFld.Child("computeCluster"), computeCluster, fmt.Sprintf("compute cluster must be in datacenter %s", failureDomain.Topology.Datacenter)))
			}
			p.FailureDomains[index].Topology.ComputeCluster = path.Clean(p.FailureDomains[index].Topology.ComputeCluster)
		}

		if len(failureDomain.Topology.ResourcePool) != 0 {
			resourcePool := failureDomain.Topology.ResourcePool
			resourcePoolRegexp := regexp.MustCompile(`^\/(.*?)\/host\/(.*?)\/(.*?)$`)
			resourcePoolPathParts := resourcePoolRegexp.FindStringSubmatch(resourcePool)
			if len(resourcePoolPathParts) < 4 {
				return append(allErrs, field.Invalid(topologyFld.Child("resourcePool"), resourcePool, "full path of resource pool must be provided in format /<datacenter>/host/<cluster>/..."))
			}
			datacenterName := resourcePoolPathParts[1]
			clusterName := resourcePoolPathParts[2]
			if len(failureDomain.Topology.Datacenter) != 0 && !strings.Contains(failureDomain.Topology.Datacenter, datacenterName) {
				return append(allErrs, field.Invalid(topologyFld.Child("resourcePool"), resourcePool, fmt.Sprintf("resource pool must be in datacenter %s", failureDomain.Topology.Datacenter)))
			}
			if len(failureDomain.Topology.ComputeCluster) != 0 && !strings.Contains(failureDomain.Topology.ComputeCluster, clusterName) {
				return append(allErrs, field.Invalid(topologyFld.Child("resourcePool"), resourcePool, fmt.Sprintf("resource pool must be in compute cluster %s", failureDomain.Topology.ComputeCluster)))
			}

			p.FailureDomains[index].Topology.ResourcePool = path.Clean(p.FailureDomains[index].Topology.ResourcePool)
		}

		// Validate that template and clusterOSImage are mutually exclusive
		if len(failureDomain.Topology.Template) > 0 && len(p.ClusterOSImage) > 0 {
			allErrs = append(allErrs, field.Invalid(topologyFld.Child("template"), failureDomain.Topology.Template, "cannot be specified when clusterOSImage is set"))
			allErrs = append(allErrs, field.Invalid(platformFldPath.Child("clusterOSImage"), p.ClusterOSImage, "cannot be specified when failuredomain.topology.template is set"))
		}

		if len(failureDomain.Topology.Template) > 0 {
			p.FailureDomains[index].Topology.Template = path.Clean(p.FailureDomains[index].Topology.Template)
		}
	}

	return allErrs
}

// vsphereTopologyKey is a comparable struct representing the scalar physical
// infrastructure fields of a failure domain. Used as a map key for first-pass
// dedup. Networks are compared separately (order-sensitive slice comparison)
// because Go map keys cannot contain slices.
//
// Included fields (define physical placement):
//   - server, datacenter, computeCluster, datastore, resourcePool, hostGroup
//
// Excluded fields (identity/metadata, not infrastructure):
//   - Name, Region, Zone, RegionType, ZoneType (scheduling labels)
//   - Folder, Template, TagIDs (VM metadata, not fault-zone identity)
//   - Networks (compared separately via slices.Equal, order matters)
type vsphereTopologyKey struct {
	server         string
	datacenter     string
	computeCluster string
	datastore      string
	resourcePool   string
	hostGroup      string
}

// normalizedTopologyKey builds a comparable struct key from a failure domain.
// Inventory paths are canonicalized with path.Clean (vSphere paths are URL-style,
// always use forward slashes).
func normalizedTopologyKey(fd vsphere.FailureDomain) vsphereTopologyKey {
	normalizePath := func(p string) string {
		if p == "" {
			return ""
		}
		return path.Clean(p)
	}

	return vsphereTopologyKey{
		server:         fd.Server,
		datacenter:     fd.Topology.Datacenter,
		computeCluster: normalizePath(fd.Topology.ComputeCluster),
		datastore:      normalizePath(fd.Topology.Datastore),
		resourcePool:   normalizePath(fd.Topology.ResourcePool),
		hostGroup:      fd.Topology.HostGroup,
	}
}

// validateDiskType checks that the specified diskType is valid.
func validateDiskType(p *vsphere.Platform, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	validDiskTypes := sets.NewString(string(vsphere.DiskTypeThin), string(vsphere.DiskTypeThick), string(vsphere.DiskTypeEagerZeroedThick))
	if !validDiskTypes.Has(string(p.DiskType)) {
		errMsg := fmt.Sprintf("diskType must be one of %v", validDiskTypes.List())
		allErrs = append(allErrs, field.Invalid(fldPath.Child("diskType"), p.DiskType, errMsg))
	}

	return allErrs
}

// validateLoadBalancer returns an error if the load balancer is not valid.
func validateLoadBalancer(lbType configv1.PlatformLoadBalancerType) bool {
	switch lbType {
	case configv1.LoadBalancerTypeOpenShiftManagedDefault, configv1.LoadBalancerTypeUserManaged:
		return true
	default:
		return false
	}
}

// validateHosts.
func validateHosts(p *vsphere.Platform, installConfig *types.InstallConfig, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	// Validate hosts counts match desired replicas
	allErrs = append(allErrs, validateHostsCount(p.Hosts, installConfig, fldPath)...)

	// Iterate through hosts
	for _, host := range p.Hosts {
		// Check Role (bootstrap, control-plane, compute)
		allErrs = append(allErrs, validateHostRole(host, fldPath)...)

		// Check failure domain (must exist in failure domains)
		if host.FailureDomain != "" {
			allErrs = append(allErrs, validateHostFailureDomain(host, p.FailureDomains, fldPath)...)
		}

		// Check networking
		if host.NetworkDevice == nil {
			allErrs = append(allErrs, field.Required(fldPath.Child("networkDevice"), "must specify networkDevice configuration"))
		} else {
			allErrs = append(allErrs, validateHostNetworking(host.NetworkDevice, fldPath)...)
		}
	}

	return allErrs
}

// validateHostRole returns error if the host role is invalid.
func validateHostRole(host *vsphere.Host, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	validHostRoles := sets.NewString(vsphere.BootstrapRole, vsphere.ControlPlaneRole, vsphere.ComputeRole)
	if !validHostRoles.Has(host.Role) {
		allErrs = append(allErrs, field.NotSupported(fldPath.Child("role"), host.Role, validHostRoles.List()))
	}
	return allErrs
}

// validateHostsCount ensure that the number of hosts is enough to cover the
// ControlPlane and Compute replicas. Hosts without role will be considered
// eligible for the ControlPlane or Compute requirements.
func validateHostsCount(hosts []*vsphere.Host, installConfig *types.InstallConfig, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	numRequiredControlPlane := int64(0)
	if installConfig.ControlPlane != nil && installConfig.ControlPlane.Replicas != nil {
		numRequiredControlPlane += *installConfig.ControlPlane.Replicas
	}

	numRequiredWorkers := int64(0)
	for _, worker := range installConfig.Compute {
		if worker.Replicas != nil {
			numRequiredWorkers += *worker.Replicas
		}
	}

	numControlPlane := int64(0)
	numWorkers := int64(0)
	numBootstrap := int64(0)
	for _, h := range hosts {
		switch {
		case h.IsControlPlane():
			numControlPlane++
		case h.IsCompute():
			numWorkers++
		case h.IsBootstrap():
			numBootstrap++
		}
	}

	if numBootstrap != 1 {
		allErrs = append(allErrs, field.Invalid(fldPath, "bootstrap", "a single host with the bootstrap role must be defined"))
	}

	if numControlPlane < numRequiredControlPlane {
		errMsg := fmt.Sprintf("not enough hosts found (%v) to support all the configured control plane replicas (%v)", numControlPlane, numRequiredControlPlane)
		allErrs = append(allErrs, field.Invalid(fldPath, "control-plane", errMsg))
	} else if numControlPlane > numRequiredControlPlane {
		errMsg := fmt.Sprintf("too many hosts found (%v) for the configured control plane replicas (%v)", numControlPlane, numRequiredControlPlane)
		allErrs = append(allErrs, field.Invalid(fldPath, "control-plane", errMsg))
	}

	if numWorkers < numRequiredWorkers {
		errMsg := fmt.Sprintf("not enough hosts found (%v) to support all the configured compute replicas (%v)", numWorkers, numRequiredWorkers)
		allErrs = append(allErrs, field.Invalid(fldPath, "compute", errMsg))
	} else if numWorkers > numRequiredWorkers {
		errMsg := fmt.Sprintf("too many hosts found (%v) for the configured compute replicas (%v)", numWorkers, numRequiredWorkers)
		allErrs = append(allErrs, field.Invalid(fldPath, "compute", errMsg))
	}

	return allErrs
}

// validateHostFailureDomain returns error if the FailureDomain is not found.
func validateHostFailureDomain(host *vsphere.Host, fds []vsphere.FailureDomain, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	fdFound := false
	for _, domain := range fds {
		if domain.Name == host.FailureDomain {
			fdFound = true
			break
		}
	}
	if !fdFound {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("failureDomain"), host.FailureDomain, "failure domain not found"))
	}
	return allErrs
}

// validateHostNetworking checks all fields related to networking for a host.  If any errors are found, they will
// be returned (invalid IP, IP required).
func validateHostNetworking(network *vsphere.NetworkDeviceSpec, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	// Check ip addresses
	if len(network.IPAddrs) == 0 {
		allErrs = append(allErrs, field.Required(fldPath.Child("ipAddrs"), "must specify a IP"))
	}
	for _, ip := range network.IPAddrs {
		allErrs = append(allErrs, validateIPWithCidr(ip, true, fldPath.Child("ipAddrs"))...)
	}

	// Check nameservers
	if len(network.Nameservers) > 3 {
		allErrs = append(allErrs, field.TooMany(fldPath.Child("nameservers"), len(network.Nameservers), 3))
	}
	for _, nameserver := range network.Nameservers {
		allErrs = append(allErrs, validateIP(nameserver, false, fldPath.Child("nameservers"))...)
	}

	// Check gateway
	allErrs = append(allErrs, validateIP(network.Gateway, false, fldPath.Child("gateway"))...)

	return allErrs
}

// validateIPWithCidr checks IP/CIDR value to see if it is valid.  If IP is required, an error will be returned if
// the IP is not specified.
func validateIPWithCidr(ip string, req bool, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	if ip == "" && req {
		allErrs = append(allErrs, field.Required(fldPath, "must specify a IP address with CIDR"))
	} else if ip != "" {
		if _, _, valErr := net.ParseCIDR(ip); valErr != nil {
			allErrs = append(allErrs, field.Invalid(fldPath, ip, valErr.Error()))
		}
	}
	return allErrs
}

// validateIP checks IP value to see if it is valid.  If IP is required, an error will be returned if
// the IP is not specified.
func validateIP(ip string, req bool, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	if ip == "" && req {
		allErrs = append(allErrs, field.Required(fldPath, "must specify a IP"))
	} else if ip != "" {
		if valErr := validate.IP(ip); valErr != nil {
			allErrs = append(allErrs, field.Invalid(fldPath, ip, valErr.Error()))
		}
	}
	return allErrs
}
