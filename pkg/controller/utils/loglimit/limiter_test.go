// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package loglimit

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/zapr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
)

func newTestLogger(level zapcore.Level, opts ...zap.Option) (logr.Logger, *observer.ObservedLogs) {
	core, logs := observer.New(level)
	return zapr.NewLogger(zap.New(core, opts...)), logs
}

func newLimiterWithClock(window time.Duration, maxEntries int, start time.Time) (*Limiter, func(time.Duration)) {
	now := start
	var mu sync.Mutex
	lim := NewLimiter(window, maxEntries)
	lim.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}
	return lim, advance
}

func TestAttach_DefaultIsUnthrottled(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-a")

	// Normal logger calls pass through unthrottled.
	logger.Info("Reconciling DatadogAgent")
	logger.Info("Reconciling DatadogAgent")
	logger.Error(errors.New("boom"), "reconcile failed")
	logger.Error(errors.New("boom"), "reconcile failed")

	assert.Equal(t, 4, logs.Len())
}

func TestThrottle_SuppressAndRollover(t *testing.T) {
	lim, advance := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-a")

	emitAdvisory := func() {
		Throttle(logger).Info("version too old", "version", "7.70.0")
	}

	// First sighting logs at Info without a suppressed field.
	emitAdvisory()
	require.Equal(t, 1, logs.Len())
	entry := logs.All()[0]
	assert.Equal(t, zapcore.InfoLevel, entry.Level)
	assert.Equal(t, "version too old", entry.Message)
	assert.Equal(t, "7.70.0", entry.ContextMap()["version"])
	_, hasSuppressed := entry.ContextMap()["suppressed"]
	assert.False(t, hasSuppressed)

	// Repeats inside the window are suppressed at Info level.
	advance(15 * time.Second)
	emitAdvisory()
	advance(15 * time.Second)
	emitAdvisory()
	assert.Equal(t, 1, logs.Len())

	// Different call site in the same scope logs independently.
	Throttle(logger).Info("other advisory")
	assert.Equal(t, 2, logs.Len())

	// After the window elapses, next sighting logs at Info with prior suppressed count.
	advance(10 * time.Minute)
	emitAdvisory()
	require.Equal(t, 3, logs.Len())
	rollover := logs.All()[2]
	assert.Equal(t, zapcore.InfoLevel, rollover.Level)
	assert.Equal(t, "version too old", rollover.Message)
	assert.Equal(t, uint32(2), rollover.ContextMap()["suppressed"])

	// Subsequent window with zero suppressed repeats omits the suppressed field.
	advance(10 * time.Minute)
	emitAdvisory()
	require.Equal(t, 4, logs.Len())
	_, hasSuppressed = logs.All()[3].ContextMap()["suppressed"]
	assert.False(t, hasSuppressed)
}

func TestThrottle_DynamicMessageDoesNotBlowUpCardinality(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-a")

	// Dynamic msg text from the same call site still deduplicates to a single entry.
	for i := range 20 {
		Throttle(logger).Info(fmt.Sprintf("dynamic advisory #%d", i))
	}

	assert.Equal(t, 1, logs.Len())
	assert.Len(t, lim.entries, 1)
}

func TestThrottle_DistinctCallSitesSameMessageDoNotCollide(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-a")

	// Two distinct call sites logging the same generic message do not silence each other.
	Throttle(logger).Info("agent version is too low")
	Throttle(logger).Info("agent version is too low")

	assert.Equal(t, 2, logs.Len())
	assert.Len(t, lim.entries, 2)
}

func TestThrottle_HelperWithCallDepthKeysOnCaller(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-a")

	logViaHelper := func(msg string) {
		Throttle(logger.WithCallDepth(1)).Info(msg)
	}

	// Each caller of a WithCallDepth(1) helper gets its own call-site bucket.
	for range 3 {
		logViaHelper("helper advisory")
	}
	for range 3 {
		logViaHelper("helper advisory")
	}

	assert.Equal(t, 2, logs.Len())
	assert.Len(t, lim.entries, 2)
}

func TestThrottleFor_OverridesWindow(t *testing.T) {
	lim, advance := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-a")

	emitShort := func() {
		ThrottleFor(logger, 1*time.Minute).Info("short window")
	}

	emitShort()
	advance(30 * time.Second)
	emitShort()
	assert.Equal(t, 1, logs.Len())

	advance(31 * time.Second)
	emitShort()
	require.Equal(t, 2, logs.Len())
	assert.Equal(t, uint32(1), logs.All()[1].ContextMap()["suppressed"])
}

func TestThrottle_DemotesToDebugWhenSuppressed(t *testing.T) {
	lim, advance := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.DebugLevel)
	logger := Attach(base, lim, "scope-a")

	emit := func() {
		Throttle(logger).Info("advisory", "k", "v")
	}

	emit()
	advance(15 * time.Second)
	emit()

	require.Equal(t, 2, logs.Len())
	assert.Equal(t, zapcore.InfoLevel, logs.All()[0].Level)
	assert.Equal(t, zapcore.DebugLevel, logs.All()[1].Level)
	assert.Equal(t, "advisory", logs.All()[1].Message)
	assert.Equal(t, "v", logs.All()[1].ContextMap()["k"])
}

func TestThrottle_ErrorSuppressAndDemote(t *testing.T) {
	lim, advance := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.DebugLevel)
	logger := Attach(base, lim, "scope-a")
	errBoom := errors.New("bad config")

	emitErr := func() {
		Throttle(logger).Error(errBoom, "invalid config")
	}

	emitErr()
	advance(15 * time.Second)
	emitErr()
	advance(10 * time.Minute)
	emitErr()

	require.Equal(t, 3, logs.Len())
	assert.Equal(t, zapcore.ErrorLevel, logs.All()[0].Level)
	assert.Equal(t, zapcore.DebugLevel, logs.All()[1].Level)
	assert.Equal(t, "bad config", logs.All()[1].ContextMap()["error"])
	assert.Equal(t, zapcore.ErrorLevel, logs.All()[2].Level)
	assert.Equal(t, uint32(1), logs.All()[2].ContextMap()["suppressed"])
}

func TestWithValuesAndWithName_PreserveLimiterAndContextFields(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)

	// Simulate reconcileLogConstructor -> controller-runtime reconcileID -> child logger.
	logger := Attach(base.WithName("controllers.DatadogAgentInternal").WithValues("namespace", "datadog", "name", "dda"), lim, "datadog/dda")
	logger = logger.WithValues("reconcileID", "req-1")
	logger = logger.WithValues("dd.trace_id", "12345").WithName("kueue")

	for range 2 {
		Throttle(logger).Info("advisory")
	}

	require.Equal(t, 1, logs.Len())
	entry := logs.All()[0]
	assert.Equal(t, "controllers.DatadogAgentInternal.kueue", entry.LoggerName)
	fields := entry.ContextMap()
	assert.Equal(t, "datadog", fields["namespace"])
	assert.Equal(t, "dda", fields["name"])
	assert.Equal(t, "req-1", fields["reconcileID"])
	assert.Equal(t, "12345", fields["dd.trace_id"])
}

func TestWithObjectScope_IsolatesObjectsAndResetsOnChanges(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)

	objA := &metav1.ObjectMeta{
		UID:         types.UID("uid-a"),
		Namespace:   "ns",
		Name:        "dda-a",
		Generation:  1,
		Annotations: map[string]string{"agent.datadoghq.com/kueue-enabled": "true"},
	}
	objB := &metav1.ObjectMeta{
		UID:         types.UID("uid-b"),
		Namespace:   "ns",
		Name:        "dda-b",
		Generation:  1,
		Annotations: map[string]string{"agent.datadoghq.com/kueue-enabled": "true"},
	}

	emitFor := func(obj metav1.Object) {
		reqLogger := Attach(base, lim, obj.GetNamespace()+"/"+obj.GetName())
		ctx := WithObjectScope(ctrl.LoggerInto(context.Background(), reqLogger), obj)
		Throttle(ctrl.LoggerFrom(ctx)).Info("advisory")
	}

	// Object A logs once, then is suppressed.
	emitFor(objA)
	emitFor(objA)
	assert.Equal(t, 1, logs.Len())

	// Object B is not suppressed by Object A.
	emitFor(objB)
	assert.Equal(t, 2, logs.Len())

	// Spec change (Generation bump) on Object A logs immediately.
	objA.Generation = 2
	emitFor(objA)
	assert.Equal(t, 3, logs.Len())

	// Annotation change (without Generation bump) on Object A logs immediately.
	objA.Annotations["agent.datadoghq.com/kueue-config"] = `{"clusterAgentEvents":true}`
	emitFor(objA)
	assert.Equal(t, 4, logs.Len())

	// Unchanged Object A is suppressed again.
	emitFor(objA)
	assert.Equal(t, 4, logs.Len())

	// Unrelated and transient annotations do not bust the rate-limit scope.
	objA.Annotations["kubectl.kubernetes.io/last-applied-configuration"] = `{"v":1}`
	objA.Annotations["experiment.datadoghq.com/status"] = "running"
	objA.Annotations["fleet.datadoghq.com/pending"] = "op-1"
	emitFor(objA)
	assert.Equal(t, 4, logs.Len())

	// Bare datadoghq.com/* annotations (e.g. management-policy) also reset throttling.
	objA.Annotations["datadoghq.com/management-policy"] = "orphan"
	emitFor(objA)
	assert.Equal(t, 5, logs.Len())

	// Nil and typed-nil objects preserve the existing scope instead of panicking or clobbering it with "".
	var typedNil *metav1.ObjectMeta
	assert.Empty(t, ScopeFromObject(typedNil))
	ctxNil := WithObjectScope(ctrl.LoggerInto(context.Background(), Attach(base, lim, "ns/dda-nil")), nil)
	ctxNil = WithObjectScope(ctxNil, typedNil)
	for range 2 {
		Throttle(ctrl.LoggerFrom(ctxNil)).Info("nil-obj advisory")
	}
	assert.Equal(t, 1, logs.FilterMessage("nil-obj advisory").Len())
}

func TestThrottle_FallbackWithoutLimiter(t *testing.T) {
	base, logs := newTestLogger(zapcore.InfoLevel)

	Throttle(base).Info("advisory")
	Throttle(base).Info("advisory")

	assert.Equal(t, 2, logs.Len())
}

func TestAttachAndThrottle_PreserveCallerLocation(t *testing.T) {
	lim := NewLimiter(10*time.Minute, 0)
	base, logs := newTestLogger(zapcore.InfoLevel, zap.AddCaller())
	logger := Attach(base, lim, "scope-caller")

	_, expectedFile, line1, ok := runtime.Caller(0)
	require.True(t, ok)
	logger.Info("unthrottled") // line1 + 2

	_, _, line2, ok := runtime.Caller(0)
	require.True(t, ok)
	Throttle(logger).Info("throttled") // line2 + 2

	_, _, line3, ok := runtime.Caller(0)
	require.True(t, ok)
	Throttle(logger).Error(errors.New("boom"), "throttled error") // line3 + 2

	require.Equal(t, 3, logs.Len())
	assert.Equal(t, expectedFile, logs.All()[0].Caller.File)
	assert.Equal(t, line1+2, logs.All()[0].Caller.Line)
	assert.Equal(t, expectedFile, logs.All()[1].Caller.File)
	assert.Equal(t, line2+2, logs.All()[1].Caller.Line)
	assert.Equal(t, expectedFile, logs.All()[2].Caller.File)
	assert.Equal(t, line3+2, logs.All()[2].Caller.Line)

	// Verify limiter entries store the exact caller (file, line, isError) keys.
	assert.Contains(t, lim.entries, limitKey{scope: "scope-caller", file: expectedFile, line: line2 + 2, isError: false})
	assert.Contains(t, lim.entries, limitKey{scope: "scope-caller", file: expectedFile, line: line3 + 2, isError: true})
}

func TestThrottle_HelperWithCallDepthSeparatesInfoAndError(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-info-err")

	logOutcome := func(err error) {
		l := Throttle(logger.WithCallDepth(1))
		if err != nil {
			l.Error(err, "outcome failed")
			return
		}
		l.Info("outcome ok")
	}

	// Same caller line invoking a WithCallDepth(1) helper for Info then Error must not collide.
	for _, err := range []error{nil, nil, errors.New("boom"), errors.New("boom")} {
		logOutcome(err)
	}

	require.Equal(t, 2, logs.Len())
	assert.Equal(t, zapcore.InfoLevel, logs.All()[0].Level)
	assert.Equal(t, zapcore.ErrorLevel, logs.All()[1].Level)
	assert.Len(t, lim.entries, 2)
}

func TestThrottle_CallerFallbackKeysOnMessage(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	// Excessive callDepth makes runtime.Caller return ok=false (file==""), exercising message fallback.
	logger := Attach(base, lim, "scope-fallback").WithCallDepth(1000)

	for range 2 {
		Throttle(logger).Info("fallback msg A")
	}
	Throttle(logger).Info("fallback msg B")

	assert.Equal(t, 2, logs.Len())
	assert.Contains(t, lim.entries, limitKey{scope: "scope-fallback", msg: "fallback msg A"})
	assert.Contains(t, lim.entries, limitKey{scope: "scope-fallback", msg: "fallback msg B"})
}

func TestThrottle_NegativeCallDepthDoesNotCollapseCallSites(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-neg").WithCallDepth(-2)

	Throttle(logger).Info("site-1")
	Throttle(logger).Info("site-2")

	assert.Equal(t, 2, logs.Len())
	assert.Len(t, lim.entries, 2)
}

func TestLimiter_MixedWindowsEarliestExpiryPruning(t *testing.T) {
	lim, advance := newLimiterWithClock(10*time.Minute, 2, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope-mixed")

	emitShort := func() { ThrottleFor(logger, 1*time.Minute).Info("short") }
	emitLong := func() { Throttle(logger).Info("long") }

	emitShort() // expires at T+1m
	emitLong()  // expires at T+10m
	require.Len(t, lim.entries, 2)

	// At T+30s, neither entry has expired; a third call site passes through without evicting.
	advance(30 * time.Second)
	Throttle(logger).Info("overflow")
	assert.Len(t, lim.entries, 2)

	// At T+1m05s, short has expired while long is still active; inserting a new key prunes only short.
	advance(35 * time.Second)
	for range 2 {
		Throttle(logger).Info("new-after-short-expiry")
	}
	assert.Len(t, lim.entries, 2)
	assert.Equal(t, 1, logs.FilterMessage("new-after-short-expiry").Len())
	// Long is still tracked and suppressed inside its 10m window.
	emitLong()
	assert.Equal(t, 1, logs.FilterMessage("long").Len())
}

func TestLimiter_BoundedEntriesPruneAndPassThrough(t *testing.T) {
	lim, advance := newLimiterWithClock(5*time.Minute, 2, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope")

	// Fill to capacity (2 distinct call-site entries).
	Throttle(logger).Info("msg-1")
	Throttle(logger).Info("msg-2")
	// Third distinct call site while capacity is full passes through without growing map.
	for range 2 {
		Throttle(logger).Info("msg-3")
	}
	assert.Equal(t, 4, logs.Len())
	assert.Len(t, lim.entries, 2)

	// After window expires, inserting a new call site prunes expired entries and tracks it.
	advance(6 * time.Minute)
	for range 2 {
		Throttle(logger).Info("msg-4")
	}
	assert.Equal(t, 5, logs.Len())
	assert.Len(t, lim.entries, 1)
}

func TestLimiter_DisabledWhenNonPositiveWindow(t *testing.T) {
	base, logs := newTestLogger(zapcore.InfoLevel)

	for _, tc := range []struct {
		name string
		lim  *Limiter
	}{
		{name: "NewLimiter(0, 0)", lim: NewLimiter(0, 0)},
		{name: "zero-value &Limiter{}", lim: &Limiter{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := logs.Len()
			logger := Attach(base, tc.lim, "scope")
			for range 2 {
				Throttle(logger).Info("advisory")
			}
			for range 2 {
				ThrottleFor(logger, time.Minute).Info("advisory")
			}
			assert.Equal(t, 4, logs.Len()-before)
		})
	}
}

func TestThrottleAndScope_PreserveVerbosityLevel(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.InfoLevel)
	logger := Attach(base, lim, "scope")

	// V(1) logs must never be promoted to Info by Throttle, WithScope, or Attach.
	Throttle(logger.V(1)).Info("debug via Throttle(V(1))")
	Throttle(logger).V(1).Info("debug via Throttle().V(1)")
	WithScope(logger.V(1), "scope-2").Info("debug via WithScope(V(1))")
	Attach(base.V(1), lim, "scope-3").Info("debug via Attach(V(1))")
	assert.Equal(t, 0, logs.Len())

	// At Debug level, V(1) logs pass through unthrottled without creating limiter entries.
	dbgBase, dbgLogs := newTestLogger(zapcore.DebugLevel)
	dbgLogger := Attach(dbgBase, lim, "scope-dbg")
	for range 2 {
		Throttle(dbgLogger.V(1)).Info("debug repeat")
	}
	assert.Equal(t, 2, dbgLogs.Len())
	assert.Empty(t, lim.entries)
}

func TestThrottle_ErrorNilDemote(t *testing.T) {
	lim, _ := newLimiterWithClock(10*time.Minute, 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base, logs := newTestLogger(zapcore.DebugLevel)
	logger := Attach(base, lim, "scope")

	for range 2 {
		Throttle(logger).Error(nil, "nil error msg")
	}

	require.Equal(t, 2, logs.Len())
	assert.Equal(t, zapcore.ErrorLevel, logs.All()[0].Level)
	assert.Equal(t, zapcore.DebugLevel, logs.All()[1].Level)
	_, hasErr := logs.All()[1].ContextMap()["error"]
	assert.False(t, hasErr)
}

func TestAttach_ReattachPreservesCallerLocation(t *testing.T) {
	lim := NewLimiter(10*time.Minute, 0)
	base, logs := newTestLogger(zapcore.InfoLevel, zap.AddCaller())
	logger := Attach(Attach(base, lim, "scope-1"), lim, "scope-2")

	_, expectedFile, line, ok := runtime.Caller(0)
	require.True(t, ok)
	Throttle(logger).Info("reattached") // line + 2

	require.Equal(t, 1, logs.Len())
	assert.Equal(t, expectedFile, logs.All()[0].Caller.File)
	assert.Equal(t, line+2, logs.All()[0].Caller.Line)
}

func TestLimiter_ConcurrentAccess(t *testing.T) {
	lim := NewLimiter(10*time.Minute, 64)
	base, logs := newTestLogger(zapcore.InfoLevel)

	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			logger := Attach(base, lim, fmt.Sprintf("scope-%d", id%3))
			for range 20 {
				Throttle(logger).Info("concurrent advisory")
			}
		}(i)
	}
	wg.Wait()

	// Exactly 3 scopes -> 3 emissions.
	assert.Equal(t, 3, logs.Len())
}
