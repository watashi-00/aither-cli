// Package client is a read-only HTTP client for the Aither service mode.
// It only calls observation routes: health, readiness, metrics, and the
// chat stream. It never sends configuration or admin requests.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/watashi-00/aither-cli/internal/tokenurl"
)

// Client talks to one Aither service instance.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// New builds a client for the given service base URL and bearer token.
// The token is only ever sent over TLS or to a loopback address;
// a plain-http remote URL with a token fails every request with a
// clear error instead of sending the credential in clear text.
func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{},
	}
}

// BaseURL returns the service base URL without a trailing slash.
func (c *Client) BaseURL() string { return c.baseURL }

// Result is one timed HTTP observation.
type Result struct {
	StatusCode int
	Latency    time.Duration
	Body       []byte
}

// ErrorBody mirrors the service error envelope: {"error":{code,message}}.
type ErrorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// ParseError extracts the service error envelope, if present.
func ParseError(body []byte) (code, message string, ok bool) {
	var envelope ErrorBody
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error.Code == "" {
		return "", "", false
	}
	return envelope.Error.Code, envelope.Error.Message, true
}

func (c *Client) request(ctx context.Context, method, path string, payload []byte) (*http.Response, time.Duration, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	if c.token != "" {
		if err := tokenurl.Check(c.baseURL + path); err != nil {
			return nil, 0, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	start := time.Now()
	resp, err := tokenurl.GuardRedirects(c.http).Do(req)
	return resp, time.Since(start), err
}

// Get performs a timed GET and returns the full body.
func (c *Client) Get(ctx context.Context, path string) (*Result, error) {
	resp, latency, err := c.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 4<<20 {
		return nil, fmt.Errorf("service response from %s exceeds %d bytes", path, 4<<20)
	}
	return &Result{StatusCode: resp.StatusCode, Latency: latency, Body: body}, nil
}

// Health calls GET /healthz. The service answers {"status":"ok"}.
func (c *Client) Health(ctx context.Context) (*Result, error) {
	return c.Get(ctx, "/healthz")
}

// Ready calls GET /readyz. The service answers {"status":"ready"} or a
// 503 error envelope naming the unavailable provider.
func (c *Client) Ready(ctx context.Context) (*Result, error) {
	return c.Get(ctx, "/readyz")
}

// Metrics calls GET /metrics and parses the Prometheus text exposition.
func (c *Client) Metrics(ctx context.Context) (*Metrics, *Result, error) {
	result, err := c.Get(ctx, "/metrics")
	if err != nil {
		return nil, nil, err
	}
	if result.StatusCode != http.StatusOK {
		return nil, result, nil
	}
	metrics, err := ParseMetrics(string(result.Body))
	return metrics, result, err
}

// ChatMessage is one message in a chat request.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatResponse is the completed chat response from the service.
type ChatResponse struct {
	Message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"message"`
	Model        string `json:"model"`
	FinishReason string `json:"finish_reason,omitempty"`
	Usage        *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage,omitempty"`
}

// StreamEvent is one SSE event from /v1/chat/stream. The service sends
// event: delta with {"content": "..."}, event: completed with the full
// ChatResponse, and event: error with the error envelope.
type StreamEvent struct {
	Type     string
	Content  string
	Response *ChatResponse
	ErrCode  string
	ErrMsg   string
}

// ChatStream posts to /v1/chat/stream and invokes onEvent per SSE event.
func (c *Client) ChatStream(ctx context.Context, prompt string, onEvent func(StreamEvent)) error {
	payload, err := json.Marshal(map[string]any{
		"messages": []ChatMessage{{Role: "user", Content: prompt}},
	})
	if err != nil {
		return err
	}
	resp, _, err := c.request(ctx, http.MethodPost, "/v1/chat/stream", payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if code, message, ok := ParseError(body); ok {
			return fmt.Errorf("service returned %d %s: %s", resp.StatusCode, code, message)
		}
		return fmt.Errorf("service returned HTTP %d", resp.StatusCode)
	}
	return ScanSSE(resp.Body, onEvent)
}

// ScanSSE parses a server-sent event stream, invoking onEvent per event.
func ScanSSE(r io.Reader, onEvent func(StreamEvent)) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	var eventType string
	var data strings.Builder
	var flushErr error
	flush := func() {
		if flushErr != nil || (eventType == "" && data.Len() == 0) {
			return
		}
		event := StreamEvent{Type: eventType}
		raw := data.String()
		switch eventType {
		case "delta":
			var delta struct {
				Content string `json:"content"`
			}
			if err := json.Unmarshal([]byte(raw), &delta); err != nil {
				flushErr = fmt.Errorf("malformed delta event: %w", err)
				return
			}
			event.Content = delta.Content
		case "completed":
			var response ChatResponse
			if err := json.Unmarshal([]byte(raw), &response); err != nil {
				flushErr = fmt.Errorf("malformed completed event: %w", err)
				return
			}
			event.Response = &response
		case "error":
			code, message, ok := ParseError([]byte(raw))
			if !ok {
				flushErr = fmt.Errorf("malformed error event: %s", raw)
				return
			}
			event.ErrCode = code
			event.ErrMsg = message
		default:
			eventType = ""
			data.Reset()
			return
		}
		onEvent(event)
		eventType = ""
		data.Reset()
	}
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "event:"):
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	flush()
	if flushErr != nil {
		return flushErr
	}
	return scanner.Err()
}
