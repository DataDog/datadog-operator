// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package merger

import (
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/errors"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/kubernetes/rbac"
)

// RBACManager use to manage RBAC resources.
type RBACManager interface {
	AddServiceAccountByComponent(component v2alpha1.ComponentName, namespace, name string) error
	AddServiceAccountAnnotations(namespace string, name string, annotations map[string]string) error
	AddPolicyRulesByComponent(component v2alpha1.ComponentName, namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, saNamespace ...string) error
	AddClusterPolicyRulesByComponent(component v2alpha1.ComponentName, namespace string, roleName string, saName string, policies []rbacv1.PolicyRule) error
	// AddExternalClusterPolicyRules adds PolicyRules to a ClusterRole and ClusterRoleBinding
	// for a non-Datadog ServiceAccount (for example, kube-system/horizontal-pod-autoscaler).
	// Resources added through this method are not associated with a Datadog component and are
	// therefore not affected by component createRbac overrides.
	AddExternalClusterPolicyRules(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule) error
	AddClusterRoleBindingByComponent(component v2alpha1.ComponentName, namespace string, name string, saName string, roleRef rbacv1.RoleRef) error
	DeleteRBACByComponent(component v2alpha1.ComponentName) error
}

// NewRBACManager return new RBACManager instance
func NewRBACManager(store store.StoreClient) RBACManager {
	manager := &rbacManagerImpl{
		store:                        store,
		serviceAccountComponents:     make(map[types.NamespacedName]map[v2alpha1.ComponentName]struct{}),
		roleComponents:               make(map[types.NamespacedName]map[v2alpha1.ComponentName]map[saSubject]struct{}),
		clusterRoleComponents:        make(map[string]map[v2alpha1.ComponentName]map[saSubject]struct{}),
		clusterRoleBindingComponents: make(map[string]map[v2alpha1.ComponentName]map[saSubject]struct{}),
	}
	return manager
}

type saSubject struct {
	namespace string
	name      string
}

// rbacManagerImpl use to manage RBAC resources.
type rbacManagerImpl struct {
	store store.StoreClient

	serviceAccountComponents     map[types.NamespacedName]map[v2alpha1.ComponentName]struct{}
	roleComponents               map[types.NamespacedName]map[v2alpha1.ComponentName]map[saSubject]struct{}
	clusterRoleComponents        map[string]map[v2alpha1.ComponentName]map[saSubject]struct{}
	clusterRoleBindingComponents map[string]map[v2alpha1.ComponentName]map[saSubject]struct{}
}

func recordComponentSubject[K comparable](m map[K]map[v2alpha1.ComponentName]map[saSubject]struct{}, key K, component v2alpha1.ComponentName, subject saSubject) {
	if m[key] == nil {
		m[key] = make(map[v2alpha1.ComponentName]map[saSubject]struct{})
	}
	if m[key][component] == nil {
		m[key][component] = make(map[saSubject]struct{})
	}
	m[key][component][subject] = struct{}{}
}

// subjectsToRemove returns the subjects previously registered by a removed component
// that are no longer referenced by any remaining component.
func subjectsToRemove(removed map[saSubject]struct{}, remaining map[v2alpha1.ComponentName]map[saSubject]struct{}) map[saSubject]struct{} {
	toRemove := make(map[saSubject]struct{})
	for sub := range removed {
		stillUsed := false
		for _, otherSubs := range remaining {
			if _, ok := otherSubs[sub]; ok {
				stillUsed = true
				break
			}
		}
		if !stillUsed {
			toRemove[sub] = struct{}{}
		}
	}
	return toRemove
}

func filterSubjects(subjects []rbacv1.Subject, toRemove map[saSubject]struct{}) []rbacv1.Subject {
	filtered := make([]rbacv1.Subject, 0, len(subjects))
	for _, sub := range subjects {
		if sub.Kind == rbac.ServiceAccountKind {
			if _, drop := toRemove[saSubject{namespace: sub.Namespace, name: sub.Name}]; drop {
				continue
			}
		}
		filtered = append(filtered, sub)
	}
	return filtered
}

func deleteComponentResource[K comparable](
	m map[K]map[v2alpha1.ComponentName]map[saSubject]struct{},
	component v2alpha1.ComponentName,
	deleteAll func(K) error,
	trimSubjects func(K, map[saSubject]struct{}) error,
) error {
	var errs []error
	for key, comps := range m {
		removedSubs, ok := comps[component]
		if !ok {
			continue
		}
		delete(comps, component)
		if len(comps) == 0 {
			delete(m, key)
			errs = append(errs, deleteAll(key))
		} else {
			errs = append(errs, trimSubjects(key, subjectsToRemove(removedSubs, comps)))
		}
	}
	return errors.NewAggregate(errs)
}

// DeleteRBACByComponent deletes or trims all RBAC resources (ServiceAccounts, Roles,
// ClusterRoles, and ClusterRoleBindings) associated with a component.
func (m *rbacManagerImpl) DeleteRBACByComponent(component v2alpha1.ComponentName) error {
	return errors.NewAggregate([]error{
		m.deleteServiceAccountByComponent(component),
		m.deleteRoleByComponent(component),
		m.deleteClusterRoleByComponent(component),
		m.deleteClusterRoleBindingByComponent(component),
	})
}

// addServiceAccount is used to create a ServiceAccount.
func (m *rbacManagerImpl) addServiceAccount(namespace string, name string) error {
	obj, _ := m.store.GetOrCreate(kubernetes.ServiceAccountsKind, namespace, name)
	sa, ok := obj.(*corev1.ServiceAccount)
	if !ok {
		return fmt.Errorf("unable to get from the store the ServiceAccount %s/%s", namespace, name)
	}

	return m.store.AddOrUpdate(kubernetes.ServiceAccountsKind, sa)
}

// AddServiceAccountByComponent is used to create a ServiceAccount and associate it with a component
func (m *rbacManagerImpl) AddServiceAccountByComponent(component v2alpha1.ComponentName, namespace, name string) error {
	if err := m.addServiceAccount(namespace, name); err != nil {
		return err
	}
	if m.serviceAccountComponents == nil {
		m.serviceAccountComponents = make(map[types.NamespacedName]map[v2alpha1.ComponentName]struct{})
	}
	key := types.NamespacedName{Namespace: namespace, Name: name}
	if m.serviceAccountComponents[key] == nil {
		m.serviceAccountComponents[key] = make(map[v2alpha1.ComponentName]struct{})
	}
	m.serviceAccountComponents[key][component] = struct{}{}
	return nil
}

// deleteServiceAccount is used to remove a ServiceAccount from the store.
func (m *rbacManagerImpl) deleteServiceAccount(namespace string, name string) error {
	found := m.store.Delete(kubernetes.ServiceAccountsKind, namespace, name)
	if !found {
		return fmt.Errorf("unable to delete ServiceAccount from the store because it was not found: %s/%s", namespace, name)
	}
	return nil
}

func (m *rbacManagerImpl) deleteServiceAccountByComponent(component v2alpha1.ComponentName) error {
	var errs []error
	for key, comps := range m.serviceAccountComponents {
		if _, ok := comps[component]; !ok {
			continue
		}
		delete(comps, component)
		if len(comps) == 0 {
			delete(m.serviceAccountComponents, key)
			errs = append(errs, m.deleteServiceAccount(key.Namespace, key.Name))
		}
	}
	return errors.NewAggregate(errs)
}

// AddServiceAccountAnnotations updates the annotations for an existing ServiceAccount.
func (m *rbacManagerImpl) AddServiceAccountAnnotations(namespace, saName string, annotations map[string]string) error {
	obj, _ := m.store.Get(kubernetes.ServiceAccountsKind, namespace, saName)
	sa, ok := obj.(*corev1.ServiceAccount)
	if !ok {
		return fmt.Errorf("unable to get from the store the ServiceAccount %s/%s", namespace, saName)
	}
	if sa.Annotations == nil {
		sa.Annotations = make(map[string]string)
	}
	maps.Copy(sa.Annotations, annotations)
	return m.store.AddOrUpdate(kubernetes.ServiceAccountsKind, sa)
}

// addPolicyRules is used to add PolicyRules to a Role. It also creates the RoleBinding.
func (m *rbacManagerImpl) addPolicyRules(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, saNamespace ...string) error {
	obj, _ := m.store.GetOrCreate(kubernetes.RolesKind, namespace, roleName)
	role, ok := obj.(*rbacv1.Role)
	if !ok {
		return fmt.Errorf("unable to get from the store the Role %s/%s", namespace, roleName)
	}
	role.Rules = append(role.Rules, policies...)

	if err := m.store.AddOrUpdate(kubernetes.RolesKind, role); err != nil {
		return err
	}

	roleRef := rbacv1.RoleRef{
		APIGroup: rbac.RbacAPIGroup,
		Kind:     rbac.RoleKind,
		Name:     roleName,
	}

	// If saNamespace is not provided, defaults to using role namespace.
	targetSaNamespace := namespace
	if len(saNamespace) > 0 {
		targetSaNamespace = saNamespace[0]
	}

	return m.addRoleBinding(namespace, roleName, targetSaNamespace, saName, roleRef)
}

// AddPolicyRulesByComponent is used to add PolicyRules to a Role, create a RoleBinding, and associate them with a component.
// Note: when multiple components share the same Role name, rules are merged onto the shared Role and are assumed identical across sharing components.
func (m *rbacManagerImpl) AddPolicyRulesByComponent(component v2alpha1.ComponentName, namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, saNamespace ...string) error {
	if err := m.addPolicyRules(namespace, roleName, saName, policies, saNamespace...); err != nil {
		return err
	}
	targetSaNamespace := namespace
	if len(saNamespace) > 0 {
		targetSaNamespace = saNamespace[0]
	}
	if m.roleComponents == nil {
		m.roleComponents = make(map[types.NamespacedName]map[v2alpha1.ComponentName]map[saSubject]struct{})
	}
	recordComponentSubject(m.roleComponents, types.NamespacedName{Namespace: namespace, Name: roleName}, component, saSubject{namespace: targetSaNamespace, name: saName})
	return nil
}

// deleteRole is used to delete a Role and RoleBinding.
func (m *rbacManagerImpl) deleteRole(namespace string, roleName string) error {
	var errs []error
	if !m.store.Delete(kubernetes.RolesKind, namespace, roleName) {
		errs = append(errs, fmt.Errorf("unable to delete Role from the store because it was not found: %s/%s", namespace, roleName))
	}

	if !m.store.Delete(kubernetes.RoleBindingKind, namespace, roleName) {
		errs = append(errs, fmt.Errorf("unable to delete RoleBinding from the store because it was not found: %s/%s", namespace, roleName))
	}
	return errors.NewAggregate(errs)
}

func (m *rbacManagerImpl) removeRoleBindingSubjects(roleNamespace, roleName string, toRemove map[saSubject]struct{}) error {
	if len(toRemove) == 0 {
		return nil
	}
	obj, found := m.store.Get(kubernetes.RoleBindingKind, roleNamespace, roleName)
	if !found {
		return fmt.Errorf("unable to get from the store the RoleBinding %s/%s", roleNamespace, roleName)
	}
	roleBinding, ok := obj.(*rbacv1.RoleBinding)
	if !ok {
		return fmt.Errorf("unable to get from the store the RoleBinding %s/%s", roleNamespace, roleName)
	}
	roleBinding.Subjects = filterSubjects(roleBinding.Subjects, toRemove)
	return m.store.AddOrUpdate(kubernetes.RoleBindingKind, roleBinding)
}

func (m *rbacManagerImpl) deleteRoleByComponent(component v2alpha1.ComponentName) error {
	return deleteComponentResource(
		m.roleComponents,
		component,
		func(key types.NamespacedName) error { return m.deleteRole(key.Namespace, key.Name) },
		func(key types.NamespacedName, toRemove map[saSubject]struct{}) error {
			return m.removeRoleBindingSubjects(key.Namespace, key.Name, toRemove)
		},
	)
}

// addClusterPolicyRules is used to add PolicyRules to a ClusterRole. It also creates the ClusterRoleBinding.
func (m *rbacManagerImpl) addClusterPolicyRules(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule) error {
	obj, _ := m.store.GetOrCreate(kubernetes.ClusterRolesKind, "", roleName)
	clusterRole, ok := obj.(*rbacv1.ClusterRole)
	if !ok {
		return fmt.Errorf("unable to get from the store the ClusterRole %s", roleName)
	}

	clusterRole.Rules = append(clusterRole.Rules, policies...)

	if err := m.store.AddOrUpdate(kubernetes.ClusterRolesKind, clusterRole); err != nil {
		return err
	}

	roleRef := rbacv1.RoleRef{
		APIGroup: rbac.RbacAPIGroup,
		Kind:     rbac.ClusterRoleKind,
		Name:     roleName,
	}
	return m.addClusterRoleBinding(namespace, roleName, saName, roleRef)
}

// AddExternalClusterPolicyRules adds PolicyRules to a ClusterRole and ClusterRoleBinding
// for a non-Datadog ServiceAccount not owned by any Datadog component.
// roleName must be distinct from any component-owned ClusterRole name.
func (m *rbacManagerImpl) AddExternalClusterPolicyRules(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule) error {
	return m.addClusterPolicyRules(namespace, roleName, saName, policies)
}

// AddClusterPolicyRulesByComponent is used to add PolicyRules to a ClusterRole, create a ClusterRoleBinding, and associate them with a component.
// Note: when multiple components share the same ClusterRole name, rules are merged onto the shared ClusterRole and are assumed identical across sharing components.
func (m *rbacManagerImpl) AddClusterPolicyRulesByComponent(component v2alpha1.ComponentName, namespace string, roleName string, saName string, policies []rbacv1.PolicyRule) error {
	if err := m.addClusterPolicyRules(namespace, roleName, saName, policies); err != nil {
		return err
	}
	if m.clusterRoleComponents == nil {
		m.clusterRoleComponents = make(map[string]map[v2alpha1.ComponentName]map[saSubject]struct{})
	}
	recordComponentSubject(m.clusterRoleComponents, roleName, component, saSubject{namespace: namespace, name: saName})
	return nil
}

// deleteClusterRole is used to delete a ClusterRole and ClusterRoleBinding.
func (m *rbacManagerImpl) deleteClusterRole(roleName string) error {
	var errs []error
	if !m.store.Delete(kubernetes.ClusterRolesKind, "", roleName) {
		errs = append(errs, fmt.Errorf("unable to delete ClusterRole from the store because it was not found: %s/%s", "", roleName))
	}

	if !m.store.Delete(kubernetes.ClusterRoleBindingKind, "", roleName) {
		errs = append(errs, fmt.Errorf("unable to delete ClusterRoleBinding from the store because it was not found: %s/%s", "", roleName))
	}

	return errors.NewAggregate(errs)
}

func (m *rbacManagerImpl) deleteClusterRoleBinding(roleName string) error {
	found := m.store.Delete(kubernetes.ClusterRoleBindingKind, "", roleName)
	if !found {
		return fmt.Errorf("unable to delete ClusterRoleBinding from the store because it was not found: %s/%s", "", roleName)
	}

	return nil
}

func (m *rbacManagerImpl) removeClusterRoleBindingSubjects(roleName string, toRemove map[saSubject]struct{}) error {
	if len(toRemove) == 0 {
		return nil
	}
	obj, found := m.store.Get(kubernetes.ClusterRoleBindingKind, "", roleName)
	if !found {
		return fmt.Errorf("unable to get from the store the ClusterRoleBinding %s", roleName)
	}
	clusterRoleBinding, ok := obj.(*rbacv1.ClusterRoleBinding)
	if !ok {
		return fmt.Errorf("unable to get from the store the ClusterRoleBinding %s", roleName)
	}
	clusterRoleBinding.Subjects = filterSubjects(clusterRoleBinding.Subjects, toRemove)
	return m.store.AddOrUpdate(kubernetes.ClusterRoleBindingKind, clusterRoleBinding)
}

func (m *rbacManagerImpl) deleteClusterRoleByComponent(component v2alpha1.ComponentName) error {
	return deleteComponentResource(
		m.clusterRoleComponents,
		component,
		m.deleteClusterRole,
		m.removeClusterRoleBindingSubjects,
	)
}

// addRoleBinding is used to create a standalone RoleBinding.
func (m *rbacManagerImpl) addRoleBinding(roleNamespace, roleName, saNamespace, saName string, roleRef rbacv1.RoleRef) error {
	bindingObj, _ := m.store.GetOrCreate(kubernetes.RoleBindingKind, roleNamespace, roleName)
	roleBinding, ok := bindingObj.(*rbacv1.RoleBinding)
	if !ok {
		return fmt.Errorf("unable to get from the store the RoleBinding %s/%s", roleNamespace, roleName)
	}

	roleBinding.RoleRef = roleRef
	found := false
	for _, sub := range roleBinding.Subjects {
		if sub.Namespace == saNamespace && sub.Name == saName && sub.Kind == rbac.ServiceAccountKind {
			found = true
			break
		}
	}
	if !found {
		roleBinding.Subjects = append(roleBinding.Subjects, rbacv1.Subject{
			Kind:      rbac.ServiceAccountKind,
			Name:      saName,
			Namespace: saNamespace,
		})
	}
	if err := m.store.AddOrUpdate(kubernetes.RoleBindingKind, roleBinding); err != nil {
		return err
	}

	return nil
}

// addClusterRoleBinding is used to create a standalone ClusterRoleBinding.
func (m *rbacManagerImpl) addClusterRoleBinding(namespace string, roleName string, saName string, roleRef rbacv1.RoleRef) error {
	bindingObj, _ := m.store.GetOrCreate(kubernetes.ClusterRoleBindingKind, "", roleName)
	clusterRoleBinding, ok := bindingObj.(*rbacv1.ClusterRoleBinding)
	if !ok {
		return fmt.Errorf("unable to get from the store the ClusterRoleBinding %s", roleName)
	}

	clusterRoleBinding.RoleRef = roleRef
	found := false
	for _, sub := range clusterRoleBinding.Subjects {
		if sub.Namespace == namespace && sub.Name == saName && sub.Kind == rbac.ServiceAccountKind {
			found = true
			break
		}
	}
	if !found {
		clusterRoleBinding.Subjects = append(clusterRoleBinding.Subjects, rbacv1.Subject{
			Kind:      rbac.ServiceAccountKind,
			Name:      saName,
			Namespace: namespace,
		})
	}
	if err := m.store.AddOrUpdate(kubernetes.ClusterRoleBindingKind, clusterRoleBinding); err != nil {
		return err
	}

	return nil
}

// AddClusterRoleBindingByComponent is used to create a standalone ClusterRoleBinding and associate it with a component.
// roleName must be distinct from any ClusterRole name registered via AddClusterPolicyRulesByComponent.
func (m *rbacManagerImpl) AddClusterRoleBindingByComponent(component v2alpha1.ComponentName, namespace string, roleName string, saName string, roleRef rbacv1.RoleRef) error {
	if err := m.addClusterRoleBinding(namespace, roleName, saName, roleRef); err != nil {
		return err
	}
	if m.clusterRoleBindingComponents == nil {
		m.clusterRoleBindingComponents = make(map[string]map[v2alpha1.ComponentName]map[saSubject]struct{})
	}
	recordComponentSubject(m.clusterRoleBindingComponents, roleName, component, saSubject{namespace: namespace, name: saName})
	return nil
}

func (m *rbacManagerImpl) deleteClusterRoleBindingByComponent(component v2alpha1.ComponentName) error {
	return deleteComponentResource(
		m.clusterRoleBindingComponents,
		component,
		m.deleteClusterRoleBinding,
		m.removeClusterRoleBindingSubjects,
	)
}
