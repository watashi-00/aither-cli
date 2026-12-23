package client

import (
	"fmt"
	"math"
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
	Requests       []RouteCount `json:"requests"`
	ChatOperations []ChatCount  `json:"chat_operations"`
	InFlight       int64        `json:"in_flight"`
	RejectedBusy   int64        `json:"rejected_busy_total"`
	TotalRequests  int64        `json:"total_requests"`
	ErrorRequests  int64        `json:"error_requests"`
}

// ParseMetrics parses the Prometheus text format the service renders.
func ParseMetrics(text string) (*Metrics, error) {
	metrics := &Metrics{Requests: []RouteCount{}, ChatOperations: []ChatCount{}}
	seen := map[string]bool{}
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
		case "aither_http_requests_total", "aither_chat_operations_total",
			"aither_http_in_flight", "aither_http_rejected_busy_total":
			key := name + "\x00" + labels["route"] + "\x00" + labels["status"] + "\x00" + labels["result"]
			if seen[key] {
				return nil, fmt.Errorf("duplicate metrics sample: %q", line)
			}
			seen[key] = true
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
		closeIdx, parsed, err := parseLabels(line[open:])
		if err != nil {
			return "", nil, 0, fmt.Errorf("malformed metrics line: %q", line)
		}
		labels = parsed
		rest = line[:open] + " " + strings.TrimSpace(line[open+closeIdx+1:])
	}
	fields := strings.Fields(rest)
	if len(fields) != 2 {
		return "", nil, 0, fmt.Errorf("malformed metrics line: %q", line)
	}
	value, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		floatValue, floatErr := strconv.ParseFloat(fields[1], 64)
		if floatErr != nil || math.IsNaN(floatValue) || math.IsInf(floatValue, 0) ||
			floatValue != math.Trunc(floatValue) {
			return "", nil, 0, fmt.Errorf("malformed metrics value: %q", line)
		}
		value = int64(floatValue)
	}
	if value < 0 {
		return "", nil, 0, fmt.Errorf("negative metrics value: %q", line)
	}
	return fields[0], labels, value, nil
}

// parseLabels parses {key="value",...} at the start of text and
// returns the index of the closing brace. Label values follow the
// Prometheus quoted-string escapes, so commas and braces inside a
// value do not split the sample.
func parseLabels(text string) (int, map[string]string, error) {
	labels := map[string]string{}
	pos := 1
	skipSpace := func() {
		for pos < len(text) && (text[pos] == ' ' || text[pos] == '\t') {
			pos++
		}
	}
	skipSpace()
	if pos < len(text) && text[pos] == '}' {
		return pos, labels, nil
	}
	for {
		skipSpace()
		start := pos
		for pos < len(text) && (text[pos] == '_' ||
			(text[pos] >= 'a' && text[pos] <= 'z') ||
			(text[pos] >= 'A' && text[pos] <= 'Z') ||
			(text[pos] >= '0' && text[pos] <= '9')) {
			pos++
		}
		if start == pos {
			return 0, nil, fmt.Errorf("missing label name")
		}
		key := text[start:pos]
		skipSpace()
		if pos >= len(text) || text[pos] != '=' {
			return 0, nil, fmt.Errorf("missing label equals")
		}
		pos++
		skipSpace()
		if pos >= len(text) || text[pos] != '"' {
			return 0, nil, fmt.Errorf("missing label quote")
		}
		pos++
		var value strings.Builder
		closed := false
		for pos < len(text) {
			switch text[pos] {
			case '"':
				pos++
				closed = true
			case '\\':
				pos++
				if pos >= len(text) {
					return 0, nil, fmt.Errorf("unterminated label escape")
				}
				switch text[pos] {
				case 'n':
					value.WriteByte('\n')
				case '\\':
					value.WriteByte('\\')
				case '"':
					value.WriteByte('"')
				default:
					return 0, nil, fmt.Errorf("unknown label escape")
				}
				pos++
			default:
				value.WriteByte(text[pos])
				pos++
			}
			if closed {
				break
			}
		}
		if !closed {
			return 0, nil, fmt.Errorf("unterminated label value")
		}
		if _, duplicate := labels[key]; duplicate {
			return 0, nil, fmt.Errorf("duplicate label %q", key)
		}
		labels[key] = value.String()
		skipSpace()
		if pos < len(text) && text[pos] == ',' {
			pos++
			continue
		}
		if pos < len(text) && text[pos] == '}' {
			return pos, labels, nil
		}
		return 0, nil, fmt.Errorf("missing label separator")
	}
}
