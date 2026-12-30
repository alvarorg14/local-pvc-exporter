# Maintaining local-pvc-exporter

The project maintains per-PVC storage metrics for Kubernetes `hostPath` and `local` volumes. Prioritize security fixes, compatibility, and reliability. Preserve existing metric names, labels, flags, environment variables, and Helm behavior within a release series. Consider features when they solve a concrete problem in this scope. Continue to triage reported bugs and [private security advisories](SECURITY.md).

Renovate proposes and queues compatible updates. GitHub waits for required checks, a current branch, and an approving review before squash-merging. Once automatic approval is enabled, a dedicated GitHub App can review eligible Renovate updates. GitHub Actions batches releasable changes into a weekly stable release. Maintainers review incompatible updates, resolve failed gates, and expedite security releases when needed.

## Dependency updates

[`renovate.json`](renovate.json) manages Go modules and the Go directive, Docker image tags and digests, pinned GitHub Actions, CI and release tools, and Kind and integration fixture images. Regular branch creation is scheduled Monday through Friday from 00:00 to 06:00 UTC, with up to five ordinary branches and pull requests and two new PRs per hour. Renovate requests rebases when branches fall behind `main`.

The Helm values manager skips `ghcr.io/alvarorg14/local-pvc-exporter`. Release packaging sets the chart's `appVersion` to the corresponding exporter image version, and the empty default `image.tag` lets the chart use that version. Users can still supply an explicit tag.

| Updates eligible for squash auto-merge | Minimum age and scope |
|---|---|
| Direct Go module patches with regular version tags | Three days. A module PR may carry up to five compatible indirect patch changes to maintain the module graph. |
| Stable `github.com/prometheus/client_golang` minor updates | Seven days. |
| Kubernetes client patches | Three days. `k8s.io/api`, `k8s.io/apimachinery`, and `k8s.io/client-go` move to one version as a group. |
| Go toolchain patches | Three days. The directive in `go.mod` and pinned Alpine builder tag in `Dockerfile` move to the same version. CI and release jobs take their toolchain from `go.mod`. |
| Alpine Go builder digest refreshes | Three days using the Docker Hub tag timestamp. The tag stays fixed. |
| Distroless runtime digest refreshes | Both Dockerfiles move to the same digest of the pinned `nonroot` tag. The registry lacks a suitable Renovate digest timestamp for this pin. Both production images still pass the container scan. |
| actionlint and golangci-lint patches | Three days. |
| Stable actionlint and golangci-lint minor updates | Seven days. |

Age-gated updates need a known release timestamp for every group member. The Dashboard can request a PR for a held update so a maintainer can verify the upstream release. Renovate runs `go mod tidy` for Go module updates and filters ordinary updates against the existing toolchain. Standalone indirect Go module updates need a Dashboard request or vulnerability alert. Lock-file maintenance is disabled.

Major updates, most minor updates, pre-1.0 minor releases, standalone indirect updates, and broader transitive changes need manual review. GitHub Actions, the Dockerfile frontend, integration image updates, and tools used for publication or security validation also need manual review. Keep Kubernetes client versions and Go toolchain pins aligned on manual upgrades. Preserve the upstream version comment next to each Action SHA, the readable tag next to each Docker digest, and the Renovate annotation next to each CI tool pin. Verify multi-platform digests against upstream before changing image pins.

When updating the Kind node image or the CI `kubectl` pin, keep `kubectl` within one minor version of the integration cluster's Kubernetes version. [Kubernetes version skew policy](https://kubernetes.io/releases/version-skew-policy/#kubectl)

ShellCheck and `regctl` updates require human review. In the same PR, update the version and the SHA-256 digest published by GitHub for the exact Linux AMD64 asset listed in [`install-tools.sh`](.github/scripts/install-tools.sh). `workflow-lint` downloads and verifies both assets before running the lint checks.

Vulnerability alerts request the lowest patched version and can bypass ordinary scheduling and observation periods. Special alert limits are three branches and three pull requests. A Kubernetes advisory can open an individual PR promptly for a maintainer to coordinate an aligned fix. Alert PRs keep their `dependencies` or `ci` policy label and may carry `security` as a tracking label. All merge and release gates still apply. See [the security policy](SECURITY.md#ci-and-release-security).

### Renovate policy outcomes

The policy logs a JSON classification containing the outcome, reason, PR number, exact head and base SHAs, trusted Renovate identity, and native auto-merge state. An evaluation error can leave fields unknown. The GitHub commit status is a branch protection signal. A successful status satisfies one of the ten required checks.

| Classification | Commit status | When it applies |
|---|---|---|
| `AUTO_APPROVABLE` | Success | A same-repository Renovate PR has one verified commit on the live `main` revision, meets the dependency policy, and GitHub identifies Renovate as the actor that enabled native squash auto-merge. The App can supply the required review after approval validation in `enabled` mode. |
| `MANUAL_REVIEW_REQUIRED` | Success | An ordinary PR follows the usual review path, as does a Renovate PR with auto-merge disabled, including dependency changes outside the permitted scope. |
| `REJECTED` | Failure or error | A Renovate auto-merge request is out of policy or its origin cannot be verified, or the evaluation encounters invalid metadata, an API or Git failure, or state that keeps changing. |

The workflow serializes evaluations for each PR and head SHA. It reads the live PR, marks the event head pending, and confirms the open state, head, base, identity, and auto-merge request before publishing the final status. A superseded or closed PR evaluation stops without publishing a final verdict. If the base or auto-merge metadata changes on the same head, the workflow discards the result and reevaluates once. Persistent changes or evaluation errors block the event head. A canceled run or a GitHub outage can leave a pending status or prevent the workflow from replacing an earlier status.

### Automatic Renovate approval

Renovate requests native squash auto-merge. **Renovate Policy** posts `Renovate merge eligibility` on the head commit. **Renovate Approval** runs when CI, Vulnerability Scan, PR Policy, or Renovate Policy completes, at minute 23 each hour, and on demand. It checks out the workflow revision on `main` and compares it with the live branch. It reruns the same classifier on the current PR head and base using Git data and a read-only Actions token. The live job runs only for eligible revisions and uses a short-lived, repository-scoped GitHub App token to submit an approving review for the exact head SHA. GitHub enforces the ruleset and performs the squash merge.

The approver reads the active required status check rules and matches their contexts and GitHub Actions integration ID against the expected checks. It matches PR checks on the head or GitHub's test merge commit to the current PR, the expected workflow, and the workflow jobs. It verifies both parents of the test merge commit and ties the head's policy status to the current protected policy run. Immediately before a review it reruns classification and check validation, checks the review decision and existing App reviews, and verifies the PR and protected base again. An already satisfied review requirement skips automation. A dismissed App review stays dismissed for that head. A new head has to pass the entire evaluation.

#### Configure the App and environment

1. As `alvarorg14`, open **Profile picture → Settings → Developer settings → GitHub Apps → New GitHub App**. Enter `local-pvc-exporter-approver` or an available unique name. Use the description “Approves eligible Renovate dependency updates for local-pvc-exporter.” and the homepage `https://github.com/alvarorg14/local-pvc-exporter`. Leave the callback URL and OAuth options blank or off. Clear **Active** under **Webhook** and leave event subscriptions empty. Under **Where can this GitHub App be installed?**, select **Only on this account**. [Registering a GitHub App](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/registering-a-github-app)
2. Under **Permissions → Repository permissions**, set **Pull requests** to **Read and write** and keep **Metadata** at **Read-only**. Leave all other repository permissions and all organization and account permissions at **No access**. Select **Create GitHub App**. Open the App's **Install App → Install** beside `alvarorg14`, choose **Only select repositories**, select `local-pvc-exporter`, and complete installation. Keep the App outside every ruleset bypass list. [Installing a GitHub App](https://docs.github.com/en/apps/using-github-apps/installing-your-own-github-app)
3. In `alvarorg14/local-pvc-exporter`, open **Settings → Environments → New environment**, enter `renovate-approval`, and select **Configure environment**. Under **Deployment branches and tags**, select **Selected branches and tags**, choose **Add deployment branch or tag rule**, select rule type **Branch**, and enter `main`. Leave required reviewers off. [Managing environments](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments)
4. Open **Repository Settings → Secrets and variables → Actions → Variables → New repository variable**. Add `RENOVATE_APPROVER_CLIENT_ID` from the App's settings and `RENOVATE_APPROVER_APP_SLUG` from the URL of the App's settings page, `https://github.com/settings/apps/<slug>`. The slug lets the read-only job recognize the App's reviews without minting a token. Add `RENOVATE_APPROVAL_MODE` with the value `dry-run`.
5. In **Profile picture → Settings → Developer settings → GitHub Apps**, select **Edit** beside the App and open **Credentials → Key pairs → New key**. In the repository, open **Settings → Environments → renovate-approval → Environment secrets → Add environment secret**. Name it `RENOVATE_APPROVER_PRIVATE_KEY` and paste the complete PEM there. Keep the key out of repository-level secrets, repository files, artifacts, logs, and chats. Only the protected approval job uses the key. Its pinned token action requests pull requests write access for this repository and revokes the token during job cleanup. [Managing GitHub App private keys](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/managing-private-keys-for-github-apps)

#### Dry run, activation, and monitoring

1. After merging the implementation, set `RENOVATE_APPROVAL_MODE=dry-run` under **Repository Settings → Secrets and variables → Actions → Variables**. Dry run is available before creating the App or environment. In **Actions → Renovate Approval → Run workflow**, select `main`, leave **Evaluate without submitting reviews** checked, and optionally enter a PR number. A manual run can request live evaluation by clearing that checkbox only when the repository mode is `enabled`. `disabled`, a missing value, and an invalid value all prevent approval.
2. Open the run's **Summary** and the **Discover and evaluate pull requests** step. Compare the reported head and base SHAs with the live PR. An eligible low-risk update with all checks passing should report **Would approve**. Check an existing high-risk update and an ordinary PR for **Manual review required** or **Rejected by policy** as applicable. Use existing PRs and the regression suite for negative cases.
3. Set `RENOVATE_APPROVAL_MODE=enabled` in the same **Variables** tab after the dry runs pass. Observe the next eligible Renovate PR. Confirm the summary reports **Approved**, the PR shows a review from the App for the evaluated head, and GitHub counts it and merges the PR natively via squash. Confirm high-risk and ordinary PRs still need human review. Keep [issue #58](https://github.com/alvarorg14/local-pvc-exporter/issues/58) open until a real eligible PR merges with the App review satisfying the ruleset.
4. For **Pending required checks** or **Blocked required checks**, inspect the named jobs on the PR's **Checks** tab and the linked Renovate Policy run. Verify the branch is up to date, the expected checks are pinned to GitHub Actions, and the latest run is for the current PR. For **Superseded revision**, wait for the next run or dispatch a new run on `main`. For an evaluation or authentication error, check the job log, the App installation and slug, the Client ID and secret, and the environment's `main` rule. Use the human review path if GitHub rejects the App review or does not count it towards the rule.

Major or otherwise out-of-policy dependency changes, ordinary contributors' PRs, and updates without a verified Renovate auto-merge request use the human review path. A stale base, missing checks, or an API error can also prevent automated approval. GitHub reads and review creation are separate requests. An intervening push can supersede an evaluation, so reviews specify the exact head and the ruleset enforces strict synchronization and stale review dismissal.

#### Pause, dismiss a review, or rotate the key

1. Set `RENOVATE_APPROVAL_MODE=disabled` under **Repository Settings → Secrets and variables → Actions → Variables**. In **Actions → Renovate Approval**, open each active run and select **Cancel workflow**. The workflow uses the mode supplied by GitHub Actions and the workflow token lacks API access to reread repository variables. Cancel queued and running workflows for an immediate pause. Use **Actions → Renovate Approval → … → Disable workflow** if needed.
2. To stop queued merges, open **Repository Settings → General → Pull Requests**, clear **Allow auto-merge**, and verify the queues are canceled. Existing App reviews and auto-merge requests can persist when the approval mode is disabled. To dismiss an App review, open **Pull requests → the PR → Conversation**, expand the review summary in the merge box, open the menu beside the App review, choose **Dismiss review**, and record the reason. If you want manual handling after a rebase as well, disable native auto-merge on that PR. [Dismissing a pull request review](https://docs.github.com/en/pull-requests/how-tos/review-pull-requests/dismissing-a-pull-request-review)
3. To stop App access, use **Profile picture → Settings → Applications → Installed GitHub Apps → Configure** beside the App and choose **Suspend** or **Uninstall**. To rotate the private key, pause approval and cancel active runs. Open **Profile picture → Settings → Developer settings → GitHub Apps**, select **Edit** beside the App, then open **Credentials → Key pairs → New key**. Replace the environment secret under **Repository Settings → Environments → renovate-approval → Environment secrets**. In **Key pairs**, select **Delete** beside the old key and confirm. Resume with the dry-run and activation procedure. If a key is exposed, suspend the installation immediately and delete the exposed key as soon as GitHub permits it. GitHub requires a replacement before deleting a sole key.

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
| [Vulnerability Scan](.github/workflows/vuln.yml) | Runs `govulncheck` on PRs, Mondays at 06:00 UTC, on demand, and through both release workflows. |
| [Renovate Policy](.github/workflows/renovate-policy.yml) | Uses the protected base via `pull_request_target` to validate trusted bot and repository IDs, GitHub-verified commits, and allowed changes. Reads PR content as Git data and reports `Renovate merge eligibility` on the current head SHA. |
| [Renovate Approval](.github/workflows/renovate-approval.yml) | Rechecks dependency scope, required checks, and review state on protected `main`. A dedicated App submits exact-head approvals in live mode. |
| [Development Release](.github/workflows/development.yml) | Validates each triggering `main` SHA and publishes revision-specific images and charts. Supports manual dry runs and bundle recovery. |
| [Automated Release](.github/workflows/auto-release.yml) | Selects eligible changes for a stable release on Mondays or on demand. |
| [Draft Release Notes](.github/workflows/release-drafter.yml) | Uses Release Drafter in read-only mode to generate a version and notes for the selected SHA, then checks version availability. |
| [Release](.github/workflows/release.yml) | Reruns CI and Go vulnerability scanning for the exact candidate, builds and validates the bundle, and publishes GitHub and GHCR artifacts in gated jobs. |

The default-branch ruleset requires these ten statuses from GitHub Actions:

| Required status | Validation |
|---|---|
| `Check labels` | Exactly one [PR policy label](CONTRIBUTING.md#pull-requests). |
| `test` | Module verification, race-enabled tests, coverage, and build. |
| `integration` | Two-node Kind tests for PVC discovery, usage, retention and expiration, process restart, and volume replacement and deletion. |
| `lint` | golangci-lint. |
| `helm` | Chart lint, template, and package, plus Grafana query and rendered Prometheus rule validation using pinned promtool. |
| `goreleaser` | Multi-platform builder and snapshot, Linux AMD64 and ARM64 archives and images, and Syft SPDX SBOMs. |
| `container-scan` | Trivy reports for both production images, with gates for scanner errors and fixable HIGH and CRITICAL findings. |
| `workflow-lint` | actionlint, ShellCheck, release planning, publication and image scan fixtures, Renovate policy and approval tests, and strict Renovate config validation. |
| `govulncheck` | Reachable Go vulnerabilities and scanner errors. |
| `Renovate merge eligibility` | Reports the [Renovate policy outcome](#renovate-policy-outcomes) on the evaluated head SHA. |

Both release workflows call the seven CI jobs and `govulncheck` for the exact SHA when building new bundles. Development Release owns validation for pushes to `main`. The two PR-only policies are enforced when changes merge into `main`. Release publication also requires bundle and registry verification. For scan failures, inspect the published scan artifacts. [Security reports](SECURITY.md#ci-and-release-security)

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
make test-monitoring
helm package charts/local-pvc-exporter --destination /tmp
govulncheck ./...
actionlint
shellcheck .github/scripts/*.sh tests/release/*.sh
bash tests/release/plan.sh
python3 tests/release/publication.py
python3 tests/release/image-scans.py
python3 tests/renovate-policy.py
python3 tests/renovate-approval.py
npm exec --yes --package renovate@45.60.0 -- renovate-config-validator --no-global --strict renovate.json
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
- **Settings → Rules → Rulesets → Main branch protection** targets the default branch. Keep it active with strict status checks, restricted deletions, blocked force pushes, a required pull request, one approving review, dismissal of stale reviews, and extra approval for unattributed changes. Keep Renovate and the approver App outside the bypass list. Before renaming a required check, verify the replacement on a PR head and coordinate the ruleset and approval validation changes. Keep GitHub Actions as the status check source. Human review remains mandatory for PRs outside the automated approval policy. [GitHub ruleset capabilities](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets)
- **Settings → Actions → General** enables Actions, defaults the token to read-only, and keeps the setting to create and approve pull requests off. Workflow files grant narrow writes for the trusted head status, draft and release changes, and GHCR publication. Keep the image and chart packages public and grant this repository Actions write access to them in their package settings.
- **Settings → Advanced Security** maintains the dependency graph and Dependabot alerts. **Installed GitHub Apps → Renovate → Configure** controls repository access and the App's permissions. Confirm it can read alerts, update the Dashboard, open and update dependency branches and pull requests, and request GitHub auto-merge.

## Release lifecycle

Both channels build exact-version archives and images with GoReleaser in snapshot mode. Trivy and the bundle assembler download the same platform image archives by artifact ID. The assembler verifies the OCI image configs against the scanned Docker archives, creates the image index and platform SPDX SBOMs, verifies the binary checksums, and packages and renders the chart with the release version as both chart and app version. The publishers verify the versioned image index, platforms, and chart manifest and archive in GHCR.

### Development releases

Every push to protected `main` can publish a development build. The workflow retains the triggering commit when newer pushes arrive. It uses `0.0.0-dev.g<short-sha>` with the first 12 lowercase hexadecimal characters of that commit SHA. The `g` makes the short SHA a valid alphanumeric SemVer identifier. The reserved `0.0.0` namespace keeps development versions independent of stable version selection. Select these versions explicitly and use the run or commit history for publication order.

Development has its own concurrency group. GitHub queues up to 100 pending runs and allows in-progress runs to finish. Monitor any run canceled because the queue reached its limit and rerun it from its original run page. [GitHub Actions concurrency](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency)

The only published references are the exact development tags at `ghcr.io/alvarorg14/local-pvc-exporter` and `oci://ghcr.io/alvarorg14/charts/local-pvc-exporter`. Development uses GHCR and Actions artifacts for distribution. For a build without publication, use **Actions → Development Release → Run workflow** on `main`. Manual runs default to dry run and store a `development-preview-*` artifact.

Use the successful publish job summary or the GHCR package versions to find available builds. The full commit SHA is in the image revision label and in `release.json` in the bundle. That file also records the version, release channel, image index, platform digests, chart archive digest, checksum file digests, and originating Actions run. [Development Release runs](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/development.yml) · [Image package](https://github.com/alvarorg14/local-pvc-exporter/pkgs/container/local-pvc-exporter) · [Chart package](https://github.com/alvarorg14/local-pvc-exporter/pkgs/container/charts%2Flocal-pvc-exporter)

The original run retains its `development-bundle-<version>` artifact for 30 days. Sign in to GitHub with repository read access and download it from the run's **Artifacts** section, or authenticate the CLI with `gh auth login` and use the original run ID from the summary. Binaries and both kinds of SPDX SBOM are in `assets/`.

```bash
gh run download RUN_ID --repo alvarorg14/local-pvc-exporter \
  --name "development-bundle-$version"
(cd assets && sha256sum --check --strict checksums.txt && sha256sum --check --strict image-sbom-checksums.txt)
```

GHCR retains published versions. For manual retention review after 90 days, compare exact development tags and digests against deployment manifests, Helm release versions and values, running Pod image IDs, GitOps repositories, and test environments. Include images pinned by digest and any references used for rollback. Review image and chart packages together and delete only confirmed unused development package versions whose manifests carry no stable or other retained tags.

### Recover a development publication

1. Open the original run summary and check the commit, version, bundle, and failed step. For validation failure, review the CI or scanner reports. Rerun the original run or its failed jobs after correcting transient infrastructure problems.
2. If the image or chart was already published, rerun the original run or its failed jobs. The workflow finds the retained bundle from the trusted `main` run, reuses its exact bytes, and verifies both package references. Registry lookup failures, conflicting digests, and different full SHAs stop publication.
3. If the bundle expired, keep the existing versioned packages. To finish a partial publication, recover a saved copy of the original validated bundle and verify its run, full SHA, and checksums. A maintainer with authorized GHCR write access can run `bash .github/scripts/publish-oci.sh development "$version" "$commit" "$bundle_dir"` from trusted `main` with the pinned Helm and regctl clients. Coordinate manual recovery outside active Development Release runs.
4. If the original bundle is unavailable or the full SHA conflicts, use a subsequent validated commit for a new development version. Record the affected version, existing digests, and originating run for investigation.

### Stable releases

Every Monday at 08:15 UTC, **Automated Release** compares the selected `main` SHA with the highest published stable tag. Net changes to production Go files, Go modules, the Dockerfiles, GoReleaser config, or functional Helm chart files qualify. The chart includes the shipped files under `charts/local-pvc-exporter/dashboards/`. Documentation, tests, and CI-only changes can appear in the notes for a release with eligible changes. Changes reverted across the comparison range leave no net change to ship.

Release Drafter groups PR notes by policy label and resolves the largest applicable version increment. Breaking changes to shipped paths select major. Features, enhancements, and deprecations touching those paths select minor. Other eligible changes select patch, including fixes and runtime dependency patches. Historical prereleases are excluded from the stable baseline. Keep the path predicates aligned. [Release Drafter template](.github/release-drafter-template.yml) · [Release planner](.github/scripts/release-plan.sh)

A live run reserves an annotated stable Git tag, stages a GitHub Release, uploads and verifies assets, publishes and verifies the exact GHCR image and chart, promotes the stable image aliases, and finalizes the GitHub Release. Stable images use `X.Y.Z`, `X.Y`, and `latest`. GitHub Releases carries both Linux archives, the two binary SPDX JSON files, and the two image SPDX JSON files, with `checksums.txt` and `image-sbom-checksums.txt`.

### Preview and dispatch

Use **Actions → Automated Release → Run workflow** on `main` to preview a proposed stable version and notes. Manual runs default to dry run. Verify the SHA, version, notes, platform and chart checks, and `release-bundle-*` artifact. A no-change run can be successful while skipping those jobs. Set `force=true` to preview or release a commit with no net changes to shipped files.

```bash
gh workflow run auto-release.yml --ref main -f dry_run=true
gh workflow run auto-release.yml --ref main -f dry_run=false
```

Before dispatching a live run, confirm that `main` still points to the SHA validated in the dry run. Use the same path for an expedited security release. Leave `version` empty to use Release Drafter's result. An explicit `version` must be unprefixed stable `X.Y.Z` and permits dispatch if shipped files are unchanged.

### Migrate old release drafts

Development builds replace new release candidates and the automatic rolling stable preview. A live stable run manages its own staged draft after reserving the annotated tag.

At migration review, the rolling `0.3.3` preview (release ID `501221590`) and the unpublished `0.3.2-rc.0` draft (release ID `347865096`) were both untagged and had no assets or matching OCI versions. The repository owner can remove these through **Releases → Edit draft → Delete** after rechecking these conditions. The rolling preview ends with `<!-- local-pvc-exporter release preview -->`. Remove that preview before a live stable run proposes its version. Preserve published releases, tags and packages, and any draft with an annotated reservation, the automated release staging marker, or signs of partial publication. [Repository Releases](https://github.com/alvarorg14/local-pvc-exporter/releases)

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

Run `bash tests/integration/run.sh --published "$version"` to install the downloaded package and its default image in disposable Kind. The runner checks metrics on both nodes and uninstalls the release. For the upgrade, rollback and live monitoring procedures, see [release-readiness smoke tests](CONTRIBUTING.md#release-readiness-smoke-tests). Compare the chart archive SHA-256 from the bundle with the downloaded file. Compare the OCI manifest digest separately with the registry or publish job summary.

### Verify the rollout after merging the development workflow

1. Compare the first automatic Development Release run's head SHA, version, and retained bundle. The version must carry exactly the first 12 characters of that SHA. Compare the pre-merge stable image alias, exact image, and chart digests with their post-merge values.
2. Pull the exact development image for both platforms with `docker pull --platform linux/amd64` and `docker pull --platform linux/arm64`, each followed by the versioned image reference. Compare the index and platform digests with `release.json` and the OCI chart digest with the publish job summary. Pull the exact chart with `helm pull`, compare the archive's SHA-256 with the `chart` field in `release.json`, and check the rendered image with `helm template`.
3. Follow the Kind smoke test above with the development chart version and its default image. Confirm the DaemonSet uses the expected versioned image, both pods start, and the exporter serves metrics.
4. Check that the development version has no Git tag or GitHub Release. Observe the next eligible Renovate PR's approval and merge. Dispatch **Automated Release** with `dry_run=true` and use `force=true` if shipped files are unchanged, then verify the proposed stable version and notes.

## Published image vulnerability scans

**Published Image Vulnerability Scan** runs Mondays at 07:00 UTC. In **Actions → Published Image Vulnerability Scan → Run workflow**, select `main`. The manual run resolves the current stable release the same way as the scheduled run.

```bash
gh workflow run published-image-scan.yml --ref main
```

Open the run summary to see the stable release, image index, and both platform outcomes. Download the 30-day artifact for full and unfixed Trivy reports, exact image digests, database metadata, and the scan log. A file with an `-incomplete.json` suffix is scanner output for diagnosis. Treat an `UNKNOWN` result as incomplete. Enable **Actions** notifications for workflow runs in GitHub notification settings and select **Send notifications for failed workflows only** to receive failure notices. [Workflow runs](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/published-image-scan.yml) · [GitHub notification settings](https://github.com/settings/notifications)

- For a transient API, registry, or Trivy database error, review the scan log and rerun the workflow on `main`. If an identity or coverage error persists, compare the selected release and digest metadata with the published artifacts before using the reports.
- For a fixable HIGH or CRITICAL finding, review the package and fixed version in the summary and download both full reports. Check the Renovate Dependency Dashboard for a corresponding runtime image, Go toolchain, or Go module update. Prepare a maintainer fix when Renovate cannot address the finding. Assess unfixed findings using the security policy. Fixes go through the existing review and release gates and ship in a new stable version. Use the existing expedited stable release process when warranted. [Security policy](SECURITY.md#ci-and-release-security) · [Stable release dispatch](#preview-and-dispatch)

## Monitoring

| Where to look | When to intervene |
|---|---|
| [GitHub Actions](https://github.com/alvarorg14/local-pvc-exporter/actions) and GitHub notifications | Open a failed workflow to find the first failed gate and download its diagnostics. Check scheduled run history if no release or scan appears. A release with an explicit no-changes message needs no action. |
| [Dependency Dashboard](https://github.com/alvarorg14/local-pvc-exporter/issues?q=is%3Aissue+%22Dependency+Dashboard%22) and PR checks | Review pending major updates, conflicts, failed gates, and PRs waiting for approval. |
| [Security](https://github.com/alvarorg14/local-pvc-exporter/security) and scan artifacts | Triage alerts, private advisories, and unfixed findings. Use the security policy to prioritize remediation. |
| [Published Image Vulnerability Scan runs](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/published-image-scan.yml) | Review failed gates and unknown platform results, and check that the weekly scan is active. |
| [Development Release runs](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/development.yml) | Retry a failed job with the original validated bundle, or investigate a version conflict. |
| [Releases](https://github.com/alvarorg14/local-pvc-exporter/releases) and [Automated Release runs](https://github.com/alvarorg14/local-pvc-exporter/actions/workflows/auto-release.yml) | Resume a tagged stable draft using its run and bundle. |

GitHub can automatically disable scheduled workflows after 60 days of inactivity in a public repo. If **Automated Release**, **Vulnerability Scan**, or **Published Image Vulnerability Scan** is disabled, use **Actions → workflow name → Enable workflow**. The equivalent CLI commands are `gh workflow enable auto-release.yml`, `gh workflow enable vuln.yml`, and `gh workflow enable published-image-scan.yml`. Confirm a release dry run or a manual scan, as appropriate, and check the next scheduled run. [GitHub workflow enablement instructions](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/disable-and-enable-workflows).
