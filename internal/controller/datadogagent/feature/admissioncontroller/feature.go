// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package admissioncontroller

import (
	"encoding/json"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	componentdca "github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/clusteragent"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/objects"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/providercaps"
	cilium "github.com/DataDog/datadog-operator/pkg/cilium/v1"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/images"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

func init() {
	err := feature.Register(feature.AdmissionControllerIDType, buildAdmissionControllerFeature)
	if err != nil {
		panic(err)
	}
}

type admissionControllerFeature struct {
	validationWebhookConfig *ValidationConfig
	mutationWebhookConfig   *MutationConfig
	mutateUnlabelled        bool
	serviceName             string
	webhookName             string
	agentCommunicationMode  string
	agentSidecarConfig      *AgentSidecarInjectionConfig
	localServiceName        string
	failurePolicy           string
	registry                string
	registryAllowList       []string
	serviceAccountName      string
	owner                   metav1.Object
	networkPolicy           v2alpha1.NetworkPolicyFlavor

	cwsInstrumentationEnabled bool
	cwsInstrumentationMode    string

	kubernetesAdmissionEvents *KubernetesAdmissionEventConfig

	probeConfig *ProbeConfig
}

type ValidationConfig struct {
	enabled bool
}

type MutationConfig struct {
	enabled bool
}

type AgentSidecarInjectionConfig struct {
	enabled                          bool
	clusterAgentCommunicationEnabled bool
	provider                         string
	registry                         string
	imageName                        string
	imageTag                         string
	selectors                        []*v2alpha1.Selector
	profiles                         []*v2alpha1.Profile
	tlsVerificationEnabled           *bool
	tlsVerificationCopyCaConfigMap   *bool
}

type KubernetesAdmissionEventConfig struct {
	enabled bool
}

type ProbeConfig struct {
	enabled     bool
	interval    int32
	gracePeriod int32
}

func buildAdmissionControllerFeature(options *feature.Options) feature.Feature {
	return &admissionControllerFeature{}
}

// ID returns the ID of the Feature
func (f *admissionControllerFeature) ID() feature.IDType {
	return feature.AdmissionControllerIDType
}
func shouldEnablesidecarInjection(sidecarInjectionConf *v2alpha1.AgentSidecarInjectionConfig) bool {
	if sidecarInjectionConf != nil && sidecarInjectionConf.Enabled != nil && apiutils.BoolValue(sidecarInjectionConf.Enabled) {
		return true
	}
	return false
}

func (f *admissionControllerFeature) Configure(dda metav1.Object, ddaSpec *v2alpha1.DatadogAgentSpec, _ *v2alpha1.RemoteConfigConfiguration) (reqComp feature.RequiredComponents) {
	f.owner = dda
	f.serviceAccountName = constants.GetClusterAgentServiceAccount(dda.GetName(), ddaSpec)

	ac := ddaSpec.Features.AdmissionController

	if ac != nil && apiutils.BoolValue(ac.Enabled) {
		if ac.Validation != nil && ac.Validation.Enabled != nil {
			f.validationWebhookConfig = &ValidationConfig{enabled: apiutils.BoolValue(ac.Validation.Enabled)}
		}
		if ac.Mutation != nil && ac.Mutation.Enabled != nil {
			f.mutationWebhookConfig = &MutationConfig{enabled: apiutils.BoolValue(ac.Mutation.Enabled)}
		}

		f.mutateUnlabelled = apiutils.BoolValue(ac.MutateUnlabelled)
		if ac.ServiceName != nil && *ac.ServiceName != "" {
			f.serviceName = *ac.ServiceName
		}
		// set image registry from feature config or global config if defined
		if ac.Registry != nil && *ac.Registry != "" {
			f.registry = *ac.Registry
		} else if ddaSpec.Global.Registry != nil && *ddaSpec.Global.Registry != "" {
			f.registry = *ddaSpec.Global.Registry
		}
		f.registryAllowList = ac.RegistryAllowList
		// agent communication mode set by user
		if ac.AgentCommunicationMode != nil && *ac.AgentCommunicationMode != "" {
			f.agentCommunicationMode = *ac.AgentCommunicationMode
		} else {
			if experimental.IsAutopilotEnabled(dda) {
				f.agentCommunicationMode = admissionControllerHostipCommunicationMode
			} else {
				// agent communication mode set automatically
				// use `socket` mode if either apm or dsd uses uds
				apm := ddaSpec.Features.APM
				dsd := ddaSpec.Features.Dogstatsd
				if (apm != nil && apm.UnixDomainSocketConfig != nil && apiutils.BoolValue(apm.Enabled) && apiutils.BoolValue(apm.UnixDomainSocketConfig.Enabled)) ||
					(dsd != nil && dsd.UnixDomainSocketConfig != nil && apiutils.BoolValue(dsd.UnixDomainSocketConfig.Enabled)) {
					f.agentCommunicationMode = admissionControllerSocketCommunicationMode
				}
				// otherwise don't set to fall back to default agent setting `hostip`
			}
		}
		f.localServiceName = constants.GetLocalAgentServiceName(dda.GetName(), ddaSpec)
		reqComp = feature.RequiredComponents{
			ClusterAgent: feature.RequiredComponent{
				IsRequired: new(true),
				Containers: []apicommon.AgentContainerName{apicommon.ClusterAgentContainerName},
			},
		}
		if ac.FailurePolicy != nil && *ac.FailurePolicy != "" {
			f.failurePolicy = *ac.FailurePolicy
		}

		f.webhookName = defaultAdmissionControllerWebhookName
		if ac.WebhookName != nil {
			f.webhookName = *ac.WebhookName
		}

		if ac.CWSInstrumentation != nil && apiutils.BoolValue(ac.CWSInstrumentation.Enabled) {
			f.cwsInstrumentationEnabled = true
			f.cwsInstrumentationMode = apiutils.StringValue(ac.CWSInstrumentation.Mode)
		}

		if ac.KubernetesAdmissionEvents != nil && apiutils.BoolValue(ac.KubernetesAdmissionEvents.Enabled) {
			f.kubernetesAdmissionEvents = &KubernetesAdmissionEventConfig{enabled: true}
		}

		f.probeConfig = &ProbeConfig{
			enabled:     defaultProbeEnabled,
			interval:    defaultProbeInterval,
			gracePeriod: defaultProbeGracePeriod,
		}
		if ac.Probe != nil {
			if ac.Probe.Enabled != nil {
				f.probeConfig.enabled = apiutils.BoolValue(ac.Probe.Enabled)
			}
			if ac.Probe.Interval != nil {
				f.probeConfig.interval = *ac.Probe.Interval
			}
			if ac.Probe.GracePeriod != nil {
				f.probeConfig.gracePeriod = *ac.Probe.GracePeriod
			}
		}

		_, f.networkPolicy = constants.IsNetworkPolicyEnabled(ddaSpec)

		sidecarConfig := ddaSpec.Features.AdmissionController.AgentSidecarInjection
		if shouldEnablesidecarInjection(sidecarConfig) {
			f.agentSidecarConfig = &AgentSidecarInjectionConfig{}
			if sidecarConfig.Enabled != nil {
				f.agentSidecarConfig.enabled = *sidecarConfig.Enabled

			}
			if sidecarConfig.Provider != nil && *sidecarConfig.Provider != "" {
				f.agentSidecarConfig.provider = *sidecarConfig.Provider
			}

			if sidecarConfig.ClusterAgentCommunicationEnabled != nil {
				f.agentSidecarConfig.clusterAgentCommunicationEnabled = *sidecarConfig.ClusterAgentCommunicationEnabled
			}
			// set image registry from admissionController config or global config if defined
			if sidecarConfig.Registry != nil && *sidecarConfig.Registry != "" {
				f.agentSidecarConfig.registry = *sidecarConfig.Registry
			} else if ddaSpec.Global.Registry != nil && *ddaSpec.Global.Registry != "" {
				f.agentSidecarConfig.registry = *ddaSpec.Global.Registry
			}

			// set agent image from admissionController config or nodeAgent override image name. else, It will follow agent image name.
			// default is "agent"
			f.agentSidecarConfig.imageName = images.DefaultAgentImageName
			f.agentSidecarConfig.imageTag = images.AgentLatestVersion

			componentOverride, ok := ddaSpec.Override[v2alpha1.NodeAgentComponentName]
			if sidecarConfig.Image != nil && sidecarConfig.Image.Name != "" {
				f.agentSidecarConfig.imageName = sidecarConfig.Image.Name
			} else if ok && componentOverride.Image != nil {
				f.agentSidecarConfig.imageName = componentOverride.Image.Name
			}
			// set agent image tag from admissionController config or nodeAgent override image tag. else, It will follow default image tag.
			// defaults will depend on operator version.
			if sidecarConfig.Image != nil && sidecarConfig.Image.Tag != "" {
				f.agentSidecarConfig.imageTag = sidecarConfig.Image.Tag
			} else if ok && componentOverride.Image != nil {
				f.agentSidecarConfig.imageTag = componentOverride.Image.Tag
			}

			// Assemble agent sidecar selectors.
			for _, selector := range sidecarConfig.Selectors {
				newSelector := &v2alpha1.Selector{}

				if selector.NamespaceSelector != nil {
					newSelector.NamespaceSelector = &metav1.LabelSelector{
						MatchLabels:      selector.NamespaceSelector.MatchLabels,
						MatchExpressions: selector.NamespaceSelector.MatchExpressions,
					}
				}

				if selector.ObjectSelector != nil {
					newSelector.ObjectSelector = &metav1.LabelSelector{
						MatchLabels:      selector.ObjectSelector.MatchLabels,
						MatchExpressions: selector.ObjectSelector.MatchExpressions,
					}
				}

				if newSelector.NamespaceSelector != nil || newSelector.ObjectSelector != nil {
					f.agentSidecarConfig.selectors = append(f.agentSidecarConfig.selectors, newSelector)
				}
			}

			// Assemble agent sidecar profiles.
			for _, profile := range sidecarConfig.Profiles {
				if len(profile.EnvVars) > 0 || profile.ResourceRequirements != nil || profile.SecurityContext != nil {
					newProfile := &v2alpha1.Profile{
						EnvVars: profile.EnvVars,
					}
					if profile.ResourceRequirements != nil {
						newProfile.ResourceRequirements = profile.ResourceRequirements
					}
					if profile.SecurityContext != nil {
						newProfile.SecurityContext = profile.SecurityContext
					}
					f.agentSidecarConfig.profiles = append(f.agentSidecarConfig.profiles, newProfile)
				}
			}

			// Configure TLS verification settings
			if sidecarConfig.ClusterAgentTLSVerification != nil {
				if sidecarConfig.ClusterAgentTLSVerification.Enabled != nil {
					f.agentSidecarConfig.tlsVerificationEnabled = sidecarConfig.ClusterAgentTLSVerification.Enabled
				}
				if sidecarConfig.ClusterAgentTLSVerification.CopyCaConfigMap != nil {
					f.agentSidecarConfig.tlsVerificationCopyCaConfigMap = sidecarConfig.ClusterAgentTLSVerification.CopyCaConfigMap
				}
			}
		}

	}
	return reqComp
}

func (f *admissionControllerFeature) ManageDependencies(managers feature.ResourceManagers) error {
	ns := f.owner.GetNamespace()
	rbacName := componentdca.GetClusterAgentRbacResourcesName(f.owner)

	// service
	selector := map[string]string{
		apicommon.AgentDeploymentNameLabelKey:      f.owner.GetName(),
		apicommon.AgentDeploymentComponentLabelKey: constants.DefaultClusterAgentResourceSuffix,
	}
	port := []corev1.ServicePort{
		{
			Name:       admissionControllerPortName,
			Protocol:   corev1.ProtocolTCP,
			TargetPort: intstr.FromInt(defaultAdmissionControllerTargetPort),
			Port:       defaultAdmissionControllerServicePort,
		},
	}
	if err := managers.ServiceManager().AddService(f.serviceName, ns, selector, port, nil); err != nil {
		return err
	}

	// rbac
	if err := managers.RBACManager().AddClusterPolicyRulesByComponent(ns, rbacName, f.serviceAccountName, f.getRBACClusterPolicyRules(), string(v2alpha1.ClusterAgentComponentName)); err != nil {
		return err
	}
	if err := managers.RBACManager().AddPolicyRulesByComponent(ns, rbacName, f.serviceAccountName, getRBACPolicyRules(), string(v2alpha1.ClusterAgentComponentName)); err != nil {
		return err
	}

	if f.networkPolicy != "" {
		policyName, podSelector := objects.GetNetworkPolicyMetadata(f.owner, v2alpha1.ClusterAgentComponentName)
		switch f.networkPolicy {
		case v2alpha1.NetworkPolicyFlavorKubernetes:
			ingressRules := []netv1.NetworkPolicyIngressRule{
				{
					Ports: []netv1.NetworkPolicyPort{
						{
							Port: &intstr.IntOrString{
								Type:   intstr.Int,
								IntVal: defaultAdmissionControllerTargetPort,
							},
						},
					},
				},
			}
			return managers.NetworkPolicyManager().AddKubernetesNetworkPolicy(
				policyName,
				f.owner.GetNamespace(),
				podSelector,
				nil,
				ingressRules,
				nil,
			)
		case v2alpha1.NetworkPolicyFlavorCilium:
			policySpecs := []cilium.NetworkPolicySpec{
				{
					Description:      "Ingress from API server for admission controller",
					EndpointSelector: podSelector,
					Ingress: []cilium.IngressRule{
						{
							FromEntities: []cilium.Entity{
								"kube-apiserver",
							},
							ToPorts: []cilium.PortRule{
								{
									Ports: []cilium.PortProtocol{
										{
											Port:     strconv.Itoa(defaultAdmissionControllerTargetPort),
											Protocol: cilium.ProtocolTCP,
										},
									},
								},
							},
						},
					},
				},
			}
			return managers.CiliumPolicyManager().AddCiliumPolicy(policyName, f.owner.GetNamespace(), policySpecs)
		}
	}
	return nil
}

func (f *admissionControllerFeature) ManageClusterAgent(managers feature.PodTemplateManagers) error {
	managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
		Name:  DDAdmissionControllerEnabled,
		Value: "true",
	})

	if f.validationWebhookConfig != nil {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerValidationEnabled,
			Value: apiutils.BoolToString(&f.validationWebhookConfig.enabled),
		})
	}

	if f.mutationWebhookConfig != nil {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerMutationEnabled,
			Value: apiutils.BoolToString(&f.mutationWebhookConfig.enabled),
		})
	}

	managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
		Name:  DDAdmissionControllerMutateUnlabelled,
		Value: apiutils.BoolToString(&f.mutateUnlabelled),
	})

	if f.registry != "" {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerRegistryName,
			Value: f.registry,
		})
	}

	if len(f.registryAllowList) > 0 {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerRegistryAllowList,
			Value: strings.Join(f.registryAllowList, ","),
		})
	}

	if f.serviceName != "" {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerServiceName,
			Value: f.serviceName,
		})
	}

	if f.cwsInstrumentationEnabled {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerCWSInstrumentationEnabled,
			Value: apiutils.BoolToString(&f.cwsInstrumentationEnabled),
		})

		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerCWSInstrumentationMode,
			Value: f.cwsInstrumentationMode,
		})
	}

	if f.kubernetesAdmissionEvents != nil {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerKubernetesAdmissionEventsEnabled,
			Value: apiutils.BoolToString(&f.kubernetesAdmissionEvents.enabled),
		})
	}

	if f.probeConfig != nil {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerProbeEnabled,
			Value: apiutils.BoolToString(&f.probeConfig.enabled),
		})
		if f.probeConfig.enabled {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerProbeInterval,
				Value: strconv.Itoa(int(f.probeConfig.interval)),
			})
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerProbeGracePeriod,
				Value: strconv.Itoa(int(f.probeConfig.gracePeriod)),
			})
		}
	}

	if f.agentCommunicationMode != "" {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerInjectConfigMode,
			Value: f.agentCommunicationMode,
		})
	}

	managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
		Name:  DDAdmissionControllerLocalServiceName,
		Value: f.localServiceName,
	})

	if f.failurePolicy != "" {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerFailurePolicy,
			Value: f.failurePolicy,
		})
	}

	managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
		Name:  DDAdmissionControllerWebhookName,
		Value: f.webhookName,
	})

	if f.agentSidecarConfig != nil {
		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerAgentSidecarEnabled,
			Value: apiutils.BoolToString(&f.agentSidecarConfig.enabled),
		})

		managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
			Name:  DDAdmissionControllerAgentSidecarClusterAgentEnabled,
			Value: apiutils.BoolToString(&f.agentSidecarConfig.clusterAgentCommunicationEnabled),
		})
		if f.agentSidecarConfig.provider != "" {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerAgentSidecarProvider,
				Value: f.agentSidecarConfig.provider,
			})
		}
		if f.agentSidecarConfig.registry != "" {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerAgentSidecarRegistry,
				Value: f.agentSidecarConfig.registry,
			})
		}

		if f.agentSidecarConfig.imageName != "" {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerAgentSidecarImageName,
				Value: f.agentSidecarConfig.imageName,
			})
		}
		if f.agentSidecarConfig.imageTag != "" {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerAgentSidecarImageTag,
				Value: f.agentSidecarConfig.imageTag,
			})
		}

		if len(f.agentSidecarConfig.selectors) > 0 {
			selectorsJSON, err := json.Marshal(f.agentSidecarConfig.selectors)
			if err != nil {
				return err
			}
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerAgentSidecarSelectors,
				Value: string(selectorsJSON),
			})
		}

		if len(f.agentSidecarConfig.profiles) > 0 {
			profilesJSON, err := json.Marshal(f.agentSidecarConfig.profiles)
			if err != nil {
				return err
			}
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerAgentSidecarProfiles,
				Value: string(profilesJSON),
			})
		}

		if f.agentSidecarConfig.tlsVerificationEnabled != nil {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerAgentSidecarClusterAgentTLSVerificationEnabled,
				Value: apiutils.BoolToString(f.agentSidecarConfig.tlsVerificationEnabled),
			})
		}

		if f.agentSidecarConfig.tlsVerificationCopyCaConfigMap != nil {
			managers.EnvVar().AddEnvVarToContainer(apicommon.ClusterAgentContainerName, &corev1.EnvVar{
				Name:  DDAdmissionControllerAgentSidecarClusterAgentTLSVerificationCopyCaConfigMap,
				Value: apiutils.BoolToString(f.agentSidecarConfig.tlsVerificationCopyCaConfigMap),
			})
		}
	}

	return nil
}

// ManageSingleContainerNodeAgent allows a feature to configure the Agent container for the Node Agent's corev1.PodTemplateSpec
// if SingleContainerStrategy is enabled and can be used with the configured feature set..
// It should do nothing if the feature doesn't need to configure it.
func (f *admissionControllerFeature) ManageSingleContainerNodeAgent(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *admissionControllerFeature) ManageNodeAgent(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *admissionControllerFeature) ManageClusterChecksRunner(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *admissionControllerFeature) ManageOtelAgentGateway(managers feature.PodTemplateManagers) error {
	return nil
}

func (f *admissionControllerFeature) ClusterAgentProviderCapabilities() providercaps.ProviderCapabilityMap {
	return providercaps.ProviderCapabilityMap{
		kubernetes.AKSProvider: {
			EnvVars: []providercaps.EnvVarSet{
				{
					EnvVar: corev1.EnvVar{
						Name:  DDAdmissionControllerAddAKSSelectors,
						Value: "true",
					},
					Containers: []apicommon.AgentContainerName{
						apicommon.ClusterAgentContainerName,
					},
				},
			},
		},
	}
}
