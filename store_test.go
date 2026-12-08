package main

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// oldSchema is the schema before the due column. A database made with it must still open.
const oldSchema = `
CREATE TABLE topics (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	archived_at TEXT,
	last_updated_at TEXT,
	status TEXT NOT NULL DEFAULT ''
);
CREATE TABLE items (
	id INTEGER PRIMARY KEY,
	topic_id INTEGER NOT NULL REFERENCES topics(id),
	source TEXT NOT NULL,
	url TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL,
	last_updated_at TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT ''
);
INSERT INTO topics (id, name, description, created_at, status) VALUES (1, 'old', 'made before due', '2026-12-01T00:00:00Z', 'waiting');
INSERT INTO items (topic_id, source, url, description, last_updated_at, status)
VALUES (1, 'github', 'https://github.com/o/r/pull/1', 'old item', '2026-12-05T10:00:00Z', 'open');
`

func TestMigrationAddsDue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(oldSchema); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	// Open twice: the second open must not try to add the columns again.
	for range 2 {
		s, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}

	d := show(t, path, "old")
	if d.Description != "made before due" || d.Status != "waiting" || d.Due != nil ||
		len(d.Items) != 1 || d.Items[0].Description != "old item" || d.Items[0].Due != nil {
		t.Fatalf("old data changed in the migration: %+v", d)
	}
	mustRun(t, path, "edit", "old", "--due", "2026-12-20")
	mustRun(t, path, "item", "put", "old", "--url", "https://github.com/o/r/pull/1", "--source", "github",
		"--description", "old item", "--updated", ts1, "--due", "2026-12-18")
	d = show(t, path, "old")
	if due(d.Due) != "2026-12-20" || due(d.Items[0].Due) != "2026-12-18" {
		t.Fatalf("due dates after the migration: %+v", d)
	}
}
