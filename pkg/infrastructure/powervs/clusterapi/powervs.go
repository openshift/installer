package clusterapi

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/IBM/vpc-go-sdk/vpcv1"
	"github.com/sirupsen/logrus"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	capibm "sigs.k8s.io/cluster-api-provider-ibmcloud/api/powervs/v1beta3"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	powervsconfig "github.com/openshift/installer/pkg/asset/installconfig/powervs"
	"github.com/openshift/installer/pkg/asset/manifests/capiutils"
	"github.com/openshift/installer/pkg/infrastructure/clusterapi"
	"github.com/openshift/installer/pkg/types"
	powervstypes "github.com/openshift/installer/pkg/types/powervs"
)

// Provider is the PowerVS implementation of the clusterapi InfraProvider.
type Provider struct {
	clusterapi.InfraProvider
	// provisionTimeoutMinutes is populated from Platform.ProvisionTimeoutMinutes
	// during PreProvision and used by ProvisionTimeout.
	provisionTimeoutMinutes int
}

var _ clusterapi.Timeouts = (*Provider)(nil)
var _ clusterapi.InfraReadyProvider = (*Provider)(nil)
var _ clusterapi.Provider = (*Provider)(nil)
var _ clusterapi.PostProvider = (*Provider)(nil)
var _ clusterapi.PreProvider = (*Provider)(nil)
var _ clusterapi.BootstrapDestroyer = (*Provider)(nil)

// Name returns the PowerVS provider name.
func (p Provider) Name() string {
	return powervstypes.Name
}

// PublicGatherEndpoint indicates that machine ready checks should NOT wait for an ExternalIP
// in the status when declaring machines ready.
func (Provider) PublicGatherEndpoint() clusterapi.GatherEndpoint { return clusterapi.InternalIP }

func leftInContext(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return math.MaxInt64
	}

	duration := time.Until(deadline)

	return duration
}

const privatePrefix = "api-int."
const publicPrefix = "api."

// additionalPoolName is the internal load balancer pool that the bootstrap IP is added to.
const additionalPoolName = "additional-pool-22623"

// NetworkTimeout allows platform provider to override the timeout
// when waiting for the network infrastructure to become ready.
func (p Provider) NetworkTimeout() time.Duration {
	return 30 * time.Minute
}

// PreProvision reads install-config fields needed before CAPI provisioning begins.
func (p *Provider) PreProvision(ctx context.Context, in clusterapi.PreProvisionInput) error {
	p.provisionTimeoutMinutes = in.InstallConfig.Config.Platform.PowerVS.ProvisionTimeoutMinutes
	return nil
}

// ProvisionTimeout allows platform provider to override the timeout
// when waiting for the machines to provision.
func (p Provider) ProvisionTimeout() time.Duration {
	if p.provisionTimeoutMinutes > 0 {
		return time.Duration(p.provisionTimeoutMinutes) * time.Minute
	}
	return 15 * time.Minute
}

// InfraReady is called once cluster.Status.InfrastructureReady
// is true, typically after load balancers have been provisioned. It can be used
// to create DNS records.
func (p Provider) InfraReady(ctx context.Context, in clusterapi.InfraReadyInput) error {
	var (
		err  error
		rule *vpcv1.SecurityGroupRulePrototype
	)

	logrus.Debugf("InfraReady: in = %+v", in)
	logrus.Debugf("InfraReady: in.InstallConfig.PowerVS = %+v", in.InstallConfig.PowerVS)

	powerVSCluster := &capibm.IBMPowerVSCluster{}

	// Get the cluster from the provider
	key := crclient.ObjectKey{
		Name:      in.InfraID,
		Namespace: capiutils.Namespace,
	}
	logrus.Debugf("InfraReady: cluster key = %+v", key)
	if err = in.Client.Get(ctx, key, powerVSCluster); err != nil {
		return fmt.Errorf("failed to get PowerVS cluster in InfraReady: %w", err)
	}

	// (staging only): make the bootstrap ignition bucket publicly readable.
	// Uncomment this block when testing in a staging environment if nodes cannot
	// exchange IAM tokens and must fetch bootstrap.ign via public COS access.
	// DO NOT enable for production — this grants unauthenticated read on the ignition bucket.
	//
	// if powervsconfig.IsStagingMode() {
	// 	if powerVSCluster.Spec.CosInstance != nil &&
	// 		powerVSCluster.Status.COSInstance != nil &&
	// 		powerVSCluster.Status.COSInstance.ID != nil {
	// 		infraClient, clientErr := powervsconfig.NewClient()
	// 		if clientErr != nil {
	// 			return fmt.Errorf("failed to create PowerVS client for COS ACL: %w", clientErr)
	// 		}
	// 		cosGUID := *powerVSCluster.Status.COSInstance.ID
	// 		cosBucket := powerVSCluster.Spec.CosInstance.BucketName
	// 		logrus.Infof("InfraReady (staging): granting public IAM access on COS bucket %s", cosBucket)
	// 		if err = infraClient.SetCOSBucketPublicIAMPolicy(ctx, cosGUID, cosBucket); err != nil {
	// 			return fmt.Errorf("failed to set public IAM policy on bootstrap ignition bucket: %w", err)
	// 		}
	// 	} else {
	// 		logrus.Warnf("InfraReady (staging): skipping public-read ACL – COS instance status not populated")
	// 	}
	// }
	logrus.Debugf("InfraReady: powerVSCluster = %+v", powerVSCluster)
	logrus.Debugf("InfraReady: powerVSCluster.Status = %+v", powerVSCluster.Status)
	if powerVSCluster.Status.VPC.ID == "" {
		return fmt.Errorf("vpc is empty in InfraReady?")
	}
	logrus.Debugf("InfraReady: powerVSCluster.Status.VPC.ID = %s", powerVSCluster.Status.VPC.ID)

	// Get the image from the provider when an IBMPowerVSImage resource was created.
	// Stock catalog images skip manifest creation, so a missing resource is expected.
	key = crclient.ObjectKey{
		Name:      fmt.Sprintf("rhcos-%s", in.InfraID),
		Namespace: capiutils.Namespace,
	}
	logrus.Debugf("InfraReady: image key = %+v", key)
	powerVSImage := &capibm.IBMPowerVSImage{}
	if err = in.Client.Get(ctx, key, powerVSImage); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to get PowerVS image in InfraReady: %w", err)
		}
		logrus.Debugf("InfraReady: image resource %q not found, assuming a stock catalog image is being used", key.Name)
	} else {
		logrus.Debugf("InfraReady: image = %+v", powerVSImage)
	}

	// We need to set the region we will eventually query inside
	vpcRegion := in.InstallConfig.Config.Platform.PowerVS.VPCRegion
	if vpcRegion == "" {
		vpcRegion, err = powervstypes.VPCRegionForPowerVSRegion(in.InstallConfig.Config.Platform.PowerVS.Region)
		if err != nil {
			return fmt.Errorf("failed to get VPC region (%s) in InfraReady: %w", vpcRegion, err)
		}
	}
	logrus.Debugf("InfraReady: vpcRegion = %s", vpcRegion)
	if err = in.InstallConfig.PowerVS.SetVPCServiceURLForRegion(ctx, vpcRegion); err != nil {
		return fmt.Errorf("failed to set the VPC service region (%s) in InfraReady: %w", vpcRegion, err)
	}

	// Step 1: Create DNS records for the two load balancers
	if err = createLoadBalancerDNSRecords(ctx, in, powerVSCluster.Status.LoadBalancers); err != nil {
		return fmt.Errorf("failed to create DNS records for loadbalancers: %w", err)
	}

	// Step 1b: Make sure the default route of the cluster routing table delivers to the
	// route-mode load balancer.
	if err = ensureEgressRouteNextHop(ctx, in, powerVSCluster, vpcRegion); err != nil {
		return fmt.Errorf("failed to set the egress route next hop: %w", err)
	}

	// Step 1c: Keep traffic that is addressed to the VPC itself off the default route.
	if err = ensureVPCSubnetDelegateRoutes(ctx, in, powerVSCluster, vpcRegion); err != nil {
		return fmt.Errorf("failed to add the VPC subnet delegate routes: %w", err)
	}

	// Step 2: See which ports are already allowed.
	missingPorts, err := findMissingSecurityGroupRules(ctx, in, powerVSCluster.Status.VPC.ID)
	if err != nil {
		return fmt.Errorf("failed to find missing security group rules: %w", err)
	}

	// Step 3: Add to security group rules
	for port := range missingPorts {
		rule = &vpcv1.SecurityGroupRulePrototype{
			Direction: ptr.To("inbound"),
			Protocol:  ptr.To("tcp"),
			PortMin:   ptr.To(port),
			PortMax:   ptr.To(port),
		}

		logrus.Debugf("InfraReady: Adding port %d to security group rule to %v", port, powerVSCluster.Status.VPC.ID)
		err := in.InstallConfig.PowerVS.AddSecurityGroupRule(ctx, rule, powerVSCluster.Status.VPC.ID)
		if err != nil {
			return fmt.Errorf("failed to add security group rule for port %d: %w", port, err)
		}
	}

	// Also allow ping so we can debug
	rule = &vpcv1.SecurityGroupRulePrototype{
		Direction: ptr.To("inbound"),
		Protocol:  ptr.To("icmp"),
	}

	err = in.InstallConfig.PowerVS.AddSecurityGroupRule(ctx, rule, powerVSCluster.Status.VPC.ID)
	if err != nil {
		return fmt.Errorf("failed to add ping security group rule: %w", err)
	}

	if in.InstallConfig.Config.Publish == types.InternalPublishingStrategy &&
		(len(in.InstallConfig.Config.ImageDigestSources) > 0 || len(in.InstallConfig.Config.DeprecatedImageContentSources) > 0) {
		vpcID := powerVSCluster.Status.VPC.ID
		logrus.Debugf("InfraReady: Ensuring necessary VPE gateways are in place in VPC %v", vpcID)
		groupID := powerVSCluster.Status.ResourceGroup.ID
		var subnetID string

		subnetIndex := 0
		if len(powerVSCluster.Spec.VPCSubnets) > 1 {
			subnetIndex = 1
		}

		if len(powerVSCluster.Spec.VPCSubnets) <= subnetIndex {
			return fmt.Errorf("no VPC subnet configured for VPE gateway")
		}

		subnetSpec := powerVSCluster.Spec.VPCSubnets[subnetIndex]

		for _, subnetStatus := range powerVSCluster.Status.VPCSubnets {
			switch {
			case subnetSpec.Reference.ID != "" && subnetStatus.ID == subnetSpec.Reference.ID:
				subnetID = subnetStatus.ID
			case subnetSpec.Reference.Name != "" && subnetStatus.Name == subnetSpec.Reference.Name:
				subnetID = subnetStatus.ID
			case subnetSpec.Provision.Name != "" && subnetStatus.Name == subnetSpec.Provision.Name:
				subnetID = subnetStatus.ID
			}

			if subnetID != "" {
				break
			}
		}

		if subnetID == "" {
			return fmt.Errorf("failed to find VPC subnet for VPE gateway")
		}
		err = in.InstallConfig.PowerVS.CreateVirtualPrivateEndpointGateways(ctx, in.InfraID, vpcRegion, vpcID, subnetID, groupID, in.InstallConfig.Config.PowerVS.ServiceEndpoints)
		if err != nil {
			return fmt.Errorf("failed to create VPE: %w", err)
		}
	}

	return nil
}

// routeModeLoadBalancerIP returns the first private IP of the route-mode load balancer
// declared in the cluster spec, or "" when there is none or it has no IP yet.
func routeModeLoadBalancerIP(cluster *capibm.IBMPowerVSCluster) string {
	for _, source := range cluster.Spec.LoadBalancers {
		if source.Provision.RouteMode != capibm.PowerVSLoadBalancerRouteModeEnabled {
			continue
		}
		for _, status := range cluster.Status.LoadBalancers {
			if status.Name == source.Provision.Name && len(status.PrivateIPs) > 0 {
				return status.PrivateIPs[0]
			}
		}
	}
	return ""
}

// ensureEgressRouteNextHop points the installer-provisioned default route at the
// route-mode load balancer. The cluster-api provider fills the next hop in when it
// creates the routing table, but never updates it afterwards. The table can be created
// before the route-mode load balancer has an IP, in which case the provider falls back
// to another load balancer and egress traffic is delivered to the wrong place.
func ensureEgressRouteNextHop(ctx context.Context, in clusterapi.InfraReadyInput, cluster *capibm.IBMPowerVSCluster, vpcRegion string) error {
	nextHop := routeModeLoadBalancerIP(cluster)
	if nextHop == "" {
		return nil
	}

	rtName := fmt.Sprintf("%s-rt", in.InfraID)
	for _, rt := range cluster.Status.VPCRoutingTables {
		if rt.Name != rtName {
			continue
		}
		routeName := fmt.Sprintf("%s-default", rtName)
		changed, err := in.InstallConfig.PowerVS.SetVPCRoutingTableRouteNextHop(ctx, cluster.Status.VPC.ID, vpcRegion, rt.ID, routeName, nextHop)
		if err != nil {
			return err
		}
		if changed {
			logrus.Infof("Updated route %s in routing table %s to use next hop %s", routeName, rtName, nextHop)
		}
		return nil
	}
	return nil
}

// delegateRouteName returns the name of the route that delegates the given CIDR.
// It is derived from the CIDR so that retrying an install produces the same name.
func delegateRouteName(infraID, cidr string) string {
	return fmt.Sprintf("%s-rt-delegate-%s", infraID, strings.NewReplacer(".", "-", "/", "-").Replace(cidr))
}

// ensureVPCSubnetDelegateRoutes adds a delegate route for every VPC subnet CIDR to the
// cluster routing table, in the zone of the default route. Each route covers exactly its
// subnet so that no destination outside the subnets is delegated.
func ensureVPCSubnetDelegateRoutes(ctx context.Context, in clusterapi.InfraReadyInput, cluster *capibm.IBMPowerVSCluster, vpcRegion string) error {
	rtName := fmt.Sprintf("%s-rt", in.InfraID)
	var rtID string
	for _, rt := range cluster.Status.VPCRoutingTables {
		if rt.Name == rtName {
			rtID = rt.ID
			break
		}
	}
	if rtID == "" {
		// The installer did not create the table (for example the VPC already has one that
		// ingests Transit Gateway traffic), so there is nothing of ours to fix.
		return nil
	}

	zones, err := powervstypes.VPCZonesForVPCRegion(vpcRegion)
	if err != nil {
		return fmt.Errorf("failed to get VPC zones for region %s: %w", vpcRegion, err)
	}
	zone := zones[0]

	subnets, err := in.InstallConfig.PowerVS.GetVPCSubnets(ctx, &vpcv1.VPC{ID: ptr.To(cluster.Status.VPC.ID)})
	if err != nil {
		return err
	}
	for _, subnet := range subnets {
		cidr := ptr.Deref(subnet.Ipv4CIDRBlock, "")
		if cidr == "" {
			continue
		}
		routeName := delegateRouteName(in.InfraID, cidr)
		created, err := in.InstallConfig.PowerVS.EnsureVPCRoutingTableDelegateRoute(ctx, cluster.Status.VPC.ID, vpcRegion, rtID, routeName, cidr, zone)
		if err != nil {
			return err
		}
		if created {
			logrus.Infof("Added route %s in routing table %s to delegate %s in zone %s", routeName, rtName, cidr, zone)
		}
	}
	return nil
}

func createLoadBalancerDNSRecords(ctx context.Context, in clusterapi.InfraReadyInput, loadBalancers []capibm.LoadBalancerStatus) error {
	lbExtExp := regexp.MustCompile(`\b-loadbalancer\b$`)
	lbIntExp := regexp.MustCompile(`\b-loadbalancer-int\b$`)
	for _, loadBalancerStatus := range loadBalancers {
		lbKey := loadBalancerStatus.Name
		var hostnames []string

		clusterName := in.InstallConfig.Config.ObjectMeta.Name

		// Is it external (public) or internal (private)?
		logrus.Debugf("lbKey = %s", lbKey)
		switch {
		case lbExtExp.MatchString(lbKey):
			if in.InstallConfig.Config.Publish == types.ExternalPublishingStrategy {
				hostnames = append(hostnames, fmt.Sprintf("%s%s", publicPrefix, clusterName))
			}
		case lbIntExp.MatchString(lbKey):
			hostnames = append(hostnames, fmt.Sprintf("%s%s", privatePrefix, clusterName))
			// In the private cluster scenario, also point api.* to internal LB
			if in.InstallConfig.Config.Publish == types.InternalPublishingStrategy {
				hostnames = append(hostnames, fmt.Sprintf("%s%s", publicPrefix, clusterName))
			}
		}

		for _, hostname := range hostnames {
			logrus.Debugf("InfraReady: hostname = %s, cname = %s",
				hostname,
				loadBalancerStatus.Hostname)

			err := in.InstallConfig.PowerVS.CreateDNSRecord(ctx,
				hostname,
				loadBalancerStatus.Hostname)
			if err != nil {
				return fmt.Errorf("InfraReady: Failed to create DNS record: %w", err)
			}
		}
	}
	return nil
}

func findMissingSecurityGroupRules(ctx context.Context, in clusterapi.InfraReadyInput, vpcID string) (sets.Set[int64], error) {
	foundPorts := sets.Set[int64]{}
	wantedPorts := sets.New[int64](22, 80, 443, 5000, 6443, 10258, 22623)

	existingRules, err := in.InstallConfig.PowerVS.ListSecurityGroupRules(ctx, vpcID)
	if err != nil {
		return nil, fmt.Errorf("failed to list security group rules: %w", err)
	}

	for _, existingRule := range existingRules.Rules {
		switch reflect.TypeOf(existingRule).String() {
		case "*vpcv1.SecurityGroupRuleSecurityGroupRuleProtocolIcmptcpudp":
		case "*vpcv1.SecurityGroupRuleSecurityGroupRuleProtocolTcpudp":
			securityGroupRule, ok := existingRule.(*vpcv1.SecurityGroupRuleSecurityGroupRuleProtocolTcpudp)
			if !ok {
				return nil, fmt.Errorf("could not convert to ProtocolTcpudp")
			}
			logrus.Debugf("InfraReady: VPC has rule: direction = %s, proto = %s, min = %d, max = %d",
				*securityGroupRule.Direction,
				*securityGroupRule.Protocol,
				*securityGroupRule.PortMin,
				*securityGroupRule.PortMax)
			if *securityGroupRule.Direction == "inbound" &&
				*securityGroupRule.Protocol == "tcp" {
				foundPorts.Insert(*securityGroupRule.PortMin)
			}
		case "*vpcv1.SecurityGroupRuleSecurityGroupRuleProtocolIcmp":
		case "*vpcv1.SecurityGroupRuleProtocolAny":
		case "*vpcv1.SecurityGroupRuleProtocolIndividual":
		}
	}

	missingPorts := wantedPorts.Difference(foundPorts)

	logrus.Debugf("InfraReady: foundPorts = %+v", foundPorts)
	logrus.Debugf("InfraReady: wantedPorts = %+v", wantedPorts)
	logrus.Debugf("InfraReady: wantedPorts.Difference(foundPorts) = %+v", missingPorts)

	return missingPorts, nil
}

func findMachineAddress(ctx context.Context, cl crclient.Client, key crclient.ObjectKey) (string, error) {
	powerVSMachine := &capibm.IBMPowerVSMachine{}

	// Get the machine address
	// Unfortunately https://pkg.go.dev/k8s.io/apimachinery/pkg/util/wait#PollUntilContextCancel
	// can only return a bool.  It would be nice if it could return a pointer.
	if err := wait.PollUntilContextCancel(ctx, time.Second*10,
		false,
		func(ctx context.Context) (bool, error) {
			if err := cl.Get(ctx, key, powerVSMachine); err != nil {
				return false, fmt.Errorf("failed to get PowerVS machine in PostProvision: %w", err)
			}

			for _, address := range powerVSMachine.Status.Addresses {
				if address.Type == clusterv1.MachineInternalIP {
					logrus.Debugf("PostProvision: found %s address %s", key.Name, address.Address)
					return true, nil
				}
			}

			logrus.Debugf("PostProvision: waiting for %s machine", key.Name)
			return false, nil
		}); err != nil {
		return "", err
	}

	if err := cl.Get(ctx, key, powerVSMachine); err != nil {
		return "", fmt.Errorf("failed to get PowerVS machine in PostProvision: %w", err)
	}

	for _, address := range powerVSMachine.Status.Addresses {
		if address.Type == clusterv1.MachineInternalIP {
			return address.Address, nil
		}
	}

	return "", fmt.Errorf("failed to get machine %s IP address", key.Name)
}

// PostProvision should be called to add or update PowerVS resources after provisioning has completed.
func (p Provider) PostProvision(ctx context.Context, in clusterapi.PostProvisionInput) error {
	var (
		client             *powervsconfig.Client
		vpcRegion          string
		ipAddr             string
		refServiceInstance capibm.ResourceIdentifier
		sshKeyName         string
		err                error
		instanceID         *string
		fieldType          string
	)

	// SAD: client in the Metadata struct is lowercase and therefore private
	// client = in.InstallConfig.PowerVS.client
	client, err = powervsconfig.NewClientWithEndpoints(in.InstallConfig.Config.Platform.PowerVS.ServiceEndpoints)
	if err != nil {
		return fmt.Errorf("failed to get NewClient in PostProvision: %w", err)
	}

	// We need to set the region we will eventually query inside
	vpcRegion = in.InstallConfig.Config.Platform.PowerVS.VPCRegion
	if vpcRegion == "" {
		vpcRegion, err = powervstypes.VPCRegionForPowerVSRegion(in.InstallConfig.Config.Platform.PowerVS.Region)
		if err != nil {
			return fmt.Errorf("failed to get VPC region (%s) in PostProvision: %w", vpcRegion, err)
		}
	}
	logrus.Debugf("InfraReady: vpcRegion = %s", vpcRegion)
	if err = client.SetVPCServiceURLForRegion(ctx, vpcRegion); err != nil {
		return fmt.Errorf("failed to set the VPC service region (%s) in PostProvision: %w", vpcRegion, err)
	}

	// Step 1.
	// Wait until bootstrap and master nodes have IP addresses.  This will verify
	// that the Transit Gateway and DHCP server work correctly before continuing on.

	// Get master IP addresses
	masterCount := int64(1)
	if reps := in.InstallConfig.Config.ControlPlane.Replicas; reps != nil {
		masterCount = *reps
	}
	logrus.Debugf("PostProvision: masterCount = %d", masterCount)
	for i := int64(0); i < masterCount; i++ {
		key := crclient.ObjectKey{
			Name:      fmt.Sprintf("%s-master-%d", in.InfraID, i),
			Namespace: capiutils.Namespace,
		}
		if ipAddr, err = findMachineAddress(ctx, in.Client, key); err != nil {
			return err
		}
		logrus.Debugf("PostProvision: %s ipAddr = %v", key.Name, ipAddr)
	}

	// Get the bootstrap machine from the provider
	key := crclient.ObjectKey{
		Name:      fmt.Sprintf("%s-bootstrap", in.InfraID),
		Namespace: capiutils.Namespace,
	}
	logrus.Debugf("PostProvision: machine key = %+v", key)

	// Find its address
	if ipAddr, err = findMachineAddress(ctx, in.Client, key); err != nil {
		return err
	}
	logrus.Debugf("PostProvision: ipAddr = %v", ipAddr)

	// Get information about it
	powerVSMachine := &capibm.IBMPowerVSMachine{}
	if err := in.Client.Get(ctx, key, powerVSMachine); err != nil {
		return fmt.Errorf("failed to get PowerVS bootstrap machine in PostProvision: %w", err)
	}
	logrus.Debugf("PostProvision: machine = %+v", powerVSMachine)

	// Specifically the Power Virtual Server (PVS)
	logrus.Debugf("PostProvision: machine.Spec.ServiceInstance = %+v", powerVSMachine.Spec.Workspace)
	refServiceInstance = powerVSMachine.Spec.Workspace

	// Step 2.
	// Create worker ssh key in the PVS
	if in.InstallConfig.Config.SSHKey == "" {
		return fmt.Errorf("install config's ssh key is empty?")
	}

	sshKeyName = fmt.Sprintf("%s-key", in.InfraID)

	switch {
	case refServiceInstance.ID != "":
		logrus.Debugf("PostProvision: CreateSSHKey: si id = %s, key = %s",
			refServiceInstance.ID,
			in.InstallConfig.Config.SSHKey)
		instanceID = ptr.To(refServiceInstance.ID)
		fieldType = "ID"
	case refServiceInstance.Name != "":
		logrus.Debugf("PostProvision: CreateSSHKey: si name = %s, key = %s",
			refServiceInstance.Name,
			in.InstallConfig.Config.SSHKey)
		guid, err := client.ServiceInstanceNameToGUID(ctx, refServiceInstance.Name)
		if err != nil {
			return fmt.Errorf("failed to find id for ServiceInstance name %s: %w",
				refServiceInstance.Name,
				err)
		}
		logrus.Debugf("PostProvision: CreateSSHKey: guid = %s", guid)
		instanceID = ptr.To(guid)
		fieldType = "Name"
	default:
		return fmt.Errorf("could not handle powerVSMachine.Spec.Workspace")
	}

	logrus.Debugf("InfraReady: Zone = %s", in.InstallConfig.Config.Platform.PowerVS.Zone)
	backoff := wait.Backoff{
		Duration: 15 * time.Second,
		Factor:   1.1,
		Cap:      leftInContext(ctx),
		Steps:    math.MaxInt32,
	}
	err = wait.ExponentialBackoffWithContext(ctx, backoff, func(context.Context) (bool, error) {
		err2 := client.CreateSSHKey(ctx,
			*instanceID,
			in.InstallConfig.Config.Platform.PowerVS.Zone,
			sshKeyName,
			in.InstallConfig.Config.SSHKey)
		if err2 == nil {
			return true, nil
		}
		return false, err2
	})
	if err != nil {
		return fmt.Errorf("failed to add SSH key for the workers(%s): %w", fieldType, err)
	}

	// Step 3.
	// @TODO Remove once https://github.com/kubernetes-sigs/cluster-api-provider-ibmcloud/issues/1679 is fixed
	// Add the bootstrap's IP address to the load balancer pool
	// Get the cluster from the provider so we can have what load balancers are attached
	powerVSCluster := &capibm.IBMPowerVSCluster{}
	key = crclient.ObjectKey{
		Name:      in.InfraID,
		Namespace: capiutils.Namespace,
	}
	logrus.Debugf("PostProvision: cluster key = %+v", key)
	if err = in.Client.Get(ctx, key, powerVSCluster); err != nil {
		return fmt.Errorf("failed to get PowerVS cluster in PostProvision: %w", err)
	}

	lbIntExp := regexp.MustCompile(`\b-loadbalancer-int\b$`)

	// Find the internal load balancer
	for _, loadBalancerStatus := range powerVSCluster.Status.LoadBalancers {
		lbKey := loadBalancerStatus.Name
		if !lbIntExp.MatchString(lbKey) {
			continue
		}
		logrus.Debugf("PostProvision: Found internal load balancer ID = %s, State = %s, Hostname = %s",
			loadBalancerStatus.ID,
			loadBalancerStatus.State,
			loadBalancerStatus.Hostname)

		if err = client.AddIPToLoadBalancerPool(ctx,
			loadBalancerStatus.ID,
			additionalPoolName,
			22623,
			ipAddr); err != nil {
			return fmt.Errorf("failed to add the bootstrap IP to the load balancer pool: %w", err)
		}
	}

	return nil
}

// DestroyBootstrap removes the bootstrap IP from every pool of every load balancer.
// It would otherwise stay behind as a permanently unhealthy member.
func (p Provider) DestroyBootstrap(ctx context.Context, in clusterapi.BootstrapDestroyInput) error {
	meta := in.Metadata.ClusterPlatformMetadata.PowerVS
	if meta == nil {
		return fmt.Errorf("PowerVS metadata is missing")
	}

	client, err := powervsconfig.NewClientWithEndpoints(meta.ServiceEndpoints)
	if err != nil {
		return fmt.Errorf("failed to create PowerVS client in DestroyBootstrap: %w", err)
	}

	vpcRegion := meta.VPCRegion
	if vpcRegion == "" {
		if vpcRegion, err = powervstypes.VPCRegionForPowerVSRegion(meta.Region); err != nil {
			return fmt.Errorf("failed to get VPC region for %s in DestroyBootstrap: %w", meta.Region, err)
		}
	}
	if err = client.SetVPCServiceURLForRegion(ctx, vpcRegion); err != nil {
		return fmt.Errorf("failed to set the VPC service region (%s) in DestroyBootstrap: %w", vpcRegion, err)
	}

	ipAddr, err := findMachineAddress(ctx, in.Client, crclient.ObjectKey{
		Name:      fmt.Sprintf("%s-bootstrap", in.Metadata.InfraID),
		Namespace: capiutils.Namespace,
	})
	if err != nil {
		return err
	}

	powerVSCluster := &capibm.IBMPowerVSCluster{}
	if err = in.Client.Get(ctx, crclient.ObjectKey{Name: in.Metadata.InfraID, Namespace: capiutils.Namespace}, powerVSCluster); err != nil {
		return fmt.Errorf("failed to get PowerVS cluster in DestroyBootstrap: %w", err)
	}

	for _, loadBalancerStatus := range powerVSCluster.Status.LoadBalancers {
		logrus.Debugf("DestroyBootstrap: removing bootstrap IP %s from load balancer %s", ipAddr, loadBalancerStatus.Name)
		if err = client.RemoveIPFromLoadBalancerPools(ctx, loadBalancerStatus.ID, ipAddr); err != nil {
			return fmt.Errorf("failed to remove the bootstrap IP from load balancer %s: %w", loadBalancerStatus.Name, err)
		}
	}
	return nil
}
