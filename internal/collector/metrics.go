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

	filesystemCapacity, filesystemUsed, filesystemFree, filesystemAvailable    *prometheus.Desc
	filesystemUsedRatio, filesystemAvailableRatio                              *prometheus.Desc
	filesystemInodesTotal, filesystemInodesUsed, filesystemInodesFree          *prometheus.Desc
	filesystemInodesUsedRatio, filesystemSuccess, filesystemLastSuccess        *prometheus.Desc
	volumeFilesystemInfo, volumeFilesystemSuccess, volumeFilesystemLastSuccess *prometheus.Desc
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
	d.scrapeSuccess = metric("scrape_success", "Whether discovery and every PVC directory measurement and filesystem observation succeeded in the latest completed collection attempt.")
	d.duration = metric("scrape_duration_seconds", "Duration of the latest completed collection attempt in seconds.")
	d.errors = metric("scrape_errors_total", "Total discovery failures and failed volume attempts since exporter start, counted once per volume attempt.")
	d.lastDiscovery = metric("last_scrape_timestamp_seconds", "Unix timestamp of the latest completed cycle with successful discovery, or zero if none.")
	d.lastAttempt = metric("last_scrape_attempt_timestamp_seconds", "Unix timestamp of the latest completed collection attempt, or zero if none.")
	d.volumes = metric("scrape_volumes", "Number of eligible volumes found in the latest completed cycle with successful discovery.")
	d.interval = metric("scrape_interval_seconds", "Configured interval between background collection cycles in seconds.")

	fsLabels := []string{"node", "filesystem_id"}
	d.filesystemCapacity = metric("filesystem_capacity_"+unit, "Total backing filesystem capacity.", fsLabels...)
	d.filesystemUsed = metric("filesystem_used_"+unit, "Allocated space on the backing filesystem.", fsLabels...)
	d.filesystemFree = metric("filesystem_free_"+unit, "Total free space on the backing filesystem, including space unavailable to unprivileged users.", fsLabels...)
	d.filesystemAvailable = metric("filesystem_available_"+unit, "Backing filesystem space available to unprivileged users.", fsLabels...)
	d.filesystemUsedRatio = metric("filesystem_used_ratio", "Allocated space divided by total backing filesystem capacity.", fsLabels...)
	d.filesystemAvailableRatio = metric("filesystem_available_ratio", "Space available to unprivileged users divided by total backing filesystem capacity.", fsLabels...)
	d.filesystemInodesTotal = metric("filesystem_inodes_total", "Total inodes on the backing filesystem.", fsLabels...)
	d.filesystemInodesUsed = metric("filesystem_inodes_used", "In-use inodes on the backing filesystem.", fsLabels...)
	d.filesystemInodesFree = metric("filesystem_inodes_free", "Free inodes on the backing filesystem.", fsLabels...)
	d.filesystemInodesUsedRatio = metric("filesystem_inodes_used_ratio", "In-use inodes divided by total backing filesystem inodes.", fsLabels...)
	d.filesystemSuccess = metric("filesystem_scrape_success", "Whether any associated PVC successfully observed this filesystem in the latest discovery-success cycle.", fsLabels...)
	d.filesystemLastSuccess = metric("filesystem_last_success_timestamp_seconds", "Unix timestamp of the newest successful observation retained for this filesystem.", fsLabels...)
	d.volumeFilesystemSuccess = metric("volume_filesystem_scrape_success", "Whether the latest backing filesystem observation for the PVC succeeded.", labels...)
	d.volumeFilesystemLastSuccess = metric("volume_filesystem_last_success_timestamp_seconds", "Unix timestamp of the last successful backing filesystem observation for the PVC, or zero if none.", labels...)
	d.volumeFilesystemInfo = metric("volume_filesystem_info", "Verified relationship between a PVC and its backing filesystem.", append(labels, "filesystem_id")...)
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
		gauge(d.volumeFilesystemSuccess, status(sample.filesystemSuccess), labels[:]...)
		gauge(d.volumeFilesystemLastSuccess, timestamp(sample.filesystemLastSuccess), labels[:]...)
		if freshFilesystem(sample.filesystem, now, c.cfg.MaxStaleAge) {
			gauge(d.volumeFilesystemInfo, 1, append(labels[:], sample.filesystem.ID)...)
		}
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

	for labels, sample := range s.filesystems {
		m := sample.observation
		gauge(d.filesystemSuccess, status(sample.success), labels[:]...)
		gauge(d.filesystemLastSuccess, timestamp(m.ObservedAt), labels[:]...)
		if !freshFilesystem(m, now, c.cfg.MaxStaleAge) {
			continue
		}
		used := m.CapacityBytes - m.FreeBytes
		gauge(d.filesystemCapacity, c.cfg.ConvertBytes(m.CapacityBytes), labels[:]...)
		gauge(d.filesystemUsed, c.cfg.ConvertBytes(used), labels[:]...)
		gauge(d.filesystemFree, c.cfg.ConvertBytes(m.FreeBytes), labels[:]...)
		gauge(d.filesystemAvailable, c.cfg.ConvertBytes(m.AvailableBytes), labels[:]...)
		if m.CapacityBytes > 0 {
			gauge(d.filesystemUsedRatio, float64(used)/float64(m.CapacityBytes), labels[:]...)
			gauge(d.filesystemAvailableRatio, float64(m.AvailableBytes)/float64(m.CapacityBytes), labels[:]...)
		}
		if m.InodesTotal > 0 {
			usedInodes := m.InodesTotal - m.InodesFree
			gauge(d.filesystemInodesTotal, float64(m.InodesTotal), labels[:]...)
			gauge(d.filesystemInodesUsed, float64(usedInodes), labels[:]...)
			gauge(d.filesystemInodesFree, float64(m.InodesFree), labels[:]...)
			gauge(d.filesystemInodesUsedRatio, float64(usedInodes)/float64(m.InodesTotal), labels[:]...)
		}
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
