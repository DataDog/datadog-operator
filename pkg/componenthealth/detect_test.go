// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package componenthealth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

func componentPod(component string, status corev1.PodStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod-1",
			Namespace: "datadog",
			Labels:    map[string]string{common.AgentDeploymentComponentLabelKey: component},
		},
		Status: status,
	}
}

func issueTypes(issues []DetectedIssue) []string {
	out := make([]string, 0, len(issues))
	for _, i := range issues {
		out = append(out, i.IssueType)
	}
	return out
}

func TestManagedComponent(t *testing.T) {
	tests := []struct {
		name  string
		label string
		want  string
	}{
		{"cluster agent", constants.DefaultClusterAgentResourceSuffix, constants.DefaultClusterAgentResourceSuffix},
		{"cluster checks runner", constants.DefaultClusterChecksRunnerResourceSuffix, constants.DefaultClusterChecksRunnerResourceSuffix},
		{"node agent excluded", constants.DefaultAgentResourceSuffix, ""},
		{"unlabeled excluded", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ManagedComponent(componentPod(tt.label, corev1.PodStatus{})))
		})
	}
}

func TestDetectPodIssues_NonManagedReturnsNil(t *testing.T) {
	// Node agent pod with an OOMKill must be ignored (out of scope).
	pod := componentPod(constants.DefaultAgentResourceSuffix, corev1.PodStatus{
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:                 "agent",
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
		}},
	})
	assert.Nil(t, DetectPodIssues(pod, defaultTestThreshold))
}

const defaultTestThreshold int32 = 5

func TestDetectPodIssues(t *testing.T) {
	tests := []struct {
		name      string
		status    corev1.PodStatus
		threshold int32
		want      []string
	}{
		{
			name:   "healthy pod",
			status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "cluster-agent", RestartCount: 0}}},
			want:   nil,
		},
		{
			name: "oomkilled via last termination",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:                 "cluster-agent",
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
			}}},
			want: []string{IssueOOMKilled},
		},
		{
			name: "oomkilled via current terminated state",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "cluster-agent",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
			}}},
			want: []string{IssueOOMKilled},
		},
		{
			name: "crash loop backoff",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "cluster-agent",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off"}},
			}}},
			want: []string{IssueCrashLooping},
		},
		{
			name: "image pull backoff",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "cluster-agent",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "cannot pull"}},
			}}},
			want: []string{IssueImagePullFailure},
		},
		{
			name: "err image pull",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "cluster-agent",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"}},
			}}},
			want: []string{IssueImagePullFailure},
		},
		{
			name: "unschedulable",
			status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{{
					Type:    corev1.PodScheduled,
					Status:  corev1.ConditionFalse,
					Reason:  corev1.PodReasonUnschedulable,
					Message: "0/3 nodes are available",
				}},
			},
			want: []string{IssueUnschedulable},
		},
		{
			name: "pending but scheduled is not unschedulable",
			status: corev1.PodStatus{
				Phase:      corev1.PodPending,
				Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue}},
			},
			want: nil,
		},
		{
			name: "high restart count flags crash looping",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "cluster-agent",
				RestartCount: 7,
			}}},
			threshold: 5,
			want:      []string{IssueCrashLooping},
		},
		{
			name: "restart count below threshold is healthy",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "cluster-agent",
				RestartCount: 2,
			}}},
			threshold: 5,
			want:      nil,
		},
		{
			name: "crashloopbackoff not double-counted with high restarts",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "cluster-agent",
				RestartCount: 9,
				State:        corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			}}},
			threshold: 5,
			want:      []string{IssueCrashLooping},
		},
		{
			name: "init container oomkill detected",
			status: corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{{
				Name:                 "init-config",
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
			}}},
			want: []string{IssueOOMKilled},
		},
		{
			// Regression: LastTerminationState persists for the pod's entire
			// lifetime, so a container that recovered and is now Running must not
			// be flagged from that historical OOMKill, or the issue would never
			// resolve without the pod being deleted.
			name: "oomkilled container that has since recovered is not flagged",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:                 "cluster-agent",
				State:                corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
			}}},
			want: nil,
		},
		{
			// Regression: RestartCount is cumulative and monotonically
			// non-decreasing, so a container that is currently Running must not
			// stay flagged as crash-looping purely off historical restarts, or the
			// issue would never resolve without the pod being deleted.
			name: "high restart count container that has since recovered is not flagged",
			status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "cluster-agent",
				RestartCount: 7,
				State:        corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}}},
			threshold: 5,
			want:      nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			threshold := tt.threshold
			if threshold == 0 {
				threshold = defaultTestThreshold
			}
			issues := DetectPodIssues(componentPod(constants.DefaultClusterAgentResourceSuffix, tt.status), threshold)
			assert.ElementsMatch(t, tt.want, issueTypes(issues))
			for _, i := range issues {
				assert.Equal(t, constants.DefaultClusterAgentResourceSuffix, i.Component)
				assert.Equal(t, "datadog", i.Namespace)
				assert.Equal(t, "pod-1", i.PodName)
			}
		})
	}
}

func TestDetectPodIssues_Context(t *testing.T) {
	spec := corev1.PodSpec{Containers: []corev1.Container{{
		Name:  "cluster-agent",
		Image: "gcr.io/datadoghq/cluster-agent:7.99.0",
		Resources: corev1.ResourceRequirements{
			Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
			Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
		},
	}}}
	detectOne := func(t *testing.T, status corev1.PodStatus) DetectedIssue {
		t.Helper()
		pod := componentPod(constants.DefaultClusterAgentResourceSuffix, status)
		pod.Spec = spec
		issues := DetectPodIssues(pod, defaultTestThreshold)
		if !assert.Len(t, issues, 1) {
			t.FailNow()
		}
		return issues[0]
	}

	t.Run("oomkilled", func(t *testing.T) {
		i := detectOne(t, corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "cluster-agent",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Reason: "OOMKilled", ExitCode: 137,
			}},
		}}})
		assert.Equal(t, IssueOOMKilled, i.IssueType)
		assert.Equal(t, "cluster-agent", i.Container)
		assert.Equal(t, "OOMKilled", i.Reason)
		assert.Equal(t, int32(137), *i.ExitCode)
		assert.Equal(t, "256Mi", i.MemoryLimit)
		assert.Equal(t, "128Mi", i.MemoryRequest)
	})

	t.Run("crash looping", func(t *testing.T) {
		i := detectOne(t, corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name:         "cluster-agent",
			RestartCount: 3,
			State:        corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off 40s"}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Reason: "Error", ExitCode: 2, Message: "panic: invalid config",
			}},
		}}})
		assert.Equal(t, IssueCrashLooping, i.IssueType)
		assert.Equal(t, "CrashLoopBackOff", i.Reason)
		assert.Equal(t, "panic: invalid config", i.Message, "message is the last termination message")
		assert.Equal(t, int32(2), *i.ExitCode)
		assert.Equal(t, int32(3), i.RestartCount)
	})

	t.Run("high restart count", func(t *testing.T) {
		i := detectOne(t, corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name:         "cluster-agent",
			RestartCount: 9,
			State:        corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: 1}},
		}}})
		assert.Equal(t, IssueCrashLooping, i.IssueType)
		assert.Equal(t, "HighRestartCount", i.Reason)
		assert.Equal(t, int32(1), *i.ExitCode)
		assert.Equal(t, int32(9), i.RestartCount)
	})

	t.Run("unschedulable", func(t *testing.T) {
		i := detectOne(t, corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{{
				Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
				Reason: corev1.PodReasonUnschedulable, Message: "0/3 nodes are available: insufficient memory",
			}},
		})
		assert.Equal(t, IssueUnschedulable, i.IssueType)
		assert.Empty(t, i.Container)
		assert.Equal(t, "0/3 nodes are available: insufficient memory", i.Message)
	})

	t.Run("image pull failure", func(t *testing.T) {
		i := detectOne(t, corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "cluster-agent",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull", Message: "manifest unknown"}},
		}}})
		assert.Equal(t, IssueImagePullFailure, i.IssueType)
		assert.Equal(t, "ErrImagePull", i.Reason)
		assert.Equal(t, "gcr.io/datadoghq/cluster-agent:7.99.0", i.Image, "image comes from the container spec")
		assert.Equal(t, "manifest unknown", i.Message)
	})
}

func TestSeverityForIssueType(t *testing.T) {
	tests := []struct {
		issueType string
		want      Severity
	}{
		{IssueOOMKilled, SeverityHigh},
		{IssueCrashLooping, SeverityHigh},
		{IssueUnschedulable, SeverityHigh},
		{IssueImagePullFailure, SeverityMedium},
		{"unknown_issue_type", ""},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, SeverityForIssueType(tt.issueType))
	}
}

func TestDetectPodIssues_RestartThresholdDisabled(t *testing.T) {
	pod := componentPod(constants.DefaultClusterAgentResourceSuffix, corev1.PodStatus{
		ContainerStatuses: []corev1.ContainerStatus{{Name: "cluster-agent", RestartCount: 100}},
	})
	// threshold <= 0 disables the high-restart heuristic.
	assert.Nil(t, DetectPodIssues(pod, 0))
}

func TestDetectComponentStatusIssues(t *testing.T) {
	failed := &v2alpha1.DeploymentStatus{
		State: string(condition.DatadogAgentStateFailed), Status: "Failed (3/5/3)", Replicas: 5, AvailableReplicas: 3,
	}
	running := &v2alpha1.DeploymentStatus{State: string(condition.DatadogAgentStateRunning), Replicas: 5, AvailableReplicas: 5}
	// A routine rollout must NOT be reported as unavailable.
	updating := &v2alpha1.DeploymentStatus{State: string(condition.DatadogAgentStateUpdating), Replicas: 5, AvailableReplicas: 2}
	reconcileOK := &metav1.Condition{Status: metav1.ConditionTrue, Reason: "Success"}
	reconcileBad := &metav1.Condition{Status: metav1.ConditionFalse, Reason: "Error", Message: "boom"}

	tests := []struct {
		name          string
		deploy        *v2alpha1.DeploymentStatus
		reconcileCond *metav1.Condition
		want          []string
	}{
		{"healthy", running, reconcileOK, nil},
		{"nil inputs", nil, nil, nil},
		{"rollout failed", failed, reconcileOK, []string{IssueUnavailable}},
		{"routine rollout not flagged", updating, reconcileOK, nil},
		{"reconcile failed", running, reconcileBad, []string{IssueReconcileFailed}},
		// A reconcile error sets State == Failed synthetically; report only the
		// reconcile failure, not a (false) rollout failure.
		{"synthetic failed on reconcile error", failed, reconcileBad, []string{IssueReconcileFailed}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issues := DetectComponentStatusIssues(constants.DefaultClusterAgentResourceSuffix, "datadog", tt.deploy, tt.reconcileCond)
			assert.ElementsMatch(t, tt.want, issueTypes(issues))
			for _, i := range issues {
				assert.Equal(t, constants.DefaultClusterAgentResourceSuffix, i.Component)
				assert.Equal(t, "datadog", i.Namespace)
				assert.Equal(t, SeverityHigh, i.Severity)
				assert.Empty(t, i.PodName, "status issues are not attributed to a pod")
			}
		})
	}
}

func TestDetectAgentStatusIssues(t *testing.T) {
	reconcileOK := &metav1.Condition{Status: metav1.ConditionTrue, Reason: "Success"}
	reconcileBad := &metav1.Condition{Status: metav1.ConditionFalse, Reason: "Error", Message: "boom"}
	ds := &v2alpha1.DaemonSetStatus{DaemonsetName: "datadog-agent", Desired: 3, Available: 0}

	tests := []struct {
		name          string
		reconcileCond *metav1.Condition
		want          []string
	}{
		{"nil condition", nil, nil},
		{"reconcile ok", reconcileOK, nil},
		{"reconcile failed", reconcileBad, []string{IssueReconcileFailed}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issues := DetectAgentStatusIssues(constants.DefaultAgentResourceSuffix, "datadog", ds, tt.reconcileCond)
			assert.ElementsMatch(t, tt.want, issueTypes(issues))
			// The node Agent never reports availability issues, even when unavailable.
			assert.NotContains(t, issueTypes(issues), IssueUnavailable)
			for _, i := range issues {
				assert.Equal(t, constants.DefaultAgentResourceSuffix, i.Component)
				assert.Equal(t, "datadog", i.Namespace)
				assert.Equal(t, "datadog-agent", i.Workload, "reconcile issue reports the affected DaemonSet name")
			}
		})
	}
}
