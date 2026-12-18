package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"

	"github.com/openshift/installer/cmd/openshift-install/command"
	"github.com/openshift/installer/pkg/asset/cluster/metadata"
	assetstore "github.com/openshift/installer/pkg/asset/store"
	"github.com/openshift/installer/pkg/clusterapi"
	"github.com/openshift/installer/pkg/destroy"
	awsdestroy "github.com/openshift/installer/pkg/destroy/aws"
	"github.com/openshift/installer/pkg/destroy/bootstrap"
	quotaasset "github.com/openshift/installer/pkg/destroy/quota"
	"github.com/openshift/installer/pkg/metrics/timer"
	"github.com/openshift/installer/pkg/types"
	awstypes "github.com/openshift/installer/pkg/types/aws"

	_ "github.com/openshift/installer/pkg/destroy/aws"
	_ "github.com/openshift/installer/pkg/destroy/azure"
	_ "github.com/openshift/installer/pkg/destroy/baremetal"
	_ "github.com/openshift/installer/pkg/destroy/gcp"
	_ "github.com/openshift/installer/pkg/destroy/ibmcloud"
	_ "github.com/openshift/installer/pkg/destroy/nutanix"
	_ "github.com/openshift/installer/pkg/destroy/openstack"
	_ "github.com/openshift/installer/pkg/destroy/ovirt"
	_ "github.com/openshift/installer/pkg/destroy/powervc"
	_ "github.com/openshift/installer/pkg/destroy/powervs"
	_ "github.com/openshift/installer/pkg/destroy/vsphere"
)

func newDestroyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "destroy",
		Short: "Destroy part of an OpenShift cluster",
		Long:  "",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newDestroyBootstrapCmd())
	cmd.AddCommand(newDestroyClusterCmd())
	return cmd
}

// previewOut receives the teardown preview. Tests replace it to capture output.
var previewOut io.Writer = os.Stdout

// previewAWS lists AWS deletion candidates. Tests replace it to avoid live AWS calls.
var previewAWS = previewAWSCluster

func newDestroyClusterCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cluster",
		Short: "Destroy an OpenShift cluster",
		Args:  cobra.ExactArgs(0),
		Run: func(_ *cobra.Command, _ []string) {
			// Preview runs before SetupFileHook so the log file is never created.
			if os.Getenv("OPENSHIFT_INSTALL_PREVIEW_DESTROY") != "" {
				logrus.Warn("OPENSHIFT_INSTALL_PREVIEW_DESTROY is set. " +
					"Listing deletion candidates only. This is a dev/debug tool.")
				if err := runPreviewCmd(command.RootOpts.Dir); err != nil {
					logrus.Fatal(err)
				}
				return
			}

			cleanup := command.SetupFileHook(command.RootOpts.Dir)
			defer cleanup()

			err := runDestroyCmd(command.RootOpts.Dir, os.Getenv("OPENSHIFT_INSTALL_REPORT_QUOTA_FOOTPRINT") == "true")
			if err != nil {
				logrus.Fatal(err)
			}
			logrus.Infof("Uninstallation complete!")
		},
	}
}

func runPreviewCmd(directory string) error {
	clusterMetadata, err := metadata.Load(directory)
	if err != nil {
		return fmt.Errorf("failed to load cluster metadata: %w", err)
	}
	// Load returns a nil metadata value and no error when the file is JSON null.
	if clusterMetadata == nil {
		return fmt.Errorf("failed to load cluster metadata: metadata.json is null")
	}
	if clusterMetadata.Platform() != awstypes.Name {
		return fmt.Errorf("preview is currently supported for AWS only, got %q", clusterMetadata.Platform())
	}
	return previewAWS(context.Background(), clusterMetadata)
}

func previewAWSCluster(ctx context.Context, clusterMetadata *types.ClusterMetadata) error {
	logger := logrus.StandardLogger()
	destroyer, err := awsdestroy.New(logger, clusterMetadata)
	if err != nil {
		return fmt.Errorf("failed to initialize AWS destroyer: %w", err)
	}
	uninstaller, ok := destroyer.(*awsdestroy.ClusterUninstaller)
	if !ok {
		return fmt.Errorf("failed to initialize AWS destroyer: unexpected destroyer type %T", destroyer)
	}

	candidates, findErr := uninstaller.PreviewResources(ctx)
	if _, err := fmt.Fprint(previewOut, awsdestroy.FormatPreview(uninstaller.ClusterID, uninstaller.Region, candidates, findErr)); err != nil {
		return fmt.Errorf("failed to write teardown preview: %w", err)
	}
	if findErr != nil {
		return fmt.Errorf("INCOMPLETE: some lookups failed: %w", findErr)
	}
	return nil
}

func runDestroyCmd(directory string, reportQuota bool) error {
	timer.StartTimer(timer.TotalTimeElapsed)
	destroyer, err := destroy.New(logrus.StandardLogger(), directory)
	if err != nil {
		return fmt.Errorf("failed while preparing to destroy cluster: %w", err)
	}
	quota, err := destroyer.Run()
	if err != nil {
		return fmt.Errorf("failed to destroy cluster: %w", err)
	}

	if reportQuota {
		if err := quotaasset.WriteQuota(directory, quota); err != nil {
			return fmt.Errorf("failed to record quota: %w", err)
		}
	}

	store, err := assetstore.NewStore(directory)
	if err != nil {
		return fmt.Errorf("failed to create asset store: %w", err)
	}
	for _, asset := range clusterTarget.assets {
		if err := store.Destroy(asset); err != nil {
			return fmt.Errorf("failed to destroy asset %q: %w", asset.Name(), err)
		}
	}

	// delete the state file as well
	err = store.DestroyState()
	if err != nil {
		return fmt.Errorf("failed to remove state file: %w", err)
	}

	// delete terraform files
	tfstateFiles, err := filepath.Glob(filepath.Join(directory, "*.tfstate"))
	if err != nil {
		return fmt.Errorf("failed to glob for tfstate files: %w", err)
	}
	tfvarsFiles, err := filepath.Glob(filepath.Join(directory, "*.tfvars.json"))
	if err != nil {
		return fmt.Errorf("failed to glob for tfvars files: %w", err)
	}
	for _, f := range append(tfstateFiles, tfvarsFiles...) {
		if err := os.Remove(f); err != nil {
			return fmt.Errorf("failed to remove terraform file %q: %w", f, err)
		}
	}

	// ensure capi etcd data store and capi artifacts are cleaned up
	capiArtifactsDir := filepath.Join(directory, clusterapi.ArtifactsDir)
	if err := os.RemoveAll(capiArtifactsDir); err != nil {
		logrus.Warnf("failed to remove %s: %v", capiArtifactsDir, err)
	}

	timer.StopTimer(timer.TotalTimeElapsed)
	timer.LogSummary()

	return nil
}

func newDestroyBootstrapCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "bootstrap",
		Short: "Destroy the bootstrap resources",
		Args:  cobra.ExactArgs(0),
		Run: func(cmd *cobra.Command, args []string) {
			cleanup := command.SetupFileHook(command.RootOpts.Dir)
			defer cleanup()

			timer.StartTimer(timer.TotalTimeElapsed)
			err := bootstrap.Destroy(context.TODO(), command.RootOpts.Dir)
			if err != nil {
				logrus.Fatal(err)
			}
			timer.StopTimer(timer.TotalTimeElapsed)
			timer.LogSummary()
		},
	}
}
