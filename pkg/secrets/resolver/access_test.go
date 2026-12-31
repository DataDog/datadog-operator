// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package resolver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAccessAllows(t *testing.T) {
	sameNS := Access{namespaced: true}
	allowList := Access{namespaced: true, allowedNamespaces: []string{"shared"}}

	for name, tc := range map[string]struct {
		access Access
		handle string
		want   bool
	}{
		"unconfigured allows any handle":      {Access{}, "prod/password", true},
		"unconfigured allows other namespace": {Access{}, "other/s;k", true},
		"same namespace":                      {sameNS, "ns/s;k", true},
		"same namespace denies other":         {sameNS, "other/s;k", false},
		"allow list adds namespace":           {allowList, "shared/s;k", true},
		"allow list keeps own namespace":      {allowList, "ns/s;k", true},
		"allow list denies other":             {allowList, "other/s;k", false},
		"allow list ignored when unscoped":    {Access{allowedNamespaces: []string{"shared"}}, "other/s;k", true},
		"non-k8s handle denied":               {sameNS, "prod/password", false},
		"empty key denied":                    {sameNS, "ns/s;", false},
		"empty name denied":                   {sameNS, "ns/;k", false},
		"path in name denied":                 {sameNS, "ns/../../other/secrets/s;k", false},
		"invalid namespace denied":            {allowList, "Shared/s;k", false},
		"whitespace denied":                   {sameNS, " ns/s;k", false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.access.allows("ns", tc.handle))
		})
	}
}

func TestNewAccess(t *testing.T) {
	k8s := "k8s.secrets"
	for name, tc := range map[string]struct {
		backendType, command string
		allowed              []string
		want                 Access
		wantErr              string
	}{
		"no backend":                 {want: Access{}},
		"non-k8s backend":            {backendType: "aws.secrets", want: Access{}},
		"k8s backend command":        {backendType: k8s, command: "/readsecret.sh", want: Access{}},
		"k8s backend same namespace": {backendType: k8s, want: Access{namespaced: true}},
		"allowed namespaces": {
			backendType: k8s, allowed: []string{"team-a", "shared"},
			want: Access{namespaced: true, allowedNamespaces: []string{"team-a", "shared"}},
		},
		"invalid namespace":    {backendType: k8s, allowed: []string{"Team_B"}, wantErr: `invalid allowed namespace "Team_B"`},
		"empty namespace":      {backendType: k8s, allowed: []string{""}, wantErr: `invalid allowed namespace ""`},
		"allowed with non-k8s": {backendType: "aws.secrets", allowed: []string{"a"}, wantErr: "allowed namespaces require the k8s.secrets backend"},
		"allowed with command": {backendType: k8s, command: "/readsecret.sh", allowed: []string{"a"}, wantErr: "allowed namespaces require the k8s.secrets backend"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := NewAccess(tc.backendType, tc.command, tc.allowed)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestResolveJSONAccessDenied(t *testing.T) {
	b := &fakeBackend{}
	r := New(b, Access{namespaced: true})

	res, err := r.ResolveJSON("ns", `{"a": "ENC[ns/client;tls.key]", "b": "ENC[ns/other;y]"}`)
	require.NoError(t, err)
	assert.Equal(t, []string{dummyKey, "OTHERSECRET"}, res.Values)

	b.runs = nil
	res, err = r.ResolveJSON("team", `{"a": "ENC[ns/client;tls.key]", "b": "ENC[team/s;k]"}`)
	require.ErrorIs(t, err, ErrUnresolved)
	require.ErrorIs(t, err, ErrDenied)
	require.EqualError(t, err, `unable to resolve secret references: secret access denied for namespace "team": ns/client;tls.key`)
	assert.Empty(t, res)
	assert.Empty(t, b.runs, "denied payloads never reach the backend")
}
