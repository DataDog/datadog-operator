// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2025-present Datadog, Inc.

package otelcollector

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/test"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/override"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"
)

const configWithK8sAttributes = `
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318
processors:
  k8s_attributes:
    filter:
      node_from_env_var: K8S_NODE_NAME
    extract:
      otel_annotations: true
  infraattributes:
    cardinality: 2
exporters:
  datadog:
    api:
      key: ${env:DD_API_KEY}
service:
  pipelines:
    traces:
      receivers: [otlp]
      processors: [k8s_attributes, infraattributes]
      exporters: [datadog]
`

func Test_configHasK8sAttributesProcessor(t *testing.T) {
	tests := []struct {
		name       string
		configData string
		want       bool
	}{
		{name: "k8s_attributes", configData: configWithK8sAttributes, want: true},
		{name: "k8s_attributes with a name", configData: "processors:\n  k8s_attributes/pods: {}\n", want: true},
		{name: "deprecated k8sattributes", configData: "processors:\n  k8sattributes: {}\n", want: true},
		{name: "deprecated k8sattributes with a name", configData: "processors:\n  k8sattributes/pods: {}\n", want: true},
		{name: "k8s_attributes in passthrough mode", configData: "processors:\n  k8s_attributes:\n    passthrough: true\n", want: false},
		{name: "k8s_attributes with passthrough false", configData: "processors:\n  k8s_attributes:\n    passthrough: false\n", want: true},
		{name: "k8s_attributes without settings", configData: "processors:\n  k8s_attributes:\n", want: true},
		{name: "other processors only", configData: "processors:\n  infraattributes: {}\n  batch: {}\n", want: false},
		{name: "k8s_attributes next to a processor with unusual settings", configData: "processors:\n  custom: [a, b]\n  k8s_attributes: {}\n", want: true},
		{name: "processor name only containing k8s_attributes", configData: "processors:\n  transform/k8s_attributes: {}\n", want: false},
		{name: "no processors", configData: "receivers:\n  otlp: {}\n", want: false},
		{name: "invalid YAML", configData: "processors: [", want: false},
		{name: "empty", configData: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, configHasK8sAttributesProcessor(tt.configData))
		})
	}
}

func Test_otelCollectorFeature_k8sAttributesRBAC(t *testing.T) {
	ddaWithConfigData := func(configData string) *v2alpha1.DatadogAgent {
		dda := testutils.NewDatadogAgentBuilder().
			WithOTelCollectorEnabled(true).
			WithOTelCollectorConfig().
			Build()
		dda.Spec.Features.OtelCollector.Conf.ConfigData = &configData
		return dda
	}

	tests := test.FeatureTestSuite{
		{
			Name:                 "k8s_attributes processor in configData grants its RBAC to the Agent service account",
			DDA:                  ddaWithConfigData(configWithK8sAttributes),
			WantConfigure:        true,
			WantDependenciesFunc: wantK8sAttributesRBAC(true),
		},
		{
			Name:                 "default configuration doesn't grant the k8s_attributes RBAC",
			DDA:                  testutils.NewDatadogAgentBuilder().WithOTelCollectorEnabled(true).WithOTelCollectorConfig().Build(),
			WantConfigure:        true,
			WantDependenciesFunc: wantK8sAttributesRBAC(false),
		},
		{
			Name:                 "user-provided ConfigMap doesn't grant the k8s_attributes RBAC",
			DDA:                  testutils.NewDatadogAgentBuilder().WithOTelCollectorEnabled(true).WithOTelCollectorConfigMap().Build(),
			WantConfigure:        true,
			WantDependenciesFunc: wantK8sAttributesRBAC(false),
		},
	}
	tests.Run(t, buildOtelCollectorFeature)
}

func wantK8sAttributesRBAC(want bool) func(testing.TB, store.StoreClient) {
	return func(t testing.TB, s store.StoreClient) {
		name := getK8sAttributesRBACResourceName(&metav1.ObjectMeta{})
		roleObj, foundRole := s.Get(kubernetes.ClusterRolesKind, "", name)
		bindingObj, foundBinding := s.Get(kubernetes.ClusterRoleBindingKind, "", name)
		assert.Equal(t, want, foundRole, "ClusterRole %s", name)
		assert.Equal(t, want, foundBinding, "ClusterRoleBinding %s", name)
		if !want {
			return
		}

		role := roleObj.(*rbacv1.ClusterRole)
		assert.Equal(t, k8sAttributesRBACPolicyRules, role.Rules)

		binding := bindingObj.(*rbacv1.ClusterRoleBinding)
		if assert.Len(t, binding.Subjects, 1) {
			assert.Equal(t, constants.GetAgentServiceAccount("", &v2alpha1.DatadogAgentSpec{}), binding.Subjects[0].Name)
		}
		assert.Equal(t, name, binding.RoleRef.Name)
	}
}

// Test_k8sAttributesRBAC_createRbacOverride checks that the k8s_attributes RBAC follows
// spec.override.nodeAgent.createRbac, as the other RBAC of the node Agent does: the dependency overrides, applied after
// the features, remove it when createRbac is false.
func Test_k8sAttributesRBAC_createRbacOverride(t *testing.T) {
	tests := []struct {
		name       string
		createRbac *bool
		wantRole   bool
	}{
		{name: "createRbac not set", createRbac: nil, wantRole: true},
		{name: "createRbac true", createRbac: ptr.To(true), wantRole: true},
		{name: "createRbac false", createRbac: ptr.To(false), wantRole: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				WithOTelCollectorConfig().
				Build()
			configData := configWithK8sAttributes
			dda.Spec.Features.OtelCollector.Conf.ConfigData = &configData
			dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {CreateRbac: tt.createRbac},
			}

			testScheme := runtime.NewScheme()
			testScheme.AddKnownTypes(v2alpha1.GroupVersion, &v2alpha1.DatadogAgent{})
			s := store.NewStore(dda, &store.StoreOptions{Scheme: testScheme})
			managers := feature.NewResourceManagers(s)

			f := buildOtelCollectorFeature(&feature.Options{Logger: logr.Discard()})
			f.Configure(dda, &dda.Spec, nil)
			assert.NoError(t, f.ManageDependencies(managers))
			assert.Empty(t, override.Dependencies(logr.Discard(), managers, dda.GetObjectMeta(), &dda.Spec))

			name := getK8sAttributesRBACResourceName(dda)
			_, foundRole := s.Get(kubernetes.ClusterRolesKind, "", name)
			_, foundBinding := s.Get(kubernetes.ClusterRoleBindingKind, "", name)
			assert.Equal(t, tt.wantRole, foundRole, "ClusterRole %s", name)
			assert.Equal(t, tt.wantRole, foundBinding, "ClusterRoleBinding %s", name)
		})
	}
}
