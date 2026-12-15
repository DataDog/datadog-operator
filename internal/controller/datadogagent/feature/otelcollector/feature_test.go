package otelcollector

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/otelcollector/defaultconfig"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"
	pkgutils "github.com/DataDog/datadog-operator/pkg/utils"
)

type expectedPorts struct {
	httpPort int32
	grpcPort int32
}

type expectedEnvVars struct {
	agent_ipc_use_socket expectedEnvVar
	agent_ipc_port       expectedEnvVar
	agent_ipc_refresh    expectedEnvVar
	enabled              expectedEnvVar
	extensionTimeout     expectedEnvVar
	extensionURL         expectedEnvVar
	converter_features   expectedEnvVar
	gateway_daemonset    expectedEnvVar
	gateway_destination  expectedEnvVar
	installation_method  expectedEnvVar
}

type expectedEnvVar struct {
	present bool
	value   string
}

func withNodeAgentVersion(dda *v2alpha1.DatadogAgent, tag string) *v2alpha1.DatadogAgent {
	dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
		v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: tag}},
	}
	return dda
}

var (
	defaultExpectedPorts = expectedPorts{
		httpPort: 4318,
		grpcPort: 4317,
	}
	defaultLocalObjectReferenceName = "-otel-config"

	// defaultIpcEnvVars follows the default agent version so the expectations
	// do not break when it crosses the socket gate.
	dynamicDefaultIpc = func() expectedEnvVars {
		e := expectedEnvVars{}
		if pkgutils.IsAboveMinVersion(images.AgentLatestVersion, featureutils.AgentIPCUnixSocketMinVersion, nil) {
			e.agent_ipc_use_socket = expectedEnvVar{present: true, value: "true"}
		} else {
			e.agent_ipc_port = expectedEnvVar{present: true, value: "5009"}
		}
		return e
	}

	defaultExpectedEnvVars = func() expectedEnvVars {
		e := dynamicDefaultIpc()
		e.agent_ipc_refresh = expectedEnvVar{present: true, value: "60"}
		e.enabled = expectedEnvVar{present: true, value: "true"}
		e.installation_method = expectedEnvVar{present: true, value: "kubernetes"}
		return e
	}

	onlyIpcEnvVars = func() expectedEnvVars {
		e := dynamicDefaultIpc()
		e.agent_ipc_refresh = expectedEnvVar{present: true, value: "60"}
		e.installation_method = expectedEnvVar{present: true, value: "kubernetes"}
		return e
	}
	defaultVolumeMounts = []corev1.VolumeMount{
		{
			Name:      otelAgentVolumeName,
			MountPath: otelConfigPath,
			ReadOnly:  true,
		},
	}
	defaultVolumes = func(objectName string) []corev1.Volume {
		return []corev1.Volume{
			{
				Name: otelAgentVolumeName,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: objectName,
						},
					},
				},
			},
		}
	}
)

var defaultAnnotations = map[string]string{}

func Test_otelCollectorFeature_Configure(t *testing.T) {
	tests := test.FeatureTestSuite{
		// disabled
		{
			Name: "otel agent disabled without config",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(false).
				Build(),
			WantConfigure: false,
		},
		{
			Name: "otel agent disabled with config",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(false).
				WithOTelCollectorConfig().
				Build(),
			WantConfigure: false,
		},
		// enabled
		{
			Name: "otel agent enabled with config",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorConfig().
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent:                testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, defaultExpectedEnvVars(), defaultAnnotations, defaultVolumeMounts, defaultVolumes(defaultLocalObjectReferenceName)),
		},
		{
			Name: "otel agent enabled with an agent supporting the unix socket",
			DDA: withNodeAgentVersion(testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorConfig().
				Build(), "7.87.0"),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts,
				expectedEnvVars{
					agent_ipc_use_socket: expectedEnvVar{
						present: true,
						value:   "true",
					},
					agent_ipc_refresh: expectedEnvVar{
						present: true,
						value:   "60",
					},
					enabled: expectedEnvVar{
						present: true,
						value:   "true",
					},
					installation_method: expectedEnvVar{
						present: true,
						value:   "kubernetes",
					},
				},
				defaultAnnotations, defaultVolumeMounts, defaultVolumes(defaultLocalObjectReferenceName)),
		},
		{
			Name: "otel agent enabled with configMap",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorConfigMap().
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent:                testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, defaultExpectedEnvVars(), map[string]string{}, defaultVolumeMounts, defaultVolumes("user-provided-config-map")),
		},
		{
			Name: "otel agent enabled with configMap multi items",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorConfigMapMultipleItems().
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, defaultExpectedEnvVars(), map[string]string{}, []corev1.VolumeMount{
				{
					Name:      otelAgentVolumeName,
					MountPath: otelConfigPath,
					ReadOnly:  true,
				},
			},
				[]corev1.Volume{
					{
						Name: otelAgentVolumeName,
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: "user-provided-config-map",
								},
								Items: []corev1.KeyToPath{
									{
										Key:  "otel-config.yaml",
										Path: "otel-config.yaml",
									},
									{
										Key:  "otel-config-two.yaml",
										Path: "otel-config-two.yaml",
									},
								},
							},
						},
					},
				}),
		},
		{
			Name: "otel agent enabled without config",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent:                testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, defaultExpectedEnvVars(), defaultAnnotations, defaultVolumeMounts, defaultVolumes(defaultLocalObjectReferenceName)),
		},
		{
			Name: "otel agent enabled without config non default ports",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorPorts(4444, 5555).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(apicommon.OtelAgent, expectedPorts{
				grpcPort: 4444,
				httpPort: 5555,
			},
				defaultExpectedEnvVars(),
				map[string]string{},
				defaultVolumeMounts,
				defaultVolumes(defaultLocalObjectReferenceName),
			),
		},
		// gateway enabled
		{
			Name: "otel agent with gateway enabled default ports",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelAgentGatewayEnabled(true).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts,
				expectedEnvVars{
					agent_ipc_port:       dynamicDefaultIpc().agent_ipc_port,
					agent_ipc_use_socket: dynamicDefaultIpc().agent_ipc_use_socket,
					agent_ipc_refresh: expectedEnvVar{
						present: true,
						value:   "60",
					},
					enabled: expectedEnvVar{
						present: true,
						value:   "true",
					},
					extensionTimeout: expectedEnvVar{},
					extensionURL:     expectedEnvVar{},
					converter_features: expectedEnvVar{
						present: true,
						value:   "health_check,zpages,pprof,ddflare,datadog,cumulativetodelta",
					},
					gateway_daemonset: expectedEnvVar{
						present: true,
						value:   "true",
					},
					gateway_destination: expectedEnvVar{
						present: true,
						value:   "/-otel-agent-gateway",
					},
					installation_method: expectedEnvVar{
						present: true,
						value:   "kubernetes",
					},
				},
				map[string]string{},
				defaultVolumeMounts,
				defaultVolumes(defaultLocalObjectReferenceName),
			),
		},
		{
			Name: "otel agent with gateway enabled non default ports",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelAgentGatewayEnabled(true).
				WithOTelCollectorPorts(4444, 5555).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(apicommon.OtelAgent, expectedPorts{
				grpcPort: 4444,
				httpPort: 5555,
			},
				expectedEnvVars{
					agent_ipc_port:       dynamicDefaultIpc().agent_ipc_port,
					agent_ipc_use_socket: dynamicDefaultIpc().agent_ipc_use_socket,
					agent_ipc_refresh: expectedEnvVar{
						present: true,
						value:   "60",
					},
					enabled: expectedEnvVar{
						present: true,
						value:   "true",
					},
					extensionTimeout: expectedEnvVar{},
					extensionURL:     expectedEnvVar{},
					converter_features: expectedEnvVar{
						present: true,
						value:   "health_check,zpages,pprof,ddflare,datadog,cumulativetodelta",
					},
					gateway_daemonset: expectedEnvVar{
						present: true,
						value:   "true",
					},
					gateway_destination: expectedEnvVar{
						present: true,
						value:   "/-otel-agent-gateway",
					},
					installation_method: expectedEnvVar{
						present: true,
						value:   "kubernetes",
					},
				},
				map[string]string{},
				defaultVolumeMounts,
				defaultVolumes(defaultLocalObjectReferenceName),
			),
		},
		// coreconfig
		{
			Name: "otel agent coreconfig enabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorCoreConfigEnabled(true).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent:                testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, defaultExpectedEnvVars(), defaultAnnotations, defaultVolumeMounts, defaultVolumes(defaultLocalObjectReferenceName)),
		},
		{
			Name: "otel agent coreconfig disabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorCoreConfigEnabled(false).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent:                testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, onlyIpcEnvVars(), defaultAnnotations, defaultVolumeMounts, defaultVolumes(defaultLocalObjectReferenceName)),
		},
		{
			Name: "otel agent coreconfig extensionTimeout",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorCoreConfigEnabled(false).
				WithOTelCollectorCoreConfigExtensionTimeout(13).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, expectedEnvVars{
				agent_ipc_port:       dynamicDefaultIpc().agent_ipc_port,
				agent_ipc_use_socket: dynamicDefaultIpc().agent_ipc_use_socket,
				agent_ipc_refresh: expectedEnvVar{
					present: true,
					value:   "60",
				},
				extensionTimeout: expectedEnvVar{
					present: true,
					value:   "13",
				},
				installation_method: expectedEnvVar{
					present: true,
					value:   "kubernetes",
				},
			},
				defaultAnnotations,
				defaultVolumeMounts,
				defaultVolumes(defaultLocalObjectReferenceName)),
		},
		{
			Name: "otel agent coreconfig extensionURL",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorCoreConfigEnabled(false).
				WithOTelCollectorCoreConfigExtensionURL("https://localhost:1234").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, expectedEnvVars{
				agent_ipc_port:       dynamicDefaultIpc().agent_ipc_port,
				agent_ipc_use_socket: dynamicDefaultIpc().agent_ipc_use_socket,
				agent_ipc_refresh: expectedEnvVar{
					present: true,
					value:   "60",
				},
				extensionURL: expectedEnvVar{
					present: true,
					value:   "https://localhost:1234",
				},
				installation_method: expectedEnvVar{
					present: true,
					value:   "kubernetes",
				},
			},
				defaultAnnotations,
				defaultVolumeMounts,
				defaultVolumes(defaultLocalObjectReferenceName)),
		},
		{
			Name: "otel agent coreconfig all env vars",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorCoreConfigEnabled(true).
				WithOTelCollectorCoreConfigExtensionTimeout(13).
				WithOTelCollectorCoreConfigExtensionURL("https://localhost:1234").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(apicommon.OtelAgent, defaultExpectedPorts, expectedEnvVars{
				agent_ipc_port:       dynamicDefaultIpc().agent_ipc_port,
				agent_ipc_use_socket: dynamicDefaultIpc().agent_ipc_use_socket,
				agent_ipc_refresh: expectedEnvVar{
					present: true,
					value:   "60",
				},
				extensionURL: expectedEnvVar{
					present: true,
					value:   "https://localhost:1234",
				},
				extensionTimeout: expectedEnvVar{
					present: true,
					value:   "13",
				},
				enabled: expectedEnvVar{
					present: true,
					value:   "true",
				},
				installation_method: expectedEnvVar{
					present: true,
					value:   "kubernetes",
				},
			},
				defaultAnnotations,
				defaultVolumeMounts,
				defaultVolumes(defaultLocalObjectReferenceName)),
		},
		{
			Name: "otel agent enabled with service ports default",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorConfig().
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(
				apicommon.OtelAgent,
				defaultExpectedPorts,
				defaultExpectedEnvVars(),
				defaultAnnotations,
				defaultVolumeMounts,
				defaultVolumes(defaultLocalObjectReferenceName),
			),
		},
		{
			Name: "otel agent enabled with service ports override",
			DDA: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorPorts(4444, 5555).
				WithOTelCollectorConfig().
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: testExpectedDepsCreatedCM,
			Agent: testExpectedAgent(
				apicommon.OtelAgent,
				expectedPorts{
					grpcPort: 4444,
					httpPort: 5555,
				},
				defaultExpectedEnvVars(),
				defaultAnnotations,
				defaultVolumeMounts,
				defaultVolumes(defaultLocalObjectReferenceName),
			),
		},
	}
	tests.Run(t, buildOtelCollectorFeature)
}

func TestApplyOTelCollectorDDASharedDependencies(t *testing.T) {
	tests := []struct {
		name string
		dda  *v2alpha1.DatadogAgent
		want []corev1.ServicePort
	}{
		{
			name: "default ports",
			dda: testutils.NewInitializedDatadogAgentBuilder("default", "datadog").
				WithOTelCollectorEnabled(true).
				Build(),
			want: []corev1.ServicePort{
				{
					Name:        "otlpgrpcport",
					Port:        4317,
					Protocol:    corev1.ProtocolTCP,
					TargetPort:  intstr.FromInt(4317),
					AppProtocol: ptr.To(common.KubernetesAppProtocolH2C),
				},
				{
					Name:       "otlphttpport",
					Port:       4318,
					Protocol:   corev1.ProtocolTCP,
					TargetPort: intstr.FromInt(4318),
				},
			},
		},
		{
			name: "override ports",
			dda: testutils.NewInitializedDatadogAgentBuilder("default", "datadog").
				WithOTelCollectorEnabled(true).
				WithOTelCollectorPorts(4444, 5555).
				Build(),
			want: []corev1.ServicePort{
				{
					Name:        "otlpgrpcport",
					Port:        4444,
					Protocol:    corev1.ProtocolTCP,
					TargetPort:  intstr.FromInt(4444),
					AppProtocol: ptr.To(common.KubernetesAppProtocolH2C),
				},
				{
					Name:       "otlphttpport",
					Port:       5555,
					Protocol:   corev1.ProtocolTCP,
					TargetPort: intstr.FromInt(5555),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			depsStore := store.NewStore(nil, &store.StoreOptions{
				PlatformInfo: kubernetes.NewPlatformInfo(
					&version.Info{
						Major:      "1",
						Minor:      "32",
						GitVersion: "1.32.0",
					},
					nil,
					nil,
				),
			})
			managers := feature.NewResourceManagers(depsStore)

			err := applyOTelCollectorDDASharedDependencies(tt.dda, &tt.dda.Spec, tt.dda, &tt.dda.Spec, managers)
			assert.NoError(t, err)

			serviceObject, found := depsStore.Get(kubernetes.ServicesKind, "default", "datadog-agent")
			if assert.True(t, found) {
				service := serviceObject.(*corev1.Service)
				assert.Equal(t, common.GetAgentLocalServiceSelector(tt.dda), service.Spec.Selector)
				if assert.NotNil(t, service.Spec.InternalTrafficPolicy) {
					assert.Equal(t, corev1.ServiceInternalTrafficPolicyLocal, *service.Spec.InternalTrafficPolicy)
				}
				assert.Equal(t, tt.want, service.Spec.Ports)
			}
		})
	}
}

func testExpectedAgent(
	agentContainerName apicommon.AgentContainerName,
	expectedPorts expectedPorts,
	expectedEnvVars expectedEnvVars,
	expectedAnnotations map[string]string,
	expectedVolumeMount []corev1.VolumeMount,
	expectedVolume []corev1.Volume) *test.ComponentTest {
	return test.NewDefaultComponentTest().WithCreateFunc(
		func(t testing.TB) (feature.PodTemplateManagers, string) {
			newPTS := corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:    string(apicommon.CoreAgentContainerName),
							Image:   images.GetLatestAgentImage(),
							Command: []string{"agent", "run"},
						},
						{
							Name:    string(apicommon.OtelAgent),
							Image:   images.GetLatestAgentImage(),
							Command: []string{"otel-agent"},
						},
					},
				},
			}
			return fake.NewPodTemplateManagers(t, newPTS), kubernetes.DefaultProvider
		},
	).WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)

			agentMounts := mgr.VolumeMountMgr.VolumeMountsByC[agentContainerName]
			assert.True(t, apiutils.IsEqualStruct(agentMounts, expectedVolumeMount), "%s volume mounts \ndiff = %s", agentContainerName, cmp.Diff(agentMounts, expectedVolumeMount))

			expectedArgs := []string{"--config=" + otelConfigPath + "/" + otelConfigFileName}
			if len(expectedVolume) > 0 && expectedVolume[0].ConfigMap != nil && len(expectedVolume[0].ConfigMap.Items) > 0 {
				expectedArgs = nil
				for _, item := range expectedVolume[0].ConfigMap.Items {
					expectedArgs = append(expectedArgs, "--config="+otelConfigPath+"/"+item.Path)
				}
			}
			foundContainer := false
			for _, container := range mgr.PodTemplateSpec().Spec.Containers {
				if container.Name == string(agentContainerName) {
					foundContainer = true
					assert.Equal(t, expectedArgs, container.Args)
				}
			}
			assert.True(t, foundContainer, "expected container %s to be present", agentContainerName)

			volumes := mgr.VolumeMgr.Volumes
			assert.True(t, apiutils.IsEqualStruct(volumes, expectedVolume), "Volumes \ndiff = %s", cmp.Diff(volumes, expectedVolume))

			// check ports
			wantPorts := []*corev1.ContainerPort{
				{
					Name:          "otel-http",
					ContainerPort: expectedPorts.httpPort,
					HostPort:      expectedPorts.httpPort,
					Protocol:      corev1.ProtocolTCP,
				},
				{
					Name:          "otel-grpc",
					ContainerPort: expectedPorts.grpcPort,
					HostPort:      expectedPorts.grpcPort,
					Protocol:      corev1.ProtocolTCP,
				},
			}

			ports := mgr.PortMgr.PortsByC[agentContainerName]
			assert.Equal(t, wantPorts, ports)

			// check env vars
			wantEnvVars := []*corev1.EnvVar{}
			wantEnvVarsOTel := []*corev1.EnvVar{}

			if expectedEnvVars.agent_ipc_port.present {
				wantEnvVars = append(wantEnvVars, &corev1.EnvVar{
					Name:  common.DDAgentIpcPort,
					Value: expectedEnvVars.agent_ipc_port.value,
				})
				wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
					Name:  common.DDAgentIpcPort,
					Value: expectedEnvVars.agent_ipc_port.value,
				})
			}

			if expectedEnvVars.agent_ipc_use_socket.present {
				wantEnvVars = append(wantEnvVars, &corev1.EnvVar{
					Name:  common.DDAgentIpcUseSocket,
					Value: expectedEnvVars.agent_ipc_use_socket.value,
				})
				wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
					Name:  common.DDAgentIpcUseSocket,
					Value: expectedEnvVars.agent_ipc_use_socket.value,
				})
			}

			if expectedEnvVars.agent_ipc_refresh.present {
				wantEnvVars = append(wantEnvVars, &corev1.EnvVar{
					Name:  common.DDAgentIpcConfigRefreshInterval,
					Value: expectedEnvVars.agent_ipc_refresh.value,
				})
				wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
					Name:  common.DDAgentIpcConfigRefreshInterval,
					Value: expectedEnvVars.agent_ipc_refresh.value,
				})
			}

			if expectedEnvVars.enabled.present {
				wantEnvVars = append(wantEnvVars, &corev1.EnvVar{
					Name:  DDOtelCollectorCoreConfigEnabled,
					Value: expectedEnvVars.enabled.value,
				})
				wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
					Name:  DDOtelCollectorCoreConfigEnabled,
					Value: expectedEnvVars.enabled.value,
				})
			}

			if expectedEnvVars.extensionTimeout.present {
				wantEnvVars = append(wantEnvVars, &corev1.EnvVar{
					Name:  DDOtelCollectorCoreConfigExtensionTimeout,
					Value: expectedEnvVars.extensionTimeout.value,
				})
			}

			if expectedEnvVars.extensionURL.present {
				wantEnvVars = append(wantEnvVars, &corev1.EnvVar{
					Name:  DDOtelCollectorCoreConfigExtensionURL,
					Value: expectedEnvVars.extensionURL.value,
				})
			}

			if expectedEnvVars.converter_features.present {
				wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
					Name:  DDOtelCollectorConverterFeatures,
					Value: expectedEnvVars.converter_features.value,
				})
			}

			if expectedEnvVars.gateway_daemonset.present {
				wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
					Name:  DDOtelCollectorGatewayDaemonSet,
					Value: expectedEnvVars.gateway_daemonset.value,
				})
			}

			if expectedEnvVars.gateway_destination.present {
				wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
					Name:  DDOtelCollectorGatewayDestination,
					Value: expectedEnvVars.gateway_destination.value,
				})
			}

			if expectedEnvVars.installation_method.present {
				wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
					Name:  DDOtelCollectorInstallationMethod,
					Value: expectedEnvVars.installation_method.value,
				})
			}

			// DD_OTEL_STANDALONE is always set on the otel-agent container.
			wantEnvVarsOTel = append(wantEnvVarsOTel, &corev1.EnvVar{
				Name:  DDOtelStandalone,
				Value: "false",
			})

			if len(wantEnvVars) == 0 {
				wantEnvVars = nil
			}

			agentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
			otelAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.OtelAgent]
			image := mgr.PodTemplateSpec().Spec.Containers[0].Image
			assert.True(t, apiutils.IsEqualStruct(agentEnvVars, wantEnvVars), "Agent envvars \ndiff = %s", cmp.Diff(agentEnvVars, wantEnvVars))
			assert.True(t, apiutils.IsEqualStruct(otelAgentEnvVars, wantEnvVarsOTel), "OTel Agent envvars \ndiff = %s", cmp.Diff(otelAgentEnvVars, wantEnvVarsOTel))
			assert.Equal(t, images.GetLatestAgentImage(), image)

			// annotations
			agentAnnotations := mgr.AnnotationMgr.Annotations
			assert.Equal(t, expectedAnnotations, agentAnnotations)
		},
	)
}

func testExpectedDepsCreatedCM(t testing.TB, store store.StoreClient) {
	// hacky to need to hardcode test name but unaware of a better approach that doesn't require
	// modifying WantDependenciesFunc definition.
	if t.Name() == "Test_otelCollectorFeature_Configure/otel_agent_enabled_with_configMap" {
		// configMap is provided by user, no need to create it.
		_, found := store.Get(kubernetes.ConfigMapKind, "", "-otel-config")
		assert.False(t, found)
		return
	}
	if t.Name() == "Test_otelCollectorFeature_Configure/otel_agent_enabled_with_configMap_multi_items" {
		// configMap is provided by user, no need to create it.
		_, found := store.Get(kubernetes.ConfigMapKind, "", "-otel-config")
		assert.False(t, found)
		return
	}
	configMapObject, found := store.Get(kubernetes.ConfigMapKind, "", "-otel-config")
	assert.True(t, found)

	configMap := configMapObject.(*corev1.ConfigMap)
	expectedCM := map[string]string{
		"otel-config.yaml": defaultconfig.DefaultOtelCollectorConfig}

	// validate that default ports were overriden by user provided ports in default config. hacky to need to
	// hardcode test name but unaware of a better approach that doesn't require modifying WantDependenciesFunc definition.
	if t.Name() == "Test_otelCollectorFeature_Configure/otel_agent_enabled_without_config_non_default_ports" {
		expectedCM["otel-config.yaml"] = strings.Replace(expectedCM["otel-config.yaml"], "4317", "4444", 1)
		expectedCM["otel-config.yaml"] = strings.Replace(expectedCM["otel-config.yaml"], "4318", "5555", 1)
		assert.True(
			t,
			apiutils.IsEqualStruct(configMap.Data, expectedCM),
			"ConfigMap \ndiff = %s", cmp.Diff(configMap.Data, expectedCM),
		)
		return
	}

	// validate gateway-enabled tests use the gateway config
	if t.Name() == "Test_otelCollectorFeature_Configure/otel_agent_with_gateway_enabled_default_ports" {
		expectedCM["otel-config.yaml"] = defaultconfig.DefaultOtelCollectorConfigInGateway("")
		assert.True(
			t,
			apiutils.IsEqualStruct(configMap.Data, expectedCM),
			"ConfigMap \ndiff = %s", cmp.Diff(configMap.Data, expectedCM),
		)
		return
	}

	if t.Name() == "Test_otelCollectorFeature_Configure/otel_agent_with_gateway_enabled_non_default_ports" {
		expectedCM["otel-config.yaml"] = defaultconfig.DefaultOtelCollectorConfigInGateway("")
		expectedCM["otel-config.yaml"] = strings.Replace(expectedCM["otel-config.yaml"], "4317", "4444", 1)
		expectedCM["otel-config.yaml"] = strings.Replace(expectedCM["otel-config.yaml"], "4318", "5555", 1)
		assert.True(
			t,
			apiutils.IsEqualStruct(configMap.Data, expectedCM),
			"ConfigMap \ndiff = %s", cmp.Diff(configMap.Data, expectedCM),
		)
		return
	}

	assert.True(
		t,
		apiutils.IsEqualStruct(configMap.Data, expectedCM),
		"ConfigMap \ndiff = %s", cmp.Diff(configMap.Data, expectedCM),
	)

	_, found = store.Get(kubernetes.ServicesKind, "", "-agent")
	assert.False(t, found)
}

func Test_otelCollectorFeature_GatewayTopologyEnvVars(t *testing.T) {
	tests := []struct {
		name            string
		gatewayEnabled  bool
		wantDestination string
	}{
		{
			name:            "gateway enabled: DaemonSet reports the gateway Service as its destination",
			gatewayEnabled:  true,
			wantDestination: "monitoring/datadog-otel-agent-gateway",
		},
		{
			name:           "gateway disabled: no gateway destination",
			gatewayEnabled: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := testutils.NewInitializedDatadogAgentBuilder("monitoring", "datadog").
				WithOTelCollectorEnabled(true).
				WithOTelAgentGatewayEnabled(tt.gatewayEnabled).
				Build()
			feat := buildOtelCollectorFeature(nil)
			feat.Configure(dda, &dda.Spec, nil)

			mgr := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: string(apicommon.OtelAgent)}}},
			})
			assert.NoError(t, feat.ManageNodeAgent(mgr))

			var destination *corev1.EnvVar
			for _, env := range mgr.EnvVarMgr.EnvVarsByC[apicommon.OtelAgent] {
				if env.Name == DDOtelCollectorGatewayDestination {
					destination = env
				}
			}
			if tt.wantDestination == "" {
				assert.Nil(t, destination)
				return
			}
			if assert.NotNil(t, destination) {
				assert.Equal(t, tt.wantDestination, destination.Value)
			}
		})
	}
}
