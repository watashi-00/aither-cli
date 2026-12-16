// Package render holds the shared terminal styles: dark surfaces and
// the Aither amber accent, no gradients or glow.
package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/doctor"
)

// Amber is the Aither accent.
const Amber = "#f59e0b"

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(Amber))
	passStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#22c55e"))
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color(Amber))
	failStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#ef4444"))
	mutedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#a0a0a0"))
	borderStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#2a2a2a")).Padding(0, 1)
)

// SetColorEnabled toggles ANSI color output.
func SetColorEnabled(enabled bool) {
	if !enabled {
		lipgloss.SetColorProfile(0)
	}
}

// Title renders a section title.
func Title(text string) string { return titleStyle.Render(text) }

// Muted renders secondary text.
func Muted(text string) string { return mutedStyle.Render(text) }

// Box wraps content in a bordered panel.
func Box(content string) string { return borderStyle.Render(content) }

// CheckLine renders one doctor check.
func CheckLine(check doctor.Check) string {
	var mark string
	switch check.State {
	case doctor.Pass:
		mark = passStyle.Render("ok  ")
	case doctor.Warn:
		mark = warnStyle.Render("warn")
	case doctor.Fail:
		mark = failStyle.Render("fail")
	default:
		mark = mutedStyle.Render("skip")
	}
	line := fmt.Sprintf("%s %-18s %s", mark, check.Name, check.Detail)
	if check.Latency > 0 {
		line += mutedStyle.Render(fmt.Sprintf("  (%s)", check.Latency.Round(time.Millisecond)))
	}
	if check.Hint != "" && check.State != doctor.Pass {
		line += "\n     " + mutedStyle.Render("hint: "+check.Hint)
	}
	return line
}

// Snapshot is one status observation.
type Snapshot struct {
	URL       string          `json:"url"`
	Healthy   bool            `json:"healthy"`
	Ready     bool            `json:"ready"`
	ReadyNote string          `json:"ready_note,omitempty"`
	Metrics   *client.Metrics `json:"metrics,omitempty"`
	AuthKnown bool            `json:"auth_known,omitempty"`
	AuthOK    bool            `json:"auth_ok,omitempty"`
	AuthNote  string          `json:"auth_note,omitempty"`
	Error     string          `json:"error,omitempty"`
	PingMS    float64         `json:"ping_ms,omitempty"`
	PingOK    bool            `json:"ping_ok,omitempty"`
	FetchedAt time.Time       `json:"fetched_at"`
}

// SnapshotText renders a status snapshot as plain styled text.
func SnapshotText(s Snapshot) string {
	var b strings.Builder
	b.WriteString(Title("aither status") + "  " + Muted(s.URL) + "\n")
	health := failStyle.Render("down")
	if s.Healthy {
		health = passStyle.Render("healthy")
	}
	ready := warnStyle.Render("not ready")
	if s.Ready {
		ready = passStyle.Render("ready")
	}
	b.WriteString(fmt.Sprintf("service %s   providers %s", health, ready))
	if s.ReadyNote != "" {
		b.WriteString(Muted("  " + s.ReadyNote))
	}
	b.WriteString("\n")
	if s.Error != "" {
		b.WriteString(failStyle.Render(s.Error) + "\n")
		return b.String()
	}
	if s.Metrics == nil {
		return b.String()
	}
	m := s.Metrics
	b.WriteString(fmt.Sprintf("requests %d total, %d errors, %d in flight, %d busy rejections\n",
		m.TotalRequests, m.ErrorRequests, m.InFlight, m.RejectedBusy))
	if len(m.Requests) > 0 {
		b.WriteString("\n" + Muted("route                      status  count") + "\n")
		for _, route := range m.Requests {
			b.WriteString(fmt.Sprintf("%-26s %-7d %d\n", route.Route, route.Status, route.Count))
		}
	}
	if len(m.ChatOperations) > 0 {
		b.WriteString("\n" + Muted("chat route                 result  count") + "\n")
		for _, op := range m.ChatOperations {
			b.WriteString(fmt.Sprintf("%-26s %-7s %d\n", op.Route, op.Result, op.Count))
		}
	}
	return b.String()
}

// AmberText renders text in the Aither accent.
func AmberText(text string) string { return titleStyle.Render(text) }

// Bold renders bold primary text.
func Bold(text string) string { return lipgloss.NewStyle().Bold(true).Render(text) }

// Dim renders barely-visible dotted grid text.
func Dim(text string) string {
	return lipgloss.NewStyle().Foreground(lipgloss.Color("#2a2a2a")).Render(text)
}

// Pass renders text in the pass color.
func Pass(text string) string { return passStyle.Render(text) }

// Warn renders text in the warning color.
func Warn(text string) string { return warnStyle.Render(text) }

// Fail renders text in the failure color.
func Fail(text string) string { return failStyle.Render(text) }

// Panel renders a titled bordered panel at an exact outer size.
func Panel(title, content string, width, height int, focused bool) string {
	if width < 10 {
		width = 10
	}
	if height < 4 {
		height = 4
	}
	border := "#2a2a2a"
	if focused {
		border = Amber
	}
	head := mutedStyle.Render(strings.ToUpper(title))
	body := head + "\n" + content
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(border)).
		Padding(0, 1).
		Width(width - 2).
		Height(height - 2).
		MaxWidth(width).
		MaxHeight(height).
		Render(body)
}
