// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"cmp"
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
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/utils/ptr"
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
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

const (
	podAutoscalerKind = "DatadogPodAutoscaler"

	groupMinReplicas          int32 = 1
	groupMaxReplicas          int32 = 3
	groupTargetCPUUtilization int32 = 70
)

// groupCPURequest is the runners' CPU request when the user sets none. Without a request there are no CPU or replica
// recommendations. Vertical scaling adjusts it afterwards.
var groupCPURequest = resource.MustParse("200m")

// groupAutoscaling returns the group's settings with defaults applied.
func groupAutoscaling(group componentccr.Group) componentccr.GroupAutoscaling {
	settings := ptr.Deref(group.Autoscaling, componentccr.GroupAutoscaling{})
	settings.Enabled = cmp.Or(settings.Enabled, new(true))
	settings.MinReplicas = cmp.Or(settings.MinReplicas, new(groupMinReplicas))
	settings.MaxReplicas = cmp.Or(settings.MaxReplicas, new(groupMaxReplicas))
	settings.TargetCPUUtilization = cmp.Or(settings.TargetCPUUtilization, new(groupTargetCPUUtilization))
	return settings
}

// groupNotAutoscaled returns why a DatadogPodAutoscaler doesn't scale the group, or nil when it does.
func (r *Reconciler) groupNotAutoscaled(ddai *v1alpha1.DatadogAgentInternal, group componentccr.Group) error {
	settings := groupAutoscaling(group)
	if !*settings.Enabled {
		return errors.New("autoscaling.enabled is false")
	}
	if *settings.MinReplicas < 1 || *settings.MaxReplicas < *settings.MinReplicas {
		return fmt.Errorf("invalid replica range %d to %d", *settings.MinReplicas, *settings.MaxReplicas)
	}
	if *settings.TargetCPUUtilization < 1 || *settings.TargetCPUUtilization > 100 {
		return fmt.Errorf("invalid targetCPUUtilization %d", *settings.TargetCPUUtilization)
	}
	if group.Autoscaling == nil {
		// Being on by default must not override a fixed count, compete with another autoscaler or stop the Cluster Agent,
		// which exits when workload autoscaling is on and it finds no cluster name.
		if group.Override != nil && group.Override.Replicas != nil {
			return errors.New("the group has a fixed replica count")
		}
		if group.Name == componentccr.CoreGroupName && !coreGroupSizingEnabled(ddai) {
			return errors.New("core group sizing is off")
		}
		if !hasClusterName(ddai) {
			return errors.New("spec.global.clusterName is not set")
		}
	}
	if version := v1alpha2.GroupVersion.String(); !r.platformInfo.IsVersionSupported(podAutoscalerKind, version) {
		return fmt.Errorf("the %s %s CRD was not installed when the Operator started", version, podAutoscalerKind)
	}

	features := ddai.Spec.Features
	// The Cluster Agent only rebalances checks when no node Agent runs them, so new runners would stay idle.
	if !apiutils.BoolValue(features.ClusterChecks.UseClusterChecksRunners) {
		return errors.New("features.clusterChecks.useClusterChecksRunners is false")
	}
	if features.Autoscaling != nil && features.Autoscaling.Workload != nil && features.Autoscaling.Workload.Enabled != nil && !*features.Autoscaling.Workload.Enabled {
		return errors.New("features.autoscaling.workload.enabled is false")
	}
	if features.AdmissionController == nil || !apiutils.BoolValue(features.AdmissionController.Enabled) {
		return errors.New("the admission controller is disabled")
	}
	if features.RemoteConfiguration == nil || !apiutils.BoolValue(features.RemoteConfiguration.Enabled) {
		return errors.New("features.remoteConfiguration.enabled is false")
	}
	// Datadog computes recommendations from the DatadogPodAutoscalers the orchestrator check collects.
	if features.OrchestratorExplorer == nil || !apiutils.BoolValue(features.OrchestratorExplorer.Enabled) {
		return errors.New("features.orchestratorExplorer.enabled is false")
	}
	return nil
}

func hasClusterName(ddai *v1alpha1.DatadogAgentInternal) bool {
	return ddai.Spec.Global != nil && apiutils.StringValue(ddai.Spec.Global.ClusterName) != ""
}

// enableGroupAutoscaling turns on workload autoscaling in the Cluster Agent when a DatadogPodAutoscaler scales a group.
// The spec must already be defaulted.
func (r *Reconciler) enableGroupAutoscaling(ddai *v1alpha1.DatadogAgentInternal) {
	groups, _ := componentccr.Groups(ddai, &ddai.Spec)
	if !slices.ContainsFunc(groups, func(group componentccr.Group) bool { return r.groupNotAutoscaled(ddai, group) == nil }) {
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
		container.Resources.Requests[corev1.ResourceCPU] = groupCPURequest
	}
}

func newGroupAutoscaler(ddai *v1alpha1.DatadogAgentInternal, group componentccr.Group) *v1alpha2.DatadogPodAutoscaler {
	name := componentccr.GetClusterChecksRunnerGroupName(ddai, group.Name)
	settings := groupAutoscaling(group)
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
						Utilization: settings.TargetCPUUtilization,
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
				MinReplicas: settings.MinReplicas,
				MaxReplicas: settings.MaxReplicas,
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

// reconcileGroupAutoscaler creates the group's DatadogPodAutoscaler or restores its spec. It leaves alone one the DDAI
// doesn't own.
func (r *Reconciler) reconcileGroupAutoscaler(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, group componentccr.Group) error {
	desired := newGroupAutoscaler(ddai, group)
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
		if !hasClusterName(ddai) {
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

// cleanupGroupAutoscalers deletes the DatadogPodAutoscalers the DDAI owns whose name isn't in wanted.
func (r *Reconciler) cleanupGroupAutoscalers(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, wanted map[string]struct{}) error {
	if !r.platformInfo.IsResourceSupported(podAutoscalerKind) {
		return nil
	}
	list := &v1alpha2.DatadogPodAutoscalerList{}
	labels := client.MatchingLabels{kubernetes.AppKubernetesPartOfLabelKey: object.NewPartOfLabelValue(ddai).String()}
	if err := r.apiReader.List(ctx, list, client.InNamespace(ddai.Namespace), labels); err != nil {
		// This runs without autoscaled groups too, so losing the CRD or access to it must not block the groups.
		if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) || apimeta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("listing the DatadogPodAutoscalers to delete: %w", err)
	}
	var errs []error
	for i := range list.Items {
		current := &list.Items[i]
		if _, ok := wanted[current.Name]; ok || !metav1.IsControlledBy(current, ddai) {
			continue
		}
		ctrl.LoggerFrom(ctx).Info("Deleting DatadogPodAutoscaler", "object.kind", podAutoscalerKind, "object.namespace", current.Namespace, "object.name", current.Name)
		errs = append(errs, client.IgnoreNotFound(r.client.Delete(ctx, current)))
	}
	return utilerrors.NewAggregate(errs)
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
