package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"bastx/internal/collectors"
	"bastx/internal/config"
)

const AppVersion = "v1.7"

type tickMsg time.Time
type logMsg collectors.LogEntry
type svcMsg collectors.ServicesSnapshot
type dbMsg collectors.SQLiteSnapshot
type integrityMsg struct {
	path   string
	status string
}
type updateDoneMsg string
type logRenderMsg struct{}

type tabSpan struct {
	tab   int // 0..4 = tabs, 99 = Ajustes
	start int
	end   int
}

// Model is the root Bubble Tea state for bastX.
type Model struct {
	cfg      config.Config
	demo     bool
	width    int
	height   int
	active   int // 0..4 (keys 1..5)
	paused   bool
	tabSpans []tabSpan

	// Collectors & lazy flags
	sysCol    *collectors.SystemCollector
	svcCol    *collectors.ServicesCollector
	dbCol     *collectors.SQLiteCollector
	logCh     chan collectors.LogEntry
	cancel    context.CancelFunc
	dbLoaded  bool
	svcLoaded bool
	// Single-flight guards: at most one background Collect per collector.
	svcFetching bool
	dbFetching  bool
	// Set when an integrity check lands while a DB fetch is already in flight.
	dbDirty bool

	// Snapshots
	sysSnap collectors.SystemSnapshot
	svcSnap collectors.ServicesSnapshot
	dbSnap  collectors.SQLiteSnapshot
	logs    []collectors.LogEntry
	// Incremental adjacent-dedup of m.logs for the Overview feed: O(1) per
	// entry instead of a full O(n) dedup pass on every rendered frame.
	logsDedup []collectors.LogEntry

	// Interactive state (mouse + keyboard)
	overviewScroll int
	procSort       int // 0=RAM, 1=CPU, 2=PID
	procScroll     int
	chartMetric    int // 0=CPU, 1=RAM, 2=Red
	chartScale     int // 0=1 Minuto, 1=5 Minutos, 2=10 Minutos
	chartPan       int
	logAppFilter   int    // 0=Ambas, 1=WebApp, 2=API
	logSplit       bool   // true=Dividida, false=Unificada
	logLevel       string // TODO, INFO, WARN, ERROR
	logFollow      bool
	logScroll      int
	// Burst throttle for log-driven re-renders (Meta webhook storms).
	logRenderPending bool
	lastLogRender    time.Time
	infraScroll      int
	logFilter        string
	filtering        bool
	selectedDB       int
	tableScroll      int
	updating         bool
	upgradeArmed     bool
	armedAt          time.Time
	notice           string
	tickCount        int
	// ECO mode: consecutive 1s samples of sustained host pressure.
	busyStreak    int
	hostBusy      bool
	showSettings  bool
	cleanCommands bool
	autoIntegrity bool

	// Frame cache: prevents re-rendering on ignored mouse motion/release events (eliminates 100% CPU on drag).
	cachedView string
	viewDirty  bool
}

var tabLabels = []string{"1 Resumen", "2 Sistema", "3 Servicios", "4 Logs", "5 Datos"}

func computeTabSpans() []tabSpan {
	spans := make([]tabSpan, 0, len(tabLabels)+1)
	cursor := 0
	for i, lbl := range tabLabels {
		w := lipgloss.Width(styleTabActive.Render("[" + lbl + "]"))
		spans = append(spans, tabSpan{tab: i, start: cursor, end: cursor + w - 1})
		cursor += w + 1
	}
	// Clickable [Ajustes] pill right after the 5 tabs
	adjW := lipgloss.Width(styleTabInactive.Render("[Ajustes]"))
	spans = append(spans, tabSpan{tab: 99, start: cursor + 1, end: cursor + adjW})
	return spans
}

// NewModel creates the bastX TUI model with smart lazy initialization.
func NewModel(cfg config.Config, demo bool) Model {
	ctx, cancel := context.WithCancel(context.Background())
	logCh := make(chan collectors.LogEntry, 128)
	go collectors.StreamLogs(ctx, cfg.LogUnits, demo, logCh)

	m := Model{
		cfg:           cfg,
		demo:          demo,
		width:         120,
		height:        36,
		active:        0,
		tabSpans:      computeTabSpans(),
		sysCol:        collectors.NewSystemCollector(demo),
		svcCol:        collectors.NewServicesCollector(cfg, demo),
		dbCol:         collectors.NewSQLiteCollector(cfg, demo),
		logCh:         logCh,
		cancel:        cancel,
		logSplit:      true,
		logLevel:      "TODO",
		logFollow:     true,
		cleanCommands: true,
		autoIntegrity: true,
		viewDirty:     true,
	}
	// Only the cheap zero-fork /proc read runs synchronously; services and
	// SQLite (forks, HTTP, SQL) are fetched in background tea.Cmds from Init
	// so the first frame paints instantly instead of blocking on apt/systemctl.
	m.sysSnap = m.sysCol.Collect(false)
	m.svcFetching = true
	m.dbFetching = true
	m.rebuildViewCache()
	return m
}

func (m *Model) rebuildViewCache() {
	m.cachedView = m.renderFrame()
	m.viewDirty = false
}

func (m *Model) switchTab(tab int) tea.Cmd {
	if tab == 99 {
		m.showSettings = !m.showSettings
		return nil
	}
	if tab < 0 || tab > 4 {
		return nil
	}
	m.showSettings = false
	m.active = tab
	switch tab {
	case 1:
		if len(m.sysSnap.Processes) == 0 {
			m.sysSnap = m.sysCol.Collect(true)
			m.sortProcesses()
		}
	case 2:
		if !m.svcLoaded {
			return m.maybeFetchSvc()
		}
	case 4:
		if !m.dbLoaded {
			return m.maybeFetchDB(m.autoIntegrity)
		}
	}
	return nil
}

// fetchServicesCmd/fetchDBCmd run the heavy collectors off the UI thread and
// deliver snapshots as messages.
func fetchServicesCmd(col *collectors.ServicesCollector) tea.Cmd {
	return func() tea.Msg { return svcMsg(col.Collect()) }
}

func fetchDBCmd(col *collectors.SQLiteCollector, autoIntegrity bool) tea.Cmd {
	return func() tea.Msg { return dbMsg(col.Collect(autoIntegrity)) }
}

// maybeFetchSvc/maybeFetchDB keep at most one background Collect in flight
// per collector (two concurrent Collects would race the collector's caches).
func (m *Model) maybeFetchSvc() tea.Cmd {
	if m.svcFetching {
		return nil
	}
	m.svcFetching = true
	return fetchServicesCmd(m.svcCol)
}

func (m *Model) maybeFetchDB(autoIntegrity bool) tea.Cmd {
	if m.dbFetching {
		return nil
	}
	m.dbFetching = true
	return fetchDBCmd(m.dbCol, autoIntegrity)
}

func (m *Model) refreshAll() []tea.Cmd {
	m.sysSnap = m.sysCol.Collect(m.active == 1)
	if m.active == 1 {
		m.sortProcesses()
	}
	var cmds []tea.Cmd
	if cmd := m.maybeFetchSvc(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.maybeFetchDB(m.autoIntegrity); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return cmds
}

func (m *Model) sortProcesses() {
	switch m.procSort {
	case 1:
		sort.Slice(m.sysSnap.Processes, func(i, j int) bool {
			return m.sysSnap.Processes[i].CPUPct > m.sysSnap.Processes[j].CPUPct
		})
	case 2:
		sort.Slice(m.sysSnap.Processes, func(i, j int) bool {
			return m.sysSnap.Processes[i].PID < m.sysSnap.Processes[j].PID
		})
	default:
		sort.Slice(m.sysSnap.Processes, func(i, j int) bool {
			return m.sysSnap.Processes[i].RSSMB > m.sysSnap.Processes[j].RSSMB
		})
	}
}

func tickCmd() tea.Cmd {
	// 1s tick for snappy real-time CPU/RAM/Net charts (zero-fork /proc reads!).
	return tea.Tick(1*time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func waitForLog(ch <-chan collectors.LogEntry) tea.Cmd {
	return func() tea.Msg {
		entry, ok := <-ch
		if !ok {
			return nil
		}
		return logMsg(entry)
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		tickCmd(),
		waitForLog(m.logCh),
		// Initial heavy snapshots (flags already marked in-flight by NewModel).
		fetchServicesCmd(m.svcCol),
		fetchDBCmd(m.dbCol, m.autoIntegrity),
	)
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.tabSpans = computeTabSpans()
		m.rebuildViewCache()
		return m, nil

	case tickMsg:
		if !m.paused {
			m.tickCount++
			// Adaptive ECO mode: 3s of sustained pressure (heavy API
			// usage, Meta webhook storms) makes the monitor step aside —
			// heavy polls stretch 4x, the /proc process scan 3x.
			if m.sysSnap.Load1 > 1.5 || m.sysSnap.CPUPct > 85 {
				m.busyStreak++
			} else {
				m.busyStreak = 0
			}
			m.hostBusy = m.busyStreak >= 3

			svcEvery, dbEvery, procEvery := 10, 60, 2
			if m.hostBusy {
				svcEvery, dbEvery, procEvery = 40, 240, 6
			}

			// Always record lightweight CPU/RAM/Net history (1s); processes at procEvery.
			m.sysSnap = m.sysCol.Collect(m.active == 1 && m.tickCount%procEvery == 0)
			if m.active == 1 {
				m.sortProcesses()
			}
			// Heavy collectors fork/HTTP/SQL: run in background Cmds, never on the UI thread.
			var cmds []tea.Cmd
			if (m.active == 0 || m.active == 2) && m.tickCount%svcEvery == 0 {
				if cmd := m.maybeFetchSvc(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			if m.active == 4 && m.tickCount%dbEvery == 0 {
				if cmd := m.maybeFetchDB(m.autoIntegrity); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			m.rebuildViewCache()
			if len(cmds) > 0 {
				return m, tea.Batch(append([]tea.Cmd{tickCmd()}, cmds...)...)
			}
		}
		return m, tickCmd()

	case logMsg:
		var renderCmd tea.Cmd
		if !m.paused {
			entry := collectors.LogEntry(msg)
			m.logs = append(m.logs, entry)
			if len(m.logs) > m.cfg.MaxLogs {
				m.logs = m.logs[len(m.logs)-m.cfg.MaxLogs:]
			}
			m.appendDedupLog(entry)
			if m.logFollow {
				m.logScroll = 0
				m.infraScroll = 0
			}
			if m.active == 0 || m.active == 3 {
				// Burst throttle: a Meta webhook storm re-renders at most
				// ~4 frames/s instead of one full frame per journal line.
				if time.Since(m.lastLogRender) >= 250*time.Millisecond {
					m.lastLogRender = time.Now()
					m.rebuildViewCache()
				} else if !m.logRenderPending {
					m.logRenderPending = true
					renderCmd = tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return logRenderMsg{} })
				}
			}
		}
		return m, tea.Batch(waitForLog(m.logCh), renderCmd)

	case logRenderMsg:
		m.logRenderPending = false
		if !m.paused && (m.active == 0 || m.active == 3) {
			m.lastLogRender = time.Now()
			m.rebuildViewCache()
		}
		return m, nil

	case svcMsg:
		m.svcFetching = false
		m.svcSnap = collectors.ServicesSnapshot(msg)
		m.svcLoaded = true
		m.rebuildViewCache()
		return m, nil

	case dbMsg:
		m.dbFetching = false
		m.dbSnap = collectors.SQLiteSnapshot(msg)
		m.dbLoaded = true
		if len(m.dbSnap.Databases) > 0 && m.selectedDB >= len(m.dbSnap.Databases) {
			m.selectedDB = len(m.dbSnap.Databases) - 1
		}
		// An integrity result landed while this (older) snapshot was in flight:
		// schedule one fresh async re-read to surface it.
		if m.dbDirty {
			m.dbDirty = false
			if cmd := m.maybeFetchDB(false); cmd != nil {
				m.rebuildViewCache()
				return m, cmd
			}
		}
		m.rebuildViewCache()
		return m, nil

	case integrityMsg:
		m.dbDirty = true
		cmd := m.maybeFetchDB(false)
		m.rebuildViewCache()
		return m, cmd

	case updateDoneMsg:
		m.updating = false
		m.notice = string(msg)
		cmd := m.maybeFetchSvc()
		m.rebuildViewCache()
		return m, cmd

	case tea.MouseMsg:
		// Fast-path: drop drag/motion/release events immediately with ZERO re-render!
		if !isWheelUp(msg) && !isWheelDown(msg) && !(msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft) {
			return m, nil
		}
		next, cmd := m.handleMouse(msg)
		nm := next.(Model)
		nm.rebuildViewCache()
		return nm, cmd

	case tea.KeyMsg:
		next, cmd := m.handleKey(msg)
		nm := next.(Model)
		nm.rebuildViewCache()
		return nm, cmd
	}
	return m, nil
}

func (m *Model) panChart(delta int) {
	winSize := scaleSamples[m.chartScale]
	maxPan := len(m.sysSnap.CPUHistory) - winSize
	if maxPan < 0 {
		maxPan = 0
	}
	m.chartPan += delta
	if m.chartPan < 0 {
		m.chartPan = 0
	}
	if m.chartPan > maxPan {
		m.chartPan = maxPan
	}
}

func (m Model) panStep() int {
	step := scaleSamples[m.chartScale] / 4
	if step < 10 {
		step = 10
	}
	return step
}

func isWheelUp(msg tea.MouseMsg) bool {
	return msg.Button == tea.MouseButtonWheelUp || msg.Type == tea.MouseWheelUp
}

func isWheelDown(msg tea.MouseMsg) bool {
	return msg.Button == tea.MouseButtonWheelDown || msg.Type == tea.MouseWheelDown
}

func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	// 1. Trackpad / Mouse Wheel scrolling across ALL tabs (context-aware by cursor Y/X!).
	if isWheelUp(msg) {
		switch m.active {
		case 0:
			m.overviewScroll += 2
		case 1:
			topH := systemTopH(m.height - 4)
			if msg.Y <= 3+topH && msg.X < (m.width*60)/100 {
				m.panChart(m.panStep())
			} else if m.procScroll > 0 {
				m.procScroll--
			}
		case 3:
			m.logFollow = false
			if m.logSplit && msg.Y > 3+3+((m.height-7)*54)/100 {
				m.infraScroll += 2
			} else {
				m.logScroll += 2
			}
		case 4:
			leftW := maxInt(24, (m.width*26)/100)
			if msg.X < leftW && m.selectedDB > 0 {
				m.selectedDB--
				m.tableScroll = 0
			} else if m.tableScroll > 0 {
				m.tableScroll--
			}
		}
		return m, nil
	}

	if isWheelDown(msg) {
		switch m.active {
		case 0:
			m.overviewScroll -= 2
			if m.overviewScroll < 0 {
				m.overviewScroll = 0
			}
		case 1:
			topH := systemTopH(m.height - 4)
			if msg.Y <= 3+topH && msg.X < (m.width*60)/100 {
				m.panChart(-m.panStep())
			} else if m.procScroll < len(m.sysSnap.Processes)-1 {
				m.procScroll++
			}
		case 3:
			if m.logSplit && msg.Y > 3+3+((m.height-7)*54)/100 {
				m.infraScroll -= 2
				if m.infraScroll < 0 {
					m.infraScroll = 0
				}
			} else {
				m.logScroll -= 2
				if m.logScroll <= 0 {
					m.logScroll = 0
					m.logFollow = true
				}
			}
		case 4:
			leftW := maxInt(24, (m.width*26)/100)
			if msg.X < leftW && m.selectedDB < len(m.dbSnap.Databases)-1 {
				m.selectedDB++
				m.tableScroll = 0
			} else if m.selectedDB < len(m.dbSnap.Databases) && m.tableScroll < len(m.dbSnap.Databases[m.selectedDB].Tables)-1 {
				m.tableScroll++
			}
		}
		return m, nil
	}

	// 2. Left-click interaction (mouse-first design).
	if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
		// Top tab bar + [Ajustes] button (rows 0..2).
		if msg.Y <= 2 {
			for _, sp := range m.tabSpans {
				if msg.X >= sp.start && msg.X <= sp.end {
					return m, m.switchTab(sp.tab)
				}
			}
		}

		// Settings modal clicks.
		if m.showSettings {
			switch msg.Y {
			case 5:
				m.cleanCommands = !m.cleanCommands
			case 7:
				m.autoIntegrity = !m.autoIntegrity
			case 9:
				m.showSettings = false
			}
			return m, nil
		}

		switch m.active {
		case 0:
			// Insights box clicks: Updates or Errors.
			if msg.X >= m.width/2 {
				bodyH := maxInt(12, m.height-4)
				topH := overviewTopHeight(bodyH)
				svcH := (topH * 54) / 100
				if svcH < 3 {
					svcH = 3
				}
				insStartY := 3 + svcH
				relY := msg.Y - insStartY
				if relY >= 1 && relY <= topH-svcH-1 {
					if relY >= 3 && m.svcSnap.Security.PendingSecUpd > 0 && !m.updating && msg.X < m.width-18 {
						return m, m.trySecurityUpgrade()
					}
					if relY >= 3 && m.errorCount() > 0 {
						m.switchTab(3)
						m.logLevel = "ERROR"
						m.logSplit = false
						m.logScroll = 0
						return m, nil
					}
				}
			}
		case 1:
			// Clickable chart header controls: [CPU] [RAM] [Red]  [1 Minuto]  ...  [←] [→]
			leftW := (m.width * 60) / 100
			if msg.Y == 4 && msg.X < leftW {
				switch {
				case msg.X >= 2 && msg.X <= 7:
					m.chartMetric = 0
					m.chartPan = 0
				case msg.X >= 8 && msg.X <= 13:
					m.chartMetric = 1
					m.chartPan = 0
				case msg.X >= 14 && msg.X <= 19:
					m.chartMetric = 2
					m.chartPan = 0
				case msg.X >= 20 && msg.X <= 34:
					m.chartScale = (m.chartScale + 1) % 3
					m.chartPan = 0
				case msg.X >= leftW-14 && msg.X < leftW-6:
					m.panChart(m.panStep())
				case msg.X >= leftW-6:
					m.panChart(-m.panStep())
				}
				return m, nil
			}
			topH := systemTopH(m.height - 4)
			if msg.Y >= 3+topH && msg.Y <= 5+topH {
				m.procSort = (m.procSort + 1) % 3
				m.sortProcesses()
				return m, nil
			}
		case 3:
			if msg.Y >= 3 && msg.Y <= 5 {
				switch {
				case msg.X < 34:
					m.logAppFilter = (m.logAppFilter + 1) % 3
					m.logScroll = 0
				case msg.X < 56:
					m.logSplit = !m.logSplit
					m.logScroll = 0
				default:
					m.cycleLogLevel()
				}
				return m, nil
			}
		case 4:
			leftW := maxInt(24, (m.width*26)/100)
			if msg.X < leftW && msg.Y >= 4 {
				idx := msg.Y - 4
				if idx >= 0 && idx < len(m.dbSnap.Databases) {
					m.selectedDB = idx
					m.tableScroll = 0
					return m, nil
				}
			}
			// Click Integrity row in right top panel to trigger PRAGMA quick_check.
			if msg.X >= leftW && msg.Y == 5 && m.selectedDB < len(m.dbSnap.Databases) {
				path := m.dbSnap.Databases[m.selectedDB].Path
				return m, func() tea.Msg {
					st := m.dbCol.RunIntegrityCheck(path)
					return integrityMsg{path: path, status: st}
				}
			}
		}
	}
	return m, nil
}

// trySecurityUpgrade requires a second confirmation within 10s so a stray
// click/key can never launch an unattended apt upgrade on production.
func (m *Model) trySecurityUpgrade() tea.Cmd {
	if m.active != 0 || m.svcSnap.Security.PendingSecUpd <= 0 || m.updating {
		return nil
	}
	if !m.upgradeArmed || time.Since(m.armedAt) > 10*time.Second {
		m.upgradeArmed = true
		m.armedAt = time.Now()
		m.notice = "¿Confirmar apt upgrade? pulsa u/clic otra vez (<10s)"
		return nil
	}
	m.upgradeArmed = false
	m.updating = true
	m.notice = "Actualizando..."
	demo := m.demo
	return func() tea.Msg {
		return updateDoneMsg(collectors.RunSecurityUpdates(demo))
	}
}

func (m *Model) cycleLogLevel() {
	levels := []string{"TODO", "INFO", "WARN", "ERROR"}
	for i, lv := range levels {
		if lv == m.logLevel {
			m.logLevel = levels[(i+1)%len(levels)]
			break
		}
	}
	m.logScroll = 0
	m.infraScroll = 0
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()

	if m.filtering {
		switch k {
		case "enter", "esc":
			m.filtering = false
		case "backspace":
			r := []rune(m.logFilter)
			if len(r) > 0 {
				m.logFilter = string(r[:len(r)-1])
			}
		default:
			if len(k) == 1 {
				m.logFilter += k
			}
		}
		return m, nil
	}

	if m.showSettings {
		switch k {
		case "esc", "q":
			m.showSettings = false
		case "1":
			m.cleanCommands = !m.cleanCommands
		case "2":
			m.autoIntegrity = !m.autoIntegrity
		}
		return m, nil
	}

	var cmd tea.Cmd
	switch k {
	case "esc":
		m.showSettings = true
	case "q", "ctrl+c":
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	case "1":
		cmd = m.switchTab(0)
	case "2":
		cmd = m.switchTab(1)
	case "3":
		cmd = m.switchTab(2)
	case "4":
		cmd = m.switchTab(3)
	case "5":
		cmd = m.switchTab(4)
	case "tab":
		cmd = m.switchTab((m.active + 1) % 5)
	case "shift+tab":
		cmd = m.switchTab((m.active + 4) % 5)
	case "p":
		m.paused = !m.paused
	case "r":
		m.notice = ""
		cmd = tea.Batch(m.refreshAll()...)
	case "u":
		cmd = m.trySecurityUpgrade()
	case "s":
		if m.active == 1 {
			m.procSort = (m.procSort + 1) % 3
			m.sortProcesses()
		}
	case "m":
		if m.active == 1 {
			m.chartMetric = (m.chartMetric + 1) % 3
			m.chartPan = 0
		}
	case "t":
		if m.active == 1 {
			m.chartScale = (m.chartScale + 1) % 3
			m.chartPan = 0
		}
	case "left", "[":
		if m.active == 1 {
			m.panChart(m.panStep())
		}
	case "right", "]":
		if m.active == 1 {
			m.panChart(-m.panStep())
		}
	case "a":
		if m.active == 3 {
			m.logAppFilter = (m.logAppFilter + 1) % 3
			m.logScroll = 0
		}
	case "v":
		if m.active == 3 {
			m.logSplit = !m.logSplit
			m.logScroll = 0
		}
	case "f":
		if m.active == 3 {
			m.logFollow = !m.logFollow
			if m.logFollow {
				m.logScroll = 0
				m.infraScroll = 0
			}
		}
	case "e":
		if m.active == 0 {
			m.switchTab(3)
			m.logLevel = "ERROR"
			m.logSplit = false
			m.logScroll = 0
		} else if m.active == 3 {
			if m.logLevel == "ERROR" {
				m.logLevel = "TODO"
			} else {
				m.logLevel = "ERROR"
			}
			m.logScroll = 0
		}
	case "l":
		if m.active == 3 {
			m.cycleLogLevel()
		}
	case "/":
		cmd = m.switchTab(3)
		m.filtering = true
	case "c":
		if m.active == 3 {
			m.logs = nil
			m.logsDedup = nil
			m.logScroll = 0
			m.infraScroll = 0
		}
	case "up", "k":
		switch m.active {
		case 0:
			m.overviewScroll++
		case 1:
			if m.procScroll > 0 {
				m.procScroll--
			}
		case 3:
			m.logFollow = false
			m.logScroll++
		case 4:
			if m.selectedDB > 0 {
				m.selectedDB--
				m.tableScroll = 0
			}
		}
	case "down", "j":
		switch m.active {
		case 0:
			if m.overviewScroll > 0 {
				m.overviewScroll--
			}
		case 1:
			if m.procScroll < len(m.sysSnap.Processes)-1 {
				m.procScroll++
			}
		case 3:
			if m.logScroll > 0 {
				m.logScroll--
				if m.logScroll == 0 {
					m.logFollow = true
				}
			}
		case 4:
			if m.selectedDB < len(m.dbSnap.Databases)-1 {
				m.selectedDB++
				m.tableScroll = 0
			}
		}
	case "i":
		if m.active == 4 && m.selectedDB < len(m.dbSnap.Databases) {
			path := m.dbSnap.Databases[m.selectedDB].Path
			cmd = func() tea.Msg {
				st := m.dbCol.RunIntegrityCheck(path)
				return integrityMsg{path: path, status: st}
			}
		}
	}
	return m, cmd
}

func (m Model) errorCount() int {
	n := 0
	for _, e := range m.logs {
		if e.Level == "ERROR" {
			n++
		}
	}
	return n
}

// appendDedupLog maintains m.logsDedup incrementally: adjacent identical
// entries collapse into a "(repetido)" counter and pam_unix noise is dropped,
// so the Overview feed never re-deduplicates the whole buffer per frame.
func (m *Model) appendDedupLog(e collectors.LogEntry) {
	if strings.Contains(e.Message, "pam_unix(sshd:session)") {
		return
	}
	if n := len(m.logsDedup); n > 0 {
		last := &m.logsDedup[n-1]
		if last.Source == e.Source && last.Level == e.Level && last.Message == e.Message {
			last.Timestamp = e.Timestamp
			if !strings.Contains(last.Meta, "(repetido)") {
				last.Meta = strings.TrimSpace(last.Meta + " (repetido)")
			}
			return
		}
	}
	m.logsDedup = append(m.logsDedup, e)
	if len(m.logsDedup) > m.cfg.MaxLogs {
		m.logsDedup = m.logsDedup[len(m.logsDedup)-m.cfg.MaxLogs:]
	}
}

func isAppSource(src string) bool {
	s := strings.ToLower(src)
	return s == "webapp" || s == "api"
}

func (m Model) matchCommonLogFilter(e collectors.LogEntry) bool {
	if m.logLevel != "TODO" && !strings.EqualFold(e.Level, m.logLevel) {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(m.logFilter))
	if q != "" {
		hay := strings.ToLower(e.Source + " " + e.Message + " " + e.Meta)
		if !strings.Contains(hay, q) {
			return false
		}
	}
	return true
}

func (m Model) filteredByApp(appName string) []collectors.LogEntry {
	var out []collectors.LogEntry
	for _, e := range m.logs {
		if !strings.EqualFold(e.Source, appName) {
			continue
		}
		if m.matchCommonLogFilter(e) {
			out = append(out, e)
		}
	}
	return out
}

func (m Model) filteredInfraLogs() []collectors.LogEntry {
	var out []collectors.LogEntry
	for _, e := range m.logs {
		if isAppSource(e.Source) {
			continue
		}
		if m.matchCommonLogFilter(e) {
			out = append(out, e)
		}
	}
	return out
}

func (m Model) filteredAllLogs() []collectors.LogEntry {
	var out []collectors.LogEntry
	for _, e := range m.logs {
		if m.logAppFilter == 1 && !strings.EqualFold(e.Source, "webapp") {
			continue
		}
		if m.logAppFilter == 2 && !strings.EqualFold(e.Source, "api") {
			continue
		}
		if m.matchCommonLogFilter(e) {
			out = append(out, e)
		}
	}
	return out
}

func (m Model) View() string {
	if !m.viewDirty && m.cachedView != "" {
		return m.cachedView
	}
	return m.renderFrame()
}

func (m Model) renderFrame() string {
	w := m.width
	if w < 72 {
		w = 72
	}
	h := m.height
	if h < 20 {
		h = 20
	}

	header := m.renderHeader(w)
	footer := m.renderFooter(w)
	bodyH := h - 4
	if bodyH < 12 {
		bodyH = 12
	}

	if m.showSettings {
		return lipgloss.JoinVertical(lipgloss.Left, header, m.viewSettings(w, bodyH), footer)
	}

	var content string
	switch m.active {
	case 0:
		content = m.viewOverview(w, bodyH)
	case 1:
		content = m.viewSystem(w, bodyH)
	case 2:
		content = m.viewServices(w, bodyH)
	case 3:
		content = m.viewLogs(w, bodyH)
	case 4:
		content = m.viewSQLite(w, bodyH)
	}

	return lipgloss.JoinVertical(lipgloss.Left, header, content, footer)
}

func (m Model) viewSettings(w, h int) string {
	onOff := func(b bool) string {
		if b {
			return styleGreen.Render("ACTIVO")
		}
		return styleDim.Render("DESACTIVADO")
	}
	autoMan := func(b bool) string {
		if b {
			return styleGreen.Render("AUTOMÁTICA (al abrir)")
		}
		return styleAmber.Render("MANUAL (clic o tecla i)")
	}
	lines := []string{
		"",
		fmt.Sprintf("  %s  Limpiar rutas largas en columna COMANDO:   %s", styleTealBold.Render("[1]"), onOff(m.cleanCommands)),
		"",
		fmt.Sprintf("  %s  Verificación de integridad SQLite:         %s", styleTealBold.Render("[2]"), autoMan(m.autoIntegrity)),
		"",
		fmt.Sprintf("  %s  %s", styleTabActive.Render("Cerrar"), styleDim.Render("(clic aquí o pulsa ESC)")),
	}
	return RenderBox("AJUSTES", strings.Join(lines, "\n"), w, h)
}

func (m Model) renderHeader(w int) string {
	title := styleTitle.Render("bastX")
	if m.demo {
		title += " " + styleAmber.Render("[DEMO]")
	}
	if m.paused {
		title += " " + styleRed.Render("[PAUSA]")
	}
	if m.notice != "" {
		title += " " + styleTealBold.Render(m.notice)
	}
	if m.hostBusy {
		title += " " + styleAmber.Render("[ECO]")
	}
	if errs := m.errorCount(); errs > 0 {
		title += " " + stylePillErr.Render(fmt.Sprintf("%d ERR", errs))
	}
	if m.svcSnap.Security.PendingSecUpd > 0 {
		title += " " + stylePillWarn.Render(fmt.Sprintf("%d PAR", m.svcSnap.Security.PendingSecUpd))
	}

	right := styleDim.Render(fmt.Sprintf("%s  |  %s  |  %.1f MB",
		m.cfg.HostLabel, FormatDateTimeES(NowCDMX()), m.sysSnap.SelfRSSMB))
	gap := w - lipgloss.Width(title) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	row1 := title + strings.Repeat(" ", gap) + right

	var tabs []string
	for i, lbl := range tabLabels {
		text := "[" + lbl + "]"
		if !m.showSettings && i == m.active {
			tabs = append(tabs, styleTabActive.Render(text))
		} else {
			tabs = append(tabs, styleTabInactive.Render(text))
		}
	}
	if m.showSettings {
		tabs = append(tabs, " "+styleTabActive.Render("[Ajustes]"))
	} else {
		tabs = append(tabs, " "+styleTabInactive.Render("[Ajustes]"))
	}
	row2 := strings.Join(tabs, " ")
	divider := styleDim.Render(strings.Repeat("─", w))
	// Hard clip both header rows: long notices/hostnames must never overflow
	// narrow terminals (tab hit spans stay valid, only the render is clipped).
	clip := lipgloss.NewStyle().MaxWidth(w)
	return lipgloss.JoinVertical(lipgloss.Left, clip.Render(row1), clip.Render(row2), divider)
}

func (m Model) renderFooter(w int) string {
	if m.showSettings {
		return styleFooter.Width(w).Render("Clic en opción o teclas 1 / 2  |  ESC Cerrar")
	}
	var hints string
	switch m.active {
	case 0:
		hints = "Clic en pestañas / rueda para scroll  |  e Errores  |  u Actualizar  |  p Pausar  |  q Salir"
	case 1:
		sortNames := []string{"RAM", "CPU", "PID"}
		hints = fmt.Sprintf("Clic en gráfica/escala o m/t  |  Rueda o ←/→ Historial  |  Clic procesos o s (%s)  |  q Salir", sortNames[m.procSort])
	case 2:
		hints = "Clic en pestañas  |  r Refrescar  |  p Pausar  |  q Salir"
	case 3:
		hints = "Clic en filtros  |  Rueda para scroll  |  / Buscar  |  c Limpiar  |  q Salir"
	case 4:
		hints = "Clic en BD o Integridad  |  Rueda para scroll tablas  |  r Refrescar  |  q Salir"
	}
	return styleFooter.Width(w).Render(Truncate(hints, w-2))
}
