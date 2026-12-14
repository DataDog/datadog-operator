// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/datadog"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/trace"

	// Use to register features
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/admissioncontroller"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/apm"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/appsec"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/asm"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/autoscaling"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/checkrunner"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/clusterchecks"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/cspm"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/cws"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/dataplane"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/dogstatsd"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/dummy"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/dyninst"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/ebpfcheck"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/enabledefault"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/eventcollection"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/externalmetrics"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/gpu"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/helmcheck"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/kaischeduler"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/kubernetesactions"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/kubernetesstatecore"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/kueue"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/livecontainer"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/liveprocess"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/logcollection"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/npm"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/oomkill"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/orchestratorexplorer"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/otelcollector"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/otlp"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/processdiscovery"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/prometheusscrape"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/remoteconfig"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/sbom"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/servicediscovery"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/tcpqueuelength"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/usm"
)

const (
	defaultRequeuePeriod    = 15 * time.Second
	defaultErrRequeuePeriod = 5 * time.Second

	ddaiOperationName = "datadogagentinternal.reconcile"
)

// ReconcilerOptions provides options read from command line
type ReconcilerOptions struct {
	SupportCilium                   bool
	OperatorMetricsEnabled          bool
	UntaintControllerEnabled        bool
	RolloutOnConfigMapChangeEnabled bool
	DefaultDataPlaneLinuxEnabled    bool
	APIReader                       client.Reader
	// AgentImagePrePullEnabled pre-pulls new node Agent images through kube-fledged
	// before rolling them out to the node Agent DaemonSet.
	AgentImagePrePullEnabled bool
	// AgentImagePrePullTimeout bounds how long a rollout waits for the pre-pull.
	AgentImagePrePullTimeout time.Duration
}

// Reconciler is the internal reconciler for Datadog Agent
type Reconciler struct {
	options      ReconcilerOptions
	client       client.Client
	platformInfo kubernetes.PlatformInfo
	scheme       *runtime.Scheme
	recorder     record.EventRecorder
	forwarders   datadog.MetricsForwardersManager
	// apiReader bypasses the controller cache for feature-owned reads outside
	// the watched namespace set, for example OpenShift control-plane source
	// secrets. Writes still go through the normal dependency store and client.
	apiReader         client.Reader
	componentRegistry *ComponentRegistry
	coreSizer         *coreGroupSizer
}

func (r *Reconciler) initializeComponentRegistry() {
	r.componentRegistry = NewComponentRegistry(r)
	// Register all components
	r.componentRegistry.Register(NewClusterAgentComponent(r))
	r.componentRegistry.Register(NewClusterChecksRunnerComponent(r))
	r.componentRegistry.Register(NewOtelAgentGatewayComponent(r))
}

// NewReconciler returns a reconciler for DatadogAgent
func NewReconciler(options ReconcilerOptions, client client.Client, platformInfo kubernetes.PlatformInfo, scheme *runtime.Scheme, recorder record.EventRecorder, metricForwardersMgr datadog.MetricsForwardersManager) *Reconciler {
	r := &Reconciler{
		options:      options,
		client:       client,
		platformInfo: platformInfo,
		scheme:       scheme,
		recorder:     recorder,
		forwarders:   metricForwardersMgr,
		apiReader:    options.APIReader,
	}
	if r.apiReader == nil {
		r.apiReader = client
	}
	r.coreSizer = newCoreGroupSizer(r.apiReader)

	// Initialize component registry
	r.initializeComponentRegistry()

	return r
}

// Reconcile is similar to reconciler.Reconcile interface, but taking a context
func (r *Reconciler) Reconcile(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal) (resp reconcile.Result, err error) {
	span, ctx := trace.StartReconcileSpan(ctx, "DatadogAgentInternal", ddaiOperationName, ddai)
	defer trace.FinishSpan(span, &err)

	resp, err = r.internalReconcile(ctx, ddai)

	r.metricsForwarderProcessError(ddai, err)
	return resp, err
}

func (r *Reconciler) reconcilerOptionsToFeatureOptions(ctx context.Context, ddai *v1alpha1.DatadogAgentInternal) *feature.Options {
	windowsProfile := isDDAILabeledWithProfile(ddai) && ddai.GetAnnotations()[kubernetes.ProviderAnnotationKey] == kubernetes.WindowsProvider

	return &feature.Options{
		Logger:                  ctrl.LoggerFrom(ctx),
		Client:                  r.apiReader,
		PlatformInfo:            r.platformInfo,
		DefaultDataPlaneEnabled: r.options.DefaultDataPlaneLinuxEnabled && !windowsProfile,
	}
}

// metricsForwarderProcessError convert the reconciler errors into metrics if metrics forwarder is enabled
func (r *Reconciler) metricsForwarderProcessError(dda *v1alpha1.DatadogAgentInternal, err error) {
	if r.options.OperatorMetricsEnabled {
		r.forwarders.ProcessError(dda, err)
	}
}
