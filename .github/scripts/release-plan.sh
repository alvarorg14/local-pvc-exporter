#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=.github/scripts/release-common.sh
source "$(dirname "$0")/release-common.sh"

# Compare the shipped files at the endpoints. Disabling rename detection includes
# both paths of a move, so a source file moved out of the build still counts.
eligible_paths() {
  git diff --no-renames --name-only -z "$1" "$2" -- |
    while IFS= read -r -d '' path; do
      case "$path" in
        *_test.go) ;;
        cmd/*.go|internal/*.go|go.mod|go.sum|Dockerfile|Dockerfile.goreleaser|.goreleaser.yaml|\
        charts/local-pvc-exporter/Chart.yaml|charts/local-pvc-exporter/values.yaml|\
        charts/local-pvc-exporter/values.schema.json|charts/local-pvc-exporter/templates/*|\
        charts/local-pvc-exporter/charts/*|charts/local-pvc-exporter/dashboards/*|charts/local-pvc-exporter/Chart.lock|\
        charts/local-pvc-exporter/.helmignore)
          printf '%s\n' "$path"
          ;;
      esac
    done
}

select_commit() {
  local releases stable baseline commit pending explicit changes recovery=
  releases=$(list_releases)
  stable=$(latest_stable <<< "$releases")
  commit=$GITHUB_SHA
  explicit=${REQUESTED_VERSION:-}
  if [[ -n "$explicit" ]]; then
    validate_version stable "$explicit" "$commit"
  fi

  # Only an unpublished annotated tag owned by this workflow reserves a version.
  # This is visible even if the draft GitHub release is hidden from the read token.
  local tag published tags
  published=$(jq -r '.[] | select(.draft == false) | .tag_name' <<< "$releases")
  tags=$(git tag --list)
  pending=''
  while IFS= read -r tag; do
    [[ "$tag" =~ $stable_pattern && "$tag" != 0.0.0 ]] || continue
    if ! grep -Fxq -- "$tag" <<< "$published"; then
      recovery=$(reservation "$tag")
      [[ -n "$recovery" ]] || continue
      [[ -z "$pending" ]] || release_error "Multiple automated versions are staged."
      pending=$tag
    fi
  done <<< "$tags"

  if [[ -n "$pending" ]]; then
    local reserved_commit
    reserved_commit=$(tag_commit "$pending")
    if [[ "$explicit" == "$pending" ||
      ( -z "$explicit" && ( "$commit" == "$reserved_commit" || ${RESUME_STAGED:-false} == true ) ) ]]; then
      recovery=$(reservation "$pending")
      printf 'Resuming staged release %s at %s.\n' "$pending" "$reserved_commit"
      explicit=$pending
      commit=$reserved_commit
    elif [[ ${DRY_RUN:-false} == false ]]; then
      release_error "Release $pending is staged at $reserved_commit. Retry that run or dispatch with version $pending."
    else
      recovery=''
    fi
  else
    recovery=''
  fi

  if [[ ! "$commit" =~ $commit_pattern ]] || ! git merge-base --is-ancestor "$commit" "$GITHUB_SHA"; then
    release_error "The selected commit must be in the history of the triggering main commit."
  fi

  if [[ -n "$stable" ]]; then
    baseline=$(tag_commit "$stable")
    if ! git merge-base --is-ancestor "$baseline" "$commit"; then
      if git merge-base --is-ancestor "$commit" "$baseline"; then
        printf 'Skipping %s because stable release %s already includes it.\n' "$commit" "$stable"
        return
      fi
      release_error "Stable tag $stable is outside the selected main history."
    fi
    printf 'Comparing stable release %s with %s.\n' "$stable" "$commit"
  else
    printf 'No published stable release. Comparing %s against the empty tree.\n' "$commit"
    baseline=$(git hash-object -t tree /dev/null)
  fi

  changes=$(eligible_paths "$baseline" "$commit")
  if [[ -n "$changes" ]]; then
    printf 'Release-eligible paths:\n%s\n' "$changes"
  elif [[ ${FORCE:-false} == true || -n "$explicit" ]]; then
    printf 'Maintainer requested a release for %s.\n' "$commit"
  else
    printf 'Skipping %s because the shipped files are unchanged.\n' "$commit"
    return
  fi

  {
    printf 'commit=%s\n' "$commit"
    printf 'base=%s\n' "${stable:+refs/tags/$stable}"
    printf 'override=%s\n' "$explicit"
    if [[ -n "$recovery" ]]; then
      printf 'resume_run=%s\nresume_bundle=%s\n' "${recovery%/*}" "${recovery#*/}"
    fi
  } >> "$GITHUB_OUTPUT"
}

check_version() {
  local tag=$1 commit=$2 releases stable existing tagged reserved=
  validate_version stable "$tag" "$commit"
  releases=$(list_releases)
  stable=$(latest_stable <<< "$releases")
  existing=$(release_for_tag "$tag" <<< "$releases")

  if [[ -n "$existing" ]] && jq -e '.draft == false' <<< "$existing" >/dev/null; then
    [[ $(tag_commit "$tag") == "$commit" ]] ||
      release_error "Published version $tag belongs to a different commit."
    printf 'Skipping %s because it is already published at %s.\n' "$tag" "$commit"
    return
  fi

  if [[ -n "$stable" && $(printf '%s\n' "$stable" "$tag" | LC_ALL=C sort -V | tail -n 1) == "$stable" ]]; then
    release_error "Version $tag must have a higher release version than published stable $stable."
  fi

  if git show-ref --verify --quiet "refs/tags/$tag"; then
    tagged=$(tag_commit "$tag")
    [[ "$tagged" == "$commit" ]] ||
      release_error "Tag $tag points to $tagged instead of $commit."
    reserved=$(reservation "$tag")
    [[ -n "$reserved" ]] || release_error "Tag $tag is already reserved outside the automated workflow."
  fi

  if [[ -n "$existing" ]]; then
    if ! is_managed_draft <<< "$existing" || [[ -z "$reserved" ]] ||
      ! jq -e '.prerelease == false' <<< "$existing" >/dev/null; then
      release_error "Version $tag conflicts with an existing draft."
    fi
  fi

  printf 'Selected stable release %s at %s.\n' "$tag" "$commit"
  printf 'tag=%s\n' "$tag" >> "$GITHUB_OUTPUT"
}

case "$1" in
  select) select_commit ;;
  check) check_version "$2" "$3" ;;
  *) release_error "Unknown release planning operation: $1" ;;
esac
