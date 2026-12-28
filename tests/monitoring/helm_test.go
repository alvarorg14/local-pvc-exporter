//go:build monitoring

package monitoring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/util/yaml"
)

const chart = "../../charts/local-pvc-exporter"

const ruleValues = `
prometheusRule:
  enabled: true
  targetSelector:
    job: pvc
`

const customValues = `
fullnameOverride: a-very-long-exporter-release-name-for-resource-name-length-testing
metricPrefix: edge:pvc
unit: mib
dashboards:
  enabled: true
  namespace: grafana
  datasourceUid: lab-prometheus
  pvcNamespaceLabel: exported_namespace
  nodeLabel: exported_node
  labels:
    grafana_dashboard: null
    company_dashboard: storage
  annotations:
    grafana_folder: Storage
prometheusRule:
  enabled: true
  namespace: prometheus
  labels:
    release: kube-prometheus-stack
  targetSelector:
    job: pvc-custom
    cluster: 'edge "west"\sample'
  additionalAlertLabels:
    team: platform
  pvcNamespaceLabel: exported_namespace
  nodeLabel: exported_node
  freshnessThresholdSeconds: 240
  collectionStaleAfterSeconds: 300
  rules:
    pvcUsage:
      warningThreshold: 0.6
      criticalThreshold: 0.75
      warningFor: 2m
      criticalFor: 1m
    filesystemInodes:
      enabled: false
    noTargets:
      enabled: true
      for: 2m
`

type dashboard struct {
	ID            *int
	UID, Title    string
	SchemaVersion int
	Tags          []string
	Templating    struct{ List []variable }
	Panels        []struct {
		ID          int
		Type, Title string
		GridPos     struct{ X, Y, W, H int }
		Datasource  datasource
		Targets     []struct {
			Expr, RefID string
			Datasource  datasource
		}
	}
}

type datasource struct{ Type, UID string }

type variable struct {
	Name, Type, Definition string
	Datasource             datasource
	Query                  json.RawMessage
	Current                struct{ Text, Value string }
	Options                []struct {
		Text, Value string
		Selected    bool
	}
	AllValue          string
	Multi, IncludeAll bool
}

type resource struct {
	APIVersion, Kind string
	Metadata         struct {
		Name, Namespace     string
		Labels, Annotations map[string]string
	}
	Spec, Rules, Subjects, RoleRef json.RawMessage
	Data                           map[string]string
}

type rule struct {
	Alert       string            `json:"alert"`
	Expr        string            `json:"expr"`
	For         string            `json:"for"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
}

type ruleFile struct {
	Groups []struct {
		Name  string `json:"name"`
		Rules []rule `json:"rules"`
	} `json:"groups"`
}

func command(t *testing.T, name string, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func mustCommand(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	output, err := command(t, name, args...)
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, output)
	}
	return output
}

func writeFile(t *testing.T, dir, filename string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, filename)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func render(t *testing.T, source, values string) ([]byte, error) {
	t.Helper()
	args := []string{"template", "smoke", source, "--namespace", "exporter"}
	if values != "" {
		args = append(args, "-f", writeFile(t, t.TempDir(), "values.yaml", []byte(values)))
	}
	return command(t, "helm", args...)
}

func decode(t *testing.T, source, values string) map[string][]resource {
	t.Helper()
	output, err := render(t, source, values)
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, output)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(output), 4096)
	resources := make(map[string][]resource)
	for {
		var obj resource
		if err := decoder.Decode(&obj); err != nil {
			if errors.Is(err, io.EOF) {
				return resources
			}
			t.Fatal(err)
		}
		if obj.Kind != "" {
			resources[obj.Kind] = append(resources[obj.Kind], obj)
		}
	}
}

func dashboards(t *testing.T) map[string]dashboard {
	t.Helper()
	files := map[string]string{
		"persistent-volumes.json":  "local-pvc-volumes",
		"backing-filesystems.json": "local-pvc-filesystems",
		"exporter-health.json":     "local-pvc-exporter-health",
	}
	result := make(map[string]dashboard, len(files))
	for file, uid := range files {
		raw, err := os.ReadFile(filepath.Join(chart, "dashboards", file))
		if err != nil {
			t.Fatal(err)
		}
		var dash dashboard
		if err := json.Unmarshal(raw, &dash); err != nil {
			t.Fatal(err)
		}
		if dash.UID != uid {
			t.Fatalf("%s UID = %q, want %s", file, dash.UID, uid)
		}
		result[file] = dash
	}
	return result
}

func readRules(t *testing.T, resources map[string][]resource) ruleFile {
	t.Helper()
	items := resources["PrometheusRule"]
	if len(items) != 1 || items[0].APIVersion != "monitoring.coreos.com/v1" {
		t.Fatalf("want one PrometheusRule, got %+v", items)
	}
	var file ruleFile
	if err := json.Unmarshal(items[0].Spec, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Groups) != 1 || len(file.Groups[0].Rules) == 0 {
		t.Fatalf("unexpected Prometheus rule groups: %+v", file.Groups)
	}
	return file
}

func TestMonitoringChart(t *testing.T) {
	baseline := decode(t, chart, "")
	longNameBaseline := decode(t, chart, "fullnameOverride: a-very-long-exporter-release-name-for-resource-name-length-testing")
	policy := decode(t, chart, ruleValues)
	custom := decode(t, chart, customValues)
	onlyDashboards := decode(t, chart, "dashboards: {enabled: true}")
	onlyMonitor := decode(t, chart, "serviceMonitor: {enabled: true}")
	reused := decode(t, chart, "dashboards: null\nprometheusRule: null")
	for _, tt := range []struct {
		name           string
		resources      map[string][]resource
		dash, rule, sm int
	}{
		{"default", baseline, 0, 0, 0}, {"dashboards only", onlyDashboards, 3, 0, 0},
		{"rules only", policy, 0, 1, 0}, {"both", custom, 3, 1, 0},
		{"reused values", reused, 0, 0, 0}, {"ServiceMonitor only", onlyMonitor, 0, 0, 1},
		{"all three", decode(t, chart, customValues+"\nserviceMonitor: {enabled: true}\n"), 3, 1, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for kind, want := range map[string]int{"ConfigMap": tt.dash, "PrometheusRule": tt.rule, "ServiceMonitor": tt.sm} {
				if got := len(tt.resources[kind]); got != want {
					t.Errorf("%s count = %d, want %d", kind, got, want)
				}
			}
			rbacBaseline := baseline
			if tt.dash == 3 && tt.rule == 1 {
				rbacBaseline = longNameBaseline
			}
			for _, kind := range []string{"ClusterRole", "ClusterRoleBinding", "Role", "RoleBinding", "ServiceAccount"} {
				if !reflect.DeepEqual(tt.resources[kind], rbacBaseline[kind]) {
					t.Errorf("%s differs from the baseline", kind)
				}
			}
		})
	}
	if count := len(readRules(t, policy).Groups[0].Rules); count != 14 {
		t.Errorf("default rule count = %d, want 14", count)
	}
	for _, cm := range onlyDashboards["ConfigMap"] {
		if cm.Metadata.Namespace != "exporter" || cm.Metadata.Labels["grafana_dashboard"] != "1" {
			t.Errorf("unexpected default dashboard metadata: %+v", cm.Metadata)
		}
	}
	r := custom["PrometheusRule"][0]
	if r.Metadata.Namespace != "prometheus" || r.Metadata.Labels["release"] != "kube-prometheus-stack" {
		t.Errorf("unexpected rule metadata: %+v", r.Metadata)
	}
	rules := readRules(t, custom).Groups[0].Rules
	if len(rules) != 13 {
		t.Errorf("custom rule count = %d, want 13", len(rules))
	}
	for _, rule := range rules {
		if strings.Contains(rule.Alert, "InodeUsage") || rule.Labels["team"] != "platform" ||
			!strings.Contains(rule.Expr, `cluster="edge \"west\"\\sample"`) || !strings.Contains(rule.Expr, `job="pvc-custom"`) ||
			strings.Contains(rule.Expr, "local_pvc_") {
			t.Errorf("custom rule configuration not applied: %+v", rule)
		}
		if rule.Alert == "LocalPVCVolumeUsageWarning" {
			for _, expected := range []string{"edge:pvc_capacity_mib", ">= 0.6", "< 0.75", "< 240"} {
				if !strings.Contains(rule.Expr, expected) {
					t.Errorf("warning missing %q in %s", expected, rule.Expr)
				}
			}
			if rule.For != "2m" || !strings.Contains(rule.Annotations["summary"], "$labels.exported_namespace") ||
				!strings.Contains(rule.Annotations["summary"], "$labels.exported_node") {
				t.Errorf("unexpected warning configuration: %+v", rule)
			}
		}
	}
	var disabled strings.Builder
	disabled.WriteString(ruleValues + "  rules:\n")
	for _, key := range []string{"pvcUsage", "filesystemAvailable", "filesystemInodes", "exporterDown", "noTargets",
		"discoveryFailed", "collectionStale", "volumeMeasurementFailed", "volumeFilesystemObservationFailed",
		"volumeMeasurementStale", "volumeFilesystemObservationStale", "filesystemObservationStale"} {
		disabled.WriteString("    " + key + ": {enabled: false}\n")
	}
	if got := decode(t, chart, disabled.String())["PrometheusRule"]; len(got) != 0 {
		t.Error("all rules disabled should omit the PrometheusRule")
	}
}

func TestMonitoringChartRejectsInvalidSettings(t *testing.T) {
	for _, tt := range []struct{ values, want string }{
		{"prometheusRule: {enabled: true}", "requires a non-empty job"},
		{"prometheusRule: {enabled: true, targetSelector: {job: ''}}", "targetSelector"},
		{"prometheusRule: {targetSelector: {bad-label: pvc}}", "bad-label"},
		{ruleValues + "  rules: {pvcUsage: {warningThreshold: 0.99}}", "threshold ordering"},
		{ruleValues + "  rules: {filesystemAvailable: {warningThreshold: 0.03}}", "threshold ordering"},
		{ruleValues + "  rules: {filesystemInodes: {warningThreshold: 0.97}}", "threshold ordering"},
		{ruleValues + "  rules: {pvcUsage: {criticalThreshold: 1.1}}", "criticalThreshold"},
		{ruleValues + "  rules: {exporterDown: {for: 0m}}", "exporterDown"},
		{ruleValues + "  rules: {exporterDown: {for: 5m1h}}", "exporterDown"},
		{ruleValues + "  freshnessThresholdSeconds: 0", "freshnessThresholdSeconds"},
		{ruleValues + "  collectionStaleAfterSeconds: -2", "collectionStaleAfterSeconds"},
		{ruleValues + "  additionalAlertLabels: {severity: ignored}", "cannot overwrite severity"},
		{ruleValues + "  additionalAlertLabels: {persistentvolumeclaim: ignored}", "cannot overwrite persistentvolumeclaim"},
		{ruleValues + "  additionalAlertLabels: {job: ignored}", "cannot overwrite job"},
		{"dashboards: {enabled: 'true'}", "enabled"},
		{"dashboards: {nodeLabel: hostname}", "nodeLabel"},
		{"prometheusRule: {pvcNamespaceLabel: exporter}", "pvcNamespaceLabel"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			out, err := render(t, chart, tt.values)
			if err == nil || !strings.Contains(string(out), tt.want) {
				t.Errorf("helm returned %v, want %q: %s", err, tt.want, out)
			}
		})
	}
}

func TestPackagedDashboardConfigMaps(t *testing.T) {
	dir := t.TempDir()
	mustCommand(t, "helm", "package", chart, "--destination", dir)
	packages, err := filepath.Glob(filepath.Join(dir, "*.tgz"))
	if err != nil || len(packages) != 1 {
		t.Fatalf("packaged charts = %v, %v", packages, err)
	}
	configMaps := decode(t, packages[0], customValues)["ConfigMap"]
	originals := dashboards(t)
	if len(configMaps) != len(originals) {
		t.Fatalf("want %d ConfigMaps, got %d", len(originals), len(configMaps))
	}
	names, files := map[string]bool{}, map[string]bool{}
	for _, cm := range configMaps {
		meta := cm.Metadata
		if len(meta.Name) > 63 || names[meta.Name] || meta.Namespace != "grafana" ||
			meta.Labels["company_dashboard"] != "storage" || meta.Labels["grafana_dashboard"] != "" ||
			meta.Labels["app.kubernetes.io/managed-by"] != "Helm" || meta.Annotations["grafana_folder"] != "Storage" ||
			len(cm.Data) != 1 {
			t.Errorf("unexpected dashboard ConfigMap metadata: %+v", meta)
		}
		names[meta.Name] = true
		for file, raw := range cm.Data {
			if files[file] || len(raw) >= 1<<20 || originals[file].UID == "" {
				t.Errorf("unexpected dashboard document %s (size %d)", file, len(raw))
			}
			files[file] = true
			var dash dashboard
			if err := json.Unmarshal([]byte(raw), &dash); err != nil {
				t.Fatal(err)
			}
			if dash.UID != originals[file].UID || !reflect.DeepEqual(dash.Panels, originals[file].Panels) {
				t.Errorf("provisioned dashboard %s differs from canonical panels or UID", file)
			}
			defaults := map[string]string{
				"datasource": "lab-prometheus", "metric_prefix": "edge:pvc", "storage_unit": "1048576",
				"pvc_namespace_label": "exported_namespace", "node_label": "exported_node",
			}
			for _, v := range dash.Templating.List {
				if want, ok := defaults[v.Name]; ok && v.Current.Value != want {
					t.Errorf("dashboard %s variable %s = %q, want %q", file, v.Name, v.Current.Value, want)
				}
				if v.Name == "storage_unit" && v.Current.Text != "mib" {
					t.Errorf("storage unit text = %q, want mib", v.Current.Text)
				}
			}
		}
	}
}
