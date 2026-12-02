// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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
	"github.com/DataDog/datadog-operator/pkg/controller/utils/comparison"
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
		var pods []client.Object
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

	replicas, counts := sizer.replicas(ctx, nil)
	assert.Equal(t, int32(2), replicas)
	require.NotNil(t, counts)
	assert.Equal(t, int64(4000), counts.pods)
	assert.Equal(t, 5, reader.lists, "one list per counted kind")

	reader.counts = podCounts(40_000)
	replicas, _ = sizer.replicas(ctx, nil)
	assert.Equal(t, int32(2), replicas, "counts are cached")
	assert.Equal(t, 5, reader.lists)

	now = now.Add(coreGroupCountsTTL)
	replicas, _ = sizer.replicas(ctx, nil)
	assert.Equal(t, int32(3), replicas, "counts are refreshed after the TTL")
	assert.Equal(t, 10, reader.lists)

	now = now.Add(5 * coreGroupCountsTTL)
	reader.err = errors.New("api server unavailable")
	replicas, counts = sizer.replicas(ctx, nil)
	assert.Equal(t, int32(3), replicas, "a failed refresh uses the last counts, however old")
	require.NotNil(t, counts)
	assert.Equal(t, int64(40_000), counts.pods)
}

func TestCoreGroupSizerFallsBackUntilFirstCount(t *testing.T) {
	reader := &countsReader{counts: podCounts(0), err: errors.New("forbidden")}
	sizer := newCoreGroupSizer(reader)
	ctx := context.Background()

	replicas, counts := sizer.replicas(ctx, nil)
	assert.Equal(t, coreGroupFallbackReplicas, replicas)
	assert.Nil(t, counts)

	reader.err = nil
	replicas, counts = sizer.replicas(ctx, nil)
	assert.Equal(t, int32(1), replicas, "the next reconcile retries without waiting for the TTL")
	assert.NotNil(t, counts)

	reader.err = errors.New("forbidden")
	sizer.now = func() time.Time { return time.Now().Add(coreGroupCountsTTL) }
	replicas, _ = sizer.replicas(ctx, new(int32(3)))
	assert.Equal(t, int32(1), replicas, "once a count has succeeded, failures keep using it over the seed")
}

func TestCoreGroupSizerSeedsFromDeployment(t *testing.T) {
	sizer := newCoreGroupSizer(&countsReader{err: errors.New("forbidden")})
	replicas, counts := sizer.replicas(context.Background(), new(int32(3)))
	assert.Equal(t, int32(3), replicas, "the count the Operator set before is kept until a count succeeds")
	assert.Nil(t, counts)
}

func TestSizeCoreGroup(t *testing.T) {
	key := types.NamespacedName{Namespace: "ns-1", Name: "foo-cluster-checks-runner-core"}
	existing := func(replicas int32, annotations map[string]string) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, Annotations: annotations},
			Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
		}
	}

	tests := []struct {
		name             string
		current          *appsv1.Deployment
		pods             int64
		wantReplicas     *int32
		wantAnnotation   string
		wantCountsListed bool
	}{
		{
			name:             "new Deployment is sized from the counts",
			pods:             4000,
			wantReplicas:     new(int32(2)),
			wantAnnotation:   "2",
			wantCountsListed: true,
		},
		{
			name:             "Deployment the Operator sized is resized",
			current:          existing(2, map[string]string{coreGroupSizedReplicasAnnotation: "2"}),
			pods:             40_000,
			wantReplicas:     new(int32(3)),
			wantAnnotation:   "3",
			wantCountsListed: true,
		},
		{
			name:           "Deployment scaled by something else is left alone",
			current:        existing(5, map[string]string{coreGroupSizedReplicasAnnotation: "2"}),
			pods:           40_000,
			wantAnnotation: "2",
		},
		{
			name:             "Deployment whose count was configured before is sized",
			current:          existing(5, map[string]string{coreGroupSizedReplicasAnnotation: ""}),
			pods:             4000,
			wantReplicas:     new(int32(2)),
			wantAnnotation:   "2",
			wantCountsListed: true,
		},
		{
			name:             "Deployment created before sizing existed is sized",
			current:          existing(2, nil),
			pods:             0,
			wantReplicas:     new(int32(1)),
			wantAnnotation:   "1",
			wantCountsListed: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []client.Object
			if tt.current != nil {
				objects = append(objects, tt.current)
			}
			r := newTestReconciler(testScheme(), objects...)
			reader := &countsReader{counts: podCounts(tt.pods)}
			r.coreSizer = newCoreGroupSizer(reader)

			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}}
			require.NoError(t, r.sizeCoreGroup(context.Background(), deployment))

			assert.Equal(t, tt.wantReplicas, deployment.Spec.Replicas)
			assert.Equal(t, tt.wantAnnotation, deployment.Annotations[coreGroupSizedReplicasAnnotation])
			assert.Equal(t, tt.wantCountsListed, reader.lists > 0)
		})
	}
}

func TestSizeCoreGroupNeverCounted(t *testing.T) {
	key := types.NamespacedName{Namespace: "ns-1", Name: "foo-cluster-checks-runner-core"}
	existing := func(replicas int32, annotations map[string]string) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, Annotations: annotations},
			Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
		}
	}

	tests := []struct {
		name         string
		current      *appsv1.Deployment
		wantReplicas int32
	}{
		{name: "new Deployment gets the fallback", wantReplicas: coreGroupFallbackReplicas},
		{name: "Deployment the Operator sized keeps its count", current: existing(3, map[string]string{coreGroupSizedReplicasAnnotation: "3"}), wantReplicas: 3},
		{name: "Deployment the Operator never sized gets the fallback", current: existing(1, nil), wantReplicas: coreGroupFallbackReplicas},
		{name: "Deployment whose count was configured before gets the fallback", current: existing(5, map[string]string{coreGroupSizedReplicasAnnotation: ""}), wantReplicas: coreGroupFallbackReplicas},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []client.Object
			if tt.current != nil {
				objects = append(objects, tt.current)
			}
			r := newTestReconciler(testScheme(), objects...)
			r.coreSizer = newCoreGroupSizer(&countsReader{err: errors.New("forbidden")})

			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}}
			require.NoError(t, r.sizeCoreGroup(context.Background(), deployment))
			assert.Equal(t, &tt.wantReplicas, deployment.Spec.Replicas)
			assert.Equal(t, strconv.Itoa(int(tt.wantReplicas)), deployment.Annotations[coreGroupSizedReplicasAnnotation])
		})
	}
}

func TestReconcileCoreGroupSizing(t *testing.T) {
	t.Run("an unset replica count is sized from the cluster", func(t *testing.T) {
		r := newTestReconciler(testScheme())
		r.coreSizer = newCoreGroupSizer(&countsReader{counts: podCounts(40_000)})
		require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", nil, true), true))

		deployment := listDeployments(t, r)["foo-cluster-checks-runner-core"]
		assert.Equal(t, new(int32(3)), deployment.Spec.Replicas)
		assert.Equal(t, "3", deployment.Annotations[coreGroupSizedReplicasAnnotation])
	})

	t.Run("a configured replica count wins and clears the sizing record", func(t *testing.T) {
		r := newTestReconciler(testScheme())
		reader := &countsReader{counts: podCounts(40_000)}
		r.coreSizer = newCoreGroupSizer(reader)
		groups := []componentccr.Group{{Name: componentccr.CoreGroupName, Override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Replicas: new(int32(5))}}}
		require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", groups, true), true))

		deployment := listDeployments(t, r)["foo-cluster-checks-runner-core"]
		assert.Equal(t, new(int32(5)), deployment.Spec.Replicas)
		value, ok := deployment.Annotations[coreGroupSizedReplicasAnnotation]
		assert.True(t, ok)
		assert.Empty(t, value)
		assert.Zero(t, reader.lists)
	})

	t.Run("user groups are not sized", func(t *testing.T) {
		r := newTestReconciler(testScheme())
		reader := &countsReader{counts: podCounts(40_000)}
		r.coreSizer = newCoreGroupSizer(reader)
		groups := []componentccr.Group{{Name: "http", Checks: []string{"http_check"}}}
		require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", groups, false), true))

		deployment := listDeployments(t, r)["foo-cluster-checks-runner-http"]
		assert.Nil(t, deployment.Spec.Replicas)
		assert.NotContains(t, deployment.Annotations, coreGroupSizedReplicasAnnotation)
		assert.Zero(t, reader.lists)
	})
}

func TestDeploymentHashInput(t *testing.T) {
	deployment := &appsv1.Deployment{Spec: appsv1.DeploymentSpec{Replicas: new(int32(2))}}
	assert.Equal(t, deployment.Spec, deploymentHashInput(deployment), "Deployments without the sizing annotation hash their spec alone")

	hashOf := func(sized string) string {
		d := deployment.DeepCopy()
		setDeploymentAnnotation(d, coreGroupSizedReplicasAnnotation, sized)
		hash, err := comparison.GenerateMD5ForSpec(deploymentHashInput(d))
		require.NoError(t, err)
		return hash
	}
	assert.NotEqual(t, hashOf("2"), hashOf(""), "a change to the sizing annotation alone changes the hash")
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

func withRunnerEnv(ddai *datadoghqv1alpha1.DatadogAgentInternal, value string) *datadoghqv1alpha1.DatadogAgentInternal {
	if ddai.Spec.Override == nil {
		ddai.Spec.Override = map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride{}
	}
	ddai.Spec.Override[datadoghqv2alpha1.ClusterChecksRunnerComponentName] = &datadoghqv2alpha1.DatadogAgentComponentOverride{
		Env: []corev1.EnvVar{{Name: "CORE_SIZING_TEST", Value: value}},
	}
	return ddai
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
	deployment := coreDeployment(t, r)
	assert.Nil(t, deployment.Spec.Replicas, "the Operator leaves the count to the cluster default and autoscalers")
	assert.Empty(t, deployment.Annotations[coreGroupSizedReplicasAnnotation])

	scaleCoreDeployment(t, r, 5)
	require.NoError(t, reconcileGroupsWith(r, optedOut("b"), true))
	deployment = coreDeployment(t, r)
	assert.Equal(t, "b", deployment.Spec.Template.Spec.Containers[0].Env[len(deployment.Spec.Template.Spec.Containers[0].Env)-1].Value, "the Deployment was updated")
	assert.Equal(t, new(int32(5)), deployment.Spec.Replicas, "an update keeps the autoscaler's count")
	assert.Zero(t, reader.lists, "no objects are counted when sizing is off")
}

func TestReconcileCoreGroupBacksOffThroughUpdates(t *testing.T) {
	r := newTestReconciler(testScheme())
	r.coreSizer = newCoreGroupSizer(&countsReader{counts: podCounts(4000)})

	require.NoError(t, reconcileGroupsWith(r, withRunnerEnv(newTestDDAI("foo", nil, true), "a"), true))
	assert.Equal(t, new(int32(2)), coreDeployment(t, r).Spec.Replicas)

	scaleCoreDeployment(t, r, 5)
	require.NoError(t, reconcileGroupsWith(r, withRunnerEnv(newTestDDAI("foo", nil, true), "b"), true))
	deployment := coreDeployment(t, r)
	assert.Equal(t, new(int32(5)), deployment.Spec.Replicas, "a spec change doesn't overwrite an external count")
	assert.Equal(t, "2", deployment.Annotations[coreGroupSizedReplicasAnnotation])
}

func TestReconcileCoreGroupAnnotationOnlyChangeIsWritten(t *testing.T) {
	r := newTestReconciler(testScheme())
	r.coreSizer = newCoreGroupSizer(&countsReader{counts: podCounts(4000)})

	require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", nil, true), true))
	deployment := coreDeployment(t, r)
	require.Equal(t, new(int32(2)), deployment.Spec.Replicas)
	require.Equal(t, "2", deployment.Annotations[coreGroupSizedReplicasAnnotation])

	pinned := []componentccr.Group{{Name: componentccr.CoreGroupName, Override: &datadoghqv2alpha1.DatadogAgentComponentOverride{Replicas: new(int32(2))}}}
	require.NoError(t, reconcileGroupsWith(r, newTestDDAI("foo", pinned, true), true))
	deployment = coreDeployment(t, r)
	assert.Equal(t, new(int32(2)), deployment.Spec.Replicas)
	value, ok := deployment.Annotations[coreGroupSizedReplicasAnnotation]
	assert.True(t, ok)
	assert.Empty(t, value, "configuring the count the Operator already set still clears its record")
}
