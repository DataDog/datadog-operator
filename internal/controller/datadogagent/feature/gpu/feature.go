package gpu

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/agent"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/merger"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/volume"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/providercaps"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

func init() {
	if err := feature.Register(feature.GPUIDType, buildFeature); err != nil {
		panic(err)
	}
}

func buildFeature(options *feature.Options) feature.Feature {
	gpuFeat := &gpuFeature{}

	if options != nil {
		gpuFeat.logger = options.Logger
	}

	return gpuFeat
}

type gpuFeature struct {
	// podRuntimeClassName is the value to set in the runtimeClassName
	// configuration of the agent pod. If this is empty, the runtimeClassName
	// will not be changed.
	podRuntimeClassName     string
	podResourcesSocketPath  string
	isPrivilegedModeEnabled bool
	patchCgroupPermissions  bool
	driverEventsEnabled     bool
	// vendor is the vendor of the GPU nodes: nvidia when unset or unknown, and on Autopilot.
	vendor v2alpha1.GPUVendor
	// vendorCheckEnabled is true for a non-NVIDIA vendor whose check the node Agent supports.
	vendorCheckEnabled bool

	logger logr.Logger
}

// ID returns the ID of the Feature
func (f *gpuFeature) ID() feature.IDType {
	return feature.GPUIDType
}

// NodeAgentProviderCapabilities returns provider-conditional pod-template mutations.
// On GKE COS (NVIDIA nodes only), the NVIDIA driver libraries live outside the path the
// nvidia-container-runtime uses, so they are mounted from the host location. The containers that
// mount them get the path of their NVML library: the Agent looks for it under HOST_ROOT, which host
// SBOM and CSPM set to /host/root.
// On Talos, tracefs is a standalone mount rather than nested under the debugfs
// mount privileged mode adds, so system-probe needs it explicitly.
// On GKE Autopilot, the CDI and device plugins hostPaths are not in the WorkloadAllowlist, so they are removed.
func (f *gpuFeature) NodeAgentProviderCapabilities() providercaps.ProviderCapabilityMap {
	containers := []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}
	if f.isPrivilegedModeEnabled {
		containers = append(containers, apicommon.SystemProbeContainerName)
	}

	caps := providercaps.ProviderCapabilityMap{
		kubernetes.GKEAutopilotProvider: {
			RemoveVolumes: []string{cdiVolumeName, devicePluginsVolumeName},
		},
	}

	if f.nvidiaNodes() {
		vol, volMount := volume.GetVolumes(gkeCOSNVIDIADriverLib64VolumeName, gkeCOSNVIDIADriverLib64HostPath, gkeCOSNVIDIADriverLib64MountPath, true)
		vol.HostPath.Type = ptr.To(corev1.HostPathDirectoryOrCreate)
		envVars := []providercaps.EnvVarSet{
			{
				EnvVar:     corev1.EnvVar{Name: DDGPUNVMLLibPathEnvVar, Value: gkeCOSNVMLLibPath},
				Containers: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName},
			},
		}
		if f.isPrivilegedModeEnabled {
			envVars = append(envVars, providercaps.EnvVarSet{
				EnvVar:     corev1.EnvVar{Name: DDGPUMonitoringNVMLLibPathEnvVar, Value: gkeCOSNVMLLibPath},
				Containers: []apicommon.AgentContainerName{apicommon.SystemProbeContainerName},
			})
		}
		caps[kubernetes.GKECosProvider] = providercaps.ProviderCapabilities{
			Volumes: []providercaps.VolumeAndMount{
				{
					Volume:     vol,
					Mount:      volMount,
					Containers: containers,
				},
			},
			EnvVars: envVars,
		}
	}

	if f.isPrivilegedModeEnabled {
		caps[kubernetes.TalosProvider] = providercaps.ProviderCapabilities{
			Volumes: []providercaps.VolumeAndMount{
				providercaps.HostPathVolumeAndMount(common.TracefsVolumeName, common.TracefsPath, false, apicommon.SystemProbeContainerName),
			},
		}
	}

	return caps
}

// nvidiaNodes reports whether the GPU nodes are NVIDIA. An unconfigured feature (zero value) counts as NVIDIA.
func (f *gpuFeature) nvidiaNodes() bool {
	return f.vendor == "" || f.vendor == v2alpha1.GPUVendorNVIDIA
}

// Configure is used to configure the feature from a v2alpha1.DatadogAgent instance.
func (f *gpuFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ *v2alpha1.RemoteConfigConfiguration) (reqComp feature.RequiredComponents) {
	if ddaSpec.Features == nil || ddaSpec.Features.GPU == nil || !apiutils.BoolValue(ddaSpec.Features.GPU.Enabled) {
		return reqComp
	}

	f.isPrivilegedModeEnabled = apiutils.BoolValue(ddaSpec.Features.GPU.PrivilegedMode)
	f.patchCgroupPermissions = apiutils.BoolValue(ddaSpec.Features.GPU.PatchCgroupPermissions)

	requiredContainers := []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}
	if f.isPrivilegedModeEnabled {
		requiredContainers = append(requiredContainers, apicommon.SystemProbeContainerName)
	}

	reqComp.Agent = feature.RequiredComponent{
		IsRequired: new(true),
		Containers: requiredContainers,
	}

	gpu := ddaSpec.Features.GPU
	f.vendor = nodeVendor(dda, gpu)
	f.vendorCheckEnabled = f.vendor != v2alpha1.GPUVendorNVIDIA && f.vendorSupportedByAgent(dda, ddaSpec)
	f.driverEventsEnabled = f.driverEventsSupported(dda, gpu)

	// Only NVIDIA defines a standard RuntimeClass; other vendors default to none.
	switch {
	case gpu.PodRuntimeClassName != nil:
		f.podRuntimeClassName = *gpu.PodRuntimeClassName // "" = leave unset
		if f.vendor != v2alpha1.GPUVendorNVIDIA && f.podRuntimeClassName == defaultGPURuntimeClass {
			f.logger.Info(fmt.Sprintf("Warning: features.gpu.vendor is %s with requiredRuntimeClassName nvidia, which usually doesn't exist on %s nodes; set it to the cluster's %s RuntimeClass or \"\"", f.vendor, strings.ToUpper(string(f.vendor)), strings.ToUpper(string(f.vendor))))
		}
	case f.vendor != v2alpha1.GPUVendorNVIDIA:
		f.podRuntimeClassName = ""
	default:
		f.podRuntimeClassName = defaultGPURuntimeClass
	}

	f.podResourcesSocketPath = ddaSpec.Global.Kubelet.PodResourcesSocketPath

	return reqComp
}

// driverEventsSupported reports whether GPU driver events can be enabled. They are read by System Probe,
// so they need privilegedMode. GKE Autopilot's WorkloadAllowlist allows neither the SYSLOG
// capability nor the /dev/kmsg hostPath.
func (f *gpuFeature) driverEventsSupported(dda metav1.Object, gpu *v2alpha1.GPUFeatureConfig) bool {
	if gpu.DriverEvents == nil || !apiutils.BoolValue(gpu.DriverEvents.Enabled) {
		return false
	}
	switch {
	case !f.isPrivilegedModeEnabled:
		f.logger.Info("Warning: features.gpu.driverEvents.enabled requires features.gpu.privilegedMode, as the events are read by System Probe; not enabling GPU driver events")
	case experimental.IsAutopilotEnabled(dda):
		f.logger.Info("Warning: features.gpu.driverEvents.enabled is not supported on GKE Autopilot; not enabling GPU driver events")
	default:
		return true
	}
	return false
}

// nodeVendor returns the vendor of the GPU nodes. Autopilot has only NVIDIA GPUs, and an unset or
// unknown value is treated as nvidia.
func nodeVendor(dda metav1.Object, gpu *v2alpha1.GPUFeatureConfig) v2alpha1.GPUVendor {
	vendor := v2alpha1.GPUVendorNVIDIA
	if gpu.Vendor != nil {
		vendor = *gpu.Vendor
	}
	if _, known := vendorMinAgentVersion[vendor]; !known || experimental.IsAutopilotEnabled(dda) {
		return v2alpha1.GPUVendorNVIDIA
	}
	return vendor
}

// vendorSupportedByAgent reports whether the node Agent is recent enough for the vendor's check.
// Non-semver tags are assumed recent enough.
func (f *gpuFeature) vendorSupportedByAgent(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	version := experimental.ResolveComponentContainerVersion(dda, ddaSpec, v2alpha1.NodeAgentComponentName, apicommon.CoreAgentContainerName)
	minVersion := vendorMinAgentVersion[f.vendor]
	if !utils.IsAboveMinVersion(version, minVersion, nil) {
		f.logger.V(1).Info("features.gpu.vendor check needs a newer Agent; not enabling it", "vendor", f.vendor, "version", version, "minVersion", minVersion)
		return false
	}
	return true
}

// ManageDependencies allows a feature to manage its dependencies.
// Feature's dependencies should be added in the store.
func (f *gpuFeature) ManageDependencies(managers feature.ResourceManagers) error {
	return nil
}

// ManageClusterAgent allows a feature to configure the ClusterAgent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *gpuFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *gpuFeature) configureSystemProbe(managers feature.PodTemplateManagers) {
	// env var to enable the GPU probe module in system-probe
	enableSPEnvVar := &corev1.EnvVar{
		Name:  DDEnableGPUProbeEnvVar,
		Value: "true",
	}

	// enable gpu_monitoring module
	managers.EnvVar().AddEnvVarToContainer(apicommon.SystemProbeContainerName, enableSPEnvVar)

	// add the env var to the core agent as well, to prevent config mismatches in runtime
	managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, enableSPEnvVar)

	// In privileged mode the eBPF probes are disabled, as GPU monitoring relies on
	// the privileged host access rather than the eBPF probes.
	// This runs before spec.override is applied, and env vars merge last-writer-wins by
	// name, so a user who still needs the probes can re-enable them by setting
	// DD_GPU_MONITORING_ENABLE_EBPF_PROBES=true via spec.override.nodeAgent.containers.
	disableEBPFProbesEnvVar := &corev1.EnvVar{
		Name:  DDEnableEBPFProbesEnvVar,
		Value: "false",
	}

	// disable the eBPF probes in system-probe
	managers.EnvVar().AddEnvVarToContainer(apicommon.SystemProbeContainerName, disableEBPFProbesEnvVar)

	// add the env var to the core agent as well, so both containers agree that the
	// eBPF probes are disabled and the core GPU check does not poll a system-probe
	// module that has the probes turned off
	managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, disableEBPFProbesEnvVar)

	// annotations
	managers.Annotation().AddAnnotation(common.SystemProbeAppArmorAnnotationKey, common.SystemProbeAppArmorAnnotationValue)

	// security context capabilities
	managers.SecurityContext().AddCapabilitiesToContainer(agent.DefaultCapabilitiesForSystemProbe(), apicommon.SystemProbeContainerName)

	// We need CAP_MKNOD in both containers to be able to create the nvidia devices nodes if the driver is not loaded when the container starts
	if f.nvidiaNodes() {
		managers.SecurityContext().AddCapabilitiesToContainer([]corev1.Capability{"MKNOD"}, apicommon.SystemProbeContainerName)
		managers.SecurityContext().AddCapabilitiesToContainer([]corev1.Capability{"MKNOD"}, apicommon.CoreAgentContainerName)
	}

	// Some nvidia-container-runtime setups ignore the NVIDIA_VISIBLE_DEVICES
	// env variable. This is usually configured with the options
	//   accept-nvidia-visible-devices-envvar-when-unprivileged = true
	//   accept-nvidia-visible-devices-as-volume-mounts = true
	// in the NVIDIA container runtime config. In this case, we need to mount the
	// /var/run/nvidia-container-devices/all directory into the container, so that
	// the nvidia-container-runtime can see that we want to use all GPUs.
	nvidiaDevicesMount := &corev1.VolumeMount{
		Name:      nvidiaDevicesVolumeName,
		MountPath: nvidiaDevicesMountPath,
		ReadOnly:  true,
	}

	if f.nvidiaNodes() {
		managers.VolumeMount().AddVolumeMountToContainer(nvidiaDevicesMount, apicommon.SystemProbeContainerName)
	}

	// socket volume mount (needs write perms for the system probe container but not the others)
	procdirVol, procdirMount := volume.GetVolumes(common.ProcdirVolumeName, common.ProcdirHostPath, common.ProcdirMountPath, true)
	managers.VolumeMount().AddVolumeMountToContainer(&procdirMount, apicommon.SystemProbeContainerName)
	managers.Volume().AddVolume(&procdirVol)

	cgroupsVol, cgroupsMount := volume.GetVolumes(common.CgroupsVolumeName, common.CgroupsHostPath, common.CgroupsMountPath, true)
	managers.VolumeMount().AddVolumeMountToContainer(&cgroupsMount, apicommon.SystemProbeContainerName)
	managers.Volume().AddVolume(&cgroupsVol)

	debugfsVol, debugfsMount := volume.GetVolumes(common.DebugfsVolumeName, common.DebugfsPath, common.DebugfsPath, false)
	managers.VolumeMount().AddVolumeMountToContainer(&debugfsMount, apicommon.SystemProbeContainerName)
	managers.Volume().AddVolume(&debugfsVol)

	socketVol, socketVolMount := volume.GetVolumesEmptyDir(common.SystemProbeSocketVolumeName, common.SystemProbeSocketVolumePath, false)
	managers.Volume().AddVolume(&socketVol)
	managers.VolumeMount().AddVolumeMountToContainer(&socketVolMount, apicommon.SystemProbeContainerName)

	_, socketVolMountReadOnly := volume.GetVolumesEmptyDir(common.SystemProbeSocketVolumeName, common.SystemProbeSocketVolumePath, true)
	managers.VolumeMount().AddVolumeMountToContainer(&socketVolMountReadOnly, apicommon.CoreAgentContainerName)

	socketEnvVar := &corev1.EnvVar{
		Name:  common.DDSystemProbeSocket,
		Value: common.DefaultSystemProbeSocketPath,
	}

	managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, socketEnvVar)
	managers.EnvVar().AddEnvVarToContainer(apicommon.SystemProbeContainerName, socketEnvVar)

	// Now we need to add the NVIDIA_VISIBLE_DEVICES env var to both agents again so
	// that the nvidia runtime can expose the GPU devices in the container
	nvidiaVisibleDevicesEnvVar := &corev1.EnvVar{
		Name:  NVIDIAVisibleDevicesEnvVar,
		Value: "all",
	}

	if f.nvidiaNodes() {
		managers.EnvVar().AddEnvVarToContainer(apicommon.SystemProbeContainerName, nvidiaVisibleDevicesEnvVar)
	}
}

func (f *gpuFeature) configurePodResourcesSocket(managers feature.PodTemplateManagers) {
	if f.podResourcesSocketPath == "" {
		return
	}
	managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, &corev1.EnvVar{
		Name:  common.DDKubernetesPodResourcesSocket,
		Value: path.Join(f.podResourcesSocketPath, "kubelet.sock"),
	})

	podResourcesVol, podResourcesMount := volume.GetVolumes(common.KubeletPodResourcesVolumeName, f.podResourcesSocketPath, f.podResourcesSocketPath, false)
	managers.VolumeMount().AddVolumeMountToContainer(
		&podResourcesMount,
		apicommon.CoreAgentContainerName,
	)
	managers.Volume().AddVolume(&podResourcesVol)
}

// configureDevicePluginsSocket mounts the kubelet device plugins socket directory in the core
// agent, which reads the GPU health reported by the device plugin. It is read-write because
// connecting to a unix socket requires write permission on it.
func (f *gpuFeature) configureDevicePluginsSocket(managers feature.PodTemplateManagers) {
	devicePluginsVol, devicePluginsMount := volume.GetVolumes(devicePluginsVolumeName, devicePluginsPath, devicePluginsPath, false)
	managers.VolumeMount().AddVolumeMountToContainer(
		&devicePluginsMount,
		apicommon.CoreAgentContainerName,
	)
	managers.Volume().AddVolume(&devicePluginsVol)
}

func (f *gpuFeature) configureCgroupPermissions(managers feature.PodTemplateManagers) error {
	if !f.isPrivilegedModeEnabled {
		return errors.New("patchCgroupPermissions is only supported in privileged mode")
	}

	managers.EnvVar().AddEnvVarToContainer(apicommon.SystemProbeContainerName, &corev1.EnvVar{
		Name:  DDPatchCgroupPermissionsEnvVar,
		Value: "true",
	})

	hostRunVol, hostRunMount := volume.GetVolumes(common.HostRunVolumeName, common.HostRunPath, common.HostRunMountPath, false)
	managers.VolumeMount().AddVolumeMountToContainer(&hostRunMount, apicommon.SystemProbeContainerName)
	managers.Volume().AddVolume(&hostRunVol)

	return nil
}

// configureDriverEvents lets system-probe read GPU driver events (XIDs, NVLink faults) from the kernel log.
func (f *gpuFeature) configureDriverEvents(managers feature.PodTemplateManagers) {
	// Set on both containers: system-probe reads the events, and the core agent polls them from system-probe.
	driverEventsEnvVar := &corev1.EnvVar{
		Name:  DDEnableDriverEventsEnvVar,
		Value: "true",
	}
	managers.EnvVar().AddEnvVarToContainer(apicommon.SystemProbeContainerName, driverEventsEnvVar)
	managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, driverEventsEnvVar)

	// system-probe opens /dev/kmsg directly, so mount the host's kernel log device at the same path.
	kmsgVol, kmsgMount := volume.GetVolumes(kmsgVolumeName, kmsgPath, kmsgPath, true)
	kmsgVol.HostPath.Type = ptr.To(corev1.HostPathCharDev)
	managers.Volume().AddVolume(&kmsgVol)
	managers.VolumeMount().AddVolumeMountToContainer(&kmsgMount, apicommon.SystemProbeContainerName)

	// With kernel.dmesg_restrict=1, reading the kernel log needs CAP_SYSLOG. Kernels up to 6.8
	// also accepted CAP_SYS_ADMIN as a deprecated fallback, but newer kernels (6.11 onward) don't.
	managers.SecurityContext().AddCapabilitiesToContainer([]corev1.Capability{"SYSLOG"}, apicommon.SystemProbeContainerName)
}

// ManageNodeAgent allows a feature to configure the Node Agent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *gpuFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	// GPU monitoring watches host processes, so it needs the host PID namespace.
	// It is also required when patchCgroupPermissions is enabled, as the cgroup
	// permissions patch resolves the host pid 1 cgroup.
	managers.PodTemplateSpec().Spec.HostPID = true

	// env var to enable the GPU core check
	enableCoreCheckEnvVar := &corev1.EnvVar{
		Name:  DDEnableGPUMonitoringCheckEnvVar,
		Value: "true",
	}

	// DEPRECATED: env var to enable NVML detection, so that workloadmeta features depending on it
	// can be enabled
	nvmlDetectionEnvVar := &corev1.EnvVar{
		Name:  DDEnableNVMLDetectionEnvVar,
		Value: "true",
	}
	if f.nvidiaNodes() {
		managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, nvmlDetectionEnvVar)
	}

	// in the core agent
	managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, enableCoreCheckEnvVar)

	f.configurePodResourcesSocket(managers)
	f.configureDevicePluginsSocket(managers)

	if f.isPrivilegedModeEnabled {
		f.configureSystemProbe(managers)
	}

	if f.patchCgroupPermissions {
		if err := f.configureCgroupPermissions(managers); err != nil {
			return err
		}
	}

	if f.driverEventsEnabled {
		f.configureDriverEvents(managers)
	}

	// The agent check does not need to be manually enabled, the init config container will
	// check if GPU monitoring is enabled and will enable the check automatically (see
	// Dockerfiles/agent/cont-init.d/60-sysprobe-check.sh in the datadog-agent repo).
	managers.EnvVar().AddEnvVarToInitContainer(apicommon.InitConfigContainerName, enableCoreCheckEnvVar)

	// Now we need to add the NVIDIA_VISIBLE_DEVICES env var to both agents again so
	// that the nvidia runtime can expose the GPU devices in the container
	nvidiaVisibleDevicesEnvVar := &corev1.EnvVar{
		Name:  NVIDIAVisibleDevicesEnvVar,
		Value: "all",
	}

	if f.nvidiaNodes() {
		managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, nvidiaVisibleDevicesEnvVar)
	}

	if f.vendorCheckEnabled && f.vendor == v2alpha1.GPUVendorAMD {
		// Enable the amd_gpu core check and ask the AMD container runtime to expose all GPUs.
		// These are defaults: a value set earlier (spec.global.env) is kept, and spec.override env replaces them.
		for _, envVar := range []*corev1.EnvVar{
			{Name: DDEnableAMDGPUEnvVar, Value: "true"},
			{Name: AMDVisibleDevicesEnvVar, Value: "all"},
		} {
			if err := managers.EnvVar().AddEnvVarToContainerWithMergeFunc(apicommon.CoreAgentContainerName, envVar, merger.IgnoreNewEnvVarMergeFunction); err != nil {
				return err
			}
		}
	}

	// Some nvidia-container-runtime setups ignore the NVIDIA_VISIBLE_DEVICES
	// env variable. This is usually configured with the options
	//   accept-nvidia-visible-devices-envvar-when-unprivileged = true
	//   accept-nvidia-visible-devices-as-volume-mounts = true
	// in the NVIDIA container runtime config. In this case, we need to mount the
	// /var/run/nvidia-container-devices/all directory into the container, so that
	// the nvidia-container-runtime can see that we want to use all GPUs.
	devicesVol, devicesMount := volume.GetVolumes(nvidiaDevicesVolumeName, devNullPath, nvidiaDevicesMountPath, true)
	if f.nvidiaNodes() {
		managers.Volume().AddVolume(&devicesVol)
		managers.VolumeMount().AddVolumeMountToContainer(&devicesMount, apicommon.CoreAgentContainerName)
	}

	// Mount the host CDI spec directory so the agent can attribute GPUs allocated
	// through DRA resource claims. DirectoryOrCreate so a missing dir never blocks pod start.
	cdiVol, cdiMount := volume.GetVolumes(cdiVolumeName, cdiHostPath, cdiMountPath, true)
	cdiVol.HostPath.Type = ptr.To(corev1.HostPathDirectoryOrCreate)
	managers.Volume().AddVolume(&cdiVol)
	managers.VolumeMount().AddVolumeMountToContainer(&cdiMount, apicommon.CoreAgentContainerName)

	// Configure the runtime class for the pod
	if f.podRuntimeClassName != "" {
		managers.PodTemplateSpec().Spec.RuntimeClassName = &f.podRuntimeClassName
	}

	// The nvidia-container-runtime mounts the NVML library in the containers,
	// apart from GKE COS, where NodeAgentProviderCapabilities mounts it and
	// sets its path.

	return nil
}

// ManageSingleContainerNodeAgent allows a feature to configure the Agent container for the Node Agent's corev1.PodTemplateSpec
// if SingleContainerStrategy is enabled and can be used with the configured feature set.
// It should do nothing if the feature doesn't need to configure it.
func (f *gpuFeature) ManageSingleContainerNodeAgent(feature.PodTemplateManagers) error {
	return nil
}

// ManageClusterChecksRunner allows a feature to configure the ClusterChecksRunner's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *gpuFeature) ManageClusterChecksRunner(feature.PodTemplateManagers) error {
	return nil
}

func (f *gpuFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return nil
}
