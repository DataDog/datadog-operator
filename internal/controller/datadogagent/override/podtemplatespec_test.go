// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package override

import (
	"fmt"
	"strings"
	"testing"

	"k8s.io/utils/ptr"

	"github.com/stretchr/testify/assert"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

func TestPodTemplateSpec(t *testing.T) {
	ifNotPresent := v1.PullPolicy("IfNotPresent")
	never := v1.PullPolicy("Never")
	pullSecret := []v1.LocalObjectReference{
		{
			Name: "otherPullSecretName",
		},
	}

	tests := []struct {
		name            string
		existingManager func() *fake.PodTemplateManagers
		override        v2alpha1.DatadogAgentComponentOverride
		validateManager func(t *testing.T, manager *fake.PodTemplateManagers)
	}{
		{
			name: "override service account name",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.ServiceAccountName = "old-service-account"
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				ServiceAccountName: ptr.To("new-service-account"),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assert.Equal(t, "new-service-account", manager.PodTemplateSpec().Spec.ServiceAccountName)
			},
		},
		{
			name: "given URI, override image name, tag; don't override a nonAgentContainer",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0", nonAgentName: "someregistry.com/datadog/non-agent:1.1.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name: "custom-agent",
					Tag:  "latest",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/datadog/custom-agent:latest", nonAgentName: "someregistry.com/datadog/non-agent:1.1.0"},
					t,
				)
			},
		},
		{
			name: "01: given URI, override image name, tag, JMX",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name:       "custom-agent",
					Tag:        "latest",
					JMXEnabled: true,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/datadog/custom-agent:latest-jmx"},
					t,
				)
			},
		},
		{
			name: "02: given URI, override image name, tag",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name: "custom-agent",
					Tag:  "latest",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/datadog/custom-agent:latest"},
					t,
				)
			},
		},
		{
			name: "03: given URI, override image tag",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Tag: "latest",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/datadog/agent:latest"},
					t,
				)
			},
		},
		{
			name: "04: given URI, override image with name:tag, full name takes precedence",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name:       "agent:9.99.9",
					Tag:        "latest",
					JMXEnabled: true,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/datadog/agent:9.99.9"},
					t,
				)
			},
		},
		{
			name: "05: given URI, override image name and JMX, retain tag",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name:       "custom-agent",
					JMXEnabled: true,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/datadog/custom-agent:7.38.0-jmx"},
					t,
				)
			},
		},
		{
			name: "06: given URI, override image with JMX tag and flag, don't duplicate jmx suffix",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Tag:        "latest-jmx",
					JMXEnabled: true,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/datadog/agent:latest-jmx"},
					t,
				)
			},
		},
		{
			name: "07: given URI with JMX tag, override image with JMX false",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0-jmx"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					JMXEnabled: false,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"},
					t,
				)
			},
		},
		{
			name: "11: given URI, override image with repo name:tag, full name takes precedence",
			// related to 09 Name precedence.
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name: "repo/agent:latest",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "repo/agent:latest"},
					t,
				)
			},
		},
		{
			name: "12: given image URI, override with short URI, full name takes precedence",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name: "someregistry.com/agent:latest",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/agent:latest"},
					t,
				)
			},
		},
		{
			name: "13: given short URI, override with name, tag",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name: "agent",
					Tag:  "latest",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/agent:latest"},
					t,
				)
			},
		},
		{
			name: "14: given long URI, override with name, tag",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/a/b/c/agent:7.38.0"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name:       "cluster-agent",
					JMXEnabled: true,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(
					manager,
					containerImageOptions{name: "someregistry.com/a/b/c/cluster-agent:7.38.0-jmx"},
					t,
				)
			},
		},
		{
			name: "15: given long URI, override name with slash, overrides name in current image",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(containerImageOptions{name: "someregistry.com/datadog/agent:9.99"}, t)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name: "otherregistry.com/agent",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(manager, containerImageOptions{name: "someregistry.com/datadog/otherregistry.com/agent:9.99"}, t)
			},
		},
		{
			name: "16: override image pull policy",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(
					containerImageOptions{
						name:       "someregistry.com/datadog/agent:9.99",
						pullPolicy: "IfNotPresent",
					},
					t,
				)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					PullPolicy: &never,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(manager, containerImageOptions{
					name:       "someregistry.com/datadog/agent:9.99",
					pullPolicy: "Never",
				}, t)
			},
		},
		{
			name: "17: override image pull policy and pull secrets",
			existingManager: func() *fake.PodTemplateManagers {
				return fakePodTemplateManagersWithImageOverride(
					containerImageOptions{
						name:           "someregistry.com/datadog/agent:9.99",
						pullPolicy:     "Always",
						pullSecretName: "pullSecretName",
					},
					t,
				)
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					PullPolicy:  &ifNotPresent,
					PullSecrets: &pullSecret,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assertImageConfigValues(manager, containerImageOptions{
					name:           "someregistry.com/datadog/agent:9.99",
					pullPolicy:     "IfNotPresent",
					pullSecretName: "otherPullSecretName",
				}, t)
			},
		},
		{
			name: "image override does not rewrite host-profiler images but applies pull policy",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{
					Spec: v1.PodSpec{
						Containers: []v1.Container{
							{Name: string(apicommon.CoreAgentContainerName), Image: "agent:old"},
							{Name: string(apicommon.HostProfiler), Image: "profiler:old"},
						},
						InitContainers: []v1.Container{
							{Name: string(apicommon.InitVolumeContainerName), Image: "agent:old"},
							{Name: string(apicommon.HostProfilerSeccompSetupContainerName), Image: "profiler:old"},
						},
					},
				})
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{Name: "agent", Tag: "new", PullPolicy: &ifNotPresent},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				for _, c := range manager.PodTemplateSpec().Spec.Containers {
					if c.Name == string(apicommon.HostProfiler) {
						assert.Equal(t, "profiler:old", c.Image, "host-profiler image must not be overridden")
					} else {
						assert.NotEqual(t, "profiler:old", c.Image, "container %s image should have been overridden", c.Name)
					}
					assert.Equal(t, v1.PullIfNotPresent, c.ImagePullPolicy, "container %s pull policy should have been overridden", c.Name)
				}
				for _, c := range manager.PodTemplateSpec().Spec.InitContainers {
					if c.Name == string(apicommon.HostProfilerSeccompSetupContainerName) {
						assert.Equal(t, "profiler:old", c.Image, "host-profiler-seccomp-setup image must not be overridden")
					} else {
						assert.NotEqual(t, "profiler:old", c.Image, "init container %s image should have been overridden", c.Name)
					}
					assert.Equal(t, v1.PullIfNotPresent, c.ImagePullPolicy, "init container %s pull policy should have been overridden", c.Name)
				}
			},
		},
		{
			name: "add envs",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})

				manager.EnvVar().AddEnvVar(&v1.EnvVar{
					Name:  "existing-env",
					Value: "123",
				})

				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Env: []v1.EnvVar{
					{
						Name:  "added-env",
						Value: "456",
					},
					{
						Name: "added-env-valuefrom",
						ValueFrom: &v1.EnvVarSource{
							FieldRef: &v1.ObjectFieldSelector{
								FieldPath: common.FieldPathStatusPodIP,
							},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				expectedEnvs := []*v1.EnvVar{
					{
						Name:  "existing-env",
						Value: "123",
					},
					{
						Name:  "added-env",
						Value: "456",
					},
					{
						Name: "added-env-valuefrom",
						ValueFrom: &v1.EnvVarSource{
							FieldRef: &v1.ObjectFieldSelector{
								FieldPath: common.FieldPathStatusPodIP,
							},
						},
					},
				}

				for _, envs := range manager.EnvVarMgr.EnvVarsByC {
					assert.Equal(t, expectedEnvs, envs)
				}
			},
		},
		{
			// Note: this test is for the node agent (hardcoded in t.Run).
			name: "add custom configs",
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
					v2alpha1.AgentGeneralConfigFile: {
						ConfigMap: &v2alpha1.ConfigMapConfig{
							Name: "custom-config",
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				found := false
				for _, vol := range manager.VolumeMgr.Volumes {
					if vol.Name == fmt.Sprintf("%s-%s", getDefaultConfigMapName("datadog-agent", string(v2alpha1.AgentGeneralConfigFile)), strings.ToLower(string(v2alpha1.NodeAgentComponentName))) {
						found = true
						break
					}
				}
				assert.True(t, found)
			},
		},
		{
			name: "override confd with configMap",
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				ExtraConfd: &v2alpha1.MultiCustomConfig{
					ConfigMap: &v2alpha1.ConfigMapConfig{
						Name: "extra-confd",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				found := false
				for _, vol := range manager.VolumeMgr.Volumes {
					if vol.Name == common.ConfdVolumeName {
						found = true
						break
					}
				}
				assert.True(t, found)
			},
		},
		{
			name: "override confd with configData",
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				ExtraConfd: &v2alpha1.MultiCustomConfig{
					ConfigDataMap: map[string]string{
						"path_to_file.yaml": "yaml: data",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				found := false
				for _, vol := range manager.VolumeMgr.Volumes {
					if vol.Name == common.ConfdVolumeName {
						found = true
						break
					}
				}
				assert.True(t, found)
			},
		},
		{
			name: "override checksd with configMap",
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				ExtraChecksd: &v2alpha1.MultiCustomConfig{
					ConfigMap: &v2alpha1.ConfigMapConfig{
						Name: "extra-checksd",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				found := false
				for _, vol := range manager.VolumeMgr.Volumes {
					if vol.Name == common.ChecksdVolumeName {
						found = true
						break
					}
				}
				assert.True(t, found)
			},
		},
		{
			name: "override checksd with configData",
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				ExtraChecksd: &v2alpha1.MultiCustomConfig{
					ConfigDataMap: map[string]string{
						"path_to_file.py": "print('hello')",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				found := false
				for _, vol := range manager.VolumeMgr.Volumes {
					if vol.Name == common.ChecksdVolumeName {
						found = true
						break
					}
				}
				assert.True(t, found)
			},
		},
		{
			name: "empty confd configDataMap does not add volume",
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				ExtraConfd: &v2alpha1.MultiCustomConfig{
					ConfigDataMap: map[string]string{},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				for _, vol := range manager.VolumeMgr.Volumes {
					assert.NotEqual(t, common.ConfdVolumeName, vol.Name, "confd volume should not be added for empty configDataMap")
				}
			},
		},
		{
			name: "empty checksd configDataMap does not add volume",
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				ExtraChecksd: &v2alpha1.MultiCustomConfig{
					ConfigDataMap: map[string]string{},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				for _, vol := range manager.VolumeMgr.Volumes {
					assert.NotEqual(t, common.ChecksdVolumeName, vol.Name, "checksd volume should not be added for empty configDataMap")
				}
			},
		},
		{
			// This test is pretty simple because "container_test.go" already tests overriding containers
			name: "override containers",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{
					Spec: v1.PodSpec{
						Containers: []v1.Container{
							{Name: string(apicommon.CoreAgentContainerName)},
							{Name: string(apicommon.ClusterAgentContainerName)},
						},
						InitContainers: []v1.Container{
							{Name: string(apicommon.InitConfigContainerName)},
						},
					},
				})

				manager.EnvVarMgr.AddEnvVarToContainer(
					apicommon.ClusterAgentContainerName,
					&v1.EnvVar{
						Name:  constants.DDLogLevel,
						Value: "info",
					},
				)

				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
					apicommon.ClusterAgentContainerName: {
						LogLevel: ptr.To("trace"),
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				envSet := false

				for _, env := range manager.EnvVarMgr.EnvVarsByC[apicommon.ClusterAgentContainerName] {
					if env.Name == constants.DDLogLevel && env.Value == "trace" {
						envSet = true
						break
					}
				}

				assert.True(t, envSet)
			},
		},
		{
			name: "add volumes",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})

				manager.Volume().AddVolume(&v1.Volume{
					Name: "existing-volume",
				})

				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Volumes: []v1.Volume{
					{
						Name: "added-volume",
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				expectedVolumes := []*v1.Volume{
					{
						Name: "existing-volume",
					},
					{
						Name: "added-volume",
					},
				}

				assert.Equal(t, expectedVolumes, manager.VolumeMgr.Volumes)
			},
		},
		{
			name: "override security context",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.SecurityContext = &v1.PodSecurityContext{
					RunAsUser: ptr.To[int64](1234),
				}
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				SecurityContext: &v1.PodSecurityContext{
					RunAsUser: ptr.To[int64](5678),
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assert.Equal(t, int64(5678), *manager.PodTemplateSpec().Spec.SecurityContext.RunAsUser)
			},
		},
		{
			name: "override priority class name",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.PriorityClassName = "old-name"
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				PriorityClassName: ptr.To("new-name"),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assert.Equal(t, "new-name", manager.PodTemplateSpec().Spec.PriorityClassName)
			},
		},
		{
			name: "override runtime class name",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.RuntimeClassName = ptr.To("old-name")
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				RuntimeClassName: ptr.To("new-name"),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assert.Equal(t, "new-name", *manager.PodTemplateSpec().Spec.RuntimeClassName)
			},
		},
		{
			name: "override affinity",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.Affinity = &v1.Affinity{
					NodeAffinity: &v1.NodeAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{
							NodeSelectorTerms: []v1.NodeSelectorTerm{
								{
									MatchExpressions: []v1.NodeSelectorRequirement{
										{
											Key:      "node-label-1",
											Operator: v1.NodeSelectorOpExists,
										},
									},
								},
							},
						},
					},
					PodAffinity: &v1.PodAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{
							{
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"pod-label-1": "value-1",
									},
								},
								TopologyKey: v1.LabelHostname,
							},
						},
					},
					PodAntiAffinity: &v1.PodAntiAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{
							{
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"pod-label-2": "value-2",
									},
								},
								TopologyKey: v1.LabelHostname,
							},
						},
					},
				}
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Affinity: &v1.Affinity{
					NodeAffinity: &v1.NodeAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{
							NodeSelectorTerms: []v1.NodeSelectorTerm{
								{
									MatchExpressions: []v1.NodeSelectorRequirement{
										{
											Key:      "node-label-2",
											Operator: v1.NodeSelectorOpExists,
										},
									},
								},
								{
									MatchExpressions: []v1.NodeSelectorRequirement{
										{
											Key:      "node-label-3",
											Operator: v1.NodeSelectorOpExists,
										},
									},
								},
							},
						},
					},
					PodAffinity: &v1.PodAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{
							{
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"pod-label-3": "value-3",
									},
								},
								TopologyKey: v1.LabelHostname,
							},
						},
					},
					PodAntiAffinity: &v1.PodAntiAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{
							{
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"pod-label-4": "value-4",
									},
								},
								TopologyKey: v1.LabelHostname,
							},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				expectedAffinity := &v1.Affinity{
					NodeAffinity: &v1.NodeAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{
							NodeSelectorTerms: []v1.NodeSelectorTerm{
								{
									MatchExpressions: []v1.NodeSelectorRequirement{
										{
											Key:      "node-label-1",
											Operator: v1.NodeSelectorOpExists,
										},
										{
											Key:      "node-label-2",
											Operator: v1.NodeSelectorOpExists,
										},
									},
								},
								{
									MatchExpressions: []v1.NodeSelectorRequirement{
										{
											Key:      "node-label-1",
											Operator: v1.NodeSelectorOpExists,
										},
										{
											Key:      "node-label-3",
											Operator: v1.NodeSelectorOpExists,
										},
									},
								},
							},
						},
					},
					PodAffinity: &v1.PodAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{
							{
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"pod-label-1": "value-1",
									},
								},
								TopologyKey: v1.LabelHostname,
							},
							{
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"pod-label-3": "value-3",
									},
								},
								TopologyKey: v1.LabelHostname,
							},
						},
					},
					PodAntiAffinity: &v1.PodAntiAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{
							{
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"pod-label-2": "value-2",
									},
								},
								TopologyKey: v1.LabelHostname,
							},
							{
								LabelSelector: &metav1.LabelSelector{
									MatchLabels: map[string]string{
										"pod-label-4": "value-4",
									},
								},
								TopologyKey: v1.LabelHostname,
							},
						},
					},
				}
				assert.Equal(t, expectedAffinity, manager.PodTemplateSpec().Spec.Affinity)
			},
		},
		{
			name: "override dns policy",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.DNSPolicy = v1.DNSClusterFirst
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				DNSPolicy: newDNSPolicyPointer(v1.DNSClusterFirstWithHostNet),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assert.Equal(t, v1.DNSClusterFirstWithHostNet, manager.PodTemplateSpec().Spec.DNSPolicy)
			},
		},
		{
			name: "override dns config",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.DNSConfig = &v1.PodDNSConfig{
					Nameservers: []string{
						"10.9.8.7",
					},
					Searches: []string{
						"dns-search-1", "dns-search-2", "dns-search-3",
					},
					Options: []v1.PodDNSConfigOption{
						{
							Name:  "",
							Value: ptr.To("value-0"),
						},
						{
							Name:  "",
							Value: ptr.To("value-1"),
						},
					},
				}
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				DNSConfig: &v1.PodDNSConfig{
					Nameservers: []string{
						"10.9.8.7", "10.9.8.4",
					},
					Searches: []string{
						"dns-search-1", "dns-search-2",
					},
					Options: []v1.PodDNSConfigOption{
						{
							Name:  "DNSResolver1",
							Value: ptr.To("value-2"),
						},
						{
							Name:  "DNSResolver2",
							Value: ptr.To("value-3"),
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				expectedConfig := &v1.PodDNSConfig{
					Nameservers: []string{
						"10.9.8.7", "10.9.8.4",
					},
					Searches: []string{
						"dns-search-1", "dns-search-2",
					},
					Options: []v1.PodDNSConfigOption{
						{
							Name:  "DNSResolver1",
							Value: ptr.To("value-2"),
						},
						{
							Name:  "DNSResolver2",
							Value: ptr.To("value-3"),
						},
					},
				}
				assert.Equal(t, expectedConfig, manager.PodTemplateSpec().Spec.DNSConfig)
			},
		},

		{
			name: "add labels",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Labels = map[string]string{
					"existing-label": "123",
				}
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Labels: map[string]string{
					"existing-label": "456",
					"new-label":      "789",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				expectedLabels := map[string]string{
					"existing-label": "456",
					"new-label":      "789",
				}

				assert.Equal(t, expectedLabels, manager.PodTemplateSpec().Labels)
			},
		},
		{
			name: "override host network",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.HostNetwork = false
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				HostNetwork: ptr.To(true),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assert.True(t, manager.PodTemplateSpec().Spec.HostNetwork)
			},
		},
		{
			name: "override host PID",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.HostPID = false
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				HostPID: ptr.To(true),
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assert.True(t, manager.PodTemplateSpec().Spec.HostPID)
			},
		},
		{
			name: "add topology spread constraints",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.TopologySpreadConstraints = []v1.TopologySpreadConstraint{
					{
						MaxSkew:           1,
						TopologyKey:       "zone",
						WhenUnsatisfiable: v1.DoNotSchedule,
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								"app": "datadog",
							},
						},
					},
				}
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				TopologySpreadConstraints: []v1.TopologySpreadConstraint{
					{
						MaxSkew:           2,
						TopologyKey:       "node",
						WhenUnsatisfiable: v1.ScheduleAnyway,
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								"app": "datadog-agent",
							},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				expectedConstraints := []v1.TopologySpreadConstraint{
					{
						MaxSkew:           1,
						TopologyKey:       "zone",
						WhenUnsatisfiable: v1.DoNotSchedule,
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								"app": "datadog",
							},
						},
					},
					{
						MaxSkew:           2,
						TopologyKey:       "node",
						WhenUnsatisfiable: v1.ScheduleAnyway,
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								"app": "datadog-agent",
							},
						},
					},
				}

				assert.Equal(t, expectedConstraints, manager.PodTemplateSpec().Spec.TopologySpreadConstraints)
			},
		},
		{
			name: "component-level image override leaves OtelAgent on ddot-collector image",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				// Add regular agent containers
				manager.PodTemplateSpec().Spec.Containers = []v1.Container{
					{Name: string(apicommon.CoreAgentContainerName), Image: "gcr.io/datadoghq/agent:7.72.1"},
					{Name: string(apicommon.OtelAgent), Image: "gcr.io/datadoghq/ddot-collector:7.72.1"},
				}
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Image: &v2alpha1.AgentImageConfig{
					Name:       "agent",
					Tag:        "7.99.0",
					JMXEnabled: true,
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				// Find the containers
				var coreAgentImage, otelAgentImage string
				for _, container := range manager.PodTemplateSpec().Spec.Containers {
					switch container.Name {
					case string(apicommon.CoreAgentContainerName):
						coreAgentImage = container.Image
					case string(apicommon.OtelAgent):
						otelAgentImage = container.Image
					}
				}

				// Core agent should get the overridden image (with JMX suffix)
				assert.Equal(t, "gcr.io/datadoghq/agent:7.99.0-jmx", coreAgentImage, "Core agent should get the overridden image")

				// OtelAgent should be left untouched on the ddot-collector image
				assert.Equal(t, "gcr.io/datadoghq/ddot-collector:7.72.1", otelAgentImage, "OtelAgent image should not be rewritten by the component-level override")
			},
		},
		{
			name: "AppArmor annotation in override.Annotations for existing container is added",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.Containers = []v1.Container{
					{Name: string(apicommon.CoreAgentContainerName)},
				}
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Annotations: map[string]string{
					fmt.Sprintf("%s/%s", common.AppArmorAnnotationKey, apicommon.CoreAgentContainerName): "runtime/default",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				annotation := fmt.Sprintf("%s/%s", common.AppArmorAnnotationKey, apicommon.CoreAgentContainerName)
				assert.Equal(t, "runtime/default", manager.AnnotationMgr.Annotations[annotation])
			},
		},
		{
			name: "AppArmor annotation in override.Annotations for absent container is skipped",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
				manager.PodTemplateSpec().Spec.Containers = []v1.Container{
					{Name: string(apicommon.CoreAgentContainerName)},
				}
				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Annotations: map[string]string{
					fmt.Sprintf("%s/%s", common.AppArmorAnnotationKey, apicommon.SecurityAgentContainerName): "runtime/default",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				annotation := fmt.Sprintf("%s/%s", common.AppArmorAnnotationKey, apicommon.SecurityAgentContainerName)
				_, found := manager.AnnotationMgr.Annotations[annotation]
				assert.False(t, found, "AppArmor annotation for absent container should not be added")
			},
		},
		{
			name: "non-AppArmor annotation in override.Annotations is always added",
			existingManager: func() *fake.PodTemplateManagers {
				return fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				Annotations: map[string]string{
					"some-other-annotation": "value",
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				assert.Equal(t, "value", manager.AnnotationMgr.Annotations["some-other-annotation"])
			},
		},
		{
			name: "Add CEL Workload Exclude",
			existingManager: func() *fake.PodTemplateManagers {
				manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})

				manager.EnvVar().AddEnvVar(&v1.EnvVar{
					Name:  "existing-env",
					Value: "123",
				})

				return manager
			},
			override: v2alpha1.DatadogAgentComponentOverride{
				CELWorkloadExclude: []v2alpha1.CelWorkloadExcludeConfig{
					{
						Products: []v2alpha1.Product{v2alpha1.ProductMetrics, v2alpha1.ProductLogs},
						Rules: &v2alpha1.CelWorkloadExcludeRules{
							Containers: []string{
								"container.name = 'redis'",
							},
							Pods: []string{
								"pod.name.startsWith('filtered')",
							},
						},
					},
				},
			},
			validateManager: func(t *testing.T, manager *fake.PodTemplateManagers) {
				expectedEnv := v1.EnvVar{
					Name:  common.DDCELWorkloadExclude,
					Value: `[{"products":["metrics","logs"],"rules":{"containers":["container.name = 'redis'"],"pods":["pod.name.startsWith('filtered')"]}}]`,
				}
				for containerName, envVars := range manager.EnvVarMgr.EnvVarsByC {
					assert.Containsf(
						t,
						envVars,
						&expectedEnv,
						"Container %s missing expected CELWorkloadExclude env var: %+v",
						containerName, expectedEnv,
					)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manager := test.existingManager()
			testLogger := zap.New(zap.UseDevMode(true))
			logger := testLogger.WithValues("test", t.Name())

			PodTemplateSpec(logger, manager, &test.override, v2alpha1.NodeAgentComponentName, "datadog-agent")

			test.validateManager(t, manager)
		})
	}
}

type containerImageOptions struct {
	name           string
	pullPolicy     string
	pullSecretName string

	nonAgentName string
}

// In practice, image string registry will be derived either from global.registry setting or the default.
// func fakePodTemplateManagersWithImageOverride(image string, t *testing.T) *fake.PodTemplateManagers {
func fakePodTemplateManagersWithImageOverride(imageOptions containerImageOptions, t *testing.T) *fake.PodTemplateManagers {
	manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{})

	basicContainer := v1.Container{Name: "agent", Image: imageOptions.name}
	if imageOptions.pullPolicy != "" {
		basicContainer.ImagePullPolicy = v1.PullPolicy(imageOptions.pullPolicy)
	}

	manager.PodTemplateSpec().Spec.InitContainers = []v1.Container{basicContainer}
	manager.PodTemplateSpec().Spec.Containers = []v1.Container{basicContainer}

	// This represents a container that doesn't use the agent image
	if imageOptions.nonAgentName != "" {
		basicNonAgentContainer := v1.Container{Name: "nonAgent", Image: imageOptions.nonAgentName}
		manager.PodTemplateSpec().Spec.Containers = append(manager.PodTemplateSpec().Spec.Containers, basicNonAgentContainer)
	}

	if imageOptions.pullSecretName != "" {
		manager.PodTemplateSpec().Spec.ImagePullSecrets = []v1.LocalObjectReference{{Name: imageOptions.pullSecretName}}
	}

	return manager
}

// Assert all image config parameters are as expected
func assertImageConfigValues(manager *fake.PodTemplateManagers, imageOptions containerImageOptions, t *testing.T) {
	allContainers := append(
		manager.PodTemplateSpec().Spec.Containers, manager.PodTemplateSpec().Spec.InitContainers...,
	)

	for _, container := range allContainers {
		if container.Name == "agent" {
			assert.Equal(t, imageOptions.name, container.Image)
		} else {
			// This represents a container that doesn't use the agent image
			assert.Equal(t, imageOptions.nonAgentName, container.Image)
		}
	}

	if imageOptions.pullPolicy != "" {
		imagePullPolicy := v1.PullPolicy(imageOptions.pullPolicy)
		for _, container := range allContainers {
			assert.Equal(t, imagePullPolicy, container.ImagePullPolicy)
		}
	}

	if imageOptions.pullSecretName != "" {
		imageSecrets := []v1.LocalObjectReference{{Name: imageOptions.pullSecretName}}
		assert.Equal(t, imageSecrets, manager.PodTemplateSpec().Spec.ImagePullSecrets)
	}
}

func newDNSPolicyPointer(s v1.DNSPolicy) *v1.DNSPolicy {
	return &s
}

// TestPodTemplateSpecHostProfilerImage covers how a Node Agent image override applies to the
// host-profiler container (ddot-ebpf), next to the Agent and otel-agent containers.
func TestPodTemplateSpecHostProfilerImage(t *testing.T) {
	const (
		registry = "gcr.io/datadoghq"
		agent    = registry + "/agent:7.86.0"
		otel     = registry + "/ddot-collector:7.86.0"
		ebpf     = registry + "/ddot-ebpf:7.86.0"
	)
	always := v1.PullAlways

	type images struct {
		agent, initVolume, otel, hostProfiler, seccompSetup string
	}
	baseImages := images{agent: agent, initVolume: agent, otel: otel, hostProfiler: ebpf, seccompSetup: ebpf}

	tests := []struct {
		name string
		// base defaults to baseImages.
		base     *images
		override *v2alpha1.AgentImageConfig
		want     images
		// wantPullPolicy is the pull policy expected on every container; empty means unchanged.
		wantPullPolicy v1.PullPolicy
		// skipOtel skips the otel-agent assertion; its behavior is covered elsewhere.
		skipOtel bool
	}{
		{
			name:     "no image override",
			override: nil,
			want:     baseImages,
		},
		{
			name:     "tag syncs host-profiler version",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			want: images{
				agent: registry + "/agent:7.87.0", initVolume: registry + "/agent:7.87.0",
				otel: registry + "/ddot-collector:7.87.0", hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
		},
		{
			name:     "non-semver tag syncs host-profiler version",
			override: &v2alpha1.AgentImageConfig{Tag: "nightly-main-abc123"},
			want: images{
				agent: registry + "/agent:nightly-main-abc123", initVolume: registry + "/agent:nightly-main-abc123",
				otel: registry + "/ddot-collector:nightly-main-abc123", hostProfiler: registry + "/ddot-ebpf:nightly-main-abc123", seccompSetup: ebpf,
			},
		},
		{
			name:     "jmx flag applies to agent only",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0", JMXEnabled: true},
			want: images{
				agent: registry + "/agent:7.87.0-jmx", initVolume: registry + "/agent:7.87.0-jmx",
				otel: registry + "/ddot-collector:7.87.0", hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
		},
		{
			name:     "jmx suffix applies to agent only",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"},
			want: images{
				agent: registry + "/agent:7.87.0-jmx", initVolume: registry + "/agent:7.87.0-jmx",
				hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
			skipOtel: true,
		},
		{
			name:     "full suffix applies to agent only",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-full"},
			want: images{
				agent: registry + "/agent:7.87.0-full", initVolume: registry + "/agent:7.87.0-full",
				hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
			skipOtel: true,
		},
		{
			name:     "fips suffix does not apply to host-profiler",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips"},
			want: images{
				agent: registry + "/agent:7.87.0-fips", initVolume: registry + "/agent:7.87.0-fips",
				otel: registry + "/ddot-collector:7.87.0-fips", hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
		},
		{
			name:     "fips suffix and jmx flag",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips", JMXEnabled: true},
			want: images{
				agent: registry + "/agent:7.87.0-fips-jmx", initVolume: registry + "/agent:7.87.0-fips-jmx",
				otel: registry + "/ddot-collector:7.87.0-fips", hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
		},
		{
			name:     "fips-jmx suffix",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-jmx"},
			want: images{
				agent: registry + "/agent:7.87.0-fips-jmx", initVolume: registry + "/agent:7.87.0-fips-jmx",
				hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
			skipOtel: true,
		},
		{
			name:     "fips-full suffix",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-full"},
			want: images{
				agent: registry + "/agent:7.87.0-fips-full", initVolume: registry + "/agent:7.87.0-fips-full",
				hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
			skipOtel: true,
		},
		{
			name:     "name does not apply to host-profiler",
			override: &v2alpha1.AgentImageConfig{Name: "testagent"},
			want: images{
				agent: registry + "/testagent:7.86.0", initVolume: registry + "/testagent:7.86.0",
				otel: otel, hostProfiler: ebpf, seccompSetup: ebpf,
			},
		},
		{
			name:     "name and tag do not apply to host-profiler",
			override: &v2alpha1.AgentImageConfig{Name: "testagent", Tag: "7.87.0"},
			want: images{
				agent: registry + "/testagent:7.87.0", initVolume: registry + "/testagent:7.87.0",
				otel: otel, hostProfiler: ebpf, seccompSetup: ebpf,
			},
		},
		{
			name:     "name with tag does not apply to host-profiler",
			override: &v2alpha1.AgentImageConfig{Name: "testagent:7.87.0"},
			want: images{
				agent: registry + "/testagent:7.87.0", initVolume: registry + "/testagent:7.87.0",
				otel: otel, hostProfiler: ebpf, seccompSetup: ebpf,
			},
		},
		{
			name:     "fully qualified name does not apply to host-profiler",
			override: &v2alpha1.AgentImageConfig{Name: "gcr.io/datacat/testagent:latest", Tag: "7.87.0"},
			want: images{
				agent: "gcr.io/datacat/testagent:latest", initVolume: "gcr.io/datacat/testagent:latest",
				otel: otel, hostProfiler: ebpf, seccompSetup: ebpf,
			},
		},
		{
			name:           "pull policy only applies to all containers without changing images",
			override:       &v2alpha1.AgentImageConfig{PullPolicy: &always},
			want:           baseImages,
			wantPullPolicy: v1.PullAlways,
		},
		{
			name:     "tag and pull policy",
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0", PullPolicy: &always},
			want: images{
				agent: registry + "/agent:7.87.0", initVolume: registry + "/agent:7.87.0",
				otel: registry + "/ddot-collector:7.87.0", hostProfiler: registry + "/ddot-ebpf:7.87.0", seccompSetup: ebpf,
			},
			wantPullPolicy: v1.PullAlways,
		},
		{
			name:     "name and pull policy",
			override: &v2alpha1.AgentImageConfig{Name: "testagent", PullPolicy: &always},
			want: images{
				agent: registry + "/testagent:7.86.0", initVolume: registry + "/testagent:7.86.0",
				otel: otel, hostProfiler: ebpf, seccompSetup: ebpf,
			},
			wantPullPolicy: v1.PullAlways,
		},
		{
			// FIPS set by global.useFIPSAgent before overrides: the override never changes the
			// host-profiler's FIPS variant (unlike the Agent, where the override tag wins).
			name: "plain tag keeps current host-profiler fips variant",
			base: &images{
				agent: registry + "/agent:7.86.0-fips", initVolume: registry + "/agent:7.86.0-fips",
				otel: registry + "/ddot-collector:7.86.0-fips", hostProfiler: registry + "/ddot-ebpf:7.86.0-fips", seccompSetup: registry + "/ddot-ebpf:7.86.0-fips",
			},
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			want: images{
				agent: registry + "/agent:7.87.0", initVolume: registry + "/agent:7.87.0",
				otel: registry + "/ddot-collector:7.87.0", hostProfiler: registry + "/ddot-ebpf:7.87.0-fips", seccompSetup: registry + "/ddot-ebpf:7.86.0-fips",
			},
		},
		{
			name: "custom registry is kept",
			base: &images{
				agent: "custom.registry.io/agent:7.86.0", initVolume: "custom.registry.io/agent:7.86.0",
				otel: "custom.registry.io/ddot-collector:7.86.0", hostProfiler: "custom.registry.io/ddot-ebpf:7.86.0", seccompSetup: "custom.registry.io/ddot-ebpf:7.86.0",
			},
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"},
			want: images{
				agent: "custom.registry.io/agent:7.87.0-jmx", initVolume: "custom.registry.io/agent:7.87.0-jmx",
				hostProfiler: "custom.registry.io/ddot-ebpf:7.87.0", seccompSetup: "custom.registry.io/ddot-ebpf:7.86.0",
			},
			skipOtel: true,
		},
		{
			name: "registry with port is kept",
			base: &images{
				agent: "registry.local:5000/agent:7.86.0", initVolume: "registry.local:5000/agent:7.86.0",
				otel: "registry.local:5000/ddot-collector:7.86.0", hostProfiler: "registry.local:5000/ddot-ebpf:7.86.0", seccompSetup: "registry.local:5000/ddot-ebpf:7.86.0",
			},
			override: &v2alpha1.AgentImageConfig{Tag: "7.87.0"},
			want: images{
				agent: "registry.local:5000/agent:7.87.0", initVolume: "registry.local:5000/agent:7.87.0",
				otel: "registry.local:5000/ddot-collector:7.87.0", hostProfiler: "registry.local:5000/ddot-ebpf:7.87.0", seccompSetup: "registry.local:5000/ddot-ebpf:7.86.0",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := baseImages
			if tt.base != nil {
				base = *tt.base
			}
			manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{
				Spec: v1.PodSpec{
					Containers: []v1.Container{
						{Name: string(apicommon.CoreAgentContainerName), Image: base.agent, ImagePullPolicy: v1.PullIfNotPresent},
						{Name: string(apicommon.OtelAgent), Image: base.otel, ImagePullPolicy: v1.PullIfNotPresent},
						{Name: string(apicommon.HostProfiler), Image: base.hostProfiler, ImagePullPolicy: v1.PullIfNotPresent},
					},
					InitContainers: []v1.Container{
						{Name: string(apicommon.InitVolumeContainerName), Image: base.initVolume, ImagePullPolicy: v1.PullIfNotPresent},
						{Name: string(apicommon.HostProfilerSeccompSetupContainerName), Image: base.seccompSetup, ImagePullPolicy: v1.PullIfNotPresent},
					},
				},
			})

			PodTemplateSpec(zap.New(), manager, &v2alpha1.DatadogAgentComponentOverride{Image: tt.override}, v2alpha1.NodeAgentComponentName, "datadog-agent")

			got := map[string]v1.Container{}
			for _, c := range manager.PodTemplateSpec().Spec.Containers {
				got[c.Name] = c
			}
			for _, c := range manager.PodTemplateSpec().Spec.InitContainers {
				got[c.Name] = c
			}

			assert.Equal(t, tt.want.agent, got[string(apicommon.CoreAgentContainerName)].Image, "agent image")
			assert.Equal(t, tt.want.initVolume, got[string(apicommon.InitVolumeContainerName)].Image, "init-volume image")
			assert.Equal(t, tt.want.hostProfiler, got[string(apicommon.HostProfiler)].Image, "host-profiler image")
			// The seccomp setup init container image is resolved by the hostprofiler feature, never here.
			assert.Equal(t, tt.want.seccompSetup, got[string(apicommon.HostProfilerSeccompSetupContainerName)].Image, "seccomp setup image")
			if !tt.skipOtel {
				assert.Equal(t, tt.want.otel, got[string(apicommon.OtelAgent)].Image, "otel-agent image")
			}

			wantPullPolicy := tt.wantPullPolicy
			if wantPullPolicy == "" {
				wantPullPolicy = v1.PullIfNotPresent
			}
			for name, c := range got {
				assert.Equal(t, wantPullPolicy, c.ImagePullPolicy, "%s pull policy", name)
			}
		})
	}
}

func TestPodTemplateSpecHostProfilerImageWithoutHostProfiler(t *testing.T) {
	manager := fake.NewPodTemplateManagers(t, v1.PodTemplateSpec{
		Spec: v1.PodSpec{
			Containers: []v1.Container{
				{Name: string(apicommon.CoreAgentContainerName), Image: "gcr.io/datadoghq/agent:7.86.0"},
			},
		},
	})

	PodTemplateSpec(zap.New(), manager, &v2alpha1.DatadogAgentComponentOverride{Image: &v2alpha1.AgentImageConfig{Tag: "7.87.0"}}, v2alpha1.NodeAgentComponentName, "datadog-agent")

	assert.Len(t, manager.PodTemplateSpec().Spec.Containers, 1)
	assert.Equal(t, "gcr.io/datadoghq/agent:7.87.0", manager.PodTemplateSpec().Spec.Containers[0].Image)
}
