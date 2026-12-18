// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2026-present Datadog, Inc.

package fleet

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

func TestPARActionUsesExperimentPlanning(t *testing.T) {
	dda := testDDAObject("")
	shared := []string{"com.example.existing"}
	dda.Spec.Features = &v2alpha1.DatadogFeatures{PrivateActionRunner: &v2alpha1.PrivateActionRunnerFeatureConfig{
		Enabled: new(true), ActionsAllowlist: &shared,
	}}
	d, _ := testDaemon(dda, map[string]installerConfig{"test-config": {ID: "test-config", Operations: []fleetManagementOperation{{
		Operation: OperationAddPARAction, Component: "clusterAgent", Action: "com.example.action", ResourceName: testDDANSN.Name, ResourceNamespace: testDDANSN.Namespace,
	}}}})
	op, err := d.resolveOperation(testStartRequest(), signalStartDatadogAgentExperiment)
	require.NoError(t, err)
	require.Equal(t, &parActionChange{Component: "clusterAgent", Action: "com.example.action"}, op.PARAction)
	plan, err := d.planStart(context.Background(), testStartRequest(), op)
	require.NoError(t, err)
	require.Equal(t, dda.ResourceVersion, plan.resourceVersion)
	require.Contains(t, string(plan.patch), "com.example.existing")
	require.Contains(t, string(plan.patch), "com.example.action")
	require.Contains(t, string(plan.patch), `"clusterAgent"`)
	_, err = d.resolveOperation(testStartRequest(), signalStopDatadogAgentExperiment)
	require.NoError(t, err)
	changed := testStartRequest()
	changed.Params.NamespacedName.Name = "another-datadog-agent"
	_, err = d.resolveOperation(changed, signalStartDatadogAgentExperiment)
	require.ErrorContains(t, err, "reviewed DatadogAgent resource")
}

func TestPARActionPreservesInheritedEntriesAndComponentScope(t *testing.T) {
	shared, own := []string{"com.example.shared", "com.example.shared"}, []string{"com.example.own"}
	for _, tc := range []struct {
		name      string
		component *v2alpha1.PrivateActionRunnerComponentConfig
		want      []string
	}{
		{name: "shared inheritance", want: []string{"com.example.shared", "com.example.shared", "com.example.action"}},
		{name: "component override", component: &v2alpha1.PrivateActionRunnerComponentConfig{ActionsAllowlist: &own}, want: []string{"com.example.own", "com.example.action"}},
		{name: "explicit empty", component: &v2alpha1.PrivateActionRunnerComponentConfig{ActionsAllowlist: new([]string{})}, want: []string{"com.example.action"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dda := &v2alpha1.DatadogAgent{Spec: v2alpha1.DatadogAgentSpec{Features: &v2alpha1.DatadogFeatures{
				PrivateActionRunner: &v2alpha1.PrivateActionRunnerFeatureConfig{Enabled: new(true), ActionsAllowlist: &shared, NodeAgent: tc.component},
			}}}
			before := dda.DeepCopy()
			change := parActionChange{Component: "nodeAgent", Action: "com.example.action"}
			patch, err := parActionConfig(dda, change)
			require.NoError(t, err)
			var got map[string]any
			require.NoError(t, json.Unmarshal(patch, &got))
			want, err := json.Marshal(map[string]any{"spec": map[string]any{"features": map[string]any{"privateActionRunner": map[string]any{"nodeAgent": map[string]any{"actionsAllowlist": tc.want}}}}})
			require.NoError(t, err)
			require.JSONEq(t, string(want), string(patch))
			require.Equal(t, before, dda)
			// A retry reads the new shared list instead of reusing an earlier snapshot.
			if tc.component == nil {
				latest := append([]string{}, shared...)
				latest = append(latest, "com.example.concurrent", change.Action)
				dda.Spec.Features.PrivateActionRunner.ActionsAllowlist = &latest
				patch, err = parActionConfig(dda, change)
				require.NoError(t, err)
				require.Contains(t, string(patch), "com.example.concurrent")
				require.JSONEq(t, `{"spec":{"features":{"privateActionRunner":{"nodeAgent":{"actionsAllowlist":["com.example.shared","com.example.shared","com.example.concurrent","com.example.action"]}}}}}`, string(patch))
			}
		})
	}
}

func TestPARActionRejectsUnreviewedOrUnsupportedChanges(t *testing.T) {
	for _, op := range []fleetManagementOperation{
		{Component: "both", Action: "com.example.action"},
		{Component: "nodeAgent", Action: "com.example.*"},
		{Component: "clusterAgent", Action: "com.example.action", Config: json.RawMessage(`{"spec":{}}`)},
	} {
		_, err := parsePARActionChange(op)
		require.Error(t, err)
	}
	_, err := parActionConfig(&v2alpha1.DatadogAgent{}, parActionChange{Component: "nodeAgent", Action: "com.example.action"})
	require.ErrorContains(t, err, "typed")
	dda := &v2alpha1.DatadogAgent{Spec: v2alpha1.DatadogAgentSpec{Features: &v2alpha1.DatadogFeatures{
		PrivateActionRunner: &v2alpha1.PrivateActionRunnerFeatureConfig{Enabled: new(false)},
	}}}
	_, err = parActionConfig(dda, parActionChange{Component: "clusterAgent", Action: "com.example.action"})
	require.ErrorContains(t, err, "enable")
	dda.Spec.Features.PrivateActionRunner.Enabled = new(true)
	dda.Spec.Override = map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
		v2alpha1.ClusterAgentComponentName: {CustomConfigurations: map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig{
			v2alpha1.ClusterAgentConfigFile: {ConfigData: new("private_action_runner:\n  actions_allowlist: [com.example.existing]\n")},
		}},
	}
	_, err = parActionConfig(dda, parActionChange{Component: "clusterAgent", Action: "com.example.action"})
	require.ErrorContains(t, err, "custom configuration")
}

func TestPAREnablePreservesOtherComponent(t *testing.T) {
	dda := testDDAObject("")
	dda.Annotations = map[string]string{"cluster-agent.datadoghq.com/private-action-runner-enabled": "true"}
	before := dda.DeepCopy()
	op, err := parsePARActionChange(fleetManagementOperation{Operation: OperationEnablePAR, Component: "nodeAgent"})
	require.NoError(t, err)
	patch, err := parActionConfig(dda, *op)
	require.NoError(t, err)
	require.JSONEq(t, `{"spec":{"features":{"privateActionRunner":{"nodeAgent":{"enabled":true},"clusterAgent":{"enabled":true}}}}}`, string(patch))
	require.Equal(t, before, dda)
	dda.Spec.Features = &v2alpha1.DatadogFeatures{PrivateActionRunner: &v2alpha1.PrivateActionRunnerFeatureConfig{Enabled: new(false)}}
	patch, err = parActionConfig(dda, *op)
	require.NoError(t, err)
	require.JSONEq(t, `{"spec":{"features":{"privateActionRunner":{"nodeAgent":{"enabled":true}}}}}`, string(patch))
}

func TestPAREnableRejectsUnreviewedMigration(t *testing.T) {
	dda := testDDAObject("")
	dda.Annotations = map[string]string{"cluster-agent.datadoghq.com/private-action-runner-configdata": "private_action_runner:\n  self_enroll: true"}
	_, err := parActionConfig(dda, parActionChange{Component: "nodeAgent", Enable: true})
	require.ErrorContains(t, err, "migrate legacy")
	_, err = parsePARActionChange(fleetManagementOperation{Operation: OperationEnablePAR, Component: "nodeAgent", Action: "com.example.action"})
	require.Error(t, err)
}
