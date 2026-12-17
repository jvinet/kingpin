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
		l.warn("review round %d covers the whole pull request, not only the change since round %d's review found it ready: %s",
			round, ready.Round, why)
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
	s = &scope{change: review.Change{Ready: ready, Commits: len(c.Commits)}, files: c.Files}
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
