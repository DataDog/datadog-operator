// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/version"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/defaults"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

func nodeWithKubelet(name, kubeletVersion string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: kubeletVersion}},
	}
}

func containerNames(cs []corev1.Container) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestReconcileV2AgentOrderedShutdown(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		apiServer   string
		nodes       []client.Object
		wantApplied bool
	}{
		{
			name:        "opted in on a supported cluster",
			annotations: map[string]string{"experimental.agent.datadoghq.com/ordered-shutdown": "true"},
			apiServer:   "v1.33.1",
			nodes:       []client.Object{nodeWithKubelet("a", "v1.33.1"), nodeWithKubelet("b", "v1.29.2")},
			wantApplied: true,
		},
		{
			name:        "not opted in",
			apiServer:   "v1.33.1",
			nodes:       []client.Object{nodeWithKubelet("a", "v1.33.1")},
			wantApplied: false,
		},
		{
			name:        "opted in with an old kubelet",
			annotations: map[string]string{"experimental.agent.datadoghq.com/ordered-shutdown": "true"},
			apiServer:   "v1.33.1",
			nodes:       []client.Object{nodeWithKubelet("a", "v1.33.1"), nodeWithKubelet("b", "v1.28.9")},
			wantApplied: false,
		},
		{
			name:        "opted in with an old API server",
			annotations: map[string]string{"experimental.agent.datadoghq.com/ordered-shutdown": "true"},
			apiServer:   "v1.28.9",
			nodes:       []client.Object{nodeWithKubelet("a", "v1.29.0")},
			wantApplied: false,
		},
		{
			name: "opted in on GKE Autopilot",
			annotations: map[string]string{
				"experimental.agent.datadoghq.com/ordered-shutdown": "true",
				"experimental.agent.datadoghq.com/autopilot":        "true",
			},
			apiServer:   "v1.33.1",
			nodes:       []client.Object{nodeWithKubelet("a", "v1.33.1")},
			wantApplied: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			ddai := newRolloutTestDDAI()
			ddai.Annotations = tt.annotations
			ddai.Spec.Global = &datadoghqv2alpha1.GlobalConfig{Credentials: &datadoghqv2alpha1.DatadogCredentials{
				APISecret: &datadoghqv2alpha1.SecretConfig{SecretName: "datadog-secret", KeyName: "api-key"},
			}}
			ddai.Spec.Override = map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride{
				datadoghqv2alpha1.NodeAgentComponentName: {Containers: map[apicommon.AgentContainerName]*datadoghqv2alpha1.DatadogAgentGenericContainer{
					apicommon.TraceAgentContainerName: {Env: []corev1.EnvVar{{Name: "FROM_OVERRIDE", Value: "1"}}},
				}},
			}
			defaults.DefaultDatadogAgentSpec(&ddai.Spec)

			r := newRolloutTestReconciler(false, tt.nodes...)
			r.platformInfo = kubernetes.NewPlatformInfo(&version.Info{GitVersion: tt.apiServer}, nil, nil)
			_, managers := r.setupDependencies(ctx, ddai)
			required := feature.RequiredComponents{Agent: feature.RequiredComponent{
				IsRequired: new(true),
				Containers: []apicommon.AgentContainerName{apicommon.CoreAgentContainerName, apicommon.TraceAgentContainerName, apicommon.SystemProbeContainerName},
			}}

			_, err := r.reconcileV2Agent(ctx, required, nil, ddai, managers, &datadoghqv1alpha1.DatadogAgentInternalStatus{}, "", make(map[string][]string))
			require.NoError(t, err)

			ds := &appsv1.DaemonSet{}
			require.NoError(t, r.client.Get(ctx, types.NamespacedName{Namespace: ddai.Namespace, Name: "dda-foo-agent"}, ds))
			spec := ds.Spec.Template.Spec
			if !tt.wantApplied {
				assert.Contains(t, containerNames(spec.Containers), "agent")
				assert.NotContains(t, ds.Spec.Template.Annotations, experimental.DefaultContainerAnnotation)
				for _, c := range spec.InitContainers {
					assert.Nil(t, c.RestartPolicy, c.Name)
				}
				return
			}
			assert.Equal(t, []string{"system-probe"}, containerNames(spec.Containers))
			assert.Equal(t, []string{"init-volume", "init-config", "seccomp-setup", "agent", "trace-agent"}, containerNames(spec.InitContainers))
			assert.Equal(t, "agent", ds.Spec.Template.Annotations[experimental.DefaultContainerAnnotation])
			assert.Equal(t, int32(1), spec.InitContainers[3].StartupProbe.PeriodSeconds, "fast core agent startup probe")
			assert.Equal(t, experimental.OrderedShutdownGracePeriodSeconds, *spec.TerminationGracePeriodSeconds)
			traceAgent := spec.InitContainers[4]
			assert.Contains(t, traceAgent.Env, corev1.EnvVar{Name: "FROM_OVERRIDE", Value: "1"}, "user overrides still apply")
			assert.Equal(t, corev1.ContainerRestartPolicyAlways, *traceAgent.RestartPolicy)
		})
	}
}
