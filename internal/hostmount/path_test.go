package hostmount

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenDirectoryIsAnchoredToMount(t *testing.T) {
	mount := filepath.Join(t.TempDir(), "host")
	if err := os.MkdirAll(filepath.Join(mount, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Mkdir(filepath.Join(outside, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(mount)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	dir, err := OpenDirectory(root, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()

	// Keep the original root open and replace its old pathname with a symlink.
	if err := os.Rename(mount, mount+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, mount); err != nil {
		t.Fatal(err)
	}

	for _, open := range []func() (*os.File, error){
		func() (*os.File, error) { return OpenDirectory(root, "data") },
		func() (*os.File, error) { return OpenChildDirectory(dir, "data") },
	} {
		child, err := open()
		if err != nil {
			t.Fatal(err)
		}
		got, statErr := child.Stat()
		if err := child.Close(); err != nil {
			t.Fatal(err)
		}
		want, err := os.Stat(filepath.Join(mount+"-old", "data"))
		if err != nil {
			t.Fatal(err)
		}
		if statErr != nil || !os.SameFile(got, want) {
			t.Fatalf("opened directory outside the anchored mount: %v, %v", got, statErr)
		}
	}
	for _, path := range []string{"..", "../outside", filepath.Join(outside, "data")} {
		if _, err := OpenDirectory(root, path); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("OpenDirectory(%q) = %v, want invalid path", path, err)
		}
		if _, err := OpenChildDirectory(dir, path); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("OpenChildDirectory(%q) = %v, want invalid entry", path, err)
		}
	}
}

func TestCleanAbsolute(t *testing.T) {
	const input = "/var/./data//"
	if got, err := CleanAbsolute(input); err != nil || got != "/var/data" {
		t.Errorf("CleanAbsolute(%q) = %q, %v, want /var/data", input, got, err)
	}
	for _, input := range []string{"", "relative", "/var/../data", "/data\x00"} {
		if _, err := CleanAbsolute(input); err == nil {
			t.Errorf("CleanAbsolute(%q) accepted invalid path", input)
		}
	}
}
