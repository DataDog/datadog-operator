// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package clusteragent

import (
	"fmt"
	"maps"
	"path/filepath"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/images"
)

// GetClusterAgentServiceName return the Cluster-Agent service name based on the DatadogAgent name
func GetClusterAgentServiceName(dda metav1.Object) string {
	return fmt.Sprintf("%s-%s", constants.GetDDAName(dda), constants.DefaultClusterAgentResourceSuffix)
}

// GetClusterAgentServiceURL return the Cluster-Agent service URL based on the ClusterAgentServiceName
// Note: If https://<DCA_service_name>.<namespace>.svc.cluster.local:5005 is not available in a cluster, https://<DCA_service_name>.<namespace>:5005 may work.
// https://kubernetes.io/docs/tasks/debug/debug-application/debug-service/#does-any-service-exist-in-dns
func GetClusterAgentServiceURL(dda metav1.Object) string {
	return fmt.Sprintf("https://%s.%s.svc.cluster.local:%d", GetClusterAgentServiceName(dda), dda.GetNamespace(), common.DefaultClusterAgentServicePort)
}

// GetClusterAgentPodDisruptionBudgetName return the Cluster-Agent PodDisruptionBudget name based on the DatadogAgent name
func GetClusterAgentPodDisruptionBudgetName(dda metav1.Object) string {
	return fmt.Sprintf("%s-%s-pdb", dda.GetName(), constants.DefaultClusterAgentResourceSuffix)
}

// GetClusterAgentVersion return the Cluster-Agent version based on the DatadogAgent info
func GetClusterAgentVersion(dda metav1.Object) string {
	// Todo implement this function
	return ""
}

// GetClusterAgentRbacResourcesName return the Cluster-Agent RBAC resource name
func GetClusterAgentRbacResourcesName(dda metav1.Object) string {
	return fmt.Sprintf("%s-%s", dda.GetName(), constants.DefaultClusterAgentResourceSuffix)
}

// getDefaultServiceAccountName return the default Cluster-Agent ServiceAccountName
func getDefaultServiceAccountName(dda metav1.Object) string {
	return fmt.Sprintf("%s-%s", dda.GetName(), constants.DefaultClusterAgentResourceSuffix)
}

// NewDefaultClusterAgentDeployment return a new default cluster-agent deployment
func NewDefaultClusterAgentDeployment(ddaMeta metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) *appsv1.Deployment {
	deployment := common.NewDeployment(ddaMeta, constants.DefaultClusterAgentResourceSuffix, component.GetClusterAgentName(ddaMeta), GetClusterAgentVersion(ddaMeta), nil)
	podTemplate := NewDefaultClusterAgentPodTemplateSpec(ddaMeta, ddaSpec)
	maps.Copy(podTemplate.Labels, deployment.GetLabels())

	maps.Copy(podTemplate.Annotations, deployment.GetAnnotations())
	deployment.Spec.Template = *podTemplate
	deployment.Spec.Replicas = new(defaultClusterAgentReplicas)

	return deployment
}

// NewDefaultClusterAgentPodTemplateSpec return a default PodTemplateSpec for the cluster-agent deployment
func NewDefaultClusterAgentPodTemplateSpec(ddaMeta metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) *corev1.PodTemplateSpec {
	volumes := []corev1.Volume{
		common.GetVolumeInstallInfo(ddaMeta),
		common.GetVolumeForConfd(),
		common.GetVolumeForLogs(),
		common.GetVolumeForCertificates(),
		common.GetVolumeForAuth(false),

		// /tmp is needed because some versions of the DCA (at least until
		// 1.19.0) write to it.
		// In some code paths, the klog lib writes to /tmp instead of using the
		// standard datadog logs path.
		// In some envs like Openshift, when running as non-root, the pod will
		// not have permissions to write on /tmp, that's why we need to mount
		// it with write perms.
		common.GetVolumeForTmp(),
		common.GetVolumeForRunPath(),
	}

	volumeMounts := []corev1.VolumeMount{
		common.GetVolumeMountForInstallInfo(),
		common.GetVolumeMountForConfd(),
		common.GetVolumeMountForLogs(),
		common.GetVolumeMountForCertificates(),
		common.GetVolumeMountForAuth(false),
		common.GetVolumeMountForTmp(),
		common.GetVolumeMountForRunPath(),
	}

	podTemplate := &corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels:      make(map[string]string),
			Annotations: make(map[string]string),
		},
		Spec: defaultPodSpec(ddaMeta, ddaSpec, volumes, volumeMounts, defaultEnvVars(ddaMeta, ddaSpec)),
	}

	return podTemplate
}

func defaultPodSpec(ddaMeta metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, volumes []corev1.Volume, volumeMounts []corev1.VolumeMount, envVars []corev1.EnvVar) corev1.PodSpec {
	podSpec := corev1.PodSpec{
		ServiceAccountName: getDefaultServiceAccountName(ddaMeta),
		Containers: []corev1.Container{
			{
				Name:  string(apicommon.ClusterAgentContainerName),
				Image: images.GetLatestClusterAgentImage(),
				Ports: []corev1.ContainerPort{
					{
						ContainerPort: 5005,
						Name:          "agentport",
						Protocol:      "TCP",
					},
				},
				Env:            envVars,
				VolumeMounts:   volumeMounts,
				LivenessProbe:  constants.GetDefaultLivenessProbe(),
				ReadinessProbe: constants.GetDefaultDeploymentReadinessProbe(),
				StartupProbe:   constants.GetDefaultDeploymentStartupProbe(),
				Command:        nil,
				Args:           nil,
				SecurityContext: &corev1.SecurityContext{
					ReadOnlyRootFilesystem:   new(true),
					AllowPrivilegeEscalation: new(false),
				},
			},
		},
		Affinity: DefaultAffinity(),
		NodeSelector: map[string]string{
			corev1.LabelOSStable: string(corev1.Linux),
		},
		Volumes: volumes,
		// To be uncommented when the cluster-agent Dockerfile will be updated to use a non-root user by default
		// SecurityContext: &corev1.PodSecurityContext{
		// 	RunAsNonRoot: ptr.To(true),
		// },
	}

	return podSpec
}

func defaultEnvVars(ddaMeta metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec) []corev1.EnvVar {
	envVars := []corev1.EnvVar{
		{
			Name: DDPodName,
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					FieldPath: "metadata.name",
				},
			},
		},
		{
			Name:  common.DDClusterAgentKubeServiceName,
			Value: GetClusterAgentServiceName(ddaMeta),
		},
		{
			Name:  DDKubeResourcesNamespace,
			Value: utils.GetDatadogAgentResourceNamespace(ddaMeta),
		},
		{
			Name:  common.DDKubernetesUseEndpointSlices,
			Value: "true",
		},
		{
			Name:  common.DDLeaderElection,
			Value: "true",
		},
		{
			Name:  common.DDHealthPort,
			Value: strconv.Itoa(int(constants.DefaultAgentHealthPort)),
		},
		{
			Name: common.DDAPMInstrumentationInstallID,
			ValueFrom: &corev1.EnvVarSource{
				ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: common.APMTelemetryConfigMapName,
					},
					Key: common.APMTelemetryInstallIDKey,
				},
			},
		},
		{
			Name: common.DDAPMInstrumentationInstallTime,
			ValueFrom: &corev1.EnvVarSource{
				ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: common.APMTelemetryConfigMapName,
					},
					Key: common.APMTelemetryInstallTimeKey,
				},
			},
		},
		{
			Name: common.DDAPMInstrumentationInstallType,
			ValueFrom: &corev1.EnvVarSource{
				ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: common.APMTelemetryConfigMapName,
					},
					Key: common.APMTelemetryInstallTypeKey,
				},
			},
		},
		{
			Name:  common.DDAuthTokenFilePath,
			Value: filepath.Join(common.AuthVolumePath, "token"),
		},
		{
			Name:  DDClusterAgentServiceAccountName,
			Value: constants.GetClusterAgentServiceAccount(ddaMeta.GetName(), ddaSpec),
		},
		{
			Name:  DDAgentDaemonSet,
			Value: component.GetDaemonSetNameFromDatadogAgent(ddaMeta, ddaSpec),
		},
		{
			Name:  DDClusterAgentDeployment,
			Value: component.GetDeploymentNameFromDatadogAgent(ddaMeta, ddaSpec),
		},
		{
			Name:  DDDatadogAgentCustomResource,
			Value: ddaMeta.GetName(),
		},
	}

	return envVars
}

// DefaultAffinity returns the pod anti affinity of the cluster agent
// the default anti affinity prefers scheduling the runners on different nodes if possible
// for better checks stability in case of node failure.
func DefaultAffinity() *corev1.Affinity {
	return &corev1.Affinity{
		PodAntiAffinity: &corev1.PodAntiAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{
				{
					Weight: 50,
					PodAffinityTerm: corev1.PodAffinityTerm{
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								apicommon.AgentDeploymentComponentLabelKey: constants.DefaultClusterAgentResourceSuffix,
							},
						},
						TopologyKey: "kubernetes.io/hostname",
					},
				},
			},
		},
	}
}
