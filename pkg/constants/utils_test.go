// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2024-present Datadog, Inc.
package constants

import (
	"fmt"
	"testing"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"

	"github.com/stretchr/testify/assert"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestServiceAccountNameOverride(t *testing.T) {
	customServiceAccount := "fake"
	ddaName := "test-dda"
	tests := []struct {
		name string
		dda  *v2alpha1.DatadogAgent
		want map[v2alpha1.ComponentName]string
	}{
		{
			name: "custom serviceaccount for dca and clc",
			dda: &v2alpha1.DatadogAgent{
				ObjectMeta: v1.ObjectMeta{
					Name: ddaName,
				},
				Spec: v2alpha1.DatadogAgentSpec{
					Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
						v2alpha1.ClusterAgentComponentName: {
							ServiceAccountName: &customServiceAccount,
						},
						v2alpha1.ClusterChecksRunnerComponentName: {
							ServiceAccountName: &customServiceAccount,
						},
					},
				},
			},
			want: map[v2alpha1.ComponentName]string{
				v2alpha1.ClusterAgentComponentName:        customServiceAccount,
				v2alpha1.NodeAgentComponentName:           fmt.Sprintf("%s-%s", ddaName, DefaultAgentResourceSuffix),
				v2alpha1.ClusterChecksRunnerComponentName: customServiceAccount,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := map[v2alpha1.ComponentName]string{}
			res[v2alpha1.NodeAgentComponentName] = GetAgentServiceAccount(tt.dda.Name, &tt.dda.Spec)
			res[v2alpha1.ClusterChecksRunnerComponentName] = GetClusterChecksRunnerServiceAccount(tt.dda.Name, &tt.dda.Spec)
			res[v2alpha1.ClusterAgentComponentName] = GetClusterAgentServiceAccount(tt.dda.Name, &tt.dda.Spec)
			for name, sa := range tt.want {
				if res[name] != sa {
					t.Errorf("Service Account Override error = %v, want %v", res[name], tt.want[name])
				}
			}
		})
	}
}

func TestDefaultDeploymentProbes(t *testing.T) {
	const leaderReadinessBlipSeconds int32 = 15

	startup, nodeStartup := GetDefaultDeploymentStartupProbe(), GetDefaultStartupProbe()
	assert.Equal(t, int32(5), startup.PeriodSeconds)
	assert.Equal(t, nodeStartup.ProbeHandler, startup.ProbeHandler)
	// The kubelet can start a probe up to one period after its initial delay.
	assert.GreaterOrEqual(t,
		startup.InitialDelaySeconds+(startup.FailureThreshold-1)*startup.PeriodSeconds,
		nodeStartup.InitialDelaySeconds+nodeStartup.FailureThreshold*nodeStartup.PeriodSeconds,
	)

	readiness := GetDefaultDeploymentReadinessProbe()
	assert.Equal(t, int32(5), readiness.PeriodSeconds)
	assert.Equal(t, GetDefaultReadinessProbe().ProbeHandler, readiness.ProbeHandler)
	assert.Greater(t, (readiness.FailureThreshold-1)*readiness.PeriodSeconds, leaderReadinessBlipSeconds)

	assert.Equal(t, int32(15), nodeStartup.PeriodSeconds)
	assert.Equal(t, int32(15), GetDefaultReadinessProbe().PeriodSeconds)
}
