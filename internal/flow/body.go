package flow

import (
	"fmt"
	"strings"

	"github.com/pinpredict/kingpin/internal/markdown"
	"github.com/pinpredict/kingpin/internal/run"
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

// prBody is the description of the PR kingpin opens: the lead's summary, the
// requirement map, the issue it closes (or a local issue word for word), and
// the decisions.
func (l *Loop) prBody() string {
	st := l.st
	d := st.Done
	var b strings.Builder
	b.WriteString(strings.TrimSpace(d.Summary) + "\n\n## Requirements\n\n| Requirement | Commits | Test |\n|---|---|---|\n")
	for _, r := range d.Requirements {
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
	fmt.Fprintf(&b, "\n---\nOpened by kingpin run `%s`. Lead: `%s`.", st.ID, st.Bindings.Lead)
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
