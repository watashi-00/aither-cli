// Package tui is the uplink-style development harness: banner, tabs,
// a navigable list pane and a detail pane, pull request devkits,
// extensions, service observation, and doctor checks. Service
// observation is read-only; local actions are explicit downloads and
// extension scaffolding.
package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/devkit"
	"github.com/watashi-00/aither-cli/internal/doctor"
	"github.com/watashi-00/aither-cli/internal/extension"
	"github.com/watashi-00/aither-cli/internal/render"
	"github.com/watashi-00/aither-cli/internal/scaffold"
)

// Tab identifies one harness tab.
type Tab int

const (
	TabDevkits Tab = iota
	TabExtensions
	TabService
	TabDoctor
)

var tabNames = []string{"Devkits", "Extensions", "Service", "Doctor"}

// ServiceView identifies one grouped service subview.
type ServiceView int

const (
	ServiceOverview ServiceView = iota
	ServiceMetrics
	ServiceChat
)

var serviceViewNames = []string{"Overview", "Metrics", "Chat"}

// bannerLines is a pixel grid rendered two cells per pixel, so
// the logo reads as solid blocks like the reference instead of an
// outlined figlet font.
var bannerLines = []string{
	`.###. .#. ##### #...# ##### ####.`,
	`#...# .#.   #   #...# #     #...#`,
	`##### .#.   #   ##### ####. ####.`,
	`#...# .#.   #   #...# #     #.#..`,
	`#...# .#.   #   #...# #     #..#.`,
	`#...# .#.   #   #...# ##### #...#`,
}

func renderBanner(scale int) []string {
	out := make([]string, len(bannerLines))
	for i, line := range bannerLines {
		var b strings.Builder
		for _, px := range line {
			if px == '#' {
				b.WriteString(lipgloss.NewStyle().
					Background(lipgloss.Color(render.Accent)).
					Render(strings.Repeat(" ", scale)))
			} else {
				b.WriteString(strings.Repeat(" ", scale))
			}
		}
		out[i] = strings.TrimRight(b.String(), " ")
	}
	return out
}

type tickMsg time.Time
type snapshotMsg render.Snapshot

type doctorEventMsg struct {
	check *doctor.Check
	done  bool
	// events is the channel this run reports on. It travels with the
	// message because Init starts the doctor on a copy of the model,
	// so the model Update holds never sees the channel startDoctor
	// stored; waiting on the model field would block on a nil
	// channel after the first check.
	events chan doctorEventMsg
}

type chatEventMsg struct {
	event client.StreamEvent
	err   error
	done  bool
}

type devkitListMsg struct {
	result devkit.Result
	err    error
}

type devkitDownloadMsg struct {
	results []devkit.DownloadResult
	err     error
}

type extensionListMsg struct {
	statuses []extension.Status
	errors   []string
}

type extensionScaffoldMsg struct {
	path string
	err  error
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

type devkitService interface {
	List(ctx context.Context, filter devkit.Filter) (devkit.Result, error)
	DownloadMany(ctx context.Context, entries []devkit.Entry, dir string, force bool) ([]devkit.DownloadResult, error)
}

// Options injects development data sources. Tests use fakes; the
// command uses GitHub Packages and the current directory.
type Options struct {
	Devkits           devkitService
	DownloadDir       string
	ExtensionDir      string
	LoadExtensions    func(dir string) ([]extension.Status, []string)
	ScaffoldExtension func(path string) error
}

type model struct {
	client   *client.Client
	interval time.Duration
	version  string
	options  Options

	width       int
	height      int
	tab         Tab
	serviceView ServiceView
	sel         [4]int
	serviceSel  [3]int
	help        bool
	quit        bool

	devkitResult     devkit.Result
	devkitLoaded     bool
	devkitLoading    bool
	devkitErr        error
	devkitFilter     string
	devkitFiltering  bool
	devkitFilterEdit string
	devkitStatus     string
	devkitBusy       bool
	downloads        map[string]devkit.DownloadResult

	extensions       []extension.Status
	extensionErrors  []string
	extensionsLoaded bool
	extensionStatus  string
	scaffoldTyping   bool
	scaffoldInput    string

	snapshot render.Snapshot
	loaded   bool
	pings    []pingSample

	checks     []checkState
	doctorRun  bool
	doctorDone bool

	chatInput  string
	chatTyping bool
	chatLines  []chatLine
	chatBusy   bool
	chatEvents chan chatEventMsg
	chatMeta   string
}

// NewModel builds the harness model starting on the given tab.
func NewModel(c *client.Client, interval time.Duration, version string, start Tab) tea.Model {
	return NewModelWithOptions(c, interval, version, start, Options{})
}

// NewModelWithOptions builds the harness with injectable development
// data sources.
func NewModelWithOptions(c *client.Client, interval time.Duration, version string, start Tab, options Options) tea.Model {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	if version == "" {
		version = "dev"
	}
	if options.Devkits == nil {
		options.Devkits = devkit.NewClient()
	}
	if options.DownloadDir == "" {
		options.DownloadDir = filepath.Join(".aither", "devkits")
	}
	if options.ExtensionDir == "" {
		options.ExtensionDir = "."
	}
	if options.LoadExtensions == nil {
		options.LoadExtensions = scanExtensions
	}
	if options.ScaffoldExtension == nil {
		options.ScaffoldExtension = func(path string) error {
			_, err := scaffold.WriteWithOptions(path, scaffold.NameFromPath(path), scaffold.DefaultOptions())
			return err
		}
	}
	m := model{
		client: c, interval: interval, version: version, options: options,
		width: 110, height: 36, tab: start,
		downloads: map[string]devkit.DownloadResult{},
	}
	m.resetChecks()
	return m
}

func scanExtensions(dir string) ([]extension.Status, []string) {
	paths := []string{dir}
	matches, _ := filepath.Glob(filepath.Join(dir, "extensions", "*", "manifest.lua"))
	for _, match := range matches {
		paths = append(paths, filepath.Dir(match))
	}
	seen := map[string]bool{}
	var statuses []extension.Status
	var errors []string
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		if err == nil {
			path = absolute
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		status, err := extension.CheckPath(path, extension.CurrentCompatibility)
		if err != nil {
			if path != dir && !strings.Contains(err.Error(), "no such file") {
				errors = append(errors, err.Error())
			}
			continue
		}
		statuses = append(statuses, status)
	}
	sort.Slice(statuses, func(i, j int) bool {
		return statuses[i].Manifest.Name < statuses[j].Manifest.Name
	})
	return statuses, errors
}

func (m *model) resetChecks() {
	names := []string{"git installed", "git identity", "gh installed", "gh auth", "packages access", "service reachable", "health", "readiness", "auth", "metrics"}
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
	c := m.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		doctor.RunAll(ctx, c, false, func(check doctor.Check) {
			cp := check
			events <- doctorEventMsg{check: &cp, events: events}
		})
		events <- doctorEventMsg{done: true, events: events}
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

func (m *model) loadDevkits() tea.Cmd {
	if m.devkitLoading {
		return nil
	}
	m.devkitLoading = true
	service := m.options.Devkits
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		result, err := service.List(ctx, devkit.Filter{State: "all", Limit: 100})
		return devkitListMsg{result: result, err: err}
	}
}

func (m model) loadExtensions() tea.Cmd {
	load := m.options.LoadExtensions
	dir := m.options.ExtensionDir
	return func() tea.Msg {
		statuses, errors := load(dir)
		return extensionListMsg{statuses: statuses, errors: errors}
	}
}

func (m *model) downloadDevkits(entries []devkit.Entry) tea.Cmd {
	if m.devkitBusy || len(entries) == 0 {
		return nil
	}
	m.devkitBusy = true
	m.devkitStatus = fmt.Sprintf("downloading %d devkit(s) with checksum verification ...", len(entries))
	service := m.options.Devkits
	dir := m.options.DownloadDir
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		results, err := service.DownloadMany(ctx, entries, dir, false)
		return devkitDownloadMsg{results: results, err: err}
	}
}

// Init starts development data loading, service polling, and doctor.
func (m model) Init() tea.Cmd {
	mm := m
	return tea.Batch(mm.loadDevkits(), m.loadExtensions(), m.fetch(), m.tick(), mm.startDoctor())
}

func (m model) filteredDevkits() []devkit.Entry {
	if m.devkitFilter == "" {
		return m.devkitResult.Entries
	}
	query := strings.ToLower(m.devkitFilter)
	var out []devkit.Entry
	for _, entry := range m.devkitResult.Entries {
		haystack := strings.ToLower(fmt.Sprintf("%d %s %s %s %s %s",
			entry.PRNumber, entry.ID, entry.Version, entry.Author, entry.PRTitle, entry.Commit))
		if strings.Contains(haystack, query) {
			out = append(out, entry)
		}
	}
	return out
}

func (m model) serviceChecks() []checkState {
	var out []checkState
	for _, check := range m.checks {
		switch check.name {
		case "service reachable", "health", "readiness", "auth", "metrics":
			out = append(out, check)
		}
	}
	return out
}

func (m model) listLen() int {
	switch m.tab {
	case TabDevkits:
		if n := len(m.filteredDevkits()); n > 0 {
			return n
		}
		return 1
	case TabExtensions:
		if n := len(m.extensions); n > 0 {
			return n
		}
		return 1
	case TabDoctor:
		return len(m.checks)
	case TabService:
		switch m.serviceView {
		case ServiceOverview:
			return len(m.serviceChecks())
		case ServiceMetrics:
			if m.snapshot.Metrics == nil || len(m.snapshot.Metrics.Requests) == 0 {
				return 1
			}
			return len(m.snapshot.Metrics.Requests)
		default:
			return 1
		}
	}
	return 1
}

func (m *model) clampSel() {
	n := m.listLen()
	if m.tab == TabService {
		if m.serviceSel[m.serviceView] >= n {
			m.serviceSel[m.serviceView] = n - 1
		}
		if m.serviceSel[m.serviceView] < 0 {
			m.serviceSel[m.serviceView] = 0
		}
		return
	}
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
	case devkitListMsg:
		m.devkitLoading = false
		m.devkitLoaded = true
		m.devkitErr = msg.err
		if msg.err == nil {
			m.devkitResult = msg.result
			m.devkitStatus = fmt.Sprintf("%d published devkit version(s)", len(msg.result.Entries))
		}
		m.clampSel()
		return m, nil
	case devkitDownloadMsg:
		m.devkitBusy = false
		for _, result := range msg.results {
			m.downloads[result.Entry.ID+"@"+result.Entry.Version] = result
		}
		if msg.err != nil {
			m.devkitStatus = "download failed: " + msg.err.Error()
		} else {
			m.devkitStatus = fmt.Sprintf("downloaded %d devkit(s), checksum verified", len(msg.results))
		}
		return m, nil
	case extensionListMsg:
		m.extensions = msg.statuses
		m.extensionErrors = msg.errors
		m.extensionsLoaded = true
		m.clampSel()
		return m, nil
	case extensionScaffoldMsg:
		if msg.err != nil {
			m.extensionStatus = "scaffold failed: " + msg.err.Error()
			return m, nil
		}
		m.extensionStatus = "created extension scaffold in " + msg.path
		return m, m.loadExtensions()
	case doctorEventMsg:
		if msg.done {
			m.doctorRun = false
			m.doctorDone = true
			return m, nil
		}
		m.doctorRun = true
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
		return m, waitDoctor(msg.events)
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

func typeInto(value string, msg tea.KeyMsg) (string, bool) {
	key := msg.String()
	switch key {
	case "backspace":
		runes := []rune(value)
		if len(runes) > 0 {
			value = string(runes[:len(runes)-1])
		}
		return value, true
	case "ctrl+u":
		return "", true
	default:
		if msg.Type == tea.KeyRunes || key == "space" {
			value += string(msg.Runes)
			if key == "space" && len(msg.Runes) == 0 {
				value += " "
			}
			return value, true
		}
	}
	return value, false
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
	if m.tab == TabDevkits && m.devkitFiltering {
		switch key {
		case "esc":
			m.devkitFiltering = false
		case "enter":
			m.devkitFilter = strings.TrimSpace(m.devkitFilterEdit)
			m.devkitFiltering = false
			m.sel[TabDevkits] = 0
			m.clampSel()
		default:
			m.devkitFilterEdit, _ = typeInto(m.devkitFilterEdit, msg)
		}
		return m, nil
	}
	if m.tab == TabExtensions && m.scaffoldTyping {
		switch key {
		case "esc":
			m.scaffoldTyping = false
		case "enter":
			path := strings.TrimSpace(m.scaffoldInput)
			if path == "" {
				return m, nil
			}
			m.scaffoldTyping = false
			m.scaffoldInput = ""
			scaffoldExtension := m.options.ScaffoldExtension
			return m, func() tea.Msg {
				return extensionScaffoldMsg{path: path, err: scaffoldExtension(path)}
			}
		default:
			m.scaffoldInput, _ = typeInto(m.scaffoldInput, msg)
		}
		return m, nil
	}
	// Service chat has two modes. Navigation is the default, so tab,
	// arrows, and 1-4 always move between main tabs. Enter or i starts
	// typing; enter sends and esc returns to navigation.
	if m.tab == TabService && m.serviceView == ServiceChat && m.chatTyping {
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
		default:
			m.chatInput, _ = typeInto(m.chatInput, msg)
			return m, nil
		}
	}
	if m.tab == TabService && m.serviceView == ServiceChat && (key == "enter" || key == "i") {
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
		if m.tab == TabService {
			m.serviceSel[m.serviceView]--
		} else {
			m.sel[m.tab]--
		}
		m.clampSel()
	case "down", "j":
		if m.tab == TabService {
			m.serviceSel[m.serviceView]++
		} else {
			m.sel[m.tab]++
		}
		m.clampSel()
	case "1", "2", "3", "4":
		m.tab = Tab(key[0] - '1')
		m.clampSel()
	case "o", "m", "c":
		if m.tab == TabService {
			m.serviceView = map[string]ServiceView{
				"o": ServiceOverview, "m": ServiceMetrics, "c": ServiceChat,
			}[key]
			m.clampSel()
		}
	case "/":
		if m.tab == TabDevkits {
			m.devkitFiltering = true
			m.devkitFilterEdit = m.devkitFilter
		}
	case "d", "enter":
		if m.tab == TabDevkits {
			entries := m.filteredDevkits()
			if len(entries) > 0 {
				return m, m.downloadDevkits([]devkit.Entry{entries[m.sel[TabDevkits]]})
			}
		}
	case "a":
		if m.tab == TabDevkits {
			entries := m.filteredDevkits()
			if len(entries) > 0 {
				selected := entries[m.sel[TabDevkits]]
				var all []devkit.Entry
				for _, entry := range m.devkitResult.Entries {
					if entry.PRNumber == selected.PRNumber && entry.Version == selected.Version {
						all = append(all, entry)
					}
				}
				return m, m.downloadDevkits(all)
			}
		}
	case "n":
		if m.tab == TabExtensions {
			m.scaffoldTyping = true
			m.scaffoldInput = ""
		}
	case "r":
		switch m.tab {
		case TabDevkits:
			return m, m.loadDevkits()
		case TabExtensions:
			return m, m.loadExtensions()
		case TabDoctor:
			return m, tea.Batch(m.fetch(), m.startDoctor())
		case TabService:
			if m.serviceView == ServiceOverview {
				return m, tea.Batch(m.fetch(), m.startDoctor())
			}
			return m, m.fetch()
		}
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
	mid    string // second list column, real state only
	title  string // wide middle list column
	state  string
	detail string
	hint   string
	meta   string // right-aligned list column, real state only
	meta2  string // far right list column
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
		return render.AccentText("◆")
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
	margin := 0
	if w >= 100 {
		margin = 2
	} else if w >= 60 {
		margin = 1
	}
	innerW := w - 2*margin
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

	var sections []string
	used := 0
	add := func(block string) {
		sections = append(sections, block)
		used += strings.Count(block, "\n") + 1
	}
	if h >= 30 {
		add(m.topBar(innerW))
		add(render.Rule(innerW))
	}
	if h >= 28 && innerW >= 40 {
		scale := 1
		if innerW >= 150 {
			scale = 2
		}
		add(strings.Join(renderBanner(scale), "\n"))
	} else {
		add(render.AccentText("AITHER"))
	}
	_, phrase := m.headerContext(state, updated)
	subtitle := render.Muted(truncate(
		"devkits  ·  extensions  ·  service  ·  doctor",
		innerW-lipgloss.Width(phrase)-2))
	right := render.ItalicAccent(phrase)
	gap := innerW - lipgloss.Width(subtitle) - lipgloss.Width(right)
	if gap < 2 {
		gap = 2
	}
	add(subtitle + strings.Repeat(" ", gap) + right)
	if h >= 36 {
		add("")
	}
	add(m.tabsBar(innerW, state, updated))
	if h >= 36 {
		add("")
	}
	// Footer is a divider plus one status line.
	panelH := h - used - 2
	if panelH < 6 {
		panelH = 6
	}
	leftW := innerW * 40 / 100
	if leftW < 28 {
		leftW = 28
	}
	if leftW > innerW-32 {
		leftW = innerW - 32
	}
	rightW := innerW - leftW - 2

	if m.help {
		add(render.Panel("Help", "? close", m.helpText(innerW-6), innerW, panelH, true))
	} else {
		leftTitle, leftAction, left, right := m.panes(
			leftW-6, rightW-6, render.PanelContentHeight(panelH, true),
			render.PanelContentHeight(panelH, false))
		left = m.pinListFooter(left, leftW-6, render.PanelContentHeight(panelH, true))
		add(lipgloss.JoinHorizontal(lipgloss.Top,
			render.Panel(leftTitle, leftAction, left, leftW, panelH, true),
			"  ",
			render.Panel("", "", right, rightW, panelH, false)))
	}
	add(render.Rule(innerW))
	add(m.footer(innerW))

	pad := strings.Repeat(" ", margin)
	lines := strings.Split(strings.Join(sections, "\n"), "\n")
	for i, line := range lines {
		lines[i] = pad + line
	}
	frame := strings.Join(lines, "\n")
	return lipgloss.NewStyle().
		Background(lipgloss.Color(render.Background)).
		Width(w).Height(h).MaxWidth(w).MaxHeight(h).
		Render(render.FillAfterReset(frame, render.Background))
}

// pinListFooter anchors a real count line at the bottom of the
// list panel so a short list still ends at the panel edge.
func (m model) pinListFooter(content string, width, rows int) string {
	var text string
	switch m.tab {
	case TabDevkits:
		text = m.devkitSummary()
	case TabExtensions:
		text = m.extensionSummary()
	case TabDoctor:
		pass := 0
		for _, check := range m.checks {
			if check.state == "pass" {
				pass++
			}
		}
		text = fmt.Sprintf("%d/%d checks pass", pass, len(m.checks))
	default:
		text = "ping " + m.pingLabel()
	}
	used := strings.Count(content, "\n") + 1
	pad := rows - used - 2
	if pad < 1 {
		return content
	}
	return content + strings.Repeat("\n", pad) + render.Rule(width) +
		"\n" + render.Muted(truncate(text, width))
}

// topBar is the thin strip above the banner: prompt mark on the
// left, clock and current context on the right.
func (m model) topBar(w int) string {
	left := render.AccentText(">_")
	label := "GitHub Packages"
	switch m.tab {
	case TabExtensions:
		label = "Extensions"
	case TabService:
		label = "Service"
	case TabDoctor:
		label = "Doctor"
	}
	right := render.Muted(time.Now().Format("Jan 2 15:04") + "  │  " + label)
	gap := w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		gap = 2
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m model) headerContext(state, updated string) (string, string) {
	switch m.tab {
	case TabDevkits:
		return "watashi-00/Aither", "unmerged PR code"
	case TabExtensions:
		return "compatibility " + fmt.Sprint(extension.CurrentCompatibility), "deprecated still loads"
	case TabDoctor:
		return "git · gh · packages", "r rerun"
	default:
		return m.client.BaseURL(), "⌁ " + m.pingLabel()
	}
}

var tabIcons = []string{"▦", "✦", "⌁", "✚"}

// tabBadge is the real count behind a tab, or empty when nothing is
// loaded yet. Counts come from loaded state only, never estimates.
func (m model) tabBadge(tab Tab) string {
	switch tab {
	case TabDevkits:
		if m.devkitLoaded && len(m.devkitResult.Entries) > 0 {
			return fmt.Sprint(len(m.devkitResult.Entries))
		}
	case TabExtensions:
		if m.extensionsLoaded && len(m.extensions) > 0 {
			return fmt.Sprint(len(m.extensions))
		}
	case TabDoctor:
		if m.doctorDone {
			pass := 0
			for _, check := range m.checks {
				if check.state == "pass" {
					pass++
				}
			}
			return fmt.Sprintf("%d/%d", pass, len(m.checks))
		}
	}
	return ""
}

// tabsBar is the rounded navigation bar: icon tabs with count
// badges on the left, the current context chip on the right. On
// short terminals it collapses to one line so panels keep room.
func (m model) tabsBar(w int, state, updated string) string {
	parts := make([]string, len(tabNames))
	for i, name := range tabNames {
		label := fmt.Sprintf("   %s  %s", tabIcons[i], name)
		if badge := m.tabBadge(Tab(i)); badge != "" {
			label += "  " + lipgloss.NewStyle().Bold(true).
				Foreground(lipgloss.Color(render.Background)).
				Background(lipgloss.Color(render.Accent)).
				Padding(0, 1).Render(badge)
		}
		label += "   "
		if Tab(i) == m.tab {
			parts[i] = lipgloss.NewStyle().Bold(true).
				Foreground(lipgloss.Color(render.Accent)).
				Background(lipgloss.Color(render.SurfaceRaised)).
				Render(render.FillAfterReset(label, render.SurfaceRaised))
		} else {
			parts[i] = render.Muted(label)
		}
	}
	line := strings.Join(parts, "   ")
	if lipgloss.Width(line) > w-4 {
		compact := make([]string, len(tabNames))
		for i, name := range tabNames {
			label := fmt.Sprintf(" %s %s ", tabIcons[i], name)
			if Tab(i) == m.tab {
				compact[i] = lipgloss.NewStyle().Bold(true).
					Foreground(lipgloss.Color(render.Accent)).
					Background(lipgloss.Color(render.SurfaceRaised)).
					Render(render.FillAfterReset(label, render.SurfaceRaised))
			} else {
				compact[i] = render.Muted(label)
			}
		}
		line = strings.Join(compact, " ")
	}
	context, _ := m.headerContext(state, updated)
	chipMax := w - 4 - lipgloss.Width(line) - 6
	if chipMax >= 8 {
		chipText := "▦ " + truncate(context, chipMax) + " ▾"
		chip := lipgloss.NewStyle().
			Foreground(lipgloss.Color(render.Text)).
			Background(lipgloss.Color(render.SurfaceRaised)).
			Padding(0, 1).
			Render(render.FillAfterReset(chipText, render.SurfaceRaised))
		gap := w - 4 - lipgloss.Width(line) - lipgloss.Width(chip)
		if gap >= 2 {
			line += strings.Repeat(" ", gap) + chip
		}
	}
	if m.height < 26 {
		return line
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(render.Border)).
		Background(lipgloss.Color(render.Surface)).
		Padding(0, 1).
		Width(w - 2).
		MaxWidth(w).
		Render(render.SurfaceFill(line))
}

func (m model) footer(w int) string {
	keys := "↑↓ move · tab next · r refresh · ? help · q quit"
	switch m.tab {
	case TabDevkits:
		if m.devkitFiltering {
			keys = "type filter · enter apply · esc cancel"
		} else {
			keys = "↑↓ move · / filter · d download · a download all · r refresh · q quit"
		}
	case TabExtensions:
		if m.scaffoldTyping {
			keys = "type path · enter create · esc cancel"
		} else {
			keys = "↑↓ move · n scaffold · r refresh · tab next · q quit"
		}
	case TabDoctor:
		keys = "↑↓ move · r rerun checks · tab next · ? help · q quit"
	case TabService:
		if m.serviceView == ServiceChat {
			if m.chatTyping {
				keys = "enter send · esc navigate · ctrl+c quit"
			} else {
				keys = "o overview · m metrics · c chat · enter type · tab next · q quit"
			}
		} else {
			keys = "o overview · m metrics · c chat · r refresh · tab next · q quit"
		}
	}
	if w < 150 {
		switch m.tab {
		case TabDevkits:
			keys = "↑↓ · / filter · d download · a all · r · q quit"
		case TabExtensions:
			keys = "↑↓ · n scaffold · r · tab · q quit"
		case TabDoctor:
			keys = "↑↓ · r rerun · tab · ? · q quit"
		case TabService:
			keys = "o · m · c · r · tab · q quit"
		}
	}
	status := render.Fail("●") + " " + render.Fail("service offline")
	if m.online() {
		label := "service online · " + m.pingLabel()
		if w < 90 {
			label = "online"
		}
		status = render.Pass("●") + " " + render.Pass(label)
	} else if !m.loaded {
		status = render.Warn("●") + " " + render.Warn("service connecting")
	}
	right := "aither " + m.version + "  ·  watashi-00"
	keys = truncate(keys, w-lipgloss.Width(status)-lipgloss.Width(right)-8)
	mid := render.Muted(keys)
	gap := w - lipgloss.Width(status) - lipgloss.Width(mid) - lipgloss.Width(right) - 4
	if gap < 2 {
		gap = 2
	}
	return status + "    " + mid +
		strings.Repeat(" ", gap) + render.Muted(right)
}

func (m model) helpText(width int) string {
	return wrap(`The development harness groups pull request devkits, extensions,
service observation, and environment checks.

Tabs: 1 Devkits · 2 Extensions · 3 Service · 4 Doctor
Move: up/down arrows or j/k · Switch tab: tab, shift+tab, left/right, h/l
Devkits: / filters by pull request, version, author, title, or commit.
d downloads the selected devkit and a downloads every devkit published
for the same pull request version. Checksums and embedded metadata are
verified before installation. Pull request devkits are unmerged code.
Extensions: n scaffolds a new extension. Deprecated compatibility
still loads; it is a warning, not a failure.
Service: o Overview · m Metrics · c Chat. Chat enter or i types,
enter sends, esc navigates.
Doctor: r reruns git, gh, Packages access, and service checks.
Quit: q (ctrl+c anywhere) · Help: ? toggles this overlay`, width)
}

// listPane renders dense rows in the reference columns: status
// mark, name, middle column, title, and right aligned meta. Rows
// get vertical breathing room when the panel can afford it, and
// the selected row is outlined when a full three line slot fits.
func (m model) listPane(items []item, sel, width, rows int) string {
	if rows < 1 {
		rows = len(items)
	}
	slot := 1
	if len(items)*3 <= rows {
		slot = 3
	} else if len(items)*2 <= rows {
		slot = 2
	}
	visible := rows / slot
	if visible < 1 {
		visible = 1
	}
	start := 0
	if sel >= visible {
		start = sel - visible + 1
	}
	if start+visible > len(items) {
		start = len(items) - visible
	}
	if start < 0 {
		start = 0
	}
	end := start + visible
	if end > len(items) {
		end = len(items)
	}

	nameW, midW, metaW, meta2W := 0, 0, 0, 0
	for _, it := range items {
		nameW = max(nameW, lipgloss.Width(it.name))
		midW = max(midW, lipgloss.Width(it.mid))
		metaW = max(metaW, lipgloss.Width(it.meta))
		meta2W = max(meta2W, lipgloss.Width(it.meta2))
	}
	nameW = min(max(nameW, 6), 26)
	midW = min(midW, 20)

	row := func(it item, contentW int) string {
		nW, mW, mtW, mt2W := nameW, midW, metaW, meta2W
		fixed := func() int {
			n := 2 + nW
			if mW > 0 {
				n += 2 + mW
			}
			if mtW > 0 {
				n += 2 + mtW
			}
			if mt2W > 0 {
				n += 2 + mt2W
			}
			return n
		}
		if fixed() > contentW {
			mt2W = 0
		}
		// The title column outranks the far right state column:
		// drop the state before letting the title vanish.
		if it.title != "" && contentW-fixed()-2 < 14 {
			mt2W = 0
		}
		if fixed() > contentW {
			mtW = 0
		}
		if fixed() > contentW && mW > 6 {
			mW = max(6, mW-(fixed()-contentW))
		}
		if fixed() > contentW {
			nW = max(6, nW-(fixed()-contentW))
		}
		line := mark(it.state) + " " +
			fmt.Sprintf("%-*s", nW, truncate(it.name, nW))
		if mW > 0 {
			line += "  " + fmt.Sprintf("%-*s", mW, truncate(it.mid, mW))
		}
		if titleW := contentW - fixed() - 2; titleW >= 10 && it.title != "" {
			line += "  " + render.Muted(fmt.Sprintf("%-*s", titleW, truncate(it.title, titleW)))
		} else if fixed() < contentW {
			line += strings.Repeat(" ", contentW-fixed())
		}
		if mtW > 0 {
			line += "  " + render.Muted(fmt.Sprintf("%*s", mtW, truncate(it.meta, mtW)))
		}
		if mt2W > 0 {
			line += "  " + render.Muted(fmt.Sprintf("%*s", mt2W, truncate(it.meta2, mt2W)))
		}
		return line
	}

	var lines []string
	for i := start; i < end; i++ {
		content := row(items[i], width-4)
		switch {
		case slot == 3 && i == sel:
			inner := " " + content
			pad := width - 2 - lipgloss.Width(inner)
			if pad < 0 {
				pad = 0
			}
			inner += strings.Repeat(" ", pad)
			tint := lipgloss.NewStyle().Bold(true).
				Foreground(lipgloss.Color(render.Text)).
				Background(lipgloss.Color(render.AccentTint))
			lines = append(lines,
				render.AccentText("╭"+strings.Repeat("─", width-2)+"╮"),
				render.AccentText("│")+tint.Render(render.FillAfterReset(inner, render.AccentTint))+render.AccentText("│"),
				render.AccentText("╰"+strings.Repeat("─", width-2)+"╯"))
		case slot == 3:
			lines = append(lines, "", "  "+content, "")
		case slot == 2 && i == sel:
			inner := " " + content
			pad := width - lipgloss.Width(inner)
			if pad < 0 {
				pad = 0
			}
			tint := lipgloss.NewStyle().Bold(true).
				Foreground(lipgloss.Color(render.Text)).
				Background(lipgloss.Color(render.AccentTint))
			lines = append(lines,
				tint.Render(render.FillAfterReset(inner+strings.Repeat(" ", pad), render.AccentTint)),
				tint.Render(render.FillAfterReset(strings.Repeat(" ", width), render.AccentTint)))
		case slot == 2:
			lines = append(lines, "  "+content, "")
		default:
			if i == sel {
				inner := " " + content
				pad := width - lipgloss.Width(inner)
				if pad < 0 {
					pad = 0
				}
				tint := lipgloss.NewStyle().Bold(true).
					Foreground(lipgloss.Color(render.Text)).
					Background(lipgloss.Color(render.AccentTint))
				lines = append(lines,
					tint.Render(render.FillAfterReset(inner+strings.Repeat(" ", pad), render.AccentTint)))
			} else {
				lines = append(lines, "  "+content)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// metaGrid renders icon, label and value triples in two columns
// when the pane is wide enough, one column otherwise. Rows get a
// blank line between them when the detail panel is tall.
func metaGrid(triples [][3]string, width int, spaced bool) string {
	single := width < 40
	labelW := 0
	for _, t := range triples {
		labelW = max(labelW, len(t[1]))
	}
	cell := func(t [3]string, cellW int) string {
		label := render.AccentText(t[0]) + " " +
			render.Muted(fmt.Sprintf("%-*s", labelW, t[1]))
		return label + "  " + truncate(t[2], cellW-labelW-4)
	}
	var rows []string
	if single {
		for _, t := range triples {
			rows = append(rows, cell(t, width))
		}
	} else {
		colW := (width - 2) / 2
		for i := 0; i < len(triples); i += 2 {
			line := cell(triples[i], colW)
			if i+1 < len(triples) {
				pad := colW + 2 - lipgloss.Width(line)
				if pad < 2 {
					pad = 2
				}
				line += strings.Repeat(" ", pad) + cell(triples[i+1], colW)
			}
			rows = append(rows, line)
		}
	}
	if spaced {
		return strings.Join(rows, "\n\n")
	}
	return strings.Join(rows, "\n")
}

// detailHeader is the reference detail title row: accent icon,
// bold title, status badge, and a right aligned meta note.
func detailHeader(icon, title, badge, kind, right string, width int) string {
	left := render.AccentText(icon) + " " + render.Bold(title)
	if badge != "" {
		left += "  " + render.Badge(badge, kind)
	}
	if right == "" {
		return left
	}
	rightStyled := render.Muted(right)
	gap := width - lipgloss.Width(left) - lipgloss.Width(rightStyled)
	if gap < 2 {
		return left
	}
	return left + strings.Repeat(" ", gap) + rightStyled
}

// sectionBox is the expandable section of the reference: a header
// row with actions on the right, then a bordered box of numbered
// lines. Lines arrive styled; numbering is muted.
func sectionBox(title, actions string, lines []string, width int, height ...int) string {
	head := render.AccentText("▼") + " " + render.Bold(title)
	if actions != "" {
		right := render.Muted(actions)
		gap := width - lipgloss.Width(head) - lipgloss.Width(right)
		if gap >= 2 {
			head += strings.Repeat(" ", gap) + right
		}
	}
	numbered := make([]string, len(lines))
	for i, line := range lines {
		numbered[i] = lipgloss.NewStyle().MaxWidth(width - 4).Render(
			render.Muted(fmt.Sprintf("%d", i+1)) + "  " +
				render.Muted("▸") + " " + line)
	}
	joiner := "\n"
	if len(height) > 0 && height[0] >= 28 && len(numbered) <= 10 {
		joiner = "\n\n"
	}
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(render.Border)).
		Background(lipgloss.Color(render.Surface)).
		Padding(0, 1).
		Width(width - 2).
		MaxWidth(width).
		Render(render.SurfaceFill(strings.Join(numbered, joiner)))
	return head + "\n" + box
}

// summaryBar is the strip pinned to the bottom of the detail
// panel: summary label, then real counts separated by dividers.
func summaryBar(items []string, width int) string {
	parts := []string{render.AccentText("▦") + " " + render.AccentText("Summary")}
	for _, item := range items {
		candidate := append(append([]string{}, parts...), item)
		if lipgloss.Width(strings.Join(candidate, "  │  ")) > width {
			break
		}
		parts = candidate
	}
	line := strings.Join(parts, render.Muted("  │  "))
	return render.Rule(width) + "\n" + line
}

// pinSummary pads content so the summary bar sits at the bottom
// of the detail panel, the way the reference anchors it.
func pinSummary(content, summary string, height int) string {
	if summary == "" {
		return content
	}
	summaryLines := strings.Count(summary, "\n") + 1
	lines := strings.Split(content, "\n")
	if len(lines)+summaryLines > height {
		keep := height - summaryLines
		if keep < 1 {
			keep = 1
		}
		lines = lines[:keep]
		content = strings.Join(lines, "\n")
	}
	pad := height - len(lines) - summaryLines
	if pad < 0 {
		pad = 0
	}
	return content + strings.Repeat("\n", pad+1) + summary
}

// relativeTime renders a real timestamp the way the reference
// list does: 2m ago, 1h ago, 1d ago. Zero time renders empty.
func relativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func (m model) panes(leftW, rightW, leftRows, rightH int) (string, string, string, string) {
	switch m.tab {
	case TabDevkits:
		return m.devkitPanes(leftW, rightW, leftRows, rightH)
	case TabExtensions:
		return m.extensionPanes(leftW, rightW, leftRows, rightH)
	case TabDoctor:
		items := make([]item, len(m.checks))
		for i, c := range m.checks {
			items[i] = item{name: c.name, title: c.detail, state: c.state,
				detail: c.detail, hint: c.hint, meta: c.state}
		}
		sel := m.sel[TabDoctor]
		if sel >= len(items) {
			sel = len(items) - 1
		}
		return "Checks", "r rerun", m.listPane(items, sel, leftW, leftRows),
			m.doctorDetail(items[sel], rightW, rightH)
	case TabService:
		switch m.serviceView {
		case ServiceMetrics:
			return m.metricsPanes(leftW, rightW, leftRows, rightH)
		case ServiceChat:
			return m.chatPanes(leftW, rightW, leftRows, rightH)
		default:
			checks := m.serviceChecks()
			items := make([]item, len(checks))
			for i, c := range checks {
				items[i] = item{name: c.name, title: c.detail, state: c.state,
					detail: c.detail, hint: c.hint, meta: c.state}
			}
			sel := m.serviceSel[ServiceOverview]
			if sel >= len(items) {
				sel = len(items) - 1
			}
			return "Service checks", "o · m · c", m.listPane(items, sel, leftW, leftRows),
				m.overviewDetail(items[sel], rightW, rightH)
		}
	}
	return "", "", "", ""
}

func (m model) devkitPanes(leftW, rightW, rows, rightH int) (string, string, string, string) {
	action := "/ filter"
	if m.devkitFilter != "" {
		action = "filter: " + m.devkitFilter
	}
	entries := m.filteredDevkits()
	if len(entries) == 0 {
		state := "running"
		detail := "loading pull requests and GitHub Packages ..."
		hint := ""
		if m.devkitErr != nil {
			state = "fail"
			detail = m.devkitErr.Error()
			hint = "configure gh with read:packages, then press r"
		} else if m.devkitLoaded {
			state = "warn"
			detail = "no pull request devkits match"
			hint = "clear the filter with / or wait for the publisher workflow"
		}
		items := []item{{name: "devkits", title: detail, state: state, detail: detail, hint: hint}}
		return "Pull request devkits", action, m.listPane(items, 0, leftW, rows),
			m.devkitEmptyDetail(items[0], rightW, rightH)
	}
	items := make([]item, len(entries))
	for i, entry := range entries {
		state := "pass"
		if !entry.Current {
			state = "warn"
		}
		meta2 := entry.PRState
		if entry.Current {
			meta2 = "current"
		}
		items[i] = item{
			name:   fmt.Sprintf("#%d", entry.PRNumber),
			mid:    entry.ID,
			title:  entry.PRTitle,
			state:  state,
			detail: entry.Version,
			meta:   relativeTime(entry.PublishedAt),
			meta2:  meta2,
		}
	}
	sel := m.sel[TabDevkits]
	if sel >= len(entries) {
		sel = len(entries) - 1
	}
	return "Pull request devkits", action, m.listPane(items, sel, leftW, rows),
		m.devkitDetail(entries[sel], rightW, rightH)
}

func platformSuffix(entry devkit.Entry) string {
	if entry.Platform == "" {
		return ""
	}
	return "  ·  " + entry.Platform
}

func (m model) devkitSummary() string {
	warnings := len(m.devkitResult.Warnings)
	return fmt.Sprintf("%d published  │  %d warning(s)", len(m.devkitResult.Entries), warnings)
}

func (m model) devkitEmptyDetail(it item, width, height int) string {
	var b strings.Builder
	b.WriteString(detailHeader("▦", "Devkits", it.state, badgeKind(it.state), "", width) + "\n\n")
	b.WriteString(wrap(it.detail, width) + "\n")
	if it.hint != "" {
		b.WriteString("\n" + render.Warn("hint: ") + wrap(it.hint, width-6) + "\n")
	}
	if m.devkitFilter != "" {
		b.WriteString("\nfilter: " + m.devkitFilter + "\n")
	}
	lines := []string{}
	for _, warning := range m.devkitResult.Warnings {
		lines = append(lines, render.Warn("warning: ")+truncate(warning, width-22))
	}
	if m.devkitStatus != "" {
		lines = append(lines, truncate(m.devkitStatus, width-8))
	}
	if len(lines) == 0 {
		lines = append(lines, render.Muted("nothing published yet"))
	}
	b.WriteString("\n" + sectionBox("Packages", "r refresh", lines, width, height))
	return pinSummary(b.String(), summaryBar([]string{m.devkitSummary()}, width), height)
}

func (m model) devkitDetail(entry devkit.Entry, width, height int) string {
	var b strings.Builder
	right := ""
	if ago := relativeTime(entry.PublishedAt); ago != "" {
		right = "◷ " + ago
	}
	b.WriteString(detailHeader("▦", fmt.Sprintf("PR #%d · %s", entry.PRNumber, entry.ID),
		"unmerged code", "warn", right, width) + "\n")
	if entry.PRTitle != "" {
		b.WriteString(truncate(entry.PRTitle, width) + "\n")
	}
	triples := [][3]string{
		{"◉", "Author", entry.Author}, {"●", "State", entry.PRState},
		{"▦", "Version", entry.Version}, {"#", "Commit", entry.Commit},
	}
	if entry.HeadCommit != "" {
		triples = append(triples, [3]string{"→", "Head", truncate(entry.HeadCommit, 24)})
	}
	current := "no, superseded"
	if entry.Current {
		current = "yes"
	}
	triples = append(triples, [3]string{"✓", "Current", current})
	b.WriteString("\n" + metaGrid(triples, width, height >= 24) + "\n\n")

	lines := []string{
		"package " + render.Bold(truncate(entry.PackageName, width-18)),
		"version " + entry.Version + "  ·  base " + entry.BaseVersion,
		"kind " + entry.Kind + "  ·  " + entry.PackageType + platformSuffix(entry),
		"author " + entry.Author + "  ·  commit " + entry.Commit,
	}
	if entry.Integrity != "" {
		lines = append(lines, "integrity "+truncate(entry.Integrity, width-20))
	}
	if entry.ChecksumSHA256 != "" {
		lines = append(lines, "sha256 "+truncate(entry.ChecksumSHA256, width-16))
	}
	if download, ok := m.downloads[entry.ID+"@"+entry.Version]; ok {
		lines = append(lines, render.Pass("downloaded")+" "+truncate(download.Path, width-20))
		lines = append(lines, "sha256 "+truncate(download.ChecksumSHA256, width-16))
	} else {
		lines = append(lines, render.Muted("checksum verified before installation"))
	}
	for _, warning := range m.devkitResult.Warnings {
		lines = append(lines, render.Warn("warning: ")+truncate(warning, width-22))
	}
	if m.devkitFiltering {
		lines = append(lines, "filter › "+m.devkitFilterEdit+"▌")
	} else if m.devkitFilter != "" {
		lines = append(lines, "filter: "+m.devkitFilter)
	}
	if m.devkitStatus != "" {
		lines = append(lines, truncate(m.devkitStatus, width-8))
	}
	b.WriteString(sectionBox("Package", "d download   a download all", lines, width, height))
	return pinSummary(b.String(), summaryBar([]string{
		m.devkitSummary(),
		fmt.Sprintf("PR #%d %s", entry.PRNumber, entry.PRState),
	}, width), height)
}

func (m model) extensionPanes(leftW, rightW, rows, rightH int) (string, string, string, string) {
	if len(m.extensions) == 0 {
		state := "warn"
		detail := "no extension manifest found in this directory or extensions/"
		if !m.extensionsLoaded {
			state = "running"
			detail = "scanning extension manifests ..."
		}
		items := []item{{name: "extensions", title: detail, state: state, detail: detail,
			hint: "press n to scaffold one"}}
		return "Extensions", "n scaffold", m.listPane(items, 0, leftW, rows),
			m.extensionEmptyDetail(items[0], rightW, rightH)
	}
	items := make([]item, len(m.extensions))
	for i, status := range m.extensions {
		state, meta2 := "pass", "current"
		if status.Deprecated {
			state, meta2 = "warn", "deprecated"
		}
		if !status.Supported {
			state, meta2 = "fail", "unsupported"
		}
		items[i] = item{name: status.Manifest.Name, mid: "v" + status.Manifest.Version,
			title: status.Manifest.Path, state: state,
			detail: status.Manifest.Version, meta2: meta2}
	}
	sel := m.sel[TabExtensions]
	if sel >= len(m.extensions) {
		sel = len(m.extensions) - 1
	}
	return "Extensions", "n scaffold", m.listPane(items, sel, leftW, rows),
		m.extensionDetail(m.extensions[sel], rightW, rightH)
}

func (m model) extensionSummary() string {
	deprecated := 0
	for _, status := range m.extensions {
		if status.Deprecated {
			deprecated++
		}
	}
	return fmt.Sprintf("%d extension(s)  │  %d deprecated  │  compatibility %d",
		len(m.extensions), deprecated, extension.CurrentCompatibility)
}

func (m model) extensionEmptyDetail(it item, width, height int) string {
	var b strings.Builder
	b.WriteString(detailHeader("✦", "Extensions", it.state, badgeKind(it.state), "", width) + "\n\n")
	b.WriteString(wrap(it.detail, width) + "\n\n")
	b.WriteString(wrap("Manifests declare the extension version, the Aither version it was created or updated against, and the compatibility contract. Deprecated compatibility still loads.", width) + "\n")
	lines := []string{render.Muted("press n to scaffold an extension")}
	if m.scaffoldTyping {
		lines = append(lines, "path › "+m.scaffoldInput+"▌")
	}
	if m.extensionStatus != "" {
		lines = append(lines, truncate(m.extensionStatus, width-8))
	}
	for _, err := range m.extensionErrors {
		lines = append(lines, render.Fail("error: ")+truncate(err, width-14))
	}
	b.WriteString("\n" + sectionBox("Manifest", "n scaffold   r rescan", lines, width, height))
	return pinSummary(b.String(), summaryBar([]string{m.extensionSummary()}, width), height)
}

func (m model) extensionDetail(status extension.Status, width, height int) string {
	state := "current"
	if status.Deprecated {
		state = "deprecated, still supported"
	}
	if !status.Supported {
		state = "unsupported"
	}
	kind, badge := "pass", "current"
	if status.Deprecated {
		kind, badge = "warn", "deprecated"
	}
	if !status.Supported {
		kind, badge = "fail", "unsupported"
	}
	var b strings.Builder
	b.WriteString(detailHeader("✦", status.Manifest.Name, badge, kind,
		"v"+status.Manifest.Version, width) + "\n")
	b.WriteString(truncate(status.Manifest.Path, width) + "\n\n")
	b.WriteString(metaGrid([][3]string{
		{"▦", "Extension", status.Manifest.Version},
		{"▦", "Aither version", status.Manifest.AitherVersion},
		{"●", "Compatibility", fmt.Sprint(status.Manifest.Compatibility)},
		{"●", "Runtime", fmt.Sprint(status.RuntimeCompatibility)},
		{"→", "Entrypoint", status.Manifest.Entrypoint},
		{"✓", "State", state},
	}, width, height >= 24) + "\n\n")
	lines := []string{
		"manifest " + truncate(status.Manifest.Path, width-18),
		"extension version " + status.Manifest.Version +
			"  ·  Aither " + status.Manifest.AitherVersion,
		"compatibility " + fmt.Sprint(status.Manifest.Compatibility) +
			" against runtime " + fmt.Sprint(status.RuntimeCompatibility),
		"entrypoint " + status.Manifest.Entrypoint + "  ·  " + state,
	}
	for _, warning := range status.Warnings {
		lines = append(lines, render.Warn("warning: ")+truncate(warning, width-22))
	}
	if m.scaffoldTyping {
		lines = append(lines, "path › "+m.scaffoldInput+"▌")
	}
	if m.extensionStatus != "" {
		lines = append(lines, truncate(m.extensionStatus, width-8))
	}
	b.WriteString(sectionBox("Manifest", "n scaffold   r rescan", lines, width, height))
	return pinSummary(b.String(), summaryBar([]string{m.extensionSummary()}, width), height)
}

// shortenIssue keeps the actionable tail of a long dial error,
// shortenIssue keeps the actionable tail of a long dial error,
// which truncation from the left would otherwise hide.
func shortenIssue(issue string) string {
	if i := strings.LastIndex(issue, ": "); i >= 0 && len(issue) > 72 {
		return issue[:strings.Index(issue, ":")+1] + " " + issue[i+2:]
	}
	return issue
}

func badgeKind(state string) string {
	switch state {
	case "pass", "warn", "fail":
		return state
	case "running":
		return "accent"
	default:
		return "muted"
	}
}

func (m model) doctorDetail(sel item, width, height int) string {
	pass, warn, fail := 0, 0, 0
	for _, check := range m.checks {
		switch check.state {
		case "pass":
			pass++
		case "warn":
			warn++
		case "fail":
			fail++
		}
	}
	kind, badge := "pass", "ready"
	if fail > 0 {
		kind, badge = "fail", "failing checks"
	} else if warn > 0 {
		kind, badge = "warn", "warnings"
	}
	if m.doctorRun {
		kind, badge = "accent", "running"
	}
	var b strings.Builder
	b.WriteString(detailHeader("✚", "Doctor", badge, kind,
		fmt.Sprintf("%d/%d pass", pass, len(m.checks)), width) + "\n")
	b.WriteString(truncate("git, gh, Packages access, and service prerequisites", width) + "\n\n")
	latency := "—"
	for _, check := range m.checks {
		if check.name == sel.name && check.latency > 0 {
			latency = check.latency.Round(time.Millisecond).String()
		}
	}
	b.WriteString(metaGrid([][3]string{
		{"●", "Selected", sel.name},
		{"✓", "State", sel.state},
		{"◷", "Latency", latency},
		{"▦", "Checks", fmt.Sprint(len(m.checks))},
	}, width, height >= 24) + "\n\n")
	lines := []string{}
	for _, check := range m.checks {
		lines = append(lines, mark(check.state)+" "+check.name+"  "+
			render.Muted(truncate(check.detail, width-30)))
	}
	if sel.hint != "" && sel.state != "pass" {
		lines = append(lines, render.Warn("hint: ")+truncate(sel.hint, width-16))
	}
	if m.doctorRun {
		lines = append(lines, render.AccentText("running checks ..."))
	} else if m.doctorDone {
		lines = append(lines, render.Muted("press r to rerun"))
	}
	b.WriteString(sectionBox("Selected check", "r rerun", lines, width))
	return pinSummary(b.String(), summaryBar([]string{
		fmt.Sprintf("%d pass", pass), fmt.Sprintf("%d warn", warn),
		fmt.Sprintf("%d fail", fail),
	}, width), height)
}

func (m model) overviewDetail(sel item, width, height int) string {
	kind, badge := "fail", "offline"
	if m.online() {
		kind, badge = "pass", "online"
	} else if !m.loaded {
		kind, badge = "warn", "connecting"
	}
	var b strings.Builder
	b.WriteString(detailHeader("⌁", "aither service", badge, kind,
		"◷ "+m.pingLabel(), width) + "\n")
	b.WriteString(truncate(m.client.BaseURL()+" · /healthz ping", width) + "\n\n")
	states := map[string]string{}
	for _, check := range m.serviceChecks() {
		states[check.name] = check.state
	}
	for _, it := range m.overviewItems() {
		if it.state != "skip" || states[it.name] == "" {
			states[it.name] = it.state
		}
	}
	if height >= 20 {
		b.WriteString(metaGrid([][3]string{
			{"●", "Health", states["health"]},
			{"✓", "Readiness", states["readiness"]},
			{"◉", "Auth", states["auth"]},
			{"▦", "Metrics", states["metrics"]},
		}, width, height >= 26) + "\n\n")
	}
	lines := []string{}
	if m.online() {
		lines = append(lines, render.Pass("✓")+" service is up, observed live")
	} else if m.loaded {
		lines = append(lines, render.Fail("✗")+" service is offline, reconnects on its own")
	} else {
		lines = append(lines, "connecting to the service ...")
	}
	issues := m.issues()
	if len(issues) == 0 {
		lines = append(lines, render.Pass("✓")+" no issues")
	}
	for _, issue := range issues {
		lines = append(lines, render.Warn("!")+" "+truncate(shortenIssue(issue), width-12))
	}
	for _, check := range m.serviceChecks() {
		lines = append(lines, mark(check.state)+" "+check.name+"  "+
			render.Muted(truncate(check.detail, width-30)))
	}
	if m.doctorDone {
		lines = append(lines, render.Muted("press r to rerun"))
	}
	if m.online() && height >= 28 {
		for _, row := range pingWaveform(m.pings, min(width-4, 72), 5) {
			b.WriteString(row + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(sectionBox("Health", "r refresh", lines, width, height))
	summary := []string{"ping " + m.pingLabel()}
	if m.snapshot.Metrics != nil {
		summary = append(summary,
			fmt.Sprintf("%d requests", m.snapshot.Metrics.TotalRequests),
			fmt.Sprintf("%d errors", m.snapshot.Metrics.ErrorRequests),
			fmt.Sprintf("%d in flight", m.snapshot.Metrics.InFlight))
	}
	return pinSummary(b.String(), summaryBar(summary, width), height)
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

func (m model) metricsPanes(leftW, rightW, rows, rightH int) (string, string, string, string) {
	metrics := m.snapshot.Metrics
	if !m.online() || metrics == nil {
		detail := "metrics unavailable while the service is offline"
		if m.snapshot.Error != "" {
			detail = m.snapshot.Error
		}
		items := []item{{name: "metrics", title: detail, state: "fail", detail: detail,
			hint: "start the service or pass --url; polling reconnects automatically"}}
		var b strings.Builder
		b.WriteString(detailHeader("⌁", "Metrics", "offline", "fail", "◷ "+m.pingLabel(), rightW) + "\n\n")
		b.WriteString(wrap(detail, rightW) + "\n\n")
		b.WriteString(sectionBox("Routes", "r refresh",
			[]string{render.Warn("hint: ") + truncate(items[0].hint, rightW-16)}, rightW, rightH))
		right := pinSummary(b.String(), summaryBar([]string{"ping " + m.pingLabel()}, rightW), rightH)
		return "Routes", "o · m · c", m.listPane(items, 0, leftW, rows), right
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
			name:  r.Route,
			mid:   fmt.Sprint(r.Status),
			title: fmt.Sprintf("%d requests recorded", r.Count),
			state: state,
			detail: fmt.Sprintf("%d requests recorded for %s with status %d",
				r.Count, r.Route, r.Status),
			meta: fmt.Sprint(r.Count),
		})
	}
	if len(items) == 0 {
		items = []item{{name: "no requests", title: "the service has not recorded any request yet",
			state: "skip", detail: "the service has not recorded any request yet"}}
	}
	sel := m.serviceSel[ServiceMetrics]
	if sel >= len(items) {
		sel = len(items) - 1
	}
	var b strings.Builder
	b.WriteString(detailHeader("⌁", "Metrics", "online", "pass", "◷ "+m.pingLabel(), rightW) + "\n")
	b.WriteString(truncate(m.client.BaseURL()+" · /metrics", rightW) + "\n\n")
	b.WriteString(metaGrid([][3]string{
		{"▦", "Requests", fmt.Sprint(metrics.TotalRequests)},
		{"✗", "Errors", fmt.Sprint(metrics.ErrorRequests)},
		{"●", "In flight", fmt.Sprint(metrics.InFlight)},
		{"!", "Busy rejected", fmt.Sprint(metrics.RejectedBusy)},
	}, rightW, rightH >= 26) + "\n\n")
	lines := []string{truncate(items[sel].detail, rightW-8)}
	for _, op := range metrics.ChatOperations {
		lines = append(lines, fmt.Sprintf("%s %s  %d", op.Route, op.Result, op.Count))
	}
	lines = append(lines, render.Muted("auto-refresh on, r refresh now"))
	b.WriteString(sectionBox("Routes", "r refresh", lines, rightW, rightH))
	right := pinSummary(b.String(), summaryBar([]string{
		fmt.Sprintf("%d requests", metrics.TotalRequests),
		fmt.Sprintf("%d errors", metrics.ErrorRequests),
		fmt.Sprintf("%d in flight", metrics.InFlight),
	}, rightW), rightH)
	return "Routes", "o · m · c", m.listPane(items, sel, leftW, rows), right
}

func (m model) chatPanes(leftW, rightW, rows, rightH int) (string, string, string, string) {
	items := []item{
		{name: "endpoint", title: "/v1/chat/stream", state: "pass", detail: "streaming chat endpoint", meta: "stream"},
		{name: "mode", title: "read-only observation", state: "pass", detail: "observes the stream, never configures", meta: "read-only"},
	}
	if m.chatBusy {
		items = append(items, item{name: "stream", title: "answer streaming", state: "running", detail: "streaming", meta: "live"})
	} else {
		items = append(items, item{name: "stream", title: "idle", state: "skip", detail: "idle", meta: "idle"})
	}
	var lines []string
	for _, line := range m.chatLines {
		who := render.AccentText("you")
		if line.role == "aither" {
			who = render.Pass("aither")
		}
		text := line.text
		if text == "" && m.chatBusy {
			text = "…"
		}
		for i, part := range strings.Split(wrap(text, rightW-16), "\n") {
			if i == 0 {
				lines = append(lines, who+"  "+part)
			} else {
				lines = append(lines, "       "+part)
			}
		}
	}
	if len(lines) == 0 {
		lines = append(lines, render.Muted("ask something; the answer streams here"))
	}
	if m.chatMeta != "" {
		lines = append(lines, render.Muted(truncate(m.chatMeta, rightW-8)))
	}
	// Keep the tail that fits the detail panel.
	maxLines := rightH - 12
	if maxLines < 3 {
		maxLines = 3
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	kind, badge := "muted", "idle"
	if m.chatBusy {
		kind, badge = "accent", "streaming"
	}
	var b strings.Builder
	b.WriteString(detailHeader("⌁", "Chat", badge, kind, "◷ "+m.pingLabel(), rightW) + "\n")
	b.WriteString(truncate(m.client.BaseURL()+" · /v1/chat/stream", rightW) + "\n\n")
	b.WriteString(sectionBox("Stream", "enter type   esc navigate", lines, rightW, rightH))
	input := render.AccentText("› ") + m.chatInput + render.AccentText("▏")
	right := pinSummary(b.String(), input+"\n\n"+summaryBar([]string{
		fmt.Sprintf("%d message(s)", len(m.chatLines)), "ping " + m.pingLabel(),
	}, rightW), rightH)
	return "Chat", "o · m · c", m.listPane(items, 0, leftW, rows), right
}

// Run starts the harness on the given tab.
func Run(c *client.Client, interval time.Duration, version string, start Tab) error {
	_, err := tea.NewProgram(NewModel(c, interval, version, start),
		tea.WithAltScreen()).Run()
	return err
}
