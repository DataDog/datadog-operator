// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package dataplane

import (
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/merger"
)

func init() {
	err := feature.Register(feature.DataPlaneIDType, buildDataPlaneFeature)
	if err != nil {
		panic(err)
	}
}

func buildDataPlaneFeature(options *feature.Options) feature.Feature {
	f := &dataPlaneFeature{}

	if options != nil {
		f.logger = options.Logger
		f.defaultEnabled = options.DefaultDataPlaneEnabled
	}

	return f
}

type dataPlaneFeature struct {
	logger logr.Logger

	defaultEnabled   bool
	enabled          bool
	dogstatsdEnabled bool
	// setDisabled is true when the Data Plane is off and the Core Agent must be told so explicitly, so that an Agent
	// default (e.g. the image entrypoint that also starts the Data Plane) cannot turn it on against the Operator.
	setDisabled bool
}

// ID returns the ID of the Feature
func (f *dataPlaneFeature) ID() feature.IDType {
	return feature.DataPlaneIDType
}

// Configure is used to configure the feature from a v2alpha1.DatadogAgent instance.
func (f *dataPlaneFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ *v2alpha1.RemoteConfigConfiguration) feature.RequiredComponents {
	// Check if the deprecated annotation is being used, and log a warning if so.
	if featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnableADPAnnotation) ||
		featureutils.HasFeatureDisableAnnotation(dda, featureutils.EnableADPAnnotation) {
		f.logger.Info("DEPRECATION WARNING: annotation 'agent.datadoghq.com/adp-enabled' is deprecated; use 'spec.features.dataPlane.enabled' instead")
	}

	enabled, reason := featureutils.ResolveDataPlane(dda, ddaSpec, f.defaultEnabled)
	f.logger.V(1).Info("Resolved Data Plane", "enabled", enabled, "reason", reason)
	f.enabled = enabled
	f.dogstatsdEnabled = featureutils.IsDataPlaneDogstatsdEnabled(ddaSpec)

	var reqComp feature.RequiredComponents

	if f.enabled {
		reqComp.Agent = feature.RequiredComponent{
			IsRequired: &f.enabled,
			Containers: []apicommon.AgentContainerName{apicommon.AgentDataPlaneContainerName},
		}
	} else if featureutils.AgentSupportsDataPlaneConfig(ddaSpec) && !dataPlaneEnabledSetInCustomConfig(ddaSpec) {
		// A disabled Data Plane still configures the Core Agent, without requiring it.
		f.setDisabled = true
		reqComp.Agent = feature.RequiredComponent{
			Containers: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName},
		}
	}

	return reqComp
}

// dataPlaneEnabledSetInCustomConfig reports whether the node Agent's custom `datadog.yaml` sets `data_plane.enabled`.
// The environment variable would override it, so the Operator leaves the user's setting alone. A `datadog.yaml` in a
// referenced ConfigMap can't be read from the spec and is not considered.
func dataPlaneEnabledSetInCustomConfig(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	nodeAgent := ddaSpec.Override[v2alpha1.NodeAgentComponentName]
	if nodeAgent == nil {
		return false
	}
	customConfig, ok := nodeAgent.CustomConfigurations[v2alpha1.AgentGeneralConfigFile]
	if !ok || customConfig.ConfigData == nil {
		return false
	}
	config := map[string]any{}
	if err := yaml.Unmarshal([]byte(*customConfig.ConfigData), &config); err != nil {
		return false
	}
	dataPlane, ok := config["data_plane"].(map[string]any)
	if !ok {
		return false
	}
	_, found := dataPlane["enabled"]
	return found
}

// ManageDependencies allows a feature to manage its dependencies.
// Feature's dependencies should be added in the store.
func (f *dataPlaneFeature) ManageDependencies(managers feature.ResourceManagers) error {
	return nil
}

// ManageClusterAgent allows a feature to configure the ClusterAgent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *dataPlaneFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	return nil
}

// ManageSingleContainerNodeAgent allows a feature to configure the Agent container for the Node Agent's corev1.PodTemplateSpec
// if SingleContainerStrategy is enabled and can be used with the configured feature set.
// It should do nothing if the feature doesn't need to configure it.
func (f *dataPlaneFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	return f.manageNodeAgent(managers, apicommon.UnprivilegedSingleAgentContainerName, apicommon.UnprivilegedSingleAgentContainerName)
}

// ManageNodeAgent allows a feature to configure the Node Agent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *dataPlaneFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	return f.manageNodeAgent(managers, apicommon.CoreAgentContainerName, apicommon.AgentDataPlaneContainerName)
}

func (f *dataPlaneFeature) manageNodeAgent(managers feature.PodTemplateManagers, coreContainer, dataPlaneContainer apicommon.AgentContainerName) error {
	if !f.enabled {
		if f.setDisabled {
			// Keep a value the user already set through `spec.global.env`. Component and container overrides are
			// applied after features, so they win anyway.
			_ = managers.EnvVar().AddEnvVarToContainerWithMergeFunc(coreContainer, &corev1.EnvVar{
				Name:  common.DDDataPlaneEnabled,
				Value: "false",
			}, merger.IgnoreNewEnvVarMergeFunction)
		}
		return nil
	}

	// Core Agent delegates the selected pipelines to ADP. In the single-container strategy,
	// both processes inherit these settings from the shared container environment.
	managers.EnvVar().AddEnvVarToContainer(coreContainer, &corev1.EnvVar{
		Name:  common.DDDataPlaneEnabled,
		Value: "true",
	})
	managers.EnvVar().AddEnvVarToContainer(dataPlaneContainer, &corev1.EnvVar{
		Name:  common.DDDataPlaneRemoteAgentEnabled,
		Value: "true",
	})
	managers.EnvVar().AddEnvVarToContainer(dataPlaneContainer, &corev1.EnvVar{
		Name:  common.DDDataPlaneUseNewConfigStreamEndpoint,
		Value: "true",
	})

	if f.dogstatsdEnabled {
		managers.EnvVar().AddEnvVarToContainer(coreContainer, &corev1.EnvVar{
			Name:  common.DDDataPlaneDogstatsdEnabled,
			Value: "true",
		})
	}

	return nil
}

// ManageClusterChecksRunner allows a feature to configure the ClusterChecksRunner's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *dataPlaneFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *dataPlaneFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return nil
}
