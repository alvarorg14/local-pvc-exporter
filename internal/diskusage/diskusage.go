package diskusage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alvarorg14/local-pvc-exporter/internal/hostmount"
)

const blockSize = 512

// Result holds the legacy PVC usage and inode counters.
type Result struct {
	UsedBytes   int64
	InodesUsed  int64
	InodesTotal int64
	InodesFree  int64
}

// Measurement holds the independent outcomes of a filesystem probe and walk.
type Measurement struct {
	Directory     Result
	DirectoryErr  error
	Filesystem    Filesystem
	FilesystemErr error
}

func failedMeasurement(err error) Measurement {
	return Measurement{DirectoryErr: err, FilesystemErr: err}
}

// Walker measures directory usage du-style under a configured host mount.
type Walker struct {
	timeout  time.Duration
	hostRoot string
}

// New creates a Walker with the given per-walk timeout and host mount.
func New(timeout time.Duration, hostRoot string) *Walker {
	return &Walker{timeout: timeout, hostRoot: hostRoot}
}

// Measure probes the filesystem and walks a directory beneath the host mount.
func (w *Walker) Measure(ctx context.Context, path string) Measurement {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()

	if err := ctx.Err(); err != nil {
		return failedMeasurement(err)
	}
	if path == "" {
		return failedMeasurement(fmt.Errorf("stat root: %w", os.ErrNotExist))
	}
	path, err := hostmount.CleanAbsolute(path)
	if err != nil {
		return failedMeasurement(err)
	}
	relative, err := filepath.Rel(w.hostRoot, path)
	if err != nil || !filepath.IsLocal(relative) {
		return failedMeasurement(fmt.Errorf("volume path %q is outside host root %q", path, w.hostRoot))
	}

	root, err := os.OpenRoot(w.hostRoot)
	if err != nil {
		return failedMeasurement(fmt.Errorf("open host root %q: %w", w.hostRoot, err))
	}
	defer func() { _ = root.Close() }()

	dir, err := hostmount.OpenDirectory(root, relative)
	if errors.Is(err, syscall.ENOTDIR) {
		return failedMeasurement(fmt.Errorf("stat root %q: path is not a directory or ends in a symlink: %w", path, err))
	}
	if err != nil {
		return failedMeasurement(fmt.Errorf("stat root %q: %w", path, err))
	}
	defer func() { _ = dir.Close() }()

	info, err := dir.Stat()
	if err != nil {
		return failedMeasurement(fmt.Errorf("stat root %q: %w", path, err))
	}
	if err := ctx.Err(); err != nil {
		return failedMeasurement(err)
	}
	var fs syscall.Statfs_t
	if err := syscall.Fstatfs(int(dir.Fd()), &fs); err != nil {
		return failedMeasurement(fmt.Errorf("statfs %q: %w", path, err))
	}
	observedAt := time.Now()
	if err := ctx.Err(); errors.Is(err, context.Canceled) {
		return failedMeasurement(err)
	}
	if deadline, ok := ctx.Deadline(); ok && !observedAt.Before(deadline) {
		return failedMeasurement(context.DeadlineExceeded)
	}
	dev := deviceID(info.Sys())
	filesystem, filesystemErr := filesystemStats(dev, fs, observedAt)
	measurement := Measurement{Filesystem: filesystem, FilesystemErr: filesystemErr}

	walk := usageWalk{
		dev:  dev,
		seen: make(map[inodeKey]struct{}),
		result: Result{
			InodesTotal: int64(fs.Files),
			InodesFree:  int64(fs.Ffree),
		},
	}
	if err := walk.directory(ctx, dir, info); err != nil {
		measurement.DirectoryErr = fmt.Errorf("walk %q: %w", path, err)
		return measurement
	}
	measurement.Directory = walk.result
	return measurement
}

type usageWalk struct {
	dev    uint64
	seen   map[inodeKey]struct{}
	result Result
}

func (w *usageWalk) directory(ctx context.Context, dir *os.File, info os.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !w.count(info) {
		return nil
	}

	// Readdir returns no-follow metadata relative to the open directory.
	// Opening children by descriptor keeps the walk anchored during renames.
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := dir.Readdir(128)
		if err != nil && err != io.EOF {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !entry.IsDir() {
				w.count(entry)
				continue
			}
			if deviceID(entry.Sys()) != w.dev {
				continue
			}
			if err := w.child(ctx, dir, entry.Name()); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return ctx.Err()
		}
	}
}

func (w *usageWalk) child(ctx context.Context, parent *os.File, name string) error {
	child, err := hostmount.OpenChildDirectory(parent, name)
	if err != nil {
		return err
	}
	defer func() { _ = child.Close() }()
	info, err := child.Stat()
	if err != nil {
		return err
	}
	return w.directory(ctx, child, info)
}

func (w *usageWalk) count(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	key := inodeKey{dev: deviceID(stat), ino: uint64(stat.Ino)}
	if key.dev != w.dev {
		return false
	}
	if _, exists := w.seen[key]; exists {
		return false
	}
	w.seen[key] = struct{}{}
	w.result.UsedBytes += stat.Blocks * blockSize
	w.result.InodesUsed++
	return true
}

type inodeKey struct {
	dev uint64
	ino uint64
}

func deviceID(sys any) uint64 {
	if stat, ok := sys.(*syscall.Stat_t); ok {
		return uint64(stat.Dev) //nolint:unconvert // Dev type varies by platform.
	}
	return 0
}
