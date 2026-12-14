package tui

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Calm nocturnal palette: muted tones, zero neon glare, high contrast reserved for real errors.
var (
	colBlack    = lipgloss.Color("#111116")
	colSurface  = lipgloss.Color("#1c1c24")
	colBorder   = lipgloss.Color("#3a3a48")
	colWhite    = lipgloss.Color("#e8e8ee")
	colText     = lipgloss.Color("#d0d0da")
	colMuted    = lipgloss.Color("#888898")
	colBarEmpty = lipgloss.Color("#282832")

	colTeal     = lipgloss.Color("#78b7c5") // Calm primary accent (headers, active tab, values)
	colLavender = lipgloss.Color("#a9a4d6") // Calm secondary accent (keys, services, users)

	// Muted semantic colors (bright coral-red #ff5f5f guarantees visibility in 16/256/truecolor terminals):
	colGreen = lipgloss.Color("#7ab87a") // OK / Bien
	colAmber = lipgloss.Color("#d4a259") // Advertencia / Moderado
	colRed   = lipgloss.Color("#ff5f5f") // Error / Crítico (ANSI 203, never maps to dark/black)

	styleTitle    = lipgloss.NewStyle().Foreground(colTeal).Bold(true)
	styleDim      = lipgloss.NewStyle().Foreground(colMuted)
	styleText     = lipgloss.NewStyle().Foreground(colText)
	styleBold     = lipgloss.NewStyle().Foreground(colWhite).Bold(true)
	styleTeal     = lipgloss.NewStyle().Foreground(colTeal)
	styleTealBold = lipgloss.NewStyle().Foreground(colTeal).Bold(true)
	styleLavender = lipgloss.NewStyle().Foreground(colLavender)
	styleGreen    = lipgloss.NewStyle().Foreground(colGreen).Bold(true)
	styleAmber    = lipgloss.NewStyle().Foreground(colAmber).Bold(true)
	styleRed      = lipgloss.NewStyle().Foreground(colRed).Bold(true)

	styleTabActive = lipgloss.NewStyle().
			Background(colTeal).
			Foreground(colBlack).
			Bold(true).
			Padding(0, 1)

	styleTabInactive = lipgloss.NewStyle().
				Foreground(colMuted).
				Padding(0, 1)

	stylePillInfo = lipgloss.NewStyle().
			Foreground(colGreen).
			Bold(true)

	stylePillWarn = lipgloss.NewStyle().
			Background(colAmber).
			Foreground(colBlack).
			Bold(true).
			Padding(0, 1)

	stylePillErr = lipgloss.NewStyle().
			Background(colRed).
			Foreground(colWhite).
			Bold(true).
			Padding(0, 1)

	stylePillDebug = lipgloss.NewStyle().
			Foreground(colLavender)

	styleFooter = lipgloss.NewStyle().
			Foreground(colText).
			Background(colSurface).
			Padding(0, 1)
)

// RenderBox renders a bordered panel with exact height clamping (never overflows vertically).
func RenderBox(title, body string, width, height int) string {
	if width < 12 {
		width = 12
	}
	if height < 3 {
		height = 3
	}
	innerH := height - 2
	innerW := width - 4
	if innerW < 6 {
		innerW = 6
	}

	rawLines := strings.Split(body, "\n")
	if len(rawLines) > innerH {
		rawLines = rawLines[:innerH]
	}
	lineClip := lipgloss.NewStyle().MaxWidth(innerW)
	for i, ln := range rawLines {
		rawLines[i] = lineClip.Render(ln)
	}
	for len(rawLines) < innerH {
		rawLines = append(rawLines, "")
	}

	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colBorder).
		Padding(0, 1).
		Width(width - 2).
		Height(innerH)
	rendered := box.Render(strings.Join(rawLines, "\n"))

	lines := strings.Split(rendered, "\n")
	if len(lines) > 0 && title != "" {
		bStyle := lipgloss.NewStyle().Foreground(colBorder)
		topTitle := " " + styleTealBold.Render(title) + " "
		rem := width - 3 - lipgloss.Width(topTitle)
		if rem < 1 {
			rem = 1
		}
		lines[0] = bStyle.Render("╭─") + topTitle + bStyle.Render(strings.Repeat("─", rem)+"╮")
	}
	return strings.Join(lines, "\n")
}

// RenderBar draws a sleek horizontal progress bar with muted semantic coloring.
func RenderBar(pct float64, width int, fillColor lipgloss.Color) string {
	if width < 6 {
		width = 6
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int(math.Round((pct / 100.0) * float64(width)))
	if filled > width {
		filled = width
	}
	fillStr := lipgloss.NewStyle().Foreground(fillColor).Render(strings.Repeat("█", filled))
	emptyStr := lipgloss.NewStyle().Foreground(colBarEmpty).Render(strings.Repeat("─", width-filled))
	return fillStr + emptyStr
}

// UsageColor returns soft sage (<65%), warm amber (65-85%), or coral red (>85%).
func UsageColor(pct float64) lipgloss.Color {
	switch {
	case pct >= 85:
		return colRed
	case pct >= 65:
		return colAmber
	default:
		return colGreen
	}
}

// UsageStyle returns the matching lipgloss style for a usage percentage.
func UsageStyle(pct float64) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(UsageColor(pct)).Bold(pct >= 65)
}

// RenderLevelBadge renders calm INFO text, amber WARN badge, or high-contrast red ERR badge.
func RenderLevelBadge(level string) string {
	switch strings.ToUpper(level) {
	case "ERROR":
		return stylePillErr.Render("ERR ")
	case "WARN":
		return stylePillWarn.Render("WARN")
	case "DEBUG":
		return stylePillDebug.Render(" DBG  ")
	default:
		return stylePillInfo.Render(" INFO ")
	}
}

// PadRight pads or truncates a plain string to exact rune width BEFORE applying ANSI styles.
func PadRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	t := Truncate(s, width)
	rLen := len([]rune(t))
	if rLen < width {
		return t + strings.Repeat(" ", width-rLen)
	}
	return t
}

// PadLeft pads a plain string on the left to exact rune width BEFORE applying ANSI styles.
func PadLeft(s string, width int) string {
	if width <= 0 {
		return ""
	}
	rLen := len([]rune(s))
	if rLen < width {
		return strings.Repeat(" ", width-rLen) + s
	}
	return s
}

// Truncate clips a plain string safely to max runes.
func Truncate(s string, max int) string {
	if max <= 1 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// FormatRate formats bytes/sec into readable KB/s or MB/s.
func FormatRate(bps float64) string {
	if bps >= 1024*1024 {
		return fmt.Sprintf("%.1f MB/s", bps/(1024*1024))
	}
	return fmt.Sprintf("%.1f KB/s", bps/1024)
}

// FormatBytes formats bytes dynamically into B, KB, MB, GB, or TB.
func FormatBytes(b int64) string {
	const (
		kb = 1024.0
		mb = kb * 1024.0
		gb = mb * 1024.0
		tb = gb * 1024.0
	)
	v := float64(b)
	switch {
	case v >= tb:
		return fmt.Sprintf("%.2f TB", v/tb)
	case v >= gb:
		return fmt.Sprintf("%.2f GB", v/gb)
	case v >= mb:
		return fmt.Sprintf("%.1f MB", v/mb)
	case v >= kb:
		return fmt.Sprintf("%.1f KB", v/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
