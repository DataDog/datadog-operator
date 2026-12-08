// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type rejectWebhookClient struct {
	client.Client
	calls int
}

func (c *rejectWebhookClient) reject(obj any) error {
	switch obj.(type) {
	case *admissionv1.MutatingWebhookConfiguration, *admissionv1.ValidatingWebhookConfiguration,
		*admissionv1.MutatingWebhookConfigurationList, *admissionv1.ValidatingWebhookConfigurationList:
		c.calls++
		return errors.New("webhook API unavailable")
	}
	return nil
}
func (c *rejectWebhookClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := c.reject(obj); err != nil {
		return err
	}
	return c.Client.Get(ctx, key, obj, opts...)
}
func (c *rejectWebhookClient) List(ctx context.Context, obj client.ObjectList, opts ...client.ListOption) error {
	if err := c.reject(obj); err != nil {
		return err
	}
	return c.Client.List(ctx, obj, opts...)
}
func (c *rejectWebhookClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if err := c.reject(obj); err != nil {
		return err
	}
	return c.Client.Create(ctx, obj, opts...)
}
func (c *rejectWebhookClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if err := c.reject(obj); err != nil {
		return err
	}
	return c.Client.Update(ctx, obj, opts...)
}
func (c *rejectWebhookClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if err := c.reject(obj); err != nil {
		return err
	}
	return c.Client.Patch(ctx, obj, patch, opts...)
}
func (c *rejectWebhookClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if err := c.reject(obj); err != nil {
		return err
	}
	return c.Client.Delete(ctx, obj, opts...)
}

func TestManagedLifecycleDoesNotAccessWebhookConfigurations(t *testing.T) {
	ctx := context.Background()
	mutating := &admissionv1.MutatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "renamed-stale", Labels: map[string]string{"app": "datadog"}}, Webhooks: []admissionv1.MutatingWebhook{{Name: "agent.datadoghq.com"}, {Name: "foreign.example.com"}}}
	validating := &admissionv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "datadog-webhook"}}
	daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil, testFleetCredentialSecret(), mutating, validating)
	guarded := &rejectWebhookClient{Client: kubeClient}
	daemon.client, daemon.apiReader = guarded, guarded
	command := testManagedAgentInstallationCommand(t, testAddonInstallOperationID, managedAgentInstallationDesiredStateInstalled)
	require.NoError(t, daemon.validateNoForeignDatadogInstallation(ctx))
	require.NoError(t, daemon.installDatadogAgent(ctx, command))
	require.NoError(t, daemon.installDatadogAgent(ctx, command))
	require.NoError(t, daemon.uninstallDatadogAgent(ctx))
	absent, err := daemon.managedAgentInstallationResourcesAbsent(ctx, managedAgentInstallationTarget, "")
	require.NoError(t, err)
	require.True(t, absent)
	require.NoError(t, daemon.uninstallDatadogAgent(ctx))
	require.NoError(t, daemon.installDatadogAgent(ctx, command))
	require.Zero(t, guarded.calls)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(mutating), &admissionv1.MutatingWebhookConfiguration{}))
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(validating), &admissionv1.ValidatingWebhookConfiguration{}))
}
