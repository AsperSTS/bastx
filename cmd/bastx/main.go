package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"bastx/internal/config"
	"bastx/internal/tui"
)

func main() {
	// Soft memory cap tuned for the 1 GB RAM VPS: generous enough that the GC
	// runs at a normal cadence (no thrash on a low-power core), tiny next to the
	// production services sharing the box.
	debug.SetMemoryLimit(64 << 20)

	cfgPath := flag.String("config", "", "Path to optional JSON config file")
	demo := flag.Bool("demo", false, "Run with simulated VPS telemetry (useful on macOS)")
	showVer := flag.Bool("version", false, "Print bastX version and exit")
	flag.Parse()

	// No real /proc telemetry outside Linux: force demo mode so simulated data
	// is always labeled [DEMO] instead of masquerading as a live VPS.
	if runtime.GOOS != "linux" {
		*demo = true
	}

	// Self-demote CPU priority (nice 19): monitoring must never compete with
	// API / WebApp for the low-memory baseline. Best effort, ignore errors.
	_ = syscall.Setpriority(0 /* PRIO_PROCESS */, 0, 19)

	if *showVer {
		fmt.Printf("bastX %s\n", tui.AppVersion)
		return
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bastX config error: %v\n", err)
		os.Exit(1)
	}

	model := tui.NewModel(cfg, *demo)
	p := tea.NewProgram(
		model,
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
		tea.WithFPS(15),
	)
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "bastX error: %v\n", err)
		os.Exit(1)
	}
}
