// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

// Package componenthealth contains the pure detection logic that turns the
// Kubernetes status of the managed cluster-level components (the Datadog
// Cluster Agent and Cluster Check Runners) into health issues. It is kept free
// of controller-runtime types so it can be unit-tested in isolation.
package componenthealth

import (
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

// Severity mirrors the health-platform severity levels.
type Severity string

const (
	SeverityHigh   Severity = "high"
	SeverityMedium Severity = "medium"
	SeverityLow    Severity = "low"
)

const (
	// Pod-status-derived issues (detected from a component pod's status; see
	// DetectPodIssues).
	IssueOOMKilled        = "component_oomkilled"
	IssueCrashLooping     = "component_crash_looping"
	IssueUnschedulable    = "component_unschedulable"
	IssueImagePullFailure = "image_pull_failure"

	// Status-derived issues (detected from the component's rollout state and
	// reconcile condition on the DatadogAgentInternal status; see
	// DetectComponentStatusIssues).
	IssueUnavailable     = "component_unavailable"
	IssueReconcileFailed = "component_reconcile_failed"
)

// PodIssueTypes is the catalog of pod-status-derived issue types
// (DetectPodIssues), enumerated by the pod-watch startup resolve sweep.
var PodIssueTypes = []string{
	IssueOOMKilled,
	IssueCrashLooping,
	IssueUnschedulable,
	IssueImagePullFailure,
}

// StatusIssueTypes is the catalog of status-derived issue types
// (DetectComponentStatusIssues), enumerated by the DDAI-watch startup resolve sweep.
var StatusIssueTypes = []string{
	IssueUnavailable,
	IssueReconcileFailed,
}

// We should be able to drop issue severity of each issue type
// from the payloads sent by the operator because the backend
// is able to enforce them uniformly for each issue type so we
// can guarantee the same issue type is not declared with different
// severities by 2 components (e.g. by the datadog operator vs
// datadog agent).
var issueSeverity = map[string]Severity{
	IssueOOMKilled:        SeverityHigh,
	IssueCrashLooping:     SeverityHigh,
	IssueUnschedulable:    SeverityHigh,
	IssueImagePullFailure: SeverityMedium,
	IssueUnavailable:      SeverityHigh,
	IssueReconcileFailed:  SeverityHigh,
}

// SeverityForIssueType returns the catalog severity for a known issue type, or
// "" if it isn't one of the types this package detects.
func SeverityForIssueType(issueType string) Severity {
	return issueSeverity[issueType]
}

const (
	reasonOOMKilled        = "OOMKilled"
	reasonCrashLoopBackOff = "CrashLoopBackOff"
	reasonHighRestartCount = "HighRestartCount"
)

var imagePullReasons = map[string]struct{}{
	"ImagePullBackOff": {},
	"ErrImagePull":     {},
}

// DetectedIssue is a single health problem detected on one managed component
// pod. It is the output of per-pod detection; the controller aggregates these
// into component-level ComponentIssues before reporting.
type DetectedIssue struct {
	Component string // cluster-agent | cluster-checks-runner
	IssueType string
	Severity  Severity
	Namespace string
	PodName   string
	Container string // container the issue relates to, empty for pod-level issues
	Reason    string // raw Kubernetes reason (OOMKilled, CrashLoopBackOff, Unschedulable, ...)
	// Message is the raw Kubernetes message for the issue: the termination message
	// (OOMKilled, crash looping), the PodScheduled condition message
	// (unschedulable), the waiting message carrying the last pull error (image pull
	// failure), or a human-readable detail (status issues).
	Message  string
	Workload string // for status issues, the affected Deployment/DaemonSet name; empty for pod issues

	// Container-level context, set when available for the issue type.
	ExitCode      *int32 // exit code of the last termination (OOMKilled, crash looping)
	RestartCount  int32  // container restart count (crash looping)
	Image         string // container image (image pull failure)
	MemoryLimit   string // container memory limit, e.g. "512Mi" (OOMKilled)
	MemoryRequest string // container memory request (OOMKilled)
}

// ComponentIssue is a health issue reported at the component (deployment) level:
// the same IssueType affecting one or more pods of a component is a single issue
// instance. This is the unit the operator reports because it has stable identity
// across pod churn — pod names are ephemeral (a restart mints a new name), but
// the component is not. The affected pods are carried as detail.
//
// It is emitter-agnostic: the caller decides how to report it (log, metric, or a
// health-platform payload sent to the backend).
type ComponentIssue struct {
	Component    string // cluster-agent | cluster-checks-runner
	IssueType    string
	Severity     Severity
	Namespace    string
	AffectedPods []string // names of the pods currently exhibiting the issue (pod-derived issues)
	// AffectedWorkloads are the Deployment/DaemonSet names currently exhibiting the
	// issue (status-derived issues). With DatadogAgentProfiles a component can have
	// several DaemonSets, so this identifies which ones are affected.
	AffectedWorkloads []string
	// Occurrences are the per-pod/per-container detections backing the issue,
	// sorted by pod then container. Empty for resolved issues.
	Occurrences []DetectedIssue

	// Lifecycle metadata, populated by the controller and reported to the backend
	// (health-platform PersistedIssue). FirstSeen is when the issue first appeared,
	// LastSeen is the last time it was observed active. ResolvedAt is set only for
	// resolved issues (zero otherwise).
	FirstSeen  time.Time
	LastSeen   time.Time
	ResolvedAt time.Time
}

// ManagedComponent returns the cluster-level component name for a pod, or "" if
// the pod is not one of the managed DCA/CLC components. Node Agents are
// intentionally excluded for now.
func ManagedComponent(pod *corev1.Pod) string {
	switch pod.Labels[common.AgentDeploymentComponentLabelKey] {
	case constants.DefaultClusterAgentResourceSuffix:
		return constants.DefaultClusterAgentResourceSuffix
	case constants.DefaultClusterChecksRunnerResourceSuffix:
		return constants.DefaultClusterChecksRunnerResourceSuffix
	default:
		return ""
	}
}

// DetectPodIssues inspects a managed component pod's status and returns the
// health issues it exhibits. restartThreshold is the cumulative RestartCount at
// or above which a container is flagged as crash-looping even when it is not
// currently in CrashLoopBackOff; a value <= 0 disables that heuristic.
//
// It returns nil for pods that are not managed DCA/CLC components.
func DetectPodIssues(pod *corev1.Pod, restartThreshold int32) []DetectedIssue {
	component := ManagedComponent(pod)
	if component == "" {
		return nil
	}

	var issues []DetectedIssue
	newIssue := func(issueType, container, reason, msg string) DetectedIssue {
		return DetectedIssue{
			Component: component,
			IssueType: issueType,
			Severity:  issueSeverity[issueType],
			Namespace: pod.Namespace,
			PodName:   pod.Name,
			Container: container,
			Reason:    reason,
			Message:   msg,
		}
	}

	// Scheduling failure: the pod is Pending and the scheduler reported it as
	// Unschedulable (insufficient resources, taints, affinity, ...).
	if pod.Status.Phase == corev1.PodPending {
		for _, c := range pod.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable {
				issues = append(issues, newIssue(IssueUnschedulable, "", c.Reason, c.Message))
				break
			}
		}
	}

	// Container-level signals: inspect both regular and init containers.
	statuses := make([]corev1.ContainerStatus, 0, len(pod.Status.ContainerStatuses)+len(pod.Status.InitContainerStatuses))
	statuses = append(statuses, pod.Status.ContainerStatuses...)
	statuses = append(statuses, pod.Status.InitContainerStatuses...)
	for _, cs := range statuses {
		// OOMKilled — a container that is currently Running has recovered; do not
		// flag it from history.
		spec := containerSpec(pod, cs.Name)

		if term := oomTermination(cs); term != nil {
			issue := newIssue(IssueOOMKilled, cs.Name, reasonOOMKilled, term.Message)
			issue.ExitCode = &term.ExitCode
			if spec != nil {
				issue.MemoryLimit = quantityString(spec.Resources.Limits, corev1.ResourceMemory)
				issue.MemoryRequest = quantityString(spec.Resources.Requests, corev1.ResourceMemory)
			}
			issues = append(issues, issue)
		}

		if w := cs.State.Waiting; w != nil {
			switch {
			case w.Reason == reasonCrashLoopBackOff:
				issues = append(issues, crashLoopIssue(newIssue, cs, w.Reason))
			case isImagePullReason(w.Reason):
				issue := newIssue(IssueImagePullFailure, cs.Name, w.Reason, w.Message)
				issue.Image = cs.Image
				if spec != nil && spec.Image != "" {
					issue.Image = spec.Image
				}
				issues = append(issues, issue)
			}
		}

		// Sustained restarts even when the container is not currently backing
		// off. Skip if we already flagged this container as crash-looping, or if
		// it is currently Running: RestartCount is a cumulative, monotonically
		// non-decreasing counter for the pod's lifetime, so gating on "not
		// currently Running" is what lets this issue resolve once the container
		// has recovered, instead of staying flagged forever.
		if restartThreshold > 0 && cs.RestartCount >= restartThreshold &&
			cs.State.Running == nil &&
			!hasIssueForContainer(issues, IssueCrashLooping, cs.Name) {
			issues = append(issues, crashLoopIssue(newIssue, cs, reasonHighRestartCount))
		}
	}

	return issues
}

// crashLoopIssue builds an IssueCrashLooping for a container, carrying its restart
// count and the exit code and message of its last termination.
func crashLoopIssue(newIssue func(issueType, container, reason, msg string) DetectedIssue, cs corev1.ContainerStatus, reason string) DetectedIssue {
	issue := newIssue(IssueCrashLooping, cs.Name, reason, "")
	issue.RestartCount = cs.RestartCount
	if term := lastTermination(cs); term != nil {
		issue.ExitCode = &term.ExitCode
		issue.Message = term.Message
	}
	return issue
}

// lastTermination returns the container's current terminated state if it is
// terminated, otherwise its last termination state, or nil if it never terminated.
func lastTermination(cs corev1.ContainerStatus) *corev1.ContainerStateTerminated {
	if cs.State.Terminated != nil {
		return cs.State.Terminated
	}
	return cs.LastTerminationState.Terminated
}

// containerSpec returns the spec of the named regular or init container, or nil.
func containerSpec(pod *corev1.Pod, name string) *corev1.Container {
	for _, list := range [][]corev1.Container{pod.Spec.Containers, pod.Spec.InitContainers} {
		for i := range list {
			if list[i].Name == name {
				return &list[i]
			}
		}
	}
	return nil
}

// quantityString renders a resource quantity from list, or "" when it is unset.
func quantityString(list corev1.ResourceList, name corev1.ResourceName) string {
	q, ok := list[name]
	if !ok {
		return ""
	}
	return q.String()
}

// oomTermination returns the terminated state of a container that was OOMKilled,
// or nil if it wasn't or has since recovered.
//
// cs.LastTerminationState persists for the pod's entire lifetime, even long
// after the container restarted and became healthy again, so it cannot be used
// on its own to mean "currently OOMKilled" — doing so would make the issue
// permanent until the pod is deleted. It's only consulted while the container
// is not currently Running (i.e. it's Waiting to restart, or Terminated),
// which is also true right after the OOM kill and before the kubelet restarts
// it.
func oomTermination(cs corev1.ContainerStatus) *corev1.ContainerStateTerminated {
	if cs.State.Running != nil {
		return nil
	}
	if t := cs.State.Terminated; t != nil && t.Reason == reasonOOMKilled {
		return t
	}
	if t := cs.LastTerminationState.Terminated; t != nil && t.Reason == reasonOOMKilled {
		return t
	}
	return nil
}

func isImagePullReason(reason string) bool {
	_, ok := imagePullReasons[reason]
	return ok
}

func hasIssueForContainer(issues []DetectedIssue, issueType, container string) bool {
	for _, i := range issues {
		if i.IssueType == issueType && i.Container == container {
			return true
		}
	}
	return false
}

// statusIssue builds a component-level (status-derived) DetectedIssue. workload is
// the affected Deployment/DaemonSet name. PodName/Container are left empty: these
// issues are not attributable to a pod.
func statusIssue(component, namespace, issueType, reason, msg, workload string) DetectedIssue {
	return DetectedIssue{
		Component: component,
		IssueType: issueType,
		Severity:  issueSeverity[issueType],
		Namespace: namespace,
		Reason:    reason,
		Message:   msg,
		Workload:  workload,
	}
}

// reconcileFailedIssue returns an IssueReconcileFailed for component when the
// reconcile condition is present and False. Shared by the Deployment and DaemonSet
// status detectors, since the reconcile condition is component-type agnostic.
func reconcileFailedIssue(component, namespace, workload string, reconcileCond *metav1.Condition) (DetectedIssue, bool) {
	if reconcileCond == nil || reconcileCond.Status != metav1.ConditionFalse {
		return DetectedIssue{}, false
	}
	return statusIssue(component, namespace, IssueReconcileFailed, reconcileCond.Reason,
		fmt.Sprintf("%s reconciliation failed: %s", component, reconcileCond.Message), workload), true
}

// DetectComponentStatusIssues returns the status-derived health issues for a
// managed cluster-level component (a Deployment) from its DeploymentStatus and
// reconcile condition. Inputs may be nil (component not yet observed), yielding no
// issue of that kind.
//
//   - IssueUnavailable is raised on the computed rollout State Failed. Gating on
//     State rather than AvailableReplicas != Replicas excludes in-progress
//     rollouts (Updating/Progressing), so only genuine replica failures report.
//   - IssueReconcileFailed is raised when the reconcile condition is present and
//     False.
func DetectComponentStatusIssues(component, namespace string, deploy *v2alpha1.DeploymentStatus, reconcileCond *metav1.Condition) []DetectedIssue {
	var issues []DetectedIssue
	workload := ""
	if deploy != nil {
		workload = deploy.DeploymentName
	}

	reconcileIssue, reconcileFailed := reconcileFailedIssue(component, namespace, workload, reconcileCond)

	// Only an observed replica failure is a rollout issue. The operator also sets
	// State == Failed synthetically when it can't create/update the Deployment (a
	// reconcile error passes a nil Deployment to UpdateDeploymentStatus), which is
	// reported as a reconcile failure instead, so skip the rollout issue then.
	if !reconcileFailed && deploy != nil && deploy.State == string(condition.DatadogAgentStateFailed) {
		issues = append(issues, statusIssue(component, namespace, IssueUnavailable, string(condition.DatadogAgentStateFailed),
			fmt.Sprintf("%s deployment rollout is failing: %s (available %d/%d)",
				component, deploy.Status, deploy.AvailableReplicas, deploy.Replicas), workload))
	}

	if reconcileFailed {
		issues = append(issues, reconcileIssue)
	}

	return issues
}

// DetectAgentStatusIssues returns the status-derived health issues for the node
// Agent from its reconcile condition. ds is used only for the affected DaemonSet
// name in the report.
//
// The node Agent is a DaemonSet, whose availability is not a well-defined health
// signal (its rollout State never reaches Failed, and Available != Desired flaps on
// node churn and rolling updates), so IssueUnavailable is intentionally not reported
// for it. Only IssueReconcileFailed is, when the reconcile condition is present and
// False.
func DetectAgentStatusIssues(component, namespace string, ds *v2alpha1.DaemonSetStatus, reconcileCond *metav1.Condition) []DetectedIssue {
	workload := ""
	if ds != nil {
		workload = ds.DaemonsetName
	}
	var issues []DetectedIssue
	if issue, ok := reconcileFailedIssue(component, namespace, workload, reconcileCond); ok {
		issues = append(issues, issue)
	}
	return issues
}
