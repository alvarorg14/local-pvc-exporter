package config

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
	"github.com/alvarorg14/local-pvc-exporter/internal/hostmount"
)

type filterSetting struct {
	name        string
	description string
	target      *discovery.Selectors
	normalize   func(string) (string, error)
	raw         *string
}

func registerFilters(flags *flag.FlagSet, filters *discovery.Filters) []filterSetting {
	settings := []filterSetting{
		{name: "include-namespaces", description: "PVC namespaces to include", target: &filters.IncludeNamespaces, normalize: namespace},
		{name: "exclude-namespaces", description: "PVC namespaces to exclude", target: &filters.ExcludeNamespaces, normalize: namespace},
		{name: "include-storage-classes", description: "StorageClasses to include (@none selects classless volumes)", target: &filters.IncludeStorageClasses, normalize: storageClass},
		{name: "exclude-storage-classes", description: "StorageClasses to exclude (@none selects classless volumes)", target: &filters.ExcludeStorageClasses, normalize: storageClass},
		{name: "volume-types", description: "Volume types to include (hostpath, local)", target: &filters.VolumeTypes, normalize: volumeType},
		{name: "include-paths", description: "Node-side directories to include", target: &filters.IncludePaths, normalize: hostmount.CleanAbsolute},
		{name: "exclude-paths", description: "Node-side directories to exclude", target: &filters.ExcludePaths, normalize: hostmount.CleanAbsolute},
	}
	for i := range settings {
		setting := &settings[i]
		setting.raw = flags.String(setting.name, "", setting.description+" (comma-separated)")
	}
	return settings
}

func (f filterSetting) parse() error {
	if strings.TrimSpace(*f.raw) == "" {
		return nil
	}
	selectors := make(discovery.Selectors)
	for raw := range strings.SplitSeq(*f.raw, ",") {
		value := strings.TrimSpace(raw)
		if value == "" {
			return errors.New("list contains an empty element")
		}
		normalized, err := f.normalize(value)
		if err != nil {
			return err
		}
		selectors[normalized] = struct{}{}
	}
	*f.target = selectors
	return nil
}

func namespace(value string) (string, error) {
	if problems := validation.IsDNS1123Label(value); len(problems) != 0 {
		return "", fmt.Errorf("invalid namespace %q: %s", value, strings.Join(problems, ", "))
	}
	return value, nil
}

func storageClass(value string) (string, error) {
	if value != discovery.Classless {
		if problems := validation.IsDNS1123Subdomain(value); len(problems) != 0 {
			return "", fmt.Errorf("invalid StorageClass %q: %s", value, strings.Join(problems, ", "))
		}
	}
	return value, nil
}

func volumeType(value string) (string, error) {
	switch discovery.VolumeType(value) {
	case discovery.VolumeTypeHostPath, discovery.VolumeTypeLocal:
		return value, nil
	default:
		return "", fmt.Errorf("unsupported volume type %q (expected hostpath or local)", value)
	}
}
