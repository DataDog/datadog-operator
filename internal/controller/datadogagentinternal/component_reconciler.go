// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	componentagent "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/agent"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/global"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/override"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/trace"
)

// checkComponentEnabledWithOverride is a helper function that determines if a component is enabled
// based on both feature requirements and override settings. This is the default logic used by most components.
// Returns (enabled, conflict) where:
//   - enabled=true, conflict=false: component should be reconciled normally
//   - enabled=true, conflict=true: component enabled in features but disabled via override (cleanup with conflict status)
//   - enabled=false, conflict=true: component disabled in features but has override config (cleanup with conflict status)
//   - enabled=false, conflict=false: component disabled (cleanup without conflict status)
func checkComponentEnabledWithOverride(
	componentName datadoghqv2alpha1.ComponentName,
	componentRequired bool,
	overrides map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride,
) (enabled bool, conflict bool) {
	// Check if there's an override for this component
	if componentOverride, ok := overrides[componentName]; ok {
		// If override explicitly disables the component
		if apiutils.BoolValue(componentOverride.Disabled) {
			// Conflict: component is enabled in features but disabled via override
			if componentRequired {
				return false, true
			}
			// No conflict: both features and override disable it
			return false, false
		}
		// Override exists with configuration but doesn't disable
		// If component is disabled in features, this is a conflict (user trying to configure disabled component)
		if !componentRequired {
			return false, true
		}
	}

	// No override or override doesn't disable: use feature setting
	return componentRequired, false
}

// ComponentReconciler defines the interface that all deployment/daemonset components must implement
type ComponentReconciler interface {
	// Name returns the component name (e.g., "clusterAgent", "clusterChecksRunner")
	Name() datadoghqv2alpha1.ComponentName

	// IsEnabled checks if this component should be reconciled based on requiredComponents and override settings
	// Returns (enabled, conflict) where:
	//   - enabled=true, conflict=false: component should be reconciled normally
	//   - enabled=true, conflict=true: component enabled in features but disabled via override (cleanup with conflict status)
	//   - enabled=false, conflict=*: component disabled (cleanup without conflict status if conflict=false)
	IsEnabled(requiredComponents feature.RequiredComponents, overrides map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride) (enabled bool, conflict bool)

	// GetConditionType returns the condition type used for status updates
	GetConditionType() string

	// GetGlobalSettingsFunc returns the function to apply global settings to the component
	GetGlobalSettingsFunc() func(logger logr.Logger, podManagers feature.PodTemplateManagers, ddai metav1.Object, spec *datadoghqv2alpha1.DatadogAgentSpec, resourceManagers feature.ResourceManagers, requiredComponents feature.RequiredComponents)

	// GetNewDeploymentFunc returns the function to create a new deployment for the component
	GetNewDeploymentFunc() func(ddai metav1.Object, spec *datadoghqv2alpha1.DatadogAgentSpec) *appsv1.Deployment

	// GetManageFeatureFunc returns the function to manage features for the component.
	// provider is the current DDAI provider annotation value; components that apply
	// provider-conditional mutations (e.g. ClusterAgent) use it in the returned closure.
	GetManageFeatureFunc(provider string) func(feat feature.Feature, managers feature.PodTemplateManagers) error

	// UpdateStatus updates the status of the component
	UpdateStatus(deployment *appsv1.Deployment, newStatus *v1alpha1.DatadogAgentInternalStatus, updateTime metav1.Time, status metav1.ConditionStatus, reason, message string)

	// DeleteStatus deletes the status of the component
	DeleteStatus(newStatus *v1alpha1.DatadogAgentInternalStatus, conditionType string)

	// ForceDeleteComponent returns true if the component should be force deleted
	ForceDeleteComponent(ddai *v1alpha1.DatadogAgentInternal, requiredComponents feature.RequiredComponents) bool

	// CleanupDependencies deletes any dependencies associated with the component
	CleanupDependencies(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, resourcesManager feature.ResourceManagers) (reconcile.Result, error)
}

// ReconcileComponentParams bundles common parameters needed by all components
type ReconcileComponentParams struct {
	DDAI               *v1alpha1.DatadogAgentInternal
	RequiredComponents feature.RequiredComponents
	Features           []feature.Feature
	ResourceManagers   feature.ResourceManagers
	Status             *v1alpha1.DatadogAgentInternalStatus
	ConditionMessages  map[string][]string
	Provider           string
}

// ComponentRegistry manages the registration and reconciliation of all components
type ComponentRegistry struct {
	components []ComponentReconciler
	reconciler *Reconciler
}

// NewComponentRegistry creates a new component registry
func NewComponentRegistry(reconciler *Reconciler) *ComponentRegistry {
	return &ComponentRegistry{
		components: make([]ComponentReconciler, 0),
		reconciler: reconciler,
	}
}

// Register adds a component to the registry
func (r *ComponentRegistry) Register(component ComponentReconciler) {
	r.components = append(r.components, component)
}

// ReconcileComponents reconciles all registered components in order
func (r *ComponentRegistry) ReconcileComponents(ctx context.Context, params *ReconcileComponentParams) (reconcile.Result, error) {
	var result reconcile.Result
	now := metav1.NewTime(time.Now())

	for _, comp := range r.components {
		// Check if component is enabled and if there's a conflict
		enabled, conflict := comp.IsEnabled(params.RequiredComponents, params.DDAI.Spec.Override)

		var res reconcile.Result
		var err error

		if !enabled {
			// Component is disabled, clean it up
			if conflict {
				// Set conflict status condition
				condition.AppendDatadogAgentInternalStatusConditions(
					params.Status,
					params.ConditionMessages,
					now,
					common.OverrideReconcileConflictConditionType,
					metav1.ConditionTrue,
					"OverrideConflict",
					fmt.Sprintf("%s component is set to disabled", comp.Name()),
					true,
				)
			}
			res, err = r.Cleanup(ctx, params, comp)
		} else {
			res, err = r.reconcileComponent(ctx, params, comp)
		}

		if utils.ShouldReturn(res, err) {
			return res, err
		}

		// Merge result (preserve requeue settings)
		if !res.IsZero() {
			result = res
		}
	}

	return result, nil
}

// CleanupDisabledDependencies removes the dependencies of disabled components from the dependency store.
// Features and global settings register them without looking at `override.<component>.disabled`, so this must
// run before the store is applied. Otherwise the dependencies are created and deleted on every reconcile.
func (r *ComponentRegistry) CleanupDisabledDependencies(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, requiredComponents feature.RequiredComponents, resourceManagers feature.ResourceManagers) error {
	for _, comp := range r.components {
		if enabled, _ := comp.IsEnabled(requiredComponents, ddai.Spec.Override); enabled {
			continue
		}
		if _, err := comp.CleanupDependencies(ctx, ddai, resourceManagers); err != nil {
			return fmt.Errorf("cleaning up the dependencies of disabled component %s: %w", comp.Name(), err)
		}
	}
	return nil
}

// reconcileComponent reconciles a single component
func (r *ComponentRegistry) reconcileComponent(ctx context.Context, params *ReconcileComponentParams, component ComponentReconciler) (result reconcile.Result, err error) {
	span, ctx := trace.StartSpan(ctx, trace.Tag(trace.TagAgentComponent, string(component.Name())))
	defer trace.FinishSpan(span, &err)
	now := metav1.NewTime(time.Now())

	// Start by creating the Default deployment
	// Pass params.DDAI directly (not GetObjectMeta()) so that getCommonLabels can
	// type-assert to *v1alpha1.DatadogAgentInternal and read spec.global.commonLabels.
	deployment := component.GetNewDeploymentFunc()(params.DDAI, &params.DDAI.Spec)
	objLogger := ctrl.LoggerFrom(ctx).WithValues("object.kind", "Deployment", "object.namespace", deployment.Namespace, "object.name", deployment.Name)
	podManagers := feature.NewPodTemplateManagers(&deployment.Spec.Template)

	// Set Global setting on the default deployment
	component.GetGlobalSettingsFunc()(objLogger, podManagers, params.DDAI, &params.DDAI.Spec, params.ResourceManagers, params.RequiredComponents)

	// Apply features changes on the Deployment.Spec.Template.
	// Each component's GetManageFeatureFunc owns any provider-conditional mutations it needs.
	manageFeature := component.GetManageFeatureFunc(params.Provider)
	var featErrors []error
	for _, feat := range params.Features {
		if errFeat := manageFeature(feat, podManagers); errFeat != nil {
			featErrors = append(featErrors, errFeat)
		}
	}
	if len(featErrors) > 0 {
		err := utilerrors.NewAggregate(featErrors)
		component.UpdateStatus(deployment, params.Status, now, metav1.ConditionFalse, fmt.Sprintf("%s feature error", component.Name()), err.Error())
		return result, err
	}

	// Check for force delete (e.g., CCR when ClusterAgent is disabled)
	if component.ForceDeleteComponent(params.DDAI, params.RequiredComponents) {
		return r.Cleanup(ctx, params, component)
	}

	// If Override is defined for the component, apply the override on the PodTemplateSpec, it will cascade to container.
	if componentOverride, ok := params.DDAI.Spec.Override[component.Name()]; ok {
		override.PodTemplateSpec(objLogger, podManagers, componentOverride, component.Name(), params.DDAI.Name)
		override.Deployment(deployment, componentOverride)
	}

	// When the untaint controller is enabled, tolerate the agent-not-ready startup taint on
	// these Operator-managed Deployments so they can schedule on a cold cluster before the
	// first node Agent is Ready, mirroring the node Agent DaemonSet. Applied after overrides
	// so a user-supplied toleration wins (this is a no-op if already tolerated).
	if r.reconciler.options.UntaintControllerEnabled {
		componentagent.EnsureAgentNotReadyStartupToleration(objLogger, &podManagers.PodTemplateSpec().Spec)
	}

	if errs := global.ValidateFIPSVersions(podManagers); len(errs) > 0 {
		err := utilerrors.NewAggregate(errs)
		component.UpdateStatus(deployment, params.Status, now, metav1.ConditionFalse, fmt.Sprintf("%s FIPS version error", component.Name()), err.Error())
		return result, err
	}

	if r.reconciler.options.RolloutOnConfigMapChangeEnabled {
		if err = r.reconciler.annotateConfigMapsChecksum(ctx, deployment.Namespace, &deployment.Spec.Template, common.GetInstallInfoConfigMapName(params.DDAI)); err != nil {
			component.UpdateStatus(deployment, params.Status, now, metav1.ConditionFalse, fmt.Sprintf("%s configmap checksum error", component.Name()), err.Error())
			return result, err
		}
	}

	res, err := r.reconciler.createOrUpdateDeployment(ctx, params.DDAI, deployment, params.Status, component.UpdateStatus)

	if err == nil {
		// Update condition to success since the deployment was created or updated successfully
		condition.UpdateDatadogAgentInternalStatusConditions(
			params.Status,
			now,
			component.GetConditionType(),
			metav1.ConditionTrue,
			"reconcile_succeed",
			"reconcile succeed",
			false,
		)
	}

	return res, err
}

// Cleanup removes the component deployment, associated resources and updates status
func (r *ComponentRegistry) Cleanup(ctx context.Context, params *ReconcileComponentParams, component ComponentReconciler) (_ reconcile.Result, err error) {
	span, ctx := trace.StartSpan(ctx, trace.Tag(trace.TagAgentComponent, string(component.Name())))
	defer trace.FinishSpan(span, &err)
	deployment := component.GetNewDeploymentFunc()(params.DDAI, &params.DDAI.Spec)

	// Apply the name override so we delete the correct deployment
	if componentOverride, ok := params.DDAI.Spec.Override[component.Name()]; ok {
		override.Deployment(deployment, componentOverride)
	}

	ctx = ctrl.LoggerInto(ctx, ctrl.LoggerFrom(ctx).WithValues(
		"object.kind", "Deployment",
		"object.namespace", deployment.Namespace,
		"object.name", deployment.Name,
	))

	result, err := r.reconciler.deleteDeploymentWithEvent(ctx, params.DDAI, deployment)

	if err != nil {
		return result, err
	}

	// Do status and other resource cleanup if the deployment was deleted successfully
	if result, err = component.CleanupDependencies(ctx, params.DDAI, params.ResourceManagers); err != nil {
		return result, err
	}
	component.DeleteStatus(params.Status, component.GetConditionType())

	return result, nil
}

// GetComponent returns a registered component by name
func (r *ComponentRegistry) GetComponent(name datadoghqv2alpha1.ComponentName) ComponentReconciler {
	for _, comp := range r.components {
		if comp.Name() == name {
			return comp
		}
	}
	return nil
}

// ListComponents returns all registered components
func (r *ComponentRegistry) ListComponents() []ComponentReconciler {
	return r.components
}
