// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
)

// countsReader answers metadata-only lists the way the API server does with limit=1: one item plus
// remainingItemCount.
type countsReader struct {
	counts map[string]int64
	err    error
	lists  int
}

func (c *countsReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return errors.New("not implemented")
}

func (c *countsReader) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	c.lists++
	if c.err != nil {
		return c.err
	}
	metaList := list.(*metav1.PartialObjectMetadataList)
	if n := c.counts[metaList.GroupVersionKind().Kind]; n > 0 {
		metaList.Items = []metav1.PartialObjectMetadata{{}}
		remaining := n - 1
		metaList.RemainingItemCount = &remaining
	}
	return nil
}

func podCounts(pods int64) map[string]int64 {
	return map[string]int64{"PodList": pods}
}

func TestCoreGroupReplicasForScore(t *testing.T) {
	for score, want := range map[int64]int32{0: 1, 9_999: 1, 10_000: 2, 99_999: 2, 100_000: 3, 1_000_000: 3} {
		assert.Equal(t, want, coreGroupReplicasForScore(score), "score %d", score)
	}
}

func TestCoreGroupCountsScore(t *testing.T) {
	counts := coreGroupCounts{pods: 1000, nodes: 100, deployments: 10, replicaSets: 20, jobs: 5}
	assert.Equal(t, int64(3*1000+2*100+10+20+5), counts.score())
}

func TestCoreGroupSizingEnabled(t *testing.T) {
	for value, want := range map[string]bool{"": true, "true": true, "false": false, "False": false, "nonsense": true} {
		obj := &metav1.ObjectMeta{Annotations: map[string]string{}}
		if value != "" {
			obj.Annotations[datadoghqv2alpha1.AnnotationExperimentalCoreGroupSizing] = value
		}
		assert.Equal(t, want, coreGroupSizingEnabled(obj), "annotation %q", value)
	}
}

func TestCountObjects(t *testing.T) {
	podListGVK := corev1.SchemeGroupVersion.WithKind("PodList")

	t.Run("uses remainingItemCount", func(t *testing.T) {
		reader := &countsReader{counts: podCounts(42)}
		count, err := countObjects(context.Background(), reader, podListGVK)
		require.NoError(t, err)
		assert.Equal(t, int64(42), count)
		assert.Equal(t, 1, reader.lists)
	})

	t.Run("fails on a partial list without remainingItemCount", func(t *testing.T) {
		fakeClient := fake.NewClientBuilder().WithScheme(testScheme()).WithInterceptorFuncs(interceptor.Funcs{
			List: func(_ context.Context, _ client.WithWatch, list client.ObjectList, _ ...client.ListOption) error {
				metaList := list.(*metav1.PartialObjectMetadataList)
				metaList.Items = make([]metav1.PartialObjectMetadata, 1)
				metaList.Continue = "next"
				return nil
			},
		}).Build()

		_, err := countObjects(context.Background(), fakeClient, podListGVK)
		assert.Error(t, err)
	})

	t.Run("counts objects from a client", func(t *testing.T) {
		pods := make([]client.Object, 0, 3)
		for i := range 3 {
			pods = append(pods, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("pod-%d", i), Namespace: "ns"}})
		}
		fakeClient := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(pods...).Build()
		count, err := countObjects(context.Background(), fakeClient, podListGVK)
		require.NoError(t, err)
		assert.Equal(t, int64(3), count)
	})
}

func TestCoreGroupSizerCachesCounts(t *testing.T) {
	reader := &countsReader{counts: podCounts(4000)}
	sizer := newCoreGroupSizer(reader)
	now := time.Now()
	sizer.now = func() time.Time { return now }
	ctx := context.Background()

	replicas, ok := sizer.replicas(ctx)
	require.True(t, ok)
	assert.Equal(t, int32(2), replicas)
	assert.Equal(t, 5, reader.lists, "one list per counted kind")

	reader.counts = podCounts(40_000)
	replicas, _ = sizer.replicas(ctx)
	assert.Equal(t, int32(2), replicas, "counts are cached")
	assert.Equal(t, 5, reader.lists)

	now = now.Add(coreGroupCountsTTL)
	replicas, _ = sizer.replicas(ctx)
	assert.Equal(t, int32(3), replicas, "counts are refreshed after the TTL")
	assert.Equal(t, 10, reader.lists)

	now = now.Add(5 * coreGroupCountsTTL)
	reader.err = errors.New("api server unavailable")
	replicas, ok = sizer.replicas(ctx)
	assert.True(t, ok)
	assert.Equal(t, int32(3), replicas, "a failed refresh uses the last counts, however old")
}

func TestCoreGroupSizerNeverCounted(t *testing.T) {
	reader := &countsReader{err: errors.New("forbidden")}
	sizer := newCoreGroupSizer(reader)
	ctx := context.Background()

	_, ok := sizer.replicas(ctx)
	assert.False(t, ok)

	reader.err = nil
	replicas, ok := sizer.replicas(ctx)
	assert.True(t, ok, "the next call retries without waiting for the TTL")
	assert.Equal(t, int32(1), replicas)
}

func TestSizeCoreGroup(t *testing.T) {
	key := types.NamespacedName{Namespace: "ns-1", Name: "foo-cluster-checks-runner-core"}
	existing := func(replicas int32) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
		}
	}

	tests := []struct {
		name         string
		current      *appsv1.Deployment
		reader       *countsReader
		wantReplicas *int32
	}{
		{name: "new Deployment is sized from the counts", reader: &countsReader{counts: podCounts(4000)}, wantReplicas: new(int32(2))},
		{name: "existing Deployment is resized", current: existing(2), reader: &countsReader{counts: podCounts(40_000)}, wantReplicas: new(int32(3))},
		{name: "existing Deployment scaled by something else is resized", current: existing(5), reader: &countsReader{counts: podCounts(0)}, wantReplicas: new(int32(1))},
		{name: "never counted: new Deployment gets the fallback", reader: &countsReader{err: errors.New("forbidden")}, wantReplicas: new(coreGroupFallbackReplicas)},
		{name: "never counted: existing Deployment keeps its count", current: existing(3), reader: &countsReader{err: errors.New("forbidden")}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []client.Object
			if tt.current != nil {
				objects = append(objects, tt.current)
			}
			r := newTestReconciler(testScheme(), objects...)
			r.coreSizer = newCoreGroupSizer(tt.reader)

			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}}
			require.NoError(t, r.sizeCoreGroup(context.Background(), deployment))
			assert.Equal(t, tt.wantReplicas, deployment.Spec.Replicas)
		})
	}
}

func TestSizeCoreGroupDeploymentReadFails(t *testing.T) {
	newReconciler := func(reader *countsReader) *Reconciler {
		fakeClient := fake.NewClientBuilder().WithScheme(testScheme()).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return errors.New("cache unavailable")
			},
		}).Build()
		return &Reconciler{client: fakeClient, coreSizer: newCoreGroupSizer(reader)}
	}
	deployment := func() *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "foo-cluster-checks-runner-core", Namespace: "ns-1"}}
	}

	t.Run("a score doesn't need the Deployment", func(t *testing.T) {
		d := deployment()
		require.NoError(t, newReconciler(&countsReader{counts: podCounts(40_000)}).sizeCoreGroup(context.Background(), d))
		assert.Equal(t, new(int32(3)), d.Spec.Replicas)
	})

	t.Run("without a score the error is returned and no count is set", func(t *testing.T) {
		d := deployment()
		require.Error(t, newReconciler(&countsReader{err: errors.New("forbidden")}).sizeCoreGroup(context.Background(), d))
		assert.Nil(t, d.Spec.Replicas)
	})
}

func coreDeployment(t *testing.T, r *Reconciler) *appsv1.Deployment {
	t.Helper()
	deployment := &appsv1.Deployment{}
	require.NoError(t, r.client.Get(context.Background(), types.NamespacedName{Namespace: "ns-1", Name: "foo-cluster-checks-runner-core"}, deployment))
	return deployment
}

func scaleCoreDeployment(t *testing.T, r *Reconciler, replicas int32) {
	t.Helper()
	deployment := coreDeployment(t, r)
	deployment.Spec.Replicas = &replicas
	require.NoError(t, r.client.Update(context.Background(), deployment))
}

// withRunnerEnv changes the runner pod template so a reconcile updates the Deployment.
func withRunnerEnv(ddai *datadoghqv1alpha1.DatadogAgentInternal, value string) *datadoghqv1alpha1.DatadogAgentInternal {
	if ddai.Spec.Override == nil {
		ddai.Spec.Override = map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride{}
	}
	ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName] = &datadoghqv2alpha1.DatadogAgentComponentOverride{
		Env: []corev1.EnvVar{{Name: "CORE_SIZING_TEST", Value: value}},
	}
	return ddai
}

func runnerEnvValue(deployment *appsv1.Deployment) string {
	for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
		if env.Name == "CORE_SIZING_TEST" {
			return env.Value
		}
	}
	return ""
}

func TestReconcileCoreGroupSizing(t *testing.T) {
	t.Run("an unset replica count is sized from the cluster", func(t *testing.T) {
		r := newTestReconciler(testScheme())
		r.coreSizer = newCoreGroupSizer(&countsReader{counts: podCounts(40_000)})
		require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", nil, true), true))
		assert.Equal(t, new(int32(3)), coreDeployment(t, r).Spec.Replicas)
	})

	t.Run("a configured replica count wins", func(t *testing.T) {
		r := newTestReconciler(testScheme())
		reader := &countsReader{counts: podCounts(40_000)}
		r.coreSizer = newCoreGroupSizer(reader)
		groups := []componentccr.Group{{Name: componentccr.CoreGroupName, Override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Replicas: new(int32(5))}}}
		require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", groups, true), true))
		assert.Equal(t, new(int32(5)), coreDeployment(t, r).Spec.Replicas)
		assert.Zero(t, reader.lists)
	})

	t.Run("user groups are not sized", func(t *testing.T) {
		r := newTestReconciler(testScheme())
		reader := &countsReader{counts: podCounts(40_000)}
		r.coreSizer = newCoreGroupSizer(reader)
		groups := []componentccr.Group{{Name: "http", Checks: []string{"http_check"}}}
		require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", groups, false), true))
		assert.Nil(t, listDeployments(t, r)["foo-cluster-checks-runner-http"].Spec.Replicas)
		assert.Zero(t, reader.lists)
	})
}

func TestReconcileCoreGroupSizingOptOut(t *testing.T) {
	r := newTestReconciler(testScheme())
	reader := &countsReader{counts: podCounts(40_000)}
	r.coreSizer = newCoreGroupSizer(reader)
	optedOut := func(env string) *datadoghqv1alpha1.DatadogAgentInternal {
		ddai := withRunnerEnv(newTestDDAI("foo", nil, true), env)
		ddai.Annotations[datadoghqv2alpha1.AnnotationExperimentalCoreGroupSizing] = "false"
		return ddai
	}

	require.NoError(t, reconcileGroupsWith(r, optedOut("a"), true))
	assert.Nil(t, coreDeployment(t, r).Spec.Replicas, "the Operator leaves the count to the cluster default and autoscalers")

	scaleCoreDeployment(t, r, 5)
	require.NoError(t, reconcileGroupsWith(r, optedOut("b"), true))
	deployment := coreDeployment(t, r)
	assert.Equal(t, "b", runnerEnvValue(deployment), "the Deployment was updated")
	assert.Equal(t, new(int32(5)), deployment.Spec.Replicas, "an update keeps the autoscaler's count")
	assert.Zero(t, reader.lists, "no objects are counted when sizing is off")
}

func TestReconcileCoreGroupKeepsCountUntilFirstScore(t *testing.T) {
	r := newTestReconciler(testScheme())
	r.coreSizer = newCoreGroupSizer(&countsReader{counts: podCounts(40_000)})
	require.NoError(t, reconcileGroupsWith(r, withRunnerEnv(newTestDDAI("foo", nil, true), "a"), true))
	require.Equal(t, new(int32(3)), coreDeployment(t, r).Spec.Replicas)

	// A restarted Operator that can't count yet keeps the live count through an update.
	reader := &countsReader{counts: podCounts(0), err: errors.New("api server unavailable")}
	r.coreSizer = newCoreGroupSizer(reader)
	require.NoError(t, reconcileGroupsWith(r, withRunnerEnv(newTestDDAI("foo", nil, true), "b"), true))
	deployment := coreDeployment(t, r)
	assert.Equal(t, "b", runnerEnvValue(deployment), "the Deployment was updated")
	assert.Equal(t, new(int32(3)), deployment.Spec.Replicas)

	reader.err = nil
	require.NoError(t, reconcileGroupsWith(r, withRunnerEnv(newTestDDAI("foo", nil, true), "b"), true))
	assert.Equal(t, new(int32(1)), coreDeployment(t, r).Spec.Replicas, "the first successful count sizes it")
}
