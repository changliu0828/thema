package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const help = "up/down move   space fold   o open   x delete   d archive   q quit"

var (
	boldStyle   = lipgloss.NewStyle().Bold(true)
	faintStyle  = lipgloss.NewStyle().Faint(true)
	cursorStyle = lipgloss.NewStyle().Reverse(true)
)

// launch opens a URL in the default browser. Tests replace it.
var launch = func(rawURL string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.Command(name, rawURL)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func cmdTUI(s *Store, args []string, _ io.Writer) error {
	if len(args) != 0 {
		return errors.New("usage: thema")
	}
	m, err := newModel(s)
	if err != nil {
		return err
	}
	_, err = tea.NewProgram(m).Run()
	return err
}

type rowKind int

const (
	rowTopic rowKind = iota
	rowItem
)

// row is one visible line. item is only set for rowItem.
type row struct {
	kind  rowKind
	topic int
	item  int
}

type model struct {
	store         *Store
	topics        []TopicDetail
	expanded      map[string]bool
	cursor        int // index into rows()
	offset        int // first visible row
	width, height int
	note          string // last error, shown in the footer
}

func newModel(s *Store) (*model, error) {
	m := &model{store: s, expanded: map[string]bool{}}
	if err := m.reload(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *model) reload() error {
	topics, err := m.store.ListTopics()
	if err != nil {
		return err
	}
	m.topics, err = m.store.Details(topics)
	return err
}

// rows lists the visible lines. An expanded topic shows its items below it.
func (m *model) rows() []row {
	var rows []row
	for ti, t := range m.topics {
		rows = append(rows, row{kind: rowTopic, topic: ti})
		if !m.expanded[t.Name] {
			continue
		}
		for ii := range t.Items {
			rows = append(rows, row{kind: rowItem, topic: ti, item: ii})
		}
	}
	return rows
}

func (m *model) current() (row, bool) {
	rows := m.rows()
	if m.cursor < 0 || m.cursor >= len(rows) {
		return row{}, false
	}
	return rows[m.cursor], true
}

func (m *model) bodyHeight() int { return max(m.height-2, 1) }

// move steps the cursor by dir. It stops at the first and last line.
func (m *model) move(dir int) {
	m.cursor = max(min(m.cursor+dir, len(m.rows())-1), 0)
}

// settle keeps the cursor on a real line and keeps it on screen.
func (m *model) settle() {
	m.cursor = max(min(m.cursor, len(m.rows())-1), 0)
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if body := m.bodyHeight(); m.cursor >= m.offset+body {
		m.offset = m.cursor - body + 1
	}
	m.offset = max(m.offset, 0)
}

func (m *model) headerIndex(topic int) int {
	for i, r := range m.rows() {
		if r.kind == rowTopic && r.topic == topic {
			return i
		}
	}
	return 0
}

func (m *model) toggle() {
	r, ok := m.current()
	if !ok {
		return
	}
	name := m.topics[r.topic].Name
	m.expanded[name] = !m.expanded[name]
	m.cursor = m.headerIndex(r.topic)
}

func (m *model) open() {
	r, ok := m.current()
	if !ok || r.kind != rowItem {
		return
	}
	raw := m.topics[r.topic].Items[r.item].URL
	if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		m.note = fmt.Sprintf("not opening %q: only http and https links", raw)
		return
	}
	if err := launch(raw); err != nil {
		m.note = err.Error()
	}
}

func (m *model) deleteItem() {
	r, ok := m.current()
	if !ok || r.kind != rowItem {
		return
	}
	if err := m.store.DeleteItem(m.topics[r.topic].Items[r.item].URL); err != nil {
		m.note = err.Error()
		return
	}
	if err := m.reload(); err != nil {
		m.note = err.Error()
	}
}

func (m *model) archive() {
	r, ok := m.current()
	if !ok {
		return
	}
	name := m.topics[r.topic].Name
	if err := m.store.ArchiveTopic(name); err != nil {
		m.note = err.Error()
		return
	}
	delete(m.expanded, name)
	m.cursor = m.headerIndex(r.topic)
	if err := m.reload(); err != nil {
		m.note = err.Error()
	}
}

func (m *model) Init() tea.Cmd { return nil }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		m.note = ""
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			m.move(-1)
		case "down", "j":
			m.move(1)
		case "space", "enter":
			m.toggle()
		case "o":
			m.open()
		case "x":
			m.deleteItem()
		case "d":
			m.archive()
		}
	}
	m.settle()
	return m, nil
}

func (m *model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

// seg is a piece of a line. Faint pieces are dimmed unless the line is selected.
type seg struct {
	text  string
	faint bool
}

// fit joins the pieces into one line that is cut to the screen width.
// The selected line is padded and shown in reverse video.
func (m *model) fit(segs []seg, selected bool) string {
	var sb strings.Builder
	for _, s := range segs {
		if s.faint && !selected {
			sb.WriteString(faintStyle.Render(s.text))
		} else {
			sb.WriteString(s.text)
		}
	}
	line := sb.String()
	if m.width > 0 {
		line = ansi.Truncate(line, m.width, "…")
	}
	if !selected {
		return line
	}
	if m.width > 0 {
		line += strings.Repeat(" ", max(0, m.width-lipgloss.Width(line)))
	}
	return cursorStyle.Render(line)
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}

func (m *model) line(r row, nameWidth int, selected bool) string {
	t := m.topics[r.topic]
	if r.kind == rowTopic {
		marker := "▸ "
		if m.expanded[t.Name] {
			marker = "▾ "
		}
		return m.fit([]seg{
			{marker + pad(t.Name, nameWidth) + "  " + pad(cmp.Or(t.Status, "-"), statusWidth), false},
			{"  " + pad(short(deref(t.LastUpdatedAt)), 11) + "  ", true},
			{cmp.Or(t.Description, "-"), false},
		}, selected)
	}
	it := t.Items[r.item]
	return m.fit([]seg{
		{"    " + pad(short(it.LastUpdatedAt), 11) + "  ", true},
		{itemSummary(it), false},
	}, selected)
}

// render draws a header, the visible rows around the cursor, and a footer.
// The result is always m.height lines tall, once the window size is known.
func (m *model) render() string {
	nameWidth := 0
	for _, t := range m.topics {
		nameWidth = max(nameWidth, lipgloss.Width(t.Name))
	}
	lines := []string{boldStyle.Render("thema") + faintStyle.Render(fmt.Sprintf("  %d topics", len(m.topics)))}
	rows := m.rows()
	if len(rows) == 0 {
		lines = append(lines, faintStyle.Render("no topics yet. add one with: thema add <name>"))
	}
	for i := m.offset; i < min(m.offset+m.bodyHeight(), len(rows)); i++ {
		lines = append(lines, m.line(rows[i], nameWidth, i == m.cursor))
	}
	for len(lines) < m.bodyHeight()+1 {
		lines = append(lines, "")
	}
	footer := help
	if m.note != "" {
		footer = m.note
	}
	if m.width > 0 {
		footer = ansi.Truncate(footer, m.width, "…")
	}
	lines = append(lines, faintStyle.Render(footer))
	return strings.Join(lines, "\n")
}
