// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package comparison

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

func legacyGenerateMD5ForSpec(spec any) (string, error) {
	b, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	/* #nosec */
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:]), nil
}

func TestGenerateMD5ForSpecMatchesJSONMarshal(t *testing.T) {
	tests := []struct {
		name string
		spec any
	}{
		{name: "nil", spec: nil},
		{name: "empty map", spec: map[string]string{}},
		{name: "nil map", spec: map[string]string(nil)},
		{
			name: "special chars and newlines",
			spec: map[string]string{
				"html":    "<tag>&value</tag>",
				"newline": "line1\nline2\n",
				"quotes":  `"quoted"\path`,
				"unicode": "日本語-🚀", //nolint:gosmopolitan // intentional Unicode test fixture
			},
		},
		{
			name: "datadog agent spec",
			spec: v2alpha1.DatadogAgentSpec{
				Global: &v2alpha1.GlobalConfig{
					ClusterName: new("test-cluster"),
					Tags:        []string{"env:prod", "team:container"},
				},
				Override: map[v2alpha1.ComponentName]*v2alpha1.DatadogAgentComponentOverride{
					v2alpha1.NodeAgentComponentName: {
						Env: []corev1.EnvVar{
							{Name: "DD_FOO", Value: "bar"},
						},
					},
				},
			},
		},
		{
			name: "large payload exceeding pool cap",
			spec: map[string]string{
				"big": strings.Repeat("abcdefghij", 8000),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want, err := legacyGenerateMD5ForSpec(tt.spec)
			require.NoError(t, err)

			got, err := GenerateMD5ForSpec(tt.spec)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestGenerateMD5ForSpecError(t *testing.T) {
	_, err := GenerateMD5ForSpec(func() {})
	assert.Error(t, err)
}

func TestTrimTrailingNewlineWriterMultiChunk(t *testing.T) {
	/* #nosec */
	w := trimTrailingNewlineWriter{h: md5.New()}
	for _, chunk := range []string{"line1\n", "", "line2\n"} {
		n, err := w.Write([]byte(chunk))
		require.NoError(t, err)
		assert.Equal(t, len(chunk), n)
	}
	/* #nosec */
	want := md5.Sum([]byte("line1\nline2"))
	assert.Equal(t, hex.EncodeToString(want[:]), hex.EncodeToString(w.h.Sum(nil)))
}

func TestGenerateMD5ForSpecConcurrent(t *testing.T) {
	spec := map[string]string{"a": "1", "b": "2", "c": "3"}
	want, err := legacyGenerateMD5ForSpec(spec)
	require.NoError(t, err)

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 50 {
				got, err := GenerateMD5ForSpec(spec)
				assert.NoError(t, err) //nolint:testifylint // runs in a goroutine via wg.Go; require must not be used outside the test goroutine
				assert.Equal(t, want, got)
			}
		})
	}
	wg.Wait()
}
