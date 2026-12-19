package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/status"
)

// The items of a fix that are neither a finding nor a check: what a person
// asked for after a ready verdict, and the pull request's conflict with its
// base branch. The lead's fixed status answers for each one by this name.
const (
	ItemRequest  = "request"
	ItemConflict = "conflict"
)

// conflict reads whether the run's pull request conflicts with its base
// branch. GitHub works that out in the background after a push to either
// branch, and answers UNKNOWN meanwhile, so conflict asks again every
// settlePoll, waiting with wait, for at most --checks-settle; then it goes on
// as though the pull request merged cleanly, and warns. It does the same
// while the pull request's head is not yet the pushed commit, whose answer
// GitHub may not have yet. A conflict needs the base branch merged in, so
// conflict fetches it and returns the commit origin has it at: the commit the
// fix must bring into the branch's history. GitHub's own baseRefOid cannot
// name it: on 2026-12-15 a PR conflicted with main at 344232cb3,
// and its baseRefOid was 85de2b6c5, a commit of main from hours before. It
// returns "" when the pull request merges cleanly. In a run with no pull
// request, merge-tree on the primary checkout decides, with no wait, and a
// conflict returns the base commit for the lead to merge in; in a local run it
// runs against the local base branch, with no fetch.
func (l *Loop) conflict(ctx context.Context, wait func(context.Context, time.Duration) error) (string, error) {
	if l.st.NoPR() {
		return l.branchConflict(ctx)
	}
	settle := l.st.Limits.ChecksSettle.D()
	deadline := time.Now().Add(settle)
	for {
		pr, err := l.deps.GitHub.PR(ctx, l.st.PR.Number)
		if err != nil {
			return "", stopf("reading %s: %v", l.prURL(), err)
		}
		head := l.st.Pushed == "" || pr.HeadRefOid == l.st.Pushed
		switch {
		case head && strings.EqualFold(pr.Mergeable, github.Conflicting):
			return l.fetchBase(ctx)
		case head && !strings.EqualFold(pr.Mergeable, github.Unknown):
			return "", nil
		case !time.Now().Before(deadline):
			l.warn("GitHub has not said whether %s merges cleanly into %s after %s: going on as though it does", l.prURL(), l.st.Base, settle)
			return "", nil
		}
		if err := wait(ctx, min(settlePoll, time.Until(deadline))); err != nil {
			return "", err
		}
	}
}

// fetchBase fetches the base branch from origin, into the refs the worktree
// shares with the primary checkout, and returns the commit it is at.
func (l *Loop) fetchBase(ctx context.Context) (string, error) {
	g := l.deps.Git(l.st.Repo)
	if err := g.Fetch(ctx, l.st.Base); err != nil {
		return "", stopf("%s conflicts with %s, and fetching %s for the lead to merge in failed: %v", l.prURL(), l.st.Base, l.st.Base, err)
	}
	sha, err := g.Resolve(ctx, l.baseRef())
	if err != nil || sha == "" {
		return "", stopf("%s conflicts with %s, and %s names no commit after a fetch: %v", l.prURL(), l.st.Base, l.baseRef(), err)
	}
	return sha, nil
}

// sleepFor waits for d, or until ctx is done: the wait of a reopen, which
// runs with no loop, so no inbox to read meanwhile.
func sleepFor(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// conflictNote is the event text of a pull request found to conflict with its
// base branch.
func (l *Loop) conflictNote(base string) string {
	return fmt.Sprintf("%s conflicts with %s at %s: the lead merges %s in", l.prURL(), l.st.Base, short(base), l.baseRef())
}

// conflictBlock tells the lead how to resolve the conflict: merge, never
// rebase, because kingpin pushes without --force and a rewritten history
// would not push; in a local run it asks the lead not to rewrite a commit
// kingpin has published.
func (l *Loop) conflictBlock() string {
	base := l.st.Base
	first := fmt.Sprintf("%s conflicts with its base branch, %s, which is now at %s: GitHub\n"+
		"cannot merge it, and runs none of its pull_request checks, until it merges\n"+
		"cleanly. kingpin has fetched %s. ", l.prURL(), base, short(l.st.Conflict), l.baseRef())
	if l.st.Local() {
		first = fmt.Sprintf("The branch %s conflicts with its base branch, %s, which is now at %s: kingpin\n"+
			"cannot merge it until it merges cleanly. ", l.prURL(), base, short(l.st.Conflict))
	} else if l.st.NoPR() {
		first = fmt.Sprintf("The branch %s conflicts with its base branch, %s, which is now at %s: kingpin\n"+
			"cannot merge it until it merges cleanly. kingpin has fetched %s. ", l.prURL(), base, short(l.st.Conflict), l.baseRef())
	}
	rewrite := "Do not rebase,\nand do not rewrite a commit that is already pushed: kingpin pushes without\n--force, so rewritten history does not push. "
	if l.st.Local() {
		rewrite = "Do not rebase, and do not rewrite a commit that kingpin has published:\nthe reviews read those commits. "
	}
	return first + fmt.Sprintf("Merge it in with `git merge %s`,\n"+
		"resolve every conflict so that the changes on both sides still hold, run the\n"+
		"tests that cover the files you resolved, and commit the merge. "+rewrite+
		"Answer for it as the item\n"+
		"`%s`, with the merge commit. If the conflict needs a decision that is not\n"+
		"yours, end with `questions`.",
		l.baseRef(), ItemConflict)
}

// requestBlock is what a person asked the lead to do after a ready verdict.
func (l *Loop) requestBlock() string {
	return fmt.Sprintf("Round %d's verdict was ready to merge, and a person then reopened the run and\n"+
		"asked you for this:\n\n%s\n\n"+
		"Do what it asks, with the change it needs, as the person decided it. If it is\n"+
		"wrong or cannot be done, reject it with your reason and the evidence. Answer\n"+
		"for it as the item `%s`.",
		l.st.Request.Round, review.Quote(l.st.Request.Text), ItemRequest)
}

// requestNow reports whether the run's request is for the fix of the current
// round: the fix of the ready review it was made after.
func (l *Loop) requestNow() bool {
	return l.st.Request != nil && l.st.Request.Round == l.st.Round
}

// checkConflict checks the entry for the conflict in a fixed status: it has
// a commit, and the branch's history now holds the base branch's commit the
// pull request conflicted with. A rejection leaves the pull request unable to
// merge, so a person settles it, through the lead's questions.
func (l *Loop) checkConflict(ctx context.Context, fs status.FixedStatus, items []string) []string {
	if !slices.Contains(items, ItemConflict) {
		return nil
	}
	i := slices.IndexFunc(fs.Fixes, func(f status.Fix) bool { return f.Item == ItemConflict })
	switch {
	case i < 0:
		return nil // CheckFixed reports the missing entry
	case fs.Fixes[i].Commit == "":
		subject := "the pull request"
		if l.st.NoPR() {
			subject = "the branch"
		}
		return []string{fmt.Sprintf("fixes: %q has no commit: %s cannot merge while it conflicts with %s. "+
			"Merge %s in and name the merge commit, or end with questions if a person must settle the conflict", ItemConflict, subject, l.st.Base, l.baseRef())}
	}
	in, err := l.git().IsAncestor(ctx, l.st.Conflict, "HEAD")
	if err != nil || !in {
		subject := "the pull request"
		if l.st.NoPR() {
			subject = "the branch"
		}
		hint := fmt.Sprintf(" (`git fetch origin %s` first, if git does not know the commit)", l.st.Base)
		if l.st.Local() {
			hint = ""
		}
		return []string{fmt.Sprintf("fixes: %q: HEAD's history does not hold %s, the commit of %s that %s conflicts with: "+
			"run `git merge %s`%s, resolve the conflicts, and commit the merge",
			ItemConflict, short(l.st.Conflict), l.st.Base, subject, l.baseRef(), hint)}
	}
	return nil
}
