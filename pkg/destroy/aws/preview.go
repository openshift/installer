package aws

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws/arn"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi"
	"k8s.io/apimachinery/pkg/util/sets"

	awssession "github.com/openshift/installer/pkg/asset/installconfig/aws"
	awstypes "github.com/openshift/installer/pkg/types/aws"
	"github.com/openshift/installer/pkg/version"
)

// previewTagClientFn builds the tagging clients used by preview.
// Tests replace it so discovery does not open a live AWS session.
var previewTagClientFn = buildPreviewTagClients

const previewTypeWidth = 30

// PreviewResources runs read-only discovery and returns deletion candidates.
// Tag clients are built here, duplicated from the destroy path, so preview
// does not change ClusterUninstaller.RunWithContext.
// The returned set contains resource ARNs. A non-nil error means one or more
// lookups failed; candidates found before that failure are still returned.
func (o *ClusterUninstaller) PreviewResources(ctx context.Context) (sets.Set[string], error) {
	if len(o.Filters) == 0 {
		return nil, fmt.Errorf("you must specify at least one tag filter")
	}

	tagClients, err := previewTagClientFn(ctx, o)
	if err != nil {
		return nil, err
	}

	iamRoleSearch := &IamRoleSearch{
		Client:  o.IAMClient,
		Filters: o.Filters,
		Logger:  o.Logger,
	}
	iamUserSearch := &IamUserSearch{
		client:  o.IAMClient,
		filters: o.Filters,
		logger:  o.Logger,
	}

	resources, _, findErr := o.findResourcesToDelete(ctx, tagClients, iamRoleSearch, iamUserSearch, sets.New[string]())
	return resources, findErr
}

// buildPreviewTagClients creates the same Resource Groups Tagging API clients
// as destroy. The setup is copied so the existing destroy path stays unchanged.
func buildPreviewTagClients(ctx context.Context, o *ClusterUninstaller) ([]*resourcegroupstaggingapi.Client, error) {
	baseTaggingClient, err := awssession.NewResourceGroupsTaggingAPIClient(ctx, awssession.EndpointOptions{
		Region:    o.Region,
		Endpoints: o.endpoints,
	}, "", resourcegroupstaggingapi.WithAPIOptions(awsmiddleware.AddUserAgentKeyValue(awssession.OpenShiftInstallerDestroyerUserAgent, version.Raw)))
	if err != nil {
		return nil, fmt.Errorf("failed to create resource tagging client: %w", err)
	}
	tagClients := []*resourcegroupstaggingapi.Client{baseTaggingClient}

	if o.HostedZoneRole != "" {
		partitionID, err := o.GetPartitionID(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get partition ID for region %s: %w", o.Region, err)
		}

		// This tagging client is specifically for finding route53 zone, so it needs to use the "global" region, depending on the partition ID
		tagRegion := o.Region
		switch partitionID {
		case awstypes.AwsEuscPartitionID:
			// For AWS EU Sovereign Cloud, use "eusc-de-east-1"
			tagRegion = awstypes.EuscDeEast1RegionID
		case awstypes.AwsCnPartitionID:
			// For AWS China, use "cn-northwest-1"
			tagRegion = awstypes.CnNorthwest1RegionID
		case awstypes.AwsUsGovPartitionID:
			// For AWS Government Cloud, use "us-gov-west-1"
			tagRegion = awstypes.UsGovWest1RegionID
		case awstypes.AwsPartitionID:
			// For AWS standard, use "us-east-1"
			tagRegion = awstypes.UsEast1RegionID
		default:
			// For other partitions, use the install region
		}

		// Create tagging client with assumed role credentials for cross-account hosted zone access.
		assumedRoleTagClient, err := awssession.NewResourceGroupsTaggingAPIClient(ctx, awssession.EndpointOptions{
			Region:    tagRegion,
			Endpoints: o.endpoints,
		}, o.HostedZoneRole, resourcegroupstaggingapi.WithAPIOptions(awsmiddleware.AddUserAgentKeyValue(awssession.OpenShiftInstallerDestroyerUserAgent, version.Raw)))
		if err != nil {
			return nil, fmt.Errorf("failed to create resource tagging client with assumed role: %w", err)
		}
		tagClients = append(tagClients, assumedRoleTagClient)
	}

	switch o.Region {
	case awstypes.EuscDeEast1RegionID:
	case awstypes.CnNorth1RegionID, awstypes.CnNorthwest1RegionID:
		if o.Region != awstypes.CnNorthwest1RegionID {
			tagClient, err := awssession.NewResourceGroupsTaggingAPIClient(ctx, awssession.EndpointOptions{
				Region:    awstypes.CnNorthwest1RegionID,
				Endpoints: o.endpoints,
			}, "", resourcegroupstaggingapi.WithAPIOptions(awsmiddleware.AddUserAgentKeyValue(awssession.OpenShiftInstallerDestroyerUserAgent, version.Raw)))
			if err != nil {
				return nil, fmt.Errorf("failed to create resource tagging client for cn-northwest-1: %w", err)
			}
			tagClients = append(tagClients, tagClient)
		}
	case awstypes.UsIsoEast1RegionID, awstypes.UsIsoWest1RegionID, awstypes.UsIsoBEast1RegionID:
	case awstypes.UsGovEast1RegionID, awstypes.UsGovWest1RegionID:
		if o.Region != awstypes.UsGovWest1RegionID {
			tagClient, err := awssession.NewResourceGroupsTaggingAPIClient(ctx, awssession.EndpointOptions{
				Region:    awstypes.UsGovWest1RegionID,
				Endpoints: o.endpoints,
			}, "", resourcegroupstaggingapi.WithAPIOptions(awsmiddleware.AddUserAgentKeyValue(awssession.OpenShiftInstallerDestroyerUserAgent, version.Raw)))
			if err != nil {
				return nil, fmt.Errorf("failed to create resource tagging client for us-gov-west-1: %w", err)
			}
			tagClients = append(tagClients, tagClient)
		}
	default:
		if o.Region != awstypes.UsEast1RegionID {
			tagClient, err := awssession.NewResourceGroupsTaggingAPIClient(ctx, awssession.EndpointOptions{
				Region:    awstypes.UsEast1RegionID,
				Endpoints: o.endpoints,
			}, "", resourcegroupstaggingapi.WithAPIOptions(awsmiddleware.AddUserAgentKeyValue(awssession.OpenShiftInstallerDestroyerUserAgent, version.Raw)))
			if err != nil {
				return nil, fmt.Errorf("failed to create resource tagging client for default us-east-1: %w", err)
			}
			tagClients = append(tagClients, tagClient)
		}
	}

	return tagClients, nil
}

type previewCandidate struct {
	Type string
	ID   string
}

// FormatPreview renders a dev/debug teardown preview.
// resources are candidate ARNs. findErr reports incomplete lookups.
// Candidates are sorted by type, then by ID.
func FormatPreview(clusterID, region string, resources sets.Set[string], findErr error) string {
	candidates := previewCandidates(resources)

	var b strings.Builder
	fmt.Fprintf(&b, "=== Teardown Preview (dev/debug — initial candidates only) ===\n")
	fmt.Fprintf(&b, "Cluster: %s\n", clusterID)
	fmt.Fprintf(&b, "Region:  %s\n\n", region)
	fmt.Fprintf(&b, "%-*s %s\n", previewTypeWidth, "TYPE", "ID/ARN")
	fmt.Fprintf(&b, "%-*s %s\n", previewTypeWidth, "----", "------")
	for _, candidate := range candidates {
		fmt.Fprintf(&b, "%-*s %s\n", previewTypeWidth, candidate.Type, candidate.ID)
	}
	fmt.Fprintf(&b, "\nCandidates: %d\n", len(candidates))
	fmt.Fprintf(&b, "Lookups:    %s\n", previewLookupStatus(findErr))
	return b.String()
}

func previewCandidates(resources sets.Set[string]) []previewCandidate {
	candidates := make([]previewCandidate, 0, len(resources))
	for raw := range resources {
		resourceType, id := previewTypeAndID(raw)
		candidates = append(candidates, previewCandidate{Type: resourceType, ID: id})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Type != candidates[j].Type {
			return candidates[i].Type < candidates[j].Type
		}
		return candidates[i].ID < candidates[j].ID
	})
	return candidates
}

func previewTypeAndID(raw string) (string, string) {
	parsed, err := arn.Parse(raw)
	if err != nil {
		return "unknown", raw
	}

	resourceType, id := splitPreviewResource(parsed.Resource)
	if resourceType == "" {
		resourceType = "resource"
		id = parsed.Resource
	}
	// Load balancer ARNs have several path segments, so the full ARN is the identifier.
	if parsed.Service == "elasticloadbalancing" {
		if resourceType == "loadbalancer" {
			resourceType = "lb"
		}
		return parsed.Service + ":" + resourceType, raw
	}
	if id == "" {
		id = parsed.Resource
	}
	return parsed.Service + ":" + resourceType, id
}

func splitPreviewResource(resource string) (string, string) {
	for _, sep := range []string{"/", ":"} {
		resourceType, id, found := strings.Cut(resource, sep)
		if found {
			return resourceType, id
		}
	}
	return "", resource
}

func previewLookupStatus(err error) string {
	if err == nil {
		return "COMPLETE"
	}
	// Keep the aggregate text. A shortened IAM-only message drops other
	// lookup failures, such as a tagging API error in the same scan.
	return "INCOMPLETE — " + err.Error()
}
