package config

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/alvarorg14/local-pvc-exporter/internal/discovery"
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
	Filters                     discovery.Filters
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

var metricPrefix = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

func load(flags *flag.FlagSet, args []string) (*Config, error) {
	cfg := &Config{}
	flags.StringVar(&cfg.MetricPrefix, "metric-prefix", "local_pvc", "Prefix for all exported metrics")
	flags.DurationVar(&cfg.ScrapeInterval, "scrape-interval", 5*time.Minute, "Interval between PVC capacity scrapes")
	flags.DurationVar(&cfg.DiscoveryTimeout, "discovery-timeout", time.Minute, "Timeout for volume discovery")
	flags.DurationVar(&cfg.MaxStaleAge, "max-stale-age", 30*time.Minute, "Maximum age of exposed storage measurements")
	unit := flags.String("unit", "bytes", "Output unit for capacity metrics (bytes, kib, mib, gib)")
	flags.StringVar(&cfg.ListenAddress, "listen-address", ":8080", "Address to listen on for HTTP requests")
	flags.StringVar(&cfg.HostRoot, "host-root", "/host", "Mount point of the host filesystem inside the pod")
	flags.StringVar(&cfg.HostRootMountPath, "host-root-mount-path", "/", "Original path on the node mounted at host-root")
	flags.BoolVar(&cfg.RequireHostPathNodeAffinity, "require-hostpath-node-affinity", false, "Require matching node affinity on hostPath PersistentVolumes")
	flags.StringVar(&cfg.Kubeconfig, "kubeconfig", "", "Path to kubeconfig file (empty for in-cluster config)")
	flags.StringVar(&cfg.NodeName, "node-name", "", "Name of the node this exporter runs on")
	flags.IntVar(&cfg.DUConcurrency, "du-concurrency", 4, "Maximum concurrent du operations")
	flags.DurationVar(&cfg.DUTimeout, "du-timeout", 10*time.Minute, "Timeout for a single du operation")
	filters := registerFilters(flags, &cfg.Filters)

	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 {
		return nil, errors.New("unexpected positional arguments")
	}
	explicit := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	source := func(name string) string {
		if explicit[name] {
			return "--" + name
		}
		env := environmentName(name)
		if _, ok := os.LookupEnv(env); ok {
			return env
		}
		return "--" + name
	}
	if err := applyEnvironment(flags, explicit); err != nil {
		return nil, err
	}

	var err error
	cfg.Unit, err = ParseUnit(*unit)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source("unit"), err)
	}

	cfg.HostRoot, err = hostmount.CleanAbsolute(cfg.HostRoot)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source("host-root"), err)
	}
	cfg.HostRootMountPath, err = hostmount.CleanAbsolute(cfg.HostRootMountPath)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source("host-root-mount-path"), err)
	}

	if cfg.NodeName == "" {
		return nil, errors.New("node-name is required (set --node-name or NODE_NAME)")
	}
	if !metricPrefix.MatchString(cfg.MetricPrefix) {
		return nil, fmt.Errorf("%s: expected a metric prefix matching %s", source("metric-prefix"), metricPrefix)
	}
	if err := validateListenAddress(cfg.ListenAddress); err != nil {
		return nil, fmt.Errorf("%s: %w", source("listen-address"), err)
	}
	if cfg.DUConcurrency < 1 {
		return nil, fmt.Errorf("%s: expected an integer greater than zero", source("du-concurrency"))
	}
	if cfg.ScrapeInterval < time.Second {
		return nil, fmt.Errorf("%s: must be at least 1s", source("scrape-interval"))
	}
	for _, duration := range []struct {
		name  string
		value time.Duration
	}{
		{"du-timeout", cfg.DUTimeout},
		{"discovery-timeout", cfg.DiscoveryTimeout},
		{"max-stale-age", cfg.MaxStaleAge},
	} {
		if duration.value <= 0 {
			return nil, fmt.Errorf("%s: must be greater than zero", source(duration.name))
		}
	}
	for _, filter := range filters {
		if err := filter.parse(); err != nil {
			return nil, fmt.Errorf("%s: %w", source(filter.name), err)
		}
	}
	return cfg, nil
}

func environmentName(name string) string {
	return strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

// Apply only environment values that were not overridden. Use the same flag
// parsers for scalar syntax, keeping the decimal format of DU_CONCURRENCY.
func applyEnvironment(flags *flag.FlagSet, explicit map[string]bool) error {
	var err error
	flags.VisitAll(func(f *flag.Flag) {
		if err != nil || explicit[f.Name] {
			return
		}
		env := environmentName(f.Name)
		raw, ok := os.LookupEnv(env)
		if !ok {
			return
		}
		if f.Name == "du-concurrency" {
			value, parseErr := strconv.Atoi(raw)
			if parseErr != nil {
				err = fmt.Errorf("%s: expected an integer greater than zero", env)
				return
			}
			raw = strconv.Itoa(value)
		}
		if setErr := f.Value.Set(raw); setErr != nil {
			err = fmt.Errorf("%s: invalid value %q: %w", env, raw, setErr)
		}
	})
	return err
}

var (
	portNumber   = regexp.MustCompile(`^[0-9]+$`)
	tcpHostLabel = regexp.MustCompile(`^[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?$`)
)

func validateListenAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("expected a TCP host and port: %w", err)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || !portNumber.MatchString(port) {
		return errors.New("port must be a number between 1 and 65535")
	}
	if strings.HasPrefix(address, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || strings.ContainsAny(ip.Zone(), " \t\n\r\x00") {
			return errors.New("expected a bracketed IPv6 address")
		}
		return nil
	}
	if host == "" {
		return nil
	}
	hostname := strings.TrimSuffix(host, ".")
	if len(hostname) > 253 {
		return errors.New("hostname exceeds 253 characters")
	}
	for label := range strings.SplitSeq(hostname, ".") {
		if !tcpHostLabel.MatchString(label) {
			return errors.New("expected an IPv4 address or hostname")
		}
	}
	// A dotted host made entirely of digits is an IPv4 literal.
	if strings.Contains(host, ".") && strings.Trim(host, "0123456789.") == "" {
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is4() {
			return errors.New("invalid IPv4 address")
		}
	}
	return nil
}
