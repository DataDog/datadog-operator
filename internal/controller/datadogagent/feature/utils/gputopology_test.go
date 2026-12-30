// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package utils

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func gpuTopologyOwner(annotations map[string]string) metav1.Object {
	return &metav1.ObjectMeta{Name: "foo", Namespace: "bar", Annotations: annotations}
}

func TestGetGPUTopologyConfig(t *testing.T) {
	type testCase struct {
		name        string
		annotations map[string]string
		want        *GPUTopologyConfig
		wantErr     bool
	}
	baseTests := []testCase{
		{
			name: "annotation absent",
		},
		{
			name:        "annotation not true",
			annotations: map[string]string{EnableGPUTopologyAnnotation: "false", GPUTopologyConfigAnnotation: `{"maxDomainsPerLevel":10}`},
		},
		{
			name:        "enabled without configuration",
			annotations: map[string]string{EnableGPUTopologyAnnotation: "true"},
			want:        &GPUTopologyConfig{},
		},
		{
			name: "enabled with full configuration",
			annotations: map[string]string{
				EnableGPUTopologyAnnotation: "true",
				GPUTopologyConfigAnnotation: `{"assumedTolerations":[{"key":"dedicated","operator":"Equal","value":"gpu","effect":"NoSchedule"},{"key":"nvidia.com/gpu","operator":"Exists"}],"kai":{"nodePoolLabel":"example.com/pool"},"maxDomainsPerLevel":100}`,
			},
			want: &GPUTopologyConfig{
				AssumedTolerations: []corev1.Toleration{
					{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
					{Key: "nvidia.com/gpu", Operator: corev1.TolerationOpExists},
				},
				KAI:                &GPUTopologyKAIConfig{NodePoolLabel: new("example.com/pool")},
				MaxDomainsPerLevel: new(int32(100)),
			},
		},
	}
	invalidConfigs := []struct {
		name   string
		config string
	}{
		{name: "invalid JSON", config: `{invalid`},
		{name: "unknown field", config: `{"maxDomains":10}`},
		{name: "unknown toleration field", config: `{"assumedTolerations":[{"keys":"a"}]}`},
		{name: "unknown kai field", config: `{"kai":{"nodePool":"a"}}`},
		{name: "unsupported toleration operator", config: `{"assumedTolerations":[{"key":"a","operator":"In"}]}`},
		{name: "value with Exists operator", config: `{"assumedTolerations":[{"key":"a","operator":"Exists","value":"b"}]}`},
		{name: "unsupported toleration effect", config: `{"assumedTolerations":[{"key":"a","effect":"NoRun"}]}`},
		{name: "invalid node pool label", config: `{"kai":{"nodePoolLabel":"not a label"}}`},
		{name: "empty node pool label", config: `{"kai":{"nodePoolLabel":""}}`},
		{name: "non-integer maxDomainsPerLevel", config: `{"maxDomainsPerLevel":"10"}`},
		{name: "trailing JSON value", config: `{} {}`},
	}
	tests := make([]testCase, 0, len(baseTests)+len(invalidConfigs))
	tests = append(tests, baseTests...)
	for _, tc := range invalidConfigs {
		tests = append(tests, testCase{
			name:        "rejects " + tc.name,
			annotations: map[string]string{EnableGPUTopologyAnnotation: "true", GPUTopologyConfigAnnotation: tc.config},
			wantErr:     true,
		})
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := GetGPUTopologyConfig(gpuTopologyOwner(tt.annotations))
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestResolveGPUTopologyConfig(t *testing.T) {
	enabled := map[string]string{EnableGPUTopologyAnnotation: "true"}
	tests := []struct {
		name        string
		annotations map[string]string
		version     string
		wantEnabled bool
	}{
		{name: "disabled", version: "7.88.0"},
		{name: "Cluster Agent 7.88.0", annotations: enabled, version: "7.88.0", wantEnabled: true},
		{name: "prerelease Cluster Agent", annotations: enabled, version: "7.88.0-rc.1", wantEnabled: true},
		{name: "unparsable Cluster Agent version", annotations: enabled, version: "my-custom-build", wantEnabled: true},
		{name: "Cluster Agent too old", annotations: enabled, version: "7.87.0"},
		{
			name:        "invalid configuration",
			annotations: map[string]string{EnableGPUTopologyAnnotation: "true", GPUTopologyConfigAnnotation: `{invalid`},
			version:     "7.88.0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveGPUTopologyConfig(logr.Discard(), gpuTopologyOwner(tt.annotations), tt.version)
			assert.Equal(t, tt.wantEnabled, got != nil)
		})
	}
}

func TestGPUTopologyConfigEnvVars(t *testing.T) {
	tests := []struct {
		name   string
		config GPUTopologyConfig
		want   []*corev1.EnvVar
	}{
		{
			name:   "defaults",
			config: GPUTopologyConfig{},
			want:   []*corev1.EnvVar{{Name: DDGPUTopologyEnabled, Value: "true"}},
		},
		{
			name: "all settings",
			config: GPUTopologyConfig{
				AssumedTolerations: []corev1.Toleration{
					{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
					{Key: "nvidia.com/gpu", Operator: corev1.TolerationOpExists, TolerationSeconds: new(int64(30))},
				},
				KAI:                &GPUTopologyKAIConfig{NodePoolLabel: new("example.com/pool")},
				MaxDomainsPerLevel: new(int32(0)),
			},
			want: []*corev1.EnvVar{
				{Name: DDGPUTopologyEnabled, Value: "true"},
				{Name: DDGPUTopologyAssumedTolerations, Value: `[{"key":"dedicated","operator":"Equal","value":"gpu","effect":"NoSchedule"},{"key":"nvidia.com/gpu","operator":"Exists","tolerationSeconds":30}]`},
				{Name: DDGPUTopologyKAINodePoolLabel, Value: "example.com/pool"},
				{Name: DDGPUTopologyMaxDomainsPerLevel, Value: "0"},
			},
		},
		{
			name:   "empty KAI section",
			config: GPUTopologyConfig{KAI: &GPUTopologyKAIConfig{}},
			want:   []*corev1.EnvVar{{Name: DDGPUTopologyEnabled, Value: "true"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.config.EnvVars()
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
