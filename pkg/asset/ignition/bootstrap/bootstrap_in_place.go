package bootstrap

import (
	"context"
	"path"
	"strings"
	"unicode"

	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/installconfig"
	"github.com/openshift/installer/pkg/types"
)

const (
	singleNodeBootstrapInPlaceIgnFilename = "bootstrap-in-place-for-live-iso.ign"

	// installationDiskOnePathDetail is the generic rejection for extra arguments
	// or other malformed nonempty installationDisk values.
	installationDiskOnePathDetail = "must be a single absolute disk path"

	// installationDiskAbsolutePathDetail rejects relative paths, root, and
	// non-canonical absolute paths (trailing slash, ".", "..", doubled "/").
	installationDiskAbsolutePathDetail = "must be an absolute disk path"

	// installationDiskCharsetDetail rejects characters outside the path /
	// udev-safe allow-list.
	installationDiskCharsetDetail = "must contain only path and udev-safe characters"

	// installationDiskCopyNetworkMigrationDetail rejects values that include
	// the legacy --copy-network flag. Network configuration is already copied
	// by the install-to-disk template.
	installationDiskCopyNetworkMigrationDetail = "remove --copy-network from installationDisk; this installation flow already copies network configuration by default"
)

var (
	bootstrapInPlaceEnabledServices = []string{
		"install-to-disk.service",
	}
)

// SingleNodeBootstrapInPlace is an asset that generates the ignition config for single node OpenShift.
type SingleNodeBootstrapInPlace struct {
	Common
}

var _ asset.Asset = (*SingleNodeBootstrapInPlace)(nil)

// Name returns the human-friendly name of the asset.
func (a *SingleNodeBootstrapInPlace) Name() string {
	return "Single node bootstrap In Place Ignition Config"
}

// Generate generates the ignition config for the Bootstrap asset.
func (a *SingleNodeBootstrapInPlace) Generate(_ context.Context, dependencies asset.Parents) error {
	installConfig := &installconfig.InstallConfig{}
	dependencies.Get(installConfig)
	if err := verifyBootstrapInPlace(installConfig.Config); err != nil {
		return err
	}
	templateData := a.getTemplateData(dependencies, true)
	if err := a.generateConfig(dependencies, templateData); err != nil {
		return err
	}
	if err := AddStorageFiles(a.Config, "/", "bootstrap/bootstrap-in-place/files", templateData); err != nil {
		return err
	}
	if err := AddSystemdUnits(a.Config, "bootstrap/bootstrap-in-place/systemd/units", templateData, bootstrapInPlaceEnabledServices); err != nil {
		return err
	}
	if err := a.Common.generateFile(singleNodeBootstrapInPlaceIgnFilename); err != nil {
		return err
	}
	return nil
}

// Load returns the bootstrap-in-place ignition from disk.
func (a *SingleNodeBootstrapInPlace) Load(f asset.FileFetcher) (found bool, err error) {
	return a.load(f, singleNodeBootstrapInPlaceIgnFilename)
}

// verifyBootstrapInPlace validate the number of control plane replica is one and that installation disk is set
func verifyBootstrapInPlace(installConfig *types.InstallConfig) error {
	errorList := field.ErrorList{}
	if installConfig.ControlPlane.Replicas == nil {
		errorList = append(errorList, field.Invalid(field.NewPath("controlPlane", "replicas"), installConfig.ControlPlane.Replicas,
			"bootstrap in place requires ControlPlane.Replicas configuration"))
	} else if *installConfig.ControlPlane.Replicas != 1 {
		errorList = append(errorList, field.Invalid(field.NewPath("controlPlane", "replicas"), installConfig.ControlPlane.Replicas,
			"bootstrap in place requires a single ControlPlane replica"))
	}
	if installConfig.BootstrapInPlace == nil {
		errorList = append(errorList, field.Required(field.NewPath("bootstrapInPlace"), "bootstrapInPlace is required when creating a single node bootstrap-in-place ignition"))
	} else if installConfig.BootstrapInPlace.InstallationDisk == "" {
		errorList = append(errorList, field.Required(field.NewPath("bootstrapInPlace", "installationDisk"),
			"installationDisk must be set the target disk drive for the installation"))
	} else if err := validateBootstrapInPlaceInstallationDisk(
		installConfig.BootstrapInPlace.InstallationDisk,
		field.NewPath("bootstrapInPlace", "installationDisk"),
	); err != nil {
		errorList = append(errorList, err)
	}
	return errorList.ToAggregate()
}

// validateBootstrapInPlaceInstallationDisk enforces that disk is a single absolute
// path suitable as one coreos-installer argument. This is an input-format policy:
// shell-safety for accepted names is provided by quoting in install-to-disk.sh.
// Extra CLI arguments are rejected. Values containing the legacy --copy-network
// token get a migration hint; the flag is never stripped or forwarded.
func validateBootstrapInPlaceInstallationDisk(disk string, fldPath *field.Path) *field.Error {
	if detail := bootstrapInPlaceInstallationDiskDetail(disk); detail != "" {
		return field.Invalid(fldPath, disk, detail)
	}
	return nil
}

// bootstrapInPlaceInstallationDiskDetail returns a field.Invalid detail for a
// malformed installationDisk, or "" when disk is accepted.
func bootstrapInPlaceInstallationDiskDetail(disk string) string {
	fields := strings.Fields(disk)
	if len(fields) != 1 || fields[0] != disk {
		// Migration hint for legacy "<path> --copy-network" (and similar) forms
		// that include other tokens. A whitespace-padded bare flag still fails
		// but gets the generic one-path message.
		if len(fields) >= 2 && installationDiskHasCopyNetwork(disk) {
			return installationDiskCopyNetworkMigrationDetail
		}
		return installationDiskOnePathDetail
	}
	// Exact standalone legacy token only (no surrounding whitespace). Checked
	// before absolute-path validation so users get the migration hint instead
	// of "must be an absolute disk path". Path substrings such as
	// fake--copy-network are not this token and fall through below.
	if disk == "--copy-network" {
		return installationDiskCopyNetworkMigrationDetail
	}
	return singleBootstrapInPlaceDiskPathDetail(disk)
}

func installationDiskHasCopyNetwork(disk string) bool {
	for _, f := range strings.Fields(disk) {
		if f == "--copy-network" {
			return true
		}
	}
	return false
}

// singleBootstrapInPlaceDiskPathDetail returns a detail for an invalid single
// path token, or "" when the path is accepted.
func singleBootstrapInPlaceDiskPathDetail(disk string) string {
	// Reject non-absolute paths, root, and any value that is not already in
	// canonical form. Keep the original disk string for rendering; do not
	// normalize accepted values.
	if !path.IsAbs(disk) || disk == "/" || path.Clean(disk) != disk {
		return installationDiskAbsolutePathDetail
	}
	// Allow-list path and documented udev naming characters, plus '\' for
	// literal \xNN sequences and non-ASCII letters/numbers for UTF-8 names.
	// Shell-safety for accepted values remains the template's shellSingleQuote.
	for _, r := range disk {
		if !allowedBootstrapInPlaceDiskRune(r) {
			return installationDiskCharsetDetail
		}
	}
	return ""
}

// allowedBootstrapInPlaceDiskRune reports whether r may appear in an accepted
// installationDisk value. Permitted ASCII is alphanumerics, '/', and the udev
// punctuation set #+-.:=@_, plus '\' for encoded \xNN name sequences.
func allowedBootstrapInPlaceDiskRune(r rune) bool {
	switch r {
	case '/', '\\', '#', '+', '-', '.', ':', '=', '@', '_':
		return true
	}
	if r <= unicode.MaxASCII {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}
