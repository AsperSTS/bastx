package collectors

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// NetIfaceStats holds per-interface throughput in bytes/sec.
type NetIfaceStats struct {
	Name      string
	RxBytesPS float64
	TxBytesPS float64
	RxHistory []float64
	TxHistory []float64
}

// ProcessInfo represents a single top process row.
type ProcessInfo struct {
	PID     int
	User    string
	Service string
	CPUPct  float64
	MemPct  float64
	RSSMB   float64
	Command string
}

// SystemSnapshot holds all host resource telemetry.
type SystemSnapshot struct {
	CPUPct       float64
	CPUHistory   []float64
	RAMHistory   []float64
	NetRxHistory []float64 // KB/s download (↓)
	NetTxHistory []float64 // KB/s upload (↑)
	SampleTimes  []time.Time
	TotalRxBPS   float64
	TotalTxBPS   float64
	Load1        float64
	Load5        float64
	Load15       float64
	Uptime       time.Duration
	RAMUsedMiB   float64
	RAMFreeMiB   float64
	RAMCacheMiB  float64
	RAMTotalMiB  float64
	SwapUsedMiB  float64
	SwapTotalMiB float64
	DiskUsedGiB  float64
	DiskTotalGiB float64
	SelfRSSMB    float64
	NetIfaces    []NetIfaceStats
	Processes    []ProcessInfo
}

type cpuSample struct {
	idle  uint64
	total uint64
}

type netSample struct {
	rx uint64
	tx uint64
}

// SystemCollector reads Linux /proc telemetry with minimal overhead and zero forks.
type SystemCollector struct {
	demo        bool
	prevCPU     cpuSample
	hasPrevCPU  bool
	prevNet     map[string]netSample
	prevNetTime time.Time
	cpuHist     []float64
	ramHist     []float64
	netRxTot    []float64
	netTxTot    []float64
	sampleTimes []time.Time
	netRxHist   map[string][]float64
	netTxHist   map[string][]float64
	prevProc    map[int]uint64
	prevProcTot uint64
	lastProcs   []ProcessInfo
	uidMap      map[string]string
	demoTick    int
}

// NewSystemCollector initializes a SystemCollector.
func NewSystemCollector(demo bool) *SystemCollector {
	return &SystemCollector{
		demo:      demo,
		prevNet:   make(map[string]netSample),
		netRxHist: make(map[string][]float64),
		netTxHist: make(map[string][]float64),
		prevProc:  make(map[int]uint64),
		uidMap:    loadPasswdUsers(),
	}
}

// Collect returns the latest SystemSnapshot. Set includeProcs=false to skip /proc/[pid] scans when Processes table is hidden.
func (c *SystemCollector) Collect(includeProcs bool) SystemSnapshot {
	if c.demo || runtime.GOOS != "linux" {
		return c.collectDemo()
	}
	var snap SystemSnapshot

	// 1. CPU
	if cur, ok := readProcCPU(); ok {
		if c.hasPrevCPU && cur.total > c.prevCPU.total {
			dt := float64(cur.total - c.prevCPU.total)
			di := float64(cur.idle - c.prevCPU.idle)
			snap.CPUPct = clamp((1.0-di/dt)*100.0, 0, 100)
		}
		c.prevCPU = cur
		c.hasPrevCPU = true
	}
	const maxSamples = 600 // 10 minutes at 1s interval (~4.8 KB per series)
	now := time.Now()
	c.sampleTimes = appendBoundedTime(c.sampleTimes, now, maxSamples)
	snap.SampleTimes = append([]time.Time(nil), c.sampleTimes...)

	c.cpuHist = appendBounded(c.cpuHist, snap.CPUPct, maxSamples)
	snap.CPUHistory = append([]float64(nil), c.cpuHist...)

	// 2. Load & Uptime
	snap.Load1, snap.Load5, snap.Load15 = readProcLoad()
	snap.Uptime = readProcUptime()

	// 3. Memory & Swap
	snap.RAMUsedMiB, snap.RAMFreeMiB, snap.RAMCacheMiB, snap.RAMTotalMiB, snap.SwapUsedMiB, snap.SwapTotalMiB = readProcMem()
	ramPct := 0.0
	if snap.RAMTotalMiB > 0 {
		ramPct = (snap.RAMUsedMiB / snap.RAMTotalMiB) * 100.0
	}
	c.ramHist = appendBounded(c.ramHist, ramPct, maxSamples)
	snap.RAMHistory = append([]float64(nil), c.ramHist...)

	// 4. Disk (/)
	snap.DiskUsedGiB, snap.DiskTotalGiB = readDiskRoot()

	// 5. Self RSS
	snap.SelfRSSMB = readSelfRSSMB()

	// 6. Network (separate ↓ RX and ↑ TX totals)
	snap.NetIfaces = c.readProcNet()
	var totRxBPS, totTxBPS float64
	for _, iface := range snap.NetIfaces {
		totRxBPS += iface.RxBytesPS
		totTxBPS += iface.TxBytesPS
	}
	snap.TotalRxBPS = totRxBPS
	snap.TotalTxBPS = totTxBPS
	c.netRxTot = appendBounded(c.netRxTot, totRxBPS/1024.0, maxSamples)
	c.netTxTot = appendBounded(c.netTxTot, totTxBPS/1024.0, maxSamples)
	snap.NetRxHistory = append([]float64(nil), c.netRxTot...)
	snap.NetTxHistory = append([]float64(nil), c.netTxTot...)

	// 7. Top processes (only scan /proc/[pid] when requested; keep lastProcs cached to prevent flicker!)
	if includeProcs {
		c.lastProcs = c.readTopProcesses(snap.RAMTotalMiB, c.prevCPU.total)
	}
	snap.Processes = append([]ProcessInfo(nil), c.lastProcs...)

	return snap
}

func (c *SystemCollector) collectDemo() SystemSnapshot {
	const maxSamples = 600
	now := time.Now()
	// Pre-populate 10 minutes of realistic history on first demo tick so 1/5/10 Min + pan work immediately!
	if len(c.cpuHist) == 0 {
		for i := maxSamples - 1; i >= 0; i-- {
			t := now.Add(-time.Duration(i) * time.Second)
			c.sampleTimes = append(c.sampleTimes, t)
			// Realistic baseline CPU (2-6%) with distinct spikes
			cpu := 2.4 + float64((i*7)%40)/10.0
			if i == 420 || i == 210 || i == 45 {
				cpu = 42.5
			} else if i == 419 || i == 209 || i == 44 {
				cpu = 74.0
			} else if i == 110 {
				cpu = 89.5
			}
			c.cpuHist = append(c.cpuHist, cpu)

			// Subtle realistic RAM drift (28.5% -> 31.8% with gentle waves)
			ram := 29.2 + 1.1*float64((i%60)-30)/30.0 + float64((i/120)%3)*0.4
			c.ramHist = append(c.ramHist, ram)

			// Network RX/TX with clear traffic bursts
			rx := 3.5 + float64((i*13)%12)
			tx := 2.1 + float64((i*11)%9)
			if i%95 < 4 {
				rx = 92.0 + float64((i*17)%45)
				tx = 38.0 + float64((i*7)%20)
			}
			c.netRxTot = append(c.netRxTot, rx)
			c.netTxTot = append(c.netTxTot, tx)
		}
	}

	c.demoTick++
	cpuVals := []float64{3.2, 4.8, 12.4, 6.1, 2.9, 18.5, 4.2, 3.6}
	cpu := cpuVals[c.demoTick%len(cpuVals)]
	ram := 29.8 + float64(c.demoTick%9)*0.25
	rx1 := 8.0 + float64((c.demoTick*17)%32)
	tx1 := 5.0 + float64((c.demoTick*11)%24)
	if c.demoTick%12 == 0 {
		rx1 = 118.4
		tx1 = 44.2
	}
	rx2 := 2.0 + float64((c.demoTick*3)%8)
	tx2 := 1.5 + float64((c.demoTick*4)%6)

	c.sampleTimes = appendBoundedTime(c.sampleTimes, now, maxSamples)
	c.cpuHist = appendBounded(c.cpuHist, cpu, maxSamples)
	c.ramHist = appendBounded(c.ramHist, ram, maxSamples)
	c.netRxTot = appendBounded(c.netRxTot, rx1+rx2, maxSamples)
	c.netTxTot = appendBounded(c.netTxTot, tx1+tx2, maxSamples)

	return SystemSnapshot{
		CPUPct:       cpu,
		CPUHistory:   append([]float64(nil), c.cpuHist...),
		RAMHistory:   append([]float64(nil), c.ramHist...),
		NetRxHistory: append([]float64(nil), c.netRxTot...),
		NetTxHistory: append([]float64(nil), c.netTxTot...),
		SampleTimes:  append([]time.Time(nil), c.sampleTimes...),
		TotalRxBPS:   (rx1 + rx2) * 1024,
		TotalTxBPS:   (tx1 + tx2) * 1024,
		Load1:        0.18,
		Load5:        0.15,
		Load15:       0.12,
		Uptime:       14*24*time.Hour + 6*time.Hour + 18*time.Minute,
		RAMUsedMiB:   ram / 100.0 * 952.0,
		RAMFreeMiB:   74,
		RAMCacheMiB:  590,
		RAMTotalMiB:  952,
		SwapUsedMiB:  0,
		SwapTotalMiB: 2048,
		DiskUsedGiB:  5.2,
		DiskTotalGiB: 45.0,
		SelfRSSMB:    14.2,
		NetIfaces: []NetIfaceStats{
			{Name: "ens3", RxBytesPS: rx1 * 1024, TxBytesPS: tx1 * 1024},
			{Name: "tailscale0", RxBytesPS: rx2 * 1024, TxBytesPS: tx2 * 1024},
		},
		Processes: []ProcessInfo{
			{PID: 1423, User: "webapp", Service: "webapp", CPUPct: 1.4, MemPct: 1.7, RSSMB: 15.8, Command: "/opt/webapp/webapp"},
			{PID: 1399, User: "api", Service: "api", CPUPct: 1.1, MemPct: 3.4, RSSMB: 32.4, Command: "/usr/local/bin/api-server"},
			{PID: 1256, User: "root", Service: "cloudflared", CPUPct: 0.6, MemPct: 4.0, RSSMB: 38.2, Command: "/usr/bin/cloudflared tunnel run --token-file /etc/cloudflared/token"},
			{PID: 1189, User: "root", Service: "tailscaled", CPUPct: 0.4, MemPct: 4.2, RSSMB: 39.6, Command: "/usr/sbin/tailscaled --state=/var/lib/tailscale/tailscaled.state"},
			{PID: 1024, User: "root", Service: "fail2ban", CPUPct: 0.2, MemPct: 3.6, RSSMB: 34.3, Command: "/usr/bin/python3 /usr/bin/fail2ban-server -xf start"},
			{PID: 944, User: "root", Service: "snapd", CPUPct: 0.0, MemPct: 4.4, RSSMB: 41.8, Command: "/usr/lib/snapd/snapd"},
		},
	}
}

func readProcCPU() (cpuSample, bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuSample{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return cpuSample{}, false
	}
	fields := strings.Fields(sc.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuSample{}, false
	}
	var total, idle uint64
	for i := 1; i < len(fields); i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			continue
		}
		total += v
		if i == 4 || i == 5 { // idle + iowait
			idle += v
		}
	}
	return cpuSample{idle: idle, total: total}, true
}

func readProcLoad() (float64, float64, float64) {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0
	}
	f := strings.Fields(string(raw))
	if len(f) < 3 {
		return 0, 0, 0
	}
	l1, _ := strconv.ParseFloat(f[0], 64)
	l5, _ := strconv.ParseFloat(f[1], 64)
	l15, _ := strconv.ParseFloat(f[2], 64)
	return l1, l5, l15
}

func readProcUptime() time.Duration {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(raw))
	if len(f) == 0 {
		return 0
	}
	secs, _ := strconv.ParseFloat(f[0], 64)
	return time.Duration(secs * float64(time.Second))
}

func readProcMem() (used, free, cache, total, swapUsed, swapTotal float64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return
	}
	defer f.Close()
	kv := make(map[string]float64)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Fields(sc.Text())
		if len(parts) < 2 {
			continue
		}
		key := strings.TrimSuffix(parts[0], ":")
		val, err := strconv.ParseFloat(parts[1], 64)
		if err == nil {
			kv[key] = val / 1024.0 // KiB -> MiB
		}
	}
	total = kv["MemTotal"]
	free = kv["MemFree"]
	buffers := kv["Buffers"]
	cached := kv["Cached"]
	sreclaim := kv["SReclaimable"]
	shmem := kv["Shmem"]
	cache = buffers + cached + sreclaim
	// Match htop's exact RAM used calculation: Total - Free - Buffers - (Cached - Shmem) - SReclaimable.
	used = clamp(total-free-buffers-cached-sreclaim+shmem, 0, total)
	swapTotal = kv["SwapTotal"]
	swapUsed = clamp(swapTotal-kv["SwapFree"], 0, swapTotal)
	return
}

func readDiskRoot() (usedGiB, totalGiB float64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err != nil {
		return 0, 0
	}
	total := float64(st.Blocks) * float64(st.Bsize)
	free := float64(st.Bavail) * float64(st.Bsize)
	used := total - free
	const gib = 1024.0 * 1024.0 * 1024.0
	return used / gib, total / gib
}

func readSelfRSSMB() float64 {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				kb, _ := strconv.ParseFloat(f[1], 64)
				return kb / 1024.0
			}
		}
	}
	return 0
}

func (c *SystemCollector) readProcNet() []NetIfaceStats {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return nil
	}
	defer f.Close()

	now := time.Now()
	dt := now.Sub(c.prevNetTime).Seconds()
	var out []NetIfaceStats
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "lo" {
			continue
		}
		fields := strings.Fields(line[idx+1:])
		if len(fields) < 10 {
			continue
		}
		rx, _ := strconv.ParseUint(fields[0], 10, 64)
		tx, _ := strconv.ParseUint(fields[8], 10, 64)
		var rxps, txps float64
		if prev, ok := c.prevNet[name]; ok && dt > 0.1 {
			if rx >= prev.rx {
				rxps = float64(rx-prev.rx) / dt
			}
			if tx >= prev.tx {
				txps = float64(tx-prev.tx) / dt
			}
		}
		c.prevNet[name] = netSample{rx: rx, tx: tx}
		c.netRxHist[name] = appendBounded(c.netRxHist[name], rxps/1024.0, 24)
		c.netTxHist[name] = appendBounded(c.netTxHist[name], txps/1024.0, 24)
		out = append(out, NetIfaceStats{
			Name:      name,
			RxBytesPS: rxps,
			TxBytesPS: txps,
			RxHistory: append([]float64(nil), c.netRxHist[name]...),
			TxHistory: append([]float64(nil), c.netTxHist[name]...),
		})
	}
	c.prevNetTime = now
	// Busiest interfaces first: alphabetical top-3 could hide ens3 behind a
	// pile of idle veth/docker interfaces.
	sort.Slice(out, func(i, j int) bool {
		ti := out[i].RxBytesPS + out[i].TxBytesPS
		tj := out[j].RxBytesPS + out[j].TxBytesPS
		if ti != tj {
			return ti > tj
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

func (c *SystemCollector) readTopProcesses(totalRAMMiB float64, curTotalCPU uint64) []ProcessInfo {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	uidMap := c.uidMap
	dtCPU := uint64(0)
	if curTotalCPU > c.prevProcTot && c.prevProcTot > 0 {
		dtCPU = curTotalCPU - c.prevProcTot
	}
	nextProc := make(map[int]uint64, len(entries))

	// Phase 1: /proc/<pid>/stat only (ONE read per process). cmdline and
	// status are deferred to phase 2 for the top 15 only — ~85% fewer file
	// reads per scan, which matters on a low-power core under load.
	type procCore struct {
		pid    int
		comm   string
		cpuPct float64
		rssMB  float64
	}
	var cores []procCore

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		statRaw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(statRaw)
		lpar := strings.IndexByte(s, '(')
		rpar := strings.LastIndexByte(s, ')')
		if lpar < 0 || rpar <= lpar {
			continue
		}
		comm := s[lpar+1 : rpar]
		rest := strings.Fields(s[rpar+1:])
		if len(rest) < 22 {
			continue
		}
		utime, _ := strconv.ParseUint(rest[11], 10, 64)
		stime, _ := strconv.ParseUint(rest[12], 10, 64)
		rssPages, _ := strconv.ParseUint(rest[21], 10, 64)
		rssMB := float64(rssPages*uint64(os.Getpagesize())) / (1024.0 * 1024.0)
		if rssMB < 0.5 {
			continue
		}
		procTime := utime + stime
		nextProc[pid] = procTime
		var cpuPct float64
		if prev, ok := c.prevProc[pid]; ok && dtCPU > 0 && procTime >= prev {
			cpuPct = (float64(procTime-prev) / float64(dtCPU)) * 100.0 * float64(runtime.NumCPU())
		}
		cores = append(cores, procCore{pid: pid, comm: comm, cpuPct: cpuPct, rssMB: rssMB})
	}
	c.prevProc = nextProc
	c.prevProcTot = curTotalCPU

	sort.Slice(cores, func(i, j int) bool { return cores[i].rssMB > cores[j].rssMB })
	if len(cores) > 15 {
		cores = cores[:15]
	}

	// Phase 2: expensive per-process detail reads only for the visible top 15.
	procs := make([]ProcessInfo, 0, len(cores))
	for _, pc := range cores {
		var memPct float64
		if totalRAMMiB > 0 {
			memPct = (pc.rssMB / totalRAMMiB) * 100.0
		}
		pidStr := strconv.Itoa(pc.pid)
		procs = append(procs, ProcessInfo{
			PID:     pc.pid,
			User:    readProcUser(pidStr, uidMap),
			Service: pc.comm,
			CPUPct:  pc.cpuPct,
			MemPct:  memPct,
			RSSMB:   pc.rssMB,
			Command: readCmdline(pidStr, pc.comm),
		})
	}
	return procs
}

func readCmdline(pidStr, fallback string) string {
	raw, err := os.ReadFile(filepath.Join("/proc", pidStr, "cmdline"))
	if err != nil || len(raw) == 0 {
		return fallback
	}
	parts := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	cmd := strings.Join(parts, " ")
	if strings.TrimSpace(cmd) == "" {
		return fallback
	}
	return redactSecrets(cmd)
}

func readProcUser(pidStr string, uidMap map[string]string) string {
	raw, err := os.ReadFile(filepath.Join("/proc", pidStr, "status"))
	if err != nil {
		return "?"
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "Uid:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				if name, ok := uidMap[f[1]]; ok {
					return name
				}
				return f[1]
			}
		}
	}
	return "?"
}

func loadPasswdUsers() map[string]string {
	m := make(map[string]string)
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), ":")
		if len(parts) >= 3 {
			m[parts[2]] = parts[0]
		}
	}
	return m
}

func appendBounded(s []float64, v float64, max int) []float64 {
	s = append(s, v)
	if len(s) > max {
		s = s[len(s)-max:]
	}
	return s
}

func appendBoundedTime(s []time.Time, v time.Time, max int) []time.Time {
	s = append(s, v)
	if len(s) > max {
		s = s[len(s)-max:]
	}
	return s
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// FormatDuration formats uptime concisely (e.g. "14d 06h 18m").
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%dd %02dh %02dm", days, hours, mins)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %02dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}
