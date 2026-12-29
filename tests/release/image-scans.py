#!/usr/bin/env python3
"""Exercise release resolution and the shared Trivy gate with local fixtures."""

import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPTS = Path(__file__).resolve().parents[2] / ".github" / "scripts"
REPO = "alvarorg14/local-pvc-exporter"
IMAGE = f"ghcr.io/{REPO}"
VERSION = "0.4.0"
RELEASE_URL = f"https://github.com/{REPO}/releases/tag/{VERSION}"
REVISION = "1" * 40
DIGESTS = {"amd64": "sha256:" + "a" * 64, "arm64": "sha256:" + "b" * 64}
LABELS = {
    "org.opencontainers.image.version": VERSION,
    "org.opencontainers.image.revision": REVISION,
}
MANIFEST = "application/vnd.oci.image.manifest.v1+json"


def image_config(arch):
    return {"os": "linux", "architecture": arch, "config": {"Labels": LABELS.copy()}}


def runtime_descriptor(arch):
    return {
        "mediaType": MANIFEST,
        "digest": DIGESTS[arch],
        "platform": {"os": "linux", "architecture": arch},
    }


def finding(severity, fix=""):
    return {
        "Severity": severity, "FixedVersion": fix, "VulnerabilityID": f"CVE-test-{severity}",
        "PkgName": "example", "InstalledVersion": "1.0",
    }


def report(arch, findings=()):
    ref = f"{IMAGE}@{DIGESTS[arch]}"
    return {
        "SchemaVersion": 2, "ArtifactName": ref,
        "Metadata": {"ImageConfig": image_config(arch), "RepoDigests": [ref]},
        "Results": [
            {"Class": "os-pkgs", "Vulnerabilities": list(findings)},
            {"Class": "lang-pkgs", "Type": "gobinary"},
        ],
    }


def fake_client(client, args):
    state = json.loads(Path(os.environ["SCAN_FIXTURE"]).read_text())
    with Path(os.environ["SCAN_CALLS"]).open("a") as calls:
        calls.write(json.dumps([client, *args]) + "\n")

    if client == "gh":
        if args == ["api", "--paginate", f"repos/{REPO}/releases?per_page=100"]:
            if not state.get("api_error"):
                print(json.dumps(state["releases"]))
                return 0
        elif args == ["api", f"repos/{REPO}/commits/{VERSION}", "--jq", ".sha"]:
            print(REVISION)
            return 0
    elif client == "regctl":
        index = json.dumps(state["index"])
        digest = "sha256:" + hashlib.sha256(index.encode()).hexdigest()
        if args == ["image", "digest", f"{IMAGE}:{VERSION}", "--require-digest"]:
            if state.get("image_missing"):
                print("not found [http 404]", file=sys.stderr)
                return 1
            if not state.get("registry_error"):
                print(state.get("index_digest", digest))
                return 0
        elif args == ["manifest", "get", f"{IMAGE}@{state.get('index_digest', digest)}", "--format", "raw-body"]:
            if not state.get("index_error"):
                print(index, end="")
                return 0
        elif args[:2] == ["image", "config"]:
            arch = args[4].removeprefix("linux/")
            if args[2] == f"{IMAGE}@{DIGESTS[arch]}":
                print(json.dumps(state.get("configs", {}).get(arch, image_config(arch))))
                return 0
    elif client == "trivy":
        if args == ["--version", "--format", "json"]:
            print(json.dumps({"Version": "fixture", "VulnerabilityDB": {"Version": 2}}))
            return 0
        output = Path(args[args.index("--output") + 1])
        arch = output.name.split("-")[1]
        if "--input" in args:
            assert args[args.index("--input") + 1].endswith(f"/{arch}.tar"), args
        else:
            assert args[args.index("--image-src") + 1] == "remote", args
            assert args[args.index("--platform") + 1] == f"linux/{arch}", args
            assert args[-1] == f"{IMAGE}@{DIGESTS[arch]}", args
        fixture = state["reports"][arch]
        output.write_text(json.dumps(fixture) if not isinstance(fixture, str) else fixture)
        if arch not in state.get("scanner_errors", []):
            return 0
    print(f"Fixture {client} failure", file=sys.stderr)
    return 1


class ImageScans(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name)
        self.fixture = self.root / "fixture.json"
        self.calls = self.root / "calls.jsonl"
        bin_dir = self.root / "bin"
        bin_dir.mkdir()
        for tool in ("gh", "regctl", "trivy"):
            stub = bin_dir / tool
            stub.write_text('#!/bin/sh\nexec python3 "$SCAN_TEST" "${0##*/}" "$@"\n')
            stub.chmod(0o755)
        self.env = os.environ | {
            "PATH": f"{bin_dir}:{os.environ['PATH']}",
            "SCAN_TEST": str(Path(__file__).resolve()),
            "SCAN_FIXTURE": str(self.fixture),
            "SCAN_CALLS": str(self.calls),
            "GITHUB_REPOSITORY": REPO,
            "GITHUB_RUN_ID": "1234",
            "GITHUB_OUTPUT": str(self.root / "github-output"),
            "GITHUB_STEP_SUMMARY": str(self.root / "github-summary"),
        }
        self.release = {
            "tag_name": VERSION, "draft": False, "prerelease": False,
            "published_at": "2026-12-29T00:00:00Z", "html_url": RELEASE_URL,
        }
        self.state = {
            "releases": [self.release],
            "index": {
                "schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json",
                "annotations": LABELS.copy(), "manifests": [runtime_descriptor(arch) for arch in DIGESTS],
            },
            "reports": {arch: report(arch) for arch in DIGESTS},
        }
        self.report_dir = self.root / "reports"

    def run_scan(self, remote=True):
        self.fixture.write_text(json.dumps(self.state))
        self.calls.write_text("")
        self.report_dir = Path(tempfile.mkdtemp(dir=self.root))
        if remote:
            cmd = ["bash", SCRIPTS / "scan-published-images.sh", self.report_dir]
        else:
            cmd = ["bash", SCRIPTS / "scan-image.sh", self.root / "amd64.tar", self.report_dir]
        return subprocess.run(cmd, env=self.env, capture_output=True, text=True, timeout=15)

    def metadata(self):
        return json.loads((self.report_dir / "metadata.json").read_text())

    def assert_failed_resolution(self, message):
        result = self.run_scan()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(message, result.stderr)
        self.assertFalse(any(call[:2] == ["trivy", "image"] for call in map(json.loads, self.calls.read_text().splitlines())))
        self.assertEqual(self.metadata()["platforms"]["amd64"]["status"], "UNKNOWN")

    def test_selects_current_release_and_ignores_auxiliary_descriptors(self):
        self.state["releases"] += [
            self.release | {"tag_name": "0.3.9", "html_url": RELEASE_URL.replace(VERSION, "0.3.9")},
            self.release | {"tag_name": "1.0.0", "draft": True},
            self.release | {"tag_name": "2.0.0", "prerelease": True},
            self.release | {"tag_name": "0.0.0-dev.g0123456789ab"},
        ]
        self.state["index"]["manifests"].extend([
            runtime_descriptor("amd64") | {"annotations": {"vnd.docker.reference.type": "attestation-manifest"}},
            {"mediaType": MANIFEST, "platform": {"os": "unknown", "architecture": "unknown"}},
        ])
        result = self.run_scan()
        self.assertEqual(result.returncode, 0, result.stderr)
        metadata = self.metadata()
        self.assertEqual(metadata["release_version"], VERSION)
        self.assertEqual(metadata["release_url"], RELEASE_URL)
        self.assertEqual(metadata["run_id"], "1234")
        self.assertEqual(metadata["vulnerability_db"], {"Version": 2})
        for arch, digest in DIGESTS.items():
            self.assertEqual(metadata["platforms"][arch]["digest"], digest)
            self.assertEqual(metadata["platforms"][arch]["status"], "PASS")
            self.assertTrue((self.report_dir / f"trivy-{arch}.json").is_file())
            self.assertTrue((self.report_dir / f"trivy-{arch}-unfixed.json").is_file())

    def test_rejects_nonstable_releases(self):
        for changes in ({"draft": True}, {"prerelease": True}, *(
            {"tag_name": tag} for tag in ("0.0.0-dev.g0123456789ab", "0.0.0", "v0.4.0", "0.04.0", "0.4.0+build")
        )):
            with self.subTest(changes=changes):
                self.state["releases"] = [self.release | changes]
                self.assert_failed_resolution("No published unprefixed stable")

    def test_missing_release_metadata_and_api_failure(self):
        for field in ("published_at", "html_url", "tag_name"):
            with self.subTest(field=field):
                self.state["releases"] = [{key: value for key, value in self.release.items() if key != field}]
                self.assert_failed_resolution("stable release" if field == "tag_name" else "missing its publication")
        self.state["api_error"] = True
        self.assert_failed_resolution("Could not list GitHub releases")

    def test_invalid_runtime_descriptors(self):
        amd64, arm64 = self.state["index"]["manifests"]
        for descriptors in (
            [amd64], [arm64], [amd64, arm64, amd64],
            [amd64, arm64 | {"platform": {"os": "windows", "architecture": "arm64"}}],
            [amd64, arm64 | {"digest": "not-a-digest"}],
            [amd64, {key: value for key, value in arm64.items() if key != "digest"}],
            [amd64, arm64 | {"digest": DIGESTS["amd64"]}],
        ):
            with self.subTest(descriptors=descriptors):
                self.state["index"]["manifests"] = descriptors
                self.assert_failed_resolution("Expected one Linux AMD64 and one Linux ARM64")

    def test_registry_failures(self):
        for key, value, message in (
            ("registry_error", True, "Registry lookup failed"),
            ("image_missing", True, "was not found in GHCR"),
            ("index_error", True, "Could not fetch the image index"),
            ("index_digest", "invalid", "Unexpected registry digest"),
            ("index_digest", DIGESTS["amd64"], "does not match"),
        ):
            with self.subTest(key=key, value=value):
                self.state[key] = value
                self.assert_failed_resolution(message)
                del self.state[key]

    def test_archive_and_remote_apply_same_gate(self):
        for findings in (
            [], [finding("HIGH", "1.2")], [finding("CRITICAL", "1.2")],
            [finding("HIGH")], [finding("CRITICAL")], [finding("MEDIUM", "1.2")], [finding("LOW")],
        ):
            for remote in (False, True):
                with self.subTest(findings=findings, remote=remote):
                    self.state["reports"]["amd64"] = report("amd64", findings)
                    blocked = any(v["Severity"] in {"HIGH", "CRITICAL"} and v["FixedVersion"] for v in findings)
                    result = self.run_scan(remote)
                    self.assertEqual(result.returncode, int(blocked), result.stderr)
                    full = json.loads((self.report_dir / "trivy-amd64.json").read_text())
                    self.assertEqual(full["Results"][0]["Vulnerabilities"], findings)
                    unfixed = json.loads((self.report_dir / "trivy-amd64-unfixed.json").read_text())
                    self.assertEqual(
                        [v for r in unfixed["Results"] for v in r["Vulnerabilities"]],
                        [v for v in findings if not v["FixedVersion"]],
                    )
                    if remote:
                        platforms = self.metadata()["platforms"]
                        self.assertEqual(platforms["arm64"]["status"], "PASS")
                        status = "FAIL" if blocked else "PASS"
                        self.assertEqual(platforms["amd64"]["status"], status)
                        summary = (self.report_dir / "summary.md").read_text()
                        self.assertIn(f"| linux/amd64 | {status} |", summary)
                        if blocked:
                            self.assertIn(f'| {findings[0]["Severity"]} | {findings[0]["VulnerabilityID"]} | example | 1.0 | 1.2 |', summary)

    def test_archive_and_remote_reject_incomplete_reports(self):
        valid = report("amd64")
        for fixture in ("partial{", json.dumps(valid) * 2, valid | {"Results": valid["Results"][:1]},
                        valid | {"Results": valid["Results"][1:]}, report("arm64")):
            for remote in (False, True):
                with self.subTest(fixture=fixture, remote=remote):
                    self.state["reports"]["amd64"] = fixture
                    result = self.run_scan(remote)
                    self.assertEqual(result.returncode, 1, result.stderr)
                    self.assertTrue((self.report_dir / "trivy-amd64-incomplete.json").is_file())
                    self.assertFalse((self.report_dir / "trivy-amd64.json").exists())
                    if remote:
                        self.assertEqual(self.metadata()["platforms"]["arm64"]["status"], "PASS")
                        self.assertIn("| linux/amd64 | UNKNOWN | unknown |", (self.report_dir / "summary.md").read_text())

    def test_remote_report_must_match_digest_and_version(self):
        for field, value in (("ArtifactName", f"{IMAGE}:{VERSION}"), ("RepoDigests", []), ("version", "0.3.9")):
            with self.subTest(field=field):
                fixture = report("amd64")
                if field == "ArtifactName":
                    fixture[field] = value
                elif field == "RepoDigests":
                    fixture["Metadata"][field] = value
                else:
                    fixture["Metadata"]["ImageConfig"]["config"]["Labels"][f"org.opencontainers.image.{field}"] = value
                self.state["reports"]["amd64"] = fixture
                self.assertEqual(self.run_scan().returncode, 1)
                self.assertEqual(self.metadata()["platforms"]["amd64"]["status"], "UNKNOWN")

    def test_config_must_match_platform_and_revision(self):
        self.state["configs"] = {"amd64": image_config("arm64")}
        result = self.run_scan()
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("Image for linux/amd64 does not match", result.stderr)
        self.assertFalse((self.report_dir / "trivy-amd64.json").exists())
        self.assertEqual(self.metadata()["platforms"]["arm64"]["status"], "PASS")

    def test_scanner_error_retains_diagnostics_and_attempts_other_platform(self):
        self.state["scanner_errors"] = ["amd64"]
        for remote in (False, True):
            with self.subTest(remote=remote):
                result = self.run_scan(remote)
                self.assertEqual(result.returncode, 1, result.stderr)
                self.assertIn("Trivy execution failed for linux/amd64", result.stderr)
                self.assertTrue((self.report_dir / "trivy-amd64-incomplete.json").is_file())
                self.assertFalse((self.report_dir / "trivy-amd64-unfixed.json").exists())
                if remote:
                    platforms = self.metadata()["platforms"]
                    self.assertEqual(platforms["amd64"]["status"], "UNKNOWN")
                    self.assertEqual(platforms["arm64"]["status"], "PASS")


if __name__ == "__main__":
    if len(sys.argv) > 1 and sys.argv[1] in {"gh", "regctl", "trivy"}:
        sys.exit(fake_client(sys.argv[1], sys.argv[2:]))
    unittest.main()
