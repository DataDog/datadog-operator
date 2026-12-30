// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package flare

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"path"

	corev1 "k8s.io/api/core/v1"
)

const (
	// DefaultLogTailLines caps the lines collected per container log.
	DefaultLogTailLines int64 = 10000
	// DefaultLogLimitBytes caps the bytes collected per container log.
	DefaultLogLimitBytes int64 = 10 * 1024 * 1024
	// DefaultLogHeadLines caps the lines collected from the start of a
	// container log, when the tail doesn't hold the whole log.
	DefaultLogHeadLines int64 = 2000
	// DefaultLogHeadBytes caps the bytes collected from the start of a
	// container log.
	DefaultLogHeadBytes int64 = 1024 * 1024
	// ReplicaLogTailLines caps the lines collected per container log of an
	// Operator replica that isn't handling the flare. It has no head log.
	ReplicaLogTailLines int64 = 500
)

// LogLimits bounds the logs collected from a pod. The zero value uses the
// Env limits, or the package defaults, and collects the head of a truncated
// log.
type LogLimits struct {
	// TailLines caps the lines of each container log. Env.LogTailLines, or
	// DefaultLogTailLines, if 0.
	TailLines int64
	// NoHead skips the head of a truncated log.
	NoHead bool
}

// SkippedReason values of OperatorPodSummary.
const (
	// SkippedTooManyReplicas means the pod's logs were not collected because
	// the Operator has more replicas than MaxOperatorReplicasWithLogs.
	SkippedTooManyReplicas = "too-many-replicas"
	// SkippedNoClientset means the logs could not be read.
	SkippedNoClientset = "no-clientset"
)

// OperatorPod is an Operator pod of a flare, and the logs to collect from it.
type OperatorPod struct {
	Pod corev1.Pod
	// Limits bounds the logs. Ignored when SkippedReason is set.
	Limits LogLimits
	// SkippedReason, when set, means the pod's logs are not collected.
	SkippedReason string
}

// OperatorPodSummary is an Operator pod in operator/pods.yaml.
type OperatorPodSummary struct {
	PodSummary
	LogsCollected bool   `json:"logsCollected"`
	SkippedReason string `json:"skippedReason,omitempty"`
}

// CollectPodLogs writes the logs of every container of a pod, and of the
// previous container after a restart, to dir/<pod>/<container>[.previous].log.
// When the tail is truncated, the start of the log (the startup lines) is also
// written to <container>[.previous].head.log. Only use it for Operator pods:
// the Agent and Cluster Agent flares collect their own logs.
func CollectPodLogs(ctx context.Context, c *Collection, dir string, pod *corev1.Pod) {
	CollectPodLogsWithLimits(ctx, c, dir, pod, LogLimits{})
}

// CollectPodLogsWithLimits is CollectPodLogs with per-pod limits. It returns
// false when the logs could not be read at all.
func CollectPodLogsWithLimits(ctx context.Context, c *Collection, dir string, pod *corev1.Pod, limits LogLimits) bool {
	if c.Env.Clientset == nil {
		c.Warn(fmt.Errorf("unable to collect the logs of %s: no Kubernetes clientset", pod.Name))
		return false
	}
	restarts := map[string]int32{}
	for _, status := range pod.Status.ContainerStatuses {
		restarts[status.Name] = status.RestartCount
	}
	for _, status := range pod.Status.InitContainerStatuses {
		restarts[status.Name] = status.RestartCount
	}

	containers := append([]corev1.Container{}, pod.Spec.InitContainers...)
	containers = append(containers, pod.Spec.Containers...)
	for _, container := range containers {
		base := path.Join(dir, safeName(pod.Name), safeName(container.Name))
		collectContainerLogs(ctx, c, pod, container.Name, false, base, limits)
		if restarts[container.Name] > 0 {
			collectContainerLogs(ctx, c, pod, container.Name, true, base+".previous", limits)
		}
	}
	return true
}

// collectContainerLogs writes the tail of a container log to base.log and,
// when the tail is truncated, its head to base.head.log.
func collectContainerLogs(ctx context.Context, c *Collection, pod *corev1.Pod, container string, previous bool, base string, limits LogLimits) {
	truncated, err := collectContainerLog(ctx, c, pod, container, previous, false, base+".log", limits)
	c.Warn(err)
	if err == nil && truncated && !limits.NoHead {
		_, err = collectContainerLog(ctx, c, pod, container, previous, true, base+".head.log", limits)
		c.Warn(err)
	}
}

// collectContainerLog writes the tail of a container log, or its first lines
// when head is true. It returns true when the tail may not hold the whole log.
func collectContainerLog(ctx context.Context, c *Collection, pod *corev1.Pod, container string, previous, head bool, name string, limits LogLimits) (bool, error) {
	lines, limitBytes, what := c.Env.LogTailLines, c.Env.LogLimitBytes, "the logs"
	if limits.TailLines > 0 {
		lines = limits.TailLines
	}
	if lines <= 0 {
		lines = DefaultLogTailLines
	}
	if limitBytes <= 0 {
		limitBytes = DefaultLogLimitBytes
	}
	opts := &corev1.PodLogOptions{Container: container, Previous: previous, TailLines: &lines}
	if head {
		lines, limitBytes, what = c.Env.LogHeadLines, c.Env.LogHeadBytes, "the first lines of the logs"
		if lines <= 0 {
			lines = DefaultLogHeadLines
		}
		if limitBytes <= 0 {
			limitBytes = DefaultLogHeadBytes
		}
		opts.TailLines = nil
	}
	opts.LimitBytes = &limitBytes

	// Canceling the context when done stops the API server from sending the
	// rest of the log.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.Env.Clientset.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, opts).Stream(ctx)
	if err != nil {
		return false, fmt.Errorf("unable to get %s of %s/%s (previous: %t): %w", what, pod.Name, container, previous, err)
	}
	defer stream.Close()

	var data bytes.Buffer
	reader := bufio.NewReader(io.LimitReader(stream, limitBytes))
	for n := int64(0); !head || n < lines; n++ {
		line, err := reader.ReadBytes('\n')
		data.Write(line)
		if err == io.EOF {
			break
		}
		if err != nil {
			return false, fmt.Errorf("unable to read %s of %s/%s: %w", what, pod.Name, container, err)
		}
	}
	truncated := int64(data.Len()) >= limitBytes || int64(bytes.Count(data.Bytes(), []byte{'\n'})) >= lines
	return truncated, c.AddText(name, data.Bytes())
}

// CollectOperatorPods writes a summary of the Operator pods to
// operator/pods.yaml and their logs, with the default limits, to
// operator/logs.
func CollectOperatorPods(ctx context.Context, c *Collection, pods []corev1.Pod) error {
	operatorPods := make([]OperatorPod, 0, len(pods))
	for i := range pods {
		operatorPods = append(operatorPods, OperatorPod{Pod: pods[i]})
	}
	return CollectOperatorPodLogs(ctx, c, operatorPods)
}

// CollectOperatorPodLogs writes a summary of every pod to operator/pods.yaml,
// and the logs of the pods that aren't skipped, each with its own limits, to
// operator/logs.
func CollectOperatorPodLogs(ctx context.Context, c *Collection, pods []OperatorPod) error {
	summaries := make([]OperatorPodSummary, 0, len(pods))
	for i := range pods {
		summary := OperatorPodSummary{PodSummary: SummarizePod(&pods[i].Pod), SkippedReason: pods[i].SkippedReason}
		if summary.SkippedReason == "" {
			summary.LogsCollected = CollectPodLogsWithLimits(ctx, c, "operator/logs", &pods[i].Pod, pods[i].Limits)
			if !summary.LogsCollected {
				summary.SkippedReason = SkippedNoClientset
			}
		}
		summaries = append(summaries, summary)
	}
	return c.AddYAML("operator/pods.yaml", summaries)
}
