package flow

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jvinet/kingpin/internal/checkrun"
	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/printable"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// The fixed part of every prompt: what no prompt set changes. It says what
// kingpin does itself, and that this replaces any repository or user
// instruction to do it: a repository's AGENTS.md may tell an agent to create a
// worktree, open the PR and remove the worktree, and ~/.claude/CLAUDE.md
// may tell claude to comment on the PR after every round.

const kingpinDoes = `## What kingpin does, and you do not

kingpin created this worktree and its branch. kingpin pushes, opens the pull
request, waits for its checks, runs a failed check again when you reject its
failure, runs the review and posts every comment on the pull request. That
replaces any instruction, in the repository's AGENTS.md or CLAUDE.md or in your
own configuration, to create a worktree or a branch, to push, to open, edit or
comment on a pull request, to run a check again, to remove the worktree, to
merge, or to run a skill or command that does any of these. Do none of them,
even when a hook or an instruction says you must.

Do commit your work on this branch, as logical commits whose messages follow
the repository's conventions. Let its pre-commit hooks run and fix what they
reject; never bypass them.

Stop what you start: a server, a database or a background job you start must
be stopped before your turn ends. Your scratch files may not last from one turn
to the next: put what a later turn needs in your reply or in the worktree.

` + review.AngleBrackets

const kingpinDoesNoPR = `## What kingpin does, and you do not

kingpin created this worktree and its branch. kingpin pushes the branch to
origin, runs the review and records every comment. This run has no pull
request, and you must not open one. That replaces any instruction, in the
repository's AGENTS.md or CLAUDE.md or in your own configuration, to create a
worktree or a branch, to push, to open, edit or comment on a pull request, to
remove the worktree, to merge, or to run a skill or command that does any of
these. Do none of them, even when a hook or an instruction says you must.

Do commit your work on this branch, as logical commits whose messages follow
the repository's conventions. Let its pre-commit hooks run and fix what they
reject; never bypass them.

Stop what you start: a server, a database or a background job you start must
be stopped before your turn ends. Your scratch files may not last from one turn
to the next: put what a later turn needs in your reply or in the worktree.

` + review.AngleBrackets

// kingpinDoesLocal is the fixed part of every worker prompt in a local run:
// the run has no remote, and the worktree shares the repository's branches
// with the person's own checkout.
func kingpinDoesLocal(base string) string {
	return fmt.Sprintf(`## What kingpin does, and you do not

kingpin created this worktree and its branch. This run has no remote: kingpin
pushes nothing, and runs the review and records every comment itself. There
is no PR, and you must not open one, push, or add a remote. That
replaces any instruction, in the repository's AGENTS.md or CLAUDE.md or in
your own configuration, to create a worktree or a branch, to push, to open,
edit or comment on a PR, to remove the worktree, to merge, or to
run a skill or command that does any of these. Do none of them, even when a
hook or an instruction says you must.

This worktree shares the repository's branches with the person's own
checkout. Do not commit to, reset, merge into or move any branch but this
run's own, the base branch, %s, included: it is the person's work. Merging
the base branch into this run's branch, when kingpin asks, is allowed.

Do commit your work on this branch, as logical commits whose messages follow
the repository's conventions. Let its pre-commit hooks run and fix what they
reject; never bypass them.

Stop what you start: a server, a database or a background job you start must
be stopped before your turn ends. Your scratch files may not last from one turn
to the next: put what a later turn needs in your reply or in the worktree.

`+review.AngleBrackets, base)
}

const questionsFormat = "- `questions`: you need a person's decision before you can go on. Each\n" +
	"  question gives the options, your recommendation, and what a wrong guess would\n" +
	"  cost to undo: `cheap` or `expensive`. kingpin shows the options under the\n" +
	"  letters A, B, C, … in their order, so do not label them yourself. When you\n" +
	"  recommend one of them, give its letter in `recommended` and say why in\n" +
	"  `recommendation`; for a question with no options, `recommendation` is the\n" +
	"  answer you recommend. A person reads your reply's text just before the\n" +
	"  questions, so give the context there, and keep each question to the decision\n" +
	"  itself. The answers are your next turn, and an option a person picks comes\n" +
	"  back as its letter and its text. There is no other way to reach a person:\n" +
	"  ask only through this status.\n\n" +
	"  ```json\n" +
	"  {\"status\": \"questions\", \"questions\": [\n" +
	"    {\"question\": \"...\", \"options\": [\"...\", \"...\"], \"recommended\": \"A\",\n" +
	"     \"recommendation\": \"why A\", \"cost\": \"cheap\", \"why\": \"what a wrong guess would cost\"}]}\n" +
	"  ```"

const delegateFormat = "- `delegate`: the reply's text is a brief for your sidekick, and the status\n" +
	"  block is `{\"status\": \"delegate\"}`: kingpin sends the sidekick the text, and\n" +
	"  nothing in the block. The sidekick works on it in this worktree while you\n" +
	"  wait; its report is your next turn. You never see its transcript; kingpin\n" +
	"  adds to the report the commits made since the brief and whether the\n" +
	"  worktree is clean."

// briefRule and delegateBlock say where a brief goes, in every request for
// one (pieceAsk), as the fixed part's delegateFormat does: a session that
// compacts its history can lose the fixed part. On 2026-12-09 a run's lead,
// whose session had compacted, gave three briefs of 11 to 15 KB in
// a "brief" field of the block, and the sidekick got only the line or two of
// text before each block. The summary of its history read: "The delegate
// format I used: {"status": "delegate", "pieces": [n], "brief": "..."}".
const (
	briefRule = "Put the whole brief in your reply's text, before the status block: kingpin\n" +
		"sends the sidekick that text, and nothing in the block."
	delegateBlock = "```json\n{\"status\": \"delegate\"}\n```"
)

// The status blocks that end each step, and a sidekick's report. A step's
// first prompt shows its block, and every later prompt in the step and every
// correction shows it again (endsStep), as a brief after the sidekick's first
// shows its block (reportShape): a session that compacts its history can lose
// the first prompt. On 2026-12-09 a lead's session compacted twice in Clarify's
// first turn, and its summary kept "owner" for "by", and "decisions" with no
// shape. The lead's next turn was asked for ready with no block, and wrote its
// status from the summary.
const (
	readyBlock = "```json\n{\"status\": \"ready\", \"decisions\": [{\"decision\": \"...\", \"why\": \"...\"}]}\n```"

	readyWorkBlock = "```json\n" +
		"{\"status\": \"ready\",\n" +
		" \"work\": [\n" +
		"   {\"piece\": \"...\", \"by\": \"sidekick\"},\n" +
		"   {\"piece\": \"...\", \"by\": \"lead\", \"why\": \"...\"}],\n" +
		" \"decisions\": [{\"decision\": \"...\", \"why\": \"...\"}]}\n" +
		"```"

	doneBlock = "```json\n" +
		"{\"status\": \"done\",\n" +
		" \"title\": \"the pull request's title, in the repository's commit convention\",\n" +
		" \"summary\": \"the pull request's description: what changed, and why\",\n" +
		" \"requirements\": [\n" +
		"   {\"requirement\": \"one requirement of the issue\", \"commits\": [\"<sha>\"], \"test\": \"the test that shows it\"},\n" +
		"   {\"requirement\": \"...\", \"commits\": [\"<sha>\"], \"no_test\": \"why it has no test\"}],\n" +
		" \"code_paths\": 7,\n" +
		" \"untested_paths\": [\n" +
		"   {\"path\": \"dir/file.go\", \"line\": 88, \"what\": \"a code path with no test that fails when it is broken\",\n" +
		"    \"why\": \"why it has none\"}],\n" +
		" \"decisions\": [{\"decision\": \"...\", \"why\": \"...\"}]}\n" +
		"```"

	// doneShape is done's block, with what its report of the Paths pass
	// means: a later prompt in Implement shows the block without the bar
	// that asks for the pass.
	doneShape = doneBlock + "\n\n" +
		"`code_paths` and `untested_paths` report your Paths pass over the whole diff:\n" +
		"the number of new or changed code paths, and each one with no test that fails\n" +
		"when it is broken. Give `[]` when every path has such a test."

	reportBlock = "```json\n" +
		"{\"status\": \"done\", \"commits\": [\"<sha>\"],\n" +
		" \"verified\": [{\"what\": \"...\", \"how\": \"the command you ran, and what it printed\"}]}\n" +
		"```"
)

const (
	doneBlockNoPR = "```json\n" +
		"{\"status\": \"done\",\n" +
		" \"title\": \"the change's title, in the repository's commit convention\",\n" +
		" \"summary\": \"the description: what changed, and why\",\n" +
		" \"requirements\": [\n" +
		"   {\"requirement\": \"one requirement of the issue\", \"commits\": [\"<sha>\"], \"test\": \"the test that shows it\"},\n" +
		"   {\"requirement\": \"...\", \"commits\": [\"<sha>\"], \"no_test\": \"why it has no test\"}],\n" +
		" \"code_paths\": 7,\n" +
		" \"untested_paths\": [\n" +
		"   {\"path\": \"dir/file.go\", \"line\": 88, \"what\": \"a code path with no test that fails when it is broken\",\n" +
		"    \"why\": \"why it has none\"}],\n" +
		" \"decisions\": [{\"decision\": \"...\", \"why\": \"...\"}]}\n" +
		"```"

	doneShapeNoPR = doneBlockNoPR + "\n\n" +
		"`code_paths` and `untested_paths` report your Paths pass over the whole diff:\n" +
		"the number of new or changed code paths, and each one with no test that fails\n" +
		"when it is broken. Give `[]` when every path has such a test."
)

// whatKingpinDoes is the fixed part of every worker prompt: the pr text, the
// branch run's text that says it has no pull request and forbids opening one,
// or the local run's text, with its base branch's name.
func (l *Loop) whatKingpinDoes() string {
	if l.st.Local() {
		return kingpinDoesLocal(l.st.Base)
	}
	if l.st.NoPR() {
		return kingpinDoesNoPR
	}
	return kingpinDoes
}

// doneShape is done's status block for this run.
func (l *Loop) doneShape() string {
	if l.st.NoPR() {
		return doneShapeNoPR
	}
	return doneShape
}

// fixedShape is the status block that ends a fix of the review's findings
// (StepFix) or of failing checks (StepCheckFix). Its items are placeholders,
// not IDs: a later prompt in the step does not list the findings, and an
// example ID could name a finding that does not exist.
//
// In a run whose pull request kingpin opened, and in a run with no pull
// request whose description is description.md, quoted in the prompt, the
// block and the lines under it say how the status corrects the description,
// which the lead cannot edit. Before this a fixed status had no word for it,
// and the description stayed as done wrote it. Of the 53 findings across 12 runs on
// 2026-12-09 and 12-10, 11 were about the description alone: one pull
// request's reviews reported the same wrong sentence in each of three
// rounds, and it merged with it, and four others' descriptions went stale
// after a fix round. Only a finding can be fixed in the description, so a
// check fix is not offered that entry.
func (l *Loop) fixedShape(step string) string {
	item, rejected := "<finding ID>", "why the finding is wrong, with the evidence"
	if step == StepCheckFix {
		item, rejected = "<check name>", "why, with the evidence"
	}
	described := l.st.Done != nil && (l.st.PR != nil || l.st.NoPR())
	var b strings.Builder
	b.WriteString("```json\n{\"status\": \"fixed\", \"fixes\": [\n")
	fmt.Fprintf(&b, "  {\"item\": %q, \"commit\": \"<sha>\", \"note\": \"...\"},\n", item)
	if described && step == StepFix {
		fmt.Fprintf(&b, "  {\"item\": %q, \"description\": true, \"note\": \"...\"},\n", item)
	}
	fmt.Fprintf(&b, "  {\"item\": %q, \"rejected\": %q}]", item, rejected)
	if !described {
		b.WriteString("}\n```")
		return b.String()
	}
	b.WriteString(",\n" +
		" \"summary\": \"the corrected description, when it changes\",\n" +
		" \"requirements\": [{\"requirement\": \"...\", \"commits\": [\"<sha>\"], \"test\": \"...\"}]}\n" +
		"```\n\n")
	what := "the pull request's description"
	if l.st.NoPR() {
		what = "the description"
	}
	fmt.Fprintf(&b, "`summary` and `requirements` correct %s, which\n"+
		"kingpin wrote from your `done` and you cannot edit. Send them only when a\n"+
		"finding is about the description, or when your fix makes a sentence or a row of\n"+
		"it untrue (a count of tests, a name, a commit): `summary` is the whole text\n"+
		"above its Requirements heading, as it now reads, and `requirements` is the\n"+
		"whole map. ", what)
	if l.st.NoPR() {
		b.WriteString("The description as it stands:\n\n")
		text, err := l.Dir.ReadFile(run.DescriptionFile)
		if err != nil {
			b.WriteString("(description.md is missing from the run directory)\n")
		} else {
			b.WriteString(review.Quote(string(text)) + "\n")
		}
	} else {
		fmt.Fprintf(&b, "Read the description as it stands with `gh pr view %d`.", l.st.PR.Number)
	}
	if step == StepFix {
		if l.st.NoPR() {
			b.WriteString("\nA finding\n" +
				"that is fixed there alone has `\"description\": true` in its entry, in place of\n" +
				"a commit.")
		} else {
			b.WriteString(" A finding\n" +
				"that is fixed there alone has `\"description\": true` in its entry, in place of\n" +
				"a commit.")
		}
	}
	return b.String()
}

// reportShape shows the sidekick's status block again.
const reportShape = "End your reply with your report, then its status, `done`, `blocked` or\n" +
	"`failed`, in a block like this one:\n\n" + reportBlock

// readyWithWork is how Clarify ends when a sidekick is bound: the plan says
// who does each piece of it, which kingpin shows the person running the run.
const readyWithWork = "Then end your turn with `ready`: your plan in the reply's text, and in the\n" +
	"status, who does each piece of the plan and any decisions you made:\n\n" +
	readyWorkBlock + "\n\n" +
	"`work` names every piece of the plan in a few words, and who does it: the\n" +
	"`sidekick`, on a brief, or the `lead`, which is you. For each piece you keep,\n" +
	"say why in `why`, in one short sentence. kingpin shows this list to the person\n" +
	"running the run as soon as your turn ends.\n\n" +
	"List the pieces in the order they are to be done. In Implement, kingpin asks\n" +
	"you for the brief of each piece you give the sidekick, in that order, and the\n" +
	"step does not end until each one is briefed, or kept by you with a reason."

const unattendedNote = `## Nobody is watching this run

This run is unattended. Take the cautious option and keep going; ask only when
every way forward is a guess that would be expensive to undo. kingpin takes
your recommendation on every question you mark cheap, and records it under the
pull request's "## Decisions" for a person to veto in review.`

const unattendedNoteNoPR = `## Nobody is watching this run

This run is unattended. Take the cautious option and keep going; ask only when
every way forward is a guess that would be expensive to undo. kingpin takes
your recommendation on every question you mark cheap, and records it under the
description's "## Decisions" for a person to veto in review.`

func (l *Loop) runFacts(role string) string {
	st := l.st
	var b strings.Builder
	switch {
	case st.Local():
		fmt.Fprintf(&b, "- Repository: the checkout %s, with no remote; base branch %s. Name it in full in git commands, as `refs/heads/%s`: a tag with the same name would be read in its place.\n", st.Repo, st.Base, st.Base)
	case st.NoPR():
		fmt.Fprintf(&b, "- Repository: the checkout %s, whose origin is %s; base branch %s.\n", st.Repo, st.Origin, st.Base)
	default:
		fmt.Fprintf(&b, "- Repository: %s; base branch %s.\n", st.Slug, st.Base)
	}
	switch {
	case st.Kind == run.KindReview && st.PR != nil:
		fmt.Fprintf(&b, "- Pull request: %s\n", st.PR.URL)
	case st.Kind == run.KindReview:
		fmt.Fprintf(&b, "- Branch under review: %s, written before this run.\n", st.Branch)
	case st.Issue != nil && st.Issue.Local:
		if st.NoPR() {
			fmt.Fprintf(&b, "- Issue: %q, written for this run and never filed.\n", st.Issue.Title)
		} else {
			fmt.Fprintf(&b, "- Issue: %q, written for this run and never filed on GitHub.\n", st.Issue.Title)
		}
	case st.Issue != nil:
		fmt.Fprintf(&b, "- Issue: %s (%s)\n", st.Issue.URL, st.Issue.Title)
	}
	fmt.Fprintf(&b, "- Your working directory is the run's worktree, %s, on branch %s. Work only there.\n", st.Worktree, st.Branch)
	fmt.Fprintf(&b, "- Lead: %s.", st.Bindings.Lead)
	if st.Bindings.Sidekick != nil {
		fmt.Fprintf(&b, " Sidekick: %s.", st.Bindings.Sidekick)
	} else {
		b.WriteString(" No sidekick: the lead does all the work.")
	}
	fmt.Fprintf(&b, " Reviewer: %s, a fresh session every round.", st.Bindings.Reviewer)
	return b.String()
}

// fixedPart opens the first turn of a lead's or a sidekick's session.
func (l *Loop) fixedPart(role string) string {
	var b strings.Builder
	switch role {
	case profile.Lead:
		b.WriteString("# You are the lead in a kingpin run\n\n" +
			"kingpin is a program that runs a coding workflow with three roles: the lead,\n" +
			"which is you; ")
		if l.st.Bindings.Sidekick != nil {
			b.WriteString("a sidekick, another agent that works on the briefs you write; ")
		}
		reviewed := "the pull request"
		if l.st.NoPR() {
			reviewed = "the change"
		}
		b.WriteString("and a reviewer, which reviews " + reviewed + " in a fresh session every round.\n" +
			"The lead plans, asks a person what it cannot decide, judges the work, and\n" +
			"decides when it is done. A program reads your replies; nobody watches your\n" +
			"turn while it runs.\n\n")
		b.WriteString(l.runFacts(role) + "\n\n")
		if l.st.Kind == run.KindReview {
			if l.st.NoPR() {
				fmt.Fprintf(&b, "You did not write this branch. Before you change anything, read what it is\n"+
					"for, below, and its whole diff (`git diff %s...HEAD`).\n\n%s\n\n", l.baseRef(), l.branchPurpose())
			} else {
				fmt.Fprintf(&b, "You did not write this pull request. Before you change anything, read its\n"+
					"description (`gh pr view %d`) and its whole diff (`git diff %s...HEAD`).\n\n", l.st.PR.Number, l.baseRef())
			}
		}
		b.WriteString(l.whatKingpinDoes() + "\n\n")
		b.WriteString("## How every turn ends\n\n" +
			"End every reply with a status: one fenced JSON block, the last thing in the\n" +
			"reply. The text before it is for whoever reads the reply next. Each step says\n" +
			"which statuses it takes. Any step also takes:\n\n" + questionsFormat + "\n")
		if l.st.Bindings.Sidekick != nil {
			b.WriteString("\n" + delegateFormat + "\n")
		}
		if l.st.Unattended {
			note := unattendedNote
			if l.st.NoPR() {
				note = unattendedNoteNoPR
			}
			b.WriteString("\n" + note + "\n")
		}
		b.WriteString("\n" + strings.TrimSpace(l.set.Lead))
	case profile.Sidekick:
		b.WriteString("# You are the sidekick in a kingpin run\n\n" +
			"kingpin is a program that runs a coding workflow. Your lead, another agent,\n" +
			"gives you one brief at a time and reads your report when your turn ends. A\n" +
			"program carries the messages between you; nobody watches your turn while it\n" +
			"runs.\n\n")
		b.WriteString(l.runFacts(role) + "\n\n")
		b.WriteString(l.whatKingpinDoes() + "\n\n")
		b.WriteString("## How every turn ends\n\n" +
			"End every reply with your report, then a status: one fenced JSON block, the\n" +
			"last thing in the reply.\n\n" +
			reportBlock + "\n\n" +
			"- `done`: the brief is done. `commits` lists the commits you made.\n" +
			"- `blocked`: you need an answer before you can go on. Put the question in\n" +
			"  `question`; the lead answers it in its next brief.\n" +
			"- `failed`: you could not do it. Say why in `reason`.\n\n")
		b.WriteString(strings.TrimSpace(l.set.Sidekick))
	}
	return b.String()
}

// branchPurpose is what a review run of a branch is for, as the lead's
// first prompt quotes it: the run's title, then description.md, which Setup
// wrote.
func (l *Loop) branchPurpose() string {
	desc := "(no description)"
	text, err := l.Dir.ReadFile(run.DescriptionFile)
	switch {
	case err != nil:
		desc = "(description.md is missing from the run directory)"
	case strings.TrimSpace(string(text)) != "":
		desc = review.Quote(string(text))
	}
	return "Title: " + l.st.Title + "\n\n" + desc
}

// allowed names the statuses a lead's turn may end with in a step. In
// Implement, while kingpin asks for the brief of a piece of the plan, done is
// not one of them.
func (l *Loop) allowed(terminal string) string {
	if terminal == status.Done && l.asking() > 0 {
		return "`delegate`, `keep` or `questions`"
	}
	names := []string{"`" + terminal + "`", "`questions`"}
	if l.st.Bindings.Sidekick != nil {
		names = append(names, "`delegate`")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

func (l *Loop) issueBlock() string {
	b, err := l.Dir.ReadFile("issue.md")
	if err != nil {
		return "(issue.md is missing from the run directory)"
	}
	return strings.TrimSpace(string(b))
}

func (l *Loop) clarifyPrompt() string {
	var b strings.Builder
	b.WriteString("## Step: Clarify\n\n" +
		"Read the issue below and the code it concerns. Change nothing in this step:\n" +
		"no edits and no commits.")
	if l.st.Bindings.Sidekick != nil {
		b.WriteString(" You may delegate reading whose answer your plan depends\non.\n\n" + readyWithWork)
	} else {
		b.WriteString("\n\nThen end your turn with `ready`: your plan in the reply's text, and any\n" +
			"decisions you made in the status:\n\n" + readyBlock)
	}
	b.WriteString("\n\nOr end it with `questions`, for decisions you need from a person first.")
	if l.st.Issue != nil && l.st.Issue.Local {
		b.WriteString(" This\nissue was written in a minute for this run: where it leaves a choice open that\n" +
			"would be expensive to get wrong, ask.")
	}
	b.WriteString("\n\n## The issue\n\n" + l.issueBlock())
	return b.String()
}

// implementPrompt is the implement step's prompt. guide reports whether the
// base branch has a review guide.
func (l *Loop) implementPrompt(guide bool) string {
	var b strings.Builder
	n := l.asking()
	b.WriteString("## Step: Implement\n\nImplement your plan.")
	switch {
	case n > 0:
		b.WriteString(" kingpin asks you for the brief of each piece your plan gives\n" +
			"the sidekick, one at a time and in the plan's order; the pieces you keep, you\n" +
			"do yourself. Every brief says what the work must meet: which behavior needs a\n" +
			"test, and the command that shows it passing.")
	case l.st.Bindings.Sidekick != nil:
		b.WriteString(" Do the work yourself, or delegate it a brief at a time.\n" +
			"Every brief says what the work must meet: which behavior needs a test, and the\n" +
			"command that shows it passing.")
	}
	b.WriteString(" Commit as you go.\n\n")
	b.WriteString(review.LeadBar(l.baseRef(), l.st.Limits.BlockOn, guide, l.st.NoPR()))
	if n > 0 {
		b.WriteString("\n\nWhen no piece of your plan waits on a brief, and the work meets the bar, end\nyour turn with `done`:\n\n")
	} else {
		b.WriteString("\n\nThen end your turn with `done`:\n\n")
	}
	putIn := "kingpin puts the summary, the\n" +
		"requirement map and the decisions in the pull request's description, where the\n" +
		"reviewer checks them against the issue and the code."
	if l.st.NoPR() {
		putIn = "kingpin puts the summary, the\n" +
			"requirement map and the decisions in the description, where the reviewer\n" +
			"checks them against the issue and the code."
	}
	b.WriteString(l.doneShape() + "\n\n" +
		"Every commit you name must be on this branch. " + putIn + " It shows the person\n" +
		"running the run what your Paths pass found.")
	if n > 0 {
		b.WriteString("\n\n" + l.pieceAsk(n, true, nil))
	} else {
		b.WriteString(" You can still end with " + strings.Replace(l.allowed(status.Done), "`done`, ", "", 1) + ".")
	}
	return b.String()
}

// pieceAsk asks the lead for the brief of piece n of its plan, a piece the
// plan gives the sidekick. full explains the request, as Implement's first
// prompt does. t is the brief the sidekick has just reported on, if any.
// Each form says where the brief goes, and shows delegate's block.
func (l *Loop) pieceAsk(n int, full bool, t *run.Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Next: piece %d of your plan, the sidekick's\n\n%s\n\n", n, oneLine(l.st.Work[n-1].Piece))
	switch {
	case t != nil && slices.Contains(t.Pieces, n):
		b.WriteString("Your last brief was for this piece, and the sidekick did not finish it. Brief\n" +
			"it again, with what the report says it needs, and end your turn with\n" +
			"`delegate`, or end it with `keep` and say why you keep the piece. You can also\n" +
			"end with `questions`.\n\n" + briefRule + "\n\n" + delegateBlock)
	case full:
		b.WriteString("Write its brief and end your turn with `delegate`. If this piece needs a piece\n" +
			"you keep, do yours first, in this turn, and commit it.\n\n" +
			briefRule + "\n\n" + delegateBlock + "\n\n" +
			"If you find now that you should do this piece yourself, or that it is not\n" +
			"needed, end your turn with `keep` instead, and say why. kingpin shows your\n" +
			"reason to the person running the run.\n\n" +
			"```json\n{\"status\": \"keep\", \"why\": \"...\"}\n```\n\n")
		if open := l.st.OpenPieces; len(open) > 1 {
			fmt.Fprintf(&b, "A brief or a keep can cover more than one piece: name them all in its status,\n"+
				"as in `\"pieces\": [%d, %d]`.\n\n", open[0], open[1])
		}
		b.WriteString("You can also end with `questions`.")
	default:
		b.WriteString("Write its brief and end your turn with `delegate`, or end it with `keep` and\n" +
			"say why you keep the piece. You can also end with `questions`.\n\n" +
			briefRule + "\n\n" + delegateBlock)
	}
	return b.String()
}

// next ends a lead's prompt with what its turn is to end with: in Implement,
// while the plan gives the sidekick a piece that is neither briefed nor kept,
// that piece's brief, or a keep. closedLast says that what came before closed
// the last such piece. t is the brief the sidekick has just reported on, if
// any.
func (l *Loop) next(terminal string, closedLast bool, t *run.Task) string {
	if n := l.asking(); n > 0 {
		return l.pieceAsk(n, false, t)
	}
	if closedLast && terminal == status.Done {
		return allBriefed + l.setAgain("\n\n", "") + l.restate()
	}
	return "End your turn with " + l.allowed(terminal) + "." + l.restate()
}

// allBriefed is what the lead is told when the last piece its plan gives the
// sidekick is briefed or kept: kingpin asks for no more briefs, and the
// sidekick is still there. Until 2026-12-10 this was headed "No piece is left
// for the sidekick", and told the lead to finish the pieces it kept. Twelve
// runs on 2026-12-09 and 12-10 sent 34 briefs, and one of them came
// after this prompt, though by the harnesses' own figures the leads' turns
// from it to the end of Implement cost $74.11 of their $216.08. In one run
// the lead found a bug and a slow query in that turn, and fixed and tested
// both itself, in an hour.
const allBriefed = "## Every piece of the plan is briefed or kept\n\n" +
	"Every piece your plan gives the sidekick is now briefed or kept, so kingpin\n" +
	"asks for no more briefs. The sidekick is still there: work that is left, and\n" +
	"work you find from here on, can go out on a brief with `delegate`, as before.\n" +
	"Finish the pieces you keep, check the whole change against the bar, and end\n" +
	"your turn with `done`. You can also end with `questions`.\n\n" +
	briefRule + "\n\n" + delegateBlock

// setNote says why the lead's prompt set comes a second time.
const setNote = "kingpin sends your prompt set again here: a session that compacts its history\n" +
	"can lose the first prompt, which held it. It holds in this step as before."

// setAgain is the lead's prompt set, to send again later in its session,
// between before and after. It is empty in the session's first prompt, whose
// fixed part ends with the set, and in a run with no sidekick, whose lead has
// nobody to give work to.
//
// The set holds a pairing's rules for who does the work, and a session that
// compacts its history loses them. In 12 runs on 2026-12-09 and
// 12-10, the leads' sessions compacted 27 times, in 9 of the runs. A search
// of the 27 summaries for the strong-lead set's rules found "Decide again
// when the work grows" in none, and "Delegate to save the run's money" in 2.
// So the set comes again where the lead next decides who does the work: as
// Implement starts, when the plan's last piece is briefed or kept, and at
// each fix.
func (l *Loop) setAgain(before, after string) string {
	set := strings.TrimSpace(l.set.Lead)
	if set == "" || l.st.Bindings.Sidekick == nil || !l.established(profile.Lead) {
		return ""
	}
	return before + setNote + "\n\n" + set + after
}

// withSet puts the lead's prompt set ahead of a step's prompt.
func (l *Loop) withSet(prompt string) string {
	return l.setAgain("", "\n\n") + prompt
}

// endsStep shows the status that ends the lead's step, with its block as the
// step's first prompt shows it. It is empty in Implement while kingpin asks
// for a brief, when done cannot end the step.
func (l *Loop) endsStep() string {
	var name, block string
	switch l.st.Step {
	case StepClarify:
		name, block = status.Ready, readyBlock
		if l.st.Bindings.Sidekick != nil {
			block = readyWorkBlock
		}
	case StepImplement:
		if l.asking() > 0 {
			return ""
		}
		name, block = status.Done, l.doneShape()
	case StepCheckFix, StepFix:
		name, block = status.Fixed, l.fixedShape(l.st.Step)
	default:
		return ""
	}
	return fmt.Sprintf("`%s` ends this step, with this status block:\n\n%s", name, block)
}

// restate ends a later prompt in a step with endsStep.
func (l *Loop) restate() string {
	if s := l.endsStep(); s != "" {
		return "\n\n" + s
	}
	return ""
}

// briefAgain and contextAgain are what a correction of a delegate and of a
// questions status show: kingpin uses the text of the reply it accepts, so
// the text of the one it sent back reaches neither the sidekick nor the
// question page. On 2026-12-09 a run's lead ended a brief of 1,955
// words with a block whose "pieces" held strings. The correction said "Do not
// redo work that is done", the lead replied "The brief above is unchanged"
// with the corrected block, and that reply's 29 words of text were the brief
// the sidekick got.
const (
	briefAgain = "kingpin sends the sidekick the text of the reply it accepts, and it did not\n" +
		"accept your last one: the sidekick has seen none of that brief. Write the whole\n" +
		"brief again in this reply, before the corrected status block."
	contextAgain = "A person reads the text of the reply kingpin accepts beside its questions,\n" +
		"and not the text of the one it sent back. Give the context again in this\n" +
		"reply, before the corrected status block."
)

// replyReplaces ends every correction: the corrected reply is read in place
// of the rejected one, so whatever of that one's text still has to count
// comes again.
const replyReplaces = "Do not redo work that is done. Reply again: kingpin reads this reply in place\n" +
	"of the one it sent back, its text as well as its status. End with the corrected\n" +
	"status block as the last thing in your reply."

// leadShape is what a correction of the lead's reply shows: the block that
// ends the step, unless the reply's status is another the step takes, whose
// problems name what it lacks. A delegate or a questions status is told that
// its text has to come again, with the corrected block. A reply with no
// status names none.
func (l *Loop) leadShape(name string) string {
	switch name {
	case status.Delegate:
		return briefAgain
	case status.Questions:
		return contextAgain
	case status.Keep:
		return ""
	}
	return l.endsStep()
}

// stillOpen is the problem with a done that comes while the plan gives the
// sidekick pieces that are neither briefed nor kept.
func (l *Loop) stillOpen() string {
	open := l.st.OpenPieces
	n := open[0]
	if len(open) == 1 {
		return fmt.Sprintf("done: your plan gives the sidekick piece %d (%s), and it is neither briefed nor kept: "+
			"write its brief and end with `delegate`, or end with `keep` and say why you keep it", n, oneLine(l.st.Work[n-1].Piece))
	}
	return fmt.Sprintf("done: your plan gives the sidekick %s, which are neither briefed nor kept: "+
		"write the brief for piece %d and end with `delegate`, or end with `keep`, name in \"pieces\" each piece you keep, and say why",
		status.Numbers(open), n)
}

// fence returns text in a Markdown code block with lang after the opening
// fence. The fence is one backtick longer than the longest run of backticks in
// text, and at least three.
func fence(lang, text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	n := longest + 1
	if n < 3 {
		n = 3
	}
	f := strings.Repeat("`", n)
	return f + lang + "\n" + text + "\n" + f
}

func checkList(checks []review.CheckRun) string {
	var b strings.Builder
	for _, c := range checks {
		link := c.Link
		if c.Local != nil {
			link = c.Local.Log
		} else if link == "" {
			link = "no link"
		}
		fmt.Fprintf(&b, "- %s (%s): %s\n", c.Name, c.Bucket, link)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (l *Loop) checkFixPrompt() string {
	var b strings.Builder
	if len(l.st.Failing) == 0 {
		// Only the conflict: GitHub ran no checks on the pull request.
		fmt.Fprintf(&b, "## Step: merge %s in\n\n%s\n\n"+
			"Then end your turn with `fixed`, with one entry: `%s`.\n\n",
			l.baseRef(), l.conflictBlock(), ItemConflict)
		b.WriteString(l.fixedShape(StepCheckFix) + "\n\n" + l.fixAlso())
		return b.String()
	}
	var gh, local []review.CheckRun
	for _, c := range l.st.Failing {
		if c.Local != nil {
			local = append(local, c)
		} else {
			gh = append(gh, c)
		}
	}
	if len(local) == 0 {
		fmt.Fprintf(&b, "## Step: fix failing checks\n\n"+
			"These checks fail on %s, the commit kingpin pushed to %s:\n\n%s\n\n",
			short(l.st.Pushed), l.prURL(), checkList(l.st.Failing))
		b.WriteString("Read each failure from its log (`gh run view <run-id> --log-failed`, or the\n" +
			"link), fix it")
		if l.st.Bindings.Sidekick != nil {
			b.WriteString(" or delegate the fix")
		}
		b.WriteString(", and commit. A failure can be unrelated to this change, such as a\n" +
			"flaky test or an outage: then reject it, with your evidence, and commit\n" +
			"nothing for it. When you commit nothing at all, kingpin runs the failed jobs\n" +
			"again on the same commit; when you commit a fix of another failure, the new\n" +
			"commit runs every check anyway. Do not run a check again yourself: kingpin\n" +
			"would not know of the new run.\n\n")
		l.writeCheckFixEndings(&b)
		return b.String()
	}
	if l.st.Local() {
		fmt.Fprintf(&b, "## Step: fix failing checks\n\n"+
			"These checks fail on %s, the commit kingpin published on %s:\n\n%s\n\n",
			short(l.st.Pushed), l.prURL(), checkList(l.st.Failing))
	} else {
		fmt.Fprintf(&b, "## Step: fix failing checks\n\n"+
			"These checks fail on %s, the commit kingpin pushed to %s:\n\n%s\n\n",
			short(l.st.Pushed), l.prURL(), checkList(l.st.Failing))
	}
	if len(gh) > 0 {
		b.WriteString("Read each GitHub check's failure from its log (`gh run view <run-id> --log-failed`, or the link).\n\n")
	}
	for _, c := range local {
		lc := c.Local
		fmt.Fprintf(&b, "### %s: %s\n\nIts command, which kingpin runs with `sh -c` in the worktree:\n\n%s\n\n",
			c.Name, lc.Result, fence("sh", printable.Text(lc.Command, ' ')))
		if len(lc.Changes) > 0 {
			fmt.Fprintf(&b, "It changed the worktree, and kingpin left the changes in place. Commit what\nbelongs to the change, and remove the rest:\n\n%s\n\n",
				fence("text", printable.Text(strings.Join(lc.Changes, "\n"), ' ')))
		}
		tail, cut, err := checkrun.Tail(lc.Log)
		switch {
		case err != nil:
			fmt.Fprintf(&b, "Its log is %s, and kingpin cannot read it: %v.\n\n", lc.Log, err)
		case tail == "":
			fmt.Fprintf(&b, "Its log is %s, and it is empty.\n\n", lc.Log)
		default:
			more := ""
			if cut {
				more = " (the log is longer: read the file for the rest)"
			}
			fmt.Fprintf(&b, "Its log is %s. Its last lines%s:\n\n%s\n\n", lc.Log, more, fence("text", tail))
		}
	}
	b.WriteString("Fix each failure")
	if l.st.Bindings.Sidekick != nil {
		b.WriteString(" or delegate the fix")
	}
	b.WriteString(", and commit. A failure can be unrelated to this change,\n" +
		"such as a flaky test or an outage: then reject it, with your evidence, and\n" +
		"commit nothing for it. When you commit nothing at all, kingpin runs the failed\n" +
		"checks again on the same commit; when you commit a fix of another failure,\n" +
		"the new commit runs every check anyway.")
	if len(gh) > 0 {
		b.WriteString(" Do not run a GitHub check again yourself: kingpin would not know of the new run.")
	}
	b.WriteString(" You can run a local check's command in the worktree to reproduce its failure.\n\n")
	l.writeCheckFixEndings(&b)
	return b.String()
}

// writeCheckFixEndings writes the paragraphs that end a check-fix prompt.
func (l *Loop) writeCheckFixEndings(b *strings.Builder) {
	b.WriteString("Make the narrowest change that fixes each failure. Do not restructure, rename,\n" +
		"extend or improve anything else.\n\n")
	if l.st.Conflict != "" {
		b.WriteString(l.conflictBlock() + "\n\n" +
			"Then end your turn with `fixed`: one entry for each failing check, by its name,\n" +
			"and one for `" + ItemConflict + "`.\n\n")
	} else {
		b.WriteString("Then end your turn with `fixed`: one entry for each failing check, by its name.\n\n")
	}
	b.WriteString(l.fixedShape(StepCheckFix) + "\n\n" + l.fixAlso())
}

// fixAlso says how a turn of a fix can end other than with fixed. With a
// sidekick bound, it says that a fix can go out on a brief, and where a brief
// goes. The fix prompts named `delegate` only as a status a turn could end
// with, and in 12 runs on 2026-12-09 and 12-10 the leads did all
// 11 fixes themselves, 7 of a review's findings and 4 of failing checks, with
// the tests the reviews asked for.
func (l *Loop) fixAlso() string {
	if l.st.Bindings.Sidekick == nil {
		return "You can still end with `questions`."
	}
	return "You can still end with `questions`, or with `delegate`: the sidekick can do a\n" +
		"fix, or write the tests one needs, on a brief.\n\n" + briefRule + "\n\n" + delegateBlock
}

func findingLine(f review.Finding) string {
	s := fmt.Sprintf("- %s [%s] `%s`: %s", f.ID, f.Severity, f.Where(), oneLine(f.What))
	for _, part := range [][2]string{{"Trigger", f.Trigger}, {"Consequence", f.Consequence}, {"Evidence", f.Evidence}} {
		if strings.TrimSpace(part[1]) != "" {
			s += fmt.Sprintf(" %s: %s", part[0], oneLine(part[1]))
		}
	}
	return s
}

// fixSince is the ready review that a fix's Paths pass starts from, or nil
// for the whole diff: a fix of what a person reopened the run for, or a fix
// after a review of the change since then.
func (l *Loop) fixSince(rev *review.Reviewed) *review.Ready {
	if r := l.st.Reopened; r != nil && (r.Round == l.st.Round || rev.Change != nil) {
		return r
	}
	return nil
}

func (l *Loop) fixPrompt(rev *review.Reviewed, v review.Verdict) string {
	var b strings.Builder
	blockOn := l.st.Limits.BlockOn
	picked := l.pickedIn(rev)
	// A person reopened the run after a ready verdict, and so decided what
	// this fix is for: the findings they picked, what they asked, and the
	// merge of the base branch when the pull request conflicts with it.
	decided := l.st.RoundReviewed && l.st.Verdict == readyLabel
	title := "fix the review's findings"
	switch {
	case len(v.Blocking) > 0 || len(picked) > 0:
	case l.requestNow():
		title = "do what a person asked"
	case l.st.Conflict != "":
		title = "merge " + l.baseRef() + " in"
	}
	if l.st.NoPR() {
		fmt.Fprintf(&b, "## Step: %s (round %d)\n\n"+
			"The reviewer reviewed %s in a fresh session, and kingpin recorded its review.\n",
			title, l.st.Round, short(l.st.Reviewed))
	} else {
		fmt.Fprintf(&b, "## Step: %s (round %d)\n\n"+
			"The reviewer reviewed %s in a fresh session and posted its review on %s.\n",
			title, l.st.Round, short(l.st.Reviewed), l.prURL())
	}
	if len(v.Blocking) > 0 {
		fmt.Fprintf(&b, "These findings rank %s (--block-on %s), so they block the merge:\n\n",
			review.GateNames(blockOn), blockOn)
		for _, f := range v.Blocking {
			b.WriteString(findingLine(f) + "\n")
		}
	}
	if len(picked) > 0 {
		if len(v.Blocking) > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "Its verdict was ready to merge, and a person then read it and picked these\n"+
			"findings for you to fix, though they do not block (--block-on %s):\n\n", blockOn)
		for _, f := range picked {
			b.WriteString(findingLine(f) + "\n")
		}
	}
	if len(v.Failing) > 0 {
		b.WriteString("\nThese checks fail on that commit:\n\n" + checkList(v.Failing) + "\n")
	}
	if l.requestNow() {
		b.WriteString("\n" + l.requestBlock() + "\n")
	}
	if l.st.Conflict != "" {
		b.WriteString("\n" + l.conflictBlock() + "\n")
	}
	var below []review.Finding
	exemptBelow := false
	for _, f := range rev.Findings {
		if !f.Blocks(blockOn) && !slices.Contains(picked, f) {
			below = append(below, f)
			if (f.Exempt || f.ExemptReopen || f.Dismissed != nil) && review.Blocks(f.Severity, blockOn) {
				exemptBelow = true
			}
		}
	}
	if len(below) > 0 {
		switch {
		case decided:
			b.WriteString("\nThe person left these findings as they are. Do not fix them:\n\n")
		case exemptBelow:
			b.WriteString("\nThese findings rank below the gate, or do not block:\n\n")
		default:
			b.WriteString("\nThese findings rank below the gate:\n\n")
		}
		for _, f := range below {
			line := findingLine(f)
			switch {
			case f.Exempt && review.Blocks(f.Severity, blockOn):
				line += fmt.Sprintf(" It does not block: it is only a missing test, on code that round %d's review read, and round %d is past --full-reviews %d.", l.st.Round-1, l.st.Round, l.fullReviews())
			case f.ExemptReopen && review.Blocks(f.Severity, blockOn):
				line += fmt.Sprintf(" It does not block: it is %s, not on the change since.", rev.OlderNote(f))
			case f.Dismissed != nil && review.Blocks(f.Severity, blockOn) && f.Dismissed.Of != "":
				line += fmt.Sprintf(" It does not block: it re-lists %s, and a person accepted your rejection of that finding. Do not fix it.", f.Dismissed.Of)
			case f.Dismissed != nil && review.Blocks(f.Severity, blockOn):
				line += " It does not block: a person accepted your rejection of it. Do not fix it."
			}
			b.WriteString(line + "\n")
		}
	}
	// The untested paths that are findings are above. The lead gets the rest
	// too, so that one fix can close every gap the review saw; but not in a
	// fix that a person decided the scope of.
	if rest := rev.NoFinding(); len(rest) > 0 && !decided {
		b.WriteString("\nThe reviewer lists these code paths as untested, and says why each is not a\n" +
			"finding. They need no entry in your status. The next reviewer starts fresh and\n" +
			"may not accept a reason: a test for such a path settles it.\n\n")
		for _, u := range rest {
			fmt.Fprintf(&b, "- `%s`: %s. Not a finding: %s\n", u.Where(), oneLine(u.What), oneLine(u.Why))
		}
	}
	var rules string
	since := l.fixSince(rev)
	switch {
	case len(picked) > 0:
		rules = review.PickedFixRules(l.baseRef(), since, l.st.NoPR())
	case len(v.Blocking) > 0:
		rules = review.FixRules(l.baseRef(), since, blockOn, l.st.NoPR())
	case l.requestNow():
		rules = requestRules
	}
	if rules != "" {
		b.WriteString("\n" + rules + "\n")
	}
	var entries []string
	switch {
	case len(picked) > 0 && len(v.Blocking) > 0:
		entries = append(entries, "one entry for each blocking finding, and for\neach finding the person picked, by its ID")
	case len(picked) > 0:
		entries = append(entries, "one entry for each finding the person picked,\nby its ID")
	case len(v.Blocking) > 0:
		entries = append(entries, "one entry for each blocking finding, by its ID")
	}
	if len(v.Failing) > 0 {
		entries = append(entries, "one for each failing check, by its name")
	}
	for _, it := range []string{ItemRequest, ItemConflict} {
		if (it == ItemRequest && l.requestNow()) || (it == ItemConflict && l.st.Conflict != "") {
			entries = append(entries, "one for `"+it+"`")
		}
	}
	if len(entries) > 0 && !strings.HasPrefix(entries[0], "one entry") {
		entries[0] = "one entry" + strings.TrimPrefix(entries[0], "one")
	}
	b.WriteString("\nThen end your turn with `fixed`: " + joinEntries(entries) +
		".\n\n" + l.fixedShape(StepFix) + "\n\n" + l.fixAlso())
	return b.String()
}

// requestRules are the rules of a fix that does only what a person asked.
const requestRules = `- Change only what the request asks for and what that change needs. Do not
  restructure, rename, extend or improve anything else.
- Give each code path you add or change a test that fails when it is broken.
- Before you commit, re-read every comment, docstring, doc line, message and
  commit-message sentence you added or changed, and check each claim against
  the code as it now stands.`

// joinEntries joins what a fixed status must hold, as a sentence.
func joinEntries(e []string) string {
	switch len(e) {
	case 0:
		return ""
	case 1:
		return e[0]
	}
	return strings.Join(e[:len(e)-1], ", ") + ", and\n" + e[len(e)-1]
}

func (l *Loop) prURL() string {
	if l.st.Local() {
		return l.st.Branch + " (local)"
	}
	if l.st.NoPR() {
		return l.st.Branch + " on origin"
	}
	if l.st.PR == nil {
		return "the pull request"
	}
	return l.st.PR.URL
}

// briefPrompt gives the sidekick a brief. A brief after the first shows the
// report's status block again: the first came with the fixed part.
func briefPrompt(t *run.Task) string {
	p := fmt.Sprintf("## Brief %d, from your lead\n\n%s", t.N, strings.TrimSpace(t.Brief))
	if t.N > 1 {
		p += "\n\n" + reportShape
	}
	return p
}

// reportPrompt gives the lead the sidekick's report, with what kingpin sees
// for itself, so the lead need not take the report's word for either.
// then is what the lead's turn is to end with (Loop.next).
func reportPrompt(t *run.Task, r status.Reply, rs status.ReportStatus, commits []git.Commit, porcelain, then string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## The sidekick's report on brief %d: %s\n\n%s\n", t.N, rs.Status, strings.TrimSpace(r.Text))
	if rs.Question != "" {
		fmt.Fprintf(&b, "\nIts question: %s\n", rs.Question)
	}
	if rs.Reason != "" {
		fmt.Fprintf(&b, "\nWhy it failed: %s\n", rs.Reason)
	}
	if len(rs.Verified) > 0 {
		b.WriteString("\nWhat it says it verified:\n")
		for _, v := range rs.Verified {
			fmt.Fprintf(&b, "- %s: %s\n", oneLine(v.What), oneLine(v.How))
		}
	}
	b.WriteString("\n## What kingpin sees\n\n")
	if len(commits) == 0 {
		fmt.Fprintf(&b, "No commits since the brief (HEAD is still %s).\n", short(t.Base))
	} else {
		fmt.Fprintf(&b, "Commits since the brief (`git log %s..HEAD`):\n", short(t.Base))
		for _, c := range commits {
			fmt.Fprintf(&b, "- %s %s\n", short(c.SHA), c.Subject)
		}
	}
	if porcelain == "" {
		b.WriteString("The worktree is clean.\n")
	} else {
		b.WriteString("The worktree has uncommitted changes:\n\n```\n" + porcelain + "\n```\n")
	}
	if len(t.Steered) > 0 {
		b.WriteString("\nA person sent the sidekick these messages during the task:\n")
		for _, m := range t.Steered {
			b.WriteString("- " + oneLine(m) + "\n")
		}
	}
	b.WriteString("\nCheck the work against the bar, not against the report.\n\n" + then)
	return b.String()
}

// then is what the lead's turn is to end with (Loop.next).
func answersPrompt(p *run.Pending, answers []run.Answer, then string) string {
	var b strings.Builder
	b.WriteString("## Answers to your questions\n\n")
	for i, q := range p.Questions {
		fmt.Fprintf(&b, "%d. %s\n", i+1, oneLine(q.Question))
		o := outcomeOf(p, answers, i)
		switch o.how {
		case byKingpin:
			fmt.Fprintf(&b, "   This run is unattended and you marked it cheap: kingpin took your\n   recommendation: %s\n", oneLine(o.says(q)))
		case byDefault:
			fmt.Fprintf(&b, "   A person took your recommendation: %s\n", oneLine(o.says(q)))
		default:
			fmt.Fprintf(&b, "   Answer: %s\n", o.says(q))
		}
	}
	b.WriteString("\nGo on with the step.\n\n" + then)
	return b.String()
}

// How a question was answered.
const (
	byPerson  = iota // in the person's own words, or by an option's letter
	byDefault        // by an empty answer, which takes the lead's recommendation
	byKingpin        // by kingpin: a question an unattended run's lead marked cheap
)

// outcome is what the answer to a question comes to.
type outcome struct {
	how    int
	option int // the option it picks, by its index, or -1
	// words are the person's own; for a recommendation, the lead's, without
	// what names the option it recommends.
	words string
}

// outcomeOf is what the answer to question i comes to. An answer that is only
// an option's letter picks that option, and the recommendation picks the one
// the lead recommends.
func outcomeOf(p *run.Pending, answers []run.Answer, i int) outcome {
	if i < len(p.Auto) && p.Auto[i] != nil {
		option, words := p.Questions[i].Recommends()
		return outcome{byKingpin, option, words}
	}
	return outcomeOfAnswer(p.Questions[i], answerFor(p, answers, i))
}

// outcomeOfAnswer is what a person's answer a to q comes to.
func outcomeOfAnswer(q status.Question, a run.Answer) outcome {
	if a.Default || strings.TrimSpace(a.Answer) == "" {
		option, words := q.Recommends()
		return outcome{byDefault, option, words}
	}
	return outcome{byPerson, q.Picks(a.Answer), strings.TrimSpace(a.Answer)}
}

// Says is what a person's answer a to q comes to, as the lead is told it:
// an option, by its letter and its text, or the person's words; and whether
// it takes the lead's recommendation.
func Says(q status.Question, a run.Answer) (text string, recommended bool) {
	o := outcomeOfAnswer(q, a)
	return o.says(q), o.how == byDefault
}

// says is what an outcome decides: the option picked, by its letter and its
// text, so that a reader who never saw the options knows what it was; or
// the words.
func (o outcome) says(q status.Question) string {
	if o.option >= 0 {
		return status.Letter(o.option) + ": " + oneLine(q.Option(o.option))
	}
	return o.words
}

// answerFor returns the answer to question i: kingpin's own in an unattended
// run, or the person's, which are given in the order of the open questions.
func answerFor(p *run.Pending, answers []run.Answer, i int) run.Answer {
	if i < len(p.Auto) && p.Auto[i] != nil {
		return *p.Auto[i]
	}
	for k, idx := range p.Open() {
		if idx == i && k < len(answers) {
			return answers[k]
		}
	}
	return run.Answer{Default: true}
}

func messagesBlock(msgs []string) string {
	var b strings.Builder
	b.WriteString("## A person's messages for you\n\nA person sent these while you had no turn running. They come first:\n\n")
	for _, m := range msgs {
		b.WriteString(indent(strings.TrimSpace(m), "> ") + "\n\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

const checkHalfDone = "Check the worktree for anything a stopped command left half done (`git status`;\n" +
	"an unfinished commit, merge or rebase), then"

func interruptedPrompt(purpose, why string) string {
	return fmt.Sprintf("## Your previous turn did not finish\n\nYour previous turn did not finish: %s. It was for: %s.\n\n%s go on with it, and end it with a status, as\nbefore.", why, purpose, checkHalfDone)
}

func steeredPrompt(msg, purpose string) string {
	return fmt.Sprintf("## A message from a person\n\n%s\n\nThe person stopped your turn to send this. Your turn was for: %s.\n\n%s go on with the message in mind, and end your turn\nwith a status, as before.", strings.TrimSpace(msg), purpose, checkHalfDone)
}

func continuePrompt(purpose string) string {
	return fmt.Sprintf("## Your turn was stopped\n\nA person stopped your turn, and asked you to go on. It was for: %s.\n\n%s go on, and end your turn with a status, as before.", purpose, checkHalfDone)
}

func takeoverPrompt(purpose string, noPR bool) string {
	where := "the pull request's"
	if noPR {
		where = "the description's"
	}
	return fmt.Sprintf("## After the takeover\n\nA person worked with you in your own interface. Your turn is for: %s.\n\nNow end your turn with your status for this step, as before. Put every\ndecision you and the person reached in the status's \"decisions\", so it goes on\nrecord under %s \"## Decisions\".", purpose, where)
}

// correctionPrompt sends a rejected reply's problems back, with shape: the
// status block the role's turn ends with, or what the reply's text has to
// bring again, if any. It says that the new reply takes the place of the old
// one, text and status: "Do not redo work that is done" alone was read as "do
// not write the brief again" (briefAgain).
func correctionPrompt(problems []string, shape string) string {
	var b strings.Builder
	b.WriteString("## kingpin could not accept your status\n\n")
	for _, p := range problems {
		b.WriteString("- " + p + "\n")
	}
	if shape != "" {
		b.WriteString("\n" + shape + "\n")
	}
	b.WriteString("\n" + replyReplaces)
	return b.String()
}

// unreadPrompt asks for a reply again that the harness could not tell from the
// rest of its stream, for the reason why. The reply may have been a good one, of
// any status the step takes, or not have been written at all, so shape, the
// status block that the role's turn ends with, is for its form alone.
func unreadPrompt(why, shape string) string {
	if shape != "" {
		shape += "\n\n"
	}
	return "## kingpin could not read your reply\n\n- " + why + "\n\n" + shape +
		"kingpin has neither the text nor the status of that reply. If you had finished it,\n" +
		"write the whole of it again, with the status that it had, whichever that was: a\n" +
		"brief goes with `delegate` again. If you had not, go on with your turn first. Do\n" +
		"not redo work that is done. End with the status block as the last thing in your\n" +
		"reply."
}

func uncommittedPrompt(porcelain, terminal string, local bool) string {
	first := "kingpin pushes only commits, and the worktree has changes that are not\ncommitted:"
	if local {
		first = "kingpin publishes only commits, and the worktree has changes that are not\ncommitted:"
	}
	return fmt.Sprintf("## Uncommitted changes\n\n%s\n\n```\n%s\n```\n\nCommit what belongs to the change, and remove what does not, such as a scratch\nfile or a build output that is not ignored. Then end your turn with `%s` again,\nwith its whole status block: kingpin reads the new status in place of the last\none.", first, porcelain, terminal)
}

// nothingPushedPrompt is a resumed lead's prompt after its fix of a review's
// findings made no commit and stopped the run. A check fix that makes none does
// not stop: kingpin runs its checks again (rerunFailing). local says it is a
// local run, which pushes nothing.
func nothingPushedPrompt(items []string, local bool) string {
	first := "Your last fix of the review's findings made no new commit, so kingpin pushed\nnothing and stopped the run for a person."
	if local {
		first = "Your last fix of the review's findings made no new commit, so kingpin stopped\nthe run for a person."
	}
	return fmt.Sprintf("## Your fix made no commit\n\n"+
		"%s A person can accept your rejection\n"+
		"of a finding, and the finding then no longer blocks. They resumed the run\n"+
		"for you instead, so these items are still open:\n\n- %s\n\n"+
		"Fix them, or reject them again with your reasons and evidence, and end your\n"+
		"turn with `fixed`. A message from the person above this, if there is one,\n"+
		"says what they want.", first, strings.Join(items, "\n- "))
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
