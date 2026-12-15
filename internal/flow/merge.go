package flow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pinpredict/kingpin/internal/github"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/run"
)

// CanMerge says why a person cannot merge a run's PR with kingpin, or ""
// when they can: only the PR of a run that ended on a ready verdict, and
// only once.
func CanMerge(st *run.State) string {
	switch {
	case st.Merged != nil && st.PR != nil:
		return fmt.Sprintf("run %s's PR is merged: %s", st.Handle(), st.PR.URL)
	case st.Status != run.Ended:
		return fmt.Sprintf("run %s has not ended: kingpin merges a PR only once a review finds it ready to merge", st.Handle())
	case !st.Ready:
		return fmt.Sprintf("run %s ended without a ready verdict (%s): kingpin merges only a PR that a review found ready to merge", st.Handle(), st.Reason)
	case st.PR == nil:
		return fmt.Sprintf("run %s has no pull request", st.Handle())
	case st.Reviewed == "":
		return fmt.Sprintf("run %s does not record the commit its last review read, so kingpin cannot tell that its PR is still that commit", st.Handle())
	}
	return ""
}

// Merge merges the PR of a run that ended on a ready verdict, for a person
// who asked to: :merge in the view. The caller holds the run's lock, and st
// is the run's state. Merge changes nothing until the PR is open and its
// head is still the commit the last review read, and GitHub merges only
// that commit. It merges by the person's own default method for the
// repository, never past the base branch's rules, and a ship run's branch
// goes with the merge. It then reads the PR back, and records what GitHub
// did in the run's events and in run.json: a PR that someone already merged
// is recorded as it is. It says what it did.
func Merge(ctx context.Context, dir *run.Dir, st *run.State, deps Deps) (string, error) {
	if why := CanMerge(st); why != "" {
		return "", errors.New(why)
	}
	l, err := newLoop(dir, st, deps)
	if err != nil {
		return "", err
	}
	return l.merge(ctx)
}

func (l *Loop) merge(ctx context.Context) (string, error) {
	st, gh := l.st, l.deps.GitHub
	pr, err := gh.PR(ctx, st.PR.Number)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", st.PR.URL, err)
	}
	switch {
	case strings.EqualFold(pr.State, "merged"):
		return l.recordMerge(pr, "", nil)
	case !strings.EqualFold(pr.State, "open"):
		return "", fmt.Errorf("%s is %s, so there is nothing to merge", st.PR.URL, strings.ToLower(pr.State))
	case pr.HeadRefOid != st.Reviewed:
		return "", fmt.Errorf("%s's head is %s, and round %d's review read %s: kingpin merges only the code a review found ready. kingpin review %d starts a new run on the PR as it is now",
			st.PR.URL, short(pr.HeadRefOid), st.Round, short(st.Reviewed), st.PR.Number)
	case strings.EqualFold(pr.Mergeable, github.Conflicting):
		return "", fmt.Errorf("%s conflicts with %s, so GitHub cannot merge it: :fix reopens the run, the lead merges %s in, and a review of the merge follows",
			st.PR.URL, st.Base, st.Base)
	}
	method, err := gh.MergeMethod(ctx)
	if err != nil {
		return "", fmt.Errorf("reading how to merge a PR in %s: %w", st.Slug, err)
	}
	// A review run's branch is the PR's, and was there before the run, so
	// it stays, as it does at the run's end.
	mergeErr := gh.Merge(ctx, pr.Number, method, st.Reviewed, st.Kind == run.KindShip)
	// gh can fail after GitHub merged, deleting the branch, and succeed
	// without a merge, under a merge queue: what GitHub did is the PR's
	// state.
	after, err := gh.PR(ctx, pr.Number)
	switch {
	case err == nil && strings.EqualFold(after.State, "merged"):
		return l.recordMerge(after, method, mergeErr)
	case mergeErr != nil:
		return "", fmt.Errorf("merging %s: %w", st.PR.URL, mergeErr)
	case err != nil:
		return "", fmt.Errorf("gh merged %s, and reading it back failed: %w. :merge again records the merge", st.PR.URL, err)
	}
	l.moveTo(func(p *place) { *p = place{step: st.Step, round: st.Round} })
	l.info("asked GitHub to merge %s by %s; it is still open, so a merge queue or auto-merge holds it", st.PR.URL, method)
	return fmt.Sprintf("GitHub has not merged %s: it is still open, so the base branch's merge queue or auto-merge holds it. :merge again records the merge once it lands.", st.PR.URL), nil
}

// recordMerge records a merged PR in the run: Merged and the reason in
// run.json, and an event in the round of the ready review. method is how
// kingpin merged it, or "" when the PR was merged before. ghErr is gh's
// failure after the merge, such as deleting the branch.
func (l *Loop) recordMerge(pr github.PR, method string, ghErr error) (string, error) {
	st := l.st
	m := &run.Merge{At: time.Now(), Base: pr.BaseRefName, Method: method}
	if pr.MergeCommit != nil {
		m.Commit = pr.MergeCommit.Oid
	}
	what := fmt.Sprintf("%s into %s", st.PR.URL, m.Base)
	if method != "" {
		what += " by " + method
	}
	if m.Commit != "" {
		what += ", as " + short(m.Commit)
	}
	l.mu.Lock()
	st.Merged, st.Reason = m, "merged: "+what
	err := l.saveLocked()
	l.mu.Unlock()
	if err != nil {
		return "", fmt.Errorf("%s is merged, and recording it in run.json failed: %w", st.PR.URL, err)
	}
	l.moveTo(func(p *place) { *p = place{step: st.Step, round: st.Round} })
	said := fmt.Sprintf("Merged %s.", what)
	if method == "" {
		l.event(harness.Event{Kind: KindMerged, Text: "found merged on GitHub: " + what})
		said = fmt.Sprintf("%s was already merged into %s: the run records it.", st.PR.URL, m.Base)
	} else {
		l.event(harness.Event{Kind: KindMerged, Text: "a person merged " + what})
	}
	if ghErr != nil {
		l.warn("gh failed after GitHub merged %s: %v", st.PR.URL, ghErr)
		said += fmt.Sprintf(" gh then failed: %v.", ghErr)
	}
	return said, nil
}
