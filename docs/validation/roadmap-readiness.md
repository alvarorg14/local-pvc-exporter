# Roadmap release-readiness validation

## Baseline and environment

On December 28, 2026, local and remote `main` were at `c43be2b1683d99a5aee131af52b50a967997dc7a`. The latest stable release was `0.3.3` at `d98e2e6ae527b0e862146b70995e8911c1afb2b2`. The latest successful Development Release was `0.0.0-dev.gc43be2b1683d` from the exact baseline SHA. The only open issue was the Dependency Dashboard. The readiness changes add tests, benchmarks and procedures. Application code, chart defaults, release eligibility, and automatic maintenance workflows use the baseline implementation. [Stable release](https://github.com/alvarorg14/local-pvc-exporter/releases/tag/0.3.3) · [Development Release run](https://github.com/alvarorg14/local-pvc-exporter/actions/runs/52396704913)

The baseline contains validated hostPath and local PV discovery, a bounded collector with independent retention and expiration, backing filesystem observations and mappings, Helm configuration and security controls, and three Grafana dashboards with optional alert rules.

| Component | Tested version or environment |
| --- | --- |
| Host | Ubuntu 24.04.5 LTS on WSL2 Linux 6.18.58.1, AMD Ryzen 5 5600X, 12 logical CPUs, 15.6 GiB visible RAM |
| Temporary benchmark storage | ext4 under `/tmp` |
| Go and Kubernetes clients | Go 1.27.5, Kubernetes Go modules v0.38.0 |
| Kind and its Kubernetes node image | Kind v0.31.0, Kubernetes v1.35.0 |
| Docker and kubectl | Docker 29.9.2, kubectl v1.35.0 |
| Helm and monitoring tools | Helm v4.3.3, promtool and Prometheus v3.17.0, Grafana 13.4.1, golangci-lint v2.16.0 |
| Published container targets | `linux/amd64`, `linux/arm64` |

## Validation results

- Baseline `make lint`, `make build`, `make test`, `make cover`, `make helm-lint`, `make test-integration` and `make test-monitoring` passed. The baseline Kind lifecycle covered both nodes, volume writes, distinct and shared filesystems, filters, custom ports, measurement failure and deletion. Coverage was 90.6% overall, 99.2% collector, 95.2% discovery and 87.5% diskusage.
- With the readiness tests, formatting, lint, build, race-enabled tests, coverage, Helm lint and synthetic monitoring checks passed. The race suite covers bounded workers, concurrent registry gathers, cache churn, UID changes between cycles, and cooperative cancellation without publishing a partial snapshot.
- The expanded Kind suite passed in 188 seconds of Go test time. Both outage paths retained recent observations and expired the correct series, and a healthy PVC refreshed shared filesystem data while the failed PVC's mapping expired. Replacing the PV/PVC with new UIDs kept prior storage and mapping samples out of the replacement's failed measurement. A replacement exporter started unready under discovery failure and reconstructed observations after access returned.
- Pod deletion produced a clean SIGTERM exit in about 0.13 ms from the signal log. A second container received SIGTERM while its initial discovery HTTP request was parked by a test API. The request disconnected and the process logged a clean exit in about 0.19 ms within the 15-second budget, without recording a failed discovery or publishing a completed attempt. Controlled unit tests also cover cancellation while directory workers are active.
- Prometheus 3.17.0 scraped both exporter pods from the published development chart. Representative queries from all three packaged dashboards returned valid PVC, filesystem and exporter health results. The run covered MiB and a custom prefix, both label conflict configurations, shared filesystem cardinality, missing series after expiration and independent sample and observation timestamps. PVC usage and filesystem pressure alerts fired. The PVC usage, measurement failure and discovery failure alerts resolved after their respective recovery actions.
- Grafana 13.4.1 provisioned and rendered all three packaged dashboards against the live Prometheus datasource in Chromium. The browser check covered PVC and filesystem tables, MiB conversion and the exporter health view. The transient failure and recovery assertions ran through the Prometheus API.
- Release and development planner fixtures, publication tests, Renovate policy and approval tests, and the strict Renovate configuration validator passed. Dependency alignment, module verification, tidy diff, actionlint, ShellCheck, GoReleaser validation and local `govulncheck` passed. The exact baseline Development Release passed the Go scan, both Trivy gates, the multi-architecture build and SBOM jobs. The four Trivy JSON reports for that run contained zero vulnerability entries. These findings are scoped to the scanned code, images and vulnerability databases.
- The Helm and filesystem safety checks cover read-only host and root filesystem mounts, disabled privilege escalation, the capability set, unchanged RBAC when monitoring is enabled, optional NetworkPolicy and recursive read-only defaults, containment, symlinks, and nested device boundaries.

### Published upgrade and rollback

The default configuration installed from the development OCI chart reached readiness and exposed the expected volume, filesystem and mapping series on both AMD64 Kind nodes. The same cluster then installed the published `0.3.3` chart with custom naming, Service port, MiB metrics, prefix, interval, concurrency, timeout, resource values, extraArgs and extraEnv. Its ServiceMonitor configuration was rendered without an Operator.

Upgrading with `--reuse-values` preserved those settings, including legacy names, labels, storage values, capacity usage ratio and inode semantics. The new exporter emitted its additional health, filesystem and mapping series, and the scrape error family changed to a counter. The PV and PVC workload payload checksums matched before upgrade, after upgrade and after rollback to `0.3.3`. Rollback removed the three chart-managed dashboard ConfigMaps and restored the old metric contract.

A medium-priority migration finding was that an upgrade that simultaneously enabled dashboards with `--reuse-values` omitted the new chart's sidecar label and dashboard variable defaults. The tested procedure first upgrades with the previous values and then uses `--reset-then-reuse-values` when enabling the new settings. This applies the target chart defaults beneath the stored overrides. [Upgrade guidance](../../QUICKSTART.md#install-a-development-version-or-upgrade)

## Performance

These are observed ranges from three trials with `make bench` on the host above. The workloads and instructions are in [CONTRIBUTING.md](../../CONTRIBUTING.md#performance-benchmarks). Allocations are bytes allocated per operation, separate from container memory.

| Workload | Time/op | Approx. allocated/op |
| --- | ---: | ---: |
| Discover 100 PV/PVC pairs | 0.60–0.65 ms | 0.31 MB |
| Discover 1,000 pairs | 5.74–5.79 ms | 2.99 MB |
| Discover 10,000 pairs | 59.9–62.2 ms | 30.5 MB |
| Measure 1,000 entries (821 unique counted inodes) | 1.87–2.69 ms | 0.32 MB |
| Measure 10,000 entries (8,201 inodes) | 20.7–22.0 ms | 3.53 MB |
| Measure 100,000 entries (82,001 inodes) | 225–289 ms | 33.6 MB |
| Scrape 1,000 PVCs, 1 worker | 1.64–1.77 ms | 1.13 MB |
| Scrape 1,000 PVCs, 4 workers | 1.45–1.89 ms | 1.13 MB |
| Scrape 1,000 PVCs, 8 workers | 1.34–1.84 ms | 1.13 MB |
| Gather 100 PVCs across 25 filesystems | 1.98–3.14 ms | 1.61 MB |
| Gather 1,000 PVCs across 3 filesystems | 20.6–27.3 ms | 13.77 MB |
| Gather the same snapshot with half retained | 20.0–35.1 ms | 13.77 MB |
| Gather after half expired | 13.2–16.8 ms | 9.68 MB |

The 100,000-entry walk allocated about 308,657 objects per run. At 1,000 PVCs on 3 filesystems, gathering allocated about 342,991 objects and emitted 13,044 samples and about 2.18 MB of uncompressed exposition. After half the PVC storage samples and mappings expired, that fell to 9,044 samples and about 1.55 MB. Discovery made two list requests and one Node GET in every synthetic inventory. The overlap in injected collector timings does not establish a filesystem performance gain from raising concurrency. Entry counts, storage latency, and concurrent walks should guide sizing. [Sizing guidance](../../README.md#resource-sizing)

### Deployment sample

A worker exporter with default resources and concurrency measured two directories containing 10,000 test files each, alongside the empty tmpfs-backed claim, on a two-second collection interval. In one run, seven kubelet summary samples over about 14 seconds showed a maximum sampled RSS of 10.3 MiB and CPU of 20.7 mCPU. Two repeat runs saw 11.8 and 13.2 MiB maximum sampled RSS. The longest observed collection and individual walk were 56.9 ms and 46.0 ms. Requests through the Kubernetes proxy took 2.9–3.9 ms and returned 17,770–17,776 bytes. RSS is a sampled value. The workload and sample interval cannot establish memory headroom for larger volumes or slower filesystems.

## Published artifacts and stable preview

The OCI charts were pulled from GHCR. The development chart contains its schema, three dashboard JSON assets and optional monitoring templates. Its chart version, app version, and default image tag agree. Both development platform images were pulled, and the image configs identify the full baseline revision. The bundle archive, binary SPDX, archives and image SPDX checksums matched the original Development Release bundle.

| Artifact | SHA-256 digest |
| --- | --- |
| Development image index | `f3dcbbd61a5191daaa51d787580c2c3b0705a2345c847c7c83ca766fb39f09db` |
| Development Linux AMD64 manifest | `75708aa79a87eb11a24565d8728992c8ff027b67d6f6bec55e9f9e9d46df3980` |
| Development Linux ARM64 manifest | `3ffa2ca1900bc5e2524765a2d69866c8e49eb6c1ca1f0e5b1f39f3ffb5ef727f` |
| Development chart OCI manifest | `eddddac45c3486f20c2f52ea1dc3623da64845972897892fea9a32bba7556205` |
| Development chart archive | `3f67a7180d4aa1cdaf2adce9d85cc568970fd0bb0c3ca8a74d58dbceecfebe59` |
| Previous stable image index | `ae0129c9b4ca4a2249e6fe1cf9842535d405f1856fecf54e7400c6d609ef40fe` |
| Previous stable Linux AMD64 manifest | `393f8a990938019bb306bfb30caefc9c686fa73d7e21a2ce01cad3794e75cd4d` |
| Previous stable Linux ARM64 manifest | `5b653efabe73e3a07ae5d0a287816b562097f77c815077d2885c11ae0ca60899` |
| Previous stable chart OCI manifest | `db34a77cb1eefecb05de600b67509fb14c7d72508020da5e02a002d5fe62c999` |

The Automated Release dry run used `dry_run=true` and `force=false`. It selected `0.4.0` at `c43be2b1683d99a5aee131af52b50a967997dc7a` based on shipped changes from phases 1–5. The generated notes listed all five changes. The workflow passed its gates, prepared the matching AMD64 and ARM64 images and the `0.4.0` chart, and skipped the publication jobs. The downloaded preview bundle's chart archive and binary and image checksums verified. [Automated Release dry run](https://github.com/alvarorg14/local-pvc-exporter/actions/runs/52397894713)

## Scope and follow-up

Kind exercised Linux AMD64, the node's normal backing filesystem, and a dedicated tmpfs. Both platform images printed their CLI help when launched with the corresponding Docker platform option, with ARM64 using emulation. Native ARM64 cluster behavior, other Kubernetes distributions and other storage filesystems remain outside this run. A successful SIGTERM test and controlled cancellation tests exercise cooperative shutdown. Blocking filesystem calls can take longer. Verify the exact Phase 6 development artifact after merge, then verify the next eligible stable publication against its originating bundle. Keep those results with the PR or release record.
