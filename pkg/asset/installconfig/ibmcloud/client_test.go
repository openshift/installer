package ibmcloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/IBM/go-sdk-core/v5/core"
	"github.com/IBM/platform-services-go-sdk/resourcecontrollerv2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestControllerClient returns a Client whose Resource Controller API talks to a fake
// server serving the supplied handlers.
func newTestControllerClient(t *testing.T, handlers map[string]http.HandlerFunc) *Client {
	t.Helper()

	mux := http.NewServeMux()
	for path, handler := range handlers {
		mux.HandleFunc(path, handler)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	controllerAPI, err := resourcecontrollerv2.NewResourceControllerV2(&resourcecontrollerv2.ResourceControllerV2Options{
		URL:           server.URL,
		Authenticator: &core.NoAuthAuthenticator{},
	})
	require.NoError(t, err)

	return &Client{controllerAPI: controllerAPI}
}

func writeResponse(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := w.Write([]byte(body))
	assert.NoError(t, err)
}

// TestGetCOSInstanceByName covers the COS Instance lookup by name. The Resource Controller
// reports no match as an empty collection rather than an error, and by default only lists
// instances in state active or provisioning, so a deleted instance drops out of the results
// straight away.
func TestGetCOSInstanceByName(t *testing.T) {
	cases := []struct {
		name string

		cosName string
		body    string

		expectedName   string
		expectNotFound bool
	}{{
		name:         "matching instance is returned",
		cosName:      "cluster-cos",
		body:         `{"rows_count":1,"resources":[{"id":"guid","name":"cluster-cos","state":"active"}]}`,
		expectedName: "cluster-cos",
	}, {
		// No match is an HTTP 200 carrying an empty collection, which is what the synthesized
		// COSResourceNotFoundError is built from.
		name:           "empty result is reported as not found",
		cosName:        "cluster-cos",
		body:           `{"rows_count":0,"resources":[]}`,
		expectNotFound: true,
	}, {
		name:           "non matching name is reported as not found",
		cosName:        "cluster-cos",
		body:           `{"rows_count":1,"resources":[{"id":"guid","name":"other-cos","state":"active"}]}`,
		expectNotFound: true,
	}, {
		name:           "instance without a name is skipped",
		cosName:        "cluster-cos",
		body:           `{"rows_count":1,"resources":[{"id":"guid","state":"active"}]}`,
		expectNotFound: true,
	}}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotQuery map[string][]string
			client := newTestControllerClient(t, map[string]http.HandlerFunc{
				"/v2/resource_instances": func(w http.ResponseWriter, r *http.Request) {
					gotQuery = r.URL.Query()
					writeResponse(t, w, http.StatusOK, tc.body)
				},
			})

			instance, err := client.GetCOSInstanceByName(context.Background(), tc.cosName)

			// The name has to be filtered on in the request. Filtering only on the response
			// would miss the instance once the account holds enough COS Instances to push it
			// past the first page of results.
			assert.Equal(t, []string{tc.cosName}, gotQuery["name"], "name filter sent to the API")
			assert.Equal(t, []string{cosServiceID}, gotQuery["resource_id"], "COS resource id filter sent to the API")

			var notFound *COSResourceNotFoundError
			assert.Equal(t, tc.expectNotFound, errors.As(err, &notFound), "COSResourceNotFoundError match")

			if tc.expectNotFound {
				assert.Nil(t, instance)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, instance)
			assert.Equal(t, tc.expectedName, *instance.Name)
		})
	}
}

// TestGetCOSInstanceByNameError checks that a failed lookup stays fatal rather than being
// reported as a missing COS Instance.
func TestGetCOSInstanceByNameError(t *testing.T) {
	client := newTestControllerClient(t, map[string]http.HandlerFunc{
		"/v2/resource_instances": func(w http.ResponseWriter, _ *http.Request) {
			writeResponse(t, w, http.StatusInternalServerError, `{"message":"internal server error"}`)
		},
	})

	instance, err := client.GetCOSInstanceByName(context.Background(), "cluster-cos")
	require.Error(t, err)
	assert.Nil(t, instance)
	assert.Contains(t, err.Error(), "failed to list cos instances")

	var notFound *COSResourceNotFoundError
	assert.False(t, errors.As(err, &notFound), fmt.Sprintf("unexpected COSResourceNotFoundError: %v", err))
}
