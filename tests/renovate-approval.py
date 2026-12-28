"""Exercise approval decisions and exact-revision review submission without GitHub credentials."""

from copy import deepcopy
import json
import os
import runpy
import subprocess
import unittest
from unittest.mock import Mock, patch

APPROVAL = runpy.run_path(".github/scripts/renovate-approval.py")
EVALUATE = APPROVAL["evaluate"]
RECONCILE = APPROVAL["reconcile"]
POLICY = APPROVAL["POLICY"]
REPO = APPROVAL["REPO"]
REPO_ID = APPROVAL["REPOSITORY_ID"]
POLICY_CHECK = APPROVAL["POLICY_CHECK"]
WORKFLOWS = APPROVAL["WORKFLOWS"]
APP = APPROVAL["ACTIONS_APP_ID"]
RUN_URL = APPROVAL["RUN_URL"]
PR, BOT = 123, 123456
HEAD, BASE, MERGE, OTHER = (character * 40 for character in "abcd")
REVISION = APPROVAL["Candidate"](PR, HEAD, BASE, MERGE)
RENOVATE = {"id": POLICY["RENOVATE_BOT_ID"], "type": "Bot", "login": "renovate[bot]"}


class ApprovalTest(unittest.TestCase):
    def setUp(self):
        self.head, self.base, self.merge = HEAD, BASE, MERGE
        self.repository = {"id": REPO_ID}
        self.pr = {
            "number": PR, "state": "open", "draft": False, "merged": False,
            "mergeable": True, "merge_commit_sha": MERGE, "user": RENOVATE,
            "base": {"ref": "main", "sha": BASE, "repo": self.repository},
            "head": {"ref": "renovate/update", "sha": HEAD, "repo": self.repository},
            "auto_merge": {"merge_method": "squash", "enabled_by": RENOVATE},
        }
        self.run_ids = dict(zip(WORKFLOWS, range(1, 5), strict=True))
        self.decision = "REVIEW_REQUIRED"
        self.reviews = []
        self.rules = [{"type": "required_status_checks", "parameters": {
            "strict_required_status_checks_policy": True,
            "required_status_checks": [{"context": name, "integration_id": APP}
                                       for name in sorted(APPROVAL["REQUIRED_CHECKS"])],
        }}]
        self.commit_status = {
            "context": POLICY_CHECK, "state": "success", "created_at": "2026-01-01T10:00:01Z",
            "creator": {"id": APPROVAL["ACTIONS_BOT_ID"], "type": "Bot"},
            "target_url": f"{RUN_URL}/{self.run_ids['renovate-policy.yml']}",
        }
        self.api = Mock(side_effect=self.github)
        self.report = Mock()
        self.submit = Mock()
        self.scope = Mock()
        self.pr_reads = Mock(side_effect=lambda: deepcopy(self.pr))
        self.ref = Mock(side_effect=lambda: self.base)
        self.run_changes, self.check_changes, self.job_changes = {}, {}, {}
        self.workflow_state = "active"
        self.merge_parents = lambda: [self.base, self.head]
        self.on_merge = set()
        self.extra_head_checks = []
        self.extra_merge_statuses = []
        self.open_pr_pages = [[{"number": PR}]]
        self.env = self.enterContext(patch.dict(os.environ, {
            "GITHUB_REPOSITORY": APPROVAL["REPOSITORY"], "GITHUB_REF": "refs/heads/main", "GITHUB_SHA": BASE,
            "RENOVATE_APPROVAL_MODE": "enabled", "RENOVATE_APPROVER_APP_SLUG": "exporter-approver",
            "MANUAL_DRY_RUN": "false", "PR_NUMBER": "", "CANDIDATES": "[]", "APP_TOKEN": "fixture-app-token",
            "TOKEN_APP_SLUG": "exporter-approver",
        }))
        self.enterContext(patch.dict(EVALUATE.__globals__, {
            "api": self.api, "command": self.command, "report": self.report, "submit_review": self.submit,
        }))
        self.enterContext(patch.dict(POLICY["classify_pull_request"].__globals__, {"check_revision": self.scope}))

    def command(self, *args):
        if args == ("git", "rev-parse", "HEAD"):
            return BASE + "\n"
        binary, operation, endpoint, paginate, jq, query = args
        self.assertEqual((binary, operation, paginate, jq), ("gh", "api", "--paginate", "--jq"))
        pages = self.api(endpoint, paginate, jq, query)
        key = query[1:-2]
        return "\n".join(json.dumps(item) for page in pages for item in (page[key] if key else page))

    def run_payload(self, workflow):
        run_id = self.run_ids[workflow]
        payload = {
            "id": run_id, "path": f".github/workflows/{workflow}", "head_sha": self.head,
            "event": "pull_request_target" if workflow == "renovate-policy.yml" else "pull_request",
            "repository": self.repository, "head_repository": self.repository,
            "pull_requests": [{"number": PR, "head": self.pr["head"], "base": self.pr["base"]}],
            "check_suite_id": run_id + 100, "run_attempt": 1,
            "status": "completed", "conclusion": "success", "run_started_at": "2026-01-01T10:00:00Z",
        }
        return payload | self.run_changes.get(workflow, {})

    def jobs(self, workflow):
        run_id = self.run_ids[workflow]
        for index, name in enumerate(WORKFLOWS[workflow]):
            job_id = run_id * 1000 + index
            yield {
                "id": job_id, "name": name, "run_attempt": 1, "run_id": run_id, "head_sha": self.head,
                "check_run_url": f"https://api.github.com/{REPO}/check-runs/{job_id}",
                "status": "completed", "conclusion": "success",
            } | self.job_changes.get(name, {})

    def checks(self, sha):
        for workflow in WORKFLOWS:
            if workflow == "renovate-policy.yml":
                continue
            for job in self.jobs(workflow):
                name = job["name"]
                if sha != (self.merge if name in self.on_merge else self.head) or self.check_changes.get(name) is False:
                    continue
                yield {
                    "id": job["id"], "name": name, "head_sha": sha, "app": {"id": APP},
                    "check_suite": {"id": self.run_ids[workflow] + 100},
                    "status": "completed", "conclusion": "success",
                } | self.check_changes.get(name, {})
        if sha == self.head:
            yield from self.extra_head_checks

    def github(self, endpoint, *args):
        if endpoint == f"{REPO}/git/ref/heads/main":
            return {"ref": "refs/heads/main", "object": {"type": "commit", "sha": self.ref()}}
        if endpoint == f"{REPO}/git/commits/{self.merge}":
            return {"sha": self.merge, "parents": [{"sha": sha} for sha in self.merge_parents()]}
        if endpoint == f"{REPO}/pulls/{PR}":
            return self.pr_reads()
        if endpoint == f"{REPO}/pulls?state=open&base=main&per_page=100":
            self.assertEqual(args, ("--paginate", "--jq", ".[]"))
            return self.open_pr_pages
        if endpoint == f"{REPO}/rules/branches/main?per_page=100":
            return [self.rules]
        if endpoint == "users/exporter-approver%5Bbot%5D":
            return {"id": BOT, "type": "Bot", "login": "exporter-approver[bot]"}
        if endpoint == "graphql":
            return {"data": {"repository": {"databaseId": REPO_ID, "pullRequest": {
                "state": "OPEN", "isDraft": False, "headRefOid": self.head, "baseRefOid": self.base,
                "reviewDecision": self.decision,
            }}}}
        if endpoint == f"{REPO}/pulls/{PR}/reviews?per_page=100":
            return [[], self.reviews]
        if endpoint == f"{REPO}/actions/workflows/renovate-approval.yml":
            return {"state": self.workflow_state}
        for sha in (self.head, self.merge):
            if endpoint == f"{REPO}/commits/{sha}/check-runs?filter=all&per_page=100":
                checks = list(self.checks(sha))
                return [{"check_runs": checks[:2]}, {"check_runs": checks[2:]}]
            if endpoint == f"{REPO}/commits/{sha}/statuses?per_page=100":
                statuses = [self.commit_status] if sha == self.head else self.extra_merge_statuses
                return [statuses]
        for workflow, run_id in self.run_ids.items():
            run = self.run_payload(workflow)
            if endpoint.startswith(f"{REPO}/actions/workflows/{workflow}/runs?"):
                return [{"workflow_runs": [run] if f"head_sha={self.head}" in endpoint else []}]
            if endpoint == f"{REPO}/actions/runs/{run_id}/jobs?filter=all&per_page=100":
                return [{"jobs": list(self.jobs(workflow))}]
        self.fail(f"Unexpected GitHub API request {endpoint}")

    def blocked(self, label, reason=None):
        self.assertIsNone(EVALUATE(PR, BASE, BOT, submit=self.submit))
        self.submit.assert_not_called()
        self.assertEqual(self.report.call_args.args[0], label)
        if reason:
            self.assertIn(reason, self.report.call_args.args[1])

    def test_eligible_head_and_merge_checks(self):
        self.on_merge.update(WORKFLOWS["ci.yml"])
        self.assertEqual(EVALUATE(PR, BASE, BOT, submit=self.submit), REVISION)
        self.submit.assert_called_once_with(REVISION, BOT)
        self.assertEqual(self.report.call_args.args[0], "Approved")
        self.scope.assert_called_once_with(REPO, BASE, HEAD)

    def test_pending_ci(self):
        self.run_changes["ci.yml"] = {"status": "in_progress", "conclusion": None}
        self.blocked("Pending required checks", "integration")

    def test_failed_checks(self):
        for workflow, check, conclusion in (
            ("ci.yml", "test", "failure"), ("vuln.yml", "govulncheck", "failure"),
            ("ci.yml", "container-scan", "timed_out"), ("ci.yml", "workflow-lint", "cancelled"),
        ):
            with self.subTest(check=check, conclusion=conclusion):
                self.run_changes = {workflow: {"conclusion": conclusion}}
                self.blocked("Blocked required checks", check)

    def test_major_and_high_risk_updates_while_policy_status_is_successful(self):
        def dependency_scope(repo, base, head):
            manifest = "go 1.27.5\n\nrequire (\n\tgithub.com/prometheus/client_golang {}\n)\n"
            POLICY["check_module_updates"](lambda _: manifest.format("v1.25.0"),
                                           lambda _: manifest.format("v2.0.0"), {"go.mod"})

        self.scope.side_effect = dependency_scope
        self.blocked("Rejected by policy", "requires review")
        self.scope.side_effect = lambda *_: POLICY["check_scope"](None, None, {".github/workflows/ci.yml"})
        self.blocked("Rejected by policy", "outside the dependency maintenance scope")

    def test_normal_contributor_or_forged_renovate_login(self):
        for login in ("contributor", "renovate[bot]"):
            with self.subTest(login=login):
                self.pr["user"] = {"id": 9, "type": "User", "login": login}
                self.blocked("Manual review required", "ordinary review path")
                self.scope.assert_not_called()

    def test_forged_renovate_app(self):
        self.pr["performed_via_github_app"] = {"id": 9}
        self.blocked("Rejected by policy", "origin could not be verified")

    def test_manual_classification_even_when_policy_status_succeeded(self):
        self.pr["auto_merge"] = None
        self.blocked("Manual review required", "auto-merge is disabled")

    def test_maintainer_enabled_auto_merge(self):
        self.pr["auto_merge"]["enabled_by"] = {"id": 9, "type": "User"}
        self.blocked("Rejected by policy", "squash auto-merge request could not be verified")

    def test_missing_check(self):
        self.check_changes["integration"] = False
        self.blocked("Pending required checks", "integration is missing")

    def test_unexpected_check_source(self):
        for changes in ({"app": {"id": 12}}, {"check_suite": {"id": 12}}, {"id": 9999}):
            with self.subTest(changes=changes):
                self.check_changes["test"] = changes
                self.blocked("Blocked required checks", "trusted workflow job and revision")

    def test_unexpected_status_source_or_obsolete_run(self):
        for change in ({"creator": {"id": 12, "type": "Bot"}}, {"target_url": f"{RUN_URL}/999"},
                       {"created_at": "2025-01-01T10:00:01Z"}):
            with self.subTest(change=change), patch.dict(self.commit_status, change):
                self.blocked("Blocked required checks", "latest protected policy run")

    def test_unexpected_extra_status(self):
        self.extra_merge_statuses = [{"context": "test", "state": "success"}]
        self.blocked("Blocked required checks", "unexpected commit status")

    def test_unrelated_workflow_run(self):
        self.run_changes["ci.yml"] = {"pull_requests": []}
        self.blocked("Blocked required checks", "inconsistent workflow run metadata")

    def test_head_or_base_moves_during_validation(self):
        for side in ("head", "base"):
            with self.subTest(side=side):
                changed = deepcopy(self.pr)
                changed[side]["sha"] = OTHER
                self.pr_reads.side_effect = [deepcopy(self.pr), changed]
                self.blocked("Superseded revision", "changed during validation")

    def test_main_moves_after_checks(self):
        self.ref.side_effect = [BASE, OTHER]
        self.blocked("Superseded revision", "Protected main moved")

    def test_merge_commit_from_an_old_base(self):
        self.merge_parents = lambda: [OTHER, HEAD]
        self.blocked("Superseded revision", "test merge commit does not match")

    def test_auto_merge_disabled_after_checks(self):
        self.pr_reads.side_effect = [deepcopy(self.pr), self.pr | {"auto_merge": None}]
        self.blocked("Superseded revision", "changed during validation")

    def test_already_approved_or_dismissed_app_review(self):
        self.reviews = [{"user": {"id": BOT}, "commit_id": HEAD, "state": "APPROVED"}]
        self.blocked("Already approved", "exact head")
        self.reviews[0]["state"] = "DISMISSED"
        self.blocked("Manual review required", "dismissed")

    def test_github_review_decision(self):
        for decision, label in (("APPROVED", "Already approved"), ("CHANGES_REQUESTED", "Manual review required")):
            with self.subTest(decision=decision):
                self.decision = decision
                self.blocked(label)

    def test_rebase_requires_current_checks_and_a_new_review(self):
        self.reviews = [{"user": {"id": BOT}, "commit_id": HEAD, "state": "DISMISSED"}]
        self.pr["head"]["sha"] = self.head = OTHER
        self.assertIsNone(EVALUATE(PR, BASE, BOT, REVISION, submit=self.submit))
        self.submit.assert_not_called()
        self.assertEqual(EVALUATE(PR, BASE, BOT, submit=self.submit).head, OTHER)
        self.scope.assert_called_once_with(REPO, BASE, OTHER)

    def test_api_failure_prevents_writes(self):
        self.ref.side_effect = RuntimeError("GitHub API unavailable")
        with self.assertRaises(RuntimeError):
            EVALUATE(PR, BASE, BOT, submit=self.submit)
        self.submit.assert_not_called()
        self.assertEqual(self.report.call_args.args[0], "Evaluation or authentication error")

    def test_misclassified_revision_prevents_writes(self):
        result = POLICY["Classification"](POLICY["Outcome"].AUTO_APPROVABLE, "fixture", PR, OTHER, BASE, True, True)
        with patch.dict(POLICY, {"classify_pull_request": Mock(return_value=result)}), self.assertRaises(ValueError):
            EVALUATE(PR, BASE, BOT, submit=self.submit)
        self.submit.assert_not_called()

    def test_ruleset_drift_prevents_writes(self):
        self.rules[0]["parameters"]["required_status_checks"].pop()
        with self.assertRaisesRegex(ValueError, "active branch rules differ"):
            EVALUATE(PR, BASE, BOT, submit=self.submit)
        self.submit.assert_not_called()

    def test_dry_run_works_without_app_configuration(self):
        self.open_pr_pages.insert(0, [])
        self.env.update(RENOVATE_APPROVAL_MODE="dry-run", RENOVATE_APPROVER_APP_SLUG="", APP_TOKEN="")
        self.assertEqual(RECONCILE("discover"), [])
        self.assertEqual(self.report.call_args.args[0], "Would approve")
        self.submit.assert_not_called()
        self.api.assert_any_call(f"{REPO}/pulls/{PR}")

    def test_manual_dry_run_and_disabled_modes(self):
        self.env.update(MANUAL_DRY_RUN="true", PR_NUMBER=str(PR))
        self.assertEqual(RECONCILE("discover"), [])
        self.assertEqual(self.report.call_args.args[0], "Would approve")
        for mode in ("disabled", "", "Enabled", "invalid"):
            with self.subTest(mode=mode):
                self.api.reset_mock()
                self.env["RENOVATE_APPROVAL_MODE"] = mode
                self.assertEqual(RECONCILE("discover"), [])
                self.assertEqual(RECONCILE("approve"), [])
                self.api.assert_not_called()
        self.submit.assert_not_called()

    def test_live_preflight_and_approval(self):
        discovered = RECONCILE("discover")
        self.assertEqual(discovered, [{"number": PR, "head": HEAD, "base": BASE, "merge": MERGE}])
        self.env["CANDIDATES"] = json.dumps(discovered)
        self.assertEqual(RECONCILE("preflight"), discovered)
        self.submit.assert_not_called()
        RECONCILE("approve")
        self.submit.assert_called_once_with(REVISION, BOT, "fixture-app-token")
        self.assertEqual(self.scope.call_count, 3)

    def test_wrong_app_identity_or_disabled_workflow(self):
        self.env["CANDIDATES"] = json.dumps(RECONCILE("discover"))
        self.env["TOKEN_APP_SLUG"] = "other-app"
        with self.assertRaisesRegex(ValueError, "configured approver"):
            RECONCILE("approve")
        self.env.update(TOKEN_APP_SLUG="exporter-approver", APP_TOKEN="fixture-app-token")
        self.workflow_state = "disabled_manually"
        self.assertEqual(RECONCILE("approve"), [])
        self.assertEqual(self.report.call_args.args[0], "Disabled")
        self.submit.assert_not_called()

    def test_explicit_closed_or_draft_pull_request(self):
        for change in ({"state": "closed"}, {"draft": True}, {"merged": True}):
            with self.subTest(change=change), patch.dict(self.pr, change):
                self.blocked("Ineligible")
        self.scope.assert_not_called()


class SubmitReviewTest(unittest.TestCase):
    def test_review_uses_the_app_token_and_pins_the_head(self):
        review = {"state": "APPROVED", "commit_id": HEAD, "user": {"id": BOT, "type": "Bot"}, "id": 42}
        run = Mock(return_value=subprocess.CompletedProcess([], 0, stdout=json.dumps(review)))
        with patch.object(subprocess, "run", run):
            APPROVAL["submit_review"](REVISION, BOT, "fixture-app-token")
            args, kwargs = run.call_args
            self.assertEqual(args[0], ["gh", "api", f"{REPO}/pulls/{PR}/reviews", "--method", "POST", "--input", "-"])
            self.assertEqual(kwargs["env"]["GH_TOKEN"], "fixture-app-token")
            self.assertEqual(json.loads(kwargs["input"]), {
                "event": "APPROVE", "commit_id": HEAD, "body": APPROVAL["REVIEW_BODY"],
            })
            run.return_value.stdout = json.dumps(review | {"commit_id": OTHER})
            with self.assertRaisesRegex(ValueError, "unexpected state, commit, or App identity"):
                APPROVAL["submit_review"](REVISION, BOT, "fixture-app-token")


if __name__ == "__main__":
    unittest.main()
