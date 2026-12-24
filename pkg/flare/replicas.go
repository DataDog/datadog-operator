// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package flare

import (
	"context"
	"errors"
	"fmt"
	"sort"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// MaxOperatorReplicasWithLogs is the largest number of Operator pods,
	// the pod handling the flare included, whose logs are all collected.
	// Above it, only the logs of the pod handling the flare are collected.
	MaxOperatorReplicasWithLogs = 10
	// maxOperatorPodsListed caps the Operator pods listed for a flare.
	maxOperatorPodsListed = 1000
)

// OperatorReplicaSelector returns the selector of the Operator pods: the
// spec.selector of the Deployment that owns pod, or of its ReplicaSet when the
// Deployment can't be read. It never uses the labels of pod itself, which can
// hold per-pod labels such as its zone. The error is set when the Deployment
// selector couldn't be used, even if the ReplicaSet one was returned.
func OperatorReplicaSelector(ctx context.Context, reader client.Reader, pod *corev1.Pod) (labels.Selector, error) {
	var rsName string
	for _, ref := range pod.OwnerReferences {
		if ref.Kind == "ReplicaSet" {
			rsName = ref.Name
			break
		}
	}
	if rsName == "" {
		return nil, fmt.Errorf("the Operator pod %s/%s isn't owned by a ReplicaSet", pod.Namespace, pod.Name)
	}
	rs := &appsv1.ReplicaSet{}
	if err := reader.Get(ctx, types.NamespacedName{Namespace: pod.Namespace, Name: rsName}, rs); err != nil {
		return nil, fmt.Errorf("unable to get the Operator ReplicaSet: %w", err)
	}

	var deployErr error
	for _, ref := range rs.OwnerReferences {
		if ref.Kind != "Deployment" {
			continue
		}
		deploy := &appsv1.Deployment{}
		if err := reader.Get(ctx, types.NamespacedName{Namespace: pod.Namespace, Name: ref.Name}, deploy); err != nil {
			deployErr = fmt.Errorf("unable to get the Operator Deployment, using the ReplicaSet selector: %w", err)
			break
		}
		selector, err := nonEmptySelector(deploy.Spec.Selector)
		if err == nil {
			return selector, nil
		}
		deployErr = fmt.Errorf("invalid Operator Deployment selector, using the ReplicaSet selector: %w", err)
		break
	}

	selector, err := nonEmptySelector(rs.Spec.Selector)
	if err != nil {
		return nil, errors.Join(deployErr, fmt.Errorf("invalid Operator ReplicaSet selector: %w", err))
	}
	return selector, deployErr
}

func nonEmptySelector(ls *metav1.LabelSelector) (labels.Selector, error) {
	if ls == nil {
		return nil, errors.New("no selector")
	}
	selector, err := metav1.LabelSelectorAsSelector(ls)
	if err != nil {
		return nil, err
	}
	// An empty selector would match every pod of the namespace.
	if selector.Empty() {
		return nil, errors.New("empty selector")
	}
	return selector, nil
}

// OperatorPodsForFlare returns the Operator pods of a flare: pod, the one
// handling the flare, first, with the default log limits, then the other
// replicas of its Deployment, by name. Up to MaxOperatorReplicasWithLogs pods
// in total, the other replicas get the last ReplicaLogTailLines lines of their
// logs, with no head. Above it, only pod's logs are collected, and the others
// are listed with SkippedReason set.
func OperatorPodsForFlare(ctx context.Context, c *Collection, pod *corev1.Pod) []OperatorPod {
	pods := []OperatorPod{{Pod: *pod}}
	selector, err := OperatorReplicaSelector(ctx, c.Env.Reader, pod)
	c.Warn(err)
	if selector == nil {
		return pods
	}

	list := &corev1.PodList{}
	if err := c.Env.Reader.List(ctx, list, client.InNamespace(pod.Namespace), client.MatchingLabelsSelector{Selector: selector}, client.Limit(maxOperatorPodsListed)); err != nil {
		c.Warn(fmt.Errorf("unable to list the other Operator replicas: %w", err))
		return pods
	}
	truncated := list.Continue != "" || len(list.Items) > maxOperatorPodsListed
	if len(list.Items) > maxOperatorPodsListed {
		list.Items = list.Items[:maxOperatorPodsListed]
	}
	others := make([]corev1.Pod, 0, len(list.Items))
	for i := range list.Items {
		if list.Items[i].Name != pod.Name {
			others = append(others, list.Items[i])
		}
	}
	sort.Slice(others, func(i, j int) bool { return others[i].Name < others[j].Name })

	total := 1 + len(others)
	leaderOnly := truncated || total > MaxOperatorReplicasWithLogs
	if leaderOnly {
		found := fmt.Sprintf("%d", total)
		if truncated {
			found = fmt.Sprintf("more than %d", maxOperatorPodsListed)
		}
		c.Warn(fmt.Errorf("%s Operator pods found; logs collected from the leader only", found))
	}
	for i := range others {
		operatorPod := OperatorPod{Pod: others[i], Limits: LogLimits{TailLines: ReplicaLogTailLines, NoHead: true}}
		if leaderOnly {
			operatorPod.SkippedReason = SkippedTooManyReplicas
		}
		pods = append(pods, operatorPod)
	}
	return pods
}
