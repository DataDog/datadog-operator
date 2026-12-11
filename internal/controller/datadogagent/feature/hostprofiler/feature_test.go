package hostprofiler

import (
	"strings"
	"testing"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/override"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"
	pkgutils "github.com/DataDog/datadog-operator/pkg/utils"

	"github.com/go-logr/logr"
	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

func withNodeAgentVersion(dda *v2alpha1.DatadogAgent, tag string) *v2alpha1.DatadogAgent {
	dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
		v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: tag}},
	}
	return dda
}

var (
	tracingfsVolumeMount = corev1.VolumeMount{
		Name:      "tracingfs",
		MountPath: "/sys/kernel/tracing",
		ReadOnly:  true,
	}
	defaultVolumeMounts = []corev1.VolumeMount{tracingfsVolumeMount}
	wantIpcPortEnvVars  = []*corev1.EnvVar{
		{Name: common.DDAgentIpcPort, Value: "5009"},
		{Name: common.DDAgentIpcConfigRefreshInterval, Value: "60"},
	}
	wantIpcSocketEnvVars = []*corev1.EnvVar{
		{Name: common.DDAgentIpcUseSocket, Value: "true"},
		{Name: common.DDAgentIpcConfigRefreshInterval, Value: "60"},
	}
)

// wantIpcEnvVarsForDefaultAgent follows the default agent version so the
// expectation does not break when it crosses the socket gate.
func wantIpcEnvVarsForDefaultAgent() []*corev1.EnvVar {
	if pkgutils.IsAboveMinVersion(images.AgentLatestVersion, featureutils.AgentIPCUnixSocketMinVersion, nil) {
		return wantIpcSocketEnvVars
	}
	return wantIpcPortEnvVars
}

func Test_hostProfilerFeature_Configure(t *testing.T) {
	tests := test.FeatureTestSuite{
		{
			Name: "host profiler disabled without config",
			DDA: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/host-profiler-enabled": "false"}).
				Build(),
			WantConfigure: false,
		},
		{
			Name: "host profiler enabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/host-profiler-enabled": "true"}).
				Build(),
			WantConfigure: true,
			Agent:         testExpectedAgent(apicommon.HostProfiler, defaultVolumeMounts, wantIpcEnvVarsForDefaultAgent()),
		},
		{
			Name: "host profiler enabled with an agent supporting the unix socket",
			DDA: withNodeAgentVersion(testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/host-profiler-enabled": "true"}).
				Build(), "7.87.0"),
			WantConfigure: true,
			// The Node Agent tag override version is mirrored onto the host-profiler image.
			Agent: testExpectedAgentWithSeccompImage(apicommon.HostProfiler, defaultVolumeMounts, wantIpcSocketEnvVars, "gcr.io/datadoghq/ddot-ebpf:7.87.0"),
		},
		{
			Name: "host profiler enabled with a node agent tag below the ddot-ebpf minimum version",
			DDA: withNodeAgentVersion(testutils.NewDatadogAgentBuilder().
				WithHostProfilerEnabled(true).
				Build(), "7.85.0"),
			WantConfigure: false,
		},
		{
			Name: "host profiler enabled with a node agent name override and an old tag",
			DDA: func() *v2alpha1.DatadogAgent {
				dda := testutils.NewDatadogAgentBuilder().WithHostProfilerEnabled(true).Build()
				dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Name: "testagent", Tag: "7.80.0"}},
				}
				return dda
			}(),
			WantConfigure: true,
		},
		{
			Name: "host profiler enabled via spec",
			DDA: testutils.NewDatadogAgentBuilder().
				WithHostProfilerEnabled(true).
				Build(),
			WantConfigure: true,
			Agent:         testExpectedAgent(apicommon.HostProfiler, defaultVolumeMounts, wantIpcEnvVarsForDefaultAgent()),
		},
		{
			Name: "host profiler disabled via spec takes precedence over annotation",
			DDA: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/host-profiler-enabled": "true"}).
				WithHostProfilerEnabled(false).
				Build(),
			WantConfigure: false,
		},
		{
			Name: "host profiler enabled via spec takes precedence over annotation",
			DDA: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/host-profiler-enabled": "false"}).
				WithHostProfilerEnabled(true).
				Build(),
			WantConfigure: true,
			Agent:         testExpectedAgent(apicommon.HostProfiler, defaultVolumeMounts, wantIpcEnvVarsForDefaultAgent()),
		},
	}
	tests.Run(t, buildHostProfilerFeature)
}

func TestHasDeprecatedAnnotations(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		want        bool
	}{
		{name: "no annotations"},
		{
			name: "only the experimental image override",
			annotations: map[string]string{
				experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalImageOverrideConfigSubkey: `{"host-profiler":{"name":"foo"}}`,
			},
		},
		{
			name:        "enabled annotation set to false",
			annotations: map[string]string{featureutils.EnableHostProfilerAnnotation: "false"},
			want:        true,
		},
		{
			name:        "setting annotation without the enabled annotation",
			annotations: map[string]string{featureutils.EnableHostProfilerNonRootAnnotation: "true"},
			want:        true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, HasDeprecatedAnnotations(tt.annotations))
		})
	}
}

func Test_hostProfilerFeature_SpecAndAnnotationPrecedence(t *testing.T) {
	allAnnotations := map[string]string{
		featureutils.EnableHostProfilerAnnotation:               "true",
		featureutils.EnableHostProfilerSeccompAnnotation:        "false",
		featureutils.EnableHostProfilerLoggingSeccompAnnotation: "true",
		featureutils.EnableHostProfilerNonRootAnnotation:        "true",
		featureutils.HostProfilerSELinuxTypeAnnotation:          "annotation_t",
	}

	tests := []struct {
		name            string
		annotations     map[string]string
		config          *v2alpha1.HostProfilerFeatureConfig
		wantSeccomp     bool
		wantLogging     bool
		wantRoot        bool
		wantSELinuxType string
	}{
		{
			name:            "spec only, defaults",
			config:          &v2alpha1.HostProfilerFeatureConfig{Enabled: ptr.To(true)},
			wantSeccomp:     true,
			wantRoot:        true,
			wantSELinuxType: defaultSELinuxType,
		},
		{
			name: "spec only, all settings",
			config: &v2alpha1.HostProfilerFeatureConfig{
				Enabled:     ptr.To(true),
				RunAsRoot:   ptr.To(false),
				SELinuxType: ptr.To("spec_t"),
				Seccomp: &v2alpha1.HostProfilerSeccompConfig{
					Enabled:        ptr.To(false),
					LoggingEnabled: ptr.To(true),
				},
			},
			wantLogging:     true,
			wantSELinuxType: "spec_t",
		},
		{
			name:            "annotations only",
			annotations:     allAnnotations,
			wantLogging:     true,
			wantSELinuxType: "annotation_t",
		},
		{
			name:        "spec enabled, unset settings fall back to annotations",
			annotations: allAnnotations,
			config: &v2alpha1.HostProfilerFeatureConfig{
				Enabled: ptr.To(true),
				Seccomp: &v2alpha1.HostProfilerSeccompConfig{},
			},
			wantLogging:     true,
			wantSELinuxType: "annotation_t",
		},
		{
			name:        "spec settings take precedence over annotations",
			annotations: allAnnotations,
			config: &v2alpha1.HostProfilerFeatureConfig{
				RunAsRoot:   ptr.To(true),
				SELinuxType: ptr.To("spec_t"),
				Seccomp: &v2alpha1.HostProfilerSeccompConfig{
					Enabled:        ptr.To(true),
					LoggingEnabled: ptr.To(false),
				},
			},
			wantSeccomp:     true,
			wantRoot:        true,
			wantSELinuxType: "spec_t",
		},
		{
			name:        "empty spec selinux type falls back to annotation",
			annotations: allAnnotations,
			config: &v2alpha1.HostProfilerFeatureConfig{
				SELinuxType: ptr.To(""),
			},
			wantLogging:     true,
			wantSELinuxType: "annotation_t",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := testutils.NewDatadogAgentBuilder().WithAnnotations(tt.annotations).Build()
			if dda.Spec.Features == nil {
				dda.Spec.Features = &v2alpha1.DatadogFeatures{}
			}
			dda.Spec.Features.HostProfiler = tt.config

			feat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
			reqComp := feat.Configure(dda, &dda.Spec, nil)
			require.True(t, reqComp.IsEnabled())

			assert.Equal(t, tt.wantSeccomp, feat.seccompEnabled, "seccompEnabled")
			assert.Equal(t, tt.wantLogging, feat.loggingSeccomp, "loggingSeccomp")
			assert.Equal(t, tt.wantRoot, feat.hostProfilerRoot, "hostProfilerRoot")
			assert.Equal(t, tt.wantSELinuxType, feat.selinuxType, "selinuxType")
		})
	}
}

func Test_hostProfilerFeature_InvalidSeccompAnnotation(t *testing.T) {
	dda := testutils.NewDatadogAgentBuilder().
		WithName("datadog-agent").
		WithAnnotations(map[string]string{
			"agent.datadoghq.com/host-profiler-enabled":         "true",
			"agent.datadoghq.com/host-profiler-seccomp-enabled": "not-a-bool",
		}).
		Build()

	hostProfilerFeat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
	hostProfilerFeat.Configure(dda, &dda.Spec, nil)

	assert.True(t, hostProfilerFeat.seccompEnabled, "invalid seccomp annotation value should leave seccomp enabled (default)")
}

func Test_hostProfilerFeature_NonRootAnnotation(t *testing.T) {
	dda := testutils.NewDatadogAgentBuilder().
		WithAnnotations(map[string]string{
			featureutils.EnableHostProfilerAnnotation:        "true",
			featureutils.EnableHostProfilerNonRootAnnotation: "true",
		}).
		Build()
	manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{
			{Name: string(apicommon.CoreAgentContainerName)},
			{Name: string(apicommon.HostProfiler), SecurityContext: &corev1.SecurityContext{}},
		}},
	})

	feat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
	feat.Configure(dda, &dda.Spec, nil)
	require.NoError(t, feat.ManageNodeAgent(manager))

	sc := manager.PodTemplateSpec().Spec.Containers[1].SecurityContext
	require.NotNil(t, sc.RunAsUser)
	require.NotNil(t, sc.RunAsGroup)
	require.NotNil(t, sc.RunAsNonRoot)
	assert.Equal(t, int64(100), *sc.RunAsUser)
	assert.Equal(t, int64(100), *sc.RunAsGroup)
	assert.True(t, *sc.RunAsNonRoot)
}

func Test_hostProfilerFeature_SeccompDisabled(t *testing.T) {
	hostProfilerImage := "gcr.io/datadoghq/ddot-ebpf:7.99.0"
	dda := testutils.NewDatadogAgentBuilder().
		WithName("datadog-agent").
		WithAnnotations(map[string]string{
			"agent.datadoghq.com/host-profiler-enabled":         "true",
			"agent.datadoghq.com/host-profiler-seccomp-enabled": "false",
		}).
		Build()

	manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: string(apicommon.CoreAgentContainerName), Image: images.GetLatestAgentImage()},
				{
					Name:            string(apicommon.HostProfiler),
					Image:           hostProfilerImage,
					SecurityContext: &corev1.SecurityContext{ReadOnlyRootFilesystem: ptr.To(true)},
				},
			},
		},
	})

	hostProfilerFeat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
	reqComp := hostProfilerFeat.Configure(dda, &dda.Spec, nil)
	assert.NotNil(t, reqComp.Agent.IsRequired)
	assert.NoError(t, hostProfilerFeat.ManageNodeAgent(manager))

	var hpContainer *corev1.Container
	for i := range manager.Tpl.Spec.Containers {
		if manager.Tpl.Spec.Containers[i].Name == string(apicommon.HostProfiler) {
			hpContainer = &manager.Tpl.Spec.Containers[i]
			break
		}
	}
	assert.NotNil(t, hpContainer)
	// Seccomp profile must be Unconfined when disabled, but other hardening stays in place.
	assert.NotNil(t, hpContainer.SecurityContext.SeccompProfile, "SeccompProfile must be set when seccomp is disabled")
	assert.Equal(t, corev1.SeccompProfileTypeUnconfined, hpContainer.SecurityContext.SeccompProfile.Type, "SeccompProfile must be Unconfined when seccomp is disabled")
	assert.Nil(t, hpContainer.SecurityContext.SeccompProfile.LocalhostProfile, "Unconfined profile must not reference a localhost profile")
	assert.NotNil(t, hpContainer.SecurityContext.AllowPrivilegeEscalation)
	assert.False(t, *hpContainer.SecurityContext.AllowPrivilegeEscalation)
	assert.NotNil(t, hpContainer.SecurityContext.Capabilities)
	assert.True(t, apiutils.IsEqualStruct(hpContainer.SecurityContext.Capabilities.Add, defaultCapabilities()))

	// AppArmor annotation is independent of seccomp and must remain.
	assert.Equal(t, "unconfined", manager.AnnotationMgr.Annotations[common.AppArmorAnnotationKey+"/"+string(apicommon.HostProfiler)])

	// SELinux options are independent of seccomp and must remain.
	assert.NotNil(t, hpContainer.SecurityContext.SELinuxOptions, "SELinuxOptions must be set when seccomp is disabled")
	assert.Equal(t, "spc_t", hpContainer.SecurityContext.SELinuxOptions.Type)

	// seccomp-root volume must be absent.
	for _, v := range manager.VolumeMgr.Volumes {
		assert.NotEqual(t, common.SeccompRootVolumeName, v.Name, "seccomp-root volume must be absent when seccomp is disabled")
	}

	// seccomp setup init container must be absent.
	for _, c := range manager.Tpl.Spec.InitContainers {
		assert.NotEqual(t, string(apicommon.HostProfilerSeccompSetupContainerName), c.Name, "seccomp setup init container must be absent when seccomp is disabled")
	}
}

func Test_hostProfilerFeature_SELinuxTypeAnnotation(t *testing.T) {
	hostProfilerImage := "gcr.io/datadoghq/ddot-ebpf:7.99.0"
	dda := testutils.NewDatadogAgentBuilder().
		WithName("datadog-agent").
		WithAnnotations(map[string]string{
			"agent.datadoghq.com/host-profiler-enabled":      "true",
			"agent.datadoghq.com/host-profiler-selinux-type": "custom_t",
		}).
		Build()

	manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: string(apicommon.CoreAgentContainerName), Image: images.GetLatestAgentImage()},
				{
					Name:            string(apicommon.HostProfiler),
					Image:           hostProfilerImage,
					SecurityContext: &corev1.SecurityContext{ReadOnlyRootFilesystem: ptr.To(true)},
				},
			},
		},
	})

	hostProfilerFeat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
	hostProfilerFeat.Configure(dda, &dda.Spec, nil)
	assert.NoError(t, hostProfilerFeat.ManageNodeAgent(manager))

	var hpContainer *corev1.Container
	for i := range manager.Tpl.Spec.Containers {
		if manager.Tpl.Spec.Containers[i].Name == string(apicommon.HostProfiler) {
			hpContainer = &manager.Tpl.Spec.Containers[i]
			break
		}
	}
	require.NotNil(t, hpContainer)
	// The selinux-type annotation overrides the spc_t default.
	require.NotNil(t, hpContainer.SecurityContext.SELinuxOptions)
	assert.Equal(t, "custom_t", hpContainer.SecurityContext.SELinuxOptions.Type)

	var setupContainer *corev1.Container
	for i := range manager.Tpl.Spec.InitContainers {
		if manager.Tpl.Spec.InitContainers[i].Name == string(apicommon.HostProfilerSeccompSetupContainerName) {
			setupContainer = &manager.Tpl.Spec.InitContainers[i]
			break
		}
	}
	require.NotNil(t, setupContainer)
	require.NotNil(t, setupContainer.SecurityContext)
	require.NotNil(t, setupContainer.SecurityContext.SELinuxOptions)
	assert.Equal(t, "custom_t", setupContainer.SecurityContext.SELinuxOptions.Type)
}

// testHostProfilerImage is the host-profiler image pre-populated by testExpectedAgent.
const testHostProfilerImage = "gcr.io/datadoghq/ddot-ebpf:7.99.0"

func testExpectedAgent(agentContainerName apicommon.AgentContainerName, expectedVolumeMount []corev1.VolumeMount, wantIpcEnvVars []*corev1.EnvVar) *test.ComponentTest {
	return testExpectedAgentWithSeccompImage(agentContainerName, expectedVolumeMount, wantIpcEnvVars, testHostProfilerImage)
}

// testExpectedAgentWithSeccompImage is testExpectedAgent with the image expected to be used for the
// seccomp init container and profile name, which differs from testHostProfilerImage when a Node
// Agent image override is set.
func testExpectedAgentWithSeccompImage(agentContainerName apicommon.AgentContainerName, expectedVolumeMount []corev1.VolumeMount, wantIpcEnvVars []*corev1.EnvVar, wantSeccompImage string) *test.ComponentTest {
	// Pre-populate both containers so ManageNodeAgent can find and mutate the host-profiler SecurityContext.
	// This mirrors the real flow where default.go's hostProfilerContainer() runs before features.
	hostProfilerImage := testHostProfilerImage
	hostProfilerPTS := corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: string(apicommon.CoreAgentContainerName), Image: images.GetLatestAgentImage()},
				{
					Name:  string(apicommon.HostProfiler),
					Image: hostProfilerImage,
					SecurityContext: &corev1.SecurityContext{
						ReadOnlyRootFilesystem: ptr.To(true),
					},
				},
			},
		},
	}
	return test.NewDefaultComponentTest().
		WithCreateFunc(func(t testing.TB) (feature.PodTemplateManagers, string) {
			return fake.NewPodTemplateManagers(t, hostProfilerPTS), kubernetes.DefaultProvider
		}).
		WithWantFunc(
			func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				mgr := mgrInterface.(*fake.PodTemplateManagers)

				agentMounts := mgr.VolumeMountMgr.VolumeMountsByC[agentContainerName]
				assert.True(t, apiutils.IsEqualStruct(agentMounts, expectedVolumeMount), "%s volume mounts \ndiff = %s", agentContainerName, cmp.Diff(agentMounts, expectedVolumeMount))

				assert.Equal(t, true, mgr.Tpl.Spec.HostPID)
				assert.Equal(t, map[string]string{corev1.LabelOSStable: string(corev1.Linux)}, mgr.Tpl.Spec.NodeSelector)

				// IPC env vars
				coreEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
				assert.True(t, apiutils.IsEqualStruct(coreEnvVars, wantIpcEnvVars), "Core agent IPC env vars \ndiff = %s", cmp.Diff(coreEnvVars, wantIpcEnvVars))

				hostProfilerEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.HostProfiler]
				assert.True(t, apiutils.IsEqualStruct(hostProfilerEnvVars, wantIpcEnvVars), "HostProfiler IPC env vars \ndiff = %s", cmp.Diff(hostProfilerEnvVars, wantIpcEnvVars))

				// Security context: AllowPrivilegeEscalation, SeccompProfile, capabilities (Drop ALL + Add)
				var hpContainer *corev1.Container
				for i := range mgr.Tpl.Spec.Containers {
					if mgr.Tpl.Spec.Containers[i].Name == string(apicommon.HostProfiler) {
						hpContainer = &mgr.Tpl.Spec.Containers[i]
						break
					}
				}
				assert.NotNil(t, hpContainer, "host-profiler container should exist in the pod template")
				if hpContainer != nil && hpContainer.SecurityContext != nil {
					sc := hpContainer.SecurityContext
					assert.NotNil(t, sc.AllowPrivilegeEscalation)
					assert.False(t, *sc.AllowPrivilegeEscalation, "AllowPrivilegeEscalation must be false")
					assert.NotNil(t, sc.SeccompProfile)
					assert.Equal(t, corev1.SeccompProfileTypeLocalhost, sc.SeccompProfile.Type)
					assert.Equal(t, seccompProfileName(wantSeccompImage, false), *sc.SeccompProfile.LocalhostProfile)
					assert.NotNil(t, sc.Capabilities)
					assert.Contains(t, sc.Capabilities.Drop, corev1.Capability("ALL"))
					assert.True(t, apiutils.IsEqualStruct(sc.Capabilities.Add, defaultCapabilities()), "capabilities.Add \ndiff = %s", cmp.Diff(sc.Capabilities.Add, defaultCapabilities()))
				}

				// AppArmor annotation
				expectedAnnotations := map[string]string{
					common.AppArmorAnnotationKey + "/" + string(apicommon.HostProfiler): "unconfined",
				}
				annotations := mgr.AnnotationMgr.Annotations
				assert.True(t, apiutils.IsEqualStruct(annotations, expectedAnnotations), "Annotations \ndiff = %s", cmp.Diff(annotations, expectedAnnotations))

				// seccomp-root volume
				seccompRootFound := false
				for _, v := range mgr.VolumeMgr.Volumes {
					if v.Name == common.SeccompRootVolumeName {
						seccompRootFound = true
					}
				}
				assert.True(t, seccompRootFound, "seccomp-root volume should be present")

				// Init container: host-profiler-seccomp-setup copies from the image path
				var setupContainer *corev1.Container
				for i := range mgr.Tpl.Spec.InitContainers {
					if mgr.Tpl.Spec.InitContainers[i].Name == "host-profiler-seccomp-setup" {
						setupContainer = &mgr.Tpl.Spec.InitContainers[i]
						break
					}
				}
				assert.NotNil(t, setupContainer, "host-profiler-seccomp-setup init container should be present")
				if setupContainer != nil {
					assert.Equal(t, wantSeccompImage, setupContainer.Image)
					assert.NotNil(t, setupContainer.SecurityContext)
					assert.NotNil(t, setupContainer.SecurityContext.SELinuxOptions)
					assert.Equal(t, "spc_t", setupContainer.SecurityContext.SELinuxOptions.Type)
					assert.Contains(t, setupContainer.Command, seccompSourcePath, "cp source should be the in-image seccomp path")
					expectedDst := common.SeccompRootVolumePath + "/" + seccompProfileName(wantSeccompImage, false)
					assert.Contains(t, setupContainer.Command, expectedDst, "cp command should target the kubelet seccomp path")
					// Init container should only mount seccomp-root, not the ConfigMap volume
					mountNames := map[string]bool{}
					for _, m := range setupContainer.VolumeMounts {
						mountNames[m.Name] = true
					}
					assert.True(t, mountNames[common.SeccompRootVolumeName], "init container should mount seccomp-root")
				}
			},
		)
}

func TestHostProfilerLoggingSeccompAnnotation(t *testing.T) {
	tests := []struct {
		name         string
		annotation   string
		wantContains string
	}{
		{name: "default seccomp profile", wantContains: "cp " + seccompSourcePath},
		{name: "logging seccomp profile", annotation: "true", wantContains: "cp " + loggingSeccompSourcePath},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			annotations := map[string]string{"agent.datadoghq.com/host-profiler-enabled": "true"}
			if tt.annotation != "" {
				annotations["agent.datadoghq.com/host-profiler-logging-seccomp-enabled"] = tt.annotation
			}
			dda := testutils.NewDatadogAgentBuilder().WithAnnotations(annotations).Build()

			manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: string(apicommon.CoreAgentContainerName), Image: images.GetLatestAgentImage()},
						{
							Name:            string(apicommon.HostProfiler),
							Image:           "gcr.io/datadoghq/ddot-ebpf:7.99.0",
							SecurityContext: &corev1.SecurityContext{ReadOnlyRootFilesystem: ptr.To(true)},
						},
					},
				},
			})

			feat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
			feat.Configure(dda, &dda.Spec, nil)
			assert.NoError(t, feat.ManageNodeAgent(manager))

			var setup *corev1.Container
			for i := range manager.PodTemplateSpec().Spec.InitContainers {
				if manager.PodTemplateSpec().Spec.InitContainers[i].Name == string(apicommon.HostProfilerSeccompSetupContainerName) {
					setup = &manager.PodTemplateSpec().Spec.InitContainers[i]
					break
				}
			}
			assert.NotNil(t, setup)
			if setup != nil {
				cmd := strings.Join(setup.Command, " ")
				assert.Contains(t, cmd, tt.wantContains)
				if tt.annotation == "true" {
					assert.Contains(t, cmd, "WARNING: logging-seccomp.json not found in image, falling back to default seccomp profile")
				}
			}
		})
	}
}

const experimentalImageOverrideAnnotation = "experimental.agent.datadoghq.com/image-override-config"

func nodeAgentImageOverrideSpec(imageConfig *v2alpha1.AgentImageConfig) *v2alpha1.DatadogAgentSpec {
	return &v2alpha1.DatadogAgentSpec{
		Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.NodeAgentComponentName: {Image: imageConfig},
		},
	}
}

func TestResolveHostProfilerImage(t *testing.T) {
	const baseImage = "gcr.io/datadoghq/ddot-ebpf:7.86.0"
	tagOverride := nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Tag: "7.87.0"})

	tests := []struct {
		name        string
		annotations map[string]string
		spec        *v2alpha1.DatadogAgentSpec
		want        string
	}{
		// No overrides.
		{name: "nil spec, no annotations", want: baseImage},
		{name: "empty spec", spec: &v2alpha1.DatadogAgentSpec{}, want: baseImage},
		{name: "unrelated annotation", annotations: map[string]string{"some.other/annotation": "value"}, want: baseImage},

		// Node Agent image override only.
		{
			name: "node agent override without image",
			spec: &v2alpha1.DatadogAgentSpec{Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {Labels: map[string]string{"a": "b"}},
			}},
			want: baseImage,
		},
		{
			name: "nil node agent override",
			spec: &v2alpha1.DatadogAgentSpec{Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: nil,
			}},
			want: baseImage,
		},
		{
			name: "other component image override is ignored",
			spec: &v2alpha1.DatadogAgentSpec{Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.ClusterAgentComponentName:        {Image: &v2alpha1.AgentImageConfig{Tag: "7.87.0"}},
				v2alpha1.ClusterChecksRunnerComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: "7.88.0"}},
			}},
			want: baseImage,
		},
		{name: "node agent tag", spec: tagOverride, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "node agent tag with jmx suffix", spec: nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"}), want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "node agent tag with jmx flag", spec: nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Tag: "7.87.0", JMXEnabled: true}), want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "node agent tag with full suffix", spec: nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Tag: "7.87.0-full"}), want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "node agent tag with fips suffix", spec: nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Tag: "7.87.0-fips"}), want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "node agent tag with fips-jmx suffix", spec: nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-jmx"}), want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "node agent name is ignored", spec: nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Name: "testagent"}), want: baseImage},
		{name: "node agent name and tag are ignored", spec: nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Name: "testagent", Tag: "7.87.0"}), want: baseImage},
		{name: "node agent name with tag is ignored", spec: nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Name: "gcr.io/x/testagent:7.87.0"}), want: baseImage},

		// Experimental image override only.
		{
			name:        "experimental full ref in name",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"gcr.io/x/host-profiler:v2"}}`},
			want:        "gcr.io/x/host-profiler:v2",
		},
		{
			name:        "experimental tagged name preserves registry",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"host-profiler:v2"}}`},
			want:        "gcr.io/datadoghq/host-profiler:v2",
		},
		{
			name:        "experimental name and tag preserve registry",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"host-profiler","tag":"v2"}}`},
			want:        "gcr.io/datadoghq/host-profiler:v2",
		},
		{
			name:        "experimental name with tag takes precedence over tag field",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"host-profiler:v1","tag":"v2"}}`},
			want:        "gcr.io/datadoghq/host-profiler:v1",
		},
		{
			name:        "experimental tag only",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"tag":"v2"}}`},
			want:        "gcr.io/datadoghq/ddot-ebpf:v2",
		},
		{
			name:        "experimental override for another container is ignored",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"agent":{"name":"gcr.io/x/agent:v2"}}`},
			want:        baseImage,
		},
		{
			name:        "experimental malformed json",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `not-json`},
			want:        baseImage,
		},

		// Both: the Node Agent override applies first, then the experimental override.
		{
			name:        "experimental tag wins over node agent tag",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"tag":"v2"}}`},
			spec:        tagOverride,
			want:        "gcr.io/datadoghq/ddot-ebpf:v2",
		},
		{
			name:        "experimental name only keeps node agent tag",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"host-profiler"}}`},
			spec:        tagOverride,
			want:        "gcr.io/datadoghq/host-profiler:7.87.0",
		},
		{
			name:        "experimental full ref wins over node agent tag",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"gcr.io/x/host-profiler:v2"}}`},
			spec:        tagOverride,
			want:        "gcr.io/x/host-profiler:v2",
		},
		{
			name:        "experimental override for another container keeps node agent tag",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"agent":{"tag":"v2"}}`},
			spec:        tagOverride,
			want:        "gcr.io/datadoghq/ddot-ebpf:7.87.0",
		},
		{
			name:        "experimental malformed json keeps node agent tag",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `not-json`},
			spec:        tagOverride,
			want:        "gcr.io/datadoghq/ddot-ebpf:7.87.0",
		},
		{
			name:        "experimental tag with node agent name override",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"tag":"v2"}}`},
			spec:        nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Name: "testagent", Tag: "7.87.0"}),
			want:        "gcr.io/datadoghq/ddot-ebpf:v2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := &metav1.ObjectMeta{Annotations: tt.annotations}
			assert.Equal(t, tt.want, resolveHostProfilerImage(dda, tt.spec, baseImage))
		})
	}
}

func TestResolveHostProfilerImageKeepsBaseVariants(t *testing.T) {
	// FIPS is set on the base image by global.useFIPSAgent; the Node Agent tag override keeps it.
	got := resolveHostProfilerImage(&metav1.ObjectMeta{}, nodeAgentImageOverrideSpec(&v2alpha1.AgentImageConfig{Tag: "7.87.0"}), "custom.registry.io/ddot-ebpf:7.86.0-fips")
	assert.Equal(t, "custom.registry.io/ddot-ebpf:7.87.0-fips", got)
}

// TestHostProfilerSeccompImageStaysAlignedThroughOverrides runs the hostprofiler feature, then the
// Node Agent override, then the experimental override (the reconcile order), and checks that the
// host-profiler container image, the seccomp setup init container image and the seccomp profile
// name all derive from the same final image.
func TestHostProfilerSeccompImageStaysAlignedThroughOverrides(t *testing.T) {
	const baseImage = "gcr.io/datadoghq/ddot-ebpf:7.86.0"
	always := corev1.PullAlways

	tests := []struct {
		name        string
		annotations map[string]string
		baseImage   string
		// imageOverride is spec.override.nodeAgent.image; nil means no Node Agent override.
		imageOverride  *v2alpha1.AgentImageConfig
		seccompEnabled *bool
		loggingSeccomp bool
		wantImage      string
	}{
		{name: "no override", wantImage: baseImage},
		{name: "pull policy only", imageOverride: &v2alpha1.AgentImageConfig{PullPolicy: &always}, wantImage: baseImage},
		{name: "name only", imageOverride: &v2alpha1.AgentImageConfig{Name: "agent", PullPolicy: &always}, wantImage: baseImage},
		{name: "name and tag", imageOverride: &v2alpha1.AgentImageConfig{Name: "agent", Tag: "nightly", PullPolicy: &always}, wantImage: baseImage},
		{name: "fully qualified name", imageOverride: &v2alpha1.AgentImageConfig{Name: "gcr.io/datacat/agent:latest", Tag: "7.87.0"}, wantImage: baseImage},
		{name: "tag", imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0", PullPolicy: &always}, wantImage: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "tag without pull policy", imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0"}, wantImage: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "tag with jmx flag", imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0", JMXEnabled: true}, wantImage: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "tag with jmx suffix", imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"}, wantImage: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "tag with full suffix", imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0-full"}, wantImage: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "tag with fips suffix", imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips"}, wantImage: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "tag with fips-jmx suffix and jmx flag", imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-jmx", JMXEnabled: true}, wantImage: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "tag with fips-full suffix", imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-full"}, wantImage: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{
			name:          "tag keeps fips base image variant",
			baseImage:     "gcr.io/datadoghq/ddot-ebpf:7.86.0-fips",
			imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			wantImage:     "gcr.io/datadoghq/ddot-ebpf:7.87.0-fips",
		},
		{
			name:          "tag keeps custom registry",
			baseImage:     "registry.local:5000/mirror/ddot-ebpf:7.86.0",
			imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			wantImage:     "registry.local:5000/mirror/ddot-ebpf:7.87.0",
		},
		{
			name:           "tag with logging seccomp",
			imageOverride:  &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			loggingSeccomp: true,
			wantImage:      "gcr.io/datadoghq/ddot-ebpf:7.87.0",
		},
		{
			name:           "tag with seccomp disabled",
			imageOverride:  &v2alpha1.AgentImageConfig{Tag: "7.87.0", PullPolicy: &always},
			seccompEnabled: ptr.To(false),
			wantImage:      "gcr.io/datadoghq/ddot-ebpf:7.87.0",
		},
		{
			name:        "experimental tag only",
			annotations: map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"tag":"v2"}}`},
			wantImage:   "gcr.io/datadoghq/ddot-ebpf:v2",
		},
		{
			name:          "experimental tag wins over node agent tag",
			annotations:   map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"tag":"v2"}}`},
			imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0", PullPolicy: &always},
			wantImage:     "gcr.io/datadoghq/ddot-ebpf:v2",
		},
		{
			name:          "experimental name only keeps node agent tag",
			annotations:   map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"host-profiler"}}`},
			imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			wantImage:     "gcr.io/datadoghq/host-profiler:7.87.0",
		},
		{
			name:          "experimental full ref wins over node agent tag",
			annotations:   map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"gcr.io/x/host-profiler:v2"}}`},
			imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			wantImage:     "gcr.io/x/host-profiler:v2",
		},
		{
			name:          "experimental override for another container keeps node agent tag",
			annotations:   map[string]string{experimentalImageOverrideAnnotation: `{"agent":{"tag":"v2"}}`},
			imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			wantImage:     "gcr.io/datadoghq/ddot-ebpf:7.87.0",
		},
		{
			name:          "experimental malformed json keeps node agent tag",
			annotations:   map[string]string{experimentalImageOverrideAnnotation: `not-json`},
			imageOverride: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			wantImage:     "gcr.io/datadoghq/ddot-ebpf:7.87.0",
		},
		{
			name:          "experimental name and tag with node agent name override",
			annotations:   map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"name":"host-profiler","tag":"v2"}}`},
			baseImage:     "custom.registry/ddot-ebpf:7.80.1-fips",
			imageOverride: &v2alpha1.AgentImageConfig{Name: "agent", Tag: "nightly", PullPolicy: &always},
			wantImage:     "custom.registry/host-profiler:v2",
		},
		{
			name:           "experimental tag with node agent tag and logging seccomp",
			annotations:    map[string]string{experimentalImageOverrideAnnotation: `{"host-profiler":{"tag":"v2"}}`},
			imageOverride:  &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			loggingSeccomp: true,
			wantImage:      "gcr.io/datadoghq/ddot-ebpf:v2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := tt.baseImage
			if base == "" {
				base = baseImage
			}
			dda := testutils.NewDatadogAgentBuilder().
				WithName("datadog-agent").
				WithAnnotations(tt.annotations).
				WithHostProfilerEnabled(true).
				Build()
			dda.Spec.Features.HostProfiler.Seccomp = &v2alpha1.HostProfilerSeccompConfig{
				Enabled:        tt.seccompEnabled,
				LoggingEnabled: ptr.To(tt.loggingSeccomp),
			}
			var componentOverride *v2alpha1.DatadogAgentComponentOverride
			if tt.imageOverride != nil {
				componentOverride = &v2alpha1.DatadogAgentComponentOverride{Image: tt.imageOverride}
				dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: componentOverride,
				}
			}

			manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: string(apicommon.CoreAgentContainerName), Image: "gcr.io/datadoghq/agent:7.86.0", ImagePullPolicy: corev1.PullIfNotPresent},
						{
							Name:            string(apicommon.HostProfiler),
							Image:           base,
							ImagePullPolicy: corev1.PullIfNotPresent,
							SecurityContext: &corev1.SecurityContext{
								ReadOnlyRootFilesystem: ptr.To(true),
							},
						},
					},
				},
			})

			hostProfilerFeat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
			hostProfilerFeat.Configure(dda, &dda.Spec, nil)
			require.NoError(t, hostProfilerFeat.ManageNodeAgent(manager))

			// Same order as the Node Agent reconcile: features, then component override, then experimental.
			if componentOverride != nil {
				override.PodTemplateSpec(logr.Discard(), manager, componentOverride, v2alpha1.NodeAgentComponentName, dda.Name)
			}
			experimental.ApplyExperimentalOverrides(logr.Discard(), dda, manager)

			// The feature creates the seccomp setup init container without a pull policy; only the
			// Node Agent override sets one.
			wantPullPolicy, wantSetupPullPolicy := corev1.PullIfNotPresent, corev1.PullPolicy("")
			if tt.imageOverride != nil && tt.imageOverride.PullPolicy != nil {
				wantPullPolicy, wantSetupPullPolicy = *tt.imageOverride.PullPolicy, *tt.imageOverride.PullPolicy
			}

			var hostProfilerContainer *corev1.Container
			for i := range manager.PodTemplateSpec().Spec.Containers {
				if manager.PodTemplateSpec().Spec.Containers[i].Name == string(apicommon.HostProfiler) {
					hostProfilerContainer = &manager.PodTemplateSpec().Spec.Containers[i]
					break
				}
			}
			require.NotNil(t, hostProfilerContainer)
			assert.Equal(t, tt.wantImage, hostProfilerContainer.Image)
			assert.Equal(t, wantPullPolicy, hostProfilerContainer.ImagePullPolicy)
			require.NotNil(t, hostProfilerContainer.SecurityContext)
			require.NotNil(t, hostProfilerContainer.SecurityContext.SeccompProfile)

			var setupContainer *corev1.Container
			for i := range manager.PodTemplateSpec().Spec.InitContainers {
				if manager.PodTemplateSpec().Spec.InitContainers[i].Name == string(apicommon.HostProfilerSeccompSetupContainerName) {
					setupContainer = &manager.PodTemplateSpec().Spec.InitContainers[i]
					break
				}
			}

			if tt.seccompEnabled != nil && !*tt.seccompEnabled {
				assert.Nil(t, setupContainer, "seccomp setup init container must not be added when seccomp is disabled")
				assert.Equal(t, corev1.SeccompProfileTypeUnconfined, hostProfilerContainer.SecurityContext.SeccompProfile.Type)
				return
			}

			wantProfile := seccompProfileName(tt.wantImage, tt.loggingSeccomp)
			assert.Equal(t, corev1.SeccompProfileTypeLocalhost, hostProfilerContainer.SecurityContext.SeccompProfile.Type)
			require.NotNil(t, hostProfilerContainer.SecurityContext.SeccompProfile.LocalhostProfile)
			assert.Equal(t, wantProfile, *hostProfilerContainer.SecurityContext.SeccompProfile.LocalhostProfile)
			if tt.wantImage != base {
				assert.NotEqual(t, seccompProfileName(base, tt.loggingSeccomp), wantProfile, "profile name must change with the final image")
			}

			require.NotNil(t, setupContainer)
			assert.Equal(t, tt.wantImage, setupContainer.Image)
			assert.Equal(t, wantSetupPullPolicy, setupContainer.ImagePullPolicy)
			wantSource := seccompSourcePath
			if tt.loggingSeccomp {
				wantSource = loggingSeccompSourcePath
			}
			// The logging variant wraps cp in a shell script, so match on the joined command.
			command := strings.Join(setupContainer.Command, " ")
			assert.Contains(t, command, wantSource)
			assert.Contains(t, command, common.SeccompRootVolumePath+"/"+wantProfile)
		})
	}
}

func TestHostProfilerMinimumVersion(t *testing.T) {
	tagOverride := func(imageConfig v2alpha1.AgentImageConfig) map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride {
		return map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.NodeAgentComponentName: {Image: &imageConfig},
		}
	}
	experimentalOverride := func(config string) map[string]string {
		return map[string]string{experimentalImageOverrideAnnotation: config}
	}

	tests := []struct {
		name        string
		annotations map[string]string
		override    map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride
		wantVersion string
		wantOK      bool
	}{
		// Bundled image.
		{name: "no override", wantVersion: images.AgentLatestVersion, wantOK: true},

		// Tag-only Node Agent overrides at or above the minimum.
		{name: "minimum version", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.86.0"}), wantVersion: "7.86.0", wantOK: true},
		{name: "minimum version rc", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.86.0-rc.1"}), wantVersion: "7.86.0-rc.1", wantOK: true},
		{name: "patch above minimum", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.86.1"}), wantVersion: "7.86.1", wantOK: true},
		{name: "minor above minimum with jmx suffix", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"}), wantVersion: "7.87.0", wantOK: true},
		{name: "minor above minimum with fips suffix", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.87.0-fips"}), wantVersion: "7.87.0", wantOK: true},
		{name: "major above minimum", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "8.0.0"}), wantVersion: "8.0.0", wantOK: true},

		// Tag-only Node Agent overrides below the minimum.
		{name: "patch below minimum", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.85.9"}), wantVersion: "7.85.9", wantOK: false},
		{name: "rc below minimum", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.85.0-rc.1"}), wantVersion: "7.85.0-rc.1", wantOK: false},
		{name: "older minor", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0"}), wantVersion: "7.80.0", wantOK: false},
		{name: "older minor with jmx suffix", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0-jmx"}), wantVersion: "7.80.0", wantOK: false},
		{name: "older minor with jmx flag", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0", JMXEnabled: true}), wantVersion: "7.80.0", wantOK: false},
		{name: "older minor with full suffix", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0-full"}), wantVersion: "7.80.0", wantOK: false},
		{name: "older minor with fips suffix", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0-fips"}), wantVersion: "7.80.0", wantOK: false},
		{name: "older major", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "6.53.0"}), wantVersion: "6.53.0", wantOK: false},

		// Non-semver tags are accepted.
		{name: "nightly tag", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "nightly-main-abc123"}), wantVersion: "nightly-main-abc123", wantOK: true},
		{name: "latest tag", override: tagOverride(v2alpha1.AgentImageConfig{Tag: "latest"}), wantVersion: "latest", wantOK: true},

		// Name overrides do not apply to the host-profiler image, so they are not rejected whatever their tag.
		{name: "name only", override: tagOverride(v2alpha1.AgentImageConfig{Name: "testagent"}), wantVersion: images.AgentLatestVersion, wantOK: true},
		{name: "name and old tag", override: tagOverride(v2alpha1.AgentImageConfig{Name: "testagent", Tag: "7.80.0"}), wantVersion: "7.80.0", wantOK: true},
		{name: "name with old tag", override: tagOverride(v2alpha1.AgentImageConfig{Name: "gcr.io/x/agent:7.80.0"}), wantVersion: "7.80.0", wantOK: true},

		// Other components' overrides are ignored.
		{
			name: "old cluster agent tag",
			override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.ClusterAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: "7.80.0"}},
			},
			wantVersion: images.AgentLatestVersion,
			wantOK:      true,
		},

		// The experimental image override is not considered: only the Node Agent image override is checked.
		{
			name:        "experimental host-profiler tag does not bypass old node agent tag",
			annotations: experimentalOverride(`{"host-profiler":{"tag":"7.86.0"}}`),
			override:    tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0"}),
			wantVersion: "7.80.0",
			wantOK:      false,
		},
		{
			name:        "experimental host-profiler old tag is not rejected",
			annotations: experimentalOverride(`{"host-profiler":{"tag":"7.80.0"}}`),
			wantVersion: images.AgentLatestVersion,
			wantOK:      true,
		},
		{
			name:        "experimental host-profiler full ref does not bypass old node agent tag",
			annotations: experimentalOverride(`{"host-profiler":{"name":"gcr.io/x/host-profiler:v2"}}`),
			override:    tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0"}),
			wantVersion: "7.80.0",
			wantOK:      false,
		},
		{
			name:        "experimental host-profiler name only with old node agent tag",
			annotations: experimentalOverride(`{"host-profiler":{"name":"host-profiler"}}`),
			override:    tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0"}),
			wantVersion: "7.80.0",
			wantOK:      false,
		},
		{
			name:        "experimental agent tag does not change the checked version",
			annotations: experimentalOverride(`{"agent":{"tag":"7.90.0"}}`),
			override:    tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0"}),
			wantVersion: "7.80.0",
			wantOK:      false,
		},
		{
			name:        "experimental malformed json with old node agent tag",
			annotations: experimentalOverride(`not-json`),
			override:    tagOverride(v2alpha1.AgentImageConfig{Tag: "7.80.0"}),
			wantVersion: "7.80.0",
			wantOK:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := testutils.NewDatadogAgentBuilder().
				WithName("datadog-agent").
				WithAnnotations(tt.annotations).
				WithHostProfilerEnabled(true).
				Build()
			dda.Spec.Override = tt.override

			imageOverride := common.AgentImageConfigForComponentSpec(&dda.Spec, v2alpha1.NodeAgentComponentName)
			agentVersion := common.GetComponentVersionFromSpec(&dda.Spec, v2alpha1.NodeAgentComponentName)
			assert.Equal(t, tt.wantVersion, agentVersion)
			assert.Equal(t, !tt.wantOK, hostProfilerRequiresNewerAgent(imageOverride, agentVersion))

			hostProfilerFeat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
			reqComp := hostProfilerFeat.Configure(dda, &dda.Spec, nil)
			assert.Equal(t, tt.wantOK, reqComp.IsConfigured(), "Configure should drop the feature when the Agent version is unsupported")
			assert.Equal(t, !tt.wantOK, hostProfilerFeat.incompatibleImage)

			manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: string(apicommon.CoreAgentContainerName), Image: images.GetLatestAgentImage()},
						{Name: string(apicommon.HostProfiler), Image: images.GetLatestHostProfilerImage()},
					},
				},
			})
			manageErr := hostProfilerFeat.ManageNodeAgent(manager)
			depsErr := hostProfilerFeat.ManageDependencies(nil)
			if tt.wantOK {
				assert.NoError(t, manageErr)
				assert.True(t, manager.PodTemplateSpec().Spec.HostPID)
			} else {
				assert.ErrorIs(t, manageErr, errIncompatibleImage)
				assert.ErrorIs(t, depsErr, errIncompatibleImage)
				assert.False(t, manager.PodTemplateSpec().Spec.HostPID, "ManageNodeAgent must not mutate the pod when the image is incompatible")
				assert.Empty(t, manager.PodTemplateSpec().Spec.InitContainers)
			}
		})
	}
}

func TestHostProfilerMinimumVersionIgnoredWhenDisabled(t *testing.T) {
	dda := testutils.NewDatadogAgentBuilder().WithHostProfilerEnabled(false).Build()
	dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
		v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: "7.80.0"}},
	}

	hostProfilerFeat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
	reqComp := hostProfilerFeat.Configure(dda, &dda.Spec, nil)
	assert.False(t, reqComp.IsConfigured())
	assert.False(t, hostProfilerFeat.incompatibleImage)
	assert.NoError(t, hostProfilerFeat.ManageDependencies(nil))
}

func TestDefaultCapabilities(t *testing.T) {
	caps := defaultCapabilities()

	capSet := make(map[corev1.Capability]bool)
	for _, c := range caps {
		capSet[c] = true
	}

	assert.False(t, capSet["SYS_ADMIN"], "host-profiler should not have SYS_ADMIN")
	assert.True(t, capSet["BPF"], "host-profiler requires BPF for eBPF programs")
	assert.True(t, capSet["PERFMON"], "host-profiler requires PERFMON for perf_event_open")
	assert.True(t, capSet["CHECKPOINT_RESTORE"], "host-profiler requires CHECKPOINT_RESTORE for /proc/<pid>/map_files access")
	assert.True(t, capSet["SYS_PTRACE"], "host-profiler requires SYS_PTRACE for process tracing")
}

func Test_ManageNodeAgent_LinuxNodeSelectorPreservesExistingKeys(t *testing.T) {
	dda := testutils.NewDatadogAgentBuilder().
		WithName("datadog-agent").
		WithAnnotations(map[string]string{
			"agent.datadoghq.com/host-profiler-enabled": "true",
		}).
		Build()

	manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			NodeSelector: map[string]string{"disk": "ssd"},
			Containers: []corev1.Container{
				{Name: string(apicommon.CoreAgentContainerName), Image: images.GetLatestAgentImage()},
				{Name: string(apicommon.HostProfiler), Image: "gcr.io/datadoghq/ddot-ebpf:7.99.0"},
			},
		},
	})

	feat := buildHostProfilerFeature(nil).(*hostProfilerFeature)
	feat.Configure(dda, &dda.Spec, nil)
	require.NoError(t, feat.ManageNodeAgent(manager))

	assert.Equal(t, map[string]string{
		"disk":               "ssd",
		corev1.LabelOSStable: string(corev1.Linux),
	}, manager.PodTemplateSpec().Spec.NodeSelector)
}
