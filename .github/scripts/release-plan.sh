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
        charts/local-pvc-exporter/charts/*|charts/local-pvc-exporter/Chart.lock|\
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
  if [[ ${DRAFT_ONLY:-false} == true ]]; then
    commit=$(git rev-parse HEAD)
  fi
  if [[ -n "$explicit" ]]; then
    validate_version "$explicit"
  fi

  # Only an unpublished annotated tag owned by this workflow reserves a version.
  # This is visible even if the draft GitHub release is hidden from the read token.
  local tag published tags
  published=$(jq -r '.[] | select(.draft == false) | .tag_name' <<< "$releases")
  tags=$(git tag --list)
  pending=''
  while IFS= read -r tag; do
    [[ -n "$tag" ]] || continue
    if ! grep -Fxq -- "$tag" <<< "$published" && recovery=$(reservation "$tag"); then
      [[ -z "$pending" ]] || release_error "Multiple automated versions are staged."
      pending=$tag
    fi
  done <<< "$tags"

  if [[ -n "$pending" ]]; then
    local reserved_commit
    reserved_commit=$(tag_commit "$pending")
    if [[ ${DRAFT_ONLY:-false} == true ]]; then
      printf 'Keeping staged draft %s at %s until publication.\n' "$pending" "$reserved_commit"
      return
    elif [[ "$explicit" == "$pending" ||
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

  if [[ ! "$commit" =~ ^[0-9a-f]{40}$ ]] ||
    { [[ ${DRAFT_ONLY:-false} != true ]] && ! git merge-base --is-ancestor "$commit" "$GITHUB_SHA"; }; then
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
    if [[ ${DRAFT_ONLY:-false} == true && "$commit" == "$baseline" ]]; then
      return
    fi
  else
    printf 'No published stable release. Comparing %s against the empty tree.\n' "$commit"
    baseline=$(git hash-object -t tree /dev/null)
  fi

  changes=$(eligible_paths "$baseline" "$commit")
  if [[ -n "$changes" ]]; then
    printf 'Release-eligible paths:\n%s\n' "$changes"
  elif [[ ${DRAFT_ONLY:-false} == true ]]; then
    printf 'Refreshing release notes for %s.\n' "$commit"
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
  local tag=$1 commit=$2 releases stable existing tagged
  validate_version "$tag"
  releases=$(list_releases)
  stable=$(latest_stable <<< "$releases")
  existing=$(release_for_tag "$tag" <<< "$releases")

  if [[ -n "$existing" ]] && jq -e '.draft == false' <<< "$existing" >/dev/null; then
    [[ $(tag_commit "$tag") == "$commit" ]] ||
      release_error "Published version $tag belongs to a different commit."
    printf 'Skipping %s because it is already published at %s.\n' "$tag" "$commit"
    return
  fi

  if [[ -n "$stable" && $(printf '%s\n' "$stable" "${tag%%-*}" | LC_ALL=C sort -V | tail -n 1) == "$stable" ]]; then
    release_error "Version $tag must have a higher release version than published stable $stable."
  fi

  if git show-ref --verify --quiet "refs/tags/$tag"; then
    tagged=$(tag_commit "$tag")
    [[ "$tagged" == "$commit" ]] ||
      release_error "Tag $tag points to $tagged instead of $commit."
    reservation "$tag" >/dev/null || release_error "Tag $tag is already reserved outside the automated workflow."
  fi

  local prerelease=false
  if [[ "$tag" == *-* ]]; then
    prerelease=true
  fi

  if [[ -n "$existing" ]]; then
    if is_managed_draft <<< "$existing"; then
      if [[ $(tag_commit "$tag") != "$commit" ]] ||
        ! jq -e --argjson pre "$prerelease" '.prerelease == $pre' <<< "$existing" >/dev/null; then
        release_error "Staged version $tag is assigned to another release."
      fi
    else
      can_use_unstaged_draft "$prerelease" <<< "$existing" ||
        release_error "Version $tag conflicts with an existing draft."
      printf 'The existing unpublished draft for %s is available.\n' "$tag"
    fi
  fi

  printf 'Selected %s at %s (prerelease: %s).\n' "$tag" "$commit" "$prerelease"
  printf 'tag=%s\nprerelease=%s\n' "$tag" "$prerelease" >> "$GITHUB_OUTPUT"
}

update_draft() {
  local tag=$1 notes=$2 releases existing preview previous_tag payload api
  validate_version "$tag"
  [[ "$tag" =~ $stable_pattern ]] || release_error "The rolling draft must use a stable version."
  releases=$(list_releases)
  existing=$(release_for_tag "$tag" <<< "$releases")
  preview=$(rolling_draft <<< "$releases")
  if [[ -n "$preview" && -n "$existing" && "$preview" != "$existing" ]]; then
    release_error "The rolling draft and the existing release for $tag are different."
  fi
  existing=${existing:-$preview}

  if git show-ref --verify --quiet "refs/tags/$tag"; then
    release_error "Tag $tag already exists. The rolling draft must be untagged."
  fi
  if [[ -n "$existing" ]]; then
    can_use_unstaged_draft false <<< "$existing" ||
      release_error "Existing release $tag cannot be refreshed."
    previous_tag=$(jq -er '.tag_name' <<< "$existing")
    if git show-ref --verify --quiet "refs/tags/$previous_tag"; then
      release_error "The rolling draft is associated with existing tag $previous_tag."
    fi
  fi

  payload=$(jq -n --arg tag "$tag" --arg marker "$preview_marker" --rawfile notes "$notes" '
    {tag_name: $tag, name: $tag, target_commitish: "main", draft: true, prerelease: false,
     body: ("> Use **Automated Release** to prepare the artifacts before publishing this draft.\n\n"
            + $notes + "\n" + $marker)}
  ')
  api="repos/$GITHUB_REPOSITORY/releases"
  if [[ -n "$existing" ]]; then
    gh api --method PATCH "$api/$(jq -er '.id' <<< "$existing")" --input - --jq '.html_url' <<< "$payload"
  else
    gh api --method POST "$api" --input - --jq '.html_url' <<< "$payload"
  fi
}

case "$1" in
  select) select_commit ;;
  check) check_version "$2" "$3" ;;
  update-draft) update_draft "$2" "$3" ;;
  *) release_error "Unknown release planning operation: $1" ;;
esac
