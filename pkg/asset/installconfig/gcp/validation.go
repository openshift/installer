package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	iampb "cloud.google.com/go/iam/apiv1/iampb"
	"github.com/sirupsen/logrus"
	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/openshift/installer/pkg/types"
	dnstypes "github.com/openshift/installer/pkg/types/dns"
	"github.com/openshift/installer/pkg/types/gcp"
	"github.com/openshift/installer/pkg/types/network"
	"github.com/openshift/installer/pkg/validate"
	mapiutil "github.com/openshift/machine-api-provider-gcp/pkg/cloud/gcp/actuators/util"
)

type resourceRequirements struct {
	minimumVCpus  int64
	minimumMemory int64
}

var controlPlaneReq = resourceRequirements{
	minimumVCpus:  4,
	minimumMemory: 15360,
}

var computeReq = resourceRequirements{
	minimumVCpus:  2,
	minimumMemory: 7680,
}

var (
	apiRecordType = func(ic *types.InstallConfig) string {
		return fmt.Sprintf("api.%s.", strings.TrimSuffix(ic.ClusterDomain(), "."))
	}
	apiIntRecordName = func(ic *types.InstallConfig) string {
		return fmt.Sprintf("api-int.%s.", strings.TrimSuffix(ic.ClusterDomain(), "."))
	}
)

const unknownArchitecture = ""

// Validate executes platform-specific validation.
func Validate(client API, ic *types.InstallConfig) error {
	allErrs := field.ErrorList{}

	if err := validate.GCPClusterName(ic.ObjectMeta.Name); err != nil {
		allErrs = append(allErrs, field.Invalid(field.NewPath("clusterName"), ic.ObjectMeta.Name, err.Error()))
	}

	allErrs = append(allErrs, validateProject(client, ic, field.NewPath("platform").Child("gcp"))...)
	allErrs = append(allErrs, validateNetworkProject(client, ic, field.NewPath("platform").Child("gcp"))...)
	allErrs = append(allErrs, validateRegion(client, ic, field.NewPath("platform").Child("gcp"))...)
	allErrs = append(allErrs, validateZones(client, ic)...)
	allErrs = append(allErrs, validateNetworks(client, ic, field.NewPath("platform").Child("gcp"))...)
	allErrs = append(allErrs, validateInstanceTypes(client, ic)...)
	allErrs = append(allErrs, ValidateCredentialMode(client, ic)...)
	allErrs = append(allErrs, validatePreexistingServiceAccount(client, ic)...)
	allErrs = append(allErrs, ValidatePreExistingPublicDNS(client, ic)...)
	allErrs = append(allErrs, ValidatePrivateDNSZone(client, ic)...)
	allErrs = append(allErrs, validateServiceAccountPresent(client, ic)...)
	allErrs = append(allErrs, validateMarketplaceImages(client, ic)...)
	allErrs = append(allErrs, validatePlatformKMSKeys(client, ic)...)
	allErrs = append(allErrs, validateKMSKeyServiceAgentAccess(client, ic)...)
	allErrs = append(allErrs, validateServiceEndpointOverride(client, ic, field.NewPath("platform").Child("gcp"))...)

	if err := validateUserTags(client, ic.Platform.GCP.ProjectID, ic.Platform.GCP.UserTags); err != nil {
		allErrs = append(allErrs, field.Invalid(field.NewPath("platform").Child("gcp").Child("userTags"), ic.Platform.GCP.UserTags, err.Error()))
	}

	return allErrs.ToAggregate()
}

func validateInstanceAndDiskType(fldPath *field.Path, diskType, instanceType, arch string) *field.Error {
	if instanceType == "" {
		// nothing to validate
		return nil
	}

	family := gcp.GetGCPInstanceFamily(instanceType)
	diskTypes, ok := gcp.GetDiskTypes(instanceType)
	if !ok {
		logrus.Warnf("unrecognized instance type %s with family %s", instanceType, family)
	}

	acceptedArmFamilies := sets.New("c4a", "n4a", "t2a", "a4x")
	if arch == types.ArchitectureARM64 && !acceptedArmFamilies.Has(family) {
		return field.NotSupported(fldPath.Child("type"), family, sets.List(acceptedArmFamilies))
	}

	if diskType != "" && len(diskTypes) > 0 {
		if !sets.New(diskTypes...).Has(diskType) {
			return field.Invalid(
				fldPath.Child("diskType"),
				diskType,
				fmt.Sprintf("%s instance requires one of the following disk types: %v", instanceType, diskTypes),
			)
		}
	}
	return nil
}

func validateInstanceAndConfidentialCompute(fldPath *field.Path, instanceType string, onHostMaintenance gcp.OnHostMaintenanceType, confidentialCompute gcp.ConfidentialComputePolicy) field.ErrorList {
	allErrs := field.ErrorList{}
	if confidentialCompute == gcp.ConfidentialComputePolicy(gcp.DisabledFeature) {
		// Nothing to validate here
		return allErrs
	}

	if onHostMaintenance != gcp.OnHostMaintenanceTerminate {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("onHostMaintenance"), onHostMaintenance, fmt.Sprintf("onHostMaintenace must be set to Terminate when confidentialCompute is %s", confidentialCompute)))
	}

	machineType, _, _ := strings.Cut(instanceType, "-")
	machineSupportMatrixSelector := confidentialCompute
	if confidentialCompute == gcp.ConfidentialComputePolicy(gcp.EnabledFeature) {
		machineSupportMatrixSelector = gcp.ConfidentialComputePolicySEV
	}
	supportedMachineTypes, ok := gcp.ConfidentialComputePolicyToSupportedInstanceType[machineSupportMatrixSelector]
	if !ok {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("confidentialCompute"), confidentialCompute, fmt.Sprintf("Unknown confidential computing technology %s", confidentialCompute)))
	} else if !slices.Contains(supportedMachineTypes, machineType) {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("type"), instanceType, fmt.Sprintf("Machine type does not support a Confidential Compute value of %s. Machine types supporting %s: %s", confidentialCompute, confidentialCompute, strings.Join(supportedMachineTypes, ", "))))
	}

	return allErrs
}

// ValidateInstanceType ensures the instance type has sufficient Vcpu and Memory.
func ValidateInstanceType(client API, fieldPath *field.Path, project, region string, zones []string, diskType string, instanceType string, req resourceRequirements, arch string, onHostMaintenance string, confidentialCompute string) field.ErrorList {
	allErrs := field.ErrorList{}

	typeMeta, typeZones, err := client.GetMachineTypeWithZones(context.TODO(), project, region, instanceType)
	if err != nil {
		var gerr *googleapi.Error
		if errors.As(err, &gerr) {
			return append(allErrs, field.Invalid(fieldPath.Child("type"), instanceType, err.Error()))
		}
		return append(allErrs, field.InternalError(nil, err))
	}

	if fieldErr := validateInstanceAndDiskType(fieldPath, diskType, instanceType, arch); fieldErr != nil {
		return append(allErrs, fieldErr)
	}

	allErrs = append(allErrs,
		validateInstanceAndConfidentialCompute(
			fieldPath,
			instanceType,
			gcp.OnHostMaintenanceType(onHostMaintenance),
			gcp.ConfidentialComputePolicy(confidentialCompute),
		)...)

	userZones := sets.New(zones...)
	if len(userZones) == 0 {
		userZones = typeZones
	}

	allErrs = append(allErrs, validateDiskTypeAvailability(client, fieldPath, project, region, userZones, diskType)...)

	if diff := userZones.Difference(typeZones); len(diff) > 0 {
		errMsg := fmt.Sprintf("instance type not available in zones: %v", sets.List(diff))
		allErrs = append(allErrs, field.Invalid(fieldPath.Child("type"), instanceType, errMsg))
	}

	if typeMeta.GuestCpus < req.minimumVCpus {
		errMsg := fmt.Sprintf("instance type does not meet minimum resource requirements of %d vCPUs", req.minimumVCpus)
		allErrs = append(allErrs, field.Invalid(fieldPath.Child("type"), instanceType, errMsg))
	}
	if typeMeta.MemoryMb < req.minimumMemory {
		errMsg := fmt.Sprintf("instance type does not meet minimum resource requirements of %d MB Memory", req.minimumMemory)
		allErrs = append(allErrs, field.Invalid(fieldPath.Child("type"), instanceType, errMsg))
	}

	if arch != unknownArchitecture {
		if typeArch := mapiutil.CPUArchitecture(instanceType); string(typeArch) != arch {
			errMsg := fmt.Sprintf("instance type architecture %s does not match specified architecture %s", typeArch, arch)
			allErrs = append(allErrs, field.Invalid(fieldPath.Child("type"), instanceType, errMsg))
		}
	}

	return allErrs
}

func validateDiskTypeAvailability(client API, fieldPath *field.Path, project, region string, zones sets.Set[string], diskType string) field.ErrorList {
	allErrs := field.ErrorList{}

	if diskType == "" {
		return allErrs
	}

	dt, dtZones, err := client.GetDiskTypeWithZones(context.TODO(), project, region, diskType)
	if err != nil {
		var gerr *googleapi.Error
		if errors.As(err, &gerr) && gerr.Code < 500 {
			return append(allErrs, field.Invalid(fieldPath.Child("diskType"), diskType, err.Error()))
		}
		logrus.Warnf("could not verify disk type %s availability in %s, skipping API check: %v", diskType, region, err)
		return allErrs
	}

	if dt == nil {
		errMsg := fmt.Sprintf("disk type %s is not available in region %s", diskType, region)
		return append(allErrs, field.Invalid(fieldPath.Child("diskType"), diskType, errMsg))
	}

	if len(zones) > 0 {
		if diff := zones.Difference(dtZones); len(diff) > 0 {
			errMsg := fmt.Sprintf("disk type %s is not available in zones: %v", diskType, sets.List(diff))
			allErrs = append(allErrs, field.Invalid(fieldPath.Child("diskType"), diskType, errMsg))
		}
	}

	return allErrs
}

func validateServiceAccountPresent(client API, ic *types.InstallConfig) field.ErrorList {
	allErrs := field.ErrorList{}

	if ic.GCP.NetworkProjectID != "" {
		creds := client.GetCredentials()
		if creds != nil && creds.JSON == nil {
			if ic.ControlPlane.Platform.GCP != nil && ic.ControlPlane.Platform.GCP.ServiceAccount == "" {
				errMsg := "service account must be provided when authentication credentials do not provide a service account"
				allErrs = append(allErrs, field.Required(field.NewPath("controlPlane").Child("platform").Child("gcp").Child("serviceAccount"), errMsg))
			}
		}
	}
	return allErrs
}

// DefaultInstanceTypeForArch returns the appropriate instance type based on the target architecture.
func DefaultInstanceTypeForArch(arch types.Architecture, projectID, region string) string {
	return DefaultInstanceTypeForArchAndProjectID(arch, projectID, region)
}

// DefaultInstanceTypeForArchAndProjectID returns the appropriate instance type based on the target architecture and project ID.
// For sovereign cloud environments, it returns c3-standard-4 which is available in those regions.
// For public GCP, it returns n2-standard-4 (x86) or t2a-standard-4 (ARM64).
func DefaultInstanceTypeForArchAndProjectID(arch types.Architecture, projectID, region string) string {
	cloudEnv := gcp.GetCloudEnvironment(projectID, region)

	// Sovereign cloud uses c3-standard-4 for all architectures
	if cloudEnv == gcp.CloudEnvironmentSovereign {
		return "c3-standard-4"
	}

	// Public GCP: ARM64 uses t2a, x86 uses n2
	if arch == types.ArchitectureARM64 {
		return "t2a-standard-4"
	}
	return "n2-standard-4"
}

// validateInstanceTypes checks that the user-provided instance types are valid.
func validateInstanceTypes(client API, ic *types.InstallConfig) field.ErrorList {
	allErrs := field.ErrorList{}

	defaultInstanceType := ""
	defaultDiskType := gcp.PDSSD
	defaultOnHostMaintenance := string(gcp.OnHostMaintenanceMigrate)
	defaultConfidentialCompute := string(gcp.DisabledFeature)
	defaultZones := []string{}

	// Default requirements need to be sufficient to support Control Plane instances.
	defaultInstanceReq := controlPlaneReq
	if ic.ControlPlane != nil && ic.ControlPlane.Platform.GCP != nil && ic.ControlPlane.Platform.GCP.InstanceType != "" {
		// Default requirements can be relaxed when the controlPlane type is set explicitly.
		defaultInstanceReq = computeReq
	}

	if ic.GCP.DefaultMachinePlatform != nil {
		defaultZones = ic.GCP.DefaultMachinePlatform.Zones
		defaultInstanceType = ic.GCP.DefaultMachinePlatform.InstanceType
		if ic.GCP.DefaultMachinePlatform.DiskType != "" {
			defaultDiskType = ic.GCP.DefaultMachinePlatform.DiskType
		} else {
			defaultDiskType = gcp.DefaultDiskTypeForInstance(defaultInstanceType, ic.GCP.ProjectID, ic.GCP.Region)
		}

		if ic.GCP.DefaultMachinePlatform.OnHostMaintenance != "" {
			defaultOnHostMaintenance = ic.GCP.DefaultMachinePlatform.OnHostMaintenance
		}

		if ic.GCP.DefaultMachinePlatform.ConfidentialCompute != "" {
			defaultConfidentialCompute = ic.GCP.DefaultMachinePlatform.ConfidentialCompute
		}

		if ic.GCP.DefaultMachinePlatform.InstanceType != "" {
			allErrs = append(allErrs,
				ValidateInstanceType(
					client,
					field.NewPath("platform", "gcp", "defaultMachinePlatform"),
					ic.GCP.ProjectID,
					ic.GCP.Region,
					ic.GCP.DefaultMachinePlatform.Zones,
					defaultDiskType,
					ic.GCP.DefaultMachinePlatform.InstanceType,
					defaultInstanceReq,
					unknownArchitecture,
					defaultOnHostMaintenance,
					defaultConfidentialCompute,
				)...)
		}
	}

	zones := defaultZones
	instanceType := defaultInstanceType
	arch := types.ArchitectureAMD64
	cpDiskType := defaultDiskType
	cpOnHostMaintenance := defaultOnHostMaintenance
	cpConfidentialCompute := defaultConfidentialCompute
	if ic.ControlPlane != nil {
		arch = string(ic.ControlPlane.Architecture)
		if instanceType == "" {
			instanceType = DefaultInstanceTypeForArch(ic.ControlPlane.Architecture, ic.GCP.ProjectID, ic.GCP.Region)
		}
		if ic.ControlPlane.Platform.GCP != nil {
			if ic.ControlPlane.Platform.GCP.InstanceType != "" {
				instanceType = ic.ControlPlane.Platform.GCP.InstanceType
			}
			if len(ic.ControlPlane.Platform.GCP.Zones) > 0 {
				zones = ic.ControlPlane.Platform.GCP.Zones
			}
			if ic.ControlPlane.Platform.GCP.DiskType != "" {
				cpDiskType = ic.ControlPlane.Platform.GCP.DiskType
			} else {
				// When the user-provided instance type is not recognized and
				// the disk type is not specified, add an error asking for disk type.
				family := gcp.GetGCPInstanceFamily(instanceType)
				if _, ok := gcp.InstanceTypeToDiskTypeMap[family]; !ok {
					return append(allErrs, field.Required(
						field.NewPath("controlPlane", "diskType"),
						fmt.Sprintf("instance type %s requires a disk type to be set", instanceType),
					))
				}
				cpDiskType = gcp.DefaultDiskTypeForInstance(instanceType, ic.GCP.ProjectID, ic.GCP.Region)
			}
			if ic.ControlPlane.Platform.GCP.OnHostMaintenance != "" {
				cpOnHostMaintenance = ic.ControlPlane.Platform.GCP.OnHostMaintenance
			}
			if ic.ControlPlane.Platform.GCP.ConfidentialCompute != "" {
				cpConfidentialCompute = ic.ControlPlane.Platform.GCP.ConfidentialCompute
			}
		}
	}

	// The IOPS minimum Control plane requirements are not met for pd-standard machines.
	if cpDiskType == "pd-standard" {
		allErrs = append(allErrs,
			field.NotSupported(field.NewPath("controlPlane", "type"),
				cpDiskType,
				sets.List(gcp.ControlPlaneSupportedDisks)),
		)
	} else {
		allErrs = append(allErrs,
			ValidateInstanceType(
				client,
				field.NewPath("controlPlane", "platform", "gcp"),
				ic.GCP.ProjectID,
				ic.GCP.Region,
				zones,
				cpDiskType,
				instanceType,
				controlPlaneReq,
				arch,
				cpOnHostMaintenance,
				cpConfidentialCompute,
			)...)
	}

	for idx, compute := range ic.Compute {
		fieldPath := field.NewPath("compute").Index(idx)
		zones := defaultZones
		instanceType := defaultInstanceType
		diskType := defaultDiskType
		onHostMaintenance := defaultOnHostMaintenance
		confidentialCompute := defaultConfidentialCompute
		if instanceType == "" {
			instanceType = DefaultInstanceTypeForArch(compute.Architecture, ic.GCP.ProjectID, ic.GCP.Region)
		}
		if diskType == "" {
			diskType = gcp.PDSSD
		}
		arch := compute.Architecture
		if compute.Platform.GCP != nil {
			if compute.Platform.GCP.InstanceType != "" {
				instanceType = compute.Platform.GCP.InstanceType
			}
			if len(compute.Platform.GCP.Zones) > 0 {
				zones = compute.Platform.GCP.Zones
			}
			if compute.Platform.GCP.OnHostMaintenance != "" {
				onHostMaintenance = compute.Platform.GCP.OnHostMaintenance
			}
			if compute.Platform.GCP.ConfidentialCompute != "" {
				confidentialCompute = compute.Platform.GCP.ConfidentialCompute
			}
			if compute.Platform.GCP.DiskType != "" {
				diskType = compute.Platform.GCP.DiskType
			} else {
				// When the user-provided instance type is not recognized and
				// the disk type is not specified, add an error asking for disk type.
				family := gcp.GetGCPInstanceFamily(instanceType)
				if _, ok := gcp.InstanceTypeToDiskTypeMap[family]; !ok {
					return append(allErrs, field.Required(
						field.NewPath(fmt.Sprintf("compute[%d]", idx), "diskType"),
						fmt.Sprintf("instance type %s requires a disk type to be set", instanceType),
					))
				}
				diskType = gcp.DefaultDiskTypeForInstance(instanceType, ic.GCP.ProjectID, ic.GCP.Region)
			}
		}

		allErrs = append(allErrs,
			ValidateInstanceType(
				client,
				fieldPath.Child("platform", "gcp"),
				ic.GCP.ProjectID,
				ic.GCP.Region,
				zones,
				diskType,
				instanceType,
				computeReq,
				string(arch),
				onHostMaintenance,
				confidentialCompute,
			)...)
	}

	return allErrs
}

func validatePreexistingServiceAccount(client API, ic *types.InstallConfig) field.ErrorList {
	allErrs := field.ErrorList{}

	if ic.ControlPlane.Platform.GCP != nil && ic.ControlPlane.Platform.GCP.ServiceAccount != "" {
		fldPath := field.NewPath("controlPlane").Child("platform").Child("gcp").Child("serviceAccount")

		// The service account is required for resources in the host project.
		serviceAccount, err := client.GetServiceAccount(context.Background(), ic.GCP.ProjectID, ic.ControlPlane.Platform.GCP.ServiceAccount)
		if err != nil {
			return append(allErrs, field.InternalError(fldPath, err))
		}
		if serviceAccount == "" {
			return append(allErrs, field.NotFound(fldPath, ic.ControlPlane.Platform.GCP.ServiceAccount))
		}
	}

	return allErrs
}

// ValidatePreExistingPublicDNS ensure no pre-existing DNS record exists in the public
// DNS zone for cluster's Kubernetes API. If a PublicDNSZone is provided, the provided
// zone is verified against the BaseDomain. If no zone is provided, the base domain is
// checked for any public zone that can be used.
func ValidatePreExistingPublicDNS(client API, ic *types.InstallConfig) field.ErrorList {
	// If this is an internal cluster, this check is not necessary
	if ic.Publish == types.InternalPublishingStrategy || ic.GCP.UserProvisionedDNS == dnstypes.UserProvisionedDNSEnabled {
		return nil
	}
	allErrs := field.ErrorList{}

	zone, err := client.GetDNSZone(context.TODO(), ic.Platform.GCP.ProjectID, ic.BaseDomain, true)
	if err != nil {
		if IsNotFound(err) {
			return append(allErrs, field.NotFound(field.NewPath("baseDomain"), fmt.Sprintf("Public DNS Zone (%s/%s)", ic.Platform.GCP.ProjectID, ic.BaseDomain)))
		}
		return append(allErrs, field.InternalError(field.NewPath("baseDomain"), err))
	}

	if err := checkRecordSets(client, ic, ic.Platform.GCP.ProjectID, zone, []string{apiRecordType(ic)}); err != nil {
		allErrs = append(allErrs, err)
	}
	return allErrs
}

// ValidatePrivateDNSZone ensure no pre-existing DNS record exists in the private dns zone
// matching the name that will be used for this installation.
func ValidatePrivateDNSZone(client API, ic *types.InstallConfig) field.ErrorList {
	if ic.GCP.Network == "" || ic.GCP.NetworkProjectID == "" {
		return nil
	}
	allErrs := field.ErrorList{}

	// The private zone does NOT need to exist. When the zone does exist it will be used, but when
	// the zone does not exist one will be created with the specified zone name.
	project := ic.GCP.ProjectID
	zoneName := ""
	icdns := ic.GCP.DNS
	if icdns != nil && icdns.PrivateZone != nil {
		if icdns.PrivateZone.ProjectID != "" {
			project = icdns.PrivateZone.ProjectID
		}
		zoneName = icdns.PrivateZone.Name
	}

	// The base check will determine if any of the private zone exists with the specified base domain.
	params := []gcp.DNSZoneParams{{Project: project, IsPublic: false, BaseDomain: ic.ClusterDomain()}}
	if zoneName != "" {
		// When a private dns zone is specified in the install-config then the test should
		// determine if the private zone found is the only one matching the specified base domain.
		params = append(params, gcp.DNSZoneParams{Project: project, IsPublic: false, BaseDomain: ic.ClusterDomain(), Name: zoneName})
	}

	for _, paramSet := range params {
		zone, err := client.GetDNSZoneFromParams(context.TODO(), paramSet)
		if err != nil {
			if IsNotFound(err) {
				// Ignore the not found error, because the zone will be created in this instance.
				logrus.Debug("No private DNS Zone found")
				continue
			}
			return append(allErrs, field.Invalid(field.NewPath("baseDomain"), ic.BaseDomain, err.Error()))
		}

		// Private Zone can be nil, check to see if it was found or not
		if zone != nil {
			if icdns != nil && icdns.PrivateZone != nil && zoneName != zone.Name {
				allErrs = append(allErrs, field.Invalid(
					field.NewPath("platform").Child("gcp").Child("dns").Child("privateZone").Child("name"),
					zoneName,
					fmt.Sprintf("found existing private zone %s in project %s with DNS name %s", zone.Name, project, zone.DnsName),
				))
			} else if err := checkRecordSets(client, ic, project, zone, []string{apiRecordType(ic), apiIntRecordName(ic)}); err != nil {
				allErrs = append(allErrs, err)
			}
		}
	}
	return allErrs
}

func checkRecordSets(client API, ic *types.InstallConfig, project string, zone *dns.ManagedZone, records []string) *field.Error {
	rrSets, err := client.GetRecordSets(context.TODO(), project, zone.Name)
	if err != nil {
		return field.InternalError(field.NewPath("baseDomain"), err)
	}

	setOfReturnedRecords := sets.New[string]()
	for _, r := range rrSets {
		setOfReturnedRecords.Insert(r.Name)
	}
	preexistingRecords := sets.New[string](records...).Intersection(setOfReturnedRecords)

	if preexistingRecords.Len() > 0 {
		errMsg := fmt.Sprintf("record(s) %q already exists in DNS Zone (%s/%s) and might be in use by another cluster, please remove it to continue", sets.List(preexistingRecords), project, zone.Name)
		return field.Invalid(field.NewPath("metadata", "name"), ic.ObjectMeta.Name, errMsg)
	}
	return nil
}

// ValidateForProvisioning validates that the install config is valid for provisioning the cluster.
func ValidateForProvisioning(ic *types.InstallConfig) error {
	if ic.Platform.GCP.UserProvisionedDNS == dnstypes.UserProvisionedDNSEnabled {
		return nil
	}

	allErrs := field.ErrorList{}

	if ic.GCP.FirewallRulesManagement == gcp.UnmanagedFirewallRules && ic.GCP.Network == "" {
		// this is usually a static check, however it is validated here after the
		// create install-config process to ensure that the create install-config
		// does not fail in cases where the firewall rules management is set to
		// unmanaged when the permissions do not exist.
		allErrs = append(allErrs, field.Required(
			field.NewPath("platform").Child("gcp").Child("network"),
			"a network must be specified when firewall rules are unmanaged"),
		)
	} else if ic.GCP.FirewallRulesManagement == gcp.ManagedFirewallRules {
		projectID := ic.GCP.ProjectID
		configField := "projectID"
		if ic.GCP.NetworkProjectID != "" {
			projectID = ic.GCP.NetworkProjectID
			configField = "networkProjectID"
		}

		hasPermissions, err := HasPermission(context.TODO(), projectID, []string{
			CreateFirewallPermission,
			DeleteFirewallPermission,
			UpdateNetworksPermission,
		}, ic.GCP.Endpoint)
		if err != nil {
			allErrs = append(allErrs, field.InternalError(field.NewPath("platform").Child("gcp").Child(configField), err))
		} else if !hasPermissions {
			allErrs = append(allErrs, field.Invalid(
				field.NewPath("platform").Child("gcp").Child("firewallRulesManagement"),
				ic.GCP.FirewallRulesManagement,
				"firewall permissions are required when firewall rules management is set to Managed"))
		}
	}

	return allErrs.ToAggregate()
}

func validateProject(client API, ic *types.InstallConfig, fieldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	if ic.GCP.ProjectID != "" {
		_, err := client.GetProjectByID(context.TODO(), ic.GCP.ProjectID)
		if err != nil {
			if IsNotFound(err) {
				return append(allErrs, field.Invalid(fieldPath.Child("project"), ic.GCP.ProjectID, "invalid project ID"))
			}
			return append(allErrs, field.InternalError(fieldPath.Child("project"), err))
		}
	}

	return allErrs
}

func validateNetworkProject(client API, ic *types.InstallConfig, fieldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	if ic.GCP.NetworkProjectID != "" {
		_, err := client.GetProjectByID(context.TODO(), ic.GCP.NetworkProjectID)
		if err != nil {
			if IsNotFound(err) {
				return append(allErrs, field.Invalid(fieldPath.Child("networkProjectID"), ic.GCP.NetworkProjectID, "invalid project ID"))
			}
			return append(allErrs, field.InternalError(fieldPath.Child("networkProjectID"), err))
		}
	}

	return allErrs
}

// validateNetworks checks that the user-provided VPC is in the project and the provided subnets are valid.
func validateNetworks(client API, ic *types.InstallConfig, fieldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	networkProjectID := ic.GCP.NetworkProjectID
	if networkProjectID == "" {
		networkProjectID = ic.GCP.ProjectID
	}

	if ic.GCP.Network != "" {
		_, err := client.GetNetwork(context.TODO(), ic.GCP.Network, networkProjectID)
		if err != nil {
			return append(allErrs, field.Invalid(fieldPath.Child("network"), ic.GCP.Network, err.Error()))
		}

		subnets, err := client.GetSubnetworks(context.TODO(), ic.GCP.Network, networkProjectID, ic.GCP.Region)
		if err != nil {
			return append(allErrs, field.Invalid(fieldPath.Child("network"), ic.GCP.Network, "failed to retrieve subnets"))
		}

		allErrs = append(allErrs, validateSubnet(client, ic, fieldPath.Child("computeSubnet"), subnets, ic.GCP.ComputeSubnet)...)
		allErrs = append(allErrs, validateSubnet(client, ic, fieldPath.Child("controlPlaneSubnet"), subnets, ic.GCP.ControlPlaneSubnet)...)
	}

	return allErrs
}

func validateSubnet(client API, ic *types.InstallConfig, fieldPath *field.Path, subnets []*compute.Subnetwork, name string) field.ErrorList {
	allErrs := field.ErrorList{}

	subnet, errMsg := findSubnet(subnets, name, ic.GCP.Network, ic.GCP.Region)
	if subnet == nil {
		return append(allErrs, field.Invalid(fieldPath, name, errMsg))
	}

	subnetIP, _, err := net.ParseCIDR(subnet.IpCidrRange)
	if err != nil {
		return append(allErrs, field.Invalid(fieldPath, name, "unable to parse subnet CIDR"))
	}

	allErrs = append(allErrs, validateMachineNetworksContainIP(fieldPath, ic.Networking.MachineNetwork, name, subnetIP)...)

	// Only check the IPv6 range once the subnet is known to be dual-stack. An
	// IPv4-only subnet has no IPv6 range to check, and reporting both would be two
	// errors for one root cause.
	stackTypeErrs := validateSubnetStackType(ic.GCP.IPFamily, fieldPath, subnet)
	allErrs = append(allErrs, stackTypeErrs...)
	if len(stackTypeErrs) == 0 {
		allErrs = append(allErrs, validateSubnetIPv6CIDR(ic.GCP.IPFamily, fieldPath, ic.Networking.MachineNetwork, subnet)...)
	}

	return allErrs
}

const (
	// subnetStackTypeIPv4Only is the GCP subnetwork stack type that only supports
	// IPv4 addresses. GCP treats an unset stack type as IPV4_ONLY.
	subnetStackTypeIPv4Only = "IPV4_ONLY"

	// subnetStackTypeDualStack is the GCP subnetwork stack type that supports both
	// IPv4 and IPv6 addresses.
	subnetStackTypeDualStack = "IPV4_IPV6"

	// subnetIPv6AccessTypeExternal is the GCP subnetwork IPv6 access type for
	// subnets whose IPv6 addresses are reachable from the internet. The other
	// access type, INTERNAL, is reachable only from within the VPC.
	subnetIPv6AccessTypeExternal = "EXTERNAL"
)

// subnetStackType returns the subnet stack type, normalizing the unset value that
// older subnets can carry. GCP treats an unset stack type as IPV4_ONLY.
func subnetStackType(subnet *compute.Subnetwork) string {
	if subnet.StackType == "" {
		return subnetStackTypeIPv4Only
	}
	return subnet.StackType
}

// subnetIPv6Prefix returns the IPv6 range GCP has assigned to the subnet, or an
// empty string when it has none.
//
// The range is recorded in a different field depending on the subnet's IPv6 access
// type, so both are consulted. Subnetwork.Ipv6CidrRange looks like the obvious
// field but is documented as "[Output Only] This field is for internal use", so it
// is deliberately not used here.
func subnetIPv6Prefix(subnet *compute.Subnetwork) string {
	if subnet.Ipv6AccessType == subnetIPv6AccessTypeExternal && subnet.ExternalIpv6Prefix != "" {
		return subnet.ExternalIpv6Prefix
	}
	if subnet.InternalIpv6Prefix != "" {
		return subnet.InternalIpv6Prefix
	}
	return subnet.ExternalIpv6Prefix
}

// validateSubnetIPv6CIDR checks that the IPv6 range of a user-provided subnet falls
// within one of the configured machine networks, mirroring the existing IPv4 check.
//
// GCP, not the user, picks the IPv6 range when a subnet becomes dual-stack, so the
// machine network has to be copied from the existing subnet rather than chosen up
// front. The error says so, because an unexplained mismatch here is hard to act on.
func validateSubnetIPv6CIDR(ipFamily network.IPFamily, fieldPath *field.Path, machineNetworks []types.MachineNetworkEntry, subnet *compute.Subnetwork) field.ErrorList {
	if !ipFamily.DualStackEnabled() {
		return nil
	}

	prefix := subnetIPv6Prefix(subnet)
	if prefix == "" {
		return field.ErrorList{field.Invalid(fieldPath, subnet.Name, fmt.Sprintf("subnet has stack type %s but no IPv6 range assigned, which is required for ipFamily %s", subnetStackTypeDualStack, ipFamily))}
	}

	prefixIP, _, err := net.ParseCIDR(prefix)
	if err != nil {
		return field.ErrorList{field.Invalid(fieldPath, subnet.Name, fmt.Sprintf("unable to parse subnet IPv6 CIDR %q", prefix))}
	}

	for _, machineNetwork := range machineNetworks {
		// Skip IPv4 machine networks. net.IPNet.Contains normalizes IPv4-mapped IPv6
		// addresses, so an IPv4 entry could otherwise be reported as containing an
		// IPv6 prefix.
		if machineNetwork.CIDR.IP.To4() != nil {
			continue
		}
		if machineNetwork.CIDR.Contains(prefixIP) {
			return nil
		}
	}

	return field.ErrorList{field.Invalid(fieldPath, subnet.Name, fmt.Sprintf("subnet IPv6 CIDR range start %s is outside of the specified machine networks; GCP assigns the subnet IPv6 range, so networking.machineNetwork must include the range %s already assigned to this subnet", prefixIP, prefix))}
}

// validateSubnetStackType checks that a user-provided subnet can carry both address
// families when the cluster is configured for dual-stack. Instances in a subnet can
// only be assigned an IPv6 address when the subnet stack type is IPV4_IPV6, so an
// IPv4-only subnet would otherwise fail much later in the install, once the machines
// are being created.
//
// The compute and control plane subnets are deliberately not required to have
// matching stack types. On a dual-stack cluster both must be IPV4_IPV6 anyway, so
// the check below already rejects any mismatch. On a single-stack cluster a mismatch
// is harmless -- every NIC is IPv4-only regardless of what the subnet supports -- and
// rejecting it would break existing installs on shared VPCs where the network team
// has enabled IPv6 on some subnets for unrelated workloads.
func validateSubnetStackType(ipFamily network.IPFamily, fieldPath *field.Path, subnet *compute.Subnetwork) field.ErrorList {
	if !ipFamily.DualStackEnabled() {
		return nil
	}

	stackType := subnetStackType(subnet)
	if stackType == subnetStackTypeDualStack {
		return nil
	}

	return field.ErrorList{field.Invalid(
		fieldPath,
		subnet.Name,
		fmt.Sprintf("subnet has stack type %s, but ipFamily %s requires a subnet with stack type %s",
			stackType, ipFamily, subnetStackTypeDualStack),
	)}
}

// findSubnet checks that the subnets are in the provided VPC and region.
func findSubnet(subnets []*compute.Subnetwork, userSubnet, network, region string) (*compute.Subnetwork, string) {
	for _, vpcSubnet := range subnets {
		if userSubnet == vpcSubnet.Name {
			return vpcSubnet, ""
		}
	}
	return nil, fmt.Sprintf("could not find subnet %s in network %s and region %s", userSubnet, network, region)
}

func validateMachineNetworksContainIP(fldPath *field.Path, networks []types.MachineNetworkEntry, subnetName string, ip net.IP) field.ErrorList {
	for _, network := range networks {
		if network.CIDR.Contains(ip) {
			return nil
		}
	}
	return field.ErrorList{field.Invalid(fldPath, subnetName, fmt.Sprintf("subnet CIDR range start %s is outside of the specified machine networks", ip))}
}

// ValidateEnabledServices gets all the enabled services for a project and validate if any of the required services are not enabled.
// also warns the user if optional services are not enabled.
func ValidateEnabledServices(ctx context.Context, client API, project string) error {
	requiredServices := sets.NewString("compute.googleapis.com",
		"cloudresourcemanager.googleapis.com",
		"dns.googleapis.com",
		"iam.googleapis.com",
		"iamcredentials.googleapis.com",
		"serviceusage.googleapis.com")
	optionalServices := sets.NewString("cloudapis.googleapis.com",
		"servicemanagement.googleapis.com",
		"deploymentmanager.googleapis.com",
		"storage-api.googleapis.com",
		"storage-component.googleapis.com",
		"file.googleapis.com")
	projectServices, err := client.GetEnabledServices(ctx, project)
	if err != nil {
		if IsForbidden(err) {
			return fmt.Errorf("unable to fetch enabled services for project. Make sure 'serviceusage.googleapis.com' is enabled: %w", err)
		}
		return err
	}

	if remaining := requiredServices.Difference(sets.NewString(projectServices...)); remaining.Len() > 0 {
		return fmt.Errorf("the following required services are not enabled in this project: %s",
			strings.Join(remaining.List(), ","))
	}

	if remaining := optionalServices.Difference(sets.NewString(projectServices...)); remaining.Len() > 0 {
		logrus.Warnf("the following optional services are not enabled in this project: %s",
			strings.Join(remaining.List(), ","))
	}
	return nil
}

// ValidateProjectRegion determines whether the region is valid for the project
func validateRegion(client API, ic *types.InstallConfig, fieldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	regionFound := false

	if ic.GCP.ProjectID != "" && ic.GCP.Region != "" {
		computeRegions, err := client.GetRegions(context.TODO(), ic.GCP.ProjectID)
		if err != nil {
			return append(allErrs, field.InternalError(fieldPath.Child("project"), err))
		} else if len(computeRegions) == 0 {
			return append(allErrs, field.Invalid(fieldPath.Child("project"), ic.GCP.ProjectID, "no regions found"))
		}

		for _, region := range computeRegions {
			if regionFound = region == ic.GCP.Region; regionFound {
				break
			}
		}
	}

	if !regionFound {
		return append(allErrs, field.Invalid(fieldPath.Child("region"), ic.GCP.Region, "invalid region"))
	}
	return nil
}

// ValidateCredentialMode The presence of `authorized_user` in the credentials indicates that no service account
// was used for authentication and requires Manual credential mode.
func ValidateCredentialMode(client API, ic *types.InstallConfig) field.ErrorList {
	allErrs := field.ErrorList{}
	creds := client.GetCredentials()

	if creds.JSON != nil {
		var credsMap map[string]interface{}
		err := json.Unmarshal(creds.JSON, &credsMap)
		if err != nil {
			return append(allErrs, field.Invalid(field.NewPath("credentials").Child("JSON"), creds.JSON, "failed to unmarshal JSON credentials"))
		}

		credsType, found := credsMap["type"]
		if !found {
			return append(allErrs, field.NotFound(field.NewPath("credentials").Child("JSON").Child("type"), "failed to find credentials type"))
		}

		if credsType.(string) == string(gcp.AuthorizedUserMode) && ic.CredentialsMode != types.ManualCredentialsMode {
			errMsg := "environmental authentication is only supported with Manual credentials mode"
			return append(allErrs, field.Forbidden(field.NewPath("credentialsMode"), errMsg))
		}
	} else if creds.JSON == nil && ic.CredentialsMode != types.ManualCredentialsMode {
		errMsg := "Manual credentials mode needs to be enabled to use environmental authentication"
		return append(allErrs, field.Forbidden(field.NewPath("credentialsMode"), errMsg))
	}
	return allErrs
}

func validateZones(client API, ic *types.InstallConfig) field.ErrorList {
	allErrs := field.ErrorList{}

	zones, err := client.GetZones(context.TODO(), ic.GCP.ProjectID, ic.GCP.Region)
	if err != nil {
		return append(allErrs, field.InternalError(nil, err))
	} else if len(zones) == 0 {
		return append(allErrs, field.InternalError(nil, fmt.Errorf("failed to fetch zones, this error usually occurs if the region is not found")))
	}

	projZones := sets.New[string]()
	for _, zone := range zones {
		projZones.Insert(zone.Name)
	}

	const errMsg = "zone(s) not found in region"

	if ic.Platform.GCP.DefaultMachinePlatform != nil {
		diff := sets.New(ic.Platform.GCP.DefaultMachinePlatform.Zones...).Difference(projZones)
		if len(diff) > 0 {
			allErrs = append(allErrs, field.Invalid(field.NewPath("platform", "gcp", "defaultMachinePlatform", "zones"), sets.List(diff), errMsg))
		}
	}

	if ic.ControlPlane != nil && ic.ControlPlane.Platform.GCP != nil {
		diff := sets.New(ic.ControlPlane.Platform.GCP.Zones...).Difference(projZones)
		if len(diff) > 0 {
			allErrs = append(allErrs, field.Invalid(field.NewPath("controlPlane", "platform", "gcp", "zones"), sets.List(diff), errMsg))
		}
	}

	for idx, compute := range ic.Compute {
		fldPath := field.NewPath("compute").Index(idx)
		if compute.Platform.GCP != nil {
			diff := sets.New(compute.Platform.GCP.Zones...).Difference(projZones)
			if len(diff) > 0 {
				allErrs = append(allErrs, field.Invalid(fldPath.Child("platform", "gcp", "zones"), sets.List(diff), errMsg))
			}
		}
	}

	return allErrs
}

func validateMarketplaceImages(client API, ic *types.InstallConfig) field.ErrorList {
	allErrs := field.ErrorList{}

	const errorMessage string = "could not find the boot image: %v"
	var err error
	var defaultImage *compute.Image
	var defaultOsImage *gcp.OSImage

	if ic.GCP.DefaultMachinePlatform != nil && ic.GCP.DefaultMachinePlatform.OSImage != nil {
		defaultOsImage = ic.GCP.DefaultMachinePlatform.OSImage
		defaultImage, err = client.GetImage(context.TODO(), defaultOsImage.Name, defaultOsImage.Project)
		if err != nil {
			allErrs = append(allErrs, field.Invalid(field.NewPath("platform", "gcp", "defaultMachinePlatform", "osImage"), *defaultOsImage, fmt.Sprintf(errorMessage, err)))
		}
	}

	if ic.ControlPlane != nil {
		image := defaultImage
		osImage := defaultOsImage
		if ic.ControlPlane.Platform.GCP != nil && ic.ControlPlane.Platform.GCP.OSImage != nil {
			osImage = ic.ControlPlane.Platform.GCP.OSImage
			image, err = client.GetImage(context.TODO(), osImage.Name, osImage.Project)
			if err != nil {
				allErrs = append(allErrs, field.Invalid(field.NewPath("controlPlane", "platform", "gcp", "osImage"), *osImage, fmt.Sprintf(errorMessage, err)))
			}
		}
		if image != nil {
			if errMsg := checkArchitecture(image.Architecture, ic.ControlPlane.Architecture, "controlPlane"); errMsg != "" {
				allErrs = append(allErrs, field.Invalid(field.NewPath("controlPlane", "platform", "gcp", "osImage"), *osImage, errMsg))
			}
		}
	}

	for idx, compute := range ic.Compute {
		image := defaultImage
		osImage := defaultOsImage
		fieldPath := field.NewPath("compute").Index(idx)
		if compute.Platform.GCP != nil && compute.Platform.GCP.OSImage != nil {
			osImage = compute.Platform.GCP.OSImage
			image, err = client.GetImage(context.TODO(), osImage.Name, osImage.Project)
			if err != nil {
				allErrs = append(allErrs, field.Invalid(fieldPath.Child("platform", "gcp", "osImage"), *osImage, fmt.Sprintf(errorMessage, err)))
			}
		}
		if image != nil {
			if errMsg := checkArchitecture(image.Architecture, compute.Architecture, "compute"); errMsg != "" {
				allErrs = append(allErrs, field.Invalid(fieldPath.Child("platform", "gcp", "osImage"), *osImage, errMsg))
			}
		}
	}

	return allErrs
}

func checkArchitecture(imageArch string, icArch types.Architecture, role string) string {
	const unspecifiedArch string = "ARCHITECTURE_UNSPECIFIED"
	// The possible architecture names from image.Architecture are of type string hence we cannot directly obtain the possible values
	// In the docs the possible values are ARM64, X86_64, and ARCHITECTURE_UNSPECIFIED
	// There is no simple translation between the architecture values from Google and the architecture names used in the install config so a map is used
	var (
		translateArchName = map[string]types.Architecture{
			"ARM64":  types.ArchitectureARM64,
			"X86_64": types.ArchitectureAMD64,
		}
	)

	if imageArch == "" || imageArch == unspecifiedArch {
		logrus.Warn(fmt.Sprintf("Boot image architecture is unspecified and might not be compatible with %s %s nodes", icArch, role))
	} else if translateArchName[imageArch] != icArch {
		return fmt.Sprintf("image architecture %s does not match %s node architecture %s", imageArch, role, icArch)
	}
	return ""
}

// validateUserTags check for existence and accessibility of user-defined tags and persists
// validated tags in-memory.
func validateUserTags(client API, projectID string, userTags []gcp.UserTag) error {
	return NewTagManager(client).validateAndPersistUserTags(context.Background(), projectID, userTags)
}

// validateKMSKeyReference validates a KMS key reference by checking if the key ring exists.
// Returns a field.Error on failure, or nil on success.
// The defaultProjectID is used if the kmsKeyRef.ProjectID is empty.
func validateKMSKeyReference(client API, kmsKeyRef *gcp.KMSKeyReference, defaultProjectID string, fldPath *field.Path) *field.Error {
	if kmsKeyRef == nil {
		return nil
	}

	// Create a copy with the project ID filled in if not specified
	kmsKeyRefCopy := *kmsKeyRef
	if kmsKeyRefCopy.ProjectID == "" {
		kmsKeyRefCopy.ProjectID = defaultProjectID
	}

	if _, err := client.GetKeyRing(context.TODO(), &kmsKeyRefCopy); err != nil {
		return field.Invalid(fldPath.Child("keyRing"), kmsKeyRef.KeyRing, err.Error())
	}
	return nil
}

// validatePlatformKMSKeys checks for encryption keys for all the machine pools. The encryption key rings are
// checked against the API for validity/availability.
func validatePlatformKMSKeys(client API, ic *types.InstallConfig) field.ErrorList {
	allErrs := field.ErrorList{}
	platformPath := field.NewPath("platform", "gcp")

	cp := ic.ControlPlane
	validatedControlPlaneKey := false
	if cp != nil && cp.Platform.GCP != nil && cp.Platform.GCP.OSDisk.EncryptionKey != nil && cp.Platform.GCP.OSDisk.EncryptionKey.KMSKey != nil {
		if err := validateKMSKeyReference(client, cp.Platform.GCP.OSDisk.EncryptionKey.KMSKey, ic.GCP.ProjectID, field.NewPath("controlPlane", "platform", "gcp", "osDisk", "encryptionKey", "kmsKey")); err != nil {
			return append(allErrs, err)
		}
		validatedControlPlaneKey = true
	}

	validatedComputeKeys := false
	for idx, mp := range ic.Compute {
		if mp.Platform.GCP != nil && mp.Platform.GCP.OSDisk.EncryptionKey != nil && mp.Platform.GCP.OSDisk.EncryptionKey.KMSKey != nil {
			if err := validateKMSKeyReference(client, mp.Platform.GCP.OSDisk.EncryptionKey.KMSKey, ic.GCP.ProjectID, field.NewPath("compute").Index(idx).Child("platform", "gcp", "osDisk", "encryptionKey", "kmsKey")); err != nil {
				allErrs = append(allErrs, err)
			} else {
				validatedComputeKeys = true
			}
		}
	}

	defaultMp := ic.GCP.DefaultMachinePlatform
	if defaultMp != nil && defaultMp.OSDisk.EncryptionKey != nil && defaultMp.OSDisk.EncryptionKey.KMSKey != nil {
		fldPath := platformPath.Child("defaultMachinePlatform", "osDisk", "encryptionKey", "kmsKey")

		// When the Default Machine Platform KMS key is present, the key is used for bucket encryption; also propagates
		// to disk encryption for pools without an explicit key. Global KMS key locations are not allowed because
		// GCS bucket encryption does not support global keys.
		kmsKeyRef := defaultMp.OSDisk.EncryptionKey.KMSKey
		if strings.EqualFold(kmsKeyRef.Location, "global") {
			return append(allErrs, field.Invalid(fldPath.Child("location"), kmsKeyRef.Location,
				fmt.Sprintf("KMS key %q has a global location which is not supported for storage buckets; "+
					"the defaultMachinePlatform KMS key is used for all machines as well as the bootstrap ignition and "+
					"image registry buckets and must have a regional location; "+
					"global KMS keys may be used with the compute and control-plane machine pools", kmsKeyRef.Name)))
		}

		if err := validateKMSKeyReference(client, defaultMp.OSDisk.EncryptionKey.KMSKey, ic.GCP.ProjectID, fldPath); err != nil {
			if validatedControlPlaneKey && (validatedComputeKeys && len(allErrs) == 0) {
				logrus.Warn("defaultMachinePlatform.osDisk.encryptionKey.kmsKey is not valid, but compute and control plane keys are valid")
			} else {
				return append(allErrs, err)
			}
		}
	}

	return allErrs
}

// validateKMSKeyServiceAgentAccess checks that Google-managed service agents
// have the CryptoKey Encrypter/Decrypter role on configured KMS keys.
// The Compute Engine service agent needs access on every KMS key used for disk
// encryption (controlPlane, compute, and defaultMachinePlatform). The Cloud
// Storage service agent additionally needs access on the defaultMachinePlatform
// key, which is used for bootstrap GCS bucket encryption.
func validateKMSKeyServiceAgentAccess(client API, ic *types.InstallConfig) field.ErrorList {
	projectID := ic.GCP.ProjectID
	platformPath := field.NewPath("platform", "gcp")

	type kmsKeyEntry struct {
		key     *gcp.KMSKeyReference
		fldPath *field.Path
		needGCS bool
	}

	var keys []kmsKeyEntry

	if defaultMp := ic.GCP.DefaultMachinePlatform; defaultMp != nil &&
		defaultMp.OSDisk.EncryptionKey != nil &&
		defaultMp.OSDisk.EncryptionKey.KMSKey != nil {
		keys = append(keys, kmsKeyEntry{
			key:     defaultMp.OSDisk.EncryptionKey.KMSKey,
			fldPath: platformPath.Child("defaultMachinePlatform", "osDisk", "encryptionKey", "kmsKey"),
			needGCS: true,
		})
	}

	if cp := ic.ControlPlane; cp != nil &&
		cp.Platform.GCP != nil &&
		cp.Platform.GCP.OSDisk.EncryptionKey != nil &&
		cp.Platform.GCP.OSDisk.EncryptionKey.KMSKey != nil {
		keys = append(keys, kmsKeyEntry{
			key:     cp.Platform.GCP.OSDisk.EncryptionKey.KMSKey,
			fldPath: field.NewPath("controlPlane", "platform", "gcp", "osDisk", "encryptionKey", "kmsKey"),
		})
	}

	for idx, mp := range ic.Compute {
		if mp.Platform.GCP != nil &&
			mp.Platform.GCP.OSDisk.EncryptionKey != nil &&
			mp.Platform.GCP.OSDisk.EncryptionKey.KMSKey != nil {
			keys = append(keys, kmsKeyEntry{
				key:     mp.Platform.GCP.OSDisk.EncryptionKey.KMSKey,
				fldPath: field.NewPath("compute").Index(idx).Child("platform", "gcp", "osDisk", "encryptionKey", "kmsKey"),
			})
		}
	}

	if len(keys) == 0 {
		return nil
	}

	project, err := client.GetProjectByID(context.TODO(), projectID)
	if err != nil {
		logrus.Warnf("Could not verify KMS key service agent access: failed to get project: %v", err)
		return nil
	}

	projectNumber := strings.TrimPrefix(project.Name, "projects/")

	domainSuffix := ""
	if parts := strings.SplitN(projectID, ":", 2); len(parts) == 2 && gcp.GetCloudEnvironment(projectID, ic.GCP.Region) == gcp.CloudEnvironmentSovereign {
		domainSuffix = "." + parts[0] + "-system"
	}
	computeAgent := fmt.Sprintf("serviceAccount:service-%s@compute-system%s.iam.gserviceaccount.com", projectNumber, domainSuffix)
	gcsAgent := fmt.Sprintf("serviceAccount:service-%s@gs-project-accounts%s.iam.gserviceaccount.com", projectNumber, domainSuffix)

	allErrs := field.ErrorList{}
	for _, entry := range keys {
		policy, err := client.GetKMSCryptoKeyIamPolicy(context.TODO(), entry.key, projectID)
		if err != nil {
			logrus.Warnf("Could not verify KMS key service agent access for %s: %v",
				gcp.FormatKMSKeyResourcePath(entry.key, projectID), err)
			continue
		}

		keyProject := projectID
		if entry.key.ProjectID != "" {
			keyProject = entry.key.ProjectID
		}
		keyPath := gcp.FormatKMSKeyResourcePath(entry.key, projectID)

		for _, agent := range []struct {
			name   string
			member string
			needed bool
		}{
			{"Compute Engine", computeAgent, true},
			{"Cloud Storage", gcsAgent, entry.needGCS},
		} {
			if !agent.needed {
				continue
			}
			if !kmsKeyPolicyHasMember(policy, "roles/cloudkms.cryptoKeyEncrypterDecrypter", agent.member) {
				allErrs = append(allErrs, field.Invalid(entry.fldPath, keyPath,
					fmt.Sprintf("the %s service agent (%s) does not have roles/cloudkms.cryptoKeyEncrypterDecrypter on this key; "+
						"grant it with: gcloud kms keys add-iam-policy-binding %s --keyring=%s --location=%s --project=%s "+
						"--member=%s --role=roles/cloudkms.cryptoKeyEncrypterDecrypter",
						agent.name, agent.member, entry.key.Name, entry.key.KeyRing, entry.key.Location,
						keyProject, agent.member)))
			}
		}
	}

	return allErrs
}

// kmsKeyPolicyHasMember returns true if the IAM policy contains a binding
// with the given role that includes the specified member.
func kmsKeyPolicyHasMember(policy *iampb.Policy, role, member string) bool {
	for _, binding := range policy.Bindings {
		if binding.Role != role {
			continue
		}
		for _, m := range binding.Members {
			if m == member {
				return true
			}
		}
	}
	return false
}

// validateServiceEndpointOverride validates the endpoint that is provided by the user.
func validateServiceEndpointOverride(client API, ic *types.InstallConfig, fieldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	if ic.GCP.Endpoint == nil {
		return nil
	}

	if gcp.GetCloudEnvironment(ic.GCP.ProjectID, ic.GCP.Region) == gcp.CloudEnvironmentSovereign {
		// Custom endpoints are not supported for sovereign clouds
		return append(allErrs, field.Forbidden(fieldPath.Child("endpoint").Child("name"), "endpoint overrides are not supported in sovereign clouds"))
	}

	endpoint, err := client.GetPrivateServiceConnectEndpoint(context.Background(), ic.GCP.ProjectID, ic.GCP.Endpoint)
	if err != nil || endpoint == nil {
		return append(allErrs, field.NotFound(fieldPath.Child("endpoint").Child("name"), ic.GCP.Endpoint.Name))
	}
	network := ""
	if parts := strings.Split(endpoint.Network, "/"); len(parts) > 0 {
		network = parts[len(parts)-1]
	}
	if network != ic.GCP.Network {
		errMsg := fmt.Sprintf("psc endpoint %s is on the %s network, but user supplied %s", endpoint.Name, network, ic.GCP.Network)
		return append(allErrs, field.Invalid(fieldPath.Child("endpoint").Child("name"), ic.GCP.Endpoint.Name, errMsg))
	}

	return allErrs
}
