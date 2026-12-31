---
name: add-component-health-issue
description: Add a new ComponentHealth issue in datadog-operator — the operator's path into the Agent Health platform. Use when the operator should detect and report a new health problem on a managed component (Cluster Agent / Cluster Checks Runner), e.g. "report a ComponentHealth issue when the cluster-agent is OOMKilled", "detect a crash-looping cluster checks runner", or "surface a managed-component failure in Fleet Agent Health". Covers detection, the human-facing title/remediation, the off-by-default gates, and tests. It defers the field/id/severity/lifecycle contract to the shared onboarding guide.
allowed-tools: Read, Write, Edit, Glob, Grep, Bash, Skill, AskUserQuestion
argument-hint: "<the component condition to detect, e.g. cluster-agent OOMKilled>"
---

Add a new **ComponentHealth** issue: the operator detects a problem on a managed component and reports it to the Agent Health platform. The feature is **beta and off by default**.

> **Status — the detection model is evolving.** Today's issues are computed from **pod-level events** (Step 2), but componenthealth is being extended: node-level (node agent) and cluster-level (DCA + CLC) forwarder health signals are migrating in (CONTP-2392, CONTP-2391), and issues may be reported from **DatadogAgent (DDA) / DatadogAgentInternal (DDI) lifecycle events**, not only pod events. Before following the pod-level steps below, confirm the current detection entry points for your signal; some steps here assume pod-level detection and will be refreshed once the new design lands.

This skill owns the repo mechanics only. The **contract** — which fields to fill, the issue id model, severity, the report-then-resolve lifecycle — comes from the shared onboarding guide: run `/fr:implement-agent-health-issue` when the `fr` plugin is installed. Without it, the field, id, and severity rules are the `Issue` message in the [agent-payload healthplatform proto](https://github.com/DataDog/agent-payload/blob/v5.0.207/proto/healthplatform/healthplatform.proto) (and `docs/component_health.md` once PR #3883 lands). Do not invent these rules here.

## Prerequisites

Check before editing: the Go toolchain and `make` for unit tests; `aws-vault` plus a built operator image for the e2e suite (`docs/how-to-contribute.md`); and the two feature gates (Step 5) to exercise it locally. Every `issue_type` should also have a catalog template in the separate `dd-source` repo — plan that follow-up now if you lack access.

## Ownership

This skill and the code it targets (`pkg/componenthealth`, `internal/controller`) are owned by `@DataDog/container-platform` via the default CODEOWNERS rule (there is no componenthealth-specific entry).

## Steps

### Step 1 — Nail the spec first (contract)

First check whether an existing component-health issue already covers the failure — the current types are in `AllIssueTypes` (`IssueOOMKilled`, `IssueCrashLooping`, `IssueUnschedulable`, `IssueImagePullFailure`); extend one rather than adding a duplicate. Then settle the issue spec: the fields, the issue id, the severity, and the report/resolve lifecycle. Use `/fr:implement-agent-health-issue`.

### Step 2 — Add detection

For a **pod-level** condition (today's path), four edits in `pkg/componenthealth/detect.go` (pure, controller-runtime-free detection logic):

1. Add the issue-type constant next to `IssueOOMKilled`, `IssueCrashLooping`, … (snake_case string value, e.g. `IssueImagePullFailure = "image_pull_failure"`).
2. Append it to `AllIssueTypes`. This drives the startup RESOLVED sweep — **miss it and a recovered issue never clears after an operator restart.**
3. Add its severity to the `issueSeverity` map (`SeverityHigh` / `SeverityMedium` / `SeverityLow`).
4. Add the detection branch inside `DetectPodIssues`, calling the local `add(issueType, container, reason, msg)` closure.

`DetectPodIssues` runs per pod and `ManagedComponent(pod)` gates which pods are inspected — currently Cluster Agent and Cluster Checks Runner (node agents are excluded for now, but node-level forwarder signals are migrating in: CONTP-2392). The id is `<namespace>/<component>/<issue_type>` (built in the emitter), so scope is per managed component.

If your signal is **not** a pod-status condition — e.g. a forwarder health signal or a DatadogAgent/DatadogAgentInternal lifecycle event — `DetectPodIssues` is the wrong entry point. The detection model for those sources is in flux (CONTP-2391, CONTP-2392); find (or add) the detection site for that source rather than forcing a non-pod signal through the pod path, and expect the mechanics below to shift.

### Step 3 — Add the human-facing title and remediation

In `internal/controller/componenthealth_snapshot_emitter.go`, add entries for your issue type to `issueTitles` and `issueRemediations`. These are soft-optional (the title falls back to the raw type; remediation is omitted if absent) but add both for a complete issue.

### Step 4 — No in-repo wiring; one cross-repo step

A new issue type needs **no proto, CRD, Helm, metrics, or reconcile-loop change** in this repo: it flows automatically `DetectPodIssues` → `reconcilePod` → `collectSnapshot` → emitter, and the Prometheus metrics are labeled by `issue_type`. This holds for a condition you can read from a **single pod-status snapshot** — detection runs on pod events. A purely **duration-based** condition that must fire only after a quiet threshold is **not** covered: the snapshot loop re-emits cached issues without re-running detection and the reconciler does not self-reschedule, so crossing the threshold with no new pod event is missed. Prefer an instantaneous pod-status signal, or add scheduled re-evaluation (extra wiring) for a time-based check. The payload rides the existing `healthplatform.Issue` shape; the operator marshals it with `encoding/json`, so the enums serialize as their numeric values — set severity through the `issueSeverity` map, not as a string.

Issue context is split between `tags` (scalar identity: `cluster_id`, `kube_cluster_name`, `kube_namespace`, `component`, `issue_type`) and `extra` (structured detail: `affected_pods`, `container`, `reason`, plus per-type keys). To surface type-specific detail, capture it on the `DetectedIssue` in `DetectPodIssues` and add a case for the new type in `occurrenceFields` (`componenthealth_snapshot_emitter.go`); without one, only `container`, `reason` and `message` are sent. Reports are split per resource kind (`HostInfo.resource_type`: `cluster` for the Cluster Agent, `ccr` for the Cluster Checks Runner, both identified by the cluster ID); a new component needs a mapping in `resourceTypeFor`.

The one cross-repo step: every `issue_type` should have a catalog template in `dd-source` (the worker enriches all issues and classifies the per-type metric; without one the type shows as `other`). The operator already sets the title and remediation inline (Step 3), so the template mainly supplies the portable `ai_prompt`. If you lack `dd-source` access, file or link a follow-up.

### Step 5 — Gates (stay off by default)

Two independent env/flag gates, both default `false` (there is no CRD or Helm knob):

- `DD_COMPONENT_HEALTH_ENABLED` / `--componentHealthEnabled` — starts the controller (detection + logs + metrics).
- `DD_COMPONENT_HEALTH_INTAKE_ENABLED` / `--componentHealthIntakeEnabled` — swaps the log emitter for the snapshot emitter that actually POSTs to the agenthealth intake (requires the first gate).

Leave both off; the e2e `testdata/operator-values.yaml` sets them for tests.

### Step 6 — Tests

- `pkg/componenthealth/detect_test.go` — detection table tests (add your condition's cases).
- `internal/controller/componenthealth_controller_test.go` — reconciler add/drop/resolve/sweep.
- `internal/controller/componenthealth_snapshot_emitter_test.go` — payload build + HTTP (uses an `intakeURL` override against `httptest`).
- E2E: `test/e2e/tests/componenthealth_suite/` — add a fault injector and a `waitForIssueState(componenthealth.IssueXxx, healthplatform.IssueState_ISSUE_STATE_ACTIVE, …)` sub-run, then its RESOLVED counterpart.

### Step 7 — Verify

```bash
go test ./pkg/componenthealth/... ./internal/controller/...
make fmt vet lint
make gotest
# e2e (needs aws-vault + a built image; see docs/how-to-contribute.md)
aws-vault exec sso-agent-sandbox-account-admin -- make e2e-componenthealth-tests
```

No `make manifests` / `make generate` is needed unless you touch `api/` types or RBAC markers.

### Step 8: QA

When a PR-built Operator image exists, run `/fr:verify-agent-health-issue` from the `fr` plugin. It runs the staging QA from [QA: Verify Each Hop](https://datadoghq.atlassian.net/wiki/spaces/FRM/pages/7445480972/QA+Verify+Each+Hop): it reads the issue back on the served surfaces, then tests the lifecycle, false positives and false negatives, and the AI prompt. The e2e suite only reaches a fakeintake, so QA runs your image on a kind cluster with both gates on, `DD_SITE` set to staging and a QA-org API key. It writes Artifact A for this PR. Step 7 proves the code builds and its tests pass; QA proves the issue is served, calibrated and fixable.

## Worked example

Request: *"Report a ComponentHealth issue when a managed component's pod is Evicted."*

- Step 1: none of `AllIssueTypes` (OOMKilled / CrashLooping / Unschedulable / ImagePullFailure) covers eviction, and it is an **instantaneous** pod-status signal (`pod.Status.Reason == "Evicted"`), so the no-wiring path applies; spec via `/fr:implement-agent-health-issue` → id `<namespace>/<component>/component_evicted`, severity High.
- Step 2: in `detect.go` add `IssueEvicted = "component_evicted"`, append it to `AllIssueTypes`, add it to `issueSeverity` (`SeverityHigh`), and add the detection branch in `DetectPodIssues` (`pod.Status.Reason == "Evicted"`).
- Step 3: add `issueTitles`/`issueRemediations` entries for `component_evicted`.
- Step 4: no other in-repo wiring; add the `dd-source` catalog template for `component_evicted` (or file a follow-up).
- Steps 6–7: add `detect_test.go` cases and emitter/controller tests; add an e2e fault injector + `waitForIssueState(... ACTIVE ...)` then its RESOLVED counterpart; run `go test ./pkg/componenthealth/... ./internal/controller/...` and `make gotest`.

## Completion checklist

- [ ] Confirmed no existing `AllIssueTypes` entry covers the failure.
- [ ] `detect.go`: const added, appended to `AllIssueTypes` (restart RESOLVED sweep), severity mapped, detection branch added.
- [ ] `issueTitles` + `issueRemediations` entries added.
- [ ] Tests: `detect_test.go` + controller + emitter; e2e active→resolved.
- [ ] dd-source catalog template added for the `issue_type`, or a follow-up filed/linked.
- [ ] Gates left off by default; `go test ./pkg/componenthealth/... ./internal/controller/...` and `make gotest` green.
- [ ] QA run with `/fr:verify-agent-health-issue`; Artifact A attached to this PR.

## Report back

End with a short summary: the `issue_type` and its id scope, the severity, which tests/commands passed, and the dd-source catalog status. For example:

> Type `component_evicted` (id `<ns>/<component>/component_evicted`), severity High. Validation: `go test ./pkg/componenthealth/... ./internal/controller/...` and `make gotest` green; e2e active→resolved. Catalog: pending — no dd-source access, follow-up filed.

Unit tests need the Go toolchain + `make`; the e2e suite needs `aws-vault` and a built image; the catalog lives in the separate `dd-source` repo, so if you cannot reach it, record the follow-up rather than skipping it.
