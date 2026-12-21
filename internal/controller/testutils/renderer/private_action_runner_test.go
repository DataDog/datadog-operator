// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2026-present Datadog, Inc.

package renderer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	par "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/privateactionrunner"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
)

func TestRender_PrivateActionRunnerSharedConfigFile(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		monolithic   bool
	}{
		{name: "split with explicit enabled", config: `private_action_runner: {enabled: "false", task_concurrency: 7, actions_allowlist: []}`},
		{name: "split without explicit enabled", config: "private_action_runner: {actions_allowlist: []}"},
		{name: "monolithic", config: "private_action_runner: {enabled: true, actions_allowlist: []}", monolithic: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dda, err := LoadDDA("testdata/minimal-dda.yaml")
			require.NoError(t, err)
			dda.Annotations = map[string]string{
				featureutils.EnablePrivateActionRunnerAnnotation:     "true",
				featureutils.PrivateActionRunnerConfigDataAnnotation: tc.config,
			}
			if tc.monolithic {
				dda.Annotations[featureutils.EnablePrivateActionRunnerSplitAnnotation] = "false"
			}
			dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
					apicommon.CoreAgentContainerName: {Command: []string{"agent", "run", "--pidfile=/tmp/agent.pid"}},
				}},
			}

			objects, _, err := Render(Options{DDA: dda})
			require.NoError(t, err)
			var template *corev1.PodTemplateSpec
			var configData string
			for _, object := range objects {
				switch obj := object.(type) {
				case *appsv1.DaemonSet:
					template = &obj.Spec.Template
				case *corev1.ConfigMap:
					if obj.Name == dda.Name+"-privateactionrunner" {
						configData = obj.Data["privateactionrunner.yaml"]
					}
				}
			}
			require.NotNil(t, template)
			assert.Equal(t, tc.config, configData)

			mounts := map[apicommon.AgentContainerName]corev1.VolumeMount{}
			for _, container := range template.Spec.Containers {
				name := apicommon.AgentContainerName(container.Name)
				for _, mount := range container.VolumeMounts {
					if mount.MountPath == par.PrivateActionRunnerConfigPath {
						mounts[name] = mount
					}
				}
				if name == apicommon.CoreAgentContainerName {
					assert.Equal(t, []string{"agent", "run", "--pidfile=/tmp/agent.pid"}, container.Command)
					assert.Equal(t, []string{"-E=" + par.PrivateActionRunnerConfigPath}, container.Args)
					for _, env := range container.Env {
						assert.NotEqual(t, par.DDPAREnabled, env.Name)
						assert.NotEqual(t, par.DDPARTaskConcurrency, env.Name)
					}
				}
			}
			require.Contains(t, mounts, apicommon.CoreAgentContainerName)
			assert.Equal(t, mounts[apicommon.CoreAgentContainerName], mounts[apicommon.PrivateActionRunnerContainerName])
			assert.True(t, mounts[apicommon.CoreAgentContainerName].ReadOnly)
		})
	}
}
