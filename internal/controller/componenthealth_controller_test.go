// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package controller

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	ddacommon "github.com/DataDog/datadog-operator/internal/controller/datadogagent/common"
	"github.com/DataDog/datadog-operator/internal/controller/metrics"
	"github.com/DataDog/datadog-operator/pkg/componenthealth"
	"github.com/DataDog/datadog-operator/pkg/condition"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

const testComponent = constants.DefaultClusterAgentResourceSuffix

// recordedSnapshot captures one Snapshot call.
type recordedSnapshot struct {
	active   []componenthealth.ComponentIssue
	resolved []componenthealth.ComponentIssue
}

// recordingEmitter captures the snapshots handed to the emitter. When err is set,
// Snapshot returns it so the controller treats the snapshot as undelivered. onSend,
// if set, runs during Snapshot (before it returns) to simulate state changing while
// a send is in flight.
type recordingEmitter struct {
	snapshots []recordedSnapshot
	err       error
	onSend    func()
}

func (e *recordingEmitter) Snapshot(_ context.Context, active, resolved []componenthealth.ComponentIssue) error {
	e.snapshots = append(e.snapshots, recordedSnapshot{active: active, resolved: resolved})
	if e.onSend != nil {
		e.onSend()
	}
	return e.err
}

func (e *recordingEmitter) lastSnapshot() recordedSnapshot {
	return e.snapshots[len(e.snapshots)-1]
}

func newTestReconciler(e componentHealthEmitter) *ComponentHealthReconciler {
	return &ComponentHealthReconciler{
		log:              logr.Discard(),
		restartThreshold: defaultRestartThreshold,
		emitter:          e,
		snapshotInterval: defaultSnapshotInterval,
		// Debounce disabled by default so resolves emit on the next snapshot; the
		// hysteresis is exercised explicitly in its own tests.
		resolveGracePeriod: 0,
		clock:              time.Now,
		podIssues:          newIssueStore(memberKindPod),
		statusIssues:       newIssueStore(memberKindDDAI),
		seeded:             make(chan struct{}),
	}
}

func detected(issueType, pod string) componenthealth.DetectedIssue {
	return componenthealth.DetectedIssue{
		Component: testComponent,
		IssueType: issueType,
		Severity:  componenthealth.SeverityForIssueType(issueType),
		Namespace: "datadog",
		PodName:   pod,
	}
}

func podKey(name string) types.NamespacedName {
	return types.NamespacedName{Namespace: "datadog", Name: name}
}

// activeSnapshot returns the active issues from the reconciler's current snapshot.
func activeSnapshot(r *ComponentHealthReconciler) []componenthealth.ComponentIssue {
	active, _ := r.collectSnapshot()
	return active
}

// activeIssue returns the active component-level issue of the given type from the
// reconciler's current snapshot, or nil if none is active.
func activeIssue(r *ComponentHealthReconciler, issueType string) *componenthealth.ComponentIssue {
	for _, issue := range activeSnapshot(r) {
		if issue.IssueType == issueType {
			return &issue
		}
	}
	return nil
}

// activeIssueForComponent returns the active issue of the given component+type, or
// nil if none is active.
func activeIssueForComponent(r *ComponentHealthReconciler, component, issueType string) *componenthealth.ComponentIssue {
	for _, issue := range activeSnapshot(r) {
		if issue.Component == component && issue.IssueType == issueType {
			return &issue
		}
	}
	return nil
}

func detectedCount(t *testing.T, issueType string) float64 {
	t.Helper()
	return testutil.ToFloat64(metrics.ComponentHealthIssuesDetected.WithLabelValues(testComponent, issueType))
}

// TestComponentHealth_AggregatesAcrossPods verifies that the same issue type on
// several pods of a component is a single component-level issue: it appears once
// in the snapshot (counted once), stays a single active issue while any pod
// remains affected, and clears from the snapshot only when the last recovers.
func TestComponentHealth_AggregatesAcrossPods(t *testing.T) {
	metrics.ComponentHealthIssuesDetected.Reset()
	r := newTestReconciler(&recordingEmitter{})

	// pod-a hits an OOMKill: first affected pod -> one active component-level issue.
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	issue := activeIssue(r, componenthealth.IssueOOMKilled)
	if assert.NotNil(t, issue, "first affected pod should surface the issue") {
		assert.ElementsMatch(t, []string{"pod-a"}, issue.AffectedPods)
		assert.Equal(t, testComponent, issue.Component)
	}
	assert.InDelta(t, float64(1), detectedCount(t, componenthealth.IssueOOMKilled), 1e-9, "first affected pod counts once")

	// pod-b hits the same issue: already active -> still one issue, both pods.
	r.reconcilePod(podKey("pod-b"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-b")})
	assert.Len(t, activeSnapshot(r), 1, "second affected pod must not create a second component issue")
	assert.ElementsMatch(t, []string{"pod-a", "pod-b"}, activeIssue(r, componenthealth.IssueOOMKilled).AffectedPods)
	assert.InDelta(t, float64(1), detectedCount(t, componenthealth.IssueOOMKilled), 1e-9, "second affected pod must not re-count")

	// pod-a recovers but pod-b still affected -> issue stays active.
	r.reconcilePod(podKey("pod-a"), testComponent, nil)
	issue = activeIssue(r, componenthealth.IssueOOMKilled)
	if assert.NotNil(t, issue, "issue is still active on pod-b") {
		assert.ElementsMatch(t, []string{"pod-b"}, issue.AffectedPods)
	}

	// pod-b recovers: last affected pod -> issue clears from the snapshot.
	r.reconcilePod(podKey("pod-b"), testComponent, nil)
	assert.Nil(t, activeIssue(r, componenthealth.IssueOOMKilled), "issue clears once the last pod recovers")
	assert.Empty(t, r.podIssues.reported, "state should be cleared once resolved")
}

// TestComponentHealth_DistinctIssueTypes verifies each issue type on a component
// is tracked as its own instance.
func TestComponentHealth_DistinctIssueTypes(t *testing.T) {
	metrics.ComponentHealthIssuesDetected.Reset()
	r := newTestReconciler(&recordingEmitter{})

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{
		detected(componenthealth.IssueOOMKilled, "pod-a"),
		detected(componenthealth.IssueCrashLooping, "pod-a"),
	})
	assert.Len(t, activeSnapshot(r), 2, "distinct issue types should each be tracked")

	// Only the crash loop clears -> OOM stays active.
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{
		detected(componenthealth.IssueOOMKilled, "pod-a"),
	})
	assert.Nil(t, activeIssue(r, componenthealth.IssueCrashLooping))
	assert.NotNil(t, activeIssue(r, componenthealth.IssueOOMKilled))
}

// TestComponentHealth_SeverityFromIssueType verifies the component-level issue
// carries the static, catalog severity for its issue type, independent of the
// per-pod detections folded into it.
func TestComponentHealth_SeverityFromIssueType(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{
		detected(componenthealth.IssueImagePullFailure, "pod-a"),
	})
	issue := activeIssue(r, componenthealth.IssueImagePullFailure)
	if assert.NotNil(t, issue) {
		assert.Equal(t, componenthealth.SeverityMedium, issue.Severity)
	}
}

// TestComponentHealth_SameIssueTypeMultipleContainers verifies that when a
// single pod detects the same issue type on more than one container (e.g. two
// crash-looping containers), the pod is registered once and the component
// issue only clears once every contributing container has recovered.
func TestComponentHealth_SameIssueTypeMultipleContainers(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{
		detected(componenthealth.IssueCrashLooping, "pod-a"),
		detected(componenthealth.IssueCrashLooping, "pod-a"),
	})
	assert.Len(t, activeSnapshot(r), 1)

	// Only one of the two containers still reports the issue: the pod is still
	// affected, so the component issue must stay active.
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{
		detected(componenthealth.IssueCrashLooping, "pod-a"),
	})
	assert.NotNil(t, activeIssue(r, componenthealth.IssueCrashLooping), "pod is still affected via the other container")

	r.reconcilePod(podKey("pod-a"), testComponent, nil)
	assert.Nil(t, activeIssue(r, componenthealth.IssueCrashLooping), "clears once every container on the pod has recovered")
}

// TestComponentHealth_ForgetPodResolves verifies a disappearing pod is dropped
// from its component issues, clearing those it was the last pod of.
func TestComponentHealth_ForgetPodResolves(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	assert.NotNil(t, activeIssue(r, componenthealth.IssueOOMKilled))

	r.forgetPod(podKey("pod-a"))
	assert.Nil(t, activeIssue(r, componenthealth.IssueOOMKilled), "removing the only affected pod clears the issue")
	assert.Empty(t, r.podIssues.reported)
}

// TestComponentHealth_Snapshot verifies snapshot() returns every active
// component-level issue with its aggregated affected pods, in a stable order.
func TestComponentHealth_Snapshot(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})

	assert.Empty(t, activeSnapshot(r), "no issues -> empty snapshot")

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{
		detected(componenthealth.IssueOOMKilled, "pod-a"),
		detected(componenthealth.IssueCrashLooping, "pod-a"),
	})
	r.reconcilePod(podKey("pod-b"), testComponent, []componenthealth.DetectedIssue{
		detected(componenthealth.IssueOOMKilled, "pod-b"),
	})

	snap := activeSnapshot(r)
	assert.Len(t, snap, 2)
	// Sorted by (component, namespace, issue_type): component_crash_looping < component_oomkilled.
	assert.Equal(t, componenthealth.IssueCrashLooping, snap[0].IssueType)
	assert.ElementsMatch(t, []string{"pod-a"}, snap[0].AffectedPods)
	assert.Equal(t, componenthealth.IssueOOMKilled, snap[1].IssueType)
	assert.ElementsMatch(t, []string{"pod-a", "pod-b"}, snap[1].AffectedPods)
}

// TestComponentHealth_SnapshotCarriesOccurrences verifies the per-pod/per-container
// detection context is kept on the component issue, refreshed on every reconcile,
// and dropped along with the pod.
func TestComponentHealth_SnapshotCarriesOccurrences(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})

	withContext := func(pod, container string, restarts int32) componenthealth.DetectedIssue {
		d := detected(componenthealth.IssueCrashLooping, pod)
		d.Container = container
		d.RestartCount = restarts
		return d
	}
	r.reconcilePod(podKey("pod-b"), testComponent, []componenthealth.DetectedIssue{withContext("pod-b", "agent", 5)})
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{
		withContext("pod-a", "sidecar", 6),
		withContext("pod-a", "agent", 7),
	})

	issue := activeIssue(r, componenthealth.IssueCrashLooping)
	require.NotNil(t, issue)
	require.Len(t, issue.Occurrences, 3)
	assert.Equal(t, []string{"pod-a/agent", "pod-a/sidecar", "pod-b/agent"}, []string{
		issue.Occurrences[0].PodName + "/" + issue.Occurrences[0].Container,
		issue.Occurrences[1].PodName + "/" + issue.Occurrences[1].Container,
		issue.Occurrences[2].PodName + "/" + issue.Occurrences[2].Container,
	}, "occurrences are sorted by pod then container")

	r.reconcilePod(podKey("pod-b"), testComponent, []componenthealth.DetectedIssue{withContext("pod-b", "agent", 8)})
	issue = activeIssue(r, componenthealth.IssueCrashLooping)
	assert.Equal(t, int32(8), issue.Occurrences[2].RestartCount, "context is refreshed on every reconcile")

	r.forgetPod(podKey("pod-a"))
	issue = activeIssue(r, componenthealth.IssueCrashLooping)
	require.Len(t, issue.Occurrences, 1)
	assert.Equal(t, "pod-b", issue.Occurrences[0].PodName)
}

// TestComponentHealth_EmitSnapshot verifies the snapshot loop hands the current
// active-issue set to the emitter.
func TestComponentHealth_EmitSnapshot(t *testing.T) {
	e := &recordingEmitter{}
	r := newTestReconciler(e)

	// No active issues: still emits (empty snapshot doubles as the liveness signal).
	r.emitSnapshot(context.Background())
	if assert.Len(t, e.snapshots, 1) {
		assert.Empty(t, e.snapshots[0].active)
		assert.Empty(t, e.snapshots[0].resolved)
	}

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	r.emitSnapshot(context.Background())
	if assert.Len(t, e.snapshots, 2) {
		assert.Len(t, e.lastSnapshot().active, 1)
		assert.Empty(t, e.lastSnapshot().resolved)
		assert.Equal(t, componenthealth.IssueOOMKilled, e.lastSnapshot().active[0].IssueType)
	}
}

// TestComponentHealth_EmitResolveSignal verifies that when an issue clears, the
// next snapshot carries it as a resolved issue, and that the resolve is sent only
// once (after which it is acknowledged and dropped from the pending set).
func TestComponentHealth_EmitResolveSignal(t *testing.T) {
	e := &recordingEmitter{}
	r := newTestReconciler(e)

	// Issue appears, then clears.
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	r.reconcilePod(podKey("pod-a"), testComponent, nil)

	// Next snapshot carries no active issues but one explicit resolve.
	r.emitSnapshot(context.Background())
	snap := e.lastSnapshot()
	assert.Empty(t, snap.active)
	if assert.Len(t, snap.resolved, 1) {
		assert.Equal(t, componenthealth.IssueOOMKilled, snap.resolved[0].IssueType)
		assert.Equal(t, testComponent, snap.resolved[0].Component)
	}

	// The resolve was acknowledged: it is not repeated on subsequent snapshots.
	r.emitSnapshot(context.Background())
	assert.Empty(t, e.lastSnapshot().resolved, "resolve must not be re-sent once acknowledged")
}

// TestComponentHealth_ResolveRetriedUntilDelivered verifies a resolve stays
// pending (and is retried) until a snapshot is delivered successfully.
func TestComponentHealth_ResolveRetriedUntilDelivered(t *testing.T) {
	e := &recordingEmitter{err: assert.AnError}
	r := newTestReconciler(e)

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	r.reconcilePod(podKey("pod-a"), testComponent, nil)

	// Delivery fails: the resolve is presented but not acknowledged.
	r.emitSnapshot(context.Background())
	assert.Len(t, e.lastSnapshot().resolved, 1)

	// Still failing: it is retried.
	r.emitSnapshot(context.Background())
	assert.Len(t, e.lastSnapshot().resolved, 1, "unacknowledged resolve must be retried")

	// Delivery succeeds: it is acknowledged and then no longer sent.
	e.err = nil
	r.emitSnapshot(context.Background())
	assert.Len(t, e.lastSnapshot().resolved, 1, "resolve is delivered on the successful send")

	r.emitSnapshot(context.Background())
	assert.Empty(t, e.lastSnapshot().resolved, "acknowledged resolve is not re-sent")
}

// TestComponentHealth_ReactivationCancelsResolve verifies that an issue which
// clears and then recurs before the next snapshot is reported as active, not
// resolved — no stale resolve signal is sent.
func TestComponentHealth_ReactivationCancelsResolve(t *testing.T) {
	e := &recordingEmitter{}
	r := newTestReconciler(e)

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	r.reconcilePod(podKey("pod-a"), testComponent, nil)
	// Recurs before any snapshot is taken.
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})

	r.emitSnapshot(context.Background())
	snap := e.lastSnapshot()
	assert.Len(t, snap.active, 1, "issue is active again")
	assert.Empty(t, snap.resolved, "no stale resolve for a re-activated issue")
}

// TestComponentHealth_ResolveHysteresisSuppressesFlapping verifies that a
// component stuck in an OOM/crash-loop cycle — which detects, briefly clears, and
// re-detects faster than the resolve grace period — never emits a false RESOLVED:
// each snapshot during the flap holds the pending resolve, and a re-activation
// cancels it, so the backend is not told a still-broken component recovered. Once
// the clear outlasts the grace window, the RESOLVED is finally emitted.
func TestComponentHealth_ResolveHysteresisSuppressesFlapping(t *testing.T) {
	e := &recordingEmitter{}
	r := newTestReconciler(e)
	r.resolveGracePeriod = 5 * time.Minute

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := t0
	r.clock = func() time.Time { return now }

	// Six flap cycles: broken, a brief healthy blip, a snapshot landing in the blip,
	// then broken again — each clear far shorter than the grace window.
	for range 6 {
		r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
		now = now.Add(30 * time.Second)
		r.reconcilePod(podKey("pod-a"), testComponent, nil) // brief recovery blip
		now = now.Add(5 * time.Second)
		r.emitSnapshot(context.Background())
		assert.Empty(t, e.lastSnapshot().resolved, "a clear within the grace window must not emit RESOLVED")
		now = now.Add(25 * time.Second)
	}

	// Genuine recovery: the clear now outlasts the grace window.
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	now = now.Add(30 * time.Second)
	r.reconcilePod(podKey("pod-a"), testComponent, nil)
	now = now.Add(6 * time.Minute)
	r.emitSnapshot(context.Background())
	if assert.Len(t, e.lastSnapshot().resolved, 1, "a clear sustained past the grace window emits RESOLVED") {
		assert.Equal(t, componenthealth.IssueOOMKilled, e.lastSnapshot().resolved[0].IssueType)
	}
}

// TestComponentHealth_FlapDoesNotRecount verifies that an issue re-activating
// within the grace window (a flap) is not counted as a new detection, so a
// crash-looping component does not inflate the detected counter (and, at the same
// edge, does not re-emit the default-level "detected" log).
func TestComponentHealth_FlapDoesNotRecount(t *testing.T) {
	metrics.ComponentHealthIssuesDetected.Reset()
	r := newTestReconciler(&recordingEmitter{})
	r.resolveGracePeriod = 5 * time.Minute

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := t0
	r.clock = func() time.Time { return now }

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	require.InDelta(t, float64(1), detectedCount(t, componenthealth.IssueOOMKilled), 1e-9, "first appearance counts once")

	// Flap: clear and re-detect within the grace window several times.
	for range 3 {
		now = now.Add(20 * time.Second)
		r.reconcilePod(podKey("pod-a"), testComponent, nil)
		now = now.Add(5 * time.Second)
		r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	}
	assert.InDelta(t, float64(1), detectedCount(t, componenthealth.IssueOOMKilled), 1e-9, "flap re-detections within the grace window must not re-count")
}

// TestComponentHealth_ReactivationPreservesFirstSeen verifies that when an issue
// clears and recurs while its resolve is still pending (within the grace window),
// the re-activated issue keeps its original first_seen rather than resetting the
// onset time on every flap.
func TestComponentHealth_ReactivationPreservesFirstSeen(t *testing.T) {
	e := &recordingEmitter{}
	r := newTestReconciler(e)
	r.resolveGracePeriod = 5 * time.Minute

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := t0
	r.clock = func() time.Time { return now }

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	require.Equal(t, t0, activeIssue(r, componenthealth.IssueOOMKilled).FirstSeen)

	// Clear, then recur within the grace window.
	now = t0.Add(1 * time.Minute)
	r.reconcilePod(podKey("pod-a"), testComponent, nil)
	now = t0.Add(2 * time.Minute)
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})

	issue := activeIssue(r, componenthealth.IssueOOMKilled)
	require.NotNil(t, issue)
	assert.Equal(t, t0, issue.FirstSeen, "re-activation within the grace window preserves the original first_seen")
	assert.Equal(t, t0.Add(2*time.Minute), issue.LastSeen, "last_seen still advances")
}

// TestComponentHealth_InFlightResolveRetained verifies that if an issue reappears
// and clears again while a snapshot is being delivered (producing a newer
// tombstone), acknowledging the sent snapshot does not drop that newer tombstone —
// its RESOLVED signal is retried on the next tick instead of being lost to TTL.
func TestComponentHealth_InFlightResolveRetained(t *testing.T) {
	e := &recordingEmitter{}
	r := newTestReconciler(e)

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := t0
	r.clock = func() time.Time { return now }

	// Issue appears, then clears -> tombstone T1 (resolvedAt = t0+1m).
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	now = t0.Add(time.Minute)
	r.reconcilePod(podKey("pod-a"), testComponent, nil)

	// During the (slow) send of T1, the issue reappears and clears again, replacing
	// the tombstone with T2 (resolvedAt = t0+3m).
	e.onSend = func() {
		now = t0.Add(2 * time.Minute)
		r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
		now = t0.Add(3 * time.Minute)
		r.reconcilePod(podKey("pod-a"), testComponent, nil)
	}

	r.emitSnapshot(context.Background())
	// The sent snapshot carried T1.
	require.Len(t, e.lastSnapshot().resolved, 1)
	assert.Equal(t, t0.Add(time.Minute), e.lastSnapshot().resolved[0].ResolvedAt)

	// T2 must survive the ack of T1 and still be pending.
	_, resolved := r.collectSnapshot()
	require.Len(t, resolved, 1, "newer tombstone formed during the in-flight send must be retained")
	assert.Equal(t, t0.Add(3*time.Minute), resolved[0].ResolvedAt)
}

// TestComponentHealth_LifecycleTimestamps verifies first_seen is stamped once and
// stable across re-observations, last_seen advances, and a clear carries first_seen
// forward with a resolved_at.
func TestComponentHealth_LifecycleTimestamps(t *testing.T) {
	e := &recordingEmitter{}
	r := newTestReconciler(e)

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := t0
	r.clock = func() time.Time { return now }

	// First detection: first_seen = last_seen = t0.
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	issue := activeIssue(r, componenthealth.IssueOOMKilled)
	require.NotNil(t, issue)
	assert.Equal(t, t0, issue.FirstSeen)
	assert.Equal(t, t0, issue.LastSeen)

	// Re-observed later: first_seen stable, last_seen advances.
	now = t0.Add(5 * time.Minute)
	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	issue = activeIssue(r, componenthealth.IssueOOMKilled)
	require.NotNil(t, issue)
	assert.Equal(t, t0, issue.FirstSeen, "first_seen is stable across re-observations")
	assert.Equal(t, t0.Add(5*time.Minute), issue.LastSeen, "last_seen advances")

	// Clear: resolved tombstone carries first_seen/last_seen forward + resolved_at.
	now = t0.Add(10 * time.Minute)
	r.reconcilePod(podKey("pod-a"), testComponent, nil)
	_, resolved := r.collectSnapshot()
	require.Len(t, resolved, 1)
	assert.Equal(t, t0, resolved[0].FirstSeen)
	assert.Equal(t, t0.Add(5*time.Minute), resolved[0].LastSeen)
	assert.Equal(t, t0.Add(10*time.Minute), resolved[0].ResolvedAt)
}

// TestComponentHealth_ActiveGauge verifies the active gauge tracks the number of
// pods currently exhibiting an issue and returns to 0 when it clears.
func TestComponentHealth_ActiveGauge(t *testing.T) {
	metrics.ComponentHealthIssuesActive.Reset()
	r := newTestReconciler(&recordingEmitter{})

	gauge := func() float64 {
		return testutil.ToFloat64(metrics.ComponentHealthIssuesActive.WithLabelValues(testComponent, componenthealth.IssueOOMKilled))
	}

	r.reconcilePod(podKey("pod-a"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	assert.InDelta(t, float64(1), gauge(), 1e-9)

	r.reconcilePod(podKey("pod-b"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-b")})
	assert.InDelta(t, float64(2), gauge(), 1e-9)

	r.reconcilePod(podKey("pod-a"), testComponent, nil)
	assert.InDelta(t, float64(1), gauge(), 1e-9)

	r.reconcilePod(podKey("pod-b"), testComponent, nil)
	assert.InDelta(t, float64(0), gauge(), 1e-9)
}

// TestComponentHealth_ActiveGaugeAggregatesAcrossNamespaces verifies that the
// active gauge, which is not labeled by namespace, sums affected pods across
// every watched namespace rather than being clobbered by whichever namespace
// last reconciled.
func TestComponentHealth_ActiveGaugeAggregatesAcrossNamespaces(t *testing.T) {
	metrics.ComponentHealthIssuesActive.Reset()
	r := newTestReconciler(&recordingEmitter{})

	gauge := func() float64 {
		return testutil.ToFloat64(metrics.ComponentHealthIssuesActive.WithLabelValues(testComponent, componenthealth.IssueOOMKilled))
	}

	nsA := types.NamespacedName{Namespace: "namespace-a", Name: "pod-a"}
	nsB := types.NamespacedName{Namespace: "namespace-b", Name: "pod-b"}

	r.reconcilePod(nsA, testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-a")})
	assert.InDelta(t, float64(1), gauge(), 1e-9)

	r.reconcilePod(nsB, testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "pod-b")})
	assert.InDelta(t, float64(2), gauge(), 1e-9)

	// Resolving namespace B's pod must not clobber namespace A's still-active issue.
	r.reconcilePod(nsB, testComponent, nil)
	assert.InDelta(t, float64(1), gauge(), 1e-9)

	r.reconcilePod(nsA, testComponent, nil)
	assert.InDelta(t, float64(0), gauge(), 1e-9)
}

// managedPod builds a managed component pod with the given component label and
// status, for seeding the startup sweep from a fake client.
func managedPod(name, component string, status corev1.PodStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "datadog",
			Labels:    map[string]string{common.AgentDeploymentComponentLabelKey: component},
		},
		Status: status,
	}
}

func newSeedReconciler(t *testing.T, e componentHealthEmitter, objs ...client.Object) *ComponentHealthReconciler {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, scheme.AddToScheme(s))
	require.NoError(t, v1alpha1.AddToScheme(s))
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
	r := newTestReconciler(e)
	r.client = c
	return r
}

// resolvedKeys returns the set of resolved issue types for the given component.
func resolvedKeys(resolved []componenthealth.ComponentIssue, component string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, issue := range resolved {
		if issue.Component == component {
			out[issue.IssueType] = struct{}{}
		}
	}
	return out
}

// TestComponentHealth_StartupSweepResolvesCatalog verifies the startup sweep
// emits a RESOLVED for every catalog issue type on each observed component when
// no issue is currently active — closing the restart resolve-gap for issues that
// cleared while the operator was down.
func TestComponentHealth_StartupSweepResolvesCatalog(t *testing.T) {
	e := &recordingEmitter{}
	r := newSeedReconciler(t, e,
		managedPod("dca-0", constants.DefaultClusterAgentResourceSuffix, corev1.PodStatus{}),
		managedPod("clc-0", constants.DefaultClusterChecksRunnerResourceSuffix, corev1.PodStatus{}),
	)

	require.NoError(t, r.seedAndSweep(context.Background()))

	active, resolved := r.collectSnapshot()
	assert.Empty(t, active, "healthy pods produce no active issues")

	// Every catalog issue type is resolved once for each observed component.
	for _, component := range []string{constants.DefaultClusterAgentResourceSuffix, constants.DefaultClusterChecksRunnerResourceSuffix} {
		keys := resolvedKeys(resolved, component)
		for _, issueType := range componenthealth.PodIssueTypes {
			_, ok := keys[issueType]
			assert.Truef(t, ok, "expected RESOLVED for %s/%s", component, issueType)
		}
		assert.Len(t, keys, len(componenthealth.PodIssueTypes))
	}
}

// TestComponentHealth_StartupSweepKeepsActiveIssue verifies the sweep seeds state
// from the cache first, so an issue that is genuinely still active after restart
// is reported active and is NOT resolved by the blind sweep (no flap).
func TestComponentHealth_StartupSweepKeepsActiveIssue(t *testing.T) {
	e := &recordingEmitter{}
	oomStatus := corev1.PodStatus{
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "agent",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}},
		}},
	}
	r := newSeedReconciler(t, e,
		managedPod("dca-0", constants.DefaultClusterAgentResourceSuffix, oomStatus),
	)

	require.NoError(t, r.seedAndSweep(context.Background()))

	active, resolved := r.collectSnapshot()
	if assert.Len(t, active, 1, "the still-active OOMKill must be seeded as active") {
		assert.Equal(t, componenthealth.IssueOOMKilled, active[0].IssueType)
	}

	// The active issue must not also appear as resolved; the rest of the catalog does.
	keys := resolvedKeys(resolved, constants.DefaultClusterAgentResourceSuffix)
	_, oomResolved := keys[componenthealth.IssueOOMKilled]
	assert.False(t, oomResolved, "an active issue must not be resolved by the sweep")
	assert.Len(t, keys, len(componenthealth.PodIssueTypes)-1)
}

// TestComponentHealth_StartupSweepEmitsOnce verifies the sweep's RESOLVED signals
// are delivered on the first snapshot and acknowledged, not re-sent afterwards.
func TestComponentHealth_StartupSweepEmitsOnce(t *testing.T) {
	e := &recordingEmitter{}
	r := newSeedReconciler(t, e,
		managedPod("dca-0", constants.DefaultClusterAgentResourceSuffix, corev1.PodStatus{}),
	)

	require.NoError(t, r.seedAndSweep(context.Background()))
	r.emitSnapshot(context.Background())
	assert.Len(t, e.lastSnapshot().resolved, len(componenthealth.PodIssueTypes), "sweep resolves are delivered on the first snapshot")

	r.emitSnapshot(context.Background())
	assert.Empty(t, e.lastSnapshot().resolved, "acknowledged sweep resolves are not re-sent")
}

// TestComponentHealth_ReconcileDefersUntilSeeded verifies Reconcile requeues
// without touching state until seeding completes, then on re-run corrects a stale
// issue the seed may have replayed from an older listed pod version — closing the
// lost-update race between the concurrent seed and watch runnables.
func TestComponentHealth_ReconcileDefersUntilSeeded(t *testing.T) {
	// The pod is healthy in the cache; a concurrent seed replayed a staler OOMKilled
	// version of it before this reconcile ran.
	r := newSeedReconciler(t, &recordingEmitter{},
		managedPod("dca-0", constants.DefaultClusterAgentResourceSuffix, corev1.PodStatus{}),
	)
	key := podKey("dca-0")

	// Before seeding: reconcile defers (requeues) and does not mutate state.
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	assert.Positive(t, res.RequeueAfter, "reconcile should requeue until seeding completes")

	// The stale seed marks the (actually recovered) component as OOMKilled active.
	r.reconcilePod(key, testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "dca-0")})
	require.NotNil(t, activeIssue(r, componenthealth.IssueOOMKilled), "precondition: stale active issue seeded")

	// Seeding completes; the deferred reconcile now runs against the fresh healthy
	// cache state and clears the stale issue.
	close(r.seeded)
	res, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter, "reconcile should proceed once seeded")
	assert.Nil(t, activeIssue(r, componenthealth.IssueOOMKilled), "fresh reconcile must clear the stale seeded issue")
}

func ddaiKey(name string) types.NamespacedName {
	return types.NamespacedName{Namespace: "datadog", Name: name}
}

func ddai(name string, ca, ccr *v2alpha1.DeploymentStatus, conds ...metav1.Condition) *v1alpha1.DatadogAgentInternal {
	return &v1alpha1.DatadogAgentInternal{
		ObjectMeta: metav1.ObjectMeta{Namespace: "datadog", Name: name},
		Status: v1alpha1.DatadogAgentInternalStatus{
			ClusterAgent:        ca,
			ClusterChecksRunner: ccr,
			Conditions:          conds,
		},
	}
}

func failedDeploy() *v2alpha1.DeploymentStatus {
	return &v2alpha1.DeploymentStatus{State: string(condition.DatadogAgentStateFailed), Status: "Failed", Replicas: 2, AvailableReplicas: 0, DeploymentName: "datadog-cluster-agent"}
}

func runningDeploy() *v2alpha1.DeploymentStatus {
	return &v2alpha1.DeploymentStatus{State: string(condition.DatadogAgentStateRunning), Replicas: 2, AvailableReplicas: 2, DeploymentName: "datadog-cluster-agent"}
}

// TestComponentHealth_DDAIRolloutFailureReportedAndResolved verifies a DDAI whose
// cluster-level component rollout State is Failed produces an active
// component_unavailable issue (carrying no affected pods), and that it clears once
// the rollout recovers.
func TestComponentHealth_DDAIRolloutFailureReportedAndResolved(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})

	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(ddai("ddai-0", failedDeploy(), nil)))

	issue := activeIssue(r, componenthealth.IssueUnavailable)
	if assert.NotNil(t, issue) {
		assert.Equal(t, constants.DefaultClusterAgentResourceSuffix, issue.Component)
		assert.Empty(t, issue.AffectedPods, "status issues carry no affected pods")
		assert.ElementsMatch(t, []string{"datadog-cluster-agent"}, issue.AffectedWorkloads, "status issues report the affected workload name")
	}

	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(ddai("ddai-0", runningDeploy(), nil)))
	assert.Nil(t, activeIssue(r, componenthealth.IssueUnavailable), "recovered rollout must clear the issue")
}

// TestComponentHealth_DDAIReconcileFailureReported verifies a False reconcile
// condition on a DDAI component produces an active component_reconcile_failed issue.
func TestComponentHealth_DDAIReconcileFailureReported(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})
	cond := metav1.Condition{Type: ddacommon.ClusterAgentReconcileConditionType, Status: metav1.ConditionFalse, Reason: "Error", Message: "boom"}

	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(ddai("ddai-0", runningDeploy(), nil, cond)))

	assert.NotNil(t, activeIssue(r, componenthealth.IssueReconcileFailed))
}

// TestComponentHealth_DDAIAggregatesAcrossDDAIs verifies the same status issue on
// several DDAIs of a component is a single component-level issue, staying active
// while any DDAI exhibits it and clearing only when the last recovers.
func TestComponentHealth_DDAIAggregatesAcrossDDAIs(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})

	r.reconcileDDAIStatus(ddaiKey("ddai-a"), detectDDAIStatusIssues(ddai("ddai-a", failedDeploy(), nil)))
	r.reconcileDDAIStatus(ddaiKey("ddai-b"), detectDDAIStatusIssues(ddai("ddai-b", failedDeploy(), nil)))

	count := 0
	for _, i := range activeSnapshot(r) {
		if i.IssueType == componenthealth.IssueUnavailable {
			count++
		}
	}
	assert.Equal(t, 1, count, "two DDAIs with the same failing component are one issue")

	r.reconcileDDAIStatus(ddaiKey("ddai-a"), detectDDAIStatusIssues(ddai("ddai-a", runningDeploy(), nil)))
	assert.NotNil(t, activeIssue(r, componenthealth.IssueUnavailable), "issue stays active while one DDAI still fails")

	r.reconcileDDAIStatus(ddaiKey("ddai-b"), detectDDAIStatusIssues(ddai("ddai-b", runningDeploy(), nil)))
	assert.Nil(t, activeIssue(r, componenthealth.IssueUnavailable), "issue clears when the last DDAI recovers")
}

// TestComponentHealth_DDAIReportsEachAffectedWorkload verifies that when profiles
// (or multiple CRs) produce several workloads for one component, the aggregated
// issue reports every affected workload name, not just that the component is
// affected.
func TestComponentHealth_DDAIReportsEachAffectedWorkload(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})
	deployNamed := func(name string) *v2alpha1.DeploymentStatus {
		return &v2alpha1.DeploymentStatus{State: string(condition.DatadogAgentStateFailed), Status: "Failed", Replicas: 1, DeploymentName: name}
	}

	r.reconcileDDAIStatus(ddaiKey("ddai-a"), detectDDAIStatusIssues(ddai("ddai-a", deployNamed("dca-default"), nil)))
	r.reconcileDDAIStatus(ddaiKey("ddai-b"), detectDDAIStatusIssues(ddai("ddai-b", deployNamed("dca-profile-x"), nil)))

	issue := activeIssue(r, componenthealth.IssueUnavailable)
	if assert.NotNil(t, issue) {
		assert.ElementsMatch(t, []string{"dca-default", "dca-profile-x"}, issue.AffectedWorkloads)
	}
}

// TestComponentHealth_ForgetDDAIClearsStatusIssues verifies a deleted DDAI is
// dropped from the status issues it contributed to.
func TestComponentHealth_ForgetDDAIClearsStatusIssues(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})
	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(ddai("ddai-0", failedDeploy(), nil)))
	require.NotNil(t, activeIssue(r, componenthealth.IssueUnavailable))

	r.forgetDDAI(ddaiKey("ddai-0"))
	assert.Nil(t, activeIssue(r, componenthealth.IssueUnavailable))
}

// TestDetectDDAIStatusIssues_MapsBothClusterComponents verifies the DDAI status is
// mapped onto both cluster-level components.
func TestDetectDDAIStatusIssues_MapsBothClusterComponents(t *testing.T) {
	issues := detectDDAIStatusIssues(ddai("ddai-0", failedDeploy(), failedDeploy()))

	comps := map[string]struct{}{}
	for _, i := range issues {
		assert.Equal(t, componenthealth.IssueUnavailable, i.IssueType)
		comps[i.Component] = struct{}{}
	}
	assert.Contains(t, comps, constants.DefaultClusterAgentResourceSuffix)
	assert.Contains(t, comps, constants.DefaultClusterChecksRunnerResourceSuffix)
}

// TestComponentHealth_PodAndDDAIFeedsAreIndependent verifies the two feeds share
// the key space without stepping on each other: a healthy update from one feed must
// not clear the other feed's active issue for the same component.
func TestComponentHealth_PodAndDDAIFeedsAreIndependent(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})

	r.reconcilePod(podKey("dca-0"), testComponent, []componenthealth.DetectedIssue{detected(componenthealth.IssueOOMKilled, "dca-0")})
	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(ddai("ddai-0", failedDeploy(), nil)))
	require.NotNil(t, activeIssue(r, componenthealth.IssueOOMKilled))
	require.NotNil(t, activeIssue(r, componenthealth.IssueUnavailable))

	// A healthy DDAI status reconcile must not drop the pod-derived issue.
	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(ddai("ddai-0", runningDeploy(), nil)))
	assert.NotNil(t, activeIssue(r, componenthealth.IssueOOMKilled), "DDAI feed must not touch pod-derived issues")
	assert.Nil(t, activeIssue(r, componenthealth.IssueUnavailable))

	// A healthy pod reconcile must not drop the status-derived issue.
	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(ddai("ddai-0", failedDeploy(), nil)))
	r.reconcilePod(podKey("dca-0"), testComponent, nil)
	assert.Nil(t, activeIssue(r, componenthealth.IssueOOMKilled))
	assert.NotNil(t, activeIssue(r, componenthealth.IssueUnavailable), "pod feed must not touch status-derived issues")
}

// TestComponentHealth_DDAIAgentReconcileFailureReportedAndResolved verifies the node
// Agent reports component_reconcile_failed from its AgentReconcile condition, that an
// unavailable DaemonSet does NOT produce component_unavailable, and that it resolves.
func TestComponentHealth_DDAIAgentReconcileFailureReportedAndResolved(t *testing.T) {
	r := newTestReconciler(&recordingEmitter{})
	agent := constants.DefaultAgentResourceSuffix

	d := ddai("ddai-0", runningDeploy(), nil,
		metav1.Condition{Type: ddacommon.AgentReconcileConditionType, Status: metav1.ConditionFalse, Reason: "Error", Message: "boom"})
	// Agent unavailable on every node: must NOT yield component_unavailable.
	d.Status.Agent = &v2alpha1.DaemonSetStatus{DaemonsetName: "datadog-agent", Desired: 3, Available: 0, State: string(condition.DatadogAgentStateProgressing)}
	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(d))

	issue := activeIssueForComponent(r, agent, componenthealth.IssueReconcileFailed)
	if assert.NotNil(t, issue) {
		assert.ElementsMatch(t, []string{"datadog-agent"}, issue.AffectedWorkloads, "reports the affected DaemonSet name")
	}
	assert.Nil(t, activeIssueForComponent(r, agent, componenthealth.IssueUnavailable), "node agent must not report availability issues")

	// Reconcile recovers: the issue resolves.
	ok := ddai("ddai-0", runningDeploy(), nil,
		metav1.Condition{Type: ddacommon.AgentReconcileConditionType, Status: metav1.ConditionTrue, Reason: "Success"})
	ok.Status.Agent = &v2alpha1.DaemonSetStatus{Desired: 3, Available: 3, State: string(condition.DatadogAgentStateRunning)}
	r.reconcileDDAIStatus(ddaiKey("ddai-0"), detectDDAIStatusIssues(ok))
	assert.Nil(t, activeIssueForComponent(r, agent, componenthealth.IssueReconcileFailed), "recovered reconcile must clear the issue")
}
