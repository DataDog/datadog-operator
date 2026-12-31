// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package agent

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component"
	componentdca "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusteragent"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/privateactionrunner"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/secrets"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

// NewDefaultAgentDaemonset return a new default agent DaemonSet
// TODO: remove instanceName once v2 reconcile is removed
func NewDefaultAgentDaemonset(dda metav1.Object, agentComponent feature.RequiredComponent, instanceName string) *appsv1.DaemonSet {
	daemonset := NewDaemonset(dda, constants.DefaultAgentResourceSuffix, component.GetAgentName(dda), common.GetAgentVersion(dda), nil, instanceName)
	podTemplate := NewDefaultAgentPodTemplateSpec(dda, agentComponent, daemonset.GetLabels())
	daemonset.Spec.Template = *podTemplate
	return daemonset
}

// NewDefaultAgentPodTemplateSpec returns a defaulted node agent PodTemplateSpec with a single multi-process container or multiple single-process containers
func NewDefaultAgentPodTemplateSpec(dda metav1.Object, agentComponent feature.RequiredComponent, labels map[string]string) *corev1.PodTemplateSpec {
	requiredContainers := agentComponent.Containers

	var agentContainers []corev1.Container
	if agentComponent.SingleContainerStrategyEnabled() {
		agentContainers = agentSingleContainer(dda)
	} else {
		agentContainers = agentOptimizedContainers(dda, requiredContainers)
	}
	jemallocEnvs := component.JemallocEnvVars(dda, common.AgentImageConfigForComponent(dda, v2alpha1.NodeAgentComponentName))
	for i := range agentContainers {
		if agentContainers[i].Name != string(apicommon.OtelAgent) {
			agentContainers[i].Env = append(agentContainers[i].Env, jemallocEnvs...)
		}
	}
	for i := range agentContainers {
		if isConfigStreamConsumerContainer(agentContainers[i].Name) {
			agentContainers[i].Env = append(agentContainers[i].Env, configStreamConsumerEnvVar())
		}
	}

	return &corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels:      labels,
			Annotations: make(map[string]string),
		},
		Spec: corev1.PodSpec{
			// Force root user for when the agent Dockerfile will be updated to use a non-root user by default
			SecurityContext: &corev1.PodSecurityContext{
				RunAsUser: ptr.To[int64](0),
			},
			ServiceAccountName: getDefaultServiceAccountName(dda),
			InitContainers:     initContainers(dda, requiredContainers),
			Containers:         agentContainers,
			Volumes:            volumesForAgent(dda, requiredContainers),
		},
	}
}

// DefaultCapabilitiesForSystemProbe returns the default Security Context
// Capabilities for the System Probe container
func DefaultCapabilitiesForSystemProbe() []corev1.Capability {
	return []corev1.Capability{
		"SYS_ADMIN",
		"SYS_RESOURCE",
		"SYS_PTRACE",
		"NET_ADMIN",
		"NET_BROADCAST",
		"NET_RAW",
		"IPC_LOCK",
		"CHOWN",
		"DAC_READ_SEARCH",
	}
}

// DefaultSyscallsForSystemProbe returns the default syscalls for the System Probe
func DefaultSyscallsForSystemProbe() []string {
	return []string{
		"accept4",
		"access",
		"arch_prctl",
		"bind",
		"bpf",
		"brk",
		"capget",
		"capset",
		"chdir",
		"chmod",
		"chown",
		"clock_gettime",
		"clone",
		"clone3",
		"close",
		"close_range",
		"connect",
		"copy_file_range",
		"creat",
		"dup",
		"dup2",
		"dup3",
		"epoll_create",
		"epoll_create1",
		"epoll_ctl",
		"epoll_ctl_old",
		"epoll_pwait",
		"epoll_wait",
		"epoll_wait_old",
		"eventfd",
		"eventfd2",
		"execve",
		"execveat",
		"exit",
		"exit_group",
		"faccessat",
		"faccessat2",
		"fchmod",
		"fchmodat",
		"fchown",
		"fchown32",
		"fchownat",
		"fcntl",
		"fcntl64",
		"fdatasync",
		"flock",
		"fstat",
		"fstat64",
		"fstatfs",
		"fsync",
		"ftruncate",
		"futex",
		"futimens",
		"getcwd",
		"getdents",
		"getdents64",
		"getegid",
		"geteuid",
		"getgid",
		"getgroups",
		"getpeername",
		"getpgid",
		"getpgrp",
		"getpid",
		"getppid",
		"getpriority",
		"getrandom",
		"getresgid",
		"getresgid32",
		"getresuid",
		"getresuid32",
		"getrlimit",
		"getrusage",
		"getsid",
		"getsockname",
		"getsockopt",
		"gettid",
		"gettimeofday",
		"getuid",
		"getxattr",
		"inotify_add_watch",
		"inotify_init",
		"inotify_init1",
		"inotify_rm_watch",
		"ioctl",
		"ipc",
		"listen",
		"lseek",
		"lstat",
		"lstat64",
		"madvise",
		"memfd_create",
		"mkdir",
		"mkdirat",
		"mknod",
		"mknodat",
		"mmap",
		"mmap2",
		"mprotect",
		"mremap",
		"munmap",
		"nanosleep",
		"newfstatat",
		"open",
		"openat",
		"openat2",
		"pause",
		"perf_event_open",
		"pidfd_open",
		"pidfd_send_signal",
		"pipe",
		"pipe2",
		"poll",
		"ppoll",
		"prctl",
		"pread64",
		"prlimit64",
		"pselect6",
		"pwrite64",
		"read",
		"readlink",
		"readlinkat",
		"recvfrom",
		"recvmmsg",
		"recvmsg",
		"rename",
		"renameat",
		"renameat2",
		"restart_syscall",
		"rmdir",
		"rseq",
		"rt_sigaction",
		"rt_sigpending",
		"rt_sigprocmask",
		"rt_sigqueueinfo",
		"rt_sigreturn",
		"rt_sigsuspend",
		"rt_sigtimedwait",
		"rt_tgsigqueueinfo",
		"sched_getaffinity",
		"sched_yield",
		"seccomp",
		"select",
		"semtimedop",
		"send",
		"sendmmsg",
		"sendmsg",
		"sendto",
		"set_robust_list",
		"set_tid_address",
		"setgid",
		"setgid32",
		"setgroups",
		"setgroups32",
		"setitimer",
		"setns",
		"setpgid",
		"setresgid",
		"setresuid",
		"setrlimit",
		"setsid",
		"setsockopt",
		"setuid",
		"setuid32",
		"shutdown",
		"sigaltstack",
		"socket",
		"socketcall",
		"socketpair",
		"stat",
		"stat64",
		"statfs",
		"statx",
		"symlinkat",
		"sysinfo",
		"tgkill",
		"tkill",
		"umask",
		"uname",
		"unlink",
		"unlinkat",
		"utime",
		"utimensat",
		"utimes",
		"wait4",
		"waitid",
		"waitpid",
		"write",
		"writev",
	}
}

func syscallsForSystemProbe(ddaSpec *v2alpha1.DatadogAgentSpec) []string {
	syscalls := DefaultSyscallsForSystemProbe()

	hostBenchmarks := ddaSpec.Features.CSPM != nil &&
		ptr.Deref(ddaSpec.Features.CSPM.Enabled, false) &&
		ddaSpec.Features.CSPM.HostBenchmarks != nil &&
		ptr.Deref(ddaSpec.Features.CSPM.HostBenchmarks.Enabled, false) &&
		ptr.Deref(ddaSpec.Features.CSPM.RunInSystemProbe, false)
	if (ddaSpec.Features.CWS != nil &&
		ptr.Deref(ddaSpec.Features.CWS.Enabled, false) &&
		ddaSpec.Features.CWS.Enforcement != nil &&
		ptr.Deref(ddaSpec.Features.CWS.Enforcement.Enabled, false)) ||
		hostBenchmarks {
		syscalls = append(syscalls, "kill")
	}
	if hostBenchmarks {
		// OpenSCAP enters the host root with chroot and fchdir, and
		// libgcrypt locks its secure memory with mlock in FIPS mode.
		syscalls = append(syscalls, "chroot", "fchdir", "mlock", "munlock")
	}
	return syscalls
}

// DefaultSeccompConfigDataForSystemProbe returns configmap data for the default seccomp profile
func DefaultSeccompConfigDataForSystemProbe(ddaSpec *v2alpha1.DatadogAgentSpec) map[string]string {
	syscalls := fmt.Sprintf(`["%s"]`, strings.Join(syscallsForSystemProbe(ddaSpec), `","`))

	return map[string]string{
		"system-probe-seccomp.json": fmt.Sprintf(`{
			"defaultAction": "SCMP_ACT_ERRNO",
			"syscalls": [
				{
				"names": %s,
				"action": "SCMP_ACT_ALLOW",
				"args": null
				},
				{
				"names": [
					"setns"
				],
				"action": "SCMP_ACT_ALLOW",
				"args": [
					{
					"index": 1,
					"value": 1073741824,
					"valueTwo": 0,
					"op": "SCMP_CMP_EQ"
					}
				],
				"comment": "",
				"includes": {},
				"excludes": {}
				},
				{
				"names": [
					"kill"
				],
				"action": "SCMP_ACT_ALLOW",
				"args": [
					{
					"index": 1,
					"value": 0,
					"op": "SCMP_CMP_EQ"
					}
				],
				"comment": "allow process detection via kill",
				"includes": {},
				"excludes": {}
				}
			]
		}
		`, syscalls),
	}
}

// GetAgentRoleName returns the name of the role for the Agent
func GetAgentRoleName(dda metav1.Object) string {
	return fmt.Sprintf("%s-%s", dda.GetName(), constants.DefaultAgentResourceSuffix)
}

func getDefaultServiceAccountName(dda metav1.Object) string {
	return fmt.Sprintf("%s-%s", constants.GetDDAName(dda), constants.DefaultAgentResourceSuffix)
}

func agentImage() string {
	return images.GetLatestAgentImage()
}

func ddotCollectorImage() string {
	return images.GetLatestDdotCollectorImage()
}

func hostProfilerImage() string {
	return images.GetLatestHostProfilerImage()
}

func initContainers(dda metav1.Object, requiredContainers []apicommon.AgentContainerName) []corev1.Container {
	initContainers := []corev1.Container{
		initVolumeContainer(),
		initConfigContainer(dda),
	}
	for _, containerName := range requiredContainers {
		if containerName == apicommon.SystemProbeContainerName {
			initContainers = append(initContainers, initSeccompSetupContainer())
		}
	}

	return initContainers
}

func agentSingleContainer(dda metav1.Object) []corev1.Container {
	agentSingleContainer := corev1.Container{
		Name:           string(apicommon.UnprivilegedSingleAgentContainerName),
		Image:          agentImage(),
		Env:            envVarsForNodeAgent(dda),
		VolumeMounts:   volumeMountsForCoreAgent(),
		LivenessProbe:  constants.GetDefaultLivenessProbe(),
		ReadinessProbe: constants.GetDefaultReadinessProbe(),
		StartupProbe:   constants.GetDefaultStartupProbe(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}

	containers := []corev1.Container{
		agentSingleContainer,
	}

	return containers
}

func agentOptimizedContainers(dda metav1.Object, requiredContainers []apicommon.AgentContainerName) []corev1.Container {
	containers := []corev1.Container{coreAgentContainer(dda)}
	for _, containerName := range requiredContainers {
		switch containerName {
		case apicommon.CoreAgentContainerName:
			// Nothing to do. It's always required.
		case apicommon.TraceAgentContainerName:
			containers = append(containers, traceAgentContainer(dda))
		case apicommon.ProcessAgentContainerName:
			containers = append(containers, processAgentContainer(dda))
		case apicommon.SecurityAgentContainerName:
			containers = append(containers, securityAgentContainer(dda))
		case apicommon.SystemProbeContainerName:
			containers = append(containers, systemProbeContainer(dda))
		case apicommon.PrivateActionRunnerContainerName:
			containers = append(containers, privateActionRunnerContainer(dda))
		case apicommon.OtelAgent:
			containers = append(containers, otelAgentContainer(dda))
		case apicommon.HostProfiler:
			containers = append(containers, hostProfilerContainer(dda))
		case apicommon.AgentDataPlaneContainerName:
			containers = append(containers, agentDataPlaneContainer(dda))
		case apicommon.FlightRecorderContainerName:
			containers = append(containers, flightRecorderContainer(dda))
		case apicommon.AgentCheckRunnerContainerName:
			containers = append(containers, agentCheckRunnerContainer(dda))
		}
	}

	return containers
}

func coreAgentContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:           string(apicommon.CoreAgentContainerName),
		Image:          agentImage(),
		Command:        []string{"agent", "run"},
		Env:            envVarsForNodeAgent(dda),
		VolumeMounts:   volumeMountsForCoreAgent(),
		LivenessProbe:  constants.GetDefaultLivenessProbe(),
		ReadinessProbe: constants.GetDefaultReadinessProbe(),
		StartupProbe:   constants.GetDefaultStartupProbe(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func envVarsForNodeAgent(dda metav1.Object) []corev1.EnvVar {
	return append(envVarsForCoreAgent(dda), podNameEnvVar(), nodeNameEnvVar())
}

// isConfigStreamConsumerContainer reports whether the container reads the config stream consumer
// switch; the core agent is included so its streamed snapshot reports the same value.
func isConfigStreamConsumerContainer(name string) bool {
	switch apicommon.AgentContainerName(name) {
	case apicommon.CoreAgentContainerName,
		apicommon.UnprivilegedSingleAgentContainerName,
		apicommon.TraceAgentContainerName,
		apicommon.ProcessAgentContainerName,
		apicommon.SecurityAgentContainerName,
		apicommon.SystemProbeContainerName:
		return true
	}
	return false
}

// configStreamConsumerEnvVar disables config streaming by default: since Agent 7.85.0 consumers
// drop their own environment, which loses per-container settings.
func configStreamConsumerEnvVar() corev1.EnvVar {
	return corev1.EnvVar{
		Name:  DDRemoteAgentConfigStreamConsumerEnabled,
		Value: "false",
	}
}

func podNameEnvVar() corev1.EnvVar {
	return corev1.EnvVar{
		Name: DDPodName,
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{
				FieldPath: common.FieldPathMetaName,
			},
		},
	}
}

// nodeNameEnvVar gives the core agent its node name, so that it can resolve its hostname without
// querying the kubelet, which isn't always reachable yet on a new node.
func nodeNameEnvVar() corev1.EnvVar {
	return corev1.EnvVar{
		Name: common.DDKubeletNodeName,
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{
				FieldPath: common.FieldPathSpecNodeName,
			},
		},
	}
}

func traceAgentContainer(dda metav1.Object) corev1.Container {
	command := []string{
		"trace-agent",
		fmt.Sprintf("--config=%s", agentCustomConfigVolumePath),
	}

	const traceAgentLoaderMinVersion = "7.75.0-0"
	defaultIfVersionUnknown := false
	// The experimental per-container image override can later select a trace-agent
	// image older than the component image used here, after trace-loader was selected.
	if utils.IsAboveMinVersion(common.GetComponentVersion(dda, v2alpha1.NodeAgentComponentName), traceAgentLoaderMinVersion, &defaultIfVersionUnknown) {
		command = append([]string{"trace-loader", agentCustomConfigVolumePath}, command...)
	}
	return corev1.Container{
		Name:          string(apicommon.TraceAgentContainerName),
		Image:         agentImage(),
		Command:       command,
		Env:           envVarsForTraceAgent(dda),
		VolumeMounts:  volumeMountsForTraceAgent(),
		LivenessProbe: constants.GetDefaultTraceAgentProbe(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func processAgentContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.ProcessAgentContainerName),
		Image: agentImage(),
		Command: []string{
			"process-agent", fmt.Sprintf("--cfgpath=%s", agentCustomConfigVolumePath),
			fmt.Sprintf("--sysprobe-config=%s", systemProbeConfigVolumePath),
		},
		Env:          commonEnvVars(dda),
		VolumeMounts: volumeMountsForProcessAgent(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func otelAgentContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.OtelAgent),
		Image: ddotCollectorImage(),
		Command: []string{
			"otel-agent",
			"--core-config=" + agentCustomConfigVolumePath,
			"--sync-delay=30s",
		},
		Env:          commonEnvVars(dda),
		VolumeMounts: volumeMountsForOtelAgent(),
		// todo(mackjmr): remove once support for annotations is removed.
		// the otel-agent feature adds these ports if none are supplied by
		// the user.
		Ports: []corev1.ContainerPort{
			{
				Name:          "otel-grpc",
				ContainerPort: 4317,
				HostPort:      4317,
				Protocol:      corev1.ProtocolTCP,
			},
			{
				Name:          "otel-http",
				ContainerPort: 4318,
				HostPort:      4318,
				Protocol:      corev1.ProtocolTCP,
			},
		},
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func hostProfilerContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.HostProfiler),
		Image: hostProfilerImage(),
		Command: []string{
			"host-profiler",
			"--core-config=" + agentCustomConfigVolumePath,
		},
		Env: commonEnvVars(dda),
		// host-profiler needs the same base mounts as otel-agent (logs, config, auth, tmp);
		// the hostprofiler feature adds tracingfs on top via ManageNodeAgent.
		VolumeMounts: volumeMountsForOtelAgent(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func securityAgentContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.SecurityAgentContainerName),
		Image: agentImage(),
		Command: []string{
			"security-agent",
			"start", fmt.Sprintf("-c=%s", agentCustomConfigVolumePath),
		},
		Env:          envVarsForSecurityAgent(dda),
		VolumeMounts: volumeMountsForSecurityAgent(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func systemProbeContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.SystemProbeContainerName),
		Image: agentImage(),
		Command: []string{
			"system-probe",
			fmt.Sprintf("--config=%s", systemProbeConfigVolumePath),
		},
		Env:          commonEnvVars(dda),
		VolumeMounts: volumeMountsForSystemProbe(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type:             corev1.SeccompProfileTypeLocalhost,
				LocalhostProfile: ptr.To(common.SystemProbeSeccompProfileName),
			},
		},
	}
}

func privateActionRunnerContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.PrivateActionRunnerContainerName),
		Image: agentImage(),
		Command: []string{
			"/opt/datadog-agent/embedded/bin/privateactionrunner",
			"run",
			fmt.Sprintf("-c=%s", agentCustomConfigVolumePath),
			fmt.Sprintf("-E=%s", privateactionrunner.PrivateActionRunnerConfigPath),
		},
		Env:          commonEnvVars(dda),
		VolumeMounts: volumeMountsForPrivateActionRunner(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func agentDataPlaneContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.AgentDataPlaneContainerName),
		Image: agentImage(),
		Command: []string{
			"agent-data-plane",
			"--config",
			agentCustomConfigVolumePath,
			"run",
		},
		Env:            commonEnvVars(dda),
		VolumeMounts:   volumeMountsForAgentDataPlane(),
		LivenessProbe:  constants.GetDefaultAgentDataPlaneLivenessProbe(),
		ReadinessProbe: constants.GetDefaultAgentDataPlaneReadinessProbe(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func agentCheckRunnerContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.AgentCheckRunnerContainerName),
		Image: agentImage(),
		Command: []string{
			agentCheckRunnerBinaryPath,
			"--config",
			agentCustomConfigVolumePath,
			"run",
		},
		Env:          commonEnvVars(dda),
		VolumeMounts: volumeMountsForAgentCheckRunner(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func flightRecorderContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:  string(apicommon.FlightRecorderContainerName),
		Image: agentImage(),
		Command: []string{
			"/opt/datadog-agent/embedded/bin/flightrecorder",
		},
		Env:          commonEnvVars(dda),
		VolumeMounts: volumeMountsForFlightRecorder(),
		SecurityContext: &corev1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}
}

func initVolumeContainer() corev1.Container {
	return corev1.Container{
		Name:    "init-volume",
		Image:   agentImage(),
		Command: []string{"bash", "-c"},
		Args:    []string{"cp -r /etc/datadog-agent /opt"},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      common.ConfigVolumeName,
				MountPath: "/opt/datadog-agent",
			},
		},
	}
}

func initConfigContainer(dda metav1.Object) corev1.Container {
	return corev1.Container{
		Name:    "init-config",
		Image:   agentImage(),
		Command: []string{"bash", "-c"},
		Args: []string{
			"for script in $(find /etc/cont-init.d/ -type f -name '*.sh' | sort) ; do bash $script ; done",
		},
		VolumeMounts: volumeMountsForInitConfig(),
		Env:          envVarsForCoreAgent(dda),
	}
}

func initSeccompSetupContainer() corev1.Container {
	return corev1.Container{
		Name:  "seccomp-setup",
		Image: agentImage(),
		Command: []string{
			"cp",
			fmt.Sprintf("%s/%s", common.SeccompSecurityVolumePath, common.SystemProbeSeccompKey),
			fmt.Sprintf("%s/%s", common.SeccompRootVolumePath, common.SystemProbeSeccompProfileName),
		},
		VolumeMounts: volumeMountsForSeccompSetup(),
	}
}

func commonEnvVars(dda metav1.Object) []corev1.EnvVar {
	return []corev1.EnvVar{
		{
			Name:  common.KubernetesEnvVar,
			Value: "yes",
		},
		{
			Name:  common.DDClusterAgentEnabled,
			Value: strconv.FormatBool(true),
		},
		{
			Name:  common.DDClusterAgentKubeServiceName,
			Value: componentdca.GetClusterAgentServiceName(dda),
		},
		{
			Name:  common.DDKubernetesUseEndpointSlices,
			Value: "true",
		},
		{
			Name:  common.DDClusterAgentTokenName,
			Value: secrets.GetDefaultDCATokenSecretName(dda),
		},
		{
			Name:  common.DDAuthTokenFilePath,
			Value: filepath.Join(common.AuthVolumePath, "token"),
		},
		{
			Name: common.DDKubeletHost,
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					FieldPath: common.FieldPathStatusHostIP,
				},
			},
		},
	}
}

func envVarsForCoreAgent(dda metav1.Object) []corev1.EnvVar {
	commonEnvs := commonEnvVars(dda)
	envs := make([]corev1.EnvVar, 0, 3+len(commonEnvs))
	envs = append(envs, corev1.EnvVar{
		Name:  common.DDHealthPort,
		Value: strconv.Itoa(int(constants.DefaultAgentHealthPort)),
	})
	envs = append(envs, corev1.EnvVar{
		// we want to default it in 7.49.0
		// but in 7.50.0 it will be already defaulted in the agent process.
		Name:  DDContainerImageEnabled,
		Value: "true",
	})

	if images.IsJMXImage(common.AgentImageConfigForComponent(dda, v2alpha1.NodeAgentComponentName)) {
		envs = append(envs, corev1.EnvVar{
			Name:  common.DDJMXUseContainerSupport,
			Value: "true",
		})
	}
	return append(envs, commonEnvs...)
}

func envVarsForTraceAgent(dda metav1.Object) []corev1.EnvVar {
	commonEnvs := commonEnvVars(dda)
	envs := make([]corev1.EnvVar, 0, 3+len(commonEnvs))
	envs = append(envs,
		corev1.EnvVar{
			Name: common.DDAPMInstrumentationInstallID,
			ValueFrom: &corev1.EnvVarSource{
				ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: common.APMTelemetryConfigMapName,
					},
					Key: common.APMTelemetryInstallIDKey,
				},
			},
		},
		corev1.EnvVar{
			Name: common.DDAPMInstrumentationInstallTime,
			ValueFrom: &corev1.EnvVarSource{
				ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: common.APMTelemetryConfigMapName,
					},
					Key: common.APMTelemetryInstallTimeKey,
				},
			},
		},
		corev1.EnvVar{
			Name: common.DDAPMInstrumentationInstallType,
			ValueFrom: &corev1.EnvVarSource{
				ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: common.APMTelemetryConfigMapName,
					},
					Key: common.APMTelemetryInstallTypeKey,
				},
			},
		},
	)
	return append(envs, commonEnvs...)
}

func envVarsForSecurityAgent(dda metav1.Object) []corev1.EnvVar {
	commonEnvs := commonEnvVars(dda)
	envs := make([]corev1.EnvVar, 0, 1+len(commonEnvs))
	envs = append(envs, corev1.EnvVar{
		Name:  "HOST_ROOT",
		Value: common.HostRootMountPath,
	})
	return append(envs, commonEnvs...)
}

func volumeMountsForInitConfig() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForChecksd(),
		common.GetVolumeMountForAuth(false),
		common.GetVolumeMountForConfd(),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForProc(),
		common.GetVolumeMountForRuntimeSocket(true),
	}
}

func volumesForAgent(dda metav1.Object, requiredContainers []apicommon.AgentContainerName) []corev1.Volume {
	volumes := []corev1.Volume{
		common.GetVolumeForLogs(),
		common.GetVolumeForAuth(false),
		common.GetVolumeInstallInfo(dda),
		common.GetVolumeForChecksd(),
		common.GetVolumeForConfd(),
		common.GetVolumeForConfig(),
		common.GetVolumeForProc(),
		common.GetVolumeForCgroups(),
		common.GetVolumeForOSRelease(),
		common.GetVolumeForDogstatsd(),
		common.GetVolumeForRuntimeSocket(),
		common.GetVolumeForRunPath(),
		common.GetVolumeForTmp(),
	}

	for _, containerName := range requiredContainers {
		if containerName == apicommon.SystemProbeContainerName {
			sysProbeVolumes := []corev1.Volume{
				common.GetVolumeForSecurity(dda),
				common.GetVolumeForSeccomp(),
			}
			volumes = append(volumes, sysProbeVolumes...)
		}
	}

	return volumes
}

func volumeMountsForCoreAgent() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForAuth(false),
		common.GetVolumeMountForInstallInfo(),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForProc(),
		common.GetVolumeMountForCgroups(),
		common.GetVolumeMountForOSRelease(),
		common.GetVolumeMountForDogstatsdSocket(false),
		common.GetVolumeMountForRuntimeSocket(true),
		common.GetVolumeMountForRunPath(),
		common.GetVolumeMountForTmp(),
	}
}

func volumeMountsForTraceAgent() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForProc(),
		common.GetVolumeMountForCgroups(),
		common.GetVolumeMountForAuth(true),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForDogstatsdSocket(false),
		common.GetVolumeMountForRuntimeSocket(true),
		common.GetVolumeMountForRunPath(),
		common.GetVolumeMountForTmp(),
	}
}

func volumeMountsForProcessAgent() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForAuth(true),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForDogstatsdSocket(false),
		common.GetVolumeMountForRuntimeSocket(true),
		common.GetVolumeMountForProc(),
		common.GetVolumeMountForOSRelease(),
		common.GetVolumeMountForRunPath(),
		common.GetVolumeMountForTmp(),
	}
}

func volumeMountsForSecurityAgent() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForAuth(true),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForDogstatsdSocket(false),
		common.GetVolumeMountForRuntimeSocket(true),
		common.GetVolumeMountForRunPath(),
		common.GetVolumeMountForTmp(),
	}
}

func volumeMountsForSystemProbe() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForAuth(true),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForProc(),
		common.GetVolumeMountForRunPath(),
		common.GetVolumeMountForTmp(),
		common.GetVolumeMountForDogstatsdSocket(false),
	}
}

func volumeMountsForPrivateActionRunner() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForAuth(false),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForDogstatsdSocket(false),
		common.GetVolumeMountForRunPath(),
		common.GetVolumeMountForTmp(),
	}
}

func volumeMountsForSeccompSetup() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForSecurity(),
		common.GetVolumeMountForSeccomp(),
	}
}

func volumeMountsForOtelAgent() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForAuth(true),
		common.GetVolumeMountForTmp(),
		common.GetVolumeMountForRunPath(),
	}
}

func volumeMountsForAgentDataPlane() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		common.GetVolumeMountForRunPath(),
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForAuth(true),
		common.GetVolumeMountForConfig(),
		common.GetVolumeMountForDogstatsdSocket(false),
		common.GetVolumeMountForRuntimeSocket(true),
		common.GetVolumeMountForProc(),
		common.GetVolumeMountForCgroups(),
		common.GetVolumeMountForTmp(),
	}
}

// volumeMountsForAgentCheckRunner returns the mounts the Check Runner needs, a subset of
// the Data Plane's. ACR talks to the kubelet over the projected service account token, so
// it needs neither the runtime socket nor proc/cgroups.
func volumeMountsForAgentCheckRunner() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		// Source of datadog.yaml.
		common.GetVolumeMountForConfig(),
		// Token and cert to authenticate to the Core Agent's IPC endpoint. The auth volume is a
		// pod-scoped emptyDir, the only way to share them between containers.
		common.GetVolumeMountForAuth(true),
		// /opt/datadog-agent/run should always be writable
		common.GetVolumeMountForRunPath(),
		common.GetVolumeMountForLogs(),
		// Python checks allocate temporary files via tempfile and the root filesystem is
		// read-only; without a writable /tmp the disk check fails with "No usable temporary
		// directory found".
		common.GetVolumeMountForTmp(),
	}
}

func volumeMountsForFlightRecorder() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		{
			Name:      common.FlightRecorderSocketVolumeName,
			MountPath: common.FlightRecorderSocketPath,
		},
		{
			Name:      common.FlightRecorderDataVolumeName,
			MountPath: common.FlightRecorderDataPath,
		},
		common.GetVolumeMountForRunPath(),
	}
}
