// Package tui is the uplink-style development harness: banner, tabs,
// a navigable list pane and a detail pane, pull request devkits,
// extensions, service observation, and doctor checks. Service
// observation is read-only; local actions are explicit downloads,
// extension scaffolding, and official extension installs.
package tui

import (
	"context"
	"fmt"
	"os"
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

type extensionInstallMsg struct {
	name string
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
	// InstallExtension installs one official extension by name into
	// the local extensions directory. Tests inject a fake.
	InstallExtension func(name string) (string, error)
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

	devkitResult         devkit.Result
	devkitLoaded         bool
	devkitLoading        bool
	devkitErr            error
	devkitFilter         string
	devkitFiltering      bool
	devkitFilterEdit     string
	devkitFilterOriginal string
	devkitStatus         string
	devkitBusy           bool
	downloads            map[string]devkit.DownloadResult

	extensions       []extension.Status
	extensionErrors  []string
	extensionsLoaded bool
	extensionStatus  string
	scaffoldTyping   bool
	scaffoldInput    string
	installTyping    bool
	installInput     string

	snapshot      render.Snapshot
	loaded        bool
	fetchInFlight bool
	pings         []pingSample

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
	if options.InstallExtension == nil {
		options.InstallExtension = func(name string) (string, error) {
			ctx, cancel := context.WithTimeout(
				context.Background(), 2*time.Minute)
			defer cancel()
			result, err := extension.NewOfficialClient("", "").Install(
				ctx, name,
				filepath.Join(options.ExtensionDir, "extensions"),
				false)
			return result.Path, err
		}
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
		// Init starts these loads on a copy of the model, so the
		// model Update holds must already know they are running;
		// otherwise a quick r starts a second doctor or listing.
		devkitLoading: true, doctorRun: true, fetchInFlight: true,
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
			if _, statErr := os.Stat(filepath.Join(path, "manifest.lua")); statErr == nil {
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
			return len(m.overviewItems())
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
		if m.fetchInFlight {
			return m, m.tick()
		}
		m.fetchInFlight = true
		return m, tea.Batch(m.fetch(), m.tick())
	case snapshotMsg:
		m.fetchInFlight = false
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
	case extensionInstallMsg:
		if msg.err != nil {
			m.extensionStatus = "install failed: " + msg.err.Error()
			return m, nil
		}
		m.extensionStatus = "installed official extension " + msg.name +
			" in " + msg.path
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

func (m model) extensionColumns() int {
	margin := 0
	if m.width >= 100 {
		margin = 2
	} else if m.width >= 60 {
		margin = 1
	}
	innerW := m.width - 2*margin - 6
	if innerW >= 132 {
		return 3
	}
	if innerW >= 82 {
		return 2
	}
	return 1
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
			m.devkitFilter = m.devkitFilterOriginal
			m.devkitFilterEdit = m.devkitFilterOriginal
			m.devkitFiltering = false
			m.clampSel()
		case "enter":
			m.devkitFilter = strings.TrimSpace(m.devkitFilterEdit)
			m.devkitFiltering = false
			m.clampSel()
		case "up":
			m.sel[TabDevkits]--
			m.clampSel()
		case "down":
			m.sel[TabDevkits]++
			m.clampSel()
		default:
			if value, changed := typeInto(m.devkitFilterEdit, msg); changed {
				m.devkitFilterEdit = value
				m.devkitFilter = strings.TrimSpace(value)
				m.sel[TabDevkits] = 0
				m.clampSel()
			}
		}
		return m, nil
	}
	if m.tab == TabExtensions && m.installTyping {
		switch key {
		case "esc":
			m.installTyping = false
		case "enter":
			name := strings.TrimSpace(m.installInput)
			if name == "" {
				return m, nil
			}
			m.installTyping = false
			m.installInput = ""
			installExtension := m.options.InstallExtension
			return m, func() tea.Msg {
				path, err := installExtension(name)
				return extensionInstallMsg{name: name, path: path, err: err}
			}
		default:
			m.installInput, _ = typeInto(m.installInput, msg)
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
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end", "g", "G":
		step := 1
		if m.tab == TabExtensions && (key == "up" || key == "k" || key == "down" || key == "j") {
			step = m.extensionColumns()
		}
		delta := 0
		switch key {
		case "up", "k":
			delta = -step
		case "down", "j":
			delta = step
		case "pgup":
			delta = -10
		case "pgdown":
			delta = 10
		case "home", "g":
			delta = -m.listLen()
		case "end", "G":
			delta = m.listLen()
		}
		if m.tab == TabService {
			m.serviceSel[m.serviceView] += delta
		} else {
			m.sel[m.tab] += delta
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
			m.devkitFilterOriginal = m.devkitFilter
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
	case "i":
		if m.tab == TabExtensions {
			m.installTyping = true
			m.installInput = ""
		}
	case "r":
		switch m.tab {
		case TabDevkits:
			return m, m.loadDevkits()
		case TabExtensions:
			return m, m.loadExtensions()
		case TabDoctor:
			if m.fetchInFlight {
				return m, m.startDoctor()
			}
			m.fetchInFlight = true
			return m, tea.Batch(m.fetch(), m.startDoctor())
		case TabService:
			if m.fetchInFlight {
				if m.serviceView == ServiceOverview {
					return m, m.startDoctor()
				}
				return m, nil
			}
			m.fetchInFlight = true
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
	auth := item{name: "auth", state: "pass", detail: "accepted or not required"}
	if s.AuthKnown && !s.AuthOK {
		auth = item{name: "auth", state: "fail", detail: s.AuthNote,
			hint: "pass --token or set AITHER_TOKEN to the service bearer token"}
	}
	metrics := item{name: "metrics", state: "fail", detail: s.Error}
	if s.Metrics != nil {
		metrics = item{name: "metrics", state: "pass",
			detail: "available"}
	}
	return []item{
		{name: "service", state: "pass", detail: "reachable"},
		{name: "health", state: "pass", detail: "runtime is RUNNING"},
		ready, auth, metrics,
	}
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

	var sections []string
	used := 0
	add := func(block string) {
		sections = append(sections, block)
		used += strings.Count(block, "\n") + 1
	}
	if h >= 30 {
		scale := 1
		if innerW >= 150 {
			scale = 2
		}
		add(strings.Join(renderBanner(scale), "\n"))
		add(m.subtitle(innerW))
	} else {
		add(render.AccentText("AITHER") + "  " + render.Muted(tabNames[m.tab]))
	}
	add(m.tabsBar(innerW))
	panelH := h - used - 2
	if panelH < 6 {
		panelH = 6
	}
	add(m.body(innerW, panelH))
	add(render.Rule(innerW))
	add(m.footer(innerW))

	pad := strings.Repeat(" ", margin)
	lines := strings.Split(strings.Join(sections, "\n"), "\n")
	for i, line := range lines {
		lines[i] = pad + line
	}
	frame := strings.Join(lines, "\n")
	frame = lipgloss.NewStyle().
		Background(lipgloss.Color(render.Background)).
		Width(w).Height(h).MaxWidth(w).MaxHeight(h).
		Render(frame)
	return overlayCenter(frame, m.modal(), w, h)
}

func (m model) subtitle(width int) string {
	left, right := "", ""
	switch m.tab {
	case TabDevkits:
		left, right = "watashi-00/Aither · GitHub Packages", "unmerged PR code"
	case TabExtensions:
		left = fmt.Sprintf("runtime compatibility %d", extension.CurrentCompatibility)
		right = "deprecated still loads"
	case TabService:
		left, right = m.client.BaseURL(), m.pingLabel()
	case TabDoctor:
		pass := 0
		for _, check := range m.checks {
			if check.state == "pass" {
				pass++
			}
		}
		left, right = "git · gh · Packages · service", fmt.Sprintf("%d/%d pass", pass, len(m.checks))
	}
	leftStyled := render.Muted(truncate(left, max(10, width-lipgloss.Width(right)-2)))
	rightStyled := render.ItalicAccent(right)
	gap := width - lipgloss.Width(leftStyled) - lipgloss.Width(rightStyled)
	if gap < 2 {
		gap = 2
	}
	return leftStyled + strings.Repeat(" ", gap) + rightStyled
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

func (m model) tabsBar(w int) string {
	parts := make([]string, len(tabNames))
	for i, name := range tabNames {
		label := tabIcons[i] + " " + name
		if badge := m.tabBadge(Tab(i)); badge != "" {
			label += " " + badge
		}
		if Tab(i) == m.tab {
			parts[i] = render.AccentText("[ " + label + " ]")
		} else {
			parts[i] = render.Muted("  " + label + "  ")
		}
	}
	line := strings.Join(parts, "   ")
	if lipgloss.Width(line) > w-4 {
		compact := make([]string, len(tabNames))
		for i, name := range tabNames {
			label := tabIcons[i] + " " + name
			if Tab(i) == m.tab {
				compact[i] = render.AccentText("[" + label + "]")
			} else {
				compact[i] = render.Muted(label)
			}
		}
		line = strings.Join(compact, "  ")
	}
	if m.height < 26 {
		return exactBlock(line, w, 1)
	}
	return exactBlock(lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(render.Border)).
		Background(lipgloss.Color(render.Surface)).
		Padding(0, 1).Width(w-2).MaxWidth(w).
		Render(render.SurfaceFill(line)), w, 3)
}

func (m model) footer(w int) string {
	keys := "↑↓ move · tab next · r refresh · ? help · q quit"
	switch m.tab {
	case TabDevkits:
		if m.devkitFiltering {
			keys = "type to filter · ↑↓ select · enter keep · esc cancel"
		} else {
			keys = "↑↓ move · / filter · d download · a download all · r refresh · q quit"
		}
	case TabExtensions:
		if m.scaffoldTyping {
			keys = "type path · enter create · esc cancel"
		} else if m.installTyping {
			keys = "type official name · enter install · esc cancel"
		} else {
			keys = "↑↓ move · n scaffold · i install official · r refresh · q quit"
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
			keys = "↑↓ · n scaffold · i install · r · q quit"
		case TabDoctor:
			keys = "↑↓ · r rerun · tab · ? · q quit"
		case TabService:
			keys = "o · m · c · r · tab · q quit"
		}
	}
	status := ""
	switch m.tab {
	case TabDevkits:
		status = render.Muted(fmt.Sprintf("%d package(s)", len(m.filteredDevkits())))
		if m.devkitFilter != "" {
			status += render.AccentText(fmt.Sprintf(" · filter %q", m.devkitFilter))
		}
	case TabExtensions:
		deprecated := 0
		for _, ext := range m.extensions {
			if ext.Deprecated {
				deprecated++
			}
		}
		status = render.Muted(fmt.Sprintf("%d extension(s) · %d deprecated", len(m.extensions), deprecated))
	case TabDoctor:
		pass := 0
		for _, check := range m.checks {
			if check.state == "pass" {
				pass++
			}
		}
		status = render.Muted(fmt.Sprintf("%d/%d checks pass", pass, len(m.checks)))
	case TabService:
		if m.online() {
			status = render.Pass("● online · " + m.pingLabel())
		} else if m.loaded {
			status = render.Fail("● offline")
		} else {
			status = render.Warn("● connecting")
		}
	}
	right := "aither " + m.version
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
Devkits: / opens a filter popup. Results update while typing; enter keeps
the filter and esc restores the previous one.
d downloads the selected devkit and a downloads every devkit published
for the same pull request version. Checksums and embedded metadata are
verified before installation. Pull request devkits are unmerged code.
Extensions: n scaffolds a new extension. i installs an official
extension by name into extensions/, with checksum and dependency
verification and no overwrite. Deprecated compatibility
still loads; it is a warning, not a failure.
Service: o Overview · m Metrics · c Chat. Chat enter or i types,
enter sends, esc navigates.
Doctor: r reruns git, gh, Packages access, and service checks.
Quit: q (ctrl+c anywhere) · Help: ? toggles this overlay`, width)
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

func Run(c *client.Client, interval time.Duration, version string, start Tab) error {
	_, err := tea.NewProgram(NewModel(c, interval, version, start),
		tea.WithAltScreen()).Run()
	return err
}
