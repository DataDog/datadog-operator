// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

// Package remoteoverride holds overrides that Datadog publishes through Remote
// Config for DatadogBYOCClusters. An override is applied on top of the
// DatadogBYOCCluster spec at reconcile time and is never written back to the
// object, so GitOps-managed manifests stay untouched and deleting the Remote
// Config entry reverts the cluster to its own spec.
package remoteoverride

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/DataDog/datadog-agent/pkg/remoteconfig/state"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

// Product is the Remote Config product the overrides are delivered on. The POC
// borrows TESTING2 until a dedicated product exists.
const Product = state.ProductTesting2

const searcherReplicasTypePrefix = "cloudprem.searcher_replicas:"

// Override is the change Datadog asked for on one DatadogBYOCCluster.
type Override struct {
	SearcherReplicas int32
	// ConfigPath identifies the Remote Config entry, to report its apply status.
	ConfigPath string
}

// searcherReplicasConfig matches the payload published by Datadog. `type` holds
// the target cluster, `<namespace>-<name>` of the DatadogBYOCCluster.
type searcherReplicasConfig struct {
	Type  string `json:"type"`
	Count int32  `json:"count"`
}

// Store keeps the current overrides, keyed by `<namespace>-<name>`.
type Store struct {
	mu          sync.RWMutex
	overrides   map[string]Override
	applyStatus func(string, state.ApplyStatus)
	events      chan event.GenericEvent
}

func NewStore() *Store {
	return &Store{
		overrides: map[string]Override{},
		// One pending event is enough: a reconcile triggered by it reads the latest overrides.
		events: make(chan event.GenericEvent, 1),
	}
}

// Events signals that the overrides changed, to trigger reconciles.
func (s *Store) Events() <-chan event.GenericEvent {
	return s.events
}

// HandleUpdate is the Remote Config subscription callback. It receives every
// current config of the product, so the overrides are replaced as a whole.
func (s *Store) HandleUpdate(updates map[string]state.RawConfig, applyStatus func(string, state.ApplyStatus)) {
	overrides := make(map[string]Override, len(updates))
	for path, raw := range updates {
		var cfg searcherReplicasConfig
		if err := json.Unmarshal(raw.Config, &cfg); err != nil {
			applyStatus(path, state.ApplyStatus{State: state.ApplyStateError, Error: fmt.Sprintf("decode config: %v", err)})
			continue
		}
		key, ok := strings.CutPrefix(cfg.Type, searcherReplicasTypePrefix)
		if !ok {
			// The product is shared with other uses during the POC; leave their configs alone.
			continue
		}
		if key == "" || cfg.Count < 1 {
			applyStatus(path, state.ApplyStatus{State: state.ApplyStateError, Error: "cluster and a replica count of at least 1 are required"})
			continue
		}
		overrides[key] = Override{SearcherReplicas: cfg.Count, ConfigPath: path}
		// Acknowledged once a reconcile applies it.
		applyStatus(path, state.ApplyStatus{State: state.ApplyStateUnacknowledged})
	}

	paths := make([]string, 0, len(updates))
	for path := range updates {
		paths = append(paths, path)
	}
	clusters := make([]string, 0, len(overrides))
	for key := range overrides {
		clusters = append(clusters, key)
	}
	ctrl.Log.WithName("remoteoverride").Info("Received Remote Config overrides", "configs", paths, "clusters", clusters)

	s.mu.Lock()
	s.overrides = overrides
	s.applyStatus = applyStatus
	s.mu.Unlock()

	select {
	case s.events <- event.GenericEvent{}:
	default:
	}
}

// Lookup returns the override for the DatadogBYOCCluster, if any.
func (s *Store) Lookup(cluster client.Object) (Override, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	o, ok := s.overrides[ClusterKey(cluster)]
	return o, ok
}

// ReportApplied reports to Remote Config whether the override took effect.
func (s *Store) ReportApplied(o Override, err error) {
	s.mu.RLock()
	applyStatus := s.applyStatus
	s.mu.RUnlock()
	if applyStatus == nil {
		return
	}
	if err != nil {
		applyStatus(o.ConfigPath, state.ApplyStatus{State: state.ApplyStateError, Error: err.Error()})
		return
	}
	applyStatus(o.ConfigPath, state.ApplyStatus{State: state.ApplyStateAcknowledged})
}

// ClusterKey is the cluster ID the Operator gives CloudPrem (see the `cluster_id` node config in
// resources/config_map.go), which Datadog uses to target the cluster.
func ClusterKey(cluster client.Object) string {
	return cluster.GetNamespace() + "-" + cluster.GetName()
}
