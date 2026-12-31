// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package secrets

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const readSecretScript = "../../scripts/readsecret.sh"

// runReadSecretScript runs scripts/readsecret.sh with a stub secret-generic-connector
// that echoes its stdin, so the output is the payload the script would send to SGC.
func runReadSecretScript(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	stub := filepath.Join(t.TempDir(), "secret-generic-connector")
	if writeErr := os.WriteFile(stub, []byte("#!/bin/sh\ncat\n"), 0o755); writeErr != nil {
		t.Fatalf("writing SGC stub: %v", writeErr)
	}

	cmd := exec.CommandContext(t.Context(), "bash", append([]string{readSecretScript}, args...)...)
	cmd.Env = append(os.Environ(), "SGC_BIN="+stub)
	cmd.Stdin = strings.NewReader(stdin)
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()

	return outBuf.String(), errBuf.String(), err
}

type sgcPayload struct {
	Version string         `json:"version"`
	Secrets []string       `json:"secrets"`
	Type    string         `json:"type"`
	Config  map[string]any `json:"config"`
}

func TestReadSecretScript_payload(t *testing.T) {
	legacy, err := json.Marshal(map[string]any{
		"version": PayloadVersion,
		"secrets": []string{"api_key", `we"ird}`},
	})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		stdin       string
		args        []string
		wantDir     string
		wantSecrets []string
	}{
		{
			name:        "operator payload",
			stdin:       string(legacy),
			args:        []string{"/etc/secret-volume"},
			wantDir:     "/etc/secret-volume",
			wantSecrets: []string{"api_key", `we"ird}`},
		},
		{
			name:        "empty extra argument from trailing space in secretBackendArgs",
			stdin:       string(legacy),
			args:        []string{"/etc/secret-volume", ""},
			wantDir:     "/etc/secret-volume",
			wantSecrets: []string{"api_key", `we"ird}`},
		},
		{
			name:        "quote and backslash in directory",
			stdin:       string(legacy),
			args:        []string{`/etc/se"cret\vol`},
			wantDir:     `/etc/se"cret\vol`,
			wantSecrets: []string{"api_key", `we"ird}`},
		},
		{
			name:        "leading and trailing whitespace",
			stdin:       " \n\t\r\n" + string(legacy) + " \n",
			args:        []string{"/etc/secret-volume"},
			wantDir:     "/etc/secret-volume",
			wantSecrets: []string{"api_key", `we"ird}`},
		},
		{
			name:        "pretty-printed json",
			stdin:       "{\n  \"version\": \"1.0\",\n  \"secrets\": [ \"api_key\" ]\n}\n",
			args:        []string{"/etc/secret-volume"},
			wantDir:     "/etc/secret-volume",
			wantSecrets: []string{"api_key"},
		},
		{
			name:        "minor version 1.1",
			stdin:       `{"secrets":["api_key"],"version":"1.1"}`,
			args:        []string{"/etc/secret-volume"},
			wantDir:     "/etc/secret-volume",
			wantSecrets: []string{"api_key"},
		},
		{
			name:        "script backend overrides type and config already in the payload",
			stdin:       `{"config":{"secrets_path":"/other"},"secrets":["api_key"],"type":"aws.secrets","version":"1.0"}`,
			args:        []string{"/etc/secret-volume"},
			wantDir:     "/etc/secret-volume",
			wantSecrets: []string{"api_key"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, err := runReadSecretScript(t, tt.stdin, tt.args...)
			if err != nil {
				t.Fatalf("script failed: %v, stderr: %s", err, stderr)
			}

			var got sgcPayload
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("payload sent to SGC is not valid JSON: %v\n%s", err, stdout)
			}
			if got.Type != "k8s.file" {
				t.Errorf("type = %q, want %q", got.Type, "k8s.file")
			}
			if got.Config["secrets_path"] != tt.wantDir {
				t.Errorf("config.secrets_path = %v, want %q", got.Config["secrets_path"], tt.wantDir)
			}
			if got.Config["max_file_read_size"] != float64(8192) {
				t.Errorf("config.max_file_read_size = %v, want 8192", got.Config["max_file_read_size"])
			}
			if !reflect.DeepEqual(got.Secrets, tt.wantSecrets) {
				t.Errorf("secrets = %q, want %q", got.Secrets, tt.wantSecrets)
			}
		})
	}
}

func TestReadSecretScript_rejectsInvalidInput(t *testing.T) {
	valid := `{"secrets":["api_key"],"version":"1.0"}`

	tests := []struct {
		name    string
		stdin   string
		args    []string
		wantErr string
	}{
		{name: "no arguments", stdin: valid, args: nil, wantErr: "expected exactly 1 argument"},
		{name: "two arguments", stdin: valid, args: []string{"/d", "extra"}, wantErr: "expected exactly 1 argument"},
		{name: "not json", stdin: "not json", args: []string{"/d"}, wantErr: "failed to unmarshal json input"},
		{name: "empty input", stdin: "", args: []string{"/d"}, wantErr: "failed to unmarshal json input"},
		{name: "major version 2", stdin: `{"secrets":["api_key"],"version":"2.0"}`, args: []string{"/d"}, wantErr: "incompatible protocol version"},
		{name: "missing version", stdin: `{"secrets":["api_key"]}`, args: []string{"/d"}, wantErr: "incompatible protocol version"},
		{name: "empty secrets", stdin: `{"secrets":[],"version":"1.0"}`, args: []string{"/d"}, wantErr: "no secrets listed in input"},
		{name: "null secrets", stdin: `{"secrets":null,"version":"1.0"}`, args: []string{"/d"}, wantErr: "no secrets listed in input"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, err := runReadSecretScript(t, tt.stdin, tt.args...)
			if err == nil {
				t.Fatalf("expected the script to fail, stdout: %s", stdout)
			}
			if stdout != "" {
				t.Errorf("SGC should not be called, got stdout: %s", stdout)
			}
			if !strings.Contains(stderr, tt.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tt.wantErr)
			}
		})
	}
}
