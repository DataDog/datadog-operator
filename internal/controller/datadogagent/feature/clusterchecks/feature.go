// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package clusterchecks

import (
	"encoding/json"
	"fmt"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/objects"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object"
	cilium "github.com/DataDog/datadog-operator/pkg/cilium/v1"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/comparison"
)

func init() {
	err := feature.Register(feature.ClusterChecksIDType, buildClusterChecksFeature)
	if err != nil {
		panic(err)
	}
}

type clusterChecksFeature struct {
	useClusterCheckRunners bool
	runnersOrGroupsEnabled bool
	owner                  metav1.Object

	createKubernetesNetworkPolicy bool
	createCiliumNetworkPolicy     bool

	customConfigAnnotationKey   string
	customConfigAnnotationValue string

	runnerGroups          string
	activatedRunnerGroups []string

	logger logr.Logger
}

func buildClusterChecksFeature(options *feature.Options) feature.Feature {
	feature := &clusterChecksFeature{}
	if options != nil {
		feature.logger = options.Logger
		feature.activatedRunnerGroups = options.ActivatedClusterChecksRunnerGroups
	}
	return feature
}

// ID returns the ID of the Feature
func (f *clusterChecksFeature) ID() feature.IDType {
	return feature.ClusterChecksIDType
}

func (f *clusterChecksFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ *v2alpha1.RemoteConfigConfiguration) (reqComp feature.RequiredComponents) {
	if apiutils.BoolValue(ddaSpec.Features.ClusterChecks.Enabled) {
		f.updateConfigHash(dda, ddaSpec)
		f.owner = dda

		if enabled, flavor := constants.IsNetworkPolicyEnabled(ddaSpec); enabled {
			if flavor == v2alpha1.NetworkPolicyFlavorCilium {
				f.createCiliumNetworkPolicy = true
			} else {
				f.createKubernetesNetworkPolicy = true
			}
		}

		f.useClusterCheckRunners = apiutils.BoolValue(ddaSpec.Features.ClusterChecks.UseClusterChecksRunners)
		// Skipped groups are logged by the runner groups reconciler.
		runnerGroups, _ := componentccr.Groups(dda, ddaSpec)
		f.runnersOrGroupsEnabled = f.useClusterCheckRunners || len(runnerGroups) > 0
		f.logUncheckedDataPlaneConfig(ddaSpec, runnerGroups)
		// The Cluster Agent holds a claimed check until its group has a runner, so it only learns about active groups.
		activeGroups, _ := componentccr.ActiveGroups(dda, ddaSpec, f.activatedRunnerGroups)
		var err error
		if f.runnerGroups, err = runnerGroupsJSON(activeGroups); err != nil {
			f.logger.Error(err, "cannot pass the cluster checks runner groups to the Cluster Agent")
		}
		reqComp = feature.RequiredComponents{
			Agent: feature.RequiredComponent{
				IsRequired: new(true),
				Containers: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName},
			},
			ClusterAgent: feature.RequiredComponent{
				IsRequired: new(true),
				Containers: []apicommon.AgentContainerName{apicommon.ClusterAgentContainerName},
			},
			ClusterChecksRunner: feature.RequiredComponent{
				// Only the default runners: the DDAI reconciler creates runner group Deployments.
				IsRequired: &f.useClusterCheckRunners,
				Containers: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName},
			},
		}
	}

	return reqComp
}

// logUncheckedDataPlaneConfig logs the runners whose custom datadog.yaml is a referenced ConfigMap: the Operator can't
// check it for data_plane.enabled, so its explicit DD_DATA_PLANE_ENABLED=false overrides the file.
func (f *clusterChecksFeature) logUncheckedDataPlaneConfig(ddaSpec *v2alpha1.DatadogAgentSpec, runnerGroups []componentccr.Group) {
	const msg = "Setting DD_DATA_PLANE_ENABLED=false on the cluster checks runner; data_plane.enabled in the datadog.yaml ConfigMap can't be checked and is overridden. Set DD_DATA_PLANE_ENABLED in the runner env to change it."
	if f.useClusterCheckRunners && common.DataPlaneCustomConfigUnchecked(ddaSpec.Override[v2alpha1.ClusterChecksRunnerComponentName]) {
		f.logger.V(1).Info(msg)
	}
	for _, group := range runnerGroups {
		if common.DataPlaneCustomConfigUnchecked(componentccr.GroupDatadogYAMLOverride(ddaSpec, group)) {
			f.logger.V(1).Info(msg, "clusterChecksRunnerGroup", group.Name)
		}
	}
}

func (f *clusterChecksFeature) ManageDependencies(managers feature.ResourceManagers) error {
	policyName, podSelector := objects.GetNetworkPolicyMetadata(f.owner, v2alpha1.ClusterAgentComponentName)
	_, ccrPodSelector := objects.GetNetworkPolicyMetadata(f.owner, v2alpha1.ClusterChecksRunnerComponentName)
	if f.createKubernetesNetworkPolicy {
		ingressRules := []netv1.NetworkPolicyIngressRule{
			{
				Ports: []netv1.NetworkPolicyPort{
					{
						Port: &intstr.IntOrString{
							Type:   intstr.Int,
							IntVal: common.DefaultClusterAgentServicePort,
						},
					},
				},
				From: []netv1.NetworkPolicyPeer{
					{
						PodSelector: &ccrPodSelector,
					},
				},
			},
		}
		return managers.NetworkPolicyManager().AddKubernetesNetworkPolicy(
			policyName,
			f.owner.GetNamespace(),
			podSelector,
			nil,
			ingressRules,
			nil,
		)
	} else if f.createCiliumNetworkPolicy {
		policySpecs := []cilium.NetworkPolicySpec{
			{
				Description:      "Ingress from cluster workers",
				EndpointSelector: podSelector,
				Ingress: []cilium.IngressRule{
					{
						FromEndpoints: []metav1.LabelSelector{ccrPodSelector},
						ToPorts: []cilium.PortRule{
							{
								Ports: []cilium.PortProtocol{
									{
										Port:     "5005",
										Protocol: cilium.ProtocolTCP,
									},
								},
							},
						},
					},
				},
			},
		}
		return managers.CiliumPolicyManager().AddCiliumPolicy(policyName, f.owner.GetNamespace(), policySpecs)
	}

	return nil
}

func (f *clusterChecksFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	managers.EnvVar().AddEnvVarToContainer(
		apicommon.ClusterAgentContainerName,
		&corev1.EnvVar{
			Name:  DDClusterChecksEnabled,
			Value: "true",
		},
	)

	managers.EnvVar().AddEnvVarToContainer(
		apicommon.ClusterAgentContainerName,
		&corev1.EnvVar{
			Name:  DDExtraConfigProviders,
			Value: kubeServicesAndEndpointsConfigProviders,
		},
	)

	managers.EnvVar().AddEnvVarToContainer(
		apicommon.ClusterAgentContainerName,
		&corev1.EnvVar{
			Name:  DDExtraListeners,
			Value: kubeServicesAndEndpointsListeners,
		},
	)

	if f.runnerGroups != "" {
		managers.EnvVar().AddEnvVarToContainer(
			apicommon.ClusterAgentContainerName,
			&corev1.EnvVar{
				Name:  DDClusterChecksRunnerGroups,
				Value: f.runnerGroups,
			},
		)
	}

	if f.customConfigAnnotationKey != "" && f.customConfigAnnotationValue != "" {
		managers.Annotation().AddAnnotation(f.customConfigAnnotationKey, f.customConfigAnnotationValue)
	}

	return nil
}

// ManageSingleContainerNodeAgent allows a feature to configure the Agent container for the Node Agent's corev1.PodTemplateSpec
// if SingleContainerStrategy is enabled and can be used with the configured feature set.
// It should do nothing if the feature doesn't need to configure it.
func (f *clusterChecksFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	f.manageNodeAgent(apicommon.UnprivilegedSingleAgentContainerName, managers)
	return nil
}

func (f *clusterChecksFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	f.manageNodeAgent(apicommon.CoreAgentContainerName, managers)
	return nil
}

func (f *clusterChecksFeature) manageNodeAgent(agentContainerName apicommon.AgentContainerName, managers feature.PodTemplateManagers) error {
	if f.useClusterCheckRunners {
		managers.EnvVar().AddEnvVarToContainer(
			agentContainerName,
			&corev1.EnvVar{
				Name:  DDExtraConfigProviders,
				Value: endpointsChecksConfigProvider,
			},
		)
	} else {
		managers.EnvVar().AddEnvVarToContainer(
			agentContainerName,
			&corev1.EnvVar{
				Name:  DDExtraConfigProviders,
				Value: clusterAndEndpointsConfigProviders,
			},
		)
	}

	return nil
}

func (f *clusterChecksFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	if f.runnersOrGroupsEnabled {
		managers.EnvVar().AddEnvVarToContainer(
			apicommon.ClusterChecksRunnersContainerName,
			&corev1.EnvVar{
				Name:  DDClusterChecksEnabled,
				Value: "true",
			},
		)

		managers.EnvVar().AddEnvVarToContainer(
			apicommon.ClusterChecksRunnersContainerName,
			&corev1.EnvVar{
				Name:  DDExtraConfigProviders,
				Value: clusterChecksConfigProvider,
			},
		)
	}

	return nil
}

type runnerGroupClaim struct {
	Name   string   `json:"name"`
	Checks []string `json:"checks"`
}

// runnerGroupsJSON returns the Cluster Agent's cluster_checks.runner_groups value, or "" without groups.
func runnerGroupsJSON(groups []componentccr.Group) (string, error) {
	if len(groups) == 0 {
		return "", nil
	}
	claims := make([]runnerGroupClaim, 0, len(groups))
	for _, group := range groups {
		claims = append(claims, runnerGroupClaim{Name: group.Name, Checks: group.Checks})
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("cannot encode cluster checks runner groups: %w", err)
	}
	return string(raw), nil
}

func (f *clusterChecksFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *clusterChecksFeature) updateConfigHash(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) {
	hash, err := comparison.GenerateMD5ForSpec(ddaSpec.Features.ClusterChecks)
	if err != nil {
		f.logger.Error(err, "couldn't generate hash for cluster checks config")
	} else {
		f.logger.V(2).Info("created cluster checks", "hash", hash)
	}
	f.customConfigAnnotationValue = hash
	f.customConfigAnnotationKey = object.GetChecksumAnnotationKey(feature.ClusterChecksIDType)
}
