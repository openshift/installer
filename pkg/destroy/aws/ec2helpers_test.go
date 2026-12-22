package aws

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	ec2v2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/sets"
)

func TestFindEC2InstancesPartitionARNs(t *testing.T) {
	const accountID = "123456789012"

	xmlResponse := `<?xml version="1.0" encoding="UTF-8"?>
<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
  <requestId>test-request-id</requestId>
  <reservationSet>
    <item>
      <reservationId>r-1234567890abcdef0</reservationId>
      <ownerId>` + accountID + `</ownerId>
      <instancesSet>
        <item>
          <instanceId>i-running</instanceId>
          <instanceState>
            <code>16</code>
            <name>running</name>
          </instanceState>
        </item>
        <item>
          <instanceId>i-shuttingdown</instanceId>
          <instanceState>
            <code>32</code>
            <name>shutting-down</name>
          </instanceState>
        </item>
        <item>
          <instanceId>i-terminated</instanceId>
          <instanceState>
            <code>48</code>
            <name>terminated</name>
          </instanceState>
        </item>
      </instancesSet>
    </item>
  </reservationSet>
</DescribeInstancesResponse>`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		if _, err := w.Write([]byte(xmlResponse)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	tests := []struct {
		name              string
		region            string
		expectedPartition string
	}{
		{name: "standard AWS partition", region: "us-east-1", expectedPartition: "aws"},
		{name: "GovCloud partition", region: "us-gov-west-1", expectedPartition: "aws-us-gov"},
		{name: "China partition", region: "cn-north-1", expectedPartition: "aws-cn"},
		{name: "ISO partition", region: "us-iso-east-1", expectedPartition: "aws-iso"},
		{name: "ISOB partition", region: "us-isob-east-1", expectedPartition: "aws-iso-b"},
		{name: "EUSC partition", region: "eusc-de-east-1", expectedPartition: "aws-eusc"},
	}

	logger := logrus.New()
	logger.SetOutput(io.Discard)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			uninstaller := &ClusterUninstaller{Region: tc.region}
			partitionID, err := uninstaller.GetPartitionID(ctx)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedPartition, partitionID)

			ec2Client := ec2v2.New(ec2v2.Options{
				Region:       tc.region,
				BaseEndpoint: aws.String(server.URL),
				Credentials:  aws.AnonymousCredentials{},
			})

			deleted := sets.New[string]()
			filters := []Filter{{"kubernetes.io/cluster/test": "owned"}}

			running, notTerminated, err := findEC2Instances(ctx, ec2Client, partitionID, deleted, filters, logger)
			require.NoError(t, err)

			expectedPrefix := "arn:" + tc.expectedPartition + ":ec2:" + tc.region + ":" + accountID + ":instance/"
			assert.Equal(t, []string{expectedPrefix + "i-running"}, running)
			assert.Equal(t, []string{expectedPrefix + "i-running", expectedPrefix + "i-shuttingdown"}, notTerminated)
			assert.True(t, deleted.Has(expectedPrefix+"i-terminated"), "expected deleted set to contain %s, got %v", expectedPrefix+"i-terminated", deleted.UnsortedList())
		})
	}
}

func TestFindEC2InstancesEmptyPartition(t *testing.T) {
	ec2Client := ec2v2.New(ec2v2.Options{
		Region:      "us-east-1",
		Credentials: aws.AnonymousCredentials{},
	})
	logger := logrus.New()
	logger.SetOutput(io.Discard)

	_, _, err := findEC2Instances(context.Background(), ec2Client, "", sets.New[string](), nil, logger)
	require.EqualError(t, err, "AWS partition ID is not configured")
}
