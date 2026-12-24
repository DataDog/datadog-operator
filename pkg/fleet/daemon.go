// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"errors"
	"fmt"
	"sync"

	pbgo "github.com/DataDog/datadog-agent/pkg/proto/pbgo/core"
	"github.com/DataDog/datadog-agent/pkg/remoteconfig/state"
	"google.golang.org/protobuf/proto"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlcache "sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/remoteconfig"
)

// stateDoesntMatchError is returned by verifyExpectedState when the task's expected
// state doesn't match the operator's current installer state.
type stateDoesntMatchError struct {
	msg string
}

func (e *stateDoesntMatchError) Error() string { return e.msg }

// isRetryable returns true for errors that are worth retrying (i.e. not permanent).
func isRetryable(err error) bool {
	return !apierrors.IsNotFound(err) &&
		!apierrors.IsForbidden(err) &&
		!apierrors.IsInvalid(err) &&
		!apierrors.IsMethodNotSupported(err)
}

// Removed DatadogAgent experiment methods. Fleet may still send them, so they
// are rejected explicitly rather than reported as unknown.
const (
	methodStartDatadogAgentExperiment   = "operator/start_datadogagent_experiment"
	methodStopDatadogAgentExperiment    = "operator/stop_datadogagent_experiment"
	methodPromoteDatadogAgentExperiment = "operator/promote_datadogagent_experiment"
)

var errDatadogAgentExperimentsUnsupported = errors.New("DatadogAgent experiments are no longer supported")

var _ manager.Runnable = &Daemon{}
var _ manager.LeaderElectionRunnable = &Daemon{}

// Daemon subscribes to fleet-specific RC products (installer configs and tasks)
// and runs after leader election as a controller-runtime Runnable.
//
// The daemon processes local managed Agent installation intents and reports
// their outcome through RC.
type Daemon struct {
	rcClient                                     remoteconfig.RCClient
	client                                       client.Client
	apiReader                                    client.Reader // bypasses the informer cache; used at startup before the cache is populated
	cache                                        ctrlcache.Cache
	recorder                                     record.EventRecorder // Kubernetes-event recorder for fleet-daemon-source events (gated by env var)
	managedAgentInstallationIdentity             ManagedAgentInstallationIdentity
	managedAgentInstallationNamespace            string
	managedAgentInstallationIntentsEnabled       bool
	managedAgentInstallationTaskRunner           func(func())
	mu                                           sync.RWMutex
	configs                                      map[string]installerConfig // keyed by config ID; replaced on each RC update
	taskMu                                       sync.Mutex                 // serializes package task-state updates
	installerStateMu                             sync.Mutex                 // serializes RC installer-state read/modify/write operations
	transitionMu                                 sync.Mutex                 // serializes DDA managed Agent installation transitions and RC task handling
	managedAgentInstallationActive               bool                       // reserves installer state while a managed Agent installation mutation is in progress
	managedAgentInstallationOperationID          string
	managedAgentInstallationCancel               context.CancelFunc
	managedAgentInstallationDone                 chan struct{}
	managedAgentInstallationTaskReserved         bool
	managedAgentInstallationCredentialRetryIndex int
	managedAgentInstallationUpdates              chan struct{}
}

// DaemonOption configures optional Fleet daemon transports.
type DaemonOption func(*Daemon)

// WithManagedAgentInstallation configures the identity used by managed DDAs and
// optionally enables local install and uninstall intent processing.
func WithManagedAgentInstallation(identity ManagedAgentInstallationIdentity, namespace string, intentsEnabled bool) DaemonOption {
	return func(daemon *Daemon) {
		daemon.managedAgentInstallationIdentity = identity
		daemon.managedAgentInstallationNamespace = namespace
		daemon.managedAgentInstallationIntentsEnabled = intentsEnabled
		daemon.managedAgentInstallationTaskReserved = intentsEnabled
	}
}

// NewDaemon creates a new Fleet Daemon.
func NewDaemon(rcClient remoteconfig.RCClient, mgr manager.Manager, options ...DaemonOption) *Daemon {
	daemon := &Daemon{
		rcClient:  rcClient,
		client:    mgr.GetClient(),
		apiReader: mgr.GetAPIReader(),
		cache:     mgr.GetCache(), // Informer cache
		recorder:  mgr.GetEventRecorderFor("fleet-daemon"),
		managedAgentInstallationTaskRunner: func(task func()) {
			go task()
		},
		configs:                         make(map[string]installerConfig),
		managedAgentInstallationUpdates: make(chan struct{}, 1),
	}
	for _, option := range options {
		option(daemon)
	}
	return daemon
}

// Start implements manager.Runnable. It subscribes to fleet RC products and
// blocks until ctx is cancelled.
func (d *Daemon) Start(ctx context.Context) error {
	logger := ctrl.LoggerFrom(ctx).WithName("fleet-daemon").WithValues("kind", "DatadogAgent")
	ctx = ctrl.LoggerInto(ctx, logger)
	logger.Info("Starting Fleet daemon")

	if d.cache == nil {
		return fmt.Errorf("fleet daemon requires a controller cache")
	}
	if d.managedAgentInstallationIdentity.Configured() && d.managedAgentInstallationNamespace == "" {
		return fmt.Errorf("fleet daemon requires a managed Agent installation namespace")
	}
	if d.managedAgentInstallationIntentsEnabled {
		if err := d.rehydrateManagedAgentInstallationState(ctx); err != nil {
			logger.Error(err, "Failed to rehydrate managed Agent installer state")
		}
	} else if err := d.rehydrateInstallerState(ctx); err != nil {
		logger.Error(err, "Failed to rehydrate installer state from existing DatadogAgents")
	}
	if d.managedAgentInstallationIntentsEnabled {
		go d.runManagedAgentInstallationIntentWorker(ctx)
		if err := d.installManagedAgentInstallationIntentForwarder(ctx); err != nil {
			return err
		}
		if err := d.installManagedAgentInstallationCredentialForwarder(ctx); err != nil {
			return err
		}
		d.requestManagedAgentInstallationRetry()
		logger.Info("Managed Agent installation intent worker initialized", "provider", d.managedAgentInstallationIdentity.Provider())
	}

	d.rcClient.Subscribe(state.ProductInstallerConfig, handleInstallerConfigUpdate(ctx, func(configs map[string]installerConfig) error {
		return d.handleConfigs(ctx, configs)
	}))
	d.rcClient.Subscribe(state.ProductUpdaterTask, handleUpdaterTaskUpdate(ctx, func(req remoteAPIRequest) error {
		return d.handleTask(ctx, req)
	}))

	<-ctx.Done()
	logger.Info("Stopping Fleet daemon")
	return nil
}

// NeedLeaderElection implements manager.LeaderElectionRunnable.
// The daemon only runs on the elected leader.
func (d *Daemon) NeedLeaderElection() bool {
	return true
}

// handleTask serializes task dispatch bookkeeping and package task-state updates.
func (d *Daemon) handleTask(ctx context.Context, req remoteAPIRequest) error {
	// Incoming-edge event: emitted before processing so the timeline shows
	// every task FA sent, including those that will be rejected below.
	d.emitTaskReceivedEvent(ctx, req)

	d.transitionMu.Lock()
	defer d.transitionMu.Unlock()
	d.taskMu.Lock()
	defer d.taskMu.Unlock()
	if d.managedAgentInstallationActive || d.managedAgentInstallationTaskReserved {
		err := &stateDoesntMatchError{msg: "a DatadogAgent managed Agent installation transition is already in progress"}
		d.emitTaskRejectedEvent(ctx, req.Params.NamespacedName, req, err.Error())
		return err
	}
	if err := d.verifyExpectedState(req); err != nil {
		d.setTaskState(req.Package, req.ID, pbgo.TaskState_INVALID_STATE, err)
		d.emitTaskRejectedEvent(ctx, req.Params.NamespacedName, req, err.Error())
		return err
	}
	if err := d.dispatchRemoteAPIRequest(ctx, req); err != nil {
		if _, ok := errors.AsType[*stateDoesntMatchError](err); ok {
			d.setTaskState(req.Package, req.ID, pbgo.TaskState_INVALID_STATE, err)
		} else {
			d.setTaskState(req.Package, req.ID, pbgo.TaskState_ERROR, err)
		}
		d.emitTaskRejectedEvent(ctx, req.Params.NamespacedName, req, err.Error())
		return err
	}
	d.setTaskState(req.Package, req.ID, pbgo.TaskState_DONE, nil)
	d.emitTaskCompletedEvent(ctx, req)
	return nil
}

// handleConfigs replaces the stored installer configs with the latest RC update.
// Configs are indexed by their ID so they can be retrieved by task handlers.
func (d *Daemon) handleConfigs(ctx context.Context, configs map[string]installerConfig) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	logger := ctrl.LoggerFrom(ctx)
	newConfigs := make(map[string]installerConfig, len(configs))
	for _, cfg := range configs {
		logger.V(2).Info("Received installer config", "id", cfg.ID, "operations", len(cfg.Operations))
		newConfigs[cfg.ID] = cfg
	}
	d.configs = newConfigs
	logger.V(2).Info("Updated installer configs", "count", len(d.configs))
	return nil
}

// verifyExpectedState checks that the config versions in the task's expected_state
// match the operator's current installer state for the given package.
// Returns *stateDoesntMatchError when they don't match.
func (d *Daemon) verifyExpectedState(req remoteAPIRequest) error {
	stable, experiment := d.getPackageConfigVersions(req.Package)
	if req.ExpectedState.StableConfig != stable || req.ExpectedState.ExperimentConfig != experiment {
		return &stateDoesntMatchError{
			msg: fmt.Sprintf(
				"state mismatch for package %s: expected stable_config=%q experiment_config=%q, got stable_config=%q experiment_config=%q",
				req.Package,
				req.ExpectedState.StableConfig, req.ExpectedState.ExperimentConfig,
				stable, experiment,
			),
		}
	}
	return nil
}

func (d *Daemon) dispatchRemoteAPIRequest(_ context.Context, req remoteAPIRequest) error {
	switch req.Method {
	case methodStartDatadogAgentExperiment, methodStopDatadogAgentExperiment, methodPromoteDatadogAgentExperiment:
		return errDatadogAgentExperimentsUnsupported
	default:
		return fmt.Errorf("unknown method: %s", req.Method)
	}
}

// setTaskState updates the Task field of the package entry in the RC installer state.
// If the package is not yet present in the state, a new entry is added.
// This is a no-op when rcClient is nil (e.g. in unit tests that construct Daemon directly).
func (d *Daemon) setTaskState(pkgName, taskID string, taskState pbgo.TaskState, taskErr error) {
	d.installerStateMu.Lock()
	defer d.installerStateMu.Unlock()

	if d.rcClient == nil {
		return
	}
	task := newPackageStateTask(taskID, taskState, taskErr)

	current := d.rcClient.GetInstallerPackages()
	updated := make([]*pbgo.PackageState, 0, len(current)+1)
	found := false
	for _, pkg := range current {
		if pkg.GetPackage() == pkgName {
			next := proto.Clone(pkg).(*pbgo.PackageState)
			next.Task = task
			updated = append(updated, next)
			found = true
		} else {
			updated = append(updated, pkg)
		}
	}
	if !found {
		updated = append(updated, &pbgo.PackageState{
			Package: pkgName,
			Task:    task,
		})
	}
	d.rcClient.SetInstallerPackages(updated)
	d.logInstallerState("setTaskState")
}

func newPackageStateTask(taskID string, taskState pbgo.TaskState, taskErr error) *pbgo.PackageStateTask {
	task := &pbgo.PackageStateTask{
		Id:    taskID,
		State: taskState,
	}
	if taskErr != nil {
		task.Error = &pbgo.TaskError{Message: boundedTaskErrorMessage(taskErr)}
	}
	return task
}

// rehydrateInstallerState seeds the RC installer state from the managed
// DatadogAgent on disk. The rcClient's installer state is in-memory only, so
// after a daemon restart it would otherwise report no stable config.
//
// Reads go through the API reader (not the cache) because the informer
// cache may not be populated yet at the moment Start runs.
type installerStateRehydration struct {
	stable    string
	dda       *v2alpha1.DatadogAgent
	unmanaged bool
}

func (d *Daemon) rehydrateInstallerState(ctx context.Context) error {
	if d.rcClient == nil || !d.managedAgentInstallationIdentity.Configured() {
		return nil
	}
	rehydration, err := d.readInstallerStateRehydration(ctx)
	if err != nil {
		return err
	}
	d.setPackageConfigVersions(packageDatadogOperator, rehydration.stable, "")
	d.recordInstallerStateRehydration(ctx, rehydration)
	return nil
}

func (d *Daemon) readInstallerStateRehydration(ctx context.Context) (installerStateRehydration, error) {
	if d.apiReader == nil {
		return installerStateRehydration{}, fmt.Errorf("API reader is required to rehydrate installer state")
	}
	ddas := &v2alpha1.DatadogAgentList{}
	if err := d.apiReader.List(ctx, ddas); err != nil {
		return installerStateRehydration{}, fmt.Errorf("list DatadogAgents: %w", err)
	}
	target := d.managedAgentInstallationTarget()
	var dda *v2alpha1.DatadogAgent
	for i := range ddas.Items {
		if client.ObjectKeyFromObject(&ddas.Items[i]) == target {
			dda = &ddas.Items[i]
			break
		}
	}
	if dda == nil {
		return installerStateRehydration{}, nil
	}
	owned, err := classifyFleetDatadogAgentOwnershipForRehydration(dda)
	if err != nil {
		return installerStateRehydration{}, err
	}
	if !owned {
		return installerStateRehydration{stable: fleetUnmanagedConfigVersion, dda: dda, unmanaged: true}, nil
	}
	if err := d.validateFleetDatadogAgentInstallation(dda); err != nil {
		return installerStateRehydration{}, err
	}
	managedAgentInstallationConfigID := ""
	if dda.Labels[fleetManagedByLabel] == fleetManagedByValue && dda.Labels[fleetConfigIDLabel] != "" {
		managedAgentInstallationConfigID = dda.Labels[fleetConfigIDLabel]
	}
	stable := managedAgentInstallationConfigID
	if managedAgentInstallationConfigID != "" && (dda.Labels[fleetManagedAgentInstallationStateLabel] != fleetManagedAgentInstallationStateReady || dda.Annotations[fleetConfigHashAnnotation] == "") {
		stable = fleetPartialConfigVersionPrefix + managedAgentInstallationConfigID
	}
	return installerStateRehydration{
		stable: stable,
		dda:    dda,
	}, nil
}

func (d *Daemon) recordInstallerStateRehydration(ctx context.Context, rehydration installerStateRehydration) {
	logger := ctrl.LoggerFrom(ctx)
	if rehydration.dda == nil {
		logger.Info("Rehydrated installer state with no Fleet-managed DatadogAgent")
		return
	}
	if rehydration.unmanaged {
		logger.Info("Rehydrated installer state with unmanaged DatadogAgent",
			"namespace", rehydration.dda.Namespace,
			"name", rehydration.dda.Name,
		)
		return
	}
	logger.Info("Rehydrated installer state from DatadogAgent",
		"namespace", rehydration.dda.Namespace,
		"name", rehydration.dda.Name,
		"stableConfigVersion", rehydration.stable,
	)
}

// packageDatadogOperator is the RC package name the daemon reports for itself.
const packageDatadogOperator = "datadog-operator"

const fleetUnmanagedConfigVersion = "unmanaged"

// getPackageConfigVersions returns the current stable and experiment config versions
// for the given package from the RC installer state.
func (d *Daemon) getPackageConfigVersions(pkgName string) (stable, experiment string) {
	d.installerStateMu.Lock()
	defer d.installerStateMu.Unlock()

	if d.rcClient == nil {
		return "", ""
	}
	for _, pkg := range d.rcClient.GetInstallerPackages() {
		if pkg.GetPackage() == pkgName {
			return pkg.GetStableConfigVersion(), pkg.GetExperimentConfigVersion()
		}
	}
	return "", ""
}

// setPackageConfigVersions updates only the config versions for one package.
func (d *Daemon) setPackageConfigVersions(pkgName, stable, experiment string) {
	d.installerStateMu.Lock()
	defer d.installerStateMu.Unlock()

	if d.rcClient == nil {
		return
	}
	current := d.rcClient.GetInstallerPackages()
	updated := make([]*pbgo.PackageState, 0, len(current)+1)
	found := false
	for _, pkg := range current {
		if pkg.GetPackage() == pkgName {
			next := proto.Clone(pkg).(*pbgo.PackageState)
			next.StableConfigVersion = stable
			next.ExperimentConfigVersion = experiment
			updated = append(updated, next)
			found = true
			continue
		}
		updated = append(updated, pkg)
	}
	if !found {
		updated = append(updated, &pbgo.PackageState{
			Package:                 pkgName,
			StableConfigVersion:     stable,
			ExperimentConfigVersion: experiment,
		})
	}
	d.rcClient.SetInstallerPackages(updated)
	d.logInstallerState("setPackageConfigVersions")
}

// logInstallerState logs the full installer state for debugging.
func (d *Daemon) logInstallerState(caller string) {
	if d.rcClient == nil {
		return
	}
	logger := ctrl.Log.WithName("fleet-daemon")
	for _, pkg := range d.rcClient.GetInstallerPackages() {
		var taskID string
		var taskState pbgo.TaskState
		if pkg.GetTask() != nil {
			taskID = pkg.GetTask().GetId()
			taskState = pkg.GetTask().GetState()
		}
		logger.V(1).Info("Installer state",
			"caller", caller,
			"package", pkg.GetPackage(),
			"stableVersion", pkg.GetStableVersion(),
			"experimentVersion", pkg.GetExperimentVersion(),
			"stableConfigVersion", pkg.GetStableConfigVersion(),
			"experimentConfigVersion", pkg.GetExperimentConfigVersion(),
			"taskID", taskID,
			"taskState", taskState,
		)
	}
}
