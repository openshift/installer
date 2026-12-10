package vsphere

import (
	"context"

	"github.com/pkg/errors"
	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/session"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/mo"
	vim25types "github.com/vmware/govmomi/vim25/types"
	"k8s.io/apimachinery/pkg/util/sets"

	vspheretypes "github.com/openshift/installer/pkg/types/vsphere"
)

//go:generate mockgen -source=./permissions.go -destination=./mock/authmanager_generated.go -package=mock

// AuthManager defines an interface to an implementation of the AuthorizationManager to facilitate mocking
type AuthManager interface {
	FetchUserPrivilegeOnEntities(ctx context.Context, entities []vim25types.ManagedObjectReference, userName string) ([]vim25types.UserPrivilegeResult, error)
	Properties(ctx context.Context, r vim25types.ManagedObjectReference, ps []string, dst interface{}) error
	Reference() vim25types.ManagedObjectReference
}

// SessionManager defines an interface to an implementation of the SessionManager to facilitate mocking.
type SessionManager interface {
	UserSession(ctx context.Context) (*vim25types.UserSession, error)
}

// permissionGroup is the group of permissions needed by cluster creation, operation, or teardown.
type permissionGroup string

// credentialComponent identifies the vSphere consumer that uses a credential.
// Component-scoped credentials must not rely on privileges held by another account.
type credentialComponent string

const (
	componentInstaller              credentialComponent = "installer"
	componentMachineManagement      credentialComponent = "machineManagement"
	componentMachineConfigOperator  credentialComponent = "machineConfigOperator"
	componentStorage                credentialComponent = "storage"
	componentCloudControllerManager credentialComponent = "cloudControllerManager"
	componentVSphereProblemDetector credentialComponent = "vsphereProblemDetector"
)

// PermissionGroupDefinition defines a group of permissions and a related human friendly description
type PermissionGroupDefinition struct {
	/* Permissions array of privileges which correlate with the privileges listed in docs */
	Permissions []string
	/* Description friendly description of privilege group */
	Description string
}

// PrivilegeRelevanceFunc returns true if the associated privilege group privileges should be verified
type PrivilegeRelevanceFunc func(*vspheretypes.Platform) bool

var (
	permissionVcenter      permissionGroup = "vcenter"
	permissionCluster      permissionGroup = "cluster"
	permissionPortgroup    permissionGroup = "portgroup"
	permissionDatacenter   permissionGroup = "datacenter"
	permissionDatastore    permissionGroup = "datastore"
	permissionResourcePool permissionGroup = "resourcepool"
	permissionFolder       permissionGroup = "folder"
)

var permissions = map[permissionGroup]PermissionGroupDefinition{
	// Base set of permissions required for cluster creation
	permissionVcenter: {
		Permissions: []string{
			"Cns.Searchable",
			"InventoryService.Tagging.AttachTag",
			"InventoryService.Tagging.CreateCategory",
			"InventoryService.Tagging.CreateTag",
			"InventoryService.Tagging.DeleteCategory",
			"InventoryService.Tagging.DeleteTag",
			"InventoryService.Tagging.EditCategory",
			"InventoryService.Tagging.EditTag",
			"Sessions.ValidateSession",
			"StorageProfile.Update",
			"StorageProfile.View",
		},
		Description: "vSphere vCenter",
	},
	permissionCluster: {
		Permissions: []string{
			"Resource.AssignVMToPool",
			"VApp.AssignResourcePool",
			"VApp.Import",
			"VirtualMachine.Config.AddNewDisk",
		},
		Description: "vSphere vCenter Cluster",
	},
	permissionPortgroup: {
		Permissions: []string{
			"Network.Assign",
		},
		Description: "vSphere Port Group",
	},
	permissionFolder: {
		Permissions: []string{
			"Resource.AssignVMToPool",
			"VApp.Import",
			"VirtualMachine.Config.AddExistingDisk",
			"VirtualMachine.Config.AddNewDisk",
			"VirtualMachine.Config.AddRemoveDevice",
			"VirtualMachine.Config.AdvancedConfig",
			"VirtualMachine.Config.Annotation",
			"VirtualMachine.Config.CPUCount",
			"VirtualMachine.Config.DiskExtend",
			"VirtualMachine.Config.DiskLease",
			"VirtualMachine.Config.EditDevice",
			"VirtualMachine.Config.Memory",
			"VirtualMachine.Config.RemoveDisk",
			"VirtualMachine.Config.Rename",
			"VirtualMachine.Config.ResetGuestInfo",
			"VirtualMachine.Config.Resource",
			"VirtualMachine.Config.Settings",
			"VirtualMachine.Config.UpgradeVirtualHardware",
			"VirtualMachine.Interact.GuestControl",
			"VirtualMachine.Interact.PowerOff",
			"VirtualMachine.Interact.PowerOn",
			"VirtualMachine.Interact.Reset",
			"VirtualMachine.Inventory.Create",
			"VirtualMachine.Inventory.CreateFromExisting",
			"VirtualMachine.Inventory.Delete",
			"VirtualMachine.Provisioning.Clone",
			"VirtualMachine.Provisioning.MarkAsTemplate",
			"VirtualMachine.Provisioning.DeployTemplate",
			"InventoryService.Tagging.ObjectAttachable",
		},
		Description: "Pre-existing Virtual Machine Folder",
	},
	permissionDatacenter: {
		Permissions: []string{
			"Resource.AssignVMToPool",
			"VApp.Import",
			"VirtualMachine.Config.AddExistingDisk",
			"VirtualMachine.Config.AddNewDisk",
			"VirtualMachine.Config.AddRemoveDevice",
			"VirtualMachine.Config.AdvancedConfig",
			"VirtualMachine.Config.Annotation",
			"VirtualMachine.Config.CPUCount",
			"VirtualMachine.Config.DiskExtend",
			"VirtualMachine.Config.DiskLease",
			"VirtualMachine.Config.EditDevice",
			"VirtualMachine.Config.Memory",
			"VirtualMachine.Config.RemoveDisk",
			"VirtualMachine.Config.Rename",
			"VirtualMachine.Config.ResetGuestInfo",
			"VirtualMachine.Config.Resource",
			"VirtualMachine.Config.Settings",
			"VirtualMachine.Config.UpgradeVirtualHardware",
			"VirtualMachine.Interact.GuestControl",
			"VirtualMachine.Interact.PowerOff",
			"VirtualMachine.Interact.PowerOn",
			"VirtualMachine.Interact.Reset",
			"VirtualMachine.Inventory.Create",
			"VirtualMachine.Inventory.CreateFromExisting",
			"VirtualMachine.Inventory.Delete",
			"VirtualMachine.Provisioning.Clone",
			"VirtualMachine.Provisioning.DeployTemplate",
			"VirtualMachine.Provisioning.MarkAsTemplate",
			"Folder.Create",
			"Folder.Delete",
			"InventoryService.Tagging.ObjectAttachable",
		},
		Description: "vSphere vCenter Datacenter",
	},
	permissionDatastore: {
		Permissions: []string{
			"Datastore.AllocateSpace",
			"Datastore.Browse",
			"Datastore.FileManagement",
			"InventoryService.Tagging.ObjectAttachable",
		},
		Description: "vSphere vCenter Datastore",
	},
	permissionResourcePool: {
		Permissions: []string{
			"Resource.AssignVMToPool",
			"VApp.AssignResourcePool",
			"VApp.Import",
			"VirtualMachine.Config.AddNewDisk",
		},
		Description: "vSphere vCenter Resource Pool",
	},
}

// componentPermissions is the candidate component-scoped privilege matrix.
// Keep these definitions separate from permissions: permissions is the legacy
// combined installer/global-credential matrix used by existing validation.
// The machine-management component is not registered here because its matrix
// is conditional on the failure domain topology; see machineManagementPermissions.
var componentPermissions = map[credentialComponent]map[permissionGroup]PermissionGroupDefinition{
	// The installer account performs validation, inventory discovery,
	// scaffolding (tags, folder, OVF template import, HostGroup VM groups), and
	// destroy. VM provisioning stays on the machine management account.
	componentInstaller: {
		permissionVcenter: {
			Permissions: []string{
				"Cns.Searchable",
				"InventoryService.Tagging.AttachTag",
				"InventoryService.Tagging.CreateCategory",
				"InventoryService.Tagging.CreateTag",
				"InventoryService.Tagging.DeleteCategory",
				"InventoryService.Tagging.DeleteTag",
				"Sessions.ValidateSession",
				"StorageProfile.Update",
				"StorageProfile.View",
			},
			Description: "Installer vCenter tagging, inventory, and policy access",
		},
		permissionCluster: {
			Permissions: []string{
				"Host.Config.Storage",
				"Resource.AssignVMToPool",
				"VApp.AssignResourcePool",
				"VApp.Import",
				"VirtualMachine.Config.AddNewDisk",
			},
			Description: "Installer VM placement and HostGroup reconfiguration",
		},
		permissionPortgroup: {
			Permissions: []string{
				"Network.Assign",
			},
			Description: "Installer network placement",
		},
		permissionDatacenter: {
			Permissions: []string{
				"Folder.Create",
				"Folder.Delete",
				"InventoryService.Tagging.ObjectAttachable",
				"Resource.AssignVMToPool",
				"VApp.Import",
				"VirtualMachine.Config.AddNewDisk",
				"VirtualMachine.Interact.PowerOff",
				"VirtualMachine.Inventory.Create",
				"VirtualMachine.Inventory.Delete",
				"VirtualMachine.Provisioning.MarkAsTemplate",
			},
			Description: "Installer-created Virtual Machine Folder",
		},
		permissionFolder: {
			Permissions: []string{
				"InventoryService.Tagging.ObjectAttachable",
				"Resource.AssignVMToPool",
				"VApp.Import",
				"VirtualMachine.Config.AddNewDisk",
				"VirtualMachine.Interact.PowerOff",
				"VirtualMachine.Inventory.Create",
				"VirtualMachine.Inventory.Delete",
				"VirtualMachine.Provisioning.MarkAsTemplate",
			},
			Description: "Pre-existing Virtual Machine Folder used by the installer",
		},
		permissionDatastore: {
			Permissions: []string{
				"Datastore.AllocateSpace",
				"Datastore.Browse",
				"Datastore.FileManagement",
				"InventoryService.Tagging.ObjectAttachable",
			},
			Description: "Installer datastore access",
		},
		permissionResourcePool: {
			Permissions: []string{
				"Resource.AssignVMToPool",
				"VApp.AssignResourcePool",
				"VApp.Import",
				"VirtualMachine.Config.AddNewDisk",
			},
			Description: "Installer VM placement",
		},
	},
	// The machine management account is used by CAPV, the Machine API, and the
	// Machine Config Operator, including install-time VM cloning through the CAPV
	// identity Secret. The matrix follows 5.0's Machine API minimums plus the
	// reconfiguration and disk-detach calls made by CAPV and the Machine API.
	componentMachineManagement: {
		permissionVcenter: {
			Permissions: []string{
				"InventoryService.Tagging.AttachTag",
				"InventoryService.Tagging.CreateCategory",
				"InventoryService.Tagging.CreateTag",
				"InventoryService.Tagging.DeleteCategory",
				"InventoryService.Tagging.DeleteTag",
				"InventoryService.Tagging.EditCategory",
				"InventoryService.Tagging.EditTag",
				"Sessions.ValidateSession",
				"StorageProfile.Update",
				"StorageProfile.View",
			},
			Description: "Machine API and CAPV vCenter access",
		},
		permissionCluster: {
			Permissions: []string{
				"Resource.AssignVMToPool",
			},
			Description: "Machine API and CAPV VM placement",
		},
		permissionPortgroup: {
			Permissions: []string{
				"Network.Assign",
			},
			Description: "Machine API and CAPV network placement",
		},
		permissionDatastore: {
			Permissions: []string{
				"Datastore.AllocateSpace",
				"Datastore.Browse",
			},
			Description: "Machine API and CAPV datastore access",
		},
		permissionFolder: {
			Permissions: []string{
				"VirtualMachine.Config.AddNewDisk",
				"VirtualMachine.Config.AddRemoveDevice",
				"VirtualMachine.Config.AdvancedConfig",
				"VirtualMachine.Config.Annotation",
				"VirtualMachine.Config.CPUCount",
				"VirtualMachine.Config.DiskExtend",
				"VirtualMachine.Config.EditDevice",
				"VirtualMachine.Config.Memory",
				"VirtualMachine.Config.RemoveDisk",
				// The Machine API sets Annotation on its clone spec, which
				// vSphere documents as requiring Config.Rename.
				"VirtualMachine.Config.Rename",
				"VirtualMachine.Config.Settings",
				"VirtualMachine.Interact.PowerOff",
				"VirtualMachine.Interact.PowerOn",
				"VirtualMachine.Inventory.CreateFromExisting",
				"VirtualMachine.Inventory.Delete",
				"VirtualMachine.Provisioning.Clone",
				"VirtualMachine.Provisioning.DeployTemplate",
			},
			Description: "Machine API and CAPV Virtual Machine access",
		},
		// The data center role is applied with propagation so the folder the
		// installer creates inherits it. It must therefore contain the same VM
		// privileges as the folder role, or clone and lifecycle operations
		// fail on the new folder.
		permissionDatacenter: {
			Permissions: []string{
				"Resource.AssignVMToPool",
				"VirtualMachine.Config.AddNewDisk",
				"VirtualMachine.Config.AddRemoveDevice",
				"VirtualMachine.Config.AdvancedConfig",
				"VirtualMachine.Config.Annotation",
				"VirtualMachine.Config.CPUCount",
				"VirtualMachine.Config.DiskExtend",
				"VirtualMachine.Config.EditDevice",
				"VirtualMachine.Config.Memory",
				"VirtualMachine.Config.RemoveDisk",
				"VirtualMachine.Config.Rename",
				"VirtualMachine.Config.Settings",
				"VirtualMachine.Interact.PowerOff",
				"VirtualMachine.Interact.PowerOn",
				"VirtualMachine.Inventory.CreateFromExisting",
				"VirtualMachine.Inventory.Delete",
				"VirtualMachine.Provisioning.Clone",
				"VirtualMachine.Provisioning.DeployTemplate",
			},
			Description: "Machine API and CAPV datacenter access",
		},
		permissionResourcePool: {
			Permissions: []string{
				"Resource.AssignVMToPool",
				"VirtualMachine.Config.AddNewDisk",
			},
			Description: "Machine API and CAPV resource pool placement",
		},
	},
	// The Machine Config Operator's boot image controller imports and swaps
	// vSphere templates for Machine API MachineSets: it reads inventory,
	// imports an OVA, sets boot options, marks the VM as a template, renames
	// it, attaches tags, and destroys the previous template.
	componentMachineConfigOperator: {
		permissionVcenter: {
			Permissions: []string{
				"InventoryService.Tagging.AttachTag",
				"Sessions.ValidateSession",
			},
			Description: "Machine Config Operator vCenter tagging access",
		},
		permissionFolder: {
			Permissions: []string{
				"InventoryService.Tagging.ObjectAttachable",
				"Resource.AssignVMToPool",
				"VApp.Import",
				// ImportVApp defers to CreateVM_Task, which requires
				// Config.AddNewDisk when the import creates new virtual disks.
				"VirtualMachine.Config.AddNewDisk",
				"VirtualMachine.Config.Rename",
				"VirtualMachine.Config.Settings",
				"VirtualMachine.Inventory.Create",
				"VirtualMachine.Inventory.Delete",
				"VirtualMachine.Provisioning.MarkAsTemplate",
			},
			Description: "Machine Config Operator boot image template access",
		},
		permissionDatacenter: {
			Permissions: []string{
				"InventoryService.Tagging.ObjectAttachable",
				"Resource.AssignVMToPool",
				"VApp.Import",
				"VirtualMachine.Config.AddNewDisk",
				"VirtualMachine.Config.Rename",
				"VirtualMachine.Config.Settings",
				"VirtualMachine.Inventory.Create",
				"VirtualMachine.Inventory.Delete",
				"VirtualMachine.Provisioning.MarkAsTemplate",
			},
			Description: "Machine Config Operator boot image template access",
		},
		permissionResourcePool: {
			Permissions: []string{
				"Resource.AssignVMToPool",
				"VApp.Import",
				"VirtualMachine.Config.AddNewDisk",
			},
			Description: "Machine Config Operator template import placement",
		},
		permissionDatastore: {
			Permissions: []string{
				"Datastore.AllocateSpace",
				"Datastore.Browse",
				"Datastore.FileManagement",
			},
			Description: "Machine Config Operator OVA upload access",
		},
		permissionPortgroup: {
			Permissions: []string{
				"Network.Assign",
			},
			Description: "Machine Config Operator network mapping",
		},
	},
	componentStorage: {
		permissionVcenter: {
			Permissions: []string{"Cns.Searchable", "StorageProfile.View"},
			Description: "vSphere CSI vCenter and storage policy access",
		},
		permissionDatastore: {
			Permissions: []string{"Datastore.FileManagement", "System.Read"},
			Description: "vSphere CSI datastore access",
		},
		permissionCluster: {
			Permissions: []string{"Host.Config.Storage"},
			Description: "vSphere CSI file service cluster access",
		},
		permissionFolder: {
			Permissions: []string{"VirtualMachine.Config.AddExistingDisk", "VirtualMachine.Config.AddRemoveDevice"},
			Description: "vSphere CSI node VM access",
		},
	},
	componentCloudControllerManager: {
		permissionVcenter: {
			Permissions: []string{"System.Read"},
			Description: "vSphere Cloud Controller Manager inventory access",
		},
	},
	componentVSphereProblemDetector: {
		permissionVcenter: {
			Permissions: []string{"System.Read", "StorageProfile.View"},
			Description: "vSphere Problem Detector inventory and policy access",
		},
		permissionDatastore: {
			Permissions: []string{"Datastore.Browse"},
			Description: "vSphere Problem Detector datastore access",
		},
	},
}

// componentPermissionMatrix returns a copy of the registered matrix for
// component, extended with Host.Inventory.EditCluster when hostGroupTopology is
// true because HostGroup failure domains require VM group reconfiguration.
func componentPermissionMatrix(component credentialComponent, hostGroupTopology bool) map[permissionGroup]PermissionGroupDefinition {
	matrix := make(map[permissionGroup]PermissionGroupDefinition, len(componentPermissions[component]))
	for group, definition := range componentPermissions[component] {
		definition.Permissions = append([]string(nil), definition.Permissions...)
		matrix[group] = definition
	}
	if hostGroupTopology {
		cluster := matrix[permissionCluster]
		cluster.Permissions = append(cluster.Permissions, "Host.Inventory.EditCluster")
		matrix[permissionCluster] = cluster
	}
	return matrix
}

// machineManagementPermissions returns the privilege matrix for the machine
// management credentials, used by CAPV, the Machine API, and the Machine
// Config Operator.
func machineManagementPermissions(hostGroupTopology bool) map[permissionGroup]PermissionGroupDefinition {
	return componentPermissionMatrix(componentMachineManagement, hostGroupTopology)
}

// installerPermissions returns the privilege matrix for the installer
// credentials: validation, inventory discovery, scaffolding, OVF template
// import, and destroy.
func installerPermissions(hostGroupTopology bool) map[permissionGroup]PermissionGroupDefinition {
	return componentPermissionMatrix(componentInstaller, hostGroupTopology)
}

// componentPermissionGroup returns a copy of the candidate requirements for a
// component and object group. Copies prevent callers from mutating the matrix.
func componentPermissionGroup(component credentialComponent, group permissionGroup) (PermissionGroupDefinition, bool) {
	groups, found := componentPermissions[component]
	if !found {
		return PermissionGroupDefinition{}, false
	}
	definition, found := groups[group]
	if !found {
		return PermissionGroupDefinition{}, false
	}
	definition.Permissions = append([]string(nil), definition.Permissions...)
	return definition, true
}

// pruneToAvailablePermissions different versions of vCenter support different privileges.  the intent of this method
// is to prune privileges from the check that don't exist.
func pruneToAvailablePermissions(ctx context.Context, manager AuthManager) error {
	var authManagerMo mo.AuthorizationManager
	err := manager.Properties(ctx, manager.Reference(), []string{"privilegeList"}, &authManagerMo)
	if err != nil {
		return err
	}

	availablePermissions := sets.NewString()
	for _, availablePermission := range authManagerMo.PrivilegeList {
		availablePermissions.Insert(availablePermission.PrivId)
	}
	for permissionGroupKey, permissionGroup := range permissions {
		prunedPermissions := sets.NewString(permissionGroup.Permissions...)

		prunedPermissions = prunedPermissions.Intersection(availablePermissions)
		permissions[permissionGroupKey] = PermissionGroupDefinition{
			Permissions: prunedPermissions.List(),
			Description: permissionGroup.Description,
		}
	}
	return nil
}

func newAuthManager(client *vim25.Client) AuthManager {
	authManager := object.NewAuthorizationManager(client)
	return authManager
}

func comparePrivileges(ctx context.Context, validationCtx *validationContext, moRef vim25types.ManagedObjectReference, permissionGroup PermissionGroupDefinition) error {
	authManager := validationCtx.AuthManager
	username := validationCtx.Username
	if username == "" {
		sessionMgr := session.NewManager(validationCtx.Client)
		user, err := sessionMgr.UserSession(ctx)
		if err != nil {
			return errors.Wrap(err, "unable to get user session")
		}
		username = user.UserName
	}
	derived, err := authManager.FetchUserPrivilegeOnEntities(ctx, []vim25types.ManagedObjectReference{moRef}, username)
	if err != nil {
		return errors.Wrap(err, "unable to retrieve privileges")
	}
	var missingPrivileges = ""
	for _, neededPrivilege := range permissionGroup.Permissions {
		var hasPrivilege = false
		for _, userPrivilege := range derived {
			for _, assignedPrivilege := range userPrivilege.Privileges {
				if assignedPrivilege == neededPrivilege {
					hasPrivilege = true
				}
			}
		}
		if !hasPrivilege {
			if missingPrivileges != "" {
				missingPrivileges += ", "
			}
			missingPrivileges += neededPrivilege
		}
	}
	if missingPrivileges != "" {
		return errors.Errorf("privileges missing for %s: %s", permissionGroup.Description, missingPrivileges)
	}
	return nil
}
