package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/alvarorg14/local-pvc-exporter/internal/collector"
	"github.com/alvarorg14/local-pvc-exporter/internal/config"
	"github.com/alvarorg14/local-pvc-exporter/internal/kube"
)

var version = "dev"

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	slog.Info("starting local-pvc-exporter",
		"version", version,
		"node", cfg.NodeName,
		"prefix", cfg.MetricPrefix,
		"listen_address", cfg.ListenAddress,
		"scrape_interval", cfg.ScrapeInterval,
		"discovery_timeout", cfg.DiscoveryTimeout,
		"du_concurrency", cfg.DUConcurrency,
		"du_timeout", cfg.DUTimeout,
		"max_stale_age", cfg.MaxStaleAge,
		"require_hostpath_node_affinity", cfg.RequireHostPathNodeAffinity,
		"filters", cfg.Filters,
		"unit", cfg.Unit,
	)

	kubeClient, err := kube.New(cfg.Kubeconfig)
	if err != nil {
		slog.Error("failed to create kubernetes client", "error", err)
		os.Exit(1)
	}

	reg := prometheus.NewRegistry()
	c := collector.New(cfg, kubeClient, reg)

	server := &http.Server{
		Addr:              cfg.ListenAddress,
		Handler:           newHandler(reg, c.Ready),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	slog.Info("listening", "address", server.Addr)
	if err := run(ctx, server.ListenAndServe, server.Shutdown, c.Run, 15*time.Second); err != nil {
		slog.Error("exporter stopped with an error", "error", err)
		os.Exit(1)
	}
	slog.Info("shutdown complete")
}

func newHandler(reg prometheus.Gatherer, ready func() bool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready() {
			http.Error(w, "waiting for initial volume discovery", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

func run(
	ctx context.Context,
	serve func() error,
	shutdown func(context.Context) error,
	collect func(context.Context),
	shutdownBudget time.Duration,
) error {
	collectorCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	collectorDone := make(chan struct{})
	go func() {
		defer close(collectorDone)
		collect(collectorCtx)
	}()

	serverDone := make(chan struct{})
	var serveErr error
	go func() {
		defer close(serverDone)
		serveErr = serve()
	}()

	select {
	case <-ctx.Done():
		slog.Info("received shutdown signal")
	case <-serverDone:
	}
	cancel()

	shutdownCtx, stop := context.WithTimeout(context.Background(), shutdownBudget)
	defer stop()

	var result error
	if err := shutdown(shutdownCtx); err != nil {
		result = fmt.Errorf("HTTP shutdown: %w", err)
	}
	select {
	case <-serverDone:
		if !errors.Is(serveErr, http.ErrServerClosed) {
			result = errors.Join(result, fmt.Errorf("HTTP server failed: %w", serveErr))
		}
	case <-shutdownCtx.Done():
		result = errors.Join(result, fmt.Errorf("waiting for HTTP server: %w", shutdownCtx.Err()))
	}
	select {
	case <-collectorDone:
	case <-shutdownCtx.Done():
		result = errors.Join(result, fmt.Errorf("waiting for collector: %w", shutdownCtx.Err()))
	}
	return result
}
