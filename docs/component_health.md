# Component health reporting (opt-in)

The ComponentHealth controller detects Kubernetes health issues on managed `cluster-agent` and `cluster-checks-runner` pods. Node Agent pods are excluded. It aggregates issues by namespace, component, and issue type, so an issue keeps its identity across pod replacement.

Both gates are **OFF by default**. Milestone 1 documents and qualifies this opt-in path. Default-on behavior and a user-facing opt-out belong to Milestone 2, a separate follow-up requiring staging telemetry validation.

## Enable reporting

Set environment variables on the **Operator deployment**, using the Operator Helm chart's `env` values:

```yaml
env:
  - name: DD_COMPONENT_HEALTH_ENABLED
    value: "true"
  - name: DD_COMPONENT_HEALTH_INTAKE_ENABLED
    value: "true"
  - name: DD_SITE
    value: "datadoghq.com"
  - name: DD_API_KEY
    valueFrom:
      secretKeyRef:
        name: datadog-secret
        key: api-key
```

The Secret must be in the Operator's namespace. Use the site and API key for the intended Datadog organization. Merge these entries with existing Operator `env` values before applying the Helm upgrade. No dedicated component-health CRD field or Helm switch is required.

| Controller gate | Intake gate | Behavior |
| --- | --- | --- |
| `false` (default) | `false` (default) | No component-health controller or reports. |
| `false` | `true` | No component-health controller or reports; the intake gate requires the controller gate. |
| `true` | `false` | Detection, local logs, and Prometheus issue metrics; no health intake POSTs. |
| `true` | `true` | Detection and direct health intake POSTs, with issue and delivery metrics. |

For log-only evaluation, set `DD_COMPONENT_HEALTH_INTAKE_ENABLED` to `"false"`. Detection and debounced resolution transitions appear at the default log level; full log-only snapshots are debug-level (`--loglevel=debug`). Enabling the controller retains Pod status in the Operator cache and increases memory use. With leader election enabled, only the elected Operator replica runs the snapshot loop.

These Operator gates are independent of the Agent-side `DD_HEALTH_PLATFORM_ENABLED` setting used in the IR-63429 mitigation. Changing that Agent setting does not enable or disable the Operator's direct reporting path.

## Configuration

| Environment variable | Equivalent CLI flag | Default | Purpose |
| --- | --- | --- | --- |
| `DD_COMPONENT_HEALTH_ENABLED` | `--componentHealthEnabled` | `false` | Enable the controller. |
| `DD_COMPONENT_HEALTH_INTAKE_ENABLED` | `--componentHealthIntakeEnabled` | `false` | Select intake delivery instead of log-only snapshots. |
| `DD_COMPONENT_HEALTH_SNAPSHOT_INTERVAL` | `--componentHealthSnapshotInterval` | `60s` | Snapshot cadence; only positive overrides are applied. |
| `DD_COMPONENT_HEALTH_RESOLVE_GRACE_PERIOD` | `--componentHealthResolveGracePeriod` | `5m` | Time an issue must remain clear before sending RESOLVED; only positive overrides are applied, so `0s` retains the default. |
| `DD_COMPONENT_HEALTH_INTAKE_URL` | `--componentHealthIntakeURL` | Empty | Full target URL, including path, for fakeintake/testing overrides. |

Explicit CLI flags take precedence over environment variables. A test URL looks like `http://fakeintake:80/api/v2/agenthealth`; an override receives the API key header, so only point it at the intended intake. Normal deployments leave the override empty and derive the URL from the resolved site.

## Transport, credentials, and identity

The Operator directly POSTs a JSON `agent-payload/v5/healthplatform.HealthReport` to `https://agenthealth-intake.<site>/api/v2/agenthealth`. It does not send the report through the core Agent or its metrics forwarder. Requests use `Content-Type: application/json`, `Dd-Api-Key`, and `User-Agent: Datadog Operator/<version>`, with a 10-second HTTP timeout. Empty issue snapshots are also sent as liveness reports.

Each snapshot calls `CredentialManager.GetCredsWithDDAFallback`. The resolution order is:

1. Operator API-key credentials (including cached credentials), normally from `DD_API_KEY`, with optional `DD_APP_KEY`. `DD_SITE`, when set on this path, supplies the site.
2. The Helm release's `<release>-endpoint-config` ConfigMap and referenced Secret, located using `POD_NAME`, `POD_NAMESPACE`, and the Operator pod's `app.kubernetes.io/instance` label. The ConfigMap supplies `api-key-secret-name` and `dd-site`; the Secret key is `api-key`.
3. A DatadogAgent CR's `spec.global.credentials` (inline API key or referenced Secret) and `spec.global.site`. Configured secret backends resolve encrypted credentials.

The health POST only uses the API key; an application key is not required. If no usable credentials are found, the snapshot is skipped and recorded as `no_credentials`. An unset or blank resolved site selects `datadoghq.com`. The emitter uses the resolved `Site`, not `Creds.URL`: `DD_URL`, `DD_DD_URL`, or a ConfigMap `dd-url` do not redirect this health endpoint. Use `DD_COMPONENT_HEALTH_INTAKE_URL` for a test override.

Before enabling intake in staging, verify the API key belongs to the intended organization and the resolved site matches that organization. Supplying `DD_API_KEY` can select the Operator credential path without inheriting the DatadogAgent's site; configure the site alongside the key. Check the target URL in delivery logs, the delivery metrics below, and receipt under the expected cluster in the intended organization. A successful HTTP response alone does not verify organization or cluster attribution. Fakeintake tests use dummy credentials and do not validate real-site routing or authentication.

`Host.Hostname` is the UID of the `kube-system` namespace, used as the stable cluster ID. It is not a node hostname or an Operator pod name. The optional `kube_cluster_name` issue tag comes from `DD_CLUSTER_NAME`, falling back to `spec.global.clusterName` on the selected DatadogAgent.

Two caveats apply:

- If the Operator cannot read `kube-system`, it still sends the report with an empty hostname and retries the lookup on subsequent snapshots. The lookup failure is logged at debug level. Delivery success does not prove that cluster identity was populated; verify namespace access and the received identity during qualification.
- With multiple visible DatadogAgent CRs, the emitter uses the first listed CR for credential/name fallback and logs this at debug level. It does not route each issue to its owning CR's organization. Issues are aggregated by namespace/component/type, not by DatadogAgent name. Avoid relying on list order to choose credentials or using this path to route a cluster's components to multiple organizations.

## Issue lifecycle

The reconciler owns active issues and the pending resolve queue; the emitter serializes each snapshot without maintaining that lifecycle state.

1. `addPod` adds an affected pod to the aggregate. The first affected pod creates the issue, sets `first_seen`, and increments the detection counter. Subsequent observations advance `last_seen`; affected pod names appear in the description.
2. `dropPod` removes a recovered, deleted, or terminating pod. When the last affected pod is removed, the issue leaves the active set and enters the resolve queue, with `resolved_at` set to the observed clear time.
3. RESOLVED is withheld until the issue has stayed clear for the grace period (default five minutes), then appears on the next snapshot. The local active-pod gauge reaches zero immediately, before this grace period elapses.
4. Reactivation cancels a pending resolve. Reactivation within the grace window preserves the original `first_seen` and does not increment the detection counter again. Reactivation after the window counts as a new occurrence.
5. A successful snapshot acknowledges the resolves it carried. A failed send retains them for retry on the next tick, giving at-least-once resolve delivery while the process remains running. A newer clear is not acknowledged by an older in-flight snapshot. Log-only snapshots acknowledge locally.

On startup, `seedAndSweep` seeds active issues from existing managed pods and queues RESOLVED for every other catalog issue type on each observed namespace/component. These startup clears bypass the grace period, have empty `first_seen` and `last_seen`, and are included in an immediate initial snapshot. They are not evidence of recovery from a fault injected later. Components with no remaining pods are skipped, leaving their prior issues to backend TTL expiry. A failed startup sweep also relies on backend TTL expiry for issues that cleared during downtime. The pending queue is in memory, not durable storage.

## Current intake contract

The following describes the merged emitter's output, not a new payload definition:

| Field | Value or meaning |
| --- | --- |
| `schema_version` | `v1` |
| `event_type` | `agent-health-issues` |
| `service` and issue `source` | `datadog-operator` |
| `host.hostname` | `kube-system` namespace UID (cluster ID). |
| `issues` map key and issue `id` | `<namespace>/<component>/<issue_type>` |
| `issue_name`, `issue_type` | Catalog issue type below. |
| `title`, `description`, `remediation.summary` | Catalog title, component/namespace and affected pod names/count, and diagnostic guidance. |
| `tags` | `kube_namespace`, `component`, `issue_type`, and optional `kube_cluster_name`. |
| `emitted_at`, `detected_at` | Current report time, UTC RFC3339 with second precision; `detected_at` is refreshed on each report. |
| `persisted_issue.first_seen`, `last_seen` | Reconciler observation times, UTC RFC3339; empty when unknown in a startup clear. |
| `persisted_issue.resolved_at` | Observed clear time, UTC RFC3339, only for RESOLVED. Startup clears use sweep time. |
| `persisted_issue.state`, `severity` | Numeric protobuf enum values in JSON: ACTIVE = `4`, RESOLVED = `3`, HIGH = `3`, MEDIUM = `2`. The emitter uses Go `encoding/json`, not `protojson`. |

| Issue type | Severity | Trigger |
| --- | --- | --- |
| `component_oomkilled` | HIGH | An OOMKilled current or last termination while the container is not Running. |
| `component_crash_looping` | HIGH | CrashLoopBackOff or the restart-count threshold while the container is not Running. |
| `component_unschedulable` | HIGH | A Pending pod with a false PodScheduled condition and reason Unschedulable. |
| `image_pull_failure` | MEDIUM | ImagePullBackOff or ErrImagePull. |

The persisted state is ACTIVE or RESOLVED; there is no Operator sender pod identifier in the report. See [data collected](data_collected.md#component-health-reports-opt-in) for the collection scope.

**CONTP-2137 remains an intake-contract confirmation question:** the merged emitter still marks the exact envelope values and endpoint as awaiting confirmation with the intake owners. Confirm acceptance and interpretation of the service/source, catalog, numeric enums, cluster identity (including empty hostname), and lifecycle timestamps, especially startup clears, in staging. This milestone preserves payload semantics; it does not claim backend confirmation or TTL guarantees.

## Prometheus metrics and delivery checks

These metrics are exposed by the Operator's Prometheus endpoint. The issue metrics update in log-only and intake modes; delivery metrics update only when the intake emitter runs. They are process-local and reset on restart. Scrape the leader when checking delivery, since standby replicas do not send snapshots.

| Metric | Type and labels | Meaning |
| --- | --- | --- |
| `componenthealth_issues_detected_total` | Counter: `component`, `issue_type` | New component-level issue occurrences; flaps within the resolve grace period are not counted again. |
| `componenthealth_issues_active` | Gauge: `component`, `issue_type` | Number of affected pods, summed across namespaces; `> 0` means the issue is currently observed. |
| `componenthealth_snapshots_sent_total` | Counter, no labels | Successful snapshot deliveries (`ComponentHealthSnapshotsSent`). |
| `componenthealth_snapshot_send_errors_total` | Counter: `reason` | Failed deliveries (`ComponentHealthSnapshotSendErrors`): `no_credentials`, `build_request`, `transport`, or `http_status`. |
| `componenthealth_last_successful_send_timestamp_seconds` | Gauge, no labels | Unix timestamp of the last successful delivery (`ComponentHealthLastSuccessfulSendTimestamp`); zero before the first success. |

Check that the sent counter advances and the last-success timestamp stays recent relative to the configured interval. Use the error reason and delivery logs to diagnose stalled reporting; for example, an HTTP error can indicate a site/key mismatch. First delivery outcomes and transitions between success and failure are logged at Info; steady-state outcomes are debug-level. Successful delivery metrics include empty liveness reports and do not mean that all components are healthy. An unexpected JSON marshal failure is logged but is not included in the delivery-error counter.
