"""Check dependency alignment in CI and classify Renovate diffs from trusted code."""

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
CHECK = "Renovate merge eligibility"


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
            and BUILDER.sub("BUILDER", old_docker) == BUILDER.sub("BUILDER", new_docker),
            "Only the digest of the existing Go builder tag may change.",
        )
    else:
        require(
            files == DOCKERFILES
            and RUNTIME.search(old_docker)[1] == RUNTIME.search(new_docker)[1] == APPROVED_RUNTIME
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
        require("go.mod" in files, "Standalone go.sum changes require review.")
        check_module_updates(before, after, files)


def command(*args):
    return subprocess.check_output(args, text=True, timeout=90)


def api(endpoint, *args):
    return json.loads(command("gh", "api", endpoint, *args))


def trusted_pull(pr):
    author = pr["user"]
    app = pr.get("performed_via_github_app")
    return (
        pr["base"]["ref"] == "main"
        and pr["base"]["repo"]["id"] == REPOSITORY_ID
        and (pr["head"]["repo"] or {}).get("id") == REPOSITORY_ID
        and author["id"] == RENOVATE_BOT_ID
        and author["type"] == "Bot"
        and (app is None or app["id"] == RENOVATE_APP_ID)
    )


def check_revision(repo, base, head):
    commit = api(f"{repo}/commits/{head}")
    require(
        [parent["sha"] for parent in commit["parents"]] == [base],
        "Expected a single Renovate commit on the current base.",
    )
    require(
        (commit["author"] or {}).get("id") == RENOVATE_BOT_ID
        and (commit["committer"] or {}).get("login") == "web-flow"
        and commit["commit"]["verification"]["verified"],
        "Expected a GitHub-verified commit from the installed Renovate App.",
    )
    # Fetch objects for inspection only. The checkout and all executed code remain on the base.
    command("git", "fetch", "--no-tags", "--no-recurse-submodules", "--depth=1", "origin", head)
    diff = command("git", "diff", "--raw", "--no-renames", "-z", base, head).rstrip("\0").split("\0")
    files = set()
    for metadata, path in zip(diff[::2], diff[1::2], strict=True):
        old_mode, new_mode, _, _, status = metadata.split()
        require((old_mode, new_mode, status) == (":100644", "100644", "M"), "Unexpected file operation.")
        files.add(path)
    check_scope(
        lambda path: command("git", "show", f"{base}:{path}"),
        lambda path: command("git", "show", f"{head}:{path}"),
        files,
    )


def evaluate_pull_request():
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text())
    repo = f"repos/{os.environ['GITHUB_REPOSITORY']}"
    endpoint = f"{repo}/pulls/{int(event['number'])}"
    pr = api(endpoint)
    head, base = pr["head"]["sha"], pr["base"]["sha"]
    if pr["state"] != "open" or head != event["pull_request"]["head"]["sha"]:
        return
    if not (SHA.fullmatch(head) and SHA.fullmatch(base)):
        raise ValueError("Invalid GitHub commit SHA")

    run_url = f"{os.environ['GITHUB_SERVER_URL']}/{os.environ['GITHUB_REPOSITORY']}/actions/runs/{os.environ['GITHUB_RUN_ID']}"

    def report(state, description):
        api(f"{repo}/statuses/{head}", "--method", "POST", "-f", f"state={state}",
            "-f", f"context={CHECK}", "-f", f"description={description}", "-f", f"target_url={run_url}")

    report("pending", "Checking the pull request revision from the protected base")
    trusted = trusted_pull(pr)
    reason = "The pull request was not opened by the installed Renovate App in this repository."
    if trusted:
        try:
            require(base == event["pull_request"]["base"]["sha"], "The base changed. Rebase before auto-merge.")
            check_revision(repo, base, head)
            reason = ""
        except ManualReview as err:
            reason = str(err)

    current = api(endpoint)
    if current["state"] != "open" or current["head"]["sha"] != head:
        return
    if current["base"]["sha"] != base:
        reason = "The base changed. Rebase before auto-merge."
    if reason:
        print(f"Manual review required for {head}. {reason}")
        if trusted and current["auto_merge"]:
            report("failure", "Disable auto-merge and review this revision manually")
            return
        report("success", "Manual review required by the active branch ruleset")
    else:
        print(f"Dependency changes on {head} match the permitted scope.")
        report("success", "Dependency scope verified. Required checks and approval still apply")


if __name__ == "__main__":
    if sys.argv[1:] == ["alignment"]:
        try:
            check_alignment(lambda path: Path(path).read_text())
        except ManualReview as err:
            sys.exit(str(err))
    elif not sys.argv[1:]:
        evaluate_pull_request()
    else:
        sys.exit("Usage: dependency-policy.py [alignment]")
