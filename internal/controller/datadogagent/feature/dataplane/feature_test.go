// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package dataplane

import (
	"testing"

	"github.com/go-logr/zapr"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	corev1 "k8s.io/api/core/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/override"
	"github.com/DataDog/datadog-operator/pkg/testutils"
)

func Test_dataPlaneFeature(t *testing.T) {
	dataPlaneEnabledEnvVar := &corev1.EnvVar{
		Name:  common.DDDataPlaneEnabled,
		Value: "true",
	}
	dataPlaneDisabledEnvVar := &corev1.EnvVar{
		Name:  common.DDDataPlaneEnabled,
		Value: "false",
	}
	// wantDataPlaneDisabled checks that the Core Agent is told explicitly that the Data Plane is off.
	wantDataPlaneDisabled := func(msg string) *test.ComponentTest {
		return test.NewDefaultComponentTest().WithWantFunc(
			func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				mgr := mgrInterface.(*fake.PodTemplateManagers)
				assert.Equal(t, []*corev1.EnvVar{dataPlaneDisabledEnvVar}, mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName], msg)
				assert.Empty(t, mgr.EnvVarMgr.EnvVarsByC[apicommon.AgentDataPlaneContainerName], "the Agent Data Plane container should not be configured when Data Plane is disabled")
			},
		)
	}
	// wantNoDataPlaneConfig checks that the Core Agent is left alone.
	wantNoDataPlaneConfig := func(msg string) *test.ComponentTest {
		return test.NewDefaultComponentTest().WithWantFunc(
			func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				mgr := mgrInterface.(*fake.PodTemplateManagers)
				assert.Empty(t, mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName], msg)
			},
		)
	}
	dataPlaneDogstatsdEnabledEnvVar := &corev1.EnvVar{
		Name:  common.DDDataPlaneDogstatsdEnabled,
		Value: "true",
	}
	dataPlaneRemoteAgentEnabledEnvVar := &corev1.EnvVar{
		Name:  common.DDDataPlaneRemoteAgentEnabled,
		Value: "true",
	}
	dataPlaneUseNewConfigStreamEndpointEnvVar := &corev1.EnvVar{
		Name:  common.DDDataPlaneUseNewConfigStreamEndpoint,
		Value: "true",
	}

	tests := test.FeatureTestSuite{
		{
			Name: "data plane disabled (default)",
			DDA: testutils.NewDatadogAgentBuilder().
				BuildWithDefaults(),
			WantConfigure: true,
			Agent:         wantDataPlaneDisabled("DD_DATA_PLANE_ENABLED should be false when the Operator-level default is disabled"),
		},
		{
			Name: "data plane disabled when the Agent is too old for the Operator-level default",
			DDA: testutils.NewDatadogAgentBuilder().
				WithNodeAgentImage("agent:7.83.0").
				BuildWithDefaults(),
			FeatureOptions: &feature.Options{
				DefaultDataPlaneEnabled: true,
			},
			WantConfigure: true,
			Agent:         wantDataPlaneDisabled("DD_DATA_PLANE_ENABLED should be false when the Agent version keeps the Operator-level default from enabling Data Plane"),
		},
		{
			Name: "data plane disabled when it has no active pipeline",
			DDA: testutils.NewDatadogAgentBuilder().
				WithDataPlaneDogstatsdEnabled(false).
				BuildWithDefaults(),
			FeatureOptions: &feature.Options{
				DefaultDataPlaneEnabled: true,
			},
			WantConfigure: true,
			Agent:         wantDataPlaneDisabled("DD_DATA_PLANE_ENABLED should be false when the Data Plane has no active pipeline"),
		},
		{
			Name: "data plane disabled on any Agent version",
			DDA: testutils.NewDatadogAgentBuilder().
				WithNodeAgentImage("agent:7.71.0").
				BuildWithDefaults(),
			WantConfigure: true,
			Agent:         wantDataPlaneDisabled("DD_DATA_PLANE_ENABLED should be false whatever the Agent version"),
		},
		{
			Name: "data plane disabled with a datadog.yaml ConfigMap",
			DDA: testutils.NewDatadogAgentBuilder().
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
						v2alpha1.AgentGeneralConfigFile: {ConfigMap: &v2alpha1.ConfigMapConfig{Name: "user-datadog-yaml"}},
					},
				}).
				BuildWithDefaults(),
			WantConfigure: true,
			Agent:         wantDataPlaneDisabled("DD_DATA_PLANE_ENABLED should be false when the datadog.yaml ConfigMap can't be checked"),
		},
		{
			Name: "data plane disabled leaves data_plane.enabled from the custom datadog.yaml alone",
			DDA: testutils.NewDatadogAgentBuilder().
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
						v2alpha1.AgentGeneralConfigFile: {ConfigData: new("data_plane:\n  enabled: true\n")},
					},
				}).
				BuildWithDefaults(),
			WantConfigure: false,
			Agent:         wantNoDataPlaneConfig("DD_DATA_PLANE_ENABLED should not override data_plane.enabled from the custom datadog.yaml"),
		},
		{
			Name: "data plane enabled by feature default",
			DDA: testutils.NewDatadogAgentBuilder().
				BuildWithDefaults(),
			FeatureOptions: &feature.Options{
				DefaultDataPlaneEnabled: true,
			},
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(
				func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
					mgr := mgrInterface.(*fake.PodTemplateManagers)
					agentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
					assert.Contains(t, agentEnvVars, dataPlaneEnabledEnvVar, "DD_DATA_PLANE_ENABLED should be set when Data Plane is enabled by the feature default")

					adpEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.AgentDataPlaneContainerName]
					assert.Contains(t, adpEnvVars, dataPlaneRemoteAgentEnabledEnvVar, "DD_DATA_PLANE_REMOTE_AGENT_ENABLED should be set on Agent Data Plane when Data Plane is enabled by the feature default")
					assert.Contains(t, adpEnvVars, dataPlaneUseNewConfigStreamEndpointEnvVar, "DD_DATA_PLANE_USE_NEW_CONFIG_STREAM_ENDPOINT should be set on Agent Data Plane when Data Plane is enabled by the feature default")

					dda := testutils.NewDatadogAgentBuilder().BuildWithDefaults()
					requiredComponents := buildDataPlaneFeature(&feature.Options{DefaultDataPlaneEnabled: true}).Configure(dda, &dda.Spec, dda.Status.RemoteConfigConfiguration)
					assert.Contains(t, requiredComponents.Agent.Containers, apicommon.AgentDataPlaneContainerName, "Agent Data Plane should be a required Agent component when Data Plane is enabled by the feature default")
				},
			),
		},
		{
			Name: "data plane enabled by feature default with single container strategy",
			DDA: testutils.NewDatadogAgentBuilder().
				WithSingleContainerStrategy(true).
				WithDataPlaneDogstatsdEnabled(true).
				WithNodeAgentImage("agent:7.84.0-rc.5").
				BuildWithDefaults(),
			FeatureOptions: &feature.Options{
				DefaultDataPlaneEnabled: true,
			},
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(
				func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
					mgr := mgrInterface.(*fake.PodTemplateManagers)
					singleAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.UnprivilegedSingleAgentContainerName]
					assert.ElementsMatch(t, []*corev1.EnvVar{
						dataPlaneEnabledEnvVar,
						dataPlaneDogstatsdEnabledEnvVar,
						dataPlaneRemoteAgentEnabledEnvVar,
						dataPlaneUseNewConfigStreamEndpointEnvVar,
					}, singleAgentEnvVars, "all Data Plane interaction flags should be set on the shared single Agent container")
					assert.Empty(t, mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName], "single container strategy should not mutate the Core Agent container")
					assert.Empty(t, mgr.EnvVarMgr.EnvVarsByC[apicommon.AgentDataPlaneContainerName], "single container strategy should not mutate the Agent Data Plane container")
				},
			),
		},
		{
			Name: "data plane explicitly disabled via CRD overrides feature default",
			DDA: testutils.NewDatadogAgentBuilder().
				WithDataPlaneEnabled(false).
				BuildWithDefaults(),
			FeatureOptions: &feature.Options{
				DefaultDataPlaneEnabled: true,
			},
			WantConfigure: true,
			Agent:         wantDataPlaneDisabled("DD_DATA_PLANE_ENABLED should be false when the CRD explicitly disables Data Plane"),
		},
		{
			Name: "data plane disabled via legacy annotation overrides feature default",
			DDA: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{
					utils.EnableADPAnnotation: "false",
				}).
				BuildWithDefaults(),
			FeatureOptions: &feature.Options{
				DefaultDataPlaneEnabled: true,
			},
			WantConfigure: true,
			Agent:         wantDataPlaneDisabled("DD_DATA_PLANE_ENABLED should be false when the legacy annotation disables Data Plane"),
		},
		{
			Name: "data plane CRD enable overrides legacy disable annotation",
			DDA: testutils.NewDatadogAgentBuilder().
				WithDataPlaneEnabled(true).
				WithAnnotations(map[string]string{
					utils.EnableADPAnnotation: "false",
				}).
				BuildWithDefaults(),
			FeatureOptions: &feature.Options{
				DefaultDataPlaneEnabled: true,
			},
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(
				func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
					mgr := mgrInterface.(*fake.PodTemplateManagers)
					agentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
					assert.Contains(t, agentEnvVars, dataPlaneEnabledEnvVar, "DD_DATA_PLANE_ENABLED should be set when the CRD explicitly enables Data Plane")
				},
			),
		},
		{
			Name: "data plane enabled via annotation (deprecated)",
			DDA: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{
					utils.EnableADPAnnotation: "true",
				}).
				BuildWithDefaults(),
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(
				func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
					mgr := mgrInterface.(*fake.PodTemplateManagers)
					agentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
					assert.Contains(t, agentEnvVars, dataPlaneEnabledEnvVar, "DD_DATA_PLANE_ENABLED should be set when Data Plane is enabled via annotation")
				},
			),
		},
		{
			Name: "data plane enabled via CRD",
			DDA: testutils.NewDatadogAgentBuilder().
				WithDataPlaneEnabled(true).
				BuildWithDefaults(),
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(
				func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
					mgr := mgrInterface.(*fake.PodTemplateManagers)
					agentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
					assert.Contains(t, agentEnvVars, dataPlaneEnabledEnvVar, "DD_DATA_PLANE_ENABLED should be set when Data Plane is enabled via CRD")
				},
			),
		},
		{
			Name: "data plane CRD takes precedence over annotation (CRD disabled, annotation enabled)",
			DDA: testutils.NewDatadogAgentBuilder().
				WithDataPlaneEnabled(false).
				WithAnnotations(map[string]string{
					utils.EnableADPAnnotation: "true",
				}).
				BuildWithDefaults(),
			WantConfigure: true,
			Agent:         wantDataPlaneDisabled("DD_DATA_PLANE_ENABLED should be false when the CRD explicitly disables Data Plane"),
		},
		{
			Name: "data plane with dogstatsd enabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithDataPlaneEnabled(true).
				WithDataPlaneDogstatsdEnabled(true).
				BuildWithDefaults(),
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(
				func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
					mgr := mgrInterface.(*fake.PodTemplateManagers)
					agentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
					assert.Contains(t, agentEnvVars, dataPlaneEnabledEnvVar, "DD_DATA_PLANE_ENABLED should be set")
					assert.Contains(t, agentEnvVars, dataPlaneDogstatsdEnabledEnvVar, "DD_DATA_PLANE_DOGSTATSD_ENABLED should be set when Data Plane DogStatsD is enabled")
				},
			),
		},
	}

	tests.Run(t, buildDataPlaneFeature)
}

func TestDataPlaneFeatureManageSingleContainerNodeAgent(t *testing.T) {
	managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
	feature := &dataPlaneFeature{enabled: true, dogstatsdEnabled: true}

	assert.NoError(t, feature.ManageSingleContainerNodeAgent(managers))
	assert.ElementsMatch(t, []*corev1.EnvVar{
		{Name: common.DDDataPlaneEnabled, Value: "true"},
		{Name: common.DDDataPlaneRemoteAgentEnabled, Value: "true"},
		{Name: common.DDDataPlaneUseNewConfigStreamEndpoint, Value: "true"},
		{Name: common.DDDataPlaneDogstatsdEnabled, Value: "true"},
	}, managers.EnvVarMgr.EnvVarsByC[apicommon.UnprivilegedSingleAgentContainerName])

	disabledManagers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
	disabledFeature := &dataPlaneFeature{setDisabled: true}
	assert.NoError(t, disabledFeature.ManageSingleContainerNodeAgent(disabledManagers))
	assert.Equal(t, []*corev1.EnvVar{
		{Name: common.DDDataPlaneEnabled, Value: "false"},
	}, disabledManagers.EnvVarMgr.EnvVarsByC[apicommon.UnprivilegedSingleAgentContainerName])

	unconfiguredManagers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
	unconfiguredFeature := &dataPlaneFeature{}
	assert.NoError(t, unconfiguredFeature.ManageSingleContainerNodeAgent(unconfiguredManagers))
	assert.Empty(t, unconfiguredManagers.EnvVarMgr.EnvVarsByC[apicommon.UnprivilegedSingleAgentContainerName])
}

// TestDataPlaneDisabledSingleContainerStrategy checks the single-container strategy end to end: the factory only
// switches to the single container when another feature requires the node Agent, which a disabled Data Plane does not.
func TestDataPlaneDisabledSingleContainerStrategy(t *testing.T) {
	dda := testutils.NewDatadogAgentBuilder().
		WithSingleContainerStrategy(true).
		WithDataPlaneEnabled(false).
		BuildWithDefaults()
	f := buildDataPlaneFeature(&feature.Options{DefaultDataPlaneEnabled: true})
	reqComp := f.Configure(dda, &dda.Spec, nil)
	assert.False(t, reqComp.Agent.IsEnabled(), "a disabled Data Plane should not require the node Agent")
	assert.True(t, reqComp.Agent.IsConfigured(), "a disabled Data Plane should still configure the node Agent")

	managers := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
	assert.NoError(t, f.ManageSingleContainerNodeAgent(managers))
	assert.Equal(t, []*corev1.EnvVar{
		{Name: common.DDDataPlaneEnabled, Value: "false"},
	}, managers.EnvVarMgr.EnvVarsByC[apicommon.UnprivilegedSingleAgentContainerName], "the shared single Agent container runs the image entrypoint, so it must be told the Data Plane is off")
}

// TestDataPlaneDisabledUserEnvWins checks that DD_DATA_PLANE_ENABLED set by the user still wins over the Operator's
// explicit false, using the real env var merger and the order the reconciler applies global settings, features and
// overrides.
func TestDataPlaneDisabledUserEnvWins(t *testing.T) {
	userEnv := corev1.EnvVar{Name: common.DDDataPlaneEnabled, Value: "true"}
	tests := []struct {
		name string
		// global is applied before features, like spec.global.env.
		global []corev1.EnvVar
		// containerOverride is applied after features, like spec.override.nodeAgent.containers.<name>.env.
		containerOverride []corev1.EnvVar
		want              string
	}{
		{name: "no user env", want: "false"},
		{name: "spec.global.env", global: []corev1.EnvVar{userEnv}, want: "true"},
		{name: "container override env", containerOverride: []corev1.EnvVar{userEnv}, want: "true"},
	}
	for _, tt := range tests {
		for _, containerName := range []apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.UnprivilegedSingleAgentContainerName} {
			t.Run(tt.name+"/"+string(containerName), func(t *testing.T) {
				podTemplate := corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: string(containerName)}}},
				}
				managers := feature.NewPodTemplateManagers(&podTemplate)
				for _, env := range tt.global {
					managers.EnvVar().AddEnvVar(&env)
				}

				f := &dataPlaneFeature{setDisabled: true}
				if containerName == apicommon.UnprivilegedSingleAgentContainerName {
					assert.NoError(t, f.ManageSingleContainerNodeAgent(managers))
				} else {
					assert.NoError(t, f.ManageNodeAgent(managers))
				}

				override.Container(containerName, managers, &v2alpha1.DatadogAgentGenericContainer{Env: tt.containerOverride})

				assert.Equal(t, []corev1.EnvVar{{Name: common.DDDataPlaneEnabled, Value: tt.want}}, podTemplate.Spec.Containers[0].Env)
			})
		}
	}
}

func TestDataPlaneFeatureLogsUncheckedConfigMap(t *testing.T) {
	const msg = "Setting DD_DATA_PLANE_ENABLED=false on the node Agent; data_plane.enabled in the datadog.yaml ConfigMap can't be checked and is overridden. Set DD_DATA_PLANE_ENABLED in the node Agent env to change it."
	for _, tt := range []struct {
		name         string
		customConfig v2alpha1.CustomConfig
		wantLog      bool
	}{
		{name: "ConfigMap", customConfig: v2alpha1.CustomConfig{ConfigMap: &v2alpha1.ConfigMapConfig{Name: "user-datadog-yaml"}}, wantLog: true},
		{name: "inline", customConfig: v2alpha1.CustomConfig{ConfigData: new("log_level: debug\n")}, wantLog: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.DebugLevel)
			f := buildDataPlaneFeature(&feature.Options{Logger: zapr.NewLogger(zap.New(core))}).(*dataPlaneFeature)
			dda := testutils.NewDatadogAgentBuilder().
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{v2alpha1.AgentGeneralConfigFile: tt.customConfig},
				}).
				BuildWithDefaults()

			f.Configure(dda, &dda.Spec, nil)

			assert.True(t, f.setDisabled)
			assert.Equal(t, tt.wantLog, logs.FilterMessage(msg).Len() == 1)
		})
	}
}

func TestDataPlaneFeatureLogsLegacyAnnotationDeprecation(t *testing.T) {
	for _, annotationValue := range []string{"true", "false"} {
		t.Run(annotationValue, func(t *testing.T) {
			core, logs := observer.New(zapcore.InfoLevel)
			feature := buildDataPlaneFeature(&feature.Options{Logger: zapr.NewLogger(zap.New(core))}).(*dataPlaneFeature)
			dda := testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{utils.EnableADPAnnotation: annotationValue}).
				BuildWithDefaults()

			feature.Configure(dda, &dda.Spec, nil)

			assert.Len(t, logs.FilterMessage("DEPRECATION WARNING: annotation 'agent.datadoghq.com/adp-enabled' is deprecated; use 'spec.features.dataPlane.enabled' instead").All(), 1)
		})
	}
}
