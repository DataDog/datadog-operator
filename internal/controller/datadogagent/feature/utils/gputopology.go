// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package utils

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/pkg/controller/utils/loglimit"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

// The GPU topology is reported by the gpu_topology Cluster Agent check from the Kueue and KAI Scheduler
// data. The Kueue and KAI Scheduler features both read these annotations, so that one annotation turns it
// on for whichever scheduler is enabled.
const (
	EnableGPUTopologyAnnotation = experimental.ExperimentalAnnotationPrefix + "/gpu-topology-enabled"
	GPUTopologyConfigAnnotation = experimental.ExperimentalAnnotationPrefix + "/gpu-topology-config"

	// GPUTopologyMinVersion is the first Cluster Agent version with the gpu_topology check.
	// Add "-0" so that prerelease versions are considered sufficient.
	GPUTopologyMinVersion = "7.88.0-0"

	DDGPUTopologyEnabled            = "DD_GPU_SCHEDULERS_TOPOLOGY_ENABLED"
	DDGPUTopologyAssumedTolerations = "DD_GPU_SCHEDULERS_TOPOLOGY_ASSUMED_TOLERATIONS"
	DDGPUTopologyKAINodePoolLabel   = "DD_GPU_SCHEDULERS_TOPOLOGY_KAI_NODE_POOL_LABEL"
	DDGPUTopologyMaxDomainsPerLevel = "DD_GPU_SCHEDULERS_TOPOLOGY_MAX_DOMAINS_PER_LEVEL"
)

// GPUTopologyConfig is experimental and deliberately absent from the DatadogAgent CRD.
// The annotation can be changed without committing to a stable API shape.
type GPUTopologyConfig struct {
	// AssumedTolerations are the tolerations every workload is assumed to have (gpu.schedulers.topology.assumed_tolerations).
	AssumedTolerations []corev1.Toleration   `json:"assumedTolerations,omitempty"`
	KAI                *GPUTopologyKAIConfig `json:"kai,omitempty"`
	// MaxDomainsPerLevel caps the per-domain series of one topology level (gpu.schedulers.topology.max_domains_per_level).
	MaxDomainsPerLevel *int32 `json:"maxDomainsPerLevel,omitempty"`
}

// GPUTopologyKAIConfig holds the KAI Scheduler settings of the GPU topology.
type GPUTopologyKAIConfig struct {
	// NodePoolLabel is the node label key of the KAI node pools (gpu.schedulers.topology.kai.node_pool_label).
	NodePoolLabel *string `json:"nodePoolLabel,omitempty"`
}

// GetGPUTopologyConfig returns the GPU topology configuration, or nil when the
// gpu-topology-enabled annotation is not "true". It returns an error when the
// gpu-topology-config annotation is invalid.
func GetGPUTopologyConfig(dda metav1.Object) (*GPUTopologyConfig, error) {
	if !HasFeatureEnableAnnotation(dda, EnableGPUTopologyAnnotation) {
		return nil, nil
	}
	config := &GPUTopologyConfig{}
	if raw, ok := GetFeatureConfigAnnotation(dda, GPUTopologyConfigAnnotation); ok {
		if err := DecodeStrictJSON(raw, config); err != nil {
			return nil, err
		}
	}
	if err := config.validate(); err != nil {
		return nil, err
	}
	return config, nil
}

// ResolveGPUTopologyConfig returns the GPU topology configuration when it is enabled, valid, and the
// Cluster Agent has the gpu_topology check. It returns nil otherwise and logs why. A Cluster Agent
// version that cannot be parsed is considered recent enough, as for the Kueue and KAI Scheduler features.
// The logs are rate limited per DatadogAgent and keyed on this function's call sites, so the Kueue and
// KAI Scheduler features share one log per window instead of logging on every reconcile.
func ResolveGPUTopologyConfig(logger logr.Logger, dda metav1.Object, clusterAgentVersion string) *GPUTopologyConfig {
	config, err := GetGPUTopologyConfig(dda)
	if err != nil {
		loglimit.Throttle(logger).Error(err, "invalid GPU topology configuration annotation; not enabling the GPU topology")
		return nil
	}
	if config == nil {
		return nil
	}
	if !utils.IsAboveMinVersion(clusterAgentVersion, GPUTopologyMinVersion, nil) {
		loglimit.Throttle(logger).Info("GPU topology needs a newer Cluster Agent; not enabling it",
			"version", clusterAgentVersion, "minVersion", GPUTopologyMinVersion)
		return nil
	}
	return config
}

func (config *GPUTopologyConfig) validate() error {
	for i, toleration := range config.AssumedTolerations {
		switch toleration.Operator {
		case "", corev1.TolerationOpEqual:
		case corev1.TolerationOpExists:
			if toleration.Value != "" {
				return fmt.Errorf("assumedTolerations[%d]: value must be empty when operator is Exists", i)
			}
		default:
			return fmt.Errorf("assumedTolerations[%d]: unsupported operator %q", i, toleration.Operator)
		}
		switch toleration.Effect {
		case "", corev1.TaintEffectNoSchedule, corev1.TaintEffectPreferNoSchedule, corev1.TaintEffectNoExecute:
		default:
			return fmt.Errorf("assumedTolerations[%d]: unsupported effect %q", i, toleration.Effect)
		}
	}
	if config.KAI != nil && config.KAI.NodePoolLabel != nil {
		if errs := validation.IsQualifiedName(*config.KAI.NodePoolLabel); len(errs) != 0 {
			return fmt.Errorf("invalid kai.nodePoolLabel %q: %s", *config.KAI.NodePoolLabel, strings.Join(errs, ", "))
		}
	}
	return nil
}

// EnvVars returns the Cluster Agent environment variables of the GPU topology.
// Settings that are not set keep the Cluster Agent defaults.
func (config *GPUTopologyConfig) EnvVars() ([]*corev1.EnvVar, error) {
	envVars := []*corev1.EnvVar{{Name: DDGPUTopologyEnabled, Value: "true"}}
	if len(config.AssumedTolerations) > 0 {
		tolerations, err := json.Marshal(config.AssumedTolerations)
		if err != nil {
			return nil, fmt.Errorf("failed to encode assumedTolerations: %w", err)
		}
		envVars = append(envVars, &corev1.EnvVar{Name: DDGPUTopologyAssumedTolerations, Value: string(tolerations)})
	}
	if config.KAI != nil && config.KAI.NodePoolLabel != nil {
		envVars = append(envVars, &corev1.EnvVar{Name: DDGPUTopologyKAINodePoolLabel, Value: *config.KAI.NodePoolLabel})
	}
	if config.MaxDomainsPerLevel != nil {
		envVars = append(envVars, &corev1.EnvVar{Name: DDGPUTopologyMaxDomainsPerLevel, Value: strconv.Itoa(int(*config.MaxDomainsPerLevel))})
	}
	return envVars, nil
}
