// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	assert "github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	par "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/privateactionrunner"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	agenttestutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/testutils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagentinternal"
	"github.com/DataDog/datadog-operator/pkg/agentprofile"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/comparison"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"
	"github.com/DataDog/datadog-operator/pkg/untaint"
	pkgutils "github.com/DataDog/datadog-operator/pkg/utils"
)

type testCase struct {
	name                 string
	clientBuilder        *fake.ClientBuilder
	loadFunc             func(c client.Client) *v2alpha1.DatadogAgent
	dda                  *v2alpha1.DatadogAgent
	nodes                []client.Object
	want                 reconcile.Result
	wantErr              bool
	wantFunc             func(t *testing.T, c client.Client)
	profile              *v1alpha1.DatadogAgentProfile // For DDAI tests
	profilesEnabled      bool                          // For DDAI tests
	introspectionEnabled bool                          // For introspection tests
	clusterProvider      string                        // For control plane monitoring tests: provider returned by the injected detector
	platformInfo         *kubernetes.PlatformInfo
}

// ddaiReconcilerOptionsFromDDA mirrors setup.go wiring so DDAI tests behave like production
// for flags shared with the DatadogAgent reconciler (e.g. UntaintControllerEnabled).
func ddaiReconcilerOptionsFromDDA(opts ReconcilerOptions) datadogagentinternal.ReconcilerOptions {
	return datadogagentinternal.ReconcilerOptions{
		SupportCilium:            opts.SupportCilium,
		UntaintControllerEnabled: opts.UntaintControllerEnabled,
	}
}

func platformInfoForTest(tt testCase) kubernetes.PlatformInfo {
	if tt.platformInfo != nil {
		return *tt.platformInfo
	}
	return kubernetes.PlatformInfo{}
}

// runTestCases runs test cases
func runTestCases(t *testing.T, tests []testCase, testFunc func(t *testing.T, tt testCase, opts ReconcilerOptions)) {
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a copy of opts for this test
			testOpts := ReconcilerOptions{
				DatadogAgentProfileEnabled: tt.profilesEnabled,
				IntrospectionEnabled:       tt.introspectionEnabled,
			}
			// For control plane monitoring tests, inject a detector that reports the
			// desired cluster provider (detection itself is unit-tested elsewhere).
			if tt.clusterProvider != "" {
				testOpts.ClusterProviderDetector = fakeProviderReader{provider: tt.clusterProvider, detected: true}
			}

			testFunc(t, tt, testOpts)
		})
	}
}

// runDDAReconcilerTest runs test case using both DDA and DDAI reconcilers.
// Since DDAI is always enabled, the DDA controller delegates resource creation
// to the DDAI controller via reconcileInstance, so the DDAI reconciler must
// also run for resources (DaemonSets, Deployments, etc.) to be created.
func runDDAReconcilerTest(t *testing.T, tt testCase, opts ReconcilerOptions) {
	t.Helper()

	logf.SetLogger(zap.New(zap.UseDevMode(true)))
	s := agenttestutils.TestScheme()

	// Create test event recorder
	eventBroadcaster := record.NewBroadcaster()
	recorder := eventBroadcaster.NewRecorder(s, corev1.EventSource{Component: "test"})

	c := buildClient(t, tt, s)
	platformInfo := platformInfoForTest(tt)

	// Create reconciler
	r := &Reconciler{
		client:       c,
		scheme:       s,
		platformInfo: platformInfo,
		recorder:     recorder,
		options:      opts,
	}

	ri := datadogagentinternal.NewReconciler(
		ddaiReconcilerOptionsFromDDA(opts),
		c,
		platformInfo,
		s,
		recorder)

	// Load or create DatadogAgent
	var dda *v2alpha1.DatadogAgent
	if tt.loadFunc != nil {
		dda = tt.loadFunc(r.client)
	} else if tt.dda != nil {
		// Need deep copy to avoid mutating the original object used in other test function
		dda = tt.dda.DeepCopy()
		_ = r.client.Create(context.TODO(), dda)
	}

	// Run DDA reconciliation (creates DDAI)
	got, ddaErr := r.Reconcile(context.TODO(), dda)

	// Assert on error expectation
	if tt.wantErr {
		assert.Error(t, ddaErr, "ReconcileDatadogAgent.Reconcile() expected an error")
	} else {
		assert.NoError(t, ddaErr, "ReconcileDatadogAgent.Reconcile() unexpected error: %v", ddaErr)
	}

	// Assert on reconciliation result
	assert.Equal(t, tt.want, got, "ReconcileDatadogAgent.Reconcile() unexpected result")

	// Run DDAI reconciliation (creates DaemonSets, Deployments, etc.)
	ddais := &v1alpha1.DatadogAgentInternalList{}
	err := c.List(context.TODO(), ddais)
	assert.NoError(t, err, "Failed to list datadogagentinternal")
	for i := range ddais.Items {
		ddai := &ddais.Items[i]
		_, ddaiErr := ri.Reconcile(context.TODO(), ddai)
		assert.NoError(t, ddaiErr, "Failed to reconcile datadogagentinternal")
	}

	// Run custom validation if provided
	if tt.wantFunc != nil {
		tt.wantFunc(t, r.client)
	}
}

// runFullReconcilerTest runs test case using both DDA and DDAI reconcilers
func runFullReconcilerTest(t *testing.T, tt testCase, opts ReconcilerOptions) {
	t.Helper()

	logf.SetLogger(zap.New(zap.UseDevMode(true)))
	s := agenttestutils.TestScheme()

	// Create test event recorder
	eventBroadcaster := record.NewBroadcaster()
	recorder := eventBroadcaster.NewRecorder(s, corev1.EventSource{Component: "test"})

	c := buildClient(t, tt, s)
	platformInfo := platformInfoForTest(tt)

	// Create reconciler
	r := &Reconciler{
		client:       c,
		scheme:       s,
		platformInfo: platformInfo,
		recorder:     recorder,
		options:      opts,
	}

	ri := datadogagentinternal.NewReconciler(
		ddaiReconcilerOptionsFromDDA(opts),
		c,
		platformInfo,
		s,
		recorder)

	// Load or create DatadogAgent
	var dda *v2alpha1.DatadogAgent
	if tt.loadFunc != nil {
		dda = tt.loadFunc(r.client)
	} else if tt.dda != nil {
		// Need deep copy to avoid mutating the original object used in other test function
		dda = tt.dda.DeepCopy()
		_ = r.client.Create(context.TODO(), dda)
	}

	// Run reconciliation
	ddaGot, ddaErr := r.Reconcile(context.TODO(), dda)
	// Assert on error expectation
	if tt.wantErr {
		assert.Error(t, ddaErr, "ReconcileDatadogAgent.Reconcile() expected an error")
	} else {
		assert.NoError(t, ddaErr, "ReconcileDatadogAgent.Reconcile() unexpected error: %v", ddaErr)
	}
	// Assert on reconciliation result
	assert.Equal(t, tt.want, ddaGot, "ReconcileDatadogAgent.Reconcile() unexpected result")

	ddais := &v1alpha1.DatadogAgentInternalList{}
	err := c.List(context.TODO(), ddais)
	assert.NoError(t, err, "Failed to list datadogagentinternal")
	assert.NotEmpty(t, ddais.Items, "Expected at least 1 ddai")
	for i := range ddais.Items {
		ddai := &ddais.Items[i]
		_, ddaiErr := ri.Reconcile(context.TODO(), ddai)
		assert.NoError(t, ddaiErr, "Failed to reconcile datadogagentinternal")
	}

	// Run custom validation if provided
	if tt.wantFunc != nil {
		tt.wantFunc(t, r.client)
	}
}

func buildClient(t *testing.T, tt testCase, s *runtime.Scheme) client.Client {
	var builder *fake.ClientBuilder
	if tt.clientBuilder != nil {
		// Deep copy primarily to avoid adding CRD twice when running both DDA and full reconciler tests
		copy := *tt.clientBuilder
		builder = &copy
		builder = builder.WithScheme(s)
	} else {
		builder = fake.NewClientBuilder().
			WithScheme(s).
			WithStatusSubresource(&appsv1.DaemonSet{}, &corev1.Node{}, &v2alpha1.DatadogAgent{})
	}

	if tt.nodes != nil {
		builder = builder.WithObjects(tt.nodes...)
	}

	// Always add DDAI CRD since DDAI is always enabled
	crd, err := getDDAICRDFromConfig(s)
	assert.NoError(t, err)
	builder = builder.WithObjects(crd).WithStatusSubresource(&v1alpha1.DatadogAgentInternal{})

	return builder.Build()
}

func TestReconcileDDA_UntaintController_injectsAgentNotReadyToleration(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dsName = "foo-agent"
	defaultRequeueDuration := 15 * time.Second

	wantTol := untaint.AgentNotReadyEqualToleration()
	tt := testCase{
		name: "untaint controller enabled injects agent-not-ready toleration on node agent DS",
		loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
			dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				Build()
			_ = c.Create(context.TODO(), dda)
			return dda
		},
		want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
		wantErr: false,
		wantFunc: func(t *testing.T, c client.Client) {
			ds := &appsv1.DaemonSet{}
			err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
			assert.NoError(t, err)
			assert.True(t, slices.ContainsFunc(ds.Spec.Template.Spec.Tolerations, func(tol corev1.Toleration) bool {
				return reflect.DeepEqual(tol, wantTol)
			}), "expected injected toleration %+v in %+v", wantTol, ds.Spec.Template.Spec.Tolerations)
		},
	}
	runDDAReconcilerTest(t, tt, ReconcilerOptions{UntaintControllerEnabled: true})
}

func TestReconcileDDA_UntaintController_disabledDoesNotInjectAgentNotReadyToleration(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dsName = "foo-agent"
	defaultRequeueDuration := 15 * time.Second

	wantTol := untaint.AgentNotReadyEqualToleration()
	tt := testCase{
		name: "untaint controller disabled does not inject agent-not-ready toleration on node agent DS",
		loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
			dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				Build()
			_ = c.Create(context.TODO(), dda)
			return dda
		},
		want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
		wantErr: false,
		wantFunc: func(t *testing.T, c client.Client) {
			ds := &appsv1.DaemonSet{}
			err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
			assert.NoError(t, err)
			assert.False(t, slices.ContainsFunc(ds.Spec.Template.Spec.Tolerations, func(tol corev1.Toleration) bool {
				return reflect.DeepEqual(tol, wantTol)
			}), "did not expect injected toleration %+v in %+v", wantTol, ds.Spec.Template.Spec.Tolerations)
		},
	}
	runDDAReconcilerTest(t, tt, ReconcilerOptions{UntaintControllerEnabled: false})
}

func TestReconcileDDA_UntaintController_injectsAgentNotReadyTolerationClusterAgent(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dcaName = "foo-cluster-agent"
	defaultRequeueDuration := 15 * time.Second

	wantTol := untaint.AgentNotReadyEqualToleration()
	tt := testCase{
		name: "untaint controller enabled injects agent-not-ready toleration on cluster agent deployment",
		loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
			dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				Build()
			_ = c.Create(context.TODO(), dda)
			return dda
		},
		want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
		wantErr: false,
		wantFunc: func(t *testing.T, c client.Client) {
			deployment := &appsv1.Deployment{}
			err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dcaName}, deployment)
			assert.NoError(t, err)
			assert.True(t, slices.ContainsFunc(deployment.Spec.Template.Spec.Tolerations, func(tol corev1.Toleration) bool {
				return reflect.DeepEqual(tol, wantTol)
			}), "expected injected toleration %+v in %+v", wantTol, deployment.Spec.Template.Spec.Tolerations)
		},
	}
	runDDAReconcilerTest(t, tt, ReconcilerOptions{UntaintControllerEnabled: true})
}

func TestReconcileDDA_UntaintController_disabledDoesNotInjectAgentNotReadyTolerationClusterAgent(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dcaName = "foo-cluster-agent"
	defaultRequeueDuration := 15 * time.Second

	wantTol := untaint.AgentNotReadyEqualToleration()
	tt := testCase{
		name: "untaint controller disabled does not inject agent-not-ready toleration on cluster agent deployment",
		loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
			dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				Build()
			_ = c.Create(context.TODO(), dda)
			return dda
		},
		want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
		wantErr: false,
		wantFunc: func(t *testing.T, c client.Client) {
			deployment := &appsv1.Deployment{}
			err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dcaName}, deployment)
			assert.NoError(t, err)
			assert.False(t, slices.ContainsFunc(deployment.Spec.Template.Spec.Tolerations, func(tol corev1.Toleration) bool {
				return reflect.DeepEqual(tol, wantTol)
			}), "did not expect injected toleration %+v in %+v", wantTol, deployment.Spec.Template.Spec.Tolerations)
		},
	}
	runDDAReconcilerTest(t, tt, ReconcilerOptions{UntaintControllerEnabled: false})
}

func TestReconcileDDA_UntaintController_injectsAgentNotReadyTolerationClusterChecksRunner(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const clcName = "foo-cluster-checks-runner"
	defaultRequeueDuration := 15 * time.Second

	wantTol := untaint.AgentNotReadyEqualToleration()
	tt := testCase{
		name: "untaint controller enabled injects agent-not-ready toleration on cluster checks runner deployment",
		loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
			dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithClusterChecks(true, true).
				Build()
			_ = c.Create(context.TODO(), dda)
			return dda
		},
		want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
		wantErr: false,
		wantFunc: func(t *testing.T, c client.Client) {
			deployment := &appsv1.Deployment{}
			err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: clcName}, deployment)
			assert.NoError(t, err)
			assert.True(t, slices.ContainsFunc(deployment.Spec.Template.Spec.Tolerations, func(tol corev1.Toleration) bool {
				return reflect.DeepEqual(tol, wantTol)
			}), "expected injected toleration %+v in %+v", wantTol, deployment.Spec.Template.Spec.Tolerations)
		},
	}
	runDDAReconcilerTest(t, tt, ReconcilerOptions{UntaintControllerEnabled: true})
}

func TestReconcileDDA_UntaintController_injectsAgentNotReadyTolerationOtelAgentGateway(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const gatewayName = "foo-otel-agent-gateway"
	defaultRequeueDuration := 15 * time.Second

	wantTol := untaint.AgentNotReadyEqualToleration()
	tt := testCase{
		name: "untaint controller enabled injects agent-not-ready toleration on otel agent gateway deployment",
		loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
			dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithOTelAgentGatewayEnabled(true).
				WithOTelAgentGatewayConfig().
				Build()
			_ = c.Create(context.TODO(), dda)
			return dda
		},
		want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
		wantErr: false,
		wantFunc: func(t *testing.T, c client.Client) {
			deployment := &appsv1.Deployment{}
			err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: gatewayName}, deployment)
			assert.NoError(t, err)
			assert.True(t, slices.ContainsFunc(deployment.Spec.Template.Spec.Tolerations, func(tol corev1.Toleration) bool {
				return reflect.DeepEqual(tol, wantTol)
			}), "expected injected toleration %+v in %+v", wantTol, deployment.Spec.Template.Spec.Tolerations)
		},
	}
	runDDAReconcilerTest(t, tt, ReconcilerOptions{UntaintControllerEnabled: true})
}

func TestReconcileDatadogAgentV2_Reconcile(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dsName = "foo-agent"

	defaultRequeueDuration := 15 * time.Second

	tests := []testCase{
		{
			name: "DatadogAgent default, create Daemonset with core and trace agents",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := expectedAgentContainersForInheritedDefaultImage()

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent singleProcessContainer, create Daemonset with core and agents",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithSingleContainerStrategy(false).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := expectedAgentContainersForInheritedDefaultImage()

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "[single container] DatadogAgent default, create Daemonset with a single container",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithSingleContainerStrategy(true).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := expectedSingleContainerStrategyContainersForInheritedDefaultImage()

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with APM enabled, create Daemonset with core and process agents",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAPMEnabled(true).
					WithSingleContainerStrategy(false).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := expectedAgentContainersForInheritedDefaultImage()

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "[single container] DatadogAgent with APM enabled, create Daemonset with a single container",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAPMEnabled(true).
					WithSingleContainerStrategy(true).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := expectedSingleContainerStrategyContainersForInheritedDefaultImage()

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with APM and CWS enables, create Daemonset with three agents",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAPMEnabled(true).
					WithCWSEnabled(true).
					WithSingleContainerStrategy(false).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				// CWS sends its events from the system-probe by default, so there is no security-agent.
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.SystemProbeContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "[single container] DatadogAgent with APM and CWS enables, create Daemonset with three agents",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAPMEnabled(true).
					WithCWSEnabled(true).
					WithSingleContainerStrategy(true).
					Build()

				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.SystemProbeContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with APM and OOMKill enabled, create Daemonset with core, trace, and system-probe",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAPMEnabled(true).
					WithOOMKillEnabled(true).
					WithSingleContainerStrategy(false).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.SystemProbeContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with service discovery omitted and supported node agent version auto-enables system-probe",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Image: &v2alpha1.AgentImageConfig{Tag: "7.78.0"},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.SystemProbeContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)

				agentContainers := getDsContainers(c, resourcesNamespace, dsName)
				assertContainerHasEnvVar(t, agentContainers[apicommon.CoreAgentContainerName], "DD_DISCOVERY_ENABLED", "true")
				assertContainerHasEnvVar(t, agentContainers[apicommon.SystemProbeContainerName], "DD_DISCOVERY_USE_SYSTEM_PROBE_LITE", "true")
				assertContainerHasEnvVar(t, agentContainers[apicommon.SystemProbeContainerName], common.DDSystemProbeSocket, common.DefaultSystemProbeSocketPath)
			},
		},
		{
			name: "DatadogAgent with service discovery omitted and unsupported node agent version keeps system-probe disabled",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Image: &v2alpha1.AgentImageConfig{Tag: "7.77.2"},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with service discovery omitted and partial node agent image override follows inherited default image policy",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Image: &v2alpha1.AgentImageConfig{
							PullPolicy: ptr.To(corev1.PullAlways),
						},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
				}
				if serviceDiscoveryEnabledForInheritedDefaultImage() {
					expectedContainers = append(expectedContainers, string(apicommon.SystemProbeContainerName))
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with service discovery explicitly disabled keeps system-probe disabled",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Image: &v2alpha1.AgentImageConfig{Tag: "7.78.0"},
					}).
					Build()
				dda.Spec.Features.ServiceDiscovery = &v2alpha1.ServiceDiscoveryFeatureConfig{
					Enabled: ptr.To(false),
				}
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with service discovery explicitly enabled keeps system-probe enabled on unsupported node agent version",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Image: &v2alpha1.AgentImageConfig{Tag: "7.77.2"},
					}).
					Build()
				dda.Spec.Features.ServiceDiscovery = &v2alpha1.ServiceDiscoveryFeatureConfig{
					Enabled: ptr.To(true),
				}
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.SystemProbeContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with Private Action Runner systemd support, create DaemonSet with host mounts",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAnnotations(map[string]string{
						"agent.datadoghq.com/private-action-runner-enabled":                        "true",
						"agent.datadoghq.com/private-action-runner-systemd-enabled":                "true",
						"agent.datadoghq.com/private-action-runner-systemd-journal-storage":        "both",
						"agent.datadoghq.com/private-action-runner-systemd-journal-vacuum-enabled": "true",
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.PrivateActionRunnerContainerName),
				}
				if serviceDiscoveryEnabledForInheritedDefaultImage() {
					expectedContainers = append(expectedContainers, string(apicommon.SystemProbeContainerName))
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
				verifySystemdHostMounts(t, c, resourcesNamespace, dsName)
			},
		},
		{
			name: "DatadogAgent with Private Action Runner packet capture, create DaemonSet with capture socket",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAnnotations(map[string]string{
						"agent.datadoghq.com/private-action-runner-enabled":                "true",
						"agent.datadoghq.com/private-action-runner-packet-capture-enabled": "true",
					}).
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Image: &v2alpha1.AgentImageConfig{Tag: "7.86.0"},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.PrivateActionRunnerContainerName),
					string(apicommon.SystemProbeContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
				verifyPacketCaptureSocket(t, c, resourcesNamespace, dsName)
			},
		},
		{
			name: "[single container] DatadogAgent with APM and OOMKill enabled, create Daemonset with core, trace, and system-probe",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAPMEnabled(true).
					WithOOMKillEnabled(true).
					WithSingleContainerStrategy(true).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.SystemProbeContainerName),
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "DatadogAgent with FIPS enabled",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				fipsConfig := v2alpha1.FIPSConfig{
					Enabled: ptr.To(true),
				}
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithFIPS(fipsConfig).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.FIPSProxyContainerName),
				}
				if serviceDiscoveryEnabledForInheritedDefaultImage() {
					expectedContainers = append(expectedContainers, string(apicommon.SystemProbeContainerName))
				}

				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name:          "DatadogAgent with PDB enabled",
			clientBuilder: fake.NewClientBuilder().WithStatusSubresource(&appsv1.DaemonSet{}, &v2alpha1.DatadogAgent{}, &policyv1.PodDisruptionBudget{}),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.ClusterAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						CreatePodDisruptionBudget: ptr.To(true),
					}).
					WithClusterChecksUseCLCEnabled(true).
					WithComponentOverride(v2alpha1.ClusterChecksRunnerComponentName, v2alpha1.DatadogAgentComponentOverride{
						CreatePodDisruptionBudget: ptr.To(true),
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				verifyPDB(t, c)
			},
		},
		{
			name: "DatadogAgent with override.nodeAgent.disabled true",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Disabled: ptr.To(true),
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				ds := &appsv1.DaemonSet{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
			},
		},
		{
			name: "DCA status and condition set",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithStatus(v2alpha1.DatadogAgentStatus{
						ClusterAgent: &v2alpha1.DeploymentStatus{
							GeneratedToken: "token",
						},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				dda := &v2alpha1.DatadogAgent{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, dda)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
				assert.NotNil(t, dda.Status.ClusterAgent, "DCA status should be set")
				assert.Equal(t, "token", dda.Status.ClusterAgent.GeneratedToken)
				dcaCondition := condition.GetCondition(&dda.Status, common.ClusterAgentReconcileConditionType)
				// Condition may be set in DDAI if full reconciler is used.
				if dcaCondition == nil {
					ddai := &v1alpha1.DatadogAgentInternal{}
					err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, ddai)
					assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
					dcaCondition = condition.GetDDAICondition(&ddai.Status, common.ClusterAgentReconcileConditionType)
				}
				assert.True(t, dcaCondition.Status == metav1.ConditionTrue && dcaCondition.Reason == "reconcile_succeed", "DCA status condition should be set")
			},
		},
		{
			name: "DCA status condition should be deleted when disabled",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.ClusterAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Disabled: ptr.To(true),
					}).
					WithStatus(v2alpha1.DatadogAgentStatus{
						ClusterAgent: &v2alpha1.DeploymentStatus{
							GeneratedToken: "token",
						},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				dda := &v2alpha1.DatadogAgent{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, dda)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
				// assert.Equal(t, "token", dda.Status.ClusterAgent.GeneratedToken)
				conflictCondition := condition.GetCondition(&dda.Status, common.OverrideReconcileConflictConditionType)
				if conflictCondition == nil {
					// Condition will be set in DDAI if full reconciler is used.
					ddai := &v1alpha1.DatadogAgentInternal{}
					err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, ddai)
					assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
					assert.Nil(t, ddai.Status.ClusterAgent, "DCA status should be nil when cleaned up")
					assert.Nil(t, condition.GetDDAICondition(&ddai.Status, common.ClusterAgentReconcileConditionType), "DCA status condition should be nil when cleaned up")
					conflictCondition = condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
				} else {
					// Condition will be set via DDA reconciler.
					assert.Nil(t, dda.Status.ClusterAgent, "DCA status should be nil when cleaned up")
					assert.Nil(t, condition.GetCondition(&dda.Status, common.ClusterAgentReconcileConditionType), "DCA status condition should be nil when cleaned up")
					assert.True(t, conflictCondition.Status == metav1.ConditionTrue, "OverrideReconcileConflictCondition should be true")
				}
			},
		},
		{
			name: "CLC status and condition set",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithClusterChecksEnabled(true).
					WithClusterChecksUseCLCEnabled(true).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				dda := &v2alpha1.DatadogAgent{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, dda)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
				clcStatus := dda.Status.ClusterChecksRunner
				var clcCondition *metav1.Condition
				if clcStatus == nil {
					// Condition will be set in DDAI if full reconciler is used.
					ddai := &v1alpha1.DatadogAgentInternal{}
					err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, ddai)
					assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
					clcStatus = ddai.Status.ClusterChecksRunner
					clcCondition = condition.GetDDAICondition(&ddai.Status, common.ClusterChecksRunnerReconcileConditionType)
					assert.NotNil(t, clcCondition, "CLC status condition should be set")
					assert.True(t, clcCondition.Status == metav1.ConditionTrue && clcCondition.Reason == "reconcile_succeed", "CLC status condition should be set")
				} else {
					// Condition will be set via DDA reconciler.
					clcCondition = condition.GetCondition(&dda.Status, common.ClusterChecksRunnerReconcileConditionType)
					assert.True(t, clcCondition.Status == metav1.ConditionTrue && clcCondition.Reason == "reconcile_succeed", "CLC status condition should be set")
				}
			},
		},
		{
			name: "CLC status condition should be set to conflict when disable via override",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.ClusterChecksRunnerComponentName, v2alpha1.DatadogAgentComponentOverride{
						Disabled: ptr.To(true),
					}).
					WithClusterChecksEnabled(true).
					WithClusterChecksUseCLCEnabled(true).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				dda := &v2alpha1.DatadogAgent{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, dda)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
				assert.Nil(t, dda.Status.ClusterChecksRunner, "CLC status should be nil when cleaned up")
				assert.Nil(t, condition.GetCondition(&dda.Status, common.ClusterChecksRunnerReconcileConditionType), "CLC status condition should be nil when cleaned up")
				conflictCondition := condition.GetCondition(&dda.Status, common.OverrideReconcileConflictConditionType)
				if conflictCondition == nil {
					ddai := &v1alpha1.DatadogAgentInternal{}
					err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, ddai)
					assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
					conflictCondition = condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
				}
				assert.True(t, conflictCondition.Status == metav1.ConditionTrue, "OverrideReconcileConflictCondition should be true")
			},
		},
		{
			name: "OTel Agent Gateway deployment created when feature enabled",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithOTelAgentGatewayEnabled(true).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				verifyOtelAgentGatewayDeployment(t, c, resourcesNamespace, resourcesName)
				verifyOtelAgentGatewayStatus(t, c, resourcesNamespace, resourcesName)
			},
		},
		{
			name: "OTel Agent Gateway not created when feature disabled",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithOTelAgentGatewayEnabled(false).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				deploymentName := fmt.Sprintf("%s-otel-agent-gateway", resourcesName)
				deployment := &appsv1.Deployment{}
				err := c.Get(context.TODO(), types.NamespacedName{
					Namespace: resourcesNamespace,
					Name:      deploymentName,
				}, deployment)
				assert.Error(t, err, "OTel Agent Gateway Deployment should not exist when disabled")
				assert.True(t, apierrors.IsNotFound(err), "Expected NotFound error")
			},
		},
		{
			name: "OTel Agent Gateway status and condition set",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithOTelAgentGatewayEnabled(true).
					WithStatus(v2alpha1.DatadogAgentStatus{
						OtelAgentGateway: &v2alpha1.DeploymentStatus{
							Replicas: 1,
						},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				dda := &v2alpha1.DatadogAgent{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, dda)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
				otelStatus := dda.Status.OtelAgentGateway
				var otelCondition *metav1.Condition
				if otelStatus == nil {
					// Condition will be set in DDAI if full reconciler is used.
					ddai := &v1alpha1.DatadogAgentInternal{}
					err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, ddai)
					assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
					otelStatus = ddai.Status.OtelAgentGateway
					otelCondition = condition.GetDDAICondition(&ddai.Status, common.OtelAgentGatewayReconcileConditionType)
				} else {
					otelCondition = condition.GetCondition(&dda.Status, common.OtelAgentGatewayReconcileConditionType)
				}
				assert.NotNil(t, otelStatus, "OTel Agent Gateway status should be set")
				assert.NotNil(t, otelCondition, "OTel Agent Gateway status condition should be set")
				assert.True(t, otelCondition.Status == metav1.ConditionTrue && otelCondition.Reason == "reconcile_succeed", "OTel Agent Gateway status condition should be set")
			},
		},
		{
			name: "OTel Agent Gateway status condition should be deleted when disabled",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithOTelAgentGatewayEnabled(true).
					WithComponentOverride(v2alpha1.OtelAgentGatewayComponentName, v2alpha1.DatadogAgentComponentOverride{
						Disabled: ptr.To(true),
					}).
					WithStatus(v2alpha1.DatadogAgentStatus{
						OtelAgentGateway: &v2alpha1.DeploymentStatus{
							Replicas: 1,
						},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				dda := &v2alpha1.DatadogAgent{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, dda)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
				conflictCondition := condition.GetCondition(&dda.Status, common.OverrideReconcileConflictConditionType)
				if conflictCondition == nil {
					// Condition will be set in DDAI if full reconciler is used.
					ddai := &v1alpha1.DatadogAgentInternal{}
					err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, ddai)
					assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
					assert.Nil(t, ddai.Status.OtelAgentGateway, "OTel Agent Gateway status should be nil when cleaned up")
					assert.Nil(t, condition.GetDDAICondition(&ddai.Status, common.OtelAgentGatewayReconcileConditionType), "OTel Agent Gateway status condition should be nil when cleaned up")
					conflictCondition = condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
				} else {
					// Condition will be set via DDA reconciler.
					assert.Nil(t, dda.Status.OtelAgentGateway, "OTel Agent Gateway status should be nil when cleaned up")
					assert.Nil(t, condition.GetCondition(&dda.Status, common.OtelAgentGatewayReconcileConditionType), "OTel Agent Gateway status condition should be nil when cleaned up")
					assert.True(t, conflictCondition.Status == metav1.ConditionTrue, "OverrideReconcileConflictCondition should be true")
				}
			},
		},
		{
			name: "OTel Agent Gateway status condition should be set to conflict when disabled via override",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithOTelAgentGatewayEnabled(true).
					WithComponentOverride(v2alpha1.OtelAgentGatewayComponentName, v2alpha1.DatadogAgentComponentOverride{
						Disabled: ptr.To(true),
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				dda := &v2alpha1.DatadogAgent{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, dda)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
				assert.Nil(t, dda.Status.OtelAgentGateway, "OTel Agent Gateway status should be nil when cleaned up")
				assert.Nil(t, condition.GetCondition(&dda.Status, common.OtelAgentGatewayReconcileConditionType), "OTel Agent Gateway status condition should be nil when cleaned up")
				conflictCondition := condition.GetCondition(&dda.Status, common.OverrideReconcileConflictConditionType)
				if conflictCondition == nil {
					ddai := &v1alpha1.DatadogAgentInternal{}
					err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, ddai)
					assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")
					conflictCondition = condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
				}
				assert.True(t, conflictCondition.Status == metav1.ConditionTrue, "OverrideReconcileConflictCondition should be true")
			},
		},
		{
			name: "CCR override with container resources when CCR disabled in features",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithClusterChecksEnabled(true).
					WithClusterChecksUseCLCEnabled(false).
					WithComponentOverride(v2alpha1.ClusterChecksRunnerComponentName, v2alpha1.DatadogAgentComponentOverride{
						Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
							apicommon.CoreAgentContainerName: {
								Resources: &corev1.ResourceRequirements{
									Requests: corev1.ResourceList{
										corev1.ResourceMemory: resource.MustParse("256Mi"),
									},
								},
							},
						},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				dda := &v2alpha1.DatadogAgent{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, dda)
				assert.NoError(t, client.IgnoreNotFound(err), "Unexpected error getting resource")

				// Expected behavior: CCR should NOT be created when disabled in features,
				// even if an override is present (without explicitly setting disabled: true)
				// The override should be ignored since the component is disabled.
				deployment := &appsv1.Deployment{}
				err = c.Get(context.TODO(), types.NamespacedName{
					Namespace: resourcesNamespace,
					Name:      fmt.Sprintf("%s-cluster-checks-runner", resourcesName),
				}, deployment)

				// CCR deployment should NOT exist when disabled in features
				assert.True(t, apierrors.IsNotFound(err), "CCR deployment should not exist when disabled in features")
				assert.Nil(t, dda.Status.ClusterChecksRunner, "CCR status should be nil")

				// Check DDAI status if full reconciler is being used
				ddai := &v1alpha1.DatadogAgentInternal{}
				ddaiErr := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, ddai)
				if ddaiErr == nil {
					assert.Nil(t, ddai.Status.ClusterChecksRunner, "CCR status should be nil in DDAI")
				}
			},
		},
		{
			name: "CCR with JMX image override adds DD_JMX_USE_CONTAINER_SUPPORT env var",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithClusterChecksEnabled(true).
					WithClusterChecksUseCLCEnabled(true).
					WithComponentOverride(v2alpha1.ClusterChecksRunnerComponentName, v2alpha1.DatadogAgentComponentOverride{
						Image: &v2alpha1.AgentImageConfig{JMXEnabled: true},
					}).
					Build()
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				ccrContainers := getDeploymentContainers(c, resourcesNamespace, fmt.Sprintf("%s-cluster-checks-runner", resourcesName))
				ccrContainer, ok := ccrContainers[apicommon.ClusterChecksRunnersContainerName]
				assert.True(t, ok, "cluster-checks-runner container not found in deployment")

				assertContainerHasEnvVar(t, ccrContainer, common.DDJMXUseContainerSupport, "true")
			},
		},
	}

	runTestCases(t, tests, runDDAReconcilerTest)
	runTestCases(t, tests, runFullReconcilerTest)
}

func Test_otelImageTags(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dsName = "foo-agent"

	defaultRequeueDuration := 15 * time.Second

	tests := []testCase{
		{
			name: "otelEnabled true, no override",
			dda: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithOTelCollectorEnabled(true).
				Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.OtelAgent),
				}
				if serviceDiscoveryEnabledForInheritedDefaultImage() {
					expectedContainers = append(expectedContainers, string(apicommon.SystemProbeContainerName))
				}
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
				agentContainer := getDsContainers(c, resourcesNamespace, dsName)

				assert.Equal(t, fmt.Sprintf("%s/agent:%s", images.DefaultImageRegistry, images.AgentLatestVersion), agentContainer[apicommon.CoreAgentContainerName].Image)
				assert.Equal(t, fmt.Sprintf("%s/agent:%s", images.DefaultImageRegistry, images.AgentLatestVersion), agentContainer[apicommon.TraceAgentContainerName].Image)
				assert.Equal(t, fmt.Sprintf("%s/ddot-collector:%s", images.DefaultImageRegistry, images.DdotCollectorLatestVersion), agentContainer[apicommon.OtelAgent].Image)

			},
		},
		{
			name: "otelEnabled true, override Tag to compatible version",
			dda: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithOTelCollectorEnabled(true).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					Image: &v2alpha1.AgentImageConfig{
						Tag: "7.71.0",
					},
				}).
				Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.OtelAgent),
				}
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
				agentContainer := getDsContainers(c, resourcesNamespace, dsName)

				assert.Equal(t, fmt.Sprintf("%s/agent:7.71.0", images.DefaultImageRegistry), agentContainer[apicommon.CoreAgentContainerName].Image)
				assert.Equal(t, fmt.Sprintf("%s/agent:7.71.0", images.DefaultImageRegistry), agentContainer[apicommon.TraceAgentContainerName].Image)
				assert.Equal(t, fmt.Sprintf("%s/ddot-collector:7.71.0", images.DefaultImageRegistry), agentContainer[apicommon.OtelAgent].Image)

			},
		},
		{
			name: "otelEnabled true, override Tag to incompatible version",
			dda: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithOTelCollectorEnabled(true).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					Image: &v2alpha1.AgentImageConfig{
						Tag: "7.66.0",
					},
				}).
				Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				// With incompatible OTel agent image, OTel container should not be present
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, []string{string(apicommon.CoreAgentContainerName), string(apicommon.TraceAgentContainerName)})
			},
		},
		{
			name: "otelEnabled true, override Tag to incompatible full version",
			dda: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithOTelCollectorEnabled(true).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					Image: &v2alpha1.AgentImageConfig{
						Tag: "7.72.1-full",
					},
				}).
				Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				// With incompatible OTel agent image, OTel container should not be present
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
				}
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
			},
		},
		{
			name: "otelEnabled true, override Name, Tag - override Name, Tag on all agents",
			dda: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithOTelCollectorEnabled(true).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					Image: &v2alpha1.AgentImageConfig{
						Name: "testagent",
						Tag:  "7.65.0-full",
					},
				}).Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.OtelAgent),
				}
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
				agentContainer := getDsContainers(c, resourcesNamespace, dsName)

				assert.Equal(t, fmt.Sprintf("%s/testagent:7.65.0-full", images.DefaultImageRegistry), agentContainer[apicommon.CoreAgentContainerName].Image)
				assert.Equal(t, fmt.Sprintf("%s/testagent:7.65.0-full", images.DefaultImageRegistry), agentContainer[apicommon.TraceAgentContainerName].Image)
				// A Name override is agent-specific and must not switch the otel-agent off its
				// ddot-collector image; it stays on the default collector image.
				assert.Equal(t, fmt.Sprintf("%s/ddot-collector:%s", images.DefaultImageRegistry, images.DdotCollectorLatestVersion), agentContainer[apicommon.OtelAgent].Image)

			},
		},
		{
			name: "otelEnabled true, override Name including tag - override Name including tag on all agents",
			dda: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithOTelCollectorEnabled(true).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					Image: &v2alpha1.AgentImageConfig{
						Name: "testagent:7.65.0-full",
					},
				}).Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.OtelAgent),
				}
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
				agentContainer := getDsContainers(c, resourcesNamespace, dsName)

				assert.Equal(t, fmt.Sprintf("%s/testagent:7.65.0-full", images.DefaultImageRegistry), agentContainer[apicommon.CoreAgentContainerName].Image)
				assert.Equal(t, fmt.Sprintf("%s/testagent:7.65.0-full", images.DefaultImageRegistry), agentContainer[apicommon.TraceAgentContainerName].Image)
				// A Name override (even one that embeds a tag) is agent-specific; the otel-agent
				// stays on the default ddot-collector image.
				assert.Equal(t, fmt.Sprintf("%s/ddot-collector:%s", images.DefaultImageRegistry, images.DdotCollectorLatestVersion), agentContainer[apicommon.OtelAgent].Image)

			},
		},
		{
			name: "otelEnabled true, override Tag and Name with full name - all agents with full name, ignoring tag",
			dda: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithOTelCollectorEnabled(true).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
					Image: &v2alpha1.AgentImageConfig{
						Name: "gcr.io/datacat/testagent:latest",
						Tag:  "7.66.0",
					},
				}).Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				// The name's latest tag takes precedence, so service discovery defaults to enabled.
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
					string(apicommon.OtelAgent),
					string(apicommon.SystemProbeContainerName),
				}
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)
				agentContainer := getDsContainers(c, resourcesNamespace, dsName)

				assert.Equal(t, "gcr.io/datacat/testagent:latest", agentContainer[apicommon.CoreAgentContainerName].Image)
				assert.Equal(t, "gcr.io/datacat/testagent:latest", agentContainer[apicommon.TraceAgentContainerName].Image)
				// Fully-qualified Name override is agent-specific; the otel-agent stays on the
				// default ddot-collector image.
				assert.Equal(t, fmt.Sprintf("%s/ddot-collector:%s", images.DefaultImageRegistry, images.DdotCollectorLatestVersion), agentContainer[apicommon.OtelAgent].Image)
				assert.Equal(t, "gcr.io/datacat/testagent:latest", agentContainer[apicommon.SystemProbeContainerName].Image)

			},
		},
	}

	runTestCases(t, tests, runDDAReconcilerTest)
	runTestCases(t, tests, runFullReconcilerTest)
}

// Test_hostProfilerImageTags checks, through a full reconcile, how spec.override.nodeAgent.image
// applies to the host-profiler (ddot-ebpf) container and its seccomp setup init container.
func Test_hostProfilerImageTags(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dsName = "foo-agent"

	defaultRequeueDuration := 15 * time.Second
	defaultEBPF := fmt.Sprintf("%s/ddot-ebpf:%s", images.DefaultImageRegistry, images.HostProfilerLatestVersion)
	defaultAgent := fmt.Sprintf("%s/agent:%s", images.DefaultImageRegistry, images.AgentLatestVersion)
	reg := func(image string) string { return images.DefaultImageRegistry + "/" + image }
	always := corev1.PullAlways

	type want struct {
		agent, hostProfiler string
		// seccompDisabled expects no seccomp setup init container.
		seccompDisabled bool
		// pullPolicy expected on the host-profiler and seccomp setup containers; empty means not set by the override.
		pullPolicy corev1.PullPolicy
		// otel, when set, is the expected otel-agent image.
		otel string
	}
	hostProfilerCase := func(name string, dda *v2alpha1.DatadogAgent, w want) testCase {
		return testCase{
			name: name,
			dda:  dda,
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				assertHostProfilerImages(t, c, resourcesNamespace, dsName, w.agent, w.hostProfiler, w.seccompDisabled, w.pullPolicy)
				if w.otel != "" {
					assert.Equal(t, w.otel, getDsContainers(c, resourcesNamespace, dsName)[apicommon.OtelAgent].Image)
				}
			},
		}
	}
	nodeAgentImage := func(imageConfig v2alpha1.AgentImageConfig) v2alpha1.DatadogAgentComponentOverride {
		return v2alpha1.DatadogAgentComponentOverride{Image: &imageConfig}
	}
	builder := func() *testutils.DatadogAgentBuilder {
		return testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).WithHostProfilerEnabled(true)
	}
	seccompDisabled := builder().
		WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0"})).
		Build()
	seccompDisabled.Spec.Features.HostProfiler.Seccomp = &v2alpha1.HostProfilerSeccompConfig{Enabled: ptr.To(false)}
	loggingSeccomp := builder().
		WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0"})).
		Build()
	loggingSeccomp.Spec.Features.HostProfiler.Seccomp = &v2alpha1.HostProfilerSeccompConfig{LoggingEnabled: ptr.To(true)}

	tests := []testCase{
		hostProfilerCase("no override",
			builder().Build(),
			want{agent: defaultAgent, hostProfiler: defaultEBPF}),
		hostProfilerCase("tag",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0"})).Build(),
			want{agent: reg("agent:7.87.0"), hostProfiler: reg("ddot-ebpf:7.87.0")}),
		hostProfilerCase("tag and jmx flag",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0", JMXEnabled: true})).Build(),
			want{agent: reg("agent:7.87.0-jmx"), hostProfiler: reg("ddot-ebpf:7.87.0")}),
		hostProfilerCase("tag with jmx suffix",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"})).Build(),
			want{agent: reg("agent:7.87.0-jmx"), hostProfiler: reg("ddot-ebpf:7.87.0")}),
		hostProfilerCase("tag with full suffix",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0-full"})).Build(),
			want{agent: reg("agent:7.87.0-full"), hostProfiler: reg("ddot-ebpf:7.87.0")}),
		hostProfilerCase("tag with fips suffix",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0-fips"})).Build(),
			want{agent: reg("agent:7.87.0-fips"), hostProfiler: reg("ddot-ebpf:7.87.0")}),
		hostProfilerCase("tag with fips-jmx suffix",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-jmx"})).Build(),
			want{agent: reg("agent:7.87.0-fips-jmx"), hostProfiler: reg("ddot-ebpf:7.87.0")}),
		hostProfilerCase("name",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Name: "testagent"})).Build(),
			want{agent: reg("testagent:" + images.AgentLatestVersion), hostProfiler: defaultEBPF}),
		hostProfilerCase("name and tag",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Name: "testagent", Tag: "7.87.0"})).Build(),
			want{agent: reg("testagent:7.87.0"), hostProfiler: defaultEBPF}),
		hostProfilerCase("name with tag",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Name: "testagent:7.87.0"})).Build(),
			want{agent: reg("testagent:7.87.0"), hostProfiler: defaultEBPF}),
		hostProfilerCase("fully qualified name and tag",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Name: "gcr.io/datacat/testagent:7.87.0", Tag: "7.88.0"})).Build(),
			want{agent: "gcr.io/datacat/testagent:7.87.0", hostProfiler: defaultEBPF}),
		hostProfilerCase("tag and pull policy",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0", PullPolicy: &always})).Build(),
			want{agent: reg("agent:7.87.0"), hostProfiler: reg("ddot-ebpf:7.87.0"), pullPolicy: corev1.PullAlways}),
		hostProfilerCase("name and pull policy",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Name: "testagent", PullPolicy: &always})).Build(),
			want{agent: reg("testagent:" + images.AgentLatestVersion), hostProfiler: defaultEBPF, pullPolicy: corev1.PullAlways}),
		hostProfilerCase("global registry and tag",
			builder().WithRegistry("custom.registry.io").
				WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0"})).Build(),
			want{agent: "custom.registry.io/agent:7.87.0", hostProfiler: "custom.registry.io/ddot-ebpf:7.87.0"}),
		hostProfilerCase("global registry with port and tag",
			builder().WithRegistry("registry.local:5000/mirror").
				WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"})).Build(),
			want{agent: "registry.local:5000/mirror/agent:7.87.0-jmx", hostProfiler: "registry.local:5000/mirror/ddot-ebpf:7.87.0"}),
		hostProfilerCase("experimental host-profiler tag wins over node agent tag",
			builder().
				WithAnnotations(map[string]string{experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalImageOverrideConfigSubkey: `{"host-profiler":{"tag":"7.90.0"}}`}).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0"})).Build(),
			want{agent: reg("agent:7.87.0"), hostProfiler: reg("ddot-ebpf:7.90.0")}),
		hostProfilerCase("experimental host-profiler name keeps node agent tag",
			builder().
				WithAnnotations(map[string]string{experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalImageOverrideConfigSubkey: `{"host-profiler":{"name":"host-profiler-custom"}}`}).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0"})).Build(),
			want{agent: reg("agent:7.87.0"), hostProfiler: reg("host-profiler-custom:7.87.0")}),
		hostProfilerCase("experimental agent override keeps node agent tag on host-profiler",
			builder().
				WithAnnotations(map[string]string{experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalImageOverrideConfigSubkey: `{"agent":{"tag":"7.90.0"}}`}).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0"})).Build(),
			want{agent: reg("agent:7.90.0"), hostProfiler: reg("ddot-ebpf:7.87.0")}),
		hostProfilerCase("seccomp disabled and tag",
			seccompDisabled,
			want{agent: reg("agent:7.87.0"), hostProfiler: reg("ddot-ebpf:7.87.0"), seccompDisabled: true}),
		hostProfilerCase("logging seccomp and tag",
			loggingSeccomp,
			want{agent: reg("agent:7.87.0"), hostProfiler: reg("ddot-ebpf:7.87.0")}),
		hostProfilerCase("otel collector and tag sync both sidecars",
			builder().WithOTelCollectorEnabled(true).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.87.0"})).Build(),
			want{agent: reg("agent:7.87.0"), hostProfiler: reg("ddot-ebpf:7.87.0"), otel: reg("ddot-collector:7.87.0")}),
		hostProfilerCase("otel collector and name override leave both sidecars",
			builder().WithOTelCollectorEnabled(true).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Name: "testagent", Tag: "7.87.0"})).Build(),
			want{agent: reg("testagent:7.87.0"), hostProfiler: defaultEBPF, otel: reg("ddot-collector:" + images.DdotCollectorLatestVersion)}),
		// ddot-ebpf is only published from 7.86.0: older tag-only overrides drop the host-profiler.
		{
			name: "tag below minimum version drops host-profiler",
			dda:  builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.85.0"})).Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				assertNoHostProfiler(t, c, resourcesNamespace, dsName, reg("agent:7.85.0"))
			},
		},
		{
			name: "tag with suffix below minimum version drops host-profiler",
			dda:  builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.80.0-jmx"})).Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				assertNoHostProfiler(t, c, resourcesNamespace, dsName, reg("agent:7.80.0-jmx"))
			},
		},
		hostProfilerCase("rc tag at minimum version",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.86.0-rc.1"})).Build(),
			want{agent: reg("agent:7.86.0-rc.1"), hostProfiler: reg("ddot-ebpf:7.86.0-rc.1")}),
		hostProfilerCase("non-semver tag",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "nightly-main-abc123"})).Build(),
			want{agent: reg("agent:nightly-main-abc123"), hostProfiler: reg("ddot-ebpf:nightly-main-abc123")}),
		hostProfilerCase("name and tag below minimum version keep host-profiler",
			builder().WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Name: "testagent", Tag: "7.80.0"})).Build(),
			want{agent: reg("testagent:7.80.0"), hostProfiler: defaultEBPF}),
		{
			name: "experimental host-profiler tag does not bypass the minimum version",
			dda: builder().
				WithAnnotations(map[string]string{experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalImageOverrideConfigSubkey: `{"host-profiler":{"tag":"7.86.0"}}`}).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, nodeAgentImage(v2alpha1.AgentImageConfig{Tag: "7.85.0"})).Build(),
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantFunc: func(t *testing.T, c client.Client) {
				assertNoHostProfiler(t, c, resourcesNamespace, dsName, reg("agent:7.85.0"))
			},
		},
	}

	runTestCases(t, tests, runDDAReconcilerTest)
	runTestCases(t, tests, runFullReconcilerTest)
}

// assertNoHostProfiler checks that the node Agent DaemonSet was reconciled without the host-profiler.
func assertNoHostProfiler(t *testing.T, c client.Client, namespace, dsName, wantAgent string) {
	t.Helper()

	ds := &appsv1.DaemonSet{}
	assert.NoError(t, c.Get(context.TODO(), types.NamespacedName{Namespace: namespace, Name: dsName}, ds))
	podSpec := ds.Spec.Template.Spec

	for _, container := range podSpec.Containers {
		assert.NotEqual(t, string(apicommon.HostProfiler), container.Name, "host-profiler container should not be present")
		if container.Name == string(apicommon.CoreAgentContainerName) {
			assert.Equal(t, wantAgent, container.Image, "agent image")
		}
	}
	for _, container := range podSpec.InitContainers {
		assert.NotEqual(t, string(apicommon.HostProfilerSeccompSetupContainerName), container.Name, "seccomp setup init container should not be present")
	}
	assert.False(t, podSpec.HostPID, "host PID should not be enabled without the host-profiler")
}

// assertHostProfilerImages checks the host-profiler container image and that the seccomp setup init
// container and the seccomp profile name derive from the same image.
func assertHostProfilerImages(t *testing.T, c client.Client, namespace, dsName, wantAgent, wantImage string, seccompDisabled bool, wantPullPolicy corev1.PullPolicy) {
	t.Helper()

	ds := &appsv1.DaemonSet{}
	assert.NoError(t, c.Get(context.TODO(), types.NamespacedName{Namespace: namespace, Name: dsName}, ds))
	podSpec := ds.Spec.Template.Spec

	containers := map[string]corev1.Container{}
	for _, container := range podSpec.Containers {
		containers[container.Name] = container
	}
	initContainers := map[string]corev1.Container{}
	for _, container := range podSpec.InitContainers {
		initContainers[container.Name] = container
	}

	assert.Equal(t, wantAgent, containers[string(apicommon.CoreAgentContainerName)].Image, "agent image")

	hostProfiler, ok := containers[string(apicommon.HostProfiler)]
	assert.True(t, ok, "host-profiler container should be present")
	assert.Equal(t, wantImage, hostProfiler.Image, "host-profiler image")
	if wantPullPolicy != "" {
		assert.Equal(t, wantPullPolicy, hostProfiler.ImagePullPolicy, "host-profiler pull policy")
	}
	assert.NotNil(t, hostProfiler.SecurityContext)
	assert.NotNil(t, hostProfiler.SecurityContext.SeccompProfile)

	setup, hasSetup := initContainers[string(apicommon.HostProfilerSeccompSetupContainerName)]
	if seccompDisabled {
		assert.False(t, hasSetup, "seccomp setup init container should not be present")
		assert.Equal(t, corev1.SeccompProfileTypeUnconfined, hostProfiler.SecurityContext.SeccompProfile.Type)
		return
	}

	assert.True(t, hasSetup, "seccomp setup init container should be present")
	assert.Equal(t, wantImage, setup.Image, "seccomp setup image must match the host-profiler image")
	if wantPullPolicy != "" {
		assert.Equal(t, wantPullPolicy, setup.ImagePullPolicy, "seccomp setup pull policy")
	}

	assert.Equal(t, corev1.SeccompProfileTypeLocalhost, hostProfiler.SecurityContext.SeccompProfile.Type)
	assert.NotNil(t, hostProfiler.SecurityContext.SeccompProfile.LocalhostProfile)
	profile := *hostProfiler.SecurityContext.SeccompProfile.LocalhostProfile
	// The profile name is a hash of the final image (see hostprofiler.seccompProfileName).
	sum := sha256.Sum256([]byte(wantImage))
	assert.True(t, strings.HasPrefix(profile, fmt.Sprintf("host-profiler-%x", sum[:4])), "seccomp profile %q should be derived from %s", profile, wantImage)
	assert.Contains(t, strings.Join(setup.Command, " "), common.SeccompRootVolumePath+"/"+profile, "seccomp setup should install the profile used by the container")
}

func getDsContainers(c client.Client, resourcesNamespace, dsName string) map[apicommon.AgentContainerName]corev1.Container {
	ds := &appsv1.DaemonSet{}
	if err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds); err != nil {
		return nil
	}

	dsContainers := map[apicommon.AgentContainerName]corev1.Container{}
	for _, container := range ds.Spec.Template.Spec.Containers {
		dsContainers[apicommon.AgentContainerName(container.Name)] = container
	}

	return dsContainers
}

func getDeploymentContainers(c client.Client, resourcesNamespace, deploymentName string) map[apicommon.AgentContainerName]corev1.Container {
	deployment := &appsv1.Deployment{}
	if err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: deploymentName}, deployment); err != nil {
		return nil
	}

	containers := map[apicommon.AgentContainerName]corev1.Container{}
	for _, container := range deployment.Spec.Template.Spec.Containers {
		containers[apicommon.AgentContainerName(container.Name)] = container
	}

	return containers
}

func assertContainerHasEnvVar(t *testing.T, container corev1.Container, name, value string) {
	t.Helper()

	for _, envVar := range container.Env {
		if envVar.Name == name {
			assert.Equal(t, value, envVar.Value)
			return
		}
	}

	t.Fatalf("env var %s not found in container %s", name, container.Name)
}

func Test_AutopilotOverrides(t *testing.T) {
	const resourcesName, resourcesNamespace, dsName = "foo", "bar", "foo-agent"

	defaultRequeueDuration := 15 * time.Second

	tests := []testCase{
		{
			name: "autopilot enabled with core-agent only",
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				autopilotKey := experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalAutopilotSubkey
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAPMEnabled(false).
					WithClusterChecksEnabled(false).
					WithAdmissionControllerEnabled(false).
					WithOrchestratorExplorerEnabled(false).
					WithKSMEnabled(false).
					WithDogstatsdUnixDomainSocketConfigEnabled(false).
					WithAnnotations(map[string]string{
						autopilotKey: "true",
					}).
					Build()

				_ = c.Create(context.TODO(), dda)
				return dda
			},
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{string(apicommon.CoreAgentContainerName)}
				if serviceDiscoveryEnabledForInheritedDefaultImage() {
					expectedContainers = append(expectedContainers, string(apicommon.SystemProbeContainerName))
				}
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)

				ds := &appsv1.DaemonSet{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
				assert.NoError(t, err, "Failed to get DaemonSet %s/%s", resourcesNamespace, dsName)
				assertNoDanglingVolumeMounts(t, ds.Spec.Template.Spec)
				assertNoEnvVarInPodSpec(t, ds.Spec.Template.Spec, common.DDAuthTokenFilePath)
				assertSeccompSecurityMountReadOnly(t, ds.Spec.Template.Spec)

				forbiddenVolumes := map[string]struct{}{
					common.AuthVolumeName:            {},
					common.CriSocketVolumeName:       {},
					common.DogstatsdSocketVolumeName: {},
					common.APMSocketVolumeName:       {},
				}
				for _, v := range ds.Spec.Template.Spec.Volumes {
					if _, found := forbiddenVolumes[v.Name]; found {
						assert.Fail(t, "forbidden volume %s is not allowed in GKE Autopilot", v.Name)
					}
				}

				initVolumePatchFound := false
				for _, ic := range ds.Spec.Template.Spec.InitContainers {
					if ic.Name == "init-volume" {
						if len(ic.Args) != 1 || ic.Args[0] != "cp -r /etc/datadog-agent /opt" {
							assert.Fail(t, "init-volume args not patched correctly, got: %v", ic.Args)
						}
						initVolumePatchFound = true
					}

					forbiddenMounts := map[string]struct{}{
						common.AuthVolumeName:      {},
						common.CriSocketVolumeName: {},
					}
					for _, m := range ic.VolumeMounts {
						if _, found := forbiddenMounts[m.Name]; found {
							assert.Fail(t, "forbidden mount %s in init container %s is not allowed in GKE Autopilot", m.Name, ic.Name)
						}
					}
				}
				if !initVolumePatchFound {
					assert.Fail(t, "init-volume container not found or not patched")
				}

				for _, ctn := range ds.Spec.Template.Spec.Containers {
					if ctn.Name == string(apicommon.CoreAgentContainerName) {
						forbiddenMounts := map[string]struct{}{
							common.AuthVolumeName:            {},
							common.DogstatsdSocketVolumeName: {},
							common.CriSocketVolumeName:       {},
						}
						for _, m := range ctn.VolumeMounts {
							if _, found := forbiddenMounts[m.Name]; found {
								assert.Fail(t, "forbidden mount %s found in core agent is not allowed in GKE Autopilot", m.Name)
							}
						}
					}
				}

			},
		},
		{
			name: "autopilot enabled with core-agent and trace-agent",
			want: reconcile.Result{RequeueAfter: defaultRequeueDuration},
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				autopilotKey := experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalAutopilotSubkey
				dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithAPMEnabled(true).
					WithClusterChecksEnabled(false).
					WithAdmissionControllerEnabled(false).
					WithOrchestratorExplorerEnabled(false).
					WithKSMEnabled(false).
					WithDogstatsdUnixDomainSocketConfigEnabled(false).
					WithAnnotations(map[string]string{
						autopilotKey: "true",
					}).
					Build()

				_ = c.Create(context.TODO(), dda)
				return dda
			},
			wantFunc: func(t *testing.T, c client.Client) {
				expectedContainers := []string{
					string(apicommon.CoreAgentContainerName),
					string(apicommon.TraceAgentContainerName),
				}
				if serviceDiscoveryEnabledForInheritedDefaultImage() {
					expectedContainers = append(expectedContainers, string(apicommon.SystemProbeContainerName))
				}
				verifyDaemonsetContainers(t, c, resourcesNamespace, dsName, expectedContainers)

				ds := &appsv1.DaemonSet{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
				assert.NoError(t, err, "Failed to get DaemonSet %s/%s", resourcesNamespace, dsName)
				assertNoDanglingVolumeMounts(t, ds.Spec.Template.Spec)
				assertNoEnvVarInPodSpec(t, ds.Spec.Template.Spec, common.DDAuthTokenFilePath)
				assertSeccompSecurityMountReadOnly(t, ds.Spec.Template.Spec)

				traceAgentFound := false
				for _, ctn := range ds.Spec.Template.Spec.Containers {
					if ctn.Name == string(apicommon.TraceAgentContainerName) {
						expectedCommand := []string{
							"trace-agent",
							"-config=/etc/datadog-agent/datadog.yaml",
						}
						if !reflect.DeepEqual(ctn.Command, expectedCommand) {
							assert.Fail(t, "trace-agent command incorrect, expected: %v, got: %v", expectedCommand, ctn.Command)
						}

						forbiddenMounts := map[string]struct{}{
							common.AuthVolumeName:            {},
							common.CriSocketVolumeName:       {},
							common.ProcdirVolumeName:         {},
							common.CgroupsVolumeName:         {},
							common.APMSocketVolumeName:       {},
							common.DogstatsdSocketVolumeName: {},
						}
						for _, m := range ctn.VolumeMounts {
							if _, found := forbiddenMounts[m.Name]; found {
								assert.Fail(t, "forbidden mount %s should be removed from trace-agent", m.Name)
							}
						}
						traceAgentFound = true
					}
				}
				if !traceAgentFound {
					assert.Fail(t, "trace-agent container not found")
				}

			},
		},
	}

	runTestCases(t, tests, runDDAReconcilerTest)
	runTestCases(t, tests, runFullReconcilerTest)
}

// createDatadogAgentWithClusterChecks creates a DatadogAgent with control plane
// monitoring and cluster checks (run on the cluster checks runner) enabled.
func createDatadogAgentWithClusterChecks(c client.Client, namespace, name string) *v2alpha1.DatadogAgent {
	dda := testutils.NewInitializedDatadogAgentBuilder(namespace, name).
		WithControlPlaneMonitoring(true).
		WithClusterChecksEnabled(true).
		WithClusterChecksUseCLCEnabled(true).
		Build()
	_ = c.Create(context.TODO(), dda)
	return dda
}

// Test_Control_Plane_Monitoring verifies that the provider resolved by the detector
// (and stamped onto the DDAI) drives the control plane monitoring configuration on
// the Cluster Agent. Provider detection itself is covered by detector/provider unit
// tests; here the provider is injected to exercise the end-to-end DDA->DDAI->feature path.
func Test_Control_Plane_Monitoring(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dcaName = "foo-cluster-agent"
	const dsName = "foo-agent"

	defaultRequeueDuration := 15 * time.Second

	tests := []testCase{
		{
			name:            "Control Plane Monitoring for Openshift",
			clusterProvider: "openshift-rhcos",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := createDatadogAgentWithClusterChecks(c, resourcesNamespace, resourcesName)
				_ = c.Create(context.TODO(), &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "etcd-metric-client",
						Namespace: resourcesNamespace,
					},
				})
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				verifyDCADeployment(t, c, resourcesName, resourcesNamespace, dcaName, "openshift")
				verifyEtcdMountsOpenshift(t, c, resourcesNamespace, dsName, "openshift")
			},
		},
		{
			name:            "Control Plane Monitoring with EKS",
			clusterProvider: kubernetes.EKSCloudProvider,
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				return createDatadogAgentWithClusterChecks(c, resourcesNamespace, resourcesName)
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				verifyDCADeployment(t, c, resourcesName, resourcesNamespace, dcaName, "eks")
			},
		},
		{
			// An unrecognized provider resolves to "default": no control plane
			// monitoring ConfigMap or volumes are created.
			name:            "Control Plane Monitoring with unsupported provider",
			clusterProvider: kubernetes.DefaultProvider,
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				return createDatadogAgentWithClusterChecks(c, resourcesNamespace, resourcesName)
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				verifyDCADeployment(t, c, resourcesName, resourcesNamespace, dcaName, "default")
			},
		},
	}

	runTestCases(t, tests, runDDAReconcilerTest)
}

func verifyDCADeployment(t *testing.T, c client.Client, ddaName, resourcesNamespace, expectedName string, provider string) {
	dcaDeployment := appsv1.Deployment{}
	err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: expectedName}, &dcaDeployment)
	assert.NoError(t, err, "Failed to get DCA deployment")

	cms := corev1.ConfigMapList{}
	err = c.List(context.TODO(), &cms, client.InNamespace(resourcesNamespace))
	assert.NoError(t, err, "Failed to list ConfigMaps")

	if provider == kubernetes.DefaultProvider {
		for _, cm := range cms.Items {
			assert.NotEqual(t, fmt.Sprintf("datadog-controlplane-monitoring-%s", provider), cm.ObjectMeta.Name,
				"Default provider should not create control plane monitoring ConfigMap")
		}
		for _, volume := range dcaDeployment.Spec.Template.Spec.Volumes {
			assert.NotEqual(t, "kube-apiserver-metrics-config", volume.Name,
				"Default provider should not have control plane volumes")
		}
	} else if provider == kubernetes.OpenshiftProvider || provider == kubernetes.EKSCloudProvider {
		cpCm := corev1.ConfigMap{}
		err := c.Get(context.TODO(), types.NamespacedName{
			Name:      fmt.Sprintf("datadog-controlplane-monitoring-%s", provider),
			Namespace: resourcesNamespace,
		}, &cpCm)
		assert.NoError(t, err, "Control plane monitoring ConfigMap should exist for provider %s", provider)

		verifyCheckMounts(t, dcaDeployment, provider, "kube-apiserver-metrics")
		verifyCheckMounts(t, dcaDeployment, provider, "kube-controller-manager")
		verifyCheckMounts(t, dcaDeployment, provider, "kube-scheduler")
	}
	if provider == kubernetes.OpenshiftProvider {
		verifyCheckMounts(t, dcaDeployment, provider, "etcd")
	}
}

func verifyCheckMounts(t *testing.T, dcaDeployment appsv1.Deployment, provider string, checkName string) {
	volumeToKeyMap := map[string]string{
		"kube-apiserver-metrics":  "kube_apiserver_metrics",
		"kube-controller-manager": "kube_controller_manager",
		"kube-scheduler":          "kube_scheduler",
		"etcd":                    "etcd",
	}
	configMapKey := volumeToKeyMap[checkName]

	assert.Contains(t, dcaDeployment.Spec.Template.Spec.Volumes, corev1.Volume{
		Name: fmt.Sprintf("%s-config", checkName),
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: fmt.Sprintf("datadog-controlplane-monitoring-%s", provider),
				},
				Items: []corev1.KeyToPath{
					{
						Key:  fmt.Sprintf("%s.yaml", configMapKey),
						Path: fmt.Sprintf("%s.yaml", configMapKey),
					},
				},
			},
		},
	})

	dcaContainer := dcaDeployment.Spec.Template.Spec.Containers[0]
	assert.Contains(t, dcaContainer.VolumeMounts, corev1.VolumeMount{
		Name:      fmt.Sprintf("%s-config", checkName),
		MountPath: fmt.Sprintf("/etc/datadog-agent/conf.d/%s.d", configMapKey),
		ReadOnly:  true,
	})
}

func verifyEtcdMountsOpenshift(t *testing.T, c client.Client, resourcesNamespace, dsName string, provider string) {
	expectedMounts := []corev1.VolumeMount{
		{
			Name:      "etcd-client-certs",
			MountPath: "/etc/etcd-certs",
			ReadOnly:  true,
		},
		{
			Name:      "disable-etcd-autoconf",
			MountPath: "/etc/datadog-agent/conf.d/etcd.d",
			ReadOnly:  false,
		},
	}

	// Node Agent
	ds := &appsv1.DaemonSet{}
	err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
	assert.NoError(t, err, "Failed to get DaemonSet %s/%s", resourcesNamespace, dsName)

	var coreAgentContainer *corev1.Container
	for _, container := range ds.Spec.Template.Spec.Containers {
		if container.Name == string(apicommon.CoreAgentContainerName) {
			coreAgentContainer = &container
			break
		}
	}

	assert.NotNil(t, coreAgentContainer, "core agent container not found in DaemonSet %s", dsName)

	for _, expectedMount := range expectedMounts {
		found := false
		for _, mount := range coreAgentContainer.VolumeMounts {
			if mount.Name == expectedMount.Name {
				found = true
				assert.Equal(t, expectedMount.MountPath, mount.MountPath, "Mount path mismatch for %s in core agent", expectedMount.Name)
				assert.Equal(t, expectedMount.ReadOnly, mount.ReadOnly, "ReadOnly mismatch for %s in core agent", expectedMount.Name)
				break
			}
		}
		assert.True(t, found, "Expected volume mount %s not found in core agent container", expectedMount.Name)
	}

	// Cluster Checks Runner
	deploymentList := appsv1.DeploymentList{}
	err = c.List(context.TODO(), &deploymentList, client.InNamespace(resourcesNamespace))
	assert.NoError(t, err, "Failed to list deployments")

	var ccrDeployment *appsv1.Deployment
	for _, deployment := range deploymentList.Items {
		if deployment.Name == "foo-cluster-checks-runner" {
			ccrDeployment = &deployment
			break
		}
	}

	assert.NotNil(t, ccrDeployment, "cluster-checks-runner deployment not found")

	var ccrContainer *corev1.Container
	for _, container := range ccrDeployment.Spec.Template.Spec.Containers {
		if container.Name == string(apicommon.ClusterChecksRunnersContainerName) {
			ccrContainer = &container
			break
		}
	}

	assert.NotNil(t, ccrContainer, "cluster-checks-runner container not found in deployment")

	for _, expectedMount := range expectedMounts {
		found := false
		for _, mount := range ccrContainer.VolumeMounts {
			if mount.Name == expectedMount.Name {
				found = true
				assert.Equal(t, expectedMount.MountPath, mount.MountPath, "Mount path mismatch for %s in CCR", expectedMount.Name)
				assert.Equal(t, expectedMount.ReadOnly, mount.ReadOnly, "ReadOnly mismatch for %s in CCR", expectedMount.Name)
				break
			}
		}
		assert.True(t, found, "Expected volume mount %s not found in cluster-checks-runner container", expectedMount.Name)
	}
}

// Test_COSProviderOverrides verifies that the GKE COS provider strips the
// `src` HostPath volume (and its system-probe mount) that oomkill and
// tcpqueuelength would otherwise add — the host has no /usr/src on COS nodes.
// The provider value flows from the DDA's `agent.datadoghq.com/cluster-provider` annotation,
// or from the DAP's annotation propagated onto the per-profile DDAI.
func Test_COSProviderOverrides(t *testing.T) {
	const resourcesName, resourcesNamespace = "foo", "bar"
	const defaultDsName = "foo-agent"
	const profileName = "cos-profile"
	const profileDsName = "cos-profile-agent"

	defaultRequeueDuration := 15 * time.Second

	cosProfile := &v1alpha1.DatadogAgentProfile{
		ObjectMeta: metav1.ObjectMeta{
			Name:      profileName,
			Namespace: resourcesNamespace,
			Annotations: map[string]string{
				kubernetes.ProviderAnnotationKey: kubernetes.GKECosProvider,
			},
		},
		Spec: v1alpha1.DatadogAgentProfileSpec{
			ProfileAffinity: &v1alpha1.ProfileAffinity{
				ProfileNodeAffinity: []corev1.NodeSelectorRequirement{
					{
						Key:      "foo",
						Operator: corev1.NodeSelectorOpIn,
						Values:   []string{"cos-profile"},
					},
				},
			},
			// Config is required by the DAP webhook validator. We don't need
			// any spec changes — the COS provider is signalled via the
			// metadata.annotations propagated to the DDAI.
			Config: &v2alpha1.DatadogAgentSpec{},
		},
	}

	// assertVolumes asserts the modules volume is always present (oomkill +
	// tcpqueuelength add it unconditionally) and the src volume is present iff
	// wantSrc is true.
	assertVolumes := func(t *testing.T, c client.Client, ns, name string, wantSrc bool) {
		t.Helper()
		ds := &appsv1.DaemonSet{}
		err := c.Get(context.TODO(), types.NamespacedName{Namespace: ns, Name: name}, ds)
		assert.NoError(t, err, "Failed to get DaemonSet %s/%s", ns, name)

		var sp *corev1.Container
		for i, ctn := range ds.Spec.Template.Spec.Containers {
			if ctn.Name == string(apicommon.SystemProbeContainerName) {
				sp = &ds.Spec.Template.Spec.Containers[i]
				break
			}
		}
		assert.NotNil(t, sp, "system-probe container not found on DaemonSet %s/%s", ns, name)

		hasModulesMount, hasSrcMount := false, false
		for _, m := range sp.VolumeMounts {
			if m.Name == common.ModulesVolumeName {
				hasModulesMount = true
			}
			if m.Name == common.SrcVolumeName {
				hasSrcMount = true
			}
		}
		assert.True(t, hasModulesMount, "system-probe modules volume mount missing on %s/%s", ns, name)
		assert.Equal(t, wantSrc, hasSrcMount, "system-probe src volume mount: want=%v got=%v on %s/%s", wantSrc, hasSrcMount, ns, name)

		hasModulesVol, hasSrcVol := false, false
		for _, v := range ds.Spec.Template.Spec.Volumes {
			if v.Name == common.ModulesVolumeName {
				hasModulesVol = true
			}
			if v.Name == common.SrcVolumeName {
				hasSrcVol = true
			}
		}
		assert.True(t, hasModulesVol, "pod-level modules volume missing on %s/%s", ns, name)
		assert.Equal(t, wantSrc, hasSrcVol, "pod-level src volume: want=%v got=%v on %s/%s", wantSrc, hasSrcVol, ns, name)
	}

	// buildDDA returns a DDA with oomkill + tcpqueuelength enabled. Caller
	// may layer annotations via opts.
	buildDDA := func(annotations map[string]string) *v2alpha1.DatadogAgent {
		b := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
			WithOOMKillEnabled(true)
		if len(annotations) > 0 {
			b = b.WithAnnotations(annotations)
		}
		dda := b.Build()
		dda.Spec.Features.TCPQueueLength = &v2alpha1.TCPQueueLengthFeatureConfig{
			Enabled: ptr.To(true),
		}
		return dda
	}

	tests := []testCase{
		{
			name: "[cos] baseline DDA no annotation: src volume present on default DS",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := buildDDA(nil)
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				assertVolumes(t, c, resourcesNamespace, defaultDsName, true)
			},
		},
		{
			name: "[cos] DDA with gke-cos annotation strips src volume on default DS",
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := buildDDA(map[string]string{
					kubernetes.ProviderAnnotationKey: kubernetes.GKECosProvider,
				})
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				assertVolumes(t, c, resourcesNamespace, defaultDsName, false)
			},
		},
		{
			name: "[cos] DDA without annotation, DAP with gke-cos strips src on profile DS only",
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}, &v1alpha1.DatadogAgentInternal{}).
				WithObjects(cosProfile),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				dda := buildDDA(nil)
				_ = c.Create(context.TODO(), dda)
				return dda
			},
			profile:         cosProfile,
			profilesEnabled: true,
			want:            reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr:         false,
			wantFunc: func(t *testing.T, c client.Client) {
				// Profile DDAI inherited the DAP's COS annotation → src stripped.
				assertVolumes(t, c, resourcesNamespace, profileDsName, false)
				// Default DDAI has no provider annotation → src present.
				assertVolumes(t, c, resourcesNamespace, defaultDsName, true)
			},
		},
	}

	runTestCases(t, tests, runFullReconcilerTest)
}

func Test_ProfileAPMOverrideAddsDDAOwnedLocalAgentServicePort(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const profileName = "apm-profile"
	defaultRequeueDuration := 15 * time.Second

	dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
		WithAPMEnabled(false).
		BuildWithDefaults()
	localAgentServiceName := constants.GetLocalAgentServiceName(resourcesName, &dda.Spec)
	platformInfo := kubernetes.NewPlatformInfoFromVersionMaps(&version.Info{GitVersion: "1.32.0"}, nil, nil)

	newAPMProfile := func(name string, apm *v2alpha1.APMFeatureConfig) *v1alpha1.DatadogAgentProfile {
		return &v1alpha1.DatadogAgentProfile{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: resourcesNamespace,
			},
			Spec: v1alpha1.DatadogAgentProfileSpec{
				ProfileAffinity: &v1alpha1.ProfileAffinity{
					ProfileNodeAffinity: []corev1.NodeSelectorRequirement{
						{
							Key:      "profile",
							Operator: corev1.NodeSelectorOpIn,
							Values:   []string{name},
						},
					},
				},
				Config: &v2alpha1.DatadogAgentSpec{
					Features: &v2alpha1.DatadogFeatures{
						APM: apm,
					},
				},
			},
		}
	}
	profile := newAPMProfile(profileName, &v2alpha1.APMFeatureConfig{
		Enabled: ptr.To(true),
	})
	conflictingProfileA := newAPMProfile("apm-profile-a", &v2alpha1.APMFeatureConfig{
		Enabled: ptr.To(true),
		HostPortConfig: &v2alpha1.HostPortConfig{
			Enabled: ptr.To(true),
			Port:    ptr.To[int32](8126),
		},
	})
	conflictingProfileB := newAPMProfile("apm-profile-b", &v2alpha1.APMFeatureConfig{
		Enabled: ptr.To(true),
		HostPortConfig: &v2alpha1.HostPortConfig{
			Enabled: ptr.To(true),
			Port:    ptr.To[int32](9126),
		},
	})

	tests := []testCase{
		{
			name: "profile APM override adds trace port to DDA-owned local Agent Service",
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}, &v1alpha1.DatadogAgentInternal{}).
				WithObjects(profile),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				ddaCopy := dda.DeepCopy()
				_ = c.Create(context.TODO(), ddaCopy)
				return ddaCopy
			},
			profilesEnabled: true,
			platformInfo:    &platformInfo,
			want:            reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr:         false,
			wantFunc: func(t *testing.T, c client.Client) {
				service := &corev1.Service{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: localAgentServiceName}, service)
				assert.NoError(t, err)
				assert.Equal(t, "true", service.Labels[store.ManagedByDDAControllerLabelKey])

				apmPort := findServicePortByName(service.Spec.Ports, constants.DefaultApmPortName)
				assert.NotNil(t, apmPort)
				assert.Equal(t, corev1.ProtocolTCP, apmPort.Protocol)
				assert.Equal(t, int32(constants.DefaultApmPort), apmPort.Port)
				assert.Equal(t, intstr.FromInt(int(constants.DefaultApmPort)), apmPort.TargetPort)

				defaultDDAI := &v1alpha1.DatadogAgentInternal{}
				err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: resourcesName}, defaultDDAI)
				assert.NoError(t, err)
				assert.False(t, ptr.Deref(defaultDDAI.Spec.Features.APM.Enabled, true))

				profileDDAI := &v1alpha1.DatadogAgentInternal{}
				err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: profileName}, profileDDAI)
				assert.NoError(t, err)
				assert.True(t, ptr.Deref(profileDDAI.Spec.Features.APM.Enabled, false))
			},
		},
		{
			name: "conflicting profile APM override rejects conflicting profile and reconciles accepted profile",
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}, &v1alpha1.DatadogAgentInternal{}).
				WithObjects(conflictingProfileA, conflictingProfileB),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				ddaCopy := dda.DeepCopy()
				_ = c.Create(context.TODO(), ddaCopy)
				return ddaCopy
			},
			profilesEnabled: true,
			platformInfo:    &platformInfo,
			want:            reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr:         false,
			wantFunc: func(t *testing.T, c client.Client) {
				service := &corev1.Service{}
				err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: localAgentServiceName}, service)
				assert.NoError(t, err)
				assert.Equal(t, "true", service.Labels[store.ManagedByDDAControllerLabelKey])

				apmPort := findServicePortByName(service.Spec.Ports, constants.DefaultApmPortName)
				assert.NotNil(t, apmPort)
				assert.Equal(t, int32(8126), apmPort.Port)
				assert.Equal(t, intstr.FromInt(int(constants.DefaultApmPort)), apmPort.TargetPort)

				appliedProfile := &v1alpha1.DatadogAgentProfile{}
				err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: "apm-profile-a"}, appliedProfile)
				assert.NoError(t, err)
				assert.Equal(t, metav1.ConditionTrue, appliedProfile.Status.Applied)

				conflictingProfile := &v1alpha1.DatadogAgentProfile{}
				err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: "apm-profile-b"}, conflictingProfile)
				assert.NoError(t, err)
				assert.Equal(t, metav1.ConditionFalse, conflictingProfile.Status.Applied)
				assert.Contains(t, profileConditionMessage(conflictingProfile.Status.Conditions, agentprofile.AppliedConditionType), "port \"traceport\" conflicts")

				appliedDDAI := &v1alpha1.DatadogAgentInternal{}
				err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: "apm-profile-a"}, appliedDDAI)
				assert.NoError(t, err)

				conflictingDDAI := &v1alpha1.DatadogAgentInternal{}
				err = c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: "apm-profile-b"}, conflictingDDAI)
				assert.True(t, apierrors.IsNotFound(err), "conflicting profile DDAI should not be rendered")
			},
		},
	}

	runTestCases(t, tests, runFullReconcilerTest)
}

func TestReconcile_PrivateActionRunnerSharedConfigFile(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		monolithic   bool
	}{
		{name: "split with args override", config: "private_action_runner: {task_concurrency: 7, actions_allowlist: []}"},
		{name: "monolithic", config: "private_action_runner: {enabled: true, task_concurrency: 7, actions_allowlist: []}", monolithic: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dda := testutils.NewInitializedDatadogAgentBuilder("bar", "foo").Build()
			dda.Annotations = map[string]string{
				featureutils.EnablePrivateActionRunnerAnnotation:     "true",
				featureutils.PrivateActionRunnerConfigDataAnnotation: tc.config,
			}
			coreOverride := &v2alpha1.DatadogAgentGenericContainer{}
			if tc.monolithic {
				dda.Annotations[featureutils.EnablePrivateActionRunnerSplitAnnotation] = "false"
				coreOverride.Command = []string{"agent", "run", "--pidfile=/tmp/agent.pid"}
			} else {
				coreOverride.Args = []string{"--pidfile=/tmp/agent.pid"}
			}
			dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
					apicommon.CoreAgentContainerName: coreOverride,
				}},
			}

			runFullReconcilerTest(t, testCase{
				dda:  dda,
				want: reconcile.Result{RequeueAfter: 15 * time.Second},
				wantFunc: func(t *testing.T, c client.Client) {
					ctx := context.Background()
					ds := &appsv1.DaemonSet{}
					assert.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: dda.Namespace, Name: dda.Name + "-agent"}, ds))

					config := &corev1.ConfigMap{}
					assert.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: dda.Namespace, Name: dda.Name + "-privateactionrunner"}, config))
					assert.Equal(t, tc.config, config.Data["privateactionrunner.yaml"])

					mounts := map[apicommon.AgentContainerName]corev1.VolumeMount{}
					for _, container := range ds.Spec.Template.Spec.Containers {
						name := apicommon.AgentContainerName(container.Name)
						for _, mount := range container.VolumeMounts {
							if mount.MountPath == par.PrivateActionRunnerConfigPath {
								mounts[name] = mount
							}
						}
						if name == apicommon.CoreAgentContainerName {
							if tc.monolithic {
								assert.Equal(t, coreOverride.Command, container.Command)
								assert.Equal(t, []string{"-E=" + par.PrivateActionRunnerConfigPath}, container.Args)
								for _, env := range container.Env {
									assert.NotEqual(t, par.DDPAREnabled, env.Name)
									assert.NotEqual(t, par.DDPARTaskConcurrency, env.Name)
								}
							} else {
								assert.Equal(t, coreOverride.Args, container.Args)
								assert.Contains(t, container.Env, corev1.EnvVar{Name: par.DDPAREnabled, Value: "true"})
								assert.Contains(t, container.Env, corev1.EnvVar{Name: "DD_PRIVATE_ACTION_RUNNER_SPLIT_ENABLED", Value: "true"})
								assert.Contains(t, container.Env, corev1.EnvVar{Name: par.DDPARTaskConcurrency, Value: "7"})
							}
						}
					}
					assert.Contains(t, mounts, apicommon.CoreAgentContainerName)
					assert.Equal(t, mounts[apicommon.CoreAgentContainerName], mounts[apicommon.PrivateActionRunnerContainerName])
					assert.True(t, mounts[apicommon.CoreAgentContainerName].ReadOnly)
				},
			}, ReconcilerOptions{})
		})
	}
}

func profileConditionMessage(conditions []metav1.Condition, conditionType string) string {
	for _, condition := range conditions {
		if condition.Type == conditionType {
			return condition.Message
		}
	}
	return ""
}

func verifyDaemonsetContainers(t *testing.T, c client.Client, resourcesNamespace, dsName string, expectedContainers []string) {
	ds := &appsv1.DaemonSet{}
	err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
	assert.NoError(t, err, "Failed to get DaemonSet %s/%s", resourcesNamespace, dsName)

	dsContainers := []string{}
	for _, container := range ds.Spec.Template.Spec.Containers {
		dsContainers = append(dsContainers, container.Name)
	}

	sort.Strings(dsContainers)
	sort.Strings(expectedContainers)
	assert.Equal(t, expectedContainers, dsContainers, "Container names don't match")
}

func verifySystemdHostMounts(t *testing.T, c client.Client, resourcesNamespace, dsName string) {
	expected := []struct {
		name         string
		hostPath     string
		hostPathType corev1.HostPathType
		readOnly     bool
	}{
		{"host-machine-id", "/etc/machine-id", corev1.HostPathFile, true},
		{"host-manager-bus-socket", "/run/dbus/system_bus_socket", corev1.HostPathSocket, true},
		{"host-journald-runtime", "/run/systemd/journal", corev1.HostPathDirectory, true},
		{"host-persistent-journal", "/var/log/journal", corev1.HostPathDirectory, false},
		{"host-volatile-journal", "/run/log/journal", corev1.HostPathDirectory, false},
	}

	ds := &appsv1.DaemonSet{}
	err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
	assert.NoError(t, err, "Failed to get DaemonSet %s/%s", resourcesNamespace, dsName)

	volumesByName := map[string]corev1.Volume{}
	for _, volume := range ds.Spec.Template.Spec.Volumes {
		volumesByName[volume.Name] = volume
	}

	containers := getDsContainers(c, resourcesNamespace, dsName)
	privateActionRunner, found := containers[apicommon.PrivateActionRunnerContainerName]
	assert.True(t, found, "private-action-runner container not found")
	mountsByName := map[string]corev1.VolumeMount{}
	for _, mount := range privateActionRunner.VolumeMounts {
		mountsByName[mount.Name] = mount
		assert.NotEqual(t, common.HostRunMountPath, mount.MountPath, "the broad host /run path must not be mounted")
	}

	for _, want := range expected {
		volume, found := volumesByName[want.name]
		assert.True(t, found, "volume %s not found", want.name)
		assert.NotNil(t, volume.HostPath, "volume %s is not a HostPath", want.name)
		assert.NotNil(t, volume.HostPath.Type, "volume %s has no HostPath type", want.name)
		assert.Equal(t, want.hostPath, volume.HostPath.Path)
		assert.Equal(t, want.hostPathType, *volume.HostPath.Type)

		mount, found := mountsByName[want.name]
		assert.True(t, found, "volume mount %s not found", want.name)
		assert.Equal(t, "/host"+want.hostPath, mount.MountPath)
		assert.Equal(t, want.readOnly, mount.ReadOnly)
	}
}

func verifyPacketCaptureSocket(t *testing.T, c client.Client, resourcesNamespace, dsName string) {
	ds := &appsv1.DaemonSet{}
	err := c.Get(context.TODO(), types.NamespacedName{Namespace: resourcesNamespace, Name: dsName}, ds)
	assert.NoError(t, err, "Failed to get DaemonSet %s/%s", resourcesNamespace, dsName)
	assertNoDanglingVolumeMounts(t, ds.Spec.Template.Spec)

	found := false
	for _, volume := range ds.Spec.Template.Spec.Volumes {
		if volume.Name == "sysprobe-capture-socket-dir" {
			found = true
			assert.NotNil(t, volume.EmptyDir, "capture socket volume should be an emptyDir")
		}
	}
	assert.True(t, found, "capture socket volume not found")

	socketEnv := corev1.EnvVar{Name: "DD_PACKET_CAPTURE_SOCKET", Value: "/var/run/sysprobe-capture/capture.sock"}
	containers := getDsContainers(c, resourcesNamespace, dsName)
	for name, wantReadOnly := range map[apicommon.AgentContainerName]bool{
		apicommon.SystemProbeContainerName:         false,
		apicommon.PrivateActionRunnerContainerName: true,
	} {
		container, ok := containers[name]
		assert.True(t, ok, "%s container not found", name)

		var captureMount *corev1.VolumeMount
		for i := range container.VolumeMounts {
			mount := container.VolumeMounts[i]
			if mount.Name == "sysprobe-capture-socket-dir" {
				captureMount = &mount
			}
			if name == apicommon.PrivateActionRunnerContainerName {
				assert.NotEqual(t, common.SystemProbeSocketVolumeName, mount.Name, "the full system-probe socket must not be mounted in the runner")
			}
		}
		assert.NotNil(t, captureMount, "capture socket mount not found in %s", name)
		if captureMount != nil {
			assert.Equal(t, "/var/run/sysprobe-capture", captureMount.MountPath)
			assert.Equal(t, wantReadOnly, captureMount.ReadOnly)
		}
		assert.Contains(t, container.Env, socketEnv)
	}
}

func assertNoDanglingVolumeMounts(t *testing.T, podSpec corev1.PodSpec) {
	t.Helper()

	volumes := map[string]struct{}{}
	for _, volume := range podSpec.Volumes {
		volumes[volume.Name] = struct{}{}
	}

	for _, container := range podSpec.InitContainers {
		for _, mount := range container.VolumeMounts {
			_, found := volumes[mount.Name]
			assert.True(t, found, "init container %s has mount %s without a matching volume", container.Name, mount.Name)
		}
	}
	for _, container := range podSpec.Containers {
		for _, mount := range container.VolumeMounts {
			_, found := volumes[mount.Name]
			assert.True(t, found, "container %s has mount %s without a matching volume", container.Name, mount.Name)
		}
	}
}

func assertNoEnvVarInPodSpec(t *testing.T, podSpec corev1.PodSpec, name string) {
	t.Helper()

	for _, container := range podSpec.InitContainers {
		for _, env := range container.Env {
			assert.NotEqual(t, name, env.Name, "init container %s should not have env var %s", container.Name, name)
		}
	}
	for _, container := range podSpec.Containers {
		for _, env := range container.Env {
			assert.NotEqual(t, name, env.Name, "container %s should not have env var %s", container.Name, name)
		}
	}
}

func assertSeccompSecurityMountReadOnly(t *testing.T, podSpec corev1.PodSpec) {
	t.Helper()

	for _, container := range podSpec.InitContainers {
		if container.Name != string(apicommon.SeccompSetupContainerName) {
			continue
		}
		for _, mount := range container.VolumeMounts {
			if mount.Name == common.SeccompSecurityVolumeName {
				assert.True(t, mount.ReadOnly, "init container %s should mount %s read-only", container.Name, mount.Name)
				return
			}
		}
	}
}

func verifyPDB(t *testing.T, c client.Client) {
	pdbList := policyv1.PodDisruptionBudgetList{}
	err := c.List(context.TODO(), &pdbList)
	assert.NoError(t, err, "Failed to list PodDisruptionBudgets")
	assert.True(t, len(pdbList.Items) == 2, "Expected 2 PDBs, got %d", len(pdbList.Items))

	dcaPDB := pdbList.Items[0]
	assert.Equal(t, "foo-cluster-agent-pdb", dcaPDB.Name)
	assert.Equal(t, intstr.FromInt(1), *dcaPDB.Spec.MinAvailable)
	assert.Nil(t, dcaPDB.Spec.MaxUnavailable)

	ccrPDB := pdbList.Items[1]
	assert.Equal(t, "foo-cluster-checks-runner-pdb", ccrPDB.Name)
	assert.Equal(t, intstr.FromInt(1), *ccrPDB.Spec.MaxUnavailable)
	assert.Nil(t, ccrPDB.Spec.MinAvailable)
}
func Test_DDAI_Reconcile(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"

	defaultRequeueDuration := 15 * time.Second

	dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).BuildWithDefaults()

	// Define profile for the test that needs it
	fooProfile := &v1alpha1.DatadogAgentProfile{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foo-profile",
			Namespace: resourcesNamespace,
		},
		Spec: v1alpha1.DatadogAgentProfileSpec{
			ProfileAffinity: &v1alpha1.ProfileAffinity{
				ProfileNodeAffinity: []corev1.NodeSelectorRequirement{
					{
						Key:      "foo",
						Operator: corev1.NodeSelectorOpIn,
						Values:   []string{"foo-profile"},
					},
				},
			},
			Config: &v2alpha1.DatadogAgentSpec{
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {
						Labels: map[string]string{
							"foo": "bar",
						},
					},
				},
			},
		},
	}

	tests := []testCase{
		{
			name: "[ddai] Create DDAI from minimal DDA",
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}, &v1alpha1.DatadogAgentInternal{}),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				ddaCopy := dda.DeepCopy()
				_ = c.Create(context.TODO(), ddaCopy)
				return ddaCopy
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedDDAI := getBaseDDAI(dda)
				setDDAIHash(t, &expectedDDAI)
				verifyDDAI(t, c, []v1alpha1.DatadogAgentInternal{expectedDDAI})
			},
		},
		{
			name: "[ddai] Create DDAI from customized DDA",
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}, &v1alpha1.DatadogAgentInternal{}),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				ddaCustom := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithDCAToken("abcdefghijklmnopqrstuvwxyz").
					WithCredentialsFromSecret("custom-secret", "api", "custom-secret2", "app").
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Labels: map[string]string{
							"custom-label": "custom-value",
						},
					}).
					WithClusterChecksEnabled(true).
					WithClusterChecksUseCLCEnabled(true).
					BuildWithDefaults()
				_ = c.Create(context.TODO(), ddaCustom)
				return ddaCustom
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				baseDDAI := getBaseDDAI(dda)
				expectedDDAI := baseDDAI.DeepCopy()
				expectedDDAI.Spec.Features.ClusterChecks.UseClusterChecksRunners = ptr.To(true)
				expectedDDAI.Spec.Global.Credentials = &v2alpha1.DatadogCredentials{
					APISecret: &v2alpha1.SecretConfig{
						SecretName: "custom-secret",
						KeyName:    "api",
					},
					AppSecret: &v2alpha1.SecretConfig{
						SecretName: "custom-secret2",
						KeyName:    "app",
					},
				}
				expectedDDAI.Spec.Global.ClusterAgentTokenSecret = &v2alpha1.SecretConfig{
					SecretName: "foo-token",
					KeyName:    "token",
				}
				expectedDDAI.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {
						Labels: map[string]string{
							"custom-label": "custom-value",
						},
						Annotations: map[string]string{
							"checksum/dca-token-custom-config": "0c85492446fadac292912bb6d5fc3efd",
						},
					},
					v2alpha1.ClusterAgentComponentName: {
						Annotations: map[string]string{
							"checksum/dca-token-custom-config": "0c85492446fadac292912bb6d5fc3efd",
						},
					},
					v2alpha1.ClusterChecksRunnerComponentName: {
						Annotations: map[string]string{
							"checksum/dca-token-custom-config": "0c85492446fadac292912bb6d5fc3efd",
						},
					},
				}
				setDDAIHash(t, expectedDDAI)
				verifyDDAI(t, c, []v1alpha1.DatadogAgentInternal{*expectedDDAI})
			},
		},
		{
			name: "[ddai] Explicitly disabled service discovery remains disabled in DDAI",
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}, &v1alpha1.DatadogAgentInternal{}),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				ddaSD := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
					WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{
						Image: &v2alpha1.AgentImageConfig{Tag: "7.78.0"},
					}).
					Build()
				ddaSD.Spec.Features.ServiceDiscovery = &v2alpha1.ServiceDiscoveryFeatureConfig{
					Enabled: ptr.To(false),
				}
				_ = c.Create(context.TODO(), ddaSD)
				return ddaSD
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				ddai := getSingleDDAI(t, c)
				assert.NotNil(t, ddai.Spec.Features.ServiceDiscovery)
				assert.NotNil(t, ddai.Spec.Features.ServiceDiscovery.Enabled)
				assert.False(t, *ddai.Spec.Features.ServiceDiscovery.Enabled)
			},
		},
		{
			name: "[ddai] Create DDAI from minimal DDA and default profile",
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}, &v1alpha1.DatadogAgentInternal{}),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				ddaCopy := dda.DeepCopy()
				_ = c.Create(context.TODO(), ddaCopy)
				return ddaCopy
			},
			profilesEnabled: true,
			want:            reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr:         false,
			wantFunc: func(t *testing.T, c client.Client) {
				expectedDDAI := getDefaultDDAI(dda)
				setDDAIHash(t, &expectedDDAI)
				verifyDDAI(t, c, []v1alpha1.DatadogAgentInternal{expectedDDAI})
			},
		},
		{
			name: "[ddai] Create DDAI from minimal DDA and user created profile",
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}, &v1alpha1.DatadogAgentInternal{}).
				WithObjects(fooProfile),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				ddaCopy := dda.DeepCopy()
				_ = c.Create(context.TODO(), ddaCopy)
				return ddaCopy
			},
			profilesEnabled: true,
			profile:         fooProfile,
			want:            reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr:         false,
			wantFunc: func(t *testing.T, c client.Client) {
				defaultDDAI := getDefaultDDAI(dda)
				setDDAIHash(t, &defaultDDAI)

				profileDDAI := getBaseDDAI(dda)
				profileDDAI.Name = "foo-profile"
				profileDDAI.Labels[constants.ProfileLabelKey] = "foo-profile"
				profileDDAI.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.ClusterAgentComponentName: {
						Disabled: ptr.To(true),
					},
					v2alpha1.ClusterChecksRunnerComponentName: {
						Disabled: ptr.To(true),
					},
					v2alpha1.OtelAgentGatewayComponentName: {
						Disabled: ptr.To(true),
					},
					v2alpha1.NodeAgentComponentName: {
						Name: ptr.To("foo-profile-agent"),
						Labels: map[string]string{
							"foo":                     "bar",
							constants.ProfileLabelKey: "foo-profile",
						},
						Affinity: &corev1.Affinity{
							NodeAffinity: &corev1.NodeAffinity{
								RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
									NodeSelectorTerms: []corev1.NodeSelectorTerm{
										{
											MatchExpressions: []corev1.NodeSelectorRequirement{
												{
													Key:      "foo",
													Operator: corev1.NodeSelectorOpIn,
													Values:   []string{"foo-profile"},
												},
												{
													Key:      agentprofile.NodeLabelKey(dda.Namespace),
													Operator: corev1.NodeSelectorOpIn,
													Values:   []string{"foo-profile"},
												},
											},
										},
									},
								},
							},
							PodAntiAffinity: &corev1.PodAntiAffinity{
								RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{
									{
										LabelSelector: &metav1.LabelSelector{
											MatchExpressions: []metav1.LabelSelectorRequirement{
												{
													Key:      apicommon.AgentDeploymentComponentLabelKey,
													Operator: metav1.LabelSelectorOpIn,
													Values:   []string{string(apicommon.CoreAgentContainerName)},
												},
											},
										},
										TopologyKey: "kubernetes.io/hostname",
									},
								},
							},
						},
					},
				}
				setDDAIHash(t, &profileDDAI)
				verifyDDAI(t, c, []v1alpha1.DatadogAgentInternal{defaultDDAI, profileDDAI})
			},
		},
	}

	runTestCases(t, tests, runDDAReconcilerTest)
	runTestCases(t, tests, runFullReconcilerTest)
}

// Test_StaleAgentPodCleanup tests that agent pods whose profile assignment has changed are deleted.
// It exercises both code paths:
//   - DDA-only path via runDDAReconcilerTest: reconcileInstance
//   - Full path via runFullReconcilerTest (DDA + DDAI reconcilers): reconcileInstance → reconcileProfiles → cleanupPodsForProfilesThatNoLongerApply
func Test_StaleAgentPodCleanup(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"

	defaultRequeueDuration := 15 * time.Second

	dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).BuildWithDefaults()

	// newProfile selects nodes with label role=new-profile.
	// Config.Override is set for compatibility with profile validation.
	newProfile := &v1alpha1.DatadogAgentProfile{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "new-profile",
			Namespace: resourcesNamespace,
		},
		Spec: v1alpha1.DatadogAgentProfileSpec{
			ProfileAffinity: &v1alpha1.ProfileAffinity{
				ProfileNodeAffinity: []corev1.NodeSelectorRequirement{
					{
						Key:      "role",
						Operator: corev1.NodeSelectorOpIn,
						Values:   []string{"new-profile"},
					},
				},
			},
			Config: &v2alpha1.DatadogAgentSpec{
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {},
				},
			},
		},
	}
	// profileChangeNode has been relabeled so it now matches new-profile
	profileChangeNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1",
			Labels: map[string]string{
				"role": "new-profile",
			},
		},
	}
	// stalePod is still running on node1 but was created by the old-profile DaemonSet
	stalePod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "agent-stale-pod",
			Namespace: resourcesNamespace,
			Labels: map[string]string{
				apicommon.AgentDeploymentComponentLabelKey: constants.DefaultAgentResourceSuffix,
				constants.ProfileLabelKey:                  "old-profile",
			},
		},
		Spec: corev1.PodSpec{
			NodeName: "node1",
		},
	}

	tests := []testCase{
		{
			name:            "stale agent pods from old profile are deleted when node profile assignment changes",
			profilesEnabled: true,
			nodes:           []client.Object{profileChangeNode},
			clientBuilder: fake.NewClientBuilder().
				WithStatusSubresource(&v2alpha1.DatadogAgent{}, &v1alpha1.DatadogAgentProfile{}).
				WithObjects(newProfile, stalePod),
			loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
				ddaCopy := dda.DeepCopy()
				_ = c.Create(context.TODO(), ddaCopy)
				return ddaCopy
			},
			want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
			wantErr: false,
			wantFunc: func(t *testing.T, c client.Client) {
				podList := corev1.PodList{}
				err := c.List(context.TODO(), &podList, client.InNamespace(resourcesNamespace))
				assert.NoError(t, err)
				assert.Empty(t, podList.Items,
					"stale agent pods from old profile should be deleted when node profile assignment changes")
			},
		},
	}

	runTestCases(t, tests, runDDAReconcilerTest)
	runTestCases(t, tests, runFullReconcilerTest)
}

func verifyDDAI(t *testing.T, c client.Client, expectedDDAI []v1alpha1.DatadogAgentInternal) {
	ddaiList := v1alpha1.DatadogAgentInternalList{}
	err := c.List(context.TODO(), &ddaiList)
	assert.NoError(t, err, "Failed to list DatadogAgentInternal resources")
	assert.Equal(t, len(expectedDDAI), len(ddaiList.Items), "DDAI count mismatch")
	for i := range ddaiList.Items {
		// clear managed fields
		ddaiList.Items[i].ObjectMeta.ManagedFields = nil
		// type meta is only added when merging ddais
		ddaiList.Items[i].TypeMeta = metav1.TypeMeta{}
		// clear status since full reconciler is setting it
		ddaiList.Items[i].Status = v1alpha1.DatadogAgentInternalStatus{}
		// reset resource version to 1 since full reconciler is incrementing it
		ddaiList.Items[i].ObjectMeta.ResourceVersion = "1"

	}
	assert.ElementsMatch(t, expectedDDAI, ddaiList.Items, "DDAI resources don't match")
}

func getSingleDDAI(t *testing.T, c client.Client) v1alpha1.DatadogAgentInternal {
	t.Helper()

	ddaiList := v1alpha1.DatadogAgentInternalList{}
	err := c.List(context.TODO(), &ddaiList)
	assert.NoError(t, err, "Failed to list DatadogAgentInternal resources")
	assert.Len(t, ddaiList.Items, 1, "Expected exactly one DatadogAgentInternal resource")

	return ddaiList.Items[0]
}

func getBaseDDAI(dda *v2alpha1.DatadogAgent) v1alpha1.DatadogAgentInternal {
	var features *v2alpha1.DatadogFeatures
	if dda.Spec.Features != nil {
		features = dda.Spec.Features.DeepCopy()
	}

	var globalConfig *v2alpha1.GlobalConfig
	if dda.Spec.Global != nil {
		globalConfig = dda.Spec.Global.DeepCopy()
	}

	expectedDDAI := v1alpha1.DatadogAgentInternal{
		ObjectMeta: metav1.ObjectMeta{
			Name:            dda.Name,
			Namespace:       dda.Namespace,
			ResourceVersion: "1",
			Labels: map[string]string{
				apicommon.DatadogAgentNameLabelKey: dda.Name,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion:         "datadoghq.com/v2alpha1",
					Kind:               "DatadogAgent",
					Name:               dda.Name,
					Controller:         ptr.To(true),
					BlockOwnerDeletion: ptr.To(true),
				},
			},
			Finalizers: []string{constants.DatadogAgentInternalFinalizer},
		},
		Spec: v2alpha1.DatadogAgentSpec{
			Features: features,
			Global:   globalConfig,
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {},
			},
		},
	}
	expectedDDAI.Spec.Global.Credentials = &v2alpha1.DatadogCredentials{
		APISecret: &v2alpha1.SecretConfig{
			SecretName: "foo-secret",
			KeyName:    "api_key",
		},
		AppSecret: &v2alpha1.SecretConfig{
			SecretName: "foo-secret",
			KeyName:    "app_key",
		},
	}

	expectedDDAI.Spec.Global.ClusterAgentTokenSecret = &v2alpha1.SecretConfig{
		SecretName: "foo-token",
		KeyName:    "token",
	}

	return expectedDDAI
}

func getDefaultDDAI(dda *v2alpha1.DatadogAgent) v1alpha1.DatadogAgentInternal {
	expectedDDAI := getBaseDDAI(dda)
	expectedDDAI.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
		v2alpha1.NodeAgentComponentName: {
			Affinity: &corev1.Affinity{
				NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{
							{
								MatchExpressions: []corev1.NodeSelectorRequirement{
									{
										Key:      agentprofile.NodeLabelKey(dda.Namespace),
										Operator: corev1.NodeSelectorOpDoesNotExist,
									},
								},
							},
						},
					},
				},
				PodAntiAffinity: &corev1.PodAntiAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{
						{
							LabelSelector: &metav1.LabelSelector{
								MatchExpressions: []metav1.LabelSelectorRequirement{
									{
										Key:      apicommon.AgentDeploymentComponentLabelKey,
										Operator: metav1.LabelSelectorOpIn,
										Values:   []string{string(apicommon.CoreAgentContainerName)},
									},
								},
							},
							TopologyKey: "kubernetes.io/hostname",
						},
					},
				},
			},
		},
	}
	return expectedDDAI
}

func setDDAIHash(t *testing.T, ddai *v1alpha1.DatadogAgentInternal) {
	t.Helper()

	_, err := comparison.SetMD5GenerationAnnotation(&ddai.ObjectMeta, ddai.Spec, constants.MD5DDAIDeploymentAnnotationKey)
	assert.NoError(t, err, "failed to compute DDAI spec hash")
}

func serviceDiscoveryEnabledForInheritedDefaultImage() bool {
	return pkgutils.IsAboveMinVersion(images.AgentLatestVersion, "7.78.0-0", nil)
}

func expectedAgentContainersForInheritedDefaultImage() []string {
	containers := []string{
		string(apicommon.CoreAgentContainerName),
		string(apicommon.TraceAgentContainerName),
	}
	if serviceDiscoveryEnabledForInheritedDefaultImage() {
		containers = append(containers, string(apicommon.SystemProbeContainerName))
	}
	return containers
}

func expectedSingleContainerStrategyContainersForInheritedDefaultImage() []string {
	if serviceDiscoveryEnabledForInheritedDefaultImage() {
		return expectedAgentContainersForInheritedDefaultImage()
	}
	return []string{string(apicommon.UnprivilegedSingleAgentContainerName)}
}

func verifyOtelAgentGatewayDeployment(t *testing.T, c client.Client, namespace, ddaName string) {
	deploymentName := fmt.Sprintf("%s-otel-agent-gateway", ddaName)
	deployment := &appsv1.Deployment{}
	err := c.Get(context.TODO(), types.NamespacedName{
		Namespace: namespace,
		Name:      deploymentName,
	}, deployment)
	assert.NoError(t, err, "Failed to get OTel Agent Gateway Deployment %s/%s", namespace, deploymentName)

	// Verify deployment has correct labels
	assert.Contains(t, deployment.Labels, apicommon.AgentDeploymentComponentLabelKey)

	// Verify at least one container exists
	assert.NotEmpty(t, deployment.Spec.Template.Spec.Containers, "Deployment should have at least one container")
}

func verifyOtelAgentGatewayStatus(t *testing.T, c client.Client, namespace, ddaName string) {
	dda := &v2alpha1.DatadogAgent{}
	err := c.Get(context.TODO(), types.NamespacedName{
		Namespace: namespace,
		Name:      ddaName,
	}, dda)
	assert.NoError(t, err, "Failed to get DatadogAgent %s/%s", namespace, ddaName)

	// Check if status is set in DDA or DDAI
	otelStatus := dda.Status.OtelAgentGateway
	var otelCondition *metav1.Condition

	if otelStatus == nil {
		// Status might be in DDAI if full reconciler is used
		ddai := &v1alpha1.DatadogAgentInternal{}
		err = c.Get(context.TODO(), types.NamespacedName{
			Namespace: namespace,
			Name:      ddaName,
		}, ddai)
		assert.NoError(t, err, "Failed to get DDAI %s/%s", namespace, ddaName)
		otelStatus = ddai.Status.OtelAgentGateway
		otelCondition = condition.GetDDAICondition(&ddai.Status, common.OtelAgentGatewayReconcileConditionType)
	} else {
		otelCondition = condition.GetCondition(&dda.Status, common.OtelAgentGatewayReconcileConditionType)
	}

	assert.NotNil(t, otelStatus, "OTel Agent Gateway status should be set")
	assert.NotNil(t, otelCondition, "OTel Agent Gateway condition should be set")
	assert.Equal(t, metav1.ConditionTrue, otelCondition.Status, "OTel Agent Gateway condition should be True")
	assert.Equal(t, "reconcile_succeed", otelCondition.Reason, "OTel Agent Gateway reconcile should succeed")
}

func Test_RegistryDefaultingBySite(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dsName = "foo-agent"
	const dcaName = "foo-cluster-agent"
	const ccrName = "foo-cluster-checks-runner"

	defaultRequeueDuration := 15 * time.Second

	type registryTestCase struct {
		name         string
		site         string
		wantRegistry string
	}

	tests := []registryTestCase{
		{
			name:         "Europe site defaults to Datadog registry",
			site:         "datadoghq.eu",
			wantRegistry: images.DatadogContainerRegistry,
		},
		{
			name:         "Gov site defaults to Gov registry",
			site:         "ddog-gov.com",
			wantRegistry: images.DefaultGovImageRegistry,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site := tt.site
			wantRegistry := tt.wantRegistry

			tc := testCase{
				loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
					dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
						WithClusterChecks(true, true).
						Build()
					dda.Spec.Global.Site = ptr.To(site)
					_ = c.Create(context.TODO(), dda)
					return dda
				},
				want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
				wantErr: false,
				wantFunc: func(t *testing.T, c client.Client) {
					// Node Agent
					agentContainers := getDsContainers(c, resourcesNamespace, dsName)
					assert.Equal(t,
						fmt.Sprintf("%s/%s:%s", wantRegistry, images.DefaultAgentImageName, images.AgentLatestVersion),
						agentContainers[apicommon.CoreAgentContainerName].Image,
					)

					// Cluster Agent
					dcaContainers := getDeploymentContainers(c, resourcesNamespace, dcaName)
					assert.Equal(t,
						fmt.Sprintf("%s/%s:%s", wantRegistry, images.DefaultClusterAgentImageName, images.ClusterAgentLatestVersion),
						dcaContainers[apicommon.ClusterAgentContainerName].Image,
					)

					// Cluster Checks Runner
					ccrContainers := getDeploymentContainers(c, resourcesNamespace, ccrName)
					assert.Equal(t,
						fmt.Sprintf("%s/%s:%s", wantRegistry, images.DefaultAgentImageName, images.AgentLatestVersion),
						ccrContainers[apicommon.ClusterChecksRunnersContainerName].Image,
					)
				},
			}

			runDDAReconcilerTest(t, tc, ReconcilerOptions{})
		})
	}
}

func Test_AutopilotRegistryDefaulting(t *testing.T) {
	const resourcesName = "foo"
	const resourcesNamespace = "bar"
	const dsName = "foo-agent"
	const dcaName = "foo-cluster-agent"
	const ccrName = "foo-cluster-checks-runner"

	defaultRequeueDuration := 15 * time.Second
	autopilotKey := experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalAutopilotSubkey

	tests := []struct {
		name         string
		registry     *string
		wantRegistry string
	}{
		{
			name:         "autopilot uses GCR when registry is defaulted",
			wantRegistry: images.GCRContainerRegistry,
		},
		{
			name:         "autopilot uses GCR when registry is non-GCR",
			registry:     ptr.To(images.PublicECSContainerRegistry),
			wantRegistry: images.GCRContainerRegistry,
		},
		{
			name:         "autopilot preserves default GCR",
			registry:     ptr.To(images.GCRContainerRegistry),
			wantRegistry: images.GCRContainerRegistry,
		},
		{
			name:         "autopilot preserves EU GCR",
			registry:     ptr.To(images.DefaultEuropeImageRegistry),
			wantRegistry: images.DefaultEuropeImageRegistry,
		},
		{
			name:         "autopilot preserves Asia GCR",
			registry:     ptr.To(images.DefaultAsiaImageRegistry),
			wantRegistry: images.DefaultAsiaImageRegistry,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := tt.registry
			wantRegistry := tt.wantRegistry

			tc := testCase{
				loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
					builder := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
						WithClusterChecks(true, true).
						WithAnnotations(map[string]string{
							autopilotKey: "true",
						})
					if registry != nil {
						builder = builder.WithRegistry(*registry)
					}
					dda := builder.Build()
					_ = c.Create(context.TODO(), dda)
					return dda
				},
				want:    reconcile.Result{RequeueAfter: defaultRequeueDuration},
				wantErr: false,
				wantFunc: func(t *testing.T, c client.Client) {
					agentContainers := getDsContainers(c, resourcesNamespace, dsName)
					assert.Equal(t,
						fmt.Sprintf("%s/%s:%s", wantRegistry, images.DefaultAgentImageName, images.AgentLatestVersion),
						agentContainers[apicommon.CoreAgentContainerName].Image,
					)

					dcaContainers := getDeploymentContainers(c, resourcesNamespace, dcaName)
					assert.Equal(t,
						fmt.Sprintf("%s/%s:%s", wantRegistry, images.DefaultClusterAgentImageName, images.ClusterAgentLatestVersion),
						dcaContainers[apicommon.ClusterAgentContainerName].Image,
					)

					ccrContainers := getDeploymentContainers(c, resourcesNamespace, ccrName)
					assert.Equal(t,
						fmt.Sprintf("%s/%s:%s", wantRegistry, images.DefaultAgentImageName, images.AgentLatestVersion),
						ccrContainers[apicommon.ClusterChecksRunnersContainerName].Image,
					)
				},
			}

			runDDAReconcilerTest(t, tc, ReconcilerOptions{})
		})
	}
}

func TestReconcileDatadogAgentV2_MultipleOverrideConflicts(t *testing.T) {
	runTestCases(t, []testCase{{
		name: "all disabled components are reported",
		loadFunc: func(c client.Client) *v2alpha1.DatadogAgent {
			dda := testutils.NewInitializedDatadogAgentBuilder("bar", "foo").
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(true).
				WithComponentOverride(v2alpha1.ClusterAgentComponentName, v2alpha1.DatadogAgentComponentOverride{Disabled: ptr.To(true)}).
				WithComponentOverride(v2alpha1.ClusterChecksRunnerComponentName, v2alpha1.DatadogAgentComponentOverride{Disabled: ptr.To(true)}).
				WithComponentOverride(v2alpha1.NodeAgentComponentName, v2alpha1.DatadogAgentComponentOverride{Disabled: ptr.To(true)}).
				Build()
			assert.NoError(t, c.Create(context.Background(), dda))
			return dda
		},
		want: reconcile.Result{RequeueAfter: 15 * time.Second},
		wantFunc: func(t *testing.T, c client.Client) {
			ddai := &v1alpha1.DatadogAgentInternal{}
			assert.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "bar", Name: "foo"}, ddai))
			conflict := condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
			assert.NotNil(t, conflict)
			assert.Equal(t, "clusterAgent component is set to disabled; clusterChecksRunner component is set to disabled; Agent component is set to disabled", conflict.Message)

			ri := datadogagentinternal.NewReconciler(ddaiReconcilerOptionsFromDDA(ReconcilerOptions{}), c, platformInfoForTest(testCase{}), c.Scheme(), record.NewFakeRecorder(100))
			// Reconcile again after resolving only the DCA and Node Agent conflicts.
			delete(ddai.Spec.Override, v2alpha1.ClusterAgentComponentName)
			delete(ddai.Spec.Override, v2alpha1.NodeAgentComponentName)
			assert.NoError(t, c.Update(context.Background(), ddai))
			_, err := ri.Reconcile(context.Background(), ddai)
			assert.NoError(t, err)
			assert.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(ddai), ddai))
			conflict = condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType)
			assert.NotNil(t, conflict)
			assert.Equal(t, "clusterChecksRunner component is set to disabled", conflict.Message)

			delete(ddai.Spec.Override, v2alpha1.ClusterChecksRunnerComponentName)
			assert.NoError(t, c.Update(context.Background(), ddai))
			_, err = ri.Reconcile(context.Background(), ddai)
			assert.NoError(t, err)
			assert.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(ddai), ddai))
			assert.Nil(t, condition.GetDDAICondition(&ddai.Status, common.OverrideReconcileConflictConditionType))
		},
	}}, runFullReconcilerTest)
}
