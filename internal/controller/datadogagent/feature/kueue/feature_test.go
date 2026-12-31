// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package kueue

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/zapr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/loglimit"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"
)

const (
	resourcesName      = "foo"
	resourcesNamespace = "bar"
)

var (
	defaultConfigMapName = fmt.Sprintf("%s-%s", resourcesName, defaultKueueConf)
	dcaRBACName          = fmt.Sprintf("%s-%s-%s-dca", resourcesNamespace, resourcesName, kueueRBACPrefix)
	nodeRBACName         = fmt.Sprintf("%s-%s-%s-node", resourcesNamespace, resourcesName, kueueRBACPrefix)
)

func Test_kueueFeature_Configure(t *testing.T) {
	customConfigData := "init_config:\ninstances:\n  - openmetrics_endpoint: https://kueue:8443/metrics\n"

	baseTests := test.FeatureTestSuite{
		{
			Name: "Kueue disabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithKueueEnabled(false).
				Build(),
			WantConfigure: false,
		},
		{
			Name: "Kueue enabled with invalid annotation configuration",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(map[string]string{
					"agent.datadoghq.com/kueue-enabled": "true",
					"agent.datadoghq.com/kueue-config":  "{invalid",
				}).Build(),
			WantConfigure: false,
		},
		{
			Name: "Kueue enabled with valid annotation configuration",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(map[string]string{
					"agent.datadoghq.com/kueue-enabled": "true",
					"agent.datadoghq.com/kueue-config":  `{"collectWorkloadEvents":false,"metricsService":{"name":"my-kueue-metrics","namespace":"my-kueue"}}`,
				}).
				WithClusterChecksEnabled(true).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig("my-kueue-metrics", "my-kueue", false), false),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue enabled with Cluster Agent too old",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithClusterChecksEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.81.0").
				Build(),
			WantConfigure: false,
		},
		{
			Name: "Kueue enabled with node Agent too old",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithClusterChecksEnabled(true).
				WithNodeAgentImage("gcr.io/datadoghq/agent:7.81.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: metadataOnlyDepsWantFunc,
			ClusterAgent:         clusterAgentWantFunc(nil),
		},
		{
			Name: "Kueue enabled with prerelease images",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithClusterChecksEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.82.0-rc.1").
				WithNodeAgentImage("gcr.io/datadoghq/agent:7.82.0-rc.1").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, true), true),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue enabled without cluster checks",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithClusterChecksEnabled(false).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: metadataOnlyDepsWantFunc,
			ClusterAgent:         clusterAgentWantFunc(nil),
		},
		{
			Name: "Kueue enabled",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithClusterChecksEnabled(true).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, true), true),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue enabled with cluster checks runners",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithClusterChecks(true, true).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, true), true),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue enabled with custom config data",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithKueueCustomConf(&v2alpha1.CustomConfig{ConfigData: &customConfigData}).
				WithClusterChecksEnabled(true).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, customConfigData, true),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue enabled with empty custom config data",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithKueueCustomConf(&v2alpha1.CustomConfig{ConfigData: new("")}).
				WithClusterChecksEnabled(true).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, true), true),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue enabled with custom ConfigMap",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithKueueEnabled(true).
				WithKueueCustomConf(&v2alpha1.CustomConfig{ConfigMap: &v2alpha1.ConfigMapConfig{Name: "user-kueue"}}).
				WithClusterChecksEnabled(true).
				Build(),
			WantConfigure: true,
			WantDependenciesFunc: func(t testing.TB, s store.StoreClient) {
				assertClusterRoles(t, s, true)
				_, found := s.Get(kubernetes.ConfigMapKind, resourcesNamespace, defaultConfigMapName)
				assert.False(t, found, "operator ConfigMap should not be created")
				_, found = s.Get(kubernetes.ConfigMapKind, resourcesNamespace, "user-kueue")
				assert.False(t, found, "user ConfigMap should not be managed")
			},
			ClusterAgent: clusterAgentWantFunc(basicVolume("user-kueue")),
		},
		{
			Name: "Kueue enabled with ConfigMap projection items",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(map[string]string{
					"agent.datadoghq.com/kueue-enabled": "true",
					"agent.datadoghq.com/kueue-config":  `{"conf":{"configMap":{"name":"user-kueue","items":[{"key":"conf.yaml","path":"conf.yaml"}]}}}`,
				}).
				WithClusterChecksEnabled(true).
				Build(),
			WantConfigure: true,
			ClusterAgent: clusterAgentWantFunc(&corev1.Volume{
				Name: kueueConfigVolumeName,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: "user-kueue"},
						Items:                []corev1.KeyToPath{{Key: "conf.yaml", Path: "conf.yaml"}},
					},
				},
			}),
		},
		{
			Name: "Kueue Cluster Agent events with Cluster Agent 7.87.0",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kueueAnnotations(`{"clusterAgentEvents":true}`)).
				WithClusterChecksEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, false), false),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName), DDClusterAgentKueueEventsEnabled),
		},
		{
			Name: "Kueue Cluster Agent events with prerelease Cluster Agent overrides collectWorkloadEvents",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kueueAnnotations(`{"clusterAgentEvents":true,"collectWorkloadEvents":true}`)).
				WithClusterChecksEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0-rc.1").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, false), false),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName), DDClusterAgentKueueEventsEnabled),
		},
		{
			Name: "Kueue Cluster Agent events without cluster checks",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kueueAnnotations(`{"clusterAgentEvents":true}`)).
				WithClusterChecksEnabled(false).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: metadataOnlyDepsWantFunc,
			ClusterAgent:         clusterAgentWantFunc(nil, DDClusterAgentKueueEventsEnabled),
		},
		{
			Name: "Kueue Cluster Agent events with Cluster Agent too old keeps node events",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kueueAnnotations(`{"clusterAgentEvents":true}`)).
				WithClusterChecksEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, true), true),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue Cluster Agent events with unparsable Cluster Agent tag keeps node events",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kueueAnnotations(`{"clusterAgentEvents":true}`)).
				WithClusterChecksEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:my-custom-build").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, true), true),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue Cluster Agent events set to false",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kueueAnnotations(`{"clusterAgentEvents":false}`)).
				WithClusterChecksEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: checkDepsWantFunc(defaultConfigMapName, kueueCheckConfig(defaultMetricsServiceName, defaultMetricsServiceNamespace, true), true),
			ClusterAgent:         clusterAgentWantFunc(basicVolume(defaultConfigMapName)),
		},
		{
			Name: "Kueue with GPU topology",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations("")).
				WithClusterAgentImage(gpuTopologyClusterAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(true),
			ClusterAgent:         clusterAgentWantFunc(nil, featureutils.DDGPUTopologyEnabled),
		},
		{
			Name: "Kueue with GPU topology and prerelease Cluster Agent",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations("")).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.88.0-rc.1").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(true),
			ClusterAgent:         clusterAgentWantFunc(nil, featureutils.DDGPUTopologyEnabled),
		},
		{
			Name: "Kueue with GPU topology configuration",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations(`{"assumedTolerations":[{"key":"dedicated","operator":"Exists","effect":"NoSchedule"}],"maxDomainsPerLevel":100}`)).
				WithClusterAgentImage(gpuTopologyClusterAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(true),
			ClusterAgent: clusterAgentEnvWantFunc([]*corev1.EnvVar{
				{Name: DDClusterAgentKueueEnabled, Value: "true"},
				{Name: featureutils.DDGPUTopologyEnabled, Value: "true"},
				{Name: featureutils.DDGPUTopologyAssumedTolerations, Value: `[{"key":"dedicated","operator":"Exists","effect":"NoSchedule"}]`},
				{Name: featureutils.DDGPUTopologyMaxDomainsPerLevel, Value: "100"},
			}),
		},
		{
			Name: "Kueue with GPU topology and Cluster Agent too old",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations("")).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(false),
			ClusterAgent:         clusterAgentWantFunc(nil),
		},
		{
			Name: "Kueue with invalid GPU topology configuration keeps Kueue",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations(`{"maxDomains":100}`)).
				WithClusterAgentImage(gpuTopologyClusterAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(false),
			ClusterAgent:         clusterAgentWantFunc(nil),
		},
		{
			Name: "GPU topology without Kueue",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(map[string]string{featureutils.EnableGPUTopologyAnnotation: "true"}).
				WithClusterAgentImage(gpuTopologyClusterAgentImage).
				Build(),
			WantConfigure: false,
		},
	}
	invalidConfigs := []struct {
		name   string
		config string
	}{
		{name: "uppercase service name", config: `{"metricsService":{"name":"Bad-Service"}}`},
		{name: "service name over 63 characters", config: fmt.Sprintf(`{"metricsService":{"name":%q}}`, strings.Repeat("a", 64))},
		{name: "newline in service namespace", config: fmt.Sprintf(`{"metricsService":{"namespace":%q}}`, "bad\nnamespace")},
		{name: "unknown top-level field", config: `{"collectWorkloadEvent":false}`},
		{name: "unknown metrics service field", config: `{"metricsService":{"nam":"custom-service"}}`},
		{name: "unknown custom config field", config: `{"conf":{"configDate":"content"}}`},
		{name: "ConfigMap item without key", config: `{"conf":{"configMap":{"name":"user-kueue","items":[{"path":"conf.yaml"}]}}}`},
		{name: "ConfigMap item without path", config: `{"conf":{"configMap":{"name":"user-kueue","items":[{"key":"conf.yaml"}]}}}`},
		{name: "trailing JSON value", config: `{} {}`},
		{name: "non-boolean clusterAgentEvents", config: `{"clusterAgentEvents":"yes"}`},
	}
	tests := make(test.FeatureTestSuite, 0, len(baseTests)+len(invalidConfigs))
	tests = append(tests, baseTests...)
	for _, tc := range invalidConfigs {
		tests = append(tests, test.FeatureTest{
			Name: "Kueue rejects " + tc.name,
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(map[string]string{
					"agent.datadoghq.com/kueue-enabled": "true",
					"agent.datadoghq.com/kueue-config":  tc.config,
				}).Build(),
			WantConfigure: false,
		})
	}

	tests.Run(t, buildKueueFeature)
}

const gpuTopologyClusterAgentImage = "gcr.io/datadoghq/cluster-agent:7.88.0"

// gpuTopologyAnnotations enables Kueue and the GPU topology, with the given GPU topology configuration if not empty.
func gpuTopologyAnnotations(config string) map[string]string {
	annotations := map[string]string{
		"agent.datadoghq.com/kueue-enabled":      "true",
		featureutils.EnableGPUTopologyAnnotation: "true",
	}
	if config != "" {
		annotations[featureutils.GPUTopologyConfigAnnotation] = config
	}
	return annotations
}

// assertGPUTopologyRBAC checks whether the Cluster Agent role grants list/watch on the Kueue Topologies.
func assertGPUTopologyRBAC(want bool) func(testing.TB, store.StoreClient) {
	return func(t testing.TB, s store.StoreClient) {
		obj, found := s.Get(kubernetes.ClusterRolesKind, "", dcaRBACName)
		require.True(t, found, "ClusterRole %s", dcaRBACName)
		rules := obj.(*rbacv1.ClusterRole).Rules
		assert.Contains(t, rules, kueueClusterAgentRBACPolicyRules[0])
		for _, rule := range kueueGPUTopologyClusterAgentRBACPolicyRules {
			if want {
				assert.Contains(t, rules, rule)
			} else {
				assert.NotContains(t, rules, rule)
			}
		}
	}
}

// clusterAgentEnvWantFunc checks the exact Cluster Agent env vars.
func clusterAgentEnvWantFunc(want []*corev1.EnvVar) *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)
			assert.Equal(t, want, mgr.EnvVarMgr.EnvVarsByC[apicommon.ClusterAgentContainerName])
		})
}

func kueueAnnotations(config string) map[string]string {
	return map[string]string{
		"agent.datadoghq.com/kueue-enabled": "true",
		"agent.datadoghq.com/kueue-config":  config,
	}
}

func basicVolume(cmName string) *corev1.Volume {
	return &corev1.Volume{
		Name: kueueConfigVolumeName,
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: cmName},
			},
		},
	}
}

func metadataOnlyDepsWantFunc(t testing.TB, s store.StoreClient) {
	assertClusterRoles(t, s, false)
	_, found := s.Get(kubernetes.ConfigMapKind, resourcesNamespace, defaultConfigMapName)
	assert.False(t, found, "check ConfigMap should not be created")
}

func checkDepsWantFunc(cmName, wantConfig string, wantNodeRole bool) func(testing.TB, store.StoreClient) {
	return func(t testing.TB, s store.StoreClient) {
		obj, found := s.Get(kubernetes.ConfigMapKind, resourcesNamespace, cmName)
		require.True(t, found, "should have created the check ConfigMap")
		assert.Equal(t, map[string]string{kueueConfFileName: wantConfig}, obj.(*corev1.ConfigMap).Data)

		assertClusterRoles(t, s, wantNodeRole)
	}
}

// assertClusterRoles checks that the Cluster Agent role is always bound, and the node Agent role only when wanted.
func assertClusterRoles(t testing.TB, s store.StoreClient, wantNodeRole bool) {
	for name, want := range map[string]bool{dcaRBACName: true, nodeRBACName: wantNodeRole} {
		_, foundRole := s.Get(kubernetes.ClusterRolesKind, "", name)
		_, foundBinding := s.Get(kubernetes.ClusterRoleBindingKind, "", name)
		assert.Equal(t, want, foundRole, "ClusterRole %s", name)
		assert.Equal(t, want, foundBinding, "ClusterRoleBinding %s", name)
	}
}

// clusterAgentWantFunc checks the Cluster Agent env vars (the enabled one plus extraEnvNames, set to "true"), and the check volume when wantVolume is set.
func clusterAgentWantFunc(wantVolume *corev1.Volume, extraEnvNames ...string) *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)

			wantEnv := make([]*corev1.EnvVar, 0, 1+len(extraEnvNames))
			wantEnv = append(wantEnv, &corev1.EnvVar{Name: DDClusterAgentKueueEnabled, Value: "true"})
			for _, name := range extraEnvNames {
				wantEnv = append(wantEnv, &corev1.EnvVar{Name: name, Value: "true"})
			}
			assert.Equal(t, wantEnv, mgr.EnvVarMgr.EnvVarsByC[apicommon.ClusterAgentContainerName])

			mounts := mgr.VolumeMountMgr.VolumeMountsByC[apicommon.ClusterAgentContainerName]
			if wantVolume == nil {
				assert.Empty(t, mgr.VolumeMgr.Volumes)
				assert.Empty(t, mounts)
				return
			}

			assert.Equal(t, []*corev1.Volume{wantVolume}, mgr.VolumeMgr.Volumes)
			assert.Equal(t, []*corev1.VolumeMount{{
				Name:      kueueConfigVolumeName,
				MountPath: "/etc/datadog-agent/conf.d/kueue.d",
				ReadOnly:  true,
			}}, mounts)
		})
}

func Test_kueueFeature_RateLimitedAdvisories(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	baseLogger := zapr.NewLogger(zap.New(core))
	limiter := loglimit.NewLimiter(10*time.Minute, 128)

	dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
		WithKueueEnabled(true).
		WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.70.0").
		Build()
	dda.Generation = 1

	reconcile := func() {
		opts := &feature.Options{
			Logger: loglimit.Attach(baseLogger, limiter, loglimit.ScopeFromObject(dda)),
		}
		buildKueueFeature(opts).Configure(dda, &dda.Spec, nil)
	}

	reconcile()
	reconcile()
	dda.Generation = 2
	reconcile()

	require.Equal(t, 3, logs.Len())
	assert.Equal(t, zapcore.InfoLevel, logs.All()[0].Level)
	assert.Contains(t, logs.All()[0].Message, "Kueue feature needs a newer Cluster Agent")
	assert.Equal(t, zapcore.DebugLevel, logs.All()[1].Level)
	assert.Equal(t, zapcore.InfoLevel, logs.All()[2].Level)
}
