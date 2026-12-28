#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=.github/scripts/release-common.sh
source "$(dirname "$0")/release-common.sh"

channel=$1
tag=$2
commit=$3
bundle=$4
metadata="$bundle/release.json"
chart="$bundle/local-pvc-exporter-$tag.tgz"
image_ref="$image_repo:$tag"
chart_ref="$chart_repo:$tag"
layout="ocidir://$bundle/image"

validate_version "$channel" "$tag" "$commit"
verify_bundle_identity "$channel" "$tag" "$commit" "$bundle"

expected_image=$(jq -er '.image' "$metadata")
expected_chart=$(jq -er '.chart' "$metadata")
[[ "$expected_image" =~ $digest_pattern && "$expected_chart" == "$(file_digest "$chart")" ]] ||
  release_error "The bundle has an invalid image digest or chart archive."
platforms=$(image_platforms "$layout@$expected_image" "$tag" "$commit")
if [[ "$channel" == development ]]; then
  jq -e --argjson platforms "$platforms" '.platforms == $platforms' "$metadata" >/dev/null ||
    release_error "The development bundle does not match its platform image digests."
  for checksums in checksums.txt image-sbom-checksums.txt; do
    digest=$(file_digest "$bundle/assets/$checksums")
    jq -e --arg file "$checksums" --arg digest "$digest" '.checksums[$file] == $digest' "$metadata" >/dev/null ||
      release_error "The development bundle does not match $checksums."
    (cd "$bundle/assets" && sha256sum --check --strict "$checksums")
  done
fi

verify_registry_image() {
  local digest=$1 index arch platform_digest
  index=$(image_platforms "$image_repo@$digest" "$tag" "$commit")
  [[ "$digest" == "$expected_image" && "$index" == "$platforms" ]] ||
    release_error "Registry image $image_ref has a different digest. Recover the original validated bundle."
  for arch in amd64 arm64; do
    platform_digest=$(jq -er --arg arch "$arch" '.[$arch]' <<< "$platforms")
    verify_platform_image "$image_repo@$platform_digest" "$arch" "$tag" "$commit"
  done
}

verify_registry_chart() {
  local digest=$1 config archive_sha
  config=$(regctl manifest get "$chart_repo@$digest" --format raw-body |
    jq -er --arg layer "$expected_chart" --arg digest "$digest_pattern" '
      select(.config.mediaType == "application/vnd.cncf.helm.config.v1+json" and
        (.layers | length) == 1 and
        .layers[0].mediaType == "application/vnd.cncf.helm.chart.content.v1.tar+gzip" and
        .layers[0].digest == $layer) |
      .config.digest | select(test($digest))
    ') || release_error "Registry chart $chart_ref has a different digest or manifest. Recover the original validated bundle."
  regctl blob get "$chart_repo" "$config" |
    jq -e --arg tag "$tag" '.name == "local-pvc-exporter" and .version == $tag and .appVersion == $tag' >/dev/null ||
    release_error "Registry chart $chart_ref has unexpected version metadata."
  archive_sha=$(regctl blob get "$chart_repo" "$expected_chart" | sha256sum)
  [[ "sha256:${archive_sha%% *}" == "$expected_chart" ]] ||
    release_error "Registry chart $chart_ref does not match the validated archive."
}

# Check both versioned references before writing either one. The channel's
# workflow serializes publishers. Existing matching artifacts are reused.
image_digest=$(registry_digest "$image_ref")
chart_digest=$(registry_digest "$chart_ref")
if [[ -n "$image_digest" ]]; then
  verify_registry_image "$image_digest"
fi
if [[ -n "$chart_digest" ]]; then
  verify_registry_chart "$chart_digest"
fi

if [[ -z "$image_digest" ]]; then
  regctl image copy "$layout@$expected_image" "$image_ref"
  image_digest=$(registry_digest "$image_ref")
  [[ -n "$image_digest" ]] || release_error "Unable to resolve the published image $image_ref."
  verify_registry_image "$image_digest"
fi
if [[ -z "$chart_digest" ]]; then
  chart_push=$(helm push "$chart" "oci://${chart_repo%/*}" 2>&1) ||
    release_error "Helm push failed for $chart_ref: $chart_push"
  printf '%s\n' "$chart_push"
  pushed_digest=$(sed -n 's/^Digest: //p' <<< "$chart_push")
  chart_digest=$(registry_digest "$chart_ref")
  [[ -n "$chart_digest" && "$chart_digest" == "$pushed_digest" ]] ||
    release_error "Published chart $chart_ref does not match the digest reported by Helm."
  verify_registry_chart "$chart_digest"
fi

{
  printf 'Verified %s at %s.\n\n' "$image_ref" "$image_digest"
  jq -r 'to_entries[] | "- Image for linux/\(.key) at \(.value)"' <<< "$platforms"
  printf '\nVerified oci://%s at %s (archive %s).\n' "$chart_ref" "$chart_digest" "$expected_chart"
} | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
