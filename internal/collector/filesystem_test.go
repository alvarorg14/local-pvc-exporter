package collector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"

	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
)

func TestFilesystemDeduplication(t *testing.T) {
	first := time.Now()
	observations := make(map[string]diskusage.Measurement)
	var volumes []discovery.Volume
	add := func(volume discovery.Volume, fs diskusage.Filesystem) {
		volumes = append(volumes, volume)
		observations[volume.HostPath] = diskusage.Measurement{Filesystem: fs}
	}
	for i := range 160 {
		add(testVolume(fmt.Sprintf("older-%03d", i)), observedFilesystem("shared", first.Add(-time.Second)))
	}
	a := testVolume("a")
	a.VolumeType = discovery.VolumeTypeHostPath
	winner := diskusage.Filesystem{
		ID: "shared", ObservedAt: first, CapacityBytes: 409_600_000, FreeBytes: 122_880_000,
		AvailableBytes: 102_400_000, InodesTotal: 50_000, InodesFree: 20_000,
	}
	add(a, winner)
	add(testVolume("same-time"), observedFilesystem("shared", first))
	add(testVolume("other"), observedFilesystem("other", first))
	remote := testVolume("remote")
	remote.NodeName = "node-2"
	add(remote, observedFilesystem("shared", first))

	reg := prometheus.NewPedanticRegistry()
	c := newCollector(testConfig(), reg, func(context.Context) ([]discovery.Volume, error) {
		return volumes, nil
	}, func(_ context.Context, path string) diskusage.Measurement {
		return observations[path]
	})
	for range 2 {
		metrics := scrapeFilesystemMetrics(t, c, reg)
		for suffix, want := range map[string]int{
			"volume_filesystem_info": len(volumes), "used_bytes": len(volumes), "filesystem_capacity_bytes": 3,
			"filesystem_scrape_success": 3, "filesystem_inodes_used": 3,
		} {
			if got := len(metrics["local_pvc_"+suffix]); got != want {
				t.Errorf("%s has %d samples, want %d", suffix, got, want)
			}
		}
		hostPath := mappingLabels("a", "shared")
		hostPath["volume_type"] = "hostpath"
		assertMetrics(t, metrics, "local_pvc", hostPath, map[string]float64{"volume_filesystem_info": 1})
		assertMetrics(t, metrics, "local_pvc", mappingLabels("same-time", "shared"), map[string]float64{"volume_filesystem_info": 1})
		assertMetrics(t, metrics, "local_pvc", filesystemMetricLabels("node-1", "shared"), map[string]float64{
			"filesystem_capacity_bytes": 409_600_000, "filesystem_used_bytes": 286_720_000,
			"filesystem_free_bytes": 122_880_000, "filesystem_available_bytes": 102_400_000,
			"filesystem_used_ratio": 0.70, "filesystem_available_ratio": 0.25,
			"filesystem_inodes_total": 50_000, "filesystem_inodes_free": 20_000,
			"filesystem_inodes_used": 30_000, "filesystem_inodes_used_ratio": 0.6,
			"filesystem_last_success_timestamp_seconds": float64(first.Unix()),
		})
		for _, labels := range []prometheus.Labels{
			filesystemMetricLabels("node-1", "other"), filesystemMetricLabels("node-2", "shared"),
		} {
			assertMetrics(t, metrics, "local_pvc", labels, map[string]float64{"filesystem_capacity_bytes": 4096})
		}
		slices.Reverse(volumes)
	}
}

func TestFilesystemFreshnessAndHealth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testConfig()
		cfg.MaxStaleAge = 10 * time.Second
		reg := prometheus.NewRegistry()
		a, b := testVolume("a"), testVolume("b")
		var mode int
		start := time.Now()
		labels := filesystemMetricLabels(a.NodeName, "shared")
		c := newCollector(cfg, reg, func(context.Context) ([]discovery.Volume, error) {
			if mode == 2 {
				return nil, errors.New("discovery unavailable")
			}
			return []discovery.Volume{a, b}, nil
		}, func(_ context.Context, path string) diskusage.Measurement {
			switch {
			case mode == 3:
				err := errors.New("path unavailable")
				return diskusage.Measurement{FilesystemErr: err, DirectoryErr: err}
			case mode == 1 && path == b.HostPath:
				return diskusage.Measurement{
					Directory: diskusage.Result{UsedBytes: 600}, Filesystem: diskusage.Filesystem{ID: "shared"},
					FilesystemErr: errors.New("invalid capacity"),
				}
			case mode == 1:
				observed := observedFilesystem("shared", time.Now())
				time.Sleep(time.Second)
				return diskusage.Measurement{Filesystem: observed, DirectoryErr: errors.New("walk failed")}
			default:
				return diskusage.Measurement{Directory: diskusage.Result{UsedBytes: 512}, Filesystem: observedFilesystem("shared", time.Now())}
			}
		})
		checkNamesAbsent(t, gatherMetrics(t, reg), "filesystem_scrape_success", "volume_filesystem_scrape_success", "volume_filesystem_info")
		initial := scrapeFilesystemMetrics(t, c, reg)
		assertMetrics(t, initial, "local_pvc", nil, map[string]float64{"scrape_success": 1, "scrape_errors_total": 0})

		time.Sleep(4 * time.Second)
		mode = 1
		mixed := scrapeFilesystemMetrics(t, c, reg)
		assertMetrics(t, mixed, "local_pvc", nil, map[string]float64{"scrape_success": 0, "scrape_errors_total": 2})
		assertMetrics(t, mixed, "local_pvc", testLabels("a"), map[string]float64{
			"volume_scrape_success": 0, "volume_filesystem_scrape_success": 1, "used_bytes": 512,
			"volume_last_success_timestamp_seconds":            float64(start.Unix()),
			"volume_filesystem_last_success_timestamp_seconds": float64(start.Unix()) + 4,
		})
		assertMetrics(t, mixed, "local_pvc", testLabels("b"), map[string]float64{
			"volume_scrape_success": 1, "volume_filesystem_scrape_success": 0, "used_bytes": 600,
			"volume_last_success_timestamp_seconds":            float64(start.Unix()) + 4,
			"volume_filesystem_last_success_timestamp_seconds": float64(start.Unix()),
		})
		assertMetrics(t, mixed, "local_pvc", labels, map[string]float64{
			"filesystem_scrape_success": 1, "filesystem_last_success_timestamp_seconds": float64(start.Unix()) + 4,
		})
		assertMetrics(t, mixed, "local_pvc", mappingLabels("b", "shared"), map[string]float64{"volume_filesystem_info": 1})

		time.Sleep(5 * time.Second) // At t=10 without a new collection.
		expired := gatherMetrics(t, reg)
		if len(expired["local_pvc_volume_filesystem_info"]) != 1 || len(expired["local_pvc_used_bytes"]) != 1 {
			t.Fatalf("mapping and directory usage must expire on their own observation times: %v", expired)
		}
		assertMetrics(t, expired, "local_pvc", mappingLabels("a", "shared"), map[string]float64{"volume_filesystem_info": 1})
		assertMetrics(t, expired, "local_pvc", testLabels("b"), map[string]float64{"used_bytes": 600})
		assertMetrics(t, expired, "local_pvc", labels, map[string]float64{"filesystem_capacity_bytes": 4096})

		mode = 2
		if err := c.ScrapeOnce(t.Context()); err == nil {
			t.Fatal("expected discovery error")
		}
		preserved := gatherMetrics(t, reg)
		assertMetrics(t, preserved, "local_pvc", labels, map[string]float64{
			"filesystem_scrape_success": 1, "filesystem_last_success_timestamp_seconds": float64(start.Unix()) + 4,
		})
		assertMetrics(t, preserved, "local_pvc", mappingLabels("a", "shared"), map[string]float64{"volume_filesystem_info": 1})
		assertMetrics(t, preserved, "local_pvc", nil, map[string]float64{"discovery_success": 0, "scrape_errors_total": 3})

		time.Sleep(4 * time.Second)
		expired = gatherMetrics(t, reg)
		checkNamesAbsent(t, expired, "filesystem_capacity_bytes", "filesystem_inodes_total", "volume_filesystem_info", "used_bytes")
		assertMetrics(t, expired, "local_pvc", labels, map[string]float64{
			"filesystem_scrape_success": 1, "filesystem_last_success_timestamp_seconds": float64(start.Unix()) + 4,
		})
		mode = 3
		failed := scrapeFilesystemMetrics(t, c, reg)
		checkNamesAbsent(t, failed, "filesystem_capacity_bytes", "volume_filesystem_info", "used_bytes")
		assertMetrics(t, failed, "local_pvc", labels, map[string]float64{
			"filesystem_scrape_success": 0, "filesystem_last_success_timestamp_seconds": float64(start.Unix()) + 4,
		})
		assertMetrics(t, failed, "local_pvc", nil, map[string]float64{"discovery_success": 1, "scrape_errors_total": 5})

		mode = 0
		recovered := scrapeFilesystemMetrics(t, c, reg)
		assertMetrics(t, recovered, "local_pvc", nil, map[string]float64{"scrape_success": 1, "scrape_errors_total": 5})
		assertMetrics(t, recovered, "local_pvc", labels, map[string]float64{
			"filesystem_scrape_success": 1, "filesystem_last_success_timestamp_seconds": float64(start.Unix()) + 14,
		})
		assertMetrics(t, recovered, "local_pvc", mappingLabels("b", "shared"), map[string]float64{"volume_filesystem_info": 1})
	})
}

func TestFilesystemProbeSurvivesWalkTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := testConfig()
		cfg.DUTimeout = 2 * time.Second
		reg := prometheus.NewRegistry()
		start := time.Now()
		c := newCollector(cfg, reg, func(context.Context) ([]discovery.Volume, error) {
			return []discovery.Volume{testVolume("data")}, nil
		}, func(ctx context.Context, _ string) diskusage.Measurement {
			fs := observedFilesystem("shared", time.Now())
			<-ctx.Done()
			return diskusage.Measurement{Filesystem: fs, DirectoryErr: ctx.Err()}
		})
		metrics := scrapeFilesystemMetrics(t, c, reg)
		checkNamesAbsent(t, metrics, "capacity_bytes", "used_bytes", "inodes")
		assertMetrics(t, metrics, "local_pvc", testLabels("data"), map[string]float64{
			"volume_filesystem_scrape_success": 1, "volume_scrape_success": 0, "volume_scrape_duration_seconds": 2,
			"volume_last_success_timestamp_seconds":            0,
			"volume_filesystem_last_success_timestamp_seconds": float64(start.Unix()),
		})
		assertMetrics(t, metrics, "local_pvc", nil, map[string]float64{
			"scrape_success": 0, "scrape_errors_total": 1, "last_scrape_attempt_timestamp_seconds": float64(start.Unix()) + 2,
		})
		assertMetrics(t, metrics, "local_pvc", mappingLabels("data", "shared"), map[string]float64{"volume_filesystem_info": 1})
		assertMetrics(t, metrics, "local_pvc", filesystemMetricLabels("node-1", "shared"), map[string]float64{
			"filesystem_used_bytes": 3072, "filesystem_scrape_success": 1,
		})
	})
}

func TestFilesystemProbeDoesNotPublishOnParentCancellation(t *testing.T) {
	reg := prometheus.NewRegistry()
	probed := make(chan struct{})
	c := newCollector(testConfig(), reg, func(context.Context) ([]discovery.Volume, error) {
		return []discovery.Volume{testVolume("data")}, nil
	}, func(ctx context.Context, _ string) diskusage.Measurement {
		fs := observedFilesystem("shared", time.Now())
		close(probed)
		<-ctx.Done()
		return diskusage.Measurement{Filesystem: fs, DirectoryErr: ctx.Err()}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.ScrapeOnce(ctx) }()
	<-probed
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("ScrapeOnce returned %v, want cancellation", err)
	}
	metrics := gatherMetrics(t, reg)
	assertInitialMetrics(t, metrics)
	checkNamesAbsent(t, metrics, "filesystem_scrape_success", "volume_filesystem_info", "volume_filesystem_scrape_success")
}

func TestFilesystemInvalidCapacityAndOptionalMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	result := diskusage.Measurement{
		Directory:  diskusage.Result{UsedBytes: 512, InodesTotal: 100, InodesFree: 90},
		Filesystem: diskusage.Filesystem{ID: "data"}, FilesystemErr: errors.New("invalid capacity"),
	}
	c := newCollector(testConfig(), reg, func(context.Context) ([]discovery.Volume, error) {
		return []discovery.Volume{testVolume("data")}, nil
	}, func(context.Context, string) diskusage.Measurement { return result })
	invalid := scrapeFilesystemMetrics(t, c, reg)
	checkNamesAbsent(t, invalid, "filesystem_capacity_bytes", "volume_filesystem_info", "filesystem_scrape_success")
	assertMetrics(t, invalid, "local_pvc", nil, map[string]float64{"scrape_success": 0, "scrape_errors_total": 1})
	assertMetrics(t, invalid, "local_pvc", testLabels("data"), map[string]float64{
		"used_bytes": 512, "inodes": 100, "inodes_free": 90, "volume_scrape_success": 1,
		"volume_filesystem_scrape_success": 0, "volume_filesystem_last_success_timestamp_seconds": 0,
	})

	result.FilesystemErr = nil
	result.Filesystem.ObservedAt = time.Now()
	empty := scrapeFilesystemMetrics(t, c, reg)
	checkNamesAbsent(t, empty, "filesystem_used_ratio", "filesystem_available_ratio", "filesystem_inodes_total",
		"filesystem_inodes_used", "filesystem_inodes_free", "filesystem_inodes_used_ratio")
	assertMetrics(t, empty, "local_pvc", filesystemMetricLabels("node-1", "data"), map[string]float64{
		"filesystem_capacity_bytes": 0, "filesystem_used_bytes": 0, "filesystem_free_bytes": 0,
		"filesystem_available_bytes": 0, "filesystem_scrape_success": 1,
	})
	assertMetrics(t, empty, "local_pvc", nil, map[string]float64{"scrape_success": 1, "scrape_errors_total": 1})
}

func TestFilesystemRemovalAndRemount(t *testing.T) {
	reg := prometheus.NewRegistry()
	a, b := testVolume("a"), testVolume("b")
	volumes := []discovery.Volume{a, b}
	now := time.Now()
	result := map[string]diskusage.Measurement{
		a.HostPath: {Filesystem: observedFilesystem("old", now.Add(-time.Second)), Directory: diskusage.Result{UsedBytes: 512}},
		b.HostPath: {Filesystem: observedFilesystem("old", now)},
	}
	c := newCollector(testConfig(), reg, func(context.Context) ([]discovery.Volume, error) {
		return volumes, nil
	}, func(_ context.Context, path string) diskusage.Measurement { return result[path] })
	scrapeFilesystemMetrics(t, c, reg)
	err := errors.New("walk failed")
	volumes = volumes[:1]
	result[a.HostPath] = diskusage.Measurement{DirectoryErr: err, FilesystemErr: err}
	deleted := scrapeFilesystemMetrics(t, c, reg)
	assertMetrics(t, deleted, "local_pvc", filesystemMetricLabels(a.NodeName, "old"), map[string]float64{
		"filesystem_last_success_timestamp_seconds": float64(now.Unix()) - 1, "filesystem_scrape_success": 0,
	})
	if len(deleted["local_pvc_volume_filesystem_info"]) != 1 {
		t.Fatalf("expected only the surviving volume's mapping: %v", deleted)
	}
	assertMetrics(t, deleted, "local_pvc", mappingLabels("a", "old"), map[string]float64{"volume_filesystem_info": 1})

	result[a.HostPath] = diskusage.Measurement{Filesystem: observedFilesystem("new", now), DirectoryErr: err}
	remounted := scrapeFilesystemMetrics(t, c, reg)
	checkNamesAbsent(t, remounted, "used_bytes", "inodes", "inodes_free")
	if len(remounted["local_pvc_volume_filesystem_info"]) != 1 || len(remounted["local_pvc_filesystem_capacity_bytes"]) != 1 {
		t.Fatalf("remount must replace the old filesystem series: %v", remounted)
	}
	assertMetrics(t, remounted, "local_pvc", mappingLabels("a", "new"), map[string]float64{"volume_filesystem_info": 1})
	assertMetrics(t, remounted, "local_pvc", filesystemMetricLabels(a.NodeName, "new"), map[string]float64{"filesystem_capacity_bytes": 4096})

	result[a.HostPath] = diskusage.Measurement{Filesystem: observedFilesystem("new", now), Directory: diskusage.Result{UsedBytes: 512}}
	scrapeFilesystemMetrics(t, c, reg)
	result[a.HostPath] = diskusage.Measurement{
		Filesystem: diskusage.Filesystem{ID: "invalid-remount"}, FilesystemErr: errors.New("invalid stats"), DirectoryErr: err,
	}
	checkNamesAbsent(t, scrapeFilesystemMetrics(t, c, reg), "used_bytes", "volume_filesystem_info", "filesystem_scrape_success")

	for i := range 10 {
		volumes[0].PVCUID = types.UID(fmt.Sprintf("claim-%d", i))
		volumes[0].PVUID = types.UID(fmt.Sprintf("volume-%d", i))
		result[a.HostPath] = diskusage.Measurement{Filesystem: observedFilesystem(fmt.Sprintf("filesystem-%d", i), now)}
		scrapeFilesystemMetrics(t, c, reg)
		s := c.current.Load()
		if len(s.volumes) != 1 || len(s.filesystems) != 1 {
			t.Fatalf("caches grew after resource replacement: %d volumes and %d filesystems", len(s.volumes), len(s.filesystems))
		}
	}
	volumes = nil
	empty := scrapeFilesystemMetrics(t, c, reg)
	checkNamesAbsent(t, empty, "filesystem_capacity_bytes", "filesystem_scrape_success", "volume_filesystem_info", "volume_filesystem_scrape_success")
	assertMetrics(t, empty, "local_pvc", nil, map[string]float64{"scrape_success": 1, "scrape_volumes": 0})
}

func scrapeFilesystemMetrics(t *testing.T, c *Collector, reg *prometheus.Registry) map[string][]metricSample {
	t.Helper()
	if err := c.ScrapeOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	return gatherMetrics(t, reg)
}

func checkNamesAbsent(t *testing.T, metrics map[string][]metricSample, suffixes ...string) {
	t.Helper()
	for _, suffix := range suffixes {
		if got := metrics["local_pvc_"+suffix]; len(got) > 0 {
			t.Errorf("unexpected %s samples: %v", suffix, got)
		}
	}
}

func observedFilesystem(id string, at time.Time) diskusage.Filesystem {
	return diskusage.Filesystem{
		ID: id, ObservedAt: at, CapacityBytes: 4096, FreeBytes: 1024, AvailableBytes: 512,
		InodesTotal: 100, InodesFree: 90,
	}
}

func filesystemMetricLabels(node, id string) prometheus.Labels {
	return prometheus.Labels{"node": node, "filesystem_id": id}
}

func mappingLabels(volume, id string) prometheus.Labels {
	labels := testLabels(volume)
	labels["filesystem_id"] = id
	return labels
}
