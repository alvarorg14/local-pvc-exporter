"""Check dependency alignment in CI and classify Renovate diffs from trusted code."""

from dataclasses import asdict, dataclass
from enum import Enum
import json
import os
from pathlib import Path
import re
import subprocess
import sys

KUBERNETES = {"k8s.io/api", "k8s.io/apimachinery", "k8s.io/client-go"}
PROMETHEUS = "github.com/prometheus/client_golang"
LINT_TOOLS = {"rhysd/actionlint", "koalaman/shellcheck", "golangci/golangci-lint"}
INSTALLER = ".github/scripts/install-tools.sh"
DOCKERFILES = {"Dockerfile", "Dockerfile.goreleaser"}
ALLOWED_FILES = DOCKERFILES | {"go.mod", "go.sum", INSTALLER}

VERSION = r"(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)"
GO_DIRECTIVE = re.compile(rf"^go ({VERSION})$", re.M)
GO_REQUIREMENT = re.compile(r"^(\t)([^\s]+) (v[^\s]+)( // indirect)?$", re.M)
DIGEST = r"sha256:[0-9a-f]{64}"
BUILDER = re.compile(
    rf"^FROM --platform=\$BUILDPLATFORM golang:({VERSION})(-[\w.-]+)?@({DIGEST}) AS builder$", re.M
)
RUNTIME = re.compile(
    rf"^FROM (gcr\.io/distroless/static-debian\d+:nonroot)@({DIGEST})$", re.M
)
APPROVED_RUNTIME = "gcr.io/distroless/static-debian13:nonroot"
TOOL_PIN = re.compile(
    rf"^(\s*# renovate: datasource=github-releases depName=([^\s]+)\n\s*version=)v({VERSION})$",
    re.M,
)
SUM_ENTRY = re.compile(r"[^\s]+ v[^\s]+ h1:[A-Za-z0-9+/]{43}=")
SHA = re.compile(r"[0-9a-f]{40}")
REPOSITORY_ID = 1284806568
RENOVATE_APP_ID = 2740
RENOVATE_BOT_ID = 29139614
GITHUB_WEB_FLOW_ID = 19864447
CHECK = "Renovate merge eligibility"


class Outcome(str, Enum):
    AUTO_APPROVABLE = "AUTO_APPROVABLE"
    MANUAL_REVIEW_REQUIRED = "MANUAL_REVIEW_REQUIRED"
    REJECTED = "REJECTED"


@dataclass(frozen=True)
class Classification:
    outcome: Outcome
    reason: str
    pr_number: int
    head_sha: str
    base_sha: str | None
    trusted_renovate: bool | None
    auto_merge_enabled: bool | None
    evaluation_error: bool = False


@dataclass(frozen=True)
class AutoMergeRequest:
    method: str | None
    actor_id: int | None
    actor_type: str | None

    @property
    def trusted(self):
        return self.method == "squash" and self.actor_id == RENOVATE_BOT_ID and self.actor_type == "Bot"


@dataclass(frozen=True)
class PullRevision:
    number: int
    state: str
    head_sha: str
    base_sha: str
    base_ref: str
    base_repo_id: int
    head_repo_id: int | None
    author_id: int
    author_type: str
    app_id: int | None
    auto_merge: AutoMergeRequest | None

    @property
    def trusted_renovate(self):
        return (
            self.base_ref == "main"
            and self.base_repo_id == self.head_repo_id == REPOSITORY_ID
            and self.author_id == RENOVATE_BOT_ID
            and self.author_type == "Bot"
            and self.app_id in (None, RENOVATE_APP_ID)
        )

    def classify(self, outcome, reason, *, evaluation_error=False):
        return Classification(
            outcome, reason, self.number, self.head_sha, self.base_sha,
            self.trusted_renovate, self.auto_merge is not None,
            evaluation_error,
        )


class ManualReview(Exception):
    """The revision falls outside the automatic merge policy."""


def require(condition, reason):
    if not condition:
        raise ManualReview(reason)


def only_match(pattern, contents, reason):
    matches = list(pattern.finditer(contents))
    require(len(matches) == 1, reason)
    return matches[0]


def modules(contents):
    return {match[2]: (match[3], bool(match[4])) for match in GO_REQUIREMENT.finditer(contents)}


def check_alignment(read_file):
    manifest = read_file("go.mod")
    go_version = only_match(GO_DIRECTIVE, manifest, "Expected one complete Go version in go.mod.")[1]
    requirements = modules(manifest)
    require(KUBERNETES <= requirements.keys(), "Expected all three Kubernetes client modules.")
    require(
        len({requirements[name][0] for name in KUBERNETES}) == 1,
        "Kubernetes client modules must have the same version.",
    )
    dockerfile = read_file("Dockerfile")
    builder = only_match(BUILDER, dockerfile, "Expected a pinned Go builder.")
    require(builder[1] == go_version, "The Go directive and Docker builder must have the same version.")
    runtime_digests = {
        only_match(RUNTIME, read_file(path), "Expected a pinned distroless runtime image.").groups()
        for path in DOCKERFILES
    }
    require(len(runtime_digests) == 1, "The Dockerfiles must use the same distroless runtime digest.")


def version_change(before, after, allow_minor=False):
    if not re.fullmatch(VERSION, before) or not re.fullmatch(VERSION, after):
        return False
    old = tuple(map(int, before.split(".")))
    new = tuple(map(int, after.split(".")))
    return (
        new > old
        and new[0] == old[0]
        and (new[1] == old[1] or (allow_minor and old[0] > 0))
    )


def scrub_manifest(contents):
    contents = GO_DIRECTIVE.sub("go VERSION", contents)
    return GO_REQUIREMENT.sub(r"\1\2 VERSION\4", contents)


def check_sums(before, after, changed_modules):
    old_lines, new_lines = set(before.splitlines()), set(after.splitlines())
    require(
        all(SUM_ENTRY.fullmatch(line) for line in old_lines ^ new_lines),
        "The checksum changes contain an unexpected entry.",
    )
    old_sums = dict(line.rsplit(" ", 1) for line in old_lines)
    new_sums = dict(line.rsplit(" ", 1) for line in new_lines)
    require(len(new_sums) == len(after.splitlines()), "Duplicate Go checksums require review.")
    require(
        all(old_sums[key] == new_sums[key] for key in old_sums.keys() & new_sums.keys()),
        "An existing Go module checksum was replaced.",
    )
    require(
        all(line.split()[0] in changed_modules for line in old_lines ^ new_lines),
        "Unrelated changes to go.sum require review.",
    )


def check_module_updates(before, after, files):
    old_manifest, new_manifest = before("go.mod"), after("go.mod")
    require(scrub_manifest(old_manifest) == scrub_manifest(new_manifest), "Unexpected go.mod changes.")
    require(GO_DIRECTIVE.search(old_manifest)[1] == GO_DIRECTIVE.search(new_manifest)[1], "Go version changed.")
    old_modules, new_modules = modules(old_manifest), modules(new_manifest)
    changes = {name for name in old_modules if old_modules[name] != new_modules[name]}
    direct = {name for name in changes if not old_modules[name][1]}
    require(
        direct == KUBERNETES or (len(direct) == 1 and not direct & KUBERNETES),
        "Expected one direct module update or the complete Kubernetes client group.",
    )
    require(len(changes - direct) <= 5, "Large transitive updates require review.")
    for name in changes:
        require(
            version_change(
                old_modules[name][0][1:], new_modules[name][0][1:], allow_minor=name == PROMETHEUS
            ),
            "An incompatible or unclassified Go version change requires review.",
        )
    if "go.sum" in files:
        check_sums(before("go.sum"), after("go.sum"), changes)


def check_image_updates(before, after, files):
    old_docker, new_docker = before("Dockerfile"), after("Dockerfile")
    old_builder, new_builder = BUILDER.search(old_docker), BUILDER.search(new_docker)
    if "Dockerfile.goreleaser" not in files:
        require(old_builder[2] == new_builder[2] == "-alpine", "Go builder distribution change requires review.")
    if files == {"go.mod", "Dockerfile"}:
        require(
            GO_DIRECTIVE.sub("go VERSION", before("go.mod")) == GO_DIRECTIVE.sub("go VERSION", after("go.mod"))
            and version_change(old_builder[1], new_builder[1])
            and old_builder[3] != new_builder[3]
            and BUILDER.sub("BUILDER", old_docker) == BUILDER.sub("BUILDER", new_docker),
            "Only coordinated Go patch and builder pin changes qualify.",
        )
    elif files == {"Dockerfile"}:
        require(
            old_builder[1] == new_builder[1]
            and old_builder[3] != new_builder[3]
            and BUILDER.sub("BUILDER", old_docker) == BUILDER.sub("BUILDER", new_docker),
            "Only the digest of the existing Go builder tag may change.",
        )
    else:
        require(
            files == DOCKERFILES
            and RUNTIME.search(old_docker)[1] == RUNTIME.search(new_docker)[1] == APPROVED_RUNTIME
            and RUNTIME.search(old_docker)[2] != RUNTIME.search(new_docker)[2]
            and all(RUNTIME.sub("RUNTIME", before(path)) == RUNTIME.sub("RUNTIME", after(path)) for path in files),
            "Only coordinated digest changes to the existing distroless runtime qualify.",
        )


def check_lint_update(before, after):
    old, new = before(INSTALLER), after(INSTALLER)
    require(TOOL_PIN.sub(r"\1VERSION", old) == TOOL_PIN.sub(r"\1VERSION", new), "Unexpected CI script edits.")
    old_pins = {match[2]: match[3] for match in TOOL_PIN.finditer(old)}
    new_pins = {match[2]: match[3] for match in TOOL_PIN.finditer(new)}
    changes = {name for name in old_pins if old_pins[name] != new_pins[name]}
    require(len(changes) == 1 and changes <= LINT_TOOLS, "Only one approved lint tool pin may change.")
    name = changes.pop()
    require(
        version_change(old_pins[name], new_pins[name], allow_minor=name != "koalaman/shellcheck"),
        "Lint tool version change requires review.",
    )


def check_scope(before, after, files):
    require(files and files <= ALLOWED_FILES, "Files outside the dependency maintenance scope changed.")
    check_alignment(before)
    check_alignment(after)
    if files == {INSTALLER}:
        check_lint_update(before, after)
    elif files & DOCKERFILES:
        check_image_updates(before, after, files)
    else:
        require(files in ({"go.mod"}, {"go.mod", "go.sum"}), "Unexpected file group for a module update.")
        check_module_updates(before, after, files)


def command(*args):
    return subprocess.check_output(args, timeout=90).decode("utf-8")


def api(endpoint, *args):
    return json.loads(command("gh", "api", endpoint, *args))


def commit_sha(value):
    if not isinstance(value, str) or not SHA.fullmatch(value):
        raise ValueError("Invalid GitHub commit SHA.")
    return value


def github_id(value):
    if type(value) is not int or value <= 0:
        raise ValueError("Invalid GitHub numeric ID.")
    return value


def current_head(pr, event_head):
    state = pr["state"]
    if state not in ("open", "closed"):
        raise ValueError("Invalid GitHub pull request state.")
    return state == "open" and commit_sha(pr["head"]["sha"]) == event_head


def read_auto_merge(request):
    if request is None:
        return None
    if not isinstance(request, dict):
        raise ValueError("Invalid GitHub auto-merge metadata.")
    actor = request.get("enabled_by")
    actor = actor if isinstance(actor, dict) else {}
    actor_id, actor_type = actor.get("id"), actor.get("type")
    method = request.get("merge_method")
    return AutoMergeRequest(
        method if isinstance(method, str) else None,
        actor_id if type(actor_id) is int else None,
        actor_type if isinstance(actor_type, str) else None,
    )


def read_revision(pr, number):
    if github_id(pr["number"]) != number:
        raise ValueError("GitHub returned a different pull request number.")
    base, head, author = pr["base"], pr["head"], pr["user"]
    head_repo, app = head["repo"], pr.get("performed_via_github_app")
    if not isinstance(base["ref"], str) or not isinstance(author["type"], str):
        raise ValueError("Invalid GitHub pull request metadata.")
    return PullRevision(
        number, pr["state"], commit_sha(head["sha"]), commit_sha(base["sha"]), base["ref"],
        github_id(base["repo"]["id"]), None if head_repo is None else github_id(head_repo["id"]),
        github_id(author["id"]), author["type"], None if app is None else github_id(app["id"]),
        read_auto_merge(pr["auto_merge"]),
    )


def check_revision(repo, base, head):
    commit = api(f"{repo}/commits/{head}")
    if commit_sha(commit["sha"]) != head:
        raise ValueError("GitHub returned a different head commit.")
    if not isinstance(commit["parents"], list):
        raise ValueError("Invalid GitHub commit ancestry.")
    require(
        [commit_sha(parent["sha"]) for parent in commit["parents"]] == [base],
        "Expected a single Renovate commit on the current base.",
    )
    verification = commit["commit"]["verification"]
    if type(verification["verified"]) is not bool:
        raise ValueError("Invalid GitHub commit verification.")
    author, committer = commit["author"], commit["committer"]
    require(
        author is not None
        and github_id(author["id"]) == RENOVATE_BOT_ID
        and author["type"] == "Bot"
        and committer is not None
        and github_id(committer["id"]) == GITHUB_WEB_FLOW_ID
        and committer["login"] == "web-flow"
        and verification["verified"] is True
        and verification["reason"] == "valid",
        "Expected a GitHub-verified commit from the installed Renovate App.",
    )
    # Fetch both revisions as data. The live base can be newer than the checkout.
    command("git", "fetch", "--no-tags", "--no-recurse-submodules", "--depth=1", "origin", base, head)
    diff = command("git", "diff", "--raw", "--no-renames", "--no-ext-diff", "--ignore-submodules=none", "-z", base, head)
    entries = diff.removesuffix("\0").split("\0") if diff else []
    files = set()
    for metadata, path in zip(entries[::2], entries[1::2], strict=True):
        old_mode, new_mode, _, _, status = metadata.split()
        require((old_mode, new_mode, status) == (":100644", "100644", "M"), "Unexpected file operation.")
        files.add(path)
    check_scope(
        lambda path: command("git", "cat-file", "blob", f"{base}:{path}"),
        lambda path: command("git", "cat-file", "blob", f"{head}:{path}"),
        files,
    )


def classify_pull_request(repo, revision):
    """Classify a validated GitHub snapshot without publishing a status."""
    if revision.state != "open" or revision.base_repo_id != REPOSITORY_ID or revision.base_ref != "main":
        return revision.classify(
            Outcome.REJECTED, "Expected an open pull request targeting the protected repository and branch.",
            evaluation_error=True,
        )
    enabled = revision.auto_merge is not None
    if not revision.trusted_renovate:
        if enabled and revision.author_id == RENOVATE_BOT_ID:
            return revision.classify(Outcome.REJECTED, "The Renovate pull request origin could not be verified.")
        return revision.classify(Outcome.MANUAL_REVIEW_REQUIRED, "The pull request follows the ordinary review path.")
    if enabled and not revision.auto_merge.trusted:
        return revision.classify(Outcome.REJECTED, "A Renovate squash auto-merge request could not be verified.")
    try:
        check_revision(repo, revision.base_sha, revision.head_sha)
    except ManualReview as err:
        outcome = Outcome.REJECTED if enabled else Outcome.MANUAL_REVIEW_REQUIRED
        return revision.classify(outcome, str(err))
    except Exception as err:
        return revision.classify(Outcome.REJECTED, f"{type(err).__name__}: {err}", evaluation_error=True)
    if not enabled:
        return revision.classify(Outcome.MANUAL_REVIEW_REQUIRED, "Native GitHub auto-merge is disabled.")
    return revision.classify(Outcome.AUTO_APPROVABLE, "Verified the Renovate revision, scope, and auto-merge intent.")


def final_status(result):
    if result.evaluation_error:
        return "error", "Policy evaluation failed. See the workflow log and rerun after resolving the error"
    return {
        Outcome.AUTO_APPROVABLE: ("success", "Renovate scope and intent verified. Required checks and review still apply"),
        Outcome.MANUAL_REVIEW_REQUIRED: ("success", "Manual review required by the active branch ruleset"),
        Outcome.REJECTED: ("failure", "Disable auto-merge and review this revision manually. See the workflow log"),
    }[result.outcome]


def evaluate_pull_request():
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text())
    number = github_id(event["number"])
    head = commit_sha(event["pull_request"]["head"]["sha"])
    repository = os.environ["GITHUB_REPOSITORY"]
    repo = f"repos/{repository}"
    endpoint = f"{repo}/pulls/{number}"
    run_url = f"{os.environ['GITHUB_SERVER_URL']}/{repository}/actions/runs/{os.environ['GITHUB_RUN_ID']}"

    def report(state, description):
        api(f"{repo}/statuses/{head}", "--method", "POST", "-f", f"state={state}",
            "-f", f"context={CHECK}", "-f", f"description={description}", "-f", f"target_url={run_url}")

    revision = None
    try:
        pr = api(endpoint)
        if not current_head(pr, head):
            print(f"Skipping PR #{number}: closed or superseded event head {head}.")
            return
        report("pending", "Checking the pull request revision from the protected base")
        for _ in range(2):
            revision = read_revision(pr, number)
            result = classify_pull_request(repo, revision)
            pr = api(endpoint)
            if not current_head(pr, head):
                print(f"Discarding PR #{number} evaluation: closed or superseded head {head}.")
                return
            if read_revision(pr, number) == revision:
                report(*final_status(result))
                break
            print(f"PR #{number} changed during evaluation of {head}. Discarding that result.")
        else:
            raise RuntimeError("The pull request kept changing during evaluation. Rerun the policy check.")
    except Exception as err:
        result = Classification(
            Outcome.REJECTED, f"{type(err).__name__}: {err}", number, head,
            revision.base_sha if revision else None,
            revision.trusted_renovate if revision else None,
            revision.auto_merge is not None if revision else None,
            evaluation_error=True,
        )
        print(json.dumps(asdict(result)), flush=True)
        report(*final_status(result))
        return result
    print(json.dumps(asdict(result)), flush=True)
    return result


if __name__ == "__main__":
    if sys.argv[1:] == ["alignment"]:
        try:
            check_alignment(lambda path: Path(path).read_text())
        except ManualReview as err:
            sys.exit(str(err))
    elif not sys.argv[1:]:
        result = evaluate_pull_request()
        if result is not None and result.evaluation_error:
            sys.exit(1)
    else:
        sys.exit("Usage: dependency-policy.py [alignment]")
