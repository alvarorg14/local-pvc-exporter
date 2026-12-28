package discovery

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"

	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

func TestDiscover(t *testing.T) {
	const (
		node     = "worker-1"
		hostname = "worker-physical"
		path     = "/var/lib/volumes/data"
	)
	hostRoot := t.TempDir()
	resolved := filepath.Join(hostRoot, "var/lib/volumes/data")
	if err := os.MkdirAll(resolved, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name      string
		change    func(*corev1.PersistentVolume, *corev1.PersistentVolumeClaim)
		wantType  VolumeType
		wantClass string
		strict    bool
		wantPath  string
	}{
		{name: "bound hostPath", wantType: VolumeTypeHostPath, wantClass: "static"},
		{name: "strict discovery excludes unplaced hostPath", strict: true},
		{
			name: "hostPath assigned here in strict mode",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(hostname))
			},
			strict: true, wantType: VolumeTypeHostPath, wantClass: "static",
		},
		{
			name: "hostPath assigned elsewhere despite path existing here",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(node))
			},
		},
		{
			name: "hostPath with invalid selector cannot fall back",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector())
			},
		},
		{
			name: "hostPath with malformed affinity cannot fall back",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.NodeAffinity = &corev1.VolumeNodeAffinity{}
			},
		},
		{
			name: "hostPath with matching affinity and missing directory",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath.Path = "/not-created"
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(hostname))
			},
			wantType: VolumeTypeHostPath, wantClass: "static", wantPath: "not-created",
		},
		{
			name: "bound local using claim class",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.Local = &corev1.LocalVolumeSource{Path: path}
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(hostname))
				pv.Spec.StorageClassName = ""
			},
			wantType: VolumeTypeLocal, wantClass: "claim-class",
		},
		{
			name: "unbound PV",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Status.Phase = corev1.VolumeAvailable
			},
		},
		{
			name: "unsupported source",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.NFS = &corev1.NFSVolumeSource{Server: "storage.example", Path: "/data"}
			},
		},
		{
			name: "local volume assigned elsewhere despite path existing here",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.Local = &corev1.LocalVolumeSource{Path: path}
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector("worker-2"))
			},
		},
		{
			name: "hostPath missing on this node",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath.Path = "/not-created"
			},
		},
		{
			name: "local directory missing",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.Local = &corev1.LocalVolumeSource{Path: "/not-created"}
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(hostname))
			},
			wantType: VolumeTypeLocal, wantClass: "static", wantPath: "not-created",
		},
		{
			name: "local volume missing required affinity",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.Local = &corev1.LocalVolumeSource{Path: path}
			},
		},
		{
			name: "local volume with invalid required affinity",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.Local = &corev1.LocalVolumeSource{Path: path}
				pv.Spec.NodeAffinity = nodeAffinity()
			},
		},
		{
			name: "local raw block volume",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.Local = &corev1.LocalVolumeSource{Path: path}
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(hostname))
				mode := corev1.PersistentVolumeBlock
				pv.Spec.VolumeMode = &mode
			},
		},
		{
			name: "hostPath declared as a file even though path is a directory",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				kind := corev1.HostPathFile
				pv.Spec.HostPath.Type = &kind
			},
		},
		{
			name: "CSI source",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.CSI = &corev1.CSIPersistentVolumeSource{Driver: "example.com"}
			},
		},
		{
			name: "mixed hostPath and CSI sources",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.CSI = &corev1.CSIPersistentVolumeSource{Driver: "example.com"}
			},
		},
		{
			name: "unbound PVC",
			change: func(_ *corev1.PersistentVolume, pvc *corev1.PersistentVolumeClaim) {
				pvc.Status.Phase = corev1.ClaimPending
			},
		},
		{
			name: "missing claim reference",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.ClaimRef = nil
			},
		},
		{
			name: "incorrect namespace",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.ClaimRef.Namespace = "other-workloads"
			},
		},
		{
			name: "incorrect name",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.ClaimRef.Name = "other-claim"
			},
		},
		{
			name: "missing claim reference UID",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.ClaimRef.UID = ""
			},
		},
		{
			name: "stale claim reference after PVC recreation",
			change: func(_ *corev1.PersistentVolume, pvc *corev1.PersistentVolumeClaim) {
				pvc.UID = "recreated-uid"
			},
		},
		{
			name: "empty hostPath",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath.Path = ""
			},
		},
		{
			name: "empty local path",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.Local = &corev1.LocalVolumeSource{}
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(hostname))
			},
		},
		{
			name: "claim references a different PV",
			change: func(_ *corev1.PersistentVolume, pvc *corev1.PersistentVolumeClaim) {
				pvc.Spec.VolumeName = "other-pv"
			},
		},
		{
			name: "unassigned claim",
			change: func(_ *corev1.PersistentVolume, pvc *corev1.PersistentVolumeClaim) {
				pvc.Spec.VolumeName = ""
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pv, pvc := boundHostPath("test", path)
			// A claim with the same name elsewhere must not replace the claim for this PV.
			unrelated := pvc.DeepCopy()
			unrelated.Namespace = "other-workloads"
			unrelated.UID = "unrelated-uid"
			if tt.change != nil {
				tt.change(pv, pvc)
			}
			currentNode := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: node, Labels: map[string]string{
				corev1.LabelHostname: hostname,
			}}}
			client := fake.NewSimpleClientset(pv, pvc, unrelated, currentNode)
			got, err := New(kube.NewWithClientset(client), node, hostRoot, "/", tt.strict, Filters{}).Discover(t.Context())
			for _, action := range client.Actions() {
				if action.Matches("list", "storageclasses") || action.GetResource().Resource == "pods" {
					t.Errorf("unexpected API request: %v", action)
				}
				if pv.Spec.NodeAffinity == nil && action.Matches("get", "nodes") {
					t.Errorf("queried Node for PV without affinity")
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantType == "" {
				if len(got) != 0 {
					t.Errorf("Discover() = %+v, want no volumes", got)
				}
				return
			}
			wantPath := resolved
			if tt.wantPath != "" {
				wantPath = filepath.Join(hostRoot, tt.wantPath)
			}
			want := []Volume{{
				PVCName: "test-claim", PVCUID: "test-uid", Namespace: "workloads", PVName: "test-pv", PVUID: "test-pv-uid",
				StorageClass: tt.wantClass, NodeName: node, VolumeType: tt.wantType,
				HostPath: wantPath, CapacityBytes: 12 * 1024 * 1024,
			}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Discover() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestDiscoverEmpty(t *testing.T) {
	client := kube.NewWithClientset(fake.NewSimpleClientset())
	volumes, err := New(client, "worker-1", t.TempDir(), "/", false, Filters{}).Discover(t.Context())
	if err != nil || len(volumes) != 0 {
		t.Errorf("Discover() = %+v, %v, want no volumes or error", volumes, err)
	}
}

func TestDiscoverMissingHostRoot(t *testing.T) {
	client := kube.NewWithClientset(fake.NewSimpleClientset())
	volumes, err := New(client, "worker-1", filepath.Join(t.TempDir(), "missing"), "/", false, Filters{}).Discover(t.Context())
	if volumes != nil || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "open host root") {
		t.Errorf("Discover() = %+v, %v, want host root discovery error", volumes, err)
	}
}

func TestDiscoverAPIErrors(t *testing.T) {
	apiError := errors.New("list failed")
	for _, tt := range []struct {
		resource string
		message  string
	}{
		{"persistentvolumes", "list persistent volumes"},
		{"persistentvolumeclaims", "list persistent volume claims"},
	} {
		t.Run(tt.resource, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			client.PrependReactor("list", tt.resource, func(kubetesting.Action) (bool, runtime.Object, error) {
				return true, nil, apiError
			})
			volumes, err := New(kube.NewWithClientset(client), "worker-1", t.TempDir(), "/", false, Filters{}).Discover(t.Context())
			if !errors.Is(err, apiError) || !strings.Contains(err.Error(), tt.message) || volumes != nil {
				t.Errorf("Discover() = %+v, %v, want nil volumes and wrapped %s error", volumes, err, tt.message)
			}
		})
	}
}

func TestResolveStorageClass(t *testing.T) {
	const annotation = "volume.beta.kubernetes.io/storage-class"
	for _, tt := range []struct {
		name, pvClass, claimClass, pvAnnotation, claimAnnotation, want string
	}{
		{"PV class wins", "pv", "claim", "pv-legacy", "claim-legacy", "pv"},
		{"claim class wins over annotations", "", "claim", "pv-legacy", "claim-legacy", "claim"},
		{"PV annotation wins", "", "", "pv-legacy", "claim-legacy", "pv-legacy"},
		{"claim annotation fallback", "", "", "", "claim-legacy", "claim-legacy"},
		{"no storage class", "", "", "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pv := &corev1.PersistentVolume{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{annotation: tt.pvAnnotation}},
				Spec:       corev1.PersistentVolumeSpec{StorageClassName: tt.pvClass},
			}
			claim := &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{annotation: tt.claimAnnotation}},
				Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &tt.claimClass},
			}
			if got := resolveStorageClass(pv, claim); got != tt.want {
				t.Errorf("resolveStorageClass() = %q, want %q", got, tt.want)
			}
		})
	}
}

func boundHostPath(name, path string) (*corev1.PersistentVolume, *corev1.PersistentVolumeClaim) {
	uid := types.UID(name + "-uid")
	class := "claim-class"
	pv := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-pv", UID: types.UID(name + "-pv-uid")},
		Spec: corev1.PersistentVolumeSpec{
			Capacity:               corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("12Mi")},
			PersistentVolumeSource: corev1.PersistentVolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: path}},
			StorageClassName:       "static",
			ClaimRef:               &corev1.ObjectReference{Namespace: "workloads", Name: name + "-claim", UID: uid},
		},
		Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: pv.Spec.ClaimRef.Name, Namespace: pv.Spec.ClaimRef.Namespace, UID: uid},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: pv.Name, StorageClassName: &class},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	return pv, pvc
}

func hostnameSelector(names ...string) corev1.NodeSelectorTerm {
	return corev1.NodeSelectorTerm{
		MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "kubernetes.io/hostname", Operator: corev1.NodeSelectorOpIn, Values: names}},
	}
}

func nodeAffinity(terms ...corev1.NodeSelectorTerm) *corev1.VolumeNodeAffinity {
	return &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{NodeSelectorTerms: terms}}
}

func TestDiscoverNodeAffinityAcrossNodes(t *testing.T) {
	storageTerm := corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{
		{Key: "storage.example.com/rack", Operator: corev1.NodeSelectorOpIn, Values: []string{"east"}},
		{Key: "storage.example.com/type", Operator: corev1.NodeSelectorOpIn, Values: []string{"ssd"}},
	}}
	hostPV, hostClaim := boundHostPath("host", "/var/data/vol")
	hostPV.Spec.NodeAffinity = nodeAffinity(storageTerm)
	localPV, localClaim := boundHostPath("local", "/var/data/vol")
	localPV.Spec.HostPath = nil
	localPV.Spec.Local = &corev1.LocalVolumeSource{Path: "/var/data/vol"}
	localPV.Spec.NodeAffinity = nodeAffinity(storageTerm)
	invalidPV, invalidClaim := boundHostPath("invalid", "/var/data/vol")
	invalidPV.Spec.NodeAffinity = nodeAffinity(hostnameSelector())

	for _, tt := range []struct {
		node, storage string
		want          int
	}{
		{"ssd-node", "ssd", 2},
		{"hdd-node", "hdd", 0},
	} {
		t.Run(tt.node, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "vol"), 0o755); err != nil {
				t.Fatal(err)
			}
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: tt.node, Labels: map[string]string{
				"storage.example.com/rack": "east",
				"storage.example.com/type": tt.storage,
			}}}
			client := fake.NewSimpleClientset(node, hostPV, hostClaim, localPV, localClaim, invalidPV, invalidClaim)
			discoverer := New(kube.NewWithClientset(client), tt.node, root, "/var/data", false, Filters{})
			volumes, err := discoverer.Discover(t.Context())
			if err != nil || len(volumes) != tt.want {
				t.Fatalf("Discover() = %+v, %v, want %d volumes", volumes, err, tt.want)
			}
			gets := 0
			for _, action := range client.Actions() {
				if action.Matches("get", "nodes") {
					gets++
				}
			}
			if gets != 1 {
				t.Errorf("queried Node %d times in one discovery cycle, want 1", gets)
			}
		})
	}
}

func TestDiscoverRequiredNodeAPIFailure(t *testing.T) {
	legacyPV, legacyClaim := boundHostPath("legacy", "/")
	hostPV, hostClaim := boundHostPath("placed", "/")
	hostPV.Spec.NodeAffinity = nodeAffinity(hostnameSelector("node"))
	client := fake.NewSimpleClientset(hostPV, hostClaim, legacyPV, legacyClaim)
	apiErr := errors.New("Node API unavailable")
	client.PrependReactor("get", "nodes", func(kubetesting.Action) (bool, runtime.Object, error) {
		return true, nil, apiErr
	})
	volumes, err := New(kube.NewWithClientset(client), "node", t.TempDir(), "/", false, Filters{}).Discover(t.Context())
	if volumes != nil || !errors.Is(err, apiErr) || !strings.Contains(err.Error(), `get node "node" for affinity of PV "placed-pv"`) {
		t.Errorf("Discover() = %+v, %v, want no results and a wrapped Node error", volumes, err)
	}
}

func TestDiscoverClaimDeletion(t *testing.T) {
	pv, pvc := boundHostPath("existing", "/")
	client := fake.NewSimpleClientset(pv, pvc)
	discoverer := New(kube.NewWithClientset(client), "node", t.TempDir(), "/", false, Filters{})
	volumes, err := discoverer.Discover(t.Context())
	if err != nil || len(volumes) != 1 {
		t.Fatalf("Discover before deletion = %+v, %v, want existing claim", volumes, err)
	}
	if err := client.CoreV1().PersistentVolumeClaims(pvc.Namespace).Delete(t.Context(), pvc.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	volumes, err = discoverer.Discover(t.Context())
	if err != nil || len(volumes) != 0 {
		t.Fatalf("Discover after deletion = %+v, %v, want no volumes", volumes, err)
	}
}
