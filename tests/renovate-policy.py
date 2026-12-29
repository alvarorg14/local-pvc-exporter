"""Regression cases for dependency scope, revision verification, and status reporting."""

from contextlib import redirect_stdout
from copy import deepcopy
from dataclasses import asdict
from io import StringIO
import json
import os
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import Mock, patch

POLICY = runpy.run_path(".github/scripts/dependency-policy.py")
REVIEW = POLICY["ManualReview"]
OUTCOME = POLICY["Outcome"]
DIGEST = "sha256:" + "a" * 64
NEW_DIGEST = "sha256:" + "b" * 64
HEAD, BASE, OTHER = "a" * 40, "b" * 40, "c" * 40
REPO = "repos/alvarorg14/local-pvc-exporter"
RENOVATE = {"id": POLICY["RENOVATE_BOT_ID"], "type": "Bot"}
CONTRIBUTOR = {"id": 13, "type": "User", "login": "renovate[bot]"}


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
            POLICY["INSTALLER"]: f"""
      # renovate: datasource=github-releases depName=rhysd/actionlint
      version=v1.7.7
      # renovate: datasource=github-releases depName=helm/helm
      version=v4.1.1
      # renovate: datasource=github-releases depName=koalaman/shellcheck
      version=v0.12.0
      checksum={DIGEST}
      # renovate: datasource=github-releases depName=regclient/regclient
      version=v0.12.1
      checksum={DIGEST}
""",
        }

    def check(self, changes):
        POLICY["check_scope"](self.base.__getitem__, (self.base | changes).__getitem__, set(changes))

    def test_module_patch(self):
        self.check({"go.mod": self.base["go.mod"].replace("common v0.2.3", "common v0.2.4")})

    def test_prometheus_minor(self):
        self.check({"go.mod": self.base["go.mod"].replace("client_golang v1.2.3", "client_golang v1.3.0")})

    def test_patch_with_related_indirect_changes(self):
        manifest = self.base["go.mod"].replace("common v0.2.3", "common v0.2.4").replace("v0.17.0", "v0.17.1")
        sums = f"golang.org/x/sys v0.17.1 h1:{'A' * 43}=\n"
        self.check({"go.mod": manifest, "go.sum": sums})
        with self.assertRaisesRegex(REVIEW, "Unrelated changes"):
            self.check({"go.mod": manifest, "go.sum": sums.replace("golang.org/x/sys", "example.com/other")})
        with self.assertRaisesRegex(REVIEW, "Unexpected file group"):
            self.check({"go.mod": manifest, POLICY["INSTALLER"]: "unexpected shell command"})

    def test_manual_module_changes(self):
        for old, new in (("v1.2.3", "v2.0.0"), ("v0.2.3", "v0.3.0"), ("v0.17.0", "v0.17.1"),
                         ("v1.2.3", "v1.2.2"), ("v1.2.3", "v1.2.4-rc.1")):
            with self.subTest(old=old, new=new), self.assertRaises(REVIEW):
                self.check({"go.mod": self.base["go.mod"].replace(old, new)})
        stable = self.base["go.mod"].replace("common v0.2.3", "common v1.2.3")
        self.base["go.mod"] = stable
        with self.assertRaises(REVIEW):
            self.check({"go.mod": stable.replace("common v1.2.3", "common v1.3.0")})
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
        with self.assertRaisesRegex(REVIEW, "Expected a pinned Go builder"):
            self.check({"Dockerfile": self.base["Dockerfile"].replace(DIGEST, "sha256:abc123", 1)})
        with self.assertRaisesRegex(REVIEW, "Only the digest"):
            self.check({"Dockerfile": self.base["Dockerfile"].replace("RUN go build\n", "RUN go build\r\n")})

    def test_ci_tools_and_workflows(self):
        installer = POLICY["INSTALLER"]
        self.check({installer: self.base[installer].replace("v1.7.7", "v1.7.8")})
        self.check({installer: self.base[installer].replace("v1.7.7", "v1.8.0")})
        for old, new in (("v1.7.7", "v2.0.0"), ("v4.1.1", "v4.1.2")):
            with self.subTest(old=old, new=new), self.assertRaises(REVIEW):
                self.check({installer: self.base[installer].replace(old, new)})
        for filename in (".github/workflows/release.yml", ".github/workflows/renovate-policy.yml",
                         "cmd/local-pvc-exporter/main.go", "SECURITY.md", "renovate.json",
                         ".github/scripts/dependency-policy.py", "tests/integration/kind-config.yaml"):
            with self.subTest(filename=filename), self.assertRaisesRegex(REVIEW, "outside"):
                self.check({filename: "changed"})

    def test_tools_with_pinned_checksums_require_review(self):
        installer = POLICY["INSTALLER"]
        original = self.base[installer]
        for version in ("v0.12.0", "v0.12.1"):
            with self.subTest(version=version):
                previous = f"version={version}\n"
                updated = "version=v0.12.2\n"
                with self.assertRaisesRegex(REVIEW, "Only one approved lint tool pin may change"):
                    self.check({installer: original.replace(previous, updated)})
                coordinated = original.replace(f"{previous}      checksum={DIGEST}",
                                               f"{updated}      checksum={NEW_DIGEST}")
                with self.assertRaisesRegex(REVIEW, "Unexpected CI script edits"):
                    self.check({installer: coordinated})

    def test_exporter_helm_image(self):
        path = "charts/local-pvc-exporter/values.yaml"
        image = "ghcr.io/alvarorg14/local-pvc-exporter"
        values = Path(path).read_text()
        self.assertIn(f"repository: {image}\n", values)
        self.assertIn('tag: ""', values)
        for changed in (values.replace(image, f"{image}@{DIGEST}"), values.replace('tag: ""', 'tag: "0.3.3"')):
            with self.assertRaisesRegex(REVIEW, "outside"):
                self.check({path: changed})
        rules = json.loads(Path("renovate.json").read_text())["packageRules"]
        rule, = [rule for rule in rules if rule.get("matchManagers") == ["helm-values"]
                 and rule.get("matchPackageNames") == [image]]
        self.assertIs(rule["enabled"], False)


class RevisionTest(unittest.TestCase):
    def setUp(self):
        self.check = POLICY["check_revision"]
        self.commit = {
            "sha": HEAD,
            "parents": [{"sha": BASE}],
            "author": RENOVATE,
            "committer": {"id": POLICY["GITHUB_WEB_FLOW_ID"], "login": "web-flow"},
            "commit": {"verification": {"verified": True, "reason": "valid"}},
        }

    def test_inspects_both_revisions_as_git_data(self):
        api = Mock(return_value=self.commit)
        command = Mock(side_effect=["", ":100644 100644 a b M\0go.mod\0", "before", "after"])

        def check_scope(before, after, files):
            self.assertEqual(files, {"go.mod"})
            self.assertEqual(before("go.mod"), "before")
            self.assertEqual(after("go.mod"), "after")

        with patch.dict(self.check.__globals__, {"api": api, "command": command, "check_scope": check_scope}):
            self.check(REPO, BASE, HEAD)
        api.assert_called_once_with(f"{REPO}/commits/{HEAD}")
        git_calls = [call.args for call in command.call_args_list]
        self.assertEqual([args[1] for args in git_calls], ["fetch", "diff", "cat-file", "cat-file"])
        self.assertEqual(git_calls[0][-2:], (BASE, HEAD))
        self.assertEqual(git_calls[1][-2:], (BASE, HEAD))
        self.assertEqual(git_calls[2:], [
            ("git", "cat-file", "blob", f"{BASE}:go.mod"), ("git", "cat-file", "blob", f"{HEAD}:go.mod"),
        ])

    def test_rejects_unexpected_operations_before_reading_blobs(self):
        for operation in (":000000 100644 a b A", ":100644 000000 a b D", ":100644 100755 a b M",
                          ":100644 120000 a b T", ":100644 100644 a b R100"):
            with self.subTest(operation=operation):
                command = Mock(side_effect=["", f"{operation}\0go.mod\0"])
                with patch.dict(self.check.__globals__, {"api": Mock(return_value=self.commit), "command": command}):
                    with self.assertRaisesRegex(REVIEW, "Unexpected file operation"):
                        self.check(REPO, BASE, HEAD)
                self.assertEqual(command.call_count, 2)

    def test_rejects_untrusted_commit_or_ancestry(self):
        for fields in (
            {"parents": [{"sha": OTHER}]},
            {"parents": [{"sha": BASE}, {"sha": OTHER}]},
            {"author": {"id": 13, "type": "Bot"}},
            {"committer": {"id": 13, "login": "web-flow"}},
            {"commit": {"verification": {"verified": False, "reason": "unsigned"}}},
        ):
            with self.subTest(fields=fields):
                command = Mock()
                with patch.dict(self.check.__globals__, {
                    "api": Mock(return_value=self.commit | fields), "command": command,
                }), self.assertRaises(REVIEW):
                    self.check(REPO, BASE, HEAD)
                command.assert_not_called()

    def test_rejects_inconsistent_or_malformed_commit_metadata(self):
        for fields in (
            {"sha": OTHER},
            {"parents": {}},
            {"parents": [{"sha": True}]},
            {"commit": {"verification": {"verified": "true", "reason": "valid"}}},
        ):
            with self.subTest(fields=fields), patch.dict(self.check.__globals__, {
                "api": Mock(return_value=self.commit | fields),
            }), self.assertRaises(ValueError):
                self.check(REPO, BASE, HEAD)


class StatusTest(unittest.TestCase):
    def setUp(self):
        self.evaluate = POLICY["evaluate_pull_request"]
        repository = {"id": POLICY["REPOSITORY_ID"]}
        self.pr = {
            "number": 123,
            "state": "open",
            "user": RENOVATE,
            "base": {"repo": repository, "ref": "main", "sha": BASE},
            "head": {"repo": repository, "sha": HEAD},
            "auto_merge": {"enabled_by": RENOVATE, "merge_method": "squash"},
        }

    def run_policy(self, responses, statuses, *, head=HEAD, revision_effect=None, fail_status=None):
        reads = iter(responses)
        posts = []
        revision = Mock(side_effect=revision_effect)

        def api(endpoint, *args):
            if not args:
                self.assertEqual(endpoint, f"{REPO}/pulls/123")
                response = next(reads)
                if isinstance(response, Exception):
                    raise response
                return response
            self.assertEqual(endpoint, f"{REPO}/statuses/{head}")
            self.assertIn(f"context={POLICY['CHECK']}", args)
            state = next(arg.split("=", 1)[1] for arg in args if arg.startswith("state="))
            posts.append(state)
            if state == fail_status:
                raise RuntimeError("GitHub status write failed")

        with tempfile.TemporaryDirectory() as scratch, redirect_stdout(StringIO()) as log:
            event = Path(scratch) / "event.json"
            event.write_text(json.dumps({
                "number": 123, "pull_request": {"head": {"sha": head}, "base": {"sha": OTHER}},
            }))
            with patch.dict(self.evaluate.__globals__, {"api": api, "check_revision": revision}), patch.dict(
                os.environ, {"GITHUB_EVENT_PATH": str(event), "GITHUB_REPOSITORY": "alvarorg14/local-pvc-exporter",
                             "GITHUB_SERVER_URL": "https://github.com", "GITHUB_RUN_ID": "1"},
            ):
                result = self.evaluate()
        self.assertEqual(posts, statuses)
        payloads = [json.loads(line) for line in log.getvalue().splitlines() if line.startswith("{")]
        if result is None:
            self.assertEqual(payloads, [])
        else:
            self.assertEqual(payloads, [asdict(result)])
            self.assertFalse(result.outcome is OUTCOME.AUTO_APPROVABLE and result.evaluation_error)
        return result, [call.args for call in revision.call_args_list]

    def test_outcomes_and_required_status(self):
        cases = [
            ("eligible", {}, None, OUTCOME.AUTO_APPROVABLE, "success"),
            ("eligible with auto-merge off", {"auto_merge": None}, None, OUTCOME.MANUAL_REVIEW_REQUIRED, "success"),
            ("high-risk with auto-merge off", {"auto_merge": None}, REVIEW("Unexpected file."),
             OUTCOME.MANUAL_REVIEW_REQUIRED, "success"),
            ("high-risk with auto-merge on", {}, REVIEW("Unexpected file."), OUTCOME.REJECTED, "failure"),
            ("normal contributor", {"user": CONTRIBUTOR, "auto_merge": None}, None,
             OUTCOME.MANUAL_REVIEW_REQUIRED, "success"),
            ("ordinary native auto-merge", {"user": CONTRIBUTOR, "auto_merge": {
                "enabled_by": CONTRIBUTOR, "merge_method": "squash",
            }}, None, OUTCOME.MANUAL_REVIEW_REQUIRED, "success"),
            ("untrusted bot", {"user": {"id": 13, "type": "Bot"}, "auto_merge": None}, None,
             OUTCOME.MANUAL_REVIEW_REQUIRED, "success"),
            ("valid app", {"performed_via_github_app": {"id": POLICY["RENOVATE_APP_ID"]}}, None,
             OUTCOME.AUTO_APPROVABLE, "success"),
            ("unexpected app", {"performed_via_github_app": {"id": 13}}, None, OUTCOME.REJECTED, "failure"),
            ("fork", {"head": self.pr["head"] | {"repo": {"id": 13}}}, None, OUTCOME.REJECTED, "failure"),
            ("fork with auto-merge off", {"head": self.pr["head"] | {"repo": {"id": 13}}, "auto_merge": None},
             None, OUTCOME.MANUAL_REVIEW_REQUIRED, "success"),
        ]
        for name, fields, revision_error, outcome, status in cases:
            with self.subTest(name=name):
                pr = self.pr | fields
                result, calls = self.run_policy([pr, pr], ["pending", status], revision_effect=revision_error)
                self.assertEqual(result.outcome, outcome)
                self.assertEqual((result.pr_number, result.head_sha, result.base_sha), (123, HEAD, BASE))
                self.assertIs(result.auto_merge_enabled, pr["auto_merge"] is not None)
                self.assertEqual(calls, [(REPO, BASE, HEAD)] if result.trusted_renovate else [])

    def test_requires_verified_squash_intent(self):
        for request in ({}, {"merge_method": "squash"}, {"enabled_by": None, "merge_method": "squash"},
                        {"enabled_by": CONTRIBUTOR, "merge_method": "squash"},
                        {"enabled_by": RENOVATE | {"id": str(RENOVATE["id"])}, "merge_method": "squash"},
                        {"enabled_by": RENOVATE, "merge_method": "merge"}):
            with self.subTest(request=request):
                pr = self.pr | {"auto_merge": request}
                result, calls = self.run_policy([pr, pr], ["pending", "failure"])
                self.assertEqual(result.outcome, OUTCOME.REJECTED)
                self.assertTrue(result.auto_merge_enabled)
                self.assertEqual(calls, [])

    def test_rejects_malformed_or_wrong_pr_metadata(self):
        for pr in (
            self.pr | {"base": self.pr["base"] | {"repo": {"id": 13}}},
            self.pr | {"base": self.pr["base"] | {"ref": "unexpected"}},
            self.pr | {"base": self.pr["base"] | {"sha": "not-a-sha"}},
            self.pr | {"number": 999},
            self.pr | {"user": {"id": float(RENOVATE["id"]), "type": "Bot"}},
            self.pr | {"performed_via_github_app": {}},
            self.pr | {"auto_merge": True},
            {key: value for key, value in self.pr.items() if key != "auto_merge"},
        ):
            with self.subTest(pr=pr):
                result, calls = self.run_policy([pr, pr], ["pending", "error"])
                self.assertEqual(result.outcome, OUTCOME.REJECTED)
                self.assertTrue(result.evaluation_error)
                self.assertEqual(calls, [])

    def test_failed_publication_never_emits_an_approvable_result(self):
        for responses, statuses in (([self.pr], ["pending", "error"]),
                                    ([self.pr, self.pr], ["pending", "success", "error"])):
            with self.subTest(statuses=statuses):
                result, _ = self.run_policy(responses, statuses, fail_status=statuses[-2])
                self.assertEqual(result.outcome, OUTCOME.REJECTED)
                self.assertTrue(result.evaluation_error)

    def test_skips_stale_events_and_discards_superseded_evaluations(self):
        result, calls = self.run_policy([self.pr], [], head=OTHER)
        self.assertIsNone(result)
        self.assertEqual(calls, [])
        for changed in ({"head": self.pr["head"] | {"sha": OTHER}}, {"state": "closed"}):
            with self.subTest(changed=changed):
                result, calls = self.run_policy([self.pr, self.pr | changed], ["pending"])
                self.assertIsNone(result)
                self.assertEqual(calls, [(REPO, BASE, HEAD)])

    def test_rechecks_changed_base_and_auto_merge_before_reporting(self):
        changed = self.pr | {"base": self.pr["base"] | {"sha": OTHER}}
        result, calls = self.run_policy(
            [self.pr, changed, deepcopy(changed)], ["pending", "failure"],
            revision_effect=[None, REVIEW("Expected a single Renovate commit on the current base.")],
        )
        self.assertEqual(result.outcome, OUTCOME.REJECTED)
        self.assertEqual(result.base_sha, OTHER)
        self.assertEqual(calls, [(REPO, BASE, HEAD), (REPO, OTHER, HEAD)])

        disabled = self.pr | {"auto_merge": None}
        result, calls = self.run_policy([self.pr, disabled, disabled], ["pending", "success"])
        self.assertEqual(result.outcome, OUTCOME.MANUAL_REVIEW_REQUIRED)
        self.assertEqual(len(calls), 2)
        result, calls = self.run_policy([disabled, self.pr, disabled], ["pending", "error"])
        self.assertEqual(result.outcome, OUTCOME.REJECTED)
        self.assertEqual(len(calls), 2)

        for actor in (CONTRIBUTOR, RENOVATE | {"id": float(RENOVATE["id"])}):
            with self.subTest(actor=actor):
                other_actor = self.pr | {"auto_merge": self.pr["auto_merge"] | {"enabled_by": actor}}
                result, calls = self.run_policy([self.pr, other_actor, other_actor], ["pending", "failure"])
                self.assertEqual(result.outcome, OUTCOME.REJECTED)
                self.assertEqual(len(calls), 1)

    def test_operational_failures_block_the_event_head(self):
        error = RuntimeError("API unavailable")
        cases = [
            ([error], ["error"], None),
            ([self.pr, error], ["pending", "error"], None),
            ([self.pr, self.pr], ["pending", "error"], OSError("Git inspection failed")),
            ([self.pr, self.pr], ["pending", "error"], AssertionError("Unexpected policy bug")),
        ]
        for responses, statuses, revision_error in cases:
            with self.subTest(statuses=statuses, revision_error=revision_error):
                result, _ = self.run_policy(responses, statuses, revision_effect=revision_error)
                self.assertEqual(result.outcome, OUTCOME.REJECTED)
                self.assertTrue(result.evaluation_error)


if __name__ == "__main__":
    unittest.main()
