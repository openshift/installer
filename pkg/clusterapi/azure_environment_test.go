/*
Copyright 2026 The OpenShift Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package clusterapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	azureenv "github.com/Azure/go-autorest/autorest/azure"
	"github.com/stretchr/testify/assert"

	azuretypes "github.com/openshift/installer/pkg/types/azure"
)

func TestAzureStackCloudEnvironmentFile(t *testing.T) {
	environment := azureenv.Environment{
		Name:                       "HybridEnvironment",
		ResourceManagerEndpoint:    "https://management.ash.example.com/",
		ActiveDirectoryEndpoint:    "https://login.ash.example.com/",
		TokenAudience:              "https://management.ash.example.com/",
		ResourceManagerVMDNSSuffix: "cloudapp.ash.example.com",
	}

	contents, err := azureStackCloudEnvironmentFile(environment)
	if !assert.NoError(t, err) {
		return
	}

	var result map[string]any
	if !assert.NoError(t, json.Unmarshal(contents, &result)) {
		return
	}
	assert.Equal(t, "HybridEnvironment", result["name"])
	assert.Equal(t, environment.ResourceManagerEndpoint, result["resourceManagerEndpoint"])
	assert.Equal(t, environment.ActiveDirectoryEndpoint, result["activeDirectoryEndpoint"])
	assert.Equal(t, environment.TokenAudience, result["tokenAudience"])
	assert.Equal(t, environment.ResourceManagerVMDNSSuffix, result["resourceManagerVMDNSSuffix"])

	assert.NotContains(t, result, "profile")
}

func TestWriteAzureStackCloudEnvironmentFile(t *testing.T) {
	componentDir := t.TempDir()
	path, err := writeAzureStackCloudEnvironmentFile(
		componentDir,
		azureenv.Environment{Name: "HybridEnvironment"},
	)
	if !assert.NoError(t, err) {
		return
	}
	assert.Equal(t, filepath.Join(componentDir, azureStackCloudEnvironmentFilename), path)

	info, err := os.Stat(path)
	if !assert.NoError(t, err) {
		return
	}
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}

func TestRequiresAzureStackCloudEnvironmentFile(t *testing.T) {
	assert.True(t, requiresAzureStackCloudEnvironmentFile(azuretypes.StackCloud))
	for _, cloudName := range []azuretypes.CloudEnvironment{
		azuretypes.PublicCloud,
		azuretypes.USGovernmentCloud,
		azuretypes.ChinaCloud,
		azuretypes.GermanCloud,
		azuretypes.USSecCloud,
		azuretypes.USNatCloud,
	} {
		assert.Falsef(t, requiresAzureStackCloudEnvironmentFile(cloudName), "%s should not get the Azure Stack Hub environment file", cloudName)
	}
}

func TestAddAzureStackAuthorityHost(t *testing.T) {
	t.Run("Azure Stack Hub uses discovered authority", func(t *testing.T) {
		environmentVariables := map[string]string{}
		environment := azureenv.Environment{ActiveDirectoryEndpoint: "https://login.ash.example.com/"}

		assert.NoError(t, addAzureStackAuthorityHost(environmentVariables, azuretypes.StackCloud, environment))
		assert.Equal(t, environment.ActiveDirectoryEndpoint, environmentVariables["AZURE_AUTHORITY_HOST"])
	})

	t.Run("built-in cloud is unchanged", func(t *testing.T) {
		environmentVariables := map[string]string{}
		environment := azureenv.Environment{ActiveDirectoryEndpoint: "https://login.microsoftonline.com/"}

		assert.NoError(t, addAzureStackAuthorityHost(environmentVariables, azuretypes.PublicCloud, environment))
		assert.NotContains(t, environmentVariables, "AZURE_AUTHORITY_HOST")
	})

	t.Run("Azure Stack Hub requires an authority endpoint", func(t *testing.T) {
		environmentVariables := map[string]string{}

		err := addAzureStackAuthorityHost(environmentVariables, azuretypes.StackCloud, azureenv.Environment{})
		assert.ErrorContains(t, err, "active directory endpoint is required")
		assert.NotContains(t, environmentVariables, "AZURE_AUTHORITY_HOST")
	})

	t.Run("USSec and USNat environment are unchanged", func(t *testing.T) {
		for _, cloudName := range []azuretypes.CloudEnvironment{azuretypes.USSecCloud, azuretypes.USNatCloud} {
			environmentVariables := map[string]string{}
			err := addAzureStackAuthorityHost(environmentVariables, cloudName, azureenv.Environment{})
			assert.NoError(t, err)
			assert.NotContains(t, environmentVariables, "AZURE_AUTHORITY_HOST")
		}
	})
}
