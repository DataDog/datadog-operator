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
