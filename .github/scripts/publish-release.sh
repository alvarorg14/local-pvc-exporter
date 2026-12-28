#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=.github/scripts/release-common.sh
source "$(dirname "$0")/release-common.sh"

operation=$1
tag=$2
commit=$3
prerelease=$4
bundle=$5
api="repos/$GITHUB_REPOSITORY/releases"
chart="$bundle/local-pvc-exporter-$tag.tgz"

validate_version "$tag"
verify_bundle_identity "$tag" "$commit" "$prerelease" "$bundle"

check_release() {
  jq -e --arg tag "$tag" --argjson pre "$prerelease" '
    .tag_name == $tag and .prerelease == $pre
  ' >/dev/null || release_error "Release $tag changed since staging."

  local git_api="repos/$GITHUB_REPOSITORY/git" object_sha
  object_sha=$(gh api "$git_api/ref/tags/$tag" --jq '.object | select(.type == "tag") | .sha')
  [[ -n "$object_sha" && $(gh api "$git_api/tags/$object_sha" --jq '.object.sha') == "$commit" ]] ||
    release_error "Tag $tag does not point at $commit."
}

stage() {
  local releases existing id payload reservation_message tag_object previous_tag
  releases=$(list_releases)
  existing=$(release_for_tag "$tag" <<< "$releases")
  jq -e --arg tag "$tag" --arg marker "$release_marker" '
    all(.[]; .tag_name == $tag or .draft == false or ((.body // "") | endswith($marker) | not))
  ' <<< "$releases" >/dev/null || release_error "Another automated release is staged."

  if [[ -z "$existing" && "$prerelease" == false ]]; then
    existing=$(rolling_draft <<< "$releases")
  fi

  if [[ -n "$existing" ]]; then
    if is_managed_draft <<< "$existing"; then
      check_release <<< "$existing"
      id=$(jq -er '.id' <<< "$existing")
      printf 'id=%s\n' "$id" >> "$GITHUB_OUTPUT"
      printf 'Reusing staged GitHub release %s at %s.\n' "$tag" "$commit"
      return
    fi
    can_use_unstaged_draft "$prerelease" <<< "$existing" ||
      release_error "Existing release $tag cannot be adopted."
    previous_tag=$(jq -er '.tag_name' <<< "$existing")
    if [[ "$previous_tag" != "$tag" ]] && git show-ref --verify --quiet "refs/tags/$previous_tag"; then
      release_error "The rolling draft is associated with existing tag $previous_tag."
    fi
  fi

  if git show-ref --verify --quiet "refs/tags/$tag"; then
    [[ $(tag_commit "$tag") == "$commit" ]] || release_error "Tag $tag belongs to a different commit."
    reservation "$tag" >/dev/null || release_error "Tag $tag already exists outside the staged release."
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
  payload=$(jq -n --arg tag "$tag" --argjson pre "$prerelease" \
    --arg marker "$release_marker" --rawfile notes "$bundle/release-notes.md" '
    {tag_name: $tag, name: $tag, body: ($notes + "\n" + $marker),
     draft: true, prerelease: $pre, make_latest: "false"}
  ')
  if [[ -n "$existing" ]]; then
    id=$(jq -er '.id' <<< "$existing")
    gh api --method PATCH "$api/$id" --input - <<< "$payload" >/dev/null
  else
    id=$(gh api --method POST "$api" --input - --jq '.id' <<< "$payload")
  fi
  printf 'id=%s\n' "$id" >> "$GITHUB_OUTPUT"
  printf 'Staged GitHub release %s and tag %s at %s.\n' "$id" "$tag" "$commit"
}

registry_digest() {
  local result
  if result=$(regctl image digest "$1" --require-digest 2>&1); then
    [[ "$result" =~ ^sha256:[0-9a-f]{64}$ ]] || release_error "Unexpected registry digest for $1: $result"
    printf '%s\n' "$result"
  elif [[ "$result" == *'[http 404]'* ]]; then
    return 0
  else
    release_error "Registry lookup failed for $1: $result"
  fi
}

publish_oci() {
  local expected actual chart_digest expected_chart
  expected=$(jq -er '.image' "$bundle/release.json")
  actual=$(registry_digest "$image_repo:$tag")
  if [[ -z "$actual" ]]; then
    regctl image copy "ocidir://$bundle/image@$expected" "$image_repo:$tag"
    actual=$(registry_digest "$image_repo:$tag")
  fi
  [[ "$actual" == "$expected" ]] || release_error "Registry image $image_repo:$tag has a different digest."
  printf 'Verified published image %s:%s at %s.\n' "$image_repo" "$tag" "$expected"

  expected_chart=$(jq -er '.chart' "$bundle/release.json")
  chart_digest=$(registry_digest "$chart_repo:$tag")
  if [[ -z "$chart_digest" ]]; then
    helm push "$chart" "oci://${chart_repo%/*}"
    chart_digest=$(registry_digest "$chart_repo:$tag")
  fi
  [[ -n "$chart_digest" ]] || release_error "Unable to resolve the published Helm chart."
  regctl manifest get "$chart_repo@$chart_digest" --format raw-body |
    jq -e --arg layer "$expected_chart" '
      .config.mediaType == "application/vnd.cncf.helm.config.v1+json" and
      [.layers[] | select(.mediaType == "application/vnd.cncf.helm.chart.content.v1.tar+gzip") | .digest] == [$layer]
    ' >/dev/null || release_error "Published Helm chart $chart_repo:$tag does not match the validated archive."
  printf 'Verified published Helm chart %s:%s at %s.\n' "$chart_repo" "$tag" "$chart_digest"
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
    expected="sha256:$(sha256sum "$file" | cut -d ' ' -f 1)"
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
  local stable expected floating
  [[ "$prerelease" == false ]] || release_error "Cannot promote a prerelease to a stable image tag."
  stable=$(list_releases | latest_stable)
  if [[ -n "$stable" && "$stable" != "$tag" &&
    $(printf '%s\n' "$stable" "$tag" | LC_ALL=C sort -V | tail -n 1) == "$stable" ]]; then
    printf 'Stable release %s is newer than %s. Skipping floating tags.\n' "$stable" "$tag"
    return
  fi
  expected=$(jq -er '.image' "$bundle/release.json")
  [[ $(registry_digest "$image_repo:$tag") == "$expected" ]] ||
    release_error "The versioned image changed before promotion."
  for floating in "${tag%.*}" latest; do
    if [[ $(registry_digest "$image_repo:$floating") != "$expected" ]]; then
      regctl image copy "$image_repo@$expected" "$image_repo:$floating"
    fi
    [[ $(registry_digest "$image_repo:$floating") == "$expected" ]] ||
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

  if [[ "$prerelease" == false ]]; then
    stable=$(list_releases | latest_stable)
    if [[ -z "$stable" || $(printf '%s\n' "$stable" "$tag" | LC_ALL=C sort -V | tail -n 1) == "$tag" ]]; then
      latest=true
    fi
  fi
  gh api --method PATCH "$api/$RELEASE_ID" -F draft=false -f "make_latest=$latest" --jq '.html_url'
}

case "$operation" in
  stage) stage ;;
  oci) publish_oci ;;
  assets) upload_assets ;;
  promote) promote ;;
  finalize) finalize ;;
  *) release_error "Unknown publication operation: $operation" ;;
esac
