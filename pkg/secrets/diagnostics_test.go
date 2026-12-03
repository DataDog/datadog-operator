// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package secrets

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackendSafeDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires shell")
	}
	for _, tc := range []struct {
		name, script, diagnostic string
		timeout                  time.Duration
		max                      int
	}{
		{"timeout", "exec sleep 1", "secret backend timed out", 20 * time.Millisecond, 1024},
		{"exit", "echo SENSITIVE >&2; exit 7", "secret backend exited with code 7", time.Second, 1024},
		{"invalid JSON", "printf SENSITIVE", "secret backend returned invalid JSON", time.Second, 1024},
		{"output limit", "printf SENSITIVE_OUTPUT_TOO_LONG", "secret backend output exceeded size limit", time.Second, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sb := &SecretBackend{cmd: "/bin/sh", cmdArgs: []string{"-c", tc.script}, cmdTimeout: tc.timeout, cmdOutputMaxSize: tc.max}
			values, err := sb.Decrypt([]string{"ENC[requested]"})
			require.Error(t, err)
			assert.Nil(t, values)
			assert.True(t, Retriable(err))
			assert.Equal(t, tc.diagnostic, Diagnostic(err))
			assert.EqualError(t, err, tc.diagnostic)
			assert.Empty(t, FailedHandles(err))
		})
	}
	sb := &SecretBackend{cmd: "/SENSITIVE/missing-command", cmdTimeout: time.Second, cmdOutputMaxSize: 1024}
	_, err := sb.Decrypt([]string{"ENC[requested]"})
	require.Error(t, err)
	assert.Equal(t, "secret backend command failed", Diagnostic(err))
	assert.EqualError(t, err, "secret backend command failed")
	assert.Equal(t, "secret backend failed", Diagnostic(errors.New("SENSITIVE")))
}

func TestBackendCollectsOnlyRequestedFailedHandles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires shell")
	}
	sb := &SecretBackend{
		cmd: "/bin/sh", cmdArgs: []string{"-c", `printf '%s' '{"ok":{"value":"SENSITIVE_VALUE"},"rejected":{"error":"SENSITIVE_ERROR"},"empty":{"value":""},"SENSITIVE_UNEXPECTED":{"error":"SENSITIVE_ERROR"}}'`},
		cmdTimeout: time.Second, cmdOutputMaxSize: 4096,
	}
	values, err := sb.Decrypt([]string{"ENC[ok]", "ENC[rejected]", "ENC[missing]", "ENC[empty]"})
	require.Error(t, err)
	assert.Nil(t, values)
	assert.False(t, Retriable(err))
	assert.Equal(t, []string{"rejected", "missing", "empty"}, FailedHandles(err))
	assert.EqualError(t, err, "secret handles could not be resolved: rejected, missing, empty")
	assert.NotContains(t, err.Error(), "SENSITIVE")
	handles := FailedHandles(err)
	handles[0] = "modified"
	assert.Equal(t, "rejected", FailedHandles(err)[0])
}

func TestBackendDiagnosticPreservesCause(t *testing.T) {
	cause := errors.New("SENSITIVE underlying failure")
	err := backendError(cause, true, "secret backend timed out")
	assert.EqualError(t, err, "secret backend timed out")
	assert.ErrorIs(t, err, cause)
	assert.True(t, Retriable(err))
}
