// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

// Package resolver resolves ENC[] references in JSON using the Operator secret backend.
package resolver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/DataDog/datadog-operator/pkg/secrets"
)

// ErrUnresolved is returned when a payload references secrets that can't be resolved.
var ErrUnresolved = errors.New("unable to resolve secret references")

// unresolvedError has a value-free message and keeps the underlying error for logs.
type unresolvedError struct {
	msg   string
	cause error
}

func (e *unresolvedError) Error() string        { return e.msg }
func (e *unresolvedError) Is(target error) bool { return target == ErrUnresolved }

func unresolved(cause error, detail string) error {
	return &unresolvedError{msg: ErrUnresolved.Error() + ": " + detail, cause: cause}
}

// Cause returns the error behind a ResolveJSON failure, or nil. It may contain
// backend output: log it for operators, never put it in status or events.
func Cause(err error) error {
	if e, ok := errors.AsType[*unresolvedError](err); ok {
		return e.cause
	}
	return nil
}

// Resolver resolves whole-string ENC[] references in JSON values.
type Resolver struct {
	backend secrets.Decryptor
	access  Access
	// refusal, when set, is returned for every payload with references.
	refusal error
}

// Result is the outcome of ResolveJSON.
type Result struct {
	// JSON is the resolved payload, or the input when nothing was resolved.
	JSON string
	// Values are the resolved secret values, for redaction.
	Values []string
}

// New returns a Resolver using a configured backend and access rules.
func New(backend secrets.Decryptor, access Access) *Resolver {
	return &Resolver{backend: backend, access: access}
}

// Disabled returns a Resolver that refuses every reference with reason, such as when secret references are turned off.
func Disabled(reason string) *Resolver {
	return &Resolver{refusal: fmt.Errorf("%w: %s", ErrUnresolved, reason)}
}

// Invalid returns a Resolver that refuses every reference because the secret configuration is invalid.
// err is kept for logs (see Cause) and left out of the message.
func Invalid(err error) *Resolver {
	return &Resolver{refusal: unresolved(err, "invalid secret configuration")}
}

// HasReferences reports whether jsonSpec contains whole-string secret references.
func HasReferences(jsonSpec string) bool {
	tree, ok := decode(jsonSpec)
	return ok && len(findHandles(tree)) > 0
}

// ResolveJSON replaces references in jsonSpec, from a resource in namespace, with their values.
// Access rules are checked before any secret is fetched. Errors name handles, never values.
func (r *Resolver) ResolveJSON(namespace, jsonSpec string) (Result, error) {
	unchanged := Result{JSON: jsonSpec}
	// Invalid JSON is left for the caller to report.
	tree, ok := decode(jsonSpec)
	if !ok {
		return unchanged, nil
	}
	handles := findHandles(tree)
	if len(handles) == 0 {
		return unchanged, nil
	}
	// Sending references as literal text would overwrite working values in Datadog.
	if r.refusal != nil {
		return Result{}, r.refusal
	}
	if slices.Contains(handles, "") {
		return Result{}, fmt.Errorf("%w: empty ENC[] reference", ErrUnresolved)
	}
	var denied []string
	for _, h := range handles {
		if !r.access.allows(namespace, h) {
			denied = append(denied, h)
		}
	}
	if len(denied) > 0 {
		return Result{}, fmt.Errorf("%w: %w for namespace %q: %s", ErrUnresolved, ErrDenied, namespace, strings.Join(denied, ", "))
	}

	values, err := r.fetch(handles)
	if err != nil {
		return Result{}, err
	}
	out, err := encode(substitute(tree, values))
	if err != nil {
		return Result{}, ErrUnresolved
	}
	res := Result{JSON: out}
	for _, h := range handles {
		res.Values = append(res.Values, values[h])
	}
	return res, nil
}

// fetch resolves all handles in one backend run. Only structured failure details
// from pkg/secrets are surfaced; raw backend errors may contain secret values.
func (r *Resolver) fetch(handles []string) (map[string]string, error) {
	values, err := r.decrypt(handles)
	if err == nil {
		return values, nil
	}
	if !secrets.Retriable(err) {
		if summary := secrets.FailureSummary(err); summary != "" {
			return nil, unresolved(err, summary)
		}
	}
	return nil, unresolved(err, secrets.Diagnostic(err))
}

// decrypt resolves handles in one backend run, keyed by handle.
func (r *Resolver) decrypt(handles []string) (map[string]string, error) {
	refs := make([]string, len(handles))
	for i, h := range handles {
		refs[i] = "ENC[" + h + "]"
	}
	out, err := r.backend.Decrypt(refs)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(handles))
	failed := &secrets.HandleResolutionError{}
	for i, h := range handles {
		v, ok := out[refs[i]]
		if !ok || v == "" {
			reason := secrets.ReasonNotReturned
			if ok {
				reason = secrets.ReasonEmpty
			}
			failed.Handles = append(failed.Handles, h)
			failed.Reasons = append(failed.Reasons, reason)
			continue
		}
		values[h] = v
	}
	if len(failed.Handles) > 0 {
		return nil, failed
	}
	return values, nil
}

// decode parses a single JSON value, keeping numbers as written.
func decode(s string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return v, true
}

func encode(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// findHandles returns the sorted, unique handles in string values (not map keys).
func findHandles(v any) []string {
	var handles []string
	walk(v, func(s string) string {
		if h, ok := secrets.ParseEnc(s); ok && !slices.Contains(handles, h) {
			handles = append(handles, h)
		}
		return s
	})
	slices.Sort(handles)
	return handles
}

func substitute(v any, values map[string]string) any {
	return walk(v, func(s string) string {
		if h, ok := secrets.ParseEnc(s); ok {
			return values[h]
		}
		return s
	})
}

// walk calls fn on every string value in v, replacing it with the result.
func walk(v any, fn func(string) string) any {
	switch t := v.(type) {
	case string:
		return fn(t)
	case map[string]any:
		for k, e := range t {
			t[k] = walk(e, fn)
		}
	case []any:
		for i, e := range t {
			t[i] = walk(e, fn)
		}
	}
	return v
}
