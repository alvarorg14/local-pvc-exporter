# AGENTS.md - AI Assistant Guidelines

This document provides context and guidelines for AI coding assistants working on the local-pvc-exporter project.

## Project Overview

**local-pvc-exporter** is a Prometheus exporter that exposes **per-PVC storage metrics** on Kubernetes clusters where `kubelet_volume_stats_*` metrics are missing or inaccurate.

### Key Purpose

- Measure used capacity for `hostPath` and `local` PersistentVolumes via du-style directory walks
- Expose Prometheus metrics with standard Kubernetes labels (`persistentvolumeclaim`, `namespace`, `persistentvolume`, `storageclass`, `node`, `volume_type`)
- Run as a DaemonSet on each node, discovering volumes bound to that node
- Fill the gap for k3s, edge, and other deployments where kubelet volume stats are absent or filesystem-level only

## Architecture

### Backend (Go)

- **Location**: `cmd/local-pvc-exporter/` (main entry), `internal/` (core logic)
- **Module**: `github.com/alvarorg14/local-pvc-exporter`
- **Go version**: 1.27.5 or later. CI and release builds use the version in `go.mod`.
- **Key dependencies**: `prometheus/client_golang`, `k8s.io/client-go`

### Key Components

| Package | Path | Responsibility |
|---------|------|----------------|
| `config` | `internal/config/` | Flags/env parsing, unit conversion (`bytes`, `kib`, `mib`, `gib`) |
| `collector` | `internal/collector/` | Scrape loop, Prometheus metric registration, concurrent du orchestration |
| `discovery` | `internal/discovery/` | Discover hostPath/local PVs bound to PVCs on this node |
| `diskusage` | `internal/diskusage/` | Du-style directory walk (inode dedup, single-filesystem boundary), statfs inodes |
| `kube` | `internal/kube/` | Thin Kubernetes API client wrapper |

### Helm Chart

- **Location**: `charts/local-pvc-exporter/`
- Deploys DaemonSet, Service, ServiceAccount, RBAC, optional ServiceMonitor
- Default security: root + `CAP_DAC_READ_SEARCH`, read-only host mount, distroless image

## Data Flow

```
1. DaemonSet pod starts on node with NODE_NAME set
2. Discoverer lists PVs/PVCs/StorageClasses from K8s API
3. Filters to hostPath/local volumes on this node
4. Walker measures each volume path under HOST_ROOT (du-style)
5. Collector caches metrics; Prometheus scrapes /metrics
```

## Configuration

| Flag / Env | Default | Description |
|------------|---------|-------------|
| `--metric-prefix` / `METRIC_PREFIX` | `local_pvc` | Prefix for all metrics |
| `--scrape-interval` / `SCRAPE_INTERVAL` | `5m` | Interval between PVC scans |
| `--unit` / `UNIT` | `bytes` | Output unit: `bytes`, `kib`, `mib`, `gib` |
| `--listen-address` / `LISTEN_ADDRESS` | `:8080` | HTTP listen address |
| `--host-root` / `HOST_ROOT` | `/host` | Host filesystem mount inside pod |
| `--node-name` / `NODE_NAME` | **required** | Node name |
| `--du-concurrency` / `DU_CONCURRENCY` | `4` | Max concurrent du operations |
| `--du-timeout` / `DU_TIMEOUT` | `10m` | Positive per-volume du timeout |
| `--kubeconfig` / `KUBECONFIG` | *(empty)* | Kubeconfig path (in-cluster if empty) |

## Key Files

| File | Purpose |
|------|---------|
| `cmd/local-pvc-exporter/main.go` | Entry point: config load, HTTP server, graceful shutdown |
| `internal/collector/collector.go` | Metric definitions, scrape loop, gauge updates |
| `internal/discovery/discovery.go` | PV/PVC discovery and node matching |
| `internal/discovery/path.go` | Path resolution under host root |
| `internal/diskusage/diskusage.go` | Directory walk and inode measurement |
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

- Go 1.27.5 or later
- [golangci-lint](https://golangci-lint.run/) v2.x (CI uses v2.16.0)
- Helm 3 (for chart validation)
- kubectl (for `make run`)

## Testing Conventions

- Standard library `testing` only (no testify)
- Table-driven tests where appropriate
- Unit tests live beside source as `*_test.go` files. Run them with `make test` and generate a statement coverage profile with `make cover`.
- `internal/collector` uses an isolated Prometheus registry per test and injected discovery and measurement functions. Use `ScrapeOnce` to test one collection cycle and assert on the registry.
- `internal/discovery` uses a Kubernetes fake clientset and temporary host paths. Cover new filters with realistic PV and PVC associations and check affinity for both matching and nonmatching nodes.
- `internal/diskusage` tests real filesystem operations in temporary directories. Derive expected usage from allocated blocks and include each distinct inode once.
- `internal/config` parses test arguments with an isolated flag set and controls environment variables using `t.Setenv`.
- `tests/integration/` contains the Kind configuration, static PV/PVC and writer pod fixtures, the runner, and Go assertions behind the `integration` build tag. Use bounded polling and require a new successful scrape for lifecycle assertions.
- Run `make test-integration` with Go, Bash, Docker, Kind, kubectl, and Helm. CI pins Kind v0.31.0, kubectl v1.35.0, and Helm v4.3.3. On failure, review the exported logs, events, and resource descriptions before rerunning. See [CONTRIBUTING.md](CONTRIBUTING.md) for diagnostic paths.

## CI & Release

### CI (`.github/workflows/ci.yml`)

Runs on every pull request targeting `main` and every push to `main`.

| Job | Command |
|-----|---------|
| test | `go mod verify`, `make cover`, coverage artifact, `go build` |
| integration | `make test-integration` in a two-node Kind cluster |
| lint | golangci-lint v2.16.0 |
| helm | `helm lint`, `helm template`, `helm package` |
| goreleaser | GoReleaser check and credential-free snapshot for Linux AMD64 and ARM64, with binary and image SPDX JSON SBOMs |
| container-scan | Trivy scans both GoReleaser image archives, uploads full and unfixed reports, and fails on fixable HIGH or CRITICAL findings or scan errors |
| workflow-lint | actionlint for every workflow and ShellCheck for CI scripts |

### Vulnerability scanning (`.github/workflows/vuln.yml`)

The required `govulncheck` check uses the Go version from `go.mod` and fails on reachable vulnerabilities or scan errors. It publishes the scan output as a CI artifact. CI and the vulnerability workflow can both be called with the exact release SHA.

| Trigger | Purpose |
|---------|---------|
| Weekly schedule (Mondays 06:00 UTC) | Catch new CVEs without a commit |
| `workflow_dispatch` | Manual on-demand scan |
| Pull request to `main` | Block merging if the scan fails |
| Push to `main` | Check the merged commit |

### Dependency updates (Renovate)

[`renovate.json`](renovate.json) tracks Go modules, the Go toolchain, Docker image digests, pinned GitHub Action SHAs, and CI tools. The policy opts specific patches, stable minor updates, and digest refreshes into native squash auto-merge. Keep the upstream version comment beside each Action SHA and the readable tag beside each Docker digest. Renovate PRs carry a `dependencies` or `ci` label. The protected-base [Renovate Policy workflow](.github/workflows/renovate-policy.yml) checks trusted authorship and scope against the PR head, and CI verifies toolchain, Kubernetes client, and runtime image alignment. Keep the rules in sync with [the maintenance policy](CONTRIBUTING.md#automated-dependency-maintenance) and retain the human approval rule.

### PR Policy (`.github/workflows/pr-policy.yml`)

Pull requests must carry **exactly one** policy label.

- `breaking-change`, `feature`, `enhancement`, `bug`, `dependencies`, `documentation`, `deprecations`, `ci`

The active `Main branch protection` ruleset should require `Check labels`, the seven CI jobs, and `govulncheck`, with branch synchronization and existing approval safeguards enabled. Require `Renovate merge eligibility` once the protected-base workflow has reported on a pull request head. See [CONTRIBUTING.md](CONTRIBUTING.md#required-checks-on-main) for the exact check contexts and repository settings.

### Release automation

- `.github/workflows/auto-release.yml` queues draft refreshes after pushes to `main` alongside weekly releases on Mondays at 08:15 UTC and manual dispatches. It refreshes the untagged stable draft while no release is reserved. The planner compares shipped paths against the latest published stable version. Keep its path rules in sync with the major and minor predicates in the Release Drafter template.
- `.github/workflows/release-drafter.yml` calculates the version and notes for the selected SHA in read-only mode. `.github/workflows/release.yml` calls CI and the Go vulnerability scan with that SHA, then validates and saves the release bundle. Dry runs end at bundle preparation.
- GoReleaser builds the Linux AMD64 and ARM64 tarballs, SHA-256 checksums, SPDX SBOMs, and distroless images. The release workflow assembles the scanned images into an OCI index, generates image SBOMs for their platform manifest digests, and validates the version-matched Helm package.
- Live releases stage an exact tag and GitHub draft, verify the assets and GHCR packages, promote stable floating tags, and finalize the GitHub release. A manual prepare-only run leaves final publication to the maintainer. The annotated tag records the original Actions bundle for safe recovery. GitHub and package writes are scoped to jobs that update drafts or publish artifacts.

See [CONTRIBUTING.md](CONTRIBUTING.md#automated-releases) for manual releases and recovery and [SECURITY.md](SECURITY.md#ci-and-release-security) for report handling and vulnerability policy.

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
