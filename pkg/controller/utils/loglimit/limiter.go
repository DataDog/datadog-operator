// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

// Package loglimit provides opt-in, per-object, sliding-window rate limiting on
// top of standard logr context loggers.
//
// In Kubernetes controllers that reconcile periodically (e.g. every 15s),
// important configuration advisories are often demoted to debug (V(1)) to avoid
// log spam. With this package, a controller attaches a Limiter once to its
// request logger via Attach (pass-through by default), and any downstream caller
// (reconcilers, features, overrides, global helpers) can opt a specific log
// call into rate limiting using the same logr.Logger:
//
//	loglimit.Throttle(logger).Info("feature needs a newer Agent", "version", v)
//
// Semantics for throttled calls:
//
//   - Calls are keyed by (scope, file, line, isError) via runtime.Caller, so
//     dynamic text in msg cannot blow up cardinality and distinct call sites
//     logging the same generic message do not collide. Shared logging helpers
//     should call logger.WithCallDepth(1) so both caller attribution and rate
//     limiting key on the helper's caller.
//   - The first sighting for a given (scope, call site) logs at Info (or Error).
//   - Subsequent sightings inside the window are demoted to V(1) (debug), so
//     they remain visible when debug logging is enabled.
//   - Once the window elapses, the next sighting logs at Info/Error again with
//     a best-effort "suppressed" count of skipped repeats from the prior window
//     (omitted if the entry was pruned at capacity before rolling over).
//   - When WithObjectScope is used, spec (Generation) or Datadog annotation
//     changes produce a new scope and re-emit immediately.
package loglimit

import (
	"context"
	"fmt"
	"hash/fnv"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

const (
	// DefaultWindow is the default sliding-window duration for rate-limited logs.
	DefaultWindow = 10 * time.Minute

	// DefaultMaxEntries bounds the number of tracked (scope, call site) entries in a Limiter.
	DefaultMaxEntries = 4096
)

type limitKey struct {
	scope   string
	file    string
	line    int
	isError bool
	msg     string // only used as fallback when runtime.Caller fails
}

type limitEntry struct {
	windowStart time.Time
	window      time.Duration
	suppressed  uint32
}

// Limiter tracks per-(scope, call site) sightings over a sliding time window with
// bounded memory. It is safe for concurrent use.
//
// A nil Limiter or one created with a non-positive window acts as a pass-through
// (every log is allowed immediately).
type Limiter struct {
	window     time.Duration
	maxEntries int
	now        func() time.Time

	mu             sync.Mutex
	entries        map[limitKey]*limitEntry
	earliestExpiry time.Time
}

// NewLimiter returns a Limiter with the given sliding window and entry cap.
// A non-positive window disables rate limiting; a non-positive maxEntries falls
// back to DefaultMaxEntries.
func NewLimiter(window time.Duration, maxEntries int) *Limiter {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	return &Limiter{
		window:     window,
		maxEntries: maxEntries,
		now:        time.Now,
		entries:    make(map[limitKey]*limitEntry),
	}
}

// allow records a sighting of (scope, file, line, isError) (falling back to
// (scope, isError, msg) if file is empty) and reports whether it should be
// suppressed, along with how many prior sightings were suppressed in the
// elapsed window when rolling over.
func (l *Limiter) allow(scope, file string, line int, isError bool, msg string, windowOverride time.Duration) (suppressed bool, priorSuppressed uint32) {
	if l == nil || l.window <= 0 {
		return false, 0
	}
	window := l.window
	if windowOverride > 0 {
		window = windowOverride
	}

	key := limitKey{scope: scope, file: file, line: line, isError: isError}
	if file == "" {
		key.msg = msg
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()

	if e, ok := l.entries[key]; ok {
		if now.Sub(e.windowStart) >= window {
			prior := e.suppressed
			e.windowStart = now
			e.window = window
			e.suppressed = 0
			l.recordExpiryLocked(now.Add(window))
			return false, prior
		}
		e.suppressed++
		if window > e.window {
			e.window = window
		}
		return true, 0
	}

	if len(l.entries) >= l.maxEntries {
		if !l.earliestExpiry.IsZero() && now.Before(l.earliestExpiry) {
			// No tracked entry can have expired yet; skip O(N) prune scan.
			return false, 0
		}
		l.pruneLocked(now)
		if len(l.entries) >= l.maxEntries {
			// Cap still full with active entries: pass through rather than grow unboundedly.
			return false, 0
		}
	}

	l.entries[key] = &limitEntry{
		windowStart: now,
		window:      window,
	}
	l.recordExpiryLocked(now.Add(window))
	return false, 0
}

func (l *Limiter) recordExpiryLocked(expiry time.Time) {
	if l.earliestExpiry.IsZero() || expiry.Before(l.earliestExpiry) {
		l.earliestExpiry = expiry
	}
}

func (l *Limiter) pruneLocked(now time.Time) {
	var earliest time.Time
	for k, e := range l.entries {
		w := e.window
		if w <= 0 {
			w = l.window
		}
		expiry := e.windowStart.Add(w)
		if !now.Before(expiry) {
			delete(l.entries, k)
			continue
		}
		if earliest.IsZero() || expiry.Before(earliest) {
			earliest = expiry
		}
	}
	l.earliestExpiry = earliest
}

// ScopeFromObject builds a rate-limiting scope key for a Kubernetes object.
// It incorporates the object's identity (UID, or namespace/name when UID is
// unset), its Generation, and a deterministic hash of its Datadog configuration
// annotations (v2alpha1.DatadogAnnotations plus bare datadoghq.com/* keys such
// as datadoghq.com/management-policy, excluding transient experiment and fleet
// signal annotations as well as unrelated third-party annotations) so that spec
// or configuration-annotation changes reset throttling immediately while
// steady-state reconciles reuse the same scope.
func ScopeFromObject(obj metav1.Object) string {
	if isNilObject(obj) {
		return ""
	}
	id := string(obj.GetUID())
	if id == "" {
		id = obj.GetNamespace() + "/" + obj.GetName()
	}
	return fmt.Sprintf("%s:%d:%016x", id, obj.GetGeneration(), hashAnnotations(relevantAnnotations(obj.GetAnnotations())))
}

func isNilObject(obj metav1.Object) bool {
	if obj == nil {
		return true
	}
	v := reflect.ValueOf(obj)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

func relevantAnnotations(all map[string]string) map[string]string {
	filtered := v2alpha1.DatadogAnnotations(all)
	for k, v := range all {
		if strings.HasPrefix(k, "datadoghq.com/") {
			if filtered == nil {
				filtered = make(map[string]string)
			}
			filtered[k] = v
		}
	}
	return filtered
}

func hashAnnotations(annotations map[string]string) uint64 {
	if len(annotations) == 0 {
		return 0
	}
	keys := make([]string, 0, len(annotations))
	for k := range annotations {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	h := fnv.New64a()
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(annotations[k]))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

// sinkWrapper is an optional structural interface implemented by outer
// logr.LogSink decorators (such as pkg/trace's spanSink) so loglimit can
// inspect and update an inner rateLimitingSink while preserving wrapper
// ordering and call depth.
type sinkWrapper interface {
	UnwrapSink() logr.LogSink
	RewrapSink(logr.LogSink) logr.LogSink
}

func updateRateLimitingSink(sink logr.LogSink, fn func(*rateLimitingSink) *rateLimitingSink) (logr.LogSink, bool) {
	if sink == nil {
		return nil, false
	}
	if s, ok := sink.(*rateLimitingSink); ok {
		return fn(s), true
	}
	if w, ok := sink.(sinkWrapper); ok {
		updated, found := updateRateLimitingSink(w.UnwrapSink(), fn)
		if !found {
			return sink, false
		}
		return w.RewrapSink(updated), true
	}
	return sink, false
}

func attachUnderWrappers(sink logr.LogSink, limiter *Limiter, scope string, wrapperDepth int) (logr.LogSink, bool) {
	if sink == nil {
		return nil, false
	}
	if w, ok := sink.(sinkWrapper); ok {
		inner, attached := attachUnderWrappers(w.UnwrapSink(), limiter, scope, wrapperDepth+1)
		if !attached {
			return nil, false
		}
		return w.RewrapSink(inner), true
	}
	// Account for the extra stack frame added by rateLimitingSink.Info/Error
	// between logr.Logger and the already-initialized inner sink.
	inner := sink
	if cd, ok := inner.(logr.CallDepthLogSink); ok {
		inner = cd.WithCallDepth(1)
	}
	return &rateLimitingSink{
		inner:     inner,
		limiter:   limiter,
		scope:     scope,
		callDepth: wrapperDepth,
	}, true
}

// Attach wraps base with a pass-through sink that carries limiter and scope.
// Normal log calls on the returned logger are unthrottled; call Throttle or
// ThrottleFor on it (or any child logger derived via WithValues/WithName) to
// opt a log call into rate limiting.
//
// If limiter is nil or base has no sink, Attach is a no-op and returns base
// unchanged. Attach should be applied to the base/request logger before any
// helper WithCallDepth adjustments. If base is wrapped by sinkWrapper
// decorators (such as pkg/trace's spanSink), the rateLimitingSink is inserted
// underneath them so outer wrappers remain outermost.
func Attach(base logr.Logger, limiter *Limiter, scope string) logr.Logger {
	if limiter == nil || base.GetSink() == nil {
		return base
	}
	// If base already carries a rateLimitingSink (directly or behind a
	// sinkWrapper), reuse its underlying sink so we never stack wrappers or
	// double-adjust call depth.
	if updated, ok := updateRateLimitingSink(base.GetSink(), func(existing *rateLimitingSink) *rateLimitingSink {
		return &rateLimitingSink{
			inner:     existing.inner,
			limiter:   limiter,
			scope:     scope,
			callDepth: existing.callDepth,
		}
	}); ok {
		return base.WithSink(updated)
	}
	if attached, ok := attachUnderWrappers(base.GetSink(), limiter, scope, 0); ok {
		return base.WithSink(attached)
	}
	return base
}

// Throttle returns a rate-limited view of logger using the attached Limiter's
// default window. If logger does not have a Limiter attached (e.g. in unit
// tests using a plain zapr or discard logger), logger is returned unchanged.
//
// Call Throttle inline at the log site rather than storing the returned logger
// on a struct or in a context, because derived loggers (WithValues/WithName)
// inherit the throttled flag. Calls are keyed by (scope, call site); shared
// logging helpers should call logger.WithCallDepth(1) so rate limiting keys on
// the helper's caller.
func Throttle(logger logr.Logger) logr.Logger {
	return ThrottleFor(logger, 0)
}

// ThrottleFor returns a rate-limited view of logger using window (or the
// attached Limiter's default window when window <= 0). If logger does not have
// a Limiter attached, logger is returned unchanged.
//
// Call ThrottleFor inline at the log site rather than storing the returned
// logger on a struct or in a context. Calls are keyed by (scope, call site);
// shared logging helpers should call logger.WithCallDepth(1).
func ThrottleFor(logger logr.Logger, window time.Duration) logr.Logger {
	updated, ok := updateRateLimitingSink(logger.GetSink(), func(s *rateLimitingSink) *rateLimitingSink {
		next := *s
		next.throttled = true
		next.windowOverride = window
		return &next
	})
	if !ok {
		return logger
	}
	return logger.WithSink(updated)
}

func withScope(logger logr.Logger, scope string) (logr.Logger, bool) {
	updated, ok := updateRateLimitingSink(logger.GetSink(), func(s *rateLimitingSink) *rateLimitingSink {
		next := *s
		next.scope = scope
		return &next
	})
	if !ok {
		return logger, false
	}
	return logger.WithSink(updated), true
}

// WithScope returns a copy of logger whose attached Limiter scope is updated to
// scope. If logger does not have a Limiter attached, logger is returned unchanged.
func WithScope(logger logr.Logger, scope string) logr.Logger {
	updated, _ := withScope(logger, scope)
	return updated
}

// WithObjectScope refines the rate-limiting scope on ctx's logger to
// ScopeFromObject(obj) so spec and Datadog annotation edits reset throttling
// immediately. If obj is nil or ctx's logger does not have a Limiter attached,
// ctx is returned unchanged.
func WithObjectScope(ctx context.Context, obj metav1.Object) context.Context {
	scope := ScopeFromObject(obj)
	if scope == "" {
		return ctx
	}
	if updated, ok := withScope(ctrl.LoggerFrom(ctx), scope); ok {
		return ctrl.LoggerInto(ctx, updated)
	}
	return ctx
}

type rateLimitingSink struct {
	inner          logr.LogSink
	limiter        *Limiter
	scope          string
	throttled      bool
	windowOverride time.Duration
	callDepth      int
}

var (
	_ logr.LogSink          = (*rateLimitingSink)(nil)
	_ logr.CallDepthLogSink = (*rateLimitingSink)(nil)
)

// Init is a no-op because inner was obtained from an already-initialized
// logr.Logger and its call depth was already adjusted in Attach.
func (s *rateLimitingSink) Init(logr.RuntimeInfo) {}

func (s *rateLimitingSink) Enabled(level int) bool {
	return s.inner.Enabled(level)
}

func (s *rateLimitingSink) Info(level int, msg string, keysAndValues ...any) {
	if !s.throttled || level != 0 {
		s.inner.Info(level, msg, keysAndValues...)
		return
	}

	// Skip rateLimitingSink.Info (0), logr.Logger.Info (1), plus any wrapper/helper callDepth.
	_, file, line, _ := runtime.Caller(max(2+s.callDepth, 2))
	suppressed, priorSuppressed := s.limiter.allow(s.scope, file, line, false, msg, s.windowOverride)
	if suppressed {
		if s.inner.Enabled(1) {
			s.inner.Info(1, msg, keysAndValues...)
		}
		return
	}

	if priorSuppressed > 0 {
		kvs := make([]any, 0, len(keysAndValues)+2)
		kvs = append(kvs, keysAndValues...)
		kvs = append(kvs, "suppressed", priorSuppressed)
		s.inner.Info(0, msg, kvs...)
		return
	}
	s.inner.Info(0, msg, keysAndValues...)
}

func (s *rateLimitingSink) Error(err error, msg string, keysAndValues ...any) {
	if !s.throttled {
		s.inner.Error(err, msg, keysAndValues...)
		return
	}

	// Skip rateLimitingSink.Error (0), logr.Logger.Error (1), plus any wrapper/helper callDepth.
	_, file, line, _ := runtime.Caller(max(2+s.callDepth, 2))
	suppressed, priorSuppressed := s.limiter.allow(s.scope, file, line, true, msg, s.windowOverride)
	if suppressed {
		if s.inner.Enabled(1) {
			kvs := make([]any, 0, len(keysAndValues)+2)
			kvs = append(kvs, keysAndValues...)
			if err != nil {
				kvs = append(kvs, "error", err)
			}
			s.inner.Info(1, msg, kvs...)
		}
		return
	}

	if priorSuppressed > 0 {
		kvs := make([]any, 0, len(keysAndValues)+2)
		kvs = append(kvs, keysAndValues...)
		kvs = append(kvs, "suppressed", priorSuppressed)
		s.inner.Error(err, msg, kvs...)
		return
	}
	s.inner.Error(err, msg, keysAndValues...)
}

func (s *rateLimitingSink) WithValues(keysAndValues ...any) logr.LogSink {
	next := *s
	next.inner = s.inner.WithValues(keysAndValues...)
	return &next
}

func (s *rateLimitingSink) WithName(name string) logr.LogSink {
	next := *s
	next.inner = s.inner.WithName(name)
	return &next
}

func (s *rateLimitingSink) WithCallDepth(depth int) logr.LogSink {
	next := *s
	next.callDepth += depth
	if cds, ok := s.inner.(logr.CallDepthLogSink); ok {
		next.inner = cds.WithCallDepth(depth)
	}
	return &next
}
