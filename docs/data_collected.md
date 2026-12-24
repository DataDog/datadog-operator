# Data Collected

The Datadog Operator sends metrics and events to Datadog to monitor the Datadog Agent components deployment in the cluster.

For a list of all Kubernetes metrics collected by Datadog, see [Kubernetes Data Collected][1].

## Metrics

| Metric name                                              | Metric type | Description                                                                                                                         |
| -------------------------------------------------------- | ----------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `datadog.operator.agent.deployment.success`              | gauge       | `1` if the desired number of Agent replicas equals the number of available Agent pods, `0` otherwise.                               |
| `datadog.operator.clusteragent.deployment.success`       | gauge       | `1` if the desired number of Cluster Agent replicas equals the number of available Cluster Agent pods, `0` otherwise.               |
| `datadog.operator.clusterchecksrunner.deployment.success` | gauge       | `1` if the desired number of Cluster Check Runner replicas equals the number of available Cluster Check Runner pods, `0` otherwise. |
| `datadog.operator.reconcile.success`                     | gauge       | `1` if the last recorded reconcile error is null, `0` otherwise. The `reconcile_err` tag describes the last recorded error.         |

**Note:** The [Datadog API and app keys][2] are required to forward metrics to Datadog. They must be provided in the `credentials` field in the Custom Resource definition.

## OpenMetrics

The Datadog Operator exposes Golang and Controller metrics in OpenMetrics format. You can collect them with the [OpenMetrics integration][3].

The OpenMetrics check is enabled by default through Autodiscovery annotations and is scheduled by the Agent running on the same node as the Datadog Operator Pod. See [Kubernetes and Integrations][4].

## Events

- Detect/Delete Custom Resource <Namespace/Name>
- Create/Update/Delete Service <Namespace/Name>
- Create/Update/Delete ConfigMap <Namespace/Name>
- Create/Update/Delete DaemonSet <Namespace/Name>
- Create/Update/Delete Deployment <Namespace/Name>
- Create/Update/Delete ClusterRole </Name>
- Create/Update/Delete Role <Namespace/Name>
- Create/Update/Delete ClusterRoleBinding </Name>
- Create/Update/Delete RoleBinding <Namespace/Name>
- Create/Update/Delete Secret <Namespace/Name>
- Create/Update/Delete PDB <Namespace/Name>
- Create/Delete ServiceAccount <Namespace/Name>

## Component health reports (opt-in)

Component health reporting is disabled by default. When both `DD_COMPONENT_HEALTH_ENABLED` and `DD_COMPONENT_HEALTH_INTAKE_ENABLED` are enabled on the Operator, it directly POSTs JSON `healthplatform.HealthReport` snapshots to `https://agenthealth-intake.<site>/api/v2/agenthealth`. These reports do not pass through the core Agent. With only the controller gate enabled, observations stay in Operator logs and Prometheus metrics.

Reports describe Kubernetes health issues on managed Cluster Agent and Cluster Check Runner pods. They contain the `kube-system` namespace UID as cluster identity, optional cluster name, namespace, component, issue type and severity, affected pod names/count in the description, diagnostic remediation text, and report/detection/first-seen/last-seen/resolution timestamps. Each issue has a stable `<namespace>/<component>/<issue_type>` ID and ACTIVE or RESOLVED lifecycle state. The envelope includes schema version `v1`, event type `agent-health-issues`, and service/source `datadog-operator`. Empty snapshots serve as liveness reports.

The payload is built from aggregated pod status; it does not include pod logs, raw Kubernetes condition messages, or credentials. The resolved API key is sent in the `Dd-Api-Key` HTTP header, and the Operator version is included in the `User-Agent` header. A configured intake URL override receives the same request.

The Operator also exposes these Prometheus metrics:

| Metric | Type | Labels |
| --- | --- | --- |
| `componenthealth_issues_detected_total` | Counter of new issue occurrences | `component`, `issue_type` |
| `componenthealth_issues_active` | Gauge of currently affected pods | `component`, `issue_type` |
| `componenthealth_snapshots_sent_total` | Counter of successful deliveries | None |
| `componenthealth_snapshot_send_errors_total` | Counter of failed deliveries | `reason` |
| `componenthealth_last_successful_send_timestamp_seconds` | Gauge of last successful delivery time | None |

See [component health reporting](component_health.md) for opt-in Helm values, credentials and site resolution, identity caveats, lifecycle semantics, and delivery checks.

[1]: https://docs.datadoghq.com/containers/kubernetes/data_collected/
[2]: https://docs.datadoghq.com/account_management/api-app-keys/
[3]: https://docs.datadoghq.com/integrations/openmetrics/
[4]: https://docs.datadoghq.com/containers/kubernetes/integrations/?tab=annotations
