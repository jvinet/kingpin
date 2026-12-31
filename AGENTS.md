# AGENTS.md - kingpin

Guidance for AI coding agents (Claude Code, Cursor, Copilot, Codex, OpenCode, …) working in this repository. This is the **cross-tool single source of truth** — `CLAUDE.md` imports it.

## Project Overview

kingpin is a harness of harnesses: a CLI that runs a coding workflow in which any model can fill any role. A run binds three roles to profiles, each a harness plus a model and an effort:

- the **lead** plans, asks a person what it cannot decide, briefs the sidekick, judges what comes back, and decides when the work is done;
- the **sidekick** (optional) explores, implements and tests what a brief asks for;
- the **reviewer** reviews the pull request, in a fresh session every round; after a person reopens a run that ended ready, each review covers the change since that verdict.

It runs `claude`, `pi` and `hax` as headless workers, one process per turn. `kingpin ship` takes an issue, on GitHub or written locally, to a branch, a PR, the PR's checks and review rounds, and stops when a review finds the PR ready to merge, for a person to merge, which `:merge` in the full-screen view does. When origin is not on GitHub, `ship` runs with no pull request, pushing the branch and keeping the description and comments in the run directory. With no origin, `ship` pushes nothing: the branch stays in the repository, and `:merge` moves the local base branch to a merge commit. `kingpin review` takes an existing PR through the same rounds, or a branch in a repository where a run opens no pull request: origin's branch in a `branch` run, a local one in a `local` run.

**Module**: `github.com/jvinet/kingpin`
**Go version**: 1.27.4
**Design**: [`docs/design/architecture.md`](docs/design/architecture.md) is the source of truth for how kingpin behaves. Read the section that covers a change before you make it.

## Quick Reference

```bash
# Build
make build           # dist/kingpin
make install         # into ~/.local/bin; INSTALL_DIR=<dir> to change it
make clean

# Test: unit, loop and end-to-end tests, with fake harnesses and a fake gh. No network, no model calls.
make test            # race detector; COUNT=n runs each test n times
go test -run TestShipALocalIssueToReady -v ./cmd/kingpin/    # one whole run through the real CLI

# Lint and format
make lint            # golangci-lint, config in .golangci.yml; must report 0 issues
make vet             # go vet, on the conformance suite too
make fmt             # rewrites files
make pre-commit      # every hook, on every tracked file
make tidy            # go mod tidy
make sync            # set .tool-versions' golang pin from go.mod

# The pre-PR gate: build, vet, lint, and the race tests 3 times. It changes no source file.
make check

# Conformance: each adapter against its real harness. It spends model calls.
make conformance     # KINGPIN_CONFORMANCE='<harness:model> …' to choose the profiles
```

`make` on its own lists the targets. The conformance suite runs with `-count=1`: Go's test cache would otherwise answer a second run with the first run's pass, without calling a harness.

A run's files live under `$XDG_STATE_HOME/kingpin/runs/` (`$KINGPIN_STATE_DIR` overrides), as the design doc describes under *The run directory*. The config is `~/.config/kingpin/config.yaml` (`$KINGPIN_CONFIG` overrides). The README's *Configuration* section is its reference, for every key, value and default; a change to any of them updates that section in the same commit.

## Project Structure

- `cmd/kingpin/` — the CLI. `main.go`: dispatch, flag parsing and the refusal inside a worker. `help.go`: the help pages. `publish.go`: choosing how a run publishes. `loop.go`: `ship`, `review` and `resume`, and `drive`, which runs a loop under the full-screen view (`driveView`) or the console (`driveConsole`). `commands.go`: `status`, `watch`, `steer`, `answer` and `cancel`. `prune.go`: `prune`. `answers.go`: the answers file. `fakes_test.go`: the test binary as a fake `claude`, `gh`, `ssh` and `git`.
- `internal/harness/` — the only code that knows a harness's flags and stream format. `Open(Spec)` returns a `Session`. There is one adapter per harness (`claude.go`, `pi.go`, `hax.go`), the stop procedure (`session.go`, `proc_linux.go`, `proc_other.go`) and version checks (`version.go`). `testdata/` holds the recorded streams, and `conformance_test.go` the conformance suite.
- `internal/flow/` — the loop: each step, each status and what follows it, delegation, the wait for checks, the checks of the base branch's `.kingpin.yaml` (`localchecks.go`), a conflict with the base branch (`conflict.go`), the full_reviews rule (`fullreviews.go`), every push and PR comment, recovery after a crash, reopening a run that ended ready (`reopen.go`), what a review after a reopen covers and which of its findings block (`afterreopen.go`), a person's dismissal of findings the lead rejected in a fix that made no commit, and the rule for a finding that re-lists a dismissed finding after a reopen (`dismiss.go`), and `merge.go` merges a run's PR, or the branch of a run with no PR, when a person asks. `fake_test.go` holds the fake sessions, git and GitHub that the loop tests use.
- `internal/run/` — the run directory: `run.json`, `sessions.json`, `events.jsonl`, `turns/`, `rounds/`, `checks/`, `questions/`, `inbox/` and `loop.lock`; and deleting a run (`delete.go`), whose code goes in `retired-codes`, beside the run directories.
- `internal/status/` — reads and validates the fenced JSON status that ends every reply.
- `internal/review/` — the review contract: the reviewer's prompt, the review guide, the coverage check, findings, the verdict and the review comment.
- `internal/profile/` — the config: profiles, role bindings, limits and prompt sets. The built-in prompt sets are under `prompts/` (`default`, `strong-lead`, `weak-lead`), embedded in the binary.
- `internal/repoconf/` — the repository's own `.kingpin.yaml`: the checks kingpin runs on each commit it publishes, decoded strictly (`Parse`).
- `internal/checkrun/` — runs one check from `.kingpin.yaml`: `sh -c` in the worktree, in a process group of its own, its output in a log, stopped by `harness.Stop` at its timeout or when its context ends, and failed when `git status --porcelain` differs after it (`Run`); the end of its log for a prompt (`Tail`).
- `internal/console/` — the `--plain` console of `ship`, `review` and `resume`, and the one-line event renderer that `watch` and the view use too (`render.go`, with its colors in `color.go`).
- `internal/tui/` — the full-screen view, on tuikit and Bubble Tea. `tui.go`: what other goroutines call (`Run`, `Sink`, `Takeover`, `Interrupt`, `LoopDone`). `app.go`: the model, its keys, its `:` commands and the input line's modes. `timeline.go`: the events, filed by step, round and brief. `nav.go` and `log.go`: the timeline and events panes. `view.go`: the header, the frames, the help and `Keys`. `detail.go`: an event's, a turn's or a review's whole text, with its Markdown laid out and its code colored. `page.go`: the question page, where the lead's questions are answered. `feed.go`: reads `events.jsonl`. `theme.go`: Hangman's palette, and the styles Markdown is drawn in. `fixture_test.go` writes the run directories the tests read, and `program_test.go` runs the view as a Bubble Tea program on pipes.
- `internal/highlight/` — colors code for the view's whole texts: bash from the syntax tree of `mvdan.cc/sh`, python and SQL by hand-written lexers, and the scripts a shell command hands python, psql or a shell. A port of Hangman's `internal/highlight`, so code reads the same in both.
- `internal/markdown/` — lays Markdown out in lines for a width, as [mdterm](https://github.com/bahdotsh/mdterm) does: headings, lists, quotes, inline code, links, and code blocks and tables in rounded boxes. It parses with goldmark, colors a code block with `internal/highlight`, and gives each span a role that the view turns into a color.
- `internal/printable/` — makes text from outside safe to draw or quote: each control character shows as its Unicode picture (`Text`, `Line`).
- `internal/git/` — the git operations kingpin does itself:
  - the worktree and branch;
  - every push;
  - checks on what agents committed;
  - the change since a ready verdict;
  - the `git blame` the full_reviews and reopen rules read;
  - the base branch's `REVIEW.md` (`FileAt`), and what kind of entry a commit has at a path (`EntryAt`);
  - for a run with no pull request, origin's URLs and HEAD, the changed files, `merge-tree`, `commit-tree` and the push of a merge commit;
  - for a run with no remote, the fast-forward of the checkout that has the base branch (`MergeFFOnly`), `git branch -f` to ask whether a worktree uses a branch (`ForceBranch`, `WorktreeInUse`), `update-ref` with the old value (`UpdateRef`), and the repository's remotes (`Remotes`).
- `internal/github/` — GitHub through the `gh` CLI: the issue, the PR, its changed files, comments and checks, its merge, and a workflow run's attempt and running its failed jobs again (`actions.go`); `host.go` reads a remote's host (an ssh host resolved with `ssh -G`, as gh does) and whether gh has an account for it.
- `internal/notify/` — the config's notify command, which tells a terminal such as Pigeon what a run is doing: one word per change, its data in `KINGPIN_*` variables, run in a process group of its own with no terminal, and killed after 5s. The loop sends through `Deps.Notify`; `cmd/kingpin` sends `exit` as the process exits.
- `docs/design/architecture.md` — the design.

## Architecture

The design doc has the detail. These are the parts that a change most often has to respect.

- **One process per turn.** A run has at most one worker at a time. The loop starts it (`claude -p --output-format stream-json …`, `pi -p --mode json …`, `hax --json …`), writes the prompt to its stdin and reads its event stream until it exits. Each harness keeps its own sessions. kingpin keeps only their IDs, and resumes them on every later turn.
- **Statuses.** Every reply ends with one fenced JSON block, which decides what comes next. The lead ends a turn with `ready` (clarify), `done` (implement) or `fixed` (a fix), or with `questions` or `delegate` at any step. A `fixed` can carry a corrected summary and requirement map: the lead cannot edit the PR's description, so kingpin writes it again with them. In implement, kingpin asks for the brief of each piece the plan gives the sidekick, and the lead answers with `delegate`, or with `keep` and why; `done` is sent back while such a piece is open. A `done` reports the lead's own Paths pass: the number of code paths, and each one with no test that fails when it is broken, with the lead's reason. kingpin sends back a `done` without that report, and shows the person what the pass found, as a warning when a path is left untested. A brief is the reply's text, and the sidekick never sees the block, so a `delegate` whose block holds a field other than `status` and `pieces` is sent back. The sidekick ends with `done`, `blocked` or `failed`, and the reviewer with `reviewed`. A reply with no valid status gets one correction turn. A second invalid reply stops the run, and `kingpin resume` allows one more correction.
- **The steps.** `setup` → `clarify` → `implement` → `publish` → `checks` → (`check-fix` → `checks`)* → `review` → `fix` → back to `checks`. kingpin itself computes the verdict from the review's findings, the checks and GitHub's word on whether the PR merges: no finding blocks, every check passed or skipped, and no conflict with the base branch. With `review_during_checks` (off by default), a review starts while GitHub's checks still run, unless one has failed or it is the last round, and its verdict waits for them. After `--full-reviews` rounds (default 2), a finding at or above the gate does not block when the reviewer marked it `missing_test`, it re-lists no earlier finding, and `git blame` shows every line it names unchanged since the commit the previous round's review read. kingpin records that, and the commit each review read, in the round's `findings.json`, and blocks when it cannot tell. A conflict, found before the checks or at the verdict, sends the lead to merge the base branch in (`internal/flow/conflict.go`); kingpin fetches it first, since GitHub's `baseRefOid` lags the branch, and checks that the merge commit holds it. The run ends on a ready verdict. It stops at `--max-rounds`, on a fix of a review's findings that pushed nothing (unless it fixed a finding in the PR's description), on a second invalid reply, on checks that still fail, or a conflict still there, after `--max-check-fixes`, on checks still pending at `--checks-wait` after a review with no blocking finding, on a review that changed the worktree, and after `--max-tasks` delegations. A check fix that pushes nothing has kingpin run the rejected checks again, and stops only when it cannot. After a stop, `kingpin resume`, or `:resume [rounds]` in the view, goes on: after the stop at `--max-rounds`, only with a higher `--max-rounds`, which the stop names. After a fix of findings that pushed nothing, `kingpin resume --dismiss <findings|all>`, or `:dismiss` in the view, accepts the lead's rejections. After a ready verdict, `kingpin resume --fix <findings|none> [--message <request>]`, or `:fix` in the view, reopens the run: the lead fixes the findings that did not block that a person picked from the last review, does what the person asked (the item `request`), and merges the base branch in when the PR now conflicts with it (the item `conflict`), and a review of the fix follows. In a run with no PR, a reopen reads origin's branch, or the local branch with no fetch in a run with no remote, and `merge-tree` decides the conflict. kingpin records the ready review in `run.json` as `reopened`, so every review after it covers only the change since that commit; a finding on older code does not block unless it ranks high or re-lists an earlier finding, and a finding that re-lists one a person dismissed does not block at all; `findings.json` records what the review covered (`change`) and each finding's `older` and `exempt_reopen`. A reopen with none of the three is refused. `:merge` in the view merges the PR instead, after asking, and only while its head is the commit the last review read and it does not conflict; in a run with no PR, it pushes a merge commit that kingpin makes, and with no remote it moves the local base branch to it.
- **No daemon.** A run is a directory. Only the loop, the process that holds `loop.lock`, writes `run.json`, `sessions.json` and `events.jsonl`. Every other command reads them and writes only to `inbox/`, by renaming a finished file into place. The loop polls the inbox every second, and the view or the console wakes it at once.
- **Crash-safe.** Before each step and each turn, the loop records in `run.json` where it is, so `kingpin resume` can continue after a loop that was killed, and does nothing twice. A finished reply is read back from `turns/<n>/`, not asked for again. Every push is idempotent, so pushing a commit that is already on origin again changes nothing. An open PR is looked up by its branch before a new one is opened, and every PR comment carries a marker that is looked for before posting. `TestKillAtEveryPoint` kills the loop at each of these points and resumes it.

## Rules that do not bend

The design requires these. A change that breaks one is wrong, even when every test passes.

- **Claude-plan models run only through the unmodified `claude` binary.** Never use `--bare`, which reads only an API key; the claude adapter refuses it in a profile's args. kingpin never reads, stores or forwards Claude credentials, and never calls Anthropic's API itself.
- **Any model in any role.** No code outside `internal/harness` may depend on which harness or model fills a role.
- **kingpin does the outward actions itself:** the worktree, every push, the PR and every PR comment. It never merges on its own: only a person's `:merge` in the view, after a ready verdict and a confirmation, merges, and only the commit the last review read, never past the base branch's rules (`--admin`) or later (`--auto`). The fixed part of every prompt tells a worker so, and tells it that this replaces any repository or user instruction to do those things, merging included: no worker merges. A run without a pull request runs no `gh`.
- **A worker cannot run kingpin.** The loop sets `$KINGPIN_RUN` and `$KINGPIN_ROLE` in every worker's environment. Every command except `help` and `version` refuses to run while `$KINGPIN_ROLE` is set, and tells the worker to end its turn with a status instead.
- **A stopped turn or check leaves no process behind.** A harness runs its shell commands in a session of their own, so a signal to the harness's process group does not reach them. `harness.Stop` lists the harness's descendants first, sends the harness SIGTERM, and after the grace period (10s) SIGKILLs the harness and every listed process still alive. It never uses SIGINT: pi dies of it at once and leaves its command running. `proc_linux.go` reads `/proc`. `proc_other.go` uses `ps`; it builds for macOS, but nobody has run it there yet. A check from a repository's `.kingpin.yaml` runs in a process group of its own and is stopped by the same procedure (`checkrun.Run`), at its timeout and when its context ends, with the same grace.

## Testing

- **Fakes by `argv[0]`.** In `cmd/kingpin`, `TestMain` runs the test binary as `claude`, `gh`, `notify`, `ssh` or `git` when it is started under one of those names; the fake `git` refuses `merge-tree --write-tree`, answers `version`, and forwards anything else to the real git in `$FAKE_REAL_GIT`. The fake `ssh` answers only `ssh -G -- <host>`, so no test reads the developer's ssh config. `newEnv` puts symlinks to the others on `PATH`, next to a bare origin and a clone of it. The end-to-end tests run the real CLI, the real loop and real git, with no network and no model calls. The fakes keep their state in files under `$FAKE_STATE`. Under `-race`, a process that exits with status 0 first sleeps 1s for the race detector, so this `TestMain` and the one in `internal/harness` set `GORACE=atexit_sleep_ms=0` for the fakes they start: those sleeps would otherwise be nearly all of this package's test time.
- **The loop runs in `testing/synctest` bubbles** on fake in-process sessions (`internal/flow/fake_test.go`), so the waits for checks and a stop's grace period take no real time. I/O on a subprocess's pipes never blocks durably, so the adapter tests run outside a bubble.
- **Recorded streams.** A fixture in `internal/harness/testdata/` is named `<harness>-<version>-<case>.jsonl` and holds a harness's stdout from a real run. Its exit status and stderr are in the matching `.meta.json`. The tests replay each fixture through its parser. `RecordedVersions` in `version.go` lists the versions with fixtures, and `TestRecordedVersionsMatchFixtures` keeps that list and the files in step. A run on a version with no fixtures prints a warning. When a harness updates, record the new version's streams and run the conformance suite before you add the version to the list. Pre-commit's whitespace hooks skip `testdata/`, so the fixtures stay exactly as the harness wrote them.
- **The conformance suite** (`-tags conformance`) runs each adapter against its real harness. It checks that:
  - a session is created, and resumes with its context;
  - a resume with an unknown session fails, and does not start an empty session;
  - a status validates, or is corrected once;
  - usage events arrive, and a resumed turn's cost is the turn's own, not the session's (claude reports the session's running total);
  - the shell sees `$KINGPIN_RUN` and `$KINGPIN_ROLE`;
  - a turn stopped during a shell command leaves no process, and the session resumes;
  - a failed model call is a failure, whatever the exit status.

  "Any model in any role" holds only while every adapter passes. It last passed on 2026-12-15 for claude, 2.1.347 with `haiku`, and on 2026-12-08 for the others: pi 1.8.0 with `opencode/deepseek-v4.1-flash`, and hax v0.7.0-8-g059d3ab with `deepseek-v4.1-flash` and `--provider=opencode-zen`, each 8 of 8.
- **A test is evidence only if it fails when the behavior is wrong** (see the workspace AGENTS.md). Break the line a new test covers and check that the test goes red. A concurrency test must go red every time against the unfixed code.

## The console and x/term

Three facts about the terminal. Each one was measured, and each one broke the console once:

- **Never call `(*os.File).Fd()` on the tty.** It puts the descriptor in blocking mode, and read deadlines then have no effect. Get the descriptor through `SyscallConn().Control`, as `console.fd()` does.
- **In x/term v0.48.0, `ReadLine` returns `io.EOF` on Ctrl-C (0x03) or Ctrl-D (0x04) and leaves the byte unread.** Every later call then returns `io.EOF` again, in a tight loop. The console's tty reader removes both bytes before x/term reads them, and handles Ctrl-C itself.
- **A takeover gives the terminal to the harness.** The console's reader stops with `SetReadDeadline(time.Now())`, and starts again when the harness exits. Without the deadline, kingpin keeps reading the terminal during the takeover, and some of the person's keystrokes never reach the harness.

The console opens `/dev/tty` itself, in raw mode. When stdin and stdout are not both terminals, it falls back to plain line input.

The console and `kingpin watch --plain` color their lines on a terminal, and the view's rows use the same styles, in Hangman's palette (`internal/tui/theme.go`). Each role has a color, each kind of event a style, and the words kingpin writes in a line have styles of their own: a step, a turn and how it ended, a round or a brief, the tool, a verdict, the checks' counts and how a check ended. A worker's own words are never marked. A person's are painted whole in `StylePerson`, under `person` in the role column: bold in the 16 colors, pink on a background of its own in the view (`colorPersonBg`). `console.Who` and `console.TagStyle` decide a row's who and its tag's style, so the view and the console cannot disagree. The styles are tables at the top of `internal/console/color.go`, in the terminal's 16 colors. `styled` in `cmd/kingpin` decides whether a line is colored, by the rule that makes the help's headings bold, and `Render` takes the decision as its `color` argument. A style changes no character of a line, so its width and truncation are the same either way, and a pipe and the tests get the plain lines. `kingpin status` colors by the same rule, and by one rule of its own: a key is dim, a value plain, and only a run's state is colored (green all is well, yellow it needs a person, red it ended not ready). It lays its columns out with `grid` (`cmd/kingpin/grid.go`) rather than `text/tabwriter`, which counts a style's bytes as width; off a terminal, its output is tabwriter's to the byte. On a terminal, `grid` wraps a long value within its own column, and a command with ` \` at each break, so that it still pastes.

## The full-screen view and Bubble Tea

The view's rule is that the screen is exactly the terminal's size, in every state: a row too many scrolls the header off, and a row too wide wraps. `TestTheScreenIsTheTerminalsSize` checks every row of every screen at nine sizes, after a resize. These facts were each measured, and each one broke that rule or the view once:

- **tuikit v0.0.26's `WrapText` measures bytes, not cells.** The status bar wraps a flash that has multibyte characters (`·`, `…`) early, onto a second row. `statusRow` cuts the flash to the row in bytes before tuikit sees it.
- **bubbles v2.2.1's `textinput.SetWidth` does not scroll the text.** After a resize, the end of a long line and the cursor can be out of view. `inputLine.setWidth` sets the cursor again, which scrolls it.
- **tuikit's shortcut grid keeps an empty column for views** when it is given none, so the header passes it two columns of its own. tuikit lowercases a breadcrumb and removes its spaces, so crumbs are written with hyphens (`turn-3`).
- **With its own signal handler, Bubble Tea turns a SIGINT into an `InterruptMsg` that its event loop handles itself:** `Run` returns `ErrInterrupted`, and `Update` never sees it. The foreground view turns the handler off (`tea.WithoutSignalHandler`), and `driveView` decides what each signal does.
- **`tea.Exec` blocks the event loop while the command runs.** A message sent meanwhile is handled after the command exits. So a SIGINT during a takeover must be dropped when it arrives (`Interrupt` checks `handing`): one queued until the session exits would stop the next turn.
- **A program killed through its context races with its own input reader.** In Bubble Tea v2.1.1, a canceled `tea.WithContext` shuts down without waiting for the reader, and closes its epoll file while ultraviolet's read goroutine still polls it; `-race` reports it. The program tests end the program with a quit message instead. kingpin kills the view's program only on SIGTERM or SIGHUP, as it exits.
- **Under `$NO_COLOR`, Bubble Tea's profile is ASCII: it drops colors and keeps attributes.** The view learns the profile from `tea.ColorProfileMsg` and marks the cursor's row with reverse video or an underline (`markCursor`). With `$TERM` dumb or unset, the profile styles nothing, so `canView` sends kingpin to the console.

No `*tea.Program` is kept. Other goroutines reach the model through `a.msgs`, which a `listen` command reads, and every call selects on `finished`, so nothing blocks once the view has gone.

## Help pages

`kingpin help` lists the commands, and `kingpin help <command>` (the same as `kingpin <command> --help`) prints a command's page. The pages are rendered in `cmd/kingpin/help.go`, but a flag's description is the usage string it is defined with, in its command's flag set, so the page cannot drift from the flag:

- A new flag goes in a group of its command's `pages` entry, and a value flag needs an entry in `placeholders`. A flag in no group is shown under "Other flags", and `TestCommandPages` fails on that, and on a group that names a flag the command does not have.
- Write a description as a short phrase that starts with a capital letter. Give the default in it when the default comes from the config ("Stop after n reviews (default 3)"); a flag's own non-zero default is added for you.
- Pages wrap at 80 columns (`helpWidth`), and the tests fail on a wider line. Shorten a description rather than letting it wrap to a line or two of its own.
- Help goes to standard output with exit 0. A usage error is two lines on standard error, the error and a pointer to `kingpin help <command>`, with exit 2 (`usageError`).
- Headings are bold only on a terminal, and not when `$NO_COLOR` is set or `$TERM` is `dumb` (`styled`, which decides the console's colors too).
- The console's keys and slash commands are `console.Inputs`, which both the console's `/help` and the pages of `ship`, `review` and `resume` print.
- The view's keys are `tui.Keys`, which the pages of `ship`, `review`, `resume` and `watch` print under "In the full-screen view". `TestCommandPages` checks that they are there, and `TestHelpKeysWork` in `internal/tui` that every key the view's own help lists does what it says. A key that the help lists in two sections, as `<h>/<l>` folds in the timeline and scrolls in the events, has a check for each, named with the section's title (`LOG <h>/<l>`).

## Code Conventions

- `gofmt`, and `golangci-lint` v2.15.0 with `.golangci.yml`: errcheck, govet, staticcheck, unused, revive, gocritic, misspell (US spelling) and others. It must report 0 issues.
- Pre-commit runs on every commit (`pre-commit install` once per clone): hygiene hooks, `go mod tidy`, golangci-lint, the Go version check (`go.mod` and `.tool-versions` must agree), gitleaks and yamllint.
- Use the standard library first. The direct dependencies are `golang.org/x/term` (the console), `go.yaml.in/yaml/v3` (the config), and for the full-screen view, `github.com/blairham/tuikit`, the toolkit Hangman uses, with the Charm libraries it is built on (`charm.land/bubbletea/v2`, `lipgloss/v2` and `bubbles/v2`, `github.com/charmbracelet/x/ansi` and `colorprofile`), `mvdan.cc/sh/v3`, the bash parser the view colors a shell command by, and `github.com/yuin/goldmark`, the CommonMark and GFM parser it lays Markdown out by. A new one needs a reason in the PR.
- A person reads kingpin's errors in a terminal, often in the middle of a run. An error says what failed and what to do next.
- Tests are deterministic: wait for a state, never for an interval.
- Code, comments and messages use American English.
- Commit messages use conventional commits, one logical change per commit, with no AI co-author trailer.

## Documentation

See [`docs/README.md`](docs/README.md) for the docs layout. Today that is `docs/design/`, where [`architecture.md`](docs/design/architecture.md) covers all of kingpin: roles and profiles, the harnesses, delegation, the loop, questions, the full-screen view and the console, and what is deferred. Read the section that covers a change before you make it. When a change makes the doc stale, update it in the same commit.
