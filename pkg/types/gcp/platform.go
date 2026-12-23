package gcp

import (
	"fmt"
	"strings"

	"github.com/openshift/installer/pkg/types/dns"
)

// FirewallRulesManagementPolicy defines the management policy for firewall rules in the cluster.
// +kubebuilder:validation:Enum:="Managed";"Unmanaged"
type FirewallRulesManagementPolicy string

// ClientAccess describes how client access is restricted for internal GCP load balancers.
// +kubebuilder:validation:Enum:="Global";"Local"
type ClientAccess string

const (
	// ManagedFirewallRules indicates that the firewall rules should be managed by the cluster.
	ManagedFirewallRules FirewallRulesManagementPolicy = "Managed"

	// UnmanagedFirewallRules indicates that the firewall rules should be managed by the user. The
	// firewall rules should exist prior to the installation occurs.
	UnmanagedFirewallRules FirewallRulesManagementPolicy = "Unmanaged"

	// ClientAccessGlobal allows clients from any region within the VPC to
	// communicate with the internal load balancer.
	ClientAccessGlobal ClientAccess = "Global"

	// ClientAccessLocal restricts clients of the internal load balancer to
	// the same region (and VPC) as the load balancer. This is the default.
	ClientAccessLocal ClientAccess = "Local"

	// CloudEnvironmentSovereign is the cloud environment identifier for GCP sovereign clouds.
	CloudEnvironmentSovereign = "sovereign"
)

// DNS contains the gcp dns zone information for the cluster.
type DNS struct {
	// PrivateZone contains the information for a private DNS zone. The Private DNS Zone can
	// only be supplied during Shared VPC (XPN) installs. The PrivateZone can exist or be
	// created in a second service project; a project other than the one matching projectID
	// or networkProjectID.
	// +optional
	PrivateZone *DNSZone `json:"privateZone,omitempty"`
}

// DNSZone contains the information about a specific DNS public or private zone.
type DNSZone struct {
	// ProjectID is the project where the zone resides.
	// +optional
	ProjectID string `json:"projectID,omitempty"`

	// Name is the name of the dns-managed zone.
	Name string `json:"name"`
}

// PSCEndpoint contains the information to describe a Private Service Connect
// endpoint.
type PSCEndpoint struct {
	// Name contains the name of the private service connect endpoint.
	Name string `json:"name"`

	// ClusterUseOnly should be set to true when the installer should use
	// the public api endpoints and all cluster operators should use the
	// api endpoint overrides. The value should be false when the installer
	// and cluster operators should use the api endpoint overrides; that is,
	// the installer is being run in the same network as the cluster.
	// +optional
	ClusterUseOnly *bool `json:"clusterUseOnly,omitempty"`
}

// Platform stores all the global configuration that all machinesets
// use.
type Platform struct {
	// ProjectID is the the project that will be used for the cluster.
	ProjectID string `json:"projectID"`

	// Region specifies the GCP region where the cluster will be created.
	Region string `json:"region"`

	// DefaultMachinePlatform is the default configuration used when
	// installing on GCP for machine pools which do not define their own
	// platform configuration.
	// +optional
	DefaultMachinePlatform *MachinePool `json:"defaultMachinePlatform,omitempty"`

	// Network specifies an existing VPC where the cluster should be created
	// rather than provisioning a new one.
	// +optional
	Network string `json:"network,omitempty"`

	// NetworkProjectID specifies which project the network and subnets exist in when
	// they are not in the main ProjectID.
	// +optional
	NetworkProjectID string `json:"networkProjectID,omitempty"`

	// ControlPlaneSubnet is an existing subnet where the control plane will be deployed.
	// The value should be the name of the subnet.
	// +optional
	ControlPlaneSubnet string `json:"controlPlaneSubnet,omitempty"`

	// ComputeSubnet is an existing subnet where the compute nodes will be deployed.
	// The value should be the name of the subnet.
	// +optional
	ComputeSubnet string `json:"computeSubnet,omitempty"`

	// userLabels has additional keys and values that the installer will add as
	// labels to all resources that it creates on GCP. Resources created by the
	// cluster itself may not include these labels.
	UserLabels []UserLabel `json:"userLabels,omitempty"`

	// userTags has additional keys and values that the installer will add as
	// tags to all resources that it creates on GCP. Resources created by the
	// cluster itself may not include these tags. Tag key and tag value should
	// be the shortnames of the tag key and tag value resource. Each entry must
	// have a unique key, duplicate entries are rejected.
	// +kubebuilder:validation:XValidation:rule="self.all(t, self.exists_one(o, o.key == t.key))",message="userTags entries must have a unique key"
	UserTags []UserTag `json:"userTags,omitempty"`

	// UserProvisionedDNS indicates if the customer is providing their own DNS solution in place of the default
	// provisioned by the Installer.
	// +kubebuilder:default:="Disabled"
	// +default="Disabled"
	// +kubebuilder:validation:Enum="Enabled";"Disabled"
	UserProvisionedDNS dns.UserProvisionedDNS `json:"userProvisionedDNS,omitempty"`

	// Endpoint is the private service connect endpoint.
	// +optional
	Endpoint *PSCEndpoint `json:"endpoint,omitempty"`

	// DNS contains the dns zone information for the cluster. The DNS information can
	// only be supplied during Shared VPC (XPN) installs.
	// +optional
	DNS *DNS `json:"dns,omitempty"`

	// FirewallRulesManagement specifies the management policy for the cluster. "Managed" indicates that
	// the firewall rules will be created and destroyed by the cluster. "Unmanaged" indicates that the
	// user should create and destroy the firewall rules. For Shared VPC installation, if the installer
	// credential doesn't have firewall rules management permissions, the "firewallRulesManagement" settings
	// can be absent or set to "Unmanaged" explicitly. For non-Shared VPC installation, if the installer
	// credential doesn't have firewall rules management permissions, the "firewallRulesManagement" settings
	// must be set to "Unmanaged" explicitly. And in this case, the user needs to pre-configure the VPC network
	// and the firewall rules before the installation.
	// +optional
	FirewallRulesManagement FirewallRulesManagementPolicy `json:"firewallRulesManagement,omitempty"`

	// LoadBalancer contains configuration for load balancers created by the installer.
	// +optional
	LoadBalancer *LoadBalancer `json:"loadBalancer,omitempty"`
}

// LoadBalancer contains configuration for GCP load balancers created by the installer.
type LoadBalancer struct {
	// ClientAccess describes how client access is restricted for internal load balancers.
	//
	// Valid values are "Global" and "Local". Local is the default and admits only
	// clients in the same region as the load balancer. Global admits clients from
	// any region in the same VPC network.
	//
	// https://cloud.google.com/load-balancing/docs/internal#client_access
	//
	// Global is valid only when the API is published internally. A regional
	// internal load balancer drops traffic from other regions, so a client in
	// another region (for example an ACM hub installing this cluster) cannot
	// reach the API until Global is set. The same value is applied to the
	// default IngressController when ingress is internal.
	//
	// +optional
	ClientAccess ClientAccess `json:"clientAccess,omitempty"`
}

// ClientAccessGlobal returns true when internal load balancers should allow
// clients from any region in the VPC.
func (p *Platform) ClientAccessGlobal() bool {
	return p != nil && p.LoadBalancer != nil && p.LoadBalancer.ClientAccess == ClientAccessGlobal
}

// UserLabel is a label to apply to GCP resources created for the cluster.
type UserLabel struct {
	// key is the key part of the label. A label key can have a maximum of 63 characters
	// and cannot be empty. Label must begin with a lowercase letter, and must contain
	// only lowercase letters, numeric characters, and the following special characters `_-`.
	Key string `json:"key"`

	// value is the value part of the label. A label value can have a maximum of 63 characters
	// and cannot be empty. Value must contain only lowercase letters, numeric characters, and
	// the following special characters `_-`.
	Value string `json:"value"`
}

// UserTag is a tag to apply to GCP resources created for the cluster.
type UserTag struct {
	// parentID is the ID of the hierarchical resource where the tags are defined,
	// e.g. at the Organization or the Project level. To find the Organization ID or Project ID refer to the following pages:
	// https://cloud.google.com/resource-manager/docs/creating-managing-organization#retrieving_your_organization_id,
	// https://cloud.google.com/resource-manager/docs/creating-managing-projects#identifying_projects.
	// An OrganizationID must consist of decimal numbers, and cannot have leading zeroes.
	// A ProjectID must be 6 to 30 characters in length, can only contain lowercase letters,
	// numbers, and hyphens, and must start with a letter, and cannot end with a hyphen.
	ParentID string `json:"parentID"`

	// key is the key part of the tag. A tag key can have a maximum of 63 characters and
	// cannot be empty. Tag key must begin and end with an alphanumeric character, and
	// must contain only uppercase, lowercase alphanumeric characters, and the following
	// special characters `._-`.
	Key string `json:"key"`

	// value is the value part of the tag. A tag value can have a maximum of 63 characters
	// and cannot be empty. Tag value must begin and end with an alphanumeric character, and
	// must contain only uppercase, lowercase alphanumeric characters, and the following
	// special characters `_-.@%=+:,*#&(){}[]` and spaces.
	Value string `json:"value"`
}

// DefaultSubnetName sets a default name for the subnet.
func DefaultSubnetName(infraID, role string) string {
	return fmt.Sprintf("%s-%s-subnet", infraID, role)
}

// GetConfiguredServiceAccount returns the service account email from a configured service account for
// a control plane or compute node. Returns empty string if not configured.
func GetConfiguredServiceAccount(platform *Platform, mpool *MachinePool) string {
	if mpool != nil && mpool.ServiceAccount != "" {
		return mpool.ServiceAccount
	} else if platform.DefaultMachinePlatform != nil {
		return platform.DefaultMachinePlatform.ServiceAccount
	}

	return ""
}

// GetDefaultServiceAccount returns the default service account email to use based on role.
// The default should be used when an existing service account is not configured.
func GetDefaultServiceAccount(platform *Platform, clusterID string, role string) string {
	projectID := platform.ProjectID

	// Domain-scoped project IDs (e.g. "eu0:openshift") use a reversed
	// dot-separated format in SA emails: "openshift.eu0".
	if parts := strings.SplitN(projectID, ":", 2); len(parts) == 2 {
		projectID = parts[1] + "." + parts[0]
	}

	return fmt.Sprintf("%s-%s@%s.iam.gserviceaccount.com", clusterID, role[0:1], projectID)
}

// ShouldUseEndpointForInstaller returns true when the endpoint should be used for GCP api endpoint overrides in the
// installer.
func ShouldUseEndpointForInstaller(endpoint *PSCEndpoint) bool {
	return endpoint != nil && endpoint.ClusterUseOnly != nil && !(*endpoint.ClusterUseOnly)
}

// GetCloudEnvironment determines the cloud environment from the project ID and region.
// Returns CloudEnvironmentSovereign for sovereign cloud environments, empty string for public GCP.
// Sovereign cloud is identified by both a domain-scoped project ID (containing ":")
// and a sovereign region (prefixed with "u-").
func GetCloudEnvironment(projectID, region string) string {
	if strings.Contains(projectID, ":") && strings.HasPrefix(region, "u-") {
		return CloudEnvironmentSovereign
	}
	return ""
}

// IsNonDefaultUniverseDomain returns true if the universe domain is non-empty
// and not the default "googleapis.com" value.
// This indicates a sovereign cloud or custom universe domain configuration.
func IsNonDefaultUniverseDomain(universeDomain string) bool {
	return universeDomain != "" && universeDomain != "googleapis.com"
}

// GetDefaultEncryptionKey returns the KMS key to use for GCS bucket encryption.
// Returns the key from defaultMachinePlatform.osDisk.encryptionKey.kmsKey if configured,
// otherwise returns nil.
func GetDefaultEncryptionKey(platform *Platform) *KMSKeyReference {
	if platform != nil &&
		platform.DefaultMachinePlatform != nil &&
		platform.DefaultMachinePlatform.OSDisk.EncryptionKey != nil &&
		platform.DefaultMachinePlatform.OSDisk.EncryptionKey.KMSKey != nil {
		return platform.DefaultMachinePlatform.OSDisk.EncryptionKey.KMSKey
	}
	return nil
}

// FormatKMSKeyResourcePath formats a KMSKeyReference into a full GCP resource path.
// If the KMSKeyReference specifies a ProjectID, it uses that; otherwise, it uses the provided default projectID.
func FormatKMSKeyResourcePath(kmsKey *KMSKeyReference, projectID string) string {
	if kmsKey == nil {
		return ""
	}

	keyProjectID := projectID
	if kmsKey.ProjectID != "" {
		keyProjectID = kmsKey.ProjectID
	}

	return fmt.Sprintf("projects/%s/locations/%s/keyRings/%s/cryptoKeys/%s",
		keyProjectID, kmsKey.Location, kmsKey.KeyRing, kmsKey.Name)
}
