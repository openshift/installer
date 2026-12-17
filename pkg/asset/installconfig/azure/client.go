package azure

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	azres "github.com/Azure/azure-sdk-for-go/profiles/2018-03-01/resources/mgmt/resources"
	azsubs "github.com/Azure/azure-sdk-for-go/profiles/2018-03-01/resources/mgmt/subscriptions"
	aznetwork "github.com/Azure/azure-sdk-for-go/profiles/2020-09-01/network/mgmt/network"
	azenc "github.com/Azure/azure-sdk-for-go/profiles/latest/compute/mgmt/compute"
	azmarketplace "github.com/Azure/azure-sdk-for-go/profiles/latest/marketplaceordering/mgmt/marketplaceordering"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	armcompute "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v4"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/msi/armmsi"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	azstorage "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/go-autorest/autorest/to"
	"k8s.io/apimachinery/pkg/util/sets"
)

//go:generate mockgen -source=./client.go -destination=mock/azureclient_generated.go -package=mock

// API represents the calls made to the API.
type API interface {
	GetVirtualNetwork(ctx context.Context, resourceGroupName, virtualNetwork string) (*aznetwork.VirtualNetwork, error)
	CheckIPAddressAvailability(ctx context.Context, resourceGroupName, virtualNetwork, ipAddr string) (*aznetwork.IPAddressAvailabilityResult, error)
	GetComputeSubnet(ctx context.Context, resourceGroupName, virtualNetwork, subnet string) (*aznetwork.Subnet, error)
	GetControlPlaneSubnet(ctx context.Context, resourceGroupName, virtualNetwork, subnet string) (*aznetwork.Subnet, error)
	ListLocations(ctx context.Context) (*[]azsubs.Location, error)
	GetResourcesProvider(ctx context.Context, resourceProviderNamespace string) (*azres.Provider, error)
	GetVirtualMachineSku(ctx context.Context, name, region string) (*azenc.ResourceSku, error)
	GetVirtualMachineFamily(ctx context.Context, name, region string) (string, error)
	GetDiskSkus(ctx context.Context, region string) ([]azenc.ResourceSku, error)
	GetGroup(ctx context.Context, groupName string) (*azres.Group, error)
	ListResourceIDsByGroup(ctx context.Context, groupName string) ([]string, error)
	GetStorageEndpointSuffix(ctx context.Context) (string, error)
	GetDiskEncryptionSet(ctx context.Context, subscriptionID, groupName string, diskEncryptionSetName string) (*azenc.DiskEncryptionSet, error)
	GetCapacityReservationGroup(ctx context.Context, subscriptionID, groupName, capacityReservationGroupName string) (*azenc.CapacityReservationGroup, error)
	GetMarketplaceImage(ctx context.Context, region, publisher, offer, sku, version string) (armcompute.VirtualMachineImage, error)
	AreMarketplaceImageTermsAccepted(ctx context.Context, publisher, offer, sku string) (bool, error)
	GetVMCapabilities(ctx context.Context, instanceType, region string) (map[string]string, error)
	GetAvailabilityZones(ctx context.Context, region string, instanceType string) ([]string, error)
	GetLocationInfo(ctx context.Context, region string, instanceType string) (*azenc.ResourceSkuLocationInfo, error)
	CheckIfExistsStorageAccount(ctx context.Context, resourceGroup, storageAccountName, region string) error
	GetRegionAvailabilityZones(ctx context.Context, region string) ([]string, error)
	GetComputeAvailabilityZones(ctx context.Context, region string) ([]string, error)
	CheckSubnetNatgateway(ctx context.Context, resourceGroup, virtualNetwork, subnet string) (bool, error)
	GetUserAssignedIdentity(ctx context.Context, subscriptionID, resourceGroup, name string) error
}

// APIVersion describes to the version to use for Azure API calls that support both azure and azurestack.
const APIVersion = "2019-11-01"

// Client makes calls to the Azure API.
type Client struct {
	ssn *Session
}

// NewClient initializes a client with a session.
func NewClient(ssn *Session) *Client {
	client := &Client{
		ssn: ssn,
	}
	return client
}

// GetVirtualNetwork gets an Azure virtual network by name
func (c *Client) GetVirtualNetwork(ctx context.Context, resourceGroupName, virtualNetwork string) (*aznetwork.VirtualNetwork, error) {
	ctx, cancel := context.WithTimeout(ctx, 1*time.Minute)
	defer cancel()

	vnetClient, err := c.getVirtualNetworksClient(ctx)
	if err != nil {
		return nil, err
	}

	vnet, err := vnetClient.Get(ctx, resourceGroupName, virtualNetwork, "")
	if err != nil {
		return nil, fmt.Errorf("failed to get virtual network %s: %w", virtualNetwork, err)
	}

	return &vnet, nil
}

// CheckIPAddressAvailability checks availability of an IP address in an Azure virtual network.
func (c *Client) CheckIPAddressAvailability(ctx context.Context, resourceGroupName, virtualNetwork, ipAddr string) (*aznetwork.IPAddressAvailabilityResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 1*time.Minute)
	defer cancel()

	vnetClient, err := c.getVirtualNetworksClient(ctx)
	if err != nil {
		return nil, err
	}

	availability, err := vnetClient.CheckIPAddressAvailability(ctx, resourceGroupName, virtualNetwork, ipAddr)
	if err != nil {
		return nil, fmt.Errorf("failed to get azure ip availability: %w", err)
	}

	return &availability, nil
}

// getSubnet gets an Azure subnet by name
func (c *Client) getSubnet(ctx context.Context, resourceGroupName, virtualNetwork, subNetwork string) (*aznetwork.Subnet, error) {
	ctx, cancel := context.WithTimeout(ctx, 1*time.Minute)
	defer cancel()

	subnetsClient, err := c.getSubnetsClient(ctx)
	if err != nil {
		return nil, err
	}

	subnet, err := subnetsClient.Get(ctx, resourceGroupName, virtualNetwork, subNetwork, "")
	if err != nil {
		return nil, fmt.Errorf("failed to get subnet %s: %w", subNetwork, err)
	}

	return &subnet, nil
}

// GetComputeSubnet gets the Azure compute subnet
func (c *Client) GetComputeSubnet(ctx context.Context, resourceGroupName, virtualNetwork, subNetwork string) (*aznetwork.Subnet, error) {
	return c.getSubnet(ctx, resourceGroupName, virtualNetwork, subNetwork)
}

// GetControlPlaneSubnet gets the Azure control plane subnet
func (c *Client) GetControlPlaneSubnet(ctx context.Context, resourceGroupName, virtualNetwork, subNetwork string) (*aznetwork.Subnet, error) {
	return c.getSubnet(ctx, resourceGroupName, virtualNetwork, subNetwork)
}

// getVnetsClient sets up a new client to retrieve vnets
func (c *Client) getVirtualNetworksClient(ctx context.Context) (*aznetwork.VirtualNetworksClient, error) {
	vnetsClient := aznetwork.NewVirtualNetworksClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	vnetsClient.Authorizer = c.ssn.Authorizer
	return &vnetsClient, nil
}

// GetStorageEndpointSuffix retrieves the StorageEndpointSuffix from the
// session environment
func (c *Client) GetStorageEndpointSuffix(ctx context.Context) (string, error) {
	return c.ssn.Environment.StorageEndpointSuffix, nil
}

// getSubnetsClient sets up a new client to retrieve a subnet
func (c *Client) getSubnetsClient(ctx context.Context) (*aznetwork.SubnetsClient, error) {
	subnetClient := aznetwork.NewSubnetsClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	subnetClient.Authorizer = c.ssn.Authorizer
	return &subnetClient, nil
}

// ListLocations lists the Azure regions dir the given subscription
func (c *Client) ListLocations(ctx context.Context) (*[]azsubs.Location, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	subsClient, err := c.getSubscriptionsClient(ctx)
	if err != nil {
		return nil, err
	}

	locations, err := subsClient.ListLocations(ctx, c.ssn.Credentials.SubscriptionID)
	if err != nil {
		return nil, fmt.Errorf("failed to list locations: %w", err)
	}

	return locations.Value, nil
}

// getSubscriptionsClient sets up a new client to retrieve subscription data
func (c *Client) getSubscriptionsClient(ctx context.Context) (azsubs.Client, error) {
	client := azsubs.NewClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint)
	client.Authorizer = c.ssn.Authorizer
	return client, nil
}

// GetResourcesProvider gets the Azure resource provider
func (c *Client) GetResourcesProvider(ctx context.Context, resourceProviderNamespace string) (*azres.Provider, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	providersClient, err := c.getProvidersClient(ctx)
	if err != nil {
		return nil, err
	}

	provider, err := providersClient.Get(ctx, resourceProviderNamespace, "")
	if err != nil {
		return nil, fmt.Errorf("failed to get resource provider %s: %w", resourceProviderNamespace, err)
	}

	return &provider, nil
}

// getProvidersClient sets up a new client to retrieve providers data
func (c *Client) getProvidersClient(ctx context.Context) (azres.ProvidersClient, error) {
	client := azres.NewProvidersClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	client.Authorizer = c.ssn.Authorizer
	return client, nil
}

// GetDiskSkus returns all the disk SKU pages for a given region.
func (c *Client) GetDiskSkus(ctx context.Context, region string) ([]azenc.ResourceSku, error) {
	client := azenc.NewResourceSkusClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	client.Authorizer = c.ssn.Authorizer
	// See https://issues.redhat.com/browse/OCPBUGS-29469 before changing this timeout
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	var sku []azenc.ResourceSku
	filter := fmt.Sprintf("location eq '%s'", region)
	// This has to be initialized outside the `for` because we need access to
	// `err`. If initialized in the loop and the API call fails right away,
	// `page.NotDone()` will return `false` and we'll never check for the error
	skuPage, err := client.List(ctx, filter, "false")
	if err != nil {
		return nil, fmt.Errorf("failed to list SKUs: %w", err)
	}
	for ; skuPage.NotDone(); err = skuPage.NextWithContext(ctx) {
		if err != nil {
			return nil, fmt.Errorf("error fetching SKU pages: %w", err)
		}
		for _, page := range skuPage.Values() {
			for _, diskRegion := range to.StringSlice(page.Locations) {
				if strings.EqualFold(diskRegion, region) {
					sku = append(sku, page)
				}
			}
		}
	}

	if len(sku) != 0 {
		return sku, nil
	}

	return nil, fmt.Errorf("no disks for specified subscription in region %s", region)
}

// GetGroup returns resource group for the groupName.
func (c *Client) GetGroup(ctx context.Context, groupName string) (*azres.Group, error) {
	client := azres.NewGroupsClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	client.Authorizer = c.ssn.Authorizer
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	res, err := client.Get(ctx, groupName)
	if err != nil {
		return nil, fmt.Errorf("failed to get resource group: %w", err)
	}
	return &res, nil
}

// ListResourceIDsByGroup returns a list of resource IDs for resource group groupName.
func (c *Client) ListResourceIDsByGroup(ctx context.Context, groupName string) ([]string, error) {
	client := azres.NewClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	client.Authorizer = c.ssn.Authorizer
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var res []string
	resPage, err := client.ListByResourceGroup(ctx, groupName, "", "", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list resources: %w", err)
	}
	for ; resPage.NotDone(); err = resPage.NextWithContext(ctx) {
		if err != nil {
			return nil, fmt.Errorf("error fetching resource pages: %w", err)
		}
		for _, page := range resPage.Values() {
			res = append(res, to.String(page.ID))
		}
	}
	return res, nil
}

// GetVirtualMachineSku retrieves the resource SKU of a specified virtual machine SKU in the specified region.
func (c *Client) GetVirtualMachineSku(ctx context.Context, name, region string) (*azenc.ResourceSku, error) {
	client := azenc.NewResourceSkusClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	client.Authorizer = c.ssn.Authorizer

	// See https://issues.redhat.com/browse/OCPBUGS-29469 before chaging this timeout
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	filter := fmt.Sprintf("location eq '%s'", region)
	// This has to be initialized outside the `for` because we need access to
	// `err`. If initialized in the loop and the API call fails right away,
	// `page.NotDone()` will return `false` and we'll never check for the error
	page, err := client.List(ctx, filter, "false")
	if err != nil {
		return nil, fmt.Errorf("failed to list SKUs: %w", err)
	}
	for ; page.NotDone(); err = page.NextWithContext(ctx) {
		if err != nil {
			return nil, fmt.Errorf("error fetching SKU pages: %w", err)
		}
		for _, sku := range page.Values() {
			// Filter out resources that are not virtualMachines
			if !strings.EqualFold("virtualMachines", *sku.ResourceType) {
				continue
			}
			// Filter out resources that do not match the provided name
			if !strings.EqualFold(name, *sku.Name) {
				continue
			}
			// Return the resource from the provided region
			for _, location := range to.StringSlice(sku.Locations) {
				if strings.EqualFold(location, region) {
					return &sku, nil
				}
			}
		}
	}

	return nil, nil
}

// GetDiskEncryptionSet retrieves the specified disk encryption set.
func (c *Client) GetDiskEncryptionSet(ctx context.Context, subscriptionID, groupName, diskEncryptionSetName string) (*azenc.DiskEncryptionSet, error) {
	if !strings.EqualFold(c.ssn.Credentials.SubscriptionID, subscriptionID) {
		return nil, fmt.Errorf("different subscription from resource group subscription. Azure does not support cross subscription encryption sets")
	}
	client := azenc.NewDiskEncryptionSetsClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, subscriptionID)
	client.Authorizer = c.ssn.Authorizer
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	diskEncryptionSet, err := client.Get(ctx, groupName, diskEncryptionSetName)
	if err != nil {
		return nil, fmt.Errorf("failed to get disk encryption set: %w", err)
	}
	return &diskEncryptionSet, nil
}

// GetCapacityReservationGroup retrieves the specified capacity reservation group.
func (c *Client) GetCapacityReservationGroup(ctx context.Context, subscriptionID, groupName, capacityReservationGroupName string) (*azenc.CapacityReservationGroup, error) {
	client := azenc.NewCapacityReservationGroupsClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, subscriptionID)
	client.Authorizer = c.ssn.Authorizer
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	group, err := client.Get(ctx, groupName, capacityReservationGroupName, "")
	if err != nil {
		return nil, fmt.Errorf("failed to get capacity reservation group: %w", err)
	}
	return &group, nil
}

// GetVirtualMachineFamily retrieves the VM family of an instance type.
func (c *Client) GetVirtualMachineFamily(ctx context.Context, name, region string) (string, error) {
	typeMeta, err := c.GetVirtualMachineSku(ctx, name, region)
	if err != nil {
		return "", fmt.Errorf("error connecting to Azure client: %w", err)
	}
	if typeMeta == nil {
		return "", fmt.Errorf("not found in region %s", region)
	}
	if typeMeta.Family == nil {
		return "", fmt.Errorf("error getting resource family")
	}

	return to.String(typeMeta.Family), nil
}

// GetVMCapabilities retrieves the capabilities of an instant type in a specific region. Returns these values
// in a map with the capability name as the key and the corresponding value.
func (c *Client) GetVMCapabilities(ctx context.Context, instanceType, region string) (map[string]string, error) {
	typeMeta, err := c.GetVirtualMachineSku(ctx, instanceType, region)
	if err != nil {
		return nil, fmt.Errorf("error connecting to Azure client: %w", err)
	}
	if typeMeta == nil {
		return nil, fmt.Errorf("not found in region %s", region)
	}
	capabilities := make(map[string]string)
	for _, capability := range *typeMeta.Capabilities {
		capabilities[to.String(capability.Name)] = to.String(capability.Value)
	}

	return capabilities, nil
}

// GetMarketplaceImage get the specified marketplace VM image.
func (c *Client) GetMarketplaceImage(ctx context.Context, region, publisher, offer, sku, version string) (armcompute.VirtualMachineImage, error) {
	clientOptions := arm.ClientOptions{
		ClientOptions: policy.ClientOptions{
			Retry: policy.RetryOptions{
				MaxRetries: 5,
				TryTimeout: 1 * time.Minute,
			},
			Cloud: c.ssn.CloudConfig,
		},
	}
	client, err := armcompute.NewVirtualMachineImagesClient(c.ssn.Credentials.SubscriptionID, c.ssn.TokenCreds, &clientOptions)
	if err != nil {
		return armcompute.VirtualMachineImage{}, fmt.Errorf("error creating virtual machine images client: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	resp, err := client.Get(ctx, region, publisher, offer, sku, version, nil)
	if err != nil {
		return armcompute.VirtualMachineImage{}, fmt.Errorf("could not get marketplace image: %w", err)
	}
	return resp.VirtualMachineImage, nil
}

// AreMarketplaceImageTermsAccepted tests whether the terms have been accepted for the specified marketplace VM image.
func (c *Client) AreMarketplaceImageTermsAccepted(ctx context.Context, publisher, offer, sku string) (bool, error) {
	client := azmarketplace.NewMarketplaceAgreementsClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	client.Authorizer = c.ssn.Authorizer
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	terms, err := client.Get(ctx, publisher, offer, sku)
	if err != nil {
		return false, err
	}

	if terms.AgreementProperties == nil {
		return false, errors.New("no agreement properties for image")
	}

	return terms.AgreementProperties.Accepted != nil && *terms.AgreementProperties.Accepted, nil
}

// GetAvailabilityZones retrieves a list of availability zones for the given region, and instance type.
func (c *Client) GetAvailabilityZones(ctx context.Context, region string, instanceType string) ([]string, error) {
	locationInfo, err := c.GetLocationInfo(ctx, region, instanceType)
	if err != nil {
		return nil, err
	}
	if locationInfo != nil {
		return to.StringSlice(locationInfo.Zones), nil
	}

	return nil, fmt.Errorf("error retrieving availability zones for %s in %s", instanceType, region)
}

// GetLocationInfo retrieves the location info associated with the instance type in region
func (c *Client) GetLocationInfo(ctx context.Context, region string, instanceType string) (*azenc.ResourceSkuLocationInfo, error) {
	client := azenc.NewResourceSkusClientWithBaseURI(c.ssn.Environment.ResourceManagerEndpoint, c.ssn.Credentials.SubscriptionID)
	client.Authorizer = c.ssn.Authorizer

	// Only supported filter atm is `location`
	filter := fmt.Sprintf("location eq '%s'", region)
	res, err := client.List(ctx, filter, "false")
	if err != nil {
		return nil, fmt.Errorf("failed to list SKUs: %w", err)
	}
	for ; res.NotDone(); err = res.NextWithContext(ctx) {
		if err != nil {
			return nil, err
		}

		for _, resSku := range res.Values() {
			if !strings.EqualFold(to.String(resSku.ResourceType), "virtualMachines") {
				continue
			}
			if strings.EqualFold(to.String(resSku.Name), instanceType) {
				for _, locationInfo := range *resSku.LocationInfo {
					return &locationInfo, nil
				}
			}
		}
	}

	return nil, fmt.Errorf("location information not found for %s in %s", instanceType, region)
}

// CheckIfExistsStorageAccount checks if the storage account provided already exists for diagnostics
// purposes.
func (c *Client) CheckIfExistsStorageAccount(ctx context.Context, resourceGroup, storageAccountName, region string) error {
	accountClientOptions := arm.ClientOptions{
		ClientOptions: policy.ClientOptions{
			// NOTE: the api version must support AzureStack
			APIVersion: "2019-04-01",
			Cloud:      c.ssn.CloudConfig,
		},
	}
	storageClient, err := azstorage.NewAccountsClient(c.ssn.Credentials.SubscriptionID, c.ssn.TokenCreds, &accountClientOptions)
	if err != nil {
		return err
	}
	resp, err := storageClient.GetProperties(ctx, resourceGroup, storageAccountName, nil)
	if err != nil {
		return err
	}
	if resp.Account.Name != nil && region != *resp.Account.Location {
		return fmt.Errorf("%s is an invalid location for storage account. must be in the same region as the cluster", *resp.Account.Location)
	}
	validSKUs := sets.NewString(string(azstorage.SKUNameStandardGRS), string(azstorage.SKUNameStandardRAGRS), string(azstorage.SKUNameStandardLRS))
	if resp.Account.SKU != nil && resp.Account.SKU.Name != nil && !validSKUs.Has(string(*resp.Account.SKU.Name)) {
		stringSKUs := validSKUs.List()
		return fmt.Errorf("%s is not supported, supported values are %s,%s,%s", string(*resp.Account.SKU.Name), stringSKUs[0], stringSKUs[1], stringSKUs[2])
	}
	return err
}

// GetRegionAvailabilityZones checks if a given region has availabililty zones for the nat gateways to use.
func (c *Client) GetRegionAvailabilityZones(ctx context.Context, region string) ([]string, error) {
	clientOptions := arm.ClientOptions{
		ClientOptions: policy.ClientOptions{
			// NOTE: the api version must support AzureStack
			APIVersion: APIVersion,
			Cloud:      c.ssn.CloudConfig,
		},
	}
	providersClient, err := armresources.NewProvidersClient(c.ssn.Credentials.SubscriptionID, c.ssn.TokenCreds, &clientOptions)
	if err != nil {
		return nil, fmt.Errorf("failed to create providers client: %w", err)
	}

	provider, err := providersClient.Get(ctx, "Microsoft.Network", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get Microsoft.Network provider: %w", err)
	}

	if provider.ResourceTypes == nil {
		return nil, fmt.Errorf("no resource types found in Microsoft.Network provider")
	}

	// Find natGateways resource type
	for _, rt := range provider.ResourceTypes {
		if rt.ResourceType == nil || *rt.ResourceType != "natGateways" {
			continue
		}
		if rt.ZoneMappings != nil {
			for _, zm := range rt.ZoneMappings {
				if zones := getZoneMappings(zm, region); zones != nil {
					return zones, nil
				}
			}
		}
		if rt.Locations != nil {
			for _, loc := range rt.Locations {
				if loc != nil && strings.EqualFold(*loc, region) {
					return nil, nil // NAT gateway available but no zones
				}
			}
		}
		return nil, fmt.Errorf("NAT gateway not available in region %s", region)
	}

	return nil, fmt.Errorf("natGateways resource type not found in Microsoft.Network provider")
}

// GetComputeAvailabilityZones checks if a given region has availability zones
// by querying Microsoft.Compute virtualMachines zone mappings.
func (c *Client) GetComputeAvailabilityZones(ctx context.Context, region string) ([]string, error) {
	clientOptions := arm.ClientOptions{
		ClientOptions: policy.ClientOptions{
			APIVersion: APIVersion,
			Cloud:      c.ssn.CloudConfig,
		},
	}
	providersClient, err := armresources.NewProvidersClient(c.ssn.Credentials.SubscriptionID, c.ssn.TokenCreds, &clientOptions)
	if err != nil {
		return nil, fmt.Errorf("failed to create providers client: %w", err)
	}

	provider, err := providersClient.Get(ctx, "Microsoft.Compute", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get Microsoft.Compute provider: %w", err)
	}

	if provider.ResourceTypes == nil {
		return nil, fmt.Errorf("no resource types found in Microsoft.Compute provider")
	}

	for _, rt := range provider.ResourceTypes {
		if rt.ResourceType == nil || *rt.ResourceType != "virtualMachines" {
			continue
		}
		if rt.ZoneMappings != nil {
			for _, zm := range rt.ZoneMappings {
				if zones := getZoneMappings(zm, region); zones != nil {
					return zones, nil
				}
			}
		}
		if rt.Locations != nil {
			for _, loc := range rt.Locations {
				if loc != nil && strings.EqualFold(*loc, region) {
					return nil, nil
				}
			}
		}
		return nil, fmt.Errorf("compute not available in region %s", region)
	}

	return nil, fmt.Errorf("virtualMachines resource type not found in Microsoft.Compute provider")
}

func getZoneMappings(zm *armresources.ZoneMapping, region string) []string {
	if zm.Location == nil || len(zm.Zones) == 0 {
		return nil
	}
	if !strings.EqualFold(strings.ReplaceAll(strings.ToLower(*zm.Location), " ", ""), region) {
		return nil
	}
	zones := []string{}
	for _, zone := range zm.Zones {
		if zone != nil {
			zones = append(zones, *zone)
		}
	}
	if len(zones) == 0 {
		return nil
	}
	return zones
}

// CheckSubnetNatgateway checks if there is an existing NAT gateway in a subnet.
func (c *Client) CheckSubnetNatgateway(ctx context.Context, resourceGroup, virtualNetwork, subnet string) (bool, error) {
	clientOptions := arm.ClientOptions{
		ClientOptions: policy.ClientOptions{
			// NOTE: the api version must support AzureStack
			APIVersion: APIVersion,
			Cloud:      c.ssn.CloudConfig,
		},
	}
	clientFactory, err := armnetwork.NewClientFactory(c.ssn.Credentials.SubscriptionID, c.ssn.TokenCreds, &clientOptions)
	if err != nil {
		return false, fmt.Errorf("failed to create client factory: %w", err)
	}

	res, err := clientFactory.NewSubnetsClient().Get(
		ctx,
		resourceGroup,
		virtualNetwork,
		subnet,
		&armnetwork.SubnetsClientGetOptions{Expand: nil},
	)
	if err != nil {
		return false, fmt.Errorf("failed to get subnet %s: %w", subnet, err)
	}

	if res.Subnet.Properties != nil {
		return res.Subnet.Properties.NatGateway != nil, nil
	}
	return false, fmt.Errorf("unable to get subnet nat gateway")
}

// GetUserAssignedIdentity checks if a user-assigned identity exists in the specified resource group.
func (c *Client) GetUserAssignedIdentity(ctx context.Context, subscriptionID, resourceGroup, name string) error {
	// Use the subscription ID from the function parameter if provided, otherwise use session default
	subID := subscriptionID
	if subID == "" {
		subID = c.ssn.Credentials.SubscriptionID
	}

	clientOptions := arm.ClientOptions{
		ClientOptions: policy.ClientOptions{
			// Don't override APIVersion for managed identities - let SDK use the default
			// API version which supports user-assigned identities. The generic APIVersion
			// constant (2019-11-01) doesn't support the managed identity API.
			Cloud: c.ssn.CloudConfig,
		},
	}
	client, err := armmsi.NewUserAssignedIdentitiesClient(subID, c.ssn.TokenCreds, &clientOptions)
	if err != nil {
		return fmt.Errorf("failed to create user-assigned identities client: %w", err)
	}

	_, err = client.Get(ctx, resourceGroup, name, nil)
	return err
}
