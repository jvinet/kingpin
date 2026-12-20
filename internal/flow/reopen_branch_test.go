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

	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// Reopening a branch run reads origin's branch rather than a pull request,
// makes the worktree again, and runs the fix and a review after it.
func TestReopenABranchRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		readyCommit := st.Reviewed
		leads, reviewers := len(w.prompts["lead"]), len(w.prompts["reviewer"])
		fetches, remoteSHAs, mergeTrees := w.repo.fetches, len(w.repo.remoteSHAs), len(w.repo.mergeTrees)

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
		if w.repo.fetches <= fetches {
			t.Errorf("no fetch of main: %d, was %d", w.repo.fetches, fetches)
		}
		if len(w.repo.remoteSHAs) != remoteSHAs+1 || w.repo.remoteSHAs[len(w.repo.remoteSHAs)-1] != st.Branch {
			t.Errorf("RemoteSHA calls = %v, want one for %s", w.repo.remoteSHAs, st.Branch)
		}
		if len(w.repo.mergeTrees) != mergeTrees+1 || w.repo.mergeTrees[len(w.repo.mergeTrees)-1] != w.repo.base+" "+readyCommit {
			t.Errorf("MergeTree calls = %v, want last %q", w.repo.mergeTrees, w.repo.base+" "+readyCommit)
		}
		re := eventsOf(t, d, KindReopened)
		if len(re) != 1 || !strings.Contains(re[0].Text, "R2-F1 [low]") || strings.Contains(re[0].Text, "pull request") || re[0].Step != StepFix || re[0].Round != 2 {
			t.Errorf("reopen events: %+v", re)
		}

		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s in round %d: %s", st.Status, st.Round, st.Reason)
		}
		if want := "ready to merge: " + st.Branch + " on origin, round 3"; st.Reason != want {
			t.Errorf("reason %q, want %q", st.Reason, want)
		}
		for i, p := range w.prompts["lead"][leads:] {
			checkBranchPrompt(t, fmt.Sprintf("lead prompt after reopen %d", i), p)
		}
		for i, p := range w.prompts["reviewer"][reviewers:] {
			checkBranchPrompt(t, fmt.Sprintf("reviewer prompt after reopen %d", i), p)
		}
		desc, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(desc), "pull request") {
			t.Errorf("description names a pull request:\n%s", desc)
		}
	})
}

// Reopening a branch run for a request records the decision with the
// branch's wording and puts it in description.md.
func TestReopenABranchRunForARequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		if _, err := Reopen(t.Context(), d, st, w.deps(), []string{"none"}, "rename X"); err != nil {
			t.Fatal(err)
		}
		st = w.state(d)
		want := run.Decision{
			Decision: "After round 2's review found the branch ready, a person asked for this: rename X",
			By:       run.ByPerson,
		}
		if len(st.Decisions) == 0 || st.Decisions[len(st.Decisions)-1] != want {
			t.Errorf("decisions %+v, want last %+v", st.Decisions, want)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after the fix: %s: %s", st.Status, st.Reason)
		}
		desc, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(desc), want.Decision) {
			t.Errorf("description lacks %q:\n%s", want.Decision, desc)
		}
	})
}

// A branch reopen fetches origin's branch when the reviewed commit is not in
// the primary checkout yet.
func TestReopenABranchRunFetchesTheReviewedCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		w.repo.lacking = st.Reviewed
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		if w.repo.branchFetches != 1 {
			t.Errorf("%d branch fetches, want 1", w.repo.branchFetches)
		}
		if w.repo.lacking != "" {
			t.Errorf("lacking is still %q", w.repo.lacking)
		}
	})
}

// A branch reopen gets its conflict from git merge-tree on the primary
// checkout, and the lead merges the moved base in.
func TestReopenABranchRunWithAConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		moveMain(w)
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
		wantClause := "kingpin/1-do-x on origin conflicts with main at " + short(mainMoved)
		if len(re) != 1 || !strings.Contains(re[0].Text, wantClause) {
			t.Errorf("reopen events %+v, want clause %q", re, wantClause)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after the merge fix: %s: %s", st.Status, st.Reason)
		}
		var fix string
		for _, p := range w.prompts["lead"] {
			if strings.Contains(p, "Merge it in with") {
				fix = p
			}
		}
		if fix == "" {
			t.Errorf("no lead fix prompt holds Merge it in with: %q", w.prompts["lead"])
		}
	})
}

// A branch reopen refuses, changing nothing, before it restores the worktree
// for every check that fails.
func TestReopenABranchRunRefuses(t *testing.T) {
	noPR := func(t *testing.T, err error) {
		t.Helper()
		for _, re := range []*regexp.Regexp{regexp.MustCompile(`(?i)pull request`), regexp.MustCompile(`\bPR\b`)} {
			if re.MatchString(err.Error()) {
				t.Errorf("error %q matches %s", err, re)
			}
		}
	}
	moved := sha("branch moved on")
	mainHolds := func(t *testing.T, w *world, st *run.State) {
		t.Helper()
		m := sha("main holds the branch")
		w.repo.mu.Lock()
		w.repo.origin = m
		if w.repo.parents == nil {
			w.repo.parents = map[string][]string{}
		}
		w.repo.parents[m] = []string{w.repo.base, st.Reviewed}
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
	}{
		{
			name: "branch moved",
			mod: func(_ *testing.T, w *world, _ *run.Dir, st *run.State, _ *Deps) {
				w.repo.remote[st.Branch] = moved
			},
			wantErr: fmt.Sprintf("origin's %s is at %s, and round 2's review read %s: a fix starts from the code that review read. git push --force-with-lease=refs/heads/%s:%s origin %s:refs/heads/%s puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now",
				"kingpin/1-do-x", short(moved), short(sha("fix: round 1")), "kingpin/1-do-x", moved, sha("fix: round 1"), "kingpin/1-do-x"),
		},
		{
			name: "branch gone",
			mod: func(_ *testing.T, w *world, _ *run.Dir, st *run.State, _ *Deps) {
				delete(w.repo.remote, st.Branch)
			},
			wantErr: fmt.Sprintf("origin has no branch %s: a fix starts from %s, the commit round 2's review read, on origin's %s. git push origin %s:refs/heads/%s puts it back",
				"kingpin/1-do-x", short(sha("fix: round 1")), "kingpin/1-do-x", sha("fix: round 1"), "kingpin/1-do-x"),
		},
		{
			name: "merged",
			mod:  func(t *testing.T, w *world, d *run.Dir, st *run.State, deps *Deps) { mainHolds(t, w, st) },
			wantErr: fmt.Sprintf("origin's main already holds %s, the commit round 2's review read: kingpin/1-do-x is merged, so there is nothing to fix",
				short(sha("fix: round 1"))),
		},
		{
			name: "merged and branch gone",
			mod: func(t *testing.T, w *world, d *run.Dir, st *run.State, deps *Deps) {
				mainHolds(t, w, st)
				delete(w.repo.remote, st.Branch)
			},
			wantErr: fmt.Sprintf("origin's main already holds %s, the commit round 2's review read: kingpin/1-do-x is merged, so there is nothing to fix",
				short(sha("fix: round 1"))),
		},
		{
			name:     "nothing to do",
			words:    []string{"none"},
			mod:      func(*testing.T, *world, *run.Dir, *run.State, *Deps) {},
			contains: []string{"and kingpin/1-do-x on origin merges cleanly into main"},
		},
		{
			name: "fetch error",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.fetchErr = errors.New("fetch boom")
			},
			wantErr: "fetching main to reopen the run: fetch boom",
		},
		{
			name: "resolve base error",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.resolveErr = errors.New("base boom")
			},
			wantErr: "origin/main names no commit after a fetch: base boom",
		},
		{
			name: "empty base",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.resolveEmpty = true
			},
			wantErr: "origin/main names no commit after a fetch",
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
			name: "branch fetch error",
			mod: func(_ *testing.T, w *world, _ *run.Dir, st *run.State, _ *Deps) {
				w.repo.lacking = st.Reviewed
				w.repo.branchFetchErr = errors.New("branch fetch boom")
			},
			wantErr: "fetching origin's kingpin/1-do-x for the fix: branch fetch boom",
		},
		{
			name: "reviewed resolve error after fetch",
			mod: func(_ *testing.T, w *world, _ *run.Dir, st *run.State, _ *Deps) {
				w.repo.resolveRefErrFor = st.Reviewed
				w.repo.resolveRefErr = errors.New("reviewed resolve boom")
			},
			wantErr: fmt.Sprintf("resolving %s, the commit round 2's review read, after fetching origin's kingpin/1-do-x: reviewed resolve boom", short(sha("fix: round 1"))),
		},
		{
			name: "remote sha error",
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, _ *Deps) {
				w.repo.remoteSHAErr = errors.New("remote boom")
			},
			wantErr: "remote boom",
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
			mod: func(_ *testing.T, w *world, _ *run.Dir, _ *run.State, deps *Deps) {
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
				d, st := readyBranchRun(t, w)
				before, err := os.ReadFile(d.File("run.json"))
				if err != nil {
					t.Fatal(err)
				}
				deps := w.deps()
				c.mod(t, w, d, st, &deps)
				words := c.words
				if words == nil {
					words = SplitPicks("low")
				}
				_, err = Reopen(t.Context(), d, st, deps, words, "")
				if err == nil {
					t.Fatal("Reopen succeeded")
				}
				if c.wantErr != "" && err.Error() != c.wantErr {
					t.Errorf("error %q, want %q", err, c.wantErr)
				}
				for _, want := range c.contains {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q lacks %q", err, want)
					}
				}
				if (c.name == "on another commit" || c.name == "uncommitted changes") && strings.Contains(err.Error(), "push") {
					t.Errorf("branch worktree error tells the person to push: %q", err)
				}
				noPR(t, err)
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
						t.Error("the worktree of a dirty branch run was removed")
					} else {
						t.Error("a worktree was left behind")
					}
				}
				if c.restored && !c.kept && w.removed != 2 {
					t.Errorf("worktree removed %d times, want 2", w.removed)
				}
			})
		})
	}
}

func TestReopenedStringNoPR(t *testing.T) {
	low := review.Finding{ID: "R2-F1", Severity: "low"}
	for _, c := range []struct {
		name string
		r    Reopened
		want string
	}{
		{"conflict alone", Reopened{Base: "main", Conflict: "abc", NoPR: true}, "merges main in, which the branch conflicts with"},
		{"all three", Reopened{Picked: []review.Finding{low}, Request: "rename X", Base: "main", Conflict: "abc", NoPR: true},
			"fixes R2-F1 [low], does what you asked and merges main in, which the branch conflicts with"},
		{"pr conflict", Reopened{Base: "main", Conflict: "abc"}, "merges main in, which the PR conflicts with"},
		{"pr all three", Reopened{Picked: []review.Finding{low}, Request: "rename X", Base: "main", Conflict: "abc"},
			"fixes R2-F1 [low], does what you asked and merges main in, which the PR conflicts with"},
	} {
		if got := c.r.String(); got != c.want {
			t.Errorf("%s: String() = %q, want %q", c.name, got, c.want)
		}
	}
}
