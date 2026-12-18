package manifests

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	configv1 "github.com/openshift/api/config/v1"
	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/installconfig"
	icazure "github.com/openshift/installer/pkg/asset/installconfig/azure"
	"github.com/openshift/installer/pkg/types"
	azuretypes "github.com/openshift/installer/pkg/types/azure"
	dnstypes "github.com/openshift/installer/pkg/types/dns"
)

func TestGenerateDNSForAzureStackWithUserProvisionedDNS(t *testing.T) {
	installConfig := icBuild.build(
		icBuild.withAzureUserProvisionedDNS("Enabled"),
		func(config *types.InstallConfig) {
			config.Platform.Azure.CloudName = azuretypes.StackCloud
		},
	)
	parents := asset.Parents{}
	parents.Add(
		installconfig.MakeAsset(installConfig),
		&installconfig.ClusterID{InfraID: "test-cluster"},
	)

	dnsAsset := &DNS{}
	require.NoError(t, dnsAsset.Generate(context.Background(), parents))
	require.Len(t, dnsAsset.Files(), 1)

	generated := &configv1.DNS{}
	require.NoError(t, yaml.Unmarshal(dnsAsset.Files()[0].Data, generated))
	require.NotNil(t, generated.Spec.PublicZone)
	require.NotNil(t, generated.Spec.PrivateZone)
	assert.Empty(t, generated.Spec.PublicZone.ID)
	assert.Empty(t, generated.Spec.PrivateZone.ID)
}

func TestGenerateDNSForAzureStackWithInstallerManagedDNS(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		userProvisionedDNS    dnstypes.UserProvisionedDNS
		setUserProvisionedDNS bool
	}{
		{name: "omitted"},
		{
			name:                  "disabled",
			userProvisionedDNS:    dnstypes.UserProvisionedDNSDisabled,
			setUserProvisionedDNS: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpointServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{
					"name": "AzureStack",
					"resourceManagerVMDNSSuffix": "cloudapp.example.test",
					"authentication": {
						"loginEndpoint": "https://login.example.test/",
						"audiences": ["https://management.example.test/"]
					}
				}`))
			}))
			defer endpointServer.Close()
			certPool := x509.NewCertPool()
			certPool.AddCert(endpointServer.Certificate())
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.TLSClientConfig = &tls.Config{RootCAs: certPool}
			originalTransport := http.DefaultTransport
			http.DefaultTransport = transport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })

			installConfig := icBuild.build(
				icBuild.forAzure(),
				func(config *types.InstallConfig) {
					config.BaseDomain = "example.com"
					config.Platform.Azure.CloudName = azuretypes.StackCloud
					config.Platform.Azure.ARMEndpoint = endpointServer.URL
					config.Platform.Azure.BaseDomainResourceGroupName = "dns-rg"
					if tc.setUserProvisionedDNS {
						config.Platform.Azure.UserProvisionedDNS = tc.userProvisionedDNS
					}
				},
			)
			installConfigAsset := installconfig.MakeAsset(installConfig)
			installConfigAsset.Azure = icazure.NewMetadataWithCredentials(
				installConfig.Platform.Azure,
				nil,
				nil,
				&icazure.Credentials{
					SubscriptionID: "test-subscription",
					ClientID:       "test-client",
					ClientSecret:   "test-secret",
					TenantID:       "test-tenant",
				},
			)

			parents := asset.Parents{}
			parents.Add(installConfigAsset, &installconfig.ClusterID{InfraID: "test-cluster"})

			dnsAsset := &DNS{}
			require.NoError(t, dnsAsset.Generate(context.Background(), parents))
			require.Len(t, dnsAsset.Files(), 1)

			generated := &configv1.DNS{}
			require.NoError(t, yaml.Unmarshal(dnsAsset.Files()[0].Data, generated))
			require.NotNil(t, generated.Spec.PrivateZone)
			assert.Equal(t,
				"/subscriptions/test-subscription/resourceGroups/dns-rg/providers/Microsoft.Network/dnszones/example.com",
				generated.Spec.PrivateZone.ID,
			)
		})
	}
}
