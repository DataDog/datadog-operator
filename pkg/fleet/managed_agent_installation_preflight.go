// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

const existingInstallationErrorCode = "existing_installation"

type managedOperationError struct {
	code  string
	msg   string
	cause error
}

func (e *managedOperationError) Error() string     { return e.msg }
func (e *managedOperationError) ErrorCode() string { return e.code }
func (e *managedOperationError) Unwrap() error     { return e.cause }

func newExistingInstallationError(kind, namespace, name string) error {
	resource := name
	if namespace != "" {
		resource = namespace + "/" + name
	}
	return newExistingInstallationErrorWithMessage(fmt.Sprintf("existing Datadog installation detected: %s %s", kind, resource))
}

func newExistingInstallationErrorWithMessage(msg string) error {
	return &managedOperationError{
		code:  existingInstallationErrorCode,
		msg:   msg,
		cause: &stateDoesntMatchError{msg: msg},
	}
}

// validateNoForeignDatadogInstallation prevents the managed installation from
// creating a second Agent stack. All lists are cluster-wide; a failed list is
// treated as uncertainty and blocks installation rather than assuming absence.
func (d *Daemon) validateNoForeignDatadogInstallation(ctx context.Context) error {
	reader := d.managedAgentInstallationReader()

	daemonSets := &appsv1.DaemonSetList{}
	if err := reader.List(ctx, daemonSets); err != nil {
		return fmt.Errorf("check existing Datadog Agent DaemonSets: %w", err)
	}
	deployments := &appsv1.DeploymentList{}
	if err := reader.List(ctx, deployments); err != nil {
		return fmt.Errorf("check existing Datadog Cluster Agent Deployments: %w", err)
	}
	mutatingWebhooks := &admissionregistrationv1.MutatingWebhookConfigurationList{}
	if err := reader.List(ctx, mutatingWebhooks); err != nil {
		return fmt.Errorf("check existing Datadog mutating admission webhooks: %w", err)
	}
	validatingWebhooks := &admissionregistrationv1.ValidatingWebhookConfigurationList{}
	if err := reader.List(ctx, validatingWebhooks); err != nil {
		return fmt.Errorf("check existing Datadog validating admission webhooks: %w", err)
	}
	agents := &v2alpha1.DatadogAgentList{}
	if err := reader.List(ctx, agents); err != nil && !meta.IsNoMatchError(err) {
		return fmt.Errorf("check existing DatadogAgent resources: %w", err)
	}

	target := d.managedAgentInstallationTarget()
	var current *v2alpha1.DatadogAgent
	for i := range agents.Items {
		agent := &agents.Items[i]
		if d.isCurrentManagedDatadogAgent(agent) {
			current = agent
			continue
		}
		if agent.Namespace == target.Namespace && agent.Name == target.Name {
			if err := validateFleetOwnedDatadogAgent(agent, ""); err != nil {
				return newExistingInstallationErrorWithMessage(err.Error())
			}
		}
		return newExistingInstallationError("DatadogAgent", agent.Namespace, agent.Name)
	}
	for i := range daemonSets.Items {
		workload := &daemonSets.Items[i]
		if isDatadogAgentDaemonSet(workload) && !d.isCurrentManagedResource(workload, current != nil, target) {
			return newExistingInstallationError("DaemonSet", workload.Namespace, workload.Name)
		}
	}
	for i := range deployments.Items {
		workload := &deployments.Items[i]
		if isDatadogClusterAgentDeployment(workload) && !d.isCurrentManagedResource(workload, current != nil, target) {
			return newExistingInstallationError("Deployment", workload.Namespace, workload.Name)
		}
	}
	for i := range mutatingWebhooks.Items {
		configuration := &mutatingWebhooks.Items[i]
		webhooks := mutatingAdmissionWebhooks(configuration)
		if isDatadogAdmissionWebhook(configuration, webhooks) && !d.isCurrentManagedWebhook(configuration, webhooks, current, target) {
			return newExistingInstallationError("MutatingWebhookConfiguration", "", configuration.Name)
		}
	}
	for i := range validatingWebhooks.Items {
		configuration := &validatingWebhooks.Items[i]
		webhooks := validatingAdmissionWebhooks(configuration)
		if isDatadogAdmissionWebhook(configuration, webhooks) && !d.isCurrentManagedWebhook(configuration, webhooks, current, target) {
			return newExistingInstallationError("ValidatingWebhookConfiguration", "", configuration.Name)
		}
	}
	return nil
}

func (d *Daemon) isCurrentManagedDatadogAgent(agent *v2alpha1.DatadogAgent) bool {
	target := d.managedAgentInstallationTarget()
	labels := agent.GetLabels()
	return agent.Namespace == target.Namespace && agent.Name == target.Name &&
		labels[fleetManagedByLabel] == fleetManagedByValue &&
		labels[fleetManagedAgentInstallationProviderLabel] == string(d.managedAgentInstallationIdentity.Provider()) &&
		labels[fleetInstallationIDLabel] == d.managedAgentInstallationIdentity.InstallationID() &&
		labels[fleetTargetIDLabel] == d.managedAgentInstallationIdentity.TargetID()
}

func (d *Daemon) isCurrentManagedResource(resource metav1.Object, currentExists bool, target types.NamespacedName) bool {
	if !currentExists || resource.GetNamespace() != target.Namespace {
		return false
	}
	labels := resource.GetLabels()
	if labels[fleetInstallationIDLabel] == d.managedAgentInstallationIdentity.InstallationID() &&
		labels[fleetTargetIDLabel] == d.managedAgentInstallationIdentity.TargetID() {
		return true
	}
	if labels[apicommon.AgentDeploymentNameLabelKey] == target.Name {
		return true
	}
	return ownedByManagedAgent(resource, target.Name)
}

func (d *Daemon) isCurrentManagedWebhook(configuration metav1.Object, webhooks []admissionWebhook, current *v2alpha1.DatadogAgent, target types.NamespacedName) bool {
	if current == nil {
		return false
	}
	labels := configuration.GetLabels()
	if labels[fleetInstallationIDLabel] == d.managedAgentInstallationIdentity.InstallationID() &&
		labels[fleetTargetIDLabel] == d.managedAgentInstallationIdentity.TargetID() {
		return true
	}
	if ownedByManagedAgent(configuration, target.Name) {
		return true
	}
	serviceName := "datadog-admission-controller"
	if current.Spec.Features != nil && current.Spec.Features.AdmissionController != nil &&
		current.Spec.Features.AdmissionController.ServiceName != nil {
		serviceName = *current.Spec.Features.AdmissionController.ServiceName
	}
	for _, webhook := range webhooks {
		service := webhook.service
		if service == nil || service.Namespace != target.Namespace || service.Name != serviceName {
			return false
		}
	}
	return len(webhooks) > 0
}

func ownedByManagedAgent(resource metav1.Object, targetName string) bool {
	for _, owner := range resource.GetOwnerReferences() {
		if owner.Name == targetName && (owner.Kind == "DatadogAgent" || owner.Kind == "DatadogAgentInternal") {
			return true
		}
	}
	return false
}

func isDatadogAgentDaemonSet(workload *appsv1.DaemonSet) bool {
	if ownedByDatadogCSIDriver(workload) {
		return false
	}
	return hasDatadogWorkloadMetadata(workload.Labels, "agent") ||
		hasDatadogWorkloadMetadata(workload.Spec.Template.Labels, "agent") ||
		hasDatadogAgentContainerSignal(workload.Spec.Template.Spec.Containers)
}

func ownedByDatadogCSIDriver(resource metav1.Object) bool {
	for _, owner := range resource.GetOwnerReferences() {
		if owner.Kind == "DatadogCSIDriver" && strings.HasPrefix(owner.APIVersion, "datadoghq.com/") {
			return true
		}
	}
	return false
}

func isDatadogClusterAgentDeployment(workload *appsv1.Deployment) bool {
	return hasDatadogWorkloadMetadata(workload.Labels, "cluster-agent") ||
		hasDatadogWorkloadMetadata(workload.Spec.Template.Labels, "cluster-agent") ||
		hasDatadogClusterAgentContainerSignal(workload.Spec.Template.Spec.Containers)
}

func hasDatadogWorkloadMetadata(labels map[string]string, component string) bool {
	if len(labels) == 0 {
		return false
	}
	componentValue := strings.ToLower(strings.TrimSpace(labels[kubernetes.AppKubernetesComponentLabelKey] + " " + labels[apicommon.AgentDeploymentComponentLabelKey]))
	nameValue := strings.ToLower(labels[kubernetes.AppKubernetesNameLabelKey] + " " + labels[kubernetes.AppKubernetesPartOfLabelKey] + " " + labels["app"])
	if !strings.Contains(nameValue, "datadog") {
		return false
	}
	if component == "cluster-agent" {
		return strings.Contains(componentValue, "cluster-agent") || strings.Contains(nameValue, "cluster-agent")
	}
	return componentValue == "" || (strings.Contains(componentValue, "agent") && !strings.Contains(componentValue, "cluster"))
}

func hasDatadogAgentContainerSignal(containers []corev1.Container) bool {
	for _, container := range containers {
		name := strings.ToLower(container.Name)
		image := strings.ToLower(container.Image)
		if strings.Contains(image, "datadog") && (strings.Contains(image, "agent") || name == "agent") {
			return true
		}
		if name == "agent" && hasEnv(container.Env, "DD_API_KEY") {
			return true
		}
	}
	return false
}

func hasDatadogClusterAgentContainerSignal(containers []corev1.Container) bool {
	for _, container := range containers {
		name := strings.ToLower(container.Name)
		if isDatadogClusterAgentImage(container.Image) ||
			(name == "cluster-agent" && hasEnv(container.Env, "DD_CLUSTER_AGENT_AUTH_TOKEN")) {
			return true
		}
	}
	return false
}

func isDatadogClusterAgentImage(image string) bool {
	ref, err := name.ParseReference(image)
	if err != nil {
		return false
	}
	repository := ref.Context()
	parts := strings.Split(repository.RepositoryStr(), "/")
	if parts[len(parts)-1] != images.DefaultClusterAgentImageName {
		return false
	}
	for _, part := range append(strings.Split(repository.RegistryStr(), "."), parts[:len(parts)-1]...) {
		if part == "datadog" || part == "datadoghq" {
			return true
		}
	}
	return false
}

func hasEnv(env []corev1.EnvVar, name string) bool {
	for _, item := range env {
		if item.Name == name {
			return true
		}
	}
	return false
}

type admissionWebhook struct {
	name    string
	service *admissionregistrationv1.ServiceReference
}

func mutatingAdmissionWebhooks(configuration *admissionregistrationv1.MutatingWebhookConfiguration) []admissionWebhook {
	webhooks := make([]admissionWebhook, 0, len(configuration.Webhooks))
	for _, webhook := range configuration.Webhooks {
		webhooks = append(webhooks, admissionWebhook{name: webhook.Name, service: webhook.ClientConfig.Service})
	}
	return webhooks
}

func validatingAdmissionWebhooks(configuration *admissionregistrationv1.ValidatingWebhookConfiguration) []admissionWebhook {
	webhooks := make([]admissionWebhook, 0, len(configuration.Webhooks))
	for _, webhook := range configuration.Webhooks {
		webhooks = append(webhooks, admissionWebhook{name: webhook.Name, service: webhook.ClientConfig.Service})
	}
	return webhooks
}

func isDatadogAdmissionWebhook(configuration metav1.Object, webhooks []admissionWebhook) bool {
	if hasDatadogMetadata(configuration.GetLabels()) {
		return true
	}
	for _, webhook := range webhooks {
		if strings.Contains(strings.ToLower(webhook.name), "datadog") {
			return true
		}
	}
	return false
}

func hasDatadogMetadata(labels map[string]string) bool {
	for _, key := range []string{kubernetes.AppKubernetesNameLabelKey, kubernetes.AppKubernetesPartOfLabelKey, "app", "chart"} {
		if strings.Contains(strings.ToLower(labels[key]), "datadog") {
			return true
		}
	}
	return false
}
