package review

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jvinet/kingpin/internal/status"
)

// Comment kinds.
const (
	KindReview   = "review"
	KindFix      = "fix"
	KindCheckFix = "check-fix"
)

// MaxComment is GitHub's limit on a comment's body, less a margin.
const MaxComment = 65000

// Marker is the hidden first line of every comment kingpin posts: it names the
// run, the round and the comment's kind, so kingpin can look for it before
// posting and a comment posted just before a loop died is not posted twice.
func Marker(run string, round int, kind string) string {
	return fmt.Sprintf("<!-- kingpin run=%s round=%d kind=%s -->", run, round, kind)
}

var markerRE = regexp.MustCompile(`<!-- kingpin run=(\S+) round=(\d+) kind=(\S+) -->`)

// HasMarker reports whether body carries the marker.
func HasMarker(body, run string, round int, kind string) bool {
	for _, m := range markerRE.FindAllStringSubmatch(body, -1) {
		if m[1] == run && m[2] == fmt.Sprint(round) && m[3] == kind {
			return true
		}
	}
	return false
}

// Input is what a review comment is rendered from.
type Input struct {
	Run      string
	Round    int
	Rev      *Reviewed
	Verdict  Verdict
	Checks   []CheckRun
	HeadSHA  string
	Reviewer string
	BlockOn  string
	// FullReviews is the run's --full-reviews, named in the reason a finding
	// does not block.
	FullReviews int
	Previous    []Finding
	// NoPR: the run has no pull request, so its branch is named in place of
	// the pull request.
	NoPR bool
}

// RenderReview renders the round's review comment.
func RenderReview(in Input) string {
	var b strings.Builder
	b.WriteString(Marker(in.Run, in.Round, KindReview) + "\n")
	fmt.Fprintf(&b, "## kingpin review, round %d: %s\n\n", in.Round, in.Verdict.Label())
	if in.Rev.Change != nil {
		who := "pull request"
		if in.NoPR {
			who = "branch"
		}
		fmt.Fprintf(&b, "This review covers the change since round %d's review found the %s ready, at `%s`: %s.\n\n",
			in.Rev.Change.Round, who, short(in.Rev.Change.Commit), in.Rev.Change.String())
	}
	b.WriteString("### Findings\n\n")
	if len(in.Rev.Findings) == 0 {
		b.WriteString("No findings.\n")
	}
	for _, f := range in.Rev.Findings {
		exempt := f.Exempt && Blocks(f.Severity, in.BlockOn)
		reopenExempt := f.ExemptReopen && Blocks(f.Severity, in.BlockOn)
		dismissed := f.Dismissed != nil && Blocks(f.Severity, in.BlockOn)
		id := f.ID
		switch {
		case exempt || reopenExempt || dismissed:
			id += ", does not block"
		case f.Previous != "":
			id += ", was " + f.Previous
		}
		fmt.Fprintf(&b, "- **[%s]** `%s` (%s): %s", f.Severity, f.Where(), id, cell(f.What, false))
		for _, part := range [][2]string{{"Trigger", f.Trigger}, {"Consequence", f.Consequence}, {"Evidence", f.Evidence}} {
			if strings.TrimSpace(part[1]) != "" {
				fmt.Fprintf(&b, " %s: %s", part[0], cell(part[1], false))
			}
		}
		note := in.Rev.OlderNote(f)
		switch {
		case exempt:
			fmt.Fprintf(&b, " Does not block: it is only a missing test, on code that round %d's review read, and round %d is past --full-reviews %d.", in.Round-1, in.Round, in.FullReviews)
		case reopenExempt:
			fmt.Fprintf(&b, " Does not block: it is %s, not on the change since.", note)
		case dismissed && f.Dismissed.Of != "":
			fmt.Fprintf(&b, " Does not block: it re-lists %s, which a person dismissed after the lead rejected it: %s.", f.Dismissed.Of, cell(f.Dismissed.Reason, false))
		case dismissed:
			fmt.Fprintf(&b, " Does not block: a person dismissed it after the lead rejected it: %s.", cell(f.Dismissed.Reason, false))
		case note != "":
			fmt.Fprintf(&b, " It is %s.", note)
		}
		b.WriteString("\n")
	}
	if len(in.Previous) > 0 {
		b.WriteString("\n### The findings the previous round's fix was for\n\n")
		state := map[string]string{}
		for _, l := range in.Rev.Previous {
			state[l.ID] = l.State
		}
		now := map[string]string{}
		for _, f := range in.Rev.Findings {
			if f.Previous != "" {
				now[f.Previous] = f.ID
			}
		}
		for _, f := range in.Previous {
			s := strings.ReplaceAll(state[f.ID], "_", " ")
			if cur := now[f.ID]; cur != "" {
				s += ", now " + cur
			}
			fmt.Fprintf(&b, "- %s [%s] `%s`: %s\n", f.ID, f.Severity, f.Where(), s)
		}
	}
	if len(in.Rev.Untested) > 0 {
		b.WriteString("\n### Untested paths\n\n")
		for _, u := range in.Rev.Untested {
			fmt.Fprintf(&b, "- `%s`: %s: ", u.Where(), cell(u.What, false))
			if f, ok := in.Rev.FindingOf(u); ok {
				fmt.Fprintf(&b, "%s [%s]\n", f.ID, f.Severity)
			} else {
				fmt.Fprintf(&b, "not a finding: %s\n", cell(u.Why, false))
			}
		}
	}
	b.WriteString("\n### Coverage\n\n| File | Findings |\n|---|---|\n")
	for _, c := range in.Rev.Coverage {
		n := "clean"
		if c.Findings > 0 {
			n = fmt.Sprint(c.Findings)
		}
		fmt.Fprintf(&b, "| `%s` | %s |\n", cell(c.Path, true), n)
	}
	untested := "?"
	if in.Rev.Untested != nil {
		untested = fmt.Sprint(len(in.Rev.Untested))
	}
	behaviors := "?"
	if in.Rev.Behaviors != nil {
		behaviors = fmt.Sprintf("%d (not stated %d)", len(in.Rev.Behaviors), len(in.Rev.Unstated()))
	}
	fmt.Fprintf(&b, "\nPasses: claims checked %s (wrong %s); code paths %s (untested %s); behaviors changed %s.\n",
		count(in.Rev.ClaimsChecked), count(in.Rev.ClaimsWrong), count(in.Rev.CodePaths), untested, behaviors)
	fmt.Fprintf(&b, "Checks on `%s`: %s\n\n", short(in.HeadSHA), checksLine(in.Checks))
	t := in.Rev.Tally()
	fmt.Fprintf(&b, "Summary: high %d · med %d · low %d · nit %d\n\n", t["high"], t["med"], t["low"], t["nit"])
	fmt.Fprintf(&b, "Verdict: **%s**", in.Verdict.Label())
	var why []string
	if n := len(in.Verdict.Blocking); n > 0 {
		why = append(why, fmt.Sprintf("%d finding(s) rank %s, which blocks (--block-on %s)", n, GateNames(in.BlockOn), in.BlockOn))
	}
	if n := len(in.Verdict.Failing); n > 0 {
		why = append(why, fmt.Sprintf("%d check(s) failing", n))
	}
	if n := len(in.Verdict.Pending); n > 0 {
		why = append(why, fmt.Sprintf("%d check(s) still pending", n))
	}
	if in.Verdict.Conflict != "" {
		why = append(why, fmt.Sprintf("it conflicts with its base branch at `%s`", short(in.Verdict.Conflict)))
	}
	if len(why) > 0 {
		b.WriteString(": " + strings.Join(why, "; "))
	}
	b.WriteString(".\n")
	if n := len(in.Verdict.Exempt); n > 0 {
		fmt.Fprintf(&b, "%d finding(s) rank %s and do not block: each is only a missing test, on code that round %d's review read, and round %d is past --full-reviews %d.\n",
			n, GateNames(in.BlockOn), in.Round-1, in.Round, in.FullReviews)
	}
	if n := len(in.Verdict.ExemptReopen); n > 0 {
		fmt.Fprintf(&b, "%d finding(s) rank %s and do not block: each is outside the change this review covers.\n",
			n, GateNames(in.BlockOn))
	}
	if n := len(in.Verdict.Dismissed); n > 0 {
		fmt.Fprintf(&b, "%d finding(s) rank %s and do not block: a person dismissed each, or the finding it re-lists, after the lead rejected it.\n",
			n, GateNames(in.BlockOn))
	}
	footer := fmt.Sprintf("\nReviewed by %s in a fresh session, at `%s`.\n", in.Reviewer, short(in.HeadSHA))
	if notes := strings.TrimSpace(in.Rev.Notes); notes != "" {
		room := MaxComment - b.Len() - len(footer) - 200
		if len(notes) > room {
			notes = notes[:max(room, 0)] + "\n\n(truncated: the whole reply is in the run directory)"
		}
		fmt.Fprintf(&b, "\n<details><summary>The reviewer's notes</summary>\n\n%s\n\n</details>\n", notes)
	}
	b.WriteString(footer)
	return b.String()
}

// RenderFix renders a fix comment: the map from each finding or failing check
// to the commit that fixes it, to the pull request's description, or to the
// reason for rejecting it. described is what kingpin corrected in the
// description with the fix's own text, "" when nothing. local says it is a
// local run, which publishes without pushing.
func RenderFix(run string, round int, kind string, title string, fixed status.FixedStatus, from, to, described string, noPR, local bool) string {
	var b strings.Builder
	b.WriteString(Marker(run, round, kind) + "\n")
	fmt.Fprintf(&b, "## %s\n\n| Item | Resolution |\n|---|---|\n", title)
	for _, f := range fixed.Fixes {
		var res string
		switch {
		case f.Commit != "" && f.Description:
			res = "fixed in " + short(f.Commit) + " and in the description"
		case f.Commit != "":
			res = "fixed in " + short(f.Commit)
		case f.Description:
			res = "fixed in the description"
		default:
			res = "rejected: " + cell(f.Rejected, true)
		}
		if strings.TrimSpace(f.Note) != "" {
			res += ". " + cell(f.Note, true)
		}
		fmt.Fprintf(&b, "| %s | %s |\n", cell(f.Item, true), res)
	}
	if from != "" && to != "" {
		verb := "Pushed"
		if local {
			verb = "Published"
		}
		fmt.Fprintf(&b, "\n%s `%s..%s`. The next review checks each fix against the code, not against this comment.\n", verb, short(from), short(to))
	}
	if described != "" {
		if noPR {
			fmt.Fprintf(&b, "\nkingpin corrected the description with the lead's text: %s.\n", described)
		} else {
			fmt.Fprintf(&b, "\nkingpin corrected the pull request's description with the lead's text: %s.\n", described)
		}
	}
	return b.String()
}

func count(n *int) string {
	if n == nil {
		return "?"
	}
	return fmt.Sprint(*n)
}

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

// cell makes text safe for one line of Markdown, and for a table cell.
func cell(s string, table bool) string {
	s = oneLine(s)
	if table {
		s = strings.ReplaceAll(s, "|", `\|`)
	}
	return s
}
