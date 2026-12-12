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
	for i := 0; i < pruneMaxRows+50; i++ {
		db.InsertAt("cmd", "/tmp", "s", 0, now)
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
