// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2026-present Datadog, Inc.

package privateactionrunner

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	featureutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/utils"
)

// Environment variable names for Private Action Runner configuration
const (
	DDPAREnabled                       = "DD_PRIVATE_ACTION_RUNNER_ENABLED"
	DDPARKubernetesRemediationsEnabled = "DD_PRIVATE_ACTION_RUNNER_KUBERNETES_REMEDIATIONS_ENABLED"
	DDPARSelfEnroll                    = "DD_PRIVATE_ACTION_RUNNER_SELF_ENROLL"
	DDPARIdentityUseK8sSecret          = "DD_PRIVATE_ACTION_RUNNER_IDENTITY_USE_K8S_SECRET"
	DDPARIdentitySecretName            = "DD_PRIVATE_ACTION_RUNNER_IDENTITY_SECRET_NAME"
	DDPARIdentityFilePath              = "DD_PRIVATE_ACTION_RUNNER_IDENTITY_FILE_PATH"
	DDPARURN                           = "DD_PRIVATE_ACTION_RUNNER_URN"
	DDPARPrivateKey                    = "DD_PRIVATE_ACTION_RUNNER_PRIVATE_KEY"
	DDPARActionsAllowlist              = "DD_PRIVATE_ACTION_RUNNER_ACTIONS_ALLOWLIST"
	DDPARTaskConcurrency               = "DD_PRIVATE_ACTION_RUNNER_TASK_CONCURRENCY"
	DDPARTaskTimeoutSeconds            = "DD_PRIVATE_ACTION_RUNNER_TASK_TIMEOUT_SECONDS"
	DDPARHTTPTimeoutSeconds            = "DD_PRIVATE_ACTION_RUNNER_HTTP_TIMEOUT_SECONDS"
	DDPARHTTPAllowlist                 = "DD_PRIVATE_ACTION_RUNNER_HTTP_ALLOWLIST"
	DDPARHTTPAllowIMDSEndpoint         = "DD_PRIVATE_ACTION_RUNNER_HTTP_ALLOW_IMDS_ENDPOINT"
	DDPARLogFile                       = "DD_PRIVATE_ACTION_RUNNER_LOG_FILE"
)

const (
	privateActionRunnerConfigKey  = "private_action_runner"
	privateActionRunnerEnabledKey = "enabled"
)

type componentConfig struct {
	enabled    bool
	configData string
	settings   *PrivateActionRunnerConfig
}

// legacyConfiguration preserves annotation behavior when the feature block is absent.
func legacyConfiguration(dda metav1.Object) (node, cluster componentConfig) {
	node = componentConfig{enabled: featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnablePrivateActionRunnerAnnotation), configData: defaultConfigData}
	cluster = componentConfig{enabled: featureutils.HasFeatureEnableAnnotation(dda, featureutils.EnableClusterAgentPrivateActionRunnerAnnotation), configData: defaultConfigData}
	if data, ok := featureutils.GetFeatureConfigAnnotation(dda, featureutils.PrivateActionRunnerConfigDataAnnotation); ok {
		node.configData = data
	}
	if data, ok := featureutils.GetFeatureConfigAnnotation(dda, featureutils.ClusterAgentPrivateActionRunnerConfigDataAnnotation); ok {
		cluster.configData = data
	}
	return
}

// kubernetesActionsConfiguration enables the Cluster Agent runner for Kubernetes Actions
// unless the legacy annotations already configure it.
func kubernetesActionsConfiguration(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, legacy componentConfig, reader client.Reader) (componentConfig, error) {
	if _, configured := featureutils.GetFeatureConfigAnnotation(dda, featureutils.ClusterAgentPrivateActionRunnerConfigDataAnnotation); legacy.enabled || configured {
		// Legacy config data enables the runner even without the enable annotation.
		legacy.enabled = true
		return legacy, nil
	}
	override := ddaSpec.Override[v2alpha1.ClusterAgentComponentName]
	if override == nil {
		return componentConfig{enabled: true, configData: kubernetesActionsDefaultConfigData}, nil
	}
	if _, custom := override.CustomConfigurations[v2alpha1.ClusterAgentConfigFile]; !custom {
		return componentConfig{enabled: true, configData: kubernetesActionsDefaultConfigData}, nil
	}
	cluster, err := configurationFromFeature(&v2alpha1.PrivateActionRunnerFeatureConfig{Enabled: new(true)}, nil)
	if err == nil {
		err = readClusterEnrollmentSettings(dda, override, reader, cluster.settings)
	}
	return cluster, err
}

// configurationFromFeature resolves shared and per-component typed PAR settings.
// Advanced configuration stays in the main file mounted by the generic overrides.
func configurationFromFeature(spec *v2alpha1.PrivateActionRunnerFeatureConfig, component *v2alpha1.PrivateActionRunnerComponentConfig) (result componentConfig, err error) {
	result.enabled = apiutils.BoolValue(spec.Enabled)
	allowlist := spec.ActionsAllowlist
	if component != nil {
		if component.Enabled != nil {
			result.enabled = *component.Enabled
		}
		if component.ActionsAllowlist != nil {
			allowlist = component.ActionsAllowlist
		}
	}
	if !result.enabled {
		return result, nil
	}
	extra := map[string]any{"enabled": true}
	if allowlist != nil {
		extra["actions_allowlist"] = append([]string{}, (*allowlist)...)
	}
	data, err := yaml.Marshal(map[string]any{privateActionRunnerConfigKey: extra})
	if err != nil {
		return result, err
	}
	result.configData = string(data)
	result.settings, err = parsePrivateActionRunnerConfig(result.configData)
	return result, err
}

// readClusterEnrollmentSettings reads only the settings needed to provision identity RBAC.
// Other raw Agent settings are consumed by the Agent, not interpreted as feature configuration.
// Profile DDAIs never manage Cluster Agent resources or RBAC, so reading custom configurations
// (which can issue uncached API calls for ConfigMaps) is skipped and cannot fail Node Agent reconciliation.
func readClusterEnrollmentSettings(owner metav1.Object, override *v2alpha1.DatadogAgentComponentOverride, reader client.Reader, settings *PrivateActionRunnerConfig) error {
	if override == nil || common.IsProfileDDAI(owner) {
		return nil
	}
	data, err := customConfigurationData(owner, override.CustomConfigurations[v2alpha1.ClusterAgentConfigFile], v2alpha1.ClusterAgentConfigFile, reader)
	if err != nil {
		return err
	}
	var config struct {
		PrivateActionRunner struct {
			SelfEnroll           *bool  `yaml:"self_enroll"`
			IdentityUseK8sSecret *bool  `yaml:"identity_use_k8s_secret"`
			IdentitySecretName   string `yaml:"identity_secret_name"`
		} `yaml:"private_action_runner"`
	}
	if err := yaml.Unmarshal([]byte(data), &config); err != nil {
		return fmt.Errorf("invalid %s configuration: %w", v2alpha1.ClusterAgentConfigFile, err)
	}
	settings.SelfEnroll = config.PrivateActionRunner.SelfEnroll
	settings.IdentityUseK8sSecret = config.PrivateActionRunner.IdentityUseK8sSecret
	settings.IdentitySecretName = config.PrivateActionRunner.IdentitySecretName
	return nil
}

func customConfigurationData(owner metav1.Object, custom v2alpha1.CustomConfig, fileName v2alpha1.AgentConfigFileName, reader client.Reader) (string, error) {
	if custom.ConfigMap == nil {
		if custom.ConfigData != nil {
			return *custom.ConfigData, nil
		}
		return "", nil
	}
	if reader == nil {
		return "", fmt.Errorf("a Kubernetes reader is required for custom configuration ConfigMap %s", custom.ConfigMap.Name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cm corev1.ConfigMap
	if err := reader.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: custom.ConfigMap.Name}, &cm); err != nil {
		return "", fmt.Errorf("read custom configuration ConfigMap %s: %w", custom.ConfigMap.Name, err)
	}
	key := string(fileName)
	if len(custom.ConfigMap.Items) > 0 {
		key = ""
		for _, item := range custom.ConfigMap.Items {
			if item.Path == string(fileName) {
				key = item.Key
				break
			}
		}
	}
	data, found := cm.Data[key]
	if !found || key == "" {
		return "", fmt.Errorf("custom configuration ConfigMap %s does not provide %s", cm.Name, fileName)
	}
	return data, nil
}

// PrivateActionRunnerConfig represents the parsed configuration from YAML for Private Action Runner
type PrivateActionRunnerConfig struct {
	// Enabled controls whether the Private Action Runner is enabled
	Enabled bool `yaml:"enabled"`

	// SelfEnroll controls whether the runner should automatically enroll with Datadog.
	// When unset, the Agent determines the default.
	// When true, the runner will automatically register and obtain credentials
	// When false, urn and private_key must be provided
	SelfEnroll *bool `yaml:"self_enroll,omitempty"`

	// IdentityUseK8sSecret controls whether to use a Kubernetes secret for identity storage
	// Defaults to true. When enabled, identity is stored in a K8s secret for persistence.
	IdentityUseK8sSecret *bool `yaml:"identity_use_k8s_secret,omitempty"`

	// IdentitySecretName is the name of the Kubernetes secret to use for identity storage
	// Defaults to "private-action-runner-identity"
	IdentitySecretName string `yaml:"identity_secret_name,omitempty"`

	// IdentityFilePath is the path to a file containing the identity (URN and private key)
	// Alternative to using K8s secrets for identity storage
	IdentityFilePath string `yaml:"identity_file_path,omitempty"`

	// URN is the Unique Resource Name identifying this Private Action Runner instance
	// Format: urn:dd:apps:on-prem-runner:<site>:<org_id>:runner-<runner_id>
	// Required if self_enroll is false
	URN string `yaml:"urn,omitempty"`

	// PrivateKey is the base64-encoded ECDSA private key for authentication
	// Required if self_enroll is false
	PrivateKey string `yaml:"private_key,omitempty"`

	// ActionsAllowlist is a list of action patterns that the runner is allowed to execute
	// Supports wildcard patterns like "com.datadoghq.kubernetes.core.*"
	// Example: ["com.datadoghq.http.request", "com.datadoghq.kubernetes.core.*"]
	ActionsAllowlist []string `yaml:"actions_allowlist,omitempty"`

	// TaskConcurrency controls how many tasks can run concurrently
	// Defaults to 5
	TaskConcurrency *int32 `yaml:"task_concurrency,omitempty"`

	// TaskTimeoutSeconds is the maximum time in seconds a task can run
	// Defaults to 60 seconds
	TaskTimeoutSeconds *int32 `yaml:"task_timeout_seconds,omitempty"`

	// HTTPTimeoutSeconds is the timeout for HTTP requests made by actions
	// Defaults to 30 seconds
	HTTPTimeoutSeconds *int32 `yaml:"http_timeout_seconds,omitempty"`

	// HTTPAllowlist is a list of hostname patterns that HTTP actions can access
	// Supports glob patterns like "*.datadoghq.com"
	// Empty list means all hosts are allowed
	HTTPAllowlist []string `yaml:"http_allowlist,omitempty"`

	// HTTPAllowIMDSEndpoint controls whether HTTP actions can access cloud metadata endpoints
	// (e.g., AWS EC2 instance metadata at 169.254.169.254)
	// Defaults to false for security
	HTTPAllowIMDSEndpoint *bool `yaml:"http_allow_imds_endpoint,omitempty"`

	// LogFile is the path to the log file for Private Action Runner
	// If not specified, logs go to the standard agent log location
	LogFile string `yaml:"log_file,omitempty"`
}

func parsePrivateActionRunnerConfig(configData string) (*PrivateActionRunnerConfig, error) {
	config := struct {
		PrivateActionRunner *PrivateActionRunnerConfig `yaml:"private_action_runner"`
	}{
		PrivateActionRunner: &PrivateActionRunnerConfig{},
	}
	if err := yaml.Unmarshal([]byte(configData), &config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config data: %w", err)
	}
	if config.PrivateActionRunner == nil {
		config.PrivateActionRunner = &PrivateActionRunnerConfig{}
	}
	return config.PrivateActionRunner, nil
}

// overrideEnabledValueInConfigData ensures that the enabled field in the config data YAML
// matches the desired value without adding a missing private_action_runner section.
func overrideEnabledValueInConfigData(configData string, enabled bool) (string, error) {
	var data map[string]any
	if err := yaml.Unmarshal([]byte(configData), &data); err != nil {
		return "", fmt.Errorf("failed to unmarshal config data: %w", err)
	}
	if parConfig, ok := data[privateActionRunnerConfigKey].(map[string]any); ok {
		parConfig[privateActionRunnerEnabledKey] = enabled
	}
	updatedYAML, err := yaml.Marshal(data)
	if err != nil {
		return "", fmt.Errorf("failed to marshal updated config data: %w", err)
	}
	return string(updatedYAML), nil
}

// ToEnvVars converts the PrivateActionRunnerConfig to a list of environment variables
func (c *PrivateActionRunnerConfig) ToEnvVars() []*corev1.EnvVar {
	if c == nil {
		return nil
	}

	envVars := make([]*corev1.EnvVar, 0)

	if c.Enabled {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPAREnabled,
			Value: "true",
		})
	}

	if c.SelfEnroll != nil {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARSelfEnroll,
			Value: strconv.FormatBool(*c.SelfEnroll),
		})
	}

	identityUseK8sSecret := c.IdentityUseK8sSecret == nil || *c.IdentityUseK8sSecret
	envVars = append(envVars, &corev1.EnvVar{
		Name:  DDPARIdentityUseK8sSecret,
		Value: strconv.FormatBool(identityUseK8sSecret),
	})

	if c.IdentitySecretName != "" {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARIdentitySecretName,
			Value: c.IdentitySecretName,
		})
	}

	if c.IdentityFilePath != "" {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARIdentityFilePath,
			Value: c.IdentityFilePath,
		})
	}

	if c.URN != "" {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARURN,
			Value: c.URN,
		})
	}

	if c.PrivateKey != "" {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARPrivateKey,
			Value: c.PrivateKey,
		})
	}

	if len(c.ActionsAllowlist) > 0 {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARActionsAllowlist,
			Value: strings.Join(c.ActionsAllowlist, ","),
		})
	}

	if c.TaskConcurrency != nil {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARTaskConcurrency,
			Value: strconv.FormatInt(int64(*c.TaskConcurrency), 10),
		})
	}

	if c.TaskTimeoutSeconds != nil {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARTaskTimeoutSeconds,
			Value: strconv.FormatInt(int64(*c.TaskTimeoutSeconds), 10),
		})
	}

	if c.HTTPTimeoutSeconds != nil {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARHTTPTimeoutSeconds,
			Value: strconv.FormatInt(int64(*c.HTTPTimeoutSeconds), 10),
		})
	}

	if len(c.HTTPAllowlist) > 0 {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARHTTPAllowlist,
			Value: strings.Join(c.HTTPAllowlist, ","),
		})
	}

	if c.HTTPAllowIMDSEndpoint != nil {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARHTTPAllowIMDSEndpoint,
			Value: strconv.FormatBool(*c.HTTPAllowIMDSEndpoint),
		})
	}

	if c.LogFile != "" {
		envVars = append(envVars, &corev1.EnvVar{
			Name:  DDPARLogFile,
			Value: c.LogFile,
		})
	}

	return envVars
}
