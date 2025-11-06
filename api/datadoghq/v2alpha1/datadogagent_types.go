// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package v2alpha1

import (
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/api/datadoghq/common"
)

// ComponentName is the name of a Deployment Component
type ComponentName string

const (
	// NodeAgentComponentName is the name of the Datadog Node Agent
	NodeAgentComponentName ComponentName = "nodeAgent"
	// ClusterAgentComponentName is the name of the Cluster Agent
	ClusterAgentComponentName ComponentName = "clusterAgent"
	// ClusterChecksRunnerComponentName is the name of the Cluster Check Runner
	ClusterChecksRunnerComponentName ComponentName = "clusterChecksRunner"
	// OtelAgentGatewayComponentName is the name of the OTel Agent Gateway
	OtelAgentGatewayComponentName ComponentName = "otelAgentGateway"
)

// DatadogAgentSpec defines the desired state of DatadogAgent
type DatadogAgentSpec struct {
	// Features running on the Agent and Cluster Agent
	// +optional
	Features *DatadogFeatures `json:"features,omitempty"`

	// Global settings to configure the agents
	// +optional
	Global *GlobalConfig `json:"global,omitempty"`

	// Override the default configurations of the agents
	// +optional
	Override map[ComponentName]*DatadogAgentComponentOverride `json:"override,omitempty"`
}

// DatadogFeatures are features running on the Agent and Cluster Agent.
// +k8s:openapi-gen=true
type DatadogFeatures struct {
	// Application-level features

	// OtelCollector configuration.
	// +doc-gen:link=https://docs.datadoghq.com/opentelemetry/setup/ddot_collector/install/kubernetes_daemonset/?tab=datadogoperator#overview
	OtelCollector *OtelCollectorFeatureConfig `json:"otelCollector,omitempty"`
	// OtelAgentGateway configuration.
	OtelAgentGateway *OtelAgentGatewayFeatureConfig `json:"otelAgentGateway,omitempty"`
	// LogCollection configuration.
	LogCollection *LogCollectionFeatureConfig `json:"logCollection,omitempty"`
	// LiveProcessCollection configuration.
	LiveProcessCollection *LiveProcessCollectionFeatureConfig `json:"liveProcessCollection,omitempty"`
	// LiveContainerCollection configuration.
	LiveContainerCollection *LiveContainerCollectionFeatureConfig `json:"liveContainerCollection,omitempty"`
	// ProcessDiscovery configuration.
	ProcessDiscovery *ProcessDiscoveryFeatureConfig `json:"processDiscovery,omitempty"`
	// OOMKill configuration.
	OOMKill *OOMKillFeatureConfig `json:"oomKill,omitempty"`
	// TCPQueueLength configuration.
	TCPQueueLength *TCPQueueLengthFeatureConfig `json:"tcpQueueLength,omitempty"`
	// EBPFCheck configuration.
	EBPFCheck *EBPFCheckFeatureConfig `json:"ebpfCheck,omitempty"`
	// APM (Application Performance Monitoring) configuration.
	APM *APMFeatureConfig `json:"apm,omitempty"`
	// ASM (Application Security Management) configuration.
	ASM *ASMFeatureConfig `json:"asm,omitempty"`
	// Appsec configuration.
	// +optional
	Appsec *AppsecFeatureConfig `json:"appsec,omitempty"`
	// CSPM (Cloud Security Posture Management) configuration.
	CSPM *CSPMFeatureConfig `json:"cspm,omitempty"`
	// CWS (Cloud Workload Security) configuration.
	CWS *CWSFeatureConfig `json:"cws,omitempty"`
	// NPM (Network Performance Monitoring) configuration.
	NPM *NPMFeatureConfig `json:"npm,omitempty"`
	// USM (Universal Service Monitoring) configuration.
	USM *USMFeatureConfig `json:"usm,omitempty"`
	// DynamicInstrumentation configuration.
	DynamicInstrumentation *DynamicInstrumentationFeatureConfig `json:"dynamicInstrumentation,omitempty"`
	// Dogstatsd configuration.
	Dogstatsd *DogstatsdFeatureConfig `json:"dogstatsd,omitempty"`
	// OTLP ingest configuration
	// +doc-gen:link=https://docs.datadoghq.com/opentelemetry/setup/otlp_ingest_in_the_agent/?tab=kubernetesoperator
	OTLP *OTLPFeatureConfig `json:"otlp,omitempty"`
	// Remote Configuration configuration.
	RemoteConfiguration *RemoteConfigurationFeatureConfig `json:"remoteConfiguration,omitempty"`
	// PrivateActionRunner configuration for the Node Agent and Cluster Agent.
	// +optional
	PrivateActionRunner *PrivateActionRunnerFeatureConfig `json:"privateActionRunner,omitempty"`
	// SBOM collection configuration.
	SBOM *SBOMFeatureConfig `json:"sbom,omitempty"`
	// ServiceDiscovery
	ServiceDiscovery *ServiceDiscoveryFeatureConfig `json:"serviceDiscovery,omitempty"`
	// GPU monitoring
	GPU *GPUFeatureConfig `json:"gpu,omitempty"`
	// HostProfiler configuration.
	// +optional
	HostProfiler *HostProfilerFeatureConfig `json:"hostProfiler,omitempty"`
	// DataPlane configuration for the Agent Data Plane.
	// Agent Data Plane is a high-performance sidecar that handles data ingestion.
	// +optional
	DataPlane *DataPlaneFeatureConfig `json:"dataPlane,omitempty"`

	// Autodiscovery contains options related to the Agent Autodiscovery.
	// +optional
	Autodiscovery *AutodiscoveryConfig `json:"autodiscovery,omitempty"`

	// Cluster-level features

	// EventCollection configuration.
	EventCollection *EventCollectionFeatureConfig `json:"eventCollection,omitempty"`
	// OrchestratorExplorer check configuration.
	OrchestratorExplorer *OrchestratorExplorerFeatureConfig `json:"orchestratorExplorer,omitempty"`
	// KubeStateMetricsCore check configuration.
	KubeStateMetricsCore *KubeStateMetricsCoreFeatureConfig `json:"kubeStateMetricsCore,omitempty"`
	// AdmissionController configuration.
	AdmissionController *AdmissionControllerFeatureConfig `json:"admissionController,omitempty"`
	// ExternalMetricsServer configuration.
	// +doc-gen:link=https://github.com/DataDog/datadog-operator/blob/main/docs/configuration.v2alpha1.md
	ExternalMetricsServer *ExternalMetricsServerFeatureConfig `json:"externalMetricsServer,omitempty"`
	// Autoscaling configuration.
	Autoscaling *AutoscalingFeatureConfig `json:"autoscaling,omitempty"`
	// ClusterChecks configuration.
	ClusterChecks *ClusterChecksFeatureConfig `json:"clusterChecks,omitempty"`
	// PrometheusScrape configuration.
	PrometheusScrape *PrometheusScrapeFeatureConfig `json:"prometheusScrape,omitempty"`
	// HelmCheck configuration.
	HelmCheck *HelmCheckFeatureConfig `json:"helmCheck,omitempty"`
	// ControlPlaneMonitoring configuration.
	ControlPlaneMonitoring *ControlPlaneMonitoringFeatureConfig `json:"controlPlaneMonitoring,omitempty"`
	// KubernetesActions configuration.
	KubernetesActions *KubernetesActionsFeatureConfig `json:"kubernetesActions,omitempty"`
}

// PrivateActionRunnerFeatureConfig contains Private Action Runner configuration.
// When present, this block replaces the legacy enable and configdata annotations.
// Advanced settings use override.nodeAgent.customConfigurations["datadog.yaml"] and
// override.clusterAgent.customConfigurations["datadog-cluster.yaml"].
// Split mode and host systemd access remain configured through annotations.
// +k8s:openapi-gen=true
type PrivateActionRunnerFeatureConfig struct {
	// Enabled enables Private Action Runner on both the Node Agent and Cluster Agent,
	// with self-enrollment by default. Per-component Enabled takes precedence.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// ActionsAllowlist contains additional action patterns allowed on both agents.
	// Per-component ActionsAllowlist replaces this list when set, including an empty list.
	// Typed allowlists take precedence over private_action_runner.actions_allowlist in customConfigurations.
	// Built-in actions remain controlled by private_action_runner.default_actions_enabled.
	// +optional
	ActionsAllowlist *[]string `json:"actionsAllowlist,omitempty"`

	// KubernetesRemediationsEnabled enables the built-in Kubernetes remediation actions
	// and their RBAC permissions on the Cluster Agent Private Action Runner.
	// Also enables Kubernetes Actions unless features.kubernetesActions.enabled is explicitly false.
	// Default: false
	// +optional
	KubernetesRemediationsEnabled *bool `json:"kubernetesRemediationsEnabled,omitempty"`

	// NodeAgent configures Private Action Runner on the Node Agent.
	// Omitted settings inherit the shared feature settings.
	// +optional
	NodeAgent *PrivateActionRunnerComponentConfig `json:"nodeAgent,omitempty"`

	// ClusterAgent configures Private Action Runner on the Cluster Agent.
	// Omitted settings inherit the shared feature settings.
	// +optional
	ClusterAgent *PrivateActionRunnerComponentConfig `json:"clusterAgent,omitempty"`
}

// PrivateActionRunnerComponentConfig configures Private Action Runner for one component.
// Advanced settings use the component's customConfigurations without changing their file-mount semantics.
// +k8s:openapi-gen=true
type PrivateActionRunnerComponentConfig struct {
	// Enabled overrides the shared Private Action Runner enablement for this component.
	// Takes precedence over private_action_runner.enabled in customConfigurations.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// ActionsAllowlist replaces the shared additional action patterns for this component.
	// An explicit empty list clears inherited additional action patterns.
	// Takes precedence over private_action_runner.actions_allowlist in customConfigurations.
	// +optional
	ActionsAllowlist *[]string `json:"actionsAllowlist,omitempty"`
}

// KubernetesActionsFeatureConfig allows configuration of the Kubernetes Actions feature.
// When enabled, the Cluster Agent is granted RBAC to perform remediation actions
// (deleting pods, restarting deployments) driven by the Datadog Kubernetes Actions product.
// +k8s:openapi-gen=true
type KubernetesActionsFeatureConfig struct {
	// Enabled enables the Kubernetes Actions feature on the Cluster Agent.
	// Requires Cluster Agent 7.84.0 or greater.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Communication selects the channels the Cluster Agent uses to receive Kubernetes actions.
	// At least one channel must be enabled; both can be enabled at the same time.
	// +optional
	Communication *KubernetesActionsCommunicationConfig `json:"communication,omitempty"`
}

// KubernetesActionsCommunicationConfig selects the channels used to deliver Kubernetes actions to the Cluster Agent.
// +k8s:openapi-gen=true
type KubernetesActionsCommunicationConfig struct {
	// RemoteConfiguration configures delivery of Kubernetes actions through Remote Configuration.
	// +optional
	RemoteConfiguration *KubernetesActionsRemoteConfigurationConfig `json:"remoteConfiguration,omitempty"`

	// PrivateActionRunner configures delivery of Kubernetes actions through the Cluster Agent Private Action Runner.
	// +optional
	PrivateActionRunner *KubernetesActionsPrivateActionRunnerConfig `json:"privateActionRunner,omitempty"`
}

// KubernetesActionsRemoteConfigurationConfig configures delivery of Kubernetes actions through Remote Configuration.
// +k8s:openapi-gen=true
type KubernetesActionsRemoteConfigurationConfig struct {
	// Enabled enables delivery of Kubernetes actions through Remote Configuration.
	// Disabling it requires Cluster Agent 7.86.0 or greater (older versions always use Remote Configuration).
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// KubernetesActionsPrivateActionRunnerConfig configures delivery of Kubernetes actions through the Cluster Agent
// Private Action Runner.
// +k8s:openapi-gen=true
type KubernetesActionsPrivateActionRunnerConfig struct {
	// Enabled enables delivery of Kubernetes actions through the Cluster Agent Private Action Runner.
	// When enabled, the Cluster Agent Private Action Runner is enabled with self-enrollment, unless it is already
	// configured with spec.features.privateActionRunner or the cluster-agent.datadoghq.com/private-action-runner-* annotations.
	// When disabled on Cluster Agent 7.86.0 or greater, Kubernetes actions
	// are not allowed in the Private Action Runner even if it is enabled for other workflows.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// Configuration structs for each feature in DatadogFeatures. All parameters are optional and have default values when necessary.
// Note: configuration in DatadogAgentSpec.Override takes precedence.

// APMFeatureConfig contains APM (Application Performance Monitoring) configuration.
// APM runs in the Trace Agent.
type APMFeatureConfig struct {
	// Enabled enables Application Performance Monitoring.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// HostPortConfig contains host port configuration.
	// Enabled Default: false
	// Port Default: 8126
	// +optional
	HostPortConfig *HostPortConfig `json:"hostPortConfig,omitempty"`

	// UnixDomainSocketConfig contains socket configuration.
	// See also: https://docs.datadoghq.com/agent/kubernetes/apm/?tab=helm#agent-environment-variables
	// Enabled Default: true
	// Path Default: `/var/run/datadog/apm.socket`
	// +optional
	UnixDomainSocketConfig *UnixDomainSocketConfig `json:"unixDomainSocketConfig,omitempty"`

	// SingleStepInstrumentation allows the agent to inject the Datadog APM libraries into all pods in the cluster.
	// Feature is in beta.
	// See also: https://docs.datadoghq.com/tracing/trace_collection/single-step-apm
	// Enabled Default: false
	// +doc-gen:truncate
	// +optional
	SingleStepInstrumentation *SingleStepInstrumentation `json:"instrumentation,omitempty"`

	// ErrorTrackingStandalone contains the configuration for the Error Tracking standalone feature.
	// Feature is in preview.
	// +optional
	ErrorTrackingStandalone *ErrorTrackingStandalone `json:"errorTrackingStandalone,omitempty"`
}

// AppsecFeatureConfig contains AppSec proxy injector configuration.
type AppsecFeatureConfig struct {
	// Configures the AppSec injector.
	// Setting this block replaces the deprecated `agent.datadoghq.com/appsec.*` annotations
	// entirely: while it is present no annotation is read, so port the whole configuration
	// rather than a single field.
	// +optional
	Injector *AppsecInjectorConfig `json:"injector,omitempty"`
}

// AppsecInjectorConfig contains AppSec proxy injector configuration.
type AppsecInjectorConfig struct {
	// Enables the AppSec injector.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Controls automatic proxy detection.
	// Default: true
	// +optional
	AutoDetect *bool `json:"autoDetect,omitempty"`

	// The items:Enum marker below mirrors allowedProxyValues in
	// internal/controller/datadogagent/feature/appsec/const.go, which is the source of
	// truth for accepted proxy names. Keep the two lists in sync. This note sits outside
	// the field doc comment on purpose, so it stays out of the generated CRD description.

	// Lists proxies for AppSec injection.
	// Default: []
	// +kubebuilder:validation:items:Enum=envoy-gateway;istio;istio-gateway;ingress-nginx;gke-gateway
	// +optional
	Proxies []string `json:"proxies,omitempty"`

	// Selects the AppSec injection mode.
	// When unset, this uses the agent default sidecar.
	// +kubebuilder:validation:Enum=sidecar;external
	// +optional
	Mode *string `json:"mode,omitempty"`

	// Configures the external processor.
	// +optional
	Processor *AppsecInjectorProcessorConfig `json:"processor,omitempty"`

	// Configures the injected sidecar.
	// +optional
	Sidecar *AppsecInjectorSidecarConfig `json:"sidecar,omitempty"`

	// Configures nginx injection.
	// +optional
	Nginx *AppsecInjectorNginxConfig `json:"nginx,omitempty"`

	// Configures GKE Gateway injection.
	// +optional
	GKE *AppsecInjectorGKEConfig `json:"gke,omitempty"`
}

// AppsecInjectorProcessorConfig contains AppSec external processor configuration.
type AppsecInjectorProcessorConfig struct {
	// Sets the processor address.
	// +optional
	Address *string `json:"address,omitempty"`

	// Sets the processor port.
	// Default: 443
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=65535
	// +optional
	Port *int32 `json:"port,omitempty"`

	// Configures the processor Service.
	// +optional
	Service *AppsecInjectorProcessorServiceConfig `json:"service,omitempty"`
}

// AppsecInjectorProcessorServiceConfig contains AppSec external processor Service configuration.
type AppsecInjectorProcessorServiceConfig struct {
	// Sets the processor Service name.
	// +optional
	Name *string `json:"name,omitempty"`

	// Sets the processor Service namespace.
	// This is ignored for gke-gateway because the callout Service is resolved in each Gateway's own namespace; deploy the Service in every AppSec-enabled Gateway namespace.
	// +optional
	Namespace *string `json:"namespace,omitempty"`
}

// AppsecInjectorSidecarConfig contains AppSec injector sidecar configuration.
type AppsecInjectorSidecarConfig struct {
	// Sets the sidecar image.
	// Default: ghcr.io/datadog/dd-trace-go/service-extensions-callout
	// +optional
	Image *string `json:"image,omitempty"`

	// Sets the sidecar image tag.
	// When unset, the tag defaults to a value determined by the cluster-agent image in use.
	// +optional
	ImageTag *string `json:"imageTag,omitempty"`

	// Sets the sidecar port.
	// Default: 8080
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	Port *int32 `json:"port,omitempty"`

	// Sets the sidecar health port.
	// Default: 8081
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	HealthPort *int32 `json:"healthPort,omitempty"`

	// Sets the sidecar body parsing size limit.
	// Default: 0
	// +kubebuilder:validation:Minimum=0
	// +optional
	BodyParsingSizeLimit *int64 `json:"bodyParsingSizeLimit,omitempty"`

	// Configures sidecar resources.
	// Only requests and limits for cpu and memory are honored.
	// +doc-gen:link=https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`
}

// AppsecInjectorNginxConfig contains AppSec nginx injector configuration.
type AppsecInjectorNginxConfig struct {
	// Sets the nginx module mount path.
	// Default: /modules_mount
	// +optional
	ModuleMountPath *string `json:"moduleMountPath,omitempty"`
}

// AppsecInjectorGKEConfig contains AppSec GKE Gateway injector configuration.
type AppsecInjectorGKEConfig struct {
	// Lists GKE GatewayClasses for AppSec injection.
	// Configuration is create-only with no drift reconciliation, so deleting a GCPTrafficExtension while its Gateway still exists does not recreate it.
	// The extension has no ownerReferences; if the cluster-agent is down or not leader when the Gateway is deleted, it can be orphaned.
	// After disabling AppSec, teardown can take about 5-7 minutes and traffic remains inspected or blocked during that period.
	// A pre-existing GCPTrafficExtension without the app.kubernetes.io/managed-by: datadog-cluster-agent label is left alone.
	// A Gateway labeled appsec.datadoghq.com/enabled=false is skipped.
	// GKE injection requires cluster-agent version 7.82.0 or later.
	// The `mode: external` setting is required only when `gke-gateway` is explicitly listed in `proxies`; a `gatewayClasses`-only configuration relying on agent-side autoDetect remains valid in any mode.
	// +optional
	GatewayClasses []string `json:"gatewayClasses,omitempty"`
}

// ErrorTrackingStandalone contains the configuration for the Error Tracking standalone feature.
// +k8s:openapi-gen=true
type ErrorTrackingStandalone struct {
	// Enables Error Tracking for backend services.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// InjectionModeType represents the injection mode for APM libraries.
// +kubebuilder:validation:Enum=auto;init_container;csi;image_volume
type InjectionModeType string

const (
	// InjectionModeAuto lets the Cluster Agent decide the best injection method.
	InjectionModeAuto InjectionModeType = "auto"
	// InjectionModeInitContainer uses init containers for library injection.
	InjectionModeInitContainer InjectionModeType = "init_container"
	// InjectionModeCSI uses CSI driver for library injection (requires Cluster Agent 7.76.0+ and Datadog CSI Driver 1.2.0+).
	InjectionModeCSI InjectionModeType = "csi"
	// InjectionModeImageVolume uses image volumes for library injection (experimental, requires Cluster Agent 7.77.0+).
	InjectionModeImageVolume InjectionModeType = "image_volume"
)

// SingleStepInstrumentation contains the config for the namespaces to target and the library to inject.
type SingleStepInstrumentation struct {
	// Enabled enables injecting the Datadog APM libraries into all pods in the cluster.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// OnDemand keeps the SSI admission webhook available for runtime workload
	// selection (annotations and Remote Config) when cluster-wide
	// instrumentation is disabled.
	// Default: true
	// +optional
	OnDemand *bool `json:"onDemand,omitempty"`

	// EnabledNamespaces enables injecting the Datadog APM libraries into pods in specific namespaces.
	// +optional
	// +listType=set
	EnabledNamespaces []string `json:"enabledNamespaces,omitempty"`

	// DisabledNamespaces disables injecting the Datadog APM libraries into pods in specific namespaces.
	// +optional
	// +listType=set
	DisabledNamespaces []string `json:"disabledNamespaces,omitempty"`

	// LibVersions configures injection of specific tracing library versions with Single Step Instrumentation.
	// <Library>: <Version>
	// ex: "java": "v1.18.0"
	// +optional
	LibVersions map[string]string `json:"libVersions,omitempty"`

	// LanguageDetection detects languages and adds them as annotations on Deployments, but does not use these languages for injecting libraries to workload pods.
	// (Requires Agent 7.52.0+ and Cluster Agent 7.52.0+)
	// +optional
	LanguageDetection *LanguageDetectionConfig `json:"languageDetection,omitempty"`

	// Injector configures the APM Injector.
	// +optional
	Injector *InjectorConfig `json:"injector,omitempty"`

	// InjectionMode is the injection mode to use for libraries injection.
	// Valid values are: "auto", "init_container", "csi" (requires Cluster Agent 7.76.0+ and Datadog CSI Driver 1.2.0+), "image_volume" (experimental, requires Cluster Agent 7.77.0+).
	// Empty by default so the Cluster Agent can apply its own defaults.
	// +optional
	InjectionMode InjectionModeType `json:"injectionMode,omitempty"`

	// Targets is a list of targets to apply the auto instrumentation to. The first target that matches the pod will be
	// used. If no target matches, the auto instrumentation will not be applied.
	// (Requires Cluster Agent 7.64.0+)
	// +optional
	Targets []SSITarget `json:"targets,omitempty"`
}

// SSITarget is a rule to apply the auto instrumentation to a specific workload using the pod and namespace selectors.
type SSITarget struct {
	// Name is the name of the target. It will be appended to the pod annotations to identify the target that was used.
	// +optional
	Name string `json:"name,omitempty"`
	// PodSelector is the pod selector to match the pods to apply the auto instrumentation to. It will be used in
	// conjunction with the NamespaceSelector to match the pods.
	// +optional
	PodSelector *metav1.LabelSelector `json:"podSelector,omitempty"`
	// NamespaceSelector is the namespace selector to match the namespaces to apply the auto instrumentation to. It will
	// be used in conjunction with the Selector to match the pods.
	// +optional
	NamespaceSelector *NamespaceSelector `json:"namespaceSelector,omitempty"`
	// TracerVersions is a map of tracer versions to inject for workloads that match the target. The key is the tracer
	// name and the value is the version to inject.
	// +optional
	TracerVersions map[string]string `json:"ddTraceVersions,omitempty"`
	// TracerConfigs is a list of configuration options to use for the installed tracers. These options will be added
	// as environment variables in addition to the injected tracer.
	// +optional
	// +listType=map
	// +listMapKey=name
	TracerConfigs []corev1.EnvVar `json:"ddTraceConfigs,omitempty"`
}

// NamespaceSelector is a struct to store the configuration for the namespace selector. It can be used to match the
// namespaces to apply the auto instrumentation to.
type NamespaceSelector struct {
	// MatchNames is a list of namespace names to match. If empty, all namespaces are matched.
	// +optional
	MatchNames []string `json:"matchNames,omitempty"`
	// MatchLabels is a map of key-value pairs to match the labels of the namespace. The labels and expressions are
	// ANDed. This cannot be used with MatchNames.
	// +optional
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
	// MatchExpressions is a list of label selector requirements to match the labels of the namespace. The labels and
	// expressions are ANDed. This cannot be used with MatchNames.
	// +optional
	MatchExpressions []metav1.LabelSelectorRequirement `json:"matchExpressions,omitempty"`
}

// LanguageDetectionConfig contains the config for Language Detection.
type LanguageDetectionConfig struct {
	// Enabled enables Language Detection to automatically detect languages of user workloads (beta).
	// Requires SingleStepInstrumentation.Enabled to be true.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// CSIConfig contains the config for Datadog CSI driver.
type CSIConfig struct {
	// Enables the usage of CSI driver in Datadog Agent. When the operator is started with
	// `--datadogCSIDriverEnabled=true`, it will also install the driver by creating a
	// DatadogCSIDriver custom resource, unless a cluster-scoped `k8s.csi.datadoghq.com`
	// CSIDriver is already present, in which case it defers to the existing installation
	// (e.g. from the Datadog CSI driver Helm chart).
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// AutoManage controls whether the operator automatically manages the DatadogCSIDriver
	// custom resource on behalf of this DatadogAgent. Set to false to hand ownership over to a
	// DatadogCSIDriver CR that you maintain yourself (useful for migrations where you need
	// customizations not exposed on the DatadogAgent spec). When toggled from true to false,
	// the operator cleans up the DDA-owned DatadogCSIDriver CR; you are then responsible for
	// providing a replacement so CSI continues to work.
	// Default: true
	// +optional
	AutoManage *bool `json:"autoManage,omitempty"`

	// APM configures APM/Single Step Instrumentation settings for the managed CSI driver.
	// +optional
	APM *CSIAPMConfig `json:"apm,omitempty"`

	// Image overrides the container image configuration of the managed CSI driver container.
	// Propagated to the managed DatadogCSIDriver as spec.csiDriverImage. The registry defaults
	// to `global.registry`. It does not apply to the csi-node-driver-registrar sidecar.
	// When `global.csi.apm.pullSecrets` is empty, the pull secrets set here are also used to
	// authenticate APM library downloads.
	// +optional
	Image *CSIImageConfig `json:"image,omitempty"`

	// Tolerations configure the CSI driver DaemonSet pod tolerations.
	// +optional
	// +listType=atomic
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// NodeSelector is a map of key-value pairs for CSI driver DaemonSet pod node selection.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// NodeAffinity specifies node affinity scheduling rules for CSI driver DaemonSet pods.
	// +optional
	NodeAffinity *corev1.NodeAffinity `json:"nodeAffinity,omitempty"`
}

// CSIImageConfig defines the image configuration of the CSI driver container. It deliberately
// does not reuse AgentImageConfig, whose `jmxEnabled` only applies to the Agent image: there is
// no `csi-driver:<tag>-jmx`.
// +k8s:openapi-gen=true
// +kubebuilder:object:generate=true
type CSIImageConfig struct {
	// Defines the CSI driver image name. You can provide this as:
	// * `<NAME>` - The registry is derived from `global.registry` and the tag from `tag`.
	// * `<NAME>:<TAG>` - The registry is derived from `global.registry`. `tag` is ignored.
	// * `<REGISTRY>/<NAME>:<TAG>` - Used as-is; `global.registry` and `tag` are ignored.
	// +optional
	Name string `json:"name,omitempty"`

	// Define the image tag to use.
	// To be used if the `Name` field does not correspond to a full image string.
	// +optional
	Tag string `json:"tag,omitempty"`

	// The Kubernetes pull policy:
	// Use `Always`, `Never`, or `IfNotPresent`.
	// +optional
	PullPolicy *corev1.PullPolicy `json:"pullPolicy,omitempty"`

	// It is possible to specify Docker registry credentials.
	// See https://kubernetes.io/docs/concepts/containers/images/#specifying-imagepullsecrets-on-a-pod
	// +optional
	// +listType=atomic
	PullSecrets []corev1.LocalObjectReference `json:"pullSecrets,omitempty"`
}

// CSIAPMConfig configures APM/SSI-related settings for the CSI driver managed by the Operator.
// +k8s:openapi-gen=true
type CSIAPMConfig struct {
	// PullSecrets are kubernetes.io/dockerconfigjson Secrets used to download APM
	// libraries from private registries. Propagated to the managed DatadogCSIDriver as
	// spec.apm.pullSecrets. Restart the CSI DaemonSet after rotating these Secrets.
	// +optional
	// +listType=atomic
	PullSecrets []corev1.LocalObjectReference `json:"pullSecrets,omitempty"`
}

// InjectorConfig contains the configuration for the APM Injector.
type InjectorConfig struct {
	// Set the image tag to use for the APM Injector.
	// (Requires Cluster Agent 7.57.0+)
	// +optional
	ImageTag string `json:"imageTag,omitempty"`
}

// ASMFeatureConfig contains Application Security Management (ASM) configuration.
// Note that this will only affect pods where the Datadog client libraries are installed or APM Single Step Instrumentation is enabled.
type ASMFeatureConfig struct {
	// Threats configures ASM App & API Protection.
	// Enabled Default: false
	// +optional
	Threats *ASMThreatsConfig `json:"threats,omitempty"`

	// SCA configures Software Composition Analysis.
	// Enabled Default: false
	// +optional
	SCA *ASMSCAConfig `json:"sca,omitempty"`

	// IAST configures Interactive Application Security Testing.
	// Enabled Default: false
	// +optional
	IAST *ASMIASTConfig `json:"iast,omitempty"`
}

type ASMThreatsConfig struct {
	// Enabled enables ASM App & API Protection.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

type ASMSCAConfig struct {
	// Enabled enables Software Composition Analysis (SCA).
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

type ASMIASTConfig struct {
	// Enabled enables Interactive Application Security Testing (IAST).
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// LogCollectionFeatureConfig contains Logs configuration.
// Logs collection is run in the Agent.
type LogCollectionFeatureConfig struct {
	// Enabled enables Log collection.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// ContainerCollectAll enables Log collection from all containers.
	// Default: false
	// +optional
	ContainerCollectAll *bool `json:"containerCollectAll,omitempty"`

	// ContainerCollectUsingFiles enables log collection from files in `/var/log/pods instead` of using the container runtime API.
	// Collecting logs from files is usually the most efficient way of collecting logs.
	// See also: https://docs.datadoghq.com/agent/basic_agent_usage/kubernetes/#log-collection-setup
	// Default: true
	// +optional
	ContainerCollectUsingFiles *bool `json:"containerCollectUsingFiles,omitempty"`

	// ContainerLogsPath allows log collection from the container log path.
	// Set to a different path if you are not using the Docker runtime.
	// See also: https://docs.datadoghq.com/agent/kubernetes/daemonset_setup/?tab=k8sfile#create-manifest
	// Default: `/var/lib/docker/containers`
	// +optional
	ContainerLogsPath *string `json:"containerLogsPath,omitempty"`

	// PodLogsPath allows log collection from a pod log path.
	// Default: `/var/log/pods`
	// +optional
	PodLogsPath *string `json:"podLogsPath,omitempty"`

	// ContainerSymlinksPath allows log collection to use symbolic links in this directory to validate container ID -> pod.
	// Default: `/var/log/containers`
	// +optional
	ContainerSymlinksPath *string `json:"containerSymlinksPath,omitempty"`

	// TempStoragePath (always mounted from the host) is used by the Agent to store information about processed log files.
	// If the Agent is restarted, it starts tailing the log files immediately.
	// Default: `/var/lib/datadog-agent/logs`
	// +optional
	TempStoragePath *string `json:"tempStoragePath,omitempty"`

	// OpenFilesLimit sets the maximum number of log files that the Datadog Agent tails.
	// Increasing this limit can increase resource consumption of the Agent.
	// See also: https://docs.datadoghq.com/agent/basic_agent_usage/kubernetes/#log-collection-setup
	// Default: 100
	// +optional
	OpenFilesLimit *int32 `json:"openFilesLimit,omitempty"`

	// AutoMultiLineDetection allows the Agent to detect and aggregate common multi-line logs automatically.
	// See also: https://docs.datadoghq.com/agent/logs/auto_multiline_detection/
	// +optional
	AutoMultiLineDetection *bool `json:"autoMultiLineDetection,omitempty"`
}

// LiveProcessCollectionFeatureConfig contains Process Collection configuration.
// Process Collection is run in the Process Agent.
type LiveProcessCollectionFeatureConfig struct {
	// Enabled enables Process monitoring.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// ScrubProcessArguments enables scrubbing of sensitive data in process command-lines (passwords, tokens, etc. ).
	// Default: true
	// +optional
	ScrubProcessArguments *bool `json:"scrubProcessArguments,omitempty"`

	// StripProcessArguments enables stripping of all process arguments.
	// Default: false
	// +optional
	StripProcessArguments *bool `json:"stripProcessArguments,omitempty"`
}

// LiveContainerCollectionFeatureConfig contains Container Collection configuration.
// Container Collection is run in the Process Agent.
type LiveContainerCollectionFeatureConfig struct {
	// Enables container collection for the Live Container View.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// ProcessDiscoveryFeatureConfig contains the configuration for the process discovery check
// ProcessDiscovery is run in the ProcessAgent
type ProcessDiscoveryFeatureConfig struct {
	// Enabled enables the Process Discovery check in the Agent.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// OOMKillFeatureConfig configures the OOM Kill monitoring feature.
type OOMKillFeatureConfig struct {
	// Enables the OOMKill eBPF-based check.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// TCPQueueLengthFeatureConfig configures the TCP queue length monitoring feature.
type TCPQueueLengthFeatureConfig struct {
	// Enables the TCP queue length eBPF-based check.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// EBPFCheckFeatureConfig configures the eBPF check feature.
type EBPFCheckFeatureConfig struct {
	// Enables the eBPF check.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// CSPMFeatureConfig contains CSPM (Cloud Security Posture Management) configuration.
// CSPM runs in the Security Agent and Cluster Agent.
type CSPMFeatureConfig struct {
	// Enabled enables Cloud Security Posture Management, including Docker and Kubernetes benchmarks.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// CheckInterval defines the check interval.
	// +optional
	CheckInterval *metav1.Duration `json:"checkInterval,omitempty"`

	// CustomBenchmarks contains CSPM benchmarks.
	// The content of the ConfigMap will be merged with the benchmarks bundled with the agent.
	// Any benchmarks with the same name as those existing in the agent will take precedence.
	// +doc-gen:truncate
	// +optional
	CustomBenchmarks *CustomConfig `json:"customBenchmarks,omitempty"`

	// HostBenchmarks contains configuration for host benchmarks.
	// +optional
	HostBenchmarks *CSPMHostBenchmarksConfig `json:"hostBenchmarks,omitempty"`

	// DatabaseBenchmarks contains configuration for database benchmarks.
	// +optional
	DatabaseBenchmarks *CSPMDatabaseBenchmarksConfig `json:"databaseBenchmarks,omitempty"`

	// RunInSystemProbe configures CSPM to run the compliance checks in the system-probe and send
	// payloads directly, without using the security-agent.
	// Requires Agent 7.77.0 or above; on older Agents this defaults to false.
	// Default: true
	// +optional
	RunInSystemProbe *bool `json:"runInSystemProbe,omitempty"`
}

// CSPMHostBenchmarksConfig contains configuration for host benchmarks.
// +k8s:openapi-gen=true
type CSPMHostBenchmarksConfig struct {
	// Enabled enables Linux host benchmarks. Requires `features.cspm.enabled` to be set to `true`.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// CSPMDatabaseBenchmarksConfig contains configuration for database benchmarks.
// +k8s:openapi-gen=true
type CSPMDatabaseBenchmarksConfig struct {
	// Enabled enables database benchmarks. Requires `features.cspm.enabled` to be set to `true`.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// CWSFeatureConfig contains CWS (Cloud Workload Security) configuration.
// CWS runs in the System Probe, which also sends the events unless
// DirectSendFromSystemProbe is disabled, in which case the Security Agent sends them.
type CWSFeatureConfig struct {
	// Enabled enables Cloud Workload Security.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// SyscallMonitorEnabled enables Syscall Monitoring (recommended for troubleshooting only).
	// Default: false
	// +optional
	SyscallMonitorEnabled *bool `json:"syscallMonitorEnabled,omitempty"`

	// DirectSendFromSystemProbe configures CWS to send payloads directly from the system-probe, without using the security-agent.
	// Requires Agent 7.63.0 or above; on older Agents this defaults to false.
	// Default: true
	// +optional
	DirectSendFromSystemProbe *bool `json:"directSendFromSystemProbe,omitempty"`

	Enforcement         *CWSEnforcementConfig         `json:"enforcement,omitempty"`
	Network             *CWSNetworkConfig             `json:"network,omitempty"`
	SecurityProfiles    *CWSSecurityProfilesConfig    `json:"securityProfiles,omitempty"`
	RemoteConfiguration *CWSRemoteConfigurationConfig `json:"remoteConfiguration,omitempty"`

	// CustomPolicies contains security policies.
	// The content of the ConfigMap will be merged with the policies bundled with the agent.
	// Any policies with the same name as those existing in the agent will take precedence.
	// +optional
	CustomPolicies *CustomConfig `json:"customPolicies,omitempty"`
}

type CWSEnforcementConfig struct {
	// Enabled enables Enforcement for Cloud Workload Security.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

type CWSNetworkConfig struct {
	// Enabled enables Cloud Workload Security Network detections.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

type CWSSecurityProfilesConfig struct {
	// Enabled enables Security Profiles collection for Cloud Workload Security.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

type CWSRemoteConfigurationConfig struct {
	// Enabled enables Remote Configuration for Cloud Workload Security.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// RemoteConfigurationFeatureConfig contains RC (Remote Configuration) configuration.
// RC runs in the Agent.
type RemoteConfigurationFeatureConfig struct {
	// Enable this option to activate Remote Configuration.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// SBOMFeatureConfig contains SBOM (Software Bill of Materials) collection configuration.
// SBOM runs in the Agent.
type SBOMFeatureConfig struct {
	// Enable this option to activate SBOM collection.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	ContainerImage *SBOMContainerImageConfig `json:"containerImage,omitempty"`
	Host           *SBOMHostConfig           `json:"host,omitempty"`
	Enrichment     *SBOMEnrichmentConfig     `json:"enrichment,omitempty"`
}

// SBOMHostConfig contains configuration for host SBOM collection.
type SBOMHostConfig struct {
	// Enable this option to activate SBOM collection.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Analyzers to use for SBOM collection.
	// +optional
	// +listType=set
	Analyzers []string `json:"analyzers,omitempty"`
}

// SBOMContainerImageConfig contains configuration for container image SBOM collection.
type SBOMContainerImageConfig struct {
	// Enable this option to activate SBOM collection.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Analyzers to use for SBOM collection.
	// +optional
	// +listType=set
	Analyzers []string `json:"analyzers,omitempty"`

	// Enable this option to mount the container runtime storage in the Agent
	// container and grant it the `SYS_ADMIN` capability. Agent versions earlier
	// than 7.87 need both to scan containerd images when the runtime discards
	// their compressed layers. For Agent 7.87 and later, the Operator mounts the
	// storage by default for in-place scans. Agent 7.87 and later use
	// `SYS_ADMIN` to find directories that a later image layer replaced in
	// containerd images.
	// Default: false
	// +optional
	UncompressedLayersSupport bool `json:"uncompressedLayersSupport,omitempty"`

	// Enable this option to scan container images in place from the container
	// runtime storage, without the `SYS_ADMIN` capability that
	// `uncompressedLayersSupport` grants. Agent 7.87 and later scan in place by
	// default, so for those versions, this option only removes `SYS_ADMIN`.
	// For Agent 7.87 and later, SBOMs of containerd images scanned without
	// `SYS_ADMIN` can include packages from directories that a later image
	// layer replaced.
	// Default: false
	// +optional
	OverlayFSDirectScan bool `json:"overlayFSDirectScan,omitempty"`
}

// SBOMEnrichmentConfig contains SBOM enrichment configuration.
type SBOMEnrichmentConfig struct {
	// Usage contains configuration for the "package in use" enrichment.
	// +optional
	Usage *SBOMEnrichmentUsageConfig `json:"usage,omitempty"`
}

// SBOMEnrichmentUsageConfig contains configuration for the "package in use" SBOM enrichment.
type SBOMEnrichmentUsageConfig struct {
	// Enable this option to activate SBOM enrichment with runtime "package in use" detection.
	// Requires system-probe for eBPF-based file access tracking.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// NPMFeatureConfig contains NPM (Network Performance Monitoring) feature configuration.
// Network Performance Monitoring runs in the System Probe and Process Agent.
type NPMFeatureConfig struct {
	// Enabled enables Network Performance Monitoring.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// EnableConntrack enables the system-probe agent to connect to the netlink/conntrack subsystem to add NAT information to connection data.
	// See also: http://conntrack-tools.netfilter.org/
	// Default: false
	// +optional
	EnableConntrack *bool `json:"enableConntrack,omitempty"`

	// CollectDNSStats enables DNS stat collection.
	// Default: false
	// +optional
	CollectDNSStats *bool `json:"collectDNSStats,omitempty"`
}

// USMFeatureConfig contains USM (Universal Service Monitoring) feature configuration.
// Universal Service Monitoring runs in the Process Agent and System Probe.
type USMFeatureConfig struct {
	// Enabled enables Universal Service Monitoring.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// DynamicInstrumentationFeatureConfig configures the Dynamic Instrumentation system probe module.
type DynamicInstrumentationFeatureConfig struct {
	// Enabled enables the Dynamic Instrumentation system probe module.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// ServiceDiscoveryFeatureConfig configures the service discovery check feature.
type ServiceDiscoveryFeatureConfig struct {
	// Enables the service discovery check.
	// Default: true when omitted and the node Agent image is >= 7.78.0. Otherwise false.
	// If the image version cannot be determined, it is treated as latest.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// GPUFeatureConfig contains the GPU monitoring configuration.
type GPUFeatureConfig struct {
	// Enabled enables GPU monitoring core check.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// PrivilegedMode enables GPU Probe module in System Probe. The module's eBPF
	// probes are disabled; privileged mode is retained for cgroup permission patching.
	// To re-enable the eBPF probes, set DD_GPU_MONITORING_ENABLE_EBPF_PROBES=true on the
	// core agent and system-probe containers via spec.override.nodeAgent.containers.
	// Applies to NVIDIA GPUs only.
	// Default: false
	// +optional
	PrivilegedMode *bool `json:"privilegedMode,omitempty"`

	// PodRuntimeClassName specifies the runtime class name required for the GPU monitoring feature.
	// If the value is an empty string, the runtime class is not set.
	// Default: nvidia, or unset when vendor is amd
	// +optional
	PodRuntimeClassName *string `json:"requiredRuntimeClassName,omitempty"`

	// PatchCgroupPermissions enables the patch of cgroup permissions for GPU monitoring, in case
	// the container runtime is not properly configured and the Agent containers lose access to GPU devices.
	// Default: false
	// +optional
	PatchCgroupPermissions *bool `json:"patchCgroupPermissions,omitempty"`

	// Vendor selects the GPU vendor on the nodes: `nvidia` (default) or `amd`. With `amd`, the Operator skips NVIDIA-specific settings,
	// sets no RuntimeClass by default, and enables the AMD GPU check on Agent 7.86.0 and later. Ignored on GKE Autopilot.
	// +optional
	Vendor *GPUVendor `json:"vendor,omitempty"`

	// DriverEvents configures the collection of GPU driver events (such as NVIDIA XIDs and NVLink faults) from the kernel log.
	// Requires privilegedMode, as the events are read by System Probe. Ignored on GKE Autopilot.
	// +optional
	DriverEvents *GPUDriverEventsConfig `json:"driverEvents,omitempty"`
}

// GPUDriverEventsConfig contains the configuration of the GPU driver events collection.
// +k8s:openapi-gen=true
type GPUDriverEventsConfig struct {
	// Enabled enables the collection of GPU driver events from the kernel log. System Probe reads them from
	// the host's /dev/kmsg, which is mounted read-only, and gets the SYSLOG capability, needed to read the kernel log on
	// hosts with kernel.dmesg_restrict=1. Requires privilegedMode and Agent 7.85.0 or later. Ignored on
	// GKE Autopilot.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// GPUVendor is the vendor of the GPUs on the nodes.
// +kubebuilder:validation:Enum=nvidia;amd
type GPUVendor string

const (
	// GPUVendorNVIDIA is the NVIDIA GPU vendor.
	GPUVendorNVIDIA GPUVendor = "nvidia"
	// GPUVendorAMD is the AMD GPU vendor.
	GPUVendorAMD GPUVendor = "amd"
)

// DataPlaneFeatureConfig contains the Data Plane configuration.
// Data Plane runs as a sidecar container alongside the Core Agent.
// +k8s:openapi-gen=true
type DataPlaneFeatureConfig struct {
	// Enabled enables the Data Plane.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Dogstatsd configures DogStatsD handling by the Data Plane.
	// +optional
	Dogstatsd *DataPlaneDogstatsdConfig `json:"dogstatsd,omitempty"`
}

// DataPlaneDogstatsdConfig configures DogStatsD handling by the Data Plane.
// +k8s:openapi-gen=true
type DataPlaneDogstatsdConfig struct {
	// Enabled configures the Data Plane to handle DogStatsD traffic.
	// When set to false, DogStatsD is handled by the Core Agent instead.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// DogstatsdFeatureConfig contains the Dogstatsd configuration parameters.
// +k8s:openapi-gen=true
type DogstatsdFeatureConfig struct {
	// OriginDetectionEnabled enables origin detection for container tagging.
	// See also: https://docs.datadoghq.com/developers/dogstatsd/unix_socket/#using-origin-detection-for-container-tagging
	// +optional
	OriginDetectionEnabled *bool `json:"originDetectionEnabled,omitempty"`

	// TagCardinality configures tag cardinality for the metrics collected using origin detection (`low`, `orchestrator` or `high`).
	// This setting only applies when OriginDetectionEnabled is true.
	// See also: https://docs.datadoghq.com/getting_started/tagging/assigning_tags/?tab=containerizedenvironments#environment-variables
	// Cardinality default: low
	// +optional
	TagCardinality *string `json:"tagCardinality,omitempty"`

	// HostPortConfig contains host port configuration.
	// Enabled Default: false
	// Port Default: 8125
	// +optional
	HostPortConfig *HostPortConfig `json:"hostPortConfig,omitempty"`

	// UnixDomainSocketConfig contains socket configuration.
	// See also: https://docs.datadoghq.com/agent/kubernetes/apm/?tab=helm#agent-environment-variables
	// Enabled Default: true
	// Path Default: `/var/run/datadog/dsd.socket`
	// +optional
	UnixDomainSocketConfig *UnixDomainSocketConfig `json:"unixDomainSocketConfig,omitempty"`

	// Configure the Dogstasd Mapper Profiles.
	// Can be passed as raw data or via a json encoded string in a config map.
	// See also: https://docs.datadoghq.com/developers/dogstatsd/dogstatsd_mapper/
	// +optional
	MapperProfiles *CustomConfig `json:"mapperProfiles,omitempty"`

	// NonLocalTraffic enables non-local traffic for Dogstatsd.
	// Default: true
	// +optional
	NonLocalTraffic *bool `json:"nonLocalTraffic,omitempty"`
}

// OTLPFeatureConfig contains configuration for OTLP ingest.
// +k8s:openapi-gen=true
type OTLPFeatureConfig struct {
	// Receiver contains configuration for the OTLP ingest receiver.
	Receiver OTLPReceiverConfig `json:"receiver,omitempty"`
}

// OTLPReceiverConfig contains configuration for the OTLP ingest receiver.
// +k8s:openapi-gen=true
type OTLPReceiverConfig struct {
	// Protocols contains configuration for the OTLP ingest receiver protocols.
	Protocols OTLPProtocolsConfig `json:"protocols,omitempty"`
}

// OTLPProtocolsConfig contains configuration for the OTLP ingest receiver protocols.
// +k8s:openapi-gen=true
type OTLPProtocolsConfig struct {
	// GRPC contains configuration for the OTLP ingest OTLP/gRPC receiver.
	// +optional
	GRPC *OTLPGRPCConfig `json:"grpc,omitempty"`

	// HTTP contains configuration for the OTLP ingest OTLP/HTTP receiver.
	// +optional
	HTTP *OTLPHTTPConfig `json:"http,omitempty"`
}

// OTLPGRPCConfig contains configuration for the OTLP ingest OTLP/gRPC receiver.
// +k8s:openapi-gen=true
type OTLPGRPCConfig struct {
	// Enable the OTLP/gRPC endpoint. Host port is enabled by default and can be disabled.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Enable hostPort for OTLP/gRPC
	// Default: true
	// +optional
	HostPortConfig *HostPortConfig `json:"hostPortConfig,omitempty"`

	// Endpoint for OTLP/gRPC.
	// gRPC supports several naming schemes: https://github.com/grpc/grpc/blob/master/doc/naming.md
	// The Datadog Operator supports only 'host:port' (usually `0.0.0.0:port`).
	// Default: `0.0.0.0:4317`.
	// +optional
	Endpoint *string `json:"endpoint,omitempty"`
}

// OTLPHTTPConfig contains configuration for the OTLP ingest OTLP/HTTP receiver.
// +k8s:openapi-gen=true
type OTLPHTTPConfig struct {
	// Enable the OTLP/HTTP endpoint. Host port is enabled by default and can be disabled.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Enable hostPorts for OTLP/HTTP
	// Default: true
	// +optional
	HostPortConfig *HostPortConfig `json:"hostPortConfig,omitempty"`

	// Endpoint for OTLP/HTTP.
	// Default: '0.0.0.0:4318'.
	// +optional
	Endpoint *string `json:"endpoint,omitempty"`
}

// EventCollectionFeatureConfig contains the Event Collection configuration.
// +k8s:openapi-gen=true
type EventCollectionFeatureConfig struct {
	// CollectKubernetesEvents enables Kubernetes event collection.
	// Default: true
	CollectKubernetesEvents *bool `json:"collectKubernetesEvents,omitempty"`

	// UnbundleEvents enables collection of Kubernetes events as individual events.
	// Default: false
	// +optional
	UnbundleEvents *bool `json:"unbundleEvents,omitempty"`

	// CollectedEventTypes defines the list of events to collect when UnbundleEvents is enabled.
	// Default:
	// [
	// {"kind":"Pod","reasons":["Failed","BackOff","Unhealthy","FailedScheduling","FailedMount","FailedAttachVolume"]},
	// {"kind":"Node","reasons":["TerminatingEvictedPod","NodeNotReady","Rebooted","HostPortConflict"]},
	// {"kind":"CronJob","reasons":["SawCompletedJob"]}
	// ]
	// +optional
	// +listType=atomic
	CollectedEventTypes []EventTypes `json:"collectedEventTypes,omitempty"`

	// CollectionMode sets how the Cluster Agent collects Kubernetes events from the API server.
	// `poll` re-opens a watch on every check run. `watch` streams events through a single
	// persistent reflector-backed watch, which avoids dropping events in high-churn clusters.
	// Requires Cluster Agent 7.81.1+.
	// Default: unset (the Cluster Agent's default is `poll`)
	// +optional
	// +kubebuilder:validation:Enum=poll;watch
	CollectionMode *string `json:"collectionMode,omitempty"`
}

// EventTypes defines the kind and reasons of events to collect.
type EventTypes struct {
	// Kind is the kind of event to collect. (ex: Pod, Node, CronJob)
	Kind string `json:"kind"`

	// Reasons is a list of event reasons to collect. (ex: Failed, BackOff, Unhealthy)
	// +listType=atomic
	Reasons []string `json:"reasons"`
}

// OrchestratorExplorerFeatureConfig contains the Orchestrator Explorer check feature configuration.
// The Orchestrator Explorer check runs in the Process and Cluster Agents (or Cluster Check Runners).
// See also: https://docs.datadoghq.com/infrastructure/livecontainers/#kubernetes-resources
// +k8s:openapi-gen=true
type OrchestratorExplorerFeatureConfig struct {
	// Enabled enables the Orchestrator Explorer.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Conf overrides the configuration for the default Orchestrator Explorer check.
	// This must point to a ConfigMap containing a valid cluster check configuration.
	// +optional
	Conf *CustomConfig `json:"conf,omitempty"`

	// ScrubContainers enables scrubbing of sensitive container data (passwords, tokens, etc. ).
	// Default: true
	// +optional
	ScrubContainers *bool `json:"scrubContainers,omitempty"`

	// `CustomResources` defines custom resources for the orchestrator explorer to collect.
	// Each item should follow the convention `group/version/kind`. For example, `datadoghq.com/v1alpha1/datadogmetrics`.
	// +optional
	// +listType=set
	CustomResources []string `json:"customResources,omitempty"`

	// Additional tags to associate with the collected data in the form of `a b c`.
	// This is a Cluster Agent option distinct from DD_TAGS that is used in the Orchestrator Explorer.
	// +optional
	// +listType=set
	ExtraTags []string `json:"extraTags,omitempty"`

	// Override the API endpoint for the Orchestrator Explorer.
	// URL Default: "https://orchestrator.datadoghq.com".
	// +optional
	DDUrl *string `json:"ddUrl,omitempty"`
}

// KubeStateMetricsCoreFeatureConfig contains the Kube State Metrics Core check feature configuration.
// The Kube State Metrics Core check runs in the Cluster Agent (or Cluster Check Runners).
// See also: https://docs.datadoghq.com/integrations/kubernetes_state_core
// +k8s:openapi-gen=true
type KubeStateMetricsCoreFeatureConfig struct {
	// Enabled enables Kube State Metrics Core.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Conf overrides the configuration for the default Kubernetes State Metrics Core check.
	// This must point to a ConfigMap containing a valid cluster check configuration.
	// +doc-gen:truncate
	// +optional
	Conf *CustomConfig `json:"conf,omitempty"`

	// PodCollectionMode controls where the KSM check collects pod metrics.
	//
	// When set to "node_kubelet" the operator splits the kubernetes_state_core
	// check into two: the cluster-side instance keeps every collector except
	// scheduled pods (only unscheduled pods are kept on that side), and a
	// dedicated pods-only instance is deployed on every node agent to read pods
	// locally from its Kubelet via workloadmeta. In the generated agent check
	// YAML this corresponds to the snake_case check options
	// `pod_collection_mode: cluster_unassigned` on the cluster side and
	// `pod_collection_mode: node_kubelet` (with `collectors: [pods]`) on the
	// node side; this CRD field itself is the camelCase `podCollectionMode`
	// per Kubernetes API convention.
	//
	// Useful in large clusters where a single KSM instance is a bottleneck.
	// The cluster-aggregate `.total` metrics
	// (kubernetes_state.{container,initcontainer}.<resource>_{requested,limit}.total)
	// carry a reduced tag set with no host or node, so they cannot be collected
	// correctly by every node agent independently without colliding at
	// ingestion. To avoid this, the operator also enables
	// `cluster_aggregates_enabled` on the cluster-side and node-side instances,
	// which silences those aggregate metrics on both, and schedules a
	// dedicated `cluster_aggregates_only` instance on the cluster-side
	// component to collect them instead.
	// Requires Agent / Cluster Agent 7.82+.
	//
	// When `features.kubeStateMetricsCore.conf` is also set, the operator
	// deploys the node-side check but does NOT modify the user-supplied
	// cluster-side config. To avoid double pod collection in that case, the
	// user's cluster-side instance must either omit `pods` from its
	// `collectors` list OR set the `pod_collection_mode: cluster_unassigned`
	// check option themselves. Omitting `collectors` entirely falls back to
	// upstream KSM defaults, which include `pods`.
	//
	// Default behavior is unchanged when this field is unset.
	// +optional
	PodCollectionMode *KSMPodCollectionMode `json:"podCollectionMode,omitempty"`

	// `CollectCrMetrics` defines custom resources for the kube-state-metrics core check to collect.
	//
	// The datadog agent uses the same logic as upstream `kube-state-metrics`. So is its configuration.
	// The exact structure and existing fields of each item in this list can be found in:
	// https://github.com/kubernetes/kube-state-metrics/blob/main/docs/metrics/extend/customresourcestate-metrics.md
	//
	// +optional
	// +listType=atomic
	CollectCrMetrics []Resource `json:"collectCrMetrics,omitempty"`

	// `ShardingEnabled` splits the `kubernetes_state_core` check into three check instances (pods, nodes, and all other
	// resources), each dispatched as a separate cluster check. (Requires Cluster Agent 7.83.0+) Trade-off: label joins
	// cannot cross shards, so pod metrics lose these six node-derived tags: `kube_region`, `kube_zone`,
	// `container_runtime_version`, `kernel_version`, `kubelet_version`, `os_image`.
	//
	// Default behavior is unchanged when this field is unset.
	// +optional
	ShardingEnabled *bool `json:"shardingEnabled,omitempty"`
}

// KSMPodCollectionMode controls where the kubernetes_state_core check collects pod metrics.
// +kubebuilder:validation:Enum=default;node_kubelet
type KSMPodCollectionMode string

const (
	// KSMPodCollectionModeDefault collects pod metrics centrally from the Kubernetes
	// API server (today's behavior, equivalent to omitting the field).
	KSMPodCollectionModeDefault KSMPodCollectionMode = "default"

	// KSMPodCollectionModeNodeKubelet shifts pod metric collection to every node
	// agent (reading pods locally from its Kubelet) while the cluster-side instance
	// switches to `pod_collection_mode: cluster_unassigned`.
	KSMPodCollectionModeNodeKubelet KSMPodCollectionMode = "node_kubelet"
)

// Resource configures a custom resource for metric generation.
type Resource struct {
	// MetricNamePrefix defines a prefix for all metrics of the resource.
	// If set to "", no prefix will be added.
	// Example: If set to "foo", MetricNamePrefix will be "foo_<metric>".
	// +optional
	MetricNamePrefix *string `json:"metricNamePrefix,omitempty" yaml:"metricNamePrefix,omitempty"`

	// GroupVersionKind of the custom resource to be monitored.
	GroupVersionKind GroupVersionKind `json:"groupVersionKind,omitempty" yaml:"groupVersionKind,omitempty"`

	// Labels are added to all metrics. If the same key is used in a metric, the value from the metric will overwrite the value here.
	Labels `json:",inline" yaml:",inline"`

	// Metrics are the custom resource fields to be collected.
	Metrics []Generator `json:"metrics,omitempty" yaml:"metrics,omitempty"`

	// ResourcePlural sets the plural name of the resource. Defaults to the plural version of the Kind according to flect.Pluralize.
	// +optional
	ResourcePlural string `json:"resourcePlural,omitempty" yaml:"resourcePlural,omitempty"`
}

// GroupVersionKind is the Kubernetes group, version, and kind of a resource.
type GroupVersionKind struct {
	Group   string `json:"group,omitempty"   yaml:"group,omitempty"`
	Version string `json:"version,omitempty" yaml:"version,omitempty"`
	Kind    string `json:"kind,omitempty"    yaml:"kind,omitempty"`
}

// Labels is common configuration of labels to add to metrics.
type Labels struct {
	// CommonLabels are added to all metrics.
	// +optional
	CommonLabels map[string]string `json:"commonLabels,omitempty" yaml:"commonLabels,omitempty"`
	// LabelsFromPath adds additional labels where the value is taken from a field in the resource.
	// +optional
	LabelsFromPath map[string][]string `json:"labelsFromPath,omitempty" yaml:"labelsFromPath,omitempty"`
}

// Generator describes a unique metric name.
type Generator struct {
	// Name of the metric. Subject to prefixing based on the configuration of the Resource.
	Name string `json:"name,omitempty" yaml:"name,omitempty"`
	// Help text for the metric.
	// +optional
	Help string `json:"help,omitempty" yaml:"help,omitempty"`
	// Each targets a value or values from the resource.
	Each Metric `json:"each,omitempty" yaml:"each,omitempty"`

	// Labels are added to all metrics. Labels from Each will overwrite these if using the same key.
	Labels `json:",inline" yaml:",inline"` // json will inline because it is already tagged
}

// Metric defines a metric to expose.
// +union
type Metric struct {
	// Type defines the type of the metric.
	// +unionDiscriminator
	Type MetricType `json:"type,omitempty" yaml:"type,omitempty"`

	// Gauge defines a gauge metric.
	// +optional
	Gauge *MetricGauge `json:"gauge,omitempty" yaml:"gauge,omitempty"`
	// StateSet defines a state set metric.
	// +optional
	StateSet *MetricStateSet `json:"stateSet,omitempty" yaml:"stateSet,omitempty"`
	// Info defines an info metric.
	// +optional
	Info *MetricInfo `json:"info,omitempty" yaml:"info,omitempty"`
}

// MetricType represents the type of the metric. See https://github.com/OpenObservability/OpenMetrics/blob/main/specification/OpenMetrics.md#metric-types.
type MetricType string

// Supported metric types.
var (

	// Gauge defines an OpenMetrics gauge.
	Gauge MetricType = "gauge"

	// Info defines an OpenMetrics info.
	Info MetricType = "info"

	// StateSet defines an OpenMetrics stateset.
	StateSet MetricType = "stateset"

	// Counter defines an OpenMetrics counter.
	Counter MetricType = "counter"
)

// MetricMeta are variables which may used for any metric type.
type MetricMeta struct {
	// LabelsFromPath adds additional labels where the value of the label is taken from a field under Path.
	// +optional
	LabelsFromPath map[string][]string `json:"labelsFromPath,omitempty" yaml:"labelsFromPath,omitempty"`
	// Path is the path to generate metric(s) for.
	Path []string `json:"path" yaml:"path"`
}

// MetricGauge targets a Path that may be a single value, array, or object. Arrays and objects will generate a metric per element.
// Ref: https://github.com/OpenObservability/OpenMetrics/blob/main/specification/OpenMetrics.md#gauge
type MetricGauge struct {
	MetricMeta `json:",inline" yaml:",inline"`

	// ValueFrom is the path to a numeric field under Path that will be the metric value.
	// +optional
	ValueFrom []string `json:"valueFrom,omitempty" yaml:"valueFrom,omitempty"`
	// LabelFromKey adds a label with the given name if Path is an object. The label value will be the object key.
	// +optional
	LabelFromKey string `json:"labelFromKey,omitempty" yaml:"labelFromKey,omitempty"`
	// NilIsZero indicates that if a value is nil it will be treated as zero value.
	// +optional
	NilIsZero bool `json:"nilIsZero,omitempty" yaml:"nilIsZero,omitempty"`
}

// MetricInfo is a metric which is used to expose textual information.
// Ref: https://github.com/OpenObservability/OpenMetrics/blob/main/specification/OpenMetrics.md#info
type MetricInfo struct {
	MetricMeta `json:",inline" yaml:",inline"`
	// LabelFromKey adds a label with the given name if Path is an object. The label value will be the object key.
	// +optional
	LabelFromKey string `json:"labelFromKey,omitempty" yaml:"labelFromKey,omitempty"`
}

// MetricStateSet is a metric which represent a series of related boolean values, also called a bitset.
// Ref: https://github.com/OpenObservability/OpenMetrics/blob/main/specification/OpenMetrics.md#stateset
type MetricStateSet struct {
	MetricMeta `json:",inline" yaml:",inline"`

	// List is the list of values to expose a value for.
	// +optional
	List []string `json:"list,omitempty" yaml:"list,omitempty"`
	// LabelName is the key of the label which is used for each entry in List to expose the value.
	// +optional
	LabelName string `json:"labelName,omitempty" yaml:"labelName,omitempty"`
	// ValueFrom is the subpath to compare the list to.
	// +optional
	ValueFrom []string `json:"valueFrom,omitempty" yaml:"valueFrom,omitempty"`
}

// HostProfilerFeatureConfig contains the Host Profiler configuration.
// Host Profiler runs as a dedicated container in the node Agent pod and requires host PID.
type HostProfilerFeatureConfig struct {
	// Enabled enables the Host Profiler.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Seccomp configures the seccomp profile applied to the Host Profiler container.
	// +optional
	Seccomp *HostProfilerSeccompConfig `json:"seccomp,omitempty"`

	// RunAsRoot runs the Host Profiler container as root. When false, the container runs as the
	// dd-agent user.
	// Default: true
	// +optional
	RunAsRoot *bool `json:"runAsRoot,omitempty"`

	// SELinuxType sets the SELinux type for the Host Profiler container and its seccomp setup init container.
	// Default: spc_t
	// +optional
	SELinuxType *string `json:"seLinuxType,omitempty"`
}

// HostProfilerSeccompConfig contains the seccomp configuration of the Host Profiler.
type HostProfilerSeccompConfig struct {
	// Enabled applies the Host Profiler localhost seccomp profile and adds the init container that installs it on the node.
	// When disabled, the Host Profiler container runs with an Unconfined seccomp profile.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// LoggingEnabled uses the logging seccomp profile instead of the default one.
	// Has no effect when the seccomp profile is disabled.
	// Default: false
	// +optional
	LoggingEnabled *bool `json:"loggingEnabled,omitempty"`
}

// OtelCollectorFeatureConfig contains the configuration for the otel-agent.
// +k8s:openapi-gen=true
type OtelCollectorFeatureConfig struct {
	// Enabled enables the OTel Agent.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Conf overrides the configuration for the default Kubernetes State Metrics Core check.
	// This must point to a ConfigMap containing a valid cluster check configuration.
	// When passing a configmap, file name *must* be otel-config.yaml.
	// +doc-gen:truncate
	// +optional
	Conf *CustomConfig `json:"conf,omitempty"`

	// Ports contains the ports for the otel-agent.
	// Defaults: otel-grpc:4317 / otel-http:4318. Note: setting 4317
	// or 4318 manually is *only* supported if name match default names (otel-grpc, otel-http).
	// If not, this will lead to a port conflict.
	// This limitation will be lifted once annotations support is removed.
	// +optional
	// +listType=atomic
	Ports []*corev1.ContainerPort `json:"ports,omitempty"`

	// OTelCollector Config Relevant to the Core agent
	// +optional
	CoreConfig *CoreConfig `json:"coreConfig,omitempty"`
}

// OtelAgentGatewayFeatureConfig contains the configuration for the OTel Agent Gateway.
// +k8s:openapi-gen=true
type OtelAgentGatewayFeatureConfig struct {
	// Enabled enables the OTel Agent Gateway.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Conf overrides the configuration for the default OTel Agent Gateway.
	// This must point to a ConfigMap containing a valid OTel collector configuration.
	// When passing a configmap, file name *must* be otel-gateway-config.yaml.
	// +doc-gen:truncate
	// +optional
	Conf *CustomConfig `json:"conf,omitempty"`

	// Ports contains the ports that the OTel Collector is listening on.
	// Defaults: otel-grpc:4317 / otel-http:4318.
	// +optional
	// +listType=atomic
	Ports []*corev1.ContainerPort `json:"ports,omitempty"`

	// FeatureGates are the feature gates to pass to the OTel collector as a comma-separated list.
	// Example: "component.UseLocalHostAsDefaultHost,connector.datadogconnector.NativeIngest"
	// +optional
	FeatureGates *string `json:"featureGates,omitempty"`
}

// ControlPlaneMonitoringFeatureConfig contains the configuration for the control plane monitoring.
// +k8s:openapi-gen=true
type ControlPlaneMonitoringFeatureConfig struct {
	// Enabled enables control plane monitoring checks in the cluster agent.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// CoreConfig exposes the otel collector configs relevant to the core agent.
// +k8s:openapi-gen=true
type CoreConfig struct {
	// Enabled marks otelcollector as enabled in core agent.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Extension URL provides the URL of the ddflareextension to
	// the core agent.
	// +optional
	ExtensionURL *string `json:"extensionURL,omitempty"`

	// Extension URL provides the timout of the ddflareextension to
	// the core agent.
	// +optional
	ExtensionTimeout *int `json:"extensionTimeout,omitempty"`
}

// AdmissionControllerFeatureConfig contains the Admission Controller feature configuration.
// The Admission Controller runs in the Cluster Agent.
type AdmissionControllerFeatureConfig struct {
	// Enabled enables the Admission Controller.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Validation contains Admission Controller validation configurations.
	// +optional
	Validation *AdmissionControllerValidationConfig `json:"validation,omitempty"`

	// Mutation contains Admission Controller mutation configurations.
	// +optional
	Mutation *AdmissionControllerMutationConfig `json:"mutation,omitempty"`

	// MutateUnlabelled enables config injection without the need of pod label 'admission.datadoghq.com/enabled="true"'.
	// Default: false
	// +optional
	MutateUnlabelled *bool `json:"mutateUnlabelled,omitempty"`

	// ServiceName corresponds to the webhook service name.
	// +optional
	ServiceName *string `json:"serviceName,omitempty"`

	// AgentCommunicationMode corresponds to the mode used by the Datadog application libraries to communicate with the Agent.
	// It can be "hostip", "service", or "socket".
	// +optional
	AgentCommunicationMode *string `json:"agentCommunicationMode,omitempty"`

	// FailurePolicy determines how unrecognized and timeout errors are handled.
	// +optional
	FailurePolicy *string `json:"failurePolicy,omitempty"`

	// WebhookName is a custom name for the MutatingWebhookConfiguration.
	// Default: "datadog-webhook"
	// +optional
	WebhookName *string `json:"webhookName,omitempty"`

	// AgentSidecarInjection contains Agent sidecar injection configurations.
	// +doc-gen:link=https://docs.datadoghq.com/integrations/eks_fargate/?tab=admissioncontrollerdatadogoperator
	// +optional
	AgentSidecarInjection *AgentSidecarInjectionConfig `json:"agentSidecarInjection,omitempty"`

	// Registry defines an image registry for the admission controller.
	// +optional
	Registry *string `json:"registry,omitempty"`

	// RegistryAllowList restricts which registries can be used for APM library injection.
	// When non-empty, the admission controller only injects libraries from the listed
	// registries, for all injection modes. It is also enforced by the DatadogCSIDriver managed
	// by the operator. An empty list allows all registries.
	// (Requires Cluster Agent 7.80.0+ and Datadog CSI Driver 1.3.0+)
	// +optional
	// +listType=set
	RegistryAllowList []string `json:"registryAllowList,omitempty"`

	// KubernetesAdmissionEvents holds the Kubernetes Admission Events configuration.
	// +optional
	KubernetesAdmissionEvents *KubernetesAdmissionEventsConfig `json:"kubernetesAdmissionEvents,omitempty"`

	// CWSInstrumentation holds the CWS Instrumentation endpoint configuration
	// +optional
	CWSInstrumentation *CWSInstrumentationConfig `json:"cwsInstrumentation,omitempty"`

	// Probe holds the admission controller connectivity probe configuration.
	// +doc-gen:exclude
	// +optional
	Probe *AdmissionControllerProbeConfig `json:"probe,omitempty"`
}

type AdmissionControllerValidationConfig struct {
	// Enabled enables the Admission Controller validation webhook.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

type AdmissionControllerMutationConfig struct {
	// Enabled enables the Admission Controller mutation webhook.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

type AgentSidecarInjectionConfig struct {
	// Enabled enables Sidecar injections.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// ClusterAgentCommunicationEnabled enables communication between Agent sidecars and the Cluster Agent.
	// Default : true
	// +optional
	ClusterAgentCommunicationEnabled *bool `json:"clusterAgentCommunicationEnabled,omitempty"`

	// Provider is used to add infrastructure provider-specific configurations to the Agent sidecar.
	// Currently only "fargate" is supported.
	// To use the feature in other environments (including local testing) omit the config.
	// See also: https://docs.datadoghq.com/integrations/eks_fargate
	// +optional
	Provider *string `json:"provider,omitempty"`

	// Registry overrides the default registry for the sidecar Agent.
	// +optional
	Registry *string `json:"registry,omitempty"`

	// Image overrides the default Agent image name and tag for the Agent sidecar.
	// +optional
	Image *AgentImageConfig `json:"image,omitempty"`

	// Selectors define the pod selector for sidecar injection. Only one rule is supported.
	// +optional
	// +listType=atomic
	Selectors []*Selector `json:"selectors,omitempty"`

	// Profiles define the sidecar configuration override. Only one profile is supported.
	// +optional
	// +listType=atomic
	Profiles []*Profile `json:"profiles,omitempty"`

	// ClusterAgentTLSVerification configures TLS verification for Agent sidecar to Cluster Agent communication.
	// +optional
	ClusterAgentTLSVerification *AdmissionControllerClusterAgentTLSVerificationConfig `json:"clusterAgentTlsVerification,omitempty"`
}

// Selector defines a pod selector for sidecar injection.
type Selector struct {
	// NamespaceSelector specifies the label selector for namespaces.
	// +optional
	NamespaceSelector *metav1.LabelSelector `json:"namespaceSelector,omitempty"`

	// ObjectSelector specifies the label selector for objects.
	// +optional
	ObjectSelector *metav1.LabelSelector `json:"objectSelector,omitempty"`
}

// Profile defines a sidecar configuration override.
type Profile struct {
	// EnvVars specifies the environment variables for the profile.
	// +optional
	// +listType=map
	// +listMapKey=name
	EnvVars []corev1.EnvVar `json:"env,omitempty"`

	// ResourceRequirements specifies the resource requirements for the profile.
	// +optional
	ResourceRequirements *corev1.ResourceRequirements `json:"resources,omitempty"`

	// SecurityContext specifies the security context for the profile.
	// +optional
	SecurityContext *corev1.SecurityContext `json:"securityContext,omitempty"`
}

// AdmissionControllerClusterAgentTLSVerificationConfig configures TLS verification settings for Agent sidecars.
type AdmissionControllerClusterAgentTLSVerificationConfig struct {
	// Enabled enables TLS verification for agent sidecars communicating with the Cluster Agent.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// CopyCaConfigMap enables automatic creation of a ConfigMap containing the Cluster Agent's CA certificate
	// in namespaces where sidecar injection occurs.
	// Default: false
	// +optional
	CopyCaConfigMap *bool `json:"copyCaConfigMap,omitempty"`
}

type KubernetesAdmissionEventsConfig struct {
	// Enable the Kubernetes Admission Events feature.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// AdmissionControllerProbeConfig contains the configuration for the admission controller connectivity probe.
type AdmissionControllerProbeConfig struct {
	// Enabled enables the admission controller connectivity probe.
	// The probe periodically sends dry-run ConfigMap creation requests to verify the
	// webhook is reachable from the API server. Requires Cluster Agent 7.78.0+.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Interval is the number of seconds between probe executions.
	// Default: 60
	// +optional
	Interval *int32 `json:"interval,omitempty"`

	// GracePeriod is the number of seconds to wait at startup before the first probe.
	// Default: 60
	// +optional
	GracePeriod *int32 `json:"gracePeriod,omitempty"`
}

// CWSInstrumentationConfig contains the configuration of the CWS Instrumentation admission controller endpoint.
type CWSInstrumentationConfig struct {
	// Enable the CWS Instrumentation admission controller endpoint.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Mode defines the behavior of the CWS Instrumentation endpoint, and can be either "init_container" or "remote_copy".
	// Default: "remote_copy"
	// +optional
	Mode *string `json:"mode,omitempty"`
}

// ExternalMetricsServerFeatureConfig contains the External Metrics Server feature configuration.
// The External Metrics Server runs in the Cluster Agent.
type ExternalMetricsServerFeatureConfig struct {
	// Enabled enables the External Metrics Server.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// RegisterAPIService registers the External Metrics endpoint as an APIService
	// Default: true
	// +optional
	RegisterAPIService *bool `json:"registerAPIService,omitempty"`

	// WPAController enables the informer and controller of the Watermark Pod Autoscaler.
	// NOTE: The Watermark Pod Autoscaler controller needs to be installed.
	// See also: https://github.com/DataDog/watermarkpodautoscaler.
	// Default: false
	// +optional
	WPAController *bool `json:"wpaController,omitempty"`

	// UseDatadogMetrics enables usage of the DatadogMetrics CRD (allowing one to scale on arbitrary Datadog metric queries).
	// Default: true
	// +optional
	UseDatadogMetrics *bool `json:"useDatadogMetrics,omitempty"`

	// Port specifies the metricsProvider External Metrics Server service port.
	// Default: 8443
	// +optional
	Port *int32 `json:"port,omitempty"`

	// Override the API endpoint for the External Metrics Server.
	// URL Default: "https://app.datadoghq.com".
	// +optional
	Endpoint *Endpoint `json:"endpoint,omitempty"`
}

// AutoscalingFeatureConfig contains the Autoscaling product configuration.
type AutoscalingFeatureConfig struct {
	// Workload contains the configuration for the workload autoscaling product.
	Workload *WorkloadAutoscalingFeatureConfig `json:"workload,omitempty"`

	// Cluster contains the configuration for the cluster autoscaling product.
	Cluster *ClusterAutoscalingFeatureConfig `json:"cluster,omitempty"`
}

// WorkloadAutoscalingFeatureConfig contains the configuration for the workload autoscaling product.
type WorkloadAutoscalingFeatureConfig struct {
	// Enabled enables the workload autoscaling product.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// InPlaceVerticalScaling contains the configuration for the in-place vertical scaling sub-feature.
	// Requires workload autoscaling to be enabled.
	// (Requires Cluster Agent 7.78.0+ and Kubernetes 1.33+)
	// +optional
	InPlaceVerticalScaling *InPlaceVerticalScalingFeatureConfig `json:"inPlaceVerticalScaling,omitempty"`
}

// InPlaceVerticalScalingFeatureConfig contains the configuration for in-place vertical scaling.
type InPlaceVerticalScalingFeatureConfig struct {
	// Enabled enables in-place vertical scaling for workload autoscaling.
	// (Requires Cluster Agent 7.78.0+ and Kubernetes 1.33+)
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// ClusterAutoscalingFeatureConfig contains the configuration for the cluster autoscaling product.
type ClusterAutoscalingFeatureConfig struct {
	// Enabled enables the cluster autoscaling product.
	// (Requires Cluster Agent 7.74.0+)
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Spot contains the configuration for the spot instance scheduling sub-feature.
	// Requires cluster autoscaling to be enabled.
	// (Requires Cluster Agent 7.79.0+)
	// +optional
	Spot *SpotAutoscalingFeatureConfig `json:"spot,omitempty"`
}

// SpotAutoscalingFeatureConfig contains the configuration for the spot instance scheduling product.
type SpotAutoscalingFeatureConfig struct {
	// Enabled enables the cluster spot scheduling product.
	// (Requires Cluster Agent 7.79.0+)
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// ClusterChecksFeatureConfig contains the Cluster Checks feature configuration.
// Cluster Checks are picked up and scheduled by the Cluster Agent.
// Cluster Checks Runners are Agents dedicated to running Cluster Checks dispatched by the Cluster Agent.
// (If Cluster Checks Runners are not activated, checks are dispatched to Node Agents).
type ClusterChecksFeatureConfig struct {
	// Enables Cluster Checks scheduling in the Cluster Agent.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Enabled enables Cluster Checks Runners to run all Cluster Checks.
	// Default: false
	// +optional
	UseClusterChecksRunners *bool `json:"useClusterChecksRunners,omitempty"`
}

// PrometheusScrapeFeatureConfig allows configuration of the Prometheus Autodiscovery feature.
// +k8s:openapi-gen=true
type PrometheusScrapeFeatureConfig struct {
	// Enable autodiscovery of pods and services exposing Prometheus metrics.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// EnableServiceEndpoints enables generating dedicated checks for service endpoints.
	// Default: false
	// +optional
	EnableServiceEndpoints *bool `json:"enableServiceEndpoints,omitempty"`

	// AdditionalConfigs allows adding advanced Prometheus check configurations with custom discovery rules.
	// +optional
	AdditionalConfigs *string `json:"additionalConfigs,omitempty"`

	// Version specifies the version of the OpenMetrics check.
	// Default: 2
	// +optional
	Version *int `json:"version,omitempty"`
}

// HelmCheckFeatureConfig allows configuration of the Helm check feature.
// +k8s:openapi-gen=true
type HelmCheckFeatureConfig struct {
	// Enabled enables the Helm check.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// CollectEvents set to `true` enables event collection in the Helm check
	// (Requires Agent 7.36.0+ and Cluster Agent 1.20.0+)
	// Default: false
	// +optional
	CollectEvents *bool `json:"collectEvents,omitempty"`

	// ValuesAsTags collects Helm values from a release and uses them as tags
	// (Requires Agent and Cluster Agent 7.40.0+).
	// Default: {}
	// +optional
	ValuesAsTags map[string]string `json:"valuesAsTags,omitempty"`
}

// Generic support structs

// SecretConfig contains a secret name and an included key.
// +kubebuilder:object:generate=true
type SecretConfig struct {
	// SecretName is the name of the secret.
	SecretName string `json:"secretName"`

	// KeyName is the key of the secret to use.
	// +optional
	KeyName string `json:"keyName,omitempty"`
}

// ConfigMapConfig contains ConfigMap information used to store a configuration file.
// +kubebuilder:object:generate=true
type ConfigMapConfig struct {
	// Name is the name of the ConfigMap.
	Name string `json:"name,omitempty"`

	// Items maps a ConfigMap data `key` to a file `path` mount.
	// +listType=map
	// +listMapKey=key
	// +optional
	Items []corev1.KeyToPath `json:"items,omitempty"`
}

// CustomConfig provides a place for custom configuration of the Agent or Cluster Agent, corresponding to datadog.yaml,
// system-probe.yaml, security-agent.yaml or datadog-cluster.yaml.
// The configuration can be provided in the ConfigData field as raw data, or referenced in a ConfigMap.
// Note: `ConfigData` and `ConfigMap` cannot be set together.
// +k8s:openapi-gen=true
type CustomConfig struct {
	// ConfigData corresponds to the configuration file content.
	ConfigData *string `json:"configData,omitempty"`

	// ConfigMap references an existing ConfigMap with the configuration file content.
	ConfigMap *ConfigMapConfig `json:"configMap,omitempty"`
}

// MultiCustomConfig provides a place for custom configuration of the Agent or Cluster Agent, corresponding to /confd/*.yaml.
// The configuration can be provided in the ConfigDataMap field as raw data, or referenced in a single ConfigMap.
// Note: `ConfigDataMap` and `ConfigMap` cannot be set together.
// +k8s:openapi-gen=true
type MultiCustomConfig struct {
	// ConfigDataMap corresponds to the content of the configuration files.
	// The key should be the filename the contents get mounted to; for instance check.py or check.yaml.
	ConfigDataMap map[string]string `json:"configDataMap,omitempty"`

	// ConfigMap references an existing ConfigMap with the content of the configuration files.
	ConfigMap *ConfigMapConfig `json:"configMap,omitempty"`
}

// KubeletConfig contains the kubelet configuration parameters.
// +kubebuilder:object:generate=true
type KubeletConfig struct {
	// Host overrides the host used to contact kubelet API (default to status.hostIP).
	// +doc-gen:truncate
	// +optional
	Host *corev1.EnvVarSource `json:"host,omitempty"`

	// TLSVerify toggles kubelet TLS verification.
	// Default: true
	// +optional
	TLSVerify *bool `json:"tlsVerify,omitempty"`

	// HostCAPath is the host path where the kubelet CA certificate is stored.
	// +optional
	HostCAPath string `json:"hostCAPath,omitempty"`

	// AgentCAPath is the container path where the kubelet CA certificate is stored.
	// Default: '/var/run/host-kubelet-ca.crt' if hostCAPath is set, else '/var/run/secrets/kubernetes.io/serviceaccount/ca.crt'
	// +optional
	AgentCAPath string `json:"agentCAPath,omitempty"`

	// PodResourcesSocketPath is the host path where the pod resources socket is stored.
	// Default: `/var/lib/kubelet/pod-resources/`
	// +optional
	PodResourcesSocketPath string `json:"podResourcesSocketPath,omitempty"`
}

// HostPortConfig contains host port configuration.
type HostPortConfig struct {
	// Enabled enables host port configuration
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Port takes a port number (0 < x < 65536) to expose on the host. (Most containers do not need this.)
	// If HostNetwork is enabled, this value must match the ContainerPort.
	// +optional
	Port *int32 `json:"hostPort,omitempty"`
}

// UnixDomainSocketConfig contains the Unix Domain Socket configuration.
// +k8s:openapi-gen=true
type UnixDomainSocketConfig struct {
	// Enabled enables Unix Domain Socket.
	// Default: true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Path defines the socket path used when enabled.
	// +optional
	Path *string `json:"path,omitempty"`
}

// Endpoint configures an endpoint and its associated Datadog credentials.
type Endpoint struct {
	// URL defines the endpoint URL.
	URL *string `json:"url,omitempty"`

	// Credentials defines the Datadog credentials used to submit data to/query data from Datadog.
	Credentials *DatadogCredentials `json:"credentials,omitempty"`
}

// OriginDetectionUnified defines the origin detection unified mechanism behavior.
type OriginDetectionUnified struct {
	// Enabled enables unified mechanism for origin detection.
	// Default: false
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// AgentImageConfig defines the agent container image config.
// +kubebuilder:object:generate=true
type AgentImageConfig struct {
	// Defines the Agent image name for the pod. You can provide this as:
	// * `<NAME>` - Use `agent` for the Datadog Agent, `cluster-agent` for the Datadog Cluster Agent, or `dogstatsd`
	// for DogStatsD. The full image string is derived from `global.registry`, `[key].image.tag`, and `[key].image.jmxEnabled`.
	// * `<NAME>:<TAG>` - For example, `agent:latest`. The registry is derived from `global.registry`. `[key].image.tag`
	// and `[key].image.jmxEnabled` are ignored.
	// * `<REGISTRY>/<NAME>:<TAG>` - For example, `gcr.io/datadoghq/agent:latest`. If the full image string is specified
	//   like this, then `global.registry`, `[key].image.tag`, and `[key].image.jmxEnabled` are ignored.
	Name string `json:"name,omitempty"`

	// Define the image tag to use.
	// To be used if the `Name` field does not correspond to a full image string.
	// +optional
	Tag string `json:"tag,omitempty"`

	// Define whether the Agent image should support JMX.
	// To be used if the `Name` field does not correspond to a full image string.
	// +optional
	JMXEnabled bool `json:"jmxEnabled,omitempty"`

	// The Kubernetes pull policy:
	// Use `Always`, `Never`, or `IfNotPresent`.
	PullPolicy *corev1.PullPolicy `json:"pullPolicy,omitempty"`

	// It is possible to specify Docker registry credentials.
	// See https://kubernetes.io/docs/concepts/containers/images/#specifying-imagepullsecrets-on-a-pod
	// +optional
	PullSecrets *[]corev1.LocalObjectReference `json:"pullSecrets,omitempty"`
}

// DaemonSetStatus defines the observed state of Agent running as DaemonSet.
// +k8s:openapi-gen=true
// +kubebuilder:object:generate=true
type DaemonSetStatus struct {
	// Number of desired pods in the DaemonSet.
	Desired int32 `json:"desired"`

	// Number of current pods in the DaemonSet.
	Current int32 `json:"current"`

	// Number of ready pods in the DaemonSet.
	Ready int32 `json:"ready"`

	// Number of available pods in the DaemonSet.
	Available int32 `json:"available"`

	// Number of up to date pods in the DaemonSet.
	UpToDate int32 `json:"upToDate"`

	// LastUpdate is the last time the status was updated.
	LastUpdate *metav1.Time `json:"lastUpdate,omitempty"`

	// CurrentHash is the stored hash of the DaemonSet.
	CurrentHash string `json:"currentHash,omitempty"`

	// Status corresponds to the DaemonSet computed status.
	Status string `json:"status,omitempty"`

	// State corresponds to the DaemonSet state.
	State string `json:"state,omitempty"`

	// DaemonsetName corresponds to the name of the created DaemonSet.
	DaemonsetName string `json:"daemonsetName,omitempty"`
}

// DeploymentStatus type representing a Deployment status.
// +k8s:openapi-gen=true
// +kubebuilder:object:generate=true
type DeploymentStatus struct {
	// Total number of non-terminated pods targeted by this Deployment (their labels match the selector).
	// +optional
	Replicas int32 `json:"replicas,omitempty"`

	// Total number of non-terminated pods targeted by this Deployment that have the desired template spec.
	// +optional
	UpdatedReplicas int32 `json:"updatedReplicas,omitempty"`

	// Total number of ready pods targeted by this Deployment.
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// Total number of available pods (ready for at least minReadySeconds) targeted by this Deployment.
	// +optional
	AvailableReplicas int32 `json:"availableReplicas,omitempty"`

	// Total number of unavailable pods targeted by this Deployment. This is the total number of
	// pods that are still required for the Deployment to have 100% available capacity. They may
	// either be pods that are running but not yet available or pods that still have not been created.
	// +optional
	UnavailableReplicas int32 `json:"unavailableReplicas,omitempty"`

	// LastUpdate is the last time the status was updated.
	LastUpdate *metav1.Time `json:"lastUpdate,omitempty"`

	// CurrentHash is the stored hash of the Deployment.
	CurrentHash string `json:"currentHash,omitempty"`

	// GeneratedToken corresponds to the generated token if any token was provided in the Credential configuration when ClusterAgent is
	// enabled.
	// +optional
	GeneratedToken string `json:"generatedToken,omitempty"`

	// Status corresponds to the Deployment computed status.
	Status string `json:"status,omitempty"`

	// State corresponds to the Deployment state.
	State string `json:"state,omitempty"`

	// DeploymentName corresponds to the name of the Deployment.
	DeploymentName string `json:"deploymentName,omitempty"`
}

// GlobalConfig is a set of parameters that are used to configure all the components of the Datadog Operator.
// +k8s:openapi-gen=true
type GlobalConfig struct {
	// Credentials defines the Datadog credentials used to submit data to/query data from Datadog.
	Credentials *DatadogCredentials `json:"credentials,omitempty"`

	// ClusterAgentToken is the token for communication between the NodeAgent and ClusterAgent.
	ClusterAgentToken *string `json:"clusterAgentToken,omitempty"`

	// ClusterAgentTokenSecret is the secret containing the Cluster Agent token.
	ClusterAgentTokenSecret *SecretConfig `json:"clusterAgentTokenSecret,omitempty"`

	// ClusterName sets a unique cluster name for the deployment to easily scope monitoring data in the Datadog app.
	// +optional
	ClusterName *string `json:"clusterName,omitempty"`

	// Site is the Datadog intake site Agent data are sent to.
	// Set to 'datadoghq.com' to send data to the US1 site (default).
	// Set to 'datadoghq.eu' to send data to the EU site.
	// Set to 'us3.datadoghq.com' to send data to the US3 site.
	// Set to 'us5.datadoghq.com' to send data to the US5 site.
	// Set to 'ddog-gov.com' to send data to the US1-FED site.
	// Set to 'ap1.datadoghq.com' to send data to the AP1 site.
	// Default: 'datadoghq.com'
	// +optional
	Site *string `json:"site,omitempty"`

	// Endpoint is the Datadog intake URL the Agent data are sent to.
	// Only set this option if you need the Agent to send data to a custom URL.
	// Overrides the site setting defined in `Site`.
	// +optional
	Endpoint *Endpoint `json:"endpoint,omitempty"`

	// Registry is the image registry to use for all Datadog images: the Agent images, the
	// Single Step Instrumentation injection images, and the Datadog CSI driver image.
	// Use 'public.ecr.aws/datadog' for AWS ECR.
	// Use 'datadoghq.azurecr.io' for Azure Container Registry.
	// Use 'gcr.io/datadoghq' for Google Container Registry.
	// Use 'eu.gcr.io/datadoghq' for Google Container Registry in the EU region.
	// Use 'asia.gcr.io/datadoghq' for Google Container Registry in the Asia region.
	// Use 'docker.io/datadog' for DockerHub.
	// Default: 'registry.datadoghq.com'
	// +optional
	Registry *string `json:"registry,omitempty"`

	// LogLevel sets logging verbosity. This can be overridden by container.
	// Valid log levels are: trace, debug, info, warn, error, critical, and off.
	// Default: 'info'
	LogLevel *string `json:"logLevel,omitempty"`

	// Tags contains a list of tags to attach to every metric, event and service check collected.
	// Learn more about tagging: https://docs.datadoghq.com/tagging/
	// +optional
	// +listType=set
	Tags []string `json:"tags,omitempty"`

	// Env contains a list of environment variables that are set for all Agents.
	// +optional
	// +listType=map
	// +listMapKey=name
	Env []corev1.EnvVar `json:"env,omitempty"`

	// CommonLabels specified labels to be added to all operator-managed Kubernetes resources
	// (DaemonSets, Deployments, ConfigMaps, Services, ServiceAccounts, etc.).
	// This is useful when external policy tools such as Kyverno enforce the presence of
	// specific labels on all cluster resources.
	// Labels defined here are merged with the operator's own default labels; operator labels
	// take precedence on any key conflict.
	// +optional
	//+mapType=granular
	CommonLabels map[string]string `json:"commonLabels,omitempty"`

	// ChecksTagCardinality configures tag cardinality for the metrics collected by integrations (`low`, `orchestrator` or `high`).
	// See also: https://docs.datadoghq.com/getting_started/tagging/assigning_tags/?tab=containerizedenvironments#tags-cardinality.
	// Not set by default to avoid overriding existing DD_CHECKS_TAG_CARDINALITY configurations, the default value in the Agent is low.
	// Ref: https://github.com/DataDog/datadog-agent/blob/856cf4a66142ce91fd4f8a278149436eb971184a/pkg/config/setup/config.go#L625.
	// +optional
	ChecksTagCardinality *string `json:"checksTagCardinality,omitempty"`

	// OriginDetectionUnified defines the origin detection unified mechanism behavior.
	// +optional
	OriginDetectionUnified *OriginDetectionUnified `json:"originDetectionUnified,omitempty"`

	// Provide a mapping of Kubernetes Labels to Datadog Tags.
	// <KUBERNETES_LABEL>: <DATADOG_TAG_KEY>
	// +optional
	PodLabelsAsTags map[string]string `json:"podLabelsAsTags,omitempty"`

	// Provide a mapping of Kubernetes Annotations to Datadog Tags.
	// <KUBERNETES_ANNOTATIONS>: <DATADOG_TAG_KEY>
	// +optional
	PodAnnotationsAsTags map[string]string `json:"podAnnotationsAsTags,omitempty"`

	// Provide a mapping of Kubernetes Node Labels to Datadog Tags.
	// <KUBERNETES_NODE_LABEL>: <DATADOG_TAG_KEY>
	// +optional
	NodeLabelsAsTags map[string]string `json:"nodeLabelsAsTags,omitempty"`

	// Provide a mapping of Kubernetes Namespace Labels to Datadog Tags.
	// <KUBERNETES_NAMESPACE_LABEL>: <DATADOG_TAG_KEY>
	// +optional
	NamespaceLabelsAsTags map[string]string `json:"namespaceLabelsAsTags,omitempty"`

	// Provide a mapping of Kubernetes Namespace Annotations to Datadog Tags.
	// <KUBERNETES_LABEL>: <DATADOG_TAG_KEY>
	// +optional
	NamespaceAnnotationsAsTags map[string]string `json:"namespaceAnnotationsAsTags,omitempty"`

	// Provide a mapping of Kubernetes Resource Groups to labels mapping to Datadog Tags.
	// <KUBERNETES_RESOURCE_GROUP>:
	//		<KUBERNETES_LABEL>: <DATADOG_TAG_KEY>
	// KUBERNETES_RESOURCE_GROUP should be in the form `{resource}.{group}` or `{resource}` (example: deployments.apps, pods)
	// +optional
	KubernetesResourcesLabelsAsTags map[string]map[string]string `json:"kubernetesResourcesLabelsAsTags,omitempty"`

	// Provide a mapping of Kubernetes Resource Groups to annotations mapping to Datadog Tags.
	// <KUBERNETES_RESOURCE_GROUP>:
	//		<KUBERNETES_ANNOTATION>: <DATADOG_TAG_KEY>
	// KUBERNETES_RESOURCE_GROUP should be in the form `{resource}.{group}` or `{resource}` (example: deployments.apps, pods)
	// +optional
	KubernetesResourcesAnnotationsAsTags map[string]map[string]string `json:"kubernetesResourcesAnnotationsAsTags,omitempty"`

	// CSI contains configuration for Datadog CSI Driver
	CSI *CSIConfig `json:"csi,omitempty"`

	// NetworkPolicy contains the network configuration.
	// +optional
	NetworkPolicy *NetworkPolicyConfig `json:"networkPolicy,omitempty"`

	// LocalService contains configuration to customize the internal traffic policy service.
	// +optional
	LocalService *LocalService `json:"localService,omitempty"`

	// Kubelet contains the kubelet configuration parameters.
	// +optional
	Kubelet *KubeletConfig `json:"kubelet,omitempty"`

	// Path to the docker runtime socket.
	// +optional
	DockerSocketPath *string `json:"dockerSocketPath,omitempty"`

	// Path to the container runtime socket (if different from Docker).
	// +optional
	CriSocketPath *string `json:"criSocketPath,omitempty"`

	// Set DisableNonResourceRules to exclude NonResourceURLs from default ClusterRoles.
	// Required 'true' for Google Cloud Marketplace.
	// +doc-gen:exclude
	// +optional
	DisableNonResourceRules *bool `json:"disableNonResourceRules,omitempty"`

	// ContainerStrategy determines whether agents run in a single or multiple containers.
	// Default: 'optimized'
	// +optional
	ContainerStrategy *ContainerStrategyType `json:"containerStrategy,omitempty"`

	// UseFIPSAgent enables the FIPS flavor of the Agent. If 'true', the FIPS proxy will always be disabled.
	// Default: 'false'
	// +optional
	UseFIPSAgent *bool `json:"useFIPSAgent,omitempty"`

	// FIPS contains configuration used to customize the FIPS proxy sidecar.
	// +doc-gen:link=https://github.com/DataDog/datadog-operator/blob/main/docs/configuration.v2alpha1.md
	FIPS *FIPSConfig `json:"fips,omitempty"`

	// Configure the secret backend feature https://docs.datadoghq.com/agent/guide/secrets-management
	// See also: https://github.com/DataDog/datadog-operator/blob/main/docs/secret_management.md
	SecretBackend *SecretBackendConfig `json:"secretBackend,omitempty"`

	// UseVSock allows the use of VSock communication between the Agent and containerized workloads.
	// Default: 'false'
	// +optional
	UseVSock *bool `json:"useVSock,omitempty"`
}

// AutodiscoveryConfig contains options related to Agent Autodiscovery behavior.
// +k8s:openapi-gen=true
type AutodiscoveryConfig struct {
	// ExtraIgnoreAutoConfig provides a list of integrations to add to the Agent's ignore_autoconf list.
	// Entries provided here are appended to defaults set by the Operator rather than overriding them.
	// +optional
	// +listType=set
	ExtraIgnoreAutoConfig []string `json:"extraIgnoreAutoConfig,omitempty"`
}

// DatadogCredentials is a generic structure that holds credentials to access Datadog.
// +k8s:openapi-gen=true
type DatadogCredentials struct {
	// APIKey configures your Datadog API key.
	// See also: https://app.datadoghq.com/account/settings#agent/kubernetes
	APIKey *string `json:"apiKey,omitempty"`

	// APISecret references an existing Secret which stores the API key instead of creating a new one.
	// If set, this parameter takes precedence over "APIKey".
	// +optional
	APISecret *SecretConfig `json:"apiSecret,omitempty"`

	// AppKey configures your Datadog application key.
	// If you are using features.externalMetricsServer.enabled = true, you must set
	// a Datadog application key for read access to your metrics.
	// +optional
	AppKey *string `json:"appKey,omitempty"`

	// AppSecret references an existing Secret which stores the application key instead of creating a new one.
	// If set, this parameter takes precedence over "AppKey".
	// +optional
	AppSecret *SecretConfig `json:"appSecret,omitempty"`
}

// SecretBackendRolesConfig provides configuration of the secrets Datadog agents can read for the SecretBackend feature
// +k8s:openapi-gen=true
type SecretBackendRolesConfig struct {
	// Namespace defines the namespace in which the secrets reside.
	// +required
	Namespace *string `json:"namespace,omitempty"`

	// Secrets defines the list of secrets for which a role should be created.
	// +required
	// +listType=set
	Secrets []string `json:"secrets,omitempty"`
}

// SecretBackendConfig provides configuration for the secret backend.
// +k8s:openapi-gen=true
type SecretBackendConfig struct {
	// The secret backend command to use. Datadog provides a pre-defined binary `/readsecret_multiple_providers.sh`.
	// Read more about `/readsecret_multiple_providers.sh` at https://docs.datadoghq.com/agent/configuration/secrets-management/?tab=linux#script-for-reading-from-multiple-secret-providers.
	Command *string `json:"command,omitempty"`

	// List of arguments to pass to the command (space-separated strings).
	// +optional
	Args *string `json:"args,omitempty"`

	// The command timeout in seconds.
	// Default: `30`.
	// +optional
	Timeout *int32 `json:"timeout,omitempty"`

	// The refresh interval for secrets (0 disables refreshing).
	// Default: `0`.
	// +optional
	RefreshInterval *int32 `json:"refreshInterval,omitempty"`

	// Whether to create a global permission allowing Datadog agents to read all Kubernetes secrets.
	// Default: `false`.
	// +optional
	EnableGlobalPermissions *bool `json:"enableGlobalPermissions,omitempty"`

	// The built-in secret backend type to use (e.g., `k8s.secrets`, `docker.secrets`, `aws.secrets`).
	// Alternative to Command; when Type is set, the Agent uses the built-in backend to resolve secrets.
	// Requires Agent 7.70+.
	// +optional
	Type *string `json:"type,omitempty"`

	// Additional configuration for the secret backend type.
	// +optional
	Config map[string]apiextensionsv1.JSON `json:"config,omitempty"`

	// Roles for Datadog to read the specified secrets, replacing `enableGlobalPermissions`.
	// They are defined as a list of namespace/secrets.
	// Each defined namespace needs to be present in the DatadogAgent controller using `WATCH_NAMESPACE` or `DD_AGENT_WATCH_NAMESPACE`.
	// See also: https://github.com/DataDog/datadog-operator/blob/main/docs/secret_management.md#how-to-deploy-the-agent-components-using-the-secret-backend-feature-with-datadogagent.
	// +optional
	// +listType=atomic
	Roles []*SecretBackendRolesConfig `json:"roles,omitempty"`
}

// NetworkPolicyFlavor specifies which flavor of Network Policy to use.
type NetworkPolicyFlavor string

const (
	// NetworkPolicyFlavorKubernetes refers to  `networking.k8s.io/v1/NetworkPolicy`
	NetworkPolicyFlavorKubernetes NetworkPolicyFlavor = "kubernetes"

	// NetworkPolicyFlavorCilium refers to `cilium.io/v2/CiliumNetworkPolicy`
	NetworkPolicyFlavorCilium NetworkPolicyFlavor = "cilium"
)

// NetworkPolicyConfig provides Network Policy configuration for the agents.
// +k8s:openapi-gen=true
type NetworkPolicyConfig struct {
	// Create defines whether to create a NetworkPolicy for the current deployment.
	// +optional
	Create *bool `json:"create,omitempty"`

	// Flavor defines Which network policy to use.
	// +optional
	Flavor NetworkPolicyFlavor `json:"flavor,omitempty"`

	// DNSSelectorEndpoints defines the cilium selector of the DNS server entity.
	// +optional
	// +listType=atomic
	DNSSelectorEndpoints []metav1.LabelSelector `json:"dnsSelectorEndpoints,omitempty"`
}

// LocalService provides the internal traffic policy service configuration.
// +k8s:openapi-gen=true
type LocalService struct {
	// NameOverride defines the name of the internal traffic service to target the agent running on the local node.
	// +optional
	NameOverride *string `json:"nameOverride,omitempty"`

	// ForceEnableLocalService forces the creation of the internal traffic policy service to target the agent running on the local node.
	// This parameter only applies to Kubernetes 1.21, where the feature is in alpha and is disabled by default.
	// (On Kubernetes 1.22+, the feature entered beta and the internal traffic service is created by default, so this parameter is ignored.)
	// Default: false
	// +optional
	ForceEnableLocalService *bool `json:"forceEnableLocalService,omitempty"`
}

// SeccompConfig is used to override default values for Seccomp Profile configurations.
// +k8s:openapi-gen=true
type SeccompConfig struct {
	// CustomRootPath specifies a custom Seccomp Profile root location.
	// +optional
	CustomRootPath *string `json:"customRootPath,omitempty"`

	// CustomProfile specifies a ConfigMap containing a custom Seccomp Profile.
	// ConfigMap data must either have the key `system-probe-seccomp.json` or CustomProfile.Items
	// must include a corev1.KeytoPath that maps the key to the path `system-probe-seccomp.json`.
	// +doc-gen:truncate
	// +optional
	CustomProfile *CustomConfig `json:"customProfile,omitempty"`
}

// Product defines which Datadog product(s) the CEL-based workload exclusion rules apply to.
// Use "global" to apply rules across all products, or specify individual products for granular control.
// +kubebuilder:validation:Enum:=metrics;logs;sbom;global
type Product string

const (
	ProductMetrics Product = "metrics"
	ProductLogs    Product = "logs"
	ProductSBOM    Product = "sbom"
	ProductGlobal  Product = "global"
)

type CelWorkloadExcludeRules struct {
	// Containers exclude rule
	// +optional
	Containers []string `json:"containers,omitempty"`

	// Pods exclude rule
	// +optional
	Pods []string `json:"pods,omitempty"`

	// KubeServices exclude rule
	// +optional
	KubeServices []string `json:"kube_services,omitempty"`

	// KubeEndpoints exclude rule
	// +optional
	KubeEndpoints []string `json:"kube_endpoints,omitempty"`

	// Processes exclude rule
	// +optional
	Processes []string `json:"processes,omitempty"`
}

// CelWorkloadExcludeConfig configures CEL-based filtering to exclude specific workloads
// from Agent collection.
// +k8s:openapi-gen=true
type CelWorkloadExcludeConfig struct {
	// Products specifies which products these exclusion rules apply to.
	// +listType=atomic
	Products []Product `json:"products,omitempty"`

	// Rules defines the CEL expressions used to identify workloads to exclude.
	Rules *CelWorkloadExcludeRules `json:"rules,omitempty"`
}

// AgentConfigFileName is the list of known Agent config files
type AgentConfigFileName string

const (
	// AgentGeneralConfigFile is the name of the main Agent config file
	AgentGeneralConfigFile AgentConfigFileName = "datadog.yaml"
	// SystemProbeConfigFile is the name of the of System Probe config file
	SystemProbeConfigFile AgentConfigFileName = "system-probe.yaml"
	// SecurityAgentConfigFile is the name of the Security Agent config file
	SecurityAgentConfigFile AgentConfigFileName = "security-agent.yaml"
	// ClusterAgentConfigFile is the name of the Cluster Agent config file
	ClusterAgentConfigFile AgentConfigFileName = "datadog-cluster.yaml"
)

// DatadogAgentComponentOverride is the generic description equivalent to a subset of the PodTemplate for a component.
type DatadogAgentComponentOverride struct {
	// Name overrides the default name for the resource
	// +optional
	Name *string `json:"name,omitempty"`

	// Number of the replicas.
	// Not applicable for a DaemonSet deployment
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`

	// Set CreatePodDisruptionBudget to true to create a PodDisruptionBudget for this component.
	// Not applicable for the Node Agent. A Cluster Agent PDB is set with 1 minimum available pod, and a Cluster Checks Runner PDB is set with 1 maximum unavailable pod.
	// +optional
	CreatePodDisruptionBudget *bool `json:"createPodDisruptionBudget,omitempty"`

	// Set CreateRbac to false to prevent automatic creation of Role/ClusterRole for this component
	// +optional
	CreateRbac *bool `json:"createRbac,omitempty"`

	// Sets the ServiceAccount used by this component.
	// Ignored if the field CreateRbac is true.
	// +optional
	ServiceAccountName *string `json:"serviceAccountName,omitempty"`

	// Sets the ServiceAccountAnnotations used by this component.
	// +optional
	ServiceAccountAnnotations map[string]string `json:"serviceAccountAnnotations,omitempty"`

	// The container image of the different components (Datadog Agent, Cluster Agent, Cluster Check Runner).
	// +optional
	Image *AgentImageConfig `json:"image,omitempty"`

	// Specify additional environment variables for all containers in this component
	// Priority is Container > Component.
	// See also: https://docs.datadoghq.com/agent/kubernetes/?tab=helm#environment-variables
	//
	// +optional
	// +listType=map
	// +listMapKey=name
	Env []corev1.EnvVar `json:"env,omitempty" patchMergeKey:"name" patchStrategy:"merge"`

	// EnvFrom specifies the ConfigMaps and Secrets to expose as environment variables.
	// Priority is env > envFrom.
	// +optional
	EnvFrom []corev1.EnvFromSource `json:"envFrom,omitempty"`

	// CustomConfigurations specifies custom contents for `datadog.yaml`, `datadog-cluster.yaml`, `security-agent.yaml`, and `system-probe.yaml`.
	// Each provided file replaces the corresponding default file from the Agent image without merging.
	// Agent settings provided through environment variables take precedence over these files.
	// +doc-gen:truncate
	// +optional
	CustomConfigurations map[AgentConfigFileName]CustomConfig `json:"customConfigurations,omitempty"`

	// Confd configuration allowing to specify config files for custom checks placed under /etc/datadog-agent/conf.d/.
	// See https://docs.datadoghq.com/agent/guide/agent-configuration-files/?tab=agentv6 for more details.
	// +doc-gen:truncate
	// +optional
	ExtraConfd *MultiCustomConfig `json:"extraConfd,omitempty"`

	// Checksd configuration allowing to specify custom checks placed under /etc/datadog-agent/checks.d/
	// See https://docs.datadoghq.com/agent/guide/agent-configuration-files/?tab=agentv6 for more details.
	// +doc-gen:truncate
	// +optional
	ExtraChecksd *MultiCustomConfig `json:"extraChecksd,omitempty"`

	// CELWorkloadExclude enables excluding workloads from monitoring using Common Expression Language (CEL).
	// See https://docs.datadoghq.com/containers/guide/container-discovery-management
	// (Requires Agent 7.73+ and Cluster Agent 7.73+)
	// +optional
	// +listType=atomic
	CELWorkloadExclude []CelWorkloadExcludeConfig `json:"celWorkloadExclude,omitempty"`

	// Configure the basic configurations for each Agent container. Valid Agent container names are:
	// `agent`, `cluster-agent`, `init-config`, `init-volume`, `process-agent`, `seccomp-setup`,
	// `security-agent`, `system-probe`, and `trace-agent`.
	// +optional
	Containers map[common.AgentContainerName]*DatadogAgentGenericContainer `json:"containers,omitempty"`

	// Specify additional volumes in the different components (Datadog Agent, Cluster Agent, Cluster Check Runner).
	// +optional
	// +listType=map
	// +listMapKey=name
	Volumes []corev1.Volume `json:"volumes,omitempty"`

	// Pod-level SecurityContext.
	// +doc-gen:link=https://kubernetes.io/docs/tasks/configure-pod-container/security-context/
	// +optional
	SecurityContext *corev1.PodSecurityContext `json:"securityContext,omitempty"`

	// If specified, indicates the pod's priority. "system-node-critical" and "system-cluster-critical"
	// are two special keywords which indicate the highest priorities with the former being the highest priority.
	// Any other name must be defined by creating a PriorityClass object with that name. If not specified,
	// the pod priority is default, or zero if there is no default.
	PriorityClassName *string `json:"priorityClassName,omitempty"`

	// If specified, indicates the pod's RuntimeClass kubelet should use to run the pod.
	// If the named RuntimeClass does not exist, or the CRI cannot run the corresponding handler, the pod enters the Failed terminal phase.
	// If no runtimeClassName is specified, the default RuntimeHandler is used, which is equivalent to the behavior when the RuntimeClass feature is disabled.
	// +optional
	RuntimeClassName *string `json:"runtimeClassName,omitempty"`

	// If specified, the pod's scheduling constraints.
	// +doc-gen:link=https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#affinity-and-anti-affinity
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`

	// Set DNS policy for the pod.
	// Defaults to "ClusterFirst".
	// Valid values are 'ClusterFirstWithHostNet', 'ClusterFirst', 'Default' or 'None'.
	// DNS parameters given in DNSConfig will be merged with the policy selected with DNSPolicy.
	// To have DNS options set along with hostNetwork, you have to specify DNS policy
	// explicitly to 'ClusterFirstWithHostNet'.
	// +doc-gen:link=https://kubernetes.io/docs/concepts/services-networking/dns-pod-service/#pod-s-dns-config
	// +optional
	DNSPolicy *corev1.DNSPolicy `json:"dnsPolicy,omitempty"`

	// Specifies the DNS parameters of a pod.
	// Parameters specified here will be merged to the generated DNS
	// configuration based on DNSPolicy.
	// +doc-gen:link=https://kubernetes.io/docs/concepts/services-networking/dns-pod-service/#pod-s-dns-config
	// +optional
	DNSConfig *corev1.PodDNSConfig `json:"dnsConfig,omitempty"`

	// A map of key-value pairs. For this pod to run on a specific node, the node must have these key-value pairs as labels.
	// See https://kubernetes.io/docs/concepts/configuration/assign-pod-node/
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// The deployment strategy to use to replace existing pods with new ones.
	// +doc-gen:link=https://kubernetes.io/docs/concepts/workloads/controllers/deployment/#updating-a-deployment https://kubernetes.io/docs/concepts/workloads/controllers/daemonset/#updating-a-daemonset
	// +optional
	UpdateStrategy *common.UpdateStrategy `json:"updateStrategy,omitempty"`

	// Configure the component tolerations.
	// +optional
	// +doc-gen:link=https://kubernetes.io/docs/concepts/scheduling-eviction/taint-and-toleration/
	// +listType=atomic
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// Annotations provide annotations that are added to the different component (Datadog Agent, Cluster Agent, Cluster Check Runner) pods.
	Annotations map[string]string `json:"annotations,omitempty"`

	// AdditionalLabels provide labels that are added to the different component (Datadog Agent, Cluster Agent, Cluster Check Runner) pods.
	//+mapType=granular
	Labels map[string]string `json:"labels,omitempty"`

	// Host networking requested for this pod. Use the host's network namespace.
	// +optional
	HostNetwork *bool `json:"hostNetwork,omitempty"`

	// Use the host's PID namespace.
	// +optional
	HostPID *bool `json:"hostPID,omitempty"`

	// Disabled force disables a component.
	// +optional
	Disabled *bool `json:"disabled,omitempty"`

	// TopologySpreadConstraints describes how a group of pods ought to spread across topology
	// domains. Scheduler will schedule pods in a way which abides by the constraints.
	// All topologySpreadConstraints are ANDed.
	// +doc-gen:link=https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#topologyspreadconstraint
	// +optional
	// +listType=map
	// +listMapKey=topologyKey
	// +listMapKey=whenUnsatisfiable
	TopologySpreadConstraints []corev1.TopologySpreadConstraint `json:"topologySpreadConstraints,omitempty"`
}

// DatadogAgentGenericContainer is the generic structure describing any container's common configuration.
// +k8s:openapi-gen=true
type DatadogAgentGenericContainer struct {
	// Name of the container that is overridden
	//+optional
	Name *string `json:"name,omitempty"`

	// LogLevel sets logging verbosity (overrides global setting).
	// Valid log levels are: trace, debug, info, warn, error, critical, and off.
	// Default: 'info'
	// +optional
	LogLevel *string `json:"logLevel,omitempty"`

	// Specify additional ports to be exposed by the container. Not specifying a port here
	// DOES NOT prevent that port from being exposed.
	// See https://pkg.go.dev/k8s.io/api/core/v1#Container documentation for more details.
	// +doc-gen:truncate
	// +optional
	// +listType=atomic
	Ports []corev1.ContainerPort `json:"ports,omitempty"`

	// Specify additional environment variables in the container.
	// See also: https://docs.datadoghq.com/agent/kubernetes/?tab=helm#environment-variables
	//
	// +optional
	// +listType=map
	// +listMapKey=name
	Env []corev1.EnvVar `json:"env,omitempty"`

	// Specify additional volume mounts in the container.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +listMapKey=mountPath
	VolumeMounts []corev1.VolumeMount `json:"volumeMounts,omitempty"`

	// Specify the Request and Limits of the pods
	// To get guaranteed QoS class, specify requests and limits equal.
	// See also: http://kubernetes.io/docs/user-guide/compute-resources/
	// +doc-gen:link=https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// Command allows the specification of a custom entrypoint for container
	// +listType=atomic
	Command []string `json:"command,omitempty"`

	// Args allows the specification of extra args to the `Command` parameter
	// +listType=atomic
	Args []string `json:"args,omitempty"`

	// HealthPort of the container for the internal liveness probe.
	// The liveness, readiness and startup probes that use the default health port, or that set
	// no handler, are moved to this port. A probe that sets its own handler keeps its port.
	// +optional
	HealthPort *int32 `json:"healthPort,omitempty"`

	// Configure the Readiness Probe of the container
	// +doc-gen:link=https://kubernetes.io/docs/tasks/configure-pod-container/configure-liveness-readiness-startup-probes/
	// +optional
	ReadinessProbe *corev1.Probe `json:"readinessProbe,omitempty"`

	// Configure the Liveness Probe of the container
	// +doc-gen:link=https://kubernetes.io/docs/tasks/configure-pod-container/configure-liveness-readiness-startup-probes/
	// +optional
	LivenessProbe *corev1.Probe `json:"livenessProbe,omitempty"`

	// Configure the Startup Probe of the container
	// +doc-gen:link=https://kubernetes.io/docs/tasks/configure-pod-container/configure-liveness-readiness-startup-probes/
	// +optional
	StartupProbe *corev1.Probe `json:"startupProbe,omitempty"`

	// Container-level SecurityContext.
	// +doc-gen:link=https://kubernetes.io/docs/tasks/configure-pod-container/security-context/
	// +optional
	SecurityContext *corev1.SecurityContext `json:"securityContext,omitempty"`

	// Seccomp configurations to override Operator actions. For all other Seccomp Profile manipulation,
	// use SecurityContext.
	// +doc-gen:link=https://kubernetes.io/docs/tasks/configure-pod-container/security-context/#seccomp
	// +optional
	SeccompConfig *SeccompConfig `json:"seccompConfig,omitempty"`

	// AppArmorProfileName specifies an apparmor profile.
	// +optional
	AppArmorProfileName *string `json:"appArmorProfileName,omitempty"`
}

type ContainerStrategyType string

const (
	// OptimizedContainerStrategy indicates multiple Agent containers with one process per
	// container (default)
	OptimizedContainerStrategy ContainerStrategyType = "optimized"
	// SingleContainerStrategy indicates a single Agent container with multiple (unprivileged)
	// processes in one container
	SingleContainerStrategy ContainerStrategyType = "single"
)

// FIPSConfig contains the FIPS configuration.
// +k8s:openapi-gen=true
type FIPSConfig struct {
	// Enable FIPS sidecar.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// The container image of the FIPS sidecar.
	// +optional
	Image *AgentImageConfig `json:"image,omitempty"`
	// Set the local IP address.
	// Default: `127.0.0.1`
	// +optional
	LocalAddress *string `json:"localAddress,omitempty"`
	// Port specifies which port is used by the containers to communicate to the FIPS sidecar.
	// Default: 9803
	// +optional
	Port *int32 `json:"port,omitempty"`
	// PortRange specifies the number of ports used.
	// Default: 15
	// +optional
	PortRange *int32 `json:"portRange,omitempty"`
	// Resources is the requests and limits for the FIPS sidecar container.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`
	// UseHTTPS enables HTTPS.
	// Default: false
	// +optional
	UseHTTPS *bool `json:"useHTTPS,omitempty"`
	// CustomFIPSConfig configures a custom configMap to provide the FIPS configuration.
	// Specify custom contents for the FIPS proxy sidecar container config
	// (/etc/datadog-fips-proxy/datadog-fips-proxy.cfg). If empty, the default FIPS
	// proxy sidecar container config is used.
	// +optional
	CustomFIPSConfig *CustomConfig `json:"customFIPSConfig,omitempty"`
}

// RemoteConfigConfiguration stores the configuration received from RemoteConfig.
// +k8s:openapi-gen=true
type RemoteConfigConfiguration struct {
	Features *DatadogFeatures `json:"features,omitempty"`
}

// ExperimentPhase is the lifecycle phase of a Fleet Automation experiment.
// +kubebuilder:validation:Enum=running;terminated;promoted;aborted
type ExperimentPhase string

const (
	// ExperimentPhaseRunning is set by the reconciler when it processes a start signal.
	ExperimentPhaseRunning ExperimentPhase = "running"
	// ExperimentPhaseTerminated is set by the reconciler after restoring the previous spec,
	// either due to an explicit rollback signal or a timeout. The TerminationReason field
	// distinguishes the cause.
	ExperimentPhaseTerminated ExperimentPhase = "terminated"
	// ExperimentPhasePromoted is set by the reconciler when a promote signal is processed.
	ExperimentPhasePromoted ExperimentPhase = "promoted"
	// ExperimentPhaseAborted is set by the reconciler when a manual spec change is detected during a running experiment.
	ExperimentPhaseAborted ExperimentPhase = "aborted"
)

// Experiment signal values written to the AnnotationExperimentSignal annotation.
const (
	// ExperimentSignalStart requests a new experiment to begin.
	ExperimentSignalStart = "start"
	// ExperimentSignalRollback requests the current experiment to roll back.
	ExperimentSignalRollback = "rollback"
	// ExperimentSignalPromote requests the current experiment to be promoted.
	ExperimentSignalPromote = "promote"
)

// ExperimentTerminationReason distinguishes why a terminal experiment ended.
// +kubebuilder:validation:Enum=stopped;timed_out;manual_spec_change;baseline_missing;baseline_not_found
type ExperimentTerminationReason string

const (
	// ExperimentTerminationReasonStopped means an explicit Fleet rollback completed.
	ExperimentTerminationReasonStopped ExperimentTerminationReason = "stopped"
	// ExperimentTerminationReasonTimedOut means an automatic timeout rollback completed.
	ExperimentTerminationReasonTimedOut ExperimentTerminationReason = "timed_out"
	// ExperimentTerminationReasonManualSpecChange means the live DDA no longer
	// matches the experiment checkpoint, so the user edit stands.
	ExperimentTerminationReasonManualSpecChange ExperimentTerminationReason = "manual_spec_change"
	// ExperimentTerminationReasonBaselineMissing means no checkpoint was
	// recorded, usually old in-flight preview state or a malformed start signal.
	ExperimentTerminationReasonBaselineMissing ExperimentTerminationReason = "baseline_missing"
	// ExperimentTerminationReasonBaselineNotFound means a checkpoint was
	// recorded, but the named owned ControllerRevision is absent from the API server.
	ExperimentTerminationReasonBaselineNotFound ExperimentTerminationReason = "baseline_not_found"
)

// ExperimentCheckpoint is recorded exactly once when an experiment enters
// phase=running. Both fields are required when the checkpoint is present, so
// that "half a checkpoint" is never a valid in-flight state.
// +k8s:openapi-gen=true
type ExperimentCheckpoint struct {
	// RollbackTargetRevision is the pre-experiment baseline ControllerRevision.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	RollbackTargetRevision string `json:"rollbackTargetRevision"`

	// ExpectedSpecHash is sha256 hex over the canonical revision snapshot of
	// the raw experiment spec plus selected raw Datadog annotations.
	// +kubebuilder:validation:Pattern=`^[a-f0-9]{64}$`
	ExpectedSpecHash string `json:"expectedSpecHash"`
}

// ExperimentStatus defines the state of a Fleet Automation experiment.
// +k8s:openapi-gen=true
type ExperimentStatus struct {
	// Phase is the current state of the experiment.
	// +optional
	Phase ExperimentPhase `json:"phase,omitempty"`
	// ID is the RC task ID that triggered this experiment state.
	// +optional
	ID string `json:"id,omitempty"`
	// StartedAt is the wall-clock time at which the experiment first
	// transitioned to phase=Running. Used as the anchor for the
	// experiment timeout. Decoupled from ControllerRevision metadata so
	// the timeout decision does not depend on revision creation
	// timestamps (which can be stale for re-used revisions).
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// StartTaskID is the Fleet Automation task identifier that drove the
	// transition into phase=Running. Captured from the daemon's pending
	// annotations and preserved across daemon restarts. On local timeout
	// the daemon uses it to report TaskState_ERROR for the original start
	// task, so Fleet Automation gets an explicit terminal failure tied to
	// the task it sent rather than inferring termination from a cleared
	// experimentConfigVersion.
	// +optional
	StartTaskID string `json:"startTaskID,omitempty"`
	// TerminationReason records why a terminal experiment ended.
	// Set when Phase is "terminated" or "aborted" and a cause should be reported.
	// +optional
	TerminationReason ExperimentTerminationReason `json:"terminationReason,omitempty"`
	// Checkpoint holds the baseline and expected live experiment snapshot.
	// Required while Phase is "running"; retained on terminal phases for audit.
	// +optional
	Checkpoint *ExperimentCheckpoint `json:"checkpoint,omitempty"`
}

// DatadogAgentStatus defines the observed state of DatadogAgent.
// +k8s:openapi-gen=true
type DatadogAgentStatus struct {
	// Conditions Represents the latest available observations of a DatadogAgent's current state.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions"`
	// The actual state of the Agent as a DaemonSet.
	// +optional
	// +listType=atomic
	AgentList []*DaemonSetStatus `json:"agentList,omitempty"`
	// The combined actual state of all Agents as DaemonSets.
	// +optional
	Agent *DaemonSetStatus `json:"agent,omitempty"`
	// The actual state of the Cluster Agent as a deployment.
	// +optional
	ClusterAgent *DeploymentStatus `json:"clusterAgent,omitempty"`
	// The actual state of the Cluster Checks Runner as a deployment.
	// +optional
	ClusterChecksRunner *DeploymentStatus `json:"clusterChecksRunner,omitempty"`
	// The actual state of the OTel Agent Gateway as a deployment.
	// +optional
	OtelAgentGateway *DeploymentStatus `json:"otelAgentGateway,omitempty"`
	// RemoteConfigConfiguration stores the configuration received from RemoteConfig.
	// +optional
	RemoteConfigConfiguration *RemoteConfigConfiguration `json:"remoteConfigConfiguration,omitempty"`
	// Experiment tracks the state of an active or recent Fleet Automation experiment.
	// +optional
	Experiment *ExperimentStatus `json:"experiment,omitempty"`
	// ClusterProvider is the detected (or user-specified) cluster provider used to
	// apply provider-specific configuration (e.g. control plane monitoring). Empty
	// means no provider was detected or configured.
	// +optional
	ClusterProvider string `json:"clusterProvider,omitempty"`
	// CurrentRevision names the ControllerRevision that snapshots the currently
	// observed raw DatadogAgent spec plus selected Datadog annotations.
	// +optional
	CurrentRevision string `json:"currentRevision,omitempty"`
	// CurrentRevisionObservedGeneration records the metadata.generation for which
	// CurrentRevision is valid.
	// +optional
	// +kubebuilder:validation:Minimum=0
	CurrentRevisionObservedGeneration int64 `json:"currentRevisionObservedGeneration,omitempty"`
	// CurrentRevisionObservedAnnotationsHash records DatadogAnnotationsHash over
	// the annotations that participate in the revision snapshot. Generation does
	// not change for metadata-only updates, so this closes annotation-only races.
	// +optional
	// +kubebuilder:validation:Pattern=`^[a-f0-9]{64}$`
	CurrentRevisionObservedAnnotationsHash string `json:"currentRevisionObservedAnnotationsHash,omitempty"`
}

// DatadogAgent defines Agent configuration, see reference https://github.com/DataDog/datadog-operator/blob/main/docs/configuration.v2alpha1.md
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:storageversion
// +kubebuilder:resource:path=datadogagents,shortName=dd
// +kubebuilder:printcolumn:name="agent",type="string",JSONPath=".status.agent.status"
// +kubebuilder:printcolumn:name="cluster-agent",type="string",JSONPath=".status.clusterAgent.status"
// +kubebuilder:printcolumn:name="cluster-checks-runner",type="string",JSONPath=".status.clusterChecksRunner.status"
// +kubebuilder:printcolumn:name="age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="experiment-phase",type="string",JSONPath=".status.experiment.phase",priority=1
// +k8s:openapi-gen=true
// +genclient
type DatadogAgent struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DatadogAgentSpec   `json:"spec,omitempty"`
	Status DatadogAgentStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// DatadogAgentList contains a list of DatadogAgent.
type DatadogAgentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DatadogAgent `json:"items"`
}

func init() {
	SchemeBuilder.Register(&DatadogAgent{}, &DatadogAgentList{})
}
