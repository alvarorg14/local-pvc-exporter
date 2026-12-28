package discovery

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

func BenchmarkDiscover(b *testing.B) {
	level := slog.SetLogLoggerLevel(slog.LevelError + 1)
	b.Cleanup(func() { slog.SetLogLoggerLevel(level) })
	for _, size := range []int{100, 1_000, 10_000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			root := b.TempDir()
			if err := os.Mkdir(filepath.Join(root, "data"), 0o700); err != nil {
				b.Fatal(err)
			}
			pvs := &corev1.PersistentVolumeList{}
			pvcs := &corev1.PersistentVolumeClaimList{}
			for i := range size {
				pv, pvc := boundHostPath(fmt.Sprintf("volume-%d", i), "/data")
				pv.Spec.StorageClassName = "static"
				switch i % 10 {
				case 0, 1:
					pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector("other"))
				case 2:
					pv.Spec.PersistentVolumeSource = corev1.PersistentVolumeSource{
						CSI: &corev1.CSIPersistentVolumeSource{Driver: "example.test", VolumeHandle: pv.Name},
					}
				case 3:
					pvc.Namespace, pv.Spec.ClaimRef.Namespace = "excluded", "excluded"
				case 4:
					pv.Spec.StorageClassName = "excluded"
				case 5:
					pv.Spec.ClaimRef.UID = "wrong-uid"
				case 6:
					pv.Spec.PersistentVolumeSource = corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/data"}}
					pv.Spec.NodeAffinity = nodeAffinity(hostnameSelector("worker"))
				}
				pvs.Items = append(pvs.Items, *pv)
				pvcs.Items = append(pvcs.Items, *pvc)
			}
			fakeClient := fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: map[string]string{"kubernetes.io/hostname": "worker"}}})
			// Return prebuilt inventories to time discovery rather than object tracker copies.
			for resource, list := range map[string]runtime.Object{"persistentvolumes": pvs, "persistentvolumeclaims": pvcs} {
				fakeClient.PrependReactor("list", resource, func(ktesting.Action) (bool, runtime.Object, error) {
					return true, list, nil
				})
			}
			d := New(kube.NewWithClientset(fakeClient), "worker", root, "/", false, Filters{
				ExcludeNamespaces:     Selectors{"excluded": {}},
				IncludeStorageClasses: Selectors{"static": {}},
			})
			volumes, err := d.Discover(b.Context())
			if err != nil || len(volumes) != size*4/10 {
				b.Fatalf("discovered %d volumes, want %d: %v", len(volumes), size*4/10, err)
			}
			var operations []string
			for _, action := range fakeClient.Actions() {
				operations = append(operations, action.GetVerb()+"/"+action.GetResource().Resource)
			}
			want := []string{"list/persistentvolumes", "list/persistentvolumeclaims", "get/nodes"}
			if !slices.Equal(operations, want) {
				b.Fatalf("Kubernetes operations = %v, want %v", operations, want)
			}
			fakeClient.ClearActions()
			for b.Loop() {
				volumes, err := d.Discover(b.Context())
				if err != nil || len(volumes) != size*4/10 {
					b.Fatalf("discovered %d volumes: %v", len(volumes), err)
				}
				fakeClient.ClearActions()
			}
		})
	}
}
