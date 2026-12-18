// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2026-present Datadog, Inc.

package privateactionrunner

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
	"gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	legacyyaml "sigs.k8s.io/yaml"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/volume"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	pkgutils "github.com/DataDog/datadog-operator/pkg/utils"
)

func init() {
	err := feature.Register(feature.PrivateActionRunnerIDType, buildPrivateActionRunnerFeature)
	if err != nil {
		panic(err)
	}
}

func buildPrivateActionRunnerFeature(options *feature.Options) feature.Feature {
	parFeat := &privateActionRunnerFeature{}
	if options != nil {
		parFeat.logger = options.Logger
		parFeat.reader = options.Client
	}
	return parFeat
}

type privateActionRunnerFeature struct {
	owner                     metav1.Object
	logger                    logr.Logger
	reader                    client.Reader
	nodeEnabled               bool
	configuredFromSpec        bool
	nodeConfigData            string
	nodeCoreConfigData        string
	nodeCoreEnabled           *bool
	nodeCoreEnv               []corev1.EnvVar
	nodeSharedEnv             []corev1.EnvVar
	nodeRunnerEnv             []corev1.EnvVar
	nodeRunnerName            string
	splitEnabled              bool
	systemdConfig             systemdHostConfig
	systemdConfigErr          error
	packetCaptureConfig       packetCaptureConfig
	packetCaptureConfigErr    error
	clusterConfig             *PrivateActionRunnerConfig
	clusterConfigData         string
	clusterServiceAccountName string
	k8sRemediationEnabled     bool
	k8sRemediationConfigured  bool
	configErr                 error
}

// ID returns the ID of the Feature
func (f *privateActionRunnerFeature) ID() feature.IDType {
	return feature.PrivateActionRunnerIDType
}

const defaultConfigData = "private_action_runner:\n    enabled: true\n"

// kubernetesActionsDefaultConfigData is used for the Cluster Agent when the runner is only enabled
// because Kubernetes Actions communicates through it. Leave the identity secret name to the
// Agent so switching between Kubernetes Actions and annotation-based config reuses the identity.
const kubernetesActionsDefaultConfigData = "private_action_runner:\n    enabled: true\n    self_enroll: true\n"

// Configure configures the feature from the spec, falling back to legacy annotations and Kubernetes Actions.
func (f *privateActionRunnerFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ *v2alpha1.RemoteConfigConfiguration) (reqComp feature.RequiredComponents) {
	*f = privateActionRunnerFeature{owner: dda, logger: f.logger, reader: f.reader}
	var spec *v2alpha1.PrivateActionRunnerFeatureConfig
	if ddaSpec.Features != nil {
		spec = ddaSpec.Features.PrivateActionRunner
	}
	// Precedence: feature spec, then legacy annotations, then Kubernetes Actions.
	var node, cluster componentConfig
	if spec != nil {
		f.configuredFromSpec = true
		// Disabled PAR still configures existing agents, without requiring them or a runner container.
		reqComp.Agent.Containers = []apicommon.AgentContainerName{apicommon.CoreAgentContainerName}
		reqComp.ClusterAgent.Containers = []apicommon.AgentContainerName{apicommon.ClusterAgentContainerName}
		var nodeErr, clusterErr error
		node, nodeErr = configurationFromFeature(spec, spec.NodeAgent)
		cluster, clusterErr = configurationFromFeature(spec, spec.ClusterAgent)
		if clusterErr == nil && cluster.enabled {
			clusterErr = readClusterEnrollmentSettings(dda, ddaSpec.Override[v2alpha1.ClusterAgentComponentName], f.reader, cluster.settings)
		}
		f.configErr = errors.Join(nodeErr, clusterErr)
	} else {
		node, cluster = legacyConfiguration(dda)
		if featureutils.IsKubernetesActionsPAREnabled(ddaSpec) {
			cluster, f.configErr = kubernetesActionsConfiguration(dda, ddaSpec, cluster, f.reader)
		}
	}

	if node.enabled {
		reqComp.Agent = f.configureNodeAgent(dda, ddaSpec, node)
	}
	if cluster.enabled {
		if clusterAgent := f.configureClusterAgent(dda, ddaSpec, cluster); clusterAgent.IsEnabled() {
			reqComp.ClusterAgent = clusterAgent
		}
	}
	// override.clusterAgent.disabled takes precedence over PAR's request to enable
	// the Cluster Agent, preventing its deployment.
	if reqComp.ClusterAgent.IsEnabled() {
		if override := ddaSpec.Override[v2alpha1.ClusterAgentComponentName]; override != nil && override.Disabled != nil && *override.Disabled {
			f.logger.Info("Warning: Private Action Runner is enabled on the Cluster Agent, but override.clusterAgent.disabled is true; the Cluster Agent will not be deployed")
		}
	}
	return reqComp
}

func (f *privateActionRunnerFeature) configureNodeAgent(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, node componentConfig) feature.RequiredComponent {
	f.nodeEnabled = true
	f.nodeConfigData = node.configData
	f.systemdConfig, f.systemdConfigErr = systemdHostConfigFromAnnotations(dda.GetAnnotations())
	f.packetCaptureConfig, f.packetCaptureConfigErr = packetCaptureConfigFromAnnotations(dda.GetAnnotations())
	version := experimental.ResolveComponentContainerVersion(dda, ddaSpec, v2alpha1.NodeAgentComponentName, apicommon.PrivateActionRunnerContainerName)
	// Split mode is the default unless explicitly disabled or the image is known to be too old.
	f.splitEnabled = pkgutils.IsAboveMinVersion(version, privateActionRunnerSplitMinVersion, new(true))
	if featureutils.HasFeatureDisableAnnotation(dda, featureutils.EnablePrivateActionRunnerSplitAnnotation) {
		f.splitEnabled = false
	}
	f.nodeCoreConfigData, f.nodeCoreEnabled = nodeConfigForCore(node.configData)
	f.nodeRunnerName = string(apicommon.PrivateActionRunnerContainerName)
	if override := ddaSpec.Override[v2alpha1.NodeAgentComponentName]; override != nil {
		f.nodeSharedEnv = override.Env
		if core := override.Containers[apicommon.CoreAgentContainerName]; core != nil {
			f.nodeCoreEnv = core.Env
		}
		if runner := override.Containers[apicommon.PrivateActionRunnerContainerName]; runner != nil {
			f.nodeRunnerEnv = runner.Env
			if runner.Name != nil {
				f.nodeRunnerName = *runner.Name
			}
		}
	}
	// An older Agent does not serve the capture socket, so the runner would
	// dial a socket that never exists.
	if f.packetCaptureConfig.enabled && !pkgutils.IsAboveMinVersion(version, packetCaptureMinVersion, new(true)) {
		f.logger.Info("Agent is too old for Private Action Runner packet capture, not enabling it", "agentVersion", version, "minVersion", packetCaptureMinVersion)
		f.packetCaptureConfig.enabled = false
	}

	containers := []apicommon.AgentContainerName{
		apicommon.CoreAgentContainerName,
		apicommon.PrivateActionRunnerContainerName,
	}
	if f.packetCaptureConfig.enabled {
		containers = append(containers, apicommon.SystemProbeContainerName)
	}
	return feature.RequiredComponent{
		IsRequired: new(true),
		Containers: containers,
	}
}

// configureClusterAgent returns an unset component when legacy config data cannot be used.
func (f *privateActionRunnerFeature) configureClusterAgent(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, cluster componentConfig) feature.RequiredComponent {
	required := feature.RequiredComponent{
		IsRequired: new(true),
		Containers: []apicommon.AgentContainerName{apicommon.ClusterAgentContainerName},
	}
	f.clusterConfigData = cluster.configData
	if f.configErr != nil {
		// Keep the component required so configuration errors are surfaced by ManageDependencies.
		return required
	}

	// Feature-built settings are already parsed; legacy config data is parsed here.
	clusterConfig := cluster.settings
	if clusterConfig == nil {
		var err error
		if clusterConfig, err = parsePrivateActionRunnerConfig(f.clusterConfigData); err != nil {
			f.logger.Error(err, "failed to parse private action runner config")
			return feature.RequiredComponent{}
		}
	}
	if !clusterConfig.Enabled {
		// Due-diligence
		f.logger.V(1).Info("private_action_runner.enabled=false in configdata is overridden by the feature enable setting")
		clusterConfig.Enabled = true
		var err error
		if f.clusterConfigData, err = overrideEnabledValueInConfigData(f.clusterConfigData, true); err != nil {
			f.logger.Error(err, "failed to update enabled field in config data")
			return feature.RequiredComponent{}
		}
	}
	f.clusterConfig = clusterConfig
	f.k8sRemediationEnabled = featureutils.IsKubernetesRemediationEnabled(dda, ddaSpec)
	f.k8sRemediationConfigured = f.k8sRemediationEnabled || (ddaSpec.Features != nil && ddaSpec.Features.PrivateActionRunner != nil && ddaSpec.Features.PrivateActionRunner.KubernetesRemediationsEnabled != nil)
	f.clusterServiceAccountName = constants.GetClusterAgentServiceAccount(dda.GetName(), ddaSpec)
	return required
}

// ManageDependencies allows a feature to manage its dependencies.
func (f *privateActionRunnerFeature) ManageDependencies(managers feature.ResourceManagers) error {
	if f.configErr != nil {
		return fmt.Errorf("invalid Private Action Runner configuration: %w", f.configErr)
	}
	// Handle Node Agent dependencies.
	if f.nodeEnabled {
		// Create ConfigMap with the resolved configuration.
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      f.getConfigMapName(),
				Namespace: f.owner.GetNamespace(),
			},
			Data: map[string]string{
				privateActionRunnerFileName: f.nodeConfigData,
			},
		}

		if f.nodeCoreConfigData != "" {
			cm.Data[corePrivateActionRunnerFileName] = f.nodeCoreConfigData
		}
		if err := managers.Store().AddOrUpdate(kubernetes.ConfigMapKind, cm); err != nil {
			return err
		}
	}

	// Handle Cluster Agent dependencies (ConfigMap for config and RBAC for secret access)
	if f.clusterConfig != nil && f.clusterConfig.Enabled {
		// Create ConfigMap with the resolved configuration.
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      f.getClusterAgentConfigMapName(),
				Namespace: f.owner.GetNamespace(),
			},
			Data: map[string]string{
				privateActionRunnerFileName: f.clusterConfigData,
			},
		}

		if err := managers.Store().AddOrUpdate(kubernetes.ConfigMapKind, cm); err != nil {
			return err
		}

		// Provision secret permissions only for Kubernetes-backed self-enrollment.
		selfEnroll := f.clusterConfig.SelfEnroll == nil || *f.clusterConfig.SelfEnroll
		useK8sSecret := f.clusterConfig.IdentityUseK8sSecret == nil || *f.clusterConfig.IdentityUseK8sSecret
		if selfEnroll && useK8sSecret {
			// This creates a Role (not ClusterRole) with permissions on the identity secret used during self enrollment
			err := managers.RBACManager().AddPolicyRulesByComponent(
				v2alpha1.ClusterAgentComponentName,
				f.owner.GetNamespace(),
				f.getRbacResourcesName(),
				f.clusterServiceAccountName,
				getClusterAgentRBACPolicyRules(f.clusterConfig.IdentitySecretName),
			)
			if err != nil {
				return err
			}
		}

		if f.k8sRemediationEnabled {
			// This creates a ClusterRole with cluster-wide access to workload resources for k8s remediation.
			err := managers.RBACManager().AddClusterPolicyRulesByComponent(
				v2alpha1.ClusterAgentComponentName,
				f.owner.GetNamespace(),
				f.getRbacResourcesName(),
				f.clusterServiceAccountName,
				getK8sRemediationPolicyRules(),
			)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func (f *privateActionRunnerFeature) getConfigMapName() string {
	return fmt.Sprintf("%s-privateactionrunner", constants.GetDDAName(f.owner))
}

func (f *privateActionRunnerFeature) getClusterAgentConfigMapName() string {
	return fmt.Sprintf("%s-clusteragent-privateactionrunner", constants.GetDDAName(f.owner))
}

func (f *privateActionRunnerFeature) getRbacResourcesName() string {
	return fmt.Sprintf("%s-%s", f.owner.GetName(), privateActionRunnerSuffix)
}

// ManageClusterAgent allows a feature to configure the ClusterAgent's corev1.PodTemplateSpec
func (f *privateActionRunnerFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	if f.configErr != nil {
		return fmt.Errorf("invalid Private Action Runner configuration: %w", f.configErr)
	}
	if f.clusterConfig == nil || !f.clusterConfig.Enabled {
		if f.configuredFromSpec {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{Name: DDPAREnabled, Value: "false"})
		}
		return nil
	}

	if f.k8sRemediationConfigured {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDPARKubernetesRemediationsEnabled,
			Value: strconv.FormatBool(f.k8sRemediationEnabled),
		})
	}

	configMapName := f.getClusterAgentConfigMapName()

	cmConfig := &v2alpha1.ConfigMapConfig{
		Name: configMapName,
	}
	volName := fmt.Sprintf("%s-%s", f.owner.GetName(), privateActionRunnerVolumeNameSuffix)
	vol := volume.GetVolumeFromConfigMap(cmConfig, configMapName, volName)
	managers.Volume().AddVolume(&vol)

	volMount := corev1.VolumeMount{
		Name:      fmt.Sprintf("%s-%s", f.owner.GetName(), privateActionRunnerVolumeNameSuffix),
		MountPath: PrivateActionRunnerConfigPath,
		SubPath:   privateActionRunnerFileName,
		ReadOnly:  true,
	}
	managers.VolumeMount().AddVolumeMountToContainer(&volMount, apicommon.ClusterAgentContainerName)

	podTemplate := managers.PodTemplateSpec()
	for i, container := range podTemplate.Spec.Containers {
		if container.Name == string(apicommon.ClusterAgentContainerName) {
			// Set args if not already set (default CMD is from Dockerfile, ENTRYPOINT is /entrypoint.sh)
			// See https://github.com/DataDog/datadog-agent/blob/1ed74f0b3924390f1b40e82e83e50d530e1f8f3b/Dockerfiles/cluster-agent/Dockerfile
			if len(container.Args) == 0 {
				podTemplate.Spec.Containers[i].Args = []string{"datadog-cluster-agent", "start"}
			}
			// Add -E flag to args
			podTemplate.Spec.Containers[i].Args = append(podTemplate.Spec.Containers[i].Args, fmt.Sprintf("-E=%s", PrivateActionRunnerConfigPath))
			break
		}
	}

	return nil
}

// ManageNodeAgent allows a feature to configure the Node Agent's corev1.PodTemplateSpec
func (f *privateActionRunnerFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	if f.configErr != nil {
		return fmt.Errorf("invalid Private Action Runner configuration: %w", f.configErr)
	}
	if !f.nodeEnabled {
		if f.configuredFromSpec {
			managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.UnprivilegedSingleAgentContainerName, apicommon.PrivateActionRunnerContainerName}, &corev1.EnvVar{Name: DDPAREnabled, Value: "false"})
		}
		return nil
	}
	if f.systemdConfigErr != nil {
		return fmt.Errorf("invalid Private Action Runner systemd configuration: %w", f.systemdConfigErr)
	}
	if f.packetCaptureConfigErr != nil {
		return fmt.Errorf("invalid Private Action Runner packet capture configuration: %w", f.packetCaptureConfigErr)
	}

	configMapName := f.getConfigMapName()

	cmConfig := &v2alpha1.ConfigMapConfig{
		Name: configMapName,
	}
	volName := fmt.Sprintf("%s-%s", f.owner.GetName(), privateActionRunnerVolumeNameSuffix)
	vol := volume.GetVolumeFromConfigMap(cmConfig, configMapName, volName)
	managers.Volume().AddVolume(&vol)

	volMount := corev1.VolumeMount{
		Name:      volName,
		MountPath: PrivateActionRunnerConfigPath,
		SubPath:   privateActionRunnerFileName,
		ReadOnly:  true,
	}
	managers.VolumeMount().AddVolumeMountToContainer(&volMount, apicommon.PrivateActionRunnerContainerName)

	if f.splitEnabled {
		runVolume := corev1.Volume{
			Name: privateActionRunnerRunVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		}
		managers.Volume().AddVolume(&runVolume)
		managers.VolumeMount().AddVolumeMountToContainer(&corev1.VolumeMount{
			Name:      privateActionRunnerRunVolumeName,
			MountPath: privateActionRunnerRunPath,
		}, apicommon.PrivateActionRunnerContainerName)

		managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{
			apicommon.CoreAgentContainerName, apicommon.PrivateActionRunnerContainerName,
		}, &corev1.EnvVar{
			Name: "DD_PRIVATE_ACTION_RUNNER_SPLIT_ENABLED", Value: "true",
		})
		for _, env := range []*corev1.EnvVar{
			{Name: "DD_PRIVATE_ACTION_RUNNER_EXTRA_CONFIG_PATH", Value: PrivateActionRunnerConfigPath},
			{Name: "DD_PM_SOCKET_PATH", Value: privateActionRunnerSocketPath},
		} {
			managers.EnvVar().AddEnvVarToContainer(apicommon.PrivateActionRunnerContainerName, env)
		}

		podTemplate := managers.PodTemplateSpec()
		if podTemplate.Spec.TerminationGracePeriodSeconds == nil || *podTemplate.Spec.TerminationGracePeriodSeconds < privateActionRunnerGracePeriod {
			podTemplate.Spec.TerminationGracePeriodSeconds = new(privateActionRunnerGracePeriod)
		}
		for i := range podTemplate.Spec.Containers {
			if podTemplate.Spec.Containers[i].Name == string(apicommon.PrivateActionRunnerContainerName) {
				podTemplate.Spec.Containers[i].Command = []string{privateActionRunnerEntrypoint}
				podTemplate.Spec.Containers[i].Args = nil
				podTemplate.Spec.Containers[i].ReadinessProbe = &corev1.Probe{
					ProbeHandler: corev1.ProbeHandler{
						Exec: &corev1.ExecAction{Command: []string{privateActionRunnerProbe}},
					},
				}
				break
			}
		}
	}
	f.mountNodeConfigInCore(managers, volMount)

	// procdir volume mount
	procdirVol, procdirVolMount := volume.GetVolumes(common.ProcdirVolumeName, common.ProcdirHostPath, common.ProcdirMountPath, true)
	managers.Volume().AddVolume(&procdirVol)
	managers.VolumeMount().AddVolumeMountToContainer(&procdirVolMount, apicommon.PrivateActionRunnerContainerName)

	// os-release volume mount
	osReleaseVol, osReleaseVolMount := common.GetVolumeForOSRelease(), common.GetVolumeMountForOSRelease()
	managers.Volume().AddVolume(&osReleaseVol)
	managers.VolumeMount().AddVolumeMountToContainer(&osReleaseVolMount, apicommon.PrivateActionRunnerContainerName)

	// host var log volume mount
	varLogVol, varLogVolMount := volume.GetVolumes(hostVarLogVolumeName, hostVarLogHostPath, hostVarLogMountPath, true)
	managers.Volume().AddVolume(&varLogVol)
	managers.VolumeMount().AddVolumeMountToContainer(&varLogVolMount, apicommon.PrivateActionRunnerContainerName)

	f.systemdConfig.addVolumeMounts(managers)
	f.packetCaptureConfig.addSocket(managers)

	// Add NET_RAW capability for network operations
	managers.SecurityContext().AddCapabilitiesToContainer(
		[]corev1.Capability{"NET_RAW"},
		apicommon.PrivateActionRunnerContainerName,
	)

	return nil
}

const (
	corePrivateActionRunnerFileName   = "privateactionrunner-core.yaml"
	corePrivateActionRunnerConfigPath = "/etc/datadog-agent/" + corePrivateActionRunnerFileName
	parEnvPrefix                      = "DD_PRIVATE_ACTION_RUNNER_"
)

// Core streams configuration to remote Agents. Keep credentials, identity
// references, potentially sensitive endpoints, and runner startup controls local to PAR.
var nodePARExcludedSettings = []string{
	"credentials",
	"identity_file_path",
	"identity_secret_name",
	"opms_extra_headers",
	"par_dd_url",
	"private_key",
	"urn",
	"extra_config_path",
	"split_enabled",
}

func nodeConfigForCore(data string) (string, *bool) {
	// Match the Agent's permissive YAML parsing for legacy annotations.
	var config map[string]any
	if err := legacyyaml.Unmarshal([]byte(data), &config); err != nil {
		return "", nil
	}
	settings := make(map[string]any)
	for section, value := range config {
		if nested, ok := value.(map[string]any); ok && strings.EqualFold(section, privateActionRunnerConfigKey) {
			for key, setting := range nested {
				settings[strings.ToLower(key)] = setting
			}
		}
	}
	// Prefer explicit dotted keys over the equivalent nested keys.
	for key, value := range config {
		if setting, ok := strings.CutPrefix(strings.ToLower(key), privateActionRunnerConfigKey+"."); ok && setting != "" {
			settings[setting] = value
		}
	}
	for key := range settings {
		root, _, _ := strings.Cut(key, ".")
		if slices.Contains(nodePARExcludedSettings, root) {
			delete(settings, key)
		}
	}
	if len(settings) == 0 {
		return "", nil
	}
	var enabled *bool
	if value, err := strconv.ParseBool(fmt.Sprint(settings[privateActionRunnerEnabledKey])); err == nil {
		enabled = new(value)
	}
	out, err := yaml.Marshal(map[string]any{privateActionRunnerConfigKey: settings})
	if err != nil {
		return "", nil
	}
	return string(out), enabled
}

func mirrorNodePAREnv(env corev1.EnvVar) bool {
	setting, ok := strings.CutPrefix(strings.ToUpper(env.Name), parEnvPrefix)
	if !ok || setting == "" || (env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil) {
		return false
	}
	for _, key := range nodePARExcludedSettings {
		excluded := strings.ToUpper(key)
		if setting == excluded || strings.HasPrefix(setting, excluded+"_") {
			return false
		}
	}
	return true
}

func (f *privateActionRunnerFeature) mountNodeConfigInCore(managers feature.PodTemplateManagers, mount corev1.VolumeMount) {
	enabled := f.nodeCoreEnabled
	if enabled == nil && f.splitEnabled {
		enabled = new(true)
	}
	if enabled != nil {
		managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, &corev1.EnvVar{
			Name: DDPAREnabled, Value: strconv.FormatBool(*enabled),
		})
	}
	if f.nodeCoreConfigData != "" {
		mount.SubPath = corePrivateActionRunnerFileName
		mount.MountPath = corePrivateActionRunnerConfigPath
		managers.VolumeMount().AddVolumeMountToContainer(&mount, apicommon.CoreAgentContainerName)
		for i := range managers.PodTemplateSpec().Spec.Containers {
			core := &managers.PodTemplateSpec().Spec.Containers[i]
			if core.Name == string(apicommon.CoreAgentContainerName) {
				core.Command = append(core.Command, "-E="+corePrivateActionRunnerConfigPath)
				break
			}
		}
	}
	f.mirrorNodeEnvInCore(managers)
}

func (f *privateActionRunnerFeature) mirrorNodeEnvInCore(managers feature.PodTemplateManagers) {
	var defaultRunnerEnv []corev1.EnvVar
	for _, container := range managers.PodTemplateSpec().Spec.Containers {
		if container.Name == string(apicommon.PrivateActionRunnerContainerName) {
			defaultRunnerEnv = container.Env
			break
		}
	}
	for _, env := range f.nodeRunnerEnv {
		if !mirrorNodePAREnv(env) {
			continue
		}
		if strings.Contains(strings.ReplaceAll(env.Value, "$$", ""), "$(") {
			// An existing runner entry retains its position when overrides replace its value.
			sameName := func(existing corev1.EnvVar) bool { return existing.Name == env.Name }
			if slices.ContainsFunc(defaultRunnerEnv, sameName) || slices.ContainsFunc(f.nodeSharedEnv, sameName) ||
				slices.ContainsFunc(f.nodeCoreEnv, sameName) {
				continue
			}
			value, ok := f.sharedNodeEnvLiteral(env.Value)
			if !ok {
				continue
			}
			env.Value = value
		}
		if env.ValueFrom != nil && env.ValueFrom.ResourceFieldRef != nil && env.ValueFrom.ResourceFieldRef.ContainerName == "" {
			// An implicit resource reference resolves against the container that receives it.
			env.ValueFrom = env.ValueFrom.DeepCopy()
			env.ValueFrom.ResourceFieldRef.ContainerName = f.nodeRunnerName
		}
		managers.EnvVar().AddEnvVarToContainer(apicommon.CoreAgentContainerName, &env)
	}
}

func (f *privateActionRunnerFeature) sharedNodeEnvLiteral(reference string) (string, bool) {
	// Component env is applied before new runner entries. Only resolve direct references to shared literals.
	name, hasPrefix := strings.CutPrefix(reference, "$(")
	name, hasSuffix := strings.CutSuffix(name, ")")
	if !hasPrefix || !hasSuffix || name == "" || strings.ContainsAny(name, "$()") {
		return "", false
	}
	if strings.EqualFold(name, "DD_API_KEY") || strings.EqualFold(name, "DD_APP_KEY") ||
		strings.EqualFold(name, "DD_APPLICATION_KEY") ||
		(strings.HasPrefix(strings.ToUpper(name), parEnvPrefix) && !mirrorNodePAREnv(corev1.EnvVar{Name: name})) {
		return "", false
	}
	if slices.ContainsFunc(f.nodeRunnerEnv, func(env corev1.EnvVar) bool { return env.Name == name }) {
		return "", false
	}
	for _, env := range slices.Backward(f.nodeSharedEnv) {
		if env.Name == name {
			return env.Value, env.ValueFrom == nil && !strings.Contains(env.Value, "$")
		}
	}
	return "", false
}

// ManageSingleContainerNodeAgent allows a feature to configure the single Agent container.
func (f *privateActionRunnerFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	// Private Action Runner requires a separate container. Still apply explicit disablement.
	if !f.nodeEnabled {
		return f.ManageNodeAgent(managers)
	}
	return nil
}

// ManageClusterChecksRunner allows a feature to configure the ClusterChecksRunnerAgent's corev1.PodTemplateSpec
func (f *privateActionRunnerFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	// Private Action Runner doesn't run in cluster checks runner
	return nil
}

// ManageOtelAgentGateway allows a feature to configure the OtelAgentGateway's corev1.PodTemplateSpec
func (f *privateActionRunnerFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	// Private Action Runner doesn't run in OTel Agent Gateway
	return nil
}
