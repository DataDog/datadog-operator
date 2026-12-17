// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package override

import (
	"fmt"
	"reflect"
	"testing"

	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/pkg/constants"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestContainer(t *testing.T) {
	agentContainer := &corev1.Container{
		Name: string(apicommon.CoreAgentContainerName),
	}
	initVolContainer := &corev1.Container{
		Name: string(apicommon.InitVolumeContainerName),
	}
	initConfigContainer := &corev1.Container{
		Name: string(apicommon.InitConfigContainerName),
	}
	systemProbeContainer := &corev1.Container{
		Name: string(apicommon.SystemProbeContainerName),
	}
	hostProfilerContainer := &corev1.Container{
		Name: string(apicommon.HostProfiler),
		SecurityContext: &corev1.SecurityContext{
			SeccompProfile: &corev1.SeccompProfile{
				Type:             corev1.SeccompProfileTypeLocalhost,
				LocalhostProfile: ptr.To("host-profiler-seccomp"),
			},
		},
	}
	tests := []struct {
		name            string
		containerName   apicommon.AgentContainerName
		existingManager func() *fake.PodTemplateManagers
		override        v2alpha1.DatadogAgentGenericContainer
		validateManager func(t *testing.T, manager *fake.PodTemplateManagers, containerName string)
	}{
		{
			name:          "override container name",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Name: ptr.To("my-container-name"),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, "my-container-name", func(container corev1.Container) bool {
					return true
				})
			},
		},
		{
			name:          "override log level",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				LogLevel: ptr.To("debug"),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				envs := manager.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
				expectedEnvs := []*corev1.EnvVar{
					{
						Name:  constants.DDLogLevel,
						Value: "debug",
					},
				}
				assert.Equal(t, expectedEnvs, envs)
			},
		},
		{
			name:          "add ports",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
				manager.Port().AddPortToContainer(
					apicommon.CoreAgentContainerName,
					&corev1.ContainerPort{
						ContainerPort: 1234,
						Protocol:      corev1.ProtocolTCP,
					},
				)
				return manager
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Ports: []corev1.ContainerPort{
					{
						ContainerPort: 1234,
						Protocol:      corev1.ProtocolUDP,
					},
					{
						ContainerPort: 1235,
						Protocol:      corev1.ProtocolUDP,
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				ports := manager.PortMgr.PortsByC[apicommon.CoreAgentContainerName]
				expectedPorts := []*corev1.ContainerPort{
					{
						ContainerPort: 1234,
						Protocol:      corev1.ProtocolTCP,
					},
					{
						ContainerPort: 1234,
						Protocol:      corev1.ProtocolUDP,
					},
					{
						ContainerPort: 1235,
						Protocol:      corev1.ProtocolUDP,
					},
				}
				assert.Equal(t, expectedPorts, ports)
			},
		},
		{
			name:          "add envs",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
				manager.EnvVar().AddEnvVarToContainer(
					apicommon.CoreAgentContainerName,
					&corev1.EnvVar{
						Name:  "existing-env",
						Value: "some-val",
					},
				)
				return manager
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Env: []corev1.EnvVar{
					{
						Name:  "added-env-1",
						Value: "1",
					},
					{
						Name:  "added-env-2",
						Value: "2",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				envs := manager.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
				expectedEnvs := []*corev1.EnvVar{
					{
						Name:  "existing-env",
						Value: "some-val",
					},
					{
						Name:  "added-env-1",
						Value: "1",
					},
					{
						Name:  "added-env-2",
						Value: "2",
					},
				}
				assert.Equal(t, expectedEnvs, envs)
			},
		},
		{
			name:          "add volume mounts",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
				manager.VolumeMount().AddVolumeMountToContainer(
					&corev1.VolumeMount{
						Name: "existing-volume-mount",
					},
					apicommon.CoreAgentContainerName,
				)
				return manager
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				VolumeMounts: []corev1.VolumeMount{
					{
						Name: "added-volume-mount-1",
					},
					{
						Name: "added-volume-mount-2",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				mounts := manager.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName]
				expectedMounts := []*corev1.VolumeMount{
					{
						Name: "existing-volume-mount",
					},
					{
						Name: "added-volume-mount-1",
					},
					{
						Name: "added-volume-mount-2",
					},
				}
				assert.Equal(t, expectedMounts, mounts)
			},
		},
		{
			name:          "override resources - when there are none defined",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Resources: &corev1.ResourceRequirements{
					Limits: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceCPU: *resource.NewQuantity(2, resource.DecimalSI),
					},
					Requests: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceCPU: *resource.NewQuantity(1, resource.DecimalSI),
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						corev1.ResourceRequirements{
							Limits: map[corev1.ResourceName]resource.Quantity{
								corev1.ResourceCPU: *resource.NewQuantity(2, resource.DecimalSI),
							},
							Requests: map[corev1.ResourceName]resource.Quantity{
								corev1.ResourceCPU: *resource.NewQuantity(1, resource.DecimalSI),
							},
						},
						container.Resources)
				})
			},
		},
		{
			name:          "override resources - when there are some defined",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name: string(apicommon.CoreAgentContainerName),
								Resources: corev1.ResourceRequirements{
									Limits: map[corev1.ResourceName]resource.Quantity{
										corev1.ResourceCPU:    *resource.NewQuantity(2, resource.DecimalSI), // Not overridden, should be kept
										corev1.ResourceMemory: *resource.NewQuantity(2048, resource.DecimalSI),
									},
									Requests: map[corev1.ResourceName]resource.Quantity{
										corev1.ResourceCPU:    *resource.NewQuantity(1, resource.DecimalSI),
										corev1.ResourceMemory: *resource.NewQuantity(1024, resource.DecimalSI), // Not overridden, should be kept
									},
								},
							},
						},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Resources: &corev1.ResourceRequirements{
					Limits: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceMemory: *resource.NewQuantity(4096, resource.DecimalSI),
					},
					Requests: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceCPU: *resource.NewQuantity(2, resource.DecimalSI),
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						corev1.ResourceRequirements{
							Limits: map[corev1.ResourceName]resource.Quantity{
								corev1.ResourceCPU:    *resource.NewQuantity(2, resource.DecimalSI),    // Not overridden
								corev1.ResourceMemory: *resource.NewQuantity(4096, resource.DecimalSI), // Overridden
							},
							Requests: map[corev1.ResourceName]resource.Quantity{
								corev1.ResourceCPU:    *resource.NewQuantity(2, resource.DecimalSI),    // Overridden
								corev1.ResourceMemory: *resource.NewQuantity(1024, resource.DecimalSI), // Not overridden
							},
						},
						container.Resources)
				})
			},
		},
		{
			name:          "override resources - when the override specifies a 0",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name: string(apicommon.CoreAgentContainerName),
								Resources: corev1.ResourceRequirements{
									Limits: map[corev1.ResourceName]resource.Quantity{
										corev1.ResourceCPU:    *resource.NewQuantity(2, resource.DecimalSI),    // Not overridden, should be kept
										corev1.ResourceMemory: *resource.NewQuantity(2048, resource.DecimalSI), // Not overridden, should be kept
									},
									Requests: map[corev1.ResourceName]resource.Quantity{
										corev1.ResourceCPU:    *resource.NewQuantity(1, resource.DecimalSI),
										corev1.ResourceMemory: *resource.NewQuantity(1024, resource.DecimalSI), // Not overridden, should be kept
									},
								},
							},
						},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Resources: &corev1.ResourceRequirements{
					Requests: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceCPU: *resource.NewQuantity(0, resource.DecimalSI),
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						corev1.ResourceRequirements{
							Limits: map[corev1.ResourceName]resource.Quantity{
								corev1.ResourceCPU:    *resource.NewQuantity(2, resource.DecimalSI),    // Not overridden
								corev1.ResourceMemory: *resource.NewQuantity(2048, resource.DecimalSI), // Not overridden
							},
							Requests: map[corev1.ResourceName]resource.Quantity{
								corev1.ResourceCPU:    *resource.NewQuantity(0, resource.DecimalSI),    // Overridden
								corev1.ResourceMemory: *resource.NewQuantity(1024, resource.DecimalSI), // Not overridden
							},
						},
						container.Resources)
				})
			},
		},
		{
			name:          "override command",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Command: []string{"test-agent", "start"},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual([]string{"test-agent", "start"}, container.Command)
				})
			},
		},
		{
			name:          "override args",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Args: []string{"arg1", "val1"},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual([]string{"arg1", "val1"}, container.Args)
				})
			},
		},
		{
			name:          "override health port",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				HealthPort: ptr.To[int32](1234),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				envs := manager.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
				expectedEnvs := []*corev1.EnvVar{
					{
						Name:  common.DDHealthPort,
						Value: "1234",
					},
				}
				assert.Equal(t, expectedEnvs, envs)
			},
		},
		{
			name:          "override health port moves the default probes to it",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{agentContainerWithDefaultProbes()},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				HealthPort: ptr.To[int32](5556),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assert.Equal(t, []*corev1.EnvVar{{Name: common.DDHealthPort, Value: "5556"}},
					manager.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName])
				container := findContainer(t, manager, containerName)
				assertHTTPProbe(t, container.ReadinessProbe, constants.DefaultReadinessProbeHTTPPath, 5556)
				assertHTTPProbe(t, container.LivenessProbe, constants.DefaultLivenessProbeHTTPPath, 5556)
				assertHTTPProbe(t, container.StartupProbe, constants.DefaultStartupProbeHTTPPath, 5556)
				// Only the port changes: the probe settings stay the defaults.
				assert.Equal(t, constants.GetDefaultLivenessProbe().PeriodSeconds, container.LivenessProbe.PeriodSeconds)
			},
		},
		{
			name:          "override health port applies to a probe override without a handler",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{agentContainerWithDefaultProbes()},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				HealthPort:    ptr.To[int32](5556),
				LivenessProbe: &corev1.Probe{PeriodSeconds: 30, FailureThreshold: 3},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				container := findContainer(t, manager, containerName)
				assertHTTPProbe(t, container.LivenessProbe, constants.DefaultLivenessProbeHTTPPath, 5556)
				assert.Equal(t, int32(30), container.LivenessProbe.PeriodSeconds)
				assert.Equal(t, int32(3), container.LivenessProbe.FailureThreshold)
				assertHTTPProbe(t, container.ReadinessProbe, constants.DefaultReadinessProbeHTTPPath, 5556)
				assertHTTPProbe(t, container.StartupProbe, constants.DefaultStartupProbeHTTPPath, 5556)
			},
		},
		{
			name:          "override health port keeps a probe override with an explicit port",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{agentContainerWithDefaultProbes()},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				HealthPort: ptr.To[int32](5556),
				ReadinessProbe: &corev1.Probe{
					ProbeHandler: corev1.ProbeHandler{
						HTTPGet: &corev1.HTTPGetAction{Path: "/custom", Port: intstr.FromInt32(6000)},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				container := findContainer(t, manager, containerName)
				assertHTTPProbe(t, container.ReadinessProbe, "/custom", 6000)
				assertHTTPProbe(t, container.LivenessProbe, constants.DefaultLivenessProbeHTTPPath, 5556)
				assertHTTPProbe(t, container.StartupProbe, constants.DefaultStartupProbeHTTPPath, 5556)
			},
		},
		{
			name:          "override health port leaves probes on another port",
			containerName: apicommon.AgentDataPlaneContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{
							Name:           string(apicommon.AgentDataPlaneContainerName),
							LivenessProbe:  constants.GetDefaultAgentDataPlaneLivenessProbe(),
							ReadinessProbe: constants.GetDefaultAgentDataPlaneReadinessProbe(),
						}},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				HealthPort: ptr.To[int32](5556),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				container := findContainer(t, manager, containerName)
				assertHTTPProbe(t, container.LivenessProbe, constants.DefaultLivenessProbeHTTPPath, constants.DefaultADPHealthPort)
				assertHTTPProbe(t, container.ReadinessProbe, constants.DefaultReadinessProbeHTTPPath, constants.DefaultADPHealthPort)
			},
		},
		{
			name:          "override readiness probe with default HTTPGet",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				ReadinessProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{
									Path: "/ready",
									Port: intstr.IntOrString{
										IntVal: 5555,
									},
								},
							},
						},
						container.ReadinessProbe)
				})
			},
		},
		{
			name:          "override readiness probe with non-HTTPGet handler",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				ReadinessProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
					ProbeHandler: corev1.ProbeHandler{
						Exec: &corev1.ExecAction{
							Command: []string{"echo", "foo", "bar"},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
							ProbeHandler: corev1.ProbeHandler{
								Exec: &corev1.ExecAction{
									Command: []string{"echo", "foo", "bar"},
								},
							},
						},
						container.ReadinessProbe)
				})
			},
		},
		{
			name:          "override readiness probe",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				ReadinessProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
					ProbeHandler: corev1.ProbeHandler{
						HTTPGet: &corev1.HTTPGetAction{
							Path: "/some/path",
							Port: intstr.IntOrString{
								IntVal: 1234,
							},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{
									Path: "/some/path",
									Port: intstr.IntOrString{
										IntVal: 1234,
									},
								},
							},
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
						},
						container.ReadinessProbe)
				})
			},
		},
		{
			name:          "override liveness probe with default HTTPGet",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				LivenessProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{
									Path: "/live",
									Port: intstr.IntOrString{
										IntVal: 5555,
									},
								},
							},
						},
						container.LivenessProbe)
				})
			},
		},
		{
			name:          "override liveness probe with non-HTTPGet handler",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				LivenessProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
					ProbeHandler: corev1.ProbeHandler{
						Exec: &corev1.ExecAction{
							Command: []string{"echo", "foo", "bar"},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
							ProbeHandler: corev1.ProbeHandler{
								Exec: &corev1.ExecAction{
									Command: []string{"echo", "foo", "bar"},
								},
							},
						},
						container.LivenessProbe)
				})
			},
		},
		{
			name:          "override liveness probe",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				LivenessProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
					ProbeHandler: corev1.ProbeHandler{
						HTTPGet: &corev1.HTTPGetAction{
							Path: "/some/path",
							Port: intstr.IntOrString{
								IntVal: 1234,
							},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{
									Path: "/some/path",
									Port: intstr.IntOrString{
										IntVal: 1234,
									},
								},
							},
						},
						container.LivenessProbe)
				})
			},
		},
		{
			name:          "override startup probe with default HTTPGet",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				StartupProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{
									Path: "/startup",
									Port: intstr.IntOrString{
										IntVal: 5555,
									},
								},
							},
						},
						container.StartupProbe)
				})
			},
		},
		{
			name:          "override startup probe with non-HTTPGet handler",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				StartupProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
					ProbeHandler: corev1.ProbeHandler{
						Exec: &corev1.ExecAction{
							Command: []string{"echo", "foo", "bar"},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
							ProbeHandler: corev1.ProbeHandler{
								Exec: &corev1.ExecAction{
									Command: []string{"echo", "foo", "bar"},
								},
							},
						},
						container.StartupProbe)
				})
			},
		},
		{
			name:          "override startup probe",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				StartupProbe: &corev1.Probe{
					InitialDelaySeconds: 10,
					TimeoutSeconds:      5,
					PeriodSeconds:       30,
					SuccessThreshold:    1,
					FailureThreshold:    5,
					ProbeHandler: corev1.ProbeHandler{
						HTTPGet: &corev1.HTTPGetAction{
							Path: "/some/path",
							Port: intstr.IntOrString{
								IntVal: 1234,
							},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.Probe{
							InitialDelaySeconds: 10,
							TimeoutSeconds:      5,
							PeriodSeconds:       30,
							SuccessThreshold:    1,
							FailureThreshold:    5,
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{
									Path: "/some/path",
									Port: intstr.IntOrString{
										IntVal: 1234,
									},
								},
							},
						},
						container.StartupProbe)
				})
			},
		},
		{
			name:          "override security context",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SecurityContext: &corev1.SecurityContext{
					RunAsUser: ptr.To[int64](12345),
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.SecurityContext{
							RunAsUser:              ptr.To[int64](12345),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						container.SecurityContext)
				})
			},
		},
		{
			name:          "override security context read-only root filesystem",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SecurityContext: &corev1.SecurityContext{
					ReadOnlyRootFilesystem: ptr.To(false),
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.SecurityContext{
							ReadOnlyRootFilesystem: ptr.To(false),
						},
						container.SecurityContext)
				})
			},
		},
		{
			name:          "custom security context preserves operator seccomp profile",
			containerName: apicommon.HostProfiler,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*hostProfilerContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SecurityContext: &corev1.SecurityContext{
					RunAsUser: ptr.To[int64](12345),
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.SecurityContext{
							RunAsUser:                ptr.To[int64](12345),
							ReadOnlyRootFilesystem:   ptr.To(true),
							AllowPrivilegeEscalation: ptr.To(false),
							SeccompProfile: &corev1.SeccompProfile{
								Type:             corev1.SeccompProfileTypeLocalhost,
								LocalhostProfile: ptr.To("host-profiler-seccomp"),
							},
						},
						container.SecurityContext)
				})
			},
		},
		{
			name:          "custom seccomp profile takes precedence",
			containerName: apicommon.HostProfiler,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*hostProfilerContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SecurityContext: &corev1.SecurityContext{
					SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.Containers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.SecurityContext{
							ReadOnlyRootFilesystem: ptr.To(true),
							SeccompProfile:         &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
						},
						container.SecurityContext)
				})
			},
		},
		{
			name:          "override seccomp root path",
			containerName: apicommon.SystemProbeContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*systemProbeContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SeccompConfig: &v2alpha1.SeccompConfig{
					CustomRootPath: ptr.To("seccomp/path"),
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				expectedVolumes := []*corev1.Volume{
					{
						Name: "seccomp-root",
						VolumeSource: corev1.VolumeSource{
							HostPath: &corev1.HostPathVolumeSource{
								Path: "seccomp/path",
							},
						},
					},
				}
				assert.Equal(t, expectedVolumes, manager.VolumeMgr.Volumes)
			},
		},
		{
			name:          "override seccomp profile",
			containerName: apicommon.SystemProbeContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*systemProbeContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SeccompConfig: &v2alpha1.SeccompConfig{
					CustomProfile: &v2alpha1.CustomConfig{
						ConfigMap: &v2alpha1.ConfigMapConfig{
							Name: "custom-seccomp-profile",
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				expectedVolumes := []*corev1.Volume{
					{
						Name: "datadog-agent-security",
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: "custom-seccomp-profile",
								},
							},
						},
					},
				}
				assert.Equal(t, expectedVolumes, manager.VolumeMgr.Volumes)
			},
		},
		{
			name:          "override app armor profile",
			containerName: apicommon.CoreAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				AppArmorProfileName: ptr.To("my-app-armor-profile"),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				annotation := fmt.Sprintf("%s/%s", common.AppArmorAnnotationKey, apicommon.CoreAgentContainerName)
				assert.Equal(t, "my-app-armor-profile", manager.AnnotationMgr.Annotations[annotation])
			},
		},
		{
			name:          "override initContainer name",
			containerName: apicommon.InitVolumeContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{*initVolContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Name: ptr.To("my-initContainer-name"),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.InitContainers, "my-initContainer-name", func(container corev1.Container) bool {
					return true
				})
			},
		},
		{
			name:          "add initContainer envs",
			containerName: apicommon.InitVolumeContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{*initVolContainer},
					},
				})
				manager.EnvVar().AddEnvVarToInitContainer(
					apicommon.InitVolumeContainerName,
					&corev1.EnvVar{
						Name:  "existing-env",
						Value: "some-val",
					},
				)
				return manager
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Env: []corev1.EnvVar{
					{
						Name:  "added-env-1",
						Value: "1",
					},
					{
						Name:  "added-env-2",
						Value: "2",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				envs := manager.EnvVarMgr.EnvVarsByC[apicommon.InitVolumeContainerName]
				expectedEnvs := []*corev1.EnvVar{
					{
						Name:  "existing-env",
						Value: "some-val",
					},
					{
						Name:  "added-env-1",
						Value: "1",
					},
					{
						Name:  "added-env-2",
						Value: "2",
					},
				}
				assert.Equal(t, expectedEnvs, envs)
			},
		},
		{
			name:          "add initContainer volume mounts",
			containerName: apicommon.InitVolumeContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{*initVolContainer},
					},
				})
				manager.VolumeMount().AddVolumeMountToInitContainer(
					&corev1.VolumeMount{
						Name: "existing-init-container-volume-mount",
					},
					apicommon.InitVolumeContainerName,
				)
				return manager
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				VolumeMounts: []corev1.VolumeMount{
					{
						Name: "added-volume-mount-1",
					},
					{
						Name: "added-volume-mount-2",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				mounts := manager.VolumeMountMgr.VolumeMountsByC[apicommon.InitVolumeContainerName]
				expectedMounts := []*corev1.VolumeMount{
					{
						Name: "existing-init-container-volume-mount",
					},
					{
						Name: "added-volume-mount-1",
					},
					{
						Name: "added-volume-mount-2",
					},
				}
				assert.Equal(t, expectedMounts, mounts)
			},
		},
		{
			name:          "override initContainer resources",
			containerName: apicommon.InitConfigContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{*initConfigContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				Resources: &corev1.ResourceRequirements{
					Limits: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceCPU:    *resource.NewQuantity(2, resource.DecimalSI),
						corev1.ResourceMemory: resource.MustParse("2Gi"),
					},
					Requests: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceCPU:    *resource.NewQuantity(1, resource.DecimalSI),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.InitContainers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						corev1.ResourceRequirements{
							Limits: map[corev1.ResourceName]resource.Quantity{
								corev1.ResourceCPU:    *resource.NewQuantity(2, resource.DecimalSI),
								corev1.ResourceMemory: resource.MustParse("2Gi"),
							},
							Requests: map[corev1.ResourceName]resource.Quantity{
								corev1.ResourceCPU:    *resource.NewQuantity(1, resource.DecimalSI),
								corev1.ResourceMemory: resource.MustParse("1Gi"),
							},
						},
						container.Resources)
				})
			},
		},
		{
			name:          "override initContainer security context",
			containerName: apicommon.InitConfigContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{*initConfigContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SecurityContext: &corev1.SecurityContext{
					RunAsUser: ptr.To[int64](12345),
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				assertContainerMatch(t, manager.PodTemplateSpec().Spec.InitContainers, containerName, func(container corev1.Container) bool {
					return reflect.DeepEqual(
						&corev1.SecurityContext{
							RunAsUser: ptr.To[int64](12345),
						},
						container.SecurityContext)
				})
			},
		},
		{
			name:          "override app armor profile for non-existing container does not add annotation",
			containerName: apicommon.SecurityAgentContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				// Pod spec does not contain the security-agent container
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{*agentContainer},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				AppArmorProfileName: ptr.To("my-app-armor-profile"),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, containerName string) {
				annotation := fmt.Sprintf("%s/%s", common.AppArmorAnnotationKey, apicommon.SecurityAgentContainerName)
				_, found := manager.AnnotationMgr.Annotations[annotation]
				assert.False(t, found, "AppArmor annotation should not be added when container does not exist in pod spec")
			},
		},
		{
			name:          "seccomp inline ConfigData has no checksum annotation",
			containerName: apicommon.SystemProbeContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: string(apicommon.SystemProbeContainerName)}},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SeccompConfig: &v2alpha1.SeccompConfig{
					CustomProfile: &v2alpha1.CustomConfig{
						ConfigData: ptr.To("inline-seccomp-data"),
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, _ string) {
				assert.Empty(t, manager.AnnotationMgr.Annotations)
			},
		},
		{
			name:          "seccomp custom ConfigMap has no checksum annotation",
			containerName: apicommon.SystemProbeContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: string(apicommon.SystemProbeContainerName)}},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{
				SeccompConfig: &v2alpha1.SeccompConfig{
					CustomProfile: &v2alpha1.CustomConfig{
						ConfigMap: &v2alpha1.ConfigMapConfig{Name: "custom-seccomp-profile"},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, _ string) {
				expectedVolumes := []*corev1.Volume{
					{
						Name: common.SeccompSecurityVolumeName,
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{Name: "custom-seccomp-profile"},
							},
						},
					},
				}
				assert.Equal(t, expectedVolumes, manager.VolumeMgr.Volumes)
				assert.Empty(t, manager.AnnotationMgr.Annotations)
			},
		},
		{
			name:          "seccomp default profile has no checksum annotation",
			containerName: apicommon.SystemProbeContainerName,
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: string(apicommon.SystemProbeContainerName)}},
					},
				})
			},
			override: v2alpha1.DatadogAgentGenericContainer{},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers, _ string) {
				assert.Empty(t, manager.AnnotationMgr.Annotations)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manager := test.existingManager()
			Container(test.containerName, manager, &test.override)

			test.validateManager(t, manager, string(test.containerName))
		})
	}
}

func agentContainerWithDefaultProbes() corev1.Container {
	return corev1.Container{
		Name:           string(apicommon.CoreAgentContainerName),
		ReadinessProbe: constants.GetDefaultReadinessProbe(),
		LivenessProbe:  constants.GetDefaultLivenessProbe(),
		StartupProbe:   constants.GetDefaultStartupProbe(),
	}
}

func findContainer(t *testing.T, manager *fake.PodTemplateManagers, name string) corev1.Container {
	t.Helper()
	for _, container := range manager.PodTemplateSpec().Spec.Containers {
		if container.Name == name {
			return container
		}
	}
	t.Fatalf("container %s not found", name)
	return corev1.Container{}
}

func assertHTTPProbe(t *testing.T, probe *corev1.Probe, path string, port int32) {
	t.Helper()
	if !assert.NotNil(t, probe) || !assert.NotNil(t, probe.HTTPGet) {
		return
	}
	assert.Equal(t, path, probe.HTTPGet.Path)
	assert.Equal(t, port, probe.HTTPGet.Port.IntVal)
}

func assertContainerMatch(t *testing.T, containerList []corev1.Container, matchName string, matcher func(container corev1.Container) bool) {
	found := false
	for _, container := range containerList {
		if container.Name == matchName && matcher(container) {
			found = true
			break
		}
	}
	assert.Truef(t, found, "Expected value for container `%s` was not found.", matchName)
}
