package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/alvarorg14/local-pvc-exporter/internal/config"
	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

type volumeSample struct {
	volume      discovery.Volume
	measurement *diskusage.Result
	lastSuccess time.Time
	duration    time.Duration
	success     bool

	filesystemID          string
	filesystem            *diskusage.Filesystem
	filesystemLastSuccess time.Time
	filesystemSuccess     bool
}

func (s volumeSample) fresh(now time.Time, maxAge time.Duration) bool {
	return s.measurement != nil && now.Sub(s.lastSuccess) < maxAge
}

type volumeLabels [6]string

func labelsFor(v discovery.Volume) volumeLabels {
	return volumeLabels{v.PVCName, v.Namespace, v.PVName, v.StorageClass, v.NodeName, string(v.VolumeType)}
}

type snapshot struct {
	volumes          map[volumeLabels]volumeSample
	filesystems      map[filesystemLabels]filesystemSample
	lastDiscovery    time.Time
	lastAttempt      time.Time
	duration         time.Duration
	errors           uint64
	discoverySuccess bool
	scrapeSuccess    bool
}

// Collector measures PVCs in the background and publishes immutable snapshots.
type Collector struct {
	cfg      config.Config
	discover func(context.Context) ([]discovery.Volume, error)
	measure  func(context.Context, string) diskusage.Measurement

	cycle   chan struct{}
	current atomic.Pointer[snapshot]
	metrics descriptors
}

// New creates a Collector and registers it with the provided registry.
func New(cfg *config.Config, client *kube.Client, reg prometheus.Registerer) *Collector {
	discoverer := discovery.New(client, cfg.NodeName, cfg.HostRoot, cfg.HostRootMountPath, cfg.RequireHostPathNodeAffinity, cfg.Filters)
	walker := diskusage.New(cfg.DUTimeout, cfg.HostRoot)
	return newCollector(cfg, reg, discoverer.Discover, walker.Measure)
}

func newCollector(
	cfg *config.Config,
	reg prometheus.Registerer,
	discover func(context.Context) ([]discovery.Volume, error),
	measure func(context.Context, string) diskusage.Measurement,
) *Collector {
	c := &Collector{
		cfg:      *cfg,
		discover: discover,
		measure:  measure,
		cycle:    make(chan struct{}, 1),
		metrics:  newDescriptors(cfg),
	}
	c.current.Store(&snapshot{})
	reg.MustRegister(c)
	return c
}

// Ready reports whether a cycle with successful discovery has completed.
func (c *Collector) Ready() bool {
	return !c.current.Load().lastDiscovery.IsZero()
}

// Run starts a scrape immediately, then runs on a ticker that coalesces missed ticks.
func (c *Collector) Run(ctx context.Context) {
	ticker := time.NewTicker(c.cfg.ScrapeInterval)
	defer ticker.Stop()

	_ = c.ScrapeOnce(ctx) // ScrapeOnce reports completed failures in logs and metrics.
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = c.ScrapeOnce(ctx)
		}
	}
}

// ScrapeOnce performs a single serialized scrape and returns any discovery or parent context error.
func (c *Collector) ScrapeOnce(ctx context.Context) error {
	select {
	case c.cycle <- struct{}{}:
		defer func() { <-c.cycle }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	start := time.Now()
	previous := c.current.Load()
	discoveryCtx, cancel := context.WithTimeout(ctx, c.cfg.DiscoveryTimeout)
	volumes, discoveryErr := c.discover(discoveryCtx)
	if err := discoveryCtx.Err(); err != nil {
		discoveryErr = err
	}
	cancel()
	if err := ctx.Err(); err != nil {
		return err
	}

	next := &snapshot{
		lastDiscovery:    previous.lastDiscovery,
		errors:           previous.errors,
		discoverySuccess: discoveryErr == nil,
	}
	var succeeded, directoryFailures, filesystemFailures, failedVolumes, retained, unavailable int
	if discoveryErr != nil {
		next.errors++
		next.volumes = make(map[volumeLabels]volumeSample, len(previous.volumes))
		for labels, sample := range previous.volumes {
			if !cacheable(sample.volume) {
				sample.measurement = nil
				sample.filesystem = nil
			}
			next.volumes[labels] = sample
		}
	} else {
		samples := c.measureVolumes(ctx, volumes)
		next.volumes = make(map[volumeLabels]volumeSample, len(samples))
		for _, sample := range samples {
			labels := labelsFor(sample.volume)
			if sample.success {
				succeeded++
			} else {
				directoryFailures++
			}
			if !sample.filesystemSuccess {
				filesystemFailures++
			}
			if !sample.success || !sample.filesystemSuccess {
				failedVolumes++
				sample.retain(previous.volumes[labels])
			}
			next.volumes[labels] = sample
		}
		next.errors += uint64(failedVolumes)
	}

	now := time.Now()
	for labels, sample := range next.volumes {
		switch {
		case !sample.fresh(now, c.cfg.MaxStaleAge):
			sample.measurement = nil
			next.volumes[labels] = sample
			unavailable++
		case discoveryErr != nil || !sample.success:
			retained++
		}
	}

	next.filesystems = aggregateFilesystems(ctx, next.volumes, next.discoverySuccess)
	next.lastAttempt = time.Now()
	next.duration = next.lastAttempt.Sub(start)
	next.scrapeSuccess = next.discoverySuccess && failedVolumes == 0
	if next.discoverySuccess {
		next.lastDiscovery = next.lastAttempt
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.current.Store(next)

	if discoveryErr != nil {
		slog.ErrorContext(ctx, "discovery failed", "error", discoveryErr, "timeout", errors.Is(discoveryErr, context.DeadlineExceeded))
	}
	slog.InfoContext(ctx, "scrape complete",
		"discovery_success", next.discoverySuccess,
		"scrape_success", next.scrapeSuccess,
		"volumes", len(next.volumes),
		"measurements_succeeded", succeeded,
		"measurements_failed", directoryFailures,
		"filesystem_observations_failed", filesystemFailures,
		"measurements_retained", retained,
		"measurements_unavailable", unavailable,
		"duration", next.duration,
	)
	if discoveryErr != nil {
		return fmt.Errorf("discover: %w", discoveryErr)
	}
	return nil
}

// Cache reuse requires matching identity, path, capacity, and all metric labels.
func cacheable(v discovery.Volume) bool {
	return v.PVCUID != "" && v.PVUID != "" && v.NodeName != "" && filepath.IsAbs(v.HostPath) &&
		(v.VolumeType == discovery.VolumeTypeLocal || v.VolumeType == discovery.VolumeTypeHostPath)
}

func (c *Collector) measureVolumes(ctx context.Context, volumes []discovery.Volume) []volumeSample {
	samples := make([]volumeSample, len(volumes))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(c.cfg.DUConcurrency, len(volumes)) {
		workers.Go(func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				samples[i] = c.measureVolume(ctx, volumes[i])
			}
		})
	}

dispatch:
	for i := range volumes {
		select {
		case <-ctx.Done():
			break dispatch
		case jobs <- i:
		}
	}
	close(jobs)
	workers.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return samples
}

func (c *Collector) measureVolume(ctx context.Context, volume discovery.Volume) volumeSample {
	start := time.Now()
	measurementCtx, cancel := context.WithTimeout(ctx, c.cfg.DUTimeout)
	result := c.measure(measurementCtx, volume.HostPath)
	if contextErr := measurementCtx.Err(); contextErr != nil {
		result.DirectoryErr = contextErr
	}
	cancel()

	end := time.Now()
	sample := volumeSample{
		volume: volume, duration: end.Sub(start), filesystemID: result.Filesystem.ID,
	}
	if result.FilesystemErr == nil {
		filesystem := result.Filesystem
		sample.filesystem = &filesystem
		sample.filesystemLastSuccess = filesystem.ObservedAt
		sample.filesystemSuccess = true
	}
	if result.DirectoryErr == nil {
		directory := result.Directory
		sample.measurement = &directory
		sample.lastSuccess = end
		sample.success = true
	}
	if (!sample.success || !sample.filesystemSuccess) && ctx.Err() == nil {
		slog.ErrorContext(ctx, "volume measurement failed",
			"pvc", volume.PVCName,
			"namespace", volume.Namespace,
			"pv", volume.PVName,
			"node", volume.NodeName,
			"volume_type", volume.VolumeType,
			"path", volume.HostPath,
			"directory_error", result.DirectoryErr,
			"filesystem_error", result.FilesystemErr,
			"timeout", errors.Is(result.DirectoryErr, context.DeadlineExceeded) || errors.Is(result.FilesystemErr, context.DeadlineExceeded),
		)
	}
	return sample
}
