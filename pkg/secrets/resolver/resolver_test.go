// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package resolver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/DataDog/datadog-operator/pkg/secrets"
)

const (
	dummyCert = "-----BEGIN CERTIFICATE-----\nDUMMYCERT\n-----END CERTIFICATE-----\n"
	dummyKey  = "-----BEGIN PRIVATE KEY-----\nDUMMYKEY\n-----END PRIVATE KEY-----\n"
)

var dummyValues = map[string]string{
	"ns/client;tls.crt": dummyCert,
	"ns/client;tls.key": dummyKey,
	"prod/password":     "DUMMYPASSWORD",
	"ns/other;y":        "OTHERSECRET",
	"ns/looks;enc":      "ENC[ns/other;y]",
}

// fakeBackend resolves dummyValues, fails other handles and records the refs of each run.
type fakeBackend struct{ runs [][]string }

func (f *fakeBackend) Decrypt(refs []string) (map[string]string, error) {
	f.runs = append(f.runs, refs)
	out := map[string]string{}
	var failed []string
	for _, ref := range refs {
		h, _ := secrets.ParseEnc(ref)
		v, ok := dummyValues[h]
		if !ok {
			failed = append(failed, h)
			continue
		}
		out[ref] = v
	}
	if len(failed) > 0 {
		return nil, secrets.NewDecryptorError(&secrets.HandleResolutionError{Handles: failed}, false)
	}

	return out, nil
}

func newTestResolver() (*Resolver, *fakeBackend) {
	b := &fakeBackend{}
	return New(b, nil, Access{}), b
}

func TestResolveJSONWithoutReferences(t *testing.T) {
	for name, in := range map[string]string{
		"plain":       `{"name": "test",   "n": 1.0, "big": 12345678901234567890}`,
		"inline":      `{"message": "token is ENC[prod/password] here"}`,
		"key only":    `{"ENC[prod/password]": "value"}`,
		"invalid":     `{"cert": "ENC[ns/client;tls.crt]"`,
		"trailing":    `{"cert": "ENC[ns/client;tls.crt]"} {}`,
		"not encoded": `{"cert": "ENC(ns/client;tls.crt)"}`,
	} {
		t.Run(name, func(t *testing.T) {
			r, b := newTestResolver()
			res, err := r.ResolveJSON("ns", in)
			require.NoError(t, err)
			assert.Equal(t, Result{JSON: in}, res, "input must be returned byte for byte")
			assert.Empty(t, b.runs)
		})
	}
}

func TestResolveJSON(t *testing.T) {
	r, b := newTestResolver()
	in := `{
		"name": "api test",
		"n": 1, "f": 1.5, "big": 12345678901234567890, "b": true, "z": null, "e": {}, "a": [],
		"yes": "yes", "octal": "0755", "date": "2024-01-01", "dotted.key": "v", "uni": "héllo ✓",
		"esc": "x\/y", "huge": 123456789012345678901234567890, "<<": {"m": 1}, "html": "<a & b>",
		"certificate": {
			"cert": {"content": "ENC[ns/client;tls.crt]"},
			"key": {"content": "  ENC[ns/client;tls.key]\t"}
		},
		"list": ["ENC[prod/password]", 2, {"p": "ENC[prod/password]"}]
	}`
	want := fmt.Sprintf(`{
		"name": "api test",
		"n": 1, "f": 1.5, "big": 12345678901234567890, "b": true, "z": null, "e": {}, "a": [],
		"yes": "yes", "octal": "0755", "date": "2024-01-01", "dotted.key": "v", "uni": "héllo ✓",
		"esc": "x/y", "huge": 123456789012345678901234567890, "<<": {"m": 1}, "html": "<a & b>",
		"certificate": {
			"cert": {"content": %q},
			"key": {"content": %q}
		},
		"list": ["DUMMYPASSWORD", 2, {"p": "DUMMYPASSWORD"}]
	}`, dummyCert, dummyKey)

	res, err := r.ResolveJSON("ns", in)
	require.NoError(t, err)
	out := res.JSON
	assert.JSONEq(t, want, out)
	assert.ElementsMatch(t, []string{dummyCert, dummyKey, "DUMMYPASSWORD"}, res.Values)
	assert.Contains(t, out, `"big":12345678901234567890`, "large integers must keep their digits")
	assert.Contains(t, out, `"huge":123456789012345678901234567890`)
	assert.Contains(t, out, `"html":"<a & b>"`, "no HTML escaping")
	assert.Equal(t, [][]string{{"ENC[ns/client;tls.crt]", "ENC[ns/client;tls.key]", "ENC[prod/password]"}}, b.runs,
		"one backend run with each unique handle once")
}

func TestResolveJSONTopLevelArray(t *testing.T) {
	r, _ := newTestResolver()
	res, err := r.ResolveJSON("ns", `["ENC[prod/password]", 1]`)
	require.NoError(t, err)
	assert.JSONEq(t, `["DUMMYPASSWORD", 1]`, res.JSON)
}

func TestResolveJSONEscapedReference(t *testing.T) {
	in := `{"p": "\u0045NC[prod/password]"}`
	assert.True(t, HasReferences(in))
	r, _ := newTestResolver()
	res, err := r.ResolveJSON("ns", in)
	require.NoError(t, err)
	assert.JSONEq(t, `{"p": "DUMMYPASSWORD"}`, res.JSON)
}

func TestResolveJSONValueLooksLikeReference(t *testing.T) {
	r, _ := newTestResolver()
	res, err := r.ResolveJSON("ns", `{"v": "ENC[ns/looks;enc]", "other": "ENC[ns/other;y]"}`)
	require.NoError(t, err)
	assert.JSONEq(t, `{"v": "ENC[ns/other;y]", "other": "OTHERSECRET"}`, res.JSON, "resolved values stay literal")
}

func TestResolveJSONUnresolved(t *testing.T) {
	for name, tc := range map[string]struct {
		in       string
		handles  []string
		resolved []string
	}{
		"missing handle": {
			in:      `{"v": "ENC[ns/missing;x]"}`,
			handles: []string{"ns/missing;x"},
		},
		"partially resolved": {
			in:       `{"ok": "ENC[ns/client;tls.key]", "bad": "ENC[ns/bad;x]", "p": "ENC[prod/password]"}`,
			handles:  []string{"ns/bad;x"},
			resolved: []string{"ns/client;tls.key", "prod/password"},
		},
		"empty reference": {
			in:      `{"v": " ENC[] ", "p": "ENC[prod/password]"}`,
			handles: []string{"empty ENC[] reference"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := newTestResolver()
			res, err := r.ResolveJSON("ns", tc.in)
			require.ErrorIs(t, err, ErrUnresolved)
			assert.Equal(t, Result{}, res, "a partially resolved payload must not be returned")
			for _, h := range tc.handles {
				assert.Contains(t, err.Error(), h)
			}
			for _, h := range tc.resolved {
				assert.NotContains(t, err.Error(), h)
			}
			for _, s := range []string{"DUMMYKEY", "DUMMYPASSWORD", "DUMMYBACKENDERROR"} {
				assert.NotContains(t, err.Error(), s)
			}
		})
	}
}

func TestResolveJSONNoBackend(t *testing.T) {
	r := New(nil, nil, Access{})
	in := `{"v": "ENC[prod/password]"}`
	res, err := r.ResolveJSON("ns", in)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.EqualError(t, err, "unable to resolve secret references: no secret backend is configured")
	assert.Equal(t, Result{}, res, "references must not be sent as literal text")

	in = `{"v": "plain"}`
	res, err = r.ResolveJSON("ns", in)
	require.NoError(t, err)
	assert.Equal(t, Result{JSON: in}, res)
}

func TestResolveJSONDisabled(t *testing.T) {
	r := Disabled()
	res, err := r.ResolveJSON("ns", `{"v": "ENC[prod/password]"}`)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.EqualError(t, err, "unable to resolve secret references: secret references in resources are not enabled on the Operator")
	assert.Equal(t, Result{}, res, "references must not be sent as literal text")

	in := `{"v": "plain"}`
	res, err = r.ResolveJSON("ns", in)
	require.NoError(t, err)
	assert.Equal(t, Result{JSON: in}, res)
}

func TestResolveJSONInvalidConfig(t *testing.T) {
	b := &fakeBackend{}
	r := New(b, fmt.Errorf("config contains SENSITIVE"), Access{})
	res, err := r.ResolveJSON("ns", `{"v": "ENC[prod/password]"}`)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.NotContains(t, err.Error(), "SENSITIVE")
	assert.EqualError(t, Cause(err), "config contains SENSITIVE")
	assert.Equal(t, Result{}, res)

	res, err = r.ResolveJSON("ns", `{"v": "plain"}`)
	require.NoError(t, err)
	assert.Equal(t, Result{JSON: `{"v": "plain"}`}, res)
	assert.Empty(t, b.runs)
}

func TestResolveJSONWithSecretBackend(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake backend is a shell script")
	}
	script := filepath.Join(t.TempDir(), "backend.sh")
	body := `#!/bin/sh
cat > /dev/null
cat <<'EOF'
{"ns/client;tls.key": {"value": "-----BEGIN PRIVATE KEY-----\nDUMMYKEY\n-----END PRIVATE KEY-----\n"}, "ns/bad;x": {"error": "DUMMYBACKENDERROR"}}
EOF
`
	require.NoError(t, os.WriteFile(script, []byte(body), 0o700))
	secrets.SetSecretBackendCommand(script)
	t.Cleanup(func() { secrets.SetSecretBackendCommand("") })

	r := New(secrets.NewSecretBackend(), nil, Access{})
	res, err := r.ResolveJSON("ns", `{"key": "ENC[ns/client;tls.key]"}`)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"key": %q}`, dummyKey), res.JSON)

	_, err = r.ResolveJSON("ns", `{"key": "ENC[ns/client;tls.key]", "bad": "ENC[ns/bad;x]"}`)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.Contains(t, err.Error(), "ns/bad;x (backend reported an error)")
	assert.NotContains(t, err.Error(), "DUMMY")
	// The backend's own message is kept only for operator logs.
	assert.EqualError(t, Cause(err), "an error occurred while decrypting 'ns/bad;x': DUMMYBACKENDERROR")
	assert.Nil(t, Cause(errors.New("other")))
}

func TestResolveJSONFailedHandlesWithoutRetries(t *testing.T) {
	r, b := newTestResolver()
	_, err := r.ResolveJSON("ns", `{"p": "ENC[prod/password]", "bad": "ENC[ns/bad;x]"}`)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.Equal(t, [][]string{
		{"ENC[ns/bad;x]", "ENC[prod/password]"},
	}, b.runs, "structured handle errors do not need individual retries")

	r, b = newTestResolver()
	_, err = r.ResolveJSON("ns", `{"bad": "ENC[ns/bad;x]"}`)
	assert.EqualError(t, err, "unable to resolve secret references: ns/bad;x")
	assert.Len(t, b.runs, 1, "a single handle isn't retried")
}

// brokenBackend fails every run like a crashed or timed out backend.
type brokenBackend struct{ fakeBackend }

func (f *brokenBackend) Decrypt(refs []string) (map[string]string, error) {
	_, _ = f.fakeBackend.Decrypt(refs)
	return nil, secrets.NewDecryptorError(errors.New("timeout DUMMYBACKENDERROR"), true)
}

func TestResolveJSONBackendRunFails(t *testing.T) {
	b := &brokenBackend{}
	_, err := New(b, nil, Access{}).ResolveJSON("ns", `{"p": "ENC[prod/password]", "o": "ENC[ns/other;y]"}`)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.EqualError(t, err, "unable to resolve secret references: secret backend failed")
	assert.Len(t, b.runs, 1, "a failed run isn't retried per handle")
}

func TestResolveJSONUnconfiguredBackend(t *testing.T) {
	var nilBackend *secrets.SecretBackend
	for name, backend := range map[string]secrets.Decryptor{
		"nil interface":        nil,
		"typed nil":            nilBackend,
		"unconfigured command": &secrets.SecretBackend{},
	} {
		t.Run(name, func(t *testing.T) {
			r := New(backend, nil, Access{})
			res, err := r.ResolveJSON("ns", `{"v":"ENC[prod/password]"}`)
			require.ErrorIs(t, err, ErrUnresolved)
			assert.EqualError(t, err, "unable to resolve secret references: no secret backend is configured")
			assert.Empty(t, res)
			res, err = r.ResolveJSON("ns", `{"v":"plain"}`)
			require.NoError(t, err)
			assert.Equal(t, `{"v":"plain"}`, res.JSON)
		})
	}
}

// retryTimeoutBackend would time out if the resolver retried individual handles.
type retryTimeoutBackend struct{ calls int }

func (b *retryTimeoutBackend) Decrypt(_ []string) (map[string]string, error) {
	b.calls++
	if b.calls == 1 {
		return nil, secrets.NewDecryptorError(errors.New("SENSITIVE batch failure"), false)
	}
	return nil, secrets.NewDecryptorError(errors.New("SENSITIVE timeout"), true)
}

func TestResolveJSONUnknownFailureDoesNotRetryHandles(t *testing.T) {
	b := &retryTimeoutBackend{}
	res, err := New(b, nil, Access{}).ResolveJSON("ns", `["ENC[first]","ENC[second]"]`)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.EqualError(t, err, "unable to resolve secret references: secret backend failed")
	assert.Empty(t, res)
	assert.Equal(t, 1, b.calls)
}

type incompleteBackend struct{}

func (incompleteBackend) Decrypt(_ []string) (map[string]string, error) {
	return map[string]string{"ENC[ok]": "SENSITIVE", "ENC[empty]": ""}, nil
}

func TestResolveJSONIncompleteBackendResponse(t *testing.T) {
	res, err := New(incompleteBackend{}, nil, Access{}).ResolveJSON("ns", `["ENC[ok]","ENC[empty]","ENC[missing]"]`)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.EqualError(t, err, "unable to resolve secret references: empty (empty value), missing (not returned)")
	assert.Empty(t, res)
}

func TestResolveJSONSafeBackendDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires shell")
	}
	for _, tc := range []struct{ name, body, want string }{
		{"exit", "echo SENSITIVE >&2; exit 7", "secret backend exited with code 7"},
		{"invalid JSON", "printf SENSITIVE", "secret backend returned invalid JSON"},
		{"failed handles", `printf '%s' '{"good":{"value":"SENSITIVE_VALUE"},"bad":{"error":"SENSITIVE_ERROR"},"SENSITIVE_KEY":{"error":"SENSITIVE_ERROR"}}'`, "bad (backend reported an error), missing (not returned)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := filepath.Join(t.TempDir(), "SENSITIVE-command.sh")
			require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\n"+tc.body+"\n"), 0o700))
			secrets.SetSecretBackendCommand(script)
			t.Cleanup(func() { secrets.SetSecretBackendCommand("") })
			res, err := New(secrets.NewSecretBackend(), nil, Access{}).ResolveJSON("ns", `["ENC[good]","ENC[bad]","ENC[missing]"]`)
			require.ErrorIs(t, err, ErrUnresolved)
			assert.EqualError(t, err, "unable to resolve secret references: "+tc.want)
			assert.Empty(t, res)
		})
	}
}

func TestResolveJSONInvalidConfigWithoutBackend(t *testing.T) {
	r := New(nil, errors.New("SENSITIVE configuration error"), Access{})
	_, err := r.ResolveJSON("ns", `{"v":"ENC[prod/password]"}`)
	require.ErrorIs(t, err, ErrUnresolved)
	assert.EqualError(t, err, "unable to resolve secret references: invalid secret configuration")
}

func TestResolveJSONCachedHandleStillChecksAccess(t *testing.T) {
	b := &fakeBackend{}
	r := New(secrets.NewCachedDecryptor(b, time.Minute), nil, Access{Namespaced: true})
	spec := `{"key": "ENC[ns/client;tls.key]"}`

	res, err := r.ResolveJSON("ns", spec)
	require.NoError(t, err)
	assert.Equal(t, []string{dummyKey}, res.Values)

	_, err = r.ResolveJSON("other", spec)
	require.ErrorIs(t, err, ErrDenied, "a cached value is not served to a namespace without access")

	res, err = r.ResolveJSON("ns", spec)
	require.NoError(t, err)
	assert.Equal(t, []string{dummyKey}, res.Values)
	assert.Len(t, b.runs, 1, "the second allowed resolution reads the cache")
}
