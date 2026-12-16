// Package tui is the uplink-style harness: banner, tabs, a navigable
// list pane and a detail pane, live polling, and an offline state that
// stays inside the interface. Read-only observation only.
package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/doctor"
	"github.com/watashi-00/aither-cli/internal/render"
)

// Tab identifies one harness tab.
type Tab int

const (
	TabOverview Tab = iota
	TabDoctor
	TabMetrics
	TabChat
)

var tabNames = []string{"Overview", "Doctor", "Metrics", "Chat"}

var bannerLines = []string{
	`█████╗ ██╗████████╗██╗  ██╗███████╗██████╗ `,
	`██╔══██╗██║╚══██╔══╝██║  ██║██╔════╝██╔══██╗`,
	`███████║██║   ██║   ███████║█████╗  ██████╔╝`,
	`██╔══██║██║   ██║   ██╔══██║██╔══╝  ██╔══██╗`,
	`██║  ██║██║   ██║   ██║  ██║███████╗██║  ██║`,
	`╚═╝  ╚═╝╚═╝   ╚═╝   ╚═╝  ╚═╝╚══════╝╚═╝  ╚═╝`,
}

type tickMsg time.Time
type snapshotMsg render.Snapshot

type doctorEventMsg struct {
	check *doctor.Check
	done  bool
}

type chatEventMsg struct {
	event client.StreamEvent
	err   error
	done  bool
}

type checkState struct {
	name    string
	state   string // pending, running, pass, warn, fail, skip
	detail  string
	hint    string
	latency time.Duration
}

type pingSample struct {
	ms float64
	ok bool
}

type chatLine struct {
	role string
	text string
}

type model struct {
	client   *client.Client
	interval time.Duration
	version  string

	width  int
	height int
	tab    Tab
	sel    [4]int
	help   bool
	quit   bool

	snapshot render.Snapshot
	loaded   bool
	pings    []pingSample

	checks       []checkState
	doctorRun    bool
	doctorDone   bool
	doctorEvents chan doctorEventMsg

	chatInput  string
	chatTyping bool
	chatLines  []chatLine
	chatBusy   bool
	chatEvents chan chatEventMsg
	chatMeta   string
}

// NewModel builds the harness model starting on the given tab.
func NewModel(c *client.Client, interval time.Duration, version string, start Tab) tea.Model {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	if version == "" {
		version = "dev"
	}
	m := model{
		client: c, interval: interval, version: version,
		width: 110, height: 36, tab: start,
	}
	m.resetChecks()
	return m
}

func (m *model) resetChecks() {
	names := []string{"service reachable", "health", "readiness", "auth", "metrics"}
	m.checks = make([]checkState, len(names))
	for i, name := range names {
		m.checks[i] = checkState{name: name, state: "pending", detail: "waiting"}
	}
	m.doctorDone = false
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

func (m *model) startDoctor() tea.Cmd {
	if m.doctorRun {
		return nil
	}
	m.resetChecks()
	m.doctorRun = true
	events := make(chan doctorEventMsg, 16)
	m.doctorEvents = events
	c := m.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		doctor.Run(ctx, c, false, func(check doctor.Check) {
			cp := check
			events <- doctorEventMsg{check: &cp}
		})
		events <- doctorEventMsg{done: true}
	}()
	return waitDoctor(events)
}

func waitDoctor(events chan doctorEventMsg) tea.Cmd {
	return func() tea.Msg { return <-events }
}

func (m *model) startChat(prompt string) tea.Cmd {
	m.chatBusy = true
	m.chatMeta = ""
	m.chatLines = append(m.chatLines,
		chatLine{role: "you", text: prompt},
		chatLine{role: "aither", text: ""})
	events := make(chan chatEventMsg, 64)
	m.chatEvents = events
	c := m.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		err := c.ChatStream(ctx, prompt, func(event client.StreamEvent) {
			events <- chatEventMsg{event: event}
		})
		events <- chatEventMsg{err: err, done: true}
	}()
	return waitChat(events)
}

func waitChat(events chan chatEventMsg) tea.Cmd {
	return func() tea.Msg { return <-events }
}

// Init starts polling and the first doctor run.
func (m model) Init() tea.Cmd {
	mm := m
	return tea.Batch(m.fetch(), m.tick(), mm.startDoctor())
}

func (m model) listLen() int {
	switch m.tab {
	case TabOverview:
		return len(m.overviewItems())
	case TabDoctor:
		return len(m.checks)
	case TabMetrics:
		if m.snapshot.Metrics == nil || len(m.snapshot.Metrics.Requests) == 0 {
			return 1
		}
		return len(m.snapshot.Metrics.Requests)
	default:
		return 1
	}
}

func (m *model) clampSel() {
	n := m.listLen()
	if m.sel[m.tab] >= n {
		m.sel[m.tab] = n - 1
	}
	if m.sel[m.tab] < 0 {
		m.sel[m.tab] = 0
	}
}

// Update handles polling, doctor and chat streams, and keys.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tickMsg:
		return m, tea.Batch(m.fetch(), m.tick())
	case snapshotMsg:
		m.snapshot = render.Snapshot(msg)
		m.loaded = true
		m.pings = append(m.pings, pingSample{ms: m.snapshot.PingMS, ok: m.snapshot.PingOK})
		if len(m.pings) > 120 {
			m.pings = m.pings[len(m.pings)-120:]
		}
		m.clampSel()
		return m, nil
	case doctorEventMsg:
		if msg.done {
			m.doctorRun = false
			m.doctorDone = true
			return m, nil
		}
		for i := range m.checks {
			if m.checks[i].name == msg.check.Name {
				m.checks[i] = checkState{
					name: msg.check.Name, state: string(msg.check.State),
					detail: msg.check.Detail, hint: msg.check.Hint,
					latency: msg.check.Latency,
				}
				if i+1 < len(m.checks) && m.checks[i+1].state == "pending" {
					m.checks[i+1].state = "running"
					m.checks[i+1].detail = "checking ..."
				}
				break
			}
		}
		return m, waitDoctor(m.doctorEvents)
	case chatEventMsg:
		if msg.done {
			m.chatBusy = false
			if msg.err != nil {
				m.chatMeta = "error: " + msg.err.Error()
			}
			return m, nil
		}
		switch msg.event.Type {
		case "delta":
			if len(m.chatLines) > 0 {
				m.chatLines[len(m.chatLines)-1].text += msg.event.Content
			}
		case "completed":
			if msg.event.Response != nil {
				m.chatMeta = fmt.Sprintf("model %s · finish %s",
					msg.event.Response.Model, msg.event.Response.FinishReason)
			}
		case "error":
			m.chatMeta = fmt.Sprintf("error %s: %s", msg.event.ErrCode, msg.event.ErrMsg)
		}
		return m, waitChat(m.chatEvents)
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		m.quit = true
		return m, tea.Quit
	}
	if m.help {
		if key == "?" || key == "esc" || key == "q" {
			m.help = false
		}
		return m, nil
	}
	// Chat tab has two modes. Navigation is the default on entering the
	// tab, so tab, shift+tab, arrows and 1-4 always switch tabs and q
	// quits; enter or i starts typing. While typing, keys go to the
	// prompt, enter sends and esc returns to navigation without leaving
	// the tab. Tab is never inserted into the prompt.
	if m.tab == TabChat && m.chatTyping {
		switch key {
		case "esc":
			m.chatTyping = false
			return m, nil
		case "tab", "shift+tab":
			return m, nil
		case "enter":
			prompt := strings.TrimSpace(m.chatInput)
			if prompt == "" || m.chatBusy {
				return m, nil
			}
			m.chatInput = ""
			return m, m.startChat(prompt)
		case "backspace":
			runes := []rune(m.chatInput)
			if len(runes) > 0 {
				m.chatInput = string(runes[:len(runes)-1])
			}
			return m, nil
		case "ctrl+u":
			m.chatInput = ""
			return m, nil
		default:
			if msg.Type == tea.KeyRunes || key == "space" {
				m.chatInput += string(msg.Runes)
				if key == "space" && len(msg.Runes) == 0 {
					m.chatInput += " "
				}
			}
			return m, nil
		}
	}
	if m.tab == TabChat && (key == "enter" || key == "i") {
		m.chatTyping = true
		return m, nil
	}
	switch key {
	case "q", "esc":
		m.quit = true
		return m, tea.Quit
	case "?":
		m.help = true
	case "tab", "right", "l":
		m.tab = Tab((int(m.tab) + 1) % len(tabNames))
		m.clampSel()
	case "shift+tab", "left", "h":
		m.tab = Tab((int(m.tab) + len(tabNames) - 1) % len(tabNames))
		m.clampSel()
	case "up", "k":
		m.sel[m.tab]--
		m.clampSel()
	case "down", "j":
		m.sel[m.tab]++
		m.clampSel()
	case "1", "2", "3", "4":
		m.tab = Tab(key[0] - '1')
		m.clampSel()
	case "r":
		if m.tab == TabDoctor {
			return m, tea.Batch(m.fetch(), m.startDoctor())
		}
		return m, m.fetch()
	}
	return m, nil
}

// --- derived state ---

func (m model) online() bool { return m.loaded && m.snapshot.Healthy }

// pingLabel is the current /healthz latency, or the offline state.
func (m model) pingLabel() string {
	if !m.loaded {
		return "ping ..."
	}
	if !m.snapshot.PingOK {
		return "offline"
	}
	return fmt.Sprintf("%.0f ms", m.snapshot.PingMS)
}

type item struct {
	name   string
	state  string
	detail string
	hint   string
}

func (m model) overviewItems() []item {
	s := m.snapshot
	if !m.loaded {
		return []item{{name: "service", state: "running", detail: "connecting to " + m.client.BaseURL()}}
	}
	if !s.Healthy {
		detail := s.Error
		if detail == "" {
			detail = "service did not answer /healthz"
		}
		return []item{
			{name: "service", state: "fail", detail: detail,
				hint: "start the service or pass --url; the default is http://127.0.0.1:8080"},
			{name: "health", state: "skip", detail: "not run, service unreachable"},
			{name: "readiness", state: "skip", detail: "not run, service unreachable"},
			{name: "auth", state: "skip", detail: "not run, service unreachable"},
			{name: "metrics", state: "skip", detail: "not run, service unreachable"},
		}
	}
	ready := item{name: "readiness", state: "pass", detail: "providers ready"}
	if !s.Ready {
		ready = item{name: "readiness", state: "warn", detail: s.ReadyNote,
			hint: "a configured provider is unavailable; check provider base URL, model, and credentials in the service config"}
	}
	auth := item{name: "auth", state: "pass", detail: "token accepted or not required"}
	if s.AuthKnown && !s.AuthOK {
		auth = item{name: "auth", state: "fail", detail: s.AuthNote,
			hint: "pass --token or set AITHER_TOKEN to the service bearer token"}
	}
	metrics := item{name: "metrics", state: "fail", detail: s.Error}
	if s.Metrics != nil {
		metrics = item{name: "metrics", state: "pass",
			detail: fmt.Sprintf("%d requests, %d errors, %d in flight, %d busy rejections",
				s.Metrics.TotalRequests, s.Metrics.ErrorRequests,
				s.Metrics.InFlight, s.Metrics.RejectedBusy)}
	}
	return []item{
		{name: "service", state: "pass", detail: "reachable at " + s.URL},
		{name: "health", state: "pass", detail: "runtime is RUNNING"},
		ready, auth, metrics,
	}
}

func (m model) issues() []string {
	var out []string
	for _, it := range m.overviewItems() {
		if it.state == "fail" || it.state == "warn" {
			out = append(out, it.name+": "+it.detail)
		}
	}
	return out
}

func mark(state string) string {
	switch state {
	case "pass":
		return render.Pass("✓")
	case "warn":
		return render.Warn("!")
	case "fail":
		return render.Fail("✗")
	case "running":
		return render.AmberText("◆")
	default:
		return render.Muted("·")
	}
}

func truncate(s string, width int) string {
	if width < 4 {
		width = 4
	}
	runes := []rune(s)
	if len(runes) <= width {
		return s
	}
	return string(runes[:width-1]) + "…"
}

func wrap(s string, width int) string {
	if width < 10 {
		width = 10
	}
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			lines = append(lines, "")
			continue
		}
		line := words[0]
		for _, w := range words[1:] {
			if len([]rune(line))+1+len([]rune(w)) > width {
				lines = append(lines, line)
				line = w
			} else {
				line += " " + w
			}
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// --- view ---

func (m model) View() string {
	if m.quit {
		return ""
	}
	w, h := m.width, m.height
	if w < 40 {
		w = 40
	}
	if h < 16 {
		h = 16
	}
	var b strings.Builder
	bannerH := 0
	if h >= 26 && w >= 56 {
		for _, line := range bannerLines {
			b.WriteString(render.AmberText(line) + "\n")
		}
		bannerH = len(bannerLines)
	} else {
		b.WriteString(render.AmberText("AITHER") + "\n")
		bannerH = 1
	}
	state := render.Fail("offline")
	if m.online() {
		state = render.Pass("online")
	} else if !m.loaded {
		state = render.Warn("connecting")
	}
	updated := "—"
	if m.loaded {
		updated = m.snapshot.FetchedAt.Format("15:04:05")
	}
	b.WriteString(render.Muted("service observability · health · readiness · metrics · chat") + "\n")
	context := fmt.Sprintf("%s · %s · updated %s", m.client.BaseURL(), state, updated)
	score := "⌁ " + m.pingLabel()
	gap := w - lipgloss.Width(context) - lipgloss.Width(score)
	if gap < 2 {
		gap = 2
	}
	b.WriteString(context + strings.Repeat(" ", gap) + render.AmberText(score) + "\n")
	b.WriteString(m.tabsLine() + "\n")

	panelH := h - bannerH - 6
	if panelH < 6 {
		panelH = 6
	}
	leftW := w * 38 / 100
	if leftW < 30 {
		leftW = 30
	}
	if leftW > w-30 {
		leftW = w - 30
	}
	rightW := w - leftW - 1

	if m.help {
		b.WriteString(render.Panel("help", m.helpText(rightW+leftW-6), w, panelH, true) + "\n")
	} else {
		leftTitle, left, rightTitle, right := m.panes(leftW-4, rightW-4, panelH-3)
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top,
			render.Panel(leftTitle, left, leftW, panelH, true),
			" ",
			render.Panel(rightTitle, right, rightW, panelH, false)) + "\n")
	}
	b.WriteString(m.footer() + "\n")
	return b.String()
}

func (m model) tabsLine() string {
	parts := make([]string, len(tabNames))
	for i, name := range tabNames {
		label := fmt.Sprintf(" %d %s ", i+1, name)
		if Tab(i) == m.tab {
			parts[i] = lipgloss.NewStyle().Bold(true).
				Foreground(lipgloss.Color("#121212")).
				Background(lipgloss.Color(render.Amber)).Render(label)
		} else {
			parts[i] = render.Muted(label)
		}
	}
	return strings.Join(parts, " ")
}

func (m model) footer() string {
	keys := "↑↓ move · tab next · r refresh · ? help · q quit"
	if m.tab == TabDoctor {
		keys = "↑↓ move · tab next · r rerun · ? help · q quit"
	}
	if m.tab == TabChat {
		if m.chatTyping {
			keys = "enter send · esc navigate · ctrl+c quit"
		} else {
			keys = "enter type · tab next · ? help · q quit"
		}
	}
	right := "aither " + m.version
	gap := m.width - lipgloss.Width(keys) - lipgloss.Width(right)
	if gap < 2 {
		gap = 2
	}
	return render.Muted(keys) + strings.Repeat(" ", gap) + render.Muted(right)
}

func (m model) helpText(width int) string {
	return wrap(`The harness observes a running Aither service. It never sends
configuration or admin requests.

Tabs: 1 Overview · 2 Doctor · 3 Metrics · 4 Chat
Move: up/down arrows or j/k · Switch tab: tab, shift+tab, left/right, h/l
Doctor: r reruns the checks · Overview/Metrics: r refreshes now
Chat: enter or i types a prompt, enter sends, esc navigates, tab switches tab
Quit: q (ctrl+c anywhere) · Help: ? toggles this overlay

Offline is a state, not an exit: start the service and the harness
reconnects on its own polling cycle.`, width)
}

func (m model) listPane(items []item, sel, width int) string {
	var lines []string
	for i, it := range items {
		name := truncate(it.name, width-6)
		line := fmt.Sprintf("%s %s", mark(it.state), name)
		if i == sel {
			line = lipgloss.NewStyle().Bold(true).
				Foreground(lipgloss.Color(render.Amber)).Render("▸ ") + line
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func (m model) panes(leftW, rightW, rows int) (string, string, string, string) {
	switch m.tab {
	case TabDoctor:
		items := make([]item, len(m.checks))
		for i, c := range m.checks {
			items[i] = item{name: c.name, state: c.state, detail: c.detail, hint: c.hint}
		}
		sel := m.sel[TabDoctor]
		right := m.itemDetail(items[sel], rightW)
		if m.doctorRun {
			right += "\n\n" + render.AmberText("running checks ...")
		} else if m.doctorDone {
			right += "\n\n" + render.Muted("press r to rerun")
		}
		return "checks", m.listPane(items, sel, leftW), "detail", right
	case TabMetrics:
		return m.metricsPanes(leftW, rightW, rows)
	case TabChat:
		return m.chatPanes(leftW, rightW, rows)
	default:
		items := m.overviewItems()
		sel := m.sel[TabOverview]
		return "service", m.listPane(items, sel, leftW), "overview", m.overviewDetail(items[sel], rightW)
	}
}

func (m model) itemDetail(it item, width int) string {
	var b strings.Builder
	b.WriteString(mark(it.state) + " " + render.Bold(it.name) + "  " + render.Muted(it.state) + "\n\n")
	b.WriteString(wrap(it.detail, width) + "\n")
	if it.hint != "" && it.state != "pass" {
		b.WriteString("\n" + render.Warn("hint: ") + wrap(it.hint, width-6) + "\n")
	}
	return b.String()
}

func (m model) overviewDetail(sel item, width int) string {
	var b strings.Builder
	b.WriteString(m.pingPanel(width) + "\n")
	if m.online() {
		b.WriteString(wrap("The service is up. Health, readiness, auth, and metrics are observed live; nothing is configured from here.", width) + "\n")
	} else if m.loaded {
		b.WriteString(wrap("The service is offline. Start it and this harness reconnects on its own; press r to retry now, or open Doctor for the full check list.", width) + "\n")
	} else {
		b.WriteString(wrap("Connecting to the service ...", width) + "\n")
	}
	issues := m.issues()
	b.WriteString("\n" + render.Muted("ISSUES") + "\n")
	if len(issues) == 0 {
		b.WriteString(render.Pass("✓") + " none\n")
	}
	for _, issue := range issues {
		b.WriteString(render.Warn("!") + " " + wrap(issue, width-2) + "\n")
	}
	b.WriteString("\n" + render.Muted("SELECTED") + "\n")
	b.WriteString(m.itemDetail(sel, width))
	return b.String()
}

// pingPanel renders the latency waveform card: dotted grid, dotted
// trace of recent /healthz latencies, name left and current ping right.
func (m model) pingPanel(width int) string {
	cols := width - 2
	if cols > 64 {
		cols = 64
	}
	if cols < 20 {
		cols = 20
	}
	var b strings.Builder
	for _, row := range pingWaveform(m.pings, cols, 5) {
		b.WriteString(row + "\n")
	}
	left := render.Bold("aither service")
	right := render.Pass("⌁ " + m.pingLabel())
	if !m.snapshot.PingOK && m.loaded {
		right = render.Fail("⌁ offline")
	}
	gap := cols - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		gap = 2
	}
	b.WriteString(left + strings.Repeat(" ", gap) + right + "\n")
	b.WriteString(render.Muted(truncate(m.client.BaseURL()+" · /healthz ping", cols)) + "\n")
	return b.String()
}

// pingWaveform draws samples as a dotted trace over a dotted grid.
// Offline samples leave a gap in the trace.
func pingWaveform(samples []pingSample, cols, rows int) []string {
	maxMS := 50.0
	for _, s := range samples {
		if s.ok && s.ms > maxMS {
			maxMS = s.ms
		}
	}
	// cell: 0 grid, 1 trace
	cells := make([][]int, rows)
	for r := range cells {
		cells[r] = make([]int, cols)
	}
	if len(samples) > 0 {
		prevRow := -1
		for x := 0; x < cols; x++ {
			// Map column to a fractional sample position, newest at right.
			pos := float64(len(samples)-1) - float64(cols-1-x)*float64(len(samples))/float64(cols)
			if pos < 0 {
				continue
			}
			i := int(pos)
			if i >= len(samples) {
				i = len(samples) - 1
			}
			if !samples[i].ok {
				prevRow = -1
				continue
			}
			// Nearest sample, no smoothing: a latency spike must
			// keep its real height in the trace.
			if pos-float64(i) > 0.5 && i+1 < len(samples) && samples[i+1].ok {
				i++
			}
			ms := samples[i].ms
			row := rows - 1 - int(ms/maxMS*float64(rows-1)+0.5)
			if row < 0 {
				row = 0
			}
			if row >= rows {
				row = rows - 1
			}
			cells[row][x] = 1
			// Connect steep jumps so spikes read as a trace, not dots.
			if prevRow >= 0 {
				lo, hi := prevRow, row
				if lo > hi {
					lo, hi = hi, lo
				}
				for r := lo; r <= hi; r++ {
					cells[r][x] = 1
				}
			}
			prevRow = row
		}
	}
	out := make([]string, rows)
	for r := 0; r < rows; r++ {
		var line strings.Builder
		for x := 0; x < cols; x++ {
			if cells[r][x] == 1 {
				line.WriteString(render.Pass("•"))
			} else if x%2 == 0 {
				line.WriteString(render.Dim("·"))
			} else {
				line.WriteString(" ")
			}
		}
		out[r] = line.String()
	}
	return out
}

func (m model) metricsPanes(leftW, rightW, rows int) (string, string, string, string) {
	metrics := m.snapshot.Metrics
	if !m.online() || metrics == nil {
		detail := "metrics unavailable while the service is offline"
		if m.snapshot.Error != "" {
			detail = m.snapshot.Error
		}
		items := []item{{name: "metrics", state: "fail", detail: detail,
			hint: "start the service or pass --url; polling reconnects automatically"}}
		return "routes", m.listPane(items, 0, leftW), "detail", m.itemDetail(items[0], rightW)
	}
	items := make([]item, 0, len(metrics.Requests))
	for _, r := range metrics.Requests {
		state := "pass"
		if r.Status >= 500 {
			state = "fail"
		} else if r.Status >= 400 {
			state = "warn"
		}
		items = append(items, item{
			name:  fmt.Sprintf("%s %d", r.Route, r.Status),
			state: state,
			detail: fmt.Sprintf("%d requests recorded for %s with status %d",
				r.Count, r.Route, r.Status),
		})
	}
	if len(items) == 0 {
		items = []item{{name: "no requests recorded", state: "skip",
			detail: "the service has not recorded any request yet"}}
	}
	sel := m.sel[TabMetrics]
	if sel >= len(items) {
		sel = len(items) - 1
	}
	var right strings.Builder
	right.WriteString(fmt.Sprintf("requests %d total · %d errors\nin flight %d · busy rejections %d\n\n",
		metrics.TotalRequests, metrics.ErrorRequests, metrics.InFlight, metrics.RejectedBusy))
	right.WriteString(m.itemDetail(items[sel], rightW))
	if len(metrics.ChatOperations) > 0 {
		right.WriteString("\n" + render.Muted("CHAT OPERATIONS") + "\n")
		for _, op := range metrics.ChatOperations {
			right.WriteString(fmt.Sprintf("%s %s  %d\n", op.Route, op.Result, op.Count))
		}
	}
	right.WriteString("\n" + render.Muted("auto-refresh on · r refresh now"))
	return "routes", m.listPane(items, sel, leftW), "metrics", right.String()
}

func (m model) chatPanes(leftW, rightW, rows int) (string, string, string, string) {
	left := render.Muted("streaming chat\nagainst\n/v1/chat/stream\n\nread-only:\nobserves the\nstream, never\nconfigures")
	if m.chatBusy {
		left += "\n\n" + render.AmberText("◆ streaming ...")
	}
	var lines []string
	for _, line := range m.chatLines {
		who := render.AmberText("you")
		if line.role == "aither" {
			who = render.Pass("aither")
		}
		text := line.text
		if text == "" && m.chatBusy {
			text = "…"
		}
		lines = append(lines, who+"  "+wrap(text, rightW-9))
	}
	if len(lines) == 0 {
		lines = append(lines, render.Muted("ask something; the answer streams here"))
	}
	transcript := strings.Join(lines, "\n\n")
	// Keep the tail that fits above the input line.
	tlines := strings.Split(transcript, "\n")
	maxLines := rows - 4
	if maxLines < 3 {
		maxLines = 3
	}
	if len(tlines) > maxLines {
		tlines = tlines[len(tlines)-maxLines:]
	}
	var right strings.Builder
	right.WriteString(strings.Join(tlines, "\n") + "\n")
	if m.chatMeta != "" {
		right.WriteString(render.Muted(m.chatMeta) + "\n")
	}
	right.WriteString("\n" + render.AmberText("› ") + m.chatInput + "▌")
	return "chat", left, "stream", right.String()
}

// Run starts the harness on the given tab.
func Run(c *client.Client, interval time.Duration, version string, start Tab) error {
	_, err := tea.NewProgram(NewModel(c, interval, version, start),
		tea.WithAltScreen()).Run()
	return err
}
