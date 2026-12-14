package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"bastx/internal/collectors"
	"bastx/internal/config"
)

func TestModelRendersAllFiveTabsAndMouseClick(t *testing.T) {
	m := NewModel(config.Default(), true)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m = updated.(Model)

	expectedHeaders := []string{
		"INSIGHTS",
		"HISTORIAL CPU",
		"PUERTOS ACTIVOS",
		"FILTROS",
		"BASES DE DATOS",
	}

	for tab, want := range expectedHeaders {
		key := string(rune('1' + tab))
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		m = next.(Model)
		out := m.View()
		if !strings.Contains(out, want) {
			t.Fatalf("tab %d (key %s) view missing %q", tab, key, want)
		}
		lines := strings.Split(out, "\n")
		if len(lines) > 36 {
			t.Fatalf("tab %d overflowed terminal height: got %d lines, max 36", tab, len(lines))
		}
	}

	// Verify mouse click on tab 2 ([2 Sistema]) switches active tab cleanly.
	if len(m.tabSpans) < 5 {
		t.Fatalf("expected 5 computed tabSpans, got %d", len(m.tabSpans))
	}
	clickX := (m.tabSpans[1].start + m.tabSpans[1].end) / 2
	next, _ := m.Update(tea.MouseMsg{X: clickX, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = next.(Model)
	if m.active != 1 {
		t.Fatalf("mouse click on tab 2 failed: active=%d, want 1", m.active)
	}
}

func TestAsyncCollectorCmdsDeliverSnapshots(t *testing.T) {
	m := NewModel(config.Default(), true)

	if _, ok := fetchServicesCmd(m.svcCol)().(svcMsg); !ok {
		t.Fatalf("fetchServicesCmd did not produce svcMsg")
	}
	if _, ok := fetchDBCmd(m.dbCol, m.autoIntegrity)().(dbMsg); !ok {
		t.Fatalf("fetchDBCmd did not produce dbMsg")
	}

	u, _ := m.Update(svcMsg(m.svcCol.Collect()))
	m = u.(Model)
	if !m.svcLoaded || m.svcFetching {
		t.Fatalf("svcMsg handler flags wrong: loaded=%v fetching=%v", m.svcLoaded, m.svcFetching)
	}
	u, _ = m.Update(dbMsg(m.dbCol.Collect(true)))
	m = u.(Model)
	if !m.dbLoaded || m.dbFetching {
		t.Fatalf("dbMsg handler flags wrong: loaded=%v fetching=%v", m.dbLoaded, m.dbFetching)
	}
	if len(m.svcSnap.Services) == 0 || len(m.dbSnap.Databases) == 0 {
		t.Fatalf("demo snapshots empty after async delivery")
	}
}

func TestAptUpgradeRequiresDoubleConfirmation(t *testing.T) {
	m := NewModel(config.Default(), true)
	snap := m.svcCol.Collect()
	snap.Security.PendingSecUpd = 3
	u, _ := m.Update(svcMsg(snap))
	m = u.(Model)

	// First press only arms; it must NOT start the upgrade.
	u, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u")})
	m = u.(Model)
	if !m.upgradeArmed || m.updating {
		t.Fatalf("first u should arm without running: armed=%v updating=%v", m.upgradeArmed, m.updating)
	}

	// Second press within 10s launches the background upgrade.
	u, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u")})
	m = u.(Model)
	if !m.updating || cmd == nil {
		t.Fatalf("second u should launch upgrade: updating=%v cmd=%v", m.updating, cmd != nil)
	}
}

func TestRenderWrappedLogsWindowOnly(t *testing.T) {
	entries := make([]collectors.LogEntry, 500)
	for i := range entries {
		entries[i] = collectors.LogEntry{
			Timestamp: "12:00:00",
			Source:    "webapp",
			Level:     "INFO",
			Message:   fmt.Sprintf("msg%04d", i),
		}
	}
	out := renderWrappedLogs(entries, 5, 0, true, 100)
	if !strings.Contains(out, "msg0499") {
		t.Fatalf("live view must show the newest entry")
	}
	if strings.Contains(out, "msg0000") || strings.Contains(out, "msg0100") {
		t.Fatalf("live view must wrap only the window, not all 500 entries")
	}

	scrolled := renderWrappedLogs(entries, 5, 2, false, 100)
	if !strings.Contains(scrolled, "msg0498") {
		t.Fatalf("scrolled window missing msg0498")
	}
	if strings.Contains(scrolled, "msg0499") {
		t.Fatalf("scrolled 2 rows up must hide the newest row")
	}
}

func TestEcoBadgeWhenHostBusy(t *testing.T) {
	m := NewModel(config.Default(), true)
	m.hostBusy = true
	m.rebuildViewCache()
	if !strings.Contains(m.View(), "[ECO]") {
		t.Fatalf("expected [ECO] badge when host is under pressure")
	}
}

func TestAppendDedupLogCollapsesAdjacentAndFiltersPam(t *testing.T) {
	m := NewModel(config.Default(), true)
	m.logsDedup = nil

	base := collectors.LogEntry{Timestamp: "1", Source: "webapp", Level: "INFO", Message: "x", Meta: "a=1"}
	m.appendDedupLog(base)
	dup := base
	dup.Timestamp = "2"
	m.appendDedupLog(dup)
	if len(m.logsDedup) != 1 {
		t.Fatalf("adjacent duplicates must collapse, got %d entries", len(m.logsDedup))
	}
	if !strings.Contains(m.logsDedup[0].Meta, "(repetido)") {
		t.Fatalf("expected (repetido) marker, got %q", m.logsDedup[0].Meta)
	}

	other := base
	other.Message = "y"
	m.appendDedupLog(other)
	if len(m.logsDedup) != 2 {
		t.Fatalf("distinct message must not collapse, got %d entries", len(m.logsDedup))
	}

	pam := base
	pam.Message = "pam_unix(sshd:session): opened"
	m.appendDedupLog(pam)
	if len(m.logsDedup) != 2 {
		t.Fatalf("pam_unix noise must be filtered from the Overview feed")
	}
}
