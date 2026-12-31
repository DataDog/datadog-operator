package datadoggenericresource

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlhandler "sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/finalizer"
	"github.com/DataDog/datadog-operator/internal/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/config"
	ctrutils "github.com/DataDog/datadog-operator/pkg/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/condition"
	"github.com/DataDog/datadog-operator/pkg/datadogclient"
	"github.com/DataDog/datadog-operator/pkg/secrets/resolver"
)

const (
	defaultRequeuePeriod                   = 60 * time.Second
	defaultErrRequeuePeriod                = 5 * time.Second
	defaultForceSyncPeriod                 = 60 * time.Minute
	maxSecretRetryPeriod                   = 15 * time.Minute
	datadogGenericResourceKind             = "DatadogGenericResource"
	ddGenericResourceForceSyncPeriodEnvVar = "DD_GENERIC_RESOURCE_FORCE_SYNC_PERIOD"
)

var (
	errCreateSkipped = errors.New("resource changed before create")
	errPreCreateRead = errors.New("checking DatadogGenericResource before create")
)

type Reconciler struct {
	client          client.Client
	apiReader       client.Reader
	legacyOwners    *legacyOwnerIndex
	credsManager    *config.CredentialManager
	handlers        map[v1alpha1.SupportedResourcesType]ResourceHandler
	requeuePeriod   time.Duration
	forceSyncPeriod time.Duration
	// statePollingDisabled is inverted so the zero value keeps polling on.
	statePollingDisabled bool
	scheme               *runtime.Scheme
	log                  logr.Logger
	recorder             record.EventRecorder
	secretResolver       SecretResolver

	// secretFailures holds resources whose last secret resolution failed, for
	// the retry backoff. It's in memory, so a restart or a leader change starts
	// the backoff over, and an entry for a resource deleted without a reconcile
	// (its finalizer removed by hand) stays until then.
	secretFailuresMu sync.Mutex
	secretFailures   map[types.UID]secretFailure
}

// secretFailure is when a spec generation started failing secret resolution.
type secretFailure struct {
	generation int64
	since      time.Time
}

type ReconcilerOptions struct {
	// APIReader bypasses the informer cache for pre-create checks.
	APIReader     client.Reader
	RequeuePeriod time.Duration
	// SecretResolver resolves jsonSpec secret references; nil disables it.
	SecretResolver SecretResolver
}

func NewReconciler(client client.Client, credsManager *config.CredentialManager, scheme *runtime.Scheme, log logr.Logger, recorder record.EventRecorder, opts ...ReconcilerOptions) *Reconciler {
	options := ReconcilerOptions{}
	if len(opts) > 0 {
		options = opts[0]
	}

	if options.APIReader == nil {
		options.APIReader = client
	}

	return &Reconciler{
		client:          client,
		apiReader:       options.APIReader,
		legacyOwners:    newLegacyOwnerIndex(options.APIReader),
		credsManager:    credsManager,
		handlers:        buildHandlers(datadogclient.InitGenericClients(credsManager)),
		requeuePeriod:   requeuePeriod(log, options.RequeuePeriod),
		forceSyncPeriod: forceSyncPeriodFromEnv(log),
		// Shared with DatadogMonitor so one setting gates both controllers.
		statePollingDisabled: !ctrutils.StatePollingEnabledFromEnv(log),
		scheme:               scheme,
		log:                  log,
		recorder:             recorder,
		secretResolver:       options.SecretResolver,
	}
}

func requeuePeriod(logger logr.Logger, configured time.Duration) time.Duration {
	if configured <= 0 {
		configured = defaultRequeuePeriod
	}
	logger.Info("Setting generic resource requeue period", "duration", configured.String())
	return configured
}

func forceSyncPeriodFromEnv(logger logr.Logger) time.Duration {
	forceSyncPeriod := defaultForceSyncPeriod

	if userForceSyncPeriod, ok := os.LookupEnv(ddGenericResourceForceSyncPeriodEnvVar); ok {
		forceSyncPeriodInt, err := strconv.Atoi(userForceSyncPeriod)
		if err != nil {
			logger.Error(err, "Invalid value for generic resource force sync period. Defaulting to 60 minutes.")
		} else if forceSyncPeriodInt < 1 {
			logger.Error(fmt.Errorf("force sync period must be at least 1 minute"), "Invalid value for generic resource force sync period. Defaulting to 60 minutes.")
		} else {
			forceSyncPeriod = time.Duration(forceSyncPeriodInt) * time.Minute
		}
	}

	logger.Info("Setting generic resource force sync period", "minutes", int(forceSyncPeriod.Minutes()))
	return forceSyncPeriod
}

func (r *Reconciler) getHandler(resourceType v1alpha1.SupportedResourcesType) ResourceHandler {
	h, ok := r.handlers[resourceType]
	if !ok {
		panic(unsupportedInstanceType(resourceType))
	}
	return h
}

func (r *Reconciler) Reconcile(ctx context.Context, instance *v1alpha1.DatadogGenericResource) (reconcile.Result, error) {
	logger := ctrl.LoggerFrom(ctx)
	logger.Info("Reconciling DatadogGenericResource")

	now := metav1.NewTime(time.Now())

	// Before anything that needs credentials or a handler for spec.type.
	if v1alpha1.IsOrphaned(instance) {
		return r.reconcileOrphaned(ctx, instance, now)
	}

	auth, credErr := r.credsManager.GetAuth()
	if credErr != nil {
		return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, fmt.Errorf("unable to get credentials: %w", credErr)
	}

	var result ctrl.Result
	var err error

	handler := r.getHandler(instance.Spec.Type)

	if !instance.DeletionTimestamp.IsZero() {
		r.forgetSecretFailure(instance.UID)
	}
	final := finalizer.NewFinalizer(logger, r.client, r.deleteResource(logger, auth, handler), r.requeuePeriod, defaultErrRequeuePeriod)
	if result, err = final.HandleFinalizer(ctx, instance, instance.Status.Id, datadogGenericResourceFinalizer); ctrutils.ShouldReturn(result, err) {
		return result, err
	}

	status := instance.Status.DeepCopy()
	condition.RemoveStatusCondition(&status.Conditions, condition.DatadogConditionTypeOrphaned)

	if !checkSpecID(instance, status, now) {
		// Only a spec change, which triggers a reconcile, can fix this.
		return r.updateStatusIfNeeded(ctx, instance, status, ctrl.Result{RequeueAfter: r.forceSyncPeriod})
	}

	statusSpecHash := instance.Status.CurrentHash
	instanceSpecHash, err := specHash(&instance.Spec)

	if err != nil {
		logger.Error(err, "error generating hash")
		updateErrStatus(status, now, v1alpha1.DatadogSyncStatusUpdateError, "GeneratingGenericResourceSpecHash", err)
		return r.updateStatusIfNeeded(ctx, instance, status, result)
	}

	shouldAdopt := false
	shouldCreate := false
	shouldUpdate := false
	shouldRefreshStatus := false

	if instance.Status.Id == "" {
		if instance.Spec.ID != "" {
			shouldAdopt = true
		} else {
			shouldCreate = true
		}
	} else {
		if instanceSpecHash != statusSpecHash {
			logger.Info("DatadogGenericResource manifest has changed")
			shouldUpdate = true
		} else if instance.Status.LastForceSyncTime == nil || ((r.forceSyncPeriod - now.Sub(instance.Status.LastForceSyncTime.Time)) <= 0) {
			// Periodically force a sync with the API to ensure parity
			// Make sure it exists before trying any updates. If it doesn't, set shouldCreate
			var read remoteRead
			if hasher, ok := handler.(remoteDefinitionHasher); ok {
				read, err = hasher.readRemoteDefinition(auth, instance)
			} else {
				err = handler.getResource(auth, instance)
			}
			if err == nil && read.State != nil && !r.statePollingDisabled {
				// Record the state of the read too, so that a state poll that gets
				// Not Modified for the ETag recorded below keeps a current state.
				applyResourceState(*read.State, status, now)
				condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeStateSynced, metav1.ConditionTrue, "Synced", "State refreshed from Datadog")
			}
			if err != nil {
				notFound := isResourceNotFound(err)
				if resolver.HasReferences(instance.Spec.JsonSpec) {
					err = hideDecodeErrorBody(err)
				}
				logger.Error(err, "error getting custom resource", "custom resource Id", instance.Status.Id, "resource type", instance.Spec.Type)
				updateErrStatus(status, now, v1alpha1.DatadogSyncStatusGetError, "GettingCustomResource", err)
				if notFound {
					if instance.Spec.ID != "" {
						// Never replace an adopted resource: the user decides
						// whether to restore it or to drop spec.id.
						setAdoptedResourceNotFound(status, now, instance, err)
						result.RequeueAfter = r.forceSyncPeriod
					} else {
						shouldCreate = true
					}
				}
				// Do not advance LastForceSyncTime here: leaving it stale lets the next
				// reconcile retry the force sync instead of waiting out a full forceSyncPeriod.
				// create()/update() advance it themselves once the sync actually succeeds.
			} else if recordETag(read, status) {
				// Nobody edited the resource since our last write, so reapplying the
				// spec would be a no-op.
				logger.V(1).Info("Remote resource unchanged since the last update; skipping force-sync update", "custom resource Id", instance.Status.Id, "resource type", instance.Spec.Type, "notModified", read.NotModified)
				condition.RemoveStatusCondition(&status.Conditions, condition.DatadogConditionTypeError)
				status.SyncStatus = v1alpha1.DatadogSyncStatusOK
				status.LastForceSyncTime = &now
				r.forgetSecretFailure(instance.UID)
			} else {
				shouldUpdate = true
			}
		} else if instance.Status.StateLastUpdateTime == nil || ((r.requeuePeriod - now.Sub(instance.Status.StateLastUpdateTime.Time)) <= 0) {
			// Idle tick: refresh Datadog-side state for resource types that expose it.
			// No-op for resource types without live state.
			shouldRefreshStatus = true
		}
	}

	// State polling can be disabled with DD_STATE_POLLING_ENABLED.
	// Lifecycle and force-sync work above still run; only the refresh is skipped.
	refresher, hasLiveState := handler.(liveStateRefresher)
	if r.statePollingDisabled {
		shouldRefreshStatus = false
		if hasLiveState {
			setStatePollingDisabled(status, now)
		}
	} else {
		// Polling was re-enabled; clear the sentinel in case lifecycle work defers the first refresh.
		if c := meta.FindStatusCondition(status.Conditions, string(condition.DatadogConditionTypeStateSynced)); c != nil && c.Reason == ctrutils.StatePollingDisabledState {
			condition.RemoveStatusCondition(&status.Conditions, condition.DatadogConditionTypeStateSynced)
		}
		if status.State == ctrutils.StatePollingDisabledState {
			status.State = ""
			status.StateLastTransitionTime = &now
		}
	}

	adopted := false
	if shouldAdopt || shouldCreate || shouldUpdate {
		var secretRetryIn time.Duration

		if shouldAdopt {
			err = r.adopt(ctx, auth, handler, instance, status, now)
			if err == nil {
				adopted = true
				// Write jsonSpec to the adopted resource right away.
				result.Requeue = true
			}
		} else {
			// Resolve once, before the hash is recorded, so a failed resolution is retried.
			var sent payload
			sent, err = r.resolveSecrets(instance)
			if err != nil {
				// The cause may include backend output, so it goes to logs only, not status.
				logArgs := []any{"generic resource Id", instance.Status.Id}
				if errors.Is(err, resolver.ErrUnresolved) {
					secretRetryIn = r.secretRetryDelay(instance, now.Time)
					logArgs = append(logArgs, "retryIn", secretRetryIn.Round(time.Second).String())
				}
				if cause := resolver.Cause(err); cause != nil {
					logArgs = append(logArgs, "cause", cause.Error())
				}
				logger.Error(err, "error resolving secret references", logArgs...)
				syncStatus := v1alpha1.DatadogSyncStatusUpdateError
				if shouldCreate {
					syncStatus = v1alpha1.DatadogSyncStatusCreateError
				}
				updateErrStatus(status, now, syncStatus, "ResolvingSecretReferences", err)
			} else {
				r.forgetSecretFailure(instance.UID)
				if shouldCreate {
					err = r.create(ctx, auth, handler, instance, sent, status, now, instanceSpecHash)
				} else {
					err = r.update(ctx, auth, handler, instance, sent, status, now, instanceSpecHash)
				}
			}
		}

		if errors.Is(err, errCreateSkipped) {
			return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, nil
		}
		if errors.Is(err, errPreCreateRead) {
			// Surface infrastructure failures without writing status from a stale CR.
			return ctrl.Result{}, err
		}

		if err != nil {
			// Permanent errors won't succeed on retry; back off to forceSyncPeriod.
			// Secret resolution backs off to limit backend calls.
			if retryAfter, ok := errors.AsType[*retryAfterError](err); ok {
				result.RequeueAfter = retryAfter.after
			} else if errors.Is(err, resolver.ErrUnresolved) {
				result.RequeueAfter = secretRetryIn
			} else if ctrutils.IsPermanentAPIError(err) {
				result.RequeueAfter = r.forceSyncPeriod
			} else {
				result.RequeueAfter = defaultErrRequeuePeriod
			}
		}
	} else if shouldRefreshStatus {
		result.Priority = ptr.To(ctrlhandler.LowPriority)
		if hasLiveState {
			read, refreshErr := refresher.refreshState(auth, instance)
			if refreshErr != nil {
				if resolver.HasReferences(instance.Spec.JsonSpec) {
					refreshErr = hideDecodeErrorBody(refreshErr)
				}
				logger.V(1).Info("state refresh failed", "err", refreshErr, "custom resource Id", instance.Status.Id, "resource type", instance.Spec.Type)
				// Preserve last-known state and surface the failure via the StateSynced condition.
				// Do not fail reconcile.
				condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeStateSynced, metav1.ConditionFalse, "GetError", refreshErr.Error())
			} else {
				recordETag(read, status)
				if read.NotModified {
					// The state has not changed since the read that returned the ETag.
					status.StateLastUpdateTime = &now
				} else if read.State != nil {
					applyResourceState(*read.State, status, now)
				}
				if read.NotModified || read.State != nil {
					condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeStateSynced, metav1.ConditionTrue, "Synced", "State refreshed from Datadog")
				}
			}
		}
	}

	// If reconcile was successful and uneventful, requeue with the configured period.
	// Requeue is needed here to distinguish an immediate requeue requested by the finalizer.
	if !result.Requeue && result.RequeueAfter == 0 {
		result.RequeueAfter = r.requeuePeriod
		if r.statePollingDisabled {
			result.RequeueAfter = r.untilForceSync(status, now)
		}
	}

	result, err = r.updateStatusIfNeeded(ctx, instance, status, result)
	if adopted && err == nil && result.Requeue && result.RequeueAfter == 0 {
		r.recordAdopted(ctx, instance)
	}
	return result, err
}

// reconcileOrphaned handles a resource with the orphan management policy. It
// makes no Datadog API call and needs no credentials. Removing the annotation
// triggers a reconcile, so there is no need to requeue.
func (r *Reconciler) reconcileOrphaned(ctx context.Context, instance *v1alpha1.DatadogGenericResource, now metav1.Time) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx)
	// Leaving the orphan policy later starts the backoff over.
	r.forgetSecretFailure(instance.UID)
	final := finalizer.NewOrphanFinalizer(logger, r.client, r.requeuePeriod, defaultErrRequeuePeriod, r.recorder, nil)
	if result, err := final.HandleFinalizer(ctx, instance, instance.Status.Id, datadogGenericResourceFinalizer); ctrutils.ShouldReturn(result, err) {
		return result, err
	}
	logger.V(1).Info("DatadogGenericResource has the orphan management policy; skipping reconciliation")
	status := instance.Status.DeepCopy()
	condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeOrphaned, metav1.ConditionTrue, condition.OrphanedReason, condition.OrphanedMessage)
	if apiequality.Semantic.DeepEqual(&instance.Status, status) {
		return ctrl.Result{}, nil
	}
	instance.Status = *status
	if err := r.client.Status().Update(ctx, instance); err != nil {
		if apierrors.IsConflict(err) {
			logger.Error(err, "unable to update DatadogGenericResource status due to update conflict")
			return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, nil
		}
		logger.Error(err, "unable to update DatadogGenericResource status")
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *Reconciler) update(ctx context.Context, auth context.Context, handler ResourceHandler, instance *v1alpha1.DatadogGenericResource, sent payload, status *v1alpha1.DatadogGenericResourceStatus, now metav1.Time, hash string) error {
	logger := ctrl.LoggerFrom(ctx)
	// Update hash to reflect the spec we're attempting to sync (whether it succeeds or fails)
	status.CurrentHash = hash
	// Until an update succeeds, the remote resource may not match the spec, so
	// force syncs must not be skipped.
	status.RemoteDefinitionHash = ""
	status.Etag = ""

	var remoteHash string
	var err error
	if hasher, ok := handler.(remoteDefinitionHasher); ok {
		remoteHash, err = hasher.updateResourceWithHash(auth, sent.instance)
	} else {
		err = handler.updateResource(auth, sent.instance)
	}
	if isResourceNotFound(err) {
		if instance.Spec.ID != "" {
			err = hideSecrets(err, sent.secretValues)
			// Never replace an adopted resource: the user decides whether to
			// restore it or to drop spec.id.
			logger.Error(err, "adopted generic resource missing in Datadog during update; not recreating it", "generic resource Id", instance.Status.Id)
			setAdoptedResourceNotFound(status, now, instance, err)
			return &retryAfterError{err: err, after: r.forceSyncPeriod}
		}
		// If the remote resource was deleted out-of-band after we stored its ID,
		// treat an update-time 404 as drift from the Kubernetes source of truth
		// and recreate it immediately instead of waiting for the next force sync.
		logger.Info("generic resource missing in Datadog during update; recreating", "generic resource Id", instance.Status.Id)
		return r.create(ctx, auth, handler, instance, sent, status, now, hash)
	}
	err = hideSecrets(err, sent.secretValues)
	if err != nil {
		logger.Error(err, "error updating generic resource", "generic resource Id", instance.Status.Id)
		updateErrStatus(status, now, v1alpha1.DatadogSyncStatusUpdateError, "UpdatingGenericResource", err)
		return err
	}

	event := buildEventInfo(instance.Name, instance.Namespace, utils.UpdateEvent)
	r.recordEvent(instance, event)

	// Set condition and status
	condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeUpdated, metav1.ConditionTrue, "UpdatingGenericResource", "DatadogGenericResource Update")
	// Clear error condition on successful update
	condition.RemoveStatusCondition(&status.Conditions, condition.DatadogConditionTypeError)
	status.SyncStatus = v1alpha1.DatadogSyncStatusOK
	status.LastForceSyncTime = &now
	status.RemoteDefinitionHash = remoteDefinitionHash(instance, remoteHash)

	logger.Info("Updated DatadogGenericResource", "Generic Resource Id", instance.Status.Id)
	return nil
}

func (r *Reconciler) create(ctx context.Context, auth context.Context, handler ResourceHandler, instance *v1alpha1.DatadogGenericResource, sent payload, status *v1alpha1.DatadogGenericResourceStatus, now metav1.Time, hash string) error {
	logger := ctrl.LoggerFrom(ctx)
	// Check the API server immediately before creating, including recreation after
	// a remote 404. A different persisted ID means this reconcile is stale.
	latest := &v1alpha1.DatadogGenericResource{}
	if err := r.apiReader.Get(ctx, client.ObjectKeyFromObject(instance), latest); err != nil {
		if apierrors.IsNotFound(err) {
			return errCreateSkipped
		}
		return fmt.Errorf("%w: %w", errPreCreateRead, err)
	}
	// A stale cache may not have the orphan annotation or spec.id yet.
	if latest.UID != instance.UID || !latest.DeletionTimestamp.IsZero() || (latest.Status.Id != "" && latest.Status.Id != instance.Status.Id) || v1alpha1.IsOrphaned(latest) || latest.Spec.ID != "" {
		logger.Info("Skipping create because DatadogGenericResource changed; requeuing")
		return errCreateSkipped
	}
	logger.V(1).Info("Generic resource Id is not set; creating resource in Datadog")

	result, err := handler.createResource(auth, sent.instance)
	err = hideSecrets(err, sent.secretValues)
	if err != nil {
		logger.Error(err, "error creating resource", "type", instance.Spec.Type)
		updateErrStatus(status, now, v1alpha1.DatadogSyncStatusCreateError, "CreatingCustomResource", err)
		return err
	}
	createdTime := result.CreatedTime
	if createdTime == nil {
		createdTime = &now
	}
	status.Id = result.ID
	status.Created = createdTime
	status.LastForceSyncTime = createdTime
	status.Creator = result.Creator
	status.SyncStatus = v1alpha1.DatadogSyncStatusOK
	status.CurrentHash = hash
	status.RemoteDefinitionHash = remoteDefinitionHash(instance, result.RemoteDefinitionHash)
	// Write responses carry no ETag; the next read records one.
	status.Etag = ""

	event := buildEventInfo(instance.Name, instance.Namespace, utils.CreationEvent)
	r.recordEvent(instance, event)

	// Set condition and status
	condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeCreated, metav1.ConditionTrue, "CreatingGenericResource", "DatadogGenericResource Created")
	// Clear error condition on successful creation
	condition.RemoveStatusCondition(&status.Conditions, condition.DatadogConditionTypeError)
	logger.Info("created a new DatadogGenericResource", "generic resource Id", status.Id)

	return nil
}

func updateErrStatus(status *v1alpha1.DatadogGenericResourceStatus, now metav1.Time, syncStatus v1alpha1.DatadogSyncStatus, reason string, err error) {
	condition.UpdateFailureStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeError, reason, err)
	status.SyncStatus = syncStatus
}

// secretRetryDelay records a secret resolution failure and returns the delay
// before the next attempt. It waits as long as the current spec generation has
// been failing, so the delay roughly doubles from the requeue period up to
// maxSecretRetryPeriod. A spec change starts over.
func (r *Reconciler) secretRetryDelay(instance *v1alpha1.DatadogGenericResource, now time.Time) time.Duration {
	r.secretFailuresMu.Lock()
	defer r.secretFailuresMu.Unlock()
	f, ok := r.secretFailures[instance.UID]
	if !ok || f.generation != instance.Generation {
		f = secretFailure{generation: instance.Generation, since: now}
		if r.secretFailures == nil {
			r.secretFailures = map[types.UID]secretFailure{}
		}
		r.secretFailures[instance.UID] = f
	}
	return max(r.requeuePeriod, min(now.Sub(f.since), maxSecretRetryPeriod))
}

// forgetSecretFailure resets the backoff once secrets resolve, the remote
// resource needs no update, or the resource is deleted or orphaned.
func (r *Reconciler) forgetSecretFailure(uid types.UID) {
	r.secretFailuresMu.Lock()
	defer r.secretFailuresMu.Unlock()
	delete(r.secretFailures, uid)
}

// untilForceSync returns the delay to the next force sync. An overdue force
// sync (its last attempt failed) is retried at the requeue period, as before.
func (r *Reconciler) untilForceSync(status *v1alpha1.DatadogGenericResourceStatus, now metav1.Time) time.Duration {
	last := status.LastForceSyncTime
	if last == nil {
		last = status.Created
	}
	if last == nil {
		return r.forceSyncPeriod
	}
	if d := r.forceSyncPeriod - now.Sub(last.Time); d > 0 {
		// Cap it in case the remote creation time is ahead of the local clock.
		return min(d, r.forceSyncPeriod)
	}
	return r.requeuePeriod
}

// setStatePollingDisabled replaces polled state with a sentinel so consumers
// expecting a Datadog state notice that polling is off.
func setStatePollingDisabled(status *v1alpha1.DatadogGenericResourceStatus, now metav1.Time) {
	applyResourceState(ctrutils.StatePollingDisabledState, status, now)
	status.StateLastUpdateTime = nil
	msg := fmt.Sprintf("State polling is disabled by %s", ctrutils.StatePollingEnabledEnvVar)
	condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeStateSynced, metav1.ConditionFalse, ctrutils.StatePollingDisabledState, msg)
}

// recordETag keeps the ETag of a read only while the definition it returned has
// the hash recorded after our last write, so that a Not Modified response proves
// that nobody has edited the resource since. It reports whether the definition
// has that hash. A Not Modified read leaves the ETag unchanged.
func recordETag(read remoteRead, status *v1alpha1.DatadogGenericResourceStatus) bool {
	if read.NotModified {
		// The stored hash vouches for the definition only if this release
		// computes hashes the same way.
		return utils.HasCurrentMonitorHashScheme(status.RemoteDefinitionHash)
	}
	unchanged := read.Hash != "" && read.Hash == status.RemoteDefinitionHash
	status.Etag = ""
	if unchanged {
		status.Etag = read.ETag
	}
	return unchanged
}

// applyResourceState merges a refreshed Datadog-side state into the CR status,
// bumping StateLastTransitionTime only when the state value actually changes,
// and always advancing StateLastUpdateTime to now.
func applyResourceState(state string, status *v1alpha1.DatadogGenericResourceStatus, now metav1.Time) {
	oldState := status.State
	status.State = state
	if status.State != oldState {
		status.StateLastTransitionTime = &now
	}
	status.StateLastUpdateTime = &now
}

func (r *Reconciler) updateStatusIfNeeded(ctx context.Context, instance *v1alpha1.DatadogGenericResource, status *v1alpha1.DatadogGenericResourceStatus, result ctrl.Result) (ctrl.Result, error) {
	if !apiequality.Semantic.DeepEqual(&instance.Status, status) {
		original := instance.DeepCopy()
		originalID := original.Status.Id
		desiredStatus := status.DeepCopy()
		instance.Status = *desiredStatus.DeepCopy()
		err := r.client.Status().Update(ctx, instance)
		if apierrors.IsConflict(err) {
			// The Datadog API operation may already have succeeded, so preserve
			// the resulting status (most importantly the remote resource ID) and
			// retry only the Kubernetes status write against the latest object.
			adopting := originalID == "" && original.Spec.ID != ""
			staleAdoption := false
			reader := r.apiReader
			if reader == nil {
				reader = r.client
			}
			key := client.ObjectKeyFromObject(instance)
			err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
				latest := &v1alpha1.DatadogGenericResource{}
				if getErr := reader.Get(ctx, key, latest); getErr != nil {
					return getErr
				}

				// Unlike create(), adoption only reads Datadog, so a stale
				// adoption must not persist the old ID (or error) after the
				// target changed. Discard it and let the next reconcile run.
				if adopting && adoptionTargetChanged(original, latest) {
					staleAdoption = true
					instance.ResourceVersion = latest.ResourceVersion
					instance.Status = latest.Status
					return nil
				}

				// A stale reconcile may have failed to create a resource whose ID
				// has since been persisted. Keep the entire newer status rather
				// than replacing it with that stale error. Still allow an intentional
				// reset of the ID this reconcile observed (e.g. after a remote 404).
				preserveLatestID := desiredStatus.Id == "" && latest.Status.Id != "" && latest.Status.Id != originalID
				if preserveLatestID || apiequality.Semantic.DeepEqual(&latest.Status, desiredStatus) {
					instance.ResourceVersion = latest.ResourceVersion
					instance.Status = latest.Status
					return nil
				}

				latest.Status = *desiredStatus.DeepCopy()
				if updateErr := r.client.Status().Update(ctx, latest); updateErr != nil {
					return updateErr
				}

				instance.ResourceVersion = latest.ResourceVersion
				instance.Status = latest.Status
				return nil
			})
			if err == nil && staleAdoption {
				ctrl.LoggerFrom(ctx).Info("Discarding stale adoption status because DatadogGenericResource changed; requeuing")
				return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, nil
			}
		}
		if err != nil {
			logger := ctrl.LoggerFrom(ctx)
			if apierrors.IsConflict(err) {
				logger.Error(err, "unable to update DatadogGenericResource status due to update conflict")
				return ctrl.Result{Requeue: true, RequeueAfter: defaultErrRequeuePeriod, Priority: result.Priority}, nil
			}
			logger.Error(err, "unable to update DatadogGenericResource status")
			return ctrl.Result{Requeue: true, RequeueAfter: r.requeuePeriod, Priority: result.Priority}, err
		}
	}
	return result, nil
}

// buildEventInfo creates a new EventInfo instance.
func buildEventInfo(name, ns string, eventType utils.EventType) utils.EventInfo {
	return utils.BuildEventInfo(name, ns, datadogGenericResourceKind, eventType)
}

// recordEvent wraps the manager event recorder
func (r *Reconciler) recordEvent(genericresource runtime.Object, info utils.EventInfo) {
	r.recorder.Event(genericresource, corev1.EventTypeNormal, info.GetReason(), info.GetMessage())
}
