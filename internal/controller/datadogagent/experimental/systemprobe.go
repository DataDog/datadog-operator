// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package experimental

import (
	"maps"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

const (
	// ExperimentalSystemProbeDaemonSetSubkey opts a DatadogAgent into running system-probe in its own DaemonSet.
	ExperimentalSystemProbeDaemonSetSubkey = "system-probe-daemonset"

	// SystemProbeSplitMinAgentVersion is the minimum node Agent version that supports the split.
	// shortcut: placeholder until the agent changes of ticket 02 ship; set it to that release.
	SystemProbeSplitMinAgentVersion = "7.88.0-0"

	// Skip reasons, checked in this order.
	SkipReasonSingleContainer        = "SingleContainer"
	SkipReasonWindows                = "Windows"
	SkipReasonGKEAutopilot           = "GKEAutopilot"
	SkipReasonNoSystemProbeContainer = "NoSystemProbeContainer"
	SkipReasonGPUPrivilegedMode      = "GPUPrivilegedMode"
	SkipReasonAgentVersionTooOld     = "AgentVersionTooOld"

	// Host paths shared by the node Agent and system-probe pods.
	SystemProbeHostRoot        = "/var/run/datadog-system-probe"
	SystemProbeHostAuthPath    = SystemProbeHostRoot + "/auth"
	SystemProbeHostIPCPath     = SystemProbeHostRoot + "/ipc"
	SystemProbeHostSocketPath  = SystemProbeHostRoot + "/sysprobe"
	SystemProbeHostCapturePath = SystemProbeHostRoot + "/capture"

	// SystemProbeIPCVolumeName holds the core agent CMD and agent_ipc sockets and the system-probe callback socket.
	SystemProbeIPCVolumeName      = "sysprobe-ipc-dir"
	systemProbeRootVolumeName     = "sysprobe-root-dir"
	systemProbeRootMountPath      = "/host" + SystemProbeHostRoot
	SystemProbeHostPathInitName   = "system-probe-hostpath-setup"
	systemProbeCaptureVolumeName  = "sysprobe-capture-socket-dir"
	systemProbeSplitSuffix        = "-" + constants.DefaultSystemProbeResourceSuffix
	nodeAgentDaemonSetSuffix      = "-" + constants.DefaultAgentResourceSuffix
	agentConfigDir                = "/etc/datadog-agent"
	ipcCertFileName               = "ipc_cert.pem"
	cmdSocketFileName             = "cmd.socket"
	agentIPCSocketFileName        = "agent_ipc.socket"
	systemProbeCallbackSocketFile = "system-probe.sock"

	// Env names of the config contract (design v3).
	DDCmdSocketPath                 = "DD_CMD_SOCKET_PATH"
	DDAgentIPCSocketPath            = "DD_AGENT_IPC_SOCKET_PATH"
	DDRemoteAgentServerListenURI    = "DD_REMOTE_AGENT_SERVER_LISTEN_URI"
	DDIPCCertFilePath               = "DD_IPC_CERT_FILE_PATH"
	DDDogstatsdSocket               = "DD_DOGSTATSD_SOCKET"
	DDAgentHost                     = "DD_AGENT_HOST"
	ddDynamicInstrumentationEnabled = "DD_DYNAMIC_INSTRUMENTATION_ENABLED"
	agentIPCEnvPrefix               = "DD_AGENT_IPC_"
	appArmorContainerAnnotationKP   = common.AppArmorAnnotationKey + "/"
)

// IsSystemProbeDaemonSetEnabled returns true when the experimental annotation opts into the split.
func IsSystemProbeDaemonSetEnabled(obj metav1.Object) bool {
	return getExperimentalAnnotation(obj, ExperimentalSystemProbeDaemonSetSubkey) == "true"
}

// SystemProbeDaemonSetName derives the system-probe DaemonSet name from the node Agent DaemonSet name.
func SystemProbeDaemonSetName(nodeAgentDSName string) string {
	return strings.TrimSuffix(nodeAgentDSName, nodeAgentDaemonSetSuffix) + systemProbeSplitSuffix
}

// ApplySystemProbeSplit moves system-probe out of the finished node Agent DaemonSet into its own
// DaemonSet. It returns the node Agent DaemonSet (mutated in place), the system-probe DaemonSet,
// and a skip reason. When the annotation is absent it returns (ds, nil, "") and changes nothing.
// When the split is skipped it returns (ds, nil, reason) and changes nothing.
//
// Transition windows, per node (the two DaemonSets roll independently):
//   - Enabling: the system-probe DaemonSet starts on every node at once, while the old node Agent
//     pod (still holding its in-pod system-probe) waits for its turn in the node Agent rollout. Until
//     then the node runs two system-probes: duplicate NPM/USM/CWS data and twice the eBPF load. They
//     don't share a socket path (in-pod emptyDir vs. hostPath), and kernel probes allow several users.
//   - Disabling or skipping: the system-probe DaemonSet is deleted in the same reconcile that
//     updates the node Agent DaemonSet. Its pods take minutes to terminate (SIGKILLed system-probe
//     still tears down eBPF state; measured ~3-4 min, kubelet FailedKillPod), while the node Agent
//     pods with system-probe back inside roll in seconds. So this is also an overlap of two
//     system-probes per node (measured ~2-3.5 min), not a gap.
func ApplySystemProbeSplit(logger logr.Logger, dda metav1.Object, spec *v2alpha1.DatadogAgentSpec, ds *appsv1.DaemonSet, singleContainer, windows, gkeAutopilot bool) (*appsv1.DaemonSet, *appsv1.DaemonSet, string) {
	if !IsSystemProbeDaemonSetEnabled(dda) {
		warnOnChange(dda, dyninstWarning, false) // log again if the split comes back
		return ds, nil, ""
	}
	if reason := systemProbeSplitSkipReason(logger, spec, &ds.Spec.Template.Spec, singleContainer, windows, gkeAutopilot); reason != "" {
		warnOnChange(dda, dyninstWarning, false)
		return ds, nil, reason
	}

	spName := SystemProbeDaemonSetName(ds.Name)
	sp := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:        spName,
			Namespace:   ds.Namespace,
			Labels:      systemProbeLabels(ds.Labels, spName),
			Annotations: copyMap(ds.Annotations),
		},
		Spec: *ds.Spec.DeepCopy(),
	}
	sp.Spec.Selector = &metav1.LabelSelector{MatchLabels: systemProbeLabels(ds.Spec.Selector.MatchLabels, spName)}
	sp.Spec.Template.Labels = systemProbeLabels(ds.Spec.Template.Labels, spName)

	buildSystemProbePod(&sp.Spec.Template)
	stripSystemProbeFromNodePod(&ds.Spec.Template)

	for _, pod := range []*corev1.PodTemplateSpec{&ds.Spec.Template, &sp.Spec.Template} {
		convertSharedHostPaths(&pod.Spec)
	}
	applyEnvContract(&ds.Spec.Template.Spec, &sp.Spec.Template.Spec)
	applySystemProbeClientEnv(logger, dda, spec, &ds.Spec.Template.Spec, &sp.Spec.Template.Spec)
	for _, pod := range []*corev1.PodTemplateSpec{&ds.Spec.Template, &sp.Spec.Template} {
		gcVolumes(&pod.Spec)
	}

	return ds, sp, ""
}

func systemProbeSplitSkipReason(logger logr.Logger, spec *v2alpha1.DatadogAgentSpec, pod *corev1.PodSpec, singleContainer, windows, gkeAutopilot bool) string {
	if singleContainer {
		return SkipReasonSingleContainer
	}
	if windows {
		return SkipReasonWindows
	}
	if gkeAutopilot {
		// Autopilot admission rejects the new hostPaths, which would break the node Agent too.
		return SkipReasonGKEAutopilot
	}
	spIdx := containerIndex(pod.Containers, string(apicommon.SystemProbeContainerName))
	if spIdx < 0 {
		return SkipReasonNoSystemProbeContainer
	}
	if spec != nil && spec.Features != nil && spec.Features.GPU != nil &&
		ptr.Deref(spec.Features.GPU.Enabled, false) && ptr.Deref(spec.Features.GPU.PrivilegedMode, false) {
		return SkipReasonGPUPrivilegedMode
	}
	version := images.FromString(pod.Containers[spIdx].Image).Version()
	parseable := utils.IsAboveMinVersion(version, SystemProbeSplitMinAgentVersion, new(true)) ==
		utils.IsAboveMinVersion(version, SystemProbeSplitMinAgentVersion, new(false))
	if !parseable {
		logger.Info("Agent image tag is not a version; splitting system-probe anyway", "tag", version)
		return ""
	}
	if !utils.IsAboveMinVersion(version, SystemProbeSplitMinAgentVersion, nil) {
		return SkipReasonAgentVersionTooOld
	}
	return ""
}

func systemProbeLabels(src map[string]string, spName string) map[string]string {
	labels := copyMap(src)
	if labels == nil {
		labels = map[string]string{}
	}
	// Never keep component=agent: it would pull system-probe pods into the local Agent Service and anti-affinity.
	labels[apicommon.AgentDeploymentComponentLabelKey] = constants.DefaultSystemProbeResourceSuffix
	if _, ok := labels[kubernetes.AppKubernetesComponentLabelKey]; ok {
		labels[kubernetes.AppKubernetesComponentLabelKey] = constants.DefaultSystemProbeResourceSuffix
	}
	if _, ok := labels[kubernetes.AppKubernetesInstanceLabelKey]; ok {
		labels[kubernetes.AppKubernetesInstanceLabelKey] = spName
	}
	return labels
}

// buildSystemProbePod turns a copy of the node Agent pod into the system-probe pod.
func buildSystemProbePod(pod *corev1.PodTemplateSpec) {
	spec := &pod.Spec
	spec.Containers = slices.DeleteFunc(spec.Containers, func(c corev1.Container) bool {
		return c.Name != string(apicommon.SystemProbeContainerName)
	})
	keepInit := []string{string(apicommon.InitVolumeContainerName), string(apicommon.InitConfigContainerName), string(apicommon.SeccompSetupContainerName)}
	spec.InitContainers = slices.DeleteFunc(spec.InitContainers, func(c corev1.Container) bool {
		return !slices.Contains(keepInit, c.Name)
	})
	spec.InitContainers = append([]corev1.Container{hostPathSetupInitContainer(spec)}, spec.InitContainers...)
	spec.Volumes = append(spec.Volumes, hostPathVolume(systemProbeRootVolumeName, SystemProbeHostRoot))
	spec.HostPID = true

	for key := range pod.Annotations {
		if strings.HasPrefix(key, appArmorContainerAnnotationKP) && key != common.SystemProbeAppArmorAnnotationKey {
			delete(pod.Annotations, key)
		}
	}
	rewriteAntiAffinity(spec.Affinity)

	// system-probe keeps its own run dir: never share the core agent's (possibly hostPath) run path.
	// system-probe runs no checks: reset the check and integration config volumes init-config
	// mounts, so extraConfd/extraChecksd ConfigMaps don't roll system-probe.
	for _, name := range []string{common.RunPathVolumeName, common.ConfdVolumeName, common.ChecksdVolumeName} {
		if v := volumeByName(spec.Volumes, name); v != nil {
			v.VolumeSource = corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
		}
	}

	sp := &spec.Containers[0]
	// The DogStatsD socket is only useful to system-probe when it is shared with the host (UDS on).
	if v := volumeByName(spec.Volumes, common.DogstatsdSocketVolumeName); v == nil || v.HostPath == nil {
		sp.VolumeMounts = slices.DeleteFunc(sp.VolumeMounts, func(m corev1.VolumeMount) bool {
			return m.Name == common.DogstatsdSocketVolumeName
		})
	}
	// system-probe may be first to start, so it must be able to create the auth artifacts.
	for i := range sp.VolumeMounts {
		if sp.VolumeMounts[i].Name == common.AuthVolumeName {
			sp.VolumeMounts[i].ReadOnly = false
		}
	}
	pruneCustomConfigMounts(sp, v2alpha1.AgentGeneralConfigFile, v2alpha1.SystemProbeConfigFile)

	mounted := mountedVolumes(spec.Containers)
	pruneInitVolumeCopies(spec, func(name string) bool { return mounted[name] })
}

// stripSystemProbeFromNodePod removes system-probe and what only it needs from the node Agent pod.
func stripSystemProbeFromNodePod(pod *corev1.PodTemplateSpec) {
	spec := &pod.Spec
	spec.Containers = slices.DeleteFunc(spec.Containers, func(c corev1.Container) bool {
		return c.Name == string(apicommon.SystemProbeContainerName)
	})
	spec.InitContainers = slices.DeleteFunc(spec.InitContainers, func(c corev1.Container) bool {
		return c.Name == string(apicommon.SeccompSetupContainerName)
	})
	delete(pod.Annotations, common.SystemProbeAppArmorAnnotationKey)

	for i := range spec.Containers {
		switch spec.Containers[i].Name {
		case string(apicommon.CoreAgentContainerName), string(apicommon.ProcessAgentContainerName):
			continue // both read system-probe.yaml (process checks run in the core agent on recent Agents)
		}
		pruneCustomConfigMounts(&spec.Containers[i], v2alpha1.AgentGeneralConfigFile, v2alpha1.SecurityAgentConfigFile)
	}

	mounted := mountedVolumes(spec.Containers)
	pruneInitVolumeCopies(spec, func(name string) bool { return mounted[name] })
}

// pruneCustomConfigMounts removes spec.override.nodeAgent.customConfigurations mounts of the
// system-probe.yaml/security-agent.yaml/datadog.yaml files that are not in keep.
func pruneCustomConfigMounts(c *corev1.Container, keep ...v2alpha1.AgentConfigFileName) {
	known := []v2alpha1.AgentConfigFileName{v2alpha1.AgentGeneralConfigFile, v2alpha1.SystemProbeConfigFile, v2alpha1.SecurityAgentConfigFile}
	c.VolumeMounts = slices.DeleteFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool {
		file := v2alpha1.AgentConfigFileName(m.SubPath)
		return m.MountPath == path.Join(agentConfigDir, m.SubPath) &&
			slices.Contains(known, file) && !slices.Contains(keep, file)
	})
}

// pruneInitVolumeCopies drops the init-volume copies (`cp -v SRC/* DST/`, used by CWS and CSPM
// custom policies) whose destination volume no container of this pod mounts, together with the
// destination and source mounts, so the policy ConfigMap only belongs to the pod that uses it.
func pruneInitVolumeCopies(spec *corev1.PodSpec, keep func(volume string) bool) {
	idx := containerIndex(spec.InitContainers, string(apicommon.InitVolumeContainerName))
	if idx < 0 {
		return
	}
	init := &spec.InitContainers[idx]
	if len(init.Args) == 0 {
		return
	}
	segments := strings.Split(init.Args[0], ";")
	var drop []string
	init.VolumeMounts = slices.DeleteFunc(init.VolumeMounts, func(m corev1.VolumeMount) bool {
		if m.Name == common.ConfigVolumeName || keep(m.Name) {
			return false
		}
		for _, seg := range segments {
			fields := strings.Fields(seg)
			if len(fields) == 4 && fields[0] == "cp" && strings.TrimSuffix(fields[3], "/") == m.MountPath {
				drop = append(drop, seg)
				return true
			}
		}
		return false
	})
	if len(drop) == 0 {
		return
	}
	var sources []string
	for _, seg := range drop {
		sources = append(sources, strings.TrimSuffix(strings.Fields(seg)[2], "/*"))
	}
	segments = slices.DeleteFunc(segments, func(s string) bool { return slices.Contains(drop, s) })
	init.Args[0] = strings.Join(segments, ";")
	init.VolumeMounts = slices.DeleteFunc(init.VolumeMounts, func(m corev1.VolumeMount) bool {
		return slices.Contains(sources, m.MountPath)
	})
}

// convertSharedHostPaths replaces the volumes that carry traffic between the two pods with hostPaths.
func convertSharedHostPaths(spec *corev1.PodSpec) {
	if v := volumeByName(spec.Volumes, common.AuthVolumeName); v != nil && v.HostPath == nil {
		// vsock mode already uses a hostPath (/etc/datadog-agent/auth): keep it so both modes agree.
		*v = hostPathVolume(common.AuthVolumeName, SystemProbeHostAuthPath)
	}
	if v := volumeByName(spec.Volumes, common.SystemProbeSocketVolumeName); v != nil {
		*v = hostPathVolume(common.SystemProbeSocketVolumeName, SystemProbeHostSocketPath)
	}
	if v := volumeByName(spec.Volumes, systemProbeCaptureVolumeName); v != nil {
		*v = hostPathVolume(systemProbeCaptureVolumeName, SystemProbeHostCapturePath)
	}
	spec.Volumes = append(spec.Volumes, hostPathVolume(SystemProbeIPCVolumeName, SystemProbeHostIPCPath))
}

// applyEnvContract sets the IPC config of design v3 on both pods.
func applyEnvContract(nodePod, spPod *corev1.PodSpec) {
	cmdSocket := path.Join(SystemProbeHostIPCPath, cmdSocketFileName)
	ipcSocket := path.Join(SystemProbeHostIPCPath, agentIPCSocketFileName)
	certPath := path.Join(common.AuthVolumePath, ipcCertFileName)

	useSocket := func(c *corev1.Container, readOnly bool) {
		setEnv(c, common.DDAgentIpcUseSocket, "true")
		setEnv(c, DDAgentIPCSocketPath, ipcSocket)
		c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: SystemProbeIPCVolumeName, MountPath: SystemProbeHostIPCPath, ReadOnly: readOnly})
	}
	for _, spec := range []*corev1.PodSpec{nodePod, spPod} {
		for i := range spec.Containers {
			c := &spec.Containers[i]
			if hasEnv(c, common.DDAuthTokenFilePath) {
				setEnv(c, DDIPCCertFilePath, certPath)
			}
			switch {
			case c.Name == string(apicommon.CoreAgentContainerName):
				setEnv(c, DDCmdSocketPath, cmdSocket)
				useSocket(c, false)
			case c.Name == string(apicommon.SystemProbeContainerName):
				setEnv(c, DDCmdSocketPath, cmdSocket)
				setEnv(c, DDRemoteAgentServerListenURI, "unix://"+path.Join(SystemProbeHostIPCPath, systemProbeCallbackSocketFile))
				useSocket(c, false)
			case hasEnvPrefix(c, agentIPCEnvPrefix):
				useSocket(c, true)
			}
			removeEnv(c, common.DDAgentIpcPort)
		}
	}
}

// applySystemProbeClientEnv points system-probe's own clients at the node Agent pod:
//   - DogStatsD: the agent only uses UDS for system-probe's statsd when dogstatsd_socket is set,
//     so set the core agent's DD_DOGSTATSD_SOCKET explicitly when the socket is a shared hostPath.
//     Without UDS, system-probe's own statsd metrics are dropped (v1, by design).
//   - dyninst: unix:// trace-agent URLs are not supported, so dyninst uploads go to the trace-agent
//     through the node IP, which only works when the APM hostPort is enabled.
func applySystemProbeClientEnv(logger logr.Logger, dda metav1.Object, spec *v2alpha1.DatadogAgentSpec, nodePod, spPod *corev1.PodSpec) {
	sp := &spPod.Containers[containerIndex(spPod.Containers, string(apicommon.SystemProbeContainerName))]

	if v := volumeByName(spPod.Volumes, common.DogstatsdSocketVolumeName); v != nil && v.HostPath != nil {
		if idx := containerIndex(nodePod.Containers, string(apicommon.CoreAgentContainerName)); idx >= 0 {
			for _, e := range nodePod.Containers[idx].Env {
				if e.Name == DDDogstatsdSocket && e.Value != "" {
					setEnv(sp, DDDogstatsdSocket, e.Value)
				}
			}
		}
	}

	dyninstEnabled := slices.ContainsFunc(sp.Env, func(e corev1.EnvVar) bool {
		return e.Name == ddDynamicInstrumentationEnabled && e.Value == "true"
	})
	if !dyninstEnabled {
		warnOnChange(dda, dyninstWarning, false)
		return
	}
	removeEnv(sp, DDAgentHost)
	sp.Env = append(sp.Env, corev1.EnvVar{
		Name:      DDAgentHost,
		ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: common.FieldPathStatusHostIP}},
	})
	apmHostPort := spec != nil && spec.Features != nil && spec.Features.APM != nil &&
		ptr.Deref(spec.Features.APM.Enabled, false) && spec.Features.APM.HostPortConfig != nil &&
		ptr.Deref(spec.Features.APM.HostPortConfig.Enabled, false)
	if warnOnChange(dda, dyninstWarning, !apmHostPort) {
		logger.Info("WARNING: dynamic instrumentation is enabled with the system-probe DaemonSet but the APM hostPort is not enabled; dyninst uploads will not reach the trace-agent")
	}
}

// hostPathSetupInitContainer creates the dedicated host root and restricts it to root (0700).
func hostPathSetupInitContainer(spec *corev1.PodSpec) corev1.Container {
	image := ""
	if idx := containerIndex(spec.InitContainers, string(apicommon.InitVolumeContainerName)); idx >= 0 {
		image = spec.InitContainers[idx].Image
	} else if len(spec.Containers) > 0 {
		image = spec.Containers[0].Image
	}
	return corev1.Container{
		Name:    SystemProbeHostPathInitName,
		Image:   image,
		Command: []string{"bash", "-c"},
		Args: []string{
			"set -e; d=" + systemProbeRootMountPath + "; mkdir -p $d/auth $d/ipc $d/sysprobe $d/capture; chown root:root $d $d/*; chmod 0700 $d $d/*",
		},
		VolumeMounts: []corev1.VolumeMount{{Name: systemProbeRootVolumeName, MountPath: systemProbeRootMountPath}},
	}
}

func rewriteAntiAffinity(affinity *corev1.Affinity) {
	if affinity == nil || affinity.PodAntiAffinity == nil {
		return
	}
	rewrite := func(sel *metav1.LabelSelector) {
		if sel == nil {
			return
		}
		if sel.MatchLabels[apicommon.AgentDeploymentComponentLabelKey] == constants.DefaultAgentResourceSuffix {
			sel.MatchLabels[apicommon.AgentDeploymentComponentLabelKey] = constants.DefaultSystemProbeResourceSuffix
		}
		for i := range sel.MatchExpressions {
			if sel.MatchExpressions[i].Key != apicommon.AgentDeploymentComponentLabelKey {
				continue
			}
			for j, v := range sel.MatchExpressions[i].Values {
				if v == constants.DefaultAgentResourceSuffix {
					sel.MatchExpressions[i].Values[j] = constants.DefaultSystemProbeResourceSuffix
				}
			}
		}
	}
	paa := affinity.PodAntiAffinity
	for i := range paa.RequiredDuringSchedulingIgnoredDuringExecution {
		rewrite(paa.RequiredDuringSchedulingIgnoredDuringExecution[i].LabelSelector)
	}
	for i := range paa.PreferredDuringSchedulingIgnoredDuringExecution {
		rewrite(paa.PreferredDuringSchedulingIgnoredDuringExecution[i].PodAffinityTerm.LabelSelector)
	}
}

// gcVolumes drops the volumes that no container or init container mounts.
func gcVolumes(spec *corev1.PodSpec) {
	mounted := mountedVolumes(spec.Containers)
	for name := range mountedVolumes(spec.InitContainers) {
		mounted[name] = true
	}
	for _, c := range append(slices.Clone(spec.Containers), spec.InitContainers...) {
		for _, d := range c.VolumeDevices {
			mounted[d.Name] = true
		}
	}
	spec.Volumes = slices.DeleteFunc(spec.Volumes, func(v corev1.Volume) bool { return !mounted[v.Name] })
}

func mountedVolumes(containers []corev1.Container) map[string]bool {
	mounted := map[string]bool{}
	for _, c := range containers {
		for _, m := range c.VolumeMounts {
			mounted[m.Name] = true
		}
	}
	return mounted
}

func hostPathVolume(name, hostPath string) corev1.Volume {
	return corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			HostPath: &corev1.HostPathVolumeSource{Path: hostPath, Type: ptr.To(corev1.HostPathDirectoryOrCreate)},
		},
	}
}

func volumeByName(volumes []corev1.Volume, name string) *corev1.Volume {
	for i := range volumes {
		if volumes[i].Name == name {
			return &volumes[i]
		}
	}
	return nil
}

func containerIndex(containers []corev1.Container, name string) int {
	return slices.IndexFunc(containers, func(c corev1.Container) bool { return c.Name == name })
}

func hasEnv(c *corev1.Container, name string) bool {
	return slices.ContainsFunc(c.Env, func(e corev1.EnvVar) bool { return e.Name == name })
}

func hasEnvPrefix(c *corev1.Container, prefix string) bool {
	return slices.ContainsFunc(c.Env, func(e corev1.EnvVar) bool { return strings.HasPrefix(e.Name, prefix) })
}

func setEnv(c *corev1.Container, name, value string) {
	for i := range c.Env {
		if c.Env[i].Name == name {
			c.Env[i] = corev1.EnvVar{Name: name, Value: value}
			return
		}
	}
	c.Env = append(c.Env, corev1.EnvVar{Name: name, Value: value})
}

func removeEnv(c *corev1.Container, name string) {
	c.Env = slices.DeleteFunc(c.Env, func(e corev1.EnvVar) bool { return e.Name == name })
}

func copyMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	maps.Copy(out, m)
	return out
}

const dyninstWarning = "dyninst-apm-hostport"

// warnedObjects remembers, per object and warning, whether the warning currently applies, so a
// warning is logged when it starts applying rather than on every reconcile.
// shortcut: in memory, so each warning is logged again once after an operator restart, and entries
// of deleted objects are never removed (a few bytes each); move to a status condition if that matters.
var warnedObjects sync.Map

// warnOnChange records whether the warning applies to obj and returns true when it just started applying.
func warnOnChange(obj metav1.Object, warning string, applies bool) bool {
	key := string(obj.GetUID()) + "/" + obj.GetNamespace() + "/" + obj.GetName() + "/" + warning
	previous, _ := warnedObjects.Swap(key, applies)
	return applies && previous != true
}

// SystemProbePodSelector returns the node Agent pod selector rewritten for the system-probe pods.
func SystemProbePodSelector(nodeAgent metav1.LabelSelector) metav1.LabelSelector {
	sel := *nodeAgent.DeepCopy()
	if sel.MatchLabels == nil {
		sel.MatchLabels = map[string]string{}
	}
	sel.MatchLabels[apicommon.AgentDeploymentComponentLabelKey] = constants.DefaultSystemProbeResourceSuffix
	return sel
}
