---
description: Run the pre-PR gate (build, vet, lint, race tests) and report failures concisely.
allowed-tools: Bash(make:*), Bash(go build:*), Bash(go test:*), Bash(go vet:*), Bash(golangci-lint:*)
---

Run kingpin's pre-PR gate and report the outcome.

Run `make check`: `build`, `vet` (on the conformance suite too, which is
behind a build tag), `lint` (golangci-lint, which also reports unformatted
files), and `test` with the race detector, each test 3 times. It stops at the
first target that fails, and it changes no source file.

If `$ARGUMENTS` is not empty, run `make $ARGUMENTS` instead: for example `lint`,
`test`, or `test COUNT=10`.

Then:
- If everything passes, say so in one line.
- If a target failed, report each failing check or test by name with its
  `file:line`, and the smallest fix. Do not fix it yourself unless asked.

The gate does not run the conformance suite, which spends model calls on the
real harnesses. When the change touches `internal/harness/`, say so, and give
the command: `make conformance`.

Do not commit, push, or open a PR.
