package flow

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/review"
	"github.com/pinpredict/kingpin/internal/run"
)

// readyLabel is the verdict a round's review gave when it found the PR ready
// to merge, as run.json records it.
var readyLabel = review.Verdict{Ready: true}.Label()

// SplitPicks splits a person's list of findings at commas and spaces.
func SplitPicks(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

var findingID = regexp.MustCompile(`^R(\d+)-F(\d+)$`)

// PickFindings resolves a person's choice of the findings to fix from a run's
// last review. A word is a finding's ID, such as R2-F3; a severity, such as
// low, which takes every finding of that severity; or all, which takes every
// finding. No word at all is all. Case does not matter. An ID from an earlier
// round is refused: the last review read the code as it is now, and an
// earlier finding it did not raise again may no longer hold. The findings
// come back in the review's order, each once.
func PickFindings(dir *run.Dir, st *run.State, words []string) ([]review.Finding, error) {
	if st.Round < 1 {
		return nil, fmt.Errorf("run %s has no review to pick findings from", st.Handle())
	}
	rev, err := readFindings(dir, st.Round)
	if err != nil {
		return nil, fmt.Errorf("reading round %d's review from the run directory: %w", st.Round, err)
	}
	if len(rev.Findings) == 0 {
		return nil, fmt.Errorf("round %d's review has no findings to fix", st.Round)
	}
	if len(words) == 0 {
		words = []string{"all"}
	}
	take := map[string]bool{}
	for _, w := range words {
		lw := strings.ToLower(w)
		if lw == "medium" {
			lw = "med"
		}
		switch {
		case lw == "all":
			for _, f := range rev.Findings {
				take[f.ID] = true
			}
		case slices.Contains(review.Severities, lw):
			n := 0
			for _, f := range rev.Findings {
				if f.Severity == lw {
					take[f.ID] = true
					n++
				}
			}
			if n == 0 {
				return nil, fmt.Errorf("round %d's review has no %s finding; its findings are %s", st.Round, lw, ListFindings(rev.Findings))
			}
		default:
			id := strings.ToUpper(w)
			m := findingID.FindStringSubmatch(id)
			if m == nil {
				return nil, fmt.Errorf("%q is neither a finding's ID, such as R%d-F1, nor a severity (%s), nor all", w, st.Round, strings.Join(review.Severities, ", "))
			}
			if r, _ := strconv.Atoi(m[1]); r != st.Round {
				return nil, fmt.Errorf("%s is from round %d's review; a fix takes findings from the last review, round %d's, whose findings are %s",
					id, r, st.Round, ListFindings(rev.Findings))
			}
			if !slices.ContainsFunc(rev.Findings, func(f review.Finding) bool { return f.ID == id }) {
				return nil, fmt.Errorf("round %d's review has no finding %s; its findings are %s", st.Round, id, ListFindings(rev.Findings))
			}
			take[id] = true
		}
	}
	var out []review.Finding
	for _, f := range rev.Findings {
		if take[f.ID] {
			out = append(out, f)
		}
	}
	return out, nil
}

// ListFindings names findings by their IDs and severities, as a person picks
// them: "R2-F1 [low] and R2-F2 [nit]".
func ListFindings(fs []review.Finding) string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = fmt.Sprintf("%s [%s]", f.ID, f.Severity)
	}
	switch len(names) {
	case 0:
		return "none"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// CanReopen says why `kingpin resume --fix` cannot reopen a run, or "" when
// it can: only a run that ended on a ready verdict, while its PR is not
// merged.
func CanReopen(st *run.State) string {
	switch {
	case st.Merged != nil && st.PR != nil:
		return fmt.Sprintf("run %s's PR is merged (%s), so there is nothing to reopen", st.Handle(), st.PR.URL)
	case st.Status != run.Ended:
		return fmt.Sprintf("run %s has not ended, so there is nothing to reopen: %s goes on with it, and its lead fixes what blocks", st.Handle(), ResumeCommand(st))
	case !st.Ready:
		return fmt.Sprintf("run %s ended without a ready verdict (%s): a fix reopens only a run that a review found ready to merge", st.Handle(), st.Reason)
	}
	return ""
}

// Reopen reopens a run that ended on a ready verdict, for its lead to fix
// findings of the last review that a person picked (PickFindings), though
// they rank below the gate. The caller holds the run's lock, and st is the
// run's state, with any limit the person changed. Reopen changes nothing until
// the PR is open and still at the commit that the review read, and the
// worktree is back on that commit. It then writes the run, stopped at step
// Fix, for a loop to go on with, and returns the findings.
func Reopen(ctx context.Context, dir *run.Dir, st *run.State, deps Deps, words []string) ([]review.Finding, error) {
	if why := CanReopen(st); why != "" {
		return nil, fmt.Errorf("%s", why)
	}
	picked, err := PickFindings(dir, st, words)
	if err != nil {
		return nil, err
	}
	l, err := newLoop(dir, st, deps)
	if err != nil {
		return nil, err
	}
	if err := l.reopen(ctx, picked); err != nil {
		return nil, err
	}
	return picked, nil
}

func (l *Loop) reopen(ctx context.Context, picked []review.Finding) error {
	st := l.st
	if st.PR == nil {
		return fmt.Errorf("run %s has no pull request", st.Handle())
	}
	pr, err := l.deps.GitHub.PR(ctx, st.PR.Number)
	if err != nil {
		return fmt.Errorf("reading %s: %w", st.PR.URL, err)
	}
	if !strings.EqualFold(pr.State, "open") {
		return fmt.Errorf("%s is %s, so there is nothing to fix", st.PR.URL, strings.ToLower(pr.State))
	}
	if pr.HeadRefOid != st.Reviewed {
		return fmt.Errorf("%s's head is %s, and round %d's review read %s: a fix starts from the code that review read. kingpin review %d starts a new run on the PR as it is now",
			st.PR.URL, short(pr.HeadRefOid), st.Round, short(st.Reviewed), st.PR.Number)
	}
	_, statErr := os.Stat(st.Worktree)
	made := statErr != nil
	head, err := l.deps.RestoreWorktree(ctx, st)
	if err != nil {
		return fmt.Errorf("making the worktree %s again: %w", st.Worktree, err)
	}
	porcelain, err := l.git().Status(ctx)
	if err != nil {
		return err
	}
	if head != st.Reviewed || porcelain != "" {
		why := fmt.Sprintf("the worktree %s is at %s, and round %d's review read %s", st.Worktree, short(head), st.Round, short(st.Reviewed))
		if porcelain != "" {
			why = fmt.Sprintf("the worktree %s has uncommitted changes:\n%s", st.Worktree, porcelain)
		}
		if made {
			// Not left behind on a run that stays ended: nothing would
			// remove it.
			why += "; " + RemoveWorktreeIfDone(ctx, st, l.deps)
		}
		return fmt.Errorf("%s. A fix starts clean, from the commit that review read: commit, push or remove what differs, or start a new run with kingpin review %d", why, st.PR.Number)
	}
	rev, err := l.findings(st.Round)
	if err != nil {
		return err
	}
	ids := make([]string, len(picked))
	for i, f := range picked {
		ids[i] = f.ID
	}
	l.mu.Lock()
	st.Status, st.Ended, st.Ready = run.Stopped, time.Time{}, false
	st.Reason = fmt.Sprintf("reopened to fix %s, which a person picked from round %d's review", strings.Join(ids, ", "), st.Round)
	st.Picked = ids
	st.Step, st.FixBase, st.Failing = StepFix, st.Reviewed, nil
	st.Turn, st.CleanAsked = nil, false
	st.LeadInput = l.withSet(l.fixPrompt(rev, review.Decide(rev, nil, st.Limits.BlockOn)))
	err = l.saveLocked()
	l.mu.Unlock()
	if err != nil {
		return err
	}
	l.moveTo(func(p *place) { *p = place{step: StepFix, round: st.Round} })
	l.event(harness.Event{Kind: KindReopened, Text: fmt.Sprintf("a person picked %s from round %d's review, below --block-on %s, for the lead to fix",
		ListFindings(picked), st.Round, st.Limits.BlockOn)})
	if made {
		l.info("made the worktree %s again, on origin's %s at %s", st.Worktree, st.Branch, short(head))
	}
	return nil
}

// pickedIn returns the findings of a review that a person picked to fix and
// that rank below the gate: a blocking one is fixed as any blocking one is.
func (l *Loop) pickedIn(rev *review.Reviewed) []review.Finding {
	var out []review.Finding
	for _, f := range rev.Findings {
		if slices.Contains(l.st.Picked, f.ID) && !review.Blocks(f.Severity, l.st.Limits.BlockOn) {
			out = append(out, f)
		}
	}
	return out
}
