#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=.github/scripts/release-common.sh
source "$(dirname "$0")/release-common.sh"

tag=$1
commit=$2
prerelease=$3
build_dir=$4
image_dir=$5
notes=$6
bundle=$7
layout="ocidir://$bundle/image"
assets="$bundle/assets"
chart="$bundle/local-pvc-exporter-$tag.tgz"

validate_version "$tag"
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
  regctl image config "$layout:$arch" --platform "linux/$arch" --format '{{json .}}' |
    jq -e --arg arch "$arch" --arg tag "$tag" --arg commit "$commit" '
      .os == "linux" and .architecture == $arch and
      .config.Labels["org.opencontainers.image.version"] == $tag and
      .config.Labels["org.opencontainers.image.revision"] == $commit
    ' >/dev/null || release_error "Image for linux/$arch does not match $tag at $commit."
  digest=$(regctl image digest "$layout:$arch" --platform "linux/$arch")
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

regctl index create "$layout:$tag" "${digests[@]}" \
  --annotation "org.opencontainers.image.version=$tag" \
  --annotation "org.opencontainers.image.revision=$commit" \
  --annotation "org.opencontainers.image.source=https://github.com/$GITHUB_REPOSITORY"
index_digest=$(regctl image digest "$layout:$tag" --require-list)
regctl manifest get "$layout@$index_digest" --format raw-body |
  jq -e '
    [.manifests[].platform | "\(.os)/\(.architecture)"] | sort | . == ["linux/amd64", "linux/arm64"]
  ' >/dev/null || release_error "Expected an image index for Linux AMD64 and ARM64."

helm package charts/local-pvc-exporter --version "$tag" --app-version "$tag" --destination "$bundle"
helm lint "$chart"
helm show chart "$chart" | grep -Fx "version: $tag"
helm show chart "$chart" | grep -Fx "appVersion: $tag"
helm template release "$chart" > "$bundle/chart-rendered.yaml"
grep -Fq "image: \"$image_repo:$tag\"" "$bundle/chart-rendered.yaml"

cp "$notes" "$bundle/release-notes.md"
jq -n --arg tag "$tag" --arg commit "$commit" --argjson pre "$prerelease" --arg image "$index_digest" \
  --arg chart "sha256:$(sha256sum "$chart" | cut -d ' ' -f 1)" \
  '{tag: $tag, commit: $commit, prerelease: $pre, image: $image, chart: $chart}' > "$bundle/release.json"

{
  printf '## Release %s\n\nCommit %s\n\n' "$tag" "$commit"
  printf -- "- Image: \`%s:%s\` (\`%s\`)\n" "$image_repo" "$tag" "$index_digest"
  if [[ "$prerelease" == false ]]; then
    printf -- "- Stable tags: \`%s\`, \`latest\`\n" "${tag%.*}"
  fi
  printf -- "- Chart: \`oci://%s\` version \`%s\`\n\n" "$chart_repo" "$tag"
  cat "$notes"
} | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
