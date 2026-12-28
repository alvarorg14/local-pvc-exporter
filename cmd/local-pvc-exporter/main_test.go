package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/alvarorg14/local-pvc-exporter/internal/collector"
	"github.com/alvarorg14/local-pvc-exporter/internal/config"
	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

func TestHTTPHealth(t *testing.T) {
	for _, withVolume := range []bool{false, true} {
		name := "empty discovery"
		if withVolume {
			name = "partial measurement failure"
		}
		t.Run(name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			host := filepath.Join(t.TempDir(), "host")
			client := fake.NewSimpleClientset()
			if withVolume {
				addHealthTestVolumes(t, client)
			}
			cfg := &config.Config{
				NodeName: "worker", HostRoot: host, HostRootMountPath: "/", MetricPrefix: "local_pvc",
				ScrapeInterval: time.Minute, MaxStaleAge: time.Minute, DiscoveryTimeout: time.Second,
				DUTimeout: time.Second, DUConcurrency: 1,
			}
			c := collector.New(cfg, kube.NewWithClientset(client), reg)
			handler := newHandler(reg, c.Ready)
			check := func(path string, status int, sample string) {
				t.Helper()
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				if response.Code != status || !strings.Contains(response.Body.String(), sample) {
					t.Errorf("%s = %d %q, want %d containing %q", path, response.Code, response.Body.String(), status, sample)
				}
			}

			check("/healthz", http.StatusOK, "ok")
			check("/readyz", http.StatusServiceUnavailable, "initial volume discovery")
			check("/metrics", http.StatusOK, "local_pvc_scrape_errors_total 0")

			if err := c.ScrapeOnce(t.Context()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("initial discovery = %v, want missing host root", err)
			}
			check("/readyz", http.StatusServiceUnavailable, "initial volume discovery")
			check("/healthz", http.StatusOK, "ok")
			check("/metrics", http.StatusOK, "# TYPE local_pvc_scrape_errors_total counter")
			check("/metrics", http.StatusOK, "local_pvc_scrape_errors_total 1")

			if err := os.MkdirAll(filepath.Join(host, "available"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := c.ScrapeOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			check("/readyz", http.StatusOK, "ok")
			check("/metrics", http.StatusOK, "local_pvc_discovery_success 1")
			if withVolume {
				check("/metrics", http.StatusOK, "local_pvc_scrape_success 0")
			} else {
				check("/metrics", http.StatusOK, "local_pvc_scrape_success 1")
			}

			if err := os.Rename(host, host+"-unavailable"); err != nil {
				t.Fatal(err)
			}
			if err := c.ScrapeOnce(t.Context()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("later discovery = %v, want missing host root", err)
			}
			check("/readyz", http.StatusOK, "ok")
			check("/healthz", http.StatusOK, "ok")
			check("/metrics", http.StatusOK, "local_pvc_discovery_success 0")
		})
	}
}

func addHealthTestVolumes(t *testing.T, client *fake.Clientset) {
	t.Helper()
	if _, err := client.CoreV1().Nodes().Create(t.Context(), &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker"},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"available", "missing"} {
		claim, err := client.CoreV1().PersistentVolumeClaims("apps").Create(t.Context(), &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", UID: "claim-" + types.UID(name)},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: name},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.CoreV1().PersistentVolumes().Create(t.Context(), &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: name, UID: "pv-" + types.UID(name)},
			Spec: corev1.PersistentVolumeSpec{
				ClaimRef:               &corev1.ObjectReference{Namespace: claim.Namespace, Name: claim.Name, UID: claim.UID},
				PersistentVolumeSource: corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/" + name}},
				NodeAffinity: &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchFields: []corev1.NodeSelectorRequirement{
						{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{"worker"}},
					}}},
				}},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunCancelsAndWaitsForCollector(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	shuttingDown := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- run(ctx,
			func() error {
				<-shuttingDown
				return http.ErrServerClosed
			},
			func(context.Context) error {
				close(shuttingDown)
				return nil
			},
			func(ctx context.Context) {
				close(started)
				<-ctx.Done()
				close(canceled)
				<-release
			}, time.Second)
	}()
	<-started
	cancel()
	<-canceled
	<-shuttingDown
	select {
	case err := <-done:
		t.Errorf("server returned before collector finished: %v", err)
	default:
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRunReportsServerFailureAndBoundsShutdown(t *testing.T) {
	for _, cooperative := range []bool{true, false} {
		stopped := make(chan struct{})
		release := make(chan struct{})
		server := &http.Server{Addr: "invalid-address", ReadHeaderTimeout: time.Second}
		err := run(t.Context(), server.ListenAndServe, server.Shutdown,
			func(ctx context.Context) {
				defer close(stopped)
				<-ctx.Done()
				if !cooperative {
					<-release
				}
			}, 100*time.Millisecond)
		close(release)
		<-stopped
		if err == nil || !strings.Contains(err.Error(), "HTTP server failed") {
			t.Fatalf("run() = %v, want HTTP startup failure", err)
		}
		if errors.Is(err, context.DeadlineExceeded) == cooperative {
			t.Errorf("run() = %v, collector cooperative=%t", err, cooperative)
		}
	}
}
