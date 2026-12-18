package flow

import (
	"context"
	"fmt"
	"slices"

	"github.com/jvinet/kingpin/internal/review"
)

// scope is what a review after a reopen covers, in place of the whole pull
// request.
type scope struct {
	change  review.Change
	files   []review.File    // the files the change touches
	picked  []review.Finding // the ready review's findings that a person picked as they reopened the run
	request string           // what the person asked as they reopened it, or ""
	own     map[string]bool  // the SHAs of the change's commits and merges
}

// changeSince returns what round's review covers once a person has reopened
// the run: the change since the ready review's commit. It returns nil when the
// review covers the whole pull request: in a run that was not reopened, and,
// with a warning, when kingpin cannot work the change out.
func (l *Loop) changeSince(ctx context.Context, round int) *scope {
	ready := l.st.Reopened
	if ready == nil {
		return nil
	}
	s, why := l.scopeSince(ctx, *ready)
	if why != "" {
		whole := "pull request"
		if l.st.NoPR() {
			whole = "branch"
		}
		l.warn("review round %d covers the whole %s, not only the change since round %d's review found it ready: %s",
			round, whole, ready.Round, why)
		return nil
	}
	return s
}

// scopeSince works out the change since a ready review, or says why it
// cannot. A merge counts only for its conflict resolution, because the rest
// of it is the base branch's code. So a merge of anything else, whose code no
// review has read, is a reason to review the whole pull request.
func (l *Loop) scopeSince(ctx context.Context, ready review.Ready) (s *scope, why string) {
	if ready.Commit == "" {
		return nil, "the commit that review read is not recorded"
	}
	g, head := l.git(), l.st.Reviewed
	ok, err := g.IsAncestor(ctx, ready.Commit, head)
	if err != nil {
		return nil, err.Error()
	}
	if !ok {
		return nil, fmt.Sprintf("%s, which that review read, is not in the history of %s", short(ready.Commit), short(head))
	}
	c, err := g.Change(ctx, ready.Commit, head)
	if err != nil {
		return nil, err.Error()
	}
	s = &scope{change: review.Change{Ready: ready, Commits: len(c.Commits)}, files: c.Files, own: map[string]bool{}}
	for _, sha := range c.Commits {
		s.own[sha] = true
	}
	for _, m := range c.Merges {
		for _, from := range m.From {
			ok, err := g.IsAncestor(ctx, from, l.baseRef())
			if err != nil {
				return nil, err.Error()
			}
			if !ok {
				return nil, fmt.Sprintf("the merge %s brought in %s, which is not on %s", short(m.SHA), short(from), l.baseRef())
			}
		}
		s.change.Merges = append(s.change.Merges, m.SHA)
		s.own[m.SHA] = true
	}
	for _, f := range c.Files {
		s.change.Additions += f.Additions
		s.change.Deletions += f.Deletions
	}
	rev, err := l.findings(ready.Round)
	if err != nil {
		return nil, fmt.Sprintf("reading round %d's review from the run directory: %v", ready.Round, err)
	}
	for _, f := range rev.Findings {
		if slices.Contains(l.st.Picked, f.ID) {
			s.picked = append(s.picked, f)
		}
	}
	if r := l.st.Request; r != nil {
		s.request = r.Text
	}
	return s, ""
}

// exemptOlder applies the reopen rule to a review of the change since a ready
// verdict. A finding with a line of the change blocks as any finding does. A
// finding whose every line is older, in the ready commit's history or brought
// in by a merge of the base branch, is recorded as on older code, and does
// not block unless it ranks high or re-lists an earlier finding: a review
// found that code ready. kingpin decides it here, once, and findings.json
// keeps it. It returns the findings it could not place, by index. The rule
// exempts none of them, and kingpin warns for each one that ranks at or above
// the gate and has no previous, a high one included.
func (l *Loop) exemptOlder(ctx context.Context, rev *review.Reviewed, round int, own map[string]bool) map[int]bool {
	g, ready := l.git(), rev.Change.Ready
	unplaced := map[int]bool{}
	for i := range rev.Findings {
		f := &rev.Findings[i]
		older, why := olderCode(ctx, g, rev.Commit, ready.Commit, placesOf(rev, i), own)
		if why != "" {
			unplaced[i] = true
			if f.Previous == "" && review.Blocks(f.Severity, l.st.Limits.BlockOn) {
				l.warn("review round %d: the reopen does not keep %s from blocking: kingpin cannot tell whether it is on code that round %d's review found ready (%s)",
					round, f.ID, ready.Round, why)
			}
			continue
		}
		f.Older = older
		f.ExemptReopen = older != "" && f.Severity != "high" && f.Previous == ""
	}
	return unplaced
}

// olderCode says where the lines a finding names come from, as they are at
// commit. It returns "" when at least one is a line of the change, and
// review.OlderReviewed when every one is in the ready commit's history.
// Otherwise it returns review.OlderBase: a merge of the base branch brought
// one in, since scopeSince lets no other merge into the change. why says why
// kingpin cannot tell, when no line is the change's and one cannot be placed;
// with several such lines, it gives the last one's reason.
func olderCode(ctx context.Context, g Git, commit, ready string, places []blamePlace, own map[string]bool) (older, why string) {
	older = review.OlderReviewed
	for _, p := range places {
		if p.line < 1 {
			why = fmt.Sprintf("it names no line in %s", p.path)
			continue
		}
		b, err := g.Blame(ctx, commit, review.FilePath(p.path), p.line)
		if err != nil {
			why = err.Error()
			continue
		}
		if own[b] {
			return "", ""
		}
		in, err := g.IsAncestor(ctx, b, ready)
		switch {
		case err != nil:
			why = err.Error()
		case !in:
			older = review.OlderBase
		}
	}
	if why != "" {
		return "", why
	}
	return older, ""
}
