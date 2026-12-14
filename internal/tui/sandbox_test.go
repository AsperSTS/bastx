package tui

import (
	"database/sql"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	_ "modernc.org/sqlite"

	"bastx/internal/collectors"
	"bastx/internal/config"
)

func TestSandboxAllViewsSizesAndConstraints(t *testing.T) {
	sizes := [][2]int{{72, 20}, {96, 22}, {100, 30}, {120, 36}, {160, 44}}
	for _, sz := range sizes {
		w, h := sz[0], sz[1]
		m := NewModel(config.Default(), true)
		u, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
		m = u.(Model)

		for tab := 0; tab < 5; tab++ {
			next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{rune('1' + tab)}})
			m = next.(Model)
			out := m.View()

			if strings.Contains(out, "·") {
				t.Fatalf("size %dx%d tab %d contains forbidden middle-dot separator", w, h, tab+1)
			}
			if strings.Contains(out, AppVersion) {
				t.Fatalf("size %dx%d tab %d should not show version %q in header", w, h, tab+1, AppVersion)
			}
			if strings.Contains(out, "ahor ") || strings.HasSuffix(strings.TrimSpace(out), "ahor") {
				t.Fatalf("size %dx%d tab %d has truncated 'ahor' label", w, h, tab+1)
			}

			lines := strings.Split(out, "\n")
			if len(lines) > h {
				t.Fatalf("size %dx%d tab %d vertical overflow: got %d lines, max %d", w, h, tab+1, len(lines), h)
			}
			for li, ln := range lines {
				if lw := lipgloss.Width(ln); lw > w {
					t.Fatalf("size %dx%d tab %d line %d horizontal overflow: width %d > %d", w, h, tab+1, li, lw, w)
				}
			}
		}
	}
}

func TestSandboxTimeScalesPanAndCharts(t *testing.T) {
	m := NewModel(config.Default(), true)
	u, _ := m.Update(tea.WindowSizeMsg{Width: 130, Height: 38})
	m = u.(Model)
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	m = u.(Model)

	// 1. CPU at 1 Minuto vs 5 Minutos must render visibly different charts & time axes.
	view1m := m.View()
	if !strings.Contains(view1m, "1 Minuto") || !strings.Contains(view1m, "(en vivo)") {
		t.Fatalf("expected '1 Minuto' and '(en vivo)' on initial CPU chart")
	}

	// Pan left -> must change view and remove "(en vivo)"!
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = u.(Model)
	viewPanned := m.View()
	if m.chartPan == 0 {
		t.Fatalf("expected chartPan > 0 after pressing Left")
	}
	if viewPanned == view1m {
		t.Fatalf("panning left did not visually change the chart!")
	}
	if strings.Contains(viewPanned, "(en vivo)") {
		t.Fatalf("panned chart should not claim '(en vivo)'")
	}

	// Pan right back to live
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = u.(Model)
	if m.chartPan != 0 {
		t.Fatalf("expected chartPan == 0 after panning back right, got %d", m.chartPan)
	}

	// Switch scale to 5 Minutos
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	m = u.(Model)
	view5m := m.View()
	if !strings.Contains(view5m, "5 Minutos") {
		t.Fatalf("expected '5 Minutos' after pressing 't'")
	}
	if view5m == view1m {
		t.Fatalf("switching scale 1m -> 5m did not change rendered chart!")
	}

	// Switch to RAM (Spectrum vertical bar chart!)
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	m = u.(Model)
	viewRAM := m.View()
	if !strings.Contains(viewRAM, "HISTORIAL RAM") || !strings.Contains(viewRAM, "/100") || !strings.Contains(viewRAM, "Rango:") {
		t.Fatalf("RAM view missing spectrum chart metadata (/100 or Rango:)")
	}
	if !strings.ContainsAny(viewRAM, "█▇▆▅▄▃▂▁") {
		t.Fatalf("RAM view should render vertical spectrum bars, not empty")
	}

	// Switch to RED (↓ and ↑ labels!)
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	m = u.(Model)
	viewRed := m.View()
	if !strings.Contains(viewRed, "HISTORIAL RED") || !strings.Contains(viewRed, "↓") || !strings.Contains(viewRed, "↑") {
		t.Fatalf("RED view missing ↓ / ↑ labels")
	}
}

func TestSandboxMouseClicksAndWheelEveryTab(t *testing.T) {
	m := NewModel(config.Default(), true)
	u, _ := m.Update(tea.WindowSizeMsg{Width: 130, Height: 38})
	m = u.(Model)

	// 1. Wheel on Overview scrolls ACTIVIDAD RECIENTE
	u, _ = m.Update(tea.MouseMsg{X: 20, Y: 25, Button: tea.MouseButtonWheelUp})
	m = u.(Model)
	if m.overviewScroll == 0 {
		t.Fatalf("wheel up on Overview did not scroll overviewScroll")
	}

	// 2. Click [Ajustes] button in top bar
	adjSpan := m.tabSpans[len(m.tabSpans)-1]
	u, _ = m.Update(tea.MouseMsg{X: (adjSpan.start + adjSpan.end) / 2, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = u.(Model)
	if !m.showSettings {
		t.Fatalf("clicking [Ajustes] did not open settings modal")
	}
	// Click option 1 inside Ajustes
	beforeClean := m.cleanCommands
	u, _ = m.Update(tea.MouseMsg{X: 10, Y: 5, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = u.(Model)
	if m.cleanCommands == beforeClean {
		t.Fatalf("clicking option 1 in Ajustes did not toggle cleanCommands")
	}
	// Click Cerrar
	u, _ = m.Update(tea.MouseMsg{X: 6, Y: 9, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = u.(Model)
	if m.showSettings {
		t.Fatalf("clicking Cerrar did not close Ajustes")
	}

	// 3. Click tab 2 ([2 Sistema]), then click [RAM] pill directly
	s2 := m.tabSpans[1]
	u, _ = m.Update(tea.MouseMsg{X: (s2.start + s2.end) / 2, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = u.(Model)
	if m.active != 1 {
		t.Fatalf("click tab 2 failed")
	}
	u, _ = m.Update(tea.MouseMsg{X: 10, Y: 4, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = u.(Model)
	if m.chartMetric != 1 {
		t.Fatalf("clicking [RAM] pill failed: chartMetric=%d, want 1", m.chartMetric)
	}

	// 4. Wheel on tab 4 Logs bottom panel scrolls infraScroll
	s4 := m.tabSpans[3]
	u, _ = m.Update(tea.MouseMsg{X: (s4.start + s4.end) / 2, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = u.(Model)
	u, _ = m.Update(tea.MouseMsg{X: 40, Y: 32, Button: tea.MouseButtonWheelUp})
	m = u.(Model)
	if m.infraScroll == 0 {
		t.Fatalf("wheel up over INFRAESTRUCTURA panel did not scroll infraScroll")
	}
}

func TestSandboxRealSQLiteReadOnlyAndMemoryBudget(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "webapp.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open temp sqlite: %v", err)
	}
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE tenants (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE audit_logs (id INTEGER PRIMARY KEY, action TEXT, actor TEXT);
		INSERT INTO tenants(name) VALUES ('acme');
		INSERT INTO audit_logs(action, actor) VALUES ('login_ok', 'owner'), ('flow_saved', 'owner');
	`)
	if err != nil {
		t.Fatalf("seed temp sqlite: %v", err)
	}
	_ = db.Close()

	cfg := config.Default()
	cfg.DBGlobs = []string{dbPath}
	col := collectors.NewSQLiteCollector(cfg, false)
	// Verify integrity check works on a real SQLite DB in read-only mode
	if res := col.RunIntegrityCheck(dbPath); res != "OK" {
		t.Fatalf("RunIntegrityCheck got %q, want OK", res)
	}

	// Check FormatBytes dynamic units
	if got := FormatBytes(512); got != "512 B" {
		t.Fatalf("FormatBytes(512)=%q", got)
	}
	if got := FormatBytes(4096); got != "4.0 KB" {
		t.Fatalf("FormatBytes(4096)=%q", got)
	}
	if got := FormatBytes(2 * 1024 * 1024); got != "2.0 MB" {
		t.Fatalf("FormatBytes(2MB)=%q", got)
	}

	// Verify heap stays lean (< 12 MiB)
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	allocMB := float64(ms.HeapAlloc) / (1024 * 1024)
	t.Logf("Sandbox HeapAlloc: %.2f MB", allocMB)
	if allocMB > 12.0 {
		t.Fatalf("heap too high: %.2f MB", allocMB)
	}
}

func TestSandboxMouseDragSpamStaysNearZeroCPU(t *testing.T) {
	m := NewModel(config.Default(), true)
	u, _ := m.Update(tea.WindowSizeMsg{Width: 130, Height: 38})
	m = u.(Model)
	u, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	m = u.(Model)

	start := time.Now()
	// Simulate 1,000 rapid mouse drag/motion events + View() calls (what caused 100% CPU before).
	for i := 0; i < 1000; i++ {
		u, _ = m.Update(tea.MouseMsg{X: i % 120, Y: (i / 10) % 35, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft})
		m = u.(Model)
		_ = m.View()
	}
	elapsed := time.Since(start)
	t.Logf("1,000 drag+View cycles completed in %v", elapsed)
	if elapsed > 20*time.Millisecond {
		t.Fatalf("mouse drag storm too slow: %v (expected < 20ms)", elapsed)
	}
}
