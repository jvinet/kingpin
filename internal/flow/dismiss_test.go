package flow

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

func fixTurnNumber(t *testing.T, w *world) int {
	t.Helper()
	w.gh.mu.Lock()
	defer w.gh.mu.Unlock()
	re := regexp.MustCompile(`kind=fix-t(\d+)`)
	for _, c := range w.gh.comments {
		if m := re.FindStringSubmatch(c.Body); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Fatal("no fix comment with kind=fix-t<N>")
	return 0
}

func TestADismissalEndsReadyWhenNothingElseBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
		}}
		rejected := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !rejected && strings.Contains(prompt, "Step: fix the review's findings") {
				rejected = true
				return reply("The finding is wrong.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Rejected: "the map is made on line 2"},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Rejected == nil {
			t.Fatalf("before dismissal: %s %+v: %s", st.Status, st.Rejected, st.Reason)
		}
		turn := fixTurnNumber(t, w)
		picked, err := Dismiss(d, st, w.deps(), []string{"R1-F1"})
		if err != nil {
			t.Fatal(err)
		}
		if len(picked) != 1 || picked[0].Finding.ID != "R1-F1" || picked[0].Reason != "the map is made on line 2" {
			t.Errorf("picked = %+v, want R1-F1 with its reason", picked)
		}
		rev, err := readFindings(d, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(rev.Findings) != 1 || rev.Findings[0].Dismissed == nil ||
			rev.Findings[0].Dismissed.Reason != "the map is made on line 2" || rev.Findings[0].Dismissed.At.IsZero() {
			t.Errorf("round 1 findings = %+v, want R1-F1 dismissed with its reason and time", rev.Findings)
		}
		after := w.state(d)
		if after.Step != StepReview || after.Rejected != nil || after.Dismissal == nil ||
			after.Dismissal.Round != 1 || after.Dismissal.Turn != turn ||
			!slices.Equal(after.Dismissal.Findings, []string{"R1-F1"}) {
			t.Errorf("state after Dismiss = step %q rejected %+v dismissal %+v, want review nil {1 %d [R1-F1]}",
				after.Step, after.Rejected, after.Dismissal, turn)
		}
		if want := "a person dismissed R1-F1 [med]; the review step reads round 1's findings again"; after.Reason != want {
			t.Errorf("Reason after Dismiss = %q, want %q", after.Reason, want)
		}
		if after.LeadInput != "" || after.FixBase != "" || after.Failing != nil || after.CleanAsked {
			t.Errorf("fix state left after Dismiss: LeadInput %q FixBase %q Failing %+v CleanAsked %v",
				after.LeadInput, after.FixBase, after.Failing, after.CleanAsked)
		}
		wantEvent := "a person dismissed R1-F1 [med], which the lead rejected in its fix of round 1's findings"
		evs := eventsOf(t, d, KindDismissed)
		if len(evs) != 1 || evs[0].Text != wantEvent {
			t.Errorf("dismissed events = %+v, want one %q", evs, wantEvent)
		}
		leads, reviewers := len(w.prompts[profile.Lead]), len(w.prompts[profile.Reviewer])
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("after dismissal: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if len(w.prompts[profile.Lead]) != leads || len(w.prompts[profile.Reviewer]) != reviewers {
			t.Errorf("after dismissal the lead ran %d turns and the reviewer %d, want none",
				len(w.prompts[profile.Lead])-leads, len(w.prompts[profile.Reviewer])-reviewers)
		}
		body := commentContaining(w, "kind=dismissed-t")
		for _, want := range []string{"| R1-F1 [med]", "the map is made on line 2", "Round 1's verdict: ready-to-merge"} {
			if !strings.Contains(body, want) {
				t.Errorf("the dismissal comment lacks %q:\n%s", want, body)
			}
		}
		found := false
		for _, e := range eventsOf(t, d, KindVerdict) {
			if strings.Contains(e.Text, "1 dismissed by a person") {
				found = true
			}
		}
		if !found {
			t.Errorf("no verdict event says 1 dismissed by a person: %+v", eventsOf(t, d, KindVerdict))
		}
		if st.Dismissal != nil {
			t.Errorf("final Dismissal = %+v, want nil", st.Dismissal)
		}
		key := "round=1 kind=dismissed-t" + strconv.Itoa(turn)
		if n := w.gh.markers()[key]; n != 1 {
			t.Errorf("marker %s posted %d times, want 1: %v", key, n, w.gh.markers())
		}
	})
}

func TestADismissalLeavesTheOtherFindingForTheLead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
			{Severity: "med", Path: "b.go", Line: 5, What: "other bug", Trigger: "empty input", Consequence: "a bug"},
		}}
		rejected := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !rejected && strings.Contains(prompt, "Step: fix the review's findings") {
				rejected = true
				return reply("Both are wrong.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Rejected: "no map write"},
					{Item: "R1-F2", Rejected: "no bug"},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Rejected == nil {
			t.Fatalf("before dismissal: %s %+v: %s", st.Status, st.Rejected, st.Reason)
		}
		turn := fixTurnNumber(t, w)
		picked, err := Dismiss(d, st, w.deps(), []string{"r1-f1"})
		if err != nil {
			t.Fatal(err)
		}
		if len(picked) != 1 || picked[0].Finding.ID != "R1-F1" {
			t.Errorf("picked = %+v, want R1-F1", picked)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 {
			t.Fatalf("after dismissal: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		body := commentContaining(w, "kind=dismissed-t"+strconv.Itoa(turn))
		if !strings.Contains(body, "Round 1's verdict: needs-work") {
			t.Errorf("dismissal comment lacks needs-work verdict:\n%s", body)
		}
		prompts := w.prompts[profile.Lead]
		if len(prompts) < 2 {
			t.Fatalf("the lead ran %d turns, want the rejected fix and the fix after dismissal", len(prompts))
		}
		fix := prompts[len(prompts)-1]
		cut := strings.Index(fix, "These findings rank below the gate")
		if cut < 0 {
			t.Fatalf("the fix prompt lacks the below-the-gate list:\n%s", fix)
		}
		blocking := fix[:cut]
		if !strings.Contains(blocking, "- R1-F2 [med]") {
			t.Errorf("the blocking list lacks R1-F2:\n%s", blocking)
		}
		if strings.Contains(blocking, "- R1-F1 [med]") {
			t.Errorf("the blocking list still names R1-F1:\n%s", blocking)
		}
		if !strings.Contains(fix, "These findings rank below the gate, or do not block:") {
			t.Errorf("the below-the-gate list does not say some findings do not block:\n%s", fix)
		}
		var line string
		for _, ln := range strings.Split(fix, "\n") {
			if strings.HasPrefix(ln, "- R1-F1 [med]") {
				line = ln
				break
			}
		}
		if !strings.HasSuffix(line, "It does not block: a person accepted your rejection of it. Do not fix it.") {
			t.Errorf("the R1-F1 line does not say a person accepted its rejection: %q", line)
		}
		rp := w.prompts[profile.Reviewer][1]
		idx := strings.Index(rp, "**Ledger.**")
		if idx < 0 {
			t.Fatalf("round 2's review prompt has no Ledger:\n%s", rp)
		}
		ledger := rp[idx:]
		if end := strings.Index(ledger, "Every finding must survive"); end >= 0 {
			ledger = ledger[:end]
		}
		if !strings.Contains(ledger, "R1-F2") || strings.Contains(ledger, "R1-F1") {
			t.Errorf("round 2's review prompt ledger is not R1-F2 alone:\n%s", ledger)
		}
	})
}

func TestDismissRefuses(t *testing.T) {
	seed := func(t *testing.T, mod func(*run.State)) (*world, *run.Dir) {
		t.Helper()
		w := newWorld(t)
		d := w.newRun(func(st *run.State) {
			st.Step, st.Round, st.Status, st.Turns = StepFix, 1, run.Stopped, 4
			st.Rejected = &run.Rejected{Round: 1, Turn: 4, Items: []run.Rejection{
				{Item: "R1-F1", Reason: "r1"},
				{Item: "ci", Reason: "flaky"},
			}}
			if mod != nil {
				mod(st)
			}
		})
		rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
			{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "nil map write"},
			{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 5, What: "other bug"},
		}}
		if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
			t.Fatal(err)
		}
		return w, d
	}
	cases := []struct {
		name  string
		mod   func(*run.State)
		words []string
		want  string
	}{
		{"ended", func(st *run.State) { st.Status = run.Ended; st.Reason = "ready to merge" }, []string{"R1-F1"}, "has ended"},
		{"no rejection", func(st *run.State) { st.Rejected = nil }, []string{"R1-F1"}, "did not stop on a fix of a review's findings that made no commit"},
		{"check fix step", func(st *run.State) { st.Step = StepCheckFix }, []string{"R1-F1"}, "did not stop on a fix of a review's findings that made no commit"},
		{"other round", func(st *run.State) { st.Rejected.Round = 2 }, []string{"R1-F1"}, "did not stop on a fix of a review's findings that made no commit"},
		{"turn set", func(st *run.State) { st.Turn = &run.Turn{N: 4} }, []string{"R1-F1"}, "has worked on run"},
		{"waiting set", func(st *run.State) { st.Waiting = &run.Pending{N: 1} }, []string{"R1-F1"}, "has worked on run"},
		{"task set", func(st *run.State) { st.Task = &run.Task{N: 1} }, []string{"R1-F1"}, "has worked on run"},
		{"turn count", func(st *run.State) { st.Turns = st.Rejected.Turn + 1 }, []string{"R1-F1"}, "has worked on run"},
		{"no words", nil, nil, "--dismiss takes the findings to dismiss"},
		{"finding not rejected", nil, []string{"R1-F2"}, "the lead did not reject R1-F2"},
		{"check name", nil, []string{"ci"}, `"ci" is not a finding the lead rejected`},
		{"unknown ID", nil, []string{"R1-F9"}, "is not a finding the lead rejected"},
		{"severity", nil, []string{"med"}, "is not a finding the lead rejected"},
		{"only check rejected", func(st *run.State) {
			st.Rejected.Items = []run.Rejection{{Item: "ci", Reason: "flaky"}}
		}, []string{"all"}, "rejected no finding of round 1's review, only ci"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, d := seed(t, c.mod)
			st := w.state(d)
			runBefore, err := os.ReadFile(d.File("run.json"))
			if err != nil {
				t.Fatal(err)
			}
			findBefore, err := os.ReadFile(filepath.Join(d.RoundDir(1), "findings.json"))
			if err != nil {
				t.Fatal(err)
			}
			picked, err := Dismiss(d, st, w.deps(), c.words)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Dismiss error = %v, want substring %q", err, c.want)
			}
			if len(picked) != 0 {
				t.Errorf("Dismiss returned %+v on refusal", picked)
			}
			runAfter, err := os.ReadFile(d.File("run.json"))
			if err != nil {
				t.Fatal(err)
			}
			findAfter, err := os.ReadFile(filepath.Join(d.RoundDir(1), "findings.json"))
			if err != nil {
				t.Fatal(err)
			}
			if string(runAfter) != string(runBefore) {
				t.Errorf("run.json changed on refusal")
			}
			if string(findAfter) != string(findBefore) {
				t.Errorf("findings.json changed on refusal")
			}
		})
	}
	t.Run("missing review", func(t *testing.T) {
		w, d := seed(t, nil)
		if err := os.Remove(filepath.Join(d.RoundDir(1), "findings.json")); err != nil {
			t.Fatal(err)
		}
		runBefore, err := os.ReadFile(d.File("run.json"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Dismiss(d, w.state(d), w.deps(), []string{"R1-F1"}); err == nil ||
			!strings.Contains(err.Error(), "reading round 1's review from the run directory") {
			t.Fatalf("Dismiss error = %v, want the review read error", err)
		}
		runAfter, err := os.ReadFile(d.File("run.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(runAfter) != string(runBefore) {
			t.Error("run.json changed when the review could not be read")
		}
	})
	for _, c := range []struct {
		name  string
		words []string
	}{
		{"all", []string{"all"}},
		{"all and id", []string{"ALL", "r1-f1"}},
	} {
		t.Run("positive "+c.name, func(t *testing.T) {
			w, d := seed(t, nil)
			picked, err := Dismiss(d, w.state(d), w.deps(), c.words)
			if err != nil {
				t.Fatal(err)
			}
			if len(picked) != 1 || picked[0].Finding.ID != "R1-F1" || picked[0].Reason != "r1" {
				t.Errorf("picked = %+v, want R1-F1 once with reason r1", picked)
			}
		})
	}
}

func TestPreviousFixedLeavesOutADismissedFinding(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Round = 2
		st.Picked = []string{"R1-F1", "R1-F3"}
	})
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x", Dismissed: &review.Dismissal{At: at, Reason: "r"}},
		{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 5, What: "y"},
		{ID: "R1-F3", Severity: "low", Path: "c.go", Line: 7, What: "z"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	got := l.previousFixed(2)
	if len(got) != 2 || got[0].ID != "R1-F2" || got[1].ID != "R1-F3" {
		t.Errorf("previousFixed(2) = %+v, want R1-F2 and R1-F3", got)
	}
}

func TestDismissSaveErrorIsReturned(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Step, st.Round, st.Status = StepFix, 1, run.Stopped
		st.Rejected = &run.Rejected{Round: 1, Turn: 4, Items: []run.Rejection{{Item: "R1-F1", Reason: "r1"}}}
	})
	rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	st := w.state(d)
	if err := os.Remove(d.File("run.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.File("run.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err == nil {
		t.Error("Dismiss with an unwritable run.json returned nil")
	}
}

func TestDismissalBodyNamesAConflict(t *testing.T) {
	for _, c := range []struct {
		name   string
		branch bool
		want   string
	}{
		{"pr", false, "The pull request conflicts with main at `1234567890`."},
		{"branch", true, "The branch conflicts with main at `1234567890`."},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			d := w.newRun(func(st *run.State) {
				if c.branch {
					branchRun(st)
				}
			})
			l, err := New(d, w.deps())
			if err != nil {
				t.Fatal(err)
			}
			l.st.Base, l.st.Reviewed = "main", "1234567890abcdef"
			rev := &review.Reviewed{Findings: []review.Finding{
				{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x", Dismissed: &review.Dismissal{At: time.Now(), Reason: "r"}},
			}}
			body := l.dismissalBody(rev, &run.Dismissal{Round: 1, Turn: 2, Findings: []string{"R1-F1"}}, review.Verdict{Conflict: "1234567890abcdef"}, nil)
			if !strings.Contains(body, c.want) {
				t.Errorf("dismissalBody lacks %q:\n%s", c.want, body)
			}
		})
	}
}

func TestAfterAReopenAReListOfADismissedFindingDoesNotBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{
			1: {{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"}},
			2: {{Severity: "med", Path: "a.go", Line: 3, What: "nil map", Trigger: "an empty input", Consequence: "it panics", Previous: "R1-F1"}},
		}
		rejected := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !rejected && strings.Contains(prompt, "Step: fix the review's findings") {
				rejected = true
				return reply("The finding is wrong.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Rejected: "the map is made on line 2"},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 2 })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Rejected == nil {
			t.Fatalf("before dismissal: %s %+v: %s", st.Status, st.Rejected, st.Reason)
		}
		if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("after dismissal: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{"a.go:3": sha("fix: round 1")}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("R1-F1"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 {
			t.Fatalf("after reopen: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 2)
		if len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" || rev.Findings[0].Dismissed == nil ||
			rev.Findings[0].Dismissed.Of != "R1-F1" || rev.Findings[0].Dismissed.Reason != "the map is made on line 2" {
			t.Errorf("round 2 findings = %+v, want R2-F1 dismissed as a re-list of R1-F1", rev.Findings)
		}
		found := false
		for _, e := range eventsOf(t, d, KindVerdict) {
			if strings.HasPrefix(e.Text, "round 2:") && strings.Contains(e.Text, "1 dismissed by a person") {
				found = true
			}
		}
		if !found {
			t.Errorf("no round 2 verdict says 1 dismissed by a person: %+v", eventsOf(t, d, KindVerdict))
		}
		rp := w.prompts[profile.Reviewer][len(w.prompts[profile.Reviewer])-1]
		if strings.Contains(rp, "**Ledger.**") {
			t.Errorf("round 2's review prompt has a Ledger for the dismissed R1-F1:\n%s", rp)
		}
	})
}

func TestWithoutAReopenAReListOfADismissedFindingBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{
			1: {
				{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
				{Severity: "med", Path: "b.go", Line: 5, What: "other bug", Trigger: "empty input", Consequence: "a bug"},
			},
			2: {{Severity: "med", Path: "a.go", Line: 3, What: "nil map", Trigger: "an empty input", Consequence: "it panics", Previous: "R1-F1"}},
		}
		rejected := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !rejected && strings.Contains(prompt, "Step: fix the review's findings") {
				rejected = true
				return reply("Both are wrong.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Rejected: "no map write"},
					{Item: "R1-F2", Rejected: "no bug"},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 2 })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Rejected == nil {
			t.Fatalf("before dismissal: %s %+v: %s", st.Status, st.Rejected, st.Reason)
		}
		if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Stopped {
			t.Fatalf("after round 2: %s: %s", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 2)
		if len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" || rev.Findings[0].Dismissed != nil {
			t.Errorf("round 2 findings = %+v, want R2-F1 with Dismissed nil", rev.Findings)
		}
		if text := verdictText(t, d, "round 2:"); !strings.Contains(text, "needs-work") {
			t.Errorf("round 2 verdict = %q, want needs-work", text)
		}
	})
}

func TestAnUnreadableEarlierReviewIsSkippedWithAWarning(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) { st.Round = 2 })
	if err := d.WriteFile(filepath.Join("rounds", "1", "findings.json"), []byte("not json")); err != nil {
		t.Fatal(err)
	}
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	rev := &review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "med", Path: "a.go", Line: 3, What: "x", Previous: "R1-F1"},
		{ID: "R2-F2", Severity: "med", Path: "b.go", Line: 5, What: "y", Previous: "R5-F1"},
		{ID: "R2-F3", Severity: "med", Path: "c.go", Line: 7, What: "z", Previous: "nonsense"},
		{ID: "R2-F4", Severity: "med", Path: "d.go", Line: 9, What: "w", Previous: "r1-f1"},
		{ID: "R2-F5", Severity: "med", Path: "e.go", Line: 11, What: "v", Previous: "R0-F1"},
		{ID: "R2-F6", Severity: "med", Path: "f.go", Line: 13, What: "u", Previous: "R2-F1"},
	}}
	l.inheritDismissals(rev, 2)
	for _, f := range rev.Findings {
		if f.Dismissed != nil {
			t.Errorf("%s inherited a dismissal: %+v", f.ID, f.Dismissed)
		}
	}
	ws := eventsOf(t, d, KindWarning)
	if len(ws) != 1 || !strings.Contains(ws[0].Text, "reading round 1's review to check R2-F1's previous R1-F1") {
		t.Errorf("warnings = %+v, want one about reading round 1's review for R2-F1", ws)
	}
}

func TestFixPromptNamesAReListedDismissedFinding(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) { st.Round = 2 })
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rev := &review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "med", Path: "a.go", Line: 3, What: "relit", Previous: "R1-F1",
			Dismissed: &review.Dismissal{At: at, Reason: "r", Of: "R1-F1"}},
		{ID: "R2-F2", Severity: "med", Path: "b.go", Line: 5, What: "blocks", Trigger: "t", Consequence: "c"},
	}}
	p := l.fixPrompt(rev, review.Decide(rev, nil, "med"))
	var line string
	for _, ln := range strings.Split(p, "\n") {
		if strings.HasPrefix(ln, "- R2-F1 [med]") {
			line = ln
		}
	}
	if !strings.HasSuffix(line, "It does not block: it re-lists R1-F1, and a person accepted your rejection of that finding. Do not fix it.") {
		t.Errorf("the R2-F1 line does not name the re-listed dismissal: %q", line)
	}
	if !strings.Contains(p, "- R2-F2 [med]") {
		t.Errorf("the fix prompt lacks the blocking R2-F2:\n%s", p)
	}
}

func TestDismissWithAPromptSetThatDoesNotLoadChangesNothing(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := profile.LoadPromptSet("no-such-prompt-set"); err == nil {
		t.Fatal("no-such-prompt-set loaded")
	}
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Step, st.Round, st.Status = StepFix, 1, run.Stopped
		st.Rejected = &run.Rejected{Round: 1, Turn: 4, Items: []run.Rejection{{Item: "R1-F1", Reason: "r1"}}}
	})
	rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	st := w.state(d)
	st.Prompts = "no-such-prompt-set"
	runBefore, err := os.ReadFile(d.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	findBefore, err := os.ReadFile(filepath.Join(d.RoundDir(1), "findings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err == nil {
		t.Fatal("Dismiss with an unknown prompt set returned nil")
	}
	runAfter, err := os.ReadFile(d.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	findAfter, err := os.ReadFile(filepath.Join(d.RoundDir(1), "findings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(runAfter) != string(runBefore) {
		t.Errorf("run.json changed when the prompt set did not load")
	}
	if string(findAfter) != string(findBefore) {
		t.Errorf("findings.json changed when the prompt set did not load")
	}
}

func TestDismissWithAnUnwritableRoundChangesNoRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write into a read-only directory")
	}
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Step, st.Round, st.Status = StepFix, 1, run.Stopped
		st.Rejected = &run.Rejected{Round: 1, Turn: 4, Items: []run.Rejection{{Item: "R1-F1", Reason: "r1"}}}
	})
	rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	st := w.state(d)
	runBefore, err := os.ReadFile(d.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d.RoundDir(1), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d.RoundDir(1), 0o700) })
	if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err == nil {
		t.Fatal("Dismiss with an unwritable round returned nil")
	}
	runAfter, err := os.ReadFile(d.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(runAfter) != string(runBefore) {
		t.Errorf("run.json changed when findings.json could not be written")
	}
	after, err := d.Load()
	if err != nil {
		t.Fatal(err)
	}
	if after.Step != st.Step || after.Rejected == nil {
		t.Errorf("after refusal: Step %q, Rejected %+v; want step %q and the rejection kept", after.Step, after.Rejected, st.Step)
	}
}

func TestADismissalWhoseCommentFailsIsPostedOnResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
		}}
		rejected := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !rejected && strings.Contains(prompt, "Step: fix the review's findings") {
				rejected = true
				return reply("The finding is wrong.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Rejected: "the map is made on line 2"},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Rejected == nil {
			t.Fatalf("before dismissal: %s %+v: %s", st.Status, st.Rejected, st.Reason)
		}
		if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err != nil {
			t.Fatal(err)
		}
		w.gh.mu.Lock()
		w.gh.commentErr = errors.New("comment failed")
		w.gh.mu.Unlock()
		st = mustLoop(t, w, d)
		if st.Status == run.Ended {
			t.Fatalf("the run ended ready though the dismissal comment failed: %s", st.Reason)
		}
		if st.Dismissal == nil || st.Step != StepReview {
			t.Errorf("after failed comment: Dismissal %+v, Step %q; want kept at review", st.Dismissal, st.Step)
		}
		w.gh.mu.Lock()
		w.gh.commentErr = nil
		w.gh.mu.Unlock()
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Dismissal != nil {
			t.Fatalf("after resume: %s ready=%v Dismissal=%+v: %s", st.Status, st.Ready, st.Dismissal, st.Reason)
		}
		w.gh.mu.Lock()
		n := 0
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, "a person dismissed findings of round 1's review") {
				n++
			}
		}
		w.gh.mu.Unlock()
		if n != 1 {
			t.Errorf("%d comments hold the dismissal, want 1", n)
		}
	})
}

// When the lead's rejection list names a finding twice, the dismissal keeps
// the first reason, both in hand and recorded on the finding.
func TestADismissalKeepsTheLeadsFirstReasonForAFindingListedTwice(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Step, st.Round, st.Status, st.Turns = StepFix, 1, run.Stopped, 4
		st.Rejected = &run.Rejected{Round: 1, Turn: 4, Items: []run.Rejection{
			{Item: "R1-F1", Reason: "first"},
			{Item: "R1-F1", Reason: "second"},
		}}
	})
	rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	picked, err := Dismiss(d, w.state(d), w.deps(), []string{"R1-F1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(picked) != 1 || picked[0].Reason != "first" {
		t.Errorf("picked = %+v, want R1-F1 with reason first", picked)
	}
	got, err := readFindings(d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Findings) != 1 || got.Findings[0].Dismissed == nil || got.Findings[0].Dismissed.Reason != "first" {
		t.Errorf("recorded findings = %+v, want R1-F1 dismissed with reason first", got.Findings)
	}
}

// A dismissal's event is filed at the review step of the round, so the
// timeline puts it with the review it settles.
func TestADismissalEventIsFiledAtTheReviewStep(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Step, st.Round, st.Status, st.Turns = StepFix, 1, run.Stopped, 4
		st.Rejected = &run.Rejected{Round: 1, Turn: 4, Items: []run.Rejection{{Item: "R1-F1", Reason: "r1"}}}
	})
	rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	if _, err := Dismiss(d, w.state(d), w.deps(), []string{"R1-F1"}); err != nil {
		t.Fatal(err)
	}
	evs := eventsOf(t, d, KindDismissed)
	if len(evs) != 1 || evs[0].Step != StepReview || evs[0].Round != 1 {
		t.Errorf("dismissed events = %+v, want one at step review, round 1", evs)
	}
}

// inheritDismissals matches a re-listed finding ID without regard to case.
func TestInheritDismissalsMatchesAPreviousWithoutRegardToCase(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) { st.Round = 2 })
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	round1 := &review.Reviewed{Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x",
			Dismissed: &review.Dismissal{At: at, Reason: "the map is made on line 2"}},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), round1); err != nil {
		t.Fatal(err)
	}
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	rev := &review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "med", Path: "a.go", Line: 3, What: "x", Previous: "r1-f1"},
	}}
	l.inheritDismissals(rev, 2)
	got := rev.Findings[0].Dismissed
	if got == nil || got.Of != "R1-F1" || got.Reason != "the map is made on line 2" {
		t.Errorf("R2-F1 dismissed = %+v, want a dismissal re-listing R1-F1 with its reason", got)
	}
}

// An inherited dismissal carries the time of the dismissal it re-lists.
func TestAnInheritedDismissalKeepsItsTime(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) { st.Round = 2 })
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	round1 := &review.Reviewed{Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x",
			Dismissed: &review.Dismissal{At: at, Reason: "the map is made on line 2"}},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), round1); err != nil {
		t.Fatal(err)
	}
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	rev := &review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "med", Path: "a.go", Line: 3, What: "x", Previous: "R1-F1"},
	}}
	l.inheritDismissals(rev, 2)
	got := rev.Findings[0].Dismissed
	if got == nil || !got.At.Equal(at) {
		t.Errorf("R2-F1 dismissed = %+v, want its time %v", got, at)
	}
}

// A finding that re-lists one finding does not inherit a dismissal recorded
// on another finding of the same earlier round.
func TestAReListOfAnotherFindingDoesNotInheritItsDismissal(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) { st.Round = 2 })
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	round1 := &review.Reviewed{Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x",
			Dismissed: &review.Dismissal{At: at, Reason: "wrong finding"}},
		{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 5, What: "y"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), round1); err != nil {
		t.Fatal(err)
	}
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	rev := &review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "med", Path: "b.go", Line: 5, What: "y", Previous: "R1-F2"},
	}}
	l.inheritDismissals(rev, 2)
	if got := rev.Findings[0].Dismissed; got != nil {
		t.Errorf("R2-F1 inherited a dismissal from another finding: %+v", got)
	}
}

// A dismissed finding below the gate gets no "does not block" note in the fix
// prompt: it ranks below the gate anyway.
func TestFixPromptDoesNotAnnotateDismissedFindingsBelowTheGate(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Round = 2
		st.Limits.BlockOn = "med"
	})
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rev := &review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "low", Path: "a.go", Line: 3, What: "relit", Previous: "R1-F1",
			Dismissed: &review.Dismissal{At: at, Reason: "r", Of: "R1-F1"}},
		{ID: "R2-F2", Severity: "low", Path: "b.go", Line: 5, What: "plain",
			Dismissed: &review.Dismissal{At: at, Reason: "r"}},
	}}
	p := l.fixPrompt(rev, review.Decide(rev, nil, "med"))
	for _, id := range []string{"R2-F1", "R2-F2"} {
		line := ""
		for _, ln := range strings.Split(p, "\n") {
			if strings.HasPrefix(ln, "- "+id+" ") {
				line = ln
			}
		}
		if line == "" {
			t.Fatalf("the fix prompt lacks %s:\n%s", id, p)
		}
		if strings.Contains(line, "does not block") || strings.Contains(line, "Do not fix it") {
			t.Errorf("the below-gate dismissed finding %s is annotated: %q", id, line)
		}
	}
}

// A dismissal whose comment was posted before a crash is not posted again on
// resume, and the review step records the verdict the dismissal gave the
// round.
func TestAResumedDismissalPostsItsCommentOnceAndKeepsItsVerdict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
		}}
		rejected := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !rejected && strings.Contains(prompt, "Step: fix the review's findings") {
				rejected = true
				return reply("The finding is wrong.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Rejected: "the map is made on line 2"},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || st.Rejected == nil {
			t.Fatalf("before dismissal: %s %+v: %s", st.Status, st.Rejected, st.Reason)
		}
		if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err != nil {
			t.Fatal(err)
		}
		w.points = nil
		w.crashAt = 3
		crashed, err := w.loop(t.Context(), d)
		if crashed != "comment:after" {
			t.Fatalf("crashed at %q, err %v; want comment:after", crashed, err)
		}
		w.crashAt = 0
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("after resume: %s ready=%v round=%d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if st.Verdict != readyLabel {
			t.Errorf("Verdict after dismissal = %q, want %q", st.Verdict, readyLabel)
		}
		n := 0
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, "## kingpin: a person dismissed findings of round 1's review") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d dismissal comments, want 1: they were posted twice", n)
		}
	})
}

// --dismiss all takes every finding the lead rejected, not only one.
func TestPickDismissedAllReturnsEveryRejectedFinding(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Step, st.Round, st.Status, st.Turns = StepFix, 1, run.Stopped, 4
		st.Rejected = &run.Rejected{Round: 1, Turn: 4, Items: []run.Rejection{
			{Item: "R1-F1", Reason: "r1"},
			{Item: "R1-F2", Reason: "r2"},
		}}
	})
	rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x"},
		{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 5, What: "y"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	picked, err := PickDismissed(d, w.state(d), []string{"all"})
	if err != nil {
		t.Fatal(err)
	}
	want := []RejectedFinding{
		{Finding: rev.Findings[0], Reason: "r1"},
		{Finding: rev.Findings[1], Reason: "r2"},
	}
	if !slices.EqualFunc(picked, want, func(a, b RejectedFinding) bool {
		return a.Finding.ID == b.Finding.ID && a.Reason == b.Reason
	}) {
		t.Errorf("picked = %+v, want R1-F1 and R1-F2 with their reasons", picked)
	}
}

// Dismissing two findings together marks both dismissed in findings.json.
func TestDismissMarksEveryPickedFindingDismissed(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Step, st.Round, st.Status, st.Turns = StepFix, 1, run.Stopped, 4
		st.Rejected = &run.Rejected{Round: 1, Turn: 4, Items: []run.Rejection{
			{Item: "R1-F1", Reason: "r1"},
			{Item: "R1-F2", Reason: "r2"},
		}}
	})
	rev := &review.Reviewed{Status: "reviewed", Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x"},
		{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 5, What: "y"},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
		t.Fatal(err)
	}
	picked, err := Dismiss(d, w.state(d), w.deps(), []string{"R1-F1", "R1-F2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(picked) != 2 {
		t.Fatalf("picked = %+v, want both findings", picked)
	}
	got, err := readFindings(d, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"r1", "r2"} {
		if got.Findings[i].Dismissed == nil || got.Findings[i].Dismissed.Reason != want {
			t.Errorf("%s dismissed = %+v, want reason %q", got.Findings[i].ID, got.Findings[i].Dismissed, want)
		}
	}
}

// After a reopen, every finding that re-lists a dismissed finding inherits the
// dismissal, not only the first.
func TestAReopenInheritsEveryDismissedFinding(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) { st.Round = 2 })
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	round1 := &review.Reviewed{Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x",
			Dismissed: &review.Dismissal{At: at, Reason: "first reason"}},
		{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 5, What: "y",
			Dismissed: &review.Dismissal{At: at, Reason: "second reason"}},
	}}
	if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), round1); err != nil {
		t.Fatal(err)
	}
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	rev := &review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "med", Path: "a.go", Line: 3, What: "x", Previous: "R1-F1"},
		{ID: "R2-F2", Severity: "med", Path: "b.go", Line: 5, What: "y", Previous: "R1-F2"},
	}}
	l.inheritDismissals(rev, 2)
	for i, want := range []struct{ of, reason string }{{"R1-F1", "first reason"}, {"R1-F2", "second reason"}} {
		got := rev.Findings[i].Dismissed
		if got == nil || got.Of != want.of || got.Reason != want.reason {
			t.Errorf("%s dismissed = %+v, want a dismissal of %s with reason %q", rev.Findings[i].ID, got, want.of, want.reason)
		}
	}
}

// The dismissal comment lists every dismissed finding, with each reason.
func TestDismissalBodyListsEveryDismissedFinding(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(nil)
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	l.st.Base, l.st.Reviewed = "main", "1234567890abcdef"
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rev := &review.Reviewed{Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "first",
			Dismissed: &review.Dismissal{At: at, Reason: "first reason"}},
		{ID: "R1-F2", Severity: "low", Path: "b.go", Line: 5, What: "second",
			Dismissed: &review.Dismissal{At: at, Reason: "second reason"}},
	}}
	body := l.dismissalBody(rev, &run.Dismissal{Round: 1, Turn: 2, Findings: []string{"R1-F1", "R1-F2"}}, review.Verdict{}, nil)
	for _, want := range []string{"| R1-F1 [med]", "first reason", "| R1-F2 [low]", "second reason"} {
		if !strings.Contains(body, want) {
			t.Errorf("dismissal body lacks %q:\n%s", want, body)
		}
	}
}

// After a rejection stop, a later -max-tasks stop leaves no turn, wait or
// task in flight, yet refuses a dismissal: the lead has had a turn since.
func TestADismissalIsRefusedAfterTheLeadStopsOnMaxTasks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
		}}
		reject := true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role != profile.Lead {
				return "", false, false
			}
			if reject && strings.Contains(prompt, "Step: fix the review's findings") {
				reject = false
				return reply("The finding is wrong.", status.FixedStatus{Status: "fixed",
					Fixes: []status.Fix{{Item: "R1-F1", Rejected: "the map is made on line 2"}},
				}), false, true
			}
			if strings.Contains(prompt, "Your fix made no commit") {
				return reply("Brief: one more part.", map[string]string{"status": "delegate"}), false, true
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) { withSidekick(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "made no commit") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if st.Rejected == nil || st.Rejected.Turn != st.Turns {
			t.Fatalf("Rejected = %+v, Turns = %d; want rejected turn equal to turns", st.Rejected, st.Turns)
		}
		if why := CanDismiss(st); why != "" {
			t.Fatalf("CanDismiss after the rejection stop = %q, want empty", why)
		}
		loaded, err := d.Load()
		if err != nil {
			t.Fatal(err)
		}
		loaded.Limits.MaxTasks = loaded.Tasks
		if err := d.Save(loaded); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "past --max-tasks") || st.Step != StepFix {
			t.Fatalf("%s at %s: %s", st.Status, st.Step, st.Reason)
		}
		if st.Turn != nil || st.Waiting != nil || st.Task != nil {
			t.Errorf("state left in flight: Turn=%+v Waiting=%+v Task=%+v", st.Turn, st.Waiting, st.Task)
		}
		if st.Rejected == nil {
			t.Error("Rejected = nil, want the rejection kept")
		}
		if why := CanDismiss(st); !strings.Contains(why, "has worked on run") {
			t.Errorf("CanDismiss after the --max-tasks stop = %q, want has worked on run", why)
		}
		runBefore, err := os.ReadFile(d.File("run.json"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Dismiss(d, st, w.deps(), []string{"all"}); err == nil || !strings.Contains(err.Error(), "has worked on run") {
			t.Errorf("Dismiss after the --max-tasks stop = %v, want has worked on run", err)
		}
		runAfter, err := os.ReadFile(d.File("run.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(runAfter) != string(runBefore) {
			t.Error("a refused dismissal after --max-tasks changed run.json")
		}
	})
}
