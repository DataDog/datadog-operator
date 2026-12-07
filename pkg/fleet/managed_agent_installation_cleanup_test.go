// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestEnsureManagedAdmissionWebhookOwnership(t *testing.T) {
	ctx := context.Background()
	dda := testFleetManagedDatadogAgent(t, "", testAddonInstallOperationID)
	dda.Namespace = managedAgentInstallationTarget.Namespace
	dda.Name = managedAgentInstallationTarget.Name
	mutating := testManagedMutatingWebhook(defaultManagedWebhookName, dda.Namespace, defaultManagedAdmissionServiceName)
	validating := testManagedValidatingWebhook(defaultManagedWebhookName, dda.Namespace, defaultManagedAdmissionServiceName)
	daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil, dda, mutating, validating)

	require.NoError(t, daemon.ensureManagedAdmissionWebhookOwnership(ctx, dda))
	for _, object := range []metav1.Object{
		getManagedMutatingWebhook(t, ctx, kubeClient, mutating.Name),
		getManagedValidatingWebhook(t, ctx, kubeClient, validating.Name),
	} {
		assert.Equal(t, string(testManagedAgentInstallationIdentity.Provider()), object.GetLabels()[fleetManagedAgentInstallationProviderLabel])
		assert.Equal(t, testManagedAgentInstallationIdentity.InstallationID(), object.GetLabels()[fleetInstallationIDLabel])
		assert.Equal(t, testManagedAgentInstallationIdentity.TargetID(), object.GetLabels()[fleetTargetIDLabel])
	}
}

func TestEnsureManagedAdmissionWebhookOwnershipWaitsForWebhookCreation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	dda := testFleetManagedDatadogAgent(t, "", testAddonInstallOperationID)
	dda.Namespace = managedAgentInstallationTarget.Namespace
	dda.Name = managedAgentInstallationTarget.Name
	daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil, dda)

	created := make(chan error, 1)
	go func() {
		time.Sleep(20 * time.Millisecond)
		if err := kubeClient.Create(ctx, testManagedMutatingWebhook(defaultManagedWebhookName, dda.Namespace, defaultManagedAdmissionServiceName)); err != nil {
			created <- err
			return
		}
		created <- kubeClient.Create(ctx, testManagedValidatingWebhook(defaultManagedWebhookName, dda.Namespace, defaultManagedAdmissionServiceName))
	}()

	require.NoError(t, daemon.ensureManagedAdmissionWebhookOwnership(ctx, dda))
	require.NoError(t, <-created)
	assert.Equal(t, testManagedAgentInstallationIdentity.InstallationID(), getManagedMutatingWebhook(t, ctx, kubeClient, defaultManagedWebhookName).Labels[fleetInstallationIDLabel])
	assert.Equal(t, testManagedAgentInstallationIdentity.InstallationID(), getManagedValidatingWebhook(t, ctx, kubeClient, defaultManagedWebhookName).Labels[fleetInstallationIDLabel])
}

func TestEnsureManagedAdmissionWebhookOwnershipTimesOutWhenWebhookIsAbsent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	dda := testFleetManagedDatadogAgent(t, "", testAddonInstallOperationID)
	dda.Namespace = managedAgentInstallationTarget.Namespace
	dda.Name = managedAgentInstallationTarget.Name
	daemon, _, _ := testManagedAgentInstallationDaemon(nil, dda)

	err := daemon.ensureManagedAdmissionWebhookOwnership(ctx, dda)

	require.ErrorContains(t, err, "wait for managed admission webhook ownership")
}

func TestEnsureManagedAdmissionWebhookOwnershipRejectsDifferentFleetIdentity(t *testing.T) {
	dda := testFleetManagedDatadogAgent(t, "", testAddonInstallOperationID)
	dda.Namespace = managedAgentInstallationTarget.Namespace
	dda.Name = managedAgentInstallationTarget.Name
	mutating := testManagedMutatingWebhook(defaultManagedWebhookName, dda.Namespace, defaultManagedAdmissionServiceName)
	mutating.Labels = testManagedWebhookOwnershipLabels()
	mutating.Labels[fleetInstallationIDLabel] = "different-installation"
	daemon, _, _ := testManagedAgentInstallationDaemon(nil, dda, mutating)

	err := daemon.ensureManagedAdmissionWebhookOwnership(context.Background(), dda)

	require.ErrorContains(t, err, "carries different Fleet ownership")
}

func TestEnsureManagedAdmissionWebhookOwnershipRejectsTargetMismatch(t *testing.T) {
	dda := testFleetManagedDatadogAgent(t, "", testAddonInstallOperationID)
	dda.Namespace = managedAgentInstallationTarget.Namespace
	dda.Name = managedAgentInstallationTarget.Name
	mutating := testManagedMutatingWebhook(defaultManagedWebhookName, "customer", "customer-service")
	daemon, _, _ := testManagedAgentInstallationDaemon(nil, dda, mutating)

	err := daemon.ensureManagedAdmissionWebhookOwnership(context.Background(), dda)

	require.ErrorContains(t, err, "does not exclusively target the Fleet-managed admission service")
}

func TestRemoveOwnedManagedAdmissionWebhooks(t *testing.T) {
	ctx := context.Background()
	mutating := testManagedMutatingWebhook(defaultManagedWebhookName, managedAgentInstallationTarget.Namespace, defaultManagedAdmissionServiceName)
	mutating.Labels = testManagedWebhookOwnershipLabels()
	validating := testManagedValidatingWebhook(defaultManagedWebhookName, managedAgentInstallationTarget.Namespace, defaultManagedAdmissionServiceName)
	validating.Labels = testManagedWebhookOwnershipLabels()
	customer := testManagedMutatingWebhook("customer-webhook", "customer", "customer-service")
	customer.Labels = testManagedWebhookOwnershipLabels()
	daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil, mutating, validating, customer)

	removed, err := daemon.removeOwnedManagedAdmissionWebhooks(ctx, managedAgentInstallationTarget)
	require.NoError(t, err)
	assert.False(t, removed)
	assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Name: mutating.Name}, &admissionregistrationv1.MutatingWebhookConfiguration{})))
	assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, types.NamespacedName{Name: validating.Name}, &admissionregistrationv1.ValidatingWebhookConfiguration{})))
	assert.NotNil(t, getManagedMutatingWebhook(t, ctx, kubeClient, customer.Name))

	removed, err = daemon.removeOwnedManagedAdmissionWebhooks(ctx, managedAgentInstallationTarget)
	require.NoError(t, err)
	assert.True(t, removed)
}

func TestRemoveOwnedManagedAdmissionWebhooksPreservesMixedTargets(t *testing.T) {
	ctx := context.Background()
	mixed := testManagedMutatingWebhook("mixed-webhook", managedAgentInstallationTarget.Namespace, defaultManagedAdmissionServiceName)
	mixed.Labels = testManagedWebhookOwnershipLabels()
	mixed.Webhooks = append(mixed.Webhooks, admissionregistrationv1.MutatingWebhook{
		Name: "customer.example.com",
		ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{
			Namespace: "customer",
			Name:      "customer-service",
		}},
	})
	daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil, mixed)

	removed, err := daemon.removeOwnedManagedAdmissionWebhooks(ctx, managedAgentInstallationTarget)

	require.NoError(t, err)
	assert.False(t, removed)
	assert.NotNil(t, getManagedMutatingWebhook(t, ctx, kubeClient, mixed.Name))
}

func TestManagedAdmissionWebhooksAbsent(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name       string
		objects    []client.Object
		wantAbsent bool
	}{
		{name: "absent", wantAbsent: true},
		{
			name: "managed mutating webhook remains",
			objects: []client.Object{testManagedMutatingWebhook(
				defaultManagedWebhookName,
				managedAgentInstallationTarget.Namespace,
				defaultManagedAdmissionServiceName,
			)},
		},
		{
			name: "custom-named managed webhook remains",
			objects: []client.Object{testManagedMutatingWebhook(
				"custom-datadog-webhook",
				managedAgentInstallationTarget.Namespace,
				defaultManagedAdmissionServiceName,
			)},
		},
		{
			name: "managed validating webhook remains",
			objects: []client.Object{testManagedValidatingWebhook(
				defaultManagedWebhookName,
				managedAgentInstallationTarget.Namespace,
				defaultManagedAdmissionServiceName,
			)},
		},
		{
			name: "customer webhook is preserved",
			objects: []client.Object{testManagedMutatingWebhook(
				defaultManagedWebhookName,
				"customer",
				"customer-admission-service",
			)},
			wantAbsent: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			daemon, _, _ := testManagedAgentInstallationDaemon(nil, test.objects...)

			absent, err := daemon.managedAdmissionWebhooksAbsent(ctx, managedAgentInstallationTarget)

			require.NoError(t, err)
			assert.Equal(t, test.wantAbsent, absent)
		})
	}
}

func TestManagedAdmissionWebhooksAbsentFailsClosedOnReadError(t *testing.T) {
	daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil)
	daemon.apiReader = &managedAgentInstallationFaultClient{
		Client: kubeClient,
		listError: func(list client.ObjectList) error {
			if _, ok := list.(*admissionregistrationv1.MutatingWebhookConfigurationList); ok {
				return errors.New("webhook read failed")
			}
			return nil
		},
	}

	absent, err := daemon.managedAdmissionWebhooksAbsent(context.Background(), managedAgentInstallationTarget)

	assert.False(t, absent)
	require.ErrorContains(t, err, "webhook read failed")
}

func TestManagedAgentInstallationResourcesAbsentRemovesOwnedWebhooks(t *testing.T) {
	ctx := context.Background()
	mutating := testManagedMutatingWebhook(defaultManagedWebhookName, managedAgentInstallationTarget.Namespace, defaultManagedAdmissionServiceName)
	mutating.Labels = testManagedWebhookOwnershipLabels()
	validating := testManagedValidatingWebhook(defaultManagedWebhookName, managedAgentInstallationTarget.Namespace, defaultManagedAdmissionServiceName)
	validating.Labels = testManagedWebhookOwnershipLabels()
	daemon, _, _ := testManagedAgentInstallationDaemon(nil, mutating, validating)

	absent, err := daemon.managedAgentInstallationResourcesAbsent(ctx, managedAgentInstallationTarget, "")
	require.NoError(t, err)
	assert.False(t, absent)

	absent, err = daemon.managedAgentInstallationResourcesAbsent(ctx, managedAgentInstallationTarget, "")
	require.NoError(t, err)
	assert.True(t, absent)
}

func TestManagedAdmissionWebhookCleanupAllowsPreflightAfterRestart(t *testing.T) {
	ctx := context.Background()
	dda := testFleetManagedDatadogAgent(t, "", testAddonInstallOperationID)
	dda.Namespace = managedAgentInstallationTarget.Namespace
	dda.Name = managedAgentInstallationTarget.Name
	mutating := testManagedMutatingWebhook(defaultManagedWebhookName, dda.Namespace, defaultManagedAdmissionServiceName)
	validating := testManagedValidatingWebhook(defaultManagedWebhookName, dda.Namespace, defaultManagedAdmissionServiceName)
	daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil, dda, mutating, validating)

	require.NoError(t, daemon.ensureManagedAdmissionWebhookOwnership(ctx, dda))
	require.NoError(t, kubeClient.Delete(ctx, dda))
	restartedDaemon := &Daemon{
		client:                           kubeClient,
		apiReader:                        kubeClient,
		managedAgentInstallationIdentity: testManagedAgentInstallationIdentity,
	}
	absent, err := restartedDaemon.managedAgentInstallationResourcesAbsent(ctx, managedAgentInstallationTarget, dda.UID)
	require.NoError(t, err)
	assert.False(t, absent)
	absent, err = restartedDaemon.managedAgentInstallationResourcesAbsent(ctx, managedAgentInstallationTarget, dda.UID)
	require.NoError(t, err)
	assert.True(t, absent)
	require.NoError(t, restartedDaemon.validateNoForeignDatadogInstallation(ctx))
}

func TestManagedAgentInstallationResourcesAbsentWaitsForUnownedManagedWebhooks(t *testing.T) {
	mutating := testManagedMutatingWebhook(
		defaultManagedWebhookName,
		managedAgentInstallationTarget.Namespace,
		defaultManagedAdmissionServiceName,
	)
	daemon, _, _ := testManagedAgentInstallationDaemon(nil, mutating)

	absent, err := daemon.managedAgentInstallationResourcesAbsent(context.Background(), managedAgentInstallationTarget, "")

	require.NoError(t, err)
	assert.False(t, absent)
}

func testManagedMutatingWebhook(name, namespace, serviceName string) *admissionregistrationv1.MutatingWebhookConfiguration {
	return &admissionregistrationv1.MutatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(name + "-uid")},
		Webhooks: []admissionregistrationv1.MutatingWebhook{{
			Name: "agent-injection.datadoghq.com",
			ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{
				Namespace: namespace,
				Name:      serviceName,
			}},
		}},
	}
}

func testManagedValidatingWebhook(name, namespace, serviceName string) *admissionregistrationv1.ValidatingWebhookConfiguration {
	return &admissionregistrationv1.ValidatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(name + "-uid")},
		Webhooks: []admissionregistrationv1.ValidatingWebhook{{
			Name: "agent-validation.datadoghq.com",
			ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{
				Namespace: namespace,
				Name:      serviceName,
			}},
		}},
	}
}

func testManagedWebhookOwnershipLabels() map[string]string {
	return map[string]string{
		fleetManagedAgentInstallationProviderLabel: string(testManagedAgentInstallationIdentity.Provider()),
		fleetInstallationIDLabel:                   testManagedAgentInstallationIdentity.InstallationID(),
		fleetTargetIDLabel:                         testManagedAgentInstallationIdentity.TargetID(),
	}
}

func getManagedMutatingWebhook(t *testing.T, ctx context.Context, kubeClient client.Client, name string) *admissionregistrationv1.MutatingWebhookConfiguration {
	t.Helper()
	configuration := &admissionregistrationv1.MutatingWebhookConfiguration{}
	require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Name: name}, configuration))
	return configuration
}

func getManagedValidatingWebhook(t *testing.T, ctx context.Context, kubeClient client.Client, name string) *admissionregistrationv1.ValidatingWebhookConfiguration {
	t.Helper()
	configuration := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	require.NoError(t, kubeClient.Get(ctx, types.NamespacedName{Name: name}, configuration))
	return configuration
}
