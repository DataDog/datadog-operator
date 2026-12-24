// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package gpu

import "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"

const (
	nvidiaDevicesMountPath  = "/var/run/nvidia-container-devices/all"
	nvidiaDevicesVolumeName = "nvidia-devices"
	devNullPath             = "/dev/null" // used to mount the NVIDIADevicesHostPath to /dev/null in the container, it's just used as a "signal" to the nvidia runtime to use the nvidia devices

	// On GKE COS nodes the NVIDIA driver libraries live under
	// /home/kubernetes/bin/nvidia/lib64 on the host. They are mounted into the
	// path where the nvidia-container-runtime expects the driver libraries so
	// that the agent and system-probe can load them.
	gkeCOSNVIDIADriverLib64VolumeName = "gke-nvidia-driver-lib64"
	gkeCOSNVIDIADriverLib64HostPath   = "/home/kubernetes/bin/nvidia/lib64"
	gkeCOSNVIDIADriverLib64MountPath  = "/host/run/nvidia/driver/usr/lib/x86_64-linux-gnu"
	gkeCOSNVMLLibPath                 = gkeCOSNVIDIADriverLib64MountPath + "/libnvidia-ml.so.1"

	// CDI specs written by DRA drivers on the host; the agent reads them to
	// attribute GPUs to pods that obtained them through DRA resource claims.
	cdiVolumeName = "cdi"
	cdiHostPath   = "/var/run/cdi"
	cdiMountPath  = "/host/var/run/cdi"

	// Kubelet device plugins socket directory on the host. The agent connects to the device plugin
	// sockets in it (the default of kubernetes_kubelet_deviceplugins_socketdir) to read the health
	// of the GPUs; the feature is only enabled when the directory exists in the container.
	devicePluginsVolumeName = "kubelet-device-plugins"
	devicePluginsPath       = "/var/lib/kubelet/device-plugins"

	// The kernel log device; system-probe reads GPU driver events (XIDs, NVLink faults) from it.
	kmsgVolumeName = "host-kmsg"
	kmsgPath       = "/dev/kmsg"

	// defaultGPURuntimeClass default runtime class for GPU pods
	defaultGPURuntimeClass = "nvidia"
)

// vendorMinAgentVersion is the first Agent release with the check of each non-NVIDIA vendor.
// A vendor missing here is treated as nvidia.
var vendorMinAgentVersion = map[v2alpha1.GPUVendor]string{
	v2alpha1.GPUVendorAMD: "7.86.0-0", // amd_gpu core check
}
