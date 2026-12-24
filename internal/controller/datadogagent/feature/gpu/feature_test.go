package gpu

import (
	"path"
	"slices"
	"strings"
	"testing"

	"k8s.io/utils/ptr"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/agent"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/volume"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/override"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/providercaps"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

const alternativeRuntimeClass = "nvidia-like"

func Test_GPUMonitoringFeature_Configure(t *testing.T) {
	podResourcesSocketPath := "/var/lib/kubelet/pod-resources/"

	ddaGPUMonitoringDisabled := v2alpha1.DatadogAgent{
		Spec: v2alpha1.DatadogAgentSpec{
			Features: &v2alpha1.DatadogFeatures{
				GPU: &v2alpha1.GPUFeatureConfig{
					Enabled: ptr.To(false),
				},
			},
			Global: &v2alpha1.GlobalConfig{
				Kubelet: &v2alpha1.KubeletConfig{
					PodResourcesSocketPath: podResourcesSocketPath,
				},
			},
		},
	}
	ddaGPUMonitoringEnabled := ddaGPUMonitoringDisabled.DeepCopy()
	ddaGPUMonitoringEnabled.Spec.Features.GPU.Enabled = ptr.To(true)
	ddaGPUMonitoringEnabled.Spec.Features.GPU.PrivilegedMode = ptr.To(true)

	ddaGPUMonitoringEnabledAlternativeRuntimeClass := ddaGPUMonitoringEnabled.DeepCopy()
	ddaGPUMonitoringEnabledAlternativeRuntimeClass.Spec.Features.GPU.PodRuntimeClassName = ptr.To(alternativeRuntimeClass)

	ddaGPUMonitoringEnabledANoRuntimeClass := ddaGPUMonitoringEnabled.DeepCopy()
	ddaGPUMonitoringEnabledANoRuntimeClass.Spec.Features.GPU.PodRuntimeClassName = ptr.To("")

	ddaGPUCoreCheckOnly := ddaGPUMonitoringDisabled.DeepCopy()
	ddaGPUCoreCheckOnly.Spec.Features.GPU.Enabled = ptr.To(true)
	ddaGPUCoreCheckOnly.Spec.Features.GPU.PrivilegedMode = ptr.To(false)

	ddaGPUInvalidConfig := ddaGPUMonitoringDisabled.DeepCopy()
	ddaGPUInvalidConfig.Spec.Features.GPU.Enabled = ptr.To(false)
	ddaGPUInvalidConfig.Spec.Features.GPU.PrivilegedMode = ptr.To(true)

	ddaGPUCgroupPermissionsEnabled := ddaGPUMonitoringEnabled.DeepCopy()
	ddaGPUCgroupPermissionsEnabled.Spec.Features.GPU.PatchCgroupPermissions = ptr.To(true)

	ddaGPUDriverEventsEnabled := ddaGPUMonitoringEnabled.DeepCopy()
	ddaGPUDriverEventsEnabled.Spec.Features.GPU.DriverEvents = &v2alpha1.GPUDriverEventsConfig{Enabled: ptr.To(true)}

	ddaGPUDriverEventsDisabled := ddaGPUMonitoringEnabled.DeepCopy()
	ddaGPUDriverEventsDisabled.Spec.Features.GPU.DriverEvents = &v2alpha1.GPUDriverEventsConfig{Enabled: ptr.To(false)}

	ddaGPUDriverEventsNoPrivilegedMode := ddaGPUCoreCheckOnly.DeepCopy()
	ddaGPUDriverEventsNoPrivilegedMode.Spec.Features.GPU.DriverEvents = &v2alpha1.GPUDriverEventsConfig{Enabled: ptr.To(true)}

	GPUMonitoringAgentNodeWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers, expectedRuntimeClass string) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		// check security context capabilities
		sysProbeCapabilities := mgr.SecurityContextMgr.CapabilitiesByC[apicommon.SystemProbeContainerName]
		wantedCapabilities := agent.DefaultCapabilitiesForSystemProbe()
		wantedCapabilities = append(wantedCapabilities, corev1.Capability("MKNOD"))
		assert.True(
			t,
			apiutils.IsEqualStruct(sysProbeCapabilities, wantedCapabilities),
			"System Probe security context capabilities \ndiff = %s",
			cmp.Diff(sysProbeCapabilities, wantedCapabilities),
		)

		coreAgentCapabilities := mgr.SecurityContextMgr.CapabilitiesByC[apicommon.CoreAgentContainerName]
		assert.Contains(t, coreAgentCapabilities, corev1.Capability("MKNOD"))

		// check volume mounts
		wantCoreAgentVolMounts := []*corev1.VolumeMount{
			{
				Name:      common.SystemProbeSocketVolumeName,
				MountPath: common.SystemProbeSocketVolumePath,
				ReadOnly:  true,
			},
			{
				Name:      nvidiaDevicesVolumeName,
				MountPath: nvidiaDevicesMountPath,
				ReadOnly:  true,
			},
			{
				Name:      cdiVolumeName,
				MountPath: cdiMountPath,
				ReadOnly:  true,
			},
			{
				Name:      common.KubeletPodResourcesVolumeName,
				MountPath: podResourcesSocketPath,
				ReadOnly:  false,
			},
			{
				Name:      devicePluginsVolumeName,
				MountPath: devicePluginsPath,
				ReadOnly:  false,
			},
		}

		wantSystemProbeVolMounts := []*corev1.VolumeMount{
			{
				Name:      common.ProcdirVolumeName,
				MountPath: common.ProcdirMountPath,
				ReadOnly:  true,
			},
			{
				Name:      common.CgroupsVolumeName,
				MountPath: common.CgroupsMountPath,
				ReadOnly:  true,
			},
			{
				Name:      common.DebugfsVolumeName,
				MountPath: common.DebugfsPath,
				ReadOnly:  false,
			},
			{
				Name:      common.SystemProbeSocketVolumeName,
				MountPath: common.SystemProbeSocketVolumePath,
				ReadOnly:  false,
			},
			{
				Name:      nvidiaDevicesVolumeName,
				MountPath: nvidiaDevicesMountPath,
				ReadOnly:  true,
			},
		}

		coreAgentVolumeMounts := mgr.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName]
		assert.ElementsMatch(t, coreAgentVolumeMounts, wantCoreAgentVolMounts)

		systemProbeVolumeMounts := mgr.VolumeMountMgr.VolumeMountsByC[apicommon.SystemProbeContainerName]
		assert.ElementsMatch(t, systemProbeVolumeMounts, wantSystemProbeVolMounts)

		// check volumes
		wantVolumes := []*corev1.Volume{
			{
				Name: common.ProcdirVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: common.ProcdirHostPath,
					},
				},
			},
			{
				Name: common.CgroupsVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: common.CgroupsHostPath,
					},
				},
			},
			{
				Name: common.DebugfsVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: common.DebugfsPath,
					},
				},
			},
			{
				Name: common.SystemProbeSocketVolumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			},
			{
				Name: nvidiaDevicesVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: devNullPath,
					},
				},
			},
			{
				Name: cdiVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: cdiHostPath,
						Type: ptr.To(corev1.HostPathDirectoryOrCreate),
					},
				},
			},
			{
				Name: common.KubeletPodResourcesVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{Path: podResourcesSocketPath},
				},
			},
			{
				Name: devicePluginsVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{Path: devicePluginsPath},
				},
			},
		}

		volumes := mgr.VolumeMgr.Volumes
		assert.ElementsMatch(t, volumes, wantVolumes)

		// check env vars
		wantSystemProbeEnvVars := []*corev1.EnvVar{
			{
				Name:  common.DDSystemProbeSocket,
				Value: common.DefaultSystemProbeSocketPath,
			},
			{
				Name:  DDEnableGPUProbeEnvVar,
				Value: "true",
			},
			{
				Name:  DDEnableEBPFProbesEnvVar,
				Value: "false",
			},
			{
				Name:  NVIDIAVisibleDevicesEnvVar,
				Value: "all",
			},
		}

		wantAgentEnvVars := []*corev1.EnvVar{
			{
				Name:  common.DDKubernetesPodResourcesSocket,
				Value: path.Join(podResourcesSocketPath, "kubelet.sock"),
			},
			{
				Name:  DDEnableNVMLDetectionEnvVar,
				Value: "true",
			},
			{
				Name:  DDEnableGPUMonitoringCheckEnvVar,
				Value: "true",
			},
			{
				Name:  DDEnableGPUProbeEnvVar,
				Value: "true",
			},
			{
				Name:  DDEnableEBPFProbesEnvVar,
				Value: "false",
			},
			{
				Name:  common.DDSystemProbeSocket,
				Value: common.DefaultSystemProbeSocketPath,
			},
			{
				Name:  NVIDIAVisibleDevicesEnvVar,
				Value: "all",
			},
		}

		agentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
		assert.ElementsMatch(t, agentEnvVars, wantAgentEnvVars)

		systemProbeEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName]
		assert.ElementsMatch(t, systemProbeEnvVars, wantSystemProbeEnvVars)

		// GPU monitoring requires the host PID namespace
		assert.True(t, mgr.PodTemplateSpec().Spec.HostPID, "HostPID should be enabled for GPU monitoring")

		// Check runtime class
		if expectedRuntimeClass == "" {
			assert.Nil(t, mgr.PodTemplateSpec().Spec.RuntimeClassName)
		} else {
			assert.Equal(t, expectedRuntimeClass, *mgr.PodTemplateSpec().Spec.RuntimeClassName)
		}
	}

	GPUCoreCheckOnlyWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers, expectedRuntimeClass string) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		// check that system probe capabilities are NOT set for core-check only
		sysProbeCapabilities := mgr.SecurityContextMgr.CapabilitiesByC[apicommon.SystemProbeContainerName]
		assert.Nil(t, sysProbeCapabilities, "System Probe should not have capabilities when privileged mode is disabled")

		// check volume mounts - core agent should only have nvidia devices and kubelet socket
		wantCoreAgentVolMounts := []*corev1.VolumeMount{
			{
				Name:      nvidiaDevicesVolumeName,
				MountPath: nvidiaDevicesMountPath,
				ReadOnly:  true,
			},
			{
				Name:      cdiVolumeName,
				MountPath: cdiMountPath,
				ReadOnly:  true,
			},
			{
				Name:      common.KubeletPodResourcesVolumeName,
				MountPath: podResourcesSocketPath,
				ReadOnly:  false,
			},
			{
				Name:      devicePluginsVolumeName,
				MountPath: devicePluginsPath,
				ReadOnly:  false,
			},
		}

		coreAgentVolumeMounts := mgr.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName]
		assert.ElementsMatch(t, coreAgentVolumeMounts, wantCoreAgentVolMounts)

		// check that system probe has NO volume mounts for core-check only
		systemProbeVolumeMounts := mgr.VolumeMountMgr.VolumeMountsByC[apicommon.SystemProbeContainerName]
		assert.Empty(t, systemProbeVolumeMounts, "System Probe should not have volume mounts when privileged mode is disabled")

		// check volumes - should only have nvidia devices and kubelet socket
		wantVolumes := []*corev1.Volume{
			{
				Name: nvidiaDevicesVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: devNullPath,
					},
				},
			},
			{
				Name: cdiVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: cdiHostPath,
						Type: ptr.To(corev1.HostPathDirectoryOrCreate),
					},
				},
			},
			{
				Name: common.KubeletPodResourcesVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{Path: podResourcesSocketPath},
				},
			},
			{
				Name: devicePluginsVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{Path: devicePluginsPath},
				},
			},
		}

		volumes := mgr.VolumeMgr.Volumes
		assert.ElementsMatch(t, volumes, wantVolumes)

		// check env vars - core agent should have GPU monitoring check enabled
		wantAgentEnvVars := []*corev1.EnvVar{
			{
				Name:  common.DDKubernetesPodResourcesSocket,
				Value: path.Join(podResourcesSocketPath, "kubelet.sock"),
			},
			{
				Name:  DDEnableNVMLDetectionEnvVar,
				Value: "true",
			},
			{
				Name:  DDEnableGPUMonitoringCheckEnvVar,
				Value: "true",
			},
			{
				Name:  NVIDIAVisibleDevicesEnvVar,
				Value: "all",
			},
		}

		agentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
		assert.ElementsMatch(t, agentEnvVars, wantAgentEnvVars)

		// check that system probe has NO env vars for core-check only
		systemProbeEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName]
		assert.Empty(t, systemProbeEnvVars, "System Probe should not have env vars when privileged mode is disabled")

		// GPU monitoring requires the host PID namespace, even in core-check only mode
		assert.True(t, mgr.PodTemplateSpec().Spec.HostPID, "HostPID should be enabled for GPU monitoring")

		// Check runtime class
		if expectedRuntimeClass == "" {
			assert.Nil(t, mgr.PodTemplateSpec().Spec.RuntimeClassName)
		} else {
			assert.Equal(t, expectedRuntimeClass, *mgr.PodTemplateSpec().Spec.RuntimeClassName)
		}
	}

	GPUMonitoringWithCgroupPermissionsWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers, expectedRuntimeClass string) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		// Check that cgroup permission patching environment variable is set
		systemProbeEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName]
		cgroupPermsEnvVar := &corev1.EnvVar{
			Name:  "DD_GPU_MONITORING_CONFIGURE_CGROUP_PERMS",
			Value: "true",
		}
		assert.Contains(t, systemProbeEnvVars, cgroupPermsEnvVar, "System Probe should have cgroup permissions environment variable")

		// Check that host run volume is mounted
		hostRunVolume := &corev1.Volume{
			Name: common.HostRunVolumeName,
			VolumeSource: corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{
					Path: common.HostRunPath,
				},
			},
		}
		assert.Contains(t, mgr.VolumeMgr.Volumes, hostRunVolume, "Should have host run volume")

		// Check that host run volume is mounted in system probe
		hostRunVolumeMount := &corev1.VolumeMount{
			Name:      common.HostRunVolumeName,
			MountPath: common.HostRunMountPath,
			ReadOnly:  false,
		}
		systemProbeVolumeMounts := mgr.VolumeMountMgr.VolumeMountsByC[apicommon.SystemProbeContainerName]
		assert.Contains(t, systemProbeVolumeMounts, hostRunVolumeMount, "System Probe should have host run volume mount")
	}

	kmsgVolume := &corev1.Volume{
		Name: kmsgVolumeName,
		VolumeSource: corev1.VolumeSource{
			HostPath: &corev1.HostPathVolumeSource{
				Path: kmsgPath,
				Type: ptr.To(corev1.HostPathCharDev),
			},
		},
	}
	kmsgVolumeMount := &corev1.VolumeMount{
		Name:      kmsgVolumeName,
		MountPath: kmsgPath,
		ReadOnly:  true,
	}
	driverEventsEnvVar := &corev1.EnvVar{
		Name:  DDEnableDriverEventsEnvVar,
		Value: "true",
	}

	GPUDriverEventsWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		// SYSLOG is added on top of the default system-probe capabilities
		sysProbeCapabilities := mgr.SecurityContextMgr.CapabilitiesByC[apicommon.SystemProbeContainerName]
		wantedCapabilities := agent.DefaultCapabilitiesForSystemProbe()
		wantedCapabilities = append(wantedCapabilities, corev1.Capability("MKNOD"), corev1.Capability("SYSLOG"))
		assert.ElementsMatch(t, sysProbeCapabilities, wantedCapabilities)
		assert.NotContains(t, mgr.SecurityContextMgr.CapabilitiesByC[apicommon.CoreAgentContainerName], corev1.Capability("SYSLOG"))

		// the host's /dev/kmsg is mounted read-only in system-probe only
		assert.Contains(t, mgr.VolumeMgr.Volumes, kmsgVolume)
		assert.Contains(t, mgr.VolumeMountMgr.VolumeMountsByC[apicommon.SystemProbeContainerName], kmsgVolumeMount)
		assert.NotContains(t, mgr.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName], kmsgVolumeMount)

		// driver events are enabled in both system-probe and the core agent
		assert.Contains(t, mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName], driverEventsEnvVar)
		assert.Contains(t, mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName], driverEventsEnvVar)
	}

	GPUNoDriverEventsWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		assert.NotContains(t, mgr.SecurityContextMgr.CapabilitiesByC[apicommon.SystemProbeContainerName], corev1.Capability("SYSLOG"))
		assert.NotContains(t, mgr.VolumeMgr.Volumes, kmsgVolume)
		assert.NotContains(t, mgr.VolumeMountMgr.VolumeMountsByC[apicommon.SystemProbeContainerName], kmsgVolumeMount)
		for _, c := range []apicommon.AgentContainerName{apicommon.SystemProbeContainerName, apicommon.CoreAgentContainerName} {
			for _, envVar := range mgr.EnvVarMgr.EnvVarsByC[c] {
				assert.NotEqual(t, DDEnableDriverEventsEnvVar, envVar.Name, "container %s", c)
			}
		}
	}

	tests := test.FeatureTestSuite{
		{
			Name:          "gpu monitoring not enabled",
			DDA:           ddaGPUMonitoringDisabled.DeepCopy(),
			WantConfigure: false,
		},
		{
			Name:          "gpu core-check only (no privileged mode)",
			DDA:           ddaGPUCoreCheckOnly,
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				GPUCoreCheckOnlyWantFunc(t, mgrInterface, defaultGPURuntimeClass)
			}),
		},
		{
			Name:          "gpu monitoring enabled with privileged mode",
			DDA:           ddaGPUMonitoringEnabled,
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				GPUMonitoringAgentNodeWantFunc(t, mgrInterface, defaultGPURuntimeClass)
			}),
		},
		{
			Name:          "gpu monitoring enabled, alternative runtime class",
			DDA:           ddaGPUMonitoringEnabledAlternativeRuntimeClass,
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				GPUMonitoringAgentNodeWantFunc(t, mgrInterface, alternativeRuntimeClass)
			}),
		},

		{
			Name:          "gpu monitoring enabled, no runtime class",
			DDA:           ddaGPUMonitoringEnabledANoRuntimeClass,
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				GPUMonitoringAgentNodeWantFunc(t, mgrInterface, "")
			}),
		},
		{
			Name:          "gpu invalid config (privileged mode without core-check)",
			DDA:           ddaGPUInvalidConfig,
			WantConfigure: false,
		},
		{
			Name:          "gpu cgroup permissions enabled",
			DDA:           ddaGPUCgroupPermissionsEnabled,
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				GPUMonitoringWithCgroupPermissionsWantFunc(t, mgrInterface, defaultGPURuntimeClass)
			}),
		},
		{
			Name:          "gpu driver events enabled",
			DDA:           ddaGPUDriverEventsEnabled,
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(GPUDriverEventsWantFunc),
		},
		{
			Name:          "gpu driver events explicitly disabled",
			DDA:           ddaGPUDriverEventsDisabled,
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				GPUMonitoringAgentNodeWantFunc(t, mgrInterface, defaultGPURuntimeClass)
				GPUNoDriverEventsWantFunc(t, mgrInterface)
			}),
		},
		{
			Name:          "gpu driver events without privileged mode are ignored",
			DDA:           ddaGPUDriverEventsNoPrivilegedMode,
			WantConfigure: true,
			Agent: test.NewDefaultComponentTest().WithWantFunc(func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
				GPUCoreCheckOnlyWantFunc(t, mgrInterface, defaultGPURuntimeClass)
				GPUNoDriverEventsWantFunc(t, mgrInterface)
			}),
		},
	}

	tests.Run(t, buildFeature)
}

// Test_GPUFeature_NodeAgentProviderCapabilities verifies that the GKE COS
// NVIDIA driver lib64 host mount is injected only on the gke-cos provider, and
// into system-probe only when privileged mode is enabled, with the path of its
// NVML library in each container that mounts it.
func Test_GPUFeature_NodeAgentProviderCapabilities(t *testing.T) {
	wantVolume := corev1.Volume{
		Name: gkeCOSNVIDIADriverLib64VolumeName,
		VolumeSource: corev1.VolumeSource{
			HostPath: &corev1.HostPathVolumeSource{
				Path: gkeCOSNVIDIADriverLib64HostPath,
				Type: ptr.To(corev1.HostPathDirectoryOrCreate),
			},
		},
	}
	wantMount := corev1.VolumeMount{
		Name:      gkeCOSNVIDIADriverLib64VolumeName,
		MountPath: gkeCOSNVIDIADriverLib64MountPath,
		ReadOnly:  true,
	}

	newPodTemplate := func() *corev1.PodTemplateSpec {
		return &corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: string(apicommon.CoreAgentContainerName)},
					{Name: string(apicommon.SystemProbeContainerName)},
				},
			},
		}
	}

	getContainer := func(tmpl *corev1.PodTemplateSpec, name apicommon.AgentContainerName) corev1.Container {
		for _, c := range tmpl.Spec.Containers {
			if c.Name == string(name) {
				return c
			}
		}
		t.Fatalf("container %q not found", name)
		return corev1.Container{}
	}

	t.Run("gke-cos privileged mounts into core agent and system-probe", func(t *testing.T) {
		f := &gpuFeature{isPrivilegedModeEnabled: true}
		tmpl := newPodTemplate()
		mgr := feature.NewPodTemplateManagers(tmpl)

		providercaps.ApplyProviderCapabilities(mgr, kubernetes.GKECosProvider, f.NodeAgentProviderCapabilities())

		assert.Contains(t, tmpl.Spec.Volumes, wantVolume)
		assert.Contains(t, getContainer(tmpl, apicommon.CoreAgentContainerName).VolumeMounts, wantMount)
		assert.Contains(t, getContainer(tmpl, apicommon.SystemProbeContainerName).VolumeMounts, wantMount)
		assert.Equal(t, []string{"/host/run/nvidia/driver/usr/lib/x86_64-linux-gnu/libnvidia-ml.so.1"}, containerEnvValues(getContainer(tmpl, apicommon.CoreAgentContainerName).Env, "DD_GPU_NVML_LIB_PATH"))
		assert.Equal(t, []string{gkeCOSNVMLLibPath}, containerEnvValues(getContainer(tmpl, apicommon.SystemProbeContainerName).Env, "DD_GPU_MONITORING_NVML_LIB_PATH"))
		assert.Empty(t, containerEnvValues(getContainer(tmpl, apicommon.SystemProbeContainerName).Env, "DD_GPU_NVML_LIB_PATH"))
		assert.Empty(t, containerEnvValues(getContainer(tmpl, apicommon.CoreAgentContainerName).Env, "DD_GPU_MONITORING_NVML_LIB_PATH"))
	})

	t.Run("gke-cos non-privileged mounts into core agent only", func(t *testing.T) {
		f := &gpuFeature{isPrivilegedModeEnabled: false}
		tmpl := newPodTemplate()
		mgr := feature.NewPodTemplateManagers(tmpl)

		providercaps.ApplyProviderCapabilities(mgr, kubernetes.GKECosProvider, f.NodeAgentProviderCapabilities())

		assert.Contains(t, tmpl.Spec.Volumes, wantVolume)
		assert.Contains(t, getContainer(tmpl, apicommon.CoreAgentContainerName).VolumeMounts, wantMount)
		assert.NotContains(t, getContainer(tmpl, apicommon.SystemProbeContainerName).VolumeMounts, wantMount)
		assert.Equal(t, []string{gkeCOSNVMLLibPath}, containerEnvValues(getContainer(tmpl, apicommon.CoreAgentContainerName).Env, "DD_GPU_NVML_LIB_PATH"))
		assert.Empty(t, getContainer(tmpl, apicommon.SystemProbeContainerName).Env)
	})

	t.Run("gke-cos replaces an NVML path set earlier", func(t *testing.T) {
		f := &gpuFeature{isPrivilegedModeEnabled: true}
		tmpl := newPodTemplate()
		tmpl.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "DD_GPU_NVML_LIB_PATH", Value: "/custom/libnvidia-ml.so.1"}}
		tmpl.Spec.Containers[1].Env = []corev1.EnvVar{{Name: "DD_GPU_MONITORING_NVML_LIB_PATH", Value: "/custom/probe/libnvidia-ml.so.1"}}
		mgr := feature.NewPodTemplateManagers(tmpl)

		providercaps.ApplyProviderCapabilities(mgr, kubernetes.GKECosProvider, f.NodeAgentProviderCapabilities())

		assert.Equal(t, []corev1.EnvVar{{Name: "DD_GPU_NVML_LIB_PATH", Value: gkeCOSNVMLLibPath}}, getContainer(tmpl, apicommon.CoreAgentContainerName).Env)
		assert.Equal(t, []corev1.EnvVar{{Name: "DD_GPU_MONITORING_NVML_LIB_PATH", Value: gkeCOSNVMLLibPath}}, getContainer(tmpl, apicommon.SystemProbeContainerName).Env)
	})

	t.Run("gke-cos with vendor amd adds no NVIDIA driver libs", func(t *testing.T) {
		f := &gpuFeature{isPrivilegedModeEnabled: true, vendor: v2alpha1.GPUVendorAMD}
		tmpl := newPodTemplate()
		mgr := feature.NewPodTemplateManagers(tmpl)

		providercaps.ApplyProviderCapabilities(mgr, kubernetes.GKECosProvider, f.NodeAgentProviderCapabilities())

		assert.Empty(t, tmpl.Spec.Volumes)
		assert.Empty(t, getContainer(tmpl, apicommon.CoreAgentContainerName).VolumeMounts)
		assert.Empty(t, getContainer(tmpl, apicommon.SystemProbeContainerName).VolumeMounts)
		for _, c := range tmpl.Spec.Containers {
			assert.Empty(t, containerEnvValues(c.Env, "DD_GPU_NVML_LIB_PATH"), c.Name)
			assert.Empty(t, containerEnvValues(c.Env, "DD_GPU_MONITORING_NVML_LIB_PATH"), c.Name)
		}
	})

	t.Run("gke-cos with vendor nvidia mounts the NVIDIA driver libs", func(t *testing.T) {
		f := &gpuFeature{vendor: v2alpha1.GPUVendorNVIDIA}
		tmpl := newPodTemplate()
		mgr := feature.NewPodTemplateManagers(tmpl)

		providercaps.ApplyProviderCapabilities(mgr, kubernetes.GKECosProvider, f.NodeAgentProviderCapabilities())

		assert.Contains(t, tmpl.Spec.Volumes, wantVolume)
		assert.Contains(t, getContainer(tmpl, apicommon.CoreAgentContainerName).VolumeMounts, wantMount)
		assert.Equal(t, []string{gkeCOSNVMLLibPath}, containerEnvValues(getContainer(tmpl, apicommon.CoreAgentContainerName).Env, "DD_GPU_NVML_LIB_PATH"))
	})

	t.Run("gke-autopilot removes the CDI and device plugins volumes and mounts", func(t *testing.T) {
		f := &gpuFeature{}
		tmpl := newPodTemplate()
		mgr := feature.NewPodTemplateManagers(tmpl)
		cdiVol, cdiMount := volume.GetVolumes(cdiVolumeName, cdiHostPath, cdiMountPath, true)
		mgr.Volume().AddVolume(&cdiVol)
		mgr.VolumeMount().AddVolumeMountToContainer(&cdiMount, apicommon.CoreAgentContainerName)
		devicePluginsVol, devicePluginsMount := volume.GetVolumes(devicePluginsVolumeName, devicePluginsPath, devicePluginsPath, false)
		mgr.Volume().AddVolume(&devicePluginsVol)
		mgr.VolumeMount().AddVolumeMountToContainer(&devicePluginsMount, apicommon.CoreAgentContainerName)

		providercaps.ApplyProviderCapabilities(mgr, kubernetes.GKEAutopilotProvider, f.NodeAgentProviderCapabilities())

		assert.Empty(t, tmpl.Spec.Volumes)
		assert.Empty(t, getContainer(tmpl, apicommon.CoreAgentContainerName).VolumeMounts)
	})

	t.Run("non-autopilot provider keeps the CDI volume and mount", func(t *testing.T) {
		f := &gpuFeature{}
		tmpl := newPodTemplate()
		mgr := feature.NewPodTemplateManagers(tmpl)
		cdiVol, cdiMount := volume.GetVolumes(cdiVolumeName, cdiHostPath, cdiMountPath, true)
		mgr.Volume().AddVolume(&cdiVol)
		mgr.VolumeMount().AddVolumeMountToContainer(&cdiMount, apicommon.CoreAgentContainerName)

		providercaps.ApplyProviderCapabilities(mgr, kubernetes.DefaultProvider, f.NodeAgentProviderCapabilities())

		assert.Contains(t, tmpl.Spec.Volumes, cdiVol)
		assert.Contains(t, getContainer(tmpl, apicommon.CoreAgentContainerName).VolumeMounts, cdiMount)
	})

	t.Run("non-gke-cos provider adds nothing", func(t *testing.T) {
		f := &gpuFeature{isPrivilegedModeEnabled: true}
		tmpl := newPodTemplate()
		mgr := feature.NewPodTemplateManagers(tmpl)

		providercaps.ApplyProviderCapabilities(mgr, kubernetes.DefaultProvider, f.NodeAgentProviderCapabilities())

		assert.Empty(t, tmpl.Spec.Volumes)
		assert.Empty(t, getContainer(tmpl, apicommon.CoreAgentContainerName).VolumeMounts)
		assert.Empty(t, getContainer(tmpl, apicommon.SystemProbeContainerName).VolumeMounts)
		assert.Empty(t, getContainer(tmpl, apicommon.CoreAgentContainerName).Env)
		assert.Empty(t, getContainer(tmpl, apicommon.SystemProbeContainerName).Env)
	})
}

// Test_GPUMonitoringFeature_EBPFProbesOverride documents the escape hatch for the
// force-disabled eBPF probes: feature configuration runs before spec.override, and env
// vars merge last-writer-wins by name, so an override re-enables the probes cleanly and
// without leaving a duplicate env var behind.
func Test_GPUMonitoringFeature_EBPFProbesOverride(t *testing.T) {
	newPodTemplate := func() *corev1.PodTemplateSpec {
		return &corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: string(apicommon.CoreAgentContainerName)},
					{Name: string(apicommon.SystemProbeContainerName)},
				},
			},
		}
	}

	envVarValues := func(tmpl *corev1.PodTemplateSpec, name apicommon.AgentContainerName) []string {
		var values []string
		for _, c := range tmpl.Spec.Containers {
			if c.Name != string(name) {
				continue
			}
			for _, e := range c.Env {
				if e.Name == DDEnableEBPFProbesEnvVar {
					values = append(values, e.Value)
				}
			}
		}
		return values
	}

	tmpl := newPodTemplate()
	mgr := feature.NewPodTemplateManagers(tmpl)

	(&gpuFeature{vendor: v2alpha1.GPUVendorNVIDIA}).configureSystemProbe(mgr)

	assert.Equal(t, []string{"false"}, envVarValues(tmpl, apicommon.CoreAgentContainerName))
	assert.Equal(t, []string{"false"}, envVarValues(tmpl, apicommon.SystemProbeContainerName))

	reEnableProbes := &v2alpha1.DatadogAgentComponentOverride{
		Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
			apicommon.CoreAgentContainerName: {
				Env: []corev1.EnvVar{{Name: DDEnableEBPFProbesEnvVar, Value: "true"}},
			},
			apicommon.SystemProbeContainerName: {
				Env: []corev1.EnvVar{{Name: DDEnableEBPFProbesEnvVar, Value: "true"}},
			},
		},
	}
	override.PodTemplateSpec(logr.Discard(), mgr, reEnableProbes, v2alpha1.NodeAgentComponentName, "dda")

	// the override wins, and there is exactly one env var per container
	assert.Equal(t, []string{"true"}, envVarValues(tmpl, apicommon.CoreAgentContainerName))
	assert.Equal(t, []string{"true"}, envVarValues(tmpl, apicommon.SystemProbeContainerName))
}

func Test_GPUMonitoringFeature_AMD(t *testing.T) {
	newDDA := func(vendor *v2alpha1.GPUVendor, runtimeClass *string, agentTag string) *v2alpha1.DatadogAgent {
		gpu := &v2alpha1.GPUFeatureConfig{
			Enabled:             ptr.To(true),
			PodRuntimeClassName: runtimeClass,
		}
		gpu.Vendor = vendor
		dda := &v2alpha1.DatadogAgent{
			Spec: v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{GPU: gpu},
				Global:   &v2alpha1.GlobalConfig{Kubelet: &v2alpha1.KubeletConfig{}},
			},
		}
		if agentTag != "" {
			dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Name: "agent", Tag: agentTag}},
			}
		}
		return dda
	}
	amdOn := ptr.To(v2alpha1.GPUVendorAMD)

	withNodeAgentImage := func(dda *v2alpha1.DatadogAgent, image *v2alpha1.AgentImageConfig) *v2alpha1.DatadogAgent {
		dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.NodeAgentComponentName: {Image: image},
		}
		return dda
	}
	onAutopilot := func(dda *v2alpha1.DatadogAgent) *v2alpha1.DatadogAgent {
		dda.Annotations = map[string]string{kubernetes.ProviderAnnotationKey: kubernetes.GKEAutopilotProvider}
		return dda
	}
	bundledAgentSupportsAMD := utils.IsAboveMinVersion(images.AgentLatestVersion, vendorMinAgentVersion[v2alpha1.GPUVendorAMD], nil)
	withImageOverrideAnnotation := func(dda *v2alpha1.DatadogAgent, config string) *v2alpha1.DatadogAgent {
		dda.Annotations = map[string]string{"experimental.agent.datadoghq.com/image-override-config": config}
		return dda
	}

	amdEnvVars := []*corev1.EnvVar{
		{Name: DDEnableAMDGPUEnvVar, Value: "true"},
		{Name: AMDVisibleDevicesEnvVar, Value: "all"},
	}
	baseEnvVars := []*corev1.EnvVar{
		{Name: DDEnableGPUMonitoringCheckEnvVar, Value: "true"},
	}
	nvidiaEnvVars := []*corev1.EnvVar{
		{Name: DDEnableNVMLDetectionEnvVar, Value: "true"},
		{Name: NVIDIAVisibleDevicesEnvVar, Value: "all"},
	}

	// wantNVIDIA: the NVIDIA env vars and the nvidia-devices volume and mount are expected.
	wantFunc := func(wantAMD bool, wantRuntimeClass string, wantNVIDIA bool) func(testing.TB, feature.PodTemplateManagers) {
		return func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)
			want := append([]*corev1.EnvVar{}, baseEnvVars...)
			if wantNVIDIA {
				want = append(want, nvidiaEnvVars...)
			}
			if wantAMD {
				want = append(want, amdEnvVars...)
			}
			assert.ElementsMatch(t, want, mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName])
			assert.Empty(t, mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName])
			hasVolume := false
			for _, v := range mgr.VolumeMgr.Volumes {
				hasVolume = hasVolume || v.Name == nvidiaDevicesVolumeName
			}
			hasMount := false
			for _, m := range mgr.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName] {
				hasMount = hasMount || m.Name == nvidiaDevicesVolumeName
			}
			assert.Equal(t, wantNVIDIA, hasVolume, "nvidia-devices volume")
			assert.Equal(t, wantNVIDIA, hasMount, "nvidia-devices mount")
			if wantRuntimeClass == "" {
				assert.Nil(t, mgr.PodTemplateSpec().Spec.RuntimeClassName)
			} else {
				assert.Equal(t, wantRuntimeClass, *mgr.PodTemplateSpec().Spec.RuntimeClassName)
			}
		}
	}

	tests := test.FeatureTestSuite{
		// vendor amd adds the env vars; the RuntimeClass defaults to none, and an explicit value is kept.
		{
			Name:          "amd enabled with the runtime class unset adds amd env vars and sets no runtime class",
			DDA:           newDDA(amdOn, nil, "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, "", false)),
		},
		{
			Name:          "amd enabled with the nvidia runtime class keeps it",
			DDA:           newDDA(amdOn, ptr.To(defaultGPURuntimeClass), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, defaultGPURuntimeClass, false)),
		},
		{
			Name:          "amd enabled with an empty runtime class adds amd env vars and sets no runtime class",
			DDA:           newDDA(amdOn, ptr.To(""), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, "", false)),
		},
		{
			Name:          "amd enabled with the amd runtime class adds amd env vars and keeps it",
			DDA:           newDDA(amdOn, ptr.To("amd"), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, "amd", false)),
		},
		{
			Name:          "amd enabled with a custom runtime class keeps it",
			DDA:           newDDA(amdOn, ptr.To(alternativeRuntimeClass), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, alternativeRuntimeClass, false)),
		},
		// Without vendor amd, nothing is added, whatever the runtime class.
		{
			Name:          "amd unset skips amd env vars",
			DDA:           newDDA(nil, nil, "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, defaultGPURuntimeClass, true)),
		},
		{
			Name:          "amd unset with the amd runtime class skips amd env vars",
			DDA:           newDDA(nil, ptr.To("amd"), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, "amd", true)),
		},
		{
			Name:          "amd unset with an empty runtime class skips amd env vars",
			DDA:           newDDA(nil, ptr.To(""), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, "", true)),
		},
		{
			Name:          "vendor nvidia with the amd runtime class skips amd env vars",
			DDA:           newDDA(ptr.To(v2alpha1.GPUVendorNVIDIA), ptr.To("amd"), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, "amd", true)),
		},
		{
			Name:          "vendor nvidia with the runtime class unset keeps the nvidia default",
			DDA:           newDDA(ptr.To(v2alpha1.GPUVendorNVIDIA), nil, "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, defaultGPURuntimeClass, true)),
		},
		{
			Name:          "empty vendor keeps the nvidia default",
			DDA:           newDDA(ptr.To(v2alpha1.GPUVendor("")), nil, "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, defaultGPURuntimeClass, true)),
		},
		// Unknown vendor: falls back to nvidia, whatever the runtime class.
		{
			Name:          "unknown vendor falls back to nvidia with the runtime class unset",
			DDA:           newDDA(ptr.To(v2alpha1.GPUVendor("amdd")), nil, "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, defaultGPURuntimeClass, true)),
		},
		{
			Name:          "unknown vendor falls back to nvidia with the nvidia runtime class",
			DDA:           newDDA(ptr.To(v2alpha1.GPUVendor("amdd")), ptr.To(defaultGPURuntimeClass), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, defaultGPURuntimeClass, true)),
		},
		{
			Name:          "unknown vendor falls back to nvidia with the amd runtime class",
			DDA:           newDDA(ptr.To(v2alpha1.GPUVendor("amdd")), ptr.To("amd"), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, "amd", true)),
		},
		{
			Name:          "unknown vendor falls back to nvidia with an empty runtime class",
			DDA:           newDDA(ptr.To(v2alpha1.GPUVendor("amdd")), ptr.To(""), "7.86.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, "", true)),
		},
		// Version gate: below 7.86 only the AMD env vars are skipped; the vendor still drives the rest.
		{
			Name:          "amd enabled with the nvidia runtime class on agent 7.85.0 keeps it and skips amd env vars",
			DDA:           newDDA(amdOn, ptr.To(defaultGPURuntimeClass), "7.85.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, defaultGPURuntimeClass, false)),
		},
		{
			Name:          "amd enabled on agent 7.85.0 skips amd env vars and sets no runtime class",
			DDA:           newDDA(amdOn, nil, "7.85.0"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, "", false)),
		},
		{
			Name:          "amd enabled on agent 7.86.0-rc.3 adds amd env vars",
			DDA:           newDDA(amdOn, nil, "7.86.0-rc.3"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, "", false)),
		},
		{
			Name:          "amd enabled on custom non-semver tag adds amd env vars",
			DDA:           newDDA(amdOn, nil, "dev"),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, "", false)),
		},
		{
			Name:          "amd enabled with the bundled agent follows its version",
			DDA:           newDDA(amdOn, nil, ""),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(bundledAgentSupportsAMD, "", false)),
		},
		{
			// A tagless override (e.g. only pullPolicy) keeps the bundled image, so the gate uses its version.
			Name:          "pullPolicy-only image override uses the bundled agent version",
			DDA:           withNodeAgentImage(newDDA(amdOn, nil, ""), &v2alpha1.AgentImageConfig{PullPolicy: ptr.To(corev1.PullAlways)}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(bundledAgentSupportsAMD, "", false)),
		},
		{
			Name:          "tag in the image name adds amd env vars",
			DDA:           withNodeAgentImage(newDDA(amdOn, nil, ""), &v2alpha1.AgentImageConfig{Name: "registry.example.com:5000/agent:7.86.0"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, "", false)),
		},
		{
			Name:          "tag in the image name below 7.86.0 skips amd env vars",
			DDA:           withNodeAgentImage(newDDA(amdOn, nil, ""), &v2alpha1.AgentImageConfig{Name: "registry.example.com:5000/agent:7.85.0"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, "", false)),
		},
		{
			Name:          "experimental image override upgrading the bundled agent adds amd env vars",
			DDA:           withImageOverrideAnnotation(newDDA(amdOn, nil, ""), `{"agent":{"tag":"7.86.0"}}`),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(true, "", false)),
		},
		{
			Name:          "experimental image override downgrading the agent skips amd env vars",
			DDA:           withImageOverrideAnnotation(newDDA(amdOn, nil, "7.86.0"), `{"agent":{"tag":"7.85.0"}}`),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, "", false)),
		},
		{
			Name:          "experimental image override does not enable amd without vendor amd",
			DDA:           withImageOverrideAnnotation(newDDA(nil, nil, ""), `{"agent":{"tag":"7.86.0"}}`),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, defaultGPURuntimeClass, true)),
		},
		// GKE Autopilot ignores the vendor.
		{
			Name:          "GKE Autopilot ignores vendor amd",
			DDA:           onAutopilot(newDDA(amdOn, nil, "7.86.0")),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(wantFunc(false, defaultGPURuntimeClass, true)),
		},
	}

	tests.Run(t, buildFeature)
}

func newAMDTestDDA() *v2alpha1.DatadogAgent {
	return &v2alpha1.DatadogAgent{
		Spec: v2alpha1.DatadogAgentSpec{
			Features: &v2alpha1.DatadogFeatures{
				GPU: &v2alpha1.GPUFeatureConfig{
					Enabled: ptr.To(true),
					Vendor:  ptr.To(v2alpha1.GPUVendorAMD),
				},
			},
			Global: &v2alpha1.GlobalConfig{Kubelet: &v2alpha1.KubeletConfig{}},
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Name: "agent", Tag: "7.86.0"}},
			},
		},
	}
}

func newAMDTestAgentTemplate(env ...corev1.EnvVar) *corev1.PodTemplateSpec {
	return &corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}},
		Spec: corev1.PodSpec{
			Containers:     []corev1.Container{{Name: string(apicommon.CoreAgentContainerName), Env: env}},
			InitContainers: []corev1.Container{{Name: string(apicommon.InitConfigContainerName)}},
		},
	}
}

// spec.override.nodeAgent.runtimeClassName is applied after the features, so it still wins with vendor amd.
func Test_GPUMonitoringFeature_AMDRuntimeClassOverrideWins(t *testing.T) {
	dda := newAMDTestDDA()
	f := buildFeature(&feature.Options{Logger: logr.Discard()})
	f.Configure(dda, &dda.Spec, nil)

	tmpl := newAMDTestAgentTemplate()
	mgr := feature.NewPodTemplateManagers(tmpl)
	require.NoError(t, f.ManageNodeAgent(mgr))
	assert.Nil(t, tmpl.Spec.RuntimeClassName)

	override.PodTemplateSpec(logr.Discard(), mgr, &v2alpha1.DatadogAgentComponentOverride{RuntimeClassName: ptr.To("custom")}, v2alpha1.NodeAgentComponentName, "dda")
	assert.Equal(t, "custom", *tmpl.Spec.RuntimeClassName)
	env := tmpl.Spec.Containers[0].Env
	assert.Equal(t, []string{"true"}, containerEnvValues(env, DDEnableAMDGPUEnvVar))
	assert.Equal(t, []string{"all"}, containerEnvValues(env, AMDVisibleDevicesEnvVar))
}

func Test_GPUMonitoringFeature_AMDUserEnvWins(t *testing.T) {
	userEnv := []corev1.EnvVar{
		{Name: DDEnableAMDGPUEnvVar, Value: "false"},
		{Name: AMDVisibleDevicesEnvVar, Value: "1"},
	}

	tests := []struct {
		name string
		// preset is what spec.global.env puts on the container before the features run.
		preset []corev1.EnvVar
		// override is applied after the features, like spec.override.nodeAgent.
		override *v2alpha1.DatadogAgentComponentOverride
	}{
		{name: "spec.global.env", preset: userEnv},
		{name: "spec.override.nodeAgent.env", override: &v2alpha1.DatadogAgentComponentOverride{Env: userEnv}},
		{name: "spec.override.nodeAgent.containers.agent.env", override: &v2alpha1.DatadogAgentComponentOverride{
			Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
				apicommon.CoreAgentContainerName: {Env: userEnv},
			},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := newAMDTestDDA()
			f := buildFeature(&feature.Options{Logger: logr.Discard()})
			f.Configure(dda, &dda.Spec, nil)

			tmpl := newAMDTestAgentTemplate(tt.preset...)
			mgr := feature.NewPodTemplateManagers(tmpl)
			require.NoError(t, f.ManageNodeAgent(mgr))
			if tt.override != nil {
				override.PodTemplateSpec(logr.Discard(), mgr, tt.override, v2alpha1.NodeAgentComponentName, "dda")
			}

			env := tmpl.Spec.Containers[0].Env
			assert.Equal(t, []string{"false"}, containerEnvValues(env, DDEnableAMDGPUEnvVar))
			assert.Equal(t, []string{"1"}, containerEnvValues(env, AMDVisibleDevicesEnvVar))
		})
	}
}

// containerEnvValues returns the value of every env entry named name, to catch duplicates.
func containerEnvValues(envs []corev1.EnvVar, name string) []string {
	var values []string
	for _, env := range envs {
		if env.Name == name {
			values = append(values, env.Value)
		}
	}
	return values
}

func Test_GPUMonitoringFeature_AMDOnAutopilotStaysDegraded(t *testing.T) {
	dda := newAMDTestDDA()
	dda.Annotations = map[string]string{kubernetes.ProviderAnnotationKey: kubernetes.GKEAutopilotProvider}
	f := buildFeature(&feature.Options{Logger: logr.Discard()})
	f.Configure(dda, &dda.Spec, nil)

	// The AMD GPU check does not change the GPU feature's Autopilot support level.
	assert.Equal(t, []feature.ProviderSupportResult{
		{ID: feature.GPUIDType, Level: feature.Degraded},
	}, feature.EvaluateProviderSupport([]feature.Feature{f}, kubernetes.GKEAutopilotProvider))
}

// The suite replaces the feature logger, so the warnings are checked with a capturing logger.
func Test_GPUMonitoringFeature_AMDRuntimeClassWarning(t *testing.T) {
	const warning = "Warning: features.gpu.vendor is amd"
	tests := []struct {
		name         string
		vendor       v2alpha1.GPUVendor
		runtimeClass *string
		autopilot    bool
		agentTag     string
		wantWarning  bool
	}{
		{name: "amd with nvidia", vendor: "amd", runtimeClass: ptr.To(defaultGPURuntimeClass), wantWarning: true},
		{name: "amd with nvidia on agent 7.85.0", vendor: "amd", runtimeClass: ptr.To(defaultGPURuntimeClass), agentTag: "7.85.0", wantWarning: true},
		{name: "amd with runtime class unset"},
		{name: "amd with runtime class unset on agent 7.85.0", vendor: "amd", agentTag: "7.85.0"},
		{name: "amd with amd", vendor: "amd", runtimeClass: ptr.To("amd")},
		{name: "amd with empty runtime class", vendor: "amd", runtimeClass: ptr.To("")},
		{name: "vendor nvidia with nvidia", vendor: "nvidia", runtimeClass: ptr.To(defaultGPURuntimeClass)},
		{name: "amd with nvidia on GKE Autopilot", vendor: "amd", runtimeClass: ptr.To(defaultGPURuntimeClass), autopilot: true},
		{name: "vendor unset with runtime class unset"},
		{name: "unknown vendor with nvidia", vendor: "amdd", runtimeClass: ptr.To(defaultGPURuntimeClass)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var lines []string
			logger := funcr.New(func(prefix, args string) { lines = append(lines, prefix+" "+args) }, funcr.Options{Verbosity: 10})

			dda := newAMDTestDDA()
			dda.Spec.Features.GPU.Vendor = ptr.To(tt.vendor)
			dda.Spec.Features.GPU.PodRuntimeClassName = tt.runtimeClass
			if tt.agentTag != "" {
				dda.Spec.Override[v2alpha1.NodeAgentComponentName].Image.Tag = tt.agentTag
			}
			if tt.autopilot {
				dda.Annotations = map[string]string{kubernetes.ProviderAnnotationKey: kubernetes.GKEAutopilotProvider}
			}
			f := buildFeature(&feature.Options{Logger: logger})
			f.Configure(dda, &dda.Spec, nil)

			found := false
			for _, l := range lines {
				if strings.Contains(l, warning) {
					found = true
				}
			}
			assert.Equal(t, tt.wantWarning, found, "log lines: %v", lines)
		})
	}
}

// A new vendor only needs an entry in vendorMinAgentVersion to get its own version gate and no default RuntimeClass.
func Test_GPUMonitoringFeature_VendorTable(t *testing.T) {
	const testVendor = v2alpha1.GPUVendor("testvendor")
	vendorMinAgentVersion[testVendor] = "7.90.0-0"
	t.Cleanup(func() { delete(vendorMinAgentVersion, testVendor) })

	for tag, wantEnabled := range map[string]bool{"7.89.0": false, "7.90.0": true, "7.90.0-rc.1": true} {
		t.Run(tag, func(t *testing.T) {
			dda := newAMDTestDDA()
			dda.Spec.Features.GPU.Vendor = ptr.To(testVendor)
			dda.Spec.Override[v2alpha1.NodeAgentComponentName].Image.Tag = tag
			f := buildFeature(&feature.Options{Logger: logr.Discard()}).(*gpuFeature)
			f.Configure(dda, &dda.Spec, nil)

			assert.Equal(t, testVendor, f.vendor)
			assert.Equal(t, wantEnabled, f.vendorCheckEnabled)
			assert.Empty(t, f.podRuntimeClassName)
		})
	}
}

// In privileged mode, system-probe skips the NVIDIA-only env and mount for vendor amd but keeps the GPU module.
func Test_GPUMonitoringFeature_AMDPrivilegedSkipsNVIDIASystemProbe(t *testing.T) {
	for _, vendor := range []v2alpha1.GPUVendor{v2alpha1.GPUVendorAMD, v2alpha1.GPUVendorNVIDIA} {
		t.Run(string(vendor), func(t *testing.T) {
			dda := newAMDTestDDA()
			dda.Spec.Features.GPU.Vendor = ptr.To(vendor)
			dda.Spec.Features.GPU.PrivilegedMode = ptr.To(true)
			f := buildFeature(&feature.Options{Logger: logr.Discard()})
			f.Configure(dda, &dda.Spec, nil)

			mgr := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
			require.NoError(t, f.ManageNodeAgent(mgr))

			wantNVIDIA := vendor == v2alpha1.GPUVendorNVIDIA
			spEnv := mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName]
			hasNVIDIAEnv := false
			for _, e := range spEnv {
				hasNVIDIAEnv = hasNVIDIAEnv || e.Name == NVIDIAVisibleDevicesEnvVar
			}
			hasNVIDIAMount := false
			for _, m := range mgr.VolumeMountMgr.VolumeMountsByC[apicommon.SystemProbeContainerName] {
				hasNVIDIAMount = hasNVIDIAMount || m.Name == nvidiaDevicesVolumeName
			}
			assert.Equal(t, wantNVIDIA, hasNVIDIAEnv)
			assert.Equal(t, wantNVIDIA, hasNVIDIAMount)
			assert.Contains(t, spEnv, &corev1.EnvVar{Name: DDEnableGPUProbeEnvVar, Value: "true"})
			for _, c := range []apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.SystemProbeContainerName} {
				assert.Equal(t, wantNVIDIA, slices.Contains(mgr.SecurityContextMgr.CapabilitiesByC[c], corev1.Capability("MKNOD")), "MKNOD on %s", c)
			}
		})
	}
}

// Test_GPUMonitoringFeature_DriverEventsSupport checks that driver events are only enabled with
// privileged mode, for any vendor, and never on GKE Autopilot.
func Test_GPUMonitoringFeature_DriverEventsSupport(t *testing.T) {
	tests := []struct {
		name       string
		vendor     v2alpha1.GPUVendor
		privileged bool
		autopilot  bool
		want       bool
	}{
		{name: "nvidia privileged", vendor: v2alpha1.GPUVendorNVIDIA, privileged: true, want: true},
		{name: "nvidia not privileged", vendor: v2alpha1.GPUVendorNVIDIA},
		{name: "amd privileged", vendor: v2alpha1.GPUVendorAMD, privileged: true, want: true},
		{name: "nvidia privileged on GKE Autopilot", vendor: v2alpha1.GPUVendorNVIDIA, privileged: true, autopilot: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := newAMDTestDDA()
			dda.Spec.Features.GPU.Vendor = ptr.To(tt.vendor)
			dda.Spec.Features.GPU.PrivilegedMode = ptr.To(tt.privileged)
			dda.Spec.Features.GPU.DriverEvents = &v2alpha1.GPUDriverEventsConfig{Enabled: ptr.To(true)}
			if tt.autopilot {
				dda.Annotations = map[string]string{kubernetes.ProviderAnnotationKey: kubernetes.GKEAutopilotProvider}
			}
			f := buildFeature(&feature.Options{Logger: logr.Discard()})
			f.Configure(dda, &dda.Spec, nil)

			mgr := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
			require.NoError(t, f.ManageNodeAgent(mgr))

			hasMount := slices.ContainsFunc(mgr.VolumeMountMgr.VolumeMountsByC[apicommon.SystemProbeContainerName], func(m *corev1.VolumeMount) bool { return m.Name == kmsgVolumeName })
			hasEnv := slices.ContainsFunc(mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName], func(e *corev1.EnvVar) bool { return e.Name == DDEnableDriverEventsEnvVar })
			hasSyslog := slices.Contains(mgr.SecurityContextMgr.CapabilitiesByC[apicommon.SystemProbeContainerName], corev1.Capability("SYSLOG"))
			assert.Equal(t, tt.want, hasMount, "kmsg mount")
			assert.Equal(t, tt.want, hasEnv, "driver events env var")
			assert.Equal(t, tt.want, hasSyslog, "SYSLOG capability")
		})
	}
}
