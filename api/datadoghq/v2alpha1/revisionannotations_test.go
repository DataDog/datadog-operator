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

func TestDatadogAnnotations_FiltersFleetAndLegacyExperimentAnnotations(t *testing.T) {
	filtered := DatadogAnnotations(map[string]string{
		"preview.datadoghq.com/feature":                    "on",
		"experiment.datadoghq.com/signal":                  "start",
		"experiment.datadoghq.com/expected-spec-hash":      "abc",
		"fleet.datadoghq.com/pending-task-id":              "task-1",
		"fleet.datadoghq.com/config-hash":                  "hash",
		"kubectl.kubernetes.io/last-applied-configuration": "{}",
	})

	assert.Equal(t, map[string]string{"preview.datadoghq.com/feature": "on"}, filtered)
}

func TestDatadogAnnotations_NilForEmptyFilteredSet(t *testing.T) {
	// Empty and absent annotation maps must hash identically, so the filter
	// returns nil rather than an empty map for both.
	assert.Nil(t, DatadogAnnotations(nil))
	assert.Nil(t, DatadogAnnotations(map[string]string{"kubectl.kubernetes.io/x": "y"}))

	emptyHash, err := DatadogAnnotationsHash(nil)
	require.NoError(t, err)
	filteredOutHash, err := DatadogAnnotationsHash(map[string]string{"kubectl.kubernetes.io/x": "y"})
	require.NoError(t, err)
	assert.Equal(t, emptyHash, filteredOutHash)
}
