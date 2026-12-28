# Maintaining local-pvc-exporter

The project maintains per-PVC storage metrics for Kubernetes `hostPath` and `local` volumes. Prioritize security fixes, compatibility, and reliability. Preserve existing metric names, labels, flags, environment variables, and Helm behavior within a release series. Consider features when they solve a concrete problem in this scope. Continue to triage reported bugs and [private security advisories](SECURITY.md).

Renovate proposes and queues compatible updates. GitHub waits for required checks, a current branch, and human approval before squash-merging. GitHub Actions batches releasable changes into a weekly stable release. Maintainers review incompatible updates, resolve failed gates, and expedite security releases when needed.

## Dependency updates

[`renovate.json`](renovate.json) manages Go modules and the Go directive, Docker image tags and digests, pinned GitHub Actions, CI and release tools, and Kind and integration fixture images. Regular branch creation is scheduled Monday through Friday from 00:00 to 06:00 UTC, with up to five ordinary branches and pull requests and two new PRs per hour. Renovate requests rebases when branches fall behind `main`.

The Helm values manager skips `ghcr.io/alvarorg14/local-pvc-exporter`. Release packaging sets the chart's `appVersion` to the corresponding exporter image version, and the empty default `image.tag` lets the chart use that version. Users can still supply an explicit tag. Close the pending image pin PR without merging it once the exclusion reaches `main`. [PR #50](https://github.com/alvarorg14/local-pvc-exporter/pull/50)

| Updates eligible for squash auto-merge | Minimum age and scope |
|---|---|
| Direct Go module patches with regular version tags | Three days. A module PR may carry up to five compatible indirect patch changes to maintain the module graph. |
| Stable `github.com/prometheus/client_golang` minor updates | Seven days. |
| Kubernetes client patches | Three days. `k8s.io/api`, `k8s.io/apimachinery`, and `k8s.io/client-go` move to one version as a group. |
| Go toolchain patches | Three days. The directive in `go.mod` and pinned Alpine builder tag in `Dockerfile` move to the same version. CI and release jobs take their toolchain from `go.mod`. |
| Alpine Go builder digest refreshes | Three days using the Docker Hub tag timestamp. The tag stays fixed. |
| Distroless runtime digest refreshes | Both Dockerfiles move to the same digest of the pinned `nonroot` tag. The registry lacks a suitable Renovate digest timestamp for this pin. Both production images still pass the container scan. |
| actionlint, ShellCheck, and golangci-lint patches | Three days. |
| Stable actionlint and golangci-lint minor updates | Seven days. |

Age-gated updates need a known release timestamp for every group member. The Dashboard can request a PR for a held update so a maintainer can verify the upstream release. Renovate runs `go mod tidy` for Go module updates and filters ordinary updates against the existing toolchain. Standalone indirect Go module updates need a Dashboard request or vulnerability alert. Lock-file maintenance is disabled.

Major updates, most minor updates, pre-1.0 minor releases, standalone indirect updates, and broader transitive changes need manual review. GitHub Actions, the Dockerfile frontend, integration image updates, and tools used for publication or security validation also need manual review. Keep Kubernetes client versions and Go toolchain pins aligned on manual upgrades. Preserve the upstream version comment next to each Action SHA, the readable tag next to each Docker digest, and the Renovate annotation next to each CI tool pin. Verify multi-platform digests against upstream before changing image pins.

Vulnerability alerts request the lowest patched version and can bypass ordinary scheduling and observation periods. Special alert limits are three branches and three pull requests. A Kubernetes advisory can open an individual PR promptly for a maintainer to coordinate an aligned fix. Alert PRs keep their `dependencies` or `ci` policy label and may carry `security` as a tracking label. All merge and release gates still apply. See [the security policy](SECURITY.md#ci-and-release-security).

### Renovate policy outcomes

The policy logs a JSON classification containing the outcome, reason, PR number, exact head and base SHAs, trusted Renovate identity, and native auto-merge state. An evaluation error can leave fields unknown. The GitHub commit status is a branch protection signal. Its success state allows the PR to proceed through the required checks and human review.

| Classification | Commit status | When it applies |
|---|---|---|
| `AUTO_APPROVABLE` | Success | A same-repository Renovate PR has one verified commit on the live `main` revision, meets the dependency policy, and GitHub identifies Renovate as the actor that enabled native squash auto-merge. The required human review still applies. |
| `MANUAL_REVIEW_REQUIRED` | Success | An ordinary PR follows the usual review path, as does a Renovate PR with auto-merge disabled, including dependency changes outside the permitted scope. |
| `REJECTED` | Failure or error | A Renovate auto-merge request is out of policy or its origin cannot be verified, or the evaluation encounters invalid metadata, an API or Git failure, or state that keeps changing. |

The workflow serializes evaluations for each PR and head SHA. It reads the live PR, marks the event head pending, and confirms the open state, head, base, identity, and auto-merge request before publishing the final status. A superseded or closed PR evaluation stops without publishing a final verdict. If the base or auto-merge metadata changes on the same head, the workflow discards the result and reevaluates once. Persistent changes or evaluation errors block the event head. A canceled run or a GitHub outage can leave a pending status or prevent the workflow from replacing an earlier status.

Automatic approval remains pending [issue #58](https://github.com/alvarorg14/local-pvc-exporter/issues/58). GitHub stores commit statuses by head SHA, and the final PR read and status write are separate API calls. The PR can change between them or after the write. A future approver must run the trusted classifier against fresh API data, require `AUTO_APPROVABLE` and the required checks for that revision, revalidate the open PR, head, base, and Renovate intent immediately before submitting a review, and pin the review to the evaluated head SHA. A successful status or a historical classification cannot authorize an approval.

### Blocked updates and pausing auto-merge

1. Open the PR checks and the [Dependency Dashboard](https://github.com/alvarorg14/local-pvc-exporter/issues?q=is%3Aissue+%22Dependency+Dashboard%22) to distinguish a failed check, a held update, a missing review, or a stale branch. Check the [Mend job log](https://developer.mend.io/github/alvarorg14/local-pvc-exporter) for config and extraction errors.
2. Open the **Renovate Policy** run linked from a failed or pending status. Check the logged reason and compare the recorded head and base SHAs with the live PR. Use the rebase/retry checkbox for stale or conflicted branches and rerun the policy after transient failures. For an incompatible update or one needing coordinated source or workflow changes, disable auto-merge on the Renovate PR and review it manually or prepare a maintainer PR. Require all checks and approval, then use squash merge.
3. For an immediate repository-wide pause, disable **Allow auto-merge** under **Settings → General → Pull Requests** and verify queued merges are canceled. To pause only Renovate, submit a reviewed config change with a final package rule containing `"matchPackageNames": ["*"]` and `"automerge": false`, and cancel already queued Renovate merges.
4. To resume, remove the pause rule through a reviewed PR or restore the repository setting, as applicable. Run the pinned Renovate config validator and check the Dashboard and the next eligible PR.

## Workflow architecture and merge gates

| Workflow | Role |
|---|---|
| [PR Policy](.github/workflows/pr-policy.yml) | Posts `Check labels` when exactly one policy label is present. |
| [CI](.github/workflows/ci.yml) | Verifies modules, tests and builds Go, runs Kind PVC lifecycle tests, lints Go and Helm, makes release snapshots and SPDX SBOMs, scans images, and validates workflows and policy scripts. |
| [Vulnerability Scan](.github/workflows/vuln.yml) | Runs `govulncheck` on PRs and pushes to `main`, Mondays at 06:00 UTC, on demand, and for release candidates. |
| [Renovate Policy](.github/workflows/renovate-policy.yml) | Uses the protected base via `pull_request_target` to validate trusted bot and repository IDs, GitHub-verified commits, and allowed changes. Reads PR content as Git data and reports `Renovate merge eligibility` on the current head SHA. |
| [Automated Release](.github/workflows/auto-release.yml) | Refreshes the preview on pushes, selects eligible changes, and dispatches releases on Mondays or on demand. |
| [Draft Release Notes](.github/workflows/release-drafter.yml) | Uses Release Drafter in read-only mode to generate a version and notes for the selected SHA, then checks version availability. |
| [Release](.github/workflows/release.yml) | Reruns CI and Go vulnerability scanning for the exact candidate, builds and validates the bundle, and publishes GitHub and GHCR artifacts in gated jobs. |

The default-branch ruleset requires these ten statuses from GitHub Actions:

| Required status | Validation |
|---|---|
| `Check labels` | Exactly one [PR policy label](CONTRIBUTING.md#pull-requests). |
| `test` | Module verification, race-enabled tests, coverage, and build. |
| `integration` | Two-node Kind tests for PVC discovery, writes, metric updates, and claim deletion. |
| `lint` | golangci-lint. |
| `helm` | Chart lint, template, and package. |
| `goreleaser` | Multi-platform builder and snapshot, Linux AMD64 and ARM64 archives and images, and Syft SPDX SBOMs. |
| `container-scan` | Trivy reports for both production images, with gates for scanner errors and fixable HIGH and CRITICAL findings. |
| `workflow-lint` | actionlint, ShellCheck, release planner fixtures, trusted dependency-policy tests, and strict Renovate config validation. |
| `govulncheck` | Reachable Go vulnerabilities and scanner errors. |
| `Renovate merge eligibility` | Reports the [Renovate policy outcome](#renovate-policy-outcomes) on the evaluated head SHA. |

The release workflow calls all seven CI jobs and `govulncheck` again for the exact release SHA. The two PR-only policies are enforced when changes merge into `main`. Bundle preparation and publication verification must also pass before finalization. On a scan failure inspect the [security reports](SECURITY.md#ci-and-release-security).

### Reproduce validation locally

Use the Go version from `go.mod` with CGO and a C compiler, Bash, Python 3, jq, and the tool pins in [`install-tools.sh`](.github/scripts/install-tools.sh). Snapshots and Kind need a running Docker Engine with Buildx and BuildKit. Use Node.js and the Renovate validator version from the [workflow-lint job](.github/workflows/ci.yml).

```bash
export GOTOOLCHAIN=local
python3 .github/scripts/dependency-policy.py alignment
go mod verify
go mod tidy -diff
make lint
make build
make cover
make test-integration
make helm-lint
helm package charts/local-pvc-exporter --destination /tmp
govulncheck ./...
actionlint
shellcheck .github/scripts/*.sh tests/release/*.sh
bash tests/release/plan.sh
python3 tests/renovate-policy.py
npm exec --yes --package renovate@45.57.0 -- renovate-config-validator --no-global --strict renovate.json
```

With a builder that supports both target architectures, reproduce the snapshot and image gates. GoReleaser writes the snapshot to `dist/`.

```bash
docker buildx build --platform linux/amd64,linux/arm64 --output=type=cacheonly .
goreleaser check
goreleaser release --snapshot --clean
scan_dir=$(mktemp -d)
bash .github/scripts/image-sboms.sh dist/image-sboms "$scan_dir/images"
bash .github/scripts/scan-image.sh "$scan_dir/images/amd64.tar" "$scan_dir/reports"
bash .github/scripts/scan-image.sh "$scan_dir/images/arm64.tar" "$scan_dir/reports"
```

See [integration diagnostics](CONTRIBUTING.md#testing) for failed Kind runs. The PR label and trusted head checks need GitHub event context. Use the policy fixtures to verify changes to classification and the protected workflow to verify the reported status.

### GitHub settings maintained outside the repository

- **Settings → General → Pull Requests** enables native auto-merge, squash merging, and deletion of merged head branches. The default-branch ruleset limits merges to squash.
- **Settings → Rules → Rulesets → Main branch protection** targets the default branch. Keep it active with strict status checks, restricted deletions, blocked force pushes, a required pull request, one approving review, dismissal of stale reviews, and extra approval for unattributed changes. Keep Renovate outside the bypass list. Before renaming a required check, verify the replacement on a PR head and coordinate the ruleset change. The status source identifies the GitHub Actions App. Workflow-level enforcement requires an eligible organization ruleset, so retain human review on this personal repository. [GitHub ruleset capabilities](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets).
- **Settings → Actions → General** enables Actions, defaults the token to read-only, and keeps the setting to create and approve pull requests off. Workflow files grant narrow writes for the trusted head status, draft and release changes, and GHCR publication. Keep the image and chart packages public and grant this repository Actions write access to them in their package settings.
- **Settings → Advanced Security** maintains the dependency graph and Dependabot alerts. **Installed GitHub Apps → Renovate → Configure** controls repository access and the App's permissions. Confirm it can read alerts, update the Dashboard, open and update dependency branches and pull requests, and request GitHub auto-merge.

## Release lifecycle

Every push to `main` refreshes an untagged stable preview unless a release is already reserved. Every Monday at 08:15 UTC, **Automated Release** compares the selected `main` SHA with the highest published stable tag. Net changes to production Go files, Go modules, the Dockerfiles, GoReleaser config, or functional Helm chart files qualify. Documentation, tests, and CI-only changes can appear in the notes for a release with eligible changes. Changes reverted in the entire comparison range leave no net change to ship.

[The Release Drafter template](.github/release-drafter-template.yml) groups PR notes by policy label and resolves the largest applicable version increment. Breaking changes to shipped paths select major. Features, enhancements, and deprecations touching those paths select minor. Other eligible changes select patch, including fixes and runtime dependency patches. Keep its path predicates aligned with [the planner](.github/scripts/release-plan.sh). Prereleases are excluded from the stable baseline.

The reusable workflow validates the candidate on `main`, builds exact-version archives and images with GoReleaser in snapshot mode, and scans both platform images. Bundle preparation assembles an OCI index from those scanned images, creates image SBOMs keyed to platform manifest digests, verifies checksums, and packages and renders the chart with the release version as both chart and app version. A live run stages an annotated tag and GitHub draft, uploads and verifies assets, publishes and verifies exact GHCR image and chart versions, promotes stable image tags, and finalizes the GitHub release.

Stable images use `X.Y.Z`, `X.Y`, and `latest` at `ghcr.io/alvarorg14/local-pvc-exporter`. Prereleases publish their exact suffix tag and bypass stable tag promotion. The chart is published to `oci://ghcr.io/alvarorg14/charts/local-pvc-exporter` at the corresponding version. GitHub Releases carries both Linux archives, the two binary SPDX JSON files, and the two image SPDX JSON files, with `checksums.txt` and `image-sbom-checksums.txt`.

### Preview, dispatch, and prereleases

Open the preview under **Releases** to see accumulated notes, or run **Actions → Automated Release → Run workflow** on `main`. A manual dispatch defaults to dry run. Verify the run reaches bundle preparation and inspect its exact SHA, version, notes, platform and chart checks, and `release-bundle-*` artifact. A no-change run can be successful while skipping those jobs.

```bash
gh workflow run auto-release.yml --ref main -f dry_run=true
gh workflow run auto-release.yml --ref main -f dry_run=false
```

Use the live command after the dry run for the same SHA and proposed version has passed. Confirm that `main` still points to the validated candidate when dispatching. After a security fix merges, use the same path to publish ahead of the weekly schedule. Leave `version` empty to use Release Drafter's result. An explicit `version` or `force=true` permits dispatch if shipped files are unchanged. Use an unprefixed version with no build metadata.

To create a prerelease, validate an explicit next prerelease version and then dispatch the same version live at the validated candidate.

```bash
gh workflow run auto-release.yml --ref main -f dry_run=true -f version=0.4.0-rc.0
gh workflow run auto-release.yml --ref main -f dry_run=false -f version=0.4.0-rc.0
```

Record the digests of `latest` and any existing `X.Y` stable tag before a live prerelease and compare again after publication. For a manual finalization, dispatch with `dry_run=false` and `prepare_only=true`. Wait for the run summary to confirm the draft is ready, then publish it from **Releases**. That mode has already verified the published artifacts and promoted applicable stable tags.

### Recover a partial release

1. Review the failing job, its artifacts, the staged tag and draft, and the exact GHCR versions. The workflow serializes release runs. An exact image or chart can already be visible while GitHub shows a draft.
2. Rerun failed jobs on the original Actions run when its artifacts are available. Matching GitHub asset and registry digests are reused. The workflow stops on a digest conflict or on a version reserved for a different commit.
3. If a new run is necessary, dispatch with the staged `version` and `dry_run=false`. The annotated tag identifies the original commit, run, and validated bundle. The workflow verifies the commit on `main`, reruns the gates, and loads the original bundle, which is retained for 30 days.
4. For a GitHub `starter` asset, verify it is an incomplete placeholder on the draft before removing that placeholder and retrying. If the bundle expired or a digest differs, preserve the versioned tags, packages, and assets. Recover the original validated bundle or investigate and use a new version for a corrective release as appropriate.
5. If promotion stopped between floating tags, retry the same reserved release. It verifies the exact artifacts again before converging the floating tags. An already published newer stable release takes precedence over an older retry.

### Verify published artifacts

From an unauthenticated environment, download the release assets and pull the matching chart. Compare both checksum lists, the chart's `version` and `appVersion`, and its rendered image. For each expected image tag use `regctl image digest --require-list` to compare index digests, and inspect the index with `regctl manifest get --format raw-body`. Check for both Linux architectures and compare each platform digest to its image SBOM. Pull each platform explicitly with `docker pull --platform`. When verifying a historical release, compare floating tags with the currently published stable release in their series.

```bash
version=0.3.2
repo=alvarorg14/local-pvc-exporter
chart=oci://ghcr.io/alvarorg14/charts/local-pvc-exporter
downloads=$(mktemp -d)
for asset in checksums.txt image-sbom-checksums.txt \
  local-pvc-exporter_"${version}"_linux_{amd64,arm64}.tar.gz \
  local-pvc-exporter_"${version}"_linux_{amd64,arm64}.spdx.json \
  local-pvc-exporter_"${version}"_image_linux_{amd64,arm64}.spdx.json; do
  curl --fail --location --silent --show-error --output "$downloads/$asset" \
    "https://github.com/$repo/releases/download/$version/$asset"
done
(cd "$downloads" && sha256sum --check --strict checksums.txt && sha256sum --check --strict image-sbom-checksums.txt)
helm pull "$chart" --version "$version" --destination "$downloads"
helm show chart "$downloads/local-pvc-exporter-$version.tgz"
helm template smoke "$downloads/local-pvc-exporter-$version.tgz" | grep -F "image: \"ghcr.io/$repo:$version\""
```

In a disposable two-node Kind cluster, use the [integration configuration](tests/integration/kind-config.yaml) and a temporary kubeconfig. Use the [integration runner](tests/integration/run.sh) as the setup reference for the fixture directories and node variables. Skip the local Docker build and image load. Install the published OCI chart in `pvc-integration` with release and fullname `pvc-exporter`, `scrapeInterval=2s`, and `duTimeout=15s`, using the chart's default image. Wait for both DaemonSet pods to be ready and run `go test -tags=integration -count=1 -timeout=10m -v ./tests/integration`. The suite checks node-specific discovery and reads `/metrics` after PVC writes and deletion. Confirm the pod image IDs point to the published image, uninstall with `helm uninstall pvc-exporter -n pvc-integration`, verify the DaemonSet and pods are removed, then delete the temporary cluster.

## Monitoring

| Where to look | When to intervene |
|---|---|
| [GitHub Actions](https://github.com/alvarorg14/local-pvc-exporter/actions) and GitHub notifications | Open a failed workflow to find the first failed gate and download its diagnostics. Check scheduled run history if no release or scan appears. A release with an explicit no-changes message needs no action. |
| [Dependency Dashboard](https://github.com/alvarorg14/local-pvc-exporter/issues?q=is%3Aissue+%22Dependency+Dashboard%22) and PR checks | Review pending major updates, conflicts, failed gates, and PRs waiting for approval. |
| [Security](https://github.com/alvarorg14/local-pvc-exporter/security) and scan artifacts | Triage alerts, private advisories, and unfixed findings. Use the security policy to prioritize remediation. |
| [Releases](https://github.com/alvarorg14/local-pvc-exporter/releases) and [Automated Release runs](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/auto-release.yml) | Resume a tagged draft or a failed publication using its run and bundle. An untagged preview is normal between releases. |

GitHub can automatically disable scheduled workflows after 60 days of inactivity in a public repo. If **Automated Release** or **Vulnerability Scan** is disabled, use **Actions → workflow name → Enable workflow** or run `gh workflow enable auto-release.yml` or `gh workflow enable vuln.yml`. Confirm a release dry run or a manual scan, as appropriate, and check the next scheduled run. [GitHub workflow enablement instructions](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/disable-and-enable-workflows).
