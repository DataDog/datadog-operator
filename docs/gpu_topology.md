# GPU topology (experimental)

The Cluster Agent `gpu_topology` check sends the `gpu.scheduling.topology.*` metrics: how the GPUs of each Kueue ResourceFlavor with a `topologyName`, and of each KAI Scheduler node pool, are used across the levels of their Kueue or KAI `Topology` (block, rack, host...). It is configured through `DatadogAgent` annotations while it is in preview. The annotations can change before the feature becomes stable.

```yaml
metadata:
  annotations:
    agent.datadoghq.com/kueue-enabled: "true"         # and/or agent.datadoghq.com/kai-scheduler-enabled: "true"
    experimental.agent.datadoghq.com/gpu-topology-enabled: "true"
    experimental.agent.datadoghq.com/gpu-topology-config: >-
      {"assumedTolerations":[{"key":"dedicated","operator":"Equal","value":"gpu","effect":"NoSchedule"}],"kai":{"nodePoolLabel":"kai.scheduler/node-pool"},"maxDomainsPerLevel":500}
```

The `gpu-topology-enabled` annotation must equal `"true"`, and the [Kueue](kueue.md) or [KAI Scheduler](kai_scheduler.md) integration (or both) must be enabled: the GPU topology is reported for each enabled scheduler. It requires Cluster Agent 7.88.0 or newer; with an older version the annotation is ignored. The Cluster Agent always runs with leader election, and only the leader sends the metrics. The check configuration (`gpu.schedulers.topology.d/conf.yaml.default`) ships in the Cluster Agent image, so no check configuration is needed.

The operator sets `DD_GPU_SCHEDULERS_TOPOLOGY_ENABLED=true` on the Cluster Agent, and grants it `list` and `watch` on:
- with Kueue: `topologies.kueue.x-k8s.io` and `resourceflavors.kueue.x-k8s.io`;
- with KAI Scheduler: `topologies.kai.scheduler`;
- `pods` and `nodes` (already in the default Cluster Agent role).

The optional `gpu-topology-config` annotation is a JSON object. Settings that are not set keep the Cluster Agent defaults:

| Field | Cluster Agent setting | Description |
| --- | --- | --- |
| `assumedTolerations` | `gpu.schedulers.topology.assumed_tolerations` (`DD_GPU_SCHEDULERS_TOPOLOGY_ASSUMED_TOLERATIONS`) | Tolerations (Kubernetes format) that every workload is assumed to have, in addition to the Kueue ResourceFlavor tolerations. With KAI Scheduler, list the pool taints the KAI jobs tolerate (for example `dedicated=gpu:NoSchedule`), otherwise those nodes are reported as tainted. Defaults to none. |
| `kai.nodePoolLabel` | `gpu.schedulers.topology.kai.node_pool_label` (`DD_GPU_SCHEDULERS_TOPOLOGY_KAI_NODE_POOL_LABEL`) | Node label key of the KAI node pools. Defaults to `kai.scheduler/node-pool`. |
| `maxDomainsPerLevel` | `gpu.schedulers.topology.max_domains_per_level` (`DD_GPU_SCHEDULERS_TOPOLOGY_MAX_DOMAINS_PER_LEVEL`) | Maximum number of domains of one level for which the per-domain `gpu.scheduling.topology.domain.gpus` series are sent. `0` or less disables them. Defaults to 500. |

Invalid configuration (unknown fields, an unsupported toleration operator or effect, a node pool label that is not a valid label key) disables the GPU topology and logs an error; the Kueue and KAI Scheduler integrations stay enabled.
