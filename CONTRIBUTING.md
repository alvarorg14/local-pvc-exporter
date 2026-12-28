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
| `Renovate merge eligibility` | Protected-base evaluation of the current pull request head and its path to merge. Activate this required status after the workflow is on `main`. |

Use the job logs and artifacts to diagnose failures. The `container-scan` check reuses the images produced by `goreleaser`. If the snapshot fails, fix that job before retrying the image scan. See [SECURITY.md](SECURITY.md#ci-and-release-security) for report names and vulnerability handling.

#### GitHub repository settings

1. Run the workflow changes on a pull request targeting `main` so GitHub records the check names. Open **Settings → Rules → Rulesets → Main branch protection** and confirm the ruleset is active and targets the default branch.
2. Keep the nine existing statuses required from **GitHub Actions**. Once **Renovate Policy** is on `main`, rebase an open pull request or open a fresh one. Confirm `Renovate merge eligibility` is published on its head SHA, then add it to the same ruleset as a required status from **GitHub Actions**. Keep **Require branches to be up to date before merging** enabled.
3. Keep **Require a pull request before merging**, one approving review, dismissal of stale reviews, extra approval for unattributed changes, and squash as the allowed merge method. Keep **Restrict deletions**, **Block force pushes**, and the existing bypass list. Leave Renovate outside the bypass list.
4. In **Settings → General → Pull Requests**, enable **Allow auto-merge**, **Allow squash merging**, and **Automatically delete head branches**. In **Settings → Actions → General → Workflow permissions**, keep the default token read-only and the option allowing Actions to create and approve pull requests off.

## Automated dependency maintenance

Mend Renovate opens dependency pull requests and tracks pending and blocked updates in its [Dependency Dashboard](https://github.com/alvarorg14/local-pvc-exporter/issues?q=is%3Aissue+%22Dependency+Dashboard%22). Regular branch creation runs Monday through Friday from 00:00 to 06:00 UTC, with at most five ordinary branches and pull requests at a time and two new PRs per hour. Renovate keeps existing branches current when they fall behind `main`. GitHub queues eligible PRs for squash merge and waits for branch synchronization, all required checks, and human approval.

| Updates Renovate may queue | Observation period and scope |
|---|---|
| Direct Go module patches | Three days. A module PR may carry up to five compatible indirect patch changes to maintain the module graph. |
| `github.com/prometheus/client_golang` stable minor updates | Seven days. |
| Kubernetes client patches | Three days. `k8s.io/api`, `k8s.io/apimachinery`, and `k8s.io/client-go` move together. |
| Go toolchain patches | Three days for both the `go.mod` directive and the pinned Alpine builder tag. The new versions must match. |
| Alpine Go builder digest refreshes | Three days using the Docker Hub tag timestamp. |
| Distroless runtime digest refreshes | Both Dockerfiles move to the same digest of the existing `nonroot` tag. GCR has no suitable digest timestamp in Renovate, so this exact pin has a digest-only exception. Both production images must pass the container scan. |
| Lint tool patches | Three days for actionlint, ShellCheck, and golangci-lint. |
| Stable actionlint and golangci-lint minor updates | Seven days. |

Version updates in the table require a known publication timestamp. If Renovate holds an update because its timestamp is missing, verify the upstream release and handle it through a reviewed PR. Grouped updates use the age policy for each member and qualify only when every member is eligible. Standalone indirect updates require a request from the dashboard or a security alert. Lock-file maintenance, large transitive changes, pre-1.0 minor updates, major upgrades, and unrelated or unclassified updates require manual review. Kubernetes and Go toolchain minor and major updates still have to keep their respective versions aligned.

GitHub Actions, the Dockerfile frontend, and tools used for publication or security validation require manual review. This includes shared tools such as Helm, Buildx, BuildKit, GoReleaser, regctl, and Syft. CI evaluates the same Go version for tests, GoReleaser, and `govulncheck`. It checks module consistency and builds the Dockerfile for both target platforms in addition to scanning both GoReleaser images.

### Trusted checks and rollout

The **Renovate Policy** workflow uses `pull_request_target` to run the policy from the protected base. It checks the App's GitHub bot account ID, the source repository ID, and the GitHub-verified Renovate commit. It reads the exact head as Git data and checks which pins, dependency versions, and files changed. Ineligible PRs use the manual review path. An ineligible Renovate PR with auto-merge enabled gets a failing status until auto-merge is disabled or its scope is corrected.

GitHub requires the same human approval for all PRs in this personal repository. Organization-level rulesets can bind a required workflow to a trusted source. A required status from GitHub Actions on this repository cannot independently bind it to a specific workflow. Keep the global review rule in place. After the status is required, use a real eligible Renovate PR to verify it on the current head, confirm that missing approval or incomplete checks block the merge, and confirm GitHub performs the squash merge once the maintainer approves. Then run the release dry run against the resulting `main`. [GitHub ruleset capabilities](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets).

### Failures, pause, and recovery

- Keep failed PRs open and inspect the failing job and uploaded reports. Fix the issue through a reviewed PR if it requires application code changes, an incompatible upgrade, or a change to the workflow or security policy.
- For a stale or conflicted Renovate branch, use the PR's rebase/retry checkbox. If it continues to conflict, coordinate the updates in a maintainer PR. Track blocked or suppressed updates on the Dependency Dashboard and check the [Mend job log](https://developer.mend.io/github/alvarorg14/local-pvc-exporter) for config or extraction errors.
- To pause merging, turn off **Allow auto-merge** and disable auto-merge on queued PRs. For a policy pause while keeping native auto-merge available to maintainers, add a final package rule with `"matchPackageNames": ["*"]` and `"automerge": false`, and cancel queued Renovate merges. Resume by removing the pause rule, validating the config, and re-enabling the repository setting if it was turned off.
- Run `renovate-config-validator --no-global --strict renovate.json` before changing the policy. CI uses the pinned official validator. Resolve Action pins from the upstream repo, retaining the release comment. Verify image index digests for AMD64 and ARM64. Update tool pins beside their Renovate comments.
- See [SECURITY.md](SECURITY.md#ci-and-release-security) for advisory handling and [release recovery](#recovering-a-partial-release) for a failed or partial publication.

## Automated releases

The [Automated Release workflow](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/auto-release.yml) runs every Monday at 08:15 UTC. It compares the selected `main` commit with the highest published stable version and evaluates the net changes across the entire range. Go application code, `go.mod` and `go.sum`, the Dockerfiles and GoReleaser configuration, and functional Helm chart files can trigger a release. Documentation, tests, linter settings, routine CI changes, and repository metadata can appear in the notes for a release with eligible changes.

Merged runtime module updates, Go toolchain updates, and production image digest changes are bundled into the next applicable release. Release Drafter includes dependency PR titles and numbers under **Updated Dependencies**. Renovate policy changes and lint tool updates alone do not trigger publication.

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
