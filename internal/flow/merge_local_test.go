package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

type originCalls struct {
	fetches, pushes, pushCommits, remoteSHAs, deletes int
}

func localOriginCalls(w *world) originCalls {
	w.repo.mu.Lock()
	defer w.repo.mu.Unlock()
	return originCalls{
		fetches:     w.repo.fetchCalls,
		pushes:      w.repo.pushCalls,
		pushCommits: len(w.repo.pushCommits),
		remoteSHAs:  len(w.repo.remoteSHAs),
		deletes:     len(w.repo.deletes),
	}
}

func checkOriginCallsUnchanged(t *testing.T, w *world, before originCalls, what string) {
	t.Helper()
	if got := localOriginCalls(w); got != before {
		t.Errorf("%s changed origin calls: %+v -> %+v", what, before, got)
	}
}

// fakeMergeCommit is the commit fakeRepo.CommitTree makes for a merge of
// reviewed into base.
func fakeMergeCommit(base, reviewed string) string {
	tree := sha("tree " + base + " " + reviewed)
	return sha("commit " + tree + " " + base + " " + reviewed)
}

type ffCall struct{ dir, commit string }

type dirFakeRepo struct {
	*fakeRepo
	dir   string
	calls *[]ffCall
}

func (r dirFakeRepo) MergeFFOnly(ctx context.Context, commit string) error {
	*r.calls = append(*r.calls, ffCall{r.dir, commit})
	return r.fakeRepo.MergeFFOnly(ctx, commit)
}

// With no worktree holding the base, a local merge moves refs/heads/<base>
// with branch -f and update-ref.
func TestMergeALocalRunMovesTheBase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyLocalRun(t, w)
		before := localOriginCalls(w)
		base := w.repo.base
		reviewed := st.Reviewed
		said, err := Merge(t.Context(), d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if len(w.repo.commitTrees) != 1 {
			t.Fatalf("%d CommitTree calls, want 1", len(w.repo.commitTrees))
		}
		ct := w.repo.commitTrees[0]
		if want := []string{base, reviewed}; !slices.Equal(ct.parents, want) {
			t.Errorf("CommitTree parents = %v, want %v", ct.parents, want)
		}
		if wantMsg := fmt.Sprintf("Merge branch '%s' into main\n\n%s", st.Branch, st.Done.Title); ct.msg != wantMsg {
			t.Errorf("CommitTree message = %q, want %q", ct.msg, wantMsg)
		}
		commit := fakeMergeCommit(base, reviewed)
		if want := []string{"main refs/heads/main"}; !slices.Equal(w.repo.forceBranches, want) {
			t.Errorf("ForceBranch calls = %v, want %v", w.repo.forceBranches, want)
		}
		if want := []string{"refs/heads/main " + commit + " " + base}; !slices.Equal(w.repo.updateRefs, want) {
			t.Errorf("UpdateRef calls = %v, want %v", w.repo.updateRefs, want)
		}
		if got := w.repo.localBaseLocked(); got != commit {
			t.Errorf("local base = %q, want %q", got, commit)
		}
		if len(w.repo.ffOnlys) != 0 {
			t.Errorf("MergeFFOnly calls = %v, want none", w.repo.ffOnlys)
		}
		if !w.repo.branchDeleted() {
			t.Error("the local branch was not deleted")
		}
		what := fmt.Sprintf("%s into main by merge, as %s", st.Branch, short(commit))
		if said != "Merged "+what+"." {
			t.Errorf("said %q, want %q", said, "Merged "+what+".")
		}
		st = w.state(d)
		if st.Merged == nil || st.Merged.Base != "main" || st.Merged.Commit != commit || st.Merged.Method != "merge" || st.Reason != "merged: "+what {
			t.Errorf("recorded merge %+v, reason %q; want commit %s and reason %q", st.Merged, st.Reason, commit, "merged: "+what)
		}
		ev := eventsOf(t, d, KindMerged)
		if len(ev) != 1 || ev[0].Text != "a person merged "+what || ev[0].Step != StepReview || ev[0].Round != 2 {
			t.Errorf("merge events: %+v; want a person merged %q at review round 2", ev, what)
		}
		checkOriginCallsUnchanged(t, w, before, "moving the local base")
	})
}

// When a worktree has the base checked out, a local merge fast-forwards it
// there.
func TestMergeALocalRunFastForwardsTheCheckout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyLocalRun(t, w)
		before := localOriginCalls(w)
		w.repo.worktrees = []git.Worktree{{Path: "/x/other", Branch: "topic"}, {Path: "/x/r", Branch: "main"}}
		var ff []ffCall
		deps := w.deps()
		deps.Git = func(dir string) Git { return dirFakeRepo{fakeRepo: w.repo, dir: dir, calls: &ff} }
		_, err := Merge(t.Context(), d, st, deps)
		if err != nil {
			t.Fatal(err)
		}
		st = w.state(d)
		commit := st.Merged.Commit
		if len(ff) != 1 || ff[0].dir != "/x/r" || ff[0].commit != commit {
			t.Errorf("MergeFFOnly calls = %+v, want one on /x/r with %s", ff, commit)
		}
		if len(w.repo.forceBranches) != 0 || len(w.repo.updateRefs) != 0 {
			t.Errorf("ForceBranch = %v, UpdateRef = %v; want neither", w.repo.forceBranches, w.repo.updateRefs)
		}
		if got := w.repo.localBaseLocked(); got != commit {
			t.Errorf("local base = %q, want %q", got, commit)
		}
		if !w.repo.branchDeleted() {
			t.Error("the local branch was not deleted")
		}
		checkOriginCallsUnchanged(t, w, before, "fast-forwarding the checkout")
	})
}

// Every refusal of a local merge leaves run.json, the branch and the base
// untouched.
func TestMergeALocalRunRefuses(t *testing.T) {
	base := sha("base")
	reviewed := sha("fix: round 1")
	branch := "kingpin/1-do-x"
	movedBranch := sha("branch moved on")
	baseMoved := sha("base moved on")
	commit := fakeMergeCommit(base, reviewed)

	cases := []struct {
		name       string
		mod        func(t *testing.T, w *world, st *run.State)
		wantErr    string
		movesBase  bool
		branchGone bool
		extra      func(t *testing.T, w *world, st *run.State, err error)
	}{
		{
			name: "branch moved",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.branchAt = movedBranch
			},
			wantErr: fmt.Sprintf("the branch %s is at %s, and round 2's review read %s: kingpin merges only the code a review found ready. Keep what differs on a branch of its own, then git branch -f %s %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				branch, short(movedBranch), short(reviewed), branch, reviewed),
		},
		{
			name: "branch moved, worktree kept",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.mu.Lock()
				w.repo.branchAt = movedBranch
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "main"}, {Path: w.wt, Branch: "kingpin/1-do-x"}}
				w.repo.mu.Unlock()
			},
			wantErr: fmt.Sprintf("the branch %s is at %s, and round 2's review read %s: kingpin merges only the code a review found ready. Keep what differs on a branch of its own, then git -C <wt> reset --keep %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				branch, short(movedBranch), short(reviewed), reviewed),
		},
		{
			name: "branch moved, checked out in the primary",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.mu.Lock()
				w.repo.branchAt = movedBranch
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "kingpin/1-do-x"}}
				w.repo.mu.Unlock()
			},
			wantErr: fmt.Sprintf("the branch %s is at %s, and round 2's review read %s: kingpin merges only the code a review found ready. Keep what differs on a branch of its own, then git -C /x/r reset --keep %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				branch, short(movedBranch), short(reviewed), reviewed),
		},
		{
			name: "branch moved, its old path holds another branch",
			mod: func(t *testing.T, w *world, _ *run.State) {
				w.repo.mu.Lock()
				w.repo.branchAt = movedBranch
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "main"}, {Path: w.wt, Branch: "kingpin/newer"}}
				w.repo.mu.Unlock()
				if err := os.MkdirAll(w.wt, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: fmt.Sprintf("the branch %s is at %s, and round 2's review read %s: kingpin merges only the code a review found ready. Keep what differs on a branch of its own, then git branch -f %s %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				branch, short(movedBranch), short(reviewed), branch, reviewed),
		},
		{
			name: "branch moved, worktrees cannot be listed",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.mu.Lock()
				w.repo.branchAt = movedBranch
				w.repo.worktreesErr = errors.New("worktrees boom")
				w.repo.mu.Unlock()
			},
			wantErr: fmt.Sprintf("the branch %s is at %s, and round 2's review read %s: kingpin merges only the code a review found ready. Keep what differs on a branch of its own, then git branch -f %s %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				branch, short(movedBranch), short(reviewed), branch, reviewed),
		},
		{
			name:       "branch gone",
			branchGone: true,
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.deleted = true
			},
			wantErr: fmt.Sprintf("the branch %s is gone, and main does not hold %s, the commit round 2's review read: kingpin merges only the code a review found ready. git branch %s %s puts it back",
				branch, short(reviewed), branch, reviewed),
		},
		{
			name: "conflict",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.mu.Lock()
				w.repo.moveLocalBaseLocked(mainMoved)
				w.repo.conflict = true
				w.repo.mu.Unlock()
			},
			wantErr: fmt.Sprintf("%s conflicts with main at %s, so kingpin cannot merge it: :fix reopens the run, the lead merges main in, and a review of the merge follows",
				branch, short(mainMoved)),
		},
		{
			name: "resolve base error",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.resolveRefErrFor = "refs/heads/main"
				w.repo.resolveRefErr = errors.New("base boom")
			},
			wantErr: "refs/heads/main names no commit: base boom",
		},
		{
			name: "reviewed commit missing",
			mod: func(_ *testing.T, w *world, st *run.State) {
				w.repo.lacking = st.Reviewed
			},
			wantErr: fmt.Sprintf("%s, the commit round 2's review read, is not in this repository, and kingpin merges only that commit: the run cannot be merged. kingpin ship starts a new run", short(reviewed)),
		},
		{
			name: "empty base",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.resolveEmpty = true
			},
			wantErr: "refs/heads/main names no commit",
		},
		{
			name: "base unreadable before the fast-forward",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "main"}}
				w.repo.onCommitTree = func() {
					w.repo.mu.Lock()
					w.repo.resolveRefErrFor = "refs/heads/main"
					w.repo.resolveRefErr = errors.New("second read boom")
					w.repo.mu.Unlock()
				}
			},
			wantErr: "refs/heads/main names no commit: second read boom",
			extra: func(t *testing.T, w *world, _ *run.State, _ error) {
				if len(w.repo.ffOnlys) != 0 {
					t.Errorf("MergeFFOnly calls = %v, want none", w.repo.ffOnlys)
				}
			},
		},
		{
			name: "ancestor error",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.ancestorErrFor = reviewed
				w.repo.ancestorErr = errors.New("ancestor boom")
			},
			wantErr: "ancestor boom",
		},
		{
			name: "merge tree error",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.mergeTreeErr = errors.New("merge tree boom")
			},
			wantErr: "merge tree boom",
		},
		{
			name: "commit tree error",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.commitTreeErr = errors.New("commit tree boom")
			},
			wantErr: "creating the merge commit of kingpin/1-do-x into main: commit tree boom",
		},
		{
			name: "worktrees error",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.worktreesErr = errors.New("worktrees boom")
			},
			wantErr: "listing the worktrees to move main: worktrees boom. kingpin moved no branch, and :merge again merges",
		},
		{
			name:      "base moved before the fast-forward",
			movesBase: true,
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "main"}}
				w.repo.onCommitTree = func() {
					w.repo.mu.Lock()
					w.repo.moveLocalBaseLocked(baseMoved)
					w.repo.mu.Unlock()
				}
			},
			wantErr: fmt.Sprintf("main moved from %s to %s while kingpin made the merge commit: kingpin moved no branch, and :merge again merges onto it",
				short(base), short(baseMoved)),
			extra: func(t *testing.T, w *world, _ *run.State, _ error) {
				if len(w.repo.ffOnlys) != 0 {
					t.Errorf("MergeFFOnly calls = %v, want none", w.repo.ffOnlys)
				}
			},
		},
		{
			name: "fast-forward refused",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "main"}}
				w.repo.ffOnlyErr = errors.New("ff boom")
			},
			wantErr: fmt.Sprintf("fast-forwarding main in /x/r to the merge commit %s failed: ff boom. kingpin moved no branch: settle what git names in /x/r, and :merge again merges", short(commit)),
		},
		{
			name: "base in use by a worktree",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.forceBranchErr = &git.Error{Args: []string{"branch", "-f"}, Stderr: "fatal: cannot force update the branch 'main' used by worktree at '/x/w'", Err: errors.New("exit status 128")}
			},
			wantErr: "main is in use in the worktree /x/w, as during a rebase or a bisect there, so kingpin cannot move it: finish or abort what is under way there, and :merge again merges. kingpin moved no branch",
			extra: func(t *testing.T, w *world, _ *run.State, _ error) {
				if len(w.repo.updateRefs) != 0 {
					t.Errorf("UpdateRef calls = %v, want none", w.repo.updateRefs)
				}
			},
		},
		{
			name: "force branch other error",
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.forceBranchErr = errors.New("force boom")
			},
			wantErr: "checking that no worktree uses main failed: force boom. kingpin moved no branch",
		},
		{
			name:      "update-ref refused",
			movesBase: true,
			mod: func(_ *testing.T, w *world, _ *run.State) {
				w.repo.onCommitTree = func() {
					w.repo.mu.Lock()
					w.repo.moveLocalBaseLocked(baseMoved)
					w.repo.mu.Unlock()
				}
			},
			wantErr: fmt.Sprintf("moving main to the merge commit %s failed: fatal: update_ref failed for ref 'refs/heads/main': cannot lock ref 'refs/heads/main': is at %s but expected %s. kingpin moved no branch: main may have moved since kingpin read it, and :merge again merges onto it",
				short(commit), baseMoved, base),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyLocalRun(t, w)
				beforeRun, err := os.ReadFile(d.File("run.json"))
				if err != nil {
					t.Fatal(err)
				}
				c.mod(t, w, st)
				beforeCalls := localOriginCalls(w)
				w.repo.mu.Lock()
				baseBefore := w.repo.localBaseLocked()
				w.repo.mu.Unlock()
				_, err = Merge(t.Context(), d, st, w.deps())
				if err == nil {
					t.Fatal("Merge succeeded")
				}
				wantErr := strings.ReplaceAll(c.wantErr, "<wt>", w.wt)
				if err.Error() != wantErr {
					t.Errorf("error %q, want %q", err, wantErr)
				}
				if c.extra != nil {
					c.extra(t, w, st, err)
				}
				afterRun, err := os.ReadFile(d.File("run.json"))
				if err != nil {
					t.Fatal(err)
				}
				if string(afterRun) != string(beforeRun) {
					t.Errorf("run.json changed:\n%s\nwas\n%s", afterRun, beforeRun)
				}
				if n := len(eventsOf(t, d, KindMerged)); n != 0 {
					t.Errorf("%d merged events after refusal", n)
				}
				w.repo.mu.Lock()
				baseAfter := w.repo.localBaseLocked()
				w.repo.mu.Unlock()
				if c.movesBase {
					if baseAfter != baseMoved {
						t.Errorf("local base = %q after the refusal; want %q", baseAfter, baseMoved)
					}
				} else if baseAfter != baseBefore {
					t.Errorf("local base moved from %q to %q on a refusal", baseBefore, baseAfter)
				}
				if !c.branchGone && w.repo.branchDeleted() {
					t.Error("the local branch was deleted on a refusal")
				}
				checkOriginCallsUnchanged(t, w, beforeCalls, "a refused local merge")
			})
		})
	}
}

// A local merge deletes the branch of a ship run only: a review run works on
// a branch it did not make. Every local run is a ship run today, since kingpin
// review refuses a repository with no origin, so this state is made by hand to
// pin the guard.
func TestMergeALocalReviewKindRunKeepsTheBranch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyLocalRun(t, w)
		st.Kind = run.KindReview
		if err := d.Save(st); err != nil {
			t.Fatal(err)
		}
		before := localOriginCalls(w)
		deps := w.deps()
		calls := 0
		deps.DeleteBranch = func(context.Context, string, string, string) error {
			calls++
			return nil
		}
		said, err := Merge(t.Context(), d, st, deps)
		if err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Errorf("DeleteBranch calls = %d, want 0", calls)
		}
		if w.repo.branchDeleted() {
			t.Error("the branch was deleted")
		}
		merged := w.state(d)
		if merged.Merged == nil || merged.Merged.Method != "merge" {
			t.Fatalf("recorded merge = %+v, want method merge", merged.Merged)
		}
		want := fmt.Sprintf("Merged %s into main by merge, as %s.", st.Branch, short(merged.Merged.Commit))
		if said != want {
			t.Errorf("said %q, want %q", said, want)
		}
		checkOriginCallsUnchanged(t, w, before, "merging a review kind local run")
	})
}

// A local merge of a review run of a branch carries the branch's title in
// its commit message, and keeps the branch.
func TestMergeALocalReviewRunCommitTitle(t *testing.T) {
	for _, c := range []struct {
		name  string
		title string
		tail  string
	}{
		{"titled", "Make X", "\n\nMake X"},
		{"untitled", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyLocalRun(t, w)
				st.Kind, st.Done, st.Title = run.KindReview, nil, c.title
				if err := d.Save(st); err != nil {
					t.Fatal(err)
				}
				if _, err := Merge(t.Context(), d, st, w.deps()); err != nil {
					t.Fatal(err)
				}
				w.repo.mu.Lock()
				trees := slices.Clone(w.repo.commitTrees)
				w.repo.mu.Unlock()
				if len(trees) != 1 {
					t.Fatalf("%d CommitTree calls, want 1", len(trees))
				}
				if want := fmt.Sprintf("Merge branch '%s' into main%s", st.Branch, c.tail); trees[0].msg != want {
					t.Errorf("CommitTree message = %q, want %q", trees[0].msg, want)
				}
				if w.repo.branchDeleted() {
					t.Error("the branch was deleted")
				}
			})
		})
	}
}

// A local merge commit's message has no body when the run records no done
// status or an empty title; a titled run's message is pinned by
// TestMergeALocalRunMovesTheBase.
func TestALocalMergeCommitWithNoTitle(t *testing.T) {
	for _, c := range []struct {
		name string
		done *status.DoneStatus
	}{
		{name: "no done status"},
		{name: "empty title", done: &status.DoneStatus{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyLocalRun(t, w)
				st.Done = c.done
				if err := d.Save(st); err != nil {
					t.Fatal(err)
				}
				if _, err := Merge(t.Context(), d, st, w.deps()); err != nil {
					t.Fatal(err)
				}
				w.repo.mu.Lock()
				trees := slices.Clone(w.repo.commitTrees)
				w.repo.mu.Unlock()
				if len(trees) != 1 {
					t.Fatalf("%d CommitTree calls, want 1", len(trees))
				}
				if want := "Merge branch 'kingpin/1-do-x' into main"; trees[0].msg != want {
					t.Errorf("CommitTree message = %q, want %q", trees[0].msg, want)
				}
			})
		})
	}
}

// A failure to delete the branch after a local merge to it is a warning, and
// the merge is recorded.
func TestMergeALocalRunWarnsWhenBranchDeletionFails(t *testing.T) {
	for _, c := range []struct {
		name            string
		worktrees       []git.Worktree
		failWorktreesAt bool // after the base moved, from inside DeleteBranch
		wantSuffix      string
	}{
		{
			name:       "no worktree",
			wantSuffix: " Deleting the branch kingpin/1-do-x then failed: delete boom; git branch -D kingpin/1-do-x deletes it.",
		},
		{
			name: "kept worktree",
			worktrees: []git.Worktree{
				{Path: "/x/r", Branch: "main"},
				{Path: "/x/wt", Branch: "kingpin/1-do-x"},
			},
			wantSuffix: " Deleting the branch kingpin/1-do-x then failed: delete boom; the worktree /x/wt has it checked out: git worktree remove --force /x/wt && git branch -D kingpin/1-do-x deletes both, and every file in /x/wt that is not committed.",
		},
		{
			name: "primary has it",
			worktrees: []git.Worktree{
				{Path: "/x/r", Branch: "kingpin/1-do-x"},
			},
			wantSuffix: " Deleting the branch kingpin/1-do-x then failed: delete boom; /x/r has it checked out: check out another branch there, then git branch -D kingpin/1-do-x deletes it.",
		},
		{
			name:            "worktree listing fails after the merge",
			failWorktreesAt: true,
			wantSuffix:      " Deleting the branch kingpin/1-do-x then failed: delete boom; git branch -D kingpin/1-do-x deletes it.",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyLocalRun(t, w)
				w.repo.mu.Lock()
				w.repo.worktrees = c.worktrees
				w.repo.mu.Unlock()
				before := localOriginCalls(w)
				deps := w.deps()
				deps.DeleteBranch = func(context.Context, string, string, string) error {
					if c.failWorktreesAt {
						w.repo.mu.Lock()
						w.repo.worktreesErr = errors.New("worktrees boom")
						w.repo.mu.Unlock()
					}
					return errors.New("delete boom")
				}
				said, err := Merge(t.Context(), d, st, deps)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasSuffix(said, c.wantSuffix) {
					t.Errorf("said %q, want suffix %q", said, c.wantSuffix)
				}
				st = w.state(d)
				if st.Merged == nil || st.Merged.Method != "merge" {
					t.Errorf("merged = %+v, want a merge", st.Merged)
				}
				warns := eventsOf(t, d, KindWarning)
				if len(warns) != 1 || warns[0].Text != "deleting the branch kingpin/1-do-x after the merge failed: delete boom" {
					t.Errorf("warnings = %+v", warns)
				}
				checkOriginCallsUnchanged(t, w, before, "merging with a failed branch deletion")
			})
		})
	}
}

// A local base that already holds the reviewed commit records the merge as
// found, with a branch-deletion hint only while the branch is there.
func TestMergeFindsALocalRunMerged(t *testing.T) {
	for _, c := range []struct {
		name         string
		deleted      bool
		worktrees    []git.Worktree
		worktreesErr error
		wantSuffix   string
	}{
		{
			name:       "branch present",
			wantSuffix: " The branch kingpin/1-do-x is still there: git branch -D kingpin/1-do-x deletes it.",
		},
		{
			name:    "branch gone",
			deleted: true,
		},
		{
			name: "branch present in a worktree",
			worktrees: []git.Worktree{
				{Path: "/x/other", Branch: "topic"},
				{Path: "/x/wt", Branch: "kingpin/1-do-x"},
			},
			wantSuffix: " The branch kingpin/1-do-x is still there: the worktree /x/wt has it checked out: git worktree remove --force /x/wt && git branch -D kingpin/1-do-x deletes both, and every file in /x/wt that is not committed.",
		},
		{
			name: "branch present in the primary checkout",
			worktrees: []git.Worktree{
				{Path: "/x/r", Branch: "kingpin/1-do-x"},
			},
			wantSuffix: " The branch kingpin/1-do-x is still there: /x/r has it checked out: check out another branch there, then git branch -D kingpin/1-do-x deletes it.",
		},
		{
			name:         "worktree listing fails",
			worktreesErr: errors.New("worktrees boom"),
			wantSuffix:   " The branch kingpin/1-do-x is still there: git branch -D kingpin/1-do-x deletes it.",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyLocalRun(t, w)
				before := localOriginCalls(w)
				m := sha("main holds the local branch")
				w.repo.mu.Lock()
				if w.repo.parents == nil {
					w.repo.parents = map[string][]string{}
				}
				w.repo.parents[m] = []string{w.repo.base, st.Reviewed}
				w.repo.moveLocalBaseLocked(m)
				w.repo.deleted = c.deleted
				w.repo.worktrees = c.worktrees
				w.repo.worktreesErr = c.worktreesErr
				w.repo.mu.Unlock()
				commitTrees := len(w.repo.commitTrees)
				said, err := Merge(t.Context(), d, st, w.deps())
				if err != nil {
					t.Fatal(err)
				}
				want := "kingpin/1-do-x was already merged into main: the run records it." + c.wantSuffix
				if said != want {
					t.Errorf("said %q, want %q", said, want)
				}
				if len(w.repo.commitTrees) != commitTrees {
					t.Errorf("CommitTree calls grew from %d to %d", commitTrees, len(w.repo.commitTrees))
				}
				w.repo.mu.Lock()
				base := w.repo.localBaseLocked()
				w.repo.mu.Unlock()
				if base != m {
					t.Errorf("local base = %q, want %q", base, m)
				}
				st = w.state(d)
				if st.Merged == nil || st.Merged.Method != "" || st.Merged.Commit != "" || st.Merged.Base != "main" {
					t.Errorf("recorded merge = %+v, want no method or commit", st.Merged)
				}
				checkOriginCallsUnchanged(t, w, before, "finding a local run merged")
			})
		})
	}
}

// A kill at any merge point of a local run leaves the next merge recording it
// once.
func TestKillAtEveryMergePointLocal(t *testing.T) {
	var baselinePoints []string
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyLocalRun(t, w)
		w.points = nil
		w.crashAt = 0
		if _, crashed, err := w.merge(t.Context(), d, st); crashed != "" || err != nil {
			t.Fatalf("baseline merge: crashed %q, err %v", crashed, err)
		}
		baselinePoints = append([]string(nil), w.points...)
		if want := []string{"merge:commit", "merge:moved", "merge:deleted"}; !slices.Equal(baselinePoints, want) {
			t.Fatalf("crash points = %v, want %v", baselinePoints, want)
		}
	})
	for k := 1; k <= len(baselinePoints); k++ {
		point := baselinePoints[k-1]
		t.Run(point, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyLocalRun(t, w)
				w.points = nil
				w.crashAt = k
				_, crashed, err := w.merge(t.Context(), d, st)
				if crashed != point {
					t.Fatalf("crashed at %q (err %v), want %q", crashed, err, point)
				}
				w.crashAt = 0
				st = w.state(d)
				said, crashed, err := w.merge(t.Context(), d, st)
				if crashed != "" || err != nil {
					t.Fatalf("second merge: crashed %q, err %v", crashed, err)
				}
				st = w.state(d)
				if st.Merged == nil {
					t.Fatal("the run records no merge")
				}
				if len(w.repo.updateRefs) != 1 {
					t.Errorf("%d UpdateRef calls, want 1", len(w.repo.updateRefs))
				}
				w.repo.mu.Lock()
				base := w.repo.localBaseLocked()
				w.repo.mu.Unlock()
				if len(w.repo.updateRefs) == 1 {
					if want := st.Merged.Commit; want == "" {
						// A found merge records no commit; the base is the commit
						// the first merge made.
						if base == w.repo.base {
							t.Error("the local base did not move")
						}
					} else if base != want {
						t.Errorf("local base = %q, want %q", base, want)
					}
				}
				switch point {
				case "merge:commit":
					if st.Merged.Method != "merge" || st.Merged.Commit == "" || !strings.HasPrefix(said, "Merged ") {
						t.Errorf("after merge:commit: %q, merged %+v", said, st.Merged)
					}
				case "merge:moved":
					want := " The branch kingpin/1-do-x is still there: git branch -D kingpin/1-do-x deletes it."
					if st.Merged.Method != "" || st.Merged.Commit != "" || !strings.HasSuffix(said, want) {
						t.Errorf("after merge:moved: %q, merged %+v; want hint %q", said, st.Merged, want)
					}
				case "merge:deleted":
					want := "kingpin/1-do-x was already merged into main: the run records it."
					if st.Merged.Method != "" || st.Merged.Commit != "" || said != want {
						t.Errorf("after merge:deleted: %q, merged %+v; want %q", said, st.Merged, want)
					}
				}
			})
		})
	}
}

// CanMerge refuses a merged local run and one with no reviewed commit in the
// local wording.
func TestCanMergeALocalRun(t *testing.T) {
	merged := &run.State{
		ID: "r-1", Code: "K7QX", Kind: run.KindShip, Publish: run.PublishLocal,
		Status: run.Ended, Ready: true, Branch: "kingpin/1-do-x", Base: "main",
		Reviewed: "abcdef1234567890", Merged: &run.Merge{Base: "main", Commit: "abcdef1234567890"},
	}
	if got, want := CanMerge(merged), "run K7QX is merged: kingpin/1-do-x went into main, as abcdef1234"; got != want {
		t.Errorf("CanMerge(merged local) = %q, want %q", got, want)
	}
	foundNoCommit := &run.State{
		ID: "r-1", Code: "K7QX", Kind: run.KindShip, Publish: run.PublishLocal,
		Status: run.Ended, Ready: true, Branch: "kingpin/1-do-x", Base: "main",
		Reviewed: "abcdef1234567890", Merged: &run.Merge{Base: "main"},
	}
	if got, want := CanMerge(foundNoCommit), "run K7QX is merged: kingpin/1-do-x went into main"; got != want {
		t.Errorf("CanMerge(local found merged with no commit) = %q, want %q", got, want)
	}
	noReviewed := &run.State{
		ID: "r-1", Code: "K7QX", Kind: run.KindShip, Publish: run.PublishLocal,
		Status: run.Ended, Ready: true, Branch: "kingpin/1-do-x", Base: "main",
	}
	if got, want := CanMerge(noReviewed), "run K7QX does not record the commit its last review read, so kingpin cannot tell that the branch kingpin/1-do-x is still that commit"; got != want {
		t.Errorf("CanMerge(local without Reviewed) = %q, want %q", got, want)
	}
}

// MergeByHand names the local checkout and merge command, with no fetch or
// push, and a branch run's line is unchanged.
func TestMergeByHandLocal(t *testing.T) {
	const reviewed = "abcdef1234567890"
	local := &run.State{Publish: run.PublishLocal, Base: "main", Reviewed: reviewed}
	if got, want := MergeByHand(local), "git checkout main && git merge --no-ff "+reviewed; got != want {
		t.Errorf("MergeByHand(local) = %q, want %q", got, want)
	}
	branch := &run.State{Publish: run.PublishBranch, Base: "main", Reviewed: reviewed}
	want := "git fetch origin main && git checkout main && git merge --ff-only origin/main && git merge --no-ff " + reviewed + " && git push origin main"
	if got := MergeByHand(branch); got != want {
		t.Errorf("MergeByHand(branch) = %q, want %q", got, want)
	}
}

// BaseCheckout returns the worktree that has the base branch checked out, or
// "" when none does.
func TestBaseCheckout(t *testing.T) {
	ctx := context.Background()
	st := &run.State{Repo: "/repo", Base: "main"}
	check := func(t *testing.T, w *world, wantPath string, wantErr string) {
		t.Helper()
		got, err := BaseCheckout(ctx, st, w.deps())
		if wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), wantErr) {
				t.Errorf("BaseCheckout error = %v, want %q", err, wantErr)
			}
			return
		}
		if err != nil || got != wantPath {
			t.Errorf("BaseCheckout = %q, %v; want %q, nil", got, err, wantPath)
		}
	}
	t.Run("one worktree with the base", func(t *testing.T) {
		w := newWorld(t)
		w.repo.worktrees = []git.Worktree{{Path: "/x/other", Branch: "topic"}, {Path: "/x/r", Branch: "main"}}
		check(t, w, "/x/r", "")
	})
	t.Run("none", func(t *testing.T) {
		w := newWorld(t)
		w.repo.worktrees = []git.Worktree{{Path: "/x/other", Branch: "topic"}}
		check(t, w, "", "")
	})
	t.Run("detached worktree at the base commit", func(t *testing.T) {
		w := newWorld(t)
		w.repo.worktrees = []git.Worktree{{Path: "/x/det", Head: w.repo.base}}
		check(t, w, "", "")
	})
	t.Run("error", func(t *testing.T) {
		w := newWorld(t)
		w.repo.worktreesErr = errors.New("worktrees boom")
		check(t, w, "", "worktrees boom")
	})
}
