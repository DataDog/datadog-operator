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

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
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
// One ImageCache is shared per (DatadogAgent, new image set): the default and
// DatadogAgentProfile DDAIs of a DatadogAgent run the same images, so the first
// DDAI that needs them creates the ImageCache and the others attach to it, so
// each node runs a single pull job. Attaching is an owner reference to the DDAI:
//   - a DDAI only ever detaches itself, once every pod of its DaemonSet runs the
//     new template, or when it no longer wants those images (the version changed
//     again mid pull);
//   - the ImageCache is deleted when its last owner detaches, conditionally on
//     its resourceVersion so a DDAI attaching at the same time is not lost;
//   - Kubernetes garbage collection drops the owner reference of a deleted DDAI,
//     and deletes the ImageCache with its last owner.
//
// kube-fledged only processes an ImageCache once, on creation, and does not
// support changing its nodeSelector, so a fresh object per image set keeps its
// status unambiguous, and it cannot be extended to more nodes later. Its creator
// targets the nodes of every DaemonSet of the DatadogAgent that currently runs
// the same images (see prePullNodeSelectors for how scheduling rules translate).
//
// Owners stay attached until their rollout completes. kube-fledged deletes its
// pull jobs once done, so until a node's agent pod starts, nothing uses the
// pre-pulled image and kubelet image garbage collection may remove it under
// disk pressure. With maxUnavailable=1 the last nodes of a large cluster can
// wait a long time; while the ImageCache exists, kube-fledged's periodic refresh
// pulls an evicted image again. Deleting it afterwards does not remove images
// from the nodes (only a purge does), and stops kube-fledged from re-running
// pull jobs on every node at each refresh.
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
	// out) once the rollout has completed and the DDAI detached from the ImageCache. The
	// condition status keeps telling whether the images were pre-pulled.
	prePullReasonRolloutComplete = "PrePullRolloutComplete"

	// prePullForLabelKey is set on the ImageCaches the operator creates, to the
	// name of the DatadogAgent whose DDAIs share them.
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

// prePullKeptSuffix ends the condition message while the DDAI stays attached for the rollout.
const prePullKeptSuffix = "; attached to the ImageCache until the DaemonSet rollout completes"

var imageCacheGVK = schema.GroupVersionKind{Group: "kubefledged.io", Version: "v1alpha2", Kind: "ImageCache"}

// prePullAgentImages reports whether the DaemonSet update from current to desired
// may proceed. It returns false while kube-fledged is still pulling the new images.
func (r *Reconciler) prePullAgentImages(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, current, desired *appsv1.DaemonSet, newStatus *v1alpha1.DatadogAgentInternalStatus) (bool, error) {
	logger := ctrl.LoggerFrom(ctx)
	now := metav1.Now()

	images := newImages(&current.Spec.Template.Spec, &desired.Spec.Template.Spec)
	if len(images) == 0 {
		// Nothing to pre-pull: the update does not bring new images.
		r.reconcileKeptPrePull(ctx, ddai, current, podImages(&desired.Spec.Template.Spec), newStatus)
		return true, nil
	}

	name := imageCacheName(prePullScope(ddai), images)
	logger = logger.WithValues("imageCache", name, "images", images)

	// Detach from caches for image sets this DDAI no longer wants (the version changed again mid pull).
	if _, err := r.detachPrePullImageCaches(ctx, ddai, func(cacheName string, _ []string) bool { return cacheName == name }); err != nil {
		if meta.IsNoMatchError(err) {
			return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonNotInstalled,
				"kube-fledged ImageCache CRD (kubefledged.io/v1alpha2) is not installed; rolling out without pre-pulling the agent image"), nil
		}
		logger.Error(err, "Unable to detach from stale agent image pre-pull ImageCaches")
	}

	imageCache := newImageCacheObject()
	key := client.ObjectKey{Namespace: desired.Namespace, Name: name}
	err := r.client.Get(ctx, key, imageCache)
	if apierrors.IsNotFound(err) {
		created, buildErr := r.buildImageCache(ctx, ddai, current, desired, name, images)
		if buildErr != nil {
			return false, buildErr
		}
		createErr := r.client.Create(ctx, created)
		switch {
		case createErr == nil:
			logger.Info("Pre-pulling new agent images before updating the DaemonSet")
			r.recorder.Eventf(ddai, corev1.EventTypeNormal, prePullReasonInProgress, "Pre-pulling %s on agent nodes (ImageCache %s) before updating DaemonSet %s", strings.Join(images, ", "), name, desired.Name)
			setPrePullCondition(newStatus, now, metav1.ConditionUnknown, prePullReasonInProgress, fmt.Sprintf("Waiting for ImageCache %s to pull %s", name, strings.Join(images, ", ")))
			return false, nil
		case apierrors.IsAlreadyExists(createErr):
			// Another DDAI of the DatadogAgent created it meanwhile: attach to it.
			err = r.client.Get(ctx, key, imageCache)
		default:
			return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonError,
				fmt.Sprintf("unable to create ImageCache %s: %v; rolling out without pre-pulling the agent image", name, createErr)), nil
		}
	}
	switch {
	case meta.IsNoMatchError(err):
		return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonNotInstalled,
			"kube-fledged ImageCache CRD (kubefledged.io/v1alpha2) is not installed; rolling out without pre-pulling the agent image"), nil
	case err != nil:
		return false, err
	}

	if !isPrePullOwner(imageCache, ddai) {
		if err = controllerutil.SetOwnerReference(ddai, imageCache, r.scheme); err != nil {
			return false, err
		}
		if err = r.client.Update(ctx, imageCache); err != nil {
			if apierrors.IsConflict(err) {
				// Updated meanwhile (kube-fledged status, another DDAI attaching): retry at the next poll.
				logger.V(1).Info("Conflict attaching to the agent image pre-pull ImageCache, retrying")
				return false, nil
			}
			return false, err
		}
		logger.Info("Attached to the shared agent image pre-pull ImageCache")
		r.recorder.Eventf(ddai, corev1.EventTypeNormal, prePullReasonInProgress, "Waiting for %s on agent nodes (shared ImageCache %s) before updating DaemonSet %s", strings.Join(images, ", "), name, desired.Name)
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

	// Not processed yet, or Processing. The timeout counts from the ImageCache creation,
	// so the DDAIs sharing it are released together.
	if created, timeout := imageCache.GetCreationTimestamp(), r.prePullTimeout(); !created.IsZero() && now.Sub(created.Time) > timeout {
		return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonTimedOut,
			fmt.Sprintf("ImageCache %s did not finish within %s (status %q); rolling out without a complete pre-pull%s", name, timeout, status, prePullKeptSuffix)), nil
	}
	logger.V(1).Info("Waiting for agent image pre-pull", "status", status)
	setPrePullCondition(newStatus, now, metav1.ConditionUnknown, prePullReasonInProgress, fmt.Sprintf("Waiting for ImageCache %s to pull %s", name, strings.Join(images, ", ")))
	return false, nil
}

// prePullScope returns the name of the DatadogAgent the DDAI belongs to: its default
// and DatadogAgentProfile DDAIs share ImageCaches.
func prePullScope(ddai *v1alpha1.DatadogAgentInternal) string {
	if dda := ddai.GetLabels()[apicommon.DatadogAgentNameLabelKey]; dda != "" {
		return dda
	}
	return ddai.Name
}

func newImageCacheObject() *unstructured.Unstructured {
	imageCache := &unstructured.Unstructured{}
	imageCache.SetGroupVersionKind(imageCacheGVK)
	return imageCache
}

// isPrePullOwner reports whether the DDAI is attached to the ImageCache.
func isPrePullOwner(imageCache *unstructured.Unstructured, ddai *v1alpha1.DatadogAgentInternal) bool {
	return slices.ContainsFunc(imageCache.GetOwnerReferences(), func(ref metav1.OwnerReference) bool {
		return isOwnerRefTo(ref, ddai)
	})
}

func isOwnerRefTo(ref metav1.OwnerReference, ddai *v1alpha1.DatadogAgentInternal) bool {
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	return err == nil && gv.Group == v1alpha1.GroupVersion.Group && ref.Kind == "DatadogAgentInternal" && ref.Name == ddai.Name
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

// buildImageCache returns a kube-fledged ImageCache pulling images on the nodes of the
// DaemonSet and of the other DaemonSets of the DatadogAgent that share it, owned by the DDAI.
func (r *Reconciler) buildImageCache(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, current, desired *appsv1.DaemonSet, name string, images []string) (*unstructured.Unstructured, error) {
	siblings := r.prePullSiblingPodSpecs(ctx, ddai, current)
	selectorSets := make([][]map[string]string, 0, 1+len(siblings))
	selectorSets = append(selectorSets, prePullNodeSelectors(&desired.Spec.Template.Spec))
	for _, spec := range siblings {
		selectorSets = append(selectorSets, prePullNodeSelectors(spec))
	}
	selectors := unionNodeSelectors(selectorSets...)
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
	// Pull jobs run in the ImageCache namespace, the same as the DaemonSets, so their pull secrets apply.
	if secrets := desired.Spec.Template.Spec.ImagePullSecrets; len(secrets) > 0 {
		pullSecrets := make([]any, 0, len(secrets))
		for _, s := range secrets {
			pullSecrets = append(pullSecrets, map[string]any{"name": s.Name})
		}
		spec["imagePullSecrets"] = pullSecrets
	}

	imageCache := newImageCacheObject()
	imageCache.Object["spec"] = spec
	imageCache.SetNamespace(desired.Namespace)
	imageCache.SetName(name)
	imageCache.SetLabels(prePullLabels(prePullScope(ddai)))
	// The other DDAIs sharing it attach with their own owner reference.
	if err := controllerutil.SetOwnerReference(ddai, imageCache, r.scheme); err != nil {
		return nil, err
	}
	return imageCache, nil
}

// prePullSiblingPodSpecs returns the pod templates of the other DaemonSets of the same
// DatadogAgent that currently run the same images as current: they move to the new images
// along with it and share its ImageCache, which kube-fledged cannot extend to more nodes
// later. DaemonSets running other images (a Windows profile) get their own ImageCache.
func (r *Reconciler) prePullSiblingPodSpecs(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, current *appsv1.DaemonSet) []*corev1.PodSpec {
	logger := ctrl.LoggerFrom(ctx)
	ddais := &v1alpha1.DatadogAgentInternalList{}
	if err := r.client.List(ctx, ddais, client.InNamespace(ddai.Namespace), client.MatchingLabels{apicommon.DatadogAgentNameLabelKey: prePullScope(ddai)}); err != nil {
		logger.Error(err, "Unable to list the DatadogAgentInternals sharing the agent image pre-pull")
		return nil
	}
	siblings := map[string]bool{}
	for _, item := range ddais.Items {
		if item.Name != ddai.Name {
			siblings[item.Name] = true
		}
	}
	if len(siblings) == 0 {
		return nil
	}
	daemonSets := &appsv1.DaemonSetList{}
	if err := r.client.List(ctx, daemonSets, client.InNamespace(ddai.Namespace)); err != nil {
		logger.Error(err, "Unable to list the DaemonSets sharing the agent image pre-pull")
		return nil
	}
	currentImages := podImages(&current.Spec.Template.Spec)
	var specs []*corev1.PodSpec
	for i := range daemonSets.Items {
		ds := &daemonSets.Items[i]
		owner := metav1.GetControllerOf(ds)
		if owner == nil || owner.Kind != "DatadogAgentInternal" || !siblings[owner.Name] {
			continue
		}
		if slices.Equal(podImages(&ds.Spec.Template.Spec), currentImages) {
			specs = append(specs, &ds.Spec.Template.Spec)
		}
	}
	return specs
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
	return unionNodeSelectors(selectors)
}

// unionNodeSelectors merges selector sets into the entries matching any of them: an
// entry covered by a broader one (a subset of its labels, the empty selector covering
// every node) is dropped, and the result is sorted. Past maxPrePullCacheEntries, it
// falls back to every node.
func unionNodeSelectors(sets ...[]map[string]string) []map[string]string {
	var all []map[string]string
	for _, set := range sets {
		all = append(all, set...)
	}
	var out []map[string]string
	for i, sel := range all {
		covered := slices.ContainsFunc(all, func(other map[string]string) bool {
			return len(other) < len(sel) && isSubMap(other, sel)
		}) || slices.ContainsFunc(all[:i], func(other map[string]string) bool { return maps.Equal(other, sel) })
		if !covered {
			out = append(out, sel)
		}
	}
	if len(out) > maxPrePullCacheEntries {
		return []map[string]string{{}}
	}
	slices.SortFunc(out, func(a, b map[string]string) int { return strings.Compare(selectorKey(a), selectorKey(b)) })
	return out
}

// isSubMap reports whether every label of sub is in m with the same value.
func isSubMap(sub, m map[string]string) bool {
	for k, v := range sub {
		if mv, ok := m[k]; !ok || mv != v {
			return false
		}
	}
	return true
}

func selectorKey(sel map[string]string) string {
	keys := slices.Sorted(maps.Keys(sel))
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+sel[k])
	}
	return strings.Join(parts, ",")
}

// reconcileKeptPrePull handles the ImageCaches the DDAI is attached to when its
// DaemonSet update needs no pre-pull, desiredImages being the images of its desired
// pod template:
//   - a cache for images the DaemonSet does not use anymore was abandoned (the
//     version changed back before the pull finished): the DDAI detaches from it;
//   - a cache for images the DaemonSet uses stays attached while its pods are being
//     replaced; the DDAI detaches once every pod runs the current template.
//
// The DDAI only detaches itself; the ImageCache is deleted with its last owner.
// Which caches to detach from is decided from the caches and the DaemonSet, not from
// the condition: the DDAI read from the cache can be older than the DaemonSet, and a
// stale condition must not drop a cache the rollout still relies on. The condition
// only avoids listing caches when no pre-pull happened.
func (r *Reconciler) reconcileKeptPrePull(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, ds *appsv1.DaemonSet, desiredImages []string, newStatus *v1alpha1.DatadogAgentInternalStatus) {
	c := condition.GetDDAICondition(newStatus, common.AgentImagePrePullConditionType)
	if c == nil {
		return
	}
	released := c.Reason == prePullReasonSucceeded || c.Reason == prePullReasonFailed || c.Reason == prePullReasonTimedOut
	if !released && c.Reason != prePullReasonInProgress {
		return
	}
	rolledOut := daemonSetRolledOut(ds) && slices.Equal(podImages(&ds.Spec.Template.Spec), desiredImages)
	kept, err := r.detachPrePullImageCaches(ctx, ddai, func(_ string, cacheImages []string) bool {
		return !rolledOut && isSubset(cacheImages, desiredImages)
	})
	if err != nil && !meta.IsNoMatchError(err) {
		ctrl.LoggerFrom(ctx).Error(err, "Unable to detach from agent image pre-pull ImageCaches")
		return
	}
	switch {
	case c.Reason == prePullReasonInProgress && kept == 0:
		// The desired images went back to the running ones before the pull finished.
		condition.DeleteDatadogAgentInternalStatusCondition(newStatus, common.AgentImagePrePullConditionType)
	case released && rolledOut:
		ctrl.LoggerFrom(ctx).Info("Agent rollout complete, detached from the image pre-pull ImageCache")
		setPrePullCondition(newStatus, metav1.Now(), c.Status, prePullReasonRolloutComplete,
			strings.TrimSuffix(c.Message, prePullKeptSuffix)+"; DaemonSet rollout complete, detached from the ImageCache")
	}
}

// daemonSetRolledOut reports whether every scheduled pod of the DaemonSet runs its current template.
func daemonSetRolledOut(ds *appsv1.DaemonSet) bool {
	return ds.Status.ObservedGeneration >= ds.Generation &&
		ds.Status.UpdatedNumberScheduled >= ds.Status.DesiredNumberScheduled
}

// detachPrePullImageCaches detaches the DDAI from the ImageCaches of its DatadogAgent it is
// attached to, except those keep returns true for, and returns how many it stays attached to.
func (r *Reconciler) detachPrePullImageCaches(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, keep func(name string, images []string) bool) (int, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(imageCacheGVK.GroupVersion().WithKind(imageCacheGVK.Kind + "List"))
	if err := r.client.List(ctx, list, client.InNamespace(ddai.Namespace), client.MatchingLabels(prePullLabels(prePullScope(ddai)))); err != nil {
		return 0, err
	}
	kept := 0
	for i := range list.Items {
		item := &list.Items[i]
		if !isPrePullOwner(item, ddai) {
			continue
		}
		if keep(item.GetName(), imageCacheImages(item)) {
			kept++
			continue
		}
		if err := r.detachImageCache(ctx, ddai, item); err != nil {
			return kept, err
		}
	}
	return kept, nil
}

// detachImageCache removes the DDAI owner reference from the ImageCache, and deletes the
// ImageCache if the DDAI was its last owner. The delete is conditional on the
// resourceVersion read: a DDAI attaching meanwhile makes it fail, keeping the cache.
func (r *Reconciler) detachImageCache(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, imageCache *unstructured.Unstructured) error {
	logger := ctrl.LoggerFrom(ctx).WithValues("imageCache", imageCache.GetName())
	owners := slices.DeleteFunc(slices.Clone(imageCache.GetOwnerReferences()), func(ref metav1.OwnerReference) bool {
		return isOwnerRefTo(ref, ddai)
	})
	if len(owners) == 0 {
		resourceVersion := imageCache.GetResourceVersion()
		if err := r.client.Delete(ctx, imageCache, client.Preconditions{ResourceVersion: &resourceVersion}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		logger.Info("Deleted the agent image pre-pull ImageCache, no DatadogAgentInternal attached anymore")
		return nil
	}
	imageCache.SetOwnerReferences(owners)
	if err := r.client.Update(ctx, imageCache); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	logger.V(1).Info("Detached from the agent image pre-pull ImageCache", "remainingOwners", len(owners))
	return nil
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

func prePullLabels(scope string) map[string]string {
	value := scope
	if len(validation.IsValidLabelValue(value)) > 0 {
		value = shortHash(scope)
	}
	return map[string]string{
		kubernetes.AppKubernetesManageByLabelKey: "datadog-operator",
		prePullForLabelKey:                       value,
	}
}

// imageCacheName is stable for a DatadogAgent and image set. It stays within 63
// characters because kube-fledged uses it as a label value on its pull jobs.
func imageCacheName(scope string, images []string) string {
	suffix := "-prepull-" + shortHash(strings.Join(images, ","))
	prefix := scope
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
