# kingpin docs

Documentation for kingpin, which runs a coding workflow in which any model can
fill any role: a lead, an optional sidekick and a reviewer, each a profile in
claude, pi or hax.

## How the docs are organized

| Folder | Purpose | When to read |
|---|---|---|
| [`design/`](design/) | Living design docs. Each has a `Status:` and a `Code:` line that point at the implementation. | Before changing what a doc covers |

Other folders, such as `runbooks/`, follow the org-wide standard and are added
here when they are needed. Today the repo carries only `design/`.

## Design docs

| Doc | Covers | Status |
|---|---|---|
| [`design/architecture.md`](design/architecture.md) | All of kingpin: roles and profiles, the harnesses, delegation, the loop, questions, the console, and what is deferred | v1 implemented |

## Conventions

- Every design doc opens with `# Design: <Title>`, then a `**Status:**` and a
  `**Code:**` line.
- **Update the doc in the same commit as the code that makes it stale.**
