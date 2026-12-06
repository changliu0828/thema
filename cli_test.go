package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runCLI(t *testing.T, db string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, &out, &errb, db)
	return out.String(), errb.String(), code
}

func mustRun(t *testing.T, db string, args ...string) string {
	t.Helper()
	out, errs, code := runCLI(t, db, args...)
	if code != 0 {
		t.Fatalf("thema %v: exit %d: %s", args, code, errs)
	}
	return out
}

func mustFail(t *testing.T, db string, wantErr string, args ...string) {
	t.Helper()
	_, errs, code := runCLI(t, db, args...)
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
	mustRun(t, db, "item", "put", "chatbot", "--url", url1, "--source", "github", "--description", "Sync PR", "--updated", ts1,
		"--status", "approved")
	mustRun(t, db, "item", "put", "chatbot", "--url", url2, "--source", "slack", "--description", "Launch thread",
		"--updated", ts2)
	mustRun(t, db, "status", "chatbot", "waiting")

	var topics []Topic
	if err := json.Unmarshal([]byte(mustRun(t, db, "ls", "--json")), &topics); err != nil {
		t.Fatal(err)
	}
	if len(topics) != 1 || topics[0].Name != "chatbot" || topics[0].Status != "waiting" || topics[0].LastUpdatedAt == nil {
		t.Fatalf("unexpected ls: %+v", topics)
	}

	d := show(t, db, "chatbot")
	if d.Description != "launch of the chatbot" || d.Status != "waiting" || len(d.Items) != 2 {
		t.Fatalf("unexpected show: %+v", d)
	}
	// Newest update first. ts2 is 02:30Z, ts1 is 10:00Z, so ts1 is newer.
	if d.Items[0].URL != url1 || d.Items[1].URL != url2 {
		t.Fatalf("unexpected item order: %+v", d.Items)
	}
	if d.Items[0].Description != "Sync PR" || d.Items[1].Description != "Launch thread" {
		t.Fatalf("unexpected description: %+v", d.Items)
	}
	if d.Items[0].Status != "approved" || d.Items[1].Status != "" {
		t.Fatalf("unexpected item status: %+v", d.Items)
	}
	if d.Items[1].LastUpdatedAt != "2026-12-05T02:30:00Z" {
		t.Fatalf("update time was not normalized to UTC: %q", d.Items[1].LastUpdatedAt)
	}
}

func TestStatusReplacesPreviousAndUpdatesTime(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	if d := show(t, db, "t1"); d.LastUpdatedAt != nil || d.Status != "" {
		t.Fatalf("a new topic has no status: %+v", d)
	}
	mustRun(t, db, "status", "t1", "todo")
	mustRun(t, db, "status", "t1", "in-progress")
	if d := show(t, db, "t1"); d.Status != "in-progress" || d.LastUpdatedAt == nil {
		t.Fatalf("unexpected show: %+v", d)
	}
}

func TestItemPutUpdatesExistingAndKeepsStatus(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	put := func(extra ...string) string {
		base := []string{"item", "put", "t1", "--url", url1, "--source", "github"}
		return mustRun(t, db, append(base, extra...)...)
	}
	if out := put("--description", "old", "--updated", ts1, "--status", "draft"); !strings.HasPrefix(out, "added") {
		t.Fatalf("unexpected output: %q", out)
	}
	if out := put("--description", "new", "--updated", "2026-12-06T10:00:00Z"); !strings.HasPrefix(out, "updated") {
		t.Fatalf("unexpected output: %q", out)
	}
	d := show(t, db, "t1")
	if len(d.Items) != 1 || d.Items[0].Description != "new" || d.Items[0].Status != "draft" ||
		d.Items[0].LastUpdatedAt != "2026-12-06T10:00:00Z" {
		t.Fatalf("an empty status should keep the old value: %+v", d.Items)
	}
	put("--description", "new", "--updated", "2026-12-06T10:00:00Z", "--status", "merged")
	if d := show(t, db, "t1"); d.Items[0].Status != "merged" {
		t.Fatalf("status was not updated: %+v", d.Items)
	}
}

func TestDeleteItemLetsAgentAddItAgain(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	put := []string{"item", "put", "t1", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1}
	mustRun(t, db, put...)
	if out := mustRun(t, db, "delete", "item", url1); out != `deleted item "`+url1+`"`+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	if d := show(t, db, "t1"); len(d.Items) != 0 {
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
	put := []string{"item", "put", "a", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1}
	mustRun(t, db, put...)
	mustRun(t, db, "item", "put", "a", "--url", url2, "--source", "slack", "--description", "y", "--updated", ts1)
	if out := mustRun(t, db, "delete", "topic", "a"); out != `deleted topic "a"`+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	mustFail(t, db, "not found", "show", "a")
	// The URLs are free again, so another topic can take them.
	mustRun(t, db, "item", "put", "b", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1)
	mustRun(t, db, "item", "put", "b", "--url", url2, "--source", "slack", "--description", "y", "--updated", ts1)
	// The name is free again too. An archived topic can be deleted as well.
	mustRun(t, db, "add", "a")
	mustRun(t, db, "archive", "a")
	mustRun(t, db, "delete", "topic", "a")
}

func TestArchiveHidesTopicFromLs(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	mustRun(t, db, "add", "b")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1)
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

func TestUnarchiveShowsTopicInLsAgain(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	mustRun(t, db, "archive", "a")
	if out := mustRun(t, db, "ls"); out != "no topics\n" {
		t.Fatalf("archived topic is still listed: %q", out)
	}
	if out := mustRun(t, db, "unarchive", "a"); out != `unarchived topic "a"`+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	mustRun(t, db, "unarchive", "a") // unarchiving twice is fine
	if out := mustRun(t, db, "ls"); !strings.HasPrefix(out, "a  ") {
		t.Fatalf("topic is not listed after unarchive: %q", out)
	}
}

func TestEditTopic(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a", "-d", "old")
	mustRun(t, db, "add", "b")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1)

	if out := mustRun(t, db, "edit", "a", "-d", "new"); out != `edited topic "a"`+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	if d := show(t, db, "a"); d.Description != "new" || d.Name != "a" {
		t.Fatalf("description was not changed alone: %+v", d)
	}

	// A rename keeps the description and the items.
	if out := mustRun(t, db, "edit", "a", "-n", " c "); out != `edited topic "c"`+"\n" {
		t.Fatalf("unexpected output: %q", out)
	}
	mustFail(t, db, "not found", "show", "a")
	if d := show(t, db, "c"); d.Description != "new" || len(d.Items) != 1 {
		t.Fatalf("rename lost data: %+v", d)
	}

	// Both at once, flags after the topic, and an empty description clears it.
	mustRun(t, db, "edit", "c", "-n", "a", "-d", "")
	if d := show(t, db, "a"); d.Description != "" || len(d.Items) != 1 {
		t.Fatalf("unexpected show: %+v", d)
	}
	mustRun(t, db, "edit", "a", "-n", "a") // the same name is fine
}

func TestItemPutRejectsURLFromOtherTopic(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	mustRun(t, db, "add", "b")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1)
	mustFail(t, db, `belongs to topic "a"`,
		"item", "put", "b", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1)
}

func TestErrors(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	mustRun(t, db, "add", "t2")
	good := []string{"--url", url1, "--source", "github", "--description", "x", "--updated", ts1}
	tests := []struct {
		name string
		want string
		args []string
	}{
		{"duplicate topic", "already exists", []string{"add", "t1"}},
		{"empty topic name", "empty", []string{"add", " "}},
		{"unknown topic show", "not found", []string{"show", "nope"}},
		{"unknown topic status", "not found", []string{"status", "nope", "todo"}},
		{"unknown topic item", "not found", append([]string{"item", "put", "nope"}, good...)},
		{"free text topic status", "must be one of", []string{"status", "t1", "waiting on review"}},
		{"item status of another source", "--status for github", append([]string{"item", "put", "t1", "--status", "resolved"}, good...)},
		{"bad source", "--source", []string{"item", "put", "t1", "--url", url1, "--source", "email", "--description", "x", "--updated", ts1}},
		{"bad updated", "RFC 3339", []string{"item", "put", "t1", "--url", url1, "--source", "github", "--description", "x", "--updated", "yesterday"}},
		{"missing url", "required", []string{"item", "put", "t1", "--source", "github", "--description", "x", "--updated", ts1}},
		{"unknown item command", "usage", []string{"item", "nope", "t1"}},
		{"archive unknown topic", "not found", []string{"archive", "nope"}},
		{"archive without topic", "usage", []string{"archive"}},
		{"unarchive unknown topic", "not found", []string{"unarchive", "nope"}},
		{"unarchive without topic", "usage", []string{"unarchive"}},
		{"edit without flags", "usage", []string{"edit", "t1"}},
		{"edit without topic", "usage", []string{"edit", "-d", "x"}},
		{"edit unknown topic", "not found", []string{"edit", "nope", "-d", "x"}},
		{"edit to an empty name", "empty", []string{"edit", "t1", "-n", " "}},
		{"edit to a taken name", "already exists", []string{"edit", "t1", "-n", "t2"}},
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
	if _, errs, code := runCLI(t, db); code != 2 || !strings.Contains(errs, "usage:") {
		t.Fatalf("no args: code %d, stderr %q", code, errs)
	}
	if _, errs, code := runCLI(t, db, "nope"); code != 2 || !strings.Contains(errs, "unknown command") || !strings.Contains(errs, "thema help") {
		t.Fatalf("unknown command: code %d, stderr %q", code, errs)
	}
}

func TestHelp(t *testing.T) {
	db := newDB(t)
	for _, arg := range []string{"help", "-h", "--help"} {
		out, errs, code := runCLI(t, db, arg)
		if code != 0 || errs != "" || out != usage {
			t.Fatalf("thema %s: code %d, stderr %q", arg, code, errs)
		}
	}
	for _, want := range []string{"commands:", "item put flags:", "statuses:", "github  draft, open, approved, merged, closed"} {
		if !strings.Contains(usage, want) {
			t.Fatalf("help lacks %q:\n%s", want, usage)
		}
	}
	// Every command in the list is a command that run knows.
	for _, c := range commands {
		if _, errs, _ := runCLI(t, db, strings.Fields(c.usage)[0]); strings.Contains(errs, "unknown command") {
			t.Errorf("%q is in the help but run does not know it", c.usage)
		}
	}
}

func TestStatusTablesFitTheColumns(t *testing.T) {
	for _, s := range topicStatuses {
		if len(s) > statusWidth {
			t.Errorf("topic status %q is wider than %d", s, statusWidth)
		}
	}
	for _, src := range sources {
		if len(itemStatuses[src]) == 0 {
			t.Errorf("source %q has no item statuses", src)
		}
		if len("["+src+"]") > sourceWidth {
			t.Errorf("source %q is wider than %d", src, sourceWidth)
		}
		for _, s := range itemStatuses[src] {
			if len(s) > statusWidth {
				t.Errorf("item status %q is wider than %d", s, statusWidth)
			}
		}
	}
	if len(itemStatuses) != len(sources) {
		t.Errorf("itemStatuses has %d sources, sources has %d", len(itemStatuses), len(sources))
	}
}

func TestRenderTopicsLinks(t *testing.T) {
	ok := Item{Source: "slack", URL: url1, Description: "ok", LastUpdatedAt: ts1}
	d := TopicDetail{Topic: Topic{Name: "t1"}, Items: []Item{
		ok,
		{Source: "slack", URL: "https://x\x1b]0;evil\x07", Description: "bad", LastUpdatedAt: ts1},
	}}
	out := renderTopics([]TopicDetail{d}, true)
	if !strings.Contains(out, "\x1b]8;;"+url1+"\x1b\\"+itemSummary(ok)+"\x1b]8;;\x1b\\") {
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
	mustRun(t, db, "item", "put", "t1", "--url", url1, "--source", "github", "--description", "Sync PR",
		"--updated", ts1, "--status", "approved")
	mustRun(t, db, "status", "t1", "waiting")
	out := mustRun(t, db, "show", "t1")
	for _, want := range []string{"t1\n", "status:  waiting", "[github] Sync PR\n", url1, "status: approved"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show output lacks %q:\n%s", want, out)
		}
	}
	mustRun(t, db, "add", "t2")
	mustRun(t, db, "item", "put", "t1", "--url", url2, "--source", "slack", "--description", "Launch thread", "--updated", "2026-12-06T10:00:00Z")
	out = mustRun(t, db, "ls")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	// Columns: topic, status, time, description. Items: time, [source], status, description.
	// The topic time is the moment the status was set, so it is not checked.
	if len(lines) != 4 ||
		!strings.HasPrefix(lines[0], "t1  waiting      ") || !strings.HasSuffix(lines[0], "  first topic") ||
		strings.Join(strings.Fields(lines[1]), " ") != "12-06 19:00 [slack] - Launch thread" ||
		strings.Join(strings.Fields(lines[2]), " ") != "12-05 19:00 [github] approved Sync PR" ||
		strings.Join(strings.Fields(lines[3]), " ") != "t2 - - -" {
		t.Fatalf("unexpected ls: %q", out)
	}
}
