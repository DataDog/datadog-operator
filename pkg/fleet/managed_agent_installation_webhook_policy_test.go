// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"errors"
	"testing"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/testutils/renderer"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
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

func TestManagedAdmissionOverridesRenderLikeOrdinaryAgent(t *testing.T) {
	dda, err := renderer.LoadDDA("../../internal/controller/testutils/renderer/testdata/minimal-dda.yaml")
	require.NoError(t, err)
	enabled, name, service := true, "custom-webhook", "custom-service"
	dda.Spec.Features = &v2alpha1.DatadogFeatures{AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{Enabled: &enabled, WebhookName: &name, ServiceName: &service}}
	dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
		v2alpha1.ClusterAgentComponentName: {
			EnvFrom:              []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "customer-env"}}}},
			CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{v2alpha1.ClusterAgentConfigFile: {ConfigData: ptr.To("admission_controller:\n  webhook_name: from-file\n")}},
			Containers: map[apicommon.AgentContainerName]*v2alpha1.DatadogAgentGenericContainer{
				apicommon.ClusterAgentContainerName: {Env: []corev1.EnvVar{
					{Name: "DD_ADMISSION_CONTROLLER_WEBHOOK_NAME", Value: "$(CUSTOM_NAME)"},
					{Name: "DD_ADMISSION_CONTROLLER_SERVICE_NAME", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "customer-secret"}, Key: "service"}}},
				}},
			},
		},
	}
	ordinary := dda.DeepCopy()
	dda.Labels = map[string]string{fleetManagedByLabel: fleetManagedByValue, fleetInstallationIDLabel: testManagedAgentInstallationIdentity.InstallationID(), fleetTargetIDLabel: testManagedAgentInstallationIdentity.TargetID()}
	clusterAgent := func(agent *v2alpha1.DatadogAgent) corev1.Container {
		objects, _, renderErr := renderer.Render(renderer.Options{DDA: agent})
		require.NoError(t, renderErr)
		for _, obj := range objects {
			if dep, ok := obj.(*appsv1.Deployment); ok {
				for _, container := range dep.Spec.Template.Spec.Containers {
					if container.Name == string(apicommon.ClusterAgentContainerName) {
						return container
					}
				}
			}
		}
		t.Fatal("cluster agent not rendered")
		return corev1.Container{}
	}
	managed, normal := clusterAgent(dda), clusterAgent(ordinary)
	require.Equal(t, normal.Env, managed.Env)
	require.Equal(t, normal.EnvFrom, managed.EnvFrom)
	values := map[string]corev1.EnvVar{}
	for _, env := range managed.Env {
		values[env.Name] = env
	}
	require.Equal(t, "$(CUSTOM_NAME)", values["DD_ADMISSION_CONTROLLER_WEBHOOK_NAME"].Value)
	require.NotNil(t, values["DD_ADMISSION_CONTROLLER_SERVICE_NAME"].ValueFrom)
	require.NotEmpty(t, managed.EnvFrom)
}
