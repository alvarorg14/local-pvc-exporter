"""Exercise the packaged monitoring assets against two real exporter pods."""

import contextlib
import json
import os
from pathlib import Path
import re
import socket
import subprocess
import tarfile
import time
from urllib.parse import urlencode
from urllib.request import urlopen


NAMESPACE = "pvc-integration"
RELEASE = "pvc-exporter"
PREFIX = "smoke_pvc"
JOB = "pvc-smoke"
CONFLICT_JOB = "pvc-smoke-exported"
DIRECTORY = "/var/local/local-pvc-exporter-integration/local"


def command(*args, stdin=None):
    return subprocess.run(
        args, input=stdin, text=True, capture_output=True, timeout=100, check=True
    ).stdout


def kubectl(*args, stdin=None):
    return command("kubectl", "--request-timeout=90s", "-n", NAMESPACE, *args, stdin=stdin)


def eventually(description, condition, timeout=45):
    deadline = time.monotonic() + timeout
    result = None
    while time.monotonic() < deadline:
        try:
            result = condition()
            if result:
                return result
        except (OSError, RuntimeError) as error:
            result = error
        time.sleep(1)
    raise RuntimeError(f"Timed out checking {description}. Last result: {result}")


def http(address, path):
    with urlopen(f"http://{address}{path}", timeout=5) as response:
        return response.read()


def api(address, path, **params):
    result = json.loads(http(address, f"/api/v1/{path}?{urlencode(params)}"))
    if result["status"] != "success" or result.get("warnings"):
        raise RuntimeError(f"Prometheus {path} reported {result}")
    return result["data"]


def query(address, expression):
    return api(address, "query", query=expression)["result"]


def values(rows):
    return [float(row["value"][1]) for row in rows]


@contextlib.contextmanager
def process(log, *args):
    with log.open("w") as stream:
        child = subprocess.Popen(args, stdout=stream, stderr=subprocess.STDOUT)
        try:
            yield
        except Exception:
            print(log.read_text()[-8000:], flush=True)
            raise
        finally:
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()


def panel_query(archive, file, title, ref="A", panel_type=None, **overrides):
    path = f"local-pvc-exporter/dashboards/{file}.json"
    with tarfile.open(archive, "r:gz") as chart:
        dashboard = json.load(chart.extractfile(path))
    expression, = (
        target["expr"]
        for panel in dashboard["panels"]
        if panel["title"] == title and (panel_type is None or panel["type"] == panel_type)
        for target in panel["targets"] if target["refId"] == ref
    )
    variables = {
        "metric_prefix": PREFIX,
        "storage_unit": "1048576",
        "storage_unit:text": "mib",
        "job": JOB,
        "pvc_namespace_label": "namespace",
        "node_label": "node",
        "cluster": "smoke",
        "__range": "2m",
    }
    for variable in dashboard["templating"]["list"]:
        if variable.get("includeAll") and variable["name"] not in variables:
            variables[variable["name"]] = variable["allValue"]
    variables.update(overrides)
    return re.sub(
        r"\$\{(\w+)(?::(\w+))?\}",
        lambda match: variables[match[1] + (":text" if match[2] == "text" else "")],
        expression,
    )


def alert_instances(address, name, **labels):
    return [
        alert for alert in api(address, "alerts")["alerts"]
        if alert["labels"]["alertname"] == name
        and all(alert["labels"].get(key) == value for key, value in labels.items())
    ]


def check_alert(address, name, expected, **labels):
    def observed():
        instances = alert_instances(address, name, **labels)
        if expected == 0:
            return not instances
        return len(instances) == expected and all(row["state"] == "firing" for row in instances)

    eventually(f"{name} with {labels} has {expected} firing instances", observed)


def smoke(address, archive, worker, sample_resources):
    scope = f'job="{JOB}"'
    worker_scope = scope + f',instance="{worker}"'
    local = worker_scope + ',persistentvolumeclaim="local"'
    pair = worker_scope + ',persistentvolumeclaim=~"local|hostpath"'

    eventually("both pods in both scrape jobs", lambda: values(query(address, 'up{job=~"pvc-smoke.*"}')) == [1, 1, 1, 1])
    eventually("healthy collection and four PVCs", lambda: (
        values(query(address, f"{PREFIX}_scrape_success{{{scope}}}")) == [1, 1]
        and len(query(address, f"{PREFIX}_volume_filesystem_info{{{scope}}}")) == 4
    ))

    for job, node_label, namespace_label in (
        (JOB, "node", "namespace"),
        (CONFLICT_JOB, "exported_node", "exported_namespace"),
    ):
        labels = query(address, f'{PREFIX}_used_mib{{job="{job}",persistentvolumeclaim="local"}}')[0]["metric"]
        assert labels[node_label] == worker and labels[namespace_label] == NAMESPACE, labels
        if job == CONFLICT_JOB:
            assert labels["node"] == "scrape-node" and labels["namespace"] == "scrape-namespace", labels
        assert {"node", "namespace", "persistentvolume", "persistentvolumeclaim", "storageclass", "volume_type"} <= labels.keys()
    for metric, expected in (("used_mib", "gauge"), ("scrape_errors_total", "counter")):
        metadata = api(address, "metadata", metric=f"{PREFIX}_{metric}")
        assert {entry["type"] for entry in metadata[f"{PREFIX}_{metric}"]} == {expected}, metadata

    for file, title, count in (
        ("persistent-volumes", "Declared PV capacity", 4),
        ("persistent-volumes", "Measured directory usage", 4),
        ("persistent-volumes", "Declared capacity usage", 4),
        ("backing-filesystems", "Space available to unprivileged users %", 3),
        ("backing-filesystems", "Inodes used %", 3),
        ("exporter-health", "Complete collection targets", 1),
    ):
        rows = query(address, panel_query(archive, file, title, panel_type="timeseries" if title == "Declared PV capacity" else None))
        assert len(rows) == count, (title, rows)
    # The dashboard converts MiB storage back to bytes, including in its joins.
    capacities = values(query(address, panel_query(archive, "persistent-volumes", "Declared PV capacity", panel_type="timeseries")))
    assert capacities == [16 << 20] * 4, capacities
    join_title = "Shared backing space by PVC"
    for job, node_label, namespace_label in (
        (JOB, "node", "namespace"),
        (CONFLICT_JOB, "exported_node", "exported_namespace"),
    ):
        joined = query(address, panel_query(
            archive, "persistent-volumes", join_title, job=job,
            node_label=node_label, pvc_namespace_label=namespace_label,
        ))
        shared = [row for row in joined if row["metric"]["persistentvolumeclaim"] in ("hostpath", "local")]
        assert len(joined) == 4 and len(shared) == 2, joined
        assert len({row["metric"]["filesystem_id"] for row in shared}) == 1, shared
        assert len(set(values(shared))) == 1 and values(shared)[0] > 0, shared
    counts = values(query(address, f"count({PREFIX}_filesystem_capacity_mib{{{worker_scope}}})"))
    assert counts == [2], counts
    age = query(address, panel_query(archive, "exporter-health", "PVC observation status and age", "B"))
    assert len(age) == 4 and all(0 <= value < 15 for value in values(age)), age

    # Fill just the declared 16 MiB PVC budget. The node's filesystem has no
    # pressure requirement. The rendered space threshold is set to 100%.
    def write(blocks):
        kubectl("exec", "writer-hostpath", "--", "dd", "if=/dev/urandom", "of=/data/payload",
                "bs=1048576", f"count={blocks}", "conv=fsync")

    write(5)
    check_alert(address, "LocalPVCVolumeUsageWarning", 1, instance=worker, persistentvolumeclaim="hostpath")
    check_alert(address, "LocalPVCFilesystemAvailableSpaceWarning", 2, instance=worker)
    write(1)
    check_alert(address, "LocalPVCVolumeUsageWarning", 0, instance=worker, persistentvolumeclaim="hostpath")
    print("Resource alerts fired and PVC usage resolved", flush=True)

    sample_resources()
    kubectl("delete", "pod/writer-local", "--timeout=45s")
    command("docker", "exec", worker, "mv", DIRECTORY, DIRECTORY + "-offline")
    try:
        check_alert(address, "LocalPVCVolumeMeasurementFailed", 1, instance=worker, persistentvolumeclaim="local")
        observed_selector = f"{PREFIX}_volume_last_success_timestamp_seconds{{{local}}}"
        before, = values(query(address, observed_selector))
        sample_time, = values(query(address, f"timestamp({observed_selector})"))
        eventually("the scrape sample timestamp advances while the observation timestamp stays fixed", lambda: (
            values(query(address, f"timestamp({observed_selector})"))[0] > sample_time
            and values(query(address, observed_selector)) == [before]
        ))
        eventually("the failed PVC storage and mapping disappear", lambda: (
            not query(address, f"{PREFIX}_used_mib{{{local}}}")
            and len(query(address, f"{PREFIX}_volume_filesystem_info{{{pair}}}")) == 1
        ))
        missing = query(address, panel_query(archive, "persistent-volumes", join_title))
        assert all(row["metric"]["persistentvolumeclaim"] != "local" for row in missing), missing
    finally:
        command("docker", "exec", worker, "mv", DIRECTORY + "-offline", DIRECTORY)
    check_alert(address, "LocalPVCVolumeMeasurementFailed", 0, instance=worker, persistentvolumeclaim="local")
    eventually("measurement error increase in the dashboard", lambda: any(
        value > 0 for value in values(query(address, panel_query(archive, "exporter-health", "Errors in selected range")))
    ))

    role = json.loads(kubectl("get", f"clusterrole/{RELEASE}", "-o", "json"))
    assert role["metadata"]["annotations"]["meta.helm.sh/release-namespace"] == NAMESPACE
    try:
        kubectl("patch", f"clusterrole/{RELEASE}", "--type=merge", "-p", '{"rules":[]}')
        check_alert(address, "LocalPVCExporterDiscoveryFailed", 2)
        assert values(query(address, f"up{{{scope}}}")) == [1, 1]
    finally:
        kubectl("patch", f"clusterrole/{RELEASE}", "--type=merge", "-p", json.dumps({"rules": role["rules"]}))
    check_alert(address, "LocalPVCExporterDiscoveryFailed", 0)
    eventually("both PVC mappings recover", lambda: len(query(address, f"{PREFIX}_volume_filesystem_info{{{pair}}}")) == 2)

    rules = [rule for group in api(address, "rules")["groups"] for rule in group["rules"]]
    assert rules and all(rule["health"] == "ok" and not rule.get("lastError") for rule in rules), rules
    targets = api(address, "targets")["activeTargets"]
    assert len(targets) == 5 and all(target["health"] == "up" and not target["lastError"] for target in targets), targets
    for metric in ("prometheus_target_scrapes_sample_duplicate_timestamp_total",
                   "prometheus_target_scrapes_sample_out_of_order_total"):
        assert not any(values(query(address, metric))), metric
    print("Dashboard queries, label handling, expiration, and health alert recovery passed", flush=True)


def measure_resources(address, proxy, worker, worker_path, pod_name):
    """Sample the worker with two populated directories under the default resource limits."""
    for volume in ("hostpath", "local"):
        kubectl("exec", f"writer-{volume}", "--", "sh", "-ec",
                "mkdir -p /data/readiness-files; cd /data/readiness-files; seq 1 10000 | xargs touch")
    selector = f'job="{JOB}",instance="{worker}",persistentvolumeclaim=~"hostpath|local"'
    eventually("both walks observed 10,000 test files", lambda: (
        (counts := values(query(address, f"{PREFIX}_inodes_used{{{selector}}}")))
        and len(counts) == 2 and min(counts) >= 10002
    ))
    samples = []
    for _ in range(7):
        summary = json.loads(http(proxy, f"/api/v1/nodes/{worker}/proxy/stats/summary"))
        container, = (
            entry for pod in summary["pods"] if pod["podRef"]["name"] == pod_name
            for entry in pod["containers"] if entry["name"] == "exporter"
        )
        start = time.monotonic()
        body = http(proxy, worker_path)
        response_ms = 1000 * (time.monotonic() - start)
        samples.append((container["memory"]["rssBytes"], container["cpu"].get("usageNanoCores", 0),
                        response_ms, len(body)))
        time.sleep(2)
    scope = f'job="{JOB}",instance="{worker}"'
    walk = values(query(address, f"max_over_time({PREFIX}_volume_scrape_duration_seconds{{{selector}}}[15s])"))
    cycle = values(query(address, f"max_over_time({PREFIX}_scrape_duration_seconds{{{scope}}}[15s])"))
    print(f"Worker resource samples (7 over ~14s): peak sampled RSS {max(row[0] for row in samples)/2**20:.1f} MiB, "
          f"peak sampled CPU {max(row[1] for row in samples)/1e6:.1f} mCPU, "
          f"max collection {max(cycle)*1000:.1f} ms, max walk {max(walk)*1000:.1f} ms, "
          f"proxied /metrics {min(row[2] for row in samples):.1f}–{max(row[2] for row in samples):.1f} ms, "
          f"{min(row[3] for row in samples)}–{max(row[3] for row in samples)} bytes", flush=True)


def main():
    directory = Path(os.environ["INTEGRATION_CHART_DIR"])
    version = os.environ["INTEGRATION_PUBLISHED_VERSION"]
    worker = os.environ["INTEGRATION_WORKER"]
    chart = directory / f"local-pvc-exporter-{version}.tgz"
    kubectl("create", "namespace", NAMESPACE)
    manifest = Path("tests/integration/fixtures/volumes.yaml").read_text().replace("WORKER_NODE", worker)
    kubectl("apply", "-f", "-", stdin=manifest)
    kubectl("wait", "--for=condition=Ready", "pod/writer-hostpath", "pod/writer-local", "--timeout=75s")
    command("helm", "install", RELEASE, str(chart), "-n", NAMESPACE,
            "--set-string", f"fullnameOverride={RELEASE},metricPrefix={PREFIX},unit=mib,scrapeInterval=2s,maxStaleAge=15s")
    kubectl("rollout", "status", f"daemonset/{RELEASE}", "--timeout=90s")
    pods = json.loads(kubectl("get", "pods", "-l", f"app.kubernetes.io/instance={RELEASE}", "-o", "json"))["items"]
    assert len(pods) == 2
    rendered = command(
        "helm", "template", RELEASE, str(chart), "-n", NAMESPACE, "--show-only", "templates/prometheusrule.yaml",
        "--set-string", f"metricPrefix={PREFIX},unit=mib,prometheusRule.targetSelector.job={JOB}",
        "--set", "prometheusRule.enabled=true,prometheusRule.freshnessThresholdSeconds=10"
        ",prometheusRule.rules.filesystemAvailable.warningThreshold=1",
        "--set-json", "prometheusRule.rules.pvcUsage.warningThreshold=0.25",
        "--set-string", "prometheusRule.rules.pvcUsage.warningFor=2s,prometheusRule.rules.filesystemAvailable.warningFor=2s"
        ",prometheusRule.rules.volumeMeasurementFailed.for=2s,prometheusRule.rules.discoveryFailed.for=2s",
    )
    spec = rendered.split("\nspec:\n", 1)[1]
    rules = directory / "rules.yml"
    rules.write_text("".join(line[2:] for line in spec.splitlines(keepends=True)))
    command("promtool", "check", "rules", str(rules))
    print(command("prometheus", "--version").splitlines()[0], flush=True)

    proxy_log = directory / "proxy.log"
    with process(proxy_log, "kubectl", "proxy", "--address=127.0.0.1", "--port=0"):
        proxy = eventually("loopback Kubernetes proxy", lambda: re.search(r"127\.0\.0\.1:\d+", proxy_log.read_text()))
        jobs = []
        for job, honor in ((JOB, True), (CONFLICT_JOB, False)):
            scrape = {
                "job_name": job, "honor_labels": honor,
                "static_configs": [], "relabel_configs": [{"source_labels": ["path"], "target_label": "__metrics_path__"}],
                "metric_relabel_configs": [{"regex": "path", "action": "labeldrop"}],
            }
            for pod in pods:
                name, node = pod["metadata"]["name"], pod["spec"]["nodeName"]
                scrape["static_configs"].append({
                    "targets": [proxy[0]],
                    "labels": {"instance": node, "namespace": "scrape-namespace", "node": "scrape-node",
                               "cluster": "smoke", "path": f"/api/v1/namespaces/{NAMESPACE}/pods/{name}:8080/proxy/metrics"},
                })
            jobs.append(scrape)
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            address = f"127.0.0.1:{listener.getsockname()[1]}"
        # JSON is a YAML subset. Keep the smoke test dependency-free.
        config = directory / "prometheus.yml"
        jobs.append({"job_name": "prometheus", "static_configs": [{"targets": [address]}]})
        config.write_text(json.dumps({
            "global": {"scrape_interval": "1s", "scrape_timeout": "1s", "evaluation_interval": "1s"},
            "rule_files": [str(rules)], "scrape_configs": jobs,
        }))
        with process(directory / "prometheus.log", "prometheus", f"--config.file={config}",
                     f"--storage.tsdb.path={directory / 'tsdb'}", f"--web.listen-address={address}"):
            eventually("Prometheus readiness", lambda: http(address, "/-/ready"))
            worker_pod, = (pod for pod in pods if pod["spec"]["nodeName"] == worker)
            worker_name = worker_pod["metadata"]["name"]
            smoke(address, chart, worker, lambda: measure_resources(
                address, proxy[0], worker, f"/api/v1/namespaces/{NAMESPACE}/pods/{worker_name}:8080/proxy/metrics", worker_name
            ))


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as error:
        raise SystemExit(f"{error.cmd}: {error.stderr}") from error
