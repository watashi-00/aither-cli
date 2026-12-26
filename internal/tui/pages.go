package tui

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/watashi-00/aither-cli/internal/extension"
	"github.com/watashi-00/aither-cli/internal/render"
)

// Page layouts are intentionally different: each tab presents the
// decision its data supports instead of forcing every domain into
// the same list and detail pair.

func exactBlock(content string, width, height int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	lines := strings.Split(content, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	for i, line := range lines {
		if lipgloss.Width(line) > width {
			line = lipgloss.NewStyle().MaxWidth(width).Render(line)
		}
		if pad := width - lipgloss.Width(line); pad > 0 {
			line += strings.Repeat(" ", pad)
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

func filledBox(content string, width, height, padX int, border string) string {
	innerW := max(1, width-2-2*padX)
	lines := strings.Split(content, "\n")
	lines = append([]string{""}, append(lines, "")...)
	if len(lines) > height-2 {
		lines = lines[:height-2]
	}
	for len(lines) < height-2 {
		lines = append(lines, "")
	}
	for i, line := range lines {
		if lipgloss.Width(line) > innerW {
			line = lipgloss.NewStyle().MaxWidth(innerW).Render(line)
		}
		if pad := innerW - lipgloss.Width(line); pad > 0 {
			line += strings.Repeat(" ", pad)
		}
		lines[i] = render.SurfaceFill(line)
	}
	return exactBlock(lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(border)).
		Background(lipgloss.Color(render.Surface)).
		Padding(0, padX).Width(width-2).Height(height-2).
		Render(strings.Join(lines, "\n")), width, height)
}

func panel(title, action, content string, width, height int, focused bool) string {
	return exactBlock(render.Panel(title, action, content, width, height, focused), width, height)
}

func panelInner(width, height int, titled bool) (int, int) {
	return max(10, width-6), render.PanelContentHeight(height, titled)
}

func joinColumns(left, right string, leftW, rightW, height int) string {
	return lipgloss.JoinHorizontal(lipgloss.Top,
		exactBlock(left, leftW, height), "  ", exactBlock(right, rightW, height))
}

func splitWidths(width, leftPercent, minLeft, minRight int) (int, int) {
	left := width * leftPercent / 100
	if left < minLeft {
		left = minLeft
	}
	if width-left-2 < minRight {
		left = width - minRight - 2
	}
	if left < 24 {
		left = 24
	}
	return left, width - left - 2
}

// selectedOutline is the only selection treatment in the harness:
// a purple outline, never a filled background.
func selectedOutline(content string, width int) []string {
	inner := " " + content
	if pad := width - 2 - lipgloss.Width(inner); pad > 0 {
		inner += strings.Repeat(" ", pad)
	}
	inner = lipgloss.NewStyle().MaxWidth(width - 2).Render(inner)
	if pad := width - 2 - lipgloss.Width(inner); pad > 0 {
		inner += strings.Repeat(" ", pad)
	}
	return []string{
		render.AccentText("╭" + strings.Repeat("─", max(0, width-2)) + "╮"),
		render.AccentText("│") + inner + render.AccentText("│"),
		render.AccentText("╰" + strings.Repeat("─", max(0, width-2)) + "╯"),
	}
}

func rowBlock(content string, width int, selected bool, slot int) []string {
	if slot <= 1 {
		if selected {
			return selectedOutline(content, width)
		}
		return []string{"  " + content}
	}
	if selected {
		return selectedOutline(content, width)
	}
	return []string{"", "  " + content, ""}
}

type annotatedLine struct {
	text  string
	entry int
	group bool
}

func windowLines(lines []annotatedLine, selected, rows int) []string {
	if rows < 1 {
		rows = 1
	}
	if len(lines) <= rows {
		out := make([]string, len(lines))
		for i, line := range lines {
			out[i] = line.text
		}
		return out
	}
	selStart, selEnd := 0, 0
	for i, line := range lines {
		if line.entry == selected {
			selStart = i
			selEnd = i
			for selEnd+1 < len(lines) && lines[selEnd+1].entry == selected {
				selEnd++
			}
			break
		}
	}
	start := selStart - rows/2
	if start+rows <= selEnd {
		start = selEnd - rows + 1
	}
	if start > selStart {
		start = selStart
	}
	// Prefer showing the group heading that owns the first row.
	hasGroup := false
	for i := 0; i < start; i++ {
		hasGroup = hasGroup || lines[i].group
	}
	for hasGroup && start > 0 && !lines[start].group && selEnd-start < rows-2 {
		start--
		if lines[start].group {
			break
		}
	}
	if start < 0 {
		start = 0
	}
	if start+rows > len(lines) {
		start = len(lines) - rows
	}
	out := make([]string, 0, rows)
	for _, line := range lines[start : start+rows] {
		out = append(out, line.text)
	}
	return out
}

func definition(label, value string, width int) string {
	labelW := 12
	if width < 44 {
		labelW = 10
	}
	return render.Muted(fmt.Sprintf("%-*s", labelW, label)) + " " +
		truncate(value, max(8, width-labelW-1))
}

func pinBottom(content, footer string, rows int) string {
	if footer == "" {
		return content
	}
	used := strings.Count(content, "\n") + 1
	footerLines := strings.Count(footer, "\n") + 1
	pad := rows - used - footerLines
	if pad < 1 {
		return content + "\n" + footer
	}
	return content + strings.Repeat("\n", pad) + footer
}

func stateText(state string) string {
	switch state {
	case "pass", "current":
		return render.Pass(state)
	case "warn", "deprecated":
		return render.Warn(state)
	case "fail", "unsupported", "offline":
		return render.Fail(state)
	case "running", "online":
		return render.AccentText(state)
	default:
		return render.Muted(state)
	}
}

func (m model) body(width, height int) string {
	switch m.tab {
	case TabDevkits:
		return m.devkitsPage(width, height)
	case TabExtensions:
		return m.extensionsPage(width, height)
	case TabService:
		return m.servicePage(width, height)
	default:
		return m.doctorPage(width, height)
	}
}

// --- Devkits: pull requests on the left, one download decision on
// the right. The pull request title appears once per group, never
// once per package.

func (m model) devkitsPage(width, height int) string {
	if width < 92 {
		leftH := height * 58 / 100
		return exactBlock(m.devkitListPanel(width, leftH)+"\n"+
			m.devkitDownloadPanel(width, height-leftH), width, height)
	}
	leftW, rightW := splitWidths(width, 57, 52, 36)
	return joinColumns(m.devkitListPanel(leftW, height),
		m.devkitDownloadPanel(rightW, height), leftW, rightW, height)
}

func (m model) devkitListPanel(width, height int) string {
	innerW, rows := panelInner(width, height, true)
	action := "/ filter"
	if m.devkitFilter != "" {
		action = fmt.Sprintf("filter %q · %d/%d", m.devkitFilter,
			len(m.filteredDevkits()), len(m.devkitResult.Entries))
	}
	entries := m.filteredDevkits()
	if len(entries) == 0 {
		var content string
		switch {
		case m.devkitErr != nil:
			content = render.Fail("Could not load devkits") + "\n\n" +
				wrap(m.devkitErr.Error(), innerW) + "\n\n" +
				render.Muted("Check gh authentication and read:packages, then press r.")
		case !m.devkitLoaded:
			content = render.AccentText("Loading pull request packages…")
		case m.devkitFilter != "":
			content = render.Warn("No packages match this filter.") + "\n\n" +
				render.Muted("Press / to change it, or ctrl+u inside the filter to clear it.")
		default:
			content = render.Warn("No pull request devkits published yet.") + "\n\n" +
				render.Muted("Packages appear here after a pull request publishes them.")
		}
		return panel("Pull requests", action, content, width, height, true)
	}

	sel := min(max(m.sel[TabDevkits], 0), len(entries)-1)
	slot := 1
	if rows >= 18 {
		slot = 3
	}
	var lines []annotatedLine
	previousGroup := ""
	for i, entry := range entries {
		group := fmt.Sprintf("%d\x00%s", entry.PRNumber, entry.Version)
		if group != previousGroup {
			previousGroup = group
			head := render.Bold(fmt.Sprintf("PR #%d", entry.PRNumber))
			if entry.PRState != "" {
				head += "  " + stateText(entry.PRState)
			}
			if entry.Current {
				head += render.Muted(" · current")
			} else if entry.PRState == "open" {
				head += render.Warn(" · superseded")
			}
			right := entry.Author
			if ago := relativeTime(entry.PublishedAt); ago != "" {
				right += " · " + ago
			}
			if gap := innerW - lipgloss.Width(head) - lipgloss.Width(right); gap >= 2 {
				head += strings.Repeat(" ", gap) + render.Muted(right)
			}
			lines = append(lines,
				annotatedLine{text: head, entry: i, group: true},
				annotatedLine{text: render.Muted(truncate(entry.PRTitle, innerW)), entry: i, group: true})
		}
		state := "pass"
		if !entry.Current {
			state = "warn"
		}
		kind := entry.PackageType
		if entry.Platform != "" {
			kind += " · " + entry.Platform
		}
		if _, downloaded := m.downloads[entry.ID+"@"+entry.Version]; downloaded {
			kind += " · downloaded"
		}
		content := mark(state) + " " + fmt.Sprintf("%-18s", truncate(entry.ID, 18)) +
			render.Muted(kind)
		for _, line := range rowBlock(content, innerW, i == sel, slot) {
			lines = append(lines, annotatedLine{text: line, entry: i})
		}
	}
	visible := windowLines(lines, sel, rows)
	content := strings.Join(visible, "\n")
	if len(m.devkitResult.Warnings) > 0 && rows >= 12 {
		warning := m.devkitResult.Warnings[0]
		if len(m.devkitResult.Warnings) > 1 {
			warning += fmt.Sprintf(" (+%d more)", len(m.devkitResult.Warnings)-1)
		}
		content = pinBottom(content, render.Warn("! ")+
			render.Muted(truncate(warning, innerW-2)), rows)
	}
	return panel("Pull requests", action, content, width, height, true)
}

func (m model) devkitDownloadPanel(width, height int) string {
	innerW, rows := panelInner(width, height, true)
	entries := m.filteredDevkits()
	if len(entries) == 0 {
		content := render.Muted("Select a package to see exactly what will be downloaded.")
		if m.devkitErr != nil {
			content = render.Fail("Download unavailable") + "\n\n" +
				render.Muted("Fix the loading error, then press r.")
		}
		return panel("Download", "", content, width, height, false)
	}
	sel := min(max(m.sel[TabDevkits], 0), len(entries)-1)
	entry := entries[sel]
	var b strings.Builder
	b.WriteString(render.Bold(entry.ID) + "  " + render.Warn("unmerged PR code") + "\n")
	if rows >= 5 {
		b.WriteString(render.Muted(wrap(entry.PackageName, innerW)) + "\n")
	}
	if rows >= 14 {
		b.WriteString("\n")
	}
	b.WriteString(definition("Version", entry.Version, innerW) + "\n")
	if rows >= 14 {
		b.WriteString(definition("Commit", entry.Commit, innerW) + "\n")
		b.WriteString(definition("Author", entry.Author, innerW) + "\n")
		if !entry.PublishedAt.IsZero() {
			b.WriteString(definition("Published", relativeTime(entry.PublishedAt), innerW) + "\n")
		}
		b.WriteString("\n")
	}
	if download, ok := m.downloads[entry.ID+"@"+entry.Version]; ok {
		b.WriteString(render.Pass("✓ downloaded") + "\n")
		if rows >= 8 {
			b.WriteString(render.Muted(wrap(download.Path, innerW)) + "\n" +
				definition("SHA-256", truncate(download.ChecksumSHA256, 24), innerW) + "\n")
		}
	} else if m.devkitBusy {
		b.WriteString(render.AccentText("Downloading and verifying checksum…") + "\n")
	} else if rows >= 6 {
		b.WriteString(render.Muted(wrap("Checksum and package metadata are verified before installation.", innerW)) + "\n")
	}
	if rows >= 8 && m.devkitStatus != "" && !strings.Contains(m.devkitStatus, "published devkit") {
		b.WriteString("\n" + wrap(m.devkitStatus, innerW) + "\n")
	}
	if rows >= 14 {
		b.WriteString("\n" + definition("Install to", m.options.DownloadDir, innerW) + "\n")
	}
	if rows >= 15 && entry.PRURL != "" {
		b.WriteString(definition("Pull request", entry.PRURL, innerW) + "\n")
	}
	actions := render.AccentText("d") + " download selected    " +
		render.AccentText("a") + " download this PR"
	if lipgloss.Width(actions) > innerW {
		actions = render.AccentText("d") + " download\n" +
			render.AccentText("a") + " download this PR"
	}
	return panel("Download", "", pinBottom(strings.TrimSuffix(b.String(), "\n"), actions, rows), width, height, false)
}

// --- Extensions: a card grid. Versions and compatibility are the
// decision, so they live on the card; the path lives once below.

func extensionState(status extension.Status) (string, string) {
	if !status.Supported {
		return "fail", "unsupported"
	}
	if status.Deprecated {
		return "warn", "deprecated"
	}
	return "pass", "current"
}

func (m model) extensionsPage(width, height int) string {
	innerW, rows := panelInner(width, height, true)
	action := "n new"
	if len(m.extensions) == 0 {
		content := render.Warn("No extensions found here.") + "\n\n" +
			wrap("A manifest declares the extension version, the Aither version it targets, and its compatibility contract. Deprecated compatibility still loads.", innerW) +
			"\n\n" + render.AccentText("n") + " create an extension"
		if !m.extensionsLoaded {
			content = render.AccentText("Scanning extension manifests…")
		}
		if m.extensionStatus != "" {
			content += "\n\n" + wrap(m.extensionStatus, innerW)
		}
		for _, err := range m.extensionErrors {
			content += "\n" + render.Fail("! ") + wrap(err, innerW-2)
		}
		return panel("Extensions", action, content, width, height, true)
	}

	cols := 1
	if innerW >= 132 {
		cols = 3
	} else if innerW >= 82 {
		cols = 2
	}
	cardW := (innerW - (cols-1)*2) / cols
	cardH := 9
	if rows < 14 {
		cardH = max(5, rows-4)
	}
	sel := min(max(m.sel[TabExtensions], 0), len(m.extensions)-1)
	selected := m.extensions[sel]
	detailLines := m.extensionDetailLines(selected, innerW, rows-cardH-1)
	detailH := max(5, len(detailLines)+1)
	gridRows := max(1, (rows-detailH-1)/cardH)
	startRow := sel / cols
	if startRow >= gridRows {
		startRow = startRow - gridRows + 1
	}
	var grid []string
	for row := startRow; row < startRow+gridRows; row++ {
		var cards []string
		for col := 0; col < cols; col++ {
			index := row*cols + col
			if index >= len(m.extensions) {
				cards = append(cards, exactBlock("", cardW, cardH))
				continue
			}
			cards = append(cards, m.extensionCard(m.extensions[index], cardW, cardH, index == sel))
		}
		joined := cards[0]
		for _, card := range cards[1:] {
			joined = lipgloss.JoinHorizontal(lipgloss.Top, joined, "  ", card)
		}
		grid = append(grid, joined)
		if (row+1)*cols >= len(m.extensions) {
			break
		}
	}
	detail := strings.Join(detailLines, "\n")
	content := pinBottom(strings.Join(grid, "\n"), render.Rule(innerW)+"\n"+detail, rows)
	return panel("Extensions", action, content, width, height, true)
}

// extensionDetailLines is the strip below the card grid for the
// selected extension: manifest path, state, the typed functions it
// declared when it has a declaration, and scan status. budget is
// the lines available next to one card row; the function list
// shrinks to fit it instead of pushing the grid off the panel.
func (m model) extensionDetailLines(status extension.Status, innerW, budget int) []string {
	lines := []string{
		render.Muted("Manifest  ") + truncate(status.Manifest.Path, innerW-10),
	}
	ready := ""
	if len(status.Warnings) > 0 {
		warning := status.Warnings[0]
		if len(status.Warnings) > 1 {
			warning += fmt.Sprintf(" (+%d more)", len(status.Warnings)-1)
		}
		lines = append(lines,
			render.Warn("! ")+truncate(warning, innerW-2))
	} else if status.Supported {
		ready = render.Pass("✓ ") + "ready to load"
		lines = append(lines, ready)
	}
	var trailing []string
	if m.extensionStatus != "" {
		trailing = append(trailing, truncate(m.extensionStatus, innerW))
	}
	for _, err := range m.extensionErrors {
		trailing = append(trailing, render.Fail("! ")+truncate(err, innerW-2))
	}
	functionBudget := budget - len(lines) - len(trailing)
	if functionBudget < 1 && ready != "" && len(status.Functions) > 0 {
		// The declaration matters more than the ready line when
		// the panel is short.
		lines = lines[:len(lines)-1]
		functionBudget++
	}
	lines = append(lines, extensionFunctionLines(status, innerW, functionBudget)...)
	return append(lines, trailing...)
}

// extensionFunctionLines renders the declared functions of the
// selected extension: name, parameters, and return as a signature,
// with the description when the declaration carries one.
func extensionFunctionLines(status extension.Status, innerW, budget int) []string {
	if len(status.Functions) == 0 || budget < 1 {
		return nil
	}
	entry := func(function extension.FunctionDecl, more int) string {
		line := "  " + function.Signature()
		if function.Description != "" {
			line += " · " + function.Description
		}
		if more > 0 {
			line += fmt.Sprintf(" (+%d more)", more)
		}
		return truncate(line, innerW)
	}
	if budget == 1 {
		return []string{truncate(
			"Functions: "+strings.TrimSpace(entry(status.Functions[0],
				len(status.Functions)-1)), innerW)}
	}
	lines := []string{render.Muted("Functions")}
	shown := min(len(status.Functions), budget-1)
	if shown < len(status.Functions) && budget >= 3 {
		shown = budget - 2
	}
	for i := 0; i < shown; i++ {
		more := 0
		if i == shown-1 && budget < 3 {
			more = len(status.Functions) - shown
		}
		lines = append(lines, entry(status.Functions[i], more))
	}
	if hidden := len(status.Functions) - shown; hidden > 0 && budget >= 3 {
		lines = append(lines, render.Muted(fmt.Sprintf("  +%d more", hidden)))
	}
	return lines
}

func (m model) extensionCard(status extension.Status, width, height int, selected bool) string {
	state, label := extensionState(status)
	innerW := max(12, width-4)
	title := mark(state) + " " + render.Bold(truncate(status.Manifest.Name, innerW-14))
	if gap := innerW - lipgloss.Width(title) - lipgloss.Width(label); gap >= 2 {
		title += strings.Repeat(" ", gap) + stateText(label)
	}
	content := strings.Join([]string{
		title, "",
		definition("Version", status.Manifest.Version, innerW),
		definition("Aither", status.Manifest.AitherVersion, innerW),
		definition("Compat", fmt.Sprintf("%d → runtime %d",
			status.Manifest.Compatibility, status.RuntimeCompatibility), innerW),
		definition("Entrypoint", status.Manifest.Entrypoint, innerW),
	}, "\n")
	border := render.Border
	if selected {
		border = render.Accent
	}
	return filledBox(content, width, height, 1, border)
}

// --- Service: an operations dashboard, a metrics table, and a
// conversation. The three subviews do not share a list/detail shape.

func (m model) servicePage(width, height int) string {
	subnav := m.serviceSubnav(width)
	bodyH := height - 2
	var body string
	switch m.serviceView {
	case ServiceMetrics:
		body = m.serviceMetricsPage(width, bodyH)
	case ServiceChat:
		body = m.serviceChatPage(width, bodyH)
	default:
		body = m.serviceOverviewPage(width, bodyH)
	}
	return exactBlock(subnav+"\n\n"+body, width, height)
}

func (m model) serviceSubnav(width int) string {
	parts := make([]string, len(serviceViewNames))
	keys := []string{"o", "m", "c"}
	for i, name := range serviceViewNames {
		label := keys[i] + " " + name
		if ServiceView(i) == m.serviceView {
			parts[i] = render.AccentText("[ " + label + " ]")
		} else {
			parts[i] = render.Muted("  " + label + "  ")
		}
	}
	return strings.Join(parts, "  ")
}

func kpiCard(label, value, note, kind string, width, height int) string {
	innerW := max(10, width-4)
	valueStyled := render.Bold(truncate(value, innerW))
	switch kind {
	case "pass":
		valueStyled = render.Pass(valueStyled)
	case "warn":
		valueStyled = render.Warn(valueStyled)
	case "fail":
		valueStyled = render.Fail(valueStyled)
	case "accent":
		valueStyled = render.AccentText(valueStyled)
	}
	content := render.Muted(strings.ToUpper(label)) + "\n" + valueStyled
	if note != "" {
		content += "\n" + render.Muted(truncate(note, innerW))
	}
	return filledBox(content, width, height, 1, render.Border)
}

func kpiRow(cards [][4]string, width, height int) string {
	cardW := (width - (len(cards)-1)*2) / len(cards)
	parts := make([]string, len(cards))
	for i, card := range cards {
		w := cardW
		if i == len(cards)-1 {
			w = width - cardW*(len(cards)-1) - (len(cards)-1)*2
		}
		parts[i] = kpiCard(card[0], card[1], card[2], card[3], w, height)
	}
	joined := parts[0]
	for _, part := range parts[1:] {
		joined = lipgloss.JoinHorizontal(lipgloss.Top, joined, "  ", part)
	}
	return exactBlock(joined, width, height)
}

func (m model) serviceOverviewPage(width, height int) string {
	kpiH := 6
	if height < 24 {
		kpiH = 5
	}
	serviceValue, serviceKind := "offline", "fail"
	if m.online() {
		serviceValue, serviceKind = "online", "pass"
	} else if !m.loaded {
		serviceValue, serviceKind = "connecting", "warn"
	}
	readyValue, readyKind, readyNote := "unknown", "muted", ""
	if m.loaded && m.snapshot.Healthy {
		if m.snapshot.Ready {
			readyValue, readyKind, readyNote = "ready", "pass", "providers ready"
		} else {
			readyValue, readyKind, readyNote = "not ready", "warn", m.snapshot.ReadyNote
		}
	}
	requests, errors, inflight := "—", "—", ""
	if m.snapshot.Metrics != nil {
		requests = fmt.Sprint(m.snapshot.Metrics.TotalRequests)
		errors = fmt.Sprint(m.snapshot.Metrics.ErrorRequests)
		inflight = fmt.Sprintf("%d in flight", m.snapshot.Metrics.InFlight)
	}
	errorsKind := "pass"
	if errors == "—" {
		errorsKind = "muted"
	} else if errors != "0" {
		errorsKind = "fail"
	}
	kpis := kpiRow([][4]string{
		{"Service", serviceValue, map[bool]string{true: m.pingLabel(), false: ""}[m.online()], serviceKind},
		{"Readiness", readyValue, readyNote, readyKind},
		{"Requests", requests, inflight, "accent"},
		{"Errors", errors, "", errorsKind},
	}, width, kpiH)

	restH := height - kpiH - 1
	leftW, rightW := splitWidths(width, 46, 38, 38)
	if restH < 14 {
		return exactBlock(kpis+"\n"+m.serviceHealthPanel(width, restH), width, height)
	}
	if width < 92 {
		topH := restH * 55 / 100
		return exactBlock(kpis+"\n"+m.serviceHealthPanel(width, topH)+"\n"+
			m.serviceLatencyPanel(width, restH-topH), width, height)
	}
	return exactBlock(kpis+"\n"+joinColumns(
		m.serviceHealthPanel(leftW, restH),
		m.serviceLatencyPanel(rightW, restH), leftW, rightW, restH), width, height)
}

func (m model) serviceHealthPanel(width, height int) string {
	innerW, rows := panelInner(width, height, true)
	items := m.overviewItems()
	sel := min(max(m.serviceSel[ServiceOverview], 0), len(items)-1)
	slot := 1
	if rows >= len(items)*3 {
		slot = 3
	}
	var lines []annotatedLine
	for i, it := range items {
		content := mark(it.state) + " " + fmt.Sprintf("%-14s", truncate(it.name, 14)) +
			render.Muted(truncate(it.detail, max(10, innerW-18)))
		for _, line := range rowBlock(content, innerW, i == sel, slot) {
			lines = append(lines, annotatedLine{text: line, entry: i})
		}
	}
	visible := windowLines(lines, sel, rows)
	if hint := items[sel].hint; hint != "" && items[sel].state != "pass" {
		visible = append(visible, "", render.Warn("! ")+wrap(hint, innerW-2))
	}
	return panel("Health", "r refresh", strings.Join(visible, "\n"), width, height, true)
}

func (m model) serviceLatencyPanel(width, height int) string {
	innerW, rows := panelInner(width, height, true)
	var content string
	if !m.online() {
		detail := m.snapshot.Error
		if detail == "" {
			detail = "Waiting for the service to answer /healthz."
		}
		content = render.Fail("No latency samples") + "\n\n" + wrap(detail, innerW) +
			"\n\n" + render.Muted("Polling reconnects on its own.")
	} else {
		waveRows := min(max(3, rows-4), 9)
		minMS, maxMS, totalMS, okSamples := 0.0, 0.0, 0.0, 0
		for _, sample := range m.pings {
			if !sample.ok {
				continue
			}
			if okSamples == 0 || sample.ms < minMS {
				minMS = sample.ms
			}
			maxMS = max(maxMS, sample.ms)
			totalMS += sample.ms
			okSamples++
		}
		stats := "—"
		if okSamples > 0 {
			stats = fmt.Sprintf("min %.0f · avg %.0f · max %.0f ms",
				minMS, totalMS/float64(okSamples), maxMS)
		}
		content = strings.Join(pingWaveform(m.pings, min(innerW, 96), waveRows), "\n") +
			"\n\n" + definition("Last ping", m.pingLabel(), innerW) +
			"\n" + definition("Window", stats, innerW)
	}
	return panel("Latency", "/healthz", content, width, height, false)
}

func (m model) serviceMetricsPage(width, height int) string {
	metrics := m.snapshot.Metrics
	if !m.online() || metrics == nil {
		detail := "Metrics appear when the service is online."
		if m.snapshot.Error != "" {
			detail = m.snapshot.Error
		}
		return panel("Metrics", "r refresh",
			render.Fail("Unavailable")+"\n\n"+wrap(detail, width-6), width, height, true)
	}
	kpiH := 6
	if height < 24 {
		kpiH = 5
	}
	kpis := kpiRow([][4]string{
		{"Requests", fmt.Sprint(metrics.TotalRequests), "", "accent"},
		{"Errors", fmt.Sprint(metrics.ErrorRequests), "", map[bool]string{true: "fail", false: "pass"}[metrics.ErrorRequests > 0]},
		{"In flight", fmt.Sprint(metrics.InFlight), "", "accent"},
		{"Busy rejected", fmt.Sprint(metrics.RejectedBusy), "", map[bool]string{true: "warn", false: "pass"}[metrics.RejectedBusy > 0]},
	}, width, kpiH)
	restH := height - kpiH - 1
	leftW, rightW := splitWidths(width, 62, 48, 34)
	if width < 92 {
		topH := restH * 62 / 100
		return exactBlock(kpis+"\n"+m.routesPanel(width, topH)+"\n"+
			m.chatOpsPanel(width, restH-topH), width, height)
	}
	return exactBlock(kpis+"\n"+joinColumns(
		m.routesPanel(leftW, restH), m.chatOpsPanel(rightW, restH),
		leftW, rightW, restH), width, height)
}

func (m model) routesPanel(width, height int) string {
	innerW, rows := panelInner(width, height, true)
	metrics := m.snapshot.Metrics
	if len(metrics.Requests) == 0 {
		return panel("Routes", "", render.Muted("No requests recorded yet."), width, height, true)
	}
	sel := min(max(m.serviceSel[ServiceMetrics], 0), len(metrics.Requests)-1)
	var maxCount int64 = 1
	for _, route := range metrics.Requests {
		maxCount = max(maxCount, route.Count)
	}
	slot := 1
	if rows >= len(metrics.Requests)*3+1 {
		slot = 3
	}
	lines := []annotatedLine{{text: render.Muted(fmt.Sprintf("%-28s %6s %8s", "ROUTE", "STATUS", "COUNT")), entry: -1}}
	for i, route := range metrics.Requests {
		state := "pass"
		if route.Status >= 500 {
			state = "fail"
		} else if route.Status >= 400 {
			state = "warn"
		}
		barW := 14
		if innerW < 58 {
			barW = 0
		}
		bar := ""
		if barW > 0 {
			filled := int(route.Count * int64(barW) / maxCount)
			bar = "  " + render.AccentText(strings.Repeat("█", filled)) +
				render.Dim(strings.Repeat("░", barW-filled))
		}
		content := mark(state) + " " + fmt.Sprintf("%-26s %6d %8d",
			truncate(route.Route, 26), route.Status, route.Count) + bar
		for _, line := range rowBlock(content, innerW, i == sel, slot) {
			lines = append(lines, annotatedLine{text: line, entry: i})
		}
	}
	return panel("Routes", "", strings.Join(windowLines(lines, sel, rows), "\n"), width, height, true)
}

func (m model) chatOpsPanel(width, height int) string {
	innerW, _ := panelInner(width, height, true)
	metrics := m.snapshot.Metrics
	if len(metrics.ChatOperations) == 0 {
		return panel("Chat operations", "", render.Muted("No chat operations recorded yet."), width, height, false)
	}
	var lines []string
	for _, op := range metrics.ChatOperations {
		lines = append(lines,
			render.Bold(truncate(op.Route, innerW)),
			render.Muted(fmt.Sprintf("%s · %d", op.Result, op.Count)), "")
	}
	return panel("Chat operations", "", strings.Join(lines, "\n"), width, height, false)
}

func (m model) serviceChatPage(width, height int) string {
	innerW, rows := panelInner(width, height, true)
	inputH := 3
	transcriptRows := max(3, rows-inputH-1)
	var lines []string
	if len(m.chatLines) == 0 {
		lines = append(lines, render.Muted("Ask the running service something. The answer streams here."))
	}
	for _, line := range m.chatLines {
		label := render.AccentText("you")
		if line.role == "aither" {
			label = render.Pass("aither")
		}
		text := line.text
		if text == "" && m.chatBusy {
			text = "…"
		}
		parts := strings.Split(wrap(text, max(20, innerW-10)), "\n")
		for i, part := range parts {
			if i == 0 {
				lines = append(lines, fmt.Sprintf("%-8s %s", label, part))
			} else {
				lines = append(lines, strings.Repeat(" ", 9)+part)
			}
		}
		lines = append(lines, "")
	}
	if m.chatMeta != "" {
		lines = append(lines, render.Muted(truncate(m.chatMeta, innerW)))
	}
	if len(lines) > transcriptRows {
		lines = lines[len(lines)-transcriptRows:]
	}
	chatInput := m.chatInput
	if lipgloss.Width(chatInput) > innerW-6 {
		runes := []rune(chatInput)
		keep := max(1, innerW-7)
		if keep < len(runes) {
			chatInput = "…" + string(runes[len(runes)-keep:])
		}
	}
	prompt := "› " + chatInput
	if m.chatTyping {
		prompt += render.AccentText("▌")
	} else if m.chatInput == "" {
		prompt += render.Muted("press enter to type")
	}
	input := selectedOutline(prompt, innerW)
	content := exactBlock(strings.Join(lines, "\n"), innerW, transcriptRows) +
		"\n" + strings.Join(input, "\n")
	action := "read-only"
	if m.chatBusy {
		action = "streaming"
	}
	return panel("Chat", action, content, width, height, true)
}

// --- Doctor: one grouped checklist. Nothing is repeated in a
// second detail pane; the selected hint gets one strip below.

func (m model) doctorPage(width, height int) string {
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
	summaryH := 3
	barW := max(12, min(42, width/3))
	filled := 0
	if len(m.checks) > 0 {
		filled = pass * barW / len(m.checks)
	}
	summary := render.Bold(fmt.Sprintf("%d/%d pass", pass, len(m.checks))) + "  " +
		render.Pass(strings.Repeat("━", filled)) + render.Dim(strings.Repeat("─", barW-filled)) +
		"  " + render.Muted(fmt.Sprintf("%d warn · %d fail", warn, fail))
	if m.doctorRun {
		summary += "  " + render.AccentText("running…")
	}
	groupsH := height - summaryH
	var groups string
	if groupsH < 18 {
		groups = m.doctorGroupPanel("Checks", m.checks, 0, width, groupsH)
	} else if width < 92 {
		topH := groupsH / 2
		groups = m.doctorGroupPanel("Development", m.checks[:5], 0, width, topH) + "\n" +
			m.doctorGroupPanel("Service", m.checks[5:], 5, width, groupsH-topH)
	} else {
		leftW, rightW := splitWidths(width, 50, 42, 42)
		groups = joinColumns(
			m.doctorGroupPanel("Development", m.checks[:5], 0, leftW, groupsH),
			m.doctorGroupPanel("Service", m.checks[5:], 5, rightW, groupsH),
			leftW, rightW, groupsH)
	}
	return exactBlock(summary+"\n\n"+groups, width, height)
}

func (m model) doctorGroupPanel(title string, checks []checkState, offset, width, height int) string {
	innerW, rows := panelInner(width, height, true)
	sel := m.sel[TabDoctor]
	slot := 1
	if rows >= len(checks)*3+2 {
		slot = 3
	}
	var lines []annotatedLine
	for i, check := range checks {
		index := offset + i
		right := check.state
		if check.latency > 0 {
			right = check.latency.Round(time.Millisecond).String()
		}
		nameW := min(18, max(14, innerW/3))
		if innerW >= 42 {
			nameW = 18
		}
		content := mark(check.state) + " " + fmt.Sprintf("%-*s", nameW, truncate(check.name, nameW)) +
			render.Muted(truncate(check.detail, max(8, innerW-nameW-len(right)-9)))
		if gap := innerW - 4 - lipgloss.Width(content) - len(right); gap >= 2 {
			content += strings.Repeat(" ", gap) + stateText(right)
		}
		for _, line := range rowBlock(content, innerW, index == sel, slot) {
			lines = append(lines, annotatedLine{text: line, entry: index})
		}
		if index == sel && check.hint != "" && check.state != "pass" {
			lines = append(lines, annotatedLine{
				text: "  " + render.Warn("! ") + truncate(check.hint, innerW-4), entry: index})
		}
	}
	action := ""
	if title == "Development" {
		action = "git · gh · Packages"
	}
	return panel(title, action, strings.Join(windowLines(lines, sel, rows), "\n"), width, height, true)
}

// --- Modal popup: filter, scaffold, and help share one centered
// overlay so typing always has a visible field and live context.

func (m model) modal() string {
	switch {
	case m.help:
		width := min(max(52, m.width*62/100), max(24, m.width-4))
		content := m.helpText(width - 6)
		maxLines := max(3, m.height-7)
		if lines := strings.Split(content, "\n"); len(lines) > maxLines {
			content = strings.Join(lines[:maxLines], "\n") +
				"\n" + render.Muted("... esc closes help")
		}
		return modalBox("Help", content, width)
	case m.tab == TabDevkits && m.devkitFiltering:
		return m.filterModal()
	case m.tab == TabExtensions && m.installTyping:
		width := min(max(52, m.width*48/100), max(24, m.width-4))
		content := inputField(m.installInput, "official extension name", width-6) +
			"\n\n" + render.Muted("Installs into extensions/ with checksum and dependency verification. Existing installs are not overwritten.") +
			"\n\n" + render.Muted("enter install · esc cancel")
		return modalBox("Install official extension", content, width)
	case m.tab == TabExtensions && m.scaffoldTyping:
		width := min(max(52, m.width*48/100), max(24, m.width-4))
		content := inputField(m.scaffoldInput, "extensions/my-extension", width-6) +
			"\n\n" + render.Muted("Creates manifest.lua, functions.lua, and the extension entrypoint.") +
			"\n\n" + render.Muted("enter create · esc cancel")
		return modalBox("New extension", content, width)
	default:
		return ""
	}
}

func inputField(value, placeholder string, width int) string {
	text := value
	if text == "" {
		text = render.Muted(placeholder)
	} else if lipgloss.Width(text) > width-6 {
		runes := []rune(text)
		keep := max(1, width-7)
		if keep < len(runes) {
			text = "…" + string(runes[len(runes)-keep:])
		}
	}
	return strings.Join(selectedOutline(render.AccentText("› ")+text+render.AccentText("▌"), width), "\n")
}

func modalBox(title, content string, width int) string {
	body := render.Bold(title) + "\n\n" + content
	return filledBox(body, width, strings.Count(body, "\n")+5, 2, render.Accent)
}

func (m model) filterModal() string {
	width := min(max(58, m.width*52/100), max(24, m.width-4))
	innerW := width - 6
	entries := m.filteredDevkits()
	var b strings.Builder
	b.WriteString(inputField(m.devkitFilterEdit, "PR, package, author, title, or commit", innerW))
	b.WriteString("\n\n")
	if len(entries) == 0 {
		b.WriteString(render.Warn("No matches") + render.Muted(" · ctrl+u clears the filter"))
	} else {
		b.WriteString(render.Muted(fmt.Sprintf("%d match(es)", len(entries))) + "\n")
		sel := min(max(m.sel[TabDevkits], 0), len(entries)-1)
		visible := 5
		if m.height < 18 {
			visible = 1
		} else if m.height < 24 {
			visible = 2
		}
		start := max(0, min(sel-2, len(entries)-visible))
		end := min(len(entries), start+visible)
		for i := start; i < end; i++ {
			entry := entries[i]
			line := fmt.Sprintf("PR #%d  %-18s %s", entry.PRNumber,
				truncate(entry.ID, 18), render.Muted(entry.PRState+" · "+entry.Version))
			if i == sel {
				b.WriteString("\n" + strings.Join(selectedOutline(render.Bold(line), innerW), "\n"))
			} else {
				b.WriteString("\n  " + line)
			}
		}
	}
	b.WriteString("\n\n" + render.Muted("↑↓ select · enter keep filter · esc cancel · ctrl+u clear"))
	return modalBox("Filter devkits", b.String(), width)
}

type ansiCell struct {
	text  string
	style string
	width int
}

var sgrPattern = regexp.MustCompile(`^\x1b\[([0-9;]*)m`)

func parseANSILine(line string) []ansiCell {
	var cells []ansiCell
	var active []string
	for len(line) > 0 {
		if match := sgrPattern.FindStringSubmatch(line); match != nil {
			if match[1] == "0" || match[1] == "" {
				active = nil
			} else {
				active = append(active, match[0])
			}
			line = line[len(match[0]):]
			continue
		}
		r := []rune(line)[0]
		text := string(r)
		line = line[len(text):]
		cells = append(cells, ansiCell{
			text: text, style: strings.Join(active, ""),
			width: max(1, lipgloss.Width(text)),
		})
	}
	return cells
}

func renderCells(cells []ansiCell) string {
	var b strings.Builder
	style := ""
	for _, cell := range cells {
		if cell.style != style {
			if style != "" {
				b.WriteString("\x1b[0m")
			}
			b.WriteString(cell.style)
			style = cell.style
		}
		b.WriteString(cell.text)
	}
	if style != "" {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

func spliceLine(line, overlay string, x, overlayW, width int) string {
	cells := parseANSILine(line)
	var left, right []ansiCell
	pos := 0
	for _, cell := range cells {
		switch {
		case pos+cell.width <= x:
			left = append(left, cell)
		case pos >= x+overlayW:
			right = append(right, cell)
		}
		pos += cell.width
	}
	leftW := 0
	for _, cell := range left {
		leftW += cell.width
	}
	rightW := 0
	for _, cell := range right {
		rightW += cell.width
	}
	return renderCells(left) + strings.Repeat(" ", max(0, x-leftW)) + overlay +
		strings.Repeat(" ", max(0, width-x-overlayW-rightW)) + renderCells(right)
}

func overlayCenter(frame, popup string, width, height int) string {
	if popup == "" {
		return frame
	}
	frameLines := strings.Split(frame, "\n")
	popupLines := strings.Split(popup, "\n")
	popupW := 0
	for _, line := range popupLines {
		popupW = max(popupW, lipgloss.Width(line))
	}
	x := max(0, (width-popupW)/2)
	y := max(0, (height-len(popupLines))/2)
	for i, popupLine := range popupLines {
		if y+i >= len(frameLines) {
			break
		}
		frameLines[y+i] = spliceLine(frameLines[y+i], popupLine, x, popupW, width)
	}
	return strings.Join(frameLines, "\n")
}
