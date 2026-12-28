package discovery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/alvarorg14/local-pvc-exporter/internal/hostmount"
)

var errOutsideMount = errors.New("path outside configured host mount")

func relativeVolumePath(mountPath, volumePath string) (string, error) {
	mountPath, err := hostmount.CleanAbsolute(mountPath)
	if err != nil {
		return "", err
	}
	volumePath, err = hostmount.CleanAbsolute(volumePath)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(mountPath, volumePath)
	if err != nil {
		return "", err
	}
	if !filepath.IsLocal(relative) {
		return "", fmt.Errorf("%w: %q is outside %q", errOutsideMount, volumePath, mountPath)
	}
	return relative, nil
}

func checkDirectory(root *os.Root, path string) error {
	dir, err := hostmount.OpenDirectory(root, path)
	if err != nil {
		return err
	}
	return dir.Close()
}

func pathFailureReason(err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "directory missing"
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.Is(err, syscall.ENOTDIR):
		return "path contains a non-directory or ends in a symlink"
	default:
		return "filesystem error"
	}
}
