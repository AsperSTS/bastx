package collectors

import (
	"strings"
	"testing"
)

func TestParseLogLineJSON(t *testing.T) {
	raw := `{"time":"2026-12-01T18:25:01.123Z","level":"WARN","msg":"Webhook slow","tenant":"acme","latency":"42ms"}`
	e := ParseLogLine("webapp", raw)
	// 18:25:01 UTC -> 12:25:01 CDMX (UTC-6)
	if e.Timestamp != "12:25:01" {
		t.Fatalf("got timestamp %q, want 12:25:01 (CDMX)", e.Timestamp)
	}
	if e.Level != "WARN" {
		t.Fatalf("got level %q, want WARN", e.Level)
	}
	if e.Source != "webapp" {
		t.Fatalf("got source %q, want webapp", e.Source)
	}
	if e.Message != "Webhook slow" {
		t.Fatalf("got message %q, want Webhook slow", e.Message)
	}
	if !strings.Contains(e.Meta, "latency=42ms") || !strings.Contains(e.Meta, "tenant=acme") {
		t.Fatalf("unexpected meta %q", e.Meta)
	}
}

func TestParseLogLinePlainText(t *testing.T) {
	e := ParseLogLine("sshd.service", "Failed publickey for invalid user root")
	if e.Level != "ERROR" {
		t.Fatalf("expected ERROR for failed line, got %q", e.Level)
	}
	if e.Source != "sshd" {
		t.Fatalf("expected stripped service name sshd, got %q", e.Source)
	}
}

func TestParseLogLineCloudflaredNotFalseError(t *testing.T) {
	raw := `2026-12-02T00:17:47Z INF precheck complete hard_fail=false run_id=abc123`
	e := ParseLogLine("cloudflared", raw)
	if e.Level != "INFO" {
		t.Fatalf("expected INFO for cloudflared INF hard_fail=false, got %q", e.Level)
	}
	// 00:17:47 UTC -> 18:17:47 CDMX (UTC-6)
	if e.Timestamp != "18:17:47" {
		t.Fatalf("expected 18:17:47 (CDMX), got %q", e.Timestamp)
	}
	if !strings.Contains(e.Meta, "hard_fail=false") {
		t.Fatalf("expected key=value metadata extracted, got %q", e.Meta)
	}
}

func TestParseLogLineJSONSecretsRedacted(t *testing.T) {
	raw := `{"time":"2026-12-01T18:25:01Z","level":"INFO","msg":"auth ok","token":"supersecret123","password":"abc","access_token":"tok-xyz"}`
	e := ParseLogLine("webapp", raw)
	full := e.Message + " " + e.Meta
	if strings.Contains(full, "supersecret123") || strings.Contains(full, "abc") || strings.Contains(full, "tok-xyz") {
		t.Fatalf("JSON secret leaked: message=%q meta=%q", e.Message, e.Meta)
	}
	if !strings.Contains(e.Meta, "token=[REDACTED]") {
		t.Fatalf("expected token=[REDACTED] in meta, got %q", e.Meta)
	}
}

func TestParseLogLineRedactsPublicIPs(t *testing.T) {
	e := ParseLogLine("sshd", "Failed password for invalid user admin from 203.0.113.7 port 22 ssh2")
	if strings.Contains(e.Message, "203.0.113.7") {
		t.Fatalf("public IP leaked: %q", e.Message)
	}
	if !strings.Contains(e.Message, "[IP]") {
		t.Fatalf("expected [IP] placeholder, got %q", e.Message)
	}
}

func TestSecurityRedactionAndLoopbackGuard(t *testing.T) {
	e := ParseLogLine("webapp", `auth failed token=supersecret123 password=abc`)
	if strings.Contains(e.Message, "supersecret123") || strings.Contains(e.Message, "abc") {
		t.Fatalf("secret leaked in parsed log: %+v", e)
	}
	if !isLoopbackURL("http://127.0.0.1:8080/health") {
		t.Fatalf("expected 127.0.0.1 to be allowed")
	}
	if isLoopbackURL("http://169.254.169.254/latest/meta-data/") || isLoopbackURL("https://evil.example.com") {
		t.Fatalf("non-loopback URL must be blocked")
	}
}
