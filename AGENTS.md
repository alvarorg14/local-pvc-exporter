# AGENTS.md - AI Assistant Guidelines

This document provides context and guidelines for AI coding assistants working on the local-pvc-exporter project.

## Project Overview

**local-pvc-exporter** is a Prometheus exporter that exposes per-PVC storage and backing filesystem metrics on Kubernetes clusters where `kubelet_volume_stats_*` metrics are missing or inaccurate.

### Key Purpose

- Measure used capacity for `hostPath` and `local` PersistentVolumes via du-style directory walks
- Report backing filesystem capacity and inodes once per node and filesystem, with a mapping for each observed PVC
- Expose Prometheus metrics with standard Kubernetes labels (`persistentvolumeclaim`, `namespace`, `persistentvolume`, `storageclass`, `node`, `volume_type`)
- Run as a DaemonSet on each node, discovering volumes bound to that node
- Fill the gap for k3s, edge, and other deployments where kubelet volume stats are absent or filesystem-level only

## Architecture

### Backend (Go)

- **Location**: `cmd/local-pvc-exporter/` (main entry), `internal/` (core logic)
- **Module**: `github.com/alvarorg14/local-pvc-exporter`
- **Go version**: Use the version in [`go.mod`](go.mod) to match CI and release builds.
- **Key dependencies**: `prometheus/client_golang`, `k8s.io/client-go`

### Key Components

| Package | Path | Responsibility |
|---------|------|----------------|
| `config` | `internal/config/` | Flag and environment precedence, validation, selector compilation, and unit conversion |
| `collector` | `internal/collector/` | Serialized scrape loop, bounded workers, independent directory and filesystem outcomes, and deduplicated immutable snapshots |
| `discovery` | `internal/discovery/` | Verify PV/PVC bindings, apply discovery filters, evaluate Node affinity, and map volume paths |
| `hostmount` | `internal/hostmount/` | Validate mount paths and open directories beneath the mounted root |
| `diskusage` | `internal/diskusage/` | Descriptor-based filesystem identity and capacity probe, then du-style walk with inode deduplication and a single-filesystem boundary |
| `kube` | `internal/kube/` | Thin Kubernetes API client wrapper |

### Helm Chart

- **Location**: `charts/local-pvc-exporter/`
- Deploys DaemonSet, Service, ServiceAccount, RBAC, and optional ServiceMonitor and ingress NetworkPolicy.
- `listenAddress` sets the numeric container port. The Service and health probes use `http-metrics`. The ServiceMonitor references the named Service port. The NetworkPolicy uses the container port.
- Schema validates discovery lists, probe timings, and optional deployment features. The DaemonSet quotes generated filter arguments and rejects `extraArgs` overrides of manifest-coupled settings.
- Default security uses root with `CAP_DAC_READ_SEARCH`, a read-only host mount, and a distroless image. Recursive read-only settings are opt-in. The optional ingress policy leaves egress outside its scope.
- The canonical Grafana dashboards live in `charts/local-pvc-exporter/dashboards/`. Optional sidecar ConfigMaps read those same JSON files. The optional `templates/prometheusrule.yaml` is the canonical source of alert expressions. Rules require an explicit job selector and use exporter observation timestamps for freshness.

## Data Flow

```
1. DaemonSet pod starts on node with NODE_NAME set
2. Discoverer lists PVs/PVCs and validates their bidirectional binding and claim UID
3. Applies compiled selection filters to directory-backed hostPath/local PVs before required affinity evaluation, looking up the current Node once per cycle as needed
4. Opens each mapped volume beneath HOST_ROOT, probes with Fstatfs, and then walks relative to the open directory descriptor
5. Collector deduplicates filesystem observations and publishes one immutable snapshot per completed cycle
6. Prometheus checks storage and mapping freshness at request time using that snapshot
```

The filesystem identity combines the open directory's device major and minor numbers with the filesystem type and ID from `Fstatfs`. Filesystem series use `node` and `filesystem_id`. The collector keeps the newest complete observation among the current eligible volumes, breaking equal-time ties by PVC labels. The mapping gauge adds `filesystem_id` to the six existing PVC labels. Directory and filesystem health use the six PVC labels for their independent outcomes.

Cache reuse requires both Kubernetes resource UIDs, node, resolved path, volume type, metric labels, and declared capacity to match. A known filesystem identity change invalidates both caches for the volume. An interrupted cycle leaves the published snapshot intact. Failed discovery keeps the last known eligible volumes. Successful discovery removes ineligible volumes and filesystems with no eligible association.

The probe timestamp precedes the directory walk and survives a walk error or timeout. Directory measurements and filesystem observations expire independently at `maxStaleAge`. The mapping uses the specific PVC's probe time. Other PVCs can refresh the shared filesystem statistics. Health stays visible after metric expiration for the last known volumes and filesystems.

## Configuration

Explicit CLI flags take precedence over environment variables and built-in defaults. Validate effective values during startup. Reject malformed or empty scalars except for explicitly supported empty settings such as `KUBECONFIG`. The last repeated valid flag wins. An empty list flag clears an environment list. Under Helm, chart-generated flags override matching `extraEnv`. Use the first-class values for the listen address and both mount paths.

| Flag / Env | Default | Description |
|------------|---------|-------------|
| `--metric-prefix` / `METRIC_PREFIX` | `local_pvc` | Metric prefix matching `^[a-zA-Z_:][a-zA-Z0-9_:]*$` |
| `--scrape-interval` / `SCRAPE_INTERVAL` | `5m` | Go duration of at least one second between PVC scans |
| `--discovery-timeout` / `DISCOVERY_TIMEOUT` | `1m` | Positive timeout for the discovery stage |
| `--max-stale-age` / `MAX_STALE_AGE` | `30m` | Positive maximum age of directory measurements, filesystem statistics, and mappings |
| `--unit` / `UNIT` | `bytes` | Output unit: `bytes`, `kib`, `mib`, `gib` |
| `--listen-address` / `LISTEN_ADDRESS` | `:8080` | TCP address with numeric port 1 through 65535 |
| `--host-root` / `HOST_ROOT` | `/host` | Host filesystem mount inside pod |
| `--host-root-mount-path` / `HOST_ROOT_MOUNT_PATH` | `/` | Host-side origin of the mounted subtree |
| `--require-hostpath-node-affinity` / `REQUIRE_HOSTPATH_NODE_AFFINITY` | `false` | Require matching affinity for hostPath PVs |
| `--node-name` / `NODE_NAME` | **required** | Node name |
| `--du-concurrency` / `DU_CONCURRENCY` | `4` | Positive integer for max concurrent du operations |
| `--du-timeout` / `DU_TIMEOUT` | `10m` | Positive per-volume du timeout |
| `--kubeconfig` / `KUBECONFIG` | *(empty)* | Kubeconfig path (in-cluster if empty) |
| `--include-namespaces` / `INCLUDE_NAMESPACES` | *(empty list)* | Select PVC namespaces |
| `--exclude-namespaces` / `EXCLUDE_NAMESPACES` | *(empty list)* | Omit PVC namespaces |
| `--include-storage-classes` / `INCLUDE_STORAGE_CLASSES` | *(empty list)* | Select resolved StorageClasses. Use `@none` for classless volumes. |
| `--exclude-storage-classes` / `EXCLUDE_STORAGE_CLASSES` | *(empty list)* | Omit resolved StorageClasses. Use `@none` for classless volumes. |
| `--volume-types` / `VOLUME_TYPES` | *(empty list)* | Allow `hostpath`, `local`, or both |
| `--include-paths` / `INCLUDE_PATHS` | *(empty list)* | Select absolute declared paths and their descendants |
| `--exclude-paths` / `EXCLUDE_PATHS` | *(empty list)* | Omit absolute declared paths and their descendants |

CLI and environment lists are comma-separated. Helm discovery values use YAML arrays. All categories apply together and excludes take precedence within each category. Discovery evaluates the normalized original host path by directory component. Retain the root-constrained directory checks as the filesystem access restrictions. Exclusions produce successful empty discovery when no volumes remain, and the collector removes old per-volume observations and orphaned filesystem observations after successful discovery.

## Key Files

| File | Purpose |
|------|---------|
| `cmd/local-pvc-exporter/main.go` | Entry point: config load, HTTP server, graceful shutdown |
| `internal/collector/collector.go` | Scrape loop, bounded measurement workers, and snapshot publication
| `internal/collector/metrics.go` | Prometheus descriptors, snapshot collection, and request-time expiration |
| `internal/discovery/discovery.go` | PV/PVC discovery and node matching |
| `internal/discovery/filter.go` | Compiled namespace, StorageClass, volume type, and host path selection |
| `internal/discovery/path.go` | Path resolution under host root |
| `internal/diskusage/diskusage.go` | Directory walk and inode measurement |
| `internal/diskusage/filesystem.go` | Filesystem identity and overflow-checked counter conversion |
| `internal/config/config.go` | Flag/env parsing and validation |
| `internal/kube/client.go` | Kubernetes client wrapper |
| `charts/local-pvc-exporter/values.yaml` | Helm defaults |
| `.golangci.yml` | Linter configuration |
| `.goreleaser.yaml` | Release and container image publishing |

## Development Workflow

Use `make` targets as the canonical development commands:

```bash
make help      # List all targets
make test             # go test -race ./...
make test-integration # Run the PVC lifecycle suite in a disposable Kind cluster
make test-monitoring   # Validate packaged dashboards, PromQL, and rendered alert rules
make bench            # Measure discovery, disk walks, snapshot publication, and metric gathering
make cover            # go test -race -coverprofile=coverage.out ./...
make build     # go build -o bin/local-pvc-exporter ./cmd/local-pvc-exporter
make run       # Run locally with NODE_NAME from kubectl
make lint      # golangci-lint run
make fmt       # gofmt + go fmt
make tidy      # go mod tidy
make docker    # docker build (VERSION=dev)
make helm-lint # helm lint + helm template
```

### Prerequisites

- Go as pinned in `go.mod`, with cgo and a C compiler for race-enabled tests
- golangci-lint, Helm, Kind, and kubectl as pinned in [`install-tools.sh`](.github/scripts/install-tools.sh)
- Bash and a running Docker Engine with BuildKit for `make test-integration`

## Testing Conventions

- Standard library `testing` only (no testify)
- Table-driven tests where appropriate
- Unit tests live beside source as `*_test.go` files. Run them with `make test` and generate a statement coverage profile with `make cover`.
- `internal/collector` uses an isolated Prometheus registry per test and injected discovery and measurement functions. Use `ScrapeOnce` and assert on the registry, including filesystem deduplication, labels, independent health, and the error counter type. Use controlled time and explicit synchronization for expiration, concurrent gathers, and cancellation.
- `internal/discovery` uses a Kubernetes fake clientset and temporary host paths. Include bound PV/PVC pairs with matching claim UIDs, real Node labels, filtered volumes, and cases where two nodes have the same volume path. Assert that filtered candidates avoid Node lookups where possible.
- `internal/diskusage` tests real filesystem operations in temporary directories. Derive expected directory usage from allocated blocks and include each distinct inode once. Use synthetic statfs counters for allocation units, reserved blocks, overflow, and optional inode accounting.
- `internal/config` parses test arguments with an isolated flag set and controls environment variables using `t.Setenv`. Distinguish unset values from explicitly empty values, and exercise flags overriding invalid environment values.
- `tests/integration/` contains the Kind configuration, static PV/PVC and writer pod fixtures, the runner, and Go assertions behind the `integration` build tag. Use bounded polling and require a new successful scrape for lifecycle assertions. The suite checks node placement, shared filesystem deduplication, and a distinct test-owned tmpfs on the worker. It upgrades and clears discovery filters and verifies both probe endpoints, direct metrics, and Service metrics on custom container and Service ports. It upgrades to a restricted mount with strict hostPath discovery. It tests measurement and discovery outages through cache expiration, independent mapping freshness, Pod replacement and SIGTERM during an in-flight discovery request, and PV/PVC recreation with new UIDs. Keep failure injections confined to the ephemeral Kind cluster.
- The integration package also renders and checks Helm configuration. See the [standalone Helm tests and documentation workflow](CONTRIBUTING.md#testing).
- Use the pinned Helm and promtool from `.github/scripts/install-tools.sh` for `make test-monitoring`. Test query joins with distinct cluster, target, node, and PVC identities. Check alert boundaries, retained measurements, zero timestamps, and recovery using observation timestamps independent of sample timestamps. Validate dashboard presentation in Grafana after query and layout changes. See [monitoring asset conventions](CONTRIBUTING.md#monitoring-assets).
- Run the optional published artifact, Helm migration, and real Prometheus checks using the [release-readiness smoke procedures](CONTRIBUTING.md#release-readiness-smoke-tests). Run `make bench` on Linux and record the workload, tool versions, filesystem, and resource limits.
- Run `make test-integration` with Go, Bash, Docker, Kind, kubectl, and Helm. Use the CI tool pins and the image in `tests/integration/kind-config.yaml`. On failure, review the exported logs, events, and resource descriptions before rerunning. See [CONTRIBUTING.md](CONTRIBUTING.md) for diagnostic paths.

## CI & Release

[MAINTENANCE.md](MAINTENANCE.md) defines the merge checks, GitHub ruleset, dependency policy, release workflow, and recovery procedures.

- Every PR targeting `main` needs exactly one policy label. The policy labels are `breaking-change`, `feature`, `enhancement`, `bug`, `dependencies`, `documentation`, `deprecations`, and `ci`. Preserve the required checks, strict branch synchronization, squash merging, and one approving review. Human review is required outside the [automatic Renovate approval policy](MAINTENANCE.md#automatic-renovate-approval).
- Keep Go and Kubernetes client versions and production Dockerfile pins aligned. Preserve the upstream version comment beside each Action SHA, the readable tag beside each image digest, and the Renovate annotation beside each CI tool pin. Keep Renovate outside the ruleset bypass list.
- Preserve read-only workflow defaults, protected-base evaluation of the current Renovate PR head, exact-SHA release gates, and separate job grants for status, release, and package writes.
- Keep Renovate approval on protected `main`, reuse the dependency classifier, and scope the dedicated App token to reviewing the exact validated PR head. Keep the App key in the `renovate-approval` environment and both Apps outside ruleset bypass lists. Run `python3 tests/renovate-policy.py` and `python3 tests/renovate-approval.py` for policy and approval changes.
- Keep shipped path rules aligned between the release planner and Release Drafter template. **Automated Release** owns stable planning and publication. **Development Release** validates pushes to `main` and publishes immutable versions derived from the triggering commit. Preserve original validated bundles and versioned artifacts during recovery. [Release lifecycle](MAINTENANCE.md#release-lifecycle)

## Quality Assurance Requirements

**Every change MUST pass these checks before completion:**

### 1. Linting (MANDATORY)

- Run `make lint` — must pass with 0 errors
- Linters enabled: `errcheck`, `govet`, `ineffassign`, `staticcheck`, `unused`
- Zero tolerance: `max-issues-per-linter: 0`

### 2. Build (MANDATORY)

- `make build` must succeed
- Never commit code that doesn't build

### 3. Testing (MANDATORY)

- `make test` must pass
- Do NOT skip or delete tests to make them pass
- Add tests for new features when appropriate

### 4. Documentation (MANDATORY)

- Update `README.md` for user-facing changes
- Update `QUICKSTART.md` if install/verify steps change
- Update `AGENTS.md` for architectural changes
- Update Helm chart README if values change
- Update `MAINTENANCE.md` for changes to dependency, CI, security gate, release, or recovery operations

### Pre-Commit Checklist

- [ ] `make lint` passes (0 errors)
- [ ] `make build` succeeds
- [ ] `make test` passes
- [ ] Documentation updated where needed
- [ ] PR has exactly one policy label
- [ ] Conventional commit message used when possible

## Code Style

- **Go**: Follow standard Go conventions, use `gofmt`
- **Error handling**: Always handle errors; use structured `slog` for logging
- **Context**: Use `context.Context` with timeouts for long-running operations (du walks)
- **Concurrency**: Respect `du-concurrency` and `du-timeout` settings in collector

## Important Warnings

**DO NOT**:

- Commit code that doesn't build or pass tests
- Skip linting, testing, or documentation updates
- Open public issues for security vulnerabilities (use private advisories)
- Grant write access or unnecessary capabilities in Helm values
- Mark tasks complete without verification

**DO**:

- Use `make` targets for development
- Add tests for new logic in `internal/`
- Keep RBAC read-only (get/list/watch only)
- Update docs when behavior or configuration changes
- Use conventional commits (`feat:`, `fix:`, `docs:`, etc.)

## Related Documentation

- [README.md](README.md) — User-facing overview and reference
- [QUICKSTART.md](QUICKSTART.md) — Get running in minutes
- [CONTRIBUTING.md](CONTRIBUTING.md) — Contributor workflow
- [SECURITY.md](SECURITY.md) — Security policy and vulnerability reporting
- [MAINTENANCE.md](MAINTENANCE.md) — Automated maintenance and release operations
