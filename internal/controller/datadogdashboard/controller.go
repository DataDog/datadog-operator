package datadogdashboard

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/DataDog/datadog-api-client-go/v2/api/datadogV1"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/finalizer"
	"github.com/DataDog/datadog-operator/internal/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/config"
	ctrutils "github.com/DataDog/datadog-operator/pkg/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/comparison"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/condition"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/datadog"
	"github.com/DataDog/datadog-operator/pkg/datadogclient"
)

const (
	defaultRequeuePeriod             = 60 * time.Second
	defaultErrRequeuePeriod          = 5 * time.Second
	defaultForceSyncPeriod           = 60 * time.Minute
	datadogDashboardKind             = "DatadogDashboard"
	DDDashboardForceSyncPeriodEnvVar = "DD_DASHBOARD_FORCE_SYNC_PERIOD"
)

type Reconciler struct {
	client        client.Client
	datadogClient *datadogV1.DashboardsApi
	credsManager  *config.CredentialManager
	scheme        *runtime.Scheme
	log           logr.Logger
	recorder      record.EventRecorder
}

func NewReconciler(client client.Client, credsManager *config.CredentialManager, scheme *runtime.Scheme, log logr.Logger, recorder record.EventRecorder) *Reconciler {
	return &Reconciler{
		client:        client,
		datadogClient: datadogclient.InitDashboardClient(credsManager),
		credsManager:  credsManager,
		scheme:        scheme,
		log:           log,
		recorder:      recorder,
	}
}

func (r *Reconciler) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	return r.internalReconcile(ctx, request)
}

func (r *Reconciler) internalReconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	logger := ctrl.LoggerFrom(ctx)
	logger.Info("Reconciling Datadog Dashboard")

	now := metav1.NewTime(time.Now())

	forceSyncPeriod := defaultForceSyncPeriod

	if userForceSyncPeriod, ok := os.LookupEnv(DDDashboardForceSyncPeriodEnvVar); ok {
		forceSyncPeriodInt, err := strconv.Atoi(userForceSyncPeriod)
		if err != nil {
			logger.Error(err, "Invalid value for dashboard force sync period. Defaulting to 60 minutes.")
		} else {
			logger.V(1).Info("Setting dashboard force sync period", "minutes", forceSyncPeriodInt)
			forceSyncPeriod = time.Duration(forceSyncPeriodInt) * time.Minute
		}
	}

	instance := &v1alpha1.DatadogDashboard{}
	var result ctrl.Result
	var err error

	if err = r.client.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: req.Name}, instance); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}

		return ctrl.Result{}, err
	}

	// Before anything that needs credentials.
	if v1alpha1.IsOrphaned(instance) {
		return r.reconcileOrphaned(ctx, instance, now)
	}

	auth, credErr := r.credsManager.GetAuth()
	if credErr != nil {
		return ctrl.Result{RequeueAfter: defaultErrRequeuePeriod}, fmt.Errorf("unable to get credentials: %w", credErr)
	}

	final := finalizer.NewFinalizer(logger, r.client, r.deleteResource(logger, auth), defaultRequeuePeriod, defaultErrRequeuePeriod)
	if result, err = final.HandleFinalizer(ctx, instance, instance.Status.ID, datadogDashboardFinalizer); ctrutils.ShouldReturn(result, err) {
		return result, err
	}

	status := instance.Status.DeepCopy()
	condition.RemoveStatusCondition(&status.Conditions, condition.DatadogConditionTypeOrphaned)

	statusSpecHash := instance.Status.CurrentHash

	if err = v1alpha1.IsValidDatadogDashboard(&instance.Spec); err != nil {
		logger.Error(err, "invalid Dashboard")

		updateErrStatus(status, now, v1alpha1.DatadogDashboardSyncStatusValidateError, "ValidatingDashboard", err)
		return r.updateStatusIfNeeded(logger, instance, status, result)
	}

	instanceSpecHash, err := comparison.GenerateMD5ForSpec(&instance.Spec)

	if err != nil {
		logger.Error(err, "error generating hash")
		updateErrStatus(status, now, v1alpha1.DatadogDashboardSyncStatusUpdateError, "GeneratingDashboardSpecHash", err)
		return r.updateStatusIfNeeded(logger, instance, status, result)
	}

	shouldCreate := false
	shouldUpdate := false

	if instance.Status.ID == "" {
		shouldCreate = true
	} else {
		if instanceSpecHash != statusSpecHash {
			logger.Info("DatadogDashboard manifest has changed")
			shouldUpdate = true
		} else if instance.Status.LastForceSyncTime == nil || ((forceSyncPeriod - now.Sub(instance.Status.LastForceSyncTime.Time)) <= 0) {
			// Periodically force a sync with the API to ensure parity
			// Get Dashboard to make sure it exists before trying any updates. If it doesn't, set shouldCreate
			_, err = r.get(auth, instance)
			if err != nil {
				logger.Error(err, "error getting Dashboard", "Dashboard ID", instance.Status.ID)
				updateErrStatus(status, now, v1alpha1.DatadoggDashboardSyncStatusGetError, "GettingDashboard", err)
				if strings.Contains(err.Error(), ctrutils.NotFoundString) {
					shouldCreate = true
				}
			} else {
				shouldUpdate = true
			}
			status.LastForceSyncTime = &now
		}
	}

	if shouldCreate || shouldUpdate {
		if shouldCreate {
			err = r.create(auth, logger, instance, status, now, instanceSpecHash)
		} else if shouldUpdate {
			err = r.update(auth, logger, instance, status, now, instanceSpecHash)
		}

		if err != nil {
			// Permanent errors won't succeed on retry; back off to forceSyncPeriod.
			if ctrutils.IsPermanentAPIError(err) {
				result.RequeueAfter = forceSyncPeriod
			} else {
				result.RequeueAfter = defaultErrRequeuePeriod
			}
		}
	}

	// If reconcile was successful and uneventful, requeue with period defaultRequeuePeriod
	if result.IsZero() {
		result.RequeueAfter = defaultRequeuePeriod
	}

	return r.updateStatusIfNeeded(logger, instance, status, result)
}

func (r *Reconciler) get(auth context.Context, instance *v1alpha1.DatadogDashboard) (datadogV1.Dashboard, error) {
	return getDashboard(auth, r.datadogClient, instance.Status.ID)
}

func (r *Reconciler) update(auth context.Context, logger logr.Logger, instance *v1alpha1.DatadogDashboard, status *v1alpha1.DatadogDashboardStatus, now metav1.Time, hash string) error {
	// Update hash to reflect the spec we're attempting to sync (whether it succeeds or fails)
	status.CurrentHash = hash

	if _, err := updateDashboard(auth, logger, r.datadogClient, instance); err != nil {
		logger.Error(err, "error updating Dashboard", "Dashboard ID", instance.Status.ID)
		updateErrStatus(status, now, v1alpha1.DatadogDashboardSyncStatusUpdateError, "UpdatingDasboard", err)
		return err
	}

	event := buildEventInfo(instance.Name, instance.Namespace, datadog.UpdateEvent)
	r.recordEvent(instance, event)

	// Set condition and status
	condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeUpdated, metav1.ConditionTrue, "UpdatingDashboard", "DatadogDashboard Update")
	status.SyncStatus = v1alpha1.DatadogDashboardSyncStatusOK
	status.LastForceSyncTime = &now

	logger.Info("Updated DatadogDashboard", "Dashboard ID", instance.Status.ID)
	return nil
}

func (r *Reconciler) create(auth context.Context, logger logr.Logger, instance *v1alpha1.DatadogDashboard, status *v1alpha1.DatadogDashboardStatus, now metav1.Time, hash string) error {
	logger.V(1).Info("Dashboard ID is not set; creating Dashboard in Datadog")

	// Create Dashboard in Datadog
	createdDashboard, err := createDashboard(auth, logger, r.datadogClient, instance)
	if err != nil {
		logger.Error(err, "error creating Dashboard")
		updateErrStatus(status, now, v1alpha1.DatadogDashboardSyncStatusCreateError, "CreatingDashboard", err)
		return err
	}
	event := buildEventInfo(instance.Name, instance.Namespace, datadog.CreationEvent)
	r.recordEvent(instance, event)

	// Add static information to status
	status.ID = createdDashboard.GetId()
	createdTime := metav1.NewTime(createdDashboard.GetCreatedAt())
	status.Creator = createdDashboard.GetAuthorHandle()
	status.Created = &createdTime
	status.SyncStatus = v1alpha1.DatadogDashboardSyncStatusOK
	status.LastForceSyncTime = &createdTime
	status.CurrentHash = hash

	// Set condition and status
	condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeCreated, metav1.ConditionTrue, "CreatingDashboard", "DatadogDashboard Created")
	logger.Info("created a new DatadogDashboard", "dashboard ID", status.ID)

	return nil
}

// reconcileOrphaned handles a DatadogDashboard with the orphan management policy. It
// makes no Datadog API call and needs no credentials. Removing the annotation
// triggers a reconcile, so there is no need to requeue.
func (r *Reconciler) reconcileOrphaned(ctx context.Context, instance *v1alpha1.DatadogDashboard, now metav1.Time) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx)
	final := finalizer.NewOrphanFinalizer(logger, r.client, defaultRequeuePeriod, defaultErrRequeuePeriod, r.recorder, nil)
	if result, err := final.HandleFinalizer(ctx, instance, instance.Status.ID, datadogDashboardFinalizer); ctrutils.ShouldReturn(result, err) {
		return result, err
	}
	logger.V(1).Info("DatadogDashboard has the orphan management policy; skipping reconciliation")
	status := instance.Status.DeepCopy()
	condition.UpdateStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeOrphaned, metav1.ConditionTrue, condition.OrphanedReason, condition.OrphanedMessage)
	return r.updateStatusIfNeeded(logger, instance, status, ctrl.Result{})
}

func updateErrStatus(status *v1alpha1.DatadogDashboardStatus, now metav1.Time, syncStatus v1alpha1.DatadogDashboardSyncStatus, reason string, err error) {
	condition.UpdateFailureStatusConditions(&status.Conditions, now, condition.DatadogConditionTypeError, reason, err)
	status.SyncStatus = syncStatus
}

func (r *Reconciler) updateStatusIfNeeded(logger logr.Logger, instance *v1alpha1.DatadogDashboard, status *v1alpha1.DatadogDashboardStatus, result ctrl.Result) (ctrl.Result, error) {
	if !apiequality.Semantic.DeepEqual(&instance.Status, status) {
		instance.Status = *status
		if err := r.client.Status().Update(context.TODO(), instance); err != nil {
			if apierrors.IsConflict(err) {
				logger.Error(err, "unable to update DatadogDashboard status due to update conflict")
				return ctrl.Result{Requeue: true, RequeueAfter: defaultErrRequeuePeriod}, nil
			}
			logger.Error(err, "unable to update DatadogDashboard status")
			return ctrl.Result{Requeue: true, RequeueAfter: defaultRequeuePeriod}, err
		}
	}
	return result, nil
}

// buildEventInfo creates a new EventInfo instance.
func buildEventInfo(name, ns string, eventType datadog.EventType) utils.EventInfo {
	return utils.BuildEventInfo(name, ns, datadogDashboardKind, eventType)
}

// recordEvent wraps the manager event recorder
func (r *Reconciler) recordEvent(dashboard runtime.Object, info utils.EventInfo) {
	r.recorder.Event(dashboard, corev1.EventTypeNormal, info.GetReason(), info.GetMessage())
}
