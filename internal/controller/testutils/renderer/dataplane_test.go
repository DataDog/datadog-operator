// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package renderer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

// TestRender_DataPlaneEnabledEnv checks DD_DATA_PLANE_ENABLED on every workload that runs the Core Agent, through the
// full reconcile, so that the order of defaults, global settings, features and overrides is the real one. The Agent
// defaults `data_plane.enabled` to true in its Linux image, so the Operator must say false wherever no Agent Data
// Plane runs next to the Core Agent, unless the user set the variable.
func TestRender_DataPlaneEnabledEnv(t *testing.T) {
	userEnv := []corev1.EnvVar{{Name: common.DDDataPlaneEnabled, Value: "true"}}
	const unset = "<unset>"

	for _, tt := range []struct {
		name    string
		ddaFile string
		mutate  func(*v2alpha1.DatadogAgent)
		// wantNode is the value on the node Agent's Core Agent container (or the single container).
		wantNode string
		// wantRunner is the value on the cluster checks runner; empty when the fixture has no runner.
		wantRunner string
	}{
		{
			name:       "optimized strategy, Data Plane off",
			ddaFile:    "testdata/comprehensive-dda.yaml",
			wantNode:   "false",
			wantRunner: "false",
		},
		{
			name:    "optimized strategy, Data Plane on",
			ddaFile: "testdata/comprehensive-dda.yaml",
			mutate: func(dda *v2alpha1.DatadogAgent) {
				dda.Spec.Features.DataPlane = &v2alpha1.DataPlaneFeatureConfig{Enabled: new(true)}
			},
			wantNode:   "true",
			wantRunner: "false",
		},
		{
			name:    "user sets it in spec.global.env",
			ddaFile: "testdata/comprehensive-dda.yaml",
			mutate: func(dda *v2alpha1.DatadogAgent) {
				dda.Spec.Global.Env = append(dda.Spec.Global.Env, userEnv...)
			},
			wantNode:   "true",
			wantRunner: "true",
		},
		{
			name:    "user sets it on the node Agent's Core Agent container",
			ddaFile: "testdata/comprehensive-dda.yaml",
			mutate: func(dda *v2alpha1.DatadogAgent) {
				nodeAgentOverride(dda).Containers = map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
					apicommon.CoreAgentContainerName: {Env: userEnv},
				}
			},
			wantNode:   "true",
			wantRunner: "false",
		},
		{
			name:    "user sets it on the cluster checks runner",
			ddaFile: "testdata/comprehensive-dda.yaml",
			mutate: func(dda *v2alpha1.DatadogAgent) {
				componentOverride(dda, v2alpha1.ClusterChecksRunnerComponentName).Env = userEnv
			},
			wantNode:   "false",
			wantRunner: "true",
		},
		{
			name:    "user sets data_plane.enabled in the inline custom datadog.yaml",
			ddaFile: "testdata/comprehensive-dda.yaml",
			mutate: func(dda *v2alpha1.DatadogAgent) {
				customConfig := map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
					v2alpha1.AgentGeneralConfigFile: {ConfigData: new("data_plane:\n  enabled: true\n")},
				}
				nodeAgentOverride(dda).CustomConfigurations = customConfig
				componentOverride(dda, v2alpha1.ClusterChecksRunnerComponentName).CustomConfigurations = customConfig
			},
			wantNode:   unset,
			wantRunner: unset,
		},
		{
			name:    "old Agents get the explicit false too",
			ddaFile: "testdata/comprehensive-dda.yaml",
			mutate: func(dda *v2alpha1.DatadogAgent) {
				nodeAgentOverride(dda).Image = &v2alpha1.AgentImageConfig{Tag: "7.71.0"}
				componentOverride(dda, v2alpha1.ClusterChecksRunnerComponentName).Image = &v2alpha1.AgentImageConfig{Tag: "7.71.0"}
			},
			wantNode:   "false",
			wantRunner: "false",
		},
		{
			name:     "single container strategy, Data Plane off",
			ddaFile:  "testdata/single-container-dda.yaml",
			wantNode: "false",
		},
		{
			name:    "single container strategy, user sets it on the single container",
			ddaFile: "testdata/single-container-dda.yaml",
			mutate: func(dda *v2alpha1.DatadogAgent) {
				nodeAgentOverride(dda).Containers = map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
					apicommon.UnprivilegedSingleAgentContainerName: {Env: userEnv},
				}
			},
			wantNode: "true",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dda, err := LoadDDA(tt.ddaFile)
			require.NoError(t, err)
			pinImageTags(dda)
			if dda.Spec.Features == nil {
				dda.Spec.Features = &v2alpha1.DatadogFeatures{}
			}
			if tt.mutate != nil {
				tt.mutate(dda)
			}

			objects, _, err := Render(Options{DDA: dda})
			require.NoError(t, err)

			var node *appsv1.DaemonSet
			var runner *appsv1.Deployment
			for _, object := range objects {
				switch o := object.(type) {
				case *appsv1.DaemonSet:
					node = o
				case *appsv1.Deployment:
					if o.Labels[apicommon.AgentDeploymentComponentLabelKey] == constants.DefaultClusterChecksRunnerResourceSuffix {
						runner = o
					}
				}
			}

			require.NotNil(t, node, "node Agent workload must be produced")
			coreName := string(apicommon.CoreAgentContainerName)
			if tt.ddaFile == "testdata/single-container-dda.yaml" {
				coreName = string(apicommon.UnprivilegedSingleAgentContainerName)
			}
			var coreFound bool
			for _, c := range node.Spec.Template.Spec.Containers {
				if c.Name == coreName {
					coreFound = true
					assert.Equal(t, tt.wantNode, dataPlaneEnabledValue(c, unset), "node Agent container %s", c.Name)
				}
			}
			require.True(t, coreFound, "node Agent container %s must be produced", coreName)

			if tt.wantRunner == "" {
				assert.Nil(t, runner)
				return
			}
			require.NotNil(t, runner, "cluster checks runner must be produced")
			require.Len(t, runner.Spec.Template.Spec.Containers, 1)
			assert.Equal(t, tt.wantRunner, dataPlaneEnabledValue(runner.Spec.Template.Spec.Containers[0], unset), "cluster checks runner")
		})
	}
}

func dataPlaneEnabledValue(c corev1.Container, unset string) string {
	value := unset
	for _, env := range c.Env {
		if env.Name == common.DDDataPlaneEnabled {
			value = env.Value
		}
	}
	return value
}

func nodeAgentOverride(dda *v2alpha1.DatadogAgent) *v2alpha1.DatadogAgentComponentOverride {
	return componentOverride(dda, v2alpha1.NodeAgentComponentName)
}

func componentOverride(dda *v2alpha1.DatadogAgent, name v2alpha1.ComponentName) *v2alpha1.DatadogAgentComponentOverride {
	if dda.Spec.Override == nil {
		dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{}
	}
	if dda.Spec.Override[name] == nil {
		dda.Spec.Override[name] = &v2alpha1.DatadogAgentComponentOverride{}
	}
	return dda.Spec.Override[name]
}
