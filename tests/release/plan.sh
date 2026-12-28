#!/usr/bin/env bash
# Exercise release planning and draft updates with disposable Git and API fixtures.
set -euo pipefail

scripts=$(cd "$(dirname "$0")/../../.github/scripts" && pwd)
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT

export GITHUB_REPOSITORY=example/local-pvc-exporter
export GITHUB_OUTPUT="$scratch/outputs"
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
  "api --method POST repos/$GITHUB_REPOSITORY/releases --input - --jq .html_url"|"api --method PATCH repos/$GITHUB_REPOSITORY/releases/42 --input - --jq .html_url")
    printf '%s\n' "$3" > "$RELEASE_FIXTURE.method"
    cat > "$RELEASE_FIXTURE.draft"
    printf 'https://example.test/releases/42\n'
    ;;
  "api --method POST repos/$GITHUB_REPOSITORY/git/tags "*)
    printf 'tag-object\n'
    ;;
  "api --method POST repos/$GITHUB_REPOSITORY/git/refs "*)
    printf 'tag-object\n'
    ;;
  "api --method PATCH repos/$GITHUB_REPOSITORY/releases/42 --input -")
    cat > "$RELEASE_FIXTURE.draft"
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
DRAFT_ONLY=true plan select
expect_skip
mkdir -p .github/scripts
printf 'version=v1.8.0\n' > .github/scripts/install-tools.sh
printf 'Documentation\n' > README.md
printf 'package diskusage\n' > internal/diskusage/diskusage_test.go
commit_changes 'Documentation, test and CI tooling changes'
plan select
expect_skip
DRAFT_ONLY=true plan select
expect_output "commit=$(git rev-parse HEAD)"
expect_output 'base=refs/tags/0.3.1'

printf 'Release Drafter notes\n' > "$scratch/notes"
plan update-draft 0.3.2 "$scratch/notes"
grep -Fxq POST "$RELEASE_FIXTURE.method"
jq -e '
  .tag_name == "0.3.2" and .target_commitish == "main" and .draft and (.prerelease | not) and
  (.body | contains("Release Drafter notes")) and (.body | endswith("<!-- local-pvc-exporter release preview -->"))
' "$RELEASE_FIXTURE.draft" >/dev/null
jq --slurpfile draft "$RELEASE_FIXTURE.draft" '
  . + [$draft[0] + {id: 42, assets: []}]
' "$RELEASE_FIXTURE" > "$scratch/with-preview.json"
mv "$scratch/with-preview.json" "$RELEASE_FIXTURE"
plan update-draft 0.4.0 "$scratch/notes"
grep -Fxq PATCH "$RELEASE_FIXTURE.method"
jq -e '.tag_name == "0.4.0" and .draft' "$RELEASE_FIXTURE.draft" >/dev/null

# An explicit stable version reuses the rolling draft and replaces its preview notes.
mkdir "$scratch/bundle"
cp "$scratch/notes" "$scratch/bundle/release-notes.md"
candidate=$(git rev-parse HEAD)
jq -n --arg commit "$candidate" '{tag: "0.3.2", commit: $commit, prerelease: false}' > "$scratch/bundle/release.json"
: > "$GITHUB_OUTPUT"
GITHUB_RUN_ID=12345 BUNDLE_ARTIFACT=release-bundle-1 \
  bash "$scripts/publish-release.sh" stage 0.3.2 "$candidate" false "$scratch/bundle"
expect_output 'id=42'
jq -e '
  .tag_name == "0.3.2" and .draft and
  (.body | startswith("Release Drafter notes")) and (.body | endswith("<!-- local-pvc-exporter automated release -->"))
' "$RELEASE_FIXTURE.draft" >/dev/null
reset_fixture

printf 'go 1.27.5\n' >> go.mod
commit_changes 'Security update to the runtime toolchain'
git tag 0.3.2-rc.0
runtime=$(git rev-parse HEAD)
printf 'More documentation\n' >> README.md
commit_changes 'Newer documentation'
head=$(git rev-parse HEAD)
plan select
expect_output "commit=$head"
expect_output 'base=refs/tags/0.3.1'
plan check 0.3.2 "$head"
expect_output 'tag=0.3.2'
expect_output 'prerelease=false'
plan check 0.3.3-rc.0 "$head"
expect_output 'prerelease=true'
expect_failure check 0.3.3-rc.00 "$head"
expect_failure check 0.3.2-rc.0 "$head"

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
DRAFT_ONLY=true plan select
expect_skip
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
