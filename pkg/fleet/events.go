// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"os"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

// envFleetManagementEventsEnabled gates emission of fleet-daemon-source
// Kubernetes events. Read inline at each emission site so toggling the env
// var on a running operator pod takes effect immediately without restart.
const envFleetManagementEventsEnabled = "DD_FLEET_MANAGEMENT_EVENTS_ENABLED"

// fleetManagementEventsEnabled returns true when the env var is set to "true".
// Any other value (including unset) is off.
func fleetManagementEventsEnabled() bool {
	return os.Getenv(envFleetManagementEventsEnabled) == "true"
}

// Event reasons emitted by the daemon. Stable identifiers users can grep
// for in `kubectl get events --field-selector reason=...`.
const (
	eventReasonRemoteTaskReceived          = "RemoteTaskReceived"
	eventReasonRemoteTaskRejected          = "RemoteTaskRejected"
	eventReasonRemoteTaskCompleted         = "RemoteTaskCompleted"
	eventReasonManagedInstallationRejected = "ManagedAgentInstallationRejected"
	eventReasonManagedInstallationComplete = "ManagedAgentInstallationCompleted"
)

// recordDDAEventf records a Kubernetes event on a DDA the caller has
// already fetched. Use this when the caller is reading from a source
// other than the informer cache (e.g. apiReader during startup
// rehydrate, where the cache is not yet synced).
//
// Best-effort: no-op when the env var is unset, the recorder is nil
// (unit tests that construct Daemon directly), or the dda is nil.
func (d *Daemon) recordDDAEventf(_ context.Context, dda *v2alpha1.DatadogAgent, eventType, reason, format string, args ...any) {
	if !fleetManagementEventsEnabled() || d.recorder == nil || dda == nil {
		return
	}
	d.recorder.Eventf(dda, eventType, reason, format, args...)
}

// emitDDAEventf looks up the DDA in the informer cache and records a
// Kubernetes event on it. Use this in code paths where the cache is
// already synced (the steady-state reconcile and worker callbacks).
// At startup (before cache sync) prefer recordDDAEventf with a DDA
// fetched via apiReader.
//
// Best-effort — if the env var is unset, the recorder is nil, the
// client is nil, or the DDA is not yet in cache, the call is a no-op
// and does not propagate errors. Returning an error from event
// emission would be worse than missing an observability signal.
func (d *Daemon) emitDDAEventf(ctx context.Context, nsn types.NamespacedName, eventType, reason, format string, args ...any) {
	if !fleetManagementEventsEnabled() || d.recorder == nil || d.client == nil {
		return
	}
	dda := &v2alpha1.DatadogAgent{}
	if err := d.client.Get(ctx, nsn, dda); err != nil {
		ctrl.LoggerFrom(ctx).V(1).Info("event emit: DDA lookup failed, skipping",
			"namespace", nsn.Namespace, "name", nsn.Name, "reason", reason, "error", err.Error())
		return
	}
	d.recordDDAEventf(ctx, dda, eventType, reason, format, args...)
}

// emitTaskReceivedEvent records the incoming-edge event when the daemon
// receives a Fleet task. Fires at handleTask entry, before processing —
// the only event that does not follow a successful commit.
func (d *Daemon) emitTaskReceivedEvent(ctx context.Context, req remoteAPIRequest) {
	d.emitDDAEventf(ctx, req.Params.NamespacedName,
		corev1.EventTypeNormal, eventReasonRemoteTaskReceived,
		"Received task %q (%s)", req.ID, req.Method)
}

// emitTaskRejectedEvent records that handleTask refused a task.
func (d *Daemon) emitTaskRejectedEvent(ctx context.Context, nsn types.NamespacedName, req remoteAPIRequest, reason string) {
	d.emitDDAEventf(ctx, nsn,
		corev1.EventTypeWarning, eventReasonRemoteTaskRejected,
		"Rejected task %q (%s): %s", req.ID, req.Method, reason)
}

func (d *Daemon) emitManagedAgentInstallationRejectedEvent(ctx context.Context, command managedAgentInstallationCommand, reason string) {
	d.emitDDAEventf(ctx, d.managedAgentInstallationTarget(),
		corev1.EventTypeWarning, eventReasonManagedInstallationRejected,
		"Rejected managed Agent installation operation %q (%s): %s", command.Intent.OperationID, command.Intent.DesiredState, reason)
}

func (d *Daemon) emitManagedAgentInstallationCompletedEvent(ctx context.Context, command managedAgentInstallationCommand) {
	d.emitDDAEventf(ctx, d.managedAgentInstallationTarget(),
		corev1.EventTypeNormal, eventReasonManagedInstallationComplete,
		"Managed Agent installation operation %q (%s) completed", command.Intent.OperationID, command.Intent.DesiredState)
}

// emitTaskCompletedEvent records that the daemon reported DONE for a
// Fleet task to RC. Fires after setTaskState(DONE) commits.
func (d *Daemon) emitTaskCompletedEvent(ctx context.Context, req remoteAPIRequest) {
	d.emitDDAEventf(ctx, req.Params.NamespacedName,
		corev1.EventTypeNormal, eventReasonRemoteTaskCompleted,
		"Task %q (%s) reported to Fleet Automation as DONE", req.ID, req.Method)
}
