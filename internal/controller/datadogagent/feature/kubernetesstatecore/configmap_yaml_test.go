// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package kubernetesstatecore

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

func TestKsmCheckConfigYAMLFormat(t *testing.T) {
	testCases := []struct {
		name          string
		clusterCheck  bool
		collectorOpts collectorOptions
		validateFunc  func(t *testing.T, output string)
	}{
		{
			name:         "custom resources with proper indentation",
			clusterCheck: true,
			collectorOpts: collectorOptions{
				customResources: []v2alpha1.Resource{
					{
						GroupVersionKind: v2alpha1.GroupVersionKind{
							Group:   "argoproj.io",
							Version: "v1alpha1",
							Kind:    "Application",
						},
					},
				},
			},
			validateFunc: func(t *testing.T, output string) {
				// Check that the YAML is valid
				var config map[string]any
				err := yaml.Unmarshal([]byte(output), &config)
				require.NoError(t, err, "YAML should be valid")

				// Check structure
				instances, ok := config["instances"].([]any)
				require.True(t, ok, "instances should be a list")
				require.Len(t, instances, 1, "should have one instance")

				instance, ok := instances[0].(map[string]any)
				require.True(t, ok, "instance should be a map")

				customResource, ok := instance["custom_resource"].(map[string]any)
				require.True(t, ok, "custom_resource should exist")

				spec, ok := customResource["spec"].(map[string]any)
				require.True(t, ok, "spec should exist")

				resources, ok := spec["resources"].([]any)
				require.True(t, ok, "resources should be a list")
				require.Len(t, resources, 1, "should have one resource")

				// Check indentation visually
				lines := strings.SplitSeq(output, "\n")
				for line := range lines {
					if strings.Contains(line, "custom_resource:") {
						assert.True(t, strings.HasPrefix(line, "    "), "custom_resource should be indented with 4 spaces")
					}
					if strings.Contains(line, "spec:") && strings.Contains(output[:strings.Index(output, line)], "custom_resource") {
						assert.True(t, strings.HasPrefix(line, "      "), "spec should be indented with 6 spaces")
					}
					if strings.Contains(line, "resources:") && strings.Contains(output[:strings.Index(output, line)], "spec:") {
						assert.True(t, strings.HasPrefix(line, "        "), "resources should be indented with 8 spaces")
					}
					if strings.Contains(line, "- metricNamePrefix:") || strings.Contains(line, "- groupVersionKind:") {
						assert.True(t, strings.HasPrefix(line, "          "), "resource items should be indented with 10 spaces")
					}
				}
			},
		},
		{
			name:         "multiple custom resources",
			clusterCheck: true,
			collectorOpts: collectorOptions{
				customResources: []v2alpha1.Resource{
					{
						GroupVersionKind: v2alpha1.GroupVersionKind{
							Group:   "tekton.dev",
							Version: "v1beta1",
							Kind:    "Pipeline",
						},
					},
					{
						GroupVersionKind: v2alpha1.GroupVersionKind{
							Group:   "keda.sh",
							Version: "v1alpha1",
							Kind:    "ScaledObject",
						},
					},
				},
			},
			validateFunc: func(t *testing.T, output string) {
				// Check that the YAML is valid
				var config map[string]any
				err := yaml.Unmarshal([]byte(output), &config)
				require.NoError(t, err, "YAML should be valid")

				// Navigate to resources
				instances := config["instances"].([]any)
				instance := instances[0].(map[string]any)
				customResource := instance["custom_resource"].(map[string]any)
				spec := customResource["spec"].(map[string]any)
				resources := spec["resources"].([]any)

				assert.Len(t, resources, 2, "should have two resources")

				// Check both resources have the correct fields
				for i, res := range resources {
					resource := res.(map[string]any)
					gvk, ok := resource["groupVersionKind"].(map[string]any)
					require.True(t, ok, "resource %d should have groupVersionKind", i)
					assert.NotNil(t, gvk["group"], "resource %d should have group", i)
					assert.NotNil(t, gvk["version"], "resource %d should have version", i)
					assert.NotNil(t, gvk["kind"], "resource %d should have kind", i)
				}
			},
		},
		{
			name:         "combined with VPA",
			clusterCheck: true,
			collectorOpts: collectorOptions{
				enableVPA: true,
				customResources: []v2alpha1.Resource{
					{
						GroupVersionKind: v2alpha1.GroupVersionKind{
							Group:   "fluxcd.io",
							Version: "v2beta1",
							Kind:    "HelmRelease",
						},
					},
				},
			},
			validateFunc: func(t *testing.T, output string) {
				// Check that both VPA and custom resources are present
				assert.Contains(t, output, "- verticalpodautoscalers", "should contain VPA collector")
				assert.Contains(t, output, "custom_resource:", "should contain custom_resource section")

				// Verify YAML is still valid
				var config map[string]any
				err := yaml.Unmarshal([]byte(output), &config)
				require.NoError(t, err, "YAML should be valid with both VPA and custom resources")
			},
		},
		{
			name:         "empty custom resources does not add section",
			clusterCheck: true,
			collectorOpts: collectorOptions{
				customResources: nil,
			},
			validateFunc: func(t *testing.T, output string) {
				assert.NotContains(t, output, "custom_resource:", "should not contain custom_resource section when nil")
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			output := ksmCheckConfig(tc.clusterCheck, false, tc.collectorOpts)
			tc.validateFunc(t, output)
		})
	}
}

func TestKsmCheckConfigPodCollectionOnNode(t *testing.T) {
	t.Run("emits cluster_unassigned and a second cluster_aggregates_only instance when podCollectionOnNode is true", func(t *testing.T) {
		output := ksmCheckConfig(true, true, collectorOptions{})
		assert.Contains(t, output, "pod_collection_mode: cluster_unassigned",
			"cluster-side instance should declare cluster_unassigned mode")

		var config map[string]any
		require.NoError(t, yaml.Unmarshal([]byte(output), &config), "YAML should be valid")
		instances := config["instances"].([]any)
		require.Len(t, instances, 2, "expected a cluster_unassigned instance and a cluster_aggregates_only instance")

		first := instances[0].(map[string]any)
		assert.Equal(t, "cluster_unassigned", first["pod_collection_mode"])
		assert.Equal(t, true, first["cluster_aggregates_enabled"],
			"cluster-side instance must silence its own aggregate metrics when a dedicated aggregator instance exists")
		// Full collector list still present — cluster_unassigned only filters pods.
		collectors, ok := first["collectors"].([]any)
		require.True(t, ok, "collectors should be present alongside cluster_unassigned")
		assert.Contains(t, collectors, "pods", "pods collector must remain so unscheduled pods are collected")
		assert.Contains(t, collectors, "nodes", "other collectors must remain")

		second := instances[1].(map[string]any)
		assert.Equal(t, "cluster_aggregates_only", second["pod_collection_mode"])
		assert.Empty(t, second["collectors"], "cluster_aggregates_only instance should not declare a collectors list")
		_, hasClusterAggregatesEnabled := second["cluster_aggregates_enabled"]
		assert.False(t, hasClusterAggregatesEnabled, "cluster_aggregates_only instance is the aggregator itself and should not set cluster_aggregates_enabled")
	})

	t.Run("does NOT emit pod_collection_mode or a second instance when podCollectionOnNode is false", func(t *testing.T) {
		output := ksmCheckConfig(true, false, collectorOptions{})
		assert.NotContains(t, output, "pod_collection_mode",
			"default cluster-side config must not mention pod_collection_mode")

		var config map[string]any
		require.NoError(t, yaml.Unmarshal([]byte(output), &config), "YAML should be valid")
		instances := config["instances"].([]any)
		require.Len(t, instances, 1)
	})
}

func TestKsmCheckConfigCustomResourcesWithMetricNamePrefix(t *testing.T) {
	prefix := "myprefix"
	opts := collectorOptions{
		customResources: []v2alpha1.Resource{
			{
				MetricNamePrefix: &prefix,
				GroupVersionKind: v2alpha1.GroupVersionKind{
					Group:   "cert-manager.io",
					Version: "v1",
					Kind:    "Certificate",
				},
			},
		},
	}

	output := ksmCheckConfig(true, false, opts)

	// Parse YAML to verify structure
	var config map[string]any
	err := yaml.Unmarshal([]byte(output), &config)
	require.NoError(t, err, "YAML should be valid")

	// Navigate to the resource and check metricNamePrefix
	instances := config["instances"].([]any)
	instance := instances[0].(map[string]any)
	customResource := instance["custom_resource"].(map[string]any)
	spec := customResource["spec"].(map[string]any)
	resources := spec["resources"].([]any)
	resource := resources[0].(map[string]any)

	assert.Equal(t, prefix, resource["metricNamePrefix"], "metricNamePrefix should be preserved")
}
