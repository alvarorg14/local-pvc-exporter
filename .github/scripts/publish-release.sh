#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=.github/scripts/release-common.sh
source "$(dirname "$0")/release-common.sh"

operation=$1
tag=$2
commit=$3
bundle=$4
api="repos/$GITHUB_REPOSITORY/releases"

validate_version stable "$tag" "$commit"
verify_bundle_identity stable "$tag" "$commit" "$bundle"

check_release() {
  jq -e --arg tag "$tag" '
    .tag_name == $tag and .prerelease == false
  ' >/dev/null || release_error "Release $tag changed since staging."

  local git_api="repos/$GITHUB_REPOSITORY/git" object_sha
  object_sha=$(gh api "$git_api/ref/tags/$tag" --jq '.object | select(.type == "tag") | .sha')
  [[ -n "$object_sha" && $(gh api "$git_api/tags/$object_sha" --jq '.object.sha') == "$commit" ]] ||
    release_error "Tag $tag does not point at $commit."
}

stage() {
  local releases existing id payload reservation_message tag_object reserved
  releases=$(list_releases)
  existing=$(release_for_tag "$tag" <<< "$releases")
  jq -e --arg tag "$tag" --arg marker "$release_marker" --arg pattern "$stable_pattern" '
    all(.[]; .tag_name == $tag or (.tag_name | test($pattern) | not) or
      .draft == false or ((.body // "") | endswith($marker) | not))
  ' <<< "$releases" >/dev/null || release_error "Another automated release is staged."

  if [[ -n "$existing" ]]; then
    is_managed_draft <<< "$existing" || release_error "Existing release $tag conflicts with staging."
    check_release <<< "$existing"
    id=$(jq -er '.id' <<< "$existing")
    printf 'id=%s\n' "$id" >> "$GITHUB_OUTPUT"
    printf 'Reusing staged GitHub release %s at %s.\n' "$tag" "$commit"
    return
  fi

  if git show-ref --verify --quiet "refs/tags/$tag"; then
    [[ $(tag_commit "$tag") == "$commit" ]] || release_error "Tag $tag belongs to a different commit."
    reserved=$(reservation "$tag")
    [[ -n "$reserved" ]] || release_error "Tag $tag already exists outside the staged release."
  else
    reservation_message=$(printf '%s\n\n%s/%s' "$reservation_subject" "$GITHUB_RUN_ID" "$BUNDLE_ARTIFACT")
    tag_object=$(gh api --method POST "repos/$GITHUB_REPOSITORY/git/tags" \
      -f "tag=$tag" -f "message=$reservation_message" -f "object=$commit" -f type=commit \
      -f 'tagger[name]=github-actions[bot]' \
      -f 'tagger[email]=41898282+github-actions[bot]@users.noreply.github.com' --jq '.sha')
    gh api --method POST "repos/$GITHUB_REPOSITORY/git/refs" \
      -f "ref=refs/tags/$tag" -f "sha=$tag_object" --jq '.object.sha' | grep -Fx "$tag_object"
  fi

  # GitHub uses the existing tag to identify the release commit.
  payload=$(jq -n --arg tag "$tag" \
    --arg marker "$release_marker" --rawfile notes "$bundle/release-notes.md" '
    {tag_name: $tag, name: $tag, body: ($notes + "\n" + $marker),
     draft: true, prerelease: false, make_latest: "false"}
  ')
  id=$(gh api --method POST "$api" --input - --jq '.id' <<< "$payload")
  printf 'id=%s\n' "$id" >> "$GITHUB_OUTPUT"
  printf 'Staged GitHub release %s and tag %s at %s.\n' "$id" "$tag" "$commit"
}

release_assets() {
  gh api --paginate "$api/$RELEASE_ID/assets?per_page=100" | jq -s 'add // []'
}

asset_digest() {
  jq -r --arg name "$1" '
    .[] | select(.name == $name) |
    if .state == "uploaded" and (.digest // "") != "" then .digest else error("Incomplete asset: " + $name) end
  '
}

upload_assets() {
  local release assets file name expected actual
  release=$(gh api "$api/$RELEASE_ID")
  check_release <<< "$release"
  is_managed_draft <<< "$release" || release_error "Release $tag must be staged before uploading assets."
  assets=$(release_assets)
  for file in "$bundle/assets/"*; do
    name=${file##*/}
    expected=$(file_digest "$file")
    actual=$(asset_digest "$name" <<< "$assets")
    if [[ -z "$actual" ]]; then
      gh release upload --repo "$GITHUB_REPOSITORY" -- "$tag" "$file"
      actual=$(release_assets | asset_digest "$name")
    fi
    [[ "$actual" == "$expected" ]] || release_error "Release asset $name has a different digest."
    printf 'Verified release asset %s (%s).\n' "$name" "$expected"
  done
}

promote() {
  local stable expected actual floating
  stable=$(list_releases | latest_stable)
  if [[ -n "$stable" && "$stable" != "$tag" &&
    $(printf '%s\n' "$stable" "$tag" | LC_ALL=C sort -V | tail -n 1) == "$stable" ]]; then
    printf 'Stable release %s is newer than %s. Skipping floating tags.\n' "$stable" "$tag"
    return
  fi
  expected=$(jq -er '.image' "$bundle/release.json")
  actual=$(registry_digest "$image_repo:$tag")
  [[ "$actual" == "$expected" ]] ||
    release_error "The versioned image changed before promotion."
  for floating in "${tag%.*}" latest; do
    actual=$(registry_digest "$image_repo:$floating")
    if [[ "$actual" != "$expected" ]]; then
      regctl image copy "$image_repo@$expected" "$image_repo:$floating"
    fi
    actual=$(registry_digest "$image_repo:$floating")
    [[ "$actual" == "$expected" ]] ||
      release_error "Floating tag $floating has an unexpected digest."
    printf 'Verified stable tag %s:%s at %s.\n' "$image_repo" "$floating" "$expected"
  done
}

finalize() {
  local release latest=false stable
  release=$(gh api "$api/$RELEASE_ID")
  check_release <<< "$release"
  if jq -e '.draft == false' <<< "$release" >/dev/null; then
    printf 'GitHub release %s is already published.\n' "$tag"
    return
  fi
  is_managed_draft <<< "$release" || release_error "Release $tag is missing its staging marker."

  stable=$(list_releases | latest_stable)
  if [[ -z "$stable" || $(printf '%s\n' "$stable" "$tag" | LC_ALL=C sort -V | tail -n 1) == "$tag" ]]; then
    latest=true
  fi
  gh api --method PATCH "$api/$RELEASE_ID" -F draft=false -f "make_latest=$latest" --jq '.html_url'
}

case "$operation" in
  stage) stage ;;
  assets) upload_assets ;;
  promote) promote ;;
  finalize) finalize ;;
  *) release_error "Unknown publication operation: $operation" ;;
esac
