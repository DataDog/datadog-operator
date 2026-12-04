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

	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/kubernetes/rbac"
)

// RBACManager use to manage RBAC resources.
type RBACManager interface {
	AddServiceAccount(namespace string, name string) error
	AddServiceAccountByComponent(namespace, name, component string) error
	AddServiceAccountAnnotations(namespace string, name string, annotations map[string]string) error
	AddPolicyRules(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, saNamespace ...string) error
	AddPolicyRulesByComponent(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, component string, saNamespace ...string) error
	AddRoleBinding(roleNamespace, roleName, saNamespace, saName string, roleRef rbacv1.RoleRef) error
	AddClusterPolicyRules(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule) error
	AddClusterPolicyRulesByComponent(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, component string) error
	AddClusterRoleBinding(namespace string, name string, saName string, roleRef rbacv1.RoleRef) error
	AddClusterRoleBindingByComponent(namespace string, name string, saName string, roleRef rbacv1.RoleRef, component string) error
	DeleteServiceAccountByComponent(component string) error
	DeleteRoleByComponent(component string) error
	DeleteClusterRoleByComponent(component string) error
	DeleteClusterRoleBindingByComponent(component string) error
}

// NewRBACManager return new RBACManager instance
func NewRBACManager(store store.StoreClient) RBACManager {
	manager := &rbacManagerImpl{
		store:                        store,
		serviceAccountComponents:     make(map[types.NamespacedName]map[string]struct{}),
		roleComponents:               make(map[types.NamespacedName]map[string]map[saSubject]struct{}),
		clusterRoleComponents:        make(map[string]map[string]map[saSubject]struct{}),
		clusterRoleBindingComponents: make(map[string]map[string]map[saSubject]struct{}),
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

	serviceAccountComponents     map[types.NamespacedName]map[string]struct{}
	roleComponents               map[types.NamespacedName]map[string]map[saSubject]struct{}
	clusterRoleComponents        map[string]map[string]map[saSubject]struct{}
	clusterRoleBindingComponents map[string]map[string]map[saSubject]struct{}
}

func recordComponentSubject[K comparable](m map[K]map[string]map[saSubject]struct{}, key K, component string, subject saSubject) {
	if m[key] == nil {
		m[key] = make(map[string]map[saSubject]struct{})
	}
	if m[key][component] == nil {
		m[key][component] = make(map[saSubject]struct{})
	}
	m[key][component][subject] = struct{}{}
}

// subjectsToRemove returns the subjects previously registered by a removed component
// that are no longer referenced by any remaining component.
func subjectsToRemove(removed map[saSubject]struct{}, remaining map[string]map[saSubject]struct{}) map[saSubject]struct{} {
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

// AddServiceAccount use to create a ServiceAccount
func (m *rbacManagerImpl) AddServiceAccount(namespace string, name string) error {
	obj, _ := m.store.GetOrCreate(kubernetes.ServiceAccountsKind, namespace, name)
	sa, ok := obj.(*corev1.ServiceAccount)
	if !ok {
		return fmt.Errorf("unable to get from the store the ServiceAccount %s/%s", namespace, name)
	}

	return m.store.AddOrUpdate(kubernetes.ServiceAccountsKind, sa)
}

// AddServiceAccountByComponent is used to create a ServiceAccount and associate it with a component
func (m *rbacManagerImpl) AddServiceAccountByComponent(namespace, name, component string) error {
	if err := m.AddServiceAccount(namespace, name); err != nil {
		return err
	}
	if m.serviceAccountComponents == nil {
		m.serviceAccountComponents = make(map[types.NamespacedName]map[string]struct{})
	}
	key := types.NamespacedName{Namespace: namespace, Name: name}
	if m.serviceAccountComponents[key] == nil {
		m.serviceAccountComponents[key] = make(map[string]struct{})
	}
	m.serviceAccountComponents[key][component] = struct{}{}
	return nil
}

// DeleteServiceAccount use to remove a ServiceAccount from the store
func (m *rbacManagerImpl) DeleteServiceAccount(namespace string, name string) error {
	found := m.store.Delete(kubernetes.ServiceAccountsKind, namespace, name)
	if !found {
		return fmt.Errorf("unable to delete ServiceAccount from the store because it was not found: %s/%s", namespace, name)
	}
	return nil
}

func (m *rbacManagerImpl) DeleteServiceAccountByComponent(component string) error {
	var errs []error
	for key, comps := range m.serviceAccountComponents {
		if _, ok := comps[component]; !ok {
			continue
		}
		delete(comps, component)
		if len(comps) == 0 {
			delete(m.serviceAccountComponents, key)
			errs = append(errs, m.DeleteServiceAccount(key.Namespace, key.Name))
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

// AddPolicyRules is used to add PolicyRules to a Role. It also creates the RoleBinding.
func (m *rbacManagerImpl) AddPolicyRules(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, saNamespace ...string) error {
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

	return m.AddRoleBinding(namespace, roleName, targetSaNamespace, saName, roleRef)
}

// AddPolicyRulesByComponent is used to add PolicyRules to a Role, create a RoleBinding, and associate them with a component
func (m *rbacManagerImpl) AddPolicyRulesByComponent(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, component string, saNamespace ...string) error {
	if err := m.AddPolicyRules(namespace, roleName, saName, policies, saNamespace...); err != nil {
		return err
	}
	targetSaNamespace := namespace
	if len(saNamespace) > 0 {
		targetSaNamespace = saNamespace[0]
	}
	if m.roleComponents == nil {
		m.roleComponents = make(map[types.NamespacedName]map[string]map[saSubject]struct{})
	}
	recordComponentSubject(m.roleComponents, types.NamespacedName{Namespace: namespace, Name: roleName}, component, saSubject{namespace: targetSaNamespace, name: saName})
	return nil
}

// DeleteRole is used to delete a Role and RoleBinding.
func (m *rbacManagerImpl) DeleteRole(namespace string, roleName string) error {
	found := m.store.Delete(kubernetes.RolesKind, namespace, roleName)
	if !found {
		return fmt.Errorf("unable to delete Role from the store because it was not found: %s/%s", namespace, roleName)
	}

	found = m.store.Delete(kubernetes.RoleBindingKind, namespace, roleName)
	if !found {
		return fmt.Errorf("unable to delete RoleBinding from the store because it was not found: %s/%s", namespace, roleName)
	}
	return nil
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

func (m *rbacManagerImpl) DeleteRoleByComponent(component string) error {
	var errs []error
	for key, comps := range m.roleComponents {
		removedSubs, ok := comps[component]
		if !ok {
			continue
		}
		delete(comps, component)
		if len(comps) == 0 {
			delete(m.roleComponents, key)
			errs = append(errs, m.DeleteRole(key.Namespace, key.Name))
		} else {
			errs = append(errs, m.removeRoleBindingSubjects(key.Namespace, key.Name, subjectsToRemove(removedSubs, comps)))
		}
	}
	return errors.NewAggregate(errs)
}

// AddClusterPolicyRules use to add PolicyRules to a ClusterRole. It also create the ClusterRoleBinding.
func (m *rbacManagerImpl) AddClusterPolicyRules(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule) error {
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
	return m.AddClusterRoleBinding(namespace, roleName, saName, roleRef)
}

// AddClusterPolicyRulesByComponent use to add PolicyRules to a ClusterRole. It also create the ClusterRoleBinding.
func (m *rbacManagerImpl) AddClusterPolicyRulesByComponent(namespace string, roleName string, saName string, policies []rbacv1.PolicyRule, component string) error {
	if err := m.AddClusterPolicyRules(namespace, roleName, saName, policies); err != nil {
		return err
	}
	if m.clusterRoleComponents == nil {
		m.clusterRoleComponents = make(map[string]map[string]map[saSubject]struct{})
	}
	recordComponentSubject(m.clusterRoleComponents, roleName, component, saSubject{namespace: namespace, name: saName})
	return nil
}

// DeleteClusterRole is used to delete a ClusterRole and ClusterRoleBinding.
func (m *rbacManagerImpl) DeleteClusterRole(roleName string) error {
	found := m.store.Delete(kubernetes.ClusterRolesKind, "", roleName)
	if !found {
		return fmt.Errorf("unable to delete ClusterRole from the store because it was not found: %s/%s", "", roleName)
	}

	found = m.store.Delete(kubernetes.ClusterRoleBindingKind, "", roleName)
	if !found {
		return fmt.Errorf("unable to delete ClusterRoleBinding from the store because it was not found: %s/%s", "", roleName)
	}

	return nil
}

func (m *rbacManagerImpl) DeleteClusterRoleBinding(roleName string) error {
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

func (m *rbacManagerImpl) DeleteClusterRoleByComponent(component string) error {
	var errs []error
	for roleName, comps := range m.clusterRoleComponents {
		removedSubs, ok := comps[component]
		if !ok {
			continue
		}
		delete(comps, component)
		if len(comps) == 0 {
			delete(m.clusterRoleComponents, roleName)
			errs = append(errs, m.DeleteClusterRole(roleName))
		} else {
			errs = append(errs, m.removeClusterRoleBindingSubjects(roleName, subjectsToRemove(removedSubs, comps)))
		}
	}
	return errors.NewAggregate(errs)
}

// AddRoleBinding is used to create a standalone RoleBinding.
func (m *rbacManagerImpl) AddRoleBinding(roleNamespace, roleName, saNamespace, saName string, roleRef rbacv1.RoleRef) error {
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

// AddClusterRoleBinding is used to create a standalone ClusterRoleBinding.
func (m *rbacManagerImpl) AddClusterRoleBinding(namespace string, roleName string, saName string, roleRef rbacv1.RoleRef) error {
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
func (m *rbacManagerImpl) AddClusterRoleBindingByComponent(namespace string, roleName string, saName string, roleRef rbacv1.RoleRef, component string) error {
	if err := m.AddClusterRoleBinding(namespace, roleName, saName, roleRef); err != nil {
		return err
	}
	if m.clusterRoleBindingComponents == nil {
		m.clusterRoleBindingComponents = make(map[string]map[string]map[saSubject]struct{})
	}
	recordComponentSubject(m.clusterRoleBindingComponents, roleName, component, saSubject{namespace: namespace, name: saName})
	return nil
}

func (m *rbacManagerImpl) DeleteClusterRoleBindingByComponent(component string) error {
	var errs []error
	for roleName, comps := range m.clusterRoleBindingComponents {
		removedSubs, ok := comps[component]
		if !ok {
			continue
		}
		delete(comps, component)
		if len(comps) == 0 {
			delete(m.clusterRoleBindingComponents, roleName)
			errs = append(errs, m.DeleteClusterRoleBinding(roleName))
		} else {
			errs = append(errs, m.removeClusterRoleBindingSubjects(roleName, subjectsToRemove(removedSubs, comps)))
		}
	}
	return errors.NewAggregate(errs)
}
