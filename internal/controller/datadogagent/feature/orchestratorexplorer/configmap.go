// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package orchestratorexplorer

import (
	"fmt"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/object/configmap"
)

func (f *orchestratorExplorerFeature) buildOrchestratorExplorerConfigMap() (*corev1.ConfigMap, error) {
	if f.customConfig != nil && f.customConfig.ConfigMap != nil {
		if !f.autoscalingInstance {
			return nil, nil
		}
		return &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      f.autoscalingConfigMapName(),
				Namespace: f.owner.GetNamespace(),
			},
			Data: map[string]string{
				autoscalingConfFileName: autoscalingInstanceCheckConfig(f.owner.GetNamespace()),
			},
		}, nil
	}

	var configMap *corev1.ConfigMap
	if f.customConfig != nil && f.customConfig.ConfigData != nil {
		var err error
		configMap, err = configmap.BuildConfigMapConfigData(f.owner.GetNamespace(), f.customConfig.ConfigData, f.configConfigMapName, orchestratorExplorerConfFileName)
		if err != nil || configMap == nil {
			return nil, err
		}
	} else {
		configMap = buildDefaultConfigMap(f.owner.GetNamespace(), f.configConfigMapName, orchestratorExplorerCheckConfig(f.runInClusterChecksRunner, f.customResources))
	}
	if f.autoscalingInstance {
		configMap.Data[autoscalingConfFileName] = autoscalingInstanceCheckConfig(f.owner.GetNamespace())
	}
	return configMap, nil
}

func (f *orchestratorExplorerFeature) autoscalingConfigMapName() string {
	return fmt.Sprintf("%s-%s", f.owner.GetName(), autoscalingConfigMapSuffix)
}

// projectAutoscalingInstance joins the instance file and the user's ConfigMap in one volume. The user's comes last so
// that their file wins if both have the same name.
func (f *orchestratorExplorerFeature) projectAutoscalingInstance(userVolume corev1.Volume) corev1.Volume {
	return corev1.Volume{
		Name: userVolume.Name,
		VolumeSource: corev1.VolumeSource{
			Projected: &corev1.ProjectedVolumeSource{
				Sources: []corev1.VolumeProjection{
					{ConfigMap: &corev1.ConfigMapProjection{
						LocalObjectReference: corev1.LocalObjectReference{Name: f.autoscalingConfigMapName()},
					}},
					{ConfigMap: &corev1.ConfigMapProjection{
						LocalObjectReference: userVolume.ConfigMap.LocalObjectReference,
						Items:                userVolume.ConfigMap.Items,
					}},
				},
			},
		},
	}
}

func buildDefaultConfigMap(namespace, cmName string, content string) *corev1.ConfigMap {
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      cmName,
			Namespace: namespace,
		},
		Data: map[string]string{
			orchestratorExplorerConfFileName: content,
		},
	}
	return configMap
}

func orchestratorExplorerCheckConfig(clusterCheckRunners bool, crs []string) string {
	stringClusterCheckRunners := strconv.FormatBool(clusterCheckRunners)
	config := fmt.Sprintf(`---
cluster_check: %s
ad_identifiers:
  - _kube_orchestrator
init_config:

instances:
  - skip_leader_election: %s
`, stringClusterCheckRunners, stringClusterCheckRunners)

	if len(crs) > 0 {
		config = config + "    crd_collectors:\n"
		for _, cr := range crs {
			config = config + fmt.Sprintf("      - %s\n", cr)
		}
	}

	return config
}

func autoscalingInstanceCheckConfig(namespace string) string {
	return fmt.Sprintf(`---
ad_identifiers:
  - _kube_orchestrator
init_config:

instances:
  - namespace: %s
    collectors:
      - deployments
      - replicasets
    crd_collectors:
      - %s
`, namespace, currentDatadogPodAutoscalerResource)
}
