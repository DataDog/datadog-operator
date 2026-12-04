// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package cspm

import (
	"strconv"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/merger"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/configmap"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/volume"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/providercaps"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

// runInSystemProbeMinVersion is the first Agent release shipping compliance_config.run_in_system_probe.
// RunInSystemProbe only defaults to true from this version on: on an older Agent the security-agent
// would be dropped with nothing taking over the compliance checks.
const runInSystemProbeMinVersion = "7.77.0-0"

func init() {
	err := feature.Register(feature.CSPMIDType, buildCSPMFeature)
	if err != nil {
		panic(err)
	}
}

func buildCSPMFeature(options *feature.Options) feature.Feature {
	cspmFeat := &cspmFeature{}

	if options != nil {
		cspmFeat.logger = options.Logger
	}

	return cspmFeat
}

type cspmFeature struct {
	enable                    bool
	spec                      *v2alpha1.DatadogAgentSpec
	serviceAccountName        string
	checkInterval             string
	hostBenchmarksEnabled     bool
	databaseBenchmarksEnabled bool
	runInSystemProbe          bool

	owner  metav1.Object
	logger logr.Logger

	customConfig  *v2alpha1.CustomConfig
	configMapName string
}

// ID returns the ID of the Feature
func (f *cspmFeature) ID() feature.IDType {
	return feature.CSPMIDType
}

// NodeAgentProviderCapabilities returns provider-conditional pod-template
// mutations for the node agent. Talos has no host user/group database, so
// the passwd and group volumes this feature adds are stripped.
func (f *cspmFeature) NodeAgentProviderCapabilities() providercaps.ProviderCapabilityMap {
	return providercaps.ProviderCapabilityMap{
		kubernetes.TalosProvider: {
			RemoveVolumes: []string{common.PasswdVolumeName, common.GroupVolumeName},
		},
	}
}

// Configure is used to configure the feature from a v2alpha1.DatadogAgent instance.
func (f *cspmFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, ddaRCStatus *v2alpha1.RemoteConfigConfiguration) (reqComp feature.RequiredComponents) {
	f.owner = dda
	f.spec = ddaSpec

	// Merge configuration from Status.RemoteConfigConfiguration into the Spec
	mergeConfigs(ddaSpec, ddaRCStatus)

	cspmConfig := ddaSpec.Features.CSPM

	if cspmConfig != nil && apiutils.BoolValue(cspmConfig.Enabled) {
		f.enable = true
		f.serviceAccountName = constants.GetClusterAgentServiceAccount(dda.GetName(), ddaSpec)

		if cspmConfig.CheckInterval != nil {
			f.checkInterval = strconv.FormatInt(cspmConfig.CheckInterval.Nanoseconds(), 10)
		}

		if cspmConfig.CustomBenchmarks != nil {
			f.customConfig = cspmConfig.CustomBenchmarks
		}
		f.configMapName = constants.GetConfName(dda, f.customConfig, defaultCSPMConf)

		if cspmConfig.HostBenchmarks != nil && apiutils.BoolValue(cspmConfig.HostBenchmarks.Enabled) {
			f.hostBenchmarksEnabled = true
		}

		if cspmConfig.DatabaseBenchmarks != nil && apiutils.BoolValue(cspmConfig.DatabaseBenchmarks.Enabled) {
			f.databaseBenchmarksEnabled = true
		}

		if cspmConfig.RunInSystemProbe == nil {
			// Written back to the spec, as the system-probe seccomp profile reads it from there.
			cspmConfig.RunInSystemProbe = new(agentSupportsRunInSystemProbe(ddaSpec))
		}
		f.runInSystemProbe = *cspmConfig.RunInSystemProbe

		// Determine which container to use for CSPM on the node
		nodeContainers := []apicommon.AgentContainerName{apicommon.SecurityAgentContainerName}
		if f.runInSystemProbe {
			nodeContainers = []apicommon.AgentContainerName{apicommon.SystemProbeContainerName}
		} else if f.databaseBenchmarksEnabled {
			// The Security Agent fetches the database configurations from the System Probe
			nodeContainers = append(nodeContainers, apicommon.SystemProbeContainerName)
		}

		reqComp = feature.RequiredComponents{
			ClusterAgent: feature.RequiredComponent{
				IsRequired: new(true),
				Containers: []apicommon.AgentContainerName{apicommon.ClusterAgentContainerName},
			},
			Agent: feature.RequiredComponent{
				IsRequired: new(true),
				Containers: nodeContainers,
			},
		}
	}

	return reqComp
}

func mergeConfigs(ddaSpec *v2alpha1.DatadogAgentSpec, ddaRCStatus *v2alpha1.RemoteConfigConfiguration) {
	if ddaRCStatus == nil || ddaRCStatus.Features == nil || ddaRCStatus.Features.CSPM == nil || ddaRCStatus.Features.CSPM.Enabled == nil {
		return
	}

	if ddaSpec.Features == nil {
		ddaSpec.Features = &v2alpha1.DatadogFeatures{}
	}

	if ddaSpec.Features.CSPM == nil {
		ddaSpec.Features.CSPM = &v2alpha1.CSPMFeatureConfig{}
	}

	if ddaRCStatus.Features.CSPM.Enabled != nil {
		ddaSpec.Features.CSPM.Enabled = ddaRCStatus.Features.CSPM.Enabled
	}
}

// agentSupportsRunInSystemProbe reports whether the node Agent is recent enough to run the compliance
// checks in the system-probe. A version the Operator cannot parse is assumed recent enough.
func agentSupportsRunInSystemProbe(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	defaultIfVersionUnknown := true
	return utils.IsAboveMinVersion(common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName), runInSystemProbeMinVersion, &defaultIfVersionUnknown)
}

// ManageDependencies allows a feature to manage its dependencies.
// Feature's dependencies should be added in the store.
func (f *cspmFeature) ManageDependencies(managers feature.ResourceManagers) error {
	// Create configMap if one does not already exist and ConfigData is defined
	if f.customConfig != nil && f.customConfig.ConfigMap == nil && f.customConfig.ConfigData != nil {
		cm, err := configmap.BuildConfigMapConfigData(f.owner.GetNamespace(), f.customConfig.ConfigData, f.configMapName, cspmConfFileName)
		if err != nil {
			return err
		}

		if cm != nil {
			if err := managers.Store().AddOrUpdate(kubernetes.ConfigMapKind, cm); err != nil {
				return err
			}
		}
	}

	// Manage RBAC
	rbacName := getRBACResourceName(f.owner)

	return managers.RBACManager().AddClusterPolicyRulesByComponent(f.owner.GetNamespace(), rbacName, f.serviceAccountName, getRBACPolicyRules(), string(v2alpha1.ClusterAgentComponentName))
}

// ManageClusterAgent allows a feature to configure the ClusterAgent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *cspmFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	if f.customConfig != nil {
		var vol corev1.Volume
		var volMount corev1.VolumeMount

		if f.customConfig.ConfigMap != nil {
			// Custom config is referenced via ConfigMap
			// Cannot use standard GetVolumesFromConfigMap because security features are not under /conf.d
			vol = volume.GetVolumeFromConfigMap(f.customConfig.ConfigMap, f.configMapName, cspmConfigVolumeName)

			// Need to use subpaths so that existing configurations are not overwritten
			for _, item := range f.customConfig.ConfigMap.Items {
				volMount = corev1.VolumeMount{
					Name:      cspmConfigVolumeName,
					MountPath: securityAgentComplianceConfigDirVolumePath + "/" + item.Path,
					SubPath:   item.Path,
					ReadOnly:  true,
				}

				managers.VolumeMount().AddVolumeMountToContainer(&volMount, apicommon.ClusterAgentContainerName)
			}
		} else {
			// Custom config is referenced via ConfigData (and configMap is created in ManageDependencies)
			vol = volume.GetBasicVolume(f.configMapName, cspmConfigVolumeName)

			// Need to use subpaths so that existing configurations are not overwritten
			volMount = volume.GetVolumeMountWithSubPath(
				cspmConfigVolumeName,
				securityAgentComplianceConfigDirVolumePath+"/"+cspmConfFileName,
				cspmConfFileName,
			)
			managers.VolumeMount().AddVolumeMountToContainer(&volMount, apicommon.ClusterAgentContainerName)
		}
		// Mount custom policies to cluster agent container.
		managers.Volume().AddVolume(&vol)
	}

	enabledEnvVar := &corev1.EnvVar{
		Name:  DDComplianceConfigEnabled,
		Value: "true",
	}
	managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, enabledEnvVar)

	if f.checkInterval != "" {
		intervalEnvVar := &corev1.EnvVar{
			Name:  DDComplianceConfigCheckInterval,
			Value: f.checkInterval,
		}
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, intervalEnvVar)
	}

	return nil
}

// ManageSingleContainerNodeAgent allows a feature to configure the Agent container for the Node Agent's corev1.PodTemplateSpec
// if SingleContainerStrategy is enabled and can be used with the configured feature set.
// It should do nothing if the feature doesn't need to configure it.
func (f *cspmFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	return nil
}

// ManageNodeAgent allows a feature to configure the Node Agent's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *cspmFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	// Determine which container to use based on runInSystemProbe
	targetContainer := apicommon.SecurityAgentContainerName
	if f.runInSystemProbe {
		targetContainer = apicommon.SystemProbeContainerName
	}

	// security context capabilities
	capabilities := []corev1.Capability{
		"AUDIT_CONTROL",
		"AUDIT_READ",
		"KILL",
	}
	managers.SecurityContext().AddCapabilitiesToContainer(capabilities, targetContainer)

	volMountMgr := managers.VolumeMount()
	VolMgr := managers.Volume()

	// Custom policies are copied and merged with default policies via a workaround in the init-volume container.
	if f.customConfig != nil {
		var vol corev1.Volume
		var volMount corev1.VolumeMount

		if f.customConfig.ConfigMap != nil {
			// Custom config is referenced via ConfigMap
			// Cannot use typical GetVolumesFromConfigMap because security features are not under /conf.d
			vol = volume.GetVolumeFromConfigMap(f.customConfig.ConfigMap, f.configMapName, cspmConfigVolumeName)
			volMount = corev1.VolumeMount{
				Name:      cspmConfigVolumeName,
				MountPath: "/etc/datadog-agent-compliance-benchmarks",
				ReadOnly:  true,
			}
		} else {
			// Custom config is referenced via ConfigData (and configMap is created in ManageDependencies)
			vol = volume.GetBasicVolume(f.configMapName, cspmConfigVolumeName)

			volMount = corev1.VolumeMount{
				Name:      cspmConfigVolumeName,
				MountPath: "/etc/datadog-agent-compliance-benchmarks",
				ReadOnly:  true,
			}
		}
		// Mount custom policies to init-volume container.
		managers.VolumeMount().AddVolumeMountToInitContainer(&volMount, apicommon.InitVolumeContainerName)
		managers.Volume().AddVolume(&vol)

		// Add workaround command to init-volume container
		for id, container := range managers.PodTemplateSpec().Spec.InitContainers {
			if container.Name == "init-volume" {
				managers.PodTemplateSpec().Spec.InitContainers[id].Args = []string{
					managers.PodTemplateSpec().Spec.InitContainers[id].Args[0] + ";cp -v /etc/datadog-agent-compliance-benchmarks/* /opt/datadog-agent/compliance.d/",
				}
			}
		}

		// Add empty volume to target container (Security Agent or System Probe)
		benchmarksVol, benchmarksVolMount := volume.GetVolumesEmptyDir(securityAgentComplianceConfigDirVolumeName, securityAgentComplianceConfigDirVolumePath, true)
		managers.Volume().AddVolume(&benchmarksVol)
		managers.VolumeMount().AddVolumeMountToContainer(&benchmarksVolMount, targetContainer)

		// Add compliance.d volume mount to init-volume container at different path
		benchmarkVolMountInitVol := corev1.VolumeMount{
			Name:      securityAgentComplianceConfigDirVolumeName,
			MountPath: "/opt/datadog-agent/compliance.d",
			ReadOnly:  false,
		}
		volMountMgr.AddVolumeMountToInitContainer(&benchmarkVolMountInitVol, apicommon.InitVolumeContainerName)
	}

	// cgroups volume mount
	cgroupsVol, cgroupsVolMount := volume.GetVolumes(common.CgroupsVolumeName, common.CgroupsHostPath, common.CgroupsMountPath, true)
	volMountMgr.AddVolumeMountToContainer(&cgroupsVolMount, targetContainer)
	VolMgr.AddVolume(&cgroupsVol)

	// passwd volume mount
	passwdVol, passwdVolMount := volume.GetVolumes(common.PasswdVolumeName, common.PasswdHostPath, common.PasswdMountPath, true)
	volMountMgr.AddVolumeMountToContainer(&passwdVolMount, targetContainer)
	VolMgr.AddVolume(&passwdVol)

	// procdir volume mount
	procdirVol, procdirVolMount := volume.GetVolumes(common.ProcdirVolumeName, common.ProcdirHostPath, common.ProcdirMountPath, true)
	volMountMgr.AddVolumeMountToContainer(&procdirVolMount, targetContainer)
	VolMgr.AddVolume(&procdirVol)

	// host root volume mount
	hostRootVol, hostRootVolMount := volume.GetVolumes(common.HostRootVolumeName, common.HostRootHostPath, common.HostRootMountPath, true)
	volMountMgr.AddVolumeMountToContainer(&hostRootVolMount, targetContainer)
	VolMgr.AddVolume(&hostRootVol)

	// group volume mount
	groupVol, groupVolMount := volume.GetVolumes(common.GroupVolumeName, common.GroupHostPath, common.GroupMountPath, true)
	volMountMgr.AddVolumeMountToContainer(&groupVolMount, targetContainer)
	VolMgr.AddVolume(&groupVol)

	// env vars
	// The compliance settings are added to every container of the pod, not only to the one
	// actually running the checks. When config streaming is enabled, the consumer container
	// drops its own env layer and replays the Core Agent's config snapshot; if the Core Agent
	// doesn't carry these settings, they silently revert to their default values.
	enabledEnvVar := &corev1.EnvVar{
		Name:  DDComplianceConfigEnabled,
		Value: "true",
	}
	managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName, targetContainer}, enabledEnvVar)

	// HOST_ROOT is not a config setting, it only makes sense where the host root volume is mounted.
	hostRootEnvVar := &corev1.EnvVar{
		Name:  common.DDHostRootEnvVar,
		Value: common.HostRootMountPath,
	}
	managers.EnvVar().AddEnvVarToContainer(targetContainer, hostRootEnvVar)

	if f.checkInterval != "" {
		intervalEnvVar := &corev1.EnvVar{
			Name:  DDComplianceConfigCheckInterval,
			Value: f.checkInterval,
		}
		managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName, targetContainer}, intervalEnvVar)
	}

	hostBenchmarksEnabledEnvVar := &corev1.EnvVar{
		Name:  DDComplianceHostBenchmarksEnabled,
		Value: apiutils.BoolToString(&f.hostBenchmarksEnabled),
	}
	managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName, targetContainer}, hostBenchmarksEnabledEnvVar)

	runInSystemProbeEnvVar := &corev1.EnvVar{
		Name:  DDComplianceConfigRunInSystemProbe,
		Value: apiutils.BoolToString(&f.runInSystemProbe),
	}
	managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName, targetContainer}, runInSystemProbeEnvVar)

	if f.runInSystemProbe {
		// The system-probe submits the compliance payloads itself and cannot resolve a
		// secret-backed api_key on its own, so it needs config sync to get the resolved value.
		featureutils.EnableConfigSyncForDirectSend(managers, f.spec, []apicommon.AgentContainerName{
			apicommon.CoreAgentContainerName,
			apicommon.SystemProbeContainerName,
		})
	}

	if f.databaseBenchmarksEnabled {
		f.manageDatabaseBenchmarks(managers, targetContainer)
	}

	return nil
}

// manageDatabaseBenchmarks configures the node agent for database benchmarks. The System Probe
// always gets the setting: it enables its compliance module, which loads the database configurations.
// When CSPM runs in the Security Agent, the Security Agent queries this module through the System Probe socket.
func (f *cspmFeature) manageDatabaseBenchmarks(managers feature.PodTemplateManagers, targetContainer apicommon.AgentContainerName) {
	dbBenchmarksEnabledEnvVar := &corev1.EnvVar{
		Name:  DDComplianceDBBenchmarksEnabled,
		Value: "true",
	}
	managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.SystemProbeContainerName}, dbBenchmarksEnabledEnvVar)

	if targetContainer != apicommon.SecurityAgentContainerName {
		return
	}
	managers.EnvVar().AddEnvVarToContainer(apicommon.SecurityAgentContainerName, dbBenchmarksEnabledEnvVar)

	// socket volume mount (needs write perms for the system probe container but not the security agent)
	socketVol, socketVolMount := volume.GetVolumesEmptyDir(common.SystemProbeSocketVolumeName, common.SystemProbeSocketVolumePath, false)
	managers.Volume().AddVolume(&socketVol)
	managers.VolumeMount().AddVolumeMountToContainer(&socketVolMount, apicommon.SystemProbeContainerName)

	// Keep an existing mount (e.g. the read-write one added by CWS) rather than replacing it.
	_, socketVolMountReadOnly := volume.GetVolumesEmptyDir(common.SystemProbeSocketVolumeName, common.SystemProbeSocketVolumePath, true)
	_ = managers.VolumeMount().AddVolumeMountToContainerWithMergeFunc(&socketVolMountReadOnly, apicommon.SecurityAgentContainerName, merger.IgnoreNewVolumeMountMergeFunction)

	socketEnvVar := &corev1.EnvVar{
		Name:  common.DDSystemProbeSocket,
		Value: common.DefaultSystemProbeSocketPath,
	}
	managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.SecurityAgentContainerName, apicommon.SystemProbeContainerName}, socketEnvVar)
}

// ManageClusterChecksRunner allows a feature to configure the ClusterChecksRunner's corev1.PodTemplateSpec
// It should do nothing if the feature doesn't need to configure it.
func (f *cspmFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *cspmFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return nil
}
