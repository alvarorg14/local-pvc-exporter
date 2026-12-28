//go:build monitoring

package monitoring

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const prometheusDatasource = "prometheus"

var (
	variableRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::([a-z]+))?\}`)
	labelValues = regexp.MustCompile(`^label_values\((.+), ([^,]+)\)$`)
)

func TestDashboardStructure(t *testing.T) {
	titles := map[string]string{
		"local-pvc-volumes":         "Persistent Volumes",
		"local-pvc-filesystems":     "Backing Filesystems",
		"local-pvc-exporter-health": "Exporter Health",
	}
	for file, dash := range dashboards(t) {
		t.Run(file, func(t *testing.T) {
			if dash.ID != nil || dash.Title != "Local PVC Exporter / "+titles[dash.UID] || dash.SchemaVersion < 1 {
				t.Errorf("unexpected dashboard identity: %v, %s, schema %d", dash.ID, dash.Title, dash.SchemaVersion)
			}
			for _, tag := range []string{"local-pvc-exporter", "kubernetes", "storage", "prometheus"} {
				if !slices.Contains(dash.Tags, tag) {
					t.Errorf("missing dashboard tag %q", tag)
				}
			}
			required := map[string]bool{"datasource": false, "metric_prefix": false, "cluster": false, "job": false, "instance": false}
			for _, v := range dash.Templating.List {
				if _, ok := required[v.Name]; ok {
					required[v.Name] = true
				}
				if v.Name == "datasource" && (v.Type != "datasource" || string(v.Query) != `"prometheus"` || v.Current.Value != "") {
					t.Errorf("invalid datasource variable: %+v", v)
				}
				if v.Type == "query" && v.Datasource != (datasource{prometheusDatasource, "${datasource}"}) {
					t.Errorf("variable %s has invalid datasource: %+v", v.Name, v.Datasource)
				}
				if v.Name == "job" && (v.Multi || v.IncludeAll) {
					t.Error("job must default to one scrape job")
				}
				if v.Name == "cluster" && (!v.IncludeAll || v.AllValue != ".*") {
					t.Error("cluster All must match missing labels")
				}
			}
			for name, found := range required {
				if !found {
					t.Errorf("missing variable %s", name)
				}
			}
			ids := map[int]bool{}
			positions := map[[2]int]int{}
			for _, p := range dash.Panels {
				pos := p.GridPos
				if p.ID < 1 || ids[p.ID] || pos.X < 0 || pos.Y < 0 || pos.W < 1 || pos.H < 1 || pos.X+pos.W > 24 {
					t.Fatalf("invalid panel ID or position: %s (%d) %+v", p.Title, p.ID, pos)
				}
				ids[p.ID] = true
				for y := pos.Y; y < pos.Y+pos.H; y++ {
					for x := pos.X; x < pos.X+pos.W; x++ {
						cell := [2]int{x, y}
						if prev, exists := positions[cell]; exists {
							t.Fatalf("panel %d overlaps panel %d at %v", p.ID, prev, cell)
						}
						positions[cell] = p.ID
					}
				}
				if p.Type == "row" {
					continue
				}
				if p.Type != "stat" && p.Type != "table" && p.Type != "timeseries" {
					t.Errorf("unexpected visualization %q", p.Type)
				}
				if p.Datasource != (datasource{prometheusDatasource, "${datasource}"}) || len(p.Targets) == 0 {
					t.Errorf("invalid datasource or missing query on %s", p.Title)
				}
				for _, target := range p.Targets {
					if target.Datasource.UID != "" && target.Datasource != p.Datasource {
						t.Errorf("target %s overrides the dashboard datasource", target.RefID)
					}
					if strings.Contains(target.Expr, "local_pvc_") || strings.Contains(target.Expr, "or vector(0)") {
						t.Errorf("query %s bypasses prefix or fabricates missing data", target.RefID)
					}
				}
			}
		})
	}
}

func interpolate(t *testing.T, expression string, vars map[string]string) string {
	t.Helper()
	return variableRef.ReplaceAllStringFunc(expression, func(ref string) string {
		groups := variableRef.FindStringSubmatch(ref)
		key := groups[1]
		if groups[2] == "text" {
			key += ":text"
		}
		if value, ok := vars[key]; ok {
			return value
		}
		t.Fatalf("unbound dashboard variable %s in %s", ref, expression)
		return ""
	})
}

func dashboardDefaults(d dashboard) map[string]string {
	vars := map[string]string{"__range": "30m", "__rate_interval": "5m", "job": "pvc"}
	for _, v := range d.Templating.List {
		switch v.Type {
		case "textbox", "custom":
			vars[v.Name] = v.Current.Value
			vars[v.Name+":text"] = v.Current.Text
		case "query":
			if v.IncludeAll {
				vars[v.Name] = v.AllValue
			}
		}
	}
	return vars
}

func TestDashboardPromQL(t *testing.T) {
	units := map[string]string{"bytes": "1", "kib": "1024", "mib": "1048576", "gib": "1073741824"}
	for file, dash := range dashboards(t) {
		t.Run(file, func(t *testing.T) {
			variants := []map[string]string{dashboardDefaults(dash)}
			for unit, multiplier := range units {
				values := dashboardDefaults(dash)
				maps.Copy(values, map[string]string{
					"metric_prefix": "custom:pvc", "storage_unit": multiplier, "storage_unit:text": unit,
					"pvc_namespace_label": "exported_namespace", "node_label": "exported_node",
					"cluster": "(east|west)", "instance": "(worker-1|worker-2)", "node": "(kube-1|kube-2)",
					"namespace": "(db|web)", "filesystem_id": "(fs1|fs2)", "persistentvolumeclaim": "(data|cache)",
				})
				variants = append(variants, values)
			}
			var cases []scenario
			for i, vars := range variants {
				var queries []queryTest
				for _, p := range dash.Panels {
					for _, q := range p.Targets {
						queries = append(queries, queryTest{Expr: interpolate(t, q.Expr, vars), EvalTime: "30m"})
					}
				}
				for _, v := range dash.Templating.List {
					if v.Type != "query" {
						continue
					}
					parts := labelValues.FindStringSubmatch(interpolate(t, v.Definition, vars))
					if len(parts) != 3 {
						t.Fatalf("invalid label_values on %s", v.Name)
					}
					// label_values is Grafana syntax. Check the underlying selector and label.
					expr := fmt.Sprintf("count by (%s) (%s)", parts[2], parts[1])
					queries = append(queries, queryTest{Expr: expr, EvalTime: "30m"})
				}
				cases = append(cases, scenario{Name: fmt.Sprintf("dashboard query variant %d", i), Query: queries})
			}
			if file == "persistent-volumes.json" {
				cases = append(cases, pvcQueryCases(t, dash)...)
			}
			if file == "backing-filesystems.json" {
				cases = append(cases, filesystemQueryCase(t, dash))
			}
			if file == "exporter-health.json" {
				cases = append(cases, healthQueryCase(t, dash))
			}
			promtoolTest(t, t.TempDir(), nil, cases)
		})
	}
}

func panelQuery(t *testing.T, d dashboard, title, ref string, vars map[string]string) string {
	t.Helper()
	for _, panel := range d.Panels {
		if panel.Title == title {
			for _, q := range panel.Targets {
				if q.RefID == ref {
					return interpolate(t, q.Expr, vars)
				}
			}
		}
	}
	t.Fatalf("no query %s for %s", ref, title)
	return ""
}

func pvcQueryCases(t *testing.T, d dashboard) []scenario {
	// Shared filesystems in the first two PVCs, colliding IDs on other nodes/clusters,
	// and a missing cluster label on one target. The last PVC has no mapping or data.
	type pvc struct{ cluster, instance, node, ns, name, fs, space string }
	volumes := []pvc{
		{"west", "a", "node1", "db", "data", "fs1", "12"},
		{"west", "a", "node1", "web", "data", "fs1", "12"},
		{"west", "b", "node2", "db", "data", "fs1", "20"},
		{"east", "a", "node1", "db", "data", "fs1", "8"},
		{"", "a", "node1", "db", "data", "fs1", "30"},
		{"west", "a", "node1", "db", "missing", "", ""},
	}
	units := map[string]float64{"bytes": 1, "kib": 1024, "mib": 1048576, "gib": 1073741824}
	var cases []scenario
	for unit, multiplier := range units {
		vars := dashboardDefaults(d)
		vars["storage_unit"], vars["storage_unit:text"] = fmt.Sprintf("%.0f", multiplier), unit
		prefix, ns, node := "local_pvc_", "namespace", "node"
		if unit != "bytes" {
			prefix, ns, node = "custom:pvc_", "exported_namespace", "exported_node"
			vars["metric_prefix"], vars["pvc_namespace_label"], vars["node_label"] = "custom:pvc", ns, node
		}
		var seriesInput []series
		var results []sample
		seen := map[string]bool{}
		for _, v := range volumes {
			target := []string{"job", "pvc", "instance", v.instance, node, v.node}
			if v.cluster != "" {
				target = append(target, "cluster", v.cluster)
			}
			identity := append(append([]string{}, target...), ns, v.ns, "persistentvolumeclaim", v.name,
				"persistentvolume", "pv-"+v.ns+"-"+v.name, "storageclass", "local-path", "volume_type", "local")
			seriesInput = append(seriesInput, series{prefix + "volume_scrape_success" + labels(identity...), "0 0"})
			if v.fs == "" {
				continue
			}
			fsIdentity := labels(append(target, "filesystem_id", v.fs)...)
			mapping := append(identity, "filesystem_id", v.fs)
			raw := fmt.Sprintf("%s %s", v.space, v.space)
			if !seen[fsIdentity] {
				seen[fsIdentity] = true
				seriesInput = append(seriesInput, series{prefix + "filesystem_available_" + unit + fsIdentity, raw})
			}
			seriesInput = append(seriesInput, series{prefix + "volume_filesystem_info" + labels(mapping...), "1 1"})
			expected := tableLabels("Available", []string{
				v.ns, v.name, v.node, "pv-" + v.ns + "-" + v.name, "local-path", "local", v.cluster, "pvc", v.instance, v.fs,
			}, append(mapping, "pvc_namespace", v.ns, "storage_node", v.node)...)
			var space float64
			if _, err := fmt.Sscan(v.space, &space); err != nil {
				t.Fatal(err)
			}
			results = append(results, sample{expected, space * multiplier})
		}
		query := panelQuery(t, d, "Shared backing space by PVC", "A", vars)
		vars["cluster"], vars["namespace"] = "(east|west)", "(db|web)"
		filteredQuery := panelQuery(t, d, "Shared backing space by PVC", "A", vars)
		cases = append(cases, scenario{Name: "filesystem joins and conversion to bytes from " + unit, Series: seriesInput,
			Query: []queryTest{
				{Expr: query, EvalTime: "1m", Expected: results},
				{Expr: filteredQuery, EvalTime: "1m", Expected: results[:4]},
			}})
	}
	return cases
}

func filesystemQueryCase(t *testing.T, d dashboard) scenario {
	vars := dashboardDefaults(d)
	vars["namespace"] = "entirely-unrelated"
	fs := []string{"job", "pvc", "instance", "a", "node", "n1", "filesystem_id", "fs1"}
	key := []string{"n1", "fs1", "", "pvc", "a"}
	fields := append(fs, "storage_node", "n1")
	return scenario{
		Name: "Filesystem capacity and mapping counts ignore association namespace filters",
		Series: []series{
			{"local_pvc_filesystem_capacity_bytes" + labels(fs...), "250 250"},
			{"local_pvc_filesystem_scrape_success" + labels(fs...), "1 1"},
			{"local_pvc_volume_filesystem_info" + labels(append(fs, "namespace", "one", "persistentvolumeclaim", "data")...), "1 1"},
			{"local_pvc_volume_filesystem_info" + labels(append(fs, "namespace", "two", "persistentvolumeclaim", "data")...), "1 1"},
		},
		Query: []queryTest{
			{Expr: panelQuery(t, d, "Observed backing filesystems", "B", vars), EvalTime: "1m",
				Expected: []sample{{tableLabels("Capacity", key, fields...), 250}}},
			{Expr: panelQuery(t, d, "Observed backing filesystems", "L", vars), EvalTime: "1m",
				Expected: []sample{{tableLabels("Fresh PVC mappings", key, fields...), 2}}},
			{Expr: panelQuery(t, d, "Mapped PVCs", "A", vars), EvalTime: "1m"},
		},
	}
}

func healthQueryCase(t *testing.T, d dashboard) scenario {
	vars := dashboardDefaults(d)
	target := labels("job", "pvc", "instance", "a")
	pvc := labels("job", "pvc", "instance", "a", "node", "n1", "namespace", "one", "persistentvolumeclaim", "missing")
	return scenario{
		Name: "Counter reset, zero PVC count, and never-successful observation age",
		Series: []series{
			{"local_pvc_scrape_errors_total" + target, "0 1 4 0 2 4"},
			{"local_pvc_scrape_volumes" + target, "0+0x5"},
			{"local_pvc_last_scrape_timestamp_seconds" + target, "0 60+60x4"},
			{"local_pvc_volume_last_success_timestamp_seconds" + pvc, "0+0x5"},
		},
		Query: []queryTest{
			{Expr: panelQuery(t, d, "Errors in selected range", "A", vars), EvalTime: "5m", Expected: []sample{{"{}", 8}}},
			{Expr: panelQuery(t, d, "Known monitored PVCs", "A", vars), EvalTime: "5m", Expected: []sample{{"{}", 0}}},
			{Expr: panelQuery(t, d, "PVC observation status and age", "B", vars), EvalTime: "5m",
				Expected: []sample{{tableLabels("Last successful directory walk",
					[]string{"one", "missing", "n1", "", "", "", "", "pvc", "a"},
					"job", "pvc", "instance", "a", "node", "n1", "namespace", "one",
					"persistentvolumeclaim", "missing", "storage_node", "n1", "pvc_namespace", "one"), -1}}},
		},
	}
}

func tableLabels(column string, key []string, fields ...string) string {
	return labels(append(fields, "monitoring_column", column, "monitoring_key", strings.Join(key, "\x1f"))...)
}
