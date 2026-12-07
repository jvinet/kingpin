# CLAUDE.md

@AGENTS.md

<!--
AGENTS.md (imported above) is the cross-tool single source of truth for working
in this repo. Keep shared guidance there so Cursor, Copilot, Codex, OpenCode,
and others see it too. This file holds only Claude Code-specific extras.
-->

## Claude Code-specific notes

- **Subagents** (`.claude/agents/`):
  - `adapter-author`: change or add a harness adapter, or bring kingpin up to a new harness version (recorded streams, `RecordedVersions`, the conformance suite).
- **Slash commands** (`.claude/commands/`):
  - `/check`: runs `make check` (build, vet with the conformance tag too, golangci-lint, and the race tests 3 times) and reports failures concisely.
- **A kingpin worker is a Claude Code session too.** When a role is bound to a claude profile, its worker is `claude -p … --permission-mode auto --permission-prompts none` in the run's worktree of the target repo. It loads that repo's `CLAUDE.md`, and your user-level settings, hooks and skills, like any session. kingpin refuses to run inside a worker (`$KINGPIN_ROLE` is set there), so a session that is a worker cannot start a nested run.
- **The conformance suite spends model calls.** `/check` does not run it. Run it with `make conformance` when an adapter or a harness version changes, with the cheapest model that follows the prompts (`claude:haiku` for claude).
