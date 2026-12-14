// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogmonitor

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	datadogV1 "github.com/DataDog/datadog-api-client-go/v2/api/datadogV1"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlhandler "sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/finalizer"
	controllerutils "github.com/DataDog/datadog-operator/internal/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/config"
	ctrutils "github.com/DataDog/datadog-operator/pkg/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/comparison"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/condition"
	pkgutils "github.com/DataDog/datadog-operator/pkg/controller/utils/datadog"
	"github.com/DataDog/datadog-operator/pkg/datadogclient"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

const (
	defaultRequeuePeriod           = 60 * time.Second
	defaultErrRequeuePeriod        = 5 * time.Second
	defaultForceSyncPeriod         = 60 * time.Minute
	maxTriggeredStateGroups        = 10
	DDMonitorForceSyncPeriodEnvVar = "DD_MONITOR_FORCE_SYNC_PERIOD"
)

var supportedMonitorTypes = map[string]bool{
	string(datadogV1.MONITORTYPE_METRIC_ALERT):          true,
	string(datadogV1.MONITORTYPE_QUERY_ALERT):           true,
	string(datadogV1.MONITORTYPE_SERVICE_CHECK):         true,
	string(datadogV1.MONITORTYPE_EVENT_ALERT):           true,
	string(datadogV1.MONITORTYPE_LOG_ALERT):             true,
	string(datadogV1.MONITORTYPE_PROCESS_ALERT):         true,
	string(datadogV1.MONITORTYPE_RUM_ALERT):             true,
	string(datadogV1.MONITORTYPE_TRACE_ANALYTICS_ALERT): true,
	string(datadogV1.MONITORTYPE_SLO_ALERT):             true,
	string(datadogV1.MONITORTYPE_EVENT_V2_ALERT):        true,
	string(datadogV1.MONITORTYPE_AUDIT_ALERT):           true,
	string(datadogV1.MONITORTYPE_ERROR_TRACKING_ALERT):  true,
}

const requiredTag = "generated:kubernetes"

// Reconciler reconciles a DatadogMonitor object
type Reconciler struct {
	client                 client.Client
	apiReader              client.Reader
	datadogClient          *datadogV1.MonitorsApi
	credsManager           *config.CredentialManager
	log                    logr.Logger
	scheme                 *runtime.Scheme
	recorder               record.EventRecorder
	operatorMetricsEnabled bool
	forwarders             pkgutils.MetricsForwardersManager
	requeuePeriod          time.Duration
	// statePollingDisabled is inverted so the zero value keeps polling on.
	statePollingDisabled bool
}

type ReconcilerOptions struct {
	// APIReader bypasses the informer cache for pre-create checks.
	APIReader     client.Reader
	RequeuePeriod time.Duration
}

// NewReconciler returns a new Reconciler object
func NewReconciler(client client.Client, credsManager *config.CredentialManager, scheme *runtime.Scheme, log logr.Logger, recorder record.EventRecorder, operatorMetricsEnabled bool, metricForwardersMgr pkgutils.MetricsForwardersManager, opts ...ReconcilerOptions) *Reconciler {
	options := ReconcilerOptions{}
	if len(opts) > 0 {
		options = opts[0]
	}

	if options.APIReader == nil {
		options.APIReader = client
	}

	return &Reconciler{
		client:                 client,
		apiReader:              options.APIReader,
		datadogClient:          datadogclient.InitMonitorClient(credsManager),
		credsManager:           credsManager,
		scheme:                 scheme,
		log:                    log,
		recorder:               recorder,
		operatorMetricsEnabled: operatorMetricsEnabled,
		forwarders:             metricForwardersMgr,
		requeuePeriod:          requeuePeriod(log, options.RequeuePeriod),
		statePollingDisabled:   !ctrutils.StatePollingEnabledFromEnv(log),
	}
}

func requeuePeriod(logger logr.Logger, configured time.Duration) time.Duration {
	if configured <= 0 {
		configured = defaultRequeuePeriod
	}
	logger.Info("Setting monitor requeue period", "duration", configured.String())
	return configured
}

// Reconcile is similar to reconciler.Reconcile interface, but taking a context
func (r *Reconciler) Reconcile(ctx context.Context, instance *datadoghqv1alpha1.DatadogMonitor) (reconcile.Result, error) {
	if datadoghqv1alpha1.IsOrphaned(instance) {
		// Before anything that needs credentials. No reconcile metrics either:
		// they would register a metrics forwarder for the resource again.
		return r.reconcileOrphaned(ctx, instance)
	}

	res, err := r.internalReconcile(ctx, instance)

	if r.operatorMetricsEnabled {
		r.forwarders.ProcessError(instance, err)
	}

	return res, err
}

// Reconcile loop for DatadogMonitor
func (r *Reconciler) internalReconcile(ctx context.Context, instance *datadoghqv1alpha1.DatadogMonitor) (reconcile.Result, error) {
	logger := ctrl.LoggerFrom(ctx)
	logger.Info("Reconciling DatadogMonitor")

	auth, credErr := r.credsManager.GetAuth()
	if credErr != nil {
		return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, fmt.Errorf("unable to get credentials: %w", credErr)
	}

	now := metav1.NewTime(time.Now())
	forceSyncPeriod := defaultForceSyncPeriod

	if userForceSyncPeriod, ok := os.LookupEnv(DDMonitorForceSyncPeriodEnvVar); ok {
		forceSyncPeriodInt, err := strconv.Atoi(userForceSyncPeriod)
		if err != nil {
			logger.Error(err, "Invalid value for monitor force sync period. Defaulting to 60 minutes.")
		} else if forceSyncPeriodInt < 1 {
			logger.Error(fmt.Errorf("force sync period must be at least 1 minute"), "Invalid value for monitor force sync period. Defaulting to 60 minutes.")
		} else {
			logger.V(1).Info("Setting monitor force sync period", "minutes", forceSyncPeriodInt)
			forceSyncPeriod = time.Duration(forceSyncPeriodInt) * time.Minute
		}
	}

	var result ctrl.Result
	var err error

	newStatus := instance.Status.DeepCopy()

	final := finalizer.NewFinalizer(logger, r.client, r.deleteResource(logger, auth), r.requeuePeriod, defaultErrRequeuePeriod)
	if result, err = final.HandleFinalizer(ctx, instance, fmt.Sprint(instance.Status.ID), datadogMonitorFinalizer); ctrutils.ShouldReturn(result, err) {
		return result, err
	}

	removeMonitorCondition(newStatus, datadoghqv1alpha1.DatadogMonitorConditionTypeOrphaned)

	// Validate the DatadogMonitor spec
	if err = datadoghqv1alpha1.IsValidDatadogMonitor(&instance.Spec); err != nil {
		logger.Error(err, "invalid DatadogMonitor spec")

		return r.updateStatusIfNeeded(logger, instance, now, newStatus, err, result)
	}

	instanceSpecHash, err := comparison.GenerateMD5ForSpec(&instance.Spec)
	if err != nil {
		logger.Error(err, "error generating hash")

		return r.updateStatusIfNeeded(logger, instance, now, newStatus, err, result)
	}

	statusSpecHash := instance.Status.CurrentHash

	shouldCreate := false
	shouldUpdate := false
	shouldRefreshState := false
	var read controllerutils.MonitorRead

	// Decide which remote work is due. Lifecycle and specification work takes
	// precedence over the eventual-consistency state poll.
	if instance.Status.ID == 0 {
		shouldCreate = true
	} else {
		if instanceSpecHash != statusSpecHash {
			// Custom resource manifest has changed; verify the monitor still
			// exists before updating. If it was deleted out-of-band (e.g. from
			// the Datadog UI), fall back to create so the CR can self-heal
			// instead of looping on 404.
			logger.V(1).Info("DatadogMonitor manifest has changed")
			// A Not Modified response also proves that the monitor exists.
			_, err = r.get(auth, instance, newStatus, newStatus.Etag)
			if err != nil {
				logger.Error(err, "error getting monitor", "Monitor ID", instance.Status.ID)
				if strings.Contains(err.Error(), ctrutils.NotFoundString) {
					shouldCreate = true
				} else {
					result.RequeueAfter = defaultErrRequeuePeriod
				}
			} else {
				shouldUpdate = true
			}
		} else if instance.Status.MonitorLastForceSyncTime == nil || (forceSyncPeriod-now.Sub(instance.Status.MonitorLastForceSyncTime.Time)) <= 0 {
			// A force sync periodically reapplies the desired monitor definition
			// to correct out-of-band changes. Check that the remote monitor still
			// exists first so an out-of-band deletion takes the create path.
			read, err = r.get(auth, instance, newStatus, newStatus.Etag)
			if !read.NotModified && err == nil && !r.statePollingDisabled {
				// Record the state of the read too, so that a state poll that gets
				// Not Modified for the ETag recorded below keeps a current state.
				updateMonitorState(read, now, newStatus)
			}
			if err != nil {
				logger.Error(err, "error getting monitor", "Monitor ID", instance.Status.ID)
				if strings.Contains(err.Error(), ctrutils.NotFoundString) {
					shouldCreate = true
				} else {
					result.RequeueAfter = defaultErrRequeuePeriod
				}
			} else if recordETag(logger, read, newStatus) {
				// Nobody edited the monitor since our last write, so reapplying the
				// definition would be a no-op.
				logger.V(1).Info("Monitor unchanged since the last update; skipping force-sync update", "Monitor ID", instance.Status.ID, "notModified", read.NotModified)
				newStatus.MonitorStateSyncStatus = datadoghqv1alpha1.MonitorStateSyncStatusOK
				newStatus.MonitorLastForceSyncTime = &now
			} else {
				shouldUpdate = true
			}
		} else if instance.Status.MonitorStateLastUpdateTime == nil || (r.requeuePeriod-now.Sub(instance.Status.MonitorStateLastUpdateTime.Time)) <= 0 {
			// Refresh state only when no lifecycle or specification operation is
			// due and the configured polling period has elapsed.
			shouldRefreshState = true
		}
	}

	// State polling can be disabled with DD_STATE_POLLING_ENABLED.
	// Lifecycle and force-sync work above still run; only the refresh is skipped.
	if r.statePollingDisabled {
		shouldRefreshState = false
		setStatePollingDisabled(now, newStatus)
	} else {
		removeMonitorCondition(newStatus, datadoghqv1alpha1.DatadogMonitorConditionTypeStateSynced)
		// Clear the sentinel in case lifecycle work defers the first refresh.
		if newStatus.MonitorState == datadoghqv1alpha1.DatadogMonitorStatePollingDisabled {
			newStatus.MonitorState = ""
			newStatus.MonitorStateLastTransitionTime = &now
		}
	}

	if shouldRefreshState {
		// State polling is eventual-consistency work, so its scheduled follow-up
		// stays behind lifecycle and specification changes in the work queue.
		result.Priority = ptr.To(ctrlhandler.LowPriority)
		// Without a polled state, for example after a create or while polling was
		// disabled, a Not Modified response would leave the state unknown.
		etag := newStatus.Etag
		if newStatus.MonitorState == "" {
			etag = ""
		}
		read, err = r.get(auth, instance, newStatus, etag)
		if err != nil {
			logger.Error(err, "error getting monitor", "Monitor ID", instance.Status.ID)
			if strings.Contains(err.Error(), ctrutils.NotFoundString) {
				shouldCreate = true
				// A missing remote monitor promotes this reconciliation from state
				// polling to lifecycle work, which must return at normal priority.
				result.Priority = nil
			}
		} else {
			recordETag(logger, read, newStatus)
			updateMonitorState(read, now, newStatus)
		}
	}

	// Create and update actions
	if shouldCreate {
		// Bypass the cache before creating. Keep recreation after a remote 404
		// when the persisted ID still matches the one we observed.
		latest := &datadoghqv1alpha1.DatadogMonitor{}
		if getErr := r.apiReader.Get(ctx, client.ObjectKeyFromObject(instance), latest); getErr != nil {
			return ctrl.Result{}, client.IgnoreNotFound(getErr)
		}
		// A stale cache may not have the orphan annotation yet.
		if latest.UID != instance.UID || !latest.DeletionTimestamp.IsZero() || (latest.Status.ID != 0 && latest.Status.ID != instance.Status.ID) || datadoghqv1alpha1.IsOrphaned(latest) {
			logger.Info("Skipping create because DatadogMonitor changed; requeuing")
			return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, nil
		}
		if isSupportedMonitorType(instance.Spec.Type) {
			logger.V(1).Info("Creating monitor in Datadog")
			// Make sure required tags are present
			if !apiutils.BoolValue(instance.Spec.ControllerOptions.DisableRequiredTags) {
				var tagsUpdated bool
				tagsUpdated, err = r.checkRequiredTags(logger, instance)
				if err != nil {
					result.RequeueAfter = defaultErrRequeuePeriod
					return r.updateStatusIfNeeded(logger, instance, now, newStatus, err, result)
				} else if tagsUpdated {
					return r.updateStatusIfNeeded(logger, instance, now, newStatus, err, result)
				}
			}
			if err = r.create(auth, logger, instance, newStatus, now, instanceSpecHash); err != nil {
				logger.Error(err, "error creating monitor")
				// Permanent errors won't succeed on retry; back off to forceSyncPeriod.
				if ctrutils.IsPermanentAPIError(err) {
					result.RequeueAfter = forceSyncPeriod
				} else {
					result.RequeueAfter = defaultErrRequeuePeriod
				}
			}
		} else {
			// Unsupported type needs a spec change; don't schedule a retry.
			err = fmt.Errorf("monitor type %v not supported", instance.Spec.Type)
			logger.Error(err, "error creating monitor")
			return r.updateStatusIfNeeded(logger, instance, now, newStatus, err, result)
		}
	} else if shouldUpdate {
		logger.V(1).Info("Updating monitor in Datadog")
		// Make sure required tags are present
		if !apiutils.BoolValue(instance.Spec.ControllerOptions.DisableRequiredTags) {
			var tagsUpdated bool
			tagsUpdated, err = r.checkRequiredTags(logger, instance)
			if err != nil {
				result.RequeueAfter = defaultErrRequeuePeriod
				return r.updateStatusIfNeeded(logger, instance, now, newStatus, err, result)
			} else if tagsUpdated {
				return r.updateStatusIfNeeded(logger, instance, now, newStatus, err, result)
			}
		}
		if err = r.update(auth, logger, instance, newStatus, now, instanceSpecHash); err != nil {
			logger.Error(err, "error updating monitor", "Monitor ID", instance.Status.ID)
			// Permanent errors won't succeed on retry; back off to forceSyncPeriod.
			if ctrutils.IsPermanentAPIError(err) {
				result.RequeueAfter = forceSyncPeriod
			} else {
				result.RequeueAfter = defaultErrRequeuePeriod
			}
			// If the monitor was deleted between our existence check and this
			// update (TOCTOU), clear status.ID so the next reconcile takes the
			// create path and recreates the monitor.
			if strings.Contains(err.Error(), ctrutils.NotFoundString) {
				newStatus.ID = 0
				result.RequeueAfter = defaultErrRequeuePeriod
			}
		}
	}

	// Delayed polling and force-sync requeues are controller-scheduled maintenance,
	// not new informer events. Successful work is assigned low priority here;
	// state polling is assigned low priority before its API call above. Informer
	// events, including the initial list at startup, retain the controller-runtime
	// default priority and can overtake this background work. Preserve a delay
	// already set by an error path so lifecycle failures keep their short retry.
	if result.RequeueAfter == 0 {
		statePollingPeriod := r.requeuePeriod
		if r.statePollingDisabled {
			// Only force sync is scheduled, so wake up at its deadline.
			statePollingPeriod = forceSyncPeriod
		}
		result.RequeueAfter = nextRequeueAfter(newStatus, now, statePollingPeriod, forceSyncPeriod)
		if err == nil {
			result.Priority = ptr.To(ctrlhandler.LowPriority)
		}
	}

	// Update the status
	return r.updateStatusIfNeeded(logger, instance, now, newStatus, err, result)
}

func nextRequeueAfter(status *datadoghqv1alpha1.DatadogMonitorStatus, now metav1.Time, statePollingPeriod, forceSyncPeriod time.Duration) time.Duration {
	// State polling and force sync are independent schedules. Use the earlier
	// deadline so a long polling period cannot postpone reapplying the desired
	// monitor definition. Creation time anchors the first force-sync deadline.
	next := statePollingPeriod
	if status.ID == 0 {
		return next
	}

	lastForceSync := status.MonitorLastForceSyncTime
	if lastForceSync == nil {
		lastForceSync = status.Created
	}
	if lastForceSync == nil {
		if forceSyncPeriod > 0 && forceSyncPeriod < next {
			return forceSyncPeriod
		}
		return next
	}

	untilForceSync := forceSyncPeriod - now.Sub(lastForceSync.Time)
	if untilForceSync > 0 && untilForceSync < next {
		return untilForceSync
	}
	return next
}

func (r *Reconciler) create(auth context.Context, logger logr.Logger, datadogMonitor *datadoghqv1alpha1.DatadogMonitor, status *datadoghqv1alpha1.DatadogMonitorStatus, now metav1.Time, instanceSpecHash string) error {
	// Validate monitor in Datadog
	if err := validateMonitor(auth, logger, r.datadogClient, datadogMonitor); err != nil {
		return err
	}

	// Create monitor in Datadog
	m, err := createMonitor(auth, logger, r.datadogClient, datadogMonitor)
	if err != nil {
		return err
	}
	event := buildEventInfo(datadogMonitor.Name, datadogMonitor.Namespace, pkgutils.CreationEvent)
	r.recordEvent(datadogMonitor, event)

	// As this is a new monitor, add static information to status
	status.ID = int(m.GetId())
	creator := m.GetCreator()
	status.Creator = creator.GetEmail()
	createdTime := metav1.NewTime(m.GetCreated())
	status.Created = &createdTime
	status.Primary = true
	status.MonitorStateSyncStatus = ""
	status.CurrentHash = instanceSpecHash
	status.RemoteDefinitionHash = remoteDefinitionHash(logger, m)
	// Write responses carry no ETag; the next read records one.
	status.Etag = ""

	// Set Created Condition
	condition.UpdateDatadogMonitorConditions(status, now, datadoghqv1alpha1.DatadogMonitorConditionTypeCreated, corev1.ConditionTrue, "DatadogMonitor Created")
	logger.Info("Created a new DatadogMonitor", "Monitor ID", m.GetId())

	return nil
}

func (r *Reconciler) update(auth context.Context, logger logr.Logger, datadogMonitor *datadoghqv1alpha1.DatadogMonitor, status *datadoghqv1alpha1.DatadogMonitorStatus, now metav1.Time, instanceSpecHash string) error {
	// Until an update succeeds, the remote monitor may not match the spec, so
	// force syncs must not be skipped.
	status.RemoteDefinitionHash = ""
	status.Etag = ""

	// Validate monitor in Datadog
	if err := validateMonitor(auth, logger, r.datadogClient, datadogMonitor); err != nil {
		status.MonitorStateSyncStatus = datadoghqv1alpha1.MonitorStateSyncStatusValidateError
		return err
	}

	// Update monitor in Datadog
	m, err := updateMonitor(auth, logger, r.datadogClient, datadogMonitor)
	if err != nil {
		status.MonitorStateSyncStatus = datadoghqv1alpha1.MonitorStateSyncStatusUpdateError
		return err
	}
	status.RemoteDefinitionHash = remoteDefinitionHash(logger, m)

	event := buildEventInfo(datadogMonitor.Name, datadogMonitor.Namespace, pkgutils.UpdateEvent)
	r.recordEvent(datadogMonitor, event)

	// Set Updated Condition
	condition.UpdateDatadogMonitorConditions(status, now, datadoghqv1alpha1.DatadogMonitorConditionTypeUpdated, corev1.ConditionTrue, "DatadogMonitor Updated")
	status.MonitorStateSyncStatus = datadoghqv1alpha1.MonitorStateSyncStatusOK
	status.MonitorLastForceSyncTime = &now
	status.CurrentHash = instanceSpecHash
	logger.V(1).Info("Updated DatadogMonitor", "Monitor ID", datadogMonitor.Status.ID)

	return nil
}

// get reads the monitor, sending etag in If-None-Match when it is not empty.
func (r *Reconciler) get(auth context.Context, datadogMonitor *datadoghqv1alpha1.DatadogMonitor, status *datadoghqv1alpha1.DatadogMonitorStatus, etag string) (controllerutils.MonitorRead, error) {
	// Get monitor from Datadog and update resource status if needed
	read, err := getMonitor(auth, r.datadogClient, datadogMonitor.Status.ID, etag)
	if err != nil {
		status.MonitorStateSyncStatus = datadoghqv1alpha1.MonitorStateSyncStatusGetError
		return read, err
	}
	return read, nil
}

// recordETag keeps the ETag of a monitor read only while the definition it
// returned has the hash recorded after our last write, so that a Not Modified
// response proves that nobody has edited the monitor since. It reports whether
// the definition has that hash. A Not Modified read leaves the ETag unchanged.
func recordETag(logger logr.Logger, read controllerutils.MonitorRead, status *datadoghqv1alpha1.DatadogMonitorStatus) bool {
	if read.NotModified {
		// The stored hash vouches for the definition only if this release
		// computes hashes the same way.
		return controllerutils.HasCurrentMonitorHashScheme(status.RemoteDefinitionHash)
	}
	hash := remoteDefinitionHash(logger, read.Monitor)
	unchanged := hash != "" && hash == status.RemoteDefinitionHash
	status.Etag = ""
	if unchanged {
		status.Etag = read.ETag
	}
	return unchanged
}

// remoteDefinitionHash returns the definition hash of a monitor returned by the
// API, or "" if it cannot be computed, which keeps force syncs updating.
func remoteDefinitionHash(logger logr.Logger, m datadogV1.Monitor) string {
	hash, err := controllerutils.MonitorDefinitionHash(m)
	if err != nil {
		logger.Error(err, "unable to hash the monitor definition", "Monitor ID", m.GetId())
		return ""
	}
	return hash
}

func updateMonitorState(read controllerutils.MonitorRead, now metav1.Time, status *datadoghqv1alpha1.DatadogMonitorStatus) {
	// A Not Modified read returns no monitor, and the state has not changed.
	if !read.NotModified {
		convertStateToStatus(read.Monitor, status, now)
	}
	status.MonitorStateLastUpdateTime = &now
	status.MonitorStateSyncStatus = datadoghqv1alpha1.MonitorStateSyncStatusOK
}

// setStatePollingDisabled replaces polled state with a sentinel so consumers
// expecting a Datadog state notice that polling is off.
func setStatePollingDisabled(now metav1.Time, status *datadoghqv1alpha1.DatadogMonitorStatus) {
	if status.MonitorState != datadoghqv1alpha1.DatadogMonitorStatePollingDisabled {
		status.MonitorStateLastTransitionTime = &now
	}
	status.MonitorState = datadoghqv1alpha1.DatadogMonitorStatePollingDisabled
	status.MonitorStateLastUpdateTime = nil
	status.TriggeredState = nil
	status.DowntimeStatus = datadoghqv1alpha1.DatadogMonitorDowntimeStatus{}

	t := datadoghqv1alpha1.DatadogMonitorConditionTypeStateSynced
	msg := fmt.Sprintf("Monitor state polling is disabled by %s", ctrutils.StatePollingEnabledEnvVar)
	for i := range status.Conditions {
		if status.Conditions[i].Type == t {
			condition.SetDatadogMonitorCondition(&status.Conditions[i], now, corev1.ConditionFalse, msg)
			status.Conditions[i].Reason = ctrutils.StatePollingDisabledState
			return
		}
	}
	status.Conditions = append(status.Conditions, condition.NewDatadogMonitorCondition(t, corev1.ConditionFalse, now, ctrutils.StatePollingDisabledState, msg))
}

// reconcileOrphaned handles a DatadogMonitor with the orphan management
// policy. It makes no Datadog API call and needs no credentials. Unlike
// updateStatusIfNeeded, it leaves the Error and Active conditions as they were.
// Removing the annotation triggers a reconcile, so there is no need to requeue.
func (r *Reconciler) reconcileOrphaned(ctx context.Context, instance *datadoghqv1alpha1.DatadogMonitor) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx)
	final := finalizer.NewOrphanFinalizer(logger, r.client, r.requeuePeriod, defaultErrRequeuePeriod, r.recorder, r.unregisterForwarder)
	if result, err := final.HandleFinalizer(ctx, instance, fmt.Sprint(instance.Status.ID), datadogMonitorFinalizer); ctrutils.ShouldReturn(result, err) {
		return result, err
	}
	logger.V(1).Info("DatadogMonitor has the orphan management policy; skipping reconciliation")

	status := instance.Status.DeepCopy()
	condition.UpdateDatadogMonitorConditions(status, metav1.NewTime(time.Now()), datadoghqv1alpha1.DatadogMonitorConditionTypeOrphaned, corev1.ConditionTrue, condition.OrphanedMessage)
	for i := range status.Conditions {
		if status.Conditions[i].Type == datadoghqv1alpha1.DatadogMonitorConditionTypeOrphaned {
			status.Conditions[i].Reason = condition.OrphanedReason
		}
	}
	if apiequality.Semantic.DeepEqual(&instance.Status, status) {
		return ctrl.Result{}, nil
	}
	instance.Status = *status
	if err := r.client.Status().Update(ctx, instance); err != nil {
		if apierrors.IsConflict(err) {
			logger.Error(err, "unable to update DatadogMonitor status due to update conflict")
			return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, nil
		}
		logger.Error(err, "unable to update DatadogMonitor status")
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func removeMonitorCondition(status *datadoghqv1alpha1.DatadogMonitorStatus, t datadoghqv1alpha1.DatadogMonitorConditionType) {
	status.Conditions = slices.DeleteFunc(status.Conditions, func(c datadoghqv1alpha1.DatadogMonitorCondition) bool { return c.Type == t })
}

func (r *Reconciler) updateStatusIfNeeded(logger logr.Logger, datadogMonitor *datadoghqv1alpha1.DatadogMonitor, now metav1.Time, status *datadoghqv1alpha1.DatadogMonitorStatus, currentErr error, result ctrl.Result) (ctrl.Result, error) {
	// Update Error and Active conditions
	condition.SetErrorActiveConditions(status, now, currentErr)

	if !apiequality.Semantic.DeepEqual(&datadogMonitor.Status, status) {
		originalID := datadogMonitor.Status.ID
		desiredStatus := status.DeepCopy()
		datadogMonitor.Status = *desiredStatus.DeepCopy()
		err := r.client.Status().Update(context.TODO(), datadogMonitor)
		if apierrors.IsConflict(err) {
			// The Datadog API operation may already have succeeded, so preserve
			// the resulting status (most importantly the remote resource ID) and
			// retry only the Kubernetes status write against the latest object.
			key := client.ObjectKeyFromObject(datadogMonitor)
			err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
				latest := &datadoghqv1alpha1.DatadogMonitor{}
				if getErr := r.client.Get(context.TODO(), key, latest); getErr != nil {
					return getErr
				}

				// A stale reconcile may have failed to create a resource whose ID
				// has since been persisted. Keep the entire newer status rather
				// than replacing it with that stale error. Still allow an intentional
				// reset of the ID this reconcile observed (e.g. after a remote 404).
				preserveLatestID := desiredStatus.ID == 0 && latest.Status.ID != 0 && latest.Status.ID != originalID
				if preserveLatestID || apiequality.Semantic.DeepEqual(&latest.Status, desiredStatus) {
					datadogMonitor.ResourceVersion = latest.ResourceVersion
					datadogMonitor.Status = latest.Status
					return nil
				}

				latest.Status = *desiredStatus.DeepCopy()
				if updateErr := r.client.Status().Update(context.TODO(), latest); updateErr != nil {
					return updateErr
				}

				datadogMonitor.ResourceVersion = latest.ResourceVersion
				datadogMonitor.Status = latest.Status
				return nil
			})
		}
		if err != nil {
			if apierrors.IsConflict(err) {
				logger.Error(err, "unable to update DatadogMonitor status due to update conflict")
				return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, nil
			}
			logger.Error(err, "unable to update DatadogMonitor status")

			return ctrl.Result{}, err
		}
		// A status write usually emits an informer event, but the API server may
		// consider the update a no-op even when Semantic.DeepEqual reported a
		// difference. Ensure another reconciliation is scheduled in that case.
		// Preserve any delay and priority selected above: in particular, lifecycle
		// errors must retain their short retry and background work must remain low
		// priority. Default to the state-polling period only when no schedule exists.
		if result.RequeueAfter == 0 {
			result.RequeueAfter = r.requeuePeriod
		}
		return result, nil
	}

	return result, nil
}

func (r *Reconciler) checkRequiredTags(logger logr.Logger, datadogMonitor *datadoghqv1alpha1.DatadogMonitor) (bool, error) {
	tagsToAdd := []string{}
	var found bool
	tags := datadogMonitor.Spec.Tags
	for _, rT := range getRequiredTags() {
		found = slices.Contains(tags, rT)
		if !found {
			tagsToAdd = append(tagsToAdd, rT)
		}
	}

	if len(tagsToAdd) > 0 {
		tags = append(tags, tagsToAdd...)
		datadogMonitor.Spec.Tags = tags
		err := r.client.Update(context.TODO(), datadogMonitor)
		if err != nil {
			logger.Error(err, "failed to update DatadogMonitor with required tags")

			return false, err
		}
		logger.Info("Added required tags", "Monitor ID", datadogMonitor.Status.ID)

		return true, nil
	}

	return false, nil
}

func getRequiredTags() []string {
	return []string{requiredTag}
}

// convertStateToStatus updates status.MonitorState, status.TriggeredState, and status.DowntimeStatus according to the current state of the monitor
func convertStateToStatus(monitor datadogV1.Monitor, newStatus *datadoghqv1alpha1.DatadogMonitorStatus, now metav1.Time) {
	// If monitor group is in Alert, Warn or No Data, then add its info to the TriggeredState
	triggeredStates := []datadoghqv1alpha1.DatadogMonitorTriggeredState{}
	monitorState, exists := monitor.GetStateOk()
	if exists {
		monitorGroups, exists := monitorState.GetGroupsOk()
		if exists {
			var groupStatus datadogV1.MonitorOverallStates
			for group, monitorStateGroup := range *monitorGroups {
				groupStatus = monitorStateGroup.GetStatus()
				if isTriggered(string(groupStatus)) {
					triggeredStates = append(triggeredStates, datadoghqv1alpha1.DatadogMonitorTriggeredState{
						MonitorGroup:       group,
						State:              datadoghqv1alpha1.DatadogMonitorState(groupStatus),
						LastTransitionTime: metav1.Unix(utils.GetMax(monitorStateGroup.GetLastTriggeredTs(), monitorStateGroup.GetLastNodataTs()), 0),
					})
				}
			}
		}
	}
	sort.SliceStable(triggeredStates, func(i, j int) bool { return triggeredStates[i].MonitorGroup < triggeredStates[j].MonitorGroup })
	if len(triggeredStates) > maxTriggeredStateGroups {
		// Cap the size of Status.TrigggeredState
		triggeredStates = triggeredStates[0:maxTriggeredStateGroups]
	}
	newStatus.TriggeredState = triggeredStates

	oldMonitorState := newStatus.MonitorState
	newStatus.MonitorState = datadoghqv1alpha1.DatadogMonitorState(monitor.GetOverallState())
	// An accurate LastTransitionTime requires looping through four timestamps in every MonitorGroup, so using an approximation based on sync time
	if newStatus.MonitorState != oldMonitorState {
		newStatus.MonitorStateLastTransitionTime = &now
	}
	// TODO Updating this requires having the API client also return any matching downtime objects
	newStatus.DowntimeStatus = datadoghqv1alpha1.DatadogMonitorDowntimeStatus{}
}

func isSupportedMonitorType(monitorType datadoghqv1alpha1.DatadogMonitorType) bool {
	return supportedMonitorTypes[string(monitorType)]
}

func isTriggered(groupStatus string) bool {
	return groupStatus == string(datadoghqv1alpha1.DatadogMonitorStateAlert) || groupStatus == string(datadoghqv1alpha1.DatadogMonitorStateWarn) || groupStatus == string(datadoghqv1alpha1.DatadogMonitorStateNoData)
}
