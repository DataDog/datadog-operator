// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/defaults"
	clusterchecksfeature "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/clusterchecks"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

func TestReconcileInstanceWindowsOverrideConflict(t *testing.T) {
	for _, tt := range []struct {
		name       string
		global     v2alpha1.GlobalConfig
		disabled   bool
		fips       bool
		noPrevious bool
	}{
		{name: "FIPS Agent preserves conflict", disabled: true, fips: true, global: v2alpha1.GlobalConfig{UseFIPSAgent: ptr.To(true)}},
		{name: "FIPS proxy preserves conflict", disabled: true, fips: true, global: v2alpha1.GlobalConfig{FIPS: &v2alpha1.FIPSConfig{Enabled: ptr.To(true)}}},
		{name: "FIPS Agent records new conflict", disabled: true, fips: true, noPrevious: true, global: v2alpha1.GlobalConfig{UseFIPSAgent: ptr.To(true)}},
		{name: "FIPS proxy records new conflict", disabled: true, fips: true, noPrevious: true, global: v2alpha1.GlobalConfig{FIPS: &v2alpha1.FIPSConfig{Enabled: ptr.To(true)}}},
		{name: "FIPS Agent clears resolved conflict", fips: true, global: v2alpha1.GlobalConfig{UseFIPSAgent: ptr.To(true)}},
		{name: "FIPS proxy clears resolved conflict", fips: true, global: v2alpha1.GlobalConfig{FIPS: &v2alpha1.FIPSConfig{Enabled: ptr.To(true)}}},
		{name: "completed check preserves active conflict", disabled: true},
		{name: "completed check clears resolved conflict"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			ddai := newRolloutTestDDAI()
			ddai.Labels = map[string]string{constants.ProfileLabelKey: "windows"}
			ddai.Annotations = map[string]string{kubernetes.ProviderAnnotationKey: kubernetes.WindowsProvider}
			ddai.Spec.Global = tt.global.DeepCopy()
			ddai.Spec.Global.Credentials = &v2alpha1.DatadogCredentials{
				APISecret: &v2alpha1.SecretConfig{SecretName: "datadog-secret", KeyName: "api-key"},
			}
			ddai.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {Disabled: ptr.To(tt.disabled)},
			}
			defaults.DefaultDatadogAgentSpec(&ddai.Spec)
			previous := metav1.NewTime(time.Unix(100, 0))
			condition.UpdateDatadogAgentInternalStatusConditions(&ddai.Status, previous, common.OverrideReconcileConflictConditionType, metav1.ConditionTrue, "OverrideConflict", "Agent component is set to disabled", true)
			wantConflict := *condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
			if tt.noPrevious {
				condition.DeleteDatadogAgentInternalStatusCondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
			}
			r := newRolloutTestReconciler(false)
			r.client = fake.NewClientBuilder().WithScheme(r.scheme).WithStatusSubresource(ddai).WithObjects(ddai).Build()
			require.NoError(t, r.client.Get(ctx, client.ObjectKeyFromObject(ddai), ddai))

			_, err := r.reconcileInstance(ctx, ddai)

			require.NoError(t, err)
			require.NoError(t, r.client.Get(ctx, client.ObjectKeyFromObject(ddai), ddai))
			windowsCondition := condition.GetDDAICondition(&ddai.Status, "WindowsAgentReconcile")
			require.NotNil(t, windowsCondition)
			if tt.fips {
				require.Equal(t, "WindowsFIPSUnsupported", windowsCondition.Reason)
			}
			conflict := condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
			if tt.disabled {
				require.NotNil(t, conflict)
				require.Equal(t, wantConflict.Message, conflict.Message)
				require.Equal(t, wantConflict.Status, conflict.Status)
				require.Equal(t, wantConflict.Reason, conflict.Reason)
				if !tt.noPrevious {
					require.Equal(t, wantConflict.LastTransitionTime, conflict.LastTransitionTime)
				}
			} else {
				require.Nil(t, conflict)
			}
		})
	}
}

func TestReconcileInstanceActivatesCoreClusterChecksRunnerGroup(t *testing.T) {
	for _, tt := range []struct {
		name          string
		profile       bool
		coreAvailable bool
		wantActivated bool
	}{
		{name: "core waits for an available runner"},
		{name: "core with an available runner is activated", coreAvailable: true, wantActivated: true},
		{name: "profile DDAIs don't activate core", profile: true, coreAvailable: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			ddai := newTestDDAI("foo", nil, true)
			ddai.Spec.Features.KubeStateMetricsCore = &v2alpha1.KubeStateMetricsCoreFeatureConfig{Enabled: ptr.To(true)}
			ddai.Spec.Global.Credentials = &v2alpha1.DatadogCredentials{
				APISecret: &v2alpha1.SecretConfig{SecretName: "datadog-secret", KeyName: "api-key"},
			}
			if tt.profile {
				ddai.Labels = map[string]string{constants.ProfileLabelKey: "linux"}
			}
			defaults.DefaultDatadogAgentSpec(&ddai.Spec)
			objects := []client.Object{ddai}
			if tt.coreAvailable {
				core := componentccr.NewClusterChecksRunnerGroupDeployment(ddai, &ddai.Spec, componentccr.Group{Name: componentccr.CoreGroupName})
				core.Generation = 1
				core.Status = appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2}
				objects = append(objects, core)
			}
			sch := testScheme()
			require.NoError(t, apiregistrationv1.AddToScheme(sch))
			r := newTestReconciler(sch, objects...)
			r.initializeComponentRegistry()
			require.NoError(t, r.client.Get(ctx, client.ObjectKeyFromObject(ddai), ddai))

			// The activation is recorded mid-reconcile, so the reconcile's own status update conflicts and the next one
			// writes the rest of the status.
			for range 2 {
				_, err := r.reconcileInstance(ctx, ddai)
				require.NoError(t, err)
				require.NoError(t, r.client.Get(ctx, client.ObjectKeyFromObject(ddai), ddai))
			}

			cond := condition.GetDDAICondition(&ddai.Status, common.CoreClusterChecksRunnerGroupActiveConditionType)
			if tt.profile {
				require.Empty(t, ddai.Status.ClusterChecksRunnerGroups)
				require.Nil(t, cond)
				return
			}
			require.Len(t, ddai.Status.ClusterChecksRunnerGroups, 1)
			require.Equal(t, tt.wantActivated, ddai.Status.ClusterChecksRunnerGroups[0].ActivatedAt != nil)
			require.NotNil(t, cond)
			require.Equal(t, tt.wantActivated, cond.Status == metav1.ConditionTrue)

			dca := &appsv1.Deployment{}
			require.NoError(t, r.client.Get(ctx, types.NamespacedName{Namespace: ddai.Namespace, Name: component.GetClusterAgentName(ddai)}, dca))
			runnerGroups := ""
			for _, env := range dca.Spec.Template.Spec.Containers[0].Env {
				if env.Name == clusterchecksfeature.DDClusterChecksRunnerGroups {
					runnerGroups = env.Value
				}
			}
			require.Equal(t, tt.wantActivated, strings.Contains(runnerGroups, `"core"`), runnerGroups)
		})
	}
}

func TestReconcileInstanceCoreClusterChecksRunnerGroupStickyUntilTurnedOff(t *testing.T) {
	ctx := context.Background()
	ddai := newTestDDAI("foo", nil, true)
	ddai.Spec.Features.KubeStateMetricsCore = &v2alpha1.KubeStateMetricsCoreFeatureConfig{Enabled: ptr.To(true)}
	ddai.Spec.Global.Credentials = &v2alpha1.DatadogCredentials{
		APISecret: &v2alpha1.SecretConfig{SecretName: "datadog-secret", KeyName: "api-key"},
	}
	defaults.DefaultDatadogAgentSpec(&ddai.Spec)
	core := componentccr.NewClusterChecksRunnerGroupDeployment(ddai, &ddai.Spec, componentccr.Group{Name: componentccr.CoreGroupName})
	core.Generation = 1
	core.Status = appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2}
	sch := testScheme()
	require.NoError(t, apiregistrationv1.AddToScheme(sch))
	r := newTestReconciler(sch, ddai, core)
	r.initializeComponentRegistry()

	reconcile := func() {
		t.Helper()
		for range 2 {
			require.NoError(t, r.client.Get(ctx, client.ObjectKeyFromObject(ddai), ddai))
			_, err := r.reconcileInstance(ctx, ddai)
			require.NoError(t, err)
		}
		require.NoError(t, r.client.Get(ctx, client.ObjectKeyFromObject(ddai), ddai))
	}
	dcaRunnerGroups := func() string {
		t.Helper()
		dca := &appsv1.Deployment{}
		require.NoError(t, r.client.Get(ctx, types.NamespacedName{Namespace: ddai.Namespace, Name: component.GetClusterAgentName(ddai)}, dca))
		for _, env := range dca.Spec.Template.Spec.Containers[0].Env {
			if env.Name == clusterchecksfeature.DDClusterChecksRunnerGroups {
				return env.Value
			}
		}
		return ""
	}

	reconcile()
	require.Len(t, ddai.Status.ClusterChecksRunnerGroups, 1)
	activatedAt := ddai.Status.ClusterChecksRunnerGroups[0].ActivatedAt
	require.NotNil(t, activatedAt)
	require.Contains(t, dcaRunnerGroups(), `"core"`)

	require.NoError(t, r.client.Get(ctx, client.ObjectKeyFromObject(core), core))
	core.Status = appsv1.DeploymentStatus{ObservedGeneration: core.Generation, Replicas: 2, UpdatedReplicas: 2}
	require.NoError(t, r.client.Status().Update(ctx, core))
	reconcile()
	require.Len(t, ddai.Status.ClusterChecksRunnerGroups, 1)
	require.NotNil(t, ddai.Status.ClusterChecksRunnerGroups[0].ActivatedAt, "an outage doesn't deactivate core")
	require.True(t, activatedAt.Equal(ddai.Status.ClusterChecksRunnerGroups[0].ActivatedAt))
	cond := condition.GetDDAICondition(&ddai.Status, common.CoreClusterChecksRunnerGroupActiveConditionType)
	require.NotNil(t, cond)
	require.Equal(t, metav1.ConditionTrue, cond.Status)
	require.Contains(t, dcaRunnerGroups(), `"core"`)

	delete(ddai.Annotations, v2alpha1.AnnotationExperimentalCoreChecksRunnerDefault)
	require.NoError(t, r.client.Update(ctx, ddai))
	reconcile()
	require.Empty(t, ddai.Status.ClusterChecksRunnerGroups)
	require.Nil(t, condition.GetDDAICondition(&ddai.Status, common.CoreClusterChecksRunnerGroupActiveConditionType))
	require.NotContains(t, dcaRunnerGroups(), `"core"`)
}
