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

const itemPutArgs = "item put <topic> --url U --source S --title T --activity TS [--why W] [--by agent|user]"

const deleteArgs = "delete (topic <name> | item <url>)"

var usage = `usage: thema <command> [flags]

commands:
  add <name> [-d description]
  ls
  show <topic>
  status <topic> <text>
  ` + itemPutArgs + `
  drop <url>
  archive <topic>
  ` + deleteArgs + `

every command accepts --json
sources: ` + sourceList + `
TS is RFC 3339, for example 2026-12-05T10:00:00Z
`

type handler func(s *Store, args []string, out io.Writer) error

func run(args []string, out, errw io.Writer, dbPath string) int {
	if len(args) == 0 {
		writeText(errw, usage)
		return 2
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
	case "drop":
		h = cmdDrop
	case "archive":
		h = cmdArchive
	case "delete":
		h = cmdDelete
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
		for _, t := range topics {
			d, err := s.GetTopic(t.Name)
			if err != nil {
				return err
			}
			details = append(details, d)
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
	pos, asJSON, err := parse(fs, args, 2, "status <topic> <text>")
	if err != nil {
		return err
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
	title := fs.String("title", "", "item title (required)")
	activity := fs.String("activity", "", "last activity time, RFC 3339 (required)")
	why := fs.String("why", "", "why the item belongs to the topic")
	by := fs.String("by", "user", "agent or user")
	pos, asJSON, err := parse(fs, args[1:], 1, itemPutArgs)
	if err != nil {
		return err
	}
	if *url == "" || *title == "" || *activity == "" {
		return errors.New("--url, --title and --activity are required")
	}
	if !slices.Contains(sources, *source) {
		return fmt.Errorf("--source must be one of %s, got %q", sourceList, *source)
	}
	at, err := time.Parse(time.RFC3339, *activity)
	if err != nil {
		return fmt.Errorf("--activity must be RFC 3339: %w", err)
	}
	if *by != "agent" && *by != "user" {
		return fmt.Errorf("--by must be agent or user, got %q", *by)
	}
	action, err := s.PutItem(pos[0], Item{
		Source: *source, URL: *url, Title: *title, LastActivityAt: stamp(at), AddedBy: *by, Why: *why,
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

func cmdDrop(s *Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("drop", flag.ContinueOnError)
	pos, asJSON, err := parse(fs, args, 1, "drop <url>")
	if err != nil {
		return err
	}
	if err := s.DropItem(pos[0]); err != nil {
		return err
	}
	res := struct {
		URL    string `json:"url"`
		Action string `json:"action"`
	}{pos[0], "dropped"}
	return emit(out, asJSON, res, func() string { return "dropped " + pos[0] + "\n" })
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

// renderTopics lists each topic with its items indented below it.
// With links, item titles are clickable in terminals that support OSC 8.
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
		fmt.Fprintf(&sb, "%-*s  %-11s  %s\n", width, t.Name, short(deref(t.LastUpdatedAt)), cmp.Or(t.Description, "-"))
		for _, it := range t.Items {
			title := it.Title
			if links {
				title = link(it.URL, title)
			}
			fmt.Fprintf(&sb, "  %-11s  [%s] %s\n", short(it.LastActivityAt), it.Source, title)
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
		mark := ""
		if it.AddedBy == "agent" {
			mark = " (added by agent)"
		}
		fmt.Fprintf(&sb, "  [%s] %s%s\n", it.Source, it.Title, mark)
		fmt.Fprintf(&sb, "    %s\n", it.URL)
		fmt.Fprintf(&sb, "    activity: %s", short(it.LastActivityAt))
		if it.Why != "" {
			fmt.Fprintf(&sb, "  why: %s", it.Why)
		}
		sb.WriteString("\n")
	}
	if len(d.DroppedURLs) > 0 {
		fmt.Fprintf(&sb, "dropped (%d):\n", len(d.DroppedURLs))
		for _, u := range d.DroppedURLs {
			fmt.Fprintf(&sb, "  %s\n", u)
		}
	}
	return sb.String()
}
