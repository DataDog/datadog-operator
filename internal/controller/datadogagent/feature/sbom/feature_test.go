// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package sbom

import (
	"slices"
	"testing"

	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/utils"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func Test_sbomFeature_Configure(t *testing.T) {

	sbomDisabled := v2alpha1.DatadogAgent{
		Spec: v2alpha1.DatadogAgentSpec{
			Features: &v2alpha1.DatadogFeatures{
				SBOM: &v2alpha1.SBOMFeatureConfig{
					Enabled: ptr.To(false),
				},
			},
		},
	}
	sbomEnabled := sbomDisabled.DeepCopy()
	{
		sbomEnabled.Spec.Features.SBOM.Enabled = ptr.To(true)
	}

	sbomEnabledContainerImageEnabled := sbomEnabled.DeepCopy()
	{
		sbomEnabledContainerImageEnabled.Spec.Features.SBOM.ContainerImage = &v2alpha1.SBOMContainerImageConfig{Enabled: ptr.To(true)}
	}

	sbomEnabledContainerImageOverlayFSEnabled := sbomEnabled.DeepCopy()
	{
		sbomEnabledContainerImageOverlayFSEnabled.Spec.Features.SBOM.ContainerImage = &v2alpha1.SBOMContainerImageConfig{Enabled: ptr.To(true), UncompressedLayersSupport: true, OverlayFSDirectScan: true}
	}

	sbomEnabledContainerImageOverlayFSAlone := sbomEnabled.DeepCopy()
	{
		sbomEnabledContainerImageOverlayFSAlone.Spec.Features.SBOM.ContainerImage = &v2alpha1.SBOMContainerImageConfig{Enabled: ptr.To(true), OverlayFSDirectScan: true}
	}

	sbomEnabledContainerImageAndHost := sbomEnabledContainerImageEnabled.DeepCopy()
	{
		sbomEnabledContainerImageAndHost.Spec.Features.SBOM.Host = &v2alpha1.SBOMHostConfig{Enabled: ptr.To(true)}
	}

	sbomEnabledContainerImageUncompressedLayers := sbomEnabled.DeepCopy()
	{
		sbomEnabledContainerImageUncompressedLayers.Spec.Features.SBOM.ContainerImage = &v2alpha1.SBOMContainerImageConfig{Enabled: ptr.To(true), UncompressedLayersSupport: true}
	}
	withNodeAgentImage := func(dda *v2alpha1.DatadogAgent, image v2alpha1.AgentImageConfig) *v2alpha1.DatadogAgent {
		dda = dda.DeepCopy()
		dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.NodeAgentComponentName: {Image: &image},
		}
		return dda
	}
	defaultAgentUsesMount := !utils.IsAboveMinVersion(images.AgentLatestVersion, inPlaceScanMinVersion, nil)
	withAgentImageOverride := func(dda *v2alpha1.DatadogAgent, config string) *v2alpha1.DatadogAgent {
		dda = dda.DeepCopy()
		dda.Annotations = map[string]string{"experimental.agent.datadoghq.com/image-override-config": config}
		return dda
	}

	sbomEnabledHostEnabled := sbomEnabled.DeepCopy()
	{
		sbomEnabledHostEnabled.Spec.Features.SBOM.Host = &v2alpha1.SBOMHostConfig{Enabled: ptr.To(true)}
	}

	sbomEnabledEnrichmentUsageEnabled := sbomEnabled.DeepCopy()
	{
		sbomEnabledEnrichmentUsageEnabled.Spec.Features.SBOM.Enrichment = &v2alpha1.SBOMEnrichmentConfig{
			Usage: &v2alpha1.SBOMEnrichmentUsageConfig{Enabled: ptr.To(true)},
		}
	}

	sbomNodeAgentWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		wantEnvVars := []*corev1.EnvVar{
			{
				Name:  DDSBOMEnabled,
				Value: "true",
			},
			{
				Name:  DDSBOMContainerImageEnabled,
				Value: "false",
			},
			{
				Name:  DDSBOMHostEnabled,
				Value: "false",
			},
		}

		nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
		assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantEnvVars))
	}

	sbomWithContainerImageWantFunc := func(storage bool) func(testing.TB, feature.PodTemplateManagers) {
		return func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)

			wantEnvVars := []*corev1.EnvVar{
				{
					Name:  DDSBOMEnabled,
					Value: "true",
				},
				{
					Name:  DDSBOMContainerImageEnabled,
					Value: "true",
				},
				{
					Name:  DDSBOMHostEnabled,
					Value: "false",
				},
			}

			nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
			assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantEnvVars))
			assertContainerImageSettings(t, mgr, storage, false, false)
		}
	}

	sbomWithContainerImageAndHostWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		wantEnvVars := []*corev1.EnvVar{
			{
				Name:  DDSBOMEnabled,
				Value: "true",
			},
			{
				Name:  DDSBOMContainerImageEnabled,
				Value: "true",
			},
			{
				Name:  DDSBOMHostEnabled,
				Value: "true",
			},
			{
				Name:  common.DDHostRootEnvVar,
				Value: common.HostRootMountPath,
			},
		}

		nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
		assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantEnvVars))
		assertContainerImageSettings(t, mgr, false, false, false)
	}

	sbomWithContainerImageOverlayFSWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		wantEnvVars := []*corev1.EnvVar{
			{
				Name:  DDSBOMEnabled,
				Value: "true",
			},
			{
				Name:  DDSBOMContainerImageEnabled,
				Value: "true",
			},
			{

				Name:  DDSBOMContainerOverlayFSDirectScan,
				Value: "true",
			},
			{
				Name:  DDSBOMHostEnabled,
				Value: "false",
			},
		}

		nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
		assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantEnvVars))
		assertContainerImageSettings(t, mgr, true, false, false)
	}

	sbomWithContainerImageUncompressedLayersWantFunc := func(useMount bool) func(testing.TB, feature.PodTemplateManagers) {
		return func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)

			wantEnvVars := []*corev1.EnvVar{
				{
					Name:  DDSBOMEnabled,
					Value: "true",
				},
				{
					Name:  DDSBOMContainerImageEnabled,
					Value: "true",
				},
			}
			if useMount {
				wantEnvVars = append(wantEnvVars, &corev1.EnvVar{
					Name:  DDSBOMContainerUseMount,
					Value: "true",
				})
			}
			wantEnvVars = append(wantEnvVars, &corev1.EnvVar{
				Name:  DDSBOMHostEnabled,
				Value: "false",
			})

			nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
			assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantEnvVars))
			assertContainerImageSettings(t, mgr, true, true, useMount)
			if useMount {
				assert.Equal(t, agentAppArmorAnnotationValue, mgr.AnnotationMgr.Annotations[agentAppArmorAnnotationKey])
			}
		}
	}

	sbomWithHostWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		wantCoreAgentsEnvVars := []*corev1.EnvVar{
			{
				Name:  DDSBOMEnabled,
				Value: "true",
			},
			{
				Name:  DDSBOMContainerImageEnabled,
				Value: "false",
			},
			{
				Name:  DDSBOMHostEnabled,
				Value: "true",
			},
			{
				Name:  common.DDHostRootEnvVar,
				Value: common.HostRootMountPath,
			},
		}

		nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
		assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantCoreAgentsEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantCoreAgentsEnvVars))

		wantVolumeMounts := []corev1.VolumeMount{
			{
				Name:      common.HostRootVolumeName,
				MountPath: common.HostRootMountPath,
				ReadOnly:  true,
			},
		}

		agentVolumeMounts := mgr.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName]
		assert.True(t, apiutils.IsEqualStruct(agentVolumeMounts, wantVolumeMounts), "Agent volume mounts \ndiff = %s", cmp.Diff(agentVolumeMounts, wantVolumeMounts))

		wantVolumes := []corev1.Volume{
			{
				Name: common.HostRootVolumeName,
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: common.HostRootHostPath,
					},
				},
			},
		}

		volumes := mgr.VolumeMgr.Volumes
		assert.True(t, apiutils.IsEqualStruct(volumes, wantVolumes), "Volumes \ndiff = %s", cmp.Diff(volumes, wantVolumes))
	}

	sbomWithEnrichmentUsageWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)

		wantCoreAgentEnvVars := []*corev1.EnvVar{
			{
				Name:  DDSBOMEnabled,
				Value: "true",
			},
			{
				Name:  DDSBOMContainerImageEnabled,
				Value: "false",
			},
			{
				Name:  DDSBOMHostEnabled,
				Value: "false",
			},
			{
				Name:  DDSBOMEnrichmentUsageEnabled,
				Value: "true",
			},
		}

		nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
		assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantCoreAgentEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantCoreAgentEnvVars))

		wantSystemProbeEnvVars := []*corev1.EnvVar{
			{
				Name:  DDSBOMEnrichmentUsageEnabled,
				Value: "true",
			},
		}

		nodeSystemProbeEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName]
		assert.True(t, apiutils.IsEqualStruct(nodeSystemProbeEnvVars, wantSystemProbeEnvVars), "System probe envvars \ndiff = %s", cmp.Diff(nodeSystemProbeEnvVars, wantSystemProbeEnvVars))
	}

	tests := test.FeatureTestSuite{
		{
			Name:          "SBOM not enabled",
			DDA:           sbomDisabled.DeepCopy(),
			WantConfigure: false,
		},
		{
			Name:          "SBOM enabled",
			DDA:           sbomEnabled,
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomNodeAgentWantFunc),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled",
			DDA:           sbomEnabledContainerImageEnabled,
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageWantFunc(!defaultAgentUsesMount)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, Agent 7.86",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageEnabled, v2alpha1.AgentImageConfig{Tag: "7.86.0"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageWantFunc(false)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, Agent 7.87",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageEnabled, v2alpha1.AgentImageConfig{Tag: "7.87.0"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageWantFunc(true)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, Agent 7.87 through the image override annotation",
			DDA:           withAgentImageOverride(withNodeAgentImage(sbomEnabledContainerImageEnabled, v2alpha1.AgentImageConfig{Tag: "7.86.0"}), `{"agent":{"tag":"7.87.0"}}`),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageWantFunc(true)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, floating tag",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageEnabled, v2alpha1.AgentImageConfig{Tag: "latest"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageWantFunc(true)),
		},
		{
			Name:          "SBOM enabled, ContainerImage and Host enabled, Agent 7.87",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageAndHost, v2alpha1.AgentImageConfig{Tag: "7.87.0"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageAndHostWantFunc),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, overlayFS direct scan alone",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageOverlayFSAlone, v2alpha1.AgentImageConfig{Tag: "7.86.0"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageOverlayFSWantFunc),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, overlayFS direct scan",
			DDA:           sbomEnabledContainerImageOverlayFSEnabled,
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageOverlayFSWantFunc),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, uncompressed layers, Agent 7.86",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageUncompressedLayers, v2alpha1.AgentImageConfig{Tag: "7.86.0"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageUncompressedLayersWantFunc(true)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, uncompressed layers, Agent 7.87 release candidate",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageUncompressedLayers, v2alpha1.AgentImageConfig{Tag: "7.87.0-rc.1"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageUncompressedLayersWantFunc(false)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, uncompressed layers, image override without a tag",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageUncompressedLayers, v2alpha1.AgentImageConfig{JMXEnabled: true}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageUncompressedLayersWantFunc(defaultAgentUsesMount)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, uncompressed layers, digest-only image",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageUncompressedLayers, v2alpha1.AgentImageConfig{Name: "gcr.io/datadoghq/agent@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageUncompressedLayersWantFunc(true)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, uncompressed layers, Agent 7.87",
			DDA:           withNodeAgentImage(sbomEnabledContainerImageUncompressedLayers, v2alpha1.AgentImageConfig{Tag: "7.87.0"}),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageUncompressedLayersWantFunc(false)),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, uncompressed layers, Agent 7.86 through the image override annotation",
			DDA:           withAgentImageOverride(withNodeAgentImage(sbomEnabledContainerImageUncompressedLayers, v2alpha1.AgentImageConfig{Tag: "7.87.0"}), `{"agent":{"tag":"7.86.0"}}`),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageUncompressedLayersWantFunc(true)),
		},
		{
			Name:          "SBOM enabled, Host enabled",
			DDA:           sbomEnabledHostEnabled,
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithHostWantFunc),
		},
		{
			Name:          "SBOM enabled, Enrichment Usage enabled",
			DDA:           sbomEnabledEnrichmentUsageEnabled,
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithEnrichmentUsageWantFunc),
		},
	}

	tests.Run(t, buildSBOMFeature)
}

var storageVolumes = []string{containerdDirVolumeName, criDirVolumeName, dockerDirVolumeName}

const agentAppArmorAnnotationKey = common.AppArmorAnnotationKey + "/" + string(apicommon.CoreAgentContainerName)

// storageVolumeNames returns the names of the container runtime storage
// volumes among the volumes of mgr.
func storageVolumeNames(mgr *fake.PodTemplateManagers) []string {
	var names []string
	for _, v := range mgr.VolumeMgr.Volumes {
		if slices.Contains(storageVolumes, v.Name) {
			names = append(names, v.Name)
		}
	}
	return names
}

// assertContainerImageSettings checks the container runtime storage volumes
// and mounts, SYS_ADMIN and the AppArmor annotation that the feature gives
// the agent container.
func assertContainerImageSettings(t testing.TB, mgr *fake.PodTemplateManagers, storage, sysAdmin, appArmor bool) {
	if storage {
		assert.ElementsMatch(t, storageVolumes, storageVolumeNames(mgr))
		var mountPaths []string
		for _, m := range mgr.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName] {
			if slices.Contains(storageVolumes, m.Name) {
				assert.True(t, m.ReadOnly, m.Name)
				mountPaths = append(mountPaths, m.MountPath)
			}
		}
		assert.ElementsMatch(t, []string{containerdDirMountPath, criDirMountPath, dockerDirMountPath}, mountPaths)
	} else {
		assert.Empty(t, storageVolumeNames(mgr))
		for _, m := range mgr.VolumeMountMgr.VolumeMountsByC[apicommon.CoreAgentContainerName] {
			assert.NotContains(t, storageVolumes, m.Name)
		}
	}
	caps := mgr.SecurityContextMgr.CapabilitiesByC[apicommon.CoreAgentContainerName]
	assert.Equal(t, sysAdmin, slices.Contains(caps, corev1.Capability("SYS_ADMIN")), "SYS_ADMIN")
	_, ok := mgr.AnnotationMgr.Annotations[agentAppArmorAnnotationKey]
	assert.Equal(t, appArmor, ok, "AppArmor annotation")
}

// TestManageSingleContainerNodeAgent checks that ManageSingleContainerNodeAgent
// gives the SBOM settings to the single container, which runs the core agent,
// in a pod template that holds that container alone.
func TestManageSingleContainerNodeAgent(t *testing.T) {
	single := apicommon.UnprivilegedSingleAgentContainerName
	render := func(t *testing.T, f *sbomFeature) (corev1.Container, map[string]string, map[string]string) {
		tpl := corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: string(single)}}},
		}
		require.NoError(t, f.ManageSingleContainerNodeAgent(feature.NewPodTemplateManagers(&tpl)))
		require.Len(t, tpl.Spec.Containers, 1)
		c := tpl.Spec.Containers[0]
		env := map[string]string{}
		for _, e := range c.Env {
			env[e.Name] = e.Value
		}
		return c, env, tpl.Annotations
	}
	mountPaths := func(c corev1.Container) []string {
		var paths []string
		for _, m := range c.VolumeMounts {
			paths = append(paths, m.MountPath)
		}
		return paths
	}

	t.Run("uncompressed layers and host", func(t *testing.T) {
		c, env, annotations := render(t, &sbomFeature{
			enabled:                                 true,
			containerImageEnabled:                   true,
			containerImageAnalyzers:                 []string{"os"},
			containerImageUncompressedLayersSupport: true,
			containerImageUseMount:                  map[apicommon.AgentContainerName]bool{single: true},
			hostEnabled:                             true,
			hostAnalyzers:                           []string{"os", "languages"},
		})
		for _, name := range []string{DDSBOMEnabled, DDSBOMContainerImageEnabled, DDSBOMContainerUseMount, DDSBOMHostEnabled} {
			assert.Equal(t, "true", env[name], name)
		}
		assert.Equal(t, "os", env[DDSBOMContainerImageAnalyzers])
		assert.Equal(t, "os languages", env[DDSBOMHostAnalyzers])
		assert.Equal(t, common.HostRootMountPath, env[common.DDHostRootEnvVar])
		assert.ElementsMatch(t, []string{common.HostRootMountPath, containerdDirMountPath, criDirMountPath, dockerDirMountPath}, mountPaths(c))
		require.NotNil(t, c.SecurityContext)
		require.NotNil(t, c.SecurityContext.Capabilities)
		assert.Contains(t, c.SecurityContext.Capabilities.Add, corev1.Capability("SYS_ADMIN"))
		assert.Equal(t, map[string]string{common.AppArmorAnnotationKey + "/" + string(single): agentAppArmorAnnotationValue}, annotations)
	})

	t.Run("in-place scan", func(t *testing.T) {
		c, _, annotations := render(t, &sbomFeature{
			enabled:                    true,
			containerImageEnabled:      true,
			containerImageMountStorage: map[apicommon.AgentContainerName]bool{single: true},
		})
		assert.ElementsMatch(t, []string{containerdDirMountPath, criDirMountPath, dockerDirMountPath}, mountPaths(c))
		assert.Empty(t, annotations)
	})

	t.Run("overlayfs direct scan", func(t *testing.T) {
		c, env, _ := render(t, &sbomFeature{
			enabled:                           true,
			containerImageEnabled:             true,
			containerImageOverlayFSDirectScan: true,
		})
		assert.Equal(t, "true", env[DDSBOMContainerOverlayFSDirectScan])
		assert.ElementsMatch(t, []string{containerdDirMountPath, criDirMountPath, dockerDirMountPath}, mountPaths(c))
	})
}

// TestSingleContainerImageOverride checks that the 7.87 gate of each container
// follows the experimental image override of that container, a floating tag
// getting both the storage mounts and the mount scan.
func TestSingleContainerImageOverride(t *testing.T) {
	dda := &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
			"experimental.agent.datadoghq.com/image-override-config": `{"unprivileged-single-agent":{"tag":"7.88.0"}}`,
		}},
		Spec: v2alpha1.DatadogAgentSpec{
			Features: &v2alpha1.DatadogFeatures{SBOM: &v2alpha1.SBOMFeatureConfig{
				Enabled:        ptr.To(true),
				ContainerImage: &v2alpha1.SBOMContainerImageConfig{Enabled: ptr.To(true)},
			}},
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {Image: &v2alpha1.AgentImageConfig{Tag: "7.86.2"}},
			},
		},
	}
	f := buildSBOMFeature(&feature.Options{}).(*sbomFeature)
	f.Configure(dda, &dda.Spec, nil)
	assert.False(t, f.containerImageMountStorage[apicommon.CoreAgentContainerName], "agent on 7.86.2")
	assert.True(t, f.containerImageMountStorage[apicommon.UnprivilegedSingleAgentContainerName], "single container on 7.88.0")
	assert.True(t, f.containerImageUseMount[apicommon.CoreAgentContainerName], "agent on 7.86.2")
	assert.False(t, f.containerImageUseMount[apicommon.UnprivilegedSingleAgentContainerName], "single container on 7.88.0")

	floating := dda.DeepCopy()
	floating.Annotations["experimental.agent.datadoghq.com/image-override-config"] = `{"unprivileged-single-agent":{"tag":"latest"}}`
	f = buildSBOMFeature(&feature.Options{}).(*sbomFeature)
	f.Configure(floating, &floating.Spec, nil)
	assert.True(t, f.containerImageMountStorage[apicommon.UnprivilegedSingleAgentContainerName], "single container on latest")
	assert.True(t, f.containerImageUseMount[apicommon.UnprivilegedSingleAgentContainerName], "single container on latest")
}
