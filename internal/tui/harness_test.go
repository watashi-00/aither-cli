package tui

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/devkit"
	"github.com/watashi-00/aither-cli/internal/extension"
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
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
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
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabService)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	updated, _ = updated.Update(snapshotMsg(onlineSnapshot()))
	frame := updated.View()
	for _, want := range []string{"█████╗", "Devkits", "Extensions", "Service", "Doctor",
		"online", "58 ms", "aither service", "•", "ISSUES", "o overview", "q quit", "aither dev"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("online frame missing %q:\n%s", want, frame)
		}
	}
}

func TestHarnessOfflineIsAState(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabService)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	offline := render.Snapshot{
		URL: "http://127.0.0.1:8080", FetchedAt: time.Now(),
		Error: `Get "http://127.0.0.1:8080/healthz": dial tcp 127.0.0.1:8080: connect: connection refused`,
	}
	updated, _ = updated.Update(snapshotMsg(offline))
	frame := updated.View()
	for _, want := range []string{"offline", "connection refused", "offline. Start it",
		"⌁ offline", "SERVICE CHECKS"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("offline frame missing %q:\n%s", want, frame)
		}
	}
	updated, _ = updated.Update(key("down"))
	if frame := updated.View(); !strings.Contains(frame, "health") {
		t.Fatalf("offline checks list missing:\n%s", frame)
	}
	// r retries instead of exiting.
	_, cmd := updated.Update(key("r"))
	if cmd == nil {
		t.Fatal("r should trigger a reconnect fetch")
	}
}

func TestHarnessTabNavigation(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabDevkits)
	updated, _ := m.Update(snapshotMsg(onlineSnapshot()))
	for _, want := range []string{"EXTENSIONS", "SERVICE CHECKS", "CHECKS", "PULL REQUEST DEVKITS"} {
		updated, _ = updated.Update(key("tab"))
		if frame := updated.View(); !strings.Contains(frame, want) {
			t.Fatalf("tab frame missing %q:\n%s", want, frame)
		}
	}
	updated, _ = updated.Update(key("3"))
	updated, _ = updated.Update(key("m"))
	if frame := updated.View(); !strings.Contains(frame, "/v1/chat/stream") {
		t.Fatalf("service metrics missing route:\n%s", frame)
	}
	updated, _ = updated.Update(key("down"))
	if frame := updated.View(); !strings.Contains(frame, "4 requests recorded") {
		t.Fatalf("metrics selection detail missing:\n%s", frame)
	}
	updated, _ = updated.Update(key("c"))
	if frame := updated.View(); !strings.Contains(frame, "STREAM") {
		t.Fatalf("service chat missing:\n%s", frame)
	}
	updated, _ = updated.Update(key("o"))
	if frame := updated.View(); !strings.Contains(frame, "SERVICE CHECKS") {
		t.Fatalf("service overview missing:\n%s", frame)
	}
	updated, _ = updated.Update(key("?"))
	if frame := updated.View(); !strings.Contains(frame, "unmerged code") {
		t.Fatalf("help overlay missing:\n%s", frame)
	}
	updated, _ = updated.Update(key("?"))
	_, cmd := updated.Update(key("q"))
	if cmd == nil {
		t.Fatal("q should quit")
	}
}

func TestHarnessChecksRunInsideServiceAndDoctor(t *testing.T) {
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

	m := NewModel(client.New(server.URL, ""), time.Second, "dev", TabService)
	cmd := m.Init()
	if cmd == nil {
		t.Fatal("Init should start polling and doctor")
	}
	// Init starts the doctor on a copy of the model; the model Update
	// holds never saw that copy. Drive the run the same way and feed
	// its messages to the original model: every check must arrive,
	// not just the first one.
	mm := m.(model)
	doctorCmd := mm.startDoctor()
	current := m
	for i := 0; i < 30 && doctorCmd != nil; i++ {
		msgs := make(chan tea.Msg, 1)
		go func(cmd tea.Cmd) { msgs <- cmd() }(doctorCmd)
		var msg tea.Msg
		select {
		case msg = <-msgs:
		case <-time.After(10 * time.Second):
			t.Fatal("doctor run stalled before finishing")
		}
		var next tea.Cmd
		current, next = current.Update(msg)
		doctorCmd = next
		if current.(model).doctorDone {
			break
		}
	}
	if !current.(model).doctorDone {
		t.Fatal("doctor run never finished")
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

func TestHarnessChatModes(t *testing.T) {
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabService)
	m, _ = m.Update(key("c"))
	// Navigation mode is the default: tab leaves Service without typing.
	updated, _ := m.Update(key("tab"))
	if updated.(model).tab != TabDoctor || updated.(model).chatInput != "" {
		t.Fatalf("tab should leave chat in navigation mode, tab=%v input=%q",
			updated.(model).tab, updated.(model).chatInput)
	}
	// shift+tab from Service goes back to Extensions.
	updated, _ = m.Update(key("shift+tab"))
	if updated.(model).tab != TabExtensions {
		t.Fatalf("shift+tab should go back a tab, tab=%v", updated.(model).tab)
	}
	// Enter starts typing; typed keys, including q and digits, stay in
	// the prompt and never switch tabs.
	updated, _ = m.Update(key("enter"))
	for _, k := range []string{"h", "i", "q", "1", "2"} {
		updated, _ = updated.Update(key(k))
	}
	if updated.(model).tab != TabService {
		t.Fatalf("typing must not switch tabs, tab=%v", updated.(model).tab)
	}
	if frame := updated.View(); !strings.Contains(frame, "hiq12▌") {
		t.Fatalf("chat input missing typed text:\n%s", frame)
	}
	// Tab while typing is swallowed, never inserted, never navigates.
	updated, _ = updated.Update(key("tab"))
	if updated.(model).tab != TabService || updated.(model).chatInput != "hiq12" {
		t.Fatalf("tab while typing must be ignored, tab=%v input=%q",
			updated.(model).tab, updated.(model).chatInput)
	}
	// Esc returns to navigation without leaving the tab; tab then works.
	updated, _ = updated.Update(key("esc"))
	if updated.(model).tab != TabService || updated.(model).chatTyping {
		t.Fatal("esc should return to navigation inside chat")
	}
	updated, _ = updated.Update(key("tab"))
	if updated.(model).tab != TabDoctor {
		t.Fatalf("tab after esc should leave service, tab=%v", updated.(model).tab)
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
	m := NewModel(client.New("http://127.0.0.1:8080", ""), time.Second, "dev", TabService)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	updated, _ = updated.Update(snapshotMsg(onlineSnapshot()))
	frame := updated.View()
	for _, banned := range []string{"SCORE", "GRADE", "/100"} {
		if strings.Contains(frame, banned) {
			t.Fatalf("frame still contains %q:\n%s", banned, frame)
		}
	}
}

type fakeDevkits struct {
	downloaded []devkit.Entry
}

func (f *fakeDevkits) List(ctx context.Context, filter devkit.Filter) (devkit.Result, error) {
	return devkit.Result{
		Entries: []devkit.Entry{
			{ID: "js-linux-x64", Kind: "js", Platform: "linux-x64", PackageType: "npm",
				PackageName: "@watashi-00/aither-devkit-js-linux-x64",
				Version:     "0.7.0-pr.270.abcdef012345", BaseVersion: "0.7.0",
				PRNumber: 270, Commit: "abcdef012345", Author: "watashi-00",
				PRTitle: "Dead code sweep", PRState: "open", Current: true,
				Integrity: "sha512-test"},
			{ID: "java", Kind: "java", PackageType: "maven",
				PackageName: "io.github.watashi-00:aither-devkit-java",
				Version:     "0.7.0-pr.270.abcdef012345", BaseVersion: "0.7.0",
				PRNumber: 270, Commit: "abcdef012345", Author: "watashi-00",
				PRTitle: "Dead code sweep", PRState: "open", Current: true},
		},
		Warnings: []string{"devkit js-win32-x64 is not published yet"},
	}, nil
}

func (f *fakeDevkits) DownloadMany(ctx context.Context, entries []devkit.Entry, dir string, force bool) ([]devkit.DownloadResult, error) {
	f.downloaded = append(f.downloaded, entries...)
	results := make([]devkit.DownloadResult, len(entries))
	for i, entry := range entries {
		results[i] = devkit.DownloadResult{
			Entry: entry, Path: dir + "/" + entry.ID,
			ChecksumSHA256: strings.Repeat("a", 64),
		}
	}
	return results, nil
}

func TestDevkitsTabFilterAndDownload(t *testing.T) {
	fake := &fakeDevkits{}
	m := NewModelWithOptions(client.New("http://127.0.0.1:8080", ""), time.Second, "dev",
		TabDevkits, Options{Devkits: fake, DownloadDir: "/tmp/devkits"})
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	result, err := fake.List(context.Background(), devkit.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	updated, _ = updated.Update(devkitListMsg{result: result})
	frame := updated.View()
	for _, want := range []string{"unmerged pull request code", "watashi-00",
		"abcdef012345", "js-linux-x64", "d download selected"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("devkits frame missing %q:\n%s", want, frame)
		}
	}
	updated, _ = updated.Update(key("/"))
	for _, k := range []string{"j", "a", "v", "a"} {
		updated, _ = updated.Update(key(k))
	}
	updated, _ = updated.Update(key("enter"))
	if frame := updated.View(); !strings.Contains(frame, "filter: java") ||
		!strings.Contains(frame, "PR #270 · java") {
		t.Fatalf("filtered devkits frame wrong:\n%s", frame)
	}
	_, cmd := updated.Update(key("d"))
	if cmd == nil {
		t.Fatal("d should download the selected devkit")
	}
	updated, _ = updated.Update(cmd())
	if len(fake.downloaded) != 1 || fake.downloaded[0].ID != "java" {
		t.Fatalf("downloaded = %+v", fake.downloaded)
	}
	if frame := updated.View(); !strings.Contains(frame, "checksum verified") ||
		!strings.Contains(frame, "sha256") {
		t.Fatalf("download result missing:\n%s", frame)
	}
	_, cmd = updated.Update(key("a"))
	updated, _ = updated.Update(cmd())
	if len(fake.downloaded) != 3 {
		t.Fatalf("download all should add both catalog entries, got %+v", fake.downloaded)
	}
}

func TestExtensionsAndDoctorTabs(t *testing.T) {
	scaffolded := ""
	m := NewModelWithOptions(client.New("http://127.0.0.1:8080", ""), time.Second, "dev",
		TabExtensions, Options{
			LoadExtensions: func(dir string) ([]extension.Status, []string) {
				return []extension.Status{{
					Manifest: extension.Manifest{
						Name: "com.example.old", Version: "1.2.0",
						AitherVersion: "0.6.0", Compatibility: 1,
						Entrypoint: "init", Path: "/tmp/old/manifest.lua",
					},
					RuntimeCompatibility: 2, Deprecated: true, Supported: true,
					Warnings: []string{"extension compatibility 1 is deprecated by runtime compatibility 2; it still loads"},
				}}, nil
			},
			ScaffoldExtension: func(path string) error {
				scaffolded = path
				return nil
			},
		})
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	statuses, errors := updated.(model).options.LoadExtensions(".")
	updated, _ = updated.Update(extensionListMsg{statuses: statuses, errors: errors})
	frame := updated.View()
	for _, want := range []string{"com.example.old", "deprecated, still supported",
		"Aither version", "0.6.0", "compatibility"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("extensions frame missing %q:\n%s", want, frame)
		}
	}
	updated, _ = updated.Update(key("n"))
	for _, k := range []string{"n", "e", "w"} {
		updated, _ = updated.Update(key(k))
	}
	updated, cmd := updated.Update(key("enter"))
	if cmd == nil {
		t.Fatal("enter should scaffold")
	}
	updated, cmd = updated.Update(cmd())
	if scaffolded != "new" {
		t.Fatalf("scaffolded = %q", scaffolded)
	}
	if cmd == nil {
		t.Fatal("scaffold should reload extensions")
	}
	updated, _ = updated.Update(key("4"))
	frame = updated.View()
	for _, want := range []string{"git installed", "gh auth", "packages access",
		"declared development prerequisites"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("doctor frame missing %q:\n%s", want, frame)
		}
	}
}

func TestModernFrameGeometryAndBadges(t *testing.T) {
	fake := &fakeDevkits{}
	m := NewModelWithOptions(client.New("http://127.0.0.1:8080", ""), time.Second, "dev",
		TabDevkits, Options{Devkits: fake})
	for _, size := range [][2]int{{160, 48}, {120, 40}, {90, 30}, {70, 24}} {
		updated, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		result, err := fake.List(context.Background(), devkit.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		updated, _ = updated.Update(devkitListMsg{result: result})
		updated, _ = updated.Update(snapshotMsg(onlineSnapshot()))
		frame := updated.View()
		lines := strings.Split(strings.TrimSuffix(frame, "\n"), "\n")
		if len(lines) != size[1] {
			t.Fatalf("%dx%d frame has %d lines, want %d:\n%s",
				size[0], size[1], len(lines), size[1], frame)
		}
		for i, line := range lines {
			if got := lipgloss.Width(line); got > size[0] {
				t.Fatalf("%dx%d line %d width %d:\n%s", size[0], size[1], i, got, frame)
			}
		}
		for _, want := range []string{"Devkits 2", "open · current",
			"unmerged pull request code", "service online"} {
			if size[0] >= 90 && !strings.Contains(frame, want) {
				t.Fatalf("%dx%d frame missing %q:\n%s", size[0], size[1], want, frame)
			}
		}
	}
	if render.Accent != "#a855f7" || render.Background != "#121212" {
		t.Fatalf("palette drifted: accent %s background %s",
			render.Accent, render.Background)
	}
}

func TestListPaneWindowsAroundSelection(t *testing.T) {
	m := model{}
	items := make([]item, 30)
	for i := range items {
		items[i] = item{name: fmt.Sprintf("item-%02d", i), state: "pass", meta: "ok"}
	}
	pane := m.listPane(items, 25, 30, 5)
	if !strings.Contains(pane, "item-25") || strings.Contains(pane, "item-00") {
		t.Fatalf("list did not window around selection:\n%s", pane)
	}
	if got := len(strings.Split(pane, "\n")); got != 5 {
		t.Fatalf("window has %d rows, want 5:\n%s", got, pane)
	}
}
