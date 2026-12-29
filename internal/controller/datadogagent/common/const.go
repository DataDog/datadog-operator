// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package common

// This file tracks constants used in features, component default code

// DDAgentUserID is the UID/GID used by the Datadog Agent containers when running as non-root.
const DDAgentUserID int64 = 100

// Resource names
const (
	DatadogTokenOldResourceName          = "datadogtoken"            // Kept for backward compatibility with agent <7.37.0
	DatadogLeaderElectionOldResourceName = "datadog-leader-election" // Kept for backward compatibility with agent <7.37.0
	DatadogCustomMetricsResourceName     = "datadog-custom-metrics"
	DatadogClusterIDResourceName         = "datadog-cluster-id"
	ExtensionAPIServerAuthResourceName   = "extension-apiserver-authentication"
	KubeSystemResourceName               = "kube-system"

	NodeAgentSuffix    = "node"
	ChecksRunnerSuffix = "ccr"
	ClusterAgentSuffix = "dca"

	CustomResourceDefinitionsName = "customresourcedefinitions"

	DefaultAgentInstallType = "k8s_manual"
)

// APM Telemetry
const (
	APMTelemetryConfigMapName  = "datadog-apm-telemetry-kpi"
	APMTelemetryInstallIDKey   = "install_id"
	APMTelemetryInstallTimeKey = "install_time"
	APMTelemetryInstallTypeKey = "install_type"
)

// Annotations
const (
	AppArmorAnnotationKey = "container.apparmor.security.beta.kubernetes.io"

	SystemProbeAppArmorAnnotationKey   = "container.apparmor.security.beta.kubernetes.io/system-probe"
	SystemProbeAppArmorAnnotationValue = "unconfined"
)

// Condition types
const (
	// ClusterAgentReconcileConditionType ReconcileConditionType for Cluster Agent component
	ClusterAgentReconcileConditionType = "ClusterAgentReconcile"
	// AgentReconcileConditionType ReconcileConditionType for Agent component
	AgentReconcileConditionType = "AgentReconcile"
	// ClusterChecksRunnerReconcileConditionType ReconcileConditionType for Cluster Checks Runner component
	ClusterChecksRunnerReconcileConditionType = "ClusterChecksRunnerReconcile"
	// CoreClusterChecksRunnerGroupActiveConditionType reports whether the core runner group takes its checks, or still
	// waits for an available runner. Only set while the group is deployed.
	CoreClusterChecksRunnerGroupActiveConditionType = "CoreClusterChecksRunnerGroupActive"
	// OtelAgentGatewayReconcileConditionType ReconcileConditionType for OTel Agent Gateway component
	OtelAgentGatewayReconcileConditionType = "OtelAgentGatewayReconcile"
	// OverrideReconcileConflictConditionType ReconcileConditionType for override conflict
	OverrideReconcileConflictConditionType = "OverrideReconcileConflict"
	// DatadogAgentReconcileErrorConditionType ReconcileConditionType for DatadogAgent reconcile error
	DatadogAgentReconcileErrorConditionType = "DatadogAgentReconcileError"
	// DatadogAgentInternalReconcileErrorConditionType ReconcileConditionType surfacing a DatadogAgentInternal reconcile error on its owning DatadogAgent or DatadogAgentProfile
	DatadogAgentInternalReconcileErrorConditionType = "DatadogAgentInternalReconcileError"
	// ClusterProviderDetectedConditionType reports the detected (or user-specified) cluster provider
	ClusterProviderDetectedConditionType = "ClusterProviderDetected"
	// FeatureNotSupportedOnProviderConditionType reports that an enabled feature is not supported on the detected provider
	FeatureNotSupportedOnProviderConditionType = "FeatureNotSupportedOnProvider"
	// OpenShiftSCCConditionType reports whether the node agent's ServiceAccount may use the
	// SecurityContextConstraints it needs to be admitted on OpenShift. Only set on OpenShift.
	OpenShiftSCCConditionType = "OpenShiftSCC"
	// DeprecatedConfigInUseConditionType reports that the DatadogAgent still relies on a
	// deprecated configuration surface, and names the replacement. It is informational:
	// the deprecated configuration keeps working until the release that removes it.
	DeprecatedConfigInUseConditionType = "DeprecatedConfigInUse"
	// ExperimentConfigStrandedConditionType reports that a running experiment
	// was aborted because its rollback baseline could not be proven safe
	// (TerminationReason baseline_missing or baseline_not_found).
	ExperimentConfigStrandedConditionType = "ExperimentConfigStranded"

	// LegacyMetricsForwarderActiveConditionType and LegacyMetricsForwarderErrorConditionType
	// are the status conditions the removed operator metrics forwarder used to set.
	// They are retained here only so the reconciler can delete them from the status
	// of objects upgraded from a release that still ran the forwarder; nothing sets them.
	LegacyMetricsForwarderActiveConditionType = "ActiveDatadogMetrics"
	LegacyMetricsForwarderErrorConditionType  = "DatadogMetricsError"
)

const (
	// DefaultTokenKey default token key (use in secret for instance).
	DefaultTokenKey = "token"
	// DefaultClusterAgentServicePort default cluster-agent service port
	DefaultClusterAgentServicePort = 5005
	// DefaultClusterChecksRunnerPort default cluster checks runner API port
	DefaultClusterChecksRunnerPort = 5005
	// DefaultDogstatsdPort default dogstatsd port
	DefaultDogstatsdPort = 8125
	// DefaultSystemProbeSocketPath default System Probe socket path
	DefaultSystemProbeSocketPath string = "/var/run/sysprobe/sysprobe.sock"
)

// Volumes and paths
const (
	ConfdVolumeName   = "confd"
	ConfdVolumePath   = "/conf.d"
	ConfigVolumeName  = "config"
	ConfigVolumePath  = "/etc/datadog-agent"
	ChecksdVolumeName = "checksd"
	ChecksdVolumePath = "/checks.d"

	// RmCorechecksVolumeName is the volume that overlays the agent's conf.d
	// directory on the cluster checks runner to prevent default core checks
	// from running there.
	RmCorechecksVolumeName = "remove-corechecks"
	// RmCorechecksConfdInitPath is the scratch mount path used by the init
	// container that seeds the remove-corechecks overlay with the packaged
	// conf.d assets (e.g. SNMP profiles) from the agent image.
	RmCorechecksConfdInitPath = "/opt/conf.d-overlay"

	HostRootVolumeName = "hostroot"
	HostRootHostPath   = "/"
	HostRootMountPath  = "/host/root"

	GroupVolumeName = "group"
	GroupHostPath   = "/etc/group"
	GroupMountPath  = "/etc/group"

	PasswdVolumeName = "passwd"
	PasswdHostPath   = "/etc/passwd"
	PasswdMountPath  = "/etc/passwd"

	// Agent 7.86.0+ process collection mounts the passwd volume here instead of PasswdMountPath.
	HostPasswdMountPath = "/host/etc/passwd"

	// Always mounted in the core agent and process-agent (like Helm): the Agent sets HOST_ETC=/host/etc
	// whenever that directory exists and then reads the host OS from /host/etc/os-release.
	// The volume name matches the Helm chart and the GKE Autopilot WorkloadAllowlist.
	OSReleaseFileVolumeName = "os-release-file"
	OSReleaseFileHostPath   = "/etc/os-release"
	OSReleaseFileMountPath  = "/host/etc/os-release"

	ProcdirVolumeName = "procdir"
	ProcdirHostPath   = "/proc"
	ProcdirMountPath  = "/host/proc"

	CgroupsVolumeName = "cgroups"
	CgroupsHostPath   = "/sys/fs/cgroup"
	CgroupsMountPath  = "/host/sys/fs/cgroup"

	SystemProbeSocketVolumeName = "sysprobe-socket-dir"
	SystemProbeSocketVolumePath = "/var/run/sysprobe"
	// SystemProbeLifetimeLockPath is the file system-probe holds an exclusive
	// flock on for its whole lifetime when ordered shutdown is enabled. It lives
	// in the shared sysprobe-socket-dir emptyDir so other containers can wait on it.
	SystemProbeLifetimeLockPath = SystemProbeSocketVolumePath + "/.running.lock"
	// NodeAgentExtendedTerminationGracePeriodSeconds is the node Agent pod's
	// grace period when the private action runner is split out or ordered
	// shutdown is enabled.
	NodeAgentExtendedTerminationGracePeriodSeconds int64 = 190
	// SystemProbeConfigFilePath is where the system-probe configuration is mounted.
	SystemProbeConfigFilePath = "/etc/datadog-agent/system-probe.yaml"

	DebugfsVolumeName = "debugfs"
	// same path on host and container
	DebugfsPath = "/sys/kernel/debug"

	TracefsVolumeName = "tracefs"
	// same path on host and container. Only mounted for providers whose kernel
	// exposes tracefs as a standalone mount instead of nesting it under
	// DebugfsPath (a hostPath mount of debugfs does not pull in a sibling
	// tracefs mount).
	TracefsPath = "/sys/kernel/tracing"

	ModulesVolumeName = "modules"
	// same path on host and container
	ModulesVolumePath = "/lib/modules"

	SrcVolumeName = "src"
	// same path on host and container
	SrcVolumePath = "/usr/src"

	LogDatadogVolumeName      = "logdatadog"
	LogDatadogVolumePath      = "/var/log/datadog"
	DefaultLogTempStoragePath = "/var/lib/datadog-agent/logs"
	TmpVolumeName             = "tmpdir"
	TmpVolumePath             = "/tmp"
	CertificatesVolumeName    = "certificates"
	CertificatesVolumePath    = "/etc/datadog-agent/certificates"
	AuthVolumeName            = "datadog-agent-auth"
	AuthVolumePath            = "/etc/datadog-agent/auth"
	InstallInfoVolumeName     = "installinfo"
	InstallInfoVolumeSubPath  = "install_info"
	InstallInfoVolumePath     = "/etc/datadog-agent/install_info"
	InstallInfoVolumeReadOnly = true

	DogstatsdSocketVolumeName  = "dsdsocket"
	DogstatsdAPMSocketHostPath = "/var/run/datadog"
	DogstatsdSocketLocalPath   = "/var/run/datadog"
	DogstatsdSocketName        = "dsd.socket"

	HostCriSocketPathPrefix = "/host"
	CriSocketVolumeName     = "runtimesocketdir"
	RuntimeDirVolumePath    = "/var/run"

	KubeletAgentCAPath            = "/var/run/host-kubelet-ca.crt"
	KubeletPodResourcesVolumeName = "kubelet-pod-resources"

	APMSocketVolumeName = "apmsocket"
	APMSocketName       = "apm.socket"

	SeccompSecurityVolumeName                   = "datadog-agent-security"
	SeccompSecurityVolumePath                   = "/etc/config"
	SeccompRootVolumeName                       = "seccomp-root"
	SeccompRootVolumePath                       = "/host/var/lib/kubelet/seccomp"
	SeccompRootPath                             = "/var/lib/kubelet/seccomp"
	SystemProbeSeccompKey                       = "system-probe-seccomp.json"
	SystemProbeAgentSecurityConfigMapSuffixName = "system-probe-seccomp"
	SystemProbeSeccompProfileName               = "system-probe"

	HostRunVolumeName = "hostrun"
	HostRunPath       = "/run"
	HostRunMountPath  = "/host/run"

	RunPathVolumeName  = "datadogrun"
	RunPathVolumeMount = "/opt/datadog-agent/run"

	FlightRecorderSocketVolumeName = "flightrecorder-socket"
	FlightRecorderSocketPath       = "/var/run/datadog/flightrecorder"
	FlightRecorderDataVolumeName   = "flightrecorder-data"
	FlightRecorderDataPath         = "/data/signals"
)

// Field paths
const (
	// FieldPathSpecNodeName used as FieldPath for selecting the NodeName
	FieldPathSpecNodeName = "spec.nodeName"

	// FieldPathStatusHostIP used as FieldPath to retrieve the host ip
	FieldPathStatusHostIP = "status.hostIP"

	// FieldPathStatusPodIP used as FieldPath to retrieve the pod ip
	FieldPathStatusPodIP = "status.podIP"

	// FieldPathMetaName used as FieldPath to retrieve the pod name
	FieldPathMetaName = "metadata.name"
)
