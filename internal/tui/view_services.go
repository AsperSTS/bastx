package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"bastx/internal/collectors"
)

func (m Model) viewServices(w, h int) string {
	leftW := (w * 58) / 100
	rightW := w - leftW

	// Left: SERVICIOS AGRUPADOS POR CATEGORÍA (PRODUCCIÓN / RED Y SEGURIDAD / SISTEMA)
	categories := []string{"PRODUCCIÓN", "RED Y SEGURIDAD", "SISTEMA"}
	grouped := make(map[string][]collectors.ServiceStatus)
	for _, svc := range m.svcSnap.Services {
		cat := svc.Category
		if cat == "" {
			cat = "SISTEMA"
		}
		grouped[cat] = append(grouped[cat], svc)
	}

	var leftLines []string
	for ci, cat := range categories {
		svcs := grouped[cat]
		if len(svcs) == 0 {
			continue
		}
		if ci > 0 {
			leftLines = append(leftLines, "")
		}
		leftLines = append(leftLines, styleLavender.Bold(true).Render(cat))
		leftLines = append(leftLines, styleDim.Render(strings.Repeat("─", maxInt(10, leftW-4))))
		for _, svc := range svcs {
			dot := styleGreen.Render("●")
			stText := styleGreen.Render("Activo")
			detailText := styleText.Render(svc.Details)
			if svc.ActiveState == "not-found" {
				dot = styleDim.Render("○")
				stText = styleDim.Render("No instalado")
				detailText = ""
			} else if svc.ActiveState != "active" || !svc.HealthOK {
				dot = styleRed.Render("●")
				stText = styleRed.Render(svc.ActiveState)
				detailText = styleRed.Render(svc.Details)
			}

			uptimeStr := svc.Uptime
			if uptimeStr == "" {
				uptimeStr = "-"
			}
			line1 := fmt.Sprintf("%s %s  %s %s",
				dot,
				styleBold.Render(PadRight(svc.Name, 22)),
				styleDim.Render("Activo hace:"),
				styleTeal.Render(uptimeStr),
			)
			if detailText != "" {
				line1 += "   " + stText + "  " + detailText
			} else {
				line1 += "   " + stText
			}
			leftLines = append(leftLines, line1)
		}
	}
	leftBox := RenderBox("SERVICIOS", strings.Join(leftLines, "\n"), leftW, h)

	// Right-top: PUERTOS ACTIVOS (puerto destacado en color distinto al texto base)
	topH := h / 2
	botH := h - topH

	scopeW := 12
	portW := 9
	procW := maxInt(10, rightW-scopeW-portW-10)
	sockLines := []string{
		styleTealBold.Render(PadRight("Ámbito", scopeW) + " " + PadRight("Puerto", portW) + " │ " + PadRight("Servicio", procW)),
		styleDim.Render(strings.Repeat("─", maxInt(10, rightW-4))),
	}
	for i, sock := range m.svcSnap.Sockets {
		if i >= topH-4 {
			break
		}
		scope, port := splitFriendlyPort(sock.Addr)
		scopeStyle := styleDim
		portStyle := styleAmber
		if strings.HasPrefix(scope, "Tailscale") || strings.HasPrefix(scope, "SSH") {
			scopeStyle = styleGreen
			portStyle = styleTealBold
		} else if strings.HasPrefix(scope, "Público") {
			scopeStyle = styleRed
			portStyle = styleRed
		}
		sockLines = append(sockLines,
			scopeStyle.Render(PadRight(scope, scopeW))+" "+
				portStyle.Render(PadRight(port, portW))+
				styleDim.Render(" │ ")+
				styleLavender.Render(PadRight(sock.Process, procW)),
		)
	}
	if len(m.svcSnap.Sockets) == 0 {
		sockLines = append(sockLines, styleDim.Render("Sin puertos detectados"))
	}
	sockBox := RenderBox("PUERTOS ACTIVOS", strings.Join(sockLines, "\n"), rightW, topH)

	// Right-bottom: SEGURIDAD
	sec := m.svcSnap.Security
	mark := func(ok bool) string {
		if ok {
			return styleGreen.Render("✓")
		}
		return styleRed.Render("✗")
	}
	updText := styleGreen.Render("0")
	if sec.PendingSecUpd > 0 {
		updText = styleAmber.Render(fmt.Sprintf("%d", sec.PendingSecUpd))
	}
	secLines := []string{
		fmt.Sprintf("%s %s", mark(sec.UFWActive), styleText.Render("Firewall activo")),
		fmt.Sprintf("%s %s", mark(sec.UFWDefaultDeny), styleText.Render("Entradas bloqueadas por defecto")),
		fmt.Sprintf("%s %s", mark(sec.SSHKeyOnly), styleText.Render("SSH solo con llave")),
		fmt.Sprintf("  %s %s", styleDim.Render("IPs bloqueadas:"), styleText.Render(fmt.Sprintf("%d", sec.BannedIPs))),
		fmt.Sprintf("  %s %s", styleDim.Render("Actualizaciones pendientes:"), updText),
	}
	secBox := RenderBox("SEGURIDAD", strings.Join(secLines, "\n"), rightW, botH)

	rightCol := lipgloss.JoinVertical(lipgloss.Left, sockBox, secBox)
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, rightCol)
}

func splitFriendlyPort(addr string) (scope, port string) {
	idx := strings.Index(addr, ":")
	if idx < 0 {
		return addr, "-"
	}
	scope = strings.TrimSpace(addr[:idx])
	rest := strings.TrimSpace(addr[idx:])
	// Extract just :PORT from e.g. ":22 (Tailscale)"
	fields := strings.Fields(rest)
	port = fields[0]
	if len(fields) > 1 && strings.Contains(rest, "Tailscale") {
		scope = "SSH/TS"
	}
	return scope, port
}
