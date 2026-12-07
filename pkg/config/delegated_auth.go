// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package config

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	datadogapi "github.com/DataDog/datadog-api-client-go/v2/api/datadog"
	awsauth "github.com/DataDog/datadog-api-client-go/v2/auth/aws"

	"github.com/DataDog/datadog-operator/pkg/constants"
)

// delegatedTokenRefreshMargin is how long before expiration a cached delegated
// token is considered stale and gets renewed.
const delegatedTokenRefreshMargin = 2 * time.Minute

const (
	// delegatedTokenRequestTimeout bounds a whole token exchange: AWS credential retrieval
	// plus the Datadog token request. Exchanges are serialized behind the token cache lock,
	// so an unbounded exchange would block every reconcile that needs a token.
	delegatedTokenRequestTimeout = 30 * time.Second
	// awsHTTPTimeout bounds each HTTP request of a token exchange: the requests the AWS SDK
	// makes to obtain credentials (EKS Pod Identity agent, STS for IRSA, instance metadata)
	// and the Datadog token request.
	awsHTTPTimeout = 10 * time.Second
)

// DelegatedAuthSettings configures cloud-provider based ("delegated") authentication
// against the Datadog API. When enabled, the operator exchanges a signed proof of its
// cloud identity (e.g. an AWS IAM role obtained through EKS Pod Identity or IRSA) for a
// short-lived Datadog access token, removing the need for a Datadog application key.
type DelegatedAuthSettings struct {
	// Provider is the cloud provider type. Only "aws" is supported.
	Provider string
	// OrgUUID is the UUID of the Datadog organization the cloud identity is linked to.
	OrgUUID string
	// Region is the AWS region whose STS endpoint is used for the identity proof.
	// When empty, the region resolved by the AWS SDK is used; if none, us-east-1.
	Region string
}

// DelegatedAuthSettingsFromEnv reads delegated auth settings from the environment.
// Like the Datadog Agent, delegated auth is enabled when an org UUID is set.
// It returns (nil, nil) when delegated auth is not configured.
func DelegatedAuthSettingsFromEnv() (*DelegatedAuthSettings, error) {
	orgUUID := strings.TrimSpace(os.Getenv(constants.DDDelegatedAuthOrgUUID))
	if orgUUID == "" {
		return nil, nil
	}

	// AWS is the only supported provider, so an empty value defaults to it.
	provider := strings.ToLower(strings.TrimSpace(os.Getenv(constants.DDDelegatedAuthProvider)))
	if provider == "" {
		provider = datadogapi.ProviderAWS
	}
	if provider != datadogapi.ProviderAWS {
		return nil, fmt.Errorf("unsupported %s %q, supported values: %q", constants.DDDelegatedAuthProvider, provider, datadogapi.ProviderAWS)
	}

	return &DelegatedAuthSettings{
		Provider: provider,
		OrgUUID:  orgUUID,
		Region:   strings.TrimSpace(os.Getenv(constants.DDDelegatedAuthAWSRegion)),
	}, nil
}

// newAWSTokenProvider returns the AWS delegated token provider of the Datadog API client.
// It resolves credentials through the AWS SDK default chain, which supports EKS Pod
// Identity (container credentials endpoint), IRSA (web identity token), static environment
// variables, shared config and instance metadata. httpTimeout bounds each HTTP request of
// the exchange: AWS credential requests and the Datadog token request.
func newAWSTokenProvider(region string, httpTimeout time.Duration) (datadogapi.DelegatedTokenProvider, error) {
	provider, err := awsauth.New(
		awsauth.WithRegion(region),
		// The SDK credentials cache refreshes without the caller's cancellation, so the
		// client timeout is what ends a hung credential request.
		awsauth.WithHTTPClient(&http.Client{Timeout: httpTimeout}),
	)
	if err != nil {
		return nil, err
	}
	return &boundedTokenProvider{provider: provider}, nil
}

// boundedTokenProvider bounds a whole token exchange. Exchanges are serialized behind the
// token cache lock, so an unbounded exchange would block every reconcile that needs a token.
type boundedTokenProvider struct {
	provider datadogapi.DelegatedTokenProvider
	// timeout bounds the whole exchange; zero means delegatedTokenRequestTimeout.
	timeout time.Duration
}

var _ datadogapi.DelegatedTokenProvider = &boundedTokenProvider{}

func (p *boundedTokenProvider) Authenticate(ctx context.Context, config *datadogapi.DelegatedTokenConfig) (*datadogapi.DelegatedTokenCredentials, error) {
	timeout := p.timeout
	if timeout <= 0 {
		timeout = delegatedTokenRequestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return p.provider.Authenticate(ctx, config)
}

// delegatedTokenSource caches a delegated token and renews it shortly before it expires.
// It is safe for concurrent use.
type delegatedTokenSource struct {
	config *datadogapi.DelegatedTokenConfig
	now    func() time.Time

	mu    sync.Mutex
	token *datadogapi.DelegatedTokenCredentials
}

func newDelegatedTokenSource(settings *DelegatedAuthSettings) (*delegatedTokenSource, error) {
	provider, err := newAWSTokenProvider(settings.Region, awsHTTPTimeout)
	if err != nil {
		return nil, err
	}
	return &delegatedTokenSource{
		config: &datadogapi.DelegatedTokenConfig{
			OrgUUID:      settings.OrgUUID,
			Provider:     settings.Provider,
			ProviderAuth: provider,
		},
		now: time.Now,
	}, nil
}

// Token returns a valid delegated token, fetching a new one if the cached token is
// missing or close to expiration. If renewal fails while the cached token has not
// expired yet, the cached token is returned and renewal is retried on the next call.
// The returned value is a copy and may be stored in a request context without being
// shared across goroutines.
func (s *delegatedTokenSource) Token(ctx context.Context) (*datadogapi.DelegatedTokenCredentials, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.token == nil || s.token.DelegatedToken == "" || s.now().Add(delegatedTokenRefreshMargin).After(s.token.Expiration) {
		token, err := s.config.ProviderAuth.Authenticate(ctx, s.config)
		if err == nil && (token == nil || token.DelegatedToken == "") {
			err = errors.New("empty delegated token returned by Datadog")
		}
		if err != nil {
			if s.token == nil || s.token.DelegatedToken == "" || !s.now().Before(s.token.Expiration) {
				return nil, err
			}
			// Keep using the cached token until it actually expires.
		} else {
			s.token = token
		}
	}

	// Copy the fields rather than the struct: newer API clients add a mutex to it.
	return &datadogapi.DelegatedTokenCredentials{
		OrgUUID:        s.token.OrgUUID,
		DelegatedToken: s.token.DelegatedToken,
		DelegatedProof: s.token.DelegatedProof,
		Expiration:     s.token.Expiration,
	}, nil
}

// Invalidate drops the cached token if it is the given one, so the next call to Token
// requests a new token. Datadog rejecting a token before its expiration (for example,
// after the identity mapping changed) is reported through this method. A token that was
// already replaced is ignored, so a late rejection cannot discard a newer token.
func (s *delegatedTokenSource) Invalidate(token string) {
	if token == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != nil && s.token.DelegatedToken == token {
		s.token = nil
	}
}
