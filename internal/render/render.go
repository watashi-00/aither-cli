// Package render holds the shared terminal styles: flat dark
// surfaces on #121212 with the Kaelith purple accent, no gradients
// or glow.
package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/doctor"
)

// Accent is the Kaelith purple, the single strong color of the CLI.
// The site keeps its amber for now; the two surfaces diverge on
// purpose until the site follows.
const Accent = "#a855f7"

// Background is the flat page background behind every panel.
const Background = "#121212"

// Surface is the flat panel fill, one step above the background.
const Surface = "#16131d"

// Border is the resting panel border.
const Border = "#352b4d"

// Text is the primary foreground.
const Text = "#ece9f5"

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(Accent))
	passStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#22c55e"))
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#eab308"))
	failStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#ef4444"))
	mutedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#a79fc0"))
	borderStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(Border)).
			Background(lipgloss.Color(Surface)).Padding(0, 1)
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
	line := fmt.Sprintf("%s %-22s %s", mark, check.Name, check.Detail)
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

// AccentText renders text in the Kaelith purple accent.
func AccentText(text string) string { return titleStyle.Render(text) }

// Badge renders a status label as colored text. Selection and
// status never use a filled background in the harness.
func Badge(text, kind string) string {
	fg := "#a3a3a3"
	switch kind {
	case "pass":
		fg = "#22c55e"
	case "warn":
		fg = "#eab308"
	case "fail":
		fg = "#ef4444"
	case "accent":
		fg = Accent
	}
	return lipgloss.NewStyle().Bold(true).
		Foreground(lipgloss.Color(fg)).Render(text)
}

// Bold renders bold primary text.
func Bold(text string) string { return lipgloss.NewStyle().Bold(true).Render(text) }

// Dim renders barely-visible dotted grid text.
func Dim(text string) string {
	return lipgloss.NewStyle().Foreground(lipgloss.Color("#3f3f46")).Render(text)
}

// Pass renders text in the pass color.
func Pass(text string) string { return passStyle.Render(text) }

// Warn renders text in the warning color.
func Warn(text string) string { return warnStyle.Render(text) }

// Fail renders text in the failure color.
func Fail(text string) string { return failStyle.Render(text) }

// FillAfterReset reapplies a flat background after every ANSI
// reset inside content, so styled segments do not punch holes of
// terminal background through the fill.
func FillAfterReset(content, hex string) string {
	if lipgloss.ColorProfile() == termenv.Ascii || len(hex) != 7 {
		return content
	}
	var r, g, b int
	if _, err := fmt.Sscanf(hex[1:], "%02x%02x%02x", &r, &g, &b); err != nil {
		return content
	}
	bg := fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
	return bg + strings.ReplaceAll(content, "\x1b[0m", "\x1b[0m"+bg)
}

// SurfaceFill is FillAfterReset with the panel surface color.
func SurfaceFill(content string) string {
	return FillAfterReset(content, Surface)
}

// Panel renders a bordered panel at an exact outer size. The
// title row carries an accent dot and the title on the left and an
// optional action hint on the right; an empty title starts the
// content at the top, for detail panes that draw their own header.
func Panel(title, action, content string, width, height int, focused bool) string {
	if width < 10 {
		width = 10
	}
	if height < 4 {
		height = 4
	}
	border := Border
	if focused {
		border = "#4c3a75"
	}
	innerW := width - 6 // border plus two columns of padding a side
	var head string
	if title != "" {
		left := AccentText("●") + " " + lipgloss.NewStyle().Bold(true).
			Foreground(lipgloss.Color(Text)).Render(title)
		head = left
		if action != "" {
			right := AccentText(action)
			gap := innerW - lipgloss.Width(left) - lipgloss.Width(right)
			if gap >= 2 {
				head += strings.Repeat(" ", gap) + right
			}
		}
		head += "\n\n"
	}
	lines := strings.Split(head+content, "\n")
	if len(lines) > height-4 {
		lines = lines[:height-4]
	}
	for len(lines) < height-4 {
		lines = append(lines, "")
	}
	lines = append([]string{""}, append(lines, "")...)
	for i, line := range lines {
		if lipgloss.Width(line) > innerW {
			line = lipgloss.NewStyle().MaxWidth(innerW).Render(line)
		}
		if pad := innerW - lipgloss.Width(line); pad > 0 {
			line += strings.Repeat(" ", pad)
		}
		lines[i] = SurfaceFill(line)
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(border)).
		Background(lipgloss.Color(Surface)).
		Padding(0, 2).
		Width(width - 2).
		Height(height - 2).
		MaxWidth(width).
		MaxHeight(height).
		Render(strings.Join(lines, "\n"))
}

// PanelContentHeight is the number of content lines a panel of the
// given outer height can show below its title row.
func PanelContentHeight(height int, titled bool) int {
	n := height - 4
	if titled {
		n -= 2
	}
	if n < 1 {
		n = 1
	}
	return n
}

// Rule renders a full width dim purple divider.
func Rule(width int) string {
	return lipgloss.NewStyle().Foreground(lipgloss.Color("#3d2f5e")).
		Render(strings.Repeat("─", width))
}

// ItalicAccent renders the tagline at the top right.
func ItalicAccent(text string) string {
	return lipgloss.NewStyle().Italic(true).
		Foreground(lipgloss.Color(Accent)).Render(text)
}
