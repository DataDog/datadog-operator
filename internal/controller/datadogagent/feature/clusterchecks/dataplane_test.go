// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package clusterchecks

import (
	"testing"

	"github.com/go-logr/zapr"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
)

func TestLogUncheckedDataPlaneConfig(t *testing.T) {
	const msg = "Setting DD_DATA_PLANE_ENABLED=false on the cluster checks runner; data_plane.enabled in the datadog.yaml ConfigMap can't be checked and is overridden. Set DD_DATA_PLANE_ENABLED in the runner env to change it."
	withDatadogYAML := func(customConfig v2alpha1.CustomConfig) *v2alpha1.DatadogAgentComponentOverride {
		return &v2alpha1.DatadogAgentComponentOverride{
			CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{v2alpha1.AgentGeneralConfigFile: customConfig},
		}
	}
	configMap := withDatadogYAML(v2alpha1.CustomConfig{ConfigMap: &v2alpha1.ConfigMapConfig{Name: "user-datadog-yaml"}})
	inline := withDatadogYAML(v2alpha1.CustomConfig{ConfigData: new("log_level: debug\n")})

	tests := []struct {
		name           string
		useRunners     bool
		runnerOverride *v2alpha1.DatadogAgentComponentOverride
		groups         []componentccr.Group
		wantLogs       int
	}{
		{name: "default runners with a ConfigMap", useRunners: true, runnerOverride: configMap, wantLogs: 1},
		{name: "default runners off", useRunners: false, runnerOverride: configMap, wantLogs: 0},
		{name: "inline datadog.yaml", useRunners: true, runnerOverride: inline, wantLogs: 0},
		{name: "group inherits the runner ConfigMap", runnerOverride: configMap, groups: []componentccr.Group{{Name: "jmx"}}, wantLogs: 1},
		{name: "group replaces the runner ConfigMap with inline config", runnerOverride: configMap, groups: []componentccr.Group{{Name: "jmx", Override: inline}}, wantLogs: 0},
		{name: "group ConfigMap", groups: []componentccr.Group{{Name: "jmx", Override: configMap}}, wantLogs: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.DebugLevel)
			f := &clusterChecksFeature{logger: zapr.NewLogger(zap.New(core)), useClusterCheckRunners: tt.useRunners}
			spec := &v2alpha1.DatadogAgentSpec{}
			if tt.runnerOverride != nil {
				spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.ClusterChecksRunnerComponentName: tt.runnerOverride,
				}
			}

			f.logUncheckedDataPlaneConfig(spec, tt.groups)

			assert.Equal(t, tt.wantLogs, logs.FilterMessage(msg).Len())
		})
	}
}
