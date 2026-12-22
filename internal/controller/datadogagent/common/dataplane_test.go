// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package common

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

func TestShouldSetDataPlaneDisabled(t *testing.T) {
	withOverride := func(component v2alpha1.ComponentName, override v2alpha1.DatadogAgentComponentOverride) *v2alpha1.DatadogAgentSpec {
		return &v2alpha1.DatadogAgentSpec{
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{component: &override},
		}
	}
	customConfig := func(data string) map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig {
		return map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
			v2alpha1.AgentGeneralConfigFile: {ConfigData: new(data)},
		}
	}

	gated := &v2alpha1.AgentImageConfig{Tag: "7.88.0"}

	for _, component := range []v2alpha1.ComponentName{v2alpha1.NodeAgentComponentName, v2alpha1.ClusterChecksRunnerComponentName} {
		tests := []struct {
			name string
			spec *v2alpha1.DatadogAgentSpec
			want bool
		}{
			{name: "default image (older than the gate)", spec: &v2alpha1.DatadogAgentSpec{}, want: false},
			{name: "first Agent that defaults data_plane.enabled to true", spec: withOverride(component, v2alpha1.DatadogAgentComponentOverride{Image: &v2alpha1.AgentImageConfig{Tag: "7.88.0"}}), want: true},
			{name: "release candidate of the first Agent that defaults data_plane.enabled to true", spec: withOverride(component, v2alpha1.DatadogAgentComponentOverride{Image: &v2alpha1.AgentImageConfig{Tag: "7.88.0-rc.1"}}), want: true},
			{name: "Agent that defaults data_plane.enabled to false", spec: withOverride(component, v2alpha1.DatadogAgentComponentOverride{Image: &v2alpha1.AgentImageConfig{Tag: "7.87.2"}}), want: false},
			{name: "unparseable version", spec: withOverride(component, v2alpha1.DatadogAgentComponentOverride{Image: &v2alpha1.AgentImageConfig{Tag: "custom"}}), want: true},
			{name: "custom datadog.yaml sets data_plane.enabled", spec: withOverride(component, v2alpha1.DatadogAgentComponentOverride{Image: gated, CustomConfigurations: customConfig("data_plane:\n  enabled: true\n")}), want: false},
			{name: "custom datadog.yaml sets data_plane.enabled to false", spec: withOverride(component, v2alpha1.DatadogAgentComponentOverride{Image: gated, CustomConfigurations: customConfig("data_plane:\n  enabled: false\n")}), want: false},
			{name: "custom datadog.yaml without data_plane.enabled", spec: withOverride(component, v2alpha1.DatadogAgentComponentOverride{Image: gated, CustomConfigurations: customConfig("data_plane:\n  dogstatsd:\n    enabled: false\nlog_level: debug\n")}), want: true},
			{name: "invalid custom datadog.yaml", spec: withOverride(component, v2alpha1.DatadogAgentComponentOverride{Image: gated, CustomConfigurations: customConfig("data_plane: [")}), want: true},
		}
		for _, tt := range tests {
			t.Run(string(component)+"/"+tt.name, func(t *testing.T) {
				assert.Equal(t, tt.want, ShouldSetDataPlaneDisabled(tt.spec, component))
			})
		}
	}

	t.Run("other components do not affect the decision", func(t *testing.T) {
		spec := withOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
			Image:                &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			CustomConfigurations: customConfig("data_plane:\n  enabled: true\n"),
		})
		spec.Override[v2alpha1.ClusterChecksRunnerComponentName] = &v2alpha1.DatadogAgentComponentOverride{Image: gated}
		assert.False(t, ShouldSetDataPlaneDisabled(spec, v2alpha1.NodeAgentComponentName))
		assert.True(t, ShouldSetDataPlaneDisabled(spec, v2alpha1.ClusterChecksRunnerComponentName))
	})
}
