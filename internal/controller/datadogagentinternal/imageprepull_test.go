// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/pkg/condition"
)

const (
	prePullOldImage = "registry.datadoghq.com/agent:7.70.0"
	prePullNewImage = "registry.datadoghq.com/agent:7.71.0"
)

// newPrePullTestReconciler returns a reconciler with pre-pull enabled. kubeFledgedInstalled
// controls whether the ImageCache kind is known to the client, like the CRD being installed.
func newPrePullTestReconciler(kubeFledgedInstalled bool) *Reconciler {
	sch := runtime.NewScheme()
	_ = scheme.AddToScheme(sch)
	_ = v1alpha1.AddToScheme(sch)
	_ = v2alpha1.AddToScheme(sch)
	builder := fake.NewClientBuilder().WithScheme(sch)
	if kubeFledgedInstalled {
		sch.AddKnownTypeWithName(imageCacheGVK, &unstructured.Unstructured{})
		sch.AddKnownTypeWithName(imageCacheGVK.GroupVersion().WithKind("ImageCacheList"), &unstructured.UnstructuredList{})
	} else {
		// The fake client accepts any unstructured kind: answer like an API server without the CRD.
		noMatch := &meta.NoKindMatchError{GroupKind: imageCacheGVK.GroupKind(), SearchedVersions: []string{imageCacheGVK.Version}}
		isImageCache := func(obj runtime.Object) bool {
			return obj.GetObjectKind().GroupVersionKind().Group == imageCacheGVK.Group
		}
		builder = builder.WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if isImageCache(obj) {
					return noMatch
				}
				return c.Get(ctx, key, obj, opts...)
			},
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if isImageCache(list) {
					return noMatch
				}
				return c.List(ctx, list, opts...)
			},
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if isImageCache(obj) {
					return noMatch
				}
				return c.Create(ctx, obj, opts...)
			},
		})
	}
	return &Reconciler{
		client:   builder.Build(),
		scheme:   sch,
		recorder: record.NewFakeRecorder(100),
		options:  ReconcilerOptions{AgentImagePrePullEnabled: true},
	}
}

func newPrePullTestDaemonSet(image string) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "dda-foo-agent", Namespace: "ns-1"},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "agent"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "agent"}},
				Spec: corev1.PodSpec{
					NodeSelector:     map[string]string{"kubernetes.io/os": "linux"},
					ImagePullSecrets: []corev1.LocalObjectReference{{Name: "registry-creds"}},
					InitContainers:   []corev1.Container{{Name: "init-config", Image: image}},
					Containers: []corev1.Container{
						{Name: "agent", Image: image},
						{Name: "trace-agent", Image: image},
					},
				},
			},
		},
	}
}

func prePullReconcile(t *testing.T, r *Reconciler, ddai *v1alpha1.DatadogAgentInternal, image string, status *v1alpha1.DatadogAgentInternalStatus) time.Duration {
	t.Helper()
	res, err := r.createOrUpdateDaemonset(context.Background(), ddai, newPrePullTestDaemonSet(image), status, updateDSStatusV2WithAgent)
	require.NoError(t, err)
	return res.RequeueAfter
}

func agentImage(t *testing.T, r *Reconciler) string {
	t.Helper()
	return getDaemonSet(t, r, newPrePullTestDaemonSet("")).Spec.Template.Spec.Containers[0].Image
}

func listImageCaches(t *testing.T, r *Reconciler) []unstructured.Unstructured {
	t.Helper()
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(imageCacheGVK.GroupVersion().WithKind("ImageCacheList"))
	require.NoError(t, r.client.List(context.Background(), list, client.InNamespace("ns-1")))
	return list.Items
}

func setImageCacheStatus(t *testing.T, r *Reconciler, name, status string) {
	t.Helper()
	ic := &unstructured.Unstructured{}
	ic.SetGroupVersionKind(imageCacheGVK)
	require.NoError(t, r.client.Get(context.Background(), client.ObjectKey{Namespace: "ns-1", Name: name}, ic))
	require.NoError(t, unstructured.SetNestedField(ic.Object, status, "status", "status"))
	require.NoError(t, r.client.Update(context.Background(), ic))
}

// setDaemonSetRollout sets the DaemonSet status as the DaemonSet controller would,
// with updated of desired pods running the current template.
func setDaemonSetRollout(t *testing.T, r *Reconciler, updated, desired int32) {
	t.Helper()
	ds := getDaemonSet(t, r, newPrePullTestDaemonSet(""))
	ds.Status.ObservedGeneration = ds.Generation
	ds.Status.DesiredNumberScheduled = desired
	ds.Status.UpdatedNumberScheduled = updated
	require.NoError(t, r.client.Status().Update(context.Background(), ds))
}

func prePullCondition(status *v1alpha1.DatadogAgentInternalStatus) *metav1.Condition {
	return condition.GetDDAICondition(status, common.AgentImagePrePullConditionType)
}

func TestPrePull_WaitsForImageCacheBeforeUpdatingDaemonSet(t *testing.T) {
	r := newPrePullTestReconciler(true)
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}

	// Creating the DaemonSet is not gated: no agent is running yet.
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullOldImage, status))
	assert.Equal(t, prePullOldImage, agentImage(t, r))
	assert.Empty(t, listImageCaches(t, r))

	// Image change: the DaemonSet is held and an ImageCache is created.
	assert.Equal(t, prePullPollPeriod, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Equal(t, prePullOldImage, agentImage(t, r), "DaemonSet must not be updated before the pre-pull completes")

	caches := listImageCaches(t, r)
	require.Len(t, caches, 1)
	ic := caches[0]
	assert.Equal(t, imageCacheName("dda-foo", []string{prePullNewImage}), ic.GetName())
	assert.Equal(t, "dda-foo", ic.GetLabels()[prePullForLabelKey], "labelled with the DatadogAgent sharing it")
	require.Len(t, ic.GetOwnerReferences(), 1)
	assert.Equal(t, ddai.Name, ic.GetOwnerReferences()[0].Name)
	cacheSpec, _, _ := unstructured.NestedSlice(ic.Object, "spec", "cacheSpec")
	require.Len(t, cacheSpec, 1)
	assert.Equal(t, map[string]any{
		"images":       []any{prePullNewImage},
		"nodeSelector": map[string]any{"kubernetes.io/os": "linux"},
	}, cacheSpec[0])
	secrets, _, _ := unstructured.NestedSlice(ic.Object, "spec", "imagePullSecrets")
	assert.Equal(t, []any{map[string]any{"name": "registry-creds"}}, secrets)
	require.NotNil(t, prePullCondition(status))
	assert.Equal(t, metav1.ConditionUnknown, prePullCondition(status).Status)
	assert.Equal(t, prePullReasonInProgress, prePullCondition(status).Reason)

	// Still processing: still held.
	setImageCacheStatus(t, r, ic.GetName(), "Processing")
	assert.Equal(t, prePullPollPeriod, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Equal(t, prePullOldImage, agentImage(t, r))

	// Pulled: the DaemonSet is updated; the ImageCache is kept for the rollout.
	setImageCacheStatus(t, r, ic.GetName(), imageCacheStatusSucceeded)
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Equal(t, prePullNewImage, agentImage(t, r))
	assert.Len(t, listImageCaches(t, r), 1)
	assert.Equal(t, metav1.ConditionTrue, prePullCondition(status).Status)
	assert.Equal(t, prePullReasonSucceeded, prePullCondition(status).Reason)

	// Rollout in progress: the ImageCache stays, so kube-fledged's refresh can pull
	// again an image garbage collected before its node's turn.
	setDaemonSetRollout(t, r, 4, 10)
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Len(t, listImageCaches(t, r), 1)
	assert.Equal(t, prePullReasonSucceeded, prePullCondition(status).Reason)

	// Rollout complete: the ImageCache is deleted.
	setDaemonSetRollout(t, r, 10, 10)
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Empty(t, listImageCaches(t, r))
	assert.Equal(t, metav1.ConditionTrue, prePullCondition(status).Status)
	assert.Equal(t, prePullReasonRolloutComplete, prePullCondition(status).Reason)
	assert.NotContains(t, prePullCondition(status).Message, prePullKeptSuffix)

	// Steady state: nothing recreated.
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Empty(t, listImageCaches(t, r))
	assert.Equal(t, prePullReasonRolloutComplete, prePullCondition(status).Reason)
}

func TestPrePull_ProceedsWhenImageCacheFails(t *testing.T) {
	r := newPrePullTestReconciler(true)
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}

	prePullReconcile(t, r, ddai, prePullOldImage, status)
	prePullReconcile(t, r, ddai, prePullNewImage, status)
	caches := listImageCaches(t, r)
	require.Len(t, caches, 1)

	setImageCacheStatus(t, r, caches[0].GetName(), imageCacheStatusFailed)
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Equal(t, prePullNewImage, agentImage(t, r))
	// Kept for the rollout: kube-fledged's refresh retries the nodes that failed.
	assert.Len(t, listImageCaches(t, r), 1)
	assert.Equal(t, metav1.ConditionFalse, prePullCondition(status).Status)
	assert.Equal(t, prePullReasonFailed, prePullCondition(status).Reason)

	setDaemonSetRollout(t, r, 2, 2)
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Empty(t, listImageCaches(t, r))
	assert.Equal(t, metav1.ConditionFalse, prePullCondition(status).Status, "the status still tells the images were not pre-pulled")
	assert.Equal(t, prePullReasonRolloutComplete, prePullCondition(status).Reason)
}

func TestPrePull_ProceedsAfterTimeout(t *testing.T) {
	r := newPrePullTestReconciler(true)
	r.options.AgentImagePrePullTimeout = time.Minute
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}

	prePullReconcile(t, r, ddai, prePullOldImage, status)
	// An ImageCache stuck in Processing for longer than the timeout.
	stale := &unstructured.Unstructured{}
	stale.SetGroupVersionKind(imageCacheGVK)
	stale.SetNamespace("ns-1")
	stale.SetName(imageCacheName("dda-foo", []string{prePullNewImage}))
	stale.SetLabels(prePullLabels("dda-foo"))
	stale.SetCreationTimestamp(metav1.NewTime(time.Now().Add(-2 * time.Minute)))
	require.NoError(t, unstructured.SetNestedField(stale.Object, "Processing", "status", "status"))
	require.NoError(t, r.client.Create(context.Background(), stale))

	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Equal(t, prePullNewImage, agentImage(t, r))
	assert.Equal(t, prePullReasonTimedOut, prePullCondition(status).Reason)
	// Kept so the pull can still finish on the nodes the rollout has not reached yet.
	assert.Len(t, listImageCaches(t, r), 1)

	setDaemonSetRollout(t, r, 2, 2)
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Empty(t, listImageCaches(t, r))
	assert.Equal(t, prePullReasonRolloutComplete, prePullCondition(status).Reason)
}

func TestPrePull_NewVersionDuringRolloutReplacesKeptCache(t *testing.T) {
	r := newPrePullTestReconciler(true)
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}
	const newerImage = "registry.datadoghq.com/agent:7.72.0"

	prePullReconcile(t, r, ddai, prePullOldImage, status)
	prePullReconcile(t, r, ddai, prePullNewImage, status)
	setImageCacheStatus(t, r, imageCacheName("dda-foo", []string{prePullNewImage}), imageCacheStatusSucceeded)
	prePullReconcile(t, r, ddai, prePullNewImage, status)
	require.Equal(t, prePullNewImage, agentImage(t, r))
	setDaemonSetRollout(t, r, 3, 10)

	// A new version arrives before the rollout completes.
	assert.Equal(t, prePullPollPeriod, prePullReconcile(t, r, ddai, newerImage, status))
	caches := listImageCaches(t, r)
	require.Len(t, caches, 1)
	assert.Equal(t, imageCacheName("dda-foo", []string{newerImage}), caches[0].GetName())
	assert.Equal(t, prePullReasonInProgress, prePullCondition(status).Reason)
}

func TestPrePull_VersionChangedMidPull(t *testing.T) {
	r := newPrePullTestReconciler(true)
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}
	const newerImage = "registry.datadoghq.com/agent:7.72.0"

	prePullReconcile(t, r, ddai, prePullOldImage, status)
	prePullReconcile(t, r, ddai, prePullNewImage, status)
	prePullReconcile(t, r, ddai, newerImage, status)

	caches := listImageCaches(t, r)
	require.Len(t, caches, 1, "the cache for the abandoned image must be deleted")
	assert.Equal(t, imageCacheName("dda-foo", []string{newerImage}), caches[0].GetName())
	assert.Equal(t, prePullOldImage, agentImage(t, r))

	// Reverting to the running image drops the pending pre-pull.
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullOldImage, status))
	assert.Empty(t, listImageCaches(t, r))
	assert.Nil(t, prePullCondition(status))
}

func TestPrePull_NonImageChangeIsNotGated(t *testing.T) {
	r := newPrePullTestReconciler(true)
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}

	prePullReconcile(t, r, ddai, prePullOldImage, status)
	ds := newPrePullTestDaemonSet(prePullOldImage)
	ds.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "DD_LOG_LEVEL", Value: "debug"}}
	res, err := r.createOrUpdateDaemonset(context.Background(), ddai, ds, status, updateDSStatusV2WithAgent)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter)
	assert.Len(t, getDaemonSet(t, r, ds).Spec.Template.Spec.Containers[0].Env, 1)
	assert.Empty(t, listImageCaches(t, r))
	assert.Nil(t, prePullCondition(status))
}

func TestPrePull_KubeFledgedNotInstalled(t *testing.T) {
	r := newPrePullTestReconciler(false)
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}

	prePullReconcile(t, r, ddai, prePullOldImage, status)
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Equal(t, prePullNewImage, agentImage(t, r))
	require.NotNil(t, prePullCondition(status))
	assert.Equal(t, prePullReasonNotInstalled, prePullCondition(status).Reason)
}

func TestPrePull_DisabledByDefault(t *testing.T) {
	r := newPrePullTestReconciler(true)
	r.options.AgentImagePrePullEnabled = false
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}

	prePullReconcile(t, r, ddai, prePullOldImage, status)
	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, status))
	assert.Equal(t, prePullNewImage, agentImage(t, r))
	assert.Empty(t, listImageCaches(t, r))
}

func TestImageCacheName(t *testing.T) {
	images := []string{prePullNewImage}
	assert.Equal(t, imageCacheName("dda-foo", images), imageCacheName("dda-foo", images), "name must be stable")
	assert.NotEqual(t, imageCacheName("dda-foo", images), imageCacheName("dda-foo", []string{prePullOldImage}))

	long := imageCacheName(strings.Repeat("a", 80)+"-agent", images)
	assert.LessOrEqual(t, len(long), 63)
	assert.True(t, strings.HasPrefix(long, "aaaa"))
}

func TestNewImages(t *testing.T) {
	current := newPrePullTestDaemonSet(prePullOldImage).Spec.Template.Spec
	desired := newPrePullTestDaemonSet(prePullNewImage).Spec.Template.Spec
	desired.Containers = append(desired.Containers, corev1.Container{Name: "system-probe", Image: prePullOldImage})
	assert.Equal(t, []string{prePullNewImage}, newImages(&current, &desired))
	assert.Empty(t, newImages(&current, &current))
}

// A reconcile can read a DDAI older than the DaemonSet: the condition still says the
// pull is in progress while the DaemonSet already runs the pre-pulled images. That
// must not be taken for a cancelled pre-pull.
func TestPrePull_StaleStatusDoesNotDeleteCacheDuringRollout(t *testing.T) {
	r := newPrePullTestReconciler(true)
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}

	prePullReconcile(t, r, ddai, prePullOldImage, status)
	prePullReconcile(t, r, ddai, prePullNewImage, status)
	staleStatus := status.DeepCopy()
	require.Equal(t, prePullReasonInProgress, prePullCondition(staleStatus).Reason)

	setImageCacheStatus(t, r, imageCacheName("dda-foo", []string{prePullNewImage}), imageCacheStatusSucceeded)
	prePullReconcile(t, r, ddai, prePullNewImage, status)
	require.Equal(t, prePullNewImage, agentImage(t, r))
	setDaemonSetRollout(t, r, 1, 10)

	assert.Zero(t, prePullReconcile(t, r, ddai, prePullNewImage, staleStatus))
	assert.Len(t, listImageCaches(t, r), 1, "the cache of the rollout in progress must be kept")
	assert.NotNil(t, prePullCondition(staleStatus))
}

func nodeAffinity(terms ...[]corev1.NodeSelectorRequirement) *corev1.Affinity {
	selectorTerms := make([]corev1.NodeSelectorTerm, 0, len(terms))
	for _, reqs := range terms {
		selectorTerms = append(selectorTerms, corev1.NodeSelectorTerm{MatchExpressions: reqs})
	}
	return &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: selectorTerms},
	}}
}

func TestPrePullNodeSelectors(t *testing.T) {
	const profileLabel = "agent.datadoghq.com/datadogagentprofile-datadog"
	in := func(key string, values ...string) corev1.NodeSelectorRequirement {
		return corev1.NodeSelectorRequirement{Key: key, Operator: corev1.NodeSelectorOpIn, Values: values}
	}
	tests := []struct {
		name string
		spec corev1.PodSpec
		want []map[string]string
	}{
		{
			name: "no constraint: every node",
			want: []map[string]string{{}},
		},
		{
			name: "nodeSelector only",
			spec: corev1.PodSpec{NodeSelector: map[string]string{"kubernetes.io/os": "linux"}},
			want: []map[string]string{{"kubernetes.io/os": "linux"}},
		},
		{
			name: "profile DaemonSet: user requirement and profile node label",
			spec: corev1.PodSpec{Affinity: nodeAffinity([]corev1.NodeSelectorRequirement{
				in("pool", "special"),
				in(profileLabel, "special"),
			})},
			want: []map[string]string{{"pool": "special", profileLabel: "special"}},
		},
		{
			name: "default DaemonSet: DoesNotExist cannot be expressed, every node",
			spec: corev1.PodSpec{Affinity: nodeAffinity([]corev1.NodeSelectorRequirement{
				{Key: profileLabel, Operator: corev1.NodeSelectorOpDoesNotExist},
			})},
			want: []map[string]string{{}},
		},
		{
			name: "default DaemonSet with a nodeSelector keeps it",
			spec: corev1.PodSpec{
				NodeSelector: map[string]string{"kubernetes.io/os": "linux"},
				Affinity: nodeAffinity([]corev1.NodeSelectorRequirement{
					{Key: profileLabel, Operator: corev1.NodeSelectorOpDoesNotExist},
				}),
			},
			want: []map[string]string{{"kubernetes.io/os": "linux"}},
		},
		{
			name: "In with several values: one entry per value",
			spec: corev1.PodSpec{Affinity: nodeAffinity([]corev1.NodeSelectorRequirement{
				in("zone", "b", "a"),
				{Key: "spot", Operator: corev1.NodeSelectorOpNotIn, Values: []string{"true"}},
			})},
			want: []map[string]string{{"zone": "a"}, {"zone": "b"}},
		},
		{
			name: "terms are ORed",
			spec: corev1.PodSpec{Affinity: nodeAffinity(
				[]corev1.NodeSelectorRequirement{in("pool", "a")},
				[]corev1.NodeSelectorRequirement{in("pool", "b")},
			)},
			want: []map[string]string{{"pool": "a"}, {"pool": "b"}},
		},
		{
			name: "a term without expressible requirement covers every node",
			spec: corev1.PodSpec{Affinity: nodeAffinity(
				[]corev1.NodeSelectorRequirement{in("pool", "a")},
				[]corev1.NodeSelectorRequirement{{Key: "gpu", Operator: corev1.NodeSelectorOpExists}},
			)},
			want: []map[string]string{{}},
		},
		{
			name: "In must agree with the nodeSelector",
			spec: corev1.PodSpec{
				NodeSelector: map[string]string{"pool": "a"},
				Affinity: nodeAffinity(
					[]corev1.NodeSelectorRequirement{in("pool", "a", "b")},
					[]corev1.NodeSelectorRequirement{in("pool", "c")},
				),
			},
			want: []map[string]string{{"pool": "a"}},
		},
		{
			name: "too many combinations: nodeSelector only",
			spec: corev1.PodSpec{
				NodeSelector: map[string]string{"kubernetes.io/os": "linux"},
				Affinity: nodeAffinity([]corev1.NodeSelectorRequirement{
					in("a", "1", "2", "3", "4"), in("b", "1", "2", "3", "4"), in("c", "1", "2", "3"),
				}),
			},
			want: []map[string]string{{"kubernetes.io/os": "linux"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, prePullNodeSelectors(&tt.spec))
		})
	}
}

func TestPrePull_ProfileDaemonSetTargetsItsNodes(t *testing.T) {
	const profileLabel = "agent.datadoghq.com/datadogagentprofile-ns-1"
	r := newPrePullTestReconciler(true)
	ddai := newRolloutTestDDAI()
	status := &v1alpha1.DatadogAgentInternalStatus{}
	withProfileAffinity := func(image string) *appsv1.DaemonSet {
		ds := newPrePullTestDaemonSet(image)
		ds.Spec.Template.Spec.NodeSelector = nil
		ds.Spec.Template.Spec.Affinity = nodeAffinity([]corev1.NodeSelectorRequirement{
			{Key: "pool", Operator: corev1.NodeSelectorOpIn, Values: []string{"special"}},
			{Key: profileLabel, Operator: corev1.NodeSelectorOpIn, Values: []string{"special"}},
		})
		return ds
	}

	_, err := r.createOrUpdateDaemonset(context.Background(), ddai, withProfileAffinity(prePullOldImage), status, updateDSStatusV2WithAgent)
	require.NoError(t, err)
	res, err := r.createOrUpdateDaemonset(context.Background(), ddai, withProfileAffinity(prePullNewImage), status, updateDSStatusV2WithAgent)
	require.NoError(t, err)
	assert.Equal(t, prePullPollPeriod, res.RequeueAfter)

	caches := listImageCaches(t, r)
	require.Len(t, caches, 1)
	cacheSpec, _, _ := unstructured.NestedSlice(caches[0].Object, "spec", "cacheSpec")
	assert.Equal(t, []any{map[string]any{
		"images":       []any{prePullNewImage},
		"nodeSelector": map[string]any{"pool": "special", profileLabel: "special"},
	}}, cacheSpec)
}

// sharedPrePullFixture is a DatadogAgent "dda-foo" with a default DDAI and a profile DDAI,
// each with its DaemonSet.
type sharedPrePullFixture struct {
	r                     *Reconciler
	defaultDDAI, profDDAI *v1alpha1.DatadogAgentInternal
	defaultSt, profSt     *v1alpha1.DatadogAgentInternalStatus
}

const sharedProfileLabel = "agent.datadoghq.com/datadogagentprofile-ns-1"

func newSharedPrePullFixture(t *testing.T) *sharedPrePullFixture {
	t.Helper()
	r := newPrePullTestReconciler(true)
	newDDAI := func(name string) *v1alpha1.DatadogAgentInternal {
		ddai := &v1alpha1.DatadogAgentInternal{ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "ns-1",
			Labels: map[string]string{apicommon.DatadogAgentNameLabelKey: "dda-foo"},
		}}
		require.NoError(t, r.client.Create(context.Background(), ddai))
		return ddai
	}
	// The DatadogAgent restricts the node Agent to Linux nodes.
	require.NoError(t, r.client.Create(context.Background(), &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{Name: "dda-foo", Namespace: "ns-1"},
		Spec: v2alpha1.DatadogAgentSpec{Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.NodeAgentComponentName: {NodeSelector: map[string]string{"kubernetes.io/os": "linux"}},
		}},
	}))
	return &sharedPrePullFixture{
		r:           r,
		defaultDDAI: newDDAI("dda-foo"),
		profDDAI:    newDDAI("dda-foo-special"),
		defaultSt:   &v1alpha1.DatadogAgentInternalStatus{},
		profSt:      &v1alpha1.DatadogAgentInternalStatus{},
	}
}

func sharedDaemonSet(name, image string, profile bool) *appsv1.DaemonSet {
	ds := newPrePullTestDaemonSet(image)
	ds.Name = name
	if profile {
		ds.Spec.Template.Spec.Affinity = nodeAffinity([]corev1.NodeSelectorRequirement{
			{Key: sharedProfileLabel, Operator: corev1.NodeSelectorOpIn, Values: []string{"special"}},
		})
	} else {
		ds.Spec.Template.Spec.Affinity = nodeAffinity([]corev1.NodeSelectorRequirement{
			{Key: sharedProfileLabel, Operator: corev1.NodeSelectorOpDoesNotExist},
		})
	}
	return ds
}

func (f *sharedPrePullFixture) reconcileDefault(t *testing.T, image string) time.Duration {
	t.Helper()
	res, err := f.r.createOrUpdateDaemonset(context.Background(), f.defaultDDAI, sharedDaemonSet("dda-foo-agent", image, false), f.defaultSt, updateDSStatusV2WithAgent)
	require.NoError(t, err)
	return res.RequeueAfter
}

func (f *sharedPrePullFixture) reconcileProfile(t *testing.T, image string) time.Duration {
	t.Helper()
	res, err := f.r.createOrUpdateDaemonset(context.Background(), f.profDDAI, sharedDaemonSet("special-agent", image, true), f.profSt, updateDSStatusV2WithAgent)
	require.NoError(t, err)
	return res.RequeueAfter
}

func (f *sharedPrePullFixture) image(t *testing.T, dsName string) string {
	t.Helper()
	return getDaemonSet(t, f.r, sharedDaemonSet(dsName, "", false)).Spec.Template.Spec.Containers[0].Image
}

func (f *sharedPrePullFixture) setRollout(t *testing.T, dsName string, updated, desired int32) {
	t.Helper()
	ds := getDaemonSet(t, f.r, sharedDaemonSet(dsName, "", false))
	ds.Status.ObservedGeneration = ds.Generation
	ds.Status.DesiredNumberScheduled = desired
	ds.Status.UpdatedNumberScheduled = updated
	require.NoError(t, f.r.client.Status().Update(context.Background(), ds))
}

func ownerNames(ic unstructured.Unstructured) []string {
	var names []string
	for _, ref := range ic.GetOwnerReferences() {
		names = append(names, ref.Name)
	}
	slices.Sort(names)
	return names
}

func TestPrePull_SharedImageCacheAcrossDDAIs(t *testing.T) {
	f := newSharedPrePullFixture(t)
	f.reconcileDefault(t, prePullOldImage)
	f.reconcileProfile(t, prePullOldImage)

	// The profile DDAI gets the new version first and creates the ImageCache, targeting
	// the nodes the DatadogAgent's node Agent can run on: every Linux node.
	assert.Equal(t, prePullPollPeriod, f.reconcileProfile(t, prePullNewImage))
	caches := listImageCaches(t, f.r)
	require.Len(t, caches, 1)
	assert.Equal(t, imageCacheName("dda-foo", []string{prePullNewImage}), caches[0].GetName())
	assert.Equal(t, "dda-foo", caches[0].GetLabels()[prePullForLabelKey])
	cacheSpec, _, _ := unstructured.NestedSlice(caches[0].Object, "spec", "cacheSpec")
	assert.Equal(t, []any{map[string]any{
		"images":       []any{prePullNewImage},
		"nodeSelector": map[string]any{"kubernetes.io/os": "linux"},
	}}, cacheSpec)
	assert.Equal(t, []string{"dda-foo-special"}, ownerNames(caches[0]))

	// The default DDAI attaches to it instead of creating its own.
	assert.Equal(t, prePullPollPeriod, f.reconcileDefault(t, prePullNewImage))
	caches = listImageCaches(t, f.r)
	require.Len(t, caches, 1, "one ImageCache shared by both DDAIs")
	assert.Equal(t, []string{"dda-foo", "dda-foo-special"}, ownerNames(caches[0]))
	for _, ref := range caches[0].GetOwnerReferences() {
		assert.False(t, ptr.Deref(ref.Controller, false), "shared: no controller owner")
	}

	// Both are released by the same ImageCache.
	setImageCacheStatus(t, f.r, caches[0].GetName(), imageCacheStatusSucceeded)
	assert.Zero(t, f.reconcileDefault(t, prePullNewImage))
	assert.Zero(t, f.reconcileProfile(t, prePullNewImage))
	assert.Equal(t, prePullNewImage, f.image(t, "dda-foo-agent"))
	assert.Equal(t, prePullNewImage, f.image(t, "special-agent"))

	// The default rollout completes first: it detaches, the profile keeps the cache.
	f.setRollout(t, "dda-foo-agent", 3, 3)
	f.setRollout(t, "special-agent", 1, 2)
	f.reconcileDefault(t, prePullNewImage)
	f.reconcileProfile(t, prePullNewImage)
	caches = listImageCaches(t, f.r)
	require.Len(t, caches, 1)
	assert.Equal(t, []string{"dda-foo-special"}, ownerNames(caches[0]))
	assert.Equal(t, prePullReasonRolloutComplete, prePullCondition(f.defaultSt).Reason)
	assert.Equal(t, prePullReasonSucceeded, prePullCondition(f.profSt).Reason)

	// The last owner detaches: the ImageCache is deleted.
	f.setRollout(t, "special-agent", 2, 2)
	f.reconcileProfile(t, prePullNewImage)
	assert.Empty(t, listImageCaches(t, f.r))
	assert.Equal(t, prePullReasonRolloutComplete, prePullCondition(f.profSt).Reason)
}

func TestPrePull_SharedImageCacheTargetsDatadogAgentNodes(t *testing.T) {
	f := newSharedPrePullFixture(t)
	// Only the profile DaemonSet exists: the ImageCache still targets the DatadogAgent's
	// nodes, not only the profile's, so the default DaemonSet can share it later.
	f.reconcileProfile(t, prePullOldImage)
	f.reconcileProfile(t, prePullNewImage)
	caches := listImageCaches(t, f.r)
	require.Len(t, caches, 1)
	cacheSpec, _, _ := unstructured.NestedSlice(caches[0].Object, "spec", "cacheSpec")
	assert.Equal(t, []any{map[string]any{
		"images":       []any{prePullNewImage},
		"nodeSelector": map[string]any{"kubernetes.io/os": "linux"},
	}}, cacheSpec)
}

func TestPrePull_ImageCacheFallsBackToDaemonSetNodes(t *testing.T) {
	r := newPrePullTestReconciler(true)
	// Labelled with a DatadogAgent that cannot be read: the DaemonSet's own rules are used.
	ddai := &v1alpha1.DatadogAgentInternal{ObjectMeta: metav1.ObjectMeta{
		Name: "dda-foo-special", Namespace: "ns-1",
		Labels: map[string]string{apicommon.DatadogAgentNameLabelKey: "dda-missing"},
	}}
	status := &v1alpha1.DatadogAgentInternalStatus{}
	for _, image := range []string{prePullOldImage, prePullNewImage} {
		_, err := r.createOrUpdateDaemonset(context.Background(), ddai, sharedDaemonSet("special-agent", image, true), status, updateDSStatusV2WithAgent)
		require.NoError(t, err)
	}
	caches := listImageCaches(t, r)
	require.Len(t, caches, 1)
	cacheSpec, _, _ := unstructured.NestedSlice(caches[0].Object, "spec", "cacheSpec")
	assert.Equal(t, []any{map[string]any{
		"images":       []any{prePullNewImage},
		"nodeSelector": map[string]any{"kubernetes.io/os": "linux", sharedProfileLabel: "special"},
	}}, cacheSpec)
}

func TestPrePull_SharedImageCacheOnlyDetachesItself(t *testing.T) {
	f := newSharedPrePullFixture(t)
	const newerImage = "registry.datadoghq.com/agent:7.72.0"
	f.reconcileDefault(t, prePullOldImage)
	f.reconcileProfile(t, prePullOldImage)
	f.reconcileDefault(t, prePullNewImage)
	f.reconcileProfile(t, prePullNewImage)
	require.Len(t, listImageCaches(t, f.r), 1)

	// The default DDAI moves on to a newer version mid pull: it detaches from the shared
	// cache, which the profile DDAI still waits on, and creates the newer one.
	assert.Equal(t, prePullPollPeriod, f.reconcileDefault(t, newerImage))
	byName := map[string][]string{}
	for _, ic := range listImageCaches(t, f.r) {
		byName[ic.GetName()] = ownerNames(ic)
	}
	assert.Equal(t, map[string][]string{
		imageCacheName("dda-foo", []string{prePullNewImage}): {"dda-foo-special"},
		imageCacheName("dda-foo", []string{newerImage}):      {"dda-foo"},
	}, byName)

	// The profile DDAI goes back to the running version: it was the last owner.
	assert.Zero(t, f.reconcileProfile(t, prePullOldImage))
	caches := listImageCaches(t, f.r)
	require.Len(t, caches, 1)
	assert.Equal(t, imageCacheName("dda-foo", []string{newerImage}), caches[0].GetName())
}

func TestPruneNodeSelectors(t *testing.T) {
	linux := map[string]string{"kubernetes.io/os": "linux"}
	profile := map[string]string{"kubernetes.io/os": "linux", "p": "special"}
	assert.Equal(t, []map[string]string{linux}, pruneNodeSelectors([]map[string]string{profile, linux}), "a broader selector covers a narrower one")
	assert.Equal(t, []map[string]string{{}}, pruneNodeSelectors([]map[string]string{profile, {}}), "every node covers everything")
	assert.Equal(t, []map[string]string{{"pool": "a"}, {"pool": "b"}}, pruneNodeSelectors([]map[string]string{{"pool": "b"}, {"pool": "a"}, {"pool": "b"}}))
}
