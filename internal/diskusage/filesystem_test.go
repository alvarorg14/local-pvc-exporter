package diskusage

import (
	"math"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestFilesystemStats(t *testing.T) {
	raw := syscall.Statfs_t{
		Frsize: 4096, Bsize: 8192, Blocks: 100_000, Bfree: 30_000, Bavail: 25_000,
		Files: 50_000, Ffree: 20_000,
	}
	now := time.Now()
	base := Filesystem{
		ID: "8:1:0:0000000000000000", ObservedAt: now,
		CapacityBytes: 409_600_000, FreeBytes: 122_880_000, AvailableBytes: 102_400_000,
		InodesTotal: 50_000, InodesFree: 20_000,
	}
	for _, tt := range []struct {
		name   string
		change func(*syscall.Statfs_t, *Filesystem)
		bad    bool
	}{
		{name: "prefer fragment size"},
		{name: "block size fallback", change: func(r *syscall.Statfs_t, want *Filesystem) {
			r.Frsize = 0
			want.CapacityBytes *= 2
			want.FreeBytes *= 2
			want.AvailableBytes *= 2
		}},
		{name: "zero capacity", change: func(r *syscall.Statfs_t, want *Filesystem) {
			r.Blocks, r.Bfree, r.Bavail = 0, 0, 0
			want.CapacityBytes, want.FreeBytes, want.AvailableBytes = 0, 0, 0
		}},
		{name: "no inodes", change: func(r *syscall.Statfs_t, want *Filesystem) {
			r.Files, r.Ffree, want.InodesTotal, want.InodesFree = 0, 0, 0, 0
		}},
		{name: "unsupported inode counters", change: func(r *syscall.Statfs_t, want *Filesystem) {
			r.Files, r.Ffree = math.MaxUint64, math.MaxUint64
			want.InodesTotal, want.InodesFree = 0, 0
		}},
		{name: "inconsistent inode counters", change: func(r *syscall.Statfs_t, want *Filesystem) {
			r.Ffree = r.Files + 1
			want.InodesTotal, want.InodesFree = 0, 0
		}},
		{name: "missing block size", bad: true, change: func(r *syscall.Statfs_t, _ *Filesystem) { r.Frsize, r.Bsize = 0, 0 }},
		{name: "negative fragment size", bad: true, change: func(r *syscall.Statfs_t, _ *Filesystem) { r.Frsize = -1 }},
		{name: "negative fallback size", bad: true, change: func(r *syscall.Statfs_t, _ *Filesystem) { r.Frsize, r.Bsize = 0, -1 }},
		{name: "free exceeds total", bad: true, change: func(r *syscall.Statfs_t, _ *Filesystem) { r.Bfree = r.Blocks + 1 }},
		{name: "available exceeds free", bad: true, change: func(r *syscall.Statfs_t, _ *Filesystem) { r.Bavail = r.Bfree + 1 }},
		{name: "out of range blocks", bad: true, change: func(r *syscall.Statfs_t, _ *Filesystem) { r.Blocks = math.MaxUint64 }},
		{name: "byte overflow", bad: true, change: func(r *syscall.Statfs_t, _ *Filesystem) { r.Blocks = math.MaxInt64/4096 + 1 }},
		{name: "largest signed capacity", change: func(r *syscall.Statfs_t, want *Filesystem) {
			r.Frsize, r.Blocks = 1, math.MaxInt64
			want.CapacityBytes, want.FreeBytes, want.AvailableBytes = math.MaxInt64, 30_000, 25_000
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input, want := raw, base
			if tt.change != nil {
				tt.change(&input, &want)
			}
			got, err := filesystemStats(unix.Mkdev(8, 1), input, now)
			if tt.bad {
				if err == nil || got != (Filesystem{ID: base.ID}) {
					t.Fatalf("got %+v, %v, want only a known identity and an error", got, err)
				}
			} else if err != nil || got != want {
				t.Fatalf("got %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestFilesystemIdentity(t *testing.T) {
	raw := syscall.Statfs_t{Bsize: 4096, Type: 0xef53}
	dev := unix.Mkdev(259, 1)
	now := time.Now()
	ids := make(map[string]bool)
	for _, tt := range []struct {
		device uint64
		fsid   [2]int32
		kind   int64
	}{
		{dev, [2]int32{}, raw.Type},
		{unix.Mkdev(259, 2), [2]int32{}, raw.Type},
		{unix.Mkdev(8, 1), [2]int32{}, raw.Type},
		{dev, [2]int32{1, -2}, raw.Type},
		{dev, [2]int32{}, 0x9123683e},
	} {
		input := raw
		input.Fsid.X__val, input.Type = tt.fsid, tt.kind
		first, err := filesystemStats(tt.device, input, now)
		if err != nil || first.ID == "" || ids[first.ID] {
			t.Fatalf("expected a distinct filesystem identity, got %+v, %v", first, err)
		}
		ids[first.ID] = true
		input.Blocks = 100
		next, err := filesystemStats(tt.device, input, now.Add(time.Second))
		if err != nil || first.ID != next.ID {
			t.Fatalf("identity changed with time or capacity: %v -> %v (%v)", first.ID, next.ID, err)
		}
	}
}

func TestFilesystemObservationFromOpenDirectory(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	first := New(time.Second, root).Measure(t.Context(), data)
	other := New(time.Second, filepath.Dir(root)).Measure(t.Context(), root)
	if first.DirectoryErr != nil || first.FilesystemErr != nil || other.DirectoryErr != nil || other.FilesystemErr != nil {
		t.Fatalf("measuring directories failed: %+v, %+v", first, other)
	}
	fs := first.Filesystem
	if fs.ID == "" || fs.ID != other.Filesystem.ID || fs.ObservedAt.Before(before) || fs.ObservedAt.After(time.Now()) {
		t.Fatalf("unexpected observations for different directories and host roots: %+v, %+v", fs, other.Filesystem)
	}
	dir, err := os.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	var raw syscall.Statfs_t
	if err := syscall.Fstatfs(int(dir.Fd()), &raw); err != nil {
		t.Fatal(err)
	}
	unit := raw.Frsize
	if unit == 0 {
		unit = raw.Bsize
	}
	if fs.CapacityBytes != int64(raw.Blocks)*unit || fs.FreeBytes > fs.CapacityBytes ||
		fs.AvailableBytes > fs.FreeBytes || fs.FreeBytes%unit != 0 || fs.AvailableBytes%unit != 0 {
		t.Errorf("unexpected byte counts: %+v, raw stats %+v", fs, raw)
	}
	if fs.InodesTotal != int64(raw.Files) || fs.InodesFree > fs.InodesTotal {
		t.Errorf("unexpected inode counts: %+v, raw stats %+v", fs, raw)
	}
}

func TestWalkSkipsOpenedDirectoryOnDifferentFilesystem(t *testing.T) {
	info, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open("/proc")
	if err != nil {
		t.Skipf("a distinct test filesystem is unavailable: %v", err)
	}
	defer func() { _ = dir.Close() }()
	other, err := dir.Stat()
	if err != nil {
		t.Fatal(err)
	}
	walk := usageWalk{dev: deviceID(info.Sys()), seen: make(map[inodeKey]struct{})}
	if walk.dev == deviceID(other.Sys()) {
		t.Skip("test directories are on the same filesystem")
	}
	if err := walk.directory(t.Context(), dir, other); err != nil || walk.result != (Result{}) || len(walk.seen) != 0 {
		t.Fatalf("walk crossed a filesystem boundary: %+v, %v", walk, err)
	}
}
