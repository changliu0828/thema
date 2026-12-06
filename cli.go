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
)

func statusHelp() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "topic status: %s\n", strings.Join(topicStatuses, ", "))
	sb.WriteString("item status, by source:\n")
	for _, src := range sources {
		fmt.Fprintf(&sb, "  %-7s %s\n", src+":", strings.Join(itemStatuses[src], ", "))
	}
	return sb.String()
}

const itemPutArgs = "item put <topic> --url U --source S --description D --updated TS [--status X]"

const deleteArgs = "delete (topic <name> | item <url>)"

var usage = `usage: thema <command> [flags]

commands:
  add <name> [-d description]
  ls
  show <topic>
  status <topic> <status>
  ` + itemPutArgs + `
  archive <topic>
  ` + deleteArgs + `

with no command, thema opens the TUI
every command accepts --json
sources: ` + sourceList + `
TS is RFC 3339, for example 2026-12-05T10:00:00Z

` + statusHelp()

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
	case "add":
		h = cmdAdd
	case "ls":
		h = cmdLs
	case "show":
		h = cmdShow
	case "status":
		h = cmdStatus
	case "item":
		h = cmdItem
	case "archive":
		h = cmdArchive
	case "delete":
		h = cmdDelete
	case "tui":
		h = cmdTUI
	default:
		writeText(errw, fmt.Sprintf("thema: unknown command %q\n\n%s", args[0], usage))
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
	pos, asJSON, err := parse(fs, args, 1, "add <name> [-d description]")
	if err != nil {
		return err
	}
	t, err := s.AddTopic(pos[0], *desc)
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
	topics, err := s.ListTopics()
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
	action, err := s.PutItem(pos[0], Item{
		Source: *source, URL: *url, Description: *desc, LastUpdatedAt: stamp(at), Status: *status,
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

func cmdArchive(s *Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("archive", flag.ContinueOnError)
	pos, asJSON, err := parse(fs, args, 1, "archive <topic>")
	if err != nil {
		return err
	}
	if err := s.ArchiveTopic(pos[0]); err != nil {
		return err
	}
	res := struct {
		Topic  string `json:"topic"`
		Action string `json:"action"`
	}{pos[0], "archived"}
	return emit(out, asJSON, res, func() string { return fmt.Sprintf("archived topic %q\n", pos[0]) })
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
		fmt.Fprintf(&sb, "%-*s  %-*s  %-*s  %s\n", width, t.Name, statusWidth, cmp.Or(t.Status, "-"),
			timeWidth, short(deref(t.LastUpdatedAt)), cmp.Or(t.Description, "-"))
		for _, it := range t.Items {
			line := itemSummary(it)
			if links {
				line = link(it.URL, line)
			}
			fmt.Fprintf(&sb, "  %-*s  %s\n", timeWidth, short(it.LastUpdatedAt), line)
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
	fmt.Fprintf(&sb, "items (%d):\n", len(d.Items))
	for _, it := range d.Items {
		fmt.Fprintf(&sb, "  [%s] %s\n", it.Source, it.Description)
		fmt.Fprintf(&sb, "    %s\n", it.URL)
		fmt.Fprintf(&sb, "    updated: %s  status: %s\n", short(it.LastUpdatedAt), cmp.Or(it.Status, "-"))
	}
	return sb.String()
}
