package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"bastx/internal/collectors"
)

var (
	scaleSamples = []int{60, 300, 600} // 1 Minuto (60s), 5 Minutos (300s), 10 Minutos (600s) at 1s tick
	scaleLabels  = []string{"1 Minuto", "5 Minutos", "10 Minutos"}
)

// systemTopH returns the top (charts) height of the Sistema tab, guaranteed to
// leave the 7 rows PROCESOS needs even on very short terminals.
func systemTopH(h int) int {
	topH := 13
	if h < 24 {
		topH = 10
	}
	if topH > h-7 {
		topH = h - 7
	}
	if topH < 6 {
		topH = 6
	}
	return topH
}

func (m Model) viewSystem(w, h int) string {
	topH := systemTopH(h)
	botH := h - topH
	if botH < 7 {
		botH = 7
	}

	leftW := (w * 60) / 100
	rightW := w - leftW
	s := m.sysSnap

	winSize := scaleSamples[m.chartScale]
	chartH := topH - 4
	if chartH < 4 {
		chartH = 4
	}

	var chartLines []string
	var chartHeader string
	var winRes TimeWindowResult
	var metricTitle string

	// Clickable metric & window controls
	metricPills := func(active int) string {
		names := []string{"CPU", "RAM", "Red"}
		parts := make([]string, 3)
		for i, n := range names {
			if i == active {
				parts[i] = styleTabActive.Render(n)
			} else {
				parts[i] = styleDim.Render("[" + n + "]")
			}
		}
		return strings.Join(parts, " ")
	}
	scaleBtn := styleTealBold.Render("[" + scaleLabels[m.chartScale] + "]")
	panBtns := styleDim.Render("[←] [→]")

	switch m.chartMetric {
	case 1:
		// RAM: Vertical Spectrum Bars (signal.spectrum style) zoomed to detect micro-variations + 0-100% ref
		metricTitle = "HISTORIAL RAM"
		winRes = SliceTimeWindow(s.RAMHistory, s.SampleTimes, winSize, m.chartPan)
		var minV, maxV float64
		chartLines, minV, maxV = RenderSpectrumChart(winRes.Values, leftW-4, chartH)
		curRAM := pctOf(s.RAMUsedMiB, s.RAMTotalMiB)
		chartHeader = fmt.Sprintf("%s  %s  %s %s  %s %s  %s",
			metricPills(1),
			scaleBtn,
			styleDim.Render("Actual:"), UsageStyle(curRAM).Render(fmt.Sprintf("%.1f%%/100", curRAM)),
			styleDim.Render("Rango:"), styleTeal.Render(fmt.Sprintf("%.1f-%.1f%%", minV, maxV)),
			panBtns,
		)

	case 2:
		// RED: Braille chart with separate ↓ RX (green) and ↑ TX (teal) + amber/red high spikes
		metricTitle = "HISTORIAL RED"
		tot := make([]float64, len(s.NetRxHistory))
		for i := range tot {
			tx := 0.0
			if i < len(s.NetTxHistory) {
				tx = s.NetTxHistory[i]
			}
			tot[i] = s.NetRxHistory[i] + tx
		}
		winRes = SliceTimeWindow(tot, s.SampleTimes, winSize, m.chartPan)
		rxWin := SliceTimeWindow(s.NetRxHistory, s.SampleTimes, winSize, m.chartPan).Values
		txWin := SliceTimeWindow(s.NetTxHistory, s.SampleTimes, winSize, m.chartPan).Values
		chartLines, _ = RenderBrailleChart(winRes.Values, rxWin, txWin, false, leftW-4, chartH, "K")

		maxRx := slicePeak(rxWin)
		maxTx := slicePeak(txWin)
		chartHeader = fmt.Sprintf("%s  %s  %s  %s  %s",
			metricPills(2),
			scaleBtn,
			styleGreen.Render("↓ "+FormatRate(maxRx*1024)),
			styleTealBold.Render("↑ "+FormatRate(maxTx*1024)),
			panBtns,
		)

	default:
		// CPU: Bold Braille line chart with threshold colors (green/amber/red)
		metricTitle = "HISTORIAL CPU"
		winRes = SliceTimeWindow(s.CPUHistory, s.SampleTimes, winSize, m.chartPan)
		var peak float64
		chartLines, peak = RenderBrailleChart(winRes.Values, nil, nil, true, leftW-4, chartH, "%")
		chartHeader = fmt.Sprintf("%s  %s  %s %s  %s",
			metricPills(0),
			scaleBtn,
			styleDim.Render("MAX:"), UsageStyle(peak).Render(fmt.Sprintf("%.1f%%", peak)),
			panBtns,
		)
	}

	// Crisp wall-clock CDMX X-axis labels that NEVER truncate
	leftTimeLbl := "Hace " + scaleLabels[m.chartScale]
	rightTimeLbl := "Ahora"
	if !winRes.StartTime.IsZero() && !winRes.EndTime.IsZero() {
		leftTimeLbl = FormatClockHMS(winRes.StartTime)
		if winRes.ActualPan > 0 {
			rightTimeLbl = FormatClockHMS(winRes.EndTime)
		} else {
			rightTimeLbl = FormatClockHMS(winRes.EndTime) + " (en vivo)"
		}
	}
	innerAxisW := leftW - 4 - 6 // box padding + "     └"
	dashCount := innerAxisW - len([]rune(leftTimeLbl)) - len([]rune(rightTimeLbl)) - 4
	if dashCount < 2 {
		dashCount = 2
	}
	timeAxis := styleDim.Render("     └ " + leftTimeLbl + " " + strings.Repeat("─", dashCount) + " " + rightTimeLbl)

	leftLines := append([]string{chartHeader}, chartLines...)
	leftLines = append(leftLines, timeAxis)
	leftBox := RenderBox(metricTitle, strings.Join(leftLines, "\n"), leftW, topH)

	// Top-right: RECURSOS Y RED (consistent ↓ green / ↑ teal everywhere)
	ramPct := pctOf(s.RAMUsedMiB, s.RAMTotalMiB)
	swapPct := pctOf(s.SwapUsedMiB, s.SwapTotalMiB)
	diskPct := pctOf(s.DiskUsedGiB, s.DiskTotalGiB)
	barW := maxInt(8, rightW-24)

	rightLines := []string{
		fmt.Sprintf("%s %s %4.0f%%", styleBold.Render("CPU "), RenderBar(s.CPUPct, barW, UsageColor(s.CPUPct)), s.CPUPct),
		fmt.Sprintf("%s %s %4.0f%%", styleBold.Render("RAM "), RenderBar(ramPct, barW, UsageColor(ramPct)), ramPct),
		fmt.Sprintf("%s %s %4.0f%%", styleBold.Render("Swap"), RenderBar(swapPct, barW, UsageColor(swapPct)), swapPct),
		fmt.Sprintf("%s %s %4.0f%%", styleBold.Render("Disc"), RenderBar(diskPct, barW, UsageColor(diskPct)), diskPct),
		styleDim.Render(fmt.Sprintf("Carga: %.2f / %.2f / %.2f  Activo: %s", s.Load1, s.Load5, s.Load15, collectors.FormatDuration(s.Uptime))),
		styleDim.Render(strings.Repeat("─", maxInt(10, rightW-4))),
		fmt.Sprintf("%s %s  %s",
			styleBold.Render(PadRight("Total red", 11)),
			styleGreen.Render("↓ "+PadLeft(FormatRate(s.TotalRxBPS), 9)),
			styleTealBold.Render("↑ "+PadLeft(FormatRate(s.TotalTxBPS), 9)),
		),
	}
	for _, iface := range s.NetIfaces {
		rightLines = append(rightLines, fmt.Sprintf("%s %s  %s",
			styleLavender.Render(PadRight(iface.Name, 11)),
			styleGreen.Render("↓ "+PadLeft(FormatRate(iface.RxBytesPS), 9)),
			styleTeal.Render("↑ "+PadLeft(FormatRate(iface.TxBytesPS), 9)),
		))
	}
	rightBox := RenderBox("RECURSOS Y RED", strings.Join(rightLines, "\n"), rightW, topH)

	topRow := lipgloss.JoinHorizontal(lipgloss.Top, leftBox, rightBox)

	// Bottom: PROCESOS CON COLORES + SCROLLBAR
	cmdW := maxInt(16, w-62)
	hdr := styleTealBold.Render(fmt.Sprintf("%s %s %s %s %s %s  %s",
		PadRight("PID", 7),
		PadRight("USUARIO", 10),
		PadRight("PROCESO", 14),
		PadLeft("CPU%", 6),
		PadLeft("RAM%", 6),
		PadLeft("MEMORIA", 8),
		"COMANDO",
	))

	maxRows := botH - 4
	if maxRows < 1 {
		maxRows = 1
	}
	startIdx := m.procScroll
	if startIdx > len(s.Processes)-maxRows {
		startIdx = len(s.Processes) - maxRows
	}
	if startIdx < 0 {
		startIdx = 0
	}
	endIdx := startIdx + maxRows
	if endIdx > len(s.Processes) {
		endIdx = len(s.Processes)
	}
	sb := RenderScrollbar(len(s.Processes), maxRows, maxInt(0, len(s.Processes)-endIdx), maxRows)

	procLines := []string{hdr, styleDim.Render(strings.Repeat("─", maxInt(12, w-4)))}
	for i := 0; i < maxRows; i++ {
		idx := startIdx + i
		if idx >= len(s.Processes) {
			procLines = append(procLines, strings.Repeat(" ", maxInt(1, w-5))+sb[i])
			continue
		}
		p := s.Processes[idx]
		userStyle := styleDim
		if p.User == "webapp" || p.User == "api" {
			userStyle = styleLavender
		}
		cmdText := p.Command
		if m.cleanCommands {
			cmdText = simplifyCommand(p.Command)
		}
		row := styleDim.Render(PadRight(fmt.Sprintf("%d", p.PID), 7)) + " " +
			userStyle.Render(PadRight(p.User, 10)) + " " +
			styleBold.Render(PadRight(p.Service, 14)) + " " +
			UsageStyle(p.CPUPct).Render(PadLeft(fmt.Sprintf("%.1f%%", p.CPUPct), 6)) + " " +
			UsageStyle(p.MemPct).Render(PadLeft(fmt.Sprintf("%.1f%%", p.MemPct), 6)) + " " +
			styleTeal.Render(PadLeft(fmt.Sprintf("%.1f MB", p.RSSMB), 8)) + "  " +
			styleText.Render(PadRight(cmdText, cmdW)) + " " +
			sb[i]
		procLines = append(procLines, row)
	}
	procBox := RenderBox("PROCESOS", strings.Join(procLines, "\n"), w, botH)

	return lipgloss.JoinVertical(lipgloss.Left, topRow, procBox)
}

func simplifyCommand(cmd string) string {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return cmd
	}
	bin := filepath.Base(fields[0])
	if (bin == "python3" || bin == "python" || bin == "bash" || bin == "sh") && len(fields) > 1 {
		return bin + " " + filepath.Base(fields[1])
	}
	if len(fields) > 1 && !strings.HasPrefix(fields[1], "-") {
		return bin + " " + fields[1]
	}
	return bin
}
