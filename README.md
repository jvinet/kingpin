# kingpin

kingpin runs a coding workflow in which any model can fill any role. A **lead**
plans the work, asks you what it cannot decide, and decides when the work is
done. An optional **sidekick** does the work that the lead delegates. A
**reviewer** reviews the pull request, in a fresh session every round. Each role
is a profile: a harness (`claude`, `pi` or `hax`), a model and an effort.

`kingpin ship` takes an issue through a branch, a pull request, the PR's checks
and review rounds, and stops when a review finds the PR ready to merge. It never
merges on its own: `:merge` in the full-screen view merges the PR when you ask.
`kingpin review` takes an existing PR through the same rounds.

## Install

From a clone:

```sh
make install    # into ~/.local/bin; INSTALL_DIR=<dir> to change it
```

`make install` works while a run is going: the run keeps the binary it started
with, and kingpin commands started after the install use the new one.

kingpin needs `git`, `gh` (signed in), and the harnesses that your profiles
name, on `PATH`.

## Configuration

kingpin reads `config.yaml` in its config directory, `~/.config/kingpin/`
(`$XDG_CONFIG_HOME/kingpin/` when that is set), or the file that
`$KINGPIN_CONFIG` names. The file is optional: without it, pass `--lead` and
`--reviewer` to every run. A key that kingpin does not know is an error, so a
misspelled key stops a run before it starts.

```yaml
profiles:
  opus: {harness: claude, model: opus, effort: high}
  deepseek: {harness: pi, model: opencode/deepseek-v4-pro}
roles:
  lead: opus
  sidekick: deepseek  # optional: with none, the lead does all the work
  reviewer: opus      # a fresh session every round
prompts: strong-lead  # for a lead that is the stronger model
limits:
  max_rounds: 3
  block_on: med
notify: ["/home/you/.tmux/plugins/pigeon/bin/pigeon", "hook", "kingpin"]  # optional
```

kingpin reads the file when `ship` or `review` starts a run. The run keeps the
profiles, the prompt set and the limits it started with, so editing the file
does not change a run that has started. `notify` is not part of a run: `resume`
reads it again, and goes on without it, with a warning, when the file does not
load.

### Profiles

A profile is a harness, a model, an effort and extra flags, under a name that
the roles use:

- `harness`: `claude`, `pi` or `hax`. Required.
- `model`: the model ID in the harness's own syntax, such as `opus` for claude
  or `opencode/deepseek-v4-pro` for pi. Without it, the harness uses its default
  model.
- `effort`: for claude, `low`, `medium`, `high`, `xhigh` or `max`. For pi, its
  thinking level: `off`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max`.
  For hax, a level that hax accepts. Without it, the harness uses its default.
- `args`: more flags for the harness, passed unchanged after kingpin's own. For
  example, a hax model ID does not name its provider, so
  `args: [--provider=opencode-zen]` can choose one. A claude profile cannot pass
  `--bare`.

### Roles

A run needs a lead and a reviewer; the sidekick is optional. Each role in
`roles` takes a profile's name, or `harness:model[:effort]` for a profile that
is not in the file, such as `claude:opus:high`. A model ID that contains a
colon, or a profile that needs `args`, must be a named profile.

With no sidekick, or `sidekick: none`, the lead does all the work itself. One
profile can fill more than one role, and the reviewer gets a fresh session every
round either way.

With a sidekick, the lead decides what to delegate. When its plan is ready, the
run shows a numbered `plan` line for each piece of it: who does the piece, and
for a piece the lead keeps, why. When no piece goes to the sidekick, a warning
says so. Implement starts at once, and a message to the lead can still change
the split while it works.

In Implement, kingpin asks the lead for the brief of each piece the plan gives
the sidekick, one at a time and in the plan's order, and Implement does not end
while one is neither briefed nor kept. A brief is the text of the lead's reply:
kingpin sends a brief put in the status block back to the lead, since the
sidekick would get none of it. The line that sends a brief counts its words,
such as `brief 2 goes to the sidekick, for piece 3 of the plan (412 words)`, so
that a brief of a line or two stands out. The lead can keep a piece after all:
it says why, and the run shows that as a `plan` line at once, such as
`lead: keeps piece 2 (the Go port mirrors my Python change)`. A second warning
comes when Implement ends without a brief to the sidekick, and the line that
ends the run counts the briefs:
`ready to merge: <PR>, round 1; 0 briefs to the sidekick`.

`--lead`, `--sidekick` and `--reviewer` bind a role for one run, and take the
same values: `--lead claude:opus:high`, `--sidekick none`.

### Prompt sets

A prompt set is two files, `lead.md` and `sidekick.md`, that kingpin adds to the
first prompt of the lead's and the sidekick's sessions. They set how the two
work together: how much a brief prescribes, whether the sidekick may push back,
when the lead does a piece of work itself, and how strictly the lead reviews the
whole diff before it calls the work done. Every set keeps kingpin's own
instructions, such as the status that ends each reply and the rule that kingpin
does every push. The reviewer's prompt is the same whatever the set.

A session that compacts its history can lose its first prompt. So in a run with
a sidekick, kingpin sends the lead its file again where the lead next decides
who does the work: as Implement starts, when the last piece the plan gives the
sidekick is briefed or kept, and at each fix.

Choose the set by the pairing:

- `strong-lead`, for a lead that is the stronger model. The lead explores the
  code itself and writes prescriptive briefs: the files, the approach and the
  test command. It decides piece by piece what to delegate, and weighs a brief
  against the whole job of its piece, the reading, tests and test runs
  included, not against the diff: the sidekick is the cheaper model. Work the
  lead finds after the plan's last brief goes out on a brief too. The sidekick
  follows the brief as written, and stops to say so when the brief is wrong.
- `weak-lead`, for a sidekick that may be the stronger model; no such pairing
  has been evaluated yet. Briefs give the goal and its constraints, and leave
  the approach to the sidekick, which pushes back when a brief is wrong. The
  lead may delegate exploring the code.
- `default`, which assumes neither. Briefs give the goal and how to check that
  it is done, and the sidekick may push back within the brief's goal. kingpin
  uses it when neither the file nor `--prompts` names a set.

Their text is in [`internal/profile/prompts/`](internal/profile/prompts/). To
write your own set, copy one of them to `~/.config/kingpin/prompts/<name>/`,
edit it, and set `prompts: <name>`. Both files must be there. A set there takes
precedence over a built-in set of the same name, so
`~/.config/kingpin/prompts/default/` replaces the built-in `default`.

A value that contains a `/` is the path of a set's directory. Write it in full:
kingpin does not expand `~`, and it takes a relative path from the directory it
runs in.

`--prompts` chooses a set for one run, and `kingpin status --run <code>` shows
the set a run used.

### Limits

| Key | Default | Meaning |
|---|---|---|
| `max_rounds` | `3` | Stop after this many reviews without a ready verdict. |
| `block_on` | `med` | The lowest severity of finding that blocks a ready verdict: `high`, `med` or `low`. |
| `max_check_fixes` | `2` | Stop when a check still fails, or the PR still conflicts with its base branch, after this many fixes in a row. |
| `max_tasks` | `20` | Stop after this many delegations to the sidekick. |
| `checks_settle` | `60s` | After a push, how long to wait for a first check, and for GitHub to say whether the PR conflicts with its base branch. If no check appears, the PR counts as having no checks; if GitHub does not say, as merging cleanly. |
| `checks_wait` | `30m` | How long to wait for pending checks. |

A limit that is left out, or set to 0, takes its default. Durations are written
like `90s`, `5m` or `1h30m`. Each limit has a flag, `--max-rounds` and so on,
that overrides the file for one run. A run that stopped at a limit goes on with
`kingpin resume` and the flag, for example `kingpin resume --max-rounds 5`.

### Notify

`notify` is a command, a program and its arguments with no shell, that kingpin
runs each time a run changes in a way you would want to know about. kingpin adds
one word to it:

| Word | When |
|---|---|
| `running` | The run works: a turn, a push, or the wait for checks. |
| `questions` | The run waits on your answers. |
| `paused` | You stopped a turn, and the run waits for what next. |
| `stopped` | The run stopped; `kingpin resume` goes on. |
| `ended` | The run ended. |
| `exit` | The kingpin that ran the loop exits. |

kingpin sends a word only when it differs from the last one, so a run's turns are
one `running`, and sends `running` again after a takeover, whose session may have
reported its own state. It sets these variables for the command, each one empty
when the word has no value for it:

| Variable | Value |
|---|---|
| `KINGPIN_PID` | The kingpin process that runs the loop. |
| `KINGPIN_RUN` | The run's ID. |
| `KINGPIN_RUN_CODE` | The run's code, such as `K7QX`; empty for a run made before codes. |
| `KINGPIN_QUESTIONS` | With `questions`: how many wait on you. |
| `KINGPIN_PAUSED_ROLE` | With `paused`: the role whose turn you stopped. |
| `KINGPIN_REASON` | With `stopped` and `ended`: the first line of why. |
| `KINGPIN_READY` | With `ended`: `true` when a review found the PR ready to merge, otherwise `false`. |

kingpin waits for the command, for at most 5 seconds, and gives it no input and
none of the terminal. It reports the first failure as a warning in the run, and
the run goes on.

[Pigeon](https://github.com/jvinet/pigeon) colors a tmux window's tab from it, as
it does for an agent you run yourself: yellow while the run waits on you, red
when it stopped or ended, until you look at the window, even once kingpin has
exited. It cannot tell this from the workers themselves: each one runs headless,
in a process group of its own, which Pigeon takes for an agent that another agent
started. Run kingpin in the window's pane, and point `notify` at the Pigeon
checkout that tmux loads, as in the example above. `pigeon status` checks that
it does.

## Use

Run kingpin from a clone of the repository you want to change:

```sh
kingpin ship 123                   # GitHub issue 123
kingpin ship --file issue.md       # an issue written locally
kingpin ship                       # write the issue in $EDITOR
kingpin review 456                 # an existing PR
```

A run stays in the foreground, in a full-screen view: the run's timeline on the
left, grouped by step and by review round, the events of what you select on the
right, and an input line at the bottom. Select the first brief to see only the
sidekick's work on it, or round 2 to see that round's review and fix.

- `j`/`k` move, `tab` switches panes, `[` and `]` go from turn to turn, and `enter`
  opens an event's whole text (`p` and `r` a turn's prompt and reply, `f` a
  round's review): a tool call's whole command, and code colored as Hangman
  colors it. `/` filters the events, `t` hides the tool calls so that what the
  workers say reads on its own (a row then ends with how many follow it, as in
  `· 2 tools`), and `?` lists every key.
- Under the timeline, each role's usage: the tokens it has read (the cache's reads
  and writes included) and written, and what it has cost. A role's row grows as
  each of its turns ends, and its figures are peach while its turn runs. `u` hides
  it, and on a short terminal it gives its rows to the timeline.
- A line too long for the pane ends in `…`. In the events pane, `h` and `l` (or the
  arrow keys) scroll it sideways, `0` and `$` go to its start and its end, and `w`
  wraps every line instead.
- `i` starts a message for the lead (`@sidekick …` for the sidekick). It shows
  among the events at once, as queued, until a loop reads it, and a person's
  rows are pink, under `person`, so that what you said stands out. While a
  role's turn runs, the input line's prompt names it, and a spinner turns before
  it. The line is dimmed until `i` gives it the keys, but the spinner never is.
  When the terminal, or its tmux window, is out of focus, the spinner slows to
  once a second.
- When the lead asks questions, they open on a page of their own, after the lead's
  reply that asked them, and the input line takes your answers one at a time. `↑`
  and `↓` move a bar over the options, which starts on the one the lead
  recommends, and `enter` takes the option on the bar; a letter or your own words
  answer instead. `shift-tab` goes back a question. After the last, the page shows
  every answer, and `enter` sends them. `esc` leaves the input line, a second `esc`
  the page, and `i` opens it again.
- Ctrl-C stops the running turn; after that, Enter continues it and a message
  continues it with your message. A second Ctrl-C leaves the run for
  `kingpin resume`.
- `:` takes a command: `round 2`, `turn 3`, `brief 1`, `takeover`, which opens the
  lead's session in its own harness until you leave it, `cancel`, which ends the
  run, `fix`, `merge` and `resume`, below, and `q`.
- After a ready verdict, the view stays open. `:fix` reopens the run for its
  lead. Pick findings from the last review by ID (`:fix R2-F3 R2-F5`), by
  severity (`:fix low`), every one (`:fix`) or none (`:fix none`), and the lead
  fixes them, though they rank below `--block-on`. Then type anything else you
  want the lead to do, or press Enter on an empty line. When the PR conflicts
  with its base branch, because another PR merged into it since, the lead merges
  the base in too, with nothing picked or typed. kingpin pushes, and a review of
  the fix follows. `esc` drops it.
- `:merge`, after a ready verdict, asks, then merges the PR by your own default
  method on GitHub (squash, on a repository that allows only squash), only while
  its head is still the commit the last review read and it does not conflict with
  its base branch, and deletes the branch of a `ship` run with it. It never bypasses the base branch's rules: a PR that still
  needs an approving review is refused, with GitHub's reason. The run records the
  merge, and `kingpin status` shows it. In `kingpin watch`, `:merge` gives the
  `gh pr merge` command instead.
- After a stop, the view stays open too, and its last line says how to go on.
  `:resume` goes on with the run in the same view, as `kingpin resume` does, and
  `:resume 5` sets `--max-rounds` to 5 first. A run that stopped at
  `--max-rounds` needs a higher limit: there `:resume` alone gives it one more
  round, and a limit that would stop it again is refused. A message typed before
  `:resume` reaches the lead at the top of its next turn, as `--message` does.

`--plain` prints one line per event and reads lines at a prompt instead, as
kingpin does off a terminal: there `/takeover` and `/cancel` do what `:takeover`
and `:cancel` do. The view uses Hangman's colors; with `NO_COLOR=1` it marks the
cursor without them.

When the run ends or stops, kingpin prints how, and what each role used:

```
kingpin: ready to merge: https://github.com/pinpredict/magellan/pull/1445, round 2; 3 briefs to the sidekick
              in     out    cost
lead       75.3M  291.2k  $44.49
sidekick   27.0M  149.7k   $0.17
reviewer   35.5M  154.1k  $20.95
total     137.8M  595.0k  $65.61
```

From another terminal, name the run by its code: four characters, such as
`K7QX`, that kingpin shows when the run starts and `kingpin status` lists. Each
command takes it as `--run`, which defaults to `$KINGPIN_RUN`, and takes any part
of the run's ID too, such as `1424` for a run on issue 1424.

```sh
kingpin status                     # every run, the newest first
export KINGPIN_RUN=K7QX            # the run the commands below act on
kingpin watch                      # the full-screen view, on any run
kingpin watch --plain              # a run's events as lines
kingpin steer "<message>"          # a message for the lead
kingpin answer                     # answer the questions a run waits on
kingpin resume                     # go on with a stopped run
kingpin resume --fix R2-F3,nit     # after a ready verdict: fix findings below the gate
kingpin resume --fix none --message "<what to do>"   # or have the lead do something else
kingpin resume --fix none          # or merge main in, when the PR conflicts with it
kingpin cancel                     # end a run
```

Leaving a run, with a second Ctrl-C, `:q` or by closing its terminal, keeps its
worktree and branch for `kingpin resume`. To abandon a run, cancel it: kingpin
removes its worktree, and a ship run's local branch, unless something in them is
uncommitted or not on origin, and says what it kept and why. Origin's branch and
the PR stay, and kingpin prints the `gh pr close` command that closes a ship run's
PR.

Runs pile up in `~/.local/state/kingpin/runs/` and in `kingpin status`.
`kingpin prune --older-than 2w` deletes the runs that have ended and whose last
event, which `kingpin status` lists, is older than two weeks. `--incomplete`
deletes the runs that have not ended too, but never one that a loop is running:
it removes each one's worktree as `kingpin cancel` does, and keeps a run whose
worktree holds work that origin lacks. `--dry-run` says what it would delete.

`kingpin help` lists the commands, and `kingpin help <command>` gives a command's
flags and examples. A ready verdict exits 0; a run that stops or ends otherwise
exits 1.

## Documentation

[`docs/design/architecture.md`](docs/design/architecture.md) is the design: the
roles, the harnesses, delegation, the loop, questions, the full-screen view and
the console, and what is deferred. [`AGENTS.md`](AGENTS.md) is the guide for
working on the code.
