// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package override

import (
	"fmt"
	"strings"

	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/errors"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	componentdca "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusteragent"
	componentccr "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusterchecksrunner"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/configmap"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

// Dependencies is used to override any resource/dependency settings with a v2alpha1.DatadogAgentComponentOverride.
func Dependencies(logger logr.Logger, manager feature.ResourceManagers, ddaMeta metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) (errs []error) {
	overrides := ddaSpec.Override
	namespace := ddaMeta.GetNamespace()

	for component, override := range overrides {
		err := overrideRBAC(logger, manager, override, component, constants.GetServiceAccountByComponent(ddaMeta.GetName(), ddaSpec, component), namespace)
		if err != nil {
			errs = append(errs, err)
		}

		// Handle custom agent configurations (datadog.yaml, cluster-agent.yaml, etc.)
		errs = append(errs, overrideCustomConfigs(manager, override.CustomConfigurations, component, ddaMeta.GetName(), namespace)...)

		// Handle custom check configurations
		confdCMName := fmt.Sprintf(extraConfdConfigMapName, strings.ToLower((string(component))))
		errs = append(errs, overrideExtraConfigs(manager, override.ExtraConfd, namespace, confdCMName, true)...)

		// Handle custom check files
		checksdCMName := fmt.Sprintf(extraChecksdConfigMapName, strings.ToLower((string(component))))
		errs = append(errs, overrideExtraConfigs(manager, override.ExtraChecksd, namespace, checksdCMName, false)...)

		errs = append(errs, overridePodDisruptionBudget(logger, manager, ddaMeta, ddaSpec, override.CreatePodDisruptionBudget, component)...)
	}

	return errs
}

func overridePodDisruptionBudget(logger logr.Logger, manager feature.ResourceManagers, ddaMeta metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, createPdb *bool, component v2alpha1.ComponentName) (errs []error) {
	if createPdb != nil && *createPdb {
		platformInfo := manager.Store().GetPlatformInfo()
		useV1BetaPDB := platformInfo.UseV1Beta1PDB()
		if component == v2alpha1.ClusterAgentComponentName {
			pdb := componentdca.GetClusterAgentPodDisruptionBudget(ddaMeta, useV1BetaPDB)
			if err := manager.Store().AddOrUpdate(kubernetes.PodDisruptionBudgetsKind, pdb); err != nil {
				errs = append(errs, err)
			}
		} else if component == v2alpha1.ClusterChecksRunnerComponentName &&
			(ddaSpec.Features.ClusterChecks.UseClusterChecksRunners == nil ||
				*ddaSpec.Features.ClusterChecks.UseClusterChecksRunners) {
			pdb := componentccr.GetClusterChecksRunnerPodDisruptionBudget(ddaMeta, useV1BetaPDB)
			if err := manager.Store().AddOrUpdate(kubernetes.PodDisruptionBudgetsKind, pdb); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errs
}

func overrideRBAC(logger logr.Logger, manager feature.ResourceManagers, override *v2alpha1.DatadogAgentComponentOverride, component v2alpha1.ComponentName, saName string, namespace string) error {
	var errs []error

	// Delete created RBACs if CreateRbac is set to false.
	// Skip ServiceAccountAnnotations in this case since the ServiceAccount is not managed by the Operator.
	if !createRBAC(override) {
		rbacManager := manager.RBACManager()
		logger.V(1).Info("Deleting RBACs", "component", string(component))
		errs = append(errs, rbacManager.DeleteServiceAccountByComponent(string(component)))
		errs = append(errs, rbacManager.DeleteRoleByComponent(string(component)))
		errs = append(errs, rbacManager.DeleteClusterRoleByComponent(string(component)))
		errs = append(errs, rbacManager.DeleteClusterRoleBindingByComponent(string(component)))
		return errors.NewAggregate(errs)
	}

	// Service account annotations
	if len(override.ServiceAccountAnnotations) > 0 {
		if err := manager.RBACManager().AddServiceAccountAnnotations(namespace, saName, override.ServiceAccountAnnotations); err != nil {
			errs = append(errs, err)
		}
	}

	// Note: ServiceAccountName overrides are taken into account in the global dependencies code (out of pattern)

	return errors.NewAggregate(errs)
}

func overrideCustomConfigs(manager feature.ResourceManagers, customConfigMap map[v2alpha1.AgentConfigFileName]v2alpha1.CustomConfig, componentName v2alpha1.ComponentName, ddaName, namespace string) (errs []error) {
	for fileName, customConfig := range customConfigMap {
		// Favor ConfigMap setting; if it is specified, then move on
		if customConfig.ConfigMap != nil {
			continue
		} else if customConfig.ConfigData != nil {
			configMapName := fmt.Sprintf("%s-%s", getDefaultConfigMapName(ddaName, string(fileName)), strings.ToLower(string(componentName)))
			cm, err := configmap.BuildConfigMapConfigData(namespace, customConfig.ConfigData, configMapName, string(fileName))
			if err != nil {
				errs = append(errs, err)
			}

			if cm != nil {
				if err := manager.Store().AddOrUpdate(kubernetes.ConfigMapKind, cm); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	return errs
}

func overrideExtraConfigs(manager feature.ResourceManagers, multiCustomConfig *v2alpha1.MultiCustomConfig, namespace, configMapName string, isYaml bool) (errs []error) {
	if multiCustomConfig != nil && multiCustomConfig.ConfigMap == nil && len(multiCustomConfig.ConfigDataMap) > 0 {
		cm, err := configmap.BuildConfigMapMulti(namespace, multiCustomConfig.ConfigDataMap, configMapName, isYaml)
		if err != nil {
			errs = append(errs, err)
		}

		if cm != nil {
			if err := manager.Store().AddOrUpdate(kubernetes.ConfigMapKind, cm); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errs
}

// createRBAC returns whether the RBAC should be created
func createRBAC(override *v2alpha1.DatadogAgentComponentOverride) bool {
	if override == nil || override.CreateRbac == nil {
		return true
	}
	return *override.CreateRbac
}
