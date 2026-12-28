package diskusage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMeasureEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	got := assertUsage(t, root, root)
	var fs syscall.Statfs_t
	if err := syscall.Statfs(root, &fs); err != nil {
		t.Fatal(err)
	}
	if got.InodesTotal != int64(fs.Files) || got.InodesFree < 0 || got.InodesFree > got.InodesTotal {
		t.Errorf("filesystem inode metrics = total %d, free %d, want total %d and free within [0,total]",
			got.InodesTotal, got.InodesFree, fs.Files)
	}
}

func TestMeasureNestedFiles(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	nested := filepath.Join(sub, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(root, "small")
	second := filepath.Join(nested, "large")
	writeFile(t, first, 3)
	writeFile(t, second, 23*1024)
	assertUsage(t, root, root, sub, nested, first, second)
}

func TestMeasureDeduplicatesHardLinksAndSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "original")
	writeFile(t, original, 23*1024)
	if err := os.Link(original, filepath.Join(root, "hard-link")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "unrelated"), 64*1024)
	for name, target := range map[string]string{
		"external-dir": outside, "internal-file": original, "dangling": filepath.Join(outside, "missing"),
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	assertUsage(t, root, root, original)
}

func TestMeasureSparseFileUsesAllocatedBlocks(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sparse")
	writeFile(t, path, 8192)
	const apparentSize = 64 * 1024 * 1024
	if err := os.Truncate(path, apparentSize); err != nil {
		t.Fatal(err)
	}
	assertUsage(t, root, root, path)
}

func TestMeasureUnreadableSubdirectory(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "unreadable")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(sub, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(sub, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadDir(sub); err == nil {
		t.Skip("current user can read a directory with mode 000")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	got := New(time.Second, "/").Measure(t.Context(), root)
	if !errors.Is(got.DirectoryErr, os.ErrPermission) || got.Directory != (Result{}) {
		t.Errorf("Measure() = %+v, want zero directory result and a permission error", got)
	}
	if got.FilesystemErr != nil || got.Filesystem.ID == "" || got.Filesystem.ObservedAt.IsZero() {
		t.Errorf("Measure() = %+v, want a successful filesystem observation despite the walk error", got)
	}
}

func TestMeasureInvalidPaths(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	writeFile(t, file, 1)
	symlink := filepath.Join(root, "symlink")
	if err := os.Symlink(root, symlink); err != nil {
		t.Fatal(err)
	}
	loop := filepath.Join(root, "loop")
	if err := os.Symlink("loop", loop); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		path string
		err  error
		text string
	}{
		{"nonexistent", filepath.Join(root, "missing"), os.ErrNotExist, "stat root"},
		{"empty path", "", os.ErrNotExist, "stat root"},
		{"regular file", file, nil, "is not a directory"},
		{"directory symlink", symlink, nil, "is not a directory"},
		{"untraversable path", filepath.Join(file, "child"), syscall.ENOTDIR, "stat root"},
		{"symlink loop during path resolution", filepath.Join(loop, "child"), syscall.ELOOP, "stat root"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := New(time.Second, "/").Measure(t.Context(), tt.path)
			err := result.DirectoryErr
			if err == nil || !strings.Contains(err.Error(), tt.text) || (tt.err != nil && !errors.Is(err, tt.err)) {
				t.Errorf("Measure(%q) error = %v, want %q (%v)", tt.path, err, tt.text, tt.err)
			}
			if result.Directory != (Result{}) || result.Filesystem != (Filesystem{}) || result.FilesystemErr == nil {
				t.Errorf("Measure(%q) returned partial metrics: %+v", tt.path, result)
			}
		})
	}
}

func TestMeasureCancellationAndDeadline(t *testing.T) {
	root := t.TempDir()
	t.Run("parent cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if result := New(time.Second, "/").Measure(ctx, root); !errors.Is(result.DirectoryErr, context.Canceled) || !errors.Is(result.FilesystemErr, context.Canceled) || result.Directory != (Result{}) || result.Filesystem != (Filesystem{}) {
			t.Errorf("Measure() = %+v, want both results canceled", result)
		}
	})
	t.Run("measurement deadline", func(t *testing.T) {
		// Expire the walk's own deadline before any iteration, independent of walk speed.
		if result := New(0, "/").Measure(t.Context(), root); !errors.Is(result.DirectoryErr, context.DeadlineExceeded) || !errors.Is(result.FilesystemErr, context.DeadlineExceeded) || result.Directory != (Result{}) || result.Filesystem != (Filesystem{}) {
			t.Errorf("Measure() = %+v, want both results timed out", result)
		}
	})
}

func TestMeasureWithinMount(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "target/data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	walker := New(time.Second, root)
	result := walker.Measure(t.Context(), filepath.Join(root, "alias/data"))
	if result.DirectoryErr != nil || result.Directory.InodesUsed != 1 || result.Directory.UsedBytes != allocatedBytes(t, data) {
		t.Fatalf("Measure() = %+v, want the directory reached through a confined relative link", result)
	}

	result = walker.Measure(t.Context(), t.TempDir())
	if result.DirectoryErr == nil || !strings.Contains(result.DirectoryErr.Error(), "outside host root") ||
		result.Directory != (Result{}) || result.Filesystem != (Filesystem{}) || result.FilesystemErr == nil {
		t.Fatalf("Measure() = %+v, want both results unavailable and a host-root boundary error", result)
	}
}

func assertUsage(t *testing.T, root string, entries ...string) Result {
	t.Helper()
	var wantBytes int64
	for _, path := range entries {
		wantBytes += allocatedBytes(t, path)
	}
	measurement := New(5*time.Second, "/").Measure(t.Context(), root)
	if measurement.DirectoryErr != nil {
		t.Fatal(measurement.DirectoryErr)
	}
	got := measurement.Directory
	if got.UsedBytes != wantBytes || got.InodesUsed != int64(len(entries)) {
		t.Errorf("Measure(%q) = %d bytes, %d inodes; want %d allocated bytes, %d distinct inodes",
			root, got.UsedBytes, got.InodesUsed, wantBytes, len(entries))
	}
	return got
}

func allocatedBytes(t *testing.T, path string) int64 {
	t.Helper()
	var stat syscall.Stat_t
	if err := syscall.Lstat(path, &stat); err != nil {
		t.Fatal(err)
	}
	return stat.Blocks * 512 // POSIX st_blocks is reported in 512-byte units.
}

func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.WriteFile(path, bytes.Repeat([]byte{0x5a}, size), 0o600); err != nil {
		t.Fatal(err)
	}
}
