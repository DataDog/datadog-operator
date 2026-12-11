// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package override

import (
	"fmt"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/controller/utils"
)

// Container use to override a corev1.Container with a v2alpha1.DatadogAgentGenericContainer.
func Container(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, override *v2alpha1.DatadogAgentGenericContainer) {
	if override == nil {
		return
	}

	if override.LogLevel != nil && *override.LogLevel != "" {
		overrideLogLevel(containerName, manager, *override.LogLevel)
	}

	if override.HealthPort != nil {
		addHealthPort(containerName, manager, *override.HealthPort)
	}

	addPortsToContainer(containerName, manager, override.Ports)
	addEnvsToContainer(containerName, manager, override.Env)
	addVolMountsToContainer(containerName, manager, override.VolumeMounts)

	addEnvsToInitContainer(containerName, manager, override.Env)
	addVolMountsToInitContainer(containerName, manager, override.VolumeMounts)

	for i, container := range manager.PodTemplateSpec().Spec.Containers {
		if container.Name == string(containerName) {
			overrideContainer(&manager.PodTemplateSpec().Spec.Containers[i], override)
		}
	}

	for i, initContainer := range manager.PodTemplateSpec().Spec.InitContainers {
		if initContainer.Name == string(containerName) {
			overrideInitContainer(&manager.PodTemplateSpec().Spec.InitContainers[i], override)
		}
	}

	overrideSeccompProfile(containerName, manager, override)
	overrideAppArmorProfile(containerName, manager, override)
}

func overrideLogLevel(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, logLevel string) {
	manager.EnvVar().AddEnvVarToContainer(
		containerName,
		&corev1.EnvVar{
			Name:  constants.DDLogLevel,
			Value: logLevel,
		},
	)
}

func addPortsToContainer(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, ports []corev1.ContainerPort) {
	for _, port := range ports {
		p := port
		manager.Port().AddPortToContainer(containerName, &p)
	}
}

func addEnvsToContainer(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, envs []corev1.EnvVar) {
	for _, env := range envs {
		e := env
		manager.EnvVar().AddEnvVarToContainer(containerName, &e)
	}

}

func addEnvsToInitContainer(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, envs []corev1.EnvVar) {
	for _, env := range envs {
		e := env
		manager.EnvVar().AddEnvVarToInitContainer(containerName, &e)
	}
}

func addVolMountsToContainer(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, mounts []corev1.VolumeMount) {
	for _, mount := range mounts {
		m := mount
		manager.VolumeMount().AddVolumeMountToContainer(&m, containerName)
	}
}

func addVolMountsToInitContainer(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, mounts []corev1.VolumeMount) {
	for _, mount := range mounts {
		m := mount
		manager.VolumeMount().AddVolumeMountToInitContainer(&m, containerName)

	}
}

func addHealthPort(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, healthPort int32) {
	manager.EnvVar().AddEnvVarToContainer(
		containerName,
		&corev1.EnvVar{
			Name:  common.DDHealthPort,
			Value: strconv.Itoa(int(healthPort)),
		},
	)
}

func overrideContainer(container *corev1.Container, override *v2alpha1.DatadogAgentGenericContainer) {
	if override.Resources != nil {
		for resource, quantity := range override.Resources.Requests {
			if container.Resources.Requests == nil {
				container.Resources.Requests = corev1.ResourceList{}
			}
			container.Resources.Requests[resource] = quantity
		}

		for resource, quantity := range override.Resources.Limits {
			if container.Resources.Limits == nil {
				container.Resources.Limits = corev1.ResourceList{}
			}
			container.Resources.Limits[resource] = quantity
		}
	}

	if override.Command != nil {
		container.Command = override.Command
	}

	if override.Args != nil {
		container.Args = override.Args
	}

	// DD_HEALTH_PORT and the probes must agree, or the probes never succeed. When the health
	// port is overridden, move the probes that target the default health port to it, as the
	// Helm chart does. Probes on another port (Agent Data Plane, trace-agent) are left as is.
	healthPort := constants.DefaultAgentHealthPort
	if override.HealthPort != nil {
		healthPort = *override.HealthPort
		container.ReadinessProbe = withHealthPort(container.ReadinessProbe, healthPort)
		container.LivenessProbe = withHealthPort(container.LivenessProbe, healthPort)
		container.StartupProbe = withHealthPort(container.StartupProbe, healthPort)
	}

	// A probe override with its own handler is kept as is, explicit port included.
	if override.ReadinessProbe != nil {
		container.ReadinessProbe = overrideReadinessProbe(override.ReadinessProbe, healthPort)
	}

	if override.LivenessProbe != nil {
		container.LivenessProbe = overrideLivenessProbe(override.LivenessProbe, healthPort)
	}

	if override.StartupProbe != nil {
		container.StartupProbe = overrideStartupProbe(override.StartupProbe, healthPort)
	}

	if override.SecurityContext != nil {
		container.SecurityContext = overrideSecurityContext(container, override.SecurityContext)
	}

	// rename container at the end so previous steps can rely on defaults
	if override.Name != nil {
		container.Name = *override.Name
	}
}

func overrideInitContainer(initContainer *corev1.Container, override *v2alpha1.DatadogAgentGenericContainer) {
	if override.Name != nil {
		initContainer.Name = *override.Name
	}

	if override.Resources != nil {
		initContainer.Resources = *override.Resources
	}

	if override.Args != nil {
		initContainer.Args = override.Args
	}

	if override.SecurityContext != nil {
		initContainer.SecurityContext = override.SecurityContext
	}
}

func overrideSeccompProfile(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, override *v2alpha1.DatadogAgentGenericContainer) {
	// NOTE: for now, only support custom Seccomp Profiles on the System Probe
	if containerName == apicommon.SystemProbeContainerName {
		if override.SeccompConfig != nil && override.SeccompConfig.CustomRootPath != nil {
			vol := corev1.Volume{
				Name: common.SeccompRootVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: *override.SeccompConfig.CustomRootPath,
					},
				},
			}
			manager.Volume().AddVolume(&vol)
		}

		// ConfigMap mounted when ConfigMap is used
		if utils.UseCustomSeccompConfigMap(override.SeccompConfig) {
			vol := corev1.Volume{
				Name: common.SeccompSecurityVolumeName,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: override.SeccompConfig.CustomProfile.ConfigMap.Name,
						},
						Items: override.SeccompConfig.CustomProfile.ConfigMap.Items,
					},
				},
			}
			manager.Volume().AddVolume(&vol)

			// TODO: Support for custom Seccomp profiles on other containers will require updating the LocalhostProfile.
			// for id, container := range manager.PodTemplateSpec().Spec.InitContainers {
			// 	manager.PodTemplateSpec().Spec.InitContainers[id].SecurityContext = &corev1.SecurityContext{
			// 		SeccompProfile: &corev1.SeccompProfile{
			// 			Type:             corev1.SeccompProfileTypeLocalhost,
			// 			LocalhostProfile: ptr.To(containerName),
			// 		},
			// 	}
			// }
		}

	}
}

func overrideAppArmorProfile(containerName apicommon.AgentContainerName, manager feature.PodTemplateManagers, override *v2alpha1.DatadogAgentGenericContainer) {
	if override.AppArmorProfileName != nil {
		effectiveName := string(containerName)
		if override.Name != nil {
			effectiveName = *override.Name
		}

		// Only add the AppArmor annotation if the container actually exists in the pod spec.
		// This avoids invalid DaemonSet configurations when a container is not present
		// (e.g. security-agent is absent when directSendFromSystemProbe is enabled).
		if !podSpecHasContainer(&manager.PodTemplateSpec().Spec, effectiveName) {
			return
		}

		annotation := fmt.Sprintf("%s/%s", common.AppArmorAnnotationKey, effectiveName)
		manager.Annotation().AddAnnotation(annotation, *override.AppArmorProfileName)
	}
}

// withHealthPort returns a copy of probe that targets healthPort, if probe is an HTTP probe on the
// default Agent health port. Any other probe is returned unchanged.
func withHealthPort(probe *corev1.Probe, healthPort int32) *corev1.Probe {
	if probe == nil || probe.HTTPGet == nil || probe.HTTPGet.Port.Type != intstr.Int ||
		probe.HTTPGet.Port.IntVal != constants.DefaultAgentHealthPort {
		return probe
	}
	probe = probe.DeepCopy()
	probe.HTTPGet.Port = intstr.FromInt32(healthPort)
	return probe
}

func overrideReadinessProbe(readinessProbeOverride *corev1.Probe, healthPort int32) *corev1.Probe {
	// Add default httpGet probeHandler if probeHandler is not configured in readinessProbe override
	if !hasProbeHandler(readinessProbeOverride) {
		readinessProbeOverride.HTTPGet = &corev1.HTTPGetAction{
			Path: constants.DefaultReadinessProbeHTTPPath,
			Port: intstr.IntOrString{IntVal: healthPort}}
	}
	return readinessProbeOverride
}

func overrideLivenessProbe(livenessProbeOverride *corev1.Probe, healthPort int32) *corev1.Probe {
	// Add default httpGet probeHandler if probeHandler is not configured in livenessProbe override
	if !hasProbeHandler(livenessProbeOverride) {
		livenessProbeOverride.HTTPGet = &corev1.HTTPGetAction{
			Path: constants.DefaultLivenessProbeHTTPPath,
			Port: intstr.IntOrString{IntVal: healthPort}}
	}
	return livenessProbeOverride
}

func overrideStartupProbe(startupProbeOverride *corev1.Probe, healthPort int32) *corev1.Probe {
	// Add default httpGet probeHandler if probeHandler is not configured in startupProbe override
	if !hasProbeHandler(startupProbeOverride) {
		startupProbeOverride.HTTPGet = &corev1.HTTPGetAction{
			Path: constants.DefaultStartupProbeHTTPPath,
			Port: intstr.IntOrString{IntVal: healthPort}}
	}
	return startupProbeOverride
}

func overrideSecurityContext(container *corev1.Container, securityContext *corev1.SecurityContext) *corev1.SecurityContext {
	if securityContext.ReadOnlyRootFilesystem == nil {
		// Default to readOnlyRootFilesystem to true if not explicitly configured.
		securityContext.ReadOnlyRootFilesystem = new(true)
	}
	// if host profiler annotations enabled a seccomp profile and override doesn't provide one, carry it over
	if container.Name == string(apicommon.HostProfiler) && securityContext.SeccompProfile == nil && container.SecurityContext != nil {
		securityContext.SeccompProfile = container.SecurityContext.SeccompProfile
		if securityContext.AllowPrivilegeEscalation == nil {
			securityContext.AllowPrivilegeEscalation = new(false)
		}
	}
	return securityContext
}
