#!/usr/bin/env python3
"""Exercise the release publishers against disposable registry and GitHub fixtures."""

import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
SCRIPTS = ROOT / ".github/scripts"
IMAGE = "ghcr.io/alvarorg14/local-pvc-exporter"
CHART = "ghcr.io/alvarorg14/charts/local-pvc-exporter"
REPO = "alvarorg14/local-pvc-exporter"
COMMIT = "0123456789ab" + "0" * 28
COLLISION = COMMIT[:12] + "1" * 28
DEV = f"0.0.0-dev.g{COMMIT[:12]}"
STABLE = "0.3.3"
INDEX = "sha256:" + "1" * 64
OTHER = "sha256:" + "2" * 64
PLATFORMS = {"amd64": "sha256:" + "3" * 64, "arm64": "sha256:" + "4" * 64}
CHART_MANIFEST = "sha256:" + "5" * 64
CHART_CONFIG = "sha256:" + "6" * 64


def digest(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def mock_cli(client, args):
    fixture = Path(os.environ["PUBLICATION_FIXTURE"])
    state = json.loads(fixture.read_text())
    registry = state["registry"]
    state["calls"].append([client, *args])
    fixture.write_text(json.dumps(state))

    def deploy(ref, manifest):
        registry[ref] = manifest
        state["writes"].append(ref)

    if client == "regctl" and args[:2] == ["image", "digest"]:
        if args[2] == state.get("auth_error"):
            sys.exit("fixture registry [http 401]")
        if args[2] not in registry:
            sys.exit("fixture registry [http 404]")
        print(registry[args[2]])
    elif client == "regctl" and args[:2] == ["image", "copy"]:
        deploy(args[3], args[2].rsplit("@", 1)[1])
    elif client == "regctl" and args[:2] == ["manifest", "get"]:
        ref, manifest = args[2].rsplit("@", 1)
        if ref == CHART:
            print(json.dumps({
                "config": {"mediaType": "application/vnd.cncf.helm.config.v1+json", "digest": CHART_CONFIG},
                "layers": [{
                    "mediaType": "application/vnd.cncf.helm.chart.content.v1.tar+gzip",
                    "digest": state["remote_chart_layer"],
                }],
            }))
        else:
            print(json.dumps({
                "mediaType": "application/vnd.oci.image.index.v1+json",
                "annotations": {
                    "org.opencontainers.image.version": state["tag"],
                    "org.opencontainers.image.revision": state.get("other_commit", COMMIT) if manifest == OTHER else COMMIT,
                },
                "manifests": [
                    {"platform": {"os": "linux", "architecture": arch}, "digest": sha}
                    for arch, sha in PLATFORMS.items()
                ],
            }))
    elif client == "regctl" and args[:2] == ["image", "config"]:
        arch = args[args.index("--platform") + 1].split("/")[1]
        assert args[2] == f"{IMAGE}@{PLATFORMS[arch]}" and arch != state.get("missing_platform")
        print(json.dumps({
            "architecture": arch,
            "os": "linux",
            "config": {"Labels": {
                "org.opencontainers.image.version": state["tag"],
                "org.opencontainers.image.revision": COMMIT,
            }},
        }))
    elif client == "regctl" and args[:2] == ["blob", "get"]:
        if args[3] == CHART_CONFIG:
            print(json.dumps({"name": "local-pvc-exporter", "version": state["tag"], "appVersion": state["tag"]}))
        else:
            sys.stdout.buffer.write(Path(state["chart"]).read_bytes())
    elif client == "helm" and args[0] == "push":
        if state.get("fail_chart_push"):
            sys.exit("fixture Helm push failed")
        deploy(f"{CHART}:{state['tag']}", CHART_MANIFEST)
        print(f"Digest: {CHART_MANIFEST}", file=sys.stderr)
    elif client == "gh":
        api = f"repos/{REPO}"
        match args:
            case ["api", "--paginate", endpoint] if endpoint == f"{api}/releases?per_page=100":
                print(json.dumps(state["releases"]))
            case ["api", "--paginate", endpoint] if endpoint == f"{api}/releases/42/assets?per_page=100":
                print(json.dumps(state["release_assets"]))
            case ["api", endpoint] if endpoint == f"{api}/releases/42":
                print(json.dumps(state["staged_release"]))
            case ["api", endpoint, "--jq", _] if endpoint == f"{api}/git/ref/tags/{STABLE}":
                print("annotated-tag-object")
            case ["api", endpoint, "--jq", _] if endpoint == f"{api}/git/tags/annotated-tag-object":
                print(state.get("tag_commit", COMMIT))
            case ["release", "upload", "--repo", repo, "--", tag, filename]:
                assert repo == REPO and tag == STABLE
                asset = Path(filename)
                assert all(item["name"] != asset.name for item in state["release_assets"])
                state["release_assets"].append({
                    "name": asset.name, "state": "uploaded", "digest": digest(asset.read_bytes()),
                })
            case _:
                sys.exit(f"Unexpected GitHub operation: {args}")
    else:
        sys.exit(f"Unexpected fixture call: {client} {args}")
    fixture.write_text(json.dumps(state))


class PublicationTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)
        self.fixture = self.work / "registry.json"
        clients = self.work / "bin"
        clients.mkdir()
        for client in ("gh", "helm", "regctl"):
            shim = clients / client
            shim.write_text(f'#!/usr/bin/env bash\nexec python3 "{__file__}" {client} "$@"\n')
            shim.chmod(0o755)
        self.env = os.environ | {
            "PATH": f"{clients}:{os.environ['PATH']}",
            "PUBLICATION_FIXTURE": str(self.fixture),
            "GITHUB_REPOSITORY": REPO,
            "GITHUB_OUTPUT": str(self.work / "output"),
            "RELEASE_ID": "42",
        }
        self.env.pop("GITHUB_STEP_SUMMARY", None)
        self.bundle = self.work / "bundle"
        self.bundle.mkdir()
        self.assets = self.bundle / "assets"
        self.assets.mkdir()
        self.state = {
            "registry": {f"{IMAGE}:latest": OTHER, f"{IMAGE}:0.3": OTHER, f"{CHART}:0.3.2": OTHER},
            "calls": [],
            "writes": [],
            "releases": [{"tag_name": "0.3.2", "draft": False, "prerelease": False}],
            "release_assets": [],
            "staged_release": {
                "id": 42, "tag_name": STABLE, "draft": True, "prerelease": False,
                "body": "Notes\n<!-- local-pvc-exporter automated release -->",
            },
        }

    def write_bundle(self, tag=DEV, legacy=False, commit=COMMIT):
        self.tag = tag
        self.image = f"{IMAGE}:{tag}"
        self.chart = f"{CHART}:{tag}"
        archive = self.bundle / f"local-pvc-exporter-{tag}.tgz"
        archive.write_bytes(b"validated chart archive")
        self.state.update(tag=tag, chart=str(archive), remote_chart_layer=digest(archive.read_bytes()))
        checksums = {}
        for prefix, filename in [
            ("linux_amd64", "checksums.txt"), ("image_linux_amd64", "image-sbom-checksums.txt"),
        ]:
            asset = self.assets / f"local-pvc-exporter_{tag}_{prefix}.spdx.json"
            asset.write_text(prefix)
            inventory = self.assets / filename
            inventory.write_text(f"{digest(asset.read_bytes()).split(':')[1]}  {asset.name}\n")
            checksums[filename] = digest(inventory.read_bytes())

        metadata = {"tag": tag, "commit": commit, "image": INDEX, "chart": self.state["remote_chart_layer"]}
        if legacy:
            metadata["prerelease"] = False
        else:
            metadata.update(
                channel="development" if tag == DEV else "stable",
                platforms=PLATFORMS,
                checksums=checksums,
                workflow={"run_id": "123", "run_attempt": "1"},
            )
        (self.bundle / "release.json").write_text(json.dumps(metadata))

    def execute(self, script, *args, error=None):
        self.fixture.write_text(json.dumps(self.state))
        result = subprocess.run(
            ["bash", str(SCRIPTS / script), *args],
            cwd=self.work, env=self.env, text=True, capture_output=True,
        )
        self.state = json.loads(self.fixture.read_text())
        if error is None:
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0, result.stdout)
            self.assertIn(error, result.stderr)
        return result

    def publish(self, channel="development", error=None):
        return self.execute("publish-oci.sh", channel, self.tag, COMMIT, str(self.bundle), error=error)

    def stable(self, operation, tag=STABLE, error=None):
        return self.execute("publish-release.sh", operation, tag, COMMIT, str(self.bundle), error=error)

    def test_development_publish_and_retry_preserves_stable_artifacts(self):
        self.write_bundle()
        stable_refs = self.state["registry"].copy()
        self.publish()
        self.publish()
        self.assertEqual(self.state["writes"], [self.image, self.chart])
        self.assertEqual(self.state["registry"], stable_refs | {self.image: INDEX, self.chart: CHART_MANIFEST})
        self.assertFalse(any(call[0] == "gh" for call in self.state["calls"]))

    def test_partial_publication_reuses_original_validated_bundle(self):
        self.write_bundle()
        self.state["fail_chart_push"] = True
        self.publish(error="fixture Helm push failed")
        self.assertEqual(self.state["writes"], [self.image])
        self.state["fail_chart_push"] = False
        self.publish()
        self.assertEqual(self.state["writes"], [self.image, self.chart])

    def test_chart_conflict_prevents_an_image_write(self):
        self.write_bundle()
        self.state["remote_chart_layer"] = OTHER
        self.state["registry"][self.chart] = CHART_MANIFEST
        self.publish(error="Registry chart")
        self.assertEqual(self.state["writes"], [])

    def test_matching_commit_with_different_image_digest(self):
        self.write_bundle()
        self.state["registry"][self.image] = OTHER
        self.publish(error="different digest")
        self.assertEqual(self.state["writes"], [])

    def test_full_sha_collision_and_wrong_bundle(self):
        self.write_bundle()
        self.state["registry"][self.image] = OTHER
        self.state["other_commit"] = COLLISION
        self.publish(error=f"Expected an OCI image index for {DEV} at {COMMIT}")
        self.write_bundle(commit=COLLISION)
        self.publish(error="Release bundle does not match")
        self.assertEqual(self.state["writes"], [])

    def test_unavailable_platform_fails_verification(self):
        self.write_bundle()
        self.state["registry"][self.image] = INDEX
        self.state["missing_platform"] = "arm64"
        self.publish(error="Image for linux/arm64 does not match")
        self.assertEqual(self.state["writes"], [])

    def test_registry_auth_failure_and_missing_original_bundle_fail_closed(self):
        self.write_bundle()
        self.state["auth_error"] = self.chart
        self.publish(error="Registry lookup failed")
        self.state.pop("auth_error")
        self.state["registry"][self.image] = INDEX
        self.execute("development-plan.sh", "check-unpublished", DEV, COMMIT, error="bundle is unavailable")
        self.assertEqual(self.state["writes"], [])

    def test_invalid_versions_cannot_reach_the_registry(self):
        self.write_bundle()
        for tag in [DEV, "0.4.0-rc.0", "0.0.0", "v0.4.0"]:
            with self.subTest(tag=tag):
                self.stable("stage", tag=tag, error="Expected an unprefixed stable")
        for tag in [DEV + "0", DEV.upper(), DEV[:-1], DEV.replace("g", ""), DEV[:-1] + "f"]:
            with self.subTest(tag=tag):
                self.execute("publish-oci.sh", "development", tag, COMMIT, str(self.bundle),
                             error="Expected development version")
        self.assertEqual(self.state["calls"], [])

    def test_stable_recovery_promotes_aliases_and_keeps_development_versions(self):
        self.write_bundle(STABLE, legacy=True)
        self.state["registry"][f"{IMAGE}:{DEV}"] = OTHER
        self.state["registry"][f"{CHART}:{DEV}"] = OTHER
        self.publish("stable")
        self.stable("promote")
        self.publish("stable")
        self.stable("promote")
        self.assertEqual(self.state["writes"], [self.image, self.chart, f"{IMAGE}:0.3", f"{IMAGE}:latest"])
        self.assertEqual(self.state["registry"][f"{IMAGE}:{DEV}"], OTHER)
        self.assertEqual(self.state["registry"][f"{CHART}:{DEV}"], OTHER)

    def test_older_stable_retry_skips_aliases(self):
        self.write_bundle(STABLE, legacy=True)
        self.state["releases"].append({"tag_name": "0.4.0", "draft": False, "prerelease": False})
        self.stable("promote")
        self.assertEqual(self.state["writes"], [])

    def test_stable_assets_reuse_and_conflict(self):
        self.write_bundle(STABLE, legacy=True)
        protected = {"name": "existing-asset", "state": "uploaded", "digest": OTHER}
        self.state["release_assets"] = [protected]
        self.stable("assets")
        self.stable("assets")
        uploaded = [call for call in self.state["calls"] if call[1:3] == ["release", "upload"]]
        self.assertCountEqual([Path(call[-1]).name for call in uploaded], [path.name for path in self.assets.iterdir()])
        self.assertIn(protected, self.state["release_assets"])
        asset = next(self.assets.glob("*.spdx.json"))
        asset.write_text("changed bytes")
        self.stable("assets", error="has a different digest")
        self.state["tag_commit"] = COLLISION
        self.stable("assets", error="does not point at")
        self.assertEqual(len([call for call in self.state["calls"] if call[1:3] == ["release", "upload"]]), len(uploaded))


class WorkflowWiringTest(unittest.TestCase):
    def test_development_events_and_publication_gates(self):
        workflows = ROOT / ".github/workflows"
        development = (workflows / "development.yml").read_text()
        triggers = development.split("on:\n", 1)[1].split("\npermissions:", 1)[0]
        self.assertEqual(re.findall(r"^  (\w+):", triggers, re.M), ["push", "workflow_dispatch"])
        self.assertIn("branches: [main]", triggers)
        self.assertIn("default: true", triggers)
        self.assertIn("github.repository == 'alvarorg14/local-pvc-exporter'", development)
        self.assertIn("github.ref == 'refs/heads/main'", development)
        self.assertIn("ref: ${{ github.sha }}", development)
        self.assertIn("needs: [select, ci, vuln]", development)
        publish = development.split("\n  publish:\n", 1)[1]
        self.assertIn("!cancelled() && !inputs.dry_run && needs.select.result == 'success'", publish)
        self.assertIn("needs.select.outputs.bundle_id != '' || needs.prepare.result == 'success'", publish)
        self.assertIn("publish-oci.sh development", publish)
        self.assertNotIn("contents: write", development)
        self.assertNotIn("publish-release.sh", development)
        self.assertEqual(development.count("packages: write"), 1)
        self.assertIn("queue: max", development)
        self.assertIn("cancel-in-progress: false", development)
        for name in ["ci", "vuln", "auto-release"]:
            workflow = (workflows / f"{name}.yml").read_text()
            self.assertNotIn("\n  push:", workflow)
            self.assertNotIn("group: development-release", workflow)
        scan = (workflows / "ci.yml").read_text().split("\n  container-scan:\n", 1)[1]
        self.assertIn("artifact-ids: ${{ needs.goreleaser.outputs.images_id }}", scan)
        self.assertIn("artifact-ids: ${{ needs.ci.outputs.images_id }}", development)


if __name__ == "__main__":
    if len(sys.argv) > 1 and sys.argv[1] in {"gh", "helm", "regctl"}:
        mock_cli(sys.argv[1], sys.argv[2:])
    else:
        unittest.main()
