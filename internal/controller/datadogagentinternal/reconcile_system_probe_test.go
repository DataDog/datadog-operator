// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagentinternal

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/yaml"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/defaults"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

const (
	spTestNS      = "ns-1"
	spTestAgentDS = "dda-foo-agent"
	spTestSPDS    = "dda-foo-system-probe"
	spAnnotation  = experimental.ExperimentalAnnotationPrefix + "/" + experimental.ExperimentalSystemProbeDaemonSetSubkey
)

// newSystemProbeTestDDAI returns a defaulted DDAI with NPM, USM and CWS on, on an Agent version that supports the split.
func newSystemProbeTestDDAI(split bool, mutate ...func(*datadoghqv1alpha1.DatadogAgentInternal)) *datadoghqv1alpha1.DatadogAgentInternal {
	ddai := &datadoghqv1alpha1.DatadogAgentInternal{
		TypeMeta:   metav1.TypeMeta{Kind: "DatadogAgentInternal", APIVersion: "datadoghq.com/v1alpha1"},
		ObjectMeta: metav1.ObjectMeta{Name: "dda-foo", Namespace: spTestNS, UID: "ddai-uid"},
		Spec: datadoghqv2alpha1.DatadogAgentSpec{
			Global: &datadoghqv2alpha1.GlobalConfig{Credentials: &datadoghqv2alpha1.DatadogCredentials{
				APISecret: &datadoghqv2alpha1.SecretConfig{SecretName: "datadog-secret", KeyName: "api-key"},
			}},
			Features: &datadoghqv2alpha1.DatadogFeatures{
				NPM: &datadoghqv2alpha1.NPMFeatureConfig{Enabled: ptr.To(true)},
				USM: &datadoghqv2alpha1.USMFeatureConfig{Enabled: ptr.To(true)},
				CWS: &datadoghqv2alpha1.CWSFeatureConfig{Enabled: ptr.To(true)},
			},
			Override: map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride{
				datadoghqv2alpha1.NodeAgentComponentName: {Image: &datadoghqv2alpha1.AgentImageConfig{Tag: "7.88.0"}},
			},
		},
	}
	if split {
		ddai.Annotations = map[string]string{spAnnotation: "true"}
	}
	for _, m := range mutate {
		m(ddai)
	}
	defaults.DefaultDatadogAgentSpec(&ddai.Spec)
	return ddai
}

// renderNodeAgent runs the real node Agent pipeline (features, overrides, split) against a fake client.
func renderNodeAgent(t *testing.T, r *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal, provider string) *datadoghqv1alpha1.DatadogAgentInternalStatus {
	t.Helper()
	return renderNodeAgentCtx(t, context.Background(), r, ddai, provider)
}

func renderNodeAgentCtx(t *testing.T, ctx context.Context, r *Reconciler, ddai *datadoghqv1alpha1.DatadogAgentInternal, provider string) *datadoghqv1alpha1.DatadogAgentInternalStatus {
	t.Helper()
	configured, enabled, required, _ := feature.BuildFeatures(ddai, &ddai.Spec, nil, r.reconcilerOptionsToFeatureOptions(ctx, ddai))
	_, managers := r.setupDependencies(ctx, ddai)
	status := &datadoghqv1alpha1.DatadogAgentInternalStatus{}
	_, err := r.reconcileV2Agent(ctx, required, append(configured, enabled...), ddai, managers, status, provider, map[string][]string{})
	require.NoError(t, err)
	return status
}

func getDS(t *testing.T, r *Reconciler, name string) *appsv1.DaemonSet {
	t.Helper()
	ds := &appsv1.DaemonSet{}
	if err := r.client.Get(context.Background(), types.NamespacedName{Namespace: spTestNS, Name: name}, ds); err != nil {
		return nil
	}
	return ds
}

func containerNames(cs []corev1.Container) []string {
	var names []string
	for _, c := range cs {
		names = append(names, c.Name)
	}
	return names
}

func findContainer(t *testing.T, pod corev1.PodSpec, name string) *corev1.Container {
	t.Helper()
	for i := range pod.Containers {
		if pod.Containers[i].Name == name {
			return &pod.Containers[i]
		}
	}
	t.Fatalf("container %s not found in %v", name, containerNames(pod.Containers))
	return nil
}

func envValue(c *corev1.Container, name string) (string, bool) {
	for _, e := range c.Env {
		if e.Name == name {
			return e.Value, true
		}
	}
	return "", false
}

func volume(pod corev1.PodSpec, name string) *corev1.Volume {
	for i := range pod.Volumes {
		if pod.Volumes[i].Name == name {
			return &pod.Volumes[i]
		}
	}
	return nil
}

func mount(c *corev1.Container, name string) *corev1.VolumeMount {
	for i := range c.VolumeMounts {
		if c.VolumeMounts[i].Name == name {
			return &c.VolumeMounts[i]
		}
	}
	return nil
}

func ddaiCondition(status *datadoghqv1alpha1.DatadogAgentInternalStatus, t string) *metav1.Condition {
	return condition.GetDDAICondition(status, t)
}

// The annotation absent or "false" gives the same node Agent DaemonSet, no system-probe
// DaemonSet and no conditions (byte-identity with main: TestSystemProbeSplit_AnnotationOff_MatchesMain).
func TestSystemProbeSplit_AnnotationOff_SameAsAbsent(t *testing.T) {
	for _, value := range []string{"", "false"} {
		t.Run("annotation="+value, func(t *testing.T) {
			ddai := newSystemProbeTestDDAI(false, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				if value != "" {
					d.Annotations = map[string]string{spAnnotation: value}
				}
			})
			r := newRolloutTestReconciler(true)
			status := renderNodeAgent(t, r, ddai, "")

			base := newSystemProbeTestDDAI(false)
			rBase := newRolloutTestReconciler(true)
			renderNodeAgent(t, rBase, base, "")

			got, want := getDS(t, r, spTestAgentDS), getDS(t, rBase, spTestAgentDS)
			require.NotNil(t, got)
			assert.Equal(t, want.Spec, got.Spec)
			assert.Equal(t, want.Annotations[constants.MD5AgentDeploymentAnnotationKey], got.Annotations[constants.MD5AgentDeploymentAnnotationKey])
			assert.Contains(t, containerNames(got.Spec.Template.Spec.Containers), string(apicommon.SystemProbeContainerName))
			assert.Nil(t, getDS(t, r, spTestSPDS))
			assert.Nil(t, ddaiCondition(status, common.SystemProbeDaemonSetSkippedConditionType))
			assert.Nil(t, ddaiCondition(status, common.SystemProbeDaemonSetReconcileConditionType))
		})
	}
}

// The annotation-off output must match origin/main. The golden file is the node Agent DaemonSet
// rendered by this same pipeline on origin/main (9a58d7d13) for the NPM+USM+CWS DDAI without the
// annotation. Regenerate it from a main checkout, never from this branch, when main changes the
// default path (for example after a rebase), from the repository root:
//
//	git worktree add --detach ~/.cache/worktrees/op-main origin/main
//	cp internal/controller/datadogagentinternal/testdata/render_main_golden_test.go.txt \
//	   ~/.cache/worktrees/op-main/internal/controller/datadogagentinternal/zz_golden_test.go
//	(cd ~/.cache/worktrees/op-main && GOLDEN_OUT=$OLDPWD/internal/controller/datadogagentinternal/testdata/node_agent_npm_usm_cws_main.yaml \
//	   go test ./internal/controller/datadogagentinternal/ -run TestZZGolden -count=1)
//	git worktree remove --force ~/.cache/worktrees/op-main
//
// Keep the DDAI in the generator in sync with newSystemProbeTestDDAI(false).
func TestSystemProbeSplit_AnnotationOff_MatchesMain(t *testing.T) {
	want, err := os.ReadFile("testdata/node_agent_npm_usm_cws_main.yaml")
	require.NoError(t, err)
	for _, value := range []string{"", "false"} {
		t.Run("annotation="+value, func(t *testing.T) {
			ddai := newSystemProbeTestDDAI(false, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				if value != "" {
					d.Annotations = map[string]string{spAnnotation: value}
				}
			})
			r := newRolloutTestReconciler(false)
			renderNodeAgent(t, r, ddai, "")
			ds := getDS(t, r, spTestAgentDS)
			got, err := yaml.Marshal(map[string]any{"labels": ds.Labels, "annotations": ds.Annotations, "spec": ds.Spec})
			require.NoError(t, err)
			assert.Equal(t, string(want), string(got))
		})
	}
}

func TestSystemProbeSplit_NPMUSMCWS(t *testing.T) {
	r := newRolloutTestReconciler(false)
	status := renderNodeAgent(t, r, newSystemProbeTestDDAI(true), "")

	node, sp := getDS(t, r, spTestAgentDS), getDS(t, r, spTestSPDS)
	require.NotNil(t, node)
	require.NotNil(t, sp)
	nodePod, spPod := node.Spec.Template.Spec, sp.Spec.Template.Spec

	// Containers and init containers.
	assert.NotContains(t, containerNames(nodePod.Containers), string(apicommon.SystemProbeContainerName), "split node Agent pod must not run system-probe (ordered shutdown #3854 becomes a no-op)")
	assert.NotContains(t, containerNames(nodePod.InitContainers), string(apicommon.SeccompSetupContainerName))
	assert.Equal(t, []string{string(apicommon.SystemProbeContainerName)}, containerNames(spPod.Containers))
	assert.Equal(t, []string{experimental.SystemProbeHostPathInitName, "init-volume", "init-config", "seccomp-setup"}, containerNames(spPod.InitContainers))

	// Pod-level settings.
	assert.True(t, spPod.HostPID)
	assert.Equal(t, nodePod.ServiceAccountName, spPod.ServiceAccountName)
	assert.Equal(t, nodePod.Tolerations, spPod.Tolerations)
	assert.Equal(t, nodePod.NodeSelector, spPod.NodeSelector)
	assert.Equal(t, nodePod.PriorityClassName, spPod.PriorityClassName)
	assert.NotContains(t, node.Spec.Template.Annotations, common.SystemProbeAppArmorAnnotationKey)

	// Volumes: seccomp moves, install-info stays on the node Agent, run path is private.
	for _, v := range []string{common.SeccompSecurityVolumeName, common.SeccompRootVolumeName} {
		assert.Nil(t, volume(nodePod, v), v)
		assert.NotNil(t, volume(spPod, v), v)
	}
	assert.NotNil(t, volume(nodePod, common.InstallInfoVolumeName))
	assert.Nil(t, volume(spPod, common.InstallInfoVolumeName))
	require.NotNil(t, volume(spPod, common.RunPathVolumeName))
	assert.NotNil(t, volume(spPod, common.RunPathVolumeName).EmptyDir)
	assert.NotNil(t, mount(&spPod.Containers[0], common.DogstatsdSocketVolumeName), "DSD UDS is on by default: dsdsocket on system-probe")

	// Shared hostPaths (O-1) in both pods.
	for _, pod := range []corev1.PodSpec{nodePod, spPod} {
		for name, path := range map[string]string{
			common.AuthVolumeName:                 "/var/run/datadog-system-probe/auth",
			common.SystemProbeSocketVolumeName:    "/var/run/datadog-system-probe/sysprobe",
			experimental.SystemProbeIPCVolumeName: "/var/run/datadog-system-probe/ipc",
		} {
			v := volume(pod, name)
			require.NotNil(t, v, name)
			require.NotNil(t, v.HostPath, name)
			assert.Equal(t, path, v.HostPath.Path)
			assert.Equal(t, corev1.HostPathDirectoryOrCreate, *v.HostPath.Type)
		}
	}
	spc := findContainer(t, spPod, string(apicommon.SystemProbeContainerName))
	assert.False(t, mount(spc, common.AuthVolumeName).ReadOnly, "system-probe auth mount must be rw")
	assert.False(t, mount(spc, experimental.SystemProbeIPCVolumeName).ReadOnly)
	core := findContainer(t, nodePod, string(apicommon.CoreAgentContainerName))
	assert.False(t, mount(core, experimental.SystemProbeIPCVolumeName).ReadOnly)
	assert.True(t, mount(core, common.SystemProbeSocketVolumeName).ReadOnly)

	// O-3: the host root is restricted to root from the system-probe init container.
	setup := spPod.InitContainers[0]
	assert.Contains(t, setup.Args[0], "chmod 0700 $d $d/*")
	assert.Contains(t, setup.Args[0], "chown root:root $d $d/*")
	assert.Equal(t, "/var/run/datadog-system-probe", volume(spPod, "sysprobe-root-dir").HostPath.Path)

	// Env contract.
	for _, c := range []*corev1.Container{core, spc} {
		v, _ := envValue(c, experimental.DDCmdSocketPath)
		assert.Equal(t, "/var/run/datadog-system-probe/ipc/cmd.socket", v, c.Name)
		v, _ = envValue(c, common.DDAgentIpcUseSocket)
		assert.Equal(t, "true", v, c.Name)
		v, _ = envValue(c, experimental.DDAgentIPCSocketPath)
		assert.Equal(t, "/var/run/datadog-system-probe/ipc/agent_ipc.socket", v, c.Name)
		v, _ = envValue(c, experimental.DDIPCCertFilePath)
		assert.Equal(t, "/etc/datadog-agent/auth/ipc_cert.pem", v, c.Name)
		v, _ = envValue(c, common.DDAuthTokenFilePath)
		assert.Equal(t, "/etc/datadog-agent/auth/token", v, c.Name)
		v, _ = envValue(c, common.DDSystemProbeSocket)
		assert.Equal(t, "/var/run/sysprobe/sysprobe.sock", v, c.Name)
		_, hasPort := envValue(c, common.DDAgentIpcPort)
		assert.False(t, hasPort, c.Name)
	}
	v, _ := envValue(spc, experimental.DDRemoteAgentServerListenURI)
	assert.Equal(t, "unix:///var/run/datadog-system-probe/ipc/system-probe.sock", v)
	_, coreHasListen := envValue(core, experimental.DDRemoteAgentServerListenURI)
	assert.False(t, coreHasListen)
	_, spHasHostname := envValue(spc, "DD_HOSTNAME")
	assert.False(t, spHasHostname)

	// Labels and selector: never component=agent on system-probe.
	for _, labels := range []map[string]string{sp.Labels, sp.Spec.Template.Labels, sp.Spec.Selector.MatchLabels} {
		assert.Equal(t, "system-probe", labels[apicommon.AgentDeploymentComponentLabelKey])
	}
	assert.Equal(t, "system-probe", sp.Spec.Template.Labels["app.kubernetes.io/component"])
	assert.Equal(t, spTestSPDS, sp.Spec.Selector.MatchLabels["app.kubernetes.io/instance"])
	assert.NotEqual(t, node.Spec.Selector.MatchLabels, sp.Spec.Selector.MatchLabels)
	require.Len(t, sp.OwnerReferences, 1)
	assert.Equal(t, "dda-foo", sp.OwnerReferences[0].Name)

	// Conditions.
	c := ddaiCondition(status, common.SystemProbeDaemonSetReconcileConditionType)
	require.NotNil(t, c)
	assert.Equal(t, metav1.ConditionTrue, c.Status)
	assert.Nil(t, ddaiCondition(status, common.SystemProbeDaemonSetSkippedConditionType))
}

func TestSystemProbeSplit_SkipReasons(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(*datadoghqv1alpha1.DatadogAgentInternal)
		provider string
		reason   string
	}{
		{
			name: "single container",
			// Single-container mode only applies without system-probe; the reason is checked first.
			mutate: func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				d.Spec.Global.ContainerStrategy = ptr.To(datadoghqv2alpha1.SingleContainerStrategy)
				disableSystemProbeFeatures(d)
			},
			reason: experimental.SkipReasonSingleContainer,
		},
		{
			name: "windows profile",
			mutate: func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				d.Labels = map[string]string{constants.ProfileLabelKey: "win"}
			},
			provider: "windows",
			reason:   experimental.SkipReasonWindows,
		},
		{
			name:   "no system-probe container",
			mutate: disableSystemProbeFeatures,
			reason: experimental.SkipReasonNoSystemProbeContainer,
		},
		{
			name: "gpu privileged mode",
			mutate: func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				d.Spec.Features.GPU = &datadoghqv2alpha1.GPUFeatureConfig{Enabled: ptr.To(true), PrivilegedMode: ptr.To(true)}
			},
			reason: experimental.SkipReasonGPUPrivilegedMode,
		},
		{
			name:     "gke autopilot",
			mutate:   func(*datadoghqv1alpha1.DatadogAgentInternal) {},
			provider: "gke-autopilot",
			reason:   experimental.SkipReasonGKEAutopilot,
		},
		{
			name: "agent version too old",
			mutate: func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].Image.Tag = "7.86.0"
			},
			reason: experimental.SkipReasonAgentVersionTooOld,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddai := newSystemProbeTestDDAI(true, tt.mutate)
			r := newRolloutTestReconciler(false)
			// A system-probe DaemonSet left over from an earlier split must be deleted.
			leftover := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: experimental.SystemProbeDaemonSetName(dsNameFor(ddai)), Namespace: spTestNS}}
			setOwner(ddai, leftover)
			require.NoError(t, r.client.Create(context.Background(), leftover))

			status := renderNodeAgent(t, r, ddai, tt.provider)

			assert.Nil(t, getDS(t, r, leftover.Name))
			c := ddaiCondition(status, common.SystemProbeDaemonSetSkippedConditionType)
			require.NotNil(t, c)
			assert.Equal(t, metav1.ConditionTrue, c.Status)
			assert.Equal(t, tt.reason, c.Reason)
			assert.Nil(t, ddaiCondition(status, common.SystemProbeDaemonSetReconcileConditionType))
		})
	}
}

func TestSystemProbeSplit_VersionGate(t *testing.T) {
	for tag, split := range map[string]bool{
		"7.80.0":          false,
		"7.87.1":          false,
		"7.88.0":          true,
		"7.99.0-rc.1":     true,
		"latest":          true, // unparseable: proceed
		"main-py3-abcdef": true, // unparseable custom/dev image: proceed
	} {
		t.Run(tag, func(t *testing.T) {
			ddai := newSystemProbeTestDDAI(true, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].Image.Tag = tag
			})
			r := newRolloutTestReconciler(false)
			renderNodeAgent(t, r, ddai, "")
			assert.Equal(t, split, getDS(t, r, spTestSPDS) != nil)
		})
	}
}

func TestSystemProbeSplit_AnnotationRemovedDeletesDaemonSet(t *testing.T) {
	r := newRolloutTestReconciler(false)
	renderNodeAgent(t, r, newSystemProbeTestDDAI(true), "")
	require.NotNil(t, getDS(t, r, spTestSPDS))

	status := renderNodeAgent(t, r, newSystemProbeTestDDAI(false), "")
	assert.Nil(t, getDS(t, r, spTestSPDS))
	assert.Contains(t, containerNames(getDS(t, r, spTestAgentDS).Spec.Template.Spec.Containers), string(apicommon.SystemProbeContainerName))
	assert.Nil(t, ddaiCondition(status, common.SystemProbeDaemonSetSkippedConditionType))
	assert.Nil(t, ddaiCondition(status, common.SystemProbeDaemonSetReconcileConditionType))
}

func TestSystemProbeSplit_DisabledNodeAgentDeletesDaemonSet(t *testing.T) {
	r := newRolloutTestReconciler(false)
	renderNodeAgent(t, r, newSystemProbeTestDDAI(true), "")
	require.NotNil(t, getDS(t, r, spTestSPDS))

	renderNodeAgent(t, r, newSystemProbeTestDDAI(true, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
		d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].Disabled = ptr.To(true)
	}), "")
	assert.Nil(t, getDS(t, r, spTestSPDS))
	assert.Nil(t, getDS(t, r, spTestAgentDS))
}

func TestSystemProbeSplit_DoesNotDeleteForeignDaemonSet(t *testing.T) {
	foreign := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: spTestSPDS, Namespace: spTestNS}}
	r := newRolloutTestReconciler(false, foreign)
	renderNodeAgent(t, r, newSystemProbeTestDDAI(false), "")
	assert.NotNil(t, getDS(t, r, spTestSPDS))
}

func TestSystemProbeSplit_Profile(t *testing.T) {
	ddai := newSystemProbeTestDDAI(true, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
		d.Name = "p1"
		d.Labels = map[string]string{constants.ProfileLabelKey: "p1"}
		// The DDA controller sets these on profile DDAIs (datadogagent/profile.go).
		d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].Name = ptr.To("p1-agent")
		d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].Labels = map[string]string{constants.ProfileLabelKey: "p1"}
		d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].Affinity = &corev1.Affinity{
			PodAntiAffinity: &corev1.PodAntiAffinity{RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
				LabelSelector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
					Key: apicommon.AgentDeploymentComponentLabelKey, Operator: metav1.LabelSelectorOpIn, Values: []string{"agent"},
				}}},
				TopologyKey: corev1.LabelHostname,
			}}},
		}
	})
	r := newRolloutTestReconciler(false)
	renderNodeAgent(t, r, ddai, "")

	node, sp := getDS(t, r, "p1-agent"), getDS(t, r, "p1-system-probe")
	require.NotNil(t, node)
	require.NotNil(t, sp)
	assert.Equal(t, "p1", sp.Spec.Template.Labels[constants.ProfileLabelKey])
	nodeTerm := node.Spec.Template.Spec.Affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution[0]
	spTerm := sp.Spec.Template.Spec.Affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution[0]
	assert.Equal(t, []string{"agent"}, nodeTerm.LabelSelector.MatchExpressions[0].Values)
	assert.Equal(t, []string{"system-probe"}, spTerm.LabelSelector.MatchExpressions[0].Values)
}

func TestSystemProbeSplit_VSockKeepsAuthHostPath(t *testing.T) {
	r := newRolloutTestReconciler(false)
	renderNodeAgent(t, r, newSystemProbeTestDDAI(true, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
		d.Spec.Global.UseVSock = ptr.To(true)
	}), "")
	for _, name := range []string{spTestAgentDS, spTestSPDS} {
		ds := getDS(t, r, name)
		require.NotNil(t, ds, name)
		assert.Equal(t, "/etc/datadog-agent/auth", volume(ds.Spec.Template.Spec, common.AuthVolumeName).HostPath.Path, name)
	}
}

func TestSystemProbeSplit_DogStatsDUDS(t *testing.T) {
	for _, uds := range []bool{true, false} {
		t.Run(fmt.Sprintf("uds=%v", uds), func(t *testing.T) {
			r := newRolloutTestReconciler(false)
			renderNodeAgent(t, r, newSystemProbeTestDDAI(true, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				d.Spec.Features.Dogstatsd = &datadoghqv2alpha1.DogstatsdFeatureConfig{
					UnixDomainSocketConfig: &datadoghqv2alpha1.UnixDomainSocketConfig{Enabled: ptr.To(uds)},
				}
			}), "")
			sp := getDS(t, r, spTestSPDS)
			require.NotNil(t, sp)
			spc := findContainer(t, sp.Spec.Template.Spec, string(apicommon.SystemProbeContainerName))
			assert.Equal(t, uds, mount(spc, common.DogstatsdSocketVolumeName) != nil)
			assert.Equal(t, uds, volume(sp.Spec.Template.Spec, common.DogstatsdSocketVolumeName) != nil)
			v, ok := envValue(spc, "DD_DOGSTATSD_SOCKET")
			assert.Equal(t, uds, ok)
			if uds {
				assert.True(t, strings.HasPrefix(v, "/var/run/datadog/"))
				core := findContainer(t, getDS(t, r, spTestAgentDS).Spec.Template.Spec, string(apicommon.CoreAgentContainerName))
				coreValue, _ := envValue(core, "DD_DOGSTATSD_SOCKET")
				assert.Equal(t, coreValue, v, "system-probe must use the core agent's DSD socket")
			}
		})
	}
}

func disableSystemProbeFeatures(d *datadoghqv1alpha1.DatadogAgentInternal) {
	d.Spec.Features.NPM.Enabled = ptr.To(false)
	d.Spec.Features.USM.Enabled = ptr.To(false)
	d.Spec.Features.CWS.Enabled = ptr.To(false)
	d.Spec.Features.ServiceDiscovery = &datadoghqv2alpha1.ServiceDiscoveryFeatureConfig{Enabled: ptr.To(false)}
}

func TestSystemProbeSplit_CWSCustomPoliciesMoveToSystemProbe(t *testing.T) {
	r := newRolloutTestReconciler(false)
	renderNodeAgent(t, r, newSystemProbeTestDDAI(true, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
		d.Spec.Features.CWS.CustomPolicies = &datadoghqv2alpha1.CustomConfig{ConfigMap: &datadoghqv2alpha1.ConfigMapConfig{Name: "my-policies"}}
	}), "")
	node, sp := getDS(t, r, spTestAgentDS), getDS(t, r, spTestSPDS)
	initArgs := func(ds *appsv1.DaemonSet) string {
		for _, c := range ds.Spec.Template.Spec.InitContainers {
			if c.Name == "init-volume" {
				return c.Args[0]
			}
		}
		return ""
	}
	assert.NotContains(t, initArgs(node), "runtime-security.d")
	assert.Contains(t, initArgs(sp), "runtime-security.d")
	hasCM := func(ds *appsv1.DaemonSet) bool {
		return slices.ContainsFunc(ds.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
			return v.ConfigMap != nil && v.ConfigMap.Name == "my-policies"
		})
	}
	assert.False(t, hasCM(node))
	assert.True(t, hasCM(sp))
}

func TestSystemProbeSplit_CustomConfigPruning(t *testing.T) {
	r := newRolloutTestReconciler(false)
	renderNodeAgent(t, r, newSystemProbeTestDDAI(true, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
		d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].CustomConfigurations = map[datadoghqv2alpha1.AgentConfigFileName]datadoghqv2alpha1.CustomConfig{
			datadoghqv2alpha1.AgentGeneralConfigFile:  {ConfigData: ptr.To("a: b")},
			datadoghqv2alpha1.SystemProbeConfigFile:   {ConfigData: ptr.To("c: d")},
			datadoghqv2alpha1.SecurityAgentConfigFile: {ConfigData: ptr.To("e: f")},
		}
	}), "")
	node, sp := getDS(t, r, spTestAgentDS), getDS(t, r, spTestSPDS)
	subPaths := func(c *corev1.Container) []string {
		var out []string
		for _, m := range c.VolumeMounts {
			if m.SubPath != "" && strings.HasSuffix(m.SubPath, ".yaml") {
				out = append(out, m.SubPath)
			}
		}
		slices.Sort(out)
		return out
	}
	assert.Equal(t, []string{"datadog.yaml", "system-probe.yaml"}, subPaths(findContainer(t, sp.Spec.Template.Spec, "system-probe")))
	// The core agent reads system-probe.yaml (process checks run in it on 7.88+); trace-agent does not.
	assert.Equal(t, []string{"datadog.yaml", "security-agent.yaml", "system-probe.yaml"}, subPaths(findContainer(t, node.Spec.Template.Spec, "agent")))
	assert.Equal(t, []string{"datadog.yaml", "security-agent.yaml"}, subPaths(findContainer(t, node.Spec.Template.Spec, "trace-agent")))
}

// Rollout independence: a change that only concerns one DaemonSet must not change the other one.
func TestSystemProbeSplit_RolloutIndependence(t *testing.T) {
	render := func(objs []corev1.ConfigMap, mutate ...func(*datadoghqv1alpha1.DatadogAgentInternal)) (string, string) {
		r := newRolloutTestReconciler(true)
		for i := range objs {
			require.NoError(t, r.client.Create(context.Background(), objs[i].DeepCopy()))
		}
		renderNodeAgent(t, r, newSystemProbeTestDDAI(true, mutate...), "")
		return getDS(t, r, spTestAgentDS).Annotations[constants.MD5AgentDeploymentAnnotationKey],
			getDS(t, r, spTestSPDS).Annotations[constants.MD5AgentDeploymentAnnotationKey]
	}
	cm := func(name, value string) corev1.ConfigMap {
		return corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: spTestNS}, Data: map[string]string{"k": value}}
	}
	seccomp, installInfo := "dda-foo-system-probe-seccomp", "dda-foo-install-info"
	baseNode, baseSP := render([]corev1.ConfigMap{cm(seccomp, "1"), cm(installInfo, "1")})

	node, sp := render([]corev1.ConfigMap{cm(seccomp, "2"), cm(installInfo, "1")})
	assert.Equal(t, baseNode, node, "seccomp change must not roll the node Agent")
	assert.NotEqual(t, baseSP, sp, "seccomp change must roll system-probe")

	node, sp = render([]corev1.ConfigMap{cm(seccomp, "1"), cm(installInfo, "2")})
	assert.NotEqual(t, baseNode, node, "install-info change must roll the node Agent")
	assert.Equal(t, baseSP, sp, "install-info change must not roll system-probe")

	coreEnv := func(d *datadoghqv1alpha1.DatadogAgentInternal) {
		d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].Containers = map[apicommon.AgentContainerName]*datadoghqv2alpha1.DatadogAgentGenericContainer{
			apicommon.CoreAgentContainerName: {Env: []corev1.EnvVar{{Name: "DD_FOO", Value: "bar"}}},
		}
	}
	node, sp = render([]corev1.ConfigMap{cm(seccomp, "1"), cm(installInfo, "1")}, coreEnv)
	assert.NotEqual(t, baseNode, node)
	assert.Equal(t, baseSP, sp, "core-agent-only override must not roll system-probe")

	spEnv := func(d *datadoghqv1alpha1.DatadogAgentInternal) {
		d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName].Containers = map[apicommon.AgentContainerName]*datadoghqv2alpha1.DatadogAgentGenericContainer{
			apicommon.SystemProbeContainerName: {Env: []corev1.EnvVar{{Name: "DD_FOO", Value: "bar"}}},
		}
	}
	node, sp = render([]corev1.ConfigMap{cm(seccomp, "1"), cm(installInfo, "1")}, spEnv)
	assert.Equal(t, baseNode, node, "system-probe-only override must not roll the node Agent")
	assert.NotEqual(t, baseSP, sp)

	// extraConfd/extraChecksd: adding the ConfigMap or editing it rolls only the node Agent.
	extraConfd := func(d *datadoghqv1alpha1.DatadogAgentInternal) {
		o := d.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName]
		o.ExtraConfd = &datadoghqv2alpha1.MultiCustomConfig{ConfigMap: &datadoghqv2alpha1.ConfigMapConfig{Name: "my-confd"}}
		o.ExtraChecksd = &datadoghqv2alpha1.MultiCustomConfig{ConfigMap: &datadoghqv2alpha1.ConfigMapConfig{Name: "my-checksd"}}
	}
	confd1, confdSP1 := render([]corev1.ConfigMap{cm(seccomp, "1"), cm(installInfo, "1"), cm("my-confd", "1"), cm("my-checksd", "1")}, extraConfd)
	assert.NotEqual(t, baseNode, confd1)
	assert.Equal(t, baseSP, confdSP1, "adding extraConfd/extraChecksd must not roll system-probe")
	confd2, confdSP2 := render([]corev1.ConfigMap{cm(seccomp, "1"), cm(installInfo, "1"), cm("my-confd", "2"), cm("my-checksd", "2")}, extraConfd)
	assert.NotEqual(t, confd1, confd2, "an extraConfd edit must roll the node Agent")
	assert.Equal(t, baseSP, confdSP2, "an extraConfd edit must not roll system-probe")
}

// The unchanged-DaemonSet path must go through the status func: reconciling an unchanged
// system-probe DaemonSet must never write the node Agent status.
func TestSystemProbeSplit_UnchangedDoesNotTouchAgentStatus(t *testing.T) {
	r := newRolloutTestReconciler(false)
	renderNodeAgent(t, r, newSystemProbeTestDDAI(true), "")
	sp := getDS(t, r, spTestSPDS)

	status := &datadoghqv1alpha1.DatadogAgentInternalStatus{}
	_, err := r.createOrUpdateDaemonset(context.Background(), newSystemProbeTestDDAI(true), regenerate(t, r, sp), status, updateDSStatusV2WithSystemProbe)
	require.NoError(t, err)
	assert.Nil(t, status.Agent)
	c := ddaiCondition(status, common.SystemProbeDaemonSetReconcileConditionType)
	require.NotNil(t, c)
	assert.Equal(t, "DaemonsetUpToDate", c.Reason)
}

// regenerate returns the desired form of a live DaemonSet (no server-set fields) so it hashes the same.
func regenerate(t *testing.T, r *Reconciler, live *appsv1.DaemonSet) *appsv1.DaemonSet {
	t.Helper()
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: live.Name, Namespace: live.Namespace, Labels: live.Labels},
		Spec:       *live.Spec.DeepCopy(),
	}
	return ds
}

func dsNameFor(ddai *datadoghqv1alpha1.DatadogAgentInternal) string {
	if o := ddai.Spec.Override[datadoghqv2alpha1.NodeAgentComponentName]; o != nil && o.Name != nil {
		return *o.Name
	}
	return ddai.Name + "-agent"
}

func setOwner(ddai *datadoghqv1alpha1.DatadogAgentInternal, ds *appsv1.DaemonSet) {
	ds.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: "datadoghq.com/v1alpha1", Kind: "DatadogAgentInternal", Name: ddai.Name, UID: ddai.UID,
		Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
	}}
}

// The skip warning is logged when the skip reason is new or changes, not on every reconcile.
func TestSystemProbeSplit_SkipWarningLoggedOnChange(t *testing.T) {
	count := 0
	logger := funcr.New(func(_, args string) {
		if strings.Contains(args, "requested but skipped") {
			count++
		}
	}, funcr.Options{})
	ctx := ctrl.LoggerInto(context.Background(), logger)
	r := newRolloutTestReconciler(false)
	ddai := newSystemProbeTestDDAI(true)
	nodeDS := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: spTestAgentDS, Namespace: spTestNS}}
	status := &datadoghqv1alpha1.DatadogAgentInternalStatus{}

	for _, reason := range []string{experimental.SkipReasonAgentVersionTooOld, experimental.SkipReasonAgentVersionTooOld, experimental.SkipReasonGPUPrivilegedMode} {
		// newStatus starts from the previous status, as in reconcileInstance.
		status = status.DeepCopy()
		require.NoError(t, r.cleanupSystemProbeDaemonSet(ctx, ddai, nodeDS, status, reason))
	}
	assert.Equal(t, 2, count, "logged for the first reason and for the changed reason only")
}

// A-2 dyninst: unix:// trace-agent URLs are unsupported, so system-probe reaches the trace-agent
// through the node IP (DD_AGENT_HOST from status.hostIP), with a warning when the APM hostPort is off.
func TestSystemProbeSplit_DyninstAgentHost(t *testing.T) {
	for name, tt := range map[string]struct {
		dyninst, apmHostPort, warn bool
	}{
		"dyninst with APM hostPort":    {dyninst: true, apmHostPort: true},
		"dyninst without APM hostPort": {dyninst: true, warn: true},
		"no dyninst":                   {},
	} {
		t.Run(name, func(t *testing.T) {
			warned := false
			logger := funcr.New(func(_, args string) {
				if strings.Contains(args, "APM hostPort is not enabled") {
					warned = true
				}
			}, funcr.Options{})
			r := newRolloutTestReconciler(false)
			renderNodeAgentCtx(t, ctrl.LoggerInto(context.Background(), logger), r, newSystemProbeTestDDAI(true, func(d *datadoghqv1alpha1.DatadogAgentInternal) {
				// A distinct UID per case: the warning is deduplicated per object.
				d.UID = types.UID("dyninst-" + name)
				d.Spec.Features.DynamicInstrumentation = &datadoghqv2alpha1.DynamicInstrumentationFeatureConfig{Enabled: ptr.To(tt.dyninst)}
				d.Spec.Features.APM = &datadoghqv2alpha1.APMFeatureConfig{
					Enabled:        ptr.To(true),
					HostPortConfig: &datadoghqv2alpha1.HostPortConfig{Enabled: ptr.To(tt.apmHostPort)},
				}
			}), "")
			assert.Equal(t, tt.warn, warned)
			sp := getDS(t, r, spTestSPDS)
			require.NotNil(t, sp)
			spc := findContainer(t, sp.Spec.Template.Spec, string(apicommon.SystemProbeContainerName))
			var agentHost *corev1.EnvVar
			for i := range spc.Env {
				if spc.Env[i].Name == "DD_AGENT_HOST" {
					agentHost = &spc.Env[i]
				}
			}
			if !tt.dyninst {
				assert.Nil(t, agentHost)
				return
			}
			require.NotNil(t, agentHost)
			require.NotNil(t, agentHost.ValueFrom)
			require.NotNil(t, agentHost.ValueFrom.FieldRef)
			assert.Equal(t, "status.hostIP", agentHost.ValueFrom.FieldRef.FieldPath)
			assert.Empty(t, agentHost.Value)
		})
	}
}
