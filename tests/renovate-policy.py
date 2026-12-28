"""Regression cases for the dependency scope and alignment checks."""

import json
import os
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import patch

POLICY = runpy.run_path(".github/scripts/dependency-policy.py")
REVIEW = POLICY["ManualReview"]
DIGEST = "sha256:" + "a" * 64
NEW_DIGEST = "sha256:" + "b" * 64


class RenovatePolicyTest(unittest.TestCase):
    def setUp(self):
        manifest = """module example.com/exporter

go 1.27.5

require (
	github.com/prometheus/client_golang v1.2.3
	github.com/prometheus/common v0.2.3
	k8s.io/api v0.38.0
	k8s.io/apimachinery v0.38.0
	k8s.io/client-go v0.38.0
)

require (
	golang.org/x/sys v0.17.0 // indirect
)
"""
        runtime = f"FROM gcr.io/distroless/static-debian13:nonroot@{DIGEST}\n"
        self.base = {
            "go.mod": manifest,
            "go.sum": "",
            "Dockerfile": f"FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@{DIGEST} AS builder\n"
                          "RUN go build\n" + runtime,
            "Dockerfile.goreleaser": runtime + "COPY local-pvc-exporter /\n",
            POLICY["INSTALLER"]: """
      # renovate: datasource=github-releases depName=rhysd/actionlint
      version=v1.7.7
      # renovate: datasource=github-releases depName=helm/helm
      version=v4.1.1
""",
        }

    def check(self, changes):
        POLICY["check_scope"](self.base.__getitem__, (self.base | changes).__getitem__, set(changes))

    def test_module_patch(self):
        self.check({"go.mod": self.base["go.mod"].replace("common v0.2.3", "common v0.2.4")})

    def test_prometheus_minor(self):
        self.check({"go.mod": self.base["go.mod"].replace("client_golang v1.2.3", "client_golang v1.3.0")})

    def test_manual_module_changes(self):
        for old, new in (("v1.2.3", "v2.0.0"), ("v0.2.3", "v0.3.0"), ("v0.17.0", "v0.17.1")):
            with self.subTest(old=old, new=new), self.assertRaises(REVIEW):
                self.check({"go.mod": self.base["go.mod"].replace(old, new)})
        with self.assertRaises(REVIEW):
            self.check({"go.sum": "example.com/other v1.1.1 h1:" + "A" * 43 + "=\n"})

    def test_kubernetes_versions(self):
        self.check({"go.mod": self.base["go.mod"].replace("v0.38.0", "v0.38.1")})
        with self.assertRaisesRegex(REVIEW, "same version"):
            self.check({"go.mod": self.base["go.mod"].replace("v0.38.0", "v0.38.1", 1)})
        with self.assertRaisesRegex(REVIEW, "incompatible"):
            self.check({"go.mod": self.base["go.mod"].replace("v0.38.0", "v0.39.0")})

    def test_go_toolchain_changes(self):
        manifest = self.base["go.mod"].replace("go 1.27.5", "go 1.27.6")
        builder = self.base["Dockerfile"].replace("golang:1.27.5", "golang:1.27.6").replace(DIGEST, NEW_DIGEST, 1)
        self.check({"go.mod": manifest, "Dockerfile": builder})
        with self.assertRaisesRegex(REVIEW, "same version"):
            self.check({"go.mod": manifest})
        with self.assertRaisesRegex(REVIEW, "Only coordinated Go patch"):
            self.check({"go.mod": manifest.replace("1.27.6", "1.28.0"),
                        "Dockerfile": builder.replace("1.27.6", "1.28.0")})

    def test_docker_digest_changes(self):
        self.check({"Dockerfile": self.base["Dockerfile"].replace(DIGEST, NEW_DIGEST, 1)})
        self.check({"Dockerfile": self.base["Dockerfile"].replace(f"nonroot@{DIGEST}", f"nonroot@{NEW_DIGEST}"),
                    "Dockerfile.goreleaser": self.base["Dockerfile.goreleaser"].replace(DIGEST, NEW_DIGEST)})
        with self.assertRaisesRegex(REVIEW, "same distroless runtime digest"):
            self.check({"Dockerfile.goreleaser": self.base["Dockerfile.goreleaser"].replace(DIGEST, NEW_DIGEST)})
        with self.assertRaisesRegex(REVIEW, "Only the digest"):
            self.check({"Dockerfile": self.base["Dockerfile"].replace(DIGEST, NEW_DIGEST, 1)
                        .replace("RUN go build", "RUN go build -v")})

    def test_ci_tools_and_workflows(self):
        installer = POLICY["INSTALLER"]
        self.check({installer: self.base[installer].replace("v1.7.7", "v1.8.0")})
        for old, new in (("v1.7.7", "v2.0.0"), ("v4.1.1", "v4.1.2")):
            with self.subTest(old=old, new=new), self.assertRaises(REVIEW):
                self.check({installer: self.base[installer].replace(old, new)})
        for filename in (".github/workflows/release.yml", ".github/workflows/renovate-policy.yml",
                         "cmd/local-pvc-exporter/main.go", "SECURITY.md", "renovate.json"):
            with self.subTest(filename=filename), self.assertRaisesRegex(REVIEW, "outside"):
                self.check({filename: "changed"})

    def test_trusted_origin(self):
        repo = {"id": POLICY["REPOSITORY_ID"]}
        pr = {
            "user": {"id": POLICY["RENOVATE_BOT_ID"], "type": "Bot"},
            "base": {"repo": repo, "ref": "main"},
            "head": {"repo": repo},
        }
        self.assertTrue(POLICY["trusted_pull"](pr))
        self.assertFalse(POLICY["trusted_pull"](pr | {"head": {"repo": {"id": 123}}}))
        self.assertFalse(POLICY["trusted_pull"](pr | {"performed_via_github_app": {"id": 123}}))
        self.assertFalse(POLICY["trusted_pull"](pr | {"user": {"id": 123, "type": "Bot"}}))

    def test_exact_head_status(self):
        evaluate = POLICY["evaluate_pull_request"]
        head, base = "a" * 40, "b" * 40
        repo = {"id": POLICY["REPOSITORY_ID"]}
        pr = {
            "user": {"id": POLICY["RENOVATE_BOT_ID"], "type": "Bot"},
            "base": {"repo": repo, "ref": "main", "sha": base},
            "head": {"repo": repo, "sha": head},
            "state": "open",
            "auto_merge": {},
        }
        cases = [
            ("eligible", head, {}, None, "success"),
            ("blocked scope", head, {"auto_merge": {"merge_method": "SQUASH"}}, REVIEW("Unexpected file."), "failure"),
            ("manual scope", head, {}, REVIEW("Unexpected file."), "success"),
            ("stale event", "c" * 40, {}, None, None),
        ]
        for name, event_head, fields, rejected, expected in cases:
            with self.subTest(name=name), tempfile.TemporaryDirectory() as scratch:
                event = Path(scratch) / "event.json"
                event.write_text(json.dumps({"number": 123, "pull_request": {
                    "head": {"sha": event_head}, "base": {"sha": base}
                }}))
                calls = []

                def api(endpoint, *args):
                    if args:
                        calls.append((endpoint, next(arg for arg in args if arg.startswith("state="))))
                    return pr | fields

                def check_revision(repo_name, base_sha, head_sha):
                    self.assertEqual(repo_name, "repos/example/exporter")
                    self.assertEqual((base_sha, head_sha), (base, head))
                    if rejected:
                        raise rejected

                with patch.dict(evaluate.__globals__, {"api": api, "check_revision": check_revision}), patch.dict(
                    os.environ, {"GITHUB_EVENT_PATH": str(event), "GITHUB_REPOSITORY": "example/exporter",
                                 "GITHUB_SERVER_URL": "https://github.com", "GITHUB_RUN_ID": "1"}
                ):
                    evaluate()
                if expected is None:
                    self.assertEqual(calls, [])
                else:
                    endpoint = f"repos/example/exporter/statuses/{head}"
                    self.assertEqual(calls, [(endpoint, "state=pending"), (endpoint, f"state={expected}")])


if __name__ == "__main__":
    unittest.main()
