package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const help = "space fold   o open   s status   a archived   r refresh   q quit"

// pickHelp is the footer while the status pop-up is open.
const pickHelp = "up/down choose   enter confirm   esc cancel"

// idWidth is the width of the ID column. It holds ids up to 9999. A longer id still shows in full.
const idWidth = 4

// nameHeading is the heading of the first column. A topic row shows the topic name there. An item row shows its source.
const nameHeading = "TOPIC / SOURCE"

// dateTimeWidth is the width of a time in the TUI, like "2026-12-06 19:04".
const dateTimeWidth = 16

// dateTime formats an RFC 3339 timestamp as local "YYYY-MM-DD HH:MM". Empty gives "-".
// The CLI text views use short, which has no year.
func dateTime(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return cmp.Or(ts, "-")
	}
	return t.Local().Format("2006-01-02 15:04")
}

// headerLines is the title, the column names and a rule.
const headerLines = 3

var (
	boldStyle   = lipgloss.NewStyle().Bold(true)
	faintStyle  = lipgloss.NewStyle().Faint(true)
	cursorStyle = lipgloss.NewStyle().Reverse(true)
)

// phase is where a status stands in its work, the same for every source.
// The status text keeps the source's own word. The mark before it shows the phase.
type phase int

const (
	phaseNone     phase = iota // no status, or a status not in phases
	phaseTodo                  // not started
	phaseActive                // in progress, the next step is mine
	phaseWaiting               // waiting on someone else
	phaseDone                  // finished
	phaseDropped               // closed without being done
	phaseArchived              // hidden until a is pressed
)

// phases maps each status to its phase, by source. The statuses of a topic are under "".
// The same word can mean different things: a closed GitHub PR was dropped, a closed Jira issue is done.
var phases = map[string]map[string]phase{
	"":       {"todo": phaseTodo, "in-progress": phaseActive, "waiting": phaseWaiting, "done": phaseDone, statusArchived: phaseArchived},
	"github": {"draft": phaseActive, "open": phaseWaiting, "approved": phaseActive, "merged": phaseDone, "closed": phaseDropped},
	"jira":   {"todo": phaseTodo, "in-progress": phaseActive, "done": phaseDone, "closed": phaseDone},
	"slack":  {"open": phaseActive, "resolved": phaseDone},
	"notion": {"todo": phaseTodo, "in-progress": phaseActive, "done": phaseDone},
	"code":   {"open": phaseTodo, "done": phaseDone},
}

func phaseOf(source, status string) phase { return phases[source][status] }

// phaseMarks are the mark and the color of each phase. The colors come from the terminal's own palette,
// so they follow the theme. The shape tells the phases apart without color.
var phaseMarks = [...]struct{ glyph, color string }{
	phaseNone:     {"·", ""},
	phaseTodo:     {"○", "4"}, // blue
	phaseActive:   {"●", "3"}, // yellow
	phaseWaiting:  {"◐", "6"}, // cyan
	phaseDone:     {"✓", "2"}, // green
	phaseDropped:  {"✗", ""},
	phaseArchived: {"-", ""},
}

// statusMark is the mark of a status, colored by its phase.
func statusMark(source, status string) seg {
	m := phaseMarks[phaseOf(source, status)]
	if m.color == "" {
		return with(faintStyle, m.glyph+" ")
	}
	return with(lipgloss.NewStyle().Foreground(lipgloss.Color(m.color)), m.glyph+" ")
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

// picker is the pop-up that lists the statuses to choose from.
type picker struct {
	label   string   // what is changed, shown in the title
	source  string   // the item's source, "" for a topic
	options []string // the allowed statuses
	current string   // the status now
	cursor  int      // index into options
	apply   func(status string) error
}

type model struct {
	store         *Store
	topics        []TopicDetail
	expanded      map[string]bool
	showArchived  bool
	pick          *picker // the status pop-up, nil when closed
	cursor        int     // index into rows()
	offset        int     // first visible row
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

// statusRank orders the statuses in the TUI by phase: work still to do first, finished work last.
// No status, and a status that is not listed, rank with todo.
func statusRank(source, status string) int {
	if p := phaseOf(source, status); p > phaseNone {
		return int(p) - 1
	}
	return 0
}

// compareDue puts the nearest due date first and no due date last.
func compareDue(a, b *string) int {
	da, db := deref(a), deref(b)
	switch {
	case da == db:
		return 0
	case da == "":
		return 1
	case db == "":
		return -1
	}
	return cmp.Compare(da, db) // YYYY-MM-DD sorts as text
}

// reload reads the topics and sorts them and their items by status, then due date.
// A tie keeps the order from the store: topics by name, items by update time, newest first.
// The CLI keeps the order of the store.
func (m *model) reload() error {
	topics, err := m.store.ListTopics(m.showArchived)
	if err != nil {
		return err
	}
	if m.topics, err = m.store.Details(topics); err != nil {
		return err
	}
	slices.SortStableFunc(m.topics, func(a, b TopicDetail) int {
		return cmp.Or(cmp.Compare(statusRank("", a.Status), statusRank("", b.Status)), compareDue(a.Due, b.Due))
	})
	for _, t := range m.topics {
		slices.SortStableFunc(t.Items, func(a, b Item) int {
			return cmp.Or(cmp.Compare(statusRank(a.Source, a.Status), statusRank(b.Source, b.Status)), compareDue(a.Due, b.Due))
		})
	}
	return nil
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

// refresh reads the data again. The cursor stays on its item, or on its topic if the item is gone.
func (m *model) refresh() {
	var name, itemURL string
	if r, ok := m.current(); ok {
		name = m.topics[r.topic].Name
		if r.kind == rowItem {
			itemURL = m.topics[r.topic].Items[r.item].URL
		}
	}
	if err := m.reload(); err != nil {
		m.note = err.Error()
		return
	}
	for ti, t := range m.topics {
		if t.Name != name {
			continue
		}
		m.cursor = m.headerIndex(ti)
		for ii, it := range t.Items {
			if it.URL == itemURL && m.expanded[t.Name] {
				m.cursor += ii + 1
			}
		}
	}
}

// openPicker opens the status pop-up for the topic or the item under the cursor.
// It starts on the status the topic or item has now.
func (m *model) openPicker() {
	r, ok := m.current()
	if !ok {
		return
	}
	t := m.topics[r.topic]
	p := &picker{}
	if r.kind == rowTopic {
		p.label = "topic " + t.Name
		p.options, p.current = topicStatuses, t.Status
		p.apply = func(status string) error { _, err := m.store.SetStatus(t.Name, status); return err }
	} else {
		it := t.Items[r.item]
		p.label, p.source = "["+it.Source+"] "+it.Description, it.Source
		p.options, p.current = itemStatuses[it.Source], it.Status
		p.apply = func(status string) error { return m.store.SetItemStatus(it.URL, status) }
	}
	if len(p.options) == 0 {
		m.note = "no statuses for this source"
		return
	}
	p.cursor = max(slices.Index(p.options, p.current), 0)
	m.pick = p
}

// pickKey handles a key while the pop-up is open.
func (m *model) pickKey(k string) {
	p := m.pick
	switch k {
	case "esc":
		m.pick = nil
	case "up", "k":
		p.cursor = max(p.cursor-1, 0)
	case "down", "j":
		p.cursor = min(p.cursor+1, len(p.options)-1)
	case "enter":
		m.pick = nil
		status := p.options[p.cursor]
		if status == p.current {
			return // nothing to change, so the time of a topic stays as it is
		}
		if err := p.apply(status); err != nil {
			m.note = err.Error()
			return
		}
		m.refresh()
	}
}

func (m *model) Init() tea.Cmd { return nil }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		m.note = ""
		if m.pick != nil {
			// The pop-up takes every key. Only ctrl+c still quits.
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			m.pickKey(msg.String())
			m.settle()
			return m, nil
		}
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
		case "s":
			m.openPicker()
		case "a":
			m.toggleArchived()
		case "r":
			m.refresh()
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
		text, mark, desc := plain, statusMark("", t.Status), cmp.Or(t.Description, "-")
		if t.Status == statusArchived {
			// An archived topic is all grey. statusMark is grey already.
			text = func(s string) seg { return with(faintStyle, s) }
		}
		return m.fit([]seg{
			text(marker + pad(t.Name, nameWidth) + "  "),
			with(faintStyle, pad(strconv.FormatInt(t.ID, 10), idWidth)+"  "),
			mark,
			text(pad(status, statusWidth)),
			with(faintStyle, "  "+pad(dateTime(deref(t.LastUpdatedAt)), dateTimeWidth)+"  "+pad(dateTime(t.CreatedAt), dateTimeWidth)+"  "),
			text(pad(dueText(t.Due), dueWidth) + "  "),
			text(desc),
		}, selected)
	}
	it := t.Items[r.item]
	return m.fit([]seg{
		with(faintStyle, "    "+pad("["+it.Source+"]", nameWidth-2)+"  "),
		with(faintStyle, pad(strconv.FormatInt(it.ID, 10), idWidth)+"  "),
		statusMark(it.Source, it.Status),
		plain(pad(cmp.Or(it.Status, "-"), statusWidth)),
		with(faintStyle, "  "+pad(dateTime(it.LastUpdatedAt), dateTimeWidth)+"  "+pad("-", dateTimeWidth)+"  "), // an item has no created time
		plain(pad(dueText(it.Due), dueWidth) + "  "),
		plain(it.Description),
	}, selected)
}

// header is the title, the column names and a rule. It is always headerLines long.
func (m *model) header(nameWidth int) []string {
	cols := "  " + pad(nameHeading, nameWidth) + "  " + pad("ID", idWidth) + "  " + pad("STATUS", statusWidth+2) + "  " + pad("UPDATED", dateTimeWidth) + "  " + pad("CREATED", dateTimeWidth) + "  " + pad("DUE", dueWidth) + "  DESCRIPTION"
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

// pickerLines is the pop-up: a rule, a title and one line per status.
func (m *model) pickerLines() []string {
	p := m.pick
	lines := []string{
		faintStyle.Render(strings.Repeat("─", m.width)),
		boldStyle.Render("set status") + faintStyle.Render("  "+p.label),
	}
	if m.width > 0 {
		for i, l := range lines {
			lines[i] = ansi.Truncate(l, m.width, "…")
		}
	}
	for i, opt := range p.options {
		lines = append(lines, m.fit([]seg{plain("  "), statusMark(p.source, opt), plain(opt)}, i == p.cursor))
	}
	return lines
}

// render draws a header, the visible rows around the cursor, and a footer.
// The result is always m.height lines tall, once the window size is known.
func (m *model) render() string {
	nameWidth := lipgloss.Width(nameHeading) // wide enough for "    [github]" too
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
	if m.pick != nil {
		// The pop-up covers the bottom of the list. In a small window, its top is cut first.
		popup := m.pickerLines()
		room := m.bodyHeight() + headerLines
		popup = popup[max(0, len(popup)-room):]
		lines = append(lines[:room-len(popup)], popup...)
		footer = pickHelp
	}
	if m.note != "" {
		footer = m.note
	}
	if m.width > 0 {
		footer = ansi.Truncate(footer, m.width, "…")
	}
	lines = append(lines, faintStyle.Render(footer))
	return strings.Join(lines, "\n")
}
