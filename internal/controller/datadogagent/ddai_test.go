package datadogagent

import (
	"context"
	"reflect"
	"testing"

	"k8s.io/klog/v2"
	"k8s.io/utils/ptr"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	agenttestutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/testutils"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/stretchr/testify/assert"
)

func Test_generateObjMetaFromDDA(t *testing.T) {
	tests := []struct {
		name string
		dda  *v2alpha1.DatadogAgent
		want *v1alpha1.DatadogAgentInternal
	}{
		{
			name: "minimal dda",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
					Labels: map[string]string{
						"agent.datadoghq.com/datadogagent": "foo",
					},
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion:         "datadoghq.com/v2alpha1",
							Kind:               "DatadogAgent",
							Name:               "foo",
							UID:                "",
							BlockOwnerDeletion: ptr.To(true),
							Controller:         ptr.To(true),
						},
					},
					Finalizers: []string{constants.DatadogAgentInternalFinalizer},
				},
			},
		},
		{
			name: "dda with meta",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
					Labels: map[string]string{
						"foo": "bar",
					},
					Annotations: map[string]string{
						"foo": "bar",
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
					Labels: map[string]string{
						"foo":                              "bar",
						"agent.datadoghq.com/datadogagent": "foo",
					},
					Annotations: map[string]string{
						"foo": "bar",
					},
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion:         "datadoghq.com/v2alpha1",
							Kind:               "DatadogAgent",
							Name:               "foo",
							UID:                "",
							BlockOwnerDeletion: ptr.To(true),
							Controller:         ptr.To(true),
						},
					},
					Finalizers: []string{constants.DatadogAgentInternalFinalizer},
				},
			},
		},
		{
			name: "dda with commonLabels in global spec",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						CommonLabels: map[string]string{
							"team":        "platform",
							"cost-center": "ops",
						},
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
					Labels: map[string]string{
						"agent.datadoghq.com/datadogagent": "foo",
						"team":                             "platform",
						"cost-center":                      "ops",
					},
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion:         "datadoghq.com/v2alpha1",
							Kind:               "DatadogAgent",
							Name:               "foo",
							UID:                "",
							BlockOwnerDeletion: ptr.To(true),
							Controller:         ptr.To(true),
						},
					},
					Finalizers: []string{constants.DatadogAgentInternalFinalizer},
				},
			},
		},
		{
			name: "commonLabels cannot override dda metadata labels",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
					Labels: map[string]string{
						"existing": "value",
					},
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						CommonLabels: map[string]string{
							// attempt to override a label already on the DDA metadata
							"existing": "overridden",
							"new-key":  "new-value",
						},
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "bar",
					Labels: map[string]string{
						"existing":                         "value",
						"new-key":                          "new-value",
						"agent.datadoghq.com/datadogagent": "foo",
					},
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion:         "datadoghq.com/v2alpha1",
							Kind:               "DatadogAgent",
							Name:               "foo",
							UID:                "",
							BlockOwnerDeletion: ptr.To(true),
							Controller:         ptr.To(true),
						},
					},
					Finalizers: []string{constants.DatadogAgentInternalFinalizer},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddai := &v1alpha1.DatadogAgentInternal{}
			generateObjMetaFromDDA(tt.dda, ddai, agenttestutils.TestScheme(), "")
			assert.Equal(t, tt.want, ddai)
		})
	}
}

func Test_generateSpecFromDDA(t *testing.T) {
	tests := []struct {
		name string
		dda  *v2alpha1.DatadogAgent
		want *v1alpha1.DatadogAgentInternal
	}{
		{
			name: "empty dda override",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name: "foo",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APIKey: ptr.To("key"),
						},
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APISecret: &v2alpha1.SecretConfig{
								SecretName: "foo-secret",
								KeyName:    "api_key",
							},
						},
						ClusterAgentTokenSecret: &v2alpha1.SecretConfig{
							SecretName: "foo-token",
							KeyName:    "token",
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {},
					},
				},
			},
		},
		{
			name: "dda override configured",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name: "foo",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APIKey: ptr.To("key"),
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Labels: map[string]string{
								"foo": "bar",
							},
							PriorityClassName: ptr.To("foo-priority-class"),
							Affinity: &corev1.Affinity{
								NodeAffinity: &corev1.NodeAffinity{
									RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
										NodeSelectorTerms: []corev1.NodeSelectorTerm{
											{
												MatchExpressions: []corev1.NodeSelectorRequirement{
													{
														Key:      "key",
														Operator: corev1.NodeSelectorOpIn,
													},
												},
											},
										},
									},
								},
							},
						},
						v2alpha1.ClusterAgentComponentName: {
							PriorityClassName: ptr.To("bar-priority-class"),
						},
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APISecret: &v2alpha1.SecretConfig{
								SecretName: "foo-secret",
								KeyName:    "api_key",
							},
						},
						ClusterAgentTokenSecret: &v2alpha1.SecretConfig{
							SecretName: "foo-token",
							KeyName:    "token",
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Labels: map[string]string{
								"foo": "bar",
							},
							PriorityClassName: ptr.To("foo-priority-class"),
							Affinity: &corev1.Affinity{
								NodeAffinity: &corev1.NodeAffinity{
									RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
										NodeSelectorTerms: []corev1.NodeSelectorTerm{
											{
												MatchExpressions: []corev1.NodeSelectorRequirement{
													{
														Key:      "key",
														Operator: corev1.NodeSelectorOpIn,
													},
												},
											},
										},
									},
								},
							},
						},
						v2alpha1.ClusterAgentComponentName: {
							PriorityClassName: ptr.To("bar-priority-class"),
						},
					},
				},
			},
		},
		{
			name: "fleet managed install gets default node agent toleration",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name: "foo",
					Labels: map[string]string{
						"fleet.datadoghq.com/managed-agent-installation-state": "ready",
					},
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APIKey: ptr.To("key"),
						},
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APISecret: &v2alpha1.SecretConfig{
								SecretName: "foo-secret",
								KeyName:    "api_key",
							},
						},
						ClusterAgentTokenSecret: &v2alpha1.SecretConfig{
							SecretName: "foo-token",
							KeyName:    "token",
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Tolerations: []corev1.Toleration{
								{Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
							},
						},
					},
				},
			},
		},
		{
			name: "fleet managed install does not override user-supplied node agent tolerations",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name: "foo",
					Labels: map[string]string{
						"fleet.datadoghq.com/managed-agent-installation-state": "partial",
					},
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APIKey: ptr.To("key"),
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							NodeSelector: map[string]string{"kubernetes.io/os": "linux"},
							Tolerations: []corev1.Toleration{
								{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
							},
						},
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APISecret: &v2alpha1.SecretConfig{
								SecretName: "foo-secret",
								KeyName:    "api_key",
							},
						},
						ClusterAgentTokenSecret: &v2alpha1.SecretConfig{
							SecretName: "foo-token",
							KeyName:    "token",
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							NodeSelector: map[string]string{"kubernetes.io/os": "linux"},
							Tolerations: []corev1.Toleration{
								{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
							},
						},
					},
				},
			},
		},
		{
			name: "fleet managed install populates an empty tolerations list on an existing node agent override",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name: "foo",
					Labels: map[string]string{
						"fleet.datadoghq.com/managed-agent-installation-state": "ready",
					},
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APIKey: ptr.To("key"),
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							NodeSelector: map[string]string{"kubernetes.io/os": "linux"},
						},
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APISecret: &v2alpha1.SecretConfig{
								SecretName: "foo-secret",
								KeyName:    "api_key",
							},
						},
						ClusterAgentTokenSecret: &v2alpha1.SecretConfig{
							SecretName: "foo-token",
							KeyName:    "token",
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							NodeSelector: map[string]string{"kubernetes.io/os": "linux"},
							Tolerations: []corev1.Toleration{
								{Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
							},
						},
					},
				},
			},
		},
		{
			name: "non-fleet dda with tolerations is unchanged",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: metav1.ObjectMeta{
					Name: "foo",
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APIKey: ptr.To("key"),
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Tolerations: []corev1.Toleration{
								{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
							},
						},
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{
							APISecret: &v2alpha1.SecretConfig{
								SecretName: "foo-secret",
								KeyName:    "api_key",
							},
						},
						ClusterAgentTokenSecret: &v2alpha1.SecretConfig{
							SecretName: "foo-token",
							KeyName:    "token",
						},
					},
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.NodeAgentComponentName: {
							Tolerations: []corev1.Toleration{
								{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
							},
						},
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddaBefore := tt.dda.DeepCopy()
			ddai := &v1alpha1.DatadogAgentInternal{}
			generateSpecFromDDA(tt.dda, ddai)
			assert.Equal(t, tt.want, ddai)
			// The DDA spec must never be modified by the DDAI render: Fleet's
			// accepted config hash is computed from it.
			assert.Equal(t, ddaBefore, tt.dda)
		})
	}
}

func Test_addRemoteConfigStatusToDDAIStatus(t *testing.T) {
	sch := agenttestutils.TestScheme()
	baseObjMeta := metav1.ObjectMeta{
		Name:      "ddai-foo",
		Namespace: "default",
	}
	tests := []struct {
		name      string
		ddaStatus v2alpha1.DatadogAgentStatus
		ddai      *v1alpha1.DatadogAgentInternal
		want      *v1alpha1.DatadogAgentInternal
	}{
		{
			name: "nil remote config configuration",
			ddaStatus: v2alpha1.DatadogAgentStatus{
				RemoteConfigConfiguration: nil,
			},
			ddai: &v1alpha1.DatadogAgentInternal{
				ObjectMeta: baseObjMeta,
				Status:     v1alpha1.DatadogAgentInternalStatus{},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Status: v1alpha1.DatadogAgentInternalStatus{},
			},
		},
		{
			name: "empty remote config configuration",
			ddaStatus: v2alpha1.DatadogAgentStatus{
				RemoteConfigConfiguration: &v2alpha1.RemoteConfigConfiguration{},
			},
			ddai: &v1alpha1.DatadogAgentInternal{
				ObjectMeta: baseObjMeta,
				Status:     v1alpha1.DatadogAgentInternalStatus{},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Status: v1alpha1.DatadogAgentInternalStatus{
					RemoteConfigConfiguration: &v2alpha1.RemoteConfigConfiguration{},
				},
			},
		},
		{
			name: "remote config configuration with CSPM enabled",
			ddaStatus: v2alpha1.DatadogAgentStatus{
				RemoteConfigConfiguration: &v2alpha1.RemoteConfigConfiguration{
					Features: &v2alpha1.DatadogFeatures{
						CSPM: &v2alpha1.CSPMFeatureConfig{
							Enabled: ptr.To(true),
						},
					},
				},
			},
			ddai: &v1alpha1.DatadogAgentInternal{
				ObjectMeta: baseObjMeta,
				Status:     v1alpha1.DatadogAgentInternalStatus{},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Status: v1alpha1.DatadogAgentInternalStatus{
					RemoteConfigConfiguration: &v2alpha1.RemoteConfigConfiguration{
						Features: &v2alpha1.DatadogFeatures{
							CSPM: &v2alpha1.CSPMFeatureConfig{
								Enabled: ptr.To(true),
							},
						},
					},
				},
			},
		},
		{
			name: "remote config configuration with CSPM enabled, existing status",
			ddaStatus: v2alpha1.DatadogAgentStatus{
				ClusterAgent: &v2alpha1.DeploymentStatus{
					Status: "running",
				},
				RemoteConfigConfiguration: &v2alpha1.RemoteConfigConfiguration{
					Features: &v2alpha1.DatadogFeatures{
						CSPM: &v2alpha1.CSPMFeatureConfig{
							Enabled: ptr.To(true),
						},
					},
				},
			},
			ddai: &v1alpha1.DatadogAgentInternal{
				ObjectMeta: baseObjMeta,
				Status: v1alpha1.DatadogAgentInternalStatus{
					Agent: &v2alpha1.DaemonSetStatus{
						Status: "running",
					},
				},
			},
			want: &v1alpha1.DatadogAgentInternal{
				Status: v1alpha1.DatadogAgentInternalStatus{
					Agent: &v2alpha1.DaemonSetStatus{
						Status: "running",
					},
					RemoteConfigConfiguration: &v2alpha1.RemoteConfigConfiguration{
						Features: &v2alpha1.DatadogFeatures{
							CSPM: &v2alpha1.CSPMFeatureConfig{
								Enabled: ptr.To(true),
							},
						},
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeClient := fake.NewClientBuilder().WithScheme(sch).WithStatusSubresource(&v1alpha1.DatadogAgentInternal{}).WithObjects(tt.ddai).Build()
			r := &Reconciler{
				client: fakeClient,
			}
			_, err := r.addRemoteConfigStatusToDDAIStatus(context.TODO(), &tt.ddaStatus, tt.ddai.ObjectMeta)
			assert.NoError(t, err)

			updatedDDAI := &v1alpha1.DatadogAgentInternal{}
			err = r.client.Get(context.TODO(), types.NamespacedName{Name: tt.ddai.Name, Namespace: tt.ddai.Namespace}, updatedDDAI)
			assert.NoError(t, err)
			assert.Equal(t, tt.want.Status, updatedDDAI.Status)
		})
	}
}

func Test_cleanUpUnusedDDAIs(t *testing.T) {
	newDDAI := func(namespace, name, ddaName string) *v1alpha1.DatadogAgentInternal {
		ddai := &v1alpha1.DatadogAgentInternal{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
		if ddaName != "" {
			ddai.Labels = map[string]string{apicommon.DatadogAgentNameLabelKey: ddaName}
		}
		return ddai
	}
	tests := []struct {
		name     string
		existing []client.Object
		valid    []*v1alpha1.DatadogAgentInternal
		want     []types.NamespacedName
	}{
		{name: "empty lists"},
		{
			name:     "keep the default and applied profile DDAIs",
			existing: []client.Object{newDDAI("agent-a", "dda", "dda"), newDDAI("agent-a", "profile", "dda")},
			valid:    []*v1alpha1.DatadogAgentInternal{newDDAI("agent-a", "dda", "dda"), newDDAI("agent-a", "profile", "dda")},
			want:     []types.NamespacedName{{Namespace: "agent-a", Name: "dda"}, {Namespace: "agent-a", Name: "profile"}},
		},
		{
			name:     "delete a profile DDAI that no longer applies",
			existing: []client.Object{newDDAI("agent-a", "dda", "dda"), newDDAI("agent-a", "old-profile", "dda")},
			valid:    []*v1alpha1.DatadogAgentInternal{newDDAI("agent-a", "dda", "dda")},
			want:     []types.NamespacedName{{Namespace: "agent-a", Name: "dda"}},
		},
		{
			name: "preserve same-named DDAIs in another namespace",
			existing: []client.Object{
				newDDAI("agent-a", "dda", "dda"), newDDAI("agent-a", "old-profile", "dda"),
				newDDAI("agent-b", "dda", "dda"), newDDAI("agent-b", "old-profile", "dda"),
			},
			valid: []*v1alpha1.DatadogAgentInternal{newDDAI("agent-a", "dda", "dda")},
			want: []types.NamespacedName{
				{Namespace: "agent-a", Name: "dda"}, {Namespace: "agent-b", Name: "dda"}, {Namespace: "agent-b", Name: "old-profile"},
			},
		},
		{
			name: "preserve another DDA's resources and unlabeled DDAIs in the same namespace",
			existing: []client.Object{
				newDDAI("agent-a", "dda", "dda"), newDDAI("agent-a", "old-profile", "dda"),
				newDDAI("agent-a", "other-dda", "other-dda"), newDDAI("agent-a", "other-profile", "other-dda"),
				newDDAI("agent-a", "unlabeled", ""),
			},
			valid: []*v1alpha1.DatadogAgentInternal{newDDAI("agent-a", "dda", "dda")},
			want: []types.NamespacedName{
				{Namespace: "agent-a", Name: "dda"}, {Namespace: "agent-a", Name: "other-dda"},
				{Namespace: "agent-a", Name: "other-profile"}, {Namespace: "agent-a", Name: "unlabeled"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			fakeClient := fake.NewClientBuilder().WithScheme(agenttestutils.TestScheme()).WithObjects(tt.existing...).Build()
			r := &Reconciler{client: fakeClient}
			dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Name: "dda", Namespace: "agent-a"}}
			assert.NoError(t, r.cleanUpUnusedDDAIs(ctx, dda, tt.valid))
			got := &v1alpha1.DatadogAgentInternalList{}
			assert.NoError(t, fakeClient.List(ctx, got))
			names := make([]types.NamespacedName, 0, len(got.Items))
			for _, ddai := range got.Items {
				names = append(names, types.NamespacedName{Namespace: ddai.Namespace, Name: ddai.Name})
			}
			assert.ElementsMatch(t, tt.want, names)
		})
	}
}

func Test_fleetManagedInstallNoScheduleToleration(t *testing.T) {
	toleration := fleetManagedInstallNoScheduleToleration()

	// Keyless Exists: tolerates every NoSchedule taint, whatever its key —
	// customers choose taint keys, so the default must not match a fixed one.
	assert.Empty(t, toleration.Key)
	assert.Equal(t, corev1.TolerationOpExists, toleration.Operator)
	assert.Equal(t, corev1.TaintEffectNoSchedule, toleration.Effect)
	assert.Nil(t, toleration.TolerationSeconds)

	// A NoExecute taint must NOT be tolerated, so operational evictions
	// (e.g. CoreWeave SUNK) still drain the Agent.
	noExecuteTaint := corev1.Taint{Key: "sunk.coreweave.com/lock", Value: "true", Effect: corev1.TaintEffectNoExecute}
	assert.False(t, toleration.ToleratesTaint(klog.TODO(), &noExecuteTaint, false))

	// Any NoSchedule taint must be tolerated.
	noScheduleTaint := corev1.Taint{Key: "nvidia.com/gpu", Value: "true", Effect: corev1.TaintEffectNoSchedule}
	assert.True(t, toleration.ToleratesTaint(klog.TODO(), &noScheduleTaint, false))
}

func Test_applyFleetManagedInstallNodeAgentToleration(t *testing.T) {
	fleetManagedDDA := func() *v2alpha1.DatadogAgent {
		return &v2alpha1.DatadogAgent{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "foo",
				Labels: map[string]string{constants.FleetManagedAgentInstallationStateLabel: constants.FleetManagedAgentInstallationStateReady},
			},
		}
	}
	wantToleration := fleetManagedInstallNoScheduleToleration()

	t.Run("nil override map is created with the node agent toleration", func(t *testing.T) {
		spec := &v2alpha1.DatadogAgentSpec{}
		applyFleetManagedInstallNodeAgentToleration(fleetManagedDDA(), spec)

		if spec.Override == nil {
			t.Fatal("expected Override to be created")
		}
		got := spec.Override[v2alpha1.NodeAgentComponentName]
		if got == nil {
			t.Fatal("expected a node agent override to be created")
		}
		wantTolerations := []corev1.Toleration{wantToleration}
		if !reflect.DeepEqual(got.Tolerations, wantTolerations) {
			t.Errorf("got tolerations %v, want %v", got.Tolerations, wantTolerations)
		}
	})

	t.Run("override without a node agent entry gains one", func(t *testing.T) {
		spec := &v2alpha1.DatadogAgentSpec{
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.ClusterAgentComponentName: {},
			},
		}
		applyFleetManagedInstallNodeAgentToleration(fleetManagedDDA(), spec)

		if spec.Override[v2alpha1.ClusterAgentComponentName] == nil {
			t.Error("existing cluster agent override was dropped")
		}
		got := spec.Override[v2alpha1.NodeAgentComponentName]
		if got == nil {
			t.Fatal("expected a node agent override to be created")
		}
		wantTolerations := []corev1.Toleration{wantToleration}
		if !reflect.DeepEqual(got.Tolerations, wantTolerations) {
			t.Errorf("got tolerations %v, want %v", got.Tolerations, wantTolerations)
		}
	})

	t.Run("user-supplied tolerations are left untouched", func(t *testing.T) {
		userTolerations := []corev1.Toleration{
			{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
		}
		spec := &v2alpha1.DatadogAgentSpec{
			Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.NodeAgentComponentName: {Tolerations: userTolerations},
			},
		}
		applyFleetManagedInstallNodeAgentToleration(fleetManagedDDA(), spec)

		got := spec.Override[v2alpha1.NodeAgentComponentName].Tolerations
		if !reflect.DeepEqual(got, userTolerations) {
			t.Errorf("got tolerations %v, want %v", got, userTolerations)
		}
	})
}

func Test_isFleetManagedDatadogAgent(t *testing.T) {
	assert.False(t, isFleetManagedDatadogAgent(nil))

	dda := &v2alpha1.DatadogAgent{ObjectMeta: metav1.ObjectMeta{Name: "foo"}}
	assert.False(t, isFleetManagedDatadogAgent(dda))

	dda.Labels = map[string]string{constants.FleetManagedAgentInstallationStateLabel: "something-else"}
	assert.False(t, isFleetManagedDatadogAgent(dda))

	dda.Labels = map[string]string{constants.FleetManagedAgentInstallationStateLabel: constants.FleetManagedAgentInstallationStatePartial}
	assert.True(t, isFleetManagedDatadogAgent(dda))

	dda.Labels = map[string]string{constants.FleetManagedAgentInstallationStateLabel: constants.FleetManagedAgentInstallationStateReady}
	assert.True(t, isFleetManagedDatadogAgent(dda))
}
