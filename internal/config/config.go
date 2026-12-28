package config

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alvarorg14/local-pvc-exporter/internal/hostmount"
)

// Unit represents the output unit for capacity metrics.
type Unit string

const (
	UnitBytes Unit = "bytes"
	UnitKiB   Unit = "kib"
	UnitMiB   Unit = "mib"
	UnitGiB   Unit = "gib"
)

// Config holds all exporter configuration.
type Config struct {
	MetricPrefix                string
	ScrapeInterval              time.Duration
	DiscoveryTimeout            time.Duration
	MaxStaleAge                 time.Duration
	Unit                        Unit
	ListenAddress               string
	HostRoot                    string
	HostRootMountPath           string
	RequireHostPathNodeAffinity bool
	Kubeconfig                  string
	NodeName                    string
	DUConcurrency               int
	DUTimeout                   time.Duration
}

// MetricSuffix returns the suffix used in metric names for the configured unit.
func (c *Config) MetricSuffix() string {
	switch c.Unit {
	case UnitKiB:
		return "kib"
	case UnitMiB:
		return "mib"
	case UnitGiB:
		return "gib"
	default:
		return "bytes"
	}
}

// ConvertBytes converts a byte value to the configured output unit.
func (c *Config) ConvertBytes(bytes int64) float64 {
	switch c.Unit {
	case UnitKiB:
		return float64(bytes) / 1024
	case UnitMiB:
		return float64(bytes) / (1024 * 1024)
	case UnitGiB:
		return float64(bytes) / (1024 * 1024 * 1024)
	default:
		return float64(bytes)
	}
}

// ParseUnit parses a unit string.
func ParseUnit(s string) (Unit, error) {
	switch Unit(strings.ToLower(strings.TrimSpace(s))) {
	case UnitBytes, UnitKiB, UnitMiB, UnitGiB:
		return Unit(strings.ToLower(strings.TrimSpace(s))), nil
	default:
		return "", fmt.Errorf("invalid unit %q: must be one of bytes, kib, mib, gib", s)
	}
}

// Load parses configuration from flags and environment variables.
// Explicit flags take precedence over environment variable defaults.
func Load() (*Config, error) {
	return load(flag.CommandLine, os.Args[1:])
}

func load(flags *flag.FlagSet, args []string) (*Config, error) {
	cfg := &Config{}

	flags.StringVar(&cfg.MetricPrefix, "metric-prefix", envString("METRIC_PREFIX", "local_pvc"), "Prefix for all exported metrics")
	flags.DurationVar(&cfg.ScrapeInterval, "scrape-interval", envDuration("SCRAPE_INTERVAL", 5*time.Minute), "Interval between PVC capacity scrapes")
	discoveryDefault, discoveryErr := durationDefault("DISCOVERY_TIMEOUT", time.Minute)
	flags.DurationVar(&cfg.DiscoveryTimeout, "discovery-timeout", discoveryDefault, "Timeout for volume discovery")
	staleDefault, staleErr := durationDefault("MAX_STALE_AGE", 30*time.Minute)
	flags.DurationVar(&cfg.MaxStaleAge, "max-stale-age", staleDefault, "Maximum age of exposed storage measurements")
	unitDefault := envString("UNIT", "bytes")
	var unitStr string
	flags.StringVar(&unitStr, "unit", unitDefault, "Output unit for capacity metrics (bytes, kib, mib, gib)")
	flags.StringVar(&cfg.ListenAddress, "listen-address", envString("LISTEN_ADDRESS", ":8080"), "Address to listen on for HTTP requests")
	flags.StringVar(&cfg.HostRoot, "host-root", envString("HOST_ROOT", "/host"), "Mount point of the host filesystem inside the pod")
	flags.StringVar(&cfg.HostRootMountPath, "host-root-mount-path", envString("HOST_ROOT_MOUNT_PATH", "/"), "Original path on the node mounted at host-root")
	strictDefault, strictErr := strconv.ParseBool(envString("REQUIRE_HOSTPATH_NODE_AFFINITY", "false"))
	flags.BoolVar(&cfg.RequireHostPathNodeAffinity, "require-hostpath-node-affinity", strictDefault, "Require matching node affinity on hostPath PersistentVolumes")
	flags.StringVar(&cfg.Kubeconfig, "kubeconfig", envString("KUBECONFIG", ""), "Path to kubeconfig file (empty for in-cluster config)")
	flags.StringVar(&cfg.NodeName, "node-name", envString("NODE_NAME", ""), "Name of the node this exporter runs on")
	flags.IntVar(&cfg.DUConcurrency, "du-concurrency", envInt("DU_CONCURRENCY", 4), "Maximum concurrent du operations")
	flags.DurationVar(&cfg.DUTimeout, "du-timeout", envDuration("DU_TIMEOUT", 10*time.Minute), "Timeout for a single du operation")

	if err := flags.Parse(args); err != nil {
		return nil, err
	}

	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "require-hostpath-node-affinity":
			strictErr = nil // The explicit flag overrides the environment.
		case "discovery-timeout":
			discoveryErr = nil
		case "max-stale-age":
			staleErr = nil
		}
	})
	if strictErr != nil {
		return nil, fmt.Errorf("REQUIRE_HOSTPATH_NODE_AFFINITY: %w", strictErr)
	}
	if discoveryErr != nil {
		return nil, discoveryErr
	}
	if staleErr != nil {
		return nil, staleErr
	}

	unit, err := ParseUnit(unitStr)
	if err != nil {
		return nil, err
	}
	cfg.Unit = unit

	cfg.HostRoot, err = hostmount.CleanAbsolute(cfg.HostRoot)
	if err != nil {
		return nil, fmt.Errorf("host-root: %w", err)
	}
	cfg.HostRootMountPath, err = hostmount.CleanAbsolute(cfg.HostRootMountPath)
	if err != nil {
		return nil, fmt.Errorf("host-root-mount-path: %w", err)
	}

	if cfg.NodeName == "" {
		return nil, errors.New("node-name is required (set --node-name or NODE_NAME)")
	}
	if cfg.MetricPrefix == "" {
		return nil, errors.New("metric-prefix cannot be empty")
	}
	if cfg.DUConcurrency < 1 {
		return nil, errors.New("du-concurrency must be at least 1")
	}
	if cfg.ScrapeInterval < time.Second {
		return nil, errors.New("scrape-interval must be at least 1s")
	}
	if cfg.DUTimeout <= 0 {
		return nil, errors.New("du-timeout must be greater than 0")
	}

	if cfg.DiscoveryTimeout <= 0 {
		return nil, errors.New("discovery-timeout must be greater than 0")
	}
	if cfg.MaxStaleAge <= 0 {
		return nil, errors.New("max-stale-age must be greater than 0")
	}

	return cfg, nil
}

func envString(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

func durationDefault(key string, fallback time.Duration) (time.Duration, error) {
	raw, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return fallback, fmt.Errorf("%s: %w", key, err)
	}
	return value, nil
}
