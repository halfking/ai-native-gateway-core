package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/internal/routeeconomics"
)

func startRoutingHistory(ctx context.Context, pool *pgxpool.Pool) *routeeconomics.History {
	if pool == nil || os.Getenv("LLM_GATEWAY_RECENT_ROUTING") == "0" {
		return nil
	}
	window := routeeconomics.DefaultWindow
	if raw := os.Getenv("LLM_GATEWAY_RECENT_ROUTING_WINDOW"); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed >= 2*time.Hour && parsed <= 4*time.Hour {
			window = parsed
		} else {
			slog.Warn("Invalid recent routing window, using default", "window", raw)
		}
	}

	history := &routeeconomics.History{}
	go func() {
		ticker := time.NewTicker(routeeconomics.RefreshInterval)
		defer ticker.Stop()
		for {
			refresh, cancel := context.WithTimeout(ctx, 45*time.Second)
			err := history.Refresh(refresh, pool, window)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("Unable to refresh recent routing history", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return history
}
