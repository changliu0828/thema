package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var now = func() time.Time { return time.Now().UTC() }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

const schema = `
CREATE TABLE IF NOT EXISTS topics (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	archived_at TEXT,
	last_updated_at TEXT,
	status TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS items (
	id INTEGER PRIMARY KEY,
	topic_id INTEGER NOT NULL REFERENCES topics(id),
	source TEXT NOT NULL,
	url TEXT NOT NULL UNIQUE,
	title TEXT NOT NULL,
	last_activity_at TEXT NOT NULL,
	added_by TEXT NOT NULL,
	why TEXT NOT NULL DEFAULT '',
	dropped INTEGER NOT NULL DEFAULT 0
);
`

type Topic struct {
	Name          string  `json:"name"`
	Description   string  `json:"description"`
	CreatedAt     string  `json:"created_at"`
	LastUpdatedAt *string `json:"last_updated_at"`
	Status        string  `json:"status"`
}

type Item struct {
	Source         string `json:"source"`
	URL            string `json:"url"`
	Title          string `json:"title"`
	LastActivityAt string `json:"last_activity_at"`
	AddedBy        string `json:"added_by"`
	Why            string `json:"why"`
}

type TopicDetail struct {
	Topic
	Items       []Item   `json:"items"`
	DroppedURLs []string `json:"dropped_urls"`
}

type Update struct {
	Topic  string `json:"topic"`
	Status string `json:"status"`
	At     string `json:"at"`
}

type Store struct{ db *sql.DB }

func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

type querier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func topicID(q querier, name string) (int64, error) {
	var id int64
	err := q.QueryRow(`SELECT id FROM topics WHERE name = ?`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("topic %q not found", name)
	}
	return id, err
}

const topicSelect = `
	SELECT t.name, t.description, t.created_at, t.last_updated_at, t.status
	FROM topics t`

func (s *Store) AddTopic(name, description string) (Topic, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Topic{}, errors.New("topic name is empty")
	}
	t := Topic{Name: name, Description: description, CreatedAt: stamp(now())}
	_, err := s.db.Exec(`INSERT INTO topics (name, description, created_at) VALUES (?, ?, ?)`,
		t.Name, t.Description, t.CreatedAt)
	if err != nil {
		if _, idErr := topicID(s.db, name); idErr == nil {
			return Topic{}, fmt.Errorf("topic %q already exists", name)
		}
		return Topic{}, err
	}
	return t, nil
}

func (s *Store) ListTopics() ([]Topic, error) {
	rows, err := s.db.Query(topicSelect + ` WHERE t.archived_at IS NULL ORDER BY t.name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	topics := []Topic{}
	for rows.Next() {
		var t Topic
		if err := rows.Scan(&t.Name, &t.Description, &t.CreatedAt, &t.LastUpdatedAt, &t.Status); err != nil {
			return nil, err
		}
		topics = append(topics, t)
	}
	return topics, rows.Err()
}

func (s *Store) GetTopic(name string) (TopicDetail, error) {
	d := TopicDetail{Items: []Item{}, DroppedURLs: []string{}}
	id, err := topicID(s.db, name)
	if err != nil {
		return d, err
	}
	t := &d.Topic
	if err := s.db.QueryRow(topicSelect+` WHERE t.id = ?`, id).Scan(
		&t.Name, &t.Description, &t.CreatedAt, &t.LastUpdatedAt, &t.Status); err != nil {
		return d, err
	}
	rows, err := s.db.Query(`
		SELECT source, url, title, last_activity_at, added_by, why, dropped
		FROM items WHERE topic_id = ? ORDER BY last_activity_at DESC, id`, id)
	if err != nil {
		return d, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var it Item
		var dropped bool
		if err := rows.Scan(&it.Source, &it.URL, &it.Title, &it.LastActivityAt, &it.AddedBy, &it.Why, &dropped); err != nil {
			return d, err
		}
		if dropped {
			d.DroppedURLs = append(d.DroppedURLs, it.URL)
		} else {
			d.Items = append(d.Items, it)
		}
	}
	return d, rows.Err()
}

// PutItem inserts or updates an item by URL. It returns "added", "updated" or "skipped".
// A dropped URL is skipped. A URL that belongs to another topic is an error.
func (s *Store) PutItem(topic string, it Item) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	tid, err := topicID(tx, topic)
	if err != nil {
		return "", err
	}
	var id, owner int64
	var dropped bool
	err = tx.QueryRow(`SELECT id, topic_id, dropped FROM items WHERE url = ?`, it.URL).Scan(&id, &owner, &dropped)
	var action string
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.Exec(`
			INSERT INTO items (topic_id, source, url, title, last_activity_at, added_by, why)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			tid, it.Source, it.URL, it.Title, it.LastActivityAt, it.AddedBy, it.Why)
		action = "added"
	case err != nil:
		return "", err
	case owner != tid:
		var other string
		if err := tx.QueryRow(`SELECT name FROM topics WHERE id = ?`, owner).Scan(&other); err != nil {
			return "", err
		}
		return "", fmt.Errorf("url already belongs to topic %q", other)
	case dropped:
		return "skipped", nil
	default:
		_, err = tx.Exec(`
			UPDATE items SET source = ?, title = ?, last_activity_at = ?,
			       why = CASE WHEN ? = '' THEN why ELSE ? END
			WHERE id = ?`,
			it.Source, it.Title, it.LastActivityAt, it.Why, it.Why, id)
		action = "updated"
	}
	if err != nil {
		return "", err
	}
	return action, tx.Commit()
}

// SetStatus replaces the topic's one-line status and sets its last_updated_at.
func (s *Store) SetStatus(topic, status string) (Update, error) {
	status = strings.TrimSpace(status)
	if status == "" {
		return Update{}, errors.New("status is empty")
	}
	tid, err := topicID(s.db, topic)
	if err != nil {
		return Update{}, err
	}
	u := Update{Topic: topic, Status: status, At: stamp(now())}
	if _, err := s.db.Exec(`UPDATE topics SET status = ?, last_updated_at = ? WHERE id = ?`, u.Status, u.At, tid); err != nil {
		return Update{}, err
	}
	return u, nil
}
