// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/agentprofile"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

func TestProfileMergeCache(t *testing.T) {
	sch := k8sruntime.NewScheme()
	require.NoError(t, scheme.AddToScheme(sch))
	require.NoError(t, v1alpha1.AddToScheme(sch))
	require.NoError(t, v2alpha1.AddToScheme(sch))
	require.NoError(t, corev1.AddToScheme(sch))
	require.NoError(t, apiextensionsv1.AddToScheme(sch))

	crd, err := getDDAICRDFromConfig(sch)
	require.NoError(t, err)

	fakeClient := fake.NewClientBuilder().WithScheme(sch).WithObjects(crd).Build()
	merger, err := newFieldManager(context.Background(), fakeClient, sch, getDDAIGVK())
	require.NoError(t, err)

	r := &Reconciler{
		client:       fakeClient,
		scheme:       sch,
		fieldManager: merger,
	}
	ctx := context.Background()

	newBase := func(name, envVal string) *v1alpha1.DatadogAgentInternal {
		return &v1alpha1.DatadogAgentInternal{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: "default",
				Labels:    map[string]string{apicommon.DatadogAgentNameLabelKey: name},
			},
			Spec: v2alpha1.DatadogAgentSpec{
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {
						Env: []corev1.EnvVar{{Name: "BASE", Value: envVal}},
					},
				},
			},
		}
	}

	newProfile := func(name, envVal string) *v1alpha1.DatadogAgentProfile {
		return &v1alpha1.DatadogAgentProfile{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: v1alpha1.DatadogAgentProfileSpec{
				ProfileAffinity: &v1alpha1.ProfileAffinity{
					ProfileNodeAffinity: []corev1.NodeSelectorRequirement{
						{Key: "pool", Operator: corev1.NodeSelectorOpIn, Values: []string{name}},
					},
				},
				Config: &v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{{Name: "PROF", Value: envVal}},
						},
					},
				},
			},
		}
	}

	defaultProfile := agentprofile.DefaultProfile()
	p1 := newProfile("p1", "v1")
	p2 := newProfile("p2", "v1")
	base := newBase("dda-a", "base-1")
	ddaAKey := types.NamespacedName{Namespace: "default", Name: "dda-a"}
	ddaBKey := types.NamespacedName{Namespace: "default", Name: "dda-b"}
	p1Key := types.NamespacedName{Namespace: "default", Name: "p1"}
	p2Key := types.NamespacedName{Namespace: "default", Name: "p2"}

	// 1. Cold run populates cache (default + p1 + p2 = 3 entries for dda-a).
	first, err := r.applyProfilesToDDAISpec(ctx, base, base, []*v1alpha1.DatadogAgentProfile{&defaultProfile, p1, p2})
	require.NoError(t, err)
	require.Len(t, first, 3)
	assert.Len(t, r.profileMergeCache.entries[ddaAKey], 3)

	// 2. Cache hit returns independent DeepCopies; mutating caller's result,
	// profile.Status.LastUpdate, profile.ResourceVersion, or profile.ManagedFields
	// does not bust the cache.
	first[1].Labels["mutated"] = "caller"
	now := metav1.Now()
	p1.Status.LastUpdate = &now
	p1.ResourceVersion = "42"
	p1.ManagedFields = []metav1.ManagedFieldsEntry{{
		Manager:     "manager",
		Operation:   metav1.ManagedFieldsOperationUpdate,
		Subresource: "status",
		Time:        &now,
	}}
	p1PtrBefore := r.profileMergeCache.entries[ddaAKey][p1Key].merged
	p2PtrBefore := r.profileMergeCache.entries[ddaAKey][p2Key].merged
	second, err := r.applyProfilesToDDAISpec(ctx, base, base, []*v1alpha1.DatadogAgentProfile{&defaultProfile, p1, p2})
	require.NoError(t, err)
	assert.Same(t, p1PtrBefore, r.profileMergeCache.entries[ddaAKey][p1Key].merged)
	assert.NotContains(t, second[1].Labels, "mutated")
	assert.Equal(t, first[1].Annotations[constants.MD5DDAIDeploymentAnnotationKey], second[1].Annotations[constants.MD5DDAIDeploymentAnnotationKey])

	// 3. Editing p1 invalidates ONLY p1; p2 reuses its exact cached object.
	p1Updated := newProfile("p1", "v2")
	third, err := r.applyProfilesToDDAISpec(ctx, base, base, []*v1alpha1.DatadogAgentProfile{&defaultProfile, p1Updated, p2})
	require.NoError(t, err)
	assert.NotEqual(t, second[1].Annotations[constants.MD5DDAIDeploymentAnnotationKey], third[1].Annotations[constants.MD5DDAIDeploymentAnnotationKey])
	assert.NotSame(t, p1PtrBefore, r.profileMergeCache.entries[ddaAKey][p1Key].merged)
	assert.Same(t, p2PtrBefore, r.profileMergeCache.entries[ddaAKey][p2Key].merged, "unchanged profile p2 should remain cached")

	// 4. Changing base DDAI invalidates entries for that base.
	baseUpdated := newBase("dda-a", "base-2")
	fourth, err := r.applyProfilesToDDAISpec(ctx, baseUpdated, baseUpdated, []*v1alpha1.DatadogAgentProfile{&defaultProfile, p1Updated, p2})
	require.NoError(t, err)
	assert.NotEqual(t, third[1].Annotations[constants.MD5DDAIDeploymentAnnotationKey], fourth[1].Annotations[constants.MD5DDAIDeploymentAnnotationKey])

	// 5. Removing p2 prunes p2 while keeping p1's cached object untouched (zero re-merges).
	p1PtrAfterBase := r.profileMergeCache.entries[ddaAKey][p1Key].merged
	_, err = r.applyProfilesToDDAISpec(ctx, baseUpdated, baseUpdated, []*v1alpha1.DatadogAgentProfile{&defaultProfile, p1Updated})
	require.NoError(t, err)
	assert.Len(t, r.profileMergeCache.entries[ddaAKey], 2)
	assert.NotContains(t, r.profileMergeCache.entries[ddaAKey], p2Key)
	assert.Same(t, p1PtrAfterBase, r.profileMergeCache.entries[ddaAKey][p1Key].merged, "removing p2 should not re-merge p1")

	// 6. Finalizing dda-a evicts only dda-a's cache map, leaving dda-b untouched.
	baseB := newBase("dda-b", "base-b")
	_, err = r.applyProfilesToDDAISpec(ctx, baseB, baseB, []*v1alpha1.DatadogAgentProfile{&defaultProfile})
	require.NoError(t, err)
	assert.Len(t, r.profileMergeCache.entries, 2)

	require.NoError(t, r.finalizeDad(ctx, &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Name: "dda-a", Namespace: "default"}}))
	assert.NotContains(t, r.profileMergeCache.entries, ddaAKey)
	assert.Len(t, r.profileMergeCache.entries[ddaBKey], 1)
}
