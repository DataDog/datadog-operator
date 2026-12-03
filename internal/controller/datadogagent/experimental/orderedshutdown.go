// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package experimental

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

const (
	// OrderedShutdownGracePeriodSeconds is the node Agent pod's minimum grace
	// period with ordered shutdown: system-probe's teardown plus the other
	// containers' own shutdown, which only starts once system-probe has exited.
	OrderedShutdownGracePeriodSeconds int64 = 190

	// nativeSidecarMinKubernetesVersion is the first version where native
	// sidecar containers (restartable init containers, KEP-753) are on by
	// default and terminated after the regular containers. On older API servers
	// or kubelets the restartPolicy field is dropped or ignored, so the sidecars
	// would run as blocking init containers and the pod would never start.
	nativeSidecarMinKubernetesVersion = "1.29.0-0"

	// DefaultContainerAnnotation tells kubectl which container `kubectl exec`
	// and `kubectl logs` use when -c is omitted. Without it they would pick
	// system-probe, the only regular container.
	DefaultContainerAnnotation = "kubectl.kubernetes.io/default-container"
)

// IsOrderedShutdownEnabled reports whether the DDA/DDAI opted in to ordered
// shutdown of the node Agent pod with the
// experimental.agent.datadoghq.com/ordered-shutdown annotation.
func IsOrderedShutdownEnabled(obj metav1.Object) bool {
	return strings.EqualFold(getExperimentalAnnotation(obj, ExperimentalOrderedShutdownSubkey), "true")
}

// NativeSidecarsSupported reports whether the API server and every kubelet run
// a Kubernetes version with native sidecar containers on by default. It
// returns the reason when they don't. An unknown or unparsable version counts
// as unsupported, so the pod keeps its usual shape.
func NativeSidecarsSupported(apiServerVersion string, kubeletVersions map[string]string) (bool, string) {
	if !utils.IsAboveMinVersion(apiServerVersion, nativeSidecarMinKubernetesVersion, new(false)) {
		return false, fmt.Sprintf("API server version %q is older than %s or unknown", apiServerVersion, nativeSidecarMinKubernetesVersion)
	}
	for _, node := range slices.Sorted(maps.Keys(kubeletVersions)) {
		if v := kubeletVersions[node]; !utils.IsAboveMinVersion(v, nativeSidecarMinKubernetesVersion, new(false)) {
			return false, fmt.Sprintf("kubelet version %q on node %q is older than %s or unknown", v, node, nativeSidecarMinKubernetesVersion)
		}
	}
	return true, ""
}

// ApplyOrderedShutdown makes system-probe stop before every other container of
// the node Agent pod, so a slow system-probe teardown doesn't lengthen the
// collection gap of the other containers.
//
// Every container but system-probe becomes a native sidecar: an init container
// with restartPolicy Always, appended after the real init containers.
// system-probe stays the only regular container. On pod termination the kubelet
// stops the regular containers first and the sidecars only once those have
// exited, in reverse order. A sidecar restarted on its own (failed liveness
// probe, crash) restarts at once and never waits for system-probe.
//
// The core agent is the last sidecar: sidecars start one after the other, each
// once the previous one has started, and the core agent's startup probe would
// otherwise hold back the others. So it is also the first sidecar to stop.
//
// It is a no-op without a system-probe container or when it is the only
// container. It must run after the features and the user overrides so it sees
// the final container list, and only on clusters where NativeSidecarsSupported.
func ApplyOrderedShutdown(logger logr.Logger, manager feature.PodTemplateManagers) {
	logger = logger.WithName("OrderedShutdown")
	tmpl := manager.PodTemplateSpec()
	podSpec := &tmpl.Spec

	spIdx := slices.IndexFunc(podSpec.Containers, func(c corev1.Container) bool {
		return c.Name == string(apicommon.SystemProbeContainerName)
	})
	if spIdx < 0 {
		logger.V(1).Info("Ordered shutdown not applied: no system-probe container")
		return
	}
	if len(podSpec.Containers) == 1 {
		logger.V(1).Info("Ordered shutdown not applied: system-probe is the only container")
		return
	}

	always := corev1.ContainerRestartPolicyAlways
	sidecars := make([]corev1.Container, 0, len(podSpec.Containers)-1)
	var coreAgent *corev1.Container
	for i := range podSpec.Containers {
		c := podSpec.Containers[i]
		if i == spIdx {
			continue
		}
		c.RestartPolicy = &always
		if c.Name == string(apicommon.CoreAgentContainerName) {
			coreAgent = &c
			continue
		}
		sidecars = append(sidecars, c)
	}
	if coreAgent != nil {
		sidecars = append(sidecars, *coreAgent)
	}

	podSpec.InitContainers = append(podSpec.InitContainers, sidecars...)
	podSpec.Containers = []corev1.Container{podSpec.Containers[spIdx]}

	// The kubelet gives the sidecars what is left of the pod's grace period once
	// system-probe has exited. A longer one is kept.
	grace := OrderedShutdownGracePeriodSeconds
	if podSpec.TerminationGracePeriodSeconds != nil && *podSpec.TerminationGracePeriodSeconds > grace {
		grace = *podSpec.TerminationGracePeriodSeconds
	}
	podSpec.TerminationGracePeriodSeconds = &grace

	if coreAgent != nil {
		if tmpl.Annotations == nil {
			tmpl.Annotations = map[string]string{}
		}
		if _, ok := tmpl.Annotations[DefaultContainerAnnotation]; !ok {
			tmpl.Annotations[DefaultContainerAnnotation] = string(apicommon.CoreAgentContainerName)
		}
	}

	logger.V(1).Info("Ordered shutdown applied: system-probe is the only regular container",
		"sidecars", len(sidecars), "terminationGracePeriodSeconds", grace)
}
