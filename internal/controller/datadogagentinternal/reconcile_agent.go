// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component"
	componentagent "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/agent"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/global"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/override"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/providercaps"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/datadog"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/trace"
)

func (r *Reconciler) reconcileV2Agent(ctx context.Context, requiredComponents feature.RequiredComponents, features []feature.Feature,
	ddai *datadoghqv1alpha1.DatadogAgentInternal, resourcesManager feature.ResourceManagers, newStatus *datadoghqv1alpha1.DatadogAgentInternalStatus, provider string, conditionMessages map[string][]string) (result reconcile.Result, err error) {
	span, ctx := trace.StartSpan(ctx, trace.Tag(trace.TagAgentComponent, string(datadoghqv2alpha1.NodeAgentComponentName)))
	defer trace.FinishSpan(span, &err)
	var daemonset *appsv1.DaemonSet
	var podManagers feature.PodTemplateManagers

	daemonsetLogger := ctrl.LoggerFrom(ctx).WithValues("component", datadoghqv2alpha1.NodeAgentComponentName)
	ctx = ctrl.LoggerInto(ctx, daemonsetLogger)

	// requiredComponents needs to be taken into account in case a feature(s) changes and
	// a requiredComponent becomes disabled, in addition to taking into account override.Disabled
	disabledByOverride := false

	agentEnabled := requiredComponents.Agent.IsEnabled()
	singleContainerStrategyEnabled := requiredComponents.Agent.SingleContainerStrategyEnabled()

	// Windows is enabled ONLY on a profile-labeled DDAI carrying provider=windows (generated from
	// a DatadogAgentProfile that targets Windows nodes). A default DDAI must never be Windows-ified
	// — that would turn the cluster-wide node agent Windows-only and strand Linux nodes — so a
	// provider=windows annotation set directly on the DatadogAgent is intentionally ignored.
	windowsProfile := provider == kubernetes.WindowsProvider && isDDAILabeledWithProfile(ddai)

	// Start by creating the Default Agent daemonset
	daemonset = componentagent.NewDefaultAgentDaemonset(ddai, requiredComponents.Agent, component.GetAgentName(ddai))
	objLogger := daemonsetLogger.WithValues("object.kind", "DaemonSet", "object.namespace", daemonset.Namespace, "object.name", daemonset.Name)
	podManagers = feature.NewPodTemplateManagers(&daemonset.Spec.Template)

	// Set Global setting on the default daemonset
	global.ApplyGlobalSettingsNodeAgent(objLogger, podManagers, ddai.GetObjectMeta(), &ddai.Spec, resourcesManager, singleContainerStrategyEnabled, requiredComponents)

	// Apply provider-conditional global (default-layer) mutations. Runs after
	// global settings.
	global.ApplyGlobalNodeAgentSpec(podManagers, provider)

	// Apply features changes on the Deployment.Spec.Template.
	// Provider capabilities are applied immediately after each feature's ManageNodeAgent
	// so that each feature owns its provider correctness independently.
	var featErrors []error
	for _, feat := range features {
		// On the Windows provider path, features the support matrix marks Excluded do not run
		// their node-agent hooks; they'd inject config the Windows agent can't use
		// (eBPF/system-probe, etc.). The subsequent strip is the safety net for what slips through.
		if windowsProfile && feature.FeatureSupportLevel(provider, feat.ID()) == feature.Excluded {
			continue
		}
		var errFeat error
		if singleContainerStrategyEnabled {
			errFeat = feat.ManageSingleContainerNodeAgent(podManagers)
		} else {
			errFeat = feat.ManageNodeAgent(podManagers)
		}
		if errFeat != nil {
			featErrors = append(featErrors, errFeat)
			continue
		}
		// Apply provider capabilities after the feature's manage step regardless of
		// container strategy, so colocated provider mutations are not silently
		// dropped in single-container mode.
		if paf, ok := feat.(feature.ProviderAwareFeature); ok {
			providercaps.ApplyProviderCapabilities(podManagers, provider, paf.NodeAgentProviderCapabilities())
		}
	}
	if len(featErrors) > 0 {
		err = utilerrors.NewAggregate(featErrors)
		// The name override is only applied to the DaemonSet later, so resolve the name here.
		// Report the live DaemonSet's counts; nil (not found) leaves the previous counts.
		dsName := component.GetDaemonSetNameFromDatadogAgent(ddai, &ddai.Spec)
		currentDaemonset := &appsv1.DaemonSet{}
		if getErr := r.client.Get(ctx, types.NamespacedName{Namespace: daemonset.Namespace, Name: dsName}, currentDaemonset); getErr != nil {
			currentDaemonset = nil
			if !errors.IsNotFound(getErr) {
				daemonsetLogger.Error(getErr, "unable to get DaemonSet to report its status")
			}
		}
		updateDSStatusV2WithAgent(dsName, currentDaemonset, newStatus, metav1.NewTime(time.Now()), metav1.ConditionFalse, "AgentFeatureError", err.Error())
		return result, err
	}

	// If Override is defined for the node agent component, apply the override on the PodTemplateSpec, it will cascade to container.
	var componentOverrides []*datadoghqv2alpha1.DatadogAgentComponentOverride
	if componentOverride, ok := ddai.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName]; ok {
		componentOverrides = append(componentOverrides, componentOverride)
	}

	for _, componentOverride := range componentOverrides {
		if apiutils.BoolValue(componentOverride.Disabled) {
			disabledByOverride = true
		}
		override.PodTemplateSpec(objLogger, podManagers, componentOverride, datadoghqv2alpha1.NodeAgentComponentName, ddai.Name)
		override.DaemonSet(daemonset, componentOverride)
	}

	experimental.ApplyExperimentalOverrides(objLogger, ddai, podManagers)

	if r.options.UntaintControllerEnabled {
		componentagent.EnsureAgentNotReadyStartupToleration(objLogger, &podManagers.PodTemplateSpec().Spec)
	}

	if disabledByOverride && agentEnabled {
		// The override supersedes what's set in requiredComponents; update status to reflect the conflict
		condition.AppendDatadogAgentInternalStatusConditions(
			newStatus,
			conditionMessages,
			metav1.NewTime(time.Now()),
			common.OverrideReconcileConflictConditionType,
			metav1.ConditionTrue,
			"OverrideConflict",
			"Agent component is set to disabled",
			true,
		)
	}

	// Windows profile (DatadogAgentProfile targeting Windows nodes): the DaemonSet was built,
	// featured and overridden above like a Linux agent; now Windows-ify the pod contents.
	if windowsProfile {
		// FIPS + Windows is not supported: there is no -servercore-fips image, and the Linux
		// fips-proxy sidecar/config is stripped on Windows. Both FIPS mechanisms must be caught —
		// useFIPSAgent (FIPS agent flavor) AND fips.enabled (fips-proxy sidecar) — otherwise the
		// Windows agent would silently run non-FIPS (a compliance risk). Surface a condition and
		// remove the Windows DaemonSet instead of downgrading.
		fipsEnabled := ddai.Spec.Global != nil &&
			(apiutils.BoolValue(ddai.Spec.Global.UseFIPSAgent) ||
				(ddai.Spec.Global.FIPS != nil && apiutils.BoolValue(ddai.Spec.Global.FIPS.Enabled)))
		// Also catch FIPS requested via a -fips agent image tag override, which would otherwise be
		// silently rewritten to a non-FIPS -servercore image.
		if fipsEnabled || componentagent.HasFIPSAgentImage(&daemonset.Spec.Template.Spec) {
			condition.UpdateDatadogAgentInternalStatusConditions(
				newStatus,
				metav1.NewTime(time.Now()),
				"WindowsAgentReconcile",
				metav1.ConditionFalse,
				"WindowsFIPSUnsupported",
				"the windows provider is not supported with FIPS (global.useFIPSAgent or global.fips.enabled): no -servercore-fips image",
				true,
			)
			daemonsetLogger.Info("Removing Windows DaemonSet: FIPS (useFIPSAgent or fips.enabled) is enabled and FIPS is unsupported on Windows")
			// Delete any existing Windows DaemonSet so a non-FIPS agent does not keep running
			// under a FIPS-required configuration (compliance), rather than silently downgrading.
			if err := r.deleteV2DaemonSet(ctx, ddai, daemonset, newStatus); err != nil {
				return reconcile.Result{}, err
			}
			// Clear the Agent status unconditionally: deleteV2DaemonSet returns early (without
			// clearing status) if the DaemonSet is already gone, which would otherwise leave a
			// stale Agent status on the profile while FIPS blocks recreation.
			newStatus.Agent = nil
			return reconcile.Result{}, nil
		}
		// Windows is supported for this DDAI: clear any prior WindowsFIPSUnsupported condition
		// (e.g. after FIPS is turned back off) so the status reflects the healthy state.
		condition.UpdateDatadogAgentInternalStatusConditions(
			newStatus,
			metav1.NewTime(time.Now()),
			"WindowsAgentReconcile",
			metav1.ConditionTrue,
			"WindowsAgentReconcile",
			"windows agent reconciled",
			false,
		)
		logCollectionEnabled := false
		for _, feat := range features {
			if feat.ID() == feature.LogCollectionIDType {
				logCollectionEnabled = true
				break
			}
		}
		skippedContainerLogsPath := componentagent.ApplyWindowsPodTransformation(&daemonset.Spec.Template, ddai, logCollectionEnabled, windowsLogPaths(ddai))
		// Surface a configured containerLogsPath that overlaps the agent config dir and was dropped
		// (mounting it would re-shadow the seeded config); clear the condition otherwise so a fixed
		// path doesn't leave a stale warning. See AddWindowsLogCollectionVolumes.
		skipStatus := metav1.ConditionFalse
		skipMsg := "no overlapping containerLogsPath"
		if skippedContainerLogsPath != "" {
			skipStatus = metav1.ConditionTrue
			skipMsg = fmt.Sprintf("logCollection.containerLogsPath %q overlaps the Windows agent config dir C:/ProgramData/Datadog and was not mounted; set it to the container-runtime log-store subdirectory (a sibling of the config dir) instead", skippedContainerLogsPath)
			daemonsetLogger.Info("Windows log collection: skipping overlapping containerLogsPath", "containerLogsPath", skippedContainerLogsPath)
		}
		condition.UpdateDatadogAgentInternalStatusConditions(
			newStatus,
			metav1.NewTime(time.Now()),
			"WindowsLogCollectionPathSkipped",
			skipStatus,
			"OverlappingContainerLogsPath",
			skipMsg,
			// Only record True (a real skip) or clear an existing condition; don't create a
			// permanent False on healthy clusters that never configured an overlapping path.
			false,
		)
	}

	if disabledByOverride {
		if err := r.deleteV2DaemonSet(ctx, ddai, daemonset, newStatus); err != nil {
			return reconcile.Result{}, err
		}
		deleteStatusWithAgent(newStatus)
		if err := r.cleanupSystemProbeDaemonSet(ctx, ddai, daemonset, newStatus, ""); err != nil {
			return reconcile.Result{}, err
		}
		return reconcile.Result{}, nil
	}

	// Experimental: move system-probe into its own DaemonSet, after every pod mutation and before
	// the ConfigMap checksum so each DaemonSet only hashes the ConfigMaps it mounts.
	daemonset, systemProbeDaemonset, skipReason := experimental.ApplySystemProbeSplit(objLogger, ddai, &ddai.Spec, daemonset, singleContainerStrategyEnabled, windowsProfile, provider == kubernetes.GKEAutopilotProvider)
	if systemProbeDaemonset == nil {
		if err := r.cleanupSystemProbeDaemonSet(ctx, ddai, daemonset, newStatus, skipReason); err != nil {
			return reconcile.Result{}, err
		}
	}

	if r.options.RolloutOnConfigMapChangeEnabled {
		if err := r.annotateConfigMapsChecksum(ctx, ddai.Namespace, &daemonset.Spec.Template); err != nil {
			return result, err
		}
		if systemProbeDaemonset != nil {
			if err := r.annotateConfigMapsChecksum(ctx, ddai.Namespace, &systemProbeDaemonset.Spec.Template); err != nil {
				return result, err
			}
		}
	}

	nodeResult, nodeErr := r.createOrUpdateDaemonset(ctx, ddai, daemonset, newStatus, updateDSStatusV2WithAgent)
	if systemProbeDaemonset == nil || utils.ShouldReturn(nodeResult, nodeErr) {
		return nodeResult, nodeErr
	}
	condition.DeleteDatadogAgentInternalStatusCondition(newStatus, common.SystemProbeDaemonSetSkippedConditionType)
	return r.createOrUpdateDaemonset(ctx, ddai, systemProbeDaemonset, newStatus, updateDSStatusV2WithSystemProbe)
}

// updateDSStatusV2WithSystemProbe sets the SystemProbeDaemonSetReconcile condition. It never
// touches newStatus.Agent: the system-probe DaemonSet has no status field yet (conditions only).
func updateDSStatusV2WithSystemProbe(_ string, _ *appsv1.DaemonSet, newStatus *datadoghqv1alpha1.DatadogAgentInternalStatus, updateTime metav1.Time, status metav1.ConditionStatus, reason, message string) {
	condition.UpdateDatadogAgentInternalStatusConditions(newStatus, updateTime, common.SystemProbeDaemonSetReconcileConditionType, status, reason, message, true)
}

// cleanupSystemProbeDaemonSet deletes the system-probe DaemonSet of this node Agent DaemonSet,
// if any, on every path that does not split. The generic extraneous DaemonSet cleanup is
// disabled for DDAIs, so it is deleted by name. A non-empty skipReason records why the opt-in
// annotation did not split.
func (r *Reconciler) cleanupSystemProbeDaemonSet(ctx context.Context, ddai *datadoghqv1alpha1.DatadogAgentInternal, nodeAgentDS *appsv1.DaemonSet, newStatus *datadoghqv1alpha1.DatadogAgentInternalStatus, skipReason string) error {
	name := experimental.SystemProbeDaemonSetName(nodeAgentDS.Name)
	logger := ctrl.LoggerFrom(ctx).WithValues("object.kind", "DaemonSet", "object.namespace", nodeAgentDS.Namespace, "object.name", name)
	condition.DeleteDatadogAgentInternalStatusCondition(newStatus, common.SystemProbeDaemonSetReconcileConditionType)
	if skipReason != "" {
		// Log once per new skip reason, not on every reconcile.
		if previous := condition.GetDDAICondition(newStatus, common.SystemProbeDaemonSetSkippedConditionType); previous == nil || previous.Reason != skipReason || previous.Status != metav1.ConditionTrue {
			logger.Info("WARNING: system-probe DaemonSet requested but skipped; system-probe stays in the node Agent pod", "reason", skipReason)
		}
		condition.UpdateDatadogAgentInternalStatusConditions(newStatus, metav1.NewTime(time.Now()), common.SystemProbeDaemonSetSkippedConditionType,
			metav1.ConditionTrue, skipReason, fmt.Sprintf("system-probe DaemonSet not created: %s", skipReason), true)
	} else {
		condition.DeleteDatadogAgentInternalStatusCondition(newStatus, common.SystemProbeDaemonSetSkippedConditionType)
	}

	current := &appsv1.DaemonSet{}
	if err := r.client.Get(ctx, types.NamespacedName{Namespace: nodeAgentDS.Namespace, Name: name}, current); err != nil {
		if errors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !metav1.IsControlledBy(current, ddai) {
		// Never delete a DaemonSet this DDAI does not own (e.g. a user object with the same name).
		return nil
	}
	if err := r.client.Delete(ctx, current); err != nil && !errors.IsNotFound(err) {
		return err
	}
	logger.Info("Deleted system-probe DaemonSet")
	r.recordEvent(ddai, buildEventInfo(name, nodeAgentDS.Namespace, kubernetes.DaemonSetKind, datadog.DeletionEvent))
	return nil
}

// updateDSStatusV2WithAgent sets the agent status and the AgentReconcile condition.
// A False condition marks the agent Failed, keeping the counts of ds if it is not nil.
func updateDSStatusV2WithAgent(dsName string, ds *appsv1.DaemonSet, newStatus *datadoghqv1alpha1.DatadogAgentInternalStatus, updateTime metav1.Time, status metav1.ConditionStatus, reason, message string) {
	if status == metav1.ConditionFalse {
		newStatus.Agent = condition.UpdateDaemonSetStatusDDAIFailed(dsName, ds, newStatus.Agent, &updateTime)
	} else {
		newStatus.Agent = condition.UpdateDaemonSetStatusDDAI(dsName, ds, newStatus.Agent, &updateTime)
	}
	condition.UpdateDatadogAgentInternalStatusConditions(newStatus, updateTime, common.AgentReconcileConditionType, status, reason, message, true)
}

func (r *Reconciler) deleteV2DaemonSet(ctx context.Context, ddai *datadoghqv1alpha1.DatadogAgentInternal, ds *appsv1.DaemonSet, newStatus *datadoghqv1alpha1.DatadogAgentInternalStatus) error {
	err := r.client.Delete(ctx, ds)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil
		}
		return err
	}
	ctrl.LoggerFrom(ctx).WithValues("object.kind", "DaemonSet", "object.namespace", ds.Namespace, "object.name", ds.Name).Info("Deleted DaemonSet")
	event := buildEventInfo(ds.Name, ds.Namespace, kubernetes.DaemonSetKind, datadog.DeletionEvent)
	r.recordEvent(ddai, event)
	newStatus.Agent = nil

	return nil
}

func deleteStatusWithAgent(newStatus *datadoghqv1alpha1.DatadogAgentInternalStatus) {
	newStatus.Agent = nil
	condition.DeleteDatadogAgentInternalStatusCondition(newStatus, common.AgentReconcileConditionType)
}

// isDDAILabeledWithProfile returns true if the DDAI is labeled with a non-default profile.
func isDDAILabeledWithProfile(ddai *datadoghqv1alpha1.DatadogAgentInternal) bool {
	labels := ddai.GetLabels()
	if labels == nil {
		return false
	}
	return labels[constants.ProfileLabelKey] != ""
}
