package diskusage

import (
	"fmt"
	"math"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Filesystem holds one descriptor-based observation. The identity can be
// known even when the counters are invalid.
type Filesystem struct {
	ID         string
	ObservedAt time.Time

	CapacityBytes  int64
	FreeBytes      int64
	AvailableBytes int64
	InodesTotal    int64
	InodesFree     int64
}

func filesystemStats(dev uint64, fs syscall.Statfs_t, observedAt time.Time) (Filesystem, error) {
	filesystem := Filesystem{
		ID: fmt.Sprintf("%d:%d:%x:%08x%08x", unix.Major(dev), unix.Minor(dev), fs.Type,
			uint32(fs.Fsid.X__val[0]), uint32(fs.Fsid.X__val[1])),
	}
	size := fs.Frsize
	if size == 0 {
		size = fs.Bsize
	}
	if size <= 0 {
		return filesystem, fmt.Errorf("invalid filesystem allocation unit: %d", size)
	}
	if fs.Bfree > fs.Blocks || fs.Bavail > fs.Bfree {
		return filesystem, fmt.Errorf("inconsistent filesystem block counts: total=%d free=%d available=%d",
			fs.Blocks, fs.Bfree, fs.Bavail)
	}
	if fs.Blocks > uint64(math.MaxInt64/size) {
		return filesystem, fmt.Errorf("filesystem capacity exceeds the supported byte range: %d blocks of %d bytes", fs.Blocks, size)
	}
	filesystem.ObservedAt = observedAt
	filesystem.CapacityBytes = int64(fs.Blocks) * size
	filesystem.FreeBytes = int64(fs.Bfree) * size
	filesystem.AvailableBytes = int64(fs.Bavail) * size
	if fs.Files <= math.MaxInt64 && fs.Ffree <= fs.Files {
		filesystem.InodesTotal = int64(fs.Files)
		filesystem.InodesFree = int64(fs.Ffree)
	}
	return filesystem, nil
}
