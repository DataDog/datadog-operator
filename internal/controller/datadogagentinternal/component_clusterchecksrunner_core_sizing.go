// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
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
)

const (
	// coreGroupSizedReplicasAnnotation records the replica count the Operator last set on the core group. A live count
	// that differs means something else (an HPA, a DPA, kubectl scale) scales the Deployment, and the Operator backs off.
	coreGroupSizedReplicasAnnotation = "agent.datadoghq.com/core-group-sized-replicas"

	coreGroupTwoReplicasScore   int64 = 10_000
	coreGroupThreeReplicasScore int64 = 100_000

	coreGroupCountsTTL = 10 * time.Minute

	// countPageSize is used only when the API server doesn't return remainingItemCount.
	countPageSize int64 = 500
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

// replicas returns the core group's replica count for the current counts. When a refresh fails, the previous counts
// are used if there are any.
func (s *coreGroupSizer) replicas(ctx context.Context) (int32, coreGroupCounts, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.fetchedAt.IsZero() || s.now().Sub(s.fetchedAt) >= coreGroupCountsTTL {
		counts, err := s.fetchCounts(ctx)
		if err != nil {
			if s.fetchedAt.IsZero() {
				return 0, coreGroupCounts{}, err
			}
			ctrl.LoggerFrom(ctx).Error(err, "refreshing object counts for core group sizing, using the previous counts")
		} else {
			s.counts = counts
			s.fetchedAt = s.now()
		}
	}
	return coreGroupReplicasForScore(s.counts.score()), s.counts, nil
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

// countObjects counts objects with metadata-only lists. A list with limit=1 is enough when the API server returns
// remainingItemCount; otherwise it pages through.
func countObjects(ctx context.Context, reader client.Reader, listGVK schema.GroupVersionKind) (int64, error) {
	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(listGVK)
	if err := reader.List(ctx, list, client.Limit(1)); err != nil {
		return 0, err
	}
	if list.RemainingItemCount != nil {
		return int64(len(list.Items)) + *list.RemainingItemCount, nil
	}

	count := int64(len(list.Items))
	for cont := list.Continue; cont != ""; cont = list.Continue {
		list = &metav1.PartialObjectMetadataList{}
		list.SetGroupVersionKind(listGVK)
		if err := reader.List(ctx, list, client.Limit(countPageSize), client.Continue(cont)); err != nil {
			return 0, err
		}
		count += int64(len(list.Items))
	}
	return count, nil
}

func (r *Reconciler) coreGroupSizer() *coreGroupSizer {
	r.coreSizerOnce.Do(func() {
		if r.coreSizer != nil {
			return
		}
		reader := r.apiReader
		if reader == nil {
			reader = r.client
		}
		r.coreSizer = newCoreGroupSizer(reader)
	})
	return r.coreSizer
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

	if exists {
		if last, ok := current.Annotations[coreGroupSizedReplicasAnnotation]; ok && last != "" {
			if current.Spec.Replicas == nil || strconv.Itoa(int(*current.Spec.Replicas)) != last {
				setDeploymentAnnotation(deployment, coreGroupSizedReplicasAnnotation, last)
				return nil
			}
		}
	}

	replicas, counts, err := r.coreGroupSizer().replicas(ctx)
	if err != nil {
		return err
	}
	if !exists || current.Spec.Replicas == nil || *current.Spec.Replicas != replicas {
		ctrl.LoggerFrom(ctx).Info("Sizing the core cluster checks runner group", "replicas", replicas, "score", counts.score(),
			"pods", counts.pods, "nodes", counts.nodes, "deployments", counts.deployments, "replicaSets", counts.replicaSets, "jobs", counts.jobs)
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
