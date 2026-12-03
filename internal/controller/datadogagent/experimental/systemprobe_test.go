// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package experimental

import (
	"slices"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
)

func TestSystemProbeDaemonSetName(t *testing.T) {
	assert.Equal(t, "dda-system-probe", SystemProbeDaemonSetName("dda-agent"))
	assert.Equal(t, "p1-system-probe", SystemProbeDaemonSetName("p1-agent"))
	assert.Equal(t, "custom-system-probe", SystemProbeDaemonSetName("custom"))
}

func TestApplySystemProbeSplit_AnnotationOffReturnsInput(t *testing.T) {
	ds := testDaemonSet()
	before := ds.DeepCopy()
	for _, ann := range []map[string]string{nil, {getExperimentalAnnotationKey(ExperimentalSystemProbeDaemonSetSubkey): "false"}} {
		node, sp, reason := ApplySystemProbeSplit(logr.Discard(), &metav1.ObjectMeta{Annotations: ann}, nil, ds, false, false, false)
		assert.Same(t, ds, node)
		assert.Nil(t, sp)
		assert.Empty(t, reason)
		assert.Equal(t, before, ds)
	}
}

// The core agent and process-agent keep system-probe.yaml (they read it); other node containers drop it.
func TestApplySystemProbeSplit_CustomConfigOnProcessAgent(t *testing.T) {
	ds := testDaemonSet()
	node, sp, reason := ApplySystemProbeSplit(logr.Discard(), optIn(), nil, ds, false, false, false)
	require.Empty(t, reason)
	require.NotNil(t, sp)
	files := func(c corev1.Container) []string {
		var out []string
		for _, m := range c.VolumeMounts {
			if m.SubPath != "" {
				out = append(out, m.SubPath)
			}
		}
		return out
	}
	byName := map[string]corev1.Container{}
	for _, c := range node.Spec.Template.Spec.Containers {
		byName[c.Name] = c
	}
	assert.ElementsMatch(t, []string{"datadog.yaml", "system-probe.yaml"}, files(byName["process-agent"]))
	assert.ElementsMatch(t, []string{"datadog.yaml", "system-probe.yaml"}, files(byName["agent"]), "the core agent reads system-probe.yaml")
	assert.ElementsMatch(t, []string{"datadog.yaml", "system-probe.yaml"}, files(sp.Spec.Template.Spec.Containers[0]))
	// process-agent has configsync env, so it dials the agent_ipc socket through a read-only mount.
	var ipc *corev1.VolumeMount
	for i, m := range byName["process-agent"].VolumeMounts {
		if m.Name == SystemProbeIPCVolumeName {
			ipc = &byName["process-agent"].VolumeMounts[i]
		}
	}
	require.NotNil(t, ipc)
	assert.True(t, ipc.ReadOnly)
	for _, e := range byName["process-agent"].Env {
		assert.NotEqual(t, common.DDAgentIpcPort, e.Name)
	}
}

// CSPM with security-agent as the target keeps compliance.d on the node Agent pod; the copy into
// a directory only system-probe reads moves to the system-probe pod.
func TestPruneInitVolumeCopies(t *testing.T) {
	spec := &corev1.PodSpec{InitContainers: []corev1.Container{{
		Name: "init-volume",
		Args: []string{"cp -vnr /etc/datadog-agent /opt;cp -v /etc/datadog-agent-runtime-policies/* /opt/datadog-agent/runtime-security.d/;cp -v /etc/datadog-agent-compliance-benchmarks/* /opt/datadog-agent/compliance.d/"},
		VolumeMounts: []corev1.VolumeMount{
			{Name: common.ConfigVolumeName, MountPath: "/opt/datadog-agent"},
			{Name: "customruntimepoliciesdir", MountPath: "/etc/datadog-agent-runtime-policies"},
			{Name: "runtimepoliciesdir", MountPath: "/opt/datadog-agent/runtime-security.d"},
			{Name: "complianceconfigdir", MountPath: "/etc/datadog-agent-compliance-benchmarks"},
			{Name: "compliancedir", MountPath: "/opt/datadog-agent/compliance.d"},
		},
	}}}
	pruneInitVolumeCopies(spec, func(v string) bool { return v == "compliancedir" })
	init := spec.InitContainers[0]
	assert.Equal(t, "cp -vnr /etc/datadog-agent /opt;cp -v /etc/datadog-agent-compliance-benchmarks/* /opt/datadog-agent/compliance.d/", init.Args[0])
	var names []string
	for _, m := range init.VolumeMounts {
		names = append(names, m.Name)
	}
	assert.Equal(t, []string{common.ConfigVolumeName, "complianceconfigdir", "compliancedir"}, names)
}

func TestRewriteAntiAffinity(t *testing.T) {
	sel := func(v string) *metav1.LabelSelector {
		return &metav1.LabelSelector{
			MatchLabels:      map[string]string{apicommon.AgentDeploymentComponentLabelKey: v},
			MatchExpressions: []metav1.LabelSelectorRequirement{{Key: apicommon.AgentDeploymentComponentLabelKey, Operator: metav1.LabelSelectorOpIn, Values: []string{v, "other"}}},
		}
	}
	aff := &corev1.Affinity{PodAntiAffinity: &corev1.PodAntiAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution:  []corev1.PodAffinityTerm{{LabelSelector: sel("agent")}},
		PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{PodAffinityTerm: corev1.PodAffinityTerm{LabelSelector: sel("agent")}}},
	}}
	rewriteAntiAffinity(aff)
	for _, s := range []*metav1.LabelSelector{
		aff.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution[0].LabelSelector,
		aff.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution[0].PodAffinityTerm.LabelSelector,
	} {
		assert.Equal(t, "system-probe", s.MatchLabels[apicommon.AgentDeploymentComponentLabelKey])
		assert.Equal(t, []string{"system-probe", "other"}, s.MatchExpressions[0].Values)
	}
	rewriteAntiAffinity(nil) // no panic
}

func optIn() metav1.Object {
	return &metav1.ObjectMeta{Annotations: map[string]string{getExperimentalAnnotationKey(ExperimentalSystemProbeDaemonSetSubkey): "true"}}
}

func testDaemonSet() *appsv1.DaemonSet {
	custom := func(file string) corev1.VolumeMount {
		return corev1.VolumeMount{Name: "dda-" + file + "-nodeagent", MountPath: "/etc/datadog-agent/" + file, SubPath: file}
	}
	container := func(name string, extra ...corev1.EnvVar) corev1.Container {
		return corev1.Container{
			Name:  name,
			Image: "gcr.io/datadoghq/agent:7.88.0",
			Env:   append([]corev1.EnvVar{{Name: common.DDAuthTokenFilePath, Value: "/etc/datadog-agent/auth/token"}}, extra...),
			VolumeMounts: []corev1.VolumeMount{
				{Name: common.AuthVolumeName, MountPath: common.AuthVolumePath, ReadOnly: name != "agent"},
				custom("datadog.yaml"), custom("system-probe.yaml"),
			},
		}
	}
	labels := map[string]string{apicommon.AgentDeploymentComponentLabelKey: "agent", "app.kubernetes.io/instance": "dda-agent"}
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "dda-agent", Namespace: "ns", Labels: labels},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{Name: "init-volume", Image: "gcr.io/datadoghq/agent:7.88.0", Args: []string{"cp -vnr /etc/datadog-agent /opt"}}},
					Containers: []corev1.Container{
						container("agent"),
						container("process-agent", corev1.EnvVar{Name: common.DDAgentIpcPort, Value: "5009"}),
						container(string(apicommon.SystemProbeContainerName)),
					},
					Volumes: []corev1.Volume{
						{Name: common.AuthVolumeName, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
						{Name: "dda-datadog.yaml-nodeagent"}, {Name: "dda-system-probe.yaml-nodeagent"},
					},
				},
			},
		},
	}
}

func TestApplySystemProbeSplit_DyninstWarnsWithoutAPMHostPort(t *testing.T) {
	for name, hostPort := range map[string]bool{"hostPort on": true, "hostPort off": false} {
		t.Run(name, func(t *testing.T) {
			var logs []string
			logger := funcr.New(func(_, args string) { logs = append(logs, args) }, funcr.Options{})
			ds := testDaemonSet()
			sp := &ds.Spec.Template.Spec.Containers[2]
			sp.Env = append(sp.Env, corev1.EnvVar{Name: ddDynamicInstrumentationEnabled, Value: "true"})
			spec := &v2alpha1.DatadogAgentSpec{Features: &v2alpha1.DatadogFeatures{APM: &v2alpha1.APMFeatureConfig{
				Enabled: new(true), HostPortConfig: &v2alpha1.HostPortConfig{Enabled: new(hostPort)},
			}}}
			obj := optIn()
			obj.(*metav1.ObjectMeta).Name = "dyninst-" + name
			_, spDS, reason := ApplySystemProbeSplit(logger, obj, spec, ds, false, false, false)
			require.Empty(t, reason)
			require.NotNil(t, spDS)
			warned := slices.ContainsFunc(logs, func(l string) bool { return strings.Contains(l, "APM hostPort is not enabled") })
			assert.Equal(t, !hostPort, warned)
		})
	}
}

// The dyninst warning is logged when it starts applying, not on every reconcile, and again after
// it stopped applying and came back.
func TestApplySystemProbeSplit_DyninstWarningLoggedOnChange(t *testing.T) {
	obj := optIn()
	obj.(*metav1.ObjectMeta).Name = "dyninst-dedupe"
	count := 0
	logger := funcr.New(func(_, args string) {
		if strings.Contains(args, "APM hostPort is not enabled") {
			count++
		}
	}, funcr.Options{})
	run := func(dyninst bool) {
		ds := testDaemonSet()
		if dyninst {
			sp := &ds.Spec.Template.Spec.Containers[2]
			sp.Env = append(sp.Env, corev1.EnvVar{Name: ddDynamicInstrumentationEnabled, Value: "true"})
		}
		_, spDS, _ := ApplySystemProbeSplit(logger, obj, &v2alpha1.DatadogAgentSpec{}, ds, false, false, false)
		require.NotNil(t, spDS)
	}
	run(true)
	run(true)
	assert.Equal(t, 1, count, "logged once while the condition holds")
	run(false)
	run(true)
	assert.Equal(t, 2, count, "logged again when the condition comes back")

	// The split stops applying (here a GKE Autopilot skip) and comes back: logged again.
	_, spDS, reason := ApplySystemProbeSplit(logger, obj, &v2alpha1.DatadogAgentSpec{}, testDaemonSet(), false, false, true)
	require.Nil(t, spDS)
	require.Equal(t, SkipReasonGKEAutopilot, reason)
	run(true)
	assert.Equal(t, 3, count, "logged again after the split stopped applying")
}

func TestApplySystemProbeSplit_GKEAutopilotSkips(t *testing.T) {
	ds := testDaemonSet()
	before := ds.DeepCopy()
	node, sp, reason := ApplySystemProbeSplit(logr.Discard(), optIn(), nil, ds, false, false, true)
	assert.Equal(t, SkipReasonGKEAutopilot, reason)
	assert.Nil(t, sp)
	assert.Equal(t, before, node, "a skip leaves the node Agent DaemonSet unchanged")
}
