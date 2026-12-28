package collector

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/alvarorg14/local-pvc-exporter/internal/config"
)

type descriptors struct {
	all []*prometheus.Desc

	capacity, used, available, usedRatio, inodesUsed, inodesTotal, inodesFree *prometheus.Desc
	volumeSuccess, volumeLastSuccess, volumeDuration                          *prometheus.Desc
	discoverySuccess, scrapeSuccess, duration, errors, lastDiscovery          *prometheus.Desc
	lastAttempt, volumes, interval                                            *prometheus.Desc
}

func newDescriptors(cfg *config.Config) descriptors {
	var d descriptors
	metric := func(name, help string, labels ...string) *prometheus.Desc {
		desc := prometheus.NewDesc(cfg.MetricPrefix+"_"+name, help, labels, nil)
		d.all = append(d.all, desc)
		return desc
	}
	labels := []string{"persistentvolumeclaim", "namespace", "persistentvolume", "storageclass", "node", "volume_type"}
	unit := cfg.MetricSuffix()
	d.capacity = metric("capacity_"+unit, "Declared storage capacity from the PV specification.", labels...)
	d.used = metric("used_"+unit, "Measured used capacity of the PVC (du-style).", labels...)
	d.available = metric("available_"+unit, "Declared PV capacity minus measured PVC usage, clamped at zero.", labels...)
	d.usedRatio = metric("used_ratio", "Ratio of measured PVC usage to declared PV capacity, which can exceed 1.", labels...)
	d.inodesUsed = metric("inodes_used", "Distinct inodes counted by the walk of the PVC data path.", labels...)
	d.inodesTotal = metric("inodes", "Total inodes of the filesystem backing the PVC data path.", labels...)
	d.inodesFree = metric("inodes_free", "Free inodes of the filesystem backing the PVC data path.", labels...)
	d.volumeSuccess = metric("volume_scrape_success", "Whether the latest measurement attempt for the PVC succeeded.", labels...)
	d.volumeLastSuccess = metric("volume_last_success_timestamp_seconds", "Unix timestamp of the last successful measurement for the PVC, or zero if none.", labels...)
	d.volumeDuration = metric("volume_scrape_duration_seconds", "Duration of the latest measurement attempt for the PVC in seconds.", labels...)
	d.discoverySuccess = metric("discovery_success", "Whether discovery succeeded in the latest completed collection attempt.")
	d.scrapeSuccess = metric("scrape_success", "Whether discovery and all volume measurements succeeded in the latest completed collection attempt.")
	d.duration = metric("scrape_duration_seconds", "Duration of the latest completed collection attempt in seconds.")
	d.errors = metric("scrape_errors_total", "Total discovery and volume measurement errors since exporter start.")
	d.lastDiscovery = metric("last_scrape_timestamp_seconds", "Unix timestamp of the latest completed cycle with successful discovery, or zero if none.")
	d.lastAttempt = metric("last_scrape_attempt_timestamp_seconds", "Unix timestamp of the latest completed collection attempt, or zero if none.")
	d.volumes = metric("scrape_volumes", "Number of eligible volumes found in the latest completed cycle with successful discovery.")
	d.interval = metric("scrape_interval_seconds", "Configured interval between background collection cycles in seconds.")
	return d
}

// Describe sends the stable descriptors for every metric.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range c.metrics.all {
		ch <- desc
	}
}

// Collect exposes one completed snapshot and checks storage freshness at request time.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	s := c.current.Load()
	now := time.Now()
	d := &c.metrics
	gauge := func(desc *prometheus.Desc, value float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labels...)
	}

	gauge(d.discoverySuccess, status(s.discoverySuccess))
	gauge(d.scrapeSuccess, status(s.scrapeSuccess))
	gauge(d.duration, s.duration.Seconds())
	ch <- prometheus.MustNewConstMetric(d.errors, prometheus.CounterValue, float64(s.errors))
	gauge(d.lastDiscovery, timestamp(s.lastDiscovery))
	gauge(d.lastAttempt, timestamp(s.lastAttempt))
	gauge(d.volumes, float64(len(s.volumes)))
	gauge(d.interval, c.cfg.ScrapeInterval.Seconds())

	for labels, sample := range s.volumes {
		gauge(d.volumeSuccess, status(sample.success), labels[:]...)
		gauge(d.volumeLastSuccess, timestamp(sample.lastSuccess), labels[:]...)
		gauge(d.volumeDuration, sample.duration.Seconds(), labels[:]...)
		if !sample.fresh(now, c.cfg.MaxStaleAge) {
			continue
		}
		m := sample.measurement
		capacity := sample.volume.CapacityBytes
		var ratio float64
		if capacity > 0 {
			ratio = float64(m.UsedBytes) / float64(capacity)
		}
		gauge(d.capacity, c.cfg.ConvertBytes(capacity), labels[:]...)
		gauge(d.used, c.cfg.ConvertBytes(m.UsedBytes), labels[:]...)
		gauge(d.available, c.cfg.ConvertBytes(max(0, capacity-m.UsedBytes)), labels[:]...)
		gauge(d.usedRatio, ratio, labels[:]...)
		gauge(d.inodesUsed, float64(m.InodesUsed), labels[:]...)
		gauge(d.inodesTotal, float64(m.InodesTotal), labels[:]...)
		gauge(d.inodesFree, float64(m.InodesFree), labels[:]...)
	}
}

func status(success bool) float64 {
	if success {
		return 1
	}
	return 0
}

func timestamp(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Unix())
}
