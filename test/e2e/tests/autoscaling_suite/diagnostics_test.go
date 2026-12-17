// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2026-present Datadog, Inc.

package autoscalingsuite

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	podIdentityAgentName = "eks-pod-identity-agent"
	kubeSystemNamespace  = "kube-system"

	diagnosticsTimeout        = 3 * time.Minute
	diagnosticsMaxEvents      = 15
	diagnosticsMaxPodsPerNode = 30
	diagnosticsLogLines       = 40
	diagnosticsMaxMessage     = 300
)

// logInstallDiagnostics logs the state of what an install or an update of the
// Karpenter stack depends on, to find out why it failed or hung.
//
// The state is gone as soon as the cluster is torn down, and the install
// command only reports a CloudFormation failure when it gets to see one: when
// it is killed by the test timeout it prints nothing, which is how
// "signal: killed" hides a stack stuck on a single resource, for instance the
// EKS Pod Identity addon (see TestAutoscalingInstallModeExistingNodes).
//
// It is best-effort and never fails the test: each part logs its own errors.
func (s *autoscalingSuite) logInstallDiagnostics() {
	t := s.T()

	// The context of the failed command may have expired, hence a fresh one.
	ctx, cancel := context.WithTimeout(t.Context(), diagnosticsTimeout)
	defer cancel()

	var b strings.Builder
	s.writeCloudFormationDiagnostics(ctx, &b)
	s.writePodIdentityAddonDiagnostics(ctx, &b)
	s.writeKubernetesDiagnostics(ctx, &b)

	t.Logf("Install diagnostics:\n%s", b.String())
}

// writeCloudFormationDiagnostics writes the latest events of the Karpenter stacks.
func (s *autoscalingSuite) writeCloudFormationDiagnostics(ctx context.Context, w io.Writer) {
	fmt.Fprintln(w, "== CloudFormation stack events (newest first)")

	for _, stackName := range []string{
		"dd-karpenter-" + s.clusterName + "-karpenter",
		"dd-karpenter-" + s.clusterName + "-dd-karpenter",
	} {
		out, err := s.cfnClient.DescribeStackEvents(ctx, &cloudformation.DescribeStackEventsInput{
			StackName: awssdk.String(stackName),
		})
		if err != nil {
			fmt.Fprintf(w, "%s: %v\n", stackName, err)
			continue
		}

		fmt.Fprintf(w, "%s:\n", stackName)
		for i, event := range out.StackEvents {
			if i == diagnosticsMaxEvents {
				break
			}
			fmt.Fprintf(w, "  %s %s %s %s\n",
				awssdk.ToTime(event.Timestamp).UTC().Format(time.RFC3339),
				awssdk.ToString(event.LogicalResourceId),
				event.ResourceStatus,
				truncate(awssdk.ToString(event.ResourceStatusReason)),
			)
		}
	}
}

// writePodIdentityAddonDiagnostics writes the status and the health issues of
// the EKS Pod Identity addon, which the existing-nodes install creates and
// waits for.
func (s *autoscalingSuite) writePodIdentityAddonDiagnostics(ctx context.Context, w io.Writer) {
	fmt.Fprintf(w, "== EKS addon %s\n", podIdentityAgentName)

	out, err := eks.NewFromConfig(s.awsCfg).DescribeAddon(ctx, &eks.DescribeAddonInput{
		ClusterName: awssdk.String(s.clusterName),
		AddonName:   awssdk.String(podIdentityAgentName),
	})
	if err != nil {
		fmt.Fprintf(w, "%v\n", err)
		return
	}

	addon := out.Addon
	fmt.Fprintf(w, "status=%s version=%s\n", addon.Status, awssdk.ToString(addon.AddonVersion))
	if addon.Health != nil {
		for _, issue := range addon.Health.Issues {
			fmt.Fprintf(w, "health issue %s: %s (resources: %s)\n",
				issue.Code, truncate(awssdk.ToString(issue.Message)), strings.Join(issue.ResourceIds, ", "))
		}
	}
}

// writeKubernetesDiagnostics writes the nodes with their pods, the Pod
// Identity agent DaemonSet, the pods that are not healthy in kube-system, the
// Karpenter pods with their logs, and the recent warning events of both
// namespaces.
func (s *autoscalingSuite) writeKubernetesDiagnostics(ctx context.Context, w io.Writer) {
	client := s.Env().KubernetesCluster.Client()

	s.writeNodeDiagnostics(ctx, w)

	fmt.Fprintf(w, "== DaemonSet %s/%s\n", kubeSystemNamespace, podIdentityAgentName)
	if ds, err := client.AppsV1().DaemonSets(kubeSystemNamespace).Get(ctx, podIdentityAgentName, metav1.GetOptions{}); err != nil {
		fmt.Fprintf(w, "%v\n", err)
	} else {
		fmt.Fprintf(w, "desired=%d current=%d ready=%d unavailable=%d\n",
			ds.Status.DesiredNumberScheduled, ds.Status.CurrentNumberScheduled, ds.Status.NumberReady, ds.Status.NumberUnavailable)
	}

	for _, namespace := range []string{kubeSystemNamespace, karpenterNamespace} {
		fmt.Fprintf(w, "== Pods in %s\n", namespace)
		pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			fmt.Fprintf(w, "%v\n", err)
			continue
		}

		for _, pod := range pods.Items {
			healthy := isPodHealthy(&pod)
			// kube-system is noisy: only report what is not healthy there, and the Pod Identity agent.
			if namespace == kubeSystemNamespace && healthy && !strings.HasPrefix(pod.Name, podIdentityAgentName) {
				continue
			}
			writePodDiagnostics(w, &pod)

			if namespace == karpenterNamespace {
				s.writePodLogs(ctx, w, &pod)
			}
		}

		writeWarningEvents(ctx, w, s, namespace)
	}
}

// writeNodeDiagnostics writes each node with its details, what the pods on it
// request out of what it can allocate, and these pods: what a pod that does
// not fit, or does not start, is competing with.
func (s *autoscalingSuite) writeNodeDiagnostics(ctx context.Context, w io.Writer) {
	client := s.Env().KubernetesCluster.Client()

	fmt.Fprintln(w, "== Nodes")
	nodes, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		fmt.Fprintf(w, "%v\n", err)
		return
	}

	podsByNode := map[string][]*corev1.Pod{}
	pods, err := client.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		fmt.Fprintf(w, "pods: %v\n", err)
	} else {
		for i := range pods.Items {
			pod := &pods.Items[i]
			if pod.Spec.NodeName != "" && pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
				podsByNode[pod.Spec.NodeName] = append(podsByNode[pod.Spec.NodeName], pod)
			}
		}
	}

	for i := range nodes.Items {
		writeNodeWithPods(w, &nodes.Items[i], podsByNode[nodes.Items[i].Name])
	}
}

func writeNodeWithPods(w io.Writer, node *corev1.Node, pods []*corev1.Pod) {
	ready := &corev1.NodeCondition{Type: corev1.NodeReady, Status: corev1.ConditionUnknown}
	for i := range node.Status.Conditions {
		if node.Status.Conditions[i].Type == corev1.NodeReady {
			ready = &node.Status.Conditions[i]
		}
	}
	fmt.Fprintf(w, "%s ready=%s type=%s arch=%s zone=%s created=%s\n",
		node.Name, ready.Status, node.Labels[corev1.LabelInstanceTypeStable], node.Labels[corev1.LabelArchStable],
		node.Labels[corev1.LabelTopologyZone], node.CreationTimestamp.UTC().Format(time.RFC3339))
	if ready.Status != corev1.ConditionTrue {
		fmt.Fprintf(w, "  Ready condition: %s %s (last heartbeat %s)\n",
			ready.Reason, truncate(ready.Message), ready.LastHeartbeatTime.UTC().Format(time.RFC3339))
	}
	if node.DeletionTimestamp != nil {
		fmt.Fprintf(w, "  deleting since %s\n", node.DeletionTimestamp.UTC().Format(time.RFC3339))
	}
	if len(node.Finalizers) > 0 {
		fmt.Fprintf(w, "  finalizers: %s\n", strings.Join(node.Finalizers, ", "))
	}
	if nodePool := node.Labels["karpenter.sh/nodepool"]; nodePool != "" {
		fmt.Fprintf(w, "  Karpenter NodePool: %s\n", nodePool)
	}
	if len(node.Spec.Taints) > 0 {
		taints := make([]string, 0, len(node.Spec.Taints))
		for _, taint := range node.Spec.Taints {
			taints = append(taints, fmt.Sprintf("%s=%s:%s", taint.Key, taint.Value, taint.Effect))
		}
		fmt.Fprintf(w, "  taints: %s\n", strings.Join(taints, ", "))
	}
	if node.Spec.ProviderID != "" {
		fmt.Fprintf(w, "  providerID: %s\n", node.Spec.ProviderID)
	}

	requests := make(map[*corev1.Pod]*podRequest, len(pods))
	var cpu, memory resource.Quantity
	for _, pod := range pods {
		requests[pod] = requestsOf(pod)
		cpu.Add(requests[pod].cpu)
		memory.Add(requests[pod].memory)
	}
	fmt.Fprintf(w, "  allocatable cpu=%s memory=%s; requested by %d pod(s) cpu=%s (%s) memory=%s (%s)\n",
		node.Status.Allocatable.Cpu(), node.Status.Allocatable.Memory(), len(pods),
		&cpu, percent(cpu.MilliValue(), node.Status.Allocatable.Cpu().MilliValue()),
		&memory, percent(memory.Value(), node.Status.Allocatable.Memory().Value()))

	// The pods that request the most first.
	sort.Slice(pods, func(i, j int) bool {
		if ci, cj := requests[pods[i]].cpu.MilliValue(), requests[pods[j]].cpu.MilliValue(); ci != cj {
			return ci > cj
		}
		return pods[i].Namespace+"/"+pods[i].Name < pods[j].Namespace+"/"+pods[j].Name
	})
	for i, pod := range pods {
		if i == diagnosticsMaxPodsPerNode {
			fmt.Fprintf(w, "    … and %d more\n", len(pods)-i)
			break
		}
		request := requests[pod]
		fmt.Fprintf(w, "    %s/%s phase=%s cpu=%s memory=%s\n",
			pod.Namespace, pod.Name, pod.Status.Phase, &request.cpu, &request.memory)
	}
}

// podRequest is the CPU and the memory that a pod requests.
type podRequest struct {
	cpu, memory resource.Quantity
}

// requestsOf returns what the scheduler counts for a pod: the sum of the
// requests of its containers, or the request of its largest init container if
// that is higher. Pod overhead and sidecar init containers are not accounted for.
func requestsOf(pod *corev1.Pod) *podRequest {
	request := &podRequest{}
	for _, container := range pod.Spec.Containers {
		request.cpu.Add(*container.Resources.Requests.Cpu())
		request.memory.Add(*container.Resources.Requests.Memory())
	}
	for _, container := range pod.Spec.InitContainers {
		if cpu := container.Resources.Requests.Cpu(); cpu.Cmp(request.cpu) > 0 {
			request.cpu = cpu.DeepCopy()
		}
		if memory := container.Resources.Requests.Memory(); memory.Cmp(request.memory) > 0 {
			request.memory = memory.DeepCopy()
		}
	}
	return request
}

func percent(value, total int64) string {
	if total <= 0 {
		return "?%"
	}
	return fmt.Sprintf("%d%%", value*100/total)
}

func isPodHealthy(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, status := range pod.Status.ContainerStatuses {
		if !status.Ready {
			return false
		}
	}
	return true
}

// writePodDiagnostics writes a pod on one line, followed by what keeps it
// from being healthy: why it is not scheduled, and the state of its containers.
func writePodDiagnostics(w io.Writer, pod *corev1.Pod) {
	ready, restarts := 0, int32(0)
	for _, status := range pod.Status.ContainerStatuses {
		if status.Ready {
			ready++
		}
		restarts += status.RestartCount
	}
	fmt.Fprintf(w, "%s phase=%s ready=%d/%d restarts=%d node=%s\n",
		pod.Name, pod.Status.Phase, ready, len(pod.Status.ContainerStatuses), restarts, pod.Spec.NodeName)

	for _, condition := range pod.Status.Conditions {
		if condition.Status == corev1.ConditionFalse && condition.Message != "" {
			fmt.Fprintf(w, "  condition %s: %s %s\n", condition.Type, condition.Reason, truncate(condition.Message))
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if waiting := status.State.Waiting; waiting != nil {
			fmt.Fprintf(w, "  container %s waiting: %s %s\n", status.Name, waiting.Reason, truncate(waiting.Message))
		}
		if terminated := status.LastTerminationState.Terminated; terminated != nil {
			fmt.Fprintf(w, "  container %s last termination: %s exit code %d %s\n",
				status.Name, terminated.Reason, terminated.ExitCode, truncate(terminated.Message))
		}
	}
}

// writePodLogs writes the tail of the logs of each container of a pod.
func (s *autoscalingSuite) writePodLogs(ctx context.Context, w io.Writer, pod *corev1.Pod) {
	for _, container := range pod.Spec.Containers {
		logs, err := s.Env().KubernetesCluster.Client().CoreV1().Pods(pod.Namespace).
			GetLogs(pod.Name, &corev1.PodLogOptions{Container: container.Name, TailLines: new(int64(diagnosticsLogLines))}).
			DoRaw(ctx)
		if err != nil {
			fmt.Fprintf(w, "  logs of container %s: %v\n", container.Name, err)
			continue
		}
		fmt.Fprintf(w, "  last %d log lines of container %s:\n%s\n", diagnosticsLogLines, container.Name, indent(string(logs), "    "))
	}
}

// writeWarningEvents writes the latest warning events of a namespace.
func writeWarningEvents(ctx context.Context, w io.Writer, s *autoscalingSuite, namespace string) {
	events, err := s.Env().KubernetesCluster.Client().CoreV1().Events(namespace).List(ctx, metav1.ListOptions{
		FieldSelector: "type=" + corev1.EventTypeWarning,
	})
	if err != nil {
		fmt.Fprintf(w, "warning events in %s: %v\n", namespace, err)
		return
	}

	eventTime := func(event *corev1.Event) time.Time {
		if !event.LastTimestamp.IsZero() {
			return event.LastTimestamp.Time
		}
		return event.CreationTimestamp.Time
	}
	items := events.Items
	sort.Slice(items, func(i, j int) bool { return eventTime(&items[i]).After(eventTime(&items[j])) })

	fmt.Fprintf(w, "== Warning events in %s (newest first)\n", namespace)
	for i := range items {
		if i == diagnosticsMaxEvents {
			break
		}
		event := &items[i]
		fmt.Fprintf(w, "%s %s/%s %s x%d: %s\n",
			eventTime(event).UTC().Format(time.RFC3339), event.InvolvedObject.Kind, event.InvolvedObject.Name,
			event.Reason, event.Count, truncate(event.Message))
	}
}

func truncate(message string) string {
	if len(message) <= diagnosticsMaxMessage {
		return message
	}
	return message[:diagnosticsMaxMessage] + "…"
}

func indent(text, prefix string) string {
	return prefix + strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", "\n"+prefix)
}
