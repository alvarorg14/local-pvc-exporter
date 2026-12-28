//go:build integration

package integration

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
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestChartDefaultsAndReusedValues(t *testing.T) {
	for _, tt := range []struct {
		name, values, fullname, tag string
	}{
		{name: "default", fullname: "pvc-exporter-local-pvc-exporter"},
		{
			name: "missing new settings with custom name and image",
			values: `
discovery: null
probes: null
networkPolicy: null
dashboards: null
prometheusRule: null
hostRootRecursiveReadOnly: null
serviceMonitor:
  honorLabels: null
  relabelings: null
  metricRelabelings: null
fullnameOverride: previous-exporter
image:
  tag: custom
`,
			fullname: "previous-exporter", tag: ":custom",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			objects := decodeChart(t, tt.values)
			for _, kind := range []string{"NetworkPolicy", "ServiceMonitor", "ConfigMap", "PrometheusRule"} {
				if _, exists := objects[kind]; exists {
					t.Errorf("unexpected %s", kind)
				}
			}
			ds := chartObject[appsv1.DaemonSet](t, objects, "DaemonSet")
			c := ds.Spec.Template.Spec.Containers[0]
			service := chartObject[corev1.Service](t, objects, "Service")
			if ds.Name != tt.fullname || service.Name != tt.fullname || !strings.HasSuffix(c.Image, tt.tag) {
				t.Errorf("got DaemonSet %s, Service %s, image %s", ds.Name, service.Name, c.Image)
			}
			checkChartPorts(t, c, service.Spec.Ports[0], 8080, 8080)
			checkProbe(t, c.LivenessProbe, "/healthz", 10, 30, 1, 3, 1)
			checkProbe(t, c.ReadinessProbe, "/readyz", 5, 10, 1, 3, 1)
			checkMount(t, c, "")
			for _, arg := range c.Args {
				if strings.HasPrefix(arg, "--include-") || strings.HasPrefix(arg, "--exclude-") || strings.HasPrefix(arg, "--volume-types=") {
					t.Errorf("default pod passes a filter flag to its image: %s", arg)
				}
			}
		})
	}
}

func TestChartFilterArguments(t *testing.T) {
	var values strings.Builder
	values.WriteString("discovery:\n")
	var args []string
	for _, tt := range []struct {
		key, flag, entries, arg string
	}{
		{"includeNamespaces", "include-namespaces", `["database", "monitoring"]`, "database,monitoring"},
		{"excludeNamespaces", "exclude-namespaces", `["kube-system"]`, "kube-system"},
		{"includeStorageClasses", "include-storage-classes", `["local-path", "@none"]`, "local-path,@none"},
		{"excludeStorageClasses", "exclude-storage-classes", `["temporary-storage"]`, "temporary-storage"},
		{"volumeTypes", "volume-types", `["local", "hostpath"]`, "local,hostpath"},
		{"includePaths", "include-paths", `["/mnt/storage # active", "/var/local"]`, "/mnt/storage # active,/var/local"},
		{"excludePaths", "exclude-paths", `["/mnt/storage # active/temporary/$(NODE_NAME)"]`, "/mnt/storage # active/temporary/$$(NODE_NAME)"},
	} {
		arg := "--" + tt.flag + "=" + tt.arg
		line := "  " + tt.key + ": " + tt.entries + "\n"
		values.WriteString(line)
		args = append(args, arg)
		t.Run(tt.key, func(t *testing.T) {
			ds := chartObject[appsv1.DaemonSet](t, decodeChart(t, "discovery:\n"+line), "DaemonSet")
			if got := ds.Spec.Template.Spec.Containers[0].Args; !slices.Contains(got, arg) {
				t.Errorf("args %v do not contain %q", got, arg)
			}
		})
	}
	ds := chartObject[appsv1.DaemonSet](t, decodeChart(t, values.String()), "DaemonSet")
	for _, arg := range args {
		if got := ds.Spec.Template.Spec.Containers[0].Args; !slices.Contains(got, arg) {
			t.Errorf("args %v do not contain %q", got, arg)
		}
	}
}

func TestChartCustomPortsAndMonitoring(t *testing.T) {
	objects := decodeChart(t, `
listenAddress: "[::]:9090"
service:
  port: 8181
probes:
  liveness:
    initialDelaySeconds: 0
    periodSeconds: 31
    timeoutSeconds: 2
    failureThreshold: 4
  readiness:
    initialDelaySeconds: 0
    periodSeconds: 12
    timeoutSeconds: 3
    failureThreshold: 5
    successThreshold: 2
serviceMonitor:
  enabled: true
  honorLabels: true
  namespace: monitoring
  labels:
    release: prometheus
  relabelings:
    - targetLabel: cluster
      replacement: cluster-one
  metricRelabelings:
    - sourceLabels: [__name__]
      regex: local_pvc_inodes_used
      action: drop
extraArgs:
  - --du-concurrency=2
extraEnv:
  - name: DU_CONCURRENCY
    value: "invalid but overridden"
networkPolicy:
  enabled: true
  ingressFrom:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: monitoring
      podSelector:
        matchLabels:
          app.kubernetes.io/name: prometheus
    - ipBlock:
        cidr: 192.0.2.0/24
`)
	ds := chartObject[appsv1.DaemonSet](t, objects, "DaemonSet")
	c := ds.Spec.Template.Spec.Containers[0]
	service := chartObject[corev1.Service](t, objects, "Service")
	checkChartPorts(t, c, service.Spec.Ports[0], 9090, 8181)
	checkProbe(t, c.LivenessProbe, "/healthz", 0, 31, 2, 4, 1)
	checkProbe(t, c.ReadinessProbe, "/readyz", 0, 12, 3, 5, 2)
	if !slices.Contains(c.Args, "--listen-address=[::]:9090") || c.Args[len(c.Args)-1] != "--du-concurrency=2" {
		t.Errorf("unexpected exporter args %v", c.Args)
	}
	if len(c.Env) != 2 || c.Env[1].Name != "DU_CONCURRENCY" {
		t.Errorf("unexpected env %v", c.Env)
	}

	monitor := chartObject[renderedMonitor](t, objects, "ServiceMonitor")
	if monitor.Namespace != "monitoring" || monitor.Labels["release"] != "prometheus" ||
		!slices.Equal(monitor.Spec.NamespaceSelector.MatchNames, []string{namespace}) ||
		!reflect.DeepEqual(monitor.Spec.Selector.MatchLabels, service.Spec.Selector) {
		t.Errorf("unexpected ServiceMonitor selection: %+v", monitor)
	}
	if len(monitor.Spec.Endpoints) != 1 {
		t.Fatalf("want one endpoint, got %+v", monitor.Spec.Endpoints)
	}
	endpoint := monitor.Spec.Endpoints[0]
	if endpoint.Port != "http-metrics" || endpoint.Path != "/metrics" || endpoint.HonorLabels == nil || !*endpoint.HonorLabels {
		t.Errorf("unexpected ServiceMonitor endpoint %+v", endpoint)
	}
	if got := endpoint.Relabelings; len(got) != 1 || got[0]["targetLabel"] != "cluster" || got[0]["replacement"] != "cluster-one" {
		t.Errorf("unexpected relabelings %v", got)
	}
	if got := endpoint.MetricRelabelings; len(got) != 1 || got[0]["action"] != "drop" ||
		got[0]["regex"] != "local_pvc_inodes_used" || !reflect.DeepEqual(got[0]["sourceLabels"], []any{"__name__"}) {
		t.Errorf("unexpected metricRelabelings %v", got)
	}

	policy := chartObject[networkingv1.NetworkPolicy](t, objects, "NetworkPolicy")
	if !reflect.DeepEqual(policy.Spec.PodSelector.MatchLabels, ds.Spec.Selector.MatchLabels) ||
		!slices.Equal(policy.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}) ||
		len(policy.Spec.Egress) != 0 || len(policy.Spec.Ingress) != 1 {
		t.Fatalf("unexpected NetworkPolicy %+v", policy.Spec)
	}
	rule := policy.Spec.Ingress[0]
	if len(rule.Ports) != 1 || rule.Ports[0].Protocol == nil || *rule.Ports[0].Protocol != corev1.ProtocolTCP ||
		rule.Ports[0].Port == nil || rule.Ports[0].Port.IntVal != 9090 {
		t.Errorf("unexpected policy ports %v", rule.Ports)
	}
	if len(rule.From) != 2 || rule.From[0].NamespaceSelector == nil || rule.From[0].PodSelector == nil ||
		rule.From[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "monitoring" ||
		rule.From[0].PodSelector.MatchLabels["app.kubernetes.io/name"] != "prometheus" ||
		rule.From[1].IPBlock == nil || rule.From[1].IPBlock.CIDR != "192.0.2.0/24" {
		t.Errorf("unexpected policy peers %v", rule.From)
	}
}

func TestChartOptionalSecurityAndLabelDefaults(t *testing.T) {
	for _, mode := range []string{"Disabled", "IfPossible", "Enabled"} {
		t.Run(mode, func(t *testing.T) {
			objects := decodeChart(t, "hostRootRecursiveReadOnly: "+mode+"\n")
			ds := chartObject[appsv1.DaemonSet](t, objects, "DaemonSet")
			checkMount(t, ds.Spec.Template.Spec.Containers[0], mode)
		})
	}
	objects := decodeChart(t, `
networkPolicy:
  enabled: true
serviceMonitor:
  enabled: true
  honorLabels: false
`)
	policy := chartObject[networkingv1.NetworkPolicy](t, objects, "NetworkPolicy")
	if policy.Spec.Ingress == nil || len(policy.Spec.Ingress) != 0 || len(policy.Spec.Egress) != 0 ||
		!slices.Equal(policy.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}) {
		t.Errorf("want ingress isolation and an empty allow list, got %+v", policy.Spec)
	}
	monitor := chartObject[renderedMonitor](t, objects, "ServiceMonitor")
	if len(monitor.Spec.Endpoints) != 1 {
		t.Fatalf("want one ServiceMonitor endpoint, got %+v", monitor.Spec.Endpoints)
	}
	endpoint := monitor.Spec.Endpoints[0]
	if endpoint.HonorLabels == nil || *endpoint.HonorLabels || endpoint.Relabelings != nil || endpoint.MetricRelabelings != nil {
		t.Errorf("unexpected label handling defaults: %+v", endpoint)
	}
}

func TestChartRejectsInvalidConfiguration(t *testing.T) {
	for _, tt := range []struct{ values, want string }{
		{`listenAddress: ":0"`, "between 1 and 65535"},
		{`listenAddress: ":65536"`, "between 1 and 65535"},
		{`listenAddress: "::9090"`, "listenAddress"},
		{`listenAddress: "127.0.0.1"`, "listenAddress"},
		{`metricPrefix: "1 bad"`, "metricPrefix"},
		{`scrapeInterval: "soon"`, "scrapeInterval"},
		{`duTimeout: "0s"`, "duTimeout"},
		{`extraArgs: ["--listen-address=:9090"]`, "Set listenAddress"},
		{`extraArgs: ["-listen-address", ":9090"]`, "Set listenAddress"},
		{`extraArgs: ["--host-root", "/different"]`, "Set hostRoot"},
		{`extraArgs: ["-host-root-mount-path=/different"]`, "Set hostRootMountPath"},
		{`probes: {readiness: {initialDelaySeconds: -1}}`, "initialDelaySeconds"},
		{`probes: {liveness: {periodSeconds: 0}}`, "periodSeconds"},
		{`probes: {liveness: {timeoutSeconds: 1.5}}`, "timeoutSeconds"},
		{`probes: {readiness: {failureThreshold: 0}}`, "failureThreshold"},
		{`probes: {readiness: {successThreshold: 0}}`, "successThreshold"},
		{`probes: {liveness: {successThreshold: 2}}`, "successThreshold"},
		{`hostRootRecursiveReadOnly: Sometimes`, "hostRootRecursiveReadOnly"},
		{`discovery: {volumeTypes: [csi]}`, "volumeTypes"},
		{`discovery: {includeNamespaces: database}`, "includeNamespaces"},
		{`discovery: {includePaths: [relative]}`, "includePaths"},
		{`discovery: {excludePaths: [/mnt/../elsewhere]}`, "excludePaths"},
		{`discovery: {includePaths: ["/mnt/segment,with-comma"]}`, "includePaths"},
		{`networkPolicy: {ingressFrom: ["monitoring"]}`, "ingressFrom"},
		{`serviceMonitor: {honorLabels: "false"}`, "honorLabels"},
		{`serviceMonitor: {metricRelabelings: ["drop"]}`, "metricRelabelings"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			if output, err := renderChart(t, tt.values); err == nil || !strings.Contains(string(output), tt.want) {
				t.Errorf("helm template = %v, want error containing %q: %s", err, tt.want, output)
			}
		})
	}
}

type renderedMonitor struct {
	metav1.ObjectMeta `json:"metadata"`
	Spec              struct {
		Selector          metav1.LabelSelector
		NamespaceSelector struct{ MatchNames []string }
		Endpoints         []struct {
			Port, Path        string
			HonorLabels       *bool
			Relabelings       []map[string]any
			MetricRelabelings []map[string]any
		}
	}
}

func checkChartPorts(t *testing.T, c corev1.Container, service corev1.ServicePort, containerPort, servicePort int32) {
	t.Helper()
	if len(c.Ports) != 1 || c.Ports[0].Name != "http-metrics" || c.Ports[0].ContainerPort != containerPort ||
		service.Name != "http-metrics" || service.TargetPort.StrVal != "http-metrics" || service.Port != servicePort {
		t.Errorf("got container ports %+v and Service port %+v, want http-metrics on %d and %d", c.Ports, service, containerPort, servicePort)
	}
}

func checkProbe(t *testing.T, probe *corev1.Probe, endpoint string, delay, period, timeout, failures, successes int32) {
	t.Helper()
	if probe == nil || probe.HTTPGet == nil || probe.HTTPGet.Path != endpoint || probe.HTTPGet.Port.StrVal != "http-metrics" ||
		probe.InitialDelaySeconds != delay || probe.PeriodSeconds != period || probe.TimeoutSeconds != timeout ||
		probe.FailureThreshold != failures || probe.SuccessThreshold != successes {
		t.Errorf("unexpected %s probe %+v", endpoint, probe)
	}
}

func checkMount(t *testing.T, c corev1.Container, mode string) {
	t.Helper()
	if len(c.VolumeMounts) != 1 || !c.VolumeMounts[0].ReadOnly ||
		(c.VolumeMounts[0].MountPropagation != nil && *c.VolumeMounts[0].MountPropagation != corev1.MountPropagationNone) {
		t.Fatalf("unexpected mounts %+v", c.VolumeMounts)
	}
	recursive := c.VolumeMounts[0].RecursiveReadOnly
	if (mode == "" && recursive != nil) || (mode != "" && (recursive == nil || string(*recursive) != mode)) {
		t.Errorf("recursive read-only = %v, want %q", recursive, mode)
	}
	sc := c.SecurityContext
	if sc == nil || sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) ||
		!slices.Equal(sc.Capabilities.Add, []corev1.Capability{"DAC_READ_SEARCH"}) ||
		sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
		sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem || (sc.Privileged != nil && *sc.Privileged) {
		t.Errorf("unexpected security context %+v", sc)
	}
}

func renderChart(t *testing.T, values string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	args := []string{"template", "pvc-exporter", "../../charts/local-pvc-exporter", "--namespace", namespace}
	if values != "" {
		path := filepath.Join(t.TempDir(), "values.yaml")
		if err := os.WriteFile(path, []byte(values), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-f", path)
	}
	return exec.CommandContext(ctx, "helm", args...).CombinedOutput()
}

func decodeChart(t *testing.T, values string) map[string]json.RawMessage {
	t.Helper()
	output, err := renderChart(t, values)
	if err != nil {
		t.Fatalf("helm template: %v: %s", err, output)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(output), 4096)
	objects := make(map[string]json.RawMessage)
	for {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return objects
			}
			t.Fatal(err)
		}
		var header struct{ Kind string }
		if err := json.Unmarshal(raw, &header); err != nil {
			t.Fatal(err)
		}
		objects[header.Kind] = raw
	}
}

func chartObject[T any](t *testing.T, objects map[string]json.RawMessage, kind string) T {
	t.Helper()
	raw, exists := objects[kind]
	if !exists {
		t.Fatalf("missing rendered %s", kind)
	}
	var obj T
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	return obj
}
