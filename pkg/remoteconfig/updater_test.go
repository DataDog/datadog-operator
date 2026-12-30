// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package remoteconfig

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	rcclient "github.com/DataDog/datadog-agent/pkg/config/remote/client"
	rcservice "github.com/DataDog/datadog-agent/pkg/config/remote/service"
	pbgo "github.com/DataDog/datadog-agent/pkg/proto/pbgo/core"
	"github.com/DataDog/datadog-agent/pkg/remoteconfig/state"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var testAdditionalUpdaterTags = []string{
	"eks_installation_id:123e4567-e89b-42d3-a456-426614174000",
	"eks_arn_sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	"managed_agent_installation:eks-addon-config-v1",
}

func TestConfigureServiceInitializesConfig(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	tests := []struct {
		name         string
		site         string
		directorRoot string
		configRoot   string
	}{
		{name: "production", site: "datadoghq.com"},
		{name: "staging", site: "datad0g.com"},
		{name: "custom roots", site: "datad0g.com", directorRoot: "director-root", configRoot: "config-root"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			updater := NewRemoteConfigUpdater(nil, logr.Discard())
			require.NoError(t, updater.configureService("api-key", tt.site, "test-cluster", tt.directorRoot, tt.configRoot, ""))

			cfg := updater.serviceConf.cfg
			assert.Equal(t, tt.site, cfg.GetString("site"), "TUF root selection must use the configured site")
			assert.Equal(t, "api-key", cfg.GetString("api_key"))
			assert.Equal(t, tt.directorRoot, cfg.GetString("remote_configuration.director_root"))
			assert.Equal(t, tt.configRoot, cfg.GetString("remote_configuration.config_root"))
		})
	}
}

func TestStartClosesServiceWhenClientCreationFails(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	wantErr := errors.New("client creation failed")
	originalNewRemoteConfigClient := newRemoteConfigClient
	t.Cleanup(func() {
		newRemoteConfigClient = originalNewRemoteConfigClient
	})
	newRemoteConfigClient = func(_ rcclient.ConfigFetcher, _ ...func(*rcclient.Options)) (*rcclient.Client, error) {
		return nil, wantErr
	}

	updater := NewRemoteConfigUpdater(nil, logr.Discard())
	err := updater.Start("api-key", "datadoghq.com", "", "", "", "https://config.datadoghq.com")
	require.ErrorIs(t, err, wantErr)
	assert.Nil(t, updater.rcService)
	assert.Nil(t, updater.rcClient)

	databaseFiles, err := filepath.Glob(filepath.Join(updater.serviceConf.rcDatabaseDir, "remote-config-*.db"))
	require.NoError(t, err)
	require.Len(t, databaseFiles, 1)

	database, err := bbolt.Open(databaseFiles[0], 0600, &bbolt.Options{
		ReadOnly: true,
		Timeout:  100 * time.Millisecond,
	})
	require.NoError(t, err, "the failed setup attempt must release the database lock")
	require.NoError(t, database.Close())
}

func TestStartInitializesStableClient(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	originalNewRemoteConfigClient := newRemoteConfigClient
	t.Cleanup(func() {
		newRemoteConfigClient = originalNewRemoteConfigClient
	})
	newRemoteConfigClient = func(_ rcclient.ConfigFetcher, options ...func(*rcclient.Options)) (*rcclient.Client, error) {
		options = append(options, rcclient.WithoutTufVerification())
		return rcclient.NewClient(stoppedConfigFetcher{}, options...)
	}

	updater := NewRemoteConfigUpdater(
		nil,
		logr.Discard(),
		WithInitialInstallerConfigVersion(InstallerStateUnknownConfigVersion),
	)
	require.NoError(t, updater.Start("api-key", "datadoghq.com", "test-cluster", "", "", "https://config.datadoghq.com"))
	require.Same(t, updater, updater.Client())
	require.Len(t, updater.GetInstallerPackages(), 1)
	assert.Equal(t, InstallerStateUnknownConfigVersion, updater.GetInstallerPackages()[0].GetStableConfigVersion())

	wantState := []*pbgo.PackageState{{Package: "datadog-operator", StableConfigVersion: "stable"}}
	updater.SetInstallerPackages(wantState)
	assert.Equal(t, wantState, updater.GetInstallerPackages())
	updater.Subscribe("TEST_PRODUCT", func(map[string]state.RawConfig, func(string, state.ApplyStatus)) {})
	require.Len(t, updater.subscriptions, 4)

	require.NoError(t, updater.Stop())
	assert.Nil(t, updater.Client())
	assert.Nil(t, updater.GetInstallerPackages())
}

func TestInitialInstallerConfigVersion(t *testing.T) {
	tests := []struct {
		name     string
		override string
		want     string
	}{
		{name: "standard Remote Config client", want: "empty"},
		{name: "overridden initial version", override: InstallerStateUnknownConfigVersion, want: InstallerStateUnknownConfigVersion},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			updater := &RemoteConfigUpdater{initialInstallerConfigVersionOverride: test.override}
			assert.Equal(t, test.want, updater.initialInstallerConfigVersion())
		})
	}
}

func TestRemoteConfigUpdaterOptions(t *testing.T) {
	dynamicTags := func(context.Context) ([]string, error) {
		return []string{"operator_config_updates:ready"}, nil
	}
	updater := NewRemoteConfigUpdater(
		newFakeClient(t),
		logr.Discard(),
		WithAdditionalUpdaterTags("provider:eks", "installation:test"),
		WithDynamicUpdaterTags(dynamicTags),
		WithInitialInstallerConfigVersion(InstallerStateUnknownConfigVersion),
	)

	assert.Equal(t, []string{"provider:eks", "installation:test"}, updater.additionalUpdaterTags)
	require.NotNil(t, updater.dynamicUpdaterTags)
	tags, err := updater.dynamicUpdaterTags(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"operator_config_updates:ready"}, tags)
	assert.Equal(t, InstallerStateUnknownConfigVersion, updater.initialInstallerConfigVersion())
	assert.Nil(t, updater.Client())
	assert.NotPanics(t, func() {
		updater.SetInstallerPackages(nil)
		updater.Subscribe("TEST_PRODUCT", func(map[string]state.RawConfig, func(string, state.ApplyStatus)) {})
	})
	require.Len(t, updater.subscriptions, 1)
}

type stoppedConfigFetcher struct{}

func (stoppedConfigFetcher) ClientGetConfigs(context.Context, *pbgo.ClientGetConfigsRequest) (*pbgo.ClientGetConfigsResponse, error) {
	return nil, status.Error(codes.Unimplemented, "stopped test client")
}

func TestRefreshUpdaterTagsPreservesClientAndFullInstallerState(t *testing.T) {
	acknowledgedOperationID := "123e4567-e89b-42d3-a456-426614174010"
	current, err := rcclient.NewClient(stoppedConfigFetcher{}, rcclient.WithoutTufVerification())
	require.NoError(t, err)
	t.Cleanup(current.Close)
	current.ID = "stable-client-id"
	originalState := &pbgo.ClientUpdater{
		Tags:               []string{"updater_type:datadog-operator"},
		AvailableDiskSpace: 42,
		SecretsPubKey:      "public-key",
		Packages: []*pbgo.PackageState{{
			Package:                 "datadog-operator",
			StableVersion:           "1.2.3",
			ExperimentVersion:       "1.2.4",
			StableConfigVersion:     acknowledgedOperationID,
			ExperimentConfigVersion: "experiment-config",
			RunningVersion:          "1.2.3",
			RunningConfigVersion:    acknowledgedOperationID,
			HeartbeatTimestamp:      1234,
			Completion:              0.75,
			ProcessStates:           map[string]string{"agent": "running"},
			Task: &pbgo.PackageStateTask{
				Id:    acknowledgedOperationID,
				State: pbgo.TaskState_DONE,
			},
		}},
	}
	current.SetInstallerState(originalState)

	wantTags := append([]string{"updater_type:datadog-operator"}, testAdditionalUpdaterTags...)
	wantTags = append(wantTags,
		"managed_agent_installation_ack:"+acknowledgedOperationID,
		"operator_config_updates:ready",
	)
	updater := &RemoteConfigUpdater{
		rcClient:              current,
		rcService:             &rcservice.CoreAgentService{},
		additionalUpdaterTags: testAdditionalUpdaterTags,
		dynamicUpdaterTags: func(context.Context) ([]string, error) {
			return wantTags[len(wantTags)-2:], nil
		},
		logger:      logr.Discard(),
		updaterTags: append([]string(nil), originalState.Tags...),
	}

	require.NoError(t, updater.RefreshUpdaterTags(context.Background()))
	assert.Same(t, current, updater.rcClient)
	assert.Equal(t, "stable-client-id", updater.rcClient.ID)
	refreshed := updater.rcClient.GetInstallerState()
	assert.NotSame(t, originalState, refreshed)
	assert.Equal(t, []string{"updater_type:datadog-operator"}, originalState.GetTags(), "the previously published snapshot must remain immutable")
	assert.Equal(t, wantTags, refreshed.GetTags())
	wantState := proto.Clone(originalState).(*pbgo.ClientUpdater)
	wantState.Tags = wantTags
	assert.True(t, proto.Equal(wantState, refreshed))
	assert.Equal(t, map[string]string{"agent": "running"}, refreshed.GetPackages()[0].GetProcessStates())
	refreshed.GetPackages()[0].ProcessStates["agent"] = "stopped"
	assert.Equal(t, "running", originalState.GetPackages()[0].GetProcessStates()["agent"], "the previous snapshot's process states must remain immutable")
	assert.Same(t, updater, updater.Client())

	unchanged := updater.rcClient.GetInstallerState()
	require.NoError(t, updater.RefreshUpdaterTags(context.Background()))
	assert.Same(t, unchanged, updater.rcClient.GetInstallerState(), "unchanged tags must be a no-op")
}

func TestRefreshUpdaterTagsSerializesConcurrentPackageUpdates(t *testing.T) {
	current, err := rcclient.NewClient(stoppedConfigFetcher{}, rcclient.WithoutTufVerification())
	require.NoError(t, err)
	t.Cleanup(current.Close)
	current.SetInstallerState(&pbgo.ClientUpdater{
		Tags:     []string{"updater_type:datadog-operator"},
		Packages: []*pbgo.PackageState{{Package: "datadog-operator"}},
	})

	var dynamicTagMu sync.Mutex
	dynamicTag := "operator_config_updates:initial"
	updater := &RemoteConfigUpdater{
		rcClient:  current,
		rcService: &rcservice.CoreAgentService{},
		dynamicUpdaterTags: func(context.Context) ([]string, error) {
			dynamicTagMu.Lock()
			defer dynamicTagMu.Unlock()
			return []string{dynamicTag}, nil
		},
		logger:      logr.Discard(),
		updaterTags: []string{"updater_type:datadog-operator"},
	}

	const iterations = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < iterations; i++ {
			dynamicTagMu.Lock()
			dynamicTag = fmt.Sprintf("operator_config_updates:%d", i)
			dynamicTagMu.Unlock()
			require.NoError(t, updater.RefreshUpdaterTags(context.Background()))
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < iterations; i++ {
			updater.SetInstallerPackages([]*pbgo.PackageState{{
				Package:             "datadog-operator",
				StableConfigVersion: fmt.Sprintf("config-%d", i),
			}})
		}
	}()
	close(start)
	wg.Wait()

	state := current.GetInstallerState()
	require.Len(t, state.GetPackages(), 1)
	assert.Equal(t, "config-49", state.GetPackages()[0].GetStableConfigVersion())
	assert.Len(t, state.GetTags(), 2)
	assert.Equal(t, "operator_config_updates:49", state.GetTags()[1])
}

func TestRefreshUpdaterTagsKeepsExistingSubscriptions(t *testing.T) {
	current, err := rcclient.NewClient(stoppedConfigFetcher{}, rcclient.WithoutTufVerification())
	require.NoError(t, err)
	t.Cleanup(current.Close)
	current.SetInstallerState(&pbgo.ClientUpdater{Tags: []string{"updater_type:datadog-operator"}})
	updater := &RemoteConfigUpdater{
		rcClient:  current,
		rcService: &rcservice.CoreAgentService{},
		dynamicUpdaterTags: func(context.Context) ([]string, error) {
			return []string{"operator_config_updates:ready"}, nil
		},
		logger:      logr.Discard(),
		updaterTags: []string{"updater_type:datadog-operator"},
	}

	callbackCalls := 0
	updater.Subscribe("TEST_PRODUCT", func(map[string]state.RawConfig, func(string, state.ApplyStatus)) {
		callbackCalls++
	})
	callback := updater.wrapRemoteConfigCallback(current, updater.subscriptions[0].callback)

	require.NoError(t, updater.RefreshUpdaterTags(context.Background()))
	assert.Same(t, current, updater.rcClient)
	callback(nil, func(string, state.ApplyStatus) {})
	assert.Equal(t, 1, callbackCalls)
}

func TestGetUpdaterTags(t *testing.T) {
	clusterUID := types.UID("test-cluster-uid")
	acknowledgedOperationID := "123e4567-e89b-42d3-a456-426614174010"

	tests := []struct {
		name           string
		clusterName    string
		additionalTags []string
		objects        []client.Object
		dynamicTags    []string
		want           []string
	}{
		{
			name:           "with additional updater tags",
			clusterName:    "test-cluster",
			additionalTags: testAdditionalUpdaterTags,
			want: []string{
				"updater_type:datadog-operator",
				"cluster_name:test-cluster",
				"eks_installation_id:123e4567-e89b-42d3-a456-426614174000",
				"eks_arn_sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				"managed_agent_installation:eks-addon-config-v1",
			},
		},
		{
			name:           "with dynamic updater tags",
			clusterName:    "test-cluster",
			additionalTags: testAdditionalUpdaterTags,
			dynamicTags: []string{
				"managed_agent_installation_ack:" + acknowledgedOperationID,
				"operator_config_updates:ready",
			},
			want: []string{
				"updater_type:datadog-operator",
				"cluster_name:test-cluster",
				"eks_installation_id:123e4567-e89b-42d3-a456-426614174000",
				"eks_arn_sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				"managed_agent_installation:eks-addon-config-v1",
				"managed_agent_installation_ack:" + acknowledgedOperationID,
				"operator_config_updates:ready",
			},
		},
		{
			name:           "without dynamic updater tags",
			clusterName:    "test-cluster",
			additionalTags: testAdditionalUpdaterTags,
			want: []string{
				"updater_type:datadog-operator",
				"cluster_name:test-cluster",
				"eks_installation_id:123e4567-e89b-42d3-a456-426614174000",
				"eks_arn_sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				"managed_agent_installation:eks-addon-config-v1",
			},
		},
		{
			name:        "with cluster name and cluster uid",
			clusterName: "test-cluster",
			objects: []client.Object{
				&corev1.Namespace{
					ObjectMeta: metav1.ObjectMeta{
						Name: "kube-system",
						UID:  clusterUID,
					},
				},
			},
			want: []string{
				"updater_type:datadog-operator",
				"cluster_name:test-cluster",
				"cluster_id:" + string(clusterUID),
			},
		},
		{
			name:        "without cluster uid",
			clusterName: "test-cluster",
			want: []string{
				"updater_type:datadog-operator",
				"cluster_name:test-cluster",
			},
		},
		{
			name: "without cluster name",
			objects: []client.Object{
				&corev1.Namespace{
					ObjectMeta: metav1.ObjectMeta{
						Name: "kube-system",
						UID:  clusterUID,
					},
				},
			},
			want: []string{
				"updater_type:datadog-operator",
				"cluster_id:" + string(clusterUID),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			updater := &RemoteConfigUpdater{
				kubeClient:            newFakeClient(t, tt.objects...),
				logger:                logr.Discard(),
				additionalUpdaterTags: tt.additionalTags,
				dynamicUpdaterTags: func(context.Context) ([]string, error) {
					return tt.dynamicTags, nil
				},
				serviceConf: RcServiceConfiguration{
					clusterName: tt.clusterName,
				},
			}

			got, err := updater.getUpdaterTags(context.Background(), true)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestInitialUpdaterTagsExcludeDynamicTags(t *testing.T) {
	dynamicCalls := 0
	updater := &RemoteConfigUpdater{
		kubeClient:            newFakeClient(t),
		additionalUpdaterTags: testAdditionalUpdaterTags,
		dynamicUpdaterTags: func(context.Context) ([]string, error) {
			dynamicCalls++
			return []string{"operator_config_updates:ready"}, nil
		},
	}

	tags, err := updater.getUpdaterTags(context.Background(), false)

	require.NoError(t, err)
	assert.Zero(t, dynamicCalls)
	assert.NotContains(t, tags, "operator_config_updates:ready")
}

func TestRefreshUpdaterTagsPublishesStaticTagsWhenDynamicTagsAreUnavailable(t *testing.T) {
	current, err := rcclient.NewClient(stoppedConfigFetcher{}, rcclient.WithoutTufVerification())
	require.NoError(t, err)
	t.Cleanup(current.Close)
	staleTags := append([]string{"updater_type:datadog-operator"}, testAdditionalUpdaterTags...)
	staleTags = append(staleTags, "managed_agent_installation_ack:stale", "operator_config_updates:ready")
	current.SetInstallerState(&pbgo.ClientUpdater{
		Tags:               staleTags,
		AvailableDiskSpace: 42,
		SecretsPubKey:      "public-key",
	})

	updater := &RemoteConfigUpdater{
		rcClient:              current,
		rcService:             &rcservice.CoreAgentService{},
		additionalUpdaterTags: testAdditionalUpdaterTags,
		dynamicUpdaterTags: func(context.Context) ([]string, error) {
			return nil, errors.New("dynamic updater tags unavailable")
		},
		logger:      logr.Discard(),
		updaterTags: append([]string(nil), staleTags...),
	}

	err = updater.RefreshUpdaterTags(context.Background())

	require.ErrorContains(t, err, "dynamic updater tags unavailable")
	assert.Same(t, current, updater.rcClient)
	state := current.GetInstallerState()
	assert.Equal(t, append([]string{"updater_type:datadog-operator"}, testAdditionalUpdaterTags...), state.GetTags())
	assert.Equal(t, uint64(42), state.GetAvailableDiskSpace())
	assert.Equal(t, "public-key", state.GetSecretsPubKey())
}

func TestRefreshUpdaterTagsRequiresRunningClient(t *testing.T) {
	updater := &RemoteConfigUpdater{
		dynamicUpdaterTags: func(context.Context) ([]string, error) {
			return []string{"operator_config_updates:ready"}, nil
		},
	}

	require.ErrorContains(t, updater.RefreshUpdaterTags(context.Background()), "client is not running")
}

func newFakeClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	assert.NoError(t, corev1.AddToScheme(scheme))

	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func TestConfigureServiceConfigReadable(t *testing.T) {
	updater := &RemoteConfigUpdater{logger: logr.Discard()}
	require.NoError(t, updater.configureService("api-key", "datad0g.com", "", "director-root", "config-root", ""))

	cfg := updater.serviceConf.cfg
	// The Remote Configuration service picks its TUF roots from these values:
	// an empty site selects the prod roots, which fail on datad0g.com.
	assert.Equal(t, "datad0g.com", cfg.GetString("site"))
	assert.Equal(t, "director-root", cfg.GetString("remote_configuration.director_root"))
	assert.Equal(t, "config-root", cfg.GetString("remote_configuration.config_root"))
	assert.Equal(t, "api-key", cfg.GetString("api_key"))
	assert.Equal(t, "https://config.datad0g.com", updater.serviceConf.baseRawURL)
}
