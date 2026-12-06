package main

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func key(s string) tea.KeyPressMsg {
	switch s {
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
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

// tuiModel opens a model on a fresh database. Topic a is waiting and has two items. Topic b is empty.
func tuiModel(t *testing.T) (*model, string) {
	t.Helper()
	db := newDB(t)
	mustRun(t, db, "add", "a", "-d", "topic a")
	mustRun(t, db, "add", "b", "-d", "topic b")
	mustRun(t, db, "item", "put", "a", "--url", url1, "--source", "github", "--description", "PR one", "--updated", "2026-12-06T10:00:00Z",
		"--status", "approved")
	mustRun(t, db, "item", "put", "a", "--url", url2, "--source", "slack", "--description", "Thread two", "--updated", ts1)
	mustRun(t, db, "status", "a", "waiting")
	s, err := OpenStore(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	m, err := newModel(s)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	return m, db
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
	if got := kinds(m); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("rows after unfold: %v, want %v", got, want)
	}
	press(m, "j")
	if r, _ := m.current(); r.kind != rowItem || r.item != 0 {
		t.Fatalf("cursor should be on the first item: %+v", r)
	}
	// Items are sorted by update time, newest first.
	if m.topics[0].Items[0].URL != url1 {
		t.Fatalf("unexpected item order: %+v", m.topics[0].Items)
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
	if !strings.Contains(topicLine, " waiting ") {
		t.Fatalf("the topic row should show its status: %q", topicLine)
	}
	if !strings.Contains(prLine, "[github] approved") || !strings.Contains(threadLine, "[slack]  -") {
		t.Fatalf("item rows should show source and status:\n%q\n%q", prLine, threadLine)
	}
	// The description column lines up across sources.
	col := func(line, at string) int { return ansi.StringWidth(line[:strings.Index(line, at)]) }
	if col(prLine, "PR one") != col(threadLine, "Thread two") {
		t.Fatalf("descriptions do not line up:\n%q\n%q", prLine, threadLine)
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
	press(m, "space", "j") // the newest item is the file URL. The PR is the next one.
	press(m, "o")
	if len(opened) != 0 || !strings.Contains(m.note, "only http and https") {
		t.Fatalf("a non-web link was opened: opened=%v note=%q", opened, m.note)
	}
	press(m, "j", "o")
	if len(opened) != 1 || opened[0] != url1 {
		t.Fatalf("expected %s to open, got %v", url1, opened)
	}
	if m.note != "" {
		t.Fatalf("the note should clear on the next key: %q", m.note)
	}
}

func TestTUIDeleteItem(t *testing.T) {
	m, db := tuiModel(t)
	press(m, "x") // on a topic: nothing happens
	if d := show(t, db, "a"); len(d.Items) != 2 {
		t.Fatalf("x on a topic changed something: %+v", d)
	}
	press(m, "space", "j", "x")
	d := show(t, db, "a")
	if len(d.Items) != 1 || d.Items[0].URL != url2 {
		t.Fatalf("item was not deleted: %+v", d)
	}
	if r, _ := m.current(); r.kind != rowItem || m.topics[r.topic].Items[r.item].URL != url2 {
		t.Fatalf("cursor should land on the next item: %+v", r)
	}
}

func TestTUIArchiveTopic(t *testing.T) {
	m, db := tuiModel(t)
	press(m, "space", "j", "d") // from an item row, d archives the whole topic
	if out := mustRun(t, db, "ls"); !strings.HasPrefix(out, "b  ") || strings.Contains(out, "PR one") {
		t.Fatalf("topic a should be archived: %q", out)
	}
	if r, ok := m.current(); !ok || m.topics[r.topic].Name != "b" || r.kind != rowTopic {
		t.Fatalf("cursor should land on topic b: %+v", r)
	}
	press(m, "d")
	if len(m.rows()) != 0 {
		t.Fatalf("all topics should be gone: %d rows", len(m.rows()))
	}
	press(m, "j", "x", "o", "space", "d") // nothing to act on, and no panic
	if !strings.Contains(m.render(), "no topics yet") {
		t.Fatalf("empty state is missing:\n%s", m.render())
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
	s, err := OpenStore(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	m, err := newModel(s)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 8})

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
	s, err := OpenStore(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	m, err := newModel(s)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 6})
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
