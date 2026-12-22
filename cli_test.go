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

// setTopicTime overwrites the update time of a topic, which the CLI always sets to now.
func setTopicTime(t *testing.T, db, topic, at string) {
	t.Helper()
	s, err := OpenStore(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.db.Close() }()
	if _, err := s.db.Exec(`UPDATE topics SET last_updated_at = ? WHERE name = ?`, at, topic); err != nil {
		t.Fatal(err)
	}
}

func TestLatest(t *testing.T) {
	db := newDB(t)
	latest := func() string { return strings.TrimSpace(mustRun(t, db, "latest")) }
	if got := latest(); got != "-" {
		t.Fatalf("empty db: got %q", got)
	}
	var res struct {
		LatestUpdatedAt *string `json:"latest_updated_at"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, db, "latest", "--json")), &res); err != nil || res.LatestUpdatedAt != nil {
		t.Fatalf("empty db json: %+v, %v", res, err)
	}
	mustRun(t, db, "add", "t1")
	if got := latest(); got != "-" {
		t.Fatalf("a topic with no update time: got %q", got)
	}
	// An offset time is stored as UTC, and the larger time wins.
	mustRun(t, db, "item", "put", "t1", "--url", url2, "--source", "slack", "--description", "x", "--updated", ts2)
	if got := latest(); got != "2026-12-05T02:30:00Z" {
		t.Fatalf("one item: got %q", got)
	}
	mustRun(t, db, "item", "put", "t1", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1)
	if got := latest(); got != ts1 {
		t.Fatalf("two items: got %q, want %q", got, ts1)
	}
	// An archived topic still counts. Its own time is put in the past, so that its items hold the newest time.
	mustRun(t, db, "status", "t1", "archived")
	setTopicTime(t, db, "t1", "2020-01-01T00:00:00Z")
	if got := latest(); got != ts1 {
		t.Fatalf("archived topic: got %q, want %q", got, ts1)
	}
	// A topic status sets the topic time to now, which is newer.
	mustRun(t, db, "add", "t2")
	mustRun(t, db, "status", "t2", "todo")
	if got := latest(); got <= ts1 {
		t.Fatalf("after status: got %q, want a time after %q", got, ts1)
	}
	mustFail(t, db, "usage: thema latest", "latest", "extra")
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
	mustRun(t, db, "status", "a", "archived")
	mustRun(t, db, "delete", "topic", "a")
}

func TestArchivedStatusHidesTopicFromLs(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	mustRun(t, db, "add", "b")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1)
	mustRun(t, db, "status", "a", "archived")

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

func TestAnotherStatusShowsArchivedTopicInLsAgain(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	mustRun(t, db, "status", "a", "archived")
	if out := mustRun(t, db, "ls"); out != "no topics\n" {
		t.Fatalf("archived topic is still listed: %q", out)
	}
	mustRun(t, db, "status", "a", "todo")
	if out := mustRun(t, db, "ls"); !strings.HasPrefix(out, "a  ") {
		t.Fatalf("topic is not listed after the new status: %q", out)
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

func due(p *string) string {
	if p == nil {
		return "<null>"
	}
	return *p
}

func TestTopicDueDate(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a", "--due", "2026-12-20")
	mustRun(t, db, "add", "b")
	if d := show(t, db, "a"); due(d.Due) != "2026-12-20" {
		t.Fatalf("add --due: %s", due(d.Due))
	}
	if d := show(t, db, "b"); d.Due != nil {
		t.Fatalf("a topic without --due has a null due date: %s", due(d.Due))
	}
	// The JSON has a null, not a missing key and not an empty string.
	if out := mustRun(t, db, "show", "b", "--json"); !strings.Contains(out, `"due": null`) {
		t.Fatalf("expected a null due in the JSON: %s", out)
	}

	// Other edits and a new status keep the date.
	mustRun(t, db, "edit", "a", "-d", "new description")
	mustRun(t, db, "status", "a", "waiting")
	if d := show(t, db, "a"); due(d.Due) != "2026-12-20" {
		t.Fatalf("the due date was lost: %s", due(d.Due))
	}

	mustRun(t, db, "edit", "a", "--due", "2027-01-05")
	mustRun(t, db, "edit", "b", "--due", "2027-01-06", "-d", "with both")
	if d := show(t, db, "a"); due(d.Due) != "2027-01-05" {
		t.Fatalf("edit --due: %s", due(d.Due))
	}
	if d := show(t, db, "b"); due(d.Due) != "2027-01-06" || d.Description != "with both" {
		t.Fatalf("edit --due with -d: %+v", d)
	}

	// An empty value clears it, on add and on edit.
	mustRun(t, db, "edit", "a", "--due", "")
	if d := show(t, db, "a"); d.Due != nil {
		t.Fatalf("an empty --due should clear the date: %s", due(d.Due))
	}
	mustRun(t, db, "add", "c", "--due", "")
	if d := show(t, db, "c"); d.Due != nil {
		t.Fatalf("an empty --due on add means no date: %s", due(d.Due))
	}

	var topics []Topic
	if err := json.Unmarshal([]byte(mustRun(t, db, "ls", "--json")), &topics); err != nil {
		t.Fatal(err)
	}
	if len(topics) != 3 || due(topics[1].Due) != "2027-01-06" || topics[0].Due != nil {
		t.Fatalf("ls --json: %+v", topics)
	}
}

func TestItemDueDate(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "t1")
	put := func(extra ...string) {
		t.Helper()
		base := []string{"item", "put", "t1", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1}
		mustRun(t, db, append(base, extra...)...)
	}
	got := func() string { t.Helper(); return due(show(t, db, "t1").Items[0].Due) }

	put()
	if got() != "<null>" {
		t.Fatalf("an item without --due has a null due date: %s", got())
	}
	put("--due", "2026-12-20")
	if got() != "2026-12-20" {
		t.Fatalf("put --due on update: %s", got())
	}
	// The agent refreshes items without --due. That must not wipe the date.
	put("--status", "approved")
	if got() != "2026-12-20" {
		t.Fatalf("a put without --due should keep the date: %s", got())
	}
	put("--due", "")
	if got() != "<null>" {
		t.Fatalf("an empty --due should clear the date: %s", got())
	}
	// A new item can have a date from the start.
	mustRun(t, db, "item", "put", "t1", "--url", url2, "--source", "slack", "--description", "y", "--updated", ts1, "--due", "2026-12-18")
	byURL := map[string]string{}
	for _, it := range show(t, db, "t1").Items {
		byURL[it.URL] = due(it.Due)
	}
	if byURL[url1] != "<null>" || byURL[url2] != "2026-12-18" {
		t.Fatalf("add with --due: %v", byURL)
	}
}

func TestJSONHasIDs(t *testing.T) {
	db := newDB(t)
	var added Topic
	if err := json.Unmarshal([]byte(mustRun(t, db, "add", "a", "--json")), &added); err != nil {
		t.Fatal(err)
	}
	mustRun(t, db, "add", "b")
	mustRun(t, db, "item", "put", "b", "--url", url1, "--source", "github", "--description", "x", "--updated", ts1)
	mustRun(t, db, "item", "put", "b", "--url", url2, "--source", "slack", "--description", "y", "--updated", ts1)
	var topics []Topic
	if err := json.Unmarshal([]byte(mustRun(t, db, "ls", "--json")), &topics); err != nil {
		t.Fatal(err)
	}
	if added.ID != 1 || len(topics) != 2 || topics[0].ID != 1 || topics[1].ID != 2 {
		t.Fatalf("topic ids: add gave %d, ls gave %+v", added.ID, topics)
	}
	d := show(t, db, "b")
	if d.ID != 2 || len(d.Items) != 2 || d.Items[0].ID == d.Items[1].ID || d.Items[0].ID == 0 || d.Items[1].ID == 0 {
		t.Fatalf("show ids: %+v", d)
	}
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
		{"add with a bad due date", "--due must be YYYY-MM-DD", []string{"add", "t3", "--due", "tomorrow"}},
		{"edit with a bad due date", "--due must be YYYY-MM-DD", []string{"edit", "t1", "--due", "2026-12-9"}},
		{"edit with a date that does not exist", "--due must be YYYY-MM-DD", []string{"edit", "t1", "--due", "2026-02-30"}},
		{"item put with a bad due date", "--due must be YYYY-MM-DD", append([]string{"item", "put", "t1", "--due", "12/20"}, good...)},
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
	for _, want := range []string{"commands:", "item put flags:", "due date", "--due DATE", "statuses:", "github  draft, open, approved, merged, closed"} {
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
	mustRun(t, db, "edit", "t1", "--due", "2026-12-20")
	out := mustRun(t, db, "show", "t1")
	for _, want := range []string{"t1\n", "status:  waiting", "due:     2026-12-20", "[github] Sync PR\n", url1, "status: approved  due: -"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show output lacks %q:\n%s", want, out)
		}
	}
	mustRun(t, db, "add", "t2")
	mustRun(t, db, "item", "put", "t1", "--url", url2, "--source", "slack", "--description", "Launch thread", "--updated", "2026-12-06T10:00:00Z",
		"--due", "2026-12-18")
	out = mustRun(t, db, "ls")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	// Columns: topic, status, time, due, description. Items: time, due, [source], status, description.
	// The topic time is the moment the status was set, so it is not checked.
	if len(lines) != 4 ||
		!strings.HasPrefix(lines[0], "t1  waiting      ") || !strings.HasSuffix(lines[0], "  2026-12-20  first topic") ||
		strings.Join(strings.Fields(lines[1]), " ") != "12-06 19:00 2026-12-18 [slack] - Launch thread" ||
		strings.Join(strings.Fields(lines[2]), " ") != "12-05 19:00 - [github] approved Sync PR" ||
		strings.Join(strings.Fields(lines[3]), " ") != "t2 - - - -" {
		t.Fatalf("unexpected ls: %q", out)
	}
}
