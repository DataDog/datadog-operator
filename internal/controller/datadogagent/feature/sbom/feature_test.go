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

	sbomEnabledEnrichmentUsageDisabled := sbomEnabled.DeepCopy()
	{
		sbomEnabledEnrichmentUsageDisabled.Spec.Features.SBOM.Enrichment = &v2alpha1.SBOMEnrichmentConfig{
			Usage: &v2alpha1.SBOMEnrichmentUsageConfig{Enabled: ptr.To(false)},
		}
	}

	// system-probe gets the SBOM settings of the core agent.
	wantSystemProbeEnvVars := func(t testing.TB, mgr *fake.PodTemplateManagers, containerImage, host string, more ...*corev1.EnvVar) {
		wantEnvVars := append([]*corev1.EnvVar{
			{
				Name:  DDSBOMEnabled,
				Value: "true",
			},
			{
				Name:  DDSBOMContainerImageEnabled,
				Value: containerImage,
			},
			{
				Name:  DDSBOMHostEnabled,
				Value: host,
			},
		}, more...)

		nodeSystemProbeEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName]
		assert.True(t, apiutils.IsEqualStruct(nodeSystemProbeEnvVars, wantEnvVars), "System probe envvars \ndiff = %s", cmp.Diff(nodeSystemProbeEnvVars, wantEnvVars))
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
		wantSystemProbeEnvVars(t, mgr, "false", "false")
		assert.False(t, mgr.PodTemplateSpec().Spec.HostPID)
		assert.Empty(t, mgr.SecurityContextMgr.CapabilitiesByC[apicommon.SystemProbeContainerName])
		assert.Empty(t, mgr.VolumeMgr.Volumes)
		assert.NotContains(t, mgr.AnnotationMgr.Annotations, common.SystemProbeAppArmorAnnotationKey)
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
			wantSystemProbeEnvVars(t, mgr, "true", "false")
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
		wantSystemProbeEnvVars(t, mgr, "true", "true")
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
		wantSystemProbeEnvVars(t, mgr, "true", "false")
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
			wantSystemProbeEnvVars(t, mgr, "true", "false")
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
		wantSystemProbeEnvVars(t, mgr, "false", "true")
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

		wantSystemProbeEnvVars(t, mgr, "false", "false", &corev1.EnvVar{
			Name:  DDSBOMEnrichmentUsageEnabled,
			Value: "true",
		})
		assert.True(t, mgr.PodTemplateSpec().Spec.HostPID)
		assert.Equal(t, common.SystemProbeAppArmorAnnotationValue, mgr.AnnotationMgr.Annotations[common.SystemProbeAppArmorAnnotationKey])
		assert.Equal(t, []corev1.Capability{"SYS_ADMIN", "SYS_PTRACE"}, mgr.SecurityContextMgr.CapabilitiesByC[apicommon.SystemProbeContainerName])
		wantMounts := []*corev1.VolumeMount{
			{Name: common.DebugfsVolumeName, MountPath: common.DebugfsPath},
			{Name: common.CgroupsVolumeName, MountPath: common.CgroupsMountPath, ReadOnly: true},
		}
		assert.ElementsMatch(t, wantMounts, mgr.VolumeMountMgr.VolumeMountsByC[apicommon.SystemProbeContainerName])
	}

	sbomWithEnrichmentUsageDisabledWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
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
				Value: "false",
			},
		}

		nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
		assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantCoreAgentEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantCoreAgentEnvVars))
		wantSystemProbeEnvVars(t, mgr, "false", "false", &corev1.EnvVar{
			Name:  DDSBOMEnrichmentUsageEnabled,
			Value: "false",
		})
		assert.False(t, mgr.PodTemplateSpec().Spec.HostPID)
		assert.Empty(t, mgr.SecurityContextMgr.CapabilitiesByC[apicommon.SystemProbeContainerName])
		assert.Empty(t, mgr.VolumeMgr.Volumes)
		assert.NotContains(t, mgr.AnnotationMgr.Annotations, common.SystemProbeAppArmorAnnotationKey)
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
		{
			Name:          "SBOM enabled, Enrichment Usage disabled",
			DDA:           sbomEnabledEnrichmentUsageDisabled,
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithEnrichmentUsageDisabledWantFunc),
		},
	}

	tests.Run(t, buildSBOMFeature)
}

var storageVolumes = []string{containerdDirVolumeName, criDirVolumeName, dockerDirVolumeName}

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
// leaves the runtime storage volumes and the AppArmor annotation out of the
// pod template.
func TestManageSingleContainerNodeAgent(t *testing.T) {
	f := &sbomFeature{
		enabled:                                 true,
		containerImageEnabled:                   true,
		containerImageUncompressedLayersSupport: true,
		containerImageUseMount:                  true,
		containerImageMountStorage:              true,
	}
	mgr := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
	require.NoError(t, f.ManageSingleContainerNodeAgent(mgr))
	assert.Empty(t, storageVolumeNames(mgr))
	assert.NotContains(t, mgr.AnnotationMgr.Annotations, agentAppArmorAnnotationKey)
}

// Test_sbomFeature_ConfigureEnrichmentUsage checks that the enrichment
// requires system-probe only when it is true. Unset, the Agent default
// applies in the system-probe that CWS runs.
func Test_sbomFeature_ConfigureEnrichmentUsage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		enrichment *v2alpha1.SBOMEnrichmentConfig
		want       []apicommon.AgentContainerName
	}{
		{name: "no usage config", enrichment: &v2alpha1.SBOMEnrichmentConfig{}, want: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}},
		{name: "unset", enrichment: usageConfig(nil), want: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}},
		{name: "true", enrichment: usageConfig(ptr.To(true)), want: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.SystemProbeContainerName}},
		{name: "false", enrichment: usageConfig(ptr.To(false)), want: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{
				Spec: v2alpha1.DatadogAgentSpec{
					Features: &v2alpha1.DatadogFeatures{
						SBOM: &v2alpha1.SBOMFeatureConfig{
							Enabled:    ptr.To(true),
							Enrichment: tc.enrichment,
						},
					},
				},
			}
			reqComp := buildSBOMFeature(nil).Configure(dda, &dda.Spec, nil)
			assert.Equal(t, tc.want, reqComp.Agent.Containers)
		})
	}
}

func usageConfig(enabled *bool) *v2alpha1.SBOMEnrichmentConfig {
	return &v2alpha1.SBOMEnrichmentConfig{Usage: &v2alpha1.SBOMEnrichmentUsageConfig{Enabled: enabled}}
}

// TestManageNodeAgentRemoteConfig checks that the SBOM settings of remote
// config override the spec in the agent and system-probe containers alike.
func TestManageNodeAgentRemoteConfig(t *testing.T) {
	dda := &v2alpha1.DatadogAgent{
		Spec: v2alpha1.DatadogAgentSpec{
			Features: &v2alpha1.DatadogFeatures{
				SBOM: &v2alpha1.SBOMFeatureConfig{
					Enabled: ptr.To(false),
					Host:    &v2alpha1.SBOMHostConfig{Enabled: ptr.To(true)},
				},
			},
		},
		Status: v2alpha1.DatadogAgentStatus{
			RemoteConfigConfiguration: &v2alpha1.RemoteConfigConfiguration{
				Features: &v2alpha1.DatadogFeatures{
					SBOM: &v2alpha1.SBOMFeatureConfig{
						Enabled:        ptr.To(true),
						ContainerImage: &v2alpha1.SBOMContainerImageConfig{Enabled: ptr.To(true)},
						Host:           &v2alpha1.SBOMHostConfig{Enabled: ptr.To(false)},
					},
				},
			},
		},
	}
	f := buildSBOMFeature(nil)
	reqComp := f.Configure(dda, &dda.Spec, dda.Status.RemoteConfigConfiguration)
	require.True(t, reqComp.IsEnabled())
	mgr := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
	require.NoError(t, f.ManageNodeAgent(mgr))

	want := map[string]string{
		DDSBOMEnabled:               "true",
		DDSBOMContainerImageEnabled: "true",
		DDSBOMHostEnabled:           "false",
	}
	for _, c := range []apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.SystemProbeContainerName} {
		env := map[string]string{}
		for _, e := range mgr.EnvVarMgr.EnvVarsByC[c] {
			env[e.Name] = e.Value
		}
		for name, value := range want {
			assert.Equal(t, value, env[name], "%s %s", c, name)
		}
	}
}
