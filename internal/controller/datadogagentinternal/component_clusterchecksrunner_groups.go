// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"fmt"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	componentagent "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/agent"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	clusterchecksfeature "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/clusterchecks"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/global"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/override"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

// Runner groups don't report status yet.
func noopComponentUpdateStatus(*appsv1.Deployment, *v1alpha1.DatadogAgentInternalStatus, metav1.Time, metav1.ConditionStatus, string, string) {
}

// ReconcileClusterChecksRunnerGroups reconciles the runner group Deployments and deletes the ones no longer declared.
// A group that fails doesn't stop the others; the errors are returned together.
func (r *Reconciler) ReconcileClusterChecksRunnerGroups(ctx context.Context, params *ReconcileComponentParams) (reconcile.Result, error) {
	ddai := params.DDAI

	var groups []componentccr.Group
	if params.RequiredComponents.ClusterAgent.IsEnabled() {
		var err error
		if groups, err = componentccr.Groups(ddai, &ddai.Spec); err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "skipping experimental cluster checks runner groups")
		}
	}

	autoscaled := map[string]struct{}{}
	for _, group := range groups {
		if err := r.groupNotAutoscaled(ddai, group); err == nil {
			autoscaled[componentccr.GetClusterChecksRunnerGroupName(ddai, group.Name)] = struct{}{}
		} else if group.Autoscaling != nil && *groupAutoscaling(group).Enabled {
			ctrl.LoggerFrom(ctx).Error(err, "not autoscaling the cluster checks runner group", "clusterChecksRunnerGroup", group.Name)
			r.recorder.Eventf(ddai, corev1.EventTypeWarning, "RunnerGroupNotAutoscaled", "Cluster checks runner group %q is not autoscaled: %v", group.Name, err)
		} else {
			ctrl.LoggerFrom(ctx).V(1).Info("not autoscaling the cluster checks runner group", "clusterChecksRunnerGroup", group.Name, "reason", err.Error())
		}
	}

	var result reconcile.Result
	var errs []error
	cleanupErr := r.cleanupGroupAutoscalers(ctx, ddai, autoscaled)
	if cleanupErr != nil {
		errs = append(errs, cleanupErr)
	}
	for _, group := range groups {
		_, isAutoscaled := autoscaled[componentccr.GetClusterChecksRunnerGroupName(ddai, group.Name)]
		// A leftover autoscaler would undo the Operator's replica count.
		if cleanupErr != nil && !isAutoscaled {
			continue
		}
		res, err := r.reconcileClusterChecksRunnerGroup(ctx, params, group, isAutoscaled)
		if err == nil && isAutoscaled {
			err = r.reconcileGroupAutoscaler(ctx, ddai, group)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("cluster checks runner group %q: %w", group.Name, err))
		}
		if !res.IsZero() {
			result = res
		}
	}

	if err := r.cleanupOrphanedClusterChecksRunnerGroups(ctx, ddai, groups); err != nil {
		errs = append(errs, err)
	}

	return result, utilerrors.NewAggregate(errs)
}

// activateClusterChecksRunnerGroups returns the runner groups that need activation and have had an available runner,
// and reports them in newStatus. Only the core group needs it. Activation is sticky: the group keeps it while it stays
// deployed, so an outage doesn't move its checks back and restart the Cluster Agent. A group no longer deployed loses it.
func (r *Reconciler) activateClusterChecksRunnerGroups(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, newStatus *v1alpha1.DatadogAgentInternalStatus, now metav1.Time) []string {
	logger := ctrl.LoggerFrom(ctx).WithValues("clusterChecksRunnerGroup", componentccr.CoreGroupName)
	groups, _ := componentccr.Groups(ddai, &ddai.Spec)
	i := slices.IndexFunc(groups, func(group componentccr.Group) bool { return group.Name == componentccr.CoreGroupName })
	if i < 0 {
		newStatus.ClusterChecksRunnerGroups = nil
		condition.DeleteDatadogAgentInternalStatusCondition(newStatus, common.CoreClusterChecksRunnerGroupActiveConditionType)
		return nil
	}
	core := groups[i]

	activatedAt := activationTime(ddai.Status.ClusterChecksRunnerGroups, core.Name)
	if activatedAt == nil {
		// The cached DDAI can lag the activation written by the previous reconcile, which also changed the group's
		// Deployment so it no longer looks available; deactivating it then would roll the Cluster Agent back.
		activatedAt = activationTime(r.latestClusterChecksRunnerGroupStatuses(ctx, ddai), core.Name)
	}
	if activatedAt == nil {
		activatedAt = r.activateClusterChecksRunnerGroup(ctx, ddai, core, now)
	}

	newStatus.ClusterChecksRunnerGroups = []v1alpha1.ClusterChecksRunnerGroupStatus{{Name: core.Name, ActivatedAt: activatedAt}}
	if activatedAt == nil {
		logger.V(1).Info("Waiting for an available runner before sending checks to the cluster checks runner group")
		condition.UpdateDatadogAgentInternalStatusConditions(newStatus, now, common.CoreClusterChecksRunnerGroupActiveConditionType, metav1.ConditionFalse, "WaitingForAvailableRunner",
			fmt.Sprintf("The Cluster Agent keeps running checks %v until a runner of the core cluster checks runner group is available", core.Checks), true)
		return nil
	}
	condition.UpdateDatadogAgentInternalStatusConditions(newStatus, *activatedAt, common.CoreClusterChecksRunnerGroupActiveConditionType, metav1.ConditionTrue, "Activated",
		fmt.Sprintf("The Cluster Agent sends checks %v to the core cluster checks runner group, which first had an available runner at %s", core.Checks, activatedAt.UTC().Format(time.RFC3339)), true)
	return []string{core.Name}
}

// activateClusterChecksRunnerGroup returns the activation time when the group's Deployment has an available runner and
// the activation is recorded, nil otherwise.
func (r *Reconciler) activateClusterChecksRunnerGroup(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, group componentccr.Group, now metav1.Time) *metav1.Time {
	logger := ctrl.LoggerFrom(ctx).WithValues("clusterChecksRunnerGroup", group.Name)
	available, err := r.clusterChecksRunnerGroupAvailable(ctx, ddai, group.Name)
	if err != nil {
		logger.Error(err, "cannot read the cluster checks runner group Deployment")
		return nil
	}
	if !available {
		return nil
	}

	// Recorded before anything moves: activating changes the group's Deployment, so it doesn't look available again
	// until its rollout ends, and a lost record would roll the Cluster Agent back meanwhile.
	activatedAt := now.DeepCopy()
	patched := ddai.DeepCopy()
	patched.Status.ClusterChecksRunnerGroups = []v1alpha1.ClusterChecksRunnerGroupStatus{{Name: group.Name, ActivatedAt: activatedAt}}
	if err := r.client.Status().Patch(ctx, patched, client.MergeFrom(ddai)); err != nil {
		logger.Error(err, "cannot record the cluster checks runner group activation, keeping it waiting")
		return nil
	}

	msg := fmt.Sprintf("Cluster checks runner group %q has an available runner; the Cluster Agent now sends it checks %v", group.Name, group.Checks)
	logger.Info(msg)
	r.recorder.Event(ddai, corev1.EventTypeNormal, "ClusterChecksRunnerGroupActivated", msg)
	return activatedAt
}

func activationTime(statuses []v1alpha1.ClusterChecksRunnerGroupStatus, groupName string) *metav1.Time {
	i := slices.IndexFunc(statuses, func(s v1alpha1.ClusterChecksRunnerGroupStatus) bool { return s.Name == groupName })
	if i < 0 {
		return nil
	}
	return statuses[i].ActivatedAt
}

// latestClusterChecksRunnerGroupStatuses reads the DDAI's runner group statuses from the API server, bypassing the cache.
func (r *Reconciler) latestClusterChecksRunnerGroupStatuses(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal) []v1alpha1.ClusterChecksRunnerGroupStatus {
	latest := &v1alpha1.DatadogAgentInternal{}
	if err := r.apiReader.Get(ctx, client.ObjectKeyFromObject(ddai), latest); err != nil {
		ctrl.LoggerFrom(ctx).V(1).Info("cannot read the latest DatadogAgentInternal status", "error", err.Error())
		return nil
	}
	return latest.Status.ClusterChecksRunnerGroups
}

// clusterChecksRunnerGroupAvailable returns whether the group's Deployment has an available runner from its current
// pod template.
func (r *Reconciler) clusterChecksRunnerGroupAvailable(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, groupName string) (bool, error) {
	deployment := &appsv1.Deployment{}
	key := types.NamespacedName{Namespace: ddai.Namespace, Name: componentccr.GetClusterChecksRunnerGroupName(ddai, groupName)}
	if err := r.client.Get(ctx, key, deployment); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	status := deployment.Status
	// Old pods stay available during a rollout: only more available pods than old ones proves an updated one is.
	return status.ObservedGeneration >= deployment.Generation &&
		status.UpdatedReplicas > 0 &&
		status.AvailableReplicas > status.Replicas-status.UpdatedReplicas, nil
}

func (r *Reconciler) reconcileClusterChecksRunnerGroup(ctx context.Context, params *ReconcileComponentParams, group componentccr.Group, autoscaled bool) (reconcile.Result, error) {
	ddai := params.DDAI
	deployment := componentccr.NewClusterChecksRunnerGroupDeployment(ddai, &ddai.Spec, group.Name)

	objLogger := ctrl.LoggerFrom(ctx).WithValues("object.kind", "Deployment", "object.namespace", deployment.Namespace, "object.name", deployment.Name, "clusterChecksRunnerGroup", group.Name)
	podManagers := feature.NewPodTemplateManagers(&deployment.Spec.Template)

	global.ApplyGlobalSettingsClusterChecksRunner(objLogger, podManagers, ddai, &ddai.Spec, params.ResourceManagers, params.RequiredComponents)

	var featErrors []error
	for _, feat := range params.Features {
		if err := feat.ManageClusterChecksRunner(podManagers); err != nil {
			featErrors = append(featErrors, err)
		}
	}
	if len(featErrors) > 0 {
		return reconcile.Result{}, utilerrors.NewAggregate(featErrors)
	}

	podManagers.EnvVar().AddEnvVarToContainer(apicommon.ClusterChecksRunnersContainerName, &corev1.EnvVar{
		Name:  clusterchecksfeature.DDCLCRunnerGroup,
		Value: group.Name,
	})

	// The group's own override wins over the component-level one.
	for _, componentOverride := range []*datadoghqv2alpha1.DatadogAgentComponentOverride{runnerOverrideForGroup(ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName]), groupOverride(group.Override)} {
		if componentOverride != nil {
			override.PodTemplateSpec(objLogger, podManagers, componentOverride, datadoghqv2alpha1.ClusterChecksRunnerComponentName, ddai.Name)
			override.Deployment(deployment, componentOverride)
		}
	}

	keepReplicas := false
	if autoscaled {
		setDefaultCPURequest(&deployment.Spec.Template.Spec)
		var err error
		if keepReplicas, err = r.deploymentScaled(ctx, deployment); err != nil {
			return reconcile.Result{}, err
		}
	}
	if keepReplicas {
		deployment.Spec.Replicas = nil
	} else if group.Name == componentccr.CoreGroupName && deployment.Spec.Replicas == nil && coreGroupSizingEnabled(ddai) {
		if err := r.sizeCoreGroup(ctx, deployment); err != nil {
			objLogger.Error(err, "sizing the core cluster checks runner group")
		}
	}
	if autoscaled && !keepReplicas && deployment.Spec.Replicas == nil {
		deployment.Spec.Replicas = groupAutoscaling(group).MinReplicas
	}

	// The DDA-to-DDAI conversion only stamps the token checksum on the runner override when the default runners are on.
	if dcaOverride := ddai.Spec.Override[datadoghqv2alpha1.ClusterAgentComponentName]; dcaOverride != nil {
		if checksum, ok := dcaOverride.Annotations[global.GetDCATokenChecksumAnnotationKey()]; ok {
			podManagers.Annotation().AddAnnotation(global.GetDCATokenChecksumAnnotationKey(), checksum)
		}
	}

	if r.options.UntaintControllerEnabled {
		componentagent.EnsureAgentNotReadyStartupToleration(objLogger, &podManagers.PodTemplateSpec().Spec)
	}

	if errs := global.ValidateFIPSVersions(podManagers); len(errs) > 0 {
		return reconcile.Result{}, utilerrors.NewAggregate(errs)
	}

	if r.options.RolloutOnConfigMapChangeEnabled {
		if err := r.annotateConfigMapsChecksum(ctx, deployment.Namespace, &deployment.Spec.Template, common.GetInstallInfoConfigMapName(ddai)); err != nil {
			return reconcile.Result{}, err
		}
	}

	return r.createOrUpdateDeployment(ctx, ddai, deployment, params.Status, noopComponentUpdateStatus)
}

// runnerOverrideForGroup returns the component-level override without the fields each group owns: its Deployment name
// and replica count.
func runnerOverrideForGroup(runnerOverride *datadoghqv2alpha1.DatadogAgentComponentOverride) *datadoghqv2alpha1.DatadogAgentComponentOverride {
	if runnerOverride == nil {
		return nil
	}
	runnerOverride = runnerOverride.DeepCopy()
	runnerOverride.Name = nil
	runnerOverride.Replicas = nil
	return runnerOverride
}

// groupOverride returns the group's override without a Deployment name, which the Operator derives from the group name.
func groupOverride(groupOverride *datadoghqv2alpha1.DatadogAgentComponentOverride) *datadoghqv2alpha1.DatadogAgentComponentOverride {
	if groupOverride == nil || groupOverride.Name == nil {
		return groupOverride
	}
	groupOverride = groupOverride.DeepCopy()
	groupOverride.Name = nil
	return groupOverride
}

func (r *Reconciler) cleanupOrphanedClusterChecksRunnerGroups(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, groups []componentccr.Group) error {
	wanted := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		wanted[group.Name] = struct{}{}
	}

	matchLabels := client.MatchingLabels{
		apicommon.AgentDeploymentComponentLabelKey: constants.DefaultClusterChecksRunnerResourceSuffix,
		kubernetes.AppKubernetesManageByLabelKey:   "datadog-operator",
		kubernetes.AppKubernetesPartOfLabelKey:     object.NewPartOfLabelValue(ddai).String(),
	}
	deploymentList := appsv1.DeploymentList{}
	if err := r.client.List(ctx, &deploymentList, matchLabels); err != nil {
		return err
	}

	for i := range deploymentList.Items {
		deployment := &deploymentList.Items[i]
		groupName, ok := deployment.Labels[componentccr.ClusterChecksRunnerGroupLabelKey]
		if !ok {
			continue
		}
		if _, stillWanted := wanted[groupName]; stillWanted {
			continue
		}
		if _, err := r.deleteDeploymentWithEvent(ctx, ddai, deployment); err != nil {
			return err
		}
	}

	return nil
}
