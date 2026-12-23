package tui

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/render"
)

// FetchSnapshot observes health, readiness, and metrics once.
func FetchSnapshot(ctx context.Context, c *client.Client) render.Snapshot {
	snapshot := render.Snapshot{URL: c.BaseURL(), FetchedAt: time.Now()}
	start := time.Now()
	health, err := c.Health(ctx)
	snapshot.PingMS = float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		snapshot.Error = err.Error()
		return snapshot
	}
	snapshot.Healthy = health.StatusCode == http.StatusOK
	snapshot.PingOK = snapshot.Healthy
	if !snapshot.Healthy {
		code, message, _ := client.ParseError(health.Body)
		if code != "" {
			snapshot.Error = fmt.Sprintf("/healthz HTTP %d %s: %s", health.StatusCode, code, message)
		} else {
			snapshot.Error = fmt.Sprintf("/healthz HTTP %d", health.StatusCode)
		}
	}
	if ready, err := c.Ready(ctx); err == nil {
		snapshot.Ready = ready.StatusCode == http.StatusOK
		if !snapshot.Ready {
			_, message, _ := client.ParseError(ready.Body)
			snapshot.ReadyNote = message
		}
	}
	metrics, result, err := c.Metrics(ctx)
	switch {
	case err != nil:
		if snapshot.Error == "" {
			snapshot.Error = err.Error()
		}
	case result.StatusCode == http.StatusUnauthorized || result.StatusCode == http.StatusForbidden:
		snapshot.AuthKnown = true
		snapshot.AuthNote = fmt.Sprintf("HTTP %d from /metrics", result.StatusCode)
		if snapshot.Error == "" {
			snapshot.Error = "/metrics " + snapshot.AuthNote
		}
	case result.StatusCode != http.StatusOK:
		code, message, _ := client.ParseError(result.Body)
		if snapshot.Error == "" {
			if code != "" {
				snapshot.Error = fmt.Sprintf("/metrics HTTP %d %s: %s", result.StatusCode, code, message)
			} else {
				snapshot.Error = fmt.Sprintf("/metrics HTTP %d", result.StatusCode)
			}
		}
	default:
		snapshot.AuthKnown = true
		snapshot.AuthOK = true
		snapshot.Metrics = metrics
	}
	return snapshot
}
