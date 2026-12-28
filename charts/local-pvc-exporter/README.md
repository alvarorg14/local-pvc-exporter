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

For k3s, the values below mount the storage subtree read-only and enable strict discovery. Adjust the subtree to match your PV paths, and configure matching affinity on the hostPath PVs you want to monitor.

```yaml
hostRoot: /host
hostRootMountPath: /var/lib/rancher/k3s/storage
discovery:
  requireHostPathNodeAffinity: true
```

The chart grants `list` on PVs and PVCs and `get` on Nodes. If you supply your own RBAC, grant these same read-only permissions. See the [discovery and troubleshooting guide](../../README.md#node-placement) for binding, path, and affinity details.

## Collector health and freshness

`discoveryTimeout` defaults to `1m` and covers the entire discovery phase, including Kubernetes requests. `duTimeout` applies to each measurement from the time a worker starts it.

`maxStaleAge` defaults to `30m` and applies independently to directory measurements, backing filesystem statistics, and PVC-to-filesystem mappings. Recent successful observations survive temporary failures until they reach this age. Increase it if long scrape intervals or large volumes can leave healthy samples older than the default. Use positive Go durations for these settings. An upgrade that reuses values from an earlier chart receives these defaults.

Backing filesystem metrics and PVC mappings are collected by default. `metricPrefix` applies to all metric families, and `unit` also applies to the filesystem space gauges. See the [backing filesystem metric reference](../../README.md#backing-filesystem-metrics).

The DaemonSet becomes ready after its first completed cycle with successful discovery, including cycles that discover zero volumes or have individual measurement failures. Check the [exporter health metrics](../../README.md#exporter-health) to monitor later cycles.

## Values
| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` | Affinity rules for pod assignment |
| discovery.requireHostPathNodeAffinity | bool | `false` | Require matching node affinity on hostPath PersistentVolumes |
| discoveryTimeout | string | `"1m"` | Timeout for volume discovery (maps to `--discovery-timeout`) |
| duConcurrency | int | `4` | Maximum concurrent du operations per scrape (maps to `--du-concurrency`) |
| duTimeout | string | `"10m"` | Timeout for a single du operation (maps to `--du-timeout`) |
| extraArgs | list | `[]` | Extra command-line arguments passed to the exporter |
| extraEnv | list | `[]` | Extra environment variables for the exporter container |
| fullnameOverride | string | `""` | Override the full release name used for all resources |
| hostRoot | string | `"/host"` | Mount point of the host filesystem inside the pod (maps to `--host-root`) |
| hostRootMountPath | string | `"/"` | Host path mounted read-only at hostRoot (maps to `--host-root-mount-path`) |
| image.pullPolicy | string | `"IfNotPresent"` | Image pull policy |
| image.repository | string | `"ghcr.io/alvarorg14/local-pvc-exporter"` | Container image repository |
| image.tag | string | `""` | Image tag. Defaults to the chart appVersion when empty |
| imagePullSecrets | list | `[]` | Secrets for pulling images from private registries |
| listenAddress | string | `":8080"` | HTTP listen address for metrics and health endpoints (maps to `--listen-address`) |
| maxStaleAge | string | `"30m"` | Maximum age of exposed storage measurements (maps to `--max-stale-age`) |
| metricPrefix | string | `"local_pvc"` | Prefix for all exported metrics (maps to `--metric-prefix`) |
| nameOverride | string | `""` | Override the chart name used in labels and resource names |
| nodeSelector | object | `{}` | Node labels for pod assignment |
| podAnnotations | object | `{}` | Annotations to add to exporter pods |
| podLabels | object | `{}` | Labels to add to exporter pods |
| podSecurityContext | object | `{"runAsGroup":0,"runAsUser":0}` | Pod-level security context. Default runs as root to traverse PVC data directories with restrictive permissions |
| rbac.create | bool | `true` | Create ClusterRole and ClusterRoleBinding for PV/PVC/node discovery |
| replicaCount | int | `1` | Number of DaemonSet pods. Ignored: the chart deploys a DaemonSet, one pod per node. |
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
| serviceMonitor.interval | string | `"30s"` | Scrape interval for the ServiceMonitor |
| serviceMonitor.labels | object | `{}` | Additional labels for the ServiceMonitor (e.g. release label for Prometheus Operator) |
| serviceMonitor.namespace | string | `""` | Namespace for the ServiceMonitor. Defaults to the release namespace when empty |
| serviceMonitor.scrapeTimeout | string | `"10s"` | Scrape timeout for the ServiceMonitor |
| tolerations | list | `[{"effect":"NoSchedule","key":"node-role.kubernetes.io/control-plane","operator":"Exists"},{"effect":"NoSchedule","key":"node-role.kubernetes.io/master","operator":"Exists"}]` | Tolerations for pod assignment. Default tolerates control-plane/master taints so the DaemonSet runs on all nodes |
| unit | string | `"bytes"` | Output unit for capacity metrics: `bytes`, `kib`, `mib`, `gib` (maps to `--unit`) |

----------------------------------------------
Autogenerated from chart metadata using [helm-docs v1.14.2](https://github.com/norwoodj/helm-docs/releases/v1.14.2)
