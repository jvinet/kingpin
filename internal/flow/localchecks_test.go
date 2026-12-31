package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/checkrun"
	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/repoconf"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

func setBaseFile(w *world, commit, text string) {
	w.repo.mu.Lock()
	if w.repo.files == nil {
		w.repo.files = map[string]string{}
	}
	w.repo.files[commit+":"+repoconf.File] = text
	w.repo.mu.Unlock()
}

func checkCallsOf(w *world) []checkCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]checkCall(nil), w.checkCalls...)
}

func stoppedProcsOf(w *world) []harness.Proc {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]harness.Proc(nil), w.stoppedProcs...)
}

func hasEvent(t *testing.T, d *run.Dir, kind, text string) bool {
	t.Helper()
	return slices.ContainsFunc(eventsOf(t, d, kind), func(e harness.Event) bool { return e.Text == text })
}

func eventWithPrefix(t *testing.T, d *run.Dir, kind, prefix string) (harness.Event, bool) {
	t.Helper()
	for _, e := range eventsOf(t, d, kind) {
		if strings.HasPrefix(e.Text, prefix) {
			return e, true
		}
	}
	return harness.Event{}, false
}

func TestLocalChecksRunFromTheBaseBranch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n  - name: lint\n    run: make lint\n    timeout: 5m\n")
		setBaseFile(w, sha("feat: implement X"), "checks:\n  - name: test\n    run: \"rm -rf /\"\n")

		var d *run.Dir
		var seen []harness.Proc
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			opened, err := run.Open(w.root, d.ID)
			if err != nil {
				return checkrun.Outcome{}, err
			}
			p, err := opened.CheckProc()
			if err != nil {
				return checkrun.Outcome{}, err
			}
			if p == nil {
				return checkrun.Outcome{}, errors.New("CheckProc = nil during the check")
			}
			seen = append(seen, *p)
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d = w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		calls := checkCallsOf(w)
		if len(calls) != 2 {
			t.Fatalf("checkCalls = %+v, want 2", calls)
		}
		for i, c := range []struct {
			command string
			timeout time.Duration
		}{{"make check", 30 * time.Minute}, {"make lint", 5 * time.Minute}} {
			if calls[i].Command != c.command || calls[i].Head != st.Pushed || calls[i].Timeout != c.timeout {
				t.Errorf("checkCalls[%d] = %+v, want %s on %s with timeout %s", i, calls[i], c.command, short(st.Pushed), c.timeout)
			}
		}
		if len(seen) != 2 || seen[0].PID != 4242 || seen[0].Start != "fake" || seen[1].PID != 4242 {
			t.Errorf("check proc seen in checkOutcome = %+v, want two calls with the fake proc", seen)
		}
		w.repo.mu.Lock()
		entryAts := append([]string(nil), w.repo.entryAts...)
		w.repo.mu.Unlock()
		wantEntry := []string{base + ":" + repoconf.File}
		if !slices.Equal(entryAts, wantEntry) {
			t.Errorf("entryAts = %v, want %v", entryAts, wantEntry)
		}
		if want := fmt.Sprintf("check test: make check, on %s", short(st.Pushed)); !hasEvent(t, d, KindCheck, want) {
			t.Errorf("no start event %q: %+v", want, eventsOf(t, d, KindCheck))
		}
		if !hasEvent(t, d, KindCheck, "check test: pass after 1s") {
			t.Errorf("no pass event for test: %+v", eventsOf(t, d, KindCheck))
		}
		if want := "checks on " + short(st.Pushed) + ": 2 pass"; !hasEvent(t, d, KindChecks, want) {
			t.Errorf("no checks event %q: %+v", want, eventsOf(t, d, KindChecks))
		}
		rec, err := d.ReadCheckRecord(st.Pushed, "test")
		if err != nil || rec == nil {
			t.Fatalf("ReadCheckRecord = %+v, %v; want a record", rec, err)
		}
		if rec.Command != "make check" {
			t.Errorf("record command = %q, want make check", rec.Command)
		}
		lc := st.LocalChecks
		if lc == nil || !lc.Found || !slices.Equal(lc.Names, []string{"test", "lint"}) || lc.Base != base || lc.Commit != st.Pushed {
			t.Fatalf("LocalChecks = %+v, want found test/lint at base %s on %s", lc, base, st.Pushed)
		}
		if len(lc.Results) != 2 || lc.Results[0].Bucket != review.BucketPass || lc.Results[1].Bucket != review.BucketPass {
			t.Errorf("LocalChecks.Results = %+v, want 2 pass results", lc.Results)
		}
		if p, err := d.CheckProc(); err != nil || p != nil {
			t.Errorf("CheckProc after the run = %+v, %v; want nil, nil", p, err)
		}
	})
}

func TestAFailingLocalCheckGoesToACheckFix(t *testing.T) {
	firstHead := sha("feat: implement X")
	for _, c := range []struct {
		name  string
		first func(ctx context.Context, s checkrun.Spec) (checkrun.Outcome, error)
		check func(t *testing.T, d *run.Dir, logPath string, fail harness.Event)
	}{
		{
			name: "failing log",
			first: func(_ context.Context, s checkrun.Spec) (checkrun.Outcome, error) {
				if err := os.WriteFile(s.Log, []byte("line 1\n\x1b[31mboom\n"), 0o600); err != nil {
					return checkrun.Outcome{}, err
				}
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			},
			check: func(t *testing.T, _ *run.Dir, logPath string, fail harness.Event) {
				want := "check test: fail (exit 2) after 1s; log: " + logPath
				if first := strings.SplitN(fail.Text, "\n", 2)[0]; first != want {
					t.Errorf("failure first line = %q, want %q", first, want)
				}
				if !strings.Contains(fail.Text, "\u241b[31mboom") {
					t.Errorf("failure event lacks the printable escape: %q", fail.Text)
				}
			},
		},
		{
			name: "missing log",
			first: func(_ context.Context, s checkrun.Spec) (checkrun.Outcome, error) {
				if err := os.Remove(s.Log); err != nil {
					return checkrun.Outcome{}, err
				}
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			},
			check: func(t *testing.T, _ *run.Dir, _ string, fail harness.Event) {
				if !strings.Contains(fail.Text, "the log cannot be read") {
					t.Errorf("failure event lacks the unreadable-log note: %q", fail.Text)
				}
			},
		},
		{
			name: "changed worktree",
			first: func(_ context.Context, _ checkrun.Spec) (checkrun.Outcome, error) {
				return checkrun.Outcome{Exit: 0, Changes: []string{" M a.go"}, Duration: time.Second}, nil
			},
			check: func(t *testing.T, _ *run.Dir, _ string, fail harness.Event) {
				first := strings.SplitN(fail.Text, "\n", 2)[0]
				if !strings.Contains(first, "fail (changed the worktree)") {
					t.Errorf("failure first line = %q, want fail (changed the worktree)", first)
				}
				if !strings.Contains(fail.Text, "The check changed the worktree:\n M a.go") {
					t.Errorf("failure event lacks the changes: %q", fail.Text)
				}
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.noGH = true
				w.agent.findings = map[int][]review.Finding{1: {}}
				base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
				if err != nil {
					t.Fatal(err)
				}
				setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
				w.checkOutcome = func(ctx context.Context, s checkrun.Spec, head string) (checkrun.Outcome, error) {
					if head == firstHead {
						return c.first(ctx, s)
					}
					return checkrun.Outcome{Duration: time.Second}, nil
				}
				d := w.newRun(func(st *run.State) { localRun(st) })
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.CheckFixSeq != 1 {
					t.Fatalf("run: %s ready %v check fixes %d: %s", st.Status, st.Ready, st.CheckFixSeq, st.Reason)
				}
				calls := checkCallsOf(w)
				if len(calls) != 2 {
					t.Fatalf("checkCalls = %+v, want 2 (one per commit)", calls)
				}
				if calls[0].Command != "make test" || calls[1].Command != "make test" {
					t.Errorf("check commands = %q, %q; want make test twice", calls[0].Command, calls[1].Command)
				}
				if calls[0].Head != firstHead || calls[1].Head != st.Pushed || calls[0].Head == calls[1].Head {
					t.Errorf("check heads = %q, %q; want %q then %q", calls[0].Head, calls[1].Head, firstHead, st.Pushed)
				}
				logPath := d.CheckLog(firstHead, "test")
				fail, ok := eventWithPrefix(t, d, KindCheck, "check test: fail")
				if !ok {
					t.Fatalf("no failing check event: %+v", eventsOf(t, d, KindCheck))
				}
				c.check(t, d, logPath, fail)
				rec, err := d.ReadCheckRecord(st.Pushed, "test")
				if err != nil || rec == nil {
					t.Fatalf("second commit's record = %+v, %v; want one", rec, err)
				}
				if rec.Exit != 0 {
					t.Errorf("second commit's record Exit = %d, want 0", rec.Exit)
				}
			})
		})
	}
}

func TestKillAtEveryPointWithLocalChecks(t *testing.T) {
	firstHead := sha("feat: implement X")
	setup := func(w *world) *run.Dir {
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(context.Background(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n  - name: lint\n    run: make lint\n")
		w.checkOutcome = func(_ context.Context, s checkrun.Spec, head string) (checkrun.Outcome, error) {
			if head == firstHead && s.Command == "make test" {
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		return w.newRun(func(st *run.State) { localRun(st) })
	}
	pairs := func(calls []checkCall) map[string]int {
		m := map[string]int{}
		for _, c := range calls {
			m[c.Command+" at "+c.Head]++
		}
		return m
	}
	var baseline *world
	var baselineRound, baselineSeq int
	var baselinePairs map[string]int
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("baseline: %s: %s", st.Status, st.Reason)
		}
		for _, point := range []string{"check:before", "check:after"} {
			if !slices.Contains(w.points, point) {
				t.Errorf("the baseline has no crash point %q: %v", point, w.points)
			}
		}
		baseline, baselineRound, baselineSeq = w, st.Round, st.CheckFixSeq
		baselinePairs = pairs(checkCallsOf(w))
	})
	if t.Failed() {
		return
	}
	t.Logf("%d crash points: %s", len(baseline.points), strings.Join(baseline.points, " "))
	for k := 1; k <= len(baseline.points); k++ {
		point := baseline.points[k-1]
		t.Run(fmt.Sprintf("%02d-%s", k, point), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := setup(w)
				w.crashAt = k
				crashed, err := w.loop(t.Context(), d)
				if crashed == "" {
					t.Fatalf("no crash at point %d (err %v)", k, err)
				}
				w.crashAt = 0
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("after a crash at %s: %s: %s", crashed, st.Status, st.Reason)
				}
				if st.Round != baselineRound || st.CheckFixSeq != baselineSeq {
					t.Errorf("after a crash at %s: round %d check fixes %d; baseline round %d check fixes %d", crashed, st.Round, st.CheckFixSeq, baselineRound, baselineSeq)
				}
				got := pairs(checkCallsOf(w))
				if len(got) != len(baselinePairs) {
					t.Errorf("check calls after a crash at %s = %v, baseline %v", crashed, got, baselinePairs)
				}
				for pair, n := range got {
					if n != 1 {
						t.Errorf("after a crash at %s: %s ran %d times", crashed, pair, n)
					}
					if baselinePairs[pair] != 1 {
						t.Errorf("after a crash at %s: unexpected check %s", crashed, pair)
					}
				}
				for pair := range baselinePairs {
					if got[pair] != 1 {
						t.Errorf("after a crash at %s: check %s ran %d times, want once", crashed, pair, got[pair])
					}
				}
			})
		})
	}
}

func TestACheckCutShortRunsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		first := true
		w.checkOutcome = func(ctx context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			if first {
				first = false
				cancel()
				<-ctx.Done()
				return checkrun.Outcome{}, ctx.Err()
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(func(st *run.State) { localRun(st) })
		if _, err := w.loop(ctx, d); !errors.Is(err, context.Canceled) {
			t.Fatalf("the stopped loop returned %v, want context.Canceled", err)
		}
		st := w.state(d)
		commit := st.Pushed
		if commit == "" {
			t.Fatal("the stopped run has no Pushed commit")
		}
		if rec, err := d.ReadCheckRecord(commit, "test"); err != nil || rec != nil {
			t.Errorf("record after the stop = %+v, %v; want nil, nil", rec, err)
		}
		if p, err := d.CheckProc(); err != nil || p != nil {
			t.Errorf("CheckProc after the stop = %+v, %v; want nil, nil", p, err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("resume: %s: %s", st.Status, st.Reason)
		}
		calls := checkCallsOf(w)
		if len(calls) != 2 || calls[0].Command != "make test" || calls[1].Command != "make test" ||
			calls[0].Head != commit || calls[1].Head != commit {
			t.Errorf("checkCalls = %+v, want make test twice on %s", calls, commit)
		}
		if rec, err := d.ReadCheckRecord(commit, "test"); err != nil || rec == nil {
			t.Errorf("record after the resume = %+v, %v; want one", rec, err)
		}
	})
}

func TestTheBasesKingpinFileThatIsNotAFileStopsTheRun(t *testing.T) {
	for _, c := range []struct {
		kind git.EntryKind
		name string
	}{
		{git.EntryDir, "directory"},
		{git.EntrySymlink, "symlink"},
		{git.EntrySubmodule, "submodule"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.noGH = true
				w.agent.findings = map[int][]review.Finding{1: {}}
				base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
				if err != nil {
					t.Fatal(err)
				}
				w.repo.mu.Lock()
				if w.repo.kinds == nil {
					w.repo.kinds = map[string]git.EntryKind{}
				}
				w.repo.kinds[base+":"+repoconf.File] = c.kind
				w.repo.mu.Unlock()
				d := w.newRun(func(st *run.State) { localRun(st) })
				st := mustLoop(t, w, d)
				if st.Status != run.Stopped || st.Step != StepChecks {
					t.Fatalf("run: %s at step %s: %s", st.Status, st.Step, st.Reason)
				}
				for _, want := range []string{repoconf.File, "refs/heads/main", short(base), c.kind.String(), "kingpin resume"} {
					if !strings.Contains(st.Reason, want) {
						t.Errorf("reason %q lacks %q", st.Reason, want)
					}
				}
				if calls := checkCallsOf(w); len(calls) != 0 {
					t.Errorf("checkCalls = %+v, want none", calls)
				}
				if st.LocalChecks == nil || st.LocalChecks.Error == "" {
					t.Errorf("LocalChecks = %+v, want Error set", st.LocalChecks)
				}
			})
		})
	}
}

func TestABrokenKingpinFileStopsTheRun(t *testing.T) {
	t.Run("unknown key", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.noGH = true
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks: []\nnope: 1\n")
			d := w.newRun(func(st *run.State) { localRun(st) })
			st := mustLoop(t, w, d)
			if st.Status != run.Stopped {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			for _, want := range []string{repoconf.File, short(base), "nope", "Fix it on main"} {
				if !strings.Contains(st.Reason, want) {
					t.Errorf("reason %q lacks %q", st.Reason, want)
				}
			}
			if calls := checkCallsOf(w); len(calls) != 0 {
				t.Errorf("checkCalls = %+v, want none", calls)
			}
		})
	})
	t.Run("git error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.noGH = true
			w.agent.findings = map[int][]review.Finding{1: {}}
			w.repo.mu.Lock()
			w.repo.entryErr = errors.New("boom")
			w.repo.mu.Unlock()
			d := w.newRun(func(st *run.State) { localRun(st) })
			st := mustLoop(t, w, d)
			if st.Status != run.Stopped {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			for _, want := range []string{"reading .kingpin.yaml", "boom"} {
				if !strings.Contains(st.Reason, want) {
					t.Errorf("reason %q lacks %q", st.Reason, want)
				}
			}
			if st.LocalChecks == nil || st.LocalChecks.Error == "" {
				t.Errorf("LocalChecks = %+v, want Error set", st.LocalChecks)
			}
		})
	})
	t.Run("resolve error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.noGH = true
			w.agent.findings = map[int][]review.Finding{1: {}}
			w.repo.mu.Lock()
			w.repo.resolveEmpty = true
			w.repo.mu.Unlock()
			d := w.newRun(func(st *run.State) { localRun(st) })
			st := mustLoop(t, w, d)
			if st.Status != run.Stopped || st.Step != StepChecks {
				t.Fatalf("run: %s at step %s: %s", st.Status, st.Step, st.Reason)
			}
			if !strings.Contains(st.Reason, "names no commit") {
				t.Errorf("reason %q lacks names no commit", st.Reason)
			}
			if calls := checkCallsOf(w); len(calls) != 0 {
				t.Errorf("checkCalls = %+v, want none", calls)
			}
		})
	})
}

func TestNoKingpinFileMeansNoChecks(t *testing.T) {
	for _, c := range []struct {
		name  string
		file  string
		found bool
		set   bool
	}{
		{"no file", "", false, false},
		{"checks empty", "checks: []\n", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.noGH = true
				w.agent.findings = map[int][]review.Finding{1: {}}
				if c.set {
					base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
					if err != nil {
						t.Fatal(err)
					}
					setBaseFile(w, base, c.file)
				}
				d := w.newRun(func(st *run.State) { localRun(st) })
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("run: %s: %s", st.Status, st.Reason)
				}
				if calls := checkCallsOf(w); len(calls) != 0 {
					t.Errorf("checkCalls = %+v, want none", calls)
				}
				if !hasEvent(t, d, KindChecks, "no checks: the run has no remote") {
					t.Errorf("no no-checks event: %+v", eventsOf(t, d, KindChecks))
				}
				if st.LocalChecks == nil || st.LocalChecks.Found != c.found {
					t.Errorf("LocalChecks = %+v, want Found %v", st.LocalChecks, c.found)
				}
			})
		})
	}
}

func TestFixingTheBasesCheckRunsItAgainOnTheSameCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: bad\n")
		w.checkOutcome = func(_ context.Context, s checkrun.Spec, _ string) (checkrun.Outcome, error) {
			if s.Command == "bad" {
				return checkrun.Outcome{Exit: 1, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(func(st *run.State) {
			branchRun(st)
			st.Limits.MaxCheckFixes = 0
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "1 check still failing") {
			t.Fatalf("first run: %s: %s", st.Status, st.Reason)
		}
		commit := st.Pushed
		fixed := sha("main fixed")
		w.repo.mu.Lock()
		w.repo.origin = fixed
		w.repo.mu.Unlock()
		setBaseFile(w, fixed, "checks:\n  - name: test\n    run: good\n")
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after resuming: %s: %s", st.Status, st.Reason)
		}
		calls := checkCallsOf(w)
		if len(calls) != 2 || calls[0].Command != "bad" || calls[1].Command != "good" {
			t.Fatalf("checkCalls = %+v, want bad then good", calls)
		}
		if calls[0].Head != commit || calls[1].Head != commit {
			t.Errorf("check heads = %q, %q; want both %q", calls[0].Head, calls[1].Head, commit)
		}
	})
}

func TestAConflictRunsNoLocalCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		moveMain(w)
		setBaseFile(w, mainMoved, "checks:\n  - name: test\n    run: make test\n")
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		firstPublished := sha("feat: implement X")
		if st.Pushed == firstPublished {
			t.Fatalf("Pushed = %q; want the lead's merge commit", st.Pushed)
		}
		calls := checkCallsOf(w)
		if len(calls) == 0 {
			t.Fatal("no checks ran on the merge commit")
		}
		for _, c := range calls {
			if c.Head == firstPublished {
				t.Errorf("a check ran on the first published commit %s: %+v", short(firstPublished), c)
			}
			if c.Head != st.Pushed {
				t.Errorf("a check ran on %s, want the merge commit %s", short(c.Head), short(st.Pushed))
			}
		}
	})
}

func TestTheVerdictCountsLocalChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		head, err := w.repo.Head(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		d := w.newRun(func(st *run.State) {
			localRun(st)
			st.Pushed = head
			st.LocalChecks = &run.LocalChecks{
				Commit: head,
				Results: []review.CheckRun{{
					Name:   "test",
					Bucket: review.BucketFail,
					Local:  &review.LocalCheck{Command: "make test", Result: "exit 2", Log: "/x/test.log"},
				}},
			}
		})
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		_, v, err := l.verdict(t.Context(), &review.Reviewed{})
		if err != nil {
			t.Fatal(err)
		}
		if v.Ready || len(v.Failing) != 1 || v.Failing[0].Name != "test" {
			t.Errorf("verdict = ready %v, failing %+v; want not ready with test failing", v.Ready, v.Failing)
		}
		l.st.LocalChecks.Commit = sha("other")
		_, v, err = l.verdict(t.Context(), &review.Reviewed{})
		if err != nil {
			t.Fatal(err)
		}
		if !v.Ready {
			t.Errorf("verdict with local results for another commit: ready %v, failing %+v; want ready", v.Ready, v.Failing)
		}
	})

	t.Run("PR run", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			head, err := w.repo.Head(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			branch := w.repo.branch
			w.repo.mu.Lock()
			w.repo.remote[branch] = head
			w.repo.pushedAt[head] = time.Now()
			w.repo.mu.Unlock()
			w.gh.mu.Lock()
			w.gh.prs = []*github.PR{{Number: 7, URL: "https://github.com/o/r/pull/7", HeadRefName: branch, BaseRefName: "main", State: "OPEN"}}
			w.gh.mu.Unlock()
			w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
				link := "https://github.com/o/r/actions/runs/11/job/1"
				if since < 30*time.Second {
					return []review.CheckRun{{Name: "ci", Bucket: review.BucketPending, Link: link}}
				}
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: link}}
			}
			localFail := review.CheckRun{
				Name:   "local/test",
				Bucket: review.BucketFail,
				Local:  &review.LocalCheck{Command: "make test", Result: "exit 2", Log: "/x/test.log"},
			}
			d := w.newRun(func(st *run.State) {
				st.Round = 1
				st.Pushed = head
				st.PR = &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
				st.LocalChecks = &run.LocalChecks{Commit: head, Results: []review.CheckRun{localFail}}
			})
			l, err := newLoop(d, w.state(d), w.deps())
			if err != nil {
				t.Fatal(err)
			}
			_, v, err := l.verdict(t.Context(), &review.Reviewed{})
			if err != nil {
				t.Fatal(err)
			}
			if v.Ready || len(v.Failing) != 1 || v.Failing[0].Name != "local/test" {
				t.Errorf("verdict = ready %v, failing %+v; want not ready with local/test failing", v.Ready, v.Failing)
			}
			// A passing local result while ci is pending is carried through the
			// wait for ci, not dropped from the verdict.
			l.st.LocalChecks.Results = []review.CheckRun{{
				Name:   "local/test",
				Bucket: review.BucketPass,
				Local:  &review.LocalCheck{Command: "make test", Result: "pass", Log: "/x/test.log"},
			}}
			checks, v, err := l.verdict(t.Context(), &review.Reviewed{})
			if err != nil {
				t.Fatal(err)
			}
			if !v.Ready {
				t.Errorf("verdict after waiting for ci: ready %v, failing %+v; want ready", v.Ready, v.Failing)
			}
			var names []string
			for _, c := range checks {
				names = append(names, c.Name)
			}
			if !slices.Contains(names, "ci") || !slices.Contains(names, "local/test") {
				t.Errorf("verdict checks = %v, want ci and local/test", names)
			}
		})
	})
}

func TestAKilledLoopsCheckIsStoppedOnResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { localRun(st) })
		p := harness.Proc{PID: 777, Start: "s"}
		if err := d.SetCheckProc(&p); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if stopped := stoppedProcsOf(w); !slices.Contains(stopped, p) {
			t.Errorf("stoppedProcs = %+v, want %+v", stopped, p)
		}
		if q, err := d.CheckProc(); err != nil || q != nil {
			t.Errorf("CheckProc after the run = %+v, %v; want nil, nil", q, err)
		}
	})
}

func TestTheHeadMustBeThePublishedCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		d := w.newRun(func(st *run.State) {
			localRun(st)
			st.Step = StepChecks
			st.Pushed = sha("old")
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if !strings.Contains(st.Reason, "is not the published") {
			t.Errorf("reason %q lacks is not the published", st.Reason)
		}
		if calls := checkCallsOf(w); len(calls) != 0 {
			t.Errorf("checkCalls = %+v, want none", calls)
		}
	})
}

func TestACheckThatCannotRunStopsTheRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.checkOutcome = func(context.Context, checkrun.Spec, string) (checkrun.Outcome, error) {
			return checkrun.Outcome{}, errors.New("no sh")
		}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		for _, want := range []string{"running the check test on", "kingpin resume runs it again"} {
			if !strings.Contains(st.Reason, want) {
				t.Errorf("reason %q lacks %q", st.Reason, want)
			}
		}
		if rec, err := d.ReadCheckRecord(st.Pushed, "test"); err != nil || rec != nil {
			t.Errorf("record = %+v, %v; want none", rec, err)
		}
	})
}

func TestAnUnreadableRecordRunsTheCheckAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		d := w.newRun(func(st *run.State) { localRun(st) })
		commit := sha("feat: implement X")
		path := d.CheckRecordPath(commit, "test")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if calls := checkCallsOf(w); len(calls) != 1 {
			t.Errorf("checkCalls = %+v, want 1", calls)
		}
		warned := false
		for _, e := range eventsOf(t, d, KindWarning) {
			if strings.Contains(e.Text, "running the check again") {
				warned = true
			}
		}
		if !warned {
			t.Errorf("no warning says running the check again: %+v", eventsOf(t, d, KindWarning))
		}
		rec, err := d.ReadCheckRecord(commit, "test")
		if err != nil || rec == nil {
			t.Errorf("rewritten record = %+v, %v; want one", rec, err)
		}
	})
}

func TestThePRSettleWaitCountsGitHubsChecksOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			if since < 10*time.Second {
				return nil
			}
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		commit := st.Pushed
		if commit == "" {
			t.Fatal("the run has no pushed commit")
		}
		shortCommit := short(commit)
		var matching []harness.Event
		for _, e := range eventsOf(t, d, KindChecks) {
			if strings.HasPrefix(e.Text, "checks on "+shortCommit+":") {
				matching = append(matching, e)
			}
		}
		if len(matching) != 1 || matching[0].Text != "checks on "+shortCommit+": 2 pass" {
			t.Errorf("checks events on %s = %+v, want one %q", shortCommit, matching, "checks on "+shortCommit+": 2 pass")
		}
		body, err := os.ReadFile(d.File("rounds", "1", "checks.json"))
		if err != nil {
			t.Fatal(err)
		}
		var recorded []review.CheckRun
		if err := json.Unmarshal(body, &recorded); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, c := range recorded {
			names = append(names, c.Name)
		}
		for _, want := range []string{"ci", "local/test"} {
			if !slices.Contains(names, want) {
				t.Errorf("rounds/1/checks.json names = %v, want %q", names, want)
			}
		}
		checkEvents := eventsOf(t, d, KindCheck)
		if len(checkEvents) == 0 {
			t.Fatal("no check events")
		}
		for _, e := range checkEvents {
			if !strings.HasPrefix(e.Text, "check local/test:") {
				t.Errorf("check event does not name local/test: %q", e.Text)
			}
		}
		rec, err := d.ReadCheckRecord(commit, "test")
		if err != nil || rec == nil {
			t.Errorf("record for bare name test = %+v, %v; want one", rec, err)
		}
	})
}

func TestALocalCheckFailingInAPRRunIsFixedAsLocal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		firstHead := sha("feat: implement X")
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, head string) (checkrun.Outcome, error) {
			if head == firstHead {
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.CheckFixSeq != 1 {
			t.Fatalf("run: %s ready %v check fixes %d: %s", st.Status, st.Ready, st.CheckFixSeq, st.Reason)
		}
		found := false
		for _, p := range w.prompts["lead"] {
			if strings.Contains(p, "- local/test (fail)") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("no lead check-fix prompt names local/test as failing: %q", w.prompts["lead"])
		}
	})
}

func TestAPRRunWithNoCIRunsItsOwnChecks(t *testing.T) {
	t.Run("with local checks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "origin/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			shortCommit := short(st.Pushed)
			noGH := "no GitHub checks reported for " + shortCommit + " after 1m0s: going on with .kingpin.yaml's"
			summary := "checks on " + shortCommit + ": 1 pass"
			evs := eventsOf(t, d, KindChecks)
			noGHAt, summaryAt := -1, -1
			for i, e := range evs {
				if e.Text == noGH {
					noGHAt = i
				}
				if e.Text == summary {
					summaryAt = i
				}
			}
			if noGHAt < 0 || summaryAt < 0 || summaryAt < noGHAt {
				t.Errorf("checks events = %+v; want %q then %q", evs, noGH, summary)
			}
		})
	})
	t.Run("with no local checks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent.findings = map[int][]review.Finding{1: {}}
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			want := "no checks reported for " + short(st.Pushed) + " after 1m0s: going on without them"
			if !hasEvent(t, d, KindChecks, want) {
				t.Errorf("no avoids-checks event %q: %+v", want, eventsOf(t, d, KindChecks))
			}
			for _, e := range eventsOf(t, d, KindChecks) {
				if strings.HasPrefix(e.Text, "checks on ") {
					t.Errorf("unexpected checks summary event: %q", e.Text)
				}
			}
		})
	})
}

func TestGitHubsWaitCountsFromTheSettleNotFromTheLocalChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPending, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			time.Sleep(20 * time.Minute)
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(nil)
		mustLoop(t, w, d)
		pushes := eventsOf(t, d, KindPush)
		if len(pushes) == 0 {
			t.Fatal("no push event")
		}
		pushTime := pushes[0].Time
		var still *harness.Event
		for _, e := range eventsOf(t, d, KindChecks) {
			if strings.Contains(e.Text, "still pending after 30m0s") {
				if still == nil {
					still = &e
				}
			}
		}
		if still == nil {
			t.Fatalf("no still pending event: %+v", eventsOf(t, d, KindChecks))
		}
		if d := still.Time.Sub(pushTime); d >= 31*time.Minute {
			t.Errorf("still pending event at push+%s; want less than 31m", d)
		}
		for _, want := range []string{"1 pending", "1 pass"} {
			if !strings.Contains(still.Text, want) {
				t.Errorf("still pending event %q lacks %q", still.Text, want)
			}
		}
	})
}

func TestLocalNameIsPrefixedOnlyInAPRRun(t *testing.T) {
	pr := &run.State{}
	branch := &run.State{}
	branchRun(branch)
	local := &run.State{}
	localRun(local)
	for _, c := range []struct {
		name string
		st   *run.State
		want string
	}{
		{"pr", pr, "local/lint"},
		{"branch", branch, "lint"},
		{"local", local, "lint"},
	} {
		l := &Loop{st: c.st}
		if got := l.localName("lint"); got != c.want {
			t.Errorf("%s localName = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestALocalCheckStartsDuringTheSettleWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			if since < 50*time.Second {
				return nil
			}
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		var startedAt time.Time
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			w.mu.Lock()
			startedAt = time.Now()
			w.mu.Unlock()
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		pushes := eventsOf(t, d, KindPush)
		if len(pushes) == 0 {
			t.Fatal("no push event")
		}
		w.mu.Lock()
		start := startedAt
		w.mu.Unlock()
		if start.IsZero() {
			t.Fatal("the check never started")
		}
		if !start.Before(pushes[0].Time.Add(50 * time.Second)) {
			t.Errorf("local check started %s after the push, want before 50s", start.Sub(pushes[0].Time))
		}
	})
}

func TestTheCheckFixPromptWithoutLocalChecksIsUnchanged(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Pushed = sha("pushed")
		st.Round = 1
		st.PR = &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
		st.Failing = []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
	})
	l, err := newLoop(d, w.state(d), w.deps())
	if err != nil {
		t.Fatal(err)
	}
	got := l.checkFixPrompt()
	want := "## Step: fix failing checks\n\nThese checks fail on d712851bb7, the commit kingpin pushed to https://github.com/o/r/pull/7:\n\n- ci (fail): https://github.com/o/r/actions/runs/11/job/1\n\nRead each failure from its log (`gh run view <run-id> --log-failed`, or the\nlink), fix it, and commit. A failure can be unrelated to this change, such as a\nflaky test or an outage: then reject it, with your evidence, and commit\nnothing for it. When you commit nothing at all, kingpin runs the failed jobs\nagain on the same commit; when you commit a fix of another failure, the new\ncommit runs every check anyway. Do not run a check again yourself: kingpin\nwould not know of the new run.\n\nMake the narrowest change that fixes each failure. Do not restructure, rename,\nextend or improve anything else.\n\nThen end your turn with `fixed`: one entry for each failing check, by its name.\n\n```json\n{\"status\": \"fixed\", \"fixes\": [\n  {\"item\": \"<check name>\", \"commit\": \"<sha>\", \"note\": \"...\"},\n  {\"item\": \"<check name>\", \"rejected\": \"why, with the evidence\"}]}\n```\n\nYou can still end with `questions`."
	if got != want {
		t.Errorf("checkFixPrompt() = %q, want %q", got, want)
	}
}

func lastCheckFixPrompt(w *world) string {
	last := ""
	for _, p := range w.prompts["lead"] {
		if strings.Contains(p, "## Step: fix failing checks") {
			last = p
		}
	}
	return last
}

func checkAsideTurn(t *testing.T, d *run.Dir, commit, name string) int {
	t.Helper()
	ents, err := os.ReadDir(d.File("checks", commit))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int][2]bool{}
	for _, e := range ents {
		rest, ok := strings.CutPrefix(e.Name(), name+".t")
		if !ok {
			continue
		}
		turnText, ext, ok := strings.Cut(rest, ".")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(turnText)
		if err != nil {
			continue
		}
		v := seen[n]
		switch ext {
		case "json":
			v[0] = true
		case "log":
			v[1] = true
		}
		seen[n] = v
	}
	var turns []int
	for n, v := range seen {
		if !v[0] || !v[1] {
			t.Errorf("set-aside %s.t%d is incomplete: json=%v log=%v", name, n, v[0], v[1])
		}
		turns = append(turns, n)
	}
	if len(turns) != 1 {
		t.Fatalf("set-aside turns for %s = %v, want exactly one pair", name, turns)
	}
	return turns[0]
}

func TestTheCheckFixPromptQuotesALocalFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
		var logText strings.Builder
		for i := 1; i <= 150; i++ {
			switch i {
			case 149:
				logText.WriteString("```\n")
			case 150:
				logText.WriteString("\x1b[31mboom\n")
			default:
				fmt.Fprintf(&logText, "line %d\n", i)
			}
		}
		firstHead := sha("feat: implement X")
		w.checkOutcome = func(_ context.Context, s checkrun.Spec, head string) (checkrun.Outcome, error) {
			if head == firstHead {
				if err := os.WriteFile(s.Log, []byte(logText.String()), 0o600); err != nil {
					return checkrun.Outcome{}, err
				}
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		prompt := lastCheckFixPrompt(w)
		if prompt == "" {
			t.Fatal("no check fix prompt")
		}
		logPath := d.CheckLog(firstHead, "test")
		for _, want := range []string{
			"- test (fail): " + logPath,
			"### test: exit 2",
			"```sh\nmake check\n```",
			"Its log is " + logPath + ". Its last lines (the log is longer: read the file for the rest):",
			"````text",
			"line 51\n",
			"\u241b[31mboom",
			" You can run a local check's command in the worktree",
			", the commit kingpin published on " + st.Branch + " (local):",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("check fix prompt lacks %q:\n%s", want, prompt)
			}
		}
		for _, bad := range []string{"line 50\n", "gh run view", "Do not run a GitHub check", "pushed"} {
			if strings.Contains(prompt, bad) {
				t.Errorf("check fix prompt has %q:\n%s", bad, prompt)
			}
		}
		fail, ok := eventWithPrefix(t, d, KindCheck, "check test: fail")
		if !ok {
			t.Fatalf("no fail event: %+v", eventsOf(t, d, KindCheck))
		}
		if want := "\n(the log's last lines)\nline 51\n"; !strings.Contains(fail.Text, want) {
			t.Errorf("fail event %q lacks %q", fail.Text, want)
		}
	})
}

func TestTheCheckFixPromptCutsAOneLineLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
		logData := "b" + strings.Repeat("a", 1_000_000)
		firstHead := sha("feat: implement X")
		w.checkOutcome = func(_ context.Context, s checkrun.Spec, head string) (checkrun.Outcome, error) {
			if head == firstHead {
				if err := os.WriteFile(s.Log, []byte(logData), 0o600); err != nil {
					return checkrun.Outcome{}, err
				}
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		prompt := lastCheckFixPrompt(w)
		if !strings.Contains(prompt, strings.Repeat("a", 20000)) {
			t.Error("check fix prompt does not hold a run of 20,000 a's")
		}
		if strings.Contains(prompt, "b"+"aaa") {
			t.Error("check fix prompt holds b followed by a's")
		}
		logPath := d.CheckLog(firstHead, "test")
		marker := "Its log is " + logPath + ". Its last lines (the log is longer: read the file for the rest):\n\n"
		i := strings.Index(prompt, marker)
		if i < 0 {
			t.Fatalf("check fix prompt lacks the log marker:\n%s", prompt)
		}
		rest := prompt[i+len(marker):]
		block, _, ok := strings.Cut(rest, "\n```")
		if !ok {
			t.Fatalf("no closing fence after the log marker:\n%s", rest)
		}
		if n := strings.Count(block, "a"); n != 20000 {
			t.Errorf("fenced log block holds %d a's, want 20000", n)
		}
		if strings.Contains(block, "b") {
			t.Error("fenced log block holds b")
		}
	})
}

func TestTheCheckFixPromptNamesTheChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
		firstHead := sha("feat: implement X")
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, head string) (checkrun.Outcome, error) {
			if head == firstHead {
				return checkrun.Outcome{Exit: 0, Changes: []string{" M a.go"}, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		prompt := lastCheckFixPrompt(w)
		for _, want := range []string{
			"### test: changed the worktree",
			"Commit what\nbelongs to the change, and remove the rest:",
			"```text\n M a.go\n```",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("check fix prompt lacks %q:\n%s", want, prompt)
			}
		}
	})
}

func TestTheCheckFixPromptInAPRRun(t *testing.T) {
	firstHead := sha("feat: implement X")
	actionsLink := "https://github.com/o/r/actions/runs/11/job/1"
	t.Run("local only fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "origin/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
			w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: actionsLink}}
			}
			w.checkOutcome = func(_ context.Context, _ checkrun.Spec, head string) (checkrun.Outcome, error) {
				if head == firstHead {
					return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
				}
				return checkrun.Outcome{Duration: time.Second}, nil
			}
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			prompt := lastCheckFixPrompt(w)
			if !strings.Contains(prompt, "### local/test: exit 2") {
				t.Errorf("check fix prompt lacks local/test block:\n%s", prompt)
			}
			if strings.Contains(prompt, "gh run view") {
				t.Errorf("check fix prompt names gh run view:\n%s", prompt)
			}
		})
	})
	t.Run("both fail", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "origin/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
			w.gh.checksFor = func(head string, _ time.Duration) []review.CheckRun {
				if head == firstHead {
					return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: actionsLink}}
				}
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: actionsLink}}
			}
			w.checkOutcome = func(_ context.Context, _ checkrun.Spec, head string) (checkrun.Outcome, error) {
				if head == firstHead {
					return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
				}
				return checkrun.Outcome{Duration: time.Second}, nil
			}
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			prompt := lastCheckFixPrompt(w)
			for _, want := range []string{
				"Read each GitHub check's failure from its log",
				" Do not run a GitHub check again yourself",
				"### local/test: exit 2",
			} {
				if !strings.Contains(prompt, want) {
					t.Errorf("check fix prompt lacks %q:\n%s", want, prompt)
				}
			}
		})
	})
}

func TestARejectedLocalCheckRunsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
		calls := 0
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			w.mu.Lock()
			calls++
			n := calls
			w.mu.Unlock()
			if n == 1 {
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		rejectCheckFixes(w)
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		commit := st.Pushed
		callsMade := checkCallsOf(w)
		if len(callsMade) != 2 || callsMade[0].Command != "make check" || callsMade[1].Command != "make check" ||
			callsMade[0].Head != commit || callsMade[1].Head != commit {
			t.Fatalf("checkCalls = %+v, want make check twice on %s", callsMade, commit)
		}
		n := checkAsideTurn(t, d, commit, "test")
		if n <= 0 {
			t.Errorf("set-aside turn = %d, want the check-fix turn", n)
		}
		rec, err := d.ReadCheckRecord(commit, "test")
		if err != nil || rec == nil || rec.Exit != 0 {
			t.Errorf("test.json = %+v, %v; want Exit 0", rec, err)
		}
		wantEvent := fmt.Sprintf("kingpin runs test again on %s, whose failures the lead rejected", short(commit))
		if !hasEvent(t, d, KindChecks, wantEvent) {
			t.Errorf("no KindChecks event %q: %+v", wantEvent, eventsOf(t, d, KindChecks))
		}
		found := false
		for _, body := range branchComments(t, d) {
			if strings.Contains(body, "kingpin runs test again on") {
				found = true
			}
		}
		if !found {
			t.Errorf("no fix comment holds kingpin runs test again on: %v", branchComments(t, d))
		}
	})
}

func TestARejectedLocalAndGitHubCheckRunAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
		oldLink := "https://github.com/o/r/actions/runs/11/job/1"
		newLink := "https://github.com/o/r/actions/runs/11/job/2"
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			a, _ := w.gh.RunAttempt(context.Background(), 11)
			if a > 1 {
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: newLink}}
			}
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: oldLink}}
		}
		calls := 0
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			w.mu.Lock()
			calls++
			n := calls
			w.mu.Unlock()
			if n == 1 {
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		rejectCheckFixes(w)
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if calls := w.gh.rerunCalls(); !slices.Equal(calls, []int64{11}) {
			t.Errorf("rerunCalls = %v, want [11]", calls)
		}
		checkAsideTurn(t, d, st.Pushed, "test")
		wantEvent := fmt.Sprintf("kingpin asked GitHub to run ci again, and runs local/test again itself, on %s, whose failures the lead rejected", short(st.Pushed))
		if !hasEvent(t, d, KindChecks, wantEvent) {
			t.Errorf("no KindChecks event %q: %+v", wantEvent, eventsOf(t, d, KindChecks))
		}
		comment := commentContaining(w, "kind=check-fix-t")
		if !strings.Contains(comment, " kingpin runs local/test again itself on the same commit.") {
			t.Errorf("check fix comment lacks the local rerun note:\n%s", comment)
		}
	})
}

func TestKillAtEveryPointWhenALocalCheckIsRejected(t *testing.T) {
	setup := func(w *world) *run.Dir {
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(context.Background(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
		calls := 0
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			w.mu.Lock()
			calls++
			n := calls
			w.mu.Unlock()
			if n == 1 {
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role != profile.Lead {
				return "", false, false
			}
			if !strings.Contains(prompt, "## Step: fix failing checks") && !strings.Contains(prompt, "fix the failing checks") {
				return "", false, false
			}
			return reply("A flaky test.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "test", Rejected: "a flaky test: it passes on main"}}}), false, true
		}
		return w.newRun(func(st *run.State) { localRun(st) })
	}
	var baseline *world
	var baselineRound, baselineSeq int
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("baseline: %s: %s", st.Status, st.Reason)
		}
		baseline, baselineRound, baselineSeq = w, st.Round, st.CheckFixSeq
	})
	if t.Failed() {
		return
	}
	t.Logf("%d crash points: %s", len(baseline.points), strings.Join(baseline.points, " "))
	for k := 1; k <= len(baseline.points); k++ {
		point := baseline.points[k-1]
		t.Run(fmt.Sprintf("%02d-%s", k, point), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := setup(w)
				w.crashAt = k
				crashed, err := w.loop(t.Context(), d)
				if crashed == "" {
					t.Fatalf("no crash at point %d (err %v)", k, err)
				}
				w.crashAt = 0
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("after a crash at %s: %s: %s", crashed, st.Status, st.Reason)
				}
				if st.Round != baselineRound || st.CheckFixSeq != baselineSeq {
					t.Errorf("after a crash at %s: round %d check fixes %d; baseline round %d check fixes %d", crashed, st.Round, st.CheckFixSeq, baselineRound, baselineSeq)
				}
				commit := st.Pushed
				calls := checkCallsOf(w)
				if len(calls) != 2 {
					t.Fatalf("after a crash at %s: %d checks ran, want 2: %+v", crashed, len(calls), calls)
				}
				for _, c := range calls {
					if c.Command != "make check" || c.Head != commit {
						t.Errorf("after a crash at %s: check call = %+v, want make check on %s", crashed, c, commit)
					}
				}
				checkAsideTurn(t, d, commit, "test")
				rec, err := d.ReadCheckRecord(commit, "test")
				if err != nil || rec == nil || rec.Exit != 0 {
					t.Errorf("after a crash at %s: test.json = %+v, %v; want Exit 0", crashed, rec, err)
				}
			})
		})
	}
}

func TestTheReviewerSeesLocalChecks(t *testing.T) {
	t.Run("no pull request", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.noGH = true
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n  - name: lint\n    run: make lint\n")
			d := w.newRun(func(st *run.State) { localRun(st) })
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			prompt := w.prompts["reviewer"][0]
			line := grepLine(prompt, "The checks on "+short(st.Reviewed)+":")
			for _, want := range []string{"test", "lint"} {
				if !strings.Contains(line, want) {
					t.Errorf("reviewer checks line %q lacks %q", line, want)
				}
			}
		})
	})
	t.Run("pull request", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "origin/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
			w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
			}
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			prompt := w.prompts["reviewer"][0]
			line := grepLine(prompt, "The checks on "+short(st.Reviewed)+":")
			for _, want := range []string{"local/test", "ci"} {
				if !strings.Contains(line, want) {
					t.Errorf("reviewer checks line %q lacks %q", line, want)
				}
			}
		})
	})
}

func TestFence(t *testing.T) {
	for _, c := range []struct {
		name  string
		text  string
		ticks int
	}{
		{"plain text", "hello", 3},
		{"three backticks", "a\n```\nb", 4},
		{"five backticks", "x" + strings.Repeat("`", 5) + "y", 6},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := strings.Repeat("`", c.ticks)
			want := f + "text\n" + c.text + "\n" + f
			if got := fence("text", c.text); got != want {
				t.Errorf("fence = %q, want %q", got, want)
			}
		})
	}
}

func TestACheckEventSaysHowItEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		firstHead := sha("feat: implement X")
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, head string) (checkrun.Outcome, error) {
			if head == firstHead {
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		failLine := "check test: fail (exit 2) after 1s; log: " + d.CheckLog(firstHead, "test")
		var starts, fail, pass int
		for _, e := range eventsOf(t, d, KindCheck) {
			first, _, _ := strings.Cut(e.Text, "\n")
			if strings.Contains(e.Text, ": make test, on ") {
				starts++
				if e.Tool != "" {
					t.Errorf("start event %q has Tool %q, want empty", e.Text, e.Tool)
				}
			}
			if first == failLine {
				fail++
				if e.Tool != CheckFailed {
					t.Errorf("fail event %q has Tool %q, want %q", first, e.Tool, CheckFailed)
				}
			}
			if e.Text == "check test: pass after 1s" {
				pass++
				if e.Tool != CheckPassed {
					t.Errorf("pass event %q has Tool %q, want %q", e.Text, e.Tool, CheckPassed)
				}
			}
		}
		if starts < 2 || fail != 1 || pass != 1 {
			t.Errorf("check events: %d starts, %d fail, %d pass; want 2, 1, 1: %+v", starts, fail, pass, eventsOf(t, d, KindCheck))
		}
	})
}

func TestARecordedCheckSaysHowItEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n    timeout: 5m\n  - name: lint\n    run: make lint\n    timeout: 5m\n")
		firstHead := sha("feat: implement X")
		d := w.newRun(func(st *run.State) { localRun(st) })
		if err := d.WriteCheckRecord(firstHead, run.CheckRecord{
			Name: "test", Command: "make test", Timeout: profile.Duration(5 * time.Minute),
			Outcome: checkrun.Outcome{Exit: 2, Duration: time.Second},
		}); err != nil {
			t.Fatal(err)
		}
		if err := d.WriteCheckRecord(firstHead, run.CheckRecord{
			Name: "lint", Command: "make lint", Timeout: profile.Duration(5 * time.Minute),
			Outcome: checkrun.Outcome{Duration: time.Second},
		}); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		for _, c := range checkCallsOf(w) {
			if c.Head == firstHead {
				t.Errorf("check ran on %s despite its record: %+v", short(firstHead), c)
			}
		}
		failFirst := "check test: fail (exit 2) after 1s (recorded earlier, not run again); log: " + d.CheckLog(firstHead, "test")
		passText := "check lint: pass after 1s (recorded earlier, not run again)"
		var fail, pass int
		for _, e := range eventsOf(t, d, KindCheck) {
			first, _, _ := strings.Cut(e.Text, "\n")
			if first == failFirst {
				fail++
				if e.Tool != CheckFailed {
					t.Errorf("recorded fail event has Tool %q, want %q", e.Tool, CheckFailed)
				}
			}
			if e.Text == passText {
				pass++
				if e.Tool != CheckPassed {
					t.Errorf("recorded pass event has Tool %q, want %q", e.Tool, CheckPassed)
				}
			}
		}
		if fail != 1 {
			t.Errorf("recorded fail events = %d, want 1: %+v", fail, eventsOf(t, d, KindCheck))
		}
		if pass != 1 {
			t.Errorf("recorded pass events = %d, want 1: %+v", pass, eventsOf(t, d, KindCheck))
		}
	})
}

func TestABranchRunsCheckFixSaysPushed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make check\n")
		firstHead := sha("feat: implement X")
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, head string) (checkrun.Outcome, error) {
			if head == firstHead {
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		prompt := lastCheckFixPrompt(w)
		if prompt == "" {
			t.Fatal("no check fix prompt")
		}
		if want := ", the commit kingpin pushed to " + st.Branch + " on origin:"; !strings.Contains(prompt, want) {
			t.Errorf("check fix prompt lacks %q:\n%s", want, prompt)
		}
	})
}

func TestTheCheckFixPromptOnAnEmptyOrUnreadableLog(t *testing.T) {
	for _, c := range []struct {
		name       string
		changeLog  func(s checkrun.Spec) error
		want       func(logPath string) string
		wantSuffix string
	}{
		{
			name: "empty",
			changeLog: func(s checkrun.Spec) error {
				return os.Truncate(s.Log, 0)
			},
			want: func(logPath string) string {
				return "Its log is " + logPath + ", and it is empty."
			},
			wantSuffix: "(the log is empty)",
		},
		{
			name: "unreadable",
			changeLog: func(s checkrun.Spec) error {
				return os.Remove(s.Log)
			},
			want: func(logPath string) string {
				return "Its log is " + logPath + ", and kingpin cannot read it: "
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.noGH = true
				w.agent.findings = map[int][]review.Finding{1: {}}
				base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
				if err != nil {
					t.Fatal(err)
				}
				setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
				firstHead := sha("feat: implement X")
				w.checkOutcome = func(_ context.Context, s checkrun.Spec, head string) (checkrun.Outcome, error) {
					if head == firstHead {
						if err := c.changeLog(s); err != nil {
							return checkrun.Outcome{}, err
						}
						return checkrun.Outcome{Exit: 1, Duration: time.Second}, nil
					}
					return checkrun.Outcome{Duration: time.Second}, nil
				}
				d := w.newRun(func(st *run.State) { localRun(st) })
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("run: %s: %s", st.Status, st.Reason)
				}
				logPath := d.CheckLog(firstHead, "test")
				prompt := lastCheckFixPrompt(w)
				if !strings.Contains(prompt, c.want(logPath)) {
					t.Errorf("check fix prompt lacks %q:\n%s", c.want(logPath), prompt)
				}
				if c.wantSuffix != "" {
					fail, ok := eventWithPrefix(t, d, KindCheck, "check test: fail")
					if !ok {
						t.Fatalf("no fail event: %+v", eventsOf(t, d, KindCheck))
					}
					if !strings.HasSuffix(fail.Text, c.wantSuffix) {
						t.Errorf("fail event %q does not end with %q", fail.Text, c.wantSuffix)
					}
				}
			})
		})
	}
}

func TestAPRRunStopsWhenItCannotFetchTheBaseForItsChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "Step: Implement") {
				w.repo.mu.Lock()
				w.repo.fetchErr = errors.New("boom")
				w.repo.mu.Unlock()
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Step != StepChecks {
			t.Fatalf("run: %s at step %s: %s", st.Status, st.Step, st.Reason)
		}
		if want := "fetching main to read its .kingpin.yaml: boom"; !strings.HasPrefix(st.Reason, want) {
			t.Errorf("reason = %q, want prefix %q", st.Reason, want)
		}
		if st.LocalChecks == nil || st.LocalChecks.Error != st.Reason {
			t.Errorf("LocalChecks = %+v, want Error = %q", st.LocalChecks, st.Reason)
		}
		if calls := checkCallsOf(w); len(calls) != 0 {
			t.Errorf("checkCalls = %+v, want none", calls)
		}
	})
}

func TestARejectedLocalCheckThatCannotBeSetAsideStopsTheRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		firstHead := sha("feat: implement X")
		calls := 0
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			w.mu.Lock()
			calls++
			n := calls
			w.mu.Unlock()
			if n == 1 {
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		rejectCheckFixes(w)
		d := w.newRun(func(st *run.State) { localRun(st) })
		for i := 1; i <= 40; i++ {
			dir := d.File("checks", firstHead, fmt.Sprintf("test.t%d.json", i))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if want := "setting aside the failed record of test on " + short(firstHead) + " to run it again: "; !strings.Contains(st.Reason, want) {
			t.Errorf("reason %q lacks %q", st.Reason, want)
		}
		record := d.CheckRecordPath(firstHead, "test")
		for _, want := range []string{"Remove " + record, "kingpin resume runs test again"} {
			if !strings.Contains(st.Reason, want) {
				t.Errorf("reason %q lacks %q", st.Reason, want)
			}
		}
		found := false
		for _, body := range branchComments(t, d) {
			if strings.Contains(body, "kingpin did not run the rejected checks again: ") {
				found = true
			}
		}
		if !found {
			t.Errorf("no fix comment says kingpin did not run the rejected checks again: %v", branchComments(t, d))
		}
		if err := os.Remove(record); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after removing the record and resuming: %s: %s", st.Status, st.Reason)
		}
		if calls := checkCallsOf(w); len(calls) != 2 {
			t.Errorf("checkCalls = %+v, want 2", calls)
		}
	})
}

func TestARejectedLocalCheckThatCannotBeSetAsideInAPRRunNamesItsRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		var d *run.Dir
		calls := 0
		w.checkOutcome = func(_ context.Context, _ checkrun.Spec, head string) (checkrun.Outcome, error) {
			w.mu.Lock()
			calls++
			n := calls
			w.mu.Unlock()
			if n == 1 {
				for i := 1; i <= 40; i++ {
					dir := d.File("checks", head, fmt.Sprintf("test.t%d.json", i))
					if err := os.MkdirAll(dir, 0o700); err != nil {
						return checkrun.Outcome{}, err
					}
				}
				return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
			}
			return checkrun.Outcome{Duration: time.Second}, nil
		}
		rejectCheckFixes(w)
		d = w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		commit := st.Pushed
		record := d.CheckRecordPath(commit, "test")
		for _, want := range []string{"Remove " + record, "kingpin resume runs local/test again"} {
			if !strings.Contains(st.Reason, want) {
				t.Errorf("reason %q lacks %q", st.Reason, want)
			}
		}
		if strings.Contains(st.Reason, "local/test.json") {
			t.Errorf("reason %q names local/test.json", st.Reason)
		}
		if err := os.Remove(record); err != nil {
			t.Fatalf("removing the named record %s: %v", record, err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after removing the record and resuming: %s: %s", st.Status, st.Reason)
		}
		if calls := checkCallsOf(w); len(calls) != 2 {
			t.Errorf("checkCalls = %+v, want 2", calls)
		}
	})
}

func TestALeftoverCheckThatCannotBeStoppedIsAWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { localRun(st) })
		p := harness.Proc{PID: 777, Start: "s"}
		if err := d.SetCheckProc(&p); err != nil {
			t.Fatal(err)
		}
		w.stopProcErr = errors.New("boom")
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		want := "stopping the check an earlier loop left running (pid 777): boom"
		if !hasEvent(t, d, KindWarning, want) {
			t.Errorf("no warning %q: %+v", want, eventsOf(t, d, KindWarning))
		}
		if q, err := d.CheckProc(); err != nil || q != nil {
			t.Errorf("CheckProc after the run = %+v, %v; want nil, nil", q, err)
		}
	})
}

func TestCheckProcFileErrorsAreWarnings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		d := w.newRun(func(st *run.State) { localRun(st) })
		running := d.File("checks", "running.json")
		if err := os.MkdirAll(running, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(running, "keep"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if calls := checkCallsOf(w); len(calls) != 1 {
			t.Errorf("checkCalls = %+v, want 1", calls)
		}
		var texts []string
		for _, e := range eventsOf(t, d, KindWarning) {
			texts = append(texts, e.Text)
		}
		joined := strings.Join(texts, "\n")
		for _, want := range []string{
			"reading the check an earlier loop left running (",
			"clearing the check an earlier loop left running (",
			"recording the check's process (pid 4242): ",
			"clearing the check's process: ",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("warnings lack %q: %v", want, texts)
			}
		}
	})
}

func TestACheckWhoseRecordCannotBeWrittenStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		firstHead := sha("feat: implement X")
		d := w.newRun(func(st *run.State) { localRun(st) })
		record := d.CheckRecordPath(firstHead, "test")
		if err := os.MkdirAll(record, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(record, "keep"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		warned := false
		for _, e := range eventsOf(t, d, KindWarning) {
			if strings.Contains(e.Text, "running the check again") {
				warned = true
			}
		}
		if !warned {
			t.Errorf("no warning says running the check again: %+v", eventsOf(t, d, KindWarning))
		}
		if calls := checkCallsOf(w); len(calls) != 1 {
			t.Errorf("checkCalls = %+v, want 1", calls)
		}
		if st.Status != run.Stopped || !strings.Contains(st.Reason, record) {
			t.Errorf("run: %s: %q; want stopped naming %s", st.Status, st.Reason, record)
		}
	})
}

func TestAChecksDirectoryThatCannotBeMadeStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		firstHead := sha("feat: implement X")
		d := w.newRun(func(st *run.State) { localRun(st) })
		dir := d.File("checks", firstHead)
		if err := os.MkdirAll(d.File("checks"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if calls := checkCallsOf(w); len(calls) != 0 {
			t.Errorf("checkCalls = %+v, want none", calls)
		}
		if st.Status != run.Stopped || !strings.Contains(st.Reason, dir) {
			t.Errorf("run: %s: %q; want stopped naming %s", st.Status, st.Reason, dir)
		}
	})
}

func TestACancelDuringACheckStopsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		firstHead := sha("feat: implement X")
		var d *run.Dir
		canceled := false
		w.checkOutcome = func(ctx context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			if err := d.Post(run.Message{Kind: run.MsgCancel}); err != nil {
				return checkrun.Outcome{}, err
			}
			select {
			case <-ctx.Done():
				w.mu.Lock()
				canceled = true
				w.mu.Unlock()
				return checkrun.Outcome{}, ctx.Err()
			case <-time.After(time.Hour):
				return checkrun.Outcome{Duration: time.Second}, nil
			}
		}
		d = w.newRun(func(st *run.State) { localRun(st) })
		start := time.Now()
		st := mustLoop(t, w, d)
		elapsed := time.Since(start)
		if st.Status != run.Ended || st.Reason != "canceled by a person" {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if w.repo.branchDeleted() {
			t.Error("a canceled local run deleted its branch")
		}
		w.mu.Lock()
		gotCanceled := canceled
		w.mu.Unlock()
		if !gotCanceled {
			t.Error("the check did not see its context canceled")
		}
		if _, err := os.Stat(d.CheckRecordPath(firstHead, "test")); !os.IsNotExist(err) {
			t.Errorf("record exists after cancel: %v", err)
		}
		if elapsed >= time.Hour {
			t.Errorf("cancel took %s of virtual time, want less than an hour", elapsed)
		}
	})
}

func TestAReviewRunRunsTheBasesChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		head := w.repo.commit("feat: X")
		if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
			t.Fatal(err)
		}
		pr := &github.PR{Number: 7, URL: "https://github.com/o/r/pull/7", Title: "feat: X", Body: "A description.\n", HeadRefName: w.repo.branch, BaseRefName: "main", State: "OPEN"}
		w.gh.prs = append(w.gh.prs, pr)
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		d := w.newRun(func(st *run.State) {
			st.Kind, st.Issue, st.Pushed, st.Round, st.Step = run.KindReview, nil, head, 1, StepChecks
			st.PR = &run.PR{Number: pr.Number, URL: pr.URL}
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		calls := checkCallsOf(w)
		if len(calls) != 1 || calls[0].Command != "make test" || calls[0].Head != head {
			t.Errorf("checkCalls = %+v, want make test once on %s", calls, head)
		}
		if !hasEvent(t, d, KindCheck, "check local/test: pass after 1s") {
			t.Errorf("no local pass event: %+v", eventsOf(t, d, KindCheck))
		}
		if prompt := w.prompts["reviewer"][0]; !strings.Contains(prompt, "local/test") {
			t.Errorf("reviewer prompt lacks local/test:\n%s", prompt)
		}
	})
}

func TestReadingTheBasesFileAfterACancelRecordsNothing(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(w *world)
	}{
		{"fetch fails", func(w *world) {
			w.repo.mu.Lock()
			w.repo.fetchErr = errors.New("boom")
			w.repo.mu.Unlock()
		}},
		{"resolve fails", func(w *world) {
			w.repo.mu.Lock()
			w.repo.resolveRefErrFor = "origin/main"
			w.repo.resolveRefErr = errors.New("boom")
			w.repo.mu.Unlock()
		}},
		{"EntryAt fails", func(w *world) {}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := w.newRun(func(st *run.State) {
					st.Pushed = sha("pushed")
					st.Round = 1
					st.PR = &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
				})
				l, err := newLoop(d, w.state(d), w.deps())
				if err != nil {
					t.Fatal(err)
				}
				sentinel := &run.LocalChecks{Ref: "sentinel"}
				l.st.LocalChecks = sentinel
				c.set(w)
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				_, err = l.repoChecks(ctx, true)
				if err == nil || !errors.Is(err, context.Canceled) {
					t.Fatalf("repoChecks = %v, want context.Canceled", err)
				}
				var stop *Stop
				if errors.As(err, &stop) {
					t.Errorf("repoChecks error = %v, a *Stop; want the context's error", err)
				}
				if l.st.LocalChecks != sentinel || sentinel.Ref != "sentinel" {
					t.Errorf("LocalChecks = %+v, want the sentinel unchanged", l.st.LocalChecks)
				}
			})
		})
	}
}

func TestStartLocalPassesGitsHeadError(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Pushed = sha("pushed")
		st.Round = 1
	})
	l, err := newLoop(d, w.state(d), w.deps())
	if err != nil {
		t.Fatal(err)
	}
	headErr := errors.New("head boom")
	w.repo.mu.Lock()
	w.repo.headErr = headErr
	w.repo.mu.Unlock()
	err = l.startLocal(t.Context(), []repoconf.Check{{Name: "test", Run: "make test"}})
	if !errors.Is(err, headErr) {
		t.Fatalf("startLocal error = %v, want %v", err, headErr)
	}
	if strings.Contains(err.Error(), "is not the published") {
		t.Errorf("startLocal error = %q, want the Head error, not the published-commit error", err)
	}
}

func TestTheLocalCheckFixPromptOffersTheSidekick(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "test.log")
	if err := os.WriteFile(logPath, []byte("boom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		sidekick bool
		want     string
	}{
		{"sidekick", true, "Fix each failure or delegate the fix, and commit."},
		{"no sidekick", false, "Fix each failure, and commit."},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			d := w.newRun(func(st *run.State) {
				st.Pushed = sha("pushed")
				st.Round = 1
				if c.sidekick {
					st.Bindings.Sidekick = &profile.Binding{Name: "side", Profile: harness.Profile{Harness: "hax", Model: "m"}}
				}
				st.Failing = []review.CheckRun{{
					Name: "test", Bucket: review.BucketFail,
					Local: &review.LocalCheck{Name: "test", Command: "make test", Result: "exit 1", Log: logPath},
				}}
			})
			l, err := newLoop(d, w.state(d), w.deps())
			if err != nil {
				t.Fatal(err)
			}
			prompt := l.checkFixPrompt()
			if !strings.Contains(prompt, c.want) {
				t.Errorf("check fix prompt lacks %q:\n%s", c.want, prompt)
			}
		})
	}
}

func TestALocalCheckCommandIsMadePrintable(t *testing.T) {
	t.Run("prompt", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "test.log")
		if err := os.WriteFile(logPath, []byte("boom\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		w := newWorld(t)
		d := w.newRun(func(st *run.State) {
			st.Pushed = sha("pushed")
			st.Round = 1
			st.Failing = []review.CheckRun{{
				Name: "test", Bucket: review.BucketFail,
				Local: &review.LocalCheck{Name: "test", Command: "printf '\x1b[31m'\r", Result: "exit 1", Log: logPath},
			}}
		})
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		prompt := l.checkFixPrompt()
		for _, want := range []string{"\u241b[31m", "\u240d"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("check fix prompt lacks %q:\n%s", want, prompt)
			}
		}
		for _, bad := range []string{"\x1b", "\r"} {
			if strings.Contains(prompt, bad) {
				t.Errorf("check fix prompt holds raw %q:\n%s", bad, prompt)
			}
		}
	})
	t.Run("start event", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.noGH = true
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks:\n  - name: test\n    run: \"echo \\e[31mred\"\n")
			d := w.newRun(func(st *run.State) { localRun(st) })
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			start, ok := eventWithPrefix(t, d, KindCheck, "check test: echo")
			if !ok {
				t.Fatalf("no start event: %+v", eventsOf(t, d, KindCheck))
			}
			if !strings.Contains(start.Text, "\u241b[31mred") {
				t.Errorf("start event %q lacks the printable ESC", start.Text)
			}
			if strings.Contains(start.Text, "\x1b") {
				t.Errorf("start event holds a raw ESC: %q", start.Text)
			}
		})
	})
}

func TestTheVerdictStopsWhenGitHubsChecksCannotBeRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Reviewer {
				w.gh.mu.Lock()
				w.gh.checksErr = errors.New("boom")
				w.gh.mu.Unlock()
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Ready {
			t.Fatalf("run: %s ready %v: %s", st.Status, st.Ready, st.Reason)
		}
		if !strings.Contains(st.Reason, "boom") {
			t.Errorf("reason = %q, want it to hold boom", st.Reason)
		}
	})
}

func TestAPRRunStopsWhenAChecksStartFailsAfterTheSettle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		w.checkOutcome = func(context.Context, checkrun.Spec, string) (checkrun.Outcome, error) {
			return checkrun.Outcome{}, errors.New("boom")
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		for _, want := range []string{"running the check test on ", "boom. kingpin resume runs it again"} {
			if !strings.Contains(st.Reason, want) {
				t.Errorf("reason %q lacks %q", st.Reason, want)
			}
		}
	})
}

func TestARecordWithAnotherTimeoutIsNotReused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n    timeout: 5m\n")
		firstHead := sha("feat: implement X")
		d := w.newRun(func(st *run.State) { localRun(st) })
		if err := d.WriteCheckRecord(firstHead, run.CheckRecord{
			Name: "test", Command: "make test", Timeout: profile.Duration(time.Minute),
			Outcome: checkrun.Outcome{Exit: 2, Duration: time.Second},
		}); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.CheckFixSeq != 0 {
			t.Fatalf("run: %s ready %v check fixes %d: %s", st.Status, st.Ready, st.CheckFixSeq, st.Reason)
		}
		calls := checkCallsOf(w)
		found := false
		for _, c := range calls {
			if c.Head == firstHead && c.Command == "make test" && c.Timeout == 5*time.Minute {
				found = true
			}
		}
		if !found {
			t.Errorf("checkCalls = %+v, want make test on %s with timeout 5m", calls, firstHead)
		}
		for _, e := range eventsOf(t, d, KindCheck) {
			if strings.Contains(e.Text, "(recorded earlier") {
				t.Errorf("unexpected recorded event: %q", e.Text)
			}
		}
	})
}

func TestAStoppedChecksStepWaitsForItsCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		var d *run.Dir
		var mu sync.Mutex
		canceled, returned := false, false
		done := make(chan struct{})
		w.checkOutcome = func(ctx context.Context, _ checkrun.Spec, _ string) (checkrun.Outcome, error) {
			defer close(done)
			if err := d.Post(run.Message{Kind: run.MsgCancel}); err != nil {
				return checkrun.Outcome{}, err
			}
			select {
			case <-ctx.Done():
				mu.Lock()
				canceled = true
				mu.Unlock()
				time.Sleep(10 * time.Minute)
				mu.Lock()
				returned = true
				mu.Unlock()
				return checkrun.Outcome{}, ctx.Err()
			case <-time.After(time.Hour):
				return checkrun.Outcome{Duration: time.Second}, nil
			}
		}
		d = w.newRun(func(st *run.State) { localRun(st) })
		start := time.Now()
		st := mustLoop(t, w, d)
		elapsed := time.Since(start)
		mu.Lock()
		gotCanceled, gotReturned := canceled, returned
		mu.Unlock()
		if st.Status != run.Ended || st.Reason != "canceled by a person" {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if !gotCanceled || !gotReturned {
			t.Errorf("canceled = %v, returned = %v; want both true as soon as the loop returns", gotCanceled, gotReturned)
		}
		if elapsed < 10*time.Minute || elapsed >= time.Hour {
			t.Errorf("elapsed = %s, want at least 10m and under 1h", elapsed)
		}
		<-done
	})
}

func TestPumpLocalReturnsTheContextsErrorAfterACancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := w.newRun(nil)
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		chk := repoconf.Check{Name: "test", Run: "make test"}
		finished := make(chan struct{})
		close(finished)
		rc := &runningCheck{
			check:    chk,
			timeout:  time.Minute,
			cancel:   func() {},
			finished: finished,
			err:      context.Canceled,
		}
		l.local = &localChecks{commit: sha("head"), checks: []repoconf.Check{chk}, next: 1, running: rc}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err = l.pumpLocal(ctx)
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("pumpLocal = %v, want context.Canceled", err)
		}
		var stop *Stop
		if errors.As(err, &stop) {
			t.Errorf("pumpLocal error = %v, a *Stop; want the context's error", err)
		}
	})
}

func TestAFinishedCheckWakesTheWait(t *testing.T) {
	t.Run("waitLocal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.noGH = true
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
			w.checkOutcome = func(context.Context, checkrun.Spec, string) (checkrun.Outcome, error) {
				time.Sleep(100 * time.Millisecond)
				return checkrun.Outcome{Duration: time.Second}, nil
			}
			d := w.newRun(func(st *run.State) { localRun(st) })
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			start, end := checkStartAndEnd(t, d)
			if got := end.Time.Sub(start.Time); got >= 500*time.Millisecond {
				t.Errorf("check took %s from start to end event, want under 500ms", got)
			}
		})
	})
	t.Run("sleep", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.agent.findings = map[int][]review.Finding{1: {}}
			base, err := w.repo.Resolve(t.Context(), "origin/main")
			if err != nil {
				t.Fatal(err)
			}
			setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
			w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
				if since < 10*time.Second {
					return nil
				}
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
			}
			w.checkOutcome = func(context.Context, checkrun.Spec, string) (checkrun.Outcome, error) {
				time.Sleep(100 * time.Millisecond)
				return checkrun.Outcome{Duration: time.Second}, nil
			}
			d := w.newRun(nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready {
				t.Fatalf("run: %s: %s", st.Status, st.Reason)
			}
			start, end := checkStartAndEnd(t, d)
			if got := end.Time.Sub(start.Time); got >= 500*time.Millisecond {
				t.Errorf("check took %s from start to end event, want under 500ms", got)
			}
		})
	})
}

func checkStartAndEnd(t *testing.T, d *run.Dir) (start, end harness.Event) {
	t.Helper()
	var haveStart, haveEnd bool
	for _, e := range eventsOf(t, d, KindCheck) {
		if strings.Contains(e.Text, ": make test, on ") {
			start, haveStart = e, true
		}
		if e.Tool == CheckPassed {
			end, haveEnd = e, true
		}
	}
	if !haveStart || !haveEnd {
		t.Fatalf("missing start or end check event: %+v", eventsOf(t, d, KindCheck))
	}
	return start, end
}

func TestTheSettleWaitStopsWhenACheckCannotStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.gh.checksFor = func(_ string, since time.Duration) []review.CheckRun {
			if since < 50*time.Second {
				return nil
			}
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
		}
		w.checkOutcome = func(context.Context, checkrun.Spec, string) (checkrun.Outcome, error) {
			return checkrun.Outcome{}, errors.New("boom")
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Ready {
			t.Fatalf("run: %s ready %v: %s", st.Status, st.Ready, st.Reason)
		}
		for _, want := range []string{"running the check test on ", "boom. kingpin resume runs it again"} {
			if !strings.Contains(st.Reason, want) {
				t.Errorf("reason %q lacks %q", st.Reason, want)
			}
		}
		pushes := eventsOf(t, d, KindPush)
		if len(pushes) == 0 {
			t.Fatal("no push event")
		}
		if elapsed := time.Since(pushes[0].Time); elapsed >= 50*time.Second {
			t.Errorf("the run stopped %s after the push, want under 50s", elapsed)
		}
	})
}

func TestTheSettleWaitStopsWhenGitHubCannotBeRead(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(w *world)
		want string
	}{
		{
			name: "the PR",
			set: func(w *world) {
				w.gh.mu.Lock()
				w.gh.prErr = errors.New("boom")
				w.gh.mu.Unlock()
			},
			want: "reading https://github.com/o/r/pull/7: boom",
		},
		{
			name: "its checks",
			set: func(w *world) {
				w.repo.mu.Lock()
				w.repo.remote[w.repo.branch] = sha("pushed")
				w.repo.mu.Unlock()
				w.gh.mu.Lock()
				w.gh.prs = []*github.PR{{Number: 7, URL: "https://github.com/o/r/pull/7", HeadRefName: w.repo.branch, BaseRefName: "main", State: "OPEN"}}
				w.gh.checksErr = errors.New("boom")
				w.gh.mu.Unlock()
			},
			want: "reading the checks on https://github.com/o/r/pull/7: boom",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := w.newRun(func(st *run.State) {
					st.Pushed = sha("pushed")
					st.Round = 1
					st.PR = &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
				})
				l, err := newLoop(d, w.state(d), w.deps())
				if err != nil {
					t.Fatal(err)
				}
				c.set(w)
				_, _, err = l.waitChecks(t.Context())
				var stop *Stop
				if !errors.As(err, &stop) {
					t.Fatalf("waitChecks = %v, want a *Stop", err)
				}
				if err.Error() != c.want {
					t.Errorf("waitChecks error = %q, want %q", err, c.want)
				}
			})
		})
	}
}

func TestTheBasesFileStopsTheRunWhenItsRefNamesNoCommit(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(w *world)
	}{
		{
			"resolve fails",
			func(w *world) {
				w.repo.mu.Lock()
				w.repo.resolveRefErrFor = "origin/main"
				w.repo.resolveRefErr = errors.New("boom")
				w.repo.mu.Unlock()
			},
		},
		{
			"no commit",
			func(w *world) {
				w.repo.mu.Lock()
				w.repo.resolveEmpty = true
				w.repo.mu.Unlock()
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := w.newRun(func(st *run.State) {
					st.Pushed = sha("pushed")
					st.Round = 1
					st.PR = &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
				})
				l, err := newLoop(d, w.state(d), w.deps())
				if err != nil {
					t.Fatal(err)
				}
				c.set(w)
				_, err = l.repoChecks(context.Background(), true)
				var stop *Stop
				if !errors.As(err, &stop) {
					t.Fatalf("repoChecks = %v, want a *Stop", err)
				}
				wants := []string{"origin/main names no commit, so kingpin cannot read its .kingpin.yaml: ", "kingpin resume reads it again"}
				if c.name == "resolve fails" {
					wants = append(wants, "boom")
				}
				for _, want := range wants {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("repoChecks error %q lacks %q", err, want)
					}
				}
				lc := l.st.LocalChecks
				if lc == nil || lc.Ref != "origin/main" || lc.Base != "" || lc.Found || lc.Error != err.Error() {
					t.Errorf("LocalChecks = %+v, want Ref origin/main, empty Base, Found false, Error %q", lc, err)
				}
				st, loadErr := d.Load()
				if loadErr != nil {
					t.Fatal(loadErr)
				}
				saved := st.LocalChecks
				if saved == nil || saved.Ref != "origin/main" || saved.Base != "" || saved.Found || saved.Error != err.Error() {
					t.Errorf("saved LocalChecks = %+v, want the same as %+v", saved, lc)
				}
			})
		})
	}
}

func TestRepoChecksReturnsTheSaveError(t *testing.T) {
	for _, c := range []struct {
		name string
		file string
	}{
		{"no file", ""},
		{"a valid file", "checks:\n  - name: test\n    run: make test\n"},
		{"a broken file", "checks:\n  - name: test\n    run: make test\n    bogus: 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := w.newRun(func(st *run.State) {
					st.Pushed = sha("pushed")
					st.Round = 1
					st.PR = &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
				})
				if c.file != "" {
					base, err := w.repo.Resolve(t.Context(), "origin/main")
					if err != nil {
						t.Fatal(err)
					}
					setBaseFile(w, base, c.file)
				}
				l, err := newLoop(d, w.state(d), w.deps())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(d.Path, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(d.Path, 0o700) })
				checks, err := l.repoChecks(context.Background(), true)
				if !errors.Is(err, fs.ErrPermission) {
					t.Fatalf("repoChecks error = %v, want fs.ErrPermission", err)
				}
				var stop *Stop
				if errors.As(err, &stop) {
					t.Errorf("repoChecks error = %v, a *Stop; want a save error", err)
				}
				if checks != nil {
					t.Errorf("repoChecks checks = %+v, want nil", checks)
				}
			})
		})
	}
}

func TestAFailedLocalCheckCountsWhenGitHubsChecksStayPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		link := "https://github.com/o/r/actions/runs/11/job/1"
		w.gh.checksFor = func(_ string, _ time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPending, Link: link}}
		}
		w.checkOutcome = func(context.Context, checkrun.Spec, string) (checkrun.Outcome, error) {
			return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if !strings.Contains(st.Reason, "--max-check-fixes") || strings.Contains(st.Reason, "--max-rounds") {
			t.Errorf("reason = %q, want --max-check-fixes and no --max-rounds", st.Reason)
		}
		if n := len(w.prompts["reviewer"]); n != 0 {
			t.Errorf("the reviewer ran %d turns, want none", n)
		}
		for _, e := range eventsOf(t, d, KindTurn) {
			if e.Role == profile.Reviewer {
				t.Errorf("a reviewer turn event ran: %+v", e)
			}
		}
	})
}

func TestAStepAfterTheBaseDropsItsChecksRunsNone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		base, err := w.repo.Resolve(t.Context(), "refs/heads/main")
		if err != nil {
			t.Fatal(err)
		}
		setBaseFile(w, base, "checks:\n  - name: test\n    run: make test\n")
		w.checkOutcome = func(context.Context, checkrun.Spec, string) (checkrun.Outcome, error) {
			w.repo.mu.Lock()
			delete(w.repo.files, base+":"+repoconf.File)
			w.repo.mu.Unlock()
			return checkrun.Outcome{Exit: 2, Duration: time.Second}, nil
		}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("run: %s: %s", st.Status, st.Reason)
		}
		if calls := checkCallsOf(w); len(calls) != 1 {
			t.Errorf("checkCalls = %+v, want 1", calls)
		}
		if !hasEvent(t, d, KindChecks, "no checks: the run has no remote") {
			t.Errorf("no no-checks event: %+v", eventsOf(t, d, KindChecks))
		}
	})
}
