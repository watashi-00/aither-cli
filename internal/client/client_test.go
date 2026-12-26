package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeService replicates the real service wire formats: health and
// readiness JSON, Prometheus metrics text, and SSE chat events.
func fakeService(t *testing.T, token string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"ok"}`)
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"ready"}`)
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"code":"unauthorized","message":"missing bearer token"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		fmt.Fprint(w, `# HELP aither_http_requests_total HTTP requests by route and status.
# TYPE aither_http_requests_total counter
aither_http_requests_total{route="/healthz",status="200"} 12
aither_http_requests_total{route="/v1/chat/stream",status="200"} 3
aither_http_requests_total{route="/v1/chat/stream",status="503"} 1
# HELP aither_chat_operations_total Chat operations by route and result.
# TYPE aither_chat_operations_total counter
aither_chat_operations_total{route="/v1/chat/stream",result="success"} 3
aither_chat_operations_total{route="/v1/chat/stream",result="error"} 1
# HELP aither_http_in_flight Current active HTTP requests.
# TYPE aither_http_in_flight gauge
aither_http_in_flight 1
# HELP aither_http_rejected_busy_total Requests rejected at capacity.
# TYPE aither_http_rejected_busy_total counter
aither_http_rejected_busy_total 2
`)
	})
	mux.HandleFunc("/v1/chat/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		fmt.Fprint(w, "event: delta\ndata: {\"content\":\"Aither is \"}\n\n")
		fmt.Fprint(w, "event: delta\ndata: {\"content\":\"an embeddable runtime.\"}\n\n")
		fmt.Fprint(w, "event: completed\ndata: {\"message\":{\"role\":\"assistant\",\"content\":\"Aither is an embeddable runtime.\"},\"model\":\"fake-model\",\"finish_reason\":\"stop\",\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":7,\"total_tokens\":12}}\n\n")
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestMetricsParsing(t *testing.T) {
	server := fakeService(t, "")
	metrics, result, err := New(server.URL, "").Metrics(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", result.StatusCode)
	}
	if metrics.TotalRequests != 16 || metrics.ErrorRequests != 1 {
		t.Fatalf("totals = %d/%d", metrics.TotalRequests, metrics.ErrorRequests)
	}
	if metrics.InFlight != 1 || metrics.RejectedBusy != 2 {
		t.Fatalf("gauge/busy = %d/%d", metrics.InFlight, metrics.RejectedBusy)
	}
	if len(metrics.Requests) != 3 || len(metrics.ChatOperations) != 2 {
		t.Fatalf("samples = %d/%d", len(metrics.Requests), len(metrics.ChatOperations))
	}
}

func TestMetricsAuthRejected(t *testing.T) {
	server := fakeService(t, "secret")
	_, result, err := New(server.URL, "wrong").Metrics(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", result.StatusCode)
	}
	code, _, ok := ParseError(result.Body)
	if !ok || code != "unauthorized" {
		t.Fatalf("error code = %q ok=%v", code, ok)
	}
}

func TestTokenRefusedOverPlainHTTPRemote(t *testing.T) {
	// A token must never cross plain http to a remote host; the
	// request fails before anything is sent, naming the rule and
	// never the token. The loopback httptest services above prove
	// the allowed http case, and https is covered by tokenurl.
	for _, baseURL := range []string{
		"http://service.example.com:8080",
		"http://192.0.2.10:8080",
	} {
		_, err := New(baseURL, "secret-token").Health(context.Background())
		if err == nil ||
			!strings.Contains(err.Error(), "refusing to send the bearer token") {
			t.Fatalf("Health(%q) error = %v", baseURL, err)
		}
		if strings.Contains(err.Error(), "secret-token") {
			t.Fatalf("error leaks the token: %v", err)
		}
	}
}

func TestChatStreamParsing(t *testing.T) {
	server := fakeService(t, "")
	var text strings.Builder
	var completed *ChatResponse
	err := New(server.URL, "").ChatStream(context.Background(), "What is Aither?", func(event StreamEvent) {
		switch event.Type {
		case "delta":
			text.WriteString(event.Content)
		case "completed":
			completed = event.Response
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if text.String() != "Aither is an embeddable runtime." {
		t.Fatalf("deltas = %q", text.String())
	}
	if completed == nil || completed.Model != "fake-model" || completed.Usage.TotalTokens != 12 {
		t.Fatalf("completed = %+v", completed)
	}
}

func TestScanSSEErrorEvent(t *testing.T) {
	stream := "event: error\ndata: {\"error\":{\"code\":\"provider_unavailable\",\"message\":\"Chat provider is unavailable\"}}\n\n"
	var got StreamEvent
	if err := ScanSSE(strings.NewReader(stream), func(event StreamEvent) { got = event }); err != nil {
		t.Fatal(err)
	}
	if got.Type != "error" || got.ErrCode != "provider_unavailable" {
		t.Fatalf("event = %+v", got)
	}
}

func TestScopedTokensAndPostJSON(t *testing.T) {
	seen := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get("Authorization")
		if r.URL.Path == "/v1/persistence/retry" {
			_, _ = w.Write([]byte(`{"stores":[]}`))
			return
		}
		if r.URL.Path == "/v1/documents/delete" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"insufficient_scope","message":"Bearer token does not carry the data scope"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	c := NewWithTokens(server.URL, Tokens{
		Token: "data-token", Observe: "observe-token", Admin: "admin-token",
	})
	if _, err := c.PostJSON(context.Background(),
		"/v1/persistence/retry", "admin", map[string]any{"force": true}); err != nil {
		t.Fatal(err)
	}
	if seen["/v1/persistence/retry"] != "Bearer admin-token" {
		t.Fatalf("admin authorization = %q", seen["/v1/persistence/retry"])
	}
	if _, err := c.GetScope(context.Background(), "/v1/persistence", "observe"); err != nil {
		t.Fatal(err)
	}
	if seen["/v1/persistence"] != "Bearer observe-token" {
		t.Fatalf("observe authorization = %q", seen["/v1/persistence"])
	}
	// Tools falls back to the data token when unset.
	if _, err := c.PostJSON(context.Background(),
		"/v1/agent/run", "tools", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if seen["/v1/agent/run"] != "Bearer data-token" {
		t.Fatalf("tools fallback authorization = %q", seen["/v1/agent/run"])
	}
	_, err := c.PostJSON(context.Background(),
		"/v1/documents/delete", "data", map[string]any{"ids": []string{"a"}})
	if err == nil || !strings.Contains(err.Error(), "insufficient_scope") {
		t.Fatalf("delete error = %v", err)
	}
}
