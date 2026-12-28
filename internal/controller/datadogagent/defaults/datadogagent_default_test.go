// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package defaults

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	assert "github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/pkg/images"
)

const (
	valueFalse = false
	valueTrue  = true
)

func Test_defaultGlobal(t *testing.T) {
	tests := []struct {
		name    string
		ddaSpec *v2alpha1.DatadogAgentSpec
		want    *v2alpha1.DatadogAgentSpec
	}{
		{
			name: "global is nil",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Global: nil,
			},
			want: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					Site:     new(defaultSite),
					Registry: ptr.To(images.DefaultImageRegistry),
					LogLevel: new(defaultLogLevel),
				},
			},
		},
		{
			name: "test registry defaulting based on site - EU",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					Site: new(defaultEuropeSite),
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					Site:     new(defaultEuropeSite),
					Registry: ptr.To(images.DatadogContainerRegistry),
					LogLevel: new(defaultLogLevel),
				},
			},
		},
		{
			name: "test registry defaulting based on site - Gov",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					Site: new(defaultGovSite),
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					Site:     new(defaultGovSite),
					Registry: ptr.To(images.DefaultGovImageRegistry),
					LogLevel: new(defaultLogLevel),
				},
			},
		},
		{
			name: "test FIPS Agent defaulting - disabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					UseFIPSAgent: new(defaultUseFIPSAgent),
					Site:         new(defaultSite),
					Registry:     ptr.To(images.DefaultImageRegistry),
					LogLevel:     new(defaultLogLevel),
				},
			},
		},
		{
			name: "test FIPS proxy defaulting - disabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					FIPS: &v2alpha1.FIPSConfig{
						Enabled: new(defaultFIPSProxyEnabled),
					},
					Site:     new(defaultSite),
					Registry: ptr.To(images.DefaultImageRegistry),
					LogLevel: new(defaultLogLevel),
				},
			},
		},
		{
			name: "test FIPS defaulting - enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					FIPS: &v2alpha1.FIPSConfig{
						Enabled: new(true),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					FIPS: &v2alpha1.FIPSConfig{
						Enabled: new(true),
						Image: &v2alpha1.AgentImageConfig{
							Name: defaultFIPSImageName,
							Tag:  defaultFIPSImageTag,
						},
						LocalAddress: new(defaultFIPSLocalAddress),
						Port:         new(defaultFIPSPort),
						PortRange:    new(defaultFIPSPortRange),
						UseHTTPS:     new(defaultFIPSUseHTTPS),
					},
					Site:     new(defaultSite),
					Registry: ptr.To(images.DefaultImageRegistry),
					LogLevel: new(defaultLogLevel),
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defaultGlobalConfig(tt.ddaSpec)

			if *tt.ddaSpec.Global.Site != *tt.want.Global.Site {
				t.Errorf("defaultGlobalConfig() Site = %v, want %v", *tt.ddaSpec.Global.Site, *tt.want.Global.Site)
			}
			if *tt.ddaSpec.Global.Registry != *tt.want.Global.Registry {
				t.Errorf("defaultGlobalConfig() Registry = %v, want %v", *tt.ddaSpec.Global.Registry, *tt.want.Global.Registry)
			}
			if *tt.ddaSpec.Global.LogLevel != *tt.want.Global.LogLevel {
				t.Errorf("defaultGlobalConfig() LogLevel = %v, want %v", *tt.ddaSpec.Global.LogLevel, *tt.want.Global.LogLevel)
			}
		})
	}
}

func Test_defaultFeatures(t *testing.T) {
	tests := []struct {
		name    string
		ddaSpec *v2alpha1.DatadogAgentSpec
		want    *v2alpha1.DatadogAgentSpec
	}{
		{
			name: "all features are nil",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: nil,
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "all features are disabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(valueFalse),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(valueFalse),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(valueFalse),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(valueFalse),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(valueFalse),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(valueFalse),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(valueFalse),
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(valueFalse),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(valueFalse),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(valueFalse),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(valueFalse),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(valueFalse),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(valueFalse),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(valueFalse),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{Enabled: new(valueFalse)},
						HTTP: &v2alpha1.OTLPHTTPConfig{Enabled: new(valueFalse)},
					}}},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(valueFalse),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled: new(valueFalse),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(valueFalse),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled:    new(valueFalse),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{Enabled: new(valueFalse)},
						Mutation:   &v2alpha1.AdmissionControllerMutationConfig{Enabled: new(valueFalse)},
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(valueFalse),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled: new(valueFalse),
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(valueFalse),
					},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(valueFalse),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(valueFalse),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(valueFalse),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(valueFalse),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(valueFalse),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(valueFalse),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(valueFalse),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(valueFalse),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(valueFalse),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(valueFalse),
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(valueFalse),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(valueFalse),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(valueFalse),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(valueFalse),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(valueFalse),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(valueFalse),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(valueFalse),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(valueFalse),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled: new(valueFalse),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(valueFalse),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(valueFalse),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(valueFalse),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(valueFalse),
						},
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(valueFalse),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(valueFalse),
						},
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(valueFalse),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled: new(valueFalse),
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(valueFalse),
					},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(valueFalse),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(valueFalse),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(valueFalse),
					},
				},
			},
		},
		{
			name: "liveProcess is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(valueTrue),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "logCollection is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled:                    new(valueTrue),
						ContainerCollectUsingFiles: new(defaultLogContainerCollectUsingFiles),
						ContainerLogsPath:          new(defaultLogContainerLogsPath),
						PodLogsPath:                new(defaultLogPodLogsPath),
						ContainerSymlinksPath:      new(defaultLogContainerSymlinksPath),
						TempStoragePath:            ptr.To(common.DefaultLogTempStoragePath),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "APM is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(valueTrue),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "NPM is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled:         new(valueTrue),
						EnableConntrack: new(defaultNPMEnableConntrack),
						CollectDNSStats: new(defaultNPMCollectDNSStats),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "USM is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(valueTrue),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "OTLP is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:  new(true),
							Endpoint: new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:  new(true),
							Endpoint: new(defaultOTLPHTTPEndpoint),
						},
					}}},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(valueTrue),
							HostPortConfig: &v2alpha1.HostPortConfig{Enabled: new(defaultOTLPGRPCHostPortEnabled)},
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(valueTrue),
							HostPortConfig: &v2alpha1.HostPortConfig{Enabled: new(defaultOTLPGRPCHostPortEnabled)},
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "ExternalMetricsServer is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled:            new(valueTrue),
						RegisterAPIService: new(defaultRegisterAPIService),
						UseDatadogMetrics:  new(defaultDatadogMetricsEnabled),
						Port:               new(defaultMetricsProviderPort),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "ClusterChecks feature with a field set, but \"enabled\" field not set",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(valueFalse),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "Admission controller enabled unset, other fields set",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(true),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(true),
						},
						MutateUnlabelled:       new(true),
						AgentCommunicationMode: new("socket"),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(true),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(valueTrue),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled:       new(valueTrue),
						ServiceName:            new(defaultAdmissionServiceName),
						AgentCommunicationMode: new("socket"),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(valueTrue),
							Mode:    new(DefaultAdmissionControllerCWSInstrumentationMode),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "Orchestrator explorer enabled unset, other fields set",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						CustomResources: []string{"datadoghq.com/v1alpha1/datadogmetrics"},
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
						CustomResources: []string{"datadoghq.com/v1alpha1/datadogmetrics"},
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "OTel Collector is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(valueTrue),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			// This test sets same defaults as the one with `Features: nil`; and leaves other configs as empty structs.
			name: "all feature configs are empty structs, configures defaults where applicable, leaves others empty",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection:           &v2alpha1.LogCollectionFeatureConfig{},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{},
					LiveProcessCollection:   &v2alpha1.LiveProcessCollectionFeatureConfig{},
					ProcessDiscovery:        &v2alpha1.ProcessDiscoveryFeatureConfig{},
					OOMKill:                 &v2alpha1.OOMKillFeatureConfig{},
					TCPQueueLength:          &v2alpha1.TCPQueueLengthFeatureConfig{},
					EBPFCheck:               &v2alpha1.EBPFCheckFeatureConfig{},
					GPU:                     &v2alpha1.GPUFeatureConfig{},
					ServiceDiscovery:        &v2alpha1.ServiceDiscoveryFeatureConfig{},
					APM:                     &v2alpha1.APMFeatureConfig{},
					ASM:                     &v2alpha1.ASMFeatureConfig{},
					CSPM:                    &v2alpha1.CSPMFeatureConfig{},
					CWS:                     &v2alpha1.CWSFeatureConfig{},
					NPM:                     &v2alpha1.NPMFeatureConfig{},
					USM:                     &v2alpha1.USMFeatureConfig{},
					OTLP:                    &v2alpha1.OTLPFeatureConfig{},
					RemoteConfiguration:     &v2alpha1.RemoteConfigurationFeatureConfig{},
					EventCollection:         &v2alpha1.EventCollectionFeatureConfig{},
					OrchestratorExplorer:    &v2alpha1.OrchestratorExplorerFeatureConfig{},
					KubeStateMetricsCore:    &v2alpha1.KubeStateMetricsCoreFeatureConfig{},
					AdmissionController:     &v2alpha1.AdmissionControllerFeatureConfig{},
					ExternalMetricsServer:   &v2alpha1.ExternalMetricsServerFeatureConfig{},
					ClusterChecks:           &v2alpha1.ClusterChecksFeatureConfig{},
					PrometheusScrape:        &v2alpha1.PrometheusScrapeFeatureConfig{},
					HelmCheck:               &v2alpha1.HelmCheckFeatureConfig{},
					ControlPlaneMonitoring:  &v2alpha1.ControlPlaneMonitoringFeatureConfig{},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "CSPM and CWS are enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(valueTrue),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(valueTrue),
						HostBenchmarks: &v2alpha1.CSPMHostBenchmarksConfig{
							Enabled: new(defaultCSPMHostBenchmarksEnabled),
						},
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled:               new(valueTrue),
						SyscallMonitorEnabled: new(defaultCWSSyscallMonitorEnabled),
						Network: &v2alpha1.CWSNetworkConfig{
							Enabled: new(defaultCWSNetworkEnabled),
						},
						SecurityProfiles: &v2alpha1.CWSSecurityProfilesConfig{
							Enabled: new(defaultCWSSecurityProfilesEnabled),
						},
						Enforcement: &v2alpha1.CWSEnforcementConfig{
							Enabled: new(defaultCWSEnforcementEnabled),
						},
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					},
					},
					},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
		{
			name: "Service Discovery is enabled",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{
						Enabled: new(valueTrue),
					},
				},
			},
			want: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					LogCollection: &v2alpha1.LogCollectionFeatureConfig{
						Enabled: new(defaultLogCollectionEnabled),
					},
					LiveProcessCollection: &v2alpha1.LiveProcessCollectionFeatureConfig{
						Enabled: new(defaultLiveProcessCollectionEnabled),
					},
					LiveContainerCollection: &v2alpha1.LiveContainerCollectionFeatureConfig{
						Enabled: new(defaultLiveContainerCollectionEnabled),
					},
					ProcessDiscovery: &v2alpha1.ProcessDiscoveryFeatureConfig{
						Enabled: new(defaultProcessDiscoveryEnabled),
					},
					OOMKill: &v2alpha1.OOMKillFeatureConfig{
						Enabled: new(defaultOOMKillEnabled),
					},
					TCPQueueLength: &v2alpha1.TCPQueueLengthFeatureConfig{
						Enabled: new(defaultTCPQueueLengthEnabled),
					},
					EBPFCheck: &v2alpha1.EBPFCheckFeatureConfig{
						Enabled: new(defaultEBPFCheckEnabled),
					},
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{
						Enabled: new(valueTrue),
					},
					GPU: &v2alpha1.GPUFeatureConfig{
						Enabled: new(defaultGPUMonitoringEnabled),
					},
					DataPlane: &v2alpha1.DataPlaneFeatureConfig{
						Dogstatsd: &v2alpha1.DataPlaneDogstatsdConfig{Enabled: new(defaultDataPlaneDogstatsdEnabled)},
					},
					APM: &v2alpha1.APMFeatureConfig{
						Enabled: new(defaultAPMEnabled),
						HostPortConfig: &v2alpha1.HostPortConfig{
							Port:    new(defaultAPMHostPort),
							Enabled: new(defaultAPMHostPortEnabled),
						},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultAPMSocketEnabled),
							Path:    new(defaultAPMSocketHostPath),
						},
						SingleStepInstrumentation: &v2alpha1.SingleStepInstrumentation{
							Enabled:           new(defaultAPMSingleStepInstrEnabled),
							LanguageDetection: &v2alpha1.LanguageDetectionConfig{Enabled: new(defaultLanguageDetectionEnabled)},
							Injector:          &v2alpha1.InjectorConfig{},
						},
						ErrorTrackingStandalone: &v2alpha1.ErrorTrackingStandalone{
							Enabled: new(defaultAPMErrorTrackingStandalone),
						},
					},
					OtelCollector: &v2alpha1.OtelCollectorFeatureConfig{
						Enabled: new(defaultOtelCollectorEnabled),
					},
					ASM: &v2alpha1.ASMFeatureConfig{
						Threats: &v2alpha1.ASMThreatsConfig{
							Enabled: new(defaultAdmissionASMThreatsEnabled),
						},
						SCA: &v2alpha1.ASMSCAConfig{
							Enabled: new(defaultAdmissionASMSCAEnabled),
						},
						IAST: &v2alpha1.ASMIASTConfig{
							Enabled: new(defaultAdmissionASMIASTEnabled),
						},
					},
					CSPM: &v2alpha1.CSPMFeatureConfig{
						Enabled: new(defaultCSPMEnabled),
					},
					CWS: &v2alpha1.CWSFeatureConfig{
						Enabled: new(defaultCWSEnabled),
					},
					NPM: &v2alpha1.NPMFeatureConfig{
						Enabled: new(defaultNPMEnabled),
					},
					USM: &v2alpha1.USMFeatureConfig{
						Enabled: new(defaultUSMEnabled),
					},
					DynamicInstrumentation: &v2alpha1.DynamicInstrumentationFeatureConfig{
						Enabled: new(defaultDynamicInstrumentationEnabled),
					},
					Dogstatsd: &v2alpha1.DogstatsdFeatureConfig{
						OriginDetectionEnabled: new(defaultDogstatsdOriginDetectionEnabled),
						HostPortConfig:         &v2alpha1.HostPortConfig{Enabled: new(defaultDogstatsdHostPortEnabled)},
						UnixDomainSocketConfig: &v2alpha1.UnixDomainSocketConfig{
							Enabled: new(defaultDogstatsdSocketEnabled),
							Path:    new(defaultDogstatsdHostSocketPath),
						},
						NonLocalTraffic: new(defaultDogstatsdNonLocalTraffic),
					},
					OTLP: &v2alpha1.OTLPFeatureConfig{Receiver: v2alpha1.OTLPReceiverConfig{Protocols: v2alpha1.OTLPProtocolsConfig{
						GRPC: &v2alpha1.OTLPGRPCConfig{
							Enabled:        new(defaultOTLPGRPCEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPGRPCEndpoint),
						},
						HTTP: &v2alpha1.OTLPHTTPConfig{
							Enabled:        new(defaultOTLPHTTPEnabled),
							HostPortConfig: nil,
							Endpoint:       new(defaultOTLPHTTPEndpoint),
						},
					}}},
					RemoteConfiguration: &v2alpha1.RemoteConfigurationFeatureConfig{
						Enabled: new(defaultRemoteConfigurationEnabled),
					},
					EventCollection: &v2alpha1.EventCollectionFeatureConfig{
						CollectKubernetesEvents: new(defaultCollectKubernetesEvents),
					},
					OrchestratorExplorer: &v2alpha1.OrchestratorExplorerFeatureConfig{
						Enabled:         new(defaultOrchestratorExplorerEnabled),
						ScrubContainers: new(defaultOrchestratorExplorerScrubContainers),
					},
					ExternalMetricsServer: &v2alpha1.ExternalMetricsServerFeatureConfig{
						Enabled: new(defaultExternalMetricsServerEnabled),
					},
					KubeStateMetricsCore: &v2alpha1.KubeStateMetricsCoreFeatureConfig{
						Enabled: new(defaultKubeStateMetricsCoreEnabled),
					},
					ClusterChecks: &v2alpha1.ClusterChecksFeatureConfig{
						Enabled:                 new(defaultClusterChecksEnabled),
						UseClusterChecksRunners: new(defaultUseClusterChecksRunners),
					},
					AdmissionController: &v2alpha1.AdmissionControllerFeatureConfig{
						Enabled: new(defaultAdmissionControllerEnabled),
						Validation: &v2alpha1.AdmissionControllerValidationConfig{
							Enabled: new(defaultAdmissionControllerValidationEnabled),
						},
						Mutation: &v2alpha1.AdmissionControllerMutationConfig{
							Enabled: new(defaultAdmissionControllerMutationEnabled),
						},
						MutateUnlabelled: new(defaultAdmissionControllerMutateUnlabelled),
						ServiceName:      new(defaultAdmissionServiceName),
						CWSInstrumentation: &v2alpha1.CWSInstrumentationConfig{
							Enabled: new(DefaultAdmissionControllerCWSInstrumentationEnabled),
						},
						KubernetesAdmissionEvents: &v2alpha1.KubernetesAdmissionEventsConfig{
							Enabled: new(defaultAdmissionControllerKubernetesAdmissionEventsEnabled),
						},
					},
					PrometheusScrape: &v2alpha1.PrometheusScrapeFeatureConfig{
						Enabled: new(defaultPrometheusScrapeEnabled),
					},
					HelmCheck: &v2alpha1.HelmCheckFeatureConfig{
						Enabled: new(defaultHelmCheckEnabled),
					},
					ControlPlaneMonitoring: &v2alpha1.ControlPlaneMonitoringFeatureConfig{
						Enabled: new(defaultControlPlaneMonitoringEnabled),
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defaultFeaturesConfig(tt.ddaSpec)

			assert.True(t, apiutils.IsEqualStruct(tt.ddaSpec.Features, tt.want.Features), "defaultFeatures() \ndiff = %s", cmp.Diff(tt.ddaSpec.Features, tt.want.Features))
		})
	}
}

func Test_defaultFeatures_ServiceDiscoveryEnabledRemainsUnsetWhenOmitted(t *testing.T) {
	tests := []struct {
		name    string
		ddaSpec *v2alpha1.DatadogAgentSpec
		wantNil bool
	}{
		{
			name: "omitted stays unset",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{},
			},
			wantNil: true,
		},
		{
			name: "explicit false is preserved",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{
						Enabled: new(false),
					},
				},
			},
			wantNil: false,
		},
		{
			name: "explicit true is preserved",
			ddaSpec: &v2alpha1.DatadogAgentSpec{
				Features: &v2alpha1.DatadogFeatures{
					ServiceDiscovery: &v2alpha1.ServiceDiscoveryFeatureConfig{
						Enabled: new(true),
					},
				},
			},
			wantNil: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defaultFeaturesConfig(tt.ddaSpec)

			assert.NotNil(t, tt.ddaSpec.Features.ServiceDiscovery)
			if tt.wantNil {
				assert.Nil(t, tt.ddaSpec.Features.ServiceDiscovery.Enabled)
			} else {
				assert.NotNil(t, tt.ddaSpec.Features.ServiceDiscovery.Enabled)
			}
		})
	}
}

func Test_DefaultProviderSpecificConfig_KubeletTLSVerify(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		// userTLSVerify is spec.global.kubelet.tlsVerify as submitted; nil means unset.
		userTLSVerify *bool
		want          *bool
	}{
		{
			// The value detection produces on a production OpenShift cluster.
			name:     "openshift-rhcos, unset: defaults to false",
			provider: "openshift-rhcos",
			want:     new(false),
		},
		{
			// The value CRC reports.
			name:     "openshift-rhel, unset: defaults to false",
			provider: "openshift-rhel",
			want:     new(false),
		},
		{
			// Documented provider annotation value; must behave like the detected form.
			name:     "bare openshift, unset: defaults to false",
			provider: "openshift",
			want:     new(false),
		},
		{
			// The operator fills gaps, it does not overrule intent.
			name:          "openshift, user set true: preserved",
			provider:      "openshift-rhcos",
			userTLSVerify: new(true),
			want:          new(true),
		},
		{
			name:          "openshift, user set false: preserved",
			provider:      "openshift-rhcos",
			userTLSVerify: new(false),
			want:          new(false),
		},
		{
			name:     "nebius, unset: defaults to false",
			provider: "nebius",
			want:     new(false),
		},
		{
			name:          "nebius, user set true: preserved",
			provider:      "nebius",
			userTLSVerify: new(true),
			want:          new(true),
		},
		{
			name:          "nebius, user set false: preserved",
			provider:      "nebius",
			userTLSVerify: new(false),
			want:          new(false),
		},
		{
			// Elsewhere the field stays nil, which emits no DD_KUBELET_TLS_VERIFY
			// at all rather than an explicit "true".
			name:     "eks: left unset",
			provider: "eks",
			want:     nil,
		},
		{
			name:     "no provider: left unset",
			provider: "",
			want:     nil,
		},
		{
			// Guards the trailing "-" in the provider prefix test.
			name:     "provider merely sharing the prefix: left unset",
			provider: "openshiftfoo",
			want:     nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ddaSpec := &v2alpha1.DatadogAgentSpec{}
			if tt.userTLSVerify != nil {
				ddaSpec.Global = &v2alpha1.GlobalConfig{
					Kubelet: &v2alpha1.KubeletConfig{TLSVerify: tt.userTLSVerify},
				}
			}

			// DefaultProviderSpecificConfig documents that it runs after this.
			DefaultDatadogAgentSpec(ddaSpec)
			DefaultProviderSpecificConfig(ddaSpec, tt.provider)

			got := ddaSpec.Global.Kubelet.TLSVerify
			if tt.want == nil {
				assert.Nil(t, got)
				return
			}
			assert.NotNil(t, got)
			assert.Equal(t, *tt.want, *got)
		})
	}
}
