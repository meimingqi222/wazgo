// Package history stores shell command history in a local SQLite database.
package history

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	return filepath.Join(DataDir(), "history.db")
}

// Open opens (and creates if needed) the database at path.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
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
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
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
