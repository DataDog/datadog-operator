// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

const (
	// coreGroupSizedReplicasAnnotation records the replica count the Operator last set on the core group. A live count
	// that differs means something else (an HPA, a DPA, kubectl scale) scales the Deployment, and the Operator backs off.
	coreGroupSizedReplicasAnnotation = "agent.datadoghq.com/core-group-sized-replicas"

	coreGroupTwoReplicasScore   int64 = 10_000
	coreGroupThreeReplicasScore int64 = 100_000

	coreGroupCountsTTL = 10 * time.Minute

	// coreGroupFallbackReplicas is used until the Operator first manages to count the cluster's objects, unless the
	// Deployment already carries a count the Operator set.
	coreGroupFallbackReplicas int32 = 2
)

// coreGroupCounts holds the cluster-wide object counts the core group's size is based on.
type coreGroupCounts struct {
	pods        int64
	nodes       int64
	deployments int64
	replicaSets int64
	jobs        int64
}

// score weights pods and nodes higher because they produce the most KSM series per object.
func (c coreGroupCounts) score() int64 {
	return 3*c.pods + 2*c.nodes + c.deployments + c.replicaSets + c.jobs
}

func coreGroupReplicasForScore(score int64) int32 {
	switch {
	case score >= coreGroupThreeReplicasScore:
		return 3
	case score >= coreGroupTwoReplicasScore:
		return 2
	default:
		return 1
	}
}

// coreGroupSizer counts objects through the API server and caches the counts, since they are cluster-wide and change
// slowly.
type coreGroupSizer struct {
	reader client.Reader
	now    func() time.Time

	mu        sync.Mutex
	counts    coreGroupCounts
	fetchedAt time.Time
}

func newCoreGroupSizer(reader client.Reader) *coreGroupSizer {
	return &coreGroupSizer{reader: reader, now: time.Now}
}

// replicas returns the core group's replica count. When counting fails, it uses the last counts that succeeded, however
// old. If none ever did, it returns seed, the count the Operator last set on the Deployment, or coreGroupFallbackReplicas
// without one; the returned counts are nil in that case.
func (s *coreGroupSizer) replicas(ctx context.Context, seed *int32) (int32, *coreGroupCounts) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.fetchedAt.IsZero() || s.now().Sub(s.fetchedAt) >= coreGroupCountsTTL {
		counts, err := s.fetchCounts(ctx)
		switch {
		case err == nil:
			s.counts = counts
			s.fetchedAt = s.now()
		case s.fetchedAt.IsZero():
			replicas := coreGroupFallbackReplicas
			if seed != nil {
				replicas = *seed
			}
			ctrl.LoggerFrom(ctx).Error(err, "counting objects for core group sizing, keeping a replica count until a count succeeds", "replicas", replicas)
			return replicas, nil
		default:
			ctrl.LoggerFrom(ctx).Error(err, "refreshing object counts for core group sizing, using the previous counts", "countedAt", s.fetchedAt)
		}
	}
	counts := s.counts
	return coreGroupReplicasForScore(counts.score()), &counts
}

func (s *coreGroupSizer) fetchCounts(ctx context.Context) (coreGroupCounts, error) {
	var counts coreGroupCounts
	for _, target := range []struct {
		gvk   schema.GroupVersionKind
		count *int64
	}{
		{corev1.SchemeGroupVersion.WithKind("PodList"), &counts.pods},
		{corev1.SchemeGroupVersion.WithKind("NodeList"), &counts.nodes},
		{appsv1.SchemeGroupVersion.WithKind("DeploymentList"), &counts.deployments},
		{appsv1.SchemeGroupVersion.WithKind("ReplicaSetList"), &counts.replicaSets},
		{batchv1.SchemeGroupVersion.WithKind("JobList"), &counts.jobs},
	} {
		n, err := countObjects(ctx, s.reader, target.gvk)
		if err != nil {
			return coreGroupCounts{}, fmt.Errorf("counting %s: %w", target.gvk.Kind, err)
		}
		*target.count = n
	}
	return counts, nil
}

// countObjects counts objects with a metadata-only list of limit 1. The API server reports how many items remain for
// lists without selectors, and omits the count only when the list is complete.
func countObjects(ctx context.Context, reader client.Reader, listGVK schema.GroupVersionKind) (int64, error) {
	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(listGVK)
	if err := reader.List(ctx, list, client.Limit(1)); err != nil {
		return 0, err
	}
	if list.RemainingItemCount != nil {
		return int64(len(list.Items)) + *list.RemainingItemCount, nil
	}
	if list.Continue != "" {
		return 0, errors.New("the API server returned a partial list without remainingItemCount")
	}
	return int64(len(list.Items)), nil
}

// coreGroupSizingEnabled returns whether the Operator sizes the core group; only the opt-out annotation set to false
// turns it off.
func coreGroupSizingEnabled(obj metav1.Object) bool {
	enabled, err := strconv.ParseBool(obj.GetAnnotations()[datadoghqv2alpha1.AnnotationExperimentalCoreGroupSizing])
	return err != nil || enabled
}

// deploymentHashInput returns what a Deployment's spec hash covers. The core group's sizing annotation is included so a
// change to it alone is written; that only touches Deployment metadata, never the pod template, so no pods restart.
// Other Deployments hash their spec alone, as before.
func deploymentHashInput(deployment *appsv1.Deployment) any {
	sized, ok := deployment.Annotations[coreGroupSizedReplicasAnnotation]
	if !ok {
		return deployment.Spec
	}
	return struct {
		Spec          appsv1.DeploymentSpec `json:"spec"`
		SizedReplicas string                `json:"sizedReplicas"`
	}{deployment.Spec, sized}
}

// sizeCoreGroup sets the core group Deployment's replica count from the cluster's size, unless something else has
// changed the live count since the Operator last set it. It must only be called when no replica count is configured.
func (r *Reconciler) sizeCoreGroup(ctx context.Context, deployment *appsv1.Deployment) error {
	current := &appsv1.Deployment{}
	err := r.client.Get(ctx, client.ObjectKeyFromObject(deployment), current)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	exists := err == nil

	var seed *int32
	if exists {
		if last := current.Annotations[coreGroupSizedReplicasAnnotation]; last != "" {
			if current.Spec.Replicas == nil || strconv.Itoa(int(*current.Spec.Replicas)) != last {
				setDeploymentAnnotation(deployment, coreGroupSizedReplicasAnnotation, last)
				return nil
			}
			seed = current.Spec.Replicas
		}
	}

	replicas, counts := r.coreSizer.replicas(ctx, seed)
	if !exists || current.Spec.Replicas == nil || *current.Spec.Replicas != replicas {
		fields := []any{"replicas", replicas}
		if counts != nil {
			fields = append(fields, "score", counts.score(), "pods", counts.pods, "nodes", counts.nodes,
				"deployments", counts.deployments, "replicaSets", counts.replicaSets, "jobs", counts.jobs)
		}
		ctrl.LoggerFrom(ctx).Info("Sizing the core cluster checks runner group", fields...)
	}
	deployment.Spec.Replicas = &replicas
	setDeploymentAnnotation(deployment, coreGroupSizedReplicasAnnotation, strconv.Itoa(int(replicas)))
	return nil
}

func setDeploymentAnnotation(deployment *appsv1.Deployment, key, value string) {
	if deployment.Annotations == nil {
		deployment.Annotations = map[string]string{}
	}
	deployment.Annotations[key] = value
}
