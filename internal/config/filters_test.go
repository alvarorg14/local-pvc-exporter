package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
)

func TestLoadFilters(t *testing.T) {
	tests := []struct {
		name, flag, env, raw string
		want                 discovery.Filters
	}{
		{"include namespaces", "include-namespaces", "INCLUDE_NAMESPACES", " default ,database,default ",
			discovery.Filters{IncludeNamespaces: discovery.Selectors{"default": {}, "database": {}}}},
		{"exclude namespaces", "exclude-namespaces", "EXCLUDE_NAMESPACES", " kube-system , temp ",
			discovery.Filters{ExcludeNamespaces: discovery.Selectors{"kube-system": {}, "temp": {}}}},
		{"include classes", "include-storage-classes", "INCLUDE_STORAGE_CLASSES", "@none,openebs.local",
			discovery.Filters{IncludeStorageClasses: discovery.Selectors{"@none": {}, "openebs.local": {}}}},
		{"exclude classes", "exclude-storage-classes", "EXCLUDE_STORAGE_CLASSES", "scratch,@none",
			discovery.Filters{ExcludeStorageClasses: discovery.Selectors{"scratch": {}, "@none": {}}}},
		{"volume types", "volume-types", "VOLUME_TYPES", "local, hostpath,local",
			discovery.Filters{VolumeTypes: discovery.Selectors{"hostpath": {}, "local": {}}}},
		{"include paths", "include-paths", "INCLUDE_PATHS", "/mnt///storage/., /mnt/storage/, /",
			discovery.Filters{IncludePaths: discovery.Selectors{"/mnt/storage": {}, "/": {}}}},
		{"exclude paths", "exclude-paths", "EXCLUDE_PATHS", "/mnt/other with spaces,/mnt/trash",
			discovery.Filters{ExcludePaths: discovery.Selectors{"/mnt/other with spaces": {}, "/mnt/trash": {}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv(tt.env, tt.raw)
			for _, test := range []struct {
				name string
				args []string
				want discovery.Filters
			}{
				{"environment", nil, tt.want},
				{"empty flag", []string{"--" + tt.flag + "="}, discovery.Filters{}},
				{"last flag wins", []string{"--" + tt.flag + "=", "--" + tt.flag, tt.raw}, tt.want},
			} {
				t.Run(test.name, func(t *testing.T) {
					cfg, err := load(testFlagSet(), append([]string{"--node-name=node"}, test.args...))
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(cfg.Filters, test.want) {
						t.Fatalf("filters = %+v, want %+v", cfg.Filters, test.want)
					}
				})
			}
			t.Setenv(tt.env, ",")
			cfg, err := load(testFlagSet(), []string{"--node-name=node", "--" + tt.flag + "=" + tt.raw})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cfg.Filters, tt.want) {
				t.Fatalf("flag over invalid environment = %+v, want %+v", cfg.Filters, tt.want)
			}
		})
	}
}

func TestInvalidFilters(t *testing.T) {
	for _, tt := range []struct {
		setting, raw, message string
	}{
		{"include-namespaces", "foo,,bar", "empty element"},
		{"exclude-namespaces", "foo,", "empty element"},
		{"include-namespaces", "Foo", "invalid namespace"},
		{"exclude-namespaces", "a.b", "invalid namespace"},
		{"include-namespaces", strings.Repeat("x", 64), "invalid namespace"},
		{"include-storage-classes", "@default", "invalid StorageClass"},
		{"exclude-storage-classes", "local_path", "invalid StorageClass"},
		{"volume-types", "hostpath,csi", "unsupported volume type"},
		{"include-paths", "mnt/volume", "absolute path"},
		{"include-paths", "/mnt/root/../outside", "parent traversal"},
		{"exclude-paths", "/mnt/root\x00/volume", "NUL character"},
		{"exclude-paths", ",/mnt", "empty element"},
	} {
		t.Run(tt.setting+"/"+tt.raw, func(t *testing.T) {
			clearConfigEnv(t)
			cfg, err := load(testFlagSet(), []string{"--node-name=node", "--" + tt.setting + "=" + tt.raw})
			if cfg != nil || err == nil || !strings.Contains(err.Error(), "--"+tt.setting+":") || !strings.Contains(err.Error(), tt.message) {
				t.Fatalf("got %+v, %v, want %s error containing %q", cfg, err, tt.setting, tt.message)
			}
			if strings.ContainsRune(tt.raw, 0) {
				return // The OS disallows NUL in environment values.
			}
			env := environmentName(tt.setting)
			t.Setenv(env, tt.raw)
			cfg, err = load(testFlagSet(), []string{"--node-name=node"})
			if cfg != nil || err == nil || !strings.Contains(err.Error(), env+":") || !strings.Contains(err.Error(), tt.message) {
				t.Fatalf("got %+v, %v, want %s error containing %q", cfg, err, env, tt.message)
			}
		})
	}
}

func TestListenAddress(t *testing.T) {
	for _, address := range []string{
		":8080", "0.0.0.0:9090", "127.0.0.1:8080", "[::]:9090", "[::ffff:127.0.0.1]:9090",
		"[fe80::1%eth0]:65535", "[::1]:1", "localhost:8080", "exporter.invalid.:8080", ":09090",
	} {
		t.Run(address, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv("LISTEN_ADDRESS", "invalid")
			cfg, err := load(testFlagSet(), []string{"--node-name=node", "--listen-address=:4567", "--listen-address=" + address})
			if err != nil || cfg.ListenAddress != address {
				t.Fatalf("got %+v, %v, want listen address %s", cfg, err, address)
			}
		})
	}
	for _, address := range []string{
		"", "9090", "localhost:", ":", "0.0.0.0", "127.0.0.256:9090", "::1:8080", "[localhost]:80",
		"[::zz]:9090", "[]:90", "[::1]", "http://localhost:80", "unter minated:80", "a..b:80", "a.-b:80",
		":0", ":-1", ":+123", ":65536", ":999999999999999999999", ":http", ":80 ",
	} {
		t.Run(address, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv("LISTEN_ADDRESS", address)
			cfg, err := load(testFlagSet(), []string{"--node-name=node"})
			if cfg != nil || err == nil || !strings.Contains(err.Error(), "LISTEN_ADDRESS:") {
				t.Fatalf("got %+v, %v, want LISTEN_ADDRESS error for %q", cfg, err, address)
			}
		})
	}
}
