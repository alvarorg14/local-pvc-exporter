#!/usr/bin/env bash
# shellcheck disable=SC2034

# The repository's tags omit a v prefix. OCI tags cannot contain build metadata.
stable_pattern='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
version_pattern="${stable_pattern%\$}(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$"
release_marker='<!-- local-pvc-exporter automated release -->'
preview_marker='<!-- local-pvc-exporter release preview -->'
reservation_subject='local-pvc-exporter automated release'
reservation_pattern='^([0-9]+)/(release-bundle-[0-9]+)$'
image_repo=ghcr.io/alvarorg14/local-pvc-exporter
chart_repo=ghcr.io/alvarorg14/charts/local-pvc-exporter

release_error() {
  printf '::error::%s\n' "$*" >&2
  exit 1
}

validate_version() {
  local version=$1 component
  local -a identifiers
  # The Helm chart uses the version as a Kubernetes label value.
  [[ ${#version} -le 63 && "$version" =~ $version_pattern ]] ||
    release_error "Expected an unprefixed semantic version of up to 63 characters without build metadata: $version"
  if [[ "$version" == *-* ]]; then
    IFS=. read -r -a identifiers <<< "${version#*-}"
    for component in "${identifiers[@]}"; do
      [[ ! "$component" =~ ^0[0-9]+$ ]] ||
        release_error "Numeric prerelease identifiers cannot have leading zeros: $version"
    done
  fi
}

list_releases() {
  gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" | jq -s 'add // []'
}

latest_stable() {
  jq -r --arg pattern "$stable_pattern" '
    .[] | select(.draft == false and .prerelease == false) |
    .tag_name | select(test($pattern))
  ' | LC_ALL=C sort -V | tail -n 1
}

release_for_tag() {
  jq -c --arg tag "$1" '
    map(select(.tag_name == $tag)) |
    if length > 1 then error("More than one GitHub release uses " + $tag)
    else .[0] // empty end
  '
}

rolling_draft() {
  jq -c --arg marker "$preview_marker" '
    map(select(.draft and (.prerelease | not) and ((.body // "") | endswith($marker)))) |
    if length > 1 then error("More than one rolling stable draft exists")
    else .[0] // empty end
  '
}

is_managed_draft() {
  jq -e --arg marker "$release_marker" '.draft and ((.body // "") | endswith($marker))' >/dev/null
}

tag_commit() {
  git rev-parse --verify "refs/tags/$1^{commit}"
}

# Only the tag is needed for recovery. GitHub may hide drafts from read-only tokens.
reservation() {
  local data
  data=$(git for-each-ref --format='%(objecttype)%09%(contents:subject)%09%(contents:body)' "refs/tags/$1")
  [[ "$data" == "tag"$'\t'"$reservation_subject"$'\t'* ]] || return 1
  data=${data##*$'\t'}
  [[ "$data" =~ $reservation_pattern ]] || release_error "Invalid recovery bundle reference on tag $1."
  printf '%s\n' "$data"
}

can_use_unstaged_draft() {
  jq -e --argjson pre "$1" '
    .draft and .prerelease == $pre and
    (.target_commitish == "main" or .target_commitish == "refs/heads/main") and
    (.assets | length == 0)
  ' >/dev/null
}

verify_bundle_identity() {
  jq -e --arg tag "$1" --arg commit "$2" --argjson pre "$3" '
    .tag == $tag and .commit == $commit and .prerelease == $pre
  ' "$4/release.json" >/dev/null || release_error "Release bundle does not match the selected release."
}
