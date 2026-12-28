// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package v2alpha1

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateDatadogAgent_CommonLabels_ReservedKeys(t *testing.T) {
	tests := []struct {
		name           string
		labels         map[string]string
		wantErr        bool
		errMsgContains string
	}{
		{
			name:    "no extra labels",
			labels:  nil,
			wantErr: false,
		},
		{
			name: "valid non-reserved labels",
			labels: map[string]string{
				"team":               "platform",
				"cost-center":        "ops",
				"my.company.com/env": "prod",
			},
			wantErr: false,
		},
		{
			name: "reserved agent.datadoghq.com prefix",
			labels: map[string]string{
				"agent.datadoghq.com/datadogagentprofile": "my-profile",
			},
			wantErr:        true,
			errMsgContains: "reserved key",
		},
		{
			name: "reserved operator.datadoghq.com prefix",
			labels: map[string]string{
				"operator.datadoghq.com/managed-by-store": "true",
			},
			wantErr:        true,
			errMsgContains: "reserved key",
		},
		{
			name: "reserved datadoghq.com prefix",
			labels: map[string]string{
				"datadoghq.com/custom": "value",
			},
			wantErr:        true,
			errMsgContains: "reserved key",
		},
		{
			name: "mix of valid and reserved keys",
			labels: map[string]string{
				"team":                     "platform",
				"agent.datadoghq.com/name": "foo",
			},
			wantErr:        true,
			errMsgContains: "reserved key",
		},
		{
			name: "invalid label key with spaces",
			labels: map[string]string{
				"invalid key": "value",
			},
			wantErr:        true,
			errMsgContains: "invalid label key",
		},
		{
			name: "invalid label value with slash",
			labels: map[string]string{
				"valid-key": "invalid/value",
			},
			wantErr:        true,
			errMsgContains: "invalid value",
		},
		{
			name: "invalid label key too long",
			labels: map[string]string{
				// 64 chars — exceeds the 63-char limit for a simple name
				"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": "value",
			},
			wantErr:        true,
			errMsgContains: "invalid label key",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda := &DatadogAgent{
				Spec: DatadogAgentSpec{
					Global: &GlobalConfig{
						Credentials: &DatadogCredentials{
							APIKey: new("key"),
						},
						CommonLabels: tt.labels,
					},
				},
			}
			err := ValidateDatadogAgent(dda)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errMsgContains != "" {
					assert.Contains(t, err.Error(), tt.errMsgContains)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
