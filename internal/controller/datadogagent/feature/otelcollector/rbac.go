// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2025-present Datadog, Inc.

package otelcollector

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/pkg/kubernetes/rbac"
)

const (
	k8sAttributesRBACSuffix = "otel-agent-k8s-attributes"

	// k8sAttributesProcessorType is the type of the OpenTelemetry Collector Kubernetes Attributes Processor, and
	// k8sAttributesProcessorDeprecatedType its deprecated alias.
	k8sAttributesProcessorType           = "k8s_attributes"
	k8sAttributesProcessorDeprecatedType = "k8sattributes"
)

// k8sAttributesRBACPolicyRules are the permissions that the k8s_attributes processor needs to watch the pods, as the
// Datadog Operator grants them to the OTel Agent Gateway (see GetDefaultOtelAgentGatewayClusterRolePolicyRules).
var k8sAttributesRBACPolicyRules = []rbacv1.PolicyRule{
	{
		APIGroups: []string{rbac.CoreAPIGroup},
		Resources: []string{rbac.PodsResource, rbac.NamespaceResource},
		Verbs:     []string{rbac.GetVerb, rbac.WatchVerb, rbac.ListVerb},
	},
	{
		APIGroups: []string{rbac.AppsAPIGroup},
		Resources: []string{rbac.ReplicasetsResource},
		Verbs:     []string{rbac.GetVerb, rbac.WatchVerb, rbac.ListVerb},
	},
}

// getK8sAttributesRBACResourceName returns the name of the ClusterRole and ClusterRoleBinding that grant the
// permissions of the k8s_attributes processor to the otel-agent container of the Datadog Agent DaemonSet.
func getK8sAttributesRBACResourceName(owner metav1.Object) string {
	return fmt.Sprintf("%s-%s-%s", owner.GetNamespace(), owner.GetName(), k8sAttributesRBACSuffix)
}

// configHasK8sAttributesProcessor reports whether an OpenTelemetry Collector configuration declares a
// k8s_attributes processor that watches the Kubernetes API: by its name or by its deprecated alias k8sattributes,
// with or without a "/<name>" suffix, such as "k8s_attributes/pods", and not in passthrough mode, which only adds the
// pod IP without calling the Kubernetes API. The datadog Helm chart applies the same rule.
func configHasK8sAttributesProcessor(configData string) bool {
	var config struct {
		Processors map[string]any `yaml:"processors"`
	}
	if err := yaml.Unmarshal([]byte(configData), &config); err != nil {
		return false
	}
	for id, settings := range config.Processors {
		componentType, _, _ := strings.Cut(id, "/")
		if componentType != k8sAttributesProcessorType && componentType != k8sAttributesProcessorDeprecatedType {
			continue
		}
		if settingsMap, ok := settings.(map[string]any); ok {
			if passthrough, ok := settingsMap["passthrough"].(bool); ok && passthrough {
				continue
			}
		}
		return true
	}
	return false
}
