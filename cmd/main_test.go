// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package main

import (
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/DataDog/datadog-operator/pkg/secrets/resolver"
	"github.com/go-logr/zapr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/DataDog/datadog-operator/pkg/fleet"
	"github.com/DataDog/datadog-operator/pkg/secrets"
)

func TestOperatorManagedAgentInstallationEnabled(t *testing.T) {
	identity := fleet.NewEKSManagedAgentInstallationIdentity(
		"123e4567-e89b-42d3-a456-426614174000",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	)
	identityMissingTargetHash := fleet.NewEKSManagedAgentInstallationIdentity(identity.InstallationID(), "")
	tests := []struct {
		name                                string
		identity                            fleet.ManagedAgentInstallationIdentity
		remoteConfigEnabled                 bool
		remoteUpdatesEnabled                bool
		datadogAgentEnabled                 bool
		managedAgentInstallationFlagEnabled bool
		profileEnabled                      bool
		controllerRevisionsEnabled          bool
		want                                bool
	}{
		{name: "all requirements", identity: identity, managedAgentInstallationFlagEnabled: true, remoteConfigEnabled: true, remoteUpdatesEnabled: true, datadogAgentEnabled: true, profileEnabled: true, controllerRevisionsEnabled: true, want: true},
		{name: "missing identity", managedAgentInstallationFlagEnabled: true, remoteConfigEnabled: true, remoteUpdatesEnabled: true, datadogAgentEnabled: true, profileEnabled: true, controllerRevisionsEnabled: true},
		{name: "incomplete identity", identity: identityMissingTargetHash, managedAgentInstallationFlagEnabled: true, remoteConfigEnabled: true, remoteUpdatesEnabled: true, datadogAgentEnabled: true, profileEnabled: true, controllerRevisionsEnabled: true},
		{name: "managed Agent installation flag disabled", identity: identity, remoteConfigEnabled: true, remoteUpdatesEnabled: true, datadogAgentEnabled: true, profileEnabled: true, controllerRevisionsEnabled: true},
		{name: "remote config disabled", identity: identity, managedAgentInstallationFlagEnabled: true, remoteUpdatesEnabled: true, datadogAgentEnabled: true, profileEnabled: true, controllerRevisionsEnabled: true},
		{name: "remote updates disabled", identity: identity, managedAgentInstallationFlagEnabled: true, remoteConfigEnabled: true, datadogAgentEnabled: true, profileEnabled: true, controllerRevisionsEnabled: true},
		{name: "DatadogAgent controller disabled", identity: identity, managedAgentInstallationFlagEnabled: true, remoteConfigEnabled: true, remoteUpdatesEnabled: true, profileEnabled: true, controllerRevisionsEnabled: true},
		{name: "profile controller disabled", identity: identity, managedAgentInstallationFlagEnabled: true, remoteConfigEnabled: true, remoteUpdatesEnabled: true, datadogAgentEnabled: true, controllerRevisionsEnabled: true},
		{name: "controller revisions disabled", identity: identity, managedAgentInstallationFlagEnabled: true, remoteConfigEnabled: true, remoteUpdatesEnabled: true, datadogAgentEnabled: true, profileEnabled: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := options{
				managedAgentInstallationEnabled: tt.managedAgentInstallationFlagEnabled,
				remoteConfigEnabled:             tt.remoteConfigEnabled,
				remoteUpdatesEnabled:            tt.remoteUpdatesEnabled,
				datadogAgentEnabled:             tt.datadogAgentEnabled,
				datadogAgentProfileEnabled:      tt.profileEnabled,
				createControllerRevisions:       tt.controllerRevisionsEnabled,
			}
			require.Equal(t, tt.want, opts.operatorManagedAgentInstallationEnabled(tt.identity))
		})
	}
}

func TestOptionsParse_DefaultDataPlaneLinuxEnabled(t *testing.T) {
	resetCommandLine(t)

	var opts options
	opts.Parse()

	require.False(t, opts.defaultDataPlaneLinuxEnabled)
}

func TestOptionsParse_EnvOverridesDefaults(t *testing.T) {
	resetCommandLine(t)
	t.Setenv("DD_METRICS_ADDR", ":9090")
	t.Setenv("DD_METRICS_SECURE", "true")
	t.Setenv("DD_PROFILING_ENABLED", "true")
	t.Setenv("DD_PPROF_ENABLED", "true")
	t.Setenv("DD_LEADER_ELECTION_ENABLED", "false")
	t.Setenv("DD_LEADER_ELECTION_LEASE_DURATION", "90s")
	t.Setenv("DD_SUPPORT_CILIUM", "true")
	t.Setenv("DD_MONITOR_CONTROLLER_ENABLED", "true")
	t.Setenv("DD_MAXIMUM_GOROUTINES", "123")
	t.Setenv("DD_GENERIC_RESOURCE_MAX_CONCURRENT_RECONCILES", "7")
	t.Setenv("DD_GENERIC_RESOURCE_REQUEUE_PERIOD", "5m")
	t.Setenv("DD_RESOURCE_SECRET_REFERENCES_ENABLED", "true")
	t.Setenv("DD_BYOC_CLUSTER_CONTROLLER_ENABLED", "true")
	t.Setenv("DD_UNTAINT_CONTROLLER_WAIT_FOR_CSI_DRIVER", "true")
	t.Setenv("DD_CREATE_CONTROLLER_REVISIONS", "true")
	t.Setenv("DD_MANAGED_AGENT_INSTALLATION_ENABLED", "true")
	t.Setenv("DD_DEFAULT_DATA_PLANE_LINUX_ENABLED", "true")

	var opts options
	opts.Parse()

	require.Equal(t, ":9090", opts.metricsAddr)
	require.True(t, opts.secureMetrics)
	require.True(t, opts.profilingEnabled)
	require.True(t, opts.pprofActive)
	require.False(t, opts.enableLeaderElection)
	require.Equal(t, 90*time.Second, opts.leaderElectionLeaseDuration)
	require.True(t, opts.supportCilium)
	require.True(t, opts.datadogMonitorEnabled)
	require.Equal(t, 123, opts.maximumGoroutines)
	require.Equal(t, 7, opts.datadogGenericResourceMaxWorkers)
	require.Equal(t, 5*time.Minute, opts.datadogGenericResourceRequeuePeriod)
	require.True(t, opts.resourceSecretReferencesEnabled)
	require.True(t, opts.datadogBYOCClusterEnabled)
	require.True(t, opts.untaintControllerWaitForCSIDriver)
	require.True(t, opts.createControllerRevisions)
	require.True(t, opts.managedAgentInstallationEnabled)
	require.True(t, opts.defaultDataPlaneLinuxEnabled)
}

func TestOptionsParse_CLIOverridesEnv(t *testing.T) {
	resetCommandLine(t,
		"-metrics-addr=:7070",
		"-metrics-secure=false",
		"-datadogMonitorEnabled=false",
		"-maximumGoroutines=456",
		"-datadogGenericResourceMaxConcurrentReconciles=9",
		"-datadogGenericResourceRequeuePeriod=2m30s",
		"-resourceSecretReferencesEnabled=false",
		"-leader-election-lease-duration=2m",
		"-untaintControllerWaitForCSIDriver=false",
		"-defaultDataPlaneLinuxEnabled=false",
	)
	t.Setenv("DD_METRICS_ADDR", ":9090")
	t.Setenv("DD_METRICS_SECURE", "true")
	t.Setenv("DD_MONITOR_CONTROLLER_ENABLED", "true")
	t.Setenv("DD_MAXIMUM_GOROUTINES", "123")
	t.Setenv("DD_GENERIC_RESOURCE_MAX_CONCURRENT_RECONCILES", "7")
	t.Setenv("DD_GENERIC_RESOURCE_REQUEUE_PERIOD", "5m")
	t.Setenv("DD_RESOURCE_SECRET_REFERENCES_ENABLED", "true")
	t.Setenv("DD_LEADER_ELECTION_LEASE_DURATION", "90s")
	t.Setenv("DD_UNTAINT_CONTROLLER_WAIT_FOR_CSI_DRIVER", "true")
	t.Setenv("DD_DEFAULT_DATA_PLANE_LINUX_ENABLED", "true")

	var opts options
	opts.Parse()

	require.Equal(t, ":7070", opts.metricsAddr)
	require.False(t, opts.secureMetrics)
	require.False(t, opts.datadogMonitorEnabled)
	require.Equal(t, 456, opts.maximumGoroutines)
	require.Equal(t, 9, opts.datadogGenericResourceMaxWorkers)
	require.False(t, opts.resourceSecretReferencesEnabled)
	require.Equal(t, 150*time.Second, opts.datadogGenericResourceRequeuePeriod)
	require.Equal(t, 2*time.Minute, opts.leaderElectionLeaseDuration)
	require.False(t, opts.untaintControllerWaitForCSIDriver)
	require.False(t, opts.defaultDataPlaneLinuxEnabled)
}

func TestOptionsParse_SecretBackendSGC(t *testing.T) {
	resetCommandLine(t,
		"-secretBackendType=hashicorp.vault",
		`-secretBackendConfig={"vault_session":{"vault_auth_type":"kubernetes"}}`,
	)

	var opts options
	opts.Parse()

	require.Equal(t, "hashicorp.vault", opts.secretBackendType)
	require.JSONEq(t, `{"vault_session":{"vault_auth_type":"kubernetes"}}`, opts.secretBackendConfig)
	require.False(t, opts.resourceSecretReferencesEnabled, "secret references are off by default")
}

func TestParseSecretBackendConfig(t *testing.T) {
	config, err := parseSecretBackendConfig(`{"vault_session":{"vault_auth_type":"kubernetes"}}`)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"vault_session": map[string]any{"vault_auth_type": "kubernetes"},
	}, config)

	_, err = parseSecretBackendConfig("not-json")
	require.Error(t, err)
}

func resetSecretBackend() {
	secrets.SetSecretBackendCommand("")
	secrets.SetSecretBackendArgs(nil)
	secrets.SetSecretBackendType("")
	secrets.SetSecretBackendConfig(map[string]any{})
}

func TestConfigureSecretBackend(t *testing.T) {
	resetSecretBackend()
	t.Cleanup(resetSecretBackend)

	require.NoError(t, configureSecretBackend(&options{}))
	require.NoError(t, configureSecretBackend(&options{
		secretBackendType:   "hashicorp.vault",
		secretBackendConfig: `{"vault_session":{"vault_auth_type":"kubernetes"}}`,
	}))

	resetSecretBackend()
	require.Error(t, configureSecretBackend(&options{secretBackendConfig: "not-json"}))

	resetSecretBackend()
	require.Error(t, configureSecretBackend(&options{
		secretBackendType:   "hashicorp.vault",
		secretBackendConfig: "not-json",
	}))
	_, err := secrets.NewSecretBackend().Decrypt([]string{"ENC[vault://test]"})
	require.EqualError(t, err, "secret backend command not configured")
}

func TestNewGenericResourceSecretResolver(t *testing.T) {
	resetSecretBackend()
	t.Cleanup(resetSecretBackend)
	enabled := &options{datadogGenericResourceEnabled: true, resourceSecretReferencesEnabled: true}
	ref := `{"v": "ENC[ns/s;k]"}`

	require.Nil(t, newGenericResourceSecretResolver(&options{resourceSecretReferencesEnabled: true}, nil, resolver.Access{}), "nil when the controller is disabled")

	_, err := newGenericResourceSecretResolver(&options{datadogGenericResourceEnabled: true}, nil, resolver.Access{}).ResolveJSON("ns", ref)
	require.EqualError(t, err, "unable to resolve secret references: secret references in resources are not enabled on the Operator")

	_, err = newGenericResourceSecretResolver(enabled, errors.New("SENSITIVE config"), resolver.Access{}).ResolveJSON("ns", ref)
	require.EqualError(t, err, "unable to resolve secret references: invalid secret configuration")
	require.EqualError(t, resolver.Cause(err), "SENSITIVE config")

	_, err = newGenericResourceSecretResolver(enabled, nil, resolver.Access{}).ResolveJSON("ns", ref)
	require.EqualError(t, err, "unable to resolve secret references: no secret backend is configured")

	require.NoError(t, configureSecretBackend(&options{secretBackendType: "k8s.secrets"}))
	access, err := resolver.NewAccess("k8s.secrets", "", nil)
	require.NoError(t, err)
	_, err = newGenericResourceSecretResolver(enabled, nil, access).ResolveJSON("ns", `{"v": "ENC[other/s;k]"}`)
	require.ErrorIs(t, err, resolver.ErrDenied)
}

func TestSplitNamespaces(t *testing.T) {
	assert.Nil(t, splitNamespaces(""))
	assert.Equal(t, []string{"team-a", "shared"}, splitNamespaces("team-a, shared"))
	assert.Equal(t, []string{"a", "", "b"}, splitNamespaces("a,,b"), "empty entries are kept so NewAccess reports them")
}

func TestOptionsParse_InvalidEnvLeavesDefault(t *testing.T) {
	resetCommandLine(t)
	t.Setenv("DD_MAXIMUM_GOROUTINES", "not-an-int")
	t.Setenv("DD_GENERIC_RESOURCE_MAX_CONCURRENT_RECONCILES", "not-an-int")
	t.Setenv("DD_GENERIC_RESOURCE_REQUEUE_PERIOD", "120")
	t.Setenv("DD_LEADER_ELECTION_LEASE_DURATION", "not-a-duration")
	t.Setenv("DD_MONITOR_CONTROLLER_ENABLED", "not-a-boolean-meaning-string")
	t.Setenv("DD_DEFAULT_DATA_PLANE_LINUX_ENABLED", "not-a-boolean-meaning-string")

	var opts options
	opts.Parse()

	require.Equal(t, defaultMaximumGoroutines, opts.maximumGoroutines)
	require.Equal(t, defaultDatadogGenericResourceMaxConcurrentReconciles, opts.datadogGenericResourceMaxWorkers)
	require.Equal(t, defaultDatadogGenericResourceRequeuePeriod, opts.datadogGenericResourceRequeuePeriod)
	require.Equal(t, 60*time.Second, opts.leaderElectionLeaseDuration)
	require.False(t, opts.datadogMonitorEnabled)
	require.False(t, opts.defaultDataPlaneLinuxEnabled)
}

func resetCommandLine(t *testing.T, args ...string) {
	t.Helper()

	previousCommandLine := flag.CommandLine
	previousArgs := os.Args
	flag.CommandLine = flag.NewFlagSet(t.Name(), flag.ContinueOnError)
	flag.CommandLine.SetOutput(io.Discard)
	os.Args = append([]string{t.Name()}, args...)

	t.Cleanup(func() {
		flag.CommandLine = previousCommandLine
		os.Args = previousArgs
	})
}

func TestGoroutinesNumberHealthzCheck_LogsOnceOnFailureAndRecovery(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	logger := zapr.NewLogger(zap.New(core))

	max := 0 // there is always at least 1 goroutine, so this forces a failure
	check := newGoroutinesNumberHealthzCheck(logger, &max)

	err := check(nil)
	require.Error(t, err)
	require.Len(t, logs.FilterMessage("healthz check entering failing state").All(), 1)

	// Second failing probe should not emit another error log.
	err = check(nil)
	require.Error(t, err)
	require.Len(t, logs.FilterMessage("healthz check entering failing state").All(), 1)

	// Recover and ensure we log recovery once.
	max = 400
	require.NoError(t, check(&http.Request{}))
	require.Len(t, logs.FilterMessage("healthz check recovered").All(), 1)

	// Second success should not emit another recovery log.
	require.NoError(t, check(nil))
	require.Len(t, logs.FilterMessage("healthz check recovered").All(), 1)
}

func TestGoroutinesNumberHealthzCheck_ConcurrentCallsLogSingleFailure(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	logger := zapr.NewLogger(zap.New(core))

	max := 0
	check := newGoroutinesNumberHealthzCheck(logger, &max)

	const callers = 25
	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			_ = check(nil)
		}()
	}
	wg.Wait()

	require.Len(t, logs.FilterMessage("healthz check entering failing state").All(), 1)
}

func TestCustomSetupLoggingLevelChangesAtRuntime(t *testing.T) {
	// customSetupLogging binds its flags on flag.CommandLine.
	originalCommandLine := flag.CommandLine
	flag.CommandLine = flag.NewFlagSet(t.Name(), flag.ContinueOnError)
	t.Cleanup(func() { flag.CommandLine = originalCommandLine })

	level, err := customSetupLogging(zapcore.InfoLevel, "json")
	require.NoError(t, err)

	logger := ctrl.Log.WithName("test")
	require.True(t, logger.V(0).Enabled())
	require.False(t, logger.V(1).Enabled())

	level.SetLevel(zapcore.DebugLevel)
	require.True(t, logger.V(1).Enabled())
	require.False(t, logger.V(2).Enabled())

	level.SetLevel(zapcore.DebugLevel - 1)
	require.True(t, logger.V(2).Enabled())

	level.SetLevel(zapcore.InfoLevel)
	require.False(t, logger.V(1).Enabled())
}
