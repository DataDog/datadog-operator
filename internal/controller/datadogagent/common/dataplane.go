// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package common

import (
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

// DataPlaneDisabledEnvVar returns DD_DATA_PLANE_ENABLED=false.
func DataPlaneDisabledEnvVar() corev1.EnvVar {
	return corev1.EnvVar{Name: DDDataPlaneEnabled, Value: "false"}
}

// ShouldSetDataPlaneDisabled reports whether the Operator should set DD_DATA_PLANE_ENABLED=false on a workload that
// runs the Core Agent without the Agent Data Plane, given the override that provides its custom `datadog.yaml`.
//
// The Agent defaults `data_plane.enabled` to true in its Linux image, so without the variable the Core Agent would hand
// DogStatsD to a Data Plane that isn't running, or start one against the Operator's decision. The Operator leaves the
// setting alone when the inline custom `datadog.yaml` sets `data_plane.enabled`, which the environment variable would
// override. See DataPlaneCustomConfigUnchecked for a `datadog.yaml` in a referenced ConfigMap.
//
// Environment variables set by the user (`spec.global.env`, component, container and group overrides) are applied
// after the Operator's defaults and features, so callers must make sure they still win.
func ShouldSetDataPlaneDisabled(override *v2alpha1.DatadogAgentComponentOverride) bool {
	customConfig, ok := datadogYAML(override)
	if !ok || customConfig.ConfigData == nil {
		return true
	}
	config := map[string]any{}
	if err := yaml.Unmarshal([]byte(*customConfig.ConfigData), &config); err != nil {
		return true
	}
	dataPlane, ok := config["data_plane"].(map[string]any)
	if !ok {
		return true
	}
	_, found := dataPlane["enabled"]
	return !found
}

// DataPlaneCustomConfigUnchecked reports whether the override's custom `datadog.yaml` comes from a referenced
// ConfigMap. Its contents can't be read from the spec, so a `data_plane.enabled` in it is overridden by the Operator's
// explicit false.
func DataPlaneCustomConfigUnchecked(override *v2alpha1.DatadogAgentComponentOverride) bool {
	customConfig, ok := datadogYAML(override)
	return ok && customConfig.ConfigData == nil && customConfig.ConfigMap != nil
}

// HasCustomDatadogYAML reports whether the override provides a custom `datadog.yaml`.
func HasCustomDatadogYAML(override *v2alpha1.DatadogAgentComponentOverride) bool {
	_, ok := datadogYAML(override)
	return ok
}

func datadogYAML(override *v2alpha1.DatadogAgentComponentOverride) (v2alpha1.CustomConfig, bool) {
	if override == nil {
		return v2alpha1.CustomConfig{}, false
	}
	customConfig, ok := override.CustomConfigurations[v2alpha1.AgentGeneralConfigFile]
	return customConfig, ok
}
