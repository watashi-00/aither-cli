package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/render"
)

func TestDashboardRendersFrame(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second)
	if !strings.Contains(m.View(), "connecting") {
		t.Fatalf("initial frame = %q", m.View())
	}
	snapshot := render.Snapshot{
		URL: "http://127.0.0.1:8080", Healthy: true, Ready: true,
		Metrics: &client.Metrics{
			TotalRequests: 16, InFlight: 1,
			Requests: []client.RouteCount{{Route: "/healthz", Status: 200, Count: 12}},
		},
		FetchedAt: time.Now(),
	}
	updated, _ := m.Update(snapshotMsg(snapshot))
	frame := updated.View()
	for _, want := range []string{"aither status", "healthy", "/healthz", "q quit"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("frame missing %q:\n%s", want, frame)
		}
	}
	quit, cmd := updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd == nil || quit.View() != "" {
		t.Fatal("q should quit the dashboard")
	}
}
