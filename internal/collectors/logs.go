package collectors

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	cdmxZone      = loadCDMXZone()
	reCloudflared = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z)\s+(INF|WRN|ERR|DBG)\s+(.*)$`)
	reKVToken     = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.-]*)=("[^"]*"|\S+)$`)
	reErrWord     = regexp.MustCompile(`(?i)\b(error|fatal|panic|failed|denied|refused)\b`)
	reWarnWord    = regexp.MustCompile(`(?i)\b(warn|warning|timeout|retry)\b`)
	reSSHAccepted = regexp.MustCompile(`^Accepted publickey for (\S+) from (\S+) port (\d+)`)
	reSecretKV    = regexp.MustCompile(`(?i)\b(token|secret|password|passwd|apikey|api_key|authorization|bearer|access_token|refresh_token)=("[^"]*"|\S+)`)
	reSecretJSON  = regexp.MustCompile(`(?i)"(token|secret|password|passwd|apikey|api_key|authorization|bearer|access_token|refresh_token)"\s*:\s*("[^"]*"|\S+)`)
	reIPv4        = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
)

func redactSecrets(s string) string {
	// JSON style ("token":"x") first so structured slog lines are covered too,
	// then classic key=value tokens.
	s = reSecretJSON.ReplaceAllString(s, `"$1": "[REDACTED]"`)
	s = reSecretKV.ReplaceAllString(s, "$1=[REDACTED]")
	// Project guardrail: never show public IPs on screen (sshd "from 1.2.3.4").
	return reIPv4.ReplaceAllString(s, "[IP]")
}

func loadCDMXZone() *time.Location {
	if loc, err := time.LoadLocation("America/Mexico_City"); err == nil {
		return loc
	}
	return time.FixedZone("CDMX", -6*3600)
}

func formatCDMXClock(t time.Time) string {
	return t.In(cdmxZone).Format("15:04:05")
}

func parseISOToCDMX(s string) (string, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return formatCDMXClock(t), true
		}
	}
	return "", false
}

// LogEntry is a clean, human-scannable parsed log event.
type LogEntry struct {
	Timestamp string
	Source    string
	Level     string // INFO, WARN, ERROR, DEBUG
	Message   string
	Meta      string // Clean sorted key=value pairs
}

// ParseLogLine converts a raw JSON (slog), cloudflared, or plain-text journal line into a clean LogEntry.
func ParseLogLine(source, raw string) LogEntry {
	return ParseLogLineAt(source, raw, time.Now())
}

// ParseLogLineAt parses a journal line using its exact eventTime (from __REALTIME_TIMESTAMP) as fallback.
func ParseLogLineAt(source, raw string, eventTime time.Time) LogEntry {
	trimmed := redactSecrets(strings.TrimSpace(raw))
	fallbackTS := formatCDMXClock(eventTime)
	if trimmed == "" {
		return LogEntry{}
	}
	src := fallbackSource(source)

	// 1. Structured JSON (Go slog: webapp, api)
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
			ts := fallbackTS
			if t, ok := obj["time"].(string); ok {
				if c, ok2 := parseISOToCDMX(t); ok2 {
					ts = c
				} else if len(t) >= 19 {
					ts = t[11:19]
				}
				delete(obj, "time")
			} else if t, ok := obj["ts"].(string); ok {
				if c, ok2 := parseISOToCDMX(t); ok2 {
					ts = c
				} else if len(t) >= 19 {
					ts = t[11:19]
				}
				delete(obj, "ts")
			}

			lvl := "INFO"
			if l, ok := obj["level"].(string); ok && l != "" {
				lvl = normalizeLevel(l)
				delete(obj, "level")
			}

			msg := ""
			for _, k := range []string{"msg", "message", "event"} {
				if v, ok := obj[k]; ok {
					msg = fmt.Sprint(v)
					delete(obj, k)
					break
				}
			}

			if s, ok := obj["service"].(string); ok && s != "" && source == "" {
				src = fallbackSource(s)
				delete(obj, "service")
			}

			keys := make([]string, 0, len(obj))
			for k := range obj {
				keys = append(keys, k)
			}
			sort.Strings(keys)

			var pairs []string
			for _, k := range keys {
				pairs = append(pairs, fmt.Sprintf("%s=%v", k, obj[k]))
			}
			if msg == "" && len(pairs) > 0 {
				msg = pairs[0]
				pairs = pairs[1:]
			}

			return LogEntry{
				Timestamp: ts,
				Source:    src,
				Level:     lvl,
				Message:   msg,
				Meta:      strings.Join(pairs, " "),
			}
		}
	}

	// 2. Cloudflared structured text: "2026-12-02T00:17:47Z INF precheck component=..."
	if m := reCloudflared.FindStringSubmatch(trimmed); len(m) == 4 {
		ts, ok := parseISOToCDMX(m[1])
		if !ok {
			ts = fallbackTS
		}
		lvl := normalizeLevel(m[2])
		body := strings.TrimSpace(m[3])
		if strings.HasPrefix(body, "+---") || body == "|" {
			return LogEntry{}
		}
		body = strings.TrimSpace(strings.Trim(body, "|"))
		msg, meta := splitMessageAndKV(body)
		return LogEntry{
			Timestamp: ts,
			Source:    src,
			Level:     lvl,
			Message:   msg,
			Meta:      meta,
		}
	}

	// 3. SSHD concise formatting
	if m := reSSHAccepted.FindStringSubmatch(trimmed); len(m) == 4 {
		return LogEntry{
			Timestamp: fallbackTS,
			Source:    src,
			Level:     "INFO",
			Message:   "Acceso SSH aceptado",
			Meta:      fmt.Sprintf("usuario=%s puerto=%s", m[1], m[3]),
		}
	}

	// 4. Plain text fallback with word-boundary level detection (avoids matching hard_fail=false).
	lvl := "INFO"
	switch {
	case reErrWord.MatchString(trimmed):
		lvl = "ERROR"
	case reWarnWord.MatchString(trimmed):
		lvl = "WARN"
	}

	return LogEntry{
		Timestamp: fallbackTS,
		Source:    src,
		Level:     lvl,
		Message:   trimmed,
	}
}

func splitMessageAndKV(body string) (string, string) {
	tokens := splitRespectingQuotes(body)
	var msgParts, kvParts []string
	for _, tok := range tokens {
		if reKVToken.MatchString(tok) {
			kvParts = append(kvParts, tok)
		} else {
			msgParts = append(msgParts, tok)
		}
	}
	msg := strings.Join(msgParts, " ")
	meta := strings.Join(kvParts, " ")
	if msg == "" {
		msg = body
		meta = ""
	}
	return msg, meta
}

func splitRespectingQuotes(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, r := range s {
		switch r {
		case '"':
			inQuote = !inQuote
			cur.WriteRune(r)
		case ' ', '\t':
			if inQuote {
				cur.WriteRune(r)
			} else if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func normalizeLevel(l string) string {
	u := strings.ToUpper(strings.TrimSpace(l))
	switch {
	case strings.HasPrefix(u, "ERR") || strings.HasPrefix(u, "CRIT") || strings.HasPrefix(u, "FAT"):
		return "ERROR"
	case strings.HasPrefix(u, "WARN") || u == "WRN":
		return "WARN"
	case strings.HasPrefix(u, "DEB") || u == "DBG":
		return "DEBUG"
	default:
		return "INFO"
	}
}

func fallbackSource(s string) string {
	if s == "" {
		return "system"
	}
	return strings.TrimSuffix(s, ".service")
}

// StreamLogs streams live journalctl entries (or simulated entries in demo mode) into out.
// journalctl is supervised: if it exits (log rotation, journald restart) it is
// respawned after 2s without re-backfilling old lines; after 5 consecutive
// dead runs it gives up instead of fork-looping forever.
func StreamLogs(ctx context.Context, units []string, demo bool, out chan<- LogEntry) {
	if demo || runtime.GOOS != "linux" {
		streamDemoLogs(ctx, out)
		return
	}

	backfill := true
	fails := 0
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if streamJournalOnce(ctx, units, backfill, out) {
			fails = 0
		} else {
			fails++
			if fails >= 5 {
				return
			}
		}
		backfill = false
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func streamJournalOnce(ctx context.Context, units []string, backfill bool, out chan<- LogEntry) bool {
	args := []string{"-n", "0", "-f", "-o", "json"}
	if backfill {
		args[1] = "80"
	}
	for _, u := range units {
		if validUnitName.MatchString(u) {
			args = append(args, "-u", u)
		}
	}
	cmd := exec.CommandContext(ctx, "journalctl", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false
	}
	if err := cmd.Start(); err != nil {
		return false
	}

	gotLines := false
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 512*1024)
	for sc.Scan() {
		gotLines = true
		var j struct {
			Message    string `json:"MESSAGE"`
			Unit       string `json:"_SYSTEMD_UNIT"`
			SysID      string `json:"SYSLOG_IDENTIFIER"`
			RealtimeUS string `json:"__REALTIME_TIMESTAMP"`
		}
		if err := json.Unmarshal(sc.Bytes(), &j); err != nil {
			continue
		}
		src := j.SysID
		if j.Unit != "" {
			src = strings.TrimSuffix(j.Unit, ".service")
		}
		if src == "init.scope" {
			continue
		}
		evTime := time.Now()
		if us, err := strconv.ParseInt(j.RealtimeUS, 10, 64); err == nil && us > 0 {
			evTime = time.UnixMicro(us)
		}
		entry := ParseLogLineAt(src, j.Message, evTime)
		if entry.Message == "" {
			continue
		}
		select {
		case out <- entry:
		case <-ctx.Done():
			_ = cmd.Wait()
			return gotLines
		}
	}
	_ = cmd.Wait()
	return gotLines
}

func streamDemoLogs(ctx context.Context, out chan<- LogEntry) {
	seed := []LogEntry{
		{Timestamp: "18:25:01", Source: "webapp", Level: "INFO", Message: "Webhook received from acme", Meta: "latency=4ms status=200 tenant=acme"},
		{Timestamp: "18:25:02", Source: "api", Level: "INFO", Message: "HTTP request processed", Meta: "duration=3ms path=/api/public/health status=200"},
		{Timestamp: "18:25:04", Source: "webapp", Level: "WARN", Message: "Rate limit nearing threshold", Meta: "bucket=dm_queue current=82% tenant=acme"},
		{Timestamp: "18:25:05", Source: "cloudflared", Level: "INFO", Message: "Tunnel heartbeat OK", Meta: "connections=4 protocol=quic region=qro"},
		{Timestamp: "18:25:07", Source: "ssh", Level: "ERROR", Message: "Rejected unauthorized SSH attempt", Meta: "jail=sshd reason=pubkey_required"},
		{Timestamp: "18:25:08", Source: "api", Level: "INFO", Message: "Public clinic page served", Meta: "duration=2ms path=/b/acme/central status=200"},
		{Timestamp: "18:25:10", Source: "webapp", Level: "INFO", Message: "DM dispatched cleanly", Meta: "duration=142ms flow=bienvenida status=sent"},
	}
	for _, e := range seed {
		select {
		case out <- e:
		case <-ctx.Done():
			return
		}
	}
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	i := 0
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-ticker.C:
			base := seed[i%len(seed)]
			base.Timestamp = t.Format("15:04:05")
			i++
			select {
			case out <- base:
			case <-ctx.Done():
				return
			}
		}
	}
}
