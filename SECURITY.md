# Security Policy

## Supported Versions

We release patches for security vulnerabilities. Which versions are eligible for receiving such patches depends on the CVSS v3.0 Rating:

| Version | Supported          |
| ------- | ------------------ |
| 0.x.x   | :white_check_mark: |
| < 0.1   | :x:                |

The latest release is always recommended. Older 0.x releases may not receive backports unless the vulnerability is critical.

## Reporting a Vulnerability

We take the security of local-pvc-exporter seriously. If you believe you have found a security vulnerability, please report it to us as described below.

### Please do NOT:

- Open a public GitHub issue
- Discuss the vulnerability in public forums
- Share the vulnerability with others until it has been resolved

### Please DO:

1. **Open a [private security advisory](https://github.com/alvarorg14/local-pvc-exporter/security/advisories/new)** with:
   - Description of the vulnerability
   - Steps to reproduce
   - Potential impact
   - Suggested fix (if you have one)

2. **Include the following information**:
   - Affected component(s)
   - Attack vector
   - Privileges required
   - User interaction required
   - CVSS score (if you can calculate it)

3. **Allow us 90 days** to address the vulnerability before public disclosure

### What to Expect

- **Acknowledgment**: We will acknowledge receipt of your report within 48 hours
- **Initial Assessment**: We will provide an initial assessment within 7 days
- **Updates**: We will provide regular updates on the status of the vulnerability
- **Resolution**: We will work to resolve the issue as quickly as possible
- **Credit**: With your permission, we will credit you in our security advisories

### Security Best Practices

When deploying local-pvc-exporter:

1. **RBAC**: Use least-privilege RBAC policies; the chart grants read-only access to PVs, PVCs, nodes, and storage classes
2. **Network Policies**: Restrict network access to the metrics endpoint where possible
3. **Secrets**: Never commit secrets to version control
4. **Updates**: Keep local-pvc-exporter updated to the latest release
5. **Monitoring**: Monitor for suspicious activity and unexpected scrape errors
6. **Audit Logs**: Enable Kubernetes audit logging on clusters running the exporter

### Known Security Considerations

- **Host filesystem access**: The exporter mounts the host root read-only and walks PVC data directories to measure usage. It requires access to paths where volumes are stored on the node.
- **Container privileges**: Default Helm values run the container as root with only `CAP_DAC_READ_SEARCH` added to traverse directories with restrictive permissions (e.g. database data dirs). All other capabilities are dropped; `allowPrivilegeEscalation` is false and `readOnlyRootFilesystem` is true.
- **Kubernetes API access**: The exporter requires read-only access (`get`, `list`, `watch`) to persistent volumes, persistent volume claims, nodes, and storage classes.
- **Distroless image**: Production images are built with GoReleaser into a distroless base with no shell or package manager.
- **Metrics endpoint**: The `/metrics` HTTP endpoint exposes PVC usage data. Restrict access via network policies or ServiceMonitor configuration in production.

## CI and release security

- `govulncheck` scans Go source with the Go toolchain from `go.mod` on pull requests and pushes to `main`, every Monday at 06:00 UTC, and on demand. A reachable vulnerability or scanner error fails the job. Download the `go-vulnerability-report` artifact for the scan output.
- Trivy scans the Linux AMD64 and ARM64 GoReleaser snapshot images, including their Debian packages and the dependencies embedded in the Go binaries. Any fixable HIGH or CRITICAL finding fails the job. A scanner error, missing image, or report missing either package type also fails the job. Download `container-vulnerability-reports` for the full JSON and the separate `-unfixed.json` reports for each platform.
- Triaging a failed security check starts with the job log and its report. Apply the relevant Go, module, or base image update and rerun the checks. For scanner or registry errors, resolve the operational failure and rerun the job before merging.
- For vulnerabilities without a fix, assess the impact, track remediation privately when appropriate, and watch upstream for an update. A maintainer considering an exception must document the affected artifact and platform, evidence, mitigation, owner, expiration date, and review schedule. The current workflow has no vulnerability exceptions. Review open exceptions at least monthly and retire them when a fix becomes available.

Workflows declare read-only permissions by default. Pull requests run without persisted checkout credentials or publication permissions. Scheduled and manual release runs repeat the CI and vulnerability checks for the exact `main` commit. Release Drafter resolves versions and notes with a read-only token. The draft update and live publication jobs use `GITHUB_TOKEN` with repository write access for updating, staging, and finalizing the release or package write access for the GHCR image and chart. Every dry-run job uses read-only permissions.

External Actions use verified upstream commit SHAs with version comments. Docker base images and the Dockerfile frontend use tags with immutable digests. CI tools use explicit versions and verify downloaded archives against upstream SHA-256 checksums or release asset digests. Go verifies the pinned `govulncheck` module through its checksum database.

Enable the dependency graph and Dependabot alerts in **Settings → Advanced Security** and ensure the installed Renovate App can read those alerts. Renovate prioritizes fixes with a known patched version and requests the lowest available fix. Alert PRs can skip ordinary scheduling and release-age delays, while compatible fixes still go through the required checks and approval. The **Renovate Policy** workflow evaluates PR scope from the protected base and reports its decision on the head SHA. See [the merge policy](CONTRIBUTING.md#trusted-checks-and-rollout).

### Software bills of materials

Syft generates SPDX JSON from the Linux AMD64 and ARM64 binaries and the corresponding production container images. CI publishes all four in `snapshot-sboms`. Published releases include two `*_linux_<arch>.spdx.json` binary SBOMs covered by `checksums.txt` and two `*_image_linux_<arch>.spdx.json` image SBOMs covered by `image-sbom-checksums.txt`. Image documents identify the built image by digest. Release image documents use each platform's published GHCR manifest digest.

The [repository settings](CONTRIBUTING.md#required-checks-on-main) define which checks block a merge and how to roll out changes to them.

### Deferred controls

- **CodeQL** would add static security analysis of first-party Go code. Revisit it when maintainers can triage findings alongside the existing checks.
- **OpenSSF Scorecard** would add periodic repository and dependency posture checks. Revisit it once the branch rules and pinned dependency updates are in regular use.
- **Cosign signing and GitHub artifact attestations** would let consumers verify publisher identity and build provenance. Revisit both together to define the signing and verification model before adding OIDC permissions and overlapping proofs.

### Security Updates

Security fixes normally receive a patch version. Use the `bug` policy label for a code fix or `dependencies` for a runtime dependency update. After the fix merges to `main`, a maintainer can dispatch a live run of **Automated Release** to expedite publication through the usual gates. Coordinate announcement and disclosure through the advisory and finalized GitHub Release. See [the manual release procedure](CONTRIBUTING.md#manual-releases-and-dry-runs).

If the fix needs application changes, a breaking dependency update, or coordinated Kubernetes updates, prepare and review the fix as a maintainer PR. Use private advisory collaboration when disclosure is pending. Re-run the Go and image scans after resolving the affected dependency or runtime image.

### Responsible Disclosure Timeline

- **Day 0**: Vulnerability reported
- **Day 1-2**: Acknowledgment and initial assessment
- **Day 3-7**: Detailed analysis and fix development
- **Day 8-30**: Testing and validation
- **Day 31-60**: Release preparation
- **Day 61-90**: Public disclosure (if not fixed earlier)

### Contact

For security-related issues, please open a [private security advisory](https://github.com/alvarorg14/local-pvc-exporter/security/advisories/new).

Thank you for helping keep local-pvc-exporter and its users safe!
