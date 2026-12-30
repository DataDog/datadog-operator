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
	withDatadogYAML := func(customConfig v2alpha1.CustomConfig) *v2alpha1.DatadogAgentComponentOverride {
		return &v2alpha1.DatadogAgentComponentOverride{
			CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{v2alpha1.AgentGeneralConfigFile: customConfig},
		}
	}
	inline := func(data string) *v2alpha1.DatadogAgentComponentOverride {
		return withDatadogYAML(v2alpha1.CustomConfig{ConfigData: new(data)})
	}
	configMap := withDatadogYAML(v2alpha1.CustomConfig{ConfigMap: &v2alpha1.ConfigMapConfig{Name: "user-datadog-yaml"}})

	tests := []struct {
		name          string
		override      *v2alpha1.DatadogAgentComponentOverride
		want          bool
		wantUnchecked bool
	}{
		{name: "no override", override: nil, want: true},
		{name: "override without custom config", override: &v2alpha1.DatadogAgentComponentOverride{Image: &v2alpha1.AgentImageConfig{Tag: "7.71.0"}}, want: true},
		{name: "inline datadog.yaml sets data_plane.enabled", override: inline("data_plane:\n  enabled: true\n"), want: false},
		{name: "inline datadog.yaml sets data_plane.enabled to false", override: inline("data_plane:\n  enabled: false\n"), want: false},
		{name: "inline datadog.yaml without data_plane.enabled", override: inline("data_plane:\n  dogstatsd:\n    enabled: false\nlog_level: debug\n"), want: true},
		{name: "invalid inline datadog.yaml", override: inline("data_plane: ["), want: true},
		{name: "datadog.yaml ConfigMap", override: configMap, want: true, wantUnchecked: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ShouldSetDataPlaneDisabled(tt.override))
			assert.Equal(t, tt.wantUnchecked, DataPlaneCustomConfigUnchecked(tt.override))
		})
	}
}
