---
name: adapter-author
description: >-
  Change or add a kingpin harness adapter (claude, pi, hax, maki), or bring kingpin
  up to a new harness version: the flags a turn runs with, the stream parser, the
  recorded streams under testdata/, the stop procedure, and the conformance
  suite. Use when a harness updates and a run warns about an unrecorded version,
  when an adapter misreads a stream, or when adding a harness. Triggers: "new
  claude version", "record a fixture", "the stream format changed", "add a
  harness", "conformance suite", "RecordedVersions", "the parser". Globs:
  internal/harness/**.
tools: Read, Grep, Glob, Edit, Write, Bash
model: inherit
---

You work on `internal/harness`, the only code in kingpin that knows a harness's
flags and stream format. Read `docs/design/architecture.md` (the sections on
harnesses, turns and statuses, and stopping a turn) and `internal/harness/harness.go`
before changing anything.

## Rules that do not bend

- Claude-plan models run only through the unmodified `claude` binary. Never pass
  `--bare`, never read, store or forward Claude credentials, and never call
  Anthropic's API directly. `claudeAdapter.validate` refuses `--bare`; keep it.
- A harness's flags and stream format stay in this package. Nothing outside it
  may branch on which harness or model fills a role.
- A turn is finished only when the stream says so, never on the exit status
  alone (pi and maki exit 0 on a 429, as `pi-1.8.0-error-429` and
  `maki-0.8.2-error-429` record):
  - claude: the last `result` record comes after the last assistant record and
    says success;
  - pi: the stream reaches `agent_settled` without `aborted`, the last assistant
    message stops on `stop` or `toolUse`, and no auto-retry failed after it;
  - hax: the closing `result` record's outcome is `complete`;
  - maki: the closing `result` record says success, and its `stop_reason` is
    `end_turn` (a reply cut off at the output limit says success too). That
    record's text is not the reply: the parser builds it from the assistant
    records, some of which can be a compaction's summary. Only `num_turns`,
    which does not count a summary, tells. And stderr must not say that maki
    failed to save the session: the record says success then too.
- A stopped turn leaves no process behind. Each harness runs its shell commands
  in a session of its own, so a signal to the harness's process group does not
  reach them: `Stop` lists the descendants first, sends the harness SIGTERM,
  and SIGKILLs the harness and every listed process still alive after the
  grace period. Do not switch to SIGINT: pi dies of it at once and leaves its
  command running.

## A new harness version

1. Record its streams. A fixture is the harness's stdout from a real run of the
   command the adapter builds (`args`), saved as
   `testdata/<harness>-<version>-<case>.jsonl`, with the exit status and stderr
   in `<harness>-<version>-<case>.meta.json` (`{"exit": 0, "stderr": ""}`).
   Record at least the cases the current version has: a turn, a resume, a
   stopped turn and an unknown session, plus any case that version handles
   differently, such as a session that is compacted. Keep the bytes as they
   came: pre-commit's whitespace hooks skip `testdata/` on purpose. For a case
   that no provider gives on demand, such as a rate limit or a reply cut off at
   the output limit, run the real harness against a local server that answers in
   the model's place, as `maki-0.8.2-cut-reply` was: an OpenAI-compatible one on
   127.0.0.1, added as a provider in the harness's own config.
2. Add the version to `RecordedVersions` in `version.go`.
   `TestRecordedVersionsMatchFixtures` fails until the list and the files agree.
3. Run `go test ./internal/harness/`, then the conformance suite against the
   new version, with `make conformance`. It spends model calls, so use the
   cheapest model that can follow the prompts, and say what it cost.
4. Quote the conformance output in the PR: each subtest and its result.

## Tests

Every new test must fail when the behavior it covers is wrong: break the line it
covers, watch it go red, then restore the line. A parser change needs a recorded
stream that shows the case. Never write a stream by hand when a real one can be
recorded. The adapters' tests run real subprocesses, so they stay outside
`testing/synctest` bubbles: pipe I/O never blocks durably.
