package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func exec(t *testing.T, db string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, &out, &errb, db)
	return out.String(), errb.String(), code
}

func mustRun(t *testing.T, db string, args ...string) string {
	t.Helper()
	out, errs, code := exec(t, db, args...)
	if code != 0 {
		t.Fatalf("thema %v: exit %d: %s", args, code, errs)
	}
	return out
}

func mustFail(t *testing.T, db string, wantErr string, args ...string) {
	t.Helper()
	_, errs, code := exec(t, db, args...)
	if code == 0 {
		t.Fatalf("thema %v: expected failure", args)
	}
	if !strings.Contains(errs, wantErr) {
		t.Fatalf("thema %v: stderr %q does not contain %q", args, errs, wantErr)
	}
}

func newDB(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "thema.db")
}

func show(t *testing.T, db, topic string) TopicDetail {
	t.Helper()
	var d TopicDetail
	if err := json.Unmarshal([]byte(mustRun(t, db, "show", topic, "--json")), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

const (
	url1 = "https://github.com/o/r/pull/1"
	url2 = "https://example.slack.com/archives/C1/p1"
	ts1  = "2026-12-05T10:00:00Z"
	ts2  = "2026-12-05T11:30:00+09:00"
)

func TestRoundTrip(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "chatbot", "-d", "launch of the chatbot")
	mustRun(t, db, "item", "put", "chatbot", "--url", url1, "--source", "github", "--title", "Sync PR", "--activity", ts1)
	mustRun(t, db, "item", "put", "chatbot", "--url", url2, "--source", "slack", "--title", "Launch thread",
		"--activity", ts2, "--why", "mentions the sync PR", "--by", "agent")
	mustRun(t, db, "status", "chatbot", "Waiting on review")

	var topics []Topic
	if err := json.Unmarshal([]byte(mustRun(t, db, "ls", "--json")), &topics); err != nil {
		t.Fatal(err)
	}
	if len(topics) != 1 || topics[0].Name != "chatbot" || topics[0].Status != "Waiting on review" || topics[0].LastUpdatedAt == nil {
		t.Fatalf("unexpected ls: %+v", topics)
	}

	d := show(t, db, "chatbot")
	if d.Description != "launch of the chatbot" || d.Status != "Waiting on review" || len(d.Items) != 2 {
		t.Fatalf("unexpected show: %+v", d)
	}
	// Newest activity first. ts2 is 02:30Z, ts1 is 10:00Z, so ts1 is newer.
	if d.Items[0].URL != url1 || d.Items[1].URL != url2 {
		t.Fatalf("unexpected item order: %+v", d.Items)
	}
	if d.Items[0].AddedBy != "user" || d.Items[1].AddedBy != "agent" || d.Items[1].Why != "mentions the sync PR" {
		t.Fatalf("unexpected added_by or why: %+v", d.Items)
	}
	if d.Items[1].LastActivityAt != "2026-12-05T02:30:00Z" {
		t.Fatalf("activity was not normalized to UTC: %q", d.Items[1].LastActivityAt)
	}
	if len(d.DroppedURLs) != 0 {
		t.Fatalf("unexpected dropped urls: %v", d.DroppedURLs)
	}
}

func TestStatusReplacesPreviousAndUpdatesTime(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	if d := show(t, db, "t1"); d.LastUpdatedAt != nil || d.Status != "" {
		t.Fatalf("a new topic has no status: %+v", d)
	}
	mustRun(t, db, "status", "t1", "first")
	mustRun(t, db, "status", "t1", "second")
	if d := show(t, db, "t1"); d.Status != "second" || d.LastUpdatedAt == nil {
		t.Fatalf("unexpected show: %+v", d)
	}
}

func TestItemPutUpdatesExistingAndKeepsWhy(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	put := func(extra ...string) string {
		base := []string{"item", "put", "t1", "--url", url1, "--source", "github"}
		return mustRun(t, db, append(base, extra...)...)
	}
	if out := put("--title", "old", "--activity", ts1, "--why", "because"); !strings.HasPrefix(out, "added") {
		t.Fatalf("unexpected output: %q", out)
	}
	if out := put("--title", "new", "--activity", "2026-12-06T10:00:00Z"); !strings.HasPrefix(out, "updated") {
		t.Fatalf("unexpected output: %q", out)
	}
	d := show(t, db, "t1")
	if len(d.Items) != 1 || d.Items[0].Title != "new" || d.Items[0].Why != "because" || d.Items[0].LastActivityAt != "2026-12-06T10:00:00Z" {
		t.Fatalf("unexpected items: %+v", d.Items)
	}
}

func TestItemPutSkipsDroppedURL(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	put := []string{"item", "put", "t1", "--url", url1, "--source", "github", "--title", "x", "--activity", ts1}
	mustRun(t, db, put...)
	if out := mustRun(t, db, "drop", url1); out != "dropped "+url1+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	if d := show(t, db, "t1"); len(d.Items) != 0 || len(d.DroppedURLs) != 1 || d.DroppedURLs[0] != url1 {
		t.Fatalf("unexpected show after drop: %+v", d)
	}

	// The agent pushes the same URL again. The tool skips it.
	if out := mustRun(t, db, put...); !strings.HasPrefix(out, "skipped") {
		t.Fatalf("unexpected output: %q", out)
	}
	if d := show(t, db, "t1"); len(d.Items) != 0 || len(d.DroppedURLs) != 1 {
		t.Fatalf("a dropped item came back: %+v", d)
	}

	// Dropping twice is fine.
	mustRun(t, db, "drop", url1)
}

func TestDeleteItemLetsAgentAddItAgain(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	put := []string{"item", "put", "t1", "--url", url1, "--source", "github", "--title", "x", "--activity", ts1}
	mustRun(t, db, put...)
	mustRun(t, db, "drop", url1)
	if out := mustRun(t, db, "delete", "item", url1); out != `deleted item "`+url1+`"`+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	if d := show(t, db, "t1"); len(d.Items) != 0 || len(d.DroppedURLs) != 0 {
		t.Fatalf("item is still there: %+v", d)
	}
	if out := mustRun(t, db, put...); !strings.HasPrefix(out, "added") {
		t.Fatalf("a deleted item should be addable again: %q", out)
	}
}

func TestDeleteTopicRemovesItsItems(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	mustRun(t, db, "add", "b")
	put := []string{"item", "put", "a", "--url", url1, "--source", "github", "--title", "x", "--activity", ts1}
	mustRun(t, db, put...)
	mustRun(t, db, "item", "put", "a", "--url", url2, "--source", "slack", "--title", "y", "--activity", ts1)
	mustRun(t, db, "drop", url2)
	if out := mustRun(t, db, "delete", "topic", "a"); out != `deleted topic "a"`+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	mustFail(t, db, "not found", "show", "a")
	// The URLs are free again, so another topic can take them.
	mustRun(t, db, "item", "put", "b", "--url", url1, "--source", "github", "--title", "x", "--activity", ts1)
	mustRun(t, db, "item", "put", "b", "--url", url2, "--source", "slack", "--title", "y", "--activity", ts1)
	// The name is free again too. An archived topic can be deleted as well.
	mustRun(t, db, "add", "a")
	mustRun(t, db, "archive", "a")
	mustRun(t, db, "delete", "topic", "a")
}

func TestArchiveHidesTopicFromLs(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	mustRun(t, db, "add", "b")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--title", "x", "--activity", ts1)
	if out := mustRun(t, db, "archive", "a"); out != `archived topic "a"`+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	mustRun(t, db, "archive", "a") // archiving twice is fine

	var topics []Topic
	if err := json.Unmarshal([]byte(mustRun(t, db, "ls", "--json")), &topics); err != nil {
		t.Fatal(err)
	}
	if len(topics) != 1 || topics[0].Name != "b" {
		t.Fatalf("archived topic is still listed: %+v", topics)
	}
	if out := mustRun(t, db, "ls"); !strings.HasPrefix(out, "b  ") || strings.Contains(out, "[github]") {
		t.Fatalf("archived topic is still in the text output: %q", out)
	}
	if d := show(t, db, "a"); len(d.Items) != 1 {
		t.Fatalf("show still works on an archived topic: %+v", d)
	}
}

func TestItemPutRejectsURLFromOtherTopic(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	mustRun(t, db, "add", "b")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--title", "x", "--activity", ts1)
	mustFail(t, db, `belongs to topic "a"`,
		"item", "put", "b", "--url", url1, "--source", "github", "--title", "x", "--activity", ts1)
}

func TestErrors(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	good := []string{"--url", url1, "--source", "github", "--title", "x", "--activity", ts1}
	tests := []struct {
		name string
		want string
		args []string
	}{
		{"duplicate topic", "already exists", []string{"add", "t1"}},
		{"empty topic name", "empty", []string{"add", " "}},
		{"unknown topic show", "not found", []string{"show", "nope"}},
		{"unknown topic status", "not found", []string{"status", "nope", "x"}},
		{"unknown topic item", "not found", append([]string{"item", "put", "nope"}, good...)},
		{"empty status", "empty", []string{"status", "t1", " "}},
		{"bad by", "--by", append([]string{"item", "put", "t1", "--by", "bot"}, good...)},
		{"bad source", "--source", []string{"item", "put", "t1", "--url", url1, "--source", "email", "--title", "x", "--activity", ts1}},
		{"bad activity", "RFC 3339", []string{"item", "put", "t1", "--url", url1, "--source", "github", "--title", "x", "--activity", "yesterday"}},
		{"missing url", "required", []string{"item", "put", "t1", "--source", "github", "--title", "x", "--activity", ts1}},
		{"unknown item command", "usage", []string{"item", "drop", "t1"}},
		{"drop unknown url", "not found", []string{"drop", "https://example.com/nope"}},
		{"drop without url", "usage", []string{"drop"}},
		{"archive unknown topic", "not found", []string{"archive", "nope"}},
		{"archive without topic", "usage", []string{"archive"}},
		{"delete without kind", "usage", []string{"delete"}},
		{"delete unknown kind", "usage", []string{"delete", "thing", "x"}},
		{"delete topic without name", "usage", []string{"delete", "topic"}},
		{"delete unknown topic", "not found", []string{"delete", "topic", "nope"}},
		{"delete unknown item", "not found", []string{"delete", "item", "https://example.com/nope"}},
		{"unknown flag", "not defined", []string{"ls", "--nope"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { mustFail(t, db, tt.want, tt.args...) })
	}
}

func TestUsage(t *testing.T) {
	db := newDB(t)
	if _, errs, code := exec(t, db); code != 2 || !strings.Contains(errs, "usage:") {
		t.Fatalf("no args: code %d, stderr %q", code, errs)
	}
	if _, errs, code := exec(t, db, "nope"); code != 2 || !strings.Contains(errs, "unknown command") {
		t.Fatalf("unknown command: code %d, stderr %q", code, errs)
	}
}

func TestRenderTopicsLinks(t *testing.T) {
	d := TopicDetail{Topic: Topic{Name: "t1"}, Items: []Item{
		{Source: "slack", URL: url1, Title: "ok", LastActivityAt: ts1},
		{Source: "slack", URL: "https://x\x1b]0;evil\x07", Title: "bad", LastActivityAt: ts1},
	}}
	out := renderTopics([]TopicDetail{d}, true)
	if !strings.Contains(out, "\x1b]8;;"+url1+"\x1b\\ok\x1b]8;;\x1b\\") {
		t.Fatalf("missing link: %q", out)
	}
	if strings.Contains(out, "evil") {
		t.Fatalf("a URL with control characters was linked: %q", out)
	}
	if out := renderTopics([]TopicDetail{d}, false); strings.Contains(out, "\x1b") {
		t.Fatalf("links off, but output has escapes: %q", out)
	}
}

func TestTextOutput(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("JST", 9*3600)
	t.Cleanup(func() { time.Local = old })
	db := newDB(t)
	if out := mustRun(t, db, "ls"); out != "no topics\n" {
		t.Fatalf("unexpected ls: %q", out)
	}
	mustRun(t, db, "add", "t1", "-d", "first topic")
	mustRun(t, db, "item", "put", "t1", "--url", url1, "--source", "github", "--title", "Sync PR",
		"--activity", ts1, "--by", "agent", "--why", "linked")
	mustRun(t, db, "status", "t1", "ok")
	out := mustRun(t, db, "show", "t1")
	for _, want := range []string{"t1\n", "status:  ok", "[github] Sync PR (added by agent)", url1, "why: linked"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show output lacks %q:\n%s", want, out)
		}
	}
	mustRun(t, db, "add", "t2")
	mustRun(t, db, "item", "put", "t1", "--url", url2, "--source", "slack", "--title", "Launch thread", "--activity", "2026-12-06T10:00:00Z")
	out = mustRun(t, db, "ls")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 4 ||
		!strings.HasPrefix(lines[0], "t1  ") || !strings.HasSuffix(lines[0], "  first topic") || strings.Contains(lines[0], "ok") ||
		lines[1] != "  12-06 19:00  [slack] Launch thread" ||
		lines[2] != "  12-05 19:00  [github] Sync PR" ||
		!strings.HasPrefix(lines[3], "t2  ") || !strings.HasSuffix(lines[3], "  -") {
		t.Fatalf("unexpected ls: %q", out)
	}
}
