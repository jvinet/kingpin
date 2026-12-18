package flow

import (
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
			st.Step, st.Round, st.Status = StepFix, 1, run.Stopped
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
