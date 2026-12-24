// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha2"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

const coreAutoscalerName = "foo-cluster-checks-runner-core"

func newAutoscalingTestReconciler(t *testing.T, pods int64) *Reconciler {
	t.Helper()
	sch := testScheme()
	require.NoError(t, v1alpha2.AddToScheme(sch))
	r := newTestReconciler(sch)
	r.platformInfo = podAutoscalerPlatformInfo("v1alpha2", "v1alpha1")
	r.coreSizer = newCoreGroupSizer(&countsReader{counts: podCounts(pods)})
	return r
}

func podAutoscalerPlatformInfo(versions ...string) kubernetes.PlatformInfo {
	lists := []*metav1.APIResourceList{{GroupVersion: "datadoghq.com/v2alpha1", APIResources: []metav1.APIResource{{Kind: "DatadogAgent"}}}}
	for _, version := range versions {
		lists = append(lists, &metav1.APIResourceList{GroupVersion: "datadoghq.com/" + version, APIResources: []metav1.APIResource{{Kind: podAutoscalerKind}}})
	}
	group := &metav1.APIGroup{Name: "datadoghq.com", PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "datadoghq.com/v2alpha1"}}
	return kubernetes.NewPlatformInfo(nil, []*metav1.APIGroup{group}, lists)
}

func newRunnersDDAI(groups []componentccr.Group) *datadoghqv1alpha1.DatadogAgentInternal {
	ddai := newTestDDAI("foo", groups, true)
	ddai.Spec.Features.ClusterChecks.UseClusterChecksRunners = new(true)
	return ddai
}

func newAutoscaledDDAI() *datadoghqv1alpha1.DatadogAgentInternal {
	ddai := newRunnersDDAI(nil)
	ddai.UID = "ddai-uid"
	ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling] = "true"
	return ddai
}

func coreAutoscaler(t *testing.T, r *Reconciler) *v1alpha2.DatadogPodAutoscaler {
	t.Helper()
	dpa := &v1alpha2.DatadogPodAutoscaler{}
	err := r.client.Get(context.Background(), types.NamespacedName{Namespace: "ns-1", Name: coreAutoscalerName}, dpa)
	if apierrors.IsNotFound(err) {
		return nil
	}
	require.NoError(t, err)
	return dpa
}

func TestReconcileCoreGroupAutoscaler(t *testing.T) {
	ctx := context.Background()
	r := newAutoscalingTestReconciler(t, 40_000)
	ddai := newAutoscaledDDAI()
	require.NoError(t, reconcileGroupsWith(r, ddai, true))

	dpa := coreAutoscaler(t, r)
	require.NotNil(t, dpa)
	assert.True(t, metav1.IsControlledBy(dpa, ddai))
	assert.Equal(t, apicommon.DatadogPodAutoscalerLocalOwner, dpa.Spec.Owner)
	assert.Equal(t, autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: coreAutoscalerName}, dpa.Spec.TargetRef)
	assert.Equal(t, new(int32(1)), dpa.Spec.Constraints.MinReplicas)
	assert.Equal(t, new(int32(3)), dpa.Spec.Constraints.MaxReplicas)
	assert.Equal(t, new(int32(3)), coreDeployment(t, r).Spec.Replicas, "sizing seeds a new Deployment")

	resourceVersion := dpa.ResourceVersion
	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	assert.Equal(t, resourceVersion, coreAutoscaler(t, r).ResourceVersion, "an unchanged DatadogPodAutoscaler is not written")

	dpa.Spec.Constraints.MaxReplicas = new(int32(50))
	dpa.Annotations = map[string]string{"autoscaling.datadoghq.com/pause": "true"}
	require.NoError(t, r.client.Update(ctx, dpa))
	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	dpa = coreAutoscaler(t, r)
	assert.Equal(t, new(int32(3)), dpa.Spec.Constraints.MaxReplicas, "drift is restored")
	assert.Equal(t, "true", dpa.Annotations["autoscaling.datadoghq.com/pause"], "annotations from others are kept")
}

func TestCoreGroupAutoscalerOwnsReplicas(t *testing.T) {
	for name, groups := range map[string][]componentccr.Group{
		"sized by the Operator":    nil,
		"configured replica count": {{Name: componentccr.CoreGroupName, Override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Replicas: new(int32(3))}}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAutoscalingTestReconciler(t, 40_000)
			ddai := func(env string) *datadoghqv1alpha1.DatadogAgentInternal {
				ddai := withRunnerEnv(newRunnersDDAI(groups), env)
				ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling] = "true"
				return ddai
			}
			require.NoError(t, reconcileGroupsWith(r, ddai("a"), true))
			require.Equal(t, new(int32(3)), coreDeployment(t, r).Spec.Replicas)

			scaleCoreDeployment(t, r, 2)
			require.NoError(t, reconcileGroupsWith(r, ddai("b"), true))
			deployment := coreDeployment(t, r)
			assert.Equal(t, "b", runnerEnvValue(deployment), "the Deployment was updated")
			assert.Equal(t, new(int32(2)), deployment.Spec.Replicas)

			off := ddai("b")
			delete(off.Annotations, datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling)
			require.NoError(t, reconcileGroupsWith(r, off, true))
			assert.Nil(t, coreAutoscaler(t, r))
			assert.Equal(t, new(int32(3)), coreDeployment(t, r).Spec.Replicas, "the Operator takes the count back")
		})
	}
}

func TestCoreGroupAutoscalerLeavesZero(t *testing.T) {
	replicas := func(count int32) []componentccr.Group {
		return []componentccr.Group{{Name: componentccr.CoreGroupName, Override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Replicas: new(count)}}}
	}
	for name, tt := range map[string]struct {
		groups    []componentccr.Group
		sizingOff bool
		want      int32
	}{
		"sized by the Operator": {want: 3},
		"sizing off":            {sizingOff: true, want: 1},
		"configured count":      {groups: replicas(2), want: 2},
		"configured zero":       {groups: replicas(0), want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAutoscalingTestReconciler(t, 40_000)
			ddai := newRunnersDDAI(tt.groups)
			ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling] = "true"
			if tt.sizingOff {
				ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalCoreGroupSizing] = "false"
			}
			for range 2 {
				require.NoError(t, reconcileGroupsWith(r, ddai, true))
			}
			scaleCoreDeployment(t, r, 0)
			require.NoError(t, reconcileGroupsWith(r, ddai, true))
			assert.Equal(t, new(tt.want), coreDeployment(t, r).Spec.Replicas)
		})
	}
}

func TestCoreGroupAutoscalingCPURequest(t *testing.T) {
	cpu := func(quantity string) corev1.ResourceList {
		return corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(quantity)}
	}
	memory := corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("300Mi")}
	override := func(resources corev1.ResourceRequirements) *datadoghqv2alpha1.DatadogAgentComponentOverride {
		return &datadoghqv2alpha1.DatadogAgentComponentOverride{Containers: map[apicommon.AgentContainerName]*datadoghqv2alpha1.DatadogAgentGenericContainer{
			apicommon.ClusterChecksRunnersContainerName: {Resources: &resources},
		}}
	}
	for name, tt := range map[string]struct {
		runner *datadoghqv2alpha1.DatadogAgentComponentOverride
		group  *datadoghqv2alpha1.DatadogAgentComponentOverride
		want   corev1.ResourceRequirements
		off    corev1.ResourceRequirements
	}{
		"no request": {want: corev1.ResourceRequirements{Requests: cpu("200m")}},
		"request on the runners": {
			runner: override(corev1.ResourceRequirements{Requests: cpu("50m")}),
			want:   corev1.ResourceRequirements{Requests: cpu("50m")},
			off:    corev1.ResourceRequirements{Requests: cpu("50m")},
		},
		"request on the group": {
			group: override(corev1.ResourceRequirements{Requests: cpu("1")}),
			want:  corev1.ResourceRequirements{Requests: cpu("1")},
			off:   corev1.ResourceRequirements{Requests: cpu("1")},
		},
		"limit only": {
			runner: override(corev1.ResourceRequirements{Limits: cpu("100m")}),
			want:   corev1.ResourceRequirements{Limits: cpu("100m")},
			off:    corev1.ResourceRequirements{Limits: cpu("100m")},
		},
		"memory only": {
			runner: override(corev1.ResourceRequirements{Requests: memory}),
			want:   corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: memory[corev1.ResourceMemory]}},
			off:    corev1.ResourceRequirements{Requests: memory},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAutoscalingTestReconciler(t, 0)
			var groups []componentccr.Group
			if tt.group != nil {
				groups = []componentccr.Group{{Name: componentccr.CoreGroupName, Override: tt.group}}
			}
			ddai := newRunnersDDAI(groups)
			if tt.runner != nil {
				if ddai.Spec.Override == nil {
					ddai.Spec.Override = map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride{}
				}
				ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName] = tt.runner
			}
			assertResources := func(want corev1.ResourceRequirements) {
				t.Helper()
				require.NoError(t, reconcileGroupsWith(r, ddai, true))
				containers := coreDeployment(t, r).Spec.Template.Spec.Containers
				require.Len(t, containers, 1)
				got := containers[0].Resources
				assert.True(t, apiequality.Semantic.DeepEqual(want, got), "want %v, got %v", want, got)
			}

			assertResources(tt.off)
			ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling] = "true"
			assertResources(tt.want)
			delete(ddai.Annotations, datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling)
			assertResources(tt.off)
		})
	}
}

func TestCoreGroupAutoscalerDeletedWithTheGroup(t *testing.T) {
	r := newAutoscalingTestReconciler(t, 0)
	ddai := newAutoscaledDDAI()
	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	require.NotNil(t, coreAutoscaler(t, r))

	delete(ddai.Annotations, datadoghqv2alpha1.AnnotationExperimentalCoreChecksRunnerDefault)
	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	assert.Nil(t, coreAutoscaler(t, r))
	assert.Empty(t, listDeployments(t, r))
}

func TestCoreGroupAutoscalerNotOwned(t *testing.T) {
	r := newAutoscalingTestReconciler(t, 0)
	foreign := &v1alpha2.DatadogPodAutoscaler{ObjectMeta: metav1.ObjectMeta{Namespace: "ns-1", Name: coreAutoscalerName}}
	require.NoError(t, r.client.Create(context.Background(), foreign))

	ddai := newAutoscaledDDAI()
	require.ErrorContains(t, reconcileGroupsWith(r, ddai, true), "not managed by the Operator")
	assert.Empty(t, coreAutoscaler(t, r).Spec.TargetRef.Name)

	delete(ddai.Annotations, datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling)
	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	assert.NotNil(t, coreAutoscaler(t, r))
}

func TestCoreGroupAutoscalerDeleteErrors(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: "datadoghq.com", Resource: "datadogpodautoscalers"}, coreAutoscalerName, nil)
	for name, tt := range map[string]struct {
		getErr         error
		wantErr        bool
		wantDeployment bool
	}{
		"forbidden doesn't block the group":                 {getErr: forbidden, wantDeployment: true},
		"a removed CRD doesn't block the group":             {getErr: &apimeta.NoKindMatchError{}, wantDeployment: true},
		"another error leaves the group's Deployment alone": {getErr: errors.New("unavailable"), wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAutoscalingTestReconciler(t, 0)
			r.apiReader = interceptor.NewClient(r.client.(client.WithWatch), interceptor.Funcs{
				Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return tt.getErr
				},
			})
			err := reconcileGroupsWith(r, newTestDDAI("foo", nil, true), true)
			assert.Equal(t, tt.wantErr, err != nil)
			assert.Equal(t, tt.wantDeployment, len(listDeployments(t, r)) == 1)
		})
	}
}

func TestCoreGroupAutoscalingPrerequisites(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*Reconciler, *datadoghqv1alpha1.DatadogAgentInternal)
		want   bool
	}{
		"met": {change: func(*Reconciler, *datadoghqv1alpha1.DatadogAgentInternal) {}, want: true},
		"annotation unset": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			delete(ddai.Annotations, datadoghqv2alpha1.AnnotationExperimentalCoreRunnerGroupAutoscaling)
		}},
		"core group off": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			delete(ddai.Annotations, datadoghqv2alpha1.AnnotationExperimentalCoreChecksRunnerDefault)
		}},
		"no dedicated runners": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Spec.Features.ClusterChecks.UseClusterChecksRunners = new(false)
		}},
		"no CRD": {change: func(r *Reconciler, _ *datadoghqv1alpha1.DatadogAgentInternal) {
			r.platformInfo = kubernetes.PlatformInfo{}
		}},
		"only the v1alpha1 CRD": {change: func(r *Reconciler, _ *datadoghqv1alpha1.DatadogAgentInternal) {
			r.platformInfo = podAutoscalerPlatformInfo("v1alpha1")
		}},
		"v1alpha2 CRD listed last": {change: func(r *Reconciler, _ *datadoghqv1alpha1.DatadogAgentInternal) {
			r.platformInfo = podAutoscalerPlatformInfo("v1alpha1", "v1alpha2")
		}, want: true},
		"workload autoscaling explicitly off": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Spec.Features.Autoscaling = &datadoghqv2alpha1.AutoscalingFeatureConfig{Workload: &datadoghqv2alpha1.WorkloadAutoscalingFeatureConfig{Enabled: new(false)}}
		}},
		"admission controller off": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Spec.Features.AdmissionController.Enabled = new(false)
		}},
		"Remote Configuration off": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Spec.Features.RemoteConfiguration.Enabled = new(false)
		}},
		"Orchestrator Explorer off": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Spec.Features.OrchestratorExplorer.Enabled = new(false)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAutoscalingTestReconciler(t, 0)
			ddai := newAutoscaledDDAI()
			tt.change(r, ddai)

			r.enableCoreGroupAutoscaling(ddai)
			autoscaling := ddai.Spec.Features.Autoscaling
			enabled := autoscaling != nil && autoscaling.Workload != nil && *autoscaling.Workload.Enabled
			assert.Equal(t, tt.want, enabled)

			require.NoError(t, reconcileGroupsWith(r, ddai, true))
			dpas := &v1alpha2.DatadogPodAutoscalerList{}
			require.NoError(t, r.client.List(context.Background(), dpas))
			assert.Equal(t, tt.want, len(dpas.Items) == 1)
		})
	}
}
