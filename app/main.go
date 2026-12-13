// Command orders-api is a small food-ordering HTTP service used to demonstrate
// progressive delivery: it exposes Prometheus metrics labelled by version and
// can be built or configured to fail a fraction of requests, so a canary
// analysis has something real to catch.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// Set at build time with -ldflags "-X main.version=... -X main.defaultFaultRate=...".
// Baking the fault rate into the image simulates "a bad build got shipped",
// which is exactly what the canary is meant to catch.
var (
	version          = "dev"
	defaultFaultRate = "0"
)

// Config holds runtime settings. Environment variables override build-time defaults.
type Config struct {
	Addr      string
	Version   string
	FaultRate float64
	Latency   time.Duration
	MaxOrders int
}

func loadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{Addr: ":8080", Version: version, MaxOrders: 10000}

	if v := getenv("PORT"); v != "" {
		cfg.Addr = ":" + v
	}
	if v := getenv("APP_VERSION"); v != "" {
		cfg.Version = v
	}

	rate := defaultFaultRate
	if v := getenv("FAULT_RATE"); v != "" {
		rate = v
	}
	f, err := strconv.ParseFloat(rate, 64)
	if err != nil || f < 0 || f > 1 {
		return cfg, fmt.Errorf("FAULT_RATE must be a number between 0 and 1, got %q", rate)
	}
	cfg.FaultRate = f

	if v := getenv("EXTRA_LATENCY_MS"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil || ms < 0 {
			return cfg, fmt.Errorf("EXTRA_LATENCY_MS must be a non-negative integer, got %q", v)
		}
		cfg.Latency = time.Duration(ms) * time.Millisecond
	}
	return cfg, nil
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}

	srv := NewServer(cfg, rand.Float64)
	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting", "addr", cfg.Addr, "version", cfg.Version,
			"fault_rate", cfg.FaultRate, "extra_latency", cfg.Latency.String())
		errCh <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server failed", "err", err)
			os.Exit(1)
		}
		return
	case <-ctx.Done():
	}

	// Fail readiness first so Kubernetes stops routing new traffic, then drain.
	srv.SetReady(false)
	logger.Info("shutting down, draining connections")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "err", err)
		os.Exit(1)
	}
	logger.Info("stopped")
}
