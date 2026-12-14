package bmc

import (
	"net/url"
)

const (
	idrac        = "idrac"
	idracRedfish = "idrac-redfish"
	redfish      = "redfish"
)

func init() {
	schemes := []string{"http", "https"}
	RegisterFactory("idrac-virtualmedia", newRedfishiDracVirtualMediaAccessDetails, schemes)
}

func newRedfishiDracVirtualMediaAccessDetails(parsedURL *url.URL, disableCertificateVerification bool) (AccessDetails, error) {
	return &redfishiDracVirtualMediaAccessDetails{
		redfishAccessDetails{
			bmcType:                        parsedURL.Scheme,
			host:                           parsedURL.Host,
			path:                           parsedURL.Path,
			disableCertificateVerification: disableCertificateVerification,
		},
	}, nil
}

type redfishiDracVirtualMediaAccessDetails struct {
	redfishAccessDetails
}

func (a *redfishiDracVirtualMediaAccessDetails) Type() string {
	return a.bmcType
}

// NeedsMAC returns false for virtual media drivers since they can boot
// from virtual media without requiring a pre-configured boot MAC address,
// and the MAC can be populated after hardware inspection completes. When
// inspection is disabled a MAC is still required, but that requirement is
// enforced by the callers via host.InspectionDisabled().
func (a *redfishiDracVirtualMediaAccessDetails) NeedsMAC() bool {
	return false
}

func (a *redfishiDracVirtualMediaAccessDetails) DisableCertificateVerification() bool {
	return a.disableCertificateVerification
}

// DriverInfo returns a data structure to pass as the DriverInfo
// parameter when creating a node in Ironic. The structure is
// pre-populated with the access information, and the caller is
// expected to add any other information that might be needed (such as
// the kernel and ramdisk locations).
func (a *redfishiDracVirtualMediaAccessDetails) DriverInfo(bmcCreds Credentials) map[string]interface{} {
	return a.redfishAccessDetails.DriverInfo(bmcCreds)
}

// iDrac Virtual Media Overrides

func (a *redfishiDracVirtualMediaAccessDetails) Driver() string {
	return idrac
}

func (a *redfishiDracVirtualMediaAccessDetails) BIOSInterface() string {
	return redfish
}

func (a *redfishiDracVirtualMediaAccessDetails) BootInterface() string {
	return "idrac-redfish-virtual-media"
}

func (a *redfishiDracVirtualMediaAccessDetails) FirmwareInterface() string {
	return redfish
}

func (a *redfishiDracVirtualMediaAccessDetails) InspectInterface() string {
	return idracRedfish
}

func (a *redfishiDracVirtualMediaAccessDetails) ManagementInterface() string {
	return idracRedfish
}

func (a *redfishiDracVirtualMediaAccessDetails) PowerInterface() string {
	return redfish
}

func (a *redfishiDracVirtualMediaAccessDetails) RAIDInterface() string {
	return idracRedfish
}

func (a *redfishiDracVirtualMediaAccessDetails) VendorInterface() string {
	return redfish
}

func (a *redfishiDracVirtualMediaAccessDetails) SupportsSecureBoot() bool {
	return true
}

func (a *redfishiDracVirtualMediaAccessDetails) SupportsISOPreprovisioningImage() bool {
	return true
}

func (a *redfishiDracVirtualMediaAccessDetails) RequiresProvisioningNetwork() bool {
	return false
}
