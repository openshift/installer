/*
 * Copyright (c) Microsoft Corporation.
 * Licensed under the MIT license.
 */

package identity

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
)

func TestShouldDisableInstanceDiscovery(t *testing.T) {
	tests := []struct {
		name          string
		authorityHost string
		want          bool
	}{
		{name: "empty authority", want: false},
		{name: "public Azure", authorityHost: cloud.AzurePublic.ActiveDirectoryAuthorityHost, want: false},
		{name: "government Azure", authorityHost: cloud.AzureGovernment.ActiveDirectoryAuthorityHost, want: false},
		{name: "China Azure", authorityHost: cloud.AzureChina.ActiveDirectoryAuthorityHost, want: false},
		{name: "German Azure", authorityHost: "https://login.microsoftonline.de/", want: false},
		{name: "custom authority", authorityHost: "https://login.ash.example.test/", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShouldDisableInstanceDiscovery(tt.authorityHost); got != tt.want {
				t.Errorf("ShouldDisableInstanceDiscovery(%q) = %t, want %t", tt.authorityHost, got, tt.want)
			}
		})
	}
}
