// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"fmt"
	"maps"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	k8sretry "k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

const (
	defaultManagedAdmissionServiceName = "datadog-admission-controller"
	defaultManagedWebhookName          = "datadog-webhook"

	managedAdmissionWebhookOwnershipPollInterval = 500 * time.Millisecond
	managedAdmissionWebhookOwnershipTimeout      = 30 * time.Second
)

func (d *Daemon) ensureManagedAdmissionWebhookOwnership(ctx context.Context, dda *v2alpha1.DatadogAgent) error {
	serviceName := defaultManagedAdmissionServiceName
	webhookName := defaultManagedWebhookName
	admissionEnabled := true
	mutationEnabled := true
	validationEnabled := true
	if dda.Spec.Features != nil && dda.Spec.Features.AdmissionController != nil {
		admissionController := dda.Spec.Features.AdmissionController
		admissionEnabled = enabledByDefault(admissionController.Enabled)
		if admissionController.ServiceName != nil {
			serviceName = *admissionController.ServiceName
		}
		if admissionController.WebhookName != nil {
			webhookName = *admissionController.WebhookName
		}
		if admissionController.Mutation != nil {
			mutationEnabled = enabledByDefault(admissionController.Mutation.Enabled)
		}
		if admissionController.Validation != nil {
			validationEnabled = enabledByDefault(admissionController.Validation.Enabled)
		}
	}
	if !admissionEnabled {
		return nil
	}

	key := types.NamespacedName{Name: webhookName}
	if err := wait.PollUntilContextTimeout(ctx, managedAdmissionWebhookOwnershipPollInterval, managedAdmissionWebhookOwnershipTimeout, true, func(ctx context.Context) (bool, error) {
		owned := true
		if mutationEnabled {
			found, err := d.markManagedMutatingWebhook(ctx, key, dda.Namespace, serviceName)
			if err != nil {
				return false, err
			}
			owned = owned && found
		}
		if validationEnabled {
			found, err := d.markManagedValidatingWebhook(ctx, key, dda.Namespace, serviceName)
			if err != nil {
				return false, err
			}
			owned = owned && found
		}
		return owned, nil
	}); err != nil {
		return fmt.Errorf("wait for managed admission webhook ownership: %w", err)
	}
	return nil
}

func enabledByDefault(value *bool) bool {
	return value == nil || *value
}

func (d *Daemon) markManagedMutatingWebhook(ctx context.Context, key types.NamespacedName, namespace, serviceName string) (bool, error) {
	found := false
	err := k8sretry.RetryOnConflict(k8sretry.DefaultBackoff, func() error {
		found = false
		configuration := &admissionregistrationv1.MutatingWebhookConfiguration{}
		if err := d.managedAgentInstallationReader().Get(ctx, key, configuration); err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}
			return fmt.Errorf("read managed mutating webhook configuration: %w", err)
		}
		found = true
		if !mutatingWebhookTargetsService(configuration, namespace, serviceName) {
			return &stateDoesntMatchError{msg: fmt.Sprintf("MutatingWebhookConfiguration %s does not exclusively target the Fleet-managed admission service", configuration.Name)}
		}
		return d.markManagedWebhookOwnership(ctx, configuration)
	})
	return found, err
}

func (d *Daemon) markManagedValidatingWebhook(ctx context.Context, key types.NamespacedName, namespace, serviceName string) (bool, error) {
	found := false
	err := k8sretry.RetryOnConflict(k8sretry.DefaultBackoff, func() error {
		found = false
		configuration := &admissionregistrationv1.ValidatingWebhookConfiguration{}
		if err := d.managedAgentInstallationReader().Get(ctx, key, configuration); err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}
			return fmt.Errorf("read managed validating webhook configuration: %w", err)
		}
		found = true
		if !validatingWebhookTargetsService(configuration, namespace, serviceName) {
			return &stateDoesntMatchError{msg: fmt.Sprintf("ValidatingWebhookConfiguration %s does not exclusively target the Fleet-managed admission service", configuration.Name)}
		}
		return d.markManagedWebhookOwnership(ctx, configuration)
	})
	return found, err
}

func mutatingWebhookTargetsService(configuration *admissionregistrationv1.MutatingWebhookConfiguration, namespace, serviceName string) bool {
	if len(configuration.Webhooks) == 0 {
		return false
	}
	for _, webhook := range configuration.Webhooks {
		if !webhookTargetsService(webhook.ClientConfig.Service, namespace, serviceName) {
			return false
		}
	}
	return true
}

func validatingWebhookTargetsService(configuration *admissionregistrationv1.ValidatingWebhookConfiguration, namespace, serviceName string) bool {
	if len(configuration.Webhooks) == 0 {
		return false
	}
	for _, webhook := range configuration.Webhooks {
		if !webhookTargetsService(webhook.ClientConfig.Service, namespace, serviceName) {
			return false
		}
	}
	return true
}

func webhookTargetsService(service *admissionregistrationv1.ServiceReference, namespace, name string) bool {
	return service != nil && service.Namespace == namespace && service.Name == name
}

func (d *Daemon) markManagedWebhookOwnership(ctx context.Context, configuration client.Object) error {
	labels := configuration.GetLabels()
	expected := map[string]string{
		fleetManagedAgentInstallationProviderLabel: string(d.managedAgentInstallationIdentity.Provider()),
		fleetInstallationIDLabel:                   d.managedAgentInstallationIdentity.InstallationID(),
		fleetTargetIDLabel:                         d.managedAgentInstallationIdentity.TargetID(),
	}
	owned := true
	unowned := true
	for key, value := range expected {
		owned = owned && labels[key] == value
		unowned = unowned && labels[key] == ""
	}
	if owned {
		return nil
	}
	if !unowned {
		return &stateDoesntMatchError{msg: fmt.Sprintf("%T %s carries different Fleet ownership", configuration, configuration.GetName())}
	}

	base := configuration.DeepCopyObject().(client.Object)
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, expected)
	configuration.SetLabels(labels)
	return d.client.Patch(ctx, configuration, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}), client.FieldOwner("fleet-daemon"))
}

func (d *Daemon) removeOwnedManagedAdmissionWebhooks(ctx context.Context, target types.NamespacedName) (bool, error) {
	labels := client.MatchingLabels{
		fleetManagedAgentInstallationProviderLabel: string(d.managedAgentInstallationIdentity.Provider()),
		fleetInstallationIDLabel:                   d.managedAgentInstallationIdentity.InstallationID(),
		fleetTargetIDLabel:                         d.managedAgentInstallationIdentity.TargetID(),
	}
	mutating := &admissionregistrationv1.MutatingWebhookConfigurationList{}
	if err := d.managedAgentInstallationReader().List(ctx, mutating, labels); err != nil {
		return false, fmt.Errorf("list owned mutating webhook configurations: %w", err)
	}
	validating := &admissionregistrationv1.ValidatingWebhookConfigurationList{}
	if err := d.managedAgentInstallationReader().List(ctx, validating, labels); err != nil {
		return false, fmt.Errorf("list owned validating webhook configurations: %w", err)
	}

	deleted := false
	for i := range mutating.Items {
		if !mutatingWebhookExclusivelyTargetsNamespace(&mutating.Items[i], target.Namespace) {
			if mutatingWebhookTargetsNamespace(&mutating.Items[i], target.Namespace) {
				return false, nil
			}
			continue
		}
		if err := d.deleteManagedWebhook(ctx, &mutating.Items[i]); err != nil {
			return false, fmt.Errorf("delete owned mutating webhook configuration %s: %w", mutating.Items[i].Name, err)
		}
		deleted = true
	}
	for i := range validating.Items {
		if !validatingWebhookExclusivelyTargetsNamespace(&validating.Items[i], target.Namespace) {
			if validatingWebhookTargetsNamespace(&validating.Items[i], target.Namespace) {
				return false, nil
			}
			continue
		}
		if err := d.deleteManagedWebhook(ctx, &validating.Items[i]); err != nil {
			return false, fmt.Errorf("delete owned validating webhook configuration %s: %w", validating.Items[i].Name, err)
		}
		deleted = true
	}
	return !deleted, nil
}

func mutatingWebhookExclusivelyTargetsNamespace(configuration *admissionregistrationv1.MutatingWebhookConfiguration, namespace string) bool {
	if len(configuration.Webhooks) == 0 {
		return false
	}
	for _, webhook := range configuration.Webhooks {
		if webhook.ClientConfig.Service == nil || webhook.ClientConfig.Service.Namespace != namespace {
			return false
		}
	}
	return true
}

func validatingWebhookExclusivelyTargetsNamespace(configuration *admissionregistrationv1.ValidatingWebhookConfiguration, namespace string) bool {
	if len(configuration.Webhooks) == 0 {
		return false
	}
	for _, webhook := range configuration.Webhooks {
		if webhook.ClientConfig.Service == nil || webhook.ClientConfig.Service.Namespace != namespace {
			return false
		}
	}
	return true
}

func mutatingWebhookTargetsNamespace(configuration *admissionregistrationv1.MutatingWebhookConfiguration, namespace string) bool {
	for _, webhook := range configuration.Webhooks {
		if webhook.ClientConfig.Service != nil && webhook.ClientConfig.Service.Namespace == namespace {
			return true
		}
	}
	return false
}

func validatingWebhookTargetsNamespace(configuration *admissionregistrationv1.ValidatingWebhookConfiguration, namespace string) bool {
	for _, webhook := range configuration.Webhooks {
		if webhook.ClientConfig.Service != nil && webhook.ClientConfig.Service.Namespace == namespace {
			return true
		}
	}
	return false
}

func (d *Daemon) deleteManagedWebhook(ctx context.Context, configuration client.Object) error {
	uid := configuration.GetUID()
	err := d.client.Delete(ctx, configuration, client.Preconditions(metav1.Preconditions{UID: &uid}))
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

func (d *Daemon) managedAdmissionWebhooksAbsent(ctx context.Context, target types.NamespacedName) (bool, error) {
	mutating := &admissionregistrationv1.MutatingWebhookConfigurationList{}
	if err := d.managedAgentInstallationReader().List(ctx, mutating); err != nil {
		return false, fmt.Errorf("list mutating webhook configurations: %w", err)
	}
	for i := range mutating.Items {
		configuration := &mutating.Items[i]
		if isDatadogAdmissionWebhook(configuration, mutatingAdmissionWebhooks(configuration)) && mutatingWebhookTargetsNamespace(configuration, target.Namespace) {
			return false, nil
		}
	}

	validating := &admissionregistrationv1.ValidatingWebhookConfigurationList{}
	if err := d.managedAgentInstallationReader().List(ctx, validating); err != nil {
		return false, fmt.Errorf("list validating webhook configurations: %w", err)
	}
	for i := range validating.Items {
		configuration := &validating.Items[i]
		if isDatadogAdmissionWebhook(configuration, validatingAdmissionWebhooks(configuration)) && validatingWebhookTargetsNamespace(configuration, target.Namespace) {
			return false, nil
		}
	}
	return true, nil
}
