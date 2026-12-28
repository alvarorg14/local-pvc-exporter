package collector

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
)

func TestSnapshotsStayBoundedAcrossVolumeChurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const size, rounds = 40, 20
		reg := prometheus.NewRegistry()
		cfg := testConfig()
		volumes := make([]discovery.Volume, size)
		var generation int
		var unavailable bool
		c := newCollector(cfg, reg, func(context.Context) ([]discovery.Volume, error) {
			return volumes, nil
		}, func(_ context.Context, path string) diskusage.Measurement {
			if unavailable && path == volumes[0].HostPath {
				err := errors.New("test volume unavailable")
				return diskusage.Measurement{DirectoryErr: err, FilesystemErr: err}
			}
			return diskusage.Measurement{
				Directory:  diskusage.Result{UsedBytes: 512, InodesUsed: 2},
				Filesystem: observedFilesystem(fmt.Sprintf("filesystem-%d", generation), time.Now()),
			}
		})

		gather := make(chan struct{})
		gathered := make(chan error, 1)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			for range gather {
				_, err := reg.Gather()
				gathered <- err
			}
		}()
		defer func() {
			close(gather)
			<-stopped
		}()

		for generation = range rounds {
			// Half the names survive a transition, but their filesystem changes.
			// The other half get new names, so retaining old snapshots grows the cache.
			for i := range volumes {
				name := fmt.Sprintf("fixed-%d", i)
				if i >= size/2 {
					name = fmt.Sprintf("generation-%d-volume-%d", generation, i)
				}
				volumes[i] = testVolume(name)
			}
			for _, fail := range []bool{false, true, false} {
				unavailable = fail
				gather <- struct{}{}
				if err := c.ScrapeOnce(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := <-gathered; err != nil {
					t.Fatalf("concurrent gather: %v", err)
				}
				snapshot := c.current.Load()
				if len(snapshot.volumes) != size || len(snapshot.filesystems) != 1 {
					t.Fatalf("generation %d has %d volumes and %d filesystems", generation, len(snapshot.volumes), len(snapshot.filesystems))
				}
				for _, volume := range volumes {
					sample := snapshot.volumes[labelsFor(volume)]
					wantID := fmt.Sprintf("filesystem-%d", generation)
					if sample.measurement == nil || sample.filesystem == nil || sample.filesystem.ID != wantID {
						t.Fatalf("generation %d volume %s has missing or incompatible observations", generation, volume.PVCName)
					}
				}
				if fail {
					time.Sleep(cfg.MaxStaleAge)
					metrics := gatherMetrics(t, reg)
					checkNamesAbsent(t, metrics, "used_bytes", "volume_filesystem_info", "filesystem_capacity_bytes")
					if len(metrics["local_pvc_volume_scrape_success"]) != size ||
						len(metrics["local_pvc_filesystem_scrape_success"]) != 1 {
						t.Fatalf("expiration removed last-known health in generation %d", generation)
					}
				}
			}
		}
	})
}
