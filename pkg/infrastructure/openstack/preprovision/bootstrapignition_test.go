package preprovision

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	igntypes "github.com/coreos/ignition/v2/config/v3_2/types"
	"github.com/coreos/ignition/v2/config/validate"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/vincent-petithory/dataurl"

	"github.com/openshift/installer/pkg/types"
)

func TestBuildBootstrapIgnitionShim(t *testing.T) {
	certificates := testCABundles(t, 100)
	cloudCA, proxyCA := certificates[0], certificates[1]
	proxy := &types.Proxy{
		HTTPProxy:  "http://proxy.example.com:3128",
		HTTPSProxy: "https://proxy.example.com:3130",
		NoProxy:    "localhost,.example.org",
	}
	tests := []struct {
		name         string
		cloudCA      string
		additional   string
		proxy        *types.Proxy
		wantCAs      []string
		wantError    string
		wantFallback bool
	}{
		{name: "no custom trust"},
		{name: "cloud trust only", cloudCA: cloudCA, wantCAs: []string{cloudCA}},
		{name: "proxy trust only", additional: proxyCA, proxy: proxy, wantCAs: []string{proxyCA}},
		{name: "both trust sources", cloudCA: cloudCA, additional: proxyCA, proxy: proxy, wantCAs: []string{cloudCA, proxyCA}},
		{name: "multiple additional certificates", additional: cloudCA + proxyCA, wantCAs: []string{cloudCA, proxyCA}},
		{name: "identical trust sources", cloudCA: cloudCA, additional: cloudCA, wantCAs: []string{cloudCA}},
		{name: "overlapping trust sources", cloudCA: cloudCA + proxyCA, additional: proxyCA + cloudCA, wantCAs: []string{cloudCA, proxyCA}},
		{name: "duplicate cloud certificates", cloudCA: cloudCA + cloudCA, wantCAs: []string{cloudCA}},
		{name: "duplicate additional certificates", additional: proxyCA + proxyCA, wantCAs: []string{proxyCA}},
		{name: "duplicates with different line endings", cloudCA: cloudCA, additional: strings.ReplaceAll(cloudCA, "\n", "\r\n"), wantCAs: []string{cloudCA}},
		{name: "large repeated bundle", additional: strings.Repeat(proxyCA, 100), wantCAs: []string{proxyCA}},
		{name: "whitespace", cloudCA: "\n" + cloudCA + "\n", additional: "\n" + proxyCA + "\n", wantCAs: []string{cloudCA, proxyCA}},
		{name: "invalid cloud trust", cloudCA: "invalid", wantError: "failed to parse clouds.yaml cacert bundle"},
		{name: "invalid additional trust", additional: "invalid", wantError: "failed to parse additionalTrustBundle"},
		{name: "invalid trailing additional data", additional: proxyCA + "invalid", wantError: "failed to parse additionalTrustBundle"},
		{name: "oversized additional trust without cloud trust", additional: strings.Join(certificates, ""), proxy: proxy, wantFallback: true},
		{name: "oversized additional trust with cloud trust", cloudCA: cloudCA, additional: strings.Join(certificates, ""), proxy: proxy, wantCAs: []string{cloudCA}, wantFallback: true},
		{name: "combined bundles exceed limit", cloudCA: strings.Join(certificates[:10], ""), additional: strings.Join(certificates[10:30], ""), proxy: proxy, wantCAs: certificates[:10], wantFallback: true},
		{name: "oversized cloud trust", cloudCA: strings.Join(certificates, ""), wantError: "rendered bootstrap ignition shim exceeds the 64KB limit for nova user data -- try reducing the size of the cacert bundle in clouds.yaml or additionalTrustBundle in install-config.yaml"},
		{name: "both bundles oversized", cloudCA: strings.Join(certificates, ""), additional: strings.Join(certificates, ""), wantError: "rendered bootstrap ignition shim exceeds the 64KB limit"},
		{name: "oversized cloud trust with small additional bundle", cloudCA: strings.Join(certificates, ""), additional: proxyCA, wantError: "rendered bootstrap ignition shim exceeds the 64KB limit"},
		{name: "malformed oversized additional trust", additional: strings.Join(certificates, "") + "invalid", wantError: "failed to parse additionalTrustBundle"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := logrus.StandardLogger()
			oldOutput, oldLevel := logger.Out, logger.GetLevel()
			logger.SetOutput(&logs)
			logger.SetLevel(logrus.WarnLevel)
			t.Cleanup(func() {
				logger.SetOutput(oldOutput)
				logger.SetLevel(oldLevel)
			})

			const configURL = "https://image.example.com/v2/images/bootstrap/file"
			data, err := buildBootstrapIgnitionShim(configURL, "test-token", "test-cluster-", tc.proxy, []byte(tc.cloudCA), tc.additional)
			if tc.wantFallback {
				assert.Contains(t, logs.String(), "falling back to the clouds.yaml cacert bundle only")
				assert.Contains(t, logs.String(), "Certificates from additionalTrustBundle that are not in cacert will be omitted")
				assert.Contains(t, logs.String(), "Bootstrap may fail")
				assert.Contains(t, logs.String(), "HTTPS proxy")
				assert.Contains(t, logs.String(), "include only the required certificates")
			} else {
				assert.Empty(t, logs.String())
			}
			if tc.wantError != "" {
				assert.ErrorContains(t, err, tc.wantError)
				assert.Nil(t, data)
				return
			}
			if !assert.NoError(t, err) {
				return
			}

			assert.LessOrEqual(t, len(base64.StdEncoding.EncodeToString(data)), 65535)
			if tc.wantFallback {
				legacy, err := buildBootstrapIgnitionShim(configURL, "test-token", "test-cluster-", tc.proxy, []byte(tc.cloudCA), "")
				assert.NoError(t, err)
				assert.Equal(t, legacy, data)
			}

			var config igntypes.Config
			if !assert.NoError(t, json.Unmarshal(data, &config)) {
				return
			}
			report := validate.ValidateWithContext(config, data)
			assert.False(t, report.IsFatal(), report.String())
			refs := config.Ignition.Security.TLS.CertificateAuthorities
			if assert.Len(t, refs, len(tc.wantCAs)) {
				for i, ref := range refs {
					assert.Equal(t, tc.wantCAs[i], decodeShimResource(t, ref))
				}
			}
			if tc.proxy == nil {
				assert.Equal(t, igntypes.Proxy{}, config.Ignition.Proxy)
			} else {
				assert.Equal(t, tc.proxy.HTTPProxy, *config.Ignition.Proxy.HTTPProxy)
				assert.Equal(t, tc.proxy.HTTPSProxy, *config.Ignition.Proxy.HTTPSProxy)
				assert.Equal(t, []igntypes.NoProxyItem{"localhost", ".example.org"}, config.Ignition.Proxy.NoProxy)
			}
			if assert.Len(t, config.Ignition.Config.Merge, 1) {
				resource := config.Ignition.Config.Merge[0]
				assert.Equal(t, configURL, *resource.Source)
				if assert.Len(t, resource.HTTPHeaders, 1) {
					assert.Equal(t, "X-Auth-Token", resource.HTTPHeaders[0].Name)
					assert.Equal(t, "test-token", *resource.HTTPHeaders[0].Value)
				}
			}
			if assert.Len(t, config.Storage.Files, 2) {
				assert.Equal(t, "/etc/hostname", config.Storage.Files[0].Path)
				assert.Equal(t, "test-cluster-bootstrap", decodeShimResource(t, config.Storage.Files[0].Contents))
				assert.Equal(t, "/opt/openshift/tls/cloud-ca-cert.pem", config.Storage.Files[1].Path)
				// Additional trust must not leak into the cloud-specific CA file.
				assert.Equal(t, tc.cloudCA, decodeShimResource(t, config.Storage.Files[1].Contents))
			}
		})
	}
}

func decodeShimResource(t *testing.T, resource igntypes.Resource) string {
	t.Helper()
	if !assert.NotNil(t, resource.Source) {
		return ""
	}
	decoded, err := dataurl.DecodeString(*resource.Source)
	if !assert.NoError(t, err) {
		return ""
	}
	return string(decoded.Data)
}

func testCABundles(t *testing.T, count int) []string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	certificates := make([]string, count)
	for i := range certificates {
		template := &x509.Certificate{
			SerialNumber:          big.NewInt(int64(i + 1)),
			Subject:               pkix.Name{CommonName: "test CA", Organization: []string{"installer tests"}},
			NotBefore:             time.Unix(0, 0),
			NotAfter:              time.Unix(4102444800, 0),
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign,
		}
		der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		certificates[i] = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	}
	return certificates
}
