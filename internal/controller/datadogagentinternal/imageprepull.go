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
// One ImageCache is created per (DaemonSet, new image set). kube-fledged only
// processes an ImageCache once, on creation, and does not support changing its
// nodeSelector, so a fresh object per image set keeps its status unambiguous.
// The ImageCache is deleted when the DaemonSet update is released: deleting an
// ImageCache does not remove images from the nodes (only a purge does), and
// keeping it would make kube-fledged re-run pull jobs on every node at each
// refresh.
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

var imageCacheGVK = schema.GroupVersionKind{Group: "kubefledged.io", Version: "v1alpha2", Kind: "ImageCache"}

// prePullAgentImages reports whether the DaemonSet update from current to desired
// may proceed. It returns false while kube-fledged is still pulling the new images.
func (r *Reconciler) prePullAgentImages(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal, current, desired *appsv1.DaemonSet, newStatus *v1alpha1.DatadogAgentInternalStatus) (bool, error) {
	logger := ctrl.LoggerFrom(ctx)
	now := metav1.Now()

	images := newImages(&current.Spec.Template.Spec, &desired.Spec.Template.Spec)
	if len(images) == 0 {
		// Nothing to pre-pull: the update does not bring new images.
		r.cancelPendingPrePull(ctx, desired, newStatus)
		return true, nil
	}

	name := imageCacheName(desired.Name, images)
	logger = logger.WithValues("imageCache", name, "images", images)

	// Drop caches for image sets that are no longer wanted (the version changed again mid pull).
	if err := r.deletePrePullImageCaches(ctx, desired, name); err != nil {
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
		setPrePullCondition(newStatus, now, metav1.ConditionTrue, prePullReasonSucceeded, fmt.Sprintf("ImageCache %s pulled %s", name, strings.Join(images, ", ")))
		return true, nil
	case imageCacheStatusFailed, imageCacheStatusAborted, imageCacheStatusUnknown, imageCacheStatusNoImages:
		return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonFailed,
			fmt.Sprintf("ImageCache %s finished with status %s (%s); rolling out without a complete pre-pull", name, status, message)), nil
	}

	// Not processed yet, or Processing.
	if created, timeout := imageCache.GetCreationTimestamp(), r.prePullTimeout(); !created.IsZero() && now.Sub(created.Time) > timeout {
		return r.prePullSkipped(ctx, ddai, newStatus, now, prePullReasonTimedOut,
			fmt.Sprintf("ImageCache %s did not finish within %s (status %q); rolling out without a complete pre-pull", name, timeout, status)), nil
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
	cacheSpec := map[string]any{"images": toAnySlice(images)}
	// kube-fledged only supports a nodeSelector; node affinity and tolerations
	// are not taken into account (its pull jobs tolerate every taint).
	if len(ds.Spec.Template.Spec.NodeSelector) > 0 {
		nodeSelector := map[string]any{}
		for k, v := range ds.Spec.Template.Spec.NodeSelector {
			nodeSelector[k] = v
		}
		cacheSpec["nodeSelector"] = nodeSelector
	}
	spec := map[string]any{"cacheSpec": []any{cacheSpec}}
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

// cancelPendingPrePull drops a pre-pull that is no longer needed before it finished.
func (r *Reconciler) cancelPendingPrePull(ctx context.Context, ds *appsv1.DaemonSet, newStatus *v1alpha1.DatadogAgentInternalStatus) {
	if c := condition.GetDDAICondition(newStatus, common.AgentImagePrePullConditionType); c != nil && c.Reason == prePullReasonInProgress {
		r.cleanupPrePull(ctx, ds)
		condition.DeleteDatadogAgentInternalStatusCondition(newStatus, common.AgentImagePrePullConditionType)
	}
}

// cleanupPrePull deletes the ImageCaches created for the DaemonSet once its update is released.
func (r *Reconciler) cleanupPrePull(ctx context.Context, ds *appsv1.DaemonSet) {
	if err := r.deletePrePullImageCaches(ctx, ds, ""); err != nil && !meta.IsNoMatchError(err) {
		ctrl.LoggerFrom(ctx).Error(err, "Unable to delete agent image pre-pull ImageCaches")
	}
}

// deletePrePullImageCaches deletes the ImageCaches created for the DaemonSet, except keep.
func (r *Reconciler) deletePrePullImageCaches(ctx context.Context, ds *appsv1.DaemonSet, keep string) error {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(imageCacheGVK.GroupVersion().WithKind(imageCacheGVK.Kind + "List"))
	if err := r.client.List(ctx, list, client.InNamespace(ds.Namespace), client.MatchingLabels(prePullLabels(ds.Name))); err != nil {
		return err
	}
	for i := range list.Items {
		item := &list.Items[i]
		if item.GetName() == keep {
			continue
		}
		if err := r.client.Delete(ctx, item); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		ctrl.LoggerFrom(ctx).V(1).Info("Deleted agent image pre-pull ImageCache", "imageCache", item.GetName())
	}
	return nil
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
