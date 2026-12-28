package config

import (
	"flag"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseUnit(t *testing.T) {
	tests := []struct {
		input   string
		want    Unit
		wantErr bool
	}{
		{"bytes", UnitBytes, false},
		{" BYTES ", UnitBytes, false},
		{"kib", UnitKiB, false},
		{"mib", UnitMiB, false},
		{"gib", UnitGiB, false},
		{"invalid", "", true},
	}

	for _, tt := range tests {
		got, err := ParseUnit(tt.input)
		if tt.wantErr {
			if err == nil {
				t.Errorf("ParseUnit(%q) expected error", tt.input)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseUnit(%q) unexpected error: %v", tt.input, err)
			continue
		}
		if got != tt.want {
			t.Errorf("ParseUnit(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestConvertBytes(t *testing.T) {
	for _, tt := range []struct {
		unit  Unit
		bytes int64
		want  float64
	}{
		{UnitBytes, 1536, 1536},
		{UnitKiB, 1536, 1.5},
		{UnitMiB, 1536 * 1024, 1.5},
		{UnitGiB, 1536 * 1024 * 1024, 1.5},
	} {
		cfg := &Config{Unit: tt.unit}
		if got := cfg.ConvertBytes(tt.bytes); got != tt.want {
			t.Errorf("ConvertBytes(%d) with %s = %v, want %v", tt.bytes, tt.unit, got, tt.want)
		}
	}
}

func TestMetricSuffix(t *testing.T) {
	tests := []struct {
		unit Unit
		want string
	}{
		{UnitBytes, "bytes"},
		{UnitKiB, "kib"},
		{UnitMiB, "mib"},
		{UnitGiB, "gib"},
	}

	for _, tt := range tests {
		cfg := &Config{Unit: tt.unit}
		if got := cfg.MetricSuffix(); got != tt.want {
			t.Errorf("MetricSuffix() for %q = %q, want %q", tt.unit, got, tt.want)
		}
	}
}

func TestLoadConfigurationPrecedence(t *testing.T) {
	defaults := Config{
		MetricPrefix: "local_pvc", ScrapeInterval: 5 * time.Minute, Unit: UnitBytes,
		ListenAddress: ":8080", HostRoot: "/host", HostRootMountPath: "/", NodeName: "default-node",
		DUConcurrency: 4, DUTimeout: 10 * time.Minute, DiscoveryTimeout: time.Minute, MaxStaleAge: 30 * time.Minute,
	}
	env := map[string]string{
		"METRIC_PREFIX": "env_pvc", "SCRAPE_INTERVAL": "30s", "UNIT": "kib",
		"LISTEN_ADDRESS": ":9090", "HOST_ROOT": "/env", "KUBECONFIG": "/env/kubeconfig",
		"HOST_ROOT_MOUNT_PATH": "/env/data/", "REQUIRE_HOSTPATH_NODE_AFFINITY": "true",
		"NODE_NAME": "env-node", "DU_CONCURRENCY": "6", "DU_TIMEOUT": "15s",
		"DISCOVERY_TIMEOUT": "4s", "MAX_STALE_AGE": "3h",
	}
	environment := Config{
		MetricPrefix: "env_pvc", ScrapeInterval: 30 * time.Second, Unit: UnitKiB,
		ListenAddress: ":9090", HostRoot: "/env", Kubeconfig: "/env/kubeconfig",
		HostRootMountPath: "/env/data", RequireHostPathNodeAffinity: true,
		NodeName: "env-node", DUConcurrency: 6, DUTimeout: 15 * time.Second, DiscoveryTimeout: 4 * time.Second, MaxStaleAge: 3 * time.Hour,
	}
	flags := []string{
		"--metric-prefix=flag_pvc", "--scrape-interval=1s", "--unit=gib",
		"--listen-address=:9191", "--host-root=/flags", "--kubeconfig=/flags/kubeconfig",
		"--host-root-mount-path=/flags/data", "--require-hostpath-node-affinity=false",
		"--node-name=flag-node", "--du-concurrency=1", "--du-timeout=500ms",
		"--discovery-timeout=250ms", "--max-stale-age=45m",
	}
	commandLine := Config{
		MetricPrefix: "flag_pvc", ScrapeInterval: time.Second, Unit: UnitGiB,
		ListenAddress: ":9191", HostRoot: "/flags", Kubeconfig: "/flags/kubeconfig",
		HostRootMountPath: "/flags/data",
		NodeName:          "flag-node", DUConcurrency: 1, DUTimeout: 500 * time.Millisecond,
		DiscoveryTimeout: 250 * time.Millisecond, MaxStaleAge: 45 * time.Minute,
	}
	for _, tt := range []struct {
		name string
		env  map[string]string
		args []string
		want Config
	}{
		{"defaults", nil, []string{"--node-name=default-node"}, defaults},
		{"environment", env, nil, environment},
		{"command line", nil, flags, commandLine},
		{"command line overrides environment", env, flags, commandLine},
		{"command line overrides invalid duration environment", map[string]string{
			"DISCOVERY_TIMEOUT": "", "MAX_STALE_AGE": "invalid",
		}, flags, commandLine},
		{"command line overrides invalid scalar environment", map[string]string{
			"SCRAPE_INTERVAL": "invalid", "DU_CONCURRENCY": "invalid", "DU_TIMEOUT": "invalid",
		}, flags, commandLine},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearConfigEnv(t)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			cfg, err := load(testFlagSet(), tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(*cfg, tt.want) {
				t.Errorf("config = %+v, want %+v", *cfg, tt.want)
			}
		})
	}
}

func TestLoadInvalidConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name string
		arg  string
		env  string
		val  string
		want string
	}{
		{name: "missing node name", want: "node-name is required"},
		{name: "empty prefix", arg: "--metric-prefix=", want: "--metric-prefix: expected a metric prefix"},
		{name: "unsupported unit", env: "UNIT", val: "tb", want: "invalid unit"},
		{name: "invalid scrape interval syntax", arg: "--scrape-interval=soon", want: "for flag -scrape-interval:"},
		{name: "scrape interval below minimum", arg: "--scrape-interval=999ms", want: "--scrape-interval: must be at least 1s"},
		{name: "negative scrape interval", env: "SCRAPE_INTERVAL", val: "-1s", want: "SCRAPE_INTERVAL: must be at least 1s"},
		{name: "invalid concurrency syntax", arg: "--du-concurrency=many", want: "for flag -du-concurrency:"},
		{name: "zero concurrency", arg: "--du-concurrency=0", want: "--du-concurrency: expected an integer greater than zero"},
		{name: "negative concurrency", env: "DU_CONCURRENCY", val: "-1", want: "DU_CONCURRENCY: expected an integer greater than zero"},
		{name: "invalid timeout syntax", arg: "--du-timeout=soon", want: "for flag -du-timeout:"},
		{name: "zero timeout", arg: "--du-timeout=0s", want: "--du-timeout: must be greater than zero"},
		{name: "negative timeout", env: "DU_TIMEOUT", val: "-1s", want: "DU_TIMEOUT: must be greater than zero"},
		{name: "invalid discovery timeout flag", arg: "--discovery-timeout=soon", want: "for flag -discovery-timeout:"},
		{name: "invalid discovery timeout environment", env: "DISCOVERY_TIMEOUT", val: "soon", want: "DISCOVERY_TIMEOUT"},
		{name: "empty discovery timeout environment", env: "DISCOVERY_TIMEOUT", want: "DISCOVERY_TIMEOUT"},
		{name: "zero discovery timeout", env: "DISCOVERY_TIMEOUT", val: "0s", want: "DISCOVERY_TIMEOUT: must be greater than zero"},
		{name: "negative discovery timeout", arg: "--discovery-timeout=-1s", want: "--discovery-timeout: must be greater than zero"},
		{name: "invalid stale age flag", arg: "--max-stale-age=soon", want: "for flag -max-stale-age:"},
		{name: "invalid stale age environment", env: "MAX_STALE_AGE", val: "soon", want: "MAX_STALE_AGE"},
		{name: "empty stale age environment", env: "MAX_STALE_AGE", want: "MAX_STALE_AGE"},
		{name: "zero stale age", arg: "--max-stale-age=0s", want: "--max-stale-age: must be greater than zero"},
		{name: "negative stale age", env: "MAX_STALE_AGE", val: "-1s", want: "MAX_STALE_AGE: must be greater than zero"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearConfigEnv(t)
			var args []string
			if tt.arg != "" || tt.env != "" {
				args = append(args, "--node-name=worker")
			}
			if tt.arg != "" {
				args = append(args, tt.arg)
			}
			if tt.env != "" {
				t.Setenv(tt.env, tt.val)
			}
			cfg, err := load(testFlagSet(), args)
			if err == nil || !strings.Contains(err.Error(), tt.want) || cfg != nil {
				t.Errorf("load() = %+v, %v, want nil config and error containing %q", cfg, err, tt.want)
			}
		})
	}
}

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"METRIC_PREFIX", "SCRAPE_INTERVAL", "UNIT", "LISTEN_ADDRESS", "HOST_ROOT",
		"KUBECONFIG", "NODE_NAME", "DU_CONCURRENCY", "DU_TIMEOUT",
		"HOST_ROOT_MOUNT_PATH", "REQUIRE_HOSTPATH_NODE_AFFINITY", "DISCOVERY_TIMEOUT", "MAX_STALE_AGE",
		"INCLUDE_NAMESPACES", "EXCLUDE_NAMESPACES", "INCLUDE_STORAGE_CLASSES", "EXCLUDE_STORAGE_CLASSES",
		"VOLUME_TYPES", "INCLUDE_PATHS", "EXCLUDE_PATHS",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func testFlagSet() *flag.FlagSet {
	flags := flag.NewFlagSet("local-pvc-exporter", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	return flags
}

func TestDiscoveryConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name      string
		mountEnv  string
		strictEnv string
		args      []string
		wantError string
	}{
		{name: "strict flag enabled", args: []string{"--require-hostpath-node-affinity"}},
		{name: "invalid root mount flag", args: []string{"--host-root-mount-path=/var/../data"}, wantError: "host-root-mount-path"},
		{name: "relative host root", args: []string{"--host-root=relative"}, wantError: "host-root"},
		{name: "relative mount environment", mountEnv: "relative", wantError: "HOST_ROOT_MOUNT_PATH"},
		{name: "invalid strict environment", strictEnv: "yes", wantError: "REQUIRE_HOSTPATH_NODE_AFFINITY"},
		{name: "strict flag overrides invalid default", strictEnv: "yes", args: []string{"--require-hostpath-node-affinity"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearConfigEnv(t)
			if tt.mountEnv != "" {
				t.Setenv("HOST_ROOT_MOUNT_PATH", tt.mountEnv)
			}
			if tt.strictEnv != "" {
				t.Setenv("REQUIRE_HOSTPATH_NODE_AFFINITY", tt.strictEnv)
			}
			cfg, err := load(testFlagSet(), append([]string{"--node-name=node"}, tt.args...))
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("load error = %v, want %q", err, tt.wantError)
				}
				return
			}
			if err != nil || !cfg.RequireHostPathNodeAffinity || cfg.HostRootMountPath != "/" {
				t.Fatalf("load = %+v, %v, want strict discovery and default host mount", cfg, err)
			}
		})
	}
}
