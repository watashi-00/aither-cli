// Package doctor runs sequential read-only checks against a service,
// uplink style: each check reports latency, result, and a fix hint.
package doctor

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/watashi-00/aither-cli/internal/client"
)

// State is the outcome of one check.
type State string

const (
	Pass State = "pass"
	Warn State = "warn"
	Fail State = "fail"
	Skip State = "skip"
)

// Check is one doctor result.
type Check struct {
	Name    string        `json:"name"`
	State   State         `json:"state"`
	Detail  string        `json:"detail"`
	Hint    string        `json:"hint,omitempty"`
	Latency time.Duration `json:"-"`
	Millis  int64         `json:"latency_ms"`
}

// Report is the full doctor outcome. Checks keeps every result in
// execution order; Environment and Service split the same results by
// prerequisite area.
type Report struct {
	URL         string  `json:"url"`
	Environment []Check `json:"environment,omitempty"`
	Service     []Check `json:"service,omitempty"`
	Checks      []Check `json:"checks"`
	OK          bool    `json:"ok"`
}

// RunAll checks development prerequisites first, then the service.
// Environment failures are essential: git and gh are declared
// dependencies of the development CLI, not optional helpers.
func RunAll(ctx context.Context, c *client.Client, deep bool, onCheck func(Check)) Report {
	environment := RunEnvironment(ctx, onCheck)
	service := Run(ctx, c, deep, onCheck)
	report := Report{
		URL:         c.BaseURL(),
		Environment: environment,
		Service:     service.Checks,
		Checks:      append(append([]Check{}, environment...), service.Checks...),
		OK:          service.OK,
	}
	for _, check := range environment {
		if check.State == Fail {
			report.OK = false
		}
	}
	return report
}

// Run executes the checks in order. onCheck, when set, receives each
// result as it completes so callers can render live progress.
func Run(ctx context.Context, c *client.Client, deep bool, onCheck func(Check)) Report {
	report := Report{URL: c.BaseURL(), OK: true}
	add := func(check Check) {
		check.Millis = check.Latency.Milliseconds()
		if check.State == Fail {
			report.OK = false
		}
		report.Checks = append(report.Checks, check)
		if onCheck != nil {
			onCheck(check)
		}
	}
	skipRest := func(names ...string) {
		for _, name := range names {
			add(Check{Name: name, State: Skip, Detail: "not run, service unreachable"})
		}
	}

	health, err := c.Health(ctx)
	if err != nil {
		add(Check{
			Name: "service reachable", State: Fail,
			Detail: err.Error(),
			Hint:   "start the service or pass --url; the default is http://127.0.0.1:8080",
		})
		skipRest("health", "readiness", "auth", "metrics")
		if deep {
			skipRest("chat round trip")
		}
		return report
	}
	add(Check{
		Name: "service reachable", State: Pass,
		Detail:  fmt.Sprintf("HTTP %d from /healthz", health.StatusCode),
		Latency: health.Latency,
	})

	if health.StatusCode == http.StatusOK {
		add(Check{Name: "health", State: Pass, Detail: "runtime is RUNNING", Latency: health.Latency})
	} else {
		code, message, _ := client.ParseError(health.Body)
		add(Check{
			Name: "health", State: Fail,
			Detail:  fmt.Sprintf("HTTP %d %s: %s", health.StatusCode, code, message),
			Hint:    "the runtime is not running; check the service logs",
			Latency: health.Latency,
		})
	}

	ready, err := c.Ready(ctx)
	switch {
	case err != nil:
		add(Check{Name: "readiness", State: Fail, Detail: err.Error()})
	case ready.StatusCode == http.StatusOK:
		add(Check{Name: "readiness", State: Pass, Detail: "providers ready", Latency: ready.Latency})
	case ready.StatusCode != http.StatusServiceUnavailable:
		code, message, _ := client.ParseError(ready.Body)
		add(Check{
			Name: "readiness", State: Fail,
			Detail:  fmt.Sprintf("HTTP %d %s: %s", ready.StatusCode, code, message),
			Hint:    "the readiness endpoint did not answer as the service contract expects; check --url and the service logs",
			Latency: ready.Latency,
		})
	default:
		code, message, _ := client.ParseError(ready.Body)
		add(Check{
			Name: "readiness", State: Warn,
			Detail:  fmt.Sprintf("HTTP %d %s: %s", ready.StatusCode, code, message),
			Hint:    "a configured provider is unavailable; check provider base URL, model, and credentials in the service config",
			Latency: ready.Latency,
		})
	}

	metrics, metricsResult, metricsErr := c.Metrics(ctx)
	switch {
	case metricsErr != nil:
		add(Check{Name: "auth", State: Skip, Detail: "could not probe /metrics"})
		add(Check{Name: "metrics", State: Fail, Detail: metricsErr.Error()})
	case metricsResult.StatusCode == http.StatusUnauthorized || metricsResult.StatusCode == http.StatusForbidden:
		add(Check{
			Name: "auth", State: Fail,
			Detail:  fmt.Sprintf("HTTP %d from /metrics", metricsResult.StatusCode),
			Hint:    "pass --token or set AITHER_TOKEN to the service bearer token",
			Latency: metricsResult.Latency,
		})
		add(Check{Name: "metrics", State: Skip, Detail: "blocked by auth"})
	case metricsResult.StatusCode != http.StatusOK:
		code, message, _ := client.ParseError(metricsResult.Body)
		add(Check{Name: "auth", State: Skip, Detail: "could not verify auth from a failed /metrics response", Latency: metricsResult.Latency})
		add(Check{
			Name: "metrics", State: Fail,
			Detail:  fmt.Sprintf("HTTP %d %s: %s", metricsResult.StatusCode, code, message),
			Latency: metricsResult.Latency,
		})
	default:
		add(Check{Name: "auth", State: Pass, Detail: "token accepted or not required", Latency: metricsResult.Latency})
		add(Check{
			Name: "metrics", State: Pass,
			Detail: fmt.Sprintf("%d requests recorded, %d in flight, %d busy rejections",
				metrics.TotalRequests, metrics.InFlight, metrics.RejectedBusy),
			Latency: metricsResult.Latency,
		})
	}

	if deep {
		add(chatCheck(ctx, c))
	}
	return report
}

func chatCheck(ctx context.Context, c *client.Client) Check {
	start := time.Now()
	var completed *client.ChatResponse
	var streamErr error
	err := c.ChatStream(ctx, "Reply with the single word: ok", func(event client.StreamEvent) {
		switch event.Type {
		case "completed":
			completed = event.Response
		case "error":
			streamErr = fmt.Errorf("%s: %s", event.ErrCode, event.ErrMsg)
		}
	})
	latency := time.Since(start)
	switch {
	case err != nil:
		return Check{Name: "chat round trip", State: Fail, Detail: err.Error(),
			Hint: "check the chat provider configuration on the service", Latency: latency}
	case streamErr != nil:
		return Check{Name: "chat round trip", State: Fail, Detail: streamErr.Error(),
			Hint: "the provider errored during streaming; check the service logs", Latency: latency}
	case completed == nil:
		return Check{Name: "chat round trip", State: Fail, Detail: "stream ended without a completed event", Latency: latency}
	default:
		return Check{Name: "chat round trip", State: Pass,
			Detail:  fmt.Sprintf("model %s answered, finish %s", completed.Model, completed.FinishReason),
			Latency: latency}
	}
}
