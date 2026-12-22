// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package utils

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

const (
	ProcessConfigRunInCoreAgentMinVersion = "7.60.0-0"
	// ADPDogstatsdDelegationMinVersion is the minimum Agent version that natively disables Core Agent
	// DogStatsD when data_plane.enabled and data_plane.dogstatsd.enabled are both true. Below this
	// version the Operator must set DD_USE_DOGSTATSD=false explicitly to avoid a bind conflict.
	ADPDogstatsdDelegationMinVersion = "7.75.0-0"
	// AgentIPCUnixSocketMinVersion is the minimum Agent version supporting the
	// agent_ipc unix socket transport; older agents ignore it and would silently
	// lose config sync, so they keep the TCP port.
	AgentIPCUnixSocketMinVersion = "7.87.0-0"
	// DataPlaneConfigMinAgentVersion is the first Agent version that knows the `data_plane.enabled` setting. Older
	// Agents warn about an unknown environment variable, so the Operator only sets DD_DATA_PLANE_ENABLED=false on
	// this version and later.
	DataPlaneConfigMinAgentVersion = "7.72.0-0"
	// DefaultDataPlaneMinAgentVersion is the minimum Agent version that receives the Operator-level Data Plane default.
	// Explicit Data Plane configuration remains available for older versions.
	DefaultDataPlaneMinAgentVersion   = "7.84.0-0"
	EnableADPAnnotation               = "agent.datadoghq.com/adp-enabled"
	EnableFineGrainedKubeletAuthz     = "agent.datadoghq.com/fine-grained-kubelet-authorization-enabled"
	EnableKSMApiServerCacheAnnotation = "agent.datadoghq.com/ksm-use-apiserver-cache"

	EnableInstrumentationCRDAnnotation = "agent.datadoghq.com/instrumentation-crd-enabled"

	EnableFlightRecorderAnnotation = "agent.datadoghq.com/flightrecorder-enabled"
	EnableNetworkCRDsAnnotation    = "agent.datadoghq.com/network-crds-enabled"

	EnablePrivateActionRunnerAnnotation                     = "agent.datadoghq.com/private-action-runner-enabled"
	EnablePrivateActionRunnerSplitAnnotation                = "agent.datadoghq.com/private-action-runner-split-enabled"
	PrivateActionRunnerConfigDataAnnotation                 = "agent.datadoghq.com/private-action-runner-configdata"
	EnablePrivateActionRunnerSystemdAnnotation              = "agent.datadoghq.com/private-action-runner-systemd-enabled"
	PrivateActionRunnerSystemdJournalStorageAnnotation      = "agent.datadoghq.com/private-action-runner-systemd-journal-storage"
	EnablePrivateActionRunnerSystemdJournalVacuumAnnotation = "agent.datadoghq.com/private-action-runner-systemd-journal-vacuum-enabled"
	EnablePrivateActionRunnerPacketCaptureAnnotation        = "agent.datadoghq.com/private-action-runner-packet-capture-enabled"

	EnableCNMDirectSendAnnotation = "agent.datadoghq.com/cnm-direct-send-enabled"
	EnableKueueAnnotation         = "agent.datadoghq.com/kueue-enabled"
	KueueConfigAnnotation         = "agent.datadoghq.com/kueue-config"

	EnableKAISchedulerAnnotation = "agent.datadoghq.com/kai-scheduler-enabled"
	KAISchedulerConfigAnnotation = "agent.datadoghq.com/kai-scheduler-config"

	// DefaultAgentIpcPort and DefaultAgentIpcConfigRefreshInterval configure config sync, which
	// serves resolved config (notably a secret-backed api_key) from the core agent to sub-processes.
	DefaultAgentIpcPort                  = "5009"
	DefaultAgentIpcConfigRefreshInterval = "60"

	EnableClusterAgentPrivateActionRunnerAnnotation      = "cluster-agent.datadoghq.com/private-action-runner-enabled"
	ClusterAgentPrivateActionRunnerConfigDataAnnotation  = "cluster-agent.datadoghq.com/private-action-runner-configdata"
	ClusterAgentPrivateActionRunnerK8sRemediationEnabled = "cluster-agent.datadoghq.com/private-action-runner-k8s-remediation-enabled"

	EnableCheckRunnerAnnotation = "agent.datadoghq.com/check-runner-enabled"
)

// Host Profiler annotations are deprecated in favor of spec.features.hostProfiler and will be removed
// in a future release. Until then, spec.features.hostProfiler takes precedence and the annotations
// are still read as a fallback for settings not defined in the spec.
const (
	// Deprecated: use spec.features.hostProfiler.enabled.
	EnableHostProfilerAnnotation = "agent.datadoghq.com/host-profiler-enabled"
	// EnableHostProfilerSeccompAnnotation controls whether the host-profiler applies its localhost
	// seccomp profile (and the init container that installs it on the node). Defaults to enabled;
	// set to "false" to disable both the seccomp profile and its setup init container.
	//
	// Deprecated: use spec.features.hostProfiler.seccomp.enabled.
	EnableHostProfilerSeccompAnnotation = "agent.datadoghq.com/host-profiler-seccomp-enabled"
	// Deprecated: use spec.features.hostProfiler.seccomp.loggingEnabled.
	EnableHostProfilerLoggingSeccompAnnotation = "agent.datadoghq.com/host-profiler-logging-seccomp-enabled"
	// HostProfilerSELinuxTypeAnnotation overrides the SELinux type applied to the host-profiler container.
	//
	// Deprecated: use spec.features.hostProfiler.seLinuxType.
	HostProfilerSELinuxTypeAnnotation = "agent.datadoghq.com/host-profiler-selinux-type"
	// Deprecated: use spec.features.hostProfiler.runAsRoot (inverted: "true" here means runAsRoot: false).
	EnableHostProfilerNonRootAnnotation = "agent.datadoghq.com/host-profiler-non-root-enabled"
)

func agentSupportsRunInCoreAgent(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	return utils.IsAboveMinVersion(common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName), ProcessConfigRunInCoreAgentMinVersion, nil)
}

// ShouldRunProcessChecksInCoreAgent determines whether process checks should run in the core agent
// based on the provider and agent version. Windows agents always run process checks in the
// standalone process-agent. Agents >= 7.60.0 support running process checks in the core agent on
// Linux. As of Agent 7.78, process checks always run in the core agent on Linux and the
// DD_PROCESS_CONFIG_RUN_IN_CORE_AGENT_ENABLED envvar is no longer recognized.
func ShouldRunProcessChecksInCoreAgent(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	return !isWindowsProfile(dda) && agentSupportsRunInCoreAgent(ddaSpec)
}

func isWindowsProfile(obj metav1.Object) bool {
	return obj.GetLabels()[constants.ProfileLabelKey] != "" &&
		obj.GetAnnotations()[kubernetes.ProviderAnnotationKey] == kubernetes.WindowsProvider
}

func HasFeatureEnableAnnotation(dda metav1.Object, annotation string) bool {
	if value, ok := dda.GetAnnotations()[annotation]; ok {
		return value == "true"
	}
	return false
}

// HasFeatureDisableAnnotation returns true if the annotation is explicitly set to "false".
// It is used by features that are enabled by default and can be opted out of.
func HasFeatureDisableAnnotation(dda metav1.Object, annotation string) bool {
	if value, ok := dda.GetAnnotations()[annotation]; ok {
		return value == "false"
	}
	return false
}

func GetFeatureConfigAnnotation(dda metav1.Object, annotation string) (string, bool) {
	value, ok := dda.GetAnnotations()[annotation]
	return value, ok
}

// DecodeStrictJSON decodes a single JSON value into out, rejecting unknown fields and trailing values.
func DecodeStrictJSON(raw string, out any) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple JSON values")
		}
		return err
	}
	return nil
}

// AgentSupportsADPDogstatsdDelegation returns true if the agent version is >= 7.75.0, meaning it
// natively disables Core DogStatsD when data_plane.enabled + data_plane.dogstatsd.enabled are true.
// For older agents the Operator must set DD_USE_DOGSTATSD=false explicitly.
func AgentSupportsADPDogstatsdDelegation(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	return utils.IsAboveMinVersion(common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName), ADPDogstatsdDelegationMinVersion, nil)
}

// AgentSupportsDataPlaneConfig returns true if the Agent image selected by the spec knows `data_plane.enabled`.
// An unparseable version (custom image) defaults to true: setting the variable on an Agent that ignores it only
// logs a warning, while leaving it unset could let a newer Agent enable the Data Plane on its own.
func AgentSupportsDataPlaneConfig(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	return utils.IsAboveMinVersion(common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName), DataPlaneConfigMinAgentVersion, nil)
}

// IsDataPlaneEnabled returns true if the Data Plane is enabled. See ResolveDataPlane.
func IsDataPlaneEnabled(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, defaultEnabled bool) bool {
	enabled, _ := ResolveDataPlane(dda, ddaSpec, defaultEnabled)
	return enabled
}

// ResolveDataPlane decides whether the Data Plane is enabled, and returns the reason for logs and tests.
//
// The decision has three steps:
//  1. An explicit setting wins: the CRD (`spec.features.dataPlane.enabled`) takes precedence over the legacy
//     annotation.
//  2. Otherwise the Data Plane is only allowed through the Operator-level default, for Agent versions that support it.
//  3. When allowed, it is enabled if a feature requires it (see dataPlaneRequired) or if it has at least one active
//     pipeline (see dataPlaneHasActivePipeline). Without one, the Data Plane would exit on startup and restart
//     repeatedly.
func ResolveDataPlane(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, defaultEnabled bool) (bool, string) {
	// Step 1: explicit settings.
	if ddaSpec.Features != nil && ddaSpec.Features.DataPlane != nil && ddaSpec.Features.DataPlane.Enabled != nil {
		if *ddaSpec.Features.DataPlane.Enabled {
			return true, "enabled by spec.features.dataPlane.enabled"
		}
		return false, "disabled by spec.features.dataPlane.enabled"
	}
	if HasFeatureDisableAnnotation(dda, EnableADPAnnotation) {
		return false, "disabled by the " + EnableADPAnnotation + " annotation"
	}
	if HasFeatureEnableAnnotation(dda, EnableADPAnnotation) {
		return true, "enabled by the " + EnableADPAnnotation + " annotation"
	}

	// Step 2: the Operator-level default must apply.
	if !defaultEnabled {
		return false, "the Operator-level default is disabled"
	}
	if !AgentSupportsDefaultDataPlane(ddaSpec) {
		return false, "the Operator-level default requires Agent " + DefaultDataPlaneMinAgentVersion + " or later"
	}

	// Step 3: something must need the Data Plane.
	if reason, required := dataPlaneRequired(dda); required {
		return true, reason
	}
	if !dataPlaneHasActivePipeline(dda, ddaSpec) {
		return false, "no active pipeline"
	}
	return true, "Operator-level default with an active pipeline"
}

// dataPlaneRequired reports whether a feature depends on the Data Plane, and which one.
func dataPlaneRequired(dda metav1.Object) (string, bool) {
	if HasFeatureEnableAnnotation(dda, EnableCheckRunnerAnnotation) {
		return "required by the check runner (" + EnableCheckRunnerAnnotation + ")", true
	}
	return "", false
}

// dataPlaneHasActivePipeline reports whether the Data Plane would have at least one pipeline to run. The DogStatsD
// pipeline is active unless `spec.features.dataPlane.dogstatsd.enabled` is false or the spec disables DogStatsD in
// the Core Agent, which then turns off the Data Plane's DogStatsD pipeline too.
//
// When the Operator starts enabling another Data Plane pipeline (OTLP, logs, traces, ...), add it here; otherwise the
// default leaves the Data Plane off whenever DogStatsD is off.
func dataPlaneHasActivePipeline(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	if IsDataPlaneDogstatsdEnabled(ddaSpec) && !CoreAgentDogstatsdDisabled(ddaSpec) {
		return true
	}
	// The check runner's checks pipeline also counts; it is reported as required by dataPlaneRequired first.
	return HasFeatureEnableAnnotation(dda, EnableCheckRunnerAnnotation)
}

// CoreAgentDogstatsdDisabled returns true if the spec disables DogStatsD in the Core Agent (`use_dogstatsd: false`).
//
// The Core Agent then forces `data_plane.dogstatsd.enabled` to false, which leaves the Data Plane with no pipeline:
// it exits and crash-loops, so the Operator-level default must not enable it. Environment variables take precedence
// over `datadog.yaml`, and later env sources override earlier ones in the order the Operator applies them:
// `spec.global.env`, then `spec.override.nodeAgent.env`, then `spec.override.nodeAgent.containers.agent.env`.
// Values that can't be read from the spec (`valueFrom`, `envFrom`, a `datadog.yaml` ConfigMap) are not considered.
func CoreAgentDogstatsdDisabled(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	value, set := "", false
	applyEnv := func(envs []corev1.EnvVar) {
		for _, env := range envs {
			if env.Name != common.DDDogstatsdEnabled {
				continue
			}
			set = true
			value = ""
			if env.ValueFrom == nil {
				value = env.Value
			}
		}
	}

	if ddaSpec.Global != nil {
		applyEnv(ddaSpec.Global.Env)
	}
	nodeAgent := ddaSpec.Override[v2alpha1.NodeAgentComponentName]
	if nodeAgent != nil {
		applyEnv(nodeAgent.Env)
		if container := nodeAgent.Containers[apicommon.CoreAgentContainerName]; container != nil {
			applyEnv(container.Env)
		}
	}

	if !set && nodeAgent != nil {
		if customConfig, ok := nodeAgent.CustomConfigurations[v2alpha1.AgentGeneralConfigFile]; ok && customConfig.ConfigData != nil {
			config := map[string]any{}
			if err := yaml.Unmarshal([]byte(*customConfig.ConfigData), &config); err == nil {
				if useDogstatsd, found := config["use_dogstatsd"]; found {
					set = true
					value = fmt.Sprint(useDogstatsd)
				}
			}
		}
	}

	if !set {
		return false
	}
	enabled, err := strconv.ParseBool(strings.TrimSpace(value))
	return err == nil && !enabled
}

// AgentSupportsDefaultDataPlane checks the Agent image selected by the spec.
// The experimental per-container image override can later replace that image.
// Unlike other version checks in this file, an unparseable version defaults to false: this gates an
// implicit, Operator-level default rather than an explicit user opt-in, so an unknown Agent version
// must not silently enable the Data Plane.
func AgentSupportsDefaultDataPlane(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	return utils.IsAboveMinVersion(common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName), DefaultDataPlaneMinAgentVersion, new(false))
}

// IsDataPlaneDogstatsdEnabled returns true if the Data Plane should handle DogStatsD.
// Defaults to true: when data_plane.enabled=true, ADP handles DogStatsD unless explicitly disabled.
func IsDataPlaneDogstatsdEnabled(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	if ddaSpec.Features != nil && ddaSpec.Features.DataPlane != nil &&
		ddaSpec.Features.DataPlane.Dogstatsd != nil && ddaSpec.Features.DataPlane.Dogstatsd.Enabled != nil {
		return *ddaSpec.Features.DataPlane.Dogstatsd.Enabled
	}
	return true
}

func ShouldCreateLocalAgentService(ddaSpec *v2alpha1.DatadogAgentSpec, platformInfo kubernetes.PlatformInfo) bool {
	forceEnableLocalService := false
	if ddaSpec != nil && ddaSpec.Global != nil && ddaSpec.Global.LocalService != nil {
		forceEnableLocalService = apiutils.BoolValue(ddaSpec.Global.LocalService.ForceEnableLocalService)
	}

	return common.ShouldCreateAgentLocalService(platformInfo.GetVersionInfo(), forceEnableLocalService)
}

// AgentIPCConfigSyncEnvVars returns the agent_ipc env vars that config sync
// requires: the unix socket transport on agents that support it, the TCP port
// otherwise.
func AgentIPCConfigSyncEnvVars(ddaSpec *v2alpha1.DatadogAgentSpec) []*corev1.EnvVar {
	transportEnvVar := &corev1.EnvVar{
		Name:  common.DDAgentIpcPort,
		Value: DefaultAgentIpcPort,
	}
	if utils.IsAboveMinVersion(common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName), AgentIPCUnixSocketMinVersion, nil) {
		transportEnvVar = &corev1.EnvVar{
			Name:  common.DDAgentIpcUseSocket,
			Value: "true",
		}
	}
	return []*corev1.EnvVar{
		transportEnvVar,
		{Name: common.DDAgentIpcConfigRefreshInterval, Value: DefaultAgentIpcConfigRefreshInterval},
	}
}

// EnableConfigSyncForDirectSend sets the agent_ipc env vars that config sync requires
// on the given containers: with direct send, system-probe cannot resolve an ENC[...]
// api_key itself and needs the value resolved by the core agent. Values match the
// otelcollector and hostprofiler features; user-provided values win.
func EnableConfigSyncForDirectSend(managers feature.PodTemplateManagers, ddaSpec *v2alpha1.DatadogAgentSpec, containers []apicommon.AgentContainerName) {
	keepCurrent := func(current, _ *corev1.EnvVar) (*corev1.EnvVar, error) { return current, nil }
	for _, envVar := range AgentIPCConfigSyncEnvVars(ddaSpec) {
		for _, container := range containers {
			managers.EnvVar().AddEnvVarToContainerWithMergeFunc(container, envVar, keepCurrent)
		}
	}
}

// IsKubernetesRemediationEnabled resolves the typed remediation setting with a legacy
// annotation fallback. Remediation requires an enabled Cluster Agent Private Action Runner.
func IsKubernetesRemediationEnabled(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	enabled := HasFeatureEnableAnnotation(dda, ClusterAgentPrivateActionRunnerK8sRemediationEnabled)
	if ddaSpec != nil && ddaSpec.Features != nil && ddaSpec.Features.PrivateActionRunner != nil {
		par := ddaSpec.Features.PrivateActionRunner
		if par.KubernetesRemediationsEnabled != nil {
			enabled = *par.KubernetesRemediationsEnabled
		}
		parEnabled := apiutils.BoolValue(par.Enabled)
		if par.ClusterAgent != nil && par.ClusterAgent.Enabled != nil {
			parEnabled = *par.ClusterAgent.Enabled
		}
		return enabled && parEnabled
	}
	return enabled && (HasFeatureEnableAnnotation(dda, EnableClusterAgentPrivateActionRunnerAnnotation) || IsKubernetesActionsPAREnabled(ddaSpec))
}

// IsKubernetesActionsRCEnabled returns whether Kubernetes Actions should be delivered to the
// Cluster Agent through Remote Configuration. Defaults to true when unset.
func IsKubernetesActionsRCEnabled(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	if ddaSpec == nil || ddaSpec.Features == nil || ddaSpec.Features.KubernetesActions == nil {
		return false
	}
	ka := ddaSpec.Features.KubernetesActions
	if !apiutils.BoolValue(ka.Enabled) {
		return false
	}
	if ka.Communication == nil || ka.Communication.RemoteConfiguration == nil || ka.Communication.RemoteConfiguration.Enabled == nil {
		return true
	}
	return *ka.Communication.RemoteConfiguration.Enabled
}

// KubernetesActionsMinVersion is the minimum Cluster Agent version that supports the Kubernetes
// Actions feature, through both Remote Configuration and the Private Action Runner.
const KubernetesActionsMinVersion = "7.84.0-0"

// IsKubernetesActionsPARRequested returns whether the DatadogAgent asks for Kubernetes Actions to be
// delivered through the Cluster Agent Private Action Runner, regardless of the Cluster Agent version.
// Defaults to true when unset.
func IsKubernetesActionsPARRequested(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	if ddaSpec == nil || ddaSpec.Features == nil || ddaSpec.Features.KubernetesActions == nil {
		return false
	}
	ka := ddaSpec.Features.KubernetesActions
	if !apiutils.BoolValue(ka.Enabled) {
		return false
	}
	if ka.Communication == nil || ka.Communication.PrivateActionRunner == nil || ka.Communication.PrivateActionRunner.Enabled == nil {
		return true
	}
	return *ka.Communication.PrivateActionRunner.Enabled
}

// IsKubernetesActionsPAREnabled returns whether Kubernetes Actions should be delivered to the
// Cluster Agent through the Cluster Agent Private Action Runner: it is requested and the Cluster
// Agent supports Kubernetes Actions.
func IsKubernetesActionsPAREnabled(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	return IsKubernetesActionsPARRequested(ddaSpec) &&
		utils.IsAboveMinVersion(common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.ClusterAgentComponentName), KubernetesActionsMinVersion, nil)
}
