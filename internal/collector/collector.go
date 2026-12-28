package collector

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/alvarorg14/local-pvc-exporter/internal/config"
	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

// volumeSample holds scraped metrics for a single volume.
type volumeSample struct {
	labels        prometheus.Labels
	capacityBytes int64
	usedBytes     int64
	inodesUsed    int64
	inodesTotal   int64
	inodesFree    int64
}

// Collector scrapes PVC metrics on an interval and exposes them via Prometheus.
type Collector struct {
	cfg      *config.Config
	discover func(context.Context) ([]discovery.Volume, error)
	measure  func(context.Context, string) (diskusage.Result, error)

	mu            sync.RWMutex
	samples       []volumeSample
	lastScrape    time.Time
	scrapeErrors  float64
	scrapeSeconds float64

	capacityGauge   *prometheus.GaugeVec
	usedGauge       *prometheus.GaugeVec
	availableGauge  *prometheus.GaugeVec
	usedRatioGauge  *prometheus.GaugeVec
	inodesUsedGauge *prometheus.GaugeVec
	inodesGauge     *prometheus.GaugeVec
	inodesFreeGauge *prometheus.GaugeVec

	scrapeDuration prometheus.Gauge
	scrapeErrorsM  prometheus.Gauge
	lastScrapeTS   prometheus.Gauge
}

// New creates a Collector and registers metrics with the provided registry.
func New(cfg *config.Config, client *kube.Client, reg prometheus.Registerer) *Collector {
	discoverer := discovery.New(client, cfg.NodeName, cfg.HostRoot, cfg.HostRootMountPath, cfg.RequireHostPathNodeAffinity)
	walker := diskusage.New(cfg.DUTimeout, cfg.HostRoot)
	return newCollector(cfg, reg, discoverer.Discover, walker.Measure)
}

func newCollector(
	cfg *config.Config,
	reg prometheus.Registerer,
	discover func(context.Context) ([]discovery.Volume, error),
	measure func(context.Context, string) (diskusage.Result, error),
) *Collector {
	suffix := cfg.MetricSuffix()
	prefix := cfg.MetricPrefix

	c := &Collector{
		cfg:      cfg,
		discover: discover,
		measure:  measure,
	}

	labelNames := []string{
		"persistentvolumeclaim",
		"namespace",
		"persistentvolume",
		"storageclass",
		"node",
		"volume_type",
	}

	c.capacityGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: prefix + "_capacity_" + suffix,
		Help: "Declared capacity of the PVC.",
	}, labelNames)

	c.usedGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: prefix + "_used_" + suffix,
		Help: "Measured used capacity of the PVC (du-style).",
	}, labelNames)

	c.availableGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: prefix + "_available_" + suffix,
		Help: "Available capacity of the PVC (capacity minus used, clamped at 0).",
	}, labelNames)

	c.usedRatioGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: prefix + "_used_ratio",
		Help: "Ratio of used to declared capacity (0..1).",
	}, labelNames)

	c.inodesUsedGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: prefix + "_inodes_used",
		Help: "Number of files and directories in the PVC data path.",
	}, labelNames)

	c.inodesGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: prefix + "_inodes",
		Help: "Total inodes of the filesystem backing the PVC data path.",
	}, labelNames)

	c.inodesFreeGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: prefix + "_inodes_free",
		Help: "Free inodes of the filesystem backing the PVC data path.",
	}, labelNames)

	c.scrapeDuration = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: prefix + "_scrape_duration_seconds",
		Help: "Duration of the last scrape in seconds.",
	})

	c.scrapeErrorsM = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: prefix + "_scrape_errors_total",
		Help: "Total number of scrape errors encountered.",
	})

	c.lastScrapeTS = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: prefix + "_last_scrape_timestamp_seconds",
		Help: "Unix timestamp of the last successful scrape.",
	})

	reg.MustRegister(
		c.capacityGauge,
		c.usedGauge,
		c.availableGauge,
		c.usedRatioGauge,
		c.inodesUsedGauge,
		c.inodesGauge,
		c.inodesFreeGauge,
		c.scrapeDuration,
		c.scrapeErrorsM,
		c.lastScrapeTS,
	)

	return c
}

// Run starts the background scrape loop until ctx is cancelled.
func (c *Collector) Run(ctx context.Context) {
	_ = c.ScrapeOnce(ctx) // ScrapeOnce logs discovery errors and records them in metrics.

	ticker := time.NewTicker(c.cfg.ScrapeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = c.ScrapeOnce(ctx)
		}
	}
}

// ScrapeOnce performs a single scrape and returns any discovery error.
func (c *Collector) ScrapeOnce(ctx context.Context) error {
	start := time.Now()
	slog.Info("starting scrape")

	volumes, err := c.discover(ctx)
	if err != nil {
		slog.Error("discovery failed", "error", err)
		c.recordScrapeFailure(start)
		return fmt.Errorf("discover: %w", err)
	}

	samples := make([]volumeSample, 0, len(volumes))
	sem := make(chan struct{}, c.cfg.DUConcurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var scrapeErrors int

	for _, vol := range volumes {
		wg.Add(1)
		go func(vol discovery.Volume) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			result, err := c.measure(ctx, vol.HostPath)
			if err != nil {
				slog.Error("du failed",
					"pvc", vol.PVCName,
					"namespace", vol.Namespace,
					"pv", vol.PVName,
					"node", vol.NodeName,
					"volume_type", vol.VolumeType,
					"path", vol.HostPath,
					"error", err,
				)
				mu.Lock()
				scrapeErrors++
				mu.Unlock()
				return
			}

			labels := prometheus.Labels{
				"persistentvolumeclaim": vol.PVCName,
				"namespace":             vol.Namespace,
				"persistentvolume":      vol.PVName,
				"storageclass":          vol.StorageClass,
				"node":                  vol.NodeName,
				"volume_type":           string(vol.VolumeType),
			}

			mu.Lock()
			samples = append(samples, volumeSample{
				labels:        labels,
				capacityBytes: vol.CapacityBytes,
				usedBytes:     result.UsedBytes,
				inodesUsed:    result.InodesUsed,
				inodesTotal:   result.InodesTotal,
				inodesFree:    result.InodesFree,
			})
			mu.Unlock()
		}(vol)
	}

	wg.Wait()

	c.updateMetrics(samples, time.Since(start), float64(scrapeErrors))
	slog.Info("scrape complete",
		"volumes", len(samples),
		"errors", scrapeErrors,
		"duration", time.Since(start),
	)
	return nil
}

func (c *Collector) updateMetrics(samples []volumeSample, duration time.Duration, errors float64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.capacityGauge.Reset()
	c.usedGauge.Reset()
	c.availableGauge.Reset()
	c.usedRatioGauge.Reset()
	c.inodesUsedGauge.Reset()
	c.inodesGauge.Reset()
	c.inodesFreeGauge.Reset()

	for _, s := range samples {
		capacity := c.cfg.ConvertBytes(s.capacityBytes)
		used := c.cfg.ConvertBytes(s.usedBytes)
		available := c.cfg.ConvertBytes(maxInt64(0, s.capacityBytes-s.usedBytes))

		c.capacityGauge.With(s.labels).Set(capacity)
		c.usedGauge.With(s.labels).Set(used)
		c.availableGauge.With(s.labels).Set(available)

		var ratio float64
		if s.capacityBytes > 0 {
			ratio = float64(s.usedBytes) / float64(s.capacityBytes)
		}
		c.usedRatioGauge.With(s.labels).Set(ratio)
		c.inodesUsedGauge.With(s.labels).Set(float64(s.inodesUsed))
		c.inodesGauge.With(s.labels).Set(float64(s.inodesTotal))
		c.inodesFreeGauge.With(s.labels).Set(float64(s.inodesFree))
	}

	c.samples = samples
	c.lastScrape = time.Now()
	c.scrapeSeconds = duration.Seconds()
	c.scrapeErrors += errors

	c.scrapeDuration.Set(c.scrapeSeconds)
	c.scrapeErrorsM.Set(c.scrapeErrors)
	c.lastScrapeTS.Set(float64(c.lastScrape.Unix()))
}

func (c *Collector) recordScrapeFailure(start time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.scrapeErrors++
	c.scrapeSeconds = time.Since(start).Seconds()
	c.scrapeDuration.Set(c.scrapeSeconds)
	c.scrapeErrorsM.Set(c.scrapeErrors)
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
