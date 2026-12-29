#!/usr/bin/env bash
set -euo pipefail

image=$1
report_dir=$2
scripts=$(dirname "$0")
# Existing callers pass an archive named after the architecture. Published scans
# also pass the expected architecture, version, and release tag commit.
if [[ $# == 2 ]]; then
  arch=$(basename "$image" .tar)
  source_args=(--input "$image")
  reference=''
  version=''
  revision=''
else
  arch=$3
  version=$4
  revision=$5
  reference=$image
  source_args=(--image-src remote --platform "linux/$arch" "$reference")
fi

mkdir -p "$report_dir"
report="$report_dir/trivy-$arch.json"
unfixed="$report_dir/trivy-$arch-unfixed.json"
incomplete="$report_dir/trivy-$arch-incomplete.json"

rm -f -- "$report" "$unfixed" "$incomplete"

if ! trivy image --config /dev/null --ignorefile /dev/null --exit-code 0 --no-progress \
  --scanners vuln --pkg-types os,library --format json --output "$incomplete" "${source_args[@]}"; then
  printf '::error::Trivy execution failed for linux/%s (%s).\n' "$arch" "$image" >&2
  exit 1
fi

if ! jq -es --arg arch "$arch" --arg ref "$reference" --arg version "$version" --arg revision "$revision" '
  length == 1 and (.[0] | .SchemaVersion == 2 and
  .Metadata.ImageConfig.os == "linux" and .Metadata.ImageConfig.architecture == $arch and
  (.Results | type == "array") and
  any(.Results[]; .Class == "os-pkgs") and
  any(.Results[]; .Class == "lang-pkgs" and .Type == "gobinary") and
  all(.Results[];
    .Vulnerabilities == null or (
      (.Vulnerabilities | type == "array") and all(.Vulnerabilities[];
        (.Severity as $severity | ["UNKNOWN", "LOW", "MEDIUM", "HIGH", "CRITICAL"] | index($severity) != null) and
        (.VulnerabilityID | type == "string") and
        (.PkgName | type == "string") and (.InstalledVersion | type == "string") and
        (.FixedVersion == null or (.FixedVersion | type == "string"))))) and
  ($ref == "" or (
    .ArtifactName == $ref and (.Metadata.RepoDigests | type == "array" and index($ref) != null) and
    .Metadata.ImageConfig.config.Labels["org.opencontainers.image.version"] == $version and
    .Metadata.ImageConfig.config.Labels["org.opencontainers.image.revision"] == $revision)))
' "$incomplete" >/dev/null; then
  printf '::error::Expected a valid Linux/%s report for %s covering OS and Go binary packages.\n' "$arch" "$image" >&2
  exit 1
fi

jq -e -L "$scripts" 'include "image-vulnerabilities"; unfixed_report' "$incomplete" > "$unfixed"
mv -- "$incomplete" "$report"

# Keep both reports before evaluating the gate. Published callers distinguish a
# completed scan with policy violations (2) from a scanner or report error (1).
jq -e -L "$scripts" '
  include "image-vulnerabilities";
  fixable_gate_findings |
  if length == 0 then true else
    map([.Severity, .VulnerabilityID, .PkgName, .InstalledVersion, .FixedVersion] | @tsv) |
    join("\n") + "\n" | halt_error(10)
  end
' "$report" || {
  status=$?
  if [[ "$status" == 10 && -n "$reference" ]]; then
    exit 2
  fi
  exit 1
}
