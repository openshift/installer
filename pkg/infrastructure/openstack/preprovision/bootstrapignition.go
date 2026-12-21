package preprovision

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"os"
	"strings"

	igntypes "github.com/coreos/ignition/v2/config/v3_2/types"
	"github.com/gophercloud/gophercloud/v2"
	gophercloud_openstack "github.com/gophercloud/gophercloud/v2/openstack"
	"github.com/gophercloud/gophercloud/v2/openstack/identity/v3/tokens"
	"github.com/gophercloud/gophercloud/v2/openstack/image/v2/imagedata"
	"github.com/gophercloud/gophercloud/v2/openstack/image/v2/images"
	"github.com/gophercloud/gophercloud/v2/openstack/objectstorage/v1/containers"
	"github.com/gophercloud/gophercloud/v2/openstack/objectstorage/v1/objects"
	"github.com/gophercloud/utils/v2/openstack/clientconfig"
	"github.com/sirupsen/logrus"
	"github.com/vincent-petithory/dataurl"
	"k8s.io/utils/ptr"

	"github.com/openshift/installer/pkg/asset/ignition"
	"github.com/openshift/installer/pkg/types"
	openstackdefaults "github.com/openshift/installer/pkg/types/openstack/defaults"
)

// UploadIgnitionAndBuildShim uploads the bootstrap Ignition config to Glance or
// Swift and builds an authenticated Ignition shim that fits in Nova user data.
func UploadIgnitionAndBuildShim(ctx context.Context, cloud string, infraID string, proxy *types.Proxy, bootstrapIgn []byte, useGlance bool) ([]byte, error) {
	var (
		opts *clientconfig.ClientOpts
		conn *gophercloud.ServiceClient
		err  error
	)

	if useGlance {
		logrus.Debugf("Uploading Ignition to Glance")

		opts = openstackdefaults.DefaultClientOpts(cloud)
		conn, err = openstackdefaults.NewServiceClient(ctx, "image", opts)
		if err != nil {
			return nil, err
		}
	} else {
		logrus.Debugf("Uploading Ignition to Swift")

		opts = openstackdefaults.DefaultClientOpts(cloud)
		conn, err = openstackdefaults.NewServiceClient(ctx, "object-store", opts)
		if err != nil {
			return nil, err
		}
	}

	var userCA []byte
	{
		cloudConfig, err := clientconfig.GetCloudFromYAML(opts)
		if err != nil {
			return nil, err
		}
		// Get the ca-cert-bundle key if there is a value for cacert in clouds.yaml
		if caPath := cloudConfig.CACertFile; caPath != "" {
			userCA, err = os.ReadFile(caPath)
			if err != nil {
				return nil, fmt.Errorf("failed to read clouds.yaml ca-cert from disk: %w", err)
			}
		}
	}

	// Ignition needs the public Glance or Swift endpoint to download the bootstrap
	// config. Extract it from the authentication token's service catalog rather
	// than listing Keystone endpoints, which default policies forbid for regular
	// users.
	var glancePublicURL string
	var swiftPublicURL string
	{
		// Authenticate in OpenStack, get the token and extract the service catalog
		var serviceCatalog *tokens.ServiceCatalog
		{
			authResult := conn.GetAuthResult()
			auth, ok := authResult.(tokens.CreateResult)
			if !ok {
				return nil, fmt.Errorf("unable to extract service catalog")
			}

			var err error
			serviceCatalog, err = auth.ExtractServiceCatalog()
			if err != nil {
				return nil, err
			}
		}
		clientConfigCloud, err := clientconfig.GetCloudFromYAML(openstackdefaults.DefaultClientOpts(cloud))
		if err != nil {
			return nil, err
		}
		if useGlance {
			glancePublicURL, err = gophercloud_openstack.V3EndpointURL(serviceCatalog, gophercloud.EndpointOpts{
				Type:         "image",
				Availability: gophercloud.AvailabilityPublic,
				Region:       clientConfigCloud.RegionName,
			})
			if err != nil {
				return nil, fmt.Errorf("cannot retrieve Glance URL from the service catalog: %w", err)
			}
		} else {
			swiftPublicURL, err = gophercloud_openstack.V3EndpointURL(serviceCatalog, gophercloud.EndpointOpts{
				Type:         "object-store",
				Availability: gophercloud.AvailabilityPublic,
				Region:       clientConfigCloud.RegionName,
			})
			if err != nil {
				return nil, fmt.Errorf("cannot retrieve Swift URL from the service catalog: %w", err)
			}
		}
	}

	// Upload the bootstrap Ignition config to Glance or Swift and save its location.
	var bootstrapConfigURL string
	{
		if useGlance {
			img, err := images.Create(ctx, conn, images.CreateOpts{
				Name:            infraID + "-ignition",
				ContainerFormat: "bare",
				DiskFormat:      "raw",
				Tags:            []string{"openshiftClusterID=" + infraID},
			}).Extract()
			if err != nil {
				return nil, fmt.Errorf("unable to create a Glance image for the bootstrap server's Ignition file: %w", err)
			}

			if res := imagedata.Upload(ctx, conn, img.ID, bytes.NewReader(bootstrapIgn)); res.Err != nil {
				return nil, fmt.Errorf("unable to upload a Glance image for the bootstrap server's Ignition file: %w", res.Err)
			}

			bootstrapConfigURL = glancePublicURL + img.File
		} else {
			name := infraID + "-ignition"

			_, err = containers.Create(ctx,
				conn,
				name, // container name
				containers.CreateOpts{
					ContentType: "text/plain",
				}).Extract()
			if err != nil {
				return nil, fmt.Errorf("unable to create a Swift container for the bootstrap server's Ignition file: %w", err)
			}

			_, err = objects.Create(ctx,
				conn,
				name, // container name
				name, // object name
				objects.CreateOpts{
					ContentType: "text/plain",
					Content:     strings.NewReader(string(bootstrapIgn)),
				}).Extract()
			if err != nil {
				return nil, fmt.Errorf("unable to create a Swift image for the bootstrap server's Ignition file: %w", err)
			}

			bootstrapConfigURL = fmt.Sprintf("%s%s/%s", swiftPublicURL, name, name)
		}
	}

	// To allow Ignition to download its config on the bootstrap machine from a location secured by a
	// self-signed certificate, we have to provide it a valid custom ca bundle.
	// To do so we generate a small ignition config that contains just Security section with the bundle
	// and later append it to the main ignition config.
	tokenID, err := conn.GetAuthResult().ExtractTokenID()
	if err != nil {
		return nil, fmt.Errorf("unable to extract an OpenStack token: %w", err)
	}

	caRefs, err := parseCertificateBundle(userCA)
	if err != nil {
		return nil, err
	}

	var ignProxy igntypes.Proxy
	if proxy != nil {
		if proxy.HTTPProxy != "" {
			ignProxy.HTTPProxy = &proxy.HTTPProxy
		}
		if proxy.HTTPSProxy != "" {
			ignProxy.HTTPSProxy = &proxy.HTTPSProxy
		}
		if proxy.NoProxy != "" {
			noProxy := strings.Split(proxy.NoProxy, ",")
			ignProxy.NoProxy = make([]igntypes.NoProxyItem, len(noProxy))
			for i := range noProxy {
				ignProxy.NoProxy[i] = igntypes.NoProxyItem(noProxy[i])
			}
		}
	}

	data, err := ignition.Marshal(igntypes.Config{
		Ignition: igntypes.Ignition{
			Version: igntypes.MaxVersion.String(),
			Timeouts: igntypes.Timeouts{
				HTTPResponseHeaders: ptr.To(120),
			},
			Security: igntypes.Security{
				TLS: igntypes.TLS{
					CertificateAuthorities: caRefs,
				},
			},
			Config: igntypes.IgnitionConfig{
				Merge: []igntypes.Resource{
					{
						Source: &bootstrapConfigURL,
						HTTPHeaders: []igntypes.HTTPHeader{
							{
								Name:  "X-Auth-Token",
								Value: &tokenID,
							},
						},
					},
				},
			},
			Proxy: ignProxy,
		},
		Storage: igntypes.Storage{
			Files: []igntypes.File{
				{
					Node: igntypes.Node{
						Path:      "/etc/hostname",
						Overwrite: ptr.To(true),
					},
					FileEmbedded1: igntypes.FileEmbedded1{
						Mode: ptr.To(420),
						Contents: igntypes.Resource{
							Source: ptr.To(dataurl.EncodeBytes([]byte(infraID + "bootstrap"))),
						},
					},
				},
				{
					Node: igntypes.Node{
						Path:      "/opt/openshift/tls/cloud-ca-cert.pem",
						Overwrite: ptr.To(true),
					},
					FileEmbedded1: igntypes.FileEmbedded1{
						Mode: ptr.To(420),
						Contents: igntypes.Resource{
							Source: ptr.To(dataurl.EncodeBytes(userCA)),
						},
					},
				},
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("unable to encode the Ignition shim: %w", err)
	}

	// Check that the base64-encoded Ignition shim fits in Nova user data.
	// https://docs.openstack.org/nova/latest/user/metadata.html#user-data
	if len(base64.StdEncoding.EncodeToString(data)) > 65535 {
		return nil, fmt.Errorf("rendered bootstrap ignition shim exceeds the 64KB limit for nova user data -- try reducing the size of your CA cert bundle")
	}
	return data, nil
}

// ParseCertificateBundle loads each certificate in the bundle to the Ignition
// carrier type, ignoring any invisible character before, after and in between
// certificates.
func parseCertificateBundle(userCA []byte) ([]igntypes.Resource, error) {
	var caRefs []igntypes.Resource
	userCA = bytes.TrimSpace(userCA)
	for len(userCA) > 0 {
		var block *pem.Block
		block, userCA = pem.Decode(userCA)
		if block == nil {
			return nil, fmt.Errorf("unable to parse certificate, please check the cacert section of clouds.yaml")
		}
		caRefs = append(caRefs, igntypes.Resource{Source: ptr.To(dataurl.EncodeBytes(pem.EncodeToMemory(block)))})
		userCA = bytes.TrimSpace(userCA)
	}
	return caRefs, nil
}
