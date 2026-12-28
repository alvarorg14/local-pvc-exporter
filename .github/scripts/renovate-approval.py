"""Reconcile Renovate reviews using the policy and APIs on protected main."""

from dataclasses import asdict, dataclass
from datetime import datetime
from html import escape
import json
import os
from pathlib import Path
import re
import runpy
import subprocess
import sys

POLICY = runpy.run_path(str(Path(__file__).with_name("dependency-policy.py")))
api = POLICY["api"]
command = POLICY["command"]
commit_sha = POLICY["commit_sha"]
github_id = POLICY["github_id"]
REPOSITORY_ID = POLICY["REPOSITORY_ID"]
POLICY_CHECK = POLICY["CHECK"]

REPOSITORY = "alvarorg14/local-pvc-exporter"
REPO = f"repos/{REPOSITORY}"
ACTIONS_APP_ID = 15368
ACTIONS_BOT_ID = 41898282
WORKFLOWS = {
    "pr-policy.yml": ("Check labels",),
    "ci.yml": ("test", "integration", "lint", "helm", "goreleaser", "container-scan", "workflow-lint"),
    "vuln.yml": ("govulncheck",),
    "renovate-policy.yml": (POLICY_CHECK,),
}
REQUIRED_CHECKS = {name for checks in WORKFLOWS.values() for name in checks}
RUN_URL = f"https://github.com/{REPOSITORY}/actions/runs"
REVIEW_BODY = (
    "Automatically approved by the local-pvc-exporter dependency maintenance policy. "
    "The Renovate identity, dependency scope, commit integrity, auto-merge intent, "
    "and required CI and security checks have been validated."
)
REVIEW_QUERY = """
query($owner: String!, $repo: String!, $number: Int!) {
  repository(owner: $owner, name: $repo) {
    databaseId
    pullRequest(number: $number) { state isDraft headRefOid baseRefOid reviewDecision }
  }
}
"""


class Blocked(Exception):
    def __init__(self, label, reason):
        super().__init__(reason)
        self.label = label


@dataclass(frozen=True)
class Candidate:
    number: int
    head: str
    base: str
    merge: str

    @property
    def shas(self):
        return (self.head, self.merge)

    @classmethod
    def from_output(cls, value):
        return cls(github_id(value["number"]), commit_sha(value["head"]),
                   commit_sha(value["base"]), commit_sha(value["merge"]))


def pages(endpoint, key=None):
    query = f".{key}[]" if key else ".[]"
    response = command("gh", "api", endpoint, "--paginate", "--jq", query)
    for line in response.splitlines():
        item = json.loads(line)
        if not isinstance(item, dict):
            raise ValueError("Invalid paginated GitHub API response.")
        yield item


def report(label, reason, *, number=None, head=None, base=None):
    entry = dict(result=label, reason=reason, pr=number, head=head, base=base)
    print(json.dumps(entry), flush=True)
    summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if summary:
        with Path(summary).open("a") as output:
            subject = f"PR #{number} · " if number else ""
            revision = f" (head `{head}`, base `{base}`)" if head and base else ""
            message = escape(" ".join(reason.split())).replace("`", "&#96;")
            output.write(f"- {subject}**{label}**{revision}. {message}\n")


def mode():
    configured = os.environ.get("RENOVATE_APPROVAL_MODE", "")
    if configured in ("dry-run", "enabled") and os.environ.get("MANUAL_DRY_RUN") == "true":
        return "dry-run"
    return configured if configured in ("dry-run", "enabled") else "disabled"


def require_current_main(trusted):
    ref = api(f"{REPO}/git/ref/heads/main")
    if ref["ref"] != "refs/heads/main" or ref["object"]["type"] != "commit":
        raise ValueError("GitHub returned an unexpected protected branch ref.")
    if commit_sha(ref["object"]["sha"]) != trusted:
        raise Blocked("Superseded revision", "Protected main moved. Start a new workflow run on the current revision.")


def validate_rules():
    required = set()
    for rule in pages(f"{REPO}/rules/branches/main?per_page=100"):
        if rule["type"] == "required_status_checks":
            parameters = rule["parameters"]
            if parameters["strict_required_status_checks_policy"] is not True:
                raise ValueError("The active required status check rules must enforce strict branch synchronization.")
            required.update((entry["context"], entry.get("integration_id"))
                            for entry in parameters["required_status_checks"])
    if required != {(name, ACTIONS_APP_ID) for name in REQUIRED_CHECKS}:
        raise ValueError("The active branch rules differ from the expected required checks or integration.")


def read_pull(number):
    pr = api(f"{REPO}/pulls/{number}")
    revision = POLICY["read_revision"](pr, number)
    if revision.state not in ("open", "closed") or type(pr["draft"]) is not bool:
        raise ValueError("Invalid GitHub pull request state.")
    return pr, revision


def latest_run(workflow, candidate):
    policy = workflow == "renovate-policy.yml"
    event = "pull_request_target" if policy else "pull_request"
    shas = (candidate.head,) if policy else candidate.shas
    runs = [run for sha in shas for run in pages(
        f"{REPO}/actions/workflows/{workflow}/runs?event={event}&head_sha={sha}&per_page=100",
        "workflow_runs",
    )]
    if not runs:
        return None
    run = max(runs, key=lambda row: github_id(row["id"]))
    matches_pr = any(
        pr["number"] == candidate.number
        and pr["head"]["sha"] == candidate.head and pr["base"]["sha"] == candidate.base
        and pr["base"]["ref"] == "main"
        and pr["head"]["repo"]["id"] == pr["base"]["repo"]["id"] == REPOSITORY_ID
        for pr in run["pull_requests"]
    )
    if (run["path"] != f".github/workflows/{workflow}" or run["event"] != event
            or run["head_sha"] not in shas
            or run["repository"]["id"] != REPOSITORY_ID or run["head_repository"]["id"] != REPOSITORY_ID
            or not matches_pr):
        raise Blocked("Blocked required checks", f"{workflow} has inconsistent workflow run metadata.")
    return run


def latest_jobs(run, candidate, names):
    run_id = github_id(run["id"])
    attempt = github_id(run["run_attempt"])
    jobs = {}
    for job in pages(f"{REPO}/actions/runs/{run_id}/jobs?filter=all&per_page=100", "jobs"):
        name = job["name"]
        if name not in names:
            continue
        job_id = github_id(job["id"])
        job_attempt = github_id(job["run_attempt"])
        if (job["run_id"] != run_id or job["head_sha"] not in candidate.shas or job_attempt > attempt
                or job["check_run_url"] != f"https://api.github.com/{REPO}/check-runs/{job_id}"):
            raise Blocked("Blocked required checks", f"{name} has inconsistent job metadata.")
        rank = (job_attempt, job_id)
        if name not in jobs or rank > jobs[name][0]:
            jobs[name] = (rank, job)
    return {name: job for name, (_, job) in jobs.items()}


def collect_checks(candidate):
    checks, statuses = {}, {}
    for sha in candidate.shas:
        for check in pages(f"{REPO}/commits/{sha}/check-runs?filter=all&per_page=100", "check_runs"):
            name = check["name"]
            if name in REQUIRED_CHECKS:
                key = (sha, name)
                check_id = github_id(check["id"])
                if key not in checks or check_id > checks[key]["id"]:
                    checks[key] = check
        for status in pages(f"{REPO}/commits/{sha}/statuses?per_page=100"):
            if status["context"] in REQUIRED_CHECKS:
                # GitHub orders statuses newest first.
                statuses.setdefault((sha, status["context"]), status)
    return checks, statuses


def check_status(run, candidate, checks, statuses):
    if any((sha, POLICY_CHECK) in checks for sha in candidate.shas) or (candidate.merge, POLICY_CHECK) in statuses:
        return "Blocked required checks", f"{POLICY_CHECK} has an unexpected check or merge commit status."
    status = statuses.get((candidate.head, POLICY_CHECK))
    if status is None or status["state"] == "pending":
        return "Pending required checks", f"{POLICY_CHECK} is missing or pending."
    if (status["creator"]["id"] != ACTIONS_BOT_ID or status["creator"]["type"] != "Bot"
            or status["target_url"] != f"{RUN_URL}/{run['id']}"
            or datetime.fromisoformat(status["created_at"]) < datetime.fromisoformat(run["run_started_at"])):
        return "Blocked required checks", f"{POLICY_CHECK} does not match the latest protected policy run."
    if status["state"] != "success":
        return "Blocked required checks", f"{POLICY_CHECK} did not succeed."
    return None


def check_job(name, job, run, candidate, checks, statuses):
    if any((sha, name) in statuses for sha in candidate.shas):
        return "Blocked required checks", f"{name} also has an unexpected commit status."
    matches = [(sha, checks[sha, name]) for sha in candidate.shas if (sha, name) in checks]
    if not matches or job is None:
        return "Pending required checks", f"{name} is missing."
    for sha, check in matches:
        if (check["head_sha"] != sha or check["app"]["id"] != ACTIONS_APP_ID
                or check["check_suite"]["id"] != run["check_suite_id"] or check["id"] != job["id"]):
            return "Blocked required checks", f"{name} does not match the trusted workflow job and revision."
        if check["status"] != "completed" or job["status"] != "completed":
            return "Pending required checks", f"{name} is still running."
        if check["conclusion"] != "success" or job["conclusion"] != "success":
            return "Blocked required checks", f"{name} did not succeed."
    return None


def validate_checks(candidate):
    checks, statuses = collect_checks(candidate)
    failures = []
    for workflow, names in WORKFLOWS.items():
        run = latest_run(workflow, candidate)
        if run is None or run["status"] != "completed":
            failures.append(("Pending required checks", f"{', '.join(names)} have no completed current run."))
            continue
        if run["conclusion"] != "success":
            failures.append(("Blocked required checks", f"{', '.join(names)} are blocked by {workflow} ({run['conclusion']})."))
            continue
        if names == (POLICY_CHECK,):
            results = [check_status(run, candidate, checks, statuses)]
        else:
            jobs = latest_jobs(run, candidate, names)
            results = [check_job(name, jobs.get(name), run, candidate, checks, statuses) for name in names]
        failures.extend(result for result in results if result)
    if failures:
        label = "Pending required checks"
        if any(result == "Blocked required checks" for result, _ in failures):
            label = "Blocked required checks"
        raise Blocked(label, " ".join(reason for _, reason in failures))


def app_bot_id(slug):
    if not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,62}", slug):
        raise ValueError("Configure a valid RENOVATE_APPROVER_APP_SLUG.")
    login = f"{slug}[bot]"
    user = api(f"users/{slug}%5Bbot%5D")
    if user["type"] != "Bot" or user["login"] != login or user["id"] in (ACTIONS_BOT_ID, POLICY["RENOVATE_BOT_ID"]):
        raise ValueError("GitHub did not return the configured approver App bot.")
    return github_id(user["id"])


def validate_reviews(candidate, bot_id):
    owner, repo = REPOSITORY.split("/")
    response = api("graphql", "-f", f"query={REVIEW_QUERY}", "-f", f"owner={owner}", "-f", f"repo={repo}",
                   "-F", f"number={candidate.number}")
    repository = response["data"]["repository"]
    if response.get("errors") or repository["databaseId"] != REPOSITORY_ID:
        raise ValueError("GitHub did not return the expected review decision.")
    pull = repository["pullRequest"]
    if (pull["state"] != "OPEN" or pull["isDraft"] is not False
            or (pull["headRefOid"], pull["baseRefOid"]) != (candidate.head, candidate.base)):
        raise Blocked("Superseded revision", "The pull request changed while reviewing its approval state.")
    decision = pull["reviewDecision"]
    if decision == "CHANGES_REQUESTED":
        raise Blocked("Manual review required", "GitHub reports an unresolved changes-requested review.")
    if decision == "APPROVED":
        raise Blocked("Already approved", "GitHub reports that the approving review requirement is satisfied.")
    if decision != "REVIEW_REQUIRED":
        raise ValueError("GitHub returned an unknown review decision.")
    if bot_id is None:
        return
    app_reviews = {
        review["state"] for review in pages(f"{REPO}/pulls/{candidate.number}/reviews?per_page=100")
        if review["user"] and review["user"]["id"] == bot_id and review["commit_id"] == candidate.head
    }
    if "DISMISSED" in app_reviews:
        raise Blocked("Manual review required", "The App review for this head was dismissed.")
    if "APPROVED" in app_reviews:
        raise Blocked("Already approved", "The App has approved this exact head.")


def evaluate(number, trusted, bot_id, expected=None, *, submit=None):
    revision = None
    result = None
    try:
        pr, revision = read_pull(number)
        if expected and (revision.head_sha, revision.base_sha, pr["merge_commit_sha"]) != (
            expected.head, expected.base, expected.merge,
        ):
            raise Blocked("Superseded revision", "The head, base, or test merge commit changed since evaluation.")
        if revision.state != "open" or pr["draft"] or pr["merged"] is not False:
            raise Blocked("Ineligible", "The pull request is closed, merged, or a draft.")
        if revision.base_ref != "main" or revision.base_repo_id != REPOSITORY_ID:
            raise Blocked("Ineligible", "The pull request targets a different repository or branch.")
        require_current_main(trusted)
        if revision.base_sha != trusted:
            raise Blocked("Superseded revision", "The pull request base differs from protected main.")
        result = POLICY["classify_pull_request"](REPO, revision)
        if (result.pr_number != number or (result.head_sha, result.base_sha) != (revision.head_sha, revision.base_sha)
                or result.evaluation_error):
            raise ValueError(f"Classification failed or describes another revision. {result.reason}")
        outcome = POLICY["Outcome"]
        if result.outcome is outcome.REJECTED:
            raise Blocked("Rejected by policy", result.reason)
        if result.outcome is outcome.MANUAL_REVIEW_REQUIRED:
            raise Blocked("Manual review required", result.reason)
        if (result.outcome is not outcome.AUTO_APPROVABLE or not revision.trusted_renovate
                or revision.auto_merge is None or not revision.auto_merge.trusted):
            raise ValueError("Invalid automatic approval classification or auto-merge intent.")
        if pr["mergeable"] is not True or pr["merge_commit_sha"] is None:
            raise Blocked("Pending required checks", "GitHub has no current mergeable test commit.")
        candidate = Candidate(number, revision.head_sha, revision.base_sha, commit_sha(pr["merge_commit_sha"]))
        merge = api(f"{REPO}/git/commits/{candidate.merge}")
        if (merge["sha"] != candidate.merge or [parent["sha"] for parent in merge["parents"]]
                != [candidate.base, candidate.head]):
            raise Blocked("Superseded revision", "The test merge commit does not match the current base and head.")
        if submit:
            validate_rules()
        validate_checks(candidate)
        validate_reviews(candidate, bot_id)
        latest, latest_revision = read_pull(number)
        if (latest_revision != revision or latest["draft"] or latest["merged"] is not False
                or latest["mergeable"] is not True or latest["merge_commit_sha"] != candidate.merge):
            raise Blocked("Superseded revision", "The pull request changed during validation.")
        if submit and (mode() != "enabled" or api(f"{REPO}/actions/workflows/renovate-approval.yml")["state"] != "active"):
            raise Blocked("Disabled", "Live approval is no longer enabled for this run.")
        require_current_main(trusted)
        if submit:
            submit(candidate, bot_id)
        label = "Approved" if submit else "Would approve" if mode() == "dry-run" else "Eligible"
        report(label, f"AUTO_APPROVABLE. {result.reason}", number=number, head=candidate.head, base=candidate.base)
        return candidate
    except Blocked as error:
        reason = str(error)
        if result is not None and result.outcome is POLICY["Outcome"].AUTO_APPROVABLE:
            reason = f"AUTO_APPROVABLE. {result.reason} {reason}"
        report(error.label, reason, number=number,
               head=revision.head_sha if revision else None, base=revision.base_sha if revision else None)
        return None
    except Exception as error:
        report("Evaluation or authentication error", f"{type(error).__name__}: {error}", number=number,
               head=revision.head_sha if revision else None, base=revision.base_sha if revision else None)
        raise


def submit_review(candidate, bot_id, token):
    try:
        response = subprocess.run(
            ["gh", "api", f"{REPO}/pulls/{candidate.number}/reviews", "--method", "POST", "--input", "-"],
            env=dict(os.environ, GH_TOKEN=token), input=json.dumps({
                "event": "APPROVE", "commit_id": candidate.head, "body": REVIEW_BODY,
            }), text=True, capture_output=True, check=True, timeout=30,
        )
    except (subprocess.SubprocessError, OSError):
        raise RuntimeError("GitHub App review submission failed or its response was lost. Reconcile before retrying.") from None
    review = json.loads(response.stdout)
    if (review["state"] != "APPROVED" or review["commit_id"] != candidate.head
            or review["user"]["id"] != bot_id or review["user"]["type"] != "Bot"):
        raise ValueError("GitHub returned a review with an unexpected state, commit, or App identity.")
    github_id(review["id"])


def reconcile(phase):
    token = os.environ.pop("APP_TOKEN", "") if phase == "approve" else ""
    approval_mode = mode()
    if approval_mode == "disabled" or (phase != "discover" and approval_mode != "enabled"):
        report("Disabled", "The approval mode is disabled, missing, invalid, or disallows this phase.")
        return []
    if (os.environ["GITHUB_REPOSITORY"] != REPOSITORY or os.environ["GITHUB_REF"] != "refs/heads/main"
            or command("git", "rev-parse", "HEAD").strip() != os.environ["GITHUB_SHA"]):
        raise ValueError("The workflow must use the protected main workflow revision.")
    trusted = commit_sha(os.environ["GITHUB_SHA"])
    require_current_main(trusted)
    if phase == "preflight" and api(f"{REPO}/actions/workflows/renovate-approval.yml")["state"] != "active":
        raise Blocked("Disabled", "The approval workflow is inactive.")
    validate_rules()
    slug = os.environ.get("RENOVATE_APPROVER_APP_SLUG", "")
    bot_id = app_bot_id(slug) if slug or approval_mode == "enabled" else None
    submit = None
    if phase == "approve":
        if not token or os.environ.get("TOKEN_APP_SLUG") != slug:
            raise ValueError("The App token could not be authenticated as the configured approver.")

        def submit(candidate, reviewer):
            submit_review(candidate, reviewer, token)

    if phase == "discover":
        requested = os.environ.get("PR_NUMBER", "")
        if requested and not re.fullmatch(r"[1-9][0-9]{0,9}", requested):
            raise ValueError("Enter a positive pull request number.")
        numbers = [int(requested)] if requested else list(dict.fromkeys(
            github_id(pr["number"]) for pr in pages(f"{REPO}/pulls?state=open&base=main&per_page=100")
        ))
        candidates = [evaluate(number, trusted, bot_id) for number in numbers]
        if not numbers:
            report("No candidates", "No open pull requests target main.")
    else:
        expected = [Candidate.from_output(item) for item in json.loads(os.environ["CANDIDATES"])]
        candidates = [evaluate(item.number, trusted, bot_id, item, submit=submit) for item in expected]
    return [asdict(candidate) for candidate in candidates if candidate and approval_mode == "enabled"]


def main(phase):
    try:
        output = reconcile(phase)
        if phase != "approve":
            with Path(os.environ["GITHUB_OUTPUT"]).open("a") as destination:
                destination.write(f"candidates={json.dumps(output, separators=(',', ':'))}\n")
    except Blocked as error:
        report(error.label, str(error))
    except Exception as error:
        report("Evaluation or authentication error", f"{type(error).__name__}: {error}")
        return 1
    return 0


if __name__ == "__main__":
    if len(sys.argv) != 2 or sys.argv[1] not in ("discover", "preflight", "approve"):
        sys.exit("Usage: renovate-approval.py discover|preflight|approve")
    sys.exit(main(sys.argv[1]))
