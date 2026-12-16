package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var sources = []string{"slack", "github", "notion", "jira", "code"}

var sourceList = strings.Join(sources, ", ")

// topicStatuses are the states of a topic.
var topicStatuses = []string{"todo", "in-progress", "waiting", "done"}

// itemStatuses are the states of an item, by source.
var itemStatuses = map[string][]string{
	"github": {"draft", "open", "approved", "merged", "closed"},
	"jira":   {"todo", "in-progress", "done", "closed"},
	"slack":  {"open", "resolved"},
	"notion": {"todo", "in-progress", "done"},
	"code":   {"open", "done"},
}

// Column widths in the text views. A test checks that every source and status fits.
const (
	sourceWidth = 8  // "[github]"
	statusWidth = 11 // "in-progress"
	timeWidth   = 11 // "12-06 19:04"
	dueWidth    = 10 // "2026-12-20"
)

const itemPutArgs = "item put <topic> --url U --source S --description D --updated TS [--status X] [--due DATE]"

const addArgs = "add <name> [-d description] [--due DATE]"

const editArgs = "edit <topic> [-n name] [-d description] [--due DATE]"

const deleteArgs = "delete (topic <name> | item <url>)"

// commands is the list in the help text. A test checks that run knows each one.
var commands = []struct{ usage, summary string }{
	{addArgs, "create a topic"},
	{"ls", "list the topics with their items"},
	{"latest", "show the newest update time over all topics and items"},
	{"show <topic>", "show one topic in full"},
	{"status <topic> <status>", "set the status of a topic"},
	{"item put <topic> [flags]", "add an item, or update the one with the same URL"},
	{editArgs, "change the name, the description or the due date of a topic"},
	{"archive <topic>", "hide a topic from ls"},
	{"unarchive <topic>", "show an archived topic again"},
	{"delete topic <name>", "delete a topic and its items"},
	{"delete item <url>", "delete one item"},
	{"help", "show this text"},
}

var usage = helpText()

func helpText() string {
	var sb strings.Builder
	sb.WriteString("thema groups scattered work into topics and shows them on one screen.\n\n")
	sb.WriteString("usage:\n")
	sb.WriteString("  thema            open the TUI\n")
	sb.WriteString("  thema <command>  run a command. Every command accepts --json\n\n")

	sb.WriteString("commands:\n")
	width := 0
	for _, c := range commands {
		width = max(width, len(c.usage))
	}
	for _, c := range commands {
		fmt.Fprintf(&sb, "  %-*s  %s\n", width, c.usage, c.summary)
	}

	sb.WriteString("\nitem put flags:\n")
	sb.WriteString("  --url U          the link. The same URL updates the item\n")
	sb.WriteString("  --source S       " + strings.Join(sources, ", ") + "\n")
	sb.WriteString("  --description D  one line about the item\n")
	sb.WriteString("  --updated TS     last update time, RFC 3339, like 2026-12-05T10:00:00Z\n")
	sb.WriteString("  --status X       optional. If left out, the old status stays\n")

	sb.WriteString("\ndue date (add, edit, item put):\n")
	sb.WriteString("  --due DATE       YYYY-MM-DD, like 2026-12-20. If left out on edit or item put, the old date stays.\n")
	sb.WriteString("                   An empty value clears it\n")

	sb.WriteString("\nstatuses:\n")
	label := len("topic")
	for _, src := range sources {
		label = max(label, len(src))
	}
	fmt.Fprintf(&sb, "  %-*s  %s\n", label, "topic", strings.Join(topicStatuses, ", "))
	for _, src := range sources {
		fmt.Fprintf(&sb, "  %-*s  %s\n", label, src, strings.Join(itemStatuses[src], ", "))
	}
	return sb.String()
}

type handler func(s *Store, args []string, out io.Writer) error

func run(args []string, out, errw io.Writer, dbPath string) int {
	if len(args) == 0 {
		if !isTerminal(out) {
			writeText(errw, usage)
			return 2
		}
		args = []string{"tui"}
	}
	var h handler
	switch args[0] {
	case "help", "-h", "--help":
		writeText(out, usage)
		return 0
	case "add":
		h = cmdAdd
	case "ls":
		h = cmdLs
	case "latest":
		h = cmdLatest
	case "show":
		h = cmdShow
	case "status":
		h = cmdStatus
	case "item":
		h = cmdItem
	case "edit":
		h = cmdEdit
	case "archive":
		h = topicCmd("archive", "archived", (*Store).ArchiveTopic)
	case "unarchive":
		h = topicCmd("unarchive", "unarchived", (*Store).UnarchiveTopic)
	case "delete":
		h = cmdDelete
	case "tui":
		h = cmdTUI
	default:
		writeText(errw, fmt.Sprintf("thema: unknown command %q\nrun 'thema help' for the list of commands\n", args[0]))
		return 2
	}
	s, err := OpenStore(dbPath)
	if err != nil {
		writeText(errw, fmt.Sprintf("thema: %v\n", err))
		return 1
	}
	defer func() { _ = s.Close() }()
	if err := h(s, args[1:], out); err != nil {
		writeText(errw, fmt.Sprintf("thema: %v\n", err))
		return 1
	}
	return 0
}

// parse registers --json, accepts flags before and after positional arguments,
// and requires exactly want positional arguments. cmdUsage is shown when the count is wrong.
func parse(fs *flag.FlagSet, args []string, want int, cmdUsage string) (pos []string, asJSON bool, err error) {
	jsonFlag := fs.Bool("json", false, "output JSON")
	fs.SetOutput(io.Discard)
	for {
		if err := fs.Parse(args); err != nil {
			return nil, false, err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) != want {
		return nil, false, errors.New("usage: thema " + cmdUsage)
	}
	return pos, *jsonFlag, nil
}

func writeText(out io.Writer, s string) {
	_, _ = io.WriteString(out, s)
}

func emit(out io.Writer, asJSON bool, v any, text func() string) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	_, err := io.WriteString(out, text())
	return err
}

func cmdAdd(s *Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	desc := fs.String("d", "", "description")
	due := fs.String("due", "", "due date, YYYY-MM-DD. Optional")
	pos, asJSON, err := parse(fs, args, 1, addArgs)
	if err != nil {
		return err
	}
	dueDate, err := parseDue(due)
	if err != nil {
		return err
	}
	t, err := s.AddTopic(pos[0], *desc, dueDate)
	if err != nil {
		return err
	}
	return emit(out, asJSON, t, func() string { return fmt.Sprintf("added topic %q\n", t.Name) })
}

func cmdLs(s *Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	_, asJSON, err := parse(fs, args, 0, "ls")
	if err != nil {
		return err
	}
	topics, err := s.ListTopics(false)
	if err != nil {
		return err
	}
	var details []TopicDetail
	if !asJSON {
		if details, err = s.Details(topics); err != nil {
			return err
		}
	}
	return emit(out, asJSON, topics, func() string { return renderTopics(details, isTerminal(out)) })
}

func cmdLatest(s *Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("latest", flag.ContinueOnError)
	_, asJSON, err := parse(fs, args, 0, "latest")
	if err != nil {
		return err
	}
	at, err := s.LatestUpdate()
	if err != nil {
		return err
	}
	res := struct {
		LatestUpdatedAt *string `json:"latest_updated_at"`
	}{at}
	return emit(out, asJSON, res, func() string { return cmp.Or(deref(at), "-") + "\n" })
}

func cmdShow(s *Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	pos, asJSON, err := parse(fs, args, 1, "show <topic>")
	if err != nil {
		return err
	}
	d, err := s.GetTopic(pos[0])
	if err != nil {
		return err
	}
	return emit(out, asJSON, d, func() string { return renderTopic(d) })
}

func cmdStatus(s *Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	pos, asJSON, err := parse(fs, args, 2, "status <topic> <status>")
	if err != nil {
		return err
	}
	if !slices.Contains(topicStatuses, pos[1]) {
		return fmt.Errorf("status must be one of %s, got %q", strings.Join(topicStatuses, ", "), pos[1])
	}
	u, err := s.SetStatus(pos[0], pos[1])
	if err != nil {
		return err
	}
	return emit(out, asJSON, u, func() string { return fmt.Sprintf("status set on %q\n", u.Topic) })
}

func cmdItem(s *Store, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "put" {
		return errors.New("usage: thema " + itemPutArgs)
	}
	fs := flag.NewFlagSet("item put", flag.ContinueOnError)
	url := fs.String("url", "", "item URL (required)")
	source := fs.String("source", "", sourceList+" (required)")
	desc := fs.String("description", "", "item description (required)")
	updated := fs.String("updated", "", "last update time, RFC 3339 (required)")
	status := fs.String("status", "", "item status, see the list for the source. Empty keeps the old status")
	due := fs.String("due", "", "due date, YYYY-MM-DD. Left out keeps the old date. Empty clears it")
	pos, asJSON, err := parse(fs, args[1:], 1, itemPutArgs)
	if err != nil {
		return err
	}
	if *url == "" || *desc == "" || *updated == "" {
		return errors.New("--url, --description and --updated are required")
	}
	if !slices.Contains(sources, *source) {
		return fmt.Errorf("--source must be one of %s, got %q", sourceList, *source)
	}
	if *status != "" && !slices.Contains(itemStatuses[*source], *status) {
		return fmt.Errorf("--status for %s must be one of %s, got %q", *source, strings.Join(itemStatuses[*source], ", "), *status)
	}
	at, err := time.Parse(time.RFC3339, *updated)
	if err != nil {
		return fmt.Errorf("--updated must be RFC 3339: %w", err)
	}
	var dueDate *string
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "due" {
			dueDate = due
		}
	})
	if dueDate, err = parseDue(dueDate); err != nil {
		return err
	}
	action, err := s.PutItem(pos[0], Item{
		Source: *source, URL: *url, Description: *desc, LastUpdatedAt: stamp(at), Status: *status, Due: dueDate,
	})
	if err != nil {
		return err
	}
	res := struct {
		Topic  string `json:"topic"`
		URL    string `json:"url"`
		Action string `json:"action"`
	}{pos[0], *url, action}
	return emit(out, asJSON, res, func() string { return fmt.Sprintf("%s %s\n", action, *url) })
}

func cmdEdit(s *Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("edit", flag.ContinueOnError)
	name := fs.String("n", "", "new name")
	desc := fs.String("d", "", "new description. An empty value clears it")
	due := fs.String("due", "", "new due date, YYYY-MM-DD. An empty value clears it")
	pos, asJSON, err := parse(fs, args, 1, editArgs)
	if err != nil {
		return err
	}
	var newName, newDesc, newDue *string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "n":
			newName = name
		case "d":
			newDesc = desc
		case "due":
			newDue = due
		}
	})
	if newName == nil && newDesc == nil && newDue == nil {
		return errors.New("usage: thema " + editArgs)
	}
	if newDue, err = parseDue(newDue); err != nil {
		return err
	}
	if err := s.EditTopic(pos[0], newName, newDesc, newDue); err != nil {
		return err
	}
	final := pos[0]
	if newName != nil {
		final = strings.TrimSpace(*newName)
	}
	res := struct {
		Topic  string `json:"topic"`
		Action string `json:"action"`
	}{final, "edited"}
	return emit(out, asJSON, res, func() string { return fmt.Sprintf("edited topic %q\n", final) })
}

// topicCmd builds the handler of a command that takes one topic name.
// past is the verb in the past tense, for the output.
func topicCmd(verb, past string, do func(*Store, string) error) handler {
	return func(s *Store, args []string, out io.Writer) error {
		fs := flag.NewFlagSet(verb, flag.ContinueOnError)
		pos, asJSON, err := parse(fs, args, 1, verb+" <topic>")
		if err != nil {
			return err
		}
		if err := do(s, pos[0]); err != nil {
			return err
		}
		res := struct {
			Topic  string `json:"topic"`
			Action string `json:"action"`
		}{pos[0], past}
		return emit(out, asJSON, res, func() string { return fmt.Sprintf("%s topic %q\n", past, pos[0]) })
	}
}

func cmdDelete(s *Store, args []string, out io.Writer) error {
	if len(args) == 0 || (args[0] != "topic" && args[0] != "item") {
		return errors.New("usage: thema " + deleteArgs)
	}
	kind := args[0]
	fs := flag.NewFlagSet("delete "+kind, flag.ContinueOnError)
	pos, asJSON, err := parse(fs, args[1:], 1, deleteArgs)
	if err != nil {
		return err
	}
	if kind == "topic" {
		err = s.DeleteTopic(pos[0])
	} else {
		err = s.DeleteItem(pos[0])
	}
	if err != nil {
		return err
	}
	res := struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
		Action string `json:"action"`
	}{kind, pos[0], "deleted"}
	return emit(out, asJSON, res, func() string { return fmt.Sprintf("deleted %s %q\n", kind, pos[0]) })
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// parseDue checks a due date. Nil (flag not given) and empty (clear) are both valid.
func parseDue(p *string) (*string, error) {
	if p != nil && *p != "" {
		if _, err := time.Parse(time.DateOnly, *p); err != nil {
			return nil, fmt.Errorf("--due must be YYYY-MM-DD: %w", err)
		}
	}
	return p, nil
}

// dueText is a due date for the text views. No due date gives "-".
func dueText(p *string) string { return cmp.Or(deref(p), "-") }

// short formats an RFC 3339 timestamp as local "MM-DD HH:MM". Empty gives "-".
func short(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return cmp.Or(ts, "-")
	}
	return t.Local().Format("01-02 15:04")
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// link wraps text in an OSC 8 terminal hyperlink. A URL with control characters is not linked.
func link(url, text string) string {
	if strings.ContainsFunc(url, unicode.IsControl) {
		return text
	}
	return "\x1b]8;;" + url + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}

// itemSummary is the source, status and description of an item, with the first two padded to columns.
func itemSummary(it Item) string {
	return fmt.Sprintf("%-*s %-*s  %s", sourceWidth, "["+it.Source+"]", statusWidth, cmp.Or(it.Status, "-"), it.Description)
}

// renderTopics lists each topic with its items indented below it.
// With links, item lines are clickable in terminals that support OSC 8.
func renderTopics(topics []TopicDetail, links bool) string {
	if len(topics) == 0 {
		return "no topics\n"
	}
	width := 0
	for _, t := range topics {
		width = max(width, utf8.RuneCountInString(t.Name))
	}
	var sb strings.Builder
	for _, t := range topics {
		fmt.Fprintf(&sb, "%-*s  %-*s  %-*s  %-*s  %s\n", width, t.Name, statusWidth, cmp.Or(t.Status, "-"),
			timeWidth, short(deref(t.LastUpdatedAt)), dueWidth, dueText(t.Due), cmp.Or(t.Description, "-"))
		for _, it := range t.Items {
			line := itemSummary(it)
			if links {
				line = link(it.URL, line)
			}
			fmt.Fprintf(&sb, "  %-*s  %-*s  %s\n", timeWidth, short(it.LastUpdatedAt), dueWidth, dueText(it.Due), line)
		}
	}
	return sb.String()
}

func renderTopic(d TopicDetail) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s\n", d.Name)
	if d.Description != "" {
		fmt.Fprintf(&sb, "%s\n", d.Description)
	}
	fmt.Fprintf(&sb, "updated: %s\n", short(deref(d.LastUpdatedAt)))
	fmt.Fprintf(&sb, "status:  %s\n", cmp.Or(d.Status, "-"))
	fmt.Fprintf(&sb, "due:     %s\n", dueText(d.Due))
	fmt.Fprintf(&sb, "items (%d):\n", len(d.Items))
	for _, it := range d.Items {
		fmt.Fprintf(&sb, "  [%s] %s\n", it.Source, it.Description)
		fmt.Fprintf(&sb, "    %s\n", it.URL)
		fmt.Fprintf(&sb, "    updated: %s  status: %s  due: %s\n", short(it.LastUpdatedAt), cmp.Or(it.Status, "-"), dueText(it.Due))
	}
	return sb.String()
}
