package flow

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// RejectedFinding is a finding the lead rejected in a fix that made no
// commit, with the lead's reason.
type RejectedFinding struct {
	Finding review.Finding
	Reason  string
}

// CanDismiss says why a person cannot dismiss findings of a run, or "" when
// they can: only after a fix of a review's findings that made no commit
// stopped the run, before any later turn of the lead: `run.json`'s `turns`
// still equals the fix's turn that `rejected` records. The caller holds the
// run's lock, so no loop runs it.
func CanDismiss(st *run.State) string {
	if st.Status == run.Ended {
		return fmt.Sprintf("run %s has ended (%s): --dismiss accepts the lead's rejections only after a fix of a review's findings that made no commit stopped the run", st.Handle(), st.Reason)
	}
	if st.Rejected == nil || st.Step != StepFix || st.Rejected.Round != st.Round {
		return fmt.Sprintf("run %s did not stop on a fix of a review's findings that made no commit, so there is no rejection to accept: %s goes on with it", st.Handle(), ResumeCommand(st, "--run", st.Handle()))
	}
	if st.Turns != st.Rejected.Turn || st.Turn != nil || st.Waiting != nil || st.Task != nil {
		return fmt.Sprintf("the lead has worked on run %s since its fix made no commit, so its rejections are no longer its last word: %s goes on with it", st.Handle(), ResumeCommand(st, "--run", st.Handle()))
	}
	return ""
}

// PickDismissed resolves a person's list of findings to dismiss: finding
// IDs, such as R2-F1, or all, which takes every finding the lead rejected in
// the fix that stopped the run. It refuses an empty list, and any word that
// is not such a finding: a check or the request the fix also rejected, a
// finding the lead did not reject, or a severity. Case does not matter. The
// findings come back in the review's order, each once, with the lead's
// reasons.
func PickDismissed(dir *run.Dir, st *run.State, words []string) ([]RejectedFinding, error) {
	if why := CanDismiss(st); why != "" {
		return nil, fmt.Errorf("%s", why)
	}
	round := st.Rejected.Round
	rev, err := readFindings(dir, round)
	if err != nil {
		return nil, fmt.Errorf("reading round %d's review from the run directory: %w", round, err)
	}
	reasons := map[string]string{}
	var allItems []string
	for _, it := range st.Rejected.Items {
		allItems = append(allItems, it.Item)
		if _, ok := reasons[it.Item]; !ok {
			reasons[it.Item] = it.Reason
		}
	}
	var rejected []RejectedFinding
	rejectedIDs := map[string]bool{}
	for _, f := range rev.Findings {
		if r, ok := reasons[f.ID]; ok {
			rejected = append(rejected, RejectedFinding{Finding: f, Reason: r})
			rejectedIDs[f.ID] = true
		}
	}
	if len(rejected) == 0 {
		return nil, fmt.Errorf("the lead's fix rejected no finding of round %d's review, only %s: there is nothing to dismiss", round, strings.Join(allItems, ", "))
	}
	rejectedFindings := make([]review.Finding, len(rejected))
	for i, rf := range rejected {
		rejectedFindings[i] = rf.Finding
	}
	if len(words) == 0 {
		return nil, fmt.Errorf("--dismiss takes the findings to dismiss: IDs such as %s, or all; the lead rejected %s", rejected[0].Finding.ID, ListFindings(rejectedFindings))
	}
	inReview := map[string]bool{}
	for _, f := range rev.Findings {
		inReview[f.ID] = true
	}
	take := map[string]bool{}
	for _, w := range words {
		if strings.EqualFold(w, "all") {
			for id := range rejectedIDs {
				take[id] = true
			}
			continue
		}
		id := strings.ToUpper(w)
		if !rejectedIDs[id] {
			if inReview[id] {
				return nil, fmt.Errorf("the lead did not reject %s in the fix that stopped the run; the findings it rejected are %s", id, ListFindings(rejectedFindings))
			}
			return nil, fmt.Errorf("%q is not a finding the lead rejected in the fix that stopped the run; the findings it rejected are %s, or all takes them all", w, ListFindings(rejectedFindings))
		}
		take[id] = true
	}
	var out []RejectedFinding
	for _, rf := range rejected {
		if take[rf.Finding.ID] {
			out = append(out, rf)
		}
	}
	return out, nil
}

// Dismiss rules for the lead on findings it rejected in a fix of a review's
// findings that made no commit (PickDismissed): kingpin records each
// dismissal on the finding in the round's findings.json, with the time and
// the lead's reason, and a dismissed finding does not block. Dismiss then
// sends the run back to the round's review step, which reads the findings
// again, posts a comment that lists the dismissed findings with the lead's
// reasons, and decides what follows: the run ends ready when nothing else
// blocks, and the lead gets what is left otherwise. A dismissal starts no
// round and no review. The caller holds the run's lock. Dismiss changes
// nothing when it refuses; otherwise it writes findings.json, then the run,
// stopped at step review, for a loop to go on with.
func Dismiss(dir *run.Dir, st *run.State, deps Deps, words []string) ([]RejectedFinding, error) {
	picked, err := PickDismissed(dir, st, words)
	if err != nil {
		return nil, err
	}
	l, err := newLoop(dir, st, deps)
	if err != nil {
		return nil, err
	}
	round := st.Rejected.Round
	rev, err := readFindings(dir, round)
	if err != nil {
		return nil, fmt.Errorf("reading round %d's review from the run directory: %w", round, err)
	}
	reasonOf := map[string]string{}
	for _, rf := range picked {
		reasonOf[rf.Finding.ID] = rf.Reason
	}
	now := time.Now()
	for i := range rev.Findings {
		if reason, ok := reasonOf[rev.Findings[i].ID]; ok {
			rev.Findings[i].Dismissed = &review.Dismissal{At: now, Reason: reason}
		}
	}
	if err := dir.WriteJSON(filepath.Join(dir.RoundDir(round), "findings.json"), rev); err != nil {
		return nil, err
	}
	ids := make([]string, len(picked))
	found := make([]review.Finding, len(picked))
	for i, rf := range picked {
		ids[i] = rf.Finding.ID
		found[i] = rf.Finding
	}
	l.mu.Lock()
	st.Dismissal = &run.Dismissal{Round: round, Turn: st.Rejected.Turn, Findings: ids}
	st.Rejected = nil
	st.Step = StepReview
	st.LeadInput, st.FixBase, st.Failing, st.CleanAsked = "", "", nil, false
	st.Reason = fmt.Sprintf("a person dismissed %s; the review step reads round %d's findings again", ListFindings(found), round)
	err = l.saveLocked()
	l.mu.Unlock()
	if err != nil {
		return nil, err
	}
	l.moveTo(func(p *place) { *p = place{step: StepReview, round: round} })
	l.event(harness.Event{Kind: KindDismissed, Text: fmt.Sprintf("a person dismissed %s, which the lead rejected in its fix of round %d's findings", ListFindings(found), round)})
	return picked, nil
}

// inheritDismissals applies a person's dismissal in a review after a reopen:
// a finding that re-lists a finding a person dismissed carries that
// dismissal, the time and the lead's reason, with Of naming the dismissed
// finding, and does not block. The reopen rule would let a re-listed finding
// block even on older code; a person has ruled on this one. An earlier
// review that cannot be read is skipped, with a warning.
func (l *Loop) inheritDismissals(rev *review.Reviewed, round int) {
	reviews := map[int]*review.Reviewed{}
	for i := range rev.Findings {
		f := &rev.Findings[i]
		if f.Previous == "" {
			continue
		}
		id := strings.ToUpper(f.Previous)
		m := findingID.FindStringSubmatch(id)
		if m == nil {
			continue
		}
		r, err := strconv.Atoi(m[1])
		if err != nil || r < 1 || r >= round {
			continue
		}
		prev, cached := reviews[r]
		if !cached {
			prev, err = readFindings(l.Dir, r)
			if err != nil {
				reviews[r] = nil
				l.warn("review round %d: reading round %d's review to check %s's previous %s: %v", round, r, f.ID, f.Previous, err)
				continue
			}
			reviews[r] = prev
		}
		if prev == nil {
			continue
		}
		for _, pf := range prev.Findings {
			if pf.ID == id && pf.Dismissed != nil {
				d := pf.Dismissed
				f.Dismissed = &review.Dismissal{At: d.At, Reason: d.Reason, Of: id}
				break
			}
		}
	}
}

// dismissalBody is the comment for a person's dismissal: the findings they
// dismissed, with the lead's reasons, and the round's verdict now.
func (l *Loop) dismissalBody(rev *review.Reviewed, d *run.Dismissal, v review.Verdict, checks []review.CheckRun) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n## kingpin: a person dismissed findings of round %d's review\n\n"+
		"The lead rejected these findings in its fix, which made no commit, and a person ruled for the lead: they do not block.\n\n"+
		"| Finding | The lead's reason |\n|---|---|\n",
		review.Marker(l.st.ID, d.Round, fmt.Sprintf("dismissed-t%d", d.Turn)), d.Round)
	for _, f := range rev.Findings {
		if f.Dismissed == nil {
			continue
		}
		fmt.Fprintf(&b, "| %s [%s] `%s`: %s | %s |\n", f.ID, f.Severity, f.Where(), cellText(f.What), cellText(f.Dismissed.Reason))
	}
	fmt.Fprintf(&b, "\nRound %d's verdict: %s. Checks on `%s`: %s.\n", d.Round, v.Label(), short(l.st.Reviewed), checksSummary(checks))
	if v.Conflict != "" {
		if l.st.NoPR() {
			fmt.Fprintf(&b, "\nThe branch conflicts with %s at `%s`.\n", l.st.Base, short(v.Conflict))
		} else {
			fmt.Fprintf(&b, "\nThe pull request conflicts with %s at `%s`.\n", l.st.Base, short(v.Conflict))
		}
	}
	return b.String()
}
