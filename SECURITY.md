# Security Policy

## Supported versions

Security fixes target the latest stable release. Backports to older releases are considered case by case based on severity, impact, and maintenance capacity. Upgrade to the latest [stable release](https://github.com/alvarorg14/local-pvc-exporter/releases/latest) for current fixes.

## Reporting a vulnerability

Open a [private GitHub security advisory](https://github.com/alvarorg14/local-pvc-exporter/security/advisories/new). Include the affected versions, deployment configuration, impact, and enough detail to reproduce the issue. Include a proposed mitigation or fix when available. Keep discussion in the advisory until disclosure is coordinated.

This is an independently maintained project. Acknowledgment, investigation, and resolution depend on maintainer availability and severity. Use the private advisory to agree on a disclosure timeline and any interim mitigation. Reporter credit is given with permission.

## CI and release security

- `govulncheck` scans Go source with the Go toolchain from `go.mod` on pull requests, every Monday at 06:00 UTC, on demand, and when validating the exact commit for a development or stable build. A reachable vulnerability or scanner error fails the job. Download the `go-vulnerability-report` artifact for the scan output.
- Trivy scans both Linux AMD64 and ARM64 GoReleaser production images, including Debian packages and dependencies embedded in the Go binaries. Any fixable HIGH or CRITICAL finding fails the job. A scanner error, missing image, or report missing either package type also fails the job. Download `container-vulnerability-reports` for the full JSON and the separate `-unfixed.json` reports for each platform.
- The **Published Image Vulnerability Scan** runs every Monday at 07:00 UTC and on demand from protected `main`. It selects the latest published stable GitHub release, resolves its exact version tag to the immutable GHCR image index, and uses the Linux AMD64 and ARM64 manifest digests to rescan both published images against the current Trivy database. It applies the same fixable HIGH and CRITICAL gate and retains unfixed findings for review. Registry, scanner, and report errors fail the run. The job summary and `published-image-vulnerability-reports-<version>` artifact contain the platform results, full and unfixed JSON reports, and scan metadata. Incomplete scan results appear as unknown. Reports are retained for 30 days. [Workflow and remediation procedures](MAINTENANCE.md#published-image-vulnerability-scans)
- For a failed scan, inspect the job log and artifact, identify the affected Go module, toolchain, or runtime image, and rerun the gates after remediation. Resolve infrastructure and scanner failures before using their results.
- For findings without a fix, assess reachability or exposure, track mitigation privately when appropriate, and watch upstream for remediation. Trivy retains unfixed findings for review. Reachable Go findings still fail `govulncheck`. The current workflows define no vulnerability exceptions.

Renovate uses dependency alerts to prioritize the lowest available patched version. Advisory updates receive expedited scheduling. Compatibility, scope, review, and all required checks still apply. Use the [dependency policy and GitHub settings](MAINTENANCE.md#dependency-updates) for advisory access and manual review.

### Expedited releases

Use the `bug` policy label for a code fix or `dependencies` for a runtime dependency fix. If disclosure is pending, coordinate review through the private advisory. After the fix merges to `main`, validate the exact commit in a stable release dry run and dispatch the live workflow ahead of the scheduled release. Coordinate publication of the advisory and mitigation details with the verified stable release. [Stable release dispatch](MAINTENANCE.md#preview-and-dispatch)

### Supply chain controls

External Actions use upstream commit SHAs with readable version comments. The Dockerfile frontend and build and runtime images use digest pins. CI tools use pinned versions and verify upstream archive checksums or release asset digests. Go verifies the pinned `govulncheck` module through its checksum database.

Workflows use read-only defaults and disable persisted checkout credentials. The Renovate scope workflow uses the protected base and a status-write grant for the PR head result. Both release channels reuse the exact scanned platform images and verify the published digests. The development publisher has package write access. Stable release jobs grant repository or package write access for their individual publication steps.

Syft produces SPDX JSON for both Linux binaries and both container platforms. CI publishes `snapshot-sboms`. Published releases cover binary SBOMs in `checksums.txt` and image SBOMs in `image-sbom-checksums.txt`. Release image documents identify the matching published platform manifest digests. Publisher signing and provenance attestations are deferred.

## Deployment considerations

- The default chart mounts the node root read-only and runs as root with `CAP_DAC_READ_SEARCH` to traverse PVC paths with restrictive permissions. All other capabilities are dropped. The container has a read-only root filesystem and privilege escalation disabled. Limit the mounted host paths where your volume layout permits it, and treat read access to node files and volume data as sensitive.
- The chart grants `list` on PersistentVolumes and PersistentVolumeClaims and `get` on Nodes. The exporter derives the StorageClass label from PV and PVC data and requires no access to StorageClass resources. Use a dedicated ServiceAccount and preserve least privilege when overriding the default RBAC.
- Restrict network access to the metrics endpoint to intended scrapers. Samples expose PVC names, namespaces, node names, and storage usage. Use the latest supported release and review unexpected scrape errors or Kubernetes access in logs.
