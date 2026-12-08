# thema — Plan

## Goal

A local terminal tool (TUI + CLI). It shows several concurrent pieces of work as "topics" on one screen.
**Problem:** Related information is scattered across Slack, GitHub PRs, Notion, Jira and code. There are many PRs to review. You cannot see the latest status or progress of each piece of work.

**Name:** `thema`. A Greek root. It is the shared source of "theme", the German "Thema" and the Japanese テーマ.

## Decisions made

- **No AI inside the tool.** AI stays outside. You open a Claude session and say "update topic xxx". Claude writes through the CLI.
- **It works only when you open it.** No daemon, no notifications, no status bar. You open it first thing after you start work.
- **The unit is a topic, not a PR or a thread.** A PR that is not attached to a topic does not appear in the overview.
- **The agent adds new items automatically. There is no confirmation step.** You review them yourself and delete the wrong ones. The agent can add a deleted item again.
- **Foldable.** One row per topic. Expand a row to see its items.
- **No status history.** A topic has one status. A new status replaces the old one.
- **Not building:** an "unassigned PRs" queue, greying out stale topics, a confirmation inbox, a design tool, rule-based linking.
- **Tech:** Go + Bubble Tea v2. Both gh-dash and slk list Bubble Tea v2 in their `go.mod`. gh-dash is a good reference to read: https://github.com/dlvhdr/gh-dash
- **SQLite driver:** `modernc.org/sqlite`. It is pure Go, so it needs no cgo. Libraries are added when code first imports them.

**Why "pull only", never "push":** From 11-01 to 12-04 you ran `com.chang.review-queue`. It generated review notes in bulk every day. Your words: the notes "pile up and nobody reads them". You uninstalled it on 12-04. So thema shows data only when you open it, and keeps the data small.

## Data model (SQLite)

- **topics:** `id`, `name`, `description`, `created_at`, `archived_at`, `last_updated_at`, `status` (a fixed value, set by `thema status`)
- **items:** `id`, `topic_id`, `source` (slack/github/notion/jira/code), `url` (unique), `description`, `last_updated_at`, `status` (a fixed value, by source)

**Statuses are fixed values. The tool rejects anything else.**
- **Topic:** `todo`, `in-progress`, `waiting`, `done`
- **Item, github:** `draft`, `open`, `approved`, `merged`, `closed`
- **Item, jira:** `todo`, `in-progress`, `done`, `closed`
- **Item, slack:** `open`, `resolved`
- **Item, notion:** `todo`, `in-progress`, `done`
- **Item, code:** `open`, `done`
- An item or topic with no status shows `-`. Only the github values come from you. The rest are my guesses. They live in one table in `cli.go`.

**Rules:**
- The agent reads the item status from the source, the same way it reads `last_updated_at`. The tool only checks that the value is allowed for the source.
- The agent reads `last_updated_at` from the source (last reply time of a Slack thread, `updatedAt` of a PR). The tool makes no judgment. It only stores the time and sorts items by it.

## CLI (names are proposals)

- `thema add <name> [-d description]`: create a topic
- `thema ls [--json]`
- `thema show <topic> [--json]`: for the agent. Returns the description, last update time, existing items and the status.
- `thema item put <topic> --url U --source S --description D --updated TS [--status X]`: insert or update by URL. On update, an empty `--status` keeps the old value.
- `thema status <topic> <status>`: replace the topic status and set the last update time
- `thema edit <topic> [-n name] [-d description]`: change the name or the description. A rename keeps the items. An empty `-d` clears the description. At least one flag is required.
- `thema archive <topic>`: hide a topic from `ls`
- `thema unarchive <topic>`: show an archived topic again
- `thema delete topic <name>`, `thema delete item <url>`: remove for good. Deleting a topic also deletes its items. The agent can add a deleted item again.
- No arguments: open the TUI

Every command supports `--json`.

## TUI

- **Overview:** One row per topic. Shows the name, the status, the last status time and the description, like `thema ls`. A header names the columns. It opens with every topic folded.
- **Expanded:** Shows the item list (newest update first). Each item shows its status, time, source and description.
- **Colors:** A dot in front of each status follows the status. Green: approved, merged, done, resolved. Yellow: open, in-progress. Magenta: waiting. Blue: todo, draft. Red: closed. Grey: no status. It uses the 16 colors of the terminal theme. The selected row is shown in reverse video, without colors.
- **Keys:** up/down or `j`/`k` move. Space or enter folds and unfolds. `a` shows or hides archived topics. `r` reads the data again. The cursor stays on its item, or on its topic if the item is gone. They are grey and marked `[archived]`. `o` opens the selected item in the browser, for http and https links only. `q` quits.
- **Read only:** the TUI changes no data. Add, edit, status, archive and delete are CLI commands only.
- **Open it:** run `thema` with no command in a terminal. Without a terminal it prints the usage text.

## Phases

**Phase 0: Setup**
- Install Go and `golangci-lint`. Create `go.mod` and pin the Go version.
- Add a `Makefile` with `build`, `test` and `lint`.
- Lint with `gofmt` and `golangci-lint`. `golangci-lint` already includes `go vet`.
- Add a `.gitignore` for the built binary.
- Add one GitHub Actions workflow that runs build, test and lint on each push.
- Exit check: `make build test lint` passes on an empty `thema` binary, and CI is green.

**Phase 1: Skeleton**
- Go project, SQLite, schema, `add`, `ls`, `show`, `item put`, `status`. All support `--json`.
- Exit check: you can create a topic by hand, attach items, write a status and read it back.

**Phase 2: Archive and delete**
- `archive` and `delete`, plus unit tests.
- Exit check: tests cover "a deleted item can be added again" and "deleting a topic deletes its items".

**Phase 3: TUI**
- Overview, fold and unfold, keys.
- Exit check: you open it with real data and can read it clearly on one screen.

**Phase 4: Connect Claude**
- Write usage notes for Claude (a skill or a CLAUDE.md snippet). Claude reads `thema show --json`, searches Slack, Notion and code for activity since the last update, writes with `item put`, and ends with `status`.
- Use it on one real topic for a week.
- Exit check: Claude pushes a Slack thread into a topic, and you see it in the TUI.

## Success and stop criteria

- **Success:** For two weeks, you open it first thing on every workday. Nothing piles up unread.
- **Stop:** If you skip it on 3 or more days in a week, stop and rethink. This is the same failure mode as review-queue.

## Open risks

- **The agent sets the statuses.** A wrong one will mislead you. A topic status should trace back to item links. Check this in phase 4.
- **How long "update all topics" takes, and what it costs, is untested.** Phase 4 starts with one topic at a time.
- **The topic count is an assumption: 8 to 15.**
- **Undecided: whether the overview gets a "needs me" marker** (review requested, someone waiting for a reply).
- **Slack access uses your existing Slack MCP inside an interactive session. Not verified on its own.** Check company policy on sending chat content to an LLM. That is your call. I did not check it.
