/*
Copyright 2018 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package scope

import (
	"context"
	"fmt"
	"time"

	"github.com/pkg/errors"
	"google.golang.org/api/compute/v1"
	kerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/utils/ptr"
	infrav1 "sigs.k8s.io/cluster-api-provider-gcp/api/v1beta1"
	"sigs.k8s.io/cluster-api-provider-gcp/cloud"
	clusterv1beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	v1beta1conditions "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/conditions"
	v1beta2conditions "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/conditions/v1beta2"
	v1beta1patch "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/patch"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	loadBalanceTrafficExternal = "EXTERNAL"
	protocolTCP                = "TCP"
	metadataKeyUserData        = "user-data"

	// defaultNetworkName is the GCP alias for a project's default network.
	defaultNetworkName = "default"
	// defaultHealthCheckPort is the default port assigned by GCP for cluster health checks
	defaultHealthCheckPort = 6443
	// defaultHealthCheckRequestPath is the default request path probed by HTTPS health checks.
	defaultHealthCheckRequestPath = "/readyz"
)

// ClusterScopeParams defines the input parameters used to create a new Scope.
type ClusterScopeParams struct {
	GCPServices
	Client     client.Client
	Cluster    *clusterv1.Cluster
	GCPCluster *infrav1.GCPCluster
}

// NewClusterScope creates a new Scope from the supplied parameters.
// This is meant to be called for each reconcile iteration.
func NewClusterScope(ctx context.Context, params ClusterScopeParams) (*ClusterScope, error) {
	if params.Cluster == nil {
		return nil, errors.New("failed to generate new scope from nil Cluster")
	}
	if params.GCPCluster == nil {
		return nil, errors.New("failed to generate new scope from nil GCPCluster")
	}

	if params.Compute == nil {
		computeSvc, err := newComputeService(ctx, params.GCPCluster.Spec.CredentialsRef, params.Client, params.GCPCluster.Spec.ServiceEndpoints)
		if err != nil {
			return nil, errors.Errorf("failed to create gcp compute client: %v", err)
		}

		params.Compute = computeSvc
	}

	if params.TagManager == nil {
		params.TagManager = newTagManager(params.GCPCluster.Spec.CredentialsRef, params.Client, params.GCPCluster.Spec.ServiceEndpoints)
	}

	helper, err := v1beta1patch.NewHelper(params.GCPCluster, params.Client)
	if err != nil {
		return nil, errors.Wrap(err, "failed to init patch helper")
	}

	return &ClusterScope{
		client:      params.Client,
		Cluster:     params.Cluster,
		GCPCluster:  params.GCPCluster,
		GCPServices: params.GCPServices,
		patchHelper: helper,
	}, nil
}

// ClusterScope defines the basic context for an actuator to operate upon.
type ClusterScope struct {
	client      client.Client
	patchHelper *v1beta1patch.Helper

	Cluster    *clusterv1.Cluster
	GCPCluster *infrav1.GCPCluster
	GCPServices
}

// ANCHOR: ClusterGetter

// Cloud returns initialized cloud.
func (s *ClusterScope) Cloud() cloud.Cloud {
	return newCloud(s.Project(), s.GCPServices)
}

// NetworkCloud returns initialized cloud.
func (s *ClusterScope) NetworkCloud() cloud.Cloud {
	return newCloud(s.NetworkProject(), s.GCPServices)
}

// Project returns the current project name.
func (s *ClusterScope) Project() string {
	return s.GCPCluster.Spec.Project
}

// NetworkProject returns the project name where network resources should exist.
// The network project defaults to the Project when one is not supplied.
func (s *ClusterScope) NetworkProject() string {
	return ptr.Deref(s.GCPCluster.Spec.Network.HostProject, s.Project())
}

// IsSharedVpc returns true If sharedVPC used else , returns false.
func (s *ClusterScope) IsSharedVpc() bool {
	return s.NetworkProject() != s.Project()
}

// Region returns the cluster region.
func (s *ClusterScope) Region() string {
	return s.GCPCluster.Spec.Region
}

// Name returns the cluster name.
func (s *ClusterScope) Name() string {
	return s.Cluster.Name
}

// Namespace returns the cluster namespace.
func (s *ClusterScope) Namespace() string {
	return s.Cluster.Namespace
}

// NetworkName returns the cluster network unique identifier.
func (s *ClusterScope) NetworkName() string {
	return ptr.Deref(s.GCPCluster.Spec.Network.Name, defaultNetworkName)
}

// NetworkMtu returns the Network MTU of 1460 which is the default, otherwise returns back what is being set.
// Mtu: Maximum Transmission Unit in bytes. The minimum value for this field is
// 1300 and the maximum value is 8896. The suggested value is 1500, which is
// the default MTU used on the Internet, or 8896 if you want to use Jumbo
// frames. If unspecified, the value defaults to 1460.
// More info
// - https://pkg.go.dev/google.golang.org/api/compute/v1#Network
// - https://cloud.google.com/vpc/docs/mtu
func (s *ClusterScope) NetworkMtu() int64 {
	if s.GCPCluster.Spec.Network.Mtu == 0 {
		return int64(1460)
	}
	return s.GCPCluster.Spec.Network.Mtu
}

// NetworkLink returns the partial URL for the network.
func (s *ClusterScope) NetworkLink() string {
	return fmt.Sprintf("projects/%s/global/networks/%s", s.NetworkProject(), s.NetworkName())
}

// Network returns the cluster network object.
func (s *ClusterScope) Network() *infrav1.Network {
	return &s.GCPCluster.Status.Network
}

// AdditionalLabels returns the cluster additional labels.
func (s *ClusterScope) AdditionalLabels() infrav1.Labels {
	return s.GCPCluster.Spec.AdditionalLabels
}

// LoadBalancer returns the LoadBalancer configuration.
func (s *ClusterScope) LoadBalancer() infrav1.LoadBalancerSpec {
	return s.GCPCluster.Spec.LoadBalancer
}

// ResourceManagerTags returns ResourceManagerTags from the scope's GCPCluster. The returned value will never be nil.
func (s *ClusterScope) ResourceManagerTags() infrav1.ResourceManagerTags {
	if len(s.GCPCluster.Spec.ResourceManagerTags) == 0 {
		s.GCPCluster.Spec.ResourceManagerTags = infrav1.ResourceManagerTags{}
	}

	return s.GCPCluster.Spec.ResourceManagerTags.DeepCopy()
}

// InstanceTagger returns the manager we use to tag instances
func (s *ClusterScope) InstanceTagger() cloud.InstanceTagger {
	return s.TagManager
}

// ControlPlaneEndpoint returns the cluster control-plane endpoint.
func (s *ClusterScope) ControlPlaneEndpoint() clusterv1.APIEndpoint {
	endpoint := clusterv1.APIEndpoint{
		Host: s.GCPCluster.Spec.ControlPlaneEndpoint.Host,
		Port: APIServerPort,
	}

	if s.Cluster.Spec.ClusterNetwork.APIServerPort != 0 {
		endpoint.Port = s.Cluster.Spec.ClusterNetwork.APIServerPort
	}

	return endpoint
}

// FailureDomains returns the cluster failure domains.
func (s *ClusterScope) FailureDomains() []string {
	failureDomains := make([]string, 0, len(s.GCPCluster.Status.FailureDomains))
	for failureDomainName := range s.GCPCluster.Status.FailureDomains {
		failureDomains = append(failureDomains, failureDomainName)
	}
	return failureDomains
}

// ANCHOR_END: ClusterGetter

// ANCHOR: ClusterSetter

// SetReady sets cluster ready status.
func (s *ClusterScope) SetReady() {
	s.GCPCluster.Status.Ready = true
}

// SetFailureDomains sets cluster failure domains.
func (s *ClusterScope) SetFailureDomains(fd clusterv1beta1.FailureDomains) {
	s.GCPCluster.Status.FailureDomains = fd
}

// SetControlPlaneEndpoint sets cluster control-plane endpoint.
func (s *ClusterScope) SetControlPlaneEndpoint(endpoint clusterv1.APIEndpoint) {
	s.GCPCluster.Spec.ControlPlaneEndpoint = clusterv1beta1.APIEndpoint{
		Host: endpoint.Host,
		Port: endpoint.Port,
	}
}

// ANCHOR_END: ClusterSetter

// ANCHOR: ClusterNetworkSpec

// NetworkSpec returns google compute network spec.
func (s *ClusterScope) NetworkSpec() *compute.Network {
	createSubnet := ptr.Deref(s.GCPCluster.Spec.Network.AutoCreateSubnetworks, true)
	network := &compute.Network{
		Name:                  s.NetworkName(),
		Description:           infrav1.ClusterTagKey(s.Name()),
		AutoCreateSubnetworks: createSubnet,
		ForceSendFields:       []string{"AutoCreateSubnetworks"},
		Mtu:                   s.NetworkMtu(),
	}

	return network
}

// NatRouterSpec returns google compute nat router spec.
func (s *ClusterScope) NatRouterSpec() *compute.Router {
	networkSpec := s.NetworkSpec()
	return &compute.Router{
		Name: fmt.Sprintf("%s-%s", networkSpec.Name, "router"),
		Nats: []*compute.RouterNat{
			{
				Name:                          fmt.Sprintf("%s-%s", networkSpec.Name, "nat"),
				NatIpAllocateOption:           "AUTO_ONLY",
				SourceSubnetworkIpRangesToNat: "ALL_SUBNETWORKS_ALL_IP_RANGES",
				MinPortsPerVm:                 s.GCPCluster.Spec.Network.MinPortsPerVM,
			},
		},
	}
}

// ANCHOR_END: ClusterNetworkSpec

// SubnetSpecs returns google compute subnets spec.
func (s *ClusterScope) SubnetSpecs() []*compute.Subnetwork {
	subnets := make([]*compute.Subnetwork, 0, len(s.GCPCluster.Spec.Network.Subnets))
	for _, subnetwork := range s.GCPCluster.Spec.Network.Subnets {
		secondaryIPRanges := make([]*compute.SubnetworkSecondaryRange, 0, len(subnetwork.SecondaryCidrBlocks))
		for rangeName, secondaryCidrBlock := range subnetwork.SecondaryCidrBlocks {
			secondaryIPRanges = append(secondaryIPRanges, &compute.SubnetworkSecondaryRange{RangeName: rangeName, IpCidrRange: secondaryCidrBlock})
		}
		subnets = append(subnets, &compute.Subnetwork{
			Name:                  subnetwork.Name,
			Region:                subnetwork.Region,
			EnableFlowLogs:        ptr.Deref(subnetwork.EnableFlowLogs, false),
			PrivateIpGoogleAccess: ptr.Deref(subnetwork.PrivateGoogleAccess, false),
			IpCidrRange:           subnetwork.CidrBlock,
			SecondaryIpRanges:     secondaryIPRanges,
			Description:           ptr.Deref(subnetwork.Description, infrav1.ClusterTagKey(s.Name())),
			Network:               s.NetworkLink(),
			Purpose:               ptr.Deref(subnetwork.Purpose, "PRIVATE_RFC_1918"),
			Role:                  "ACTIVE",
			StackType:             subnetwork.StackType,
		})
	}

	return subnets
}

// ANCHOR: ClusterFirewallSpec

// FirewallRulesSpec returns google compute firewall spec.
func (s *ClusterScope) FirewallRulesSpec() ([]*compute.Firewall, error) {
	// DefaultRulesManagement has no effect on a shared VPC: the default rules of such
	// a cluster belong to the host project and are managed outside of CAPG, so only
	// the user specified rules are reconciled.
	defaultManagement := s.GCPCluster.Spec.Network.Firewall.DefaultRulesManagement
	if s.IsSharedVpc() {
		defaultManagement = infrav1.RulesManagementUnmanaged
	}

	return createFirewallRules(s.Name(), s.NetworkLink(), defaultManagement, s.GCPCluster.Spec.Network.Firewall.FirewallRules, s.resolvePortNumber())
}

// ANCHOR_END: ClusterFirewallSpec

// ANCHOR: ClusterControlPlaneSpec

// AddressSpec returns google compute address spec.
func (s *ClusterScope) AddressSpec(lbname string) *compute.Address {
	return &compute.Address{
		Name:        fmt.Sprintf("%s-%s", s.Name(), lbname),
		AddressType: loadBalanceTrafficExternal,
		IpVersion:   "IPV4",
	}
}

// BackendServiceSpec returns google compute backend-service spec.
func (s *ClusterScope) BackendServiceSpec(lbname string) *compute.BackendService {
	return &compute.BackendService{
		Name:                fmt.Sprintf("%s-%s", s.Name(), lbname),
		LoadBalancingScheme: loadBalanceTrafficExternal,
		PortName:            "apiserver",
		Protocol:            protocolTCP,
		TimeoutSec:          int64((10 * time.Minute).Seconds()),
	}
}

// ForwardingRuleSpec returns google compute forwarding-rule spec.
func (s *ClusterScope) ForwardingRuleSpec(lbname string) *compute.ForwardingRule {
	port := int32(443)
	if s.Cluster.Spec.ClusterNetwork.APIServerPort != 0 {
		port = s.Cluster.Spec.ClusterNetwork.APIServerPort
	}
	portRange := fmt.Sprintf("%d-%d", port, port)
	return &compute.ForwardingRule{
		Name:                fmt.Sprintf("%s-%s", s.Name(), lbname),
		IPProtocol:          protocolTCP,
		LoadBalancingScheme: loadBalanceTrafficExternal,
		PortRange:           portRange,
		Labels:              s.AdditionalLabels(),
	}
}

// HealthCheckName returns the health-check resource name without validating its configuration.
func (s *ClusterScope) HealthCheckName(lbname string) string {
	return fmt.Sprintf("%s-%s", s.Name(), lbname)
}

// HealthCheckSpec returns google compute health-check spec, or an error for an unsupported protocol.
func (s *ClusterScope) HealthCheckSpec(lbname string) (*compute.HealthCheck, error) {
	checkInterval, timeout, healthy, unhealthy := int64(5), int64(5), int64(1), int64(6)
	protocol := infrav1.HealthCheckProtocolHTTPS
	requestPath := defaultHealthCheckRequestPath
	if hc := s.GCPCluster.Spec.LoadBalancer.HealthCheck; hc != nil {
		checkInterval = hc.CheckIntervalSec
		timeout = hc.TimeoutSec
		healthy = hc.HealthyThreshold
		unhealthy = hc.UnhealthyThreshold
		protocol = ptr.Deref(hc.Protocol, infrav1.HealthCheckProtocolHTTPS)
		requestPath = ptr.Deref(hc.RequestPath, defaultHealthCheckRequestPath)
	}

	healthCheck := &compute.HealthCheck{
		Name:               s.HealthCheckName(lbname),
		Type:               string(protocol),
		CheckIntervalSec:   checkInterval,
		TimeoutSec:         timeout,
		HealthyThreshold:   healthy,
		UnhealthyThreshold: unhealthy,
	}

	switch protocol {
	case infrav1.HealthCheckProtocolTCP:
		healthCheck.TcpHealthCheck = &compute.TCPHealthCheck{
			Port:              s.resolvePortNumber(),
			PortSpecification: "USE_FIXED_PORT",
		}
	case infrav1.HealthCheckProtocolHTTPS:
		healthCheck.HttpsHealthCheck = &compute.HTTPSHealthCheck{
			Port:              s.resolvePortNumber(),
			PortSpecification: "USE_FIXED_PORT",
			RequestPath:       requestPath,
		}
	default:
		return nil, fmt.Errorf("unsupported health check protocol %q", protocol)
	}

	return healthCheck, nil
}

// InstanceGroupSpec returns google compute instance-group spec.
func (s *ClusterScope) InstanceGroupSpec(zone string) *compute.InstanceGroup {
	tag := ptr.Deref(s.GCPCluster.Spec.LoadBalancer.APIServerInstanceGroupTagOverride, infrav1.APIServerRoleTagValue)
	return &compute.InstanceGroup{
		Name: fmt.Sprintf("%s-%s-%s", s.Name(), tag, zone),
		NamedPorts: []*compute.NamedPort{
			{
				Name: "apiserver",
				Port: s.resolvePortNumber(),
			},
		},
	}
}

// resolvePortNumber this centralises resolving the port number for a health check, first from the
// scope and then a default value
func (s *ClusterScope) resolvePortNumber() int64 {
	return int64(ptr.Deref(s.GCPCluster.Spec.Network.LoadBalancerBackendPort, defaultHealthCheckPort))
}

// TargetTCPProxySpec returns google compute target-tcp-proxy spec.
func (s *ClusterScope) TargetTCPProxySpec() *compute.TargetTcpProxy {
	return &compute.TargetTcpProxy{
		Name:        fmt.Sprintf("%s-%s", s.Name(), infrav1.APIServerRoleTagValue),
		ProxyHeader: "NONE",
	}
}

// ANCHOR_END: ClusterControlPlaneSpec

// ConditionSetter returns a v1beta1 condition setter for this scope.
func (s *ClusterScope) ConditionSetter() v1beta1conditions.Setter {
	return s.GCPCluster
}

// V1Beta2ConditionSetter returns a v1beta2 condition setter for this scope.
func (s *ClusterScope) V1Beta2ConditionSetter() v1beta2conditions.Setter {
	return s.GCPCluster
}

// PatchObject persists the cluster configuration and status.
func (s *ClusterScope) PatchObject(ctx context.Context) error {
	return s.patchHelper.Patch(
		ctx,
		s.GCPCluster,
		v1beta1patch.WithOwnedConditions{Conditions: []clusterv1beta1.ConditionType{
			infrav1.GCPClusterReadyCondition,
			infrav1.GCPClusterNetworkReadyCondition,
			infrav1.GCPClusterSubnetsReadyCondition,
			infrav1.GCPClusterFirewallRulesReadyCondition,
			infrav1.GCPClusterLoadBalancerReadyCondition,
		}},
		v1beta1patch.WithOwnedV1Beta2Conditions{Conditions: []string{
			infrav1.GCPClusterReadyCondition,
			infrav1.GCPClusterNetworkReadyCondition,
			infrav1.GCPClusterSubnetsReadyCondition,
			infrav1.GCPClusterFirewallRulesReadyCondition,
			infrav1.GCPClusterLoadBalancerReadyCondition,
		}},
	)
}

// Close closes the current scope persisting the cluster configuration and status.
func (s *ClusterScope) Close(ctx context.Context) error {
	errList := []error{
		s.CloseClients(), s.PatchObject(ctx),
	}
	return kerrors.NewAggregate(errList)
}

// CloseClients closes clients without patching any objects
func (s *ClusterScope) CloseClients() error {
	if s.TagManager == nil {
		return nil
	}
	return s.TagManager.Close()
}
