package flow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

// CanMerge says why a person cannot merge a run's PR or branch with kingpin,
// or "" when they can: only a run that ended on a ready verdict, and only
// once.
func CanMerge(st *run.State) string {
	switch {
	case st.Merged != nil && st.PR != nil:
		return fmt.Sprintf("run %s's PR is merged: %s", st.Handle(), st.PR.URL)
	case st.Merged != nil && st.Local():
		as := ""
		if st.Merged.Commit != "" {
			as = ", as " + short(st.Merged.Commit)
		}
		return fmt.Sprintf("run %s is merged: %s went into %s%s", st.Handle(), st.Branch, st.Merged.Base, as)
	case st.Merged != nil:
		as := ""
		if st.Merged.Commit != "" {
			as = ", as " + short(st.Merged.Commit)
		}
		return fmt.Sprintf("run %s is merged: %s went into %s on origin%s", st.Handle(), st.Branch, st.Merged.Base, as)
	case st.Status != run.Ended:
		if st.NoPR() {
			return fmt.Sprintf("run %s has not ended: kingpin merges a branch only once a review finds it ready to merge", st.Handle())
		}
		return fmt.Sprintf("run %s has not ended: kingpin merges a PR only once a review finds it ready to merge", st.Handle())
	case !st.Ready:
		if st.NoPR() {
			return fmt.Sprintf("run %s ended without a ready verdict (%s): kingpin merges only a branch that a review found ready to merge", st.Handle(), st.Reason)
		}
		return fmt.Sprintf("run %s ended without a ready verdict (%s): kingpin merges only a PR that a review found ready to merge", st.Handle(), st.Reason)
	case st.PR == nil && !st.NoPR():
		return fmt.Sprintf("run %s has no pull request", st.Handle())
	case st.Reviewed == "":
		if st.Local() {
			return fmt.Sprintf("run %s does not record the commit its last review read, so kingpin cannot tell that the branch %s is still that commit", st.Handle(), st.Branch)
		}
		if st.NoPR() {
			return fmt.Sprintf("run %s does not record the commit its last review read, so kingpin cannot tell that origin's %s is still that commit", st.Handle(), st.Branch)
		}
		return fmt.Sprintf("run %s does not record the commit its last review read, so kingpin cannot tell that its PR is still that commit", st.Handle())
	}
	return ""
}

// Merge merges the PR of a run, or the branch of a run with no PR, that
// ended on a ready verdict, for a person who asked to: :merge in the view.
// The caller holds the run's lock, and st is the run's state. For a PR run it
// changes nothing until the PR is open and its head is still the commit the
// last review read, and GitHub merges only that commit; it merges by the
// person's own default method for the repository, never past the base
// branch's rules, and a ship run's branch goes with the merge. For a branch
// run kingpin makes the merge commit itself and pushes it to origin's base.
// It then records what happened in the run's events and in run.json, and
// says what it did.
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
	if l.st.Local() {
		return l.mergeLocal(ctx)
	}
	if l.st.NoPR() {
		return l.mergeBranch(ctx)
	}
	st, gh := l.st, l.deps.GitHub
	rc := ReviewCommand(st)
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
		return "", fmt.Errorf("%s's head is %s, and round %d's review read %s: kingpin merges only the code a review found ready. %s starts a new run on the PR as it is now",
			st.PR.URL, short(pr.HeadRefOid), st.Round, short(st.Reviewed), rc)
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

// BaseCheckout returns the path of the worktree that has the run's base branch
// checked out, or "" when none has it. That worktree is where :merge
// fast-forwards the base, so its files follow. A worktree in the middle of a
// rebase shows as detached and is not counted.
func BaseCheckout(ctx context.Context, st *run.State, d Deps) (string, error) {
	wts, err := d.Git(st.Repo).Worktrees(ctx)
	if err != nil {
		return "", err
	}
	for _, w := range wts {
		if w.Branch == st.Base {
			return w.Path, nil
		}
	}
	return "", nil
}

// mergeLocal merges a local run's branch into the local base branch and
// pushes nothing: it resolves the base, refuses when the reviewed commit is
// not in the repository, records a merge already there, checks the run's
// branch is still at the reviewed commit, merges with merge-tree and
// commit-tree, then moves the base in the worktree that has it checked out
// with merge --ff-only, or with branch -f and update-ref when no worktree has
// it, and deletes a ship run's branch. A refusal moves no branch.
func (l *Loop) mergeLocal(ctx context.Context) (string, error) {
	st := l.st
	rc := ReviewCommand(st)
	g := l.deps.Git(st.Repo)
	ref := l.baseRef()
	base, err := g.Resolve(ctx, ref)
	if err != nil {
		return "", fmt.Errorf("%s names no commit: %v", ref, err)
	}
	if base == "" {
		return "", fmt.Errorf("%s names no commit", ref)
	}
	if _, err := g.Resolve(ctx, st.Reviewed); err != nil {
		return "", fmt.Errorf("%s, the commit round %d's review read, is not in this repository, and kingpin merges only that commit: the run cannot be merged. kingpin ship starts a new run",
			short(st.Reviewed), st.Round)
	}
	// A merge cut short after the base moved may already have deleted the
	// branch, so check that the base holds the reviewed commit before the
	// branch.
	in, err := g.IsAncestor(ctx, st.Reviewed, ref)
	if err != nil {
		return "", err
	}
	if in {
		return l.recordLocalFound(ctx, g)
	}
	at, err := g.Resolve(ctx, "refs/heads/"+st.Branch)
	if err != nil || at == "" {
		return "", fmt.Errorf("the branch %s is gone, and %s does not hold %s, the commit round %d's review read: kingpin merges only the code a review found ready. git branch %s %s puts it back",
			st.Branch, st.Base, short(st.Reviewed), st.Round, st.Branch, st.Reviewed)
	}
	if at != st.Reviewed {
		return "", fmt.Errorf("the branch %s is at %s, and round %d's review read %s: kingpin merges only the code a review found ready. Keep what differs on a branch of its own, then %s, or %s starts a new run on the branch as it is now",
			st.Branch, short(at), st.Round, short(st.Reviewed), localBranchBack(ctx, g, st), rc)
	}
	tree, clean, err := g.MergeTree(ctx, base, st.Reviewed)
	if err != nil {
		return "", err
	}
	if !clean {
		return "", fmt.Errorf("%s conflicts with %s at %s, so kingpin cannot merge it: :fix reopens the run, the lead merges %s in, and a review of the merge follows",
			st.Branch, st.Base, short(base), st.Base)
	}
	msg := fmt.Sprintf("Merge branch '%s' into %s", st.Branch, st.Base)
	if t := st.Headline(); t != "" {
		msg += "\n\n" + t
	}
	commit, err := g.CommitTree(ctx, tree, msg, base, st.Reviewed)
	if err != nil {
		return "", fmt.Errorf("creating the merge commit of %s into %s: %w", st.Branch, st.Base, err)
	}
	l.crash("merge:commit")
	checkout, err := BaseCheckout(ctx, st, l.deps)
	if err != nil {
		return "", fmt.Errorf("listing the worktrees to move %s: %v. kingpin moved no branch, and :merge again merges", st.Base, err)
	}
	if checkout != "" {
		now, err := g.Resolve(ctx, ref)
		if err != nil {
			return "", fmt.Errorf("%s names no commit: %v", ref, err)
		}
		if now != base {
			return "", fmt.Errorf("%s moved from %s to %s while kingpin made the merge commit: kingpin moved no branch, and :merge again merges onto it",
				st.Base, short(base), short(now))
		}
		if err := l.deps.Git(checkout).MergeFFOnly(ctx, commit); err != nil {
			return "", fmt.Errorf("fast-forwarding %s in %s to the merge commit %s failed: %v. kingpin moved no branch: settle what git names in %s, and :merge again merges",
				st.Base, checkout, short(commit), err, checkout)
		}
	} else {
		if err := g.ForceBranch(ctx, st.Base, ref); err != nil {
			if p := git.WorktreeInUse(err); p != "" {
				return "", fmt.Errorf("%s is in use in the worktree %s, as during a rebase or a bisect there, so kingpin cannot move it: finish or abort what is under way there, and :merge again merges. kingpin moved no branch",
					st.Base, p)
			}
			return "", fmt.Errorf("checking that no worktree uses %s failed: %v. kingpin moved no branch", st.Base, err)
		}
		if err := g.UpdateRef(ctx, ref, commit, base); err != nil {
			return "", fmt.Errorf("moving %s to the merge commit %s failed: %v. kingpin moved no branch: %s may have moved since kingpin read it, and :merge again merges onto it",
				st.Base, short(commit), err, st.Base)
		}
	}
	l.crash("merge:moved")
	var delErr error
	if st.Kind == run.KindShip {
		delErr = l.deps.DeleteBranch(ctx, st.Repo, st.Branch, st.Reviewed)
	}
	l.crash("merge:deleted")
	what := fmt.Sprintf("%s into %s by merge, as %s", st.Branch, st.Base, short(commit))
	said := "Merged " + what + "."
	warn := ""
	if delErr != nil {
		warn = fmt.Sprintf("deleting the branch %s after the merge failed: %v", st.Branch, delErr)
		said += fmt.Sprintf(" Deleting the branch %s then failed: %v; %s.", st.Branch, delErr, branchDeleteHint(ctx, g, st.Branch))
	}
	return l.recordMerged(mergedRun{
		m:        &run.Merge{At: time.Now(), Base: st.Base, Method: "merge", Commit: commit},
		what:     what,
		event:    "a person merged " + what,
		said:     said,
		warn:     warn,
		saveName: fmt.Sprintf("%s into %s", st.Branch, st.Base),
	})
}

// branchDeleteHint says how to delete branch: when a worktree has it checked
// out, git branch -D refuses, so the hint gives git worktree remove --force
// first; when the primary checkout has it, removing the primary checkout is
// not an option, so the hint says to check out another branch there. It gives
// the plain git branch -D when no worktree has the branch or listing the
// worktrees fails.
func branchDeleteHint(ctx context.Context, g Git, branch string) string {
	wts, err := g.Worktrees(ctx)
	if err != nil {
		return "git branch -D " + branch + " deletes it"
	}
	for i, w := range wts {
		if w.Branch == branch && i == 0 {
			return fmt.Sprintf("%s has it checked out: check out another branch there, then git branch -D %s deletes it", w.Path, branch)
		}
	}
	for _, w := range wts {
		if w.Branch == branch {
			return fmt.Sprintf("the worktree %s has it checked out: git worktree remove --force %s && git branch -D %s deletes both, and every file in %s that is not committed", w.Path, w.Path, branch, w.Path)
		}
	}
	return "git branch -D " + branch + " deletes it"
}

// recordLocalFound records a local run whose reviewed commit the local base
// already holds, with no method or commit, and says how to delete the run's
// branch when it is still there, in a review run too.
func (l *Loop) recordLocalFound(ctx context.Context, g Git) (string, error) {
	st := l.st
	what := fmt.Sprintf("%s into %s", st.Branch, st.Base)
	said := fmt.Sprintf("%s was already merged into %s: the run records it.", st.Branch, st.Base)
	if at, err := g.Resolve(ctx, "refs/heads/"+st.Branch); err == nil && at != "" {
		said += fmt.Sprintf(" The branch %s is still there: %s.", st.Branch, branchDeleteHint(ctx, g, st.Branch))
	}
	return l.recordMerged(mergedRun{
		m:        &run.Merge{At: time.Now(), Base: st.Base},
		what:     what,
		event:    "found merged: " + what,
		said:     said,
		saveName: fmt.Sprintf("%s into %s", st.Branch, st.Base),
	})
}

// mergeBranch merges the branch of a run with no pull request: it fetches
// origin's base, checks that it is not merged already, that origin's branch
// is the reviewed commit, and that the reviewed commit merges cleanly, then
// makes a merge commit whose parents are the fetched base and the reviewed
// commit, pushes it without force, deletes a ship run's branch with a lease,
// and records the merge by method merge. A refusal changes nothing.
func (l *Loop) mergeBranch(ctx context.Context) (string, error) {
	st := l.st
	rc := ReviewCommand(st)
	g := l.deps.Git(st.Repo)
	if err := g.Fetch(ctx, st.Base); err != nil {
		return "", fmt.Errorf("fetching %s to merge %s into it: %w", st.Base, st.Branch, err)
	}
	base, err := g.Resolve(ctx, l.baseRef())
	if err != nil {
		return "", fmt.Errorf("%s names no commit after a fetch: %v", l.baseRef(), err)
	}
	if base == "" {
		return "", fmt.Errorf("%s names no commit after a fetch", l.baseRef())
	}
	// A merge cut short after its push may already have deleted the branch,
	// so check that the base holds the reviewed commit before the branch.
	if _, err := g.Resolve(ctx, st.Reviewed); err == nil {
		in, err := g.IsAncestor(ctx, st.Reviewed, l.baseRef())
		if err != nil {
			return "", err
		}
		if in {
			return l.recordBranchFound(ctx, g)
		}
	}
	at, err := g.RemoteSHA(ctx, st.Branch)
	if err != nil {
		return "", err
	}
	switch {
	case at == "":
		return "", fmt.Errorf("origin has no branch %s, and origin's %s does not hold %s, the commit round %d's review read: kingpin merges only the code a review found ready", st.Branch, st.Base, short(st.Reviewed), st.Round)
	case at != st.Reviewed:
		return "", fmt.Errorf("origin's %s is at %s, and round %d's review read %s: kingpin merges only the code a review found ready. git push --force-with-lease=refs/heads/%s:%s origin %s:refs/heads/%s puts it back, or %s starts a new run on the branch as it is now",
			st.Branch, short(at), st.Round, short(st.Reviewed), st.Branch, at, st.Reviewed, st.Branch, rc)
	}
	if _, err := g.Resolve(ctx, st.Reviewed); err != nil {
		if err := g.Fetch(ctx, st.Branch); err != nil {
			return "", fmt.Errorf("fetching origin's %s to merge it: %w", st.Branch, err)
		}
		if _, err := g.Resolve(ctx, st.Reviewed); err != nil {
			return "", fmt.Errorf("resolving %s, the commit round %d's review read, after fetching origin's %s: %w", short(st.Reviewed), st.Round, st.Branch, err)
		}
	}
	tree, clean, err := g.MergeTree(ctx, base, st.Reviewed)
	if err != nil {
		return "", err
	}
	if !clean {
		return "", fmt.Errorf("%s conflicts with %s at %s on origin, so kingpin cannot merge it: :fix reopens the run, the lead merges %s in, and a review of the merge follows", st.Branch, st.Base, short(base), st.Base)
	}
	msg := fmt.Sprintf("Merge branch '%s' into %s", st.Branch, st.Base)
	if t := st.Headline(); t != "" {
		msg += "\n\n" + t
	}
	commit, err := g.CommitTree(ctx, tree, msg, base, st.Reviewed)
	if err != nil {
		return "", fmt.Errorf("creating the merge commit of %s into %s: %w", st.Branch, st.Base, err)
	}
	l.crash("merge:commit")
	if err := g.PushCommit(ctx, commit, st.Base); err != nil {
		return "", fmt.Errorf("pushing the merge commit %s to origin's %s failed: %v. kingpin changed nothing: origin's %s may have moved since kingpin fetched it, and :merge again merges onto it", short(commit), st.Base, err, st.Base)
	}
	l.crash("merge:pushed")
	var delErr error
	if st.Kind == run.KindShip {
		delErr = g.DeleteRemoteBranch(ctx, st.Branch, st.Reviewed)
	}
	l.crash("merge:deleted")
	what := fmt.Sprintf("%s into %s by merge, as %s", st.Branch, st.Base, short(commit))
	said := "Merged " + what + "."
	warn := ""
	if delErr != nil {
		warn = fmt.Sprintf("deleting origin's %s after the merge failed: %v", st.Branch, delErr)
		said += fmt.Sprintf(" Deleting origin's %s then failed: %v; git push origin --delete %s deletes it.", st.Branch, delErr, st.Branch)
	}
	return l.recordMerged(mergedRun{
		m:        &run.Merge{At: time.Now(), Base: st.Base, Method: "merge", Commit: commit},
		what:     what,
		event:    "a person merged " + what,
		said:     said,
		warn:     warn,
		saveName: fmt.Sprintf("%s into %s", st.Branch, st.Base),
	})
}

// recordBranchFound records a branch run whose reviewed commit origin's base
// already holds, with no method or commit, and says whether a ship run's
// branch is still on origin.
func (l *Loop) recordBranchFound(ctx context.Context, g Git) (string, error) {
	st := l.st
	what := fmt.Sprintf("%s into %s", st.Branch, st.Base)
	said := fmt.Sprintf("%s was already merged into %s on origin: the run records it.", st.Branch, st.Base)
	if st.Kind == run.KindShip {
		if at, err := g.RemoteSHA(ctx, st.Branch); err == nil && at != "" {
			said += fmt.Sprintf(" origin still has %s: git push origin --delete %s deletes it.", st.Branch, st.Branch)
		}
	}
	return l.recordMerged(mergedRun{
		m:        &run.Merge{At: time.Now(), Base: st.Base},
		what:     what,
		event:    "found merged on origin: " + what,
		said:     said,
		saveName: fmt.Sprintf("%s into %s", st.Branch, st.Base),
	})
}

// mergedRun is a merge to record in run.json and the run's events.
type mergedRun struct {
	m        *run.Merge
	what     string
	event    string
	said     string
	warn     string
	saveName string
}

// recordMerged records a merge in the run: Merged and the reason in
// run.json, and an event in the round of the ready review.
func (l *Loop) recordMerged(r mergedRun) (string, error) {
	st := l.st
	l.mu.Lock()
	st.Merged, st.Reason = r.m, "merged: "+r.what
	err := l.saveLocked()
	l.mu.Unlock()
	if err != nil {
		return "", fmt.Errorf("%s is merged, and recording it in run.json failed: %w", r.saveName, err)
	}
	l.moveTo(func(p *place) { *p = place{step: st.Step, round: st.Round} })
	l.event(harness.Event{Kind: KindMerged, Text: r.event})
	if r.warn != "" {
		l.warn("%s", r.warn)
	}
	return r.said, nil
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
	r := mergedRun{m: m, what: what, saveName: st.PR.URL}
	if method == "" {
		r.event = "found merged on GitHub: " + what
		r.said = fmt.Sprintf("%s was already merged into %s: the run records it.", st.PR.URL, m.Base)
	} else {
		r.event = "a person merged " + what
		r.said = "Merged " + what + "."
	}
	if ghErr != nil {
		r.warn = fmt.Sprintf("gh failed after GitHub merged %s: %v", st.PR.URL, ghErr)
		r.said += fmt.Sprintf(" gh then failed: %v.", ghErr)
	}
	return l.recordMerged(r)
}

// MergeByHand returns the one line that merges a branch run by hand in the
// primary checkout, with the commit the review read. A local run merges its
// local base branch with no fetch or push.
func MergeByHand(st *run.State) string {
	if st.Local() {
		return fmt.Sprintf("git checkout %s && git merge --no-ff %s", st.Base, st.Reviewed)
	}
	return fmt.Sprintf("git fetch origin %s && git checkout %s && git merge --ff-only origin/%s && git merge --no-ff %s && git push origin %s",
		st.Base, st.Base, st.Base, st.Reviewed, st.Base)
}
