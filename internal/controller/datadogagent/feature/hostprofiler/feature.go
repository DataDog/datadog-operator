package hostprofiler

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

const (
	// hostProfilerMinVersion is the first version at which the ddot-ebpf image is published.
	hostProfilerMinVersion           = "7.86.0-0"
	hostProfilerMinVersionForDisplay = "7.86.0"
)

var (
	errHostPIDDisabledManually = errors.New("host PID is required for host profiler")
	errIncompatibleImage       = errors.New("incompatible Host Profiler image")
)

// SELinux type applied to the host-profiler container unless overridden.
const defaultSELinuxType = "spc_t"

// DeprecatedConfigReplacement is the CRD path that supersedes the host-profiler annotations.
const DeprecatedConfigReplacement = "spec.features.hostProfiler"

// deprecatedAnnotations are the host-profiler annotations superseded by spec.features.hostProfiler.
var deprecatedAnnotations = []string{
	featureutils.EnableHostProfilerAnnotation,
	featureutils.EnableHostProfilerSeccompAnnotation,
	featureutils.EnableHostProfilerLoggingSeccompAnnotation,
	featureutils.EnableHostProfilerNonRootAnnotation,
	featureutils.HostProfilerSELinuxTypeAnnotation,
}

// HasDeprecatedAnnotations reports whether any host-profiler annotation is present, whatever
// its value.
//
// It is exported so the reconciler can surface the deprecation on the DatadogAgent status.
func HasDeprecatedAnnotations(annotations map[string]string) bool {
	for _, key := range deprecatedAnnotations {
		if _, ok := annotations[key]; ok {
			return true
		}
	}
	return false
}

type hostProfilerFeature struct {
	owner                   metav1.Object
	spec                    *v2alpha1.DatadogAgentSpec
	hostPIDDisabledManually bool
	seccompEnabled          bool
	loggingSeccomp          bool
	selinuxType             string
	hostProfilerRoot        bool
	incompatibleImage       bool

	logger logr.Logger
}

func init() {
	err := feature.Register(feature.HostProfilerIDType, buildHostProfilerFeature)
	if err != nil {
		panic(err)
	}
}

func buildHostProfilerFeature(options *feature.Options) feature.Feature {
	hostProfilerFeat := &hostProfilerFeature{}

	if options != nil {
		hostProfilerFeat.logger = options.Logger
	}

	return hostProfilerFeat
}

func (o *hostProfilerFeature) ID() feature.IDType {
	return feature.HostProfilerIDType
}

func (o *hostProfilerFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ *v2alpha1.RemoteConfigConfiguration) feature.RequiredComponents {
	o.owner = dda
	o.spec = ddaSpec

	// Warn before the early return below, so that users who disabled the feature through the
	// spec still hear about annotations that are left over.
	if HasDeprecatedAnnotations(dda.GetAnnotations()) {
		o.logger.Info("host profiler: agent.datadoghq.com/host-profiler-* annotations are deprecated; migrate to " + DeprecatedConfigReplacement)
	}

	// Settings are read from spec.features.hostProfiler first. The deprecated annotations are used
	// as a fallback for any setting not defined in the spec.
	// todo (mackjmr): remove annotation fallback once annotation support is removed.
	var hpConfig *v2alpha1.HostProfilerFeatureConfig
	if ddaSpec != nil && ddaSpec.Features != nil {
		hpConfig = ddaSpec.Features.HostProfiler
	}
	var seccompConfig *v2alpha1.HostProfilerSeccompConfig
	if hpConfig != nil {
		seccompConfig = hpConfig.Seccomp
	}

	enabled := featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnableHostProfilerAnnotation)
	if hpConfig != nil && hpConfig.Enabled != nil {
		enabled = *hpConfig.Enabled
	}
	if !enabled {
		return feature.RequiredComponents{}
	}

	imageOverride := common.AgentImageConfigForComponentSpec(ddaSpec, v2alpha1.NodeAgentComponentName)
	agentVersion := common.GetComponentVersionFromSpec(ddaSpec, v2alpha1.NodeAgentComponentName)
	if hostProfilerRequiresNewerAgent(imageOverride, agentVersion) {
		o.incompatibleImage = true
		o.logger.Error(errIncompatibleImage,
			fmt.Sprintf("Host Profiler requires Agent version %s or higher: the ddot-ebpf image is not published for older versions. Update spec.override.nodeAgent.image.tag to %s+",
				hostProfilerMinVersionForDisplay, hostProfilerMinVersionForDisplay),
			"current_version", agentVersion)
		return feature.RequiredComponents{}
	}

	// Seccomp profile is enabled by default.
	o.seccompEnabled = true
	if seccompConfig != nil && seccompConfig.Enabled != nil {
		o.seccompEnabled = *seccompConfig.Enabled
	} else if str, ok := dda.GetAnnotations()[featureutils.EnableHostProfilerSeccompAnnotation]; ok {
		value, err := strconv.ParseBool(str)
		if err != nil {
			o.logger.Info("host profiler: invalid seccomp annotation value, defaulting to enabled", "value", str)
		} else {
			o.seccompEnabled = value
		}
	}

	if seccompConfig != nil && seccompConfig.LoggingEnabled != nil {
		o.loggingSeccomp = *seccompConfig.LoggingEnabled
	} else {
		o.loggingSeccomp = featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnableHostProfilerLoggingSeccompAnnotation)
	}
	if o.loggingSeccomp && !o.seccompEnabled {
		o.logger.V(1).Info("host profiler: logging seccomp has no effect when seccomp is disabled")
	}

	// Runs as root by default.
	if hpConfig != nil && hpConfig.RunAsRoot != nil {
		o.hostProfilerRoot = *hpConfig.RunAsRoot
	} else {
		o.hostProfilerRoot = !featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnableHostProfilerNonRootAnnotation)
	}

	// SELinux type defaults to spc_t.
	o.selinuxType = defaultSELinuxType
	if hpConfig != nil && hpConfig.SELinuxType != nil && *hpConfig.SELinuxType != "" {
		o.selinuxType = *hpConfig.SELinuxType
	} else if str, ok := dda.GetAnnotations()[featureutils.HostProfilerSELinuxTypeAnnotation]; ok && str != "" {
		o.selinuxType = str
	}

	return feature.RequiredComponents{
		Agent: feature.RequiredComponent{
			IsRequired: new(true),
			Containers: []apicommon.AgentContainerName{
				apicommon.CoreAgentContainerName,
				apicommon.HostProfiler,
			},
		},
	}
}

func (o *hostProfilerFeature) ManageDependencies(managers feature.ResourceManagers) error {
	if o.incompatibleImage {
		return errIncompatibleImage
	}
	if o.hostPIDDisabledManually {
		return errHostPIDDisabledManually
	}
	return nil
}

func (o *hostProfilerFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	return nil
}

func (o *hostProfilerFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	if o.incompatibleImage {
		return errIncompatibleImage
	}
	if o.hostPIDDisabledManually {
		return errHostPIDDisabledManually
	}

	// Host PID
	managers.PodTemplateSpec().Spec.HostPID = true

	// Host-profiler is Linux-only. This runs only on the node-agent pod that includes
	// the container. Windows profiles skip this hook (the feature is Excluded) and
	// set kubernetes.io/os=windows themselves after overrides.
	spec := &managers.PodTemplateSpec().Spec
	if spec.NodeSelector == nil {
		spec.NodeSelector = map[string]string{}
	}
	spec.NodeSelector[corev1.LabelOSStable] = string(corev1.Linux)

	// Security context: drop all caps, add only what host-profiler needs, lock down privilege escalation,
	// and apply a localhost seccomp profile. AllowPrivilegeEscalation must be explicitly false so that
	// runc applies the seccomp filter before its own setuid/setgid/capset calls during container setup.
	var hostProfilerContainer *corev1.Container
	for i := range managers.PodTemplateSpec().Spec.Containers {
		if managers.PodTemplateSpec().Spec.Containers[i].Name == string(apicommon.HostProfiler) {
			hostProfilerContainer = &managers.PodTemplateSpec().Spec.Containers[i]
			break
		}
	}

	if hostProfilerContainer == nil {
		return fmt.Errorf("host-profiler container not found in pod template spec")
	}

	if hostProfilerContainer.SecurityContext == nil {
		hostProfilerContainer.SecurityContext = &corev1.SecurityContext{}
	}

	// Node Agent and experimental image overrides are applied after ManageNodeAgent, so mirror their
	// image resolution here to keep the seccomp profile and init container aligned with the final
	// host-profiler container image.
	hostProfilerImage := resolveHostProfilerImage(o.owner, o.spec, hostProfilerContainer.Image)

	sc := hostProfilerContainer.SecurityContext
	if !o.hostProfilerRoot {
		sc.RunAsUser = new(common.DDAgentUserID)
		sc.RunAsGroup = new(common.DDAgentUserID)
		sc.RunAsNonRoot = new(true)
	}
	sc.AllowPrivilegeEscalation = new(false)
	sc.Capabilities = &corev1.Capabilities{
		Drop: []corev1.Capability{"ALL"},
		Add:  defaultCapabilities(),
	}

	// Seccomp profile and its setup init container are gated on spec.features.hostProfiler.seccomp.enabled (default enabled).
	// When disabled, the container runs Unconfined and the init container that installs the profile on
	// the node is omitted.
	if o.seccompEnabled {
		sc.SeccompProfile = &corev1.SeccompProfile{
			Type:             corev1.SeccompProfileTypeLocalhost,
			LocalhostProfile: new(seccompProfileName(hostProfilerImage, o.loggingSeccomp)),
		}

		// seccomp-root EmptyDir volume (shared with system-probe when both are enabled; VolumeManager deduplicates)
		seccompRootVol := common.GetVolumeForSeccomp()
		managers.Volume().AddVolume(&seccompRootVol)

		// Init container: copy seccomp profile JSON to the kubelet seccomp directory on the host.
		// Appended after the base init containers (init-volume, init-config) added by default.go.
		initContainer := buildSeccompSetupInitContainer(hostProfilerImage, o.loggingSeccomp, o.selinuxType)
		managers.PodTemplateSpec().Spec.InitContainers = append(managers.PodTemplateSpec().Spec.InitContainers, initContainer)
	} else {
		sc.SeccompProfile = &corev1.SeccompProfile{
			Type: corev1.SeccompProfileTypeUnconfined,
		}
	}

	// AppArmor: unconfined so the default containerd profile doesn't block ptrace cross-profile,
	// which host-profiler requires to read /proc/<pid>/map_files for process profiling.
	managers.Annotation().AddAnnotation(common.AppArmorAnnotationKey+"/"+string(apicommon.HostProfiler), "unconfined")

	// SELinux: run as the super-privileged container type (spc_t by default) so SELinux-enforcing
	// nodes don't block the cross-process /proc access the host-profiler needs. Overridable via
	// spec.features.hostProfiler.seLinuxType.
	sc.SELinuxOptions = &corev1.SELinuxOptions{
		Type: o.selinuxType,
	}

	// Tracingfs volume
	volumeTracingfs := corev1.Volume{
		Name: "tracingfs",
		VolumeSource: corev1.VolumeSource{
			HostPath: &corev1.HostPathVolumeSource{
				Path: "/sys/kernel/tracing",
			},
		},
	}
	managers.Volume().AddVolume(&volumeTracingfs)

	tracingfsMount := corev1.VolumeMount{
		Name:      "tracingfs",
		MountPath: "/sys/kernel/tracing",
		ReadOnly:  true,
	}
	managers.VolumeMount().AddVolumeMountToContainer(&tracingfsMount, apicommon.HostProfiler)

	// agent_ipc env vars for config sync with the core agent, required to fetch
	// the API key when a secrets backend is used.
	agentIpcEnvVars := featureutils.AgentIPCConfigSyncEnvVars(o.spec)
	for _, container := range []apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.HostProfiler} {
		for _, envVar := range agentIpcEnvVars {
			managers.EnvVar().AddEnvVarToContainer(container, envVar)
		}
	}

	return nil
}

func (o *hostProfilerFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	return nil
}

func (o *hostProfilerFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	return nil
}

func (o *hostProfilerFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return nil
}

// resolveHostProfilerImage returns the host-profiler image to use for the seccomp init container
// and profile name. It applies the Node Agent image override and then the experimental image
// override, in the same order and with the same semantics as the final pod mutation, so the
// seccomp init image cannot drift from the host-profiler container image.
func resolveHostProfilerImage(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, baseImage string) string {
	image := images.OverrideImageVersion(baseImage, common.AgentImageConfigForComponentSpec(ddaSpec, v2alpha1.NodeAgentComponentName))
	hostProfilerImage, err := experimental.ResolveImageOverride(dda, string(apicommon.HostProfiler), image)
	if err != nil {
		return image
	}
	return hostProfilerImage
}

// hostProfilerRequiresNewerAgent reports whether the Node Agent image selects an Agent version below
// hostProfilerMinVersion without a Name override. The host-profiler image follows the version of a
// tag-only Node Agent image override, and ddot-ebpf is not published below hostProfilerMinVersion.
// Name overrides (which don't apply to the host-profiler) and non-semver versions are not rejected.
func hostProfilerRequiresNewerAgent(imageOverride *v2alpha1.AgentImageConfig, agentVersion string) bool {
	return (imageOverride == nil || imageOverride.Name == "") &&
		!utils.IsAboveMinVersion(agentVersion, hostProfilerMinVersion, new(true))
}
