// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DataDog/dd-trace-go/v2/ddtrace/tracer"
	"github.com/DataDog/dd-trace-go/v2/profiler"
	"github.com/go-logr/logr"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	storagev1 "k8s.io/api/storage/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	apimversion "k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	kubeclientset "k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	"k8s.io/klog/v2"
	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	ctrlzap "sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller"
	ddgr "github.com/DataDog/datadog-operator/internal/controller/datadoggenericresource"
	"github.com/DataDog/datadog-operator/internal/controller/metrics"
	"github.com/DataDog/datadog-operator/pkg/config"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/controller/debug"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/metadata"
	"github.com/DataDog/datadog-operator/pkg/flare"
	"github.com/DataDog/datadog-operator/pkg/flare/remoteflare"
	"github.com/DataDog/datadog-operator/pkg/fleet"
	"github.com/DataDog/datadog-operator/pkg/introspection"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/remoteconfig"
	"github.com/DataDog/datadog-operator/pkg/secrets"
	"github.com/DataDog/datadog-operator/pkg/secrets/resolver"
	"github.com/DataDog/datadog-operator/pkg/trace"
	"github.com/DataDog/datadog-operator/pkg/utils"
	"github.com/DataDog/datadog-operator/pkg/version"

	_ "k8s.io/client-go/plugin/pkg/client/auth/gcp"
	//nolint:gci // Keep the scaffold marker in its own import section.
	// +kubebuilder:scaffold:imports
)

const (
	defaultMaximumGoroutines                             = 500
	defaultDatadogMonitorMaxConcurrentReconciles         = 1
	defaultDatadogMonitorRequeuePeriod                   = 60 * time.Second
	defaultDatadogGenericResourceMaxConcurrentReconciles = 1
	defaultDatadogGenericResourceRequeuePeriod           = 60 * time.Second
	defaultSecretCacheTTL                                = 5 * time.Minute
	defaultComponentHealthSnapshotInterval               = 60 * time.Second
	defaultComponentHealthResolveGracePeriod             = 5 * time.Minute
	podNamespaceEnvVar                                   = "POD_NAMESPACE"
)

var (
	scheme      = runtime.NewScheme()
	setupLog    = ctrl.Log.WithName("setup")
	metadataLog = ctrl.Log.WithName("metadata")
)

func init() {
	klog.SetLogger(ctrl.Log.WithName("klog"))

	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(apiregistrationv1.AddToScheme(scheme))

	utilruntime.Must(datadoghqv1alpha1.AddToScheme(scheme))
	utilruntime.Must(datadoghqv2alpha1.AddToScheme(scheme))
	utilruntime.Must(apiextensionsv1.AddToScheme(scheme))
	utilruntime.Must(storagev1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// stringSlice implements flag.Value
type stringSlice []string

func (ss *stringSlice) String() string {
	return fmt.Sprintf("%s", *ss)
}

func (ss *stringSlice) Set(value string) error {
	*ss = strings.Split(value, " ")
	return nil
}

type options struct {
	// Observability options
	metricsAddr      string
	secureMetrics    bool
	profilingEnabled bool
	tracingEnabled   bool
	logLevel         *zapcore.Level
	logEncoder       string
	printVersion     bool
	versionFormat    string
	pprofActive      bool

	// Leader Election options
	enableLeaderElection        bool
	leaderElectionLeaseDuration time.Duration

	// Controllers options
	supportCilium                       bool
	datadogAgentEnabled                 bool
	createControllerRevisions           bool
	datadogMonitorEnabled               bool
	datadogMonitorMaxWorkers            int
	datadogMonitorRequeuePeriod         time.Duration
	datadogSLOEnabled                   bool
	operatorMetricsEnabled              bool
	maximumGoroutines                   int
	introspectionEnabled                bool
	datadogAgentProfileEnabled          bool
	remoteConfigEnabled                 bool
	remoteUpdatesEnabled                bool
	managedAgentInstallationEnabled     bool
	datadogDashboardEnabled             bool
	datadogGenericResourceEnabled       bool
	datadogBYOCClusterEnabled           bool
	datadogGenericResourceMaxWorkers    int
	datadogGenericResourceRequeuePeriod time.Duration
	datadogCSIDriverEnabled             bool
	untaintControllerEnabled            bool
	untaintControllerWaitForCSIDriver   bool
	rolloutOnConfigMapChangeEnabled     bool
	defaultDataPlaneLinuxEnabled        bool
	componentHealthEnabled              bool
	componentHealthIntakeEnabled        bool
	componentHealthIntakeURL            string
	componentHealthSnapshotInterval     time.Duration
	componentHealthResolveGracePeriod   time.Duration

	// Secret Backend options
	secretBackendCommand  string
	secretBackendArgs     stringSlice
	secretBackendType     string
	secretBackendConfig   string
	secretRefreshInterval time.Duration

	// Secret references in resources
	resourceSecretReferencesEnabled bool
	secretAllowedNamespaces         string
	secretCacheTTL                  time.Duration
}

func (opts *options) Parse() {
	// Observability flags
	flag.StringVar(&opts.metricsAddr, "metrics-addr", ":8080", "The address the metric endpoint binds to.")
	flag.BoolVar(&opts.secureMetrics, "metrics-secure", false, "If true, the metrics endpoint is served securely via HTTPS. Use false to use HTTP instead.")
	flag.BoolVar(&opts.profilingEnabled, "profiling-enabled", false, "Enable Datadog profile in the Datadog Operator process.")
	flag.BoolVar(&opts.tracingEnabled, "tracing-enabled", false, "Enable Datadog APM tracing in the Datadog Operator process.")
	opts.logLevel = zap.LevelFlag("loglevel", zapcore.InfoLevel, "Set log level")
	flag.StringVar(&opts.logEncoder, "logEncoder", "json", "log encoding ('json' or 'console')")
	flag.BoolVar(&opts.printVersion, "version", false, "Print version and exit")
	flag.StringVar(&opts.versionFormat, "version-format", "text", "Format of the --version output: text or json")
	flag.BoolVar(&opts.pprofActive, "pprof", false, "Enable pprof endpoint")

	// Leader Election options flags
	flag.BoolVar(&opts.enableLeaderElection, "enable-leader-election", true,
		"Enable leader election for controller manager. Enabling this will ensure there is only one active controller manager.")
	flag.DurationVar(&opts.leaderElectionLeaseDuration, "leader-election-lease-duration", 60*time.Second, "Define LeaseDuration as well as RenewDeadline (leaseDuration / 2) and RetryPeriod (leaseDuration / 4)")

	// Custom flags
	flag.StringVar(&opts.secretBackendCommand, "secretBackendCommand", "", "Secret backend command")
	flag.Var(&opts.secretBackendArgs, "secretBackendArgs", "Space separated arguments of the secret backend command")
	flag.StringVar(&opts.secretBackendType, "secretBackendType", "", "Secret backend type for the embedded secret-generic-connector")
	flag.StringVar(&opts.secretBackendConfig, "secretBackendConfig", "", "JSON object of secret backend config for the secret-generic-connector")
	flag.DurationVar(&opts.secretRefreshInterval, "secretRefreshInterval", 0, "Interval for refreshing secrets from secret backend")
	flag.BoolVar(&opts.resourceSecretReferencesEnabled, "resourceSecretReferencesEnabled", false, "Resolve ENC[] secret references in resources such as DatadogGenericResource with the secret backend")
	flag.StringVar(&opts.secretAllowedNamespaces, "secretAllowedNamespaces", "", "Comma-separated namespaces whose Kubernetes Secrets any resource can reference, in addition to its own namespace (requires -secretBackendType=k8s.secrets without -secretBackendCommand)")
	flag.DurationVar(&opts.secretCacheTTL, "secretCacheTTL", defaultSecretCacheTTL, "How long resolved secret references are reused from memory, for example 5m (0 or less disables the cache)")
	flag.BoolVar(&opts.supportCilium, "supportCilium", false, "Support usage of Cilium network policies.")
	flag.BoolVar(&opts.datadogAgentEnabled, "datadogAgentEnabled", true, "Enable the DatadogAgent controller")
	flag.BoolVar(&opts.datadogMonitorEnabled, "datadogMonitorEnabled", false, "Enable the DatadogMonitor controller")
	flag.IntVar(&opts.datadogMonitorMaxWorkers, "datadogMonitorMaxConcurrentReconciles", defaultDatadogMonitorMaxConcurrentReconciles, "Maximum number of concurrent DatadogMonitor reconciles")
	flag.DurationVar(&opts.datadogMonitorRequeuePeriod, "datadogMonitorRequeuePeriod", defaultDatadogMonitorRequeuePeriod, "DatadogMonitor status polling requeue period, for example 5m")
	flag.BoolVar(&opts.datadogSLOEnabled, "datadogSLOEnabled", false, "Enable the DatadogSLO controller")
	flag.BoolVar(&opts.operatorMetricsEnabled, "operatorMetricsEnabled", true, "[DEPRECATED] No-op; the metrics forwarder has been removed. Flag retained to avoid startup failures and will be removed in a future release.")
	flag.IntVar(&opts.maximumGoroutines, "maximumGoroutines", defaultMaximumGoroutines, "Override health check threshold for maximum number of goroutines.")
	flag.BoolVar(&opts.introspectionEnabled, "introspectionEnabled", false, "Enable introspection (beta)")
	flag.BoolVar(&opts.datadogAgentProfileEnabled, "datadogAgentProfileEnabled", false, "Enable DatadogAgentProfile controller")
	flag.BoolVar(&opts.remoteConfigEnabled, "remoteConfigEnabled", false, "Enable RemoteConfig capabilities in the Operator (beta)")
	flag.BoolVar(&opts.remoteUpdatesEnabled, "remoteUpdatesEnabled", false, "Enable Remote Updates capabilities in the Operator (beta)")
	flag.BoolVar(&opts.managedAgentInstallationEnabled, "managedAgentInstallationEnabled", false, "Enable managed Agent installation intents")
	flag.BoolVar(&opts.datadogDashboardEnabled, "datadogDashboardEnabled", false, "Enable the DatadogDashboard controller")
	flag.BoolVar(&opts.datadogGenericResourceEnabled, "datadogGenericResourceEnabled", false, "Enable the DatadogGenericResource controller")
	flag.BoolVar(&opts.datadogBYOCClusterEnabled, "datadogBYOCClusterEnabled", false, "Enable the DatadogBYOCCluster controller")
	flag.IntVar(&opts.datadogGenericResourceMaxWorkers, "datadogGenericResourceMaxConcurrentReconciles", defaultDatadogGenericResourceMaxConcurrentReconciles, "Maximum number of concurrent DatadogGenericResource reconciles")
	flag.DurationVar(&opts.datadogGenericResourceRequeuePeriod, "datadogGenericResourceRequeuePeriod", defaultDatadogGenericResourceRequeuePeriod, "DatadogGenericResource status polling requeue period, for example 5m")
	flag.BoolVar(&opts.datadogCSIDriverEnabled, "datadogCSIDriverEnabled", false, "Enable the DatadogCSIDriver controller")
	flag.BoolVar(&opts.untaintControllerEnabled, "untaintControllerEnabled", false, "Enable the Untaint controller")
	flag.BoolVar(&opts.untaintControllerWaitForCSIDriver, "untaintControllerWaitForCSIDriver", false,
		"When true (requires --untaintControllerEnabled), the Untaint controller removes the startup taint only after both the node Agent and Datadog CSI node-server pods are Ready. Requires Pod watch coverage of CSI namespaces (DD_CSIDRIVER_WATCH_NAMESPACE).")
	flag.BoolVar(&opts.rolloutOnConfigMapChangeEnabled, "rolloutOnConfigMapChangeEnabled", true,
		"Automatically roll out Agent, Cluster Agent, Cluster Check Runner, and OTel Agent Gateway workloads when a ConfigMap referenced by their pod template changes content out-of-band")
	flag.BoolVar(&opts.defaultDataPlaneLinuxEnabled, "defaultDataPlaneLinuxEnabled", false, "Enable the Agent Data Plane by default on Linux")
	flag.BoolVar(&opts.componentHealthEnabled, "componentHealthEnabled", false,
		"Enable the ComponentHealth controller, which monitors the managed cluster-level components (cluster-agent, cluster-checks-runner) for Kubernetes health issues (OOMKills, crash loops, scheduling failures, image-pull failures) (beta). Retains Pod status in the cache, increasing the operator's memory usage.")
	flag.BoolVar(&opts.componentHealthIntakeEnabled, "componentHealthIntakeEnabled", false,
		"Requires --componentHealthEnabled. When set, the ComponentHealth controller reports current-state HealthReport snapshots to the Datadog agenthealth intake on a fixed cadence, instead of only logging them.")
	flag.DurationVar(&opts.componentHealthSnapshotInterval, "componentHealthSnapshotInterval", defaultComponentHealthSnapshotInterval,
		"Cadence at which the ComponentHealth controller emits current-state snapshots (log or intake), for example 60s.")
	flag.DurationVar(&opts.componentHealthResolveGracePeriod, "componentHealthResolveGracePeriod", defaultComponentHealthResolveGracePeriod,
		"How long a ComponentHealth issue must stay clear before a RESOLVED signal is emitted, debouncing a flapping component, for example 5m.")
	flag.StringVar(&opts.componentHealthIntakeURL, "componentHealthIntakeURL", "",
		"Override the full agenthealth intake URL the ComponentHealth controller POSTs to (including path, e.g. http://host:port/api/v2/agenthealth). Intended for testing/QA against a fakeintake; empty derives the URL from the configured site.")

	// DatadogAgentInternal
	flag.BoolVar(&opts.createControllerRevisions, "createControllerRevisions", false, "Enable creation of ControllerRevision snapshots on each DDA spec change")

	// Environment variable overrides applied before flag.Parse() so that
	// explicit CLI flags take precedence (default < env < CLI).
	applyEnvOptions([]envOption{
		stringEnv(&opts.metricsAddr, "DD_METRICS_ADDR"),
		boolEnv(&opts.secureMetrics, "DD_METRICS_SECURE"),
		boolEnv(&opts.profilingEnabled, "DD_PROFILING_ENABLED"),
		boolEnv(&opts.tracingEnabled, "DD_TRACING_ENABLED"),
		boolEnv(&opts.pprofActive, "DD_PPROF_ENABLED"),
		boolEnv(&opts.enableLeaderElection, "DD_LEADER_ELECTION_ENABLED"),
		durationEnv(&opts.leaderElectionLeaseDuration, "DD_LEADER_ELECTION_LEASE_DURATION"),
		boolEnv(&opts.supportCilium, "DD_SUPPORT_CILIUM"),
		boolEnv(&opts.datadogAgentEnabled, "DD_AGENT_CONTROLLER_ENABLED"),
		boolEnv(&opts.datadogMonitorEnabled, "DD_MONITOR_CONTROLLER_ENABLED"),
		intEnv(&opts.datadogMonitorMaxWorkers, "DD_MONITOR_MAX_CONCURRENT_RECONCILES"),
		durationEnv(&opts.datadogMonitorRequeuePeriod, "DD_MONITOR_REQUEUE_PERIOD"),
		boolEnv(&opts.datadogSLOEnabled, "DD_SLO_CONTROLLER_ENABLED"),
		boolEnv(&opts.operatorMetricsEnabled, "DD_OPERATOR_METRICS_ENABLED"),
		intEnv(&opts.maximumGoroutines, "DD_MAXIMUM_GOROUTINES"),
		boolEnv(&opts.introspectionEnabled, "DD_INTROSPECTION_ENABLED"),
		boolEnv(&opts.datadogAgentProfileEnabled, "DD_AGENT_PROFILE_CONTROLLER_ENABLED"),
		boolEnv(&opts.remoteConfigEnabled, "DD_REMOTE_CONFIG_ENABLED"),
		boolEnv(&opts.remoteUpdatesEnabled, "DD_REMOTE_UPDATES_ENABLED"),
		boolEnv(&opts.managedAgentInstallationEnabled, "DD_MANAGED_AGENT_INSTALLATION_ENABLED"),
		boolEnv(&opts.datadogDashboardEnabled, "DD_DASHBOARD_CONTROLLER_ENABLED"),
		boolEnv(&opts.datadogGenericResourceEnabled, "DD_GENERIC_RESOURCE_CONTROLLER_ENABLED"),
		intEnv(&opts.datadogGenericResourceMaxWorkers, "DD_GENERIC_RESOURCE_MAX_CONCURRENT_RECONCILES"),
		durationEnv(&opts.datadogGenericResourceRequeuePeriod, "DD_GENERIC_RESOURCE_REQUEUE_PERIOD"),
		boolEnv(&opts.resourceSecretReferencesEnabled, "DD_RESOURCE_SECRET_REFERENCES_ENABLED"),
		durationEnv(&opts.secretCacheTTL, "DD_SECRET_CACHE_TTL"),
		boolEnv(&opts.datadogBYOCClusterEnabled, "DD_BYOC_CLUSTER_CONTROLLER_ENABLED"),
		boolEnv(&opts.datadogCSIDriverEnabled, "DD_CSI_DRIVER_CONTROLLER_ENABLED"),
		boolEnv(&opts.untaintControllerEnabled, "DD_UNTAINT_CONTROLLER_ENABLED"),
		boolEnv(&opts.untaintControllerWaitForCSIDriver, "DD_UNTAINT_CONTROLLER_WAIT_FOR_CSI_DRIVER"),
		boolEnv(&opts.componentHealthEnabled, "DD_COMPONENT_HEALTH_ENABLED"),
		boolEnv(&opts.componentHealthIntakeEnabled, "DD_COMPONENT_HEALTH_INTAKE_ENABLED"),
		stringEnv(&opts.componentHealthIntakeURL, "DD_COMPONENT_HEALTH_INTAKE_URL"),
		durationEnv(&opts.componentHealthSnapshotInterval, "DD_COMPONENT_HEALTH_SNAPSHOT_INTERVAL"),
		durationEnv(&opts.componentHealthResolveGracePeriod, "DD_COMPONENT_HEALTH_RESOLVE_GRACE_PERIOD"),
		boolEnv(&opts.createControllerRevisions, "DD_CREATE_CONTROLLER_REVISIONS"),
		boolEnv(&opts.rolloutOnConfigMapChangeEnabled, "DD_ROLLOUT_ON_CONFIGMAP_CHANGE_ENABLED"),
		boolEnv(&opts.defaultDataPlaneLinuxEnabled, "DD_DEFAULT_DATA_PLANE_LINUX_ENABLED"),
	})

	// Parsing flags
	flag.Parse()

	// operatorMetricsEnabled is deprecated: the metrics forwarder has been removed.
	// The flag and env var are still accepted so existing deployments that set them
	// don't fail to start, but they no longer have any effect.
	operatorMetricsSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "operatorMetricsEnabled" {
			operatorMetricsSet = true
		}
	})
	if _, ok := os.LookupEnv("DD_OPERATOR_METRICS_ENABLED"); ok {
		operatorMetricsSet = true
	}
	if operatorMetricsSet {
		fmt.Fprintln(os.Stderr, "WARNING: --operatorMetricsEnabled / DD_OPERATOR_METRICS_ENABLED is deprecated and has no effect; the metrics forwarder has been removed")
	}
}

type envOption struct {
	name  string
	apply func(string) error
}

func applyEnvOptions(options []envOption) {
	for _, opt := range options {
		val, found := os.LookupEnv(opt.name)
		if !found {
			continue
		}
		if err := opt.apply(val); err != nil {
			fmt.Fprintf(os.Stderr, "ignoring invalid env var %s=%q: %v\n", opt.name, val, err)
		}
	}
}

func envOptionFor[T any](dst *T, envVar string, parse func(string) (T, error)) envOption {
	return envOption{
		name: envVar,
		apply: func(val string) error {
			parsed, err := parse(val)
			if err != nil {
				return err
			}
			*dst = parsed
			return nil
		},
	}
}

func boolEnv(dst *bool, envVar string) envOption {
	return envOptionFor(dst, envVar, strconv.ParseBool)
}

func stringEnv(dst *string, envVar string) envOption {
	return envOptionFor(dst, envVar, func(val string) (string, error) {
		return val, nil
	})
}

func intEnv(dst *int, envVar string) envOption {
	return envOptionFor(dst, envVar, strconv.Atoi)
}

func durationEnv(dst *time.Duration, envVar string) envOption {
	return envOptionFor(dst, envVar, time.ParseDuration)
}

// ddServiceName returns the service name reported to Datadog APM and profiling.
func ddServiceName() string {
	if svc := os.Getenv("DD_SERVICE"); svc != "" {
		return svc
	}
	return "datadog-operator"
}

func main() {
	var opts options
	opts.Parse()

	if err := run(&opts); err != nil {
		os.Exit(1)
	}

	os.Exit(0)
}

// run allow to use defer func() paradigm properly.
// do not use `os.Exit()` in this function
func run(opts *options) error {
	// Logging setup
	atomicLogLevel, logErr := customSetupLogging(*opts.logLevel, opts.logEncoder)
	if logErr != nil {
		return setupErrorf(setupLog, logErr, "Unable to setup the logger")
	}

	// Print version information
	if opts.printVersion {
		version.PrintVersionWriter(os.Stdout, opts.versionFormat)
		return nil
	}
	version.PrintVersionLogs(setupLog)

	if opts.untaintControllerWaitForCSIDriver && !opts.untaintControllerEnabled {
		return setupErrorf(setupLog, fmt.Errorf("invalid flags"), "--untaintControllerWaitForCSIDriver requires --untaintControllerEnabled=true")
	}

	// submits the maximum go routine setting as a metric
	metrics.MaxGoroutines.Set(float64(opts.maximumGoroutines))

	if opts.profilingEnabled {
		setupLog.Info("Starting datadog profiler")
		if err := profiler.Start(
			profiler.WithService(ddServiceName()),
			profiler.WithVersion(version.Version),
			profiler.WithProfileTypes(
				profiler.CPUProfile,
				profiler.HeapProfile,
				profiler.BlockProfile,
				profiler.MutexProfile,
				profiler.GoroutineProfile,
			),
		); err != nil {
			return setupErrorf(setupLog, err, "unable to start datadog profiler")
		}

		defer profiler.Stop()
	}

	if opts.tracingEnabled {
		setupLog.Info("Starting datadog APM tracer")
		if err := trace.Start(
			tracer.WithService(ddServiceName()),
			tracer.WithServiceVersion(version.Version),
		); err != nil {
			setupLog.Error(err, "Unable to start datadog APM tracer, continuing without tracing")
		} else {
			defer trace.Stop()
		}
	}

	// Dispatch CLI flags to each package
	secretBackendErr := configureSecretBackend(opts)
	if secretBackendErr != nil {
		msg := "Invalid -secretBackendConfig JSON, secret backend disabled"
		if opts.datadogGenericResourceEnabled && opts.resourceSecretReferencesEnabled {
			msg += "; DatadogGenericResource secret references will fail"
		}
		setupLog.Error(secretBackendErr, msg)
	}
	secretAccess, secretAccessErr := resolver.NewAccess(opts.secretBackendType, opts.secretBackendCommand, splitNamespaces(opts.secretAllowedNamespaces))
	if secretAccessErr != nil {
		msg := "Invalid -secretAllowedNamespaces"
		if opts.datadogGenericResourceEnabled && opts.resourceSecretReferencesEnabled {
			msg += "; DatadogGenericResource secret references will fail"
		}
		setupLog.Error(secretAccessErr, msg)
	}

	renewDeadline := opts.leaderElectionLeaseDuration / 2
	retryPeriod := opts.leaderElectionLeaseDuration / 4

	metricsServerOptions := metricsserver.Options{
		BindAddress:   opts.metricsAddr,
		SecureServing: opts.secureMetrics,
		ExtraHandlers: debug.GetExtraMetricHandlers(opts.pprofActive),
	}

	if opts.secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	var (
		managedAgentInstallationIdentity  fleet.ManagedAgentInstallationIdentity
		managedAgentInstallationEnabled   bool
		managedAgentInstallationNamespace string
	)
	if opts.remoteConfigEnabled {
		var identityErr error
		managedAgentInstallationIdentity, identityErr = fleet.ManagedAgentInstallationIdentityFromEnvironment()
		if identityErr != nil {
			setupLog.Error(identityErr, "Managed Agent installation identity is invalid; managed Agent installation support is disabled")
			managedAgentInstallationIdentity = fleet.ManagedAgentInstallationIdentity{}
		} else {
			setupLog.Info("Configured managed Agent installation identity", "provider", managedAgentInstallationIdentity.Provider(), "enabled", managedAgentInstallationIdentity.Configured())
		}
		managedAgentInstallationEnabled = opts.operatorManagedAgentInstallationEnabled(managedAgentInstallationIdentity)
		if !managedAgentInstallationEnabled {
			if managedAgentInstallationIdentity.Configured() {
				setupLog.Info("Managed Agent installation support is disabled because its feature flag or a required Operator controller is not enabled", "provider", managedAgentInstallationIdentity.Provider())
			}
			managedAgentInstallationIdentity = fleet.ManagedAgentInstallationIdentity{}
		} else {
			managedAgentInstallationNamespace = strings.TrimSpace(os.Getenv(podNamespaceEnvVar))
			if managedAgentInstallationNamespace == "" {
				return setupErrorf(setupLog, fmt.Errorf("%s is empty", podNamespaceEnvVar), "Unable to configure managed Agent installation namespace")
			}
		}
	}

	restConfig := ctrl.GetConfigOrDie()
	restConfig.UserAgent = "datadog-operator/" + version.Version
	if trace.Enabled() {
		restConfig.Wrap(trace.WrapTransport)
	}
	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                     scheme,
		Metrics:                    metricsServerOptions,
		HealthProbeBindAddress:     ":8081",
		LeaderElection:             opts.enableLeaderElection,
		LeaderElectionID:           "datadog-operator-lock",
		LeaderElectionResourceLock: resourcelock.LeasesResourceLock,
		LeaseDuration:              &opts.leaderElectionLeaseDuration,
		RenewDeadline:              &renewDeadline,
		RetryPeriod:                &retryPeriod,
		Cache: config.CacheOptions(setupLog, config.WatchOptions{
			DatadogAgentEnabled:               opts.datadogAgentEnabled,
			DatadogMonitorEnabled:             opts.datadogMonitorEnabled,
			DatadogSLOEnabled:                 opts.datadogSLOEnabled,
			DatadogAgentProfileEnabled:        opts.datadogAgentProfileEnabled,
			IntrospectionEnabled:              opts.introspectionEnabled,
			DatadogDashboardEnabled:           opts.datadogDashboardEnabled,
			DatadogGenericResourceEnabled:     opts.datadogGenericResourceEnabled,
			DatadogBYOCClusterEnabled:         opts.datadogBYOCClusterEnabled,
			DatadogCSIDriverEnabled:           opts.datadogCSIDriverEnabled,
			UntaintControllerEnabled:          opts.untaintControllerEnabled,
			UntaintControllerWaitForCSIDriver: opts.untaintControllerWaitForCSIDriver,
			ManagedAgentInstallationEnabled:   managedAgentInstallationEnabled,
			ManagedAgentInstallationNamespace: managedAgentInstallationNamespace,
			ComponentHealthEnabled:            opts.componentHealthEnabled,
		}),
		// UsePriorityQueue makes all controllers use the priority queue, which
		// directly registers workqueue metrics into controller-runtime's metrics
		// registry (ctrlmetrics.Registry) rather than routing them through the
		// global workqueue.SetProvider() call. This is necessary because
		// k8s.io/kube-aggregator (transitively via k8s.io/component-base) wins
		// the sync.Once in SetProvider, routing standard workqueue metrics to the
		// k8s legacy registry instead of controller-runtime's registry.
		Controller: ctrlconfig.Controller{
			UsePriorityQueue: new(true),
		},
	})
	if err != nil {
		return setupErrorf(setupLog, err, "Unable to start manager")

	}

	// Get call on a cached client initializes informer which requires list and watch permissions.
	// If RBAC restricts list and watch permissions, the informer will log errors and may cause crash loops.
	// Reader interface as returned from mgr.GetAPIReader() reads directly from API server bypassing cache and informer initialization.
	credsManager := config.NewCredentialManagerWithDecryptor(mgr.GetAPIReader(), secrets.NewSecretBackend())

	secretBackendConfigured := opts.secretBackendCommand != "" || opts.secretBackendType != ""
	if opts.secretRefreshInterval > 0 && !secretBackendConfigured {
		setupLog.Error(nil, "secretRefreshInterval is set but no secret backend is configured")
	} else if secretBackendConfigured && opts.secretRefreshInterval > 0 {
		go credsManager.StartCredentialRefreshRoutine(opts.secretRefreshInterval, setupLog)
	}

	// Custom setup
	customSetupHealthChecks(setupLog, mgr, &opts.maximumGoroutines)
	managerCtx, cancelManager := context.WithCancel(ctrl.SetupSignalHandler())
	defer cancelManager()

	if opts.remoteConfigEnabled {
		isLeader := func() bool {
			select {
			case <-mgr.Elected():
				return true
			default:
				return false
			}
		}
		// rcUpdater is set below. The flare runner only reads its state
		// while it runs a flare task, after Remote Configuration started.
		var rcUpdater *remoteconfig.RemoteConfigUpdater
		flareRunner, flareErr := newFlareRunner(opts, restConfig, mgr.GetAPIReader(), credsManager, isLeader, func() any {
			return rcUpdater.FlareState()
		}, func() remoteconfig.FlareOrg {
			return rcUpdater.FlareOrg()
		})
		if flareErr != nil {
			setupLog.Error(flareErr, "Unable to set up remote flares; flare requests from Fleet Automation will fail")
		}
		rcUpdaterOptions := []remoteconfig.RemoteConfigUpdaterOption{
			remoteconfig.WithLogLevel(atomicLogLevel),
			remoteconfig.WithLeaderCheck(isLeader),
		}
		if flareRunner != nil {
			rcUpdaterOptions = append(rcUpdaterOptions, remoteconfig.WithFlareRunner(flareRunner))
		}
		if managedAgentInstallationIdentity.Configured() {
			identityTags, tagsErr := managedAgentInstallationIdentity.UpdaterTags()
			if tagsErr != nil {
				setupLog.Error(tagsErr, "Managed Agent installation updater identity is invalid; managed Agent installation support is disabled")
				managedAgentInstallationIdentity = fleet.ManagedAgentInstallationIdentity{}
				managedAgentInstallationEnabled = false
			} else {
				rcUpdaterOptions = append(rcUpdaterOptions,
					remoteconfig.WithAdditionalUpdaterTags(identityTags...),
					remoteconfig.WithDynamicUpdaterTags(func(ctx context.Context) ([]string, error) {
						return fleet.ManagedAgentInstallationReadinessTags(ctx, mgr.GetAPIReader(), managedAgentInstallationIdentity, managedAgentInstallationNamespace)
					}),
					remoteconfig.WithInitialInstallerConfigVersion(remoteconfig.InstallerStateUnknownConfigVersion),
				)
			}
		}
		rcUpdater = remoteconfig.NewRemoteConfigUpdater(mgr.GetClient(), ctrl.Log.WithName("remote_config"), rcUpdaterOptions...)
		go func() {
			select {
			case <-managerCtx.Done():
				return
			case <-mgr.Elected():
			}
			if rcErr := rcUpdater.SetupWithCredentials(credsManager); rcErr != nil {
				setupErrorf(setupLog, rcErr, "Unable to set up Remote Config service")
				return
			}
			if opts.remoteUpdatesEnabled {
				if rcErr := setupFleetDaemon(setupLog, mgr, rcUpdater.Client(), opts.createControllerRevisions && opts.datadogAgentEnabled, managedAgentInstallationIdentity, managedAgentInstallationNamespace, managedAgentInstallationEnabled); rcErr != nil {
					setupErrorf(setupLog, rcErr, "Unable to setup Fleet daemon")
				}
			}
		}()
	}

	providerDetector, err := setupAndStartProviderDetector(setupLog, mgr,
		opts.introspectionEnabled || opts.datadogAgentProfileEnabled || opts.untaintControllerEnabled)
	if err != nil {
		return setupErrorf(setupLog, err, "Unable to setup cluster provider detector")
	}

	options := controller.SetupOptions{
		SupportCilium:                     opts.supportCilium,
		CredsManager:                      credsManager,
		DatadogAgentEnabled:               opts.datadogAgentEnabled,
		CreateControllerRevisions:         opts.createControllerRevisions && opts.datadogAgentEnabled,
		DatadogMonitorEnabled:             opts.datadogMonitorEnabled,
		DatadogMonitorMaxWorkers:          opts.datadogMonitorMaxWorkers,
		DatadogMonitorRequeue:             opts.datadogMonitorRequeuePeriod,
		DatadogSLOEnabled:                 opts.datadogSLOEnabled,
		V2APIEnabled:                      true,
		IntrospectionEnabled:              opts.introspectionEnabled,
		DatadogAgentProfileEnabled:        opts.datadogAgentProfileEnabled,
		DatadogDashboardEnabled:           opts.datadogDashboardEnabled,
		DatadogGenericResourceEnabled:     opts.datadogGenericResourceEnabled,
		DatadogBYOCClusterEnabled:         opts.datadogBYOCClusterEnabled,
		DatadogGenericResourceMaxWorkers:  opts.datadogGenericResourceMaxWorkers,
		DatadogGenericResourceRequeue:     opts.datadogGenericResourceRequeuePeriod,
		DatadogGenericResourceSecrets:     newGenericResourceSecretResolver(opts, errors.Join(secretBackendErr, secretAccessErr), secretAccess),
		DatadogCSIDriverEnabled:           opts.datadogCSIDriverEnabled,
		UntaintControllerEnabled:          opts.untaintControllerEnabled,
		UntaintControllerWaitForCSIDriver: opts.untaintControllerWaitForCSIDriver,
		RolloutOnConfigMapChangeEnabled:   opts.rolloutOnConfigMapChangeEnabled,
		DefaultDataPlaneLinuxEnabled:      opts.defaultDataPlaneLinuxEnabled,
		ComponentHealthEnabled:            opts.componentHealthEnabled,
		ComponentHealthIntakeEnabled:      opts.componentHealthIntakeEnabled,
		ComponentHealthIntakeURL:          opts.componentHealthIntakeURL,
		ComponentHealthSnapshotInterval:   opts.componentHealthSnapshotInterval,
		ComponentHealthResolveGracePeriod: opts.componentHealthResolveGracePeriod,
		ClusterProviderDetector:           providerDetector,
	}

	versionInfo, platformInfo, err := getVersionAndPlatformInfo(rest.CopyConfig(mgr.GetConfig()))
	if err != nil {
		return err
	}

	if versionInfo != nil {
		gitVersion := versionInfo.GitVersion
		if !utils.IsAboveMinVersion(gitVersion, "1.16-0", nil) {
			setupLog.Error(nil, "Detected Kubernetes version <1.16 which requires CRD version apiextensions.k8s.io/v1beta1. "+
				"CRDs of this version were removed in v1.10.0.")
		}
	}
	// START controllers setup
	if err = controller.SetupControllers(setupLog, mgr, platformInfo, options); err != nil {
		return setupErrorf(setupLog, err, "Unable to start controllers")
	}

	// Register Helm metadata forwarder as a manager Runnable
	// This ensures it starts after cache sync and respects leader election
	if err = setupAndStartHelmMetadataForwarder(metadataLog, mgr, mgr.GetClient(), versionInfo.String(), options.CredsManager); err != nil {
		return setupErrorf(setupLog, err, "Unable to setup Helm metadata forwarder")
	}

	// Register CRD metadata forwarder as a manager Runnable
	if err = setupAndStartCRDMetadataForwarder(metadataLog, mgr, versionInfo.String(), opts, options.CredsManager); err != nil {
		return setupErrorf(setupLog, err, "Unable to setup CRD metadata forwarder")
	}

	// Operator metadata forwarder still uses a poll loop; start after leader election.
	go func() {
		<-mgr.Elected()
		setupLog.Info("Starting operator metadata forwarder")
		setupAndStartOperatorMetadataForwarder(metadataLog, mgr.GetClient(), versionInfo.String(), opts, options.CredsManager)
	}()

	// +kubebuilder:scaffold:builder

	setupLog.Info("starting manager")
	if err := mgr.Start(managerCtx); err != nil {
		return setupErrorf(setupLog, err, "Problem running manager")
	}

	return nil
}

func parseSecretBackendConfig(raw string) (map[string]any, error) {
	var config map[string]any
	err := json.Unmarshal([]byte(raw), &config)
	return config, err
}

func configureSecretBackend(opts *options) error {
	backendConfig := map[string]any{}
	if opts.secretBackendConfig != "" {
		var err error
		backendConfig, err = parseSecretBackendConfig(opts.secretBackendConfig)
		if err != nil {
			return err
		}
	}

	secrets.SetSecretBackendCommand(opts.secretBackendCommand)
	secrets.SetSecretBackendArgs(opts.secretBackendArgs)
	secrets.SetSecretBackendType(opts.secretBackendType)
	secrets.SetSecretBackendConfig(backendConfig)
	return nil
}

// newGenericResourceSecretResolver builds the DDGR resolver on the secret backend; nil if the controller is disabled.
// When references are off or the secret setup can't be used, specs with references are refused rather than sent as text.
func newGenericResourceSecretResolver(opts *options, configErr error, access resolver.Access) ddgr.SecretResolver {
	if !opts.datadogGenericResourceEnabled {
		return nil
	}
	if !opts.resourceSecretReferencesEnabled {
		return resolver.Disabled("secret references in resources are not enabled on the Operator")
	}
	if configErr != nil {
		return resolver.Invalid(configErr)
	}
	backend := secrets.NewSecretBackend()
	if !backend.IsConfigured() {
		return resolver.Disabled("no secret backend is configured")
	}
	return resolver.New(secrets.NewCachedDecryptor(backend, opts.secretCacheTTL), access)
}

// splitNamespaces splits a comma-separated -secretAllowedNamespaces value.
func splitNamespaces(raw string) []string {
	if raw == "" {
		return nil
	}
	var namespaces []string
	for ns := range strings.SplitSeq(raw, ",") {
		namespaces = append(namespaces, strings.TrimSpace(ns))
	}
	return namespaces
}

func getVersionAndPlatformInfo(configCopy *rest.Config) (*apimversion.Info, kubernetes.PlatformInfo, error) {
	// Never use original mgr.GetConfig(), always copy as clients might modify the configuration
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(configCopy)
	if err != nil {
		return nil, kubernetes.PlatformInfo{}, fmt.Errorf("unable to get discovery client: %w", err)
	}

	versionInfo, err := discoveryClient.ServerVersion()
	if err != nil {
		return nil, kubernetes.PlatformInfo{}, fmt.Errorf("unable to get APIServer version: %w", err)
	}

	groups, resources, err := getServerGroupsAndResources(setupLog, discoveryClient)
	if err != nil {
		return nil, kubernetes.PlatformInfo{}, fmt.Errorf("unable to get API resource versions: %w", err)
	}
	platformInfo := kubernetes.NewPlatformInfo(versionInfo, groups, resources)

	return versionInfo, platformInfo, nil

}

func getServerGroupsAndResources(log logr.Logger, discoveryClient *discovery.DiscoveryClient) ([]*v1.APIGroup, []*v1.APIResourceList, error) {
	groups, resources, err := discoveryClient.ServerGroupsAndResources()
	if err != nil {
		if !discovery.IsGroupDiscoveryFailedError(err) {
			log.Info("GetServerGroupsAndResources ERROR", "err", err)
			return nil, nil, err
		}
	}
	return groups, resources, nil
}

// filteringEncoder wraps a zapcore.Encoder and filters out specific fields
type filteringEncoder struct {
	zapcore.Encoder
	fieldsToSkip map[string]bool
}

// newFilteringEncoder creates an encoder that skips specified fields
func newFilteringEncoder(base zapcore.Encoder, fieldsToSkip []string) zapcore.Encoder {
	skipMap := make(map[string]bool, len(fieldsToSkip))
	for _, field := range fieldsToSkip {
		skipMap[field] = true
	}
	return &filteringEncoder{
		Encoder:      base,
		fieldsToSkip: skipMap,
	}
}

// AddObject filters out unwanted object fields
func (f *filteringEncoder) AddObject(key string, marshaler zapcore.ObjectMarshaler) error {
	if f.fieldsToSkip[key] {
		return nil // skip this field
	}
	return f.Encoder.AddObject(key, marshaler)
}

// AddString filters out unwanted string fields
func (f *filteringEncoder) AddString(key, val string) {
	if f.fieldsToSkip[key] {
		return // skip this field
	}
	f.Encoder.AddString(key, val)
}

// AddReflected filters out unwanted reflected fields (used for complex objects)
func (f *filteringEncoder) AddReflected(key string, obj any) error {
	if f.fieldsToSkip[key] {
		return nil // skip this field
	}
	return f.Encoder.AddReflected(key, obj)
}

// Clone creates a copy of the filtering encoder
func (f *filteringEncoder) Clone() zapcore.Encoder {
	return &filteringEncoder{
		Encoder:      f.Encoder.Clone(),
		fieldsToSkip: f.fieldsToSkip,
	}
}

// customSetupLogging sets up the controller-runtime logger. It returns the
// logger's level, which can be changed at runtime.
func customSetupLogging(logLevel zapcore.Level, logEncoder string) (zap.AtomicLevel, error) {
	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.EncodeLevel = zapcore.CapitalLevelEncoder
	encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder

	var baseEncoder zapcore.Encoder
	switch logEncoder {
	case "console":
		baseEncoder = zapcore.NewConsoleEncoder(encoderConfig)
	case "json":
		baseEncoder = zapcore.NewJSONEncoder(encoderConfig)
	default:
		return zap.AtomicLevel{}, fmt.Errorf("unknown log encoder: %s", logEncoder)
	}

	// Wrap the encoder to filter out certain controller-runtime fields
	fieldsToSkip := []string{
		"controller",      // present in log name
		"controllerGroup", // "datadoghq.com", unnecessary
		"controllerKind",  // present in log name
	}
	encoder := newFilteringEncoder(baseEncoder, fieldsToSkip)

	zapOpts := ctrlzap.Options{}
	zapOpts.BindFlags(flag.CommandLine)
	atomicLevel := zap.NewAtomicLevelAt(logLevel)
	zapOpts.Level = atomicLevel

	core := zap.WrapCore(func(c zapcore.Core) zapcore.Core {
		stdoutLevel := zap.LevelEnablerFunc(func(level zapcore.Level) bool {
			// Debug and lower levels include logr V(2) and higher messages.
			return level <= zapcore.InfoLevel && zapOpts.Level.Enabled(level)
		})

		stderrLevel := zap.LevelEnablerFunc(func(level zapcore.Level) bool {
			return level > zapcore.InfoLevel && zapOpts.Level.Enabled(level)
		})

		stdoutSyncer := zapcore.Lock(os.Stdout)
		stderrSyncer := zapcore.Lock(os.Stderr)

		tee := zapcore.NewTee(
			zapcore.NewCore(encoder, stderrSyncer, stderrLevel),
			zapcore.NewCore(encoder, stdoutSyncer, stdoutLevel),
		)

		return tee
	})

	zapOpts.ZapOpts = append(zapOpts.ZapOpts, core)
	ctrl.SetLogger(ctrlzap.New(ctrlzap.UseFlagOptions(&zapOpts)))

	return atomicLevel, nil
}

func customSetupHealthChecks(logger logr.Logger, mgr manager.Manager, maximumGoroutines *int) {
	setupLog.Info("configuring manager health check", "maximumGoroutines", *maximumGoroutines)
	err := mgr.AddHealthzCheck("goroutines-number", newGoroutinesNumberHealthzCheck(logger, maximumGoroutines))
	if err != nil {
		setupErrorf(setupLog, err, "Unable to add healthchecks")
	}
}

func newGoroutinesNumberHealthzCheck(logger logr.Logger, maximumGoroutines *int) func(req *http.Request) error {
	healthzLog := logger.WithName("healthz").WithValues("checker", "goroutines-number")
	// The healthz checker runs in the manager's HTTP server (net/http), so it may be invoked
	// concurrently by multiple callers/probes. We keep a tiny piece of concurrency-safe state
	// to log the transition to failing/recovered only once (avoid log spam on every probe).
	var wasFailing atomic.Uint32

	return func(req *http.Request) error {
		current := goruntime.NumGoroutine()
		limit := *maximumGoroutines

		if current > limit {
			checkErr := fmt.Errorf("too many goroutines: %d > limit: %d", current, limit)
			// controller-runtime logs health check failures at debug; emit a single error-level log
			// on transition to failing to ensure visibility without log spam from probes.
			if wasFailing.CompareAndSwap(0, 1) {
				healthzLog.Error(checkErr, "healthz check entering failing state", "goroutines", current, "limit", limit)
			}
			return checkErr
		}

		// If we were previously failing, log recovery once.
		if wasFailing.CompareAndSwap(1, 0) {
			healthzLog.Info("healthz check recovered", "goroutines", current, "limit", limit)
		}
		return nil
	}
}

func setupErrorf(_ logr.Logger, err error, msg string, keysAndValues ...any) error {
	setupLog.Error(err, msg, keysAndValues...)
	return fmt.Errorf("%s, err:%w", msg, err)
}

func setupAndStartOperatorMetadataForwarder(logger logr.Logger, client client.Reader, kubernetesVersion string, options *options, credsManager *config.CredentialManager) {
	omf := metadata.NewOperatorMetadataForwarder(logger, client, kubernetesVersion, version.GetVersion(), credsManager)
	omf.OperatorMetadata = metadata.OperatorMetadata{
		OperatorVersion:               version.GetVersion(),
		KubernetesVersion:             kubernetesVersion,
		InstallMethodTool:             "datadog-operator",
		InstallMethodToolVersion:      version.GetVersion(),
		IsLeader:                      true,
		DatadogAgentEnabled:           options.datadogAgentEnabled,
		DatadogMonitorEnabled:         options.datadogMonitorEnabled,
		DatadogDashboardEnabled:       options.datadogDashboardEnabled,
		DatadogSLOEnabled:             options.datadogSLOEnabled,
		DatadogGenericResourceEnabled: options.datadogGenericResourceEnabled,
		DatadogAgentProfileEnabled:    options.datadogAgentProfileEnabled,
		// Since v1.27, DDAI is always tied to DDA — no separate flag. Kept in telemetry for metric continuity.
		DatadogAgentInternalEnabled: options.datadogAgentEnabled,
		LeaderElectionEnabled:       options.enableLeaderElection,
		RemoteConfigEnabled:         options.remoteConfigEnabled,
		RemoteUpdatesEnabled:        options.remoteUpdatesEnabled,
		IntrospectionEnabled:        options.introspectionEnabled,
		ConfigDDURL:                 os.Getenv(constants.DDURL),
		ConfigDDSite:                os.Getenv(constants.DDSite),
		ResourceCounts:              make(map[string]int),
	}

	omf.Start()
}

func setupAndStartCRDMetadataForwarder(logger logr.Logger, mgr manager.Manager, kubernetesVersion string, options *options, credsManager *config.CredentialManager) error {
	cmf := metadata.NewCRDMetadataForwarder(
		logger,
		mgr,
		kubernetesVersion,
		version.GetVersion(),
		credsManager,
		metadata.EnabledCRDKindsConfig{
			DatadogAgentEnabled: options.datadogAgentEnabled,
			// Since v1.27, DDAI is always tied to DDA — no separate flag. Kept in telemetry for metric continuity.
			DatadogAgentInternalEnabled: options.datadogAgentEnabled,
			DatadogAgentProfileEnabled:  options.datadogAgentProfileEnabled,
		},
	)
	return mgr.Add(cmf)
}

func setupAndStartHelmMetadataForwarder(logger logr.Logger, mgr manager.Manager, client client.Reader, kubernetesVersion string, credsManager *config.CredentialManager) error {
	hmf := metadata.NewHelmMetadataForwarderWithManager(logger, mgr, client, kubernetesVersion, version.GetVersion(), credsManager)
	// Register as a runnable with the manager - will be started after cache sync
	return mgr.Add(hmf)
}

func setupFleetDaemon(logger logr.Logger, mgr manager.Manager, rcClient remoteconfig.RCClient, revisionsEnabled bool, managedAgentInstallationIdentity fleet.ManagedAgentInstallationIdentity, managedAgentInstallationNamespace string, managedAgentInstallationIntentsEnabled bool) error {
	var options []fleet.DaemonOption
	if managedAgentInstallationIdentity.Configured() {
		options = append(options, fleet.WithManagedAgentInstallation(managedAgentInstallationIdentity, managedAgentInstallationNamespace, managedAgentInstallationIntentsEnabled))
	}
	daemon := fleet.NewDaemon(rcClient, mgr, revisionsEnabled, options...)
	return mgr.Add(daemon)
}

func (opts *options) operatorManagedAgentInstallationEnabled(identity fleet.ManagedAgentInstallationIdentity) bool {
	return identity.Configured() && identity.Validate() == nil && opts.managedAgentInstallationEnabled && opts.remoteConfigEnabled && opts.remoteUpdatesEnabled && opts.datadogAgentEnabled && opts.datadogAgentProfileEnabled && opts.createControllerRevisions
}

// setupAndStartProviderDetector registers the cluster-provider detector as a
// leader-only manager Runnable. It runs only on the elected leader, after cache
// sync, and never blocks startup: Stage-1 operator-node detection uses the uncached
// APIReader and is always available, while the Stage-2 cluster-node-list fallback uses the
// cached client only when the node cache is populated (introspection / profiles /
// untaint), signalled by nodeCacheEnabled.
func setupAndStartProviderDetector(logger logr.Logger, mgr manager.Manager, nodeCacheEnabled bool) (*introspection.Detector, error) {
	detector := introspection.NewDetector(mgr, os.Getenv("DD_HOSTNAME"), logger, nodeCacheEnabled)
	if err := mgr.Add(detector); err != nil {
		return nil, err
	}
	return detector, nil
}

// newFlareRunner returns the runner of the flares Fleet Automation requests
// through Remote Configuration. Pass the manager's API reader, so a flare
// doesn't start informers.
func newFlareRunner(opts *options, restConfig *rest.Config, reader client.Reader, creds remoteflare.CredentialsGetter, isLeader func() bool, rcState func() any, rcOrg func() remoteconfig.FlareOrg) (*remoteflare.Runner, error) {
	clientset, err := kubeclientset.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("unable to create the Kubernetes clientset for flares: %w", err)
	}
	return remoteflare.NewRunner(remoteflare.Config{
		Reader:                reader,
		Clientset:             clientset,
		Credentials:           creds,
		MetricsAddr:           opts.metricsAddr,
		SecureMetrics:         opts.secureMetrics,
		HealthProbeAddr:       ":" + flare.DefaultHealthProbePort,
		Features:              opts.flareFeatures(),
		LeaderElectionEnabled: opts.enableLeaderElection,
		LeaderElectionID:      flare.LeaderElectionID,
		IsLeader:              isLeader,
		RemoteConfigState:     rcState,
		RemoteConfigOrg:       rcOrg,
	}, ctrl.Log.WithName("flare")), nil
}

// flareFeatures returns the controllers and features of the Operator and
// whether they are enabled.
func (opts *options) flareFeatures() map[string]bool {
	return map[string]bool{
		"datadogAgent":              opts.datadogAgentEnabled,
		"datadogAgentProfile":       opts.datadogAgentProfileEnabled,
		"datadogMonitor":            opts.datadogMonitorEnabled,
		"datadogSLO":                opts.datadogSLOEnabled,
		"datadogDashboard":          opts.datadogDashboardEnabled,
		"datadogGenericResource":    opts.datadogGenericResourceEnabled,
		"datadogBYOCCluster":        opts.datadogBYOCClusterEnabled,
		"datadogCSIDriver":          opts.datadogCSIDriverEnabled,
		"untaintController":         opts.untaintControllerEnabled,
		"componentHealth":           opts.componentHealthEnabled,
		"componentHealthIntake":     opts.componentHealthIntakeEnabled,
		"introspection":             opts.introspectionEnabled,
		"remoteConfig":              opts.remoteConfigEnabled,
		"remoteUpdates":             opts.remoteUpdatesEnabled,
		"managedAgentInstallation":  opts.managedAgentInstallationEnabled,
		"operatorMetrics":           opts.operatorMetricsEnabled,
		"supportCilium":             opts.supportCilium,
		"createControllerRevisions": opts.createControllerRevisions,
		"rolloutOnConfigMapChange":  opts.rolloutOnConfigMapChangeEnabled,
		"defaultDataPlaneLinux":     opts.defaultDataPlaneLinuxEnabled,
		"leaderElection":            opts.enableLeaderElection,
		"secureMetrics":             opts.secureMetrics,
		"profiling":                 opts.profilingEnabled,
		"tracing":                   opts.tracingEnabled,
		"pprof":                     opts.pprofActive,
	}
}
