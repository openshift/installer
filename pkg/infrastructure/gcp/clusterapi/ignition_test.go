package clusterapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openshift/installer/pkg/types"
)

type ignitionShim struct {
	Ignition struct {
		Config struct {
			Replace struct {
				Source *string `json:"source"`
			} `json:"replace"`
		} `json:"config"`
		Proxy struct {
			HTTPProxy *string `json:"httpProxy"`
		} `json:"proxy"`
		Version string `json:"version"`
	} `json:"ignition"`
}

func TestBootstrapIgnitionUserData(t *testing.T) {
	const signedURL = "https://storage.googleapis.com/infra-bootstrap-ignition/bootstrap.ign?X-Goog-Algorithm=GOOG4-RSA-SHA256&X-Goog-Signature=abc"

	cases := []struct {
		name      string
		signedURL string
		proxy     *types.Proxy
		wantErr   string
	}{
		{
			name:      "shim points at the signed bootstrap object",
			signedURL: signedURL,
		},
		{
			name:      "proxy settings travel with the shim",
			signedURL: signedURL,
			proxy:     &types.Proxy{HTTPProxy: "http://proxy.example:3128"},
		},
		{
			name:    "empty url is rejected",
			wantErr: "bootstrap ignition URL is empty",
		},
		{
			name:      "blank url is rejected",
			signedURL: "  ",
			wantErr:   "bootstrap ignition URL is empty",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := bootstrapIgnitionUserData(tc.signedURL, "", tc.proxy)
			if tc.wantErr != "" {
				assert.EqualError(t, err, tc.wantErr)
				assert.Nil(t, got)
				return
			}
			assert.NoError(t, err)
			var shim ignitionShim
			assert.NoError(t, json.Unmarshal(got, &shim))
			assert.NotEmpty(t, shim.Ignition.Version)
			if assert.NotNil(t, shim.Ignition.Config.Replace.Source) {
				assert.Equal(t, tc.signedURL, *shim.Ignition.Config.Replace.Source)
			}
			if tc.proxy != nil && assert.NotNil(t, shim.Ignition.Proxy.HTTPProxy) {
				assert.Equal(t, tc.proxy.HTTPProxy, *shim.Ignition.Proxy.HTTPProxy)
			}
		})
	}
}
