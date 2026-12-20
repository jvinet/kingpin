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

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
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
// low, which takes every finding of that severity; all, which takes every
// finding; or none, alone, which takes none: the person has something else
// for the lead to do. No word at all is all. Case does not matter. An ID from
// an earlier round is refused: the last review read the code as it is now,
// and an earlier finding it did not raise again may no longer hold. The
// findings come back in the review's order, each once. A review with no
// findings gives none for all, and for no word at all.
func PickFindings(dir *run.Dir, st *run.State, words []string) ([]review.Finding, error) {
	if st.Round < 1 {
		return nil, fmt.Errorf("run %s has no review to pick findings from", st.Handle())
	}
	rev, err := readFindings(dir, st.Round)
	if err != nil {
		return nil, fmt.Errorf("reading round %d's review from the run directory: %w", st.Round, err)
	}
	if len(words) == 0 {
		words = []string{"all"}
	}
	if slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, "none") }) {
		if len(words) > 1 {
			return nil, fmt.Errorf("none picks no finding, so it takes no other word: %s", strings.Join(words, " "))
		}
		return nil, nil
	}
	if len(rev.Findings) == 0 {
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.EqualFold(w, "all") }) {
			return nil, nil
		}
		return nil, fmt.Errorf("round %d's review has no findings, so there are none to pick: none picks none", st.Round)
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
				return nil, fmt.Errorf("%q is neither a finding's ID, such as R%d-F1, nor a severity (%s), nor all or none", w, st.Round, strings.Join(review.Severities, ", "))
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
	case st.Merged != nil && st.Local():
		return fmt.Sprintf("run %s is merged (%s into %s), so there is nothing to reopen", st.Handle(), st.Branch, st.Merged.Base)
	case st.Merged != nil:
		return fmt.Sprintf("run %s is merged (%s into %s on origin), so there is nothing to reopen", st.Handle(), st.Branch, st.Merged.Base)
	case st.Status != run.Ended:
		return fmt.Sprintf("run %s has not ended, so there is nothing to reopen: %s goes on with it, and its lead fixes what blocks", st.Handle(), ResumeCommand(st))
	case !st.Ready:
		return fmt.Sprintf("run %s ended without a ready verdict (%s): a fix reopens only a run that a review found ready to merge", st.Handle(), st.Reason)
	}
	return ""
}

// Reopened is what a reopened run's lead is to do.
type Reopened struct {
	Picked   []review.Finding // the findings a person picked from the last review
	Request  string           // what the person asked, or ""
	Base     string           // the base branch
	Conflict string           // the base branch's commit the PR conflicts with, or ""
	NoPR     bool             // the run has no pull request
}

// String says what the lead does, after "the lead": "fixes R2-F1 [low],
// does what you asked, and merges main in, which the PR conflicts with".
func (r Reopened) String() string {
	var does []string
	if len(r.Picked) > 0 {
		does = append(does, "fixes "+ListFindings(r.Picked))
	}
	if r.Request != "" {
		does = append(does, "does what you asked")
	}
	if r.Conflict != "" {
		who := "the PR"
		if r.NoPR {
			who = "the branch"
		}
		does = append(does, fmt.Sprintf("merges %s in, which %s conflicts with", r.Base, who))
	}
	switch len(does) {
	case 0:
		return "has nothing to do"
	case 1:
		return does[0]
	}
	return strings.Join(does[:len(does)-1], ", ") + " and " + does[len(does)-1]
}

// Reopen reopens a run that ended on a ready verdict, for its lead to do
// what a person decided after reading the last review: fix the findings they
// picked (PickFindings), though those do not block; do what they
// asked, request, when it is not ""; and merge the base branch in when the
// PR now conflicts with it, which Reopen asks GitHub itself. In a run with no
// pull request, it reads origin's branch instead (branchReopenable): it
// refuses when origin's base already holds the reviewed commit or origin's
// branch moved, and fetches the reviewed commit when it is missing;
// merge-tree on the primary checkout decides the conflict. In a local run, it
// reads the run's branch in the repository with no fetch, and merge-tree
// against the local base decides the conflict. Reopen records
// what the person asked among the run's decisions, as a person's decision,
// which goes into the PR's or description's "## Decisions" with the fix. The
// caller holds the run's lock, and st is the run's state, with any limit the
// person changed. Reopen changes nothing until the PR or origin's branch
// passes those checks, there is something for the lead to do, and the
// worktree is back on the reviewed commit. It then writes the run, stopped
// at step Fix, for a loop to go on with, and returns what the lead does.
func Reopen(ctx context.Context, dir *run.Dir, st *run.State, deps Deps, words []string, request string) (Reopened, error) {
	if why := CanReopen(st); why != "" {
		return Reopened{}, fmt.Errorf("%s", why)
	}
	picked, err := PickFindings(dir, st, words)
	if err != nil {
		return Reopened{}, err
	}
	l, err := newLoop(dir, st, deps)
	if err != nil {
		return Reopened{}, err
	}
	r := Reopened{Picked: picked, Request: strings.TrimSpace(request), Base: st.Base, NoPR: st.NoPR()}
	if err := l.reopen(ctx, &r); err != nil {
		return Reopened{}, err
	}
	return r, nil
}

// reopen checks that the run can be reopened for what r asks: a pull
// request's head, or origin's branch for a run with no pull request, or in a
// local run the run's branch in the repository with no fetch, and merge-tree
// against the local base decides the conflict. It then restores the worktree
// and writes the run stopped at step Fix.
func (l *Loop) reopen(ctx context.Context, r *Reopened) error {
	st := l.st
	rc := ReviewCommand(st)
	var err error
	switch {
	case st.Local():
		if err := l.localReopenable(ctx); err != nil {
			return err
		}
	case st.NoPR():
		if berr := l.branchReopenable(ctx); berr != nil {
			return berr
		}
	default:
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
			return fmt.Errorf("%s's head is %s, and round %d's review read %s: a fix starts from the code that review read. %s starts a new run on the PR as it is now",
				st.PR.URL, short(pr.HeadRefOid), st.Round, short(st.Reviewed), rc)
		}
	}
	// A run that ended ready can conflict with its base branch since: a
	// person reopens it to have the lead merge the base in.
	if r.Conflict, err = l.conflict(ctx, sleepFor); err != nil {
		return err
	}
	if len(r.Picked) == 0 && r.Request == "" && r.Conflict == "" {
		return fmt.Errorf("there is nothing for the lead to do: you picked no finding of round %d's review and asked for nothing, and %s merges cleanly into %s. "+
			"Say what the lead is to do: what you type after :fix, or --message with kingpin resume --fix none", st.Round, l.prURL(), st.Base)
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
		if st.NoPR() {
			return fmt.Errorf("%s. A fix starts clean, from the commit that review read: move what differs out of the worktree, to a branch of its own or a stash, leave the worktree at %s with nothing uncommitted, and reopen the run again, or start a new run with %s", why, short(st.Reviewed), rc)
		}
		return fmt.Errorf("%s. A fix starts clean, from the commit that review read: commit, push or remove what differs, or start a new run with %s", why, rc)
	}
	rev, err := l.findings(st.Round)
	if err != nil {
		return err
	}
	var ids []string
	for _, f := range r.Picked {
		ids = append(ids, f.ID)
	}
	l.mu.Lock()
	st.Status, st.Ended, st.Ready = run.Stopped, time.Time{}, false
	st.Reason = "reopened by a person: the lead " + r.String()
	st.Picked, st.Request, st.Conflict = ids, nil, r.Conflict
	st.Reopened = &review.Ready{Round: st.Round, Commit: st.Reviewed}
	if r.Request != "" {
		st.Request = &run.Request{Round: st.Round, Text: r.Request}
		found := "the pull request"
		if st.NoPR() {
			found = "the branch"
		}
		st.Decisions = append(st.Decisions, run.Decision{
			Decision: fmt.Sprintf("After round %d's review found %s ready, a person asked for this: %s", st.Round, found, r.Request),
			By:       run.ByPerson,
		})
	}
	st.Step, st.FixBase, st.Failing = StepFix, st.Reviewed, nil
	st.Turn, st.CleanAsked = nil, false
	st.LeadInput = l.withSet(l.fixPrompt(rev, review.Decide(rev, nil, st.Limits.BlockOn)))
	err = l.saveLocked()
	l.mu.Unlock()
	if err != nil {
		return err
	}
	l.moveTo(func(p *place) { *p = place{step: StepFix, round: st.Round} })
	var what []string
	if len(r.Picked) > 0 {
		what = append(what, fmt.Sprintf("picked %s from round %d's review, which did not block (--block-on %s)", ListFindings(r.Picked), st.Round, st.Limits.BlockOn))
	}
	if r.Request != "" {
		what = append(what, "asked: "+oneLine(r.Request))
	}
	text := "a person reopened the run for the lead"
	if len(what) > 0 {
		text = "a person " + strings.Join(what, "; and ")
	}
	if r.Conflict != "" {
		text += fmt.Sprintf("; %s conflicts with %s at %s, so the lead merges it in", l.prURL(), st.Base, short(r.Conflict))
	}
	l.event(harness.Event{Kind: KindReopened, Text: text})
	if made {
		if st.Local() {
			l.info("made the worktree %s again, on its branch %s at %s", st.Worktree, st.Branch, short(head))
		} else {
			l.info("made the worktree %s again, on origin's %s at %s", st.Worktree, st.Branch, short(head))
		}
	}
	return nil
}

// branchReopenable checks that a branch run can be reopened from origin: the
// base does not already hold the reviewed commit, origin's branch is at that
// commit, and the commit is in the primary checkout where merge-tree needs
// it.
func (l *Loop) branchReopenable(ctx context.Context) error {
	st := l.st
	g := l.deps.Git(st.Repo)
	if err := g.Fetch(ctx, st.Base); err != nil {
		return fmt.Errorf("fetching %s to reopen the run: %w", st.Base, err)
	}
	base, err := g.Resolve(ctx, l.baseRef())
	if err != nil {
		return fmt.Errorf("%s names no commit after a fetch: %v", l.baseRef(), err)
	}
	if base == "" {
		return fmt.Errorf("%s names no commit after a fetch", l.baseRef())
	}
	// Check the base before the branch: a branch that was merged and then
	// deleted would otherwise read as a branch that is gone.
	if _, err := g.Resolve(ctx, st.Reviewed); err == nil {
		in, err := g.IsAncestor(ctx, st.Reviewed, l.baseRef())
		if err != nil {
			return err
		}
		if in {
			return fmt.Errorf("origin's %s already holds %s, the commit round %d's review read: %s is merged, so there is nothing to fix",
				st.Base, short(st.Reviewed), st.Round, st.Branch)
		}
	}
	at, err := g.RemoteSHA(ctx, st.Branch)
	if err != nil {
		return err
	}
	switch {
	case at == "":
		return fmt.Errorf("origin has no branch %s: a fix starts from %s, the commit round %d's review read, on origin's %s. git push origin %s:refs/heads/%s puts it back",
			st.Branch, short(st.Reviewed), st.Round, st.Branch, st.Reviewed, st.Branch)
	case at != st.Reviewed:
		return fmt.Errorf("origin's %s is at %s, and round %d's review read %s: a fix starts from the code that review read. git push --force-with-lease=refs/heads/%s:%s origin %s:refs/heads/%s puts it back, or %s starts a new run on the branch as it is now",
			st.Branch, short(at), st.Round, short(st.Reviewed), st.Branch, at, st.Reviewed, st.Branch, ReviewCommand(st))
	}
	if _, err := g.Resolve(ctx, st.Reviewed); err != nil {
		if err := g.Fetch(ctx, st.Branch); err != nil {
			return fmt.Errorf("fetching origin's %s for the fix: %w", st.Branch, err)
		}
		if _, err := g.Resolve(ctx, st.Reviewed); err != nil {
			return fmt.Errorf("resolving %s, the commit round %d's review read, after fetching origin's %s: %w", short(st.Reviewed), st.Round, st.Branch, err)
		}
	}
	return nil
}

// localReopenable checks that a local run can be reopened from its branch in
// the repository, with no fetch: the local base names a commit, the reviewed
// commit is in the repository and not already in the base, and the run's
// branch is still at the reviewed commit.
func (l *Loop) localReopenable(ctx context.Context) error {
	st := l.st
	g := l.deps.Git(st.Repo)
	base, err := g.Resolve(ctx, l.baseRef())
	if err != nil {
		return fmt.Errorf("%s names no commit: %v", l.baseRef(), err)
	}
	if base == "" {
		return fmt.Errorf("%s names no commit", l.baseRef())
	}
	if _, err := g.Resolve(ctx, st.Reviewed); err != nil {
		return fmt.Errorf("%s, the commit round %d's review read, is not in this repository, and a fix starts from it: the run cannot be reopened. kingpin ship starts a new run",
			short(st.Reviewed), st.Round)
	}
	in, err := g.IsAncestor(ctx, st.Reviewed, l.baseRef())
	if err != nil {
		return err
	}
	if in {
		return fmt.Errorf("%s already holds %s, the commit round %d's review read: %s is merged, so there is nothing to fix",
			st.Base, short(st.Reviewed), st.Round, st.Branch)
	}
	at, err := g.Resolve(ctx, "refs/heads/"+st.Branch)
	if err != nil || at == "" {
		return fmt.Errorf("the branch %s is gone: a fix starts from %s, the commit round %d's review read. git branch %s %s puts it back",
			st.Branch, short(st.Reviewed), st.Round, st.Branch, st.Reviewed)
	}
	if at != st.Reviewed {
		return fmt.Errorf("the branch %s is at %s, and round %d's review read %s: a fix starts from the code that review read. Keep what differs on a branch of its own, then %s, or %s starts a new run on the branch as it is now",
			st.Branch, short(at), st.Round, short(st.Reviewed), localBranchBack(ctx, g, st), ReviewCommand(st))
	}
	return nil
}

// localBranchBack returns the advice that puts a local run's branch back at
// the commit its review read: git reset --keep in the worktree that has the
// branch checked out, the primary checkout included, so that worktree's files
// follow and its uncommitted changes stay; otherwise git branch -f, which git
// refuses while a worktree has the branch, so it never moves another branch.
// A failure to list the worktrees gives git branch -f too.
func localBranchBack(ctx context.Context, g Git, st *run.State) string {
	if wts, err := g.Worktrees(ctx); err == nil {
		for _, w := range wts {
			if w.Branch == st.Branch {
				return fmt.Sprintf("git -C %s reset --keep %s puts it back", w.Path, st.Reviewed)
			}
		}
	}
	return fmt.Sprintf("git branch -f %s %s puts it back", st.Branch, st.Reviewed)
}

// pickedIn returns the findings of a review that a person picked to fix and
// that do not block: a blocking one is fixed as any blocking one is.
func (l *Loop) pickedIn(rev *review.Reviewed) []review.Finding {
	var out []review.Finding
	for _, f := range rev.Findings {
		if slices.Contains(l.st.Picked, f.ID) && !f.Blocks(l.st.Limits.BlockOn) {
			out = append(out, f)
		}
	}
	return out
}
