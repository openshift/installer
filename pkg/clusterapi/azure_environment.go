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
	"fmt"
	"os"
	"path/filepath"

	azureenv "github.com/Azure/go-autorest/autorest/azure"

	azuretypes "github.com/openshift/installer/pkg/types/azure"
)

const azureStackCloudEnvironmentFilename = "azurestackcloud.json"

// azureStackCloudEnvironmentFile serializes the endpoints discovered for Azure Stack Hub.
func azureStackCloudEnvironmentFile(environment azureenv.Environment) ([]byte, error) {
	contents, err := json.Marshal(environment)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize Azure Stack Hub environment: %w", err)
	}
	return contents, nil
}

func requiresAzureStackCloudEnvironmentFile(cloudName azuretypes.CloudEnvironment) bool {
	return cloudName == azuretypes.StackCloud
}

func addAzureStackAuthorityHost(
	environmentVariables map[string]string,
	cloudName azuretypes.CloudEnvironment,
	environment azureenv.Environment,
) error {
	if !requiresAzureStackCloudEnvironmentFile(cloudName) {
		return nil
	}
	if environment.ActiveDirectoryEndpoint == "" {
		return fmt.Errorf("active directory endpoint is required for Azure Stack Hub")
	}

	environmentVariables["AZURE_AUTHORITY_HOST"] = environment.ActiveDirectoryEndpoint
	return nil
}

func writeAzureStackCloudEnvironmentFile(componentDir string, environment azureenv.Environment) (string, error) {
	contents, err := azureStackCloudEnvironmentFile(environment)
	if err != nil {
		return "", err
	}
	path := filepath.Join(componentDir, azureStackCloudEnvironmentFilename)
	if err := os.WriteFile(path, contents, 0600); err != nil {
		return "", fmt.Errorf("failed to write Azure Stack Hub environment file: %w", err)
	}
	return path, nil
}
