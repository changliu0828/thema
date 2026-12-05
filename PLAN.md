# thema — Plan

## Goal

A local terminal tool (TUI + CLI). It shows several concurrent pieces of work as "topics" on one screen. It also shows what changed since you last looked.

**Problem:** Related information is scattered across Slack, GitHub PRs, Notion, Jira and code. There are many PRs to review. You cannot see the latest status or progress of each piece of work.

**Name:** `thema`. A Greek root. It is the shared source of "theme", the German "Thema" and the Japanese テーマ.

## Decisions made

- **No AI inside the tool.** AI stays outside. You open a Claude session and say "update topic xxx". Claude writes through the CLI.
- **It works only when you open it.** No daemon, no notifications, no status bar. You open it first thing after you start work.
- **The unit is a topic, not a PR or a thread.** A PR that is not attached to a topic does not appear in the overview.
- **The agent adds new items automatically. There is no confirmation step.** You review them yourself and drop the wrong ones.
- **`[new]` is a marker only. No counts.**
- **You mark things read by hand, with a key.**
- **Foldable.** One row per topic. Expand a row to see its history.
- **Not building:** an "unassigned PRs" queue, greying out stale topics, a confirmation inbox, a design tool, rule-based linking.
- **Tech:** Go + Bubble Tea v2. Both gh-dash and slk list Bubble Tea v2 in their `go.mod`. gh-dash is a good reference to read: https://github.com/dlvhdr/gh-dash

**Why "pull only", never "push":** From 11-01 to 12-04 you ran `com.chang.review-queue`. It generated review notes in bulk every day. Your words: the notes "pile up and nobody reads them". You uninstalled it on 12-04. So thema shows data only when you open it, and keeps the data small.

## Data model (SQLite)

- **topics:** `id`, `name`, `description`, `created_at`, `archived_at`, `last_seen_at`, `last_updated_at`
- **items:** `id`, `topic_id`, `source` (slack/github/notion/jira/code), `url` (unique), `title`, `last_activity_at`, `added_by` (agent/user), `why` (one line from the agent on why it belongs), `unreviewed`, `dropped`
- **updates:** `id`, `topic_id`, `at`, `status` (one-line status), `by`. Append only. Never overwritten.

**Rules:**
- An item shows `[new]` when its `last_activity_at` is later than the topic's `last_seen_at`.
- The agent reads `last_activity_at` from the source (last reply time of a Slack thread, `updatedAt` of a PR). The tool makes no judgment. It only compares timestamps.
- A dropped item is flagged `dropped`, not deleted. If the agent pushes the same URL again, the tool skips it.
- History is the timeline of `updates`.

## CLI (names are proposals)

- `thema add <name> [-d description]`: create a topic
- `thema ls [--json]`
- `thema show <topic> [--json]`: for the agent. Returns the description, last update time, existing items, dropped URLs and the last status.
- `thema item put <topic> --url U --source S --title T --activity TS [--why W]`: insert or update by URL. Dropped URLs are skipped.
- `thema status <topic> "one-line status"`: append an update
- `thema read <topic>` or `--all`: mark as read
- `thema drop <url|id>`, `thema archive <topic>`
- No arguments: open the TUI

Every command supports `--json`.

## TUI

- **Overview:** One row per topic. Shows the name, the one-line status (written by the agent, with its time), the `[new]` marker and the last update time.
- **Expanded:** Shows the `updates` timeline (newest first) and the item list. Items carry `[new]` and an "added by agent" marker.
- **Keys:** space or enter folds and unfolds. `r` marks the current topic read. `R` marks all read. `x` drops an item. `d` archives a topic. `o` opens a link. `q` quits.

## Phases

**Phase 0: Setup**
- Install Go. Create `go.mod` and pin the Go version. Go is not installed on this machine yet.
- Pick and pin the libraries: Bubble Tea v2, Bubbles, Lip Gloss and a SQLite driver. Check the SQLite driver before you pick it.
- Add a `Makefile` with `build`, `test` and `lint`.
- Lint with `gofmt`, `go vet` and `golangci-lint`. `golangci-lint` is not installed yet.
- Add a `.gitignore` for the built binary.
- Add one GitHub Actions workflow that runs build, test and lint on each push.
- Exit check: `make build test lint` passes on an empty `thema` binary, and CI is green.

**Phase 1: Skeleton**
- Go project, SQLite, schema, `add`, `ls`, `show`, `item put`, `status`. All support `--json`.
- Exit check: you can create a topic by hand, attach items, write a status and read it back.

**Phase 2: `[new]` logic**
- `read`, `drop`, `archive`, plus unit tests for `[new]` and `dropped`.
- Exit check: tests cover "a dropped item is not added again" and "`[new]` disappears after marking read".

**Phase 3: TUI**
- Overview, fold and unfold, keys.
- Exit check: you open it with real data and can read it clearly on one screen.

**Phase 4: Connect Claude**
- Write usage notes for Claude (a skill or a CLAUDE.md snippet). Claude reads `thema show --json`, searches Slack, Notion and code for activity since the last update, writes with `item put` and `--why`, and ends with `status`.
- Use it on one real topic for a week.
- Exit check: Claude pushes a Slack thread into a topic, and you see `[new]` in the TUI.

## Success and stop criteria

- **Success:** For two weeks, you open it first thing on every workday. Nothing piles up unread.
- **Stop:** If you skip it on 3 or more days in a week, stop and rethink. This is the same failure mode as review-queue.

## Open risks

- **The one-line status is written by the agent.** A wrong one will mislead you. Every status must trace back to item links. Check this in phase 4.
- **How long "update all topics" takes, and what it costs, is untested.** Phase 4 starts with one topic at a time.
- **The topic count is an assumption: 8 to 15.**
- **Undecided: whether the overview gets a "needs me" marker** (review requested, someone waiting for a reply).
- **When the "added by agent" marker clears is my assumption: when you press `r`.** Not confirmed with you.
- **Slack access uses your existing Slack MCP inside an interactive session. Not verified on its own.** Check company policy on sending chat content to an LLM. That is your call. I did not check it.
- **The Go SQLite driver is not chosen or verified.** Phase 0 chooses and checks it.
