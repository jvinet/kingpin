package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// readyLocalRun runs a local run to a ready verdict in round 2, with
// belowTheGate's findings left open, at --max-rounds 2.
func readyLocalRun(t *testing.T, w *world) (*run.Dir, *run.State) {
	t.Helper()
	w.noGH = true
	w.agent.findings = belowTheGate
	d := w.newRun(func(st *run.State) {
		localRun(st)
		st.Limits.MaxRounds = 2
	})
	st := mustLoop(t, w, d)
	if st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("the local run is %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
	}
	if st.Reviewed == "" || st.Done == nil || st.Done.Title == "" {
		t.Fatalf("the local run has Reviewed %q, Done %+v", st.Reviewed, st.Done)
	}
	if _, err := os.Stat(w.wt); err == nil {
		t.Fatal("the run's end left the worktree")
	}
	if w.repo.branchDeleted() {
		t.Fatal("the run's end deleted the local branch")
	}
	if w.removed != 1 {
		t.Errorf("the run's end removed the worktree %d times; want 1", w.removed)
	}
	return d, st
}

// Reopening a local run reads its local branch with no fetch, makes the
// worktree again, and runs the fix and a review after it.
func TestReopenALocalRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyLocalRun(t, w)
		readyCommit := st.Reviewed
		leads, reviewers := len(w.prompts["lead"]), len(w.prompts["reviewer"])
		fetches, pushes, unpushed := w.repo.fetchCalls, w.repo.pushCalls, w.repo.unpushedCalls
		remoteSHAs, mergeTrees := len(w.repo.remoteSHAs), len(w.repo.mergeTrees)

		picked, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "")
		if err != nil {
			t.Fatal(err)
		}
		if got := ids(picked.Picked); !slices.Equal(got, []string{"R2-F1"}) || picked.Request != "" || picked.Conflict != "" || !picked.NoPR {
			t.Errorf("reopened %+v, picked %v", picked, got)
		}
		st = w.state(d)
		if st.Status != run.Stopped || st.Ready || !st.Ended.IsZero() || st.Step != StepFix || st.Round != 2 || !slices.Equal(st.Picked, []string{"R2-F1"}) {
			t.Errorf("reopened run: %s, ready %v, ended %v, step %s, round %d, picked %v", st.Status, st.Ready, st.Ended, st.Step, st.Round, st.Picked)
		}
		if st.Reopened == nil || *st.Reopened != (review.Ready{Round: 2, Commit: readyCommit}) {
			t.Errorf("Reopened = %+v, want round 2 at %s", st.Reopened, readyCommit)
		}
		if _, err := os.Stat(w.wt); err != nil || w.restored != 1 {
			t.Errorf("worktree back: %v, restored %d", err, w.restored)
		}
		if len(w.repo.mergeTrees) != mergeTrees+1 || w.repo.mergeTrees[len(w.repo.mergeTrees)-1] != w.repo.base+" "+readyCommit {
			t.Errorf("MergeTree calls = %v, want last %q", w.repo.mergeTrees, w.repo.base+" "+readyCommit)
		}
		re := eventsOf(t, d, KindReopened)
		if len(re) != 1 || !strings.Contains(re[0].Text, "R2-F1 [low]") || strings.Contains(re[0].Text, "origin") || strings.Contains(re[0].Text, "pull request") {
			t.Errorf("reopen events: %+v", re)
		}
		wantInfo := fmt.Sprintf("made the worktree %s again, on its branch %s at %s", w.wt, st.Branch, short(readyCommit))
		foundInfo := false
		for _, e := range eventsOf(t, d, KindInfo) {
			if e.Text == wantInfo {
				foundInfo = true
			}
		}
		if !foundInfo {
			t.Errorf("info events = %+v; want %q", eventsOf(t, d, KindInfo), wantInfo)
		}

		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s in round %d: %s", st.Status, st.Round, st.Reason)
		}
		if want := "ready to merge: " + st.Branch + " (local), round 3"; st.Reason != want {
			t.Errorf("reason %q, want %q", st.Reason, want)
		}
		if w.repo.fetchCalls != fetches || w.repo.pushCalls != pushes || w.repo.unpushedCalls != unpushed || len(w.repo.remoteSHAs) != remoteSHAs {
			t.Errorf("origin calls grew: fetches %d->%d, pushes %d->%d, unpushed %d->%d, remoteSHAs %d->%d",
				fetches, w.repo.fetchCalls, pushes, w.repo.pushCalls, unpushed, w.repo.unpushedCalls, remoteSHAs, len(w.repo.remoteSHAs))
		}
		for i, p := range w.prompts["lead"][leads:] {
			if strings.Contains(p, "origin/") || strings.Contains(p, "pull request") {
				t.Errorf("lead prompt after reopen %d names origin or a pull request:\n%s", i, p)
			}
		}
		for i, p := range w.prompts["reviewer"][reviewers:] {
			if strings.Contains(p, "origin/") || strings.Contains(p, "pull request") {
				t.Errorf("reviewer prompt after reopen %d names origin or a pull request:\n%s", i, p)
			}
		}
	})
}

// A local base that moved into a conflict reopens on --fix none, the lead
// merges refs/heads/main, and a review finds it ready again.
func TestReopenALocalRunWithAConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyLocalRun(t, w)
		fetches := w.repo.fetchCalls
		w.repo.mu.Lock()
		w.repo.moveLocalBaseLocked(mainMoved)
		w.repo.conflict = true
		w.repo.mu.Unlock()
		reopened, err := Reopen(t.Context(), d, st, w.deps(), []string{"none"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Conflict != mainMoved {
			t.Errorf("Conflict = %q, want %q", reopened.Conflict, mainMoved)
		}
		if got, want := reopened.String(), "merges main in, which the branch conflicts with"; got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
		re := eventsOf(t, d, KindReopened)
		wantClause := st.Branch + " (local) conflicts with main at " + short(mainMoved)
		if len(re) != 1 || !strings.Contains(re[0].Text, wantClause) {
			t.Errorf("reopen events %+v, want clause %q", re, wantClause)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after the merge fix: %s: %s", st.Status, st.Reason)
		}
		found := false
		for _, p := range w.prompts["lead"] {
			if strings.Contains(p, "Merge it in with `git merge refs/heads/main`") {
				found = true
			}
		}
		if !found {
			t.Errorf("no lead fix prompt holds Merge it in with `git merge refs/heads/main`: %q", w.prompts["lead"])
		}
		if w.repo.fetchCalls != fetches {
			t.Errorf("fetchCalls grew from %d to %d", fetches, w.repo.fetchCalls)
		}
	})
}

// A local reopen refuses, changing nothing, for every check that fails.
func TestReopenALocalRunRefuses(t *testing.T) {
	moved := sha("branch moved on")
	mainHoldsLocal := func(w *world, st *run.State) {
		m := sha("main holds the local branch")
		w.repo.mu.Lock()
		if w.repo.parents == nil {
			w.repo.parents = map[string][]string{}
		}
		w.repo.parents[m] = []string{w.repo.base, st.Reviewed}
		w.repo.moveLocalBaseLocked(m)
		w.repo.mu.Unlock()
	}
	cases := []struct {
		name     string
		words    []string
		mod      func(t *testing.T, w *world, d *run.Dir, st *run.State, deps *Deps)
		wantErr  string
		contains []string
		restored bool
		kept     bool
		gone     bool
	}{
		{
			name: "branch moved",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.branchAt = moved
			},
			wantErr: fmt.Sprintf("the branch kingpin/1-do-x is at %s, and round 2's review read %s: a fix starts from the code that review read. Keep what differs on a branch of its own, then git branch -f kingpin/1-do-x %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				short(moved), short(sha("fix: round 1")), sha("fix: round 1")),
		},
		{
			name: "branch moved, worktree kept",
			mod: func(t *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.mu.Lock()
				w.repo.branchAt = moved
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "main"}, {Path: w.wt, Branch: "kingpin/1-do-x"}}
				w.repo.mu.Unlock()
				if err := os.MkdirAll(w.wt, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: fmt.Sprintf("the branch kingpin/1-do-x is at %s, and round 2's review read %s: a fix starts from the code that review read. Keep what differs on a branch of its own, then git -C <wt> reset --keep %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				short(moved), short(sha("fix: round 1")), sha("fix: round 1")),
			kept: true,
		},
		{
			name: "branch moved, checked out in the primary",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.mu.Lock()
				w.repo.branchAt = moved
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "kingpin/1-do-x"}}
				w.repo.mu.Unlock()
			},
			wantErr: fmt.Sprintf("the branch kingpin/1-do-x is at %s, and round 2's review read %s: a fix starts from the code that review read. Keep what differs on a branch of its own, then git -C /x/r reset --keep %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				short(moved), short(sha("fix: round 1")), sha("fix: round 1")),
		},
		{
			name: "branch moved, its old path holds another branch",
			mod: func(t *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.mu.Lock()
				w.repo.branchAt = moved
				w.repo.worktrees = []git.Worktree{{Path: "/x/r", Branch: "main"}, {Path: w.wt, Branch: "kingpin/newer"}}
				w.repo.mu.Unlock()
				if err := os.MkdirAll(w.wt, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: fmt.Sprintf("the branch kingpin/1-do-x is at %s, and round 2's review read %s: a fix starts from the code that review read. Keep what differs on a branch of its own, then git branch -f kingpin/1-do-x %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				short(moved), short(sha("fix: round 1")), sha("fix: round 1")),
			kept: true,
		},
		{
			name: "branch moved, worktrees cannot be listed",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.mu.Lock()
				w.repo.branchAt = moved
				w.repo.worktreesErr = errors.New("worktrees boom")
				w.repo.mu.Unlock()
			},
			wantErr: fmt.Sprintf("the branch kingpin/1-do-x is at %s, and round 2's review read %s: a fix starts from the code that review read. Keep what differs on a branch of its own, then git branch -f kingpin/1-do-x %s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				short(moved), short(sha("fix: round 1")), sha("fix: round 1")),
		},
		{
			name: "branch gone",
			gone: true,
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.deleted = true
			},
			wantErr: fmt.Sprintf("the branch kingpin/1-do-x is gone: a fix starts from %s, the commit round 2's review read. git branch kingpin/1-do-x %s puts it back",
				short(sha("fix: round 1")), sha("fix: round 1")),
		},
		{
			name: "merged",
			mod: func(_ *testing.T, w *world, _ *run.Dir, st *run.State, _ *Deps) {
				mainHoldsLocal(w, st)
			},
			wantErr: fmt.Sprintf("main already holds %s, the commit round 2's review read: kingpin/1-do-x is merged, so there is nothing to fix",
				short(sha("fix: round 1"))),
		},
		{
			name: "merged and branch gone",
			gone: true,
			mod: func(_ *testing.T, w *world, _ *run.Dir, st *run.State, _ *Deps) {
				mainHoldsLocal(w, st)
				w.repo.deleted = true
			},
			wantErr: fmt.Sprintf("main already holds %s, the commit round 2's review read: kingpin/1-do-x is merged, so there is nothing to fix",
				short(sha("fix: round 1"))),
		},
		{
			name: "reviewed commit missing",
			mod: func(_ *testing.T, w *world, _ *run.Dir, st *run.State, _ *Deps) {
				w.repo.lacking = st.Reviewed
			},
			wantErr: fmt.Sprintf("%s, the commit round 2's review read, is not in this repository, and a fix starts from it: the run cannot be reopened. kingpin ship starts a new run",
				short(sha("fix: round 1"))),
		},
		{
			name: "resolve base error",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.resolveRefErrFor = "refs/heads/main"
				w.repo.resolveRefErr = errors.New("base boom")
			},
			wantErr: "refs/heads/main names no commit: base boom",
		},
		{
			name: "empty base",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.resolveEmpty = true
			},
			wantErr: "refs/heads/main names no commit",
		},
		{
			name: "ancestor error",
			mod: func(_ *testing.T, w *world, _ *run.Dir, st *run.State, _ *Deps) {
				w.repo.ancestorErrFor = st.Reviewed
				w.repo.ancestorErr = errors.New("ancestor boom")
			},
			wantErr: "ancestor boom",
		},
		{
			name:     "nothing to do",
			words:    []string{"none"},
			mod:      func(*testing.T, *world, *run.Dir, *run.State, *Deps) {},
			contains: []string{"and kingpin/1-do-x (local) merges cleanly into main"},
		},
		{
			name: "merge tree error",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.mergeTreeErr = errors.New("merge tree boom")
			},
			contains: []string{"merge tree boom"},
		},
		{
			name:     "on another commit",
			restored: true,
			mod: func(t *testing.T, w *world, _ *run.Dir, _ *run.State, deps *Deps) {
				deps.RestoreWorktree = func(_ context.Context, st *run.State) (string, error) {
					w.mu.Lock()
					w.restored++
					w.mu.Unlock()
					return sha("elsewhere"), os.MkdirAll(st.Worktree, 0o700)
				}
			},
			contains: []string{
				"A fix starts clean, from the commit that review read",
				"move what differs out of the worktree, to a branch of its own or a stash, leave the worktree at " + short(sha("fix: round 1")) + " with nothing uncommitted, and reopen the run again, or start a new run with kingpin review kingpin/1-do-x --base main",
				"the branch kingpin/1-do-x holds the work, and stays",
			},
		},
		{
			name:     "uncommitted changes",
			restored: true,
			kept:     true,
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.dirty = " M a.go\n"
			},
			contains: []string{
				" M a.go",
				"move what differs out of the worktree, to a branch of its own or a stash, leave the worktree at " + short(sha("fix: round 1")) + " with nothing uncommitted, and reopen the run again, or start a new run with kingpin review kingpin/1-do-x --base main",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyLocalRun(t, w)
				before, err := os.ReadFile(d.File("run.json"))
				if err != nil {
					t.Fatal(err)
				}
				deps := w.deps()
				c.mod(t, w, d, st, &deps)
				fetches, pushes := w.repo.fetchCalls, w.repo.pushCalls
				remoteSHAs := len(w.repo.remoteSHAs)
				words := c.words
				if words == nil {
					words = SplitPicks("low")
				}
				_, err = Reopen(t.Context(), d, st, deps, words, "")
				if err == nil {
					t.Fatal("Reopen succeeded")
				}
				wantErr := strings.ReplaceAll(c.wantErr, "<wt>", w.wt)
				if wantErr != "" && err.Error() != wantErr {
					t.Errorf("error %q, want %q", err, wantErr)
				}
				for _, want := range c.contains {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q lacks %q", err, want)
					}
				}
				for _, re := range []*regexp.Regexp{
					regexp.MustCompile(`origin`),
					regexp.MustCompile(`push`),
					regexp.MustCompile(`pull request`),
					regexp.MustCompile(`\bPR\b`),
				} {
					if re.MatchString(err.Error()) {
						t.Errorf("local refusal matches %s: %q", re, err)
					}
				}
				after, err := os.ReadFile(d.File("run.json"))
				if err != nil {
					t.Fatal(err)
				}
				if string(after) != string(before) {
					t.Errorf("run.json changed:\n%s\nwas\n%s", after, before)
				}
				if n := len(eventsOf(t, d, KindReopened)); n != 0 {
					t.Errorf("%d reopen events", n)
				}
				wantRestored := 0
				if c.restored {
					wantRestored = 1
				}
				if w.restored != wantRestored {
					t.Errorf("restored %d times, want %d", w.restored, wantRestored)
				}
				if _, err := os.Stat(w.wt); (err == nil) != c.kept {
					if c.kept {
						t.Error("the worktree of a dirty local run was removed")
					} else {
						t.Error("a worktree was left behind")
					}
				}
				if c.restored && !c.kept && w.removed != 2 {
					t.Errorf("worktree removed %d times, want 2", w.removed)
				}
				if !c.gone && w.repo.branchDeleted() {
					t.Error("the local branch was deleted")
				}
				if w.repo.fetchCalls != fetches || w.repo.pushCalls != pushes || len(w.repo.remoteSHAs) != remoteSHAs {
					t.Errorf("origin calls grew: fetches %d->%d, pushes %d->%d, remoteSHAs %d->%d",
						fetches, w.repo.fetchCalls, pushes, w.repo.pushCalls, remoteSHAs, len(w.repo.remoteSHAs))
				}
			})
		})
	}
}

// A merged local run cannot be reopened, and the refusal names the branch and
// base without saying origin.
func TestCanReopenALocalRunThatMerged(t *testing.T) {
	st := &run.State{
		ID: "r-1", Code: "K7QX", Kind: run.KindShip, Publish: run.PublishLocal,
		Status: run.Ended, Ready: true, Branch: "kingpin/1-do-x",
		Merged: &run.Merge{Base: "main"},
	}
	want := "run K7QX is merged (kingpin/1-do-x into main), so there is nothing to reopen"
	if got := CanReopen(st); got != want {
		t.Errorf("CanReopen(merged local) = %q, want %q", got, want)
	}
}
