package clusterapi

import (
	"context"
	"fmt"
	"testing"

	ibms3 "github.com/IBM/ibm-cos-sdk-go/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	ibmcloudic "github.com/openshift/installer/pkg/asset/installconfig/ibmcloud"
	"github.com/openshift/installer/pkg/asset/installconfig/ibmcloud/mock"
)

const (
	testInstanceID = "test-cos-instance-id"
	testBucketName = "test-cluster-bootstrap-ign"
	testRegion     = "us-south"
)

// TestCleanupIgnitionCOSBucket covers the bootstrap ignition Bucket cleanup, which has to
// tolerate the Bucket already being gone so that destroy can be run more than once.
func TestCleanupIgnitionCOSBucket(t *testing.T) {
	cases := []struct {
		name string

		expect        func(client *mock.MockAPI)
		expectedError string
	}{{
		name: "empty bucket is deleted",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().GetCOSBucketByName(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(&ibms3.Bucket{Name: ptr.To(testBucketName)}, nil)
			client.EXPECT().ListCOSObjects(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(&ibms3.ListObjectsOutput{}, nil)
			client.EXPECT().DeleteCOSBucket(gomock.Any(), testInstanceID, testBucketName, testRegion).Return(nil)
		},
	}, {
		name: "objects are removed before the bucket",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().GetCOSBucketByName(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(&ibms3.Bucket{Name: ptr.To(testBucketName)}, nil)
			client.EXPECT().ListCOSObjects(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(&ibms3.ListObjectsOutput{Contents: []*ibms3.Object{{Key: ptr.To("bootstrap.ign")}}}, nil)
			client.EXPECT().DeleteCOSObject(gomock.Any(), testInstanceID, testBucketName, "bootstrap.ign", testRegion).Return(nil)
			client.EXPECT().DeleteCOSBucket(gomock.Any(), testInstanceID, testBucketName, testRegion).Return(nil)
		},
	}, {
		// A bucket that is already gone is the desired end state, so cleanup is skipped
		// rather than aborting the rest of the bootstrap teardown.
		name: "missing bucket is skipped",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().GetCOSBucketByName(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(nil, fmt.Errorf("failed to find bucket: %w", &ibmcloudic.COSResourceNotFoundError{}))
		},
	}, {
		name: "nil bucket is skipped",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().GetCOSBucketByName(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(nil, nil)
		},
	}, {
		name: "lookup failure is fatal",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().GetCOSBucketByName(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(nil, fmt.Errorf("service unavailable"))
		},
		expectedError: "failed checking for ignition bucket",
	}, {
		name: "bucket deletion failure is fatal",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().GetCOSBucketByName(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(&ibms3.Bucket{Name: ptr.To(testBucketName)}, nil)
			client.EXPECT().ListCOSObjects(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(&ibms3.ListObjectsOutput{}, nil)
			client.EXPECT().DeleteCOSBucket(gomock.Any(), testInstanceID, testBucketName, testRegion).
				Return(fmt.Errorf("access denied"))
		},
		expectedError: "failed to delete ignition cos bucket",
	}}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			defer mockCtrl.Finish()
			client := mock.NewMockAPI(mockCtrl)
			tc.expect(client)

			err := cleanupIgnitionCOSBucket(context.Background(), client, testInstanceID, testBucketName, testRegion)

			if tc.expectedError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.expectedError)
				return
			}
			assert.NoError(t, err)
		})
	}
}

// TestCleanupIgnitionCOSInstance covers the COS Instance cleanup, which only removes the
// Instance once nothing the cluster still needs is left inside it.
func TestCleanupIgnitionCOSInstance(t *testing.T) {
	cases := []struct {
		name string

		expect        func(client *mock.MockAPI)
		expectedError string
	}{{
		name: "empty instance is deleted",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().ListCOSBuckets(gomock.Any(), testInstanceID, testRegion).
				Return(&ibms3.ListBucketsOutput{}, nil)
			client.EXPECT().DeleteCOSInstance(gomock.Any(), testInstanceID).Return(nil)
		},
	}, {
		name: "nil bucket listing is treated as empty",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().ListCOSBuckets(gomock.Any(), testInstanceID, testRegion).Return(nil, nil)
			client.EXPECT().DeleteCOSInstance(gomock.Any(), testInstanceID).Return(nil)
		},
	}, {
		// The ignition bucket can still be listed right after its deletion, so an instance
		// holding nothing else is still cleaned up.
		name: "instance holding only the ignition bucket is deleted",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().ListCOSBuckets(gomock.Any(), testInstanceID, testRegion).
				Return(&ibms3.ListBucketsOutput{Buckets: []*ibms3.Bucket{{Name: ptr.To(testBucketName)}}}, nil)
			client.EXPECT().DeleteCOSInstance(gomock.Any(), testInstanceID).Return(nil)
		},
	}, {
		// The VSI image bucket is still needed, so the instance has to stay.
		name: "instance holding another bucket is kept",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().ListCOSBuckets(gomock.Any(), testInstanceID, testRegion).
				Return(&ibms3.ListBucketsOutput{Buckets: []*ibms3.Bucket{{Name: ptr.To("test-cluster-vsi-image")}}}, nil)
		},
	}, {
		name: "instance holding several buckets is kept",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().ListCOSBuckets(gomock.Any(), testInstanceID, testRegion).
				Return(&ibms3.ListBucketsOutput{Buckets: []*ibms3.Bucket{
					{Name: ptr.To(testBucketName)},
					{Name: ptr.To("test-cluster-vsi-image")},
				}}, nil)
		},
	}, {
		name: "unnamed single bucket is kept",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().ListCOSBuckets(gomock.Any(), testInstanceID, testRegion).
				Return(&ibms3.ListBucketsOutput{Buckets: []*ibms3.Bucket{{}}}, nil)
		},
	}, {
		name: "bucket listing failure is fatal",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().ListCOSBuckets(gomock.Any(), testInstanceID, testRegion).
				Return(nil, fmt.Errorf("service unavailable"))
		},
		expectedError: "failed listing cos buckets in cos instance",
	}, {
		name: "instance deletion failure is fatal",
		expect: func(client *mock.MockAPI) {
			client.EXPECT().ListCOSBuckets(gomock.Any(), testInstanceID, testRegion).
				Return(&ibms3.ListBucketsOutput{}, nil)
			client.EXPECT().DeleteCOSInstance(gomock.Any(), testInstanceID).
				Return(fmt.Errorf("access denied"))
		},
		expectedError: "failed to delete empty cos instance",
	}}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			defer mockCtrl.Finish()
			client := mock.NewMockAPI(mockCtrl)
			tc.expect(client)

			err := cleanupIgnitionCOSInstance(context.Background(), client, testInstanceID, testBucketName, testRegion)

			if tc.expectedError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.expectedError)
				return
			}
			assert.NoError(t, err)
		})
	}
}
