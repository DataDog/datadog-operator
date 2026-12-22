// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package v2alpha1

// This file tracks constants related to the DatadogAgent CRD

const (
	// DefaultAPPKeyKey default app-key key (use in secret for instance).
	DefaultAPPKeyKey = "app_key"
	// DefaultAPIKeyKey default api-key key (use in secret for instance).
	DefaultAPIKeyKey = "api_key"
)

// Experiment signal annotations. The fleet daemon writes these annotations to
// request state transitions; the reconciler clears them after processing.
const (
	// AnnotationExperimentID is the annotation key for the experiment signal ID.
	AnnotationExperimentID = "experiment.datadoghq.com/id"
	// AnnotationExperimentSignal is the annotation key for the experiment signal type.
	AnnotationExperimentSignal = "experiment.datadoghq.com/signal"
	// AnnotationExperimentRollbackTargetRevision is the annotation key for the
	// pre-experiment baseline ControllerRevision name. Fleet writes this only
	// with the start signal; the reconciler clears it with the signal annotations.
	AnnotationExperimentRollbackTargetRevision = "experiment.datadoghq.com/rollback-target-revision"
	// AnnotationExperimentExpectedSpecHash pins ComputeSpecHash over the spec
	// Fleet is about to apply, written atomically with the start signal. It is
	// an integrity pin, not an authentication mechanism: it detects a user
	// apply, a third-party controller write, or a partially-landed Fleet patch
	// in the window between Fleet's write and the reconciler's read, so the
	// reconciler never records someone else's spec as the expected experiment
	// state. The reconciler clears it with the signal annotations.
	AnnotationExperimentExpectedSpecHash = "experiment.datadoghq.com/expected-spec-hash"
)

// AnnotationExperimentalClusterChecksRunnerGroups holds a JSON list of ClusterChecksRunnerGroup.
const AnnotationExperimentalClusterChecksRunnerGroups = "experimental.agent.datadoghq.com/cluster-checks-runner-groups"

// AnnotationExperimentalCoreChecksRunnerDefault enables the built-in core runner group when "true".
const AnnotationExperimentalCoreChecksRunnerDefault = "experimental.agent.datadoghq.com/core-checks-runner-enabled"

// AnnotationExperimentalCoreGroupSizing turns off sizing the core runner group from the cluster's size when "false", so
// an autoscaler can own its replica count.
const AnnotationExperimentalCoreGroupSizing = "experimental.agent.datadoghq.com/core-group-sizing-enabled"

// AnnotationExperimentalClusterAgentAutoscalingInstance enables, when "true", the Cluster Agent orchestrator instance
// that collects the Deployments, ReplicaSets and DatadogPodAutoscalers of the DatadogAgent's namespace while the full
// check runs on runners.
const AnnotationExperimentalClusterAgentAutoscalingInstance = "experimental.agent.datadoghq.com/cluster-agent-autoscaling-instance-enabled"

// Keys released in v1.33.0, still read when the experimental.agent.datadoghq.com key isn't set.
const (
	// Deprecated: use AnnotationExperimentalClusterChecksRunnerGroups.
	DeprecatedAnnotationExperimentalClusterChecksRunnerGroups = "agent.datadoghq.com/experimental-cluster-checks-runner-groups"
	// Deprecated: use AnnotationExperimentalCoreChecksRunnerDefault.
	DeprecatedAnnotationExperimentalCoreChecksRunnerDefault = "agent.datadoghq.com/experimental-core-checks-runner-default"
)

// Fleet pending-operation annotations. The fleet daemon writes these
// annotations to durably track the single in-flight async operation for a DDA
// so it can recover after restarts.
const (
	// AnnotationPendingTaskID is the RC updater task ID currently awaiting completion.
	AnnotationPendingTaskID = "fleet.datadoghq.com/pending-task-id"
	// AnnotationPendingAction is the pending fleet action, such as start/stop/promote.
	AnnotationPendingAction = "fleet.datadoghq.com/pending-action"
	// AnnotationPendingExperimentID is the stable experiment identity (`params.version`).
	AnnotationPendingExperimentID = "fleet.datadoghq.com/pending-experiment-id"
	// AnnotationPendingPackage is the RC package whose Task.State/config versions should be updated.
	AnnotationPendingPackage = "fleet.datadoghq.com/pending-package"
	// AnnotationPendingResultVersion is the RC config version to write on
	// success when it differs from the experiment identity, such as promote.
	AnnotationPendingResultVersion = "fleet.datadoghq.com/pending-result-version"
)
