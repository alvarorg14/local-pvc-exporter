package discovery

import (
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
)

// Classless selects volumes whose resolved StorageClass is empty.
const Classless = "@none"

// Selectors stores normalized selectors for a discovery category.
type Selectors map[string]struct{}

func (s Selectors) LogValue() slog.Value {
	return slog.AnyValue(slices.Sorted(maps.Keys(s)))
}

func (s Selectors) contains(value string) bool {
	_, ok := s[value]
	return ok
}

func (s Selectors) allows(value string) bool {
	return len(s) == 0 || s.contains(value)
}

func (s Selectors) containsPath(path string) bool {
	for base := range s {
		relative, err := filepath.Rel(base, path)
		if err == nil && filepath.IsLocal(relative) {
			return true
		}
	}
	return false
}

// Filters holds the compiled discovery selectors. Empty sets are unrestricted.
type Filters struct {
	IncludeNamespaces     Selectors
	ExcludeNamespaces     Selectors
	IncludeStorageClasses Selectors
	ExcludeStorageClasses Selectors
	VolumeTypes           Selectors
	IncludePaths          Selectors
	ExcludePaths          Selectors
}

func (f Filters) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Any("include_namespaces", f.IncludeNamespaces),
		slog.Any("exclude_namespaces", f.ExcludeNamespaces),
		slog.Any("include_storage_classes", f.IncludeStorageClasses),
		slog.Any("exclude_storage_classes", f.ExcludeStorageClasses),
		slog.Any("volume_types", f.VolumeTypes),
		slog.Any("include_paths", f.IncludePaths),
		slog.Any("exclude_paths", f.ExcludePaths),
	)
}

func (f Filters) allowsNamespace(namespace string) bool {
	return f.IncludeNamespaces.allows(namespace) && !f.ExcludeNamespaces.contains(namespace)
}

func (f Filters) allowsStorageClass(class string) bool {
	if class == Classless {
		// A legacy annotation can contain arbitrary text. The reserved
		// selector still matches only the empty resolved class.
		return len(f.IncludeStorageClasses) == 0
	}
	if class == "" {
		class = Classless
	}
	return f.IncludeStorageClasses.allows(class) && !f.ExcludeStorageClasses.contains(class)
}

func (f Filters) allowsPath(path string) bool {
	return (len(f.IncludePaths) == 0 || f.IncludePaths.containsPath(path)) && !f.ExcludePaths.containsPath(path)
}
