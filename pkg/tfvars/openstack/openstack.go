// Package openstack contains OpenStack-specific Terraform-variable logic.
package openstack

import (
	"context"

	"github.com/openshift/installer/pkg/asset/installconfig"
	"github.com/openshift/installer/pkg/asset/machines"
)

// TFVars returns an empty JSON object because OpenStack and PowerVC use CAPI
// for infrastructure provisioning and no longer need Terraform variables.
// TODO(CORS-4121): Remove this no-op and its caller when removing the TFVars asset.
func TFVars(
	ctx context.Context,
	installConfig *installconfig.InstallConfig,
	mastersAsset *machines.Master,
	workersAsset *machines.Worker,
	baseImage string,
	clusterID *installconfig.ClusterID,
	bootstrapIgn string,
) ([]byte, error) {
	return []byte("{}"), nil
}
