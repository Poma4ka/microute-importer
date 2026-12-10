package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	retryInterval = time.Minute
	cycleTimeout  = 10 * time.Minute
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	router, err := routerFromEnv()
	if err != nil {
		slog.Error("invalid environment", "err", err)
		os.Exit(1)
	}
	cfgPath := envOr("CONFIG_PATH", "/config/config.yaml")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var cfg *Config
	backoff := retryInterval
	for {
		next, err := LoadConfig(cfgPath)
		switch {
		case err == nil:
			cfg = next
		case cfg != nil:
			slog.Error("config is invalid, keeping previous one", "path", cfgPath, "err", err)
		default:
			slog.Error("config is invalid", "path", cfgPath, "err", err)
		}

		wait := retryInterval
		if cfg != nil {
			complete, err := runCycle(ctx, router, cfg)
			if ctx.Err() != nil {
				slog.Info("stopped")
				return
			}
			if err != nil {
				slog.Error("sync failed", "err", err)
			}
			wait, backoff = nextWait(complete && err == nil, backoff, cfg.Interval)
		}

		slog.Info("next run", "in", wait.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// nextWait returns the delay before the next cycle and the updated backoff.
// After a partial or failed cycle the delay doubles from retryInterval up to interval.
func nextWait(ok bool, backoff, interval time.Duration) (wait, nextBackoff time.Duration) {
	if ok {
		return interval, retryInterval
	}
	return min(backoff, interval), min(backoff*2, interval)
}

// runCycle reports complete=false when at least one list could not be fetched.
func runCycle(ctx context.Context, router RouterConfig, cfg *Config) (complete bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, cycleTimeout)
	defer cancel()

	start := time.Now()
	results := fetchLists(ctx, cfg.Lists)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	stats, err := syncRouter(ctx, router, results)
	if err != nil {
		return false, err
	}
	return report(results, stats, time.Since(start)), nil
}

func routerFromEnv() (RouterConfig, error) {
	rc := RouterConfig{
		Address:  os.Getenv("ROUTEROS_ADDRESS"),
		User:     os.Getenv("ROUTEROS_USER"),
		Password: os.Getenv("ROUTEROS_PASSWORD"),
	}
	if rc.Address == "" || rc.User == "" {
		return rc, errors.New("ROUTEROS_ADDRESS and ROUTEROS_USER are required")
	}
	return rc, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
