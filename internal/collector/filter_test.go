package collector

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

func TestDiscoveryFiltersReplaceCollectorSnapshot(t *testing.T) {
	cfg := testConfig()
	cfg.HostRoot = t.TempDir()
	cfg.HostRootMountPath = "/data"
	cfg.NodeName = "node"
	cfg.DUConcurrency = 1
	cfg.Filters = discovery.Filters{IncludeStorageClasses: discovery.Selectors{"selected": {}}}
	client := fake.NewSimpleClientset()
	for _, name := range []string{"a", "b", "c"} {
		if err := os.Mkdir(filepath.Join(cfg.HostRoot, name), 0o755); err != nil {
			t.Fatal(err)
		}
		uid := types.UID("claim-" + name)
		pv := &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("volume-" + name)},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:               corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Mi")},
				PersistentVolumeSource: corev1.PersistentVolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/data/" + name}},
				StorageClassName:       "selected",
				ClaimRef:               &corev1.ObjectReference{Name: name, Namespace: "apps", UID: uid},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		}
		pvc := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", UID: uid},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: name},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		if _, err := client.CoreV1().PersistentVolumes().Create(t.Context(), pv, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, err := client.CoreV1().PersistentVolumeClaims(pvc.Namespace).Create(t.Context(), pvc, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	reg := prometheus.NewPedanticRegistry()
	c := New(cfg, kube.NewWithClientset(client), reg)
	var measured []string
	c.measure = func(_ context.Context, path string) diskusage.Measurement {
		name := filepath.Base(path)
		measured = append(measured, name)
		id := "shared"
		if name == "c" {
			id = "other"
		}
		return diskusage.Measurement{
			Directory:  diskusage.Result{UsedBytes: 512},
			Filesystem: observedFilesystem(id, time.Now()),
		}
	}
	exclude := func(name string) {
		t.Helper()
		pvs := client.CoreV1().PersistentVolumes()
		pv, err := pvs.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		pv.Spec.StorageClassName = "excluded"
		if _, err := pvs.Update(t.Context(), pv, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	check := func(want []string, filesystems int) {
		t.Helper()
		measured = nil
		metrics := scrapeFilesystemMetrics(t, c, reg)
		slices.Sort(measured)
		if !reflect.DeepEqual(measured, want) {
			t.Errorf("measured %v, want %v", measured, want)
		}
		assertMetrics(t, metrics, "local_pvc", nil, map[string]float64{
			"scrape_volumes": float64(len(want)), "scrape_success": 1, "discovery_success": 1, "scrape_errors_total": 0,
		})
		for _, suffix := range []string{
			"used_bytes", "volume_scrape_success", "volume_last_success_timestamp_seconds",
			"volume_filesystem_scrape_success", "volume_filesystem_info",
		} {
			var claims []string
			for _, sample := range metrics["local_pvc_"+suffix] {
				claims = append(claims, sample.labels["persistentvolumeclaim"])
			}
			slices.Sort(claims)
			if !reflect.DeepEqual(claims, want) {
				t.Errorf("%s claims = %v, want %v", suffix, claims, want)
			}
		}
		for _, suffix := range []string{"filesystem_capacity_bytes", "filesystem_scrape_success"} {
			if got := len(metrics["local_pvc_"+suffix]); got != filesystems {
				t.Errorf("%s has %d samples, want %d", suffix, got, filesystems)
			}
		}
		if len(want) == 1 {
			assertMetrics(t, metrics, "local_pvc", filesystemMetricLabels("node", "shared"), map[string]float64{"filesystem_capacity_bytes": 4096})
		}
		if !c.Ready() {
			t.Error("successful filtered discovery must leave the collector ready")
		}
	}

	check([]string{"a", "b", "c"}, 2)
	exclude("b")
	exclude("c")
	check([]string{"a"}, 1)
	exclude("a")
	check(nil, 0)
}
