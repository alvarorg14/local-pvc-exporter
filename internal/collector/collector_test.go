package collector

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/alvarorg14/local-pvc-exporter/internal/config"
	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
)

func TestScrapeVolumeMetrics(t *testing.T) {
	tests := []struct {
		name      string
		prefix    string
		unit      config.Unit
		suffix    string
		capacity  int64
		wantBytes [3]float64 // capacity, used, available in the configured unit
		wantRatio float64
	}{
		{"default", "local_pvc", config.UnitBytes, "bytes", 4096, [3]float64{4096, 1536, 2560}, 0.375},
		{"custom prefix and unit", "custom", config.UnitKiB, "kib", 4096, [3]float64{4, 1.5, 2.5}, 0.375},
		{"zero capacity", "local_pvc", config.UnitBytes, "bytes", 0, [3]float64{0, 1536, 0}, 0},
		{"over capacity", "local_pvc", config.UnitBytes, "bytes", 1024, [3]float64{1024, 1536, 0}, 1.5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.MetricPrefix, cfg.Unit = tt.prefix, tt.unit
			volume := testVolume("data")
			volume.CapacityBytes = tt.capacity
			result := diskusage.Result{UsedBytes: 1536, InodesUsed: 3, InodesTotal: 100, InodesFree: 90}
			discoveryCalls := 0
			registry := prometheus.NewRegistry()
			c := newCollector(cfg, registry,
				func(context.Context) ([]discovery.Volume, error) {
					discoveryCalls++
					return []discovery.Volume{volume}, nil
				},
				func(_ context.Context, path string) (diskusage.Result, error) {
					if path != volume.HostPath {
						t.Errorf("measured path %q, want %q", path, volume.HostPath)
					}
					return result, nil
				},
			)
			before := time.Now()
			if err := c.ScrapeOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			if discoveryCalls != 1 {
				t.Errorf("discovery calls = %d, want 1", discoveryCalls)
			}
			metrics := gatherGauges(t, registry)
			if len(metrics) != 10 {
				t.Errorf("got %d metric families, want 10", len(metrics))
			}
			assertVolumeGauges(t, metrics, tt.prefix, tt.suffix, testLabels("data"), tt.wantBytes, tt.wantRatio, result)
			assertScrapeGauges(t, metrics, tt.prefix, 0)
			timestamp := gauge(t, metrics, tt.prefix+"_last_scrape_timestamp_seconds", nil)
			if timestamp < float64(before.Unix()) || timestamp > float64(time.Now().Unix()) {
				t.Errorf("successful scrape timestamp %v is outside the scrape window", timestamp)
			}
		})
	}
}

func TestScrapeUpdatesAndRemovesVolumeMetrics(t *testing.T) {
	cfg := testConfig()
	registry := prometheus.NewRegistry()
	volumes := []discovery.Volume{testVolume("keep"), testVolume("delete"), testVolume("fails")}
	results := map[string]diskusage.Result{
		"/keep":   {UsedBytes: 1024, InodesUsed: 2, InodesTotal: 100, InodesFree: 90},
		"/delete": {UsedBytes: 512, InodesUsed: 1, InodesTotal: 100, InodesFree: 90},
		"/fails":  {UsedBytes: 2048, InodesUsed: 4, InodesTotal: 100, InodesFree: 90},
	}
	c := newCollector(cfg, registry,
		func(context.Context) ([]discovery.Volume, error) { return volumes, nil },
		func(_ context.Context, path string) (diskusage.Result, error) {
			if result, ok := results[path]; ok {
				return result, nil
			}
			return diskusage.Result{}, errors.New("volume measurement failed")
		},
	)

	scrape := func(wantCount int, wantErrors float64) map[string][]gaugeSample {
		t.Helper()
		if err := c.ScrapeOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		metrics := gatherGauges(t, registry)
		for _, suffix := range []string{"capacity_bytes", "used_bytes", "available_bytes", "used_ratio", "inodes_used", "inodes", "inodes_free"} {
			if got := len(metrics["local_pvc_"+suffix]); got != wantCount {
				t.Errorf("local_pvc_%s has %d samples, want %d", suffix, got, wantCount)
			}
		}
		assertScrapeGauges(t, metrics, "local_pvc", wantErrors)
		return metrics
	}

	metrics := scrape(3, 0)
	assertVolumeGauges(t, metrics, "local_pvc", "bytes", testLabels("keep"), [3]float64{4096, 1024, 3072}, 0.25, results["/keep"])
	assertVolumeGauges(t, metrics, "local_pvc", "bytes", testLabels("delete"), [3]float64{4096, 512, 3584}, 0.125, results["/delete"])
	assertVolumeGauges(t, metrics, "local_pvc", "bytes", testLabels("fails"), [3]float64{4096, 2048, 2048}, 0.5, results["/fails"])

	volumes = []discovery.Volume{testVolume("keep"), testVolume("fails")}
	results["/keep"] = diskusage.Result{UsedBytes: 3072, InodesUsed: 5, InodesTotal: 100, InodesFree: 87}
	delete(results, "/fails")
	metrics = scrape(1, 1)
	assertVolumeGauges(t, metrics, "local_pvc", "bytes", testLabels("keep"), [3]float64{4096, 3072, 1024}, 0.75, results["/keep"])
	_ = scrape(1, 2)

	volumes = nil
	_ = scrape(0, 2)
}

func TestScrapeDiscoveryFailurePreservesPreviousMetrics(t *testing.T) {
	cfg := testConfig()
	registry := prometheus.NewRegistry()
	apiError := errors.New("API unavailable")
	discoveryErr := apiError
	var measurements atomic.Int32
	result := diskusage.Result{UsedBytes: 1024, InodesUsed: 2, InodesTotal: 100, InodesFree: 90}
	c := newCollector(cfg, registry,
		func(context.Context) ([]discovery.Volume, error) {
			return []discovery.Volume{testVolume("data")}, discoveryErr
		},
		func(context.Context, string) (diskusage.Result, error) {
			measurements.Add(1)
			return result, nil
		},
	)

	if err := c.ScrapeOnce(t.Context()); !errors.Is(err, apiError) {
		t.Fatalf("first ScrapeOnce() error = %v, want %v", err, apiError)
	}
	const timestamp = "local_pvc_last_scrape_timestamp_seconds"
	initial := gatherGauges(t, registry)
	if got := gauge(t, initial, timestamp, nil); got != 0 {
		t.Errorf("timestamp before the first successful scrape = %v, want zero", got)
	}
	assertScrapeGauges(t, initial, "local_pvc", 1)

	discoveryErr = nil
	if err := c.ScrapeOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := gatherGauges(t, registry)
	discoveryErr = apiError
	if err := c.ScrapeOnce(t.Context()); !errors.Is(err, apiError) {
		t.Fatalf("ScrapeOnce() error = %v, want %v", err, apiError)
	}
	after := gatherGauges(t, registry)
	assertVolumeGauges(t, after, "local_pvc", "bytes", testLabels("data"), [3]float64{4096, 1024, 3072}, 0.25, result)
	assertScrapeGauges(t, after, "local_pvc", 2)
	if got, want := gauge(t, after, timestamp, nil), gauge(t, before, timestamp, nil); got != want {
		t.Errorf("timestamp after failed discovery = %v, want %v", got, want)
	}
	if got := measurements.Load(); got != 1 {
		t.Errorf("measurements = %d, want 1", got)
	}
}

func TestScrapeLimitsConcurrentMeasurements(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg := testConfig()
	cfg.DUConcurrency = 2
	started := make(chan string, 3)
	release := make(chan struct{})
	var running, peak atomic.Int32
	registry := prometheus.NewRegistry()
	c := newCollector(cfg, registry,
		func(context.Context) ([]discovery.Volume, error) {
			return []discovery.Volume{testVolume("a"), testVolume("b"), testVolume("c")}, nil
		},
		func(ctx context.Context, path string) (diskusage.Result, error) {
			inFlight := running.Add(1)
			defer running.Add(-1)
			for previous := peak.Load(); inFlight > previous; previous = peak.Load() {
				if peak.CompareAndSwap(previous, inFlight) {
					break
				}
			}
			started <- path
			select {
			case <-release:
				return diskusage.Result{}, nil
			case <-ctx.Done():
				return diskusage.Result{}, ctx.Err()
			}
		},
	)
	done := make(chan error, 1)
	go func() { done <- c.ScrapeOnce(ctx) }()

	for range cfg.DUConcurrency {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("two measurements never ran concurrently")
		}
	}
	select {
	case release <- struct{}{}:
	case <-ctx.Done():
		t.Fatal("could not finish the first measurement")
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("queued measurement did not start")
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("scrape did not finish")
	}
	if got := peak.Load(); got != 2 {
		t.Errorf("peak concurrent measurements = %d, want 2", got)
	}
	metrics := gatherGauges(t, registry)
	if got := len(metrics["local_pvc_used_bytes"]); got != 3 {
		t.Errorf("usage samples = %d, want 3", got)
	}
	assertScrapeGauges(t, metrics, "local_pvc", 0)
}

func TestScrapeMeasurementTimeout(t *testing.T) {
	root := t.TempDir()
	registry := prometheus.NewRegistry()
	c := newCollector(testConfig(), registry,
		func(context.Context) ([]discovery.Volume, error) {
			volume := testVolume("data")
			volume.HostPath = root
			return []discovery.Volume{volume}, nil
		},
		diskusage.New(0, root).Measure, // An already expired per-volume deadline.
	)
	if err := c.ScrapeOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	metrics := gatherGauges(t, registry)
	if len(metrics) != 3 {
		t.Errorf("timed-out volume exposed samples: %v", metrics)
	}
	assertScrapeGauges(t, metrics, "local_pvc", 1)
}

func TestRunCancelsInFlightMeasurement(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	registry := prometheus.NewRegistry()
	c := newCollector(testConfig(), registry,
		func(context.Context) ([]discovery.Volume, error) {
			return []discovery.Volume{testVolume("data")}, nil
		},
		func(ctx context.Context, _ string) (diskusage.Result, error) {
			close(started)
			<-ctx.Done()
			return diskusage.Result{}, ctx.Err()
		},
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("initial measurement did not start")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("collector did not stop after cancellation")
	}
	metrics := gatherGauges(t, registry)
	if len(metrics) != 3 {
		t.Errorf("cancelled volume exposed samples: %v", metrics)
	}
	assertScrapeGauges(t, metrics, "local_pvc", 1)
}

func testConfig() *config.Config {
	return &config.Config{
		MetricPrefix: "local_pvc", Unit: config.UnitBytes, DUConcurrency: 4, ScrapeInterval: time.Hour,
	}
}

func testVolume(name string) discovery.Volume {
	return discovery.Volume{
		PVCName: name, Namespace: "apps", PVName: "pv-" + name, StorageClass: "static",
		NodeName: "node-1", VolumeType: discovery.VolumeTypeLocal, HostPath: "/" + name, CapacityBytes: 4096,
	}
}

func testLabels(name string) prometheus.Labels {
	return prometheus.Labels{
		"persistentvolumeclaim": name, "namespace": "apps", "persistentvolume": "pv-" + name,
		"storageclass": "static", "node": "node-1", "volume_type": "local",
	}
}

type gaugeSample struct {
	labels prometheus.Labels
	value  float64
}

func gatherGauges(t *testing.T, registry *prometheus.Registry) map[string][]gaugeSample {
	t.Helper()
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	gauges := make(map[string][]gaugeSample, len(families))
	for _, family := range families {
		for _, metric := range family.Metric {
			if metric.GetGauge() == nil {
				t.Fatalf("%s is not a gauge", family.GetName())
			}
			labels := make(prometheus.Labels, len(metric.Label))
			for _, label := range metric.Label {
				labels[label.GetName()] = label.GetValue()
			}
			name := family.GetName()
			gauges[name] = append(gauges[name], gaugeSample{labels, metric.GetGauge().GetValue()})
		}
	}
	return gauges
}

func gauge(t *testing.T, metrics map[string][]gaugeSample, name string, labels prometheus.Labels) float64 {
	t.Helper()
	for _, metric := range metrics[name] {
		if maps.Equal(metric.labels, labels) {
			return metric.value
		}
	}
	t.Fatalf("missing %s%v in %v", name, labels, metrics[name])
	return 0
}

func assertVolumeGauges(t *testing.T, metrics map[string][]gaugeSample, prefix, suffix string, labels prometheus.Labels, storage [3]float64, ratio float64, result diskusage.Result) {
	t.Helper()
	for name, want := range map[string]float64{
		"capacity_" + suffix: storage[0], "used_" + suffix: storage[1], "available_" + suffix: storage[2],
		"used_ratio": ratio, "inodes_used": float64(result.InodesUsed),
		"inodes": float64(result.InodesTotal), "inodes_free": float64(result.InodesFree),
	} {
		fullName := fmt.Sprintf("%s_%s", prefix, name)
		if got := gauge(t, metrics, fullName, labels); got != want {
			t.Errorf("%s%v = %v, want %v", fullName, labels, got, want)
		}
	}
}

func assertScrapeGauges(t *testing.T, metrics map[string][]gaugeSample, prefix string, wantErrors float64) {
	t.Helper()
	if got := gauge(t, metrics, prefix+"_scrape_errors_total", nil); got != wantErrors {
		t.Errorf("scrape errors = %v, want %v", got, wantErrors)
	}
	if got := gauge(t, metrics, prefix+"_scrape_duration_seconds", nil); got <= 0 {
		t.Errorf("scrape duration = %v, want positive seconds", got)
	}
}
