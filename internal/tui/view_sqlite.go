package tui

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (m Model) viewSQLite(w, h int) string {
	leftW := (w * 26) / 100
	if leftW < 24 {
		leftW = 24
	}
	rightW := w - leftW

	// Left sidebar: BASES DE DATOS (SOLO LECTURA)
	var dbItems []string
	for i, db := range m.dbSnap.Databases {
		label := fmt.Sprintf("%s (%s)", Truncate(db.Label, leftW-15), FormatBytes(db.SizeBytes))
		if i == m.selectedDB {
			dbItems = append(dbItems, lipgloss.NewStyle().Background(colSurface).Foreground(colTeal).Bold(true).Width(leftW-4).Render("▸ "+label))
		} else {
			dbItems = append(dbItems, styleText.Render("  "+label))
		}
	}
	if len(dbItems) == 0 {
		if os.Geteuid() != 0 && !m.demo {
			dbItems = append(dbItems, styleAmber.Render("Sin permisos.\nEjecuta: sudo bastx"))
		} else {
			dbItems = append(dbItems, styleDim.Render("Sin archivos .db."))
		}
	}
	leftBox := RenderBox("BASES DE DATOS", strings.Join(dbItems, "\n"), leftW, h)

	if len(m.dbSnap.Databases) == 0 || m.selectedDB >= len(m.dbSnap.Databases) {
		emptyRight := RenderBox("MOTOR SQLITE", styleDim.Render("Selecciona una base de datos."), rightW, h)
		return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, emptyRight)
	}

	db := m.dbSnap.Databases[m.selectedDB]

	topH := 6
	auditH := 7
	if len(db.RecentAudit) == 0 || h < 22 {
		auditH = 0
	}
	tblH := h - topH - auditH
	if tblH < 6 {
		tblH = 6
	}

	intStyle := styleDim
	intText := db.IntegrityState
	switch db.IntegrityState {
	case "OK":
		intStyle = styleGreen
		intText = "OK"
	case "FAIL":
		intStyle = styleRed
		intText = "NOK"
	case "ERR":
		intStyle = styleAmber
		intText = "Error"
	default:
		intText = "Sin revisar (pulsa i)"
	}

	bkStr := styleAmber.Render("Sin respaldo NOK")
	if !m.dbSnap.LastBackupTime.IsZero() {
		st := styleGreen.Render("OK")
		if !m.dbSnap.LastBackupOK {
			st = styleRed.Render("NOK")
		}
		bkStr = fmt.Sprintf("%s  %s %s",
			styleText.Render(FormatDateES(m.dbSnap.LastBackupTime)),
			styleTeal.Render(FormatTime12h(m.dbSnap.LastBackupTime)),
			st,
		)
	}

	engineLines := []string{
		fmt.Sprintf("%s %s   %s %s   %s %s",
			styleDim.Render("Modo:"), styleTealBold.Render(db.JournalMode),
			styleDim.Render("Página:"), styleText.Render(fmt.Sprintf("%d B", db.PageSize)),
			styleDim.Render("WAL:"), styleLavender.Render(FormatBytes(db.WALBytes))),
		fmt.Sprintf("%s %s   %s %s",
			styleDim.Render("Integridad:"), intStyle.Render(intText),
			styleDim.Render("Respaldo:"), bkStr),
	}
	if db.Err != "" {
		engineLines = append(engineLines, styleRed.Render("Error: "+db.Err))
	}
	engineBox := RenderBox("MOTOR SQLITE", strings.Join(engineLines, "\n"), rightW, topH)

	// Tables with dynamic B / KB / MB / GB / TB sizes & refined colors
	nameW := 20
	rowsW := 9
	idxW := 4
	sizeW := 9
	barW := maxInt(8, rightW-nameW-rowsW-idxW-sizeW-19)

	hdr := styleTealBold.Render(
		PadRight("Tabla", nameW) + " │ " +
			PadLeft("Filas", rowsW) + " │ " +
			PadLeft("Idx", idxW) + " │ " +
			"Peso estimado",
	)
	tblLines := []string{hdr, styleDim.Render(strings.Repeat("─", maxInt(10, rightW-4)))}

	var maxSize int64 = 1
	for _, t := range db.Tables {
		if t.EstSizeBytes > maxSize {
			maxSize = t.EstSizeBytes
		}
	}
	maxRows := tblH - 4
	if maxRows < 1 {
		maxRows = 1
	}
	startIdx := m.tableScroll
	if startIdx > len(db.Tables)-maxRows {
		startIdx = len(db.Tables) - maxRows
	}
	if startIdx < 0 {
		startIdx = 0
	}
	endIdx := startIdx + maxRows
	if endIdx > len(db.Tables) {
		endIdx = len(db.Tables)
	}
	sb := RenderScrollbar(len(db.Tables), maxRows, maxInt(0, len(db.Tables)-endIdx), maxRows)

	for i := 0; i < maxRows; i++ {
		idx := startIdx + i
		if idx >= len(db.Tables) {
			break
		}
		t := db.Tables[idx]
		pct := (float64(t.EstSizeBytes) / float64(maxSize)) * 100.0
		barCol := colTeal
		if t.EstSizeBytes > 200*1024*1024 {
			barCol = colRed
		} else if t.EstSizeBytes > 50*1024*1024 {
			barCol = colAmber
		}
		rowStyle := styleBold
		if t.RowCount == 0 {
			rowStyle = styleDim
		}
		line := styleText.Render(PadRight(t.Name, nameW)) +
			styleDim.Render(" │ ") +
			rowStyle.Render(PadLeft(fmt.Sprintf("%d", t.RowCount), rowsW)) +
			styleDim.Render(" │ ") +
			styleLavender.Render(PadLeft(fmt.Sprintf("%d", t.IndexCount), idxW)) +
			styleDim.Render(" │ ") +
			RenderBar(pct, barW, barCol) + " " +
			styleTeal.Render(PadLeft(FormatBytes(t.EstSizeBytes), sizeW)) + " " +
			sb[i]
		tblLines = append(tblLines, line)
	}
	if len(db.Tables) == 0 {
		tblLines = append(tblLines, styleDim.Render("Sin tablas visibles."))
	}
	tblBox := RenderBox("TABLAS Y ALMACENAMIENTO", strings.Join(tblLines, "\n"), rightW, tblH)

	if auditH > 0 {
		var auditLines []string
		for _, row := range db.RecentAudit {
			auditLines = append(auditLines, colorizeLogChunk(row))
		}
		auditBox := RenderBox("ACTIVIDAD RECIENTE BD (audit_logs)", strings.Join(auditLines, "\n"), rightW, auditH)
		rightCol := lipgloss.JoinVertical(lipgloss.Left, engineBox, tblBox, auditBox)
		return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, rightCol)
	}

	rightCol := lipgloss.JoinVertical(lipgloss.Left, engineBox, tblBox)
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, rightCol)
}
