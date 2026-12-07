# kingpin

kingpin runs a coding workflow in which any model can fill any role. A **lead**
plans the work, asks you what it cannot decide, and decides when the work is
done. An optional **sidekick** does the work that the lead delegates. A
**reviewer** reviews the pull request, in a fresh session every round. Each role
is a profile: a harness (`claude`, `pi` or `hax`), a model and an effort.

`kingpin ship` takes an issue through a branch, a pull request, the PR's checks
and review rounds, and stops when a review finds the PR ready to merge. It never
merges. `kingpin review` takes an existing PR through the same rounds.

## Install

From a clone:

```sh
make install    # into ~/.local/bin; INSTALL_DIR=<dir> to change it
```

kingpin needs `git`, `gh` (signed in), and the harnesses that your profiles
name, on `PATH`.

## Configure

`~/.config/kingpin/config.yaml`:

```yaml
profiles:
  opus: {harness: claude, model: opus, effort: high}
  deepseek: {harness: pi, model: opencode/deepseek-v4-pro}
roles:
  lead: opus
  sidekick: deepseek  # optional: with none, the lead does all the work
  reviewer: opus      # a fresh session every round
prompts: default      # default, strong-lead, weak-lead, or a directory under ~/.config/kingpin/prompts/
limits:
  max_rounds: 3
  block_on: med
```

A flag binds a role for one run, and takes a profile name or
`harness:model[:effort]`: `--lead claude:opus:high`.

## Use

Run kingpin from a clone of the repository you want to change:

```sh
kingpin ship 123                   # GitHub issue 123
kingpin ship --file issue.md       # an issue written locally
kingpin ship                       # write the issue in $EDITOR
kingpin review 456                 # an existing PR
```

A run stays in the foreground, where its console shows each turn. Type a line to
steer the lead (`@sidekick …` steers the sidekick). Ctrl-C stops the running turn;
after that, Enter continues it and a typed line continues it with your message.
`/takeover` opens the lead's session in its own harness until you leave it, and
`/cancel` ends the run.

From another terminal:

```sh
kingpin status                     # every run
kingpin watch                      # a run's events as they happen
kingpin steer "<message>"          # a message for the lead
kingpin answer                     # answer the questions a run waits on
kingpin resume                     # go on with a stopped run
kingpin cancel                     # end a run
```

`kingpin help` lists the commands, and `kingpin help <command>` gives a command's
flags and examples. A ready verdict exits 0; a run that stops or ends otherwise
exits 1.

## Documentation

[`docs/design/architecture.md`](docs/design/architecture.md) is the design: the
roles, the harnesses, delegation, the loop, questions, the console, and what is
deferred. [`AGENTS.md`](AGENTS.md) is the guide for working on the code.
