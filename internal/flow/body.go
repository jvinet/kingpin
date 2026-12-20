package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jvinet/kingpin/internal/markdown"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// The PR description's "## Decisions" sits between these markers, so kingpin
// can rewrite it without touching anything else in a description: in
// `kingpin review` it is the only thing kingpin adds to a PR it did not open.
const (
	decisionsStart = "<!-- kingpin:decisions -->"
	decisionsEnd   = "<!-- /kingpin:decisions -->"
)

// DecisionsSection renders the decisions, each marked as a person's answer or
// the lead's own choice.
func DecisionsSection(ds []run.Decision) string {
	if len(ds) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(decisionsStart + "\n## Decisions\n\n")
	for _, d := range ds {
		b.WriteString("- ")
		if d.Question != "" {
			fmt.Fprintf(&b, "**%s** ", oneLine(d.Question))
		}
		b.WriteString(oneLine(d.Decision))
		if d.Why != "" {
			b.WriteString(" (" + oneLine(d.Why) + ")")
		}
		if d.By == run.ByPerson {
			b.WriteString(" _A person's decision._\n")
		} else {
			b.WriteString(" _The lead's own choice._\n")
		}
	}
	b.WriteString(decisionsEnd)
	return b.String()
}

// WithDecisions puts the decisions section into a PR description: in place of
// the one there, or at the end.
func WithDecisions(body string, ds []run.Decision) string {
	section := DecisionsSection(ds)
	if i := strings.Index(body, decisionsStart); i >= 0 {
		if j := strings.Index(body[i:], decisionsEnd); j >= 0 {
			return body[:i] + section + body[i+j+len(decisionsEnd):]
		}
	}
	if section == "" {
		return body
	}
	return strings.TrimRight(body, "\n") + "\n\n" + section + "\n"
}

// The parts of a PR description that kingpin writes around the lead's
// summary: the heading of the requirement map, and the line under the rule
// that ends the description.
const (
	requirementsHeading = "## Requirements"
	openedBy            = "Opened by kingpin run"
)

// requirementRows are the rows of the requirement map, as the description
// shows them.
func requirementRows(reqs []status.Requirement) string {
	var b strings.Builder
	for _, r := range reqs {
		var cs []string
		for _, c := range r.Commits {
			cs = append(cs, short(c))
		}
		test := cellText(r.Test)
		if strings.TrimSpace(r.Test) == "" {
			test = "no test: " + cellText(r.NoTest)
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", cellText(r.Requirement), strings.Join(cs, ", "), test)
	}
	return b.String()
}

// prBody is the description of the PR kingpin opens: the lead's summary, the
// requirement map, the issue it closes (or a local issue word for word), and
// the decisions.
func (l *Loop) prBody() string { return l.prBodyOf(l.st.Done) }

// prBodyOf is the description with d as the lead's summary and requirement
// map.
func (l *Loop) prBodyOf(d *status.DoneStatus) string {
	st := l.st
	var b strings.Builder
	b.WriteString(strings.TrimSpace(d.Summary) + "\n\n" + requirementsHeading + "\n\n| Requirement | Commits | Test |\n|---|---|---|\n")
	b.WriteString(requirementRows(d.Requirements))
	switch {
	case st.Issue != nil && st.Issue.Local:
		// kingpin writes this, not the lead, so the reviewer checks the work
		// against the person's own words.
		b.WriteString("\n## Issue\n\nWritten for this run and never filed:\n\n")
		b.WriteString(indent(l.issueBlock(), "> ") + "\n")
	case st.Issue != nil && st.Issue.URL != "":
		b.WriteString("\nCloses " + st.Issue.URL + "\n")
	}
	if s := DecisionsSection(st.Decisions); s != "" {
		b.WriteString("\n" + s + "\n")
	}
	fmt.Fprintf(&b, "\n---\n"+openedBy+" `%s`. Lead: `%s`.", st.ID, st.Bindings.Lead)
	if st.Bindings.Sidekick != nil {
		fmt.Fprintf(&b, " Sidekick: `%s`.", st.Bindings.Sidekick)
	}
	fmt.Fprintf(&b, " Reviewer: `%s`.\n", st.Bindings.Reviewer)
	return b.String()
}

func cellText(s string) string { return strings.ReplaceAll(oneLine(s), "|", `\|`) }

// forGitHub is a body kingpin sends to GitHub, a PR description or a
// comment, with each placeholder in angle brackets escaped: GitHub would
// hide a worker's rounds_<a>_<b> as HTML, and make the rest of its line bold
// after the <b>. It shows what the view shows, as the same rule tells a
// placeholder from formatting (markdown.EscapeLiteralTags). An escaped body
// is unchanged by a second pass, so a body read back from GitHub compares
// equal to the one sent.
func forGitHub(body string) string { return markdown.EscapeLiteralTags(body) }

// correction is what a fix's summary and requirement map change in the
// description kingpin wrote: the summary, the map, both or neither. A review
// run has no description of kingpin's own.
func (l *Loop) correction(fs status.FixedStatus) (summary, requirements bool) {
	d := l.st.Done
	if d == nil {
		return false, false
	}
	s := strings.TrimSpace(fs.Summary)
	return s != "" && s != strings.TrimSpace(d.Summary),
		len(fs.Requirements) > 0 && requirementRows(fs.Requirements) != requirementRows(d.Requirements)
}

// checkDescription checks what a fixed status says of the pull request's or
// the branch's description. findings are the IDs of the findings the fix is
// for: only a finding can be fixed in the description, not a failing check.
func (l *Loop) checkDescription(fs status.FixedStatus, findings []string) []string {
	var inDescription []string
	for _, f := range fs.Fixes {
		if f.Description {
			inDescription = append(inDescription, f.Item)
		}
	}
	if !fs.Describes() && inDescription == nil {
		return nil
	}
	if l.st.Done == nil {
		if l.st.NoPR() {
			return []string{"fixed: kingpin did not write this branch's description and does not rewrite it: send no \"summary\", " +
				"no \"requirements\" and no \"description\"; reject a finding about the description alone, and say what the description should say"}
		}
		return []string{"fixed: kingpin did not write this pull request's description and does not rewrite it: send no \"summary\", " +
			"no \"requirements\" and no \"description\"; reject a finding about the description alone, and say what the description should say"}
	}
	var p []string
	for _, own := range []string{requirementsHeading, decisionsStart, openedBy} {
		if strings.Contains(fs.Summary, own) {
			p = append(p, "summary: give only the description's text above \""+requirementsHeading+"\": kingpin writes the requirement map from "+
				"\"requirements\", and the issue, the decisions and the last line itself")
			break
		}
	}
	for _, item := range inDescription {
		if !slices.Contains(findings, item) {
			p = append(p, fmt.Sprintf("fixes: %q is not one of the review's findings, and only a finding can be fixed in the description: name the commit that fixes it, or reject it", item))
		}
	}
	if s, r := l.correction(fs); inDescription != nil && fs.Describes() && !s && !r {
		p = append(p, fmt.Sprintf("fixes: %s fixed in the description, and the \"summary\" and \"requirements\" you sent are the ones it has: nothing in it would change",
			quotedItems(inDescription)))
	}
	return p
}

// quotedItems names the items of a fix, each in quotes, with the verb that
// follows them.
func quotedItems(items []string) string {
	q := make([]string, len(items))
	for i, it := range items {
		q[i] = fmt.Sprintf("%q", it)
	}
	if len(q) == 1 {
		return q[0] + " is"
	}
	return strings.Join(q[:len(q)-1], ", ") + " and " + q[len(q)-1] + " are"
}

// corrected is done's status with a fix's corrections of the pull request's
// description in it, and what they are: "the summary", "the requirement map",
// or both. It is nil when the fix corrects nothing. The run's state is left
// as it is: pushFix puts the corrected status there as it saves the fix's
// end, so a loop that is killed before then finds the same correction to
// make when it resumes.
func (l *Loop) corrected(fs status.FixedStatus) (*status.DoneStatus, string) {
	summary, requirements := l.correction(fs)
	if !summary && !requirements {
		return nil, ""
	}
	d := *l.st.Done
	var what []string
	if summary {
		d.Summary = fs.Summary
		what = append(what, "the summary")
	}
	if requirements {
		d.Requirements = fs.Requirements
		what = append(what, "the requirement map")
	}
	return &d, strings.Join(what, " and ")
}

// describe writes the pull request's description again with d, done's status
// as a fix corrected it. It changes nothing when the description is already
// that one: a loop that was killed after it wrote it. In a run with no pull
// request it writes description.md again instead.
func (l *Loop) describe(ctx context.Context, d *status.DoneStatus, what string) error {
	if l.st.NoPR() {
		path := l.descriptionPath()
		wrote, err := l.writeDescription(l.prBodyOf(d))
		if err != nil {
			return stopf("correcting the description %s: %v", path, err)
		}
		if wrote {
			l.info("corrected the description %s with the lead's text: %s", path, what)
		}
		return nil
	}
	gh := l.deps.GitHub
	pr, err := gh.PR(ctx, l.st.PR.Number)
	if err != nil {
		return stopf("reading %s to correct its description: %v", l.prURL(), err)
	}
	body := forGitHub(l.prBodyOf(d))
	if pr.Body == body {
		return nil
	}
	l.crash("describe:before")
	if err := gh.EditBody(ctx, pr.Number, body); err != nil {
		return stopf("correcting the description of %s: %v", l.prURL(), err)
	}
	l.crash("describe:after")
	l.info("corrected the description of %s with the lead's text: %s", l.prURL(), what)
	return nil
}
