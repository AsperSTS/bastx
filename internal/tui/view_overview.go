package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func overviewTopHeight(bodyH int) int {
	// Tight top section so ACTIVIDAD RECIENTE gets maximum vertical breathing room.
	topH := 14
	if bodyH < 24 {
		topH = 12
	}
	if topH > (bodyH*50)/100 {
		topH = (bodyH * 50) / 100
	}
	// Never steal the 6 rows ACTIVIDAD RECIENTE needs at minimum: the old
	// floor of 11 overflowed the layout on terminals shorter than ~21 rows.
	if topH > bodyH-6 {
		topH = bodyH - 6
	}
	if topH < 6 {
		topH = 6
	}
	return topH
}

func (m Model) viewOverview(w, h int) string {
	topH := overviewTopHeight(h)
	botH := h - topH
	if botH < 6 {
		botH = 6
	}

	leftW := w / 2
	rightW := w - leftW

	// Left: RECURSOS (compact, zero dead space)
	s := m.sysSnap
	ramPct := pctOf(s.RAMUsedMiB, s.RAMTotalMiB)
	swapPct := pctOf(s.SwapUsedMiB, s.SwapTotalMiB)
	diskPct := pctOf(s.DiskUsedGiB, s.DiskTotalGiB)
	barW := maxInt(10, leftW-20)

	sysLines := []string{
		fmt.Sprintf("%s  %s", styleBold.Render("CPU"), styleDim.Render(fmt.Sprintf("carga %.2f", s.Load1))),
		fmt.Sprintf("%s  %5.1f%%", RenderBar(s.CPUPct, barW, UsageColor(s.CPUPct)), s.CPUPct),
		fmt.Sprintf("%s  %s", styleBold.Render("RAM"), styleDim.Render(fmt.Sprintf("%.0f / %.0f MB", s.RAMUsedMiB, s.RAMTotalMiB))),
		fmt.Sprintf("%s  %5.1f%%", RenderBar(ramPct, barW, UsageColor(ramPct)), ramPct),
		fmt.Sprintf("%s %s", styleBold.Render("Swap"), styleDim.Render(fmt.Sprintf("%.0f / %.0f MB", s.SwapUsedMiB, s.SwapTotalMiB))),
		fmt.Sprintf("%s  %5.1f%%", RenderBar(swapPct, barW, UsageColor(swapPct)), swapPct),
		fmt.Sprintf("%s %s", styleBold.Render("Disco"), styleDim.Render(fmt.Sprintf("%.1f / %.0f GB", s.DiskUsedGiB, s.DiskTotalGiB))),
		fmt.Sprintf("%s  %5.1f%%", RenderBar(diskPct, barW, UsageColor(diskPct)), diskPct),
	}
	sysBox := RenderBox("RECURSOS", strings.Join(sysLines, "\n"), leftW, topH)

	// Right-top: SERVICIOS
	svcH := (topH * 54) / 100
	if svcH < 3 {
		svcH = 3
	}
	insH := topH - svcH
	if insH < 3 {
		// Shrink SERVICIOS first so INSIGHTS always fits without overflow.
		svcH = topH - 3
		if svcH < 3 {
			svcH = 3
		}
		insH = topH - svcH
		if insH < 3 {
			insH = 3
		}
	}

	var svcLines []string
	maxSvc := svcH - 2
	for i, svc := range m.svcSnap.Services {
		if i >= maxSvc {
			break
		}
		dot := styleGreen.Render("●")
		detail := svc.Details
		stStyle := styleText
		if svc.ActiveState == "not-found" {
			dot = styleDim.Render("○")
			detail = "No instalado"
			stStyle = styleDim
		} else if svc.ActiveState != "active" || !svc.HealthOK {
			dot = styleRed.Render("●")
			detail = svc.ActiveState
			stStyle = styleRed
		}
		nameCol := styleText.Render(PadRight(svc.Name, 19))
		portCol := styleTeal.Render(PadRight(svc.PortLabel, 6))
		svcLines = append(svcLines, fmt.Sprintf("%s %s %s %s", dot, nameCol, portCol, stStyle.Render(Truncate(detail, maxInt(10, rightW-33)))))
	}
	svcBox := RenderBox("SERVICIOS", strings.Join(svcLines, "\n"), rightW, svcH)

	// Right-bottom: INSIGHTS
	insLines := m.buildOverviewInsights()
	insBox := RenderBox("INSIGHTS", strings.Join(insLines, "\n"), rightW, insH)

	rightCol := lipgloss.JoinVertical(lipgloss.Left, svcBox, insBox)
	topRow := lipgloss.JoinHorizontal(lipgloss.Top, sysBox, rightCol)

	// Bottom: ACTIVIDAD RECIENTE (scrollable con rueda/trackpad y con aire entre líneas)
	bodyRows := renderWrappedLogs(m.logsDedup, botH-2, m.overviewScroll, m.overviewScroll == 0, w-5)
	if bodyRows == "" {
		bodyRows = styleDim.Render("Sin eventos recientes.")
	}
	logBox := RenderBox("ACTIVIDAD RECIENTE", bodyRows, w, botH)

	return lipgloss.JoinVertical(lipgloss.Left, topRow, logBox)
}

func (m Model) buildOverviewInsights() []string {
	ramFree := m.sysSnap.RAMTotalMiB - m.sysSnap.RAMUsedMiB
	peakCPU := slicePeak(m.sysSnap.CPUHistory)
	peakRAM := slicePeak(m.sysSnap.RAMHistory)
	dbCount := len(m.dbSnap.Databases)
	errs := m.errorCount()
	sec := m.svcSnap.Security
	secOK := sec.UFWActive && sec.UFWDefaultDeny && sec.SSHKeyOnly

	line1 := fmt.Sprintf("%s   %s %s   %s %s",
		styleBold.Render(fmt.Sprintf("%.0f MB libres", ramFree)),
		styleDim.Render("MAX CPU:"), styleTealBold.Render(fmt.Sprintf("%.1f%%", peakCPU)),
		styleDim.Render("MAX RAM:"), styleLavender.Render(fmt.Sprintf("%.1f%%", peakRAM)),
	)

	bkText := styleAmber.Render("Sin respaldo NOK")
	if !m.dbSnap.LastBackupTime.IsZero() {
		st := styleGreen.Render("OK")
		if !m.dbSnap.LastBackupOK {
			st = styleRed.Render("NOK")
		}
		bkText = fmt.Sprintf("%s %s %s",
			styleText.Render(FormatDateES(m.dbSnap.LastBackupTime)),
			styleTeal.Render(FormatTime12h(m.dbSnap.LastBackupTime)),
			st,
		)
	}
	line2 := fmt.Sprintf("%s %s   %s %s",
		styleDim.Render("BD:"), styleBold.Render(fmt.Sprintf("%d", dbCount)),
		styleDim.Render("Último respaldo:"), bkText,
	)

	secMark := styleGreen.Render("✓")
	if !secOK {
		secMark = styleRed.Render("✗")
	}
	updStr := styleGreen.Render("0")
	if m.updating {
		updStr = styleTealBold.Render("actualizando...")
	} else if sec.PendingSecUpd > 0 {
		updStr = styleAmber.Render(fmt.Sprintf("%d [u]", sec.PendingSecUpd))
	}
	errStr := styleGreen.Render("0")
	if errs > 0 {
		errStr = styleRed.Render(fmt.Sprintf("%d [e]", errs))
	}
	line3 := fmt.Sprintf("%s %s   %s %s   %s %s",
		secMark, styleText.Render("Seguridad"),
		styleDim.Render("Actualizaciones pendientes:"), updStr,
		styleDim.Render("Errores:"), errStr,
	)

	return []string{line1, line2, line3}
}

func slicePeak(vals []float64) float64 {
	p := 0.0
	for _, v := range vals {
		if v > p {
			p = v
		}
	}
	return p
}

func pctOf(part, total float64) float64 {
	if total <= 0 {
		return 0
	}
	return (part / total) * 100.0
}
