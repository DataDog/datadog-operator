// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagent

import (
	"bytes"
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/controllerrevisions"
	"github.com/DataDog/datadog-operator/pkg/trace"
)

// manageRevision ensures a ControllerRevision snapshots the raw spec plus
// Datadog annotations, garbage collects older revisions, and returns the
// revision name and annotations hash for the status.currentRevision fields.
//
// rawSpec is the user-submitted spec (before in-memory defaulting is applied)
// and is what gets stored in the ControllerRevision snapshot; instance is
// still used for labels, annotations, and object identity, which are
// unaffected by defaulting.
func (r *Reconciler) manageRevision(ctx context.Context, instance *v2alpha1.DatadogAgent, rawSpec v2alpha1.DatadogAgentSpec, revList []appsv1.ControllerRevision) (revName string, annotationsHash string, err error) {
	span, ctx := trace.StartSpan(ctx)
	defer trace.FinishSpan(span, &err)

	revName, err = r.ensureRevision(ctx, instance, rawSpec, revList)
	if err != nil {
		return "", "", err
	}

	annotationsHash, err = v2alpha1.DatadogAnnotationsHash(instance.GetAnnotations())
	if err != nil {
		return "", "", fmt.Errorf("failed to hash Datadog annotations: %w", err)
	}

	if err := r.gcOldRevisions(ctx, map[string]bool{revName: true}, revList); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "Failed to garbage collect old ControllerRevisions, will retry on next reconcile")
	}
	return revName, annotationsHash, nil
}

// ownedByDDA reports whether rev is a ControllerRevision owned by dda: same
// namespace, the agent-name label matches, and a controller owner reference
// points at dda's UID. A revision left behind by a deleted-and-recreated DDA
// (same name, new UID) or a foreign/spoofed object fails this check.
func ownedByDDA(rev *appsv1.ControllerRevision, dda *v2alpha1.DatadogAgent) bool {
	if rev.Namespace != dda.GetNamespace() {
		return false
	}
	if rev.Labels[apicommon.DatadogAgentNameLabelKey] != dda.GetName() {
		return false
	}
	for _, ref := range rev.OwnerReferences {
		if ref.Controller != nil && *ref.Controller && ref.UID == dda.GetUID() {
			return true
		}
	}
	return false
}

// applyCurrentRevisionPointer sets the current revision pointer on a status
// object. Called against both newDDAStatus and ddaStatusCopy so that every
// status write in reconcileInstance, including error paths, carries it.
func applyCurrentRevisionPointer(status *v2alpha1.DatadogAgentStatus, revName string, observedGeneration int64, annotationsHash string) {
	status.CurrentRevision = revName
	status.CurrentRevisionObservedGeneration = observedGeneration
	status.CurrentRevisionObservedAnnotationsHash = annotationsHash
}

// deleteAllRevisions deletes every ControllerRevision owned by instance. It is
// used when CreateControllerRevisions has been turned off after being on.
func (r *Reconciler) deleteAllRevisions(ctx context.Context, instance *v2alpha1.DatadogAgent) error {
	revList, err := r.listRevisions(ctx, instance)
	if err != nil {
		return err
	}
	logger := ctrl.LoggerFrom(ctx)
	for i := range revList {
		rev := &revList[i]
		logger.Info("Deleting ControllerRevision because ControllerRevisions are disabled",
			"object.kind", "ControllerRevision",
			"object.namespace", rev.Namespace,
			"object.name", rev.Name,
		)
		if err := r.client.Delete(ctx, rev); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to delete ControllerRevision %s: %w", rev.Name, err)
		}
	}
	return nil
}

func (r *Reconciler) listRevisions(ctx context.Context, instance *v2alpha1.DatadogAgent) ([]appsv1.ControllerRevision, error) {
	revList := &appsv1.ControllerRevisionList{}
	if err := r.client.List(ctx, revList,
		client.InNamespace(instance.GetNamespace()),
		client.MatchingLabels{apicommon.DatadogAgentNameLabelKey: instance.GetName()},
	); err != nil {
		return nil, fmt.Errorf("failed to list ControllerRevisions: %w", err)
	}

	// Filter to only the revisions owned by this specific DDA instance.
	// A DDA deleted and recreated with the same name gets a new UID, so
	// revisions from the old instance are excluded here rather than being
	// mistaken for the current owner's history.
	owned := revList.Items[:0]
	for i := range revList.Items {
		if ownedByDDA(&revList.Items[i], instance) {
			owned = append(owned, revList.Items[i])
		}
	}
	revList.Items = owned
	return revList.Items, nil
}

// ensureRevision creates a ControllerRevision snapshot of the raw spec and
// annotations if it does not already exist, and returns the revision name.
//
// rawSpec (not instance.Spec, which may carry in-memory defaults) is what
// gets stored, so that revisions reflect only user-intended changes.
//
// The Revision field is a monotonic creation counter.
func (r *Reconciler) ensureRevision(
	ctx context.Context,
	instance *v2alpha1.DatadogAgent,
	rawSpec v2alpha1.DatadogAgentSpec,
	revList []appsv1.ControllerRevision,
) (string, error) {
	logger := ctrl.LoggerFrom(ctx)

	specBytes, err := v2alpha1.BuildRevisionSnapshot(rawSpec, instance.GetAnnotations())
	if err != nil {
		return "", fmt.Errorf("failed to marshal snapshot: %w", err)
	}

	gvks, _, err := r.scheme.ObjectKinds(instance)
	if err != nil {
		return "", fmt.Errorf("failed to get GVK for owner: %w", err)
	}

	data := runtime.RawExtension{Raw: specBytes}
	labels := map[string]string{
		apicommon.DatadogAgentNameLabelKey: instance.GetName(),
	}
	// Merge commonLabels from spec.global so that ControllerRevision objects
	// receive the same labels as all other operator-managed resources. Without
	// this, a Kyverno-style required-labels policy rejects the revision create
	// and stops reconciliation before any DDAI or workload resources are updated.
	// Operator-owned keys already present in labels win on conflicts.
	if instance.Spec.Global != nil {
		for k, v := range instance.Spec.Global.CommonLabels {
			if _, exists := labels[k]; !exists {
				labels[k] = v
			}
		}
	}

	// Find any existing revision with identical data, and track the max Revision.
	var matchingRev *appsv1.ControllerRevision
	maxRevision := int64(0)
	for i := range revList {
		existing := &revList[i]
		if bytes.Equal(existing.Data.Raw, specBytes) {
			matchingRev = existing
		}
		if existing.Revision > maxRevision {
			maxRevision = existing.Revision
		}
	}

	if matchingRev != nil {
		objLogger := logger.WithValues(
			"object.kind", "ControllerRevision",
			"object.namespace", matchingRev.Namespace,
			"object.name", matchingRev.Name,
		)

		// Identical content already snapshotted. Bump Revision to max+1 if it
		// has been superseded (e.g. after a revert) so ordering stays correct.
		if matchingRev.Revision < maxRevision {
			objLogger.Info("Bumping ControllerRevision to latest")
			patch := fmt.Appendf(nil, `{"revision":%d}`, maxRevision+1)
			if err := r.client.Patch(ctx, matchingRev, client.RawPatch(types.MergePatchType, patch)); err != nil && !apierrors.IsConflict(err) {
				return "", fmt.Errorf("failed to patch ControllerRevision %s: %w", matchingRev.Name, err)
			}
		}
		return matchingRev.Name, nil
	}

	nextRevision := maxRevision + 1
	rev := controllerrevisions.NewControllerRevision(instance, gvks[0], labels, data, nextRevision, nil)

	// Check for a name conflict before creating.
	existingByName := make(map[string][]byte, len(revList))
	for i := range revList {
		existingByName[revList[i].Name] = revList[i].Data.Raw
	}
	if existingData, nameUsed := existingByName[rev.Name]; nameUsed {
		if bytes.Equal(existingData, specBytes) {
			// Another process created this revision between our list and now.
			return rev.Name, nil
		}
		return "", fmt.Errorf("hash collision for ControllerRevision name %s", rev.Name)
	}

	objLogger := logger.WithValues(
		"object.kind", "ControllerRevision",
		"object.namespace", rev.Namespace,
		"object.name", rev.Name,
	)
	objLogger.Info("Creating ControllerRevision")
	if err := r.client.Create(ctx, rev); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// Another process created between our list and create.
			return rev.Name, nil
		}
		return "", fmt.Errorf("failed to create ControllerRevision %s: %w", rev.Name, err)
	}

	return rev.Name, nil
}

// gcOldRevisions deletes all but the pinned revisions and the single most
// recent unpinned one (kept as "previous").
//
// pins is a set of revision names that must never be deleted, such as the
// current revision.
func (r *Reconciler) gcOldRevisions(
	ctx context.Context,
	pins map[string]bool,
	revList []appsv1.ControllerRevision,
) error {
	logger := ctrl.LoggerFrom(ctx)

	// Identify the most recent unpinned revision to keep as previous.
	previous := ""
	previousRevision := int64(-1)
	for i := range revList {
		rev := &revList[i]
		if pins[rev.Name] {
			continue
		}
		if rev.Revision > previousRevision {
			previousRevision = rev.Revision
			previous = rev.Name
		}
	}

	for i := range revList {
		rev := &revList[i]
		if pins[rev.Name] || rev.Name == previous {
			continue
		}
		objLogger := logger.WithValues(
			"object.kind", "ControllerRevision",
			"object.namespace", rev.Namespace,
			"object.name", rev.Name,
		)
		objLogger.Info("Deleting old ControllerRevision")
		if err := r.client.Delete(ctx, rev); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to delete ControllerRevision %s: %w", rev.Name, err)
		}
	}

	return nil
}
