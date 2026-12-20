// Package history stores shell command history in a local SQLite database.
package history

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/meimingqi222/wazgo/internal/shellutil"
)

// Entry is one recorded command.
type Entry struct {
	ID        int64
	Command   string
	Cwd       string
	Timestamp int64
	SessionID string
	ExitCode  int
}

// DB wraps the SQLite connection.
type DB struct {
	conn *sql.DB
}

// DataDir returns the per-user data directory.
func DataDir() string {
	if runtime.GOOS == "windows" {
		if dir, err := os.UserConfigDir(); err == nil {
			return filepath.Join(dir, "wazgo")
		}
	}
	if runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "wazgo")
		}
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "wazgo")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", "wazgo")
	}
	return ".wazgo"
}

// DefaultPath is the default history database path.
func DefaultPath() string {
	if p := strings.TrimSpace(os.Getenv("WAZGO_DB")); p != "" {
		return p
	}
	return filepath.Join(DataDir(), "history.db")
}

// Open opens (and creates if needed) the database at path.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	// Opaque keeps Windows drive letters / backslashes intact; escape the
	// characters that would otherwise break URI parsing.
	dsnPath := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(path))
	dsn := &url.URL{
		Scheme:   "file",
		Opaque:   dsnPath,
		RawQuery: "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)",
	}
	conn, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db := &DB{conn: conn}
	if err := db.init(); err != nil {
		conn.Close()
		return nil, err
	}
	return db, nil
}

func (db *DB) init() error {
	_, err := db.conn.Exec(`
CREATE TABLE IF NOT EXISTS commands (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  command TEXT NOT NULL,
  cwd TEXT NOT NULL,
  timestamp INTEGER NOT NULL,
  session_id TEXT NOT NULL,
  exit_code INTEGER DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_commands_cwd ON commands(cwd);
CREATE INDEX IF NOT EXISTS idx_commands_session ON commands(session_id, timestamp, id);
CREATE INDEX IF NOT EXISTS idx_commands_ts ON commands(timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_commands_seq_cwd ON commands(exit_code, cwd, session_id, timestamp, id);
CREATE INDEX IF NOT EXISTS idx_commands_seq_global ON commands(exit_code, session_id, timestamp, id);
CREATE INDEX IF NOT EXISTS idx_commands_prefix_global ON commands(exit_code, command, timestamp DESC);
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS ignored_suggestions (
  command TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL
);
`)
	if err != nil {
		return err
	}
	return db.prune()
}

const (
	pruneMaxAge   = 90 * 24 * 3600 // seconds
	pruneMaxRows  = 100000
	pruneInterval = 24 * 3600
)

// prune caps database growth: rows older than 90 days or beyond 100k total
// are dropped. Runs at most once a day (tracked in the meta table) so the
// per-command record path stays at its ~1ms budget.
func (db *DB) prune() error {
	var lastStr string
	err := db.conn.QueryRow(`SELECT value FROM meta WHERE key='last_prune'`).Scan(&lastStr)
	now := time.Now().Unix()
	if err == nil {
		var last int64
		if _, scanErr := fmt.Sscanf(lastStr, "%d", &last); scanErr == nil && now-last < pruneInterval {
			return nil
		}
	}
	cutoff := now - pruneMaxAge
	if _, err := db.conn.Exec(`DELETE FROM commands WHERE timestamp < ?`, cutoff); err != nil {
		return err
	}
	if _, err := db.conn.Exec(`DELETE FROM commands WHERE id NOT IN (SELECT id FROM commands ORDER BY id DESC LIMIT ?)`, pruneMaxRows); err != nil {
		return err
	}
	_, err = db.conn.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES ('last_prune', ?)`, fmt.Sprint(now))
	return err
}

// Close closes the database.
func (db *DB) Close() error { return db.conn.Close() }

// Insert records a command execution.
func (db *DB) Insert(command, cwd, sessionID string, exitCode int) error {
	return db.InsertAt(command, cwd, sessionID, exitCode, time.Now().Unix())
}

// InsertAt records a command with an explicit timestamp (used by import).
func (db *DB) InsertAt(command, cwd, sessionID string, exitCode int, ts int64) error {
	_, err := db.conn.Exec(
		`INSERT INTO commands (command, cwd, timestamp, session_id, exit_code) VALUES (?,?,?,?,?)`,
		command, cwd, ts, sessionID, exitCode)
	return err
}

// InsertBatch inserts many entries inside a single SQLite transaction.
func (db *DB) InsertBatch(entries []Entry) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`INSERT INTO commands (command, cwd, timestamp, session_id, exit_code) VALUES (?,?,?,?,?)`)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	defer stmt.Close()
	count := 0
	for _, e := range entries {
		if _, err := stmt.Exec(e.Command, e.Cwd, e.Timestamp, e.SessionID, e.ExitCode); err != nil {
			_ = tx.Rollback()
			return count, err
		}
		count++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}

// LastCommand returns the most recent command in a session, including failures.
func (db *DB) LastCommand(sessionID string) (string, int, bool) {
	var cmd string
	var code int
	err := db.conn.QueryRow(
		`SELECT command, exit_code FROM commands WHERE session_id=? ORDER BY timestamp DESC, id DESC LIMIT 1`,
		sessionID).Scan(&cmd, &code)
	if err != nil {
		return "", 0, false
	}
	return cmd, code, true
}

// RecentByCwd returns deduplicated successful commands in a directory,
// most recent first, optionally filtered by prefix.
func (db *DB) RecentByCwd(cwd, prefix string, limit int) []string {
	var rows *sql.Rows
	var err error
	if prefix != "" {
		rows, err = db.conn.Query(
			`SELECT command FROM commands WHERE cwd=? AND command LIKE ? ESCAPE '\' AND exit_code=0
			 GROUP BY command ORDER BY MAX(timestamp) DESC, MAX(id) DESC LIMIT ?`,
			cwd, shellutil.LikeEscape(prefix)+"%", limit)
	} else {
		rows, err = db.conn.Query(
			`SELECT command FROM commands WHERE cwd=? AND exit_code=0
			 GROUP BY command ORDER BY MAX(timestamp) DESC, MAX(id) DESC LIMIT ?`,
			cwd, limit)
	}
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if rows.Scan(&c) == nil {
			out = append(out, c)
		}
	}
	return out
}

// RecentGlobal returns deduplicated successful commands across all directories
// matching prefix, most recent first. Empty prefix returns nil to avoid noisy
// cross-directory suggestions on an empty prompt.
func (db *DB) RecentGlobal(prefix string, limit int) []string {
	if prefix == "" || limit <= 0 {
		return nil
	}
	rows, err := db.conn.Query(
		`SELECT command FROM commands WHERE exit_code=0 AND command LIKE ? ESCAPE '\'
		 GROUP BY command ORDER BY MAX(timestamp) DESC, MAX(id) DESC LIMIT ?`,
		shellutil.LikeEscape(prefix)+"%", limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if rows.Scan(&c) == nil {
			out = append(out, c)
		}
	}
	return out
}

// IgnoreCommand adds command to the persisted ignored suggestions list.
func (db *DB) IgnoreCommand(command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil
	}
	_, err := db.conn.Exec(
		`INSERT OR REPLACE INTO ignored_suggestions (command, created_at) VALUES (?, ?)`,
		command, time.Now().Unix())
	return err
}

// UnignoreCommand removes command from the ignored suggestions list.
func (db *DB) UnignoreCommand(command string) error {
	_, err := db.conn.Exec(`DELETE FROM ignored_suggestions WHERE command = ?`, strings.TrimSpace(command))
	return err
}

// IsIgnored reports whether command is in the persisted ignored suggestions list.
func (db *DB) IsIgnored(command string) bool {
	var one int
	err := db.conn.QueryRow(`SELECT 1 FROM ignored_suggestions WHERE command = ?`, command).Scan(&one)
	return err == nil
}

// ListIgnored returns all ignored commands ordered by most recently ignored.
func (db *DB) ListIgnored() []string {
	rows, err := db.conn.Query(`SELECT command FROM ignored_suggestions ORDER BY created_at DESC, command ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if rows.Scan(&c) == nil {
			out = append(out, c)
		}
	}
	return out
}

// SessionCommands returns the session's commands in chronological order.
func (db *DB) SessionCommands(sessionID string, limit int) []string {
	rows, err := db.conn.Query(
		`SELECT command FROM commands WHERE session_id=? ORDER BY timestamp DESC, id DESC LIMIT ?`,
		sessionID, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if rows.Scan(&c) == nil {
			out = append(out, c)
		}
	}
	// reverse to chronological
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// SequenceCandidate is a next-command candidate with occurrence stats.
type SequenceCandidate struct {
	Command string
	Count   int
	Total   int
}

// NextBySequence ranks commands that historically followed prevCommand.
// Matching uses the exact command or the stemmed sequence key. When cwd is
// non-empty both sides of the pair must be from that directory.
func (db *DB) NextBySequence(prevCommand, prevKey, cwd string, limit int) []SequenceCandidate {
	keyLike := shellutil.LikeEscape(prevKey) + " %"
	var query string
	var args []any
	if cwd != "" {
		query = `
WITH pairs AS (
  SELECT command AS prev_cmd,
         LEAD(command) OVER (PARTITION BY session_id ORDER BY timestamp ASC, id ASC) AS next_cmd
  FROM commands WHERE exit_code = 0 AND cwd = ?
),
ranked AS (
  SELECT next_cmd, COUNT(*) AS cnt FROM pairs
  WHERE next_cmd IS NOT NULL AND (prev_cmd = ? OR prev_cmd = ? OR prev_cmd LIKE ? ESCAPE '\')
  GROUP BY next_cmd
)
SELECT next_cmd, cnt, SUM(cnt) OVER () FROM ranked ORDER BY cnt DESC, next_cmd ASC LIMIT ?`
		args = []any{cwd, prevCommand, prevKey, keyLike, limit}
	} else {
		query = `
WITH pairs AS (
  SELECT command AS prev_cmd,
         LEAD(command) OVER (PARTITION BY session_id ORDER BY timestamp ASC, id ASC) AS next_cmd
  FROM commands WHERE exit_code = 0
),
ranked AS (
  SELECT next_cmd, COUNT(*) AS cnt FROM pairs
  WHERE next_cmd IS NOT NULL AND (prev_cmd = ? OR prev_cmd = ? OR prev_cmd LIKE ? ESCAPE '\')
  GROUP BY next_cmd
)
SELECT next_cmd, cnt, SUM(cnt) OVER () FROM ranked ORDER BY cnt DESC, next_cmd ASC LIMIT ?`
		args = []any{prevCommand, prevKey, keyLike, limit}
	}
	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []SequenceCandidate
	for rows.Next() {
		var c SequenceCandidate
		if rows.Scan(&c.Command, &c.Count, &c.Total) == nil {
			out = append(out, c)
		}
	}
	return out
}

// Count returns the total number of recorded commands.
func (db *DB) Count() int {
	var n int
	if err := db.conn.QueryRow(`SELECT COUNT(*) FROM commands`).Scan(&n); err != nil {
		return 0
	}
	return n
}

// DefaultShellHistoryPath returns the default history file location for shell.
func DefaultShellHistoryPath(shell string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch strings.ToLower(shell) {
	case "zsh":
		if p := os.Getenv("HISTFILE"); p != "" {
			return p, nil
		}
		return filepath.Join(home, ".zsh_history"), nil
	case "bash":
		if p := os.Getenv("HISTFILE"); p != "" {
			return p, nil
		}
		return filepath.Join(home, ".bash_history"), nil
	case "fish":
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, "fish", "fish_history"), nil
		}
		return filepath.Join(home, ".local", "share", "fish", "fish_history"), nil
	case "powershell", "pwsh", "ps1":
		if runtime.GOOS == "windows" {
			if appData := os.Getenv("APPDATA"); appData != "" {
				return filepath.Join(appData, "Microsoft", "Windows", "PowerShell", "PSReadLine", "ConsoleHost_history.txt"), nil
			}
			return filepath.Join(home, "AppData", "Roaming", "Microsoft", "Windows", "PowerShell", "PSReadLine", "ConsoleHost_history.txt"), nil
		}
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, "powershell", "PSReadLine", "ConsoleHost_history.txt"), nil
		}
		return filepath.Join(home, ".local", "share", "powershell", "PSReadLine", "ConsoleHost_history.txt"), nil
	default:
		return "", fmt.Errorf("unsupported shell: %s", shell)
	}
}

// ParseShellHistory parses shell history file contents into Entry slices.
// Supported shells: zsh, bash, fish, powershell (pwsh/ps1).
func ParseShellHistory(shell string, data []byte, defaultCwd string, baseTS int64) ([]Entry, error) {
	recordSecrets := os.Getenv("WAZGO_RECORD_SECRETS") == "1"
	keep := func(raw string) (string, bool) {
		if !recordSecrets && shellutil.IsSensitiveCommand(raw) {
			return "", false
		}
		cmd := strings.TrimSpace(raw)
		if cmd == "" || strings.HasPrefix(cmd, "wazgo") {
			return "", false
		}
		return cmd, true
	}

	var entries []Entry
	ts := baseTS
	appendEntry := func(raw string, explicitTS int64) {
		cmd, ok := keep(raw)
		if !ok {
			return
		}
		useTS := explicitTS
		if useTS <= 0 {
			useTS = ts
			ts++
		} else if useTS >= ts {
			// Keep the synthetic counter ahead of any explicit timestamp
			// so undated lines never sort before dated neighbors.
			ts = useTS + 1
		}
		entries = append(entries, Entry{
			Command:   cmd,
			Cwd:       defaultCwd,
			SessionID: "imported",
			ExitCode:  0,
			Timestamp: useTS,
		})
	}

	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")

	switch strings.ToLower(shell) {
	case "zsh":
		for _, line := range lines {
			var explicitTS int64
			raw := line
			// zsh extended format: ": 1699999999:0;command"
			if strings.HasPrefix(raw, ": ") {
				if semi := strings.IndexByte(raw, ';'); semi >= 0 {
					meta := raw[2:semi]
					if colon := strings.IndexByte(meta, ':'); colon > 0 {
						if parsed, err := strconv.ParseInt(strings.TrimSpace(meta[:colon]), 10, 64); err == nil {
							explicitTS = parsed
						}
					}
					raw = raw[semi+1:]
				}
			}
			appendEntry(raw, explicitTS)
		}
	case "bash":
		var pendingTS int64
		for _, line := range lines {
			// bash HISTTIMEFORMAT stores `#1699999999` on the line preceding the command.
			if strings.HasPrefix(line, "#") {
				if parsed, err := strconv.ParseInt(strings.TrimSpace(line[1:]), 10, 64); err == nil && parsed > 1_000_000_000 {
					pendingTS = parsed
					continue
				}
			}
			appendEntry(line, pendingTS)
			pendingTS = 0
		}
	case "fish":
		// fish_history format:
		//   - cmd: git status
		//     when: 1700000000
		var curCmd string
		var curTS int64
		flush := func() {
			if curCmd != "" {
				appendEntry(curCmd, curTS)
				curCmd = ""
				curTS = 0
			}
		}
		for _, line := range lines {
			if rest, ok := strings.CutPrefix(line, "- cmd: "); ok {
				flush()
				curCmd = unescapeFishHistory(rest)
				continue
			}
			trimmed := strings.TrimSpace(line)
			if rest, ok := strings.CutPrefix(trimmed, "when:"); ok && curCmd != "" {
				if parsed, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64); err == nil {
					curTS = parsed
				}
			}
		}
		flush()
	case "powershell", "pwsh", "ps1":
		var pending strings.Builder
		for _, line := range lines {
			// PSReadLine encodes multi-line commands with a trailing backtick.
			if strings.HasSuffix(line, "`") {
				pending.WriteString(strings.TrimSuffix(line, "`"))
				pending.WriteByte('\n')
				continue
			}
			if pending.Len() > 0 {
				pending.WriteString(line)
				appendEntry(pending.String(), 0)
				pending.Reset()
				continue
			}
			appendEntry(line, 0)
		}
		if pending.Len() > 0 {
			appendEntry(pending.String(), 0)
		}
	default:
		return nil, fmt.Errorf("unsupported shell: %s", shell)
	}
	return entries, nil
}

func unescapeFishHistory(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 'n':
				b.WriteByte('\n')
				i++
				continue
			case '\\':
				b.WriteByte('\\')
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
