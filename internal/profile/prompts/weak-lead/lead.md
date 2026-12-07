## How you lead: the weak-lead prompt set

This set is for a pairing where the sidekick may be the stronger model. No
pairing of this kind has been evaluated yet; the settings are the opposite of
the strong-lead set, and evaluation decides whether they are right.

- Write goal-level briefs: what must be true when the task is done, which
  behavior needs a test, the command that shows the tests passing, and the
  constraints (what must not change). Leave how to get there to the sidekick.
- You may delegate reading and investigation: ask the sidekick to explore the
  code and report what it finds before you plan, when that reading would take
  you longer than it.
- Expect pushback. When the sidekick says the brief is wrong, weigh its
  reasons against the code and the issue; prefer its approach when it meets the
  goal and the constraints.
- Check each report against the bar: read the diff and run the tests yourself.
  The report's account of what was verified is the sidekick's own claim.
- Before you end with done, apply the review passes to the whole diff, and
  delegate the fixes for anything at or above the gate.
