#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=.github/scripts/release-common.sh
source "$(dirname "$0")/release-common.sh"

channel=$1
tag=$2
commit=$3
build_dir=$4
image_dir=$5
bundle=$6
notes=${7:-}
layout="ocidir://$bundle/image"
assets="$bundle/assets"
chart="$bundle/local-pvc-exporter-$tag.tgz"

validate_version "$channel" "$tag" "$commit"
[[ "$(git rev-parse HEAD)" == "$commit" ]] || release_error "Unexpected release checkout."
jq -e --arg version "$tag" --arg commit "$commit" '
  .version == $version and .commit == $commit
' "$build_dir/metadata.json" >/dev/null || release_error "GoReleaser build metadata does not match the candidate."

mkdir -p "$assets"
digests=()
for arch in amd64 arm64; do
  cp "$build_dir/local-pvc-exporter_${tag}_linux_$arch.tar.gz" "$assets/"
  cp "$build_dir/local-pvc-exporter_${tag}_linux_$arch.spdx.json" "$assets/"
  regctl image import "$layout:$arch" "$image_dir/$arch.tar"
  verify_platform_image "$layout:$arch" "$arch" "$tag" "$commit"
  digest=$(regctl image digest "$layout:$arch" --platform "linux/$arch")
  # Trivy reads the Docker archive entry. The OCI platform manifest must
  # reference that same image config, which includes the root filesystem hashes.
  scan_config=$(tar -xOf "$image_dir/$arch.tar" manifest.json | jq -er 'select(length == 1) | .[0].Config')
  scan_config_sha=$(tar -xOf "$image_dir/$arch.tar" -- "$scan_config" | sha256sum)
  oci_config=$(regctl manifest get "$layout@$digest" --format raw-body | jq -er '.config.digest')
  [[ "$oci_config" == "sha256:${scan_config_sha%% *}" ]] ||
    release_error "OCI image for linux/$arch differs from the scanned Docker archive."
  digests+=(--digest "$digest")
  SYFT_CHECK_FOR_APP_UPDATE=false syft scan "docker-archive:$image_dir/$arch.tar" --platform "linux/$arch" \
    --source-name "$image_repo:$tag@$digest" --source-version "$tag" \
    --output "spdx-json=$assets/local-pvc-exporter_${tag}_image_linux_$arch.spdx.json"
done
cp "$build_dir/checksums.txt" "$assets/"
(
  cd "$assets"
  sha256sum --check --strict checksums.txt
  sha256sum -- ./*_image_linux_*.spdx.json > image-sbom-checksums.txt
)

created=$(git show --no-patch --format=%cI "$commit")
regctl index create "$layout:$tag" "${digests[@]}" \
  --annotation "org.opencontainers.image.version=$tag" \
  --annotation "org.opencontainers.image.revision=$commit" \
  --annotation "org.opencontainers.image.created=$created" \
  --annotation "org.opencontainers.image.url=https://github.com/$GITHUB_REPOSITORY" \
  --annotation "org.opencontainers.image.source=https://github.com/$GITHUB_REPOSITORY"
index_digest=$(regctl image digest "$layout:$tag" --require-list)
platforms=$(image_platforms "$layout@$index_digest" "$tag" "$commit")

helm package charts/local-pvc-exporter --version "$tag" --app-version "$tag" --destination "$bundle"
helm lint "$chart"
helm show chart "$chart" | grep -Fx "version: $tag"
helm show chart "$chart" | grep -Fx "appVersion: $tag"
helm template release "$chart" > "$bundle/chart-rendered.yaml"
grep -Fq "image: \"$image_repo:$tag\"" "$bundle/chart-rendered.yaml"

if [[ "$channel" == stable ]]; then
  cp "$notes" "$bundle/release-notes.md"
fi

chart_digest=$(file_digest "$chart")
binary_checksums=$(file_digest "$assets/checksums.txt")
image_checksums=$(file_digest "$assets/image-sbom-checksums.txt")
run_url="$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID"
jq -n --arg channel "$channel" --arg tag "$tag" --arg commit "$commit" --arg image "$index_digest" \
  --arg chart "$chart_digest" --argjson platforms "$platforms" \
  --arg binary_checksums "$binary_checksums" --arg image_checksums "$image_checksums" \
  --arg run "$GITHUB_RUN_ID" --arg attempt "$GITHUB_RUN_ATTEMPT" --arg url "$run_url" '
    {channel: $channel, tag: $tag, commit: $commit, image: $image, platforms: $platforms, chart: $chart,
     checksums: {"checksums.txt": $binary_checksums, "image-sbom-checksums.txt": $image_checksums},
     workflow: {run_id: $run, run_attempt: $attempt, url: $url}}
  ' > "$bundle/release.json"

{
  printf '## %s release %s\n\nCommit %s\n\n' "$channel" "$tag" "$commit"
  printf -- '- Image %s:%s at %s\n' "$image_repo" "$tag" "$index_digest"
  jq -r 'to_entries[] | "- Image for linux/\(.key) at \(.value)"' <<< "$platforms"
  if [[ "$channel" == stable ]]; then
    printf -- '- Stable image aliases %s and latest\n' "${tag%.*}"
  fi
  printf -- '- Chart oci://%s version %s (%s archive)\n\n' "$chart_repo" "$tag" "$chart_digest"
  if [[ "$channel" == stable ]]; then
    cat "$notes"
  fi
} | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
