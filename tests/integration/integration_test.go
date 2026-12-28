//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

const (
	namespace     = "pvc-integration"
	hostMountPath = "/var/local/local-pvc-exporter-integration"
	capacityBytes = 16 * 1024 * 1024
)

var (
	volumeTypes   = []string{"hostpath", "local"}
	volumeMetrics = []string{
		"capacity_bytes", "used_bytes", "available_bytes", "used_ratio",
		"inodes_used", "inodes", "inodes_free",
	}
	volumeFilesystemMetrics = []string{
		"volume_filesystem_info", "volume_filesystem_scrape_success", "volume_filesystem_last_success_timestamp_seconds",
	}
	filesystemMetrics = []string{
		"filesystem_capacity_bytes", "filesystem_used_bytes", "filesystem_free_bytes", "filesystem_available_bytes",
		"filesystem_used_ratio", "filesystem_available_ratio", "filesystem_inodes_total", "filesystem_inodes_used",
		"filesystem_inodes_free", "filesystem_inodes_used_ratio", "filesystem_scrape_success", "filesystem_last_success_timestamp_seconds",
	}
)

func TestPVCLifecycle(t *testing.T) {
	workerNode := os.Getenv("INTEGRATION_WORKER")
	controlNode := os.Getenv("INTEGRATION_CONTROL_PLANE")
	kubeconfig := os.Getenv("KUBECONFIG")
	if workerNode == "" || controlNode == "" || kubeconfig == "" {
		t.Fatal("run make test-integration to create an isolated Kind cluster")
	}
	worker := exporterPod(t, workerNode)
	control := exporterPod(t, controlNode)

	t.Log("Waiting for successful scrapes before creating PVCs")
	workerScrape := awaitMetrics(t, worker, 0, nil, 0)
	controlScrape := awaitMetrics(t, control, 0, nil, 0)

	manifest := installVolumeFixtures(t, workerNode, false)

	legacy := emptyVolumeExpectation(t, workerNode, "legacy", "hostpath")
	legacy.filesystemGroup = "tmpfs"
	controlLocal := []volumeUsage{emptyVolumeExpectation(t, controlNode, "local-control", "local")}

	t.Log("Checking affinity and legacy discovery on both nodes with initial data")
	initial := writeVolumes(t, 1)
	workerScrape = awaitMetrics(t, worker, workerScrape, append(volumeExpectations(workerNode, initial), legacy), 0)
	controlScrape = awaitMetrics(t, control, controlScrape, controlLocal, 0)

	t.Log("Growing both payloads and waiting for updated metrics")
	grown := writeVolumes(t, 4)
	for _, volumeType := range volumeTypes {
		if grown[volumeType] <= initial[volumeType] {
			t.Fatalf("%s allocated usage did not grow: %d -> %d bytes", volumeType, initial[volumeType], grown[volumeType])
		}
	}
	workerScrape = awaitMetrics(t, worker, workerScrape, append(volumeExpectations(workerNode, grown), legacy), 0)
	controlScrape = awaitMetrics(t, control, controlScrape, controlLocal, 0)

	t.Log("Filtering designated paths and using separate container and Service ports")
	const containerPort, servicePort = 9090, 8181
	upgradeExporter(t, "--set-string", fmt.Sprintf("listenAddress=:%d", containerPort),
		"--set", fmt.Sprintf("service.port=%d", servicePort),
		"--set-json", `discovery.includeNamespaces=["pvc-integration"]`,
		"--set-json", fmt.Sprintf(`discovery.excludePaths=[%q,%q]`, hostMountPath+"/legacy", hostMountPath+"/local-control"))
	worker, control = exporterPod(t, workerNode), exporterPod(t, controlNode)
	workerScrape = awaitMetrics(t, worker, workerScrape, volumeExpectations(workerNode, grown), 0)
	controlScrape = awaitMetrics(t, control, controlScrape, nil, 0)
	if worker.port != containerPort || control.port != containerPort {
		t.Fatalf("want container port %d, got worker %d and control %d", containerPort, worker.port, control.port)
	}
	for _, endpoint := range []string{"healthz", "readyz"} {
		body := kubectl(t, "", "get", "--raw", worker.proxyPath(endpoint))
		if strings.TrimSpace(body) != "ok" {
			t.Errorf("%s on port %d = %q, want ok", endpoint, worker.port, body)
		}
	}
	serviceURL := fmt.Sprintf("http://pvc-exporter:%d/metrics", servicePort)
	body := kubectl(t, "", "exec", "writer-hostpath", "--", "wget", "-T", "10", "-qO-", serviceURL)
	if !strings.Contains(body, "\nlocal_pvc_scrape_success 1\n") {
		t.Fatalf("Service request to %s did not return a successful scrape: %s", serviceURL, body)
	}

	t.Log("Clearing the filters and checking that the previously excluded claims return")
	upgradeExporter(t, "--set-json", "discovery.includeNamespaces=[]", "--set-json", "discovery.excludePaths=[]")
	worker, control = exporterPod(t, workerNode), exporterPod(t, controlNode)
	workerScrape = awaitMetrics(t, worker, workerScrape, append(volumeExpectations(workerNode, grown), legacy), 0)
	controlScrape = awaitMetrics(t, control, controlScrape, controlLocal, 0)

	t.Log("Restricting the host mount and enabling strict HostPath discovery")
	upgradeExporter(t, "--set-string", "hostRootMountPath="+hostMountPath,
		"--set", "discovery.requireHostPathNodeAffinity=true", "--set-string", "maxStaleAge=15s")
	worker, control = exporterPod(t, workerNode), exporterPod(t, controlNode)
	workerScrape = awaitMetrics(t, worker, workerScrape, volumeExpectations(workerNode, grown), 0)
	controlScrape = awaitMetrics(t, control, controlScrape, controlLocal, 0)

	t.Log("Deleting workload pods and verifying their bound PVCs are still measured")
	kubectl(t, "", "delete", "pod/writer-hostpath", "pod/writer-local", "--timeout=90s")
	// A bound PVC still produces metrics after its workload exits.
	workerScrape = awaitMetrics(t, worker, workerScrape, volumeExpectations(workerNode, grown), 0)
	workerScrape, workerErrors := verifyMeasurementRecovery(t, worker, workerNode, workerScrape, volumeExpectations(workerNode, grown))
	worker, workerScrape, workerErrors = verifyDiscoveryFailureAndRestart(t, worker, workerNode, workerScrape, workerErrors, volumeExpectations(workerNode, grown))
	workerScrape, workerErrors = verifyReplacement(t, worker, workerNode, workerScrape, workerErrors, volumeExpectations(workerNode, grown), manifest)

	t.Log("Deleting one PVC and verifying the shared filesystem stays available through the other PVC")
	kubectl(t, "", "delete", "pvc/hostpath", "--timeout=90s")
	local := expectedVolume(workerNode, "local", "local", grown["local"], 2)
	workerScrape = awaitMetrics(t, worker, workerScrape, []volumeUsage{local}, workerErrors)

	// The outage changes the control-plane exporter's counter too. Capture
	// its recovered state before checking deletion on that node.
	controlRecovered := awaitObservation(t, control, func(metrics map[string][]sample) error {
		count, err := metricValue(metrics, "scrape_errors_total", nil)
		if err != nil {
			return err
		}
		_, err = checkMetrics(metrics, controlScrape, controlLocal, count)
		return err
	})
	controlScrape = observedValue(t, controlRecovered, "last_scrape_timestamp_seconds", nil)
	controlErrors := observedValue(t, controlRecovered, "scrape_errors_total", nil)

	t.Log("Deleting the remaining PVCs and waiting for storage, mappings and filesystem health to disappear")
	kubectl(t, "", "delete", "pvc/local", "pvc/local-control", "pvc/legacy", "--timeout=90s")
	kubectl(t, "", "wait", "--for=jsonpath={.status.phase}=Released", "pv/integration-hostpath", "pv/integration-local", "pv/integration-local-control", "pv/integration-legacy", "--timeout=90s")
	// The PVs use Retain, so their paths and stored data still exist.
	awaitMetrics(t, worker, workerScrape, nil, workerErrors)
	awaitMetrics(t, control, controlScrape, nil, controlErrors)
	verifyActiveDiscoveryShutdown(t, worker, workerNode)
}

func installVolumeFixtures(t *testing.T, workerNode string, legacyAffinity bool) string {
	t.Helper()
	fixture, err := os.ReadFile("fixtures/volumes.yaml")
	if err != nil {
		t.Fatal(err)
	}
	manifest := strings.ReplaceAll(string(fixture), "WORKER_NODE", workerNode)
	if legacyAffinity {
		// 0.3.3 recognizes a hostname constraint on local PVs. Keep the
		// custom label constraints so the current exporter still checks them.
		const zone = "              values: [worker]"
		manifest = strings.Replace(manifest, zone, zone+fmt.Sprintf(`
            - key: kubernetes.io/hostname
              operator: In
              values: [%q]`, workerNode), 1)
	}
	kubectl(t, manifest, "apply", "-f", "-")
	kubectl(t, "", "wait", "--for=jsonpath={.status.phase}=Bound", "pvc/hostpath", "pvc/local", "pvc/local-control", "pvc/legacy", "--timeout=90s")
	kubectl(t, "", "wait", "--for=condition=Ready", "pod/writer-hostpath", "pod/writer-local", "--timeout=90s")
	return manifest
}

type exporterEndpoint struct {
	pod  string
	port int32
}

func (e exporterEndpoint) proxyPath(endpoint string) string {
	return fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:%d/proxy/%s", namespace, e.pod, e.port, endpoint)
}

func exporterPod(t *testing.T, node string) exporterEndpoint {
	t.Helper()
	output := kubectl(t, "", "get", "pods", "-l", "app.kubernetes.io/instance=pvc-exporter",
		"--field-selector=spec.nodeName="+node, "-o", "json")
	var pods corev1.PodList
	if err := json.Unmarshal([]byte(output), &pods); err != nil {
		t.Fatal(err)
	}
	if len(pods.Items) != 1 {
		t.Fatalf("want exactly one exporter pod on %s, got %d", node, len(pods.Items))
	}
	pod := pods.Items[0]
	for _, container := range pod.Spec.Containers {
		if container.Name == "exporter" {
			for _, port := range container.Ports {
				if port.Name == "http-metrics" {
					return exporterEndpoint{pod: pod.Name, port: port.ContainerPort}
				}
			}
		}
	}
	t.Fatalf("missing http-metrics port for %s", pod.Name)
	return exporterEndpoint{}
}

func writeVolumes(t *testing.T, mib int) map[string]int64 {
	t.Helper()
	usage := make(map[string]int64, len(volumeTypes))
	for _, volumeType := range volumeTypes {
		pod := "writer-" + volumeType
		kubectl(t, "", "exec", pod, "--", "dd", "if=/dev/urandom", "of=/data/payload",
			"bs=1048576", fmt.Sprintf("count=%d", mib), "iflag=fullblock", "conv=fsync")
		output := kubectl(t, "", "exec", pod, "--", "stat", "-c", "%b", "/data", "/data/payload")
		blockCounts := strings.Fields(output)
		if len(blockCounts) != 2 {
			t.Fatalf("%s: expected allocated blocks for the directory and payload, got %q", pod, output)
		}
		var blocks int64
		for _, raw := range blockCounts {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				t.Fatalf("%s: invalid block count %q: %v", pod, raw, err)
			}
			blocks += n
		}
		usage[volumeType] = blocks * 512
	}
	return usage
}

type volumeUsage struct {
	labels          map[string]string
	usedBytes       int64
	inodes          int64
	filesystemGroup string // Empty for the Kind node's shared backing filesystem.
}

func volumeExpectations(node string, usage map[string]int64) []volumeUsage {
	var expected []volumeUsage
	for _, volumeType := range volumeTypes {
		expected = append(expected, expectedVolume(node, volumeType, volumeType, usage[volumeType], 2))
	}
	return expected
}

func expectedVolume(node, claim, volumeType string, usedBytes, inodes int64) volumeUsage {
	return volumeUsage{
		labels: map[string]string{
			"persistentvolumeclaim": claim,
			"namespace":             namespace,
			"persistentvolume":      "integration-" + claim,
			"storageclass":          "integration-static",
			"node":                  node,
			"volume_type":           volumeType,
		},
		usedBytes: usedBytes,
		inodes:    inodes,
	}
}

func emptyVolumeExpectation(t *testing.T, node, claim, volumeType string) volumeUsage {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "docker", "exec", node, "stat", "-c", "%b", hostMountPath+"/"+claim).CombinedOutput()
	if err != nil {
		t.Fatalf("stat %s on %s: %v: %s", claim, node, err, output)
	}
	blocks, err := strconv.ParseInt(strings.TrimSpace(string(output)), 10, 64)
	if err != nil {
		t.Fatalf("invalid allocated block count for %s on %s: %q: %v", claim, node, output, err)
	}
	return expectedVolume(node, claim, volumeType, blocks*512, 1)
}

func upgradeExporter(t *testing.T, values ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	args := []string{"upgrade", "pvc-exporter", "../../charts/local-pvc-exporter", "--namespace", namespace, "--reuse-values"}
	output, err := exec.CommandContext(ctx, "helm", append(args, values...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm upgrade: %v: %s", err, output)
	}
	kubectl(t, "", "rollout", "status", "daemonset/pvc-exporter", "--timeout=90s")
}

type sample struct {
	labels map[string]string
	value  float64
}

func awaitMetrics(t *testing.T, pod exporterEndpoint, previous float64, volumes []volumeUsage, wantErrors float64) float64 {
	t.Helper()
	var timestamp float64
	awaitObservation(t, pod, func(metrics map[string][]sample) error {
		var err error
		timestamp, err = checkMetrics(metrics, previous, volumes, wantErrors)
		return err
	})
	return timestamp
}

func awaitObservation(t *testing.T, pod exporterEndpoint, check func(map[string][]sample) error) map[string][]sample {
	t.Helper()
	var observed map[string][]sample
	var lastObservation, lastRequestErr error
	err := wait.PollUntilContextTimeout(t.Context(), time.Second, 75*time.Second, true, func(ctx context.Context) (bool, error) {
		metrics, err := podMetrics(ctx, pod)
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			lastRequestErr = err
			return false, nil
		}
		lastObservation = check(metrics)
		observed = metrics
		return lastObservation == nil, nil
	})
	if err != nil {
		t.Fatalf("%s metrics did not converge: %v (last metric observation: %v, last request error: %v)",
			pod.pod, err, lastObservation, lastRequestErr)
	}
	return observed
}

func verifyMeasurementRecovery(t *testing.T, pod exporterEndpoint, node string, previous float64, volumes []volumeUsage) (float64, float64) {
	t.Helper()
	t.Log("Renaming the test-owned local volume directory to induce a measurement failure")
	labels := expectedVolume(node, "local", "local", 0, 0).labels
	baseline := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		_, err := checkMetrics(metrics, previous, volumes, 0)
		return err
	})
	baselineAttempt := observedValue(t, baseline, "last_scrape_attempt_timestamp_seconds", nil)
	baselineSuccess := observedValue(t, baseline, "volume_last_success_timestamp_seconds", labels)
	baselineFilesystem := observedValue(t, baseline, "volume_filesystem_last_success_timestamp_seconds", labels)
	filesystemID, err := mappedFilesystem(baseline, labels)
	if err != nil {
		t.Fatal(err)
	}
	fsLabels := map[string]string{"node": node, "filesystem_id": filesystemID}

	restore := takeDirectoryOffline(t, node, "local")

	checkFailure := func(metrics map[string][]sample, after, priorErrors float64) error {
		attempt, err := metricValue(metrics, "last_scrape_attempt_timestamp_seconds", nil)
		if err != nil || attempt <= after {
			return fmt.Errorf("failure attempt timestamp %.0f must advance beyond %.0f: %v", attempt, after, err)
		}
		count, err := metricValue(metrics, "scrape_errors_total", nil)
		if err != nil || count < priorErrors+1 {
			return fmt.Errorf("failure counter %.0f must increase from %.0f: %v", count, priorErrors, err)
		}
		if err := checkMetricValues(metrics, nil, map[string]float64{
			"discovery_success": 1, "scrape_success": 0, "scrape_volumes": float64(len(volumes)),
			"last_scrape_timestamp_seconds": attempt,
		}); err != nil {
			return err
		}
		if err := checkMetricValues(metrics, labels, map[string]float64{
			"volume_scrape_success": 0, "volume_filesystem_scrape_success": 0,
		}); err != nil {
			return err
		}
		id, err := mappedFilesystem(metrics, labels)
		if err != nil || id != filesystemID {
			return fmt.Errorf("cached mapping has filesystem %q, want %q: %v", id, filesystemID, err)
		}
		if err := checkMetricValues(metrics, fsLabels, map[string]float64{"filesystem_scrape_success": 1}); err != nil {
			return err
		}
		if _, err := metricValue(metrics, "filesystem_capacity_bytes", fsLabels); err != nil {
			return err
		}
		observation, err := metricValue(metrics, "volume_filesystem_last_success_timestamp_seconds", labels)
		if err != nil || observation < baselineFilesystem {
			return fmt.Errorf("cached filesystem observation %.0f precedes baseline %.0f: %v", observation, baselineFilesystem, err)
		}
		for _, volume := range volumes {
			if err := checkVolumeMetrics(metrics, volume); err != nil {
				return err
			}
		}
		lastSuccess, err := metricValue(metrics, "volume_last_success_timestamp_seconds", labels)
		if err != nil || lastSuccess < baselineSuccess {
			return fmt.Errorf("cached measurement timestamp %.0f precedes baseline %.0f: %v", lastSuccess, baselineSuccess, err)
		}
		return nil
	}
	failed := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		return checkFailure(metrics, baselineAttempt, 0)
	})
	failedAttempt := observedValue(t, failed, "last_scrape_attempt_timestamp_seconds", nil)
	failedCount := observedValue(t, failed, "scrape_errors_total", nil)
	cachedSuccess := observedValue(t, failed, "volume_last_success_timestamp_seconds", labels)
	cachedValues := map[string]float64{
		"volume_last_success_timestamp_seconds":            cachedSuccess,
		"volume_filesystem_last_success_timestamp_seconds": observedValue(t, failed, "volume_filesystem_last_success_timestamp_seconds", labels),
	}
	for _, suffix := range volumeMetrics {
		cachedValues[suffix] = observedValue(t, failed, suffix, labels)
	}
	awaitObservation(t, pod, func(metrics map[string][]sample) error {
		if err := checkFailure(metrics, failedAttempt, failedCount); err != nil {
			return err
		}
		return checkMetricValues(metrics, labels, cachedValues)
	})

	t.Log("Waiting for the failed PVC's storage and mapping to expire while its filesystem stays fresh")
	expired := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		if err := assertAbsentVolumeStorage(metrics, labels); err != nil {
			return err
		}
		if err := checkMetricValues(metrics, labels, map[string]float64{
			"volume_scrape_success": 0, "volume_filesystem_scrape_success": 0,
			"volume_last_success_timestamp_seconds":            cachedSuccess,
			"volume_filesystem_last_success_timestamp_seconds": cachedValues["volume_filesystem_last_success_timestamp_seconds"],
		}); err != nil {
			return err
		}
		healthy := volumes[0]
		if err := checkVolumeMetrics(metrics, healthy); err != nil {
			return err
		}
		id, err := mappedFilesystem(metrics, healthy.labels)
		if err != nil || id != filesystemID {
			return fmt.Errorf("healthy PVC mapped to %q, want %q: %v", id, filesystemID, err)
		}
		observed, err := metricValue(metrics, "filesystem_last_success_timestamp_seconds", fsLabels)
		if err != nil || observed <= cachedValues["volume_filesystem_last_success_timestamp_seconds"] {
			return fmt.Errorf("shared filesystem observation has not advanced: %.0f: %v", observed, err)
		}
		if _, err := metricValue(metrics, "filesystem_capacity_bytes", fsLabels); err != nil {
			return err
		}
		return checkMetricValues(metrics, fsLabels, map[string]float64{"filesystem_scrape_success": 1})
	})
	failedAttempt = observedValue(t, expired, "last_scrape_attempt_timestamp_seconds", nil)
	failedCount = observedValue(t, expired, "scrape_errors_total", nil)

	t.Log("Restoring the directory and waiting for fresh storage measurements")
	restore()
	recovered := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		count, err := metricValue(metrics, "scrape_errors_total", nil)
		if err != nil || count < failedCount {
			return fmt.Errorf("recovered counter %.0f is below %.0f: %v", count, failedCount, err)
		}
		if _, err := checkMetrics(metrics, failedAttempt, volumes, count); err != nil {
			return err
		}
		success, err := metricValue(metrics, "volume_last_success_timestamp_seconds", labels)
		if err != nil || success <= cachedSuccess {
			return fmt.Errorf("recovery timestamp %.0f must advance beyond %.0f: %v", success, cachedSuccess, err)
		}
		return nil
	})
	return observedValue(t, recovered, "last_scrape_timestamp_seconds", nil), observedValue(t, recovered, "scrape_errors_total", nil)
}

func podMetrics(ctx context.Context, pod exporterEndpoint) (map[string][]sample, error) {
	output, err := runKubectl(ctx, "", "--request-timeout=5s", "get", "--raw", pod.proxyPath("metrics"))
	if err != nil {
		return nil, err
	}
	return parseMetrics(output, "local_pvc_scrape_errors_total", "COUNTER")
}

func parseMetrics(output []byte, errorMetric, errorType string) (map[string][]sample, error) {
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(output))
	if err != nil {
		return nil, fmt.Errorf("parse Prometheus response: %w", err)
	}
	metrics := make(map[string][]sample, len(families))
	for name, family := range families {
		for _, metric := range family.Metric {
			var value float64
			switch {
			case name == errorMetric && family.GetType().String() != errorType:
				return nil, fmt.Errorf("%s has type %s, want %s", name, family.GetType(), errorType)
			case name == errorMetric && errorType == "COUNTER":
				value = metric.GetCounter().GetValue()
			default:
				if family.GetType().String() != "GAUGE" || metric.GetGauge() == nil {
					return nil, fmt.Errorf("%s is not a gauge", name)
				}
				value = metric.GetGauge().GetValue()
			}
			labels := make(map[string]string, len(metric.Label))
			for _, label := range metric.Label {
				labels[label.GetName()] = label.GetValue()
			}
			metrics[name] = append(metrics[name], sample{labels, value})
		}
	}
	return metrics, nil
}

func checkMetrics(metrics map[string][]sample, previous float64, volumes []volumeUsage, wantErrors float64) (float64, error) {
	timestamp, err := metricValue(metrics, "last_scrape_timestamp_seconds", nil)
	if err != nil {
		return 0, err
	}
	if !(timestamp > previous) {
		return 0, fmt.Errorf("last scrape timestamp %v has not advanced past %v", timestamp, previous)
	}
	duration, err := metricValue(metrics, "scrape_duration_seconds", nil)
	if err != nil {
		return 0, err
	}
	if !(duration > 0) {
		return 0, fmt.Errorf("scrape duration = %v, want positive seconds", duration)
	}
	if err := checkMetricValues(metrics, nil, map[string]float64{
		"scrape_errors_total": wantErrors, "discovery_success": 1, "scrape_success": 1,
		"scrape_volumes": float64(len(volumes)), "last_scrape_attempt_timestamp_seconds": timestamp,
	}); err != nil {
		return 0, err
	}

	volumeHealth := []string{"volume_scrape_success", "volume_last_success_timestamp_seconds", "volume_scrape_duration_seconds"}
	for _, suffix := range append(volumeHealth, volumeMetrics...) {
		name := "local_pvc_" + suffix
		if got := len(metrics[name]); got != len(volumes) {
			return 0, fmt.Errorf("%s has %d samples, want %d: %v", name, got, len(volumes), metrics[name])
		}
	}
	for _, volume := range volumes {
		if err := checkVolumeMetrics(metrics, volume); err != nil {
			return 0, err
		}
		if err := checkMetricValues(metrics, volume.labels, map[string]float64{"volume_scrape_success": 1}); err != nil {
			return 0, err
		}
		success, err := metricValue(metrics, "volume_last_success_timestamp_seconds", volume.labels)
		if err != nil || success <= 0 || success > timestamp {
			return 0, fmt.Errorf("volume %v: invalid success timestamp %.0f: %v", volume.labels, success, err)
		}
	}
	return timestamp, checkFilesystemMetrics(metrics, previous, timestamp, volumes)
}

func checkFilesystemMetrics(metrics map[string][]sample, previous, timestamp float64, volumes []volumeUsage) error {
	for _, suffix := range volumeFilesystemMetrics {
		if got := len(metrics["local_pvc_"+suffix]); got != len(volumes) {
			return fmt.Errorf("%s has %d samples, want %d", suffix, got, len(volumes))
		}
	}
	type filesystemKey struct{ node, id string }
	type groupKey struct{ node, name string }
	groups := make(map[groupKey]string)
	newest := make(map[filesystemKey]float64)
	for _, volume := range volumes {
		id, err := mappedFilesystem(metrics, volume.labels)
		if err != nil {
			return err
		}
		if err := checkMetricValues(metrics, volume.labels, map[string]float64{"volume_filesystem_scrape_success": 1}); err != nil {
			return err
		}
		observed, err := metricValue(metrics, "volume_filesystem_last_success_timestamp_seconds", volume.labels)
		if err != nil || observed <= previous || observed > timestamp {
			return fmt.Errorf("volume %v: filesystem timestamp %.0f outside (%.0f, %.0f]: %v", volume.labels, observed, previous, timestamp, err)
		}
		node := volume.labels["node"]
		group := groupKey{node, volume.filesystemGroup}
		if sharedID, ok := groups[group]; ok && sharedID != id {
			return fmt.Errorf("volumes in group %v have different filesystem IDs %q and %q", group, sharedID, id)
		}
		groups[group] = id
		key := filesystemKey{node, id}
		newest[key] = max(newest[key], observed)
	}
	if len(groups) != len(newest) {
		return fmt.Errorf("distinct groups share a filesystem ID: %v", groups)
	}
	for _, suffix := range filesystemMetrics {
		if got := len(metrics["local_pvc_"+suffix]); got != len(newest) {
			return fmt.Errorf("%s has %d samples, want %d", suffix, got, len(newest))
		}
	}
	for key, observed := range newest {
		labels := map[string]string{"node": key.node, "filesystem_id": key.id}
		counts := make(map[string]float64)
		for _, suffix := range []string{
			"filesystem_capacity_bytes", "filesystem_free_bytes", "filesystem_available_bytes",
			"filesystem_inodes_total", "filesystem_inodes_free",
		} {
			var err error
			counts[suffix], err = metricValue(metrics, suffix, labels)
			if err != nil {
				return err
			}
		}
		capacity, free, available := counts["filesystem_capacity_bytes"], counts["filesystem_free_bytes"], counts["filesystem_available_bytes"]
		inodes, freeInodes := counts["filesystem_inodes_total"], counts["filesystem_inodes_free"]
		if !(capacity > 0 && capacity >= free && free >= available && available >= 0 && inodes > 0 && inodes >= freeInodes && freeInodes >= 0) {
			return fmt.Errorf("invalid filesystem counters for %v: %v", labels, counts)
		}
		if err := checkMetricValues(metrics, labels, map[string]float64{
			"filesystem_used_bytes": capacity - free, "filesystem_used_ratio": (capacity - free) / capacity,
			"filesystem_available_ratio": available / capacity, "filesystem_inodes_used": inodes - freeInodes,
			"filesystem_inodes_used_ratio": (inodes - freeInodes) / inodes,
			"filesystem_scrape_success":    1, "filesystem_last_success_timestamp_seconds": observed,
		}); err != nil {
			return err
		}
	}
	return nil
}

func mappedFilesystem(metrics map[string][]sample, volumeLabels map[string]string) (string, error) {
	for _, sample := range metrics["local_pvc_volume_filesystem_info"] {
		labels := maps.Clone(sample.labels)
		id := labels["filesystem_id"]
		delete(labels, "filesystem_id")
		if id != "" && sample.value == 1 && maps.Equal(labels, volumeLabels) {
			return id, nil
		}
	}
	return "", fmt.Errorf("missing filesystem mapping for %v", volumeLabels)
}

func checkVolumeMetrics(metrics map[string][]sample, volume volumeUsage) error {
	used := float64(volume.usedBytes)
	for suffix, want := range map[string]float64{
		"capacity_bytes":  capacityBytes,
		"used_bytes":      used,
		"available_bytes": max(0, capacityBytes-used),
		"used_ratio":      used / capacityBytes,
		"inodes_used":     float64(volume.inodes),
	} {
		got, err := metricValue(metrics, suffix, volume.labels)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("local_pvc_%s%v = %v, want %v", suffix, volume.labels, got, want)
		}
	}
	total, err := metricValue(metrics, "inodes", volume.labels)
	if err != nil {
		return err
	}
	free, err := metricValue(metrics, "inodes_free", volume.labels)
	if err != nil {
		return err
	}
	if !(total > 0 && free >= 0 && free <= total) {
		return fmt.Errorf("filesystem inodes%v: got total=%v free=%v, want positive total and free within [0,total]", volume.labels, total, free)
	}
	return nil
}

func checkMetricValues(metrics map[string][]sample, labels map[string]string, want map[string]float64) error {
	for suffix, value := range want {
		got, err := metricValue(metrics, suffix, labels)
		if err != nil {
			return err
		}
		if got != value {
			return fmt.Errorf("local_pvc_%s%v = %v, want %v", suffix, labels, got, value)
		}
	}
	return nil
}

func metricValue(metrics map[string][]sample, suffix string, labels map[string]string) (float64, error) {
	name := "local_pvc_" + suffix
	if labels == nil && len(metrics[name]) != 1 {
		return 0, fmt.Errorf("%s has %d samples, want one unlabeled sample", name, len(metrics[name]))
	}
	for _, sample := range metrics[name] {
		if maps.Equal(sample.labels, labels) {
			return sample.value, nil
		}
	}
	return 0, fmt.Errorf("missing %s%v, got %v", name, labels, metrics[name])
}

func kubectl(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	output, err := runKubectl(ctx, stdin, args...)
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

func runKubectl(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "kubectl", append([]string{"-n", namespace}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("kubectl %s: %w\n%s%s", strings.Join(args, " "), err, output, stderr.String())
	}
	return output, nil
}

func TestCollectorDurationRendering(t *testing.T) {
	for _, tt := range []struct {
		name      string
		flags     []string
		discovery string
		stale     string
		rejected  string
	}{
		{name: "defaults", discovery: "1m", stale: "30m"},
		{name: "overrides", flags: []string{"--set-string", "discoveryTimeout=5s,maxStaleAge=1h30m"}, discovery: "5s", stale: "1h30m"},
		{name: "missing keys in reused values", flags: []string{"--set", "discoveryTimeout=null,maxStaleAge=null"}, discovery: "1m", stale: "30m"},
		{name: "invalid discovery timeout", flags: []string{"--set-string", "discoveryTimeout=soon"}, rejected: "discoveryTimeout"},
		{name: "zero stale age", flags: []string{"--set-string", "maxStaleAge=0s"}, rejected: "maxStaleAge"},
		{name: "negative stale age", flags: []string{"--set-string", "maxStaleAge=-1m"}, rejected: "maxStaleAge"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			args := append([]string{"template", "pvc-exporter", "../../charts/local-pvc-exporter"}, tt.flags...)
			output, err := exec.CommandContext(ctx, "helm", args...).CombinedOutput()
			if tt.rejected != "" {
				if err == nil || !bytes.Contains(output, []byte(tt.rejected)) {
					t.Fatalf("helm template = %v, want validation error for %s: %s", err, tt.rejected, output)
				}
				return
			}
			if err != nil {
				t.Fatalf("helm template: %v: %s", err, output)
			}
			for _, arg := range []string{"--discovery-timeout=" + tt.discovery, "--max-stale-age=" + tt.stale} {
				if !strings.Contains(string(output), "- "+arg+"\n") {
					t.Errorf("rendered DaemonSet has no %s argument", arg)
				}
			}
		})
	}
}
