// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2026-present Datadog, Inc.

package privateactionrunner

import (
	"strconv"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	pkgutils "github.com/DataDog/datadog-operator/pkg/utils"
)

func Test_privateActionRunnerFeature_Configure(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		wantFunc    func(t *testing.T, reqComp feature.RequiredComponents)
	}{
		{
			name:        "feature not enabled (no annotation)",
			annotations: nil,
			wantFunc: func(t *testing.T, reqComp feature.RequiredComponents) {
				assert.False(t, reqComp.Agent.IsEnabled())
			},
		},
		{
			name: "feature enabled via annotation",
			annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled": "true",
			},
			wantFunc: func(t *testing.T, reqComp feature.RequiredComponents) {
				assert.True(t, reqComp.Agent.IsEnabled())
				assert.Contains(t, reqComp.Agent.Containers, apicommon.CoreAgentContainerName)
				assert.Contains(t, reqComp.Agent.Containers, apicommon.PrivateActionRunnerContainerName)
			},
		},
		{
			name: "feature explicitly disabled via annotation",
			annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled": "false",
			},
			wantFunc: func(t *testing.T, reqComp feature.RequiredComponents) {
				assert.False(t, reqComp.Agent.IsEnabled())
				assert.False(t, reqComp.ClusterAgent.IsEnabled())
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := buildPrivateActionRunnerFeature(nil)
			dda := &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: tt.annotations,
				},
			}
			reqComp := f.Configure(
				dda,
				&v2alpha1.DatadogAgentSpec{},
				nil,
			)
			tt.wantFunc(t, reqComp)
		})
	}
}

func Test_privateActionRunnerFeature_MirrorNodePARSetting(t *testing.T) {
	tests := []struct {
		name           string
		annotation     string
		configData     string
		featureEnabled *bool
		split          bool
		want           string
	}{
		{name: "default config", annotation: "true", want: "true"},
		{name: "enabled in custom config", annotation: "true", configData: "private_action_runner: {enabled: true}", want: "true"},
		{name: "disabled in custom config", annotation: "true", configData: "private_action_runner: {enabled: false}", want: "false"},
		{name: "quoted enablement", annotation: "true", configData: `private_action_runner: {enabled: "true"}`, want: "true"},
		{name: "enablement omitted from custom config", annotation: "true", configData: "private_action_runner: {self_enroll: true}"},
		{name: "split mode defaults to enabled", annotation: "true", split: true, configData: "private_action_runner: {self_enroll: true}", want: "true"},
		{name: "split mode honors explicit disablement", annotation: "true", split: true, configData: "private_action_runner: {enabled: false}", want: "false"},
		{name: "feature disabled", annotation: "false", configData: "private_action_runner: {enabled: true}"},
		{name: "spec enables node PAR", featureEnabled: new(true), want: "true"},
		{name: "spec disables node PAR", featureEnabled: new(false), want: "false"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			annotations := map[string]string{
				featureutils.EnablePrivateActionRunnerAnnotation:      tt.annotation,
				featureutils.EnablePrivateActionRunnerSplitAnnotation: strconv.FormatBool(tt.split),
			}
			if tt.configData != "" {
				annotations[featureutils.PrivateActionRunnerConfigDataAnnotation] = tt.configData
			}
			dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Name: "test-dda", Annotations: annotations}}
			if tt.featureEnabled != nil {
				dda.Spec.Features = &v2alpha1.DatadogFeatures{
					PrivateActionRunner: &v2alpha1.PrivateActionRunnerFeatureConfig{
						NodeAgent: &v2alpha1.PrivateActionRunnerComponentConfig{Enabled: tt.featureEnabled},
					},
				}
			}
			f := buildPrivateActionRunnerFeature(nil)
			f.Configure(dda, &dda.Spec, nil)

			managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
			require.NoError(t, f.ManageNodeAgent(managers))
			var env []*corev1.EnvVar
			for _, candidate := range managers.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName] {
				if candidate.Name == DDPAREnabled {
					env = append(env, candidate)
				}
			}
			if tt.want == "" {
				assert.Empty(t, env)
			} else {
				assert.Equal(t, []*corev1.EnvVar{{Name: DDPAREnabled, Value: tt.want}}, env)
			}
		})
	}
}

func Test_privateActionRunnerFeature_ManageNodeAgent(t *testing.T) {
	f := buildPrivateActionRunnerFeature(nil)
	dda := &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dda",
			Namespace: "default",
			Annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled":       "true",
				"agent.datadoghq.com/private-action-runner-split-enabled": "false",
				"agent.datadoghq.com/private-action-runner-configdata": `private_action_runner:
    enabled: true
    private_key: some-key
    urn: urn:dd:apps:on-prem-runner:us1:1:runner-abc
    actions_allowlist:
        - com.datadoghq.script.testConnection
        - com.datadoghq.kubernetes.core.listPod`,
			},
		},
	}
	f.Configure(dda, &v2alpha1.DatadogAgentSpec{}, nil)

	// Create test managers
	podTmpl := corev1.PodTemplateSpec{}
	managers := fake.NewPodTemplateManagers(t, podTmpl)

	// Call ManageNodeAgent
	err := f.ManageNodeAgent(managers)
	assert.NoError(t, err)

	// Verify volumes (1 configmap + 3 host volumes)
	volumes := managers.VolumeMgr.Volumes
	assert.Len(t, volumes, 4)
	assert.Equal(t, "test-dda-privateactionrunner-config", volumes[0].Name, "Volume name should match")
	assert.NotNil(t, volumes[0].VolumeSource.ConfigMap, "Volume should be a ConfigMap volume")
	assert.Equal(t, "test-dda-privateactionrunner", volumes[0].VolumeSource.ConfigMap.Name, "ConfigMap name should match")

	volumeNames := make(map[string]bool)
	for _, v := range volumes {
		volumeNames[v.Name] = true
	}
	assert.True(t, volumeNames[common.ProcdirVolumeName])
	assert.True(t, volumeNames[common.OSReleaseFileVolumeName])
	assert.True(t, volumeNames[hostVarLogVolumeName])

	// Verify volume mounts (1 configmap + 3 host mounts)
	volumeMounts := managers.VolumeMountMgr.VolumeMountsByC[apicommon.PrivateActionRunnerContainerName]
	assert.Len(t, volumeMounts, 4)
	mount := volumeMounts[0]
	assert.Equal(t, "test-dda-privateactionrunner-config", mount.Name, "Mount name should match")
	assert.Equal(t, "/etc/datadog-agent/privateactionrunner.yaml", mount.MountPath, "Mount path should be the hardcoded path")
	assert.Equal(t, "privateactionrunner.yaml", mount.SubPath, "SubPath should mount the file directly")
	assert.True(t, mount.ReadOnly, "Mount should be read-only")

	mountNames := make(map[string]bool)
	for _, m := range volumeMounts {
		mountNames[m.Name] = true
	}
	assert.True(t, mountNames[common.ProcdirVolumeName])
	assert.True(t, mountNames[common.OSReleaseFileVolumeName])
	assert.True(t, mountNames[hostVarLogVolumeName])

	// Verify host mounts are read-only
	for _, m := range volumeMounts {
		if m.Name == common.ProcdirVolumeName || m.Name == common.OSReleaseFileVolumeName || m.Name == hostVarLogVolumeName {
			assert.True(t, m.ReadOnly, "mount %s should be read-only", m.Name)
		}
	}

	// Verify NET_RAW capability
	capabilities := managers.SecurityContextMgr.CapabilitiesByC[apicommon.PrivateActionRunnerContainerName]
	assert.Contains(t, capabilities, corev1.Capability("NET_RAW"))

	coreMount := managers.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName]
	require.Len(t, coreMount, 1)
	assert.Equal(t, corePrivateActionRunnerFileName, coreMount[0].SubPath)
}

func Test_privateActionRunnerFeature_ManageNodeAgentSplitMode(t *testing.T) {
	dda := &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dda",
			Namespace: "default",
			Annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled": "true",
				"agent.datadoghq.com/private-action-runner-configdata": `private_action_runner:
  enabled: true
  task_concurrency: 7
`,
			},
		},
		Spec: v2alpha1.DatadogAgentSpec{
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {
					Image: &v2alpha1.AgentImageConfig{Tag: "7.84.0"},
				},
			},
		},
	}
	f := buildPrivateActionRunnerFeature(nil)
	f.Configure(dda, &dda.Spec, nil)

	gracePeriod := int64(30)
	managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: &gracePeriod,
			Containers: []corev1.Container{
				{
					Name:    string(apicommon.PrivateActionRunnerContainerName),
					Command: []string{"privateactionrunner", "run"},
					Args:    []string{"-c=/etc/datadog-agent/datadog.yaml"},
				},
			},
		},
	})

	require.NoError(t, f.ManageNodeAgent(managers))

	parContainer := managers.PodTemplateSpec().Spec.Containers[0]
	assert.Equal(t, []string{privateActionRunnerEntrypoint}, parContainer.Command)
	assert.Empty(t, parContainer.Args)
	require.NotNil(t, parContainer.ReadinessProbe)
	require.NotNil(t, parContainer.ReadinessProbe.Exec)
	assert.Equal(t, []string{privateActionRunnerProbe}, parContainer.ReadinessProbe.Exec.Command)
	assert.Equal(t, privateActionRunnerGracePeriod, *managers.PodTemplateSpec().Spec.TerminationGracePeriodSeconds)

	var runVolumeFound bool
	for _, volume := range managers.VolumeMgr.Volumes {
		if volume.Name == privateActionRunnerRunVolumeName {
			runVolumeFound = true
			require.NotNil(t, volume.EmptyDir)
		}
	}
	assert.True(t, runVolumeFound)

	var runMountFound bool
	for _, mount := range managers.VolumeMountMgr.VolumeMountsByC[apicommon.PrivateActionRunnerContainerName] {
		if mount.Name == privateActionRunnerRunVolumeName {
			runMountFound = true
			assert.Equal(t, privateActionRunnerRunPath, mount.MountPath)
		}
	}
	assert.True(t, runMountFound)

	coreMounts := managers.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName]
	require.Len(t, coreMounts, 1)
	assert.Equal(t, corePrivateActionRunnerFileName, coreMounts[0].SubPath)
	coreEnvs := managers.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
	assert.ElementsMatch(t, []*corev1.EnvVar{
		{Name: DDPAREnabled, Value: "true"},
		{Name: "DD_PRIVATE_ACTION_RUNNER_SPLIT_ENABLED", Value: "true"},
	}, coreEnvs)

	envs := managers.EnvVarMgr.EnvVarsByC[apicommon.PrivateActionRunnerContainerName]
	assert.Contains(t, envs, &corev1.EnvVar{Name: "DD_PRIVATE_ACTION_RUNNER_SPLIT_ENABLED", Value: "true"})
	assert.Contains(t, envs, &corev1.EnvVar{Name: "DD_PRIVATE_ACTION_RUNNER_EXTRA_CONFIG_PATH", Value: PrivateActionRunnerConfigPath})
	assert.Contains(t, envs, &corev1.EnvVar{Name: "DD_PM_SOCKET_PATH", Value: privateActionRunnerSocketPath})
}

func TestManageNodeAgentMirrorsPARSettings(t *testing.T) {
	for _, split := range []string{"true", "false"} {
		t.Run("split="+split, func(t *testing.T) {
			const taskConcurrency = "DD_PRIVATE_ACTION_RUNNER_TASK_CONCURRENCY"
			implicitRef := corev1.ResourceFieldSelector{Resource: "limits.cpu", Divisor: resource.MustParse("1m")}
			explicitRef := corev1.ResourceFieldSelector{ContainerName: "renamed-core", Resource: "requests.cpu"}
			const configData = `private_action_runner:
  enabled: false
  enabled: true
  actions_allowlist: []
  Private_Key: runner-only
  credentials: {values: {token: {value: runner-only}}}
  credentials.values: {example: {value: runner-only}}
  identity_file_path: runner-only
  identity_secret_name: runner-only
  opms_extra_headers: {Authorization: runner-only}
  urn: runner-only
  split_enabled: true
  task_concurrency: 7
  skip_connection_creation: true
PRIVATE_ACTION_RUNNER.OPMS_EXTRA_HEADERS.Authorization: runner-only
private_action_runner.par_dd_url: https://runner-only.example
private_action_runner.task_timeout_seconds: 30
api_key: runner-only
`
			dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{
				Name: "datadog", Namespace: "default",
				Annotations: map[string]string{
					featureutils.EnablePrivateActionRunnerAnnotation:      "true",
					featureutils.EnablePrivateActionRunnerSplitAnnotation: split,
					featureutils.PrivateActionRunnerConfigDataAnnotation:  configData,
				},
			}}
			nodeOverride := &v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{Tag: "7.84.0"},
				Env:   []corev1.EnvVar{{Name: DDPARTaskTimeoutSeconds, Value: "60"}},
				Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
					apicommon.CoreAgentContainerName: {
						Args: []string{"--cfgpath=/etc/datadog-agent"},
						Name: new("renamed-core"),
					},
					apicommon.PrivateActionRunnerContainerName: {
						Name: new("renamed-runner"),
						Env: []corev1.EnvVar{
							{Name: taskConcurrency, ValueFrom: &corev1.EnvVarSource{ResourceFieldRef: implicitRef.DeepCopy()}},
							{Name: DDPARHTTPTimeoutSeconds, ValueFrom: &corev1.EnvVarSource{ResourceFieldRef: explicitRef.DeepCopy()}},
							{Name: DDPARTaskTimeoutSeconds, Value: "45"},
							{Name: "DD_PRIVATE_ACTION_RUNNER_SKIP_CONNECTION_CREATION", Value: "true"},
							{Name: "DD_PRIVATE_ACTION_RUNNER_CREDENTIALS_VALUES", Value: "runner-only"},
							{Name: DDPARHTTPAllowlist, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Key: "allowlist"}}},
						},
					},
				},
			}
			dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: nodeOverride,
			}
			f := buildPrivateActionRunnerFeature(nil).(*privateActionRunnerFeature)
			f.Configure(dda, &dda.Spec, nil)

			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, v2alpha1.AddToScheme(scheme))
			resources := feature.NewResourceManagers(store.NewStore(dda, &store.StoreOptions{Scheme: scheme}))
			require.NoError(t, f.ManageDependencies(resources))
			cm, found := resources.Store().Get(kubernetes.ConfigMapKind, dda.Namespace, f.getConfigMapName())
			require.True(t, found)
			data := cm.(*corev1.ConfigMap).Data
			assert.Equal(t, configData, data[privateActionRunnerFileName])
			assert.YAMLEq(t, "private_action_runner: {enabled: true, actions_allowlist: [], skip_connection_creation: true, task_concurrency: 7, task_timeout_seconds: 30}", data[corePrivateActionRunnerFileName])

			template := &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
				{Name: string(apicommon.CoreAgentContainerName), Command: []string{"agent", "run"}},
				{Name: string(apicommon.PrivateActionRunnerContainerName)},
			}}}
			template.Annotations = map[string]string{}
			managers := feature.NewPodTemplateManagers(template)
			require.NoError(t, f.ManageNodeAgent(managers))
			assert.Contains(t, template.Spec.Containers[0].Env, corev1.EnvVar{Name: DDPARTaskTimeoutSeconds, Value: "45"})
			for _, env := range nodeOverride.Env {
				managers.EnvVar().AddEnvVar(&env)
			}
			for i := range template.Spec.Containers {
				container := &template.Spec.Containers[i]
				name := apicommon.AgentContainerName(container.Name)
				override := nodeOverride.Containers[name]
				for _, env := range override.Env {
					managers.EnvVar().AddEnvVarToContainer(name, &env)
				}
				container.Args = override.Args
				container.Name = *override.Name
			}
			core, runner := template.Spec.Containers[0], template.Spec.Containers[1]
			assert.Equal(t, []string{"--cfgpath=/etc/datadog-agent"}, core.Args)
			assert.Equal(t, []string{"agent", "run", "-E=" + corePrivateActionRunnerConfigPath}, core.Command)
			assert.Contains(t, core.Env, corev1.EnvVar{Name: DDPARTaskTimeoutSeconds, Value: "60"})
			assert.Contains(t, core.Env, corev1.EnvVar{Name: "DD_PRIVATE_ACTION_RUNNER_SKIP_CONNECTION_CREATION", Value: "true"})
			for _, env := range core.Env {
				assert.NotContains(t, []string{DDPARHTTPAllowlist, "DD_PRIVATE_ACTION_RUNNER_CREDENTIALS_VALUES"}, env.Name)
			}
			assert.Contains(t, runner.Env, corev1.EnvVar{Name: "DD_PRIVATE_ACTION_RUNNER_CREDENTIALS_VALUES", Value: "runner-only"})
			assert.Contains(t, runner.Env, corev1.EnvVar{Name: taskConcurrency, ValueFrom: &corev1.EnvVarSource{ResourceFieldRef: &implicitRef}})
			mirroredRef := implicitRef
			mirroredRef.ContainerName = runner.Name
			assert.Contains(t, core.Env, corev1.EnvVar{Name: taskConcurrency, ValueFrom: &corev1.EnvVarSource{ResourceFieldRef: &mirroredRef}})
			assert.Contains(t, core.Env, corev1.EnvVar{Name: DDPARHTTPTimeoutSeconds, ValueFrom: &corev1.EnvVarSource{ResourceFieldRef: &explicitRef}})
		})
	}
}

func TestManageNodeAgentMirrorsPAREnvReferences(t *testing.T) {
	const sharedName = "PAR_TIMEOUT"
	sharedLiteral := corev1.EnvVar{Name: sharedName, Value: "45"}
	tests := []struct {
		name             string
		value            string
		sharedEnv        []corev1.EnvVar
		coreOverrides    []corev1.EnvVar
		runnerOverrides  []corev1.EnvVar
		defaultRunnerEnv []corev1.EnvVar
		want             *string
	}{
		{
			name:      "resolves a shared literal",
			value:     "$(PAR_TIMEOUT)",
			sharedEnv: []corev1.EnvVar{sharedLiteral},
			want:      new("45"),
		},
		{
			name:  "preserves an escaped reference",
			value: "$$(PAR_TIMEOUT)",
			want:  new("$$(PAR_TIMEOUT)"),
		},
		{
			name:  "skips a missing shared variable",
			value: "$(PAR_TIMEOUT)",
		},
		{
			name:      "skips a reference embedded in a string",
			value:     "prefix-$(PAR_TIMEOUT)",
			sharedEnv: []corev1.EnvVar{sharedLiteral},
		},
		{
			name:  "skips a secret-backed shared variable",
			value: "$(PAR_TIMEOUT)",
			sharedEnv: []corev1.EnvVar{{
				Name:      sharedName,
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Key: "timeout"}},
			}},
		},
		{
			name:            "skips a shared variable shadowed by the runner",
			value:           "$(PAR_TIMEOUT)",
			sharedEnv:       []corev1.EnvVar{sharedLiteral},
			runnerOverrides: []corev1.EnvVar{{Name: sharedName, Value: "60"}},
		},
		{
			name:          "leaves an explicit Core override in control",
			value:         "$(PAR_TIMEOUT)",
			sharedEnv:     []corev1.EnvVar{sharedLiteral},
			coreOverrides: []corev1.EnvVar{{Name: DDPARTaskTimeoutSeconds, Value: "60"}},
		},
		{
			name:             "skips a reference overriding a default runner entry",
			value:            "$(PAR_TIMEOUT)",
			sharedEnv:        []corev1.EnvVar{sharedLiteral},
			defaultRunnerEnv: []corev1.EnvVar{{Name: DDPARTaskTimeoutSeconds, Value: "30"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Name: "datadog"}}
			dda.Spec.Features = &v2alpha1.DatadogFeatures{
				PrivateActionRunner: &v2alpha1.PrivateActionRunnerFeatureConfig{Enabled: new(true)},
			}
			dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {
					Env: tt.sharedEnv,
					Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
						apicommon.CoreAgentContainerName: {Env: tt.coreOverrides},
						apicommon.PrivateActionRunnerContainerName: {Env: append(tt.runnerOverrides,
							corev1.EnvVar{Name: DDPARTaskTimeoutSeconds, Value: tt.value})},
					},
				},
			}
			template := &corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{
					{Name: string(apicommon.CoreAgentContainerName)},
					{Name: string(apicommon.PrivateActionRunnerContainerName), Env: tt.defaultRunnerEnv},
				}},
			}
			f := buildPrivateActionRunnerFeature(nil)
			f.Configure(dda, &dda.Spec, nil)
			require.NoError(t, f.ManageNodeAgent(feature.NewPodTemplateManagers(template)))

			var mirrored *string
			for _, env := range template.Spec.Containers[0].Env {
				if env.Name == DDPARTaskTimeoutSeconds {
					mirrored = &env.Value
				}
			}
			assert.Equal(t, tt.want, mirrored)
		})
	}
}

func Test_privateActionRunnerFeature_ManageNodeAgentMonolithicMode(t *testing.T) {
	dda := &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-dda",
			Namespace: "default",
			Annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled":       "true",
				"agent.datadoghq.com/private-action-runner-split-enabled": "false",
			},
		},
	}
	f := buildPrivateActionRunnerFeature(nil)
	f.Configure(dda, &dda.Spec, nil)

	command := []string{"privateactionrunner", "run"}
	args := []string{"-c=/etc/datadog-agent/datadog.yaml"}
	gracePeriod := int64(30)
	managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: &gracePeriod,
			Containers: []corev1.Container{{
				Name:    string(apicommon.PrivateActionRunnerContainerName),
				Command: command,
				Args:    args,
			}},
		},
	})

	require.NoError(t, f.ManageNodeAgent(managers))

	parContainer := managers.PodTemplateSpec().Spec.Containers[0]
	assert.Equal(t, command, parContainer.Command)
	assert.Equal(t, args, parContainer.Args)
	assert.Nil(t, parContainer.ReadinessProbe)
	assert.Equal(t, gracePeriod, *managers.PodTemplateSpec().Spec.TerminationGracePeriodSeconds)
	assert.Empty(t, managers.EnvVarMgr.EnvVarsByC[apicommon.PrivateActionRunnerContainerName])
	for _, volume := range managers.VolumeMgr.Volumes {
		assert.NotEqual(t, privateActionRunnerRunVolumeName, volume.Name)
	}
}

func Test_privateActionRunnerFeature_SplitModeSelection(t *testing.T) {
	tests := []struct {
		name       string
		tag        string
		annotation string
		wantSplit  bool
	}{
		{name: "default image", wantSplit: true},
		{name: "old agent", tag: "7.83.0"},
		{name: "old agent with explicit enable", tag: "7.83.0", annotation: "true"},
		{name: "minimum version", tag: "7.84.0", wantSplit: true},
		{name: "prerelease", tag: "7.84.0-rc.1", wantSplit: true},
		{name: "unknown version", tag: "dev-private-action-runner-5705e0d8", wantSplit: true},
		{name: "explicit enable", tag: "7.84.0", annotation: "true", wantSplit: true},
		{name: "explicit opt-out", tag: "7.84.0", annotation: "false"},
		{name: "unknown version with opt-out", tag: "dev", annotation: "false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-dda",
					Annotations: map[string]string{
						"agent.datadoghq.com/private-action-runner-enabled": "true",
					},
				},
			}
			if tt.annotation != "" {
				dda.Annotations["agent.datadoghq.com/private-action-runner-split-enabled"] = tt.annotation
			}
			if tt.tag != "" {
				dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: tt.tag}},
				}
			}
			f := buildPrivateActionRunnerFeature(nil).(*privateActionRunnerFeature)
			f.Configure(dda, &dda.Spec, nil)
			assert.Equal(t, tt.wantSplit, f.splitEnabled)
		})
	}
}

func Test_privateActionRunnerFeature_SplitModeImageOverrides(t *testing.T) {
	tests := []struct {
		name           string
		image          v2alpha1.AgentImageConfig
		experimental   string
		wantVersion    string
		wantMonolithic bool
	}{
		{
			name:         "older PAR override",
			image:        v2alpha1.AgentImageConfig{Tag: "7.84.0"},
			experimental: `{"private-action-runner":{"tag":"7.83.0"}}`,
			wantVersion:  "7.83.0", wantMonolithic: true,
		},
		{
			name:         "newer PAR override",
			image:        v2alpha1.AgentImageConfig{Tag: "7.83.0"},
			experimental: `{"private-action-runner":{"tag":"7.84.0"}}`,
			wantVersion:  "7.84.0",
		},
		{
			name:         "full image name takes precedence over tag",
			image:        v2alpha1.AgentImageConfig{Tag: "7.84.0"},
			experimental: `{"private-action-runner":{"name":"example.com/agent:7.83.0","tag":"7.84.0"}}`,
			wantVersion:  "7.83.0", wantMonolithic: true,
		},
		{
			name:         "name-only override inherits component tag",
			image:        v2alpha1.AgentImageConfig{Tag: "7.84.0"},
			experimental: `{"private-action-runner":{"name":"custom-agent"}}`,
			wantVersion:  "7.84.0",
		},
		{
			name:         "unrelated container override",
			image:        v2alpha1.AgentImageConfig{Tag: "7.83.0"},
			experimental: `{"agent":{"tag":"7.84.0"}}`,
			wantVersion:  "7.83.0", wantMonolithic: true,
		},
		{
			name:         "malformed override is ignored",
			image:        v2alpha1.AgentImageConfig{Tag: "7.84.0"},
			experimental: `not-json`,
			wantVersion:  "7.84.0",
		},
		{
			name:         "unknown PAR version is allowed",
			image:        v2alpha1.AgentImageConfig{Tag: "7.84.0"},
			experimental: `{"private-action-runner":{"tag":"dev"}}`,
			wantVersion:  "dev",
		},
		{
			name:           "partial component override inherits default version",
			image:          v2alpha1.AgentImageConfig{PullPolicy: new(corev1.PullAlways)},
			wantVersion:    images.AgentLatestVersion,
			wantMonolithic: !pkgutils.IsAboveMinVersion(images.AgentLatestVersion, privateActionRunnerSplitMinVersion, new(false)),
		},
		{
			name:         "partial component override with newer PAR",
			image:        v2alpha1.AgentImageConfig{PullPolicy: new(corev1.PullAlways)},
			experimental: `{"private-action-runner":{"tag":"7.84.0"}}`,
			wantVersion:  "7.84.0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-dda",
					Annotations: map[string]string{
						"agent.datadoghq.com/private-action-runner-enabled":      "true",
						"experimental.agent.datadoghq.com/image-override-config": tt.experimental,
					},
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {Image: &tt.image},
					},
				},
			}
			f := buildPrivateActionRunnerFeature(nil)
			f.Configure(dda, &dda.Spec, nil)
			managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name:    string(apicommon.PrivateActionRunnerContainerName),
					Image:   images.GetLatestAgentImage(),
					Command: []string{"privateactionrunner", "run"},
				}}},
			})

			err := f.ManageNodeAgent(managers)
			require.NoError(t, err)
			if tt.wantMonolithic {
				assert.Equal(t, []string{"privateactionrunner", "run"}, managers.PodTemplateSpec().Spec.Containers[0].Command)
			} else {
				assert.Equal(t, []string{privateActionRunnerEntrypoint}, managers.PodTemplateSpec().Spec.Containers[0].Command)
			}

			container := &managers.PodTemplateSpec().Spec.Containers[0]
			container.Image = images.OverrideAgentImage(container.Image, &tt.image)
			experimental.ApplyExperimentalOverrides(logr.Discard(), dda, managers)
			assert.Equal(t, tt.wantVersion, images.FromString(container.Image).Version())
		})
	}
}

// Test_privateActionRunnerFeature_ProfileDDAI_ConfigMapNames verifies that when PAR is
// enabled on a profile DDAI (whose name differs from the parent DDA), the ConfigMaps are
// named after the DDA (not the DDAI) so all profile DDAIs share the same ConfigMap.
func Test_privateActionRunnerFeature_ProfileDDAI_ConfigMapNames(t *testing.T) {
	testScheme := runtime.NewScheme()
	_ = corev1.AddToScheme(testScheme)
	_ = v2alpha1.AddToScheme(testScheme)

	// Simulate a profile DDAI: name differs from parent DDA, but DDA name is in the label.
	profileDDAI := &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "compute-nodeless-200m-v2",
			Namespace: "default",
			Labels: map[string]string{
				apicommon.DatadogAgentNameLabelKey: "datadog-agent",
			},
			Annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled":         "true",
				"cluster-agent.datadoghq.com/private-action-runner-enabled": "true",
			},
		},
	}

	f := buildPrivateActionRunnerFeature(nil)
	f.Configure(profileDDAI, &v2alpha1.DatadogAgentSpec{}, nil)

	storeOptions := &store.StoreOptions{Scheme: testScheme}
	resourceManagers := feature.NewResourceManagers(store.NewStore(profileDDAI, storeOptions))
	err := f.ManageDependencies(resourceManagers)
	require.NoError(t, err)

	// Node agent ConfigMap must use the DDA name so all DDAIs share the same ConfigMap.
	_, found := resourceManagers.Store().Get(kubernetes.ConfigMapKind, "default", "datadog-agent-privateactionrunner")
	assert.True(t, found, "node agent ConfigMap should use DDA name, not profile DDAI name")
	_, wrongFound := resourceManagers.Store().Get(kubernetes.ConfigMapKind, "default", "compute-nodeless-200m-v2-privateactionrunner")
	assert.False(t, wrongFound, "node agent ConfigMap must NOT use profile DDAI name")

	// Cluster agent ConfigMap must use the DDA name for the same reason.
	_, caFound := resourceManagers.Store().Get(kubernetes.ConfigMapKind, "default", "datadog-agent-clusteragent-privateactionrunner")
	assert.True(t, caFound, "cluster agent ConfigMap should use DDA name, not profile DDAI name")
	_, caWrongFound := resourceManagers.Store().Get(kubernetes.ConfigMapKind, "default", "compute-nodeless-200m-v2-clusteragent-privateactionrunner")
	assert.False(t, caWrongFound, "cluster agent ConfigMap must NOT use profile DDAI name")
}

func Test_privateActionRunnerFeature_ID(t *testing.T) {
	f := buildPrivateActionRunnerFeature(nil)
	assert.Equal(t, string(feature.PrivateActionRunnerIDType), string(f.ID()))
}

func Test_privateActionRunnerFeature_ConfigMapContent(t *testing.T) {
	testScheme := runtime.NewScheme()
	_ = corev1.AddToScheme(testScheme)
	_ = v2alpha1.AddToScheme(testScheme)

	tests := []struct {
		name            string
		annotations     map[string]string
		expectConfigMap bool
		expectedYAML    string
	}{
		{
			name: "feature disabled",
			annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled": "false",
			},
			expectConfigMap: false,
		},
		{
			name: "enabled without configdata - uses default",
			annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled": "true",
			},
			expectConfigMap: true,
			expectedYAML:    defaultConfigData,
		},
		{
			name: "enabled with configdata - passes through directly",
			annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled": "true",
				"agent.datadoghq.com/private-action-runner-configdata": `private_action_runner:
    private_key: some-key
    urn: urn:dd:apps:on-prem-runner:us1:1:runner-abc
    self_enroll: false
    actions_allowlist:
        - com.datadoghq.script.testConnection
        - com.datadoghq.script.enrichScript`,
			},
			expectConfigMap: true,
			expectedYAML: `private_action_runner:
    private_key: some-key
    urn: urn:dd:apps:on-prem-runner:us1:1:runner-abc
    self_enroll: false
    actions_allowlist:
        - com.datadoghq.script.testConnection
        - com.datadoghq.script.enrichScript`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := buildPrivateActionRunnerFeature(nil)
			dda := &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "test-dda",
					Namespace:   "default",
					Annotations: tt.annotations,
				},
			}
			f.Configure(dda, &v2alpha1.DatadogAgentSpec{}, nil)

			storeOptions := &store.StoreOptions{
				Scheme: testScheme,
			}
			resourceManagers := feature.NewResourceManagers(store.NewStore(dda, storeOptions))

			err := f.ManageDependencies(resourceManagers)
			require.NoError(t, err)

			if !tt.expectConfigMap {
				// Verify no ConfigMap was created
				_, found := resourceManagers.Store().Get(kubernetes.ConfigMapKind, "default", "test-dda-privateactionrunner")
				assert.False(t, found, "ConfigMap should not be created when feature is disabled")
				return
			}

			// Verify ConfigMap was created
			configMapName := "test-dda-privateactionrunner"
			cm, found := resourceManagers.Store().Get(kubernetes.ConfigMapKind, "default", configMapName)
			require.True(t, found, "ConfigMap should be created")
			require.NotNil(t, cm)

			configMap, ok := cm.(*corev1.ConfigMap)
			require.True(t, ok, "Object should be a ConfigMap")
			assert.Equal(t, configMapName, configMap.Name, "ConfigMap name should match")
			assert.Equal(t, "default", configMap.Namespace, "Namespace should match")
			require.Contains(t, configMap.Data, "privateactionrunner.yaml", "ConfigMap must contain privateactionrunner.yaml")

			yamlContent := configMap.Data["privateactionrunner.yaml"]

			// Verify content matches expected
			assert.Equal(t, tt.expectedYAML, yamlContent, "ConfigMap content should match expected output")

			assert.Empty(t, configMap.Annotations)
		})
	}
}

func Test_privateActionRunnerFeature_ConfigureClusterAgent(t *testing.T) {
	tests := []struct {
		name                      string
		annotations               map[string]string
		kubernetesActions         *v2alpha1.KubernetesActionsFeatureConfig
		clusterAgentTag           string
		wantClusterAgentEnabled   bool
		wantNodeAgentEnabled      bool
		wantK8sRemediationEnabled bool
		wantSelfEnroll            bool
		expectedClusterConfigData string
	}{
		{
			name:                    "cluster agent not enabled (no annotation)",
			annotations:             nil,
			wantClusterAgentEnabled: false,
			wantNodeAgentEnabled:    false,
		},
		{
			name: "cluster agent enabled via annotation",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-enabled": "true",
			},
			wantClusterAgentEnabled:   true,
			wantNodeAgentEnabled:      false,
			expectedClusterConfigData: defaultConfigData,
		},
		{
			name: "cluster agent enabled with custom config",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-enabled": "true",
				"cluster-agent.datadoghq.com/private-action-runner-configdata": `private_action_runner:
  enabled: true
  self_enroll: true
  identity_secret_name: my-custom-secret`,
			},
			wantClusterAgentEnabled: true,
			wantNodeAgentEnabled:    false,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  self_enroll: true
  identity_secret_name: my-custom-secret`,
		},
		{
			name: "cluster agent explicitly disabled",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-enabled": "false",
			},
			wantClusterAgentEnabled: false,
			wantNodeAgentEnabled:    false,
		},
		{
			name: "annotation true but config says enabled false - should force enable",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-enabled": "true",
				"cluster-agent.datadoghq.com/private-action-runner-configdata": `private_action_runner:
  enabled: false
  self_enroll: true
  identity_secret_name: my-secret`,
			},
			wantClusterAgentEnabled:   true,
			wantNodeAgentEnabled:      false,
			expectedClusterConfigData: "", // Don't validate config fields since Enabled is forced to true
		},
		{
			name: "both node and cluster agent enabled",
			annotations: map[string]string{
				"agent.datadoghq.com/private-action-runner-enabled":         "true",
				"cluster-agent.datadoghq.com/private-action-runner-enabled": "true",
				"cluster-agent.datadoghq.com/private-action-runner-configdata": `private_action_runner:
  enabled: true
  self_enroll: false
  urn: urn:dd:apps:on-prem-runner:us1:1:runner-xyz`,
			},
			wantClusterAgentEnabled: true,
			wantNodeAgentEnabled:    true,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  self_enroll: false
  urn: urn:dd:apps:on-prem-runner:us1:1:runner-xyz`,
		},
		{
			name: "k8s remediation annotation enabled",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-enabled":                 "true",
				"cluster-agent.datadoghq.com/private-action-runner-k8s-remediation-enabled": "true",
			},
			wantClusterAgentEnabled:   true,
			wantNodeAgentEnabled:      false,
			wantK8sRemediationEnabled: true,
			expectedClusterConfigData: defaultConfigData,
		},
		{
			name: "k8s remediation annotation disabled",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-enabled":                 "true",
				"cluster-agent.datadoghq.com/private-action-runner-k8s-remediation-enabled": "false",
			},
			wantClusterAgentEnabled:   true,
			wantNodeAgentEnabled:      false,
			wantK8sRemediationEnabled: false,
			expectedClusterConfigData: defaultConfigData,
		},
		{
			name: "cluster agent enabled by kubernetes actions PAR communication",
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled:       new(true),
				Communication: &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: new(true)}},
			},
			wantClusterAgentEnabled:   true,
			wantSelfEnroll:            true,
			expectedClusterConfigData: kubernetesActionsDefaultConfigData,
		},
		{
			name: "kubernetes actions PAR communication keeps annotation config data",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-configdata": `private_action_runner:
  enabled: true
  self_enroll: true
  identity_secret_name: my-custom-secret`,
			},
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled:       new(true),
				Communication: &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: new(true)}},
			},
			wantClusterAgentEnabled: true,
			wantSelfEnroll:          true,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  self_enroll: true
  identity_secret_name: my-custom-secret`,
		},
		{
			name: "kubernetes actions enables the cluster agent runner by default",
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled: new(true),
			},
			wantClusterAgentEnabled:   true,
			wantSelfEnroll:            true,
			expectedClusterConfigData: kubernetesActionsDefaultConfigData,
		},
		{
			name: "kubernetes actions with PAR communication disabled does not enable cluster agent runner",
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled:       new(true),
				Communication: &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: new(false)}},
			},
			wantClusterAgentEnabled: false,
		},
		{
			// Kubernetes Actions requires Cluster Agent 7.84.0: do not provision an orphan
			// runner, ConfigMap and RBAC for an older Cluster Agent.
			name: "kubernetes actions PAR communication ignored on a cluster agent without Kubernetes Actions support",
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled:       new(true),
				Communication: &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: new(true)}},
			},
			clusterAgentTag:         "7.83.0",
			wantClusterAgentEnabled: false,
		},
		{
			name: "kubernetes actions PAR communication enables the runner at the minimum cluster agent version",
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled:       new(true),
				Communication: &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: new(true)}},
			},
			clusterAgentTag:           "7.84.0",
			wantClusterAgentEnabled:   true,
			wantSelfEnroll:            true,
			expectedClusterConfigData: kubernetesActionsDefaultConfigData,
		},
		{
			name: "invalid annotation config data leaves cluster agent unconfigured",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-enabled":    "true",
				"cluster-agent.datadoghq.com/private-action-runner-configdata": "private_action_runner: [",
			},
			wantClusterAgentEnabled: false,
		},
		{
			name: "kubernetes actions keeps annotation-enabled default config data",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-enabled": "true",
			},
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled: new(true),
			},
			wantClusterAgentEnabled:   true,
			expectedClusterConfigData: defaultConfigData,
		},
		{
			name: "kubernetes actions with invalid annotation config data leaves cluster agent unconfigured",
			annotations: map[string]string{
				"cluster-agent.datadoghq.com/private-action-runner-configdata": "private_action_runner: [",
			},
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled: new(true),
			},
			wantClusterAgentEnabled: false,
		},
		{
			name: "kubernetes actions PAR communication ignored when feature disabled",
			kubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled:       new(false),
				Communication: &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: new(true)}},
			},
			wantClusterAgentEnabled: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := buildPrivateActionRunnerFeature(nil)
			dda := &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: tt.annotations,
				},
			}
			ddaSpec := &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{KubernetesActions: tt.kubernetesActions},
			}
			if tt.clusterAgentTag != "" {
				ddaSpec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.ClusterAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: tt.clusterAgentTag}},
				}
			}
			reqComp := f.Configure(dda, ddaSpec, nil)

			assert.Equal(t, tt.wantClusterAgentEnabled, reqComp.ClusterAgent.IsEnabled())
			assert.Equal(t, tt.wantNodeAgentEnabled, reqComp.Agent.IsEnabled())

			parFeat, ok := f.(*privateActionRunnerFeature)
			require.True(t, ok)
			// Legacy configuration errors are logged, not surfaced to dependency management.
			require.NoError(t, parFeat.configErr)
			if !tt.wantClusterAgentEnabled {
				assert.Nil(t, reqComp.ClusterAgent.IsRequired)
			}

			// Check if cluster config is set correctly
			if tt.wantClusterAgentEnabled {
				assert.NotNil(t, parFeat.clusterConfig, "clusterConfig should not be nil when enabled")
				assert.True(t, parFeat.clusterConfig.Enabled, "clusterConfig.Enabled should be true")
				assert.NotEmpty(t, parFeat.clusterConfigData, "clusterConfigData should not be empty when enabled")

				// Validate the raw config data matches expected
				if tt.expectedClusterConfigData != "" {
					assert.Equal(t, tt.expectedClusterConfigData, parFeat.clusterConfigData)
				}
				if tt.wantSelfEnroll {
					assert.Equal(t, new(true), parFeat.clusterConfig.SelfEnroll, "clusterConfig.SelfEnroll should be true")
				}
			} else {
				assert.Nil(t, parFeat.clusterConfig, "clusterConfig should be nil when not enabled")
			}

			assert.Equal(t, tt.wantK8sRemediationEnabled, parFeat.k8sRemediationEnabled, "k8sRemediationEnabled should match")
		})
	}
}

func Test_privateActionRunnerFeature_ManageClusterAgent_ConfigMap(t *testing.T) {
	testScheme := runtime.NewScheme()
	_ = corev1.AddToScheme(testScheme)
	_ = v2alpha1.AddToScheme(testScheme)

	tests := []struct {
		name                      string
		configData                string
		expectedClusterConfigData string
		expectedRBACSecretName    string
		kubernetesActions         bool
		k8sRemediation            bool
	}{
		{
			name: "self-enroll with identity secret",
			configData: `private_action_runner:
  enabled: true
  self_enroll: true
  identity_secret_name: my-par-identity`,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  self_enroll: true
  identity_secret_name: my-par-identity`,
			expectedRBACSecretName: "my-par-identity",
		},
		{
			name: "manual enrollment with URN and private key",
			configData: `private_action_runner:
  enabled: true
  self_enroll: false
  urn: urn:dd:apps:on-prem-runner:us1:1:runner-abc
  private_key: my-secret-key
  identity_secret_name: par-secret`,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  self_enroll: false
  urn: urn:dd:apps:on-prem-runner:us1:1:runner-abc
  private_key: my-secret-key
  identity_secret_name: par-secret`,
		},
		{
			name: "with actions allowlist",
			configData: `private_action_runner:
  enabled: true
  self_enroll: true
  actions_allowlist:
    - com.datadoghq.http.request
    - com.datadoghq.kubernetes.core.listPod
    - com.datadoghq.traceroute`,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  self_enroll: true
  actions_allowlist:
    - com.datadoghq.http.request
    - com.datadoghq.kubernetes.core.listPod
    - com.datadoghq.traceroute`,
			expectedRBACSecretName: defaultIdentitySecretName,
		},
		{
			name:                      "default config (minimal)",
			configData:                defaultConfigData,
			expectedClusterConfigData: defaultConfigData,
			expectedRBACSecretName:    defaultIdentitySecretName,
		},
		{
			name:                      "no configdata annotation",
			expectedClusterConfigData: defaultConfigData,
			expectedRBACSecretName:    defaultIdentitySecretName,
		},
		{
			name:                      "kubernetes actions uses the Agent identity secret default",
			kubernetesActions:         true,
			expectedClusterConfigData: "private_action_runner:\n    enabled: true\n    self_enroll: true\n",
			expectedRBACSecretName:    "private-action-runner-identity",
		},
		{
			name:              "kubernetes actions respects an explicit legacy identity secret",
			kubernetesActions: true,
			configData: `private_action_runner:
  enabled: true
  identity_secret_name: datadog-private-action-runner-identity`,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  identity_secret_name: datadog-private-action-runner-identity`,
			expectedRBACSecretName: "datadog-private-action-runner-identity",
		},
		{
			name: "file storage with omitted self-enroll",
			configData: `private_action_runner:
  enabled: true
  identity_use_k8s_secret: false`,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  identity_use_k8s_secret: false`,
		},
		{
			name:           "file storage with explicit self-enroll preserves remediation RBAC",
			k8sRemediation: true,
			configData: `private_action_runner:
  enabled: true
  self_enroll: true
  identity_use_k8s_secret: false`,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  self_enroll: true
  identity_use_k8s_secret: false`,
		},
		{
			name: "explicit Kubernetes storage with omitted self-enroll",
			configData: `private_action_runner:
  enabled: true
  identity_use_k8s_secret: true`,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  identity_use_k8s_secret: true`,
			expectedRBACSecretName: defaultIdentitySecretName,
		},
		{
			name: "omitted self-enroll with custom identity secret",
			configData: `private_action_runner:
  enabled: true
  identity_secret_name: custom-par-identity`,
			expectedClusterConfigData: `private_action_runner:
  enabled: true
  identity_secret_name: custom-par-identity`,
			expectedRBACSecretName: "custom-par-identity",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := buildPrivateActionRunnerFeature(nil)
			dda := &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-dda",
					Namespace: "default",
					Annotations: map[string]string{
						"cluster-agent.datadoghq.com/private-action-runner-enabled": "true",
					},
				},
			}
			if tt.configData != "" {
				dda.Annotations["cluster-agent.datadoghq.com/private-action-runner-configdata"] = tt.configData
			}
			if tt.k8sRemediation {
				dda.Annotations["cluster-agent.datadoghq.com/private-action-runner-k8s-remediation-enabled"] = "true"
			}
			ddaSpec := &v2alpha1.DatadogAgentSpec{}
			if tt.kubernetesActions {
				delete(dda.Annotations, "cluster-agent.datadoghq.com/private-action-runner-enabled")
				ddaSpec.Features = &v2alpha1.DatadogFeatures{
					KubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{Enabled: new(true)},
				}
			}
			f.Configure(dda, ddaSpec, nil)

			// Create store and resource managers for ConfigMap creation
			storeOptions := &store.StoreOptions{
				Scheme: testScheme,
			}
			resourceManagers := feature.NewResourceManagers(store.NewStore(dda, storeOptions))

			// Call ManageDependencies to create the ConfigMap
			err := f.ManageDependencies(resourceManagers)
			require.NoError(t, err)

			// Verify ConfigMap was created with correct data
			cm, found := resourceManagers.Store().Get(kubernetes.ConfigMapKind, "default", "test-dda-clusteragent-privateactionrunner")
			require.True(t, found, "ConfigMap should be created")
			require.NotNil(t, cm)

			configMap, ok := cm.(*corev1.ConfigMap)
			require.True(t, ok, "Object should be a ConfigMap")
			assert.Equal(t, "test-dda-clusteragent-privateactionrunner", configMap.Name)
			assert.Equal(t, "default", configMap.Namespace)
			require.Contains(t, configMap.Data, "privateactionrunner.yaml", "ConfigMap must contain privateactionrunner.yaml")

			// Verify the ConfigMap contains the expected config data
			yamlContent := configMap.Data["privateactionrunner.yaml"]
			assert.Equal(t, tt.expectedClusterConfigData, yamlContent, "ConfigMap content should match expected")

			role, roleFound := resourceManagers.Store().Get(kubernetes.RolesKind, "default", "test-dda-private-action-runner")
			binding, bindingFound := resourceManagers.Store().Get(kubernetes.RoleBindingKind, "default", "test-dda-private-action-runner")
			clusterRole, clusterRoleFound := resourceManagers.Store().Get(kubernetes.ClusterRolesKind, "", "test-dda-private-action-runner")
			_, clusterBindingFound := resourceManagers.Store().Get(kubernetes.ClusterRoleBindingKind, "", "test-dda-private-action-runner")
			require.Equal(t, tt.k8sRemediation, clusterRoleFound, "remediation ClusterRole")
			require.Equal(t, tt.k8sRemediation, clusterBindingFound, "remediation ClusterRoleBinding")
			if tt.k8sRemediation {
				assert.Equal(t, getK8sRemediationPolicyRules(), clusterRole.(*rbacv1.ClusterRole).Rules)
			}
			wantRBAC := tt.expectedRBACSecretName != ""
			require.Equal(t, wantRBAC, roleFound, "enrollment Role")
			require.Equal(t, wantRBAC, bindingFound, "enrollment RoleBinding")
			if wantRBAC {
				assert.Equal(t, getClusterAgentRBACPolicyRules(tt.expectedRBACSecretName), role.(*rbacv1.Role).Rules)
				roleBinding := binding.(*rbacv1.RoleBinding)
				assert.Equal(t, rbacv1.RoleRef{
					APIGroup: rbacv1.GroupName,
					Kind:     "Role",
					Name:     "test-dda-private-action-runner",
				}, roleBinding.RoleRef)
				assert.Equal(t, []rbacv1.Subject{{
					Kind:      "ServiceAccount",
					Name:      "test-dda-cluster-agent",
					Namespace: "default",
				}}, roleBinding.Subjects)
			}

			// Create test managers with a container
			podTmpl := corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name: string(apicommon.ClusterAgentContainerName),
						},
					},
				},
			}
			managers := fake.NewPodTemplateManagers(t, podTmpl)

			// Call ManageClusterAgent
			err = f.ManageClusterAgent(managers)
			assert.NoError(t, err)

			// Verify volume was added
			volumes := managers.VolumeMgr.Volumes
			assert.Len(t, volumes, 1, "Expected 1 volume to be added")
			assert.Equal(t, "test-dda-privateactionrunner-config", volumes[0].Name)
			assert.NotNil(t, volumes[0].ConfigMap)
			assert.Equal(t, "test-dda-clusteragent-privateactionrunner", volumes[0].ConfigMap.Name)

			// Verify volume mount was added
			volumeMounts := managers.VolumeMountMgr.VolumeMountsByC[apicommon.ClusterAgentContainerName]
			assert.Len(t, volumeMounts, 1, "Expected 1 volume mount to be added")
			assert.Equal(t, "test-dda-privateactionrunner-config", volumeMounts[0].Name)
			assert.Equal(t, "/etc/datadog-agent/privateactionrunner.yaml", volumeMounts[0].MountPath)
			assert.Equal(t, "privateactionrunner.yaml", volumeMounts[0].SubPath)
			assert.True(t, volumeMounts[0].ReadOnly)

			// Verify container args were modified (ENTRYPOINT=/entrypoint.sh stays in Command, CMD goes in Args)
			podTemplate := managers.PodTemplateSpec()
			containerFound := false
			for _, container := range podTemplate.Spec.Containers {
				if container.Name == string(apicommon.ClusterAgentContainerName) {
					containerFound = true
					assert.NotEmpty(t, container.Args, "Container args should be set")
					assert.Contains(t, container.Args, "datadog-cluster-agent")
					assert.Contains(t, container.Args, "start")
					assert.Contains(t, container.Args, "-E=/etc/datadog-agent/privateactionrunner.yaml", "Container args should contain -E flag")
					break
				}
			}
			assert.True(t, containerFound, "Cluster agent container should be found")

			assert.Empty(t, managers.AnnotationMgr.Annotations)
		})
	}
}
