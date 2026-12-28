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
- [Dashboard](#-dashboard)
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

The exporter runs as a **DaemonSet**, walks each PVC's data directory on the node (du-style), and exposes accurate capacity and usage metrics with standard Kubernetes labels.

## 🤔 Why local-pvc-exporter?

Designed for **hostPath** and **local** PersistentVolumes — common in k3s and edge deployments — where:

- `hostPath` PVs do not emit `kubelet_volume_stats_*` metrics at all
- `local` PVs report filesystem-level stats instead of per-volume usage

## ✨ Features

- Per-PVC metrics for `hostPath` and `local` volume types
- Du-style used capacity measurement (inode de-duplication, single-filesystem boundary)
- Configurable metric prefix, scrape interval, and output unit
- Prometheus-compatible `/metrics` endpoint
- Helm chart with RBAC, DaemonSet, Service, and optional ServiceMonitor
- Runs in a distroless container as root with only `CAP_DAC_READ_SEARCH` for read-only PVC traversal

## 📊 Metrics

The default metric prefix is `local_pvc`. The `capacity`, `used`, and `available` metrics use the configured unit as their suffix, for example `local_pvc_used_kib`.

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

Storage and per-volume health metrics share the labels `persistentvolumeclaim`, `namespace`, `persistentvolume`, `storageclass`, `node`, and `volume_type`. The backing filesystem inode metrics have the same scope as the corresponding kubelet totals. The exporter counts used inodes within each PVC.

### Exporter health

| Metric | Type | Description |
|--------|------|-------------|
| `local_pvc_discovery_success` | Gauge | 1 when discovery succeeded in the latest completed attempt |
| `local_pvc_scrape_success` | Gauge | 1 when discovery and every eligible volume measurement succeeded. Successful empty discovery also reports 1. |
| `local_pvc_scrape_duration_seconds` | Gauge | Duration of the latest completed attempt, including failures |
| `local_pvc_scrape_errors_total` | Counter | Total errors since process start. Counts one per failed discovery or failed volume measurement. |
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

Discovery failures preserve the last known volume set, count, and per-volume health. After successful discovery, the new snapshot contains only currently eligible volumes.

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

Explicit flags take precedence over environment variables.

| Flag / Env | Default | Description |
|------------|---------|-------------|
| `--metric-prefix` / `METRIC_PREFIX` | `local_pvc` | Prefix for all metrics |
| `--scrape-interval` / `SCRAPE_INTERVAL` | `5m` | Interval between PVC scans. Minimum `1s`. |
| `--discovery-timeout` / `DISCOVERY_TIMEOUT` | `1m` | Maximum duration of discovery, including PV, PVC, and Node requests. Must be positive. |
| `--max-stale-age` / `MAX_STALE_AGE` | `30m` | Storage samples expire at this age after their last successful measurement. Must be positive. |
| `--unit` / `UNIT` | `bytes` | Output unit: `bytes`, `kib`, `mib`, `gib` |
| `--listen-address` / `LISTEN_ADDRESS` | `:8080` | HTTP listen address |
| `--host-root` / `HOST_ROOT` | `/host` | Host filesystem mount inside the exporter container |
| `--host-root-mount-path` / `HOST_ROOT_MOUNT_PATH` | `/` | Original directory on the node mounted at `--host-root` |
| `--require-hostpath-node-affinity` / `REQUIRE_HOSTPATH_NODE_AFFINITY` | `false` | Require matching node affinity on `hostPath` PVs |
| `--node-name` / `NODE_NAME` | *(required)* | Node name (set via downward API in Helm) |
| `--du-concurrency` / `DU_CONCURRENCY` | `4` | Max concurrent du operations. Minimum `1`. |
| `--du-timeout` / `DU_TIMEOUT` | `10m` | Per-volume du timeout. Must be greater than zero. |
| `--kubeconfig` / `KUBECONFIG` | *(empty)* | Kubeconfig path (in-cluster if empty) |

### Helm values

These values enable a ServiceMonitor. The default chart leaves it disabled.

```yaml
metricPrefix: local_pvc
scrapeInterval: 5m
discoveryTimeout: 1m
maxStaleAge: 30m
unit: bytes
hostRoot: /host
hostRootMountPath: /
discovery:
  requireHostPathNodeAffinity: false
duConcurrency: 4
duTimeout: 10m
serviceMonitor:
  enabled: true
```

## 🔧 How It Works

```mermaid
flowchart LR
  subgraph node [Each Node]
    api[K8s API] --> disc[Discover hostPath/local PVs]
    disc --> du[Du walk per PVC path]
    du --> cache[Metric cache]
    cache --> metrics["/metrics"]
  end
  prom[Prometheus] --> metrics
```

1. Each DaemonSet pod lists PVs and PVCs. Both must be `Bound`. The PV's claim reference must match the PVC's namespace, name, and UID, and the PVC must point back to the PV. A bound PVC can be measured while its workload is stopped.
2. The exporter checks node affinity and maps the PV's directory beneath the configured host mount.
3. A bounded worker pool measures allocated disk blocks and inodes. The discovery deadline covers the entire discovery stage. Each measurement gets its own deadline when a worker starts it. Cancellation is cooperative and a blocking operating system filesystem call may delay it.
4. The collector publishes one immutable snapshot when a cycle completes. Each `/metrics` request reads that snapshot without waiting for discovery or measurements. Collection runs immediately at startup. When a cycle outlasts the configured interval, the next cycle can start as soon as the current one finishes, and the ticker coalesces missed intervals.

A failed volume measurement can retain a recent successful sample when the PV and PVC UIDs, node, path, volume type, labels, and declared capacity still match. Discovery failures retain recent samples without measuring the last known volumes again. A volume without a valid sample exposes its health gauges alone. A successful discovery removes deleted or ineligible volumes from the next snapshot.

Storage metrics disappear once their measurement reaches `maxStaleAge`, including during an ongoing or stalled collection. The last success timestamp and measurement status remain available for diagnosis. Increase the age limit on deployments with long scrape intervals or large volumes that take longer to scan.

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

## 📈 Dashboard

<div align="center">

![Grafana dashboard showing per-PVC storage metrics](assets/grafana-dashboard.png)

*Per-PVC usage, capacity, and scrape health panels powered by `local_pvc_*` metrics.*

</div>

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

## 🔒 Security

If you discover a security vulnerability, please report it via a [private GitHub security advisory](https://github.com/alvarorg14/local-pvc-exporter/security/advisories/new). Do **not** open a public issue.

See [SECURITY.md](SECURITY.md) for the full security policy.

## 📄 License

[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)

Apache License 2.0 — see [LICENSE](LICENSE).

---

<div align="center">

Made with ❤️ using Go, Kubernetes, and Prometheus

</div>
