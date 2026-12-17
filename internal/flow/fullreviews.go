package flow

import (
	"context"
	"fmt"

	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
)

// blamePlace is one line a finding names, by the path and line it gives.
type blamePlace struct {
	path string
	line int
}

// fullReviews returns the run's --full-reviews limit, or the default when the
// run leaves it unset. The first fullReviews rounds are full reviews, so that
// every line of the PR gets at least one review in which a missing test on it
// blocks.
func (l *Loop) fullReviews() int {
	if l.st.Limits.FullReviews > 0 {
		return l.st.Limits.FullReviews
	}
	return profile.DefaultLimits.FullReviews
}

// placesOf are the lines that finding i of a review names: its own, and that
// of each untested path it is the finding of.
func placesOf(rev *review.Reviewed, i int) []blamePlace {
	f := rev.Findings[i]
	places := []blamePlace{{f.Path, f.Line}}
	for _, u := range rev.Untested {
		if u.Finding == i+1 {
			places = append(places, blamePlace{u.Path, u.Line})
		}
	}
	return places
}

// exempt marks the findings that the full_reviews rule keeps from blocking:
// after the first fullReviews rounds, a new missing test on a line that the
// previous round's review read and no fix since has changed does not block.
// The rule exists so that every line of the PR gets at least one review in
// which a missing test on it blocks. When kingpin cannot tell whether a
// finding meets the rule, the finding blocks and kingpin warns.
//
// After a reopen, the reopen rule decides first. A finding it could not
// place, in unplaced, is skipped: it blocks, and kingpin has already warned.
// When the previous round's review covered only a reopen's change, it did not
// read older code: a finding with Older set is left to the reopen rule, and
// when this review covers the whole pull request, kingpin cannot tell what
// the previous review read, so each candidate blocks with a warning. A
// finding both rules keep from blocking counts under full_reviews, with this
// rule's reason.
func (l *Loop) exempt(ctx context.Context, rev *review.Reviewed, round int, unplaced map[int]bool) {
	// A full_reviews at or above --max-rounds makes every round a full round,
	// the review of a fix after a reopen past --max-rounds included.
	if n := l.fullReviews(); round <= n || n >= l.st.Limits.MaxRounds {
		return
	}
	candidates := false
	for _, f := range rev.Findings {
		if f.MissingTest && f.Previous == "" {
			candidates = true
			break
		}
	}
	if !candidates {
		return
	}

	g := l.git()
	var reason string
	prev, err := l.findings(round - 1)
	switch {
	case err != nil:
		reason = fmt.Sprintf("reading round %d's review: %v", round-1, err)
	case prev.Commit == "":
		reason = fmt.Sprintf("the commit round %d's review read is not recorded", round-1)
	case prev.Change != nil && rev.Change == nil:
		reason = fmt.Sprintf("round %d's review read only the change since round %d's review", round-1, prev.Change.Round)
	default:
		ok, err := g.IsAncestor(ctx, prev.Commit, rev.Commit)
		switch {
		case err != nil:
			reason = err.Error()
		case !ok:
			reason = fmt.Sprintf("%s, which round %d's review read, is not in the history of %s, which this review read",
				short(prev.Commit), round-1, short(rev.Commit))
		}
	}

	for i := range rev.Findings {
		f := &rev.Findings[i]
		if !f.MissingTest || f.Previous != "" || unplaced[i] {
			continue
		}
		if prev != nil && prev.Change != nil && f.Older != "" {
			continue
		}
		why, changed := reason, false
		if why == "" {
			for _, p := range placesOf(rev, i) {
				if p.line < 1 {
					why = fmt.Sprintf("it names no line in %s", p.path)
					break
				}
				b, err := g.Blame(ctx, rev.Commit, review.FilePath(p.path), p.line)
				if err != nil {
					why = err.Error()
					break
				}
				ok, err := g.IsAncestor(ctx, b, prev.Commit)
				if err != nil {
					why = err.Error()
					break
				}
				if !ok {
					changed = true
					break
				}
			}
		}
		if why != "" {
			l.warn("review round %d: the full_reviews rule does not apply to %s: kingpin cannot tell whether it is on code that round %d's review read (%s)",
				round, f.ID, round-1, why)
			continue
		}
		if !changed {
			f.Exempt, f.ExemptReopen = true, false
		}
	}
}
