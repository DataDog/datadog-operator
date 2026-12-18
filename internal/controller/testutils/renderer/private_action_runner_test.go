// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2026-present Datadog, Inc.

package renderer

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/privateactionrunner"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

func TestRender_PrivateActionRunnerEnvReferences(t *testing.T) {
	dda, err := LoadDDA("testdata/minimal-dda.yaml")
	require.NoError(t, err)
	dda.Spec.Features = &v2alpha1.DatadogFeatures{
		PrivateActionRunner: &v2alpha1.PrivateActionRunnerFeatureConfig{Enabled: new(true)},
	}
	const (
		timeout     = privateactionrunner.DDPARTaskTimeoutSeconds
		concurrency = privateactionrunner.DDPARTaskConcurrency
		allowlist   = privateactionrunner.DDPARHTTPAllowlist
		logFile     = "DD_PRIVATE_ACTION_RUNNER_LOG_FILE"
		escaped     = "DD_PRIVATE_ACTION_RUNNER_IDLE_TIMEOUT_SECONDS"
		shadowed    = "DD_PRIVATE_ACTION_RUNNER_HTTP_TIMEOUT_SECONDS"
	)
	dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
		v2alpha1.NodeAgentComponentName: {
			Env: []corev1.EnvVar{
				{Name: "PAR_TIMEOUT", Value: "45"},
				{Name: "PAR_HTTP_TIMEOUT", Value: "30"},
				{Name: "PAR_SECRET", ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "par"}, Key: "secret"},
				}},
			},
			Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
				apicommon.CoreAgentContainerName: {Env: []corev1.EnvVar{{Name: concurrency, Value: "$(PAR_TIMEOUT)"}}},
				apicommon.PrivateActionRunnerContainerName: {Env: []corev1.EnvVar{
					{Name: "RUNNER_ONLY", Value: "/var/log/par.log"},
					{Name: "PAR_HTTP_TIMEOUT", Value: "60"},
					{Name: timeout, Value: "$(PAR_TIMEOUT)"},
					{Name: concurrency, Value: "$(PAR_TIMEOUT)"},
					{Name: allowlist, Value: "$(PAR_SECRET)"},
					{Name: logFile, Value: "$(RUNNER_ONLY)"},
					{Name: escaped, Value: "$$(PAR_TIMEOUT)"},
					{Name: shadowed, Value: "$(PAR_HTTP_TIMEOUT)"},
				}},
			},
		},
	}

	objects, _, err := Render(Options{DDA: dda})
	require.NoError(t, err)
	envByContainer := make(map[string]map[string]string)
	var coreOrder []string
	for _, object := range objects {
		if ds, ok := object.(*appsv1.DaemonSet); ok {
			for _, container := range ds.Spec.Template.Spec.Containers {
				envByContainer[container.Name] = make(map[string]string)
				for _, env := range container.Env {
					envByContainer[container.Name][env.Name] = env.Value
					if container.Name == string(apicommon.CoreAgentContainerName) {
						coreOrder = append(coreOrder, env.Name)
					}
				}
			}
		}
	}
	core := envByContainer[string(apicommon.CoreAgentContainerName)]
	runner := envByContainer[string(apicommon.PrivateActionRunnerContainerName)]
	assert.Equal(t, "45", core[timeout])
	assert.Equal(t, "$(PAR_TIMEOUT)", runner[timeout])
	assert.Equal(t, "$(PAR_TIMEOUT)", core[concurrency])
	assert.Less(t, slices.Index(coreOrder, "PAR_TIMEOUT"), slices.Index(coreOrder, concurrency))
	assert.Equal(t, "$$(PAR_TIMEOUT)", core[escaped])
	assert.NotContains(t, core, allowlist)
	assert.NotContains(t, core, logFile)
	assert.NotContains(t, core, shadowed)
}

func TestRender_PrivateActionRunnerConfigMapChecksum(t *testing.T) {
	dda, err := LoadDDA("testdata/minimal-dda.yaml")
	require.NoError(t, err)
	par := &v2alpha1.PrivateActionRunnerFeatureConfig{Enabled: new(true)}
	dda.Spec.Features = &v2alpha1.DatadogFeatures{PrivateActionRunner: par}

	renderChecksum := func() string {
		t.Helper()
		objects, _, err := Render(Options{DDA: dda.DeepCopy()})
		require.NoError(t, err)
		for _, object := range objects {
			if ds, ok := object.(*appsv1.DaemonSet); ok {
				checksum := ds.Spec.Template.Annotations[constants.ConfigMapsChecksumAnnotationKey]
				require.NotEmpty(t, checksum)
				return checksum
			}
		}
		t.Fatal("node Agent DaemonSet was not rendered")
		return ""
	}

	before := renderChecksum()
	par.ActionsAllowlist = new([]string{"com.example.test"})
	assert.NotEqual(t, before, renderChecksum())
}
