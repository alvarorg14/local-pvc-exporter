package collector

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"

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
		{"mib", "local_pvc", config.UnitMiB, "mib", 4096, [3]float64{4096.0 / (1 << 20), 1536.0 / (1 << 20), 2560.0 / (1 << 20)}, 0.375},
		{"gib", "local_pvc", config.UnitGiB, "gib", 4096, [3]float64{4096.0 / (1 << 30), 1536.0 / (1 << 30), 2560.0 / (1 << 30)}, 0.375},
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
			c := newLegacyTestCollector(cfg, registry,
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
			metrics := gatherMetrics(t, registry)
			if len(metrics) != 33 {
				t.Errorf("got %d metric families, want 33", len(metrics))
			}
			assertVolumeGauges(t, metrics, tt.prefix, tt.suffix, testLabels("data"), tt.wantBytes, tt.wantRatio, result)
			assertScrapeMetrics(t, metrics, tt.prefix, 0)
			assertMetrics(t, metrics, tt.prefix, nil, map[string]float64{
				"discovery_success": 1, "scrape_success": 1, "scrape_volumes": 1, "scrape_interval_seconds": 3600,
			})
			if metricValue(t, metrics, tt.prefix+"_volume_scrape_duration_seconds", testLabels("data")) < 0 {
				t.Error("negative measurement duration")
			}
			timestamp := metricValue(t, metrics, tt.prefix+"_last_scrape_timestamp_seconds", nil)
			if timestamp < float64(before.Unix()) || timestamp > float64(time.Now().Unix()) {
				t.Errorf("successful scrape timestamp %v is outside the scrape window", timestamp)
			}
			assertMetrics(t, metrics, tt.prefix, nil, map[string]float64{"last_scrape_attempt_timestamp_seconds": timestamp})
			volumeSuccess := metricValue(t, metrics, tt.prefix+"_volume_last_success_timestamp_seconds", testLabels("data"))
			if volumeSuccess < float64(before.Unix()) || volumeSuccess > timestamp {
				t.Errorf("last volume success %v is outside the scrape window", volumeSuccess)
			}
			assertMetrics(t, metrics, tt.prefix, testLabels("data"), map[string]float64{"volume_scrape_success": 1})
			filesystemTime := metricValue(t, metrics, tt.prefix+"_volume_filesystem_last_success_timestamp_seconds", testLabels("data"))
			if filesystemTime < float64(before.Unix()) || filesystemTime > volumeSuccess {
				t.Errorf("filesystem observation timestamp %v is outside the measurement window", filesystemTime)
			}
			assertMetrics(t, metrics, tt.prefix, testLabels("data"), map[string]float64{"volume_filesystem_scrape_success": 1})
			assertMetrics(t, metrics, tt.prefix, mappingLabels("data", "test-filesystem"), map[string]float64{"volume_filesystem_info": 1})
			assertMetrics(t, metrics, tt.prefix, filesystemMetricLabels("node-1", "test-filesystem"), map[string]float64{
				"filesystem_capacity_" + tt.suffix:  cfg.ConvertBytes(4096),
				"filesystem_used_" + tt.suffix:      cfg.ConvertBytes(3072),
				"filesystem_free_" + tt.suffix:      cfg.ConvertBytes(1024),
				"filesystem_available_" + tt.suffix: cfg.ConvertBytes(512),
				"filesystem_used_ratio":             0.75, "filesystem_available_ratio": 0.125,
				"filesystem_inodes_total": 100, "filesystem_inodes_used": 10,
				"filesystem_inodes_free": 90, "filesystem_inodes_used_ratio": 0.1,
				"filesystem_scrape_success": 1, "filesystem_last_success_timestamp_seconds": filesystemTime,
			})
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
	c := newLegacyTestCollector(cfg, registry,
		func(context.Context) ([]discovery.Volume, error) { return volumes, nil },
		func(_ context.Context, path string) (diskusage.Result, error) {
			if result, ok := results[path]; ok {
				return result, nil
			}
			return diskusage.Result{}, errors.New("volume measurement failed")
		},
	)

	scrape := func(wantCount int, wantErrors float64) map[string][]metricSample {
		t.Helper()
		if err := c.ScrapeOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		metrics := gatherMetrics(t, registry)
		for _, suffix := range []string{"capacity_bytes", "used_bytes", "available_bytes", "used_ratio", "inodes_used", "inodes", "inodes_free"} {
			if got := len(metrics["local_pvc_"+suffix]); got != wantCount {
				t.Errorf("local_pvc_%s has %d samples, want %d", suffix, got, wantCount)
			}
		}
		assertScrapeMetrics(t, metrics, "local_pvc", wantErrors)
		return metrics
	}

	metrics := scrape(3, 0)
	assertVolumeGauges(t, metrics, "local_pvc", "bytes", testLabels("keep"), [3]float64{4096, 1024, 3072}, 0.25, results["/keep"])
	assertVolumeGauges(t, metrics, "local_pvc", "bytes", testLabels("delete"), [3]float64{4096, 512, 3584}, 0.125, results["/delete"])
	assertVolumeGauges(t, metrics, "local_pvc", "bytes", testLabels("fails"), [3]float64{4096, 2048, 2048}, 0.5, results["/fails"])

	volumes = []discovery.Volume{testVolume("keep"), testVolume("fails")}
	results["/keep"] = diskusage.Result{UsedBytes: 3072, InodesUsed: 5, InodesTotal: 100, InodesFree: 87}
	delete(results, "/fails")
	metrics = scrape(2, 1)
	assertVolumeGauges(t, metrics, "local_pvc", "bytes", testLabels("keep"), [3]float64{4096, 3072, 1024}, 0.75, results["/keep"])
	assertMetrics(t, metrics, "local_pvc", nil, map[string]float64{"discovery_success": 1, "scrape_success": 0, "scrape_volumes": 2})
	assertMetrics(t, metrics, "local_pvc", testLabels("fails"), map[string]float64{"volume_scrape_success": 0})
	for _, name := range []string{"volume_scrape_success", "volume_last_success_timestamp_seconds", "volume_scrape_duration_seconds"} {
		if got := len(metrics["local_pvc_"+name]); got != 2 {
			t.Errorf("%s has %d samples, want 2", name, got)
		}
	}
	_ = scrape(2, 2)

	volumes = nil
	empty := scrape(0, 2)
	if len(empty) != 8 {
		t.Errorf("empty cycle exposed %d families, want only 8 global families", len(empty))
	}
	assertMetrics(t, empty, "local_pvc", nil, map[string]float64{"discovery_success": 1, "scrape_success": 1, "scrape_volumes": 0})
}

func TestScrapeDiscoveryFailurePreservesPreviousMetrics(t *testing.T) {
	cfg := testConfig()
	registry := prometheus.NewRegistry()
	apiError := errors.New("API unavailable")
	discoveryErr := apiError
	var measurements atomic.Int32
	result := diskusage.Result{UsedBytes: 1024, InodesUsed: 2, InodesTotal: 100, InodesFree: 90}
	c := newLegacyTestCollector(cfg, registry,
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
	initial := gatherMetrics(t, registry)
	if got := metricValue(t, initial, timestamp, nil); got != 0 {
		t.Errorf("timestamp before the first successful scrape = %v, want zero", got)
	}
	assertScrapeMetrics(t, initial, "local_pvc", 1)

	discoveryErr = nil
	if err := c.ScrapeOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := gatherMetrics(t, registry)
	discoveryErr = apiError
	if err := c.ScrapeOnce(t.Context()); !errors.Is(err, apiError) {
		t.Fatalf("ScrapeOnce() error = %v, want %v", err, apiError)
	}
	after := gatherMetrics(t, registry)
	assertVolumeGauges(t, after, "local_pvc", "bytes", testLabels("data"), [3]float64{4096, 1024, 3072}, 0.25, result)
	assertScrapeMetrics(t, after, "local_pvc", 2)
	if got, want := metricValue(t, after, timestamp, nil), metricValue(t, before, timestamp, nil); got != want {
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
	c := newLegacyTestCollector(cfg, registry,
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
	metrics := gatherMetrics(t, registry)
	if got := len(metrics["local_pvc_used_bytes"]); got != 3 {
		t.Errorf("usage samples = %d, want 3", got)
	}
	assertScrapeMetrics(t, metrics, "local_pvc", 0)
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
	metrics := gatherMetrics(t, registry)
	if len(metrics) != 13 {
		t.Errorf("timed-out volume should expose only health metrics: %v", metrics)
	}
	assertMetrics(t, metrics, "local_pvc", testLabels("data"), map[string]float64{
		"volume_scrape_success": 0, "volume_last_success_timestamp_seconds": 0,
	})
	assertScrapeMetrics(t, metrics, "local_pvc", 1)
}

func TestRunCancelsInFlightMeasurement(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	registry := prometheus.NewRegistry()
	c := newLegacyTestCollector(testConfig(), registry,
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
	metrics := gatherMetrics(t, registry)
	if len(metrics) != 8 {
		t.Errorf("cancelled volume exposed samples: %v", metrics)
	}
	assertInitialMetrics(t, metrics)
}

func testConfig() *config.Config {
	return &config.Config{
		MetricPrefix: "local_pvc", Unit: config.UnitBytes, DUConcurrency: 4, ScrapeInterval: time.Hour,
		DUTimeout: 10 * time.Minute, DiscoveryTimeout: time.Minute, MaxStaleAge: 30 * time.Minute,
	}
}

// Adapt directory-only fixtures for the existing collector tests. Tests that
// exercise distinct outcomes inject a full measurement directly.
func newLegacyTestCollector(cfg *config.Config, reg prometheus.Registerer,
	discover func(context.Context) ([]discovery.Volume, error),
	measure func(context.Context, string) (diskusage.Result, error),
) *Collector {
	return newCollector(cfg, reg, discover, func(ctx context.Context, path string) diskusage.Measurement {
		probedAt := time.Now()
		result, err := measure(ctx, path)
		measurement := diskusage.Measurement{Directory: result, DirectoryErr: err, FilesystemErr: err}
		if err == nil {
			measurement.Filesystem = diskusage.Filesystem{
				ID: "test-filesystem", ObservedAt: probedAt, CapacityBytes: 4096,
				FreeBytes: 1024, AvailableBytes: 512, InodesTotal: 100, InodesFree: 90,
			}
		}
		return measurement
	})
}

func testVolume(name string) discovery.Volume {
	return discovery.Volume{
		PVCName: name, PVCUID: types.UID("claim-uid-" + name), Namespace: "apps",
		PVName: "pv-" + name, PVUID: types.UID("pv-uid-" + name), StorageClass: "static",
		NodeName: "node-1", VolumeType: discovery.VolumeTypeLocal, HostPath: "/" + name, CapacityBytes: 4096,
	}
}

func testLabels(name string) prometheus.Labels {
	return prometheus.Labels{
		"persistentvolumeclaim": name, "namespace": "apps", "persistentvolume": "pv-" + name,
		"storageclass": "static", "node": "node-1", "volume_type": "local",
	}
}

type metricSample struct {
	labels prometheus.Labels
	value  float64
}

func gatherMetrics(t *testing.T, registry *prometheus.Registry) map[string][]metricSample {
	t.Helper()
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	metrics := make(map[string][]metricSample, len(families))
	for _, family := range families {
		name := family.GetName()
		for _, metric := range family.Metric {
			var value float64
			if strings.HasSuffix(name, "_scrape_errors_total") {
				if family.GetType().String() != "COUNTER" || metric.GetCounter() == nil {
					t.Fatalf("%s is not a counter", name)
				}
				value = metric.GetCounter().GetValue()
			} else {
				if family.GetType().String() != "GAUGE" || metric.GetGauge() == nil {
					t.Fatalf("%s is not a gauge", name)
				}
				value = metric.GetGauge().GetValue()
			}
			labels := make(prometheus.Labels, len(metric.Label))
			for _, label := range metric.Label {
				labels[label.GetName()] = label.GetValue()
			}
			metrics[name] = append(metrics[name], metricSample{labels, value})
		}
	}
	return metrics
}

func metricValue(t *testing.T, metrics map[string][]metricSample, name string, labels prometheus.Labels) float64 {
	t.Helper()
	for _, metric := range metrics[name] {
		if maps.Equal(metric.labels, labels) {
			return metric.value
		}
	}
	t.Fatalf("missing %s%v in %v", name, labels, metrics[name])
	return 0
}

func assertVolumeGauges(t *testing.T, metrics map[string][]metricSample, prefix, suffix string, labels prometheus.Labels, storage [3]float64, ratio float64, result diskusage.Result) {
	t.Helper()
	for name, want := range map[string]float64{
		"capacity_" + suffix: storage[0], "used_" + suffix: storage[1], "available_" + suffix: storage[2],
		"used_ratio": ratio, "inodes_used": float64(result.InodesUsed),
		"inodes": float64(result.InodesTotal), "inodes_free": float64(result.InodesFree),
	} {
		fullName := fmt.Sprintf("%s_%s", prefix, name)
		if got := metricValue(t, metrics, fullName, labels); got != want {
			t.Errorf("%s%v = %v, want %v", fullName, labels, got, want)
		}
	}
}

func assertScrapeMetrics(t *testing.T, metrics map[string][]metricSample, prefix string, wantErrors float64) {
	t.Helper()
	if got := metricValue(t, metrics, prefix+"_scrape_errors_total", nil); got != wantErrors {
		t.Errorf("scrape errors = %v, want %v", got, wantErrors)
	}
	if got := metricValue(t, metrics, prefix+"_scrape_duration_seconds", nil); got <= 0 {
		t.Errorf("scrape duration = %v, want positive seconds", got)
	}
}

func assertMetrics(t *testing.T, metrics map[string][]metricSample, prefix string, labels prometheus.Labels, want map[string]float64) {
	t.Helper()
	for name, value := range want {
		if got := metricValue(t, metrics, prefix+"_"+name, labels); got != value {
			t.Errorf("%s%v = %v, want %v", name, labels, got, value)
		}
	}
}

func assertInitialMetrics(t *testing.T, metrics map[string][]metricSample) {
	t.Helper()
	assertMetrics(t, metrics, "local_pvc", nil, map[string]float64{
		"discovery_success": 0, "scrape_success": 0, "scrape_volumes": 0, "scrape_duration_seconds": 0,
		"scrape_errors_total": 0, "scrape_interval_seconds": 3600, "last_scrape_timestamp_seconds": 0,
		"last_scrape_attempt_timestamp_seconds": 0,
	})
}
