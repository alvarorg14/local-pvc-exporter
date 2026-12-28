package discovery

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

func TestDiscoverFilters(t *testing.T) {
	const nodeName = "worker"
	root := t.TempDir()
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: nodeName, Labels: map[string]string{corev1.LabelHostname: nodeName}}}
	objects := []runtime.Object{node}
	classes := make(map[string]string)
	for _, fixture := range []struct {
		name, namespace, original, class, source string
	}{
		{"app", "apps", "/mnt/storage-backup", "", ""},
		{"db", "database", "/mnt//storage/.", "static", "pv"},
		{"local", "database", "/mnt/storage/postgres", "claim-class", "claim"},
		{"monitor", "monitoring", "/mnt/storage/temporary/cache", "legacy-pv", "pv-annotation"},
		{"tools", "monitoring", "/mnt/tools", "legacy-claim", "claim-annotation"},
	} {
		pv, pvc := boundHostPath(fixture.name, fixture.original)
		pvc.Namespace, pv.Spec.ClaimRef.Namespace = fixture.namespace, fixture.namespace
		pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(nodeName))
		pv.Spec.StorageClassName, pvc.Spec.StorageClassName = "", nil
		annotation := map[string]string{"volume.beta.kubernetes.io/storage-class": fixture.class}
		switch fixture.source {
		case "pv":
			pv.Spec.StorageClassName = fixture.class
		case "claim":
			pvc.Spec.StorageClassName = &fixture.class
			pv.Spec.HostPath = nil
			pv.Spec.Local = &corev1.LocalVolumeSource{Path: fixture.original}
		case "pv-annotation":
			pv.Annotations = annotation
		case "claim-annotation":
			pvc.Annotations = annotation
		}
		if err := os.MkdirAll(filepath.Join(root, strings.TrimPrefix(filepath.Clean(fixture.original), "/mnt/")), 0o755); err != nil {
			t.Fatal(err)
		}
		objects = append(objects, pv, pvc)
		classes[pv.Name] = fixture.class
	}
	for _, fixture := range []struct {
		name string
		edit func(*corev1.PersistentVolume, *corev1.PersistentVolumeClaim)
	}{
		{"wrong-binding", func(_ *corev1.PersistentVolume, pvc *corev1.PersistentVolumeClaim) { pvc.UID = "wrong" }},
		{"block", func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
			block := corev1.PersistentVolumeBlock
			pv.Spec.VolumeMode = &block
		}},
		{"outside-mount", func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
			pv.Spec.HostPath.Path = "/elsewhere"
		}},
		{"wrong-node", func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
			pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector("other"))
		}},
	} {
		pv, pvc := boundHostPath(fixture.name, "/mnt/storage")
		pvc.Namespace, pv.Spec.ClaimRef.Namespace = "database", "database"
		pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(nodeName))
		fixture.edit(pv, pvc)
		objects = append(objects, pv, pvc)
	}

	for _, tt := range []struct {
		name     string
		filters  Filters
		strict   bool
		want     []string
		wantGets int
	}{
		{name: "default", want: []string{"app-pv", "db-pv", "local-pv", "monitor-pv", "tools-pv"}, wantGets: 1},
		{name: "namespace include", filters: Filters{IncludeNamespaces: Selectors{"database": {}}}, want: []string{"db-pv", "local-pv"}, wantGets: 1},
		{name: "namespace list", filters: Filters{IncludeNamespaces: Selectors{"database": {}, "monitoring": {}}}, want: []string{"db-pv", "local-pv", "monitor-pv", "tools-pv"}, wantGets: 1},
		{name: "namespace exclude", filters: Filters{ExcludeNamespaces: Selectors{"apps": {}, "monitoring": {}}}, want: []string{"db-pv", "local-pv"}, wantGets: 1},
		{name: "namespaces combined", filters: Filters{IncludeNamespaces: Selectors{"database": {}, "monitoring": {}}, ExcludeNamespaces: Selectors{"database": {}}}, want: []string{"monitor-pv", "tools-pv"}, wantGets: 1},
		{name: "valid namespace without claims", filters: Filters{IncludeNamespaces: Selectors{"missing": {}}}},
		{name: "class include", filters: Filters{IncludeStorageClasses: Selectors{"claim-class": {}, "legacy-pv": {}}}, want: []string{"local-pv", "monitor-pv"}, wantGets: 1},
		{name: "class exclude", filters: Filters{ExcludeStorageClasses: Selectors{"static": {}, "legacy-pv": {}}}, want: []string{"app-pv", "local-pv", "tools-pv"}, wantGets: 1},
		{name: "class combined", filters: Filters{IncludeStorageClasses: Selectors{"static": {}, "claim-class": {}}, ExcludeStorageClasses: Selectors{"static": {}}}, want: []string{"local-pv"}, wantGets: 1},
		{name: "include classless", filters: Filters{IncludeStorageClasses: Selectors{Classless: {}}}, want: []string{"app-pv"}, wantGets: 1},
		{name: "exclude classless", filters: Filters{ExcludeStorageClasses: Selectors{Classless: {}}}, want: []string{"db-pv", "local-pv", "monitor-pv", "tools-pv"}, wantGets: 1},
		{name: "local only", filters: Filters{VolumeTypes: Selectors{"local": {}}}, want: []string{"local-pv"}, wantGets: 1},
		{name: "hostpath only", filters: Filters{VolumeTypes: Selectors{"hostpath": {}}}, want: []string{"app-pv", "db-pv", "monitor-pv", "tools-pv"}, wantGets: 1},
		{name: "both types", filters: Filters{VolumeTypes: Selectors{"hostpath": {}, "local": {}}}, want: []string{"app-pv", "db-pv", "local-pv", "monitor-pv", "tools-pv"}, wantGets: 1},
		{name: "path components", filters: Filters{IncludePaths: Selectors{"/mnt/storage": {}}}, want: []string{"db-pv", "local-pv", "monitor-pv"}, wantGets: 1},
		{name: "path lists", filters: Filters{
			IncludePaths: Selectors{"/mnt/storage": {}, "/mnt/tools": {}},
			ExcludePaths: Selectors{"/mnt/storage/temporary": {}, "/mnt/tools": {}},
		}, want: []string{"db-pv", "local-pv"}, wantGets: 1},
		{name: "path root", filters: Filters{IncludePaths: Selectors{"/": {}}, ExcludePaths: Selectors{"/mnt/storage": {}}}, want: []string{"app-pv", "tools-pv"}, wantGets: 1},
		{name: "exclude root", filters: Filters{ExcludePaths: Selectors{"/": {}}}},
		{name: "container path does not match", filters: Filters{IncludePaths: Selectors{filepath.Join(root, "storage"): {}}}},
		{name: "all categories in strict mode", strict: true, filters: Filters{
			IncludeNamespaces: Selectors{"database": {}, "monitoring": {}}, ExcludeNamespaces: Selectors{"monitoring": {}},
			IncludeStorageClasses: Selectors{"static": {}, "claim-class": {}},
			VolumeTypes:           Selectors{"hostpath": {}}, IncludePaths: Selectors{"/mnt/storage": {}},
		}, want: []string{"db-pv"}, wantGets: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(objects...)
			if tt.strict {
				pv, pvc := boundHostPath("unplaced", "/mnt/storage")
				pvc.Namespace, pv.Spec.ClaimRef.Namespace = "database", "database"
				if _, err := client.CoreV1().PersistentVolumes().Create(t.Context(), pv, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				if _, err := client.CoreV1().PersistentVolumeClaims(pvc.Namespace).Create(t.Context(), pvc, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				client.ClearActions()
			}
			volumes, err := New(kube.NewWithClientset(client), nodeName, root, "/mnt", tt.strict, tt.filters).Discover(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, volume := range volumes {
				names = append(names, volume.PVName)
				if want := classes[volume.PVName]; volume.StorageClass != want {
					t.Errorf("%s storageclass = %q, want %q", volume.PVName, volume.StorageClass, want)
				}
			}
			slices.Sort(names)
			if !reflect.DeepEqual(names, tt.want) {
				t.Errorf("discovered %v, want %v", names, tt.want)
			}
			gets := 0
			for _, action := range client.Actions() {
				switch {
				case action.Matches("get", "nodes"):
					gets++
				case action.Matches("list", "persistentvolumes"), action.Matches("list", "persistentvolumeclaims"):
				default:
					t.Errorf("unexpected %s %s call", action.GetVerb(), action.GetResource().Resource)
				}
			}
			if gets != tt.wantGets {
				t.Errorf("got %d Node lookups, want %d", gets, tt.wantGets)
			}
		})
	}
}

func TestClasslessSelectorDoesNotMatchLiteralLegacyClass(t *testing.T) {
	exclude := Filters{ExcludeStorageClasses: Selectors{Classless: {}}}
	include := Filters{IncludeStorageClasses: Selectors{Classless: {}}}
	if !exclude.allowsStorageClass(Classless) || include.allowsStorageClass(Classless) {
		t.Errorf("the classless selector matched a nonempty class")
	}
}
