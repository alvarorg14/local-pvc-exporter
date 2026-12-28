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

## Automated releases

The [Automated Release workflow](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/auto-release.yml) runs every Monday at 08:15 UTC. It compares the selected `main` commit with the highest published stable version and evaluates the net changes across the entire range. Go application code, `go.mod` and `go.sum`, the Dockerfiles and GoReleaser configuration, and functional Helm chart files can trigger a release. Documentation, tests, linter settings, routine CI changes, and repository metadata can appear in the notes for a release with eligible changes.

Each merge into `main` refreshes the stable preview draft under **Releases**. Release Drafter generates the version and pull request notes for the exact commit. The largest applicable increment wins. An active release reserves its draft at a specific commit until publication. The Monday run can finish a reserved release using its original validated bundle.

| Increment | Changes |
|-----------|---------|
| Major | Breaking changes |
| Minor | Features, enhancements, and deprecations |
| Patch | Bug and security fixes, runtime dependency and toolchain updates, and other eligible changes |

The same CI and vulnerability workflows run again for the selected SHA. GoReleaser builds the exact-version archives and images in snapshot mode. Trivy scans both platform images before the workflow assembles the registry image index from those builds. The workflow packages and lints the chart with the release version as both its chart and application version. It validates the chart's rendered image and calculates binary and image SBOM checksums. The production tag and GitHub release are then staged, and the workflow verifies the uploaded assets, GHCR image, and Helm chart before moving floating image tags and publishing the GitHub release.

Stable releases ship `X.Y.Z`, `X.Y`, and `latest` image tags. Prereleases ship their exact `X.Y.Z-rc.N` tag. The image goes to `ghcr.io/alvarorg14/local-pvc-exporter` and the chart to `oci://ghcr.io/alvarorg14/charts/local-pvc-exporter`. The GitHub release carries the Linux AMD64 and ARM64 tarballs, checksums, and SPDX SBOMs.

### Manual releases and dry runs

Run **Automated Release** from the **Actions** tab on `main`, or use the GitHub CLI. A manual run defaults to a dry run. The job summary and release bundle include the proposed version, tags, release notes, packages, and checksums. Dry runs use read-only jobs and stop before staging.

```bash
gh workflow run auto-release.yml --ref main -f dry_run=true
```

To publish from the **Releases** tab yourself, run **Automated Release** on `main` with `dry_run=false` and `prepare_only=true`. Wait for the run summary to confirm that the draft is ready, then open it and click **Publish release**. The workflow has already uploaded the GitHub assets, verified the image and Helm chart, and promoted the stable image tags at that point.

```bash
gh workflow run auto-release.yml --ref main -f dry_run=false -f prepare_only=true
```

For an expedited security patch, dispatch a live run after the fix merges to `main`. Leave `version` empty to use Release Drafter's result. An exact version is accepted without the `v` prefix or build metadata. An explicit version or `force=true` permits a release even when the shipped files are unchanged.

```bash
gh workflow run auto-release.yml --ref main -f dry_run=false
gh workflow run auto-release.yml --ref main -f dry_run=true -f version=0.4.0-rc.0
```

GitHub can disable scheduled workflows after 60 days without activity in a public repository. Open **Actions → Automated Release → Enable workflow**, or run `gh workflow enable auto-release.yml`. A dry run after re-enabling verifies the next proposal. [GitHub's workflow enablement instructions](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/disable-and-enable-workflows).

### Recovering a partial release

The workflow serializes release runs. Review the failing job, its validation reports, and the staged release before retrying. An exact GHCR image tag or chart may already be visible while the GitHub release remains a draft.

1. Choose **Re-run failed jobs** on the original Actions run. Its jobs reuse the original version, SHA, and validated bundle. A versioned artifact with a matching digest is reused. A digest mismatch stops publication for investigation.
2. If a new run is necessary, dispatch with the staged `version` and `dry_run=false`. The annotated release tag records the original SHA and bundle. The workflow verifies the SHA on `main`, reruns the gates, and retrieves the original bundle from the previous Actions run. Release bundles are retained for 30 days.
3. If an upload failed with a GitHub `starter` asset, verify it is an incomplete placeholder on the draft, remove that placeholder, and retry. If the original bundle has expired or any existing digest differs, investigate the exact tags, draft assets, and run logs before proceeding. Preserve the published artifacts and recover the original bundle to resume.
4. If the registry update was interrupted between stable floating tags, retry the same release. The workflow verifies the exact artifacts again and updates the remaining floating tag while the GitHub release is still a draft. A newer stable release takes precedence over an older retry.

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
