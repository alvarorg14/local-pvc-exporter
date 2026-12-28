#!/usr/bin/env bash
set -euo pipefail

output_dir=$1
archive_dir=$2
image=ghcr.io/alvarorg14/local-pvc-exporter
version=$(jq -er '.version | select(length > 0)' dist/metadata.json)
mkdir -p "$output_dir" "$archive_dir"

for arch in amd64 arm64; do
  ref="$image:$version-$arch"
  digest=$(jq -er --arg ref "$ref" '
    [.[] | select(.name == $ref) | .extra.Digest] |
    select(length == 1) | .[0] | select(test("^sha256:[a-f0-9]{64}$"))
  ' dist/artifacts.json)
  platform=$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$ref")
  if [[ "$platform" != "linux/$arch" ]]; then
    printf 'Expected linux/%s for %s but got %s\n' "$arch" "$ref" "$platform" >&2
    exit 1
  fi
  docker image save --output "$archive_dir/$arch.tar" "$ref"

  syft scan "docker:$ref" --platform "linux/$arch" \
    --source-name "$ref@$digest" --source-version "$version" \
    --output "spdx-json=$output_dir/local-pvc-exporter_${version}_image_linux_$arch.spdx.json"
done

(
  cd "$output_dir"
  sha256sum -- ./*.spdx.json > image-sbom-checksums.txt
)
