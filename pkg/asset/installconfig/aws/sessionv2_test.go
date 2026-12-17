package aws

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openshift/installer/pkg/version"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestAWSUserAgent(t *testing.T) {
	const testVersion = "5.2.0-test"

	origVersion := version.Raw
	version.Raw = testVersion
	t.Cleanup(func() {
		version.Raw = origVersion
	})

	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_CA_BUNDLE", "")

	cases := []struct {
		name                  string
		userAgentConstant     string
		expectedConstant      string
		clientOpts            []func(*ec2.Options)
		expectedHeaderSegment string
	}{
		{
			name:                  "installer default user agent",
			userAgentConstant:     OpenShiftInstallerUserAgent,
			expectedConstant:      "OpenShift/5.x Installer",
			expectedHeaderSegment: "OpenShift-5.x-Installer/" + testVersion,
		},
		{
			name:              "gather user agent",
			userAgentConstant: OpenShiftInstallerGatherUserAgent,
			expectedConstant:  "OpenShift/5.x Gather",
			clientOpts: []func(*ec2.Options){
				ec2.WithAPIOptions(awsmiddleware.AddUserAgentKeyValue(OpenShiftInstallerGatherUserAgent, version.Raw)),
			},
			expectedHeaderSegment: "OpenShift-5.x-Gather/" + testVersion,
		},
		{
			name:              "destroyer user agent",
			userAgentConstant: OpenShiftInstallerDestroyerUserAgent,
			expectedConstant:  "OpenShift/5.x Destroyer",
			clientOpts: []func(*ec2.Options){
				ec2.WithAPIOptions(awsmiddleware.AddUserAgentKeyValue(OpenShiftInstallerDestroyerUserAgent, version.Raw)),
			},
			expectedHeaderSegment: "OpenShift-5.x-Destroyer/" + testVersion,
		},
	}

	stopErr := errors.New("stop request after capturing user agent")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expectedConstant, tc.userAgentConstant)

			var capturedUserAgent string

			httpClient := &http.Client{
				Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					capturedUserAgent = req.Header.Get("User-Agent")
					return nil, stopErr
				}),
			}

			cfg, err := GetConfigWithOptions(
				context.Background(),
				config.WithRegion("us-east-1"),
				config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("AKIAEXAMPLE", "secret", "")),
				config.WithSharedConfigFiles([]string{}),
				config.WithSharedCredentialsFiles([]string{}),
				config.WithRetryer(func() aws.Retryer { return aws.NopRetryer{} }),
				config.WithHTTPClient(httpClient),
			)
			require.NoError(t, err)

			client := ec2.NewFromConfig(cfg, tc.clientOpts...)
			_, err = client.DescribeRegions(context.Background(), &ec2.DescribeRegionsInput{})
			require.ErrorIs(t, err, stopErr)

			assert.Contains(t, capturedUserAgent, tc.expectedHeaderSegment)
			assert.NotContains(t, capturedUserAgent, "OpenShift-4.x")
			assert.NotContains(t, capturedUserAgent, "OpenShift/4.x")
		})
	}
}
