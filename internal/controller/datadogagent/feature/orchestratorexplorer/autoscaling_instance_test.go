// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package orchestratorexplorer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"
)

const (
	autoscalingTestNamespace = "datadog-ns"
	autoscalingRoleName      = "datadog-ns-datadog-orch-exp-dca-autoscaling"
)

type autoscalingInstanceDDA struct {
	annotation          *string
	workloadAutoscaling bool
	runners             bool
	clusterAgentTag     string
	customConfigData    *string
}

func newAutoscalingInstanceDDA(opts autoscalingInstanceDDA) *v2alpha1.DatadogAgent {
	builder := testutils.NewDatadogAgentBuilder().
		WithName("datadog").
		WithOrchestratorExplorerEnabled(true).
		WithWorkloadAutoscalerEnabled(opts.workloadAutoscaling).
		WithClusterAgentImage("gcr.io/datadoghq/cluster-agent:" + opts.clusterAgentTag).
		WithClusterChecksRunnerImage("gcr.io/datadoghq/agent:" + opts.clusterAgentTag)
	if opts.runners {
		builder = builder.WithClusterChecksEnabled(true).WithClusterChecksUseCLCEnabled(false).WithCoreChecksRunnerDefault()
	}
	if opts.customConfigData != nil {
		builder = builder.WithOrchestratorExplorerCustomConfigData(*opts.customConfigData)
	}
	dda := builder.Build()
	dda.Namespace = autoscalingTestNamespace
	if opts.annotation != nil {
		if dda.Annotations == nil {
			dda.Annotations = map[string]string{}
		}
		dda.Annotations[v2alpha1.AnnotationExperimentalClusterAgentAutoscalingInstance] = *opts.annotation
	}
	return dda
}

func wantAutoscalingInstance(want bool) func(testing.TB, store.StoreClient) {
	return func(t testing.TB, sc store.StoreClient) {
		obj, found := sc.Get(kubernetes.ConfigMapKind, autoscalingTestNamespace, "datadog-orchestrator-explorer-config")
		require.True(t, found)
		data := obj.(*corev1.ConfigMap).Data
		_, hasFile := data[autoscalingConfFileName]
		_, hasRole := sc.Get(kubernetes.RolesKind, autoscalingTestNamespace, autoscalingRoleName)
		if !want {
			assert.False(t, hasFile, "unexpected %s", autoscalingConfFileName)
			assert.False(t, hasRole, "unexpected Role %s", autoscalingRoleName)
			return
		}

		assert.Equal(t, `---
ad_identifiers:
  - _kube_orchestrator
init_config:

instances:
  - namespace: datadog-ns
    collectors:
      - deployments
      - replicasets
    crd_collectors:
      - datadoghq.com/v1alpha2/datadogpodautoscalers
`, data[autoscalingConfFileName])
		assert.Contains(t, data[orchestratorExplorerConfFileName], "cluster_check: true")

		require.True(t, hasRole, "missing Role %s", autoscalingRoleName)
		role, _ := sc.Get(kubernetes.RolesKind, autoscalingTestNamespace, autoscalingRoleName)
		assert.ElementsMatch(t, []rbacv1.PolicyRule{
			{
				APIGroups: []string{"apps"},
				Resources: []string{"deployments", "replicasets"},
				Verbs:     []string{"list", "watch"},
			},
			{
				APIGroups: []string{"datadoghq.com"},
				Resources: []string{"datadogpodautoscalers"},
				Verbs:     []string{"list", "watch"},
			},
		}, role.(*rbacv1.Role).Rules)

		binding, found := sc.Get(kubernetes.RoleBindingKind, autoscalingTestNamespace, autoscalingRoleName)
		require.True(t, found, "missing RoleBinding %s", autoscalingRoleName)
		subjects := binding.(*rbacv1.RoleBinding).Subjects
		require.Len(t, subjects, 1)
		assert.Equal(t, "datadog-cluster-agent", subjects[0].Name)
		assert.Equal(t, autoscalingTestNamespace, subjects[0].Namespace)
	}
}

func Test_orchestratorExplorerFeature_autoscalingInstance(t *testing.T) {
	customConf := "cluster_check: true\ninit_config:\ninstances:\n  - {}\n"
	enabled, disabled := "true", "false"
	coreActivated := &feature.Options{ActivatedClusterChecksRunnerGroups: []string{componentccr.CoreGroupName}}
	tests := test.FeatureTestSuite{
		{
			Name:                 "experimental annotation not set",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{workloadAutoscaling: true, runners: true, clusterAgentTag: "7.87.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "experimental annotation false",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &disabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.87.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "check on the core runners with workload autoscaling",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.87.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(true),
		},
		{
			Name:                 "check on the Cluster Agent",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, clusterAgentTag: "7.87.0"}),
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "workload autoscaling off",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, runners: true, clusterAgentTag: "7.87.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "Cluster Agent without namespaced orchestrator check",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.86.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "user-provided orchestrator config",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.87.0", customConfigData: &customConf}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
	}

	tests.Run(t, buildOrchestratorExplorerFeature)
}
