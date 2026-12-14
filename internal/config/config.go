package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// ServiceTarget defines a systemd unit, category, and optional local HTTP health endpoint.
type ServiceTarget struct {
	Name      string `json:"name"`
	Unit      string `json:"unit"`
	Category  string `json:"category,omitempty"`
	PortLabel string `json:"port_label,omitempty"`
	HealthURL string `json:"health_url,omitempty"`
}

// Config holds runtime settings for bastX.
type Config struct {
	HostLabel  string          `json:"host_label"`
	Services   []ServiceTarget `json:"services"`
	LogUnits   []string        `json:"log_units"`
	DBGlobs    []string        `json:"db_globs"`
	BackupDirs []string        `json:"backup_dirs"`
	MaxLogs    int             `json:"max_logs"`
}

// Default returns sensible defaults for the Ubuntu VPS running WebApp + API.
func Default() Config {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "vps"
	}
	return Config{
		HostLabel: host,
		Services: []ServiceTarget{
			{Name: "webapp", Unit: "webapp.service", Category: "PRODUCCIÓN", PortLabel: ":8080", HealthURL: "http://127.0.0.1:8080/health"},
			{Name: "api", Unit: "api.service", Category: "PRODUCCIÓN", PortLabel: ":8081", HealthURL: "http://127.0.0.1:8081/api/public/health"},
			{Name: "cloudflared", Unit: "cloudflared.service", Category: "RED Y SEGURIDAD"},
			{Name: "tailscaled", Unit: "tailscaled.service", Category: "RED Y SEGURIDAD"},
			{Name: "ufw", Unit: "ufw.service", Category: "RED Y SEGURIDAD"},
			{Name: "fail2ban", Unit: "fail2ban.service", Category: "RED Y SEGURIDAD"},
			{Name: "unattended-upgrades", Unit: "unattended-upgrades.service", Category: "SISTEMA"},
		},
		LogUnits: []string{"webapp", "api", "cloudflared", "ssh"},
		DBGlobs: []string{
			"/var/lib/webapp/*.db",
			"/var/lib/api/data/control.db",
			"/var/lib/api/data/tenants/*.db",
			"/var/lib/api/control.db",
		},
		BackupDirs: []string{
			"/var/lib/webapp/backups",
			"/var/backups/webapp",
			"/var/backups/api",
		},
		MaxLogs: 400,
	}
}

// Load reads a JSON config file if path is non-empty, falling back to defaults.
func Load(path string) (Config, error) {
	cfg := Default()
	if strings.TrimSpace(path) == "" {
		return cfg, nil
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Default(), err
	}
	if cfg.MaxLogs <= 0 || cfg.MaxLogs > 5000 {
		cfg.MaxLogs = 1000
	}
	return cfg, nil
}
