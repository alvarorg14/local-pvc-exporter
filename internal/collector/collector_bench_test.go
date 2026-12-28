package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/alvarorg14/local-pvc-exporter/internal/config"
	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
)

func benchmarkVolumes(count int) []discovery.Volume {
	volumes := make([]discovery.Volume, count)
	for i := range volumes {
		volumes[i] = testVolume(strconv.Itoa(i))
	}
	return volumes
}

func BenchmarkScrapeOnce(b *testing.B) {
	level := slog.SetLogLoggerLevel(slog.LevelError + 1)
	b.Cleanup(func() { slog.SetLogLoggerLevel(level) })
	for _, size := range []int{10, 100, 1_000} {
		for _, workers := range []int{1, 4, 8} {
			b.Run(fmt.Sprintf("%dPVCs/%dworkers", size, workers), func(b *testing.B) {
				cfg := testConfig()
				cfg.DUConcurrency = workers
				c := newBenchmarkCollector(cfg, prometheus.NewRegistry(), benchmarkVolumes(size), 3, nil)
				ctx := b.Context()
				for b.Loop() {
					if err := c.ScrapeOnce(ctx); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkGather(b *testing.B) {
	level := slog.SetLogLoggerLevel(slog.LevelError + 1)
	b.Cleanup(func() { slog.SetLogLoggerLevel(level) })
	for _, scenario := range []struct {
		name                          string
		volumes, filesystems, samples int
		failHalf, expireHalf          bool
	}{
		{name: "shared", volumes: 10, filesystems: 3, samples: 174},
		{name: "distributed", volumes: 100, filesystems: 25, samples: 1608},
		{name: "shared", volumes: 1000, filesystems: 3, samples: 13044},
		{name: "retained", volumes: 1000, filesystems: 3, samples: 13044, failHalf: true},
		{name: "expired", volumes: 1000, filesystems: 3, samples: 9044, failHalf: true, expireHalf: true},
	} {
		b.Run(fmt.Sprintf("%s/%dPVCs/%dFS", scenario.name, scenario.volumes, scenario.filesystems), func(b *testing.B) {
			reg := prometheus.NewRegistry()
			cfg := testConfig()
			cfg.MaxStaleAge = time.Hour
			volumes := benchmarkVolumes(scenario.volumes)
			// Publish observations through ScrapeOnce, then age the failed half's
			// snapshot in setup. No real-time sleeps or traversal in the gather.
			var failures map[string]bool
			c := newBenchmarkCollector(cfg, reg, volumes, scenario.filesystems, func(path string) bool { return failures[path] })
			if err := c.ScrapeOnce(b.Context()); err != nil {
				b.Fatal(err)
			}
			if scenario.failHalf {
				failures = make(map[string]bool)
				snapshot := c.current.Load()
				for i, volume := range volumes {
					if i%2 == 0 {
						failures[volume.HostPath] = true
						if scenario.expireHalf {
							labels := labelsFor(volume)
							sample := snapshot.volumes[labels]
							sample.lastSuccess = sample.lastSuccess.Add(-2 * cfg.MaxStaleAge)
							sample.filesystemLastSuccess = sample.filesystemLastSuccess.Add(-2 * cfg.MaxStaleAge)
							sample.filesystem.ObservedAt = sample.filesystemLastSuccess
							snapshot.volumes[labels] = sample
						}
					}
				}
				if err := c.ScrapeOnce(b.Context()); err != nil {
					b.Fatal(err)
				}
			}

			families, err := reg.Gather()
			if err != nil {
				b.Fatal(err)
			}
			count := 0
			for _, family := range families {
				count += len(family.Metric)
			}
			if count != scenario.samples {
				b.Fatalf("gathered %d samples, want %d", count, scenario.samples)
			}
			response := httptest.NewRecorder()
			promhttp.HandlerFor(reg, promhttp.HandlerOpts{}).ServeHTTP(response, httptest.NewRequest("GET", "/metrics", nil))
			if response.Code != 200 {
				b.Fatalf("metrics response status = %d", response.Code)
			}
			for b.Loop() {
				if _, err := reg.Gather(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(count), "samples/op")
			b.ReportMetric(float64(response.Body.Len()), "text-bytes")
		})
	}
}

func newBenchmarkCollector(cfg *config.Config, reg *prometheus.Registry, volumes []discovery.Volume, filesystems int, fails func(string) bool) *Collector {
	ids := make(map[string]string, len(volumes))
	for i, volume := range volumes {
		ids[volume.HostPath] = fmt.Sprintf("filesystem-%d", i%filesystems)
	}
	failure := errors.New("test volume unavailable")
	return newCollector(cfg, reg, func(context.Context) ([]discovery.Volume, error) {
		return volumes, nil
	}, func(_ context.Context, path string) diskusage.Measurement {
		if fails != nil && fails(path) {
			return diskusage.Measurement{DirectoryErr: failure, FilesystemErr: failure}
		}
		return diskusage.Measurement{
			Directory:  diskusage.Result{UsedBytes: 1024, InodesUsed: 2, InodesTotal: 100, InodesFree: 90},
			Filesystem: observedFilesystem(ids[path], time.Now()),
		}
	})
}
