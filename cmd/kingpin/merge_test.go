package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/github"
	"github.com/pinpredict/kingpin/internal/run"
)

// shipToReady ships a local issue to a ready verdict in round 1, and returns
// the run.
func shipToReady(t *testing.T) (*run.Dir, *run.State) {
	t.Helper()
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s"); code != 0 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Reviewed == "" {
		t.Fatalf("status %s, ready %v, reviewed %q: %s", st.Status, st.Ready, st.Reviewed, st.Reason)
	}
	return dir, st
}

// The view's :merge, in the process that ran the run, merges the PR as the
// ready review read it, by the person's default method on GitHub, with the
// branch kingpin made: origin's main gets the work, and the run records the
// merge, which status, watch and resume then show.
func TestTheViewMergesAReadyRun(t *testing.T) {
	e := newEnv(t)
	dir, st := shipToReady(t)
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	// The view's loop has returned: a loop on the ended run returns at once.
	returns := make(loopReturns, 1)
	fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(&github.Client{Slug: st.Slug}, nil), ui: returns}
	l, err := flow.New(dir, fg.deps)
	if err != nil {
		t.Fatal(err)
	}
	fg.mu.Lock()
	fg.start(l)
	fg.mu.Unlock()
	<-returns
	said, err := fg.merge()
	main := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
	what := "https://github.com/o/r/pull/1 into main by squash, as " + main[:10]
	if err != nil || said != "Merged "+what+"." {
		ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Fatalf("merge: %q, %v\ngh calls:\n%s", said, err, ghLog)
	}
	ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
	if want := "pr merge 1 --repo o/r --squash --match-head-commit " + st.Reviewed + " --delete-branch\n"; !strings.Contains(string(ghLog), want) {
		t.Errorf("gh was not called with %q:\n%s", want, ghLog)
	}
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "show", "main:feature.txt"); got == "" {
		t.Error("origin's main lacks feature.txt")
	}
	if refs := sh(t, e.primary, "git", "--git-dir", e.origin, "branch", "--list", st.Branch); refs != "" {
		t.Errorf("origin still has the branch: %q", refs)
	}

	st, err = dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Reason != "merged: "+what || st.Merged == nil || st.Merged.Commit != main {
		t.Errorf("the run: %s, ready %v, merged %+v: %s", st.Status, st.Ready, st.Merged, st.Reason)
	}
	// As the view closes, the run it reports is the merged one, not the
	// one its loop last held.
	if final, _ := fg.close(); final.Reason != "merged: "+what {
		t.Errorf("the view closes on a run whose reason is %q", final.Reason)
	}
	lock.Release()
	if code, out := kingpin(t, "status", "--run", st.Code); code != 0 || !strings.Contains(out, "merged: "+what) {
		t.Errorf("status: exit %d:\n%s", code, out)
	}
	if code, out := kingpin(t, "watch", "--run", st.Code, "--plain", "--no-follow"); code != 0 || !strings.Contains(out, "MERGE   a person merged "+what) {
		t.Errorf("watch: exit %d:\n%s", code, out)
	}
	// Nothing goes on with a merged run, and kingpin says nothing of --fix.
	if code, out := kingpin(t, "resume", "--run", st.Code); code != 1 || !strings.Contains(out, "has ended (merged: ") || strings.Contains(out, "--fix") {
		t.Errorf("resume: exit %d:\n%s", code, out)
	}
	if code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "all"); code != 1 || !strings.Contains(out, "PR is merged (https://github.com/o/r/pull/1), so there is nothing to reopen") {
		t.Errorf("resume --fix: exit %d:\n%s", code, out)
	}
	if _, err := (&foreground{ctx: t.Context(), dir: dir, deps: fg.deps}).merge(); err == nil || !strings.Contains(err.Error(), "PR is merged") {
		t.Errorf("a second merge: %v", err)
	}
	if n := strings.Count(string(ghLog), "pr merge "); n != 1 {
		t.Errorf("gh merged %d times", n)
	}
}

// A merge that has begun when the person leaves the view goes on, and the
// run records it: GitHub may have merged by then. One that has not begun is
// refused, and so is one while a loop runs.
func TestTheViewsMergeOutlastsTheView(t *testing.T) {
	newEnv(t)
	dir, st := shipToReady(t)
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	deps := loopDeps(&github.Client{Slug: st.Slug}, nil)
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	for name, c := range map[string]struct {
		fg   *foreground
		want string
	}{
		"a loop runs":       {&foreground{ctx: ctx, dir: dir, deps: deps, running: true}, "the run's loop has not returned yet"},
		"the view has gone": {&foreground{ctx: ctx, dir: dir, deps: deps, closed: true}, "the view is closing"},
	} {
		if _, err := c.fg.merge(); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}

	gate := t.TempDir()
	t.Setenv("FAKE_MERGE_GATE", gate)
	fg := &foreground{ctx: ctx, dir: dir, deps: deps}
	type result struct {
		said string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		said, err := fg.merge()
		done <- result{said, err}
	}()
	// gh is merging: the person leaves the view, which cancels its context.
	waitForFile(t, filepath.Join(gate, "merging"))
	leave()
	if err := os.WriteFile(filepath.Join(gate, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || !strings.HasPrefix(r.said, "Merged https://github.com/o/r/pull/1 into main by squash") {
		t.Fatalf("the merge: %q, %v", r.said, r.err)
	}
	if st, err := dir.Load(); err != nil || st.Merged == nil {
		t.Errorf("the run does not record the merge: %v", err)
	}
	if _, err := fg.merge(); err == nil || err.Error() != "the view is closing" {
		t.Errorf("a merge after the view left: %v", err)
	}
}

// waitForFile waits until path exists, as the state a fake reached.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
	}
}
