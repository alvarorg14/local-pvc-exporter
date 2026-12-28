# Monitoring local PVCs

| Dashboard | Stable Grafana UID | What to look for |
|---|---|---|
| [Persistent Volumes](../charts/local-pvc-exporter/dashboards/persistent-volumes.json) | `local-pvc-volumes` | PVC inventory, declared capacity, measured usage, inode counts, growth, and shared filesystem space |
| [Backing Filesystems](../charts/local-pvc-exporter/dashboards/backing-filesystems.json) | `local-pvc-filesystems` | Actual available space, inode pressure, and freshly verified PVC associations on monitored filesystems |
| [Exporter Health](../charts/local-pvc-exporter/dashboards/exporter-health.json) | `local-pvc-exporter-health` | HTTP target availability, discovery, collection performance, failed observations, and measurement age |

The dashboards use Grafana's native panels. They open on the last six hours with a one-minute refresh and a 30-second option. Refresh reads Prometheus data. The exporter collects in the background on its own schedule.

## Install with Helm

The ServiceMonitor, dashboard ConfigMaps, and PrometheusRule are independent and disabled by default. Start with the [example monitoring values](monitoring-values.yaml) from the release you install.

1. For the ServiceMonitor, install the Prometheus Operator CRDs and ensure your Prometheus instance selects the ServiceMonitor by its resource labels and namespace. Use `honorLabels: true` to preserve the exporter labels where allowed.
2. For the dashboards, enable your Grafana dashboard sidecar and configure it to match the ConfigMap discovery label and watch `dashboards.namespace`. It needs its own permissions to read those ConfigMaps. For a different discovery label, add the new key under `dashboards.labels` and set `grafana_dashboard: null` there to remove the default. Set `dashboards.datasourceUid` to preselect a Prometheus datasource when provisioning. The datasource selector remains available.
3. For alerting, verify the scrape target labels in Prometheus before enabling the rules. Make sure the Prometheus instance selects the PrometheusRule using `ruleSelector` and `ruleNamespaceSelector`. Set `prometheusRule.targetSelector.job` to the actual job. The ConfigMap and PrometheusRule namespaces default to the Helm release namespace.

Replace `X.Y.Z` with an exact [published chart version](https://github.com/alvarorg14/local-pvc-exporter/releases) that includes the monitoring assets. The example's `monitoring` namespace, `local-pvc-exporter` job, `release: kube-prometheus-stack` metadata label, and `grafana_dashboard: "1"` label depend on your installation. Run the upgrade with your existing exporter values as well as the monitoring values.

```bash
helm upgrade --install local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z --namespace monitoring --create-namespace \
  -f monitoring-values.yaml
```

The packaged chart uses the canonical JSON and initializes the prefix and storage unit from `metricPrefix` and `unit`. Use these chart values for the exporter as well. If you have those settings in `extraArgs`, migrate them to the chart values to keep the exporter, dashboards, and rules aligned. Install one shared set per Grafana organization. Installing the same UIDs more than once can overwrite existing dashboards or cause provisioning conflicts. Maintain distinct UIDs if separate copies are needed.

## Import the Grafana dashboards manually

Download the three canonical JSON documents listed above from the desired **release tag**. On GitHub, select that release tag before opening and downloading each JSON. You can also extract the same files from the exact published chart.

```bash
helm pull oci://ghcr.io/alvarorg14/charts/local-pvc-exporter --version X.Y.Z --untar
ls local-pvc-exporter/dashboards/
```

In Grafana, open **Dashboards** → **New** → **Import** and upload one JSON file at a time. In the imported dashboard, choose the Prometheus datasource, set the metric prefix and exporter unit, and select the scrape job. Inspect one PVC and one filesystem in Prometheus to verify the namespace and node label settings. Save the configured selections as dashboard defaults if desired.

## Dashboard filters and labels

| Control | Purpose |
|---|---|
| Prometheus | Select the datasource by name. Queries and variable options use that datasource. |
| Metric prefix | Enter the exporter's `metricPrefix` or `--metric-prefix`, default `local_pvc`. |
| Exporter unit | Select `bytes`, `kib`, `mib`, or `gib` on storage dashboards. The queries convert size metrics to bytes with factors 1, 1024, 1048576, and 1073741824 for IEC display. Ratios, inode counts, ages, and health retain their native units. |
| Cluster, scrape job, instance | Select one exporter scrape job and optionally narrow to clusters and targets. **All** includes metrics with no `cluster` label. The job options come from exporter metrics and the instance options come from `up`. |
| Storage node | Filter storage or resource-health panels by the chosen storage node label. Global exporter health uses cluster, job, and instance. |
| PVC namespace, StorageClass, volume type, PVC | Narrow the PVC dashboard. On the backing filesystem dashboard, association filters apply only to the relationship table. |
| Filesystem | Filter filesystem observations and their associated PVCs by `filesystem_id`. |
| PVC namespace label, storage node label | Select the actual ingested labels. Helm can set default selections independently for dashboards and alert annotations. |

Use consistent units and metric prefixes across selected targets. Joins key filesystems by storage node and filesystem ID within a scrape stream (cluster when present, job, instance). Keep that stream identity unique. In a multi-cluster datasource, ingest a consistent cluster label on both exporter metrics and `up`. Prometheus external labels alone may be absent from local queries. Scraping the same node twice can duplicate observations and alerts. Select one logical stream per exporter or deduplicate replicas in the monitoring datasource.

The recommended ServiceMonitor setting is:

```yaml
serviceMonitor:
  enabled: true
  honorLabels: true
```

With conflicting target labels Prometheus can rename the exporter labels to `exported_namespace` or `exported_node`. The two conflicts are independent. In Prometheus, query `local_pvc_volume_scrape_success{job="YOUR_JOB"}`, `local_pvc_filesystem_scrape_success{job="YOUR_JOB"}`, and `up{job="YOUR_JOB"}` and inspect their labels. Choose `namespace` or `exported_namespace` for the PVC name's namespace, and `node` or `exported_node` for its storage node. The chart exposes these choices as `pvcNamespaceLabel` and `nodeLabel` under both `dashboards` and `prometheusRule`. Prometheus administrators can enforce label collision handling with `overrideHonorLabels` or rewrite labels with relabeling. A target's namespace may be the exporter deployment's namespace.

## Interpret storage and freshness

- PVC capacity is the declared PV size, which may have no enforced quota. Usage can exceed 100%. A declaration of zero provides no meaningful usage percentage. The PVC overview sums sizes for selected volumes with available measurements. Overlapping paths and shared storage can count the same bytes more than once.
- A backing filesystem represents one observed accounting domain on a node. Different domains can share physical devices. Filesystem **free** space includes reserved blocks. **Available** space describes space available to unprivileged users and can be low even when allocated usage looks safe. The filesystem dashboard includes only filesystems backing eligible PVCs.
- A PVC's filesystem mapping comes from its own successful probe and expires independently. Shared availability can repeat for several PVCs. The filesystem capacity metrics count the filesystem once per target and stay separate from the PVC associations.
- A current measurement can legitimately be zero. **Unavailable** means the query found no qualifying measurement for that field. Use the health status and last-success age to distinguish a retained sample from a failed attempt with no current sample. **Never** means the exporter exposes a zero success timestamp. Samples disappear once the exporter cache reaches `maxStaleAge`. A successful discovery can report zero eligible volumes. Filesystems without usable inode accounting have no inode ratio.
- The range panels show up to ten resources ranked at the end of the range. Narrow the filters to inspect other resources. Estimated net growth uses Prometheus's gauge `delta`, requires two samples and a currently available measurement, and extrapolates to the selected range. Identical samples can come from repeated scrapes of one background observation.
- HTTP `up` measures scrape reachability. Discovery and overall collection status report exporter outcomes. An overall collection may succeed with zero PVCs. The error counter measures failures over time and may reset after a restart.
- Dashboard colors start at 80% and 95% PVC usage, 15% and 5% remaining filesystem space, and 90% and 95% inode usage. Edit the Grafana thresholds separately when you customize the alerts.

## Alert rules

Set `prometheusRule.enabled: true` and supply exact label matches in `targetSelector`. The selector must include a job. Every queried metric, including `up`, uses that scope. Extra selector labels must be present on both exporter series and `up`. Use a consistent cluster or installation label with an exact value when the job name is shared. Use a normalized target label for installation scoping if PVC namespace labels vary across exported resources.

Set routing labels such as `team` under `additionalAlertLabels`. Helm reserves severity, resource identification, common target identity, and all selector labels. Use `prometheusRule.labels` separately to match the Operator's rule selection. Each rule category has an `enabled` switch and a positive Prometheus `for` duration. Pressure categories have warning and critical settings. Ratios range from 0 to 1.

| Alert | Condition | Default `for` | Severity |
|---|---|---|---|
| `LocalPVCVolumeUsageWarning` | Declared usage ≥80% and <95%, with positive declared capacity | 15m | warning |
| `LocalPVCVolumeUsageCritical` | Declared usage ≥95%, with positive declared capacity | 5m | critical |
| `LocalPVCFilesystemAvailableSpaceWarning` | Available space ≤15% and >5% | 15m | warning |
| `LocalPVCFilesystemAvailableSpaceCritical` | Available space ≤5% | 5m | critical |
| `LocalPVCFilesystemInodeUsageWarning` | Reported inode usage ≥90% and <95% | 15m | warning |
| `LocalPVCFilesystemInodeUsageCritical` | Reported inode usage ≥95% | 5m | critical |
| `LocalPVCExporterDown` | Known selected target has `up == 0` | 5m | critical |
| `LocalPVCExporterNoTargets` | Entire selected scope has no `up` series (disabled by default) | 10m | critical |
| `LocalPVCExporterDiscoveryFailed` | Discovery failed in a completed cycle | 10m | warning |
| `LocalPVCExporterCollectionStale` | Last completed attempt age >1800 seconds | 5m | critical |
| `LocalPVCVolumeMeasurementFailed` | Latest PVC directory walk failed | 15m | warning |
| `LocalPVCVolumeFilesystemObservationFailed` | Latest PVC filesystem probe failed | 15m | warning |
| `LocalPVCVolumeMeasurementStale` | Last successful PVC walk age >1800 seconds | 5m | warning |
| `LocalPVCVolumeFilesystemObservationStale` | Last successful PVC probe age >1800 seconds | 5m | warning |
| `LocalPVCFilesystemObservationStale` | Last successful filesystem observation age >1800 seconds | 5m | warning |

Pressure rules require a positive successful observation timestamp and age below `freshnessThresholdSeconds` (1800 by default). Recent retained data can still trigger them after a failed attempt. Failure and stale alerts cover different aspects of collection health. A stale-alert timestamp must be positive, and the health series can remain after storage samples expire. Except for target availability and absence, rules require a reachable matching target. A resolved alert can indicate vanished data. Check `up`, health, and age before concluding that storage has recovered.

Warning and critical ranges are mutually exclusive. When a measurement crosses into the critical range the warning resolves immediately. The critical alert then waits through its own `for` period. Returning to the warning range likewise starts a fresh warning timer.

Adjust `freshnessThresholdSeconds` with the exporter cache lifetime (`maxStaleAge`) and the expected cycle time under `scrapeInterval` and `duTimeout`. Set `collectionStaleAfterSeconds` independently to allow the longest expected background cycle, including time spent waiting for workers and discovery. HTTP scrape frequency does not determine background collection time. Before the first completed attempt the timestamp is zero, and startup readiness can keep the target out of service discovery entirely.

Example custom settings for an installation that uses normalized targets and needs more time to complete a cycle:

```yaml
prometheusRule:
  enabled: true
  targetSelector:
    job: local-pvc-exporter
    cluster: edge-west
  additionalAlertLabels:
    team: platform
  freshnessThresholdSeconds: 2400
  collectionStaleAfterSeconds: 2700
  rules:
    pvcUsage:
      warningThreshold: 0.85
      criticalThreshold: 0.97
      warningFor: 20m
      criticalFor: 10m
    noTargets:
      enabled: true
      for: 15m
```

## Load standard Prometheus rule files

The chart can render the same alerts for standalone Prometheus. After pulling the exact chart as shown above, render just the PrometheusRule with a values file that enables rules and sets the actual target selector. Extract its `spec.groups` using Python 3 and PyYAML.

```bash
helm template local-pvc-exporter ./local-pvc-exporter \
  --show-only templates/prometheusrule.yaml -f monitoring-values.yaml \
  > local-pvc-exporter.prometheusrule.yaml

python3 -c 'import sys, yaml; rule = yaml.safe_load(sys.stdin); yaml.safe_dump({"groups": rule["spec"]["groups"]}, sys.stdout, sort_keys=False)' \
  < local-pvc-exporter.prometheusrule.yaml > local-pvc-exporter.rules.yaml

promtool check rules local-pvc-exporter.rules.yaml
```

Add the rendered file to Prometheus's `rule_files` list, for example:

```yaml
rule_files:
  - /etc/prometheus/rules/local-pvc-exporter.rules.yaml
```

Validate the configuration with `promtool check config` and use your existing Prometheus reload mechanism. Check the rules in the Prometheus **Rules** page. This workflow needs no Kubernetes access.

For a disposable Kind and Prometheus test of the packaged dashboards, label configurations and rendered alert rules, use the [release-readiness smoke tests](../CONTRIBUTING.md#release-readiness-smoke-tests). A dashboard’s freshness queries use the exported observation timestamp values. Prometheus assigns independent sample timestamps on every successful HTTP scrape, including when the exporter serves retained observations.

## Alert troubleshooting

| Alerts | What to check |
|---|---|
| `LocalPVCVolumeUsageWarning`, `LocalPVCVolumeUsageCritical` | Verify declared size and latest measured directory usage in **Persistent Volumes**. Check growth, expected quotas, and files the workload retains. Check shared filesystem capacity separately. |
| `LocalPVCFilesystemAvailableSpaceWarning`, `LocalPVCFilesystemAvailableSpaceCritical` | Check available and total free space in **Backing Filesystems**. Inspect reserved blocks, writers outside the monitored PVCs, and other workloads sharing the filesystem. |
| `LocalPVCFilesystemInodeUsageWarning`, `LocalPVCFilesystemInodeUsageCritical` | Check used/free inode counts and locate sources of many small files. An unavailable inode ratio means this filesystem provides no usable inode accounting through the exporter. |
| `LocalPVCExporterDown` | Open Prometheus **Targets** for the selected job and inspect the scrape error. Check Pod readiness, Service endpoints, ports, network policy, and target relabeling. |
| `LocalPVCExporterNoTargets` | Check that the exporter DaemonSet has ready Pods and inspect the ServiceMonitor and namespace selectors. Confirm the exact matchers in `targetSelector`. Enable this rule only for a scope expected to have targets continuously. The down rule can only detect unreachable targets Prometheus still knows about. The absence rule detects loss of the entire selected scope, so a partially missing DaemonSet may require a separate coverage check. |
| `LocalPVCExporterDiscoveryFailed` | Inspect exporter logs, connectivity to the Kubernetes API, and read permissions for PVs, PVCs, and Nodes. |
| `LocalPVCExporterCollectionStale` | Check age of the last completed attempt and recent cycle lengths in **Exporter Health**. Check discovery latency, long walks and their timeouts, worker concurrency, and node I/O. |
| `LocalPVCVolumeMeasurementFailed`, `LocalPVCVolumeMeasurementStale` | Check the PVC's directory status, last success, and sample availability. Verify the local path exists under the read-only host mount and is accessible. Check per-PVC duration, timeout, and logs. |
| `LocalPVCVolumeFilesystemObservationFailed`, `LocalPVCVolumeFilesystemObservationStale` | Inspect the PVC's probe status and mapping availability. Verify the backing mount is present and accessible and check for filesystem or I/O errors. |
| `LocalPVCFilesystemObservationStale` | Check filesystem age and existing mappings. Inspect the related PVC probes and exporter logs. An expired association may need to be identified from historical data. |

For a dashboard with empty selectors or panels, verify the datasource, then try the native metric in Prometheus. Check the prefix and configured unit, remove resource filters, and verify how the exporter labels were ingested. If a target appears healthy but data is unavailable, compare the directory and filesystem health rows with their last successful timestamps.
