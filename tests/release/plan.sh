#!/usr/bin/env bash
# Exercise stable and development planning with disposable Git and API fixtures.
set -euo pipefail

scripts=$(cd "$(dirname "$0")/../../.github/scripts" && pwd)
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT

export GITHUB_REPOSITORY=example/local-pvc-exporter
export GITHUB_OUTPUT="$scratch/outputs"
export GITHUB_STEP_SUMMARY="$scratch/summary"
export GITHUB_REPOSITORY_ID=123
export DEVELOPMENT_FIXTURE="$scratch/artifacts.json"
export RELEASE_FIXTURE="$scratch/releases.json"
export DRY_RUN=false
export FORCE=false
export REQUESTED_VERSION=''
mkdir -p "$scratch/bin" "$scratch/repo"
cat > "$scratch/bin/gh" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
case "$*" in
  "api --paginate repos/$GITHUB_REPOSITORY/releases?per_page=100")
    cat "$RELEASE_FIXTURE"
    ;;
  "api --paginate repos/$GITHUB_REPOSITORY/actions/artifacts?per_page=100&name="*)
    cat "$DEVELOPMENT_FIXTURE"
    ;;
  "api repos/$GITHUB_REPOSITORY/actions/workflows/development.yml --jq .id")
    printf '99\n'
    ;;
  "api repos/$GITHUB_REPOSITORY/actions/runs/"*)
    cat "$DEVELOPMENT_FIXTURE.run"
    ;;
  *)
    exit 1
    ;;
esac
STUB
chmod +x "$scratch/bin/gh"
export PATH="$scratch/bin:$PATH"

cd "$scratch/repo"
git init -q --initial-branch=main
git config user.name 'Release test'
git config user.email 'release-test@example.test'
git config commit.gpgsign false
git config tag.gpgsign false
mkdir -p cmd/exporter internal/diskusage
printf 'package main\n' > cmd/exporter/main.go
printf 'module example/exporter\n' > go.mod
git add .
git commit -qm 'Baseline'
stable=$(git rev-parse HEAD)
git tag 0.3.1

reset_fixture() {
  cat > "$RELEASE_FIXTURE" <<'JSON'
[
  {"tag_name": "0.3.1", "draft": false, "prerelease": false},
  {"tag_name": "0.3.2-rc.0", "draft": false, "prerelease": true},
  {"tag_name": "0.0.0-dev.g0123456789ab", "draft": false, "prerelease": false},
  {"tag_name": "1.0.0", "draft": true, "prerelease": false}
]
JSON
}
reset_fixture

commit_changes() {
  git add .
  git commit -qm "$1"
}

plan() {
  : > "$GITHUB_OUTPUT"
  GITHUB_SHA=$(git rev-parse HEAD) bash "$scripts/release-plan.sh" "$@"
}

expect_output() {
  grep -Fxq "$1" "$GITHUB_OUTPUT"
}

expect_no_bundle() {
  if grep -q '^bundle_id=' "$GITHUB_OUTPUT"; then
    printf 'Unexpected recovery bundle.\n' >&2
    exit 1
  fi
}

expect_skip() {
  [[ ! -s "$GITHUB_OUTPUT" ]]
}

expect_failure() {
  if plan "$@"; then
    printf 'Expected the release planner to reject %s\n' "$*" >&2
    exit 1
  fi
}

plan select
expect_skip
mkdir -p .github/scripts
printf 'version=v1.8.0\n' > .github/scripts/install-tools.sh
printf 'Documentation\n' > README.md
printf 'package diskusage\n' > internal/diskusage/diskusage_test.go
commit_changes 'Documentation, test and CI tooling changes'
plan select
expect_skip
expect_failure check 1.0.0 "$(git rev-parse HEAD)"

mkdir -p .github/workflows tests/release
printf 'name: Published Image Vulnerability Scan\n' > .github/workflows/published-image-scan.yml
printf 'python3 tests/release/image-scans.py\n' > .github/workflows/ci.yml
printf '# Published image scanning\n' > SECURITY.md
printf '# Scan maintenance\n' > MAINTENANCE.md
touch .github/scripts/scan-published-images.sh .github/scripts/scan-image.sh \
  .github/scripts/image-vulnerabilities.jq tests/release/image-scans.py
commit_changes 'Schedule published image vulnerability scans'
plan select
expect_skip

mkdir -p docs tests/monitoring charts/local-pvc-exporter/dashboards
printf 'Monitoring guide\n' > docs/monitoring.md
printf 'Monitoring fixtures\n' > tests/monitoring/README.md
commit_changes 'Monitoring documentation and validation only'
plan select
expect_skip

printf '{"uid":"local-pvc-volumes"}\n' > charts/local-pvc-exporter/dashboards/persistent-volumes.json
commit_changes 'Ship a dashboard'
plan select
expect_output "commit=$(git rev-parse HEAD)"
git rm -q charts/local-pvc-exporter/dashboards/persistent-volumes.json
commit_changes 'Revert dashboard change'
plan select
expect_skip

printf 'go 1.27.5\n' >> go.mod
commit_changes 'Security update to the runtime toolchain'
git tag 0.3.2-rc.0
# A historical reservation with a prerelease suffix is outside stable planning.
git tag -a -m $'local-pvc-exporter automated release\n\n12345/release-bundle-1' 9.0.0-rc.0
runtime=$(git rev-parse HEAD)
printf 'More documentation\n' >> README.md
commit_changes 'Newer documentation'
head=$(git rev-parse HEAD)
plan select
expect_output "commit=$head"
expect_output 'base=refs/tags/0.3.1'
for tag in 0.3.2 0.4.0 2.0.0; do
  plan check "$tag" "$head"
  expect_output "tag=$tag"
done
for tag in 0.3.3-rc.0 0.0.0-dev.g0123456789ab 0.0.0 v0.3.2 0.03.2 0.3.3+build; do
  expect_failure check "$tag" "$head"
done
REQUESTED_VERSION=0.0.0-dev.g0123456789ab expect_failure select

# Explicitly forcing a release still uses the selected main commit.
git restore --source="$stable" go.mod
commit_changes 'Revert runtime update'
plan select
expect_skip

printf 'FROM gcr.io/distroless/static-debian13:nonroot@sha256:%064d\n' 1 > Dockerfile.goreleaser
commit_changes 'Update production image digest'
plan select
expect_output "commit=$(git rev-parse HEAD)"
git rm -q Dockerfile.goreleaser
commit_changes 'Revert production image digest'
plan select
expect_skip

FORCE=true plan select
expect_output "commit=$(git rev-parse HEAD)"
REQUESTED_VERSION=9.0.0 plan select
expect_output 'override=9.0.0'

# A retry pins both the staged SHA and the original validated bundle.
git tag -a -m $'local-pvc-exporter automated release\n\n12345/release-bundle-1' 0.3.2 "$runtime"
expect_failure select
RESUME_STAGED=true plan select
expect_output "commit=$runtime"
expect_output 'resume_bundle=release-bundle-1'
REQUESTED_VERSION=0.3.2 plan select
expect_output "commit=$runtime"
expect_output 'override=0.3.2'
expect_output 'resume_run=12345'
expect_output 'resume_bundle=release-bundle-1'
plan check 0.3.2 "$runtime"
expect_output 'tag=0.3.2'
expect_failure check 0.3.2 "$head"

jq '. + [{"tag_name": "0.3.2", "draft": false, "prerelease": false}]' "$RELEASE_FIXTURE" > "$scratch/published.json"
mv "$scratch/published.json" "$RELEASE_FIXTURE"
plan check 0.3.2 "$runtime"
expect_skip
expect_failure check 0.3.2 "$head"
printf 'Release planner scenarios passed.\n'

develop() {
  : > "$GITHUB_OUTPUT"
  GITHUB_SHA=$1 bash "$scripts/development-plan.sh" select
}

version="0.0.0-dev.g${head:0:12}"
printf '{"artifacts":[]}\n' > "$DEVELOPMENT_FIXTURE"
git update-ref refs/remotes/origin/main HEAD
git checkout -q --detach "$head"
GITHUB_RUN_ID=12345 develop "$head"
expect_output "commit=$head"
expect_output "version=$version"
grep -Fq "$head" "$GITHUB_STEP_SUMMARY"

git tag 10.1.0 "$head"
GITHUB_RUN_ID=54321 SOURCE_DATE_EPOCH=12345678 develop "$head"
expect_output "version=$version"

# The triggering SHA and the checked-out SHA must agree.
if develop "$runtime"; then
  printf 'Accepted the wrong checkout.\n' >&2
  exit 1
fi

git update-ref refs/remotes/origin/main "$runtime"
if develop "$head"; then
  printf 'Accepted a commit outside main history.\n' >&2
  exit 1
fi
git update-ref refs/remotes/origin/main main
git checkout -q --detach "$runtime"
develop "$runtime"
expect_output "version=0.0.0-dev.g${runtime:0:12}"
[[ "${runtime:0:12}" != "${head:0:12}" ]]

# Test the trust checks with a real same-prefix collision fixture.
git checkout -q --detach "$head"
jq -n --arg name "development-bundle-$version" --arg commit "$head" '
  {artifacts: [{id: 456, name: $name, expired: false,
    workflow_run: {id: 789, repository_id: 123, head_repository_id: 123, head_sha: $commit, head_branch: "main"}}]}
' > "$DEVELOPMENT_FIXTURE"
jq -n --arg commit "$head" '{workflow_id: 99, head_branch: "main", head_sha: $commit, event: "push"}' > "$DEVELOPMENT_FIXTURE.run"
develop "$head"
expect_output 'bundle_id=456'
expect_output 'bundle_run=789'
DRY_RUN=true develop "$head"
expect_no_bundle

jq '.event = "pull_request"' "$DEVELOPMENT_FIXTURE.run" > "$scratch/other.json"
mv "$scratch/other.json" "$DEVELOPMENT_FIXTURE.run"
develop "$head"
expect_no_bundle

suffix=0000000000000000000000000000
if [[ "$head" == "${head:0:12}$suffix" ]]; then
  suffix=1111111111111111111111111111
fi
collision="${head:0:12}$suffix"
jq --arg sha "$collision" '.artifacts[0].workflow_run.head_sha = $sha' "$DEVELOPMENT_FIXTURE" > "$scratch/other.json"
mv "$scratch/other.json" "$DEVELOPMENT_FIXTURE"
jq --arg sha "$collision" '.head_sha = $sha | .event = "push"' "$DEVELOPMENT_FIXTURE.run" > "$scratch/other.json"
mv "$scratch/other.json" "$DEVELOPMENT_FIXTURE.run"
if develop "$head"; then
  printf 'Accepted a different full SHA with the same development version.\n' >&2
  exit 1
fi

for sha in "${head:0:12}" "${head^^}" "${head}abc" "z${head:1}"; do
  if bash -c 'source "$1"; development_version "$2"' _ "$scripts/release-common.sh" "$sha"; then
    printf 'Accepted malformed SHA %s.\n' "$sha" >&2
    exit 1
  fi
done
printf 'Development planner scenarios passed.\n'
