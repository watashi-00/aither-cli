package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/render"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
}

func onlineSnapshot() render.Snapshot {
	return render.Snapshot{
		URL: "http://127.0.0.1:8080", Healthy: true, Ready: true,
		PingMS: 58, PingOK: true,
		AuthKnown: true, AuthOK: true,
		Metrics: &client.Metrics{
			TotalRequests: 16, InFlight: 1,
			Requests: []client.RouteCount{
				{Route: "/healthz", Status: 200, Count: 12},
				{Route: "/v1/chat/stream", Status: 200, Count: 4},
			},
			ChatOperations: []client.ChatCount{
				{Route: "/v1/chat/stream", Result: "completed", Count: 4},
			},
		},
		FetchedAt: time.Now(),
	}
}

func TestHarnessOnlineFrame(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabOverview)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	updated, _ = updated.Update(snapshotMsg(onlineSnapshot()))
	frame := updated.View()
	for _, want := range []string{"█████╗", "Overview", "Doctor", "Metrics", "Chat",
		"online", "58 ms", "aither service", "•", "ISSUES", "tab next", "q quit", "aither dev"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("online frame missing %q:\n%s", want, frame)
		}
	}
}

func TestHarnessOfflineIsAState(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabOverview)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	offline := render.Snapshot{
		URL: "http://127.0.0.1:8080", FetchedAt: time.Now(),
		Error: `Get "http://127.0.0.1:8080/healthz": dial tcp 127.0.0.1:8080: connect: connection refused`,
	}
	updated, _ = updated.Update(snapshotMsg(offline))
	frame := updated.View()
	for _, want := range []string{"offline", "connection refused", "start the service",
		"⌁ offline"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("offline frame missing %q:\n%s", want, frame)
		}
	}
	updated, _ = updated.Update(key("down"))
	if frame := updated.View(); !strings.Contains(frame, "not run, service unreachable") {
		t.Fatalf("offline skip detail missing:\n%s", frame)
	}
	// r retries instead of exiting.
	_, cmd := updated.Update(key("r"))
	if cmd == nil {
		t.Fatal("r should trigger a reconnect fetch")
	}
}

func TestHarnessTabNavigation(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabOverview)
	updated, _ := m.Update(snapshotMsg(onlineSnapshot()))
	for _, want := range []string{"CHECKS", "ROUTES", "STREAM", "SERVICE"} {
		updated, _ = updated.Update(key("tab"))
		if frame := updated.View(); !strings.Contains(frame, want) {
			t.Fatalf("tab frame missing %q:\n%s", want, frame)
		}
	}
	updated, _ = updated.Update(key("3"))
	if frame := updated.View(); !strings.Contains(frame, "/v1/chat/stream") {
		t.Fatalf("metrics tab missing route:\n%s", frame)
	}
	updated, _ = updated.Update(key("down"))
	if frame := updated.View(); !strings.Contains(frame, "4 requests recorded") {
		t.Fatalf("metrics selection detail missing:\n%s", frame)
	}
	updated, _ = updated.Update(key("?"))
	if frame := updated.View(); !strings.Contains(frame, "never sends") {
		t.Fatalf("help overlay missing:\n%s", frame)
	}
	updated, _ = updated.Update(key("?"))
	_, cmd := updated.Update(key("q"))
	if cmd == nil {
		t.Fatal("q should quit")
	}
}

func TestHarnessDoctorRunsInsideTUI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			fmt.Fprint(w, `{"status":"ok"}`)
		case "/readyz":
			fmt.Fprint(w, `{"status":"ready"}`)
		case "/metrics":
			fmt.Fprint(w, "aither_http_requests_total{route=\"/healthz\",status=\"200\"} 3\n"+
				"aither_http_in_flight 1\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	m := NewModel(client.New(server.URL, ""), time.Second, "dev", TabDoctor)
	cmd := m.Init()
	if cmd == nil {
		t.Fatal("Init should start polling and doctor")
	}
	// Drive the doctor channel directly: startDoctor was invoked by Init
	// on a copy, so start it on the model we hold.
	mm := m.(model)
	doctorCmd := mm.startDoctor()
	current := tea.Model(mm)
	for i := 0; i < 10 && doctorCmd != nil; i++ {
		msg := doctorCmd()
		var next tea.Cmd
		current, next = current.Update(msg)
		doctorCmd = next
		if current.(model).doctorDone {
			break
		}
	}
	current, _ = current.Update(key("down"))
	current, _ = current.Update(key("down"))
	frame := current.View()
	for _, want := range []string{"service reachable", "providers ready", "press r to rerun"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("doctor frame missing %q:\n%s", want, frame)
		}
	}
}

func TestHarnessChatTypingAndStreaming(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabChat)
	updated, _ := m.Update(key("h"))
	updated, _ = updated.Update(key("i"))
	updated, _ = updated.Update(key("q")) // q types in chat, does not quit
	if frame := updated.View(); !strings.Contains(frame, "hiq▌") {
		t.Fatalf("chat input missing typed text:\n%s", frame)
	}
	updated, _ = updated.Update(chatEventMsg{event: client.StreamEvent{Type: "delta", Content: "hello "}})
	// No chat in flight: delta without lines is dropped, frame stays sane.
	_ = updated.View()
	updated, _ = updated.Update(key("tab"))
	if frame := updated.View(); !strings.Contains(frame, "SERVICE") {
		t.Fatalf("tab should leave chat:\n%s", frame)
	}
}

func TestPingWaveform(t *testing.T) {
	samples := []pingSample{{ms: 5, ok: true}, {ms: 6, ok: true}, {ms: 58, ok: true},
		{ms: 7, ok: true}, {ok: false}, {ms: 5, ok: true}}
	rows := pingWaveform(samples, 40, 5)
	if len(rows) != 5 {
		t.Fatalf("want 5 rows, got %d", len(rows))
	}
	joined := strings.Join(rows, "\n")
	if !strings.Contains(joined, "•") || !strings.Contains(joined, "·") {
		t.Fatalf("waveform missing trace or grid:\n%s", joined)
	}
	// The spike must reach the top row.
	if !strings.Contains(rows[0], "•") {
		t.Fatalf("spike should reach top row:\n%s", joined)
	}
	empty := pingWaveform(nil, 20, 3)
	if strings.Contains(strings.Join(empty, ""), "•") {
		t.Fatal("empty history must not draw a trace")
	}
}

func TestOverviewHasNoScoreOrGrade(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabOverview)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	updated, _ = updated.Update(snapshotMsg(onlineSnapshot()))
	frame := updated.View()
	for _, banned := range []string{"SCORE", "GRADE", "/100"} {
		if strings.Contains(frame, banned) {
			t.Fatalf("frame still contains %q:\n%s", banned, frame)
		}
	}
}
