#!/usr/bin/env bash
set -euo pipefail

scripts=$(dirname "$0")
# shellcheck source=.github/scripts/release-common.sh
source "$scripts/release-common.sh"

report_dir=$1
mkdir -p "$report_dir"
# Start with a fresh cache so the first scan must load a current vulnerability DB.
TRIVY_CACHE_DIR=$(mktemp -d)
export TRIVY_CACHE_DIR
started_at=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
version=''
release_url=''
revision=''
index_digest=''
digests='{}'
results='{"amd64":{"status":"UNKNOWN"},"arm64":{"status":"UNKNOWN"}}'

write_summary() {
  printf '## Published Image Vulnerability Scan\n\n'
  if [[ -n "$release_url" ]]; then
    printf 'Stable release [%s](%s)\n\n' "$version" "$release_url"
    printf 'Image %s\n\n' "\`$image_repo:$version\`"
  else
    printf 'Stable release resolution failed. See the scan log.\n\n'
  fi
  printf 'Image index %s\n\n' "\`${index_digest:-unknown}\`"
  printf '| Platform | Result | Fixable CRITICAL | Fixable HIGH | Unfixed HIGH/CRITICAL |\n'
  printf '| --- | --- | ---: | ---: | ---: |\n'
  jq -r 'to_entries[] | .value as $r |
    "| linux/\(.key) | \($r.status) | \($r.fixable_critical // "unknown") | \($r.fixable_high // "unknown") | \($r.unfixed_high_critical // "unknown") |"
  ' <<< "$results"
  jq -r '
    if any(.[]; .status == "UNKNOWN") then
      "\nAggregate counts unavailable because at least one scan is incomplete."
    else
      "\nFixable CRITICAL: \([.[].fixable_critical] | add). Fixable HIGH: \([.[].fixable_high] | add). Unfixed HIGH/CRITICAL: \([.[].unfixed_high_critical] | add)."
    end
  ' <<< "$results"

  local arch
  for arch in amd64 arm64; do
    if [[ $(jq -r --arg arch "$arch" '.[$arch].status' <<< "$results") == FAIL ]]; then
      printf '\n### linux/%s policy violations\n\n' "$arch"
      printf 'Showing up to 20 findings. See the full report for every finding.\n\n'
      printf '| Severity | Vulnerability | Package | Installed | Fixed |\n'
      printf '| --- | --- | --- | --- | --- |\n'
      jq -r -L "$scripts" '
        include "image-vulnerabilities";
        fixable_gate_findings[:20][] |
        [.Severity, .VulnerabilityID, .PkgName, .InstalledVersion, .FixedVersion] |
        map(@html | gsub("[\r\n]"; " ") | gsub("\\|"; "&#124;")) | "| " + join(" | ") + " |"
      ' "$report_dir/trivy-$arch.json"
    fi
  done
  printf '\nReports and scan diagnostics are available in the workflow artifacts.\n'
}

finish() {
  local trivy_info
  trivy_info=$(trivy --version --format json) || trivy_info='{}'
  rm -rf -- "$TRIVY_CACHE_DIR"
  jq -n --arg timestamp "$started_at" --arg run_id "${GITHUB_RUN_ID:-}" \
    --arg version "$version" --arg url "$release_url" --arg revision "$revision" \
    --arg repository "$image_repo" --arg index "$index_digest" \
    --argjson digests "$digests" --argjson results "$results" --argjson trivy "$trivy_info" '
      {timestamp: $timestamp, run_id: $run_id, release_version: $version, release_url: $url,
       revision: $revision, image_repository: $repository, image_index_digest: $index,
       trivy_version: $trivy.Version, vulnerability_db: $trivy.VulnerabilityDB,
       platforms: ($results | with_entries(.value.digest = $digests[.key]))}
    ' > "$report_dir/metadata.json"
  write_summary > "$report_dir/summary.md"
  if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
    cat "$report_dir/summary.md" >> "$GITHUB_STEP_SUMMARY"
  fi
}
trap finish EXIT

releases=$(list_releases) || release_error "Could not list GitHub releases for $GITHUB_REPOSITORY."
version=$(latest_stable <<< "$releases") || release_error "Could not read stable release versions."
[[ -n "$version" ]] || release_error "No published unprefixed stable X.Y.Z release found."
release=$(release_for_tag "$version" <<< "$releases") || release_error "Could not read GitHub release $version."
release_url=$(jq -er --arg url "https://github.com/$GITHUB_REPOSITORY/releases/tag/$version" '
  select(.draft == false and .prerelease == false and (.published_at | type == "string" and length > 0)) |
  .html_url | select(. == $url)
' <<< "$release") || release_error "GitHub release $version is missing its publication date or canonical release URL."
revision=$(gh api "repos/$GITHUB_REPOSITORY/commits/$version" --jq .sha) ||
  release_error "Could not resolve the commit for stable tag $version."
validate_version stable "$version" "$revision"
printf 'Scanning published release %s at %s (%s).\n' "$version" "$revision" "$release_url"
if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  printf 'version=%s\n' "$version" >> "$GITHUB_OUTPUT"
fi

image="$image_repo:$version"
index_digest=$(registry_digest "$image") || release_error "Could not resolve the published image $image."
[[ -n "$index_digest" ]] || release_error "Published image $image was not found in GHCR."
index="$TRIVY_CACHE_DIR/index.json"
regctl manifest get "$image_repo@$index_digest" --format raw-body > "$index" ||
  release_error "Could not fetch the image index for $image@$index_digest."
[[ $(file_digest "$index") == "$index_digest" ]] ||
  release_error "The image index returned for $image does not match $index_digest."

platform_digests=$(jq -ce --arg version "$version" --arg revision "$revision" --arg digest "$digest_pattern" '
  def runtime_manifest:
    (.mediaType == "application/vnd.oci.image.manifest.v1+json" or
     .mediaType == "application/vnd.docker.distribution.manifest.v2+json") and
    .artifactType == null and .annotations["vnd.docker.reference.type"] != "attestation-manifest";
  select(.schemaVersion == 2 and
    (.mediaType == "application/vnd.oci.image.index.v1+json" or
     .mediaType == "application/vnd.docker.distribution.manifest.list.v2+json") and
    (.annotations["org.opencontainers.image.version"] // $version) == $version and
    (.annotations["org.opencontainers.image.revision"] // $revision) == $revision) |
  [.manifests[] | select(runtime_manifest and .platform.os == "linux" and
    (.platform.architecture == "amd64" or .platform.architecture == "arm64"))] |
  select((map(.platform.architecture) | sort) == ["amd64","arm64"]) |
  select(all(.[]; .digest | type == "string" and test($digest))) |
  select(.[0].digest != .[1].digest) |
  map({key: .platform.architecture, value: .digest}) | from_entries
' "$index") || release_error "Expected one Linux AMD64 and one Linux ARM64 manifest with distinct SHA-256 digests in the index for $image."
digests=$platform_digests
printf 'Resolved %s to %s with platforms %s.\n' "$image" "$index_digest" "$digests"

for arch in amd64 arm64; do
  digest=$(jq -er --arg arch "$arch" '.[$arch]' <<< "$digests")
  reference="$image_repo@$digest"
  status=UNKNOWN
  counts='{}'
  printf 'Scanning linux/%s at %s.\n' "$arch" "$reference"
  if (verify_platform_image "$reference" "$arch" "$version" "$revision"); then
    if bash "$scripts/scan-image.sh" "$reference" "$report_dir" "$arch" "$version" "$revision"; then
      status=PASS
    elif [[ $? == 2 ]]; then
      status=FAIL
    fi
    if [[ "$status" != UNKNOWN ]]; then
      counts=$(jq -ce -L "$scripts" 'include "image-vulnerabilities"; vulnerability_counts' "$report_dir/trivy-$arch.json")
    fi
  fi
  results=$(jq -c --arg arch "$arch" --arg status "$status" --argjson counts "$counts" '
    .[$arch] = ($counts + {status: $status})
  ' <<< "$results")
done

jq -e 'all(.[]; .status == "PASS")' <<< "$results" >/dev/null
