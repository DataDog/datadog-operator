// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package controller

import (
	"strings"

	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/loglimit"
)

// reconcileLogConstructor names both controller-runtime and reconciler logs and
// identifies the reconciled resource once, using flat namespace/name fields.
// Controller metadata is retained for consumers using a different log encoder.
// Controller-runtime adds reconcileID to the returned per-request logger.
//
// Each controller also gets a per-request rate-limiting sink (pass-through by
// default) keyed by namespace/name so downstream callers can opt noisy
// advisories into throttling with loglimit.Throttle(logger). Reconcilers can
// call loglimit.WithObjectScope(ctx, obj) once the object is fetched to include
// Generation and annotations in the scope key.
func reconcileLogConstructor(base logr.Logger, kind string) func(*reconcile.Request) logr.Logger {
	limiter := loglimit.NewLimiter(loglimit.DefaultWindow, loglimit.DefaultMaxEntries)
	logger := base.WithName("controllers").WithName(kind).WithValues(
		"controller", strings.ToLower(kind),
		"controllerGroup", v1alpha1.GroupVersion.Group,
		"controllerKind", kind,
	)
	return func(req *reconcile.Request) logr.Logger {
		if req == nil {
			return logger
		}
		reqLogger := logger.WithValues("namespace", req.Namespace, "name", req.Name)
		return loglimit.Attach(reqLogger, limiter, req.Namespace+"/"+req.Name)
	}
}
