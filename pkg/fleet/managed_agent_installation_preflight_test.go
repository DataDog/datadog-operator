// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package fleet

import (
	"context"
	"errors"
	"testing"

	pbgo "github.com/DataDog/datadog-agent/pkg/proto/pbgo/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

func TestManagedAgentInstallationPreflightDetectsExistingInstallations(t *testing.T) {
	tests := map[string]client.Object{
		"Agent-only Helm installation with customized name and namespace": &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "observability-nodes",
				Namespace: "platform-monitoring",
				Labels: map[string]string{
					kubernetes.AppKubernetesNameLabelKey:      "datadog",
					kubernetes.AppKubernetesComponentLabelKey: "agent",
					kubernetes.AppKubernetesManageByLabelKey:  "Helm",
				},
			},
		},
		"Agent-only installation identified by its container": &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Name: "node-observer", Namespace: "custom"},
			Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "agent", Image: "gcr.io/datadoghq/agent:latest",
			}}}}},
		},
		"Agent-only installation with Datadog name and private image": &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "node-observer",
				Namespace: "custom",
				Labels: map[string]string{
					kubernetes.AppKubernetesNameLabelKey: "datadog",
				},
			},
			Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "node-observer", Image: "registry.example/observability/node-agent:latest",
			}}}}},
		},
		"Cluster-Agent-only Helm installation": &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "control-plane-observer",
				Namespace: "custom-monitoring",
				Labels: map[string]string{
					kubernetes.AppKubernetesNameLabelKey:      "datadog",
					kubernetes.AppKubernetesComponentLabelKey: "cluster-agent",
				},
			},
		},
		"Cluster-Agent-only installation identified by its container": &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "observer-controller", Namespace: "custom"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "cluster-agent", Image: "registry.example/datadog/cluster-agent:latest",
			}}}}},
		},
		"Cluster-Agent image with customized container name": &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "observer-controller", Namespace: "custom"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "observer", Image: "registry.example/datadog/cluster-agent:latest",
			}}}}},
		},
		"foreign DatadogAgent": &v2alpha1.DatadogAgent{
			ObjectMeta: metav1.ObjectMeta{Name: "customer-agent", Namespace: "monitoring"},
		},
		"mutating-webhook-only installation with customized configuration name": &admissionregistrationv1.MutatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{Name: "platform-pod-mutator"},
			Webhooks:   []admissionregistrationv1.MutatingWebhook{{Name: "agent-injection.datadoghq.com"}},
		},
		"validating-webhook-only installation": &admissionregistrationv1.ValidatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{Name: "datadog-webhook"},
			Webhooks:   []admissionregistrationv1.ValidatingWebhook{{Name: "agent-validation.datadoghq.com"}},
		},
	}

	for name, object := range tests {
		t.Run(name, func(t *testing.T) {
			daemon, _, _ := testManagedAgentInstallationDaemon(nil, object)
			err := daemon.validateNoForeignDatadogInstallation(context.Background())
			require.Error(t, err)
			var codedError interface{ ErrorCode() string }
			require.True(t, errors.As(err, &codedError))
			assert.Equal(t, existingInstallationErrorCode, codedError.ErrorCode())
			var stateError *stateDoesntMatchError
			assert.True(t, errors.As(err, &stateError), "existing installations remain INVALID_STATE results")
		})
	}
}

func TestManagedAgentInstallationPreflightIgnoresDatadogCSIDriverDaemonSet(t *testing.T) {
	csiDaemonSet := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "datadog-csi-driver-node-server",
			Namespace: "datadog",
			Labels:    map[string]string{"app": "datadog-csi-driver-node-server"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "datadoghq.com/v1alpha1",
				Kind:       "DatadogCSIDriver",
				Name:       "datadog-csi-driver",
			}},
		},
	}

	daemon, _, _ := testManagedAgentInstallationDaemon(nil, csiDaemonSet)
	require.NoError(t, daemon.validateNoForeignDatadogInstallation(context.Background()))
}

func TestDatadogClusterAgentImageSignal(t *testing.T) {
	for _, test := range []struct {
		image string
		want  bool
	}{
		{"registry.datadoghq.com/cluster-agent:7.80.0", true},
		{"gcr.io/datadoghq/cluster-agent:7.80.0", true},
		{"public.ecr.aws/datadog/cluster-agent@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", true},
		{"mirror.example/datadog/cluster-agent:latest", true},
		{"mirror.example/datadog/cluster-agent-exporter:latest", false},
		{"mirror.example/unrelated/cluster-agent:latest", false},
		{"mirror.example/unrelated/datadog-cluster-agent-exporter:latest", false},
	} {
		t.Run(test.image, func(t *testing.T) {
			assert.Equal(t, test.want, hasDatadogClusterAgentContainerSignal([]corev1.Container{{Name: "custom", Image: test.image}}))
		})
	}
}

func TestManagedAgentInstallationPreflightDoesNotMatchWebhookConfigurationNameAlone(t *testing.T) {
	mutatingWebhook := &admissionregistrationv1.MutatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "datadog-webhook"},
		Webhooks:   []admissionregistrationv1.MutatingWebhook{{Name: "pod-policy.example.com"}},
	}
	validatingWebhook := &admissionregistrationv1.ValidatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "datadog-webhook-validator"},
		Webhooks:   []admissionregistrationv1.ValidatingWebhook{{Name: "pod-policy.example.com"}},
	}
	daemon, _, _ := testManagedAgentInstallationDaemon(nil, mutatingWebhook, validatingWebhook)
	require.NoError(t, daemon.validateNoForeignDatadogInstallation(context.Background()))
}

func TestManagedAgentInstallationPreflightExcludesCurrentInstallationResources(t *testing.T) {
	current := testFleetManagedDatadogAgent(t, "", testAddonInstallOperationID)
	target := managedAgentInstallationTarget
	current.Namespace = target.Namespace
	current.Name = target.Name
	serviceName := "custom-admission-service"
	if current.Spec.Features == nil {
		current.Spec.Features = &v2alpha1.DatadogFeatures{}
	}
	current.Spec.Features.AdmissionController = &v2alpha1.AdmissionControllerFeatureConfig{ServiceName: &serviceName}

	agent := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "custom-node-agent",
			Namespace: target.Namespace,
			Labels: map[string]string{
				kubernetes.AppKubernetesNameLabelKey:      "datadog",
				kubernetes.AppKubernetesComponentLabelKey: "agent",
				apicommon.AgentDeploymentNameLabelKey:     target.Name,
			},
		},
	}
	clusterAgent := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "custom-cluster-agent",
			Namespace: target.Namespace,
			Labels: map[string]string{
				kubernetes.AppKubernetesNameLabelKey:      "datadog",
				kubernetes.AppKubernetesComponentLabelKey: "cluster-agent",
			},
			OwnerReferences: []metav1.OwnerReference{{Kind: "DatadogAgent", Name: target.Name}},
		},
	}
	mutatingWebhook := &admissionregistrationv1.MutatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "managed-agent-mutator"},
		Webhooks: []admissionregistrationv1.MutatingWebhook{{
			Name: "agent-injection.datadoghq.com",
			ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{
				Name: "custom-admission-service", Namespace: target.Namespace,
			}},
		}},
	}
	validatingWebhook := &admissionregistrationv1.ValidatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "managed-agent-validator"},
		Webhooks: []admissionregistrationv1.ValidatingWebhook{{
			Name: "agent-validation.datadoghq.com",
			ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{
				Name: "custom-admission-service", Namespace: target.Namespace,
			}},
		}},
	}

	daemon, _, _ := testManagedAgentInstallationDaemon(nil, current, agent, clusterAgent, mutatingWebhook, validatingWebhook)
	require.NoError(t, daemon.validateNoForeignDatadogInstallation(context.Background()))
}

func TestManagedAgentInstallationPreflightTreatsAPIFailuresSafely(t *testing.T) {
	tests := map[string]func(client.ObjectList) bool{
		"DaemonSets":  func(list client.ObjectList) bool { _, ok := list.(*appsv1.DaemonSetList); return ok },
		"Deployments": func(list client.ObjectList) bool { _, ok := list.(*appsv1.DeploymentList); return ok },
		"mutating webhooks": func(list client.ObjectList) bool {
			_, ok := list.(*admissionregistrationv1.MutatingWebhookConfigurationList)
			return ok
		},
		"validating webhooks": func(list client.ObjectList) bool {
			_, ok := list.(*admissionregistrationv1.ValidatingWebhookConfigurationList)
			return ok
		},
		"DatadogAgents": func(list client.ObjectList) bool { _, ok := list.(*v2alpha1.DatadogAgentList); return ok },
	}
	for name, matches := range tests {
		t.Run(name, func(t *testing.T) {
			daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil)
			faultClient := &managedAgentInstallationFaultClient{
				Client: kubeClient,
				listError: func(list client.ObjectList) error {
					if matches(list) {
						return errors.New("API unavailable")
					}
					return nil
				},
			}
			daemon.apiReader = faultClient
			err := daemon.validateNoForeignDatadogInstallation(context.Background())
			require.ErrorContains(t, err, "API unavailable")
			var codedError interface{ ErrorCode() string }
			assert.False(t, errors.As(err, &codedError), "API uncertainty must not be reported as an existing installation")
		})
	}
}

func TestManagedAgentInstallationPreflightAllowsMissingDatadogAgentCRD(t *testing.T) {
	daemon, kubeClient, _ := testManagedAgentInstallationDaemon(nil)
	daemon.apiReader = &managedAgentInstallationFaultClient{
		Client: kubeClient,
		listError: func(list client.ObjectList) error {
			if _, ok := list.(*v2alpha1.DatadogAgentList); ok {
				return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: v2alpha1.GroupVersion.Group, Kind: "DatadogAgent"}}
			}
			return nil
		},
	}
	require.NoError(t, daemon.validateNoForeignDatadogInstallation(context.Background()))
}

func TestManagedAgentInstallationExistingInstallationOperationResponse(t *testing.T) {
	ctx := context.Background()
	foreign := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{
		Name: "existing-agent", Namespace: "monitoring",
		Labels: map[string]string{
			kubernetes.AppKubernetesNameLabelKey:      "datadog",
			kubernetes.AppKubernetesComponentLabelKey: "agent",
		},
	}}
	daemon, kubeClient, rcClient := testManagedAgentInstallationDaemon(
		[]*pbgo.PackageState{{Package: packageDatadogOperator}},
		testFleetCredentialSecret(),
		foreign,
	)
	raw := testManagedAgentInstallationIntent(t, testAddonInstallOperationID, managedAgentInstallationDesiredStateInstalled)
	putManagedAgentInstallationIntentConfigMap(t, kubeClient, raw)
	intent, config, digest, err := decodeManagedAgentInstallationIntent(raw, testManagedAgentInstallationIdentity)
	require.NoError(t, err)
	command := newManagedAgentInstallationCommand(intent, config, digest)
	require.NoError(t, daemon.writeManagedAgentInstallationState(ctx, managedAgentInstallationStateFromCommand(command, pbgo.TaskState_RUNNING, nil)))

	err = daemon.executeManagedAgentInstallationCommand(ctx, command)
	require.Error(t, err)
	persisted, readErr := daemon.readManagedAgentInstallationState(ctx)
	require.NoError(t, readErr)
	require.NotNil(t, persisted)
	assert.Equal(t, pbgo.TaskState_INVALID_STATE, persisted.TaskState)
	assert.Equal(t, existingInstallationErrorCode, persisted.ErrorCode)
	assert.Contains(t, persisted.Error, "existing Datadog installation")
	assert.Equal(t, pbgo.TaskState_INVALID_STATE, rcClient.state[0].GetTask().GetState())
}

func TestManagedAgentInstallationErrorCodeIsBackwardCompatible(t *testing.T) {
	state := managedAgentInstallationPersistedState{Error: "older error"}
	data := managedAgentInstallationStateData(state)
	assert.Empty(t, data[managedAgentInstallationStateErrorCodeKey])

	command := testManagedAgentInstallationCommand(t, testAddonInstallOperationID, managedAgentInstallationDesiredStateInstalled)
	coded := managedAgentInstallationStateFromCommand(command, pbgo.TaskState_INVALID_STATE, newExistingInstallationError("DaemonSet", "monitoring", "agent"))
	assert.Equal(t, existingInstallationErrorCode, coded.ErrorCode)
	assert.NotEmpty(t, coded.Error)
}
