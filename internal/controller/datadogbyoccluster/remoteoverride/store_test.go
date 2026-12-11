// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package remoteoverride_test

import (
	"errors"
	"testing"

	"github.com/DataDog/datadog-agent/pkg/remoteconfig/state"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogbyoccluster/remoteoverride"
)

const (
	pathA = "datadog/2/TESTING2/cloudprem-searcher-replicas-a/config"
	pathB = "datadog/2/TESTING2/cloudprem-searcher-replicas-b/config"
	pathX = "datadog/2/TESTING2/unrelated/config"
)

type recorder struct {
	statuses map[string]state.ApplyStatus
}

func (r *recorder) record(path string, status state.ApplyStatus) {
	r.statuses[path] = status
}

func raw(config string) state.RawConfig {
	return state.RawConfig{Config: []byte(config)}
}

func cluster(namespace, name string) *datadoghqv1alpha1.DatadogBYOCCluster {
	return &datadoghqv1alpha1.DatadogBYOCCluster{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

func TestStoreHandleUpdate(t *testing.T) {
	tests := []struct {
		name string
		// batches are delivered in order, like successive Remote Config callbacks.
		batches       []map[string]state.RawConfig
		lookup        *datadoghqv1alpha1.DatadogBYOCCluster
		wantOverride  remoteoverride.Override
		wantFound     bool
		wantStateByID map[string]state.ApplyState
	}{
		{
			name: "keeps a valid override for its cluster until a reconcile applies it",
			batches: []map[string]state.RawConfig{{
				pathA: raw(`{"type":"cloudprem.searcher_replicas:prod-cloudprem","count":5}`),
			}},
			lookup:        cluster("prod", "cloudprem"),
			wantOverride:  remoteoverride.Override{SearcherReplicas: 5, ConfigPath: pathA},
			wantFound:     true,
			wantStateByID: map[string]state.ApplyState{pathA: state.ApplyStateUnacknowledged},
		},
		{
			name: "does not match another cluster",
			batches: []map[string]state.RawConfig{{
				pathA: raw(`{"type":"cloudprem.searcher_replicas:prod-cloudprem","count":5}`),
			}},
			lookup:        cluster("staging", "cloudprem"),
			wantFound:     false,
			wantStateByID: map[string]state.ApplyState{pathA: state.ApplyStateUnacknowledged},
		},
		{
			name: "reports a config that cannot be decoded",
			batches: []map[string]state.RawConfig{{
				pathA: raw(`not json`),
			}},
			lookup:        cluster("prod", "cloudprem"),
			wantFound:     false,
			wantStateByID: map[string]state.ApplyState{pathA: state.ApplyStateError},
		},
		{
			name: "reports a replica count below one",
			batches: []map[string]state.RawConfig{{
				pathA: raw(`{"type":"cloudprem.searcher_replicas:prod-cloudprem","count":0}`),
			}},
			lookup:        cluster("prod", "cloudprem"),
			wantFound:     false,
			wantStateByID: map[string]state.ApplyState{pathA: state.ApplyStateError},
		},
		{
			name: "leaves configs of other uses of the product alone",
			batches: []map[string]state.RawConfig{{
				pathX: raw(`{"type":"rc-testing"}`),
			}},
			lookup:        cluster("prod", "cloudprem"),
			wantFound:     false,
			wantStateByID: map[string]state.ApplyState{},
		},
		{
			name: "drops an override whose config was deleted",
			batches: []map[string]state.RawConfig{
				{
					pathA: raw(`{"type":"cloudprem.searcher_replicas:prod-cloudprem","count":5}`),
					pathB: raw(`{"type":"cloudprem.searcher_replicas:prod-other","count":3}`),
				},
				{
					pathB: raw(`{"type":"cloudprem.searcher_replicas:prod-other","count":3}`),
				},
			},
			lookup:    cluster("prod", "cloudprem"),
			wantFound: false,
			wantStateByID: map[string]state.ApplyState{
				pathA: state.ApplyStateUnacknowledged,
				pathB: state.ApplyStateUnacknowledged,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := remoteoverride.NewStore()
			rec := &recorder{statuses: map[string]state.ApplyStatus{}}

			for _, batch := range tc.batches {
				store.HandleUpdate(batch, rec.record)
			}
			got, found := store.Lookup(tc.lookup)

			if found != tc.wantFound {
				t.Errorf("Lookup() found = %v, want %v", found, tc.wantFound)
			}
			if diff := cmp.Diff(tc.wantOverride, got); diff != "" {
				t.Errorf("Lookup() mismatch (-want +got):\n%s", diff)
			}
			gotStates := map[string]state.ApplyState{}
			for path, status := range rec.statuses {
				gotStates[path] = status.State
			}
			if diff := cmp.Diff(tc.wantStateByID, gotStates); diff != "" {
				t.Errorf("apply states mismatch (-want +got):\n%s", diff)
			}
			if len(store.Events()) != 1 {
				t.Errorf("Events() has %d pending events, want 1", len(store.Events()))
			}
		})
	}
}

func TestStoreReportApplied(t *testing.T) {
	override := remoteoverride.Override{SearcherReplicas: 5, ConfigPath: pathA}

	tests := []struct {
		name string
		err  error
		want state.ApplyStatus
	}{
		{
			name: "acknowledges an applied override",
			want: state.ApplyStatus{State: state.ApplyStateAcknowledged},
		},
		{
			name: "reports why the override was not applied",
			err:  errors.New("apply StatefulSet: conflict"),
			want: state.ApplyStatus{State: state.ApplyStateError, Error: "apply StatefulSet: conflict"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := remoteoverride.NewStore()
			rec := &recorder{statuses: map[string]state.ApplyStatus{}}
			store.HandleUpdate(map[string]state.RawConfig{
				pathA: raw(`{"type":"cloudprem.searcher_replicas:prod-cloudprem","count":5}`),
			}, rec.record)

			store.ReportApplied(override, tc.err)

			if diff := cmp.Diff(tc.want, rec.statuses[pathA]); diff != "" {
				t.Errorf("apply status mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
