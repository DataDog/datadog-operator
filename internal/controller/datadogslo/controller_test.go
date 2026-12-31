// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogslo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	datadogapi "github.com/DataDog/datadog-api-client-go/v2/api/datadog"
	"github.com/DataDog/datadog-api-client-go/v2/api/datadogV1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/config"
)

const (
	resourceNamespace = "default"
	resourceName      = "slo"
)

// TestReconciler_Reconcile tests the Reconcile method of the Reconciler
func TestReconciler_Reconcile(t *testing.T) {
	ctx := context.Background()
	testLogger := zap.New(zap.UseDevMode(true))
	s := scheme.Scheme
	s.AddKnownTypes(v1alpha1.GroupVersion, &v1alpha1.DatadogSLO{})

	type mockedFields struct {
		k8sClient client.Client
	}
	tests := []struct {
		name                 string
		request              ctrl.Request
		expectedResult       ctrl.Result
		reconcileCount       int // number of reconcile loops to run; defaults to 1
		mockOn               func(t *testing.T, m *mockedFields)
		datadogClientHandler http.HandlerFunc
	}{
		{
			name: "Create SLO when not exists",
			request: ctrl.Request{
				NamespacedName: types.NamespacedName{
					Namespace: resourceNamespace,
					Name:      resourceName,
				},
			},
			reconcileCount: 2,
			mockOn: func(t *testing.T, m *mockedFields) {
				_ = m.k8sClient.Create(context.TODO(), defaultSLO())
			},
			datadogClientHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(defaultDatadogSLOResponse()); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
				}
			}),
			expectedResult: ctrl.Result{RequeueAfter: defaultRequeuePeriod},
		},
		{
			name: "Return empty result when SLO is not found",
			request: ctrl.Request{
				NamespacedName: types.NamespacedName{
					Namespace: resourceNamespace,
					Name:      resourceName,
				},
			},
			datadogClientHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			}),
			expectedResult: ctrl.Result{},
		},
		{
			name: "Return Error and Requeue result when creating SLO is failed",
			request: ctrl.Request{
				NamespacedName: types.NamespacedName{
					Namespace: resourceNamespace,
					Name:      resourceName,
				},
			},
			reconcileCount: 2,
			mockOn: func(t *testing.T, m *mockedFields) {
				_ = m.k8sClient.Create(context.TODO(), defaultSLO())
			},
			datadogClientHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "invalid data", http.StatusBadRequest)
			}),
			// 400 is permanent: back off to the force-sync cadence.
			expectedResult: ctrl.Result{Requeue: false, RequeueAfter: defaultForceSyncPeriod},
		},
		{
			name: "Return Error and fast Requeue result when creating SLO fails transiently",
			request: ctrl.Request{
				NamespacedName: types.NamespacedName{
					Namespace: resourceNamespace,
					Name:      resourceName,
				},
			},
			reconcileCount: 2,
			mockOn: func(t *testing.T, m *mockedFields) {
				_ = m.k8sClient.Create(context.TODO(), defaultSLO())
			},
			datadogClientHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "internal error", http.StatusInternalServerError)
			}),
			// 5xx is transient: keeps the fast error cadence.
			expectedResult: ctrl.Result{Requeue: false, RequeueAfter: defaultErrRequeuePeriod},
		},
		{
			name: "Update SLO when exists",
			request: ctrl.Request{
				NamespacedName: types.NamespacedName{
					Namespace: resourceNamespace,
					Name:      resourceName,
				},
			},
			reconcileCount: 2,
			mockOn: func(t *testing.T, m *mockedFields) {
				slo := defaultSLO()
				slo.Status.ID = "SLO123"
				_ = m.k8sClient.Create(context.TODO(), slo)
			},
			datadogClientHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(defaultDatadogSLOResponse()); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
				}
			}),
			expectedResult: ctrl.Result{RequeueAfter: defaultRequeuePeriod},
		},
	}

	// Iterate through test cases
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			httpServer := httptest.NewServer(tt.datadogClientHandler)
			defer httpServer.Close()

			testConfig := datadogapi.NewConfiguration()
			testConfig.HTTPClient = httpServer.Client()
			apiClient := datadogapi.NewAPIClient(testConfig)
			client := datadogV1.NewServiceLevelObjectivesApi(apiClient)
			_ = setupTestAuth(httpServer.URL)

			t.Setenv("DD_URL", httpServer.URL)
			t.Setenv("DD_API_KEY", "DUMMY_API_KEY")
			t.Setenv("DD_APP_KEY", "DUMMY_APP_KEY")
			testCredsManager := config.NewCredentialManager(fake.NewClientBuilder().Build())

			m := mockedFields{
				k8sClient: fake.NewClientBuilder().WithStatusSubresource(&v1alpha1.DatadogSLO{}).Build(),
			}
			if tt.mockOn != nil {
				tt.mockOn(t, &m)
			}
			recorder := record.NewFakeRecorder(5)
			r := &Reconciler{
				client:        m.k8sClient,
				datadogClient: client,
				credsManager:  testCredsManager,
				recorder:      recorder,
				log:           testLogger,
			}

			reconcileCount := tt.reconcileCount
			if reconcileCount == 0 {
				reconcileCount = 1
			}
			var res ctrl.Result
			for i := 0; i < reconcileCount; i++ {
				res, _ = r.Reconcile(ctx, tt.request)
			}
			assert.Equal(t, tt.expectedResult, res)
		})
	}
}

func TestReconciler_SpecFixAfterPermanentErrorRetriesImmediately(t *testing.T) {
	// A spec fix bumps .metadata.generation, so the watch reconciles
	// immediately regardless of the previous RequeueAfter.
	testLogger := zap.New(zap.UseDevMode(true))
	s := scheme.Scheme
	s.AddKnownTypes(v1alpha1.GroupVersion, &v1alpha1.DatadogSLO{})

	var succeed atomic.Bool
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !succeed.Load() {
			http.Error(w, "invalid data", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(defaultDatadogSLOResponse()); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	defer httpServer.Close()

	testConfig := datadogapi.NewConfiguration()
	testConfig.HTTPClient = httpServer.Client()
	ddClient := datadogV1.NewServiceLevelObjectivesApi(datadogapi.NewAPIClient(testConfig))

	t.Setenv("DD_URL", httpServer.URL)
	t.Setenv("DD_API_KEY", "DUMMY_API_KEY")
	t.Setenv("DD_APP_KEY", "DUMMY_APP_KEY")

	kubeClient := fake.NewClientBuilder().WithStatusSubresource(&v1alpha1.DatadogSLO{}).Build()
	require.NoError(t, kubeClient.Create(context.TODO(), defaultSLO()))

	r := &Reconciler{
		client:        kubeClient,
		datadogClient: ddClient,
		credsManager:  config.NewCredentialManager(fake.NewClientBuilder().Build()),
		recorder:      record.NewFakeRecorder(5),
		log:           testLogger,
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: resourceNamespace, Name: resourceName}}

	// First reconcile only adds the finalizer; second attempts the create.
	_, err := r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	result, err := r.Reconcile(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, ctrl.Result{RequeueAfter: defaultForceSyncPeriod}, result)

	got := &v1alpha1.DatadogSLO{}
	require.NoError(t, kubeClient.Get(context.TODO(), req.NamespacedName, got))
	assert.Empty(t, got.Status.ID, "the SLO must not be considered created")

	// Simulate the spec fix + watch-triggered reconcile.
	got.Spec.Query.Numerator = "sum:my.custom.count.metric{type:good_events,fixed:true}.as_count()"
	require.NoError(t, kubeClient.Update(context.TODO(), got))
	succeed.Store(true)

	result, err = r.Reconcile(context.Background(), req)
	assert.NoError(t, err)
	assert.NoError(t, kubeClient.Get(context.TODO(), req.NamespacedName, got))
	assert.Equal(t, "SLO123", got.Status.ID, "the fixed spec must be created on the very next reconcile")
	assert.NotEqual(t, ctrl.Result{RequeueAfter: defaultForceSyncPeriod}, result, "a successful reconcile must not stay on the error backstop cadence")
}

func TestReconciler_StatusConflictAfterCreateDoesNotDuplicateSLO(t *testing.T) {
	testLogger := zap.New(zap.UseDevMode(true))
	s := scheme.Scheme
	s.AddKnownTypes(v1alpha1.GroupVersion, &v1alpha1.DatadogSLO{})

	var creates atomic.Int32
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			creates.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(defaultDatadogSLOResponse())
	}))
	defer httpServer.Close()

	testConfig := datadogapi.NewConfiguration()
	testConfig.HTTPClient = httpServer.Client()
	ddClient := datadogV1.NewServiceLevelObjectivesApi(datadogapi.NewAPIClient(testConfig))

	t.Setenv("DD_URL", httpServer.URL)
	t.Setenv("DD_API_KEY", "DUMMY_API_KEY")
	t.Setenv("DD_APP_KEY", "DUMMY_APP_KEY")

	// Fail the first status write with a conflict, as happens when another
	// controller touches the object right after the SLO was created.
	var conflicts atomic.Int32
	kubeClient := fake.NewClientBuilder().
		WithStatusSubresource(&v1alpha1.DatadogSLO{}).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				if conflicts.Add(1) == 1 {
					return apierrors.NewConflict(schema.GroupResource{Group: v1alpha1.GroupVersion.Group, Resource: "datadogslos"}, obj.GetName(), fmt.Errorf("the object has been modified"))
				}
				return c.SubResource(subResourceName).Update(ctx, obj, opts...)
			},
		}).
		Build()
	assert.NoError(t, kubeClient.Create(context.TODO(), defaultSLO()))

	r := &Reconciler{
		client:        kubeClient,
		datadogClient: ddClient,
		credsManager:  config.NewCredentialManager(fake.NewClientBuilder().Build()),
		recorder:      record.NewFakeRecorder(10),
		log:           testLogger,
	}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: resourceNamespace, Name: resourceName}}

	// The first reconcile adds the finalizer, the next ones create the SLO.
	for range 3 {
		_, err := r.Reconcile(context.Background(), req)
		assert.NoError(t, err)
	}

	got := &v1alpha1.DatadogSLO{}
	assert.NoError(t, kubeClient.Get(context.TODO(), req.NamespacedName, got))
	assert.Equal(t, "SLO123", got.Status.ID, "the ID of the created SLO must be stored despite the conflict")
	assert.Equal(t, int32(1), creates.Load(), "the SLO must be created in Datadog only once")
}

func TestReconciler_StatusConflictKeepsNewerPersistedID(t *testing.T) {
	s := scheme.Scheme
	s.AddKnownTypes(v1alpha1.GroupVersion, &v1alpha1.DatadogSLO{})

	// The object in the API already carries an ID that the reconcile did not observe.
	persisted := defaultSLO()
	persisted.Status.ID = "SLO123"

	var writes atomic.Int32
	kubeClient := fake.NewClientBuilder().
		WithStatusSubresource(&v1alpha1.DatadogSLO{}).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				writes.Add(1)
				return apierrors.NewConflict(schema.GroupResource{Group: v1alpha1.GroupVersion.Group, Resource: "datadogslos"}, obj.GetName(), fmt.Errorf("the object has been modified"))
			},
		}).
		WithObjects(persisted).
		Build()

	r := &Reconciler{client: kubeClient, log: zap.New(zap.UseDevMode(true))}

	// A stale reconcile saw an empty ID and wants to record an empty-ID error status.
	instance := defaultSLO()
	stale := v1alpha1.DatadogSLOStatus{SyncStatus: v1alpha1.DatadogSLOSyncStatusCreateError}
	_, err := r.updateStatusIfNeeded(r.log, instance, &stale, ctrl.Result{})
	assert.NoError(t, err)
	assert.Equal(t, int32(1), writes.Load(), "the newer status must be kept without another write")
	assert.Equal(t, "SLO123", instance.Status.ID)

	got := &v1alpha1.DatadogSLO{}
	assert.NoError(t, kubeClient.Get(context.TODO(), types.NamespacedName{Namespace: resourceNamespace, Name: resourceName}, got))
	assert.Equal(t, "SLO123", got.Status.ID)
}

func defaultSLO() *v1alpha1.DatadogSLO {
	return &v1alpha1.DatadogSLO{
		TypeMeta: metav1.TypeMeta{
			Kind:       "DatadogMonitor",
			APIVersion: fmt.Sprintf("%s/%s", v1alpha1.GroupVersion.Group, v1alpha1.GroupVersion.Version),
		},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: resourceNamespace,
			Name:      resourceName,
		},
		Spec: v1alpha1.DatadogSLOSpec{
			Name: "Test SLO",
			Query: &v1alpha1.DatadogSLOQuery{
				Numerator:   "sum:my.custom.count.metric{type:good_events}.as_count()",
				Denominator: "sum:my.custom.count.metric{*}.as_count()",
			},
			Type:            v1alpha1.DatadogSLOTypeMetric,
			TargetThreshold: resource.MustParse("99.0"),
			Timeframe:       v1alpha1.DatadogSLOTimeFrame30d,
			Tags:            utils.GetRequiredTags(),
		},
	}
}

func defaultDatadogSLOResponse() datadogV1.SLOListResponse {
	unix := time.Date(2023, 5, 1, 0, 0, 0, 0, time.UTC).Unix()
	return datadogV1.SLOListResponse{
		Data: []datadogV1.ServiceLevelObjective{
			{
				CreatedAt: &unix,
				Creator: &datadogV1.Creator{
					Name:  *datadogapi.NewNullableString(new("test user")),
					Email: new("email@example.com"),
				},
				Description: datadogapi.NullableString{},
				Groups:      []string{},
				Id:          new("SLO123"),
				ModifiedAt:  &unix,
				MonitorIds:  []int64{},
				MonitorTags: []string{},
				Name:        "Test",
				Query: &datadogV1.ServiceLevelObjectiveQuery{
					Denominator: "sum:my.custom.count.metric{*}.as_count()",
					Numerator:   "sum:my.custom.count.metric{type:good_events}.as_count()",
				},
				Tags: []string{"tag3", "tag4"},
				Thresholds: []datadogV1.SLOThreshold{
					{
						Timeframe: "7d",
						Target:    99,
					},
				},
				Type: "metric",
			},
		},
		Errors:   []string{},
		Metadata: &datadogV1.SLOListResponseMetadata{},
	}
}

func setupTestAuth(apiURL string) context.Context {
	testAuth := context.WithValue(
		context.Background(),
		datadogapi.ContextAPIKeys,
		map[string]datadogapi.APIKey{
			"apiKeyAuth": {
				Key: "DUMMY_API_KEY",
			},
			"appKeyAuth": {
				Key: "DUMMY_APP_KEY",
			},
		},
	)
	parsedAPIURL, _ := url.Parse(apiURL)
	testAuth = context.WithValue(testAuth, datadogapi.ContextServerIndex, 1)
	testAuth = context.WithValue(testAuth, datadogapi.ContextServerVariables, map[string]string{
		"name":     parsedAPIURL.Host,
		"protocol": parsedAPIURL.Scheme,
	})

	return testAuth
}
