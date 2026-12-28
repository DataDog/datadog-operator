// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package resources

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	byocdefaults "github.com/DataDog/datadog-operator/internal/controller/datadogbyoccluster/defaults"
	byocimage "github.com/DataDog/datadog-operator/internal/controller/datadogbyoccluster/image"
	controllerutils "github.com/DataDog/datadog-operator/internal/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/version"
)

func TestResources_Objects(t *testing.T) {
	tests := []struct {
		name                string
		identity            *datadoghqv1alpha1.DatadogBYOCClusterIdentitySpec
		globalBudget        *datadoghqv1alpha1.DatadogBYOCClusterPodDisruptionBudgetSpec
		indexerAutoscaling  *datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec
		searcherAutoscaling *datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec
		readOnlyMetastore   *datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec
		compactor           *datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec
		want                []string
	}{
		{
			name: "default resources in apply order",
			want: []string{
				"*v1.ConfigMap/byoc", "*v1.ServiceAccount/byoc", "*v1.Service/byoc-headless",
				"*v1.Service/byoc-metastore", "*v1.Deployment/byoc-metastore", "*v1.PodDisruptionBudget/byoc-metastore",
				"*v1.Service/byoc-indexer", "*v1.StatefulSet/byoc-indexer", "*v1.PodDisruptionBudget/byoc-indexer",
				"*v1.Service/byoc-searcher", "*v1.StatefulSet/byoc-searcher", "*v1.PodDisruptionBudget/byoc-searcher",
				"*v1.Service/byoc-control-plane", "*v1.Deployment/byoc-control-plane", "*v1.PodDisruptionBudget/byoc-control-plane",
				"*v1.Service/byoc-janitor", "*v1.Deployment/byoc-janitor", "*v1.PodDisruptionBudget/byoc-janitor",
			},
		},
		{
			name:                "all optional resources in apply order",
			indexerAutoscaling:  &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			searcherAutoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			readOnlyMetastore:   &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			compactor:           &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{}},
			want: []string{
				"*v1.ConfigMap/byoc", "*v1.ServiceAccount/byoc", "*v1.Service/byoc-headless",
				"*v1.Service/byoc-metastore", "*v1.Deployment/byoc-metastore", "*v1.PodDisruptionBudget/byoc-metastore",
				"*v1.Service/byoc-indexer", "*v1.StatefulSet/byoc-indexer", "*v2.HorizontalPodAutoscaler/byoc-indexer", "*v1.PodDisruptionBudget/byoc-indexer",
				"*v1.Service/byoc-searcher", "*v1.StatefulSet/byoc-searcher", "*v2.HorizontalPodAutoscaler/byoc-searcher", "*v1.PodDisruptionBudget/byoc-searcher",
				"*v1.Service/byoc-control-plane", "*v1.Deployment/byoc-control-plane", "*v1.PodDisruptionBudget/byoc-control-plane",
				"*v1.Service/byoc-janitor", "*v1.Deployment/byoc-janitor", "*v1.PodDisruptionBudget/byoc-janitor",
				"*v1.Service/byoc-read-only-metastore", "*v1.Deployment/byoc-read-only-metastore", "*v1.PodDisruptionBudget/byoc-read-only-metastore",
				"*v1.Service/byoc-compactor", "*v1.Deployment/byoc-compactor", "*v2.HorizontalPodAutoscaler/byoc-compactor", "*v1.PodDisruptionBudget/byoc-compactor",
			},
		},
		{
			name:         "existing service account and disabled budgets",
			identity:     &datadoghqv1alpha1.DatadogBYOCClusterIdentitySpec{ServiceAccountName: ptr.To("existing")},
			globalBudget: &datadoghqv1alpha1.DatadogBYOCClusterPodDisruptionBudgetSpec{},
			want: []string{
				"*v1.ConfigMap/byoc", "*v1.Service/byoc-headless",
				"*v1.Service/byoc-metastore", "*v1.Deployment/byoc-metastore",
				"*v1.Service/byoc-indexer", "*v1.StatefulSet/byoc-indexer",
				"*v1.Service/byoc-searcher", "*v1.StatefulSet/byoc-searcher",
				"*v1.Service/byoc-control-plane", "*v1.Deployment/byoc-control-plane",
				"*v1.Service/byoc-janitor", "*v1.Deployment/byoc-janitor",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Identity = tt.identity
			cluster.Spec.Global.PodDisruptionBudget = tt.globalBudget
			cluster.Spec.Components.Indexer.Autoscaling = tt.indexerAutoscaling
			cluster.Spec.Components.Searcher.Autoscaling = tt.searcherAutoscaling
			cluster.Spec.Components.ReadOnlyMetastore = tt.readOnlyMetastore
			cluster.Spec.Components.Compactor = tt.compactor
			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}

			objects := resources.Objects()
			var got []string
			for _, object := range objects {
				got = append(got, fmt.Sprintf("%T/%s", object, object.GetName()))
				if object.GetNamespace() != cluster.Namespace {
					t.Errorf("%T %s namespace = %q, want %q", object, object.GetName(), object.GetNamespace(), cluster.Namespace)
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Objects() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestResources_ObsoleteObjects(t *testing.T) {
	metadata := func(component string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: "byoc-" + component, Namespace: "testing"}
	}
	tests := []struct {
		name                string
		identity            *datadoghqv1alpha1.DatadogBYOCClusterIdentitySpec
		globalBudget        *datadoghqv1alpha1.DatadogBYOCClusterPodDisruptionBudgetSpec
		indexerBudget       *datadoghqv1alpha1.DatadogBYOCClusterPodDisruptionBudgetSpec
		indexerAutoscaling  *datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec
		searcherAutoscaling *datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec
		readOnlyMetastore   *datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec
		compactor           *datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec
		want                []client.Object
	}{
		{
			name: "disabled components and autoscaling",
			want: []client.Object{
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("indexer")},
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("searcher")},
				&corev1.Service{ObjectMeta: metadata("read-only-metastore")},
				&appsv1.Deployment{ObjectMeta: metadata("read-only-metastore")},
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("read-only-metastore")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("read-only-metastore")},
				&corev1.Service{ObjectMeta: metadata("compactor")},
				&appsv1.Deployment{ObjectMeta: metadata("compactor")},
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("compactor")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("compactor")},
			},
		},
		{
			name:                "all optional resources enabled",
			indexerAutoscaling:  &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			searcherAutoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			readOnlyMetastore:   &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			compactor:           &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{}},
		},
		{
			name:               "retain read-only metastore and indexer autoscaling",
			indexerAutoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			readOnlyMetastore:  &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			want: []client.Object{
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("searcher")},
				&corev1.Service{ObjectMeta: metadata("compactor")},
				&appsv1.Deployment{ObjectMeta: metadata("compactor")},
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("compactor")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("compactor")},
			},
		},
		{
			name:                "retain compactor and searcher autoscaling",
			searcherAutoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			compactor:           &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{},
			want: []client.Object{
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("indexer")},
				&corev1.Service{ObjectMeta: metadata("read-only-metastore")},
				&appsv1.Deployment{ObjectMeta: metadata("read-only-metastore")},
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("read-only-metastore")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("read-only-metastore")},
				&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata("compactor")},
			},
		},
		{
			name:                "disable budgets for enabled components",
			globalBudget:        &datadoghqv1alpha1.DatadogBYOCClusterPodDisruptionBudgetSpec{},
			indexerAutoscaling:  &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			searcherAutoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			readOnlyMetastore:   &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			compactor:           &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{}},
			want: []client.Object{
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("metastore")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("indexer")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("searcher")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("control-plane")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("janitor")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("read-only-metastore")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("compactor")},
			},
		},
		{
			name:                "retain component budget overrides",
			globalBudget:        &datadoghqv1alpha1.DatadogBYOCClusterPodDisruptionBudgetSpec{},
			indexerBudget:       &datadoghqv1alpha1.DatadogBYOCClusterPodDisruptionBudgetSpec{MaxUnavailable: ptr.To(intstr.FromInt32(1))},
			indexerAutoscaling:  &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			searcherAutoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			readOnlyMetastore:   &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			compactor: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodDisruptionBudget: &datadoghqv1alpha1.DatadogBYOCClusterPodDisruptionBudgetSpec{MaxUnavailable: ptr.To(intstr.FromInt32(1))},
				},
				Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			},
			want: []client.Object{
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("metastore")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("searcher")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("control-plane")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("janitor")},
				&policyv1.PodDisruptionBudget{ObjectMeta: metadata("read-only-metastore")},
			},
		},
		{
			name:                "existing ServiceAccount replaces the managed one",
			identity:            &datadoghqv1alpha1.DatadogBYOCClusterIdentitySpec{ServiceAccountName: ptr.To("existing")},
			indexerAutoscaling:  &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			searcherAutoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			readOnlyMetastore:   &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			compactor:           &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{}},
			want: []client.Object{
				&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "byoc", Namespace: "testing"}},
			},
		},
		{
			name:                "existing ServiceAccount named after the cluster",
			identity:            &datadoghqv1alpha1.DatadogBYOCClusterIdentitySpec{ServiceAccountName: ptr.To("byoc")},
			indexerAutoscaling:  &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			searcherAutoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			readOnlyMetastore:   &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			compactor:           &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Identity = tt.identity
			cluster.Spec.Global.PodDisruptionBudget = tt.globalBudget
			cluster.Spec.Components.Indexer.PodDisruptionBudget = tt.indexerBudget
			cluster.Spec.Components.Indexer.Autoscaling = tt.indexerAutoscaling
			cluster.Spec.Components.Searcher.Autoscaling = tt.searcherAutoscaling
			cluster.Spec.Components.ReadOnlyMetastore = tt.readOnlyMetastore
			cluster.Spec.Components.Compactor = tt.compactor
			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want, resources.ObsoleteObjects()); diff != "" {
				t.Errorf("ObsoleteObjects() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_ConfigMap(t *testing.T) {
	type nodeConfigValues struct {
		clusterID string
		indexer   map[string]any
		ingestAPI map[string]any
		searcher  map[string]any
		cloudprem map[string]any
		metastore map[string]any
	}
	capacity := func(value any) map[string]any {
		return map[string]any{"capacity": value}
	}
	defaultIndexer := map[string]any{
		"split_store_max_num_bytes":  17394617550,
		"split_store_max_num_splits": 10000,
	}
	defaultIngestAPI := map[string]any{
		"max_queue_disk_usage":   int64(5153960754),
		"max_queue_memory_usage": int64(2576980377),
	}
	defaultSearcher := map[string]any{
		"aggregation_memory_limit":          "500M",
		"fast_field_cache":                  capacity(int64(6500000000)),
		"max_num_concurrent_split_searches": 50,
		"partial_request_cache":             capacity(int64(250000000)),
		"split_footer_cache":                capacity(int64(500000000)),
	}
	defaultCloudPrem := map[string]any{
		"mtls_header":              "X-Amzn-Mtls-Clientcert",
		"create_dd_logs_index":     true,
		"create_dd_metrics_index":  false,
		"create_dd_sketches_index": false,
		"create_dd_traces_index":   false,
	}
	defaultMetastore := map[string]any{"postgres": map[string]any{"min_connections": 10, "max_connections": 50}}
	wantConfigMap := func(values nodeConfigValues) *corev1.ConfigMap {
		config := map[string]any{
			"version":                 0.8,
			"cluster_id":              values.clusterID,
			"listen_address":          "0.0.0.0",
			"gossip_listen_port":      7282,
			"gossip_protocol_version": 1,
			"cloudprem_listen_port":   7283,
			"data_dir":                "/quickwit/qwdata",
			"grpc":                    map[string]any{"keep_alive": map[string]any{"interval": "30s", "timeout": "10s"}},
			"health":                  map[string]any{"listen_port": 7284},
			"cloudprem":               values.cloudprem,
			"docs_clustering": []any{
				map[string]any{"fingerprint": []any{
					map[string]any{"kind": "raw", "path": "source"},
					map[string]any{"kind": "raw", "path": "service"},
				}},
				map[string]any{"fingerprint": []any{map[string]any{"kind": "raw", "path": "status"}}},
				map[string]any{"fingerprint": []any{map[string]any{"kind": "tokenized", "path": "message"}}},
			},
			"indexer":    values.indexer,
			"ingest_api": values.ingestAPI,
			"metastore":  values.metastore,
			"searcher":   values.searcher,
		}
		nodeConfig, err := yaml.Marshal(config)
		if err != nil {
			t.Fatalf("encode expected node config: %v", err)
		}
		return &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "byoc",
				Namespace: "testing",
				Labels: map[string]string{
					"app.kubernetes.io/name":       "cloudprem",
					"app.kubernetes.io/instance":   "byoc",
					"app.kubernetes.io/managed-by": "datadog-operator",
					"team":                         "search",
				},
				Annotations: map[string]string{"example.com/owner": "operator"},
			},
			Data: map[string]string{nodeConfigFileName: strings.TrimSuffix(string(nodeConfig), "\n")},
		}
	}

	tests := []struct {
		name        string
		clusterFunc func(*datadoghqv1alpha1.DatadogBYOCCluster)
		want        nodeConfigValues
	}{
		{
			name:        "default",
			clusterFunc: func(*datadoghqv1alpha1.DatadogBYOCCluster) {},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   defaultIndexer,
				ingestAPI: defaultIngestAPI,
				metastore: defaultMetastore,
				searcher:  defaultSearcher,
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "with node config override",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.NodeConfigOverrides = &runtime.RawExtension{Raw: []byte(`searcher:
  aggregation_memory_limit: 1G
  fast_field_cache_capacity: 2G
ingest_api:
  max_queue_memory_usage: 1GiB`)}
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   defaultIndexer,
				ingestAPI: map[string]any{"max_queue_disk_usage": int64(5153960754), "max_queue_memory_usage": "1GiB"},
				metastore: defaultMetastore,
				searcher: map[string]any{
					"aggregation_memory_limit":          "1G",
					"fast_field_cache_capacity":         "2G",
					"max_num_concurrent_split_searches": 50,
					"partial_request_cache":             capacity(int64(250000000)),
					"split_footer_cache":                capacity(int64(500000000)),
				},
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "with cache node config overrides",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.NodeConfigOverrides = &runtime.RawExtension{Raw: []byte(`searcher:
  fast_field_cache:
    capacity: 280G
    policy: s3-fifo
  partial_request_cache: 40G
  split_footer_cache:
    policy: s3-fifo`)}
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   defaultIndexer,
				ingestAPI: defaultIngestAPI,
				metastore: defaultMetastore,
				searcher: map[string]any{
					"aggregation_memory_limit":          "500M",
					"fast_field_cache":                  map[string]any{"capacity": "280G", "policy": "s3-fifo"},
					"max_num_concurrent_split_searches": 50,
					"partial_request_cache":             "40G",
					"split_footer_cache":                map[string]any{"capacity": int64(500000000), "policy": "s3-fifo"},
				},
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "with cluster ID node config override",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.NodeConfigOverrides = &runtime.RawExtension{Raw: []byte(`cluster_id: search`)}
			},
			want: nodeConfigValues{
				clusterID: "search",
				indexer:   defaultIndexer,
				ingestAPI: defaultIngestAPI,
				metastore: defaultMetastore,
				searcher:  defaultSearcher,
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "with metastore connections node config override",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.NodeConfigOverrides = &runtime.RawExtension{Raw: []byte(`metastore:
  postgres:
    max_connections: 30`)}
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   defaultIndexer,
				ingestAPI: defaultIngestAPI,
				metastore: map[string]any{"postgres": map[string]any{"min_connections": 10, "max_connections": 30}},
				searcher:  defaultSearcher,
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "with metastore connections node config override under alias",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.NodeConfigOverrides = &runtime.RawExtension{Raw: []byte(`metastore:
  postgres:
    max_num_connections: 30`)}
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   defaultIndexer,
				ingestAPI: defaultIngestAPI,
				metastore: map[string]any{"postgres": map[string]any{"min_connections": 10, "max_num_connections": 30}},
				searcher:  defaultSearcher,
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "Helm large pod size",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Components.Indexer.Resources = testPomskyResources("1600m", "5700Mi")
				cluster.Spec.Components.Searcher.Resources = testPomskyResources("1600m", "5700Mi")
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   map[string]any{"split_store_max_num_bytes": 20830591386, "split_store_max_num_splits": 10000},
				ingestAPI: map[string]any{"max_queue_disk_usage": int64(1717986918), "max_queue_memory_usage": int64(858993459)},
				metastore: defaultMetastore,
				searcher: map[string]any{
					"aggregation_memory_limit":          "500M",
					"fast_field_cache":                  capacity(int64(2031250000)),
					"max_num_concurrent_split_searches": 16,
					"partial_request_cache":             capacity(int64(78125000)),
					"split_footer_cache":                capacity(int64(156250000)),
				},
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "Helm 4xlarge pod size",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Components.Indexer.Resources = testPomskyResources("15600m", "59300Mi")
				cluster.Spec.Components.Searcher.Resources = testPomskyResources("15600m", "59300Mi")
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   map[string]any{"split_store_max_num_bytes": 0, "split_store_max_num_splits": 10000},
				ingestAPI: map[string]any{"max_queue_disk_usage": int64(46385646796), "max_queue_memory_usage": int64(23192823398)},
				metastore: defaultMetastore,
				searcher: map[string]any{
					"aggregation_memory_limit":          "500M",
					"fast_field_cache":                  capacity(int64(23156250000)),
					"max_num_concurrent_split_searches": 179,
					"partial_request_cache":             capacity(int64(890625000)),
					"split_footer_cache":                capacity(int64(1781250000)),
				},
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "between Helm pod sizes",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Components.Indexer.Resources = testPomskyResources("6", "24Gi")
				cluster.Spec.Components.Searcher.Resources = testPomskyResources("2", "10752Mi")
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   map[string]any{"split_store_max_num_bytes": 12748283284, "split_store_max_num_splits": 10000},
				ingestAPI: map[string]any{"max_queue_disk_usage": int64(9800295020), "max_queue_memory_usage": int64(4900147510)},
				metastore: defaultMetastore,
				searcher: map[string]any{
					"aggregation_memory_limit":          "500M",
					"fast_field_cache":                  capacity(int64(4062500000)),
					"max_num_concurrent_split_searches": 32,
					"partial_request_cache":             capacity(int64(156250000)),
					"split_footer_cache":                capacity(int64(312500000)),
				},
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "small pods",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Components.Indexer.Resources = testPomskyResources("500m", "2Gi")
				cluster.Spec.Components.Searcher.Resources = testPomskyResources("500m", "512Mi")
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   map[string]any{"split_store_max_num_bytes": 21975915998, "split_store_max_num_splits": 10000},
				ingestAPI: map[string]any{"max_queue_disk_usage": int64(572662306), "max_queue_memory_usage": int64(286331153)},
				metastore: defaultMetastore,
				searcher: map[string]any{
					"aggregation_memory_limit":          "500M",
					"fast_field_cache":                  capacity(int64(203125000)),
					"max_num_concurrent_split_searches": 2,
					"partial_request_cache":             capacity(int64(7812500)),
					"split_footer_cache":                capacity(int64(15625000)),
				},
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "indexer CPU limit without request",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Components.Indexer.Resources = &corev1.ResourceRequirements{
					Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1600m"), corev1.ResourceMemory: resource.MustParse("5700Mi")},
				}
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   map[string]any{"split_store_max_num_bytes": 20830591386, "split_store_max_num_splits": 10000},
				ingestAPI: map[string]any{"max_queue_disk_usage": int64(1717986918), "max_queue_memory_usage": int64(858993459)},
				metastore: defaultMetastore,
				searcher:  defaultSearcher,
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "indexer with many cores and little memory",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Components.Indexer.Resources = testPomskyResources("16", "8Gi")
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   map[string]any{"split_store_max_num_bytes": 15676630632, "split_store_max_num_splits": 10000},
				ingestAPI: map[string]any{"max_queue_disk_usage": int64(6871947672), "max_queue_memory_usage": int64(3435973836)},
				metastore: defaultMetastore,
				searcher:  defaultSearcher,
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "logs signal",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Signal = ptr.To(datadoghqv1alpha1.DatadogBYOCClusterSignalLogs)
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   defaultIndexer,
				ingestAPI: defaultIngestAPI,
				metastore: defaultMetastore,
				searcher:  defaultSearcher,
				cloudprem: defaultCloudPrem,
			},
		},
		{
			name: "traces signal",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Signal = ptr.To(datadoghqv1alpha1.DatadogBYOCClusterSignalTraces)
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   defaultIndexer,
				ingestAPI: defaultIngestAPI,
				metastore: defaultMetastore,
				searcher:  defaultSearcher,
				cloudprem: map[string]any{
					"mtls_header":              "X-Amzn-Mtls-Clientcert",
					"create_dd_logs_index":     false,
					"create_dd_metrics_index":  false,
					"create_dd_sketches_index": false,
					"create_dd_traces_index":   true,
				},
			},
		},
		{
			name: "traces signal with node config override",
			clusterFunc: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Signal = ptr.To(datadoghqv1alpha1.DatadogBYOCClusterSignalTraces)
				cluster.Spec.NodeConfigOverrides = &runtime.RawExtension{Raw: []byte(`cloudprem:
  create_datadog_index: true`)}
			},
			want: nodeConfigValues{
				clusterID: "testing-byoc",
				indexer:   defaultIndexer,
				ingestAPI: defaultIngestAPI,
				metastore: defaultMetastore,
				searcher:  defaultSearcher,
				cloudprem: map[string]any{
					"mtls_header":              "X-Amzn-Mtls-Clientcert",
					"create_datadog_index":     true,
					"create_dd_metrics_index":  false,
					"create_dd_sketches_index": false,
					"create_dd_traces_index":   true,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			tt.clusterFunc(cluster)
			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(wantConfigMap(tt.want), resources.configMap); diff != "" {
				t.Errorf("configMap mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_HeadlessService(t *testing.T) {
	cluster := testCluster()
	want := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "byoc-headless",
			Namespace: "testing",
			Labels: map[string]string{
				"app.kubernetes.io/name":       "cloudprem",
				"app.kubernetes.io/instance":   "byoc",
				"app.kubernetes.io/managed-by": "datadog-operator",
				"team":                         "search",
			},
			Annotations: map[string]string{"example.com/owner": "operator"},
		},
		Spec: corev1.ServiceSpec{
			Type:                     corev1.ServiceTypeClusterIP,
			ClusterIP:                corev1.ClusterIPNone,
			PublishNotReadyAddresses: true,
			Selector: map[string]string{
				"app.kubernetes.io/name":     "cloudprem",
				"app.kubernetes.io/instance": "byoc",
			},
			Ports: []corev1.ServicePort{
				{Name: "tcp-http", Port: 7280, Protocol: corev1.ProtocolTCP},
				{Name: "tcp-grpc", Port: 7281, Protocol: corev1.ProtocolTCP},
				{Name: "udp", Port: 7282, Protocol: corev1.ProtocolUDP},
				{Name: "tcp-cloudprem", Port: 7283, Protocol: corev1.ProtocolTCP},
				{Name: "tcp-health", Port: 7284, Protocol: corev1.ProtocolTCP},
			},
		},
	}

	resources, err := buildResources(cluster, testImages())
	if err != nil {
		t.Fatalf("BuildResources() unexpected error: %v", err)
	}
	if diff := cmp.Diff(want, resources.headlessService); diff != "" {
		t.Errorf("headlessService mismatch (-want +got):\n%s", diff)
	}
}

func TestBuildResources_ServiceAccount(t *testing.T) {
	tests := []struct {
		name     string
		identity *datadoghqv1alpha1.DatadogBYOCClusterIdentitySpec
		provider *datadoghqv1alpha1.DatadogBYOCClusterProviderSpec
		want     *corev1.ServiceAccount
	}{
		{
			name: "defaults",
			want: &corev1.ServiceAccount{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "byoc",
					Namespace: "testing",
					Labels: map[string]string{
						"app.kubernetes.io/name":       "cloudprem",
						"app.kubernetes.io/instance":   "byoc",
						"app.kubernetes.io/managed-by": "datadog-operator",
						"team":                         "search",
					},
					Annotations: map[string]string{"example.com/owner": "operator"},
				},
				AutomountServiceAccountToken: ptr.To(false),
			},
		},
		{
			name:     "custom identity and IRSA",
			identity: &datadoghqv1alpha1.DatadogBYOCClusterIdentitySpec{ServiceAccountName: ptr.To("custom")},
			provider: &datadoghqv1alpha1.DatadogBYOCClusterProviderSpec{AWS: &datadoghqv1alpha1.DatadogBYOCClusterAWSSpec{
				IRSARoleARN: ptr.To("arn:aws:iam::123456789012:role/byoc"),
			}},
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Identity = tt.identity
			cluster.Spec.Provider = tt.provider

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want, resources.serviceAccount); diff != "" {
				t.Errorf("serviceAccount mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_Environment(t *testing.T) {
	tests := []struct {
		name    string
		input   func(*datadoghqv1alpha1.DatadogBYOCCluster)
		wantEnv []corev1.EnvVar
	}{
		{
			name: "AWS provider without region",
			input: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Provider = &datadoghqv1alpha1.DatadogBYOCClusterProviderSpec{
					AWS: &datadoghqv1alpha1.DatadogBYOCClusterAWSSpec{},
				}
			},
		},
		{
			name: "AWS provider with region",
			input: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Provider = &datadoghqv1alpha1.DatadogBYOCClusterProviderSpec{AWS: &datadoghqv1alpha1.DatadogBYOCClusterAWSSpec{
					Region: ptr.To("eu-west-1"),
				}}
			},
			wantEnv: []corev1.EnvVar{{Name: "AWS_REGION", Value: "eu-west-1"}},
		},
		{
			name: "global environment overrides AWS provider region",
			input: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Provider = &datadoghqv1alpha1.DatadogBYOCClusterProviderSpec{AWS: &datadoghqv1alpha1.DatadogBYOCClusterAWSSpec{
					Region: ptr.To("eu-west-1"),
				}}
				cluster.Spec.Global.Env = []corev1.EnvVar{{Name: "AWS_REGION", Value: "us-east-1"}}
			},
			wantEnv: []corev1.EnvVar{{Name: "AWS_REGION", Value: "us-east-1"}},
		},
		{
			name: "component environment overrides AWS provider region",
			input: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Provider = &datadoghqv1alpha1.DatadogBYOCClusterProviderSpec{AWS: &datadoghqv1alpha1.DatadogBYOCClusterAWSSpec{
					Region: ptr.To("eu-west-1"),
				}}
				cluster.Spec.Global.Env = []corev1.EnvVar{{Name: "AWS_REGION", Value: "us-east-1"}}
				cluster.Spec.Components.Metastore.Env = []corev1.EnvVar{{Name: "AWS_REGION", Value: "ap-northeast-1"}}
			},
			wantEnv: []corev1.EnvVar{{Name: "AWS_REGION", Value: "ap-northeast-1"}},
		},
		{
			name: "global and component environment variables",
			input: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.Global.Env = []corev1.EnvVar{
					{Name: "SHARED_SETTING", Value: "global"},
					{Name: "GLOBAL_SETTING", Value: "global"},
				}
				cluster.Spec.Components.Metastore.Env = []corev1.EnvVar{
					{Name: "SHARED_SETTING", Value: "component"},
					{Name: "COMPONENT_SETTING", Value: "component"},
				}
			},
			wantEnv: []corev1.EnvVar{
				{Name: "SHARED_SETTING", Value: "component"},
				{Name: "GLOBAL_SETTING", Value: "global"},
				{Name: "COMPONENT_SETTING", Value: "component"},
			},
		},
		{
			name: "cluster ID of the node configuration",
			input: func(cluster *datadoghqv1alpha1.DatadogBYOCCluster) {
				cluster.Spec.NodeConfigOverrides = &runtime.RawExtension{Raw: []byte(`cluster_id: search`)}
			},
			wantEnv: []corev1.EnvVar{{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: "cluster_id=search,node_id=$(QW_NODE_ID),kube_node=$(KUBERNETES_NODE_NAME),component=$(KUBERNETES_COMPONENT),operator.version=" + version.Version}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			tt.input(cluster)

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}

			want := wantDefaultEnvironment(tt.wantEnv)
			got := resources.Component(MetastoreComponentName).Deployment.Spec.Template.Spec.Containers[0].Env
			sortEnv := cmpopts.SortSlices(func(a, b corev1.EnvVar) bool { return a.Name < b.Name })
			if diff := cmp.Diff(want, got, sortEnv); diff != "" {
				t.Errorf("environment mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_Indexer(t *testing.T) {
	wantDefault := func() *ComponentResources {
		want := wantDefaultStatefulSet(wantStatefulSetOptions{
			component:         "indexer",
			configVolumeMount: corev1.VolumeMount{Name: "config", MountPath: "/quickwit/"},
			additionalEnv: []corev1.EnvVar{
				{Name: "QW_INGEST_DECOMMISSION_TIMEOUT", Value: "270s"},
				{Name: "QW_ENABLE_IN_MEMORY_INDEXING", Value: "true"},
				{Name: "QW_INDEXING_MAX_WRITE_THROUGHPUT", Value: "50MiB"},
			},
			resources: corev1.ResourceRequirements{
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("16Gi")},
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("16Gi")},
			},
			terminationGracePeriodSeconds: ptr.To[int64](300),
		})
		want.StatefulSet.Spec.Template.Spec.Volumes = want.StatefulSet.Spec.Template.Spec.Volumes[:1]
		want.StatefulSet.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{
			ObjectMeta: metav1.ObjectMeta{Name: "data"},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("30Gi")},
				},
			},
		}}
		return want
	}

	tests := []struct {
		name    string
		indexer *datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec
		want    func() *ComponentResources
	}{
		{
			name:    "defaults",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
			want:    wantDefault,
		},
		{
			name: "autoscaling",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			},
			want: func() *ComponentResources {
				want := wantDefault()
				want.StatefulSet.Spec.Replicas = nil
				want.HPA = wantAutoscaling(wantAutoscalingOptions{
					component:          "indexer",
					kind:               "StatefulSet",
					minReplicas:        2,
					averageUtilization: 70,
					behavior:           wantIndexerBehavior(),
				})
				return want
			},
		},
		{
			name: "volume claim template",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
						TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
						Metadata: datadoghqv1alpha1.DatadogBYOCClusterEmbeddedObjectMetadata{
							Labels:      map[string]string{"storage": "indexer"},
							Annotations: map[string]string{"example.com/storage": "indexer"},
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
							StorageClassName: ptr.To("gp3"),
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("100Gi")},
							},
						},
					},
				},
			},
			want: func() *ComponentResources {
				want := wantDefault()
				want.StatefulSet.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
					ObjectMeta: metav1.ObjectMeta{
						Name:        "data",
						Labels:      map[string]string{"storage": "indexer"},
						Annotations: map[string]string{"example.com/storage": "indexer"},
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						StorageClassName: ptr.To("gp3"),
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("100Gi")},
						},
					},
				}}
				return want
			},
		},
		{
			name: "empty dir",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{EmptyDir: &corev1.EmptyDirVolumeSource{}},
			},
			want: func() *ComponentResources {
				want := wantDefault()
				want.StatefulSet.Spec.VolumeClaimTemplates = nil
				want.StatefulSet.Spec.Template.Spec.Volumes = append(want.StatefulSet.Spec.Template.Spec.Volumes, corev1.Volume{Name: "data", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
				return want
			},
		},
		{
			name: "volume claim template metadata with defaults",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
						Metadata: datadoghqv1alpha1.DatadogBYOCClusterEmbeddedObjectMetadata{
							Annotations: map[string]string{"example.com/defaulted": "true"},
						},
					},
				},
			},
			want: func() *ComponentResources {
				want := wantDefault()
				want.StatefulSet.Spec.VolumeClaimTemplates[0].Annotations = map[string]string{"example.com/defaulted": "true"}
				return want
			},
		},
		{
			name: "pod management policy",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				PodManagementPolicy: ptr.To(appsv1.OrderedReadyPodManagement),
			},
			want: func() *ComponentResources {
				want := wantDefault()
				want.StatefulSet.Spec.PodManagementPolicy = appsv1.OrderedReadyPodManagement
				return want
			},
		},
		{
			name: "service",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					Service: &datadoghqv1alpha1.DatadogBYOCClusterServiceSpec{
						Type:                corev1.ServiceTypeLoadBalancer,
						TrafficDistribution: ptr.To(corev1.ServiceTrafficDistributionPreferSameZone),
					},
				},
			},
			want: func() *ComponentResources {
				want := wantDefault()
				want.Service.Spec.Type = corev1.ServiceTypeLoadBalancer
				want.Service.Spec.TrafficDistribution = ptr.To(corev1.ServiceTrafficDistributionPreferSameZone)
				return want
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.Indexer = tt.indexer

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want(), resources.Component(IndexerComponentName), ignoreConfigChecksum); diff != "" {
				t.Errorf("indexer mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_IndexerMaxWriteThroughput(t *testing.T) {
	tests := []struct {
		name      string
		resources *corev1.ResourceRequirements
		want      []corev1.EnvVar
	}{
		{
			name:      "whole cores",
			resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")}},
			want:      []corev1.EnvVar{{Name: "QW_INDEXING_MAX_WRITE_THROUGHPUT", Value: "25MiB"}},
		},
		{
			name:      "rounds the cores up",
			resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2600m")}},
			want:      []corev1.EnvVar{{Name: "QW_INDEXING_MAX_WRITE_THROUGHPUT", Value: "37.5MiB"}},
		},
		{
			name: "prefers the request over the limit",
			resources: &corev1.ResourceRequirements{
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("16")},
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("15600m")},
			},
			want: []corev1.EnvVar{{Name: "QW_INDEXING_MAX_WRITE_THROUGHPUT", Value: "200MiB"}},
		},
		{
			name:      "falls back to the limit",
			resources: &corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("32")}},
			want:      []corev1.EnvVar{{Name: "QW_INDEXING_MAX_WRITE_THROUGHPUT", Value: "400MiB"}},
		},
		{
			name:      "no CPU",
			resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("16Gi")}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.Indexer = &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{Resources: tt.resources},
			}

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			env := resources.Component(IndexerComponentName).StatefulSet.Spec.Template.Spec.Containers[0].Env
			got := slices.DeleteFunc(slices.Clone(env), func(e corev1.EnvVar) bool { return e.Name != "QW_INDEXING_MAX_WRITE_THROUGHPUT" })
			if diff := cmp.Diff(tt.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("QW_INDEXING_MAX_WRITE_THROUGHPUT mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_Searcher(t *testing.T) {
	wantDefault := func() *ComponentResources {
		return wantDefaultStatefulSet(wantStatefulSetOptions{
			component:     "searcher",
			additionalEnv: []corev1.EnvVar{{Name: "QW_DISABLE_LOAD_ESTIMATION", Value: "true"}},
			additionalServicePorts: []corev1.ServicePort{{
				Name:       "cloudprem",
				Port:       7283,
				Protocol:   corev1.ProtocolTCP,
				TargetPort: intstr.FromString("cloudprem"),
			}},
			configVolumeMount: corev1.VolumeMount{
				Name:      "config",
				MountPath: "/quickwit/node.yaml",
				SubPath:   "node.yaml",
			},
			resources: *testPomskyResources("4", "16Gi"),
		})
	}

	tests := []struct {
		name     string
		searcher *datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec
		want     func() *ComponentResources
	}{
		{
			name:     "defaults",
			searcher: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
			want:     wantDefault,
		},
		{
			name: "autoscaling",
			searcher: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			},
			want: func() *ComponentResources {
				want := wantDefault()
				want.StatefulSet.Spec.Replicas = nil
				want.HPA = wantAutoscaling(wantAutoscalingOptions{
					component:          "searcher",
					kind:               "StatefulSet",
					minReplicas:        2,
					averageUtilization: 50,
					behavior:           wantStabilizationBehavior(60, 300),
				})
				return want
			},
		},
		{
			name: "probes",
			searcher: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					StartupProbe: &corev1.Probe{
						ProbeHandler:     corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health/readyz", Port: intstr.FromString("health")}},
						PeriodSeconds:    5,
						TimeoutSeconds:   3,
						FailureThreshold: 120,
					},
					ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromString("rest")}}},
				},
			},
			want: func() *ComponentResources {
				want := wantDefault()
				container := &want.StatefulSet.Spec.Template.Spec.Containers[0]
				container.StartupProbe = &corev1.Probe{
					ProbeHandler:     corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health/readyz", Port: intstr.FromString("health")}},
					PeriodSeconds:    5,
					TimeoutSeconds:   3,
					FailureThreshold: 120,
				}
				container.ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromString("rest")}}}
				return want
			},
		},
		{
			name: "volume claim template",
			searcher: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
						Spec: corev1.PersistentVolumeClaimSpec{
							AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
							StorageClassName: ptr.To("gp3"),
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("100Gi")},
							},
						},
					},
				},
			},
			want: func() *ComponentResources {
				want := wantDefault()
				want.StatefulSet.Spec.Template.Spec.Volumes = want.StatefulSet.Spec.Template.Spec.Volumes[:1]
				want.StatefulSet.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{
					ObjectMeta: metav1.ObjectMeta{Name: "data"},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						StorageClassName: ptr.To("gp3"),
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("100Gi")},
						},
					},
				}}
				return want
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.Searcher = tt.searcher

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want(), resources.Component(SearcherComponentName), ignoreConfigChecksum); diff != "" {
				t.Errorf("searcher mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_Metastore(t *testing.T) {
	wantDefault := func() *ComponentResources {
		return wantDefaultDeployment(wantDeploymentOptions{
			component: "metastore",
			service:   "metastore",
			replicas:  2,
			resources: wantDefaultDeploymentResources(),
		})
	}

	tests := []struct {
		name      string
		metastore *datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec
		want      func() *ComponentResources
	}{
		{
			name:      "defaults",
			metastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			want:      wantDefault,
		},
		{
			name: "database URI secret",
			metastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{
				Database: &datadoghqv1alpha1.DatadogBYOCClusterDatabaseSpec{
					URISecretRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "metastore-database"},
						Key:                  "uri",
					},
				},
			},
			want: func() *ComponentResources {
				return wantDefaultDeployment(wantDeploymentOptions{
					component: "metastore",
					service:   "metastore",
					replicas:  2,
					resources: wantDefaultDeploymentResources(),
					additionalEnv: []corev1.EnvVar{{
						Name: "QW_METASTORE_URI",
						ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "metastore-database"},
							Key:                  "uri",
						}},
					}},
				})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.Metastore = tt.metastore

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want(), resources.Component(MetastoreComponentName), ignoreConfigChecksum); diff != "" {
				t.Errorf("metastore mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_ControlPlane(t *testing.T) {
	tests := []struct {
		name         string
		controlPlane *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec
		want         func() *ComponentResources
	}{
		{
			name:         "defaults",
			controlPlane: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{},
			want: func() *ComponentResources {
				return wantDefaultDeployment(wantDeploymentOptions{
					component: "control-plane",
					service:   "control_plane",
					replicas:  1,
					strategy:  appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
					resources: wantDefaultDeploymentResources(),
				})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.ControlPlane = tt.controlPlane

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want(), resources.Component(ControlPlaneComponentName), ignoreConfigChecksum); diff != "" {
				t.Errorf("controlPlane mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_Janitor(t *testing.T) {
	tests := []struct {
		name    string
		janitor *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec
		want    func() *ComponentResources
	}{
		{
			name:    "defaults",
			janitor: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{},
			want: func() *ComponentResources {
				return wantDefaultDeployment(wantDeploymentOptions{
					component: "janitor",
					service:   "janitor",
					replicas:  1,
					strategy:  appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
					resources: wantDefaultDeploymentResources(),
				})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.Janitor = tt.janitor

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want(), resources.Component(JanitorComponentName), ignoreConfigChecksum); diff != "" {
				t.Errorf("janitor mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_ReadOnlyMetastore(t *testing.T) {
	tests := []struct {
		name              string
		readOnlyMetastore *datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec
		want              func() *ComponentResources
	}{
		{
			name: "disabled",
			want: func() *ComponentResources {
				return nil
			},
		},
		{
			name:              "defaults",
			readOnlyMetastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
			want: func() *ComponentResources {
				return wantDefaultDeployment(wantDeploymentOptions{
					component: "read-only-metastore",
					service:   "metastore_read_replica",
					replicas:  2,
					resources: wantDefaultDeploymentResources(),
				})
			},
		},
		{
			name: "database URI secret",
			readOnlyMetastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{
				Database: &datadoghqv1alpha1.DatadogBYOCClusterDatabaseSpec{
					URISecretRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "read-only-metastore-database"},
						Key:                  "uri",
					},
				},
			},
			want: func() *ComponentResources {
				return wantDefaultDeployment(wantDeploymentOptions{
					component: "read-only-metastore",
					service:   "metastore_read_replica",
					replicas:  2,
					resources: wantDefaultDeploymentResources(),
					additionalEnv: []corev1.EnvVar{{
						Name: "QW_METASTORE_READ_REPLICA_URI",
						ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "read-only-metastore-database"},
							Key:                  "uri",
						}},
					}},
				})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.ReadOnlyMetastore = tt.readOnlyMetastore

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want(), resources.Component(ReadOnlyMetastoreComponentName), ignoreConfigChecksum); diff != "" {
				t.Errorf("readOnlyMetastore mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_Compactor(t *testing.T) {
	wantDefault := func(terminationGracePeriodSeconds int64, decommissionTimeout string) *ComponentResources {
		return wantDefaultDeployment(wantDeploymentOptions{
			component:                     "compactor",
			service:                       "compactor",
			replicas:                      1,
			resources:                     corev1.ResourceRequirements{},
			terminationGracePeriodSeconds: ptr.To(terminationGracePeriodSeconds),
			additionalEnv: []corev1.EnvVar{
				{Name: "QW_ENABLE_STANDALONE_COMPACTORS", Value: "true"},
				{Name: "QW_COMPACTOR_DECOMMISSION_TIMEOUT", Value: decommissionTimeout},
			},
		})
	}

	tests := []struct {
		name      string
		compactor *datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec
		want      func() *ComponentResources
	}{
		{
			name: "disabled",
			want: func() *ComponentResources {
				return nil
			},
		},
		{
			name:      "defaults",
			compactor: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{},
			want: func() *ComponentResources {
				return wantDefault(300, "270s")
			},
		},
		{
			name: "termination grace period",
			compactor: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					TerminationGracePeriodSeconds: ptr.To[int64](120),
				},
			},
			want: func() *ComponentResources {
				return wantDefault(120, "108s")
			},
		},
		{
			name: "autoscaling",
			compactor: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			},
			want: func() *ComponentResources {
				want := wantDefault(300, "270s")
				want.Deployment.Spec.Replicas = nil
				want.HPA = wantAutoscaling(wantAutoscalingOptions{
					component:          "compactor",
					kind:               "Deployment",
					minReplicas:        1,
					averageUtilization: 75,
					behavior:           wantCompactorBehavior(),
				})
				return want
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.Compactor = tt.compactor

			resources, err := buildResources(cluster, testImages())
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want(), resources.Component(CompactorComponentName), ignoreConfigChecksum); diff != "" {
				t.Errorf("compactor mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildResources_HPATolerance(t *testing.T) {
	withoutTolerance := func(behavior *autoscalingv2.HorizontalPodAutoscalerBehavior) *autoscalingv2.HorizontalPodAutoscalerBehavior {
		behavior.ScaleUp.Tolerance = nil
		behavior.ScaleDown.Tolerance = nil
		return behavior
	}
	searcherBehavior := func() *autoscalingv2.HorizontalPodAutoscalerBehavior {
		return &autoscalingv2.HorizontalPodAutoscalerBehavior{
			ScaleUp:   &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](30), Tolerance: ptr.To(resource.MustParse("50m"))},
			ScaleDown: &autoscalingv2.HPAScalingRules{Tolerance: ptr.To(resource.MustParse("200m"))},
		}
	}

	tests := []struct {
		name          string
		capabilities  Capabilities
		wantIndexer   *autoscalingv2.HorizontalPodAutoscalerBehavior
		wantSearcher  *autoscalingv2.HorizontalPodAutoscalerBehavior
		wantCompactor *autoscalingv2.HorizontalPodAutoscalerBehavior
	}{
		{
			name:          "Kubernetes 1.35+ keeps the tolerance",
			capabilities:  Capabilities{HPATolerance: true},
			wantIndexer:   wantIndexerBehavior(),
			wantSearcher:  searcherBehavior(),
			wantCompactor: wantCompactorBehavior(),
		},
		{
			name:          "Kubernetes before 1.35 drops the tolerance",
			capabilities:  Capabilities{},
			wantIndexer:   withoutTolerance(wantIndexerBehavior()),
			wantSearcher:  withoutTolerance(searcherBehavior()),
			wantCompactor: withoutTolerance(wantCompactorBehavior()),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := testCluster()
			cluster.Spec.Components.Indexer.Autoscaling = &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{}
			cluster.Spec.Components.Searcher.Autoscaling = &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{Behavior: searcherBehavior()}
			cluster.Spec.Components.Compactor = &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			}
			defaulted := byocdefaults.Apply(cluster)
			original := defaulted.DeepCopy()

			resources, err := BuildResources(defaulted, testImages(), tt.capabilities)
			if err != nil {
				t.Fatalf("BuildResources() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.wantIndexer, resources.Component(IndexerComponentName).HPA.Spec.Behavior); diff != "" {
				t.Errorf("indexer HPA behavior mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantSearcher, resources.Component(SearcherComponentName).HPA.Spec.Behavior); diff != "" {
				t.Errorf("searcher HPA behavior mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantCompactor, resources.Component(CompactorComponentName).HPA.Spec.Behavior); diff != "" {
				t.Errorf("compactor HPA behavior mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(original, defaulted); diff != "" {
				t.Errorf("BuildResources() mutated the cluster (-want +got):\n%s", diff)
			}
		})
	}
}

func testCluster() *datadoghqv1alpha1.DatadogBYOCCluster {
	return &datadoghqv1alpha1.DatadogBYOCCluster{
		ObjectMeta: metav1.ObjectMeta{Name: "byoc", Namespace: "testing"},
		Spec: datadoghqv1alpha1.DatadogBYOCClusterSpec{
			Global: datadoghqv1alpha1.DatadogBYOCClusterGlobalSpec{
				Labels:      map[string]string{"team": "search"},
				Annotations: map[string]string{"example.com/owner": "operator"},
			},
			Datadog: &datadoghqv1alpha1.DatadogBYOCClusterDatadogSpec{
				Site:          ptr.To("datadoghq.com"),
				BYOCTelemetry: ptr.To(true),
				DogstatsdServer: &datadoghqv1alpha1.DatadogBYOCClusterDogstatsdServerSpec{
					Port: ptr.To[int32](8125),
				},
			},
			Components: &datadoghqv1alpha1.DatadogBYOCClusterComponentsSpec{
				Metastore:    &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
				Indexer:      &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
				Searcher:     &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
				Pipelines:    []datadoghqv1alpha1.DatadogBYOCClusterPipelineSpec{{Name: "logs"}},
				ControlPlane: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{},
				Janitor:      &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{},
			},
		},
	}
}

func buildResources(cluster *datadoghqv1alpha1.DatadogBYOCCluster, images *byocimage.ResolvedImages) (*Resources, error) {
	return BuildResources(byocdefaults.Apply(cluster), images, Capabilities{HPATolerance: true})
}

func testPomskyResources(cpu, memory string) *corev1.ResourceRequirements {
	return &corev1.ResourceRequirements{
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(memory)},
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)},
	}
}

func testImages() *byocimage.ResolvedImages {
	return &byocimage.ResolvedImages{
		Pomsky: byocimage.ResolvedImage{
			Repository: "registry.example.com/cloudprem",
			Tag:        "v1.2.3",
		},
		ObservabilityPipelinesWorker: byocimage.ResolvedImage{
			Repository: "registry.example.com/observability-pipelines-worker",
			Tag:        "2.10.0",
		},
	}
}

var ignoreConfigChecksum = cmpopts.IgnoreMapEntries(func(key, _ string) bool {
	return key == configChecksumAnnotation
})

func wantDefaultDeploymentResources() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")},
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")},
	}
}

type wantStatefulSetOptions struct {
	component                     string
	additionalServicePorts        []corev1.ServicePort
	configVolumeMount             corev1.VolumeMount
	additionalEnv                 []corev1.EnvVar
	resources                     corev1.ResourceRequirements
	terminationGracePeriodSeconds *int64
}

func wantDefaultStatefulSet(options wantStatefulSetOptions) *ComponentResources {
	workload := wantDefaultWorkload(wantWorkloadOptions{
		component:                     options.component,
		service:                       options.component,
		replicas:                      2,
		additionalServicePorts:        options.additionalServicePorts,
		configVolumeMount:             options.configVolumeMount,
		additionalEnv:                 options.additionalEnv,
		resources:                     options.resources,
		terminationGracePeriodSeconds: options.terminationGracePeriodSeconds,
	})

	return &ComponentResources{
		Service: workload.service,
		StatefulSet: &appsv1.StatefulSet{
			ObjectMeta: workload.metadata,
			Spec: appsv1.StatefulSetSpec{
				Replicas:            workload.replicas,
				ServiceName:         "byoc-headless",
				PodManagementPolicy: appsv1.ParallelPodManagement,
				Selector:            workload.selector,
				Template:            workload.template,
			},
		},
		PodDisruptionBudget: wantDefaultPodDisruptionBudget(workload),
	}
}

type wantDeploymentOptions struct {
	component                     string
	service                       string
	replicas                      int32
	strategy                      appsv1.DeploymentStrategy
	additionalEnv                 []corev1.EnvVar
	resources                     corev1.ResourceRequirements
	terminationGracePeriodSeconds *int64
}

func wantDefaultDeployment(options wantDeploymentOptions) *ComponentResources {
	workload := wantDefaultWorkload(wantWorkloadOptions{
		component:                     options.component,
		service:                       options.service,
		replicas:                      options.replicas,
		configVolumeMount:             corev1.VolumeMount{Name: "config", MountPath: "/quickwit/node.yaml", SubPath: "node.yaml"},
		additionalEnv:                 options.additionalEnv,
		resources:                     options.resources,
		terminationGracePeriodSeconds: options.terminationGracePeriodSeconds,
	})

	return &ComponentResources{
		Service: workload.service,
		Deployment: &appsv1.Deployment{
			ObjectMeta: workload.metadata,
			Spec: appsv1.DeploymentSpec{
				Replicas: workload.replicas,
				Selector: workload.selector,
				Template: workload.template,
				Strategy: options.strategy,
			},
		},
		PodDisruptionBudget: wantDefaultPodDisruptionBudget(workload),
	}
}

type wantWorkloadOptions struct {
	component                     string
	service                       string
	replicas                      int32
	additionalServicePorts        []corev1.ServicePort
	configVolumeMount             corev1.VolumeMount
	additionalEnv                 []corev1.EnvVar
	resources                     corev1.ResourceRequirements
	terminationGracePeriodSeconds *int64
}

type wantWorkload struct {
	service  *corev1.Service
	metadata metav1.ObjectMeta
	replicas *int32
	selector *metav1.LabelSelector
	template corev1.PodTemplateSpec
}

// wantDefaultEnvironment returns the default environment with additional replacing the variables of the same name
// and adding the others.
func wantDefaultEnvironment(additional []corev1.EnvVar) []corev1.EnvVar {
	field := func(fieldPath string) *corev1.EnvVarSource {
		return &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: fieldPath}}
	}
	resourceField := func(resourceName string) *corev1.EnvVarSource {
		return &corev1.EnvVarSource{ResourceFieldRef: &corev1.ResourceFieldSelector{ContainerName: "cloudprem", Resource: resourceName}}
	}
	env := []corev1.EnvVar{
		{Name: "KUBERNETES_NAMESPACE", ValueFrom: field("metadata.namespace")},
		{Name: "KUBERNETES_COMPONENT", ValueFrom: field("metadata.labels['app.kubernetes.io/component']")},
		{Name: "KUBERNETES_POD_NAME", ValueFrom: field("metadata.name")},
		{Name: "KUBERNETES_NODE_NAME", ValueFrom: field("spec.nodeName")},
		{Name: "KUBERNETES_POD_IP", ValueFrom: field("status.podIP")},
		{Name: "KUBERNETES_LIMITS_CPU", ValueFrom: resourceField("limits.cpu")},
		{Name: "KUBERNETES_LIMITS_MEMORY", ValueFrom: resourceField("limits.memory")},
		{Name: "KUBERNETES_REQUESTS_CPU", ValueFrom: resourceField("requests.cpu")},
		{Name: "QW_NUM_CPUS", ValueFrom: resourceField("requests.cpu")},
		{Name: "KUBERNETES_REQUESTS_MEMORY", ValueFrom: resourceField("requests.memory")},
		{Name: "QW_CONFIG", Value: "/quickwit/node.yaml"},
		{Name: "QW_NODE_ID", Value: "$(KUBERNETES_POD_NAME)"},
		{Name: "QW_AVAILABILITY_ZONE", ValueFrom: field("metadata.labels['topology.kubernetes.io/zone']")},
		{Name: "QW_PEER_SEEDS", Value: "byoc-headless"},
		{Name: "QW_ADVERTISE_ADDRESS", Value: "$(KUBERNETES_POD_IP)"},
		{Name: "QW_CLUSTER_ENDPOINT", Value: "http://byoc-metastore.testing.svc.cluster.local:7280"},
		{Name: "CP_DOGSTATSD_SERVER_HOST", ValueFrom: field("status.hostIP")},
		{Name: "CP_DOGSTATSD_SERVER_PORT", Value: "8125"},
		{Name: "CP_ENABLE_REVERSE_CONNECTION", Value: "true"},
		{Name: "CP_MIN_SHARDS", Value: "12"},
		{Name: "DD_SITE", Value: "datadoghq.com"},
		{Name: "QW_ENABLE_OPENTELEMETRY_OTLP_EXPORTER", Value: "true"},
		{Name: "BYOC_TELEMETRY_ENABLED", Value: "true"},
		{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: "cluster_id=testing-byoc,node_id=$(QW_NODE_ID),kube_node=$(KUBERNETES_NODE_NAME),component=$(KUBERNETES_COMPONENT),operator.version=" + version.Version},
		{Name: "OTEL_EXPORTER_OTLP_PROTOCOL", Value: "http/protobuf"},
		{Name: "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", Value: "https://app.datadoghq.com/api/unstable/byoc-telemetry-intake/v1/logs"},
		{Name: "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE", Value: "delta"},
		{Name: "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", Value: "https://app.datadoghq.com/api/unstable/byoc-telemetry-intake/v1/metrics"},
		{Name: "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", Value: "https://app.datadoghq.com/api/unstable/byoc-telemetry-intake/v1/traces"},
		{Name: "OTEL_TRACES_SAMPLER", Value: "parentbased_traceidratio"},
		{Name: "OTEL_TRACES_SAMPLER_ARG", Value: "0.2"},
		{Name: "IMAGE_NAME", Value: "registry.example.com/cloudprem"},
		{Name: "IMAGE_TAG", Value: "v1.2.3"},
	}
	env = controllerutils.MergeEnv(env, additional)
	return append(env,
		corev1.EnvVar{Name: "NO_COLOR", Value: "true"},
		corev1.EnvVar{Name: "QW_DISABLE_INGEST_V1", Value: "true"},
		corev1.EnvVar{Name: "QW_DISABLE_TELEMETRY", Value: "true"},
		corev1.EnvVar{Name: "QW_LOG_FORMAT", Value: "DDG"},
		corev1.EnvVar{Name: "QW_RANDOM_SPLIT_PREFIX", Value: "true"},
		corev1.EnvVar{Name: "QW_ENABLE_LOCALITY_AWARE_SCHEDULING", Value: "true"},
	)
}

func wantDefaultWorkload(options wantWorkloadOptions) wantWorkload {
	selector := map[string]string{
		"app.kubernetes.io/name":      "cloudprem",
		"app.kubernetes.io/instance":  "byoc",
		"app.kubernetes.io/component": options.component,
	}
	labels := map[string]string{
		"app.kubernetes.io/name":       "cloudprem",
		"app.kubernetes.io/instance":   "byoc",
		"app.kubernetes.io/component":  options.component,
		"app.kubernetes.io/managed-by": "datadog-operator",
		"team":                         "search",
	}
	env := wantDefaultEnvironment(options.additionalEnv)
	resourceName := "byoc-" + options.component
	servicePorts := []corev1.ServicePort{
		{Name: "rest", Port: 7280, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromString("rest")},
		{Name: "grpc", Port: 7281, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromString("grpc")},
	}
	servicePorts = append(servicePorts, options.additionalServicePorts...)
	servicePorts = append(servicePorts, corev1.ServicePort{Name: "health", Port: 7284, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromString("health")})

	return wantWorkload{
		service: &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Name:        resourceName,
				Namespace:   "testing",
				Labels:      labels,
				Annotations: map[string]string{"example.com/owner": "operator"},
			},
			Spec: corev1.ServiceSpec{
				Type:     corev1.ServiceTypeClusterIP,
				Selector: selector,
				Ports:    servicePorts,
			},
		},
		metadata: metav1.ObjectMeta{
			Name:        resourceName,
			Namespace:   "testing",
			Labels:      labels,
			Annotations: map[string]string{"example.com/owner": "operator"},
		},
		replicas: ptr.To(options.replicas),
		selector: &metav1.LabelSelector{MatchLabels: selector},
		template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels:      labels,
				Annotations: map[string]string{"example.com/owner": "operator"},
			},
			Spec: corev1.PodSpec{
				ServiceAccountName: "byoc",
				SecurityContext:    &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
				DNSConfig:          &corev1.PodDNSConfig{Options: []corev1.PodDNSConfigOption{{Name: "ndots", Value: ptr.To("1")}}},
				Containers: []corev1.Container{{
					Name:            "cloudprem",
					Image:           "registry.example.com/cloudprem:v1.2.3",
					ImagePullPolicy: corev1.PullIfNotPresent,
					Args:            []string{"run", "--service", options.service},
					Env:             env,
					Ports: []corev1.ContainerPort{
						{Name: "rest", ContainerPort: 7280, Protocol: corev1.ProtocolTCP},
						{Name: "grpc", ContainerPort: 7281, Protocol: corev1.ProtocolTCP},
						{Name: "discovery", ContainerPort: 7282, Protocol: corev1.ProtocolUDP},
						{Name: "cloudprem", ContainerPort: 7283, Protocol: corev1.ProtocolTCP},
						{Name: "health", ContainerPort: 7284, Protocol: corev1.ProtocolTCP},
					},
					Resources: options.resources,
					VolumeMounts: []corev1.VolumeMount{
						options.configVolumeMount,
						{Name: "data", MountPath: "/quickwit/qwdata"},
					},
					StartupProbe: &corev1.Probe{
						ProbeHandler:     corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health/readyz", Port: intstr.FromString("health")}},
						FailureThreshold: 60,
						PeriodSeconds:    5,
					},
					LivenessProbe: &corev1.Probe{
						ProbeHandler:   corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health/livez", Port: intstr.FromString("health")}},
						TimeoutSeconds: 5,
					},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
				}},
				Volumes: []corev1.Volume{
					{
						Name: "config",
						VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: "byoc"},
							Items:                []corev1.KeyToPath{{Key: "node.yaml", Path: "node.yaml"}},
						}},
					},
					{Name: "data", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
				},
				Affinity: &corev1.Affinity{
					PodAntiAffinity: &corev1.PodAntiAffinity{
						PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
							Weight: 100,
							PodAffinityTerm: corev1.PodAffinityTerm{
								LabelSelector: &metav1.LabelSelector{MatchLabels: selector},
								TopologyKey:   corev1.LabelHostname,
							},
						}},
					},
				},
				TerminationGracePeriodSeconds: options.terminationGracePeriodSeconds,
			},
		},
	}
}

func wantDefaultPodDisruptionBudget(workload wantWorkload) *policyv1.PodDisruptionBudget {
	metadata := workload.metadata.DeepCopy()
	return &policyv1.PodDisruptionBudget{
		ObjectMeta: *metadata,
		Spec: policyv1.PodDisruptionBudgetSpec{
			MaxUnavailable: ptr.To(intstr.FromInt32(1)),
			Selector:       workload.selector.DeepCopy(),
		},
	}
}

type wantAutoscalingOptions struct {
	component          string
	kind               string
	minReplicas        int32
	averageUtilization int32
	behavior           *autoscalingv2.HorizontalPodAutoscalerBehavior
}

func wantAutoscaling(options wantAutoscalingOptions) *autoscalingv2.HorizontalPodAutoscaler {
	resourceName := "byoc-" + options.component
	return &autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{
			Name:      resourceName,
			Namespace: "testing",
			Labels: map[string]string{
				"app.kubernetes.io/name":       "cloudprem",
				"app.kubernetes.io/instance":   "byoc",
				"app.kubernetes.io/component":  options.component,
				"app.kubernetes.io/managed-by": "datadog-operator",
				"team":                         "search",
			},
			Annotations: map[string]string{"example.com/owner": "operator"},
		},
		Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: options.kind, Name: resourceName},
			MinReplicas:    ptr.To(options.minReplicas),
			MaxReplicas:    10,
			Metrics: []autoscalingv2.MetricSpec{{
				Type: autoscalingv2.ResourceMetricSourceType,
				Resource: &autoscalingv2.ResourceMetricSource{
					Name:   corev1.ResourceCPU,
					Target: autoscalingv2.MetricTarget{Type: autoscalingv2.UtilizationMetricType, AverageUtilization: ptr.To(options.averageUtilization)},
				},
			}},
			Behavior: options.behavior,
		},
	}
}

// wantIndexerBehavior returns the indexer autoscaling behavior of the CloudPrem Helm chart values on Kubernetes 1.35+.
func wantIndexerBehavior() *autoscalingv2.HorizontalPodAutoscalerBehavior {
	return &autoscalingv2.HorizontalPodAutoscalerBehavior{
		ScaleUp: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: ptr.To[int32](0),
			Tolerance:                  ptr.To(resource.MustParse("0")),
			SelectPolicy:               ptr.To(autoscalingv2.MaxChangePolicySelect),
			Policies: []autoscalingv2.HPAScalingPolicy{
				{Type: autoscalingv2.PercentScalingPolicy, Value: 50, PeriodSeconds: 30},
				{Type: autoscalingv2.PodsScalingPolicy, Value: 4, PeriodSeconds: 30},
			},
		},
		ScaleDown: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: ptr.To[int32](300),
			Tolerance:                  ptr.To(resource.MustParse("100m")),
			SelectPolicy:               ptr.To(autoscalingv2.MaxChangePolicySelect),
			Policies: []autoscalingv2.HPAScalingPolicy{
				{Type: autoscalingv2.PercentScalingPolicy, Value: 25, PeriodSeconds: 60},
				{Type: autoscalingv2.PodsScalingPolicy, Value: 3, PeriodSeconds: 60},
			},
		},
	}
}

// wantCompactorBehavior returns the compactor autoscaling behavior of the CloudPrem Helm chart values on Kubernetes 1.35+.
func wantCompactorBehavior() *autoscalingv2.HorizontalPodAutoscalerBehavior {
	return &autoscalingv2.HorizontalPodAutoscalerBehavior{
		ScaleUp: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: ptr.To[int32](0),
			Tolerance:                  ptr.To(resource.MustParse("0")),
			SelectPolicy:               ptr.To(autoscalingv2.MaxChangePolicySelect),
			Policies:                   []autoscalingv2.HPAScalingPolicy{{Type: autoscalingv2.PercentScalingPolicy, Value: 100, PeriodSeconds: 15}},
		},
		ScaleDown: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: ptr.To[int32](300),
			SelectPolicy:               ptr.To(autoscalingv2.MaxChangePolicySelect),
			Policies:                   []autoscalingv2.HPAScalingPolicy{{Type: autoscalingv2.PercentScalingPolicy, Value: 100, PeriodSeconds: 15}},
		},
	}
}

// wantStabilizationBehavior returns a behavior that only sets the stabilization windows.
func wantStabilizationBehavior(scaleUpWindow, scaleDownWindow int32) *autoscalingv2.HorizontalPodAutoscalerBehavior {
	return &autoscalingv2.HorizontalPodAutoscalerBehavior{
		ScaleUp:   &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To(scaleUpWindow)},
		ScaleDown: &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To(scaleDownWindow)},
	}
}
