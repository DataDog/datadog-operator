package datadogagent

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/controller/openapi/builder"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/structured-merge-diff/v6/typed"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/pkg/agentprofile"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/comparison"
)

func Test_ssaMergeCRD(t *testing.T) {
	sch := k8sruntime.NewScheme()
	_ = scheme.AddToScheme(sch)
	_ = v1alpha1.AddToScheme(sch)
	_ = v2alpha1.AddToScheme(sch)
	_ = corev1.AddToScheme(sch)
	_ = apiextensionsv1.AddToScheme(sch)
	ctx := context.Background()

	testCases := []struct {
		name    string
		ddai    v1alpha1.DatadogAgentInternal
		profile v1alpha1.DatadogAgentInternal
		want    v1alpha1.DatadogAgentInternal
	}{
		{
			name: "merge new env var",
			ddai: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
					ManagedFields: []metav1.ManagedFieldsEntry{
						{
							Manager:    "datadog-operator",
							Operation:  metav1.ManagedFieldsOperationApply,
							FieldsType: "FieldsV1",
							APIVersion: "datadoghq.com/v1alpha1",
						},
					},
				},
				TypeMeta: metav1.TypeMeta{
					APIVersion: "datadoghq.com/v1alpha1",
					Kind:       "DatadogAgentInternal",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Features: &v2alpha1.DatadogFeatures{
						APM: &v2alpha1.APMFeatureConfig{
							Enabled: new(true),
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{
								{
									Name:  "EXISTING",
									Value: "value",
								},
							},
						},
					},
				},
			},
			profile: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				TypeMeta: metav1.TypeMeta{
					APIVersion: "datadoghq.com/v1alpha1",
					Kind:       "DatadogAgentInternal",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{
								{
									Name:  "NEW",
									Value: "newvalue",
								},
							},
						},
					},
				},
			},
			want: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Features: &v2alpha1.DatadogFeatures{
						APM: &v2alpha1.APMFeatureConfig{
							Enabled: new(true),
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{
								{
									Name:  "EXISTING",
									Value: "value",
								},
								{
									Name:  "NEW",
									Value: "newvalue",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "override existing env var",
			ddai: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				TypeMeta: metav1.TypeMeta{
					APIVersion: "datadoghq.com/v1alpha1",
					Kind:       "DatadogAgentInternal",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Features: &v2alpha1.DatadogFeatures{
						APM: &v2alpha1.APMFeatureConfig{
							Enabled: new(true),
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{
								{
									Name:  "EXISTING",
									Value: "value",
								},
							},
						},
					},
				},
			},
			profile: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				TypeMeta: metav1.TypeMeta{
					APIVersion: "datadoghq.com/v1alpha1",
					Kind:       "DatadogAgentInternal",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{
								{
									Name:  "EXISTING",
									Value: "newvalue",
								},
							},
						},
					},
				},
			},
			want: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Features: &v2alpha1.DatadogFeatures{
						APM: &v2alpha1.APMFeatureConfig{
							Enabled: new(true),
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{
								{
									Name:  "EXISTING",
									Value: "newvalue",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "profile node agent tolerations land on the merged DDAI",
			ddai: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				TypeMeta: metav1.TypeMeta{
					APIVersion: "datadoghq.com/v1alpha1",
					Kind:       "DatadogAgentInternal",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{
								{
									Name:  "EXISTING",
									Value: "value",
								},
							},
						},
					},
				},
			},
			profile: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				TypeMeta: metav1.TypeMeta{
					APIVersion: "datadoghq.com/v1alpha1",
					Kind:       "DatadogAgentInternal",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Tolerations: []corev1.Toleration{
								{
									Key:      "nvidia.com/gpu",
									Operator: corev1.TolerationOpEqual,
									Value:    "true",
									Effect:   corev1.TaintEffectNoSchedule,
								},
							},
						},
					},
				},
			},
			want: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Env: []corev1.EnvVar{
								{
									Name:  "EXISTING",
									Value: "value",
								},
							},
							Tolerations: []corev1.Toleration{
								{
									Key:      "nvidia.com/gpu",
									Operator: corev1.TolerationOpEqual,
									Value:    "true",
									Effect:   corev1.TaintEffectNoSchedule,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "profile tolerations replace the base node agent tolerations",
			ddai: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				TypeMeta: metav1.TypeMeta{
					APIVersion: "datadoghq.com/v1alpha1",
					Kind:       "DatadogAgentInternal",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Tolerations: []corev1.Toleration{
								{
									Operator: corev1.TolerationOpExists,
									Effect:   corev1.TaintEffectNoSchedule,
								},
							},
						},
					},
				},
			},
			profile: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				TypeMeta: metav1.TypeMeta{
					APIVersion: "datadoghq.com/v1alpha1",
					Kind:       "DatadogAgentInternal",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Tolerations: []corev1.Toleration{
								{
									Key:      "nvidia.com/gpu",
									Operator: corev1.TolerationOpEqual,
									Value:    "true",
									Effect:   corev1.TaintEffectNoSchedule,
								},
							},
						},
					},
				},
			},
			want: v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Tolerations: []corev1.Toleration{
								{
									Key:      "nvidia.com/gpu",
									Operator: corev1.TolerationOpEqual,
									Value:    "true",
									Effect:   corev1.TaintEffectNoSchedule,
								},
							},
						},
					},
				},
			},
		},
	}

	for _, tt := range testCases {
		// Load CRD from config folder
		crd, err := getDDAICRDFromConfig(sch)
		require.NoError(t, err)

		fakeClient := fake.NewClientBuilder().WithScheme(sch).WithObjects(&tt.ddai, crd).Build()
		eventBroadcaster := record.NewBroadcaster()
		recorder := eventBroadcaster.NewRecorder(sch, corev1.EventSource{Component: "Test_ssaMergeCRD"})
		crdMerger, err := newCRDMerger(context.Background(), fakeClient, sch, v1alpha1.GroupVersion.WithKind("DatadogAgentInternal"))
		require.NoError(t, err)

		t.Run(tt.name, func(t *testing.T) {
			r := &Reconciler{
				client:    fakeClient,
				scheme:    sch,
				recorder:  recorder,
				crdMerger: crdMerger,
			}

			crd := &apiextensionsv1.CustomResourceDefinition{}
			err := r.client.Get(ctx,
				types.NamespacedName{
					Name: "datadogagentinternals.datadoghq.com",
				},
				crd)
			require.NoError(t, err)

			ddai, err := r.ssaMergeCRD(context.Background(), &tt.ddai, &tt.profile)
			require.NoError(t, err)
			obj, ok := ddai.(*v1alpha1.DatadogAgentInternal)
			assert.True(t, ok)
			assert.Equal(t, tt.want.Spec, obj.Spec)
		})
	}
}

func Test_ssaMergeCRD_OutdatedCRD_IgnoresUnknownFields(t *testing.T) {
	sch := k8sruntime.NewScheme()
	_ = scheme.AddToScheme(sch)
	_ = v1alpha1.AddToScheme(sch)
	_ = v2alpha1.AddToScheme(sch)
	_ = corev1.AddToScheme(sch)
	_ = apiextensionsv1.AddToScheme(sch)

	// Load CRD from config folder, then simulate an older CRD that doesn't have
	// .spec.features.cws.enforcement in its schema.
	crd, err := getDDAICRDFromConfig(sch)
	require.NoError(t, err)
	removeCwsEnforcementFromDDAISchema(t, crd)

	ddai := v1alpha1.DatadogAgentInternal{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foo",
			Namespace: "bar",
			ManagedFields: []metav1.ManagedFieldsEntry{
				{
					Manager:    "datadog-operator",
					Operation:  metav1.ManagedFieldsOperationApply,
					FieldsType: "FieldsV1",
					APIVersion: "datadoghq.com/v1alpha1",
				},
			},
		},
		TypeMeta: metav1.TypeMeta{
			APIVersion: "datadoghq.com/v1alpha1",
			Kind:       "DatadogAgentInternal",
		},
		Spec: v2alpha1.DatadogAgentSpec{
			Features: &v2alpha1.DatadogFeatures{
				CWS: &v2alpha1.CWSFeatureConfig{
					Enabled: new(true),
					Enforcement: &v2alpha1.CWSEnforcementConfig{
						Enabled: new(true),
					},
				},
			},
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {
					Env: []corev1.EnvVar{
						{Name: "EXISTING", Value: "value"},
					},
				},
			},
		},
	}

	profile := v1alpha1.DatadogAgentInternal{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foo",
			Namespace: "bar",
		},
		TypeMeta: metav1.TypeMeta{
			APIVersion: "datadoghq.com/v1alpha1",
			Kind:       "DatadogAgentInternal",
		},
		Spec: v2alpha1.DatadogAgentSpec{
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {
					Env: []corev1.EnvVar{
						{Name: "NEW", Value: "newvalue"},
					},
				},
			},
		},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(sch).WithObjects(&ddai, crd).Build()
	eventBroadcaster := record.NewBroadcaster()
	recorder := eventBroadcaster.NewRecorder(sch, corev1.EventSource{Component: "Test_ssaMergeCRD_OutdatedCRD_IgnoresUnknownFields"})
	crdMerger, err := newCRDMerger(context.Background(), fakeClient, sch, v1alpha1.GroupVersion.WithKind("DatadogAgentInternal"))
	require.NoError(t, err)

	r := &Reconciler{
		client:    fakeClient,
		scheme:    sch,
		recorder:  recorder,
		crdMerger: crdMerger,
	}

	ctx, checkLogs := tracedLogContext(t)
	merged, err := r.ssaMergeCRD(ctx, &ddai, &profile)
	checkLogs()
	require.NoError(t, err)
	obj, ok := merged.(*v1alpha1.DatadogAgentInternal)
	assert.True(t, ok)

	// Ensure we still merged other fields.
	assert.Equal(t, []corev1.EnvVar{
		{Name: "EXISTING", Value: "value"},
		{Name: "NEW", Value: "newvalue"},
	}, obj.Spec.Override[v2alpha1.NodeAgentComponentName].Env)

	// Because the CRD schema doesn't declare cws.enforcement, the merge should not fail;
	// the unknown field is stripped from the merge inputs.
	if obj.Spec.Features != nil && obj.Spec.Features.CWS != nil {
		assert.Nil(t, obj.Spec.Features.CWS.Enforcement)
	}
}

func removeCwsEnforcementFromDDAISchema(t *testing.T, crd *apiextensionsv1.CustomResourceDefinition) {
	t.Helper()
	found := false
	for i := range crd.Spec.Versions {
		v := &crd.Spec.Versions[i]
		if v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
			continue
		}

		s := v.Schema.OpenAPIV3Schema
		spec, ok := s.Properties["spec"]
		if !ok {
			continue
		}
		features, ok := spec.Properties["features"]
		if !ok {
			continue
		}
		cws, ok := features.Properties["cws"]
		if !ok {
			continue
		}
		if _, ok := cws.Properties["enforcement"]; ok {
			delete(cws.Properties, "enforcement")
			features.Properties["cws"] = cws
			spec.Properties["features"] = features
			s.Properties["spec"] = spec
			v.Schema.OpenAPIV3Schema = s
			found = true
		}
	}
	assert.True(t, found, "expected to find and delete cws.enforcement schema")
}

func Test_extractMissingSchemaPaths(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want []string
	}{
		{
			name: "nil error",
			err:  nil,
			want: nil,
		},
		{
			name: "no match",
			err:  errors.New("some other error"),
			want: nil,
		},
		{
			name: "single match",
			err:  errors.New(".spec.features.cws.enforcement: field not declared in schema"),
			want: []string{".spec.features.cws.enforcement"},
		},
		{
			name: "multiple matches with duplicates preserves first-seen order",
			err: errors.New(
				".spec.features.cws.enforcement: field not declared in schema; " +
					".spec.features.foo_bar-1: field not declared in schema; " +
					".spec.features.cws.enforcement: field not declared in schema",
			),
			want: []string{".spec.features.cws.enforcement", ".spec.features.foo_bar-1"},
		},
		{
			name: "does not match single-segment path",
			err:  errors.New(".spec: field not declared in schema"),
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractMissingSchemaPaths(tt.err)
			assert.Equal(t, tt.want, got)
		})
	}
}

type badRuntimeObject struct {
	metav1.TypeMeta `json:",inline"`
	Bad             func()
}

func (b *badRuntimeObject) DeepCopyObject() k8sruntime.Object {
	return &badRuntimeObject{TypeMeta: b.TypeMeta}
}

func Test_stripDottedFieldPath(t *testing.T) {
	t.Run("nil object", func(t *testing.T) {
		assert.NoError(t, stripDottedFieldPath(nil, ".spec.features.cws.enforcement"))
	})

	t.Run("empty path is no-op", func(t *testing.T) {
		o := &v1alpha1.DatadogAgentInternal{}
		assert.NoError(t, stripDottedFieldPath(o, ""))
	})

	t.Run("invalid path without leading dot", func(t *testing.T) {
		o := &v1alpha1.DatadogAgentInternal{}
		assert.Error(t, stripDottedFieldPath(o, "spec.features.cws.enforcement"))
	})

	t.Run("invalid path with empty segment", func(t *testing.T) {
		o := &v1alpha1.DatadogAgentInternal{}
		assert.Error(t, stripDottedFieldPath(o, ".spec..features"))
	})

	t.Run("conversion error bubbles up", func(t *testing.T) {
		o := &badRuntimeObject{Bad: func() {}}
		assert.Error(t, stripDottedFieldPath(o, ".spec.features.cws.enforcement"))
	})

	t.Run("removes only the targeted nested field", func(t *testing.T) {
		ddai := &v1alpha1.DatadogAgentInternal{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "datadoghq.com/v1alpha1",
				Kind:       "DatadogAgentInternal",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      "foo",
				Namespace: "bar",
			},
			Spec: v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(true),
						Network: &v2alpha1.CWSNetworkConfig{
							Enabled: new(true),
						},
						Enforcement: &v2alpha1.CWSEnforcementConfig{
							Enabled: new(true),
						},
					},
				},
			},
		}

		err := stripDottedFieldPath(ddai, ".spec.features.cws.enforcement")
		require.NoError(t, err)
		assert.NotNil(t, ddai.Spec.Features)
		assert.NotNil(t, ddai.Spec.Features.CWS)
		assert.NotNil(t, ddai.Spec.Features.CWS.Network, "sibling fields should remain")
		assert.Nil(t, ddai.Spec.Features.CWS.Enforcement, "targeted field should be removed")
	})

	t.Run("removing non-existent field is a no-op", func(t *testing.T) {
		ddai := &v1alpha1.DatadogAgentInternal{
			Spec: v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(true),
					},
				},
			},
		}

		require.NoError(t, stripDottedFieldPath(ddai, ".spec.features.cws.doesNotExist"))
		assert.NotNil(t, ddai.Spec.Features)
		assert.NotNil(t, ddai.Spec.Features.CWS)
		assert.True(t, apiutils.BoolValue(ddai.Spec.Features.CWS.Enabled))
	})
}

func Test_objectIdentityKV(t *testing.T) {
	t.Run("nil object", func(t *testing.T) {
		kv := objectIdentityKV("original", nil)
		assert.Equal(t, []any{"original_nil", true}, kv)
	})

	t.Run("meta accessor error", func(t *testing.T) {
		// runtime.Object but not metav1.Object, so meta.Accessor should fail
		o := &badRuntimeObject{}
		_, accessorErr := meta.Accessor(o)
		require.Error(t, accessorErr)

		kv := objectIdentityKV("obj", o)
		assert.Equal(t, []any{
			"obj_gvk", o.GetObjectKind().GroupVersionKind().String(),
			"obj_metaError", accessorErr.Error(),
		}, kv)
	})

	t.Run("includes name/namespace/uid and selected labels", func(t *testing.T) {
		ddai := &v1alpha1.DatadogAgentInternal{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "datadoghq.com/v1alpha1",
				Kind:       "DatadogAgentInternal",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      "ddai-name",
				Namespace: "ddai-ns",
				UID:       types.UID("uid-123"),
				Labels: map[string]string{
					constants.ProfileLabelKey:          "profile-a",
					apicommon.DatadogAgentNameLabelKey: "dda-name",
				},
			},
		}
		ddai.GetObjectKind().SetGroupVersionKind(getDDAIGVK())

		kv := objectIdentityKV("ddai", ddai)
		assert.Equal(t, []any{
			"ddai_gvk", getDDAIGVK().String(),
			"ddai_namespace", "ddai-ns",
			"ddai_name", "ddai-name",
			"ddai_uid", "uid-123",
			"ddai_profile", "profile-a",
			"ddai_datadogAgent", "dda-name",
		}, kv)
	})
}

func Test_applyProfilesToDDAISpec_MatchesFieldManagerApply(t *testing.T) {
	sch := k8sruntime.NewScheme()
	_ = scheme.AddToScheme(sch)
	_ = v1alpha1.AddToScheme(sch)
	_ = v2alpha1.AddToScheme(sch)
	_ = corev1.AddToScheme(sch)
	_ = apiextensionsv1.AddToScheme(sch)

	crd, err := getDDAICRDFromConfig(sch)
	require.NoError(t, err)

	fakeClient := fake.NewClientBuilder().WithScheme(sch).WithObjects(crd).Build()
	merger, err := newCRDMerger(t.Context(), fakeClient, sch, getDDAIGVK())
	require.NoError(t, err)

	// Build a reference managedfields.FieldManager from the same CRD schema to compare outputs.
	s, err := builder.BuildOpenAPIV3(crd, getDDAIGVK().Version, builder.Options{})
	require.NoError(t, err)
	tc, err := managedfields.NewTypeConverter(s.Components.Schemas, false)
	require.NoError(t, err)
	refFM, err := managedfields.NewDefaultCRDFieldManager(tc, sch, sch, sch, getDDAIGVK(), getDDAIGVK().GroupVersion(), "", nil)
	require.NoError(t, err)

	baseDDAI := &v1alpha1.DatadogAgentInternal{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "datadog",
			Namespace: "default",
			Labels:    map[string]string{apicommon.DatadogAgentNameLabelKey: "datadog"},
		},
		Spec: v2alpha1.DatadogAgentSpec{
			Global: &v2alpha1.GlobalConfig{
				ClusterName:  new("test-cluster"),
				CommonLabels: map[string]string{"team": "platform", "env": "prod"},
			},
			Features: &v2alpha1.DatadogFeatures{
				APM: &v2alpha1.APMFeatureConfig{Enabled: new(true)},
			},
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {
					Env: []corev1.EnvVar{
						{Name: "EXISTING", Value: "base"},
						{Name: "SHARED", Value: "from-base"},
					},
					Labels: map[string]string{"base": "label"},
				},
			},
		},
	}

	defaultProfile := agentprofile.DefaultProfile()
	userProfile := &v1alpha1.DatadogAgentProfile{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "gpu-pool",
			Namespace: "default",
		},
		Spec: v1alpha1.DatadogAgentProfileSpec{
			ProfileAffinity: &v1alpha1.ProfileAffinity{
				ProfileNodeAffinity: []corev1.NodeSelectorRequirement{
					{Key: "pool", Operator: corev1.NodeSelectorOpIn, Values: []string{"gpu"}},
				},
			},
			Config: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					GPU: &v2alpha1.GPUFeatureConfig{Enabled: new(true)},
				},
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {
						PriorityClassName: new("system-node-critical"),
						Labels:            map[string]string{"pool": "gpu"},
						Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
							apicommon.CoreAgentContainerName: {
								Env: []corev1.EnvVar{
									{Name: "SHARED", Value: "from-profile"},
									{Name: "NEW", Value: "added"},
								},
							},
						},
					},
				},
			},
		},
	}
	userProfileBefore := userProfile.DeepCopy()

	r := &Reconciler{
		client:    fakeClient,
		scheme:    sch,
		crdMerger: merger,
	}

	got, err := r.applyProfilesToDDAISpec(t.Context(), baseDDAI, baseDDAI, []*v1alpha1.DatadogAgentProfile{&defaultProfile, userProfile.DeepCopy()})
	require.NoError(t, err)
	require.Len(t, got, 2)

	// Verify each merged DDAI matches managedfields.FieldManager.Apply identically (ignoring unused ManagedFields).
	for i, profile := range []*v1alpha1.DatadogAgentProfile{&defaultProfile, userProfileBefore} {
		orig := baseDDAI.DeepCopy()
		patch := baseDDAI.DeepCopy()
		setProfileSpec(patch, profile.DeepCopy())
		require.NoError(t, setProfileDDAIMeta(patch, profile))
		orig.GetObjectKind().SetGroupVersionKind(getDDAIGVK())
		patch.GetObjectKind().SetGroupVersionKind(getDDAIGVK())

		refObj, err := refFM.Apply(orig, patch, "datadog-operator", true)
		require.NoError(t, err)
		want := refObj.(*v1alpha1.DatadogAgentInternal)
		want.ManagedFields = nil
		_, err = comparison.SetMD5GenerationAnnotation(&want.ObjectMeta, want.Spec, constants.MD5DDAIDeploymentAnnotationKey)
		require.NoError(t, err)

		assert.True(t, apiequality.Semantic.DeepEqual(want, got[i]), "mismatch for profile %s", profile.Name)
		assert.Equal(t, want.Annotations, got[i].Annotations, "annotation/hash mismatch for profile %s", profile.Name)
	}
}

type stubTypeConverter struct {
	managedfields.TypeConverter
	typedToObj    k8sruntime.Object
	typedToObjErr error
}

func (s stubTypeConverter) TypedToObject(value *typed.TypedValue) (k8sruntime.Object, error) {
	if s.typedToObjErr != nil {
		return nil, s.typedToObjErr
	}
	if s.typedToObj != nil {
		return s.typedToObj, nil
	}
	return s.TypeConverter.TypedToObject(value)
}

func Test_crdMerger_merge_Errors(t *testing.T) {
	sch := k8sruntime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(sch))
	require.NoError(t, apiextensionsv1.AddToScheme(sch))

	crd, err := getDDAICRDFromConfig(sch)
	require.NoError(t, err)
	fakeClient := fake.NewClientBuilder().WithScheme(sch).WithObjects(crd).Build()

	merger, err := newCRDMerger(t.Context(), fakeClient, sch, getDDAIGVK())
	require.NoError(t, err)

	validDDAI := func() *v1alpha1.DatadogAgentInternal {
		obj := &v1alpha1.DatadogAgentInternal{
			ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "default"},
		}
		obj.SetGroupVersionKind(getDDAIGVK())
		return obj
	}

	t.Run("base conversion error", func(t *testing.T) {
		_, err := merger.merge(&corev1.Pod{}, validDDAI())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to convert base object")
	})

	t.Run("patch ObjectToTyped error", func(t *testing.T) {
		badPatch := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "datadoghq.com/v1alpha1",
				"kind":       "DatadogAgentInternal",
				"metadata":   map[string]any{"name": "foo"},
				"spec":       map[string]any{"unknownField": true},
			},
		}
		_, err := merger.merge(validDDAI(), badPatch)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to convert patch object to typed value")
	})

	t.Run("TypedToObject error", func(t *testing.T) {
		m := &crdMerger{
			typeConverter: stubTypeConverter{
				TypeConverter: merger.typeConverter,
				typedToObjErr: errors.New("boom"),
			},
			scheme: sch,
			gvk:    getDDAIGVK(),
		}
		_, err := m.merge(validDDAI(), validDDAI())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to convert merged value to object")
	})

	t.Run("merged object conversion error", func(t *testing.T) {
		m := &crdMerger{
			typeConverter: stubTypeConverter{
				TypeConverter: merger.typeConverter,
				typedToObj:    &corev1.Pod{},
			},
			scheme: sch,
			gvk:    getDDAIGVK(),
		}
		_, err := m.merge(validDDAI(), validDDAI())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to convert merged object to")
	})
}
