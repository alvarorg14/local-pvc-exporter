//go:build monitoring

package monitoring

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
)

type series struct {
	Series string `json:"series"`
	Values string `json:"values"`
}

type sample struct {
	Labels string  `json:"labels"`
	Value  float64 `json:"value"`
}

type queryTest struct {
	Expr     string   `json:"expr"`
	EvalTime string   `json:"eval_time"`
	Expected []sample `json:"exp_samples"`
}

type alertTest struct {
	Name     string        `json:"alertname"`
	EvalTime string        `json:"eval_time"`
	Expected []alertSample `json:"exp_alerts"`
}

type alertSample struct {
	Labels      map[string]string `json:"exp_labels"`
	Annotations map[string]string `json:"exp_annotations"`
}

type scenario struct {
	Name   string      `json:"name"`
	Series []series    `json:"input_series,omitempty"`
	Query  []queryTest `json:"promql_expr_test,omitempty"`
	Alerts []alertTest `json:"alert_rule_test,omitempty"`
}

func jsonFile(t *testing.T, dir, filename string, data any) string {
	t.Helper()
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, dir, filename, raw)
}

func promtoolTest(t *testing.T, dir string, rules []string, cases []scenario) {
	t.Helper()
	input := jsonFile(t, dir, "test.yml", map[string]any{
		"evaluation_interval": "1m",
		"rule_files":          rules,
		"tests":               cases,
	})
	mustCommand(t, "promtool", "test", "rules", input)
}

func labels(fields ...string) string {
	pairs := make([]string, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		pairs = append(pairs, fmt.Sprintf("%s=%q", fields[i], fields[i+1]))
	}
	sort.Strings(pairs)
	return "{" + strings.Join(pairs, ",") + "}"
}

func TestRenderedAlertRules(t *testing.T) {
	for _, tt := range []struct {
		name, values string
		cases        func() []scenario
	}{
		{"default", ruleValues, defaultAlertCases},
		{"custom", customValues, customAlertCases},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			rendered := readRules(t, decode(t, chart, tt.values))
			file := jsonFile(t, dir, "alerts.yml", rendered)
			mustCommand(t, "promtool", "check", "rules", file)
			promtoolTest(t, dir, []string{file}, tt.cases())
		})
	}
}

func firing(name, severity, eval string, fields ...string) queryTest {
	alertLabels := []string{"alertname", "LocalPVC" + name, "alertstate", "firing"}
	query := queryTest{Expr: "ALERTS" + labels(alertLabels...), EvalTime: eval}
	if severity != "" {
		alertLabels = append(alertLabels, "severity", severity)
		expected := "ALERTS" + labels(append(alertLabels, fields...)...)
		query.Expected = []sample{{expected, 1}}
	}
	return query
}

func defaultAlertCases() []scenario {
	target := []string{"job", "pvc", "instance", "worker-a", "cluster", "edge"}
	pvc := append(append([]string{}, target...), "namespace", "db", "persistentvolumeclaim", "data",
		"persistentvolume", "pv-data", "storageclass", "local-path", "node", "n1", "volume_type", "local")
	fs := append(append([]string{}, target...), "node", "n1", "filesystem_id", "fs1")
	pvcLabels, fsLabels, targetLabels := labels(pvc...), labels(fs...), labels(target...)
	up := series{"up" + targetLabels, "1+0x100"}
	ts := "60+60x100"
	initial := []series{up,
		{"local_pvc_capacity_bytes" + pvcLabels, "100+0x100"},
		{"local_pvc_volume_last_success_timestamp_seconds" + pvcLabels, ts},
	}
	cases := []scenario{
		{
			Name:   "PVC threshold boundaries and transitions",
			Series: append(initial, series{"local_pvc_used_ratio" + pvcLabels, "0.79+0x19 0.8+0x15 0.9+0x3 0.95+0x5 1.2+0x5 0.3+0x5"}),
			Query: []queryTest{
				firing("VolumeUsageWarning", "", "19m"), firing("VolumeUsageWarning", "", "34m"),
				firing("VolumeUsageWarning", "warning", "35m", pvc...), firing("VolumeUsageWarning", "warning", "39m", pvc...),
				firing("VolumeUsageWarning", "", "40m"), firing("VolumeUsageCritical", "", "44m"),
				firing("VolumeUsageCritical", "critical", "45m", pvc...), firing("VolumeUsageCritical", "critical", "50m", pvc...),
				firing("VolumeUsageCritical", "", "52m"),
			},
		},
		{
			Name: "Filesystem thresholds use available space and deduplicated inode counts",
			Series: []series{
				up, {"local_pvc_filesystem_last_success_timestamp_seconds" + fsLabels, ts},
				{"local_pvc_filesystem_used_ratio" + fsLabels, "0.3+0x100"},
				{"local_pvc_filesystem_available_ratio" + fsLabels, "0.16+0x9 0.15+0x15 0.05+0x5 0.18+0x5"},
				{"local_pvc_filesystem_inodes_used_ratio" + fsLabels, "0.89+0x9 0.90+0x15 0.95+0x5 stale"},
				{"local_pvc_volume_filesystem_info" + labels(append(append([]string{}, pvc...), "filesystem_id", "fs1")...), "1+0x100"},
				{"local_pvc_volume_filesystem_info" + labels(append(append([]string{}, target...), "node", "n1", "namespace", "other", "persistentvolumeclaim", "data", "filesystem_id", "fs1")...), "1+0x100"},
			},
			Query: []queryTest{
				firing("FilesystemAvailableSpaceWarning", "", "9m"), firing("FilesystemAvailableSpaceWarning", "warning", "25m", fs...),
				firing("FilesystemAvailableSpaceWarning", "", "26m"), firing("FilesystemAvailableSpaceCritical", "", "30m"),
				firing("FilesystemAvailableSpaceCritical", "critical", "31m", fs...), firing("FilesystemAvailableSpaceCritical", "", "32m"),
				firing("FilesystemInodeUsageWarning", "", "9m"), firing("FilesystemInodeUsageWarning", "warning", "25m", fs...),
				firing("FilesystemInodeUsageWarning", "", "26m"), firing("FilesystemInodeUsageCritical", "", "30m"),
				firing("FilesystemInodeUsageCritical", "critical", "31m", fs...), firing("FilesystemInodeUsageCritical", "", "32m"),
			},
		},
		{
			Name: "Retained pressure, expired samples, and independent observation freshness",
			Series: []series{
				up, {"local_pvc_capacity_bytes" + pvcLabels, "100+0x32 stale"},
				{"local_pvc_used_ratio" + pvcLabels, "0.99+0x32 stale"},
				{"local_pvc_volume_last_success_timestamp_seconds" + pvcLabels, "60+0x50"},
				{"local_pvc_volume_filesystem_last_success_timestamp_seconds" + pvcLabels, "120+0x50"},
				{"local_pvc_filesystem_last_success_timestamp_seconds" + fsLabels, "180+0x50"},
				{"local_pvc_volume_scrape_success" + pvcLabels, "0+0x50"},
				{"local_pvc_volume_filesystem_scrape_success" + pvcLabels, "0+0x50"},
				{"local_pvc_filesystem_available_ratio" + fsLabels, "0.02+0x16 stale"},
			},
			Query: []queryTest{
				firing("VolumeUsageCritical", "critical", "20m", pvc...), firing("VolumeUsageCritical", "", "31m"),
				firing("VolumeMeasurementFailed", "warning", "15m", pvc...),
				firing("VolumeFilesystemObservationFailed", "warning", "15m", pvc...),
				firing("FilesystemAvailableSpaceCritical", "critical", "8m", fs...), firing("FilesystemAvailableSpaceCritical", "", "17m"),
				firing("VolumeMeasurementStale", "", "36m"), firing("VolumeMeasurementStale", "warning", "37m", pvc...),
				firing("VolumeFilesystemObservationStale", "warning", "38m", pvc...),
				firing("FilesystemObservationStale", "warning", "39m", fs...),
			},
		},
		{
			Name: "Zero timestamps never produce stale ages or retained pressure",
			Series: []series{up,
				{"local_pvc_volume_last_success_timestamp_seconds" + pvcLabels, "0+0x100"},
				{"local_pvc_volume_filesystem_last_success_timestamp_seconds" + pvcLabels, "0+0x100"},
				{"local_pvc_filesystem_last_success_timestamp_seconds" + fsLabels, "0+0x100"},
				{"local_pvc_volume_scrape_success" + pvcLabels, "0+0x100"},
				{"local_pvc_used_ratio" + pvcLabels, "0.99+0x100"},
				{"local_pvc_capacity_bytes" + pvcLabels, "100+0x100"},
			},
			Query: []queryTest{
				firing("VolumeMeasurementStale", "", "45m"), firing("VolumeFilesystemObservationStale", "", "45m"),
				firing("FilesystemObservationStale", "", "45m"), firing("VolumeUsageCritical", "", "45m"),
				firing("VolumeMeasurementFailed", "warning", "45m", pvc...),
			},
		},
		{
			Name: "Discovery is only failed after attempts; stalled collection recovers",
			Series: []series{
				up, {"local_pvc_discovery_success" + targetLabels, "0+0x64 1+0x5"},
				{"local_pvc_last_scrape_attempt_timestamp_seconds" + targetLabels, "0+0x20 1260+0x43 3900+0x5"},
			},
			Query: []queryTest{
				firing("ExporterDiscoveryFailed", "", "20m"), firing("ExporterCollectionStale", "", "20m"),
				firing("ExporterDiscoveryFailed", "", "30m"), firing("ExporterDiscoveryFailed", "warning", "31m", target...),
				firing("ExporterCollectionStale", "", "56m"), firing("ExporterCollectionStale", "critical", "57m", target...),
				firing("ExporterDiscoveryFailed", "", "65m"), firing("ExporterCollectionStale", "", "65m"),
			},
		},
		{
			Name: "Target down is scoped and blocks storage alerts until it recovers",
			Series: []series{
				{"up" + targetLabels, "1+0x8 0+0x5 1+0x10"},
				{"up" + labels("job", "unrelated", "instance", "worker-a", "cluster", "edge"), "0+0x100"},
				{"up" + labels("job", "pvc", "instance", "worker-a", "cluster", "other"), "1+0x100"},
				{"local_pvc_used_ratio" + pvcLabels, "1.1+0x100"},
				{"local_pvc_capacity_bytes" + pvcLabels, "100+0x100"},
				{"local_pvc_volume_last_success_timestamp_seconds" + pvcLabels, ts},
			},
			Query: []queryTest{
				firing("VolumeUsageCritical", "critical", "5m", pvc...),
				firing("VolumeUsageCritical", "", "9m"), firing("ExporterDown", "", "13m"),
				firing("ExporterDown", "critical", "14m", target...), firing("ExporterDown", "", "15m"),
				firing("VolumeUsageCritical", "", "19m"), firing("VolumeUsageCritical", "critical", "20m", pvc...),
			},
		},
	}
	return cases
}

func customAlertCases() []scenario {
	target := []string{"job", "pvc-custom", "instance", "lab-worker", "cluster", "edge \"west\"\\sample"}
	pvc := append(append([]string{}, target...), "namespace", "exporter",
		"exported_namespace", "tenant", "exported_node", "storage-worker",
		"persistentvolumeclaim", "db", "persistentvolume", "pv-db", "volume_type", "local", "storageclass", "local-path")
	capacity := "edge:pvc_capacity_mib" + labels(pvc...)
	routing := []string{"team", "platform"}
	expect := append(append([]string{}, pvc...), routing...)
	alertIdentity := map[string]string{"severity": "warning", "team": "platform"}
	for i := 0; i < len(pvc); i += 2 {
		alertIdentity[pvc[i]] = pvc[i+1]
	}
	return []scenario{
		{
			Name: "Custom thresholds, metric prefix, unit, identifying labels and annotations",
			Series: []series{
				{"up" + labels(target...), "1+0x12 stale"},
				{capacity, "2000+0x20"},
				{"edge:pvc_used_ratio" + labels(pvc...), "0.6+0x2 0.75+0x15"},
				{"edge:pvc_volume_last_success_timestamp_seconds" + labels(pvc...), "60+0x20"},
			},
			Query: []queryTest{
				firing("VolumeUsageWarning", "", "1m"), firing("VolumeUsageWarning", "warning", "2m", expect...),
				firing("VolumeUsageWarning", "", "3m"), firing("VolumeUsageCritical", "critical", "4m", expect...),
				firing("VolumeUsageCritical", "", "5m"),
			},
			Alerts: []alertTest{{
				Name: "LocalPVCVolumeUsageWarning", EvalTime: "2m",
				Expected: []alertSample{{Labels: alertIdentity, Annotations: map[string]string{
					"summary":     "Declared Capacity Usage on PVC tenant/db (PV pv-db) on storage-worker",
					"description": "The latest known valid declared capacity usage for PVC tenant/db (PV pv-db) on storage-worker via pvc-custom/lab-worker is 60% (threshold >= 60%). Inspect directory growth and verify the PV size and any enforced quota.",
					"runbook_url": "https://github.com/alvarorg14/local-pvc-exporter/blob/main/docs/monitoring.md#alert-troubleshooting",
				}}},
			}},
		},
		{
			Name: "Optional target absence respects scope and clears when targets return",
			Series: []series{
				{"up" + labels("job", "pvc-custom", "cluster", "elsewhere", "instance", "other"), "1+0x12"},
				{"up" + labels(target...), "_ _ _ 1+0x9"},
			},
			Query: []queryTest{
				firing("ExporterNoTargets", "", "1m"),
				firing("ExporterNoTargets", "critical", "2m", append([]string{"job", "pvc-custom", "cluster", "edge \"west\"\\sample"}, routing...)...),
				firing("ExporterNoTargets", "", "3m"),
			},
		},
	}
}
