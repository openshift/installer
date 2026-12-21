/*
Copyright 2023 The Kubernetes Authors.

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

	kerrors "k8s.io/apimachinery/pkg/util/errors"
	"sigs.k8s.io/cluster-api-provider-gcp/cloud"
	"sigs.k8s.io/cluster-api-provider-gcp/cloud/services/shared"
	"sigs.k8s.io/cluster-api-provider-gcp/util/location"

	container "cloud.google.com/go/container/apiv1"
	"github.com/pkg/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	infrav1exp "sigs.k8s.io/cluster-api-provider-gcp/exp/api/v1beta1"
	clusterv1beta1 "sigs.k8s.io/cluster-api/api/core/v1beta1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	v1beta1conditions "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/conditions"
	v1beta2conditions "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/conditions/v1beta2"
	v1beta1patch "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/patch"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// APIServerPort is the port of the GKE api server.
	APIServerPort = 443
)

// ManagedControlPlaneScopeParams defines the input parameters used to create a new Scope.
type ManagedControlPlaneScopeParams struct {
	TokenClient            *TokenClient
	ManagedClusterClient   *container.ClusterManagerClient
	TagManager             *shared.TagManager
	Client                 client.Client
	Cluster                *clusterv1.Cluster
	GCPManagedCluster      *infrav1exp.GCPManagedCluster
	GCPManagedControlPlane *infrav1exp.GCPManagedControlPlane
	Resolver               location.Resolving
}

// NewManagedControlPlaneScope creates a new Scope from the supplied parameters.
// This is meant to be called for each reconcile iteration.
func NewManagedControlPlaneScope(ctx context.Context, params ManagedControlPlaneScopeParams) (*ManagedControlPlaneScope, error) {
	if params.Cluster == nil {
		return nil, errors.New("failed to generate new scope from nil Cluster")
	}
	if params.GCPManagedCluster == nil {
		return nil, errors.New("failed to generate new scope from nil GCPManagedCluster")
	}
	if params.GCPManagedControlPlane == nil {
		return nil, errors.New("failed to generate new scope from nil GCPManagedControlPlane")
	}

	if params.ManagedClusterClient == nil {
		managedClusterClient, err := newClusterManagerClient(ctx, params.GCPManagedCluster.Spec.CredentialsRef, params.Client, params.GCPManagedCluster.Spec.ServiceEndpoints)
		if err != nil {
			return nil, errors.Errorf("failed to create gcp managed cluster client: %v", err)
		}
		params.ManagedClusterClient = managedClusterClient
	}
	if params.TagManager == nil {
		params.TagManager = newGKETagManager(params.GCPManagedCluster.Spec.CredentialsRef, params.Client, params.GCPManagedControlPlane.Spec.Location, params.GCPManagedCluster.Spec.ServiceEndpoints)
	}
	if params.TokenClient == nil {
		tokenClient, err := NewTokenClient(ctx, params.GCPManagedCluster.Spec.CredentialsRef, params.Client)
		if err != nil {
			return nil, errors.Errorf("failed to create gcp token client: %v", err)
		}
		params.TokenClient = &tokenClient
	}
	if params.Resolver == nil {
		resolver, err := NewResolver(ctx, params.GCPManagedCluster.Spec.CredentialsRef, params.Client, params.GCPManagedCluster.Spec.ServiceEndpoints)
		if err != nil {
			return nil, errors.Wrap(err, "failed to create location resolver")
		}
		defer resolver.Close()
		params.Resolver = resolver
	}

	resolvedLocation, err := params.Resolver.Resolve(ctx, params.GCPManagedControlPlane.Spec.Project, params.GCPManagedControlPlane.Spec.Location)
	if err != nil {
		return nil, errors.Wrap(err, "failed to resolve location")
	}

	helper, err := v1beta1patch.NewHelper(params.GCPManagedControlPlane, params.Client)
	if err != nil {
		return nil, errors.Wrap(err, "failed to init patch helper")
	}

	return &ManagedControlPlaneScope{
		client:                 params.Client,
		Cluster:                params.Cluster,
		GCPManagedCluster:      params.GCPManagedCluster,
		GCPManagedControlPlane: params.GCPManagedControlPlane,
		mcClient:               params.ManagedClusterClient,
		tagManager:             params.TagManager,
		tokenClient:            *params.TokenClient,
		patchHelper:            helper,
		ResolvedLocation:       *resolvedLocation,
	}, nil
}

// ManagedControlPlaneScope defines the basic context for an actuator to operate upon.
type ManagedControlPlaneScope struct {
	client      client.Client
	patchHelper *v1beta1patch.Helper

	Cluster                *clusterv1.Cluster
	GCPManagedCluster      *infrav1exp.GCPManagedCluster
	GCPManagedControlPlane *infrav1exp.GCPManagedControlPlane
	mcClient               *container.ClusterManagerClient
	tagManager             *shared.TagManager
	tokenClient            TokenClient
	ResolvedLocation       location.ResolvedLocation

	AllMachinePools        []clusterv1.MachinePool
	AllManagedMachinePools []infrav1exp.GCPManagedMachinePool
}

// PatchObject persists the managed control plane configuration and status.
func (s *ManagedControlPlaneScope) PatchObject(ctx context.Context) error {
	return s.patchHelper.Patch(
		ctx,
		s.GCPManagedControlPlane,
		v1beta1patch.WithOwnedConditions{Conditions: []clusterv1beta1.ConditionType{
			infrav1exp.GKEControlPlaneReadyCondition,
			infrav1exp.GKEControlPlaneCreatingCondition,
			infrav1exp.GKEControlPlaneUpdatingCondition,
			infrav1exp.GKEControlPlaneDeletingCondition,
		}},
		v1beta1patch.WithOwnedV1Beta2Conditions{Conditions: []string{
			string(infrav1exp.GKEControlPlaneReadyCondition),
			string(infrav1exp.GKEControlPlaneCreatingCondition),
			string(infrav1exp.GKEControlPlaneUpdatingCondition),
			string(infrav1exp.GKEControlPlaneDeletingCondition),
		}},
	)
}

// Close closes the current scope persisting the managed control plane configuration and status.
func (s *ManagedControlPlaneScope) Close(ctx context.Context) error {
	errList := []error{s.mcClient.Close()}

	if s.tagManager != nil {
		errList = append(errList, s.tagManager.Close())
	}

	errList = append(errList, s.PatchObject(ctx))

	return kerrors.NewAggregate(errList)
}

// ConditionSetter returns a v1beta1 condition setter for this scope.
func (s *ManagedControlPlaneScope) ConditionSetter() v1beta1conditions.Setter {
	return s.GCPManagedControlPlane
}

// V1Beta2ConditionSetter returns a v1beta2 condition setter for this scope.
func (s *ManagedControlPlaneScope) V1Beta2ConditionSetter() v1beta2conditions.Setter {
	return s.GCPManagedControlPlane
}

// Client returns a k8s client.
func (s *ManagedControlPlaneScope) Client() client.Client {
	return s.client
}

// ManagedControlPlaneClient returns a client used to interact with GKE.
func (s *ManagedControlPlaneScope) ManagedControlPlaneClient() *container.ClusterManagerClient {
	return s.mcClient
}

// ClusterTagger returns a client used to tag clusters
func (s *ManagedControlPlaneScope) ClusterTagger() cloud.ClusterTagger {
	return s.tagManager
}

// TokenClient returns the client used to mint short-lived access tokens
// for the GCP identity configured for this control plane.
func (s *ManagedControlPlaneScope) TokenClient() TokenClient {
	return s.tokenClient
}

// GetAllNodePools gets all node pools for the control plane.
func (s *ManagedControlPlaneScope) GetAllNodePools(ctx context.Context) ([]infrav1exp.GCPManagedMachinePool, []clusterv1.MachinePool, error) {
	if len(s.AllManagedMachinePools) == 0 {
		listOptions := []client.ListOption{
			client.InNamespace(s.GCPManagedControlPlane.Namespace),
			client.MatchingLabels(map[string]string{clusterv1.ClusterNameLabel: s.Cluster.Name}),
		}

		machinePoolList := &clusterv1.MachinePoolList{}
		if err := s.client.List(ctx, machinePoolList, listOptions...); err != nil {
			return nil, nil, err
		}

		s.AllMachinePools = machinePoolList.Items
		s.AllManagedMachinePools = []infrav1exp.GCPManagedMachinePool{}
		for _, machinePool := range s.AllMachinePools {
			managedMachinePool := infrav1exp.GCPManagedMachinePool{
				ObjectMeta: metav1.ObjectMeta{
					Name:      machinePool.Spec.Template.Spec.InfrastructureRef.Name,
					Namespace: machinePool.GetNamespace(),
				},
			}
			if err := s.client.Get(ctx, client.ObjectKeyFromObject(&managedMachinePool), &managedMachinePool); err != nil {
				return nil, nil, fmt.Errorf("getting GCPManagedMachinePool %s for MachinePool %s: %w", managedMachinePool.GetName(), machinePool.GetName(), err)
			}
			s.AllManagedMachinePools = append(s.AllManagedMachinePools, managedMachinePool)
		}
	}

	return s.AllManagedMachinePools, s.AllMachinePools, nil
}

// Region returns the region of the GKE cluster.
func (s *ManagedControlPlaneScope) Region() string {
	return s.ResolvedLocation.Region
}

// IsRegional returns if the GKE cluster is a regional cluster.
func (s *ManagedControlPlaneScope) IsRegional() bool {
	return s.ResolvedLocation.Regional
}

// ValidateLocation checks both that the regions of the cluster and control plane match and that we don't try to
// use Autopilot with a Zonal cluster
func (s *ManagedControlPlaneScope) ValidateLocation() (reason, message string) {
	controlPlaneRegion := s.Region()
	clusterRegion := s.GCPManagedCluster.Spec.Region
	if controlPlaneRegion != clusterRegion {
		return infrav1exp.GKEControlPlaneRegionMismatchReason, fmt.Sprintf("control plane in region %s, while cluster in region %s", controlPlaneRegion, clusterRegion)
	}
	zonal := !s.IsRegional()
	autopilotEnabled := s.GCPManagedControlPlane.Spec.EnableAutopilot
	if zonal && autopilotEnabled {
		return infrav1exp.GKEControlPlaneAutopilotRequiresRegionalReason, "an Autopilot enabled cluster cannot also be zonal"
	}
	return "", ""
}

// ClusterLocation returns the location of the cluster.
func (s *ManagedControlPlaneScope) ClusterLocation() string {
	return fmt.Sprintf("projects/%s/locations/%s", s.GCPManagedControlPlane.Spec.Project, s.GCPManagedControlPlane.Spec.Location)
}

// ClusterFullName returns the full name of the cluster.
func (s *ManagedControlPlaneScope) ClusterFullName() string {
	return fmt.Sprintf("%s/clusters/%s", s.ClusterLocation(), s.GCPManagedControlPlane.Spec.ClusterName)
}

// ClusterName returns the name of the cluster.
func (s *ManagedControlPlaneScope) ClusterName() string {
	return s.GCPManagedControlPlane.Spec.ClusterName
}

// SetEndpoint sets the Endpoint of GCPManagedControlPlane.
func (s *ManagedControlPlaneScope) SetEndpoint(host string) {
	s.GCPManagedControlPlane.Spec.Endpoint = clusterv1beta1.APIEndpoint{
		Host: host,
		Port: APIServerPort,
	}
}

// IsAutopilotCluster returns true if this is an autopilot cluster.
func (s *ManagedControlPlaneScope) IsAutopilotCluster() bool {
	return s.GCPManagedControlPlane.Spec.EnableAutopilot
}

// GetControlPlaneVersion returns the control plane version from the specification.
func (s *ManagedControlPlaneScope) GetControlPlaneVersion() *string {
	if s.GCPManagedControlPlane.Spec.Version != nil {
		return s.GCPManagedControlPlane.Spec.Version
	}
	if s.GCPManagedControlPlane.Spec.ControlPlaneVersion != nil {
		return s.GCPManagedControlPlane.Spec.ControlPlaneVersion
	}
	return nil
}
