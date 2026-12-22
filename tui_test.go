package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func key(s string) tea.KeyPressMsg {
	switch s {
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
}

func press(m *model, keys ...string) {
	for _, k := range keys {
		m.Update(key(k))
	}
}

// openModel opens a model on the database at db, in a window of w by h cells.
func openModel(t *testing.T, db string, w, h int) *model {
	t.Helper()
	s, err := OpenStore(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	m, err := newModel(s)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

// tuiModel opens a model on a fresh database. Topic a is waiting and has two items. Topic b is done and empty.
// The TUI sorts by status, so a is listed before b. Of the items, the slack thread has no status and comes before the approved PR.
func tuiModel(t *testing.T) (*model, string) {
	t.Helper()
	db := newDB(t)
	mustRun(t, db, "add", "a", "-d", "topic a")
	mustRun(t, db, "add", "b", "-d", "topic b")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--description", "PR one", "--updated", "2026-12-06T10:00:00Z",
		"--status", "approved")
	mustRun(t, db, "item", "put", "a", "--url", url2, "--source", "slack", "--description", "Thread two", "--updated", ts1)
	mustRun(t, db, "status", "a", "waiting")
	mustRun(t, db, "status", "b", "done")
	return openModel(t, db, 120, 12), db
}

func kinds(m *model) []rowKind {
	var ks []rowKind
	for _, r := range m.rows() {
		ks = append(ks, r.kind)
	}
	return ks
}

func TestTUIFoldAndUnfold(t *testing.T) {
	m, _ := tuiModel(t)
	if got := len(m.rows()); got != 2 {
		t.Fatalf("topics start folded, got %d rows", got)
	}
	press(m, "space")
	want := []rowKind{rowTopic, rowItem, rowItem, rowTopic}
	if got := kinds(m); !slices.Equal(got, want) {
		t.Fatalf("rows after unfold: %v, want %v", got, want)
	}
	press(m, "j")
	if r, _ := m.current(); r.kind != rowItem || r.item != 0 {
		t.Fatalf("cursor should be on the first item: %+v", r)
	}
	// Enter on an item folds its topic and moves the cursor to the topic.
	press(m, "enter")
	if r, _ := m.current(); r.kind != rowTopic || len(m.rows()) != 2 {
		t.Fatalf("topic should be folded with the cursor on it: %+v", r)
	}
	// Up from the first row, and down from the last row, stay put.
	press(m, "k", "k")
	if m.cursor != 0 {
		t.Fatalf("cursor left the list: %d", m.cursor)
	}
	press(m, "down", "down", "down")
	if m.cursor != 1 {
		t.Fatalf("cursor left the list: %d", m.cursor)
	}
}

func TestTUIShowsStatuses(t *testing.T) {
	m, _ := tuiModel(t)
	press(m, "space")
	var topicLine, prLine, threadLine string
	for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		switch {
		case strings.Contains(l, "topic a"):
			topicLine = l
		case strings.Contains(l, "PR one"):
			prLine = l
		case strings.Contains(l, "Thread two"):
			threadLine = l
		}
	}
	if !strings.Contains(topicLine, "◐ waiting ") {
		t.Fatalf("the topic row should show its status: %q", topicLine)
	}
	if !strings.Contains(prLine, "● approved ") || !strings.Contains(prLine, "[github]") ||
		!strings.Contains(threadLine, "· - ") || !strings.Contains(threadLine, "[slack]") {
		t.Fatalf("item rows should show status and source:\n%q\n%q", prLine, threadLine)
	}
	if head := ansi.Strip(m.View().Content); !strings.Contains(head, "TOPIC") || !strings.Contains(head, "DESCRIPTION") {
		t.Fatalf("the column names are missing:\n%s", head)
	}
	// The description column lines up across sources.
	col := func(line, at string) int { return ansi.StringWidth(line[:strings.Index(line, at)]) }
	if col(prLine, "PR one") != col(threadLine, "Thread two") {
		t.Fatalf("descriptions do not line up:\n%q\n%q", prLine, threadLine)
	}
}

func TestTUIShowsDue(t *testing.T) {
	m, db := tuiModel(t)
	mustRun(t, db, "edit", "a", "--due", "2026-12-20")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--description", "PR one", "--updated", "2026-12-06T10:00:00Z",
		"--due", "2026-12-18")
	press(m, "r", "space")
	var topicA, topicB, prLine, threadLine string
	for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		switch {
		case strings.Contains(l, "topic a"):
			topicA = l
		case strings.Contains(l, "topic b"):
			topicB = l
		case strings.Contains(l, "PR one"):
			prLine = l
		case strings.Contains(l, "Thread two"):
			threadLine = l
		}
	}
	if !strings.Contains(topicA, "  2026-12-20  ") || !strings.Contains(prLine, "  2026-12-18  ") {
		t.Fatalf("the due dates are missing:\n%q\n%q", topicA, prLine)
	}
	head := ""
	for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		if strings.Contains(l, nameHeading) {
			head = l
		}
	}
	dueCell := func(line string) string {
		at := ansi.StringWidth(head[:strings.Index(head, "DUE")])
		return strings.TrimSpace(ansi.Cut(line, at, at+dueWidth))
	}
	if dueCell(topicB) != "-" || dueCell(threadLine) != "-" || dueCell(topicA) != "2026-12-20" || dueCell(prLine) != "2026-12-18" {
		t.Fatalf("the due column is wrong:\n%q\n%q\n%q\n%q", topicA, topicB, prLine, threadLine)
	}
	if head := ansi.Strip(m.View().Content); !strings.Contains(head, "CREATED"+strings.Repeat(" ", dateTimeWidth-len("CREATED")+2)+"DUE") {
		t.Fatalf("the DUE column name is missing:\n%s", head)
	}
}

func TestTUIShowsID(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "x", "-d", "topic x")
	mustRun(t, db, "add", "y", "-d", "topic y")
	for _, u := range []string{url1, url2, "https://example.com/three"} {
		mustRun(t, db, "item", "put", "y", "--url", u, "--source", "code", "--description", "item "+u, "--updated", ts1)
	}
	// Item ids are now 1, 2, 3 and topic ids are 1, 2. Delete the first item so that no item id equals the topic id of its own topic.
	mustRun(t, db, "delete", "item", url1)
	byURL := map[string]int64{}
	for _, it := range show(t, db, "y").Items {
		byURL[it.URL] = it.ID
	}
	if byURL[url2] != 2 || byURL["https://example.com/three"] != 3 {
		t.Fatalf("unexpected item ids: %v", byURL)
	}

	m := openModel(t, db, 140, 12)
	press(m, "j", "space")
	view := ansi.Strip(m.View().Content)
	lines := strings.Split(view, "\n")
	// The ID comes right after the first column, before the status mark.
	idCell := func(id int64) string { return fmt.Sprintf("  %-*d  ", idWidth, id) }
	for _, c := range []struct {
		desc string
		id   int64
	}{{"topic x", 1}, {"topic y", 2}, {"item " + url2, 2}, {"item https://example.com/three", 3}} {
		line := ""
		for _, l := range lines {
			if strings.Contains(l, c.desc) {
				line = l
			}
		}
		if line == "" || !strings.Contains(line, idCell(c.id)) {
			t.Fatalf("the row of %q should have ID %d before the status:\n%s", c.desc, c.id, view)
		}
	}
	if !strings.Contains(view, nameHeading+"  ID    STATUS") {
		t.Fatalf("the ID column name should follow %q:\n%s", nameHeading, view)
	}
}

func TestTUIItemsLineUpWithTheHeader(t *testing.T) {
	// A short topic name and a long one. One header line serves topic rows and item rows.
	for _, name := range []string{"a", "a-much-longer-topic-name"} {
		db := newDB(t)
		mustRun(t, db, "add", name, "-d", "TOPICDESC", "--due", "2026-12-20")
		mustRun(t, db, "item", "put", name, "--url", url1, "--source", "github", "--description", "ITEMDESC", "--updated", ts1,
			"--status", "approved", "--due", "2026-12-18")
		m := openModel(t, db, 120, 8)
		press(m, "space")
		var head, topic, item string
		for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
			switch {
			case strings.Contains(l, nameHeading):
				head = l
			case strings.Contains(l, "TOPICDESC"):
				topic = l
			case strings.Contains(l, "ITEMDESC"):
				item = l
			}
		}
		at := func(line, needle string) int {
			t.Helper()
			i := strings.Index(line, needle)
			if i < 0 {
				t.Fatalf("%q: no %q in %q", name, needle, line)
			}
			return ansi.StringWidth(line[:i])
		}
		id := fmt.Sprintf("%-*d  ", idWidth, 1) // the topic and its item both have id 1
		for _, c := range []struct{ column, head, topic, item string }{
			{"status", "STATUS", "· -", "● approved"},
			{"due", "DUE", "2026-12-20", "2026-12-18"},
			{"id", "ID  ", id + "·", id + "●"},
			{"description", "DESCRIPTION", "TOPICDESC", "ITEMDESC"},
		} {
			h := at(head, c.head)
			if at(topic, c.topic) != h || at(item, c.item) != h {
				t.Fatalf("%q: column %s is not under its header:\n%s\n%s\n%s", name, c.column, head, topic, item)
			}
		}
		if !strings.Contains(item, "[github]") || at(item, "[github]") <= at(topic, name) {
			t.Fatalf("%q: the source should show in the first column, indented below the topic name:\n%s\n%s", name, topic, item)
		}
	}
}

func TestTUIShowsCreated(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("JST", 9*3600)
	t.Cleanup(func() { time.Local = old })
	m, _ := tuiModel(t)
	if _, err := m.store.db.Exec(`UPDATE topics SET created_at = '2026-12-05T10:00:00Z' WHERE name = 'a'`); err != nil {
		t.Fatal(err)
	}
	press(m, "r", "space")
	var head, topicA, prLine string
	for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		switch {
		case strings.Contains(l, nameHeading):
			head = l
		case strings.Contains(l, "topic a"):
			topicA = l
		case strings.Contains(l, "PR one"):
			prLine = l
		}
	}
	at := ansi.StringWidth(head[:strings.Index(head, "CREATED")])
	cell := func(line string) string { return strings.TrimSpace(ansi.Cut(line, at, at+dateTimeWidth)) }
	if cell(topicA) != "2026-12-05 19:00" {
		t.Fatalf("topic a should show when it was created, under CREATED: %q\n%s", cell(topicA), topicA)
	}
	// UPDATED has the year too. PR one was updated at 2026-12-06T10:00:00Z.
	up := ansi.StringWidth(head[:strings.Index(head, "UPDATED")])
	if got := strings.TrimSpace(ansi.Cut(prLine, up, up+dateTimeWidth)); got != "2026-12-06 19:00" {
		t.Fatalf("an item should show its update time under UPDATED: %q\n%s", got, prLine)
	}
	// An item has no created time.
	if cell(prLine) != "-" {
		t.Fatalf("an item should show a dash under CREATED: %q\n%s", cell(prLine), prLine)
	}
}

func TestTUIOpenOnlyWebLinks(t *testing.T) {
	m, db := tuiModel(t)
	mustRun(t, db, "item", "put", "a", "--url", "file:///etc/passwd", "--source", "code", "--description", "bad", "--updated", "2026-12-07T10:00:00Z")
	if err := m.reload(); err != nil {
		t.Fatal(err)
	}
	var opened []string
	old := launch
	launch = func(u string) error { opened = append(opened, u); return nil }
	t.Cleanup(func() { launch = old })

	press(m, "o")          // on a topic: nothing happens
	press(m, "space", "j") // the file URL is first: no status, newest. Then the slack thread, then the approved PR.
	press(m, "o")
	if len(opened) != 0 || !strings.Contains(m.note, "only http and https") {
		t.Fatalf("a non-web link was opened: opened=%v note=%q", opened, m.note)
	}
	press(m, "j", "j", "o")
	if len(opened) != 1 || opened[0] != url1 {
		t.Fatalf("expected %s to open, got %v", url1, opened)
	}
	if m.note != "" {
		t.Fatalf("the note should clear on the next key: %q", m.note)
	}
}

func TestTUIHasNoDeleteOrArchiveKeys(t *testing.T) {
	m, db := tuiModel(t)
	before := mustRun(t, db, "ls")
	// x, d and u delete or archive in no way in the TUI. Only the status can change, with s.
	press(m, "x", "d", "u", "space", "j", "x", "d", "u", "k", "x", "d", "u")
	if after := mustRun(t, db, "ls"); after != before {
		t.Fatalf("the TUI changed the data:\n%s\n%s", before, after)
	}
	if d := show(t, db, "a"); len(d.Items) != 2 {
		t.Fatalf("an item was deleted: %+v", d)
	}
	if m.note != "" {
		t.Fatalf("the keys should be ignored without a note: %q", m.note)
	}
}

// statusOf reads the status of the item with this URL, or of the topic when url is empty, through the CLI.
func statusOf(t *testing.T, db, topic, url string) string {
	t.Helper()
	d := show(t, db, topic)
	if url == "" {
		return d.Status
	}
	for _, it := range d.Items {
		if it.URL == url {
			return it.Status
		}
	}
	t.Fatalf("no item %s in %s", url, topic)
	return ""
}

func TestTUISetTopicStatus(t *testing.T) {
	m, db := tuiModel(t) // topic a is waiting
	press(m, "s")
	if m.pick == nil || m.pick.options[m.pick.cursor] != "waiting" {
		t.Fatalf("the pop-up should open on the current status: %+v", m.pick)
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"set status", "topic a", "todo", "in-progress", "waiting", "done", "up/down choose", "enter confirm", "esc cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("the pop-up lacks %q:\n%s", want, view)
		}
	}
	press(m, "j", "enter")
	if m.pick != nil {
		t.Fatal("enter should close the pop-up")
	}
	if got := statusOf(t, db, "a", ""); got != "done" {
		t.Fatalf("the status was not saved: %q", got)
	}
	if r, _ := m.current(); r.kind != rowTopic || m.topics[r.topic].Name != "a" || m.topics[r.topic].Status != "done" {
		t.Fatalf("the TUI should show the new status with the cursor on topic a: %+v", r)
	}
	if got := statusOf(t, db, "b", ""); got != "done" {
		t.Fatalf("topic b changed: %q", got)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "✓ done") {
		t.Fatalf("the list should show the new status:\n%s", ansi.Strip(m.View().Content))
	}
}

func TestTUISetItemStatus(t *testing.T) {
	m, db := tuiModel(t)
	press(m, "space", "j", "j", "s") // PR one is the second item of a: it is approved, and the thread has no status
	if m.pick == nil || !slices.Equal(m.pick.options, itemStatuses["github"]) || m.pick.options[m.pick.cursor] != "approved" {
		t.Fatalf("the pop-up should list the github statuses, on approved: %+v", m.pick)
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "[github] PR one") || !strings.Contains(v, "merged") {
		t.Fatalf("the pop-up should name the item and list the statuses:\n%s", v)
	}
	press(m, "k", "enter")
	if got := statusOf(t, db, "a", url1); got != "open" {
		t.Fatalf("the item status was not saved: %q", got)
	}
	// The time of an item comes from its source. A status change leaves it alone.
	for _, it := range show(t, db, "a").Items {
		if it.URL == url1 && it.LastUpdatedAt != "2026-12-06T10:00:00Z" {
			t.Fatalf("the update time of the item changed: %s", it.LastUpdatedAt)
		}
	}
	// An open PR waits on review, so it still ranks after the thread with no status. The cursor stays on it.
	if r, _ := m.current(); r.kind != rowItem || r.item != 1 || m.topics[r.topic].Items[r.item].URL != url1 {
		t.Fatalf("the cursor should stay on the item: %+v", r)
	}

	// A slack item with no status, above the PR. The pop-up lists the slack statuses, on the first one.
	press(m, "k", "s")
	if m.pick == nil || !slices.Equal(m.pick.options, itemStatuses["slack"]) || m.pick.cursor != 0 {
		t.Fatalf("the pop-up should list the slack statuses: %+v", m.pick)
	}
	press(m, "j", "enter")
	if got := statusOf(t, db, "a", url2); got != "resolved" {
		t.Fatalf("the slack item status was not saved: %q", got)
	}
	if got := statusOf(t, db, "a", url1); got != "open" {
		t.Fatalf("the other item changed: %q", got)
	}
	if r, _ := m.current(); r.kind != rowItem || r.item != 1 || m.topics[r.topic].Items[r.item].URL != url2 {
		t.Fatalf("the cursor should follow the thread, now done and second: %+v", r)
	}
}

func TestTUISetStatusCanBeCancelled(t *testing.T) {
	m, db := tuiModel(t)
	press(m, "s", "j", "esc")
	if m.pick != nil {
		t.Fatal("esc should close the pop-up")
	}
	if got := statusOf(t, db, "a", ""); got != "waiting" {
		t.Fatalf("esc should not change the status: %q", got)
	}
	press(m, "esc") // without a pop-up, esc does nothing
	if m.pick != nil || m.note != "" {
		t.Fatal("esc outside the pop-up should do nothing")
	}
}

func TestTUIPopupTakesAllKeys(t *testing.T) {
	m, db := tuiModel(t)
	press(m, "s")
	for _, k := range []string{"q", "space", "a", "o", "r", "x"} {
		if _, cmd := m.Update(key(k)); cmd != nil {
			t.Fatalf("%s should not quit or run anything while the pop-up is open", k)
		}
	}
	if m.pick == nil || len(m.rows()) != 2 || m.showArchived {
		t.Fatalf("keys leaked out of the pop-up: pick=%v rows=%d archived=%v", m.pick, len(m.rows()), m.showArchived)
	}
	if got := statusOf(t, db, "a", ""); got != "waiting" {
		t.Fatalf("the status changed: %q", got)
	}
	// Up and down stop at the ends of the list.
	press(m, "k", "k", "k", "k")
	if m.pick.cursor != 0 {
		t.Fatalf("the cursor left the list: %d", m.pick.cursor)
	}
	press(m, "down", "down", "down", "down", "down", "down")
	if m.pick.cursor != len(topicStatuses)-1 {
		t.Fatalf("the cursor left the list: %d", m.pick.cursor)
	}
	// ctrl+c still quits.
	_, cmd := m.Update(key("ctrl+c"))
	if cmd == nil {
		t.Fatal("ctrl+c should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c should send a quit message")
	}
}

func TestTUISameStatusChangesNothing(t *testing.T) {
	m, db := tuiModel(t)
	// Put the topic time far in the past, so that any write shows.
	if _, err := m.store.db.Exec(`UPDATE topics SET last_updated_at = '2020-01-01T00:00:00Z' WHERE name = 'a'`); err != nil {
		t.Fatal(err)
	}
	press(m, "s", "enter") // the pop-up starts on waiting, which is the current status
	if d := show(t, db, "a"); d.LastUpdatedAt == nil || *d.LastUpdatedAt != "2020-01-01T00:00:00Z" {
		t.Fatalf("choosing the same status should write nothing: %v", d.LastUpdatedAt)
	}
	press(m, "s", "j", "enter")
	if d := show(t, db, "a"); d.Status != "done" || d.LastUpdatedAt == nil || *d.LastUpdatedAt == "2020-01-01T00:00:00Z" {
		t.Fatalf("a new topic status should set the time: %+v", d)
	}
}

func TestTUIStatusKeyWithoutRows(t *testing.T) {
	m := openModel(t, newDB(t), 80, 10)
	press(m, "s")
	if m.pick != nil {
		t.Fatal("there is nothing to change")
	}
}

func TestTUIPopupFitsTheScreen(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a", "-d", "topic a")
	m := openModel(t, db, 60, 6) // a small window. The pop-up (7 lines) is taller than the list area (5 lines).
	press(m, "s")
	lines := strings.Split(m.View().Content, "\n")
	if len(lines) != 6 {
		t.Fatalf("view is %d lines, want 6", len(lines))
	}
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > 60 {
			t.Fatalf("line is %d cells wide, want at most 60: %q", w, ansi.Strip(l))
		}
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range append([]string{"esc cancel"}, topicStatuses...) {
		if !strings.Contains(view, want) {
			t.Fatalf("the small window lacks %q:\n%s", want, view)
		}
	}
}

func TestTUIShowArchived(t *testing.T) {
	m, db := tuiModel(t)
	mustRun(t, db, "status", "a", "archived")
	if err := m.reload(); err != nil {
		t.Fatal(err)
	}
	if len(m.rows()) != 1 {
		t.Fatalf("archived topic a should be hidden: %d rows", len(m.rows()))
	}

	press(m, "a")
	if len(m.rows()) != 2 {
		t.Fatalf("a should show the archived topic: %d rows", len(m.rows()))
	}
	if r, _ := m.current(); m.topics[r.topic].Name != "b" {
		t.Fatalf("the cursor should stay on topic b: %+v", r)
	}
	var archivedLine string
	for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		if strings.Contains(l, "topic a") {
			archivedLine = l
		}
	}
	if !strings.Contains(archivedLine, "- archived") {
		t.Fatalf("the archived topic should be marked: %q", archivedLine)
	}

	press(m, "k", "a") // hiding again, with the cursor on an archived topic
	if len(m.topics) != 1 || m.topics[0].Name != "b" {
		t.Fatalf("only topic b should be left: %+v", m.topics)
	}
	if _, ok := m.current(); !ok {
		t.Fatal("the cursor should land on a real row")
	}
}

func TestTUIArchiveAndRestoreWithStatus(t *testing.T) {
	m, db := tuiModel(t)
	press(m, "s", "j", "j", "enter") // topic a: waiting, done, archived
	if got := statusOf(t, db, "a", ""); got != "archived" {
		t.Fatalf("status is %q, want archived", got)
	}
	if len(m.topics) != 1 || m.topics[0].Name != "b" {
		t.Fatalf("topic a should be hidden: %+v", m.topics)
	}
	if r, ok := m.current(); !ok || m.topics[r.topic].Name != "b" {
		t.Fatal("the cursor should land on topic b")
	}

	press(m, "a", "j") // archived topics are last
	if r, _ := m.current(); m.topics[r.topic].Name != "a" {
		t.Fatalf("the cursor should be on topic a: %+v", r)
	}
	press(m, "s", "k", "enter", "a") // back to done, then hide archived topics
	if got := statusOf(t, db, "a", ""); got != "done" {
		t.Fatalf("status is %q, want done", got)
	}
	if len(m.topics) != 2 {
		t.Fatalf("topic a should be listed again: %+v", m.topics)
	}
}

func TestTUIRefresh(t *testing.T) {
	m, db := tuiModel(t)
	press(m, "space", "j", "j") // the cursor is on the second item of topic a, which is url1. The thread has no status, so it is first.

	// The data changes under the TUI. It shows the old data until r.
	mustRun(t, db, "item", "put", "a", "--url", "https://example.com/new", "--source", "code", "--description", "Newer item", "--updated", "2026-12-07T10:00:00Z")
	mustRun(t, db, "add", "c", "-d", "topic c")
	mustRun(t, db, "status", "c", "done") // keeps topic a first
	if len(m.topics) != 2 || len(m.topics[0].Items) != 2 {
		t.Fatalf("the TUI should not change before r: %d topics", len(m.topics))
	}
	press(m, "r")
	if len(m.topics) != 3 || len(m.topics[0].Items) != 3 {
		t.Fatalf("r should show the new data: %d topics, %d items", len(m.topics), len(m.topics[0].Items))
	}
	// The new item is listed first, and the cursor stays on url1.
	if r, _ := m.current(); r.kind != rowItem || m.topics[r.topic].Items[r.item].URL != url1 {
		t.Fatalf("the cursor should stay on its item: %+v", r)
	}

	// The item under the cursor is gone: the cursor goes to its topic.
	mustRun(t, db, "delete", "item", url1)
	press(m, "r")
	if r, _ := m.current(); r.kind != rowTopic || m.topics[r.topic].Name != "a" || len(m.topics[0].Items) != 2 {
		t.Fatalf("the cursor should be on topic a: %+v", r)
	}
	if m.note != "" {
		t.Fatalf("r should not leave a note: %q", m.note)
	}
}

func topicNames(m *model) []string {
	var names []string
	for _, t := range m.topics {
		names = append(names, t.Name)
	}
	return names
}

func TestTUISortsTopicsByStatusThenDue(t *testing.T) {
	db := newDB(t)
	// name, status, due. The names are not in the expected order.
	for _, tc := range [][3]string{
		{"t-z", "todo", ""},
		{"t-a", "done", "2026-12-01"},
		{"t-m", "waiting", "2026-12-20"},
		{"t-b", "waiting", "2026-12-10"},
		{"t-c", "in-progress", ""},
		{"t-d", "", "2026-12-30"},
		{"t-e", "todo", "2026-12-05"},
	} {
		add := []string{"add", tc[0]}
		if tc[2] != "" {
			add = append(add, "--due", tc[2])
		}
		mustRun(t, db, add...)
		if tc[1] != "" {
			mustRun(t, db, "status", tc[0], tc[1])
		}
	}
	m := openModel(t, db, 100, 14)
	// todo and no status first, by due date with no date last. Then in-progress, waiting, and done last.
	want := []string{"t-e", "t-d", "t-z", "t-c", "t-b", "t-m", "t-a"}
	if got := topicNames(m); !slices.Equal(got, want) {
		t.Fatalf("topic order %v, want %v", got, want)
	}

	// The CLI keeps the order by name.
	var listed []Topic
	if err := json.Unmarshal([]byte(mustRun(t, db, "ls", "--json")), &listed); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"t-a", "t-b", "t-c", "t-d", "t-e", "t-m", "t-z"} {
		if listed[i].Name != name {
			t.Fatalf("ls --json should stay in name order: got %s at %d", listed[i].Name, i)
		}
	}

	// A status change moves the topic, and the cursor follows it.
	press(m, "j", "j", "s", "j", "j", "j", "enter") // t-z: todo -> done
	want = []string{"t-e", "t-d", "t-c", "t-b", "t-m", "t-a", "t-z"}
	if got := topicNames(m); !slices.Equal(got, want) {
		t.Fatalf("topic order after the change %v, want %v", got, want)
	}
	if r, _ := m.current(); r.kind != rowTopic || m.topics[r.topic].Name != "t-z" {
		t.Fatalf("the cursor should follow t-z: %+v", r)
	}
}

func TestTUISortsItemsByStatusThenDue(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "a")
	put := func(name, status, due, updated string) {
		args := []string{"item", "put", "a", "--url", "https://example.com/" + name, "--source", "github", "--description", name, "--updated", updated}
		if status != "" {
			args = append(args, "--status", status)
		}
		if due != "" {
			args = append(args, "--due", due)
		}
		mustRun(t, db, args...)
	}
	put("i1", "merged", "", "2026-12-01T00:00:00Z")
	put("i2", "open", "2026-12-20", "2026-12-02T00:00:00Z")
	put("i3", "open", "2026-12-10", "2026-12-03T00:00:00Z")
	put("i4", "open", "", "2026-12-05T00:00:00Z")
	put("i5", "draft", "", "2026-12-04T00:00:00Z")
	put("i6", "approved", "2026-12-01", "2026-12-06T00:00:00Z")
	m := openModel(t, db, 100, 14)
	var got []string
	for _, it := range m.topics[0].Items {
		got = append(got, it.Description)
	}
	// approved and draft first (my next step), by due date. Then open (waiting on review),
	// by due date, and with no date by newest update. Then merged.
	want := []string{"i6", "i5", "i3", "i2", "i4", "i1"}
	if !slices.Equal(got, want) {
		t.Fatalf("item order %v, want %v", got, want)
	}
	// The rows on screen follow the same order.
	press(m, "space")
	var onScreen []string
	for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		for _, name := range want {
			if strings.HasSuffix(strings.TrimSpace(l), "  "+name) {
				onScreen = append(onScreen, name)
			}
		}
	}
	if !slices.Equal(onScreen, want) {
		t.Fatalf("rows on screen %v, want %v", onScreen, want)
	}
}

func TestEveryStatusHasAPhase(t *testing.T) {
	// Every status a topic or an item can have must be placed in a phase on purpose, and only those.
	lists := map[string][]string{"": topicStatuses}
	for src, list := range itemStatuses {
		lists[src] = list
	}
	for src, list := range lists {
		for _, s := range list {
			if phaseOf(src, s) == phaseNone {
				t.Errorf("%q status %q has no phase", src, s)
			}
		}
		if len(phases[src]) != len(list) {
			t.Errorf("%q: phases has %d statuses, the source has %d", src, len(phases[src]), len(list))
		}
	}
	if len(phases) != len(lists) {
		t.Errorf("phases has %d sources, want %d", len(phases), len(lists))
	}
}

func TestStatusRankFollowsPhase(t *testing.T) {
	// The same word can rank differently by source.
	if statusRank("jira", "closed") != statusRank("", "done") || statusRank("github", "closed") <= statusRank("", "done") {
		t.Error("a closed Jira issue is done; a closed PR was dropped and ranks after done")
	}
	if statusRank("github", "approved") >= statusRank("", "done") {
		t.Error("an approved PR still needs a merge and ranks before done")
	}
	if statusRank("", "") != statusRank("", "todo") || statusRank("github", "nope") != statusRank("", "todo") {
		t.Error("no status, and an unknown status, rank with todo")
	}
	order := []string{"todo", "in-progress", "waiting", "done", "archived"}
	for i := 1; i < len(order); i++ {
		if statusRank("", order[i-1]) >= statusRank("", order[i]) {
			t.Errorf("%s should rank before %s", order[i-1], order[i])
		}
	}
}

func TestTUIQuit(t *testing.T) {
	for _, k := range []string{"q", "ctrl+c"} {
		m, _ := tuiModel(t)
		_, cmd := m.Update(key(k))
		if cmd == nil {
			t.Fatalf("%s should quit", k)
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("%s should send a quit message", k)
		}
	}
}

func TestTUIViewFitsTheScreen(t *testing.T) {
	db := newDB(t)
	for i := 0; i < 20; i++ {
		mustRun(t, db, "add", fmt.Sprintf("topic-%02d", i), "-d", strings.Repeat("long description ", 10))
	}
	m := openModel(t, db, 60, 8)

	check := func(want string) {
		t.Helper()
		lines := strings.Split(m.View().Content, "\n")
		if len(lines) != 8 {
			t.Fatalf("view is %d lines, want 8", len(lines))
		}
		for _, l := range lines {
			if w := ansi.StringWidth(l); w > 60 {
				t.Fatalf("line is %d cells wide, want at most 60: %q", w, ansi.Strip(l))
			}
		}
		if !strings.Contains(ansi.Strip(m.View().Content), want) {
			t.Fatalf("view lacks %q:\n%s", want, ansi.Strip(m.View().Content))
		}
	}
	check("topic-00")
	for i := 0; i < 15; i++ {
		press(m, "j")
	}
	check("topic-15") // the window scrolled to keep the cursor in view
	for i := 0; i < 15; i++ {
		press(m, "k")
	}
	check("topic-00")
}

func TestTUIWideCharactersAlign(t *testing.T) {
	db := newDB(t)
	mustRun(t, db, "add", "请款", "-d", "desc one")
	mustRun(t, db, "add", "invoice", "-d", "desc two")
	m := openModel(t, db, 120, 6)
	var cols []int
	for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		if i := strings.Index(l, "desc "); i >= 0 {
			cols = append(cols, ansi.StringWidth(l[:i]))
		}
	}
	if len(cols) != 2 || cols[0] != cols[1] {
		t.Fatalf("descriptions do not line up: %v", cols)
	}
}
