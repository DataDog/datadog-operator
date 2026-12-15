// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	pkgutils "github.com/DataDog/datadog-operator/pkg/utils"
)

func newDatadogAgentSpecWithNodeAgentVersion(tag string) *v2alpha1.DatadogAgentSpec {
	return &v2alpha1.DatadogAgentSpec{
		Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.NodeAgentComponentName: {
				Image: &v2alpha1.AgentImageConfig{Tag: tag},
			},
		},
	}
}

func TestShouldRunProcessChecksInCoreAgent(t *testing.T) {
	withNodeAgentImage := func(tag string) *v2alpha1.DatadogAgentSpec {
		return &v2alpha1.DatadogAgentSpec{
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {
					Image: &v2alpha1.AgentImageConfig{Name: "agent", Tag: tag},
				},
			},
		}
	}

	for _, tt := range []struct {
		name        string
		labels      map[string]string
		annotations map[string]string
		spec        *v2alpha1.DatadogAgentSpec
		want        bool
	}{
		{name: "supported Agent version", spec: withNodeAgentImage("7.60.0"), want: true},
		{name: "unsupported Agent version", spec: withNodeAgentImage("7.59.0")},
		{
			name:        "unprofiled Windows annotation",
			annotations: map[string]string{kubernetes.ProviderAnnotationKey: kubernetes.WindowsProvider},
			spec:        withNodeAgentImage("7.83.1"),
			want:        true,
		},
		{
			name:        "Windows profile",
			labels:      map[string]string{constants.ProfileLabelKey: "windows"},
			annotations: map[string]string{kubernetes.ProviderAnnotationKey: kubernetes.WindowsProvider},
			spec:        withNodeAgentImage("7.83.1"),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Labels: tt.labels, Annotations: tt.annotations}}
			assert.Equal(t, tt.want, ShouldRunProcessChecksInCoreAgent(dda, tt.spec))
		})
	}
}

func useDogstatsd(value string) corev1.EnvVar {
	return corev1.EnvVar{Name: common.DDDogstatsdEnabled, Value: value}
}

func withNodeAgentEnv(envs ...corev1.EnvVar) *v2alpha1.DatadogAgentSpec {
	return &v2alpha1.DatadogAgentSpec{
		Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.NodeAgentComponentName: {Env: envs},
		},
	}
}

func TestCoreAgentDogstatsdDisabled(t *testing.T) {
	withCoreAgentContainerEnv := func(spec *v2alpha1.DatadogAgentSpec, envs ...corev1.EnvVar) *v2alpha1.DatadogAgentSpec {
		if spec.Override == nil {
			spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{}
		}
		if spec.Override[v2alpha1.NodeAgentComponentName] == nil {
			spec.Override[v2alpha1.NodeAgentComponentName] = &v2alpha1.DatadogAgentComponentOverride{}
		}
		spec.Override[v2alpha1.NodeAgentComponentName].Containers = map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
			apicommon.CoreAgentContainerName: {Env: envs},
		}
		return spec
	}
	withGlobalEnv := func(spec *v2alpha1.DatadogAgentSpec, envs ...corev1.EnvVar) *v2alpha1.DatadogAgentSpec {
		spec.Global = &v2alpha1.GlobalConfig{Env: envs}
		return spec
	}
	withDatadogYAML := func(spec *v2alpha1.DatadogAgentSpec, configData string) *v2alpha1.DatadogAgentSpec {
		if spec.Override == nil {
			spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{}
		}
		if spec.Override[v2alpha1.NodeAgentComponentName] == nil {
			spec.Override[v2alpha1.NodeAgentComponentName] = &v2alpha1.DatadogAgentComponentOverride{}
		}
		spec.Override[v2alpha1.NodeAgentComponentName].CustomConfigurations = map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
			v2alpha1.AgentGeneralConfigFile: {ConfigData: ptr.To(configData)},
		}
		return spec
	}

	for _, tt := range []struct {
		name string
		spec *v2alpha1.DatadogAgentSpec
		want bool
	}{
		{name: "empty spec", spec: &v2alpha1.DatadogAgentSpec{}},
		{name: "node agent env false", spec: withNodeAgentEnv(useDogstatsd("false")), want: true},
		{name: "node agent env 0", spec: withNodeAgentEnv(useDogstatsd("0")), want: true},
		{name: "node agent env FALSE", spec: withNodeAgentEnv(useDogstatsd("FALSE")), want: true},
		{name: "node agent env true", spec: withNodeAgentEnv(useDogstatsd("true"))},
		{name: "node agent env unparseable", spec: withNodeAgentEnv(useDogstatsd("nope"))},
		{name: "global env false", spec: withGlobalEnv(&v2alpha1.DatadogAgentSpec{}, useDogstatsd("false")), want: true},
		{name: "node agent env overrides global env", spec: withGlobalEnv(withNodeAgentEnv(useDogstatsd("true")), useDogstatsd("false"))},
		{name: "core agent container env false", spec: withCoreAgentContainerEnv(&v2alpha1.DatadogAgentSpec{}, useDogstatsd("false")), want: true},
		{name: "core agent container env overrides node agent env", spec: withCoreAgentContainerEnv(withNodeAgentEnv(useDogstatsd("false")), useDogstatsd("true"))},
		{name: "valueFrom can't be read", spec: withNodeAgentEnv(corev1.EnvVar{
			Name:      common.DDDogstatsdEnabled,
			ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{Key: "use-dogstatsd"}},
		})},
		{name: "valueFrom overrides a readable value", spec: withCoreAgentContainerEnv(withNodeAgentEnv(useDogstatsd("false")), corev1.EnvVar{
			Name:      common.DDDogstatsdEnabled,
			ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{Key: "use-dogstatsd"}},
		})},
		{name: "datadog.yaml use_dogstatsd false", spec: withDatadogYAML(&v2alpha1.DatadogAgentSpec{}, "use_dogstatsd: false\n"), want: true},
		{name: "datadog.yaml use_dogstatsd true", spec: withDatadogYAML(&v2alpha1.DatadogAgentSpec{}, "use_dogstatsd: true\n")},
		{name: "datadog.yaml without use_dogstatsd", spec: withDatadogYAML(&v2alpha1.DatadogAgentSpec{}, "log_level: debug\n")},
		{name: "datadog.yaml invalid", spec: withDatadogYAML(&v2alpha1.DatadogAgentSpec{}, "use_dogstatsd: [\n")},
		{name: "env overrides datadog.yaml", spec: withDatadogYAML(withNodeAgentEnv(useDogstatsd("true")), "use_dogstatsd: false\n")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, CoreAgentDogstatsdDisabled(tt.spec))
		})
	}
}

func TestIsDataPlaneEnabled(t *testing.T) {
	withDataPlaneEnabled := func(enabled bool) *v2alpha1.DatadogAgentSpec {
		return &v2alpha1.DatadogAgentSpec{
			Features: &v2alpha1.DatadogFeatures{
				DataPlane: &v2alpha1.DataPlaneFeatureConfig{Enabled: ptr.To(enabled)},
			},
		}
	}
	withNodeAgentImage := func(tag string) *v2alpha1.DatadogAgentSpec {
		return &v2alpha1.DatadogAgentSpec{
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {
					Image: &v2alpha1.AgentImageConfig{Name: "agent", Tag: tag},
				},
			},
		}
	}

	for _, tt := range []struct {
		name           string
		annotations    map[string]string
		spec           *v2alpha1.DatadogAgentSpec
		defaultEnabled bool
		want           bool
	}{
		{name: "runtime default disabled", spec: &v2alpha1.DatadogAgentSpec{}},
		{name: "runtime default enables current default Agent image at or above minimum version", spec: &v2alpha1.DatadogAgentSpec{}, defaultEnabled: true, want: true},
		{
			name: "pull policy override inherits the compatible bundled Agent version",
			spec: &v2alpha1.DatadogAgentSpec{
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{PullPolicy: new(corev1.PullAlways)}},
				},
			},
			defaultEnabled: true,
			want:           true,
		},
		{name: "runtime default does not enable older pinned Agent image", spec: withNodeAgentImage("7.83.0"), defaultEnabled: true},
		{name: "runtime default enables compatible pinned Agent image", spec: withNodeAgentImage("7.84.0"), defaultEnabled: true, want: true},
		{name: "runtime default enables compatible pinned Agent RC image", spec: withNodeAgentImage("7.84.0-rc.1"), defaultEnabled: true, want: true},
		{name: "explicit CRD enable overrides incompatible pinned Agent image", spec: func() *v2alpha1.DatadogAgentSpec {
			spec := withNodeAgentImage("7.81.0")
			spec.Features = &v2alpha1.DatadogFeatures{DataPlane: &v2alpha1.DataPlaneFeatureConfig{Enabled: ptr.To(true)}}
			return spec
		}(), defaultEnabled: true, want: true},
		{name: "legacy enable annotation", annotations: map[string]string{EnableADPAnnotation: "true"}, spec: &v2alpha1.DatadogAgentSpec{}, want: true},
		{name: "legacy disable annotation overrides runtime default", annotations: map[string]string{EnableADPAnnotation: "false"}, spec: &v2alpha1.DatadogAgentSpec{}, defaultEnabled: true},
		{name: "CRD enable overrides legacy disable", annotations: map[string]string{EnableADPAnnotation: "false"}, spec: withDataPlaneEnabled(true), defaultEnabled: true, want: true},
		{name: "CRD disable overrides legacy enable", annotations: map[string]string{EnableADPAnnotation: "true"}, spec: withDataPlaneEnabled(false), defaultEnabled: true},
		{name: "runtime default does not enable when DogStatsD is disabled in the Core Agent", spec: withNodeAgentEnv(useDogstatsd("false")), defaultEnabled: true},
		{name: "runtime default enables when DogStatsD is explicitly enabled in the Core Agent", spec: withNodeAgentEnv(useDogstatsd("true")), defaultEnabled: true, want: true},
		{name: "explicit CRD enable overrides DogStatsD disabled in the Core Agent", spec: func() *v2alpha1.DatadogAgentSpec {
			spec := withNodeAgentEnv(useDogstatsd("false"))
			spec.Features = &v2alpha1.DatadogFeatures{DataPlane: &v2alpha1.DataPlaneFeatureConfig{Enabled: ptr.To(true)}}
			return spec
		}(), defaultEnabled: true, want: true},
		{name: "legacy enable annotation overrides DogStatsD disabled in the Core Agent", annotations: map[string]string{EnableADPAnnotation: "true"}, spec: withNodeAgentEnv(useDogstatsd("false")), defaultEnabled: true, want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations}}
			assert.Equal(t, tt.want, IsDataPlaneEnabled(dda, tt.spec, tt.defaultEnabled))
		})
	}
}

func TestResolveDataPlane(t *testing.T) {
	checkRunner := map[string]string{EnableCheckRunnerAnnotation: "true"}
	withDataPlaneDogstatsd := func(enabled bool) *v2alpha1.DatadogAgentSpec {
		return &v2alpha1.DatadogAgentSpec{
			Features: &v2alpha1.DatadogFeatures{
				DataPlane: &v2alpha1.DataPlaneFeatureConfig{Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: ptr.To(enabled)}},
			},
		}
	}

	for _, tt := range []struct {
		name           string
		annotations    map[string]string
		spec           *v2alpha1.DatadogAgentSpec
		defaultEnabled bool
		want           DataPlaneDecision
	}{
		{
			name: "explicit enable is required even without an active pipeline",
			spec: func() *v2alpha1.DatadogAgentSpec {
				spec := withDataPlaneDogstatsd(false)
				spec.Features.DataPlane.Enabled = ptr.To(true)
				return spec
			}(),
			want: DataPlaneDecision{Allowed: true, Required: true, Enabled: true, Reason: "enabled by spec.features.dataPlane.enabled"},
		},
		{
			name:           "explicit disable wins over the default",
			spec:           &v2alpha1.DatadogAgentSpec{Features: &v2alpha1.DatadogFeatures{DataPlane: &v2alpha1.DataPlaneFeatureConfig{Enabled: ptr.To(false)}}},
			defaultEnabled: true,
			want:           DataPlaneDecision{Reason: "disabled by spec.features.dataPlane.enabled"},
		},
		{
			name: "default disabled",
			spec: &v2alpha1.DatadogAgentSpec{},
			want: DataPlaneDecision{Reason: "the Operator-level default is disabled"},
		},
		{
			name:           "default with an unsupported Agent version",
			spec:           newDatadogAgentSpecWithNodeAgentVersion("7.83.0"),
			defaultEnabled: true,
			want:           DataPlaneDecision{Reason: "the Operator-level default requires Agent " + DefaultDataPlaneMinAgentVersion + " or later"},
		},
		{
			name:           "default with the DogStatsD pipeline",
			spec:           &v2alpha1.DatadogAgentSpec{},
			defaultEnabled: true,
			want:           DataPlaneDecision{Allowed: true, Enabled: true, Reason: "Operator-level default with an active pipeline"},
		},
		{
			name:           "default with DogStatsD disabled in the Core Agent has no active pipeline",
			spec:           withNodeAgentEnv(useDogstatsd("false")),
			defaultEnabled: true,
			want:           DataPlaneDecision{Allowed: true, Reason: "no active pipeline"},
		},
		{
			name:           "default with the Data Plane DogStatsD pipeline disabled has no active pipeline",
			spec:           withDataPlaneDogstatsd(false),
			defaultEnabled: true,
			want:           DataPlaneDecision{Allowed: true, Reason: "no active pipeline"},
		},
		{
			name:           "default is required by the check runner with DogStatsD disabled",
			annotations:    checkRunner,
			spec:           withNodeAgentEnv(useDogstatsd("false")),
			defaultEnabled: true,
			want:           DataPlaneDecision{Allowed: true, Required: true, Enabled: true, Reason: "required by the check runner (" + EnableCheckRunnerAnnotation + ")"},
		},
		{
			name:        "check runner doesn't override an unsupported Agent version",
			annotations: checkRunner,
			spec: func() *v2alpha1.DatadogAgentSpec {
				spec := newDatadogAgentSpecWithNodeAgentVersion("7.83.0")
				spec.Override[v2alpha1.NodeAgentComponentName].Env = []corev1.EnvVar{useDogstatsd("false")}
				return spec
			}(),
			defaultEnabled: true,
			want:           DataPlaneDecision{Reason: "the Operator-level default requires Agent " + DefaultDataPlaneMinAgentVersion + " or later"},
		},
		{
			name:           "legacy disable annotation wins over the check runner",
			annotations:    map[string]string{EnableCheckRunnerAnnotation: "true", EnableADPAnnotation: "false"},
			spec:           &v2alpha1.DatadogAgentSpec{},
			defaultEnabled: true,
			want:           DataPlaneDecision{Reason: "disabled by the " + EnableADPAnnotation + " annotation"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Annotations: tt.annotations}}
			assert.Equal(t, tt.want, ResolveDataPlane(dda, tt.spec, tt.defaultEnabled))
		})
	}
}

func TestEnableConfigSyncForDirectSend(t *testing.T) {
	containers := []apicommon.AgentContainerName{
		apicommon.CoreAgentContainerName,
		apicommon.SystemProbeContainerName,
	}

	// defaultAgentIPCEnvVars returns the expected transport env var for a DDA
	// without an image override, so the expectation follows the default agent
	// version instead of breaking when it crosses the socket gate.
	defaultAgentIPCEnvVars := func() *corev1.EnvVar {
		if pkgutils.IsAboveMinVersion(images.AgentLatestVersion, AgentIPCUnixSocketMinVersion, nil) {
			return &corev1.EnvVar{Name: common.DDAgentIpcUseSocket, Value: "true"}
		}
		return &corev1.EnvVar{Name: common.DDAgentIpcPort, Value: DefaultAgentIpcPort}
	}

	t.Run("sets both env vars on every container", func(t *testing.T) {
		managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})

		EnableConfigSyncForDirectSend(managers, &v2alpha1.DatadogAgentSpec{}, containers)

		want := []*corev1.EnvVar{
			defaultAgentIPCEnvVars(),
			{Name: common.DDAgentIpcConfigRefreshInterval, Value: DefaultAgentIpcConfigRefreshInterval},
		}
		for _, container := range containers {
			assert.Equal(t, want, managers.EnvVarMgr.EnvVarsByC[container], "container %s", container)
		}
	})

	t.Run("uses the unix socket on agents that support it", func(t *testing.T) {
		managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})

		EnableConfigSyncForDirectSend(managers, newDatadogAgentSpecWithNodeAgentVersion("7.87.0"), containers)

		want := []*corev1.EnvVar{
			{Name: common.DDAgentIpcUseSocket, Value: "true"},
			{Name: common.DDAgentIpcConfigRefreshInterval, Value: DefaultAgentIpcConfigRefreshInterval},
		}
		for _, container := range containers {
			assert.Equal(t, want, managers.EnvVarMgr.EnvVarsByC[container], "container %s", container)
		}
	})

	t.Run("falls back to the port on agents without unix socket support", func(t *testing.T) {
		managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})

		EnableConfigSyncForDirectSend(managers, newDatadogAgentSpecWithNodeAgentVersion("7.86.0"), containers)

		want := []*corev1.EnvVar{
			{Name: common.DDAgentIpcPort, Value: DefaultAgentIpcPort},
			{Name: common.DDAgentIpcConfigRefreshInterval, Value: DefaultAgentIpcConfigRefreshInterval},
		}
		for _, container := range containers {
			assert.Equal(t, want, managers.EnvVarMgr.EnvVarsByC[container], "container %s", container)
		}
	})

	t.Run("keeps a user-provided value", func(t *testing.T) {
		managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
		userSocket := &corev1.EnvVar{Name: common.DDAgentIpcUseSocket, Value: "false"}
		managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, userSocket)

		EnableConfigSyncForDirectSend(managers, newDatadogAgentSpecWithNodeAgentVersion("7.87.0"), containers)

		want := []*corev1.EnvVar{
			userSocket,
			{Name: common.DDAgentIpcConfigRefreshInterval, Value: DefaultAgentIpcConfigRefreshInterval},
		}
		assert.Equal(t, want, managers.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName])
	})
}

func kubernetesActionsSpec(enabled bool, communication *v2alpha1.KubernetesActionsCommunicationConfig, clusterAgentTag string) *v2alpha1.DatadogAgentSpec {
	spec := &v2alpha1.DatadogAgentSpec{
		Features: &v2alpha1.DatadogFeatures{
			KubernetesActions: &v2alpha1.KubernetesActionsFeatureConfig{
				Enabled:       ptr.To(enabled),
				Communication: communication,
			},
		},
	}
	if clusterAgentTag != "" {
		spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.ClusterAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: clusterAgentTag}},
		}
	}
	return spec
}

func TestIsKubernetesActionsRCEnabled(t *testing.T) {
	tests := []struct {
		name string
		spec *v2alpha1.DatadogAgentSpec
		want bool
	}{
		{name: "nil spec", spec: nil, want: false},
		{name: "feature not configured", spec: &v2alpha1.DatadogAgentSpec{Features: &v2alpha1.DatadogFeatures{}}, want: false},
		{name: "feature disabled", spec: kubernetesActionsSpec(false, nil, ""), want: false},
		{name: "communication unset defaults to true", spec: kubernetesActionsSpec(true, nil, ""), want: true},
		{name: "remoteConfiguration unset defaults to true", spec: kubernetesActionsSpec(true, &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: ptr.To(true)}}, ""), want: true},
		{name: "remoteConfiguration set without enabled defaults to true", spec: kubernetesActionsSpec(true, &v2alpha1.KubernetesActionsCommunicationConfig{RemoteConfiguration: &v2alpha1.KubernetesActionsRemoteConfigurationConfig{}}, ""), want: true},
		{name: "remoteConfiguration disabled", spec: kubernetesActionsSpec(true, &v2alpha1.KubernetesActionsCommunicationConfig{RemoteConfiguration: &v2alpha1.KubernetesActionsRemoteConfigurationConfig{Enabled: ptr.To(false)}}, ""), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsKubernetesActionsRCEnabled(tt.spec))
		})
	}
}

func TestIsKubernetesActionsPAREnabled(t *testing.T) {
	par := &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: ptr.To(true)}}
	tests := []struct {
		name          string
		spec          *v2alpha1.DatadogAgentSpec
		wantRequested bool
		wantEnabled   bool
	}{
		{name: "nil spec", spec: nil},
		{name: "communication unset defaults to true", spec: kubernetesActionsSpec(true, nil, ""), wantRequested: true, wantEnabled: true},
		{name: "privateActionRunner set without enabled defaults to true", spec: kubernetesActionsSpec(true, &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{}}, ""), wantRequested: true, wantEnabled: true},
		{name: "default on a cluster agent without Kubernetes Actions support", spec: kubernetesActionsSpec(true, nil, "7.83.0"), wantRequested: true, wantEnabled: false},
		{name: "privateActionRunner disabled", spec: kubernetesActionsSpec(true, &v2alpha1.KubernetesActionsCommunicationConfig{PrivateActionRunner: &v2alpha1.KubernetesActionsPrivateActionRunnerConfig{Enabled: ptr.To(false)}}, "")},
		{name: "feature disabled", spec: kubernetesActionsSpec(false, par, "")},
		{name: "privateActionRunner enabled on the default cluster agent", spec: kubernetesActionsSpec(true, par, ""), wantRequested: true, wantEnabled: true},
		{name: "privateActionRunner enabled at the minimum cluster agent version", spec: kubernetesActionsSpec(true, par, "7.84.0"), wantRequested: true, wantEnabled: true},
		{name: "privateActionRunner enabled on a cluster agent without Kubernetes Actions support", spec: kubernetesActionsSpec(true, par, "7.83.0"), wantRequested: true, wantEnabled: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantRequested, IsKubernetesActionsPARRequested(tt.spec))
			assert.Equal(t, tt.wantEnabled, IsKubernetesActionsPAREnabled(tt.spec))
		})
	}
}

func TestDecodeStrictJSON(t *testing.T) {
	type config struct {
		Enabled *bool `json:"enabled,omitempty"`
	}
	for _, tc := range []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "valid", raw: `{"enabled":true}`},
		{name: "empty object", raw: `{}`},
		{name: "unknown field", raw: `{"enable":true}`, wantErr: true},
		{name: "wrong type", raw: `{"enabled":"yes"}`, wantErr: true},
		{name: "second JSON value", raw: `{} {}`, wantErr: true},
		{name: "trailing garbage", raw: `{} x`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := DecodeStrictJSON(tc.raw, &config{})
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
