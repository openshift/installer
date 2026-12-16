package powervs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/IBM/go-sdk-core/v5/core"
	"github.com/IBM/vpc-go-sdk/vpcv1"
	"github.com/stretchr/testify/assert"
)

// newTestVPCClient returns a Client whose VPC API talks to a fake server. The fake
// serves the region lookup (pointing the endpoint back at itself) plus whatever
// handlers the test registers.
func newTestVPCClient(t *testing.T, handlers func(baseURL string) map[string]http.HandlerFunc) *Client {
	t.Helper()

	mux := http.NewServeMux()
	var server *httptest.Server
	mux.HandleFunc("/v1/regions/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, err := fmt.Fprintf(w, `{"name":"us-south","endpoint":%q}`, server.URL)
		assert.NoError(t, err)
	})
	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	for path, h := range handlers(server.URL) {
		mux.HandleFunc(path, h)
	}

	vpcAPI, err := vpcv1.NewVpcV1(&vpcv1.VpcV1Options{
		URL:           server.URL + "/v1",
		Authenticator: &core.NoAuthAuthenticator{},
	})
	assert.NoError(t, err)
	return &Client{vpcAPI: vpcAPI}
}

func writeJSON(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_, err := w.Write([]byte(body))
	assert.NoError(t, err)
}

func TestListPublicGatewaysByVPC(t *testing.T) {
	c := newTestVPCClient(t, func(baseURL string) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{
			"/v1/public_gateways": func(w http.ResponseWriter, r *http.Request) {
				// Two pages: the second is requested with start=page2.
				if r.URL.Query().Get("start") == "page2" {
					writeJSON(t, w, `{"limit":2,"total_count":3,"public_gateways":[
					{"id":"pgw-3","name":"c","vpc":{"id":"vpc-a"},"zone":{"name":"us-south-3"}}]}`)
					return
				}
				writeJSON(t, w, fmt.Sprintf(`{"limit":2,"total_count":3,
				"next":{"href":"%s/v1/public_gateways?start=page2"},
				"public_gateways":[
					{"id":"pgw-1","name":"a","vpc":{"id":"vpc-a"},"zone":{"name":"us-south-1"}},
					{"id":"pgw-2","name":"b","vpc":{"id":"vpc-other"},"zone":{"name":"us-south-2"}}]}`, baseURL))
			},
		}
	})

	got, err := c.ListPublicGatewaysByVPC(context.Background(), "vpc-a", "us-south")
	assert.NoError(t, err)

	var ids []string
	for _, gw := range got {
		ids = append(ids, *gw.ID)
	}
	// Both pages are read, and the gateway of the other VPC is filtered out.
	assert.Equal(t, []string{"pgw-1", "pgw-3"}, ids)
}

func TestListPublicGatewaysByVPCError(t *testing.T) {
	c := newTestVPCClient(t, func(string) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{
			"/v1/public_gateways": func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
		}
	})

	_, err := c.ListPublicGatewaysByVPC(context.Background(), "vpc-a", "us-south")
	assert.Error(t, err)
}

func TestListVPCRoutingTables(t *testing.T) {
	c := newTestVPCClient(t, func(baseURL string) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{
			"/v1/vpcs/vpc-a/routing_tables": func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("start") == "page2" {
					writeJSON(t, w, `{"limit":1,"total_count":2,"routing_tables":[
					{"id":"rt-2","name":"two","route_transit_gateway_ingress":true}]}`)
					return
				}
				writeJSON(t, w, fmt.Sprintf(`{"limit":1,"total_count":2,
				"next":{"href":"%s/v1/vpcs/vpc-a/routing_tables?start=page2"},
				"routing_tables":[{"id":"rt-1","name":"one","route_transit_gateway_ingress":false}]}`, baseURL))
			},
		}
	})

	got, err := c.ListVPCRoutingTables(context.Background(), "vpc-a", "us-south")
	assert.NoError(t, err)

	if assert.Len(t, got, 2) {
		assert.Equal(t, "rt-1", *got[0].ID)
		assert.False(t, *got[0].RouteTransitGatewayIngress)
		assert.Equal(t, "rt-2", *got[1].ID)
		assert.True(t, *got[1].RouteTransitGatewayIngress)
	}
}

func TestSetVPCRoutingTableRouteNextHop(t *testing.T) {
	for _, tc := range []struct {
		name        string
		currentHop  string
		routeName   string
		secondPage  bool
		listErr     bool
		patchErr    bool
		wantChanged bool
		wantPatch   bool
		wantErr     bool
	}{
		{name: "next hop differs", currentHop: "10.0.64.4", routeName: "rt-default", wantChanged: true, wantPatch: true},
		{name: "next hop already correct", currentHop: "10.0.0.5", routeName: "rt-default"},
		{name: "route missing", currentHop: "10.0.0.5", routeName: "other", wantErr: true},
		{name: "route on second page", currentHop: "10.0.64.4", routeName: "rt-default", secondPage: true, wantChanged: true, wantPatch: true},
		{name: "route list error", currentHop: "10.0.64.4", routeName: "rt-default", listErr: true, wantErr: true},
		{name: "patch error", currentHop: "10.0.64.4", routeName: "rt-default", patchErr: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patched := false
			c := newTestVPCClient(t, func(baseURL string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/v1/vpcs/vpc-a/routing_tables/rt-1/routes": func(w http.ResponseWriter, r *http.Request) {
						if tc.listErr {
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
						if tc.secondPage {
							if r.URL.Query().Get("start") == "page2" {
								writeJSON(t, w, fmt.Sprintf(`{"limit":1,"total_count":2,"routes":[
								{"id":"route-1","name":"rt-default","action":"deliver","destination":"0.0.0.0/0","next_hop":{"address":%q}}]}`, tc.currentHop))
								return
							}
							writeJSON(t, w, fmt.Sprintf(`{"limit":1,"total_count":2,
							"next":{"href":"%s/v1/vpcs/vpc-a/routing_tables/rt-1/routes?start=page2"},
							"routes":[{"id":"route-0","name":"rt-other","action":"deliver","destination":"1.1.1.0/24","next_hop":{"address":"10.0.64.1"}}]}`, baseURL))
							return
						}
						writeJSON(t, w, fmt.Sprintf(`{"limit":50,"total_count":1,"routes":[
						{"id":"route-1","name":"rt-default","action":"deliver","destination":"0.0.0.0/0","next_hop":{"address":%q}}]}`, tc.currentHop))
					},
					"/v1/vpcs/vpc-a/routing_tables/rt-1/routes/route-1": func(w http.ResponseWriter, r *http.Request) {
						assert.Equal(t, http.MethodPatch, r.Method)
						if tc.patchErr {
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
						var body struct {
							NextHop struct {
								Address string `json:"address"`
							} `json:"next_hop"`
						}
						assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
						assert.Equal(t, "10.0.0.5", body.NextHop.Address)
						patched = true
						writeJSON(t, w, `{"id":"route-1","name":"rt-default"}`)
					},
				}
			})

			changed, err := c.SetVPCRoutingTableRouteNextHop(context.Background(), "vpc-a", "us-south", "rt-1", tc.routeName, "10.0.0.5")
			if tc.wantErr {
				assert.Error(t, err)
				assert.False(t, changed)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.wantChanged, changed)
			assert.Equal(t, tc.wantPatch, patched)
		})
	}
}

func TestEnsureVPCRoutingTableDelegateRoute(t *testing.T) {
	for _, tc := range []struct {
		name        string
		routes      string
		secondPage  bool
		listErr     bool
		createErr   bool
		wantCreated bool
		wantErr     bool
	}{
		{
			name:        "route missing",
			routes:      `{"id":"route-0","name":"rt-default","action":"deliver","destination":"0.0.0.0/0","zone":{"name":"us-south-1"}}`,
			wantCreated: true,
		},
		{
			name:   "route already exists",
			routes: `{"id":"route-0","name":"other-name","action":"delegate","destination":"10.0.0.0/24","zone":{"name":"us-south-1"}}`,
		},
		{
			name:        "same destination in another zone",
			routes:      `{"id":"route-0","name":"rt-other","action":"delegate","destination":"10.0.0.0/24","zone":{"name":"us-south-2"}}`,
			wantCreated: true,
		},
		{
			name:       "route on second page",
			routes:     `{"id":"route-0","name":"rt-delegate","action":"delegate","destination":"10.0.0.0/24","zone":{"name":"us-south-1"}}`,
			secondPage: true,
		},
		{name: "route list error", listErr: true, wantErr: true},
		{
			name:      "create error",
			routes:    `{"id":"route-0","name":"rt-default","action":"deliver","destination":"0.0.0.0/0","zone":{"name":"us-south-1"}}`,
			createErr: true,
			wantErr:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created := false
			c := newTestVPCClient(t, func(baseURL string) map[string]http.HandlerFunc {
				return map[string]http.HandlerFunc{
					"/v1/vpcs/vpc-a/routing_tables/rt-1/routes": func(w http.ResponseWriter, r *http.Request) {
						if tc.listErr {
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
						if r.Method == http.MethodPost {
							if tc.createErr {
								w.WriteHeader(http.StatusInternalServerError)
								return
							}
							var body struct {
								Action      string `json:"action"`
								Destination string `json:"destination"`
								Name        string `json:"name"`
								Zone        struct {
									Name string `json:"name"`
								} `json:"zone"`
							}
							assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
							assert.Equal(t, "delegate", body.Action)
							assert.Equal(t, "10.0.0.0/24", body.Destination)
							assert.Equal(t, "rt-delegate", body.Name)
							assert.Equal(t, "us-south-1", body.Zone.Name)
							created = true
							w.Header().Set("Content-Type", "application/json")
							w.WriteHeader(http.StatusCreated)
							_, err := w.Write([]byte(`{"id":"route-new","name":"rt-delegate"}`))
							assert.NoError(t, err)
							return
						}
						if tc.secondPage {
							if r.URL.Query().Get("start") == "page2" {
								writeJSON(t, w, fmt.Sprintf(`{"limit":1,"total_count":2,"routes":[%s]}`, tc.routes))
								return
							}
							writeJSON(t, w, fmt.Sprintf(`{"limit":1,"total_count":2,
							"next":{"href":"%s/v1/vpcs/vpc-a/routing_tables/rt-1/routes?start=page2"},
							"routes":[{"id":"route-x","name":"rt-x","action":"deliver","destination":"1.1.1.0/24","zone":{"name":"us-south-1"}}]}`, baseURL))
							return
						}
						writeJSON(t, w, fmt.Sprintf(`{"limit":50,"total_count":1,"routes":[%s]}`, tc.routes))
					},
				}
			})

			got, err := c.EnsureVPCRoutingTableDelegateRoute(context.Background(), "vpc-a", "us-south", "rt-1", "rt-delegate", "10.0.0.0/24", "us-south-1")
			if tc.wantErr {
				assert.Error(t, err)
				assert.False(t, got)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.wantCreated, got)
			assert.Equal(t, tc.wantCreated, created)
		})
	}
}

func TestRemoveIPFromLoadBalancerPools(t *testing.T) {
	const ip = "192.168.0.5"
	for _, tc := range []struct {
		name string
		// members maps a pool ID to the JSON members of that pool.
		members     map[string]string
		wantDeleted []string
		wantErr     bool
		poolsErr    bool
	}{
		{
			name: "removed from every pool that has it",
			members: map[string]string{
				"pool-1": `{"id":"m-1a","target":{"address":"192.168.0.5"}},{"id":"m-1b","target":{"address":"192.168.0.6"}}`,
				"pool-2": `{"id":"m-2a","target":{"address":"192.168.0.5"}}`,
				"pool-3": `{"id":"m-3a","target":{"address":"192.168.0.5"}}`,
			},
			wantDeleted: []string{"pool-1/members/m-1a", "pool-2/members/m-2a", "pool-3/members/m-3a"},
		},
		{
			name: "other members are kept",
			members: map[string]string{
				"pool-1": `{"id":"m-1b","target":{"address":"192.168.0.6"}}`,
				"pool-2": `{"id":"m-2b","target":{"address":"192.168.0.7"}}`,
				"pool-3": ``,
			},
		},
		{
			name: "removed only from the pool that has it",
			members: map[string]string{
				"pool-1": `{"id":"m-1b","target":{"address":"192.168.0.6"}}`,
				"pool-2": `{"id":"m-2a","target":{"address":"192.168.0.5"}}`,
				"pool-3": ``,
			},
			wantDeleted: []string{"pool-2/members/m-2a"},
		},
		{name: "pool list error", poolsErr: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleted []string
			handlers := map[string]http.HandlerFunc{
				"/v1/load_balancers/lb-1/pools": func(w http.ResponseWriter, _ *http.Request) {
					if tc.poolsErr {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					writeJSON(t, w, `{"pools":[{"id":"pool-1","name":"additional-pool-22"},{"id":"pool-2","name":"lb-pool-6443"},{"id":"pool-3","name":"additional-pool-22623"}]}`)
				},
			}
			for poolID, members := range tc.members {
				handlers[fmt.Sprintf("/v1/load_balancers/lb-1/pools/%s/members", poolID)] = func(w http.ResponseWriter, _ *http.Request) {
					writeJSON(t, w, fmt.Sprintf(`{"members":[%s]}`, members))
				}
				for _, memberID := range []string{"m-1a", "m-2a", "m-3a"} {
					handlers[fmt.Sprintf("/v1/load_balancers/lb-1/pools/%s/members/%s", poolID, memberID)] = func(w http.ResponseWriter, r *http.Request) {
						assert.Equal(t, http.MethodDelete, r.Method)
						deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/v1/load_balancers/lb-1/pools/"))
						w.WriteHeader(http.StatusNoContent)
					}
				}
			}
			c := newTestVPCClient(t, func(string) map[string]http.HandlerFunc { return handlers })

			err := c.RemoveIPFromLoadBalancerPools(context.Background(), "lb-1", ip)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.ElementsMatch(t, tc.wantDeleted, deleted)
		})
	}
}

func TestRemoveIPFromLoadBalancerPoolsPermanentError(t *testing.T) {
	calls := 0
	c := newTestVPCClient(t, func(string) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{
			"/v1/load_balancers/lb-1/pools": func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, `{"pools":[{"id":"pool-1","name":"lb-pool-6443"}]}`)
			},
			"/v1/load_balancers/lb-1/pools/pool-1/members": func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, `{"members":[{"id":"m-1","target":{"address":"192.168.0.5"}}]}`)
			},
			"/v1/load_balancers/lb-1/pools/pool-1/members/m-1": func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(http.StatusForbidden)
			},
		}
	})
	err := c.RemoveIPFromLoadBalancerPools(context.Background(), "lb-1", "192.168.0.5")
	assert.Error(t, err)
	assert.Equal(t, 1, calls, "a permanent error must not be retried")
}

func TestGetVPCSubnetsFollowsPages(t *testing.T) {
	c := newTestVPCClient(t, func(baseURL string) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{
			"/v1/subnets": func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("start") == "page2" {
					writeJSON(t, w, `{"limit":1,"total_count":2,"subnets":[{"id":"subnet-2","ipv4_cidr_block":"10.0.1.0/24"}]}`)
					return
				}
				writeJSON(t, w, fmt.Sprintf(`{"limit":1,"total_count":2,
				"next":{"href":"%s/v1/subnets?start=page2"},
				"subnets":[{"id":"subnet-1","ipv4_cidr_block":"10.0.0.0/24"}]}`, baseURL))
			},
		}
	})
	subnets, err := c.GetVPCSubnets(context.Background(), "vpc-a")
	assert.NoError(t, err)
	assert.Len(t, subnets, 2)
}
