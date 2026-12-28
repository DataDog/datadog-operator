// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed by Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package defaults

import (
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
)

const (
	// Replicas
	defaultIndexerReplicas      int32 = 2
	defaultSearcherReplicas     int32 = 2
	defaultPipelineReplicas     int32 = 2
	defaultMetastoreReplicas    int32 = 2
	defaultControlPlaneReplicas int32 = 1
	defaultJanitorReplicas      int32 = 1
	defaultCompactorReplicas    int32 = 1

	// Termination grace periods
	defaultIndexerTerminationGracePeriodSeconds   int64 = 300
	defaultPipelineTerminationGracePeriodSeconds  int64 = 70
	defaultCompactorTerminationGracePeriodSeconds int64 = 300

	// Autoscaling
	defaultAutoscalingMinReplicas         int32 = 2
	defaultAutoscalingMaxReplicas         int32 = 10
	defaultIndexerTargetCPUUtilization    int32 = 70
	defaultPipelineTargetCPUUtilization   int32 = 70
	defaultPipelineScaleUpWindowSeconds   int32 = 0
	defaultPipelineScaleDownWindowSeconds int32 = 300
	defaultSearcherTargetCPUUtilization   int32 = 50
	defaultSearcherScaleUpWindowSeconds   int32 = 60
	defaultSearcherScaleDownWindowSeconds int32 = 300

	defaultCompactorAutoscalingMinReplicas int32 = 1
	defaultCompactorTargetCPUUtilization   int32 = 75

	// Storage
	defaultStorageSize = "30Gi"

	// Security context
	pomskyUserID int64 = 1005

	// Resources
	defaultStatefulCPURequest   = "4"
	defaultIndexerCPULimit      = "4"
	defaultStatefulMemory       = "16Gi"
	defaultDeploymentCPURequest = "2"
	defaultDeploymentMemory     = "4Gi"
	defaultPipelineCPURequest   = "2"
	defaultPipelineMemory       = "4Gi"
)

// Apply returns a deep copy of the cluster with reconciliation-time defaults applied.
// DatadogBYOCCluster does not use a mutating admission webhook, so defaults that cannot be
// expressed in the shared CRD schema are applied here instead.
func Apply(cluster *datadoghqv1alpha1.DatadogBYOCCluster) *datadoghqv1alpha1.DatadogBYOCCluster {
	defaulted := cluster.DeepCopy()
	components := defaulted.Spec.Components

	applyIndexerDefaults(components.Indexer)
	applySearcherDefaults(components.Searcher)
	applyMetastoreDefaults(components.Metastore)
	applyControlPlaneDefaults(components.ControlPlane)
	applyJanitorDefaults(components.Janitor)

	if components.ReadOnlyMetastore != nil {
		applyMetastoreDefaults(components.ReadOnlyMetastore)
	}
	if components.Compactor != nil {
		applyCompactorDefaults(components.Compactor)
	}
	for i := range components.Pipelines {
		applyPipelineDefaults(&components.Pipelines[i].DatadogBYOCClusterPipelineComponentSpec)
	}

	return defaulted
}

func applyPipelineDefaults(pipeline *datadoghqv1alpha1.DatadogBYOCClusterPipelineComponentSpec) {
	// Workers default the security context for their own image.
	applyComponentDefaults(&pipeline.DatadogBYOCClusterComponentSpec, defaultPipelineReplicas, pipelineResources())
	if pipeline.TerminationGracePeriodSeconds == nil {
		pipeline.TerminationGracePeriodSeconds = new(defaultPipelineTerminationGracePeriodSeconds)
	}
	applyAutoscalingDefaults(pipeline.Autoscaling, defaultAutoscalingMinReplicas, defaultPipelineTargetCPUUtilization, stabilizationBehavior(defaultPipelineScaleUpWindowSeconds, defaultPipelineScaleDownWindowSeconds))

	if pipeline.Storage == nil {
		pipeline.Storage = &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
			VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{},
		}
	}
	if pipeline.Storage.VolumeClaimTemplate == nil {
		return
	}

	claimSpec := &pipeline.Storage.VolumeClaimTemplate.Spec
	if claimSpec.AccessModes == nil {
		claimSpec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
	}
	if claimSpec.Resources.Requests == nil {
		claimSpec.Resources.Requests = corev1.ResourceList{}
	}
	if _, found := claimSpec.Resources.Requests[corev1.ResourceStorage]; !found {
		claimSpec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse(defaultStorageSize)
	}
}

func applyIndexerDefaults(indexer *datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec) {
	applyPomskyComponentDefaults(&indexer.DatadogBYOCClusterComponentSpec, defaultIndexerReplicas, indexerResources())
	if indexer.TerminationGracePeriodSeconds == nil {
		indexer.TerminationGracePeriodSeconds = new(defaultIndexerTerminationGracePeriodSeconds)
	}
	if indexer.PodManagementPolicy == nil {
		indexer.PodManagementPolicy = new(appsv1.ParallelPodManagement)
	}
	applyAutoscalingDefaults(indexer.Autoscaling, defaultAutoscalingMinReplicas, defaultIndexerTargetCPUUtilization, indexerAutoscalingBehavior())

	if indexer.Storage == nil {
		indexer.Storage = &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
			VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{},
		}
	}
	if indexer.Storage.VolumeClaimTemplate == nil {
		return
	}

	claimSpec := &indexer.Storage.VolumeClaimTemplate.Spec
	if claimSpec.AccessModes == nil {
		claimSpec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
	}
	if claimSpec.Resources.Requests == nil {
		claimSpec.Resources.Requests = corev1.ResourceList{}
	}
	if _, found := claimSpec.Resources.Requests[corev1.ResourceStorage]; !found {
		claimSpec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse(defaultStorageSize)
	}
}

func applySearcherDefaults(searcher *datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec) {
	applyPomskyComponentDefaults(&searcher.DatadogBYOCClusterComponentSpec, defaultSearcherReplicas, statefulResources())
	if searcher.PodManagementPolicy == nil {
		searcher.PodManagementPolicy = new(appsv1.ParallelPodManagement)
	}
	applyAutoscalingDefaults(searcher.Autoscaling, defaultAutoscalingMinReplicas, defaultSearcherTargetCPUUtilization, stabilizationBehavior(defaultSearcherScaleUpWindowSeconds, defaultSearcherScaleDownWindowSeconds))
	if searcher.Storage == nil {
		searcher.Storage = &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		}
	}
}

func applyMetastoreDefaults(metastore *datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec) {
	applyPomskyComponentDefaults(&metastore.DatadogBYOCClusterComponentSpec, defaultMetastoreReplicas, deploymentResources())
}

func applyControlPlaneDefaults(controlPlane *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec) {
	applyPomskyComponentDefaults(controlPlane, defaultControlPlaneReplicas, deploymentResources())
}

func applyJanitorDefaults(janitor *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec) {
	applyPomskyComponentDefaults(janitor, defaultJanitorReplicas, deploymentResources())
}

func applyCompactorDefaults(compactor *datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec) {
	applyPomskyComponentDefaults(&compactor.DatadogBYOCClusterComponentSpec, defaultCompactorReplicas, nil)
	if compactor.TerminationGracePeriodSeconds == nil {
		compactor.TerminationGracePeriodSeconds = new(defaultCompactorTerminationGracePeriodSeconds)
	}
	applyAutoscalingDefaults(compactor.Autoscaling, defaultCompactorAutoscalingMinReplicas, defaultCompactorTargetCPUUtilization, compactorAutoscalingBehavior())
}

func applyPomskyComponentDefaults(component *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec, replicas int32, resources *corev1.ResourceRequirements) {
	applyComponentDefaults(component, replicas, resources)
	applySecurityContextDefaults(component)
}

func applySecurityContextDefaults(component *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec) {
	if component.PodSecurityContext == nil {
		component.PodSecurityContext = &corev1.PodSecurityContext{FSGroup: new(pomskyUserID)}
	}
	if component.SecurityContext == nil {
		component.SecurityContext = &corev1.SecurityContext{
			RunAsNonRoot:           new(true),
			RunAsUser:              new(pomskyUserID),
			ReadOnlyRootFilesystem: new(true),
		}
	}
}

func applyComponentDefaults(component *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec, replicas int32, resources *corev1.ResourceRequirements) {
	if component.Replicas == nil {
		component.Replicas = new(replicas)
	}
	if component.Resources == nil && resources != nil {
		component.Resources = resources.DeepCopy()
	}
}

func applyAutoscalingDefaults(autoscaling *datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec, minReplicas, averageUtilization int32, behavior *autoscalingv2.HorizontalPodAutoscalerBehavior) {
	if autoscaling == nil {
		return
	}
	// Keep an omitted bound consistent with the configured bound.
	if autoscaling.MinReplicas == nil {
		autoscaling.MinReplicas = new(min(minReplicas, ptr.Deref(autoscaling.MaxReplicas, minReplicas)))
	}
	if autoscaling.MaxReplicas == nil {
		autoscaling.MaxReplicas = new(max(defaultAutoscalingMaxReplicas, *autoscaling.MinReplicas))
	}
	if len(autoscaling.Metrics) == 0 {
		autoscaling.Metrics = []autoscalingv2.MetricSpec{{
			Type: autoscalingv2.ResourceMetricSourceType,
			Resource: &autoscalingv2.ResourceMetricSource{
				Name: corev1.ResourceCPU,
				Target: autoscalingv2.MetricTarget{
					Type:               autoscalingv2.UtilizationMetricType,
					AverageUtilization: new(averageUtilization),
				},
			},
		}}
	}
	if autoscaling.Behavior == nil {
		autoscaling.Behavior = behavior
	}
}

// stabilizationBehavior returns scaling rules that only set the stabilization window of each direction.
func stabilizationBehavior(scaleUpWindow, scaleDownWindow int32) *autoscalingv2.HorizontalPodAutoscalerBehavior {
	return &autoscalingv2.HorizontalPodAutoscalerBehavior{
		ScaleUp:   &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: new(scaleUpWindow)},
		ScaleDown: &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: new(scaleDownWindow)},
	}
}

// indexerAutoscalingBehavior returns the indexer scaling rules of the CloudPrem Helm chart: scale up without
// stabilization or tolerance by the larger of 50% and 4 pods every 30s, and scale down after 5 minutes by the
// larger of 25% and 3 pods every minute. The resources package drops the tolerances before Kubernetes 1.35.
func indexerAutoscalingBehavior() *autoscalingv2.HorizontalPodAutoscalerBehavior {
	return &autoscalingv2.HorizontalPodAutoscalerBehavior{
		ScaleUp: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: new(int32(0)),
			Tolerance:                  new(resource.MustParse("0")),
			SelectPolicy:               new(autoscalingv2.MaxChangePolicySelect),
			Policies: []autoscalingv2.HPAScalingPolicy{
				{Type: autoscalingv2.PercentScalingPolicy, Value: 50, PeriodSeconds: 30},
				{Type: autoscalingv2.PodsScalingPolicy, Value: 4, PeriodSeconds: 30},
			},
		},
		ScaleDown: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: new(int32(300)),
			Tolerance:                  new(resource.MustParse("0.1")),
			SelectPolicy:               new(autoscalingv2.MaxChangePolicySelect),
			Policies: []autoscalingv2.HPAScalingPolicy{
				{Type: autoscalingv2.PercentScalingPolicy, Value: 25, PeriodSeconds: 60},
				{Type: autoscalingv2.PodsScalingPolicy, Value: 3, PeriodSeconds: 60},
			},
		},
	}
}

// compactorAutoscalingBehavior returns the compactor scaling rules of the CloudPrem Helm chart: scale up without
// stabilization or tolerance, and scale down after 5 minutes, by up to 100% every 15s in both directions.
// The resources package drops the tolerance before Kubernetes 1.35.
func compactorAutoscalingBehavior() *autoscalingv2.HorizontalPodAutoscalerBehavior {
	return &autoscalingv2.HorizontalPodAutoscalerBehavior{
		ScaleUp: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: new(int32(0)),
			Tolerance:                  new(resource.MustParse("0")),
			SelectPolicy:               new(autoscalingv2.MaxChangePolicySelect),
			Policies:                   []autoscalingv2.HPAScalingPolicy{{Type: autoscalingv2.PercentScalingPolicy, Value: 100, PeriodSeconds: 15}},
		},
		ScaleDown: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: new(int32(300)),
			SelectPolicy:               new(autoscalingv2.MaxChangePolicySelect),
			Policies:                   []autoscalingv2.HPAScalingPolicy{{Type: autoscalingv2.PercentScalingPolicy, Value: 100, PeriodSeconds: 15}},
		},
	}
}

func statefulResources() *corev1.ResourceRequirements {
	return &corev1.ResourceRequirements{
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse(defaultStatefulMemory),
		},
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(defaultStatefulCPURequest),
			corev1.ResourceMemory: resource.MustParse(defaultStatefulMemory),
		},
	}
}

func indexerResources() *corev1.ResourceRequirements {
	resources := statefulResources()
	resources.Limits[corev1.ResourceCPU] = resource.MustParse(defaultIndexerCPULimit)
	return resources
}

func deploymentResources() *corev1.ResourceRequirements {
	return &corev1.ResourceRequirements{
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse(defaultDeploymentMemory),
		},
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(defaultDeploymentCPURequest),
			corev1.ResourceMemory: resource.MustParse(defaultDeploymentMemory),
		},
	}
}

func pipelineResources() *corev1.ResourceRequirements {
	return &corev1.ResourceRequirements{
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse(defaultPipelineMemory),
		},
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(defaultPipelineCPURequest),
			corev1.ResourceMemory: resource.MustParse(defaultPipelineMemory),
		},
	}
}
