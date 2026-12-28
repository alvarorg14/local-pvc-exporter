#!/usr/bin/env bash
set -euo pipefail

mode=$1
output_dir=$2
image=ghcr.io/alvarorg14/local-pvc-exporter
version=$(jq -er '.version | select(length > 0)' dist/metadata.json)
mkdir -p "$output_dir"

image_digest() {
  jq -er --arg ref "$1" '
    [.[] | select(.name == $ref) | .extra.Digest] |
    select(length == 1) | .[0] | select(test("^sha256:[a-f0-9]{64}$"))
  ' dist/artifacts.json
}

case "$mode" in
  snapshot)
    mkdir -p "$3"
    ;;
  release)
    index_digest=$(image_digest "$image:$version")
    index=$(docker buildx imagetools inspect --raw "$image@$index_digest")
    ;;
  *)
    printf 'Unknown image SBOM mode: %s\n' "$mode" >&2
    exit 1
    ;;
esac

for arch in amd64 arm64; do
  case "$mode" in
    snapshot)
      ref="$image:$version-$arch"
      digest=$(image_digest "$ref")
      platform=$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$ref")
      if [[ "$platform" != "linux/$arch" ]]; then
        printf 'Expected linux/%s for %s but got %s\n' "$arch" "$ref" "$platform" >&2
        exit 1
      fi
      source="docker:$ref"
      docker image save --output "$3/$arch.tar" "$ref"
      ;;
    release)
      ref="$image:$version"
      digest=$(jq -er --arg arch "$arch" '
        [.manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch) | .digest] |
        select(length == 1) | .[0] | select(test("^sha256:[a-f0-9]{64}$"))
      ' <<< "$index")
      source="registry:$image@$digest"
      ;;
  esac

  syft scan "$source" --platform "linux/$arch" \
    --source-name "$ref@$digest" --source-version "$version" \
    --output "spdx-json=$output_dir/local-pvc-exporter_${version}_image_linux_$arch.spdx.json"
done

(
  cd "$output_dir"
  sha256sum -- ./*.spdx.json > image-sbom-checksums.txt
)
