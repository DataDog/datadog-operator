// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package flare

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

var operatorSelector = map[string]string{"app.kubernetes.io/name": "datadog-operator"}

func operatorDeploy() *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "datadog-operator", Namespace: "datadog"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: operatorSelector}},
	}
}

func operatorReplicaSet() *appsv1.ReplicaSet {
	selector := map[string]string{"pod-template-hash": "abc"}
	for k, v := range operatorSelector {
		selector[k] = v
	}
	return &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{Name: "datadog-operator-abc", Namespace: "datadog", OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "datadog-operator"}}},
		Spec:       appsv1.ReplicaSetSpec{Selector: &metav1.LabelSelector{MatchLabels: selector}},
	}
}

// operatorPodInZone returns an Operator pod with per-pod labels (its zone),
// which a selector built from another pod's labels wouldn't match.
func operatorPodInZone(name, zone string, restarts int32) *corev1.Pod {
	labels := map[string]string{"pod-template-hash": "abc", "topology.kubernetes.io/zone": zone}
	for k, v := range operatorSelector {
		labels[k] = v
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "datadog", Labels: labels, OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "datadog-operator-abc"}}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: containerOf(name)}}},
		Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: containerOf(name), RestartCount: restarts}}},
	}
}

// containerOf returns a container name unique to the pod, so that log
// requests, which don't carry the pod name in the fake clientset, can be told
// apart.
func containerOf(pod string) string {
	return "manager-" + pod[strings.LastIndex(pod, "-")+1:]
}

// logFile returns the path of a pod's container log in the flare.
func logFile(pod, suffix string) string {
	return "operator/logs/" + pod + "/" + containerOf(pod) + suffix
}

// logRequest is a pod log request served by the fake clientset.
type logRequest struct {
	container string
	opts      corev1.PodLogOptions
}

// fakePodLogs serves a log of n lines to every pod, like fakeLog, and records
// which container each request was for.
func fakePodLogs(t *testing.T, env Env, n int, requests *[]logRequest) {
	t.Helper()
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i)
	}
	env.Clientset.(*kubefake.Clientset).PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "log" {
			return false, nil, nil
		}
		opts := *action.(k8stesting.GenericAction).GetValue().(*corev1.PodLogOptions)
		*requests = append(*requests, logRequest{container: opts.Container, opts: opts})
		served := lines
		if opts.TailLines != nil && int(*opts.TailLines) < len(lines) {
			served = lines[len(lines)-int(*opts.TailLines):]
		}
		return true, &runtime.Unknown{Raw: []byte(strings.Join(served, "\n") + "\n")}, nil
	})
}

func runOperatorLogs(t *testing.T, env Env, leader *corev1.Pod) (map[string]string, *Manifest, []OperatorPodSummary) {
	t.Helper()
	env.OperatorPod = leader
	files, manifest := runCollectors(t, env, Collector{Name: "operator/logs", Collect: func(ctx context.Context, c *Collection) error {
		return CollectOperatorPodLogs(ctx, c, OperatorPodsForFlare(ctx, c, c.Env.OperatorPod))
	}})
	var summaries []OperatorPodSummary
	require.NoError(t, yaml.Unmarshal([]byte(files["operator/pods.yaml"]), &summaries))
	return files, manifest, summaries
}

func requestsFor(requests []logRequest, pod string) []corev1.PodLogOptions {
	var opts []corev1.PodLogOptions
	for _, r := range requests {
		if r.container == containerOf(pod) {
			opts = append(opts, r.opts)
		}
	}
	return opts
}

func TestOperatorReplicasInOtherZones(t *testing.T) {
	leader := operatorPodInZone("datadog-operator-abc-1", "us-east-1a", 0)
	replica := operatorPodInZone("datadog-operator-abc-2", "us-east-1b", 2)
	env := testEnv(t, operatorDeploy(), operatorReplicaSet(), leader, replica)
	var requests []logRequest
	fakePodLogs(t, env, 20000, &requests)

	files, manifest, summaries := runOperatorLogs(t, env, leader)
	assert.Equal(t, StatusOK, manifest.Collectors[0].Status, manifest.Collectors[0].Errors)

	require.Len(t, summaries, 2)
	assert.Equal(t, leader.Name, summaries[0].Name)
	assert.Equal(t, replica.Name, summaries[1].Name)
	for _, s := range summaries {
		assert.True(t, s.LogsCollected, s.Name)
		assert.Empty(t, s.SkippedReason, s.Name)
	}

	// The leader keeps the default limits, and its truncated tail gets a head.
	leaderRequests := requestsFor(requests, leader.Name)
	require.Len(t, leaderRequests, 2)
	assert.Equal(t, DefaultLogTailLines, *leaderRequests[0].TailLines)
	assert.Equal(t, DefaultLogLimitBytes, *leaderRequests[0].LimitBytes)
	assert.Nil(t, leaderRequests[1].TailLines)
	assert.Contains(t, files, logFile(leader.Name, ".head.log"))

	// The replica in another zone is found: a 500-line tail, no head, and its
	// previous log because it restarted.
	replicaRequests := requestsFor(requests, replica.Name)
	require.Len(t, replicaRequests, 2)
	for _, opts := range replicaRequests {
		assert.Equal(t, ReplicaLogTailLines, *opts.TailLines)
	}
	assert.False(t, replicaRequests[0].Previous)
	assert.True(t, replicaRequests[1].Previous)
	assert.Equal(t, int(ReplicaLogTailLines), strings.Count(files[logFile(replica.Name, ".log")], "\n"))
	assert.Contains(t, files, logFile(replica.Name, ".previous.log"))
	assert.NotContains(t, files, logFile(replica.Name, ".head.log"))
	assert.NotContains(t, files, logFile(replica.Name, ".previous.head.log"))
}

func TestOperatorReplicasAboveMaxLeaderOnly(t *testing.T) {
	leader := operatorPodInZone("datadog-operator-abc-00", "us-east-1a", 0)
	objs := []client.Object{operatorDeploy(), operatorReplicaSet(), leader}
	for i := 1; i <= MaxOperatorReplicasWithLogs; i++ {
		objs = append(objs, operatorPodInZone(fmt.Sprintf("datadog-operator-abc-%02d", i), "us-east-1b", 0))
	}
	env := testEnv(t, objs...)
	var requests []logRequest
	fakePodLogs(t, env, 10, &requests)

	files, manifest, summaries := runOperatorLogs(t, env, leader)

	require.Len(t, summaries, MaxOperatorReplicasWithLogs+1)
	assert.True(t, summaries[0].LogsCollected)
	for _, s := range summaries[1:] {
		assert.False(t, s.LogsCollected, s.Name)
		assert.Equal(t, SkippedTooManyReplicas, s.SkippedReason, s.Name)
	}
	for _, r := range requests {
		assert.Equal(t, containerOf(leader.Name), r.container)
	}
	for name := range files {
		if strings.HasPrefix(name, "operator/logs/") {
			assert.True(t, strings.HasPrefix(name, "operator/logs/"+leader.Name+"/"), name)
		}
	}
	assert.Equal(t, StatusPartial, manifest.Collectors[0].Status)
	assert.Equal(t, []string{fmt.Sprintf("%d Operator pods found; logs collected from the leader only", MaxOperatorReplicasWithLogs+1)}, manifest.Collectors[0].Errors)
}

func TestOperatorReplicasDeploymentFallback(t *testing.T) {
	leader := operatorPodInZone("datadog-operator-abc-1", "us-east-1a", 0)
	replica := operatorPodInZone("datadog-operator-abc-2", "us-east-1b", 0)
	// No Deployment: the ReplicaSet selector is used.
	env := testEnv(t, operatorReplicaSet(), leader, replica)
	var requests []logRequest
	fakePodLogs(t, env, 10, &requests)

	_, manifest, summaries := runOperatorLogs(t, env, leader)

	require.Len(t, summaries, 2)
	assert.True(t, summaries[1].LogsCollected)
	assert.NotEmpty(t, requestsFor(requests, replica.Name))
	assert.Equal(t, StatusPartial, manifest.Collectors[0].Status)
	require.Len(t, manifest.Collectors[0].Errors, 1)
	assert.Contains(t, manifest.Collectors[0].Errors[0], "using the ReplicaSet selector")
}

func TestOperatorReplicaSelectorNeverUsesPodLabels(t *testing.T) {
	leader := operatorPodInZone("datadog-operator-abc-1", "us-east-1a", 0)
	env := testEnv(t, operatorDeploy(), operatorReplicaSet(), leader)

	selector, err := OperatorReplicaSelector(context.Background(), env.Reader, leader)
	require.NoError(t, err)
	assert.Equal(t, "app.kubernetes.io/name=datadog-operator", selector.String())

	// A pod without an owner gets no selector, and only its own logs.
	orphan := leader.DeepCopy()
	orphan.OwnerReferences = nil
	_, err = OperatorReplicaSelector(context.Background(), env.Reader, orphan)
	require.ErrorContains(t, err, "isn't owned by a ReplicaSet")
}
