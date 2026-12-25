package datadogagentinternal

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	componentagent "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/agent"
	componentdca "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusteragent"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/defaults"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/global"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/openshift"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	agenttestutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/testutils"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/kubernetes/rbac"
)

// dummyFeature is a simple implementation of the Feature interface for testing purposes.
type dummyFeature struct {
	IDValue                         string
	ConfigureReturn                 feature.RequiredComponents
	ManageDependenciesError         error
	ManageClusterAgentError         error
	ManageNodeAgentError            error
	ManageSingleContainerAgentError error
	ManageClusterChecksRunnerError  error
	ManageOtelAgentGatewayError     error
}

// ID returns the dummy feature's ID.
func (df *dummyFeature) ID() feature.IDType {
	return feature.IDType(df.IDValue)
}

// Configure returns a predefined RequiredComponents value.
func (df *dummyFeature) Configure(ddai metav1.Object, ddaiSpec *v2alpha1.DatadogAgentSpec, ddaiRCStatus *v2alpha1.RemoteConfigConfiguration) feature.RequiredComponents {
	return df.ConfigureReturn
}

// ManageDependencies returns a predefined error (or nil for success).
func (df *dummyFeature) ManageDependencies(managers feature.ResourceManagers) error {
	return df.ManageDependenciesError
}

// ManageClusterAgent returns a predefined error (or nil for success).
func (df *dummyFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	return df.ManageClusterAgentError
}

// ManageNodeAgent returns a predefined error (or nil for success).
func (df *dummyFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	return df.ManageNodeAgentError
}

// ManageSingleContainerNodeAgent returns a predefined error (or nil for success).
func (df *dummyFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	return df.ManageSingleContainerAgentError
}

// ManageClusterChecksRunner returns a predefined error (or nil for success).
func (df *dummyFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	return df.ManageClusterChecksRunnerError
}

// ManageOtelAgentGateway returns a predefined error (or nil for success).
func (df *dummyFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return df.ManageOtelAgentGatewayError
}

// Test_setupDependencies verifies that store and resource managers are initialized.
func Test_setupDependencies(t *testing.T) {
	// Create a dummy DatadogAgent instance.
	dummyAgent := &datadoghqv1alpha1.DatadogAgentInternal{}
	dummyPlatformInfo := kubernetes.PlatformInfo{}
	dummyOpts := &ReconcilerOptions{
		SupportCilium: false,
	}
	scheme := runtime.NewScheme()
	r := &Reconciler{
		options:      *dummyOpts,
		platformInfo: dummyPlatformInfo,
		scheme:       scheme,
	}
	storeObj, resMgrs := r.setupDependencies(context.Background(), dummyAgent)
	require.NotNil(t, storeObj)
	require.NotNil(t, resMgrs)
}

// Test_manageFeatureDependencies checks that feature dependency management aggregates errors correctly.
func Test_manageFeatureDependencies(t *testing.T) {
	dummyResMgrs := feature.NewResourceManagers(nil) // passing nil for simplicity

	// One feature succeeds and one fails.
	f1 := &dummyFeature{
		IDValue: "f1",
	}
	f2 := &dummyFeature{
		IDValue:                 "f2",
		ManageDependenciesError: fmt.Errorf("fail dependency"),
	}

	r := &Reconciler{}
	// Test when all features succeed.
	err := r.manageFeatureDependencies([]feature.Feature{f1}, dummyResMgrs)
	require.NoError(t, err)

	// Test with one failing feature.
	err = r.manageFeatureDependencies([]feature.Feature{f1, f2}, dummyResMgrs)
	require.Error(t, err)
	require.Contains(t, err.Error(), "fail dependency")
}

// TestApplyAndCleanupDependencies_DisownGatedByProvider covers the provider gate on the
// bundle ServiceAccount disown. Off OpenShift the same name may be an account the
// operator owns, so its markers must survive.
func TestApplyAndCleanupDependencies_DisownGatedByProvider(t *testing.T) {
	adoptedSA := func() *corev1.ServiceAccount {
		return &corev1.ServiceAccount{
			ObjectMeta: metav1.ObjectMeta{
				Name:      openshift.SCCServiceAccountName,
				Namespace: "ns",
				Labels:    map[string]string{store.OperatorStoreLabelKey: "true"},
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "DatadogAgentInternal", Name: "dd", UID: "ddai-uid"},
				},
			},
		}
	}

	tests := []struct {
		name         string
		provider     string
		wantDisowned bool
	}{
		{"detected openshift", "openshift-rhcos", true},
		{"bare openshift", kubernetes.OpenshiftProvider, true},
		{"non-openshift provider", kubernetes.GKECosProvider, false},
		{"no provider", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddai := &datadoghqv1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "dd",
					Namespace:   "ns",
					UID:         "ddai-uid",
					Annotations: map[string]string{kubernetes.ProviderAnnotationKey: tt.provider},
				},
			}
			scheme := agenttestutils.TestScheme()
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(adoptedSA()).Build()
			r := &Reconciler{client: c, scheme: scheme}

			depsStore := store.NewStore(ddai, &store.StoreOptions{
				PlatformInfo: kubernetes.NewPlatformInfoFromVersionMaps(&version.Info{GitVersion: "1.32.0"}, nil, nil),
				Scheme:       scheme,
			})
			require.NoError(t, r.applyAndCleanupDependencies(context.Background(), ddai, depsStore))

			got := &corev1.ServiceAccount{}
			require.NoError(t, c.Get(context.Background(),
				types.NamespacedName{Namespace: "ns", Name: openshift.SCCServiceAccountName}, got))

			if tt.wantDisowned {
				assert.NotContains(t, got.Labels, store.OperatorStoreLabelKey)
				assert.Empty(t, got.OwnerReferences)
			} else {
				assert.Contains(t, got.Labels, store.OperatorStoreLabelKey)
				assert.Len(t, got.OwnerReferences, 1)
			}
		})
	}
}

func runDependencyPipelineOnClient(t *testing.T, c client.Client, ddai *datadoghqv1alpha1.DatadogAgentInternal) {
	t.Helper()
	ctx := context.Background()
	scheme := agenttestutils.TestScheme()
	r := &Reconciler{
		client:       c,
		scheme:       scheme,
		platformInfo: kubernetes.NewPlatformInfoFromVersionMaps(&version.Info{GitVersion: "1.32.0"}, nil, nil),
	}

	instance := ddai.DeepCopy()
	defaults.DefaultDatadogAgentSpec(&instance.Spec)

	_, enabledFeatures, requiredComponents, _ := feature.BuildFeatures(instance, &instance.Spec, nil, r.reconcilerOptionsToFeatureOptions(ctx, instance))
	depsStore, resourceManagers := r.setupDependencies(ctx, instance)

	require.NoError(t, r.manageGlobalDependencies(ctx, instance, resourceManagers, requiredComponents))
	require.NoError(t, r.manageFeatureDependencies(enabledFeatures, resourceManagers))
	require.NoError(t, r.overrideDependencies(ctx, resourceManagers, instance))
	require.NoError(t, r.applyAndCleanupDependencies(ctx, instance, depsStore))
}

func runDependencyPipeline(t *testing.T, ddai *datadoghqv1alpha1.DatadogAgentInternal) client.Client {
	t.Helper()
	scheme := agenttestutils.TestScheme()
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	runDependencyPipelineOnClient(t, c, ddai)
	return c
}

func TestCreateRbacOverride_FeatureAndGlobalRBAC(t *testing.T) {
	const (
		ns   = "datadog"
		name = "dda"
	)
	ctx := context.Background()

	t.Run("clusterAgent createRbac false removes feature and global ClusterAgent RBACs but keeps external-metrics-reader and nodeAgent RBACs", func(t *testing.T) {
		baseDDAI := func(disableDCARBAC bool) *datadoghqv1alpha1.DatadogAgentInternal {
			overrides := map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{}
			if disableDCARBAC {
				overrides[v2alpha1.ClusterAgentComponentName] = &v2alpha1.DatadogAgentComponentOverride{
					CreateRbac:         ptr.To(false),
					ServiceAccountName: ptr.To("custom-dca-sa"),
				}
			}
			return &datadoghqv1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: ns,
					Name:      name,
					UID:       "ddai-uid",
					Annotations: map[string]string{
						featureutils.EnableKueueAnnotation: "true",
					},
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{APIKey: ptr.To("fake-api-key")},
						KubernetesResourcesLabelsAsTags: map[string]map[string]string{
							"pods": {"app": "app"},
						},
					},
					Features: &v2alpha1.DatadogFeatures{
						KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{Enabled: ptr.To(true)},
						OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{Enabled: ptr.To(true)},
						EventCollection:      &v2alpha1.EventCollectionFeatureConfig{CollectKubernetesEvents: ptr.To(true)},
						HelmCheck:            &v2alpha1.HelmCheckFeatureConfig{Enabled: ptr.To(true)},
						AdmissionController:  &v2alpha1.AdmissionControllerFeatureConfig{Enabled: ptr.To(true)},
						CSPM:                 &v2alpha1.CSPMFeatureConfig{Enabled: ptr.To(true)},
						APM: &v2alpha1.APMFeatureConfig{
							Enabled: ptr.To(true),
							SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
								Enabled:           ptr.To(true),
								LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: ptr.To(true)},
							},
						},
						ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
							Enabled:            ptr.To(true),
							RegisterAPIService: ptr.To(true),
						},
					},
					Override: overrides,
				},
			}
		}

		// First apply with createRbac enabled to prove feature ClusterRoles (including APM, KSM, Kueue) are created.
		ddaiEnabled := baseDDAI(false)
		c := runDependencyPipeline(t, ddaiEnabled)
		for _, crName := range []string{
			componentdca.GetClusterAgentRbacResourcesName(ddaiEnabled),
			fmt.Sprintf("%s-%s-ksm-core-dca", ns, name),
			fmt.Sprintf("%s-%s-orch-exp-dca", ns, name),
			fmt.Sprintf("%s-%s-event-dca", ns, name),
			fmt.Sprintf("%s-%s-helm-check-dca", ns, name),
			fmt.Sprintf("%s-apm-cluster-agent", name),
			fmt.Sprintf("%s-%s-kueue-dca", ns, name),
			fmt.Sprintf("%s-%s-kueue-node", ns, name),
		} {
			require.NoError(t, c.Get(ctx, types.NamespacedName{Name: crName}, &rbacv1.ClusterRole{}), "expected baseline ClusterRole %s", crName)
		}
		require.NoError(t, c.Get(ctx, types.NamespacedName{Name: componentdca.GetHPAClusterRoleBindingName(ddaiEnabled)}, &rbacv1.ClusterRoleBinding{}))

		// Toggle clusterAgent.createRbac to false on the same client -> applyAndCleanupDependencies cleans up all DCA RBACs.
		ddaiDisabled := baseDDAI(true)
		runDependencyPipelineOnClient(t, c, ddaiDisabled)

		// Only NodeAgent ServiceAccount should exist.
		saList := &corev1.ServiceAccountList{}
		require.NoError(t, c.List(ctx, saList))
		var saNames []string
		for _, sa := range saList.Items {
			saNames = append(saNames, sa.Name)
		}
		assert.Equal(t, []string{constants.GetAgentServiceAccount(name, &ddaiDisabled.Spec)}, saNames)

		// No Roles or RoleBindings should exist.
		roleList := &rbacv1.RoleList{}
		require.NoError(t, c.List(ctx, roleList))
		assert.Empty(t, roleList.Items, "ClusterAgent Roles should not be created")

		rbList := &rbacv1.RoleBindingList{}
		require.NoError(t, c.List(ctx, rbList))
		assert.Empty(t, rbList.Items, "ClusterAgent RoleBindings should not be created")

		// Remaining ClusterRoles should only be the NodeAgent default, Kueue NodeAgent role, and external-metrics-reader.
		extMetricsReaderName := componentdca.GetExternalMetricsReaderClusterRoleName(ddaiDisabled, &version.Info{GitVersion: "1.32.0"})
		expectedClusterRoles := []string{
			componentagent.GetAgentRoleName(ddaiDisabled),
			fmt.Sprintf("%s-%s-kueue-node", ns, name),
			extMetricsReaderName,
		}
		crList := &rbacv1.ClusterRoleList{}
		require.NoError(t, c.List(ctx, crList))
		var actualClusterRoles []string
		for _, cr := range crList.Items {
			actualClusterRoles = append(actualClusterRoles, cr.Name)
		}
		assert.ElementsMatch(t, expectedClusterRoles, actualClusterRoles)

		// No ClusterRoleBinding should reference custom-dca-sa, and auth-delegator CRB should be absent.
		crbList := &rbacv1.ClusterRoleBindingList{}
		require.NoError(t, c.List(ctx, crbList))
		var actualCRBs []string
		for _, crb := range crbList.Items {
			actualCRBs = append(actualCRBs, crb.Name)
			for _, sub := range crb.Subjects {
				assert.NotEqual(t, "custom-dca-sa", sub.Name, "ClusterRoleBinding %s should not bind custom-dca-sa", crb.Name)
			}
		}
		assert.ElementsMatch(t, expectedClusterRoles, actualCRBs)
	})

	t.Run("clusterChecksRunner createRbac false removes CCR-hosted feature RBACs and keeps ClusterAgent RBACs", func(t *testing.T) {
		ddai := &datadoghqv1alpha1.DatadogAgentInternal{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns,
				Name:      name,
			},
			Spec: v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					Credentials: &v2alpha1.DatadogCredentials{APIKey: ptr.To("fake-api-key")},
				},
				Features: &v2alpha1.DatadogFeatures{
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 ptr.To(true),
						UseClusterChecksRunners: ptr.To(true),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{Enabled: ptr.To(true)},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{Enabled: ptr.To(true)},
					HelmCheck:            &v2alpha1.HelmCheckFeatureConfig{Enabled: ptr.To(true)},
					EventCollection:      &v2alpha1.EventCollectionFeatureConfig{CollectKubernetesEvents: ptr.To(true)},
				},
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.ClusterChecksRunnerComponentName: {
						CreateRbac:         ptr.To(false),
						ServiceAccountName: ptr.To("custom-ccr-sa"),
					},
				},
			},
		}

		c := runDependencyPipeline(t, ddai)

		// CCR ServiceAccount should be absent.
		err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "custom-ccr-sa"}, &corev1.ServiceAccount{})
		assert.Error(t, err)

		// No ClusterRoleBinding should reference custom-ccr-sa.
		crbList := &rbacv1.ClusterRoleBindingList{}
		require.NoError(t, c.List(ctx, crbList))
		for _, crb := range crbList.Items {
			for _, sub := range crb.Subjects {
				assert.NotEqual(t, "custom-ccr-sa", sub.Name, "ClusterRoleBinding %s should not bind custom-ccr-sa", crb.Name)
			}
		}

		// CCR feature ClusterRoles (ksm-core, orch-exp, helm-check) should be absent.
		for _, crName := range []string{
			fmt.Sprintf("%s-%s-cluster-checks-runner", ns, name),
			fmt.Sprintf("%s-%s-ksm-core-ccr", ns, name),
			fmt.Sprintf("%s-%s-orch-exp-ccr", ns, name),
			fmt.Sprintf("%s-%s-helm-check-ccr", ns, name),
		} {
			err := c.Get(ctx, types.NamespacedName{Name: crName}, &rbacv1.ClusterRole{})
			assert.Error(t, err, "CCR ClusterRole %s should not be created", crName)
		}

		// ClusterAgent RBACs should still be present.
		require.NoError(t, c.Get(ctx, types.NamespacedName{Name: componentdca.GetClusterAgentRbacResourcesName(ddai)}, &rbacv1.ClusterRole{}))
		require.NoError(t, c.Get(ctx, types.NamespacedName{Name: fmt.Sprintf("%s-%s-event-dca", ns, name)}, &rbacv1.ClusterRole{}))
	})

	t.Run("secretBackend global permissions shared ClusterRole respects per-component createRbac", func(t *testing.T) {
		secretBackendCRName := fmt.Sprintf("%s-%s-secret-backend", ns, name)
		baseDDAI := func(overrides map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride) *datadoghqv1alpha1.DatadogAgentInternal {
			return &datadoghqv1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{APIKey: ptr.To("fake-api-key")},
						SecretBackend: &v2alpha1.SecretBackendConfig{
							EnableGlobalPermissions: ptr.To(true),
						},
					},
					Override: overrides,
				},
			}
		}

		// Only ClusterAgent disables RBAC -> ClusterRole stays, bound only to NodeAgent.
		ddaiPartial := baseDDAI(map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.ClusterAgentComponentName: {CreateRbac: ptr.To(false)},
		})
		cPartial := runDependencyPipeline(t, ddaiPartial)
		require.NoError(t, cPartial.Get(ctx, types.NamespacedName{Name: secretBackendCRName}, &rbacv1.ClusterRole{}))
		crb := &rbacv1.ClusterRoleBinding{}
		require.NoError(t, cPartial.Get(ctx, types.NamespacedName{Name: secretBackendCRName}, crb))
		assert.Equal(t, []rbacv1.Subject{{
			Kind:      rbac.ServiceAccountKind,
			Name:      constants.GetAgentServiceAccount(name, &ddaiPartial.Spec),
			Namespace: ns,
		}}, crb.Subjects)

		// Both ClusterAgent and NodeAgent disable RBAC -> ClusterRole and CRB are deleted.
		ddaiAll := baseDDAI(map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.ClusterAgentComponentName: {CreateRbac: ptr.To(false)},
			v2alpha1.NodeAgentComponentName:    {CreateRbac: ptr.To(false)},
		})
		cAll := runDependencyPipeline(t, ddaiAll)
		assert.Error(t, cAll.Get(ctx, types.NamespacedName{Name: secretBackendCRName}, &rbacv1.ClusterRole{}))
		assert.Error(t, cAll.Get(ctx, types.NamespacedName{Name: secretBackendCRName}, &rbacv1.ClusterRoleBinding{}))
	})

	t.Run("secretBackend cross-namespace Roles respect per-component createRbac", func(t *testing.T) {
		secretNs := "other-secrets-ns"
		secretRoleName := fmt.Sprintf("%s-%s-secret-backend", secretNs, name)
		baseDDAI := func(overrides map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride) *datadoghqv1alpha1.DatadogAgentInternal {
			return &datadoghqv1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{APIKey: ptr.To("fake-api-key")},
						SecretBackend: &v2alpha1.SecretBackendConfig{
							Roles: []*v2alpha1.SecretBackendRolesConfig{
								{
									Namespace: ptr.To(secretNs),
									Secrets:   []string{"my-secret"},
								},
							},
						},
					},
					Override: overrides,
				},
			}
		}

		// Only ClusterAgent disables RBAC -> Role in secretNs stays, bound only to NodeAgent.
		ddaiPartial := baseDDAI(map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.ClusterAgentComponentName: {CreateRbac: ptr.To(false)},
		})
		cPartial := runDependencyPipeline(t, ddaiPartial)
		require.NoError(t, cPartial.Get(ctx, types.NamespacedName{Namespace: secretNs, Name: secretRoleName}, &rbacv1.Role{}))
		rb := &rbacv1.RoleBinding{}
		require.NoError(t, cPartial.Get(ctx, types.NamespacedName{Namespace: secretNs, Name: secretRoleName}, rb))
		assert.Equal(t, []rbacv1.Subject{{
			Kind:      rbac.ServiceAccountKind,
			Name:      constants.GetAgentServiceAccount(name, &ddaiPartial.Spec),
			Namespace: ns,
		}}, rb.Subjects)

		// Both ClusterAgent and NodeAgent disable RBAC -> Role and RoleBinding in secretNs are deleted.
		ddaiAll := baseDDAI(map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
			v2alpha1.ClusterAgentComponentName: {CreateRbac: ptr.To(false)},
			v2alpha1.NodeAgentComponentName:    {CreateRbac: ptr.To(false)},
		})
		cAll := runDependencyPipeline(t, ddaiAll)
		assert.Error(t, cAll.Get(ctx, types.NamespacedName{Namespace: secretNs, Name: secretRoleName}, &rbacv1.Role{}))
		assert.Error(t, cAll.Get(ctx, types.NamespacedName{Namespace: secretNs, Name: secretRoleName}, &rbacv1.RoleBinding{}))
	})

	t.Run("clusterAgent disabled persists trimmed shared secretBackend ClusterRoleBinding", func(t *testing.T) {
		ddai := &datadoghqv1alpha1.DatadogAgentInternal{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: "ddai-uid"},
			Spec: v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					Credentials: &v2alpha1.DatadogCredentials{APIKey: ptr.To("fake-api-key")},
					SecretBackend: &v2alpha1.SecretBackendConfig{
						EnableGlobalPermissions: ptr.To(true),
					},
				},
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.ClusterAgentComponentName: {Disabled: ptr.To(true)},
				},
			},
		}
		defaults.DefaultDatadogAgentSpec(&ddai.Spec)

		r := newRolloutTestReconciler(false)
		r.scheme = agenttestutils.TestScheme()
		r.platformInfo = kubernetes.NewPlatformInfoFromVersionMaps(&version.Info{GitVersion: "1.32.0"}, nil, nil)
		r.client = fake.NewClientBuilder().WithScheme(r.scheme).WithStatusSubresource(ddai).WithObjects(ddai).Build()
		r.componentRegistry = NewComponentRegistry(r)
		r.componentRegistry.Register(NewClusterAgentComponent(r))
		r.componentRegistry.Register(NewClusterChecksRunnerComponent(r))
		r.componentRegistry.Register(NewOtelAgentGatewayComponent(r))

		_, err := r.reconcileInstance(ctx, ddai)
		require.NoError(t, err)

		secretBackendCRName := fmt.Sprintf("%s-%s-secret-backend", ns, name)
		crb := &rbacv1.ClusterRoleBinding{}
		require.NoError(t, r.client.Get(ctx, types.NamespacedName{Name: secretBackendCRName}, crb))
		assert.Equal(t, []rbacv1.Subject{{
			Kind:      rbac.ServiceAccountKind,
			Name:      constants.GetAgentServiceAccount(name, &ddai.Spec),
			Namespace: ns,
		}}, crb.Subjects)
	})
}

func TestReconcileComponents_StoreHasPendingChanges(t *testing.T) {
	ctx := context.Background()
	ns := "datadog"
	name := "dda"

	tests := []struct {
		name               string
		secretBackend      *v2alpha1.SecretBackendConfig
		required           feature.RequiredComponents
		overrides          map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride
		wantPendingChanges bool
	}{
		{
			name: "default cluster (DCA enabled, CCR and OTel disabled) leaves no pending store changes",
			required: feature.RequiredComponents{
				ClusterAgent: feature.RequiredComponent{IsRequired: ptr.To(true)},
			},
			wantPendingChanges: false,
		},
		{
			name: "all components enabled leaves no pending store changes",
			required: feature.RequiredComponents{
				ClusterAgent:        feature.RequiredComponent{IsRequired: ptr.To(true)},
				ClusterChecksRunner: feature.RequiredComponent{IsRequired: ptr.To(true)},
				OtelAgentGateway:    feature.RequiredComponent{IsRequired: ptr.To(true)},
			},
			wantPendingChanges: false,
		},
		{
			name: "DCA disabled with no shared RBACs only deletes from store (no pending updates for Apply)",
			required: feature.RequiredComponents{
				ClusterAgent: feature.RequiredComponent{IsRequired: ptr.To(true)},
				Agent:        feature.RequiredComponent{IsRequired: ptr.To(true)},
			},
			overrides: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.ClusterAgentComponentName: {Disabled: ptr.To(true)},
			},
			wantPendingChanges: false,
		},
		{
			name:          "DCA disabled with shared secretBackend CRB marks pending store changes after trimming subject",
			secretBackend: &v2alpha1.SecretBackendConfig{EnableGlobalPermissions: ptr.To(true)},
			required: feature.RequiredComponents{
				ClusterAgent: feature.RequiredComponent{IsRequired: ptr.To(true)},
				Agent:        feature.RequiredComponent{IsRequired: ptr.To(true)},
			},
			overrides: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.ClusterAgentComponentName: {Disabled: ptr.To(true)},
			},
			wantPendingChanges: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddai := &datadoghqv1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: "ddai-uid"},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials:   &v2alpha1.DatadogCredentials{APIKey: ptr.To("fake-api-key")},
						SecretBackend: tt.secretBackend,
					},
					Override: tt.overrides,
				},
			}
			defaults.DefaultDatadogAgentSpec(&ddai.Spec)

			r := newRolloutTestReconciler(false)
			r.scheme = agenttestutils.TestScheme()
			r.platformInfo = kubernetes.NewPlatformInfoFromVersionMaps(&version.Info{GitVersion: "1.32.0"}, nil, nil)
			r.client = fake.NewClientBuilder().WithScheme(r.scheme).WithStatusSubresource(ddai).WithObjects(ddai).Build()
			r.componentRegistry = NewComponentRegistry(r)
			r.componentRegistry.Register(NewClusterAgentComponent(r))
			r.componentRegistry.Register(NewClusterChecksRunnerComponent(r))
			r.componentRegistry.Register(NewOtelAgentGatewayComponent(r))

			depsStore, resourceManagers := r.setupDependencies(ctx, ddai)
			require.NoError(t, r.manageGlobalDependencies(ctx, ddai, resourceManagers, tt.required))
			require.NoError(t, r.applyAndCleanupDependencies(ctx, ddai, depsStore))
			require.False(t, depsStore.HasPendingChanges())

			params := &ReconcileComponentParams{
				DDAI:               ddai,
				RequiredComponents: tt.required,
				ResourceManagers:   resourceManagers,
				Status:             ddai.Status.DeepCopy(),
				ConditionMessages:  make(map[string][]string),
			}

			_, err := r.componentRegistry.ReconcileComponents(ctx, params)
			require.NoError(t, err)
			assert.Equal(t, tt.wantPendingChanges, depsStore.HasPendingChanges())
		})
	}
}

func TestFIPSConfigData_PersistedInStep1WithoutFlapping(t *testing.T) {
	ctx := context.Background()
	ns := "datadog"
	name := "dda"
	customCfg := "custom-fips-proxy-config"
	cmName := fmt.Sprintf(global.FIPSProxyCustomConfigMapName, name)

	ddai := &datadoghqv1alpha1.DatadogAgentInternal{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: "ddai-uid"},
		Spec: v2alpha1.DatadogAgentSpec{
			Global: &v2alpha1.GlobalConfig{
				Credentials:  &v2alpha1.DatadogCredentials{APIKey: ptr.To("fake-api-key")},
				UseFIPSAgent: ptr.To(false),
				FIPS: &v2alpha1.FIPSConfig{
					Enabled: ptr.To(true),
					CustomFIPSConfig: &v2alpha1.CustomConfig{
						ConfigData: ptr.To(customCfg),
					},
				},
			},
		},
	}
	defaults.DefaultDatadogAgentSpec(&ddai.Spec)

	r := newRolloutTestReconciler(false)
	r.scheme = agenttestutils.TestScheme()
	r.platformInfo = kubernetes.NewPlatformInfoFromVersionMaps(&version.Info{GitVersion: "1.32.0"}, nil, nil)
	r.client = fake.NewClientBuilder().WithScheme(r.scheme).WithStatusSubresource(ddai).WithObjects(ddai).Build()
	r.componentRegistry = NewComponentRegistry(r)
	r.componentRegistry.Register(NewClusterAgentComponent(r))
	r.componentRegistry.Register(NewClusterChecksRunnerComponent(r))
	r.componentRegistry.Register(NewOtelAgentGatewayComponent(r))

	// First reconcile creates the FIPS ConfigMap in Step 1.
	_, err := r.reconcileInstance(ctx, ddai)
	require.NoError(t, err)

	cm1 := &corev1.ConfigMap{}
	require.NoError(t, r.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: cmName}, cm1))
	assert.Equal(t, map[string]string{global.FIPSProxyCustomConfigFileName: customCfg}, cm1.Data)

	// Second reconcile keeps the same ConfigMap intact (no delete-recreate flapping).
	_, err = r.reconcileInstance(ctx, ddai)
	require.NoError(t, err)

	cm2 := &corev1.ConfigMap{}
	require.NoError(t, r.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: cmName}, cm2))
	assert.Equal(t, cm1.ResourceVersion, cm2.ResourceVersion)
	assert.Equal(t, map[string]string{global.FIPSProxyCustomConfigFileName: customCfg}, cm2.Data)
}

func TestReconcileInstance_DisabledClusterAgentRBACIsNotRecreated(t *testing.T) {
	ctx := context.Background()
	ns := "datadog"
	name := "dda"

	isRBAC := func(obj client.Object) bool {
		switch obj.(type) {
		case *corev1.ServiceAccount, *rbacv1.Role, *rbacv1.RoleBinding, *rbacv1.ClusterRole, *rbacv1.ClusterRoleBinding:
			return true
		}
		return false
	}

	tests := []struct {
		name     string
		override *v2alpha1.DatadogAgentComponentOverride
	}{
		{
			name:     "disabled",
			override: &v2alpha1.DatadogAgentComponentOverride{Disabled: ptr.To(true)},
		},
		{
			name:     "disabled with createRbac false",
			override: &v2alpha1.DatadogAgentComponentOverride{Disabled: ptr.To(true), CreateRbac: ptr.To(false)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddai := &datadoghqv1alpha1.DatadogAgentInternal{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: "ddai-uid"},
				Spec: v2alpha1.DatadogAgentSpec{
					Global: &v2alpha1.GlobalConfig{
						Credentials: &v2alpha1.DatadogCredentials{APIKey: ptr.To("fake-api-key")},
					},
				},
			}

			var writes []string
			record := func(verb string, obj client.Object) {
				if isRBAC(obj) {
					writes = append(writes, fmt.Sprintf("%s %T %s", verb, obj, obj.GetName()))
				}
			}
			r := newRolloutTestReconciler(false)
			r.scheme = agenttestutils.TestScheme()
			r.platformInfo = kubernetes.NewPlatformInfoFromVersionMaps(&version.Info{GitVersion: "1.32.0"}, nil, nil)
			r.client = fake.NewClientBuilder().WithScheme(r.scheme).WithStatusSubresource(ddai).WithObjects(ddai).
				WithInterceptorFuncs(interceptor.Funcs{
					Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
						record("create", obj)
						return c.Create(ctx, obj, opts...)
					},
					Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
						record("delete", obj)
						return c.Delete(ctx, obj, opts...)
					},
				}).Build()
			r.componentRegistry = NewComponentRegistry(r)
			r.componentRegistry.Register(NewClusterAgentComponent(r))
			r.componentRegistry.Register(NewClusterChecksRunnerComponent(r))
			r.componentRegistry.Register(NewOtelAgentGatewayComponent(r))

			reconcile := func() []string {
				writes = nil
				instance := ddai.DeepCopy()
				defaults.DefaultDatadogAgentSpec(&instance.Spec)
				_, err := r.reconcileInstance(ctx, instance)
				require.NoError(t, err)
				return writes
			}

			dcaRBACName := componentdca.GetClusterAgentRbacResourcesName(ddai)
			dcaServiceAccount := types.NamespacedName{Namespace: ns, Name: constants.GetClusterAgentServiceAccount(name, &ddai.Spec)}

			// The Cluster Agent is enabled: its RBAC is created once and then left alone.
			reconcile()
			require.NoError(t, r.client.Get(ctx, types.NamespacedName{Name: dcaRBACName}, &rbacv1.ClusterRole{}))
			require.NoError(t, r.client.Get(ctx, dcaServiceAccount, &corev1.ServiceAccount{}))
			assert.Empty(t, reconcile())

			// Disabling it removes its RBAC.
			ddai.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
				v2alpha1.ClusterAgentComponentName: tt.override,
			}
			reconcile()
			assert.True(t, apierrors.IsNotFound(r.client.Get(ctx, types.NamespacedName{Name: dcaRBACName}, &rbacv1.ClusterRole{})))
			assert.True(t, apierrors.IsNotFound(r.client.Get(ctx, types.NamespacedName{Name: dcaRBACName}, &rbacv1.ClusterRoleBinding{})))
			assert.True(t, apierrors.IsNotFound(r.client.Get(ctx, dcaServiceAccount, &corev1.ServiceAccount{})))

			// The next reconciles neither recreate nor delete it again.
			assert.Empty(t, reconcile())
			assert.Empty(t, reconcile())

			// The node Agent keeps its own RBAC.
			require.NoError(t, r.client.Get(ctx, types.NamespacedName{Name: componentagent.GetAgentRoleName(ddai)}, &rbacv1.ClusterRole{}))
		})
	}
}
