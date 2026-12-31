// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	controllercommon "github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/pkg/constants"
	plugincommon "github.com/DataDog/datadog-operator/pkg/plugin/common"
)

const podTemplateGenerationLabel = "pod-template-generation"

func TestGetDDAIs(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))

	matchingDDAI := &v1alpha1.DatadogAgentInternal{ObjectMeta: metav1.ObjectMeta{
		Name:      "agent",
		Namespace: "test-namespace",
		Labels:    map[string]string{apicommon.DatadogAgentNameLabelKey: "agent"},
	}}
	matchingProfileDDAI := &v1alpha1.DatadogAgentInternal{ObjectMeta: metav1.ObjectMeta{
		Name:      "agent-profile-a",
		Namespace: "test-namespace",
		Labels:    map[string]string{apicommon.DatadogAgentNameLabelKey: "agent"},
	}}
	otherDDAI := &v1alpha1.DatadogAgentInternal{ObjectMeta: metav1.ObjectMeta{
		Name:      "other-agent",
		Namespace: "test-namespace",
		Labels:    map[string]string{apicommon.DatadogAgentNameLabelKey: "other"},
	}}
	otherNamespaceDDAI := &v1alpha1.DatadogAgentInternal{ObjectMeta: metav1.ObjectMeta{
		Name:      "agent",
		Namespace: "other-namespace",
		Labels:    map[string]string{apicommon.DatadogAgentNameLabelKey: "agent"},
	}}

	o := &Options{
		Options: plugincommon.Options{
			Client: fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(matchingDDAI, matchingProfileDDAI, otherDDAI, otherNamespaceDDAI).
				Build(),
			UserNamespace: "test-namespace",
		},
		datadogAgentName: "agent",
	}

	ddais, err := o.getDDAIs(context.Background())
	require.NoError(t, err)
	require.Len(t, ddais, 2)
	assert.ElementsMatch(t, []string{matchingDDAI.Name, matchingProfileDDAI.Name}, []string{ddais[0].Name, ddais[1].Name})
}

func TestIsReconcileError(t *testing.T) {
	tests := []struct {
		name       string
		conditions []metav1.Condition
		wantError  string
	}{
		{
			name: "DDAI error propagated to DDA",
			conditions: []metav1.Condition{{
				Type:    controllercommon.DatadogAgentInternalReconcileErrorConditionType,
				Status:  metav1.ConditionTrue,
				Message: "agent: forbidden",
			}},
			wantError: "datadogAgentInternal reconciliation error message: agent: forbidden",
		},
		{
			name: "DDAI direct reconcile error",
			conditions: []metav1.Condition{{
				Type:    controllercommon.DatadogAgentReconcileErrorConditionType,
				Status:  metav1.ConditionTrue,
				Message: "forbidden",
			}},
			wantError: "datadogAgent reconciliation error message: forbidden",
		},
		{
			name: "resolved DDAI reconcile error",
			conditions: []metav1.Condition{{
				Type:    controllercommon.DatadogAgentReconcileErrorConditionType,
				Status:  metav1.ConditionFalse,
				Message: "reconcile ok",
			}},
		},
		{
			name: "agent component error",
			conditions: []metav1.Condition{{
				Type:    controllercommon.AgentReconcileConditionType,
				Status:  metav1.ConditionFalse,
				Message: "daemonset failed",
			}},
			wantError: "agent reconciliation error message: daemonset failed",
		},
		{
			name: "cluster agent component error",
			conditions: []metav1.Condition{{
				Type:    controllercommon.ClusterAgentReconcileConditionType,
				Status:  metav1.ConditionFalse,
				Message: "deployment failed",
			}},
			wantError: "cluster Agent reconciliation error message: deployment failed",
		},
		{
			name: "cluster checks runner component error",
			conditions: []metav1.Condition{{
				Type:    controllercommon.ClusterChecksRunnerReconcileConditionType,
				Status:  metav1.ConditionFalse,
				Message: "deployment failed",
			}},
			wantError: "cluster Check Runner reconciliation error message: deployment failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := isReconcileError(tt.conditions)
			if tt.wantError == "" {
				assert.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.wantError)
		})
	}
}

func testNode(name string, ready corev1.ConditionStatus) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{
			Type:   corev1.NodeReady,
			Status: ready,
		}}},
	}
}

// testAgentDaemonSet returns an Agent DaemonSet with a status that matches its spec.
func testAgentDaemonSet(name, ddaName, generation string) appsv1.DaemonSet {
	return appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Generation:  2,
			Namespace:   "test-namespace",
			UID:         types.UID(name + "-uid"),
			Annotations: map[string]string{appsv1.DeprecatedTemplateGeneration: generation},
			Labels: map[string]string{
				apicommon.AgentDeploymentNameLabelKey:      ddaName,
				apicommon.AgentDeploymentComponentLabelKey: constants.DefaultAgentResourceSuffix,
			},
		},
		Status: appsv1.DaemonSetStatus{ObservedGeneration: 2},
	}
}

// testAgentPod returns a pod of the DaemonSet. The revision hash is "hash-<generation>".
func testAgentPod(name string, ds *appsv1.DaemonSet, generation, nodeName string) corev1.Pod {
	isController := true
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ds.Namespace,
			Labels: map[string]string{
				apicommon.AgentDeploymentNameLabelKey:      ds.Labels[apicommon.AgentDeploymentNameLabelKey],
				apicommon.AgentDeploymentComponentLabelKey: ds.Labels[apicommon.AgentDeploymentComponentLabelKey],
				podTemplateGenerationLabel:                 generation,
				appsv1.DefaultDaemonSetUniqueLabelKey:      "hash-" + generation,
			},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "DaemonSet",
				Name:       ds.Name,
				UID:        ds.UID,
				Controller: &isController,
			}},
		},
		Spec:   corev1.PodSpec{NodeName: nodeName},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func deleting(pod corev1.Pod, phase corev1.PodPhase) corev1.Pod {
	now := metav1.Now()
	pod.DeletionTimestamp = &now
	pod.Finalizers = []string{"test"}
	pod.Status.Phase = phase
	return pod
}

func testOptions(t *testing.T, objects ...client.Object) *Options {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, appsv1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, v2alpha1.AddToScheme(scheme))

	o := &Options{
		IOStreams: genericclioptions.IOStreams{Out: &bytes.Buffer{}},
		Options: plugincommon.Options{
			Client: fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(objects...).
				Build(),
			UserNamespace: "test-namespace",
		},
		datadogAgentName:   "agent",
		agentCompletionPct: 0.95,
		agentCompletionMin: 0,
		skipNotReadyNodes:  true,
		maxSkippedPct:      10,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var list client.ObjectList
		var opts []client.ListOption
		switch {
		case r.URL.Path == "/api/v1/nodes":
			list = &corev1.NodeList{}
		case strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/") && strings.HasSuffix(r.URL.Path, "/pods"):
			ns := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"), "/pods")
			list = &corev1.PodList{}
			opts = append(opts, client.InNamespace(ns))
			if rawSel := r.URL.Query().Get("labelSelector"); rawSel != "" {
				sel, err := labels.Parse(rawSel)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				opts = append(opts, client.MatchingLabelsSelector{Selector: sel})
			}
		default:
			http.NotFound(w, r)
			return
		}
		if err := o.Client.List(r.Context(), list, opts...); err != nil {
			var statusErr apierrors.APIStatus
			if errors.As(err, &statusErr) {
				s := statusErr.Status()
				w.WriteHeader(int(s.Code))
				_ = json.NewEncoder(w).Encode(&s)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(list)
	}))
	t.Cleanup(srv.Close)

	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	require.NoError(t, err)
	o.Clientset = clientset
	return o
}

func testPodSummaries(pods []corev1.Pod) []podSummary {
	summaries := make([]podSummary, 0, len(pods))
	for i := range pods {
		pod := &pods[i]
		var uid types.UID
		if owner := metav1.GetControllerOf(pod); owner != nil {
			uid = owner.UID
		}
		summaries = append(summaries, podSummary{
			ownerUID:           uid,
			nodeName:           pod.Spec.NodeName,
			deleting:           pod.DeletionTimestamp != nil,
			phase:              pod.Status.Phase,
			templateGeneration: pod.Labels[podTemplateGenerationLabel],
			revisionHash:       pod.Labels[appsv1.DefaultDaemonSetUniqueLabelKey],
		})
	}
	return summaries
}

func testNotReadyNodes(nodes []corev1.Node) map[string]bool {
	notReady := map[string]bool{}
	for i := range nodes {
		ready := false
		for _, cond := range nodes[i].Status.Conditions {
			if cond.Type == corev1.NodeReady {
				ready = cond.Status == corev1.ConditionTrue
				break
			}
		}
		if !ready {
			notReady[nodes[i].Name] = true
		}
	}
	return notReady
}

func TestComputeNotReadyNodeDiscount(t *testing.T) {
	defaultDS := testAgentDaemonSet("agent-agent", "agent", "5")
	profileDS := testAgentDaemonSet("profile-agent", "agent", "3")
	// No pod on generation 5 yet, so the current revision hash is unknown.
	newDS := testAgentDaemonSet("new-agent", "agent", "5")
	// Not listed: its pods are ignored.
	otherDS := testAgentDaemonSet("other-agent", "other", "5")

	// Generation changed, but the revision hash is the current one (template revert).
	revertedPod := testAgentPod("reverted", &defaultDS, "3", "node-reverted")
	revertedPod.Labels[appsv1.DefaultDaemonSetUniqueLabelKey] = "hash-5"

	nodes := []corev1.Node{
		testNode("node-ready", corev1.ConditionTrue),
		testNode("node-not-ready", corev1.ConditionFalse),
		testNode("node-unknown", corev1.ConditionUnknown),
		{ObjectMeta: metav1.ObjectMeta{Name: "node-no-condition"}},
		testNode("node-two-pods", corev1.ConditionUnknown),
		testNode("node-reverted", corev1.ConditionUnknown),
		testNode("node-terminal", corev1.ConditionUnknown),
	}
	pods := []corev1.Pod{
		// Pods on the current generation, so that the current revision hashes are known.
		testAgentPod("updated-ready", &defaultDS, "5", "node-ready"),
		testAgentPod("profile-updated-ready", &profileDS, "3", "node-ready"),
		testAgentPod("other-updated-ready", &otherDS, "5", "node-ready"),

		// Skipped.
		testAgentPod("outdated-not-ready", &defaultDS, "4", "node-not-ready"),
		deleting(testAgentPod("outdated-stuck-terminating", &defaultDS, "4", "node-unknown"), corev1.PodRunning),
		testAgentPod("outdated-no-condition", &defaultDS, "4", "node-no-condition"),
		testAgentPod("profile-outdated-unknown", &profileDS, "2", "node-unknown"),

		// Not skipped.
		testAgentPod("outdated-ready", &defaultDS, "4", "node-ready"),
		testAgentPod("outdated-two-pods", &defaultDS, "4", "node-two-pods"),
		testAgentPod("updated-two-pods", &defaultDS, "5", "node-two-pods"),
		revertedPod,
		deleting(testAgentPod("outdated-terminal-deleted", &defaultDS, "4", "node-terminal"), corev1.PodFailed),
		testAgentPod("outdated-deleted-node", &defaultDS, "4", "node-deleted"),
		testAgentPod("new-outdated-unknown", &newDS, "4", "node-unknown"),
		testAgentPod("other-outdated-unknown", &otherDS, "4", "node-unknown"),
	}
	daemonSets := []appsv1.DaemonSet{defaultDS, profileDS, newDS}

	// Skipped: agent-agent on node-no-condition, node-not-ready and node-unknown, and profile-agent on
	// node-unknown.
	podSummaries := testPodSummaries(pods)
	notReadyNodes := testNotReadyNodes(nodes)
	skipped, err := computeNotReadyNodeDiscount(daemonSets, podSummaries, notReadyNodes, 1, 100)
	require.NoError(t, err)
	assert.Equal(t, 4, skipped)

	// Misscheduled nodes reduce the discount of their DaemonSet, never below 0: 3 from agent-agent.
	daemonSets[1].Status.NumberMisscheduled = 5
	skipped, err = computeNotReadyNodeDiscount(daemonSets, podSummaries, notReadyNodes, 1, 100)
	require.NoError(t, err)
	assert.Equal(t, 3, skipped)
	daemonSets[1].Status.NumberMisscheduled = 0

	_, err = computeNotReadyNodeDiscount(daemonSets, podSummaries, notReadyNodes, 5, 100)
	require.ErrorIs(t, err, errNoDiscount, "below minSkipped")
	_, err = computeNotReadyNodeDiscount(daemonSets, podSummaries, notReadyNodes, 1, 3)
	require.ErrorIs(t, err, errNoDiscount, "above maxSkipped")
}

// deadNodes returns an Agent DaemonSet on 40 nodes, 37 of them up to date, with one up-to-date pod,
// and 3 not-Ready nodes with an out-of-date pod.
func deadNodes(dsStatus func(*appsv1.DaemonSetStatus)) []client.Object {
	ds := testAgentDaemonSet("agent-agent", "agent", "5")
	ds.Status.CurrentNumberScheduled, ds.Status.UpdatedNumberScheduled = 40, 37
	if dsStatus != nil {
		dsStatus(&ds.Status)
	}
	readyNode, updatedPod := testNode("node-ready", corev1.ConditionTrue), testAgentPod("updated", &ds, "5", "node-ready")
	objects := make([]client.Object, 0, 9)
	objects = append(objects, &ds, &readyNode, &updatedPod)
	for _, name := range []string{"dead-1", "dead-2", "dead-3"} {
		node, pod := testNode(name, corev1.ConditionUnknown), testAgentPod(name, &ds, "4", name)
		objects = append(objects, &node, &pod)
	}
	return objects
}

func TestGetNotReadyNodeDiscount(t *testing.T) {
	// The DaemonSets of another DatadogAgent and of another component are not counted: their status
	// would stop the discount.
	otherDDADS := testAgentDaemonSet("other-agent", "other", "5")
	otherComponentDS := testAgentDaemonSet("agent-cluster-checks", "agent", "5")
	otherComponentDS.Labels[apicommon.AgentDeploymentComponentLabelKey] = "cluster-checks-runner"
	otherDDADS.Status.ObservedGeneration, otherComponentDS.Status.ObservedGeneration = 1, 1

	o := testOptions(t, append(deadNodes(nil), &otherDDADS, &otherComponentDS)...)
	current, upToDate, skipped, err := o.getNotReadyNodeDiscount(context.Background(), &v2alpha1.DaemonSetStatus{Current: 40, UpToDate: 37})
	require.NoError(t, err)
	assert.Equal(t, 40, current)
	assert.Equal(t, 37, upToDate)
	assert.Equal(t, 3, skipped)
}

func TestIsAgentDoneSkippingNotReadyNodesNoAPICall(t *testing.T) {
	var lists int
	o := testOptions(t, deadNodes(nil)...)
	o.Client = interceptor.NewClient(o.Client.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			lists++
			return c.List(ctx, list, opts...)
		},
	})

	// Even with 10% of the nodes skipped, 20/36 is below the threshold.
	assert.False(t, o.isAgentDoneSkippingNotReadyNodes(context.Background(), &v2alpha1.DaemonSetStatus{Current: 40, UpToDate: 20}))
	assert.Equal(t, 0, lists)
	assert.Contains(t, o.Out.(*bytes.Buffer).String(), "[Agent] not skipping not-Ready nodes: 20/40 nodes up to date")
}

func TestIsAgentDoneSkippingNotReadyNodesAPIError(t *testing.T) {
	var listedPods bool
	o := testOptions(t, deadNodes(nil)...)
	o.Client = interceptor.NewClient(o.Client.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			switch list.(type) {
			case *corev1.NodeList:
				return apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "", nil)
			case *corev1.PodList:
				listedPods = true
			}
			return c.List(ctx, list, opts...)
		},
	})

	// 37/40 passes if the 3 dead nodes are skipped, but the node List fails: plain threshold.
	assert.False(t, o.isAgentDoneSkippingNotReadyNodes(context.Background(), &v2alpha1.DaemonSetStatus{Current: 40, UpToDate: 37}))
	assert.False(t, listedPods, "pods should not be listed after node list fails")
	assert.Contains(t, o.Out.(*bytes.Buffer).String(), "unable to count not-Ready nodes, not skipping any")
}

func TestRunSkipsNotReadyNodes(t *testing.T) {
	dda := &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "test-namespace"},
		Status: v2alpha1.DatadogAgentStatus{
			Agent: &v2alpha1.DaemonSetStatus{Current: 40, UpToDate: 37},
		},
	}

	tests := []struct {
		name     string
		skip     bool
		dsStatus func(*appsv1.DaemonSetStatus)
		wantPass bool
	}{
		{name: "disabled", skip: false, wantPass: false},
		{name: "enabled", skip: true, wantPass: true},
		// A new rollout started and the DatadogAgent status still shows the previous one.
		{name: "DaemonSet status behind its spec", skip: true, dsStatus: func(s *appsv1.DaemonSetStatus) { s.ObservedGeneration = 1 }, wantPass: false},
		{name: "live DaemonSet status behind the DatadogAgent status", skip: true, dsStatus: func(s *appsv1.DaemonSetStatus) { s.UpdatedNumberScheduled = 10 }, wantPass: false},
		// For example, a not-Ready node with a taint that the Agent does not tolerate: it is not in Current.
		// For example, a dead node that a DatadogAgentProfile change moved to another DaemonSet: it
		// is not in Current. 2 of the 3 nodes are still skipped: 37/38 passes.
		{name: "misscheduled node reduces the discount", skip: true, dsStatus: func(s *appsv1.DaemonSetStatus) { s.NumberMisscheduled = 1 }, wantPass: true},
		{name: "misscheduled nodes cancel the discount", skip: true, dsStatus: func(s *appsv1.DaemonSetStatus) { s.NumberMisscheduled = 3 }, wantPass: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := testOptions(t, append(deadNodes(tt.dsStatus), dda)...)
			o.skipNotReadyNodes = tt.skip
			o.checkPeriod = 10 * time.Millisecond
			o.checkTimeout = 100 * time.Millisecond

			err := o.Run()
			if tt.wantPass {
				assert.NoError(t, err, "the 3 not-Ready nodes are skipped")
			} else {
				assert.True(t, wait.Interrupted(err), "the check times out: %v", err)
			}
		})
	}
}

func TestNewOptionsSkipSettings(t *testing.T) {
	tests := []struct {
		env            map[string]string
		wantSkip       bool
		wantMaxSkipPct float64
	}{
		{env: map[string]string{}, wantSkip: false, wantMaxSkipPct: 10},
		{env: map[string]string{"AGENT_SKIP_NOT_READY_NODES": "true", "AGENT_SKIP_NOT_READY_MAX_PCT": "15"}, wantSkip: true, wantMaxSkipPct: 15},
		{env: map[string]string{"AGENT_SKIP_NOT_READY_NODES": "yes", "AGENT_SKIP_NOT_READY_MAX_PCT": "101"}, wantSkip: false, wantMaxSkipPct: 10},
		{env: map[string]string{"AGENT_SKIP_NOT_READY_MAX_PCT": "-1"}, wantSkip: false, wantMaxSkipPct: 10},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.env), func(t *testing.T) {
			for key, val := range tt.env {
				t.Setenv(key, val)
			}
			o := NewOptions(genericclioptions.IOStreams{})
			assert.Equal(t, tt.wantSkip, o.skipNotReadyNodes)
			assert.InDelta(t, tt.wantMaxSkipPct, o.maxSkippedPct, 1e-9)
		})
	}
}

func TestStreamListItems(t *testing.T) {
	t.Run("empty items with surrounding fields", func(t *testing.T) {
		raw := `{"kind":"PodList","apiVersion":"v1","metadata":{"resourceVersion":"123"},"items":[],"extra":{"nested":[1,2,3]}}`
		var count int
		err := streamListItems(strings.NewReader(raw), func(_ *streamPod) error {
			count++
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, 0, count)
	})

	t.Run("null items", func(t *testing.T) {
		raw := `{"kind":"PodList","apiVersion":"v1","items":null}`
		var count int
		err := streamListItems(strings.NewReader(raw), func(_ *streamPod) error {
			count++
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, 0, count)
	})

	t.Run("items decoded without bleeding fields across elements", func(t *testing.T) {
		raw := `{
			"metadata": {"resourceVersion": "42"},
			"items": [
				{
					"metadata": {
						"deletionTimestamp": "2026-12-21T00:00:00Z",
						"labels": {"pod-template-generation": "5", "controller-revision-hash": "hash-5", "ignored": "val"},
						"ownerReferences": [{"uid": "uid-1", "controller": true}]
					},
					"spec": {"nodeName": "node-1", "containers": [{"name": "agent"}]},
					"status": {"phase": "Running"}
				},
				{
					"metadata": {
						"labels": {"other": "x"}
					},
					"spec": {"nodeName": "node-2"},
					"status": {"phase": "Pending"}
				}
			],
			"trailing": "ok"
		}`
		var got []streamPod
		err := streamListItems(strings.NewReader(raw), func(p *streamPod) error {
			got = append(got, *p)
			return nil
		})
		require.NoError(t, err)
		require.Len(t, got, 2)

		assert.NotNil(t, got[0].Metadata.DeletionTimestamp)
		assert.Equal(t, "5", got[0].Metadata.Labels.TemplateGeneration)
		assert.Equal(t, "hash-5", got[0].Metadata.Labels.RevisionHash)
		assert.Equal(t, types.UID("uid-1"), controllerUID(&got[0]))
		assert.Equal(t, "node-1", got[0].Spec.NodeName)
		assert.Equal(t, corev1.PodRunning, got[0].Status.Phase)

		assert.Nil(t, got[1].Metadata.DeletionTimestamp)
		assert.Empty(t, got[1].Metadata.Labels.TemplateGeneration)
		assert.Empty(t, got[1].Metadata.Labels.RevisionHash)
		assert.Empty(t, controllerUID(&got[1]))
		assert.Equal(t, "node-2", got[1].Spec.NodeName)
		assert.Equal(t, corev1.PodPending, got[1].Status.Phase)
	})

	t.Run("missing items field", func(t *testing.T) {
		err := streamListItems(strings.NewReader(`{"kind":"PodList"}`), func(_ *streamPod) error { return nil })
		require.ErrorContains(t, err, `missing "items"`)
	})

	t.Run("invalid top-level token", func(t *testing.T) {
		err := streamListItems(strings.NewReader(`[]`), func(_ *streamPod) error { return nil })
		require.ErrorContains(t, err, "expected list object start")
	})

	t.Run("invalid items token", func(t *testing.T) {
		err := streamListItems(strings.NewReader(`{"items":{}}`), func(_ *streamPod) error { return nil })
		require.ErrorContains(t, err, "expected items array start")
	})

	t.Run("malformed item JSON", func(t *testing.T) {
		err := streamListItems(strings.NewReader(`{"items":[{bad}]}`), func(_ *streamPod) error { return nil })
		require.ErrorContains(t, err, "decoding list item")
	})

	t.Run("visit error stops iteration", func(t *testing.T) {
		stopErr := errors.New("stop")
		raw := `{"items":[{"metadata":{"name":"n1"}},{"metadata":{"name":"n2"}}]}`
		var count int
		err := streamListItems(strings.NewReader(raw), func(_ *streamNode) error {
			count++
			return stopErr
		})
		require.ErrorIs(t, err, stopErr)
		assert.Equal(t, 1, count)
	})
}

func TestStreamRequestsAndStatusError(t *testing.T) {
	var seen []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"ready"},"status":{"conditions":[{"type":"Ready","status":"True"}]}},{"metadata":{"name":"down"},"status":{"conditions":[{"type":"Ready","status":"False"}]}}]}`))
		case "/api/v1/namespaces/test-namespace/pods":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"ownerReferences":[{"uid":"ds-1","controller":true}],"labels":{"pod-template-generation":"4","controller-revision-hash":"hash-4"}},"spec":{"nodeName":"down"},"status":{"phase":"Running"}},{"metadata":{"ownerReferences":[{"uid":"ds-1","controller":true}],"deletionTimestamp":"2026-12-21T00:00:00Z"},"spec":{"nodeName":"down"},"status":{"phase":"Failed"}},{"metadata":{"ownerReferences":[{"uid":"ds-1","controller":false}]},"spec":{"nodeName":"down"},"status":{"phase":"Running"}}]}`))
		default:
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(&metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Message:  "forbidden",
				Reason:   metav1.StatusReasonForbidden,
				Code:     http.StatusForbidden,
			})
		}
	}))
	t.Cleanup(srv.Close)

	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	require.NoError(t, err)
	o := &Options{
		Options: plugincommon.Options{
			Clientset:     clientset,
			UserNamespace: "test-namespace",
		},
		datadogAgentName: "agent",
	}

	notReady, err := o.getNotReadyNodes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"down": true}, notReady)

	pods, err := o.getAgentPods(context.Background())
	require.NoError(t, err)
	require.Len(t, pods, 1)
	assert.Equal(t, podSummary{
		ownerUID:           "ds-1",
		nodeName:           "down",
		phase:              corev1.PodRunning,
		templateGeneration: "4",
		revisionHash:       "hash-4",
	}, pods[0])

	require.Len(t, seen, 2)
	assert.Equal(t, "/api/v1/nodes", seen[0].URL.Path)
	assert.Equal(t, "0", seen[0].URL.Query().Get("resourceVersion"))
	assert.Equal(t, "application/json", seen[0].Header.Get("Accept"))

	assert.Equal(t, "/api/v1/namespaces/test-namespace/pods", seen[1].URL.Path)
	assert.Equal(t, "0", seen[1].URL.Query().Get("resourceVersion"))
	assert.Equal(t, labels.SelectorFromSet(labels.Set(o.agentLabels())).String(), seen[1].URL.Query().Get("labelSelector"))
	assert.Equal(t, "application/json", seen[1].Header.Get("Accept"))

	// Non-200 HTTP response surfaces as an API error.
	o.UserNamespace = "forbidden-ns"
	_, err = o.getAgentPods(context.Background())
	require.Error(t, err)
	assert.True(t, apierrors.IsForbidden(err), "expected Forbidden error, got %v", err)
}
