// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package sbom

import (
	"testing"

	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/agent"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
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

	// system-probe gets the SBOM settings of the core agent, from which it
	// defaults sbom.enrichment.usage.enabled.
	wantSystemProbeEnvVars := func(t testing.TB, mgr *fake.PodTemplateManagers, containerImage, host string, more ...*corev1.EnvVar) {
		wantEnvVars := append([]*corev1.EnvVar{
			{
				Name:  DDSBOMEnabled,
				Value: "true",
			},
			{
				Name:  agent.DDContainerImageEnabled,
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
	}

	sbomWithContainerImageWantFunc := func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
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
		wantSystemProbeEnvVars(t, mgr, "true", "false")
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
	}

	onAutopilot := func(dda *v2alpha1.DatadogAgent) *v2alpha1.DatadogAgent {
		dda = dda.DeepCopy()
		dda.Annotations = map[string]string{kubernetes.ProviderAnnotationKey: kubernetes.GKEAutopilotProvider}
		return dda
	}

	// On GKE Autopilot, system-probe gets a true value of the enrichment alone.
	autopilotWantFunc := func(usage string) func(testing.TB, feature.PodTemplateManagers) {
		return func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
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
			}
			var wantProbeEnvVars []*corev1.EnvVar
			if usage != "" {
				usageEnvVar := &corev1.EnvVar{
					Name:  DDSBOMEnrichmentUsageEnabled,
					Value: usage,
				}
				wantCoreAgentEnvVars = append(wantCoreAgentEnvVars, usageEnvVar)
				if usage == "true" {
					wantProbeEnvVars = append(wantProbeEnvVars, usageEnvVar)
				}
			}

			nodeCoreAgentEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
			assert.True(t, apiutils.IsEqualStruct(nodeCoreAgentEnvVars, wantCoreAgentEnvVars), "Core agent envvars \ndiff = %s", cmp.Diff(nodeCoreAgentEnvVars, wantCoreAgentEnvVars))
			nodeSystemProbeEnvVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.SystemProbeContainerName]
			assert.True(t, apiutils.IsEqualStruct(nodeSystemProbeEnvVars, wantProbeEnvVars), "System probe envvars \ndiff = %s", cmp.Diff(nodeSystemProbeEnvVars, wantProbeEnvVars))
		}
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
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageWantFunc),
		},
		{
			Name:          "SBOM enabled, ContainerImage enabled, overlayFS direct scan",
			DDA:           sbomEnabledContainerImageOverlayFSEnabled,
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(sbomWithContainerImageOverlayFSWantFunc),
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
		{
			Name:          "SBOM enabled on GKE Autopilot",
			DDA:           onAutopilot(sbomEnabled),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(autopilotWantFunc("")),
		},
		{
			Name:          "SBOM enabled, Enrichment Usage disabled, on GKE Autopilot",
			DDA:           onAutopilot(sbomEnabledEnrichmentUsageDisabled),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(autopilotWantFunc("false")),
		},
		{
			Name:          "SBOM enabled, Enrichment Usage enabled, on GKE Autopilot",
			DDA:           onAutopilot(sbomEnabledEnrichmentUsageEnabled),
			WantConfigure: true,
			Agent:         test.NewDefaultComponentTest().WithWantFunc(autopilotWantFunc("true")),
		},
	}

	tests.Run(t, buildSBOMFeature)
}

// Test_sbomFeature_ConfigureEnrichmentUsage checks that the enrichment
// requires system-probe only when it is true. Unset, the Agent default
// applies in the system-probe that CWS runs.
func Test_sbomFeature_ConfigureEnrichmentUsage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage *bool
		want  []apicommon.AgentContainerName
	}{
		{name: "unset", want: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}},
		{name: "true", usage: ptr.To(true), want: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.SystemProbeContainerName}},
		{name: "false", usage: ptr.To(false), want: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{
				Spec: v2alpha1.DatadogAgentSpec{
					Features: &v2alpha1.DatadogFeatures{
						SBOM: &v2alpha1.SBOMFeatureConfig{
							Enabled: ptr.To(true),
							Enrichment: &v2alpha1.SBOMEnrichmentConfig{
								Usage: &v2alpha1.SBOMEnrichmentUsageConfig{Enabled: tc.usage},
							},
						},
					},
				},
			}
			reqComp := buildSBOMFeature(nil).Configure(dda, &dda.Spec, nil)
			assert.Equal(t, tc.want, reqComp.Agent.Containers)
		})
	}
}
