// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package config

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	datadogapi "github.com/DataDog/datadog-api-client-go/v2/api/datadog"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/secrets"
)

func TestDelegatedAuthSettingsFromEnv(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    *DelegatedAuthSettings
		wantErr string
	}{
		{
			name: "not configured",
			env:  map[string]string{},
			want: nil,
		},
		{
			name: "org uuid only defaults to aws",
			env:  map[string]string{constants.DDDelegatedAuthOrgUUID: "org-1"},
			want: &DelegatedAuthSettings{Provider: "aws", OrgUUID: "org-1"},
		},
		{
			name: "explicit provider and region",
			env: map[string]string{
				constants.DDDelegatedAuthOrgUUID:   " org-1 ",
				constants.DDDelegatedAuthProvider:  "AWS",
				constants.DDDelegatedAuthAWSRegion: "eu-west-1",
			},
			want: &DelegatedAuthSettings{Provider: "aws", OrgUUID: "org-1", Region: "eu-west-1"},
		},
		{
			name: "provider without org uuid is ignored",
			env:  map[string]string{constants.DDDelegatedAuthProvider: "aws"},
			want: nil,
		},
		{
			name: "aws ignores the oidc token file",
			env: map[string]string{
				constants.DDDelegatedAuthOrgUUID:       "org-1",
				constants.DDDelegatedAuthOIDCTokenFile: "/var/run/secrets/datadog/token",
			},
			want: &DelegatedAuthSettings{Provider: "aws", OrgUUID: "org-1"},
		},
		{
			name: "oidc with token file",
			env: map[string]string{
				constants.DDDelegatedAuthOrgUUID:       "org-1",
				constants.DDDelegatedAuthProvider:      " OIDC ",
				constants.DDDelegatedAuthOIDCTokenFile: " /var/run/secrets/datadog/token ",
				constants.DDDelegatedAuthAWSRegion:     "eu-west-1",
			},
			want: &DelegatedAuthSettings{Provider: "oidc", OrgUUID: "org-1", OIDCTokenFile: "/var/run/secrets/datadog/token"},
		},
		{
			name: "oidc without token file",
			env: map[string]string{
				constants.DDDelegatedAuthOrgUUID:  "org-1",
				constants.DDDelegatedAuthProvider: "oidc",
			},
			wantErr: `DD_DELEGATED_AUTH_OIDC_TOKEN_FILE is required when DD_DELEGATED_AUTH_PROVIDER is "oidc"`,
		},
		{
			name: "unsupported provider",
			env: map[string]string{
				constants.DDDelegatedAuthOrgUUID:  "org-1",
				constants.DDDelegatedAuthProvider: "gcp",
			},
			wantErr: `unsupported DD_DELEGATED_AUTH_PROVIDER "gcp", supported values: "aws", "oidc"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{constants.DDDelegatedAuthOrgUUID, constants.DDDelegatedAuthProvider, constants.DDDelegatedAuthAWSRegion, constants.DDDelegatedAuthOIDCTokenFile} {
				t.Setenv(k, tt.env[k])
			}
			got, err := DelegatedAuthSettingsFromEnv()
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// fakeTokenProvider returns tokens with a configurable lifetime and counts calls.
type fakeTokenProvider struct {
	calls    atomic.Int32
	lifetime time.Duration
	now      func() time.Time
	err      error
}

func (f *fakeTokenProvider) Authenticate(_ context.Context, config *datadogapi.DelegatedTokenConfig) (*datadogapi.DelegatedTokenCredentials, error) {
	n := f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	return &datadogapi.DelegatedTokenCredentials{
		OrgUUID:        config.OrgUUID,
		DelegatedToken: fmt.Sprintf("token-%d", n),
		Expiration:     f.now().Add(f.lifetime),
	}, nil
}

func newFakeTokenSource(provider *fakeTokenProvider, now func() time.Time) *delegatedTokenSource {
	return &delegatedTokenSource{
		config: &datadogapi.DelegatedTokenConfig{OrgUUID: "org-1", Provider: "aws", ProviderAuth: provider},
		now:    now,
	}
}

func TestDelegatedTokenSource_CachesAndRefreshes(t *testing.T) {
	current := time.Unix(1_700_000_000, 0)
	now := func() time.Time { return current }
	provider := &fakeTokenProvider{lifetime: 15 * time.Minute, now: now}
	source := newFakeTokenSource(provider, now)

	tok, err := source.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-1", tok.DelegatedToken)

	// Still valid: served from cache.
	current = current.Add(10 * time.Minute)
	tok, err = source.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-1", tok.DelegatedToken)
	assert.EqualValues(t, 1, provider.calls.Load())

	// Within the refresh margin: renewed.
	current = current.Add(4 * time.Minute)
	tok, err = source.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-2", tok.DelegatedToken)
	assert.EqualValues(t, 2, provider.calls.Load())

	// Callers get a copy, so mutating it doesn't affect the cache.
	tok.DelegatedToken = ""
	tok, err = source.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-2", tok.DelegatedToken)
}

func TestDelegatedTokenSource_Error(t *testing.T) {
	provider := &fakeTokenProvider{err: errors.New("boom"), now: time.Now}
	source := newFakeTokenSource(provider, time.Now)
	_, err := source.Token(context.Background())
	require.Error(t, err)
}

func TestDelegatedTokenSource_RenewalFailureKeepsValidToken(t *testing.T) {
	current := time.Unix(1_700_000_000, 0)
	now := func() time.Time { return current }
	provider := &fakeTokenProvider{lifetime: 15 * time.Minute, now: now}
	source := newFakeTokenSource(provider, now)

	tok, err := source.Token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "token-1", tok.DelegatedToken)

	// Within the refresh margin, renewal fails: the still valid token is returned.
	provider.err = errors.New("datadog unreachable")
	current = current.Add(14 * time.Minute)
	tok, err = source.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-1", tok.DelegatedToken)
	assert.EqualValues(t, 2, provider.calls.Load())

	// Once the token has expired, the renewal error is returned.
	current = current.Add(time.Minute)
	_, err = source.Token(context.Background())
	require.ErrorContains(t, err, "datadog unreachable")

	// Renewal recovers once the provider does.
	provider.err = nil
	tok, err = source.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-4", tok.DelegatedToken)
}

func TestDelegatedTokenSource_Invalidate(t *testing.T) {
	provider := &fakeTokenProvider{lifetime: 15 * time.Minute, now: time.Now}
	source := newFakeTokenSource(provider, time.Now)

	tok, err := source.Token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "token-1", tok.DelegatedToken)

	// A rejected token is dropped and the next call fetches a new one.
	source.Invalidate("token-1")
	tok, err = source.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-2", tok.DelegatedToken)

	// A late rejection of an already replaced token keeps the current one.
	source.Invalidate("token-1")
	tok, err = source.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "token-2", tok.DelegatedToken)
	assert.EqualValues(t, 2, provider.calls.Load())

	// A rejected token is not reused even if renewal fails.
	source.Invalidate("token-2")
	provider.err = errors.New("boom")
	_, err = source.Token(context.Background())
	require.Error(t, err)
}

func TestCredentialManager_InvalidateDelegatedToken(t *testing.T) {
	// No-op when delegated auth is disabled, including on a nil manager.
	var nilManager *CredentialManager
	nilManager.InvalidateDelegatedToken("token")
	(&CredentialManager{}).InvalidateDelegatedToken("token")

	provider := &fakeTokenProvider{lifetime: 15 * time.Minute, now: time.Now}
	cm := &CredentialManager{delegatedAuth: newFakeTokenSource(provider, time.Now)}
	_, err := cm.GetAuth()
	require.NoError(t, err)
	cm.InvalidateDelegatedToken("token-1")
	_, err = cm.GetAuth()
	require.NoError(t, err)
	assert.EqualValues(t, 2, provider.calls.Load())
}

// podIdentityEnv isolates the AWS SDK default chain so that only the container credentials
// provider (EKS Pod Identity) can resolve credentials, from a server at url.
func podIdentityEnv(t *testing.T, url, region string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", "")
	t.Setenv("AWS_ROLE_ARN", "")
	t.Setenv("AWS_CONFIG_FILE", dir+"/config")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", dir+"/credentials")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "")
	t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN", "")
	t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", "")
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", url+"/v1/credentials")
	t.Setenv("AWS_REGION", region)
	t.Setenv("AWS_DEFAULT_REGION", "")
}

// podIdentityServer serves EKS Pod Identity credentials. While stalled reports true,
// requests hang until the client gives up.
func podIdentityServer(t *testing.T, stalled *atomic.Bool) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if stalled != nil && stalled.Load() {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"AccessKeyId":"AKIDTEST","SecretAccessKey":"secret","Token":"session","Expiration":%q}`,
			time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	}))
	t.Cleanup(func() {
		close(release)
		server.Close()
	})
	return server
}

// datadogTokenServer serves delegated tokens and reports the STS URL of each identity proof.
func datadogTokenServer(t *testing.T, stsURLs chan<- string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v2/delegated-token", r.URL.Path)
		authz, found := strings.CutPrefix(r.Header.Get("Authorization"), "Delegated ")
		if !assert.True(t, found, "missing Delegated authorization header") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		parts := strings.Split(authz, "|")
		if !assert.Len(t, parts, 4) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		headersJSON, _ := base64.StdEncoding.DecodeString(parts[1])
		var headers map[string][]string
		assert.NoError(t, json.Unmarshal(headersJSON, &headers))
		assert.Equal(t, []string{"org-1"}, headers["X-Ddog-Org-Id"])
		assert.Equal(t, []string{"session"}, headers["X-Amz-Security-Token"], "Pod Identity session credentials must sign the proof")
		stsURL, _ := base64.StdEncoding.DecodeString(parts[3])
		if stsURLs != nil {
			stsURLs <- string(stsURL)
		}
		_, _ = fmt.Fprintf(w, `{"data":{"attributes":{"access_token":"dd-token","expires":"%d"}}}`, time.Now().Add(time.Hour).Unix())
	}))
	t.Cleanup(server.Close)
	return server
}

func TestAWSTokenProvider_PodIdentity(t *testing.T) {
	tests := []struct {
		name         string
		configRegion string
		sdkRegion    string
		wantSTSURL   string
	}{
		{name: "region from SDK", sdkRegion: "eu-west-1", wantSTSURL: "https://sts.eu-west-1.amazonaws.com"},
		{name: "configured region wins", configRegion: "us-west-2", sdkRegion: "eu-west-1", wantSTSURL: "https://sts.us-west-2.amazonaws.com"},
		{name: "us-east-1 without region", wantSTSURL: "https://sts.us-east-1.amazonaws.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			podIdentityEnv(t, podIdentityServer(t, nil).URL, tt.sdkRegion)
			stsURLs := make(chan string, 1)
			datadog := datadogTokenServer(t, stsURLs)

			provider, err := newAWSTokenProvider(tt.configRegion, 5*time.Second)
			require.NoError(t, err)
			tok, err := provider.Authenticate(serverContext(t, datadog.URL), &datadogapi.DelegatedTokenConfig{OrgUUID: "org-1", Provider: "aws"})
			require.NoError(t, err)
			assert.Equal(t, "dd-token", tok.DelegatedToken)
			assert.True(t, tok.Expiration.After(time.Now().Add(30*time.Minute)))
			assert.Equal(t, tt.wantSTSURL, strings.TrimSuffix(<-stsURLs, "/"))
		})
	}
}

// TestAWSTokenProvider_StalledPodIdentityEndpoint checks that a stalled EKS Pod Identity
// agent cannot hang credential retrieval: the container credentials provider must use the
// bounded HTTP client, otherwise the SDK credentials cache refresh never returns.
func TestAWSTokenProvider_StalledPodIdentityEndpoint(t *testing.T) {
	var stalled atomic.Bool
	stalled.Store(true)
	podIdentityEnv(t, podIdentityServer(t, &stalled).URL, "us-east-1")
	datadog := datadogTokenServer(t, nil)

	provider, err := newAWSTokenProvider("", 200*time.Millisecond)
	require.NoError(t, err)
	// Without its own deadline, only the HTTP client timeout can end the stall.
	provider.(*boundedTokenProvider).timeout = time.Hour
	config := &datadogapi.DelegatedTokenConfig{OrgUUID: "org-1", Provider: "aws"}

	// While the endpoint stalls, retrieval fails on the HTTP timeout instead of hanging.
	ctx := serverContext(t, datadog.URL)
	done := make(chan error, 1)
	go func() {
		_, authErr := provider.Authenticate(ctx, config)
		done <- authErr
	}()
	select {
	case authErr := <-done:
		require.Error(t, authErr)
	case <-time.After(10 * time.Second):
		t.Fatal("credential retrieval hung on a stalled Pod Identity endpoint")
	}

	// Once the endpoint answers, the next exchange is not stuck behind the failed one.
	stalled.Store(false)
	tok, err := provider.Authenticate(serverContext(t, datadog.URL), config)
	require.NoError(t, err)
	assert.Equal(t, "dd-token", tok.DelegatedToken)
}

func TestDelegatedTokenSource_Concurrent(t *testing.T) {
	provider := &fakeTokenProvider{lifetime: 15 * time.Minute, now: time.Now}
	source := newFakeTokenSource(provider, time.Now)

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			tok, err := source.Token(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "token-1", tok.DelegatedToken)
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, provider.calls.Load())
}

// blockingTokenProvider simulates a token exchange that never completes.
type blockingTokenProvider struct{}

func (blockingTokenProvider) Authenticate(ctx context.Context, _ *datadogapi.DelegatedTokenConfig) (*datadogapi.DelegatedTokenCredentials, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestBoundedTokenProvider_Timeout(t *testing.T) {
	provider := &boundedTokenProvider{provider: blockingTokenProvider{}, timeout: 100 * time.Millisecond}
	start := time.Now()
	_, err := provider.Authenticate(context.Background(), &datadogapi.DelegatedTokenConfig{OrgUUID: "org-1"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestDelegatedTokenSource_HungExchangeReleasesLock(t *testing.T) {
	source := &delegatedTokenSource{
		config: &datadogapi.DelegatedTokenConfig{
			OrgUUID:      "org-1",
			ProviderAuth: &boundedTokenProvider{provider: blockingTokenProvider{}, timeout: 100 * time.Millisecond},
		},
		now: time.Now,
	}

	// Concurrent reconciles all fail fast instead of waiting forever on the cache lock.
	start := time.Now()
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			_, err := source.Token(context.Background())
			assert.Error(t, err)
		})
	}
	wg.Wait()
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestGetAuth_DelegatedAuth(t *testing.T) {
	t.Setenv(constants.DDAPIKey, "")
	t.Setenv(constants.DDAppKey, "")
	t.Setenv(constants.DDURL, "https://api.datadoghq.eu")

	cm := &CredentialManager{logger: logr.Discard()}
	require.NoError(t, cm.parseAPIURL())
	provider := &fakeTokenProvider{lifetime: 15 * time.Minute, now: time.Now}
	cm.delegatedAuth = newFakeTokenSource(provider, time.Now)

	assert.True(t, cm.DelegatedAuthEnabled())
	assert.NotNil(t, cm.DelegatedTokenConfig())

	ctx, err := cm.GetAuth()
	require.NoError(t, err)
	tok, ok := ctx.Value(datadogapi.ContextDelegatedToken).(*datadogapi.DelegatedTokenCredentials)
	require.True(t, ok)
	assert.Equal(t, "token-1", tok.DelegatedToken)
	assert.Nil(t, ctx.Value(datadogapi.ContextAPIKeys), "API/APP keys must not be required nor sent")
	assert.Equal(t, map[string]string{"name": "api.datadoghq.eu", "protocol": "https"}, ctx.Value(datadogapi.ContextServerVariables))

	// Second call reuses the cached token.
	_, err = cm.GetAuth()
	require.NoError(t, err)
	assert.EqualValues(t, 1, provider.calls.Load())
}

func TestGetAuth_DelegatedAuthError(t *testing.T) {
	cm := &CredentialManager{logger: logr.Discard()}
	cm.delegatedAuth = newFakeTokenSource(&fakeTokenProvider{err: errors.New("denied"), now: time.Now}, time.Now)
	_, err := cm.GetAuth()
	require.ErrorContains(t, err, "denied")
}

func TestFetchCredentials_AppKeyOptionalWithDelegatedAuth(t *testing.T) {
	t.Setenv(constants.DDAPIKey, "api")
	t.Setenv(constants.DDAppKey, "")

	cm := &CredentialManager{logger: logr.Discard()}
	_, err := cm.fetchCredentials()
	require.Error(t, err, "app key is required without delegated auth")

	cm.delegatedAuth = newFakeTokenSource(&fakeTokenProvider{now: time.Now}, time.Now)
	creds, err := cm.fetchCredentials()
	require.NoError(t, err)
	assert.Equal(t, Creds{APIKey: "api"}, creds)

	t.Setenv(constants.DDAPIKey, "")
	_, err = cm.fetchCredentials()
	require.Error(t, err, "api key is still required for intake")
}

func TestGetCredentials_DelegatedAuthCachesWithoutAppKey(t *testing.T) {
	t.Setenv(constants.DDAPIKey, "ENC[ApiKey]")
	t.Setenv(constants.DDAppKey, "")

	decryptor := secrets.NewDummyDecryptor(0)
	decryptor.On("Decrypt", []string{"ENC[ApiKey]"}).Once()
	cm := NewCredentialManagerWithDecryptor(nil, decryptor)
	cm.delegatedAuth = newFakeTokenSource(&fakeTokenProvider{now: time.Now}, time.Now)

	for range 2 {
		creds, err := cm.GetCredentials()
		require.NoError(t, err)
		assert.Equal(t, Creds{APIKey: "DEC[ENC[ApiKey]]"}, creds)
	}
	decryptor.AssertNumberOfCalls(t, "Decrypt", 1)
}

func TestNewCredentialManager_DelegatedAuthFromEnv(t *testing.T) {
	t.Setenv(constants.DDDelegatedAuthOrgUUID, "org-1")
	t.Setenv(constants.DDDelegatedAuthProvider, "")
	cm := NewCredentialManager(nil)
	require.True(t, cm.DelegatedAuthEnabled())
	assert.Equal(t, "org-1", cm.DelegatedTokenConfig().OrgUUID)

	t.Setenv(constants.DDDelegatedAuthProvider, "azure")
	cm = NewCredentialManager(nil)
	assert.False(t, cm.DelegatedAuthEnabled(), "invalid configuration falls back to keys")
	assert.Nil(t, cm.DelegatedTokenConfig())

	// The token file is read when a token is needed, so it need not exist yet.
	t.Setenv(constants.DDDelegatedAuthProvider, "oidc")
	t.Setenv(constants.DDDelegatedAuthOIDCTokenFile, filepath.Join(t.TempDir(), "token"))
	cm = NewCredentialManager(nil)
	require.True(t, cm.DelegatedAuthEnabled())
	assert.Equal(t, "oidc", cm.DelegatedTokenConfig().Provider)

	t.Setenv(constants.DDDelegatedAuthOIDCTokenFile, "")
	cm = NewCredentialManager(nil)
	assert.False(t, cm.DelegatedAuthEnabled(), "oidc without a token file falls back to keys")
}

// oidcTestToken returns an unsigned JWT with the given audience, expiring in an hour.
// The OIDC provider only checks the claims; Datadog verifies the signature.
func oidcTestToken(t *testing.T, aud, subject string) string {
	t.Helper()
	enc := base64.RawURLEncoding
	claims, err := json.Marshal(map[string]any{"aud": aud, "sub": subject, "exp": time.Now().Add(time.Hour).Unix()})
	require.NoError(t, err)
	return enc.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." + enc.EncodeToString(claims) + "." + enc.EncodeToString([]byte("signature"))
}

// oidcTokenServer serves delegated tokens and records the proof of each request. While
// status is not 200, it rejects requests with that status.
type oidcTokenServer struct {
	*httptest.Server

	mu     sync.Mutex
	proofs []string
	status int
}

func newOIDCTokenServer(t *testing.T) *oidcTokenServer {
	t.Helper()
	s := &oidcTokenServer{status: http.StatusOK}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		proof, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Delegated ")
		if r.URL.Path != "/api/v2/delegated-token" {
			proof = "unexpected path " + r.URL.Path
		}
		s.proofs = append(s.proofs, proof)
		n, status := len(s.proofs), s.status
		s.mu.Unlock()

		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"errors":["identity not mapped"]}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"data":{"attributes":{"access_token":"dd-token-%d","expires":"%d"}}}`, n, time.Now().Add(time.Hour).Unix())
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *oidcTokenServer) received() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.proofs...)
}

func (s *oidcTokenServer) setStatus(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

func TestDelegatedTokenSource_OIDC(t *testing.T) {
	datadog := newOIDCTokenServer(t)
	ctx := serverContext(t, datadog.URL)
	tokenFile := filepath.Join(t.TempDir(), "token")
	first := oidcTestToken(t, "datadog/org-1", "system:serviceaccount:datadog:operator")
	require.NoError(t, os.WriteFile(tokenFile, []byte(first+"\n"), 0o600))

	source, err := newDelegatedTokenSource(&DelegatedAuthSettings{Provider: "oidc", OrgUUID: "org-1", OIDCTokenFile: tokenFile})
	require.NoError(t, err)
	assert.Equal(t, "oidc", source.config.Provider)

	tok, err := source.Token(ctx)
	require.NoError(t, err)
	assert.Equal(t, "dd-token-1", tok.DelegatedToken)
	assert.Equal(t, []string{"oidc-" + first}, datadog.received())

	// The kubelet rewrites the projected token in place; the next exchange reads the new one.
	second := oidcTestToken(t, "datadog/org-1", "system:serviceaccount:datadog:operator-rotated")
	require.NoError(t, os.WriteFile(tokenFile, []byte(second), 0o600))
	source.Invalidate(tok.DelegatedToken)
	tok, err = source.Token(ctx)
	require.NoError(t, err)
	assert.Equal(t, "dd-token-2", tok.DelegatedToken)
	assert.Equal(t, []string{"oidc-" + first, "oidc-" + second}, datadog.received())

	// A rejected exchange fails without the token in the error.
	datadog.setStatus(http.StatusForbidden)
	source.Invalidate(tok.DelegatedToken)
	_, err = source.Token(ctx)
	require.ErrorContains(t, err, "403")
	assert.NotContains(t, err.Error(), second)
	assert.Len(t, datadog.received(), 3)
}

func TestDelegatedTokenSource_OIDCTokenRefusedLocally(t *testing.T) {
	tests := []struct {
		name    string
		token   func(t *testing.T) string
		wantErr string
	}{
		{
			name:    "missing file",
			wantErr: "opening workload token file",
		},
		{
			name:    "audience of another service",
			token:   func(t *testing.T) string { return oidcTestToken(t, "sts.amazonaws.com", "sub") },
			wantErr: "not scoped to Datadog",
		},
		{
			name:    "audience of another org",
			token:   func(t *testing.T) string { return oidcTestToken(t, "datadog/org-2", "sub") },
			wantErr: "not scoped to Datadog",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			datadog := newOIDCTokenServer(t)
			tokenFile := filepath.Join(t.TempDir(), "token")
			var token string
			if tt.token != nil {
				token = tt.token(t)
				require.NoError(t, os.WriteFile(tokenFile, []byte(token), 0o600))
			}

			source, err := newDelegatedTokenSource(&DelegatedAuthSettings{Provider: "oidc", OrgUUID: "org-1", OIDCTokenFile: tokenFile})
			require.NoError(t, err)
			_, err = source.Token(serverContext(t, datadog.URL))
			require.ErrorContains(t, err, tt.wantErr)
			if token != "" {
				assert.NotContains(t, err.Error(), token)
			}
			assert.Empty(t, datadog.received(), "the token must not be sent to Datadog")
		})
	}
}

// serverContext returns a context routing Datadog API calls to rawURL.
func serverContext(t *testing.T, rawURL string) context.Context {
	t.Helper()
	scheme, host, found := strings.Cut(rawURL, "://")
	require.True(t, found)
	ctx := context.WithValue(context.Background(), datadogapi.ContextServerIndex, 1)
	return context.WithValue(ctx, datadogapi.ContextServerVariables, map[string]string{"name": host, "protocol": scheme})
}
