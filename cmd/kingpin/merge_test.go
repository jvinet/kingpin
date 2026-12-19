package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/run"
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

// openBranchForeground gives the foreground view of a ready run with the
// deps a branch run has: no GitHub.
func openBranchForeground(t *testing.T, dir *run.Dir) (*foreground, *run.Lock) {
	t.Helper()
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	returns := make(loopReturns, 1)
	fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(nil, nil), ui: returns}
	l, err := flow.New(dir, fg.deps)
	if err != nil {
		lock.Release()
		t.Fatal(err)
	}
	fg.mu.Lock()
	fg.start(l)
	fg.mu.Unlock()
	<-returns
	return fg, lock
}

func short10(s string) string {
	if len(s) > 10 {
		return s[:10]
	}
	return s
}

func noPRWords(t *testing.T, err error) {
	t.Helper()
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`(?i)pull request`), regexp.MustCompile(`\bPR\b`)} {
		if re.MatchString(err.Error()) {
			t.Errorf("error %q matches %s", err, re)
		}
	}
}

// The view's :merge on a branch run makes a merge commit with the fetched
// base and the reviewed commit as its parents, pushes it to origin's main,
// deletes the branch, and records the merge. Nothing calls gh, the local
// main is untouched, and a second :merge is refused.
func TestTheViewMergesABranchRun(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	dir, st := shipToReady(t)
	_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
	primaryMain := sh(t, e.primary, "git", "rev-parse", "main")
	originMain := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
	fg, lock := openBranchForeground(t, dir)

	said, err := fg.merge()
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	main := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
	what := st.Branch + " into main by merge, as " + main[:10]
	if said != "Merged "+what+"." {
		t.Errorf("said %q, want %q", said, "Merged "+what+".")
	}
	parents := strings.Fields(sh(t, e.primary, "git", "--git-dir", e.origin, "rev-list", "--parents", "-n", "1", "main"))
	if len(parents) != 3 || parents[0] != main || parents[1] != originMain || parents[2] != st.Reviewed {
		t.Errorf("origin main's parents = %v; want %s %s %s", parents, main, originMain, st.Reviewed)
	}
	wantBody := "Merge branch '" + st.Branch + "' into main\n\n" + st.Done.Title
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "log", "-1", "--format=%B", "main"); got != wantBody {
		t.Errorf("origin main's message = %q, want %q", got, wantBody)
	}
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "show", "main:feature.txt"); got == "" {
		t.Error("origin main lacks feature.txt")
	}
	if refs := sh(t, e.primary, "git", "--git-dir", e.origin, "branch", "--list", st.Branch); refs != "" {
		t.Errorf("origin still has the branch: %q", refs)
	}
	if got := sh(t, e.primary, "git", "rev-parse", "main"); got != primaryMain {
		t.Errorf("the local main moved to %s, want %s", got, primaryMain)
	}
	if status := sh(t, e.primary, "git", "status", "--porcelain"); status != "" {
		t.Errorf("the primary checkout is dirty:\n%s", status)
	}
	merged, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if merged.Merged == nil || merged.Merged.Base != "main" || merged.Merged.Commit != main || merged.Merged.Method != "merge" || merged.Reason != "merged: "+what {
		t.Errorf("recorded merge %+v, reason %q; want commit %s and reason %q", merged.Merged, merged.Reason, main, "merged: "+what)
	}

	if _, err := fg.merge(); err == nil || !strings.Contains(err.Error(), "is merged") {
		t.Errorf("a second merge: %v", err)
	}
	lock.Release()
	if code, out := kingpin(t, "status", "--run", st.Code); code != 0 || !strings.Contains(out, "merged: "+what) {
		t.Errorf("status: exit %d:\n%s", code, out)
	}
	if code, out := kingpin(t, "watch", "--run", st.Code, "--plain", "--no-follow"); code != 0 || !strings.Contains(out, "MERGE   a person merged "+what) {
		t.Errorf("watch: exit %d:\n%s", code, out)
	}
	code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "all")
	if code != 1 || !strings.Contains(out, "is merged ("+st.Branch+" into main on origin), so there is nothing to reopen") || strings.Contains(out, "pull request") {
		t.Errorf("resume --fix: exit %d:\n%s", code, out)
	}
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main"); got != main {
		t.Errorf("origin main changed to %s after refusals, want %s", got, main)
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("a branch merge called gh:\n%s", b)
	}
}

// A branch merge signs the merge commit when commit.gpgSign is true, as
// git merge would.
func TestTheViewMergesABranchRunSigned(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	dir, _ := shipToReady(t)
	signerDir := t.TempDir()
	signer := filepath.Join(signerDir, "gpg")
	script := `#!/bin/sh
echo "called: $*" >> "$(dirname "$0")/gpg.log"
cat >/dev/null
echo "[GNUPG:] SIG_CREATED D 1 8 00 0 FAKE" >&2
printf -- '-----BEGIN PGP SIGNATURE-----\n\nZmFrZQ==\n-----END PGP SIGNATURE-----\n'
`
	if err := os.WriteFile(signer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "config", "commit.gpgSign", "true")
	sh(t, e.primary, "git", "config", "gpg.program", signer)
	sh(t, e.primary, "git", "config", "user.signingkey", "FAKE")
	fg, lock := openBranchForeground(t, dir)
	defer lock.Release()
	if _, err := fg.merge(); err != nil {
		t.Fatalf("merge: %v", err)
	}
	out := sh(t, e.primary, "git", "--git-dir", e.origin, "cat-file", "-p", "main")
	if !strings.Contains(out, "\ngpgsig ") {
		t.Errorf("origin's main merge commit is not signed:\n%s", out)
	}
}

// A branch merge refuses when origin's branch moved or is gone, when the
// reviewed commit conflicts with origin's base, or when origin's main moves
// at the push. A refusal changes nothing, and a second merge after the push
// rejection merges onto the moved main.
func TestTheViewRefusesToMergeABranchRun(t *testing.T) {
	prep := func(t *testing.T) (*env, *run.Dir, *run.State) {
		t.Helper()
		e := newEnv(t)
		branchOrigin(t, e)
		dir, st := shipToReady(t)
		return e, dir, st
	}
	check := func(t *testing.T, e *env, dir *run.Dir, st *run.State, err error, wantMain, wantBranch string) {
		t.Helper()
		if err == nil {
			t.Fatal("merge succeeded, want an error")
		}
		noPRWords(t, err)
		if got := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main"); got != wantMain {
			t.Errorf("origin main = %s, want %s", got, wantMain)
		}
		if got := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/"+st.Branch); got != wantBranch {
			t.Errorf("origin branch = %s, want %s", got, wantBranch)
		}
		after, loadErr := dir.Load()
		if loadErr != nil || after.Merged != nil {
			t.Errorf("the run recorded a merge: %+v, %v", after.Merged, loadErr)
		}
	}

	t.Run("branch moved", func(t *testing.T) {
		e, dir, st := prep(t)
		main := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
		child := sh(t, e.primary, "git", "commit-tree", st.Reviewed+"^{tree}", "-p", st.Reviewed, "-m", "moved on")
		sh(t, e.primary, "git", "push", "--quiet", "origin", child+":refs/heads/"+st.Branch)
		fg, lock := openBranchForeground(t, dir)
		defer lock.Release()
		_, err := fg.merge()
		if err == nil {
			t.Fatal("merge succeeded")
		}
		want := fmt.Sprintf("origin's %s is at %s, and round %d's review read %s: kingpin merges only the code a review found ready. git push --force-with-lease=refs/heads/%s:%s origin %s:refs/heads/%s puts it back, or kingpin review %s --base main starts a new run on the branch as it is now",
			st.Branch, short10(child), st.Round, short10(st.Reviewed), st.Branch, child, st.Reviewed, st.Branch, st.Branch)
		if err.Error() != want {
			t.Errorf("error %q, want %q", err, want)
		}
		check(t, e, dir, st, err, main, child)
		_, hint, ok := strings.Cut(err.Error(), "ready. ")
		if !ok {
			t.Fatalf("refusal lacks the put-back command: %q", err)
		}
		hint, _, ok = strings.Cut(hint, " puts it back")
		if !ok {
			t.Fatalf("refusal lacks the end of the put-back command: %q", err)
		}
		fields := strings.Fields(hint)
		sh(t, e.primary, fields[0], fields[1:]...)
		if got := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/"+st.Branch); got != st.Reviewed {
			t.Errorf("put-back command left origin's branch at %s, want %s", got, st.Reviewed)
		}
		if _, err := fg.merge(); err != nil {
			t.Errorf("second merge after putting the branch back: %v", err)
		}
		sh(t, e.primary, "git", "--git-dir", e.origin, "merge-base", "--is-ancestor", st.Reviewed, "main")
	})

	t.Run("conflict", func(t *testing.T) {
		e, dir, st := prep(t)
		clone := filepath.Join(t.TempDir(), "clone")
		sh(t, filepath.Dir(clone), "git", "clone", "--quiet", e.origin, clone)
		if err := os.WriteFile(filepath.Join(clone, "feature.txt"), []byte("a different feature\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, clone, "git", "add", "feature.txt")
		sh(t, clone, "git", "commit", "--quiet", "-m", "main moved")
		sh(t, clone, "git", "push", "--quiet", "origin", "main")
		main := sh(t, clone, "git", "rev-parse", "main")
		fg, lock := openBranchForeground(t, dir)
		defer lock.Release()
		_, err := fg.merge()
		if err == nil {
			t.Fatal("merge succeeded")
		}
		want := fmt.Sprintf("%s conflicts with main at %s on origin, so kingpin cannot merge it: :fix reopens the run, the lead merges main in, and a review of the merge follows",
			st.Branch, short10(main))
		if err.Error() != want {
			t.Errorf("error %q, want %q", err, want)
		}
		check(t, e, dir, st, err, main, st.Reviewed)
	})

	t.Run("main moves at the push", func(t *testing.T) {
		e, dir, st := prep(t)
		oldMain := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
		moved := sh(t, e.primary, "git", "commit-tree", oldMain+"^{tree}", "-p", oldMain, "-m", "moved main")
		sh(t, e.primary, "git", "push", "--quiet", "origin", moved+":refs/heads/moved")
		marker := filepath.Join(t.TempDir(), "hook-ran")
		hook := filepath.Join(e.origin, "hooks", "pre-receive")
		if err := os.MkdirAll(filepath.Dir(hook), 0o700); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\n" +
			"if [ ! -e '" + marker + "' ]; then\n" +
			"  touch '" + marker + "'\n" +
			"  env -u GIT_QUARANTINE_PATH git update-ref refs/heads/main refs/heads/moved\n" +
			"fi\n" +
			"exit 0\n"
		if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		fg, lock := openBranchForeground(t, dir)
		defer lock.Release()
		_, err := fg.merge()
		if err == nil || !strings.Contains(err.Error(), "kingpin changed nothing") {
			t.Fatalf("merge = %v; want an error saying kingpin changed nothing", err)
		}
		noPRWords(t, err)
		check(t, e, dir, st, err, moved, st.Reviewed)

		if _, err := fg.merge(); err != nil {
			t.Fatalf("merge onto the moved main: %v", err)
		}
		main := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
		parents := strings.Fields(sh(t, e.primary, "git", "--git-dir", e.origin, "rev-list", "--parents", "-n", "1", "main"))
		if len(parents) < 2 || parents[1] != moved {
			t.Errorf("origin main's parents = %v; want first parent %s", parents, moved)
		}
		after, _ := dir.Load()
		if after.Merged == nil || after.Merged.Commit != main {
			t.Errorf("the run did not record merge commit %s: %+v", main, after.Merged)
		}
	})
}

// A merge made by hand with the view's command is recorded as found merged,
// with no method; a branch left on origin is named with the delete command.
func TestTheViewRecordsABranchMergedByHand(t *testing.T) {
	for _, c := range []struct {
		name   string
		delete bool
	}{
		{"branch deleted", true},
		{"branch still there", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			branchOrigin(t, e)
			dir, st := shipToReady(t)
			_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
			sh(t, e.primary, "sh", "-c", flow.MergeByHand(st))
			if c.delete {
				sh(t, e.primary, "git", "push", "--quiet", "origin", "--delete", st.Branch)
			}
			fg, lock := openBranchForeground(t, dir)
			defer lock.Release()
			said, err := fg.merge()
			if err != nil {
				t.Fatal(err)
			}
			want := st.Branch + " was already merged into main on origin: the run records it."
			if !c.delete {
				want += " origin still has " + st.Branch + ": git push origin --delete " + st.Branch + " deletes it."
			}
			if said != want {
				t.Errorf("said %q, want %q", said, want)
			}
			after, err := dir.Load()
			if err != nil || after.Merged == nil || after.Merged.Method != "" || after.Merged.Commit != "" || after.Merged.Base != "main" {
				t.Errorf("recorded merge %+v, %v", after.Merged, err)
			}
			if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
				b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
				t.Errorf("a hand merge called gh:\n%s", b)
			}
		})
	}
}
