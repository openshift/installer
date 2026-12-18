package validation

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	armcompute "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/sirupsen/logrus"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation/field"
	capz "sigs.k8s.io/cluster-api-provider-azure/api/v1beta1"

	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/azure"
	"github.com/openshift/installer/pkg/types/azure/defaults"
)

const (
	enabled = "Enabled"

	// ultraSSDStorageAccountType is the data disk SKU that Azure will only
	// attach to a VM created with the UltraSSD capability.
	ultraSSDStorageAccountType = "UltraSSD_LRS"
)

var (
	validSecurityEncryptionTypes = map[azure.SecurityEncryptionTypes]bool{
		azure.SecurityEncryptionTypesVMGuestStateOnly:     true,
		azure.SecurityEncryptionTypesDiskWithVMGuestState: true,
	}

	validSecurityEncryptionTypeValues = func() []string {
		v := make([]string, 0, len(validSecurityEncryptionTypes))
		for n := range validSecurityEncryptionTypes {
			v = append(v, string(n))
		}
		sort.Strings(v)
		return v
	}()

	// validDataDiskStorageAccountTypes is the set of SKUs Azure accepts for a
	// managed data disk. It is taken from the SDK rather than written out by
	// hand so that it keeps up with SDK bumps. Note this is deliberately wider
	// than the enum the Machine API declares for its data disks: that enum is
	// not enforced, because providerSpec is preserved as unstructured, and
	// StandardSSD_LRS is already in use.
	validDataDiskStorageAccountTypes = func() sets.Set[string] {
		v := sets.New[string]()
		for _, t := range armcompute.PossibleDiskStorageAccountTypesValues() {
			v.Insert(string(t))
		}
		return v
	}()

	// validDataDiskCachingTypes is the set of caching modes Azure accepts for a
	// managed data disk, taken from the SDK for the same reason as the SKUs above.
	validDataDiskCachingTypes = func() sets.Set[string] {
		v := sets.New[string]()
		for _, t := range armcompute.PossibleCachingTypesValues() {
			v.Insert(string(t))
		}
		return v
	}()

	// dataDiskNameSuffixRegexp matches the characters Azure allows in the
	// suffix of a managed data disk name: the disk is named
	// <machineName>_<nameSuffix>, and Azure admits alphanumerics, '_', '.'
	// and '-' there, ending with an alphanumeric or '_'.
	dataDiskNameSuffixRegexp = regexp.MustCompile(`^[A-Za-z0-9_.-]*[A-Za-z0-9_]$`)
)

// maxDataDiskNameSuffixLength bounds a data disk's nameSuffix so that the disk
// resource names built from it stay within Azure's limits. Azure names a
// managed data disk <machineName>_<nameSuffix>: disk names are at most 80
// characters and VM names at most 64, leaving at most 80 - 1 - 64 = 15
// characters for the suffix. The bound also covers the platformDiskID of the
// diskSetup entries paired with a data disk: each entry must carry its disk's
// nameSuffix as the ID, so an over-length ID is rejected through the suffix
// it has to match.
const maxDataDiskNameSuffixLength = 15

// The size bounds Cluster API Provider Azure admits for a data disk. CAPZ
// creates the control plane machines at install time and rejects other sizes
// only then, after infrastructure provisioning has started. Compute machines
// are created by the Machine API, which defers to Azure's per-SKU limits.
const (
	minControlPlaneDataDiskSizeGB = 4
	maxControlPlaneDataDiskSizeGB = 32767
)

// ValidateMachinePool checks that the specified machine pool is valid.
// nolint:gocyclo
func ValidateMachinePool(p *azure.MachinePool, poolName string, platform *azure.Platform, pool *types.MachinePool, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	if p.OSDisk.DiskSizeGB < 0 {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("diskSizeGB"), p.OSDisk.DiskSizeGB, "Storage DiskSizeGB must be positive"))
	} else if platform.CloudName == azure.StackCloud && p.OSDisk.DiskSizeGB != 0 && (p.OSDisk.DiskSizeGB < defaults.AzurestackMinimumDiskSize || p.OSDisk.DiskSizeGB > defaults.AzurestackMaximumDiskSize) {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("diskSizeGB"), p.OSDisk.DiskSizeGB, "Storage DiskSizeGB must be between 128 and 1023 inclusive for Azure Stack"))
	}

	if p.OSDisk.DiskType != "" {
		diskTypes := sets.NewString(
			"StandardSSD_LRS",
			// "UltraSSD_LRS" needs azure terraform version 2.0
			"Premium_LRS")
		// The control plane cannot use Standard_LRS. Don't let the default machine pool specify "Standard_LRS" either.
		if poolName != "" && poolName != "master" {
			diskTypes.Insert("Standard_LRS")
		}

		if !diskTypes.Has(p.OSDisk.DiskType) {
			allErrs = append(allErrs, field.NotSupported(fldPath.Child("diskType"), p.OSDisk.DiskType, diskTypes.List()))
		}
	}

	if p.UltraSSDCapability != "" {
		ultraSSDCapabilities := sets.NewString("Enabled", "Disabled")
		if !ultraSSDCapabilities.Has(p.UltraSSDCapability) {
			allErrs = append(allErrs,
				field.NotSupported(fldPath.Child("ultraSSDCapability"),
					p.UltraSSDCapability, ultraSSDCapabilities.List()))
		}
	}

	allErrs = append(allErrs, ValidateEncryptionAtHost(p, platform.CloudName, fldPath)...)
	if p.OSDisk.DiskEncryptionSet != nil {
		allErrs = append(allErrs, ValidateDiskEncryption(p, platform.CloudName, fldPath)...)
	}

	allErrs = append(allErrs, validateSecurityProfile(p, platform.CloudName, fldPath)...)

	if p.VMNetworkingType != "" {
		acceleratedNetworkingOptions := sets.NewString(string(azure.VMnetworkingTypeAccelerated), string(azure.VMNetworkingTypeBasic))
		if !acceleratedNetworkingOptions.Has(p.VMNetworkingType) {
			allErrs = append(allErrs,
				field.NotSupported(fldPath.Child("acceleratedNetworking"),
					p.VMNetworkingType, acceleratedNetworkingOptions.List()))
		}
	}

	if p.BootDiagnostics != nil {
		validValues := sets.NewString(string(capz.DisabledDiagnosticsStorage), string(capz.ManagedDiagnosticsStorage), string(capz.UserManagedDiagnosticsStorage))
		if !validValues.Has(string(p.BootDiagnostics.Type)) {
			allErrs = append(allErrs, field.NotSupported(fldPath.Child("bootDiagnostics").Child("type"), p.BootDiagnostics.Type, validValues.List()))
		}
		if p.BootDiagnostics.Type == capz.ManagedDiagnosticsStorage && platform.CloudName == azure.StackCloud {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("bootDiagnostics").Child("StorageAccountURI"), p.BootDiagnostics.Type, "managed type not supported by azure stack. Use UserManaged instead."))
		}
		if p.BootDiagnostics.Type != capz.UserManagedDiagnosticsStorage {
			if p.BootDiagnostics.ResourceGroup != "" {
				allErrs = append(allErrs, field.Invalid(fldPath.Child("bootDiagnostics").Child("ResourceGroup"), p.BootDiagnostics.ResourceGroup, "resourceGroup can only be specified if type is set to UserManaged."))
			}
			if p.BootDiagnostics.StorageAccountName != "" {
				allErrs = append(allErrs, field.Invalid(fldPath.Child("bootDiagnostics").Child("StorageAccountName"), p.BootDiagnostics.StorageAccountName, "storageAccountName can only be specified if type is set to UserManaged."))
			}
		} else if p.BootDiagnostics.Type == capz.UserManagedDiagnosticsStorage {
			if p.BootDiagnostics.ResourceGroup == "" {
				allErrs = append(allErrs, field.Invalid(fldPath.Child("bootDiagnostics").Child("ResourceGroup"), p.BootDiagnostics.ResourceGroup, "resourceGroup must be specified if type is set to UserManaged."))
			}
			if p.BootDiagnostics.StorageAccountName == "" {
				allErrs = append(allErrs, field.Invalid(fldPath.Child("bootDiagnostics").Child("StorageAccountName"), p.BootDiagnostics.StorageAccountName, "storageAccountName must be specified if type is set to UserManaged."))
			}
		}
	}

	// dataDisks in defaultMachinePool is unsupported
	if poolName == "" {
		if len(p.DataDisks) > 0 {
			var dataDiskNames []string
			for _, d := range p.DataDisks {
				dataDiskNames = append(dataDiskNames, d.NameSuffix)
			}

			allErrs = append(allErrs, field.Invalid(fldPath.Child("dataDisks"), strings.Join(dataDiskNames, ","), "not allowed on default machine pool, use dataDisks compute and controlPlane only"))
		}
	}

	if len(p.DataDisks) > 0 {
		if platform.CloudName == azure.StackCloud {
			allErrs = append(allErrs, field.Forbidden(fldPath.Child("dataDisks"),
				fmt.Sprintf("data disks are not supported on %s", azure.StackCloud)))
		} else {
			allErrs = append(allErrs, validateDataDisk(p, poolName, platform, fldPath.Child("dataDisks"))...)
		}
	}

	// Checked whenever diskSetup is set rather than only alongside dataDisks: a
	// diskSetup entry with no disk to pair should fail validations.
	if pool != nil && len(pool.DiskSetup) != 0 {
		allErrs = append(allErrs, validateDataDiskSetup(p, pool, fldPath.Child("dataDisks"))...)
	}

	allErrs = append(allErrs, validateOSImage(p, fldPath)...)
	allErrs = append(allErrs, validateIdentity(poolName, p, fldPath.Child("identity"))...)
	allErrs = append(allErrs, validateCapacityReservationGroup(p.CapacityReservationGroup, platform.CloudName, fldPath.Child("capacityReservationGroup"))...)

	return allErrs
}

func validateCapacityReservationGroup(group *azure.CapacityReservationGroup, cloudName azure.CloudEnvironment, fldPath *field.Path) field.ErrorList {
	if group == nil {
		return nil
	}
	if cloudName == azure.StackCloud {
		return field.ErrorList{field.Forbidden(fldPath, "capacity reservation groups are not supported on Azure Stack")}
	}

	allErrs := field.ErrorList{}
	// SubscriptionID is optional: when omitted it defaults to the cluster subscription.
	if group.SubscriptionID != "" && !RxSubscriptionID.MatchString(group.SubscriptionID) {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("subscriptionId"), group.SubscriptionID, "invalid subscription ID format"))
	}
	if !RxResourceGroup.MatchString(group.ResourceGroup) {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("resourceGroup"), group.ResourceGroup, "invalid resource group format"))
	}
	if !RxCapacityReservationGroupName.MatchString(group.Name) {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("name"), group.Name, "invalid capacity reservation group name format"))
	}
	return allErrs
}

func validateDataDiskSetup(azurePool *azure.MachinePool, pool *types.MachinePool, fldPath *field.Path) field.ErrorList {
	var allErrs field.ErrorList

	// Azure pairs the Nth diskSetup entry with the Nth dataDisk, so a diskSetup
	// entry past the end of dataDisks has no disk to configure and would be dropped
	// during generation without a word. Having more dataDisks than diskSetup
	// entries is fine: those disks are attached but left unpartitioned.
	if len(azurePool.DataDisks) < len(pool.DiskSetup) {
		allErrs = append(allErrs, field.Invalid(fldPath, len(azurePool.DataDisks),
			fmt.Sprintf("each diskSetup entry configures the dataDisk at the same index; diskSetup length is %d but dataDisks length is %d, so the extra diskSetup entries would be silently ignored",
				len(pool.DiskSetup), len(azurePool.DataDisks))))
		// return early if disksetup and datadisks don't match lengths
		return allErrs
	}

	for i, setup := range pool.DiskSetup {
		d := azurePool.DataDisks[i]
		switch setup.Type {
		case types.Etcd:
			if setup.Etcd != nil && setup.Etcd.PlatformDiskID != d.NameSuffix {
				allErrs = append(allErrs, field.Invalid(fldPath.Index(i).Child("nameSuffix"), d.NameSuffix, fmt.Sprintf("does not match etcd platformDiskID %q", setup.Etcd.PlatformDiskID)))
			}
		case types.Swap:
			if setup.Swap != nil && setup.Swap.PlatformDiskID != d.NameSuffix {
				allErrs = append(allErrs, field.Invalid(fldPath.Index(i).Child("nameSuffix"), d.NameSuffix, fmt.Sprintf("does not match swap platformDiskID %q", setup.Swap.PlatformDiskID)))
			}
		case types.UserDefined:
			if setup.UserDefined != nil && setup.UserDefined.PlatformDiskID != d.NameSuffix {
				allErrs = append(allErrs, field.Invalid(fldPath.Index(i).Child("nameSuffix"), d.NameSuffix, fmt.Sprintf("does not match user defined platformDiskID %q", setup.UserDefined.PlatformDiskID)))
			}
		}
	}

	return allErrs
}

func validateOSImage(p *azure.MachinePool, fldPath *field.Path) field.ErrorList {
	var allErrs field.ErrorList

	osImageFldPath := fldPath.Child("osImage")

	emptyOSImage := azure.OSImage{}
	if p.OSImage != emptyOSImage {
		if p.OSImage.Plan != "" {
			planOptions := sets.NewString(
				string(azure.ImageNoPurchasePlan),
				string(azure.ImageWithPurchasePlan),
			)
			if !planOptions.Has(string(p.OSImage.Plan)) {
				allErrs = append(allErrs, field.NotSupported(osImageFldPath.Child("plan"), p.OSImage.Plan, planOptions.List()))
			}
		}
		if p.OSImage.Publisher == "" {
			allErrs = append(allErrs, field.Required(osImageFldPath.Child("publisher"), "must specify publisher for the OS image"))
		}
		if p.OSImage.Offer == "" {
			allErrs = append(allErrs, field.Required(osImageFldPath.Child("offer"), "must specify offer for the OS image"))
		}
		if p.OSImage.SKU == "" {
			allErrs = append(allErrs, field.Required(osImageFldPath.Child("sku"), "must specify SKU for the OS image"))
		}
		if p.OSImage.Version == "" {
			allErrs = append(allErrs, field.Required(osImageFldPath.Child("version"), "must specify version for the OS image"))
		}
	}

	return allErrs
}

func validateSecurityProfile(p *azure.MachinePool, cloudName azure.CloudEnvironment, fieldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if p.Settings == nil {
		if p.OSDisk.SecurityProfile == nil {
			return errs
		}
		// On Azure Stack, settings.securityType is unsupported, so ask the user to remove securityProfile instead.
		if cloudName == azure.StackCloud {
			return append(errs, field.Forbidden(fieldPath.Child("osDisk").Child("securityProfile"),
				fmt.Sprintf("osDisk.securityProfile must be removed; security profiles are not supported on %s", azure.StackCloud)))
		}
		return append(errs, field.Required(fieldPath.Child("settings"),
			fmt.Sprintf("settings with securityType %s should be set when osDisk.securityProfile is defined",
				azure.SecurityTypesConfidentialVM)))
	}

	if p.OSDisk.SecurityProfile != nil &&
		p.OSDisk.SecurityProfile.DiskEncryptionSet != nil &&
		p.OSDisk.SecurityProfile.SecurityEncryptionType == "" {
		securityProfileFieldPath := fieldPath.Child("osDisk").Child("securityProfile")
		return append(errs, field.Required(securityProfileFieldPath.Child("securityEncryptionType"),
			"securityEncryptionType should be set when diskEncryptionSet is configured."))
	}

	if cloudName == azure.StackCloud {
		return append(errs, field.Invalid(fieldPath.Child("settings").Child("securityType"),
			p.Settings.SecurityType,
			fmt.Sprintf("the securityType field is not supported on %s.", azure.StackCloud)))
	}

	if p.OSDisk.SecurityProfile != nil && p.Settings.SecurityType != azure.SecurityTypesConfidentialVM {
		return append(errs, field.Forbidden(fieldPath.Child("osDisk").Child("securityProfile"),
			fmt.Sprintf("must be removed unless settings.securityType is %s", azure.SecurityTypesConfidentialVM)))
	}

	switch p.Settings.SecurityType {
	case azure.SecurityTypesConfidentialVM:
		if p.OSDisk.SecurityProfile == nil || p.OSDisk.SecurityProfile.SecurityEncryptionType == "" {
			securityProfileFieldPath := fieldPath.Child("osDisk").Child("securityProfile")
			return append(errs, field.Required(securityProfileFieldPath.Child("securityEncryptionType"),
				fmt.Sprintf("securityEncryptionType should be set when securityType is set to %s.",
					azure.SecurityTypesConfidentialVM)))
		}

		if !validSecurityEncryptionTypes[p.OSDisk.SecurityProfile.SecurityEncryptionType] {
			securityProfileFieldPath := fieldPath.Child("osDisk").Child("securityProfile")
			return append(errs, field.NotSupported(securityProfileFieldPath.Child("securityEncryptionType"),
				p.OSDisk.SecurityProfile.SecurityEncryptionType, validSecurityEncryptionTypeValues))
		}

		if p.Settings.ConfidentialVM == nil {
			return append(errs, field.Required(fieldPath.Child("settings").Child("confidentialVM"),
				fmt.Sprintf("confidentialVM should be set when securityType is set to %s.",
					azure.SecurityTypesConfidentialVM)))
		}

		if p.Settings.ConfidentialVM.UEFISettings == nil {
			return append(errs, field.Required(fieldPath.Child("settings").Child("confidentialVM").Child("uefiSettings"),
				fmt.Sprintf("uefiSettings should be set when securityType is set to %s.",
					azure.SecurityTypesConfidentialVM)))
		}

		if p.Settings.ConfidentialVM.UEFISettings.VirtualizedTrustedPlatformModule != nil &&
			*p.Settings.ConfidentialVM.UEFISettings.VirtualizedTrustedPlatformModule != enabled {
			uefiSettingsFieldPath := fieldPath.Child("settings").Child("confidentialVM").Child("uefiSettings")
			return append(errs, field.Invalid(uefiSettingsFieldPath.Child("virtualizedTrustedPlatformModule"),
				*p.Settings.ConfidentialVM.UEFISettings.VirtualizedTrustedPlatformModule,
				fmt.Sprintf("virtualizedTrustedPlatformModule should be enabled when securityType is set to %s.",
					azure.SecurityTypesConfidentialVM)))
		}

		if p.OSDisk.SecurityProfile.SecurityEncryptionType == azure.SecurityEncryptionTypesDiskWithVMGuestState {
			if p.EncryptionAtHost {
				return append(errs, field.Invalid(fieldPath.Child("encryptionAtHost"), p.EncryptionAtHost,
					fmt.Sprintf("encryptionAtHost cannot be set to true when securityEncryptionType is set to %s.",
						azure.SecurityEncryptionTypesDiskWithVMGuestState)))
			}

			if p.Settings.ConfidentialVM.UEFISettings.SecureBoot != nil &&
				*p.Settings.ConfidentialVM.UEFISettings.SecureBoot != enabled {
				uefiSettingsFieldPath := fieldPath.Child("settings").Child("confidentialVM").Child("uefiSettings")
				return append(errs, field.Invalid(uefiSettingsFieldPath.Child("secureBoot"),
					*p.Settings.ConfidentialVM.UEFISettings.SecureBoot,
					fmt.Sprintf("secureBoot should be enabled when securityEncryptionType is set to %s.",
						azure.SecurityEncryptionTypesDiskWithVMGuestState)))
			}
		}
	case azure.SecurityTypesTrustedLaunch:
		if p.Settings.TrustedLaunch == nil {
			return append(errs, field.Required(fieldPath.Child("settings").Child("trustedLaunch"),
				fmt.Sprintf("trustedLaunch should be set when securityType is set to %s.",
					azure.SecurityTypesTrustedLaunch)))
		}
	default:
		if p.OSDisk.SecurityProfile != nil && p.OSDisk.SecurityProfile.SecurityEncryptionType != "" {
			return append(errs, field.Invalid(fieldPath.Child("settings").Child("securityType"),
				p.Settings.SecurityType,
				fmt.Sprintf("securityType should be set to %s when securityEncryptionType is defined.",
					azure.SecurityTypesConfidentialVM)))
		}

		if p.Settings.TrustedLaunch != nil && p.Settings.TrustedLaunch.UEFISettings != nil &&
			((p.Settings.TrustedLaunch.UEFISettings.SecureBoot != nil && *p.Settings.TrustedLaunch.UEFISettings.SecureBoot == enabled) ||
				(p.Settings.TrustedLaunch.UEFISettings.VirtualizedTrustedPlatformModule != nil && *p.Settings.TrustedLaunch.UEFISettings.VirtualizedTrustedPlatformModule == enabled)) {
			return append(errs, field.Invalid(fieldPath.Child("settings").Child("securityType"),
				p.Settings.SecurityType,
				fmt.Sprintf("securityType should be set to %s when uefiSettings are enabled.",
					azure.SecurityTypesTrustedLaunch)))
		}
	}

	return errs
}

func validateIdentity(poolName string, p *azure.MachinePool, fldPath *field.Path) field.ErrorList {
	id := p.Identity
	if id == nil {
		return nil
	}

	var errs field.ErrorList
	if id.Type == "" {
		return append(errs, field.Required(fldPath.Child("type"), "type must be specified if using identity"))
	}

	if id.Type != capz.VMIdentityNone && id.Type != capz.VMIdentityUserAssigned {
		supportedValues := []capz.VMIdentity{capz.VMIdentityNone, capz.VMIdentityUserAssigned}
		return append(errs, field.NotSupported(fldPath.Child("type"), id.Type, supportedValues))
	}

	if id.Type == capz.VMIdentityUserAssigned && len(id.UserAssignedIdentities) == 0 {
		logrus.Warn("Identity type is set to UserAssigned but no user-assigned identities are specified. A user-assigned identity will be created, which requires the User Access Admin role.")
	}

	if id.UserAssignedIdentities != nil && id.Type != capz.VMIdentityUserAssigned {
		errs = append(errs, field.Invalid(fldPath.Child("type"), id.Type, "userAssignedIdentities may only be used with type: UserAssigned"))
	}

	return errs
}

func validateDataDisk(p *azure.MachinePool, poolName string, platform *azure.Platform, fldPath *field.Path) field.ErrorList {
	var allErrs field.ErrorList

	// ultraSSDCapability can be set on the pool or once on defaultMachinePlatform.
	// Defaulting merges the latter onto the pool before validation normally runs;
	// resolving it here as well, with the same precedence, keeps the check correct
	// without depending on that having happened.
	ultraSSDCapability := p.UltraSSDCapability
	if ultraSSDCapability == "" && platform.DefaultMachinePlatform != nil {
		ultraSSDCapability = platform.DefaultMachinePlatform.UltraSSDCapability
	}

	switch poolName {
	case types.MachinePoolControlPlaneRoleName, types.MachinePoolComputeRoleName:
		// The name suffix is what the disk is addressed by: it names the Azure
		// resource and it is what diskSetup matches against. Two disks sharing
		// one makes both the resource name and that match ambiguous.
		seenNameSuffixes := sets.New[string]()
		lunNumbers := sets.New[int32]()

		for i, dataDisk := range p.DataDisks {
			// The suffix becomes part of the Azure managed-disk name
			// <machineName>_<nameSuffix>. An empty or Azure-invalid value is
			// only rejected when the machine is created, long after the
			// install config could have named the offending field.
			switch {
			case dataDisk.NameSuffix == "":
				allErrs = append(allErrs, field.Required(fldPath.Index(i).Child("nameSuffix"), "nameSuffix is required"))
			case !dataDiskNameSuffixRegexp.MatchString(dataDisk.NameSuffix):
				allErrs = append(allErrs, field.Invalid(fldPath.Index(i).Child("nameSuffix"), dataDisk.NameSuffix,
					"may only contain alphanumerics, '_', '.' and '-', and must end with an alphanumeric or '_'"))
			case len(dataDisk.NameSuffix) > maxDataDiskNameSuffixLength:
				allErrs = append(allErrs, field.TooLong(fldPath.Index(i).Child("nameSuffix"), dataDisk.NameSuffix, maxDataDiskNameSuffixLength))
			}

			if seenNameSuffixes.Has(dataDisk.NameSuffix) {
				allErrs = append(allErrs, field.Duplicate(fldPath.Index(i).Child("nameSuffix"), dataDisk.NameSuffix))
			} else {
				seenNameSuffixes.Insert(dataDisk.NameSuffix)
			}

			if dataDisk.Lun == nil {
				allErrs = append(allErrs, field.Required(fldPath.Index(i).Child("lun"), fmt.Sprintf("%q must have lun id", dataDisk.NameSuffix)))
			} else {
				if *(dataDisk.Lun) < 0 || *(dataDisk.Lun) > 63 {
					allErrs = append(allErrs, field.Invalid(fldPath.Index(i).Child("lun"), *(dataDisk.Lun), fmt.Sprintf("%q must have lun id between 0 and 63", dataDisk.NameSuffix)))
				}
				if lunNumbers.Has(*dataDisk.Lun) {
					allErrs = append(allErrs, field.Duplicate(fldPath.Index(i).Child("lun"), *(dataDisk.Lun)))
				} else {
					lunNumbers.Insert(*dataDisk.Lun)
				}
			}

			switch {
			case dataDisk.DiskSizeGB <= 0:
				allErrs = append(allErrs, field.Invalid(fldPath.Index(i).Child("diskSizeGB"), dataDisk.DiskSizeGB, "diskSizeGB must be greater than zero"))
			case poolName == types.MachinePoolControlPlaneRoleName &&
				(dataDisk.DiskSizeGB < minControlPlaneDataDiskSizeGB || dataDisk.DiskSizeGB > maxControlPlaneDataDiskSizeGB):
				allErrs = append(allErrs, field.Invalid(fldPath.Index(i).Child("diskSizeGB"), dataDisk.DiskSizeGB,
					fmt.Sprintf("must be between %d and %d for control plane data disks", minControlPlaneDataDiskSizeGB, maxControlPlaneDataDiskSizeGB)))
			}

			// Reject unknown caching modes before proceeding.
			// Otherwise, Azure rejects the disk configuration when the machine is created.
			// An unset mode is defaulted to None, which every SKU accepts, so only an
			// explicit value can be wrong.
			if dataDisk.CachingType != "" && !validDataDiskCachingTypes.Has(dataDisk.CachingType) {
				allErrs = append(allErrs, field.NotSupported(
					fldPath.Index(i).Child("cachingType"),
					dataDisk.CachingType, sets.List(validDataDiskCachingTypes),
				))
			}

			if dataDisk.ManagedDisk != nil {
				switch {
				case dataDisk.ManagedDisk.StorageAccountType == "":
					allErrs = append(allErrs, field.Required(
						fldPath.Index(i).Child("managedDisk", "storageAccountType"),
						"storageAccountType is required when managedDisk is specified",
					))
				case !validDataDiskStorageAccountTypes.Has(dataDisk.ManagedDisk.StorageAccountType):
					// Reject unknown storage account types before proceeding.
					// Otherwise, Azure rejects the disk configuration when the machine is created.
					allErrs = append(allErrs, field.NotSupported(
						fldPath.Index(i).Child("managedDisk", "storageAccountType"),
						dataDisk.ManagedDisk.StorageAccountType, sets.List(validDataDiskStorageAccountTypes),
					))
				}
				// UltraSSD_LRS cannot be cached by Azure.
				// An unset mode is defaulted to None, so only an explicit value conflicts.
				if dataDisk.ManagedDisk.StorageAccountType == ultraSSDStorageAccountType &&
					dataDisk.CachingType != "" && dataDisk.CachingType != defaults.CachingTypeNone {
					allErrs = append(allErrs, field.Invalid(
						fldPath.Index(i).Child("cachingType"),
						dataDisk.CachingType,
						fmt.Sprintf("cachingType must be %q or left unset for an %s data disk", defaults.CachingTypeNone, ultraSSDStorageAccountType),
					))
				}
				// UltraSSD_LRS requires additionalCapabilities.ultraSSDEnabled.
				// Machine generation sets this flag only when ultraSSDCapability is "Enabled"
				if dataDisk.ManagedDisk.StorageAccountType == ultraSSDStorageAccountType && ultraSSDCapability != enabled {
					allErrs = append(allErrs, field.Invalid(
						fldPath.Index(i).Child("managedDisk", "storageAccountType"),
						dataDisk.ManagedDisk.StorageAccountType,
						fmt.Sprintf("ultraSSDCapability must be %q on this pool or on platform.azure.defaultMachinePlatform to attach an %s data disk",
							enabled, ultraSSDStorageAccountType),
					))
				}
				if dataDisk.ManagedDisk.SecurityProfile != nil {
					allErrs = append(allErrs, field.Forbidden(
						fldPath.Index(i).Child("managedDisk", "securityProfile"),
						"data disk security profiles are not yet supported by the Machine API and would be silently ignored",
					))
				}
			}
		}
	default:
		// defaultMachinePlatform (poolName "") is validated per-pool; skip here
	}

	return allErrs
}
