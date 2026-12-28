# Contributing to local-pvc-exporter

Thank you for your interest in contributing!

## Getting started

1. Fork the repository and clone it locally.
2. Install Go 1.27.5 or later. Use the version in `go.mod` to match CI and release builds.
3. Run `go mod download`.
4. Make your changes and add tests where appropriate.
5. Run `make test` and `make lint` before opening a pull request.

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

For architecture details and AI assistant guidelines, see [AGENTS.md](AGENTS.md).

## Testing

Run `make test` for race-enabled unit tests and `make cover` for `coverage.out`. Both require cgo and a C compiler for the race detector. Use `go tool cover -func=coverage.out` for statement coverage by function or `go tool cover -html=coverage.out` to inspect uncovered lines. The CI test job publishes the profile, function summary, and HTML report as the `unit-test-coverage` artifact.

Add unit tests alongside the Go code they exercise. Use a fresh Prometheus registry for collector tests and drive individual scrapes with `ScrapeOnce`. Use fake Kubernetes clients for discovery, isolated flag sets and environment variables for configuration, and temporary directories for disk usage. Derive expected byte counts from filesystem allocation rather than assuming a block size or equating file length with disk usage.

`make test-integration` requires Go as specified in `go.mod`, Bash 4 or later, a running Docker Engine with BuildKit, Kind, kubectl, and Helm. To match CI, use Kind v0.31.0, kubectl v1.35.0, and Helm v4.3.3. The first run downloads public images and Go modules. The Docker host must support a Kubernetes v1.35 Kind node image.

The runner at `tests/integration/run.sh` creates a two-node cluster from `tests/integration/kind-config.yaml`, builds the working tree's Docker image, and deploys it through the Helm chart. It uses a temporary kubeconfig and removes the cluster and locally tagged exporter image when it exits. The Go test applies the explicitly bound static volumes and writer pods in `tests/integration/fixtures/volumes.yaml`, then polls each node's exporter for metrics after data writes, growth, and claim deletion. For new lifecycle assertions, check the owning node, compare reported usage against the workload's allocated blocks, and use bounded polling with a scrape timestamp newer than the previous observation.

If the run fails, open the diagnostic directory printed in the terminal. Set `INTEGRATION_ARTIFACTS_DIR` to choose where it saves the files. In CI, download the `kubernetes-integration-logs` artifact. Start with `events.txt` and `describe.txt` for scheduling, image, or mount failures. Read `exporter.log` and `exporter-previous.log` for discovery, walk, or container startup failures. The Go failure output includes the pod, scrape timestamp, and last failed metric assertion. If the cluster failed during startup, check `kind-export.log` and the exported Kind node logs.

### Unit test coverage

Statement coverage from `make cover` with Go 1.27.5 and the race detector. The baseline is commit `ca435d7`.

| Package | Baseline | Expanded suite |
|---|---:|---:|
| `internal/collector` | 0.0% | 96.0% |
| `internal/config` | 30.0% | 98.1% |
| `internal/discovery` | 21.8% | 98.9% |
| `internal/diskusage` | 75.0% | 87.5% |
| Repository total | 20.1% | 78.9% |

## Pull requests

- Keep changes focused and well-scoped.
- Update documentation when behavior or configuration changes.
- Use conventional commit messages when possible (e.g. `feat:`, `fix:`, `docs:`).
- Ensure CI passes before requesting review.
- Add exactly one of these policy labels to your PR. Other labels may be used for tracking. The policy labels are `breaking-change`, `feature`, `enhancement`, `bug`, `dependencies`, `documentation`, `deprecations`, and `ci`.

### Required checks on main

| GitHub Actions check | Validation |
|---|---|
| `Check labels` | Exactly one pull request policy label |
| `test` | Module verification, race-enabled Go unit tests, coverage, and build |
| `lint` | Go linting |
| `integration` | PVC lifecycle tests in a two-node Kind cluster |
| `helm` | Chart linting, templating, and packaging |
| `goreleaser` | Release configuration and snapshot builds of both production images, with binary and image SBOMs |
| `govulncheck` | Reachable Go vulnerabilities |
| `container-scan` | Fixable HIGH or CRITICAL vulnerabilities in the AMD64 and ARM64 production images |
| `workflow-lint` | GitHub Actions workflows and CI shell scripts |

Use the job logs and artifacts to diagnose failures. The `container-scan` check reuses the images produced by `goreleaser`. If the snapshot fails, fix that job before retrying the image scan. See [SECURITY.md](SECURITY.md#ci-and-release-security) for report names and vulnerability handling.

#### GitHub repository settings

1. Run the workflow changes on a pull request targeting `main` so GitHub records the check names. Open **Settings → Rules → Rulesets → Main branch protection** and confirm the ruleset is active and targets the default branch.
2. Under **Require status checks to pass**, require all nine check names in the table from the **GitHub Actions** integration. Keep **Require branches to be up to date before merging** enabled.
3. Keep **Require a pull request before merging**, the existing approval settings (one approving review, dismissal of stale reviews, and extra approval for unattributed changes), and squash as the allowed merge method in the ruleset. Keep **Restrict deletions**, **Block force pushes**, and the existing bypass list.
4. After the new workflow permission declarations are on `main`, verify **Settings → Actions → General → Workflow permissions** uses **Read repository contents and packages permissions**. Keep the setting that allows Actions to create and approve pull requests off. Keep repository auto-merge disabled.

#### Updating pinned dependencies

Resolve each Action SHA from its upstream repository and record the matching release tag in a comment. For a base image update, verify that the digest is the expected multi-platform index and includes Linux AMD64 and ARM64. Update the version markers in `.github/scripts/install-tools.sh` for CI tools. Helm, for example, uses one pin for CI, integration tests, and publishing.

Renovate uses `helpers:pinGitHubActionDigests`, `docker:pinDigests`, and custom regex managers for the tool and image pins that built-in managers do not cover. Validate changes with `renovate-config-validator --no-global --strict renovate.json`. Renovate opens PRs for review and uses the same CI gates.

#### Release assets

A maintainer publishes the GitHub release to trigger the GoReleaser and Helm publishing jobs. GoReleaser ships the binary SBOMs with the binary archives. The workflow catalogs each published image by its platform manifest digest and attaches the image SPDX files and their checksum list to the same release. If that final step fails after publishing, check for missing assets and rerun the failed release job.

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
