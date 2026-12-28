// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package clusterchecks

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/testutils"
)

func TestClusterChecksFeature(t *testing.T) {
	tests := test.FeatureTestSuite{
		{
			Name: "cluster checks empty, checksum set",
			DDA: &v2alpha1.DatadogAgent{
				Spec: v2alpha1.DatadogAgentSpec{
					Features: &v2alpha1.DatadogFeatures{
						ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{},
					},
				},
			},
			ClusterAgent:  test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasNonEmptyChecksumAnnotation),
			WantConfigure: false,
		},
		{
			Name: "cluster checks not enabled and runners not enabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(false).
				WithClusterChecksUseCLCEnabled(false).
				Build(),
			ClusterAgent:  test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasNonEmptyChecksumAnnotation),
			WantConfigure: false,
		},
		{
			Name: "cluster checks not enabled and runners enabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(false).
				WithClusterChecksUseCLCEnabled(true).
				Build(),
			ClusterAgent:  test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasNonEmptyChecksumAnnotation),
			WantConfigure: false,
		},
		{
			Name: "cluster checks enabled and runners not enabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(false).
				Build(),
			WantConfigure: true,
			ClusterAgent:  test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasExpectedEnvsAndChecksum),
			Agent:         testAgentHasExpectedEnvsWithNoRunners(apicommon.CoreAgentContainerName),
		},
		{
			Name: "cluster checks enabled and runners not enabled with single container strategy",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(false).
				WithSingleContainerStrategy(true).
				Build(),
			WantConfigure: true,
			ClusterAgent:  test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasExpectedEnvsAndChecksum),
			Agent:         testAgentHasExpectedEnvsWithNoRunners(apicommon.UnprivilegedSingleAgentContainerName),
		},
		{
			Name: "cluster checks enabled and runners enabled",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(true).
				Build(),
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasExpectedEnvsAndChecksum),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
			Agent:               testAgentHasExpectedEnvsWithRunners(apicommon.CoreAgentContainerName),
		},
		{
			Name: "cluster checks enabled and runners enabled with single container strategy",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(true).
				WithSingleContainerStrategy(true).
				Build(),
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasExpectedEnvsAndChecksum),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
			Agent:               testAgentHasExpectedEnvsWithRunners(apicommon.UnprivilegedSingleAgentContainerName),
		},
		{
			Name: "cluster checks enabled, runners enabled, and a dedicated runner group",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(true).
				WithClusterChecksRunnerGroups([]componentccr.Group{
					{Name: "ksm", Checks: []string{"kubernetes_state_core"}},
				}).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0").
				WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:7.86.0").
				Build(),
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentWithRunnerGroups(`[{"name":"ksm","checks":["kubernetes_state_core"]}]`)),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
			Agent:               testAgentHasExpectedEnvsWithRunners(apicommon.CoreAgentContainerName),
		},
		{
			Name: "mixed mode: knob on, runners off, node agents keep cluster checks",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(false).
				WithCoreChecksRunnerDefault().
				WithKSMEnabled(true).
				WithOrchestratorExplorerEnabled(true).
				WithHelmCheckEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0").
				WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:7.86.0").
				Build(),
			FeatureOptions:      &feature.Options{ActivatedClusterChecksRunnerGroups: []string{componentccr.CoreGroupName}},
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentWithRunnerGroups(`[{"name":"core","checks":["kubernetes_state_core","orchestrator","helm"]}]`)),
			Agent:               testAgentHasExpectedEnvsWithNoRunners(apicommon.CoreAgentContainerName),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
		},
		{
			Name: "mixed mode, core group not activated yet: the Cluster Agent doesn't learn about it",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(false).
				WithCoreChecksRunnerDefault().
				WithKSMEnabled(true).
				WithOrchestratorExplorerEnabled(true).
				WithHelmCheckEnabled(true).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0").
				WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:7.86.0").
				Build(),
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasExpectedEnvsAndChecksum),
			Agent:               testAgentHasExpectedEnvsWithNoRunners(apicommon.CoreAgentContainerName),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
		},
		{
			Name: "knob on and runners on: the Cluster Agent learns both groups",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(true).
				WithCoreChecksRunnerDefault().
				WithKSMEnabled(true).
				WithOrchestratorExplorerEnabled(true).
				WithHelmCheckEnabled(true).
				WithClusterChecksRunnerGroups([]componentccr.Group{
					{Name: "kafka", Checks: []string{"kafka_consumer"}},
				}).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0").
				WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:7.86.0").
				Build(),
			FeatureOptions:      &feature.Options{ActivatedClusterChecksRunnerGroups: []string{componentccr.CoreGroupName}},
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentWithRunnerGroups(`[{"name":"core","checks":["kubernetes_state_core","orchestrator","helm"]},{"name":"kafka","checks":["kafka_consumer"]}]`)),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
			Agent:               testAgentHasExpectedEnvsWithRunners(apicommon.CoreAgentContainerName),
		},
		{
			Name: "knob on and runners on, core group not activated yet: the Cluster Agent only learns the user group",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(true).
				WithCoreChecksRunnerDefault().
				WithKSMEnabled(true).
				WithOrchestratorExplorerEnabled(true).
				WithHelmCheckEnabled(true).
				WithClusterChecksRunnerGroups([]componentccr.Group{
					{Name: "kafka", Checks: []string{"kafka_consumer"}},
				}).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0").
				WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:7.86.0").
				Build(),
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentWithRunnerGroups(`[{"name":"kafka","checks":["kafka_consumer"]}]`)),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
			Agent:               testAgentHasExpectedEnvsWithRunners(apicommon.CoreAgentContainerName),
		},
		{
			Name: "runners off and knob off: user-declared groups are still materialized",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(false).
				WithClusterChecksRunnerGroups([]componentccr.Group{
					{Name: "ksm", Checks: []string{"kubernetes_state_core"}},
				}).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0").
				WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:7.86.0").
				Build(),
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentWithRunnerGroups(`[{"name":"ksm","checks":["kubernetes_state_core"]}]`)),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
			Agent:               testAgentHasExpectedEnvsWithNoRunners(apicommon.CoreAgentContainerName),
		},
		{
			Name: "runners off, overlapping groups: the check stays with the first group",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(false).
				WithClusterChecksRunnerGroups([]componentccr.Group{
					{Name: "a", Checks: []string{"kubernetes_state_core"}},
					{Name: "b", Checks: []string{"kubernetes_state_core"}},
				}).
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.86.0").
				WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:7.86.0").
				Build(),
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentWithRunnerGroups(`[{"name":"a","checks":["kubernetes_state_core"]}]`)),
			ClusterChecksRunner: testClusterChecksRunnerHasExpectedEnvs(),
			Agent:               testAgentHasExpectedEnvsWithNoRunners(apicommon.CoreAgentContainerName),
		},
		{
			Name: "runners off, knob on, Cluster Agent older than 7.86: groups are ignored",
			DDA: testutils.NewDatadogAgentBuilder().
				WithClusterChecksEnabled(true).
				WithClusterChecksUseCLCEnabled(false).
				WithCoreChecksRunnerDefault().
				WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:7.85.0").
				WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:7.86.0").
				Build(),
			WantConfigure:       true,
			ClusterAgent:        test.NewDefaultComponentTest().WithWantFunc(wantClusterAgentHasExpectedEnvsAndChecksum),
			ClusterChecksRunner: testClusterChecksRunnerHasNoEnvs(),
			Agent:               testAgentHasExpectedEnvsWithNoRunners(apicommon.CoreAgentContainerName),
		},
	}

	tests.Run(t, buildClusterChecksFeature)
}

func TestRunnerGroupsJSON(t *testing.T) {
	raw, err := runnerGroupsJSON(nil)
	require.NoError(t, err)
	assert.Empty(t, raw)
	raw, err = runnerGroupsJSON([]componentccr.Group{
		{Name: "b", Checks: []string{"y", "z"}},
		{Name: "a", Checks: []string{"x"}},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `[{"name":"b","checks":["y","z"]},{"name":"a","checks":["x"]}]`, raw)
}

func TestClusterAgentChecksumsDifferentForDifferentConfig(t *testing.T) {
	logf.SetLogger(zap.New(zap.UseDevMode(true)))
	logger := logf.Log.WithName("checksum unique")

	annotationKey := fmt.Sprintf(constants.MD5ChecksumAnnotationKey, feature.ClusterChecksIDType)
	feature := buildClusterChecksFeature(&feature.Options{
		Logger: logger,
	})

	podTemplateManager := fake.NewPodTemplateManagers(t, corev1.PodTemplateSpec{})
	md5Values := map[string]string{}

	datadogAgents := []*v2alpha1.DatadogAgent{
		{
			Spec: v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{},
				},
			},
		},
		testutils.NewDatadogAgentBuilder().
			WithClusterChecksEnabled(false).
			WithClusterChecksUseCLCEnabled(false).
			Build(),
		testutils.NewDatadogAgentBuilder().
			WithClusterChecksEnabled(false).
			WithClusterChecksUseCLCEnabled(true).
			Build(),
		testutils.NewDatadogAgentBuilder().
			WithClusterChecksEnabled(true).
			WithClusterChecksUseCLCEnabled(false).
			Build(),
		testutils.NewDatadogAgentBuilder().
			WithClusterChecksEnabled(true).
			WithClusterChecksUseCLCEnabled(true).
			Build(),
	}

	for _, datadogAgent := range datadogAgents {
		feature.Configure(datadogAgent, &datadogAgent.Spec, nil)
		feature.ManageClusterAgent(podTemplateManager)
		md5 := podTemplateManager.AnnotationMgr.Annotations[annotationKey]
		md5Values[md5] = ""
	}

	// First three cases, when cluster checks is disabled md5 is empty string
	assert.Len(t, md5Values, 3)
}

func wantClusterAgentHasExpectedEnvsAndChecksum(t testing.TB, mgrInterface feature.PodTemplateManagers) {
	wantClusterAgentHasExpectedEnvs(t, mgrInterface)
	wantClusterAgentHasNonEmptyChecksumAnnotation(t, mgrInterface)
}

func wantClusterAgentWithRunnerGroups(runnerGroups string) func(testing.TB, feature.PodTemplateManagers) {
	return func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		wantClusterAgentHasExpectedEnvs(t, mgrInterface, &corev1.EnvVar{Name: DDClusterChecksRunnerGroups, Value: runnerGroups})
		wantClusterAgentHasNonEmptyChecksumAnnotation(t, mgrInterface)
	}
}

func wantClusterAgentHasExpectedEnvs(t testing.TB, mgrInterface feature.PodTemplateManagers, extraEnvs ...*corev1.EnvVar) {
	mgr := mgrInterface.(*fake.PodTemplateManagers)

	clusterAgentEnvs := mgr.EnvVarMgr.EnvVarsByC[apicommon.ClusterAgentContainerName]
	expectedClusterAgentEnvs := make([]*corev1.EnvVar, 0, 3+len(extraEnvs))
	expectedClusterAgentEnvs = append(expectedClusterAgentEnvs,
		&corev1.EnvVar{
			Name:  DDClusterChecksEnabled,
			Value: "true",
		},
		&corev1.EnvVar{
			Name:  DDExtraConfigProviders,
			Value: kubeServicesAndEndpointsConfigProviders,
		},
		&corev1.EnvVar{
			Name:  DDExtraListeners,
			Value: kubeServicesAndEndpointsListeners,
		},
	)
	expectedClusterAgentEnvs = append(expectedClusterAgentEnvs, extraEnvs...)

	assert.True(
		t,
		apiutils.IsEqualStruct(clusterAgentEnvs, expectedClusterAgentEnvs),
		"Cluster Agent ENVs \ndiff = %s", cmp.Diff(clusterAgentEnvs, expectedClusterAgentEnvs),
	)
}

func wantClusterAgentHasNonEmptyChecksumAnnotation(t testing.TB, mgrInterface feature.PodTemplateManagers) {
	mgr := mgrInterface.(*fake.PodTemplateManagers)
	annotationKey := fmt.Sprintf(constants.MD5ChecksumAnnotationKey, feature.ClusterChecksIDType)
	annotations := mgr.AnnotationMgr.Annotations
	assert.NotEmpty(t, annotations[annotationKey])
}

func testClusterChecksRunnerHasExpectedEnvs() *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)

			clusterRunnerEnvs := mgr.EnvVarMgr.EnvVarsByC[apicommon.ClusterChecksRunnersContainerName]
			expectedClusterRunnerEnvs := []*corev1.EnvVar{
				{
					Name:  DDClusterChecksEnabled,
					Value: "true",
				},
				{
					Name:  DDExtraConfigProviders,
					Value: clusterChecksConfigProvider,
				},
			}

			assert.True(
				t,
				apiutils.IsEqualStruct(clusterRunnerEnvs, expectedClusterRunnerEnvs),
				"Cluster Runner ENVs \ndiff = %s", cmp.Diff(clusterRunnerEnvs, expectedClusterRunnerEnvs),
			)
		},
	)
}

func testClusterChecksRunnerHasNoEnvs() *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)

			clusterRunnerEnvs := mgr.EnvVarMgr.EnvVarsByC[apicommon.ClusterChecksRunnersContainerName]
			assert.Empty(
				t,
				clusterRunnerEnvs,
				"Cluster Runner ENVs should be empty, got diff = %s", cmp.Diff(clusterRunnerEnvs, []*corev1.EnvVar{}),
			)
		},
	)
}

func testAgentHasExpectedEnvsWithRunners(agentContainerName apicommon.AgentContainerName) *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)

			agentEnvs := mgr.EnvVarMgr.EnvVarsByC[agentContainerName]
			expectedAgentEnvs := []*corev1.EnvVar{
				{
					Name:  DDExtraConfigProviders,
					Value: endpointsChecksConfigProvider,
				},
			}

			assert.True(
				t,
				apiutils.IsEqualStruct(agentEnvs, expectedAgentEnvs),
				"Cluster Runner ENVs \ndiff = %s", cmp.Diff(agentEnvs, expectedAgentEnvs),
			)
		},
	)
}

func testAgentHasExpectedEnvsWithNoRunners(agentContainerName apicommon.AgentContainerName) *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(
		func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
			mgr := mgrInterface.(*fake.PodTemplateManagers)

			agentEnvs := mgr.EnvVarMgr.EnvVarsByC[agentContainerName]
			expectedAgentEnvs := []*corev1.EnvVar{
				{
					Name:  DDExtraConfigProviders,
					Value: clusterAndEndpointsConfigProviders,
				},
			}

			assert.True(
				t,
				apiutils.IsEqualStruct(agentEnvs, expectedAgentEnvs),
				"Cluster Runner ENVs \ndiff = %s", cmp.Diff(agentEnvs, expectedAgentEnvs),
			)
		},
	)
}
