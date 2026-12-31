// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagent

import (
	"sync"

	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/comparison"
)

type profileMergeCacheKey struct {
	merger      *crdMerger
	baseHash    string
	profileHash string
}

type profileMergeCacheEntry struct {
	key    profileMergeCacheKey
	merged *v1alpha1.DatadogAgentInternal
}

// profileMergeCache caches merged DDAIs per (DatadogAgent, DatadogAgentProfile).
// Entries are validated against content hashes of the source DDAI and the
// profile's metadata + spec (excluding Status, ResourceVersion, and
// ManagedFields so status updates don't invalidate cached merges).
type profileMergeCache struct {
	mu      sync.RWMutex
	entries map[types.NamespacedName]map[types.NamespacedName]profileMergeCacheEntry
}

func (c *profileMergeCache) evict(ddaNamespace, ddaName string) {
	c.mu.Lock()
	delete(c.entries, types.NamespacedName{Namespace: ddaNamespace, Name: ddaName})
	c.mu.Unlock()
}

type profileMergeBatch struct {
	cache       *profileMergeCache
	ddaKey      types.NamespacedName
	merger      *crdMerger
	baseHash    string
	defaultHash string
	old         map[types.NamespacedName]profileMergeCacheEntry
	next        map[types.NamespacedName]profileMergeCacheEntry
	dirty       bool
}

func (c *profileMergeCache) begin(merger *crdMerger, baseDDAI, defaultDDAI *v1alpha1.DatadogAgentInternal, profileCount int) profileMergeBatch {
	ddaKey := types.NamespacedName{Namespace: baseDDAI.Namespace, Name: baseDDAI.Name}

	c.mu.RLock()
	old := c.entries[ddaKey]
	c.mu.RUnlock()

	baseHash, _ := comparison.GenerateMD5ForSpec(baseDDAI)
	defaultHash := baseHash
	if defaultDDAI != baseDDAI {
		defaultHash, _ = comparison.GenerateMD5ForSpec(defaultDDAI)
	}

	return profileMergeBatch{
		cache:       c,
		ddaKey:      ddaKey,
		merger:      merger,
		baseHash:    baseHash,
		defaultHash: defaultHash,
		old:         old,
		next:        make(map[types.NamespacedName]profileMergeCacheEntry, profileCount),
	}
}

func (b *profileMergeBatch) keyFor(profile *v1alpha1.DatadogAgentProfile, isDefault bool) profileMergeCacheKey {
	sourceHash := b.baseHash
	if isDefault {
		sourceHash = b.defaultHash
	}
	if sourceHash == "" {
		return profileMergeCacheKey{}
	}
	clean := *profile
	clean.Status = v1alpha1.DatadogAgentProfileStatus{}
	clean.ResourceVersion = ""
	clean.ManagedFields = nil
	profileHash, err := comparison.GenerateMD5ForSpec(&clean)
	if err != nil {
		return profileMergeCacheKey{}
	}
	return profileMergeCacheKey{
		merger:      b.merger,
		baseHash:    sourceHash,
		profileHash: profileHash,
	}
}

func (b *profileMergeBatch) getOrMerge(
	profile *v1alpha1.DatadogAgentProfile,
	isDefault bool,
	mergeFn func() (*v1alpha1.DatadogAgentInternal, error),
) (*v1alpha1.DatadogAgentInternal, error) {
	key := b.keyFor(profile, isDefault)
	profKey := types.NamespacedName{Namespace: profile.Namespace, Name: profile.Name}
	if key.profileHash != "" {
		if entry, ok := b.old[profKey]; ok && entry.key == key {
			b.next[profKey] = entry
			return entry.merged.DeepCopy(), nil
		}
	}

	merged, err := mergeFn()
	if err != nil {
		return nil, err
	}
	if key.profileHash != "" {
		b.next[profKey] = profileMergeCacheEntry{
			key:    key,
			merged: merged.DeepCopy(),
		}
		b.dirty = true
	}
	return merged, nil
}

func (b *profileMergeBatch) commit() {
	if !b.dirty && len(b.next) == len(b.old) {
		return
	}
	b.cache.mu.Lock()
	defer b.cache.mu.Unlock()
	if len(b.next) == 0 {
		delete(b.cache.entries, b.ddaKey)
		return
	}
	if b.cache.entries == nil {
		b.cache.entries = make(map[types.NamespacedName]map[types.NamespacedName]profileMergeCacheEntry)
	}
	b.cache.entries[b.ddaKey] = b.next
}
