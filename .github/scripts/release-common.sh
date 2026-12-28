#!/usr/bin/env bash
# shellcheck disable=SC2034

# These formats also work as OCI tags and as Helm chart versions.
stable_pattern='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
development_pattern='^0\.0\.0-dev\.g[0-9a-f]{12}$'
commit_pattern='^[0-9a-f]{40}$'
digest_pattern='^sha256:[0-9a-f]{64}$'
release_marker='<!-- local-pvc-exporter automated release -->'
reservation_subject='local-pvc-exporter automated release'
reservation_pattern='^([0-9]+)/(release-bundle-[0-9]+)$'
image_repo=ghcr.io/alvarorg14/local-pvc-exporter
chart_repo=ghcr.io/alvarorg14/charts/local-pvc-exporter

release_error() {
  printf '::error::%s\n' "$*" >&2
  exit 1
}

development_version() {
  local commit=$1
  [[ "$commit" =~ $commit_pattern ]] || release_error "Expected a full lowercase Git SHA."
  printf '0.0.0-dev.g%s\n' "${commit:0:12}"
}

validate_version() {
  local channel=$1 version=$2 commit=$3 expected
  # The version is also used as a Kubernetes label value.
  [[ ${#version} -le 63 ]] || release_error "Version exceeds the Kubernetes label length limit."
  [[ "$commit" =~ $commit_pattern ]] || release_error "Expected a full lowercase Git SHA."
  case "$channel" in
    stable)
      [[ "$version" =~ $stable_pattern && "$version" != 0.0.0 ]] ||
        release_error "Expected an unprefixed stable X.Y.Z version outside the 0.0.0 namespace."
      ;;
    development)
      expected=$(development_version "$commit")
      [[ "$version" =~ $development_pattern && "$version" == "$expected" ]] ||
        release_error "Expected development version $expected for commit $commit."
      ;;
    *) release_error "Unknown release channel: $channel" ;;
  esac
}

list_releases() {
  gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" | jq -s 'add // []'
}

latest_stable() {
  jq -r --arg pattern "$stable_pattern" '
    .[] | select(.draft == false and .prerelease == false) |
    .tag_name | select(test($pattern) and . != "0.0.0")
  ' | LC_ALL=C sort -V | tail -n 1
}

release_for_tag() {
  jq -c --arg tag "$1" '
    map(select(.tag_name == $tag)) |
    if length > 1 then error("More than one GitHub release uses " + $tag)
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
  [[ "$data" == "tag"$'\t'"$reservation_subject"$'\t'* ]] || return 0
  data=${data##*$'\t'}
  [[ "$data" =~ $reservation_pattern ]] || release_error "Invalid recovery bundle reference on tag $1."
  printf '%s\n' "$data"
}

verify_bundle_identity() {
  # The annotated tags of older stable runs can still reference the old schema.
  jq -e --arg channel "$1" --arg tag "$2" --arg commit "$3" '
    .tag == $tag and .commit == $commit and
    (.channel == $channel or ($channel == "stable" and .channel == null and .prerelease == false))
  ' "$4/release.json" >/dev/null || release_error "Release bundle does not match the selected release."
}

file_digest() {
  local checksum
  checksum=$(sha256sum -- "$1") || return
  printf 'sha256:%s\n' "${checksum%% *}"
}

registry_digest() {
  local result
  if result=$(regctl image digest "$1" --require-digest 2>&1); then
    [[ "$result" =~ $digest_pattern ]] || release_error "Unexpected registry digest for $1: $result"
    printf '%s\n' "$result"
  elif [[ "$result" == *'[http 404]'* && "$result" != *'[http 401]'* && "$result" != *'[http 403]'* ]]; then
    return 0
  else
    release_error "Registry lookup failed for $1: $result"
  fi
}

image_platforms() {
  local ref=$1 tag=$2 commit=$3
  regctl manifest get "$ref" --format raw-body |
    jq -ce --arg tag "$tag" --arg commit "$commit" --arg digest "$digest_pattern" '
      select(.mediaType == "application/vnd.oci.image.index.v1+json" and
        .annotations["org.opencontainers.image.version"] == $tag and
        .annotations["org.opencontainers.image.revision"] == $commit) |
      select(([.manifests[].platform | "\(.os)/\(.architecture)"] | sort) == ["linux/amd64", "linux/arm64"]) |
      select(all(.manifests[]; .digest | test($digest))) |
      [.manifests[] | {key: .platform.architecture, value: .digest}] | from_entries
    ' || release_error "Expected an OCI image index for $tag at $commit with Linux AMD64 and ARM64."
}

verify_platform_image() {
  local ref=$1 arch=$2 tag=$3 commit=$4
  regctl image config "$ref" --platform "linux/$arch" --format '{{json .}}' |
    jq -e --arg arch "$arch" --arg tag "$tag" --arg commit "$commit" '
      .os == "linux" and .architecture == $arch and
      .config.Labels["org.opencontainers.image.version"] == $tag and
      .config.Labels["org.opencontainers.image.revision"] == $commit
    ' >/dev/null || release_error "Image for linux/$arch does not match $tag at $commit."
}
