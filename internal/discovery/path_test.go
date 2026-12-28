package discovery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/alvarorg14/local-pvc-exporter/internal/diskusage"
	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

func TestRelativeVolumePath(t *testing.T) {
	for _, tt := range []struct {
		name, mount, volume, want string
		outside                   bool
	}{
		{name: "default mount", mount: "/", volume: "/var/data/pvc-1", want: "var/data/pvc-1"},
		{name: "restricted mount", mount: "/var/data", volume: "/var/data/pvc-1", want: "pvc-1"},
		{name: "trailing separators and nested directories", mount: "/var/data//", volume: "/var/data/pvc-1/nested/", want: "pvc-1/nested"},
		{name: "volume equals mount", mount: "/var/data", volume: "/var/data", want: "."},
		{name: "similar prefix", mount: "/var/data", volume: "/var/database/pvc-1", outside: true},
		{name: "different path", mount: "/var/data", volume: "/mnt/other/pvc-1", outside: true},
		{name: "relative volume", mount: "/var/data", volume: "pvc-1"},
		{name: "relative mount", mount: "var/data", volume: "/var/data/pvc-1"},
		{name: "empty", mount: "/"},
		{name: "invalid byte", mount: "/", volume: "/pvc\x00"},
		{name: "parent traversal leaves mount", mount: "/var/data", volume: "/var/data/../other"},
		{name: "parent traversal still inside mount", mount: "/var/data", volume: "/var/data/link/../pvc-1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := relativeVolumePath(tt.mount, tt.volume)
			if got != tt.want || (err != nil) != (tt.want == "") || errors.Is(err, errOutsideMount) != tt.outside {
				t.Errorf("relativeVolumePath() = %q, %v, want %q (outside = %v)", got, err, tt.want, tt.outside)
			}
		})
	}
}

func TestDirectoryValidation(t *testing.T) {
	dir := t.TempDir()
	makeDirectory(t, filepath.Join(dir, "nested/data"))
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"inside": "nested", "outside": t.TempDir(), "escape": "../outside", "loop": "loop",
	} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, tt := range []struct{ path, reason string }{
		{".", ""},
		{"nested/data", ""},
		{"missing", "directory missing"},
		{"file", "path contains a non-directory or ends in a symlink"},
		{"file/data", "path contains a non-directory or ends in a symlink"},
		{"inside", "path contains a non-directory or ends in a symlink"},
		{"inside/data", ""},
		{"outside/data", "filesystem error"},
		{"escape/data", "filesystem error"},
		{"loop/data", "filesystem error"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			err := checkDirectory(root, tt.path)
			if tt.reason == "" && err != nil || tt.reason != "" && (err == nil || pathFailureReason(err) != tt.reason) {
				t.Errorf("checkDirectory(%q) = %v, want %q", tt.path, err, tt.reason)
			}
		})
	}
}

func TestDiscoverDirectoryPermissions(t *testing.T) {
	rootPath := t.TempDir()
	dir := filepath.Join(rootPath, "denied")
	makeDirectory(t, dir)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("current user can read a directory with mode 000")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: map[string]string{corev1.LabelHostname: "worker"}}}
	legacyPV, legacyClaim := boundHostPath("legacy", "/var/data/denied")
	placedPV, placedClaim := boundHostPath("placed", "/var/data/denied")
	placedPV.Spec.NodeAffinity = nodeAffinity(hostnameSelector(node.Name))
	localPV, localClaim := boundHostPath("local", "/var/data/denied")
	localPV.Spec.HostPath = nil
	localPV.Spec.Local = &corev1.LocalVolumeSource{Path: "/var/data/denied"}
	localPV.Spec.NodeAffinity = placedPV.Spec.NodeAffinity
	client := fake.NewSimpleClientset(node, legacyPV, legacyClaim, placedPV, placedClaim, localPV, localClaim)
	volumes, err := New(kube.NewWithClientset(client), node.Name, rootPath, "/var/data", false, Filters{}).Discover(t.Context())
	if err != nil || len(volumes) != 2 || volumes[0].PVName == legacyPV.Name || volumes[1].PVName == legacyPV.Name {
		t.Fatalf("Discover() = %+v, %v, want only affinity-matched volumes", volumes, err)
	}
	walker := diskusage.New(time.Second, rootPath)
	for _, vol := range volumes {
		got := walker.Measure(t.Context(), vol.HostPath)
		if !errors.Is(got.DirectoryErr, os.ErrPermission) || pathFailureReason(got.DirectoryErr) != "permission denied" ||
			got.Directory != (diskusage.Result{}) || got.Filesystem != (diskusage.Filesystem{}) || got.FilesystemErr == nil {
			t.Fatalf("Measure() = %+v, want no metrics and a permission error", got)
		}
	}
}

func TestDiscoverRejectsNonDirectoryPaths(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(rootPath, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(rootPath, "escape")); err != nil {
		t.Fatal(err)
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: map[string]string{corev1.LabelHostname: "worker"}}}
	for _, path := range []string{"/var/data/file", "/var/data/escape", "/var/data/escape/subdir", "/var/database"} {
		t.Run(path, func(t *testing.T) {
			pv, claim := boundHostPath("placed", path)
			pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(node.Name))
			client := fake.NewSimpleClientset(node, pv, claim)
			volumes, err := New(kube.NewWithClientset(client), node.Name, rootPath, "/var/data", false, Filters{IncludePaths: Selectors{"/": {}}}).Discover(t.Context())
			if err != nil || len(volumes) != 0 {
				t.Fatalf("Discover() = %+v, %v, want no volumes", volumes, err)
			}
		})
	}
}

func TestMeasurementRejectsDirectoryReplacedAfterDiscovery(t *testing.T) {
	for _, target := range []string{"parent", "parent/data"} {
		t.Run(target, func(t *testing.T) {
			root := t.TempDir()
			makeDirectory(t, filepath.Join(root, "parent/data"))
			pv, claim := boundHostPath("legacy", "/var/data/parent/data")
			client := fake.NewSimpleClientset(pv, claim)
			volumes, err := New(kube.NewWithClientset(client), "worker", root, "/var/data", false, Filters{}).Discover(t.Context())
			if err != nil || len(volumes) != 1 {
				t.Fatalf("Discover() = %+v, %v, want one volume", volumes, err)
			}
			outside := t.TempDir()
			makeDirectory(t, filepath.Join(outside, "data"))
			path := filepath.Join(root, target)
			if err := os.Rename(path, path+"-old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
			result := diskusage.New(time.Second, root).Measure(t.Context(), volumes[0].HostPath)
			if result.DirectoryErr == nil || result.Directory != (diskusage.Result{}) ||
				result.Filesystem != (diskusage.Filesystem{}) || result.FilesystemErr == nil {
				t.Fatalf("Measure() = %+v, want symlink replacement rejected", result)
			}
		})
	}
}

func makeDirectory(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}
