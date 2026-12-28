# Quick Start

Get **local-pvc-exporter** running on your Kubernetes cluster in minutes.

## Prerequisites

- A Kubernetes cluster with `hostPath` or `local` PersistentVolumes
- [Helm with OCI support](https://helm.sh/docs/intro/install/) (Helm 3.8+ or Helm 4)
- [kubectl](https://kubernetes.io/docs/tasks/tools/) configured for your cluster

## Install

Container images are published to `ghcr.io/alvarorg14/local-pvc-exporter`. The Helm chart is published to `oci://ghcr.io/alvarorg14/charts/local-pvc-exporter`.

Replace `X.Y.Z` with a stable version. For revision-specific testing, see the development channel in the release guide. [Latest stable release](https://github.com/alvarorg14/local-pvc-exporter/releases/latest) · [Development builds](README.md#releases)

```bash
helm install local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --create-namespace
```

## Install a development version or upgrade

Select an exact development version from a successful Development Release run. The matching chart supplies the image tag through its app version. [Development releases](MAINTENANCE.md#development-releases)

```bash
version=0.0.0-dev.gc43be2b1683d
helm upgrade --install local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --namespace monitoring --create-namespace --version "$version"
```

For an existing release, review the stored values with `helm get values local-pvc-exporter -n monitoring`. Reuse compatible settings with `--reuse-values` and clear any old explicit image pin with `--set-string image.tag=` so the target chart selects its matching image. Move `--listen-address`, `--host-root`, and `--host-root-mount-path` from `extraArgs` to `listenAddress`, `hostRoot`, and `hostRootMountPath` before upgrading. When enabling settings introduced by the target chart, use `--reset-then-reuse-values` to apply the new chart defaults beneath your previous overrides. Correct invalid values before rollout because the exporter rejects them at startup.

Recent observations survive temporary failures until `maxStaleAge`, and readiness waits for successful discovery. The scrape errors metric is a counter. Use `increase()` or `rate()` for error trends. Verify the rollout and runtime metrics using the steps below. If you roll back to an older version, review separately installed dashboards and rules for newer metric families that the older exporter does not emit.

## Enable Prometheus Scraping

If the [Prometheus Operator](https://prometheus-operator.dev/) CRDs are installed, enable the ServiceMonitor on the existing release:

```bash
helm upgrade local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --reuse-values \
  --set serviceMonitor.enabled=true \
  --set serviceMonitor.honorLabels=true
```

`honorLabels` preserves the exporter's PVC `namespace` and `node` labels on conflicts when the Prometheus instance permits it. Enabling it on an existing scrape can change stored series labels.

## Verify

Wait for the DaemonSet pods to initialize:

```bash
kubectl rollout status -n monitoring daemonset/local-pvc-exporter --timeout=2m
kubectl get pods -n monitoring -l app.kubernetes.io/name=local-pvc-exporter
```

Port-forward the named Service port to local port 8080. This works with a custom Service or container port.

```bash
kubectl port-forward -n monitoring svc/local-pvc-exporter 8080:http-metrics
```

In a second terminal, check readiness and the latest collection:

```bash
curl --fail --silent --show-error http://localhost:8080/readyz
curl --fail --silent --show-error http://localhost:8080/metrics |
  grep -E '^local_pvc_(discovery_success|scrape_success|scrape_volumes|last_scrape_attempt_timestamp_seconds) '
```

If initialization or collection fails, inspect the exporter logs:

```bash
kubectl logs -n monitoring -l app.kubernetes.io/name=local-pvc-exporter --tail=20
```

Readiness requires a completed cycle with successful discovery. Once ready, a Pod stays ready if discovery or measurement later fails. Check `local_pvc_scrape_success` for the latest cycle and `local_pvc_discovery_success` to see whether discovery succeeded. If the Service has no ready endpoints, port-forward the exporter Pod directly, including when its readiness probe fails. For a Pod, use the numeric container port from `listenAddress`. For example, with `listenAddress: ":9090"` run `kubectl -n monitoring port-forward pod/<exporter-pod> 8080:9090`.

For a missing or stale PVC metric, port-forward the Pod on the storage node and check the metric's `node` label. Check `local_pvc_volume_scrape_success` and `local_pvc_volume_last_success_timestamp_seconds` for the PVC. A timestamp of zero indicates that its current identity and metadata have no successful measurement. Recent samples can survive an error and expire at `maxStaleAge` (default `30m`).

### Verify the backing filesystem

With the exporter Pod on the storage node port-forwarded, inspect filesystem capacity, available space, and PVC mappings:

```bash
curl --fail --silent --show-error http://localhost:8080/metrics |
  grep -E '^local_pvc_(filesystem_(capacity_bytes|available_bytes|available_ratio)|volume_filesystem_info)\{'
```

Find the PVC by `namespace` and `persistentvolumeclaim` on `local_pvc_volume_filesystem_info`. Two PVCs share a filesystem when both their `node` and `filesystem_id` values match. Look up that pair on `local_pvc_filesystem_available_ratio` to see how much capacity is still available to applications.

If a mapping is missing or stale, check `local_pvc_volume_filesystem_scrape_success` and `local_pvc_volume_filesystem_last_success_timestamp_seconds` for the PVC. A filesystem probe can succeed even when a directory walk fails. A zero filesystem timestamp means there is no valid observation for the current volume identity.

## Try Some PromQL

Once Prometheus is scraping the exporter:

```promql
# PVC usage ratio
local_pvc_used_ratio{namespace="default"}

# PVCs over 80% full
local_pvc_used_ratio > 0.8

# Available space in bytes
local_pvc_available_bytes{persistentvolumeclaim="my-data"}

# Backing filesystems with less than 10% available to applications
local_pvc_filesystem_available_ratio < 0.10

# PVCs whose last backing filesystem observation failed
local_pvc_volume_filesystem_scrape_success == 0
```

## Add dashboards and alerts (optional)

Start with the [monitoring values example](docs/monitoring-values.yaml) from the release you install. Enable the ServiceMonitor and set `honorLabels: true` if you use Prometheus Operator. Set `prometheusRule.targetSelector.job` to the job shown in Prometheus **Targets**. Match the Prometheus Operator's ServiceMonitor and rule selectors with the respective resource labels and namespaces.

Enable `dashboards.enabled` if your Grafana dashboard sidecar watches the dashboard ConfigMap namespace and discovery label. Enable `prometheusRule.enabled` to deploy the alerts. The two options work independently of the ServiceMonitor. Apply your existing values along with your monitoring values.

```bash
helm upgrade local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z --namespace monitoring -f monitoring-values.yaml
```

You can also import the three JSON dashboards from the release manually and select your Prometheus datasource, exporter job, prefix, and unit in Grafana. For manual import, standalone Prometheus rules, and label conflict settings, see the [monitoring guide](docs/monitoring.md).

## Common Tweaks

Change the output unit or scrape interval on the existing release:

```bash
helm upgrade local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --reuse-values \
  --set unit=gib \
  --set scrapeInterval=2m
```

### Monitor selected namespaces and StorageClasses

Add either include list, or both, to your Helm values. With both lists, a PVC must match one namespace and one StorageClass. Empty lists allow every value in that category.

```yaml
discovery:
  includeNamespaces: [database, applications]
  includeStorageClasses: [local-path]
```

Apply your values with `helm upgrade --reuse-values -f storage-values.yaml` alongside the release, chart, version, and namespace options from the examples above. If you also use an exclusion list, a matching exclusion wins. Check `local_pvc_scrape_volumes` after the DaemonSet rollout.

### Change the exporter HTTP port

Set `listenAddress` for the exporter container and `service.port` for the Service. The probes and Service route to the named container port automatically.

```yaml
listenAddress: ":9090"
service:
  port: 8080
```

### Restrict the k3s host mount

If your PV directories are under `/var/lib/rancher/k3s/storage`, save the following as `storage-values.yaml` and pass `-f storage-values.yaml` to your install or upgrade command. Use the actual storage subtree for your cluster.

```yaml
hostRoot: /host
hostRootMountPath: /var/lib/rancher/k3s/storage
discovery:
  requireHostPathNodeAffinity: true
```

Strict discovery requires every monitored hostPath PV to have affinity that matches its storage node. If you have hostPath PVs without affinity, omit the `discovery` section to keep directory-based discovery. Check the [node placement and mount reference](README.md#node-placement) before enabling strict mode.

## Uninstall

```bash
helm uninstall local-pvc-exporter -n monitoring
```

## Next Steps

- Full configuration reference: [README.md](README.md#%EF%B8%8F-configuration)
- Metrics details: [README.md](README.md#-metrics)
- Troubleshooting missing PVCs or permission errors: [README.md](README.md#-troubleshooting)
