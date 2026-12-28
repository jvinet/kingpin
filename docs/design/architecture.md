# Design: kingpin architecture

**Status:** v1 implemented, 2026-12-04: the code of [Build order](#build-order)
steps 1 to 3. Proposed 2026-12-03; revised 2026-12-04, and again that day after a
review that checked it against the harnesses and simplified the design
([Deferred](#deferred) lists what was cut and why). The full-screen view replaced
the line console on a terminal on 2026-12-07
([The full-screen view](#the-full-screen-view)). The maki adapter was added on
2026-12-23 ([maki, added since](#maki-added-since)).
**Scope:** All of kingpin: how roles bind to models, how harnesses are run, how a
lead delegates to a sidekick, and the issue → PR → review → fix loop, whether the
issue is on GitHub or written locally, and the same loop for an existing PR.
**Code:** `cmd/kingpin/` and `internal/`; the layout is under
[Components](#components).

Read alongside:

- [Cognition, "Fusion"](https://cognition.com/blog/local-fusion): the lead and
  sidekick design that kingpin's delegation follows.

## Purpose

kingpin runs a coding workflow in which any model can fill any role:

- the **lead** plans, asks a person what it cannot decide, writes briefs, judges
  what comes back, and decides when work is done, against the bar under
  [What done means](#what-done-means);
- the **sidekick** explores, implements and tests what a brief asks for;
- the **reviewer** reviews the resulting pull request.

Opus leading a DeepSeek sidekick and DeepSeek leading an Opus sidekick are equally
valid runs. Each run chooses its bindings; nothing in the design assumes which model
is stronger.

kingpin is an orchestrator, not an agent loop. It runs existing coding agents
(Claude Code, pi and hax in v1, and maki since) as headless workers, and adds what
none of them provides:

1. role bindings across harnesses and providers;
2. delegation from a lead in one harness to a sidekick in another;
3. the implement → review → fix loop, written as code rather than as a prompt.

## Current state

Before kingpin, the workflow ran in two ways. By hand: an implement session, then a fresh
review session, then a session that addresses the findings, repeated until no
significant findings remain. Or through ship_issue.py, which drives the same loop
headless and already binds the implement and review turns to any of claude,
opencode and pi, with any model. It runs one harness process per turn, and kingpin
keeps that. What ship_issue.py lacks, and kingpin v1 adds:

- a lead role: the implementing session does everything itself;
- delegation between agents;
- hax;
- a way to go on after a question: a turn that ends `BLOCKED` ends the run;
- a way to steer a turn: its only control over a running turn is Ctrl-C, which
  ends the run.

## Goals and non-goals

Goals:

- Any model in any role, chosen per run.
- Each model runs only through a harness that is allowed to run it.
- One static binary and no daemon: a run's state is a directory of files.
- A bounded review loop, ported from ship_issue.py.

Non-goals for v1:

- A native agent loop or a provider SDK layer. The harnesses already do this well,
  and Claude-plan models cannot use one (see [Constraints](#constraints)).
- Merging on its own. kingpin stops at a ready verdict, and merges only when a
  person asks it to, with `:merge` (see
  [Merging after a ready verdict](#merging-after-a-ready-verdict)).
- More than one worker running at a time in a run, and more than one sidekick.
- Reaching a running turn without stopping it, and a lead that delegates from its
  own shell (see [Deferred](#deferred)).
- opencode as a harness (see [Harnesses in v1](#harnesses-in-v1)).

## Constraints

The sources in this section were read on 2026-12-03 and again on 2026-12-04, and
each item names its source. Where an item says measured, it was measured on
2026-12-04 on the dev VM, with claude 2.1.337, pi 1.8.0, hax 0.7.0 (a local build,
`v0.7.0-8-g059d3ab+`) and opencode 2.4.3. What it says of maki 0.8.2 was read and
measured on 2026-12-23. Terms and harness flags change; re-check before relying on
them.

### Claude-plan models run only in the unmodified `claude` binary

Anthropic's
[legal and compliance page](https://code.claude.com/docs/en/legal-and-compliance)
says:

> Moreover, developers may not collect, store, or intermediate Claude.ai
> credentials or session tokens — sign-in to a Claude account must complete through
> Anthropic's own flow.

The same page says this does not prevent "an end user from signing in to the
unmodified Claude Code binary with their own Claude subscription". The
[support page on the Agent SDK](https://support.claude.com/en/articles/15036540-use-the-claude-agent-sdk-with-your-claude-plan)
(its 2026-10-07 update) says `claude -p` and the Agent SDK still draw on the plan's
usage limits. So:

- kingpin runs Claude-plan models by spawning the unmodified `claude`, signed in by
  the user. It never reads, stores or forwards Claude credentials.
- kingpin never passes `--bare` to a plan-backed worker. Claude Code 2.1.337's help
  says `--bare` authenticates only with `ANTHROPIC_API_KEY` or an `apiKeyHelper`:
  "OAuth and keychain are never read".
- The legal page also says plan limits "assume ordinary, individual usage of Claude
  Code and the Agent SDK". A run has one worker running at a time; keep the number
  of runs that use `claude` at once small.

### Other providers

Non-Anthropic models are reached through each harness's own providers and logins;
kingpin holds no provider credentials. On the dev VM, pi 1.8.0 and opencode 2.4.3
both list `opencode/deepseek-v4-pro` and `opencode/gpt-6.2-sol`. hax has a ChatGPT
`/login`, and OpenAI lets open-source apps ask to use a user's ChatGPT plan for
eligible Responses API requests
([Sign in with ChatGPT](https://developers.openai.com/siwc/token-sharing-open-source)).

### What each harness offers headless

From each binary's `--help`, pi's bundled docs, hax's man pages and
[maki's site](https://maki.sh/docs/headless/):

| | claude 2.1.337 | pi 1.8.0 | hax 0.7.0 | maki 0.8.2 |
|---|---|---|---|---|
| One turn, no TTY | `-p` | `-p` | `-p` | `-p` |
| Event stream | `--output-format stream-json --verbose` | `--mode json` | `--json` | `--output-format stream-json` |
| First turn of a session | `--session-id <uuid>` | `--session-id <id>` | no flag: the ID is in the `session` record that opens the stream | `--session-id <uuid>` |
| Later turns | `--resume <id>` | `--session <id>` | `--resume=<id>` | `--resume <id>` |
| Model | `--model`, `--effort` | `--model provider/id[:thinking]` | `--provider`, `--model`, `--effort`, `--preset` | `--model provider/id`; it ignores `--effort` (measured) |
| How a finished turn's stream ends | a `result` record with a `subtype` | an `agent_settled` record, after a `turn_end` whose message has a `stopReason` | a `result` record with an `outcome` | a `result` record whose `stop_reason` is `end_turn` |
| Where a session can be resumed | any directory (measured) | only the directory it was made in (measured) | sessions are stored per directory (hax-sessions(5)) | any directory (measured) |
| Approval prompts | none with `--permission-mode auto --permission-prompts none` | none for tool calls | none | none with `--yolo` |
| Repository instructions it loads | `CLAUDE.md` | `AGENTS.md` and `CLAUDE.md` | `AGENTS.md` | `AGENTS.md`, or `CLAUDE.md` when there is none |

Each adapter runs one process per turn, as ship_issue.py does. Three notes on the
table:

- **pi's two session flags differ.** `--session-id` uses "the current directory's
  existing session with the ID, creating it otherwise" (pi's help), so a wrong ID
  starts an empty conversation with only a warning. `--session` exits 1 on an
  unknown ID (measured: `No session found matching`). The adapter creates a session
  with `--session-id` and resumes it with `--session`, as ship_issue.py does.
- **pi and hax keep a session with its working directory.** Run from another
  directory, `pi --session <id>` asks whether to fork the session, and with no
  terminal it exits 0 having done nothing (measured). claude and maki resumed a
  session from another directory (measured). So a run's worktree keeps its path for
  as long as its sessions are needed ([open decision 2](#open-decisions)).
- **An exit status does not say how a turn ended.** See
  [Stopping a turn](#stopping-a-turn).

### Harnesses in v1

v1 supports claude, pi and hax:

- **claude** is the only harness allowed to run Claude-plan models (see
  [above](#claude-plan-models-run-only-in-the-unmodified-claude-binary)).
- **pi** reaches every other model this design names: every provider that hax 0.7.0
  lists in hax-providers(7), ChatGPT sign-in, OpenRouter and local servers included
  (pi 1.8.0's `docs/providers.md` and `docs/models.md`), and the opencode models
  under [Other providers](#other-providers).
- **hax** is the lightest: it starts with an empty session in under 150 MB of
  resident memory, which pi does not get down to (measured by the author). Its
  stream is also the plainest to read: it closes with a record that names the
  outcome.

claude and pi together already put any model in any role. hax reaches no model that
pi does not, so if an adapter has to wait, it is this one.

opencode is not in v1 for that same reason, and for no other: pi lists the models
that opencode was checked for. Nothing technical is in the way. Measured: a turn
run as `opencode run --standalone --format json --auto` and stopped with SIGTERM
while its shell command ran exited with status 143 in 0.1 s and left nothing behind
(not its private server, its pty helper or the command), and the next turn, with
`--standalone --session <id>`, had the conversation. `--standalone` matters:
without it, `opencode run` connects to a background service that kingpin did not
start (opencode 2.4.3's help). Untried: opening such a session in opencode's own
interface, which taking over needs.

### maki, added since

[maki](https://maki.sh) was added on 2026-12-23. It is a single binary, whose
headless turns peaked at 90 MB of resident memory (measured, 3 turns). It reaches
other providers' models with their own keys and sign-ins, and Anthropic's with an API
key or through Bedrock: `maki auth login anthropic` asks for a key, not for a plan's
sign-in. kingpin does not check how a maki or a pi is signed in, so that
[a Claude plan's models](#claude-plan-models-run-only-in-the-unmodified-claude-binary)
run only in `claude` rests on the person who writes the profile.

Its flags and its stream are modeled on Claude Code's, but the two differ where an
adapter that treated them as the same would be wrong. All of this was measured on
0.8.2, some of it with a local server in the model's place:

- **An effort is ignored.** `maki -p` takes `--effort` and `--thinking`, sends the same
  request as without them, and says nothing. So kingpin refuses a maki profile that
  sets an effort, in `effort` or in `args`: a person would believe that it applied. The
  thinking level can be set for every maki session, headless ones included, with
  `always_thinking` in `~/.config/maki/init.lua`. Without it, a level that a person
  picks with `/thinking` in maki's own interface, in a takeover or in a session that has
  nothing to do with the run, holds for every maki turn from then on, resumed sessions
  included (measured). It can raise what the maki roles cost, and kingpin does not see
  it. `always_thinking` wins over that level (measured).
- **A model names its provider**, as in `opencode/deepseek-v4.1-flash`, and kingpin
  refuses one that does not. A profile with no model runs on the one that a person last
  picked in maki's own interface, which a headless turn never changes. So it can change
  between two turns of one session (measured), and a profile should name its model. When
  none was picked, maki takes the `default_model` of its own config, and then any model
  it has a key for (its help).
- **The `result` record's text is not the reply.** It runs the model's messages
  together, with nothing between them: what it said before each tool call too, and even
  the half of a message that was lost with its connection and sent again. So the adapter
  builds the reply from the `assistant` records: what the model wrote after its last
  tool call. When the output limit cuts a message off, maki asks for the rest, which
  comes in a record of its own, and the adapter joins the two. A reply that has its
  status is finished. When a plugin's stop hook then keeps the turn going, which the
  stream does not say, what the model writes next is a new reply.
- **A compaction's summary looks like a message of the model's.** When a session fills
  80% of the model's window (by default), maki has the model sum it up and goes on from
  the summary, at the start of a turn or in the middle of one. The summary is an
  `assistant` record that nothing marks, with `--include-partial-messages` and in
  maki's mode for the Claude Code SDK too. Joined to the reply, it would reach the
  sidekick inside a brief, or the pull request inside a review, with a valid status at
  its end. Only the result's `num_turns` tells: it does not count a summary, nor the
  first try at one that came back empty or cut off, for which maki asks again. So the
  adapter knows how many of the messages are summaries, but not which.
  - A summary calls no tool, and a message of the model's follows it. When every message
    like that is a summary, the reply is what the model wrote last. That is so in nearly
    every turn: such a message is otherwise one that was cut off, or one that a stop hook
    or a background task followed.
  - When the turn has one of those too, the adapter cannot tell the summary from, say,
    the first half of the reply. It returns no reply, and says why, and the loop has the
    model write the reply again, whole. The last message alone would not do: it can be
    the second half of a brief, with a valid status.
  - The model's last message can be empty, or hold only its thinking, and maki then ends
    the turn (measured). The last text can then be the summary, whose own last lines can
    be a valid status, so here too the adapter returns no reply.

  In each case a notice says that maki compacted the session, because the log shows the
  summary among the role's own words. The size of the requests does not tell where a
  summary is: when a first prompt alone fills the window, the request for the summary is
  the smaller one. `MAKI_DISABLE_AUTOCOMPACT=1` turns compaction off, but a session that
  outgrows the window then fails, where it would have gone on.
- **Success does not mean finished.** maki asks for the rest of a message 3 times. When
  it is still cut off then, maki gives up, and its `result` record says `success`, with a
  `stop_reason` of `max_tokens`. A failed model call is a `result` record that says
  `error`, with the error as its text, and an exit status of 0.
- **A failed model call is tried again without limit** when the server or the
  connection failed: 878 requests in 60 s against a server that always answered 500,
  with the wait between them set to 40 ms at most. By default the wait grows to at
  most a minute, so a turn would hang for as long as its provider is down, in a run
  that still says it is running. The adapter logs each retry as a notice, with the
  error, and when a turn has done nothing else for 10 minutes, some 28 tries at the
  default waits, it has kingpin stop maki, which saves the turn. The turn then fails
  with the error, as it does under the other harnesses, and the run stops and says so.
  Any message or tool result starts the 10 minutes again.
  - **A wait counts as soon as maki announces it.** A server that is overloaded or
    limits the rate can name the time to wait. maki waits that long, up to an hour, and
    its stream is silent meanwhile (measured with a 429 and a 503). When the wait goes
    past the 10 minutes, kingpin stops the turn at once, and the error says how long
    maki was to wait. maki itself gives up on a rate limit that names no time, after 5
    tries (its docs).
  - **One call counts for 3 minutes at most.** maki gives up on a connection that
    nothing has come over for 2 minutes (by default), and lets one that data comes over
    run on (measured, with a shorter limit). So a call that failed after 11 minutes was
    getting an answer: it is one message that was cut off, and maki asks for it again.
- **A turn that was not saved can say `success`.** When maki cannot write its session,
  for example in a directory it may not write to, the `result` record and the exit
  status are those of any finished turn, and only a line on stderr says so (measured,
  and in its docs). The adapter reads that line and fails the turn. The role's next turn
  would otherwise know nothing of this one, and after a session's first turn there would
  be no session: maki would refuse to resume it, and so would every `kingpin resume`.

Taking over works as it does in the others (measured, in the full-screen view): maki's
own interface opened a session that only headless turns had written, and answered from
them, and the next headless turn acted on what a person had decided there.

### Harness-specific configuration does not travel

`~/.claude/CLAUDE.md`, `.claude/skills/` (for example `/deepreview`) and Claude Code
hooks are Claude Code configuration, and another harness cannot be counted on to
read them. A role must behave the same in every harness, so its instructions live
in kingpin's prompt files. Anything such a rule requires of the workflow, for example
a comment on the PR after every round, kingpin does itself.

### What does reach a worker

Some of the user's and the repository's configuration does reach a worker, and
part of it works against a run:

- **Repository instructions.** Each harness loads the files in the table above.
  Their build, test and style rules are wanted. Their workflow rules are not: a
  repository's `AGENTS.md` may tell an agent to create a worktree, to open the PR and then
  remove the worktree, and to hold the task until the PR merges, and
  `~/.claude/CLAUDE.md` may tell claude to comment on the PR after every round. kingpin
  does all of that itself. So the fixed part of every prompt says what kingpin does,
  and that this replaces any instruction to do it (see
  [Prompts per pairing](#prompts-per-pairing)).
- **Claude Code hooks run under `claude -p`.** Measured with
  `--include-hook-events`: SessionStart, UserPromptSubmit, PreToolUse, PostToolUse
  and Stop hooks all ran. The guards are wanted. Two hooks need care:
  - `skill-router.sh` matches patterns in the prompt, such as "open a PR" or
    "address … comments", and tells the agent that it must invoke a skill.
    `/open-pr` pushes, opens a PR and removes the worktree. An issue's own text can
    match. kingpin sets `$KINGPIN_RUN` and `$KINGPIN_ROLE` in every worker's
    environment, and a hook sees them (measured), so the router should exit when
    `$KINGPIN_ROLE` is set. That is a change to the hook, in the workspace repo, and
    it has to land before a claude worker runs under this tree.
  - `reap-scratchpads.sh` deletes a claude session's scratch directory when its
    process exits. Measured: its log shows the scratch directory of each of 5 probe
    sessions deleted after a turn, and deleted again after later turns of the same
    session. So a claude worker's scratch files do not last from one turn to the
    next, as is already true of ship_issue.py's turns. The fixed part of the prompt
    says so: what a later turn needs goes in the reply or in the worktree.
- **pi, hax and maki run no Claude Code hooks**, so `pretooluse-aws-guard.sh` and the
  other guards do not cover those workers, and none of the three asks before it runs
  a command (see [Permissions](#permissions)).
- **maki loads the project's `.maki` directory:** its plugins, its MCP servers, its
  allow rules and its `.env`. maki leaves these out until a person has said to trust
  the checkout, and a linked worktree counts as a checkout of its own (its docs), so
  in a run they would not load. The adapter therefore passes `--trust`, which
  records nothing, as it passes pi's `--approve`. Code that the branch has there then
  runs as each turn starts, a reviewer's too, as a project's Claude Code hooks do
  under claude, and `kingpin review` can be given another person's branch. The
  alternative is maki's trust policy, a `trust = { paths = {…} }` in the person's own
  `~/.config/maki/init.lua`, which loads `.maki` in the folders it names, without the
  flag and headless too (measured). With it a person would decide per folder, but
  whoever has none would have the project's configuration left out, with no more than
  a line in the turn's `stderr.log`. A `.maki/init.lua` that does not load fails
  every maki turn under `--trust`, with its error in the run's stop.
- **maki's skills:** it offers its model the ones in `.claude/skills` and
  `~/.claude/skills` (its docs), which the fixed part of the prompt covers.
- **maki's memory is left out.** maki tells its model to save what it learns with a
  `memory` tool, keeps the notes by directory, and names their tags to every new
  session there (measured). A run's roles share the run's worktree, so a reviewer in a
  fresh session would be offered what the lead, the sidekick and earlier reviewers
  wrote, and would no longer be independent of them. The adapter passes
  `--disallowed-tools memory`, which takes away the tool, for subagents and scripts
  too, and the tags (measured). In a takeover a person's maki has it.

## Concepts

- **Profile:** a harness, a model ID in that harness's own syntax, an effort, and
  optional extra flags. For example, `opus` is `claude` + `opus` + `high`.
- **Role binding:** each run binds the lead, the sidekick and the reviewer to
  profiles. The reviewer is a fresh session every round, as in ship_issue.py, so it
  is independent of the lead's context even when both are bound to one profile. A
  run can leave the sidekick unbound: its lead then does all the work, which is
  ship_issue.py's shape, and the baseline when a pairing is evaluated.
- **Run:** one issue taken through the loop, or one existing PR through its review
  steps. The issue can be on GitHub or written locally
  ([Starting without a GitHub issue](#starting-without-a-github-issue)). A run is a
  directory.
- **Session:** one harness conversation. Its first turn creates it; later turns
  resume it by ID.
- **Turn:** one prompt to a session and the work the harness does until it replies.
  A turn is one harness process.
- **Status:** the JSON block that ends every reply. It tells kingpin what happens
  next.
- **Brief, report, findings:** what the roles pass to each other. They never pass
  transcripts.

## Architecture

One rule carries the whole design: **a worker's turn ends with a status, and kingpin
decides what runs next.** A question for a person, a brief for the sidekick, the
sidekick's report, a failing check and a review finding all travel the same way, as
the end of one turn and the start of another.

```mermaid
flowchart LR
    person[person]
    gh[GitHub]
    kp["the loop<br/>kingpin ship or kingpin resume"]
    lead[lead harness]
    side[sidekick harness]
    rev[reviewer harness]
    dir[(run directory)]
    person -->|answers, steering| kp
    kp -->|events, questions| person
    kp -->|issue, answers, reports, failing checks, findings| lead
    lead -->|status and its text| kp
    kp -->|brief| side
    side -->|report| kp
    kp -->|whole PR, or the change since a ready verdict| rev
    rev -->|findings| kp
    kp -->|push, PR, round comments| gh
    gh -->|check results| kp
    kp -->|state, events| dir
```

The roles exchange no messages directly: every hand-off goes through the loop, one
turn at a time. [Processes](#processes) lists every process, and
[Delegation](#delegation) shows one task in order.

### Components

```
cmd/kingpin         ship | review | resume | status | watch | steer | answer | cancel
internal/profile    profiles, role bindings, prompt sets
internal/harness    Open(profile) → Session; adapters: claude, pi, hax, maki; stopping a turn
internal/run        the run directory: run state, session IDs, events, turns, rounds, the inbox, the lock
internal/status     the status that ends every reply: parsing and validation
internal/review     the review contract, ported from ship_issue.py; the lead gets its passes too
internal/flow       the loop: each status and what follows it, the wait for checks, every push and PR comment
internal/console    the --plain console, and the one-line event renderer that `watch` and the view share
internal/tui        the full-screen view: ship, review and resume on a terminal, and watch
internal/notify     the notify command, which tells a terminal such as Pigeon what a run is doing
internal/git        the worktree and branch, every push, checks on what agents committed
internal/github     the issue, the PR, its changed files, comments and checks, through gh
```

### Processes

| Process | Started by | Lives for |
|---|---|---|
| the loop: `kingpin ship` or `kingpin review`, or `kingpin resume` after one of them exits early | a person or a script | until the run stops or the process exits |
| a worker: one harness process, e.g. `claude -p --resume <id> …` or `pi -p --mode json --session <id> …` | the loop | one turn |
| `kingpin status`, `watch`, `steer`, `answer`, `cancel` or `prune` | a person or a script | one command |
| the config's notify command, e.g. `pigeon hook kingpin running` | the loop | one notice, at most 5 s |

A run has at most one worker at a time. Each harness also runs its tool commands,
such as shells and test runs, as its own children. The only live connection is the
pipe between the loop and the worker it started. kingpin's other commands reach the
loop through the run directory.

### Core types

```go
type Profile struct {
	Harness string   // claude | pi | hax | maki
	Model   string   // in the harness's own syntax: "opus", "opencode/deepseek-v4-pro"
	Effort  string
	Args    []string // extra harness flags, passed through unchanged
}

type EventSink func(Event)

// Open returns the session with the given ID in dir, or a new one when id is
// empty. It starts no process. It is the only code that knows a harness's flags
// and stream format.
func Open(p Profile, dir, id string, sink EventSink) (Session, error)

type Session interface {
	// Turn runs one harness process: it sends prompt, passes the harness's events
	// to the sink, and returns when the process has exited. The first Turn of a new
	// session creates the conversation; every later one resumes it by ID.
	//
	// The error is nil only when the harness's stream says that the turn finished:
	// an exit status does not say (see Stopping a turn). Cancelling ctx stops the
	// turn, and Turn then returns ctx's error. The session stays resumable.
	Turn(ctx context.Context, prompt string) (Result, error)

	ID() string // stored in the run directory as soon as it is known

	// ResumeArgs is the command that opens this session in its harness's own
	// interactive interface, for a person (see Watching and steering a run).
	ResumeArgs() []string
}

type Result struct {
	Text           string  // the final assistant message; the status is the JSON block that ends it; empty when the stream does not say what it is
	Usage          Usage   // what this turn cost: the turn's own figures, never the session's
	SessionCostUSD float64 // what the session has cost so far, this turn included
}

// Event is one line of a harness's JSON stream, normalized, or one decision kingpin
// makes. Every adapter emits the same kinds, so the event log, `kingpin status` and
// cost accounting do not depend on the harness.
type Event struct {
	Time      time.Time
	Run       string
	Role      string // lead | sidekick | reviewer
	Turn      int
	Step      string // the step the loop last entered
	Round     int    // the round that step began in
	Task      int    // the brief the sidekick works on, from the delegation to its report
	Questions int    // the question set a questions or answers event is about
	Kind      string // text | tool_call | tool_result | usage | notice | error | done
	Text      string
	Tool      string
	Input     string // a tool call's argument whole, when Text cuts it short; a denied call's too
	Lang      string // the language that argument is in: bash for a shell command, python for a script
	Usage     *Usage
}
```

The loop fills in Run, Role, Turn, Step, Round and Task; an adapter leaves them
empty. Questions is set only on a question set's two events, the questions and
the answers: its number is that of the lead's turn that asked, so a reader finds
the set in `questions/<n>/` and the reply that asked in `turns/<n>/reply.md`. Step and Round say where in the run an event happened, as the loop moved
through it, not as `run.json` says now: the loop records its next step before it
logs what ends the current one, so the pull request is filed under the publish step
that opened it, and a fix's push and comment under the round they fix, though the
round has moved on by the time they are logged. A run recorded before these fields
existed has none of them.

A tool call's Text is its argument on one line, cut at 300 bytes, which is what a
line of the console or of `kingpin watch --plain` has room for. When that cuts the
argument short (in four runs on 2026-12-07 and 08, 114 of 498 calls were
cut at 300 bytes, and more were on several lines, which Text joins), the adapter
keeps it whole in Input, up to 64 KiB, so that
[the full-screen view](#the-full-screen-view) can show what the worker ran. A
tool's output stays a line and a count of the rest: in the same four runs the
output came to 200 to 550 KB a run, two to four times the size of the event log,
and the turn's stream in `turns/<n>/` has all of it.

A usage event and a Result carry the turn's own cost, so `run.json` adds them up
per role. pi, hax and maki report a turn's cost, but claude's `total_cost_usd` is what
the session has cost over every `--resume`. On 2026-12-08 a lead on claude
2.1.339 reported $9.48, $29.26 and $30.73 for its three turns, and `run.json` added
them up to $69.47 for a session that had cost $30.73. So `sessions.json` keeps each
session's figure as of its last finished turn, the next turn's Spec carries it back,
and the claude adapter subtracts it from the total. A turn that was stopped before
it finished leaves no result, so the next finished turn's cost includes it.

### The run directory

A run's state lives in files under `$XDG_STATE_HOME/kingpin/runs/<run-id>/`, by
default `~/.local/state/kingpin/runs/<run-id>/`. There is no daemon, so any `kingpin`
process can pick a run up from its directory:

```
run.json        issue number (none for a local issue), repo, worktree, branch, base (the base branch), PR, publish (pr, branch or local), base_why (for a local run, why kingpin chose the base), title (in a review run of a branch, what the branch is for: its title), role bindings, prompt set, harness versions; the loop's step and round, the turn in flight (role, PID, start time), the ready review a person last reopened the run after (reopened), the checks kingpin asked GitHub to run again (rerun), the rejections of a fix that made no commit (rejected), a person's dismissals waiting for the review step (dismissal), and the base branch's .kingpin.yaml as the last checks step read it (local_checks)
issue.md        the issue's title and body: fetched from GitHub, or as a person wrote it
description.md  the description of a run with no pull request; in a review run of a branch, issue.md's body with the decisions
sessions.json   role → harness session ID, and what the session had cost when its last turn finished
events.jsonl    every normalized event, and every decision kingpin makes
turns/<n>/      one turn: its role, prompt.md, reply.md, and the harness's stream as it came
rounds/<n>/     the checks and any check fixes, findings.json (the commit the review read, the findings the full_reviews rule exempts, the findings a person dismissed, and, after a reopen, what the review covered and which findings are on older code), the review comment, the fix comment; in a run with no pull request, the round's comments under comments/
checks/<commit>/ <name>.log and <name>.json for each of .kingpin.yaml's checks on that commit, a set-aside rejected check as <name>.t<turn>.json and .log; checks/running.json is the check that is running
questions/<n>/  the lead's questions (questions.json), the answers kingpin took itself in an unattended run (auto.json), and a person's answers (answers.json)
inbox/          messages, answers and a cancel request from other kingpin processes
loop.lock       held by the process running the loop, for as long as it runs; holds its PID
```

A run has two names. Its ID, `<repo>-<what it works on>-<YYYYMMDD-HHMMSS>`, names
its directory, and describes the run wherever it goes: `$KINGPIN_RUN`, the PR body,
and the markers by which kingpin finds its own PR comments again. Its code, four
characters such as `K7QX` kept in `run.json`, is what a person types: kingpin names
the run by it in what it shows, and `--run` takes it in any case. A code is drawn
at random from the 32 letters and digits that do not look alike (no I, O, 0 or 1),
as Hangman's request codes are, and it has a letter in it, so that it never reads
as an issue's or a PR's number. Unlike Hangman's, a code is never reused: a run's
directory is kept after the run ends, and a person goes back to it, so a code that
a later run took over would point `status`, or `cancel`, at the wrong run. That
holds after `kingpin prune` deletes a run too: it adds the run's code to
`retired-codes`, beside the run directories, which kingpin never draws a code from
again, so a code in a person's scrollback or `$KINGPIN_RUN` never names a later
run, and `--run` with it says that prune deleted the run. A code is unique only
among the runs under one state directory, so it never goes in the PR. A run made
before codes has none, and kingpin names it by its ID.

Only the loop writes `run.json`, `sessions.json` and `events.jsonl`, so they need
no lock of their own. Every other kingpin process reads them, and writes only to
`inbox/`, by renaming a finished file into place, so the loop never reads half a
message.

kingpin fixes a session's ID before its first turn where the harness allows it
(claude's, pi's and maki's `--session-id`), so resuming them never depends on parsing
the harness's output. ship_issue.py does the same for claude and pi. hax has no such
flag, so its adapter records the ID from the `session` record that opens hax's
`--json` stream (hax-sessions(5)), which comes before any of the turn's work.

A run's directory is kept after the run ends, because evaluation reads ended runs
(see [Evaluating a pairing](#evaluating-a-pairing)); a person deletes old ones with
`kingpin prune`. It holds every harness stream, so it grows with the run. On the
dev VM the home directory is on a 20 GB disk, which was full on 2026-12-04, and
with it full pi could not start: point `$XDG_STATE_HOME` at a larger disk there. A
worktree takes far more: on the dev VM on 2026-12-09, the 10 run directories took
0.3 to 22 MB each, and the 3 worktrees still on disk 216 to 279 MB each.

`kingpin prune --older-than <age>` deletes the runs that have ended and whose last
event is older than the age, such as `2w`, `7d` or `36h`. The last event is the
one that `kingpin status` lists, so the list shows which runs a prune takes; a run
with no event counts from when its `run.json` was last written. Of an ended run,
prune deletes only the directory. The run's end has already removed its worktree,
or kept it because it held work that origin lacks, and its path may be a later
run's by now: setup never makes a worktree where one is, but it makes one where an
earlier run's was. On the dev VM on 2026-12-09, an ended run and a running one
named the same worktree and branch, after the issue was shipped a second time.

`--incomplete` takes the runs that have not ended too. Prune takes each run's lock
first, as `kingpin cancel` does, so it never touches a run that a loop is running,
and no loop starts on a run while it goes. Then it does what `cancel` does with no
loop running: it stops the worker, and the `.kingpin.yaml` check, that a loop which
died left running, and removes the worktree, and a ship run's local branch, unless something in them is
uncommitted or unpushed. A local run's branch stays, because it holds the work
(see [Without a remote](#without-a-remote)). A run whose worktree stays is kept,
and not ended, for `kingpin resume`: it is the record of that work. A worktree that several runs name
is the newest one's, and so is a PR, so prune leaves the worktree and the PR of a
run that a newer run names as they are, and gives no `gh pr close` command.
When `checks/running.json` cannot be read, or prune stopped the check but cannot
remove the record, prune keeps the run, with a note that says what failed, and
does nothing else to it.

Prune deletes a run in three steps: it retires the code, renames the directory to
`.deleting-<id>`, which takes the run out of every listing at once, and removes
it. A prune killed part way leaves the dot directory, which the next prune removes.
`--dry-run` makes the same checks, `git status` and the unpushed count included,
says what prune would do, and changes nothing.

### Turns and statuses

Every reply a worker gives ends with a status: one fenced JSON block, the last
thing in the reply. The text before it is for whoever reads the reply next. A
lead's hand-off to the sidekick looks like this:

````
<the brief, as free text>

```json
{"status": "delegate"}
```
````

| Role | Status | It also carries | The loop then |
|---|---|---|---|
| lead | `questions` | the questions, each with its options, which kingpin letters A, B, C, …; the letter of the option the lead recommends (`recommended`) and why; and what a wrong guess would cost | waits for a person; the answers are the lead's next turn ([Questions for a person](#questions-for-a-person)) |
| lead | `delegate` | in Implement, optionally the pieces of the plan the brief covers (`pieces`); the reply's text is the brief | runs one sidekick turn with the brief; the report is the lead's next turn ([Delegation](#delegation)) |
| lead | `keep` | why the lead keeps the piece kingpin asked it to brief, and optionally which pieces it keeps (`pieces`) | logs the decision at once, and asks for the next piece's brief ([Delegation](#delegation)) |
| lead | `ready` | its decisions, and with a sidekick bound, who does each piece of the plan (`work`), in the order of the work: the sidekick, or the lead, which says why it keeps the piece. The reply's text is the plan | logs who does each piece ([Delegation](#delegation)), and starts Implement |
| lead | `done` | a PR title, a summary, the requirement map, its decisions, and what its Paths pass found: the number of code paths, and each untested one with the lead's reason | shows what the Paths pass found, and publishes ([What done means](#what-done-means)) |
| lead | `fixed` | a map from each failing check or finding, and from a person's request or a conflict with the base branch, to the commit that fixes it, to the PR's description when its fix is there, or to the reason for rejecting it; and when the description changes, its corrected summary and requirement map | pushes, corrects the description, and posts the map ([Correcting the description](#correcting-the-description)) |
| sidekick | `done`, `blocked` or `failed` | its commits, what it verified and how, its question when blocked | gives the reply to the lead as the report |
| reviewer | `reviewed` | the findings with their severities, the coverage table, the `claims checked` and `code paths` counts, and every untested path, as a finding or with the reason it is not one, and every change in behavior the change makes, with where a text states it or as a finding | validates them, posts the review, computes the verdict |

The step decides which statuses a lead's turn may end with: `ready` in Clarify,
`done` in Implement, `fixed` in a fix, and `questions` or `delegate` in any of them.
In Implement, while kingpin asks for the brief of a piece that the plan gives the
sidekick, `keep` takes the place of `done`.

kingpin validates each status against the schema for its role and step. A reply
with no valid status gets one more turn, in the same session, that names what is
wrong, as ship_issue.py sends back a malformed review. A second failure stops the
run.

So the correction names every problem at once. A value of the wrong type is named
by its path in the block, with what kingpin reads there: `decisions[1]: a string,
where kingpin reads an object: {"decision": "...", "why": "..."}`. kingpin reads
the rest of the block past it, and the status's own checks run on what it read.
Before this, the first value of the wrong type ended the checks, and the decoder
names only that one. On 2026-12-09 one run's lead gave its decisions as
strings. The correction named only the first of them, and the corrected reply then
failed on its work list, whose items used field names of their own: a second
failure, on a problem that the first correction never mentioned.

Beside a problem, the correction also names each field kingpin does not read, with
the fields it does: `work[1]: kingpin does not read "owner" or "title"; it reads
"piece", "by" and "why"`. Such a field is no problem in itself, and a status that
is otherwise valid is taken as it is. Beside a problem it may be the cause. In
that run each piece had `title` for `piece` and `owner` for `by`, and kingpin said
only `work[1]: no piece` and `work[1]: "by" must be "lead" or "sidekick", not ""`.

`delegate` is the exception: there, a field kingpin does not read is a problem of
its own. The sidekick gets the reply's text and nothing in the block, so what the
lead puts in such a field never reaches it. The correction says so, and gives the
block back with the pieces the lead named: ``delegate: the sidekick gets your
reply's text, before the status block, and nothing in the block: write the whole
brief in the reply's text, and end with `{"status": "delegate", "pieces": [4]}` ``.
In that run, once resumed, the lead gave each of its five briefs a `brief` field.
The first two held a summary beside the brief. Then a compaction's summary read
`The delegate format I used: {"status": "delegate", "pieces": [n], "brief": "..."}`,
and the next three held the whole brief, 11 to 15 KB each, while the reply's text
was a line or two, 138 to 411 bytes: all the sidekick got. It reported each one
blocked, with no brief to work from. The lead did one of those pieces itself, and
had started on the next when a person's message told it where the brief goes. Its
next brief, 13 KB of text with only the status and the piece in its block, reached
the sidekick whole.

Each problem is given once, and a problem that several items of a list share is
given once for all of them, naming the items: `work[1] to work[9]: no piece`. The
rejected event and the reason the run stops carry the same list. In that run they
had repeated both problems for each of the plan's nine pieces, eighteen in all, as
one line in the full-screen view.

The correction also shows the status block that the reply is to end with, as the
step's first prompt shows it: the one that ends the lead's step, or the sidekick's
report (see [Prompts per pairing](#prompts-per-pairing)). A correction of a
`questions`, `delegate` or `keep` status shows none, because its problems name what
it lacks. In Implement, while kingpin asks for a brief, `done` cannot end the step,
and its block is not shown.

The corrected reply takes the place of the one kingpin sent back, its text as well
as its status, and every correction ends by saying so. kingpin uses the text of the
reply it accepts: a `delegate`'s brief, the context that a person reads beside the
questions of a `questions` status, a `ready`'s plan, the sidekick's report and the
reviewer's notes. So a correction of a `delegate` says that the sidekick has seen
none of the brief and asks for the whole of it again, a correction of a `questions`
status asks for its context again, and a review that is sent back is asked for its
notes again. Before this, a correction ended "Do not redo work that is done. Reply
again, and end with the corrected status block", and a correction of a `delegate`
said nothing of its brief. On 2026-12-09 one run's lead ended a brief of
1,955 words with a block whose `pieces` held strings. Its corrected reply was the
block, after "The brief above is unchanged" and a sentence on the piece it covered.
Those 29 words were the brief the sidekick got. It wrote the docs that the sentence
named, and the lead wrote the tests the brief had asked for itself.

A turn can also finish with a reply that the harness cannot tell from the rest of its
stream, as maki's can after a compaction ([maki, added since](#maki-added-since)). The
role may have written a good reply, so it is not told that its status was wrong. It is
told that kingpin has neither the text nor the status, and why, and to write the whole
reply again with the status that it had: a lead that had sent a brief must not take
the block that ends the step, which is shown for its form, for the one to send. This
counts as the one more turn that a reply gets.

One format serves every harness. claude's `--json-schema` is not used. Measured: it
works on each turn of a resumed session, but the reply is then the JSON alone,
without the text that a brief, a report and a review consist of, and claude would
be the one harness with a path of its own.

### Delegation

The lead delegates by ending its turn with the status `delegate`. The text of that
reply is the brief. The loop runs one sidekick turn with it, and starts the lead's
next turn with the sidekick's report. To the lead, a delegation is a question it
asked and got answered: between the two turns its session waits, with no process
running.

```mermaid
sequenceDiagram
    autonumber
    participant kp as the loop
    participant lead as lead harness
    participant side as sidekick harness

    kp->>lead: turn with the plan, to implement it
    lead-->>kp: turn ends with status delegate, its text is the brief
    kp->>side: turn with the brief
    side-->>kp: events as they happen
    side-->>kp: turn ends with status done, its text is the report
    kp->>lead: turn with the report, the commits made, the state of the worktree
    lead-->>kp: turn ends with another delegate, or with done
```

Rules:

- **One sidekick session per run**, resumed for every brief, so the sidekick keeps
  its context and can reuse its provider's prompt cache.
- **One writer at a time.** While the sidekick works, the lead has no process, so
  the two never change the worktree at once.
- **Briefs and reports only.** The lead never sees the sidekick's transcript. The
  two share a worktree, so in its next turn the lead can read the diff and run the
  tests itself, and it can do a piece of work itself instead of delegating it. That
  needs no protocol.
- **The plan says who does each piece, and a person sees it.** Whether to delegate
  is the lead's decision. With a sidekick bound, `ready` lists each piece of the
  plan and who does it, and a piece the lead keeps says why. kingpin rejects a
  `ready` without that list, like any invalid status. It logs a `plan` line for
  each piece as the lead's Clarify turn ends, while a message can still change the
  split, and warns when no piece goes to the sidekick. It warns again when
  Implement ends with no brief sent in it, whatever the plan said, and the line
  that ends a ready run counts the run's briefs. Before this, the decision
  was only a sentence in the plan: on 2026-12-07 one run's lead wrote "I'll
  do it myself: a brief would be longer than the change", the console cut the
  plan's line off before that sentence, and the run sent its sidekick no brief.
  The plan's lines are numbered, so that a person can follow the pieces by number.
- **kingpin holds the lead to the plan, a piece at a time.** In Implement, kingpin
  asks the lead for the brief of each piece the plan gives the sidekick, in the
  plan's order. Implement's first prompt names the first such piece, and each
  report names the next, so the lead decides about each piece when it comes up,
  and not once for the whole step. The lead writes the brief and ends with
  `delegate`, which may name the pieces the brief covers, in any order. Or it ends
  with `keep` and says why it does the piece itself, or why the piece is not
  needed. kingpin logs a `plan` line for each keep as the turn ends. A piece is
  done when the sidekick reports `done` on a brief for it. When the sidekick
  reports `blocked` or `failed`, the piece stays open, and kingpin asks for its
  brief again. kingpin sends back a `done` while a piece is open, as an invalid
  status. Once no piece is open, Implement goes on as it does without a plan for
  the sidekick: the prompt that follows the last piece says that kingpin asks for
  no more briefs, that the sidekick is still there for work that is left or found
  from then on, and where a brief goes. Until 2026-12-10 that prompt was headed "No
  piece is left for the sidekick", and told the lead to finish the pieces it kept.
  Across 12 runs on 2026-12-09 and 12-10, one brief of 34 came after it,
  though by the harnesses' own figures the leads' turns from it to the end of
  Implement cost $74.11 of the leads' $216.08: in one run the lead found a bug and
  a slow query in that turn, and fixed and tested both itself, in an hour.
  Before kingpin asked for each brief, it only warned: in four runs that
  ended on 2026-12-07 and 08, the sidekick got one brief in all. The one run
  whose plan gave the sidekick work planned two pieces for it and sent no brief,
  and the warning came only as Implement ended, when the lead had done the work.
- **The brief is the reply's text, and nothing else reaches the sidekick.**
  kingpin sends the sidekick the text before the status block, and sends back a
  `delegate` whose block holds a field other than `status` and `pieces` (see
  [Turns and statuses](#turns-and-statuses)). Before this, kingpin took such a
  field without a word: on 2026-12-09 three briefs reached a sidekick as the line
  or two before the lead's block, and the sidekick, with nothing to work from,
  seemed to the person running the run to turn the work down. Every request for
  a brief says where the brief goes, and shows `delegate`'s block, since a session
  that compacts its history can lose the fixed part that says it (see
  [Prompts per pairing](#prompts-per-pairing)). The line that sends a brief
  counts its words, so that a brief of a line or two stands out:
  `brief 2 goes to the sidekick, for piece 3 of the plan (412 words)`. The three
  that went wrong would have shown 27 to 73 words, and the lead's next brief 1801.
  A brief that kingpin sends back comes again whole in the corrected reply, and
  the correction says so: the sidekick gets the text of the reply kingpin accepts.
- **kingpin adds what it can see.** To the report it adds the commits made since
  the brief and whether the worktree is clean, so the lead does not have to take
  the report's word for either.
- **Questions go through the report.** A sidekick that needs an answer ends its turn
  with status `blocked` and the question. The lead answers in its next brief, or
  asks a person (see [Questions for a person](#questions-for-a-person)).
- **`delegate` is valid in any lead turn**, Clarify included: a lead can hand the
  reading that its plan depends on to a stronger sidekick.
- **The lead cannot interrupt a task.** It sees the report and decides then.
  Cognition's Opus lead tended to micromanage its sidekick, and v1 does not give a
  lead that lever. A person has it (see
  [Watching and steering a run](#watching-and-steering-a-run)), and a person's
  message to the sidekick is added to the report, so the lead learns of it.
- **Delegations are bounded.** A run stops after `--max-tasks` of them (default 20,
  a first guess), so a lead and a sidekick cannot hand work back and forth without
  end.

### Why a hand-off is a turn boundary

An earlier draft had the lead run `kingpin delegate`, `await`, `cancel` and `steer`
from its shell tool, with the sidekick's turn in a detached task process. A turn
boundary does the same job with less:

- **The loop already has the mechanism.** A person's answer, a failing check, a
  finding and a sidekick's question each travel as the end of one turn and the start
  of the next. Delegation adds one status, not a second mechanism.
- **Nothing polls.** A lead that waits on a task from its shell is bound by the
  shell tool's timeout, which differs in every harness ([Deferred](#deferred) has
  the numbers), so it has to poll, each poll a model step, with its harness process
  open throughout. Between turns, waiting costs nothing.
- **Nothing runs detached.** There is no task process, no lock per task, no check
  on which role runs a command, and no permission rule that lets a harness run
  `kingpin`. A closed terminal leaves nothing running.
- **One writer in the worktree**, where the draft had the lead free to edit while
  the sidekick did.

What it gives up: the lead cannot work while the sidekick does, and cannot correct
a task part-way. Its provider's prompt cache may expire during a long task; what
that costs against a polling lead is not measured. And a session that a person runs
in a harness's own interface cannot be a lead, because nothing routes its
hand-offs. [Deferred](#deferred) says what bringing each back would take.

### Stopping a turn

kingpin stops a turn when a person steers its role, presses Ctrl-C or takes over,
on `kingpin cancel`, and when the loop itself is told to exit. All of these use one
procedure, built on what the harnesses do when signalled. Measured: each harness
was running `python3 -c "import time; time.sleep(N)"` from its shell tool when the
signal arrived, and the signal went to the harness's process group, which held only
the harness. Each cell is from one or two runs.

| | claude 2.1.337 | pi 1.8.0 | hax 0.7.0 | maki 0.8.2 |
|---|---|---|---|---|
| Its shell command runs in | a session of its own | a session of its own | a session of its own | a session of its own |
| SIGTERM | exits 143 in 1.2 s; command killed; no `result` record | exits 143 in 0.1 s; command killed; the session file ends with an `aborted` message | writes a `result` record with outcome `interrupted`, exits 130 at once; command killed | writes a `result` record with `stop_reason` `cancelled`, exits 143 in 0.1 s; command killed, a subagent's too |
| SIGINT | writes a `result` record with subtype `error_during_execution`, exits **0** in about 1.2 s; command killed | dies of the signal at once; **the command keeps running** | not tried; hax(1) documents it like SIGTERM | like SIGTERM, but exits 130 |
| SIGKILL | **the command keeps running** | not tried | not tried | **the command keeps running** |
| The next turn has the conversation | after each of the three | after SIGTERM and after SIGINT | after SIGTERM | after SIGTERM and after SIGINT; after SIGKILL, without the killed turn |

From that:

- **SIGTERM is the stop signal**, sent to the harness. Each harness then kills the
  command its shell tool is running and exits, and its session resumes with the
  conversation intact. SIGINT is not used: pi dies of it at once and leaves the
  command running. ship_issue.py sends SIGINT on Ctrl-C, so it leaks that command
  when the turn is pi's.
- **A signal to the harness's process group does not reach its shell commands**,
  because each harness runs them in a session of their own. So before it signals,
  kingpin lists the harness's descendants. If the harness is still running 10 s
  after SIGTERM (ship_issue.py's grace), kingpin sends SIGKILL to it and to every
  listed process that is still alive.
- **The stream decides how a turn ended, never the exit status.** claude exits 0
  after SIGINT. pi exits 0 when the model call fails (measured: a provider's 429,
  which the stream shows as `stopReason: error` in its `turn_end` record), and when
  it declines to resume a session from another directory. maki too exits 0 when the
  model call fails, and when the output limit cut the reply off. hax exits 130 after a
  stop that saved its work. A turn finished only when its stream ends as the
  [table](#what-each-harness-offers-headless) says a finished turn's does. Under maki,
  stderr must not say, either, that the turn was not saved
  ([maki, added since](#maki-added-since)).
- **Each harness starts in a process group of its own**, so a Ctrl-C typed at the
  terminal reaches kingpin and not the harness.
- **A stopped session is told so.** Its next prompt says that the turn was stopped,
  restates what the turn was for, and tells the agent to check for work that the
  stopped command left half done.

A process that left the harness's process tree before the stop, such as a database
that the agent started, is not found. The prompts tell agents to stop what they
start.

maki saves a turn to its session as the turn ends, also when it is stopped or its
model call fails. A maki killed at once, by the kernel for want of memory or with the
machine, saves nothing of it (measured with SIGKILL, and in its docs). What the turn
did in the worktree is still there, but its prompt is gone from the session, with the
answers or the findings that it carried. The same goes for a turn that maki never
started, because another maki has the session open or a plugin does not load. Such a
turn's stream has no `result` record. Two kinds of turn have one and are not saved
either (measured): one whose prompt a plugin refused, whose `stop_reason` is `dropped`,
and one that maki could not write, which it says on stderr. After each of these, the
prompt that goes on from the turn repeats the lost one whole, as it does under every
harness for a session with no finished turn.

### Restarting a run

`kingpin ship` can exit before its run ends: its terminal closes, the machine
restarts, or the process is killed. The run directory holds what is needed to go on,
and `kingpin resume` goes on from it, in the foreground, as `kingpin ship` does.

- **One loop per run.** The process running the loop holds an exclusive lock on
  `loop.lock` while it runs. The kernel releases the lock when the process exits,
  however it exits, so the lock cannot go stale; Go opens files close-on-exec, so no
  worker inherits it. `kingpin resume` takes the lock, or names the process that
  holds it and exits.
- **The loop records where it is.** Before each step it writes the step and the
  round to `run.json`, and before each turn the turn's role, with the harness's PID
  and start time once it is running. A new loop starts at the step the old one was
  in.
- **A cut-off turn is resumed, not repeated.** The new loop first looks for the
  worker that the old one left: a process with the recorded PID and the recorded
  start time. The PID alone could by now be another process. If the worker is still
  running, the loop stops it, as under [Stopping a turn](#stopping-a-turn). It then
  resumes the session with a prompt that says the turn was interrupted and restates
  what the turn was for.
- **Outward actions are safe to repeat.** Pushing the same commits again changes
  nothing. Before opening a PR, kingpin looks for an open one from the run's branch.
  Every comment kingpin posts carries a hidden marker naming the run, the round and
  the comment's kind, as ship_issue.py marks its review comments, and kingpin looks
  for the marker before posting, so a comment posted just before a loop died is not
  posted twice.
- **GitHub shows a placeholder as written.** In a PR description or a comment,
  kingpin puts a backslash before each placeholder in angle brackets, told apart from
  formatting as the view tells them apart (see the full-screen view's Markdown):
  GitHub would hide a worker's `rounds_<a>_<b>` as HTML, and make the rest of its
  line bold after the `<b>`. Its own markers and `<details>` are HTML blocks, and do
  not change. An escaped body is unchanged by a second pass, so a description read
  back from GitHub compares equal to the one kingpin would send, and is not edited
  again.

**In the view.** The view of `ship`, `review` or `resume` stays open when its loop
returns on a run that has not ended, and its last line names the way on: `:resume`,
or `:resume <n>` after a stop at `--max-rounds`, with the limit that stop needs.
`:resume [rounds]` does what `kingpin resume` does, in the same process, which still
holds the run's lock: it saves `rounds` as the run's `--max-rounds`, as the flag
does, and starts a new loop on the run, which the view follows in the same timeline.
With no number, a run that stopped at `--max-rounds` gets one more round, and any
other run keeps its limit; a number under what the stop needs is refused, since the
loop would read the same review and stop again. A message typed before `:resume`
waits in `inbox/` and goes to the lead at the top of its next turn, as `--message`
does; the events list it as queued until then, and `:resume` says what it carries,
as in `Resuming the run, with 1 message for the lead…`, counting the messages that
an earlier loop read and kept for a turn that had not come. The view counts a loop
as running from the moment it asks for one: a loop that stops at once can return
before the view hears that it started, and its return stands. `kingpin watch` runs no loop, so there `:resume` shows the `kingpin resume`
command to run, or names the loop that runs the run.

On SIGHUP or SIGTERM, the loop stops the running turn before it exits, so a closed
terminal leaves no worker running. A loop that is killed outright cannot do that,
and the next loop stops the worker it left, as above.

A run ends in three ways: on a ready verdict; on `kingpin cancel`; and, not
ready, at Setup of a review run of a branch whose branch moved after the run was
created, since no resume could get past that (see [Reviewing an existing PR or
branch](#reviewing-an-existing-pr-or-branch-kingpin-review-prbranch)). kingpin then
removes the worktree, unless something in it is uncommitted or unpushed, in which
case it leaves the worktree and says why. Unpushed counts the commits that are not
on origin's branch, or, before the branch's first push, those past origin's base
branch: origin has the base's own history. With a ship run's worktree goes its local
branch, which then holds nothing that origin lacks; left behind, it would only make
the next run of the issue take the name `<branch>-2`. A local run's branch stays,
because it holds the work (see [Without a remote](#without-a-remote)). A review
run's branch is the PR's, and may have been there before the run, so it stays.
Origin's branch and the PR always stay: a person may cancel a run to finish its PR
by hand. After a cancel,
kingpin says how to close a ship run's PR: with
`gh pr close <url> --delete-branch` once no worktree holds the branch, and with
`gh pr close <url>` while one does, since gh could not delete a branch that a
worktree has checked out. For a ship run with no PR, it says
`the branch <branch> stays on origin; to delete it: git push origin --delete
<branch>`, unless nothing was pushed or the run was merged. Every other stop leaves the run stopped, not ended: its
worktree, its branch and its sessions stay, `kingpin status` shows it with the
reason, and `kingpin resume` goes on with it, with new limits or a message for the
lead when it is given them. After a fix of findings that pushed nothing,
`kingpin resume` can also accept the lead's rejections with `--dismiss` (see
[Settling a fix that pushes nothing](#settling-a-fix-that-pushes-nothing)).
Leaving a run, with a second Ctrl-C, `:q` or a closed
terminal, is such a stop: to abandon a run, cancel it. A run that ended ready is
the one ended run that can go on: a person can reopen it, for its lead to fix
findings that did not block, do what the person asks, or merge the base
branch in (see [Reopening a run after a ready verdict](#reopening-a-run-after-a-ready-verdict)),
until a person merges its PR (see
[Merging after a ready verdict](#merging-after-a-ready-verdict)).

### Settling a fix that pushes nothing

A fix of a review's findings that rejects every item and pushes nothing stops the
run. `run.json` records `rejected`: the round, the fix turn, and each rejected
item with the lead's reason. The stop's reason names both ways on:
`kingpin resume --run <code> --message '<what to do>'` has the lead fix them, and
`kingpin resume --run <code> --dismiss <findings|all>` accepts the lead's
rejections of findings. A plain resume gives the lead the prompt "Your fix made no
commit", with the open items; the lead fixes them or rejects them again.

`kingpin resume --dismiss <findings>`, or `:dismiss <findings>` in the view,
accepts the lead's rejections. `<findings>` is a list of finding IDs that the lead
rejected in the fix that stopped the run, or `all`, which takes exactly those.
Case does not matter. It is refused, with nothing changed, for a run that did not
stop on such a fix (including a run stopped elsewhere and a run that ended), a run
whose lead has worked since, an empty list, any word that is not a finding the
lead rejected (such as a check's name, `request`, a severity, or a finding the
lead did not reject), and `--dismiss` with `--fix`.

A dismissal:

- records the dismissal on the finding in the round's `findings.json`, as
  `dismissed` with `at` and `reason`, the lead's reason;
- leaves the finding out of `Finding.Blocks`, so it does not block; the next
  round's Ledger leaves it out too, even when a person picked it after a ready
  verdict;
- drops `rejected` from `run.json`, and records `dismissal` (round, fix turn,
  finding IDs) until the review step has read it;
- sends the run back to the round's review step, and logs the event `a person
  dismissed <findings>, which the lead rejected in its fix of round <n>'s
  findings`. It is `DISMISS` in the console. In the view's timeline it starts a
  stretch of its own, labeled `dismissed R1-F1`; the review step's events that
  follow join that stretch, and once the review step logs its verdict, the
  stretch takes the verdict's label.

The review step reads the round's findings again and posts a comment,
`## kingpin: a person dismissed findings of round <n>'s review`. The comment holds
a table of every dismissed finding of the round with the lead's reason, the
round's verdict, the checks on the commit, and the conflict, if there is one. The
run ends ready when nothing else blocks, every check passes and nothing conflicts;
otherwise the lead gets what is left, and its fix prompt says that a dismissed
finding does not block and is not to be fixed. A dismissal starts no round and no
review. `--message` with `--dismiss` is for the lead's next turn: the fix of what
still blocks, or, when the run ends ready, the first turn of a later reopen. A
person's dismissal is a person's decision: kingpin records it and does not
check it.

**After a reopen.** A finding whose `previous` names a dismissed finding carries
that dismissal, with `of` naming the dismissed finding, and does not block,
whatever lines it names. kingpin reads each earlier round's `findings.json` once.
When one cannot be read, it logs a warning, and the finding is decided as before.
This applies only after a reopen; without one, a re-list blocks as before.

**In the view.** `:dismiss` asks to confirm. The dialog shows each finding (ID,
severity, what it says) with the lead's reason, each cut to 80 characters, and
`esc`, `n` or Cancel drops it. It waits for the loop to return, and then runs a
new loop on the run in the same process, as `:resume` does. After such a stop, the
view's last line reads `The run stopped. :dismiss <findings|all> accepts the
lead's rejections, :resume sends them back to the lead, and :q quits.` `kingpin
watch` runs no loop, so there `:dismiss` shows the `kingpin resume --run <code>
--dismiss <ids>` command to run. A dismissal whose loop fails to start opens the
refused detail, as `:fix` does. The `:` line of the foreground view's keys no
longer lists `round 2`, to stay within 80 columns; `?` still lists it.

### Reopening a run after a ready verdict

A ready verdict ends the run, and the PR waits for a person, who may want more
before the merge. A ready verdict leaves every finding below `--block-on` open,
the exempt missing tests, and the findings the reopen rule keeps from blocking:
at the default gate, the lows and the nits, any finding the full_reviews rule
exempts (which is a finding below the gate in every place that tells the two
apart), a finding on older code that does not rank high and re-lists no
earlier finding, and a finding that re-lists one a person dismissed. The
person may want some of them fixed.
They may want something the issue did not ask for. And the base branch
moves on: once another PR merges into it, this one can conflict with it, and
GitHub cannot merge it until the base branch is merged in. Before this, a person
did each of these outside kingpin, or ran `kingpin review <pr> --block-on low`,
which starts with a fresh review and a lead that did not write the code, cannot
name a nit, and goes on until a review finds no low at all.

On 2026-12-15, a run ended ready at round 3, with no findings.
Half an hour later another PR merged into main, and the two changed one file in
ways that conflicted. `:fix` said `round 3's review has no findings to fix`, and
`:resume` named `:fix`: kingpin had no way to take the PR the rest of the way.

`kingpin resume --run <run> --fix <findings>` reopens a run that ended ready, for
its lead to do what the person decided after reading the last review. `:fix
[<findings>]` does the same in the full-screen view of `ship`, `review` or
`resume`, once that view's loop has returned on a ready verdict. In the one fix,
the lead:

- **fixes the findings the person picked.** `<findings>` is a list, split by commas
  or spaces, of a finding's ID from the last review, such as `R2-F3`; a severity,
  such as `low` or `nit`: every finding of that severity in the last review;
  `all`: every finding in the last review; or `none`, alone: no finding. `:fix`
  with nothing after it is `all`, which on a review with no findings picks none.
  An ID from an earlier round is refused. The last review read the code as it is
  now, and an earlier finding that it did not raise again may no longer hold.
- **does what the person asked**: `--message` on the same `resume`, or the line
  typed after `:fix` in the view. It is a request for this fix, not a steer, and
  the lead answers for it in its `fixed` status as the item `request`, as it does
  for a finding: with the commit that does it, with the description when the
  change is there, or with its reason not to.
- **merges the base branch in**, when the PR conflicts with it. kingpin asks
  GitHub as it reopens (see
  [A conflict with the base branch](#a-conflict-with-the-base-branch)), so the
  person need neither pick nor ask anything for it: `kingpin resume --fix none`, or
  `:fix` and Enter on an empty line, is enough.

kingpin changes nothing until each of these holds:

- The run ended on a ready verdict. A canceled run stays ended.
- The PR is open, and its head is still the commit the last review read. A fix
  starts from the code that the review read. If someone else pushed since, the
  review is stale, and `kingpin review <pr>` starts a new run on the PR as it is.
  In a run with no pull request, `kingpin review <branch> --base <base>` starts a
  new run on the branch, with `--publish <way>` when that flag chose the run's
  way; the refusals of a moved branch and of a worktree that differs name it.
- There is something for the lead to do: a finding picked, a request, or a
  conflict. `--fix none` with no message, on a PR that merges cleanly, is refused.
- The worktree can come back. The run's end removed it, and with it a ship run's
  local branch, so kingpin makes it again at the run's path, on the branch as it is
  on origin, as a review run's setup does. pi resumes a session only in the
  directory where it was made, so the path must be the same. A worktree that the
  run's end kept, because something in it was not on origin, must now be clean and
  at the reviewed commit.

Then the run is no longer ended. Its step is Fix, in the round of the ready review,
and the lead's turn names the findings the person picked, quotes what the person
asked, and gives the base branch's commit to merge. It is the lead session that did
the work, with the run's context, as after a stop. This fix differs from a fix
after a needs-work verdict in four ways:

- The person decided, so the lead fixes each picked finding with whatever change it
  needs. The fix rules allow only a text-only edit or a test for a finding below the
  gate, and that rule does not apply here. A request has rules of its own: change
  only what it asks for and what that needs. The lead can still reject a finding or
  a request, with its reason, as it can reject any finding.
- The other findings, and the untested paths with no finding, are not part of the
  fix. The person decided against them, and the prompt tells the lead to leave
  them.
- The fix comment's title says that a person picked the findings or asked for the
  fix, or that the fix is a merge of the base branch.
- Every review after the reopen is told the findings the person picked and the
  request they made, and covers the change since the ready review's commit. The
  next review's ledger holds the picked findings, beside any blocking ones. So
  that review says whether each one was fixed, and lists one that is still open
  again, at its severity. A picked finding still open is below the gate, so it
  does not block, unless a rule had exempted it: it is listed again with its
  `previous` set, which neither the full_reviews rule nor the reopen rule
  exempts, so it blocks. The prompt tells the reviewer that a change the request
  asks for is part of the PR now, though the issue does not ask for it, and to
  review it as the rest.

After the fix, the loop goes on as it does after any fix: checks, then a review at
the run's `--block-on`. That review covers the change since the ready verdict,
and its findings block by the reopen rule (see
[the review contract](#the-review-contract)). Picking findings does not make
later rounds stricter, except for a picked finding that a rule had exempted and
is still open: it is listed again with its `previous` set, which neither rule
exempts, so it blocks. `--block-on low` on the same `resume` does make rounds
stricter, as it does on any resume. The review runs even when the round is at
`--max-rounds`, because a fix a person asked for is still reviewed. If that
review is needs-work, the run stops there, and
`kingpin resume --max-rounds <n>` goes on.

A reopened fix that pushes nothing, because the lead rejected every finding and
the request, leaves the code as the ready review read it. So the run ends ready
again, and the fix comment carries the rejections. A merge of the base branch
cannot be rejected: the PR cannot merge without it. A check fix that pushes nothing
runs its rejected checks again instead
(see [Running a rejected check again](#running-a-rejected-check-again)); any
other fix of findings that pushes nothing stops the run for a person, as before.

kingpin records the reopen as an event, `REOPEN` in the console, with the findings
and who picked them, what the person asked, and the conflict, so it shows in the
console, in `kingpin watch` and in the view's timeline. Reopening writes `run.json`
once, after its checks, with the request beside the round it follows (`request` in
`run.json`) and the ready review it follows (`reopened`, its round and the commit
it read; a later reopen replaces it). As it reopens with a request, kingpin also
records the request among the run's decisions, as a person's decision, in the
words "After round N's review found the pull request ready, a person asked for
this: `<request>`". The fix's push writes it into the PR's `## Decisions`, in a
ship run and in a review run. It stays there for the rest of the run, through
later rounds and later reopens. So a review whose prompt does not quote the
request, such as a review of the whole PR when kingpin cannot work out the change
since the ready verdict, finds a change the request asks for stated in
`decisions`. From then on, the run is a stopped run at step Fix, and a plain
`kingpin resume` goes on with it if the loop dies.

In the view, `:fix` checks the findings, then opens the input line. What is typed
there is the request. Enter on an empty line reopens the run with the findings
alone, or, with none picked, only when the PR conflicts with its base. Either way,
the run starts a new loop in the same process. The view follows the new round in
the same timeline. `esc` drops the fix. The view's process still holds the run's
lock, so no other loop can start on the run meanwhile. Once the view's loop has
returned on a run that only stopped, `:fix` names `:resume`, which goes on with
it. `kingpin watch` runs no loop, so there `:fix` shows the `kingpin resume`
command to run instead. The line console exits when its loop returns, so after
`--plain`, the command is the way. A `:fix` whose loop fails to start, after
the request is typed, opens the whole refusal in a detail, titled `fix refused`,
besides the one-row flash. A refusal that `:fix` gives before it asks for the
request, such as a merge under way, a run not ended or not ready, a merged run,
a bad pick, or under `kingpin watch` the `kingpin resume` command, shows only in
the one-row status line at the bottom, where the flash goes, and opens no
detail; a refused `:resume` only flashes.

A run with no pull request reopens from origin's branch instead of a pull
request. It checks, in order: fetch origin's base and resolve it, and refuse
when the base already holds the reviewed commit; origin's branch is still at the
reviewed commit; and the reviewed commit is in the primary checkout, fetching
origin's branch when it is not. The base check comes first because a branch
that was merged and then deleted would otherwise read as a branch that is gone.
The refusals give the git command that puts each back: `git push origin
<Reviewed>:refs/heads/<branch>` when the branch is gone, and `git push
--force-with-lease=refs/heads/<branch>:<at> origin <Reviewed>:refs/heads/<branch>`
when it moved. The conflict comes from `git merge-tree` on the primary checkout,
with no wait for GitHub. The worktree is made again on origin's branch, and a
request's decision reads `After round N's review found the branch ready, a person
asked for this: ...`.

A run with no remote reopens from its branch in this repository, with no fetch.
It checks, in order: `refs/heads/<base>` names a commit; the reviewed commit is
in the repository, since a fix starts from it; the base does not already hold
the reviewed commit, or the run is merged and there is nothing to fix; and the
run's branch is there and still at the reviewed commit. The refusals give the
command that puts the branch back: `git branch <branch> <Reviewed>` when it is
gone; when it moved, `git -C <path> reset --keep <Reviewed>` in the worktree
that `git worktree list` shows with the branch checked out, the primary
checkout included, once what differs is kept on a branch of its own; otherwise
`git branch -f <branch> <Reviewed>`, which git refuses while a worktree has the
branch, and is also what kingpin gives when it cannot list the worktrees. The
conflict comes from `git merge-tree` against the local base. The worktree is
made again on the branch, and the event reads
`made the worktree <path> again, on its branch <branch> at <sha>`.

### A conflict with the base branch

GitHub runs no `pull_request` workflow on a PR that conflicts with its base branch,
and cannot merge it. So kingpin asks GitHub whether the PR merges cleanly (the PR's
`mergeable`: `MERGEABLE`, `CONFLICTING` or `UNKNOWN`) at three points:

- before it waits for a push's checks, which would never come;
- as it computes a verdict: a PR that conflicts is not ready, whatever its findings
  and checks, and the review comment says so;
- as a person reopens a run that ended ready, since a PR that merged into the base
  branch afterwards can make this one conflict.

GitHub works the answer out in the background after a push to either branch, and
answers `UNKNOWN` meanwhile. For a moment after a push, it still answers for the
head before. So kingpin takes an answer only for the head it pushed, asks again
every 5s, and after `--checks-settle` with no answer goes on as though the PR
merges cleanly, with a warning.

A conflict goes to the lead: in a check fix, before the review or after a review
with no blocking finding, and in the fix, with any blocking findings or after a
reopen. kingpin fetches the base branch first and gives the lead the commit
`origin/<base>` is at. GitHub's own `baseRefOid` cannot name it: on 2026-12-15
a PR conflicted with main at `344232cb3`, and its `baseRefOid` was
`85de2b6c5`, a commit of main from hours before. The lead merges `origin/<base>`
in, and never rebases, because kingpin never force-pushes. It settles each
conflict so that both sides' changes still do what they did, runs the tests the
merge touches, and answers for the item `conflict` with the merge commit. When
settling a conflict needs a person's decision, it ends its turn with `questions`.
kingpin checks that the commit's history holds the base branch's commit that it
fetched, and sends back an answer that does not, or that rejects the item. A
conflict still there after `--max-check-fixes` fixes in a row stops the run, as a
failing check does.

A run with no pull request asks git instead, at the same three points, with no
wait: after a fetch of the base branch, `git merge-tree` says whether the pushed
commit merges into it (see [Without a pull request](#without-a-pull-request)).

### Merging after a ready verdict

kingpin never merges on its own: a ready verdict ends the run, and the PR waits
for a person. `:merge`, in the full-screen view of `ship`, `review` or `resume`,
lets that person merge it without leaving kingpin, once the view's loop has
returned on a ready verdict. It asks first, in a dialog whose focus starts on
Cancel, so an Enter typed by reflex merges nothing:

```
Merge PR #9 into main? GitHub merges it only at def4567890, the commit round 2's review read.
```

kingpin merges nothing unless each of these holds:

- The run ended on a ready verdict, and kingpin has not recorded a merge of its PR.
- The PR is open, and its head is still the commit that the last review read.
  kingpin merges only code that a review found ready. If someone pushed since,
  `kingpin review <pr>` starts a new run on the PR as it is. In a run with no
  pull request, `kingpin review <branch> --base <base>` starts a new run on the
  branch, with `--publish <way>` when that flag chose the run's way; the refusal
  of a moved branch names it. The merge carries that commit too
  (`gh pr merge --match-head-commit`), so GitHub refuses it if a push lands
  between kingpin's check and the merge.
- GitHub does not say that the PR conflicts with its base branch. One that does
  needs the base merged in, and `:fix` reopens the run for the lead to do it, with
  a review of the merge after it (see
  [A conflict with the base branch](#a-conflict-with-the-base-branch)).

The method is the person's own default on GitHub, the one its merge button offers
them first (`viewerDefaultMergeMethod`), when the repository allows it, and
otherwise the first that it allows of squash, merge and rebase (many repositories
allow only squash). kingpin never
passes `--admin` or `--auto`. So a base branch whose rules are not met, such as
one that requires an approving review, refuses the merge, and the view shows
GitHub's reason. A ship run's branch is deleted on GitHub with the merge, because
kingpin made it. A review run's branch is the PR's, and stays, as it does at the
run's end. gh runs with `--repo`, so it touches no local branch.

kingpin then reads the PR back, and records what GitHub did, which is not always
what gh said:

- **Merged.** `run.json`'s `merged` holds the base branch, the merge commit and
  the method. The run's reason becomes `merged: <url> into <base> by <method>, as
  <commit>`, which the view's header, `kingpin status` and the report as the
  process exits all show. The merge is an event, `MERGE` in the console, and a row
  of its own in the view's timeline, under the round of the ready review. When gh
  fails after GitHub merged, for example while it deletes the branch, the merge is
  recorded and gh's error is a warning.
- **Still open, though gh succeeded.** A merge queue or auto-merge holds the PR.
  kingpin records only an info event, and `:merge` again records the merge once it
  has landed.
- **Merged already**, on GitHub's site: kingpin records the merge, with no method.

A merged run stays ended: `:fix`, `kingpin resume --fix` and a second `:merge`
refuse it without asking GitHub. The merge runs in the process that holds the
run's lock, off the view's event loop, and neither `:merge` nor `:fix` starts
while it is under way. A merge that has begun when the person leaves the view goes
on, for up to a minute, and the process waits for it before it exits, so the run
records what GitHub did. `kingpin watch` runs no loop, so there `:merge` shows the
`gh pr merge` command to run, with the reviewed commit, and kingpin records
nothing. The line console exits when its loop returns, so after `--plain`, that
command is the way too. A `:merge` that fails after its confirmation opens the
whole refusal in a detail, titled `merge refused`, besides the one-row flash,
because a refusal can end with the git command that puts origin's branch back,
which is longer than the row. A refusal that `:merge` gives before it asks,
such as an argument, a merge under way, a run not ended or not ready, a merged
run, or under `kingpin watch` a pr run's `gh pr merge` command, shows only in
the one-row status line at the bottom, where the flash goes, and opens no
detail.

A run with no pull request has no PR for GitHub to merge: `:merge` has kingpin
make the merge commit itself and push it to origin's base. It checks, in order:

1. Fetch origin's base and resolve it, and check whether the base already holds
   the reviewed commit: if both resolve and the reviewed commit is an ancestor
   of the fetched base, kingpin records the merge as found and stops. This check
   comes before the branch check because a merge cut short after its push may
   already have deleted the branch.
2. Origin's branch is still the commit the last review read. When it moved, the
   refusal gives the command that puts it back, `git push --force-with-lease=refs/heads/<branch>:<at> origin <Reviewed>:refs/heads/<branch>`, as a reopen's does.
3. The reviewed commit is present locally, fetching origin's branch when it is
   not.
4. `git merge-tree --write-tree` says the reviewed commit merges cleanly into
   the fetched base; a conflict names `:fix`.

The merge commit's parents are the fetched base commit first and the reviewed
commit second, never a ref name; its message is `Merge branch '<branch>' into
<base>`, then a blank line and the run's title when there is one: the lead's
`done` title in a ship run, or `run.json`'s `title` in a review run of a branch
(the first line of `--file`, or the branch's name); its author and committer are
the ones git uses in the repository. It is signed when
`commit.gpgSign` is true, as `git merge` would sign it: `git commit-tree`
ignores only `commit.gpgSign`, though with `-S` it signs with the configured
key and format, and kingpin passes `-S` when `commit.gpgSign` is true; a
signing failure stops the merge before anything is pushed, with git's error.
kingpin pushes it
to origin's base without force, so a base that moved since the fetch rejects the
push and kingpin changes nothing; `:merge` again merges onto the new base. It
then deletes a ship run's branch with `--force-with-lease` at the reviewed
commit; a failed deletion is a warning, not a failed merge. The run records the
merge with method `merge`, in `run.json` and as a `MERGE` event. Origin's base
gets the merge; the local base branch is untouched.

A kill after the merge commit is made but before the push leaves the run
unmerged, and the next `:merge` makes the merge commit again. A kill after the
push lands on the already-merged path: the run records the merge with no method
or commit, and for a ship run says to delete the branch if it is still on
origin; that cut-short deletion is not retried. A kill after the deletion
records the same already-merged state with no hint. `CanMerge` and `CanReopen`
refuse a merged
branch run from `run.json`'s `merged` alone, without git or gh. In `kingpin
watch`, `:merge` opens the commands that merge the branch by hand in the primary
checkout, with the reviewed commit, and records nothing.

A run with no remote merges into the local base branch, and pushes nothing. It
checks, in order: `refs/heads/<base>` names a commit; the reviewed commit is in
the repository, or kingpin refuses, as a reopen does, saying the run cannot be
merged and that `kingpin ship` starts a new run; whether the base already holds
the reviewed commit, in which case kingpin records the merge as found, as for a
branch run; the run's branch is still at the reviewed commit, and a refusal
gives the command that puts it back, as a reopen's does; and
`git merge-tree --write-tree` says the reviewed commit merges cleanly into the
base, while a conflict names `:fix`. The merge commit is made as a branch run's
is, with the base's tip as its first parent. Then kingpin moves the base to it.
It asks first: when a worktree has the base checked out the dialog says `Merge
<branch> into <base>? kingpin merges only <short sha>, the commit round <n>'s
review read, and fast-forwards <base> in <path> to the merge commit.`; otherwise
it ends `and moves <base> to the merge commit.` A failure to list the worktrees
refuses before asking.
When a worktree has the base checked out, often the primary checkout, kingpin
reads the base again, refuses when it moved, either way, and runs
`git merge --ff-only <merge>` in that worktree, so its files follow: git refuses
when an uncommitted or untracked file there is in the way, and keeps one that is
not. Otherwise kingpin runs `git branch -f <base> refs/heads/<base>`, which moves
nothing but fails while a worktree uses the base, as one does during a rebase or
a bisect, when `git worktree list` shows it detached; then
`git update-ref refs/heads/<base> <merge> <old tip>`, which refuses when the base
moved since kingpin read it. A refusal moves no branch, and `:merge` again merges
onto the base as it is then. kingpin then deletes a ship run's branch at the
reviewed commit, and a review run's branch stays; a failure is a warning, and
its hint gives
`git branch -D <branch>`. While a worktree has the branch checked out, the hint
gives `git worktree remove --force <path> && git branch -D <branch>` instead,
and says that this also deletes every file there that is not committed; when
the primary checkout has it, the hint says to check out another branch there
first. The run records the merge with method `merge`. A kill after the merge
commit is made leaves the run unmerged; a kill after the base moved lands on
the found path, whose hint follows the same rules while the branch is still
there. In `kingpin watch`, `:merge` opens `git checkout <base> && git merge
--no-ff <Reviewed>`, to run in the primary checkout.

The test for a base that moves at the push writes a `pre-receive` hook that runs
`env -u GIT_QUARANTINE_PATH git update-ref refs/heads/main refs/heads/moved`.
Measured on git 2.56.1, plain `git update-ref` inside a `pre-receive` hook fails
with "ref updates forbidden inside quarantine environment" and the push goes
through; with `env -u GIT_QUARANTINE_PATH`, main moves and git rejects the push
with `(incorrect old value provided)`.

### Watching and steering a run

Workers run headless, so no harness interface shows a running turn. A person
watches and steers a run through kingpin. `status`, `watch`, `steer`, `answer`,
`resume` and `cancel` act on the run that `--run` names, by its code or by any
part of its ID, which defaults to `$KINGPIN_RUN`: a person can export it once in
their own terminal. A value that names more than one run, such as one run's code
that is part of another's ID, is refused, with each run it names, and never
guessed at. These commands
are for people and scripts. In a worker, where kingpin sets `$KINGPIN_ROLE`, each of
them refuses to run and tells the agent to end its turn with a status instead. That
keeps a lead from answering its own questions by mistake. It is not a security
boundary: a command can unset the variable.

Watching:

- `kingpin watch` follows `events.jsonl`. On a terminal it opens
  [the full-screen view](#the-full-screen-view) on the run. With `--plain`,
  `--role` or `--no-follow`, or off a terminal, it prints one line per event,
  tagged with its role: assistant text, tool calls, turn starts and ends, who does
  each piece of the lead's plan, round verdicts, usage, and every steering message.
  Every adapter emits the same event kinds, so one renderer serves every harness,
  and the view uses it for its rows. The lines are colored on a terminal: each
  role, each kind of event, and the words kingpin writes that mark the run's
  progress (a step, a turn and how it ended, who does a piece of the plan, a round,
  a verdict, the checks' counts), but not when `$NO_COLOR` is set
  or `$TERM` is `dumb`. `--role` limits them to one role's events.
- **A person's rows stand out.** A message, and the answers to the lead's questions
  when a person gave them, are what a person said to a worker. Their role column
  says `person`, and their tag and the person's words are in a style of their own:
  bold in a terminal's 16 colors, which have none to spare, and pink in
  [the full-screen view](#the-full-screen-view), on a background of their own. A
  message's words come after kingpin's note, dim, on whom it was for and what it
  did: `for the lead's next turn`, `stopped the lead's turn`, `continues the
  lead's turn`. A worker's words are never marked, and no word inside a person's
  is: they are painted whole. In an unattended run, kingpin answers a set of
  questions itself when every question in it is cheap to undo, so its answers
  event says who answered (`Tool`), and only a person's are shown as a person's.
- `kingpin status` prints a snapshot of each run: the role bindings, the step and
  round, the last event, whether a loop is running, and for a stopped run the
  reason. A run with a title, as a branch review run has, shows it in a `title`
  row. For a run with no PR, the `pr` row reads
  `none: the run publishes <branch> to origin (<origin>)`, and once `description.md`
  exists a `description` row holds its path. Once a checks step has read the
  base branch's `.kingpin.yaml`, the `checks` row reads
  `<names joined by ", "> (.kingpin.yaml on <Ref> at <short Base>)`,
  `none: .kingpin.yaml on <Ref> at <short Base> has no checks`, or
  `none: <Ref> at <short Base> has no .kingpin.yaml`; when the file could not be
  read, the row is that error. The list puts the newest run first, by when each was created, with its
  code. On a terminal, where `watch` colors its lines, a key is dim, a value is
  plain, and only a run's state is colored, by what it asks of a person: green
  while all is well (a loop runs it, or it ended ready to merge), yellow when it
  needs a person (it waits on answers, it stopped, or its loop died), and red when
  it ended without being ready. The list dims the rows of the runs that ended. A
  long value wraps within the values' column, and a
  session's command, broken between its words, ends each line but its last with
  ` \`, so that its lines still paste as one command.

Steering:

- **In the foreground.** On a terminal, `kingpin ship`, `review` and `resume` run
  the loop under [the full-screen view](#the-full-screen-view), which steers the
  run as the console below does, from its input line and its `:` commands.
- **The console.** With `--plain`, off a terminal, or on one whose `$TERM` is
  `dumb` or unset, they print what `kingpin watch --plain` prints, and read lines
  at a prompt on the last line of the terminal. Events do not break into what a
  person is typing: Go's `golang.org/x/term` `Terminal` erases the prompt and the
  typed text, writes the event, and draws them again. When the output is not a
  terminal, kingpin prints plain lines.
- **A message.** A plain line is a message for the lead, and `@sidekick` at the
  start of a line addresses the sidekick. If that role's turn is running, kingpin
  stops the turn and continues the session with the message, which is what a
  person does in a harness's own interface by interrupting and typing. If it is
  not, the message waits and goes at the top of that role's next prompt. The
  console says which of the two happened, and its prompt names the role whose turn
  is running. The view lists the message among the events at once, as queued,
  until a loop reads it (see [The full-screen view](#the-full-screen-view)).
- **Ctrl-C** stops the running turn and asks what to do next: type a message, which
  continues that session; press Enter, which continues it with only the note that
  it was stopped; or take it over or cancel the run (`:takeover` and `:cancel` in
  the view, `/takeover` and `/cancel` at the console). A second Ctrl-C exits and
  leaves the run for `kingpin resume`.
- **From another terminal or a script**, `kingpin steer [--to sidekick] "<message>"`
  and `kingpin answer` do what the console does. They write to `inbox/`, which the
  loop reads about once a second. With no loop running, the message waits for the
  next one. `kingpin cancel` ends the run from any terminal: a running loop does it
  when it reads the request, and with no loop running the command does it itself.
  With no loop running it first stops a worker or a `.kingpin.yaml` check that a
  loop which died left running.

The reviewer takes no messages: a review that a person steered is no longer an
independent sample. Its turn can still be stopped.

Stopping a turn loses the tool call in flight, such as a test run. A message that
reaches the model without that loss is [deferred](#deferred).

Taking over:

- `:takeover <role>` in the view, or `/takeover <role>` at the console, hands the
  terminal to that role's session. It stops the role's turn if one is running,
  runs the harness's own interface on the session (`claude --resume <id>`,
  `pi --session <id>`, `hax --resume=<id>` or `maki --resume <id>`) from the worktree,
  and when the harness exits, gives the role a turn that asks for its status. Only the
  terminal that runs the loop can be handed over, so `kingpin watch` has no takeover.
- `kingpin status` prints the same command, from `Session.ResumeArgs`, for use from
  another terminal. Use it only while that role has no turn running: two processes
  would otherwise write to one session. pi and hax need it run from the worktree
  (see [What each harness offers headless](#what-each-harness-offers-headless)).

### The full-screen view

`kingpin ship`, `review` and `resume` open the view when stdin and stdout are both
terminals and `$TERM` is set and not `dumb`; `--plain` keeps the console. `kingpin
watch` opens it on the same terms, on any run, unless `--plain`, `--role` or
`--no-follow` asks for lines. It is built on
[tuikit](https://github.com/blairham/tuikit), the toolkit Hangman uses, over
Bubble Tea, and in Hangman's colors, which are softer than k9s's defaults. One role
runs at a time, so the view has one pane of events rather than one per role, and a
timeline to choose what that pane shows.

From top to bottom:

- **The header**: the run's code and kind, then its ID, which a narrow terminal
  cuts first; the issue, or the PR with the last review's verdict (in a branch run,
  its branch on origin with the verdict once it is pushed, and the issue before
  that); each role's
  profile in the role's color, the limits and the prompt set, where the run stands
  (the running turn and its purpose, the questions it waits on, or how it stopped
  or ended), and on its Cost line, what the run has cost so far. A row too long
  for the terminal is cut at its end, so the cost has a row of its own, where 80
  columns still show it. The keys for what is open are listed on its right, as in
  k9s.
- **The timeline**, on the left: All, a group for each step before the pull
  request (Setup, Clarify, Implement, Publish), and a group for each round. A group
  lists its turns, each with its role, how it ended or the brief it worked on, and
  how long it took, and between them the events worth a row of their own: checks,
  each `.kingpin.yaml` check as it starts and ends, a verdict, a push, the PR (a
  branch publish, whose text holds ` is on origin` and
  no pull request number, is labeled `branch on origin`). Each group shows how far
  into the run it began.
  `z` hides it, with the usage under it, so that the events take the whole width,
  which helps most on a narrow terminal. `[`, `]` and the commands still choose
  what the events show, and the events' title names it.
- **The usage**, at the foot of the timeline's frame, under a rule that names its
  columns: a row for each role the run binds, with the tokens it has read and
  written and what it has cost (see **Usage**, below).
- **The events**, on the right: TIME, ROLE, TYPE and MESSAGE, one row per event of
  what the timeline's cursor is on. Selecting brief 1 shows only the sidekick's
  turn on it; selecting round 2 shows its checks, its review, its verdict and its
  fix. The pane's title says what it shows, as in
  `events[24] › turn 3 · sidekick · brief 1`. A person's rows are pink, on a
  background of their own, and a message shows there as soon as it is sent (see
  **Queued messages**, below).
- **The input line**, with readline keys and completion: a message for the lead,
  `@sidekick …` for the sidekick, or an answer to the lead's question. Its prompt
  says what Enter does, and while a role's turn runs it names that role, as in
  `lead> `, with a spinner turning before it. The line is dimmed until `i` gives it
  the keys; the spinner is not, because it is drawn peach, as the running turn is
  in the timeline. It turns 5 times a second, not the usual 12: each frame draws
  the whole screen again, which took 5.6ms at 120×40 on a run of 1,652 events.
  Those frames are drawn whether anyone sees them or not, and cost about 4% of a
  core, so the view asks the terminal to report its focus, which tmux reports
  for its windows too. Out of focus, the spinner turns once a second, with the
  clock's tick, which draws the screen anyway. A terminal that never reports
  focus keeps it at 5. A status line and the breadcrumbs are under it.

**Grouping.** Every event carries the step the loop last entered, the round that
step began in, and the brief the sidekick is working on (`Step`, `Round` and `Task`
in `harness.Event`), so a fix's turn and its push stay in the round they fix. A run
logged before events carried them is grouped from its step events and loop starts,
and the tests check that both give the same groups. A turn that a dead loop left
with no end is cut off at the next loop start, or at the run's end.

**Usage.** The panel reads each role's figures from `run.json`, which adds a turn's
when the turn finishes, so a role's row grows as each of its turns ends; it does not
change during a turn (see [Deferred](#deferred)). While a role's turn runs, its
figures are peach, as the running turn is in the timeline, because they are as of
its last finished turn. What a role read counts its input and the cache's reads and
writes. A role that has finished no turn shows `-`, and so does a cost that no
harness reported. The panel's rule and rows come out of the timeline's list, and the
panel is not drawn when it would leave the list fewer than 7 rows; `u` hides it and
shows it again. The header's Cost line keeps the run's total either way. In one
run on 2026-12-09, the timeline filled all 27 of its rows at 120x40, and 10
were free at 160x50, so the panel costs a long run's list a few rows of scrolling.

When the loop of `ship`, `review` or `resume` returns, in the view or the console,
kingpin prints how the run came out and, under it, the same figures as a table,
with their total. Its keys are dim and its figures plain, as `kingpin status`
shows them:

```
kingpin: ready to merge: https://github.com/acme/payments/pull/418, round 2; 2 briefs to the sidekick
              in     out    cost
lead       21.4M   84.2k  $11.84
sidekick   14.8M   96.5k   $0.09
reviewer   11.2M   42.1k   $6.49
total      47.4M  222.8k  $18.42
```

On a plan sign-in, a cost is what the harness reports, not money spent (see
[Evaluating a pairing](#evaluating-a-pairing)).

**Keys**, as in k9s: `j` and `k` move, `tab` moves between the panes, `[` and `]`
go to the previous and the next turn, `enter` opens an event's whole text, `p` and
`r` a turn's prompt and reply (from `turns/<n>/`), `f` a round's review (from
`rounds/<n>/`), `/` filters the events or searches an open text, `w` wraps the
rows, `t` hides the tool calls and their results so that what the workers say
reads on its own (and shows them again), `u` hides the usage under the timeline
(and shows it again), `z` hides the timeline, so that the events have the whole
width and the keys (and shows it again; `tab` has no other pane while it is
hidden), `i` or `@` starts a message (`i` opens the
question page instead, while the run waits on answers), and `?` lists every key. After `:`, typed anywhere but in a line of text, come the
commands: `round 2`, `turn 3`, `brief 1`, a step's name, `all`, `wrap`, `tools`,
`usage`, `timeline`, `takeover [role]`, `continue`, `cancel`, which asks first, `fix
[findings]` after a ready verdict (see
[Reopening a run](#reopening-a-run-after-a-ready-verdict)), `dismiss
[findings]` after a fix of findings that made no commit stopped the run (see
[Settling a fix that pushes nothing](#settling-a-fix-that-pushes-nothing)),
`merge` after a ready verdict (see
[Merging after a ready verdict](#merging-after-a-ready-verdict)),
`resume [rounds]` once the view's loop has returned on a run that has not ended
(see [Restarting a run](#restarting-a-run)), and `q`. `takeover` needs a loop that
runs: once the view's loop has returned, it says so, and sends no request that a
later loop would read. `kingpin help` lists the keys on the page of each command
that opens the view. Its pages cover three ways a run publishes: a PR, a branch
with no PR, or a branch with no remote.

**Long lines.** Unwrapped, a line too long for the events pane is cut, and a `…`
takes its last cell. In the events pane, `h` and `l`, or the arrow keys, scroll the
text sideways, half its column at a time, as `less` does. The time, the role and
the type stay in place, and a `…` takes the cell at each edge that text is hidden
past. The text scrolls no further than the longest line on the screen needs: past
that, a screen of shorter lines would show nothing. `0` goes back to the start of
the lines and `$` to the end of the longest, and a new selection starts at the
left edge. In the timeline, `h` and `l` fold and unfold a group instead. While
the input line has the keys, as it does when the lead asks, `esc` gives them back
and `i` returns to the line with what was typed.

**Hidden tool calls.** With the tool calls hidden, a row that tool calls follow
ends with how many, dimmed: `Now the transform: · 2 tools`. A worker often says
what it is about to do and ends on a colon, and its tool calls are the rest of what
it does, so without the count the row reads as cut off, and its whole text shows
nothing more. The count runs to the next event that is neither a tool call nor a
result, so a turn that starts with tool calls counts them on the turn's own row.
Unwrapped, a cut line keeps its count in view, in the last cells of its column, and
its text scrolls sideways beside it. The filter does not match the count.

**Whole texts.** An open text is wrapped to the frame, and nothing in it is cut. A
tool call shows its argument whole, on its own lines, from the event's Input.

What a worker writes for a person is Markdown: a prompt, a reply, a review, and
among the events, a worker's words, the plan and the questions. It is laid out as
[mdterm](https://github.com/bahdotsh/mdterm) lays Markdown out, in mdterm's dark
colors, which are Hangman's (`internal/markdown`):

- A heading is in its level's color, after a `▸` from level 3. A rule comes before
  a level-1 or level-2 heading, and a level-1 heading is underlined.
- A list item has its bullet, number or task mark, and its lines hang under its
  text. A quote has a `┃` down its side.
- Inline code is between dim backticks. A link shows its text, then its address,
  dim.
- A code block is in a rounded box with its language in the top border. A table
  is in a rounded box too, with a rule between each two rows; its columns are
  narrowed to fit the frame, and their cells wrap.
- An HTML block shows its text without its tags, so the marker at the top of a
  review comment is gone and a `<details>` keeps its summary.
- A tag inside a paragraph, a heading or a table cell is either formatting or a
  placeholder, told apart by its shape. Formatting is a comment, a `<br>`, `<hr>` or
  `<wbr>`, an `<img>` with attributes, a list item, or a tag closed by its match in
  the same paragraph or cell. It shows nothing, but a `<br>` breaks the line and a
  `<li>` starts one with a bullet, closed or not, as in a table cell, which has no
  other way to break a line; a cell is as wide as its widest line. Any other tag is a
  placeholder, such as `<repo>` or `rounds_<a>_<b>`, and shows as written. Among the
  31 inline tags in 9 kingpin runs and 374 Claude Code transcripts (2026-12-09), the
  12 placeholders were never closed, and the 19 tags that formatted were each a
  `<br>`, or a list closed tag by tag.

The text is laid out for the frame's width, and again when the width changes. A
tool's output and kingpin's own words are shown as they are, since a line of output
that starts with `#` is no heading, and the events pane's rows show every text as
it was written. A comment event whose text is a path inside the run directory
shows that file's text as Markdown, and a branch publish event shows
`description.md` the same way.

Code is colored as Hangman colors it, by a port of its highlighter
(`internal/highlight`): a shell command, from the syntax tree of `mvdan.cc/sh`, the
Python script that maki's `code_execution` tool runs, and a code block in bash, python
or sql. Inside a shell command, the script that python, psql, sqlite3 or a shell is
given in a here-document or after `-c` is colored in its own language, when it is fixed
text: bash expands nothing in it, so what the source shows is what the program reads.
Text that does not parse is not colored. In code, a tab goes to the next stop of 4; in
Markdown's prose, as in the events pane, it is a space.

**Queued messages.** A message waits in `inbox/` until a loop reads it: about once
a second while a loop runs, except that one for a role whose turn is not the one
running waits until that turn ends; and while no loop runs, as after the view's loop
has returned on a stopped run, until the run goes on. Until 2026-12-14 nothing showed
it meanwhile but an 8-second line in the status bar, which `:resume` replaced at
once: on a stopped run that day, the person could not tell that the
message had gone in until the resumed loop logged it. Now the view reads `inbox/`
with `run.json`, at every clock tick and every new event, and lists each message for
the lead or the sidekick after the events, as queued (`queued for the lead: …`),
under All and under the selection that holds the run's last event, where the
loop's events go next. A message for the reviewer, or for a sidekick the run does
not have, is not listed, since the loop drops it. Once a loop reads the message, its
own event takes the row's place. The loop logs that event just before it removes
the message, so a message that has an event with its words since it was sent is not
listed, and one event stands for one message. While no loop runs, the note the view
shows as a message is sent stays until the message has been read, and says what goes
on with the run. The events pane's title counts events, not queued messages, and
Enter opens nothing on a queued row, which is no event yet.

**Reading the run.** The foreground view runs in the loop's process. The loop
writes each event to `events.jsonl` first, then tells the view, which reads the
new lines from the file. A view on another process's run reads the file every
250 ms. Either way the file is the one source, so the view shows what
`kingpin watch --plain` prints. Messages, answers, a Ctrl-C's interrupt, a takeover
and a cancel go to `inbox/`, as they do from the console, and the foreground view
wakes the loop at once.

**Ctrl-C and leaving.** In the foreground the first Ctrl-C stops the running turn,
as at the console, and gives the input line the keys: a message, or Enter on the
empty line, continues the turn, and `:takeover` or `:cancel` typed there is a
command, since a `:` that starts the line is one. A second Ctrl-C, or `:q`,
leaves: the view stops the loop, and closes once the loop has returned, so the run
is left for `kingpin resume`. With no turn running, the first Ctrl-C warns and the
second leaves. Once the loop has returned, the view stays open on how the run came
out until `q`. In `kingpin watch`, Ctrl-C and `q` close the view, and the run goes
on. The foreground view turns Bubble Tea's own signal handler off, because kingpin
decides what a SIGINT does: one that arrives while a session has the terminal is
that session's, and the view drops it.

**Questions.** The lead's questions show among the events, every line of them, wrapped
or not; wrapped, a line hangs under its own number or letter, and cut at the pane's
edge, it scrolls sideways like any other. Enter on an answered set opens its detail:
the lead's reply that asked, as Markdown, then under a rule each question, its
options under their letters in bold, the recommendation and what a wrong guess would
cost, at most 100 columns wide. It opens where the questions start, with the reply
above them, and a set from before events named their set shows its event's text.
Enter on the set's answers event opens what each question was answered, from
`answers.json` and `auto.json`, so a past run shows the inputs it went on: each
question, then its answer as the lead was told it, an option by its letter and its
text or the person's words, marked when it took the lead's recommendation, and when
kingpin took it in an unattended run. An answers event whose set has no
`answers.json`, or from before events named their set, shows its event's text.

The set the run waits on has a page of its own, the question page, laid out as that
detail is. It opens by itself when the lead asks, in place of the panes, with the
keys on the input line, but never over a text being read, the command or filter bar,
a dialog or the help: then the status line says that the lead asks, and `i` opens
the page. A view started on a run that already waits opens on it. On the page:

- the question being answered is marked, and its title is the input line's;
- ↑ and ↓ move a bar over its options, which starts on the option the lead
  recommends, or off the options when the recommendation names none of them. Enter
  on an empty line takes the option on the bar: the recommended one is sent as the
  lead's recommendation, any other as its letter. A letter or words typed are the
  answer instead, and a letter that names none of the options is refused and stays
  in the line. Completion offers the options' texts, or for a question with none,
  the lead's recommendation. At a question with no options, ↑ and ↓ scroll the page;
  an answer has no history to recall;
- the page shows the question being answered at its top, and scrolls to keep the
  bar in the frame. PgUp and PgDn scroll it with the keys on the input line;
- each answer given shows under its question. Shift-Tab goes back a question, with
  its answer to change: the option it picked on the bar, or its words on the line.
  What was typed for the question it leaves comes back with that question;
- after the last answer, the page opens at the top of the questions again, with a
  line that says Enter sends them, and nothing is sent until Enter on an empty line
  does. Words typed there are refused, and Shift-Tab goes back.

Esc leaves the input line, and the page then reads like any text, with `j`, `k` and
`/`; Esc again returns to the panes, and the answers given so far are kept. `i`, or
Enter on the set's row, opens the page again; a row from before events named their
set opens it when it is the last set the lead asked. It closes once the answers are sent,
or the run waits on them no longer: when they were sent from elsewhere, with
`kingpin answer`, or the run went on. The bar is drawn as the cursor's row is, on
the lead's color, or in reverse video without colors, and the page is laid out again
when the terminal's colors change, so that it is drawn the right way.

**A worker's text** reaches the screen with each C0 control shown as its picture
(an escape as `␛`) and each C1 control as `�`, so nothing a model writes can move
the cursor, set the title or restyle the terminal.

**Without colors.** With `$NO_COLOR` set, Bubble Tea drops the colors and keeps
attributes, so the cursor's row is reverse video in the pane that has the keys and
underlined in the other. A terminal whose `$TERM` is `dumb` or unset gets the
console instead: Bubble Tea would style nothing there, and a dumb terminal cannot
place the cursor.

### Telling a terminal what a run is doing

A person runs kingpin in a terminal, often a tmux window among others, and wants
to see from the others when a run needs them. Pigeon, a tmux plugin, colors a
window's tab by the state of the agent in it, from the agent's own hooks, but it
cannot see a kingpin worker. A claude, pi or maki worker fires its hooks into the
pane, and Pigeon drops their events as a child agent's, because the worker's process
group is not the terminal's foreground group. A hax worker reports its state in
its output, which goes to kingpin's pipe, not to the pane. And a worker's state is
not the run's: between turns the run still works, waiting on checks or pushing,
and a worker that ends its turn has not ended the run.

So the loop reports the run itself. The config's `notify` names a command, a
program and its arguments, that the process running a run's loop runs each time
the run's state changes, with one word appended:

| Word | When |
|---|---|
| `running` | the loop starts or goes on, and each turn starts |
| `questions` | the lead's questions wait on a person, and again when a resumed loop shows them |
| `paused` | a person stopped a turn, which waits for them |
| `stopped` | the loop stopped before the run ended: a limit, a failure, a person who left |
| `ended` | the run ended: ready to merge, canceled, or a review run of a branch that moved before Setup |
| `exit` | the process that ran the loop exits, once the view or the console has closed |

The data is in environment variables. Each is set on every call, empty where it
does not apply, so a value in kingpin's own environment never reaches the
command: `KINGPIN_PID` (the process that runs the loop), `KINGPIN_RUN` (the run's
ID), `KINGPIN_RUN_CODE` (its code, empty for a run made before codes),
`KINGPIN_QUESTIONS` (how many questions wait), `KINGPIN_PAUSED_ROLE` (the
role whose turn was stopped), `KINGPIN_REASON` (the first line of why the run
stopped or ended) and `KINGPIN_READY` (`true` or `false`, on `ended`). The paused
role is not `KINGPIN_ROLE`, which would make a kingpin that the command ran refuse
to start.

- **Sent on a change.** The loop sends a notice only when it differs from the last
  one it sent, so a run's many turns are one `running`. A takeover resets that:
  the session it opens reports its own states, so the `running` after it must not
  be skipped as a repeat.
- **In order, and bounded.** The loop waits for the command, so the notices arrive
  in order, and kills it after 5 s. The command gets no input, its output is
  discarded, and it runs in a process group of its own, so a Ctrl-C typed at the
  terminal never reaches it.
- **Never a stop.** The first failure is a warning among the events, and the run
  goes on. Later failures are not reported, so a broken command cannot flood the
  events.
- **Not part of the run.** A loop reads `notify` when it starts, `kingpin resume`
  included. A config that does not load leaves that loop without it, with a
  warning, rather than stopping a run that needs none of it.

With Pigeon, the command is `pigeon hook kingpin`:

```yaml
notify: ["/home/you/.tmux/plugins/pigeon/bin/pigeon", "hook", "kingpin"]
```

Pigeon counts a notice only from the kingpin that owns the pane's terminal as its
foreground group (`KINGPIN_PID`), so a kingpin that an agent runs from its Bash
tool changes nothing. It shows `running` as running; `questions` and `paused` as
needs-input, waiting on `2 questions` or `lead's turn stopped`; `stopped` as done,
on the reason; and `ended` as done, on the reason unless the PR is ready to merge.
On `exit` it turns the pane off, unless the pane shows kingpin's done and nobody
has looked at the window since: the console exits as soon as its run ends, and
the red tab must outlast it. A takeover's session runs on kingpin's terminal in
kingpin's own process group, so a Claude Code, pi or maki session there reports its
own states into the pane while it runs. Pigeon's hook takes about 10 ms when nothing
changes and 20 ms for a change, measured on Linux.

### Prompts per pairing

How much a brief prescribes, whether the sidekick may push back, when the lead does
a piece of work itself, and how strictly the lead applies the review contract
before it declares done all depend on the pairing, so they are prompt text, not
code. A prompt set is a directory holding `lead.md` and `sidekick.md`, chosen per
run.

Every prompt also has a fixed part that no prompt set changes:

- the status that the turn must end with, and its format. Every later prompt in a
  step shows the block of the status that ends the step again, and so does every
  correction; a brief after the sidekick's first shows its report's block again,
  and every request for a brief says that the brief is the reply's text and shows
  `delegate`'s block, as do the prompts that say a brief can still go out: a
  fix's, and the one that follows the plan's last piece. A session that compacts
  its history can lose the first
  prompt. On 2026-12-09 a lead's claude session compacted twice in Clarify's first
  turn, and its summary kept `owner` for `by`, and `decisions` with no shape. The
  prompt with the answers to its questions asked for `ready` with no block, and the
  lead wrote its status from the summary. Both summaries kept `delegate` with no
  word of where the brief goes, and later in that run the lead's briefs went into
  a field of the block (see [Turns and statuses](#turns-and-statuses));
- what kingpin does itself (the worktree, every push, the PR, every PR comment), and
  that this replaces any repository or user instruction to do those things (see
  [What does reach a worker](#what-does-reach-a-worker));
- for the lead and the reviewer, the review contract's passes (see
  [What done means](#what-done-means));
- for every role, to put anything in angle brackets in backticks in any Markdown it
  writes. kingpin shows a placeholder such as `rounds_<a>_<b>` as written, in the
  view and on GitHub, when it can tell it from formatting, but not in a file the
  worker commits, which GitHub renders, nor in a pair such as `<T>…</T>`, which
  looks like formatting.

The reviewer has no file in the set. Its whole prompt is the review contract, the
same for every pairing, so that rounds and evaluations compare like with like.

Cognition's findings come from pairs where the stronger model leads: a weaker
sidekick needs prescriptive briefs, letting it push back on instructions hurt both
performance and cost, and the exploration that planning depends on should not be
delegated to it. Their Opus lead also tended to micromanage the sidekick and redo
much of its work. This design has no data yet on pairs where the weaker model leads.
For those, the starting prompt set takes the opposite settings (goal-level briefs,
pushback allowed), and evaluation decides (see
[Evaluating a pairing](#evaluating-a-pairing)).

The `strong-lead` set also holds what its first measured runs showed: 12
runs on 2026-12-09 and 12-10, each with an Opus lead and reviewer and a
deepseek sidekick. 11 of their 12 blocking findings were a code path with no test
that fails when it is broken. So, since 2026-12-10, the set has:

- the sidekick prove each path before it reports: it lists every branch, condition
  and error path it added or changed with its test, breaks each one, runs the
  test, restores the path, and reports the ones whose test stayed green;
- the lead name a test, in the brief, for every branch, guard and error path the
  brief prescribes. In one of the runs, the three branches the first review found
  untested were ones the lead's brief had prescribed, with no test named for them;
- the lead treat a path it leaves untested as the cost of a review round, whatever
  the path's trigger. This took the place of a general "apply the review passes
  strictly";
- the lead give the sidekick the work it finds after the plan's last brief too:
  tests, a new code path, a suite or mutation run, the docs of a piece the sidekick
  wrote, and the tests a review asks for. Of the 34 briefs of those runs, one came
  after the plan's last piece was briefed, and no fix went out on a brief. 8 of the
  12 plans kept the docs with the lead, as text built on facts the lead had
  gathered, so the rule asks for a brief that gives those facts, not the text.

The `default` and `weak-lead` sets do not have these rules: no run has used either
set yet, so nothing shows what they need.

**The lead gets its set again.** The set is in the fixed part, so in a session's
first prompt only, and a session that compacts its history loses it. In those 12
runs the leads' sessions compacted 27 times, in 9 of the runs. A search of the 27
summaries for the set's rules found "Decide again when the work grows" in none of
them, and "Delegate to save the run's money" in 2. So, with a sidekick bound,
kingpin sends the lead's file of the set again, under a line that says why, where
the lead next decides who does the work:

- ahead of Implement's first prompt;
- in the prompt that follows the last piece the plan gives the sidekick, briefed
  or kept;
- ahead of the prompt of each fix, of a review's findings or of failing checks.

It is not sent twice in one prompt: the first prompt of a `kingpin review` run's
lead is a fix's, and its fixed part already ends with the set. A lead with no
sidekick has nobody to give work to, and gets the set once. The sidekick's file
is not sent again: no sidekick session compacted in those runs. The context of
each of the 12 grew from one model call to the next, to 306K tokens at most, and
no stream holds a compaction event.

### The loop: `kingpin ship [<issue>]`

1. **Set up.** Read the issue from GitHub, or take one written locally (see
   [Starting without a GitHub issue](#starting-without-a-github-issue)), and write
   it to `issue.md`. Create a worktree and a branch (by default a sibling
   `../<repo>-<desc>`), and write `run.json`.
2. **Clarify.** Lead turns, the first with the issue. The lead reads the issue and
   the code and changes nothing. It ends a turn with `questions` for a person (see
   [Questions for a person](#questions-for-a-person)), with `delegate` for reading
   it wants done, or with `ready`: its plan, and with a sidekick bound, who does
   each piece of it, which kingpin logs (see [Delegation](#delegation)).
3. **Implement.** More lead turns, in the same session. The lead does the work or
   delegates it, a brief at a time, and ends with `done`: a PR title, a summary, a
   requirement map, and what its own Paths pass found (see
   [What done means](#what-done-means)).
4. **Publish.** kingpin checks that nothing in the worktree is uncommitted, and
   gives the lead one more turn if something is. It then pushes the branch, opens
   the PR with the summary, the requirement map and `Closes <issue URL>` in its
   body, and checks that `closingIssuesReferences` lists the issue. A local issue
   goes into the body instead. Because kingpin opens the PR, it knows its number.
   ship_issue.py has to find the PR an agent opened, among PRs that other sessions
   open as the same user. A run with no pull request pushes the branch and writes
   `description.md` instead, and opens no pull request (see
   [Without a pull request](#without-a-pull-request)).
5. **Checks.** GitHub registers a push's checks a few seconds after the push
   (measured on 6 pushes, 2026-12-02 to 2026-12-04: the first check
   suite appeared 0 to 2 s after the push, and the first check run started 3 to
   10 s after it). So after every push kingpin first asks GitHub whether the PR
   conflicts with its base branch, which sends the lead to merge the base in (see
   [A conflict with the base branch](#a-conflict-with-the-base-branch)). It then
   waits until the PR's head is the pushed commit and a check is listed for it, or
   until `--checks-settle` (default 60s) has passed with none, and then until no
   check is pending, for at most `--checks-wait` (default 30m). gh 2.106.0's
   `gh pr checks --json` puts each check in one bucket: `pass`, `fail`, `pending`,
   `skipping` or `cancel`; kingpin counts `cancel` as a failure. If a check fails,
   the lead gets turns with the failing checks' names and links instead of a
   review. It fixes them or delegates the fixes, and ends with `fixed`. kingpin
   pushes, posts the map as a comment, and waits again. A check fix can reject a
   failure unrelated to the change, such as a flaky test or an outage, with its
   evidence, and commit nothing for it. When a check fix pushes nothing, kingpin
   asks GitHub to run the rejected checks again on the same commit, once per
   workflow run, and waits on the same round for each new run; a check that fails
   again goes back to the lead. kingpin runs again only GitHub Actions jobs of
   GitHub's checks. A rejected `.kingpin.yaml` check runs again at the next checks
   step, because kingpin sets its record aside. The run stops at the checks step
   when kingpin cannot do either (see
   [Running a rejected check again](#running-a-rejected-check-again)). A PR with
   no checks goes on to review, and so does one whose checks are still pending at
   the bound. Kingpin's own checks from the base branch's `.kingpin.yaml` run
   alongside GitHub's in a run with a PR: they start after the conflict check and
   progress while kingpin waits for GitHub's, and `--checks-settle` counts
   GitHub's checks only (see [Checks that kingpin runs](#checks-that-kingpin-runs)).
   A run with no pull request runs only those checks, if any, and asks git
   whether the branch merges instead of GitHub (see
   [Without a pull request](#without-a-pull-request)).
6. **Review.** One reviewer turn, in a fresh session, under the
   [review contract](#the-review-contract). The reviewer works in the worktree,
   where the code under review is checked out; kingpin checks afterwards that the
   branch and the worktree are as they were, and stops the run if they are not.
   kingpin validates the findings, posts them as the round's review comment, and
   computes the verdict itself. The verdict is ready when no finding blocks, every
   check on the reviewed commit has passed or been skipped, and the PR does not
   conflict with its base branch. A finding at or above `--block-on` does not block
   after the first `--full-reviews` rounds (default 2) when it is a new missing test
   on code the previous round's review read; see
   [the review contract](#the-review-contract).
   After a reopen, the review covers the change since the ready review's commit; a
   finding on a line of that change blocks, a finding only on older code does not
   unless it ranks high or re-lists an earlier finding, and a finding that
   re-lists one a person dismissed does not block at all. kingpin falls back to
   the whole PR with a warning when it cannot work the change out
   ([the review contract](#the-review-contract)).
   With no blocking finding but checks still pending, kingpin waits for them as in
   step 5 before it decides.
7. **Fix.** If any finding blocks: lead turns with those findings, the ones below
   the gate (including the exempt findings, each with its reason), the findings on
   older code the reopen rule does not let block, and the untested paths that the
   reviewer raised no finding on. After a reopen, the fix's Paths pass covers the
   change since the ready verdict rather than the whole diff, unless the review
   fell back to the whole PR. The lead checks each
   finding against the code, fixes it or delegates the fix, and ends with `fixed`.
   kingpin pushes, and posts the map as the round's fix comment. A `fixed` status
   can also correct the PR's description, which kingpin then writes again (see
   [Correcting the description](#correcting-the-description)).
8. Back to step 5.

A round is one review. The loop stops:

- on a ready verdict;
- at `--max-rounds` (default 3), after that round's review: it does not start a fix
  that no review would check, which is where ship_issue.py stops too. A resume
  under the same limit would read that review again and stop at once, so the stop
  records the `--max-rounds` that goes on, one past its round (`resume_rounds` in
  `run.json`), and every line that says how to go on names it: the stop's event,
  the line printed as the loop returns, the view's, `kingpin status`, and the
  refusal of a fix. A loop clears it as it starts, and a cancel as it ends the run;
- on a fix of a review's findings that pushed nothing, unless it fixed a finding in the PR's description;
- on a reply that fails validation twice;
- on a check still failing, or a conflict with the base branch still there, after
  `--max-check-fixes` fixes in a row (default 2);
- on checks still pending at the bound after a review with no blocking finding;
- after `--max-tasks` delegations;
- when kingpin cannot run a rejected check again: its link is not a GitHub Actions
  job, `gh run view` or `gh run rerun` fails, or the recorded failed link still
  shows after `--checks-settle`.

`--full-reviews` (default 2) bounds how many rounds are full reviews, and adds no
stop of its own. The first four are ship_issue.py's stop conditions. ship_issue.py
also stops on a turn that ends `BLOCKED` with a question, where kingpin waits for
the answer. Only the first ends the run; after any other, `kingpin resume` goes on
(see [Restarting a run](#restarting-a-run)). After a fix of findings that pushed
nothing, `kingpin resume --dismiss` or `:dismiss` accepts the lead's rejections
(see [Settling a fix that pushes nothing](#settling-a-fix-that-pushes-nothing)).
After the first, `kingpin resume --fix` reopens the run, for its lead to fix
findings that did not block that a person picks, do what the person asks, or
merge the base branch in
(see [Reopening a run](#reopening-a-run-after-a-ready-verdict)).

Agents commit, so they write the commit messages and fix what pre-commit hooks
reject; kingpin pushes, opens the PR and posts the comments. It merges only when a
person asks, with `:merge` in the view (see
[Merging after a ready verdict](#merging-after-a-ready-verdict)).

The worktree lives as long as the run, rather than being removed as soon as the
PR opens, because the fix rounds still need it, at the same
path ([open decision 2](#open-decisions)).

### Running a rejected check again

A fix of failing checks (`check-fix`) can reject one or more failures as
unrelated to the change, such as a flaky test or an outage, with the lead's
evidence, and commit nothing for them. When the fix pushes nothing, kingpin asks
GitHub to run the failed jobs again instead of stopping the run.

**The request.** For each failing check the fix was for, kingpin reads the
workflow run's ID from its link,
`https://github.com/<owner>/<repo>/actions/runs/<run-id>/job/<job-id>`. It reads
each run's attempt with `gh run view <run-id> --json attempt`, and records the
checks in `run.json` as `rerun` before any request: each check's name, link,
workflow run and attempt. It then runs `gh run rerun <run-id> --failed`, once per
workflow run, so checks of one run share one request. A loop that resumes after
the request does not send it again for a run whose attempt is now higher than the
recorded one: it waits for that run.

**The wait.** While a check still shows a recorded link, the wait counts it as
pending, whatever its bucket. gh 2.107.0's `gh pr checks` keeps the newest run of
each check name (its `eliminateDuplicates`), so the old failed link shows until
GitHub starts the new job. Measured on 2026-12-17: `gh run rerun <run-id>
--failed` had returned by 21:09:18Z, and the new job was created at 21:09:21Z
with a new job ID, so the check's link changed. When no recorded link is shown
any longer, kingpin logs `GitHub started the new run of <checks>` and clears
`rerun`. `--checks-wait` does not end the wait while a recorded link is still
shown; `--checks-settle` does, when GitHub has not started the new run.

**What follows the request.** kingpin posts the fix comment as before, with the
lead's rejections; the comment carries a note naming the checks kingpin asked
GitHub to run again, on which commit. It logs the event `kingpin asked GitHub to
run <checks> again on <commit>, whose failures the lead rejected`, and goes back
to the checks step on the same commit, in the same round. A request makes no new
round.

A rejected local check is not sent to GitHub. kingpin renames its record and log
to `<name>.t<turn>.json` and `<name>.t<turn>.log`, so the next checks step finds
no record and runs it again. The rename is skipped for a file that is not there,
so a resumed loop can do it again. A check that fails again goes back to the lead
within `--max-check-fixes`. When the rename fails, the run stops, as the Stops list
says.

A check fix for a conflict alone that pushes nothing, because the lead named a
merge already on the branch while GitHub's conflict status lagged, sends no
request and adds no note to the fix comment. kingpin logs that the pushed commit
already holds the base's commit, keeps any request still outstanding, and goes
back to the checks step, where it asks GitHub about the conflict again.
`--max-check-fixes` still bounds it.

**Limits.** `CheckFixes` does not change. A check that fails again starts another
check fix with its new link, and `--max-check-fixes` stops the run as before:
`still failing after n fixes in a row`. The verdict does not change: it still
needs every check on the reviewed commit to pass or be skipped. A rejection gives
a check one more run, and cannot let a failing check through. A job that runs
again uses the commit and the workflow file of its first run; a fix to CI that
has since landed on the base branch does not reach it. kingpin runs again only GitHub
Actions jobs of GitHub's checks.

**Stops.** Four things stop the run, each leaving its step at `checks`, so
`kingpin resume` reads the checks on the same commit before it asks the lead
anything:

- a check whose link is not a GitHub Actions job, such as another app's check or
  a commit status;
- `gh run view` or `gh run rerun` failing, for example without write access to
  the repository's Actions, or on a run too old to run again; the stop quotes
  gh's error;
- a recorded link still shown after `--checks-settle`: the stop says that GitHub
  did not start the new run;
- a rejected `.kingpin.yaml` check whose record kingpin cannot set aside (rename)
  under `checks/<commit>/`: the stop names the record. With the record removed,
  `kingpin resume` runs the check again; with it still there, the resume reuses
  the failure, which goes back to the lead within `--max-check-fixes`; at that
  limit, the run stops.

Each stop's reason names the way on: run the failed jobs again on GitHub, fix what
stopped the request, or remove the record that it names, then `kingpin resume`.

**Prompts.** `kingpinDoes` and the check-fix prompt tell the lead that kingpin
runs a rejected check again, that the lead is to reject an unrelated failure with
its evidence and commit nothing for it, and that the lead is not to run a check
again itself. kingpin would not know about a run the lead started, and one of the
runs measured on 2026-12-17 stopped anyway, with every check on the pull request's
head green.

**Evidence.** Measured on 2026-12-17 over 34 runs created 2026-12-11 to 12-17: 5
runs stopped on "the lead's fix made no commit", 8 times in all, every one in a
check fix; the lead's diagnosis held each time, and in all 5 runs the next run of
the check passed; only a new commit moved each run on: twice an empty commit a
person asked for, twice a merge of the base branch, and once a change to an
unrelated test; from the stop to the next push took 10 to 74 minutes.

### Starting without a GitHub issue

`kingpin ship` with no issue number takes a local issue: one that a person writes
for the run and that is never filed. With no other input, it opens `$EDITOR`, as
`git commit` does; `--file <path>` reads the issue from a file, and `--file -` from
standard input. The first line is the title and the rest is the body, as on GitHub.

The loop treats a local issue like any other, except where GitHub is involved:

- Set up names the branch and the worktree from the title. With only `--worktree`, kingpin still picks the branch, taking the next free name (`<branch>-2`, …), so a run never starts on a branch an earlier run kept.
- Clarify starts from it. A local issue is often a few lines typed in a minute, so
  expect more questions than a written GitHub issue would raise: this is where the
  interview happens.
- Publish puts the issue in the PR body, word for word, under `## Issue`, where
  `Closes <issue URL>` would go, and the reviewer's intent pass reads it there.
  kingpin writes that section from `issue.md`, not the lead, so the reviewer checks
  the work against the person's own words rather than the lead's restatement of
  them.

Nothing tracks such a PR on an issue tracker, which follows only issues that a PR
closes. A later `--file-issue` could file the local issue, with its decisions,
after Clarify; the run would then go on as a GitHub issue run. A run with no pull
request takes only a local issue.

### Without a pull request

A run publishes in one of three ways, recorded in `run.json` as `publish`: `pr`
(push the branch and open a pull request on GitHub; a run with no `publish` is
one), `branch` (push the branch to origin, open no pull request), and `local`
(push nothing: the run's branch stays in the repository; see [Without a
remote](#without-a-remote)).

A branch run's description is `description.md` in the run directory: the text a
pull request's body would hold. It is written at Publish, by a fix's correction,
and as decisions are added; a review run of a branch writes it at Setup, from
`issue.md`'s body, and as decisions are added, never from a fix. Each write
replaces the file by rename, and a write that would change nothing is skipped.
It is not escaped for GitHub, because a worker reads the file as it is
(`writeDescription`'s comment), and the view shows a placeholder as it was
written (`forGitHub`'s comment in `body.go`). The view does lay it out as
Markdown, in a branch publish event's detail, as the section on the detail says.

Each comment kingpin would post goes to `rounds/<n>/comments/<kind>.md`. Its
marker is how a resumed loop finds it. A comment file is written whole:
`recordOnce` does not apply the cut that `postOnce` applies to a posted comment,
which cuts a body longer than `review.MaxComment` (65000 bytes) and ends
it `(truncated: the whole text is in the run directory)`. The review comment's
notes are still cut to `review.MaxComment` in every run, branch runs included,
by `RenderReview`, and end with `(truncated: the whole reply is in the run
directory)`; `turns/` keeps the whole reply. No other cut applies to a comment
file. The comment event gives the file's path.

The changed files come from `git diff -M --numstat -z <origin/base>...<head>`. A
rename is listed once, under its new path, as GitHub lists it. A binary file
counts 0 and 0. Without `-z`, git prints `old => new` where the path goes.

A branch run has no GitHub checks. Its checks step runs the base branch's
`.kingpin.yaml` checks, if any (see [Checks that kingpin runs](#checks-that-kingpin-runs));
with none it logs `no checks: the run has no pull request` at once, and waits no
`--checks-settle`.

Whether it merges comes from `git merge-tree --write-tree --no-messages
<origin/base> <pushed>` after a fetch of the base: exit 0 merges cleanly; exit 1
with a tree ID on stdout's first line conflicts; anything else stops the run with
git's error. git 2.56.1 exits 1 with nothing on stdout for a commit it cannot
read, and 128 for two branches with no common history, both measured on
2026-12-17. There is no wait.

A branch run never calls `gh`.

In a branch run, no prompt names `gh` or says the run has a pull request. The
fixed part of every worker's prompt says there is none and forbids opening one,
and still forbids every outward action. The reviewer's prompt names the branch
and the base, and quotes the title and `description.md` under
`## The description`; the merge commit carries that title. In a ship run the
title is the lead's `done`; in a review run of a branch it is `run.json`'s
`title` (`State.Headline`). A ship run's fix offers the description's correction
and quotes the description as it stands; a review run of a branch has no `done`,
so its fix offers no correction, and kingpin sends one back, though its first
fix prompt's branch facts quote the title and description. A `pr` run's prompts
are unchanged, except that `done: no title` replaces `done: no PR title` in
every run, because `internal/status` does not know how a run publishes. A local
run's fixed part is its own (see [Without a remote](#without-a-remote)).

kingpin chooses the way when it creates the run, from origin. It is on GitHub
when either form of origin's URL, `git config --get remote.origin.url` or
`git remote get-url origin` with `insteadOf` applied, names `github.com`, or a
host that gh has an account for. An ssh form's host (the scp-like
`[user@]host:path`, or a URL whose scheme is `ssh`, `git+ssh` or `ssh+git`) is
read as gh reads it: kingpin runs `ssh -G -- <host>`, takes its `hostname` line,
and folds `ssh.github.com` into `github.com`, so an ssh host alias counts as the
host it names. With no `ssh` on `PATH`, a failing `ssh`, or no `hostname` line,
the URL's own host is used, and `ssh.github.com` still folds. It decides from
origin alone and never asks `gh repo view`, which answers about whichever of the
checkout's remotes gh picks: with origin on another host and a second remote on
`github.com`, gh 2.107.0 printed the second remote's repository (measured
2026-12-17). When origin is on GitHub and gh cannot read the repository (another
account, an expired token, an organization's SSO), `ship` and `review` stop
with gh's own error from `gh repo view`, before a run is created; they do not
fall back to a branch run. It asks gh only when gh is on `PATH`, never about
`github.com` and never about an origin that names no host, such as a path, and
asks a host by `auth status --hostname <host> --json hosts`, with the evidence
in `HasAccount`'s comment. When gh is there but answers with no such JSON, the
run is refused, naming `--publish`; with `--publish pr` it is not refused, because
kingpin takes the person's word and makes a pr run. Any other origin gives a
branch run, and no origin gives a `local` run. With no gh on `PATH`, an origin
on a host other than `github.com`
still gives a branch run, but its reason, the refusal of `--publish pr` and a
review's refusal of a PR-like argument say that gh was not there to ask about
the host, and name `gh auth login --hostname <host>`, where `<host>` is origin's
host as resolved above; an origin with no host reads as not on GitHub.

`--publish pr|branch|local` on `ship` and `review` chooses instead. `--publish branch` calls gh for
nothing; `--publish pr` with an origin not on GitHub is a usage error naming
origin's URL. An origin on `github.com` with no gh on `PATH` is refused, naming
both ways out: install and sign in with gh, or use `--publish branch`. `resume`
uses the way the run recorded, and a run with no `publish` is a pr run.

A branch run takes a local issue only. Its base is `--base`, or origin's HEAD
(`git ls-remote --symref origin HEAD`, which answered `ref: refs/heads/trunk` in
a clone with no `origin/HEAD`, measured 2026-12-17), and it is refused with no
HEAD, naming `--base`. kingpin tries `git merge-tree --write-tree HEAD HEAD` as
it creates a branch run, and refuses with git's version and git's error when it
fails: merge-tree's `--write-tree` came in git 2.38 per git's release notes, not
measured here, and a HEAD that names no commit fails the same probe (git 2.56.1
on 2026-12-17 printed `merge-tree: HEAD - not something we can merge`, exit 1).
`kingpin review` takes a branch on origin here, and when gh fails to answer
it stops with ship's error, which names `--publish`. The banner says which way
the run publishes, and why.

kingpin records and shows origin's URL with its credentials removed: all of an
http(s) URL's userinfo, which can be a token on its own, and another scheme's
password. So a token in origin's URL reaches no banner, error, run file or
prompt.

### Without a remote

A repository with no origin gives a `local` run. When it has other remotes,
the reason names them and says kingpin pushes to origin only, so the run pushes
nothing; with no remote it reads `this repository has no remote`.

`--publish local` makes a run `local` in any repository. kingpin then reads
nothing from origin, not even its URL, and `run.json` records no `origin`.
`--publish pr` or `--publish branch` with no origin is a usage error that names
`--publish local`.

A local run takes a local issue only. Its base is `--base`, which must name a
local branch, or the branch the primary checkout has checked out. A detached
HEAD is refused, naming `--base`: `the primary checkout <path> has a detached
HEAD, so it names no base branch: name it with --base`. A branch with no commit
yet is refused, saying to commit to it first: `the branch <branch> checked out
in <path> has no commit yet: commit to it first`. `run.json` records
why as `base_why`: `--base chose it`, or `the branch checked out in <path>`. The
banner says `keeps the branch in this repository, with no remote: <why>`, and
names the branch with ` (local)`.

`kingpin review` with no origin takes a local branch.

In a local run, kingpin's own git calls and the prompts name the base in full,
as `refs/heads/<base>`: the diff (`git diff refs/heads/<base>...HEAD`),
merge-tree, and the conflict block's `git merge refs/heads/<base>`. A tag with
the base's name then cannot be read in its place. With the short name,
`git diff main...HEAD` compares with a tag named `main`, warning only
`refname 'main' is ambiguous`, and `git merge main` merges the tag and exits 0.
Measured 2026-12-17 on git 2.56.1, per the issue.

The run's branch starts at `refs/heads/<base>`, with no fetch. A local run never
fetches. At Setup, kingpin logs the way and its reason, and
`base: <base> (<why>)`. It has no GitHub checks; its checks step runs the base
branch's `.kingpin.yaml` checks, if any (see
[Checks that kingpin runs](#checks-that-kingpin-runs)), and with none it logs
`no checks: the run has no remote`.

Publish pushes nothing. It records the worktree's HEAD as the published commit
(`run.json`'s `pushed` keeps its name), writes `description.md` as a branch run
does, and logs a `publish` event, `published <sha> on <branch> (no remote)`,
which the timeline names `published <sha>`. A fix logs
`published <from>..<to> on <branch> (no remote)`, and its comment says
``Published `<from>..<to>`.``. The description event is
`<branch> (local) holds the work, with no remote; its description is <path>`,
which the timeline names `branch (local)` and whose detail shows the
description.

A fix of findings that made no commit stops as in a branch run, and its words
say "made no commit" and not "nothing was pushed". The fix comment's title ends
`: no commit`.

The conflict check is `git merge-tree` against `refs/heads/<base>`, with no
fetch. The base moves when the person commits to it during the run, which the
loop handles as it handles a base that moves on origin. The conflict block names
no fetch, and asks the lead not to rewrite a commit kingpin has published.

The run is named `<branch> (local)`: in the ready line, in each stop and reason,
in `kingpin status`'s `pr` row (`none: <branch> (local), with no remote`) and in
the view's header.

In a local run, the fixed part of every worker prompt is its own: it says the
run has no remote, that kingpin pushes nothing, and that the worker must not open
a pull request, push, or add a remote. It also says not to commit to, reset,
merge into or move any branch but the run's own, the base branch included,
because the worktree shares the repository's branches with the person's own
checkout; merging the base branch into the run's branch, when kingpin asks, is
allowed.

The run facts name the base in full, as `refs/heads/<base>`, and ask workers to
name it so in git commands: a tag with the same name would be read in its place.
The prompt for uncommitted changes says kingpin publishes only commits. The
prompt after a fix that made no commit says kingpin stopped the run, with no
word of a push.

In a local run, kingpin reads `refs/heads/<base>` when each worker's turn starts
and when it ends. When the base has moved, it logs a warning naming the role,
the turn and both commits, for example
`main moved during the lead's turn 5, from abc1234567 to def5678901: a worker may have moved it`. It is a warning and
not a stop, because kingpin cannot tell whether a worker or the person moved it.
A read that fails is skipped. A takeover is not checked, because a person
drives it.

At the end, at a cancel and in `kingpin prune`, kingpin removes a local run's
worktree when it has nothing uncommitted. It never deletes the branch, and asks
origin nothing. For a ship run the note is `removed the worktree <path>; the
branch <branch> holds the work, and stays`; for a review run it is
`removed the worktree <path>; the branch <branch> was there before the run, so
it stays`. A worktree with uncommitted changes stays, with the changes named. A
ship run's cancel note, and prune's note for an ended ship run, give
`git branch -D <branch>`, with `git worktree remove --force <path>` first while
the worktree stays; a review run gets no cancel or prune note. A merged run gets
no note. `kingpin prune` deletes the run's directory, and with it the description
and the comments. The branch stays.

A person reopens a run that ended ready from its branch in this repository (see
[Reopening a run after a ready verdict](#reopening-a-run-after-a-ready-verdict)),
and merges it into its local base branch (see [Merging after a ready
verdict](#merging-after-a-ready-verdict)).

### Checks that kingpin runs

A repository can name checks in a committed `.kingpin.yaml` at its root (see the
README for the keys). The person's decision of 2026-12-17 was that the commands
come from a file read from the base branch, so a branch cannot change its own
checks: kingpin reads it from `origin/<base>`, or from `refs/heads/<base>` in a
run with no remote, at every checks step, never from the run's branch or
worktree. A change to it in a branch takes effect once merged.

The evidence for a repository-run gate was the checks step as it stands. From 29
run directories on 2026-12-17: 25 runs on magellan, a repository with CI,
entered the checks step 89 times. 82 read a commit's checks, 3 found a conflict
first, and 4 found no check reported. 7 of the 82 found a failing check, in 7
different runs: 4 in round 1, and one each in rounds 2, 4 and 6. 4 runs on
kingpin's own repository, which has no CI, logged `no checks reported … going on
without them` at all 16 of their checks steps.

It reads the file's entry kind with `EntryAt`, not `FileAt`: `FileAt` answers
`""` for a symlink too, which would read as "no checks" and pass the gate. No
entry, or `checks: []`, means no checks. A file that does not decode or breaks a
rule, a directory, symlink or submodule at the path, or a git error stops the
run and records why in `run.json`'s `local_checks`; `kingpin resume` goes on
after the fix. Nothing runs when the step finds a conflict with the base branch
(see [A conflict with the base branch](#a-conflict-with-the-base-branch)).
`kingpin status` reads these checks from `run.json`'s `local_checks`, which the
loop writes at each checks step; status reads only the run directory.

The checks run on each commit kingpin publishes, one at a time in the file's
order, with `sh -c` in the worktree, stdin `/dev/null`, and kingpin's environment
without `KINGPIN_RUN` and `KINGPIN_ROLE`. A failure does not stop the next one.
Each log is `checks/<commit>/<name>.log`. Exit 0 passes; any other exit, a
signal, or the timeout fails. A check that changes `git status --porcelain`
fails, and its changes stay in the worktree for the lead's check fix.

The check-fix prompt gives the lead each failing check's command, result, log
path and the end of its log: at most its last 100 lines, or its last 20,000
characters when that is less, with control characters made printable. It also
lists the changes of a check that changed the worktree. The tail is bounded
because a log can be one line of many megabytes, and the tail goes into a prompt
and an event. The lead can reject a failure with its evidence and commit
nothing, and kingpin then runs the rejected local check again on the same commit
(see [Running a rejected check again](#running-a-rejected-check-again)); a
person cannot run a failed check again.

The loop logs a `check` event when one starts (`check test: make check, on
abc1234`) and when it ends (`check test: pass after 3m12s`, or `check test: fail
(exit 2) after 41s; log: <path>`; a recorded check's end has ` (recorded
earlier, not run again)` before `; log: `). The end event's Tool is `pass` or
`fail`: that is what the console colors, green or red as the checks' counts,
and what the timeline reads, so a command's own words are never marked. A row in
the console, `kingpin watch` and the view's events shows only the first line,
and the view's text of the event (`enter`) the whole event, with a failure's log
tail. A stretch with no checks summary is labeled by its last check event,
without a failure's log path.

A check's record in `checks/<commit>/<name>.json` holds its command, timeout,
exit, signal, timed_out, duration and changes. A record is
reused only when the command and the timeout match as well as the name: otherwise
a failure from the base's file would outlive the person's fix to it, since
`resume` returns to the same commit. A check cut short runs again.

The loop writes a record at the crash point `check:after` and starts a check at
`check:before`. While a check runs, its process is in `checks/running.json`; a
resumed loop stops it as it stops a worker an earlier loop left, before it goes
on. `kingpin cancel` with no loop running, and `kingpin prune --incomplete`, stop
it too. When the record cannot be read, or cannot be removed after the stop,
`cancel` warns and still ends the run; `prune` keeps the run, with a note. A dry
run says the run would stay only when the record cannot be read. A check is
stopped by `harness.Stop` at its timeout and when the loop exits,
and leaves no process behind, with the same grace as a worker; a background
process the check itself left behind after it exited is not stopped.

Kingpin's own checks are named `local/<name>` in results, events and the check
fix's items in a run with a pull request, to tell them from GitHub's; a run with
no pull request uses the bare name. Their log and record files keep the bare
name. A GitHub check itself named `local/<name>` shares its name with kingpin's.

In a run with a pull request, the `.kingpin.yaml` checks start when the checks
step begins, after the conflict check, and progress while kingpin waits for
GitHub's. `--checks-settle` waits for GitHub's checks only: GitHub registers a
push's checks 3 to 10 s after it (*The loop*, step 5), and a local check is
listed at once, so if it counted the settle wait would end before GitHub's
appeared. The step ends when no check of either kind is pending: GitHub's are
bounded by `--checks-wait` from the end of the settle wait, and kingpin's by
their own timeouts. The step logs one summary over both kinds, such as
`checks on abc1234: 2 pass, 1 fail (failing: local/lint)`.

### Reviewing an existing PR or branch: `kingpin review <pr|branch>`

`kingpin review` takes an existing PR, or a branch in a run with no pull request,
through steps 5 to 8 of the loop: checks, review and fix, until a stop condition.
It is how work done another way gets the same review loop, for example a PR that
a person wrote, or one whose run has ended. A run that only stopped, at
`--max-rounds` for one, needs no new run: `kingpin resume --max-rounds <n>` goes
on with the lead session that did the work, as ship_issue.py's own resume
command does.

Review picks how its run publishes by ship's own rule: a PR run when origin is
on GitHub, a `branch` run when origin is not on GitHub or `--publish branch` is
given, and a `local` run with no origin or `--publish local`. In a PR run the
argument is a PR number or URL; another argument is a usage error that names
`--publish branch` and `--publish local`, as is `--base` or `--file` on a PR
run. In a branch or local run the argument is a branch's name, and a branch
named `123` is a branch.

- The branch must exist: in a local run, in this repository; in a branch run, on
  origin. An argument that looks like a PR number or URL says that there are no
  pull requests here, giving the way's reason; another name says the branch is
  missing.
- The branch must not be checked out in a worktree, which git allows in only
  one. kingpin checks this before it chooses the base, because a local run's
  default base is the branch checked out in the primary checkout, which would be
  that same branch.
- The base is `--base`, or origin's HEAD in a branch run (refused with no HEAD,
  naming `--base`), or the branch checked out in the primary checkout in a local
  run (refused on a detached HEAD, naming `--base`). The branch must have commits
  past the base: a local run counts `refs/heads/<base>..refs/heads/<branch>`
  with no fetch, and a branch run fetches the base and branch first and counts
  `refs/remotes/origin/<base>..refs/remotes/origin/<branch>`.
- In a branch run, a local branch of the same name, when there is one, must be
  at origin's head, because Set up makes the worktree on it. kingpin refuses
  otherwise, before the run exists, naming `git fetch origin <branch>:<branch>`
  for a local branch that is behind and `git push origin <branch>` for one whose
  commits origin lacks.
- The description is `--file`, whose first line is the title and whose rest is
  the body, or the branch's non-merge commits, oldest first, as
  `### <sha10> <subject>` with each body under it, under the branch's name as
  title. The run's ID is `<repo>-review-<slug>-<YYYYMMDD-HHMMSS>`, where `<slug>`
  is the branch's name made branch-safe (`kingpin/x` gives `kingpin-x`), and its
  worktree `../<repo>-review-<slug>`.
- In a branch or local run the branch stays at the run's end and after `:merge`.
- Set up makes a worktree on the PR's branch, or the branch under review. Git
  allows a branch in only one worktree, so when the branch is checked out
  somewhere else, kingpin names that directory and stops.
- There is no Clarify or Implement step, and no requirement map. The reviewer's
  intent pass reads the issues that the PR closes, if any, and the PR body.
- The lead is a fresh session that picks the PR up, as ship_issue.py's `--pr`
  does: its first turn tells it that it did not write the code, and to read the
  diff first.
- kingpin leaves the PR body as it is, with one addition: decisions from the lead's
  questions, and a person's request after a ready verdict, go under `## Decisions`.
  So a fix cannot correct the description here, as it can in a run that opened its
  PR: kingpin sends such a correction back, and a finding about the description is
  for a person.
- A review run of a branch, in a run with no pull request, keeps what the branch
  is for in `issue.md`: the title line, then the body. It records the title in
  `run.json`'s `title`, and the branch's head at creation as `pushed`. Setup
  ends the run, not ready, when the worktree's HEAD differs from that head,
  because a resume could not get past it. The end removes a clean worktree, as
  any end does. The reason names the `kingpin review <branch>` command that
  starts a new run on the branch as it is now; a later `kingpin resume` on the
  run names the same command. Setup writes
  `description.md` from the body, with the `## Decisions` section, and logs its
  path. Decisions rewrite it. A fix never does, since the run has no `done`.

### The review contract

Ported from ship_issue.py, whose docstring records the evidence for it. Its
predecessor, `ship-issues.sh`, ran 5 rounds on one PR without
approving (must-fix counts 9, 2, 2, 2, 2; $52). Three independent reviews of one SHA
returned must-fix counts of 2, 1 and 1, with 9 distinct findings, 7 of them seen by
only one reviewer: an open-ended review samples the diff. So a round is bounded and
checked:

- until a person reopens the run after a ready verdict, each round reviews the
  whole PR, never only the commits since the last round; from then on, each
  review covers the change since that verdict, all of it;
- each round's reviewer is a fresh session, bound to a profile, never the lead's
  own session;
- a review carries a coverage table that names every changed file, plus
  `claims checked: N` and `code paths: N` counts, and a review missing any of them is
  sent back once, in the same session;
- a review lists every untested path: a new or changed code path with no test that
  fails when the path is broken. A test that only runs the path does not count.
  Each untested path is a finding, named by its number in the review's findings,
  or carries the reviewer's reason it is not one, and a review whose list says
  neither is sent back like one with no list. The review comment shows the list,
  and the lead that fixes the round gets all of it, so that one fix can close
  every gap the review saw;
- a fifth pass, Behavior, after Paths: it lists each way the change makes the
  program behave differently from the base branch, and checks each one against
  the issue, the PR's description, its Decisions and the code's own comments. A
  difference that none of them states, or that one of them denies, is a finding.
  It looks at six things: the inputs that now get a different result; callers
  and twins (another implementation of the same rule) of what the change alters;
  what else stops when a new call fails; a read that stops part way and starts
  again; real input replayed through the base branch's code and the change's,
  when the repository keeps recorded input or says how to replay it; and, when a
  doc and the code disagree, deciding which is wrong before filing it. With a
  ledger, the Ledger is pass 6;
- a review lists every change in behavior it finds in `changed_behaviors`, one
  entry per behavior, with `path`, `line` and `what` (the input, and what it now
  gets). Each entry gives either `stated`, one of `issue`, `description`,
  `decisions` or `comments`, or `finding`, the number of its finding counting
  from 1; in a review whose prompt quotes a person's request after a ready
  verdict, as each review of the change since the reopen does, `stated` may
  also be `request`, for a change the request asks for, and a review that does
  not quote it finds such a change in `decisions`, where kingpin records the
  request; it is `[]` when the change alters no behavior. kingpin sends a
  review back once, as it does for `untested_paths`, when the list is missing;
  an entry has no path or no `what`; an entry has neither field, or both;
  `finding` is out of range; or `stated` is not one of the places that review
  takes. kingpin keeps each entry on its finding when it sorts the findings by
  severity. A finding that an entry names
  may not carry `missing_test`: kingpin sends such a review back. So the
  `full_reviews` rule never exempts a change in behavior that the PR does not
  state;
- a finding is about what the change does: it sits at the line of the change
  that causes it, and names in `what` each line outside the diff that the change
  makes wrong, such as a caller, a twin or a doc. This replaced
  "Do not propose changes to code the diff does not touch." It means the
  `full_reviews` rule's `git blame` reads the line of the change, which a later
  fix can alter, not the line of a caller that no fix touches;
- a ledger: each round re-checks the previous round's blocking findings against the
  current code, not the lead's fix comment, and lists any still open again at the
  same severity;
- after `--full-reviews` rounds (default 2), a new missing-test finding on code
  the previous round's review read does not block;
- severity follows consequence (high, med, low, nit), and a merge gate,
  `--block-on`, defaults to `med`;
- a fix makes the narrowest change and touches nothing else, except for a missing
  test. A lead that accepts a finding that a code path has no test does the Paths
  pass again over the whole diff, or over the change since the ready review in
  the fix a reopen starts and in a fix after a review of that change, and tests
  every path that has none, not only the paths the finding names: a test for a
  path the PR adds or changes never widens a fix. A test is also a fix that a
  finding below the gate can have, as a text-only edit is.

The list of untested paths took the place of a count on 2026-12-10. Nothing tied
the count to the findings. Of 19 reviews across 12 runs on 2026-12-09 and
12-10, 11 counted untested paths, 34 in all. Four of those 11 raised no blocking
finding, and their verdicts were ready: one counted 13 untested paths of 55, and
raised one finding on a missing test, a low. Why the others were no finding was in
the reviewer's notes, when it was anywhere, and the lead that fixed a round never
saw the paths its findings did not name. In two of the 12 runs, the second review
blocked on a path in code that the first review had read and that the fix between
them had not changed, and each of those runs needed a third round.

Until then the Paths pass asked for "the test that exercises" a path. What the
reviewers blocked on was stricter: 11 of the 12 blocking findings of those runs
were a path with no test that fails when it is broken, and some of those paths had
a test that ran them. The pass now asks for that test by name, of the lead as of
the reviewer.

The fix rule for a missing test dates from 2026-12-10 too. Of those 12 runs, 5
needed a fix. The rule was the narrowest change for every finding, and the fixes
tested the paths their findings named. In 2 of the 5 runs, the next review then
blocked on another untested path, in code that the review before it had read and
no fix had changed, and each run needed a third round. In another, the lead left
two low findings alone "because they need a new test or a behavior change". The
rule spells the pass out, because the lead of a `kingpin review` run never saw the
passes. With a sidekick bound, the prompt of a fix also says that a fix, or the
tests one needs, can go out on a brief, and where a brief goes: the leads of those
runs did all 11 fixes themselves, 7 of a review's findings and 4 of failing checks,
and the prompts had named `delegate` only as a status a turn could end with.

The lead's fix can reject a finding, which ship_issue.py's cannot, but a rejection
does not close it: if the next reviewer still finds the problem in the code, the
finding blocks again. So a disagreement between the lead and the reviewer stops the
run, on a fix of a review's findings that made no commit or at `--max-rounds`, and
a person settles it, with the worktree and both sessions still there. The stop on
a fix of findings that made no commit is settled either way: `--message` has the
lead fix the findings, or `--dismiss` (or `:dismiss`) accepts the lead's
rejections; the `--max-rounds` stop goes on with a higher `--max-rounds`. A
dismissed finding does not block, the next Ledger leaves it out, and after a
reopen a re-list of it does not block
(see [Settling a fix that pushes nothing](#settling-a-fix-that-pushes-nothing)).
A failing check is no such disagreement: no reviewer takes part, and the check
settles it by running again
(see [Running a rejected check again](#running-a-rejected-check-again)).

The problem is that a review samples the space of untested paths: later rounds
block on code that earlier rounds passed. By 2026-12-16, 42 runs created from
2026-12-08 to 12-15 had reached a review. The first ready verdict came in round 1
for 26 runs, in round 2 for 8 and in round 3 for 4; the other 4 were not ready
within the default `--max-rounds` of 3. Of the 72 blocking findings, 63 said that
no test fails when a path is broken, in code that behaved as intended. The other
9 were 5 behavior bugs, 2 wrong operator-facing texts, 1 lint failure and 1
conflict with the base branch. The fixes held: the lead accepted all 70 blocking
findings it was sent, and the next review's ledger marked 66 of 68 fixed. A
blocked run stayed blocked at the same rate. Round 1 blocked 16 of 42 runs; of
the runs still not ready, round 2 blocked 8 of 16 and round 3 blocked 4 of 8. Of
the 31 blocking findings raised after round 1, 25 were on code or text that was
in the PR at round 1 and that round 1 had not blocked on: 21 missing tests, 3
behavior bugs and 1 stale README paragraph. 3 were on code a fix had added, 2
were fixes left incomplete, and 1 was a conflict with the base branch. The 29
reviews of round 2 found 3 of the 5 behavior bugs, and 13 new missing-test
findings on code that round 1 had read. The 24 reviews of rounds 3 to 6 found no
bug: 9 new missing-test findings on code already reviewed, 1 incomplete fix, 1
stale README paragraph and 1 conflict with the base branch.

In the runs created from 2026-12-11, whose reviews list each untested path, round
1 found 88 blocking untested paths. Later rounds found 43 more on code an earlier
review had read, 34 of them in round 2. 2 of the 5 bug findings were the finding
of an `untested_paths` entry, so that link alone does not tell a missing-test
finding from a bug. That is why the reviewer marks `missing_test`.

The `full_reviews` limit (default 2) bounds how many rounds are full rounds. In
rounds 1 to `full_reviews`, every finding at or above `--block-on` blocks, as
before, except where the reopen rule applies: after a reopen, a finding on older
code does not block unless it ranks high or re-lists an earlier finding, and a
finding that re-lists one a person dismissed does not block at all (see
[Reviewing the change since a ready verdict](#reviewing-the-change-since-a-ready-verdict)).
A value at or above `--max-rounds` makes every round a full round; round numbers
are the run's own, and a round after a reopen counts like any other, with the
reopen rule applied in it as in any review after a reopen. In a
later round, a finding is exempt and does not block when the reviewer marked it
`missing_test`, its `previous` is empty, and every line it names was last changed
in a commit the previous round's review read. The lines are its own `path:line`
and the `path:line` of each `untested_paths` entry it is the finding of. For
each, kingpin runs `git blame` at the commit this round's review read, and the
line passes when the commit blame gives is the commit the previous round's review
read or an ancestor of it. kingpin decides this from git, never from the
reviewer. `git blame` runs without `-M`, `-C` or `-w`, so a moved or reindented
line counts as changed, and its finding blocks. `git blame` always follows a file
renamed whole, so a line of a file that a fix renamed keeps the commit it had, and
passes: the previous review read it. When kingpin cannot tell, the
finding blocks, and kingpin logs a warning naming the finding and the reason.
That covers a place with no line, a line not in the reviewed commit, the previous
round's review or the commit it read not recorded, that commit not an ancestor of
this round's, and any git error. The rule is in `internal/flow/fullreviews.go`.

A finding has an optional `missing_test` boolean. The reviewer sets it when the
code does what the issue, the PR's description and the code's own comments say,
and the finding is only that no test fails when the path is broken. A finding
that also names wrong behavior, or behavior one of those texts denies, does not
carry it: a bug on an untested path is a bug. A `missing_test` finding must be
the finding of at least one `untested_paths` entry; a review that breaks this is
sent back once, like any other problem with the status. The reviewer's prompt
explains the field the same way in every round, and does not say which rounds are
full or that a finding may not block. Its sentence on what blocks is "only a
finding ranked high or med blocks the merge" at the default `--block-on`, true in
every round.

Each round's `findings.json` records the commit the review read (`commit`) and
`exempt: true` on each finding the rule exempts. kingpin decides both once, as it
records the review. A resumed loop reads them back and reaches the same verdict.
A later `--full-reviews` given on a resume applies to the rounds reviewed after
it. A review recorded before this change has no `commit`, so the round after it
cannot tell, and its findings block. The limit is recorded in `run.json`'s limits
and shown in `kingpin status`'s limits row.

An exempt finding is a finding below the gate, in every place that tells the two
apart. It is not among the verdict's blocking findings, so a round whose only
findings at or above the gate are exempt can be ready. The review comment lists
it with the other findings, marked `does not block`, with the reason (only a
missing test, on code that round N-1's review read, and round N is past
`--full-reviews` K), and the verdict part of the comment says how many there
were. The round's verdict line, in the console, `kingpin watch` and the view,
gives the count, for example `round 3: ready-to-merge (0 findings blocking, 1
not blocking after --full-reviews 2; checks: 1 pass)`. When the round has a fix,
the fix prompt lists it with the findings below the gate, under "These findings
rank below the gate, or do not block:", with its reason. The rule that a finding
below the gate gets only a text-only edit or a test now covers the findings
listed as not blocking too. It is not in the next round's ledger unless a person
picked it. After a ready verdict, `kingpin resume --fix` and `:fix` can pick it,
like any finding of the last review; the fix prompt then says the person picked
findings "though they do not block". A picked exempt finding that the next review
finds still open is listed again with its `previous` set. The rule exempts only
new findings, so it blocks, unlike a picked finding that ranks below the gate.

The rule accepts two limits. A run that this rule ends earlier gets fewer
reviews, and a later review might have found a bug; a person who wants more
reviews raises `full_reviews`. A fix can weaken or delete a test of a path whose
code it does not change. A later review then lists that path as untested, on
unchanged code, and the finding does not block; the rule does not try to catch
that.

Replayed over those reviews, the rule with `full_reviews` 2 leaves 2 of those 4
runs not ready within 3 rounds. One was blocked in round 3 by a conflict with the
base branch, which since 2026-12-15 the loop finds before the checks. The other
was blocked by an incomplete fix. The rule leaves 5 listed untested paths
unfixed at a ready verdict.

The cost is a review that did not run. A 25th such review ran later on
2026-12-16, a round 4. It found that the PR changed what one input does, on a
line from its first commit, though its description said that behavior stays as
it was. Three reviews had read the line, and no test covered it. That run had
only missing-test findings on unchanged code in its round 3, so the rule would
have ended it ready there, and round 4 would not have run. Before this change,
the missing-test findings decided how many reviews a run got; now `full_reviews`
does.

Every line of the PR gets at least one review in which a missing test on it
blocks, and the lines round 1 read get `full_reviews` of them.

The review comment's Passes line gains the counts, for example
`behaviors changed 4 (not stated 1)`. "Not stated" counts the entries that name
a finding. `findings.json` records `changed_behaviors`. A review recorded before
2026-12-16 has no list, still reads, and shows `behaviors changed ?`, as an
untested count shows `?` for a review recorded before 2026-12-10. The comment
lists no behaviors, only the counts: the unstated ones are among the findings.

When the base branch has a `REVIEW.md` at the repository's root, the reviewer's
prompt quotes it under a heading of its own, just before the passes. kingpin
reads it from the base branch as the worktree has it, `origin/<base>`, with
`git ls-tree` and `git cat-file` (`FileAt` in `internal/git`). It never reads the
PR's copy, so a pull request cannot change the guide its own review reads. Text
past 20,000 characters is cut, with a line that says so and how to read the
rest: `git show origin/<base>:REVIEW.md`. The prompt says what the guide is: the
repository's own list of what its reviews check. The reviewer applies its checks
with the passes. kingpin's severity rules, its gate and the status block still
decide: where the guide ranks findings its own way, or says what to post and
when, kingpin's rules apply. A blank file, or a `REVIEW.md` that is a directory,
a submodule or a symlink, is no guide: a symlink's blob is the path it points
to, not that file's text; with no guide the prompt is as before. A git error
reading it is a warning, and the review goes on without the guide: the guide
helps a review, and a run does not stop for it. A loop stopped while it reads
the guide stops, as at any other point, and reads the guide again when it
resumes. `ls-tree --format` needs git 2.36 or later; on an older git, each read
is that warning. kingpin reads no other path
or name, and no config key changes it.

The Behavior pass and the review guide date from 2026-12-16.

**Why.** The passes read what a change says, not what it does: Hunks walks the
diff, Claims checks the prose against the code, and Paths names the test for each
path. None asked which inputs now get a different result, what happens to code
that uses the changed code, or what else stops when a new call fails.

**The measurement.** It covered 41 runs of one private repository, created from
2026-12-09 to 12-16, and the 35 of their PRs that merged. 13 of the 35 had a
teammate's review before the merge. In 5 of the 13, the teammate found a problem
in behavior that no kingpin review of that PR had reported, and each was
reproduced or confirmed in the code.

**The five problems.**

- a new fallback lookup, by an id the source had re-keyed, could bind an item to
  another item between the same two participants (reproduced);
- one of four implementations of one name rule disagreed with the other three on
  a class of names;
- a new read of one source sat in the same `try` block as the work for a second
  source, so a failed read also dropped the second source's alerts (reproduced
  with a probe);
- a read that stopped part way and started again could skip a row;
- a change decided which side an outcome belonged to from free text, though a
  structured field gave it, and a one-off repair script could delete real
  records.

**The PR no teammate reviewed.** It added 7,885 lines and was ready in round 3.
17 minutes after it merged, a teammate who read the code filed a bug in it: an
item whose participant was not bound could link to the other participant's item.

**Twice, a review had the problem in hand and filed it as wording.** A round-1
review found that a doc named a helper the code did not call, and ranked it low,
as a wrong doc. The fix changed the doc. Both teammates who reviewed the PR asked
for the code to call the helper. A review ranked a docstring's false reasoning
low. A teammate found the path to data loss behind it. Hence the Doc-or-code
part: when the text says what the change was meant to do, the code is the
finding.

**The round-4 review.** This section already describes it, in "The cost is a
review that did not run". This pass is the answer to that cost: with
`full_reviews` at 2, behavior problems must be found in fewer reviews.

**The repository's `REVIEW.md`.** Its list of what to always check names the kind
of 3 of the 5 problems: a new fallback lookup, two implementations of one rule
that must agree, and the reach of a bulk delete. The prompt had not mentioned the
file, so a reviewer read it only if it came across it.

**Accepted limits.**

- each review does more work, so it takes longer and costs more. In those runs a
  review cost about $10 and took about 18 minutes;
- the pass samples, as the others do: a review lists the changes it finds, not
  every one;
- kingpin does not know where a repository keeps recorded input. The reviewer
  finds it from the repository's docs, or says it found none;
- a `REVIEW.md` written for another tool can ask for what kingpin's rules do not
  allow, such as posting only some findings. kingpin's rules apply, and the
  prompt says so.

**Out of scope.**

- a config key for the guide's path;
- a `changed_behaviors` report in the lead's `done`;
- a separate session or model for the pass.

#### Reviewing the change since a ready verdict

When a person reopens a run that ended ready, kingpin records the ready review's
round and the commit it read in `run.json` as `reopened`, for example
`"reopened": {"round": 2, "commit": "<sha>"}`. A later reopen replaces it, and a
resumed loop reads it back. Every review after the reopen covers the change since
that commit, all of it, until the next reopen moves the start. A review before
the first reopen covers the whole PR, as before.

The reviewer's prompt says what the change is: the branch's own commits since the
ready commit, with `git log --first-parent --no-merges -p <ready>..HEAD`, and for
each merge of the base branch since then `git show --remerge-diff <merge>`, which
is the merge's conflict resolution only; kingpin lists the merges. Fixes of
failing checks and of the findings of any review since are part of the change
too. The rest of the PR had a review that found it ready, and the reviewer reads
it only to judge the change: what the change calls, what calls it, and what it
makes untrue. The prompt gives the files the change touches, with counts, in
place of the PR's files, and the review's coverage table names those files;
coverage of a path the change does not touch draws a warning. The passes change
as follows:

- **Intent** reads the issue, the PR description, the findings the person
  picked, and what they asked; every review since the reopen is told the picked
  findings and the request, not only the first.
- **Hunks** reads the change.
- **Claims** checks the prose the change adds or changes, including the PR
  description where a fix since then changed it.
- **Paths** lists every code path the change adds or changes.
- **Behavior** lists each way the change makes the program behave differently
  from the commit the ready review read, not from the base branch, and replays
  real input through that commit's code and the change's.
- **Ledger** follows as before, as pass 6.

A finding goes at the line of the change that causes it, with a line elsewhere
that it makes wrong named in `what`. When deleted lines cause it, the finding
gives the file and no line, and names the deleted lines in `what`.

When kingpin cannot work the change out, the review covers the whole PR, and
kingpin logs the warning `review round N covers the whole pull request, not only the change since round M's review found it ready: <reason>`. The reasons are: the
commit is not recorded; the ready commit is not in the history of the commit
under review, for example after a rebase; git cannot list the change; a merge
since then brought in a commit that is not on the base branch (`origin/<base>`),
because a review must read such code and only the base branch's own code is left
out; or the ready review's `findings.json` cannot be read. A run reopened by a
kingpin from before this change has no record: its reviews cover the whole PR,
as before, with no warning.

In a review of the change, kingpin runs `git blame` at the reviewed commit on
each line a finding names: its own `path:line`, and that of each
`untested_paths` entry it is the finding of. It blocks when at least one line
blames to a commit of the change, a commit of
`git rev-list --first-parent <ready>..<reviewed>` or a merge's conflict
resolution. When every line is older, kingpin records where it came from: a line
in the ready commit's history is `"older": "reviewed"`, and a line that a merge
of the base branch brought in is `"older": "base"`. The finding does not block
(`"exempt_reopen": true`), unless it ranks `high` or re-lists an earlier finding
(`previous` is set): then it blocks. When kingpin cannot tell, which covers a
finding with no line (deleted lines), a line git does not know, and any git
error, the rule does not exempt the finding, so it blocks when it ranks at or
above `--block-on`. kingpin warns when it ranks at or above `--block-on` and has
no `previous`, a `high` finding included:
`review round N: the reopen does not keep R<N>-F1 from blocking: kingpin cannot tell whether it is on code that round M's review found ready (<reason>)`. Checks and
conflicts block as before.

A finding whose `previous` names a finding that a person dismissed carries that
dismissal, with its time and the lead's reason and `of` naming the dismissed
finding, and does not block, whatever lines it names. kingpin reads each earlier
round's `findings.json` once; when one cannot be read, it logs the warning
`review round N: reading round M's review to check R<N>-F1's previous R<M>-F2:
<error>` and decides the finding as before. This applies only after a reopen:
without one, a re-list blocks as before.

kingpin decides once, as it records the review. `findings.json` keeps `change`
(the ready round and commit, the number of commits, the merges, and the line
counts), `older`, `exempt_reopen`, and a finding's `dismissed`; a resumed loop
reads them back and reaches the same verdict. `TestKillAtEveryPointAfterAReopen`
kills the loop at each of its 30 points after a reopen, and checks this.

The reopen rule decides first, and then the `full_reviews` rule, unchanged. A
finding both rules keep from blocking counts under `full_reviews`, with that
rule's reason. A finding the reopen rule could not place is left alone by
`full_reviews`, so it blocks; when `full_reviews` cannot tell, it logs `review round N: the full_reviews rule does not apply to R<N>-F1: kingpin cannot tell whether it is on code that round M's review read (<reason>)`. When the previous round's review covered only a change, it did not read older
code, so `full_reviews` leaves a finding on older code to the reopen rule. When
this review covers the whole PR after a review that covered only a change,
`full_reviews` cannot tell what was read, so each of its candidates blocks with
the warning whose reason is `round N-1's review read only the change since round
M's review`.

The review comment says what the review covered, for example
`This review covers the change since round N's review found the pull request ready, at <commit>: 2 commits, 6 changed lines (+4/-2).`
kingpin prints the commit shortened to 10 characters. It notes on each finding on
older code that the reopen rule did not leave to `full_reviews` that it is on
code that round N's review found ready, or that round N's review found ready or
a merge of the base branch brought in. A finding the reopen rule exempts at or
above the gate is also marked `does not block`, with the reopen reason; a finding
both rules keep from blocking is marked with the `full_reviews` reason instead.
The verdict line counts the reopen rule's findings after any `--full-reviews`
count, for example
`round 3: ready-to-merge (0 findings blocking, 2 not blocking after the reopen; checks: 1 pass)`.
The fix prompt lists them with the findings below the gate, under "These findings
rank below the gate, or do not block:", each with its reason. The next ledger
leaves them out unless a person picks them, and `:fix` and `--fix` can pick them
after a ready verdict.

The fix rules' Paths pass, for a fix that accepts a missing-test finding, covers
the change since the ready commit, not the whole diff, in two cases: the
reopen's own fix, and a fix after a review of the change (`FixRules`). The
reopen's own fix gets `PickedFixRules` when the person picked findings that do
not block, and otherwise `FixRules`, when a gate the resume set makes a finding
of the ready review block. After a whole-PR fallback review, it covers the whole
diff as before.

The review after a reopen does not read the rest of the PR again. In the
evidence below, those reviews raised 8 med findings on such lines. A person who
wants a fresh whole review runs `kingpin review <pr>`, or `kingpin review <branch>` in a run with no PR. A finding on older code
that does not rank high does not block, whatever its kind, unless it re-lists an
earlier finding; a finding that re-lists one a person dismissed does not block
at all (see [a dismissal's re-list](#settling-a-fix-that-pushes-nothing)). Lines
that a clean merge of the base branch brings in are not
reviewed: they are the base branch's code, and the checks run on the merged
result.

Measured over 41 runs of one private repository, created 2026-12-09 to 12-16,
which a person reopened 25 times:

- Each of the 25 reopens picked findings that did not block. 3 also merged the
  base branch in, and 1 of those also carried a request.
- The reopen's own change was small: a median of 45 changed lines, against 1,424
  in the whole PR; 2,286 lines in all 25, against 50,154.
- The 25 reviews after a reopen cost $269 and 8.3 hours. The 25 fixes cost $52
  and 2.9 hours.
- 20 of the 25 reviews raised no blocking finding. The other 5 raised 8, all med,
  all on lines the ready review had read: 6 missing tests, a test that passes
  only on its first run in a process, and a stale README paragraph. None was on
  the reopen's change.
- Of all 63 findings of the 25 reviews, 43 were on lines the ready review had
  read, 12 on the reopen's change, 1 on a line from the base branch, and 7 named
  no line `git blame` could place.
- 7 of the 25 reopens came after a ready verdict that was itself the review of a
  reopen.
- 13 of the 25 reviews were in round 2, which `full_reviews` (default 2) keeps a
  full round. Of the 8 blocking findings, that rule would exempt the 4 in rounds
  3 and later, all missing tests. It changes nothing about what the 25 reviews
  cost.

The rule exists because the review after a reopen read the whole PR, a median of
32 times the lines of the change it followed (22 times over all 25), cost 5 times
what the fix did, and found nothing on the change that blocked. The code is in `internal/flow/afterreopen.go` and
`internal/review`.

### Correcting the description

The reviewer's Claims pass checks the PR's description against the code, and the
severity rules say that a text-only finding is fixed whatever its rank. But kingpin
writes the description, from `done`'s summary and requirement map, and the lead
cannot edit it. Until 2026-12-10 a `fixed` status had no word for what the
description should say, so it stayed as `done` wrote it. Of 53 findings across 12
runs on 2026-12-09 and 12-10, 11 were about the description alone, and 5
more named it beside a comment or a doc; all 16 ranked low. Three reviews of
one PR each reported
the same wrong sentence in it, and the PR merged with it. In four other runs the
description went stale after a fix round: a count of tests that the fix had added
to, or a sentence about a gap that it had closed.

So a fix corrects the description in its status:

- **`fixed` carries the corrected text.** A `summary`, a `requirements` map, or
  both, each whole. kingpin puts them in place of `done`'s, writes the description
  again around them (the issue, the decisions and its last line are kingpin's own),
  says so in its output and in the fix comment, and keeps the corrected `done` in
  `run.json`. The fix prompt says when to send them: when a finding is about the
  description, or when the fix makes a sentence or a row of it untrue. The prompt
  of a check fix says it too.
- **An entry can name the description.** The entry of a finding whose fix is in
  the description alone has `"description": true` in place of a commit. A fix
  that made no commit goes on to the next round when such an entry answers a
  finding kingpin asked about, since the next review reads the description again.
  A fix of findings that only rejects still stops for a person, and kingpin writes
  its correction of the description first.
- **kingpin sends back a correction it cannot take:** a `summary` that holds the
  parts kingpin writes itself, as when the lead read the description and sent all
  of it back; a `"description": true` beside a summary and a map that change
  nothing, or on a failing check, which no description fixes; and any of the three
  in `kingpin review`, where the description is a person's (see
  [Reviewing an existing PR or branch](#reviewing-an-existing-pr-or-branch-kingpin-review-prbranch)).
- **kingpin writes the whole description again** from the run's state, as Publish
  does. What a person changed in it by hand since Publish is lost; GitHub keeps
  the description's history.

The run's state takes the correction only as the fix's end is saved. So a loop
that is killed after it wrote the description finds the same correction to make
when it resumes, and writes nothing, because the description is already that one.
`TestKillAtEveryPoint` kills the loop before and after the write.

### What done means

The lead decides when work is done, so its bar is written down. Passing tests are
only the floor, and what a report says was verified is the sidekick's own claim.
Before the first review the lead has no findings, but it can know the reviewer's
criteria, so the lead, the sidekick and the reviewer work to one definition:

1. **The repository's checks pass.** Its pre-commit hooks run on every commit an
   agent makes, and kingpin waits for the PR's checks before every review (step 5 of
   [the loop](#the-loop-kingpin-ship-issue)). A failing check goes back to the lead
   without a review round: ship_issue.py's severity rules, which the review contract
   ports, rank a broken build or a failing test `high`, so a review would block on
   it anyway. The lead rejects a failure unrelated to the change with its evidence
   and commits nothing for it; kingpin then runs the failed jobs again on the same
   commit, and a rejection cannot let a failing check through.
2. **Every requirement is accounted for.** The lead's `done` status maps each
   requirement it finds in the issue to the commits that meet it and the test that
   shows it, or to its reason for having no test. kingpin checks the map's form:
   every commit it names is on the branch, and every entry names a test or gives a
   reason. It cannot check that the map covers the issue, so it puts the map in the
   PR body, where the reviewer's intent and claims passes check it against the issue
   and the code.
3. **The work clears the reviewer's bar.** The review contract's passes check every
   claim the change makes in prose; name, for every new or changed code path, the
   test that fails when the path is broken, and its severity rules rank an untested
   path `med`, which blocks at the default `--block-on`; and list every change in
   behavior the change makes, each checked against the issue, the PR's description,
   its Decisions and the code's comments. The passes and the rules
   live in `internal/review`, not in a prompt set, so every pairing is held to the
   same bar and evaluations compare like with like. kingpin gives them, with the
   run's `--block-on`, to the lead as well as to the reviewer. Before it ends its
   turn with `done`, the lead applies them to the branch's diff against its base,
   and fixes or delegates anything at or above `--block-on`. The reviewer then
   checks the same things from a fresh session.
4. **The lead reports its Paths pass.** Its `done` status gives the number of new
   or changed code paths (`code_paths`), and lists each one with no test that fails
   when it is broken (`untested_paths`), with the lead's reason for leaving it so.
   kingpin checks the report's form: a `done` with no count or no list is sent
   back, and so is an untested path with no reason. As Implement ends, kingpin
   shows the person running the run what the pass found. A path left untested is a
   warning, with the lead's reason, and the warning says when a review would block
   on it at the run's `--block-on`.

The bar also tells the lead to state each change in behavior it means to make in
its summary or its decisions. kingpin puts those in the PR's description, so the
reviewer finds the change stated, and an unstated one is a finding; the lead
cannot edit the description itself. When the base branch has a `REVIEW.md`, the
bar names it and tells the lead to read it as the reviewer gets it, with
`git show origin/<base>:REVIEW.md`, and to apply its checks before `done`. The
bar does not quote it: the lead works in the repository. kingpin learns whether
the guide exists as Clarify ends, when it builds the Implement prompt. `done`
carries no report of the Behavior pass, only of the Paths pass.

The briefs carry the bar to the sidekick. Even a goal-level brief says what the work
must meet, such as which behavior needs a test and which command shows it passing;
a pairing changes only how much the brief says about how to get there. The lead
checks what comes back against the bar, not against the report.

How strictly the lead applies the bar is a trade-off. Too strictly, and the lead
redoes the sidekick's work, as Cognition's Opus lead tended to. Too loosely, and the
problems surface in review instead, spread over rounds that each review the whole
PR. The right setting depends on the pairing, so it is prompt text (see
[Prompts per pairing](#prompts-per-pairing)), and evaluation shows whether it is set
right (see [Evaluating a pairing](#evaluating-a-pairing)).

kingpin cannot see how thoroughly the lead applied the passes. The report in `done`
shows that the Paths pass ran and what it found, not how well it ran. It is asked
for because the lead's own account of that pass told a good deal about the first
review, and was prose in the last reply of Implement when it was anywhere. Across
12 runs on 2026-12-09 and 12-10:

| The lead's last reply in Implement | Runs | Ready in round 1 |
|---|---|---|
| said that every code path had a test | 5 | 5 |
| named untested paths, and left them | 2 | 0 |
| reported a few mutation checks, and no pass over the paths | 5 | 2 |

The two leads that left paths untested judged the gap too small to block: one
ranked its three paths low, and the other wrote that nothing realistic triggers
its one. One of the two first reviews then blocked on a path its lead had named.
So the bar tells the lead what it tells the reviewer: an untested path is `med`
unless there is a reason it is no finding, such as that breaking it changes
nothing a caller can observe, and an unlikely trigger is not such a reason.

The report does not go into the PR's description. A fix round would leave it stale
there, as fix rounds left the descriptions of four of these runs (see
[Correcting the description](#correcting-the-description)). It is also the lead's
claim about its own work, which a reviewer should not start from: the reviewer
does the pass itself, from a fresh session. What the lead wants the reviewer to
know about a path it left untested, it says in its summary.

### Questions for a person

A lead often needs decisions from a person before it can plan, and sometimes later.
Headless only means that nobody sees a turn while it runs; a session lasts across
turns. So the lead asks by ending its turn with a `questions` status, and the
answers arrive as its next turn, in the same session, with its context intact. Every
harness can do that, so none needs a way to ask in the middle of a turn.

Each question gives the options, the lead's recommendation, and whether a wrong
guess would be cheap or expensive to undo. kingpin shows the options under the
letters A, B, C, … in their order, and the lead names the option it recommends by
its letter, in `recommended`, and says why in `recommendation`. For a question with
no options, `recommendation` is the answer it recommends. A lead that labels its
options itself ("A: …", "(b) …") has the label dropped where it names its own
option. Without `recommended`, as in runs asked before the field existed, the
recommended option is the one the recommendation starts by naming, with a label
or in the option's own words, followed by punctuation: "Approve as proposed: it is
…" names that option, and "The first option" names none. In five runs on
2026-12-07 and 08, three of six recommendations started with a label, one with an
option's own words, and two named no option: "The first option", and a paraphrase
of an option's first words. Leads labeled the options of three of the six
questions.

Among the view's events, at the console and in `kingpin watch`, a set is laid out
the same way: each question's number and text, a paragraph to a line; each option
on a line of its own, under its letter; the recommendation, by the option's letter
and the lead's reasons; and what a wrong guess would cost to undo. A blank line
comes between two questions, and a reader wraps each line under its own indent:

```
1. Which store should the cache use?
   A. postgres
   B. sqlite
   Recommended: B — it is there and needs no server
   A wrong guess is cheap to undo: a rewrite.
```

Before, a question's options were one line, joined by ` | `, and the view's detail
read the set as Markdown, which joins the lines of a list item into one paragraph:
the question, its options, the recommendation and the cost ran together as one
block of text.

The questions refer to the reply that asked them: in five recorded runs, the text
before the status ran from 12 to 35 lines, and options said "the stopgap described
above". The lead's prompt asks it to give the context there and keep each question
to the decision itself. So the console and `kingpin watch` show that reply first, each line behind
a bar (`│`), and then the questions. `kingpin status` shows the open questions
after its columns, without the reply, and its `last` row gives a question set's
event as one line. Each of them wraps a line under its own indent, its number or
letter, and a quote's bar, to the terminal's width but at most 100 columns
(`console.Measure`): an option of three hundred characters on one line of a wide
terminal is hard to read.

While the run waits, no worker runs: the
lead's turn has ended, and kingpin resumes its session by ID once the answers
arrive. `kingpin status` and `kingpin watch` show the run as waiting. A person
answers in one of three ways:

- in the foreground, where the view or the console shows the questions and reads
  the answers one at a time; a letter picks that option, and an empty answer takes
  the lead's recommendation. A letter that names none of the options is refused,
  as a slip rather than an answer. The view does it on its question page, where ↑
  and ↓ choose the option an empty answer takes, Shift-Tab goes back a question,
  and Enter sends the answers after they are shown together (see
  [The full-screen view](#the-full-screen-view));
- with `kingpin answer`, from any terminal, which opens the questions in `$EDITOR`
  the way `git commit` opens a message: the lead's reply that asked them first,
  each line quoted with `>` so that none reads as a question's heading, then each
  open question under a `## n.` heading, laid out as everywhere else. A letter
  picks that option, an answer left blank takes the lead's recommendation, and a
  letter that names none of the options is refused, and the file kept as a draft.
  The line each answer goes under is unchanged, because `--file` reads the same
  format. The answers go to the run directory, so this works when no loop is
  running too: the next loop delivers them;
- by taking over: `:takeover lead` in the view, or `/takeover lead` at the
  console, opens the lead's session in its own harness, to
  talk it through (see [Watching and steering a run](#watching-and-steering-a-run)).
  kingpin then asks the lead, in its status, for the decisions that conversation
  reached.

An answer that is only an option's letter (`b`, `B.`, `(b)`) or its whole text
picks that option, and an empty answer takes the option the lead recommends. The
lead's next turn and the decisions record the option's letter and its text, `B:
Ship the typing behind a setting`, never the bare letter, so that a reader who
never saw the options knows what was decided. A recommendation taken by default
keeps the lead's reasons as the decision's why. Any other answer is recorded in the
person's own words.

kingpin writes each decision into the PR body under `## Decisions`, marked as a
person's answer or the lead's own choice. A person's request after a ready verdict
is recorded there too, as a person's decision. The reviewer's intent pass reads the
PR body, so it judges the work against those decisions, and a decision a person
made does not look like a departure from the issue.

`--unattended` is for runs that nobody is watching. The lead then keeps
ship_issue.py's rule: take the cautious option and keep going, and stop only when
every way forward is a guess that would be expensive to undo. It decides every
question it marks cheap to undo itself, and those decisions go under `## Decisions`
for a person to veto in review. Only the expensive questions make the run wait.
ship_issue.py ends the run at that point; kingpin keeps it, so the answer resumes
the work.

Claude Code has its own question tool, AskUserQuestion. A `claude -p` session does
not have it: ship_issue.py's docstring records claude 2.1.301 answering a call with
"AskUserQuestion is disabled for this session", and it is not among the 27 tools
that a `-p` session of 2.1.337 lists (measured). So the claude adapter needs no
flag for it. maki leaves its own `question` tool out of a `-p` session (measured: no
session's `init` record lists it). Whether pi or hax has such a tool is unchecked.
Every lead's prompt tells it to ask through its status.

A command that asks from inside a turn would also work in every harness. It is not
used, for the reason that a delegation is not a command: a person answers in minutes
or hours, and the shell tool's timeout would make the model poll (see
[Why a hand-off is a turn boundary](#why-a-hand-off-is-a-turn-boundary)).

### Permissions

A headless worker must never wait on a permission prompt:

- **claude:** `--permission-mode auto --permission-prompts none`. With `none`,
  Claude Code 2.1.337 denies anything that would prompt instead of waiting (its
  help). Measured: a turn wrote a file and ran a shell command under these flags
  with no prompt. The adapter logs each denial as an event, with its reason and the
  refused call, so a person sees what a turn was refused and why, with the tool
  calls hidden too. It reads them from two places:
  - A `permission_denied` system record, which the stream carries as the denial
    happens, with a `decision_reason`.
  - The `result` record's `permission_denials`, which lists every denial of the turn,
    with no reasons. A call refused by a PreToolUse hook is only there (measured,
    2.1.347), so it is logged at the turn's end, with what its tool result said as
    the reason.

  A denial is an error, except one: the code `auto_mode_reissue_asked` means that
  auto mode gave no verdict, because a hook changed the call or claude put back a
  `cd` after the review, and claude told the model to issue the call again. That is
  no judgment on the call, so it is a notice, "asked to resend". In kingpin's runs up
  to 2026-12-15, 5 calls were denied: 3 were asked for again, 1 was stopped by a
  safety check (an `rm` on a path that starts with a variable) and 1 by a hook. What
  auto mode denies over many more runs is [open decision 5](#open-decisions).
  ship_issue.py runs claude with `--permission-mode bypassPermissions`.
- **pi:** it "does not ask for approval before every tool call" (pi 1.8.0's
  `docs/security.md`). Its project-trust question is answered with `--approve`, as
  ship_issue.py does.
- **hax:** "hax has no per-command approval prompts and is not a security boundary"
  (hax(1)).
- **maki:** `--yolo`. Without it, `maki -p` denies every call that no allow rule
  covers, since nobody can answer, and that is every shell command (measured). With
  it, only a deny rule refuses a call, one in `~/.config/maki/permissions.toml` or in
  the project's `.maki/permissions.toml` (measured for the first, and its docs say
  the same of both). The adapter logs each refusal as an error, with the rule and the
  call, as claude's does.

So a pi, hax or maki worker runs whatever its model asks for, as the user, but for
what a person's maki deny rules refuse, and no Claude Code hook guards it (see
[What does reach a worker](#what-does-reach-a-worker)).

## Configuration

`~/.config/kingpin/config.yaml`, with flags that override it per run:

```yaml
profiles:
  opus: {harness: claude, model: opus, effort: high}
  fable: {harness: claude, model: fable}
  deepseek: {harness: pi, model: opencode/deepseek-v4-pro}
  sol: {harness: pi, model: opencode/gpt-6.2-sol}
roles:
  lead: deepseek
  sidekick: opus  # optional: with none, the lead does all the work
  reviewer: sol   # a fresh session every round
prompts: default  # a built-in set, a set in ~/.config/kingpin/prompts/, or a directory
limits:
  max_rounds: 3
  block_on: med
  full_reviews: 2
  max_check_fixes: 2
  max_tasks: 20
  checks_settle: 60s
  checks_wait: 30m
notify: ["/home/you/.tmux/plugins/pigeon/bin/pigeon", "hook", "kingpin"]  # optional
```

```sh
kingpin ship 123 --lead opus --sidekick deepseek --reviewer fable --prompts strong-lead
```

## Why Go

- One static binary that can be copied anywhere, like ship_issue.py's single
  stdlib-only file, but without needing Python on the host.
- `os/exec` and context cancellation: cancelling a turn's context runs the stop
  procedure, so a stopped or cancelled run leaves no harness process behind.
- Goroutines for reading a worker's stream, the person's terminal and the inbox at
  once.
- `testing/synctest` for deterministic tests of the loop (see [Testing](#testing)).

## Testing

- **One conformance suite for every adapter**, run against the real harness with a
  cheap model, behind a build tag so it stays out of the default `go test`. It
  checks that a session can be created; that it resumes with its context intact;
  that a resume with an unknown session ID fails instead of starting an empty
  session; that a reply's status validates, or is corrected once; that usage events
  arrive, and a resumed turn's cost is the turn's own; that a failed model call is
  reported as a failure, whatever the exit
  status; that a turn stopped while a shell command runs leaves no process behind
  and a session that resumes; and that the session's shell and hooks see
  `$KINGPIN_RUN` and `$KINGPIN_ROLE`. "Any model in any role" holds only while every
  adapter passes it.
- **Recorded streams** from each harness version, replayed through the parser. A
  fixture is named after its harness version, and an adapter warns when it runs a
  harness version that has no fixture.
- **The loop, with fake in-process sessions**, under `testing/synctest`, so the
  waits for checks and the stop's grace period run on virtual time. Pipe I/O to a
  subprocess does not block durably, so the adapters stay outside the bubble. The
  same tests kill the loop at every step, and before and after every push and
  comment, then check that `kingpin resume` finishes the run with nothing done twice.
- **The full-screen view** is tested in two ways. Most tests drive its model
  directly, through `Update` and `View`, on a run directory that a fixture writes
  as the loop does. Every screen the view can open is checked at nine terminal
  sizes, for its exact height and the width of every row. A few tests run the
  view as a Bubble Tea program on pipes, for what crosses goroutines: the loop's
  events, a takeover, a Ctrl-C during one, and the view's end after the loop's.
- **The notify command** is tested at three levels. The loop's tests record the
  notices a run sends, in order, through questions, a pause, a takeover, a stop
  and a resume. The package's tests run a real script, for its arguments and
  variables, its own process group, no terminal, and the kill at the limit. The
  end-to-end tests run the CLI with a fake command, for `ship` and for `resume`'s
  reading of the config.
- Every concurrency test must fail every time against the unfixed code.

## Evaluating a pairing

Replay closed issues: check out the base of an already-merged PR, run `kingpin ship`
on its issue with a given pairing, and compare the rounds to a ready verdict, the
check fixes and blocking findings per round, the number of delegations, a person's
judgment of the result, and the cost per task from `events.jsonl`. Cognition's rule
applies: judge a model, or a model and harness together, on price per task, not
price per token. Run each pairing in both directions on the same issues, and each
lead once with no sidekick, which shows what delegating bought. The same runs set
how strictly each pairing's lead applies the review contract (see
[What done means](#what-done-means)), and `--max-tasks`.

A cost in the events is what the harness reports for the turn, and claude's running
total for the session is turned into the turn's (see [Core types](#core-types)).
Runs recorded before that was fixed, on 2026-12-08, count every earlier turn of a
claude session again in each later one, in their events and in `run.json`. On a
plan sign-in a cost is not
money spent: claude reported a `total_cost_usd` while signed in with a plan
(measured), and hax-providers(7) calls its figure for a ChatGPT sign-in an
"API-equivalent estimate". That serves to compare pairings. Token counts are in the
events too.

## Build order

1. The claude and pi adapters, the conformance suite and the recorded streams; then
   the hax adapter.
2. `kingpin ship` with role bindings and the review contract, with no sidekick
   bound: the lead does all the work itself. That is ship_issue.py with any profile
   in any role, plus the bar under [What done means](#what-done-means),
   [questions for a person](#questions-for-a-person), the wait for checks, and a
   run that stops and resumes. It starts from a GitHub issue or a local one, and
   `kingpin review` starts from an existing PR. The console, `watch`, `status`,
   `steer`, `answer`, `cancel` and `resume` ship with it, since a headless run is
   otherwise invisible and cannot be steered.
3. The `delegate` status and the sidekick's turns, the per-pairing prompt sets, and
   the first evaluation runs.
4. Later, if wanted: what [Deferred](#deferred) lists.

v1 (2026-12-04) is the code of steps 1 to 3. The evaluation runs of step 3 have not
been done: they replay merged issues with real models, so a person picks the issues
and the pairings.

## Deferred

Each of these was in an earlier draft or was considered. None is needed for any
model in any role, and nothing that v1 builds rules one out.

- **A message that does not stop the turn.** Each harness of v1 has a way: claude takes
  messages on `--input-format stream-json`, and one sent during tool calls arrives
  when they finish
  ([Agent SDK](https://code.claude.com/docs/en/agent-sdk/streaming-vs-single-mode));
  pi's `--mode rpc` has `steer`, "delivered after the current assistant turn
  finishes executing its tool calls", and `abort` (pi 1.8.0's
  `docs/rpc-commands.md`); hax pauses after its current step on `SIGUSR1`, and
  resuming it with a prompt steers it (hax(1)). maki has none that was found: with
  `--input-format stream-json`, it kept a message sent during a tool call until the turn
  had ended, and then answered it in a new turn (measured). claude and pi would run one
  process per session instead of one per turn, each with its own control protocol,
  and the wire format of claude's `interrupt` would have to come from the Agent
  SDK's source. A message that arrives as a claude turn ends starts a new turn (the
  same page), which the loop would have to tell apart from the turn it asked for.
  v1's stop-and-continue costs only the tool call in flight.
- **Commands from a lead's own shell**, such as a `kingpin delegate` that reads a
  brief and prints the report, for a lead that a person runs in a harness's own
  interface. A shell tool bounds how long such a command can run: claude's Bash
  tool defaults to 2 minutes and allows 10 (its tool definition in 2.1.337), pi's
  has "no default timeout" (pi 1.8.0's bash tool definition), and hax's detaches a
  command after `bash.timeout`, 2 minutes by default, with 30 the most a model can
  ask for (hax-config(5)). So a task needs a `delegate` and `await` pair, or the
  harness's own support for background commands. It also needs a check that only a
  lead runs these commands, and on claude a rule that lets the lead run `kingpin`
  without a prompt (`--allowedTools 'Bash(kingpin *)'`, untried).
- **A lead that starts from an existing chat**, such as
  `kingpin ship --lead-session <id>`, for a person who has talked a change through
  in a harness's own interface and wants that conversation to lead the run. kingpin
  would fork the chat, not take it over, so the chat stays usable. Measured: a chat
  held in claude's interactive interface was forked headless, from another
  directory, with `claude -p --resume <id> --fork-session --session-id <new>`. The
  fork had the conversation and the chosen ID, and the original transcript was
  byte for byte the same afterwards. pi's `--fork <id>` did the same for a session
  made headless (measured). hax(1) documents `/fork` only as a command in its
  interactive interface. The run still needs an issue, because the sidekick and
  the reviewer never see the chat: the forked lead's first turn would write one
  from the conversation, and a person would confirm it in `$EDITOR`, as for a
  local issue. Not measured: what a long chat costs when every lead turn reads it
  again, and whether a lead whose chat names files in another checkout keeps its
  edits in the worktree. Untried: forking a chat that is still open. Until this
  exists, a person asks the chat to write the issue to a file and runs
  `kingpin ship --file <path>`.
- **`kingpin mcp`**, the same operations as typed tools. A long task meets the same
  bound there. Registration is per harness and none of it is per run: pi reads
  `mcp.json` from its own directory for every project and `.pi/mcp.json` for one
  project (pi 1.8.0's `docs/configuration.md`), and hax needs
  [hax-mcp](https://github.com/OleksandrChekhovskyi/hax-mcp), a separate CLI that
  the model calls from its shell and that keeps a server running until it is
  stopped.
- **The lead's own session as the reviewer**, as in Fusion: cheaper, but the
  session that rejected a finding would be the one that re-checks it. In v1 the
  lead already applies the reviewer's passes before `done`, and binding the
  reviewer to the lead's profile gives the same model a fresh context.
- **Usage during a turn.** The view's usage changes when a turn ends, and a turn can
  run for an hour: in one run on 2026-12-09, a lead turn ran 60 minutes and
  cost $25.91 of the run's $65.61. pi and hax report each model call's tokens and
  cost as the call ends (pi's `message_end`, hax's `turn_usage`). maki's `assistant`
  records carry each message's tokens, and no cost. claude reports no cost before its
  result. Its `assistant` records carry each message's usage,
  repeated in a record per content block: counted once per message ID, the input,
  cache-read and cache-write tokens of a 142-message turn matched its result
  exactly, but each message's `output_tokens` is its count when the message began
  (1,415 over the turn, against the result's 119,033; measured 2026-12-11). So a
  claude row could grow only its tokens read during a turn. No flat rate turns them
  into a cost: on runs from 2026-12-09 on, a claude turn's cost per million tokens
  read ran from $0.27 to $2.84 over 75 lead turns and from $0.47 to $3.41 over 19
  reviewer turns, following the share of cache writes.
- **An opencode adapter** (see [Harnesses in v1](#harnesses-in-v1)).
- **`--file-issue`**, to file a local issue after Clarify.
- **More than one sidekick, or workers in parallel.** One writer in one worktree is
  what keeps v1 simple; a second writer needs a worktree of its own and a way to
  bring the work together.
- **More per-repo configuration.** `.kingpin.yaml` has only `checks`; checks in
  parallel, and a person running a failed check again on the same commit, are not
  built.

## Prior art

- **ship_issue.py** (the prior Python driver): the loop,
  the review contract, the stop conditions, one harness process per turn, and
  adapters for claude, opencode and pi, with a harness and model chosen per role.
- **Cognition's Fusion:** the lead and sidekick roles; briefs, results and feedback
  instead of transcripts; a context kept per agent, which preserves prompt caching;
  price per task. The post does not say how a hand-off is carried.
- **hax presets:** a provider, model and effort selection that has a description is
  offered to the model as a named role, and hax runs delegated work as `hax -p`
  background tasks. kingpin's profiles carry the same idea across harnesses.
- **Pigeon:** a tmux plugin that shows the state of Claude Code, pi, opencode and
  hax agents running in tmux windows. It cannot see kingpin's headless workers, so
  kingpin reports its run to it (see
  [Telling a terminal what a run is doing](#telling-a-terminal-what-a-run-is-doing)).
- **hangman's `notify`:** a command, as an argv, that its client runs when a request
  starts and stops waiting on the operator. kingpin's `notify` has the same shape.

## Open decisions

1. Where kingpin lives. It is a local git repository with no remote yet, and the
   workspace meta-repo ignores it (`/*` in its `.gitignore`).
2. Worktree lifetime: kept until the run ends, as above, or removed when the PR
   opens and re-created for each later step. Re-creating it
   works only at the same path, because pi and hax keep a session with its
   directory.
3. Whether kingpin sets PR metadata itself (labels, assignee,
   project status) or leaves them to a person.
4. How Pigeon shows headless sessions, including a run that is waiting for answers.
   **Decided 2026-12-08:** kingpin reports the run, not its workers, through a
   `notify` command in its config, and Pigeon maps the run's events with
   `pigeon hook kingpin`. Questions and a stopped turn are needs-input, a stop or
   an end is done. See
   [Telling a terminal what a run is doing](#telling-a-terminal-what-a-run-is-doing).
5. Headless permissions. On claude: what auto mode denies over a whole run, which
   the logged denials will show. On pi, hax and maki: whether a worker that nothing
   guards is acceptable, or needs a guard of kingpin's own or a sandbox.
6. A native agent loop: only if a harness blocks a role. None does today.
7. Whether the lead's `done` status should carry the counts the reviewer reports
   (`claims checked`, `code paths`), so that kingpin can check that the lead applied
   the review contract's passes, as it checks the reviewer's coverage table. A
   count shows that a pass ran, not how well. **Decided 2026-12-10, for the Paths
   pass:** `done` carries the number of code paths and a list of the untested
   ones, each with the lead's reason, and kingpin shows the person what the pass
   found. The Claims pass stays unreported: in the 12 runs behind this decision,
   none of the 12 blocking findings was a wrong claim. 11 were untested paths, and
   one was a bug on an edge path. See [What done means](#what-done-means).
8. A full-screen TUI in place of the foreground console. **Decided 2026-12-07:** a
   view built on tuikit opens on a terminal, and `--plain` keeps the console. It
   has one pane of events and a timeline that chooses what the pane shows, rather
   than a pane per role, since one role runs at a time, and it takes answers in
   its input line rather than in a dialog. See
   [The full-screen view](#the-full-screen-view).
9. A live view in a harness's own interface, for the harnesses that might allow one.
   Claude Code 2.1.337 can start a background session (`--bg`) that `claude attach`
   shows. Whether kingpin can drive it and still read its event stream is unchecked,
   and it would cover only claude.

## Risks

- **Pairings are untuned.** Cognition calls the delegation boundary an active area
  of research even for pairs where the stronger model leads; pairs where the weaker
  model leads are untested here. How much a lead delegates is prompt text, and no
  pairing has run on a real issue yet.
- **A stop is abrupt.** It kills the command in flight, which can leave a commit or
  a rebase half done. The next prompt tells the agent to check, and nothing else
  does.
- **pi, hax and maki workers are unguarded**, and the Claude Code hooks that do guard
  a claude worker can also misdirect it (see
  [What does reach a worker](#what-does-reach-a-worker)).
- **Harness formats change.** Four JSON stream formats are versioned independently.
  The recorded-stream fixtures and the version warning catch a change, and the
  adapter is the only code to fix.
- **Terms change.** If Anthropic's terms move, the claude adapter is the one place
  affected.
- **Plan limits.** Several runs with `claude` workers at once stretch "ordinary,
  individual usage".

## References

- Cognition, Fusion: https://cognition.com/blog/local-fusion
- Claude Code, legal and compliance:
  https://code.claude.com/docs/en/legal-and-compliance
- Use the Claude Agent SDK with your Claude plan:
  https://support.claude.com/en/articles/15036540-use-the-claude-agent-sdk-with-your-claude-plan
- Claude Agent SDK, sending messages to a running agent:
  https://code.claude.com/docs/en/agent-sdk/streaming-vs-single-mode
- OpenAI, Sign in with ChatGPT for open-source apps:
  https://developers.openai.com/siwc/token-sharing-open-source
- hax-mcp: https://github.com/OleksandrChekhovskyi/hax-mcp
- maki, headless mode: https://maki.sh/docs/headless/
- maki, folder trust: https://maki.sh/docs/folder-trust/
