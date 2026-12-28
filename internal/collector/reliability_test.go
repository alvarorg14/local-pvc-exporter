package collector

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
)

func TestMeasurementRetentionAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testConfig()
		cfg.MaxStaleAge = 10 * time.Second
		reg := prometheus.NewRegistry()
		vol := testVolume("data")
		fail := true
		var used int64
		c := newLegacyTestCollector(cfg, reg, func(context.Context) ([]discovery.Volume, error) {
			return []discovery.Volume{vol}, nil
		}, func(context.Context, string) (diskusage.Result, error) {
			time.Sleep(time.Second)
			if fail {
				return diskusage.Result{}, errors.New("path unavailable")
			}
			return diskusage.Result{UsedBytes: used}, nil
		})
		assertInitialMetrics(t, gatherMetrics(t, reg))

		scrape := func() map[string][]metricSample {
			t.Helper()
			if err := c.ScrapeOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			return gatherMetrics(t, reg)
		}
		check := func(metrics map[string][]metricSample, success, lastSuccess, failures float64, usage *float64) {
			t.Helper()
			assertMetrics(t, metrics, "local_pvc", nil, map[string]float64{
				"scrape_success": success, "discovery_success": 1, "scrape_volumes": 1, "scrape_errors_total": failures,
			})
			assertMetrics(t, metrics, "local_pvc", testLabels("data"), map[string]float64{
				"volume_scrape_success": success, "volume_last_success_timestamp_seconds": lastSuccess,
				"volume_scrape_duration_seconds": 1,
			})
			if usage != nil {
				assertMetrics(t, metrics, "local_pvc", testLabels("data"), map[string]float64{"used_bytes": *usage})
			} else if len(metrics["local_pvc_used_bytes"]) != 0 {
				t.Error("unavailable directory measurement emitted usage metrics")
			}
		}

		check(scrape(), 0, 0, 1, nil)
		if !c.Ready() {
			t.Fatal("successful discovery with measurement failure should initialize readiness")
		}
		fail = false
		valid := scrape()
		lastSuccess := float64(time.Now().Unix())
		zero := float64(0)
		check(valid, 1, lastSuccess, 1, &zero)
		fail = true
		failed := scrape()
		check(failed, 0, lastSuccess, 2, &zero)
		assertMetrics(t, failed, "local_pvc", nil, map[string]float64{
			"last_scrape_timestamp_seconds": lastSuccess + 1, "last_scrape_attempt_timestamp_seconds": lastSuccess + 1,
		})

		time.Sleep(cfg.MaxStaleAge - time.Second - time.Nanosecond)
		check(gatherMetrics(t, reg), 0, lastSuccess, 2, &zero)
		time.Sleep(time.Nanosecond)
		check(gatherMetrics(t, reg), 0, lastSuccess, 2, nil)
		fail, used = false, 512
		recovered := scrape()
		expected := float64(used)
		check(recovered, 1, lastSuccess+11, 2, &expected)

		time.Sleep(cfg.MaxStaleAge)
		check(gatherMetrics(t, reg), 1, lastSuccess+11, 2, nil)
	})
}

func TestDiscoveryTimeoutAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testConfig()
		cfg.DiscoveryTimeout = 2 * time.Second
		cfg.MaxStaleAge = 5 * time.Second
		reg := prometheus.NewRegistry()
		timeout := true
		measurements := 0
		c := newLegacyTestCollector(cfg, reg, func(ctx context.Context) ([]discovery.Volume, error) {
			if timeout {
				<-ctx.Done()
				// Even a late return containing a partial list must be discarded.
				return []discovery.Volume{testVolume("partial")}, nil
			}
			return []discovery.Volume{testVolume("data")}, nil
		}, func(context.Context, string) (diskusage.Result, error) {
			measurements++
			return diskusage.Result{UsedBytes: 512}, nil
		})
		scrape := func(wantErr error) map[string][]metricSample {
			t.Helper()
			if err := c.ScrapeOnce(t.Context()); !errors.Is(err, wantErr) {
				t.Fatalf("ScrapeOnce() = %v, want %v", err, wantErr)
			}
			return gatherMetrics(t, reg)
		}

		initial := scrape(context.DeadlineExceeded)
		assertMetrics(t, initial, "local_pvc", nil, map[string]float64{
			"discovery_success": 0, "scrape_success": 0, "scrape_volumes": 0, "scrape_errors_total": 1,
			"scrape_duration_seconds": 2, "last_scrape_timestamp_seconds": 0,
			"last_scrape_attempt_timestamp_seconds": float64(time.Now().Unix()),
		})
		if c.Ready() || measurements != 0 {
			t.Fatal("timed out initial discovery initialized readiness or started measurements")
		}
		timeout = false
		scrape(nil)
		lastSuccess := float64(time.Now().Unix())
		timeout = true
		failed := scrape(context.DeadlineExceeded)
		assertMetrics(t, failed, "local_pvc", nil, map[string]float64{
			"discovery_success": 0, "scrape_success": 0, "scrape_volumes": 1, "scrape_errors_total": 2,
			"scrape_duration_seconds": 2, "last_scrape_timestamp_seconds": lastSuccess,
			"last_scrape_attempt_timestamp_seconds": lastSuccess + 2,
		})
		assertMetrics(t, failed, "local_pvc", testLabels("data"), map[string]float64{
			"used_bytes": 512, "volume_scrape_success": 1, "volume_last_success_timestamp_seconds": lastSuccess,
			"volume_scrape_duration_seconds": 0,
		})
		if !c.Ready() || measurements != 1 {
			t.Fatal("discovery failure changed readiness or started measurements")
		}
		time.Sleep(3 * time.Second)
		expired := gatherMetrics(t, reg)
		if len(expired) != 15 {
			t.Errorf("expired storage metrics still exposed: %v", expired)
		}
		assertMetrics(t, expired, "local_pvc", testLabels("data"), map[string]float64{"volume_last_success_timestamp_seconds": lastSuccess})

		timeout = false
		recovered := scrape(nil)
		assertMetrics(t, recovered, "local_pvc", nil, map[string]float64{"discovery_success": 1, "scrape_success": 1, "scrape_errors_total": 2})
		assertMetrics(t, recovered, "local_pvc", testLabels("data"), map[string]float64{"used_bytes": 512, "volume_last_success_timestamp_seconds": lastSuccess + 5})
	})
}

func TestIncompatibleVolumeMetadata(t *testing.T) {
	for _, tt := range []struct {
		name   string
		before func(*discovery.Volume)
		change func(*discovery.Volume)
	}{
		{name: "recreated PVC", change: func(v *discovery.Volume) { v.PVCUID = "new-claim" }},
		{name: "recreated PV", change: func(v *discovery.Volume) { v.PVUID = "new-pv" }},
		{name: "path changed", change: func(v *discovery.Volume) { v.HostPath = "/different" }},
		{name: "volume type changed", change: func(v *discovery.Volume) { v.VolumeType = discovery.VolumeTypeHostPath }},
		{name: "node changed", change: func(v *discovery.Volume) { v.NodeName = "another-node" }},
		{name: "capacity changed", change: func(v *discovery.Volume) { v.CapacityBytes++ }},
		{name: "storage class changed", change: func(v *discovery.Volume) { v.StorageClass = "new-class" }},
		{name: "missing PVC UID", before: func(v *discovery.Volume) { v.PVCUID = "" }},
		{name: "missing PV UID", before: func(v *discovery.Volume) { v.PVUID = "" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			vol := testVolume("data")
			if tt.before != nil {
				tt.before(&vol)
			}
			fail := false
			c := newLegacyTestCollector(testConfig(), reg, func(context.Context) ([]discovery.Volume, error) {
				return []discovery.Volume{vol}, nil
			}, func(context.Context, string) (diskusage.Result, error) {
				if fail {
					return diskusage.Result{}, errors.New("path unavailable")
				}
				return diskusage.Result{UsedBytes: 1024}, nil
			})
			if err := c.ScrapeOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(gatherMetrics(t, reg)["local_pvc_used_bytes"]) != 1 {
				t.Fatal("successful measurement was missing")
			}
			fail = true
			if tt.change != nil {
				tt.change(&vol)
			}
			if err := c.ScrapeOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			metrics := gatherMetrics(t, reg)
			labels := testLabels("data")
			labels["storageclass"], labels["node"], labels["volume_type"] = vol.StorageClass, vol.NodeName, string(vol.VolumeType)
			if len(metrics) != 13 || len(metrics["local_pvc_volume_scrape_success"]) != 1 {
				t.Fatalf("old metrics were retained: %v", metrics)
			}
			assertMetrics(t, metrics, "local_pvc", labels, map[string]float64{
				"volume_scrape_success": 0, "volume_last_success_timestamp_seconds": 0,
			})
		})
	}
}

func TestGatherDuringPublication(t *testing.T) {
	reg := prometheus.NewRegistry()
	var generation int
	c := newCollector(testConfig(), reg, func(context.Context) ([]discovery.Volume, error) {
		generation++
		volumes := []discovery.Volume{testVolume("a")}
		if generation%2 == 0 {
			volumes = append(volumes, testVolume("b"))
		}
		for i := range volumes {
			volumes[i].CapacityBytes = int64(generation * 100)
		}
		return volumes, nil
	}, func(context.Context, string) diskusage.Measurement {
		fs := observedFilesystem(fmt.Sprintf("fs-%d", generation), time.Now())
		fs.CapacityBytes = int64(generation) * 4096
		return diskusage.Measurement{
			Directory: diskusage.Result{UsedBytes: int64(generation), InodesUsed: int64(generation)}, Filesystem: fs,
		}
	})
	assertInitialMetrics(t, gatherMetrics(t, reg))
	if err := c.ScrapeOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for range 250 {
			if err := c.ScrapeOnce(t.Context()); err != nil {
				done <- err
				return
			}
			runtime.Gosched()
		}
		done <- nil
	}()

	for range 250 {
		metrics := gatherMetrics(t, reg)
		generation := metricValue(t, metrics, "local_pvc_used_bytes", testLabels("a"))
		count := 1
		names := []string{"a"}
		if int(generation)%2 == 0 {
			count = 2
			names = append(names, "b")
		}
		assertMetrics(t, metrics, "local_pvc", nil, map[string]float64{
			"scrape_volumes": float64(count), "scrape_success": 1, "discovery_success": 1,
		})
		for _, suffix := range []string{
			"used_bytes", "capacity_bytes", "available_bytes", "used_ratio", "inodes_used", "inodes",
			"inodes_free", "volume_scrape_success", "volume_last_success_timestamp_seconds", "volume_scrape_duration_seconds",
			"volume_filesystem_info", "volume_filesystem_scrape_success", "volume_filesystem_last_success_timestamp_seconds",
		} {
			if got := len(metrics["local_pvc_"+suffix]); got != count {
				t.Fatalf("generation %.0f: %s has %d samples, want %d", generation, suffix, got, count)
			}
		}
		for _, name := range names {
			assertMetrics(t, metrics, "local_pvc", testLabels(name), map[string]float64{
				"used_bytes": generation, "capacity_bytes": 100 * generation,
				"available_bytes": 99 * generation, "inodes_used": generation, "volume_scrape_success": 1,
			})
			assertMetrics(t, metrics, "local_pvc", mappingLabels(name, fmt.Sprintf("fs-%.0f", generation)),
				map[string]float64{"volume_filesystem_info": 1})
		}
		assertMetrics(t, metrics, "local_pvc", filesystemMetricLabels("node-1", fmt.Sprintf("fs-%.0f", generation)),
			map[string]float64{"filesystem_capacity_bytes": 4096 * generation})
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestGatherAndCancellationWhileWorkersBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testConfig()
		cfg.MaxStaleAge = 3 * time.Second
		reg := prometheus.NewRegistry()
		volumes := []discovery.Volume{testVolume("a")}
		block := false
		var discoveries, measures, active atomic.Int32
		c := newLegacyTestCollector(cfg, reg, func(context.Context) ([]discovery.Volume, error) {
			discoveries.Add(1)
			return volumes, nil
		}, func(ctx context.Context, _ string) (diskusage.Result, error) {
			measures.Add(1)
			active.Add(1)
			defer active.Add(-1)
			if block {
				<-ctx.Done()
				return diskusage.Result{}, ctx.Err()
			}
			return diskusage.Result{UsedBytes: 512}, nil
		})
		if err := c.ScrapeOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		lastSuccess := float64(time.Now().Unix())
		block = true
		for i := range 10_000 {
			volumes = append(volumes, testVolume(fmt.Sprintf("queued-%d", i)))
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		baseline := runtime.NumGoroutine()
		done := make(chan error, 1)
		go func() { done <- c.ScrapeOnce(ctx) }()
		synctest.Wait()
		if got := active.Load(); got != int32(cfg.DUConcurrency) {
			t.Fatalf("active measurements = %d, want %d", got, cfg.DUConcurrency)
		}
		if added := runtime.NumGoroutine() - baseline; added > cfg.DUConcurrency+10 {
			t.Errorf("started %d goroutines for a worker pool of %d", added, cfg.DUConcurrency)
		}

		before := gatherMetrics(t, reg)
		assertMetrics(t, before, "local_pvc", testLabels("a"), map[string]float64{"used_bytes": 512, "volume_scrape_success": 1})
		time.Sleep(cfg.MaxStaleAge)
		expired := gatherMetrics(t, reg)
		if len(expired) != 15 {
			t.Errorf("blocked collection exposed expired storage or a partial snapshot: %v", expired)
		}
		assertMetrics(t, expired, "local_pvc", testLabels("a"), map[string]float64{"volume_last_success_timestamp_seconds": lastSuccess})
		if discoveries.Load() != 2 || measures.Load() != int32(1+cfg.DUConcurrency) {
			t.Fatal("metric requests triggered work")
		}

		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupted ScrapeOnce() = %v", err)
		}
		if active.Load() != 0 || measures.Load() != int32(1+cfg.DUConcurrency) {
			t.Fatal("a worker survived shutdown or started a pending measurement")
		}
		assertMetrics(t, gatherMetrics(t, reg), "local_pvc", nil, map[string]float64{
			"scrape_success": 1, "scrape_errors_total": 0, "last_scrape_attempt_timestamp_seconds": lastSuccess,
		})
	})
}

func TestMeasurementDeadlineStartsAfterQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testConfig()
		cfg.DUConcurrency = 1
		cfg.DiscoveryTimeout = time.Second
		cfg.DUTimeout = 3 * time.Second
		reg := prometheus.NewRegistry()
		start := time.Now()
		c := newLegacyTestCollector(cfg, reg, func(context.Context) ([]discovery.Volume, error) {
			return []discovery.Volume{testVolume("first"), testVolume("second"), testVolume("third")}, nil
		}, func(ctx context.Context, path string) (diskusage.Result, error) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) != cfg.DUTimeout {
				t.Errorf("%s: deadline = %v, want %v from measurement start", path, deadline, cfg.DUTimeout)
			}
			if path == "/first" {
				<-ctx.Done()
				return diskusage.Result{}, nil // A result returned after the deadline is invalid.
			}
			time.Sleep(time.Second)
			return diskusage.Result{UsedBytes: 1}, nil
		})
		if err := c.ScrapeOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		metrics := gatherMetrics(t, reg)
		assertMetrics(t, metrics, "local_pvc", nil, map[string]float64{
			"scrape_errors_total": 1, "scrape_duration_seconds": 5, "scrape_success": 0, "discovery_success": 1,
		})
		assertMetrics(t, metrics, "local_pvc", testLabels("first"), map[string]float64{
			"volume_scrape_success": 0, "volume_last_success_timestamp_seconds": 0, "volume_scrape_duration_seconds": 3,
		})
		assertMetrics(t, metrics, "local_pvc", testLabels("second"), map[string]float64{
			"volume_scrape_success": 1, "volume_last_success_timestamp_seconds": float64(start.Unix()) + 4, "volume_scrape_duration_seconds": 1,
		})
		assertMetrics(t, metrics, "local_pvc", testLabels("third"), map[string]float64{
			"volume_scrape_success": 1, "volume_last_success_timestamp_seconds": float64(start.Unix()) + 5, "volume_scrape_duration_seconds": 1,
		})
	})
}

func TestScrapeOnceSerializesAndCancelsWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var started atomic.Int32
		c := newLegacyTestCollector(testConfig(), prometheus.NewRegistry(), func(context.Context) ([]discovery.Volume, error) {
			if started.Add(1) == 1 {
				<-release
			}
			return nil, nil
		}, func(context.Context, string) (diskusage.Result, error) {
			t.Error("unexpected measurement")
			return diskusage.Result{}, nil
		})

		first, second, canceled := make(chan error, 1), make(chan error, 1), make(chan error, 1)
		go func() { first <- c.ScrapeOnce(t.Context()) }()
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { canceled <- c.ScrapeOnce(ctx) }()
		go func() { second <- c.ScrapeOnce(t.Context()) }()
		synctest.Wait()
		if got := started.Load(); got != 1 {
			t.Errorf("started %d concurrent cycles, want 1", got)
		}
		cancel()
		if err := <-canceled; !errors.Is(err, context.Canceled) {
			t.Errorf("waiting ScrapeOnce() = %v, want cancellation", err)
		}
		close(release)
		for _, done := range []chan error{first, second} {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if got := started.Load(); got != 2 {
			t.Errorf("started %d cycles, want 2", got)
		}
	})
}

func TestRunCoalescesTicksDuringCollection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testConfig()
		cfg.ScrapeInterval = time.Second
		starts := make(chan time.Time, 3)
		release := make(chan struct{})
		c := newLegacyTestCollector(cfg, prometheus.NewRegistry(), func(ctx context.Context) ([]discovery.Volume, error) {
			starts <- time.Now()
			select {
			case <-release:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}, func(context.Context, string) (diskusage.Result, error) {
			t.Error("unexpected measurement")
			return diskusage.Result{}, nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		start := time.Now()
		go func() {
			defer close(done)
			c.Run(ctx)
		}()
		if first := <-starts; !first.Equal(start) {
			t.Errorf("initial collection started after %v, want immediately", first.Sub(start))
		}
		time.Sleep(10*time.Second + 500*time.Millisecond)
		synctest.Wait()
		select {
		case <-starts:
			t.Error("scheduled collection overlapped the initial collection")
		default:
		}
		release <- struct{}{}
		second := <-starts
		release <- struct{}{}
		if third := <-starts; !third.After(second) {
			t.Error("missed intervals accumulated pending cycles")
		}

		completed := c.current.Load()
		cancel()
		<-done
		if after := c.current.Load(); after != completed || after.errors != 0 {
			t.Error("canceled discovery changed the last completed snapshot")
		}
	})
}

func TestDiscoveryFailureDoesNotReuseIncompleteIdentity(t *testing.T) {
	reg := prometheus.NewRegistry()
	vol := testVolume("data")
	vol.PVUID = ""
	var discoveryErr error
	c := newLegacyTestCollector(testConfig(), reg, func(context.Context) ([]discovery.Volume, error) {
		return []discovery.Volume{vol}, discoveryErr
	}, func(context.Context, string) (diskusage.Result, error) {
		return diskusage.Result{UsedBytes: 512}, nil
	})
	if err := c.ScrapeOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	initial := gatherMetrics(t, reg)
	assertMetrics(t, initial, "local_pvc", testLabels("data"), map[string]float64{"used_bytes": 512})
	lastSuccess := metricValue(t, initial, "local_pvc_volume_last_success_timestamp_seconds", testLabels("data"))

	discoveryErr = errors.New("API unavailable")
	if err := c.ScrapeOnce(t.Context()); !errors.Is(err, discoveryErr) {
		t.Fatalf("ScrapeOnce() = %v, want %v", err, discoveryErr)
	}
	metrics := gatherMetrics(t, reg)
	if len(metrics) != 13 {
		t.Errorf("discovery error retained storage from an incomplete identity: %v", metrics)
	}
	assertMetrics(t, metrics, "local_pvc", testLabels("data"), map[string]float64{
		"volume_scrape_success": 1, "volume_last_success_timestamp_seconds": lastSuccess,
	})
}
