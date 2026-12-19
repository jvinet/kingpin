package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

func TestParseAge(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"36h":   36 * time.Hour,
		"7d":    7 * 24 * time.Hour,
		"2w":    14 * 24 * time.Hour,
		"1w3d":  10 * 24 * time.Hour,
		"1d12h": 36 * time.Hour,
		"90m":   90 * time.Minute,
	} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "7", "0", "0d", "-7d", "-36h", "1w-1h", "1.5d", "3d2w", "w", "7 d", "100001w", "100000w2562047h"} {
		if got, err := parseAge(in); err == nil {
			t.Errorf("parseAge(%q) = %v; want an error", in, got)
		}
	}
}

// pruneEnv is a kingpin env whose runs have their last events where a test
// puts them, relative to now.
type pruneEnv struct {
	*env
	t   *testing.T
	now time.Time
	n   int // runs added
}

func newPruneEnv(t *testing.T) *pruneEnv {
	return &pruneEnv{env: newEnv(t), t: t, now: time.Now()}
}

// add writes a run whose last event was ago, created in the order the test
// adds them, or with no event when ago is negative.
func (p *pruneEnv) add(st *run.State, ago time.Duration) *run.Dir {
	p.t.Helper()
	dir, err := run.Open(run.Root(), st.ID)
	if err != nil {
		if dir, err = run.Create(run.Root(), st.ID); err != nil {
			p.t.Fatal(err)
		}
	}
	if st.Created.IsZero() {
		p.n++
		st.Created = p.now.Add(-30*24*time.Hour + time.Duration(p.n)*time.Minute)
	}
	if err := dir.Save(st); err != nil {
		p.t.Fatal(err)
	}
	if ago >= 0 {
		if err := dir.Event(harness.Event{Kind: flow.KindInfo, Text: "x", Time: p.now.Add(-ago)}); err != nil {
			p.t.Fatal(err)
		}
	}
	return dir
}

func ids(t *testing.T) []string {
	t.Helper()
	ids, err := run.List(run.Root())
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

const week = 7 * 24 * time.Hour

// By default prune deletes the ended runs whose last event is older than the
// age, and only their directories: an ended run's worktree stays as the end
// left it. It counts, and leaves, the old runs that have not ended. A dry run
// says the same, and changes nothing.
func TestPruneEndedRuns(t *testing.T) {
	p := newPruneEnv(t)
	kept := t.TempDir() // a worktree an ended run kept, with work in it
	p.add(&run.State{ID: "r-old", Code: "K7QX", Status: run.Ended}, 2*week)
	p.add(&run.State{ID: "r-kept", Code: "M3RT", Status: run.Ended, Worktree: kept}, 2*week)
	p.add(&run.State{ID: "r-new", Code: "P4ZW", Status: run.Ended}, time.Hour)
	p.add(&run.State{ID: "r-stopped", Code: "Q5XY", Status: run.Stopped}, 2*week)
	silent := p.add(&run.State{ID: "r-silent", Status: run.Ended}, -1) // made before codes, and no event
	old := p.now.Add(-2 * week)
	if err := os.Chtimes(silent.File("run.json"), old, old); err != nil {
		t.Fatal(err)
	}
	all := ids(t)

	code, out := kingpin(t, "prune", "--older-than", "1w", "--dry-run")
	for _, want := range []string{
		"would be deleted K7QX r-old: ended, last event ",
		"would be deleted M3RT r-kept: ended, last event ",
		"  its worktree " + kept + " stays, as the run's end left it\n",
		"would be deleted r-silent: ended, last event ",
		"Would delete 3 runs, ",
		" 1 run that has not ended is older than 1w: --incomplete deletes it too.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run: no %q in:\n%s", want, out)
		}
	}
	if code != 0 || strings.Contains(out, "r-new") || strings.Contains(out, "r-stopped") {
		t.Errorf("dry run: exit %d:\n%s", code, out)
	}
	if got := ids(t); !slices.Equal(got, all) {
		t.Fatalf("a dry run deleted runs: %v, was %v", got, all)
	}

	code, out = kingpin(t, "prune", "--older-than", "1w")
	if code != 0 || !strings.Contains(out, "deleted K7QX r-old: ended") || !strings.Contains(out, "Deleted 3 runs, ") || strings.Contains(out, "would") {
		t.Errorf("prune: exit %d:\n%s", code, out)
	}
	if got := ids(t); !slices.Equal(got, []string{"r-new", "r-stopped"}) {
		t.Errorf("runs left: %v; want r-new and r-stopped", got)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("prune removed an ended run's worktree: %v", err)
	}
	if code, out := kingpin(t, "status", "--run", "K7QX"); code != 1 || !strings.Contains(out, "kingpin prune deleted r-old") {
		t.Errorf("status of a deleted run: exit %d: %s", code, out)
	}

	code, out = kingpin(t, "prune", "--older-than", "1w")
	if want := "No run that has ended is older than 1w. 1 run that has not ended is older than 1w: --incomplete deletes it too.\n"; code != 0 || out != want {
		t.Errorf("a second prune: exit %d:\n%s\nwant:\n%s", code, out, want)
	}
}

// With --incomplete, prune ends a run as kingpin cancel does, and deletes it,
// unless a loop runs it or its worktree holds work that origin lacks: that
// run stays, for kingpin resume. A worktree and a PR that a newer run names
// are that run's, and prune leaves them as they are.
func TestPruneIncompleteRuns(t *testing.T) {
	p := newPruneEnv(t)
	e := p.env

	// Nothing of its own: its worktree and branch go.
	bareDir, bare := stoppedShipRun(t, e, "r-bare", "kingpin/bare")
	st, _ := bareDir.Load()
	p.add(st, 2*week)

	// A commit origin lacks: its worktree stays, and so does the run.
	workedDir, worked := stoppedShipRun(t, e, "r-worked", "kingpin/worked")
	if err := os.WriteFile(filepath.Join(worked, "x.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, worked, "git", "add", "x.txt")
	sh(t, worked, "git", "commit", "--quiet", "-m", "feat: x")
	st, _ = workedDir.Load()
	p.add(st, 2*week)

	// A loop runs it.
	live := p.add(&run.State{ID: "r-live", Code: "L6VE", Status: run.Running}, 2*week)
	lock, err := live.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	// An older run on the worktree, branch and PR that a newer run works on,
	// as when an issue is shipped a second time. The worktree holds nothing
	// origin lacks, so only the newer run keeps prune from removing it.
	const url = "https://github.com/o/r/pull/7"
	p.add(&run.State{ID: "r-first", Code: "F1RS", Kind: run.KindShip, Status: run.Stopped, Repo: e.primary, Base: "main",
		Branch: "kingpin/again", PR: &run.PR{Number: 7, URL: url}}, 2*week)
	againDir, again := stoppedShipRun(t, e, "r-again", "kingpin/again")
	st, _ = againDir.Load()
	st.Code, st.PR = "AGN2", &run.PR{Number: 7, URL: url}
	p.add(st, time.Hour)
	first, _ := run.Open(run.Root(), "r-first")
	st, _ = first.Load()
	st.Worktree = again
	if err := first.Save(st); err != nil {
		t.Fatal(err)
	}

	code, out := kingpin(t, "prune", "--older-than", "1w", "--incomplete", "--dry-run")
	for _, want := range []string{
		"would be deleted r-bare: stopped, last event ",
		"  the worktree " + bare + " and the local branch kingpin/bare would be removed\n",
		"would be kept r-worked: stopped, last event ",
		"  the worktree " + worked + " would stay: 1 commit(s) on it are not pushed\n  the run would stay, for kingpin resume --run r-worked\n",
		"would be kept L6VE r-live: running, last event ",
		"  a loop is running it (pid ",
		"would be deleted F1RS r-first: stopped, last event ",
		"  the worktree " + again + " would stay for run AGN2, which works in it\n",
		"Would delete 2 runs, ",
		" Would keep 2 runs.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run: no %q in:\n%s", want, out)
		}
	}
	if code != 0 || !exists(bare) || len(ids(t)) != 5 {
		t.Fatalf("dry run: exit %d, worktree there %v, runs %v:\n%s", code, exists(bare), ids(t), out)
	}

	code, out = kingpin(t, "prune", "--older-than", "1w", "--incomplete")
	for _, want := range []string{
		"deleted r-bare: stopped, last event ",
		"  removed the worktree " + bare + " and the local branch kingpin/bare: origin has all its commits\n",
		"kept r-worked: stopped, last event ",
		"  kept the worktree " + worked + ": 1 commit(s) on it are not pushed\n  the run stays, for kingpin resume --run r-worked\n",
		"kept L6VE r-live: running, last event ",
		"deleted F1RS r-first: stopped, last event ",
		"  left the worktree " + again + " to run AGN2, which works in it\n  the PR " + url + " stays open: run AGN2 works on it\n",
		"Deleted 2 runs, ",
		" Kept 2 runs.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prune: no %q in:\n%s", want, out)
		}
	}
	if code != 0 || strings.Contains(out, "gh pr close") {
		t.Errorf("prune: exit %d:\n%s", code, out)
	}
	if got := ids(t); !slices.Equal(got, []string{"r-worked", "r-live", "r-again"}) {
		t.Errorf("runs left: %v", got)
	}
	if exists(bare) || hasBranch(e.primary, "kingpin/bare") {
		t.Error("the worktree or branch of a run with nothing of its own is still there")
	}
	if !exists(worked) || !hasBranch(e.primary, "kingpin/worked") {
		t.Error("the worktree or branch with unpushed work is gone")
	}
	if !exists(again) || !hasBranch(e.primary, "kingpin/again") {
		t.Error("prune removed a newer run's worktree or branch")
	}
	if st, _ := workedDir.Load(); st.Status != run.Stopped {
		t.Errorf("the kept run is %s, not stopped as it was", st.Status)
	}
}

// A PR run whose worktree a newer run works in keeps no claim to that
// worktree, so prune's note closes the PR and deletes the old run's branch.
func TestPruneAPRRunWhoseWorktreeANewerRunWorksIn(t *testing.T) {
	p := newPruneEnv(t)
	e := p.env
	const url = "https://github.com/o/r/pull/8"
	newerDir, newerWT := stoppedShipRun(t, e, "r-newer", "kingpin/newer")
	p.add(&run.State{ID: "r-old-pr", Code: "OLD1", Kind: run.KindShip, Status: run.Stopped, Repo: e.primary, Base: "main",
		Branch: "kingpin/older", Worktree: newerWT, PR: &run.PR{Number: 8, URL: url}}, 2*week)
	newer, err := newerDir.Load()
	if err != nil {
		t.Fatal(err)
	}
	newer.Code = "NEW2"
	p.add(newer, time.Hour)

	code, out := kingpin(t, "prune", "--older-than", "1w", "--incomplete", "--dry-run")
	for _, want := range []string{
		"would be deleted OLD1 r-old-pr: stopped, last event ",
		"  the worktree " + newerWT + " would stay for run NEW2, which works in it\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run: no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "the PR "+url+" stays open") || strings.Contains(out, "gh pr close") {
		t.Errorf("dry run names a PR-closing note for a stopped PR run:\n%s", out)
	}
	if code != 0 || !exists(newerWT) || !hasBranch(e.primary, "kingpin/newer") || len(ids(t)) != 2 {
		t.Fatalf("dry run: exit %d, worktree there %v, branch there %v, runs %v:\n%s",
			code, exists(newerWT), hasBranch(e.primary, "kingpin/newer"), ids(t), out)
	}

	code, out = kingpin(t, "prune", "--older-than", "1w", "--incomplete")
	wantNote := "  the PR " + url + " stays open; to close it and delete its branch: gh pr close " + url + " --delete-branch\n"
	if code != 0 || !strings.Contains(out, "deleted OLD1 r-old-pr: stopped, last event ") ||
		!strings.Contains(out, "  left the worktree "+newerWT+" to run NEW2, which works in it\n") ||
		!strings.Contains(out, wantNote) {
		t.Errorf("prune: exit %d:\n%s\nwant %q", code, out, wantNote)
	}
	if strings.Contains(out, "to close it: gh pr close") {
		t.Errorf("prune advised closing the PR without deleting its branch:\n%s", out)
	}
	if got := ids(t); !slices.Equal(got, []string{"r-newer"}) {
		t.Errorf("runs left: %v; want r-newer", got)
	}
	if !exists(newerWT) || !hasBranch(e.primary, "kingpin/newer") {
		t.Error("prune removed the newer run's worktree or branch")
	}
}

func TestPruneUsage(t *testing.T) {
	newEnv(t)
	for _, args := range [][]string{{}, {"7d"}, {"--older-than", "7"}, {"--older-than", "0d"}} {
		if code, out := kingpin(t, append([]string{"prune"}, args...)...); code != exitUsage || !strings.Contains(out, "kingpin help prune") {
			t.Errorf("prune %v: exit %d: %s", args, code, out)
		}
	}
	if code, out := kingpin(t, "prune", "--older-than", "7d", "--incomplete"); code != 0 || out != "No run is older than 7d.\n" {
		t.Errorf("prune with no runs: exit %d: %q", code, out)
	}
}

func TestByteSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1 kB", 654_321: "654 kB", 15_500_000: "15.5 MB", 2_000_000_000: "2.0 GB"} {
		if got := byteSize(n); got != want {
			t.Errorf("byteSize(%d) = %q; want %q", n, got, want)
		}
	}
}

// Pruning an ended ready branch run that was not merged prints how to delete
// its branch on origin; a merged branch run prints no such note.
func TestPruneBranchRunNote(t *testing.T) {
	p := newPruneEnv(t)
	p.add(&run.State{ID: "r-branch", Code: "BRCH", Kind: run.KindShip, Status: run.Ended, Ready: true,
		Publish: run.PublishBranch, Branch: "kingpin/x", Pushed: "abc"}, 2*week)
	p.add(&run.State{ID: "r-merged", Code: "MRGD", Kind: run.KindShip, Status: run.Ended, Ready: true,
		Publish: run.PublishBranch, Branch: "kingpin/y", Pushed: "def",
		Merged: &run.Merge{At: time.Now(), Base: "main", Commit: "123", Method: "merge"}}, 2*week)
	want := "  the branch kingpin/x stays on origin; to delete it: git push origin --delete kingpin/x\n"
	code, out := kingpin(t, "prune", "--older-than", "1w", "--dry-run")
	if code != 0 || !strings.Contains(out, want) || strings.Contains(out, "kingpin/y stays on origin") {
		t.Errorf("dry run: exit %d:\n%s\nwant %q and no note for the merged run", code, out, want)
	}
	code, out = kingpin(t, "prune", "--older-than", "1w")
	if code != 0 || !strings.Contains(out, want) || strings.Contains(out, "kingpin/y stays on origin") {
		t.Errorf("prune: exit %d:\n%s\nwant %q and no note for the merged run", code, out, want)
	}
}

func TestPruneIncompleteStopsTheCheckADeadLoopLeft(t *testing.T) {
	p := newPruneEnv(t)
	e := p.env
	dir, _ := stoppedShipRun(t, e, "r-check", "kingpin/check")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	p.add(st, 2*week)
	proc := leftoverCheck(t)
	if err := dir.SetCheckProc(&proc); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "prune", "--older-than", "7d", "--incomplete", "--dry-run")
	want := "the .kingpin.yaml check (pid " + strconv.Itoa(proc.PID) + "), which a loop that died left running, would be stopped"
	if code != 0 || !strings.Contains(out, want) {
		t.Errorf("dry run: exit %d:\n%s\nwant %q", code, out, want)
	}
	if !harness.Alive(proc) {
		t.Error("the dry run stopped the check")
	}
	code, out = kingpin(t, "prune", "--older-than", "7d", "--incomplete")
	if code != 0 {
		t.Errorf("prune: exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(dir.Path); !os.IsNotExist(err) {
		t.Errorf("the run directory is still there: %v", err)
	}
	waitNotAlive(t, proc)
}

func TestPruneIncompleteKeepsARunWhoseCheckRecordCannotBeRead(t *testing.T) {
	p := newPruneEnv(t)
	e := p.env
	dir, _ := stoppedShipRun(t, e, "r-check", "kingpin/check")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	p.add(st, 2*week)
	running := dir.File("checks", "running.json")
	if err := os.MkdirAll(running, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(running, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "prune", "--older-than", "7d", "--incomplete", "--dry-run")
	if code != 0 || !strings.Contains(out, "reading "+running+" failed: ") || !strings.Contains(out, "the run would stay") {
		t.Errorf("dry run: exit %d:\n%s\nwant reading %s failed and the run would stay", code, out, running)
	}
	code, out = kingpin(t, "prune", "--older-than", "7d", "--incomplete")
	if code != 0 || !strings.Contains(out, "reading "+running+": ") {
		t.Errorf("prune: exit %d:\n%s\nwant reading %s", code, out, running)
	}
	if strings.Contains(out, "stopping the .kingpin.yaml check") {
		t.Errorf("prune said it stopped a check it cannot read:\n%s", out)
	}
	if _, err := os.Stat(dir.Path); err != nil {
		t.Errorf("prune removed the run whose check record cannot be read: %v", err)
	}
}

func TestPruneIncompleteKeepsARunWhoseCheckRecordCannotBeRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	p := newPruneEnv(t)
	e := p.env
	dir, _ := stoppedShipRun(t, e, "r-check", "kingpin/check")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	p.add(st, 2*week)
	proc := leftoverCheck(t)
	if err := dir.SetCheckProc(&proc); err != nil {
		t.Fatal(err)
	}
	checks := dir.File("checks")
	if err := os.Chmod(checks, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(checks, 0o700) })
	code, out := kingpin(t, "prune", "--older-than", "7d", "--incomplete")
	if code != 0 {
		t.Errorf("prune: exit %d:\n%s", code, out)
	}
	for _, want := range []string{
		"the .kingpin.yaml check (pid " + strconv.Itoa(proc.PID) + ") that a loop which died left running is no longer running, but its record cannot be removed: ",
		"running.json",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prune output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "failed") {
		t.Errorf("prune output says failed:\n%s", out)
	}
	if _, err := os.Stat(dir.Path); err != nil {
		t.Errorf("prune removed the run whose check record cannot be removed: %v", err)
	}
	if _, err := os.Stat(dir.File("checks", "running.json")); err != nil {
		t.Errorf("prune removed the check record it could not remove: %v", err)
	}
	waitNotAlive(t, proc)
}

func TestPruneIncompleteKeepsARunWhoseGoneCheckRecordCannotBeRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	p := newPruneEnv(t)
	e := p.env
	dir, _ := stoppedShipRun(t, e, "r-check", "kingpin/check")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	p.add(st, 2*week)
	proc := leftoverCheck(t)
	if err := syscall.Kill(proc.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitNotAlive(t, proc)
	if err := dir.SetCheckProc(&proc); err != nil {
		t.Fatal(err)
	}
	checks := dir.File("checks")
	if err := os.Chmod(checks, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(checks, 0o700) })
	code, out := kingpin(t, "prune", "--older-than", "7d", "--incomplete")
	if code != 0 {
		t.Errorf("prune: exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "is no longer running, but its record cannot be removed: ") {
		t.Errorf("prune output lacks the gone-check wording:\n%s", out)
	}
	if strings.Contains(out, "stopped the") {
		t.Errorf("prune says it stopped a check that was already gone:\n%s", out)
	}
	if _, err := os.Stat(dir.Path); err != nil {
		t.Errorf("prune removed the run whose check record cannot be removed: %v", err)
	}
}

func TestPruneIncompleteDryRunSaysNothingOfACheckThatIsGone(t *testing.T) {
	p := newPruneEnv(t)
	e := p.env
	dir, _ := stoppedShipRun(t, e, "r-check", "kingpin/check")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	p.add(st, 2*week)
	proc := leftoverCheck(t)
	if err := syscall.Kill(proc.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitNotAlive(t, proc)
	if err := dir.SetCheckProc(&proc); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "prune", "--older-than", "7d", "--incomplete", "--dry-run")
	if code != 0 || strings.Contains(out, "would be stopped") {
		t.Errorf("dry run: exit %d, output says a gone check would be stopped:\n%s", code, out)
	}
}
