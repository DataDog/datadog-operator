// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

// Agent image pre-pull.
//
// The node Agent runs as a DaemonSet, so while a node pulls a new Agent image
// there is no Agent running on it. To shorten that gap, when the node Agent's
// images change the operator first asks kube-fledged (https://github.com/senthilrch/kube-fledged)
// to pull the new images on the targeted nodes, and only updates the DaemonSet
// once kube-fledged reports the pull done.
//
// One ImageCache is created per (DaemonSet, new image set), targeting the nodes
// selected by the DaemonSet's nodeSelector and required node affinity (see
// prePullNodeSelectors), so a DatadogAgentProfile DaemonSet only pulls on its
// profile's nodes. kube-fledged only processes an ImageCache once, on creation,
// and does not support changing its nodeSelector, so a fresh object per image
// set keeps its status unambiguous.
// The ImageCache is kept until every DaemonSet pod runs the new template, then
// deleted. kube-fledged deletes its pull jobs once done, so until a node's agent
// pod starts, nothing uses the pre-pulled image and kubelet image garbage
// collection may remove it under disk pressure. With maxUnavailable=1 the last
// nodes of a large cluster can wait a long time; while the ImageCache exists,
// kube-fledged's periodic refresh pulls an evicted image again. Deleting it
// afterwards does not remove images from the nodes (only a purge does), and
// stops kube-fledged from re-running pull jobs on every node at each refresh.
//
// Pre-pulling is best effort: if kube-fledged is not installed, reports a
// failure, or takes longer than the timeout, the rollout proceeds as it would
// without pre-pulling.

const (
	prePullReasonInProgress   = "PrePullInProgress"
	prePullReasonSucceeded    = "PrePullSucceeded"
	prePullReasonFailed       = "PrePullFailed"
	prePullReasonTimedOut     = "PrePullTimedOut"
	prePullReasonNotInstalled = "KubeFledgedNotInstalled"
	prePullReasonError        = "PrePullError"
	// prePullReasonRolloutComplete replaces the released reasons (succeeded, failed, timed
	// out) once the rollout has completed and the ImageCache was deleted. The condition
	// status keeps telling whether the images were pre-pulled.
	prePullReasonRolloutComplete = "PrePullRolloutComplete"

	// prePullForLabelKey is set on the ImageCaches the operator creates, to the
	// name of the DaemonSet they pre-pull images for.
	prePullForLabelKey = "agent.datadoghq.com/image-prepull-for"

	// DefaultAgentImagePrePullTimeout is how long the rollout waits for kube-fledged
	// before proceeding anyway. kube-fledged's own per-image pull deadline defaults to 5m.
	DefaultAgentImagePrePullTimeout = 10 * time.Minute
	// prePullPollPeriod is how often the DDAI is requeued while waiting for kube-fledged.
	prePullPollPeriod = 5 * time.Second

	imageCacheStatusSucceeded = "Succeeded"
	imageCacheStatusFailed    = "Failed"
	imageCacheStatusUnknown   = "Unknown"
	imageCacheStatusAborted   = "Aborted"
	// kube-fledged reports this when the nodeSelector matched no node.
	imageCacheStatusNoImages = "NoImagesPulledOrDeleted"
)

// prePullKeptSuffix ends the condition message while the ImageCache is kept for the rollout.
const prePullKeptSuffix = "; ImageCache kept until the DaemonSet rollout completes"

var imageCacheGVK = schema.GroupVersionKind{Group: "kubefledged.io", Version: "v1alpha2", Kind: "ImageCache"}

// prePullAgentImages reports whether the DaemonSet update from current to desired
// may proceed. It returns false while kube-fledged is still pulling the new images.
func (r *Reconciler) prePullAgentImages(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, current, desired *appsv1.DaemonSet, newStatus *v1alpha1.DatadogAgentInternalStatus) (bool, error) {
	logger := ctrl.LoggerFrom(ctx)
	now := metav1.Now()

	images := newImages(&current.Spec.Template.Spec, &desired.Spec.Template.Spec)
	if len(images) == 0 {
		// Nothing to pre-pull: the update does not bring new images.
		r.reconcileKeptPrePull(ctx, current, podImages(&desired.Spec.Template.Spec), newStatus)
		return true, nil
	}

	name := imageCacheName(desired.Name, images)
	logger = logger.WithValues("imageCache", name, "images", images)

	// Drop caches for image sets that are no longer wanted (the version changed again mid pull).
	if _, err := r.deletePrePullImageCaches(ctx, desired, func(cacheName string, _ []string) bool { return cacheName == name }); err != nil {
		if meta.IsNoMatchError(err) {
			return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonNotInstalled,
				"kube-fledged ImageCache CRD (kubefledged.io/v1alpha2) is not installed; rolling out without pre-pulling the agent image"), nil
		}
		logger.Error(err, "Unable to delete stale agent image pre-pull ImageCaches")
	}

	imageCache := &unstructured.Unstructured{}
	imageCache.SetGroupVersionKind(imageCacheGVK)
	err := r.client.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: name}, imageCache)
	switch {
	case meta.IsNoMatchError(err):
		return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonNotInstalled,
			"kube-fledged ImageCache CRD (kubefledged.io/v1alpha2) is not installed; rolling out without pre-pulling the agent image"), nil
	case apierrors.IsNotFound(err):
		imageCache, err = r.buildImageCache(ddai, desired, name, images)
		if err != nil {
			return false, err
		}
		if err = r.client.Create(ctx, imageCache); err != nil && !apierrors.IsAlreadyExists(err) {
			return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonError,
				fmt.Sprintf("unable to create ImageCache %s: %v; rolling out without pre-pulling the agent image", name, err)), nil
		}
		logger.Info("Pre-pulling new agent images before updating the DaemonSet")
		r.recorder.Eventf(ddai, corev1.EventTypeNormal, prePullReasonInProgress, "Pre-pulling %s on agent nodes (ImageCache %s) before updating DaemonSet %s", strings.Join(images, ", "), name, desired.Name)
		setPrePullCondition(newStatus, now, metav1.ConditionUnknown, prePullReasonInProgress, fmt.Sprintf("Waiting for ImageCache %s to pull %s", name, strings.Join(images, ", ")))
		return false, nil
	case err != nil:
		return false, err
	}

	status, _, _ := unstructured.NestedString(imageCache.Object, "status", "status")
	message, _, _ := unstructured.NestedString(imageCache.Object, "status", "message")
	switch status {
	case imageCacheStatusSucceeded:
		if c := condition.GetDDAICondition(newStatus, common.AgentImagePrePullConditionType); c == nil || c.Reason != prePullReasonSucceeded {
			logger.Info("Agent images pre-pulled, updating the DaemonSet", "waited", now.Sub(imageCache.GetCreationTimestamp().Time).Round(time.Second).String())
			r.recorder.Eventf(ddai, corev1.EventTypeNormal, prePullReasonSucceeded, "Pre-pulled %s on agent nodes, updating DaemonSet %s", strings.Join(images, ", "), desired.Name)
		}
		setPrePullCondition(newStatus, now, metav1.ConditionTrue, prePullReasonSucceeded, fmt.Sprintf("ImageCache %s pulled %s%s", name, strings.Join(images, ", "), prePullKeptSuffix))
		return true, nil
	case imageCacheStatusFailed, imageCacheStatusAborted, imageCacheStatusUnknown, imageCacheStatusNoImages:
		return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonFailed,
			fmt.Sprintf("ImageCache %s finished with status %s (%s); rolling out without a complete pre-pull%s", name, status, message, prePullKeptSuffix)), nil
	}

	// Not processed yet, or Processing.
	if created, timeout := imageCache.GetCreationTimestamp(), r.prePullTimeout(); !created.IsZero() && now.Sub(created.Time) > timeout {
		return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonTimedOut,
			fmt.Sprintf("ImageCache %s did not finish within %s (status %q); rolling out without a complete pre-pull%s", name, timeout, status, prePullKeptSuffix)), nil
	}
	logger.V(1).Info("Waiting for agent image pre-pull", "status", status)
	setPrePullCondition(newStatus, now, metav1.ConditionUnknown, prePullReasonInProgress, fmt.Sprintf("Waiting for ImageCache %s to pull %s", name, strings.Join(images, ", ")))
	return false, nil
}

// prePullSkipped records why the rollout proceeds without a complete pre-pull and returns true.
func (r *Reconciler) prePullSkipped(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, newStatus *v1alpha1.DatadogAgentInternalStatus, now metav1.Time, reason, message string) bool {
	if c := condition.GetDDAICondition(newStatus, common.AgentImagePrePullConditionType); c == nil || c.Reason != reason || c.Message != message {
		ctrl.LoggerFrom(ctx).Info("Agent image pre-pull skipped", "reason", reason, "message", message)
		r.recorder.Event(ddai, corev1.EventTypeWarning, reason, message)
	}
	setPrePullCondition(newStatus, now, metav1.ConditionFalse, reason, message)
	return true
}

func (r *Reconciler) prePullTimeout() time.Duration {
	if r.options.AgentImagePrePullTimeout > 0 {
		return r.options.AgentImagePrePullTimeout
	}
	return DefaultAgentImagePrePullTimeout
}

func setPrePullCondition(newStatus *v1alpha1.DatadogAgentInternalStatus, now metav1.Time, status metav1.ConditionStatus, reason, message string) {
	condition.UpdateDatadogAgentInternalStatusConditions(newStatus, now, common.AgentImagePrePullConditionType, status, reason, message, true)
}

// buildImageCache returns a kube-fledged ImageCache pulling images on the nodes the DaemonSet targets.
func (r *Reconciler) buildImageCache(ddai *v1alpha1.DatadogAgentInternal, ds *appsv1.DaemonSet, name string, images []string) (*unstructured.Unstructured, error) {
	selectors := prePullNodeSelectors(&ds.Spec.Template.Spec)
	cacheSpec := make([]any, 0, len(selectors))
	for _, selector := range selectors {
		entry := map[string]any{"images": toAnySlice(images)}
		if len(selector) > 0 {
			nodeSelector := map[string]any{}
			for k, v := range selector {
				nodeSelector[k] = v
			}
			entry["nodeSelector"] = nodeSelector
		}
		cacheSpec = append(cacheSpec, entry)
	}
	spec := map[string]any{"cacheSpec": cacheSpec}
	// Pull jobs run in the ImageCache namespace, the same as the DaemonSet, so its pull secrets apply.
	if secrets := ds.Spec.Template.Spec.ImagePullSecrets; len(secrets) > 0 {
		pullSecrets := make([]any, 0, len(secrets))
		for _, s := range secrets {
			pullSecrets = append(pullSecrets, map[string]any{"name": s.Name})
		}
		spec["imagePullSecrets"] = pullSecrets
	}

	imageCache := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	imageCache.SetGroupVersionKind(imageCacheGVK)
	imageCache.SetNamespace(ds.Namespace)
	imageCache.SetName(name)
	imageCache.SetLabels(prePullLabels(ds.Name))
	// Owned by the DDAI so it is garbage collected with it.
	if err := controllerutil.SetControllerReference(ddai, imageCache, r.scheme); err != nil {
		return nil, err
	}
	return imageCache, nil
}

// maxPrePullCacheEntries bounds the ImageCache entries built from a DaemonSet's node
// affinity; past it, only its nodeSelector is used.
const maxPrePullCacheEntries = 32

// prePullNodeSelectors translates the nodes a pod spec can be scheduled on into
// kube-fledged node selectors, one per ImageCache entry. kube-fledged pulls on the
// nodes matching any entry, and an entry only matches labels by equality, so:
//   - the nodeSelector is kept as is;
//   - each required node affinity term becomes its own entries (terms are ORed);
//   - an In requirement adds its key, with one entry per value;
//   - other operators (NotIn, Exists, DoesNotExist, Gt, Lt) and field selectors
//     cannot be expressed and are dropped.
//
// Dropping a requirement only widens the nodes pulled on, never narrows them. For
// DatadogAgentProfiles this is exact: a profile DaemonSet requires the profile node
// label In [profile], which becomes an equality. The default DaemonSet excludes
// profile nodes with DoesNotExist, so its selector still covers them. Tolerations
// are not considered (kube-fledged pull jobs tolerate every taint). An empty
// selector means every node.
func prePullNodeSelectors(spec *corev1.PodSpec) []map[string]string {
	base := maps.Clone(spec.NodeSelector)
	if base == nil {
		base = map[string]string{}
	}
	var terms []corev1.NodeSelectorTerm
	if a := spec.Affinity; a != nil && a.NodeAffinity != nil && a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution != nil {
		terms = a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	}
	if len(terms) == 0 {
		return []map[string]string{base}
	}

	var selectors []map[string]string
	for _, term := range terms {
		termSelectors := []map[string]string{maps.Clone(base)}
		for _, req := range term.MatchExpressions {
			if req.Operator != corev1.NodeSelectorOpIn || len(req.Values) == 0 {
				continue
			}
			var next []map[string]string
			for _, sel := range termSelectors {
				if v, ok := sel[req.Key]; ok {
					// Already pinned: keep the entry only if the value is allowed.
					if slices.Contains(req.Values, v) {
						next = append(next, sel)
					}
					continue
				}
				for _, v := range req.Values {
					c := maps.Clone(sel)
					c[req.Key] = v
					next = append(next, c)
				}
			}
			termSelectors = next
		}
		selectors = append(selectors, termSelectors...)
	}

	if len(selectors) == 0 || len(selectors) > maxPrePullCacheEntries {
		return []map[string]string{base}
	}
	// An empty selector (every node) covers all others; drop duplicates.
	seen := map[string]bool{}
	var out []map[string]string
	for _, sel := range selectors {
		if len(sel) == 0 {
			return []map[string]string{sel}
		}
		key := selectorKey(sel)
		if !seen[key] {
			seen[key] = true
			out = append(out, sel)
		}
	}
	slices.SortFunc(out, func(a, b map[string]string) int { return strings.Compare(selectorKey(a), selectorKey(b)) })
	return out
}

func selectorKey(sel map[string]string) string {
	keys := slices.Sorted(maps.Keys(sel))
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+sel[k])
	}
	return strings.Join(parts, ",")
}

// reconcileKeptPrePull handles the ImageCaches of a DaemonSet whose update needs no
// pre-pull, desiredImages being the images of its desired pod template:
//   - a cache for images the DaemonSet does not use anymore was abandoned (the
//     version changed back before the pull finished): it is deleted;
//   - a cache for images the DaemonSet uses is kept while its pods are being
//     replaced, then deleted once every pod runs the current template.
//
// Which caches to delete is decided from the caches and the DaemonSet, not from the
// condition: the DDAI read from the cache can be older than the DaemonSet, and a stale
// condition must not delete a cache the rollout still relies on. The condition only
// avoids listing caches when no pre-pull happened.
func (r *Reconciler) reconcileKeptPrePull(ctx context.Context, ds *appsv1.DaemonSet, desiredImages []string, newStatus *v1alpha1.DatadogAgentInternalStatus) {
	c := condition.GetDDAICondition(newStatus, common.AgentImagePrePullConditionType)
	if c == nil {
		return
	}
	released := c.Reason == prePullReasonSucceeded || c.Reason == prePullReasonFailed || c.Reason == prePullReasonTimedOut
	if !released && c.Reason != prePullReasonInProgress {
		return
	}
	rolledOut := daemonSetRolledOut(ds) && slices.Equal(podImages(&ds.Spec.Template.Spec), desiredImages)
	kept, err := r.deletePrePullImageCaches(ctx, ds, func(_ string, cacheImages []string) bool {
		return !rolledOut && isSubset(cacheImages, desiredImages)
	})
	if err != nil && !meta.IsNoMatchError(err) {
		ctrl.LoggerFrom(ctx).Error(err, "Unable to delete agent image pre-pull ImageCaches")
		return
	}
	switch {
	case c.Reason == prePullReasonInProgress && kept == 0:
		// The desired images went back to the running ones before the pull finished.
		condition.DeleteDatadogAgentInternalStatusCondition(newStatus, common.AgentImagePrePullConditionType)
	case released && rolledOut:
		ctrl.LoggerFrom(ctx).Info("Agent rollout complete, deleted the image pre-pull ImageCache")
		setPrePullCondition(newStatus, metav1.Now(), c.Status, prePullReasonRolloutComplete,
			strings.TrimSuffix(c.Message, prePullKeptSuffix)+"; DaemonSet rollout complete, ImageCache deleted")
	}
}

// daemonSetRolledOut reports whether every scheduled pod of the DaemonSet runs its current template.
func daemonSetRolledOut(ds *appsv1.DaemonSet) bool {
	return ds.Status.ObservedGeneration >= ds.Generation &&
		ds.Status.UpdatedNumberScheduled >= ds.Status.DesiredNumberScheduled
}

// deletePrePullImageCaches deletes the ImageCaches created for the DaemonSet, except those
// keep returns true for, and returns how many were kept.
func (r *Reconciler) deletePrePullImageCaches(ctx context.Context, ds *appsv1.DaemonSet, keep func(name string, images []string) bool) (int, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(imageCacheGVK.GroupVersion().WithKind(imageCacheGVK.Kind + "List"))
	if err := r.client.List(ctx, list, client.InNamespace(ds.Namespace), client.MatchingLabels(prePullLabels(ds.Name))); err != nil {
		return 0, err
	}
	kept := 0
	for i := range list.Items {
		item := &list.Items[i]
		if keep(item.GetName(), imageCacheImages(item)) {
			kept++
			continue
		}
		if err := r.client.Delete(ctx, item); err != nil && !apierrors.IsNotFound(err) {
			return kept, err
		}
		ctrl.LoggerFrom(ctx).V(1).Info("Deleted agent image pre-pull ImageCache", "imageCache", item.GetName())
	}
	return kept, nil
}

// imageCacheImages returns the images listed in the ImageCache spec.
func imageCacheImages(imageCache *unstructured.Unstructured) []string {
	cacheSpec, _, _ := unstructured.NestedSlice(imageCache.Object, "spec", "cacheSpec")
	var images []string
	for _, entry := range cacheSpec {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		list, _, _ := unstructured.NestedStringSlice(m, "images")
		images = append(images, list...)
	}
	return images
}

func isSubset(subset, set []string) bool {
	for _, s := range subset {
		if !slices.Contains(set, s) {
			return false
		}
	}
	return true
}

func prePullLabels(dsName string) map[string]string {
	value := dsName
	if len(validation.IsValidLabelValue(value)) > 0 {
		value = shortHash(dsName)
	}
	return map[string]string{
		kubernetes.AppKubernetesManageByLabelKey: "datadog-operator",
		prePullForLabelKey:                       value,
	}
}

// imageCacheName is stable for a DaemonSet and image set. It stays within 63
// characters because kube-fledged uses it as a label value on its pull jobs.
func imageCacheName(dsName string, images []string) string {
	suffix := "-prepull-" + shortHash(strings.Join(images, ","))
	prefix := dsName
	if maxLen := validation.LabelValueMaxLength - len(suffix); len(prefix) > maxLen {
		prefix = strings.TrimRight(prefix[:maxLen], "-.")
	}
	return prefix + suffix
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:10]
}

// newImages returns the sorted images used by desired that current does not use.
func newImages(current, desired *corev1.PodSpec) []string {
	currentImages := podImages(current)
	var images []string
	for _, image := range podImages(desired) {
		if !slices.Contains(currentImages, image) {
			images = append(images, image)
		}
	}
	return images
}

// podImages returns the sorted, de-duplicated images of the pod's containers and init containers.
func podImages(spec *corev1.PodSpec) []string {
	var images []string
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for _, c := range containers {
			if c.Image != "" && !slices.Contains(images, c.Image) {
				images = append(images, c.Image)
			}
		}
	}
	slices.Sort(images)
	return images
}

func toAnySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}
