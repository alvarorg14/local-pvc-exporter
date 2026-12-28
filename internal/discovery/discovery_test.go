package discovery

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"

	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

func TestDiscover(t *testing.T) {
	const (
		node = "worker-1"
		path = "/var/lib/volumes/data"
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
	}{
		{name: "bound hostPath", wantType: VolumeTypeHostPath, wantClass: "static"},
		{
			name: "bound local using claim class",
			change: func(pv *corev1.PersistentVolume, _ *corev1.PersistentVolumeClaim) {
				pv.Spec.HostPath = nil
				pv.Spec.Local = &corev1.LocalVolumeSource{Path: path}
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(node))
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
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(node))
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
				pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector(node))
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
			pv := &corev1.PersistentVolume{
				ObjectMeta: metav1.ObjectMeta{Name: "test-pv"},
				Spec: corev1.PersistentVolumeSpec{
					Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("12Mi")},
					PersistentVolumeSource: corev1.PersistentVolumeSource{
						HostPath: &corev1.HostPathVolumeSource{Path: path},
					},
					StorageClassName: "static",
					ClaimRef:         &corev1.ObjectReference{Namespace: "workloads", Name: "test-claim"},
				},
				Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
			}
			claimClass := "claim-class"
			pvc := &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Name: "test-claim", Namespace: "workloads"},
				Spec: corev1.PersistentVolumeClaimSpec{
					VolumeName: pv.Name, StorageClassName: &claimClass,
				},
				Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
			}
			// A claim with the same name elsewhere must not replace the claim for this PV.
			unrelated := pvc.DeepCopy()
			unrelated.Namespace = "other-workloads"
			unrelated.Spec.VolumeName = "unrelated-pv"
			if tt.change != nil {
				tt.change(pv, pvc)
			}
			sc := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "static"}}
			client := kube.NewWithClientset(fake.NewSimpleClientset(pv, pvc, unrelated, sc))
			got, err := New(client, node, hostRoot).Discover(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantType == "" {
				if len(got) != 0 {
					t.Errorf("Discover() = %+v, want no volumes", got)
				}
				return
			}
			want := []Volume{{
				PVCName: "test-claim", Namespace: "workloads", PVName: "test-pv",
				StorageClass: tt.wantClass, NodeName: node, VolumeType: tt.wantType,
				HostPath: resolved, CapacityBytes: 12 * 1024 * 1024,
			}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Discover() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestDiscoverEmpty(t *testing.T) {
	client := kube.NewWithClientset(fake.NewSimpleClientset())
	volumes, err := New(client, "worker-1", t.TempDir()).Discover(t.Context())
	if err != nil || len(volumes) != 0 {
		t.Errorf("Discover() = %+v, %v, want no volumes or error", volumes, err)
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
		{"storageclasses", "list storage classes"},
	} {
		t.Run(tt.resource, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			client.PrependReactor("list", tt.resource, func(kubetesting.Action) (bool, runtime.Object, error) {
				return true, nil, apiError
			})
			volumes, err := New(kube.NewWithClientset(client), "worker-1", t.TempDir()).Discover(t.Context())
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
			if got := resolveStorageClass(pv, claim, nil); got != tt.want {
				t.Errorf("resolveStorageClass() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNodeMatchesPV(t *testing.T) {
	const node = "worker-1"
	hostnameExists := corev1.NodeSelectorTerm{
		MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "kubernetes.io/hostname", Operator: corev1.NodeSelectorOpExists}},
	}
	nodeNameField := corev1.NodeSelectorTerm{
		MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{node}}},
	}
	otherLabel := corev1.NodeSelectorTerm{
		MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "custom-label", Operator: corev1.NodeSelectorOpIn, Values: []string{node}}},
	}
	for _, tt := range []struct {
		name     string
		affinity *corev1.VolumeNodeAffinity
		want     bool
	}{
		{"no affinity", nil, false},
		{"no required selector", &corev1.VolumeNodeAffinity{}, false},
		{"no terms", nodeAffinity(), false},
		{"hostname in list", nodeAffinity(hostnameSelector("other", node)), true},
		{"hostname outside list", nodeAffinity(hostnameSelector("other")), false},
		{"hostname exists", nodeAffinity(hostnameExists), true},
		{"metadata.name field", nodeAffinity(nodeNameField), true},
		{"matches a later term", nodeAffinity(hostnameSelector("other"), nodeNameField), true},
		{"unrelated label alone", nodeAffinity(otherLabel), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pv := &corev1.PersistentVolume{Spec: corev1.PersistentVolumeSpec{NodeAffinity: tt.affinity}}
			if got := nodeMatchesPV(pv, node); got != tt.want {
				t.Errorf("nodeMatchesPV() = %v, want %v", got, tt.want)
			}
		})
	}
}

func hostnameSelector(names ...string) corev1.NodeSelectorTerm {
	return corev1.NodeSelectorTerm{
		MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "kubernetes.io/hostname", Operator: corev1.NodeSelectorOpIn, Values: names}},
	}
}

func nodeAffinity(terms ...corev1.NodeSelectorTerm) *corev1.VolumeNodeAffinity {
	return &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{NodeSelectorTerms: terms}}
}
