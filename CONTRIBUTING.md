# Contributing to local-pvc-exporter

Thank you for your interest in contributing!

## Getting started

1. Fork the repository and clone it locally.
2. Install the Go version in [`go.mod`](go.mod). Install a C compiler for race-enabled tests and golangci-lint for linting. Use the [CI tool pins](.github/scripts/install-tools.sh) to match CI.
3. Run `go mod download`.
4. Make your changes and add tests where appropriate.
5. Run `make lint`, `make build`, and `make test` before opening a pull request.

Run `make help` to see all available development targets.

## Development workflow

```bash
# List all targets
make help

# Run tests
make test

# Run tests with coverage
make cover

# Run the Kubernetes integration suite
make test-integration

# Build binary
make build

# Lint (requires golangci-lint)
make lint

# Format code
make fmt

# Run locally (requires kubeconfig)
make run

# Build container image
make docker

# Lint Helm chart
make helm-lint
```

The entry point in `cmd/local-pvc-exporter` configures the HTTP server and starts the collector. Under `internal/`, discovery queries Kubernetes for PVs and PVCs, diskusage measures host directories, and the collector publishes cached samples to Prometheus. The Helm chart is in `charts/local-pvc-exporter`, and the Kind suite lives in `tests/integration`. See [AGENTS.md](AGENTS.md) for package responsibilities and AI assistant guidelines.

## Testing

Run `make test` for race-enabled unit tests and `make cover` for `coverage.out`. Both require cgo and a C compiler for the race detector. Use `go tool cover -func=coverage.out` for statement coverage by function or `go tool cover -html=coverage.out` to inspect uncovered lines. The CI test job publishes the profile, function summary, and HTML report as the `unit-test-coverage` artifact.

Add unit tests alongside the Go code they exercise. Use a fresh Prometheus registry for collector tests and drive individual scrapes with `ScrapeOnce`. Use fake Kubernetes clients for discovery, isolated flag sets and environment variables for configuration, and temporary directories for disk usage. Derive expected byte counts from filesystem allocation rather than assuming a block size or equating file length with disk usage.

`make test-integration` requires Go as specified in `go.mod`, Bash 4 or later, a running Docker Engine with BuildKit, Kind, kubectl, and Helm. Use the [CI tool pins](.github/scripts/install-tools.sh) to match the Kind, kubectl, and Helm versions used in Actions. The first run downloads public images and Go modules. The Docker host must support the image pinned in the [Kind config](tests/integration/kind-config.yaml).

The runner at `tests/integration/run.sh` creates a two-node cluster from `tests/integration/kind-config.yaml`, builds the working tree's Docker image, and deploys it through the Helm chart. It uses a temporary kubeconfig and removes the cluster and locally tagged exporter image when it exits. The Go test applies the explicitly bound static volumes and writer pods in `tests/integration/fixtures/volumes.yaml`, then polls each node's exporter after data writes, Helm upgrades, and claim deletion. It checks filtering and recovery after clearing filters, and uses the configured container port for direct Pod requests. It also moves a test-owned volume directory out of the way and back to verify cached samples, health metrics, and recovery. For new lifecycle assertions, check the owning node, compare reported usage against the workload's allocated blocks, and use bounded polling with a scrape timestamp newer than the previous observation.

If the run fails, open the diagnostic directory printed in the terminal. Set `INTEGRATION_ARTIFACTS_DIR` to choose where it saves the files. In CI, download the `kubernetes-integration-logs` artifact. Start with `events.txt` and `describe.txt` for scheduling, image, or mount failures. Read `exporter.log` and `exporter-previous.log` for discovery, walk, or container startup failures. The Go failure output includes the pod and last failed metric observation. If the cluster failed during startup, check `kind-export.log` and the exported Kind node logs.

Render and test the chart without a cluster using `go test -tags=integration -run 'TestChart|TestCollectorDurationRendering' ./tests/integration`. After changing chart values or documentation, run `helm-docs --chart-search-root charts` with helm-docs v1.14.2. Review the generated chart README together with its template.

### Monitoring assets

Run `make test-monitoring` with the Go version from `go.mod` and the [pinned Helm and promtool versions](.github/scripts/install-tools.sh). To install the tools in a local directory, run `bash .github/scripts/install-tools.sh ./bin helm promtool` and add `./bin` to your PATH. The tests render and package the chart, validate dashboard queries against Prometheus, and run syntax and behavior tests on the rendered rule groups.

Edit the canonical dashboard JSON under [the chart's dashboards directory](charts/local-pvc-exporter/dashboards), and preserve the dashboard UIDs and existing panel IDs when making revisions. Test query changes with representative multi-cluster data, missing mappings, shared filesystems, custom prefix and units, and conflicting labels. Verify table rendering, interpolated variables, and units in a real Grafana instance before updating screenshots. Record the Grafana and Prometheus versions used.

Edit alert expressions in [the PrometheusRule template](charts/local-pvc-exporter/templates/prometheusrule.yaml) and update the [monitoring guide](docs/monitoring.md) when alert behavior or defaults change. Use synthetic observation timestamps independent of scrape timestamps in `promtool` scenarios. Check threshold boundaries, target scoping, retained measurements, and alert resolution when changing rule logic.

The initial browser smoke test provisioned the three dashboard files in Grafana 13.4.1 with a Prometheus 3.17.0 datasource. The synthetic scrape targets included shared filesystems, the same storage identifiers in different clusters, a target with no cluster label, and a custom prefix and MiB series with label conflicts. The README captures came from that environment.

### Coverage baseline

The coverage milestone measured these results with Go 1.27.5 and the race detector, comparing `ca435d7` with PR #47. Use the latest CI coverage artifact for current results.

| Package | Baseline | Expanded suite |
|---|---:|---:|
| `internal/collector` | 0.0% | 96.0% |
| `internal/config` | 30.0% | 98.1% |
| `internal/discovery` | 21.8% | 98.9% |
| `internal/diskusage` | 75.0% | 87.5% |
| Repository total | 20.1% | 78.9% |

## Pull requests

- Keep changes focused and well-scoped.
- Update the README for changes to metrics or configuration, the Quick Start for install or verification changes, the chart reference for Helm values, and the maintenance guide for operational changes.
- Use conventional commit messages when possible (e.g. `feat:`, `fix:`, `docs:`).
- Ensure all required checks pass and keep the branch up to date. GitHub requires one approval for all PRs, including Renovate, and squash-merges into `main`.
- Add exactly one of these policy labels to your PR. Other labels may be used for tracking. The policy labels are `breaking-change`, `feature`, `enhancement`, `bug`, `dependencies`, `documentation`, `deprecations`, and `ci`.

## Changes to CI, dependencies, and releases

Follow the [required checks and repository settings](MAINTENANCE.md#workflow-architecture-and-merge-gates). Keep check names stable and coordinate a ruleset update if a check must change. Pin Actions to upstream commit SHAs with readable version comments. Keep image tags paired with digests, keep CI tools on their upstream version pins, and preserve read-only defaults, the protected-base Renovate check, and the release gates. Test workflow and policy changes with the [local validation commands](MAINTENANCE.md#reproduce-validation-locally).

Keep Kubernetes client versions, Go toolchain pins, and runtime image digests aligned. The dependency policy explains which updates Renovate can queue and which require manual review. [Dependency policy](MAINTENANCE.md#dependency-updates)

After a merge, use the Development Release run for that commit to test the matching image and Helm chart or download its build artifacts. Maintainers can preview a stable version and its notes through an Automated Release dry run. Test changes to either publisher with `bash tests/release/plan.sh` and `python3 tests/release/publication.py`. [Release lifecycle](MAINTENANCE.md#release-lifecycle)

## Reporting issues

Please include:

- Kubernetes distribution and version (e.g. k3s v1.31)
- PV volume type (`hostPath` or `local`)
- Exporter configuration (metric prefix, scrape interval, unit)
- Relevant logs from the exporter pod
- Example PV/PVC YAML (redact secrets)

## Security

If you discover a security vulnerability, please report it via a [private GitHub security advisory](https://github.com/alvarorg14/local-pvc-exporter/security/advisories/new). See [SECURITY.md](SECURITY.md) for details.

## Code of conduct

This project follows the [Contributor Covenant Code of Conduct](CODE_OF_CONDUCT.md). By participating, you agree to uphold this code.
