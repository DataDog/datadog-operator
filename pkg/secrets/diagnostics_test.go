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
		name, script, diagnostic, detail string
		timeout                          time.Duration
		max                              int
	}{
		{"timeout", "exec sleep 1", "secret backend timed out", "command timeout", 20 * time.Millisecond, 1024},
		{"exit", "echo SENSITIVE >&2; exit 7", "secret backend exited with code 7", "exit status 7", time.Second, 1024},
		{"invalid JSON", "printf SENSITIVE", "secret backend returned invalid JSON", "invalid character", time.Second, 1024},
		{"output limit", "printf SENSITIVE_OUTPUT_TOO_LONG", "secret backend output exceeded size limit", "command output was too long", time.Second, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sb := &SecretBackend{cmd: "/bin/sh", cmdArgs: []string{"-c", tc.script}, cmdTimeout: tc.timeout, cmdOutputMaxSize: tc.max}
			values, err := sb.Decrypt([]string{"ENC[requested]"})
			require.Error(t, err)
			assert.Nil(t, values)
			assert.True(t, Retriable(err))
			assert.Equal(t, tc.diagnostic, Diagnostic(err))
			assert.Contains(t, err.Error(), tc.detail)
			assert.Empty(t, FailureSummary(err))
		})
	}
	sb := &SecretBackend{cmd: "/SENSITIVE/missing-command", cmdTimeout: time.Second, cmdOutputMaxSize: 1024}
	_, err := sb.Decrypt([]string{"ENC[requested]"})
	require.Error(t, err)
	assert.Equal(t, "secret backend command failed", Diagnostic(err))
	assert.Contains(t, err.Error(), "error while running '/SENSITIVE/missing-command'")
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
	// Error keeps backend detail for operator logs; Diagnostic and FailureSummary stay value-free.
	require.EqualError(t, err, "an error occurred while decrypting 'rejected': SENSITIVE_ERROR; "+
		"secret handle 'missing' was not decrypted by the secret_backend_command; "+
		"decrypted secret for 'empty' is empty")
	assert.Equal(t, "secret backend failed", Diagnostic(err))
	assert.Equal(t, "rejected (backend reported an error), missing (not returned), empty (empty value)", FailureSummary(err))
	assert.NotContains(t, FailureSummary(err), "SENSITIVE")
}

func TestBackendDiagnosticPreservesCause(t *testing.T) {
	cause := errors.New("SENSITIVE underlying failure")
	err := backendError(cause, true, "secret backend timed out")
	require.EqualError(t, err, "SENSITIVE underlying failure")
	assert.Equal(t, "secret backend timed out", Diagnostic(err))
	require.ErrorIs(t, err, cause)
	assert.True(t, Retriable(err))
}
