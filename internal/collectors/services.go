package collectors

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"bastx/internal/config"
)

var validUnitName = regexp.MustCompile(`^[A-Za-z0-9_.@-]+$`)

// ServiceStatus holds runtime health for one systemd service.
type ServiceStatus struct {
	Name        string
	Unit        string
	Category    string
	PortLabel   string
	ActiveState string // active, inactive, failed, not-found
	SubState    string // running, exited, dead
	Uptime      string
	HealthOK    bool
	HealthText  string
	Details     string
}

// ListeningSocket represents a local listening TCP/UDP socket.
type ListeningSocket struct {
	Proto   string
	Addr    string
	Process string
}

// SecuritySummary aggregates read-only host security posture.
type SecuritySummary struct {
	UFWActive      bool
	UFWDefaultDeny bool
	SSHKeyOnly     bool
	BannedIPs      int
	PendingSecUpd  int
}

// ServicesSnapshot aggregates services, sockets, and security state.
type ServicesSnapshot struct {
	Services []ServiceStatus
	Sockets  []ListeningSocket
	Security SecuritySummary
}

// ServicesCollector polls systemd units, local HTTP health, sockets, and security summary.
type ServicesCollector struct {
	cfg           config.Config
	demo          bool
	client        *http.Client
	lastSecCheck  time.Time
	cachedSec     SecuritySummary
	lastSockCheck time.Time
	cachedSockets []ListeningSocket
}

// NewServicesCollector creates a ServicesCollector with loopback-only HTTP health checks.
func NewServicesCollector(cfg config.Config, demo bool) *ServicesCollector {
	return &ServicesCollector{
		cfg:  cfg,
		demo: demo,
		client: &http.Client{
			// Short probe budget: parallel loopback checks must never hold
			// the snapshot hostage while the box is under load.
			Timeout: 800 * time.Millisecond,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

// Collect gathers service statuses, sockets, and cached security posture.
func (c *ServicesCollector) Collect() ServicesSnapshot {
	if c.demo || runtime.GOOS != "linux" {
		return c.collectDemo()
	}

	// Refresh slower security checks (ufw, sshd, fail2ban, apt) every 5 min:
	// 4-5 forks are too expensive on a low-power core to pay every minute.
	if time.Since(c.lastSecCheck) > 300*time.Second || c.lastSecCheck.IsZero() {
		c.cachedSec = collectSecuritySummary()
		c.lastSecCheck = time.Now()
	}

	// Batch ALL systemd units into ONE single systemctl show call (14 forks -> 1 fork = zero CPU spikes).
	unitProps := batchInspectUnits(c.cfg.Services)
	services := c.collectServices(unitProps)

	// ss forks (with a sudo attempt) are cached for 60s instead of every poll.
	if time.Since(c.lastSockCheck) > 60*time.Second || c.lastSockCheck.IsZero() {
		c.cachedSockets = collectListeningSockets()
		c.lastSockCheck = time.Now()
	}

	return ServicesSnapshot{
		Services: services,
		Sockets:  c.cachedSockets,
		Security: c.cachedSec,
	}
}

func (c *ServicesCollector) collectDemo() ServicesSnapshot {
	return ServicesSnapshot{
		Services: []ServiceStatus{
			{Name: "webapp", Unit: "webapp.service", Category: "PRODUCCIÓN", PortLabel: ":8080", ActiveState: "active", SubState: "running", Uptime: "3d 12h 45m", HealthOK: true, HealthText: "OK (2ms)", Details: "OK (2ms)"},
			{Name: "api", Unit: "api.service", Category: "PRODUCCIÓN", PortLabel: ":8081", ActiveState: "active", SubState: "running", Uptime: "3d 12h 40m", HealthOK: true, HealthText: "OK (3ms)", Details: "OK (3ms)"},
			{Name: "cloudflared", Unit: "cloudflared.service", Category: "RED Y SEGURIDAD", ActiveState: "active", SubState: "running", Uptime: "14d 06h", HealthOK: true, Details: "Túnel conectado"},
			{Name: "tailscaled", Unit: "tailscaled.service", Category: "RED Y SEGURIDAD", ActiveState: "active", SubState: "running", Uptime: "14d 06h", HealthOK: true, Details: "Red activa"},
			{Name: "ufw", Unit: "ufw.service", Category: "RED Y SEGURIDAD", ActiveState: "active", SubState: "exited", Uptime: "14d 06h", HealthOK: true, Details: "Activo"},
			{Name: "fail2ban", Unit: "fail2ban.service", Category: "RED Y SEGURIDAD", ActiveState: "active", SubState: "running", Uptime: "14d 06h", HealthOK: true, Details: "0 bloqueadas"},
			{Name: "unattended-upgrades", Unit: "unattended-upgrades.service", Category: "SISTEMA", ActiveState: "active", SubState: "running", Uptime: "14d 06h", HealthOK: true, Details: "Activas"},
		},
		Sockets: []ListeningSocket{
			{Proto: "tcp", Addr: "Local :8080", Process: "webapp"},
			{Proto: "tcp", Addr: "Local :8081", Process: "api"},
			{Proto: "tcp", Addr: "Local :20241", Process: "cloudflared"},
			{Proto: "tcp", Addr: "SSH :22 (Tailscale)", Process: "sshd"},
		},
		Security: SecuritySummary{
			UFWActive:      true,
			UFWDefaultDeny: true,
			SSHKeyOnly:     true,
			BannedIPs:      0,
			PendingSecUpd:  0,
		},
	}
}

func batchInspectUnits(targets []config.ServiceTarget) map[string]map[string]string {
	result := make(map[string]map[string]string, len(targets))
	if len(targets) == 0 {
		return result
	}
	args := []string{"show", "--property=Id,LoadState,ActiveState,SubState,ActiveEnterTimestamp", "--"}
	for _, t := range targets {
		if validUnitName.MatchString(t.Unit) {
			args = append(args, t.Unit)
		}
	}
	out := runCmd(2*time.Second, "systemctl", args...)
	blocks := strings.Split(strings.TrimSpace(out), "\n\n")
	for i, blk := range blocks {
		props := parseKV(blk)
		id := props["Id"]
		if id == "" && i < len(targets) {
			id = targets[i].Unit
		}
		if id != "" {
			result[id] = props
		}
	}
	return result
}

// collectServices builds unit statuses and probes loopback health endpoints
// in PARALLEL — sequential 2x800ms worst case becomes ~1x800ms.
func (c *ServicesCollector) collectServices(unitProps map[string]map[string]string) []ServiceStatus {
	services := make([]ServiceStatus, len(c.cfg.Services))
	var wg sync.WaitGroup
	for i := range c.cfg.Services {
		target := c.cfg.Services[i]
		st := buildUnitStatus(target, unitProps[target.Unit], c.cachedSec)

		if target.HealthURL == "" {
			services[i] = st
			continue
		}
		if !isLoopbackURL(target.HealthURL) {
			st.HealthOK = false
			st.HealthText = "URL bloqueada (solo loopback)"
			st.Details = st.HealthText
			services[i] = st
			continue
		}
		if st.ActiveState != "active" {
			// Unit down: report its state instead of wasting a probe.
			st.HealthOK = false
			st.HealthText = st.ActiveState
			st.Details = st.ActiveState
			services[i] = st
			continue
		}
		services[i] = st
		wg.Add(1)
		go func(dst *ServiceStatus, url string) {
			defer wg.Done()
			start := time.Now()
			resp, err := c.client.Get(url)
			lat := time.Since(start).Milliseconds()
			if err != nil {
				dst.HealthOK = false
				dst.HealthText = "Sin respuesta"
			} else {
				_ = resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					dst.HealthOK = true
					dst.HealthText = fmt.Sprintf("OK (%dms)", lat)
				} else {
					dst.HealthOK = false
					dst.HealthText = fmt.Sprintf("HTTP %d (%dms)", resp.StatusCode, lat)
				}
			}
			dst.Details = dst.HealthText
		}(&services[i], target.HealthURL)
	}
	wg.Wait()
	return services
}

func buildUnitStatus(target config.ServiceTarget, props map[string]string, sec SecuritySummary) ServiceStatus {
	st := ServiceStatus{
		Name:      target.Name,
		Unit:      target.Unit,
		Category:  target.Category,
		PortLabel: target.PortLabel,
	}
	if st.Category == "" {
		st.Category = "SISTEMA"
	}
	if props == nil || props["LoadState"] == "not-found" {
		st.ActiveState = "not-found"
		st.SubState = "missing"
		st.Details = "No instalado"
		return st
	}
	st.ActiveState = props["ActiveState"]
	if st.ActiveState == "" {
		st.ActiveState = "desconocido"
	}
	st.SubState = props["SubState"]

	if st.ActiveState == "active" {
		st.HealthOK = true
		if t, err := parseSystemdTime(strings.TrimSpace(props["ActiveEnterTimestamp"])); err == nil {
			st.Uptime = FormatDuration(time.Since(t))
		}
	}

	switch target.Name {
	case "ufw":
		if sec.UFWActive {
			st.ActiveState = "active"
			st.SubState = "exited"
			st.HealthOK = true
			st.Details = "Activo"
		} else {
			st.Details = "Inactivo"
		}
	case "fail2ban":
		st.Details = fmt.Sprintf("%d bloqueadas", sec.BannedIPs)
	case "cloudflared":
		if st.ActiveState == "active" {
			st.Details = "Túnel conectado"
		}
	case "tailscaled":
		if st.ActiveState == "active" {
			st.Details = "Red activa"
		}
	case "unattended-upgrades":
		if st.ActiveState == "active" {
			st.Details = "Activas"
		}
	default:
		st.Details = st.SubState
	}

	return st
}

func collectListeningSockets() []ListeningSocket {
	out := runCmd(2*time.Second, "sudo", "-n", "ss", "-tlnp")
	if strings.TrimSpace(out) == "" {
		out = runCmd(2*time.Second, "ss", "-tlnp")
	}
	procRe := regexp.MustCompile(`"([^"]+)"`)
	seen := make(map[string]bool)
	var sockets []ListeningSocket
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] == "State" || fields[0] == "Netid" {
			continue
		}
		localAddr := fields[3]
		proc := "sistema"
		if len(fields) >= 6 {
			if m := procRe.FindStringSubmatch(fields[5]); len(m) == 2 {
				proc = m[1]
			}
		}
		addr := friendlySocketAddr(localAddr, proc)
		key := addr + "|" + proc
		if seen[key] {
			continue
		}
		seen[key] = true
		sockets = append(sockets, ListeningSocket{
			Proto:   "tcp",
			Addr:    addr,
			Process: proc,
		})
	}
	return sockets
}

func friendlySocketAddr(addr, proc string) string {
	idx := strings.LastIndex(addr, ":")
	port := ""
	if idx >= 0 {
		port = addr[idx:]
	}
	switch {
	case (strings.HasPrefix(addr, "0.0.0.0:") || strings.HasPrefix(addr, "[::]:")) && port == ":22":
		return "SSH :22 (Tailscale)"
	case strings.HasPrefix(addr, "127.") || strings.HasPrefix(addr, "[::1]:"):
		if port == ":53" {
			return "Local :53 (DNS)"
		}
		return "Local " + port
	case strings.Contains(addr, "%tailscale0:"):
		return "Tailscale " + port
	case strings.HasPrefix(addr, "0.0.0.0:") || strings.HasPrefix(addr, "[::]:"):
		return "Público " + port
	default:
		return "Interno " + port
	}
}

// RunSecurityUpdates runs apt-get update & upgrade directly without invoking a shell.
func RunSecurityUpdates(demo bool) string {
	if demo || runtime.GOOS != "linux" {
		return "Actualizado (demo)"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	c1 := exec.CommandContext(ctx, "sudo", "-n", "apt-get", "-o", "DPkg::Lock::Timeout=60", "update", "-qq")
	if err := c1.Run(); err != nil {
		return "Error al actualizar"
	}
	c2 := exec.CommandContext(ctx, "sudo", "-n", "env", "DEBIAN_FRONTEND=noninteractive",
		"apt-get", "-o", "DPkg::Lock::Timeout=60", "upgrade", "-y",
		"-o", "Dpkg::Options::=--force-confdef",
		"-o", "Dpkg::Options::=--force-confold",
	)
	if err := c2.Run(); err != nil {
		return "Error al actualizar"
	}
	return "Sistema actualizado"
}

func collectSecuritySummary() SecuritySummary {
	var sec SecuritySummary

	ufwOut := runCmd(2*time.Second, "sudo", "-n", "ufw", "status", "verbose")
	if strings.Contains(ufwOut, "Status: active") {
		sec.UFWActive = true
	}
	if strings.Contains(ufwOut, "deny (incoming)") {
		sec.UFWDefaultDeny = true
	}

	sshdOut := runCmd(2*time.Second, "sudo", "-n", "sshd", "-T")
	if strings.Contains(sshdOut, "passwordauthentication no") && strings.Contains(sshdOut, "permitrootlogin no") {
		sec.SSHKeyOnly = true
	}

	f2bOut := runCmd(2*time.Second, "sudo", "-n", "fail2ban-client", "status", "sshd")
	for _, line := range strings.Split(f2bOut, "\n") {
		if strings.Contains(line, "Currently banned:") {
			parts := strings.Split(line, ":")
			if len(parts) == 2 {
				sec.BannedIPs, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
			}
		}
	}

	aptOut := runCmd(5*time.Second, "apt", "list", "--upgradable")
	for _, line := range strings.Split(aptOut, "\n") {
		if strings.Contains(strings.ToLower(line), "security") {
			sec.PendingSecUpd++
		}
	}

	return sec
}

func runCmd(timeout time.Duration, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, _ := exec.CommandContext(ctx, name, args...).Output()
	return string(out)
}

func parseKV(s string) map[string]string {
	m := make(map[string]string)
	for _, line := range strings.Split(s, "\n") {
		idx := strings.IndexByte(line, '=')
		if idx > 0 {
			m[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
	return m
}

func parseSystemdTime(s string) (time.Time, error) {
	layouts := []string{
		"Mon 2006-01-02 15:04:05 MST",
		"Mon 2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05 MST",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparsed time: %s", s)
}
