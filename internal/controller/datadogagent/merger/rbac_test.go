// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package merger

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/kubernetes/rbac"
)

func TestRBACManager_AddPolicyRules(t *testing.T) {
	ns := "bar"
	name := "foo"

	rule1 := rbacv1.PolicyRule{
		Verbs: []string{"POST", "GET"},
		Resources: []string{
			"pods", "deployments",
		},
		APIGroups: []string{"core/v1"},
	}

	role1 := &rbacv1.Role{
		ObjectMeta: v1.ObjectMeta{
			Namespace: ns,
			Name:      "otherrole",
		},
		Rules: []rbacv1.PolicyRule{
			rule1,
		},
	}

	rule2 := rbacv1.PolicyRule{
		Verbs: []string{"POST", "GET"},
		Resources: []string{
			"deploymenrs",
		},
		APIGroups: []string{"app/v1"},
	}

	role2 := &rbacv1.Role{
		ObjectMeta: v1.ObjectMeta{
			Namespace: ns,
			Name:      name + "role",
		},
		Rules: []rbacv1.PolicyRule{
			rule2,
		},
	}

	testScheme := runtime.NewScheme()
	testScheme.AddKnownTypes(v2alpha1.GroupVersion, &v2alpha1.DatadogAgent{})
	storeOptions := &store.StoreOptions{
		Scheme: testScheme,
	}

	owner := &v2alpha1.DatadogAgent{
		ObjectMeta: v1.ObjectMeta{
			Namespace: ns,
			Name:      name,
		},
	}

	type args struct {
		namespace string
		roleName  string
		saName    string
		policies  []rbacv1.PolicyRule
	}
	tests := []struct {
		name         string
		store        *store.Store
		args         args
		wantErr      bool
		validateFunc func(*testing.T, *store.Store)
	}{
		{
			name:  "empty store",
			store: store.NewStore(owner, storeOptions),
			args: args{
				namespace: ns,
				saName:    name + "sa",
				roleName:  name + "role",
				policies: []rbacv1.PolicyRule{
					rule1,
				},
			},
			wantErr: false,
			validateFunc: func(t *testing.T, store *store.Store) {
				if _, found := store.Get(kubernetes.RolesKind, ns, name+"role"); !found {
					t.Errorf("missing Role %s/%s", ns, name+"role")
				}

				if _, found := store.Get(kubernetes.RoleBindingKind, ns, name+"role"); !found {
					t.Errorf("missing RoleBinding %s/%s", ns, name+"role")
				}
			},
		},
		{
			name:  "another Role already exist",
			store: store.NewStore(owner, storeOptions).AddOrUpdateStore(kubernetes.RolesKind, role1),
			args: args{
				namespace: ns,
				saName:    name + "sa",
				roleName:  name + "role",
				policies: []rbacv1.PolicyRule{
					rule1,
				},
			},
			wantErr: false,
			validateFunc: func(t *testing.T, store *store.Store) {
				if _, found := store.Get(kubernetes.RolesKind, ns, name+"role"); !found {
					t.Errorf("missing Role %s/%s", ns, name+"role")
				}

				if _, found := store.Get(kubernetes.RoleBindingKind, ns, name+"role"); !found {
					t.Errorf("missing RoleBinding %s/%s", ns, name+"role")
				}
			},
		},
		{
			name:  "update existing Role",
			store: store.NewStore(owner, storeOptions).AddOrUpdateStore(kubernetes.RolesKind, role2),
			args: args{
				namespace: ns,
				saName:    name + "sa",
				roleName:  name + "role",
				policies: []rbacv1.PolicyRule{
					rule1,
				},
			},
			wantErr: false,
			validateFunc: func(t *testing.T, store *store.Store) {
				obj, found := store.Get(kubernetes.RolesKind, ns, name+"role")
				if !found {
					t.Errorf("missing Role %s/%s", ns, name+"role")
				}
				role, ok := obj.(*rbacv1.Role)
				if !ok || len(role.Rules) != 2 {
					t.Errorf("missing Rule in Role %s/%s", ns, name+"role")
				}

				if _, found := store.Get(kubernetes.RoleBindingKind, ns, name+"role"); !found {
					t.Errorf("missing RoleBinding %s/%s", ns, name+"role")
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewRBACManager(tt.store)
			if err := m.AddPolicyRulesByComponent(tt.args.namespace, tt.args.roleName, tt.args.saName, tt.args.policies, string(v2alpha1.ClusterAgentComponentName)); (err != nil) != tt.wantErr {
				t.Errorf("RBACManager.AddPolicyRulesByComponent() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.validateFunc != nil {
				tt.validateFunc(t, tt.store)
			}
		})
	}
}

func TestRBACManager_AddClusterPolicyRules(t *testing.T) {
	name := "foo"
	ns := "bar"

	rule1 := rbacv1.PolicyRule{
		Verbs: []string{"POST", "GET"},
		Resources: []string{
			"pods", "deployments",
		},
		APIGroups: []string{"core/v1"},
	}

	role1 := &rbacv1.ClusterRole{
		ObjectMeta: v1.ObjectMeta{
			Name: "otherrole",
		},
		Rules: []rbacv1.PolicyRule{
			rule1,
		},
	}

	testScheme := runtime.NewScheme()
	testScheme.AddKnownTypes(v2alpha1.GroupVersion, &v2alpha1.DatadogAgent{})
	storeOptions := &store.StoreOptions{
		Scheme: testScheme,
	}

	owner := &v2alpha1.DatadogAgent{
		ObjectMeta: v1.ObjectMeta{
			Namespace: ns,
			Name:      name,
		},
	}

	type args struct {
		namespace string
		roleName  string
		saName    string
		policies  []rbacv1.PolicyRule
	}
	tests := []struct {
		name         string
		store        *store.Store
		args         args
		wantErr      bool
		validateFunc func(*testing.T, *store.Store)
	}{
		{
			name:  "empty store",
			store: store.NewStore(owner, storeOptions),
			args: args{
				namespace: ns,
				saName:    name + "sa",
				roleName:  name + "role",
				policies: []rbacv1.PolicyRule{
					rule1,
				},
			},
			wantErr: false,
			validateFunc: func(t *testing.T, store *store.Store) {
				if _, found := store.Get(kubernetes.ClusterRolesKind, "", name+"role"); !found {
					t.Errorf("missing ClusterRole %s", name+"role")
				}

				if _, found := store.Get(kubernetes.ClusterRoleBindingKind, "", name+"role"); !found {
					t.Errorf("missing ClusterRoleBinding %s", name+"role")
				}
			},
		},
		{
			name:  "another ClusterRole already exist",
			store: store.NewStore(owner, storeOptions).AddOrUpdateStore(kubernetes.RolesKind, role1),
			args: args{
				namespace: ns,
				saName:    name + "sa",
				roleName:  name + "role",
				policies: []rbacv1.PolicyRule{
					rule1,
				},
			},
			wantErr: false,
			validateFunc: func(t *testing.T, store *store.Store) {
				if _, found := store.Get(kubernetes.ClusterRolesKind, "", name+"role"); !found {
					t.Errorf("missing ClusterRole %s", name+"role")
				}

				if _, found := store.Get(kubernetes.ClusterRoleBindingKind, "", name+"role"); !found {
					t.Errorf("missing ClusterRoleBinding %s", name+"role")
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewRBACManager(tt.store)
			if err := m.AddClusterPolicyRulesByComponent(tt.args.namespace, tt.args.roleName, tt.args.saName, tt.args.policies, string(v2alpha1.ClusterAgentComponentName)); (err != nil) != tt.wantErr {
				t.Errorf("RBACManager.AddClusterPolicyRulesByComponent() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.validateFunc != nil {
				tt.validateFunc(t, tt.store)
			}
		})
	}
}

func TestRBACManager_AddServiceAccountAnnotations(t *testing.T) {
	ns := "bar"
	name := "foo"

	testScheme := runtime.NewScheme()
	testScheme.AddKnownTypes(v2alpha1.GroupVersion, &v2alpha1.DatadogAgent{})
	storeOptions := &store.StoreOptions{
		Scheme: testScheme,
	}

	owner := &v2alpha1.DatadogAgent{
		ObjectMeta: v1.ObjectMeta{
			Namespace: ns,
			Name:      name,
		},
	}

	sa := &corev1.ServiceAccount{
		ObjectMeta: v1.ObjectMeta{
			Namespace: ns,
			Name:      name + "sa",
		},
	}

	testStore := store.NewStore(owner, storeOptions).AddOrUpdateStore(kubernetes.ServiceAccountsKind, sa)

	tests := []struct {
		name         string
		store        *store.Store
		namespace    string
		saName       string
		annotations  map[string]string
		wantErr      bool
		validateFunc func(*testing.T, *store.Store)
	}{
		{
			name:        "empty annotations",
			store:       testStore,
			namespace:   ns,
			saName:      name + "sa",
			annotations: map[string]string{},
			wantErr:     false,
			validateFunc: func(t *testing.T, store *store.Store) {
				obj, found := store.Get(kubernetes.ServiceAccountsKind, ns, name+"sa")
				if !found {
					t.Errorf("missing ServiceAccount %s/%s", ns, name+"sa")
				}
				sa, ok := obj.(*corev1.ServiceAccount)
				if !ok || len(sa.Annotations) != 0 {
					t.Errorf("expected empty annotations, got %v", sa.Annotations)
				}
			},
		},
		{
			name:      "single annotation",
			store:     testStore,
			namespace: ns,
			saName:    name + "sa",
			annotations: map[string]string{
				"key1": "value1",
			},
			wantErr: false,
			validateFunc: func(t *testing.T, store *store.Store) {
				obj, found := store.Get(kubernetes.ServiceAccountsKind, ns, name+"sa")
				if !found {
					t.Errorf("missing ServiceAccount %s/%s", ns, name+"sa")
				}
				sa, ok := obj.(*corev1.ServiceAccount)
				if !ok || sa.Annotations["key1"] != "value1" {
					t.Errorf("expected annotation key1=value1, got %v", sa.Annotations)
				}
			},
		},
		{
			name:      "multiple annotations",
			store:     testStore,
			namespace: ns,
			saName:    name + "sa",
			annotations: map[string]string{
				"key1": "value1",
				"key2": "value2",
			},
			wantErr: false,
			validateFunc: func(t *testing.T, store *store.Store) {
				obj, found := store.Get(kubernetes.ServiceAccountsKind, ns, name+"sa")
				if !found {
					t.Errorf("missing ServiceAccount %s/%s", ns, name+"sa")
				}
				sa, ok := obj.(*corev1.ServiceAccount)
				if !ok || sa.Annotations["key1"] != "value1" || sa.Annotations["key2"] != "value2" {
					t.Errorf("expected annotations key1=value1, key2=value2, got %v", sa.Annotations)
				}
			},
		},
		{
			name: "duplicate annotation keys",
			store: store.NewStore(owner, storeOptions).AddOrUpdateStore(kubernetes.ServiceAccountsKind, &corev1.ServiceAccount{
				ObjectMeta: v1.ObjectMeta{
					Namespace: ns,
					Name:      name + "sa",
					Annotations: map[string]string{
						"key2": "oldValue2",
						"key3": "value3",
					},
				},
			}),
			namespace: ns,
			saName:    name + "sa",
			annotations: map[string]string{
				"key1": "value1",
				"key2": "newValue2",
			},
			wantErr: false,
			validateFunc: func(t *testing.T, store *store.Store) {
				obj, found := store.Get(kubernetes.ServiceAccountsKind, ns, name+"sa")
				if !found {
					t.Errorf("missing ServiceAccount %s/%s", ns, name+"sa")
				}
				sa, ok := obj.(*corev1.ServiceAccount)
				if !ok || sa.Annotations["key1"] != "value1" || sa.Annotations["key2"] != "newValue2" || sa.Annotations["key3"] != "value3" {
					t.Errorf("expected annotations key1=value1, key2=newValue2, key3=value3 got %v", sa.Annotations)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &rbacManagerImpl{
				store: tt.store,
			}
			if err := m.AddServiceAccountAnnotations(tt.namespace, tt.saName, tt.annotations); (err != nil) != tt.wantErr {
				t.Errorf("RBACManager.AddServiceAccountAnnotations() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.validateFunc != nil {
				tt.validateFunc(t, tt.store)
			}
		})
	}
}

func newTestRBACStore(ns, name string) *store.Store {
	testScheme := runtime.NewScheme()
	testScheme.AddKnownTypes(v2alpha1.GroupVersion, &v2alpha1.DatadogAgent{})
	owner := &v2alpha1.DatadogAgent{
		ObjectMeta: v1.ObjectMeta{
			Namespace: ns,
			Name:      name,
		},
	}
	return store.NewStore(owner, &store.StoreOptions{Scheme: testScheme})
}

func TestRBACManager_DeleteByComponent_DeduplicationAndIdempotency(t *testing.T) {
	ns := "datadog"
	comp := string(v2alpha1.ClusterAgentComponentName)
	rule1 := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}
	rule2 := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"nodes"}, Verbs: []string{"list"}}
	roleRef := rbacv1.RoleRef{APIGroup: rbac.RbacAPIGroup, Kind: rbac.ClusterRoleKind, Name: "system:auth-delegator"}

	s := newTestRBACStore(ns, "dda")
	m := NewRBACManager(s)

	// Register the same ServiceAccount, Role, ClusterRole, and standalone CRB twice for the same component.
	require.NoError(t, m.AddServiceAccountByComponent(ns, "dca-sa", comp))
	require.NoError(t, m.AddServiceAccountByComponent(ns, "dca-sa", comp))
	require.NoError(t, m.AddPolicyRulesByComponent(ns, "dca-role", "dca-sa", []rbacv1.PolicyRule{rule1}, comp))
	require.NoError(t, m.AddPolicyRulesByComponent(ns, "dca-role", "dca-sa", []rbacv1.PolicyRule{rule2}, comp))
	require.NoError(t, m.AddClusterPolicyRulesByComponent(ns, "dca-cr", "dca-sa", []rbacv1.PolicyRule{rule1}, comp))
	require.NoError(t, m.AddClusterPolicyRulesByComponent(ns, "dca-cr", "dca-sa", []rbacv1.PolicyRule{rule2}, comp))
	require.NoError(t, m.AddClusterRoleBindingByComponent(ns, "dca-crb", "dca-sa", roleRef, comp))
	require.NoError(t, m.AddClusterRoleBindingByComponent(ns, "dca-crb", "dca-sa", roleRef, comp))

	// First deletion succeeds without duplicate-delete errors.
	require.NoError(t, m.DeleteServiceAccountByComponent(comp))
	require.NoError(t, m.DeleteRoleByComponent(comp))
	require.NoError(t, m.DeleteClusterRoleByComponent(comp))
	require.NoError(t, m.DeleteClusterRoleBindingByComponent(comp))

	_, found := s.Get(kubernetes.ServiceAccountsKind, ns, "dca-sa")
	assert.False(t, found)
	_, found = s.Get(kubernetes.RolesKind, ns, "dca-role")
	assert.False(t, found)
	_, found = s.Get(kubernetes.RoleBindingKind, ns, "dca-role")
	assert.False(t, found)
	_, found = s.Get(kubernetes.ClusterRolesKind, "", "dca-cr")
	assert.False(t, found)
	_, found = s.Get(kubernetes.ClusterRoleBindingKind, "", "dca-cr")
	assert.False(t, found)
	_, found = s.Get(kubernetes.ClusterRoleBindingKind, "", "dca-crb")
	assert.False(t, found)

	// Second deletion is idempotent and returns no error.
	require.NoError(t, m.DeleteServiceAccountByComponent(comp))
	require.NoError(t, m.DeleteRoleByComponent(comp))
	require.NoError(t, m.DeleteClusterRoleByComponent(comp))
	require.NoError(t, m.DeleteClusterRoleBindingByComponent(comp))
}

func TestRBACManager_DeleteRoleByComponent_CrossNamespace(t *testing.T) {
	agentNs := "datadog"
	secretNs := "secrets-ns"
	comp := string(v2alpha1.ClusterAgentComponentName)
	rule := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}

	s := newTestRBACStore(agentNs, "dda")
	m := NewRBACManager(s)

	require.NoError(t, m.AddPolicyRulesByComponent(secretNs, "secret-role", "dca-sa", []rbacv1.PolicyRule{rule}, comp, agentNs))

	_, foundRole := s.Get(kubernetes.RolesKind, secretNs, "secret-role")
	require.True(t, foundRole)
	rbObj, foundRB := s.Get(kubernetes.RoleBindingKind, secretNs, "secret-role")
	require.True(t, foundRB)
	rb := rbObj.(*rbacv1.RoleBinding)
	require.Equal(t, []rbacv1.Subject{{Kind: rbac.ServiceAccountKind, Name: "dca-sa", Namespace: agentNs}}, rb.Subjects)

	require.NoError(t, m.DeleteRoleByComponent(comp))

	_, foundRole = s.Get(kubernetes.RolesKind, secretNs, "secret-role")
	assert.False(t, foundRole)
	_, foundRB = s.Get(kubernetes.RoleBindingKind, secretNs, "secret-role")
	assert.False(t, foundRB)
}

func TestRBACManager_DeleteByComponent_SharedResources(t *testing.T) {
	agentNs := "datadog"
	secretNs := "secrets-ns"
	dcaComp := string(v2alpha1.ClusterAgentComponentName)
	nodeComp := string(v2alpha1.NodeAgentComponentName)
	rule := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}
	roleRef := rbacv1.RoleRef{APIGroup: rbac.RbacAPIGroup, Kind: rbac.ClusterRoleKind, Name: "system:auth-delegator"}

	t.Run("distinct service accounts on shared roles", func(t *testing.T) {
		s := newTestRBACStore(agentNs, "dda")
		m := NewRBACManager(s)

		require.NoError(t, m.AddPolicyRulesByComponent(secretNs, "shared-role", "dca-sa", []rbacv1.PolicyRule{rule}, dcaComp, agentNs))
		require.NoError(t, m.AddPolicyRulesByComponent(secretNs, "shared-role", "node-sa", []rbacv1.PolicyRule{rule}, nodeComp, agentNs))

		require.NoError(t, m.AddClusterPolicyRulesByComponent(agentNs, "shared-cr", "dca-sa", []rbacv1.PolicyRule{rule}, dcaComp))
		require.NoError(t, m.AddClusterPolicyRulesByComponent(agentNs, "shared-cr", "node-sa", []rbacv1.PolicyRule{rule}, nodeComp))

		require.NoError(t, m.AddClusterRoleBindingByComponent(agentNs, "shared-crb", "dca-sa", roleRef, dcaComp))
		require.NoError(t, m.AddClusterRoleBindingByComponent(agentNs, "shared-crb", "node-sa", roleRef, nodeComp))

		// Deleting DCA removes only DCA's subject; shared resources stay for NodeAgent.
		require.NoError(t, m.DeleteRoleByComponent(dcaComp))
		require.NoError(t, m.DeleteClusterRoleByComponent(dcaComp))
		require.NoError(t, m.DeleteClusterRoleBindingByComponent(dcaComp))

		_, found := s.Get(kubernetes.RolesKind, secretNs, "shared-role")
		assert.True(t, found)
		rbObj, found := s.Get(kubernetes.RoleBindingKind, secretNs, "shared-role")
		require.True(t, found)
		assert.Equal(t, []rbacv1.Subject{{Kind: rbac.ServiceAccountKind, Name: "node-sa", Namespace: agentNs}}, rbObj.(*rbacv1.RoleBinding).Subjects)

		_, found = s.Get(kubernetes.ClusterRolesKind, "", "shared-cr")
		assert.True(t, found)
		crbObj, found := s.Get(kubernetes.ClusterRoleBindingKind, "", "shared-cr")
		require.True(t, found)
		assert.Equal(t, []rbacv1.Subject{{Kind: rbac.ServiceAccountKind, Name: "node-sa", Namespace: agentNs}}, crbObj.(*rbacv1.ClusterRoleBinding).Subjects)

		standaloneCRBObj, found := s.Get(kubernetes.ClusterRoleBindingKind, "", "shared-crb")
		require.True(t, found)
		assert.Equal(t, []rbacv1.Subject{{Kind: rbac.ServiceAccountKind, Name: "node-sa", Namespace: agentNs}}, standaloneCRBObj.(*rbacv1.ClusterRoleBinding).Subjects)

		// Deleting NodeAgent removes the shared resources completely.
		require.NoError(t, m.DeleteRoleByComponent(nodeComp))
		require.NoError(t, m.DeleteClusterRoleByComponent(nodeComp))
		require.NoError(t, m.DeleteClusterRoleBindingByComponent(nodeComp))

		_, found = s.Get(kubernetes.RolesKind, secretNs, "shared-role")
		assert.False(t, found)
		_, found = s.Get(kubernetes.RoleBindingKind, secretNs, "shared-role")
		assert.False(t, found)
		_, found = s.Get(kubernetes.ClusterRolesKind, "", "shared-cr")
		assert.False(t, found)
		_, found = s.Get(kubernetes.ClusterRoleBindingKind, "", "shared-cr")
		assert.False(t, found)
		_, found = s.Get(kubernetes.ClusterRoleBindingKind, "", "shared-crb")
		assert.False(t, found)
	})

	t.Run("same service account shared by two components", func(t *testing.T) {
		s := newTestRBACStore(agentNs, "dda")
		m := NewRBACManager(s)

		require.NoError(t, m.AddServiceAccountByComponent(agentNs, "shared-sa", dcaComp))
		require.NoError(t, m.AddServiceAccountByComponent(agentNs, "shared-sa", nodeComp))
		require.NoError(t, m.AddClusterPolicyRulesByComponent(agentNs, "shared-cr", "shared-sa", []rbacv1.PolicyRule{rule}, dcaComp))
		require.NoError(t, m.AddClusterPolicyRulesByComponent(agentNs, "shared-cr", "shared-sa", []rbacv1.PolicyRule{rule}, nodeComp))

		// Deleting DCA keeps both the SA and the subject in the shared CRB because NodeAgent still uses it.
		require.NoError(t, m.DeleteServiceAccountByComponent(dcaComp))
		require.NoError(t, m.DeleteClusterRoleByComponent(dcaComp))

		_, found := s.Get(kubernetes.ServiceAccountsKind, agentNs, "shared-sa")
		assert.True(t, found)
		crbObj, found := s.Get(kubernetes.ClusterRoleBindingKind, "", "shared-cr")
		require.True(t, found)
		assert.Equal(t, []rbacv1.Subject{{Kind: rbac.ServiceAccountKind, Name: "shared-sa", Namespace: agentNs}}, crbObj.(*rbacv1.ClusterRoleBinding).Subjects)

		// Deleting NodeAgent removes both the SA and the shared ClusterRole/CRB.
		require.NoError(t, m.DeleteServiceAccountByComponent(nodeComp))
		require.NoError(t, m.DeleteClusterRoleByComponent(nodeComp))

		_, found = s.Get(kubernetes.ServiceAccountsKind, agentNs, "shared-sa")
		assert.False(t, found)
		_, found = s.Get(kubernetes.ClusterRolesKind, "", "shared-cr")
		assert.False(t, found)
		_, found = s.Get(kubernetes.ClusterRoleBindingKind, "", "shared-cr")
		assert.False(t, found)
	})
}

func TestRBACManager_AddExternalClusterPolicyRules_UntouchedByComponentDelete(t *testing.T) {
	s := newTestRBACStore("datadog", "dda")
	m := NewRBACManager(s)
	rule := rbacv1.PolicyRule{APIGroups: []string{"external.metrics.k8s.io"}, Resources: []string{"*"}, Verbs: []string{"get", "list", "watch"}}

	require.NoError(t, m.AddExternalClusterPolicyRules("kube-system", "external-metrics-reader", "horizontal-pod-autoscaler", []rbacv1.PolicyRule{rule}))
	require.NoError(t, m.DeleteClusterRoleByComponent(string(v2alpha1.ClusterAgentComponentName)))

	_, foundCR := s.Get(kubernetes.ClusterRolesKind, "", "external-metrics-reader")
	assert.True(t, foundCR)
	_, foundCRB := s.Get(kubernetes.ClusterRoleBindingKind, "", "external-metrics-reader")
	assert.True(t, foundCRB)
}
