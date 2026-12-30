// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/defaults"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	clusterchecksfeature "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/clusterchecks"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/global"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/untaint"
)

func newTestReconciler(sch *runtime.Scheme, objects ...client.Object) *Reconciler {
	fakeClient := fake.NewClientBuilder().WithScheme(sch).WithObjects(objects...).WithStatusSubresource(&datadoghqv1alpha1.DatadogAgentInternal{}).Build()
	eventBroadcaster := record.NewBroadcaster()
	recorder := eventBroadcaster.NewRecorder(scheme.Scheme, corev1.EventSource{Component: "component_clusterchecksrunner_groups_test"})
	return &Reconciler{
		client:    fakeClient,
		apiReader: fakeClient,
		recorder:  recorder,
		scheme:    sch,
		coreSizer: newCoreGroupSizer(fakeClient),
	}
}

func newTestDDAI(name string, groups []componentccr.Group, coreKnob bool) *datadoghqv1alpha1.DatadogAgentInternal {
	annotations := map[string]string{}
	if len(groups) > 0 {
		raw, err := json.Marshal(groups)
		if err != nil {
			panic(err)
		}
		annotations[datadoghqv2alpha1.AnnotationExperimentalClusterChecksRunnerGroups] = string(raw)
	}
	if coreKnob {
		annotations[datadoghqv2alpha1.AnnotationExperimentalCoreChecksRunnerDefault] = "true"
	}

	ddai := &datadoghqv1alpha1.DatadogAgentInternal{
		TypeMeta: metav1.TypeMeta{
			Kind:       "DatadogAgentInternal",
			APIVersion: "datadoghq.com/v1alpha1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   "ns-1",
			Annotations: annotations,
		},
		Spec: datadoghqv2alpha1.DatadogAgentSpec{
			Global: &datadoghqv2alpha1.GlobalConfig{
				Credentials: &datadoghqv2alpha1.DatadogCredentials{APIKey: new("test-api-key")},
			},
			Features: &datadoghqv2alpha1.DatadogFeatures{
				ClusterChecks: &datadoghqv2alpha1.ClusterChecksFeatureConfig{Enabled: new(true)},
			},
			Override: map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride{
				datadoghqv2alpha1.ClusterAgentComponentName:        {Image: &datadoghqv2alpha1.AgentImageConfig{Tag: "7.86.0"}},
				datadoghqv2alpha1.ClusterChecksRunnerComponentName: {Image: &datadoghqv2alpha1.AgentImageConfig{Tag: "7.86.0"}},
			},
		},
	}
	defaults.DefaultDatadogAgentSpec(&ddai.Spec)
	return ddai
}

func reconcileGroups(t *testing.T, ddai *datadoghqv1alpha1.DatadogAgentInternal, clusterAgentEnabled bool, opts ...ReconcilerOptions) map[string]appsv1.Deployment {
	t.Helper()
	r := newTestReconciler(testScheme())
	if len(opts) > 0 {
		r.options = opts[0]
	}
	require.NoError(t, reconcileGroupsWith(r, ddai, clusterAgentEnabled))
	return listDeployments(t, r)
}

func testScheme() *runtime.Scheme {
	sch := runtime.NewScheme()
	_ = scheme.AddToScheme(sch)
	_ = datadoghqv1alpha1.AddToScheme(sch)
	return sch
}

func reconcileGroupsWith(r *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal, clusterAgentEnabled bool) error {
	ctx := context.Background()
	_, resourceManagers := r.setupDependencies(ctx, ddai)
	params := &ReconcileComponentParams{
		DDAI: ddai,
		RequiredComponents: feature.RequiredComponents{
			ClusterAgent: feature.RequiredComponent{IsRequired: new(clusterAgentEnabled)},
		},
		ResourceManagers: resourceManagers,
		Status:           &datadoghqv1alpha1.DatadogAgentInternalStatus{},
	}
	_, err := r.ReconcileClusterChecksRunnerGroups(ctx, params)
	return err
}

func listDeployments(t *testing.T, r *Reconciler) map[string]appsv1.Deployment {
	t.Helper()
	deploymentList := &appsv1.DeploymentList{}
	require.NoError(t, r.client.List(context.Background(), deploymentList))
	deployments := make(map[string]appsv1.Deployment, len(deploymentList.Items))
	for _, d := range deploymentList.Items {
		deployments[d.Name] = d
	}
	return deployments
}

func runnerContainer(t *testing.T, deployment appsv1.Deployment) corev1.Container {
	t.Helper()
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if container.Name == string(apicommon.ClusterChecksRunnersContainerName) {
			return container
		}
	}
	t.Fatalf("no runner container in Deployment %s", deployment.Name)
	return corev1.Container{}
}

func runnerEnv(t *testing.T, deployment appsv1.Deployment, name string) (string, bool) {
	t.Helper()
	for _, env := range runnerContainer(t, deployment).Env {
		if env.Name == name {
			return env.Value, true
		}
	}
	return "", false
}

func TestReconcileClusterChecksRunnerGroups(t *testing.T) {
	type wantGroup struct {
		replicas *int32
	}
	ksm := []componentccr.Group{{Name: "ksm", Checks: []string{"kubernetes_state_core"}}}

	tests := []struct {
		name         string
		groups       []componentccr.Group
		coreKnob     bool
		useRunners   bool
		clusterAgent bool
		want         map[string]wantGroup
	}{
		{
			name:         "runners on, user group",
			groups:       ksm,
			useRunners:   true,
			clusterAgent: true,
			want:         map[string]wantGroup{"foo-cluster-checks-runner-ksm": {}},
		},
		{
			name:         "runners off, user group is still materialized",
			groups:       ksm,
			clusterAgent: true,
			want:         map[string]wantGroup{"foo-cluster-checks-runner-ksm": {}},
		},
		{
			name:         "no cluster agent: nothing materialized",
			groups:       ksm,
			useRunners:   true,
			clusterAgent: false,
			want:         map[string]wantGroup{},
		},
		{
			name:         "mixed mode: built-in core group sized for an empty cluster",
			coreKnob:     true,
			clusterAgent: true,
			want:         map[string]wantGroup{"foo-cluster-checks-runner-core": {replicas: new(int32(1))}},
		},
		{
			name: "a core entry sets the built-in group's override",
			groups: []componentccr.Group{
				{Name: "core", Checks: []string{"kubernetes_state_core"}, Override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Replicas: new(int32(5))}},
			},
			coreKnob:     true,
			clusterAgent: true,
			want:         map[string]wantGroup{"foo-cluster-checks-runner-core": {replicas: new(int32(5))}},
		},
		{
			name:         "knob and runners on: core group alongside user groups",
			groups:       []componentccr.Group{{Name: "kafka", Checks: []string{"kafka_consumer"}}},
			coreKnob:     true,
			useRunners:   true,
			clusterAgent: true,
			want: map[string]wantGroup{
				"foo-cluster-checks-runner-core":  {replicas: new(int32(1))},
				"foo-cluster-checks-runner-kafka": {},
			},
		},
		{
			name:         "a user group claiming a core check takes it from core",
			groups:       []componentccr.Group{{Name: "ksm", Checks: []string{"kubernetes_state_core"}}},
			coreKnob:     true,
			clusterAgent: true,
			want: map[string]wantGroup{
				"foo-cluster-checks-runner-core": {replicas: new(int32(1))},
				"foo-cluster-checks-runner-ksm":  {},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddai := newTestDDAI("foo", tt.groups, tt.coreKnob)
			ddai.Spec.Features.ClusterChecks.UseClusterChecksRunners = new(tt.useRunners)

			deployments := reconcileGroups(t, ddai, tt.clusterAgent)
			require.Len(t, deployments, len(tt.want))
			for name, want := range tt.want {
				deployment, found := deployments[name]
				require.True(t, found, "missing Deployment %s", name)

				groupName := strings.TrimPrefix(name, "foo-cluster-checks-runner-")
				assert.Equal(t, groupName, deployment.Labels[componentccr.ClusterChecksRunnerGroupLabelKey])
				assert.Equal(t, groupName, deployment.Spec.Selector.MatchLabels[componentccr.ClusterChecksRunnerGroupLabelKey])
				assert.Equal(t, want.replicas, deployment.Spec.Replicas)

				group, _ := runnerEnv(t, deployment, clusterchecksfeature.DDCLCRunnerGroup)
				assert.Equal(t, groupName, group)
			}
		})
	}
}

func TestCleanupOrphanedClusterChecksRunnerGroups(t *testing.T) {
	sch := runtime.NewScheme()
	_ = scheme.AddToScheme(sch)
	_ = datadoghqv1alpha1.AddToScheme(sch)
	ctx := context.Background()

	ddai := newTestDDAI("foo", nil, false)

	existingKept := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foo-cluster-checks-runner-ksm",
			Namespace: "ns-1",
			Labels: map[string]string{
				apicommon.AgentDeploymentComponentLabelKey:    constants.DefaultClusterChecksRunnerResourceSuffix,
				kubernetes.AppKubernetesManageByLabelKey:      "datadog-operator",
				kubernetes.AppKubernetesPartOfLabelKey:        object.NewPartOfLabelValue(ddai).String(),
				componentccr.ClusterChecksRunnerGroupLabelKey: "ksm",
			},
		},
	}
	existingOrphaned := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foo-cluster-checks-runner-removed",
			Namespace: "ns-1",
			Labels: map[string]string{
				apicommon.AgentDeploymentComponentLabelKey:    constants.DefaultClusterChecksRunnerResourceSuffix,
				kubernetes.AppKubernetesManageByLabelKey:      "datadog-operator",
				kubernetes.AppKubernetesPartOfLabelKey:        object.NewPartOfLabelValue(ddai).String(),
				componentccr.ClusterChecksRunnerGroupLabelKey: "removed",
			},
		},
	}
	defaultDeployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foo-cluster-checks-runner",
			Namespace: "ns-1",
			Labels: map[string]string{
				apicommon.AgentDeploymentComponentLabelKey: constants.DefaultClusterChecksRunnerResourceSuffix,
				kubernetes.AppKubernetesManageByLabelKey:   "datadog-operator",
				kubernetes.AppKubernetesPartOfLabelKey:     object.NewPartOfLabelValue(ddai).String(),
			},
		},
	}

	r := newTestReconciler(sch, existingKept, existingOrphaned, defaultDeployment)

	err := r.cleanupOrphanedClusterChecksRunnerGroups(ctx, ddai, []componentccr.Group{
		{Name: "ksm"},
	})
	require.NoError(t, err)

	deploymentList := &appsv1.DeploymentList{}
	require.NoError(t, r.client.List(ctx, deploymentList))

	var names []string
	for _, d := range deploymentList.Items {
		names = append(names, d.Name)
	}
	assert.ElementsMatch(t, []string{"foo-cluster-checks-runner-ksm", "foo-cluster-checks-runner"}, names)
}

func TestReconcileClusterChecksRunnerGroups_ComponentOverrideApplied(t *testing.T) {
	ddai := newTestDDAI("foo", nil, true)
	ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName] = &datadoghqv2alpha1.DatadogAgentComponentOverride{
		Image: &datadoghqv2alpha1.AgentImageConfig{
			Name: "registry.datadoghq.com/datadog-agent",
			Tag:  "component-override-tag",
		},
	}

	deployments := reconcileGroups(t, ddai, true)
	deployment, found := deployments["foo-cluster-checks-runner-core"]
	require.True(t, found)

	runnerImage := runnerContainer(t, deployment).Image
	assert.Contains(t, runnerImage, "registry.datadoghq.com/datadog-agent")
	assert.Contains(t, runnerImage, "component-override-tag")
}

func TestClusterChecksRunnerGroupsAgentNotReadyToleration(t *testing.T) {
	groups := []componentccr.Group{{Name: "ksm", Checks: []string{"kubernetes_state_core"}}}
	name := "foo-cluster-checks-runner-ksm"

	deployments := reconcileGroups(t, newTestDDAI("foo", groups, false), true, ReconcilerOptions{UntaintControllerEnabled: true})
	assert.Contains(t, deployments[name].Spec.Template.Spec.Tolerations, untaint.AgentNotReadyEqualToleration())

	deployments = reconcileGroups(t, newTestDDAI("foo", groups, false), true)
	assert.NotContains(t, deployments[name].Spec.Template.Spec.Tolerations, untaint.AgentNotReadyEqualToleration())
}

func TestReconcileClusterChecksRunnerGroupsRequiresAgent786(t *testing.T) {
	ddai := newTestDDAI("foo", nil, true)
	ddai.Spec.Override[datadoghqv2alpha1.ClusterAgentComponentName].Image.Tag = "7.85.0"
	assert.Empty(t, reconcileGroups(t, ddai, true))

	ddai = newTestDDAI("foo", nil, true)
	ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName].Image.Tag = "7.85.0"
	assert.Empty(t, reconcileGroups(t, ddai, true))
}

func TestReconcileClusterChecksRunnerGroupsNameAndReplicas(t *testing.T) {
	groups := []componentccr.Group{
		{Name: "http", Checks: []string{"http_check"}},
		{Name: "redis", Checks: []string{"redisdb"}, Override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Name: new("renamed"), Replicas: new(int32(3))}},
	}
	ddai := newTestDDAI("foo", groups, false)
	runnerOverride := ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName]
	runnerOverride.Name = new("custom-runners")
	runnerOverride.Replicas = new(int32(6))

	deployments := reconcileGroups(t, ddai, true)
	require.Len(t, deployments, 2)
	require.Contains(t, deployments, "custom-runners-http")
	require.Contains(t, deployments, "custom-runners-redis", "a group's own name override is ignored")
	assert.Equal(t, "custom-runners-http", deployments["custom-runners-http"].Spec.Selector.MatchLabels[kubernetes.AppKubernetesInstanceLabelKey])
	assert.Nil(t, deployments["custom-runners-http"].Spec.Replicas)
	assert.Equal(t, int32(3), *deployments["custom-runners-redis"].Spec.Replicas)
	assert.Equal(t, int32(6), *runnerOverride.Replicas, "the DDAI's own override must not be mutated")
}

func TestReconcileClusterChecksRunnerGroupsRename(t *testing.T) {
	ctx := context.Background()
	ddai := newTestDDAI("foo", nil, true)
	r := newTestReconciler(testScheme())
	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	require.Contains(t, listDeployments(t, r), "foo-cluster-checks-runner-core")

	ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName].Name = new("custom-runners")
	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	deployments := listDeployments(t, r)
	require.Contains(t, deployments, "custom-runners-core")
	require.Contains(t, deployments, "foo-cluster-checks-runner-core", "the previous Deployment stays until the new one has an available runner")

	fakeClient := r.client
	r.client = interceptor.NewClient(fakeClient.(client.WithWatch), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("read error")
		},
	})
	require.Error(t, r.cleanupOrphanedClusterChecksRunnerGroups(ctx, ddai, []componentccr.Group{{Name: componentccr.CoreGroupName}}))
	r.client = fakeClient
	require.Contains(t, listDeployments(t, r), "foo-cluster-checks-runner-core", "a read error keeps the previous Deployment")

	renamed := deployments["custom-runners-core"]
	renamed.Status = appsv1.DeploymentStatus{ObservedGeneration: renamed.Generation, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}
	require.NoError(t, r.client.Status().Update(ctx, &renamed))
	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	deployments = listDeployments(t, r)
	assert.NotContains(t, deployments, "foo-cluster-checks-runner-core")
	assert.Contains(t, deployments, "custom-runners-core")
}

func TestReconcileClusterChecksRunnerGroupsDisabledRunners(t *testing.T) {
	groups := []componentccr.Group{{Name: "http", Checks: []string{"http_check"}}}
	ddai := newTestDDAI("foo", groups, true)
	ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName].Disabled = new(true)

	assert.Empty(t, reconcileGroups(t, ddai, true))
}

func TestReconcileClusterChecksRunnerGroupsSkipInvalidNames(t *testing.T) {
	groups := []componentccr.Group{
		{Name: "HTTP_checks", Checks: []string{"http_check"}},
		{Name: "redis", Checks: []string{"redisdb"}},
	}
	deployments := reconcileGroups(t, newTestDDAI("foo", groups, false), true)
	require.Len(t, deployments, 1)
	assert.Contains(t, deployments, "foo-cluster-checks-runner-redis")
}

func TestReconcileClusterChecksRunnerGroupsDCATokenChecksum(t *testing.T) {
	groups := []componentccr.Group{{Name: "http", Checks: []string{"http_check"}}}
	ddai := newTestDDAI("foo", groups, false)
	ddai.Spec.Override[datadoghqv2alpha1.ClusterAgentComponentName].Annotations = map[string]string{
		global.GetDCATokenChecksumAnnotationKey(): "abc123",
	}

	deployments := reconcileGroups(t, ddai, true)
	require.Contains(t, deployments, "foo-cluster-checks-runner-http")
	assert.Equal(t, "abc123", deployments["foo-cluster-checks-runner-http"].Spec.Template.Annotations[global.GetDCATokenChecksumAnnotationKey()])
}

func TestReconcileClusterChecksRunnerGroupsFailingGroupDoesNotBlockOthers(t *testing.T) {
	groups := []componentccr.Group{
		{Name: "bad", Checks: []string{"http_check"}},
		{Name: "good", Checks: []string{"redisdb"}},
	}
	ddai := newTestDDAI("foo", groups, false)
	orphan := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name:      "foo-cluster-checks-runner-gone",
		Namespace: ddai.Namespace,
		Labels: map[string]string{
			apicommon.AgentDeploymentComponentLabelKey:    constants.DefaultClusterChecksRunnerResourceSuffix,
			kubernetes.AppKubernetesManageByLabelKey:      "datadog-operator",
			kubernetes.AppKubernetesPartOfLabelKey:        object.NewPartOfLabelValue(ddai).String(),
			componentccr.ClusterChecksRunnerGroupLabelKey: "gone",
		},
	}}
	fakeClient := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(orphan).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if obj.GetName() == "foo-cluster-checks-runner-bad" {
				return errors.New("create rejected")
			}
			return c.Create(ctx, obj, opts...)
		},
	}).Build()
	r := newTestReconciler(testScheme())
	r.client = fakeClient

	err := reconcileGroupsWith(r, ddai, true)
	require.ErrorContains(t, err, `cluster checks runner group "bad"`)

	deployments := listDeployments(t, r)
	assert.Contains(t, deployments, "foo-cluster-checks-runner-good")
	assert.NotContains(t, deployments, "foo-cluster-checks-runner-gone", "orphan cleanup still runs")
}

func TestReconcileClusterChecksRunnerGroupsBrokenAnnotationKeepsCore(t *testing.T) {
	groups := []componentccr.Group{{Name: "http", Checks: []string{"http_check"}}}
	ddai := newTestDDAI("foo", groups, true)
	r := newTestReconciler(testScheme())

	require.NoError(t, reconcileGroupsWith(r, ddai, true))
	require.Contains(t, listDeployments(t, r), "foo-cluster-checks-runner-http")

	ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalClusterChecksRunnerGroups] = "not-json"
	require.NoError(t, reconcileGroupsWith(r, ddai, true))

	deployments := listDeployments(t, r)
	assert.NotContains(t, deployments, "foo-cluster-checks-runner-http")
	assert.Contains(t, deployments, "foo-cluster-checks-runner-core")
}

func TestRunnerServiceAccountWithOnlyGroups(t *testing.T) {
	ddai := newTestDDAI("foo", nil, true)
	r := newTestReconciler(testScheme())
	ctx := context.Background()
	depsStore, resourceManagers := r.setupDependencies(ctx, ddai)

	require.NoError(t, r.manageGlobalDependencies(ctx, ddai, resourceManagers, feature.RequiredComponents{
		ClusterAgent: feature.RequiredComponent{IsRequired: new(true)},
	}))

	_, found := depsStore.Get(kubernetes.ServiceAccountsKind, ddai.Namespace, constants.GetClusterChecksRunnerServiceAccount(ddai.Name, &ddai.Spec))
	assert.True(t, found, "runner ServiceAccount is created for runner groups")
}

func TestCleanupOldCCRDeploymentsKeepsGroups(t *testing.T) {
	ddai := newTestDDAI("foo", nil, false)
	labels := func(group string) map[string]string {
		l := map[string]string{
			apicommon.AgentDeploymentComponentLabelKey: constants.DefaultClusterChecksRunnerResourceSuffix,
			kubernetes.AppKubernetesManageByLabelKey:   "datadog-operator",
			kubernetes.AppKubernetesPartOfLabelKey:     object.NewPartOfLabelValue(ddai).String(),
		}
		if group != "" {
			l[componentccr.ClusterChecksRunnerGroupLabelKey] = group
		}
		return l
	}
	r := newTestReconciler(testScheme(),
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "foo-cluster-checks-runner", Namespace: ddai.Namespace, Labels: labels("")}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "foo-old-runners", Namespace: ddai.Namespace, Labels: labels("")}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "foo-cluster-checks-runner-core", Namespace: ddai.Namespace, Labels: labels("core")}},
	)

	require.NoError(t, r.cleanupOldCCRDeployments(context.Background(), ddai))

	deployments := listDeployments(t, r)
	assert.Contains(t, deployments, "foo-cluster-checks-runner")
	assert.Contains(t, deployments, "foo-cluster-checks-runner-core")
	assert.NotContains(t, deployments, "foo-old-runners")
}

func TestReconcileClusterChecksRunnerGroupsServiceAccount(t *testing.T) {
	groups := []componentccr.Group{
		{Name: "http", Checks: []string{"http_check"}},
		{Name: "redis", Checks: []string{"redisdb"}, Override: &datadoghqv2alpha1.DatadogAgentComponentOverride{ServiceAccountName: new("group-account")}},
	}
	ddai := newTestDDAI("foo", groups, false)
	ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName].ServiceAccountName = new("runner-account")

	deployments := reconcileGroups(t, ddai, true)
	assert.Equal(t, "runner-account", deployments["foo-cluster-checks-runner-http"].Spec.Template.Spec.ServiceAccountName, "inherited from the default runners")
	assert.Equal(t, "group-account", deployments["foo-cluster-checks-runner-redis"].Spec.Template.Spec.ServiceAccountName, "a group's own ServiceAccount wins")
}

func newGroupDeployment(ddai *datadoghqv1alpha1.DatadogAgentInternal, groupName string, generation int64, status appsv1.DeploymentStatus) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:       componentccr.GetClusterChecksRunnerGroupName(ddai, &ddai.Spec, groupName),
			Namespace:  ddai.Namespace,
			Generation: generation,
		},
		Status: status,
	}
}

func TestActivateClusterChecksRunnerGroups(t *testing.T) {
	now := metav1.NewTime(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	earlier := metav1.NewTime(now.Add(-time.Hour))
	available := appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2}
	http := []componentccr.Group{{Name: "http", Checks: []string{"http_check"}}}
	waiting := []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName}}
	activatedEarlier := []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName, ActivatedAt: &earlier}}
	waitingCondition := metav1.Condition{Type: common.CoreClusterChecksRunnerGroupActiveConditionType, Status: metav1.ConditionFalse, Reason: "WaitingForAvailableRunner", LastTransitionTime: earlier}

	tests := []struct {
		name          string
		groups        []componentccr.Group
		coreKnob      bool
		status        []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus
		conditions    []metav1.Condition
		apiStatus     []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus
		deployment    *appsv1.DeploymentStatus
		wantActivated []string
		wantStatus    []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus
		wantCondition metav1.ConditionStatus
		wantWaitSince *metav1.Time
		wantEvent     bool
	}{
		{
			name:          "core not created yet",
			coreKnob:      true,
			wantStatus:    waiting,
			wantCondition: metav1.ConditionFalse,
		},
		{
			name:          "core has no available runner",
			coreKnob:      true,
			deployment:    &appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2},
			wantStatus:    waiting,
			wantCondition: metav1.ConditionFalse,
		},
		{
			name:          "core scaled to zero has no available runner",
			coreKnob:      true,
			deployment:    &appsv1.DeploymentStatus{ObservedGeneration: 2},
			wantStatus:    waiting,
			wantCondition: metav1.ConditionFalse,
		},
		{
			name:          "core keeps the time it started waiting",
			coreKnob:      true,
			status:        waiting,
			conditions:    []metav1.Condition{waitingCondition},
			deployment:    &appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2},
			wantStatus:    waiting,
			wantCondition: metav1.ConditionFalse,
			wantWaitSince: &earlier,
		},
		{
			name:          "a waiting core turns active at its activation",
			coreKnob:      true,
			status:        waiting,
			conditions:    []metav1.Condition{waitingCondition},
			deployment:    &available,
			wantActivated: []string{componentccr.CoreGroupName},
			wantStatus:    []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName, ActivatedAt: &now}},
			wantCondition: metav1.ConditionTrue,
			wantEvent:     true,
		},
		{
			name:          "core's available runner predates the current generation",
			coreKnob:      true,
			deployment:    &appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2},
			wantStatus:    waiting,
			wantCondition: metav1.ConditionFalse,
		},
		{
			name:          "only core's old pods are available",
			coreKnob:      true,
			deployment:    &appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 3, UpdatedReplicas: 1, AvailableReplicas: 2},
			wantStatus:    waiting,
			wantCondition: metav1.ConditionFalse,
		},
		{
			name:          "one of core's updated pods is available",
			coreKnob:      true,
			deployment:    &appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 3, UpdatedReplicas: 1, AvailableReplicas: 3},
			wantActivated: []string{componentccr.CoreGroupName},
			wantStatus:    []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName, ActivatedAt: &now}},
			wantCondition: metav1.ConditionTrue,
			wantEvent:     true,
		},
		{
			name:          "core has an available runner",
			coreKnob:      true,
			status:        waiting,
			deployment:    &available,
			wantActivated: []string{componentccr.CoreGroupName},
			wantStatus:    []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName, ActivatedAt: &now}},
			wantCondition: metav1.ConditionTrue,
			wantEvent:     true,
		},
		{
			name:          "activation is kept when core's runners go away",
			coreKnob:      true,
			status:        activatedEarlier,
			deployment:    &appsv1.DeploymentStatus{ObservedGeneration: 2},
			wantActivated: []string{componentccr.CoreGroupName},
			wantStatus:    activatedEarlier,
			wantCondition: metav1.ConditionTrue,
		},
		{
			name:          "a cache lagging the previous reconcile's activation doesn't deactivate core",
			coreKnob:      true,
			status:        waiting,
			apiStatus:     activatedEarlier,
			deployment:    &appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 2, AvailableReplicas: 2},
			wantActivated: []string{componentccr.CoreGroupName},
			wantStatus:    activatedEarlier,
			wantCondition: metav1.ConditionTrue,
		},
		{
			name:       "turning core off clears its status",
			status:     activatedEarlier,
			conditions: []metav1.Condition{{Type: common.CoreClusterChecksRunnerGroupActiveConditionType, Status: metav1.ConditionTrue, Reason: "Activated", LastTransitionTime: earlier}},
			deployment: &available,
		},
		{
			name:          "user groups aren't gated or reported",
			groups:        http,
			coreKnob:      true,
			status:        waiting,
			deployment:    &available,
			wantActivated: []string{componentccr.CoreGroupName},
			wantStatus:    []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName, ActivatedAt: &now}},
			wantCondition: metav1.ConditionTrue,
			wantEvent:     true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddai := newTestDDAI("foo", tt.groups, tt.coreKnob)
			ddai.Status.ClusterChecksRunnerGroups = tt.status
			ddai.Status.Conditions = tt.conditions
			objects := []client.Object{ddai.DeepCopy()}
			if tt.deployment != nil {
				objects = append(objects, newGroupDeployment(ddai, componentccr.CoreGroupName, 2, *tt.deployment))
			}
			r := newTestReconciler(testScheme(), objects...)
			if tt.apiStatus != nil {
				stored := ddai.DeepCopy()
				stored.Status.ClusterChecksRunnerGroups = tt.apiStatus
				r.apiReader = fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(stored).Build()
			}
			recorder := record.NewFakeRecorder(10)
			r.recorder = recorder

			newStatus := ddai.Status.DeepCopy()
			activated := r.activateClusterChecksRunnerGroups(context.Background(), ddai, newStatus, now)

			assert.Equal(t, tt.wantActivated, activated)
			assertGroupStatuses(t, tt.wantStatus, newStatus.ClusterChecksRunnerGroups)
			cond := meta.FindStatusCondition(newStatus.Conditions, common.CoreClusterChecksRunnerGroupActiveConditionType)
			if tt.wantCondition == "" {
				assert.Nil(t, cond)
			} else if assert.NotNil(t, cond) {
				assert.Equal(t, tt.wantCondition, cond.Status)
				if tt.wantCondition == metav1.ConditionTrue {
					assert.Equal(t, "Activated", cond.Reason)
					assert.True(t, tt.wantStatus[0].ActivatedAt.Equal(&cond.LastTransitionTime), "the condition turns True when core was first activated, at %s", cond.LastTransitionTime)
				} else {
					assert.Equal(t, "WaitingForAvailableRunner", cond.Reason)
					if tt.wantWaitSince != nil {
						assert.True(t, tt.wantWaitSince.Equal(&cond.LastTransitionTime), "waiting since %s", cond.LastTransitionTime)
					}
				}
			}

			stored := &datadoghqv1alpha1.DatadogAgentInternal{}
			require.NoError(t, r.client.Get(context.Background(), client.ObjectKeyFromObject(ddai), stored))
			if tt.wantEvent {
				require.Len(t, recorder.Events, 1)
				assert.Contains(t, <-recorder.Events, "ClusterChecksRunnerGroupActivated")
				assertGroupStatuses(t, tt.wantStatus, stored.Status.ClusterChecksRunnerGroups)
			} else {
				assert.Empty(t, recorder.Events)
				assertGroupStatuses(t, tt.status, stored.Status.ClusterChecksRunnerGroups)
			}
		})
	}
}

func assertGroupStatuses(t *testing.T, want, got []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus) {
	t.Helper()
	require.Len(t, got, len(want))
	for i := range want {
		assert.Equal(t, want[i].Name, got[i].Name)
		if want[i].ActivatedAt == nil {
			assert.Nil(t, got[i].ActivatedAt, want[i].Name)
		} else if assert.NotNil(t, got[i].ActivatedAt, want[i].Name) {
			assert.True(t, want[i].ActivatedAt.Equal(got[i].ActivatedAt), "%s activated at %s, want %s", want[i].Name, got[i].ActivatedAt, want[i].ActivatedAt)
		}
	}
}

func TestActivateClusterChecksRunnerGroupsReadError(t *testing.T) {
	ddai := newTestDDAI("foo", nil, true)
	r := newTestReconciler(testScheme(), ddai.DeepCopy())
	r.client = interceptor.NewClient(r.client.(client.WithWatch), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("boom")
		},
	})

	newStatus := ddai.Status.DeepCopy()
	assert.Empty(t, r.activateClusterChecksRunnerGroups(context.Background(), ddai, newStatus, metav1.Now()), "a read error keeps the group waiting")
	assertGroupStatuses(t, []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName}}, newStatus.ClusterChecksRunnerGroups)
}

func TestActivateClusterChecksRunnerGroupsRecordError(t *testing.T) {
	ddai := newTestDDAI("foo", nil, true)
	deployment := newGroupDeployment(ddai, componentccr.CoreGroupName, 1, appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1})
	r := newTestReconciler(testScheme(), ddai.DeepCopy(), deployment)
	r.client = interceptor.NewClient(r.client.(client.WithWatch), interceptor.Funcs{
		SubResourcePatch: func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
			return errors.New("conflict")
		},
	})
	recorder := record.NewFakeRecorder(10)
	r.recorder = recorder

	newStatus := ddai.Status.DeepCopy()
	assert.Empty(t, r.activateClusterChecksRunnerGroups(context.Background(), ddai, newStatus, metav1.Now()), "an unrecorded activation keeps the group waiting")
	assertGroupStatuses(t, []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName}}, newStatus.ClusterChecksRunnerGroups)
	assert.Empty(t, recorder.Events)
}

func TestActivateClusterChecksRunnerGroupsKeepsTheRestOfTheStatus(t *testing.T) {
	ddai := newTestDDAI("foo", nil, true)
	ddai.Status.Conditions = []metav1.Condition{{Type: "ClusterAgentReconcile", Status: metav1.ConditionTrue, Reason: "Success", LastTransitionTime: metav1.Now()}}
	ddai.Status.RemoteConfigConfiguration = &datadoghqv2alpha1.RemoteConfigConfiguration{}
	ddai.Status.ClusterAgent = &datadoghqv2alpha1.DeploymentStatus{Replicas: 1, AvailableReplicas: 1}
	deployment := newGroupDeployment(ddai, componentccr.CoreGroupName, 1, appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1})
	r := newTestReconciler(testScheme(), ddai.DeepCopy(), deployment)
	require.NoError(t, r.client.Get(context.Background(), client.ObjectKeyFromObject(ddai), ddai))
	r.recorder = record.NewFakeRecorder(10)

	newStatus := ddai.Status.DeepCopy()
	require.Equal(t, []string{componentccr.CoreGroupName}, r.activateClusterChecksRunnerGroups(context.Background(), ddai, newStatus, metav1.Now()))

	stored := &datadoghqv1alpha1.DatadogAgentInternal{}
	require.NoError(t, r.client.Get(context.Background(), client.ObjectKeyFromObject(ddai), stored))
	require.Len(t, stored.Status.ClusterChecksRunnerGroups, 1)
	assert.NotNil(t, stored.Status.ClusterChecksRunnerGroups[0].ActivatedAt)
	assert.Equal(t, ddai.Status.Conditions[0].Type, stored.Status.Conditions[0].Type)
	assert.NotNil(t, stored.Status.RemoteConfigConfiguration)
	assert.Equal(t, ddai.Status.ClusterAgent, stored.Status.ClusterAgent)
}

func TestActivateClusterChecksRunnerGroupsRecoversFromAReadError(t *testing.T) {
	ctx := context.Background()
	activatedAt := metav1.NewTime(time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC))
	ddai := newTestDDAI("foo", nil, true)
	stored := ddai.DeepCopy()
	stored.Status.ClusterChecksRunnerGroups = []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName, ActivatedAt: &activatedAt}}
	rollingOut := newGroupDeployment(ddai, componentccr.CoreGroupName, 3, appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, AvailableReplicas: 1})
	r := newTestReconciler(testScheme(), stored, rollingOut)
	r.apiReader = interceptor.NewClient(r.client.(client.WithWatch), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("boom")
		},
	})
	recorder := record.NewFakeRecorder(10)
	r.recorder = recorder

	// The cached DDAI lags the recorded activation and the uncached read fails, so this reconcile keeps core waiting.
	newStatus := ddai.Status.DeepCopy()
	assert.Empty(t, r.activateClusterChecksRunnerGroups(ctx, ddai, newStatus, metav1.Now()))

	// The record survives, so the next reconcile activates core again with its original time.
	require.NoError(t, r.client.Get(ctx, client.ObjectKeyFromObject(ddai), ddai))
	newStatus = ddai.Status.DeepCopy()
	assert.Equal(t, []string{componentccr.CoreGroupName}, r.activateClusterChecksRunnerGroups(ctx, ddai, newStatus, metav1.Now()))
	assertGroupStatuses(t, stored.Status.ClusterChecksRunnerGroups, newStatus.ClusterChecksRunnerGroups)
	cond := meta.FindStatusCondition(newStatus.Conditions, common.CoreClusterChecksRunnerGroupActiveConditionType)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)
	assert.True(t, activatedAt.Equal(&cond.LastTransitionTime))
	assert.Empty(t, recorder.Events, "core isn't activated a second time")
}

func TestIsEqualStatusClusterChecksRunnerGroups(t *testing.T) {
	activatedAt := metav1.NewTime(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	waiting := datadoghqv1alpha1.DatadogAgentInternalStatus{
		ClusterChecksRunnerGroups: []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName}},
	}
	activated := datadoghqv1alpha1.DatadogAgentInternalStatus{
		ClusterChecksRunnerGroups: []datadoghqv1alpha1.ClusterChecksRunnerGroupStatus{{Name: componentccr.CoreGroupName, ActivatedAt: &activatedAt}},
	}

	assert.True(t, IsEqualStatus(&waiting, waiting.DeepCopy()))
	assert.False(t, IsEqualStatus(&waiting, &activated))
	assert.False(t, IsEqualStatus(&datadoghqv1alpha1.DatadogAgentInternalStatus{}, &waiting))
}
