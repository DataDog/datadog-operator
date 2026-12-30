// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package test

import (
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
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
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	agenttestutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/testutils"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/loglimit"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"

	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/kaischeduler"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/kueue"
)

// gpuTopologyDDA enables Kueue, KAI Scheduler and the GPU topology with the given GPU topology configuration.
func gpuTopologyDDA(config string) *v2alpha1.DatadogAgent {
	dda := testutils.NewInitializedDatadogAgentBuilder("bar", "foo").
		WithAnnotations(map[string]string{
			featureutils.EnableKueueAnnotation:        "true",
			featureutils.EnableKAISchedulerAnnotation: "true",
			featureutils.EnableGPUTopologyAnnotation:  "true",
			featureutils.GPUTopologyConfigAnnotation:  config,
		}).
		WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.88.0").
		BuildWithDefaults()
	dda.Generation = 1
	return dda
}

// schedulerFeatures returns the enabled Kueue and KAI Scheduler features.
func schedulerFeatures(t *testing.T, dda *v2alpha1.DatadogAgent, opts *feature.Options) []feature.Feature {
	_, enabled, _, unsupported := feature.BuildFeatures(dda, &dda.Spec, nil, opts)
	require.Empty(t, unsupported)
	var feats []feature.Feature
	for _, f := range enabled {
		if f.ID() == feature.KueueIDType || f.ID() == feature.KAISchedulerIDType {
			feats = append(feats, f)
		}
	}
	require.Len(t, feats, 2, "Kueue and KAI Scheduler features must both be enabled")
	return feats
}

// Both scheduler features read the same GPU topology annotations; the Cluster Agent must get each
// DD_GPU_SCHEDULERS_TOPOLOGY_* env var once, and each feature's ClusterRole grants the pods/nodes access it needs.
func TestGPUTopologyWithKueueAndKAIScheduler(t *testing.T) {
	dda := gpuTopologyDDA(`{"assumedTolerations":[{"key":"dedicated","operator":"Exists","effect":"NoSchedule"}],"kai":{"nodePoolLabel":"example.com/pool"},"maxDomainsPerLevel":100}`)
	feats := schedulerFeatures(t, dda, &feature.Options{Logger: testLogger()})

	s := store.NewStore(dda, &store.StoreOptions{Scheme: agenttestutils.TestScheme(), Logger: testLogger()})
	resourceManagers := feature.NewResourceManagers(s)
	podTemplate := &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: string(apicommon.ClusterAgentContainerName)}}}}
	podManagers := feature.NewPodTemplateManagers(podTemplate)
	for _, f := range feats {
		require.NoError(t, f.ManageDependencies(resourceManagers))
		require.NoError(t, f.ManageClusterAgent(podManagers))
	}

	gpuTopologyEnv := map[string]string{}
	for _, env := range podTemplate.Spec.Containers[0].Env {
		if strings.HasPrefix(env.Name, "DD_GPU_SCHEDULERS_TOPOLOGY_") {
			_, duplicate := gpuTopologyEnv[env.Name]
			assert.False(t, duplicate, "env var %s is set more than once", env.Name)
			gpuTopologyEnv[env.Name] = env.Value
		}
	}
	assert.Equal(t, map[string]string{
		featureutils.DDGPUTopologyEnabled:            "true",
		featureutils.DDGPUTopologyAssumedTolerations: `[{"key":"dedicated","operator":"Exists","effect":"NoSchedule"}]`,
		featureutils.DDGPUTopologyKAINodePoolLabel:   "example.com/pool",
		featureutils.DDGPUTopologyMaxDomainsPerLevel: "100",
	}, gpuTopologyEnv)

	podsAndNodes := rbacv1.PolicyRule{
		APIGroups: []string{""},
		Resources: []string{"nodes", "pods"},
		Verbs:     []string{"list", "watch"},
	}
	for _, name := range []string{"bar-foo-kueue-dca", "bar-foo-kai-scheduler-dca"} {
		obj, found := s.Get(kubernetes.ClusterRolesKind, "", name)
		require.True(t, found, "ClusterRole %s", name)
		rules := obj.(*rbacv1.ClusterRole).Rules
		count := 0
		for _, rule := range rules {
			if assert.ObjectsAreEqual(podsAndNodes, rule) {
				count++
			}
		}
		assert.Equal(t, 1, count, "ClusterRole %s must grant pods/nodes list/watch once: %v", name, rules)
	}
}

// An invalid GPU topology annotation is logged once per window, not once per feature and reconcile.
func TestGPUTopologyInvalidConfigLoggedOnce(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	baseLogger := zapr.NewLogger(zap.New(core))
	limiter := loglimit.NewLimiter(10*time.Minute, 128)
	dda := gpuTopologyDDA(`{"maxDomains":100}`)

	for range 3 {
		opts := &feature.Options{Logger: loglimit.Attach(baseLogger, limiter, loglimit.ScopeFromObject(dda))}
		schedulerFeatures(t, dda, opts)
	}

	errorLogs := logs.FilterMessageSnippet("invalid GPU topology configuration annotation")
	require.Equal(t, 6, errorLogs.Len(), "both features log on each of the 3 reconciles")
	assert.Equal(t, zapcore.ErrorLevel, errorLogs.All()[0].Level)
	for _, entry := range errorLogs.All()[1:] {
		assert.Equal(t, zapcore.DebugLevel, entry.Level)
	}
}

func testLogger() logr.Logger {
	return zapr.NewLogger(zap.NewNop())
}
