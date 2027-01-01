# kingpin

Hand kingpin an issue; get back a CI-green, peer-reviewed pull request ready to
merge — using whichever coding agents and models fit each role. When origin is
not on GitHub, the run pushes the branch there and opens no pull request; with
no origin, it pushes nothing, and its branch holds the work.

## Why kingpin

Shipping real code with AI agents still leaves *you* playing project manager:
spinning up worktrees, watching CI, opening a fresh session for an unbiased
review, ferrying findings back, fixing conflicts with `main`, and burning
frontier-model budget on routine edits.

kingpin runs that loop for you — in code, not a prompt the model drifts off of:

- **One command from issue to review-ready PR.** `kingpin ship` creates the
  worktree and branch, clarifies open questions with you, implements, pushes,
  opens the PR, watches CI, runs review/fix rounds, and merges `main` if a
  conflict appears.
- **Mix harnesses and models per role.** Put a strong model on **lead** and
  **reviewer** (e.g. Opus via `claude`) and delegate well-scoped edits and test
  loops to a cheap **sidekick** (e.g. DeepSeek via `pi`). No provider lock-in,
  and Claude subscriptions stay on the unmodified `claude` CLI.
- **Fresh eyes, real gates.** Every review runs in a fresh session so a model
  never rubber-stamps its own diff. kingpin computes the verdict itself from
  structured findings, CI checks, and mergeability — no finding above your
  threshold, no red check, no conflict.
- **Interrupt-driven, never hands-off.** Step away until kingpin asks a
  question or finishes (with optional tmux/phone alerts via
  [Pigeon](https://github.com/jvinet/pigeon)). Steer mid-run, jump straight
  into the lead's live harness with `:takeover`, and merge yourself with
  `:merge`. kingpin never merges on its own.

![kingpin TUI](docs/kingpin.png)

## How a run works

A run binds up to three roles to profiles (`claude`, `pi`, or `hax` + model +
effort):

- **lead** — plans the work, asks you what it cannot decide, delegates briefs,
  verifies what comes back, and handles review fixes.
- **sidekick** *(optional)* — implements and tests the briefs the lead sends it.
- **reviewer** — reviews the PR in a fresh session every round, with the
  repository's own `REVIEW.md` when its base branch has one; after a reopen,
  it reviews the change since the ready verdict.

```
issue ──▶ worktree ──▶ clarify (lead ⇄ you) ──▶ implement (lead ⇄ sidekick)
                                                                  │
                                                                  ▼
merge (:merge) ◀── ready ◀── review (fresh) ◀── CI checks ◀── publish PR
                                   │                ▲
                           needs-work / conflict    │
                                   ▼                │
                              fix (lead) ──▶ push ──┘
```

When a run ends, kingpin prints the verdict and per-role token/cost breakdown.
Delegation keeps frontier context and spend on planning and review while the
sidekick absorbs the bulk of implementation:

```
kingpin: ready to merge: https://github.com/acme/payments/pull/418, round 2; 2 briefs to the sidekick
              in     out    cost
lead       21.4M   84.2k  $11.84
sidekick   14.8M   96.5k   $0.09
reviewer   11.2M   42.1k   $6.49
total      47.4M  222.8k  $18.42
```

## Quick start

Requires `git` (2.36 or later to read a repository's `REVIEW.md`; 2.38 or later
for a run with no pull request, whose `merge-tree` has `--write-tree` per git's
release notes) and the harnesses your profiles use on `PATH`. `gh`, signed in,
is needed only for a run that opens a pull request: when origin is not on
GitHub, kingpin pushes the branch and opens none.

```sh
make install    # installs into ~/.local/bin (override with INSTALL_DIR=<dir>)
```

`make install` is safe during an active run: the running loop keeps the binary
it started with, and new commands pick up the updated binary.

Create `~/.config/kingpin/config.yaml` (optional — without it, pass `--lead`
and `--reviewer` on the command line):

```yaml
profiles:
  opus: {harness: claude, model: opus, effort: high}
  deepseek: {harness: pi, model: opencode/deepseek-v4-pro}
roles:
  lead: opus
  sidekick: deepseek  # omit or set to none to have the lead do everything
  reviewer: opus      # fresh session every round
prompts: strong-lead  # for a lead that is the stronger model
limits:
  max_rounds: 3
  block_on: med
```

Then run from inside a clone of the repo you want to change:

```sh
kingpin ship 123                 # GitHub issue #123
kingpin ship --file issue.md     # local issue file
kingpin ship                     # write the issue in $EDITOR
kingpin ship --file issue.md --publish branch  # push the branch, no PR
kingpin ship --file issue.md --publish local   # push nothing; the branch holds the work
kingpin review 456               # run review/fix rounds on an existing PR
kingpin review kingpin/x         # or on a branch, where runs open no PR
```

`--publish pr`, `--publish branch` or `--publish local` chooses how a new run
publishes. Without it, kingpin opens a PR when origin is on GitHub, pushes only
the branch when origin is elsewhere, and pushes nothing when the repository has
no origin. A `local` run's base is `--base`, or the branch checked out in the
primary checkout, and a detached HEAD there needs `--base`. A `ship` run with
no pull request takes only a local issue, and `kingpin review` takes a branch
there.

A ready verdict exits `0`; any stop or other end exits `1`.

## Use

### The full-screen view

A run stays in the foreground in a k9s-style TUI: **timeline** on the left
(grouped by step, brief, and review round, with per-role token/cost usage
underneath), **events** of the selected item on the right, and an **input line**
at the bottom. Select a brief to inspect only the sidekick's work on it, or
round 2 to see that round's review and fix.

| Key | Action |
|---|---|
| `j` / `k`, `tab`, `[` / `]` | Move, switch panes, jump turn to turn |
| `enter` | Open full event text (syntax-highlighted code and commands) |
| `p` / `r` / `f` | Open a turn's prompt, reply, or a round's review |
| `/` / `t` / `u` | Filter events / hide tool calls (shows `· N tools`) / hide usage |
| `z` | Hide the timeline so the events take the full width (for narrow terminals) |
| `h` / `l`, `0` / `$`, `w` | Scroll wide lines horizontally / jump start & end / toggle wrap |
| `i` | Message the lead (`@sidekick …` for the sidekick); shown queued in pink |
| `Ctrl-C` | Stop current turn (`enter` or a message resumes; second `Ctrl-C` detaches) |
| `?` | Show all keys |

When the lead asks **questions**, a dedicated page opens with the lead's
recommended option pre-selected: `↑`/`↓` picks an option, `enter` accepts (or
type a letter or custom answer), `shift-tab` goes back, and `enter` on the
summary sends all answers (`esc` exits the input or page; `i` reopens it).

While a turn runs, a spinner turns on the input prompt (throttled to 1/s when
unfocused). Pass `--plain` for line-oriented output (also used automatically
off a terminal), where `/takeover` and `/cancel` replace the `:` commands.
`NO_COLOR=1` drops colors and marks the cursor with terminal attributes.

### Commands (`:`)

| Command | Action |
|---|---|
| `:round 2`, `:turn 3`, `:brief 1` | Jump directly to a round, turn, or brief |
| `:takeover` | Open the lead's live session in its own harness until you exit |
| `:fix [ids\|severity\|none]` | After ready: reopen for findings that did not block (e.g. `:fix R2-F3`, `:fix low`, `:fix`, `:fix none`), an optional extra request, or a base-branch conflict; pushes and reviews the change since the ready verdict (`esc` cancels) |
| `:dismiss [ids\|all]` | After a fix of findings that made no commit stopped the run: confirm to accept the lead's rejections of those findings (e.g. `:dismiss R1-F1`, `:dismiss all`). The dialog shows each finding with the lead's reason; `esc` cancels. The review step decides the round again (`watch` prints the `kingpin resume --run <code> --dismiss <ids>` command) |
| `:merge` | After ready: confirm and merge using your GitHub default method for a PR, only while HEAD matches the reviewed commit and has no conflicts; for a run with no PR, push a merge commit kingpin makes to origin's base; for a run with no remote, move the local base branch to that merge commit (`git merge --ff-only` in a worktree that has it checked out, `update-ref` otherwise). Never bypasses branch protection; deletes a `ship` branch (`watch` prints `gh pr merge`, or, for a run with no PR, the commands that merge the branch by hand: `git fetch origin <base> && git checkout <base> && git merge --ff-only origin/<base> && git merge --no-ff <reviewed> && git push origin <base>`, or, with no remote, `git checkout <base> && git merge --no-ff <reviewed>`) |
| `:resume [rounds]` | Continue a stopped run in place (`:resume 5` raises `--max-rounds`; at the round limit, bare `:resume` adds 1 round; a queued message goes to the lead's next turn) |
| `:cancel` / `:q` | Abandon the run / detach and leave the run resumable |

### Managing runs from another terminal

Each run gets a 4-character code (e.g. `K7QX`), shown at startup and in
`kingpin status`. Pass it with `--run` or set `$KINGPIN_RUN` (any substring of
the run ID, such as `1424`, also matches):

```sh
kingpin status                       # list all runs, newest first
export KINGPIN_RUN=K7QX              # target for the commands below
kingpin watch                        # attach the full-screen view (or --plain)
kingpin steer "<message>"            # queue a message for the lead
kingpin answer                       # answer pending clarify questions
kingpin resume                       # continue a stopped run
kingpin resume --fix R2-F3,nit       # reopen a ready run for specific findings
kingpin resume --fix none --message "<what to do>"  # reopen with a custom task
kingpin resume --fix none            # reopen just to merge a conflicted base branch
kingpin resume --dismiss R2-F1,R2-F3 # accept the lead's rejections of findings after a stopped fix
kingpin resume --message "<what to do>"  # give the lead a message at the top of its next turn
kingpin cancel                       # abandon a run
```

`kingpin status --run <code>` shows the PR URL, or, for a run with no PR, that it
publishes the branch to origin, or for a run with no remote that it has none,
naming the branch `<branch> (local)` and, once written, the path of
`description.md`. A branch review run also shows its title on a `title` row. Its
`checks` row names the base branch's `.kingpin.yaml`
checks and the ref and base commit the last checks step read the file at, or
says the base has none.

After a reopen, the review covers the change since the ready verdict — the
branch's own commits since then and each base-branch merge's conflict resolution,
named in the prompt with `git log --first-parent --no-merges -p` and
`git show --remerge-diff` — and reads the rest of the PR only to judge it. A
finding blocks when any line it names is on that change; one whose every line is
older code does not block unless it ranks high or re-lists an earlier finding,
and a finding that re-lists one a person dismissed does not block at all. A
fix's Paths pass covers the change too. A person who wants the whole PR
reviewed again runs `kingpin review <pr>`, or `kingpin review <branch>` in a run
with no PR.

A fix that makes no commit either runs its rejected checks again or stops for a
person: a check fix that pushed nothing asks GitHub to run the failed jobs again
(`gh run rerun --failed`), and a check that fails again goes back to the lead up
to `max_check_fixes`. A fix of findings that rejects them stops the run, and
`--message` or `--dismiss`/`:dismiss` settles it.

- **Detach vs. cancel:** Detaching (second `Ctrl-C`, `:q`, or closing the
  terminal) keeps the worktree and branch for `kingpin resume`. `kingpin cancel`
  removes the worktree and a `ship` run's local branch unless uncommitted or
  unpushed work exists (and reports what it kept). Origin's branch and the PR
  stay, and kingpin prints the `gh pr close` command; a `ship` run with no PR
  prints `git push origin --delete <branch>` instead. A `ship` run with no remote
  keeps its branch, which holds the work, removes only a clean worktree, and
  prints `git branch -D <branch>`. A review run of a branch keeps its branch and
  prints no delete command.
- **Cleanup:** Runs live in `~/.local/state/kingpin/runs/`. A run with no PR
  keeps its description in `description.md` and each round's comments under
  `rounds/<n>/comments/` in its run directory. Run `kingpin prune --older-than 2w`
  to delete ended runs older than two weeks. Add `--incomplete` to prune
  stopped/detached runs too (never active loops, and never worktrees with unpushed
  work). Prune keeps a local run's branch. Use `--dry-run` to preview.
- **Help:** `kingpin help` and `kingpin help <command>` show every flag and
  example. The pages cover three ways a run publishes: a PR, a branch with no
  PR, or a branch with no remote.

## Configuration

kingpin reads `~/.config/kingpin/config.yaml` (`$XDG_CONFIG_HOME/kingpin/` when
set), or the path in `$KINGPIN_CONFIG`. The file is optional: without it, pass
`--lead` and `--reviewer` on every run. Unknown keys are an error so typos fail
fast.

Runs snapshot their profiles, prompt set, and limits at startup, so editing
`config.yaml` does not alter an in-progress run. `notify` is not part of the
run snapshot: `resume` re-reads it (and warns and continues without it if the
file fails to load).

### Profiles

Each named profile under `profiles` defines a harness, model, effort, and extra
flags:

- `harness`: `claude`, `pi`, or `hax`. Required.
- `model`: model ID in the harness's syntax (e.g. `opus` for `claude`,
  `opencode/deepseek-v4-pro` for `pi`). Omit for the harness's default.
- `effort`: for `claude`, `low`, `medium`, `high`, `xhigh`, or `max`; for `pi`,
  its thinking level (`off`, `minimal`, `low`, `medium`, `high`, `xhigh`, or
  `max`); for `hax`, any level `hax` accepts. Omit for the harness's default.
- `args`: extra flags passed unchanged after kingpin's own (e.g.
  `args: [--provider=opencode-zen]` for `hax`). A `claude` profile cannot pass
  `--bare`.

### Roles

`lead` and `reviewer` are required; `sidekick` is optional. Each takes a profile
name or inline `harness:model[:effort]` (e.g. `claude:opus:high`). Models
containing a colon or profiles needing `args` must be named profiles. CLI flags
`--lead`, `--sidekick`, and `--reviewer` override for one run (e.g.
`--sidekick none`).

- With `sidekick` omitted or `none`, the lead does all implementation itself.
  One profile can fill multiple roles; the reviewer always starts fresh every
  round.
- With a sidekick, the lead's plan logs numbered `plan` lines showing who owns
  each piece (and why when the lead keeps one), warning if nothing is
  delegated. During implement, kingpin requests each sidekick piece's brief in
  order — implement cannot finish while a piece is neither briefed nor
  explicitly kept. Briefs are the text of the lead's reply (a brief put inside
  the JSON status block is rejected), and kingpin logs each brief's word count
  (e.g. `brief 2 goes to the sidekick, for piece 3 of the plan (412 words)`),
  any `keep` decision, a warning if implement ends with zero briefs, and the
  final brief count in the run summary.

### Prompt sets

A prompt set is two files (`lead.md` and `sidekick.md`) added to the first
prompt of each session, governing how prescriptive briefs are, when the
sidekick pushes back, and when the lead keeps work. kingpin's own rules (status
blocks, git ownership) always stay intact, and the reviewer prompt is identical
across sets. In sidekick runs, kingpin re-sends `lead.md` at key handoff points
(start of implement, after the last planned piece, and at each fix) in case
history compaction dropped the first prompt.

- `strong-lead` — lead is the stronger model. Lead explores first, writes
  prescriptive briefs (files, approach, test command), delegates piece by piece
  weighing the whole job (reading, tests, test runs) rather than diff size, and
  delegates follow-up work too. Sidekick follows the brief and stops (`blocked`)
  if it is wrong.
- `weak-lead` — sidekick may be the stronger model (not yet evaluated). Briefs
  give goal and constraints; sidekick chooses the approach and pushes back if a
  brief is wrong; lead may delegate exploration.
- `default` — assumes neither; used when `prompts` and `--prompts` are unset.
  Briefs state the goal and verification check; sidekick may push back within
  the goal.

Built-in sets live in [`internal/profile/prompts/`](internal/profile/prompts/).
To customize, copy a set to `~/.config/kingpin/prompts/<name>/` (both files
required; overrides a built-in set of the same name) and set `prompts: <name>`,
or pass a directory path containing `/` (no `~` expansion; relative to cwd).
Override per run with `--prompts`; `kingpin status --run <code>` shows the set
used.

### Limits

| Key | Default | Meaning |
|---|---|---|
| `max_rounds` | `3` | Stop after this many reviews without a ready verdict. |
| `block_on` | `med` | Lowest finding severity that blocks a ready verdict: `high`, `med`, or `low`. |
| `full_reviews` | `2` | Reviews in which every finding at or above `block_on` blocks. After a reopen, a review follows the reopen rule too (see [the review after a reopen](#managing-runs-from-another-terminal)): a finding on older code does not block unless it ranks high or re-lists an earlier finding, and a finding that re-lists one a person dismissed does not block at all. In a later round, a new finding that is only a missing test, on code the previous round's review read, does not block; it is reported as a finding below the gate is. A value at or above `max_rounds` makes every review a full one. |
| `max_check_fixes` | `2` | Stop if checks still fail, or the PR still conflicts with its base branch, after this many consecutive fixes. With `review_during_checks`, a fix of a review's findings that also has a failing check counts as one. |
| `max_tasks` | `20` | Stop after this many delegations to the sidekick. |
| `checks_settle` | `60s` | In a run with a PR, how long to wait after a push for GitHub's first check and its conflict status. Only GitHub's checks count: `.kingpin.yaml`'s checks start at once and do not end the wait. If no GitHub check appears, the step goes on with `.kingpin.yaml`'s checks, or with none; it counts as merging cleanly when no conflict status appears. It also bounds the wait for GitHub to start a check that kingpin runs again, and the run stops if GitHub has not. |
| `checks_wait` | `30m` | How long to wait for GitHub's pending checks, and the default `timeout` of every `.kingpin.yaml` check that sets none. |
| `review_during_checks` | `false` | In a run with a PR, start a round's review while GitHub's checks still run, not after them. The verdict then waits for the checks, for up to `checks_wait` after the review, so that one fix gets the findings and the checks that failed. If a check fails and the review found nothing that blocks, fixing the check takes one more round. The review still waits for the checks when one has already failed, and in the last round (`max_rounds`). It always waits for `.kingpin.yaml`'s checks, which run in the worktree it reads. |

Omitted or `0` values use the default. Durations use Go syntax (`90s`, `5m`,
`1h30m`). Every limit has a matching CLI flag (`--max-rounds`, etc.) that
overrides the file for one run or on `kingpin resume` (e.g.
`kingpin resume --max-rounds 5`). `--review-during-checks` turns that setting
on, and `--review-during-checks=false` turns it off.

### Notify

`notify` is a command array (no shell) invoked whenever a run changes state,
with one state word appended:

```yaml
notify: ["/home/you/.tmux/plugins/pigeon/bin/pigeon", "hook", "kingpin"]
```

| Word | When |
|---|---|
| `running` | Working: a turn, push, or waiting for checks (re-sent after `:takeover`). |
| `questions` | Waiting for your answers. |
| `paused` | You stopped a turn and the run awaits input. |
| `stopped` | Run stopped; `kingpin resume` continues. |
| `ended` | Run ended. |
| `exit` | The kingpin loop process exits. |

Words are deduplicated (consecutive turns send one `running`). Environment
variables passed to the command (empty when not applicable):

| Variable | Value |
|---|---|
| `KINGPIN_PID` | PID of the kingpin loop process. |
| `KINGPIN_RUN` | Run ID. |
| `KINGPIN_RUN_CODE` | 4-character run code (e.g. `K7QX`); empty for pre-code runs. |
| `KINGPIN_QUESTIONS` | On `questions`: count of pending questions. |
| `KINGPIN_PAUSED_ROLE` | On `paused`: role whose turn was stopped. |
| `KINGPIN_REASON` | On `stopped` and `ended`: first line of the reason. |
| `KINGPIN_READY` | On `ended`: `true` on a ready verdict, otherwise `false`. |

kingpin waits up to 5 seconds with no stdin or terminal, logs the first failure
as a warning, and continues.

With [Pigeon](https://github.com/jvinet/pigeon), tmux window tabs turn yellow
when a run waits on you and red when it stops or ends (and clear when you focus
the window). Pigeon cannot infer this from headless workers directly; point
`notify` at your Pigeon checkout as shown above and verify with `pigeon status`.

## A repository's own checks: `.kingpin.yaml`

A repository can name the checks kingpin runs on each commit it publishes in a
committed file at its root, `.kingpin.yaml`:

```yaml
checks:
  - name: test
    run: make check
    timeout: 20m
  - name: lint
    run: golangci-lint run ./...
```

- `checks` is a list, run in the file's order.
- `name` is required: 1 to 40 characters of `a-z`, `0-9` and `-`, starting with a
  letter or a digit, and unique among the checks.
- `run` is required and not blank. It runs with `sh -c` in the worktree.
- `timeout` is optional: a duration above zero such as `90s`, `20m` or `1h30m`.
  It defaults to the run's `--checks-wait` (default `30m`).
- Any other key is an error.

kingpin reads the file from the base branch (`origin/<base>`, or the local base
branch in a run with no remote) at every checks step, never from the run's
branch or worktree, so a change to it in a run's branch takes effect after it is
merged.

`kingpin status` shows a `checks` row from the last checks step: the checks'
names with the ref and base commit the file was read at, or that the base has no
file or no checks.

No file, or no checks, means none. A file that does not decode or breaks a rule,
a `.kingpin.yaml` that is a directory, a symlink or a submodule, or a git error
stops the run, and `kingpin resume` goes on after the fix.

The checks run on each commit kingpin publishes, one at a time in the file's
order. A failure does not stop the next one. stdin is `/dev/null`. The
environment is kingpin's own without `KINGPIN_RUN` and `KINGPIN_ROLE`.

Each check's output goes to `checks/<commit>/<name>.log` in the run directory.
Exit 0 passes; any other exit, a signal or the timeout fails. A check that
changes `git status --porcelain` fails, and its changes are left in the worktree
for the lead's check fix.

Each check logs an event when it starts (`check test: make check, on abc1234`) and
when it ends (`check test: pass after 3m12s`, or `check test: fail (exit 2) after
41s; log: <path>`). The console, `kingpin watch` and the view's events show that
one line. In the view, the text of a failure's event (`enter`) adds the end of
its log.

The check fix gives the lead each failing check's command, its result, its log
path and the log's last 100 lines (or its last 20,000 characters, when that is
less), with control characters made printable, and the changes for a check that
changed the worktree.

The lead can reject a failure with its evidence and commit nothing; kingpin then
runs the rejected check again on the same commit. A person cannot run a failed
check again on the same commit, as they can on GitHub.

An outcome recorded for the same commit, command and timeout is not run again; a
check cut short runs again. A failure goes to the lead's check fix before any
review, and the verdict needs every check to pass.

kingpin's own checks are named `local/<name>` in results, events and the check
fix's items in a run with a pull request, to tell them from GitHub's; a run with
no pull request uses the bare name. Their log and record files keep the bare
name. A GitHub check itself named `local/<name>` shares its name with kingpin's.

In a run with a pull request, these checks start when the checks step begins,
after the conflict check, and progress while kingpin waits for GitHub's.
`--checks-settle` waits for GitHub's checks only: a local check is listed at
once, so if it counted the settle wait would end before GitHub registered its
own checks. The step ends when no check of either kind is pending: GitHub's are
bounded by `--checks-wait` from the end of the settle wait, and kingpin's by
their own timeouts. kingpin logs one summary over both kinds, such as
`checks on abc1234: 2 pass, 1 fail (failing: local/lint)`. With
`review_during_checks`, the step can end while GitHub's still run, once
kingpin's have passed: the review starts, and kingpin logs that summary after
it, when the last check ends.

A check is stopped like a worker at its timeout and when the loop exits, and
leaves no process behind. A process that a check leaves running in the
background after the check exits is not stopped.

A check runs with your privileges, on the code of the run's branch, outside any
harness's guard: it is exactly what running it by hand in the worktree would be.

## Documentation

- [`docs/design/architecture.md`](docs/design/architecture.md) — full design
  (roles, harnesses, delegation, loop, questions, TUI/console, deferred work).
- [`AGENTS.md`](AGENTS.md) — contributor and coding-agent guide.
