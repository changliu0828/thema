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

const help = "space fold   o open   x delete   d archive   u unarchive   a archived   q quit"

// headerLines is the title, the column names and a rule.
const headerLines = 3

var (
	boldStyle   = lipgloss.NewStyle().Bold(true)
	faintStyle  = lipgloss.NewStyle().Faint(true)
	cursorStyle = lipgloss.NewStyle().Reverse(true)
)

// statusStyle colors a status with the terminal's own palette, so it follows the theme.
func statusStyle(status string) lipgloss.Style {
	color := ""
	switch status {
	case "approved", "merged", "done", "resolved":
		color = "2" // green
	case "open", "in-progress":
		color = "3" // yellow
	case "waiting":
		color = "5" // magenta
	case "todo", "draft":
		color = "4" // blue
	case "closed":
		color = "1" // red
	}
	if color == "" {
		return faintStyle
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color))
}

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
	showArchived  bool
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
	topics, err := m.store.ListTopics(m.showArchived)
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

func (m *model) bodyHeight() int { return max(m.height-headerLines-1, 1) }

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
	m.cursor = m.headerIndex(r.topic)
	if err := m.reload(); err != nil {
		m.note = err.Error()
	}
}

// unarchive restores the selected topic, also from an item row.
func (m *model) unarchive() {
	r, ok := m.current()
	if !ok || !m.topics[r.topic].Archived {
		return
	}
	if err := m.store.UnarchiveTopic(m.topics[r.topic].Name); err != nil {
		m.note = err.Error()
		return
	}
	m.cursor = m.headerIndex(r.topic)
	if err := m.reload(); err != nil {
		m.note = err.Error()
	}
}

// toggleArchived shows or hides archived topics. The cursor stays on its topic if that topic is still listed.
func (m *model) toggleArchived() {
	name := ""
	if r, ok := m.current(); ok {
		name = m.topics[r.topic].Name
	}
	m.showArchived = !m.showArchived
	if err := m.reload(); err != nil {
		m.showArchived = !m.showArchived
		m.note = err.Error()
		return
	}
	for i, t := range m.topics {
		if t.Name == name {
			m.cursor = m.headerIndex(i)
		}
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
			m.cursor--
		case "down", "j":
			m.cursor++
		case "space", "enter":
			m.toggle()
		case "o":
			m.open()
		case "x":
			m.deleteItem()
		case "d":
			m.archive()
		case "u":
			m.unarchive()
		case "a":
			m.toggleArchived()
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

// seg is a piece of a line. st is nil for plain text.
// A styled piece loses its style when the line is selected.
type seg struct {
	text string
	st   *lipgloss.Style
}

func plain(text string) seg { return seg{text: text} }

func with(st lipgloss.Style, text string) seg { return seg{text: text, st: &st} }

// fit joins the pieces into one line that is cut to the screen width.
// The selected line is padded and shown in reverse video, without colors.
func (m *model) fit(segs []seg, selected bool) string {
	var sb strings.Builder
	for _, s := range segs {
		if s.st != nil && !selected {
			sb.WriteString(s.st.Render(s.text))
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
	return cursorStyle.Render(pad(line, m.width))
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
		status := cmp.Or(t.Status, "-")
		text, dot, desc := plain, statusStyle(t.Status), cmp.Or(t.Description, "-")
		if t.Archived {
			// An archived topic is all grey and says so.
			text = func(s string) seg { return with(faintStyle, s) }
			dot, desc = faintStyle, "[archived] "+desc
		}
		return m.fit([]seg{
			text(marker + pad(t.Name, nameWidth) + "  "),
			with(dot, "● "),
			text(pad(status, statusWidth)),
			with(faintStyle, "  "+pad(short(deref(t.LastUpdatedAt)), timeWidth)+"  "),
			text(desc),
		}, selected)
	}
	it := t.Items[r.item]
	return m.fit([]seg{
		plain("    "),
		with(statusStyle(it.Status), "● "),
		plain(pad(cmp.Or(it.Status, "-"), statusWidth)),
		with(faintStyle, "  "+pad(short(it.LastUpdatedAt), timeWidth)+"  "+pad("["+it.Source+"]", sourceWidth)+"  "),
		plain(it.Description),
	}, selected)
}

// header is the title, the column names and a rule. It is always headerLines long.
func (m *model) header(nameWidth int) []string {
	cols := "  " + pad("TOPIC", nameWidth) + "  " + pad("STATUS", statusWidth+2) + "  " + pad("UPDATED", timeWidth) + "  DESCRIPTION"
	lines := []string{
		boldStyle.Render("thema") + faintStyle.Render(fmt.Sprintf("  %d topics", len(m.topics))),
		faintStyle.Render(cols),
		faintStyle.Render(strings.Repeat("─", m.width)),
	}
	if m.width > 0 {
		for i, l := range lines {
			lines[i] = ansi.Truncate(l, m.width, "…")
		}
	}
	return lines
}

// render draws a header, the visible rows around the cursor, and a footer.
// The result is always m.height lines tall, once the window size is known.
func (m *model) render() string {
	nameWidth := 0
	for _, t := range m.topics {
		nameWidth = max(nameWidth, lipgloss.Width(t.Name))
	}
	lines := m.header(nameWidth)
	rows := m.rows()
	if len(rows) == 0 {
		lines = append(lines, faintStyle.Render("no topics yet. add one with: thema add <name>"))
	}
	for i := m.offset; i < min(m.offset+m.bodyHeight(), len(rows)); i++ {
		lines = append(lines, m.line(rows[i], nameWidth, i == m.cursor))
	}
	for len(lines) < m.bodyHeight()+headerLines {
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
