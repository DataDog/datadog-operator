// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package clusterchecksrunner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
)

func Test_getDefaultServiceAccountName(t *testing.T) {
	dda := v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-datadog-agent",
			Namespace: "some-namespace",
		},
	}

	assert.Equal(t, "my-datadog-agent-cluster-checks-runner", getDefaultServiceAccountName(&dda))
}

func Test_getPodDisruptionBudget(t *testing.T) {
	dda := v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-datadog-agent",
			Namespace: "some-namespace",
		},
	}
	testpdb := GetClusterChecksRunnerPodDisruptionBudget(&dda, false).(*policyv1.PodDisruptionBudget)
	assert.Equal(t, "my-datadog-agent-cluster-checks-runner-pdb", testpdb.Name)
	assert.Equal(t, intstr.FromInt(pdbMaxUnavailableInstances), *testpdb.Spec.MaxUnavailable)
	assert.Nil(t, testpdb.Spec.MinAvailable)
}

func Test_copyCheckAssetsInitContainer(t *testing.T) {
	dda := v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-datadog-agent",
			Namespace: "some-namespace",
		},
	}

	podSpec := NewDefaultClusterChecksRunnerPodTemplateSpec(dda.GetObjectMeta(), &dda.Spec).Spec

	// Locate the init container that seeds the conf.d overlay with packaged
	// check assets (SNMP profiles, etc.) so cluster checks can use them.
	var initContainer *corev1.Container
	for i := range podSpec.InitContainers {
		if podSpec.InitContainers[i].Name == initCopyCheckAssetsContainerName {
			initContainer = &podSpec.InitContainers[i]
			break
		}
	}

	if !assert.NotNil(t, initContainer, "expected a %q init container", initCopyCheckAssetsContainerName) {
		return
	}

	// It must mount remove-corechecks at the scratch path and must NOT overlay
	// /etc/datadog-agent or its conf.d, otherwise it could not read the image's
	// packaged conf.d assets.
	assert.Len(t, initContainer.VolumeMounts, 1)
	assert.Equal(t, common.RmCorechecksVolumeName, initContainer.VolumeMounts[0].Name)
	assert.Equal(t, common.RmCorechecksConfdInitPath, initContainer.VolumeMounts[0].MountPath)
	for _, vm := range initContainer.VolumeMounts {
		assert.NotEqual(t, common.ConfigVolumePath, vm.MountPath)
		assert.NotEqual(t, common.ConfigVolumePath+"/conf.d", vm.MountPath)
	}

	// The command copies the image conf.d into the overlay and drops default
	// check configs while preserving packaged sub-directory assets. It must copy
	// without preserving ownership (no "cp -a") so it does not fail when the
	// runner is forced to run as a non-root UID.
	require.Len(t, initContainer.Args, 1)
	assert.Contains(t, initContainer.Args[0], "cp -RL /etc/datadog-agent/conf.d/.")
	assert.NotContains(t, initContainer.Args[0], "cp -a", "cp -a preserves root ownership and breaks non-root runners")
	assert.Contains(t, initContainer.Args[0], common.RmCorechecksConfdInitPath)
	assert.Contains(t, initContainer.Args[0], "*.yaml.default")
}

func TestDefaultEnvVarsJMXUseContainerSupport(t *testing.T) {
	tests := []struct {
		name string
		dda  *v2alpha1.DatadogAgent
		want bool
	}{
		{
			name: "DatadogAgent without override does not add JMX env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
			},
			want: false,
		},
		{
			name: "CCR override without image does not add JMX env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {},
					},
				},
			},
			want: false,
		},
		{
			name: "Cluster Agent JMX image does not add CCR env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterAgentComponentName: {
							Image: &v2alpha1.AgentImageConfig{JMXEnabled: true},
						},
					},
				},
			},
			want: false,
		},
		{
			name: "Node Agent JMX image does not add CCR env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Image: &v2alpha1.AgentImageConfig{Tag: "7.80.2-jmx"},
						},
					},
				},
			},
			want: false,
		},
		{
			name: "CCR JMX image flag adds env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {
							Image: &v2alpha1.AgentImageConfig{JMXEnabled: true},
						},
					},
				},
			},
			want: true,
		},
		{
			name: "CCR JMX image adds env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {
							Image: &v2alpha1.AgentImageConfig{Tag: "7.80.2-jmx"},
						},
					},
				},
			},
			want: true,
		},
		{
			name: "CCR image name with JMX suffix adds env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {
							Image: &v2alpha1.AgentImageConfig{Name: "agent:7.80.2-jmx"},
						},
					},
				},
			},
			want: true,
		},
		{
			name: "CCR full image adds env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {
							Image: &v2alpha1.AgentImageConfig{Tag: "7.80.2-full"},
						},
					},
				},
			},
			want: true,
		},
		{
			name: "CCR full image name adds env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {
							Image: &v2alpha1.AgentImageConfig{Name: "agent:7.80.2-full"},
						},
					},
				},
			},
			want: true,
		},
		{
			name: "CCR FIPS full image adds env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {
							Image: &v2alpha1.AgentImageConfig{Tag: "7.80.2-fips-full"},
						},
					},
				},
			},
			want: true,
		},
		{
			name: "CCR FIPS full image name adds env var",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {
							Image: &v2alpha1.AgentImageConfig{Name: "agent:7.80.2-fips-full"},
						},
					},
				},
			},
			want: true,
		},
		{
			name: "tagged CCR image name without JMX suffix ignores JMX fields",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterChecksRunnerComponentName: {
							Image: &v2alpha1.AgentImageConfig{
								Name:       "agent:7.80.2",
								Tag:        "7.80.2-jmx",
								JMXEnabled: true,
							},
						},
					},
				},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deployment := NewDefaultClusterChecksRunnerDeployment(tt.dda.GetObjectMeta(), &tt.dda.Spec)
			assertJMXUseContainerSupportEnv(t, deployment.Spec.Template.Spec.Containers[0].Env, tt.want)
		})
	}
}

func assertJMXUseContainerSupportEnv(t *testing.T, envVars []corev1.EnvVar, want bool) {
	t.Helper()

	count := 0
	for _, envVar := range envVars {
		if envVar.Name != common.DDJMXUseContainerSupport {
			continue
		}
		count++
		assert.Equal(t, "true", envVar.Value)
		assert.Nil(t, envVar.ValueFrom)
	}

	if want {
		assert.Equal(t, 1, count)
	} else {
		assert.Zero(t, count)
	}
}

func TestDefaultEnvVarsDataPlaneDisabled(t *testing.T) {
	dataPlaneEnv := func(envVars []corev1.EnvVar) (string, bool) {
		for _, env := range envVars {
			if env.Name == common.DDDataPlaneEnabled {
				return env.Value, true
			}
		}
		return "", false
	}
	withCCROverride := func(override v2alpha1.DatadogAgentComponentOverride) *v2alpha1.DatadogAgent {
		return &v2alpha1.DatadogAgent{
			ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
			Spec: v2alpha1.DatadogAgentSpec{
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.ClusterChecksRunnerComponentName: &override,
				},
			},
		}
	}

	tests := []struct {
		name    string
		dda     *v2alpha1.DatadogAgent
		wantSet bool
	}{
		{
			name:    "default image runs agent run without a Data Plane",
			dda:     &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"}},
			wantSet: true,
		},
		{
			name:    "JMX image, whose checks rely on DogStatsD",
			dda:     withCCROverride(v2alpha1.DatadogAgentComponentOverride{Image: &v2alpha1.AgentImageConfig{Tag: "7.80.2-jmx"}}),
			wantSet: true,
		},
		{
			name:    "old Agent",
			dda:     withCCROverride(v2alpha1.DatadogAgentComponentOverride{Image: &v2alpha1.AgentImageConfig{Tag: "7.71.0"}}),
			wantSet: true,
		},
		{
			name: "datadog.yaml ConfigMap can't be checked",
			dda: withCCROverride(v2alpha1.DatadogAgentComponentOverride{CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
				v2alpha1.AgentGeneralConfigFile: {ConfigMap: &v2alpha1.ConfigMapConfig{Name: "user-datadog-yaml"}},
			}}),
			wantSet: true,
		},
		{
			name: "custom datadog.yaml sets data_plane.enabled",
			dda: withCCROverride(v2alpha1.DatadogAgentComponentOverride{CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
				v2alpha1.AgentGeneralConfigFile: {ConfigData: new("data_plane:\n  enabled: true\n")},
			}}),
			wantSet: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, set := dataPlaneEnv(NewDefaultClusterChecksRunnerPodTemplateSpec(tt.dda, &tt.dda.Spec).Spec.Containers[0].Env)
			assert.Equal(t, tt.wantSet, set)
			if tt.wantSet {
				assert.Equal(t, "false", value)
			}
		})
	}
}

func TestClusterChecksRunnerGroupDataPlaneDisabled(t *testing.T) {
	dataPlaneSet := func(dda *v2alpha1.DatadogAgent, group Group) bool {
		for _, env := range NewClusterChecksRunnerGroupDeployment(dda, &dda.Spec, group).Spec.Template.Spec.Containers[0].Env {
			if env.Name == common.DDDataPlaneEnabled {
				assert.Equal(t, "false", env.Value)
				return true
			}
		}
		return false
	}
	customConfig := func(data string) map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig {
		return map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{v2alpha1.AgentGeneralConfigFile: {ConfigData: new(data)}}
	}
	withRunnerConfig := func(data string) *v2alpha1.DatadogAgent {
		dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"}}
		if data != "" {
			dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.ClusterChecksRunnerComponentName: {CustomConfigurations: customConfig(data)},
			}
		}
		return dda
	}
	const setsDataPlane = "data_plane:\n  enabled: true\n"
	const other = "log_level: debug\n"

	tests := []struct {
		name        string
		runnerYAML  string
		groupYAML   string
		wantSetting bool
	}{
		{name: "no custom datadog.yaml", wantSetting: true},
		{name: "group datadog.yaml sets data_plane.enabled", groupYAML: setsDataPlane, wantSetting: false},
		{name: "runner datadog.yaml sets data_plane.enabled", runnerYAML: setsDataPlane, wantSetting: false},
		{name: "group datadog.yaml replaces a runner one that sets data_plane.enabled", runnerYAML: setsDataPlane, groupYAML: other, wantSetting: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			group := Group{Name: "jmx"}
			if tt.groupYAML != "" {
				group.Override = &v2alpha1.DatadogAgentComponentOverride{CustomConfigurations: customConfig(tt.groupYAML)}
			}
			assert.Equal(t, tt.wantSetting, dataPlaneSet(withRunnerConfig(tt.runnerYAML), group))
		})
	}
}
