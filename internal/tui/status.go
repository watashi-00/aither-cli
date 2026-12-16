// Package tui is the live status dashboard, uplink style: streamed
// state, a detail pane, and keyboard exit. Read-only polling only.
package tui

import (
	"context"
	"fmt"
	"net/http"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/render"
)

// FetchSnapshot observes health, readiness, and metrics once.
func FetchSnapshot(ctx context.Context, c *client.Client) render.Snapshot {
	snapshot := render.Snapshot{URL: c.BaseURL(), FetchedAt: time.Now()}
	health, err := c.Health(ctx)
	if err != nil {
		snapshot.Error = err.Error()
		return snapshot
	}
	snapshot.Healthy = health.StatusCode == http.StatusOK
	if ready, err := c.Ready(ctx); err == nil {
		snapshot.Ready = ready.StatusCode == http.StatusOK
		if !snapshot.Ready {
			_, message, _ := client.ParseError(ready.Body)
			snapshot.ReadyNote = message
		}
	}
	metrics, result, err := c.Metrics(ctx)
	switch {
	case err != nil:
		snapshot.Error = err.Error()
	case result.StatusCode != http.StatusOK:
		code, message, _ := client.ParseError(result.Body)
		snapshot.Error = fmt.Sprintf("/metrics HTTP %d %s: %s", result.StatusCode, code, message)
	default:
		snapshot.Metrics = metrics
	}
	return snapshot
}

type tickMsg time.Time
type snapshotMsg render.Snapshot

type model struct {
	client   *client.Client
	interval time.Duration
	snapshot render.Snapshot
	loaded   bool
	quitting bool
}

// NewModel builds the dashboard model.
func NewModel(c *client.Client, interval time.Duration) tea.Model {
	return model{client: c, interval: interval}
}

func (m model) fetch() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return snapshotMsg(FetchSnapshot(ctx, m.client))
	}
}

func (m model) tick() tea.Cmd {
	return tea.Tick(m.interval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Init starts the first fetch and the polling tick.
func (m model) Init() tea.Cmd {
	return tea.Batch(m.fetch(), m.tick())
}

// Update handles polling results and keys.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			m.quitting = true
			return m, tea.Quit
		case "r":
			return m, m.fetch()
		}
	case tickMsg:
		return m, tea.Batch(m.fetch(), m.tick())
	case snapshotMsg:
		m.snapshot = render.Snapshot(msg)
		m.loaded = true
	}
	return m, nil
}

// View renders one dashboard frame.
func (m model) View() string {
	if m.quitting {
		return ""
	}
	if !m.loaded {
		return render.Title("aither status") + "\n" + render.Muted("connecting to "+m.client.BaseURL()+" ...") + "\n"
	}
	frame := render.Box(render.SnapshotText(m.snapshot))
	footer := render.Muted(fmt.Sprintf("updated %s   r refresh   q quit",
		m.snapshot.FetchedAt.Format("15:04:05")))
	return frame + "\n" + footer + "\n"
}

// Run starts the interactive dashboard.
func Run(c *client.Client, interval time.Duration) error {
	_, err := tea.NewProgram(NewModel(c, interval)).Run()
	return err
}
