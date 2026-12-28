# local-pvc-exporter

Prometheus exporter for hostPath and local PV capacity metrics per PVC

## Installing

Use Helm 3.8 or later with OCI support. Replace `X.Y.Z` with an exact [published release](https://github.com/alvarorg14/local-pvc-exporter/releases) version.

```bash
helm install local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --create-namespace
```

Published packages set chart `version` and `appVersion` to the release version. With an empty `image.tag`, the chart uses that exact `appVersion` for the exporter image. Add `--set serviceMonitor.enabled=true` when the Prometheus Operator CRDs are installed. See the [Quick Start](../../QUICKSTART.md) for verification and uninstall commands.

For development, render the source chart with a matching exporter image tag or run the [Kind integration suite](../../CONTRIBUTING.md#testing), which builds and installs the working tree. Source chart metadata uses a development placeholder version.

```bash
helm template local-pvc-exporter ./charts/local-pvc-exporter --set-string image.tag=X.Y.Z
```

## Storage discovery

The chart measures bound filesystem-mode `hostPath` and `local` PVs. Local PVs and hostPath PVs with configured affinity must match the Node. By default, hostPath PVs without affinity are discovered on each node where the data directory exists and can be opened. Use strict discovery to require affinity and target the actual storage node to avoid duplicate metrics.

For k3s, limit the read-only mount to the storage subtree and select its StorageClass. Use the actual host path. Enable strict hostPath affinity if the selected PVs provide valid required node affinity.

```yaml
hostRootMountPath: /var/lib/rancher/k3s/storage
discovery:
  includeStorageClasses: [local-path]
  volumeTypes: [hostpath]
```

All configured categories must match. Within each include list, any match suffices and an empty list allows all values. Exclusion wins. Namespaces and resolved StorageClasses match exactly. `@none` selects PVCs whose resolved StorageClass is empty. Absolute path filters match declared node-side paths and their descendants by directory component. They reduce collection work. Use the actual read-only host mount to restrict filesystem visibility.

The chart grants `list` on PVs and PVCs and `get` on Nodes. If you supply your own RBAC, grant these same read-only permissions. See the [discovery and troubleshooting guide](../../README.md#node-placement) for binding, path, and affinity details.

## Configuration and upgrades

Chart-generated CLI flags take precedence over `extraEnv`. Use the first-class chart values when available. `extraArgs` is appended and can override non-conflicting flags. Set `listenAddress`, `hostRoot`, and `hostRootMountPath` through their chart values so the Pod specification and exporter settings agree. Migrate overrides for these settings out of `extraArgs` before upgrading.

Nonempty discovery lists render as comma-separated arguments, so use list entries without commas. Empty lists omit their arguments and use the exporter defaults unless you set the corresponding flag or environment variable. The exporter validates effective values at startup. Remove an invalid setting to use its default or provide a valid value. Use the paired exporter image version when enabling filters.

## HTTP and Prometheus

`listenAddress` sets the container port and `service.port` sets the Service port. For `listenAddress: ":9090"` and `service.port: 8080`, the Service listens on 8080 and forwards to 9090 through `http-metrics`. The two health probes use the named container port. The ServiceMonitor uses the named Service port. Set the probe timings under `probes.liveness` and `probes.readiness`.

Enable `serviceMonitor.honorLabels` to preserve conflicting exporter labels, such as a PVC's `namespace`, when the Prometheus instance permits it. Prometheus Operator's `overrideHonorLabels` can force conflict renaming. Enabling this value can change stored series labels. The chart passes relabeling lists directly to the endpoint as `relabelings` and `metricRelabelings`. Keep `serviceMonitor.scrapeTimeout` at or below `serviceMonitor.interval`. Prometheus reads cached data independently of the exporter's background `scrapeInterval` and the per-volume `duTimeout`. [Prometheus Operator API](https://prometheus-operator.dev/docs/api-reference/api/)

## Grafana dashboards and alert rules

The chart packages three importable dashboards under `dashboards/`. Enable `dashboards.enabled` to create one ConfigMap per dashboard. Point the Grafana sidecar at `dashboards.namespace` and configure its discovery label to match `dashboards.labels`. Set `dashboards.datasourceUid` to initialize the datasource variable. The dashboards inherit `metricPrefix` and `unit` from the chart settings.

Enable `prometheusRule.enabled` with an explicit `prometheusRule.targetSelector.job` to create a PrometheusRule for selected exporter targets. Configure metadata labels and namespace for Prometheus selection, and use `additionalAlertLabels` for alert routing. All pressure settings use ratios from 0 to 1. Set the observation freshness and collection age thresholds in seconds and configure positive Prometheus durations for individual alerts. Pressure and stale rules use observation timestamps from the exporter. For installations with conflicted labels, inspect the ingested series and configure the appropriate `pvcNamespaceLabel` and `nodeLabel` under each monitoring feature.

The dashboard ConfigMaps, PrometheusRule, and ServiceMonitor can be enabled independently. The [monitoring guide](../../docs/monitoring.md) covers installation, manual import, standalone Prometheus, and all default alerts. Start with the [example values](../../docs/monitoring-values.yaml) for a complete installation.

## Optional deployment security

The chart can create an ingress-only NetworkPolicy. Set `networkPolicy.ingressFrom` to standard peers that match your scrapers. The policy uses the container port. An empty peer list allows no ingress under this policy. Enforcement requires a supporting network plugin. Other matching policies are additive, and node-originated traffic follows Kubernetes and network plugin semantics. [Kubernetes NetworkPolicies](https://kubernetes.io/docs/concepts/services-networking/network-policies/)

`hostRootRecursiveReadOnly` defaults to empty and omits the field. `Disabled` uses ordinary read-only behavior. `IfPossible` requests recursive read-only with fallback. `Enabled` requires support and may prevent Pods from starting on an unsupported runtime. Recursive read-only mounts are stable since Kubernetes 1.33 and need kernel and runtime support. [Kubernetes volume mounts](https://kubernetes.io/docs/concepts/storage/volumes/#recursive-read-only-mounts)

## Collector health and freshness

`discoveryTimeout` defaults to `1m` and covers the entire discovery phase, including Kubernetes requests. `duTimeout` applies to each measurement from the time a worker starts it.

`maxStaleAge` defaults to `30m`. Recent successful storage samples can survive temporary failures, and are omitted once they reach this age. A short freshness limit with a long interval or long-running collections can expire samples between successful collections. Use positive Go durations for both settings. An upgrade that reuses values from an earlier chart receives these defaults.

The DaemonSet becomes ready after its first completed cycle with successful discovery, including cycles that discover zero volumes or have individual measurement failures. Check the [exporter health metrics](../../README.md#exporter-health) to monitor later cycles.

## Values
| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` | Affinity rules for pod assignment |
| dashboards.annotations | object | `{}` | Annotations to add to each dashboard ConfigMap |
| dashboards.datasourceUid | string | `""` | Default Prometheus datasource UID in Grafana. Empty lets Grafana select a datasource |
| dashboards.enabled | bool | `false` | Deploy the three Grafana dashboard ConfigMaps for a dashboard sidecar |
| dashboards.labels | object | `{"grafana_dashboard":"1"}` | Labels used by the Grafana dashboard sidecar |
| dashboards.labels.grafana_dashboard | string | `"1"` | Default dashboard sidecar discovery label |
| dashboards.namespace | string | `""` | Namespace watched by the Grafana sidecar. Empty uses the release namespace |
| dashboards.nodeLabel | string | `"node"` | Ingested storage node label (node or exported_node) |
| dashboards.pvcNamespaceLabel | string | `"namespace"` | Ingested PVC namespace label (namespace or exported_namespace) |
| discovery.excludeNamespaces | list | `[]` | PVC namespaces to exclude |
| discovery.excludePaths | list | `[]` | Original host directories to exclude. Each path matches itself and its descendants |
| discovery.excludeStorageClasses | list | `[]` | Resolved StorageClasses to exclude. Use `@none` for classless volumes |
| discovery.includeNamespaces | list | `[]` | PVC namespaces to include. Empty allows all namespaces |
| discovery.includePaths | list | `[]` | Original host directories to include. Each path matches itself and its descendants |
| discovery.includeStorageClasses | list | `[]` | Resolved StorageClasses to include. Use `@none` for classless volumes |
| discovery.requireHostPathNodeAffinity | bool | `false` | Require matching node affinity on hostPath PersistentVolumes |
| discovery.volumeTypes | list | `[]` | Volume types to include (`hostpath`, `local`). Empty allows both |
| discoveryTimeout | string | `"1m"` | Timeout for volume discovery (maps to `--discovery-timeout`) |
| duConcurrency | int | `4` | Maximum concurrent du operations per scrape (maps to `--du-concurrency`) |
| duTimeout | string | `"10m"` | Timeout for a single du operation (maps to `--du-timeout`) |
| extraArgs | list | `[]` | Extra exporter arguments. Set listenAddress, hostRoot, and hostRootMountPath through their chart values |
| extraEnv | list | `[]` | Extra environment variables for the exporter container. Explicit arguments take precedence |
| fullnameOverride | string | `""` | Override the full release name used for all resources |
| hostRoot | string | `"/host"` | Mount point of the host filesystem inside the pod (maps to `--host-root`) |
| hostRootMountPath | string | `"/"` | Host path mounted read-only at hostRoot (maps to `--host-root-mount-path`) |
| hostRootRecursiveReadOnly | string | `""` | Recursive read-only mode for the host mount. Empty omits the field. Allowed values are Disabled, IfPossible, and Enabled |
| image.pullPolicy | string | `"IfNotPresent"` | Image pull policy |
| image.repository | string | `"ghcr.io/alvarorg14/local-pvc-exporter"` | Container image repository |
| image.tag | string | `""` | Image tag. Defaults to the chart appVersion when empty |
| imagePullSecrets | list | `[]` | Secrets for pulling images from private registries |
| listenAddress | string | `":8080"` | HTTP listen address for metrics and health endpoints. Its TCP port sets the named container port (maps to `--listen-address`) |
| maxStaleAge | string | `"30m"` | Maximum age of exposed storage measurements (maps to `--max-stale-age`) |
| metricPrefix | string | `"local_pvc"` | Prefix for all exported metrics (maps to `--metric-prefix`) |
| nameOverride | string | `""` | Override the chart name used in labels and resource names |
| networkPolicy.enabled | bool | `false` | Restrict ingress to exporter Pods using a NetworkPolicy |
| networkPolicy.ingressFrom | list | `[]` | Standard Kubernetes NetworkPolicy peers allowed to reach the exporter HTTP port. Empty allows no ingress under this policy |
| nodeSelector | object | `{}` | Node labels for pod assignment |
| podAnnotations | object | `{}` | Annotations to add to exporter pods |
| podLabels | object | `{}` | Labels to add to exporter pods |
| podSecurityContext | object | `{"runAsGroup":0,"runAsUser":0}` | Pod-level security context. Default runs as root to traverse PVC data directories with restrictive permissions |
| probes.liveness.failureThreshold | int | `3` | Consecutive liveness failures before restarting the container |
| probes.liveness.initialDelaySeconds | int | `10` | Seconds before starting liveness probes |
| probes.liveness.periodSeconds | int | `30` | Seconds between liveness probes |
| probes.liveness.timeoutSeconds | int | `1` | HTTP timeout in seconds for each liveness probe |
| probes.readiness.failureThreshold | int | `3` | Consecutive readiness failures before marking the Pod unready |
| probes.readiness.initialDelaySeconds | int | `5` | Seconds before starting readiness probes |
| probes.readiness.periodSeconds | int | `10` | Seconds between readiness probes |
| probes.readiness.successThreshold | int | `1` | Consecutive readiness successes before marking the Pod ready |
| probes.readiness.timeoutSeconds | int | `1` | HTTP timeout in seconds for each readiness probe |
| prometheusRule.additionalAlertLabels | object | `{}` | Routing labels added to each alert. Severity, target and storage identity labels are reserved |
| prometheusRule.collectionStaleAfterSeconds | int | `1800` | Maximum age of the latest completed background cycle, in seconds |
| prometheusRule.enabled | bool | `false` | Deploy Prometheus alert rules as an Operator PrometheusRule |
| prometheusRule.freshnessThresholdSeconds | int | `1800` | Maximum observation age for pressure rules and threshold for stale observations, in seconds |
| prometheusRule.labels | object | `{}` | Metadata labels used by the Prometheus Operator rule selector |
| prometheusRule.namespace | string | `""` | Namespace watched by Prometheus. Empty uses the release namespace |
| prometheusRule.nodeLabel | string | `"node"` | Ingested storage node label used in annotations (node or exported_node) |
| prometheusRule.pvcNamespaceLabel | string | `"namespace"` | Ingested PVC namespace label used in annotations (namespace or exported_namespace) |
| prometheusRule.rules.collectionStale.enabled | bool | `true` | Alert on stalled background collection |
| prometheusRule.rules.collectionStale.for | string | `"5m"` | Time the condition must persist |
| prometheusRule.rules.discoveryFailed.enabled | bool | `true` | Alert on failed discovery after a completed attempt |
| prometheusRule.rules.discoveryFailed.for | string | `"10m"` | Time the condition must persist |
| prometheusRule.rules.exporterDown.enabled | bool | `true` | Alert on unreachable exporter targets |
| prometheusRule.rules.exporterDown.for | string | `"5m"` | Time the condition must persist |
| prometheusRule.rules.filesystemAvailable.criticalFor | string | `"5m"` | Time the critical condition must persist |
| prometheusRule.rules.filesystemAvailable.criticalThreshold | float | `0.05` | Remaining ratio at the critical boundary (0 to 1) |
| prometheusRule.rules.filesystemAvailable.enabled | bool | `true` | Alert on backing filesystem available space |
| prometheusRule.rules.filesystemAvailable.warningFor | string | `"15m"` | Time the warning condition must persist |
| prometheusRule.rules.filesystemAvailable.warningThreshold | float | `0.15` | Remaining ratio at the warning boundary (0 to 1) |
| prometheusRule.rules.filesystemInodes.criticalFor | string | `"5m"` | Time the critical condition must persist |
| prometheusRule.rules.filesystemInodes.criticalThreshold | float | `0.95` | Usage ratio at the critical boundary (0 to 1) |
| prometheusRule.rules.filesystemInodes.enabled | bool | `true` | Alert on backing filesystem inode usage |
| prometheusRule.rules.filesystemInodes.warningFor | string | `"15m"` | Time the warning condition must persist |
| prometheusRule.rules.filesystemInodes.warningThreshold | float | `0.9` | Usage ratio at the warning boundary (0 to 1) |
| prometheusRule.rules.filesystemObservationStale.enabled | bool | `true` | Alert on stale backing filesystem observations |
| prometheusRule.rules.filesystemObservationStale.for | string | `"5m"` | Time the condition must persist |
| prometheusRule.rules.noTargets.enabled | bool | `false` | Alert on the entire exporter target scope being absent |
| prometheusRule.rules.noTargets.for | string | `"10m"` | Time the condition must persist |
| prometheusRule.rules.pvcUsage.criticalFor | string | `"5m"` | Time the critical condition must persist |
| prometheusRule.rules.pvcUsage.criticalThreshold | float | `0.95` | Usage ratio at the critical boundary (0 to 1) |
| prometheusRule.rules.pvcUsage.enabled | bool | `true` | Alert on PVC declared capacity usage |
| prometheusRule.rules.pvcUsage.warningFor | string | `"15m"` | Time the warning condition must persist |
| prometheusRule.rules.pvcUsage.warningThreshold | float | `0.8` | Usage ratio at the warning boundary (0 to 1) |
| prometheusRule.rules.volumeFilesystemObservationFailed.enabled | bool | `true` | Alert on failed per-PVC filesystem observations |
| prometheusRule.rules.volumeFilesystemObservationFailed.for | string | `"15m"` | Time the condition must persist |
| prometheusRule.rules.volumeFilesystemObservationStale.enabled | bool | `true` | Alert on stale per-PVC filesystem observations |
| prometheusRule.rules.volumeFilesystemObservationStale.for | string | `"5m"` | Time the condition must persist |
| prometheusRule.rules.volumeMeasurementFailed.enabled | bool | `true` | Alert on failed PVC directory measurements |
| prometheusRule.rules.volumeMeasurementFailed.for | string | `"15m"` | Time the condition must persist |
| prometheusRule.rules.volumeMeasurementStale.enabled | bool | `true` | Alert on stale PVC directory measurements |
| prometheusRule.rules.volumeMeasurementStale.for | string | `"5m"` | Time the condition must persist |
| prometheusRule.targetSelector | object | `{}` | Exact target matchers shared by up and exporter series. An explicit job is required when enabled |
| rbac.create | bool | `true` | Create ClusterRole and ClusterRoleBinding for PV/PVC/node discovery |
| replicaCount | int | `1` | Retained for compatibility. DaemonSet scheduling determines the Pod count. |
| resources | object | `{"limits":{"memory":"128Mi"},"requests":{"cpu":"50m","memory":"128Mi"}}` | CPU and memory resource requests and limits for the exporter container |
| scrapeInterval | string | `"5m"` | Interval between PVC capacity scrapes (maps to `--scrape-interval`) |
| securityContext | object | `{"allowPrivilegeEscalation":false,"capabilities":{"add":["DAC_READ_SEARCH"],"drop":["ALL"]},"readOnlyRootFilesystem":true}` | Container-level security context. Adds CAP_DAC_READ_SEARCH for read-only traversal of host paths |
| service.annotations | object | `{}` | Annotations to add to the Service |
| service.port | int | `8080` | Service port exposed for Prometheus scraping |
| service.type | string | `"ClusterIP"` | Kubernetes Service type |
| serviceAccount.annotations | object | `{}` | Annotations to add to the ServiceAccount |
| serviceAccount.create | bool | `true` | Create a dedicated ServiceAccount for the exporter |
| serviceAccount.name | string | `""` | ServiceAccount name. Generated from the release fullname when empty and create is true |
| serviceMonitor.enabled | bool | `false` | Create a Prometheus Operator ServiceMonitor resource |
| serviceMonitor.honorLabels | bool | `false` | Preserve exporter labels when they conflict with target labels, subject to Prometheus overrideHonorLabels |
| serviceMonitor.interval | string | `"30s"` | Scrape interval for the ServiceMonitor |
| serviceMonitor.labels | object | `{}` | Additional labels for the ServiceMonitor (e.g. release label for Prometheus Operator) |
| serviceMonitor.metricRelabelings | list | `[]` | Prometheus Operator metric relabeling rules applied before ingestion |
| serviceMonitor.namespace | string | `""` | Namespace for the ServiceMonitor. Defaults to the release namespace when empty |
| serviceMonitor.relabelings | list | `[]` | Prometheus Operator target relabeling rules |
| serviceMonitor.scrapeTimeout | string | `"10s"` | Scrape timeout for the ServiceMonitor |
| tolerations | list | `[{"effect":"NoSchedule","key":"node-role.kubernetes.io/control-plane","operator":"Exists"},{"effect":"NoSchedule","key":"node-role.kubernetes.io/master","operator":"Exists"}]` | Tolerations for pod assignment. Default tolerates control-plane/master taints so the DaemonSet runs on all nodes |
| unit | string | `"bytes"` | Output unit for capacity metrics: `bytes`, `kib`, `mib`, `gib` (maps to `--unit`) |

----------------------------------------------
Autogenerated from chart metadata using [helm-docs v1.14.2](https://github.com/norwoodj/helm-docs/releases/v1.14.2)
