//go:build integration

package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

func verifyDiscoveryFailureAndRestart(t *testing.T, pod exporterEndpoint, node string, previous, errors float64, volumes []volumeUsage) (exporterEndpoint, float64, float64) {
	t.Helper()
	t.Log("Revoking discovery permissions and checking retained observations")
	before := awaitMetrics(t, pod, previous, volumes, errors)
	restore := suspendDiscovery(t)
	retained := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		if err := checkMetricValues(metrics, nil, map[string]float64{
			"discovery_success": 0, "scrape_success": 0, "scrape_volumes": float64(len(volumes)),
		}); err != nil {
			return err
		}
		for suffix, minimum := range map[string]float64{
			"last_scrape_timestamp_seconds": before, "last_scrape_attempt_timestamp_seconds": before + 1,
			"scrape_errors_total": errors + 1,
		} {
			value, err := metricValue(metrics, suffix, nil)
			if err != nil || value < minimum {
				return fmt.Errorf("%s = %v, want at least %v: %v", suffix, value, minimum, err)
			}
		}
		return checkFilesystemMetrics(metrics, before-1, observedValue(t, metrics, "last_scrape_timestamp_seconds", nil), volumes)
	})
	retainedAttempt := observedValue(t, retained, "last_scrape_attempt_timestamp_seconds", nil)
	retainedErrors := observedValue(t, retained, "scrape_errors_total", nil)
	lastDiscovery := observedValue(t, retained, "last_scrape_timestamp_seconds", nil)
	health := []string{
		"volume_scrape_success", "volume_last_success_timestamp_seconds", "volume_scrape_duration_seconds",
		"volume_filesystem_scrape_success", "volume_filesystem_last_success_timestamp_seconds",
		"filesystem_scrape_success", "filesystem_last_success_timestamp_seconds",
	}
	storage := slices.Concat(volumeMetrics, []string{"volume_filesystem_info"}, filesystemMetrics[:10])
	for _, volume := range volumes {
		if err := checkVolumeMetrics(retained, volume); err != nil {
			t.Fatal(err)
		}
	}
	checkProbes(t, pod)
	checkFailure := func(metrics map[string][]sample, after, priorErrors float64) error {
		if err := checkMetricValues(metrics, nil, map[string]float64{
			"discovery_success": 0, "scrape_success": 0, "scrape_volumes": float64(len(volumes)),
			"last_scrape_timestamp_seconds": lastDiscovery,
		}); err != nil {
			return err
		}
		attempt, err := metricValue(metrics, "last_scrape_attempt_timestamp_seconds", nil)
		if err != nil || attempt <= after {
			return fmt.Errorf("discovery attempt timestamp %.0f has not advanced beyond %.0f: %v", attempt, after, err)
		}
		count, err := metricValue(metrics, "scrape_errors_total", nil)
		if err != nil || count <= priorErrors {
			return fmt.Errorf("discovery failure counter %.0f has not advanced beyond %.0f: %v", count, priorErrors, err)
		}
		return sameSeries(metrics, retained, health)
	}
	secondFailure := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		if err := checkFailure(metrics, retainedAttempt, retainedErrors); err != nil {
			return err
		}
		return sameSeries(metrics, retained, storage)
	})

	t.Log("Waiting for storage, filesystem stats, and mappings to expire during the discovery outage")
	expired := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		if err := checkFailure(metrics,
			observedValue(t, secondFailure, "last_scrape_attempt_timestamp_seconds", nil),
			observedValue(t, secondFailure, "scrape_errors_total", nil)); err != nil {
			return err
		}
		for _, suffix := range storage {
			if len(metrics["local_pvc_"+suffix]) != 0 {
				return fmt.Errorf("%s still has samples after discovery failure", suffix)
			}
		}
		return nil
	})
	checkProbes(t, pod)
	restore()
	expiredCount := observedValue(t, expired, "scrape_errors_total", nil)
	recovery := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		count, err := metricValue(metrics, "scrape_errors_total", nil)
		if err != nil || count < expiredCount {
			return fmt.Errorf("error counter decreased to %.0f from %.0f: %v", count, expiredCount, err)
		}
		_, err = checkMetrics(metrics, lastDiscovery, volumes, count)
		return err
	})
	count := observedValue(t, recovery, "scrape_errors_total", nil)
	log := kubectl(t, "", "logs", pod.pod)
	if failures := strings.Count(log, `"msg":"discovery failed"`); float64(failures) != count-errors {
		t.Fatalf("%d completed discovery failures logged, error counter changed by %.0f", failures, count-errors)
	}

	t.Log("Deleting the worker exporter pod during a second discovery outage")
	restore = suspendDiscovery(t)
	verifyPodShutdown(t, pod, node, false)
	pod = awaitReplacementPod(t, node, pod.pod)
	startup := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		if len(metrics) != 8 {
			return fmt.Errorf("uninitialized exporter has %d metric families, want 8 global families", len(metrics))
		}
		if err := checkMetricValues(metrics, nil, map[string]float64{
			"last_scrape_timestamp_seconds": 0, "scrape_volumes": 0, "discovery_success": 0, "scrape_success": 0,
		}); err != nil {
			return err
		}
		errors, err := metricValue(metrics, "scrape_errors_total", nil)
		if err != nil || errors < 1 || errors >= count {
			return fmt.Errorf("replacement exporter error counter %.0f should record initial failures and be below %.0f: %v", errors, count, err)
		}
		return nil
	})
	_, err := runKubectl(t.Context(), "", "--request-timeout=5s", "get", "--raw", pod.proxyPath("readyz"))
	if err == nil || !strings.Contains(err.Error(), "ServiceUnavailable") {
		t.Fatalf("readiness before successful discovery = %v, want ServiceUnavailable", err)
	}
	checkPodProbe(t, pod, "healthz")
	restore()
	restarted := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		restartCount, err := metricValue(metrics, "scrape_errors_total", nil)
		if err != nil || restartCount < observedValue(t, startup, "scrape_errors_total", nil) {
			return fmt.Errorf("replacement exporter error counter %.0f regressed: %v", restartCount, err)
		}
		_, err = checkMetrics(metrics, observedValue(t, recovery, "last_scrape_timestamp_seconds", nil), volumes, restartCount)
		return err
	})
	checkProbes(t, pod)
	return pod, observedValue(t, restarted, "last_scrape_timestamp_seconds", nil), observedValue(t, restarted, "scrape_errors_total", nil)
}

func verifyReplacement(t *testing.T, pod exporterEndpoint, node string, previous, priorErrors float64, volumes []volumeUsage, manifest string) (float64, float64) {
	t.Helper()
	t.Log("Rebinding the test-owned local PV and PVC names to new UIDs while the directory is offline")
	uid := func(resource string) string {
		t.Helper()
		return strings.TrimSpace(kubectl(t, "", "get", resource, "-o", "jsonpath={.metadata.uid}"))
	}
	oldPV, oldPVC := uid("pv/integration-local"), uid("pvc/local")
	// Freeze the last good snapshot while Kubernetes replaces both objects.
	restoreDiscovery := suspendDiscovery(t)
	awaitObservation(t, pod, func(metrics map[string][]sample) error {
		return checkMetricValues(metrics, nil, map[string]float64{"discovery_success": 0})
	})
	restoreDirectory := takeDirectoryOffline(t, node, "local")
	kubectl(t, "", "delete", "pvc/local", "pv/integration-local", "--timeout=60s")
	for _, doc := range strings.Split(manifest, "\n---\n") {
		if strings.Contains(doc, "kind: PersistentVolume\nmetadata:\n  name: integration-local\n") ||
			strings.Contains(doc, "kind: PersistentVolumeClaim\nmetadata:\n  name: local\n") {
			kubectl(t, doc, "apply", "-f", "-")
		}
	}
	kubectl(t, "", "wait", "--for=jsonpath={.status.phase}=Bound", "pvc/local", "--timeout=60s")
	if uid("pv/integration-local") == oldPV || uid("pvc/local") == oldPVC {
		t.Fatal("replacement did not change both UIDs")
	}
	restoreDiscovery()
	labels := volumes[1].labels
	failed := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		attempt, err := metricValue(metrics, "last_scrape_attempt_timestamp_seconds", nil)
		if err != nil || attempt <= previous {
			return fmt.Errorf("replacement cycle did not advance: %v: %v", attempt, err)
		}
		if err := checkMetricValues(metrics, nil, map[string]float64{
			"discovery_success": 1, "scrape_success": 0, "scrape_volumes": float64(len(volumes)),
		}); err != nil {
			return err
		}
		if err := checkMetricValues(metrics, labels, map[string]float64{
			"volume_scrape_success": 0, "volume_filesystem_scrape_success": 0,
			"volume_last_success_timestamp_seconds": 0, "volume_filesystem_last_success_timestamp_seconds": 0,
		}); err != nil {
			return err
		}
		return assertAbsentVolumeStorage(metrics, labels)
	})
	failedCount := observedValue(t, failed, "scrape_errors_total", nil)
	if failedCount <= priorErrors {
		t.Fatalf("replacement errors did not advance: %.0f <= %.0f", failedCount, priorErrors)
	}
	restoreDirectory()
	recovered := awaitObservation(t, pod, func(metrics map[string][]sample) error {
		count, err := metricValue(metrics, "scrape_errors_total", nil)
		if err != nil || count < failedCount {
			return fmt.Errorf("replacement error counter regressed: %v: %v", count, err)
		}
		_, err = checkMetrics(metrics, observedValue(t, failed, "last_scrape_attempt_timestamp_seconds", nil), volumes, count)
		return err
	})
	return observedValue(t, recovered, "last_scrape_timestamp_seconds", nil), observedValue(t, recovered, "scrape_errors_total", nil)
}

func suspendDiscovery(t *testing.T) func() {
	t.Helper()
	const resource = "clusterrole/pvc-exporter"
	var role rbacv1.ClusterRole
	if err := json.Unmarshal([]byte(kubectl(t, "", "get", resource, "-o", "json")), &role); err != nil {
		t.Fatal(err)
	}
	if role.Annotations["meta.helm.sh/release-name"] != "pvc-exporter" || role.Annotations["meta.helm.sh/release-namespace"] != namespace || len(role.Rules) == 0 {
		t.Fatalf("refusing to alter RBAC without the integration release's ownership and discovery rules: %s", role.Name)
	}
	original, err := json.Marshal(map[string]any{"rules": role.Rules})
	if err != nil {
		t.Fatal(err)
	}
	restored := false
	restore := func() {
		t.Helper()
		if restored {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := runKubectl(ctx, "", "patch", resource, "--type=merge", "-p", string(original)); err != nil {
			t.Error(err)
			return
		}
		restored = true
	}
	t.Cleanup(restore)
	kubectl(t, "", "patch", resource, "--type=merge", "-p", `{"rules":[]}`)
	return restore
}

func verifyPodShutdown(t *testing.T, pod exporterEndpoint, node string, initialCollection bool) {
	t.Helper()
	containerID := strings.TrimSpace(kubectl(t, "", "get", "pod/"+pod.pod, "-o", "jsonpath={.status.containerStatuses[0].containerID}"))
	id, ok := strings.CutPrefix(containerID, "containerd://")
	if !ok || id == "" {
		t.Fatalf("unexpected Kind container identity %q", containerID)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	logs := exec.CommandContext(ctx, "docker", "exec", node, "crictl", "logs", "--follow", id)
	output, err := logs.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := logs.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = logs.Wait()
	}()
	type logEvent struct {
		Time time.Time `json:"time"`
		Msg  string    `json:"msg"`
	}
	events := make(chan logEvent)
	go func() {
		defer close(events)
		for lines := bufio.NewScanner(output); lines.Scan(); {
			var event logEvent
			if json.Unmarshal(lines.Bytes(), &event) == nil {
				select {
				case events <- event:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	// Follow the log before deletion so runtime garbage collection can remove
	// the container as soon as the kubelet observes the exit.
	select {
	case _, ok := <-events:
		if !ok {
			t.Fatal("terminated container log stream ended before pod deletion")
		}
	case <-ctx.Done():
		t.Fatal("timed out attaching to exporter logs")
	}
	kubectl(t, "", "delete", "pod/"+pod.pod, "--wait=false")
	var start time.Time
	for event := range events {
		switch event.Msg {
		case "discovery failed", "scrape complete":
			if initialCollection {
				t.Fatalf("interrupted startup published a collection outcome: %s", event.Msg)
			}
		case "received shutdown signal":
			start = event.Time
		case "shutdown complete":
			if start.IsZero() || event.Time.Before(start) || event.Time.Sub(start) > 15*time.Second {
				t.Fatalf("normal SIGTERM shutdown outside the 15s budget: started %v, finished %v", start, event.Time)
			}
			t.Logf("SIGTERM to clean shutdown took %s", event.Time.Sub(start))
			return
		}
	}
	t.Fatal("terminated container log stream ended without a clean shutdown")
}

// A test API holds the initial discovery request open until the client
// disconnects. Its pod remains running while the exporter receives SIGTERM.
func verifyActiveDiscoveryShutdown(t *testing.T, worker exporterEndpoint, node string) {
	t.Helper()
	t.Log("Terminating a containerized exporter with an in-flight discovery request")
	manifest, err := os.ReadFile("fixtures/shutdown.yaml")
	if err != nil {
		t.Fatal(err)
	}
	image := kubectl(t, "", "get", "pod/"+worker.pod, "-o", "jsonpath={.spec.containers[0].image}")
	docs := strings.SplitN(string(manifest), "\n---\n# exporter\n", 2)
	if len(docs) != 2 {
		t.Fatal("shutdown fixture is missing the test exporter Pod")
	}
	kubectl(t, docs[0], "apply", "-f", "-")
	kubectl(t, "", "wait", "pod/stalled-discovery", "--for=condition=Ready", "--timeout=60s")
	address := kubectl(t, "", "get", "pod/stalled-discovery", "-o", "jsonpath={.status.podIP}")
	if address == "" {
		t.Fatal("test API pod has no IP address")
	}
	kubectl(t, strings.NewReplacer("TEST_API_ADDRESS", net.JoinHostPort(address, "8080"),
		"EXPORTER_IMAGE", image, "WORKER_NODE", node).Replace(docs[1]), "apply", "-f", "-")
	exporter := exporterEndpoint{pod: "shutdown-exporter", port: 8080}
	awaitObservation(t, exporter, func(metrics map[string][]sample) error {
		return checkMetricValues(metrics, nil, map[string]float64{
			"last_scrape_attempt_timestamp_seconds": 0, "scrape_errors_total": 0, "scrape_volumes": 0,
		})
	})
	waitForTestAPILog(t, "GET /api/v1/persistentvolumes")
	verifyPodShutdown(t, exporter, node, true)
	waitForTestAPILog(t, "discovery client disconnected")
}

func waitForTestAPILog(t *testing.T, want string) {
	t.Helper()
	err := wait.PollUntilContextTimeout(t.Context(), time.Second, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		output, err := runKubectl(ctx, "", "logs", "pod/stalled-discovery")
		if err != nil {
			return false, err
		}
		return strings.Contains(string(output), want), nil
	})
	if err != nil {
		t.Fatalf("test API did not log %q: %v", want, err)
	}
}

func awaitReplacementPod(t *testing.T, node, oldName string) exporterEndpoint {
	t.Helper()
	err := wait.PollUntilContextTimeout(t.Context(), time.Second, time.Minute, true, func(ctx context.Context) (bool, error) {
		out, err := runKubectl(ctx, "", "get", "pods", "-l", "app.kubernetes.io/instance=pvc-exporter", "--field-selector=spec.nodeName="+node, "-o", "json")
		if err != nil {
			return false, err
		}
		var pods corev1.PodList
		if err := json.Unmarshal(out, &pods); err != nil {
			return false, err
		}
		return len(pods.Items) == 1 && pods.Items[0].Name != oldName && pods.Items[0].Status.Phase == corev1.PodRunning, nil
	})
	if err != nil {
		t.Fatalf("waiting for replacement exporter pod: %v", err)
	}
	return exporterPod(t, node)
}

func takeDirectoryOffline(t *testing.T, node, name string) func() {
	t.Helper()
	dir := hostMountPath + "/" + name
	offline := dir + "-offline"
	rename := func(ctx context.Context, from, to string) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, "docker", "exec", node, "mv", from, to).CombinedOutput()
		if err != nil {
			return fmt.Errorf("move %s to %s on %s: %w: %s", from, to, node, err, output)
		}
		return nil
	}
	if err := rename(t.Context(), dir, offline); err != nil {
		t.Fatal(err)
	}
	restored := false
	restore := func() {
		t.Helper()
		if !restored {
			if err := rename(context.Background(), offline, dir); err != nil {
				t.Error(err)
				return
			}
			restored = true
		}
	}
	t.Cleanup(restore)
	return restore
}

func observedValue(t *testing.T, metrics map[string][]sample, suffix string, labels map[string]string) float64 {
	t.Helper()
	value, err := metricValue(metrics, suffix, labels)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func assertAbsentVolumeStorage(metrics map[string][]sample, labels map[string]string) error {
	for _, suffix := range slices.Concat(volumeMetrics, []string{"volume_filesystem_info"}) {
		for _, row := range metrics["local_pvc_"+suffix] {
			actual := maps.Clone(row.labels)
			delete(actual, "filesystem_id")
			if maps.Equal(actual, labels) {
				return fmt.Errorf("%s still has a sample for %v", suffix, labels)
			}
		}
	}
	return nil
}

func sameSeries(metrics, baseline map[string][]sample, suffixes []string) error {
	for _, suffix := range suffixes {
		name := "local_pvc_" + suffix
		if !reflect.DeepEqual(metrics[name], baseline[name]) {
			return fmt.Errorf("%s changed during discovery failure: %v, want %v", name, metrics[name], baseline[name])
		}
	}
	return nil
}

func checkProbes(t *testing.T, pod exporterEndpoint) {
	t.Helper()
	checkPodProbe(t, pod, "healthz")
	checkPodProbe(t, pod, "readyz")
}

func checkPodProbe(t *testing.T, pod exporterEndpoint, endpoint string) {
	t.Helper()
	if body := kubectl(t, "", "get", "--raw", pod.proxyPath(endpoint)); strings.TrimSpace(body) != "ok" {
		t.Fatalf("%s: response = %q, want ok", endpoint, body)
	}
}
