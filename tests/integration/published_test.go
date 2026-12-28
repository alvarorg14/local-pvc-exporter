//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPublishedReadiness(t *testing.T) {
	version := os.Getenv("INTEGRATION_PUBLISHED_VERSION")
	if version == "" {
		t.Skip("run tests/integration/run.sh --published VERSION [PREVIOUS_STABLE_VERSION]")
	}
	worker := os.Getenv("INTEGRATION_WORKER")
	control := os.Getenv("INTEGRATION_CONTROL_PLANE")
	chartDir := os.Getenv("INTEGRATION_CHART_DIR")
	if worker == "" || control == "" || chartDir == "" || os.Getenv("KUBECONFIG") == "" {
		t.Fatal("run the published smoke test through the isolated Kind runner")
	}
	chart := func(version string) string {
		return filepath.Join(chartDir, "local-pvc-exporter-"+version+".tgz")
	}
	const release = "pvc-exporter"
	kubectl(t, "", "create", "namespace", namespace)
	installVolumeFixtures(t, worker, true)
	usage := writeVolumes(t, 4)
	legacy := emptyVolumeExpectation(t, worker, "legacy", "hostpath")
	legacy.filesystemGroup = "tmpfs"
	volumes := append(volumeExpectations(worker, usage), legacy)
	controlVolumes := []volumeUsage{emptyVolumeExpectation(t, control, "local-control", "local")}

	t.Logf("Installing packaged chart %s with its default image, resources, and configuration", version)
	rendered := smokeHelm(t, "template", release, chart(version), "--set", "dashboards.enabled=true,prometheusRule.enabled=true",
		"--set-string", "prometheusRule.targetSelector.job=pvc-release-smoke")
	for _, marker := range []string{"persistent-volumes.json:", "backing-filesystems.json:", "exporter-health.json:", "kind: PrometheusRule"} {
		if !strings.Contains(rendered, marker) {
			t.Fatalf("published package is missing %q in optional monitoring resources", marker)
		}
	}
	smokeHelm(t, "install", release, chart(version), "--set-string", "fullnameOverride="+release)
	workerPod := publishedPods(t, worker, version)
	checkProbes(t, workerPod)
	awaitMetrics(t, workerPod, 0, volumes, 0)
	controlPod := exporterPod(t, control)
	checkProbes(t, controlPod)
	awaitMetrics(t, controlPod, 0, controlVolumes, 0)
	smokeHelm(t, "uninstall", release, "", "--wait")
	kubectl(t, "", "wait", "--for=delete", "daemonset/"+release, "--timeout=60s")

	previous := os.Getenv("INTEGRATION_PREVIOUS_VERSION")
	if previous == "" {
		return
	}
	t.Logf("Installing previous stable chart %s with representative existing values", previous)
	options := []string{
		"--set-string", "fullnameOverride=" + release + ",nameOverride=custom-pvc,metricPrefix=upgrade_pvc,unit=mib,scrapeInterval=2s,duTimeout=15s",
		"--set", "duConcurrency=2,service.port=8181",
		"--set-string", "resources.requests.cpu=40m,resources.requests.memory=96Mi,resources.limits.memory=160Mi",
		"--set-json", `extraArgs=["--du-concurrency=3"]`,
		"--set-json", `extraEnv=[{"name":"READINESS_TEST","value":"upgrade"}]`,
	}
	monitor := smokeHelm(t, "template", release, chart(previous), append(slices.Clone(options),
		"--set", "serviceMonitor.enabled=true", "--set-string", "serviceMonitor.interval=15s,serviceMonitor.labels.release=smoke")...)
	for _, marker := range []string{"kind: ServiceMonitor", "interval: 15s", "release: smoke"} {
		if !strings.Contains(monitor, marker) {
			t.Fatalf("prior ServiceMonitor render is missing %q", marker)
		}
	}
	smokeHelm(t, "install", release, chart(previous), options...)
	workerPod = publishedPods(t, worker, previous)
	legacyLabels := maps.Clone(volumes[1].labels)
	legacyStorage := awaitLegacyStorage(t, workerPod, legacyLabels, usage["local"], "GAUGE", false, nil)
	payload := payloadChecksums(t)

	t.Logf("Upgrading to %s using the previous release values", version)
	smokeHelm(t, "upgrade", release, chart(version), "--reuse-values",
		"--set-string", "image.tag=")
	workerPod = publishedPods(t, worker, version)
	checkProbes(t, workerPod)
	awaitLegacyStorage(t, workerPod, legacyLabels, usage["local"], "COUNTER", true, legacyStorage)
	checkReusedValues(t)
	// Load current chart defaults when opting into features introduced after
	// the previous revision, including the dashboard labels and variables.
	smokeHelm(t, "upgrade", release, chart(version), "--reset-then-reuse-values", "--set", "dashboards.enabled=true")
	if configs := strings.Fields(kubectl(t, "", "get", "configmap", "-l", "grafana_dashboard=1", "-o", "name")); len(configs) != 3 {
		t.Fatalf("want 3 candidate dashboard ConfigMaps, got %v", configs)
	}
	if got := payloadChecksums(t); got != payload {
		t.Fatalf("PVC data changed after upgrade: %q, want %q", got, payload)
	}

	t.Logf("Rolling back to %s and checking the original metric contract and PVC data", previous)
	smokeHelm(t, "rollback", release, "1", "--wait", "--timeout=2m")
	workerPod = publishedPods(t, worker, previous)
	awaitLegacyStorage(t, workerPod, legacyLabels, usage["local"], "GAUGE", false, legacyStorage)
	if got := payloadChecksums(t); got != payload {
		t.Fatalf("PVC data changed after rollback: %q, want %q", got, payload)
	}
	if configs := kubectl(t, "", "get", "configmap", "-l", "grafana_dashboard=1", "-o", "name"); strings.TrimSpace(configs) != "" {
		t.Fatalf("candidate dashboard ConfigMaps survived rollback: %s", configs)
	}
}

func checkReusedValues(t *testing.T) {
	t.Helper()
	var daemonset appsv1.DaemonSet
	if err := json.Unmarshal([]byte(kubectl(t, "", "get", "daemonset/pvc-exporter", "-o", "json")), &daemonset); err != nil {
		t.Fatal(err)
	}
	container := daemonset.Spec.Template.Spec.Containers[0]
	for _, arg := range []string{
		"--metric-prefix=upgrade_pvc", "--unit=mib", "--scrape-interval=2s", "--du-timeout=15s",
		"--du-concurrency=2", "--du-concurrency=3", "--discovery-timeout=1m", "--max-stale-age=30m",
		"--require-hostpath-node-affinity=false",
	} {
		if !slices.Contains(container.Args, arg) {
			t.Errorf("reused configuration is missing %q in %v", arg, container.Args)
		}
	}
	if !slices.ContainsFunc(container.Env, func(env corev1.EnvVar) bool {
		return env.Name == "READINESS_TEST" && env.Value == "upgrade"
	}) {
		t.Error("reused configuration lost extraEnv")
	}
	if container.Resources.Requests.Cpu().MilliValue() != 40 || container.Resources.Requests.Memory().Value() != 96<<20 ||
		container.Resources.Limits.Memory().Value() != 160<<20 {
		t.Errorf("reused configuration changed resources: %v", container.Resources)
	}
	if got := kubectl(t, "", "get", "service/pvc-exporter", "-o", "jsonpath={.spec.ports[0].port}"); got != "8181" {
		t.Errorf("reused configuration changed Service port: %q", got)
	}
	checkProbe(t, container.ReadinessProbe, "/readyz", 5, 10, 1, 3, 1)
	checkProbe(t, container.LivenessProbe, "/healthz", 10, 30, 1, 3, 1)
	checkMount(t, container, "")
	if objects := kubectl(t, "", "get", "networkpolicy,configmap", "-l", "app.kubernetes.io/instance=pvc-exporter", "-o", "name"); strings.TrimSpace(objects) != "" {
		t.Errorf("new optional resources enabled with the old values: %s", objects)
	}
}

func smokeHelm(t *testing.T, action, release, chart string, flags ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	args := []string{action, release}
	if chart != "" {
		args = append(args, chart)
	}
	args = append(args, "--namespace", namespace)
	args = append(args, flags...)
	output, err := exec.CommandContext(ctx, "helm", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm %s: %v: %s", action, err, output)
	}
	return string(output)
}

func publishedPods(t *testing.T, node, version string) exporterEndpoint {
	t.Helper()
	kubectl(t, "", "rollout", "status", "daemonset/pvc-exporter", "--timeout=120s")
	pod := exporterPod(t, node)
	const repository = "ghcr.io/alvarorg14/local-pvc-exporter"
	image := strings.TrimSpace(kubectl(t, "", "get", "pod/"+pod.pod, "-o", "jsonpath={.spec.containers[0].image}"))
	id := strings.TrimSpace(kubectl(t, "", "get", "pod/"+pod.pod, "-o", "jsonpath={.status.containerStatuses[0].imageID}"))
	if image != repository+":"+version || !strings.Contains(id, "sha256:") {
		t.Fatalf("published pod image = %q with ID %q, want %s:%s", image, id, repository, version)
	}
	t.Logf("%s pulled %s (%s)", pod.pod, image, id)
	return pod
}

func payloadChecksums(t *testing.T) string {
	t.Helper()
	var result string
	for _, name := range volumeTypes {
		result += kubectl(t, "", "exec", "writer-"+name, "--", "sha256sum", "/data/payload")
	}
	return result
}

func awaitLegacyStorage(t *testing.T, pod exporterEndpoint, labels map[string]string, used int64, errorType string, newMetrics bool, baseline map[string]float64) map[string]float64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	var result map[string]float64
	var last string
	err := wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		output, err := runKubectl(ctx, "", "--request-timeout=5s", "get", "--raw", pod.proxyPath("metrics"))
		if err != nil {
			if ctx.Err() == nil {
				last = err.Error()
			}
			return false, nil
		}
		metrics, err := parseMetrics(output, "upgrade_pvc_scrape_errors_total", errorType)
		if err != nil {
			return false, err
		}
		// Reuse the contract assertions with the custom prefix and unit normalized.
		normalized := make(map[string][]sample, len(metrics))
		for name, rows := range metrics {
			name = strings.Replace(name, "upgrade_pvc_", "local_pvc_", 1)
			if strings.HasSuffix(name, "_mib") {
				name = strings.TrimSuffix(name, "_mib") + "_bytes"
				rows = slices.Clone(rows)
				for i := range rows {
					rows[i].value *= 1 << 20
				}
			}
			normalized[name] = rows
		}
		if err := checkVolumeMetrics(normalized, volumeUsage{labels: labels, usedBytes: used, inodes: 2}); err != nil {
			last = err.Error()
			return false, nil
		}
		for _, name := range []string{"capacity_mib", "used_mib", "available_mib", "scrape_errors_total"} {
			if len(metrics["upgrade_pvc_"+name]) == 0 {
				return false, fmt.Errorf("missing custom metric upgrade_pvc_%s", name)
			}
		}
		result = make(map[string]float64)
		for _, suffix := range []string{"capacity_bytes", "used_bytes", "available_bytes", "used_ratio", "inodes_used", "inodes"} {
			result[suffix], err = metricValue(normalized, suffix, labels)
			if err != nil {
				return false, err
			}
		}
		if baseline != nil && !maps.Equal(result, baseline) {
			return false, fmt.Errorf("legacy values changed: got %v, want %v", result, baseline)
		}
		for _, suffix := range []string{"volume_filesystem_info", "filesystem_capacity_bytes", "volume_scrape_success", "discovery_success"} {
			if present := len(normalized["local_pvc_"+suffix]) > 0; present != newMetrics {
				return false, fmt.Errorf("metric %s present = %t, want %t", suffix, present, newMetrics)
			}
		}
		return true, nil
	})
	if err != nil {
		t.Fatalf("published metric contract: %v: %s", err, last)
	}
	return result
}
