// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package secrets

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/stretchr/testify/mock"
)

// DecryptorError describes the error returned by a Decryptor
type DecryptorError struct {
	err        error
	retriable  bool
	diagnostic string
}

// Error implements the Error interface. It may include backend output;
// use Diagnostic and FailureSummary for text shown outside operator logs.
func (e *DecryptorError) Error() string {
	return e.Unwrap().Error()
}

// Unwrap implements the Error interface
func (e *DecryptorError) Unwrap() error {
	return e.err
}

// IsRetriable returns wether the error is retriable
func (e *DecryptorError) IsRetriable() bool {
	return e.retriable
}

// NewDecryptorError returns a new DecryptorError
func NewDecryptorError(err error, retriable bool) *DecryptorError {
	return &DecryptorError{
		err:       err,
		retriable: retriable,
	}
}

// Diagnostic returns only value-free diagnostics assigned by the secret backend.
// Unknown errors are deliberately reduced to a generic message.
func Diagnostic(err error) string {
	if e, ok := errors.AsType[*DecryptorError](err); ok && e.diagnostic != "" {
		return e.diagnostic
	}
	return "secret backend failed"
}

// Value-free reasons a requested handle failed, derived from the response shape, not its text.
const (
	ReasonNotReturned  = "not returned"
	ReasonBackendError = "backend reported an error"
	ReasonEmpty        = "empty value"
)

// HandleResolutionError identifies requested handles with missing, empty, or rejected values.
// Handles must come from the request, never from backend error text or response keys.
type HandleResolutionError struct {
	Handles []string
	// Reasons[i] is one of the Reason constants for Handles[i].
	Reasons []string
	// details holds per-handle messages for Error; they may include backend text.
	details []string
}

func (e *HandleResolutionError) Error() string {
	if len(e.details) > 0 {
		return strings.Join(e.details, "; ")
	}
	return "secret handles could not be resolved: " + e.summary()
}

// summary lists each handle with its reason, e.g. "a (not returned), b (empty value)".
func (e *HandleResolutionError) summary() string {
	parts := make([]string, len(e.Handles))
	for i, h := range e.Handles {
		parts[i] = h
		if i < len(e.Reasons) && e.Reasons[i] != "" {
			parts[i] += " (" + e.Reasons[i] + ")"
		}
	}
	return strings.Join(parts, ", ")
}

// FailureSummary lists the failed handles with their value-free reasons, or "" if none.
func FailureSummary(err error) string {
	if e, ok := errors.AsType[*HandleResolutionError](err); ok {
		return e.summary()
	}
	return ""
}

func backendError(err error, retriable bool, diagnostic string) *DecryptorError {
	e := NewDecryptorError(err, retriable)
	e.diagnostic = diagnostic
	return e
}

// Retriable can be used to evaluate whether an error should be retried
func Retriable(err error) bool {
	if decryptorErr, ok := errors.AsType[*DecryptorError](err); ok {
		return decryptorErr.IsRetriable()
	}

	return false
}

// Decryptor is used to decrypt encrypted secrets
// Decryptor is implemented by SecretBackend
type Decryptor interface {
	Decrypt([]string) (map[string]string, error)
}

// SecretBackend retrieves secrets from secret backend binary
// SecretBackend implements the Decryptor interface
type SecretBackend struct {
	cmd              string
	cmdArgs          []string
	backendType      string
	backendConfig    map[string]any
	cmdOutputMaxSize int
	cmdTimeout       time.Duration
}

// Secret defines the structure for secrets in JSON output
type Secret struct {
	Value    string `json:"value,omitempty"`
	ErrorMsg string `json:"error,omitempty"`
}

// NewDummyDecryptor returns a dummy decryptor for tests
// maxRetries is the number of retries before returning a nil error
// If maxRetries < 0 Decrypt directly returns a permanent error
// If maxRetries == 0 Decrypt directly returns a nil error
// If maxRetries > 0 Decrypt returns a retriable error until it's called maxRetries-times then returns a nil error
func NewDummyDecryptor(maxRetries int) *DummyDecryptor {
	return &DummyDecryptor{
		maxRetries: maxRetries,
	}
}

// DummyDecryptor can be used in other packages to mock the secret backend
type DummyDecryptor struct {
	mock.Mock
	maxRetries int
	retryCount int
}

// Decrypt is used for testing
func (d *DummyDecryptor) Decrypt(secrets []string) (map[string]string, error) {
	d.Called(secrets)
	if d.maxRetries < 0 {
		return nil, NewDecryptorError(errors.New("permanent error"), false)
	}

	d.retryCount++
	if d.retryCount < d.maxRetries {
		return nil, NewDecryptorError(errors.New("retriable error"), true)
	}

	res := map[string]string{}
	for _, secret := range secrets {
		res[secret] = fmt.Sprintf("DEC[%s]", secret)
	}

	return res, nil
}
