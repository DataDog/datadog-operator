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

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"
)

const (
	autoscalingTestNamespace = "datadog-ns"
	autoscalingRoleName      = "datadog-ns-datadog-orch-exp-dca-autoscaling"
	autoscalingConfigMapName = "datadog-orchestrator-explorer-autoscaling"
	userConfigMapName        = "user-orchestrator-config"
)

const wantAutoscalingInstanceConfig = `---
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
`

type autoscalingInstanceDDA struct {
	annotation          *string
	workloadAutoscaling bool
	runners             bool
	clusterAgentTag     string
	conf                *v2alpha1.CustomConfig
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
	dda := builder.Build()
	dda.Spec.Features.OrchestratorExplorer.Conf = opts.conf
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

		assert.Equal(t, wantAutoscalingInstanceConfig, data[autoscalingConfFileName])
		assert.Contains(t, data[orchestratorExplorerConfFileName], "cluster_check: true")

		assertAutoscalingInstanceRBAC(t, sc)
	}
}

func assertAutoscalingInstanceRBAC(t testing.TB, sc store.StoreClient) {
	t.Helper()
	role, found := sc.Get(kubernetes.RolesKind, autoscalingTestNamespace, autoscalingRoleName)
	require.True(t, found, "missing Role %s", autoscalingRoleName)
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

func wantUserConfigMapUntouched(wantInstance bool) func(testing.TB, store.StoreClient) {
	return func(t testing.TB, sc store.StoreClient) {
		_, found := sc.Get(kubernetes.ConfigMapKind, autoscalingTestNamespace, userConfigMapName)
		assert.False(t, found, "the user's ConfigMap must not be managed by the Operator")

		obj, found := sc.Get(kubernetes.ConfigMapKind, autoscalingTestNamespace, autoscalingConfigMapName)
		require.Equal(t, wantInstance, found)
		if !wantInstance {
			_, hasRole := sc.Get(kubernetes.RolesKind, autoscalingTestNamespace, autoscalingRoleName)
			assert.False(t, hasRole, "unexpected Role %s", autoscalingRoleName)
			return
		}
		assert.Equal(t, map[string]string{autoscalingConfFileName: wantAutoscalingInstanceConfig}, obj.(*corev1.ConfigMap).Data)
		assertAutoscalingInstanceRBAC(t, sc)
	}
}

func wantOrchestratorVolume(source corev1.VolumeSource) *test.ComponentTest {
	return test.NewDefaultComponentTest().WithWantFunc(func(t testing.TB, mgrInterface feature.PodTemplateManagers) {
		mgr := mgrInterface.(*fake.PodTemplateManagers)
		assert.Equal(t, []*corev1.Volume{{Name: orchestratorExplorerVolumeName, VolumeSource: source}}, mgr.VolumeMgr.Volumes)
		assert.Equal(t, []*corev1.VolumeMount{{
			Name:      orchestratorExplorerVolumeName,
			MountPath: "/etc/datadog-agent/conf.d/orchestrator.d",
			ReadOnly:  true,
		}}, mgr.VolumeMountMgr.VolumeMountsByC[apicommon.ClusterAgentContainerName])
	})
}

func configMapSource(name string) corev1.VolumeSource {
	return corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
		LocalObjectReference: corev1.LocalObjectReference{Name: name},
	}}
}

func projectedSource(userItems []corev1.KeyToPath) corev1.VolumeSource {
	return corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
		{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: autoscalingConfigMapName}}},
		{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: userConfigMapName}, Items: userItems}},
	}}}
}

func Test_orchestratorExplorerFeature_autoscalingInstance(t *testing.T) {
	customConf := "cluster_check: true\ninit_config:\ninstances:\n  - {}\n"
	emptyConf := ""
	enabled, disabled := "true", "false"
	items := []corev1.KeyToPath{{Key: "pods", Path: "pods.yaml"}}
	configMapConf := &v2alpha1.CustomConfig{ConfigMap: &v2alpha1.ConfigMapConfig{Name: userConfigMapName}}
	configMapConfWithItems := &v2alpha1.CustomConfig{ConfigMap: &v2alpha1.ConfigMapConfig{Name: userConfigMapName, Items: items}}
	coreActivated := &feature.Options{ActivatedClusterChecksRunnerGroups: []string{componentccr.CoreGroupName}}
	tests := test.FeatureTestSuite{
		{
			Name:                 "experimental annotation not set",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "experimental annotation false",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &disabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "check on the core runners with workload autoscaling",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(true),
		},
		{
			Name:                 "check on the Cluster Agent",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, clusterAgentTag: "7.88.0"}),
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "workload autoscaling off",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, runners: true, clusterAgentTag: "7.88.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "Cluster Agent without namespaced orchestrator check",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.87.0"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
		},
		{
			Name:                 "Cluster Agent release candidate with namespaced orchestrator check",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0-rc.1"}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(true),
		},
		{
			Name:           "configData",
			DDA:            newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0", conf: &v2alpha1.CustomConfig{ConfigData: &customConf}}),
			FeatureOptions: coreActivated,
			WantConfigure:  true,
			WantDependenciesFunc: func(t testing.TB, sc store.StoreClient) {
				wantAutoscalingInstance(true)(t, sc)
				obj, _ := sc.Get(kubernetes.ConfigMapKind, autoscalingTestNamespace, "datadog-orchestrator-explorer-config")
				assert.Equal(t, customConf, obj.(*corev1.ConfigMap).Data[orchestratorExplorerConfFileName])
			},
			ClusterAgent: wantOrchestratorVolume(configMapSource("datadog-orchestrator-explorer-config")),
		},
		{
			Name:           "empty configData",
			DDA:            newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0", conf: &v2alpha1.CustomConfig{ConfigData: &emptyConf}}),
			FeatureOptions: coreActivated,
			WantConfigure:  true,
			WantDependenciesFunc: func(t testing.TB, sc store.StoreClient) {
				_, found := sc.Get(kubernetes.ConfigMapKind, autoscalingTestNamespace, "datadog-orchestrator-explorer-config")
				assert.False(t, found)
			},
		},
		{
			Name:                 "configMap",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0", conf: configMapConf}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantUserConfigMapUntouched(true),
			ClusterAgent:         wantOrchestratorVolume(projectedSource(nil)),
		},
		{
			Name:                 "configMap with items",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{annotation: &enabled, workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0", conf: configMapConfWithItems}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantUserConfigMapUntouched(true),
			ClusterAgent:         wantOrchestratorVolume(projectedSource(items)),
		},
		{
			Name:                 "configData without the annotation",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0", conf: &v2alpha1.CustomConfig{ConfigData: &customConf}}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantAutoscalingInstance(false),
			ClusterAgent:         wantOrchestratorVolume(configMapSource("datadog-orchestrator-explorer-config")),
		},
		{
			Name:                 "configMap without the annotation",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0", conf: configMapConf}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantUserConfigMapUntouched(false),
			ClusterAgent:         wantOrchestratorVolume(configMapSource(userConfigMapName)),
		},
		{
			Name:                 "configMap with items without the annotation",
			DDA:                  newAutoscalingInstanceDDA(autoscalingInstanceDDA{workloadAutoscaling: true, runners: true, clusterAgentTag: "7.88.0", conf: configMapConfWithItems}),
			FeatureOptions:       coreActivated,
			WantConfigure:        true,
			WantDependenciesFunc: wantUserConfigMapUntouched(false),
			ClusterAgent: wantOrchestratorVolume(corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: userConfigMapName},
				Items:                items,
			}}),
		},
	}

	tests.Run(t, buildOrchestratorExplorerFeature)
}
