# thema

thema groups scattered work into topics and shows them on one screen.

A piece of work is spread across Slack threads, GitHub PRs, Jira issues, Notion pages and code. thema keeps one row per topic. Each topic holds links to those items, with their status, last update time and due date.

thema has no AI and no network access. It only stores and shows what you, or an agent, write through the CLI. A common setup: ask an AI agent to read your Slack, GitHub and Jira, then write the changes with `thema item put` and `thema status`.

![Topics with one topic unfolded](docs/overview.png)

![Setting the status of an item](docs/status.png)

## Install

With Homebrew, on macOS or Linux:

```sh
brew install --cask changliu0828/tap/thema
```

Or download a binary from [Releases](https://github.com/changliu0828/thema/releases), unpack it and put `thema` on your `PATH`.

Or build it with Go 1.27.4 or later:

```sh
go install github.com/changliu0828/thema@latest
```

## Use

```sh
thema add launch-v2 -d "Ship the v2 launch" --due 2026-12-20
thema item put launch-v2 \
  --url https://github.com/acme/app/pull/42 \
  --source github \
  --description "Add the v2 flag" \
  --updated 2026-12-05T10:00:00Z \
  --status open
thema status launch-v2 in-progress
thema          # open the TUI
```

Run `thema help` for every command and flag. Every command accepts `--json`.

## TUI

| Key | Action |
| --- | --- |
| `↑` `↓` / `k` `j` | move |
| `space` / `enter` | fold or unfold a topic |
| `s` | set the status of the topic or item under the cursor |
| `o` | open the item in the browser |
| `a` | show or hide archived topics |
| `r` | reload |
| `q` | quit |

The TUI changes only statuses. Add, edit and delete are CLI commands.

To archive a topic, set its status to `archived`. To restore it, set another status.

## Statuses

Statuses are fixed values. thema rejects anything else.

| Kind | Statuses |
| --- | --- |
| topic | todo, in-progress, waiting, done, archived |
| github | draft, open, approved, merged, closed |
| jira | todo, in-progress, done, closed |
| slack | open, resolved |
| notion | todo, in-progress, done |
| code | open, done |

## Data

thema keeps one SQLite file. It uses the first path that applies:

1. `$THEMA_DB`
2. `$XDG_DATA_HOME/thema/thema.db`
3. `~/.local/share/thema/thema.db`

## Build

```sh
make build test lint
```

## License

MIT
