package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
)

// shipLocalIssue ships a local issue whose first review finds a med, with
// extraArgs added to the command line. It returns the run and what kingpin
// printed.
func shipLocalIssue(t *testing.T, extraArgs ...string) (*run.Dir, *run.State, int, string) {
	t.Helper()
	t.Setenv("FAKE_MED", "1")
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet",
		"--checks-settle", "5s"}
	args = append(args, extraArgs...)
	code, out := kingpin(t, args...)
	dir, st := onlyRun(t)
	return dir, st, code, out
}

// shipToTheRoundLimit ships a local issue whose first review finds a med,
// at --max-rounds 1, so the run stops after that review. It returns the run
// and what kingpin printed.
func shipToTheRoundLimit(t *testing.T) (*run.Dir, *run.State, int, string) {
	t.Helper()
	return shipLocalIssue(t, "--max-rounds", "1")
}

func TestEndedHint(t *testing.T) {
	for _, c := range []struct {
		name     string
		st       run.State
		want     string
		contains string
	}{
		{"merged", run.State{ID: "r-1", Ready: true, Merged: &run.Merge{Base: "main"}}, "", ""},
		{"ready", run.State{ID: "r-1", Code: "K7QX", Ready: true, Base: "main"}, "", "--fix <findings|none>"},
		{"canceled pr", run.State{ID: "r-1", PR: &run.PR{Number: 7}}, "; kingpin review 7 starts a new run on its PR", ""},
		{"canceled pr with no PR", run.State{ID: "r-1", Publish: run.PublishPR}, "", ""},
		{"canceled branch", run.State{ID: "r-1", Publish: run.PublishBranch, Pushed: "abc", Branch: "kingpin/x", Base: "main"},
			"; kingpin review kingpin/x --base main starts a new run on its branch", ""},
		{"canceled local", run.State{ID: "r-1", Publish: run.PublishLocal, Pushed: "abc", Branch: "kingpin/x", Base: "trunk"},
			"; kingpin review kingpin/x --base trunk starts a new run on its branch", ""},
		{"canceled branch with nothing pushed", run.State{ID: "r-1", Publish: run.PublishBranch, Branch: "kingpin/x", Base: "main"}, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := endedHint(&c.st)
			switch {
			case c.contains != "":
				if !strings.Contains(got, c.contains) {
					t.Errorf("endedHint = %q, want it to contain %q", got, c.contains)
				}
			case got != c.want:
				t.Errorf("endedHint = %q, want %q", got, c.want)
			}
		})
	}
}

func TestResumeAnEndedLocalRunNamesItsReviewCommand(t *testing.T) {
	newEnv(t)
	dir, err := run.Create(run.Root(), "r-local-ended")
	if err != nil {
		t.Fatal(err)
	}
	st := &run.State{
		ID: "r-local-ended", Code: "K7QX", Kind: run.KindShip, Publish: run.PublishLocal,
		Base: "main", Branch: "kingpin/x", Pushed: "abc",
		Status: run.Ended, Reason: "canceled by a person",
	}
	if err := dir.Save(st); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "resume", "--run", st.Code)
	want := "; kingpin review kingpin/x --base main starts a new run on its branch"
	if code != 1 || !strings.Contains(out, want) {
		t.Errorf("resume an ended local run: exit %d:\n%s; want exit 1 and %q", code, out, want)
	}
}

// A run that stops at --max-rounds names the --max-rounds that goes on, as
// the loop returns and in kingpin status. A plain resume reads the same
// review and stops again, saying so again. A resume with that limit goes on
// to the fix, and a second review finds the PR ready.
func TestResumeAfterTheRoundLimit(t *testing.T) {
	newEnv(t)
	dir, st, code, out := shipToTheRoundLimit(t)
	stopped := "kingpin: the run stopped: round 1 is needs-work, and --max-rounds is 1: no fix starts that no review would check\n" +
		"kingpin resume --run " + st.Code + " --max-rounds 2 goes on with it.\n"
	if code != 1 || !strings.Contains(out, stopped) {
		t.Fatalf("ship: exit %d, want 1 and\n%s\ngot:\n%s", code, stopped, out)
	}
	if st.Limits.FullReviews != 2 {
		t.Errorf("ship without --full-reviews: full_reviews %d, want 2", st.Limits.FullReviews)
	}
	if code, out := kingpin(t, "status", "--run", st.Code); code != 0 ||
		!strings.Contains(out, "No loop is running: kingpin resume --run "+st.Code+" --max-rounds 2 goes on.") {
		t.Errorf("status: exit %d:\n%s", code, out)
	}
	if code, out := kingpin(t, "resume", "--run", st.Code); code != 1 || !strings.Contains(out, stopped) {
		t.Errorf("a plain resume: exit %d, want 1 and\n%s\ngot:\n%s", code, stopped, out)
	}
	code, out = kingpin(t, "resume", "--run", st.Code, "--max-rounds", "2")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("resume --max-rounds 2: exit %d, %s, ready %v, round %d:\n%s", code, st.Status, st.Ready, st.Round, out)
	}
}

// --full-reviews sets the limit at ship and changes it on resume.
func TestFullReviewsFlag(t *testing.T) {
	newEnv(t)
	dir, st, code, out := shipLocalIssue(t, "--max-rounds", "1", "--full-reviews", "3")
	if code != 1 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	if st.Limits.FullReviews != 3 {
		t.Fatalf("ship: full_reviews %d, want 3", st.Limits.FullReviews)
	}
	code, out = kingpin(t, "resume", "--run", st.Code, "--max-rounds", "2", "--full-reviews", "5")
	if code != 0 {
		t.Fatalf("resume: exit %d:\n%s", code, out)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Limits.FullReviews != 5 {
		t.Errorf("after resume: full_reviews %d, want 5", st.Limits.FullReviews)
	}
}

// ship --review-during-checks sets the run's limit, and a resume without the
// flag keeps it: the next round's review starts while ci runs, and the run
// still ends on a ready verdict, once ci has passed.
func TestReviewDuringChecksFlag(t *testing.T) {
	newEnv(t)
	dir, st, code, out := shipLocalIssue(t, "--max-rounds", "1", "--review-during-checks")
	if code != 1 || !st.Limits.ReviewsDuringChecks() {
		t.Fatalf("ship --review-during-checks: exit %d, limits %+v:\n%s", code, st.Limits, out)
	}
	// ci runs as the resumed loop reads round 1's verdict again, at both reads
	// of round 2's checks step and as its review starts. It has passed when
	// round 2's verdict reads it.
	t.Setenv("FAKE_CI_PENDING", "4")
	code, out = kingpin(t, "resume", "--run", st.Code, "--max-rounds", "3")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || !st.Ready || st.Round != 2 || !st.Limits.ReviewsDuringChecks() {
		t.Fatalf("resume: exit %d, ready %v, round %d, limits %+v:\n%s", code, st.Ready, st.Round, st.Limits, out)
	}
	if want := "1 pending check on " + st.Pushed[:10] + ": the review starts now, and its verdict waits for the checks"; !strings.Contains(out, want) {
		t.Errorf("resume does not say %q:\n%s", want, out)
	}
	prompt, err := os.ReadFile(dir.File("turns", strconv.Itoa(st.Turns), "prompt.md"))
	if err != nil || !strings.Contains(string(prompt), ": still running: ci.\nThis review started while the checks ran.") {
		t.Errorf("the review's prompt does not say that ci runs (%v):\n%s", err, prompt)
	}
}

// --review-during-checks turns the config's setting on or off for a run, and
// without it the config's stands.
func TestReviewDuringChecksOverridesTheConfig(t *testing.T) {
	for _, c := range []struct {
		args     []string
		off, on  bool // the run's setting, when the config's is off, and on
		mistaken string
	}{
		{args: nil, off: false, on: true},
		{args: []string{"--review-during-checks"}, off: true, on: true},
		{args: []string{"--review-during-checks=true"}, off: true, on: true},
		{args: []string{"--review-during-checks=false"}, off: false, on: false},
		{args: []string{"--review-during-checks=maybe"}, mistaken: `invalid boolean value "maybe" for -review-during-checks: it takes true or false`},
	} {
		var lf limitFlags
		fs := newFlags("ship")
		lf.add(fs)
		if err := fs.Parse(c.args); c.mistaken != "" {
			if err == nil || err.Error() != c.mistaken {
				t.Errorf("%v: %v, want %s", c.args, err, c.mistaken)
			}
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		for config, want := range map[bool]bool{false: c.off, true: c.on} {
			l, err := runLimits(&profile.Config{Limits: profile.Limits{ReviewDuringChecks: &config}}, &lf)
			if err != nil || l.ReviewsDuringChecks() != want {
				t.Errorf("%v with the config's %v: %v, %v, want %v", c.args, config, l.ReviewsDuringChecks(), err, want)
			}
		}
	}
}

// limits() refuses a negative --full-reviews before validating the other
// limits.
func TestLimitFlagsRefuseNegativeFullReviews(t *testing.T) {
	lf := limitFlags{fullReviews: -1, blockOn: "nit"}
	if _, err := lf.limits(); err == nil || err.Error() != "limits cannot be negative" {
		t.Errorf("limits(): %v, want limits cannot be negative", err)
	}
}

// A negative --full-reviews is refused on ship, which creates no run, and on
// resume, which leaves the run's limits as they were.
func TestNegativeFullReviewsFlag(t *testing.T) {
	newEnv(t)
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := kingpinStreams(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--full-reviews", "-1")
	if code != 1 || stdout != "" || stderr != "kingpin ship: limits cannot be negative\n" {
		t.Fatalf("ship --full-reviews -1: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if ids, err := run.List(run.Root()); err != nil || len(ids) != 0 {
		t.Fatalf("ship --full-reviews -1 created runs: %v, %v", ids, err)
	}
	dir, st, code, out := shipToTheRoundLimit(t)
	if code != 1 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	before := st.Limits
	code, stdout, stderr = kingpinStreams(t, "resume", "--run", st.Code, "--full-reviews", "-1")
	if code != 1 || stdout != "" || stderr != "kingpin resume: limits cannot be negative\n" {
		t.Fatalf("resume --full-reviews -1: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Limits != before {
		t.Errorf("a refused resume changed the limits: %+v, want %+v", st.Limits, before)
	}
}

// A cancel of a run that stopped at --max-rounds leaves no --max-rounds for a
// resume in its run.json: the run has ended, and nothing goes on with it.
func TestCancelAfterTheRoundLimit(t *testing.T) {
	newEnv(t)
	dir, st, code, out := shipToTheRoundLimit(t)
	if code != 1 || st.Status != run.Stopped || st.ResumeRounds != 2 {
		t.Fatalf("ship: exit %d, %s, resume rounds %d:\n%s", code, st.Status, st.ResumeRounds, out)
	}
	if code, out := kingpin(t, "cancel", "--run", st.Code); code != 0 {
		t.Fatalf("cancel: exit %d:\n%s", code, out)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || st.ResumeRounds != 0 {
		t.Errorf("after the cancel: %s, resume rounds %d", st.Status, st.ResumeRounds)
	}
}

// loopReturns stands in for the view: it hears each loop return.
type loopReturns chan error

func (c loopReturns) LoopDone(err error) { c <- err }

// :resume in the view goes on with a run that stopped at --max-rounds, in
// the view's own process, which holds the run's lock: it raises the limit,
// and a new loop has the lead fix the finding, pushes the fix, and a second
// review finds the PR ready. A message typed in the view before the resume
// waits in the inbox, and reaches the lead at the top of the fix.
func TestTheViewResumesARunStoppedAtTheRoundLimit(t *testing.T) {
	e := newEnv(t)
	dir, st, code, out := shipToTheRoundLimit(t)
	if code != 1 || st.Status != run.Stopped || st.ResumeRounds != 2 {
		t.Fatalf("ship: exit %d, %s, resume rounds %d:\n%s", code, st.Status, st.ResumeRounds, out)
	}
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	const message = "keep the line short"
	if err := dir.Post(run.Message{Kind: run.MsgSteer, To: profile.Lead, Text: message}); err != nil {
		t.Fatal(err)
	}
	returns := make(loopReturns, 1)
	fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(&github.Client{Slug: st.Slug}, nil), ui: returns}
	said, err := fg.resume(st.ResumeRounds)
	if err != nil || said != "Resumed the run, at --max-rounds 2." {
		t.Fatalf("resume: %q, %v", said, err)
	}
	if err := <-returns; err != nil {
		t.Fatalf("the new loop returned %v", err)
	}
	if st, err = dir.Load(); err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.Limits.MaxRounds != 2 {
		t.Fatalf("after the resume: %s, ready %v, round %d, --max-rounds %d: %s", st.Status, st.Ready, st.Round, st.Limits.MaxRounds, st.Reason)
	}
	if head := sh(t, e.primary, "git", "--git-dir", e.origin, "show", "--format=%s", "-s", st.Branch); head != "fix: end the line with a full stop" {
		t.Errorf("origin's branch head: %q", head)
	}
	fixes := 0
	for n := 1; n <= st.Turns; n++ {
		prompt, err := os.ReadFile(filepath.Join(dir.TurnDir(n), "prompt.md"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(prompt), "## Step: fix the review's findings") {
			fixes++
			if !strings.Contains(string(prompt), message) {
				t.Errorf("turn %d, the fix, lacks the message typed before the resume:\n%s", n, prompt)
			}
		}
	}
	if fixes != 1 {
		t.Errorf("%d turns fixed findings, want 1", fixes)
	}
	if _, err := fg.resume(0); err == nil || !strings.Contains(err.Error(), "has ended (ready to merge") {
		t.Errorf("a resume of the ended run: %v", err)
	}
}

// The view's resume starts no loop while one runs, or once the view is
// closing, and leaves the run as it was.
func TestTheViewResumesOnlyWhenNoLoopRuns(t *testing.T) {
	newEnv(t)
	dir, _, _, _ := shipToTheRoundLimit(t)
	ctx, cancel := context.WithCancel(t.Context())
	canceled, stop := context.WithCancel(t.Context())
	stop()
	defer cancel()
	for name, c := range map[string]struct {
		fg   *foreground
		want string
	}{
		"a loop runs":       {&foreground{ctx: ctx, dir: dir, running: true}, "the run's loop has not returned yet"},
		"the view has gone": {&foreground{ctx: ctx, dir: dir, closed: true}, "the view is closing"},
		"the view leaves":   {&foreground{ctx: canceled, dir: dir}, "the view is closing"},
	} {
		if _, err := c.fg.resume(2); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Stopped || st.Limits.MaxRounds != 1 || st.ResumeRounds != 2 {
		t.Errorf("a refused resume changed the run: %s, --max-rounds %d, resume rounds %d", st.Status, st.Limits.MaxRounds, st.ResumeRounds)
	}
}
