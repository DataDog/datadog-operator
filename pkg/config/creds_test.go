// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package config

import (
	"os"
	"testing"

	datadogapi "github.com/DataDog/datadog-api-client-go/v2/api/datadog"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	testutils_test "github.com/DataDog/datadog-operator/internal/controller/datadogagent/testutils"
	"github.com/DataDog/datadog-operator/pkg/secrets"
)

func Test_getCredentials(t *testing.T) {
	tests := []struct {
		name      string
		setupFunc func(*testing.T, *CredentialManager) *secrets.DummyDecryptor
		want      Creds
		wantErr   bool
		wantFunc  func(*testing.T, *secrets.DummyDecryptor, *CredentialManager)
	}{
		{
			name: "creds found, no SB",
			setupFunc: func(t *testing.T, _ *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "foo")
				t.Setenv("DD_APP_KEY", "bar")
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{APIKey: "foo", AppKey: "bar"},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertNotCalled(t, "Decrypt")
				cachedCreds, cached := cm.getCredsFromCache()
				assert.True(t, cached)
				assert.Equal(t, Creds{APIKey: "foo", AppKey: "bar"}, cachedCreds)
			},
		},
		{
			name: "creds found in cache",
			setupFunc: func(_ *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				cm.cacheCreds(Creds{APIKey: "foo", AppKey: "bar"})
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{APIKey: "foo", AppKey: "bar"},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertNotCalled(t, "Decrypt")
				cachedCreds, cached := cm.getCredsFromCache()
				assert.True(t, cached)
				assert.Equal(t, Creds{APIKey: "foo", AppKey: "bar"}, cachedCreds)
			},
		},
		{
			// GetAPIKeyCredentials (used by Remote Config and metadata) caches
			// API-key-only creds; GetCredentials must still require the App key.
			name: "cached API-key-only creds without DD_APP_KEY should error",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "foo")
				cm.cacheCreds(Creds{APIKey: "foo", AppKey: ""})
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{},
			wantErr: true,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertNotCalled(t, "Decrypt")
			},
		},
		{
			name: "cached API-key-only creds are completed from DD_APP_KEY",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "foo")
				t.Setenv("DD_APP_KEY", "bar")
				cm.cacheCreds(Creds{APIKey: "foo", AppKey: ""})
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{APIKey: "foo", AppKey: "bar"},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				cachedCreds, cached := cm.getCredsFromCache()
				assert.True(t, cached)
				assert.Equal(t, Creds{APIKey: "foo", AppKey: "bar"}, cachedCreds)
			},
		},
		{
			name: "creds found, both encrypted",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "ENC[ApiKey]")
				t.Setenv("DD_APP_KEY", "ENC[AppKey]")
				d := secrets.NewDummyDecryptor(0)
				d.On("Decrypt", []string{"ENC[ApiKey]", "ENC[AppKey]"}).Once()
				return d
			},
			want:    Creds{APIKey: "DEC[ENC[ApiKey]]", AppKey: "DEC[ENC[AppKey]]"},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertCalled(t, "Decrypt", []string{"ENC[ApiKey]", "ENC[AppKey]"})
				cachedCreds, cached := cm.getCredsFromCache()
				assert.True(t, cached)
				assert.Equal(t, Creds{APIKey: "DEC[ENC[ApiKey]]", AppKey: "DEC[ENC[AppKey]]"}, cachedCreds)
			},
		},
		{
			name: "creds found, padded encrypted references",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", " ENC[ApiKey]\t")
				t.Setenv("DD_APP_KEY", "\tENC[AppKey] ")
				d := secrets.NewDummyDecryptor(0)
				d.On("Decrypt", []string{" ENC[ApiKey]\t", "\tENC[AppKey] "}).Once()
				return d
			},
			want:    Creds{APIKey: "DEC[ ENC[ApiKey]\t]", AppKey: "DEC[\tENC[AppKey] ]"},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertCalled(t, "Decrypt", []string{" ENC[ApiKey]\t", "\tENC[AppKey] "})
			},
		},
		{
			name: "creds found, padded literals not trimmed",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", " foo\t")
				t.Setenv("DD_APP_KEY", "bar ")
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{APIKey: " foo\t", AppKey: "bar "},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertNotCalled(t, "Decrypt")
			},
		},
		{
			name: "creds found, api key encrypted",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "ENC[ApiKey]")
				t.Setenv("DD_APP_KEY", "bar")
				d := secrets.NewDummyDecryptor(0)
				d.On("Decrypt", []string{"ENC[ApiKey]"}).Once()
				return d
			},
			want:    Creds{APIKey: "DEC[ENC[ApiKey]]", AppKey: "bar"},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertCalled(t, "Decrypt", []string{"ENC[ApiKey]"})
				cachedCreds, cached := cm.getCredsFromCache()
				assert.True(t, cached)
				assert.Equal(t, Creds{APIKey: "DEC[ENC[ApiKey]]", AppKey: "bar"}, cachedCreds)
			},
		},
		{
			name: "creds found, app key encrypted",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "foo")
				t.Setenv("DD_APP_KEY", "ENC[AppKey]")
				d := secrets.NewDummyDecryptor(0)
				d.On("Decrypt", []string{"ENC[AppKey]"}).Once()
				return d
			},
			want:    Creds{APIKey: "foo", AppKey: "DEC[ENC[AppKey]]"},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertCalled(t, "Decrypt", []string{"ENC[AppKey]"})
				cachedCreds, cached := cm.getCredsFromCache()
				assert.True(t, cached)
				assert.Equal(t, Creds{APIKey: "foo", AppKey: "DEC[ENC[AppKey]]"}, cachedCreds)
			},
		},
		{
			name:      "creds not found",
			setupFunc: func(*testing.T, *CredentialManager) *secrets.DummyDecryptor { return secrets.NewDummyDecryptor(0) },
			want:      Creds{},
			wantErr:   true,
			wantFunc:  func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) { d.AssertNotCalled(t, "Decrypt") },
		},
		{
			name: "app key not found",
			setupFunc: func(t *testing.T, _ *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "foo")
				return secrets.NewDummyDecryptor(0)
			},
			want:     Creds{},
			wantErr:  true,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) { d.AssertNotCalled(t, "Decrypt") },
		},
		{
			name: "api key not found",
			setupFunc: func(t *testing.T, _ *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_APP_KEY", "bar")
				return secrets.NewDummyDecryptor(0)
			},
			want:     Creds{},
			wantErr:  true,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) { d.AssertNotCalled(t, "Decrypt") },
		},
		{
			name: "creds found, decrypted after 3 retries",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "ENC[ApiKey]")
				t.Setenv("DD_APP_KEY", "ENC[AppKey]")
				d := secrets.NewDummyDecryptor(3)
				d.On("Decrypt", []string{"ENC[ApiKey]", "ENC[AppKey]"}).Times(3)
				return d
			},
			want:    Creds{APIKey: "DEC[ENC[ApiKey]]", AppKey: "DEC[ENC[AppKey]]"},
			wantErr: false,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertCalled(t, "Decrypt", []string{"ENC[ApiKey]", "ENC[AppKey]"})
				d.AssertNumberOfCalls(t, "Decrypt", 3)
				cachedCreds, cached := cm.getCredsFromCache()
				assert.True(t, cached)
				assert.Equal(t, Creds{APIKey: "DEC[ENC[ApiKey]]", AppKey: "DEC[ENC[AppKey]]"}, cachedCreds)
			},
		},
		{
			name: "creds found, cannot be decrypted",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "ENC[ApiKey]")
				t.Setenv("DD_APP_KEY", "ENC[AppKey]")
				d := secrets.NewDummyDecryptor(-1)
				d.On("Decrypt", []string{"ENC[ApiKey]", "ENC[AppKey]"}).Once()
				return d
			},
			want:    Creds{},
			wantErr: true,
			wantFunc: func(t *testing.T, d *secrets.DummyDecryptor, cm *CredentialManager) {
				d.AssertCalled(t, "Decrypt", []string{"ENC[ApiKey]", "ENC[AppKey]"})
				d.AssertNumberOfCalls(t, "Decrypt", 1)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := testutils_test.TestScheme()
			client := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&v2alpha1.DatadogAgent{}).Build()
			credsManager := NewCredentialManager(client)
			decryptor := tt.setupFunc(t, credsManager)
			credsManager.secretBackend = decryptor
			got, err := credsManager.GetCredentials()
			assert.Equal(t, tt.wantErr, err != nil)
			assert.Equal(t, tt.want, got)
			tt.wantFunc(t, decryptor, credsManager)
		})
	}
}

func Test_refresh(t *testing.T) {
	tests := []struct {
		name      string
		setupFunc func(*testing.T, *CredentialManager) *secrets.DummyDecryptor
		wantErr   bool
		wantCreds Creds
	}{
		{
			name: "no refresh when creds unchanged",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				// Set same creds in cache and env
				t.Setenv("DD_API_KEY", "same-api")
				t.Setenv("DD_APP_KEY", "same-app")
				cm.cacheCreds(Creds{APIKey: "same-api", AppKey: "same-app"})
				return secrets.NewDummyDecryptor(0)
			},
			wantErr:   false,
			wantCreds: Creds{APIKey: "same-api", AppKey: "same-app"},
		},
		{
			name: "refresh updates cache on cred change",
			setupFunc: func(t *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				// Set different creds in cache vs env
				t.Setenv("DD_API_KEY", "new-api")
				t.Setenv("DD_APP_KEY", "new-app")
				cm.cacheCreds(Creds{APIKey: "old-api", AppKey: "old-app"})
				return secrets.NewDummyDecryptor(0)
			},
			wantErr:   false,
			wantCreds: Creds{APIKey: "new-api", AppKey: "new-app"},
		},
		{
			name: "refresh returns error on GetCredentials failure",
			setupFunc: func(_ *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				// No env vars set - will cause GetCredentials to fail
				cm.cacheCreds(Creds{APIKey: "old-api", AppKey: "old-app"})
				return secrets.NewDummyDecryptor(0)
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := testutils_test.TestScheme()
			client := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&v2alpha1.DatadogAgent{}).Build()
			cm := NewCredentialManager(client)
			decryptor := tt.setupFunc(t, cm)
			cm.secretBackend = decryptor

			err := cm.Refresh(logr.Logger{})

			assert.Equal(t, tt.wantErr, err != nil)
			if !tt.wantErr {
				cachedCreds, cached := cm.getCredsFromCache()
				assert.True(t, cached)
				assert.Equal(t, tt.wantCreds, cachedCreds)
			}
		})
	}
}

func Test_getAPIKeyCredentials(t *testing.T) {
	tests := []struct {
		name      string
		setupFunc func(*testing.T, *CredentialManager) *secrets.DummyDecryptor
		want      Creds
		wantErr   bool
	}{
		{
			name: "cache hit with API key only (app key empty)",
			setupFunc: func(_ *testing.T, cm *CredentialManager) *secrets.DummyDecryptor {
				cm.cacheCreds(Creds{APIKey: "cached-api", AppKey: ""})
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{APIKey: "cached-api", AppKey: ""},
			wantErr: false,
		},
		{
			name: "API key only (app key optional for metadata)",
			setupFunc: func(t *testing.T, _ *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "test-api-key")
				// DD_APP_KEY intentionally not set
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{APIKey: "test-api-key", AppKey: ""},
			wantErr: false,
		},
		{
			name: "both API key and app key set",
			setupFunc: func(t *testing.T, _ *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_API_KEY", "test-api-key")
				t.Setenv("DD_APP_KEY", "test-app-key")
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{APIKey: "test-api-key", AppKey: "test-app-key"},
			wantErr: false,
		},
		{
			name: "missing API key should error",
			setupFunc: func(t *testing.T, _ *CredentialManager) *secrets.DummyDecryptor {
				t.Setenv("DD_APP_KEY", "test-app-key")
				// DD_API_KEY intentionally not set
				return secrets.NewDummyDecryptor(0)
			},
			want:    Creds{},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := testutils_test.TestScheme()
			client := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&v2alpha1.DatadogAgent{}).Build()
			credsManager := NewCredentialManager(client)
			decryptor := tt.setupFunc(t, credsManager)
			credsManager.secretBackend = decryptor
			got, err := credsManager.GetAPIKeyCredentials()
			assert.Equal(t, tt.wantErr, err != nil)
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_getCredentialsFromConfigMap(t *testing.T) {
	tests := []struct {
		name      string
		setupFunc func(*testing.T) *CredentialManager
		want      Creds
		wantErr   bool
	}{
		{
			name: "all fields present",
			setupFunc: func(t *testing.T) *CredentialManager {
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				pod := &corev1.Pod{}
				pod.Name = "test-operator-pod"
				pod.Namespace = "test-namespace"
				pod.Labels = map[string]string{
					"app.kubernetes.io/instance": "my-release",
				}

				configMap := &corev1.ConfigMap{}
				configMap.Name = "my-release-endpoint-config"
				configMap.Namespace = "test-namespace"
				configMap.Data = map[string]string{
					"api-key-secret-name": "api-key-secret",
					"app-key-secret-name": "app-key-secret",
					"dd-site":             "datadoghq.eu",
					"dd-url":              "https://api.datadoghq.eu",
				}

				apiKeySecret := &corev1.Secret{}
				apiKeySecret.Name = "api-key-secret"
				apiKeySecret.Namespace = "test-namespace"
				apiKeySecret.Data = map[string][]byte{
					"api-key": []byte("test-api-key"),
				}

				appKeySecret := &corev1.Secret{}
				appKeySecret.Name = "app-key-secret"
				appKeySecret.Namespace = "test-namespace"
				appKeySecret.Data = map[string][]byte{
					"app-key": []byte("test-app-key"),
				}

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).WithObjects(pod, configMap, apiKeySecret, appKeySecret).Build()
				return NewCredentialManager(client)
			},
			want: Creds{
				APIKey: "test-api-key",
				AppKey: "test-app-key",
				Site:   new("datadoghq.eu"),
				URL:    new("https://api.datadoghq.eu"),
			},
			wantErr: false,
		},
		{
			name: "only required fields (api-key-secret-name)",
			setupFunc: func(t *testing.T) *CredentialManager {
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				pod := &corev1.Pod{}
				pod.Name = "test-operator-pod"
				pod.Namespace = "test-namespace"
				pod.Labels = map[string]string{
					"app.kubernetes.io/instance": "my-release",
				}

				configMap := &corev1.ConfigMap{}
				configMap.Name = "my-release-endpoint-config"
				configMap.Namespace = "test-namespace"
				configMap.Data = map[string]string{
					"api-key-secret-name": "api-key-secret",
				}

				apiKeySecret := &corev1.Secret{}
				apiKeySecret.Name = "api-key-secret"
				apiKeySecret.Namespace = "test-namespace"
				apiKeySecret.Data = map[string][]byte{
					"api-key": []byte("test-api-key"),
				}

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).WithObjects(pod, configMap, apiKeySecret).Build()
				return NewCredentialManager(client)
			},
			want: Creds{
				APIKey: "test-api-key",
				AppKey: "",
			},
			wantErr: false,
		},
		{
			name: "missing POD_NAMESPACE should error",
			setupFunc: func(t *testing.T) *CredentialManager {
				t.Setenv("POD_NAME", "test-operator-pod")
				// POD_NAMESPACE not set

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).Build()
				return NewCredentialManager(client)
			},
			want:    Creds{},
			wantErr: true,
		},
		{
			name: "missing api-key-secret-name in ConfigMap",
			setupFunc: func(t *testing.T) *CredentialManager {
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				pod := &corev1.Pod{}
				pod.Name = "test-operator-pod"
				pod.Namespace = "test-namespace"
				pod.Labels = map[string]string{
					"app.kubernetes.io/instance": "my-release",
				}

				configMap := &corev1.ConfigMap{}
				configMap.Name = "my-release-endpoint-config"
				configMap.Namespace = "test-namespace"
				configMap.Data = map[string]string{
					"dd-site": "datadoghq.com",
				}

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).WithObjects(pod, configMap).Build()
				return NewCredentialManager(client)
			},
			want:    Creds{},
			wantErr: true,
		},
		{
			name: "API key secret not found",
			setupFunc: func(t *testing.T) *CredentialManager {
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				pod := &corev1.Pod{}
				pod.Name = "test-operator-pod"
				pod.Namespace = "test-namespace"
				pod.Labels = map[string]string{
					"app.kubernetes.io/instance": "my-release",
				}

				configMap := &corev1.ConfigMap{}
				configMap.Name = "my-release-endpoint-config"
				configMap.Namespace = "test-namespace"
				configMap.Data = map[string]string{
					"api-key-secret-name": "nonexistent-secret",
				}

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).WithObjects(pod, configMap).Build()
				return NewCredentialManager(client)
			},
			want:    Creds{},
			wantErr: true,
		},
		{
			name: "empty API key in secret",
			setupFunc: func(t *testing.T) *CredentialManager {
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				pod := &corev1.Pod{}
				pod.Name = "test-operator-pod"
				pod.Namespace = "test-namespace"
				pod.Labels = map[string]string{
					"app.kubernetes.io/instance": "my-release",
				}

				configMap := &corev1.ConfigMap{}
				configMap.Name = "my-release-endpoint-config"
				configMap.Namespace = "test-namespace"
				configMap.Data = map[string]string{
					"api-key-secret-name": "api-key-secret",
				}

				apiKeySecret := &corev1.Secret{}
				apiKeySecret.Name = "api-key-secret"
				apiKeySecret.Namespace = "test-namespace"
				apiKeySecret.Data = map[string][]byte{
					"api-key": []byte(""),
				}

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).WithObjects(pod, configMap, apiKeySecret).Build()
				return NewCredentialManager(client)
			},
			want:    Creds{},
			wantErr: true,
		},
		{
			name: "app key secret missing (should not error)",
			setupFunc: func(t *testing.T) *CredentialManager {
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				pod := &corev1.Pod{}
				pod.Name = "test-operator-pod"
				pod.Namespace = "test-namespace"
				pod.Labels = map[string]string{
					"app.kubernetes.io/instance": "my-release",
				}

				configMap := &corev1.ConfigMap{}
				configMap.Name = "my-release-endpoint-config"
				configMap.Namespace = "test-namespace"
				configMap.Data = map[string]string{
					"api-key-secret-name": "api-key-secret",
					"app-key-secret-name": "nonexistent-app-secret",
				}

				apiKeySecret := &corev1.Secret{}
				apiKeySecret.Name = "api-key-secret"
				apiKeySecret.Namespace = "test-namespace"
				apiKeySecret.Data = map[string][]byte{
					"api-key": []byte("test-api-key"),
				}

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).WithObjects(pod, configMap, apiKeySecret).Build()
				return NewCredentialManager(client)
			},
			want: Creds{
				APIKey: "test-api-key",
				AppKey: "",
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm := tt.setupFunc(t)
			got, err := cm.getCredentialsFromConfigMap()
			assert.Equal(t, tt.wantErr, err != nil)
			if !tt.wantErr {
				assert.Equal(t, tt.want.APIKey, got.APIKey)
				assert.Equal(t, tt.want.AppKey, got.AppKey)
				if tt.want.Site != nil {
					assert.NotNil(t, got.Site)
					assert.Equal(t, *tt.want.Site, *got.Site)
				} else {
					assert.Nil(t, got.Site)
				}
				if tt.want.URL != nil {
					assert.NotNil(t, got.URL)
					assert.Equal(t, *tt.want.URL, *got.URL)
				} else {
					assert.Nil(t, got.URL)
				}
			}
		})
	}
}

func Test_parseAPIURL(t *testing.T) {
	tests := []struct {
		name         string
		envVars      map[string]string
		wantNil      bool
		wantHost     string
		wantProtocol string
		wantErr      bool
	}{
		{
			name:    "no env vars set returns nil",
			envVars: map[string]string{},
			wantNil: true,
			wantErr: false,
		},
		{
			name:         "DD_DD_URL set",
			envVars:      map[string]string{"DD_DD_URL": "https://api.example.com"},
			wantHost:     "api.example.com",
			wantProtocol: "https",
		},
		{
			name: "DD_DD_URL takes precedence over DD_URL and DD_SITE",
			envVars: map[string]string{
				"DD_DD_URL": "https://ddurl.example.com",
				"DD_URL":    "https://url.example.com",
				"DD_SITE":   "datadoghq.eu",
			},
			wantHost:     "ddurl.example.com",
			wantProtocol: "https",
		},
		{
			name: "DD_URL used when DD_DD_URL is empty",
			envVars: map[string]string{
				"DD_URL":  "http://url.example.com",
				"DD_SITE": "datadoghq.eu",
			},
			wantHost:     "url.example.com",
			wantProtocol: "http",
		},
		{
			name:         "DD_SITE used when DD_DD_URL and DD_URL are empty",
			envVars:      map[string]string{"DD_SITE": "datadoghq.eu"},
			wantHost:     "api.datadoghq.eu",
			wantProtocol: "https",
		},
		{
			name:         "DD_SITE trims whitespace",
			envVars:      map[string]string{"DD_SITE": "  datadoghq.com  "},
			wantHost:     "api.datadoghq.com",
			wantProtocol: "https",
		},
		{
			name:    "invalid URL returns error",
			envVars: map[string]string{"DD_DD_URL": "://bad-url"},
			wantErr: true,
		},
		{
			name:    "URL with missing scheme returns error",
			envVars: map[string]string{"DD_DD_URL": "api.example.com"},
			wantErr: true,
		},
		{
			name:    "URL with missing host returns error",
			envVars: map[string]string{"DD_DD_URL": "https://"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Clear env first
			os.Unsetenv("DD_DD_URL")
			os.Unsetenv("DD_URL")
			os.Unsetenv("DD_SITE")
			for k, v := range tt.envVars {
				t.Setenv(k, v)
			}

			cm := &CredentialManager{}
			err := cm.parseAPIURL()
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, cm.apiURL)
				return
			}
			require.NoError(t, err)
			if tt.wantNil {
				assert.Nil(t, cm.apiURL)
				return
			}
			assert.NotNil(t, cm.apiURL)
			assert.Equal(t, tt.wantHost, cm.apiURL.Host)
			assert.Equal(t, tt.wantProtocol, cm.apiURL.Protocol)
		})
	}
}

func Test_GetAuth(t *testing.T) {
	t.Run("returns error when credentials missing", func(t *testing.T) {
		os.Unsetenv("DD_API_KEY")
		os.Unsetenv("DD_APP_KEY")
		s := testutils_test.TestScheme()
		client := fake.NewClientBuilder().WithScheme(s).Build()
		cm := NewCredentialManager(client)
		auth, err := cm.GetAuth()
		require.Error(t, err)
		assert.Nil(t, auth)
	})

	t.Run("auth context contains API and APP keys, no server overrides when no URL set", func(t *testing.T) {
		t.Setenv("DD_API_KEY", "my-api-key")
		t.Setenv("DD_APP_KEY", "my-app-key")
		os.Unsetenv("DD_DD_URL")
		os.Unsetenv("DD_URL")
		os.Unsetenv("DD_SITE")

		s := testutils_test.TestScheme()
		client := fake.NewClientBuilder().WithScheme(s).Build()
		cm := NewCredentialManager(client)
		auth, err := cm.GetAuth()
		require.NoError(t, err)
		assert.NotNil(t, auth)

		keys, ok := auth.Value(datadogapi.ContextAPIKeys).(map[string]datadogapi.APIKey)
		assert.True(t, ok)
		assert.Equal(t, "my-api-key", keys["apiKeyAuth"].Key)
		assert.Equal(t, "my-app-key", keys["appKeyAuth"].Key)

		// No server overrides
		assert.Nil(t, auth.Value(datadogapi.ContextServerIndex))
		assert.Nil(t, auth.Value(datadogapi.ContextServerVariables))
	})

	t.Run("auth context sets server variables when DD_SITE is configured", func(t *testing.T) {
		t.Setenv("DD_API_KEY", "my-api-key")
		t.Setenv("DD_APP_KEY", "my-app-key")
		t.Setenv("DD_SITE", "datadoghq.eu")

		s := testutils_test.TestScheme()
		client := fake.NewClientBuilder().WithScheme(s).Build()
		cm := NewCredentialManager(client)
		auth, err := cm.GetAuth()
		require.NoError(t, err)

		idx, ok := auth.Value(datadogapi.ContextServerIndex).(int)
		assert.True(t, ok)
		assert.Equal(t, 1, idx)

		vars, ok := auth.Value(datadogapi.ContextServerVariables).(map[string]string)
		assert.True(t, ok)
		assert.Equal(t, "api.datadoghq.eu", vars["name"])
		assert.Equal(t, "https", vars["protocol"])
	})

	t.Run("apiURL is parsed only once (sync.Once) — subsequent env changes ignored", func(t *testing.T) {
		t.Setenv("DD_API_KEY", "my-api-key")
		t.Setenv("DD_APP_KEY", "my-app-key")
		t.Setenv("DD_SITE", "datadoghq.eu")

		s := testutils_test.TestScheme()
		client := fake.NewClientBuilder().WithScheme(s).Build()
		cm := NewCredentialManager(client)

		_, err := cm.GetAuth()
		require.NoError(t, err)

		// Change env after first call; should be ignored due to sync.Once
		t.Setenv("DD_SITE", "datadoghq.com")
		// Reset cache so GetCredentials re-runs but apiURL parse is cached.
		cm.cacheCreds(Creds{})

		auth, err := cm.GetAuth()
		require.NoError(t, err)
		vars, ok := auth.Value(datadogapi.ContextServerVariables).(map[string]string)
		assert.True(t, ok)
		assert.Equal(t, "api.datadoghq.eu", vars["name"], "apiURL should be cached from first parse")
	})

	t.Run("invalid API URL is logged and ignored, no server overrides applied", func(t *testing.T) {
		t.Setenv("DD_API_KEY", "my-api-key")
		t.Setenv("DD_APP_KEY", "my-app-key")
		t.Setenv("DD_DD_URL", "://invalid")

		s := testutils_test.TestScheme()
		client := fake.NewClientBuilder().WithScheme(s).Build()
		cm := NewCredentialManager(client)
		auth, err := cm.GetAuth()
		require.NoError(t, err)
		assert.Nil(t, auth.Value(datadogapi.ContextServerIndex))
		assert.Nil(t, auth.Value(datadogapi.ContextServerVariables))
	})
}

// Test_RefreshThenGetAuth verifies the end-to-end credential refresh flow:
// GetAuth returns initial credentials, then after credentials change and
// refresh() runs, subsequent GetAuth calls return the new credentials.
func Test_RefreshThenGetAuth(t *testing.T) {
	t.Setenv("DD_API_KEY", "initial-api")
	t.Setenv("DD_APP_KEY", "initial-app")

	s := testutils_test.TestScheme()
	client := fake.NewClientBuilder().WithScheme(s).Build()
	cm := NewCredentialManager(client)

	// First GetAuth should return the initial keys
	auth, err := cm.GetAuth()
	require.NoError(t, err)
	keys := auth.Value(datadogapi.ContextAPIKeys).(map[string]datadogapi.APIKey)
	assert.Equal(t, "initial-api", keys["apiKeyAuth"].Key)
	assert.Equal(t, "initial-app", keys["appKeyAuth"].Key)

	// Simulate credential rotation: env vars change
	t.Setenv("DD_API_KEY", "rotated-api")
	t.Setenv("DD_APP_KEY", "rotated-app")

	// GetAuth still returns old cached credentials (cache hasn't been refreshed)
	auth, err = cm.GetAuth()
	require.NoError(t, err)
	keys = auth.Value(datadogapi.ContextAPIKeys).(map[string]datadogapi.APIKey)
	assert.Equal(t, "initial-api", keys["apiKeyAuth"].Key, "should still return cached credentials before refresh")

	// Run refresh — this should swap credentials atomically
	err = cm.Refresh(logr.Logger{})
	require.NoError(t, err)

	// Now GetAuth should return the rotated keys
	auth, err = cm.GetAuth()
	require.NoError(t, err)
	keys = auth.Value(datadogapi.ContextAPIKeys).(map[string]datadogapi.APIKey)
	assert.Equal(t, "rotated-api", keys["apiKeyAuth"].Key)
	assert.Equal(t, "rotated-app", keys["appKeyAuth"].Key)
}

// Test_RefreshPreservesCredsOnFailure verifies that when refresh() fails
// (e.g. env vars removed), the old cached credentials are preserved and
// GetAuth continues to return them.
func Test_RefreshPreservesCredsOnFailure(t *testing.T) {
	t.Setenv("DD_API_KEY", "good-api")
	t.Setenv("DD_APP_KEY", "good-app")

	s := testutils_test.TestScheme()
	client := fake.NewClientBuilder().WithScheme(s).Build()
	cm := NewCredentialManager(client)

	// Prime the cache via GetAuth
	auth, err := cm.GetAuth()
	require.NoError(t, err)
	keys := auth.Value(datadogapi.ContextAPIKeys).(map[string]datadogapi.APIKey)
	assert.Equal(t, "good-api", keys["apiKeyAuth"].Key)

	// Simulate failure: unset env vars so fetchCredentials returns an error
	os.Unsetenv("DD_API_KEY")
	os.Unsetenv("DD_APP_KEY")

	// Refresh should fail
	err = cm.Refresh(logr.Logger{})
	require.Error(t, err)

	// GetAuth should still return the old cached credentials
	auth, err = cm.GetAuth()
	require.NoError(t, err)
	keys = auth.Value(datadogapi.ContextAPIKeys).(map[string]datadogapi.APIKey)
	assert.Equal(t, "good-api", keys["apiKeyAuth"].Key)
	assert.Equal(t, "good-app", keys["appKeyAuth"].Key)
}

func Test_GetCredsWithDDAFallback_withConfigMapTier(t *testing.T) {
	tests := []struct {
		name      string
		setupFunc func(*testing.T) (*CredentialManager, func() (*v2alpha1.DatadogAgent, error))
		want      Creds
		wantErr   bool
	}{
		{
			name: "Tier 1: env vars take priority",
			setupFunc: func(t *testing.T) (*CredentialManager, func() (*v2alpha1.DatadogAgent, error)) {
				t.Setenv("DD_API_KEY", "env-api-key")
				t.Setenv("DD_APP_KEY", "env-app-key")
				t.Setenv("DD_SITE", "datadoghq.com")

				// Setup ConfigMap (should be ignored)
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				pod := &corev1.Pod{}
				pod.Name = "test-operator-pod"
				pod.Namespace = "test-namespace"
				pod.Labels = map[string]string{
					"app.kubernetes.io/instance": "my-release",
				}

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).WithObjects(pod).Build()
				cm := NewCredentialManager(client)

				getDDA := func() (*v2alpha1.DatadogAgent, error) {
					return nil, nil
				}

				return cm, getDDA
			},
			want: Creds{
				APIKey: "env-api-key",
				AppKey: "env-app-key",
				Site:   new("datadoghq.com"),
			},
			wantErr: false,
		},
		{
			name: "Tier 2: ConfigMap fallback when env vars missing",
			setupFunc: func(t *testing.T) (*CredentialManager, func() (*v2alpha1.DatadogAgent, error)) {
				// No env vars set
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				pod := &corev1.Pod{}
				pod.Name = "test-operator-pod"
				pod.Namespace = "test-namespace"
				pod.Labels = map[string]string{
					"app.kubernetes.io/instance": "my-release",
				}

				configMap := &corev1.ConfigMap{}
				configMap.Name = "my-release-endpoint-config"
				configMap.Namespace = "test-namespace"
				configMap.Data = map[string]string{
					"api-key-secret-name": "api-key-secret",
					"dd-site":             "datadoghq.eu",
				}

				apiKeySecret := &corev1.Secret{}
				apiKeySecret.Name = "api-key-secret"
				apiKeySecret.Namespace = "test-namespace"
				apiKeySecret.Data = map[string][]byte{
					"api-key": []byte("configmap-api-key"),
				}

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).WithObjects(pod, configMap, apiKeySecret).Build()
				cm := NewCredentialManager(client)

				getDDA := func() (*v2alpha1.DatadogAgent, error) {
					return nil, nil
				}

				return cm, getDDA
			},
			want: Creds{
				APIKey: "configmap-api-key",
				Site:   new("datadoghq.eu"),
			},
			wantErr: false,
		},
		{
			name: "Tier 3: DatadogAgent fallback when ConfigMap missing",
			setupFunc: func(t *testing.T) (*CredentialManager, func() (*v2alpha1.DatadogAgent, error)) {
				// No env vars, no ConfigMap setup
				t.Setenv("POD_NAME", "test-operator-pod")
				t.Setenv("POD_NAMESPACE", "test-namespace")

				s := testutils_test.TestScheme()
				client := fake.NewClientBuilder().WithScheme(s).Build()
				cm := NewCredentialManager(client)

				getDDA := func() (*v2alpha1.DatadogAgent, error) {
					dda := &v2alpha1.DatadogAgent{}
					dda.Namespace = "test-namespace"
					dda.Spec.Global = &v2alpha1.GlobalConfig{}
					dda.Spec.Global.Credentials = &v2alpha1.DatadogCredentials{}
					apiKey := "dda-api-key"
					dda.Spec.Global.Credentials.APIKey = &apiKey
					site := "datadoghq.com"
					dda.Spec.Global.Site = &site
					return dda, nil
				}

				return cm, getDDA
			},
			want: Creds{
				APIKey: "dda-api-key",
				Site:   new("datadoghq.com"),
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm, getDDA := tt.setupFunc(t)
			got, err := cm.GetCredsWithDDAFallback(getDDA)
			assert.Equal(t, tt.wantErr, err != nil)
			if !tt.wantErr {
				assert.Equal(t, tt.want.APIKey, got.APIKey)
				assert.Equal(t, tt.want.AppKey, got.AppKey)
				if tt.want.Site != nil {
					assert.NotNil(t, got.Site)
					assert.Equal(t, *tt.want.Site, *got.Site)
				} else {
					assert.Nil(t, got.Site)
				}
				if tt.want.URL != nil {
					assert.NotNil(t, got.URL)
					assert.Equal(t, *tt.want.URL, *got.URL)
				} else {
					assert.Nil(t, got.URL)
				}
			}
		})
	}
}
