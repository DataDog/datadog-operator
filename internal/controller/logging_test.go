// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package controller

import (
	"context"
	"testing"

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
	loglimit.Throttle(loggerA1).Info("feature advisory")
	loglimit.Throttle(loggerA2).Info("feature advisory")
	loglimit.Throttle(loggerB1).Info("feature advisory")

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
	ctx := loglimit.WithObjectScope(ctrl.LoggerInto(context.Background(), ctor(reqA)), obj)
	loglimit.Throttle(ctrl.LoggerFrom(ctx)).Info("scoped advisory")
	loglimit.Throttle(ctrl.LoggerFrom(ctx)).Info("scoped advisory")
	assert.Equal(t, 1, logs.FilterMessage("scoped advisory").Len())

	obj.Generation = 2
	ctx = loglimit.WithObjectScope(ctrl.LoggerInto(context.Background(), ctor(reqA)), obj)
	loglimit.Throttle(ctrl.LoggerFrom(ctx)).Info("scoped advisory")
	assert.Equal(t, 2, logs.FilterMessage("scoped advisory").Len())
}
