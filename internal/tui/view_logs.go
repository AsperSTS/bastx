package tui

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"bastx/internal/collectors"
)

var reLogKV = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.-]*)=("[^"]*"|\S+)`)

func (m Model) viewLogs(w, h int) string {
	appNames := []string{"Ambas", "WebApp", "API"}
	var appChips []string
	for i, name := range appNames {
		if i == m.logAppFilter {
			appChips = append(appChips, styleTabActive.Render(name))
		} else {
			appChips = append(appChips, styleDim.Render(name))
		}
	}

	vistaLabel := "Dividida"
	if !m.logSplit {
		vistaLabel = "Unificada"
	}
	vistaChip := styleTabActive.Render(vistaLabel)

	lvlChip := styleText.Render(m.logLevel)
	switch m.logLevel {
	case "INFO":
		lvlChip = styleGreen.Render("INFO")
	case "WARN":
		lvlChip = styleAmber.Render("WARN")
	case "ERROR":
		lvlChip = styleRed.Render("ERROR")
	}

	searchTxt := "/ buscar"
	if m.filtering {
		searchTxt = styleTealBold.Render("/ " + m.logFilter + "█")
	} else if m.logFilter != "" {
		searchTxt = styleTealBold.Render("/ " + m.logFilter)
	} else {
		searchTxt = styleDim.Render(searchTxt)
	}

	toolbar := fmt.Sprintf("Apps(a): %s  │  Vista(v): %s  │  Nivel(l): %s  │  %s",
		strings.Join(appChips, " "),
		vistaChip,
		lvlChip,
		searchTxt,
	)
	toolbarBox := RenderBox("FILTROS", toolbar, w, 3)

	remH := h - 3
	if remH < 6 {
		remH = 6
	}

	if !m.logSplit {
		all := m.filteredAllLogs()
		rows := renderWrappedLogs(all, remH-2, m.logScroll, m.logFollow, w-5)
		title := fmt.Sprintf("TODOS LOS LOGS (%d)", len(all))
		return lipgloss.JoinVertical(lipgloss.Left, toolbarBox, RenderBox(title, rows, w, remH))
	}

	appH := (remH * 54) / 100
	if appH < 5 {
		appH = 5
	}
	infraH := remH - appH
	if infraH < 4 {
		infraH = 4
	}

	// Top APPS section: side-by-side split (WEBAPP | API) when Apps=Ambas, or full-width single app.
	var topRow string
	switch m.logAppFilter {
	case 1:
		webLogs := m.filteredByApp("webapp")
		rows := renderWrappedLogs(webLogs, appH-2, m.logScroll, m.logFollow, w-5)
		if len(webLogs) == 0 {
			rows = styleDim.Render("Sin eventos de WebApp.")
		}
		topRow = RenderBox(fmt.Sprintf("WEBAPP (%d)", len(webLogs)), rows, w, appH)
	case 2:
		apiLogs := m.filteredByApp("api")
		rows := renderWrappedLogs(apiLogs, appH-2, m.logScroll, m.logFollow, w-5)
		if len(apiLogs) == 0 {
			rows = styleDim.Render("Sin eventos de API.")
		}
		topRow = RenderBox(fmt.Sprintf("API (%d)", len(apiLogs)), rows, w, appH)
	default:
		leftW := w / 2
		rightW := w - leftW
		webLogs := m.filteredByApp("webapp")
		apiLogs := m.filteredByApp("api")

		webRows := renderWrappedLogs(webLogs, appH-2, m.logScroll, m.logFollow, leftW-5)
		if len(webLogs) == 0 {
			webRows = styleDim.Render("Sin eventos de WebApp.")
		}
		apiRows := renderWrappedLogs(apiLogs, appH-2, m.logScroll, m.logFollow, rightW-5)
		if len(apiLogs) == 0 {
			apiRows = styleDim.Render("Sin eventos de API.")
		}
		webBox := RenderBox(fmt.Sprintf("WEBAPP (%d)", len(webLogs)), webRows, leftW, appH)
		apiBox := RenderBox(fmt.Sprintf("API (%d)", len(apiLogs)), apiRows, rightW, appH)
		topRow = lipgloss.JoinHorizontal(lipgloss.Top, webBox, apiBox)
	}

	infraLogs := m.filteredInfraLogs()
	infraRows := renderWrappedLogs(infraLogs, infraH-2, m.infraScroll, m.infraScroll == 0, w-5)
	if len(infraLogs) == 0 {
		infraRows = styleDim.Render("Sin eventos de infraestructura.")
	}
	botBox := RenderBox(fmt.Sprintf("INFRAESTRUCTURA / SSH / CLOUDFLARE (%d)", len(infraLogs)), infraRows, w, infraH)

	return lipgloss.JoinVertical(lipgloss.Left, toolbarBox, topRow, botBox)
}

// colorizeLogChunk highlights key=value pairs cleanly (strictly matching 3-digit HTTP codes, never port numbers).
func colorizeLogChunk(chunk string) string {
	idxs := reLogKV.FindAllStringSubmatchIndex(chunk, -1)
	if len(idxs) == 0 {
		return styleText.Render(chunk)
	}
	var b strings.Builder
	last := 0
	for _, loc := range idxs {
		if loc[0] > last {
			b.WriteString(styleBold.Render(chunk[last:loc[0]]))
		}
		key := chunk[loc[2]:loc[3]]
		val := chunk[loc[4]:loc[5]]
		valStyle := styleTeal
		low := strings.ToLower(strings.Trim(val, `"`))
		is3Digit := len(low) == 3 && low[0] >= '0' && low[0] <= '9' && low[1] >= '0' && low[1] <= '9' && low[2] >= '0' && low[2] <= '9'
		switch {
		case low == "true" || low == "ok" || low == "pass" || (is3Digit && low[0] == '2'):
			valStyle = styleGreen
		case low == "false" || low == "warn" || (is3Digit && low[0] == '4'):
			valStyle = styleAmber
		case low == "error" || low == "fail" || (is3Digit && low[0] == '5'):
			valStyle = styleRed
		}
		b.WriteString(styleLavender.Render(key) + styleDim.Render("=") + valStyle.Render(val))
		last = loc[1]
	}
	if last < len(chunk) {
		b.WriteString(styleText.Render(chunk[last:]))
	}
	return b.String()
}

// renderWrappedLogs word-wraps and renders ONLY the visible window of entries
// (bottom-up reverse walk), so cost is O(maxRows + scroll) instead of O(all
// logs) — critical when a Meta webhook burst floods the stream while the
// dental system is in use.
func renderWrappedLogs(entries []collectors.LogEntry, maxRows, scroll int, follow bool, contentW int) string {
	if maxRows < 1 {
		maxRows = 1
	}
	if len(entries) == 0 {
		return ""
	}
	if contentW < 30 {
		contentW = 30
	}

	compact := contentW < 62
	prefixW := 28
	if compact {
		prefixW = 16
	}
	textW := contentW - prefixW - 2
	if textW < 12 {
		textW = 12
	}
	indent := strings.Repeat(" ", prefixW)

	renderEntry := func(e collectors.LogEntry) []string {
		ts := styleDim.Render(PadRight(e.Timestamp, 8))
		badge := RenderLevelBadge(e.Level)
		src := styleLavender.Render(PadRight(e.Source, 11))

		fullPlain := e.Message
		if e.Meta != "" {
			fullPlain += "  " + e.Meta
		}
		var rows []string
		for wi, chunk := range WrapText(fullPlain, textW) {
			colored := colorizeLogChunk(chunk)
			if wi == 0 {
				if compact {
					rows = append(rows, fmt.Sprintf("%s %s %s", ts, badge, colored))
				} else {
					rows = append(rows, fmt.Sprintf("%s %s %s %s", ts, badge, src, colored))
				}
			} else {
				rows = append(rows, indent+colored)
			}
		}
		return rows
	}

	// rows is BOTTOM-UP: index 0 is the newest visual row. We wrap only as many
	// entries as the window (maxRows + scroll) can ever display.
	var rows []string
	needed := maxRows + scroll
	for j := len(entries) - 1; j >= 0 && len(rows) < needed; j-- {
		rows = append(rows, renderEntry(entries[j])...)
		if j > 0 {
			rows = append(rows, "")
		}
	}
	total := len(rows)

	effScroll := scroll
	if effScroll > total-maxRows {
		effScroll = total - maxRows
	}
	if effScroll < 0 {
		effScroll = 0
	}

	sb := RenderScrollbar(total, maxRows, effScroll, maxRows)

	var out []string
	for i := 0; i < maxRows; i++ {
		// Display is top-down: walk the bottom-up slice backwards.
		r := effScroll + maxRows - 1 - i
		if r >= 0 && r < total {
			ln := rows[r]
			pad := contentW - lipgloss.Width(ln)
			if pad < 1 {
				pad = 1
			}
			out = append(out, ln+strings.Repeat(" ", pad)+sb[i])
		} else {
			out = append(out, strings.Repeat(" ", contentW)+sb[i])
		}
	}
	_ = follow
	return strings.Join(out, "\n")
}
