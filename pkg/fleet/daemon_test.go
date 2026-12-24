// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	pbgo "github.com/DataDog/datadog-agent/pkg/proto/pbgo/core"
	"github.com/DataDog/datadog-agent/pkg/remoteconfig/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/record"
	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
	ctrlcache "sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	v1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/remoteconfig"
)

// --- Test helpers ---

func testFleetScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	_ = rbacv1.AddToScheme(s)
	_ = admissionregistrationv1.AddToScheme(s)
	_ = apiregistrationv1.AddToScheme(s)
	_ = v1alpha1.AddToScheme(s)
	_ = v2alpha1.AddToScheme(s)
	_ = appsv1.AddToScheme(s)
	_ = apiextensionsv1.AddToScheme(s)
	return s
}

func testDaemon(dda *v2alpha1.DatadogAgent) (*Daemon, client.Client) {
	s := testFleetScheme()
	b := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&v2alpha1.DatadogAgent{})
	if dda != nil {
		b = b.WithObjects(dda)
	}
	c := b.Build()
	return &Daemon{
		client:    c,
		apiReader: c,
	}, c
}

type recordingInformer struct {
	ctrlcache.Informer
	handlers []toolscache.ResourceEventHandler
}

func (i *recordingInformer) AddEventHandler(handler toolscache.ResourceEventHandler) (toolscache.ResourceEventHandlerRegistration, error) {
	i.handlers = append(i.handlers, handler)
	return nil, nil
}

type recordingCache struct {
	ctrlcache.Cache
	informer    *recordingInformer
	informerFor func(client.Object) (ctrlcache.Informer, error)
}

type recordingManager struct {
	manager.Manager
	client   client.Client
	reader   client.Reader
	cache    ctrlcache.Cache
	recorder record.EventRecorder
}

func (m *recordingManager) GetClient() client.Client {
	return m.client
}

func (m *recordingManager) GetAPIReader() client.Reader {
	return m.reader
}

func (m *recordingManager) GetCache() ctrlcache.Cache {
	return m.cache
}

func (m *recordingManager) GetEventRecorderFor(string) record.EventRecorder {
	return m.recorder
}

func (c *recordingCache) GetInformer(_ context.Context, obj client.Object, _ ...ctrlcache.InformerGetOption) (ctrlcache.Informer, error) {
	if c.informerFor != nil {
		return c.informerFor(obj)
	}
	return c.informer, nil
}

var testDDAGVK = schema.GroupVersionKind{
	Group:   "datadoghq.com",
	Version: "v2alpha1",
	Kind:    "DatadogAgent",
}

var testDDANSN = types.NamespacedName{Namespace: "datadog-agent", Name: "datadog-agent"}

// testExperimentTaskRequest returns a removed experiment task, which the daemon
// must reject.
func testExperimentTaskRequest() remoteAPIRequest {
	return remoteAPIRequest{
		ID:      "test-task",
		Package: packageDatadogOperator,
		Method:  methodStartDatadogAgentExperiment,
		Params: taskParams{
			Version:          "test-config",
			GroupVersionKind: testDDAGVK,
			NamespacedName:   testDDANSN,
		},
	}
}

func testDDAObject() *v2alpha1.DatadogAgent {
	return &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:        testDDANSN.Name,
			Namespace:   testDDANSN.Namespace,
			Annotations: map[string]string{},
		},
	}
}

// --- verifyExpectedState tests ---

func TestVerifyExpectedState_Match(t *testing.T) {
	d, rc := testDaemonWithRC([]*pbgo.PackageState{
		{Package: "datadog-operator", StableConfigVersion: "1.0.0", ExperimentConfigVersion: "2.0.0"},
	})
	d.rcClient = rc
	req := remoteAPIRequest{
		Package:       "datadog-operator",
		ExpectedState: expectedState{StableConfig: "1.0.0", ExperimentConfig: "2.0.0"},
	}
	assert.NoError(t, d.verifyExpectedState(req))
}

func TestVerifyExpectedState_StableMismatch(t *testing.T) {
	d, rc := testDaemonWithRC([]*pbgo.PackageState{
		{Package: "datadog-operator", StableConfigVersion: "1.0.0", ExperimentConfigVersion: ""},
	})
	d.rcClient = rc
	req := remoteAPIRequest{
		Package:       "datadog-operator",
		ExpectedState: expectedState{StableConfig: "wrong", ExperimentConfig: ""},
	}
	err := d.verifyExpectedState(req)
	require.Error(t, err)
	var stateErr *stateDoesntMatchError
	assert.True(t, errors.As(err, &stateErr))
}

func TestVerifyExpectedState_ExperimentMismatch(t *testing.T) {
	d, rc := testDaemonWithRC([]*pbgo.PackageState{
		{Package: "datadog-operator", StableConfigVersion: "1.0.0", ExperimentConfigVersion: "2.0.0"},
	})
	d.rcClient = rc
	req := remoteAPIRequest{
		Package:       "datadog-operator",
		ExpectedState: expectedState{StableConfig: "1.0.0", ExperimentConfig: "wrong"},
	}
	err := d.verifyExpectedState(req)
	require.Error(t, err)
	var stateErr *stateDoesntMatchError
	assert.True(t, errors.As(err, &stateErr))
}

func TestVerifyExpectedState_NilClient(t *testing.T) {
	// When rcClient is nil, getPackageConfigVersions returns ("", "").
	// A request with empty expected state should pass.
	d := &Daemon{}
	req := remoteAPIRequest{
		Package:       "datadog-operator",
		ExpectedState: expectedState{StableConfig: "", ExperimentConfig: ""},
	}
	assert.NoError(t, d.verifyExpectedState(req))
}

// --- mockRCClient ---

// mockRCClient is a minimal RCClient used to test package state updates.
type mockRCClient struct {
	state           []*pbgo.PackageState
	stateHistory    [][]*pbgo.PackageState
	taskHistory     []*pbgo.PackageStateTask
	refreshCalls    int
	refreshErr      error
	refreshFailures int
	refreshResults  []error
	refreshHook     func()
}

func (m *mockRCClient) Subscribe(_ string, _ func(map[string]state.RawConfig, func(string, state.ApplyStatus))) {
}

func (m *mockRCClient) GetInstallerPackages() []*pbgo.PackageState {
	return m.state
}

func (m *mockRCClient) RefreshUpdaterTags(context.Context) error {
	if m.refreshHook != nil {
		m.refreshHook()
	}
	m.refreshCalls++
	if len(m.refreshResults) > 0 {
		result := m.refreshResults[0]
		m.refreshResults = m.refreshResults[1:]
		return result
	}
	if m.refreshFailures > 0 {
		m.refreshFailures--
		return m.refreshErr
	}
	return nil
}

type slowInstallerStateRCClient struct {
	mu    sync.Mutex
	state []*pbgo.PackageState
}

func (m *slowInstallerStateRCClient) Subscribe(_ string, _ func(map[string]state.RawConfig, func(string, state.ApplyStatus))) {
}

func (m *slowInstallerStateRCClient) RefreshUpdaterTags(context.Context) error {
	return nil
}

func (m *slowInstallerStateRCClient) GetInstallerPackages() []*pbgo.PackageState {
	m.mu.Lock()
	state := clonePackageStates(m.state)
	m.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	return state
}

func (m *slowInstallerStateRCClient) SetInstallerPackages(packages []*pbgo.PackageState) {
	m.mu.Lock()
	m.state = clonePackageStates(packages)
	m.mu.Unlock()
}

func clonePackageStates(packages []*pbgo.PackageState) []*pbgo.PackageState {
	cloned := make([]*pbgo.PackageState, 0, len(packages))
	for _, pkg := range packages {
		cloned = append(cloned, proto.Clone(pkg).(*pbgo.PackageState))
	}
	return cloned
}

func (m *mockRCClient) SetInstallerPackages(packages []*pbgo.PackageState) {
	m.state = packages
	m.stateHistory = append(m.stateHistory, clonePackageStates(packages))
	for _, pkg := range packages {
		if pkg.GetTask() == nil {
			continue
		}
		m.taskHistory = append(m.taskHistory, proto.Clone(pkg.GetTask()).(*pbgo.PackageStateTask))
	}
}

func testDaemonWithRC(initialState []*pbgo.PackageState) (*Daemon, *mockRCClient) {
	rc := &mockRCClient{state: initialState}
	d := &Daemon{
		rcClient: rc,
		configs:  make(map[string]installerConfig),
	}
	return d, rc
}

// --- setTaskState tests ---

func TestSetTaskState_Running(t *testing.T) {
	original := &pbgo.PackageState{
		Package:                 "datadog-operator",
		StableVersion:           "1.0.0",
		ExperimentVersion:       "1.1.0",
		StableConfigVersion:     "stable-config",
		ExperimentConfigVersion: "experiment-config",
		RunningVersion:          "0.9.0",
		RunningConfigVersion:    "running-config",
		HeartbeatTimestamp:      1234,
		Completion:              0.5,
		ProcessStates:           map[string]string{"agent": "running"},
	}
	d, rc := testDaemonWithRC([]*pbgo.PackageState{original})
	d.setTaskState("datadog-operator", "task-1", pbgo.TaskState_RUNNING, nil)

	require.Len(t, rc.state, 1)
	pkg := rc.state[0]
	assert.NotSame(t, original, pkg)
	assert.Equal(t, "datadog-operator", pkg.Package)
	assert.Equal(t, "1.0.0", pkg.StableVersion)
	assert.Equal(t, "1.1.0", pkg.ExperimentVersion)
	assert.Equal(t, "stable-config", pkg.StableConfigVersion)
	assert.Equal(t, "experiment-config", pkg.ExperimentConfigVersion)
	assert.Equal(t, "0.9.0", pkg.RunningVersion)
	assert.Equal(t, "running-config", pkg.RunningConfigVersion)
	assert.Equal(t, uint64(1234), pkg.HeartbeatTimestamp)
	assert.Equal(t, float32(0.5), pkg.Completion)
	assert.Equal(t, map[string]string{"agent": "running"}, pkg.ProcessStates)
	require.NotNil(t, pkg.Task)
	assert.Equal(t, "task-1", pkg.Task.Id)
	assert.Equal(t, pbgo.TaskState_RUNNING, pkg.Task.State)
	assert.Nil(t, pkg.Task.Error)
	assert.Nil(t, original.Task, "the previously published package snapshot must remain immutable")
	pkg.ProcessStates["agent"] = "stopped"
	assert.Equal(t, "running", original.ProcessStates["agent"], "the previous snapshot's process states must remain immutable")
}

func TestSetTaskState_Done(t *testing.T) {
	d, rc := testDaemonWithRC([]*pbgo.PackageState{
		{Package: "datadog-operator", StableVersion: "1.0.0"},
	})
	d.setTaskState("datadog-operator", "task-1", pbgo.TaskState_DONE, nil)

	require.Len(t, rc.state, 1)
	require.NotNil(t, rc.state[0].Task)
	assert.Equal(t, pbgo.TaskState_DONE, rc.state[0].Task.State)
	assert.Nil(t, rc.state[0].Task.Error)
}

func TestSetTaskState_Error(t *testing.T) {
	d, rc := testDaemonWithRC([]*pbgo.PackageState{
		{Package: "datadog-operator", StableVersion: "1.0.0"},
	})
	d.setTaskState("datadog-operator", "task-1", pbgo.TaskState_ERROR, errors.New("something went wrong"))

	require.Len(t, rc.state, 1)
	require.NotNil(t, rc.state[0].Task)
	assert.Equal(t, pbgo.TaskState_ERROR, rc.state[0].Task.State)
	require.NotNil(t, rc.state[0].Task.Error)
	assert.Equal(t, "something went wrong", rc.state[0].Task.Error.Message)
}

func TestSetTaskState_PackageNotInState(t *testing.T) {
	d, rc := testDaemonWithRC([]*pbgo.PackageState{})
	d.setTaskState("datadog-operator", "task-1", pbgo.TaskState_RUNNING, nil)

	require.Len(t, rc.state, 1)
	assert.Equal(t, "datadog-operator", rc.state[0].Package)
	require.NotNil(t, rc.state[0].Task)
	assert.Equal(t, pbgo.TaskState_RUNNING, rc.state[0].Task.State)
}

func TestSetTaskState_PreservesOtherPackages(t *testing.T) {
	d, rc := testDaemonWithRC([]*pbgo.PackageState{
		{Package: "other-package", StableVersion: "2.0.0"},
		{Package: "datadog-operator", StableVersion: "1.0.0"},
	})
	d.setTaskState("datadog-operator", "task-1", pbgo.TaskState_DONE, nil)

	require.Len(t, rc.state, 2)
	// other-package must be unchanged
	assert.Equal(t, "other-package", rc.state[0].Package)
	assert.Nil(t, rc.state[0].Task)
	// datadog-operator has task set
	assert.Equal(t, "datadog-operator", rc.state[1].Package)
	require.NotNil(t, rc.state[1].Task)
	assert.Equal(t, pbgo.TaskState_DONE, rc.state[1].Task.State)
}

func TestSetTaskState_NilClient(t *testing.T) {
	d := &Daemon{}
	// Must not panic when rcClient is nil.
	assert.NotPanics(t, func() {
		d.setTaskState("datadog-operator", "task-1", pbgo.TaskState_RUNNING, nil)
	})
}

func TestSetPackageConfigVersions_PreservesOtherPackageState(t *testing.T) {
	d, rc := testDaemonWithRC([]*pbgo.PackageState{
		{Package: "other-package", StableConfigVersion: "other-stable", ExperimentConfigVersion: "other-exp"},
		{
			Package:             "datadog-operator",
			StableVersion:       "1.0.0",
			ExperimentVersion:   "2.0.0",
			StableConfigVersion: "old-stable",
			Task:                &pbgo.PackageStateTask{Id: "task-1", State: pbgo.TaskState_RUNNING},
		},
	})

	d.setPackageConfigVersions("datadog-operator", "new-stable", "new-exp")

	require.Len(t, rc.state, 2)
	assert.Equal(t, "other-package", rc.state[0].Package)
	assert.Equal(t, "other-stable", rc.state[0].StableConfigVersion)
	assert.Equal(t, "other-exp", rc.state[0].ExperimentConfigVersion)
	assert.Equal(t, "datadog-operator", rc.state[1].Package)
	assert.Equal(t, "1.0.0", rc.state[1].StableVersion)
	assert.Equal(t, "2.0.0", rc.state[1].ExperimentVersion)
	assert.Equal(t, "new-stable", rc.state[1].StableConfigVersion)
	assert.Equal(t, "new-exp", rc.state[1].ExperimentConfigVersion)
	require.NotNil(t, rc.state[1].Task)
	assert.Equal(t, "task-1", rc.state[1].Task.Id)
	assert.Equal(t, pbgo.TaskState_RUNNING, rc.state[1].Task.State)
}

func TestInstallerStateUpdatesAreSerialized(t *testing.T) {
	rcClient := &slowInstallerStateRCClient{state: []*pbgo.PackageState{{Package: packageDatadogOperator}}}
	daemon := &Daemon{rcClient: rcClient}
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		daemon.setTaskState(packageDatadogOperator, "task-id", pbgo.TaskState_RUNNING, nil)
	}()
	go func() {
		defer wg.Done()
		<-start
		daemon.setPackageConfigVersions(packageDatadogOperator, "stable-id", "")
	}()
	close(start)
	wg.Wait()

	state := rcClient.GetInstallerPackages()
	require.Len(t, state, 1)
	require.NotNil(t, state[0].GetTask())
	assert.Equal(t, "task-id", state[0].GetTask().GetId())
	assert.Equal(t, "stable-id", state[0].GetStableConfigVersion())
}

func TestDaemonStartRequiresCache(t *testing.T) {
	d := &Daemon{}
	err := d.Start(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "controller cache")
}

func TestNewDaemonAppliesManagedInstallationOption(t *testing.T) {
	_, kubeClient, rcClient := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{Package: packageDatadogOperator}})
	informer := &recordingInformer{}
	cache := &recordingCache{informer: informer}
	recorder := record.NewFakeRecorder(1)
	mgr := &recordingManager{client: kubeClient, reader: kubeClient, cache: cache, recorder: recorder}

	d := NewDaemon(rcClient, mgr, WithManagedAgentInstallation(testManagedAgentInstallationIdentity, testManagedAgentInstallationNamespace, true))

	assert.Same(t, kubeClient, d.client)
	assert.Same(t, kubeClient, d.apiReader)
	assert.Same(t, cache, d.cache)
	assert.Same(t, recorder, d.recorder)
	assert.True(t, d.managedAgentInstallationIntentsEnabled)
	assert.True(t, d.managedAgentInstallationTaskReserved)
	assert.Equal(t, testManagedAgentInstallationIdentity, d.managedAgentInstallationIdentity)
	assert.Equal(t, testManagedAgentInstallationNamespace, d.managedAgentInstallationNamespace)
	assert.NotNil(t, d.managedAgentInstallationTaskRunner)
	assert.NotNil(t, d.configs)
	assert.NotNil(t, d.managedAgentInstallationUpdates)
	assert.True(t, d.NeedLeaderElection())
	runnerCalled := make(chan struct{})
	d.managedAgentInstallationTaskRunner(func() { close(runnerCalled) })
	select {
	case <-runnerCalled:
	case <-time.After(time.Second):
		require.Fail(t, "managed installation task runner did not run")
	}
}

func TestDaemonStartRegistersManagedInstallationForwarders(t *testing.T) {
	d, _, _ := testManagedAgentInstallationDaemon(
		[]*pbgo.PackageState{{Package: packageDatadogOperator}},
		testFleetCredentialSecret(),
	)
	informer := &recordingInformer{}
	d.cache = &recordingCache{informer: informer}
	d.managedAgentInstallationIntentsEnabled = true
	d.managedAgentInstallationUpdates = make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.NoError(t, d.Start(ctx))
	require.Len(t, informer.handlers, 2)
}

func TestDaemonStartReturnsManagedInstallationForwarderErrors(t *testing.T) {
	for _, test := range []struct {
		name     string
		failType any
	}{
		{name: "intent ConfigMap", failType: &corev1.ConfigMap{}},
		{name: "credential Secret", failType: &corev1.Secret{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			daemon, _, _ := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{Package: packageDatadogOperator}})
			informer := &recordingInformer{}
			daemon.cache = &recordingCache{
				informer: informer,
				informerFor: func(obj client.Object) (ctrlcache.Informer, error) {
					switch test.failType.(type) {
					case *corev1.ConfigMap:
						if _, ok := obj.(*corev1.ConfigMap); ok {
							return nil, errors.New("ConfigMap informer failed")
						}
					case *corev1.Secret:
						if _, ok := obj.(*corev1.Secret); ok {
							return nil, errors.New("Secret informer failed")
						}
					}
					return informer, nil
				},
			}
			daemon.managedAgentInstallationIntentsEnabled = true
			daemon.managedAgentInstallationUpdates = make(chan struct{}, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			err := daemon.Start(ctx)

			require.ErrorContains(t, err, "informer failed")
		})
	}
}

func TestDaemonStartPublishesManagedInstallationStateAtomically(t *testing.T) {
	for _, test := range []struct {
		name         string
		operationID  string
		desiredState managedAgentInstallationDesiredState
		taskState    pbgo.TaskState
		ddaConfigID  string
		withoutDDA   bool
		wantStable   string
	}{
		{
			name:         "completed install",
			operationID:  testAddonInstallOperationID,
			desiredState: managedAgentInstallationDesiredStateInstalled,
			taskState:    pbgo.TaskState_DONE,
			ddaConfigID:  testAddonInstallOperationID,
			wantStable:   testAddonInstallOperationID,
		},
		{
			name:         "completed install after promotion",
			operationID:  testAddonInstallOperationID,
			desiredState: managedAgentInstallationDesiredStateInstalled,
			taskState:    pbgo.TaskState_DONE,
			ddaConfigID:  "promoted-config",
			wantStable:   "promoted-config",
		},
		{
			name:         "completed install with authoritative empty config",
			operationID:  testAddonInstallOperationID,
			desiredState: managedAgentInstallationDesiredStateInstalled,
			taskState:    pbgo.TaskState_DONE,
			withoutDDA:   true,
		},
		{
			name:         "completed uninstall",
			operationID:  testAddonUninstallOperationID,
			desiredState: managedAgentInstallationDesiredStateAbsent,
			taskState:    pbgo.TaskState_DONE,
			ddaConfigID:  testAddonInstallOperationID,
		},
		{
			name:         "terminal error",
			operationID:  testAddonInstallOperationID,
			desiredState: managedAgentInstallationDesiredStateInstalled,
			taskState:    pbgo.TaskState_ERROR,
			ddaConfigID:  testAddonInstallOperationID,
			wantStable:   testAddonInstallOperationID,
		},
		{
			name:         "terminal invalid state",
			operationID:  testAddonInstallOperationID,
			desiredState: managedAgentInstallationDesiredStateInstalled,
			taskState:    pbgo.TaskState_INVALID_STATE,
			ddaConfigID:  testAddonInstallOperationID,
			wantStable:   testAddonInstallOperationID,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var objects []client.Object
			if !test.withoutDDA {
				objects = append(objects, testFleetManagedDatadogAgent(t, test.ddaConfigID))
			}
			initial := &pbgo.PackageState{
				Package:             packageDatadogOperator,
				StableConfigVersion: remoteconfig.InstallerStateUnknownConfigVersion,
				ProcessStates:       map[string]string{"agent": "running"},
			}
			daemon, kubeClient, rcClient := testManagedAgentInstallationDaemon([]*pbgo.PackageState{initial}, objects...)
			raw := testManagedAgentInstallationIntent(t, test.operationID, test.desiredState)
			putManagedAgentInstallationIntentConfigMap(t, kubeClient, raw)
			command := testManagedAgentInstallationCommand(t, test.operationID, test.desiredState)
			var taskErr error
			if test.taskState == pbgo.TaskState_ERROR || test.taskState == pbgo.TaskState_INVALID_STATE {
				taskErr = errors.New("persisted terminal failure")
			}
			require.NoError(t, daemon.writeManagedAgentInstallationState(context.Background(), managedAgentInstallationStateFromCommand(command, test.taskState, taskErr)))
			daemon.cache = &recordingCache{informer: &recordingInformer{}}
			daemon.managedAgentInstallationIntentsEnabled = true
			rcClient.stateHistory = nil
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.NoError(t, daemon.Start(ctx))

			require.Len(t, rcClient.stateHistory, 1, "startup must not publish config before its persisted task")
			require.Len(t, rcClient.stateHistory[0], 1)
			published := rcClient.stateHistory[0][0]
			assert.Equal(t, test.wantStable, published.GetStableConfigVersion())
			assert.Empty(t, published.GetExperimentConfigVersion())
			require.NotNil(t, published.GetTask())
			assert.Equal(t, test.operationID, published.GetTask().GetId())
			assert.Equal(t, test.taskState, published.GetTask().GetState())
			assert.Equal(t, map[string]string{"agent": "running"}, published.GetProcessStates())
			assert.Equal(t, remoteconfig.InstallerStateUnknownConfigVersion, initial.GetStableConfigVersion())
			assert.Nil(t, initial.GetTask(), "the previous snapshot must remain immutable")
		})
	}
}

func TestDaemonStartPreservesDisabledAndUnmanagedRehydration(t *testing.T) {
	t.Run("managed intents disabled", func(t *testing.T) {
		dda := testFleetManagedDatadogAgent(t, testAddonInstallOperationID)
		daemon, _, rcClient := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{
			Package:             packageDatadogOperator,
			StableConfigVersion: remoteconfig.InstallerStateUnknownConfigVersion,
		}}, dda)
		daemon.cache = &recordingCache{informer: &recordingInformer{}}
		daemon.managedAgentInstallationIntentsEnabled = false
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		require.NoError(t, daemon.Start(ctx))

		require.Len(t, rcClient.stateHistory, 1)
		assert.Equal(t, testAddonInstallOperationID, rcClient.stateHistory[0][0].GetStableConfigVersion())
		assert.Nil(t, rcClient.stateHistory[0][0].GetTask())
	})

	t.Run("unmanaged target", func(t *testing.T) {
		dda := testDDAObject()
		daemon, _, rcClient := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{
			Package:             packageDatadogOperator,
			StableConfigVersion: remoteconfig.InstallerStateUnknownConfigVersion,
		}}, dda)
		daemon.cache = &recordingCache{informer: &recordingInformer{}}
		daemon.managedAgentInstallationIntentsEnabled = true
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		require.NoError(t, daemon.Start(ctx))

		require.Len(t, rcClient.stateHistory, 1)
		assert.Equal(t, fleetUnmanagedConfigVersion, rcClient.stateHistory[0][0].GetStableConfigVersion())
		assert.Nil(t, rcClient.stateHistory[0][0].GetTask())
	})
}

func TestDaemonStartContinuesAfterManagedInstallationRehydrationFailure(t *testing.T) {
	stateConfigMap := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Namespace: managedAgentInstallationStateKey.Namespace,
		Name:      managedAgentInstallationStateKey.Name,
	}}
	daemon, _, rcClient := testManagedAgentInstallationDaemon(
		[]*pbgo.PackageState{{Package: packageDatadogOperator}},
		stateConfigMap,
	)
	daemon.cache = &recordingCache{informer: &recordingInformer{}}
	daemon.managedAgentInstallationIntentsEnabled = true
	daemon.managedAgentInstallationUpdates = make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.NoError(t, daemon.Start(ctx))
	assert.Empty(t, rcClient.stateHistory, "an unreadable persisted state must not publish DDA config without its task")
}

func TestDispatchRemoteAPIRequestRejectsExperiments(t *testing.T) {
	d, _ := testDaemon(nil)
	for _, method := range []string{
		methodStartDatadogAgentExperiment,
		methodStopDatadogAgentExperiment,
		methodPromoteDatadogAgentExperiment,
	} {
		t.Run(method, func(t *testing.T) {
			err := d.dispatchRemoteAPIRequest(context.Background(), remoteAPIRequest{Method: method})
			require.ErrorIs(t, err, errDatadogAgentExperimentsUnsupported)
		})
	}
	require.ErrorContains(t, d.dispatchRemoteAPIRequest(context.Background(), remoteAPIRequest{Method: "unknown/method"}), "unknown method")
}

func TestHandleConfigsReplacesSnapshot(t *testing.T) {
	d := &Daemon{configs: map[string]installerConfig{"stale": {ID: "stale"}}}
	configs := map[string]installerConfig{
		"path/to/config": {ID: "current"},
	}

	require.NoError(t, d.handleConfigs(context.Background(), configs))

	assert.Equal(t, map[string]installerConfig{"current": {ID: "current"}}, d.configs)
}

func TestRehydrateInstallerStateManagedInstallationPrerequisites(t *testing.T) {
	t.Run("no Remote Configuration client", func(t *testing.T) {
		d, _, _ := testManagedAgentInstallationDaemon(nil)
		d.rcClient = nil
		require.NoError(t, d.rehydrateInstallerState(context.Background()))
	})

	t.Run("missing API reader", func(t *testing.T) {
		d, _, _ := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{Package: packageDatadogOperator}})
		d.apiReader = nil
		require.ErrorContains(t, d.rehydrateInstallerState(context.Background()), "API reader is required")
	})
}

func TestRehydrateInstallerStateManagedInstallationValidation(t *testing.T) {
	t.Run("incomplete ownership", func(t *testing.T) {
		dda := testFleetManagedDatadogAgent(t, testAddonInstallOperationID)
		delete(dda.Labels, fleetManagedByLabel)
		daemon, _, _ := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{Package: packageDatadogOperator}}, dda)

		require.ErrorContains(t, daemon.rehydrateInstallerState(context.Background()), "incomplete or conflicting")
	})

	t.Run("different installation identity", func(t *testing.T) {
		dda := testFleetManagedDatadogAgent(t, testAddonInstallOperationID)
		dda.Labels[fleetTargetIDLabel] = "other-target"
		daemon, _, _ := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{Package: packageDatadogOperator}}, dda)

		require.ErrorContains(t, daemon.rehydrateInstallerState(context.Background()), "different managed target")
	})

	t.Run("list failure", func(t *testing.T) {
		daemon, kubeClient, _ := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{Package: packageDatadogOperator}})
		daemon.apiReader = &managedAgentInstallationFaultClient{
			Client: kubeClient,
			listError: func(list client.ObjectList) error {
				if _, ok := list.(*v2alpha1.DatadogAgentList); ok {
					return errors.New("DatadogAgent list failed")
				}
				return nil
			},
		}

		require.ErrorContains(t, daemon.rehydrateInstallerState(context.Background()), "DatadogAgent list failed")
	})
}

// --- handleTask state-transition tests ---

func testDaemonFull(dda *v2alpha1.DatadogAgent, rcState []*pbgo.PackageState) (*Daemon, client.Client, *mockRCClient) {
	d, c := testDaemon(dda)
	rc := &mockRCClient{state: rcState}
	d.rcClient = rc
	return d, c, rc
}

func TestHandleTask_RejectsExperimentMethods(t *testing.T) {
	rc := []*pbgo.PackageState{{Package: "datadog-operator", StableConfigVersion: "0.0.1"}}
	d, kubeClient, m := testDaemonFull(testDDAObject(), rc)
	req := testExperimentTaskRequest()
	req.ExpectedState = expectedState{StableConfig: "0.0.1"}
	err := d.handleTask(context.Background(), req)
	require.ErrorIs(t, err, errDatadogAgentExperimentsUnsupported)
	require.NotNil(t, m.state[0].Task)
	assert.Equal(t, req.ID, m.state[0].Task.Id)
	assert.Equal(t, pbgo.TaskState_ERROR, m.state[0].Task.State)
	assert.Equal(t, "0.0.1", m.state[0].StableConfigVersion)
	got := &v2alpha1.DatadogAgent{}
	require.NoError(t, kubeClient.Get(context.Background(), testDDANSN, got))
	assert.Empty(t, got.Annotations)
}

func TestHandleTask_Error(t *testing.T) {
	rc := []*pbgo.PackageState{{Package: "datadog-operator", StableConfigVersion: "0.0.1"}}
	d, _, m := testDaemonFull(testDDAObject(), rc)
	req := testExperimentTaskRequest()
	req.Method = "unknown/method"
	req.ExpectedState = expectedState{StableConfig: "0.0.1"}
	err := d.handleTask(context.Background(), req)
	require.Error(t, err)
	require.NotNil(t, m.state[0].Task)
	assert.Equal(t, pbgo.TaskState_ERROR, m.state[0].Task.State)
	require.NotNil(t, m.state[0].Task.Error)
}

func TestHandleTask_InvalidState(t *testing.T) {
	rc := []*pbgo.PackageState{{Package: "datadog-operator", StableConfigVersion: "0.0.1"}}
	d, _, m := testDaemonFull(testDDAObject(), rc)
	req := testExperimentTaskRequest()
	req.ExpectedState = expectedState{StableConfig: "wrong-version"}
	err := d.handleTask(context.Background(), req)
	require.Error(t, err)
	require.NotNil(t, m.state[0].Task)
	assert.Equal(t, pbgo.TaskState_INVALID_STATE, m.state[0].Task.State)
}

func TestHandleTask_ManagedAgentInstallationBusyPreservesTaskState(t *testing.T) {
	managedTask := &pbgo.PackageStateTask{Id: "managed-install", State: pbgo.TaskState_RUNNING}
	rc := []*pbgo.PackageState{{
		Package:             packageDatadogOperator,
		StableConfigVersion: "managed-install",
		Task:                managedTask,
	}}
	d, _, state := testDaemonFull(testDDAObject(), rc)
	d.managedAgentInstallationTaskReserved = true

	err := d.handleTask(context.Background(), testExperimentTaskRequest())

	require.ErrorContains(t, err, "managed Agent installation transition is already in progress")
	require.NotNil(t, state.state[0].Task)
	assert.Equal(t, managedTask.Id, state.state[0].Task.Id)
	assert.Equal(t, managedTask.State, state.state[0].Task.State)
}

// TestRehydrateInstallerState_NoDDA is a no-op: no DDAs in the cluster means
// nothing to rehydrate. The installer state is left as-is.
func TestRehydrateInstallerState_NoDDA(t *testing.T) {
	d, _ := testDaemon(nil)
	rc := &mockRCClient{state: []*pbgo.PackageState{{
		Package:             packageDatadogOperator,
		StableVersion:       "v1.27.0",
		StableConfigVersion: "stable",
	}}}
	d.rcClient = rc

	require.NoError(t, d.rehydrateInstallerState(context.Background()))

	stable, experiment := d.getPackageConfigVersions(packageDatadogOperator)
	assert.Equal(t, "stable", stable)
	assert.Empty(t, experiment)
}

func TestRehydrateInstallerState_ManagedInstallationStates(t *testing.T) {
	for _, test := range []struct {
		name       string
		state      string
		wantStable string
	}{
		{name: "ready", state: fleetManagedAgentInstallationStateReady, wantStable: testAddonInstallOperationID},
		{name: "partial", state: fleetManagedAgentInstallationStatePartial, wantStable: fleetPartialConfigVersionPrefix + testAddonInstallOperationID},
	} {
		t.Run(test.name, func(t *testing.T) {
			dda := testFleetManagedDatadogAgent(t, testAddonInstallOperationID)
			dda.Labels[fleetManagedAgentInstallationStateLabel] = test.state
			d, _, _ := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{
				Package:             packageDatadogOperator,
				StableConfigVersion: remoteconfig.InstallerStateUnknownConfigVersion,
			}}, dda)

			require.NoError(t, d.rehydrateInstallerState(context.Background()))

			stable, experiment := d.getPackageConfigVersions(packageDatadogOperator)
			assert.Equal(t, test.wantStable, stable)
			assert.Empty(t, experiment)
		})
	}
}

func TestRehydrateInstallerState_ManagedInstallationRecognizesUnmanagedTarget(t *testing.T) {
	d, _, _ := testManagedAgentInstallationDaemon([]*pbgo.PackageState{{
		Package:             packageDatadogOperator,
		StableConfigVersion: remoteconfig.InstallerStateUnknownConfigVersion,
	}}, testDDAObject())

	require.NoError(t, d.rehydrateInstallerState(context.Background()))

	stable, experiment := d.getPackageConfigVersions(packageDatadogOperator)
	assert.Equal(t, fleetUnmanagedConfigVersion, stable)
	assert.Empty(t, experiment)
}

// --- handleTask lock-scope and precedence tests ---

func TestHandleTask_StaleTaskReportedAsInvalidState(t *testing.T) {
	rc := []*pbgo.PackageState{{Package: "datadog-operator", StableConfigVersion: "0.0.1"}}
	d, _, m := testDaemonFull(testDDAObject(), rc)

	req := testExperimentTaskRequest()
	req.ExpectedState = expectedState{StableConfig: "wrong-version"}

	err := d.handleTask(context.Background(), req)

	require.Error(t, err)
	require.NotErrorIs(t, err, errDatadogAgentExperimentsUnsupported)
	require.NotNil(t, m.state[0].Task)
	assert.Equal(t, pbgo.TaskState_INVALID_STATE, m.state[0].Task.State)
}

func testConflictErr() error {
	return apierrors.NewConflict(schema.GroupResource{Group: v2alpha1.GroupVersion.Group, Resource: "datadogagents"}, testDDANSN.Name, errors.New("conflict"))
}

func TestIsRetryable_ConflictIsRetryable(t *testing.T) {
	assert.True(t, isRetryable(testConflictErr()))
}
