// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package kueue

import (
	"fmt"
	"slices"
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/volume"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/loglimit"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

func init() {
	err := feature.Register(feature.KueueIDType, buildKueueFeature)
	if err != nil {
		panic(err)
	}
}

func buildKueueFeature(options *feature.Options) feature.Feature {
	kueueFeat := &kueueFeature{}

	if options != nil {
		kueueFeat.logger = options.Logger
	}
	return kueueFeat
}

type kueueFeature struct {
	// checkEnabled is false when cluster checks are disabled: the Kueue check can
	// only be scheduled as an endpoints check, so only the Cluster Agent metadata
	// collection is enabled.
	checkEnabled          bool
	collectWorkloadEvents bool
	// clusterAgentEvents is true when the Cluster Agent leader emits the Workload events.
	clusterAgentEvents bool
	// gpuTopology is set when the Cluster Agent reports the GPU topology of the Kueue TAS flavors.
	gpuTopology      *featureutils.GPUTopologyConfig
	serviceName      string
	serviceNamespace string

	clusterAgentServiceAccountName string
	agentServiceAccountName        string

	owner         metav1.Object
	customConfig  *v2alpha1.CustomConfig
	configMapName string

	logger logr.Logger
}

// kueueConfig is experimental and deliberately absent from the DatadogAgent CRD.
// The annotation can be changed without committing to a stable API shape.
type kueueConfig struct {
	CollectWorkloadEvents *bool `json:"collectWorkloadEvents,omitempty"`
	// ClusterAgentEvents makes the Cluster Agent leader emit the Workload events
	// (job_scheduler_events check) and turns them off in the node Agent check.
	ClusterAgentEvents *bool                  `json:"clusterAgentEvents,omitempty"`
	MetricsService     *kueueMetricsService   `json:"metricsService,omitempty"`
	Conf               *v2alpha1.CustomConfig `json:"conf,omitempty"`
}

type kueueMetricsService struct {
	Name      *string `json:"name,omitempty"`
	Namespace *string `json:"namespace,omitempty"`
}

func (svc *kueueMetricsService) validate() error {
	if svc == nil {
		return nil
	}
	for _, field := range []struct {
		name  string
		value *string
	}{
		{name: "name", value: svc.Name},
		{name: "namespace", value: svc.Namespace},
	} {
		if field.value == nil {
			continue
		}
		if errs := validation.IsDNS1123Label(*field.value); len(errs) != 0 {
			return fmt.Errorf("invalid metricsService.%s %q: %s", field.name, *field.value, strings.Join(errs, ", "))
		}
	}
	return nil
}

func (config *kueueConfig) validate() error {
	if err := config.MetricsService.validate(); err != nil {
		return err
	}
	if config.Conf == nil || config.Conf.ConfigMap == nil {
		return nil
	}
	for i, item := range config.Conf.ConfigMap.Items {
		if item.Key == "" || item.Path == "" {
			return fmt.Errorf("conf.configMap.items[%d] requires both key and path", i)
		}
	}
	return nil
}

// ID returns the ID of the Feature
func (f *kueueFeature) ID() feature.IDType {
	return feature.KueueIDType
}

// Configure is used to configure the feature from a v2alpha1.DatadogAgent instance.
func (f *kueueFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ *v2alpha1.RemoteConfigConfiguration) (reqComp feature.RequiredComponents) {
	f.owner = dda

	if !featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnableKueueAnnotation) {
		return reqComp
	}
	var kueue kueueConfig
	if raw, ok := featureutils.GetFeatureConfigAnnotation(dda, featureutils.KueueConfigAnnotation); ok {
		if err := featureutils.DecodeStrictJSON(raw, &kueue); err != nil {
			f.logger.Error(err, "invalid Kueue configuration annotation")
			return reqComp
		}
	}
	if err := kueue.validate(); err != nil {
		f.logger.Error(err, "invalid Kueue configuration annotation")
		return reqComp
	}

	clusterAgentVersion := common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.ClusterAgentComponentName)
	if !utils.IsAboveMinVersion(clusterAgentVersion, kueueMinVersion, nil) {
		loglimit.Throttle(f.logger).Info("Kueue feature needs a newer Cluster Agent; not enabling it",
			"version", clusterAgentVersion, "minVersion", kueueMinVersion)
		return reqComp
	}

	reqComp.ClusterAgent.IsRequired = new(true)
	reqComp.ClusterAgent.Containers = []apicommon.AgentContainerName{apicommon.ClusterAgentContainerName}
	f.clusterAgentEvents = f.useClusterAgentEvents(kueue, clusterAgentVersion)
	f.gpuTopology = featureutils.ResolveGPUTopologyConfig(f.logger, dda, clusterAgentVersion)
	f.clusterAgentServiceAccountName = constants.GetClusterAgentServiceAccount(dda.GetName(), ddaSpec)

	if !constants.IsClusterChecksEnabled(ddaSpec) {
		loglimit.Throttle(f.logger).Info("Kueue check requires features.clusterChecks.enabled; only Kueue metadata collection is enabled in the Cluster Agent")
		return reqComp
	}

	agentVersion := common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName)
	if !utils.IsAboveMinVersion(agentVersion, kueueMinVersion, nil) {
		loglimit.Throttle(f.logger).Info("Kueue check needs a newer Agent; only Kueue metadata collection is enabled in the Cluster Agent",
			"version", agentVersion, "minVersion", kueueMinVersion)
		return reqComp
	}

	f.checkEnabled = true
	reqComp.Agent.IsRequired = new(true)
	reqComp.Agent.Containers = []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}
	f.agentServiceAccountName = constants.GetAgentServiceAccount(dda.GetName(), ddaSpec)

	if ddaSpec.Global != nil && apiutils.BoolValue(ddaSpec.Global.DisableNonResourceRules) {
		loglimit.Throttle(f.logger).Info("Warning: global.disableNonResourceRules removes the node Agent permission on the /metrics non-resource URL; the Kueue check will get 403 errors unless it is granted separately")
	}

	// The node check must not emit the events the Cluster Agent already sends.
	f.collectWorkloadEvents = !f.clusterAgentEvents && (kueue.CollectWorkloadEvents == nil || *kueue.CollectWorkloadEvents)
	f.serviceName = defaultMetricsServiceName
	f.serviceNamespace = defaultMetricsServiceNamespace
	if svc := kueue.MetricsService; svc != nil {
		if svc.Name != nil && *svc.Name != "" {
			f.serviceName = *svc.Name
		}
		if svc.Namespace != nil && *svc.Namespace != "" {
			f.serviceNamespace = *svc.Namespace
		}
	}

	f.customConfig = kueue.Conf
	f.configMapName = constants.GetConfName(dda, f.customConfig, defaultKueueConf)

	return reqComp
}

// useClusterAgentEvents returns true when the Workload events are requested in the Cluster Agent
// and the Cluster Agent image contains the job_scheduler_events check. The node check keeps
// sending the events otherwise, so they are never lost. A version that cannot be parsed is
// treated as too old.
func (f *kueueFeature) useClusterAgentEvents(kueue kueueConfig, clusterAgentVersion string) bool {
	if kueue.ClusterAgentEvents == nil || !*kueue.ClusterAgentEvents {
		return false
	}
	if !utils.IsAboveMinVersion(clusterAgentVersion, clusterAgentEventsMinVersion, new(false)) {
		loglimit.Throttle(f.logger).Info("Kueue Workload events in the Cluster Agent need a newer Cluster Agent; the node Agent check keeps sending them",
			"version", clusterAgentVersion, "minVersion", clusterAgentEventsMinVersion)
		return false
	}
	return true
}

// ManageDependencies allows a feature to manage its dependencies.
// Feature's dependencies should be added in the store.
func (f *kueueFeature) ManageDependencies(managers feature.ResourceManagers) error {
	ns := f.owner.GetNamespace()

	clusterAgentRules := kueueClusterAgentRBACPolicyRules
	if f.gpuTopology != nil {
		clusterAgentRules = append(slices.Clone(clusterAgentRules), kueueGPUTopologyClusterAgentRBACPolicyRules...)
	}
	if err := managers.RBACManager().AddClusterPolicyRulesByComponent(v2alpha1.ClusterAgentComponentName, ns, getKueueRBACResourceName(f.owner, common.ClusterAgentSuffix), f.clusterAgentServiceAccountName, clusterAgentRules); err != nil {
		return fmt.Errorf("failed to add Kueue Cluster Agent RBAC: %w", err)
	}

	if !f.checkEnabled {
		return nil
	}

	cm, err := f.buildKueueCheckConfigMap()
	if err != nil {
		return fmt.Errorf("failed to build Kueue check ConfigMap: %w", err)
	}
	if cm != nil {
		if err := managers.Store().AddOrUpdate(kubernetes.ConfigMapKind, cm); err != nil {
			return fmt.Errorf("failed to add Kueue check ConfigMap to the store: %w", err)
		}
	}

	if !f.collectWorkloadEvents {
		return nil
	}

	if err := managers.RBACManager().AddClusterPolicyRulesByComponent(v2alpha1.NodeAgentComponentName, ns, getKueueRBACResourceName(f.owner, common.NodeAgentSuffix), f.agentServiceAccountName, kueueNodeAgentRBACPolicyRules); err != nil {
		return fmt.Errorf("failed to add Kueue node Agent RBAC: %w", err)
	}

	return nil
}

// ManageClusterAgent allows a feature to configure the ClusterAgent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *kueueFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
		Name:  DDClusterAgentKueueEnabled,
		Value: "true",
	})
	if f.clusterAgentEvents {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDClusterAgentKueueEventsEnabled,
			Value: "true",
		})
	}
	if f.gpuTopology != nil {
		envVars, err := f.gpuTopology.EnvVars()
		if err != nil {
			return err
		}
		for _, envVar := range envVars {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, envVar)
		}
	}

	if !f.checkEnabled {
		return nil
	}

	var vol corev1.Volume
	var volMount corev1.VolumeMount
	if f.customConfig != nil && f.customConfig.ConfigMap != nil {
		vol, volMount = volume.GetVolumesFromConfigMap(
			f.customConfig.ConfigMap,
			kueueConfigVolumeName,
			f.configMapName,
			kueueCheckFolderName,
		)
	} else {
		vol = volume.GetBasicVolume(f.configMapName, kueueConfigVolumeName)
		volMount = corev1.VolumeMount{
			Name:      kueueConfigVolumeName,
			MountPath: fmt.Sprintf("%s%s/%s", common.ConfigVolumePath, common.ConfdVolumePath, kueueCheckFolderName),
			ReadOnly:  true,
		}
	}
	managers.VolumeMount().AddVolumeMountToContainer(&volMount, apicommon.ClusterAgentContainerName)
	managers.Volume().AddVolume(&vol)

	return nil
}

// ManageSingleContainerNodeAgent allows a feature to configure the Agent container for the Node Agent's corev1.PodTemplateSpec
// if SingleContainerStrategy is enabled and can be used with the configured feature set.
// It should do nothing if the feature doesn't need to configure it.
func (f *kueueFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	return nil
}

// ManageNodeAgent allows a feature to configure the Node Agent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *kueueFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	return nil
}

// ManageClusterChecksRunner allows a feature to configure the ClusterChecksRunnerAgent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *kueueFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *kueueFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return nil
}
