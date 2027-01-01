package review

import (
	"fmt"
	"slices"
	"strings"
)

// SeverityRules ranks a finding by its consequence, never its category.
const SeverityRules = `Severity follows the consequence, never the category:
- high: wrong behavior on a realistic path, data loss or corruption, a security
  hole, a broken build or a failing test
- med: a bug reachable only on an edge path; a new or changed code path with no
  test; an operator-facing message or doc whose wrong content would lead
  someone to a wrong action (for example, a refusal message on a tool that
  writes to production)
- low: a robustness gap with no realistic trigger; a wrong number, name or
  citation in a comment, docstring, doc, PR body or commit message that would
  not change what anyone does
- nit: style, naming, wording, formatting
A wrong number in a docstring is low; it is med only if you can name the wrong
action it would cause. Never rank a finding higher to make sure it gets fixed:
every finding is read, and text-only ones are fixed whatever their rank.`

// SeverityRulesNoPR is SeverityRules for a run with no pull request: the
// description takes the place of a PR body.
const SeverityRulesNoPR = `Severity follows the consequence, never the category:
- high: wrong behavior on a realistic path, data loss or corruption, a security
  hole, a broken build or a failing test
- med: a bug reachable only on an edge path; a new or changed code path with no
  test; an operator-facing message or doc whose wrong content would lead
  someone to a wrong action (for example, a refusal message on a tool that
  writes to production)
- low: a robustness gap with no realistic trigger; a wrong number, name or
  citation in a comment, docstring, doc, description or commit message that would
  not change what anyone does
- nit: style, naming, wording, formatting
A wrong number in a docstring is low; it is med only if you can name the wrong
action it would cause. Never rank a finding higher to make sure it gets fixed:
every finding is read, and text-only ones are fixed whatever their rank.`

// Severity returns the severity rules a run follows: SeverityRulesNoPR when
// the run has no pull request, and SeverityRules otherwise.
func Severity(noPR bool) string {
	if noPR {
		return SeverityRulesNoPR
	}
	return SeverityRules
}

// AngleBrackets asks a worker to put text in angle brackets in backticks:
// Markdown takes rounds_<a>_<b> for HTML. kingpin shows it as written when
// it can tell it from formatting (markdown.EscapeLiteralTags), but not in a
// file the worker commits, which GitHub renders, nor in a pair such as
// <T>…</T>, which looks like formatting.
const AngleBrackets = "In any Markdown you write, put anything in angle brackets in backticks: a\n" +
	"placeholder (`<repo>`, `rounds_<a>_<b>`), a generic type (`List<String>`) or a\n" +
	"tag. Markdown takes it for HTML, which GitHub hides."

// GuideFile is the repository's own review guide, at its root: what its
// reviews must always check. kingpin reads it from the base branch, never
// from the pull request, so a pull request cannot change the guide its own
// review reads.
const GuideFile = "REVIEW.md"

// MaxGuide is how many characters of the guide the reviewer's prompt quotes.
const MaxGuide = 20000

// Passes are the review's bounded passes, the same for the reviewer and for
// the lead before it declares done. diffCmd is how to read the whole change.
// noPR is whether the run has no pull request, whose description takes the
// place of a PR body.
func Passes(diffCmd string, noPR bool) string { return passes(diffCmd, nil, noPR) }

func passes(diffCmd string, change *Change, noPR bool) string {
	intent := `Read the issue and the PR description.`
	if noPR {
		intent = `Read the issue and the description.`
	}
	hunks := fmt.Sprintf(`Walk the whole diff (%s) file by file, and read every hunk before
   you judge anything.`, diffCmd)
	claims := `the PR body`
	if noPR {
		claims = `the description`
	}
	paths := `List every new or changed code path (function, branch, condition,
   error path)`
	from, fromCode := "the base branch", "the base branch's code"
	behaviorDocs := "the PR description"
	if noPR {
		behaviorDocs = "the description"
	}
	if change != nil {
		intent = `Read the issue, the PR description, and what the person reopened
   the run for, above.`
		if noPR {
			intent = `Read the issue, the description, and what the person reopened
   the run for, above.`
		}
		hunks = `Walk the whole change, with the commands above, and read every
   hunk before you judge anything.`
		if change.empty() {
			hunks = `No commit was made since, so there is no hunk to walk.`
		}
		claims = `the PR
   description where a fix since then changed it (the fix's comment on the pull
   request says when it did)`
		if noPR {
			claims = `the description
   where a fix since then changed it (the fix's comment says when it did)`
		}
		paths = `List every code path the change adds or changes (function, branch,
   condition, error path)`
		from = fmt.Sprintf("the commit that round %d's review read", change.Round)
		fromCode = "that commit's code"
	}
	return fmt.Sprintf(`1. **Intent.** %s Decisions under
   "## Decisions" are choices a person made or accepted: work that follows one
   is not a departure from the issue.
2. **Hunks.** %s
3. **Claims.** Enumerate every factual claim the change adds or changes in
   prose: comments, docstrings, docs, log and error messages, %s,
   commit messages. Numbers, file and line citations, issue citations, names of
   columns, keys, flags and functions, described behavior. Check each one
   against the code and the repository. Count the claims you checked and the
   wrong ones.
4. **Paths.** %s and name the test that fails when it is broken. A test that
   only runs the path does not count. A path with no such test is untested.
   Count the paths, and list the untested ones.
5. **Behavior.** List each way the change makes the program behave differently
   from %s, and check each one against the
   issue, %s, its Decisions and the code's own comments. A
   difference that none of them states, or that one of them denies, is a
   finding. Look at least at these:
   - **Inputs.** For each new or changed condition, branch, pattern, threshold,
     default, query or ordering, name the inputs that now get a different
     result, and what they get.
   - **Callers and twins.** When the change alters what a function, method,
     field or column means, returns or raises, read its callers, also those the
     diff does not touch. When the repository has another implementation of
     the same rule, in another module or language, check that the two still
     agree.
   - **Failure.** For each new call that can fail, such as a read, a request, a
     parse or a write, name what else stops when it fails: the rest of its
     block, loop, job or task.
   - **Restart.** When the change reads a stream, a cursor, pages or a
     checkpoint, follow a read that stops part way and starts again.
   - **Real input.** When the change alters how input is matched, classified or
     parsed, and the repository keeps recorded real input or says how to replay
     it, run %s (for example from git archive, in a
     temporary directory) and the change's over it, and explain each result
     that differs.
   - **Doc or code.** When a comment or a doc and the code disagree, decide
     which one is wrong before you file it. When the text says what the change
     was meant to do, the code is the finding.
   Count the behaviors you list, and those that no text states.`, intent, hunks, claims, paths, from, behaviorDocs, fromCode)
}

// LeadBar is what the lead applies to its own work before it ends with done,
// so the lead, the sidekick and the reviewer work to one definition of done.
// guide reports whether the base branch has a GuideFile.
func LeadBar(base, blockOn string, guide, noPR bool) string {
	guideNote := ""
	if guide {
		guideNote = fmt.Sprintf(`
The base branch keeps a %s: the repository's own list of what its
reviews check, which the reviewer gets with the passes. Read it as the
reviewer gets it, with `+"`git show %s:%s`"+`, and apply its checks with
the passes before you end with done. Where it ranks findings its own way, the
severity rules below apply.
`, GuideFile, base, GuideFile)
	}
	desc := "pull\nrequest's description"
	if noPR {
		desc = "description"
	}
	return fmt.Sprintf(`## What done means

Passing tests are only the floor, and what a sidekick's report says it
verified is its own claim. Before you end with done, review the branch the way
the reviewer will, from the code:

%s
%s
%s

Fix, or delegate the fix of, every problem you find that ranks %s: the
reviewer checks the same things from a fresh session, and a finding at or above
that gate costs a whole review round. State each change in behavior you mean
to make in your summary or your decisions, which kingpin puts in the %s: the reviewer's Behavior pass makes a finding of each
change that no text states. Then map each requirement of the issue to
the commits that meet it and the test that shows it, or to your reason for
having no test, and report your Paths pass: the number of code paths, and each
path you leave untested, with your reason. The reviewer ranks an untested path
med unless there is a reason it is no finding: for example, breaking the path
changes nothing a caller can observe, or no input reaches it. That its trigger
is unlikely is not a reason.`, Passes("git diff "+base+"...HEAD", noPR), guideNote, Severity(noPR), GateNames(blockOn), desc)
}

// PromptInput is what the reviewer's prompt is built from.
type PromptInput struct {
	PR       int
	URL      string
	Round    int
	Branch   string
	BaseSHA  string
	HeadSHA  string
	Issue    string // how to read the issue: a URL, or where the PR body holds it
	Files    []File
	Checks   []CheckRun
	Previous []Finding // the findings the previous round's fix was for
	BlockOn  string
	// Change is what a review after a reopen covers; nil when the review covers
	// the whole pull request. With it, Files are the files the change touches.
	Change *Change
	// Picked are the ready review's findings that a person picked for the
	// author to fix as they reopened the run. Only a prompt with Change names them.
	Picked []Finding
	// Request is what a person asked the lead to do after the previous
	// round's ready verdict, or "": the previous round's fix did it. With
	// Change, it is what the person asked as they reopened the run after round
	// Change.Round's review, however many rounds ago that was.
	Request string
	// Guide is GuideFile as the base branch has it, or "" when the base
	// branch has none.
	Guide string
	// Early: the review started while GitHub's checks still ran. kingpin waits
	// for them before it decides the verdict.
	Early bool
	// NoPR: the run has no pull request. The prompt names the branch and the
	// base, and quotes Title and Description.
	NoPR bool
	Base string // the base branch's name, such as main
	// Title is the run's title (`run.State.Headline`): in a ship run, the lead's
	// done's title, which a pull request would have had; in a review run of a
	// branch, the first line of `--file` or the branch's name. The merge commit
	// carries it.
	Title string
	// Description is the run's description.md.
	Description string
}

// File is one changed file.
type File struct {
	Path      string
	Additions int
	Deletions int
}

// changeLogCmd is the git command that reads the author's own commits since a
// ready verdict, the change a review after a reopen covers.
func changeLogCmd(readyCommit string) string {
	return "git log --first-parent --no-merges -p " + readyCommit + "..HEAD"
}

// findingEntry is a finding in the form the Ledger and the picked findings
// list use.
func findingEntry(f Finding) string {
	return fmt.Sprintf("%s [%s] `%s`: %s", f.ID, f.Severity, f.Where(), oneLine(f.What))
}

// whatYouReview states what the review covers, from the top of the section
// through the checkout paragraph.
func whatYouReview(in PromptInput) string {
	if in.Change == nil {
		if in.NoPR {
			return fmt.Sprintf(`The ENTIRE change on the branch as it stands now, on every round: every hunk of the
diff between its base and its head. Do not limit yourself to the commits added
since an earlier round.

The branch is checked out in your working directory: branch %s at
commit %s. Read the change with `+"`git diff %s...HEAD`"+` and the files as they
are in the working directory. Its title and description are quoted below, under "## The description".`, in.Branch, short(in.HeadSHA), in.BaseSHA)
		}
		return fmt.Sprintf(`The ENTIRE pull request as it stands now, on every round: every hunk of the
diff between its base and its head. Do not limit yourself to the commits added
since an earlier round.

The pull request is checked out in your working directory: branch %s at
commit %s. Read the change with `+"`git diff %s...HEAD`"+` and the files as they
are in the working directory. Read the PR's description with
`+"`gh pr view %d`"+`.`, in.Branch, short(in.HeadSHA), in.BaseSHA, in.PR)
	}

	var b strings.Builder
	c := in.Change
	if in.NoPR {
		fmt.Fprintf(&b, `The change since round %d's review found this branch ready to merge, and
all of it. That review read commit %s.`, c.Round, short(c.Commit))
	} else {
		fmt.Fprintf(&b, `The change since round %d's review found this pull request ready to merge, and
all of it. That review read commit %s.`, c.Round, short(c.Commit))
	}
	if c.empty() {
		if in.NoPR {
			b.WriteString(`

No commit was made since: a fix changed only the description.
`)
		} else {
			b.WriteString(`

No commit was made since: a fix changed only the pull request's description.
`)
		}
	} else {
		b.WriteString(" The change is:\n\n")
		if c.Commits > 0 {
			fmt.Fprintf(&b, "- the author's own commits on the branch since then:\n  `%s`\n", changeLogCmd(c.Commit))
		}
		if len(c.Merges) > 0 {
			notPart := "pull request"
			if in.NoPR {
				notPart = "change"
			}
			fmt.Fprintf(&b, `- the conflict resolution of each merge of the base branch since then. The rest
  of what a merge brings in is the base branch's code, which is not part of the
  %s:
`, notPart)
			for _, m := range c.Merges {
				fmt.Fprintf(&b, "  - `git show --remerge-diff %s`\n", m)
			}
		}
	}
	if in.NoPR {
		b.WriteString(`
Fixes of failing checks, and of the findings of any review since, are part of
the change too.

The rest of the branch had a review that found it ready. Read it only to
judge the change: what the change calls, what calls the change, and what the
change makes untrue.

`)
	} else {
		b.WriteString(`
Fixes of failing checks, and of the findings of any review since, are part of
the change too.

The rest of the pull request had a review that found it ready. Read it only to
judge the change: what the change calls, what calls the change, and what the
change makes untrue.

`)
	}
	b.WriteString(reopenReason(in))
	if c.empty() {
		if in.NoPR {
			fmt.Fprintf(&b, `

The branch is checked out in your working directory: branch %s at
commit %s. With no commit to read, read the description quoted below, under
"## The description", and the files as they are in the working directory.`, in.Branch, short(in.HeadSHA))
		} else {
			fmt.Fprintf(&b, `

The pull request is checked out in your working directory: branch %s at
commit %s. With no commit to read, read the PR's description with
`+"`gh pr view %d`"+`, and the files as they are in the working directory.`, in.Branch, short(in.HeadSHA), in.PR)
		}
	} else {
		if in.NoPR {
			fmt.Fprintf(&b, `

The branch is checked out in your working directory: branch %s at
commit %s. Read the change with the commands above, and the files as they
are in the working directory: a later commit can change what an earlier one
added. Its title and description are quoted below, under "## The description".`, in.Branch, short(in.HeadSHA))
		} else {
			fmt.Fprintf(&b, `

The pull request is checked out in your working directory: branch %s at
commit %s. Read the change with the commands above, and the files as they
are in the working directory: a later commit can change what an earlier one
added. Read the PR's description with `+"`gh pr view %d`"+`.`, in.Branch, short(in.HeadSHA), in.PR)
		}
	}
	return b.String()
}

// reopenReason says why a person reopened the run, from the findings they
// picked and what they asked for.
func reopenReason(in PromptInput) string {
	picked, request := in.Picked, strings.TrimSpace(in.Request)
	switch {
	case len(picked) == 0 && request == "":
		return "A person reopened the run after that review, to have the base branch merged in."
	case len(picked) == 0:
		part := "the pull request"
		if in.NoPR {
			part = "the change"
		}
		return "A person reopened the run after that review. They asked the author for this:\n\n" +
			Quote(request) + "\n\n" +
			"A change the request asks for is part of " + part + " now, though the issue\n" +
			"does not ask for it: review it as you review the rest of the change."
	}
	var lines []string
	for _, f := range picked {
		lines = append(lines, "- "+findingEntry(f))
	}
	part := "the pull request"
	if in.NoPR {
		part = "the change"
	}
	var parts []string
	parts = append(parts,
		"A person reopened the run after that review. They picked these of its findings\nfor the author to fix:",
		strings.Join(lines, "\n"))
	if request != "" {
		parts = append(parts,
			"They asked the author for this:",
			Quote(request),
			"A change the request asks for is part of "+part+" now, though the issue\n"+
				"does not ask for it: review it as you review the rest of the change.")
	}
	return strings.Join(parts, "\n\n")
}

// Prompt is the reviewer's whole prompt: the review contract, the same for
// every pairing, so rounds and evaluations compare like with like.
func Prompt(in PromptInput) string {
	var b strings.Builder
	short := in.HeadSHA
	if len(short) > 10 {
		short = short[:10]
	}
	if in.NoPR {
		fmt.Fprintf(&b, `You are the reviewer in a kingpin run: an independent review of the branch %s, which is to merge into %s, round %d. A program reads your reply.

## What you review

`, in.Branch, in.Base, in.Round)
	} else {
		fmt.Fprintf(&b, `You are the reviewer in a kingpin run: an independent review of pull request
#%d (%s), round %d. A program reads your reply.

## What you review

`, in.PR, in.URL, in.Round)
	}
	b.WriteString(whatYouReview(in))
	noPost := "Do not post anything to GitHub:\nkingpin posts your review."
	if in.NoPR {
		noPost = "Do not push or post anything:\nkingpin records your review."
	}
	fmt.Fprintf(&b, `

Do not change anything. Do not edit, create or delete files in the repository;
do not commit, stash, check out another commit or branch, or push. kingpin
checks afterwards that the branch and the working tree are exactly as they
were, and stops the run if they are not. %s Put any scratch file in a temporary directory
outside the repository.

`, noPost)
	switch {
	case in.Change != nil:
		fmt.Fprintf(&b, "The change touches these %d files:\n\n", len(in.Files))
	case in.NoPR:
		fmt.Fprintf(&b, "The branch changes these %d files:\n\n", len(in.Files))
	default:
		fmt.Fprintf(&b, "The pull request changes these %d files:\n\n", len(in.Files))
	}
	for _, f := range in.Files {
		fmt.Fprintf(&b, "- %s (+%d/-%d)\n", f.Path, f.Additions, f.Deletions)
	}
	if len(in.Files) == 0 {
		if in.Change != nil {
			b.WriteString("- (none)\n")
		} else {
			b.WriteString("- (no files reported)\n")
		}
	}
	fmt.Fprintf(&b, "\nThe issue: %s.\n\nThe checks on %s: %s\n", in.Issue, short, checksLine(in.Checks))
	if in.Early && slices.ContainsFunc(in.Checks, func(c CheckRun) bool { return c.Pending() || c.Failed() }) {
		// A flake filed as a finding would go to the lead with its check in
		// a fix of findings, which runs no rejected check again.
		b.WriteString("This review started while the checks ran. Do not wait for one that still runs:\n" +
			"kingpin waits for every check before it decides the verdict, and gives the\n" +
			"author each one that failed. So that a check still runs, or fails, is no\n" +
			"finding by itself. A defect in the code that makes it fail is one.\n")
	}
	if in.NoPR {
		desc := "(no description)"
		if strings.TrimSpace(in.Description) != "" {
			desc = Quote(in.Description)
		}
		fmt.Fprintf(&b, "\n## The description\n\n"+
			"kingpin keeps this title and description for the branch: the merge commit\n"+
			"carries the title, and the passes check the description against the code.\n\n"+
			"Title: %s\n\n%s\n", in.Title, desc)
	}
	if in.Change == nil {
		if r := strings.TrimSpace(in.Request); r != "" {
			found, part := "the pull request", "the pull request"
			if in.NoPR {
				found, part = "the branch", "the change"
			}
			fmt.Fprintf(&b, "\nAfter round %d's review found %s ready, a person asked its author\n"+
				"for this, and the fix since then is the author's answer:\n\n%s\n\n"+
				"A change the request asks for is part of %s now, though the\n"+
				"issue does not ask for it: review it as you review the rest.\n", in.Round-1, found, Quote(r), part)
		}
	}
	if g := strings.TrimSpace(in.Guide); g != "" {
		b.WriteString(guideSection(g, in.BaseSHA, in.NoPR))
	}
	b.WriteString("\n## Passes\n\nDo these passes, in order, and report the counts and the lists they produce:\n\n")
	b.WriteString(passes("git diff "+in.BaseSHA+"...HEAD", in.Change, in.NoPR))
	if len(in.Previous) > 0 {
		b.WriteString("\n6. **Ledger.** The previous round's fix was for the findings below. Check each one\n" +
			"   against the CURRENT code, not against the author's fix comment, and mark it\n" +
			"   fixed or still_open. List a still-open finding again as a current finding,\n" +
			"   at the same severity, with \"previous\" set to its ID.\n\n")
		for _, f := range in.Previous {
			fmt.Fprintf(&b, "   - %s\n", findingEntry(f))
		}
	}
	b.WriteString(`
Every finding must survive your own check against the real code: name the
concrete input or state that triggers it and the consequence. Drop anything
you cannot trigger. An empty list is a normal result: do not manufacture
findings. `)
	if in.Change != nil {
		b.WriteString(`Put a finding at the line of the change that causes it. When the
change makes a line elsewhere wrong, such as a caller, name that line in
` + "`what`" + `. When deleted lines cause it, give the file, leave ` + "`line`" + ` out, and name
the deleted lines in ` + "`what`" + `. Do not propose changes to code the change does
not touch.
`)
	} else {
		b.WriteString(`A finding is about what the change does: put it at the line of the
change that causes it, and name in "what" each line outside the diff that the
change makes wrong, such as a caller, a twin or a doc. Do not propose other
changes to code the diff does not touch.
`)
	}
	b.WriteString("\n")
	b.WriteString(Severity(in.NoPR))
	fmt.Fprintf(&b, `

kingpin decides the verdict from your findings: only a finding ranked %s
blocks the merge.

## Your reply

Write your notes on the passes as plain text: they are attached to the review.

`+AngleBrackets+`

Then end your reply with the status block, the last thing in the reply:

`+"```json"+`
{
  "status": "reviewed",
  "findings": [
    {"severity": "med", "path": "dir/file.go", "line": 42, "what": "what is wrong",
     "trigger": "the input or state that triggers it", "consequence": "what goes wrong then",
     "evidence": "what you ran or read"%s}
  ],
  "coverage": [{"path": "dir/file.go", "findings": 1}],
  "claims_checked": 12, "claims_wrong": 1,
  "code_paths": 7,
  "untested_paths": [
    {"path": "dir/file.go", "line": 42, "what": "the branch for an empty list", "finding": 1},
    {"path": "dir/file.go", "line": 88, "what": "the guard against a nil map", "why": "why it is not a finding"}
  ],
  "changed_behaviors": [
    {"path": "dir/file.go", "line": 42, "what": "an empty list now returns an error, where it returned nil", "finding": 1},
    {"path": "dir/file.go", "line": 60, "what": "a name with a trailing dot now matches", "stated": "description"}
  ]%s
}
`+"```"+`

- findings: one entry per finding; [] when there is none.
- coverage: one entry for EVERY one of the %d files above, with the number of
  findings in it (0 when it is clean).
- claims_checked, claims_wrong and code_paths: the counts from the Claims and
  Paths passes.
- untested_paths: one entry for EVERY untested path of the Paths pass; [] when
  there is none. An untested path is a finding, which the severity rules rank
  med: give its entry the finding's number in findings, counting from 1. One
  finding can cover several paths. Or say in `+"`why`"+` why it is not a finding: for
  example, breaking the path changes nothing a caller can observe, or no input
  reaches it. That its trigger is unlikely is not a reason. The author gets
  the whole list with your findings, to close every gap in one fix.
`, GateNames(in.BlockOn), map[bool]string{true: `, "previous": "R1-F2"`, false: ""}[len(in.Previous) > 0],
		map[bool]string{true: `,
  "previous": [{"id": "R1-F1", "state": "fixed"}, {"id": "R1-F2", "state": "still_open"}]`, false: ""}[len(in.Previous) > 0],
		len(in.Files))
	b.WriteString(`- changed_behaviors: one entry for EVERY change in behavior the Behavior pass
  lists; [] when the change alters no behavior. In "what", name the input and
  what it now gets. When the issue, the description, its Decisions or the
  code's comments state the change and none of them denies it, give in
  "stated" where: "issue", "description", "decisions" or "comments".
  Otherwise the change is a finding: give its number in findings, counting
  from 1, in "finding". Give one of the two, never both. Such a finding is
  never only a missing test: leave missing_test out of it.
`)
	if strings.TrimSpace(in.Request) != "" {
		b.WriteString("  A change the person's request above asks for is stated there: give\n" +
			"  \"stated\": \"request\".\n")
	}
	describedIn := "the pull request's description"
	if in.NoPR {
		describedIn = "the description"
	}
	b.WriteString(`- missing_test: set "missing_test": true on a finding that is only a missing
  test: the code does what the issue, ` + describedIn + ` and the
  code's own comments say it does, and the finding is that no test fails when
  the path is broken. Leave it out when the finding also names wrong behavior,
  or behavior one of those texts denies: a bug on an untested path is a bug. A
  finding with missing_test is the finding of at least one entry of
  untested_paths.
`)
	if len(in.Previous) > 0 {
		b.WriteString("- previous: one entry for each finding the Ledger pass lists above.\n")
	}
	return b.String()
}

// guideSection quotes the repository's review guide, cut at MaxGuide
// characters. base is the ref it was read from.
func guideSection(guide, base string, noPR bool) string {
	var b strings.Builder
	who := "pull request"
	if noPR {
		who = "branch"
	}
	fmt.Fprintf(&b, `
## The repository's review guide

The base branch keeps a %s: the repository's own list of what its reviews
check. kingpin quotes it as %s has it, so a change the %s makes to
it is not in this quote. Apply its checks with the passes below. kingpin's
severity rules, its gate and the status block still decide: where the guide
ranks findings its own way, or says what to post and when, follow kingpin's
rules.

`, GuideFile, base, who)
	r := []rune(guide)
	cut := len(r) > MaxGuide
	if cut {
		guide = string(r[:MaxGuide])
	}
	b.WriteString(Quote(guide) + "\n")
	if cut {
		fmt.Fprintf(&b, "\nkingpin cut the guide here: it has %d characters, and this prompt quotes the\nfirst %d. Read the rest with `git show %s:%s`.\n", len(r), MaxGuide, base, GuideFile)
	}
	return b.String()
}

// RetryPrompt sends a rejected review back to the same session. The notes
// attached to the review are the text of the reply kingpin accepts, so the
// corrected reply gives them again.
func RetryPrompt(problems []string) string {
	return "kingpin rejected your review's status block because:\n" + bullets(problems) +
		"\nIf coverage omits files, review those files first and add their entries.\n" +
		"Otherwise do not redo the review. Reply again: kingpin attaches the notes in\n" +
		"this reply to the review, in place of the reply it rejected, so write your\n" +
		"notes on the passes again. End with the corrected status block as the last\n" +
		"thing in your reply.\n"
}

// FixRules are the rules a fix follows. base is what the pull request's whole
// diff is read against. since is the ready verdict a person reopened the run
// after, in the fix that reopen starts and in a fix after a review of the
// change since then; it is nil after a needs-work review of the whole pull
// request, and in a run whose reopen recorded no ready verdict. With it, a
// missing test sends the Paths pass over the change since the ready commit
// instead.
//
// A missing test is the one finding whose fix is not the narrowest change, and
// a test is a fix that a finding below the gate can have. The rule says what
// the Paths pass is, because the lead of a `kingpin review` run never saw the
// passes. Of 12 runs on 2026-12-09 and 12-10, 5 needed a fix. In
// 2 of them, the second review blocked on an untested path in code that the
// first review had read and no fix had changed, and each needed a third
// round. In another, the lead left two low findings alone "because they need
// a new test or a behavior change".
func FixRules(base string, since *Ready, blockOn string, noPR bool) string {
	return fixRules(base, since, noPR,
		"A rejection does not close a finding: if\n  the next reviewer still finds the problem in the code, it blocks again.",
		fmt.Sprintf(`- Findings ranked below %s, and the findings listed as not blocking: fix them
  only when the fix is a text-only edit (a comment, docstring, doc or message)
  or a test. Leave the ones that would change behavior or structure alone:
  they are for a person to decide.`, GateNames(blockOn)))
}

// PickedFixRules are the rules for a fix of findings that a person picked
// from a review whose verdict was ready, though they do not block. since is
// that ready verdict, which the person reopened the run after, whether or not
// its review covered the whole pull request; it is nil only in a run whose
// reopen recorded no ready verdict. The person has decided, so the
// rule that keeps a finding below the gate to a text-only fix or a test gives
// way, and every other finding stays as it is.
func PickedFixRules(base string, since *Ready, noPR bool) string {
	return fixRules(base, since, noPR,
		"The next reviewer checks each one again\n  against the code.",
		`- A person read the review and picked these findings, though they do not
  block. The rule that a finding that does not block gets only a text-only fix
  or a test does not apply to them: fix each one with the change it needs.
  Leave every other finding of the review alone: the person decided against
  them.`)
}

func fixRules(base string, since *Ready, noPR bool, rejection, below string) string {
	paths := fmt.Sprintf(`over the whole diff
  (git diff %s...HEAD): list every new or changed code path with the test that`, base)
	if since != nil {
		found := "pull request"
		if noPR {
			found = "branch"
		}
		paths = fmt.Sprintf(`over the change since round %d's
  review found the %s ready, this fix included
  (`+"`%s`"+`, and
  `+"`git show --remerge-diff <merge>`"+` for each merge of the base branch since):
  list every new or changed code path with the test that`,
			since.Round, found, changeLogCmd(since.Commit))
	}
	owner := "pull request"
	if noPR {
		owner = "branch"
	}
	return fmt.Sprintf(`- Check each finding against the code first. A finding can be wrong: reject it
  with your reason, and the evidence. %s
- Make the narrowest change that resolves each finding you accept. Do not
  restructure, rename, extend or improve anything the finding does not name,
  and do not act on other observations you make along the way.
- A missing test is the exception. When you accept a finding that a code path
  has no test, do the review's Paths pass again %s
  fails when it is broken, and give each path that has none a test, not only
  the paths the finding names. The next review does that pass from a fresh
  session, and a path it then finds untested is a new finding, at the rank of
  this one. A test for a path the %s adds or changes never widens a
  fix.
%s
- Before you commit, re-read every comment, docstring, doc line, message and
  commit-message sentence you added or changed, and check each claim against
  the code as it now stands.`, rejection, paths, owner, below)
}

func checksLine(checks []CheckRun) string {
	if len(checks) == 0 {
		return "none reported."
	}
	var pass, fail, pend, skip []string
	for _, c := range checks {
		switch {
		case c.Failed():
			fail = append(fail, c.Name)
		case c.Pending():
			pend = append(pend, c.Name)
		case c.Bucket == BucketSkipping:
			skip = append(skip, c.Name)
		default:
			pass = append(pass, c.Name)
		}
	}
	var parts []string
	if len(fail) > 0 {
		parts = append(parts, "FAILING: "+strings.Join(fail, ", ")+" (a failing check is evidence, not noise)")
	}
	if len(pend) > 0 {
		parts = append(parts, "still running: "+strings.Join(pend, ", "))
	}
	if len(pass) > 0 {
		parts = append(parts, fmt.Sprintf("%d passing: %s", len(pass), strings.Join(pass, ", ")))
	}
	if len(skip) > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", len(skip)))
	}
	return strings.Join(parts, "; ") + "."
}

func bullets(items []string) string {
	var b strings.Builder
	for _, it := range items {
		b.WriteString("- " + it + "\n")
	}
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Quote makes text a Markdown quote, line by line.
func Quote(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight("> "+l, " ")
	}
	return strings.Join(lines, "\n")
}
