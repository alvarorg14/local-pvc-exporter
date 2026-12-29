<div align="center">

# 💾 Local PVC Exporter

<h3>Per PVC storage metrics for Kubernetes</h3>

<sub><em>When kubelet stats aren't enough</em></sub>

<br>

[![CI](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/ci.yml/badge.svg)](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/ci.yml)
[![Vulnerability Scan](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/vuln.yml/badge.svg)](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/vuln.yml)
[![Release](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/auto-release.yml/badge.svg)](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/auto-release.yml)
[![Latest Release](https://img.shields.io/github/v/release/alvarorg14/local-pvc-exporter)](https://github.com/alvarorg14/local-pvc-exporter/releases)
[![Go Version](https://img.shields.io/github/go-mod/go-version/alvarorg14/local-pvc-exporter)](https://github.com/alvarorg14/local-pvc-exporter/blob/main/go.mod)
[![Go Report Card](https://img.shields.io/badge/Go_Report_Card-view-00ADD8?logo=go&logoColor=white)](https://goreportcard.com/report/github.com/alvarorg14/local-pvc-exporter)
[![License](https://img.shields.io/github/license/alvarorg14/local-pvc-exporter)](https://github.com/alvarorg14/local-pvc-exporter/blob/main/LICENSE)
[![GHCR](https://img.shields.io/badge/GHCR-ghcr.io%2Falvarorg14%2Flocal--pvc--exporter-blue)](https://github.com/alvarorg14/local-pvc-exporter/pkgs/container/local-pvc-exporter)
[![Helm OCI](https://img.shields.io/badge/Helm-oci%3A%2F%2Fghcr.io%2Falvarorg14%2Fcharts%2Flocal--pvc--exporter-0F1689)](https://github.com/alvarorg14/local-pvc-exporter/pkgs/container/charts%2Flocal-pvc-exporter)
[![PRs Welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg)](https://github.com/alvarorg14/local-pvc-exporter/pulls)

<br>

[![Go](https://img.shields.io/badge/Go-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev/)
[![Kubernetes](https://img.shields.io/badge/Kubernetes-326CE5?style=for-the-badge&logo=kubernetes&logoColor=white)](https://kubernetes.io/)
[![Prometheus](https://img.shields.io/badge/Prometheus-E6522C?style=for-the-badge&logo=prometheus&logoColor=white)](https://prometheus.io/)
[![Helm](https://img.shields.io/badge/Helm-0F1689?style=for-the-badge&logo=helm&logoColor=white)](https://helm.sh/)
[![Docker](https://img.shields.io/badge/Docker-2496ED?style=for-the-badge&logo=docker&logoColor=white)](https://www.docker.com/)

<br>

[Quick Start](#-quick-start-helm) · [Metrics](#-metrics) · [Configuration](#%EF%B8%8F-configuration) · [Contributing](#-contributing)

</div>

---

## 📋 Table of Contents

- [Overview](#-overview)
- [Why local-pvc-exporter?](#-why-local-pvc-exporter)
- [Features](#-features)
- [Metrics](#-metrics)
- [Quick Start (Helm)](#-quick-start-helm)
- [Configuration](#%EF%B8%8F-configuration)
- [How It Works](#-how-it-works)
- [Grafana dashboards and Prometheus alerts](#grafana-dashboards-and-prometheus-alerts)
- [Local Development](#-local-development)
- [Troubleshooting](#-troubleshooting)
- [Example PromQL](#-example-promql)
- [Contributing](#-contributing)
- [Releases](#releases)
- [Security](#-security)
- [License](#-license)

---

## 📖 Overview

A Prometheus exporter for **per-PVC storage metrics** on Kubernetes clusters where `kubelet_volume_stats_*` metrics are missing or inaccurate.

The exporter runs as a **DaemonSet** and reports each PVC's declared PV capacity, its measured directory usage, and capacity and inode statistics for the filesystem that backs it.

## 🤔 Why local-pvc-exporter?

Designed for **hostPath** and **local** PersistentVolumes — common in k3s and edge deployments — where:

- `hostPath` PVs do not emit `kubelet_volume_stats_*` metrics at all
- `local` PVs report filesystem-level stats instead of per-volume usage

## ✨ Features

- Per-PVC metrics for `hostPath` and `local` volume types
- Du-style used capacity measurement (inode de-duplication, single-filesystem boundary)
- Shared backing filesystem capacity, inode consumption, and PVC-to-filesystem mapping
- Configurable discovery filters, metric prefix, scrape interval, and output unit
- Prometheus-compatible `/metrics` endpoint
- Helm chart with RBAC, DaemonSet, Service, and optional ServiceMonitor and ingress NetworkPolicy
- Runs in a distroless container as root with only `CAP_DAC_READ_SEARCH` for read-only PVC traversal

## 📊 Metrics

The default metric prefix is `local_pvc`. The PVC and filesystem space gauges use the configured unit as their suffix, as in `local_pvc_used_kib` and `local_pvc_filesystem_free_kib`. Ratios, inode counts, information, and health gauges have fixed suffixes.

### Storage metrics

| Gauge | Description |
|-------|-------------|
| `local_pvc_capacity_bytes` | Declared storage capacity from the PV specification |
| `local_pvc_used_bytes` | Measured used capacity (du-style) |
| `local_pvc_available_bytes` | Declared PV capacity minus measured usage, clamped at zero |
| `local_pvc_used_ratio` | Measured usage divided by declared capacity. Zero when capacity is zero and above 1 when usage exceeds capacity. |
| `local_pvc_inodes_used` | Distinct inodes counted by the walk of the PVC data path |
| `local_pvc_inodes` | Total inodes on the backing filesystem |
| `local_pvc_inodes_free` | Free inodes on the backing filesystem |

Storage and per-volume health metrics share the labels `persistentvolumeclaim`, `namespace`, `persistentvolume`, `storageclass`, `node`, and `volume_type`. The legacy `local_pvc_inodes` and `local_pvc_inodes_free` gauges repeat filesystem totals and free counts for each PVC. Use the deduplicated inode gauges below to monitor filesystem inode consumption.

### Backing filesystem metrics

Declared PV capacity describes the storage specified for the volume and may be unenforced. Measured PVC usage counts allocated blocks under the PVC directory. Backing filesystem statistics describe the allocation domain containing that directory, including data outside the PVCs monitored by the exporter.

For example, two PVCs on a 100 GiB filesystem might each declare 50 GiB and use 30 GiB. If other data occupies another 35 GiB, the filesystem has at most 5 GiB available to applications. Both PVCs are at 60% of their declared capacity and both face the same filesystem pressure.

| Gauge | Description |
|-------|-------------|
| `local_pvc_filesystem_capacity_bytes` | Total backing filesystem capacity |
| `local_pvc_filesystem_used_bytes` | Allocated space, calculated as capacity minus total free space |
| `local_pvc_filesystem_free_bytes` | All free space, including any reserved space |
| `local_pvc_filesystem_available_bytes` | Space available to unprivileged users |
| `local_pvc_filesystem_used_ratio` | Allocated space divided by total capacity |
| `local_pvc_filesystem_available_ratio` | Available space divided by total capacity |
| `local_pvc_filesystem_inodes_total` | Total filesystem inodes |
| `local_pvc_filesystem_inodes_used` | Total filesystem inodes minus free inodes |
| `local_pvc_filesystem_inodes_free` | Free filesystem inodes |
| `local_pvc_filesystem_inodes_used_ratio` | Used inodes divided by total inodes |
| `local_pvc_filesystem_scrape_success` | 1 if any associated PVC successfully observed this filesystem in the latest completed cycle with successful discovery |
| `local_pvc_filesystem_last_success_timestamp_seconds` | Unix timestamp of the newest successful observation retained for this filesystem |

These gauges use only `node` and `filesystem_id`. Each pair gets one set of metrics, using all values from the newest valid observation among the currently eligible PVCs. Equal timestamps are resolved by ordering the PVC label values. The exporter omits byte ratios when capacity is zero and filesystem inode metrics when inode accounting is unavailable or invalid.

Reserved blocks and other allocation restrictions can make available space smaller than total free space. Available space is the gauge to watch for workloads running as unprivileged users. Space reported as available belongs to the filesystem and may be consumed by other PVCs or workloads.

`local_pvc_volume_filesystem_info` is a gauge with value 1 that maps a PVC to its last verified backing filesystem. It carries the six PVC labels plus `filesystem_id`. Use the mapping to join PVC and filesystem metrics.

#### Filesystem identity and scope

The exporter obtains the device major and minor numbers, filesystem type, and filesystem ID from the open PVC directory. When the kernel leaves the filesystem ID empty, the label still includes the device and filesystem type. The label is node-local and may change after a reboot, remount, or storage reconfiguration.

The exporter observes the filesystem containing each eligible PVC's root. The directory walk skips other filesystem devices, and nested mounts do not produce additional mappings. Node Exporter remains the source for general node filesystem monitoring, including mounts that have no eligible PVCs. Raw block volumes and CSI and network filesystem discovery are outside this exporter's scope.

Filesystem identities reflect the kernel's accounting domains. Subvolumes, quotas, shared pools, and network filesystems can yield distinct identities for shared storage or different accounting views under a single identity. If PVCs report different capacities under the same identity in one cycle, the exporter logs one warning per affected filesystem and selects the newest observation. It reports no physical disk or storage pool inventory.

### Exporter health

| Metric | Type | Description |
|--------|------|-------------|
| `local_pvc_discovery_success` | Gauge | 1 when discovery succeeded in the latest completed attempt |
| `local_pvc_scrape_success` | Gauge | 1 when discovery, every eligible PVC directory measurement, and every backing filesystem observation succeeded. Successful empty discovery also reports 1. |
| `local_pvc_scrape_duration_seconds` | Gauge | Duration of the latest completed attempt, including failures |
| `local_pvc_scrape_errors_total` | Counter | Counts failed discovery cycles and failed volume attempts since process start. A volume attempt counts once even if both the directory walk and filesystem observation fail. |
| `local_pvc_last_scrape_timestamp_seconds` | Gauge | Unix timestamp of the latest completed cycle with successful discovery, including cycles with measurement failures |
| `local_pvc_last_scrape_attempt_timestamp_seconds` | Gauge | Unix timestamp of the latest completed attempt, including discovery failures |
| `local_pvc_scrape_volumes` | Gauge | Eligible volume count from the most recent cycle with successful discovery |
| `local_pvc_scrape_interval_seconds` | Gauge | Configured background collection interval |

Global health metrics have no PVC labels. Before initialization the interval reflects the configuration and the other globals start at zero.

### Per-volume health

| Gauge | Description |
|-------|-------------|
| `local_pvc_volume_scrape_success` | 1 or 0 for success or failure in the volume's last measurement attempt |
| `local_pvc_volume_last_success_timestamp_seconds` | Unix completion timestamp of the volume's last successful measurement, or zero when there is no success for its current identity and metadata |
| `local_pvc_volume_scrape_duration_seconds` | Duration of the last measurement attempt, including timeouts and excluding time waiting for a worker |
| `local_pvc_volume_filesystem_scrape_success` | 1 or 0 for success or failure in the PVC's last backing filesystem observation |
| `local_pvc_volume_filesystem_last_success_timestamp_seconds` | Unix timestamp of the PVC's last valid filesystem probe, or zero when none exists for its current identity |

Discovery failures preserve the last known volume set, count, and per-volume health. After successful discovery, the new snapshot contains only currently eligible volumes.

### Resource sizing

The chart requests 50m CPU and 128 MiB memory and limits memory to 128 MiB. Directory walks keep a set of visited inodes. Memory use depends on the number of filesystem objects and simultaneous walks, and very large volumes can exceed the default limit. If observed RSS approaches the limit or Pods are OOM-killed, lower `duConcurrency` or raise the memory request and limit based on a representative run. Use discovery filters to restrict the monitored set when appropriate.

Compare `scrape_duration_seconds` with `scrape_interval_seconds` and inspect per-volume walk durations and errors. Increase the collection interval when scans load the node, or raise `duTimeout` if healthy walks regularly exceed it. Choose `maxStaleAge` to accommodate the collection cadence and the outage window you want to tolerate, and align alert freshness thresholds with that window. [Benchmark workloads and measured results](docs/validation/roadmap-readiness.md#performance)

## 🚀 Quick Start (Helm)

> **New here?** See [QUICKSTART.md](QUICKSTART.md) for a step-by-step get-running guide.

The Helm chart at `oci://ghcr.io/alvarorg14/charts/local-pvc-exporter` uses the image at `ghcr.io/alvarorg14/local-pvc-exporter` with the same exact version. Stable images have `X.Y.Z`, `X.Y`, and `latest` tags.

```bash
helm install local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --create-namespace
```

To create a ServiceMonitor, install the Prometheus Operator CRDs first:

```bash
helm install local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --create-namespace \
  --set serviceMonitor.enabled=true
```

For chart values and source testing, see the [Helm chart reference](charts/local-pvc-exporter/README.md).

## ⚙️ Configuration

For the standalone exporter, explicit CLI flags take precedence over environment variables, which take precedence over built-in defaults. The last occurrence of a repeated valid flag wins. An empty list flag such as `--include-namespaces=` clears the corresponding environment list.

Use first-class values for Helm deployments. Arguments generated by the chart take precedence over matching `extraEnv` entries. The chart renders flags for nonempty discovery lists. Empty lists leave the exporter default in effect unless you supply that filter through `extraArgs` or `extraEnv`. Non-conflicting `extraArgs` are appended after generated flags. Set the manifest-coupled options through `listenAddress`, `hostRoot`, and `hostRootMountPath`.

| Flag / Env | Default | Description |
|------------|---------|-------------|
| `--metric-prefix` / `METRIC_PREFIX` | `local_pvc` | Prefix for all metrics |
| `--scrape-interval` / `SCRAPE_INTERVAL` | `5m` | Interval between PVC scans. Minimum `1s`. |
| `--discovery-timeout` / `DISCOVERY_TIMEOUT` | `1m` | Maximum duration of discovery, including PV, PVC, and Node requests. Must be positive. |
| `--max-stale-age` / `MAX_STALE_AGE` | `30m` | Maximum age of exposed directory measurements, backing filesystem statistics, and PVC mappings. Must be positive. |
| `--unit` / `UNIT` | `bytes` | Output unit: `bytes`, `kib`, `mib`, `gib` |
| `--listen-address` / `LISTEN_ADDRESS` | `:8080` | TCP address for metrics and health endpoints. Numeric port from 1 to 65535. |
| `--host-root` / `HOST_ROOT` | `/host` | Host filesystem mount inside the exporter container |
| `--host-root-mount-path` / `HOST_ROOT_MOUNT_PATH` | `/` | Original directory on the node mounted at `--host-root` |
| `--require-hostpath-node-affinity` / `REQUIRE_HOSTPATH_NODE_AFFINITY` | `false` | Require matching node affinity on `hostPath` PVs |
| `--node-name` / `NODE_NAME` | *(required)* | Node name (set via downward API in Helm) |
| `--du-concurrency` / `DU_CONCURRENCY` | `4` | Max concurrent du operations. Minimum `1`. |
| `--du-timeout` / `DU_TIMEOUT` | `10m` | Per-volume du timeout. Must be greater than zero. |
| `--kubeconfig` / `KUBECONFIG` | *(empty)* | Kubeconfig path (in-cluster if empty) |

Effective configuration is validated before startup. A valid flag can override a malformed environment value for the same setting. Set durations using Go syntax such as `90s`, `1m30s`, or `2h`. Set concurrency to a positive integer. Excessive concurrency can increase filesystem I/O and memory use. A short `maxStaleAge` combined with a long `scrapeInterval` can intentionally expire samples between collections.

Metric prefixes must match `^[a-zA-Z_:][a-zA-Z0-9_:]*$`. Prefer prefixes without colons to follow Prometheus naming conventions. Valid listen addresses include `:8080`, `0.0.0.0:9090`, and `[::]:9090`. Use a Pod IP-accessible listen address in Kubernetes so Services and probes can reach the exporter. Loopback addresses such as `127.0.0.1:8080` suit standalone use.

### Discovery filters

Every list defaults to empty. Pass comma-separated strings through CLI flags and environment variables, or YAML lists through Helm. The exporter trims whitespace around list entries and deduplicates entries. Empty elements within a list are invalid. Paths containing commas cannot be written in this format.

| CLI flag | Environment variable | Helm value |
|---|---|---|
| `--include-namespaces` | `INCLUDE_NAMESPACES` | `discovery.includeNamespaces` |
| `--exclude-namespaces` | `EXCLUDE_NAMESPACES` | `discovery.excludeNamespaces` |
| `--include-storage-classes` | `INCLUDE_STORAGE_CLASSES` | `discovery.includeStorageClasses` |
| `--exclude-storage-classes` | `EXCLUDE_STORAGE_CLASSES` | `discovery.excludeStorageClasses` |
| `--volume-types` | `VOLUME_TYPES` | `discovery.volumeTypes` |
| `--include-paths` | `INCLUDE_PATHS` | `discovery.includePaths` |
| `--exclude-paths` | `EXCLUDE_PATHS` | `discovery.excludePaths` |

A volume must satisfy every configured category and all existing binding, affinity, and path checks. An empty include list allows every value. A nonempty include list allows any matching entry. An exclusion overrides an inclusion in the same category.

- **Namespaces** match the bound PVC's namespace exactly.
- **StorageClasses** match the resolved `storageclass` label exactly, including values from legacy annotations. Use `@none` to select classless volumes. Their exported label stays empty.
- **Volume types** accept `hostpath` and `local`. An empty list allows both.
- **Paths** match the normalized path declared in the PV on the node. `/mnt/storage` matches itself and `/mnt/storage/pvc-123`, while `/mnt/storage-backup` remains outside the selection. Use absolute paths without `..` components or NUL characters. A PV under a restricted host mount uses its original node-side path in these filters. All matching is literal.

Path filters select volumes for monitoring. Filesystem aliases and symlinks can resolve to other locations within the mounted tree. To limit filesystem visibility, restrict `hostRootMountPath` and keep the mount read-only.

Filters reduce measurement work and exported series. Kubernetes PV and PVC listing scope and RBAC requirements stay the same. `local_pvc_scrape_volumes` counts eligible volumes after filtering. Successful empty discovery can initialize readiness. Intentional exclusions neither increment scrape errors nor retain PVC storage, health, or mapping samples. A shared filesystem remains observable while an eligible volume is associated with it. Its capacity and usage describe the entire filesystem, including data belonging to excluded PVCs.

Restart the exporter to apply new filters. A Helm upgrade usually triggers the DaemonSet rollout automatically.

#### Deployment examples

Monitor k3s `local-path` volumes with a host mount restricted to the storage subtree. Enable strict hostPath affinity only if the relevant PVs provide valid required node affinity.

```yaml
hostRootMountPath: /var/lib/rancher/k3s/storage
discovery:
  includeStorageClasses: [local-path]
  volumeTypes: [hostpath]
serviceMonitor:
  enabled: true
  honorLabels: true
```

Select application namespaces and omit temporary directories.

```yaml
discovery:
  includeNamespaces: [database, monitoring, applications]
  excludePaths: [/mnt/local-storage/temporary]
```

Monitor dedicated local storage.

```yaml
hostRootMountPath: /mnt/local-storage
discovery:
  volumeTypes: [local]
  includeStorageClasses: [local-storage]
```

### HTTP ports, probes, and Prometheus

```yaml
listenAddress: ":9090"
service:
  port: 8080
serviceMonitor:
  enabled: true
  honorLabels: true
```

In this example, the container listens on 9090 and the Service exposes 8080. The Service, probes, and ServiceMonitor use the `http-metrics` port name. Set `probes.liveness` and `probes.readiness` timing values to tune the `/healthz` and `/readyz` checks. [Helm values reference](charts/local-pvc-exporter/README.md#values)

The ServiceMonitor is optional and requires the Prometheus Operator CRDs. `serviceMonitor.honorLabels: true` preserves exporter labels such as the PVC `namespace` and `node` when they conflict with target labels. The default `false` lets Prometheus rename conflicting exporter labels to `exported_*`. An administrator can force this behavior with `overrideHonorLabels`. Use `serviceMonitor.relabelings` for standard target relabeling and `serviceMonitor.metricRelabelings` for changes to scraped labels or samples before ingestion. [Prometheus Operator API](https://prometheus-operator.dev/docs/api-reference/api/)

The exporter's `scrapeInterval` schedules background collection. `duTimeout` bounds one volume measurement. Prometheus requests read the cached snapshot independently at `serviceMonitor.interval`. Set the HTTP `serviceMonitor.scrapeTimeout` no higher than its scrape interval.

### Restrict exporter ingress

```yaml
networkPolicy:
  enabled: true
  ingressFrom:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: monitoring
      podSelector:
        matchLabels:
          app.kubernetes.io/name: prometheus
```

Match the selectors to your Prometheus deployment. The optional ingress policy also accepts standard Kubernetes `ipBlock` peers and uses the actual exporter TCP port. With no peers it allows no ingress from ordinary application workloads under this policy. Enforcement requires a compatible network plugin. Policies are additive, and node-originated traffic follows Kubernetes and network plugin semantics. Allow Prometheus through the effective policy. The chart's policy leaves egress and application-layer authentication outside its scope. [Kubernetes NetworkPolicies](https://kubernetes.io/docs/concepts/services-networking/network-policies/)

## 🔧 How It Works

```mermaid
flowchart LR
  subgraph node [Each Node]
    api[K8s API] --> disc[Discover hostPath/local PVs]
    disc --> du[Filesystem probe and du walk per PVC path]
    du --> cache[Immutable metric snapshot]
    cache --> metrics["/metrics"]
  end
  prom[Prometheus] --> metrics
```

1. Each DaemonSet pod lists PVs and PVCs. Both must be `Bound`. The PV's claim reference must match the PVC's namespace, name, and UID, and the PVC must point back to the PV. A bound PVC can be measured while its workload is stopped.
2. The exporter checks node affinity and maps the PV's directory beneath the configured host mount.
3. A bounded worker pool opens each PVC directory, probes its backing filesystem, and walks the directory to measure allocated blocks and inodes. The discovery deadline covers the entire discovery stage. Each volume attempt gets its own deadline when a worker starts it. Cancellation is cooperative and a blocking operating system filesystem call may delay it.
4. The collector publishes one immutable snapshot when a cycle completes. Each `/metrics` request reads that snapshot without waiting for discovery or measurements. Collection runs immediately at startup. When a cycle outlasts the configured interval, the next cycle can start as soon as the current one finishes, and the ticker coalesces missed intervals.

A successful filesystem probe stays valid if the directory walk later fails or times out. A filesystem counter validation error can likewise leave legacy PVC metrics available. Failed attempts can retain recent samples when the PV and PVC UIDs, node, path, volume type, labels, and declared capacity still match. A known change of backing filesystem invalidates older measurements for that PVC. Discovery errors retain observations and health for the last known eligible volumes. A completed cycle with successful discovery drops mappings for deleted or ineligible volumes and removes filesystems with no associated eligible volumes.

PVC storage and filesystem statistics expire independently at `maxStaleAge`, including during an ongoing or stalled collection. A PVC's mapping expires based on that PVC's own last valid filesystem probe, even if another PVC keeps the shared filesystem statistics fresh. Health and last success timestamps remain visible for diagnosis. Increase the age limit on deployments with long scrape intervals or large volumes that take longer to scan.

Directory-backed `hostPath` and `local` PVs support `Filesystem` mode, including when `volumeMode` is omitted. Raw block, CSI, and NFS volumes are excluded, along with paths that point to files, devices, or sockets. The `storageclass` label comes from the PV, the PVC, or their legacy StorageClass annotations, in that order. The StorageClass resource can be absent.

### Node placement

Local PVs require valid `nodeAffinity.required`. HostPath PVs use it whenever it is configured. The exporter evaluates the current Node's labels and `metadata.name` field, with all requirements in a term matching together and any matching term satisfying the selector. A hostname label can differ from the Node name. Invalid affinity excludes the PV.

By default, hostPath PVs with no node affinity are eligible wherever the directory exists and can be opened. Identical paths on multiple nodes can produce duplicate metrics. Set `discovery.requireHostPathNodeAffinity: true` to exclude hostPath PVs without matching affinity. In either mode, use affinity that identifies the actual storage node. A selector that matches several nodes can still produce duplicate metrics.

Custom RBAC must allow cluster-wide `list` on PVs and PVCs and `get` on the Node metadata the exporter uses. Each discovery cycle fetches the configured Node at most once, when an eligible PV needs affinity evaluation.

### Restrict the host mount

For a k3s cluster that stores PV data under `/var/lib/rancher/k3s/storage`, use the following values to limit the read-only mount and enable strict hostPath discovery.

```yaml
hostRoot: /host
hostRootMountPath: /var/lib/rancher/k3s/storage
discovery:
  requireHostPathNodeAffinity: true
```

Set `hostRootMountPath` to the actual storage subtree on your nodes. A PV at `/var/lib/rancher/k3s/storage/pvc-example` maps to `/host/pvc-example`. Paths outside that subtree, relative paths, and paths containing `..` are rejected. The example requires appropriate node affinity on every monitored hostPath PV. Leave strict mode disabled if those PVs rely on directory-based discovery.

The exporter resolves paths using the mounted directory as the filesystem root. Intermediate relative symlinks may resolve within that root. The volume directory itself must be a directory entry, and measurement skips symlinks inside it. Limit the mounted subtree and keep the mount read-only. Filesystem validation cannot constrain administrator-controlled mounts under that subtree.

#### Recursive read-only mounts

The chart omits `recursiveReadOnly` by default. `hostRootRecursiveReadOnly: Disabled` uses ordinary read-only behavior. `IfPossible` requests recursive read-only and can fall back to ordinary read-only. `Enabled` requires recursive enforcement and can prevent Pod startup if the cluster or runtime cannot apply it. Recursive read-only mounts are stable since Kubernetes 1.33 and require support from the host kernel and container runtime. [Kubernetes volume mounts](https://kubernetes.io/docs/concepts/storage/volumes/#recursive-read-only-mounts)

On compatible nodes, combine a restricted host mount with recursive read-only and the optional runtime-default seccomp profile. Enable strict discovery when the relevant hostPath PVs provide matching affinity.

```yaml
hostRoot: /host
hostRootMountPath: /var/lib/rancher/k3s/storage
hostRootRecursiveReadOnly: Enabled
discovery:
  requireHostPathNodeAffinity: true
podSecurityContext:
  runAsUser: 0
  runAsGroup: 0
  seccompProfile:
    type: RuntimeDefault
```

## Grafana dashboards and Prometheus alerts

- [Persistent Volumes](charts/local-pvc-exporter/dashboards/persistent-volumes.json) shows PVC sizes, measured usage and growth, and shared filesystem space.
- [Backing Filesystems](charts/local-pvc-exporter/dashboards/backing-filesystems.json) shows actual available space and inode pressure, including filesystems nearing exhaustion while their PVCs are within declared capacity.
- [Exporter Health](charts/local-pvc-exporter/dashboards/exporter-health.json) shows reachability, collection failures, and measurement freshness.

Import the dashboards into Grafana or enable `dashboards.enabled` to deploy ConfigMaps for a Grafana dashboard sidecar. Enable `prometheusRule.enabled` with an explicit target selector for Prometheus Operator, or render standard rule files for standalone Prometheus. [Monitoring guide](docs/monitoring.md)

![Shipped Grafana dashboard showing backing filesystem space and inode pressure](assets/grafana-backing-filesystems.png)

Grafana 13.4.1 with Prometheus 3.17.0 and synthetic monitoring data. [Persistent Volumes capture](assets/grafana-dashboard.png) · [Exporter Health capture](assets/grafana-exporter-health.png)

## 💻 Local Development

Use the Go version in [`go.mod`](go.mod) and the [CI tool pins](.github/scripts/install-tools.sh).

Run `make help` to list all available targets:

```bash
# Run tests (go test -race ./...)
make test

# Build binary to bin/local-pvc-exporter
make build

# Lint (golangci-lint run)
make lint

# Run locally against the current kubeconfig
make run
```

See [AGENTS.md](AGENTS.md) for architecture details and AI assistant guidelines.

## 🔍 Troubleshooting

### Initialization and scrape health

`/healthz` reports process liveness. `/readyz` returns 503 until the first completed cycle with successful discovery. Empty discovery and cycles with individual measurement failures qualify. Once initialized, readiness stays successful through subsequent failures.

`/metrics` is available directly on the Pod throughout initialization and during failures. Kubernetes Services and ServiceMonitors may exclude an unready Pod. To see the first attempts and errors, port-forward the Pod directly.

### A PVC is missing or appears on the wrong node

Check the PV and PVC with `kubectl get pv <pv> -o yaml` and `kubectl -n <namespace> get pvc <pvc> -o yaml`. Verify that both are Bound and that the PV's claim reference UID matches the current PVC. Compare the PV's required selector against `kubectl get node <node> --show-labels`, and check the exporter logs for invalid affinity or paths outside the host mount. If a hostPath PVC appears on several nodes, check for identical paths or an affinity selector that matches several nodes.

Check the effective filters in the startup log and compare the PVC namespace, resolved StorageClass, source type, and declared host path.

On a node that matches affinity, a missing or inaccessible directory is a measurement error. Confirm that the storage directory exists inside the configured read-only mount and that the exporter can read it. For hostPath PVs without affinity, inspect each exporter's metrics individually when checking placement.

### Permission denied during a volume measurement

If logs show errors like `open .../pgdata: permission denied`, the exporter cannot traverse directories owned by other UIDs with restrictive modes (e.g. PostgreSQL `pgdata` at `0700`). The default Helm values run the container as root with only `CAP_DAC_READ_SEARCH` added — this bypasses read/execute permission checks without granting write access. The host filesystem mount remains read-only.

Confirm that `scrape complete` reports the expected volume count and `scrape_success=true`. Check the affected PVCs for `local_pvc_volume_scrape_success == 1` and a recent measurement timestamp.

## 📉 Example PromQL

```promql
# PVC usage ratio
local_pvc_used_ratio{namespace="default"}

# PVCs over 80% full
local_pvc_used_ratio > 0.8

# Available space in bytes
local_pvc_available_bytes{persistentvolumeclaim="my-data"}
```

Prometheus `up` measures HTTP scrape reachability. Use the background collection gauges to check discovery, measurement success, and freshness.

```promql
# Discovery failed or has yet to complete
local_pvc_discovery_success == 0

# Latest collection was unsuccessful or has yet to complete
local_pvc_scrape_success == 0

# Individual volume measurement failures
local_pvc_volume_scrape_success == 0

# Recent discovery and measurement errors
increase(local_pvc_scrape_errors_total[15m])

# Seconds since the last successful per-volume measurement
time() - local_pvc_volume_last_success_timestamp_seconds

# Volumes without a successful measurement for their current identity
local_pvc_volume_last_success_timestamp_seconds == 0

# Background collection appears stalled
time() - local_pvc_last_scrape_attempt_timestamp_seconds
  > 3 * local_pvc_scrape_interval_seconds
```

A per-volume success timestamp of zero means the exporter has yet to obtain a successful measurement for the current volume identity and metadata. The subtraction yields time since the Unix epoch in that case. The stalled-collection query also sees a zero timestamp during initialization. Adjust its example threshold for deployments where full cycles can take longer than the configured interval.

```promql
# Allocated filesystem usage percentage
100 * local_pvc_filesystem_used_ratio

# Filesystems with less than 10% available to unprivileged workloads
local_pvc_filesystem_available_ratio < 0.10

# Filesystem inode usage percentage
100 * local_pvc_filesystem_inodes_used_ratio

# Freshly verified PVC associations per filesystem
count by (node, filesystem_id) (local_pvc_volume_filesystem_info)

# Backing filesystem usage percentage for each PVC
100 * (
  local_pvc_volume_filesystem_info
  * on (node, filesystem_id) group_left
    local_pvc_filesystem_used_ratio
)

# Measured PVC directory usage in bytes grouped by backing filesystem
sum by (node, filesystem_id) (
  local_pvc_used_bytes
  * on (
    persistentvolumeclaim, namespace, persistentvolume, storageclass, node, volume_type
  ) group_left (filesystem_id)
    local_pvc_volume_filesystem_info
)

# Failed per-PVC filesystem observations
local_pvc_volume_filesystem_scrape_success == 0

# Seconds since the latest retained filesystem observation
time() - local_pvc_filesystem_last_success_timestamp_seconds
```

The grouped directory usage query sums per-PVC measurements. The sum can differ from filesystem allocated space or unique physical bytes because of files outside monitored PVCs, overlapping paths, hard links across PVCs, filesystem metadata, quotas, compression, and shared blocks.

These queries assume one exporter stream per node in a single cluster. In multi-cluster monitoring or with replicated scrape targets, include the appropriate cluster and target labels in join and grouping keys or deduplicate streams before joining. The pair `(node, filesystem_id)` has meaning within a cluster.

## 🤝 Contributing

Contributions are welcome! Issues and pull requests help make this project better for everyone.

- Read [CONTRIBUTING.md](CONTRIBUTING.md) for the development workflow
- Follow our [Code of Conduct](CODE_OF_CONDUCT.md)
- See [AGENTS.md](AGENTS.md) if you're an AI assistant or want deeper architecture context

## Releases

**Stable** releases are for production. The Monday workflow publishes eligible changes and maintainers can also dispatch it manually. GitHub Releases carries the Linux AMD64 and ARM64 archives, checksums, and binary and container SPDX SBOMs. GHCR carries the matching image and chart. [GitHub Releases](https://github.com/alvarorg14/local-pvc-exporter/releases) · [Stable release lifecycle](MAINTENANCE.md#stable-releases)

**Development** builds are for testing a specific revision. Each successfully validated push to `main` publishes an AMD64 and ARM64 image and a matching chart. The version is `0.0.0-dev.g<short-sha>`, where `short-sha` is the first 12 lowercase hexadecimal characters of the Git commit SHA. The reserved `0.0.0` namespace keeps development versions independent of the stable release sequence. Select an exact development version explicitly. SemVer sorting does not tell you which commit was published most recently.

Find published versions in GHCR and use the Development Release run summary or the image's `org.opencontainers.image.revision` label to identify the full commit. Each run links to its validated bundle, which contains binaries, SBOMs, and checksums for 30 days. Sign in to GitHub to download the Actions artifact. [Image versions](https://github.com/alvarorg14/local-pvc-exporter/pkgs/container/local-pvc-exporter) · [Development Release runs](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/development.yml)

The version in these commands is illustrative. Substitute a version from a successful publication.

```bash
docker pull \
  ghcr.io/alvarorg14/local-pvc-exporter:0.0.0-dev.g7c2d94ab81f0

helm upgrade --install local-pvc-exporter \
  oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version 0.0.0-dev.g7c2d94ab81f0
```

### Collector compatibility notes

- `local_pvc_scrape_errors_total` now exposes a Prometheus counter under the same name.
- A recent successful storage measurement can remain visible during a measurement failure.
- Storage samples expire at `maxStaleAge` (default `30m`). Volume health remains visible for eligible volumes.
- `/readyz` returns HTTP 503 until the first completed cycle with successful discovery.
- Normal shutdown cancellation leaves the latest completed snapshot and error counter intact.

### Configuration compatibility notes

- Malformed or explicitly empty scalar settings that previously fell back to defaults can now prevent startup. Remove the setting to use its default or provide a valid value. An empty `KUBECONFIG` still selects in-cluster configuration.
- Move `--listen-address`, `--host-root`, and `--host-root-mount-path` out of Helm `extraArgs` and set `listenAddress`, `hostRoot`, and `hostRootMountPath` instead.
- Changing `honorLabels` can change the stored labels for existing metric streams. Check selectors and joins that use `namespace`, `node`, or their `exported_*` equivalents.
- An enabled NetworkPolicy with no allowed sources restricts ingress. Verify that the effective policies permit your Prometheus targets.
- Mandatory recursive read-only can prevent Pods from starting on unsupported clusters or runtimes. Use the empty default to omit the field.

## 🔒 Security

If you discover a security vulnerability, please report it via a [private GitHub security advisory](https://github.com/alvarorg14/local-pvc-exporter/security/advisories/new). Do **not** open a public issue.

The published stable container image is rescanned weekly on Linux AMD64 and ARM64. See the [security policy and scan details](SECURITY.md#ci-and-release-security).

## 📄 License

[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)

Apache License 2.0 — see [LICENSE](LICENSE).

---

<div align="center">

Made with ❤️ using Go, Kubernetes, and Prometheus

</div>
