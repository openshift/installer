package powervs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/IBM/vpc-go-sdk/vpcv1"
	"github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	capibm "sigs.k8s.io/cluster-api-provider-ibmcloud/api/powervs/v1beta3"

	"github.com/openshift/installer/pkg/asset"
	"github.com/openshift/installer/pkg/asset/installconfig"
	powervsconfig "github.com/openshift/installer/pkg/asset/installconfig/powervs"
	machinespowervs "github.com/openshift/installer/pkg/asset/machines/powervs"
	"github.com/openshift/installer/pkg/asset/manifests/capiutils"
	"github.com/openshift/installer/pkg/types"
	powervstypes "github.com/openshift/installer/pkg/types/powervs"
)

// GenerateClusterAssets generates the manifests for the cluster-api.
func GenerateClusterAssets(installConfig *installconfig.InstallConfig, clusterID *installconfig.ClusterID) (*capiutils.GenerateClusterAssetsOutput, error) {
	var (
		vpcNameOrID        string
		vpcStruct          *vpcv1.VPC
		vpcRegion          string
		cosName            string
		cosRegion          string
		bucketName         string
		transitGatewayName string
		powerVSCluster     *capibm.IBMPowerVSCluster
	)

	defer func() {
		logrus.Debugf("GenerateClusterAssets: installConfig = %+v, clusterID = %v", installConfig, *clusterID)
		logrus.Debugf("GenerateClusterAssets: ic.ObjectMeta = %+v", installConfig.Config.ObjectMeta.Name)
		logrus.Debugf("GenerateClusterAssets: installConfig.Config.PowerVS = %+v", *installConfig.Config.PowerVS)
		logrus.Debugf("GenerateClusterAssets: installConfig.Config.Platform.PowerVS.VPC = %v", installConfig.Config.Platform.PowerVS.VPC)
		logrus.Debugf("GenerateClusterAssets: vpcNameOrID = %v", vpcNameOrID)
		logrus.Debugf("GenerateClusterAssets: vpcRegion = %v", vpcRegion)
		logrus.Debugf("GenerateClusterAssets: installConfig.Config.Platform.PowerVS.TransitGateway = %v", installConfig.Config.Platform.PowerVS.TransitGateway)
		logrus.Debugf("GenerateClusterAssets: transitGatewayName = %v", transitGatewayName)
		logrus.Debugf("GenerateClusterAssets: cosName = %v", cosName)
		logrus.Debugf("GenerateClusterAssets: cosRegion = %v", cosRegion)
		logrus.Debugf("GenerateClusterAssets: bucketName = %v", bucketName)
		if powerVSCluster != nil {
			logrus.Debugf("GenerateClusterAssets: powerVSCluster.Spec.ControlPlaneEndpoint.Host = %v", powerVSCluster.Spec.ControlPlaneEndpoint.Host)
		}
	}()

	manifests := []*asset.RuntimeFile{}

	network := fmt.Sprintf("%s-network", clusterID.InfraID)

	logrus.Debugf("GenerateClusterAssets: len MachineNetwork = %d", len(installConfig.Config.Networking.MachineNetwork))
	dhcpSubnetCIDR := installConfig.Config.Networking.MachineNetwork[0].CIDR.String()
	if numNetworks := len(installConfig.Config.Networking.MachineNetwork); numNetworks > 1 {
		logrus.Infof("Warning: %d machineNetwork found! Ignoring all except the first.", numNetworks)
	}
	logrus.Debugf("GenerateClusterAssets: dhcpSubnetCIDR = %s", dhcpSubnetCIDR)

	workspaceSource, service := buildWorkspaceSource(installConfig.Config.PowerVS.ServiceInstanceGUID, clusterID.InfraID)

	client, err := powervsconfig.NewClientWithEndpoints(installConfig.Config.Platform.PowerVS.ServiceEndpoints)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.TODO(), 5*time.Minute)
	defer cancel()

	vpcRegion = installConfig.Config.Platform.PowerVS.VPCRegion
	if vpcRegion == "" {
		if vpcRegion, err = powervstypes.VPCRegionForPowerVSRegion(installConfig.Config.PowerVS.Region); err != nil {
			return nil, fmt.Errorf("unable to derive vpcRegion from region: %s %w", installConfig.Config.PowerVS.Region, err)
		}
	}

	vpcSource, vpcStruct, vpcNameOrID, err := buildVPCSource(ctx, client, installConfig.Config.Platform.PowerVS.VPC, vpcRegion, clusterID.InfraID)
	if err != nil {
		return nil, err
	}

	vpcSecurityGroups := getVPCSecurityGroups(clusterID.InfraID)

	// Build v1beta3 TransitGatewaySource
	transitGatewayName = installConfig.Config.Platform.PowerVS.TransitGateway
	tgIsID := false
	if transitGatewayName != "" {
		idErr := client.TransitGatewayIDValid(ctx, transitGatewayName)
		switch {
		case idErr == nil:
			tgIsID = true
		case errors.Is(idErr, powervsconfig.ErrTransitGatewayIDNotFound):
			// Not an ID, so it must be the name of an existing gateway.
			tgID, nameErr := client.TransitGatewayNameToID(ctx, transitGatewayName)
			if nameErr != nil {
				return nil, fmt.Errorf("failed to look up transit gateway name %q: %w", transitGatewayName, nameErr)
			}
			if tgID == "" {
				return nil, fmt.Errorf("transit gateway %q is neither an existing ID nor a name", transitGatewayName)
			}
		default:
			return nil, fmt.Errorf("failed to validate transit gateway id %q: %w", transitGatewayName, idErr)
		}
	}
	tgSource := buildTransitGatewaySource(transitGatewayName, tgIsID, clusterID.InfraID)

	var cosSource capibm.COSInstanceSource
	cosSource, cosName, cosRegion, bucketName, err = buildCOSSource(ctx, client, installConfig.Config.PowerVS.COSInstanceCRN, installConfig.Config.PowerVS.Region, clusterID.InfraID)
	if err != nil {
		return nil, err
	}

	useDHCPServer := installConfig.Config.Platform.PowerVS.NetworkType == powervstypes.NetworkTypeDHCPServer

	networkSource := buildNetworkSource(useDHCPServer, network, dhcpSubnetCIDR)
	loadBalancers := buildLoadBalancers(clusterID.InfraID, useDHCPServer, installConfig.Config.Publish)

	rgSource := capibm.ResourceGroupSource{
		Type: capibm.SourceTypeReference,
		Reference: capibm.ResourceIdentifier{
			Name: installConfig.Config.Platform.PowerVS.PowerVSResourceGroup,
		},
	}

	// If a VPC was specified, list its subnets up front: they are needed both to plan
	// the egress resources below and to pass the subnets to cluster API.
	var existingSubnets []vpcv1.Subnet
	if vpcStruct != nil {
		existingSubnets, err = installConfig.PowerVS.GetVPCSubnets(ctx, vpcStruct)
		if err != nil {
			return nil, fmt.Errorf("error getting subnets in specified VPC: %s %w", *vpcStruct.Name, err)
		}
	}

	// Build v1beta3 VPCPublicGateways and VPCRoutingTables.
	//
	// These are only needed for the DHCPSubnet networking model. When using DHCPServer,
	// the DHCP server VM handles SNAT and provides egress — no VPC routing is required.
	var (
		egress     vpcEgressPlan
		pgwVPCZone string
	)
	if !useDHCPServer {
		// The Public Gateway and Routing Table go in the first zone of the VPC region. Use the
		// resolved vpcRegion, not the PowerVS region's default, so a vpcRegion override is honored.
		vpcZones, vpcZoneErr := powervstypes.VPCZonesForVPCRegion(vpcRegion)
		if vpcZoneErr != nil {
			return nil, fmt.Errorf("unable to derive VPC zone for Public Gateway: %w", vpcZoneErr)
		}
		pgwVPCZone = vpcZones[0]

		egress = newVPCEgressPlan(clusterID.InfraID, pgwVPCZone)
		if vpcStruct != nil {
			// A user-supplied VPC may already own a Public Gateway in this zone, or a
			// routing table that ingests Transit Gateway traffic. IBM Cloud allows only one
			// of each, so look at what exists before deciding what to create.
			existingPGWs, pgwErr := installConfig.PowerVS.GetVPCPublicGateways(ctx, vpcStruct)
			if pgwErr != nil {
				return nil, fmt.Errorf("error getting public gateways in specified VPC: %s %w", *vpcStruct.Name, pgwErr)
			}
			existingRTs, rtErr := installConfig.PowerVS.GetVPCRoutingTables(ctx, vpcStruct)
			if rtErr != nil {
				return nil, fmt.Errorf("error getting routing tables in specified VPC: %s %w", *vpcStruct.Name, rtErr)
			}
			var planErr error
			egress, planErr = planVPCEgress(clusterID.InfraID, pgwVPCZone, existingSubnets, existingPGWs, existingRTs)
			if planErr != nil {
				return nil, fmt.Errorf("unable to plan outbound access for VPC %s: %w", *vpcStruct.Name, planErr)
			}
			for _, w := range egress.warnings {
				logrus.Warn(w)
			}
		}
	}

	powerVSCluster = &capibm.IBMPowerVSCluster{
		TypeMeta: metav1.TypeMeta{
			APIVersion: capibm.GroupVersion.String(),
			Kind:       "IBMPowerVSCluster",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      clusterID.InfraID,
			Namespace: capiutils.Namespace,
			Annotations: map[string]string{
				"powervs.cluster.x-k8s.io/create-infra": "true",
			},
		},
		Spec: capibm.IBMPowerVSClusterSpec{
			Topology:          capibm.PowerVSLoadBalancerTopology,
			Workspace:         workspaceSource,
			Network:           networkSource,
			Zone:              installConfig.Config.Platform.PowerVS.Zone,
			ResourceGroup:     rgSource,
			VPC:               vpcSource,
			VPCSecurityGroups: vpcSecurityGroups,
			TransitGateway:    tgSource,
			LoadBalancers:     loadBalancers,
			VPCPublicGateways: egress.publicGateways,
			VPCRoutingTables:  egress.routingTables,
			COSInstance:       cosSource,
			Ignition: capibm.Ignition{
				Version: "3.4",
			},
		},
	}

	vpcSubnets, err := buildVPCSubnets(ctx, installConfig, vpcStruct, existingSubnets, useDHCPServer, egress.attach, pgwVPCZone, vpcRegion, clusterID.InfraID)
	if err != nil {
		return nil, err
	}
	powerVSCluster.Spec.VPCSubnets = vpcSubnets

	if err = configureInternalDNS(ctx, installConfig, powerVSCluster, useDHCPServer); err != nil {
		return nil, err
	}

	manifests = append(manifests, &asset.RuntimeFile{
		Object: powerVSCluster,
		File:   asset.File{Filename: "02_powervs-cluster.yaml"},
	})

	imageManifest, err := buildImageManifest(installConfig, clusterID.InfraID, service)
	if err != nil {
		return nil, err
	}
	if imageManifest != nil {
		manifests = append(manifests, imageManifest)
	}

	return &capiutils.GenerateClusterAssetsOutput{
		Manifests: manifests,
		InfrastructureRefs: []*corev1.ObjectReference{
			{
				APIVersion: capibm.GroupVersion.String(),
				Kind:       "IBMPowerVSCluster",
				Name:       powerVSCluster.Name,
				Namespace:  powerVSCluster.Namespace,
			},
		},
	}, nil
}

func buildWorkspaceSource(serviceInstanceGUID, infraID string) (capibm.WorkspaceSource, capibm.ResourceIdentifier) {
	if serviceInstanceGUID == "" {
		serviceName := fmt.Sprintf("%s-power-iaas", infraID)
		service := capibm.ResourceIdentifier{Name: serviceName}
		return capibm.WorkspaceSource{
			Type:      capibm.SourceTypeProvision,
			Provision: capibm.WorkspaceProvisionConfig{Name: serviceName},
		}, service
	}
	service := capibm.ResourceIdentifier{
		ID: serviceInstanceGUID,
	}
	return capibm.WorkspaceSource{
		Type:      capibm.SourceTypeReference,
		Reference: service,
	}, service
}

func buildVPCSource(ctx context.Context, client *powervsconfig.Client, vpcNameOrID string, vpcRegion string, infraID string) (capibm.VPCSource, *vpcv1.VPC, string, error) {
	if vpcStruct, err := client.GetVPCByID(ctx, vpcNameOrID, vpcRegion); err == nil {
		logrus.Debugf("GenerateClusterAssets: PowerVS.VPC ID is valid")
		return capibm.VPCSource{
			Type:   capibm.SourceTypeReference,
			Region: vpcRegion,
			Reference: capibm.ResourceIdentifier{
				ID: vpcNameOrID,
			},
		}, vpcStruct, vpcNameOrID, nil
	} else if vpcStruct, err := client.GetVPCByName(ctx, vpcNameOrID); err == nil {
		logrus.Debugf("GenerateClusterAssets: PowerVS.VPC Name is valid")
		return capibm.VPCSource{
			Type:   capibm.SourceTypeReference,
			Region: vpcRegion,
			Reference: capibm.ResourceIdentifier{
				Name: vpcNameOrID,
			},
		}, vpcStruct, vpcNameOrID, nil
	} else if vpcNameOrID == "" {
		logrus.Debugf("GenerateClusterAssets: PowerVS.VPC is empty")
		provisionedVPC := fmt.Sprintf("vpc-%s", infraID)
		return capibm.VPCSource{
			Type:   capibm.SourceTypeProvision,
			Region: vpcRegion,
			Provision: capibm.VPCProvision{
				Name: provisionedVPC,
			},
		}, nil, provisionedVPC, nil
	}
	return capibm.VPCSource{}, nil, "", fmt.Errorf("generateClusterAssets could not handle vpc")
}

// buildTransitGatewaySource builds the Transit Gateway source. isID reports whether
// name is the ID of an existing Transit Gateway.
//
//  1. name is an existing gateway ID: reference it by ID.
//  2. name is blank: provision a new gateway named "<infraID>-tg".
//  3. name is not an ID: it is the name of an existing gateway, so reference it by name.
//
// The VPC and PowerVS connections are always provisioned.
func buildTransitGatewaySource(name string, isID bool, infraID string) capibm.TransitGatewaySource {
	source := capibm.TransitGatewaySource{
		VPCConnection:     capibm.TransitGatewayConnectionSource{Type: capibm.SourceTypeProvision},
		PowerVSConnection: capibm.TransitGatewayConnectionSource{Type: capibm.SourceTypeProvision},
	}

	switch {
	case isID:
		source.Type = capibm.SourceTypeReference
		source.Reference = capibm.ResourceIdentifier{ID: name}
	case name == "":
		source.Type = capibm.SourceTypeProvision
		source.Provision = capibm.TransitGatewayProvision{Name: fmt.Sprintf("%s-tg", infraID)}
	default:
		source.Type = capibm.SourceTypeReference
		source.Reference = capibm.ResourceIdentifier{Name: name}
	}
	return source
}

func buildCOSSource(ctx context.Context, client *powervsconfig.Client, cosInstanceCRN string, region string, infraID string) (capibm.COSInstanceSource, string, string, string, error) {
	var cosName string
	if cosInstanceCRN != "" {
		logrus.Debugf("Using existing COS instance from CRN: %s", cosInstanceCRN)
		cosInstance, err := client.GetResourceInstanceByCRN(ctx, cosInstanceCRN)
		if err != nil {
			return capibm.COSInstanceSource{}, "", "", "", fmt.Errorf("failed to get COS instance details from CRN %s: %w", cosInstanceCRN, err)
		}
		if cosInstance == nil || cosInstance.Name == nil {
			return capibm.COSInstanceSource{}, "", "", "", fmt.Errorf("COS instance not found or has no name for CRN: %s", cosInstanceCRN)
		}
		cosName = *cosInstance.Name
		logrus.Infof("Using existing COS instance: %s", cosName)
	} else {
		cosName = fmt.Sprintf("%s-cos", infraID)
		logrus.Debugf("Will create new COS instance: %s", cosName)
	}

	cosRegion, err := powervstypes.COSRegionForPowerVSRegion(region)
	if err != nil {
		return capibm.COSInstanceSource{}, "", "", "", fmt.Errorf("unable to derive cosRegion from region: %s %w", region, err)
	}

	bucketName := fmt.Sprintf("%s-bootstrap-ign", infraID)
	return capibm.COSInstanceSource{
		Type:         capibm.SourceTypeProvision,
		BucketName:   bucketName,
		BucketRegion: cosRegion,
		Provision: capibm.COSInstanceProvision{
			Name: cosName,
		},
	}, cosName, cosRegion, bucketName, nil
}

func buildNetworkSource(useDHCPServer bool, network string, dhcpSubnetCIDR string) capibm.NetworkSource {
	if useDHCPServer {
		return capibm.NetworkSource{
			Type: capibm.SourceTypeProvision,
			Provision: capibm.NetworkProvisionConfig{
				Type: capibm.NetworkProvisionTypeDHCPServer,
				DHCPServer: capibm.DHCPServer{
					Name: network,
					CIDR: dhcpSubnetCIDR,
					Snat: capibm.DHCPSnatPolicyEnabled,
				},
			},
		}
	}
	return capibm.NetworkSource{
		Type: capibm.SourceTypeProvision,
		Provision: capibm.NetworkProvisionConfig{
			Type: capibm.NetworkProvisionTypeDHCPSubnet,
			DHCPSubnet: capibm.DHCPSubnet{
				Name: network,
				CIDR: dhcpSubnetCIDR,
			},
		},
	}
}

// subnetInZone reports whether the subnet is in the named VPC zone.
func subnetInZone(subnet vpcv1.Subnet, zone string) bool {
	return subnet.Zone != nil && subnet.Zone.Name != nil && *subnet.Zone.Name == zone
}

// vpcEgressPlan holds the outbound-access resources declared on the IBMPowerVSCluster
// for the DHCPSubnet networking model: a Public Gateway and a Transit Gateway ingress
// routing table.
type vpcEgressPlan struct {
	// publicGateways and routingTables are what get declared on the cluster spec.
	publicGateways []capibm.VPCPublicGateway
	routingTables  []capibm.VPCRoutingTableSource
	// attach is the Public Gateway to attach to subnets in the Public Gateway zone.
	// It is empty when no gateway should be attached.
	attach capibm.ResourceIdentifier
	// warnings are for the user to read, not errors.
	warnings []string
}

// newVPCEgressPlan returns the plan for a VPC that the installer creates: provision
// a Public Gateway and a routing table named after the infra ID.
func newVPCEgressPlan(infraID string, zone string) vpcEgressPlan {
	pgwName := fmt.Sprintf("%s-pgw", infraID)
	return vpcEgressPlan{
		publicGateways: []capibm.VPCPublicGateway{provisionPublicGateway(pgwName, zone)},
		routingTables:  []capibm.VPCRoutingTableSource{provisionRoutingTable(infraID, zone)},
		attach:         capibm.ResourceIdentifier{Name: pgwName},
	}
}

// provisionPublicGateway is a Public Gateway outbound-internet source for the VPC subnets.
func provisionPublicGateway(name string, zone string) capibm.VPCPublicGateway {
	return capibm.VPCPublicGateway{
		Type:      capibm.SourceTypeProvision,
		Zone:      zone,
		Provision: capibm.VPCPublicGatewayProvision{Name: name},
	}
}

// provisionRoutingTable is a Routing Table that advertises 0.0.0.0/0 via the route-mode
// NLB to the Transit Gateway.
// The nextHop is intentionally left empty: CAPIBM auto-populates it from
// LoadBalancerStatus.PrivateIPs[0] of the private route-mode load balancer.
func provisionRoutingTable(infraID string, zone string) capibm.VPCRoutingTableSource {
	return capibm.VPCRoutingTableSource{
		Type: capibm.SourceTypeProvision,
		Provision: capibm.VPCRoutingTableProvision{
			Name:                       fmt.Sprintf("%s-rt", infraID),
			RouteTransitGatewayIngress: capibm.RoutingTableIngressPolicyEnabled,
			AdvertiseRoutesTo: []capibm.AdvertiseRouteTarget{
				capibm.AdvertiseRouteTargetTransitGateway,
			},
			Routes: []capibm.VPCRoutingTableRoute{
				{
					Name:        fmt.Sprintf("%s-rt-default", infraID),
					Action:      capibm.VPCRoutingTableRouteActionDeliver,
					Destination: "0.0.0.0/0",
					Zone:        zone,
					Advertise:   capibm.RouteAdvertisePolicyEnabled,
				},
			},
		},
	}
}

// planVPCEgress decides what to create for a VPC the user supplied. IBM Cloud allows a
// single Public Gateway per zone and a single Transit Gateway ingress routing table per
// VPC, so creating ours blindly would fail the install, or change the user's network,
// whenever the VPC already has them.
//
//   - Public Gateway: an existing one in the zone is reused rather than creating a second.
//     If it is attached to no subnet in the zone it is attached to them (with a warning).
//   - Routing table: if another routing table already has Transit Gateway ingress enabled,
//     ours is not created. The user's table is not modified, so outbound traffic then
//     depends on its routes; a warning says so.
//
// A table or gateway already named after the infra ID is kept as a Provision source,
// because provisioning is idempotent by name and this keeps a retried install working.
func planVPCEgress(infraID string, zone string, subnets []vpcv1.Subnet, pgws []vpcv1.PublicGateway, rts []vpcv1.RoutingTable) (vpcEgressPlan, error) {
	plan := newVPCEgressPlan(infraID, zone)
	pgwName := fmt.Sprintf("%s-pgw", infraID)
	rtName := fmt.Sprintf("%s-rt", infraID)

	// Public Gateway.
	var zonePGW *vpcv1.PublicGateway
	for i := range pgws {
		if pgws[i].Zone != nil && pgws[i].Zone.Name != nil && *pgws[i].Zone.Name == zone {
			zonePGW = &pgws[i]
			break
		}
	}
	var zoneSubnets, unattached int
	for _, subnet := range subnets {
		if subnetInZone(subnet, zone) {
			zoneSubnets++
			if subnet.PublicGateway == nil {
				unattached++
			}
		}
	}
	switch {
	case zonePGW != nil && zonePGW.Name != nil && *zonePGW.Name == pgwName:
		// Left by an earlier attempt of this install; keep provisioning it by name.
	case zonePGW != nil:
		plan.publicGateways = []capibm.VPCPublicGateway{{
			Type:      capibm.SourceTypeReference,
			Zone:      zone,
			Reference: capibm.ResourceIdentifier{ID: ptr.Deref(zonePGW.ID, "")},
		}}
		plan.attach = capibm.ResourceIdentifier{ID: ptr.Deref(zonePGW.ID, "")}
		if unattached > 0 {
			plan.warnings = append(plan.warnings, fmt.Sprintf(
				"VPC already has a Public Gateway in zone %s; reusing it and attaching it to %d subnet(s) in that zone that have none",
				zone, unattached))
		}
	case zoneSubnets == 0:
		return vpcEgressPlan{}, fmt.Errorf("the VPC has no Public Gateway and no subnet in zone %s, "+
			"so a Public Gateway could not be attached; add a subnet in that zone", zone)
	}

	// Routing table.
	for _, rt := range rts {
		if !ptr.Deref(rt.RouteTransitGatewayIngress, false) {
			continue
		}
		if ptr.Deref(rt.Name, "") == rtName {
			break // Left by an earlier attempt of this install.
		}
		plan.routingTables = nil
		plan.warnings = append(plan.warnings,
			"An existing VPC routing table already has Transit Gateway ingress enabled and only one is allowed per VPC; "+
				"not creating the cluster's routing table. Make sure that table routes 0.0.0.0/0 to the cluster's route-mode load balancer, "+
				"or the cluster will have no outbound access. It must also have a route with action delegate for each VPC subnet CIDR, "+
				"or replies from the control plane to the API load balancer health checks can be sent to the route-mode load balancer instead")
		break
	}

	return plan, nil
}

// existingSubnetSource builds the reference to a subnet that already exists in a
// user-supplied VPC. CAPIBM's ResourceIdentifier requires exactly one of id or name,
// so only the ID is set.
func existingSubnetSource(subnet vpcv1.Subnet) capibm.VPCSubnetSource {
	return capibm.VPCSubnetSource{
		Type: capibm.SourceTypeReference,
		Reference: capibm.ResourceIdentifier{
			ID: ptr.Deref(subnet.ID, ""),
		},
	}
}

func buildVPCSubnets(ctx context.Context, installConfig *installconfig.InstallConfig, vpcStruct *vpcv1.VPC, existingSubnets []vpcv1.Subnet, useDHCPServer bool, pgwAttach capibm.ResourceIdentifier, pgwVPCZone string, vpcRegion string, infraID string) ([]capibm.VPCSubnetSource, error) {
	var subnets []capibm.VPCSubnetSource

	if !useDHCPServer && vpcStruct == nil {
		allVPCZones, vpcZonesErr := powervstypes.VPCZonesForVPCRegion(vpcRegion)
		if vpcZonesErr != nil {
			return nil, fmt.Errorf("unable to derive VPC zones: %w", vpcZonesErr)
		}
		for _, zone := range allVPCZones {
			subnetName := fmt.Sprintf("%s-subnet-%s", infraID, zone)
			subnetSource := capibm.VPCSubnetSource{
				Type: capibm.SourceTypeProvision,
				Zone: zone,
				Provision: capibm.VPCSubnetProvision{
					Name: subnetName,
				},
			}
			if zone == pgwVPCZone {
				subnetSource.PublicGateway = pgwAttach
			}
			subnets = append(subnets, subnetSource)
		}
		logrus.Debugf("GenerateClusterAssets: VPCSubnets with PGW attachment = %+v", subnets)
	}

	if vpcStruct != nil {
		if installConfig.Config.Publish == types.InternalPublishingStrategy {
			if err := installConfig.PowerVS.EnsureVPCIsPermittedNetwork(ctx, vpcStruct); err != nil {
				return nil, fmt.Errorf("error ensuring VPC is permitted: %s %w", *vpcStruct.Name, err)
			}
		}
		for _, subnet := range existingSubnets {
			subnetSource := existingSubnetSource(subnet)
			if !useDHCPServer && subnet.PublicGateway == nil && subnetInZone(subnet, pgwVPCZone) {
				subnetSource.PublicGateway = pgwAttach
			}
			subnets = append(subnets, subnetSource)
		}
		logrus.Debugf("GenerateClusterAssets: subnets = %+v", subnets)
	}

	return subnets, nil
}

func configureInternalDNS(ctx context.Context, installConfig *installconfig.InstallConfig, powerVSCluster *capibm.IBMPowerVSCluster, useDHCPServer bool) error {
	if installConfig.Config.Publish != types.InternalPublishingStrategy {
		return nil
	}

	if err := installConfig.PowerVS.EnsureVPCNameIsSpecifiedForInternal(installConfig.Config.PowerVS.VPC); err != nil {
		return err
	}
	dnsServerIP, err := installConfig.PowerVS.GetDNSServerIP(ctx, installConfig.Config.PowerVS.VPC)
	if err != nil {
		return fmt.Errorf("unable to find a DNS server for specified VPC: %s %w", installConfig.Config.PowerVS.VPC, err)
	}
	if useDHCPServer {
		powerVSCluster.Spec.Network.Provision.DHCPServer.DNSServer = dnsServerIP
		powerVSCluster.Spec.Network.Provision.DHCPServer.Snat = dhcpServerSnatPolicy(installConfig.Config)
	} else {
		powerVSCluster.Spec.Network.Provision.DHCPSubnet.DNSServers = []string{dnsServerIP}
	}
	return nil
}

func buildImageManifest(installConfig *installconfig.InstallConfig, infraID string, service capibm.ResourceIdentifier) (*asset.RuntimeFile, error) {
	osImage := installConfig.Config.Platform.PowerVS.OSImage
	if osImage == "" {
		logrus.Infof("Using PowerVS stock image: %s", machinespowervs.OSImageNameFromStream(installConfig.Config.OSImageStream))
		return nil, nil
	}

	imageBucket, imageObject, imageRegion, err := powervstypes.ParseOSImageURL(osImage)
	if err != nil {
		return nil, fmt.Errorf("invalid platform.powervs.osImage %q: %w", osImage, err)
	}
	logrus.Infof("Importing PowerVS image from bucket %s, object %s, region %s", imageBucket, imageObject, imageRegion)

	return &asset.RuntimeFile{
		Object: &capibm.IBMPowerVSImage{
			TypeMeta: metav1.TypeMeta{
				APIVersion: capibm.GroupVersion.String(),
				Kind:       "IBMPowerVSImage",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      machinespowervs.ImportedImageName(infraID),
				Namespace: capiutils.Namespace,
			},
			Spec: capibm.IBMPowerVSImageSpec{
				ClusterName: infraID,
				Workspace:   service,
				Bucket:      imageBucket,
				Object:      imageObject,
				Region:      imageRegion,
			},
		},
		File: asset.File{Filename: "03_powervs-image.yaml"},
	}, nil
}

// dhcpServerSnatPolicy returns the SNAT policy for the legacy DHCPServer network.
// SNAT is disabled for disconnected clusters (Internal publishing with image mirror
// sources configured) so that egress is not NATed through the DHCP server.
func dhcpServerSnatPolicy(ic *types.InstallConfig) capibm.DHCPSnatPolicy {
	if ic.Publish == types.InternalPublishingStrategy &&
		(len(ic.DeprecatedImageContentSources) > 0 || len(ic.ImageDigestSources) > 0) {
		return capibm.DHCPSnatPolicyDisabled
	}
	return capibm.DHCPSnatPolicyEnabled
}

// buildLoadBalancers builds the v1beta3 load balancers for the cluster.
//
// DHCPSubnet mode: uses a private "network-fixed" NLB with RouteMode enabled so it acts
// as a private L3 next-hop router (VNF). IBM Cloud rejects route_mode=true on public NLBs,
// so the LB visibility is explicitly set to Private. The CAPIBM webhook enforces that
// RouteMode=Enabled requires Profile=network-fixed. This NLB is only the egress next hop;
// it is never an API endpoint and gets no DNS record.
//
// DHCPSubnet + publish External: a separate public "application" LB named
// "<infraID>-loadbalancer" serves the external API (api.*), because the route-mode NLB
// is private and unreachable from outside the VPC. The route-mode NLB is named
// "<infraID>-loadbalancer-egress" so it does not collide with the public LB's name,
// which the DNS record creation and control plane machine sets key off.
//
// DHCPServer mode: uses a public LB with the default "application" profile (no RouteMode)
// because the DHCP Server's own SNAT provides egress — a route-mode NLB is not needed.
//
// The private/internal LB always uses the "application" profile.
func buildLoadBalancers(infraID string, useDHCPServer bool, publish types.PublishingStrategy) []capibm.LoadBalancerSource {
	lbName := fmt.Sprintf("%s-loadbalancer", infraID)
	lbIntName := fmt.Sprintf("%s-loadbalancer-int", infraID)
	lbEgressName := fmt.Sprintf("%s-loadbalancer-egress", infraID)

	sshListener := []capibm.AdditionalListener{
		{
			Port:     22,
			Protocol: capibm.LoadBalancerListenerProtocolTCP,
		},
	}

	var loadBalancers []capibm.LoadBalancerSource
	if useDHCPServer {
		loadBalancers = append(loadBalancers, capibm.LoadBalancerSource{
			Type: capibm.SourceTypeProvision,
			Provision: capibm.LoadBalancerProvision{
				Name:                lbName,
				Type:                capibm.LoadBalancerTypePublic,
				AdditionalListeners: sshListener,
			},
		})
	} else {
		// DHCPSubnet path: route-mode NLB required for VPC Routing Table egress.
		// IBM Cloud requires route_mode=true only on private NLBs; public NLBs do not
		// support route mode. The route-mode LB acts as a private L3 next-hop router
		// (VNF), not as the external API server endpoint.
		routeModeName := lbName
		if publish == types.ExternalPublishingStrategy {
			routeModeName = lbEgressName
			// The public LB is listed first so it is preferred as the API endpoint.
			loadBalancers = append(loadBalancers, capibm.LoadBalancerSource{
				Type: capibm.SourceTypeProvision,
				Provision: capibm.LoadBalancerProvision{
					Name:                lbName,
					Type:                capibm.LoadBalancerTypePublic,
					AdditionalListeners: sshListener,
				},
			})
		}
		loadBalancers = append(loadBalancers, capibm.LoadBalancerSource{
			Type: capibm.SourceTypeProvision,
			Provision: capibm.LoadBalancerProvision{
				Name:                routeModeName,
				Type:                capibm.LoadBalancerTypePrivate,
				AdditionalListeners: sshListener,
				Profile:             capibm.PowerVSLoadBalancerProfileNetworkFixed,
				RouteMode:           capibm.PowerVSLoadBalancerRouteModeEnabled,
			},
		})
	}

	return append(loadBalancers, capibm.LoadBalancerSource{
		Type: capibm.SourceTypeProvision,
		Provision: capibm.LoadBalancerProvision{
			Name: lbIntName,
			Type: capibm.LoadBalancerTypePrivate,
			AdditionalListeners: []capibm.AdditionalListener{
				{
					Port:     22623,
					Protocol: capibm.LoadBalancerListenerProtocolTCP,
				},
			},
		},
	})
}
