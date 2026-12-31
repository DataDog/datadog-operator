// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

var (
	secretBackendCommand = ""
	secretBackendArgs    = []string{}
	secretBackendType    = ""
	secretBackendConfig  = map[string]any{}
)

const (
	defaultCmdOutputMaxSize = 1024 * 1024
	defaultCmdTimeout       = 30 * time.Second

	// PayloadVersion represents the version of the SB API
	PayloadVersion = "1.0"
	// sgcPayloadVersion is the API version sent when resolving via the embedded secret-generic-connector,
	// whose payload additionally carries the backend "type" and "config".
	sgcPayloadVersion = "1.1"

	// defaultSGCBinaryPath is the embedded secret-generic-connector binary shipped in the operator image.
	defaultSGCBinaryPath = "/usr/local/bin/secret-generic-connector"
)

// SetSecretBackendCommand set the secretBackendCommand var
func SetSecretBackendCommand(command string) {
	secretBackendCommand = command
}

// SetSecretBackendArgs set the secretBackendArgs var
func SetSecretBackendArgs(args []string) {
	secretBackendArgs = args
}

// SetSecretBackendType sets the secret backend type used by the embedded
// secret-generic-connector (e.g. "hashicorp.vault"). When set with an empty
// secret backend command, secrets are resolved via the embedded SGC binary.
func SetSecretBackendType(backendType string) {
	secretBackendType = backendType
}

// SetSecretBackendConfig sets the secret backend config passed to the
// secret-generic-connector in the resolution payload.
func SetSecretBackendConfig(config map[string]any) {
	secretBackendConfig = config
}

// NewSecretBackend returns a new SecretBackend instance
func NewSecretBackend() *SecretBackend {
	cmd := secretBackendCommand
	cmdArgs := secretBackendArgs
	backendType := secretBackendType
	backendConfig := secretBackendConfig

	if cmd != "" {
		// An explicit command uses the legacy secret-backend protocol.
		backendType = ""
		backendConfig = nil
	} else if backendType != "" {
		// A backend type without a command uses the embedded SGC binary.
		cmd = defaultSGCBinaryPath
		cmdArgs = nil
	}

	return &SecretBackend{
		cmd:              cmd,
		cmdArgs:          cmdArgs,
		backendType:      backendType,
		backendConfig:    backendConfig,
		cmdOutputMaxSize: defaultCmdOutputMaxSize,
		cmdTimeout:       defaultCmdTimeout,
	}
}

// Decrypt tries to decrypt a given string slice using the secret backend command
func (sb *SecretBackend) Decrypt(encrypted []string) (map[string]string, error) {
	if !sb.IsConfigured() {
		return nil, backendError(errors.New("secret backend command not configured"), false, "secret backend command not configured")
	}

	return sb.fetchSecret(encrypted)
}

// buildPayload assembles the JSON payload sent to the secret backend binary.
func (sb *SecretBackend) buildPayload(handles []string) map[string]any {
	if sb.backendType != "" {
		return map[string]any{
			"version":                sgcPayloadVersion,
			"secrets":                handles,
			"type":                   sb.backendType,
			"config":                 sb.backendConfig,
			"secret_backend_timeout": sb.cmdTimeout.Seconds(),
		}
	}
	return map[string]any{
		"version": PayloadVersion,
		"secrets": handles,
	}
}

// fetchSecret tries to get secrets by executing the secret backend command
func (sb *SecretBackend) fetchSecret(encrypted []string) (map[string]string, error) {
	handles, err := extractHandles(encrypted)
	if err != nil {
		return nil, NewDecryptorError(err, false)
	}

	jsonPayload, err := json.Marshal(sb.buildPayload(handles))
	if err != nil {
		return nil, backendError(err, false, "invalid secret backend payload")
	}

	output, err := sb.execCommand(string(jsonPayload))
	if err != nil {
		return nil, err
	}

	secrets := map[string]Secret{}
	err = json.Unmarshal(output, &secrets)
	if err != nil {
		return nil, backendError(err, true, "secret backend returned invalid JSON")
	}

	decrypted := map[string]string{}
	failed := &HandleResolutionError{}
	for i, handle := range handles {
		secretHandle, found := secrets[handle]
		var reason, detail string
		switch {
		case !found:
			reason, detail = ReasonNotReturned, fmt.Sprintf("secret handle '%s' was not decrypted by the secret_backend_command", handle)
		case secretHandle.ErrorMsg != "":
			reason, detail = ReasonBackendError, fmt.Sprintf("an error occurred while decrypting '%s': %s", handle, secretHandle.ErrorMsg)
		case secretHandle.Value == "":
			reason, detail = ReasonEmpty, fmt.Sprintf("decrypted secret for '%s' is empty", handle)
		}
		if reason != "" {
			failed.Handles = append(failed.Handles, handle)
			failed.Reasons = append(failed.Reasons, reason)
			failed.details = append(failed.details, detail)
			continue
		}
		// Key by the original input so callers can look up padded references as-is
		decrypted[encrypted[i]] = secretHandle.Value
	}
	if len(failed.Handles) > 0 {
		return nil, NewDecryptorError(failed, false)
	}

	return decrypted, nil
}

// execCommand executes the secret backend command
func (sb *SecretBackend) execCommand(inputPayload string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sb.cmdTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, sb.cmd, sb.cmdArgs...)

	cmd.Stdin = strings.NewReader(inputPayload)

	stdout := limitBuffer{
		buf: &bytes.Buffer{},
		max: sb.cmdOutputMaxSize,
	}
	stderr := limitBuffer{
		buf: &bytes.Buffer{},
		max: sb.cmdOutputMaxSize,
	}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, backendError(fmt.Errorf("error while running '%s': command timeout", sb.cmd), true, "secret backend timed out")
		}
		runErr := fmt.Errorf("error while running '%s': %w", sb.cmd, err)
		if errors.Is(err, errOutputTooLong) {
			return nil, backendError(runErr, true, "secret backend output exceeded size limit")
		}
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return nil, backendError(runErr, true, fmt.Sprintf("secret backend exited with code %d", exitErr.ExitCode()))
		}
		return nil, backendError(runErr, true, "secret backend command failed")
	}

	return stdout.buf.Bytes(), nil
}

// IsConfigured reports whether a secret backend command is configured.
func (sb *SecretBackend) IsConfigured() bool {
	return sb != nil && sb.cmd != ""
}

// GetDefaultCredentialsSecretName returns the default name for credentials secret
func GetDefaultCredentialsSecretName(dda metav1.Object) string {
	return fmt.Sprintf("%s-secret", dda.GetName())
}

// GetDefaultDCATokenSecretName returns the default name for cluster-agent secret
func GetDefaultDCATokenSecretName(dda metav1.Object) string {
	return fmt.Sprintf("%s-token", constants.GetDDAName(dda))
}

// GetAPIKeySecret returns the API key secret name and the key inside the secret
// returns <isSet>, secretName, secretKey
// Note that the default name can differ depending on where this is called
func GetAPIKeySecret(credentials *v2alpha1.DatadogCredentials, defaultName string) (bool, string, string) {
	isSet := false
	secretName := defaultName
	secretKey := v2alpha1.DefaultAPIKeyKey

	if credentials.APISecret != nil {
		isSet = true
		secretName = credentials.APISecret.SecretName
		if credentials.APISecret.KeyName != "" {
			secretKey = credentials.APISecret.KeyName
		}
	} else if credentials.APIKey != nil && *credentials.APIKey != "" {
		isSet = true
	}

	return isSet, secretName, secretKey
}

// GetAppKeySecret returns the APP key secret name and the key inside the secret
// returns <isSet>, secretName, secretKey
// Note that the default name can differ depending on where this is called
func GetAppKeySecret(credentials *v2alpha1.DatadogCredentials, defaultName string) (bool, string, string) {
	isSet := false
	secretName := defaultName
	secretKey := v2alpha1.DefaultAPPKeyKey

	if credentials.AppSecret != nil {
		isSet = true
		secretName = credentials.AppSecret.SecretName
		if credentials.AppSecret.KeyName != "" {
			secretKey = credentials.AppSecret.KeyName
		}
	} else if credentials.AppKey != nil && *credentials.AppKey != "" {
		isSet = true
	}

	return isSet, secretName, secretKey
}

// GetKeysFromCredentials returns any key data that need to be stored in a new secret
func GetKeysFromCredentials(credentials *v2alpha1.DatadogCredentials) map[string][]byte {
	data := make(map[string][]byte)
	// Create secret using DatadogAgent credentials if it exists
	if credentials.APIKey != nil && *credentials.APIKey != "" {
		data[v2alpha1.DefaultAPIKeyKey] = []byte(*credentials.APIKey)
	}
	if credentials.AppKey != nil && *credentials.AppKey != "" {
		data[v2alpha1.DefaultAPPKeyKey] = []byte(*credentials.AppKey)
	}

	return data
}

// CheckAPIKeySufficiency use to check for the API key if:
// 1. an existing secret is defined, or
// 2. the corresponding env var is defined (whether in ENC format or not)
// If either of these is true, the secret is not needed.
func CheckAPIKeySufficiency(creds *v2alpha1.DatadogCredentials, envVarName string) bool {
	return ((creds.APISecret != nil && creds.APISecret.SecretName != "") ||
		os.Getenv(envVarName) != "")
}

// CheckAppKeySufficiency use to check for the APP key if:
// 1. an existing secret is defined, or
// 2. the corresponding env var is defined (whether in ENC format or not)
// If either of these is true, the secret is not needed.
func CheckAppKeySufficiency(creds *v2alpha1.DatadogCredentials, envVarName string) bool {
	return ((creds.AppSecret != nil && creds.AppSecret.SecretName != "") ||
		os.Getenv(envVarName) != "")
}
