// Package tokenurl decides where a bearer token may be sent: only
// over TLS, or to a loopback address over plain HTTP. A token sent
// over plain HTTP to any other host crosses the network in clear
// text, so callers refuse before the request leaves instead of
// silently dropping the credential or leaking it.
package tokenurl

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Allowed reports whether a bearer token may be sent to target:
// https to any host, http only to loopback (localhost, a loopback
// IP such as 127.0.0.1 or ::1). Every other scheme or host is not
// allowed.
func Allowed(target *url.URL) bool {
	if target == nil || target.Host == "" {
		return false
	}
	switch strings.ToLower(target.Scheme) {
	case "https":
		return true
	case "http":
		return IsLoopbackHost(target.Hostname())
	default:
		return false
	}
}

// IsLoopbackHost reports whether host names this machine: the
// localhost name or a loopback IP address.
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Check returns a clear error when a token must not be sent to
// rawURL. The error names the destination host and scheme, never
// the token.
func Check(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid service URL %q: %w", rawURL, err)
	}
	if Allowed(parsed) {
		return nil
	}
	return fmt.Errorf(
		"refusing to send the bearer token over %s to %s: use an https:// URL, or http only to a loopback address (localhost, 127.0.0.1, [::1])",
		parsed.Scheme, parsed.Host)
}

// GuardRedirects returns a copy of client whose redirect handling
// refuses a redirect that would carry the Authorization header to
// a destination a token must not reach, such as an https service
// redirecting to plain http on a remote host. The caller's own
// CheckRedirect, when set, still runs.
func GuardRedirects(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	guarded := *client
	previous := client.CheckRedirect
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && via[0].Header.Get("Authorization") != "" &&
			!Allowed(req.URL) {
			return fmt.Errorf(
				"refusing to follow redirect to %s://%s with the bearer token: use an https:// URL, or http only to a loopback address (localhost, 127.0.0.1, [::1])",
				req.URL.Scheme, req.URL.Host)
		}
		if previous != nil {
			return previous(req, via)
		}
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return nil
	}
	return &guarded
}
