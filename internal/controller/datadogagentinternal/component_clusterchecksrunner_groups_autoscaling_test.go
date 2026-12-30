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

func newAutoscaledDDAI(groups ...componentccr.Group) *datadoghqv1alpha1.DatadogAgentInternal {
	ddai := newTestDDAI("foo", groups, true)
	ddai.UID = "ddai-uid"
	ddai.Spec.Global.ClusterName = new("test-cluster")
	ddai.Spec.Features.ClusterChecks.UseClusterChecksRunners = new(true)
	return ddai
}

func coreGroup(override *datadoghqv2alpha1.DatadogAgentComponentOverride, autoscaled bool) componentccr.Group {
	return componentccr.Group{Name: componentccr.CoreGroupName, Override: override, Autoscaling: &componentccr.GroupAutoscaling{Enabled: new(autoscaled)}}
}

func autoscalerNames(t *testing.T, r *Reconciler) []string {
	t.Helper()
	list := &v1alpha2.DatadogPodAutoscalerList{}
	require.NoError(t, r.client.List(context.Background(), list))
	names := []string{}
	for _, dpa := range list.Items {
		names = append(names, dpa.Name)
	}
	return names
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
	for name, override := range map[string]*datadoghqv2alpha1.DatadogAgentComponentOverride{
		"sized by the Operator":    nil,
		"configured replica count": {Replicas: new(int32(3))},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAutoscalingTestReconciler(t, 40_000)
			ddai := func(env string, autoscaled bool) *datadoghqv1alpha1.DatadogAgentInternal {
				return withRunnerEnv(newAutoscaledDDAI(coreGroup(override, autoscaled)), env)
			}
			require.NoError(t, reconcileGroupsWith(r, ddai("a", true), true))
			require.Equal(t, new(int32(3)), coreDeployment(t, r).Spec.Replicas)

			scaleCoreDeployment(t, r, 2)
			require.NoError(t, reconcileGroupsWith(r, ddai("b", true), true))
			deployment := coreDeployment(t, r)
			assert.Equal(t, "b", runnerEnvValue(deployment), "the Deployment was updated")
			assert.Equal(t, new(int32(2)), deployment.Spec.Replicas)

			require.NoError(t, reconcileGroupsWith(r, ddai("b", false), true))
			assert.Nil(t, coreAutoscaler(t, r))
			assert.Equal(t, new(int32(3)), coreDeployment(t, r).Spec.Replicas, "the Operator takes the count back")
		})
	}
}

func TestCoreGroupAutoscalerLeavesZero(t *testing.T) {
	for name, tt := range map[string]struct {
		override  *datadoghqv2alpha1.DatadogAgentComponentOverride
		sizingOff bool
		want      int32
	}{
		"sized by the Operator": {want: 3},
		"sizing off":            {sizingOff: true, want: 1},
		"configured count":      {override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Replicas: new(int32(2))}, want: 2},
		"configured zero":       {override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Replicas: new(int32(0))}, want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAutoscalingTestReconciler(t, 40_000)
			ddai := newAutoscaledDDAI(coreGroup(tt.override, true))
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
			assertResources := func(want corev1.ResourceRequirements, autoscaled bool) {
				t.Helper()
				ddai := newAutoscaledDDAI(coreGroup(tt.group, autoscaled))
				if tt.runner != nil {
					ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName] = tt.runner
				}
				require.NoError(t, reconcileGroupsWith(r, ddai, true))
				containers := coreDeployment(t, r).Spec.Template.Spec.Containers
				require.Len(t, containers, 1)
				got := containers[0].Resources
				assert.True(t, apiequality.Semantic.DeepEqual(want, got), "want %v, got %v", want, got)
			}

			assertResources(tt.off, false)
			assertResources(tt.want, true)
			assertResources(tt.off, false)
		})
	}
}

func TestGroupAutoscalerSettings(t *testing.T) {
	r := newAutoscalingTestReconciler(t, 0)
	require.NoError(t, reconcileGroupsWith(r, newAutoscaledDDAI(
		componentccr.Group{Name: componentccr.CoreGroupName, Autoscaling: &componentccr.GroupAutoscaling{MinReplicas: new(int32(2)), MaxReplicas: new(int32(5)), TargetCPUUtilization: new(int32(50))}},
		componentccr.Group{Name: "db", Checks: []string{"postgres"}, Autoscaling: &componentccr.GroupAutoscaling{Enabled: new(false)}},
	), true))

	assert.Equal(t, []string{coreAutoscalerName}, autoscalerNames(t, r))
	spec := coreAutoscaler(t, r).Spec
	assert.Equal(t, new(int32(2)), spec.Constraints.MinReplicas)
	assert.Equal(t, new(int32(5)), spec.Constraints.MaxReplicas)
	assert.Equal(t, new(int32(50)), spec.Objectives[0].ContainerResource.Value.Utilization)
}

func TestGroupAutoscalersFollowTheGroups(t *testing.T) {
	r := newAutoscalingTestReconciler(t, 0)
	group := func(name string) componentccr.Group {
		return componentccr.Group{Name: name, Checks: []string{"postgres"}}
	}
	require.NoError(t, reconcileGroupsWith(r, newAutoscaledDDAI(group("db")), true))
	assert.Equal(t, []string{coreAutoscalerName, "foo-cluster-checks-runner-db"}, autoscalerNames(t, r))

	require.NoError(t, reconcileGroupsWith(r, newAutoscaledDDAI(group("sql")), true))
	assert.Equal(t, []string{coreAutoscalerName, "foo-cluster-checks-runner-sql"}, autoscalerNames(t, r))

	require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", nil, false), true))
	assert.Len(t, autoscalerNames(t, r), 2, "another owner's DatadogPodAutoscalers are kept")

	none := newAutoscaledDDAI()
	delete(none.Annotations, datadoghqv2alpha1.AnnotationExperimentalCoreChecksRunnerDefault)
	require.NoError(t, reconcileGroupsWith(r, none, true))
	assert.Empty(t, autoscalerNames(t, r))
	assert.Empty(t, listDeployments(t, r))
}

func TestCoreGroupAutoscalerNotOwned(t *testing.T) {
	r := newAutoscalingTestReconciler(t, 0)
	foreign := &v1alpha2.DatadogPodAutoscaler{ObjectMeta: metav1.ObjectMeta{Namespace: "ns-1", Name: coreAutoscalerName}}
	require.NoError(t, r.client.Create(context.Background(), foreign))

	ddai := newAutoscaledDDAI()
	require.ErrorContains(t, reconcileGroupsWith(r, ddai, true), "not managed by the Operator")
	assert.Empty(t, coreAutoscaler(t, r).Spec.TargetRef.Name)

	require.NoError(t, reconcileGroupsWith(r, newAutoscaledDDAI(coreGroup(nil, false)), true))
	assert.NotNil(t, coreAutoscaler(t, r))
}

func TestCoreGroupAutoscalerDeleteErrors(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: "datadoghq.com", Resource: "datadogpodautoscalers"}, coreAutoscalerName, nil)
	for name, tt := range map[string]struct {
		listErr        error
		wantErr        bool
		wantDeployment bool
	}{
		"forbidden doesn't block the group":                 {listErr: forbidden, wantDeployment: true},
		"a removed CRD doesn't block the group":             {listErr: &apimeta.NoKindMatchError{}, wantDeployment: true},
		"another error leaves the group's Deployment alone": {listErr: errors.New("unavailable"), wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAutoscalingTestReconciler(t, 0)
			r.apiReader = interceptor.NewClient(r.client.(client.WithWatch), interceptor.Funcs{
				List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
					return tt.listErr
				},
			})
			err := reconcileGroupsWith(r, newTestDDAI("foo", nil, true), true)
			assert.Equal(t, tt.wantErr, err != nil)
			assert.Equal(t, tt.wantDeployment, len(listDeployments(t, r)) == 1)
		})
	}
}

func TestGroupAutoscalingPrerequisites(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*Reconciler, *datadoghqv1alpha1.DatadogAgentInternal)
		want   bool
	}{
		"met": {change: func(*Reconciler, *datadoghqv1alpha1.DatadogAgentInternal) {}, want: true},
		"no cluster name": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Spec.Global.ClusterName = nil
		}},
		"core sizing off": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalCoreGroupSizing] = "false"
		}},
		"fixed replica count": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalClusterChecksRunnerGroups] = `[{"name":"core","override":{"replicas":2}}]`
		}},
		"enabled explicitly without a cluster name and with a fixed replica count": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Spec.Global.ClusterName = nil
			ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalClusterChecksRunnerGroups] = `[{"name":"core","override":{"replicas":2},"autoscaling":{"enabled":true}}]`
		}, want: true},
		"no minimum": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalClusterChecksRunnerGroups] = `[{"name":"core","autoscaling":{"minReplicas":0}}]`
		}},
		"minimum above the default maximum": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalClusterChecksRunnerGroups] = `[{"name":"core","autoscaling":{"minReplicas":4}}]`
		}},
		"target above 100": {change: func(_ *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
			ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalClusterChecksRunnerGroups] = `[{"name":"core","autoscaling":{"targetCPUUtilization":101}}]`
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

			r.enableGroupAutoscaling(ddai)
			autoscaling := ddai.Spec.Features.Autoscaling
			enabled := autoscaling != nil && autoscaling.Workload != nil && *autoscaling.Workload.Enabled
			assert.Equal(t, tt.want, enabled)

			require.NoError(t, reconcileGroupsWith(r, ddai, true))
			assert.Equal(t, tt.want, len(autoscalerNames(t, r)) == 1)
		})
	}
}
