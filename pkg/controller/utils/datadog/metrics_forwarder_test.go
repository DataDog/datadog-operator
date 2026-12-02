// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	datadogapi "github.com/DataDog/datadog-api-client-go/v2/api/datadog"
	"github.com/DataDog/datadog-api-client-go/v2/api/datadogV2"
	"github.com/go-logr/logr"
	"k8s.io/utils/ptr"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/config"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/secrets"
	"github.com/DataDog/datadog-operator/pkg/testutils"

	"github.com/stretchr/testify/mock"
	assert "github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type fakeMetricsForwarder struct {
	mock.Mock
}

func (c *fakeMetricsForwarder) delegatedSendDeploymentMetric(ctx context.Context, metricValue float64, component string, tags []string) error {
	c.Called(ctx, metricValue, component, tags)
	return nil
}

func (c *fakeMetricsForwarder) delegatedSendReconcileMetric(ctx context.Context, metricValue float64, tags []string) error {
	c.Called(ctx, metricValue, tags)
	return nil
}

func (c *fakeMetricsForwarder) delegatedSendEvent(eventTitle string, eventType EventType) error {
	c.Called(eventTitle, eventType)
	return nil
}

func (c *fakeMetricsForwarder) delegatedSendFeatureMetric(ctx context.Context, feature string) error {
	c.Called(ctx, feature)
	return nil
}

func (c *fakeMetricsForwarder) delegatedValidateCreds(apiKey string) error {
	c.Called(apiKey)
	if strings.Contains(apiKey, "invalid") {
		return errors.New("invalid creds")
	}
	return nil
}

func TestJitteredDelay(t *testing.T) {
	// Zero/negative durations shouldn't jitter.
	assert.Equal(t, time.Duration(0), jitteredDelay(0))
	assert.Equal(t, time.Duration(0), jitteredDelay(-time.Second))

	// Result must always land in [0, d), across many samples (catches off-by-one/negative bugs).
	const d = 15 * time.Second
	for i := 0; i < 1000; i++ {
		got := jitteredDelay(d)
		assert.GreaterOrEqual(t, got, time.Duration(0))
		assert.Less(t, got, d)
	}
}

func TestJitteredInterval(t *testing.T) {
	assert.Equal(t, time.Duration(0), jitteredInterval(0))
	assert.Equal(t, time.Duration(0), jitteredInterval(-time.Second))
	assert.Equal(t, time.Nanosecond, jitteredInterval(time.Nanosecond))

	const d = 15 * time.Second
	const spread = d / 10
	for i := 0; i < 1000; i++ {
		got := jitteredInterval(d)
		assert.GreaterOrEqual(t, got, d-spread)
		assert.Less(t, got, d+spread)
	}
}

// TestMetricsForwarder_start_timerFiresAndResets exercises the run loop with a
// fake clock. The exact elapsed times prove that the timer fires initially and
// is then reset with the recurring delay after the first send completes.
func TestMetricsForwarder_start_timerFiresAndResets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		platformInfo := kubernetes.NewPlatformInfoFromVersionMaps(
			nil,
			map[string]string{},
			map[string]string{},
		)

		f := &fakeMetricsForwarder{}
		tickCh := make(chan time.Time, 10)
		f.On("delegatedValidateCreds", "").Once()
		f.On("delegatedSendEvent", mock.Anything, mock.Anything)
		f.On("delegatedSendReconcileMetric", mock.Anything, mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) { tickCh <- time.Now() })

		mf := &metricsForwarder{
			namespacedName:      types.NamespacedName{Namespace: "foo", Name: "bar"},
			platformInfo:        &platformInfo,
			retryInterval:       5 * time.Millisecond,
			sendMetricsInterval: 15 * time.Second,
			stopChan:            make(chan struct{}),
			errorChan:           make(chan error, 100),
			eventChan:           make(chan Event, 10),
			lastReconcileErr:    errInitValue,
			logger:              logr.Discard(),
			delegator:           f,
		}

		const initialDelay = time.Hour
		const recurringDelay = 30 * time.Minute
		fixedInitialDelay := func(time.Duration) time.Duration { return initialDelay }
		fixedRecurringDelay := func(time.Duration) time.Duration { return recurringDelay }

		start := time.Now()
		var wg sync.WaitGroup
		wg.Add(1)
		go mf.startWithDelays(&wg, fixedInitialDelay, fixedRecurringDelay)

		firstTick := <-tickCh
		secondTick := <-tickCh
		assert.Equal(t, 2*initialDelay, firstTick.Sub(start))
		assert.Equal(t, recurringDelay, secondTick.Sub(firstTick))

		// Let the run loop finish resetting the timer and block in its select
		// before closing stopChan. Wait does not advance the fake clock.
		synctest.Wait()
		mf.stop()
		wg.Wait()

		f.AssertExpectations(t)
	})
}

// TestMetricsForwarder_start_stopDuringStartupJitter verifies that closing
// stopChan while start() is waiting out its jittered startup delay causes it
// to return immediately, without ever contacting the Datadog API. This
// covers the fix for the initial connectToDatadogAPI call (and CR-detected
// event), which previously fired unjittered for every forwarder as soon as a
// batch of CRs was registered, before the periodic-send jitter ever kicked
// in.
func TestMetricsForwarder_start_stopDuringStartupJitter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeMetricsForwarder{}
		mf := &metricsForwarder{
			sendMetricsInterval: time.Hour,
			stopChan:            make(chan struct{}),
			errorChan:           make(chan error, 100),
			eventChan:           make(chan Event, 10),
			lastReconcileErr:    errInitValue,
			logger:              logr.Discard(),
			delegator:           f,
		}

		fixedDelay := func(time.Duration) time.Duration { return time.Hour }
		var wg sync.WaitGroup
		wg.Add(1)
		go mf.startWithDelays(&wg, fixedDelay, fixedDelay)

		// Wait until the forwarder is blocked on its startup timer without
		// advancing the fake clock, then stop it deterministically.
		synctest.Wait()
		mf.stop()
		wg.Wait()

		f.AssertNotCalled(t, "delegatedValidateCreds", mock.Anything)
		f.AssertNotCalled(t, "delegatedSendEvent", mock.Anything, mock.Anything)
	})
}

func TestMetricsForwarder_updateCredsIfNeeded(t *testing.T) {
	tests := []struct {
		name     string
		loadFunc func() (*metricsForwarder, *fakeMetricsForwarder)
		apiKey   string
		wantErr  bool
		wantFunc func(*metricsForwarder, *fakeMetricsForwarder) error
	}{
		{
			name: "same creds, no update",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				return &metricsForwarder{
					delegator: f,
					keysHash:  hashKeys("sameApiKey"),
				}, f
			},
			apiKey:  "sameApiKey",
			wantErr: false,
			wantFunc: func(m *metricsForwarder, f *fakeMetricsForwarder) error {
				if m.keysHash != hashKeys("sameApiKey") {
					return errors.New("Wrong hash update")
				}
				if !f.AssertNumberOfCalls(t, "delegatedValidateCreds", 0) {
					return errors.New("Wrong number of calls")
				}
				return nil
			},
		},
		{
			name: "new apiKey, update",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				f.On("delegatedValidateCreds", "newApiKey")
				return &metricsForwarder{
					delegator: f,
					keysHash:  hashKeys("oldApiKey"),
				}, f
			},
			apiKey:  "newApiKey",
			wantErr: false,
			wantFunc: func(m *metricsForwarder, f *fakeMetricsForwarder) error {
				if m.keysHash != hashKeys("newApiKey") {
					return errors.New("Wrong hash update")
				}
				if !f.AssertNumberOfCalls(t, "delegatedValidateCreds", 1) {
					return errors.New("Wrong number of calls")
				}
				return nil
			},
		},
		{
			name: "invalid creds, no update",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				f.On("delegatedValidateCreds", "invalidApiKey")
				return &metricsForwarder{
					delegator: f,
					keysHash:  hashKeys("oldApiKey"),
				}, f
			},
			apiKey:  "invalidApiKey",
			wantErr: true,
			wantFunc: func(m *metricsForwarder, f *fakeMetricsForwarder) error {
				if m.keysHash != hashKeys("oldApiKey") {
					return errors.New("Wrong hash update")
				}
				if !f.AssertNumberOfCalls(t, "delegatedValidateCreds", 1) {
					return errors.New("Wrong number of calls")
				}
				return nil
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dd, f := tt.loadFunc()
			if err := dd.updateCredsIfNeeded(tt.apiKey); (err != nil) != tt.wantErr {
				t.Errorf("metricsForwarder.updateCredsIfNeeded() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err := tt.wantFunc(dd, f); err != nil {
				t.Errorf("metricsForwarder.updateCredsIfNeeded() wantFunc validation error: %v", err)
			}
		})
	}
}

func Test_setupFromOperator(t *testing.T) {
	type fields struct {
		client client.Client
	}

	tests := []struct {
		name        string
		loadFunc    func(*metricsForwarder, *secrets.DummyDecryptor)
		wantAPIKey  string
		wantBaseURL string
	}{
		{
			name: "basic creds with default URL",
			loadFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) {
				os.Setenv(constants.DDAPIKey, "test123")
				os.Setenv(constants.DDAppKey, "testabc")
			},
			wantBaseURL: defaultbaseURL,
			wantAPIKey:  "test123",
		},
		{
			name: "basic creds with default DD_URL",
			loadFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) {
				os.Setenv(constants.DDAppKey, "testabc")
				os.Setenv(constants.DDAppKey, "testabc")
				os.Setenv(constants.DDddURL, "https://api.dd_url.com")
			},
			wantBaseURL: "https://api.dd_url.com",
			wantAPIKey:  "test123",
		},
		{
			name: "basic creds with default DD_DD_URL",
			loadFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) {
				os.Setenv(constants.DDAPIKey, "test123")
				os.Setenv(constants.DDAppKey, "testabc")
				os.Setenv(constants.DDddURL, "https://api.dd_dd_url.com")
			},
			wantBaseURL: "https://api.dd_dd_url.com",
			wantAPIKey:  "test123",
		},
		{
			name: "basic creds with default DD_SITE",
			loadFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) {
				os.Setenv(constants.DDAPIKey, "test123")
				os.Setenv(constants.DDAppKey, "testabc")
				os.Setenv(constants.DDSite, "dd_site.com")
			},
			wantBaseURL: "https://api.dd_site.com",
			wantAPIKey:  "test123",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &secrets.DummyDecryptor{}
			mf := &metricsForwarder{
				k8sClient:    fake.NewFakeClient(),
				decryptor:    d,
				creds:        sync.Map{},
				credsManager: config.NewCredentialManager(fake.NewFakeClient()),
			}
			if tt.loadFunc != nil {
				tt.loadFunc(mf, d)
			}
			_ = mf.setupFromOperator()

			if mf.apiKey != tt.wantAPIKey {
				t.Errorf("metricsForwarder.setupFromOperator() apiKey = %v, want %v", mf.apiKey, tt.wantAPIKey)
			}
		})
	}
}

func Test_setupFromDDA(t *testing.T) {
	apiVersion := fmt.Sprintf("%s/%s", v2alpha1.GroupVersion.Group, v2alpha1.GroupVersion.Version)
	apiKey := "foundAPIKey"
	labels := map[string]string{
		"labelKey1": "labelValue1",
	}

	type args struct {
		dda                  *v2alpha1.DatadogAgent
		credsSetFromOperator bool
	}
	tests := []struct {
		name            string
		args            args
		wantLabels      map[string]string
		wantClusterName string
		wantBaseURL     string
		wantAPIKey      string
		wantDsStatus    []*v2alpha1.DaemonSetStatus
		wantDcaStatus   *v2alpha1.DeploymentStatus
		wantCcrStatus   *v2alpha1.DeploymentStatus
		wantErr         bool
	}{
		{
			name: "base URL, cluster name and API key",
			args: args{
				dda: &v2alpha1.DatadogAgent{
					TypeMeta: metav1.TypeMeta{
						Kind:       "DatadogAgent",
						APIVersion: apiVersion,
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace:  "foo",
						Name:       "bar",
						Labels:     labels,
						Finalizers: []string{"finalizer.agent.datadoghq.com"},
					},
					Spec: v2alpha1.DatadogAgentSpec{
						Global: &v2alpha1.GlobalConfig{
							ClusterName: ptr.To("test-cluster"),
							Credentials: &v2alpha1.DatadogCredentials{
								APIKey: ptr.To(apiKey),
							},
						},
					},
				},
				credsSetFromOperator: false,
			},
			wantLabels:      labels,
			wantClusterName: "test-cluster",
			wantBaseURL:     defaultbaseURL,
			wantAPIKey:      "foundAPIKey",
			wantErr:         false,
		},
		{
			name: "creds set from operator, status and labels copied from DDA",
			args: args{
				dda: &v2alpha1.DatadogAgent{
					TypeMeta: metav1.TypeMeta{
						Kind:       "DatadogAgent",
						APIVersion: apiVersion,
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace:  "foo",
						Name:       "bar",
						Labels:     labels,
						Finalizers: []string{"finalizer.agent.datadoghq.com"},
					},
					Spec: v2alpha1.DatadogAgentSpec{
						Global: &v2alpha1.GlobalConfig{
							ClusterName: ptr.To("test-cluster"),
							Credentials: &v2alpha1.DatadogCredentials{
								APIKey: ptr.To(apiKey),
							},
						},
					},
					Status: v2alpha1.DatadogAgentStatus{
						AgentList: []*v2alpha1.DaemonSetStatus{
							{
								DaemonsetName: "datadog-agent",
								State:         "Running",
								Desired:       3,
								Available:     3,
							},
						},
						ClusterAgent: &v2alpha1.DeploymentStatus{
							State:             "Running",
							Replicas:          1,
							AvailableReplicas: 1,
						},
						ClusterChecksRunner: &v2alpha1.DeploymentStatus{
							State:             "Running",
							Replicas:          2,
							AvailableReplicas: 2,
						},
					},
				},
				credsSetFromOperator: true,
			},
			wantLabels:      labels,
			wantClusterName: "test-cluster",
			wantBaseURL:     "", // Should not be set when credsSetFromOperator is true
			wantAPIKey:      "", // Should not be set when credsSetFromOperator is true
			wantDsStatus: []*v2alpha1.DaemonSetStatus{
				{
					DaemonsetName: "datadog-agent",
					State:         "Running",
					Desired:       3,
					Available:     3,
				},
			},
			wantDcaStatus: &v2alpha1.DeploymentStatus{
				State:             "Running",
				Replicas:          1,
				AvailableReplicas: 1,
			},
			wantCcrStatus: &v2alpha1.DeploymentStatus{
				State:             "Running",
				Replicas:          2,
				AvailableReplicas: 2,
			},
			wantErr: false,
		},
		{
			name: "creds not set from operator, status and labels copied from DDA",
			args: args{
				dda: &v2alpha1.DatadogAgent{
					TypeMeta: metav1.TypeMeta{
						Kind:       "DatadogAgent",
						APIVersion: apiVersion,
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace:  "foo",
						Name:       "bar",
						Labels:     labels,
						Finalizers: []string{"finalizer.agent.datadoghq.com"},
					},
					Spec: v2alpha1.DatadogAgentSpec{
						Global: &v2alpha1.GlobalConfig{
							ClusterName: ptr.To("test-cluster"),
							Credentials: &v2alpha1.DatadogCredentials{
								APIKey: ptr.To(apiKey),
							},
						},
					},
					Status: v2alpha1.DatadogAgentStatus{
						AgentList: []*v2alpha1.DaemonSetStatus{
							{
								DaemonsetName: "datadog-agent",
								State:         "Pending",
								Desired:       2,
								Available:     1,
							},
						},
						ClusterAgent: &v2alpha1.DeploymentStatus{
							State:             "Pending",
							Replicas:          1,
							AvailableReplicas: 0,
						},
						ClusterChecksRunner: &v2alpha1.DeploymentStatus{
							State:             "Running",
							Replicas:          1,
							AvailableReplicas: 1,
						},
					},
				},
				credsSetFromOperator: false,
			},
			wantLabels:      labels,
			wantClusterName: "test-cluster",
			wantBaseURL:     defaultbaseURL,
			wantAPIKey:      "foundAPIKey",
			wantDsStatus: []*v2alpha1.DaemonSetStatus{
				{
					DaemonsetName: "datadog-agent",
					State:         "Pending",
					Desired:       2,
					Available:     1,
				},
			},
			wantDcaStatus: &v2alpha1.DeploymentStatus{
				State:             "Pending",
				Replicas:          1,
				AvailableReplicas: 0,
			},
			wantCcrStatus: &v2alpha1.DeploymentStatus{
				State:             "Running",
				Replicas:          1,
				AvailableReplicas: 1,
			},
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &secrets.DummyDecryptor{}
			mf := &metricsForwarder{
				k8sClient:    fake.NewFakeClient(),
				decryptor:    d,
				creds:        sync.Map{},
				credsManager: config.NewCredentialManager(fake.NewFakeClient()),
			}

			err := mf.setupFromDDA(tt.args.dda, tt.args.credsSetFromOperator)
			if (err != nil) != tt.wantErr {
				t.Errorf("metricsForwarder.setupFromDDA() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if mf.apiKey != tt.wantAPIKey {
				t.Errorf("metricsForwarder.setupFromDDA() apiKey = %v, want %v", mf.apiKey, tt.wantAPIKey)
			}
			if mf.baseURL != tt.wantBaseURL {
				t.Errorf("metricsForwarder.setupFromDDA() baseURL = %v, want %v", mf.baseURL, tt.wantBaseURL)
			}
			if mf.clusterName != tt.wantClusterName {
				t.Errorf("metricsForwarder.setupFromDDA() clusterName = %v, want %v", mf.clusterName, tt.wantClusterName)
			}
			for k, v := range mf.labels {
				if tt.wantLabels[k] != v {
					t.Errorf("metricsForwarder.setupFromDDA() label value = %v, want %v", v, tt.wantLabels[k])
				}
			}

			// Check status fields are copied over
			if !reflect.DeepEqual(mf.dsStatus, tt.wantDsStatus) {
				t.Errorf("metricsForwarder.setupFromDDA() dsStatus = %v, want %v", mf.dsStatus, tt.wantDsStatus)
			}
			if !reflect.DeepEqual(mf.dcaStatus, tt.wantDcaStatus) {
				t.Errorf("metricsForwarder.setupFromDDA() dcaStatus = %v, want %v", mf.dcaStatus, tt.wantDcaStatus)
			}
			if !reflect.DeepEqual(mf.ccrStatus, tt.wantCcrStatus) {
				t.Errorf("metricsForwarder.setupFromDDA() ccrStatus = %v, want %v", mf.ccrStatus, tt.wantCcrStatus)
			}
		})
	}
}

func Test_setupFromDDAI(t *testing.T) {
	apiVersion := fmt.Sprintf("%s/%s", v1alpha1.GroupVersion.Group, v1alpha1.GroupVersion.Version)
	apiKey := "foundAPIKey"
	labels := map[string]string{
		"labelKey1": "labelValue1",
	}

	// DatadogAgentInternal credentials are always resolved via a Secret (never inline), so
	// tests that expect the API key to be found must pre-create the backing Secret.
	apiKeySecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "bar-secret",
			Namespace: "foo",
		},
		Data: map[string][]byte{
			v2alpha1.DefaultAPIKeyKey: []byte(apiKey),
		},
	}

	type args struct {
		ddai                 *v1alpha1.DatadogAgentInternal
		credsSetFromOperator bool
		loadFunc             func(*metricsForwarder)
	}
	tests := []struct {
		name            string
		args            args
		wantLabels      map[string]string
		wantClusterName string
		wantBaseURL     string
		wantAPIKey      string
		wantAgentStatus *v2alpha1.DaemonSetStatus
		wantDcaStatus   *v2alpha1.DeploymentStatus
		wantCcrStatus   *v2alpha1.DeploymentStatus
		wantErr         bool
	}{
		{
			name: "base URL, cluster name and API key",
			args: args{
				ddai: &v1alpha1.DatadogAgentInternal{
					TypeMeta: metav1.TypeMeta{
						Kind:       "DatadogAgentInternal",
						APIVersion: apiVersion,
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace:  "foo",
						Name:       "bar",
						Labels:     labels,
						Finalizers: []string{"finalizer.agent.datadoghq.com"},
					},
					Spec: v2alpha1.DatadogAgentSpec{
						Global: &v2alpha1.GlobalConfig{
							ClusterName: ptr.To("test-cluster"),
							Credentials: &v2alpha1.DatadogCredentials{
								APIKey: ptr.To(apiKey),
							},
						},
					},
				},
				credsSetFromOperator: false,
				loadFunc: func(m *metricsForwarder) {
					_ = m.k8sClient.Create(context.TODO(), apiKeySecret.DeepCopy())
				},
			},
			wantLabels:      labels,
			wantClusterName: "test-cluster",
			wantBaseURL:     defaultbaseURL,
			wantAPIKey:      "foundAPIKey",
			wantErr:         false,
		},
		{
			name: "creds set from operator, status and labels copied from DDAI",
			args: args{
				ddai: &v1alpha1.DatadogAgentInternal{
					TypeMeta: metav1.TypeMeta{
						Kind:       "DatadogAgentInternal",
						APIVersion: apiVersion,
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace:  "foo",
						Name:       "bar",
						Labels:     labels,
						Finalizers: []string{"finalizer.agent.datadoghq.com"},
					},
					Spec: v2alpha1.DatadogAgentSpec{
						Global: &v2alpha1.GlobalConfig{
							ClusterName: ptr.To("test-cluster"),
							Credentials: &v2alpha1.DatadogCredentials{
								APIKey: ptr.To(apiKey),
							},
						},
					},
					Status: v1alpha1.DatadogAgentInternalStatus{
						Agent: &v2alpha1.DaemonSetStatus{
							DaemonsetName: "datadog-agent",
							State:         "Running",
							Desired:       3,
							Available:     3,
						},
						ClusterAgent: &v2alpha1.DeploymentStatus{
							State:             "Running",
							Replicas:          1,
							AvailableReplicas: 1,
						},
						ClusterChecksRunner: &v2alpha1.DeploymentStatus{
							State:             "Running",
							Replicas:          2,
							AvailableReplicas: 2,
						},
					},
				},
				credsSetFromOperator: true,
			},
			wantLabels:      labels,
			wantClusterName: "test-cluster",
			wantBaseURL:     "", // Should not be set when credsSetFromOperator is true
			wantAPIKey:      "", // Should not be set when credsSetFromOperator is true
			wantAgentStatus: &v2alpha1.DaemonSetStatus{
				DaemonsetName: "datadog-agent",
				State:         "Running",
				Desired:       3,
				Available:     3,
			},
			wantDcaStatus: &v2alpha1.DeploymentStatus{
				State:             "Running",
				Replicas:          1,
				AvailableReplicas: 1,
			},
			wantCcrStatus: &v2alpha1.DeploymentStatus{
				State:             "Running",
				Replicas:          2,
				AvailableReplicas: 2,
			},
			wantErr: false,
		},
		{
			name: "creds not set from operator, status and labels copied from DDAI",
			args: args{
				ddai: &v1alpha1.DatadogAgentInternal{
					TypeMeta: metav1.TypeMeta{
						Kind:       "DatadogAgentInternal",
						APIVersion: apiVersion,
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace:  "foo",
						Name:       "bar",
						Labels:     labels,
						Finalizers: []string{"finalizer.agent.datadoghq.com"},
					},
					Spec: v2alpha1.DatadogAgentSpec{
						Global: &v2alpha1.GlobalConfig{
							ClusterName: ptr.To("test-cluster"),
							Credentials: &v2alpha1.DatadogCredentials{
								APIKey: ptr.To(apiKey),
							},
						},
					},
					Status: v1alpha1.DatadogAgentInternalStatus{
						Agent: &v2alpha1.DaemonSetStatus{
							DaemonsetName: "datadog-agent",
							State:         "Pending",
							Desired:       2,
							Available:     1,
						},
						ClusterAgent: &v2alpha1.DeploymentStatus{
							State:             "Pending",
							Replicas:          1,
							AvailableReplicas: 0,
						},
						ClusterChecksRunner: &v2alpha1.DeploymentStatus{
							State:             "Running",
							Replicas:          1,
							AvailableReplicas: 1,
						},
					},
				},
				credsSetFromOperator: false,
				loadFunc: func(m *metricsForwarder) {
					_ = m.k8sClient.Create(context.TODO(), apiKeySecret.DeepCopy())
				},
			},
			wantLabels:      labels,
			wantClusterName: "test-cluster",
			wantBaseURL:     defaultbaseURL,
			wantAPIKey:      "foundAPIKey",
			wantAgentStatus: &v2alpha1.DaemonSetStatus{
				DaemonsetName: "datadog-agent",
				State:         "Pending",
				Desired:       2,
				Available:     1,
			},
			wantDcaStatus: &v2alpha1.DeploymentStatus{
				State:             "Pending",
				Replicas:          1,
				AvailableReplicas: 0,
			},
			wantCcrStatus: &v2alpha1.DeploymentStatus{
				State:             "Running",
				Replicas:          1,
				AvailableReplicas: 1,
			},
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &secrets.DummyDecryptor{}
			mf := &metricsForwarder{
				k8sClient:    fake.NewFakeClient(),
				decryptor:    d,
				creds:        sync.Map{},
				credsManager: config.NewCredentialManager(fake.NewFakeClient()),
			}
			if tt.args.loadFunc != nil {
				tt.args.loadFunc(mf)
			}

			err := mf.setupFromDDAI(tt.args.ddai, tt.args.credsSetFromOperator)
			if (err != nil) != tt.wantErr {
				t.Errorf("metricsForwarder.setupFromDDAI() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if mf.apiKey != tt.wantAPIKey {
				t.Errorf("metricsForwarder.setupFromDDAI() apiKey = %v, want %v", mf.apiKey, tt.wantAPIKey)
			}
			if mf.baseURL != tt.wantBaseURL {
				t.Errorf("metricsForwarder.setupFromDDAI() baseURL = %v, want %v", mf.baseURL, tt.wantBaseURL)
			}
			if mf.clusterName != tt.wantClusterName {
				t.Errorf("metricsForwarder.setupFromDDAI() clusterName = %v, want %v", mf.clusterName, tt.wantClusterName)
			}
			for k, v := range mf.labels {
				if tt.wantLabels[k] != v {
					t.Errorf("metricsForwarder.setupFromDDAI() label value = %v, want %v", v, tt.wantLabels[k])
				}
			}

			// Check status fields are copied over
			if !reflect.DeepEqual(mf.agentStatus, tt.wantAgentStatus) {
				t.Errorf("metricsForwarder.setupFromDDAI() agentStatus = %v, want %v", mf.agentStatus, tt.wantAgentStatus)
			}
			if !reflect.DeepEqual(mf.dcaStatus, tt.wantDcaStatus) {
				t.Errorf("metricsForwarder.setupFromDDAI() dcaStatus = %v, want %v", mf.dcaStatus, tt.wantDcaStatus)
			}
			if !reflect.DeepEqual(mf.ccrStatus, tt.wantCcrStatus) {
				t.Errorf("metricsForwarder.setupFromDDAI() ccrStatus = %v, want %v", mf.ccrStatus, tt.wantCcrStatus)
			}
		})
	}
}

func Test_getCredentialsFromDDA(t *testing.T) {
	apiKey := "foundAPIKey"

	encAPIKey := "ENC[APIKey]"

	type fields struct {
		client client.Client
	}
	type args struct {
		dda      *v2alpha1.DatadogAgent
		loadFunc func(*metricsForwarder, *secrets.DummyDecryptor)
	}
	tests := []struct {
		name       string
		fields     fields
		args       args
		wantAPIKey string
		wantErr    bool
		wantFunc   func(*metricsForwarder, *secrets.DummyDecryptor) error
	}{
		{
			name: "creds found in CR",
			fields: fields{
				client: fake.NewFakeClient(),
			},
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", &v2alpha1.GlobalConfig{
					Credentials: &v2alpha1.DatadogCredentials{
						APIKey: ptr.To(apiKey),
					},
				}),
			},
			wantAPIKey: "foundAPIKey",
			wantErr:    false,
		},
		{
			name: "creds found in secrets",
			fields: fields{
				client: fake.NewFakeClient(),
			},
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", &v2alpha1.GlobalConfig{
					Credentials: &v2alpha1.DatadogCredentials{
						APISecret: &v2alpha1.SecretConfig{
							SecretName: "datadog-creds-api",
							KeyName:    "datadog_api_key",
						},
					},
				}),
				loadFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) {
					secret := &corev1.Secret{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "datadog-creds-api",
							Namespace: "foo",
						},
						Data: map[string][]byte{
							"datadog_api_key": []byte(apiKey),
						},
					}
					_ = m.k8sClient.Create(context.TODO(), secret)
				},
			},
			wantAPIKey: "foundAPIKey",
			wantErr:    false,
		},
		{
			name: "enc creds found in cache",
			fields: fields{
				client: fake.NewFakeClient(),
			},
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", &v2alpha1.GlobalConfig{
					Credentials: &v2alpha1.DatadogCredentials{
						APIKey: ptr.To(encAPIKey),
					},
				}),
				loadFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) {
					m.cleanSecretsCache()
					m.creds.Store(encAPIKey, "cachedAPIKey")
				},
			},
			wantAPIKey: "cachedAPIKey",
			wantErr:    false,
			wantFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) error {
				if !d.AssertNumberOfCalls(t, "Decrypt", 0) {
					return errors.New("Wrong number of calls")
				}
				d.AssertExpectations(t)
				return nil
			},
		},
		{
			name: "enc creds not found in cache, call secret backend",
			fields: fields{
				client: fake.NewFakeClient(),
			},
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", &v2alpha1.GlobalConfig{
					Credentials: &v2alpha1.DatadogCredentials{
						APIKey: ptr.To(encAPIKey),
					},
				}),
				loadFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) {
					m.cleanSecretsCache()
					d.On("Decrypt", []string{encAPIKey}).Once()
				},
			},
			wantAPIKey: "DEC[ENC[APIKey]]",
			wantErr:    false,
			wantFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) error {
				v, found := m.creds.Load(encAPIKey)
				assert.True(t, found)
				assert.Equal(t, "DEC[ENC[APIKey]]", v)

				d.AssertExpectations(t)
				return nil
			},
		},
		{
			name: "nil credentials doesn't cause segmentation fault",
			fields: fields{
				client: fake.NewFakeClient(),
			},
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", &v2alpha1.GlobalConfig{}),
				loadFunc: func(m *metricsForwarder, d *secrets.DummyDecryptor) {
				},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &secrets.DummyDecryptor{}
			mf := &metricsForwarder{
				k8sClient:    tt.fields.client,
				decryptor:    d,
				creds:        sync.Map{},
				credsManager: config.NewCredentialManager(fake.NewFakeClient()),
			}
			if tt.args.loadFunc != nil {
				tt.args.loadFunc(mf, d)
			}
			apiKey, err := mf.getCredentialsFromDDA(tt.args.dda)
			if (err != nil) != tt.wantErr {
				t.Errorf("metricsForwarder.getCredentialsFromDDA() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if apiKey != tt.wantAPIKey {
				t.Errorf("metricsForwarder.getCredentialsFromDDA() apiKey = %v, want %v", apiKey, tt.wantAPIKey)
			}
			if tt.wantFunc != nil {
				if err := tt.wantFunc(mf, d); err != nil {
					t.Errorf("metricsForwarder.getCredentialsFromDDA() wantFunc validation error: %v", err)
				}
			}
		})
	}
}

func Test_metricsForwarder_processReconcileError(t *testing.T) {
	platformInfo := kubernetes.NewPlatformInfoFromVersionMaps(
		nil,
		map[string]string{},
		map[string]string{},
	)

	nsn := types.NamespacedName{
		Namespace: "foo",
		Name:      "bar",
	}
	mf := &metricsForwarder{
		namespacedName:      nsn,
		monitoredObjectKind: "DatadogAgent",
		platformInfo:        &platformInfo,
	}
	mf.initGlobalTags()
	ctx := mf.generateDatadogContext()

	tests := []struct {
		name     string
		loadFunc func() (*metricsForwarder, *fakeMetricsForwarder)
		err      error
		wantErr  bool
		wantFunc func(*fakeMetricsForwarder) error
	}{
		{
			name: "last error init value, new unknown error => send unsuccess metric",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				f.On("delegatedSendReconcileMetric", ctx, 0.0, []string{"kube_namespace:foo", "resource_name:bar", "reconcile_err:err_msg", "cr_preferred_version:null"}).Once()
				mf.delegator = f
				mf.lastReconcileErr = errInitValue
				return mf, f
			},
			err:     errors.New("err_msg"),
			wantErr: false,
			wantFunc: func(f *fakeMetricsForwarder) error {
				f.AssertExpectations(t)
				return nil
			},
		},
		{
			name: "last error init value, new auth error => send unsuccess metric",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				f.On("delegatedSendReconcileMetric", ctx, 0.0, []string{"kube_namespace:foo", "resource_name:bar", "reconcile_err:Unauthorized", "cr_preferred_version:null"}).Once()
				mf.delegator = f
				mf.lastReconcileErr = errInitValue
				return mf, f
			},
			err:     apierrors.NewUnauthorized("Auth error"),
			wantErr: false,
			wantFunc: func(f *fakeMetricsForwarder) error {
				f.AssertExpectations(t)
				return nil
			},
		},
		{
			name: "last error init value, new error is nil => send success metric",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				f.On("delegatedSendReconcileMetric", ctx, 1.0, []string{"kube_namespace:foo", "resource_name:bar", "reconcile_err:null", "cr_preferred_version:null"}).Once()
				mf.delegator = f
				mf.lastReconcileErr = errInitValue
				return mf, f
			},
			err:     nil,
			wantErr: false,
			wantFunc: func(f *fakeMetricsForwarder) error {
				f.AssertExpectations(t)
				return nil
			},
		},
		{
			name: "last error nil, new error is nil => don't send metric",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				mf.delegator = f
				mf.lastReconcileErr = nil
				return mf, f
			},
			err:     nil,
			wantErr: false,
			wantFunc: func(f *fakeMetricsForwarder) error {
				if !f.AssertNumberOfCalls(t, "delegatedSendReconcileMetric", 0) {
					return errors.New("Wrong number of calls")
				}
				f.AssertExpectations(t)
				return nil
			},
		},
		{
			name: "last error not nil and not init value, new error equals last error => send unsuccess metric",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				f.On("delegatedSendReconcileMetric", ctx, 0.0, []string{"kube_namespace:foo", "resource_name:bar", "reconcile_err:Unauthorized", "cr_preferred_version:null"}).Once()
				mf.delegator = f
				mf.lastReconcileErr = apierrors.NewUnauthorized("Auth error")
				return mf, f
			},
			err:     apierrors.NewUnauthorized("Auth error"),
			wantErr: false,
			wantFunc: func(f *fakeMetricsForwarder) error {
				f.AssertExpectations(t)
				return nil
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dd, f := tt.loadFunc()
			if err := dd.processReconcileError(tt.err); (err != nil) != tt.wantErr {
				t.Errorf("metricsForwarder.processReconcileError() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err := tt.wantFunc(f); err != nil {
				t.Errorf("metricsForwarder.processReconcileError() wantFunc validation error: %v", err)
			}
		})
	}
}

func Test_metricsForwarder_prepareReconcileMetric(t *testing.T) {
	defaultGlobalTags := []string{"gtagkey:gtagvalue"}
	defaultTags := []string{"tagkey:tagvalue"}
	tests := []struct {
		name         string
		reconcileErr error
		want         float64
		want1        []string
		wantErr      bool
	}{
		{
			name:         "lastReconcileErr init value",
			reconcileErr: errInitValue,
			want:         0.0,
			want1:        nil,
			wantErr:      true,
		},
		{
			name:         "lastReconcileErr nil",
			reconcileErr: nil,
			want:         1.0,
			want1:        []string{"gtagkey:gtagvalue", "tagkey:tagvalue", "reconcile_err:null", "cr_preferred_version:v1", "cr_other_version:v1alpha1"},
			wantErr:      false,
		},
		{
			name:         "lastReconcileErr updated and not nil",
			reconcileErr: apierrors.NewUnauthorized("Auth error"),
			want:         0.0,
			want1:        []string{"gtagkey:gtagvalue", "tagkey:tagvalue", "reconcile_err:Unauthorized", "cr_preferred_version:v1", "cr_other_version:v1alpha1"},
			wantErr:      false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mf := &metricsForwarder{
				globalTags:          defaultGlobalTags,
				tags:                defaultTags,
				monitoredObjectKind: "DatadogAgent",
				platformInfo:        createPlatformInfo(),
			}
			got, got1, err := mf.prepareReconcileMetric(tt.reconcileErr)
			if (err != nil) != tt.wantErr {
				t.Errorf("metricsForwarder.prepareReconcileMetric() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("metricsForwarder.prepareReconcileMetric() got = %v, want %v", got, tt.want)
			}
			if !reflect.DeepEqual(got1, tt.want1) {
				t.Errorf("metricsForwarder.prepareReconcileMetric() got1 = %v, want %v", got1, tt.want1)
			}
		})
	}
}

func Test_metricsForwarder_cleanSecretsCache(t *testing.T) {
	mf := &metricsForwarder{
		creds: sync.Map{},
	}

	mf.creds.Store("k", "v")

	mf.cleanSecretsCache()

	_, found := mf.creds.Load("k")
	assert.False(t, found)

	mf.creds.Range(func(k, v any) bool {
		t.Error("creds cache not empty")
		return false
	})
}

func Test_metricsForwarder_resetSecretsCache(t *testing.T) {
	mf := &metricsForwarder{
		creds: sync.Map{},
	}

	mf.resetSecretsCache(map[string]string{
		"k": "v",
	})

	v, found := mf.creds.Load("k")
	assert.True(t, found)
	assert.Equal(t, "v", v)

	mf.resetSecretsCache(map[string]string{
		"kk":  "vv",
		"kkk": "vvv",
	})

	_, found = mf.creds.Load("k")
	assert.False(t, found)

	v, found = mf.creds.Load("kk")
	assert.True(t, found)
	assert.Equal(t, "vv", v)

	v, found = mf.creds.Load("kkk")
	assert.True(t, found)
	assert.Equal(t, "vvv", v)
}

func Test_metricsForwarder_getSecretsFromCache(t *testing.T) {
	type args struct {
		encAPIKey string
	}
	tests := []struct {
		name   string
		cached map[string]string
		args   args
		want   string
		want1  bool
	}{
		{
			name: "cache hit",
			cached: map[string]string{
				"apiKey": "decApiKey",
			},
			args: args{
				encAPIKey: "apiKey",
			},
			want:  "decApiKey",
			want1: true,
		},
		{
			name: "apiKey cache miss",
			cached: map[string]string{
				"foo": "bar",
			},
			args: args{
				encAPIKey: "apiKey",
			},
			want:  "",
			want1: false,
		},
		{
			name:   "total cache miss",
			cached: map[string]string{},
			args: args{
				encAPIKey: "apiKey",
			},
			want:  "",
			want1: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mf := &metricsForwarder{
				creds: sync.Map{},
			}
			for k, v := range tt.cached {
				mf.creds.Store(k, v)
			}
			got, got1 := mf.getSecretsFromCache(tt.args.encAPIKey)
			if got != tt.want {
				t.Errorf("metricsForwarder.getSecretsFromCache() got = %v, want %v", got, tt.want)
			}
			if got1 != tt.want1 {
				t.Errorf("metricsForwarder.getSecretsFromCache() got2 = %v, want %v", got1, tt.want1)
			}
		})
	}
}

func Test_getbaseURL(t *testing.T) {
	euSite := "datadoghq.eu"

	type args struct {
		dda *v2alpha1.DatadogAgent
	}
	tests := []struct {
		name string
		args args
		want string
	}{
		{
			name: "Get default baseURL",
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", nil),
			},
			want: "https://api.datadoghq.com",
		},
		{
			name: "Compute baseURL from site when passing Site",
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", &v2alpha1.GlobalConfig{
					Site: &euSite,
				}),
			},
			want: "https://api.datadoghq.eu",
		},
		{
			name: "Compute baseURL from endpoint.URL when Site is not defined",
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", &v2alpha1.GlobalConfig{
					Endpoint: &v2alpha1.Endpoint{
						URL: ptr.To("https://test.url.com"),
					},
				}),
			},
			want: "https://test.url.com",
		},
		{
			name: "Test that DDUrl takes precedence over Site",
			args: args{
				dda: testutils.NewDatadogAgent("foo", "bar", &v2alpha1.GlobalConfig{
					Site: &euSite,
					Endpoint: &v2alpha1.Endpoint{
						URL: ptr.To("https://test.url.com"),
					},
				}),
			},
			want: "https://test.url.com",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := getbaseURL(&tt.args.dda.Spec); got != tt.want {
				t.Errorf("getbaseURL() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_getEventsURL(t *testing.T) {
	tests := []struct {
		name   string
		global *v2alpha1.GlobalConfig
		want   string
	}{
		{
			name: "default",
			want: "https://event-management-intake.datadoghq.com",
		},
		{
			name:   "site",
			global: &v2alpha1.GlobalConfig{Site: ptr.To("datadoghq.eu")},
			want:   "https://event-management-intake.datadoghq.eu",
		},
		{
			name:   "endpoint URL is used as-is",
			global: &v2alpha1.GlobalConfig{Endpoint: &v2alpha1.Endpoint{URL: ptr.To("https://api.proxy.example.com")}},
			want:   "https://api.proxy.example.com",
		},
		{
			name: "endpoint URL takes precedence over site",
			global: &v2alpha1.GlobalConfig{
				Site:     ptr.To("datadoghq.eu"),
				Endpoint: &v2alpha1.Endpoint{URL: ptr.To("https://api.proxy.example.com")},
			},
			want: "https://api.proxy.example.com",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := testutils.NewDatadogAgent("foo", "bar", tt.global)
			assert.Equal(t, tt.want, getEventsURL(&dda.Spec))
		})
	}
}

func Test_setupFromOperator_eventsURL(t *testing.T) {
	tests := []struct {
		name          string
		env           map[string]string
		wantBaseURL   string
		wantEventsURL string
	}{
		{
			name:          "default",
			wantBaseURL:   defaultbaseURL,
			wantEventsURL: defaultEventsURL,
		},
		{
			name:          "DD_SITE",
			env:           map[string]string{constants.DDSite: "datadoghq.eu"},
			wantBaseURL:   "https://api.datadoghq.eu",
			wantEventsURL: "https://event-management-intake.datadoghq.eu",
		},
		{
			name:          "DD_URL is used as-is",
			env:           map[string]string{constants.DDURL: "https://api.proxy.example.com", constants.DDSite: "datadoghq.eu"},
			wantBaseURL:   "https://api.proxy.example.com",
			wantEventsURL: "https://api.proxy.example.com",
		},
		{
			name:          "DD_DD_URL is used as-is",
			env:           map[string]string{constants.DDddURL: "https://api.proxy.example.com"},
			wantBaseURL:   "https://api.proxy.example.com",
			wantEventsURL: "https://api.proxy.example.com",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{constants.DDddURL, constants.DDURL, constants.DDSite} {
				t.Setenv(k, "")
			}
			t.Setenv(constants.DDAPIKey, "api-key")
			t.Setenv(constants.DDAppKey, "app-key")
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			mf := &metricsForwarder{credsManager: config.NewCredentialManager(fake.NewFakeClient())}
			assert.True(t, mf.setupFromOperator())
			assert.Equal(t, tt.wantBaseURL, mf.baseURL)
			assert.Equal(t, tt.wantEventsURL, mf.eventsURL)
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func Test_delegatedSendEvent(t *testing.T) {
	var gotReq *http.Request
	var gotBody []byte
	cfg := datadogapi.NewConfiguration()
	cfg.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotReq = r
		gotBody, _ = io.ReadAll(r.Body)
		return &http.Response{
			StatusCode: http.StatusAccepted,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{}`)),
			Request:    r,
		}, nil
	})}

	mf := &metricsForwarder{
		id:                  "DatadogAgent/datadog/" + strings.Repeat("a", 200),
		monitoredObjectKind: datadogAgentKind,
		apiKey:              "api-key",
		eventsURL:           "https://event-management-intake.datadoghq.eu",
		globalTags:          []string{"cluster_name:foo"},
		tags:                []string{"cr_namespace:datadog"},
		datadogEventsAPI:    datadogV2.NewEventsApi(datadogapi.NewAPIClient(cfg)),
	}

	assert.NoError(t, mf.delegatedSendEvent("Detect Custom Resource foo", DetectionEvent))
	assert.Equal(t, "https://event-management-intake.datadoghq.eu/api/v2/events", gotReq.URL.String())
	assert.Equal(t, "api-key", gotReq.Header.Get("DD-API-KEY"))

	var body map[string]any
	assert.NoError(t, json.Unmarshal(gotBody, &body))
	data := body["data"].(map[string]any)
	assert.Equal(t, "event", data["type"])
	attrs := data["attributes"].(map[string]any)
	assert.Equal(t, "change", attrs["category"])
	assert.Equal(t, "Detect Custom Resource foo", attrs["title"])
	assert.Equal(t, "system", attrs["integration_id"])
	assert.ElementsMatch(t, []any{"cluster_name:foo", "cr_namespace:datadog"}, attrs["tags"])
	_, err := time.Parse(time.RFC3339, attrs["timestamp"].(string))
	assert.NoError(t, err)

	custom := attrs["attributes"].(map[string]any)
	changed := custom["changed_resource"].(map[string]any)
	assert.Equal(t, "configuration", changed["type"])
	assert.Len(t, changed["name"], maxEventChangedResourceNameLen)
	assert.Equal(t, map[string]any{"kind": datadogAgentKind, "action": "Detect"}, custom["change_metadata"])
}

func createPlatformInfo() *kubernetes.PlatformInfo {
	platformInfo := kubernetes.NewPlatformInfoFromVersionMaps(
		nil,
		map[string]string{
			"DatadogAgent": "v1",
		},
		map[string]string{
			"DatadogAgent": "v1alpha1",
		},
	)
	return &platformInfo
}

func TestMetricsForwarder_sendFeatureMetric(t *testing.T) {
	fmf := &fakeMetricsForwarder{}
	nsn := types.NamespacedName{
		Namespace: "foo",
		Name:      "bar",
	}
	mf := &metricsForwarder{
		namespacedName:      nsn,
		delegator:           fmf,
		monitoredObjectKind: "DatadogAgent",
	}
	mf.initGlobalTags()
	ctx := mf.generateDatadogContext()

	tests := []struct {
		name     string
		loadFunc func() (*metricsForwarder, *fakeMetricsForwarder)
		feature  string
		tags     []string
		wantErr  bool
		wantFunc func(*fakeMetricsForwarder) error
	}{
		{
			name: "send feature metric",
			loadFunc: func() (*metricsForwarder, *fakeMetricsForwarder) {
				f := &fakeMetricsForwarder{}
				f.On("delegatedSendFeatureMetric", ctx, "test_feature")
				mf.delegator = f
				return mf, f
			},
			feature: "test_feature",
			wantErr: false,
			wantFunc: func(f *fakeMetricsForwarder) error {
				if !f.AssertCalled(t, "delegatedSendFeatureMetric", ctx, "test_feature") {
					return errors.New("Function not called")
				}
				if !f.AssertNumberOfCalls(t, "delegatedSendFeatureMetric", 1) {
					return errors.New("Wrong number of calls")
				}
				return nil
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dd, f := tt.loadFunc()
			if err := dd.sendFeatureMetric(ctx, tt.feature); (err != nil) != tt.wantErr {
				t.Errorf("metricsForwarder.sendFeatureMetric() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err := tt.wantFunc(f); err != nil {
				t.Errorf("metricsForwarder.sendFeatureMetric() wantFunc validation error: %v", err)
			}
		})
	}
}

func Test_setEnabledFeatures(t *testing.T) {
	tests := []struct {
		name            string
		enabledFeatures []string
		expected        map[string][]string
	}{
		{
			name:            "empty features",
			enabledFeatures: []string{},
			expected:        map[string][]string{"foo": {}},
		},
		{
			name:            "one feature",
			enabledFeatures: []string{"feature1"},
			expected:        map[string][]string{"foo": {"feature1"}},
		},
		{
			name:            "multiple features",
			enabledFeatures: []string{"feature1", "feature2"},
			expected:        map[string][]string{"foo": {"feature1", "feature2"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mf := &metricsForwarder{
				id: "foo",
			}

			mf.setEnabledFeatures(tt.enabledFeatures)
			assert.Equal(t, tt.expected, mf.EnabledFeatures)
		})
	}
}
