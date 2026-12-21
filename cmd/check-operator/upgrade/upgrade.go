// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/plugin/common"
)

// Options provides information required to manage canary.
type Options struct {
	genericclioptions.IOStreams
	common.Options
	args               []string
	datadogAgentName   string
	checkPeriod        time.Duration
	checkTimeout       time.Duration
	agentCompletionPct float64
	agentCompletionMin int
	dcaMinUpToDate     int32
	clcMinUpToDate     int32
	skipNotReadyNodes  bool
	maxSkippedPct      float64
}

// NewOptions provides an instance of Options with default values.
func NewOptions(streams genericclioptions.IOStreams) *Options {
	opts := &Options{
		IOStreams:          streams,
		checkPeriod:        30 * time.Second,
		checkTimeout:       2 * time.Hour,
		agentCompletionPct: 0.95,
		agentCompletionMin: 10,
		dcaMinUpToDate:     1,
		clcMinUpToDate:     2,
		maxSkippedPct:      10,
	}

	opts.SetConfigFlags()

	if val, found := os.LookupEnv("AGENT_COMPLETION_PCT"); found {
		if iVal, err := strconv.ParseFloat(val, 64); err == nil {
			opts.agentCompletionPct = iVal / 100
		}
	}

	if val, found := os.LookupEnv("AGENT_COMPLETION_MIN"); found {
		if iVal, err := strconv.ParseInt(val, 10, 32); err == nil {
			opts.agentCompletionMin = int(iVal)
		}
	}

	if val, found := os.LookupEnv("DCA_MIN_UP_TO_DATE"); found {
		if iVal, err := strconv.ParseInt(val, 10, 32); err == nil {
			opts.dcaMinUpToDate = int32(iVal)
		}
	}

	if val, found := os.LookupEnv("CLC_MIN_UP_TO_DATE"); found {
		if iVal, err := strconv.ParseInt(val, 10, 32); err == nil {
			opts.clcMinUpToDate = int32(iVal)
		}
	}

	if val, found := os.LookupEnv("AGENT_SKIP_NOT_READY_NODES"); found {
		if bVal, err := strconv.ParseBool(val); err == nil {
			opts.skipNotReadyNodes = bVal
		}
	}

	if val, found := os.LookupEnv("AGENT_SKIP_NOT_READY_MAX_PCT"); found {
		if fVal, err := strconv.ParseFloat(val, 64); err == nil && fVal >= 0 && fVal <= 100 {
			opts.maxSkippedPct = fVal
		}
	}

	if val, found := os.LookupEnv("CHECK_TIMEOUT_MINUTES"); found {
		if iVal, err := strconv.ParseInt(val, 10, 32); err == nil {
			opts.checkTimeout = time.Duration(iVal) * time.Minute
		}
	}

	return opts
}

// NewCmdUpgrade provides a cobra command wrapping Options.
func NewCmdUpgrade(streams genericclioptions.IOStreams) *cobra.Command {
	o := NewOptions(streams)

	cmd := &cobra.Command{
		Use:          "upgrade [DatadogAgent name]",
		Short:        "Wait until the rolling-update of all agent components is finished",
		Example:      "./check-operator upgrade datadog-agent",
		SilenceUsage: true,
		RunE: func(c *cobra.Command, args []string) error {
			if err := o.Complete(c, args); err != nil {
				return err
			}
			if err := o.Validate(); err != nil {
				return err
			}

			return o.Run()
		},
	}

	o.ConfigFlags.AddFlags(cmd.Flags())

	return cmd
}

// Complete sets all information required for processing the command.
func (o *Options) Complete(cmd *cobra.Command, args []string) error {
	o.args = args
	if len(args) > 0 {
		o.datadogAgentName = args[0]
	}

	return o.Init(cmd)
}

// Validate ensures that all required arguments and flag values are provided.
func (o *Options) Validate() error {
	if o.datadogAgentName == "" {
		return fmt.Errorf("the DatadogAgent name is required")
	}

	return nil
}

func (o *Options) getV2Status() (common.StatusWrapper, error) {
	datadogAgent := &v2alpha1.DatadogAgent{}
	err := o.Client.Get(context.TODO(), client.ObjectKey{Namespace: o.UserNamespace, Name: o.datadogAgentName}, datadogAgent)
	if err != nil {
		if apierrors.IsNotFound(err) {

			return nil, err
		}

		return nil, fmt.Errorf("unable to get DatadogAgent, err: %w", err)
	}
	return common.NewV2StatusWrapper(datadogAgent), nil
}

func (o *Options) getDDAIs(ctx context.Context) ([]v1alpha1.DatadogAgentInternal, error) {
	ddais := &v1alpha1.DatadogAgentInternalList{}
	if err := o.Client.List(
		ctx,
		ddais,
		client.InNamespace(o.UserNamespace),
		client.MatchingLabels{apicommon.DatadogAgentNameLabelKey: o.datadogAgentName},
	); err != nil {
		return nil, fmt.Errorf("unable to list DatadogAgentInternals: %w", err)
	}

	return ddais.Items, nil
}

func isReconcileError(conditions []metav1.Condition) error {
	for _, condition := range conditions {
		switch {
		case condition.Type == "DatadogAgentReconcileError" && condition.Status == metav1.ConditionTrue:
			return fmt.Errorf("datadogAgent reconciliation error message: %s", condition.Message)
		case condition.Type == "DatadogAgentInternalReconcileError" && condition.Status == metav1.ConditionTrue:
			return fmt.Errorf("datadogAgentInternal reconciliation error message: %s", condition.Message)
		case condition.Type == "AgentReconcile" && condition.Status == metav1.ConditionFalse:
			return fmt.Errorf("agent reconciliation error message: %s", condition.Message)
		case condition.Type == "ClusterAgentReconcile" && condition.Status == metav1.ConditionFalse:
			return fmt.Errorf("cluster Agent reconciliation error message: %s", condition.Message)
		case condition.Type == "ClusterChecksRunnerReconcile" && condition.Status == metav1.ConditionFalse:
			return fmt.Errorf("cluster Check Runner reconciliation error message: %s", condition.Message)
		}
	}
	return nil
}

// Run use to run the command.
func (o *Options) Run() error {
	o.printOutf("Start checking rolling-update status (timeout: %s, agent pct: %f, agent min: %d, dca min: %d, clc min: %d, skip not-Ready nodes: %t, max skipped pct: %.0f)",
		o.checkTimeout, o.agentCompletionPct, o.agentCompletionMin, o.dcaMinUpToDate, o.clcMinUpToDate, o.skipNotReadyNodes, o.maxSkippedPct)
	checkFunc := func(ctx context.Context) (bool, error) {
		var agentDone, dcaDone, ccrDone, reconcileError bool
		var status common.StatusWrapper
		o.printOutf("v2alpha1 is available")
		status, err := o.getV2Status()

		if apierrors.IsNotFound(err) {
			o.printOutf("Got a not found error while getting %s/%s. Assuming this DatadogAgent CR has never been deployed in this environment", o.UserNamespace, o.datadogAgentName)
			return true, nil
		} else if err != nil {
			return false, fmt.Errorf("unable to get the DatadogAgent.status, err:%w", err)
		}

		if err = isReconcileError(status.GetStatusCondition()); err != nil {
			o.printOutf("received a reconcile error: %v", err)
			reconcileError = true
		}

		ddais, err := o.getDDAIs(ctx)
		if err != nil {
			return false, err
		}
		for i := range ddais {
			if err = isReconcileError(ddais[i].Status.Conditions); err != nil {
				o.printOutf("received a reconcile error for DatadogAgentInternal %s/%s: %v", ddais[i].Namespace, ddais[i].Name, err)
				reconcileError = true
			}
		}

		if !agentDone {
			agentDone = o.isAgentDoneSkippingNotReadyNodes(ctx, status.GetAgentStatus())
		}

		if !dcaDone {
			dcaDone = o.isDeploymentDone(status.GetClusterAgentStatus(), o.dcaMinUpToDate, "Cluster Agent")
		}

		if !ccrDone {
			ccrDone = o.isDeploymentDone(status.GetClusterChecksRunnerStatus(), o.clcMinUpToDate, "Cluster Check Runner")
		}

		if agentDone && dcaDone && ccrDone && !reconcileError {
			return true, nil
		}

		o.printOutf("One or multiple components are still upgrading...")

		if status.GetAgentStatus() != nil {
			o.printOutf("[Agent] nb pods: %d, nb updated pods: %d", status.GetAgentStatus().Current, status.GetAgentStatus().UpToDate)
		}

		if status.GetClusterAgentStatus() != nil {
			o.printOutf("[Cluster Agent] nb pods: %d, nb updated pods: %d", status.GetClusterAgentStatus().Replicas, status.GetClusterAgentStatus().UpdatedReplicas)
		}

		if status.GetClusterChecksRunnerStatus() != nil {
			o.printOutf("[Cluster Check Runner] nb pods: %d, nb updated pods: %d", status.GetClusterChecksRunnerStatus().Replicas, status.GetClusterChecksRunnerStatus().UpdatedReplicas)
		}

		return false, nil
	}

	return wait.PollUntilContextTimeout(context.Background(), o.checkPeriod, o.checkTimeout, false, checkFunc)
}

func (o *Options) isAgentDone(status *v2alpha1.DaemonSetStatus) bool {
	if status == nil {
		return true
	}

	if o.reachedAgentThreshold(int(status.Current), int(status.UpToDate)) {
		o.printOutf("[Agent] upgrade is now finished (reached threshold): %d, nb updated pods: %d, threshold pct: %f, min threshold: %d", status.Current, status.UpToDate, o.agentCompletionPct, o.agentCompletionMin)

		return true
	}

	return false
}

// errNoDiscount ends the not-Ready node discount without an error: the check uses the plain threshold.
var errNoDiscount = errors.New("not skipping not-Ready nodes")

// isAgentDoneSkippingNotReadyNodes runs isAgentDone. If it fails and skipNotReadyNodes is set, it
// runs it again without the nodes that cannot finish the rollout: existing not-Ready nodes whose
// Agent pod is out of date. Errors fall back to the plain result.
func (o *Options) isAgentDoneSkippingNotReadyNodes(ctx context.Context, status *v2alpha1.DaemonSetStatus) bool {
	if o.isAgentDone(status) {
		return true
	}
	if !o.skipNotReadyNodes {
		return false
	}

	current, upToDate, skipped, err := o.getNotReadyNodeDiscount(ctx, status)
	if errors.Is(err, errNoDiscount) {
		o.printOutf("[Agent] %v", err)
		return false
	}
	if err != nil {
		o.printOutf("[Agent] unable to count not-Ready nodes, not skipping any: %v", err)
		return false
	}

	o.printOutf("[Agent] skipping %d not-Ready nodes with an out-of-date Agent pod, counting %d nodes instead of %d", skipped, current-skipped, current)
	return o.isAgentDone(&v2alpha1.DaemonSetStatus{Current: int32(current - skipped), UpToDate: int32(upToDate)})
}

// getNotReadyNodeDiscount returns the live Agent node counts and the number of nodes to remove from
// Current.
func (o *Options) getNotReadyNodeDiscount(ctx context.Context, status *v2alpha1.DaemonSetStatus) (current, upToDate, skipped int, err error) {
	// Free test on the DatadogAgent status first, so that polls make no API call early in a rollout.
	if _, _, err = o.getSkipBounds(int(status.Current), int(status.UpToDate)); err != nil {
		return 0, 0, 0, err
	}

	daemonSets, err := o.getAgentDaemonSets(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	// The DatadogAgent status is copied from the DaemonSets at reconcile time and can lag behind
	// them, so the discount uses the live DaemonSet status.
	for i := range daemonSets {
		current += int(daemonSets[i].Status.CurrentNumberScheduled)
		upToDate += int(daemonSets[i].Status.UpdatedNumberScheduled)
	}
	minSkipped, maxSkipped, err := o.getSkipBounds(current, upToDate)
	if err != nil {
		return 0, 0, 0, err
	}

	// List nodes first so an RBAC error on nodes fails fast without streaming all Agent pods.
	notReadyNodes, err := o.getNotReadyNodes(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	pods, err := o.getAgentPods(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	skipped, err = computeNotReadyNodeDiscount(daemonSets, pods, notReadyNodes, minSkipped, maxSkipped)
	if err != nil {
		return 0, 0, 0, err
	}
	return current, upToDate, skipped, nil
}

// getSkipBounds returns the fewest nodes to skip for the Agent threshold to pass, and the most nodes
// the check can skip.
func (o *Options) getSkipBounds(current, upToDate int) (minSkipped, maxSkipped int, err error) {
	maxSkipped = int(float64(current) * o.maxSkippedPct / 100)
	for minSkipped = 1; minSkipped <= maxSkipped; minSkipped++ {
		if o.reachedAgentThreshold(current-minSkipped, upToDate) {
			return minSkipped, maxSkipped, nil
		}
	}
	return 0, 0, fmt.Errorf("%w: %d/%d nodes up to date, not enough even with %d nodes skipped", errNoDiscount, upToDate, current, maxSkipped)
}

// getAgentDaemonSets returns the Agent DaemonSets of the DatadogAgent, if all their statuses match
// their spec.
func (o *Options) getAgentDaemonSets(ctx context.Context) ([]appsv1.DaemonSet, error) {
	dsList := &appsv1.DaemonSetList{}
	if err := o.Client.List(ctx, dsList, client.InNamespace(o.UserNamespace), o.agentLabels()); err != nil {
		return nil, fmt.Errorf("unable to list Agent DaemonSets: %w", err)
	}
	for i := range dsList.Items {
		ds := &dsList.Items[i]
		if ds.DeletionTimestamp != nil || ds.Status.ObservedGeneration != ds.Generation {
			return nil, fmt.Errorf("%w: the status of DaemonSet %s does not match its spec yet", errNoDiscount, ds.Name)
		}
	}
	return dsList.Items, nil
}

// streamPod contains only the pod fields needed by computeNotReadyNodeDiscount so large pod lists
// can be decoded item-by-item without buffering full corev1.Pod structs in memory.
type streamPod struct {
	Metadata struct {
		OwnerReferences []struct {
			UID        types.UID `json:"uid"`
			Controller *bool     `json:"controller,omitempty"`
		} `json:"ownerReferences,omitempty"`
		DeletionTimestamp *metav1.Time `json:"deletionTimestamp,omitempty"`
		Labels            struct {
			TemplateGeneration string `json:"pod-template-generation,omitempty"`
			RevisionHash       string `json:"controller-revision-hash,omitempty"`
		} `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		NodeName string `json:"nodeName,omitempty"`
	} `json:"spec"`
	Status struct {
		Phase corev1.PodPhase `json:"phase,omitempty"`
	} `json:"status"`
}

// streamNode contains only the node fields needed by computeNotReadyNodeDiscount.
type streamNode struct {
	Metadata struct {
		Name string `json:"name,omitempty"`
	} `json:"metadata"`
	Status struct {
		Conditions []struct {
			Type   corev1.NodeConditionType `json:"type"`
			Status corev1.ConditionStatus   `json:"status"`
		} `json:"conditions,omitempty"`
	} `json:"status"`
}

type podSummary struct {
	ownerUID           types.UID
	nodeName           string
	deleting           bool
	phase              corev1.PodPhase
	templateGeneration string
	revisionHash       string
}

// getAgentPods streams the pods of the Agent DaemonSets of the DatadogAgent and retains only the
// compact summaries needed for the not-Ready node discount.
func (o *Options) getAgentPods(ctx context.Context) ([]podSummary, error) {
	req := o.Clientset.CoreV1().RESTClient().Get().
		Namespace(o.UserNamespace).
		Resource("pods").
		Param("labelSelector", labels.SelectorFromSet(labels.Set(o.agentLabels())).String()).
		Param("resourceVersion", watchCacheResourceVersion).
		SetHeader("Accept", "application/json")

	var pods []podSummary
	if err := streamList(ctx, req, func(pod *streamPod) error {
		uid := controllerUID(pod)
		if uid == "" {
			return nil
		}
		summary := podSummary{
			ownerUID:           uid,
			nodeName:           pod.Spec.NodeName,
			deleting:           pod.Metadata.DeletionTimestamp != nil,
			phase:              pod.Status.Phase,
			templateGeneration: pod.Metadata.Labels.TemplateGeneration,
			revisionHash:       pod.Metadata.Labels.RevisionHash,
		}
		if isCountedPod(summary) {
			pods = append(pods, summary)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("unable to list Agent pods: %w", err)
	}
	return pods, nil
}

// getNotReadyNodes streams cluster nodes and returns the set of node names that are not Ready.
func (o *Options) getNotReadyNodes(ctx context.Context) (map[string]bool, error) {
	req := o.Clientset.CoreV1().RESTClient().Get().
		Resource("nodes").
		Param("resourceVersion", watchCacheResourceVersion).
		SetHeader("Accept", "application/json")

	notReadyNodes := map[string]bool{}
	if err := streamList(ctx, req, func(node *streamNode) error {
		if !isNodeReady(node) {
			notReadyNodes[node.Metadata.Name] = true
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("unable to list nodes: %w", err)
	}
	return notReadyNodes, nil
}

func streamList[T any](ctx context.Context, req *rest.Request, visit func(*T) error) error {
	body, err := req.Stream(ctx)
	if err != nil {
		return err
	}
	defer body.Close()

	return streamListItems(body, visit)
}

// streamListItems decodes the "items" array of a Kubernetes JSON list response one element at a
// time, invoking visit for each item without buffering the full response body.
func streamListItems[T any](r io.Reader, visit func(*T) error) error {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("reading list start token: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return fmt.Errorf("expected list object start '{', got %v", tok)
	}

	foundItems := false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("reading list field name: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return fmt.Errorf("expected string field name, got %v", keyTok)
		}
		if key != "items" {
			var skip json.RawMessage
			if err = dec.Decode(&skip); err != nil {
				return fmt.Errorf("skipping list field %q: %w", key, err)
			}
			continue
		}
		foundItems = true
		arrTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("reading items start token: %w", err)
		}
		if arrTok == nil {
			continue
		}
		if delim, ok := arrTok.(json.Delim); !ok || delim != '[' {
			return fmt.Errorf("expected items array start '[', got %v", arrTok)
		}
		for dec.More() {
			var item T
			if err := dec.Decode(&item); err != nil {
				return fmt.Errorf("decoding list item: %w", err)
			}
			if err := visit(&item); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("reading items end token: %w", err)
		}
	}
	if _, err := dec.Token(); err != nil {
		return fmt.Errorf("reading list end token: %w", err)
	}
	if !foundItems {
		return fmt.Errorf("list response missing \"items\" field")
	}
	return nil
}

func controllerUID(pod *streamPod) types.UID {
	for _, ref := range pod.Metadata.OwnerReferences {
		if ref.Controller != nil && *ref.Controller {
			return ref.UID
		}
	}
	return ""
}

func (o *Options) agentLabels() client.MatchingLabels {
	return client.MatchingLabels{
		apicommon.AgentDeploymentNameLabelKey:      o.datadogAgentName,
		apicommon.AgentDeploymentComponentLabelKey: constants.DefaultAgentResourceSuffix,
	}
}

// computeNotReadyNodeDiscount returns the number of not-Ready nodes that the DaemonSet status counts in
// Current but not in UpToDate, per DaemonSet. It returns errNoDiscount if fewer than minSkipped or more
// than maxSkipped nodes qualify.
func computeNotReadyNodeDiscount(daemonSets []appsv1.DaemonSet, pods []podSummary, notReadyNodes map[string]bool, minSkipped, maxSkipped int) (int, error) {
	daemonSetsByUID := map[types.UID]*appsv1.DaemonSet{}
	for i := range daemonSets {
		daemonSetsByUID[daemonSets[i].UID] = &daemonSets[i]
	}

	// Group the pods by DaemonSet and node, and read the current revision hash of each DaemonSet.
	type dsNode struct {
		ds   *appsv1.DaemonSet
		node string
	}
	podsByDSNode := map[dsNode][]podSummary{}
	currentHashes := map[*appsv1.DaemonSet]string{}
	for _, pod := range pods {
		if pod.ownerUID == "" || !isCountedPod(pod) {
			continue
		}
		ds, found := daemonSetsByUID[pod.ownerUID]
		if !found {
			continue
		}
		key := dsNode{ds: ds, node: pod.nodeName}
		podsByDSNode[key] = append(podsByDSNode[key], pod)
		if pod.templateGeneration == ds.Annotations[appsv1.DeprecatedTemplateGeneration] {
			currentHashes[ds] = pod.revisionHash
		}
	}

	skippedByDS := map[*appsv1.DaemonSet]int{}
	for key, nodePods := range podsByDSNode {
		currentHash := currentHashes[key.ds]
		switch {
		// The status counts a node with several pods by its oldest one. This is rare with maxSurge 0,
		// and not skipping these nodes is the safe side.
		case len(nodePods) != 1:
		// Unknown hash: after a template revert, a pod that the status counts as updated would be skipped.
		case currentHash == "":
		case nodePods[0].templateGeneration == key.ds.Annotations[appsv1.DeprecatedTemplateGeneration],
			nodePods[0].revisionHash == currentHash:
		// Ready and deleted nodes.
		case !notReadyNodes[key.node]:
		default:
			skippedByDS[key.ds]++
		}
	}
	// A misscheduled node runs a pod but is not in Current, for example a not-Ready node with a taint
	// that the Agent does not tolerate, or one that a DatadogAgentProfile change moved to another
	// DaemonSet. At most numberMisscheduled of the skipped nodes can be such nodes, so remove that
	// many from the discount of the DaemonSet.
	skipped := 0
	for ds, n := range skippedByDS {
		skipped += max(0, n-int(ds.Status.NumberMisscheduled))
	}

	if skipped < minSkipped {
		return 0, fmt.Errorf("%w: %d not-Ready nodes with an out-of-date Agent pod, %d needed", errNoDiscount, skipped, minSkipped)
	}
	if skipped > maxSkipped {
		return 0, fmt.Errorf("%w: %d not-Ready nodes with an out-of-date Agent pod, above the %d cap", errNoDiscount, skipped, maxSkipped)
	}
	return skipped, nil
}

// watchCacheResourceVersion serves a List from the API server watch cache, not etcd. Before
// Kubernetes 1.31, a List with a selector otherwise reads every object of its type from etcd.
const watchCacheResourceVersion = "0"

// isCountedPod returns true if the pod is bound to a node, and not both terminal and deleted. The
// controller also counts unbound pods; ignoring them skips fewer nodes.
func isCountedPod(pod podSummary) bool {
	if pod.nodeName == "" {
		return false
	}
	terminal := pod.phase == corev1.PodSucceeded || pod.phase == corev1.PodFailed
	return !pod.deleting || !terminal
}

func isNodeReady(node *streamNode) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func (o *Options) reachedAgentThreshold(current, upToDate int) bool {
	return float64(upToDate) > float64(current)*o.agentCompletionPct || current-upToDate <= o.agentCompletionMin
}

func (o *Options) isDeploymentDone(status *v2alpha1.DeploymentStatus, minUpToDate int32, component string) bool {
	if status == nil {
		return true
	}

	if status.UpdatedReplicas >= minUpToDate {
		o.printOutf("[%s] upgrade is now finished (reached threshold): %d, nb updated pods: %d, min up-to-date threshold: %d", component, status.Replicas, status.UpdatedReplicas, o.dcaMinUpToDate)

		return true
	}

	return false
}

func (o *Options) printOutf(format string, a ...any) {
	args := make([]any, 0, 3+len(a))
	args = append(args, time.Now().UTC().Format("2006-01-02T15:04:05.999Z"), o.UserNamespace, o.datadogAgentName)
	args = append(args, a...)
	_, _ = fmt.Fprintf(o.Out, "[%s] DatadogAgent '%s/%s': "+format+"\n", args...)
}
