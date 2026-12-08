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
	description TEXT NOT NULL,
	last_updated_at TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT ''
);
`

type Topic struct {
	Name          string  `json:"name"`
	Description   string  `json:"description"`
	CreatedAt     string  `json:"created_at"`
	LastUpdatedAt *string `json:"last_updated_at"`
	Status        string  `json:"status"`
	Archived      bool    `json:"-"`
}

type Item struct {
	Source        string `json:"source"`
	URL           string `json:"url"`
	Description   string `json:"description"`
	LastUpdatedAt string `json:"last_updated_at"`
	Status        string `json:"status"`
}

type TopicDetail struct {
	Topic
	Items []Item `json:"items"`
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

func topicID(db *sql.DB, name string) (int64, error) {
	var id int64
	err := db.QueryRow(`SELECT id FROM topics WHERE name = ?`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("topic %q not found", name)
	}
	return id, err
}

const topicSelect = `
	SELECT t.name, t.description, t.created_at, t.last_updated_at, t.status, t.archived_at IS NOT NULL
	FROM topics t`

func (s *Store) AddTopic(name, description string) (Topic, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Topic{}, errors.New("topic name is empty")
	}
	t := Topic{Name: name, Description: description, CreatedAt: stamp(time.Now())}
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

// ListTopics lists the topics by name. Archived topics are only included on request.
func (s *Store) ListTopics(includeArchived bool) ([]Topic, error) {
	rows, err := s.db.Query(topicSelect+` WHERE (? OR t.archived_at IS NULL) ORDER BY t.name`, includeArchived)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	topics := []Topic{}
	for rows.Next() {
		var t Topic
		if err := rows.Scan(&t.Name, &t.Description, &t.CreatedAt, &t.LastUpdatedAt, &t.Status, &t.Archived); err != nil {
			return nil, err
		}
		topics = append(topics, t)
	}
	return topics, rows.Err()
}

func (s *Store) GetTopic(name string) (TopicDetail, error) {
	d := TopicDetail{Items: []Item{}}
	id, err := topicID(s.db, name)
	if err != nil {
		return d, err
	}
	t := &d.Topic
	if err := s.db.QueryRow(topicSelect+` WHERE t.id = ?`, id).Scan(
		&t.Name, &t.Description, &t.CreatedAt, &t.LastUpdatedAt, &t.Status, &t.Archived); err != nil {
		return d, err
	}
	rows, err := s.db.Query(`
		SELECT source, url, description, last_updated_at, status
		FROM items WHERE topic_id = ? ORDER BY last_updated_at DESC, id`, id)
	if err != nil {
		return d, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.Source, &it.URL, &it.Description, &it.LastUpdatedAt, &it.Status); err != nil {
			return d, err
		}
		d.Items = append(d.Items, it)
	}
	return d, rows.Err()
}

// Details loads the items of each topic. It keeps the order of topics.
func (s *Store) Details(topics []Topic) ([]TopicDetail, error) {
	details := make([]TopicDetail, 0, len(topics))
	for _, t := range topics {
		d, err := s.GetTopic(t.Name)
		if err != nil {
			return nil, err
		}
		details = append(details, d)
	}
	return details, nil
}

// PutItem inserts or updates an item by URL. It returns "added" or "updated".
// A URL that belongs to another topic is an error.
// On update, an empty Status keeps the old value.
func (s *Store) PutItem(topic string, it Item) (string, error) {
	tid, err := topicID(s.db, topic)
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	var owner string
	err = tx.QueryRow(`
		SELECT i.id, t.name
		FROM items i JOIN topics t ON t.id = i.topic_id
		WHERE i.url = ?`, it.URL).Scan(&id, &owner)
	var action string
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.Exec(`
			INSERT INTO items (topic_id, source, url, description, last_updated_at, status)
			VALUES (?, ?, ?, ?, ?, ?)`,
			tid, it.Source, it.URL, it.Description, it.LastUpdatedAt, it.Status)
		action = "added"
	case err != nil:
		return "", err
	case owner != topic:
		return "", fmt.Errorf("url already belongs to topic %q", owner)
	default:
		_, err = tx.Exec(`
			UPDATE items SET source = ?, description = ?, last_updated_at = ?,
			       status = COALESCE(NULLIF(?, ''), status)
			WHERE id = ?`,
			it.Source, it.Description, it.LastUpdatedAt, it.Status, id)
		action = "updated"
	}
	if err != nil {
		return "", err
	}
	return action, tx.Commit()
}

// DeleteItem removes an item for good. PutItem can add the URL again.
func (s *Store) DeleteItem(url string) error {
	res, err := s.db.Exec(`DELETE FROM items WHERE url = ?`, url)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("item %q not found", url)
	}
	return nil
}

// DeleteTopic removes a topic and all of its items.
func (s *Store) DeleteTopic(name string) error {
	tid, err := topicID(s.db, name)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM items WHERE topic_id = ?`, tid); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM topics WHERE id = ?`, tid); err != nil {
		return err
	}
	return tx.Commit()
}

// ArchiveTopic hides a topic from ListTopics, unless includeArchived is set. Archiving twice keeps the first time.
func (s *Store) ArchiveTopic(name string) error {
	tid, err := topicID(s.db, name)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE topics SET archived_at = COALESCE(archived_at, ?) WHERE id = ?`, stamp(time.Now()), tid)
	return err
}

// UnarchiveTopic shows an archived topic in ListTopics again.
// Unarchiving a topic that is not archived is not an error.
func (s *Store) UnarchiveTopic(name string) error {
	tid, err := topicID(s.db, name)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE topics SET archived_at = NULL WHERE id = ?`, tid)
	return err
}

// EditTopic changes the name or the description of a topic. A nil argument keeps the old value.
func (s *Store) EditTopic(topic string, name, description *string) error {
	tid, err := topicID(s.db, topic)
	if err != nil {
		return err
	}
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if trimmed == "" {
			return errors.New("topic name is empty")
		}
		name = &trimmed
	}
	_, err = s.db.Exec(`UPDATE topics SET name = COALESCE(?, name), description = COALESCE(?, description) WHERE id = ?`,
		name, description, tid)
	if err != nil && name != nil {
		if id, idErr := topicID(s.db, *name); idErr == nil && id != tid {
			return fmt.Errorf("topic %q already exists", *name)
		}
	}
	return err
}

// SetStatus replaces the topic's status and sets its last_updated_at.
func (s *Store) SetStatus(topic, status string) (Update, error) {
	tid, err := topicID(s.db, topic)
	if err != nil {
		return Update{}, err
	}
	u := Update{Topic: topic, Status: status, At: stamp(time.Now())}
	if _, err := s.db.Exec(`UPDATE topics SET status = ?, last_updated_at = ? WHERE id = ?`, u.Status, u.At, tid); err != nil {
		return Update{}, err
	}
	return u, nil
}
