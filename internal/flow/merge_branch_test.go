package flow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/run"
)

// readyBranchRun runs a branch run to a ready verdict in round 2, with
// belowTheGate's findings left open, at --max-rounds 2.
func readyBranchRun(t *testing.T, w *world) (*run.Dir, *run.State) {
	t.Helper()
	w.noGH = true
	w.agent.findings = belowTheGate
	d := w.newRun(func(st *run.State) {
		branchRun(st)
		st.Limits.MaxRounds = 2
	})
	st := mustLoop(t, w, d)
	if st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("the branch run is %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
	}
	if st.Reviewed == "" || st.Done == nil || st.Done.Title == "" {
		t.Fatalf("the branch run has Reviewed %q, Done %+v", st.Reviewed, st.Done)
	}
	if _, err := os.Stat(w.wt); err == nil {
		t.Fatal("the run's end left the worktree")
	}
	return d, st
}

// A branch merge of a review run of a branch carries the branch's title in
// its commit message, and keeps the branch on origin.
func TestMergeABranchReviewRunCommitTitle(t *testing.T) {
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
				d, st := readyBranchRun(t, w)
				st.Kind, st.Done, st.Title = run.KindReview, nil, c.title
				if err := d.Save(st); err != nil {
					t.Fatal(err)
				}
				if _, err := Merge(t.Context(), d, st, w.deps()); err != nil {
					t.Fatal(err)
				}
				w.repo.mu.Lock()
				trees := slices.Clone(w.repo.commitTrees)
				deletes := slices.Clone(w.repo.deletes)
				w.repo.mu.Unlock()
				if len(trees) != 1 {
					t.Fatalf("%d CommitTree calls, want 1", len(trees))
				}
				if want := fmt.Sprintf("Merge branch '%s' into main%s", st.Branch, c.tail); trees[0].msg != want {
					t.Errorf("CommitTree message = %q, want %q", trees[0].msg, want)
				}
				if len(deletes) != 0 {
					t.Errorf("DeleteRemoteBranch calls = %+v, want none", deletes)
				}
			})
		})
	}
}

// CanMerge refuses a branch run that has not ended, one that ended without
// a ready verdict, and one that does not record the commit its review read.
func TestCanMergeABranchRunRefuses(t *testing.T) {
	ready := func() *run.State {
		return &run.State{
			ID: "r-1", Branch: "kingpin/1-do-x", Base: "main", Publish: run.PublishBranch,
			Status: run.Ended, Ready: true, Reviewed: sha("reviewed"),
		}
	}
	if why := CanMerge(ready()); why != "" {
		t.Errorf("CanMerge(ready branch) = %q, want \"\"", why)
	}
	for _, c := range []struct {
		name string
		mod  func(*run.State)
		want string
	}{
		{
			name: "not ended",
			mod:  func(st *run.State) { st.Status, st.Ready = run.Running, false },
			want: "run r-1 has not ended: kingpin merges a branch only once a review finds it ready to merge",
		},
		{
			name: "ended not ready",
			mod:  func(st *run.State) { st.Ready, st.Reason = false, "canceled by a person" },
			want: "run r-1 ended without a ready verdict (canceled by a person): kingpin merges only a branch that a review found ready to merge",
		},
		{
			name: "no reviewed commit",
			mod:  func(st *run.State) { st.Reviewed = "" },
			want: "run r-1 does not record the commit its last review read, so kingpin cannot tell that origin's kingpin/1-do-x is still that commit",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := ready()
			c.mod(st)
			if got := CanMerge(st); got != c.want {
				t.Errorf("CanMerge = %q, want %q", got, c.want)
			}
		})
	}
}

// A branch run that ended ready merges with a merge commit kingpin makes
// and pushes to origin's main, deletes the branch, and records the merge.
func TestMergeABranchRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		if why := CanMerge(st); why != "" {
			t.Fatalf("CanMerge: %s", why)
		}
		base := w.repo.base
		said, err := Merge(t.Context(), d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if len(w.repo.commitTrees) != 1 {
			t.Fatalf("%d CommitTree calls, want 1", len(w.repo.commitTrees))
		}
		ct := w.repo.commitTrees[0]
		if want := []string{base, st.Reviewed}; !slices.Equal(ct.parents, want) {
			t.Errorf("CommitTree parents = %v, want %v", ct.parents, want)
		}
		wantMsg := fmt.Sprintf("Merge branch '%s' into main\n\n%s", st.Branch, st.Done.Title)
		if ct.msg != wantMsg {
			t.Errorf("CommitTree message = %q, want %q", ct.msg, wantMsg)
		}
		if len(w.repo.pushCommits) != 1 || w.repo.pushCommits[0].branch != "main" {
			t.Fatalf("PushCommit calls = %+v, want one to main", w.repo.pushCommits)
		}
		commit := w.repo.pushCommits[0].commit
		if w.repo.origin != commit {
			t.Errorf("origin's main is %q, want pushed commit %q", w.repo.origin, commit)
		}
		if len(w.repo.deletes) != 1 || w.repo.deletes[0] != (deleteRemoteCall{st.Branch, st.Reviewed}) {
			t.Errorf("DeleteRemoteBranch calls = %+v, want %s at %s", w.repo.deletes, st.Branch, st.Reviewed)
		}
		if _, ok := w.repo.remote[st.Branch]; ok {
			t.Errorf("origin still has branch %s", st.Branch)
		}
		st = w.state(d)
		what := fmt.Sprintf("%s into main by merge, as %s", st.Branch, short(commit))
		if said != "Merged "+what+"." {
			t.Errorf("said %q, want %q", said, "Merged "+what+".")
		}
		if m := st.Merged; m == nil || m.At.IsZero() || *m != (run.Merge{At: m.At, Base: "main", Commit: commit, Method: "merge"}) {
			t.Errorf("merged %+v", m)
		}
		if st.Reason != "merged: "+what {
			t.Errorf("reason %q, want %q", st.Reason, "merged: "+what)
		}
		ev := eventsOf(t, d, KindMerged)
		if len(ev) != 1 || ev[0].Text != "a person merged "+what || ev[0].Step != StepReview || ev[0].Round != 2 {
			t.Errorf("merge events: %+v", ev)
		}
	})
}

// When the reviewed commit is not in the primary checkout, a branch merge
// fetches origin's branch and goes on.
func TestMergeABranchRunFetchesTheReviewedCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		w.repo.lacking = st.Reviewed
		if _, err := Merge(t.Context(), d, st, w.deps()); err != nil {
			t.Fatal(err)
		}
		if w.repo.branchFetches != 1 {
			t.Errorf("%d branch fetches, want 1", w.repo.branchFetches)
		}
		if w.repo.lacking != "" {
			t.Errorf("lacking is still %q", w.repo.lacking)
		}
		if after := w.state(d); after.Merged == nil || after.Merged.Method != "merge" {
			t.Errorf("merged %+v", after.Merged)
		}
	})
}

// A failing deletion of the branch after the merge is a warning, not a
// failed merge, and the run names the delete command.
func TestMergeABranchRunWarnsWhenBranchDeletionFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		w.repo.deleteRemoteErr = errors.New("delete boom")
		said, err := Merge(t.Context(), d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		want := " Deleting origin's " + st.Branch + " then failed: delete boom; git push origin --delete " + st.Branch + " deletes it."
		if !strings.HasSuffix(said, want) {
			t.Errorf("said %q, want it to end %q", said, want)
		}
		if after := w.state(d); after.Merged == nil || after.Merged.Method != "merge" {
			t.Errorf("merged %+v", after.Merged)
		}
		if got := w.repo.remote[st.Branch]; got != st.Reviewed {
			t.Errorf("origin's branch is %q, want %q", got, st.Reviewed)
		}
		warn := eventsOf(t, d, KindWarning)
		if len(warn) != 1 || warn[0].Text != "deleting origin's "+st.Branch+" after the merge failed: delete boom" {
			t.Errorf("warnings: %+v", warn)
		}
	})
}

// A branch merge whose run.json save fails reports the save error and logs
// no merged event.
func TestMergeABranchRunReportsSaveFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		swapped := false
		deps := w.deps()
		deps.Crash = func(point string) {
			if point != "merge:deleted" || swapped {
				return
			}
			swapped = true
			path := d.File("run.json")
			if err := os.Remove(path); err != nil {
				t.Fatalf("removing run.json: %v", err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatalf("making run.json a directory: %v", err)
			}
			if err := os.WriteFile(filepath.Join(path, "keep"), []byte("x"), 0o600); err != nil {
				t.Fatalf("filling run.json's directory: %v", err)
			}
		}
		_, err := Merge(t.Context(), d, st, deps)
		if err == nil {
			t.Fatal("Merge succeeded despite the run.json save failure")
		}
		if !swapped {
			t.Fatal("Merge never reached the merge:deleted crash point")
		}
		wantPrefix := st.Branch + " into " + st.Base + " is merged, and recording it in run.json failed: "
		if !strings.HasPrefix(err.Error(), wantPrefix) {
			t.Errorf("error %q does not start with %q", err, wantPrefix)
		}
		inner := errors.Unwrap(err)
		if inner == nil || err.Error() != wantPrefix+inner.Error() {
			t.Errorf("error %q is not %q followed by the save error %v", err, wantPrefix, inner)
		}
		if n := len(eventsOf(t, d, KindMerged)); n != 0 {
			t.Errorf("a failed save recorded %d merged events: %+v", n, eventsOf(t, d, KindMerged))
		}
	})
}

// A branch merge refuses before committing anything, and changes nothing,
// for every failed check. A push rejected because origin's main moved leaves
// the run unmerged, and a second merge merges onto the moved main.
func TestMergeABranchRunRefuses(t *testing.T) {
	noPR := func(t *testing.T, err error) {
		t.Helper()
		for _, re := range []*regexp.Regexp{regexp.MustCompile(`(?i)pull request`), regexp.MustCompile(`\bPR\b`)} {
			if re.MatchString(err.Error()) {
				t.Errorf("error %q matches %s", err, re)
			}
		}
	}
	moved := sha("main moved on")
	cases := []struct {
		name            string
		mod             func(w *world, st *run.State)
		wantErr         string
		wantContains    []string
		wantCommitTrees int
		after           func(t *testing.T, w *world, d *run.Dir, st *run.State)
	}{
		{
			name: "branch moved",
			mod: func(w *world, st *run.State) {
				w.repo.remote[st.Branch] = sha("branch moved on")
			},
			wantErr: `origin's kingpin/1-do-x is at ` + short(sha("branch moved on")) + `, and round 2's review read ` + short(sha("fix: round 1")) + `: kingpin merges only the code a review found ready. git push --force-with-lease=refs/heads/kingpin/1-do-x:` + sha("branch moved on") + ` origin ` + sha("fix: round 1") + `:refs/heads/kingpin/1-do-x puts it back, or kingpin review kingpin/1-do-x --base main starts a new run on the branch as it is now`,
		},
		{
			name: "branch gone",
			mod: func(w *world, st *run.State) {
				delete(w.repo.remote, st.Branch)
			},
			wantErr: `origin has no branch kingpin/1-do-x, and origin's main does not hold ` + short(sha("fix: round 1")) + `, the commit round 2's review read: kingpin merges only the code a review found ready`,
		},
		{
			name: "conflict",
			mod: func(w *world, _ *run.State) {
				w.repo.conflict = true
				w.repo.origin = moved
			},
			wantErr: `kingpin/1-do-x conflicts with main at ` + short(moved) + ` on origin, so kingpin cannot merge it: :fix reopens the run, the lead merges main in, and a review of the merge follows`,
		},
		{
			name:    "fetch error",
			mod:     func(w *world, _ *run.State) { w.repo.fetchErr = errors.New("fetch boom") },
			wantErr: "fetching main to merge kingpin/1-do-x into it: fetch boom",
		},
		{
			name:    "resolve base error",
			mod:     func(w *world, _ *run.State) { w.repo.resolveErr = errors.New("base boom") },
			wantErr: "origin/main names no commit after a fetch: base boom",
		},
		{
			name:    "empty base",
			mod:     func(w *world, _ *run.State) { w.repo.resolveEmpty = true },
			wantErr: "origin/main names no commit after a fetch",
		},
		{
			name: "ancestor error",
			mod: func(w *world, st *run.State) {
				w.repo.ancestorErrFor = st.Reviewed
				w.repo.ancestorErr = errors.New("ancestor boom")
			},
			wantErr: "ancestor boom",
		},
		{
			name: "branch fetch error",
			mod: func(w *world, st *run.State) {
				w.repo.lacking = st.Reviewed
				w.repo.branchFetchErr = errors.New("branch fetch boom")
			},
			wantErr: "fetching origin's kingpin/1-do-x to merge it: branch fetch boom",
		},
		{
			name: "reviewed resolve error after fetch",
			mod: func(w *world, st *run.State) {
				w.repo.resolveRefErrFor = st.Reviewed
				w.repo.resolveRefErr = errors.New("reviewed resolve boom")
			},
			wantErr: fmt.Sprintf("resolving %s, the commit round 2's review read, after fetching origin's kingpin/1-do-x: reviewed resolve boom", short(sha("fix: round 1"))),
		},
		{
			name:            "commit tree error",
			mod:             func(w *world, _ *run.State) { w.repo.commitTreeErr = errors.New("commit tree boom") },
			wantErr:         "creating the merge commit of kingpin/1-do-x into main: commit tree boom",
			wantCommitTrees: 1,
		},
		{
			name:    "remote sha error",
			mod:     func(w *world, _ *run.State) { w.repo.remoteSHAErr = errors.New("remote boom") },
			wantErr: "remote boom",
		},
		{
			name:    "merge tree error",
			mod:     func(w *world, _ *run.State) { w.repo.mergeTreeErr = errors.New("merge tree boom") },
			wantErr: "merge tree boom",
		},
		{
			name: "push rejected",
			mod: func(w *world, st *run.State) {
				w.repo.onPushCommit = func() {
					w.repo.mu.Lock()
					w.repo.origin = moved
					w.repo.mu.Unlock()
				}
			},
			wantContains:    []string{"pushing the merge commit ", "kingpin changed nothing", "may have moved"},
			wantCommitTrees: 1,
			after: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				t.Helper()
				if got := w.repo.remote[st.Branch]; got != st.Reviewed {
					t.Errorf("origin's branch is %q, want Reviewed %q", got, st.Reviewed)
				}
				w.repo.mu.Lock()
				w.repo.onPushCommit = nil
				w.repo.mu.Unlock()
				if _, err := Merge(t.Context(), d, w.state(d), w.deps()); err != nil {
					t.Fatalf("second merge: %v", err)
				}
				if len(w.repo.pushCommits) != 2 {
					t.Fatalf("%d push commits, want 2", len(w.repo.pushCommits))
				}
				commit := w.repo.pushCommits[1].commit
				if ps := w.repo.parents[commit]; len(ps) == 0 || ps[0] != moved {
					t.Errorf("second merge commit's parents = %v, want first parent %s", ps, moved)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyBranchRun(t, w)
				reason := st.Reason
				c.mod(w, st)
				_, err := Merge(t.Context(), d, st, w.deps())
				if err == nil {
					t.Fatal("merge succeeded")
				}
				if c.wantErr != "" && err.Error() != c.wantErr {
					t.Errorf("error %q, want %q", err, c.wantErr)
				}
				for _, want := range c.wantContains {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q lacks %q", err, want)
					}
				}
				noPR(t, err)
				if len(w.repo.commitTrees) != c.wantCommitTrees {
					t.Errorf("%d CommitTree calls, want %d", len(w.repo.commitTrees), c.wantCommitTrees)
				}
				for _, pc := range w.repo.pushCommits {
					if w.repo.origin == pc.commit {
						t.Errorf("a PushCommit succeeded: %+v", pc)
					}
				}
				after := w.state(d)
				if after.Merged != nil || after.Reason != reason {
					t.Errorf("the run changed: merged %+v, reason %q", after.Merged, after.Reason)
				}
				if c.after != nil {
					c.after(t, w, d, st)
				}
			})
		})
	}
}

// A branch whose reviewed commit origin's main already holds is recorded as
// merged, with no method and no commit; a branch still on origin is named
// with its delete command.
func TestMergeFindsABranchRunMerged(t *testing.T) {
	setup := func(t *testing.T) (*world, *run.Dir, *run.State, string) {
		t.Helper()
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		m := sha("main already merged the branch")
		w.repo.mu.Lock()
		w.repo.origin = m
		if w.repo.parents == nil {
			w.repo.parents = map[string][]string{}
		}
		w.repo.parents[m] = []string{w.repo.base, st.Reviewed}
		w.repo.mu.Unlock()
		return w, d, st, m
	}
	t.Run("branch gone", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w, d, st, _ := setup(t)
			delete(w.repo.remote, st.Branch)
			said, err := Merge(t.Context(), d, st, w.deps())
			if err != nil {
				t.Fatal(err)
			}
			want := st.Branch + " was already merged into main on origin: the run records it."
			if said != want {
				t.Errorf("said %q, want %q", said, want)
			}
			after := w.state(d)
			if m := after.Merged; m == nil || m.At.IsZero() || *m != (run.Merge{At: m.At, Base: "main"}) {
				t.Errorf("merged %+v", m)
			}
			ev := eventsOf(t, d, KindMerged)
			if len(ev) != 1 || ev[0].Text != "found merged on origin: "+st.Branch+" into main" {
				t.Errorf("merge events: %+v", ev)
			}
			if len(w.repo.commitTrees) != 0 || len(w.repo.pushCommits) != 0 {
				t.Errorf("CommitTree %+v, PushCommit %+v; want none", w.repo.commitTrees, w.repo.pushCommits)
			}
		})
	})
	t.Run("branch still there", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w, d, st, _ := setup(t)
			said, err := Merge(t.Context(), d, st, w.deps())
			if err != nil {
				t.Fatal(err)
			}
			if want := " origin still has " + st.Branch + ": git push origin --delete " + st.Branch + " deletes it."; !strings.HasSuffix(said, want) {
				t.Errorf("said %q, want it to end %q", said, want)
			}
		})
	})
}

// A merged branch run refuses another merge and a reopen, from merged alone,
// changing nothing.
func TestAMergedBranchRunRefusesMergeAndFix(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		if _, err := Merge(t.Context(), d, st, w.deps()); err != nil {
			t.Fatal(err)
		}
		after := w.state(d)
		path := d.File("run.json")
		beforeJSON, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		r := w.repo
		r.mu.Lock()
		before := struct {
			fetches, branchFetches            int
			ancestors, remoteSHAs, mergeTrees []string
			commitTrees                       []commitTreeCall
			pushCommits                       []pushCommitCall
			deletes                           []deleteRemoteCall
		}{
			fetches: r.fetches, branchFetches: r.branchFetches,
			ancestors:   append([]string(nil), r.ancestors...),
			remoteSHAs:  append([]string(nil), r.remoteSHAs...),
			mergeTrees:  append([]string(nil), r.mergeTrees...),
			commitTrees: append([]commitTreeCall(nil), r.commitTrees...),
			pushCommits: append([]pushCommitCall(nil), r.pushCommits...),
			deletes:     append([]deleteRemoteCall(nil), r.deletes...),
		}
		r.mu.Unlock()

		wantMerge := fmt.Sprintf("run r-1 is merged: %s went into main on origin, as %s", after.Branch, short(after.Merged.Commit))
		if why := CanMerge(after); why != wantMerge {
			t.Errorf("CanMerge = %q, want %q", why, wantMerge)
		}
		if _, err := Merge(t.Context(), d, after, w.deps()); err == nil || err.Error() != wantMerge {
			t.Errorf("Merge after merge = %v, want %q", err, wantMerge)
		}
		wantReopen := fmt.Sprintf("run r-1 is merged (%s into main on origin), so there is nothing to reopen", after.Branch)
		if _, err := Reopen(t.Context(), d, after, w.deps(), []string{"all"}, ""); err == nil || err.Error() != wantReopen {
			t.Errorf("Reopen after merge = %v, want %q", err, wantReopen)
		}

		gotJSON, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON) != string(beforeJSON) {
			t.Errorf("run.json changed:\n%s\nwas\n%s", gotJSON, beforeJSON)
		}
		r.mu.Lock()
		now := struct {
			fetches, branchFetches            int
			ancestors, remoteSHAs, mergeTrees []string
			commitTrees                       []commitTreeCall
			pushCommits                       []pushCommitCall
			deletes                           []deleteRemoteCall
		}{
			fetches: r.fetches, branchFetches: r.branchFetches,
			ancestors:   append([]string(nil), r.ancestors...),
			remoteSHAs:  append([]string(nil), r.remoteSHAs...),
			mergeTrees:  append([]string(nil), r.mergeTrees...),
			commitTrees: append([]commitTreeCall(nil), r.commitTrees...),
			pushCommits: append([]pushCommitCall(nil), r.pushCommits...),
			deletes:     append([]deleteRemoteCall(nil), r.deletes...),
		}
		r.mu.Unlock()
		if !reflect.DeepEqual(now, before) {
			t.Errorf("the repository was called:\ngot %+v\nwas %+v", now, before)
		}
	})
}

// A merge killed at any of its three crash points resumes cleanly: exactly
// one push moves origin's main, and the run records the merge.
func TestKillAtEveryMergePoint(t *testing.T) {
	var baselinePoints []string
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		w.points = nil
		w.crashAt = 0
		if _, crashed, err := w.merge(t.Context(), d, st); crashed != "" || err != nil {
			t.Fatalf("baseline merge: crashed %q, err %v", crashed, err)
		}
		baselinePoints = append([]string(nil), w.points...)
		if want := []string{"merge:commit", "merge:pushed", "merge:deleted"}; !slices.Equal(baselinePoints, want) {
			t.Fatalf("crash points = %v, want %v", baselinePoints, want)
		}
	})
	for k := 1; k <= len(baselinePoints); k++ {
		point := baselinePoints[k-1]
		t.Run(point, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyBranchRun(t, w)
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
				if len(w.repo.pushCommits) != 1 {
					t.Errorf("%d PushCommit calls, want 1", len(w.repo.pushCommits))
				}
				if len(w.repo.pushCommits) == 1 {
					pc := w.repo.pushCommits[0]
					if w.repo.origin != pc.commit {
						t.Errorf("origin's main is %q, want pushed commit %q", w.repo.origin, pc.commit)
					}
				}
				switch point {
				case "merge:commit":
					if st.Merged.Method != "merge" || st.Merged.Commit == "" || !strings.HasPrefix(said, "Merged ") {
						t.Errorf("after merge:commit: %q, merged %+v", said, st.Merged)
					}
				case "merge:pushed":
					want := " origin still has " + st.Branch + ": git push origin --delete " + st.Branch + " deletes it."
					if st.Merged.Method != "" || st.Merged.Commit != "" || !strings.HasSuffix(said, want) {
						t.Errorf("after merge:pushed: %q, merged %+v; want hint %q", said, st.Merged, want)
					}
				case "merge:deleted":
					want := st.Branch + " was already merged into main on origin: the run records it."
					if st.Merged.Method != "" || st.Merged.Commit != "" || said != want {
						t.Errorf("after merge:deleted: %q, merged %+v; want %q", said, st.Merged, want)
					}
				}
			})
		})
	}
}
