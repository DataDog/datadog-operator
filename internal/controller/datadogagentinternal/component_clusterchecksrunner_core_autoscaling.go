// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha2"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object"
)

const (
	podAutoscalerKind = "DatadogPodAutoscaler"

	coreGroupMinReplicas int32 = 1
	// coreGroupMaxReplicas is the most replicas Operator sizing gives the group. The group claims at most three checks,
	// so more runners would mostly stay idle.
	coreGroupMaxReplicas int32 = 3
)

// coreGroupCPURequest is the runners' CPU request when the user sets none. Without a request there are no CPU or
// replica recommendations. Vertical scaling adjusts it afterwards.
var coreGroupCPURequest = resource.MustParse("200m")

// coreGroupAutoscaled returns whether a DatadogPodAutoscaler scales the core group. The error reports why it doesn't
// when the annotation asks for it.
func (r *Reconciler) coreGroupAutoscaled(ddai *v1alpha1.DatadogAgentInternal, groups []componentccr.Group) (bool, error) {
	if !featureutils.HasFeatureEnableAnnotation(ddai, datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling) {
		return false, nil
	}
	if !slices.ContainsFunc(groups, func(group componentccr.Group) bool { return group.Name == componentccr.CoreGroupName }) {
		return false, errors.New("the core group is not deployed")
	}
	if version := v1alpha2.GroupVersion.String(); !r.platformInfo.IsVersionSupported(podAutoscalerKind, version) {
		return false, fmt.Errorf("the %s %s CRD was not installed when the Operator started", version, podAutoscalerKind)
	}

	features := ddai.Spec.Features
	// The Cluster Agent only rebalances checks when no node Agent runs them, so new runners would stay idle.
	if !apiutils.BoolValue(features.ClusterChecks.UseClusterChecksRunners) {
		return false, errors.New("features.clusterChecks.useClusterChecksRunners is false")
	}
	if features.Autoscaling != nil && features.Autoscaling.Workload != nil && features.Autoscaling.Workload.Enabled != nil && !*features.Autoscaling.Workload.Enabled {
		return false, errors.New("features.autoscaling.workload.enabled is false")
	}
	if features.AdmissionController == nil || !apiutils.BoolValue(features.AdmissionController.Enabled) {
		return false, errors.New("the admission controller is disabled")
	}
	if features.RemoteConfiguration == nil || !apiutils.BoolValue(features.RemoteConfiguration.Enabled) {
		return false, errors.New("features.remoteConfiguration.enabled is false")
	}
	// Datadog computes recommendations from the DatadogPodAutoscalers the orchestrator check collects.
	if features.OrchestratorExplorer == nil || !apiutils.BoolValue(features.OrchestratorExplorer.Enabled) {
		return false, errors.New("features.orchestratorExplorer.enabled is false")
	}
	return true, nil
}

// enableCoreGroupAutoscaling turns on workload autoscaling in the Cluster Agent when a DatadogPodAutoscaler scales the
// core group. The spec must already be defaulted.
func (r *Reconciler) enableCoreGroupAutoscaling(ddai *v1alpha1.DatadogAgentInternal) {
	groups, _ := componentccr.Groups(ddai, &ddai.Spec)
	if autoscaled, _ := r.coreGroupAutoscaled(ddai, groups); !autoscaled {
		return
	}
	features := ddai.Spec.Features
	if features.Autoscaling == nil {
		features.Autoscaling = &datadoghqv2alpha1.AutoscalingFeatureConfig{}
	}
	if features.Autoscaling.Workload == nil {
		features.Autoscaling.Workload = &datadoghqv2alpha1.WorkloadAutoscalingFeatureConfig{}
	}
	features.Autoscaling.Workload.Enabled = new(true)
}

// setDefaultCPURequest leaves a container with a CPU limit alone, since Kubernetes uses the limit as the request.
func setDefaultCPURequest(podSpec *corev1.PodSpec) {
	for i := range podSpec.Containers {
		container := &podSpec.Containers[i]
		if container.Name != string(apicommon.ClusterChecksRunnersContainerName) {
			continue
		}
		_, hasRequest := container.Resources.Requests[corev1.ResourceCPU]
		_, hasLimit := container.Resources.Limits[corev1.ResourceCPU]
		if hasRequest || hasLimit {
			return
		}
		if container.Resources.Requests == nil {
			container.Resources.Requests = corev1.ResourceList{}
		}
		container.Resources.Requests[corev1.ResourceCPU] = coreGroupCPURequest
	}
}

func newCoreGroupAutoscaler(ddai *v1alpha1.DatadogAgentInternal) *v1alpha2.DatadogPodAutoscaler {
	name := componentccr.GetClusterChecksRunnerGroupName(ddai, componentccr.CoreGroupName)
	container := string(apicommon.ClusterChecksRunnersContainerName)
	return &v1alpha2.DatadogPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ddai.Namespace,
			Labels:    object.GetDefaultLabels(ddai, name, common.GetAgentVersion(ddai)),
		},
		Spec: v1alpha2.DatadogPodAutoscalerSpec{
			Owner: apicommon.DatadogPodAutoscalerLocalOwner,
			TargetRef: autoscalingv2.CrossVersionObjectReference{
				APIVersion: appsv1.SchemeGroupVersion.String(),
				Kind:       "Deployment",
				Name:       name,
			},
			ApplyPolicy: &v1alpha2.DatadogPodAutoscalerApplyPolicy{
				Mode:      v1alpha2.DatadogPodAutoscalerApplyModeApply,
				Update:    &apicommon.DatadogPodAutoscalerUpdatePolicy{Strategy: apicommon.DatadogPodAutoscalerAutoUpdateStrategy},
				ScaleUp:   onePodPer(120),
				ScaleDown: onePodPer(600),
			},
			Objectives: []apicommon.DatadogPodAutoscalerObjective{{
				Type: apicommon.DatadogPodAutoscalerContainerResourceObjectiveType,
				ContainerResource: &apicommon.DatadogPodAutoscalerContainerResourceObjective{
					Name:      corev1.ResourceCPU,
					Container: container,
					Value: apicommon.DatadogPodAutoscalerObjectiveValue{
						Type:        apicommon.DatadogPodAutoscalerUtilizationObjectiveValueType,
						Utilization: new(int32(70)),
					},
				},
			}},
			// The CRD's defaults, set so the live spec compares equal.
			Fallback: &v1alpha2.DatadogFallbackPolicy{
				Horizontal: v1alpha2.DatadogPodAutoscalerHorizontalFallbackPolicy{
					Enabled:   true,
					Direction: v1alpha2.DatadogPodAutoscalerFallbackDirectionScaleUp,
					Triggers:  v1alpha2.HorizontalFallbackTriggers{StaleRecommendationThresholdSeconds: 600},
				},
			},
			Constraints: &apicommon.DatadogPodAutoscalerConstraints{
				MinReplicas: new(coreGroupMinReplicas),
				MaxReplicas: new(coreGroupMaxReplicas),
				Containers: []apicommon.DatadogPodAutoscalerContainerConstraints{
					{Name: "*", Enabled: new(false)},
					{
						Name:    container,
						Enabled: new(true),
						MinAllowed: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("100m"),
							corev1.ResourceMemory: resource.MustParse("200Mi"),
						},
					},
				},
			},
		},
	}
}

func onePodPer(seconds int32) *apicommon.DatadogPodAutoscalerScalingPolicy {
	return &apicommon.DatadogPodAutoscalerScalingPolicy{
		Strategy:                   new(apicommon.DatadogPodAutoscalerMaxChangeStrategySelect),
		StabilizationWindowSeconds: seconds,
		Rules: []apicommon.DatadogPodAutoscalerScalingRule{{
			Type:          apicommon.DatadogPodAutoscalerPodsScalingRuleType,
			Value:         1,
			PeriodSeconds: seconds,
		}},
	}
}

// reconcileCoreGroupAutoscaler creates the core group's DatadogPodAutoscaler or restores its spec. It leaves alone one
// the DDAI doesn't own.
func (r *Reconciler) reconcileCoreGroupAutoscaler(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal) error {
	desired := newCoreGroupAutoscaler(ddai)
	if err := controllerutil.SetControllerReference(ddai, desired, r.scheme); err != nil {
		return err
	}
	logger := ctrl.LoggerFrom(ctx).WithValues("object.kind", podAutoscalerKind, "object.namespace", desired.Namespace, "object.name", desired.Name)

	// The API reader avoids starting an informer on a CRD that may be removed.
	current := &v1alpha2.DatadogPodAutoscaler{}
	if err := r.apiReader.Get(ctx, client.ObjectKeyFromObject(desired), current); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("getting the DatadogPodAutoscaler: %w", err)
		}
		logger.Info("Creating DatadogPodAutoscaler")
		if ddai.Spec.Global == nil || apiutils.StringValue(ddai.Spec.Global.ClusterName) == "" {
			logger.Info("WARNING: spec.global.clusterName is not set. The Cluster Agent exits when workload autoscaling is on and it can't detect the cluster name")
		}
		if err := r.client.Create(ctx, desired); err != nil {
			return fmt.Errorf("creating the DatadogPodAutoscaler: %w", err)
		}
		return nil
	}
	if !metav1.IsControlledBy(current, ddai) {
		return fmt.Errorf("DatadogPodAutoscaler %s exists but is not managed by the Operator", desired.Name)
	}

	patched := current.DeepCopy()
	patched.Spec = desired.Spec
	if patched.Labels == nil {
		patched.Labels = map[string]string{}
	}
	maps.Copy(patched.Labels, desired.Labels)
	if apiequality.Semantic.DeepEqual(current, patched) {
		return nil
	}
	logger.Info("Updating DatadogPodAutoscaler")
	if err := r.client.Patch(ctx, patched, client.MergeFrom(current)); err != nil {
		return fmt.Errorf("updating the DatadogPodAutoscaler: %w", err)
	}
	return nil
}

// deleteCoreGroupAutoscaler deletes the core group's DatadogPodAutoscaler if the DDAI owns it.
func (r *Reconciler) deleteCoreGroupAutoscaler(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal) error {
	if !r.platformInfo.IsResourceSupported(podAutoscalerKind) {
		return nil
	}
	name := componentccr.GetClusterChecksRunnerGroupName(ddai, componentccr.CoreGroupName)
	current := &v1alpha2.DatadogPodAutoscaler{}
	if err := r.apiReader.Get(ctx, client.ObjectKey{Namespace: ddai.Namespace, Name: name}, current); err != nil {
		// This runs with the annotation off too, so losing the CRD or access to it must not block the group.
		if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) || apimeta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("getting the DatadogPodAutoscaler to delete: %w", err)
	}
	if !metav1.IsControlledBy(current, ddai) {
		return nil
	}
	ctrl.LoggerFrom(ctx).Info("Deleting DatadogPodAutoscaler", "object.kind", podAutoscalerKind, "object.namespace", current.Namespace, "object.name", current.Name)
	return client.IgnoreNotFound(r.client.Delete(ctx, current))
}

// deploymentScaled returns whether the Deployment exists with at least one replica. The Cluster Agent doesn't scale a
// workload up from zero.
func (r *Reconciler) deploymentScaled(ctx context.Context, deployment *appsv1.Deployment) (bool, error) {
	current := &appsv1.Deployment{}
	if err := r.client.Get(ctx, client.ObjectKeyFromObject(deployment), current); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return current.Spec.Replicas == nil || *current.Spec.Replicas > 0, nil
}
