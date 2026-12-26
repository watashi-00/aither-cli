package tokenurl

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckAllowsTLSAndLoopbackOnly(t *testing.T) {
	allowed := []string{
		"https://service.example.com:8080",
		"https://192.0.2.10",
		"http://127.0.0.1:8080",
		"http://127.5.0.9:8080",
		"http://localhost:8080",
		"http://LOCALHOST:8080",
		"http://[::1]:8080",
	}
	for _, rawURL := range allowed {
		if err := Check(rawURL); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", rawURL, err)
		}
	}
	refused := []string{
		"http://service.example.com:8080",
		"http://192.0.2.10:8080",
		"http://localhost.example.com:8080",
		"http://127.0.0.1.example.com:8080",
		"ftp://127.0.0.1",
		"service.example.com",
	}
	for _, rawURL := range refused {
		err := Check(rawURL)
		if err == nil {
			t.Errorf("Check(%q) = nil, want refusal", rawURL)
		} else if !strings.Contains(err.Error(), "refusing to send the bearer token") {
			t.Errorf("Check(%q) error = %q", rawURL, err)
		}
	}
}

func TestGuardRedirectsRefusesDowngradeWithToken(t *testing.T) {
	// Redirect to a remote plain-http host name; the guard must
	// refuse before any request to it is attempted.
	source := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r,
				"http://service.example.com/metrics",
				http.StatusFound)
		}))
	defer source.Close()

	request, err := http.NewRequest(http.MethodGet, source.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer secret")
	_, err = GuardRedirects(http.DefaultClient).Do(request)
	if err == nil || !strings.Contains(err.Error(), "refusing to follow redirect") {
		t.Fatalf("redirect error = %v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error leaks the token: %v", err)
	}

	// Without a token the same redirect is the caller's business;
	// only assert the guard itself does not refuse it by checking
	// a loopback redirect succeeds.
	loopback := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/start" {
				http.Redirect(w, r, "/done", http.StatusFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
	defer loopback.Close()
	response, err := GuardRedirects(http.DefaultClient).Get(loopback.URL + "/start")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
}
