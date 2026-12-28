package collector

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
)

type filesystemLabels [2]string

type filesystemSample struct {
	observation *diskusage.Filesystem
	source      volumeLabels
	success     bool
}

func (s *volumeSample) retain(old volumeSample) {
	if s.volume != old.volume || !cacheable(s.volume) {
		return
	}
	if s.filesystemID != "" && old.filesystemID != "" && s.filesystemID != old.filesystemID {
		// A remount invalidates both caches, even if the new counters are invalid.
		return
	}
	if s.filesystemID == "" {
		s.filesystemID = old.filesystemID
	}
	if !s.success {
		s.measurement = old.measurement
		s.lastSuccess = old.lastSuccess
	}
	if !s.filesystemSuccess {
		s.filesystem = old.filesystem
		s.filesystemLastSuccess = old.filesystemLastSuccess
	}
}

func freshFilesystem(observation *diskusage.Filesystem, now time.Time, maxAge time.Duration) bool {
	return observation != nil && now.Sub(observation.ObservedAt) < maxAge
}

func aggregateFilesystems(ctx context.Context, volumes map[volumeLabels]volumeSample, discoverySuccess bool) map[filesystemLabels]filesystemSample {
	filesystems := make(map[filesystemLabels]filesystemSample)
	reported := make(map[filesystemLabels]bool)
	for labels, volume := range volumes {
		observation := volume.filesystem
		if observation == nil {
			continue
		}
		key := filesystemLabels{volume.volume.NodeName, observation.ID}
		sample := filesystems[key]
		previous := sample.observation
		if discoverySuccess && volume.filesystemSuccess && previous != nil && volumes[sample.source].filesystemSuccess &&
			previous.CapacityBytes != observation.CapacityBytes && !reported[key] {
			reported[key] = true
			slog.WarnContext(ctx, "volumes report different capacities for the same filesystem",
				"node", key[0], "filesystem_id", key[1],
				"pv", labels[2], "capacity_bytes", observation.CapacityBytes,
				"other_pv", sample.source[2], "other_capacity_bytes", previous.CapacityBytes)
		}
		if previous == nil || observation.ObservedAt.After(previous.ObservedAt) ||
			(observation.ObservedAt.Equal(previous.ObservedAt) && slices.Compare(labels[:], sample.source[:]) < 0) {
			sample.observation = observation
			sample.source = labels
		}
		sample.success = sample.success || volume.filesystemSuccess
		filesystems[key] = sample
	}
	return filesystems
}
