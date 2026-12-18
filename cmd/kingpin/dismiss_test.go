package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// leadTurns counts the finished turns of the run's lead session.
func leadTurns(t *testing.T, dir *run.Dir, e *env) int {
	t.Helper()
	log, err := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := dir.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range strings.Split(string(log), "\n") {
		if strings.HasPrefix(l, "lead "+sessions["lead"].ID+" ") {
			n++
		}
	}
	return n
}

// A fix that rejects its finding and commits nothing stops the run. A person
// accepts the rejection with --dismiss: kingpin records the dismissal, the
// review step reads round 1's findings again, and the run ends ready with no
// new lead turn.
func TestResumeDismissAcceptsTheLeadsRejection(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_REJECT", "1")
	dir, st, code, out := shipLocalIssue(t)
	if code != 1 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	for _, want := range []string{
		"the lead's fix made no commit, so nothing was pushed (1 item rejected: R1-F1)",
		"kingpin resume --run " + st.Code + " --dismiss <findings|all> accepts the lead's rejections of findings",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ship output lacks %q:\n%s", want, out)
		}
	}
	runPath := dir.File("run.json")
	findingsPath := filepath.Join(dir.RoundDir(1), "findings.json")
	runBefore, err := os.ReadFile(runPath)
	if err != nil {
		t.Fatal(err)
	}
	findingsBefore, err := os.ReadFile(findingsPath)
	if err != nil {
		t.Fatal(err)
	}
	unchanged := func(t *testing.T) {
		t.Helper()
		runAfter, err := os.ReadFile(runPath)
		if err != nil {
			t.Fatal(err)
		}
		findingsAfter, err := os.ReadFile(findingsPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(runAfter) != string(runBefore) {
			t.Errorf("a refused --dismiss changed run.json")
		}
		if string(findingsAfter) != string(findingsBefore) {
			t.Errorf("a refused --dismiss changed findings.json")
		}
	}
	if code, out := kingpin(t, "resume", "--run", st.Code, "--dismiss", ""); code != 2 ||
		!strings.Contains(out, "--dismiss takes the findings the lead rejected") {
		t.Errorf("--dismiss empty: exit %d:\n%s", code, out)
	}
	unchanged(t)
	if code, out := kingpin(t, "resume", "--run", st.Code, "--dismiss", "   "); code != 2 ||
		!strings.Contains(out, "--dismiss takes the findings the lead rejected") {
		t.Errorf("--dismiss blank: exit %d:\n%s", code, out)
	}
	unchanged(t)
	if code, out := kingpin(t, "resume", "--run", st.Code, "--dismiss", "R1-F1", "--fix", "none"); code != 2 ||
		!strings.Contains(out, "--dismiss and --fix do not go together") {
		t.Errorf("--dismiss with --fix: exit %d:\n%s", code, out)
	}
	unchanged(t)
	if code, out := kingpin(t, "resume", "--run", st.Code, "--dismiss", "R1-F9"); code != 1 ||
		!strings.Contains(out, `"R1-F9" is not a finding the lead rejected`) {
		t.Errorf("--dismiss R1-F9: exit %d:\n%s", code, out)
	}
	unchanged(t)

	code, out = kingpin(t, "resume", "--run", st.Code, "--dismiss", "R1-F1")
	if code != 0 {
		t.Fatalf("resume --dismiss R1-F1: exit %d:\n%s", code, out)
	}
	wantLine := fmt.Sprintf("kingpin: dismissed R1-F1 [med] in run %s, which the lead rejected; the review step reads round 1's findings again", st.Code)
	if !strings.Contains(out, wantLine) {
		t.Errorf("resume output lacks %q:\n%s", wantLine, out)
	}
	if !strings.Contains(out, "ready to merge: https://github.com/o/r/pull/1, round 1") {
		t.Errorf("resume output lacks the ready verdict:\n%s", out)
	}
	st, err = dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 1 {
		t.Fatalf("after dismissal: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	if st.Dismissal != nil || st.Rejected != nil {
		t.Errorf("after dismissal: Dismissal %+v, Rejected %+v, want both nil", st.Dismissal, st.Rejected)
	}
	var rev review.Reviewed
	if err := dir.ReadJSON(findingsPath, &rev); err != nil {
		t.Fatal(err)
	}
	if len(rev.Findings) != 1 || rev.Findings[0].ID != "R1-F1" || rev.Findings[0].Dismissed == nil ||
		rev.Findings[0].Dismissed.Reason != fakeRejection {
		t.Errorf("round 1 findings = %+v, want R1-F1 dismissed with the lead's reason", rev.Findings)
	}
	gh := loadGHFrom(t, e)
	dismissed := 0
	for _, c := range gh.Comments["1"] {
		if strings.Contains(c.Body, "## kingpin: a person dismissed findings of round 1's review") {
			dismissed++
			if !strings.Contains(c.Body, fakeRejection) {
				t.Errorf("the dismissal comment lacks the lead's reason:\n%s", c.Body)
			}
		}
		if review.HasMarker(c.Body, st.ID, 2, review.KindReview) {
			t.Errorf("a round 2 review comment was posted:\n%s", c.Body)
		}
	}
	if dismissed != 1 {
		t.Errorf("%d dismissal comments, want 1", dismissed)
	}
	if n := leadTurns(t, dir, e); n != 3 {
		t.Errorf("the lead had %d turns, want 3 (clarify, implement, the rejecting fix)", n)
	}
	if code, out := kingpin(t, "resume", "--run", st.Code, "--dismiss", "R1-F1"); code != 1 ||
		!strings.Contains(out, "has ended") {
		t.Errorf("--dismiss on the ended run: exit %d:\n%s", code, out)
	}
}

// With two findings rejected, --dismiss one with a message: the other blocks,
// the lead gets the message and fixes it, and the review of the fix checks
// only that finding in its ledger.
func TestResumeDismissWithAMessageLeavesTheOtherFindingForTheLead(t *testing.T) {
	e := newEnv(t)
	t.Setenv("FAKE_REJECT", "1")
	t.Setenv("FAKE_TWO_MED", "1")
	dir, st, code, out := shipLocalIssue(t)
	if code != 1 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	code, out = kingpin(t, "resume", "--run", st.Code, "--dismiss", "r1-f1", "--message", "Fix R1-F2 after all")
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("resume: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("after the fix: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	fixes := promptsOf(t, dir, st, "## Step: fix the review's findings")
	if len(fixes) == 0 {
		t.Fatal("no fix prompt")
	}
	last := fixes[len(fixes)-1]
	for _, want := range []string{"Fix R1-F2 after all", "- R1-F2 [med]"} {
		if !strings.Contains(last, want) {
			t.Errorf("the fix prompt after dismissal lacks %q:\n%s", want, last)
		}
	}
	found := false
	for _, ln := range strings.Split(last, "\n") {
		if strings.HasPrefix(ln, "- R1-F1 [med]") && strings.Contains(ln, "a person accepted your rejection of it") {
			found = true
		}
	}
	if !found {
		t.Errorf("the R1-F1 line does not say a person accepted its rejection:\n%s", last)
	}
	var round2 string
	for _, p := range promptsOf(t, dir, st, "## What you review") {
		if strings.Contains(p, "round 2. A program reads") {
			round2 = p
		}
	}
	if round2 == "" {
		t.Fatal("no round 2 review prompt")
	}
	if !strings.Contains(round2, "   - R1-F2 [") {
		t.Errorf("round 2's review prompt ledger lacks R1-F2:\n%s", round2)
	}
	if strings.Contains(round2, "   - R1-F1 [") {
		t.Errorf("round 2's review prompt ledger lists the dismissed R1-F1:\n%s", round2)
	}
}

// A run that stopped for another reason refuses --dismiss, and changes nothing.
func TestResumeDismissRefusesAnotherStop(t *testing.T) {
	newEnv(t)
	dir, st, code, out := shipToTheRoundLimit(t)
	if code != 1 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	before, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, out = kingpin(t, "resume", "--run", st.Code, "--dismiss", "R1-F1")
	if code != 1 || !strings.Contains(out, "did not stop on a fix of a review's findings that made no commit") {
		t.Fatalf("resume --dismiss on a round-limit stop: exit %d:\n%s", code, out)
	}
	after, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("a refused --dismiss changed run.json")
	}
}

// In the view's own process, :dismiss accepts a rejected finding, refuses a
// finding the lead did not reject without starting a loop, and then runs the
// loop to the ready verdict.
func TestTheViewDismissesARejectedFinding(t *testing.T) {
	newEnv(t)
	t.Setenv("FAKE_REJECT", "1")
	dir, st, code, out := shipLocalIssue(t)
	if code != 1 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	returns := make(loopReturns, 1)
	fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(&github.Client{Slug: st.Slug}, nil), ui: returns}
	if _, err := fg.dismiss([]string{"R1-F9"}); err == nil || !strings.Contains(err.Error(), "is not a finding the lead rejected") {
		t.Fatalf("dismiss R1-F9: %v", err)
	}
	if fg.running {
		t.Fatal("a refused dismissal started a loop")
	}
	said, err := fg.dismiss([]string{"R1-F1"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Dismissed R1-F1 [med]: the review step reads round 1's findings again."; said != want {
		t.Errorf("said = %q, want %q", said, want)
	}
	if err := <-returns; err != nil {
		t.Fatalf("the new loop returned %v", err)
	}
	st, err = dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Round != 1 {
		t.Fatalf("after the dismissal: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
}

// A dismissal starts no loop while one runs, once the view is closing, or
// when the view is leaving.
func TestTheViewDismissesOnlyWhenNoLoopRuns(t *testing.T) {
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
		if _, err := c.fg.dismiss([]string{"R1-F1"}); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// A dismissal whose run cannot be read names the error and starts no loop.
func TestTheViewDismissReportsAnUnreadableRun(t *testing.T) {
	newEnv(t)
	t.Setenv("FAKE_REJECT", "1")
	dir, st, code, out := shipLocalIssue(t)
	if code != 1 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	if err := os.WriteFile(dir.File("run.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(&github.Client{Slug: st.Slug}, nil), ui: make(loopReturns, 1)}
	said, err := fg.dismiss([]string{"R1-F1"})
	if err == nil {
		t.Fatal("dismiss with an unreadable run.json returned nil")
	}
	if said != "" {
		t.Errorf("said = %q, want empty", said)
	}
	if fg.running {
		t.Error("a refused dismissal started a loop")
	}
}
