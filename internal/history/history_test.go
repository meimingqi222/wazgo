package history

import (
	"path/filepath"
	"testing"
	"time"
)

func testOpen(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestPruneDropsOldRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Unix() - 100*24*3600
	db.InsertAt("old-cmd", "/tmp", "s", 0, old)
	db.InsertAt("new-cmd", "/tmp", "s", 0, time.Now().Unix())
	// Clear the marker so the next Open actually re-prunes: the very first
	// Open above already ran (and recorded) a prune cycle.
	db.conn.Exec(`DELETE FROM meta WHERE key='last_prune'`)
	db.Close()

	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if n := db2.Count(); n != 1 {
		t.Fatalf("expected 1 row after prune, got %d", n)
	}
	var cmd string
	row := db2.conn.QueryRow(`SELECT command FROM commands`)
	row.Scan(&cmd)
	if cmd != "new-cmd" {
		t.Fatalf("wrong row survived: %q", cmd)
	}
}

func TestPruneCapsRows(t *testing.T) {
	db := testOpen(t)
	now := time.Now().Unix()
	batch := make([]Entry, pruneMaxRows+50)
	for i := range batch {
		batch[i] = Entry{Command: "cmd", Cwd: "/tmp", SessionID: "s", ExitCode: 0, Timestamp: now}
	}
	if _, err := db.InsertBatch(batch); err != nil {
		t.Fatal(err)
	}
	// force prune by clearing the marker
	db.conn.Exec(`DELETE FROM meta WHERE key='last_prune'`)
	if err := db.prune(); err != nil {
		t.Fatal(err)
	}
	if n := db.Count(); n > pruneMaxRows {
		t.Fatalf("expected at most %d rows, got %d", pruneMaxRows, n)
	}
}

func TestInsertAndCount(t *testing.T) {
	db := testOpen(t)
	db.Insert("echo hi", "/tmp", "s1", 0)
	if db.Count() != 1 {
		t.Fatal("insert/count broken")
	}
}

func TestParseShellHistoryFormats(t *testing.T) {
	zshData := ": 1700000001:0;git status\n: 1700000002:0;wazgo stats\n: 1700000003:0;OPENAI_API_KEY=sk-123 curl x\n"
	entries, err := ParseShellHistory("zsh", []byte(zshData), "/repo", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Command != "git status" || entries[0].Timestamp != 1700000001 {
		t.Fatalf("unexpected zsh entries: %+v", entries)
	}

	bashData := "#1700000010\ngit pull\n#1700000020\n leading-space-secret\n"
	entries, err = ParseShellHistory("bash", []byte(bashData), "/repo", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Command != "git pull" || entries[0].Timestamp != 1700000010 {
		t.Fatalf("unexpected bash entries: %+v", entries)
	}

	fishData := "- cmd: git commit -m 'hi'\n  when: 1700000030\n- cmd: echo a\\\\b\n  when: 1700000031\n"
	entries, err = ParseShellHistory("fish", []byte(fishData), "/repo", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Timestamp != 1700000030 || entries[1].Command != `echo a\b` {
		t.Fatalf("unexpected fish entries: %+v", entries)
	}

	psData := "Get-ChildItem\r\ngit `\r\nstatus\r\n"
	entries, err = ParseShellHistory("powershell", []byte(psData), `C:\repo`, 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Command != "Get-ChildItem" || entries[1].Command != "git \nstatus" {
		t.Fatalf("unexpected powershell entries: %+v", entries)
	}
}

func TestParseShellHistoryUndatedAfterDated(t *testing.T) {
	// An undated line after a dated one must not get a timestamp earlier
	// than its dated neighbor.
	entries, err := ParseShellHistory("zsh", []byte(": 1700000100:0;git status\nplain-cmd\n"), "/repo", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %+v", entries)
	}
	if entries[1].Timestamp <= entries[0].Timestamp {
		t.Fatalf("undated entry timestamp %d must exceed dated neighbor %d", entries[1].Timestamp, entries[0].Timestamp)
	}
}

func TestRecentGlobalAndIgnoredSuggestions(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_ = db.InsertAt("docker compose up -d", "/projA", "s1", 0, 100)
	_ = db.InsertAt("docker compose logs -f", "/projB", "s2", 0, 200)
	_ = db.InsertAt("docker broken", "/projB", "s2", 1, 300) // non-zero exit ignored

	got := db.RecentGlobal("docker ", 5)
	if len(got) != 2 || got[0] != "docker compose logs -f" || got[1] != "docker compose up -d" {
		t.Fatalf("RecentGlobal = %+v", got)
	}
	if len(db.RecentGlobal("", 5)) != 0 {
		t.Fatal("expected empty prefix RecentGlobal to return nil")
	}

	if err := db.IgnoreCommand("docker compose logs -f"); err != nil {
		t.Fatal(err)
	}
	if !db.IsIgnored("docker compose logs -f") || db.IsIgnored("docker compose up -d") {
		t.Fatal("IsIgnored mismatch")
	}
	list := db.ListIgnored()
	if len(list) != 1 || list[0] != "docker compose logs -f" {
		t.Fatalf("ListIgnored = %+v", list)
	}
	if err := db.UnignoreCommand("docker compose logs -f"); err != nil {
		t.Fatal(err)
	}
	if db.IsIgnored("docker compose logs -f") {
		t.Fatal("expected command to be unignored")
	}
}
