#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=.github/scripts/release-common.sh
source "$(dirname "$0")/release-common.sh"

find_bundle() {
  local name=$1 commit=$2 api="repos/$GITHUB_REPOSITORY/actions"
  local artifacts workflow_id run run_id artifact_id bundle_commit found=

  # Exclude fork and PR branch artifacts before consulting their workflow runs.
  artifacts=$(gh api --paginate "$api/artifacts?per_page=100&name=$name" |
    jq -r --arg name "$name" --arg repo "$GITHUB_REPOSITORY_ID" '
      .artifacts[] | select(.name == $name and .expired == false and
        .workflow_run.head_branch == "main" and
        (.workflow_run.repository_id | tostring) == $repo and
        (.workflow_run.head_repository_id | tostring) == $repo) |
      [.id, .workflow_run.id, .workflow_run.head_sha] | @tsv
    ')
  [[ -n "$artifacts" ]] || return 0
  workflow_id=$(gh api "$api/workflows/development.yml" --jq .id)
  while IFS=$'\t' read -r artifact_id run_id bundle_commit; do
    [[ "$artifact_id" =~ ^[0-9]+$ && "$run_id" =~ ^[0-9]+$ && "$bundle_commit" =~ $commit_pattern ]] ||
      release_error "Unexpected development artifact metadata."
    run=$(gh api "$api/runs/$run_id")
    if ! jq -e --arg workflow "$workflow_id" --arg commit "$bundle_commit" '
      (.workflow_id | tostring) == $workflow and
      .head_branch == "main" and .head_sha == $commit and
      (.event == "push" or .event == "workflow_dispatch")
    ' <<< "$run" >/dev/null; then
      continue
    fi
    [[ "$bundle_commit" == "$commit" ]] ||
      release_error "Development version is already reserved by $bundle_commit, which differs from $commit."
    [[ -z "$found" ]] || release_error "Multiple original development bundles exist for $commit."
    found=$artifact_id
    printf 'bundle_id=%s\nbundle_run=%s\n' "$artifact_id" "$run_id" >> "$GITHUB_OUTPUT"
  done <<< "$artifacts"
}

select_commit() {
  local commit version
  commit=$(git rev-parse HEAD)
  version=$(development_version "$commit")
  validate_version development "$version" "$commit"
  [[ "$commit" == "$GITHUB_SHA" ]] || release_error "Development checkout differs from the triggering commit."
  git merge-base --is-ancestor "$commit" refs/remotes/origin/main ||
    release_error "The triggering commit is outside protected main history."

  printf 'commit=%s\nversion=%s\n' "$commit" "$version" >> "$GITHUB_OUTPUT"
  printf '## Development release %s\n\nCommit %s\n\n' "$version" "$commit" >> "$GITHUB_STEP_SUMMARY"
  if [[ "${DRY_RUN:-false}" == false ]]; then
    find_bundle "development-bundle-$version" "$commit"
  fi
}

check_unpublished() {
  local version=$1 commit=$2 image chart
  validate_version development "$version" "$commit"
  image=$(registry_digest "$image_repo:$version")
  chart=$(registry_digest "$chart_repo:$version")
  [[ -z "$image" && -z "$chart" ]] ||
    release_error "Development version $version already exists but its original validated bundle is unavailable. See MAINTENANCE.md."
}

case "$1" in
  select) select_commit ;;
  check-unpublished) check_unpublished "$2" "$3" ;;
  *) release_error "Unknown development planning operation: $1" ;;
esac
