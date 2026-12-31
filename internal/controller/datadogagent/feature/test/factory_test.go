package test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/pkg/testutils"

	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/apm"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/checkrunner"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/cspm"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/cws"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/dataplane"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/enabledefault"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/flightrecorder"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/gpu"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/hostprofiler"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/livecontainer"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/npm"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/otelcollector"
	_ "github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature/privateactionrunner"
)

func TestBuilder(t *testing.T) {

	tests := []struct {
		name                   string
		dda                    *v2alpha1.DatadogAgent
		featureOptions         feature.Options
		wantCoreAgentComponent bool
		wantAgentContainer     map[common.AgentContainerName]bool
	}{
		{
			name: "Default DDA",
			dda: testutils.NewDatadogAgentBuilder().
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Default DDA with single container strategy, 1 single container",
			dda: testutils.NewDatadogAgentBuilder().
				WithSingleContainerStrategy(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: true,
				common.CoreAgentContainerName:               false,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              false,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Data Plane enabled by feature options with single container strategy, 1 single container",
			dda: testutils.NewDatadogAgentBuilder().
				WithSingleContainerStrategy(true).
				WithNodeAgentImage("agent:7.84.0-rc.5").
				BuildWithDefaults(),
			featureOptions: feature.Options{
				DefaultDataPlaneEnabled: true,
			},
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: true,
				common.CoreAgentContainerName:               false,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              false,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "APM enabled, 2 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithAPMEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "APM enabled with single container strategy, 1 single container",
			dda: testutils.NewDatadogAgentBuilder().
				WithSingleContainerStrategy(true).
				WithAPMEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: true,
				common.CoreAgentContainerName:               false,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              false,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "APM, NPM enabled, 3 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithAPMEnabled(true).
				WithNPMEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             true,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "APM, NPM enabled with single container strategy, 3 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithSingleContainerStrategy(true).
				WithAPMEnabled(true).
				WithNPMEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             true,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			// CSPM runs its checks in the system-probe by default, so no security-agent.
			name: "APM, NPM, CSPM enabled, 3 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithAPMEnabled(true).
				WithNPMEnabled(true).
				WithCSPMEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             true,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "APM, NPM, CSPM enabled with single container strategy, 3 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithSingleContainerStrategy(true).
				WithAPMEnabled(true).
				WithNPMEnabled(true).
				WithCSPMEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             true,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "APM, NPM, CSPM enabled with runInSystemProbe disabled, 4 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithAPMEnabled(true).
				WithNPMEnabled(true).
				WithCSPMEnabled(true).
				WithCSPMRunInSystemProbe(false).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             true,
				common.SecurityAgentContainerName:           true,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			// CWS sends its events from the system-probe by default, so no security-agent.
			name: "CWS enabled, 3 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithCWSEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             true,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "CWS enabled with directSendFromSystemProbe disabled, 4 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithCWSEnabled(true).
				WithCWSDirectSendFromSystemProbe(false).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             true,
				common.SecurityAgentContainerName:           true,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Default DDA, otel collector feature enabled",
			dda: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            true,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Default DDA, otel collector feature disabled",
			dda: testutils.NewDatadogAgentBuilder().
				WithOTelCollectorEnabled(false).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Default DDA, host profiler feature enabled",
			dda: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/host-profiler-enabled": "true"}).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         true,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Default DDA, host profiler feature disabled",
			dda: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/host-profiler-enabled": "false"}).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Default DDA, default feature Option, adp-enabled annotation true",
			dda: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/adp-enabled": "true"}).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          true,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Default DDA, default feature Option, adp-enabled annotation false",
			dda: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/adp-enabled": "false"}).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "GPU monitoring enabled, 3 agents",
			dda: testutils.NewDatadogAgentBuilder().
				WithGPUMonitoringEnabled(true).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             true,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
		{
			name: "Default DDA, private action runner feature enabled",
			dda: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/private-action-runner-enabled": "true"}).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     true,
			},
		},
		{
			name: "Default DDA, private action runner feature disabled",
			dda: testutils.NewDatadogAgentBuilder().
				WithAnnotations(map[string]string{"agent.datadoghq.com/private-action-runner-enabled": "false"}).
				BuildWithDefaults(),
			wantAgentContainer: map[common.AgentContainerName]bool{
				common.UnprivilegedSingleAgentContainerName: false,
				common.CoreAgentContainerName:               true,
				common.ProcessAgentContainerName:            false,
				common.TraceAgentContainerName:              true,
				common.SystemProbeContainerName:             false,
				common.SecurityAgentContainerName:           false,
				common.OtelAgent:                            false,
				common.HostProfiler:                         false,
				common.AgentDataPlaneContainerName:          false,
				common.PrivateActionRunnerContainerName:     false,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, requiredComponents, _ := feature.BuildFeatures(tt.dda, &tt.dda.Spec, tt.dda.Status.RemoteConfigConfiguration, &tt.featureOptions)

			assert.True(t, *requiredComponents.Agent.IsRequired)

			for name, required := range tt.wantAgentContainer {
				assert.Equal(t, wantAgentContainer(name, requiredComponents), required, "container %s", name)
			}
		})
	}
}

func TestPrivateActionRunnerSpecContainerSelection(t *testing.T) {
	for _, nodeEnabled := range []bool{true, false} {
		t.Run(map[bool]string{true: "both agents", false: "cluster only"}[nodeEnabled], func(t *testing.T) {
			dda := testutils.NewDatadogAgentBuilder().BuildWithDefaults()
			dda.Spec.Features.PrivateActionRunner = &v2alpha1.PrivateActionRunnerFeatureConfig{
				Enabled: new(true),
			}
			dda.Spec.Features.PrivateActionRunner.NodeAgent = &v2alpha1.PrivateActionRunnerComponentConfig{Enabled: new(nodeEnabled)}
			_, enabled, components, _ := feature.BuildFeatures(dda, &dda.Spec, nil, &feature.Options{})
			assert.True(t, components.ClusterAgent.IsEnabled())
			assert.Equal(t, wantAgentContainer(common.PrivateActionRunnerContainerName, components), nodeEnabled)
			assert.True(t, slices.ContainsFunc(enabled, func(f feature.Feature) bool {
				return f.ID() == feature.PrivateActionRunnerIDType
			}))
		})
	}
}

func wantAgentContainer(wantedContainer common.AgentContainerName, requiredComponents feature.RequiredComponents) bool {
	return slices.Contains(requiredComponents.Agent.Containers, wantedContainer)
}

func TestPrivateActionRunnerDisabledFeatureIsConfigured(t *testing.T) {
	dda := testutils.NewDatadogAgentBuilder().BuildWithDefaults()
	dda.Spec.Features.PrivateActionRunner = &v2alpha1.PrivateActionRunnerFeatureConfig{Enabled: new(false)}
	configured, enabled, components, _ := feature.BuildFeatures(dda, &dda.Spec, nil, &feature.Options{})
	isPAR := func(f feature.Feature) bool { return f.ID() == feature.PrivateActionRunnerIDType }
	assert.True(t, slices.ContainsFunc(configured, isPAR))
	assert.False(t, slices.ContainsFunc(enabled, isPAR))
	assert.False(t, wantAgentContainer(common.PrivateActionRunnerContainerName, components))
}
