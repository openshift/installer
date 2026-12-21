package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openshift/installer/cmd/openshift-install/command"
	"github.com/openshift/installer/pkg/types"
)

func TestPreviewCmd_NoFileWrites(t *testing.T) {
	dir := t.TempDir()
	writeMetadata(t, dir, []byte(`{
		"clusterName": "my-cluster",
		"clusterID": "11111111-1111-1111-1111-111111111111",
		"infraID": "my-cluster-abc12",
		"aws": {
			"region": "us-east-1",
			"identifier": [{"kubernetes.io/cluster/my-cluster-abc12": "owned"}]
		}
	}`))
	before := dirEntries(t, dir)

	t.Setenv("OPENSHIFT_INSTALL_PREVIEW_DESTROY", "true")
	original := previewAWS
	previewAWS = func(_ context.Context, metadata *types.ClusterMetadata) error {
		assert.Equal(t, "aws", metadata.Platform())
		assert.Equal(t, "my-cluster-abc12", metadata.InfraID)
		return nil
	}
	t.Cleanup(func() { previewAWS = original })

	command.RootOpts.Dir = dir
	newDestroyClusterCmd().Run(nil, nil)

	_, statErr := os.Stat(filepath.Join(dir, ".openshift_install.log"))
	assert.ErrorIs(t, statErr, os.ErrNotExist)
	assert.Equal(t, before, dirEntries(t, dir))
}

func TestPreviewCmd_UnsupportedPlatform(t *testing.T) {
	dir := t.TempDir()
	writeMetadata(t, dir, []byte(`{
		"clusterName": "my-cluster",
		"clusterID": "11111111-1111-1111-1111-111111111111",
		"infraID": "my-cluster-abc12",
		"gcp": {"region": "us-east1", "projectID": "example-project"}
	}`))

	buf := capturePreview(t)
	err := runPreviewCmd(dir)
	assert.EqualError(t, err, `preview is currently supported for AWS only, got "gcp"`)
	assert.Empty(t, buf.String())
	_, statErr := os.Stat(filepath.Join(dir, ".openshift_install.log"))
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestPreviewCmd_InvalidMetadata(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		dir := t.TempDir()
		buf := capturePreview(t)
		err := runPreviewCmd(dir)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to load cluster metadata")
		assert.Empty(t, buf.String())
		_, statErr := os.Stat(filepath.Join(dir, ".openshift_install.log"))
		assert.ErrorIs(t, statErr, os.ErrNotExist)
	})

	t.Run("corrupt", func(t *testing.T) {
		dir := t.TempDir()
		writeMetadata(t, dir, []byte(`{not json`))
		buf := capturePreview(t)
		err := runPreviewCmd(dir)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to load cluster metadata")
		assert.NotContains(t, buf.String(), "Teardown Preview")
		_, statErr := os.Stat(filepath.Join(dir, ".openshift_install.log"))
		assert.ErrorIs(t, statErr, os.ErrNotExist)
	})

	t.Run("null", func(t *testing.T) {
		dir := t.TempDir()
		writeMetadata(t, dir, []byte(`null`))
		buf := capturePreview(t)
		err := runPreviewCmd(dir)
		assert.EqualError(t, err, "failed to load cluster metadata: metadata.json is null")
		assert.NotContains(t, buf.String(), "Teardown Preview")
		_, statErr := os.Stat(filepath.Join(dir, ".openshift_install.log"))
		assert.ErrorIs(t, statErr, os.ErrNotExist)
	})
}

func writeMetadata(t *testing.T, dir string, contents []byte) {
	t.Helper()
	err := os.WriteFile(filepath.Join(dir, "metadata.json"), contents, 0o600)
	assert.NoError(t, err)
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	assert.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func capturePreview(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	original := previewOut
	previewOut = buf
	t.Cleanup(func() { previewOut = original })
	return buf
}
