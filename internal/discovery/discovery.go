package discovery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

// VolumeType identifies the PV volume source type.
type VolumeType string

const (
	VolumeTypeHostPath VolumeType = "hostpath"
	VolumeTypeLocal    VolumeType = "local"
)

// Volume represents a discovered PVC-backed volume on this node.
type Volume struct {
	PVCName       string
	PVCUID        types.UID
	Namespace     string
	PVName        string
	PVUID         types.UID
	StorageClass  string
	NodeName      string
	VolumeType    VolumeType
	HostPath      string
	CapacityBytes int64
}

// Discoverer finds hostPath and local PVs bound to PVCs on the current node.
type Discoverer struct {
	client                      *kube.Client
	nodeName                    string
	hostRoot                    string
	hostRootMountPath           string
	requireHostPathNodeAffinity bool
	filters                     Filters
}

// New creates a new Discoverer.
func New(client *kube.Client, nodeName, hostRoot, hostRootMountPath string, requireHostPathNodeAffinity bool, filters Filters) *Discoverer {
	return &Discoverer{
		client:                      client,
		nodeName:                    nodeName,
		hostRoot:                    hostRoot,
		hostRootMountPath:           hostRootMountPath,
		requireHostPathNodeAffinity: requireHostPathNodeAffinity,
		filters:                     filters,
	}
}

// Discover returns volumes that should be measured on this node.
func (d *Discoverer) Discover(ctx context.Context) ([]Volume, error) {
	pvList, err := d.client.ListPersistentVolumes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list persistent volumes: %w", err)
	}

	pvcList, err := d.client.ListPersistentVolumeClaims(ctx)
	if err != nil {
		return nil, fmt.Errorf("list persistent volume claims: %w", err)
	}

	claims := make(map[types.NamespacedName]*corev1.PersistentVolumeClaim, len(pvcList.Items))
	for i := range pvcList.Items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pvc := &pvcList.Items[i]
		claims[types.NamespacedName{Namespace: pvc.Namespace, Name: pvc.Name}] = pvc
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(d.hostRoot)
	if err != nil {
		return nil, fmt.Errorf("open host root %q: %w", d.hostRoot, err)
	}
	defer func() { _ = root.Close() }()

	var node *corev1.Node
	var volumes []Volume
	for i := range pvList.Items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pv := &pvList.Items[i]
		log := slog.With("pv", pv.Name, "node", d.nodeName)
		volumeType, path := volumeSource(pv)
		if volumeType == "" {
			log.DebugContext(ctx, "skipping PV with unsupported source")
			continue
		}
		log = log.With("volume_type", volumeType)

		if pv.Spec.HostPath != nil && !directoryHostPath(pv.Spec.HostPath.Type) {
			log.DebugContext(ctx, "skipping PV with unsupported hostPath type", "hostpath_type", *pv.Spec.HostPath.Type)
			continue
		}
		if pv.Status.Phase != corev1.VolumeBound {
			log.DebugContext(ctx, "skipping PV that is not Bound", "phase", pv.Status.Phase)
			continue
		}
		ref := pv.Spec.ClaimRef
		if ref == nil || ref.Name == "" || ref.Namespace == "" || ref.UID == "" {
			log.WarnContext(ctx, "skipping PV with incomplete claim reference", "claim_ref", ref)
			continue
		}
		log = log.With("pvc", ref.Name, "namespace", ref.Namespace)
		pvc := claims[types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}]
		if reason := bindingFailure(pv, pvc); reason != "" {
			log.WarnContext(ctx, "skipping PV with inconsistent PVC binding", "reason", reason)
			continue
		}
		if !filesystemVolume(pv.Spec.VolumeMode) || !filesystemVolume(pvc.Spec.VolumeMode) {
			log.DebugContext(ctx, "skipping PV with unsupported volume mode", "pv_mode", pv.Spec.VolumeMode, "pvc_mode", pvc.Spec.VolumeMode)
			continue
		}
		storageClass := resolveStorageClass(pv, pvc)
		switch {
		case !d.filters.allowsNamespace(pvc.Namespace):
			log.DebugContext(ctx, "skipping PV due to namespace filters")
			continue
		case !d.filters.allowsStorageClass(storageClass):
			log.DebugContext(ctx, "skipping PV due to StorageClass filters", "storageclass", storageClass)
			continue
		case !d.filters.VolumeTypes.allows(string(volumeType)):
			log.DebugContext(ctx, "skipping PV due to volume type filter")
			continue
		}
		relative, err := relativeVolumePath(d.hostRootMountPath, path)
		if err != nil {
			log.WarnContext(ctx, "skipping PV with invalid path", "path", path, "error", err)
			continue
		}

		if !d.filters.allowsPath(filepath.Clean(path)) {
			log.DebugContext(ctx, "skipping PV due to path filters", "path", path)
			continue
		}

		affinity := pv.Spec.NodeAffinity
		if affinity == nil {
			switch {
			case volumeType == VolumeTypeLocal:
				log.WarnContext(ctx, "skipping local PV without required node affinity")
				continue
			case d.requireHostPathNodeAffinity:
				log.InfoContext(ctx, "strict discovery excludes hostPath PV without required node affinity")
				continue
			}
		} else {
			selector, err := parseNodeSelector(affinity.Required)
			if err != nil {
				log.WarnContext(ctx, "skipping PV with invalid node affinity", "error", err)
				continue
			}
			if len(selector) == 0 {
				log.DebugContext(ctx, "skipping PV with only empty node selector terms")
				continue
			}
			if node == nil {
				node, err = d.client.GetNode(ctx, d.nodeName)
				if err != nil {
					return nil, fmt.Errorf("get node %q for affinity of PV %q: %w", d.nodeName, pv.Name, err)
				}
			}
			if !selector.matches(node) {
				log.DebugContext(ctx, "skipping PV whose affinity does not match this node")
				continue
			}
		}

		resolved := filepath.Join(d.hostRoot, relative)
		if err := checkDirectory(root, relative); err != nil {
			reason := pathFailureReason(err)
			// A matched affinity establishes eligibility even if storage is unavailable.
			if affinity == nil || !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrPermission) {
				level := slog.LevelWarn
				if affinity == nil && errors.Is(err, os.ErrNotExist) {
					level = slog.LevelDebug
				}
				log.Log(ctx, level, "skipping PV with unusable directory", "path", resolved, "reason", reason, "error", err)
				continue
			}
			log.DebugContext(ctx, "PV directory unavailable on matching node", "path", resolved, "reason", reason, "error", err)
		}

		capacity := pv.Spec.Capacity[corev1.ResourceStorage]
		volumes = append(volumes, Volume{
			PVCName:       pvc.Name,
			PVCUID:        pvc.UID,
			Namespace:     pvc.Namespace,
			PVName:        pv.Name,
			PVUID:         pv.UID,
			StorageClass:  storageClass,
			NodeName:      d.nodeName,
			VolumeType:    volumeType,
			HostPath:      resolved,
			CapacityBytes: capacity.Value(),
		})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return volumes, nil
}

func volumeSource(pv *corev1.PersistentVolume) (VolumeType, string) {
	source := pv.Spec.PersistentVolumeSource
	switch {
	case source.HostPath != nil && source == (corev1.PersistentVolumeSource{HostPath: source.HostPath}):
		return VolumeTypeHostPath, source.HostPath.Path
	case source.Local != nil && source == (corev1.PersistentVolumeSource{Local: source.Local}):
		return VolumeTypeLocal, source.Local.Path
	default:
		return "", ""
	}
}

func directoryHostPath(pathType *corev1.HostPathType) bool {
	return pathType == nil || *pathType == corev1.HostPathUnset ||
		*pathType == corev1.HostPathDirectory || *pathType == corev1.HostPathDirectoryOrCreate
}

func filesystemVolume(mode *corev1.PersistentVolumeMode) bool {
	return mode == nil || *mode == corev1.PersistentVolumeFilesystem
}

func bindingFailure(pv *corev1.PersistentVolume, pvc *corev1.PersistentVolumeClaim) string {
	switch {
	case pvc == nil:
		return "referenced PVC is missing"
	case pvc.UID != pv.Spec.ClaimRef.UID:
		return "PVC UID differs from claim reference"
	case pvc.Spec.VolumeName != pv.Name:
		return "PVC references a different PV or no PV"
	case pvc.Status.Phase != corev1.ClaimBound:
		return "PVC is not Bound"
	default:
		return ""
	}
}

func resolveStorageClass(pv *corev1.PersistentVolume, pvc *corev1.PersistentVolumeClaim) string {
	if pv.Spec.StorageClassName != "" {
		return pv.Spec.StorageClassName
	}
	if pvc.Spec.StorageClassName != nil && *pvc.Spec.StorageClassName != "" {
		return *pvc.Spec.StorageClassName
	}
	if ann, ok := pv.Annotations["volume.beta.kubernetes.io/storage-class"]; ok && ann != "" {
		return ann
	}
	if ann, ok := pvc.Annotations["volume.beta.kubernetes.io/storage-class"]; ok && ann != "" {
		return ann
	}
	return ""
}
