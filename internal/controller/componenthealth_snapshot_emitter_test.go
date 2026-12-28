// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package controller

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DataDog/agent-payload/v5/healthplatform"
	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ktypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/metrics"
	"github.com/DataDog/datadog-operator/pkg/componenthealth"
	"github.com/DataDog/datadog-operator/pkg/config"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

func TestAgenthealthURL(t *testing.T) {
	site := "datadoghq.eu"
	customURL := "https://custom.example.com:8443"
	emptySite := ""

	tests := []struct {
		name  string
		creds config.Creds
		want  string
	}{
		{
			name:  "default host when no site",
			creds: config.Creds{},
			want:  "https://agenthealth-intake.datadoghq.com/api/v2/agenthealth",
		},
		{
			name:  "site selects the intake subdomain",
			creds: config.Creds{Site: &site},
			want:  "https://agenthealth-intake.datadoghq.eu/api/v2/agenthealth",
		},
		{
			name:  "empty site falls back to default host",
			creds: config.Creds{Site: &emptySite},
			want:  "https://agenthealth-intake.datadoghq.com/api/v2/agenthealth",
		},
		{
			// DD_URL names the metrics/API endpoint, not the agenthealth intake, so
			// it is deliberately ignored here: the host still derives from the site.
			name:  "url is ignored, site still used",
			creds: config.Creds{URL: &customURL, Site: &site},
			want:  "https://agenthealth-intake.datadoghq.eu/api/v2/agenthealth",
		},
		{
			name:  "url without site falls back to default host",
			creds: config.Creds{URL: &customURL},
			want:  "https://agenthealth-intake.datadoghq.com/api/v2/agenthealth",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, agenthealthURL(tt.creds))
		})
	}
}

func TestBuildHealthReport(t *testing.T) {
	seen := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	issues := []componenthealth.ComponentIssue{
		{
			Component:    constants.DefaultClusterAgentResourceSuffix,
			IssueType:    componenthealth.IssueOOMKilled,
			Severity:     componenthealth.SeverityHigh,
			Namespace:    "datadog",
			AffectedPods: []string{"dca-1", "dca-2"},
			FirstSeen:    seen,
			LastSeen:     seen.Add(time.Minute),
		},
		{
			Component:    constants.DefaultClusterChecksRunnerResourceSuffix,
			IssueType:    componenthealth.IssueImagePullFailure,
			Severity:     componenthealth.SeverityMedium,
			Namespace:    "datadog",
			AffectedPods: []string{"clc-1"},
			FirstSeen:    seen,
			LastSeen:     seen,
		},
	}

	resolvedIssues := []componenthealth.ComponentIssue{
		{
			Component:  constants.DefaultClusterAgentResourceSuffix,
			IssueType:  componenthealth.IssueCrashLooping,
			Severity:   componenthealth.SeverityHigh,
			Namespace:  "datadog",
			FirstSeen:  seen,
			LastSeen:   seen.Add(time.Minute),
			ResolvedAt: seen.Add(2 * time.Minute),
		},
	}

	reports := buildHealthReports(issues, resolvedIssues, "cluster-uid-123", "my-cluster")
	require.Len(t, reports, 2, "one report per resource kind")

	report := reports[0]
	assert.Equal(t, healthReportSchemaVersion, report.SchemaVersion)
	assert.Equal(t, healthReportEventType, report.EventType)
	assert.Equal(t, healthReportService, report.Service)
	assert.NotEmpty(t, report.EmittedAt)
	require.NotNil(t, report.Host)
	assert.Equal(t, "cluster-uid-123", report.Host.Hostname, "host identity is the cluster ID")
	assert.Equal(t, resourceTypeCluster, report.Host.ResourceType, "cluster agent issues are reported under the cluster resource")
	assert.Equal(t, "cluster-uid-123", report.Host.ResourceId)
	require.Len(t, report.Issues, 2, "cluster report carries the cluster-agent issues only")

	ccrReport := reports[1]
	require.NotNil(t, ccrReport.Host)
	assert.Equal(t, resourceTypeCCR, ccrReport.Host.ResourceType, "cluster checks runner issues are reported under the ccr resource")
	assert.Equal(t, "cluster-uid-123", ccrReport.Host.ResourceId)
	require.Len(t, ccrReport.Issues, 1)

	oomID := "datadog/" + constants.DefaultClusterAgentResourceSuffix + "/" + componenthealth.IssueOOMKilled
	oom := report.Issues[oomID]
	require.NotNil(t, oom, "issue keyed by (namespace, component, issue_type)")
	assert.Equal(t, oomID, oom.Id)
	assert.Equal(t, componenthealth.IssueOOMKilled, oom.IssueType)
	assert.Equal(t, healthplatform.IssueSeverity_ISSUE_SEVERITY_HIGH, oom.Severity)
	assert.Equal(t, healthReportSource, oom.Source)
	assert.Contains(t, oom.Description, "dca-1")
	assert.Contains(t, oom.Description, "dca-2")
	assert.ElementsMatch(t, []string{
		"kube_namespace:datadog",
		"component:" + constants.DefaultClusterAgentResourceSuffix,
		"issue_type:" + componenthealth.IssueOOMKilled,
		"cluster_id:cluster-uid-123",
		"kube_cluster_name:my-cluster",
	}, oom.Tags)
	require.NotNil(t, oom.Extra)
	assert.Equal(t, []any{"dca-1", "dca-2"}, oom.Extra.AsMap()[extraAffectedPods])
	require.NotNil(t, oom.Remediation)
	assert.NotEmpty(t, oom.Remediation.Summary)
	require.NotNil(t, oom.PersistedIssue, "active issues carry lifecycle state")
	assert.Equal(t, healthplatform.IssueState_ISSUE_STATE_ACTIVE, oom.PersistedIssue.State)
	assert.NotEmpty(t, oom.PersistedIssue.FirstSeen)
	assert.NotEmpty(t, oom.PersistedIssue.LastSeen)
	assert.Nil(t, oom.PersistedIssue.ResolvedAt, "active issues have no resolved_at")

	clcID := "datadog/" + constants.DefaultClusterChecksRunnerResourceSuffix + "/" + componenthealth.IssueImagePullFailure
	clc := ccrReport.Issues[clcID]
	require.NotNil(t, clc)
	assert.Equal(t, healthplatform.IssueSeverity_ISSUE_SEVERITY_MEDIUM, clc.Severity)

	resolvedID := "datadog/" + constants.DefaultClusterAgentResourceSuffix + "/" + componenthealth.IssueCrashLooping
	resolved := report.Issues[resolvedID]
	require.NotNil(t, resolved, "resolved issue is included in the report")
	require.NotNil(t, resolved.PersistedIssue, "resolved issue carries an explicit lifecycle state")
	assert.Equal(t, healthplatform.IssueState_ISSUE_STATE_RESOLVED, resolved.PersistedIssue.State)
	assert.NotNil(t, resolved.PersistedIssue.ResolvedAt)
	assert.Nil(t, resolved.Extra, "resolved issues carry no extra")
	assert.Contains(t, resolved.Tags, "cluster_id:cluster-uid-123")
}

func TestBuildHealthReports_EmptyStillSendsClusterReport(t *testing.T) {
	reports := buildHealthReports(nil, nil, "cluster-uid", "")
	require.Len(t, reports, 1, "an empty snapshot still sends the cluster liveness report, and no ccr report")
	assert.Equal(t, resourceTypeCluster, reports[0].Host.ResourceType)
	assert.Equal(t, "cluster-uid", reports[0].Host.ResourceId)
	assert.Empty(t, reports[0].Issues)
}

func int32Ptr(v int32) *int32 { return &v }

func TestIssueExtra_PerIssueType(t *testing.T) {
	tests := []struct {
		name  string
		issue componenthealth.ComponentIssue
		want  map[string]any
	}{
		{
			name: "oomkilled",
			issue: componenthealth.ComponentIssue{
				IssueType:    componenthealth.IssueOOMKilled,
				AffectedPods: []string{"dca-1"},
				Occurrences: []componenthealth.DetectedIssue{{
					PodName: "dca-1", Container: "cluster-agent", Reason: "OOMKilled",
					ExitCode: int32Ptr(137), MemoryLimit: "256Mi", MemoryRequest: "128Mi",
				}},
			},
			want: map[string]any{
				"affected_pods": []any{"dca-1"}, "container": "cluster-agent", "reason": "OOMKilled",
				"exit_code": float64(137), "memory_limit": "256Mi", "memory_request": "128Mi",
			},
		},
		{
			name: "crash looping",
			issue: componenthealth.ComponentIssue{
				IssueType:    componenthealth.IssueCrashLooping,
				AffectedPods: []string{"dca-1"},
				Occurrences: []componenthealth.DetectedIssue{{
					PodName: "dca-1", Container: "cluster-agent", Reason: "CrashLoopBackOff",
					Message: "panic: boom", ExitCode: int32Ptr(2), RestartCount: 7,
				}},
			},
			want: map[string]any{
				"affected_pods": []any{"dca-1"}, "container": "cluster-agent", "reason": "CrashLoopBackOff",
				"message": "panic: boom", "exit_code": float64(2), "restart_count": float64(7),
			},
		},
		{
			name: "unschedulable",
			issue: componenthealth.ComponentIssue{
				IssueType:    componenthealth.IssueUnschedulable,
				AffectedPods: []string{"dca-1"},
				Occurrences: []componenthealth.DetectedIssue{{
					PodName: "dca-1", Reason: "Unschedulable", Message: "0/3 nodes are available",
				}},
			},
			want: map[string]any{
				"affected_pods": []any{"dca-1"}, "reason": "Unschedulable",
				"scheduler_message": "0/3 nodes are available",
			},
		},
		{
			name: "image pull failure",
			issue: componenthealth.ComponentIssue{
				IssueType:    componenthealth.IssueImagePullFailure,
				AffectedPods: []string{"clc-1"},
				Occurrences: []componenthealth.DetectedIssue{{
					PodName: "clc-1", Container: "cluster-checks-runner", Reason: "ImagePullBackOff",
					Image: "gcr.io/datadoghq/agent:bogus", Message: "manifest unknown",
				}},
			},
			want: map[string]any{
				"affected_pods": []any{"clc-1"}, "container": "cluster-checks-runner", "reason": "ImagePullBackOff",
				"image": "gcr.io/datadoghq/agent:bogus", "message": "manifest unknown",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			extra := issueExtra(tt.issue)
			require.NotNil(t, extra)
			assert.Equal(t, tt.want, extra.AsMap())
		})
	}
}

func TestIssueExtra_MultipleOccurrences(t *testing.T) {
	issue := componenthealth.ComponentIssue{
		IssueType:    componenthealth.IssueCrashLooping,
		AffectedPods: []string{"dca-1", "dca-2"},
		Occurrences: []componenthealth.DetectedIssue{
			{PodName: "dca-1", Container: "cluster-agent", Reason: "CrashLoopBackOff", RestartCount: 6},
			{PodName: "dca-2", Container: "cluster-agent", Reason: "HighRestartCount", RestartCount: 9},
		},
	}
	got := issueExtra(issue).AsMap()
	assert.Equal(t, "CrashLoopBackOff", got[extraReason], "top-level context comes from the first occurrence")
	assert.Equal(t, []any{
		map[string]any{"pod": "dca-1", "container": "cluster-agent", "reason": "CrashLoopBackOff", "restart_count": float64(6)},
		map[string]any{"pod": "dca-2", "container": "cluster-agent", "reason": "HighRestartCount", "restart_count": float64(9)},
	}, got[extraOccurrences])
}

func TestSnapshotEmitter_ClusterName(t *testing.T) {
	ddaClusterName := "dda-cluster"
	dda := &v2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{Name: "datadog", Namespace: "system"},
		Spec: v2alpha1.DatadogAgentSpec{
			Global: &v2alpha1.GlobalConfig{ClusterName: &ddaClusterName},
		},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, v2alpha1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(dda).Build()
	emitter := newSnapshotEmitter(logr.Discard(), c, config.NewCredentialManager(c))

	// No DD_CLUSTER_NAME in the operator env -> fall back to the DatadogAgent's
	// spec.global.clusterName.
	t.Setenv(constants.DDClusterName, "")
	assert.Equal(t, ddaClusterName, emitter.clusterName())

	// Operator env takes precedence when set.
	t.Setenv(constants.DDClusterName, "env-cluster")
	assert.Equal(t, "env-cluster", emitter.clusterName())
}

func TestBuildHealthReport_NoClusterNameTag(t *testing.T) {
	active := []componenthealth.ComponentIssue{{
		Component: constants.DefaultClusterAgentResourceSuffix,
		IssueType: componenthealth.IssueOOMKilled,
		Severity:  componenthealth.SeverityHigh,
		Namespace: "datadog",
	}}
	reports := buildHealthReports(active, nil, "cluster-uid", "")
	require.Len(t, reports, 1)
	report := reports[0]
	require.Len(t, report.Issues, 1)
	for _, issue := range report.Issues {
		for _, tag := range issue.Tags {
			assert.NotContains(t, tag, clusterNameTagKey+":", "no cluster name tag when name is empty")
		}
	}
}

func TestToProtoSeverity(t *testing.T) {
	assert.Equal(t, healthplatform.IssueSeverity_ISSUE_SEVERITY_HIGH, toProtoSeverity(componenthealth.SeverityHigh))
	assert.Equal(t, healthplatform.IssueSeverity_ISSUE_SEVERITY_MEDIUM, toProtoSeverity(componenthealth.SeverityMedium))
	assert.Equal(t, healthplatform.IssueSeverity_ISSUE_SEVERITY_LOW, toProtoSeverity(componenthealth.SeverityLow))
	assert.Equal(t, healthplatform.IssueSeverity_ISSUE_SEVERITY_UNSPECIFIED, toProtoSeverity(componenthealth.Severity("bogus")))
}

// TestSnapshotEmitter_PostsJSON verifies the emitter resolves credentials, builds
// a JSON HealthReport, and POSTs it to the agenthealth intake with the expected
// headers.
func TestSnapshotEmitter_PostsJSON(t *testing.T) {
	var (
		gotAPIKey      string
		gotContentType string
		gotMethod      string
		gotPath        string
		gotBodies      [][]byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get(apiKeyHeaderKey)
		gotContentType = r.Header.Get(contentTypeHeaderKey)
		gotMethod = r.Method
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		gotBodies = append(gotBodies, body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	t.Setenv(constants.DDAPIKey, "test-api-key")
	t.Setenv(constants.DDClusterName, "test-cluster")

	kubeSystem := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: ktypes.UID("cluster-uid-xyz")},
	}
	fakeClient := fake.NewClientBuilder().WithObjects(kubeSystem).Build()
	emitter := newSnapshotEmitter(logr.Discard(), fakeClient, config.NewCredentialManager(fakeClient))
	emitter.httpClient = srv.Client()
	// DD_URL is intentionally not honored for the intake; point the emitter at the
	// test server explicitly.
	emitter.intakeURL = srv.URL + "/" + agenthealthPath

	active := []componenthealth.ComponentIssue{{
		Component:    constants.DefaultClusterAgentResourceSuffix,
		IssueType:    componenthealth.IssueOOMKilled,
		Severity:     componenthealth.SeverityHigh,
		Namespace:    "datadog",
		AffectedPods: []string{"dca-1"},
	}}
	resolved := []componenthealth.ComponentIssue{{
		Component: constants.DefaultClusterChecksRunnerResourceSuffix,
		IssueType: componenthealth.IssueCrashLooping,
		Severity:  componenthealth.SeverityHigh,
		Namespace: "datadog",
	}}

	require.NoError(t, emitter.Snapshot(context.Background(), active, resolved))

	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, "/"+agenthealthPath, gotPath)
	assert.Equal(t, "test-api-key", gotAPIKey)
	assert.Equal(t, jsonContentType, gotContentType)

	require.Len(t, gotBodies, 2, "one POST per resource kind")
	var report, ccrReport healthplatform.HealthReport
	require.NoError(t, json.Unmarshal(gotBodies[0], &report))
	require.NoError(t, json.Unmarshal(gotBodies[1], &ccrReport))
	assert.Equal(t, "cluster-uid-xyz", report.Host.GetHostname(), "host identity is the kube-system UID")
	assert.Equal(t, resourceTypeCluster, report.Host.GetResourceType())
	assert.Equal(t, "cluster-uid-xyz", report.Host.GetResourceId())
	assert.Equal(t, resourceTypeCCR, ccrReport.Host.GetResourceType())
	assert.Equal(t, "cluster-uid-xyz", ccrReport.Host.GetResourceId())
	require.Len(t, report.Issues, 1)
	require.Len(t, ccrReport.Issues, 1)

	activeID := "datadog/" + constants.DefaultClusterAgentResourceSuffix + "/" + componenthealth.IssueOOMKilled
	require.NotNil(t, report.Issues[activeID])
	require.NotNil(t, report.Issues[activeID].PersistedIssue)
	assert.Equal(t, healthplatform.IssueState_ISSUE_STATE_ACTIVE, report.Issues[activeID].PersistedIssue.State)
	assert.Contains(t, report.Issues[activeID].Tags, "kube_cluster_name:test-cluster", "cluster name is an optional tag")
	assert.Contains(t, report.Issues[activeID].Tags, "cluster_id:cluster-uid-xyz")
	require.NotNil(t, report.Issues[activeID].Extra)
	assert.Equal(t, []any{"dca-1"}, report.Issues[activeID].Extra.AsMap()[extraAffectedPods])

	resolvedID := "datadog/" + constants.DefaultClusterChecksRunnerResourceSuffix + "/" + componenthealth.IssueCrashLooping
	require.NotNil(t, ccrReport.Issues[resolvedID])
	require.NotNil(t, ccrReport.Issues[resolvedID].PersistedIssue)
	assert.Equal(t, healthplatform.IssueState_ISSUE_STATE_RESOLVED, ccrReport.Issues[resolvedID].PersistedIssue.State)
}

// TestSnapshotEmitter_SkipsWithoutCredentials verifies the emitter does not POST
// when no credentials can be resolved.
func TestSnapshotEmitter_SkipsWithoutCredentials(t *testing.T) {
	t.Setenv(constants.DDAPIKey, "")
	t.Setenv(constants.DDURL, "")

	posted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posted = true
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	fakeClient := fake.NewClientBuilder().Build()
	emitter := newSnapshotEmitter(logr.Discard(), fakeClient, config.NewCredentialManager(fakeClient))
	emitter.httpClient = srv.Client()

	err := emitter.Snapshot(context.Background(), nil, nil)
	assert.Error(t, err, "must return an error when credentials are missing")
	assert.False(t, posted, "must not POST when credentials are missing")
}

// TestSnapshotEmitter_DeliveryObservability verifies the delivery metrics move on
// success and failure and that the emitter tracks delivery state.
func TestSnapshotEmitter_DeliveryObservability(t *testing.T) {
	t.Setenv(constants.DDAPIKey, "test-api-key")

	kubeSystem := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: ktypes.UID("cluster-uid")},
	}
	fakeClient := fake.NewClientBuilder().WithObjects(kubeSystem).Build()
	emitter := newSnapshotEmitter(logr.Discard(), fakeClient, config.NewCredentialManager(fakeClient))

	// Successful delivery (2xx).
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer okSrv.Close()
	emitter.httpClient = okSrv.Client()
	emitter.intakeURL = okSrv.URL + "/" + agenthealthPath

	sentBefore := testutil.ToFloat64(metrics.ComponentHealthSnapshotsSent)
	require.NoError(t, emitter.Snapshot(context.Background(), nil, nil))
	assert.Equal(t, sentBefore+1, testutil.ToFloat64(metrics.ComponentHealthSnapshotsSent),
		"a 2xx send increments snapshots_sent_total")
	assert.Positive(t, testutil.ToFloat64(metrics.ComponentHealthLastSuccessfulSendTimestamp),
		"a 2xx send stamps last_successful_send_timestamp")
	require.NotNil(t, emitter.lastSendOK)
	assert.True(t, *emitter.lastSendOK, "delivery state is healthy after a 2xx send")

	// Failed delivery (non-2xx) increments the error counter by reason.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer failSrv.Close()
	emitter.httpClient = failSrv.Client()
	emitter.intakeURL = failSrv.URL + "/" + agenthealthPath

	errBefore := testutil.ToFloat64(metrics.ComponentHealthSnapshotSendErrors.WithLabelValues("http_status"))
	require.Error(t, emitter.Snapshot(context.Background(), nil, nil))
	assert.Equal(t, errBefore+1, testutil.ToFloat64(metrics.ComponentHealthSnapshotSendErrors.WithLabelValues("http_status")),
		"a non-2xx send increments snapshot_send_errors_total{reason=http_status}")
	require.NotNil(t, emitter.lastSendOK)
	assert.False(t, *emitter.lastSendOK, "delivery state is failing after a non-2xx send")
}
