// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package kaischeduler

import (
	"fmt"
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
	clusterAgentImage  = "gcr.io/datadoghq/cluster-agent:7.86.0"
	nodeAgentImage     = "gcr.io/datadoghq/agent:7.86.0"
)

var dcaRBACName = fmt.Sprintf("%s-%s-%s-dca", resourcesNamespace, resourcesName, kaiSchedulerRBACPrefix)

func Test_kaiSchedulerFeature_Configure(t *testing.T) {
	tests := test.FeatureTestSuite{
		{
			Name: "KAI Scheduler annotation absent",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithGPUMonitoringEnabled(true).
				WithClusterAgentImage(clusterAgentImage).
				WithNodeAgentImage(nodeAgentImage).
				Build(),
			WantConfigure: false,
		},
		{
			Name: "KAI Scheduler annotation not true",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerAnnotation("false")).
				WithGPUMonitoringEnabled(true).
				WithClusterAgentImage(clusterAgentImage).
				WithNodeAgentImage(nodeAgentImage).
				Build(),
			WantConfigure: false,
		},
		{
			Name: "KAI Scheduler enabled with Cluster Agent too old",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerAnnotation("true")).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.85.0").
				Build(),
			WantConfigure: false,
		},
		{
			Name: "KAI Scheduler enabled with prerelease Cluster Agent",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerAnnotation("true")).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0-rc.1").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true),
		},
		{
			Name: "KAI Scheduler enabled without GPU monitoring",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerAnnotation("true")).
				WithClusterAgentImage(clusterAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true),
			Agent:                nodeAgentWantFunc(false),
		},
		{
			Name: "KAI Scheduler enabled with GPU monitoring",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerAnnotation("true")).
				WithGPUMonitoringEnabled(true).
				WithClusterAgentImage(clusterAgentImage).
				WithNodeAgentImage(nodeAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true),
			Agent:                nodeAgentWantFunc(true),
		},
		{
			Name: "KAI Scheduler enabled with GPU monitoring and Cluster Agent too old",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerAnnotation("true")).
				WithGPUMonitoringEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.85.0").
				WithNodeAgentImage(nodeAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(false),
			ClusterAgent:         clusterAgentWantFunc(false),
			Agent:                nodeAgentWantFunc(true),
		},
		{
			Name: "KAI Scheduler enabled with GPU monitoring and node Agent too old",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerAnnotation("true")).
				WithGPUMonitoringEnabled(true).
				WithClusterAgentImage(clusterAgentImage).
				WithNodeAgentImage("gcr.io/datadoghq/agent:7.85.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true),
			Agent:                nodeAgentWantFunc(false),
		},
		{
			Name: "KAI Scheduler Cluster Agent events with Cluster Agent 7.87.0",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerEventsAnnotations(`{"clusterAgentEvents":true}`)).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true, DDClusterAgentKAISchedulerEventsEnabled),
		},
		{
			Name: "KAI Scheduler Cluster Agent events with prerelease Cluster Agent",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerEventsAnnotations(`{"clusterAgentEvents":true}`)).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0-rc.1").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true, DDClusterAgentKAISchedulerEventsEnabled),
		},
		{
			Name: "KAI Scheduler Cluster Agent events with Cluster Agent 7.86.0 does not enable events",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerEventsAnnotations(`{"clusterAgentEvents":true}`)).
				WithClusterAgentImage(clusterAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true),
		},
		{
			Name: "KAI Scheduler Cluster Agent events with unparsable Cluster Agent tag does not enable events",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerEventsAnnotations(`{"clusterAgentEvents":true}`)).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:my-custom-build").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true),
		},
		{
			Name: "KAI Scheduler Cluster Agent events set to false",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerEventsAnnotations(`{"clusterAgentEvents":false}`)).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertClusterRole(true),
			ClusterAgent:         clusterAgentWantFunc(true),
		},
		{
			Name: "KAI Scheduler rejects invalid configuration annotation",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(kaiSchedulerEventsAnnotations(`{"clusterAgentEvent":true}`)).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0").
				Build(),
			WantConfigure: false,
		},
		{
			Name: "KAI Scheduler with GPU topology",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations("")).
				WithClusterAgentImage(gpuTopologyClusterAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(true),
			ClusterAgent:         clusterAgentWantFunc(true, featureutils.DDGPUTopologyEnabled),
		},
		{
			Name: "KAI Scheduler with GPU topology configuration",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations(`{"assumedTolerations":[{"key":"dedicated","operator":"Equal","value":"gpu","effect":"NoSchedule"}],"kai":{"nodePoolLabel":"example.com/pool"}}`)).
				WithClusterAgentImage(gpuTopologyClusterAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(true),
			ClusterAgent: clusterAgentEnvWantFunc([]*corev1.EnvVar{
				{Name: DDClusterAgentKAISchedulerEnabled, Value: "true"},
				{Name: featureutils.DDGPUTopologyEnabled, Value: "true"},
				{Name: featureutils.DDGPUTopologyAssumedTolerations, Value: `[{"key":"dedicated","operator":"Equal","value":"gpu","effect":"NoSchedule"}]`},
				{Name: featureutils.DDGPUTopologyKAINodePoolLabel, Value: "example.com/pool"},
			}),
		},
		{
			Name: "KAI Scheduler with GPU topology and Cluster Agent too old",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations("")).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.87.0").
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(false),
			ClusterAgent:         clusterAgentWantFunc(true),
		},
		{
			Name: "KAI Scheduler with invalid GPU topology configuration keeps KAI Scheduler",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(gpuTopologyAnnotations(`{"kai":{"nodePoolLabel":"not a label"}}`)).
				WithClusterAgentImage(gpuTopologyClusterAgentImage).
				Build(),
			WantConfigure:        true,
			WantDependenciesFunc: assertGPUTopologyRBAC(false),
			ClusterAgent:         clusterAgentWantFunc(true),
		},
		{
			Name: "GPU topology without KAI Scheduler",
			DDA: testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
				WithAnnotations(map[string]string{featureutils.EnableGPUTopologyAnnotation: "true"}).
				WithClusterAgentImage(gpuTopologyClusterAgentImage).
				Build(),
			WantConfigure: false,
		},
	}

	tests.Run(t, buildKAISchedulerFeature)
}

const gpuTopologyClusterAgentImage = "gcr.io/datadoghq/cluster-agent:7.88.0"

// gpuTopologyAnnotations enables KAI Scheduler and the GPU topology, with the given GPU topology configuration if not empty.
func gpuTopologyAnnotations(config string) map[string]string {
	annotations := map[string]string{
		featureutils.EnableKAISchedulerAnnotation: "true",
		featureutils.EnableGPUTopologyAnnotation:  "true",
	}
	if config != "" {
		annotations[featureutils.GPUTopologyConfigAnnotation] = config
	}
	return annotations
}

// assertGPUTopologyRBAC checks whether the Cluster Agent role grants list/watch on the KAI Topologies.
func assertGPUTopologyRBAC(want bool) func(testing.TB, store.StoreClient) {
	return func(t testing.TB, s store.StoreClient) {
		obj, found := s.Get(kubernetes.ClusterRolesKind, "", dcaRBACName)
		require.True(t, found, "ClusterRole %s", dcaRBACName)
		rules := obj.(*rbacv1.ClusterRole).Rules
		assert.Contains(t, rules, kaiSchedulerClusterAgentRBACPolicyRules[0])
		for _, rule := range kaiSchedulerGPUTopologyClusterAgentRBACPolicyRules {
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

func kaiSchedulerAnnotation(value string) map[string]string {
	return map[string]string{featureutils.EnableKAISchedulerAnnotation: value}
}

func kaiSchedulerEventsAnnotations(config string) map[string]string {
	return map[string]string{
		featureutils.EnableKAISchedulerAnnotation: "true",
		featureutils.KAISchedulerConfigAnnotation: config,
	}
}

func assertClusterRole(want bool) func(testing.TB, store.StoreClient) {
	return func(t testing.TB, s store.StoreClient) {
		_, foundRole := s.Get(kubernetes.ClusterRolesKind, "", dcaRBACName)
		_, foundBinding := s.Get(kubernetes.ClusterRoleBindingKind, "", dcaRBACName)
		assert.Equal(t, want, foundRole, "ClusterRole %s", dcaRBACName)
		assert.Equal(t, want, foundBinding, "ClusterRoleBinding %s", dcaRBACName)
	}
}

func clusterAgentWantFunc(wantEnv bool, extraEnvNames ...string) *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)
			envVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.ClusterAgentContainerName]
			if !wantEnv {
				assert.Empty(t, envVars)
				return
			}
			want := []*corev1.EnvVar{{Name: DDClusterAgentKAISchedulerEnabled, Value: "true"}}
			for _, name := range extraEnvNames {
				want = append(want, &corev1.EnvVar{Name: name, Value: "true"})
			}
			assert.Equal(t, want, envVars)
		})
}

func nodeAgentWantFunc(wantEnv bool) *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)
			envVars := mgr.EnvVarMgr.EnvVarsByC[apicommon.CoreAgentContainerName]
			if !wantEnv {
				assert.Empty(t, envVars)
				return
			}
			assert.Equal(t, []*corev1.EnvVar{{Name: DDGPUKAISchedulerEnabled, Value: "true"}}, envVars)
		})
}

func Test_kaiSchedulerFeature_RateLimitedAdvisories(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	baseLogger := zapr.NewLogger(zap.New(core))
	limiter := loglimit.NewLimiter(10*time.Minute, 128)

	dda := testutils.NewInitializedDatadogAgentBuilder(resourcesNamespace, resourcesName).
		WithAnnotations(map[string]string{
			featureutils.EnableKAISchedulerAnnotation: "true",
		}).
		WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.70.0").
		Build()
	dda.Generation = 1

	reconcile := func() {
		opts := &feature.Options{
			Logger: loglimit.Attach(baseLogger, limiter, loglimit.ScopeFromObject(dda)),
		}
		buildKAISchedulerFeature(opts).Configure(dda, &dda.Spec, nil)
	}

	reconcile()
	reconcile()
	dda.Generation = 2
	reconcile()

	require.Equal(t, 3, logs.Len())
	assert.Equal(t, zapcore.InfoLevel, logs.All()[0].Level)
	assert.Contains(t, logs.All()[0].Message, "KAI Scheduler PodGroup collection needs a newer Cluster Agent")
	assert.Equal(t, zapcore.DebugLevel, logs.All()[1].Level)
	assert.Equal(t, zapcore.InfoLevel, logs.All()[2].Level)
}
