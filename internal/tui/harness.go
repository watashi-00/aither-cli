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
	state  string
	detail string
	hint   string
	meta   string // right-aligned list column, real state only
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
	var b strings.Builder
	bannerH := 0
	if h >= 26 && w >= 56 {
		for _, line := range bannerLines {
			b.WriteString(render.AccentText(line) + "\n")
		}
		bannerH = len(bannerLines)
	} else {
		b.WriteString(render.AccentText("AITHER") + "\n")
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
	_, scoreText := m.headerContext(state, updated)
	subtitle := render.Muted(truncate(
		"development CLI · devkits · extensions · service · doctor",
		w-lipgloss.Width(scoreText)-2))
	score := render.AccentText(scoreText)
	gap := w - lipgloss.Width(subtitle) - lipgloss.Width(score)
	if gap < 2 {
		gap = 2
	}
	b.WriteString(subtitle + strings.Repeat(" ", gap) + score + "\n")
	tabs := m.tabsBar(w, state, updated)
	b.WriteString(tabs + "\n")

	panelH := h - bannerH - 3 - strings.Count(tabs, "\n")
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

func (m model) headerContext(state, updated string) (string, string) {
	switch m.tab {
	case TabDevkits:
		return "github.com/watashi-00/Aither · GitHub Packages", "unmerged PR code"
	case TabExtensions:
		return m.options.ExtensionDir + " · manifest compatibility " +
			fmt.Sprint(extension.CurrentCompatibility), "deprecated still loads"
	case TabDoctor:
		return "git · gh · service prerequisites", "r rerun"
	default:
		return fmt.Sprintf("%s · %s · updated %s", m.client.BaseURL(), state, updated),
			"⌁ " + m.pingLabel()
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
		label := fmt.Sprintf(" %s %d %s ", tabIcons[i], i+1, name)
		if badge := m.tabBadge(Tab(i)); badge != "" {
			label += badge + " "
		}
		if Tab(i) == m.tab {
			parts[i] = lipgloss.NewStyle().Bold(true).
				Foreground(lipgloss.Color(render.Accent)).
				Background(lipgloss.Color(render.AccentTint)).Render(label)
		} else {
			parts[i] = render.Muted(label)
		}
	}
	line := strings.Join(parts, " ")
	context, _ := m.headerContext(state, updated)
	chipMax := w - 4 - lipgloss.Width(line) - 4
	if chipMax < 8 {
		return line
	}
	chip := render.Muted(" " + truncate(context, chipMax) + " ")
	gap := w - 4 - lipgloss.Width(line) - lipgloss.Width(chip)
	if gap < 2 {
		return line
	}
	line += strings.Repeat(" ", gap) + chip
	if m.height < 24 {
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

func (m model) footer() string {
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
	status := render.Fail("●") + " " + render.Muted("service offline")
	if m.online() {
		label := "service online · " + m.pingLabel()
		if m.width < 90 {
			label = "online"
		}
		status = render.Pass("●") + " " + render.Muted(label)
	} else if !m.loaded {
		status = render.Warn("●") + " " + render.Muted("service connecting")
	}
	right := "aither " + m.version
	keys = truncate(keys, m.width-lipgloss.Width(status)-lipgloss.Width(right)-6)
	gap := m.width - lipgloss.Width(status) - lipgloss.Width(keys) - lipgloss.Width(right) - 4
	if gap < 2 {
		gap = 2
	}
	return status + "  " + render.Muted(keys) +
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

// listPane renders dense rows: status mark, name, and a
// right-aligned meta column. The selected row carries the flat
// purple tint across the full width, and the list windows around
// the selection so it never scrolls out of the panel.
func (m model) listPane(items []item, sel, width, rows int) string {
	if rows < 1 {
		rows = len(items)
	}
	start := 0
	if sel >= rows {
		start = sel - rows + 1
	}
	if start+rows > len(items) {
		start = len(items) - rows
	}
	if start < 0 {
		start = 0
	}
	end := start + rows
	if end > len(items) {
		end = len(items)
	}
	var lines []string
	for i := start; i < end; i++ {
		it := items[i]
		meta := it.meta
		// One column is reserved for the selection bar prefix.
		rowW := width - 1
		nameW := rowW - 4
		if meta != "" {
			nameW -= lipgloss.Width(meta) + 1
		}
		name := truncate(it.name, nameW)
		line := mark(it.state) + " " + name
		if meta != "" {
			gap := rowW - lipgloss.Width(line) - lipgloss.Width(meta)
			if gap < 1 {
				gap = 1
			}
			line += strings.Repeat(" ", gap) + render.Muted(meta)
		}
		if i == sel {
			pad := rowW - lipgloss.Width(line)
			if pad < 0 {
				pad = 0
			}
			line = lipgloss.NewStyle().Bold(true).
				Foreground(lipgloss.Color(render.Text)).
				Background(lipgloss.Color(render.AccentTint)).
				Render(render.FillAfterReset(line+strings.Repeat(" ", pad), render.AccentTint))
			line = render.AccentText("▌") + line
		} else {
			line = " " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func (m model) panes(leftW, rightW, rows int) (string, string, string, string) {
	switch m.tab {
	case TabDevkits:
		return m.devkitPanes(leftW, rightW, rows)
	case TabExtensions:
		return m.extensionPanes(leftW, rightW, rows)
	case TabDoctor:
		items := make([]item, len(m.checks))
		for i, c := range m.checks {
			items[i] = item{name: c.name, state: c.state, detail: c.detail, hint: c.hint, meta: c.state}
		}
		sel := m.sel[TabDoctor]
		if sel >= len(items) {
			sel = len(items) - 1
		}
		return "checks", m.listPane(items, sel, leftW, rows), "doctor", m.doctorDetail(items[sel], rightW)
	case TabService:
		switch m.serviceView {
		case ServiceMetrics:
			return m.metricsPanes(leftW, rightW, rows)
		case ServiceChat:
			return m.chatPanes(leftW, rightW, rows)
		default:
			checks := m.serviceChecks()
			items := make([]item, len(checks))
			for i, c := range checks {
				items[i] = item{name: c.name, state: c.state, detail: c.detail, hint: c.hint, meta: c.state}
			}
			sel := m.serviceSel[ServiceOverview]
			if sel >= len(items) {
				sel = len(items) - 1
			}
			return "service checks", m.listPane(items, sel, leftW, rows),
				"service overview", m.overviewDetail(items[sel], rightW)
		}
	}
	return "", "", "", ""
}

// metaGrid renders label and value pairs in two columns when the
// pane is wide enough, one column otherwise.
func metaGrid(pairs [][2]string, width int) string {
	cell := func(pair [2]string, cellW int) string {
		label := render.Muted(fmt.Sprintf("%-15s", pair[0]))
		return label + truncate(pair[1], cellW-15)
	}
	if width < 64 {
		lines := make([]string, len(pairs))
		for i, pair := range pairs {
			lines[i] = cell(pair, width)
		}
		return strings.Join(lines, "\n")
	}
	colW := (width - 2) / 2
	var lines []string
	for i := 0; i < len(pairs); i += 2 {
		line := cell(pairs[i], colW)
		if i+1 < len(pairs) {
			pad := colW + 2 - lipgloss.Width(line)
			if pad < 2 {
				pad = 2
			}
			line += strings.Repeat(" ", pad) + cell(pairs[i+1], colW)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func (m model) devkitPanes(leftW, rightW, rows int) (string, string, string, string) {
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
		items := []item{{name: "devkits", state: state, detail: detail, hint: hint}}
		return "pull request devkits", m.listPane(items, 0, leftW, rows),
			"devkit detail", m.devkitEmptyDetail(items[0], rightW)
	}
	items := make([]item, len(entries))
	for i, entry := range entries {
		state := "pass"
		if !entry.Current {
			state = "warn"
		}
		meta := entry.PRState
		if entry.Current {
			meta += " · current"
		}
		items[i] = item{
			name:   fmt.Sprintf("#%d %s", entry.PRNumber, entry.ID),
			state:  state,
			detail: entry.Version,
			meta:   meta,
		}
	}
	sel := m.sel[TabDevkits]
	if sel >= len(entries) {
		sel = len(entries) - 1
	}
	return "pull request devkits", m.listPane(items, sel, leftW, rows),
		"devkit detail", m.devkitDetail(entries[sel], rightW)
}

func (m model) devkitEmptyDetail(it item, width int) string {
	var b strings.Builder
	b.WriteString(m.itemDetail(it, width))
	if m.devkitFilter != "" {
		b.WriteString("\nfilter: " + m.devkitFilter + "\n")
	}
	for _, warning := range m.devkitResult.Warnings {
		b.WriteString("\n" + render.Warn("warning: ") + wrap(warning, width-9) + "\n")
	}
	if m.devkitStatus != "" {
		b.WriteString("\n" + wrap(m.devkitStatus, width) + "\n")
	}
	return b.String()
}

func (m model) devkitDetail(entry devkit.Entry, width int) string {
	var b strings.Builder
	b.WriteString(render.Bold(fmt.Sprintf("PR #%d · %s", entry.PRNumber, entry.ID)) +
		"  " + render.Badge("unmerged pull request code", "warn") + "\n")
	if entry.PRTitle != "" {
		b.WriteString(wrap(entry.PRTitle, width) + "\n")
	}
	pairs := [][2]string{
		{"author", entry.Author}, {"state", entry.PRState},
		{"version", entry.Version}, {"commit", entry.Commit},
	}
	if entry.HeadCommit != "" {
		pairs = append(pairs, [2]string{"head", entry.HeadCommit})
	}
	pairs = append(pairs, [2]string{"current", fmt.Sprint(entry.Current)})
	b.WriteString("\n" + metaGrid(pairs, width) + "\n")
	b.WriteString(render.Muted(fmt.Sprintf("%-15s", "package")) +
		truncate(entry.PackageName, width-15) + "\n")
	if entry.Integrity != "" {
		b.WriteString(render.Muted(fmt.Sprintf("%-15s", "integrity")) +
			truncate(entry.Integrity, width-15) + "\n")
	}
	if download, ok := m.downloads[entry.ID+"@"+entry.Version]; ok {
		b.WriteString("\ndownloaded  " + wrap(download.Path, width-12) + "\n")
		b.WriteString("sha256      " + truncate(download.ChecksumSHA256, width-12) + "\n")
	}
	if m.devkitFiltering {
		b.WriteString("\nfilter › " + m.devkitFilterEdit + "▌\n")
	} else if m.devkitFilter != "" {
		b.WriteString("\nfilter: " + m.devkitFilter + "\n")
	}
	if m.devkitStatus != "" {
		b.WriteString("\n" + wrap(m.devkitStatus, width) + "\n")
	}
	for _, warning := range m.devkitResult.Warnings {
		b.WriteString("\n" + render.Warn("warning: ") + wrap(warning, width-9) + "\n")
	}
	b.WriteString("\n" + render.Muted("d download selected · a download all for this version"))
	return b.String()
}

func (m model) extensionPanes(leftW, rightW, rows int) (string, string, string, string) {
	if len(m.extensions) == 0 {
		state := "warn"
		detail := "no extension manifest found in this directory or extensions/"
		if !m.extensionsLoaded {
			state = "running"
			detail = "scanning extension manifests ..."
		}
		items := []item{{name: "extensions", state: state, detail: detail,
			hint: "press n to scaffold one"}}
		return "extensions", m.listPane(items, 0, leftW, rows),
			"extension detail", m.extensionEmptyDetail(items[0], rightW)
	}
	items := make([]item, len(m.extensions))
	for i, status := range m.extensions {
		state := "pass"
		if status.Deprecated {
			state = "warn"
		}
		if !status.Supported {
			state = "fail"
		}
		items[i] = item{name: status.Manifest.Name, state: state,
			detail: status.Manifest.Version, meta: "v" + status.Manifest.Version}
	}
	sel := m.sel[TabExtensions]
	if sel >= len(m.extensions) {
		sel = len(m.extensions) - 1
	}
	return "extensions", m.listPane(items, sel, leftW, rows),
		"extension detail", m.extensionDetail(m.extensions[sel], rightW)
}

func (m model) extensionEmptyDetail(it item, width int) string {
	var b strings.Builder
	b.WriteString(m.itemDetail(it, width))
	b.WriteString("\n" + wrap("Manifests declare the extension version, the Aither version it was created or updated against, and the compatibility contract.", width) + "\n")
	if m.scaffoldTyping {
		b.WriteString("\npath › " + m.scaffoldInput + "▌\n")
	}
	if m.extensionStatus != "" {
		b.WriteString("\n" + wrap(m.extensionStatus, width) + "\n")
	}
	for _, err := range m.extensionErrors {
		b.WriteString("\n" + render.Fail("error: ") + wrap(err, width-7) + "\n")
	}
	return b.String()
}

func (m model) extensionDetail(status extension.Status, width int) string {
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
	b.WriteString(render.Bold(status.Manifest.Name) + "  " +
		render.Badge(badge, kind) + "\n\n")
	b.WriteString(metaGrid([][2]string{
		{"extension", status.Manifest.Version},
		{"Aither version", status.Manifest.AitherVersion},
		{"compatibility", fmt.Sprint(status.Manifest.Compatibility)},
		{"runtime", fmt.Sprint(status.RuntimeCompatibility)},
		{"entrypoint", status.Manifest.Entrypoint},
	}, width) + "\n")
	b.WriteString(render.Muted(fmt.Sprintf("%-15s", "state")) + state + "\n")
	b.WriteString(render.Muted(fmt.Sprintf("%-15s", "path")) +
		wrap(status.Manifest.Path, width-15) + "\n")
	for _, warning := range status.Warnings {
		b.WriteString("\n" + render.Warn("warning: ") + wrap(warning, width-9) + "\n")
	}
	if m.scaffoldTyping {
		b.WriteString("\npath › " + m.scaffoldInput + "▌\n")
	}
	if m.extensionStatus != "" {
		b.WriteString("\n" + wrap(m.extensionStatus, width) + "\n")
	}
	b.WriteString("\n" + render.Muted("n scaffold · r rescan"))
	return b.String()
}

func (m model) doctorDetail(sel item, width int) string {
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
	var b strings.Builder
	b.WriteString(render.Badge(fmt.Sprintf("✓ %d pass", pass), "pass") + " " +
		render.Badge(fmt.Sprintf("! %d warn", warn), "warn") + " " +
		render.Badge(fmt.Sprintf("✗ %d fail", fail), "fail") + "\n\n")
	b.WriteString(wrap("Git and gh are declared development prerequisites. Packages access warns when the active gh token lacks read:packages.", width) + "\n\n")
	b.WriteString(render.Muted("SELECTED") + "\n")
	b.WriteString(m.itemDetail(sel, width))
	if m.doctorRun {
		b.WriteString("\n" + render.AccentText("running checks ...") + "\n")
	} else if m.doctorDone {
		b.WriteString("\n" + render.Muted("press r to rerun") + "\n")
	}
	return b.String()
}

func (m model) itemDetail(it item, width int) string {
	var b strings.Builder
	kind := "muted"
	switch it.state {
	case "pass", "warn", "fail":
		kind = it.state
	case "running":
		kind = "accent"
	}
	b.WriteString(mark(it.state) + " " + render.Bold(it.name) + "  " +
		render.Badge(it.state, kind) + "\n\n")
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
		b.WriteString(wrap("The service is offline. Start it and this harness reconnects on its own; press r to retry now.", width) + "\n")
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
	if m.doctorRun {
		b.WriteString("\n" + render.AccentText("running checks ...") + "\n")
	} else if m.doctorDone {
		b.WriteString("\n" + render.Muted("press r to rerun") + "\n")
	}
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
		return "routes", m.listPane(items, 0, leftW, rows), "detail", m.itemDetail(items[0], rightW)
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
			meta: fmt.Sprint(r.Count),
		})
	}
	if len(items) == 0 {
		items = []item{{name: "no requests recorded", state: "skip",
			detail: "the service has not recorded any request yet"}}
	}
	sel := m.serviceSel[ServiceMetrics]
	if sel >= len(items) {
		sel = len(items) - 1
	}
	var right strings.Builder
	right.WriteString(render.Badge(fmt.Sprintf("%d requests", metrics.TotalRequests), "accent") + " " +
		render.Badge(fmt.Sprintf("%d errors", metrics.ErrorRequests), "fail") + " " +
		render.Badge(fmt.Sprintf("%d in flight", metrics.InFlight), "muted") + " " +
		render.Badge(fmt.Sprintf("%d busy rejections", metrics.RejectedBusy), "warn") + "\n\n")
	right.WriteString(m.itemDetail(items[sel], rightW))
	if len(metrics.ChatOperations) > 0 {
		right.WriteString("\n" + render.Muted("CHAT OPERATIONS") + "\n")
		for _, op := range metrics.ChatOperations {
			right.WriteString(fmt.Sprintf("%s %s  %d\n", op.Route, op.Result, op.Count))
		}
	}
	right.WriteString("\n" + render.Muted("auto-refresh on · r refresh now"))
	return "routes", m.listPane(items, sel, leftW, rows), "metrics", right.String()
}

func (m model) chatPanes(leftW, rightW, rows int) (string, string, string, string) {
	left := render.Muted("streaming chat\nagainst\n/v1/chat/stream\n\nread-only:\nobserves the\nstream, never\nconfigures")
	if m.chatBusy {
		left += "\n\n" + render.AccentText("◆ streaming ...")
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
	right.WriteString("\n" + render.AccentText("› ") + m.chatInput + "▌")
	return "chat", left, "stream", right.String()
}

// Run starts the harness on the given tab.
func Run(c *client.Client, interval time.Duration, version string, start Tab) error {
	_, err := tea.NewProgram(NewModel(c, interval, version, start),
		tea.WithAltScreen()).Run()
	return err
}
