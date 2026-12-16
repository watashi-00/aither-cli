package doctor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/watashi-00/aither-cli/internal/client"
)

func service(t *testing.T, ready bool, token string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"ok"}`)
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if ready {
			fmt.Fprint(w, `{"status":"ready"}`)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"error":{"code":"provider_unavailable","message":"Chat provider is unavailable","request_id":"req-1"}}`)
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"code":"unauthorized","message":"missing bearer token"}}`)
			return
		}
		fmt.Fprint(w, "aither_http_in_flight 0\naither_http_rejected_busy_total 0\n")
	})
	mux.HandleFunc("/v1/chat/stream", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "event: completed\ndata: {\"message\":{\"role\":\"assistant\",\"content\":\"ok\"},\"model\":\"fake\",\"finish_reason\":\"stop\"}\n\n")
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestDoctorAllPass(t *testing.T) {
	server := service(t, true, "secret")
	report := Run(context.Background(), client.New(server.URL, "secret"), true, nil)
	if !report.OK {
		t.Fatalf("report not OK: %+v", report.Checks)
	}
	if len(report.Checks) != 6 {
		t.Fatalf("checks = %d", len(report.Checks))
	}
}

func TestDoctorAuthFailure(t *testing.T) {
	server := service(t, true, "secret")
	report := Run(context.Background(), client.New(server.URL, ""), false, nil)
	if report.OK {
		t.Fatal("report should fail without token")
	}
}

func TestDoctorReadinessWarns(t *testing.T) {
	server := service(t, false, "")
	report := Run(context.Background(), client.New(server.URL, ""), false, nil)
	if !report.OK {
		t.Fatalf("readiness warning must not fail doctor: %+v", report.Checks)
	}
	found := false
	for _, check := range report.Checks {
		if check.Name == "readiness" && check.State == Warn {
			found = true
		}
	}
	if !found {
		t.Fatal("readiness warn check missing")
	}
}

func TestDoctorUnreachable(t *testing.T) {
	report := Run(context.Background(), client.New("http://127.0.0.1:1", ""), false, nil)
	if report.OK {
		t.Fatal("unreachable service must fail")
	}
}
