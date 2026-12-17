// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package controller

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/DataDog/dd-trace-go/v2/ddtrace/ext"
	"github.com/DataDog/dd-trace-go/v2/ddtrace/mocktracer"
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
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/DataDog/datadog-operator/pkg/controller/utils/loglimit"
	"github.com/DataDog/datadog-operator/pkg/trace"
)

func TestReconcileLogConstructor_RateLimiting(t *testing.T) {
	core, logs := observer.New(zapcore.InfoLevel)
	base := zapr.NewLogger(zap.New(core))
	ctor := reconcileLogConstructor(base, agentInternalControllerName)

	reqA := &reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "datadog", Name: "dda-a"}}
	reqB := &reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "datadog", Name: "dda-b"}}

	// Simulate controller-runtime adding reconcileID to the request logger.
	loggerA1 := ctor(reqA).WithValues("reconcileID", "rec-1")
	loggerA2 := ctor(reqA).WithValues("reconcileID", "rec-2")
	loggerB1 := ctor(reqB).WithValues("reconcileID", "rec-3")

	// Normal Info logs stay unthrottled on every reconcile.
	loggerA1.Info("Reconciling DatadogAgentInternal")
	loggerA2.Info("Reconciling DatadogAgentInternal")
	assert.Equal(t, 2, logs.FilterMessage("Reconciling DatadogAgentInternal").Len())

	// Opt-in throttled logs suppress repeats for the same object while keeping
	// full context fields, and do not suppress other objects.
	emitAdvisory := func(l logr.Logger) {
		loglimit.Throttle(l).Info("feature advisory")
	}
	emitAdvisory(loggerA1)
	emitAdvisory(loggerA2)
	emitAdvisory(loggerB1)

	advisories := logs.FilterMessage("feature advisory").All()
	require.Len(t, advisories, 2)
	assert.Equal(t, "controllers.DatadogAgentInternal", advisories[0].LoggerName)
	assert.Equal(t, "datadog", advisories[0].ContextMap()["namespace"])
	assert.Equal(t, "dda-a", advisories[0].ContextMap()["name"])
	assert.Equal(t, "rec-1", advisories[0].ContextMap()["reconcileID"])
	assert.Equal(t, "dda-b", advisories[1].ContextMap()["name"])
	assert.Equal(t, "rec-3", advisories[1].ContextMap()["reconcileID"])

	// Refining scope via WithObjectScope resets throttling when Generation changes.
	obj := &metav1.ObjectMeta{
		UID:        types.UID("uid-a"),
		Namespace:  "datadog",
		Name:       "dda-a",
		Generation: 1,
	}
	emitScoped := func() {
		ctx := loglimit.WithObjectScope(ctrl.LoggerInto(context.Background(), ctor(reqA)), obj)
		loglimit.Throttle(ctrl.LoggerFrom(ctx)).Info("scoped advisory")
	}
	emitScoped()
	emitScoped()
	assert.Equal(t, 1, logs.FilterMessage("scoped advisory").Len())

	obj.Generation = 2
	emitScoped()
	assert.Equal(t, 2, logs.FilterMessage("scoped advisory").Len())
}

func TestReconcileLogConstructor_RateLimitingWithTracing(t *testing.T) {
	mt := mocktracer.Start()
	trace.SetEnabled(true)
	t.Cleanup(func() {
		trace.SetEnabled(false)
		mt.Stop()
	})

	core, logs := observer.New(zapcore.InfoLevel)
	base := zapr.NewLogger(zap.New(core, zap.AddCaller()))
	ctor := reconcileLogConstructor(base, agentInternalControllerName)

	req := &reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "datadog", Name: "dda-traced"}}
	obj := &metav1.ObjectMeta{
		UID:        types.UID("uid-traced"),
		Namespace:  "datadog",
		Name:       "dda-traced",
		Generation: 1,
	}

	var expectedFile string
	var expectedLine int
	runReconcile := func(reconcileID string) {
		ctx := ctrl.LoggerInto(context.Background(), ctor(req).WithValues("reconcileID", reconcileID))
		rootSpan, ctx := trace.StartReconcileSpan(ctx, "DatadogAgentInternal", "datadogagentinternal.reconcile", obj)
		defer trace.FinishSpan(rootSpan, nil)

		ctx = loglimit.WithObjectScope(ctx, obj)
		childSpan, ctx := trace.StartSpan(ctx)
		defer trace.FinishSpan(childSpan, nil)

		var ok bool
		_, expectedFile, expectedLine, ok = runtime.Caller(0)
		require.True(t, ok)
		loglimit.Throttle(ctrl.LoggerFrom(ctx)).Info("traced advisory") // expectedLine + 2
		// Second distinct call site with identical message verifies caller resolves past spanSink.Info.
		loglimit.Throttle(ctrl.LoggerFrom(ctx)).Info("traced advisory")
		loglimit.Throttle(ctrl.LoggerFrom(ctx)).Error(errors.New("boom"), "traced error")
	}

	runReconcile("rec-1")
	runReconcile("rec-2")

	entries := logs.FilterMessage("traced advisory").All()
	require.Len(t, entries, 2, "each distinct call site emits once and suppresses repeats even when pkg/trace spanSink is active")
	assert.Equal(t, expectedFile, entries[0].Caller.File)
	assert.Equal(t, expectedLine+2, entries[0].Caller.Line)
	assert.Equal(t, expectedLine+4, entries[1].Caller.Line)

	errEntries := logs.FilterMessage("traced error").All()
	require.Len(t, errEntries, 1)
	assert.Equal(t, expectedFile, errEntries[0].Caller.File)
	assert.Equal(t, expectedLine+5, errEntries[0].Caller.Line)

	// Verify trace/span IDs are present exactly once (no duplicate spanSink stacking).
	var traceIDCount, spanIDCount int
	for _, f := range entries[0].Context {
		switch f.Key {
		case ext.LogKeyTraceID:
			traceIDCount++
		case ext.LogKeySpanID:
			spanIDCount++
		}
	}
	assert.Equal(t, 1, traceIDCount)
	assert.Equal(t, 1, spanIDCount)
	assert.Equal(t, "rec-1", entries[0].ContextMap()["reconcileID"])

	// Generation bump resets throttling immediately even with tracing enabled.
	obj.Generation = 2
	runReconcile("rec-3")
	assert.Equal(t, 4, logs.FilterMessage("traced advisory").Len())
	assert.Equal(t, 2, logs.FilterMessage("traced error").Len())
}

func TestAttachAfterStartReconcileSpan_KeepsSpanSinkOutermost(t *testing.T) {
	mt := mocktracer.Start()
	trace.SetEnabled(true)
	t.Cleanup(func() {
		trace.SetEnabled(false)
		mt.Stop()
	})

	core, logs := observer.New(zapcore.InfoLevel)
	base := zapr.NewLogger(zap.New(core, zap.AddCaller()))
	lim := loglimit.NewLimiter(10*time.Minute, 0)
	obj := &metav1.ObjectMeta{UID: types.UID("uid-late"), Namespace: "datadog", Name: "dda-late", Generation: 1}

	var expectedFile string
	var expectedLine int
	run := func() {
		ctx := ctrl.LoggerInto(context.Background(), base)
		rootSpan, ctx := trace.StartReconcileSpan(ctx, "DatadogAgent", "datadogagent.reconcile", obj)
		defer trace.FinishSpan(rootSpan, nil)

		// Attach loglimit AFTER StartReconcileSpan (no pre-existing rateLimitingSink).
		ctx = ctrl.LoggerInto(ctx, loglimit.Attach(ctrl.LoggerFrom(ctx), lim, loglimit.ScopeFromObject(obj)))

		// Child span must still replace spanSink rather than stacking a second one.
		childSpan, ctx := trace.StartSpan(ctx)
		defer trace.FinishSpan(childSpan, nil)

		var ok bool
		_, expectedFile, expectedLine, ok = runtime.Caller(0)
		require.True(t, ok)
		loglimit.Throttle(ctrl.LoggerFrom(ctx)).Info("late attach advisory") // expectedLine + 2
	}

	run()
	run()

	entries := logs.FilterMessage("late attach advisory").All()
	require.Len(t, entries, 1)
	assert.Equal(t, expectedFile, entries[0].Caller.File)
	assert.Equal(t, expectedLine+2, entries[0].Caller.Line)

	var traceIDCount, spanIDCount int
	for _, f := range entries[0].Context {
		switch f.Key {
		case ext.LogKeyTraceID:
			traceIDCount++
		case ext.LogKeySpanID:
			spanIDCount++
		}
	}
	assert.Equal(t, 1, traceIDCount)
	assert.Equal(t, 1, spanIDCount)
}
