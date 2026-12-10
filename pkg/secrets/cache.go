// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package secrets

import (
	"slices"
	"sync"
	"time"
)

// cachedDecryptor reuses values returned by a Decryptor for a fixed TTL.
type cachedDecryptor struct {
	inner Decryptor
	ttl   time.Duration
	now   func() time.Time

	// fetchMu allows one backend run at a time, so concurrent misses for the same handle reuse its result.
	fetchMu sync.Mutex

	mu      sync.Mutex
	entries map[string]cacheEntry
}

type cacheEntry struct {
	value   string
	expires time.Time
}

// NewCachedDecryptor wraps inner with an in-memory cache. Failures and empty values aren't cached, and a ttl of 0 or less returns inner unchanged.
func NewCachedDecryptor(inner Decryptor, ttl time.Duration) Decryptor {
	if ttl <= 0 {
		return inner
	}
	return &cachedDecryptor{inner: inner, ttl: ttl, now: time.Now, entries: map[string]cacheEntry{}}
}

// IsConfigured reports whether the inner Decryptor is configured.
func (c *cachedDecryptor) IsConfigured() bool {
	if b, ok := c.inner.(interface{ IsConfigured() bool }); ok {
		return b.IsConfigured()
	}
	return true
}

// Decrypt returns cached values and fetches the rest in one call to the inner Decryptor.
func (c *cachedDecryptor) Decrypt(encrypted []string) (map[string]string, error) {
	out, missing := c.lookup(encrypted)
	if len(missing) == 0 {
		return out, nil
	}

	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()
	// Another call may have fetched these while this one waited.
	fetched, missing := c.lookup(missing)
	for k, v := range fetched {
		out[k] = v
	}
	if len(missing) == 0 {
		return out, nil
	}

	values, err := c.inner.Decrypt(missing)
	if err != nil {
		return nil, err
	}
	c.store(missing, values)
	for _, k := range missing {
		if v, ok := values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

// lookup returns unexpired values for keys and the keys that need a fetch.
func (c *cachedDecryptor) lookup(keys []string) (map[string]string, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.evictExpired(now)
	out := make(map[string]string, len(keys))
	var missing []string
	for _, k := range keys {
		if _, seen := out[k]; seen {
			continue
		}
		if e, ok := c.entries[k]; ok {
			out[k] = e.value
			continue
		}
		if !slices.Contains(missing, k) {
			missing = append(missing, k)
		}
	}
	return out, missing
}

func (c *cachedDecryptor) store(keys []string, values map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	expires := c.now().Add(c.ttl)
	for _, k := range keys {
		if v, ok := values[k]; ok && v != "" {
			c.entries[k] = cacheEntry{value: v, expires: expires}
		}
	}
}

// evictExpired removes expired entries. Callers hold mu.
func (c *cachedDecryptor) evictExpired(now time.Time) {
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
		}
	}
}
