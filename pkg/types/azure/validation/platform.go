package validation

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation/field"
	capz "sigs.k8s.io/cluster-api-provider-azure/api/v1beta1"

	"github.com/openshift/installer/pkg/ipnet"
	"github.com/openshift/installer/pkg/types"
	"github.com/openshift/installer/pkg/types/azure"
	"github.com/openshift/installer/pkg/types/network"
)

var (
	validCloudNames = map[azure.CloudEnvironment]bool{
		azure.PublicCloud:       true,
		azure.USGovernmentCloud: true,
		azure.ChinaCloud:        true,
		azure.GermanCloud:       true,
		azure.StackCloud:        true,
		azure.USSecCloud:        true,
		azure.USNatCloud:        true,
	}

	validCloudNameValues = func() []string {
		v := make([]string, 0, len(validCloudNames))
		for n := range validCloudNames {
			v = append(v, string(n))
		}
		return v
	}()
)

var (
	// tagKeyRegex is for verifying that the tag key contains only allowed characters.
	tagKeyRegex = regexp.MustCompile(`^[a-zA-Z]([0-9A-Za-z_.-]{0,126}[0-9A-Za-z_])?$`)

	// tagValueRegex is for verifying that the tag value contains only allowed characters.
	tagValueRegex = regexp.MustCompile(`^[0-9A-Za-z_.=+-@]{1,256}$`)

	// tagKeyPrefixRegex is for verifying that the tag value does not contain restricted prefixes.
	tagKeyPrefixRegex = regexp.MustCompile(`^(?i)(name$|kubernetes\.io|openshift\.io|microsoft|azure|windows)`)

	// keyVaultNameRegex is for verifying the name of the key vault used for storage account encryption.
	keyVaultNameRegex = regexp.MustCompile(`^[A-Za-z][0-9A-Za-z-]{1,22}[A-Za-z0-9]$`)

	// keyVaultKeyNameRegex is for verifying the key name of the key vault used for storage account encryption.
	keyVaultKeyNameRegex = regexp.MustCompile(`^[0-9A-Za-z-]{1,127}$`)

	// keyVaultUserAssignedIdentityRegex is for verifying the user assigned identity key used for storage account encryption.
	keyVaultUserAssignedIdentityRegex = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-_]{2,127}$`)
)

// maxUserTagLimit is the maximum userTags that can be configured as defined in openshift/api.
// https://github.com/openshift/api/blob/e82a99f5bc64c2bf8549da559a6f37ccaf7d3af6/config/v1/types_infrastructure.go#L483-L490
const maxUserTagLimit = 10

// isUserTagsAllowed returns true if the cloud environment supports userTags.
// userTags are supported on PublicCloud, USGovernmentCloud, USSecCloud, and USNatCloud.
func isUserTagsAllowed(cloudName azure.CloudEnvironment) bool {
	return cloudName == azure.PublicCloud ||
		cloudName == azure.USGovernmentCloud ||
		cloudName == azure.USSecCloud ||
		cloudName == azure.USNatCloud
}

// ValidatePlatform checks that the specified platform is valid.
func ValidatePlatform(p *azure.Platform, publish types.PublishingStrategy, fldPath *field.Path, ic *types.InstallConfig) field.ErrorList {
	allErrs := field.ErrorList{}
	if p.Region == "" {
		allErrs = append(allErrs, field.Required(fldPath.Child("region"), "region should be set to one of the supported Azure regions"))
	}
	if publish != types.InternalPublishingStrategy {
		if p.BaseDomainResourceGroupName == "" {
			allErrs = append(allErrs, field.Required(fldPath.Child("baseDomainResourceGroupName"), "baseDomainResourceGroupName is the resource group name where the azure dns zone is deployed"))
		}
	}
	if p.DefaultMachinePlatform != nil {
		allErrs = append(allErrs, ValidateMachinePool(p.DefaultMachinePlatform, "", p, nil, fldPath.Child("defaultMachinePlatform"))...)
	}
	hasControlPlane := false
	numCompute := 0
	numClusterSubnet := 0
	subnetSpecList := map[string]bool{}
	for _, subnets := range p.Subnets {
		if _, ok := subnetSpecList[subnets.Name]; ok {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("subnets"), subnets.Name, "duplicate value for subnet name"))
		}
		subnetSpecList[subnets.Name] = true
		switch subnets.Role {
		case capz.SubnetControlPlane:
			if hasControlPlane {
				allErrs = append(allErrs, field.Invalid(fldPath.Child("subnets"), subnets.Name, "CAPZ currently does not support multiple control plane subnets"))
			}
			hasControlPlane = true
		case capz.SubnetNode:
			numCompute++
		case capz.SubnetCluster:
			numClusterSubnet++
		default:
			allErrs = append(allErrs, field.Invalid(fldPath.Child("subnets"), subnets.Name, fmt.Sprintf("role %s not supported", subnets.Role)))
		}
	}
	if p.VirtualNetwork != "" {
		if p.NetworkResourceGroupName == "" {
			allErrs = append(allErrs, field.Required(fldPath.Child("networkResourceGroupName"), "must provide a network resource group when a virtual network is specified"))
		}
		if numClusterSubnet > 1 {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("subnets"), numClusterSubnet, "only one cluster subnet is supported"))
		}
		if numCompute == 0 && numClusterSubnet == 0 {
			allErrs = append(allErrs, field.Required(fldPath.Child("computeSubnet"), "must provide a compute subnet when a virtual network is specified"))
		}
		if !hasControlPlane && numClusterSubnet == 0 {
			allErrs = append(allErrs, field.Required(fldPath.Child("controlPlaneSubnet"), "must provide a control plane subnet when a virtual network is specified"))
		}
	}
	if (numCompute > 0 || hasControlPlane || numClusterSubnet > 0) && (p.VirtualNetwork == "" || p.NetworkResourceGroupName == "") {
		if p.VirtualNetwork == "" {
			allErrs = append(allErrs, field.Required(fldPath.Child("virtualNetwork"), "must provide a virtual network when supplying subnets"))
		}
		if p.NetworkResourceGroupName == "" {
			allErrs = append(allErrs, field.Required(fldPath.Child("networkResourceGroupName"), "must provide a network resource group when supplying subnets"))
		}
	}
	if !validCloudNames[p.CloudName] {
		allErrs = append(allErrs, field.NotSupported(fldPath.Child("cloudName"), p.CloudName, validCloudNameValues))
	}

	if _, ok := validOutboundTypes[p.OutboundType]; !ok {
		allErrs = append(allErrs, field.NotSupported(fldPath.Child("outboundType"), p.OutboundType, validOutboundTypeValues))
	}
	if p.OutboundType == azure.UserDefinedRoutingOutboundType && p.VirtualNetwork == "" {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("outboundType"), p.OutboundType, fmt.Sprintf("%s is only allowed when installing to pre-existing network", azure.UserDefinedRoutingOutboundType)))
	}

	if p.OutboundType == azure.NATGatewayMultiZoneOutboundType || p.OutboundType == azure.NATGatewaySingleZoneOutboundType {
		if publish == types.InternalPublishingStrategy || (publish == types.MixedPublishingStrategy && ic.OperatorPublishingStrategy.Ingress == "Internal") {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("outboundType"), p.OutboundType, "outbound type invalid for internal publish strategy or internal ingress strategy"))
		}
		// A cluster-role subnet only acts as the node subnet when no dedicated node
		// subnet exists, matching machine selection precedence. It therefore counts
		// toward the compute subnet total only in that case. This still rejects
		// cluster-only multi-zone configurations (0 node + 1 cluster => 1), while
		// treating node+cluster as a single compute subnet since the cluster subnet
		// is excluded from NAT gateway zone distribution when a node subnet exists.
		effectiveCompute := numCompute
		if numCompute == 0 {
			effectiveCompute += numClusterSubnet
		}
		if numCompute > 1 && p.OutboundType == azure.NATGatewaySingleZoneOutboundType {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("outboundType"), p.OutboundType, "cannot have multiple compute subnets and outbound type single zone"))
		} else if effectiveCompute == 1 && p.OutboundType == azure.NATGatewayMultiZoneOutboundType {
			allErrs = append(allErrs, field.Invalid(fldPath.Child("outboundType"), p.OutboundType, "cannot have one compute subnet and outbound type multi zone"))
		}
	}

	if p.CustomerManagedKey != nil {
		allErrs = append(allErrs, validateCustomerManagedKeys(p.CloudName, *p.CustomerManagedKey, fldPath.Child("customerManagedKey"))...)
	}

	// support for Azure user-defined tags
	// is for AzurePublicCloud and USGovernmentCloud only.
	if !isUserTagsAllowed(p.CloudName) && len(p.UserTags) > 0 {
		allErrs = append(allErrs, field.Forbidden(fldPath.Child("userTags"), "userTags support is for PublicCloud and USGovernmentCloud only"))
	}
	// check if configured userTags are valid.
	allErrs = append(allErrs, validateUserTags(p.UserTags, fldPath.Child("userTags"))...)

	switch cloud := p.CloudName; cloud {
	case azure.StackCloud:
		allErrs = append(allErrs, validateAzureStack(p, fldPath)...)
	case azure.USSecCloud, azure.USNatCloud:
		allErrs = append(allErrs, validateAzureSecretCloud(p, fldPath)...)
	default:
		if p.ARMEndpoint != "" {
			allErrs = append(allErrs, field.Required(fldPath.Child("armEndpoint"), fmt.Sprintf("ARM endpoint must not be set when the cloud name is %s", cloud)))
		}
		if p.ClusterOSImage != "" {
			allErrs = append(allErrs, field.Required(fldPath.Child("clusterOSImage"), fmt.Sprintf("clusterOSImage must not be set when the cloud name is %s", cloud)))
		}
	}

	allErrs = append(allErrs, validateIPFamily(p.IPFamily, fldPath.Child("ipFamily"))...)
	allErrs = append(allErrs, validateDualStackMachineNetworks(ic, p.IPFamily)...)

	if p.CloudName == azure.StackCloud && p.AllowSharedKeyAccess != nil && !*p.AllowSharedKeyAccess {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("allowSharedAccessKey"), p.AllowSharedKeyAccess, "disabling shared access key creation is unsupported in Azure stack hub"))
	}
	return allErrs
}

// validateIPFamily checks that the IPFamily field has a valid value.
func validateIPFamily(ipFamily network.IPFamily, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	if ipFamily == "" {
		return allErrs
	}
	validValues := []string{
		string(network.IPv4),
		string(network.DualStackIPv4Primary),
		string(network.DualStackIPv6Primary),
	}
	switch ipFamily {
	case network.IPv4, network.DualStackIPv4Primary, network.DualStackIPv6Primary:
		// valid
	default:
		allErrs = append(allErrs, field.NotSupported(fldPath, ipFamily, validValues))
	}
	return allErrs
}

// validateDualStackMachineNetworks validates Azure IPv6 networking configuration.
// Azure does not support single-stack IPv6 (IPv6-only). IPv6 can only be used in dual-stack mode with IPv4.
// Additionally, Azure's subnet splitting logic requires /64 subnets for IPv6, so the parent CIDR must have a broader prefix (prefix length less than /64).
func validateDualStackMachineNetworks(ic *types.InstallConfig, ipFamily network.IPFamily) field.ErrorList {
	if ic == nil || ic.Networking == nil {
		return field.ErrorList{}
	}

	fldPath := field.NewPath("networking")
	var allErrs field.ErrorList

	machineNetworks := make([]ipnet.IPNet, len(ic.MachineNetwork))
	for i, mn := range ic.MachineNetwork {
		machineNetworks[i] = mn.CIDR
	}

	hasIPv4 := false
	hasIPv6 := false
	ipv6Indices := []int{}
	ipv6TooLongIndices := []int{}
	ipv6NotNibbleBoundaryIndices := []int{}

	for i, machineNetwork := range machineNetworks {
		ip := machineNetwork.IP
		if len(ip) == 0 {
			continue
		}

		if ip.To4() != nil {
			hasIPv4 = true
		} else {
			hasIPv6 = true
			ipv6Indices = append(ipv6Indices, i)

			prefixLen, bits := machineNetwork.Mask.Size()
			switch {
			case bits == 0:
				allErrs = append(allErrs, field.Invalid(
					fldPath.Child("machineNetwork").Index(i).Child("cidr"),
					machineNetworks[i].String(),
					"CIDR has a non-canonical network mask",
				))
			case prefixLen >= 64:
				ipv6TooLongIndices = append(ipv6TooLongIndices, i)
			case prefixLen%4 != 0:
				ipv6NotNibbleBoundaryIndices = append(ipv6NotNibbleBoundaryIndices, i)
			}
		}
	}

	if hasIPv6 && !hasIPv4 {
		for _, i := range ipv6Indices {
			allErrs = append(allErrs, field.Invalid(
				fldPath.Child("machineNetwork").Index(i).Child("cidr"),
				machineNetworks[i].String(),
				"single-stack IPv6 is not supported on Azure. IPv6 may only be used with dual-stack networking (both IPv4 and IPv6)",
			))
		}
		return allErrs
	}

	if ipFamily.DualStackEnabled() && !hasIPv6 {
		allErrs = append(allErrs, field.Required(
			fldPath.Child("machineNetwork"),
			"at least one IPv6 machine network must be specified when dual-stack is enabled",
		))
		return allErrs
	}

	if len(ipv6NotNibbleBoundaryIndices) > 0 {
		for _, i := range ipv6NotNibbleBoundaryIndices {
			allErrs = append(allErrs, field.Invalid(
				fldPath.Child("machineNetwork").Index(i).Child("cidr"),
				machineNetworks[i].String(),
				"IPv6 CIDR prefix length must be on a nibble boundary (multiples of 4). Valid prefixes less than /64 are /48, /52, /56, /60",
			))
		}
	}

	if len(ipv6TooLongIndices) > 0 {
		for _, i := range ipv6TooLongIndices {
			allErrs = append(allErrs, field.Invalid(
				fldPath.Child("machineNetwork").Index(i).Child("cidr"),
				machineNetworks[i].String(),
				"in dual-stack configurations, IPv6 machine network CIDRs require prefix lengths shorter than /64 on nibble boundaries (e.g., /48, /52, /56, /60). Azure recommends /56 to allow splitting into multiple /64 subnets",
			))
		}
	}

	return allErrs
}

// validateCustomerManagedKeys validates the key vault id.
func validateCustomerManagedKeys(cloudName azure.CloudEnvironment, s azure.CustomerManagedKey, fldPath *field.Path) field.ErrorList {
	var allErrs field.ErrorList

	if cloudName == azure.StackCloud {
		return append(allErrs, field.Invalid(fldPath, s.KeyVault.Name, "storage account encryption is not supported on this platform"))
	}

	if s.KeyVault.KeyName == "" {
		allErrs = append(allErrs, field.Required(fldPath, "key vault key name is required for storage account encryption"))
	} else if !keyVaultKeyNameRegex.MatchString(s.KeyVault.KeyName) {
		allErrs = append(allErrs, field.Invalid(fldPath, s.KeyVault.KeyName, "invalid key name for encryption"))
	}

	if s.KeyVault.Name == "" {
		allErrs = append(allErrs, field.Required(fldPath, "name of the key vault is required for storage account encryption"))
	} else if !keyVaultNameRegex.MatchString(s.KeyVault.Name) || strings.Contains(s.KeyVault.Name, "--") {
		allErrs = append(allErrs, field.Invalid(fldPath, s.KeyVault.Name, "invalid name for key vault for encryption"))
	}

	if s.KeyVault.ResourceGroup == "" {
		allErrs = append(allErrs, field.Required(fldPath, "resource group of the key vault is required for storage account encryption"))
	} else if !RxResourceGroup.MatchString(s.KeyVault.ResourceGroup) {
		allErrs = append(allErrs, field.Invalid(fldPath, s.KeyVault.ResourceGroup, "invalid resource group for encryption"))
	}

	if s.UserAssignedIdentityKey == "" {
		allErrs = append(allErrs, field.Required(fldPath, "user assigned identity key is required for storage account encryption"))
	} else if !keyVaultUserAssignedIdentityRegex.MatchString(s.UserAssignedIdentityKey) {
		allErrs = append(allErrs, field.Invalid(fldPath, s.UserAssignedIdentityKey, "invalid user assigned identity key for encryption"))
	}

	return allErrs
}

// validateUserTags verifies if configured number of UserTags is not more than
// allowed limit and the tag keys and values are valid.
func validateUserTags(tags map[string]string, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	if len(tags) == 0 {
		return allErrs
	}

	if len(tags) > maxUserTagLimit {
		allErrs = append(allErrs, field.TooMany(fldPath, len(tags), maxUserTagLimit))
	}

	if err := findDuplicateTagKeys(tags); err != nil {
		allErrs = append(allErrs, field.Forbidden(fldPath, err.Error()))
	}

	for key, value := range tags {
		if err := validateTag(key, value); err != nil {
			allErrs = append(allErrs, field.Invalid(fldPath.Key(key), value, err.Error()))
		}
	}
	return allErrs
}

// validateTag checks the following to ensure that the tag configured is acceptable.
//   - The key and value contain only allowed characters.
//   - The key is not empty and at most 128 characters and starts with an alphabet.
//   - The value is not empty and at most 256 characters.
//     Note: Although azure allows empty value, the tags may be applied to resources
//     in services that do not accept empty tag values. Consequently, OpenShift cannot
//     accept empty tag values.
//   - The key cannot be Name or have kubernetes.io, openshift.io, microsoft, azure,
//     windows prefixes.
func validateTag(key, value string) error {
	if !tagKeyRegex.MatchString(key) {
		return fmt.Errorf("key is invalid or contains invalid characters: key can have a maximum of 128 characters, cannot be empty and must begin with a letter, end with a letter, number or underscore, and must contain only alphanumeric characters and the following special characters `_ . -`")
	}
	if !tagValueRegex.MatchString(value) {
		return fmt.Errorf("value is invalid or contains invalid characters: value can have a maximum of 256 characters, cannot be empty and must contain only alphanumeric characters and the following special characters `_ + , - . / : ; < = > ? @`")
	}
	if tagKeyPrefixRegex.MatchString(key) {
		return fmt.Errorf("key contains restricted prefix")
	}
	return nil
}

// findDuplicateTagKeys checks for duplicate tag keys in the user-defined tagset.
// Tag keys are case-insensitive. A tag with a key, regardless of the casing, is
// updated or retrieved. An Azure service might keep the casing as provided for
// the tag key. To allow user to choose the required variant of the key to add
// return error when duplicate tag keys are present.
func findDuplicateTagKeys(tagSet map[string]string) error {
	dupKeys := make(map[string]int)
	for k := range tagSet {
		dupKeys[strings.ToTitle(k)]++
	}

	var errMsg []string
	for key, count := range dupKeys {
		if count > 1 {
			errMsg = append(errMsg, fmt.Sprintf("\"%s\" matches %d keys", key, count))
		}
	}
	if len(errMsg) > 0 {
		return fmt.Errorf("found duplicate tag keys: %v", strings.Join(errMsg, ", "))
	}

	return nil
}

var (
	validOutboundTypes = map[azure.OutboundType]struct{}{
		azure.LoadbalancerOutboundType:         {},
		azure.NATGatewayMultiZoneOutboundType:  {},
		azure.NATGatewaySingleZoneOutboundType: {},
		azure.UserDefinedRoutingOutboundType:   {},
	}

	validOutboundTypeValues = func() []string {
		v := make([]string, 0, len(validOutboundTypes))
		for m := range validOutboundTypes {
			v = append(v, string(m))
		}
		sort.Strings(v)
		return v
	}()
)

func validateAzureStack(p *azure.Platform, fldPath *field.Path) field.ErrorList {
	var allErrs field.ErrorList
	if p.ARMEndpoint == "" {
		allErrs = append(allErrs, field.Required(fldPath.Child("armEndpoint"), "ARM endpoint must be set when installing on Azure Stack"))
	} else {
		allErrs = append(allErrs, validateARMEndpoint(p.ARMEndpoint, fldPath.Child("armEndpoint"))...)
	}
	if p.OutboundType != azure.LoadbalancerOutboundType {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("outboundType"), p.OutboundType, "Azure Stack does not support this routing currently"))
	}
	if p.UserProvisionedDNS != "" {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("userProvisionedDNS"), p.UserProvisionedDNS, "userProvisionedDNS is not supported on Azure Stack Hub"))
	}
	return allErrs
}

func validateAzureSecretCloud(p *azure.Platform, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	if p.ARMEndpoint == "" {
		allErrs = append(allErrs, field.Required(fldPath.Child("armEndpoint"), fmt.Sprintf("ARM endpoint must be provided when installing on %s", p.CloudName)))
	} else {
		allErrs = append(allErrs, validateARMEndpoint(p.ARMEndpoint, fldPath.Child("armEndpoint"))...)
	}

	if p.ClusterOSImage == "" {
		allErrs = append(allErrs, field.Required(fldPath.Child("clusterOSImage"), fmt.Sprintf("a VHD URL must be provided when installing on %s", p.CloudName)))
	}
	return allErrs
}

// validateARMEndpoint checks that the ARM endpoint is an https URL with a
// hostname and no path or request parameters.
func validateARMEndpoint(endpoint string, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	u, err := url.Parse(endpoint)
	if err != nil {
		return append(allErrs, field.Invalid(fldPath, endpoint, fmt.Sprintf("failed to parse ARM endpoint: %v", err)))
	}
	if s := u.Scheme; s != "https" {
		return append(allErrs, field.Invalid(fldPath, endpoint, fmt.Sprintf("invalid scheme %q, only https is allowed", s)))
	}
	if u.Hostname() == "" {
		return append(allErrs, field.Invalid(fldPath, endpoint, "host cannot be empty, empty host provided"))
	}
	if r := u.RequestURI(); r != "/" {
		return append(allErrs, field.Invalid(fldPath, endpoint, fmt.Sprintf("no path or request parameters must be provided, %q was provided", r)))
	}

	return allErrs
}
