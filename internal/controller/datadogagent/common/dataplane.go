// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package common

import (
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

// DataPlaneDisabledMinAgentVersion is the first Agent version that defaults `data_plane.enabled` to true in its Linux
// image. Older Agents default it to false, and their Data Plane preflight mode only runs while that false comes from
// the default, so an explicit DD_DATA_PLANE_ENABLED=false would turn preflight off without protecting anything.
const DataPlaneDisabledMinAgentVersion = "7.88.0-0"

// DataPlaneDisabledEnvVar returns DD_DATA_PLANE_ENABLED=false.
func DataPlaneDisabledEnvVar() corev1.EnvVar {
	return corev1.EnvVar{Name: DDDataPlaneEnabled, Value: "false"}
}

// ShouldSetDataPlaneDisabled reports whether the Operator should set DD_DATA_PLANE_ENABLED=false on a component that
// runs the Core Agent without the Agent Data Plane next to it.
//
// The Agent defaults `data_plane.enabled` to true in its Linux image, in which case the Core Agent hands DogStatsD to a
// Data Plane that isn't running. The Operator leaves the setting alone when:
//   - the component's Agent is older than DataPlaneDisabledMinAgentVersion, so it already defaults the setting to
//     false. An unparseable version (custom image) still gets the variable: on a newer Agent, leaving it unset would
//     silently drop DogStatsD traffic, while on an older one the explicit false only turns off the preflight check.
//   - the component's custom `datadog.yaml` sets `data_plane.enabled`, which the environment variable would override.
//     A `datadog.yaml` in a referenced ConfigMap can't be read from the spec and is not considered.
//
// Environment variables set by the user (`spec.global.env`, component and container overrides) are applied after the
// Operator's defaults and features, so callers must make sure they still win.
func ShouldSetDataPlaneDisabled(spec *v2alpha1.DatadogAgentSpec, componentName v2alpha1.ComponentName) bool {
	if !utils.IsAboveMinVersion(GetComponentVersionFromSpec(spec, componentName), DataPlaneDisabledMinAgentVersion, nil) {
		return false
	}
	return !dataPlaneEnabledSetInCustomConfig(spec, componentName)
}

func dataPlaneEnabledSetInCustomConfig(spec *v2alpha1.DatadogAgentSpec, componentName v2alpha1.ComponentName) bool {
	override := spec.Override[componentName]
	if override == nil {
		return false
	}
	customConfig, ok := override.CustomConfigurations[v2alpha1.AgentGeneralConfigFile]
	if !ok || customConfig.ConfigData == nil {
		return false
	}
	config := map[string]any{}
	if err := yaml.Unmarshal([]byte(*customConfig.ConfigData), &config); err != nil {
		return false
	}
	dataPlane, ok := config["data_plane"].(map[string]any)
	if !ok {
		return false
	}
	_, found := dataPlane["enabled"]
	return found
}
