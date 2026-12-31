// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2026-present Datadog, Inc.

package fleet

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	v2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
)

var exactPARAction = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+){2,}$`)

type parActionChange struct {
	Component string
	Action    string
	Enable    bool
}

func parsePARActionChange(operation fleetManagementOperation) (*parActionChange, error) {
	if operation.Component != "nodeAgent" && operation.Component != "clusterAgent" {
		return nil, errors.New("PAR configuration requires nodeAgent or clusterAgent")
	}
	if operation.Operation == OperationEnablePAR {
		if operation.Action != "" || (len(operation.Config) != 0 && string(operation.Config) != "null") {
			return nil, errors.New("enable-par accepts only a component")
		}
		return &parActionChange{Component: operation.Component, Enable: true}, nil
	}
	if len(operation.Action) > 1024 || !exactPARAction.MatchString(operation.Action) {
		return nil, errors.New("add-par-action requires an exact action FQN")
	}
	if len(operation.Config) != 0 && string(operation.Config) != "null" {
		return nil, errors.New("add-par-action does not accept a configuration replacement")
	}
	return &parActionChange{Component: operation.Component, Action: operation.Action}, nil
}

// Read the latest inherited list inside the resourceVersion-protected experiment
// plan, including every conflict retry. Never use a list supplied by the caller.
func parActionConfig(dda *v2alpha1.DatadogAgent, change parActionChange) (json.RawMessage, error) {
	if change.Enable {
		return enablePARConfig(dda, change.Component)
	}
	if dda.Spec.Features == nil || dda.Spec.Features.PrivateActionRunner == nil {
		return nil, errors.New("add-par-action requires typed privateActionRunner configuration; migrate legacy settings first")
	}
	feature := dda.Spec.Features.PrivateActionRunner
	component := feature.NodeAgent
	componentName, configFile := v2alpha1.NodeAgentComponentName, v2alpha1.AgentGeneralConfigFile
	if change.Component == "clusterAgent" {
		component = feature.ClusterAgent
		componentName, configFile = v2alpha1.ClusterAgentComponentName, v2alpha1.ClusterAgentConfigFile
	}
	enabled, entries := feature.Enabled != nil && *feature.Enabled, feature.ActionsAllowlist
	if component != nil {
		if component.Enabled != nil {
			enabled = *component.Enabled
		}
		if component.ActionsAllowlist != nil {
			entries = component.ActionsAllowlist
		}
	}
	if !enabled {
		return nil, errors.New("enable Private Action Runner on the selected component before adding an action")
	}
	if entries == nil {
		if override := dda.Spec.Override[componentName]; override != nil {
			if _, raw := override.CustomConfigurations[configFile]; raw {
				return nil, errors.New("add-par-action cannot replace an allowlist inherited from custom configuration")
			}
		}
	}
	current := []string{}
	if entries != nil {
		current = slices.Clone(*entries)
	}
	if !slices.Contains(current, change.Action) {
		current = append(current, change.Action)
	}
	return json.Marshal(map[string]any{"spec": map[string]any{"features": map[string]any{
		"privateActionRunner": map[string]any{change.Component: map[string]any{"actionsAllowlist": current}},
	}}})
}

// Introducing a typed feature block changes precedence for both components.
// Preserve simple legacy enablement and refuse migrations whose configuration
// cannot be represented by an enabled flag alone.
func enablePARConfig(dda *v2alpha1.DatadogAgent, component string) (json.RawMessage, error) {
	feature := map[string]any{component: map[string]any{"enabled": true}}
	if dda.Spec.Features == nil || dda.Spec.Features.PrivateActionRunner == nil {
		annotations := dda.GetAnnotations()
		for _, key := range []string{featureutils.PrivateActionRunnerConfigDataAnnotation, featureutils.ClusterAgentPrivateActionRunnerConfigDataAnnotation} {
			if _, exists := annotations[key]; exists {
				return nil, errors.New("migrate legacy PAR configuration data before enabling through Fleet")
			}
		}
		if featureutils.IsKubernetesActionsPAREnabled(&dda.Spec) {
			return nil, errors.New("migrate Kubernetes Actions PAR configuration before enabling through Fleet")
		}
		for name, file := range map[v2alpha1.ComponentName]v2alpha1.AgentConfigFileName{
			v2alpha1.NodeAgentComponentName:    v2alpha1.AgentGeneralConfigFile,
			v2alpha1.ClusterAgentComponentName: v2alpha1.ClusterAgentConfigFile,
		} {
			if override := dda.Spec.Override[name]; override != nil {
				if _, exists := override.CustomConfigurations[file]; exists {
					return nil, errors.New("migrate custom Agent configuration before enabling PAR through Fleet")
				}
			}
		}
		feature["nodeAgent"] = map[string]any{"enabled": component == "nodeAgent" || featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnablePrivateActionRunnerAnnotation)}
		feature["clusterAgent"] = map[string]any{"enabled": component == "clusterAgent" || featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnableClusterAgentPrivateActionRunnerAnnotation)}
	}
	return json.Marshal(map[string]any{"spec": map[string]any{"features": map[string]any{"privateActionRunner": feature}}})
}
