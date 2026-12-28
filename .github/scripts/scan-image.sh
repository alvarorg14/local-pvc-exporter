#!/usr/bin/env bash
set -euo pipefail

image_archive=$1
report_dir=$2
arch=$(basename "$image_archive" .tar)
mkdir -p "$report_dir"
report="$report_dir/trivy-$arch.json"

trivy image --config /dev/null --ignorefile /dev/null --input "$image_archive" \
  --scanners vuln --pkg-types os,library --format json --output "$report"

# Keep the original report and publish a separate view of unfixed findings.
jq -e --arg arch "$arch" '
  if .SchemaVersion != 2 or .Metadata.ImageConfig.os != "linux" or .Metadata.ImageConfig.architecture != $arch
    or (any(.Results[]?; .Class == "os-pkgs") | not)
    or (any(.Results[]?; .Type == "gobinary") | not)
  then error("Expected a Linux/" + $arch + " report covering OS and Go binary packages")
  else . end |
  .Results |= map(.Vulnerabilities |= ((. // []) | map(select((.FixedVersion // "") == "")))
    | select(.Vulnerabilities | length > 0))
' "$report" > "$report_dir/trivy-$arch-unfixed.json"

# The report is complete before evaluating the merge gate.
jq -e '
  [.Results[].Vulnerabilities[]? |
    select((.FixedVersion // "") != "" and (.Severity == "HIGH" or .Severity == "CRITICAL"))] |
  if length == 0 then true else
    map("\(.Severity) \(.VulnerabilityID) \(.PkgName) \(.InstalledVersion) → \(.FixedVersion)") |
    join("\n") + "\n" | halt_error(1)
  end
' "$report"
