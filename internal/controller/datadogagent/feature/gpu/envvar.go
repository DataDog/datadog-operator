// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package gpu

// DDEnableGPUProbeEnvVar is the name of the system-probe gpu_monitoring module enablement knob
const DDEnableGPUProbeEnvVar = "DD_GPU_MONITORING_ENABLED"

// DDEnableGPUMonitoringCheckEnvVar is the name of the gpu core-check config enablement knob
const DDEnableGPUMonitoringCheckEnvVar = "DD_GPU_ENABLED"

// DDGPUNVMLLibPathEnvVar is the name of the core agent's NVML library path knob
const DDGPUNVMLLibPathEnvVar = "DD_GPU_NVML_LIB_PATH"

// DDGPUMonitoringNVMLLibPathEnvVar is the name of the system-probe gpu_monitoring module's NVML library path knob
const DDGPUMonitoringNVMLLibPathEnvVar = "DD_GPU_MONITORING_NVML_LIB_PATH"

// DDEnableNVMLDetectionEnvVar is deprecated and will be removed in a future release
const DDEnableNVMLDetectionEnvVar = "DD_ENABLE_NVML_DETECTION"
const NVIDIAVisibleDevicesEnvVar = "NVIDIA_VISIBLE_DEVICES"

// DDPatchCgroupPermissionsEnvVar is the name of the system-probe gpu_monitoring module cgroup permissions patch knob
const DDPatchCgroupPermissionsEnvVar = "DD_GPU_MONITORING_CONFIGURE_CGROUP_PERMS"

// DDEnableEBPFProbesEnvVar is the name of the system-probe gpu_monitoring module eBPF probes enablement knob
const DDEnableEBPFProbesEnvVar = "DD_GPU_MONITORING_ENABLE_EBPF_PROBES"

// DDEnableAMDGPUEnvVar is the name of the amd_gpu core-check enablement knob
const DDEnableAMDGPUEnvVar = "DD_GPU_AMD_ENABLED"

// AMDVisibleDevicesEnvVar tells the AMD container runtime which GPUs to expose in the container
const AMDVisibleDevicesEnvVar = "AMD_VISIBLE_DEVICES"

// DDEnableDriverEventsEnvVar is the name of the gpu_monitoring knob that enables the collection of GPU driver events from the kernel log
const DDEnableDriverEventsEnvVar = "DD_GPU_MONITORING_DRIVER_EVENTS_ENABLED"
