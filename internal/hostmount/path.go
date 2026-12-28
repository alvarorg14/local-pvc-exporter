package hostmount

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

// CleanAbsolute validates and normalizes a path without hiding parent traversal.
func CleanAbsolute(path string) (string, error) {
	if strings.ContainsRune(path, 0) {
		return "", fmt.Errorf("NUL character in path %q", path)
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("expected an absolute path, got %q", path)
	}
	for component := range strings.SplitSeq(path, string(filepath.Separator)) {
		if component == ".." {
			return "", fmt.Errorf("parent traversal in path %q", path)
		}
	}
	return filepath.Clean(path), nil
}

// OpenDirectory opens a directory under root. Intermediate symlinks are
// resolved by os.Root, and the final component must be a real directory.
func OpenDirectory(root *os.Root, path string) (*os.File, error) {
	if !filepath.IsLocal(path) {
		return nil, &os.PathError{Op: "open directory", Path: path, Err: os.ErrInvalid}
	}
	parent, err := root.OpenFile(filepath.Dir(path), unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	return OpenChildDirectory(parent, filepath.Base(path))
}

// OpenChildDirectory opens one directory entry by name without following links.
func OpenChildDirectory(parent *os.File, name string) (*os.File, error) {
	if name == ".." || name != filepath.Base(name) || filepath.IsAbs(name) {
		return nil, &os.PathError{Op: "open directory entry", Path: name, Err: os.ErrInvalid}
	}
	path := filepath.Join(parent.Name(), name)
	for {
		fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		runtime.KeepAlive(parent)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, &os.PathError{Op: "open directory", Path: path, Err: err}
		}
		return os.NewFile(uintptr(fd), path), nil
	}
}
