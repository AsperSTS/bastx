package collectors

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"bastx/internal/config"
)

var validSQLIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// TableMetric stores read-only storage and row statistics for one SQLite table.
type TableMetric struct {
	Name         string
	RowCount     int64
	IndexCount   int
	EstSizeBytes int64
}

// DBMetrics holds read-only telemetry for a single SQLite database file.
type DBMetrics struct {
	Label          string
	Path           string
	SizeBytes      int64
	WALBytes       int64
	JournalMode    string
	PageSize       int
	PageCount      int64
	BusyTimeoutMS  int
	IntegrityState string // "OK", "FAIL", "Not run"
	Tables         []TableMetric
	RecentAudit    []string // Last 5 audit_logs rows (read-only) if table exists
	Err            string
}

// SQLiteSnapshot aggregates all discovered SQLite databases and latest backup info.
type SQLiteSnapshot struct {
	Databases      []DBMetrics
	LastBackupTime time.Time
	LastBackupOK   bool
}

// SQLiteCollector inspects SQLite databases strictly in read-only mode.
type SQLiteCollector struct {
	cfg             config.Config
	demo            bool
	mu              sync.Mutex // guards integrityStatus: RunIntegrityCheck runs in tea.Cmd goroutines
	integrityStatus map[string]string
}

// NewSQLiteCollector creates a read-only SQLiteCollector.
func NewSQLiteCollector(cfg config.Config, demo bool) *SQLiteCollector {
	return &SQLiteCollector{
		cfg:             cfg,
		demo:            demo,
		integrityStatus: make(map[string]string),
	}
}

func (c *SQLiteCollector) integrity(path string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.integrityStatus[path]
}

func (c *SQLiteCollector) setIntegrity(path, status string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.integrityStatus[path] = status
}

// Collect discovers and inspects configured SQLite databases in read-only mode.
func (c *SQLiteCollector) Collect(autoIntegrity bool) SQLiteSnapshot {
	if c.demo || runtime.GOOS != "linux" {
		return c.collectDemo(autoIntegrity)
	}

	paths := discoverDBPaths(c.cfg.DBGlobs)
	var dbs []DBMetrics
	for _, p := range paths {
		if autoIntegrity && c.integrityStatus[p] == "" {
			c.RunIntegrityCheck(p)
		}
		m := c.inspectDB(p)
		dbs = append(dbs, m)
	}

	lastTime, ok := findLastBackup(c.cfg.BackupDirs)
	return SQLiteSnapshot{
		Databases:      dbs,
		LastBackupTime: lastTime,
		LastBackupOK:   ok,
	}
}

// RunIntegrityCheck executes PRAGMA quick_check in read-only mode on demand.
func (c *SQLiteCollector) RunIntegrityCheck(path string) string {
	if c.demo || runtime.GOOS != "linux" {
		c.setIntegrity(path, "OK")
		return "OK"
	}
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(2000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		c.setIntegrity(path, "ERR")
		return "ERR"
	}
	defer db.Close()

	// Generous budget: on a low-power core quick_check of a large tenant DB can
	// exceed 5s; a timeout reports "Error", never a false "NOK" corruption flag.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var res string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check;").Scan(&res); err != nil {
		c.setIntegrity(path, "ERR")
		return "ERR"
	}
	if strings.EqualFold(strings.TrimSpace(res), "ok") {
		c.setIntegrity(path, "OK")
		return "OK"
	}
	c.setIntegrity(path, "FAIL")
	return "FAIL"
}

func (c *SQLiteCollector) inspectDB(path string) DBMetrics {
	m := DBMetrics{
		Label:          shortDBLabel(path),
		Path:           path,
		BusyTimeoutMS:  2000,
		IntegrityState: c.integrity(path),
	}

	if fi, err := os.Stat(path); err == nil {
		m.SizeBytes = fi.Size()
	}
	if wfi, err := os.Stat(path + "-wal"); err == nil {
		m.WALBytes = wfi.Size()
	}

	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(2000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		m.Err = "error al abrir"
		return m
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_ = db.QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&m.JournalMode)
	m.JournalMode = strings.ToUpper(m.JournalMode)
	_ = db.QueryRowContext(ctx, "PRAGMA page_size;").Scan(&m.PageSize)
	_ = db.QueryRowContext(ctx, "PRAGMA page_count;").Scan(&m.PageCount)

	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name;`)
	if err != nil {
		m.Err = "sin permisos de lectura"
		return m
	}
	defer rows.Close()

	var tableNames []string
	hasAudit := false
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil && validSQLIdent.MatchString(name) {
			tableNames = append(tableNames, name)
			if name == "audit_logs" {
				hasAudit = true
			}
		}
	}

	var totalRows int64
	for _, tbl := range tableNames {
		var cnt int64
		q := fmt.Sprintf(`SELECT COUNT(*) FROM "%s";`, tbl)
		_ = db.QueryRowContext(ctx, q).Scan(&cnt)

		var idxCnt int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name=?;`, tbl).Scan(&idxCnt)

		totalRows += cnt
		m.Tables = append(m.Tables, TableMetric{
			Name:       tbl,
			RowCount:   cnt,
			IndexCount: idxCnt,
		})
	}

	if totalRows > 0 && m.SizeBytes > 0 {
		for i := range m.Tables {
			m.Tables[i].EstSizeBytes = int64(float64(m.SizeBytes) * (float64(m.Tables[i].RowCount) / float64(totalRows)))
		}
	}
	sort.Slice(m.Tables, func(i, j int) bool { return m.Tables[i].RowCount > m.Tables[j].RowCount })

	if hasAudit {
		m.RecentAudit = readRecentAuditRows(ctx, db)
	}
	return m
}

// readRecentAuditRows fetches the last 5 rows of audit_logs dynamically regardless of exact column schema.
func readRecentAuditRows(ctx context.Context, db *sql.DB) []string {
	rows, err := db.QueryContext(ctx, `SELECT * FROM "audit_logs" ORDER BY rowid DESC LIMIT 5;`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil || len(cols) == 0 {
		return nil
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			continue
		}
		var parts []string
		for i, col := range cols {
			low := strings.ToLower(col)
			if low == "id" || strings.Contains(low, "hash") || strings.Contains(low, "token") || strings.Contains(low, "secret") {
				continue
			}
			v := fmt.Sprint(vals[i])
			if v == "" || v == "<nil>" {
				continue
			}
			if len(v) > 36 {
				v = v[:35] + "…"
			}
			parts = append(parts, fmt.Sprintf("%s=%s", col, v))
			if len(parts) >= 4 {
				break
			}
		}
		if len(parts) > 0 {
			out = append(out, strings.Join(parts, "  "))
		}
	}
	return out
}

func (c *SQLiteCollector) collectDemo(autoIntegrity bool) SQLiteSnapshot {
	check := func(p string) string {
		if autoIntegrity && c.integrity(p) == "" {
			c.setIntegrity(p, "OK")
		}
		return c.integrity(p)
	}
	return SQLiteSnapshot{
		LastBackupTime: time.Now().Add(-42 * time.Minute),
		LastBackupOK:   true,
		Databases: []DBMetrics{
			{
				Label:          "webapp/webapp.db",
				Path:           "/var/lib/webapp/webapp.db",
				SizeBytes:      126976,
				WALBytes:       4152,
				JournalMode:    "WAL",
				PageSize:       4096,
				PageCount:      31,
				BusyTimeoutMS:  5000,
				IntegrityState: check("/var/lib/webapp/webapp.db"),
				Tables: []TableMetric{
					{Name: "audit_logs", RowCount: 8, IndexCount: 0, EstSizeBytes: 56400},
					{Name: "webhook_events", RowCount: 4, IndexCount: 2, EstSizeBytes: 28200},
					{Name: "jobs", RowCount: 2, IndexCount: 2, EstSizeBytes: 14100},
					{Name: "tenants", RowCount: 1, IndexCount: 1, EstSizeBytes: 7050},
					{Name: "flows", RowCount: 1, IndexCount: 1, EstSizeBytes: 7050},
				},
				RecentAudit: []string{
					"action=login_ok  actor=owner  created_at=2026-12-01T19:10:02Z",
					"action=flow_updated  actor=owner  created_at=2026-12-01T18:45:11Z",
				},
			},
			{
				Label:          "api/control.db",
				Path:           "/var/lib/api/data/control.db",
				SizeBytes:      4915200,
				WALBytes:       312000,
				JournalMode:    "WAL",
				PageSize:       4096,
				PageCount:      1200,
				BusyTimeoutMS:  5000,
				IntegrityState: check("/var/lib/api/data/control.db"),
				Tables: []TableMetric{
					{Name: "sessions", RowCount: 1840, IndexCount: 3, EstSizeBytes: 2202009},
					{Name: "users", RowCount: 312, IndexCount: 4, EstSizeBytes: 1468006},
					{Name: "public_routes", RowCount: 48, IndexCount: 2, EstSizeBytes: 734003},
				},
			},
		},
	}
}

func discoverDBPaths(globs []string) []string {
	seen := make(map[string]struct{})
	var paths []string
	for _, g := range globs {
		matches, _ := filepath.Glob(g)
		for _, m := range matches {
			if _, ok := seen[m]; !ok {
				seen[m] = struct{}{}
				paths = append(paths, m)
			}
		}
	}
	sort.Strings(paths)
	return paths
}

func shortDBLabel(p string) string {
	parts := strings.Split(filepath.ToSlash(p), "/")
	if len(parts) >= 2 {
		parent := parts[len(parts)-2]
		base := parts[len(parts)-1]
		if parent == "tenants" || parent == "api" || parent == "webapp" {
			return parent + "/" + base
		}
	}
	return filepath.Base(p)
}

func findLastBackup(dirs []string) (time.Time, bool) {
	var newest time.Time
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			if info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
	}
	if newest.IsZero() {
		return time.Time{}, false
	}
	return newest, time.Since(newest) < 48*time.Hour
}
