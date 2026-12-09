// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package secrets

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingDecryptor returns values[k] for each key and records every call.
type countingDecryptor struct {
	mu     sync.Mutex
	values map[string]string
	err    error
	calls  [][]string
	block  chan struct{}
}

func (d *countingDecryptor) Decrypt(encrypted []string) (map[string]string, error) {
	if d.block != nil {
		<-d.block
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, append([]string(nil), encrypted...))
	if d.err != nil {
		return nil, d.err
	}
	out := map[string]string{}
	for _, k := range encrypted {
		if v, ok := d.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (d *countingDecryptor) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestCache(inner Decryptor, ttl time.Duration) (*CachedDecryptor, *fakeClock) {
	clock := &fakeClock{t: time.Unix(0, 0)}
	c := NewCachedDecryptor(inner, ttl).(*CachedDecryptor)
	c.now = clock.now
	return c, clock
}

func TestCachedDecryptorZeroTTLReturnsInner(t *testing.T) {
	inner := &countingDecryptor{}
	assert.Same(t, inner, NewCachedDecryptor(inner, 0))
}

func TestCachedDecryptorHitWithinTTL(t *testing.T) {
	inner := &countingDecryptor{values: map[string]string{"ENC[a]": "1", "ENC[b]": "2"}}
	c, clock := newTestCache(inner, time.Minute)

	out, err := c.Decrypt([]string{"ENC[a]", "ENC[b]"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ENC[a]": "1", "ENC[b]": "2"}, out)

	clock.advance(59 * time.Second)
	out, err = c.Decrypt([]string{"ENC[b]", "ENC[a]"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ENC[a]": "1", "ENC[b]": "2"}, out)
	assert.Equal(t, 1, inner.callCount())
}

func TestCachedDecryptorFetchesOnlyMisses(t *testing.T) {
	inner := &countingDecryptor{values: map[string]string{"ENC[a]": "1", "ENC[b]": "2"}}
	c, _ := newTestCache(inner, time.Minute)

	_, err := c.Decrypt([]string{"ENC[a]"})
	require.NoError(t, err)
	out, err := c.Decrypt([]string{"ENC[a]", "ENC[b]", "ENC[b]"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ENC[a]": "1", "ENC[b]": "2"}, out)
	assert.Equal(t, [][]string{{"ENC[a]"}, {"ENC[b]"}}, inner.calls)
}

func TestCachedDecryptorExpiry(t *testing.T) {
	inner := &countingDecryptor{values: map[string]string{"ENC[a]": "v1"}}
	c, clock := newTestCache(inner, time.Minute)

	_, err := c.Decrypt([]string{"ENC[a]"})
	require.NoError(t, err)

	inner.values["ENC[a]"] = "v2"
	clock.advance(time.Minute)
	out, err := c.Decrypt([]string{"ENC[a]"})
	require.NoError(t, err)
	assert.Equal(t, "v2", out["ENC[a]"])
	assert.Equal(t, 2, inner.callCount())
}

func TestCachedDecryptorEvictsExpiredEntries(t *testing.T) {
	inner := &countingDecryptor{values: map[string]string{"ENC[a]": "1", "ENC[b]": "2"}}
	c, clock := newTestCache(inner, time.Minute)

	_, err := c.Decrypt([]string{"ENC[a]"})
	require.NoError(t, err)
	clock.advance(2 * time.Minute)
	_, err = c.Decrypt([]string{"ENC[b]"})
	require.NoError(t, err)

	assert.NotContains(t, c.entries, "ENC[a]")
	assert.Contains(t, c.entries, "ENC[b]")
}

func TestCachedDecryptorDoesNotCacheFailures(t *testing.T) {
	backendErr := backendError(errors.New("boom"), true, "backend unavailable")
	inner := &countingDecryptor{err: backendErr}
	c, _ := newTestCache(inner, time.Minute)

	_, err := c.Decrypt([]string{"ENC[a]"})
	assert.Same(t, backendErr, err, "inner errors are returned unchanged")

	inner.err = nil
	inner.values = map[string]string{"ENC[a]": "1"}
	out, err := c.Decrypt([]string{"ENC[a]"})
	require.NoError(t, err)
	assert.Equal(t, "1", out["ENC[a]"])
	assert.Equal(t, 2, inner.callCount())
}

func TestCachedDecryptorDoesNotCacheMissingOrEmptyValues(t *testing.T) {
	inner := &countingDecryptor{values: map[string]string{"ENC[empty]": ""}}
	c, _ := newTestCache(inner, time.Minute)

	out, err := c.Decrypt([]string{"ENC[empty]", "ENC[absent]"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ENC[empty]": ""}, out, "the inner result is passed through for the resolver to report")

	_, err = c.Decrypt([]string{"ENC[empty]", "ENC[absent]"})
	require.NoError(t, err)
	assert.Equal(t, 2, inner.callCount())
}

func TestCachedDecryptorCoalescesConcurrentMisses(t *testing.T) {
	inner := &countingDecryptor{values: map[string]string{"ENC[a]": "1"}, block: make(chan struct{})}
	c, _ := newTestCache(inner, time.Minute)

	const callers = 10
	var wg sync.WaitGroup
	results := make([]map[string]string, callers)
	for i := range callers {
		wg.Go(func() {
			out, err := c.Decrypt([]string{"ENC[a]"})
			assert.NoError(t, err)
			results[i] = out
		})
	}
	close(inner.block)
	wg.Wait()

	assert.Equal(t, 1, inner.callCount())
	for _, out := range results {
		assert.Equal(t, map[string]string{"ENC[a]": "1"}, out)
	}
}

func TestCachedDecryptorIsConfigured(t *testing.T) {
	c := NewCachedDecryptor(&SecretBackend{}, time.Minute).(*CachedDecryptor)
	assert.False(t, c.IsConfigured())
	c = NewCachedDecryptor(&SecretBackend{cmd: "/bin/true"}, time.Minute).(*CachedDecryptor)
	assert.True(t, c.IsConfigured())
}
