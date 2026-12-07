// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package experimental

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/fake"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

func TestIsOrderedShutdownEnabled(t *testing.T) {
	key := getExperimentalAnnotationKey(ExperimentalOrderedShutdownSubkey)
	for value, want := range map[string]bool{"true": true, "TRUE": true, "false": false, "": false, "yes": false} {
		obj := &metav1.ObjectMeta{Annotations: map[string]string{key: value}}
		assert.Equal(t, want, IsOrderedShutdownEnabled(obj), "value %q", value)
	}
	assert.False(t, IsOrderedShutdownEnabled(&metav1.ObjectMeta{}))
}

func TestNativeSidecarsSupported(t *testing.T) {
	tests := []struct {
		name      string
		apiServer string
		kubelets  map[string]string
		want      bool
	}{
		{name: "1.29 everywhere", apiServer: "v1.29.0", kubelets: map[string]string{"a": "v1.29.0"}, want: true},
		{name: "managed provider suffixes", apiServer: "v1.30.4-gke.1348000", kubelets: map[string]string{"a": "v1.29.8-eks-a737599"}, want: true},
		{name: "no nodes", apiServer: "v1.33.1", want: true},
		{name: "old API server", apiServer: "v1.28.9", kubelets: map[string]string{"a": "v1.29.0"}, want: false},
		{name: "unknown API server", apiServer: "", kubelets: map[string]string{"a": "v1.29.0"}, want: false},
		{name: "one old kubelet", apiServer: "v1.30.0", kubelets: map[string]string{"a": "v1.30.0", "b": "v1.28.3"}, want: false},
		{name: "unknown kubelet", apiServer: "v1.30.0", kubelets: map[string]string{"a": ""}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reason := NativeSidecarsSupported(tt.apiServer, tt.kubelets)
			assert.Equal(t, tt.want, got, reason)
			assert.Equal(t, tt.want, reason == "", "reason %q", reason)
		})
	}
}

func container(name string) corev1.Container {
	return corev1.Container{Name: name, Image: name + ":1"}
}

func names(cs []corev1.Container) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestApplyOrderedShutdown(t *testing.T) {
	grace := int64(30)
	tmpl := &corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		TerminationGracePeriodSeconds: &grace,
		InitContainers:                []corev1.Container{container("init-volume"), container("init-config"), container("seccomp-setup")},
		Containers: []corev1.Container{
			container("trace-agent"), container("agent"), container("process-agent"), container("system-probe"), container("security-agent"),
		},
	}}
	tmpl.Spec.Containers[1].LivenessProbe = &corev1.Probe{PeriodSeconds: 15}
	tmpl.Spec.Containers[1].StartupProbe = constants.GetDefaultStartupProbe()
	manager := fake.NewPodTemplateManagers(t, *tmpl)

	ApplyOrderedShutdown(logr.Discard(), manager)
	spec := manager.PodTemplateSpec().Spec

	assert.Equal(t, []string{"system-probe"}, names(spec.Containers))
	assert.Nil(t, spec.Containers[0].RestartPolicy, "system-probe stays a regular container")
	assert.Equal(t, []string{"init-volume", "init-config", "seccomp-setup", "agent", "trace-agent", "process-agent", "security-agent"},
		names(spec.InitContainers), "real init containers first, then the core agent, then the others in order")
	for _, c := range spec.InitContainers[:3] {
		assert.Nil(t, c.RestartPolicy, "%s stays a run-to-completion init container", c.Name)
	}
	for _, c := range spec.InitContainers[3:] {
		require.NotNil(t, c.RestartPolicy, c.Name)
		assert.Equal(t, corev1.ContainerRestartPolicyAlways, *c.RestartPolicy, c.Name)
	}
	agent := spec.InitContainers[3]
	assert.Equal(t, int32(15), agent.LivenessProbe.PeriodSeconds, "container fields are kept")
	require.NotNil(t, agent.StartupProbe)
	def := constants.GetDefaultStartupProbe()
	assert.Equal(t, int32(1), agent.StartupProbe.PeriodSeconds)
	assert.Equal(t, int32(1), agent.StartupProbe.InitialDelaySeconds)
	assert.Equal(t, def.InitialDelaySeconds+def.PeriodSeconds*def.FailureThreshold,
		agent.StartupProbe.InitialDelaySeconds+agent.StartupProbe.PeriodSeconds*agent.StartupProbe.FailureThreshold,
		"same startup budget as the default probe")
	assert.Equal(t, def.ProbeHandler, agent.StartupProbe.ProbeHandler)
	assert.Equal(t, OrderedShutdownGracePeriodSeconds, *spec.TerminationGracePeriodSeconds, "30s grace period raised to 5 minutes")
	assert.Equal(t, "agent", manager.PodTemplateSpec().Annotations[DefaultContainerAnnotation])
}

func TestApplyOrderedShutdownKeepsUserStartupProbeAndDefaultContainer(t *testing.T) {
	userProbe := constants.GetDefaultStartupProbe()
	userProbe.FailureThreshold = 20
	tmpl := corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{DefaultContainerAnnotation: "trace-agent"}},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{container("agent"), container("system-probe"), container("trace-agent")},
		},
	}
	tmpl.Spec.Containers[0].StartupProbe = userProbe.DeepCopy()
	manager := fake.NewPodTemplateManagers(t, tmpl)

	ApplyOrderedShutdown(logr.Discard(), manager)

	assert.Equal(t, userProbe, manager.PodTemplateSpec().Spec.InitContainers[0].StartupProbe)
	assert.Equal(t, OrderedShutdownGracePeriodSeconds, *manager.PodTemplateSpec().Spec.TerminationGracePeriodSeconds, "unset grace period set to 5 minutes")
	assert.Equal(t, "trace-agent", manager.PodTemplateSpec().Annotations[DefaultContainerAnnotation])
}

func TestApplyOrderedShutdownKeepsLongerGracePeriod(t *testing.T) {
	grace := int64(600)
	tmpl := corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		TerminationGracePeriodSeconds: &grace,
		Containers:                    []corev1.Container{container("agent"), container("system-probe")},
	}}
	manager := fake.NewPodTemplateManagers(t, tmpl)

	ApplyOrderedShutdown(logr.Discard(), manager)

	assert.Equal(t, int64(600), *manager.PodTemplateSpec().Spec.TerminationGracePeriodSeconds)
}

func TestApplyOrderedShutdownNoOp(t *testing.T) {
	for name, containers := range map[string][]corev1.Container{
		"no system-probe":           {container("agent"), container("trace-agent")},
		"system-probe is the only":  {container("system-probe")},
		"single-container strategy": {container("unprivileged-single-agent")},
	} {
		t.Run(name, func(t *testing.T) {
			tmpl := corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				InitContainers: []corev1.Container{container("init-volume")},
				Containers:     containers,
			}}
			manager := fake.NewPodTemplateManagers(t, *tmpl.DeepCopy())

			ApplyOrderedShutdown(logr.Discard(), manager)

			assert.Equal(t, tmpl, *manager.PodTemplateSpec())
		})
	}
}
