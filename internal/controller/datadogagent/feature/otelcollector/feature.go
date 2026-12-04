package otelcollector

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/otelcollector/defaultconfig"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/configmap"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/volume"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

const (
	otelAgentMinVersion             = "7.67.0-0"
	otelAgentOverrideImageNameField = "override.nodeAgent.image.name"
	otelAgentFullImageExample       = "gcr.io/datadoghq/agent:7.72.1-full"
	otelAgentVersionExample         = "7.72.1"
	otelAgentVersionWithFullExample = "7.72.1-full"
	otelAgentMinVersionForDisplay   = "7.67.0"
	// otlpHTTPExporterMinVersion is the first Agent version bundling OTel Collector v0.144.0,
	// which renamed the `otlphttp` exporter to `otlp_http`.
	otlpHTTPExporterMinVersion = "7.76.0-0"
)

var errIncompatibleImage = errors.New("incompatible OTel Agent image")

func init() {
	err := feature.Register(feature.OtelAgentIDType, buildOtelCollectorFeature)
	if err != nil {
		panic(err)
	}
	err = feature.RegisterDDASharedDependencies(feature.OtelAgentIDType, applyOTelCollectorDDASharedDependencies)
	if err != nil {
		panic(err)
	}
}

func buildOtelCollectorFeature(options *feature.Options) feature.Feature {
	otelCollectorFeat := &otelCollectorFeature{}

	if options != nil {
		otelCollectorFeat.logger = options.Logger
	}

	return otelCollectorFeat
}

type otelCollectorFeature struct {
	customConfig    *v2alpha1.CustomConfig
	owner           metav1.Object
	spec            *v2alpha1.DatadogAgentSpec
	configMapName   string
	ports           []*corev1.ContainerPort
	coreAgentConfig coreAgentConfig

	incompatibleImage bool
	otelAgentVersion  string

	otelGatewayEnabled bool

	logger logr.Logger
}

type coreAgentConfig struct {
	extensionTimeout *int
	extensionURL     *string
	enabled          *bool
}

func (o *otelCollectorFeature) ID() feature.IDType {
	return feature.OtelAgentIDType
}

func (o *otelCollectorFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ *v2alpha1.RemoteConfigConfiguration) feature.RequiredComponents {
	imageOverride := common.AgentImageConfigForComponentSpec(ddaSpec, v2alpha1.NodeAgentComponentName)
	agentVersion := common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName)
	if otelCollectorRequiresNewerAgent(imageOverride, agentVersion) {
		o.incompatibleImage = true
		o.logger.Error(errIncompatibleImage,
			fmt.Sprintf("OTel Agent Standalone requires Agent version %s or higher. Either update the Agent version to %s+, or override the Agent image by setting %s to a fully qualified image name with the -full tag (e.g., %s)",
				otelAgentMinVersionForDisplay, otelAgentMinVersionForDisplay, otelAgentOverrideImageNameField, otelAgentFullImageExample),
			"current_version", agentVersion)
		return feature.RequiredComponents{}
	}

	if otelCollectorRejectsFullTag(imageOverride) {
		o.incompatibleImage = true
		o.logger.Error(errIncompatibleImage,
			fmt.Sprintf("OTel Agent Standalone does not support the -full tag. Either remove the -full suffix from the Agent tag (e.g., use %s instead of %s), or override the Agent image by setting %s to a fully qualified image name (e.g., %s)",
				otelAgentVersionExample, otelAgentVersionWithFullExample, otelAgentOverrideImageNameField, otelAgentFullImageExample),
			"current_version", imageOverride.Tag)
		return feature.RequiredComponents{}
	}

	o.owner = dda
	o.spec = ddaSpec
	// The experimental image-override-config annotation can pin the otel-agent container to a
	// different image than the Node Agent, so derive the collector version from its effective image.
	o.otelAgentVersion = experimental.ResolveComponentContainerVersion(dda, ddaSpec, v2alpha1.NodeAgentComponentName, apicommon.OtelAgent)
	if ddaSpec.Features.OtelCollector.Conf != nil {
		o.customConfig = ddaSpec.Features.OtelCollector.Conf
	}
	o.configMapName = constants.GetConfName(dda, o.customConfig, defaultOTelAgentConf)

	if ddaSpec.Features.OtelCollector.CoreConfig != nil {
		o.coreAgentConfig.enabled = ddaSpec.Features.OtelCollector.CoreConfig.Enabled
		o.coreAgentConfig.extensionTimeout = ddaSpec.Features.OtelCollector.CoreConfig.ExtensionTimeout
		o.coreAgentConfig.extensionURL = ddaSpec.Features.OtelCollector.CoreConfig.ExtensionURL
	}

	if len(ddaSpec.Features.OtelCollector.Ports) == 0 {
		o.ports = []*corev1.ContainerPort{
			{
				Name:          "otel-http",
				ContainerPort: 4318,
				HostPort:      4318,
				Protocol:      corev1.ProtocolTCP,
			},
			{
				Name:          "otel-grpc",
				ContainerPort: 4317,
				HostPort:      4317,
				Protocol:      corev1.ProtocolTCP,
			},
		}
	} else {
		o.ports = ddaSpec.Features.OtelCollector.Ports
	}

	var reqComp feature.RequiredComponents
	if apiutils.BoolValue(ddaSpec.Features.OtelCollector.Enabled) {
		reqComp = feature.RequiredComponents{
			Agent: feature.RequiredComponent{
				IsRequired: new(true),
				Containers: []apicommon.AgentContainerName{
					apicommon.CoreAgentContainerName,
					apicommon.OtelAgent,
				},
			},
		}

	}

	if ddaSpec.Features.OtelAgentGateway != nil {
		o.otelGatewayEnabled = apiutils.BoolValue(ddaSpec.Features.OtelAgentGateway.Enabled)
	}

	return reqComp
}

func (o *otelCollectorFeature) buildOTelAgentCoreConfigMap() (*corev1.ConfigMap, error) {
	if o.customConfig != nil && o.customConfig.ConfigData != nil {
		cm, err := configmap.BuildConfigMapConfigData(o.owner.GetNamespace(), o.customConfig.ConfigData, o.configMapName, otelConfigFileName)
		if err != nil {
			return nil, err
		}

		return cm, nil
	}
	return nil, nil
}

func (o *otelCollectorFeature) ManageDependencies(managers feature.ResourceManagers) error {
	if o.incompatibleImage {
		return errIncompatibleImage
	}
	// check if an otel collector config was provided. If not, use default.
	if o.customConfig == nil {
		o.customConfig = &v2alpha1.CustomConfig{}
	}

	grpcPort := 4317
	httpPort := 4318
	for _, port := range o.ports {
		if port.Name == "otel-grpc" {
			grpcPort = int(port.ContainerPort)
		}
		if port.Name == "otel-http" {
			httpPort = int(port.ContainerPort)
		}
	}

	if o.customConfig.ConfigData == nil && o.customConfig.ConfigMap == nil {
		var defaultConfig string
		if o.otelGatewayEnabled {
			defaultConfig = defaultconfig.DefaultOtelCollectorConfigInGateway(o.owner.GetName(), otlpHTTPExporterName(o.otelAgentVersion))
		} else {
			defaultConfig = defaultconfig.DefaultOtelCollectorConfig
		}
		if grpcPort != 4317 {
			defaultConfig = strings.Replace(defaultConfig, "4317", strconv.Itoa(grpcPort), 1)
		}
		if httpPort != 4318 {
			defaultConfig = strings.Replace(defaultConfig, "4318", strconv.Itoa(httpPort), 1)
		}
		o.customConfig.ConfigData = &defaultConfig
	}

	// create configMap if customConfig is provided
	configMap, err := o.buildOTelAgentCoreConfigMap()
	if err != nil {
		return err
	}

	if configMap != nil {
		if err := managers.Store().AddOrUpdate(kubernetes.ConfigMapKind, configMap); err != nil {
			return err
		}
	}

	return nil
}

func applyOTelCollectorDDASharedDependencies(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ metav1.Object, ddaiSpec *v2alpha1.DatadogAgentSpec, managers feature.ResourceManagers) error {
	ports := otelCollectorLocalAgentServicePorts(ddaiSpec)
	if len(ports) == 0 || !featureutils.ShouldCreateLocalAgentService(ddaSpec, managers.Store().GetPlatformInfo()) {
		return nil
	}

	serviceInternalTrafficPolicy := corev1.ServiceInternalTrafficPolicyLocal
	return managers.ServiceManager().AddService(
		constants.GetLocalAgentServiceName(dda.GetName(), ddaSpec),
		dda.GetNamespace(),
		common.GetAgentLocalServiceSelector(dda),
		ports,
		&serviceInternalTrafficPolicy,
	)
}

func otelCollectorLocalAgentServicePorts(ddaiSpec *v2alpha1.DatadogAgentSpec) []corev1.ServicePort {
	if ddaiSpec == nil ||
		ddaiSpec.Features == nil ||
		ddaiSpec.Features.OtelCollector == nil ||
		!apiutils.BoolValue(ddaiSpec.Features.OtelCollector.Enabled) ||
		!otelCollectorSupportsAgentImage(ddaiSpec) {
		return nil
	}

	grpcPort := 4317
	httpPort := 4318
	for _, port := range ddaiSpec.Features.OtelCollector.Ports {
		if port.Name == "otel-grpc" {
			grpcPort = int(port.ContainerPort)
		}
		if port.Name == "otel-http" {
			httpPort = int(port.ContainerPort)
		}
	}

	return []corev1.ServicePort{
		{
			Name:        "otlpgrpcport",
			Port:        int32(grpcPort),
			Protocol:    corev1.ProtocolTCP,
			TargetPort:  intstr.FromInt(grpcPort),
			AppProtocol: ptr.To(common.KubernetesAppProtocolH2C),
		},
		{
			Name:       "otlphttpport",
			Port:       int32(httpPort),
			Protocol:   corev1.ProtocolTCP,
			TargetPort: intstr.FromInt(httpPort),
		},
	}
}

func otelCollectorSupportsAgentImage(ddaSpec *v2alpha1.DatadogAgentSpec) bool {
	imageOverride := common.AgentImageConfigForComponentSpec(ddaSpec, v2alpha1.NodeAgentComponentName)
	agentVersion := common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName)
	return !otelCollectorRequiresNewerAgent(imageOverride, agentVersion) &&
		!otelCollectorRejectsFullTag(imageOverride)
}

func otelCollectorRequiresNewerAgent(imageOverride *v2alpha1.AgentImageConfig, agentVersion string) bool {
	return (imageOverride == nil || imageOverride.Name == "") &&
		!utils.IsAboveMinVersion(agentVersion, otelAgentMinVersion, new(true))
}

// otlpHTTPExporterName returns the OTLP/HTTP exporter type to use in the default gateway config:
// `otlp_http` for Agent 7.76.0+ (and unparseable versions, e.g. custom images), and the deprecated
// `otlphttp` alias for older Agents whose OTel Collector doesn't know the new name.
func otlpHTTPExporterName(agentVersion string) string {
	if utils.IsAboveMinVersion(agentVersion, otlpHTTPExporterMinVersion, nil) {
		return defaultconfig.OTLPHTTPExporterName
	}
	return defaultconfig.DeprecatedOTLPHTTPExporterName
}

func otelCollectorRejectsFullTag(imageOverride *v2alpha1.AgentImageConfig) bool {
	return imageOverride != nil && imageOverride.Name == "" && strings.HasSuffix(imageOverride.Tag, images.FullTagSuffix)
}

func (o *otelCollectorFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	return nil
}

func (o *otelCollectorFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	if o.incompatibleImage {
		return errIncompatibleImage
	}

	var vol corev1.Volume
	if o.customConfig != nil && o.customConfig.ConfigMap != nil {
		// Custom config is referenced via ConfigMap
		vol = volume.GetVolumeFromConfigMap(
			o.customConfig.ConfigMap,
			o.configMapName,
			otelAgentVolumeName,
		)
	} else {
		// Otherwise, configMap was created in ManageDependencies (whether from CustomConfig.ConfigData or using defaults, so mount default volume)
		vol = volume.GetBasicVolume(o.configMapName, otelAgentVolumeName)
	}

	// create volume
	managers.Volume().AddVolume(&vol)
	commands := []string{}
	if o.customConfig != nil && o.customConfig.ConfigMap != nil && len(o.customConfig.ConfigMap.Items) > 0 {
		for _, item := range o.customConfig.ConfigMap.Items {
			commands = append(commands, otelConfigPath+"/"+item.Path)
		}
		volMount := corev1.VolumeMount{
			Name:      otelAgentVolumeName,
			MountPath: otelConfigPath,
			ReadOnly:  true,
		}
		managers.VolumeMount().AddVolumeMountToContainer(&volMount, apicommon.OtelAgent)

	} else {
		// This part in used in three paths:
		// - no conf.ConfigMap.Items provided, but conf.ConfigMap.Name provided. We assume only one item/ name otel-config.yaml
		// - when configData is used
		// - when no config is passed (we use DefaultOtelCollectorConfig)
		commands = append(commands, otelConfigPath+"/"+otelConfigFileName)
		volMount := corev1.VolumeMount{
			Name:      otelAgentVolumeName,
			MountPath: otelConfigPath,
			ReadOnly:  true,
		}
		managers.VolumeMount().AddVolumeMountToContainer(&volMount, apicommon.OtelAgent)
	}

	// Add config to otel-agent container command
	for id, container := range managers.PodTemplateSpec().Spec.Containers {
		if container.Name == "otel-agent" {
			for _, command := range commands {
				managers.PodTemplateSpec().Spec.Containers[id].Args = append(managers.PodTemplateSpec().Spec.Containers[id].Args,
					"--config="+command,
				)
			}

		}
	}

	// add ports
	for _, port := range o.ports {
		// bind container port to host port.
		port.HostPort = port.ContainerPort
		managers.Port().AddPortToContainer(apicommon.OtelAgent, port)
	}

	// agent_ipc env vars for config sync with the core agent, required to fetch
	// the API key when a secrets backend is used. User-provided values win.
	agentIpcEnvVars := featureutils.AgentIPCConfigSyncEnvVars(o.spec)
	// don't set env var if it was already set by user.
	mergeFunc := func(current, newEnv *corev1.EnvVar) (*corev1.EnvVar, error) {
		return current, nil
	}
	for _, container := range []apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.OtelAgent} {
		for _, envVar := range agentIpcEnvVars {
			managers.EnvVar().AddEnvVarToContainerWithMergeFunc(container, envVar, mergeFunc)
		}
	}

	var enableEnvVar *corev1.EnvVar
	if o.coreAgentConfig.enabled != nil {
		if *o.coreAgentConfig.enabled {
			// only need to set env var if true, as it will default to false.
			enableEnvVar = &corev1.EnvVar{
				Name:  DDOtelCollectorCoreConfigEnabled,
				Value: apiutils.BoolToString(o.coreAgentConfig.enabled),
			}
			managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.OtelAgent}, enableEnvVar)
		}
	} else {
		managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.OtelAgent}, &corev1.EnvVar{
			Name:  DDOtelCollectorCoreConfigEnabled,
			Value: "true",
		})
	}

	if o.coreAgentConfig.extensionTimeout != nil {
		managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName}, &corev1.EnvVar{
			Name:  DDOtelCollectorCoreConfigExtensionTimeout,
			Value: strconv.Itoa(*o.coreAgentConfig.extensionTimeout),
		})
	}
	if o.coreAgentConfig.extensionURL != nil {
		managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.CoreAgentContainerName}, &corev1.EnvVar{
			Name:  DDOtelCollectorCoreConfigExtensionURL,
			Value: *o.coreAgentConfig.extensionURL,
		})
	}

	// Exclude infraattributes and prometheus when gateway is enabled to avoid duplication.
	// Users must explicitly add infraattributes and prometheus if needed.
	// DD_OTELCOLLECTOR_GATEWAY_DAEMONSET makes the converter add cumulativetodelta to
	// metrics pipelines exporting to the gateway.
	if o.otelGatewayEnabled {
		managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.OtelAgent}, &corev1.EnvVar{
			Name:  DDOtelCollectorConverterFeatures,
			Value: "health_check,zpages,pprof,ddflare,cumulativetodelta",
		})
		managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.OtelAgent}, &corev1.EnvVar{
			Name:  DDOtelCollectorGatewayDaemonSet,
			Value: "true",
		})
	}

	managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.OtelAgent}, &corev1.EnvVar{
		Name:  DDOtelCollectorInstallationMethod,
		Value: "kubernetes",
	})

	managers.EnvVar().AddEnvVarToContainers([]apicommon.AgentContainerName{apicommon.OtelAgent}, &corev1.EnvVar{
		Name:  DDOtelStandalone,
		Value: "false",
	})

	return nil
}

func (o *otelCollectorFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	return nil
}

func (o *otelCollectorFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	return nil
}

func (o *otelCollectorFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return nil
}
