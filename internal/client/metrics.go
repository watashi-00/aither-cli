package client

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// RouteCount is one aither_http_requests_total sample.
type RouteCount struct {
	Route  string `json:"route"`
	Status int    `json:"status"`
	Count  int64  `json:"count"`
}

// ChatCount is one aither_chat_operations_total sample.
type ChatCount struct {
	Route  string `json:"route"`
	Result string `json:"result"`
	Count  int64  `json:"count"`
}

// Metrics is the parsed /metrics exposition. The service exposes request
// counters by route and status, chat operation counters by result, an
// in-flight gauge, and a busy-rejection counter. It exposes no latency
// histogram and no uptime, so the CLI does not invent them.
type Metrics struct {
	Requests        []RouteCount `json:"requests"`
	ChatOperations  []ChatCount  `json:"chat_operations"`
	InFlight        int64        `json:"in_flight"`
	RejectedBusy    int64        `json:"rejected_busy_total"`
	TotalRequests   int64        `json:"total_requests"`
	ErrorRequests   int64        `json:"error_requests"`
}

// ParseMetrics parses the Prometheus text format the service renders.
func ParseMetrics(text string) (*Metrics, error) {
	metrics := &Metrics{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, labels, value, err := parseSample(line)
		if err != nil {
			return nil, err
		}
		switch name {
		case "aither_http_requests_total":
			status, _ := strconv.Atoi(labels["status"])
			metrics.Requests = append(metrics.Requests, RouteCount{
				Route: labels["route"], Status: status, Count: value,
			})
			metrics.TotalRequests += value
			if status >= 400 {
				metrics.ErrorRequests += value
			}
		case "aither_chat_operations_total":
			metrics.ChatOperations = append(metrics.ChatOperations, ChatCount{
				Route: labels["route"], Result: labels["result"], Count: value,
			})
		case "aither_http_in_flight":
			metrics.InFlight = value
		case "aither_http_rejected_busy_total":
			metrics.RejectedBusy = value
		}
	}
	sort.Slice(metrics.Requests, func(i, j int) bool {
		if metrics.Requests[i].Route != metrics.Requests[j].Route {
			return metrics.Requests[i].Route < metrics.Requests[j].Route
		}
		return metrics.Requests[i].Status < metrics.Requests[j].Status
	})
	sort.Slice(metrics.ChatOperations, func(i, j int) bool {
		if metrics.ChatOperations[i].Route != metrics.ChatOperations[j].Route {
			return metrics.ChatOperations[i].Route < metrics.ChatOperations[j].Route
		}
		return metrics.ChatOperations[i].Result < metrics.ChatOperations[j].Result
	})
	return metrics, nil
}

func parseSample(line string) (string, map[string]string, int64, error) {
	labels := map[string]string{}
	rest := line
	if open := strings.Index(line, "{"); open >= 0 {
		closeIdx := strings.Index(line, "}")
		if closeIdx < open {
			return "", nil, 0, fmt.Errorf("malformed metrics line: %q", line)
		}
		for _, pair := range strings.Split(line[open+1:closeIdx], ",") {
			key, value, found := strings.Cut(pair, "=")
			if !found {
				return "", nil, 0, fmt.Errorf("malformed metrics label: %q", pair)
			}
			labels[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"`)
		}
		rest = line[:open] + " " + strings.TrimSpace(line[closeIdx+1:])
	}
	fields := strings.Fields(rest)
	if len(fields) != 2 {
		return "", nil, 0, fmt.Errorf("malformed metrics line: %q", line)
	}
	value, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		floatValue, floatErr := strconv.ParseFloat(fields[1], 64)
		if floatErr != nil {
			return "", nil, 0, fmt.Errorf("malformed metrics value: %q", line)
		}
		value = int64(floatValue)
	}
	return fields[0], labels, value, nil
}
