package flow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// A reopen records the ready review it follows, so every review of the fix
// covers the change since the commit that review read.
func TestAReopenRecordsTheReadyReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		if st.Reopened != nil {
			t.Fatalf("a run that was never reopened has Reopened %+v", st.Reopened)
		}
		readyCommit := st.Reviewed
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = w.state(d)
		want := review.Ready{Round: 2, Commit: readyCommit}
		if st.Reopened == nil || *st.Reopened != want {
			t.Fatalf("Reopened after the reopen = %+v, want %+v", st.Reopened, want)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s in round %d: %s", st.Status, st.Round, st.Reason)
		}
		if st.Reopened == nil || *st.Reopened != want {
			t.Errorf("Reopened after the review = %+v, want unchanged %+v", st.Reopened, want)
		}
		round3Commit := st.Reviewed
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Say so in the help."); err != nil {
			t.Fatal(err)
		}
		st = w.state(d)
		want = review.Ready{Round: 3, Commit: round3Commit}
		if st.Reopened == nil || *st.Reopened != want {
			t.Errorf("Reopened after the second reopen = %+v, want %+v", st.Reopened, want)
		}
		if readyCommit == round3Commit {
			t.Fatal("the two ready reviews read the same commit")
		}
	})
}

func fileCallsCount(g *fakeGH) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fileCalls
}

func TestTheReviewAfterAReopenCoversTheChangeSince(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		readyCommit := st.Reviewed
		w.repo.mu.Lock()
		w.repo.touched = map[string][]review.File{
			sha("fix: round 2"):                        {{Path: "c.go", Additions: 4, Deletions: 2}},
			sha("fix: what the person asked, round 2"): {},
		}
		w.repo.mu.Unlock()
		before := fileCallsCount(w.gh)
		reviews := len(w.prompts["reviewer"])
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "Keep the old flag as an alias."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if len(w.prompts["reviewer"]) != reviews+1 {
			t.Fatalf("%d reviews after the fix, want 1", len(w.prompts["reviewer"])-reviews)
		}
		rp := w.prompts["reviewer"][reviews]
		for _, want := range []string{
			"The change since round 2's review found this pull request ready to merge",
			"`git log --first-parent --no-merges -p " + readyCommit + "..HEAD`",
			"The change touches these 1 files:\n\n- c.go (+4/-2)\n",
			"They picked these of its findings\nfor the author to fix:\n\n- R2-F1 [low] `a.go:5`: the error names the wrong flag",
			"They asked the author for this:\n\n> Keep the old flag as an alias.",
		} {
			if !strings.Contains(rp, want) {
				t.Errorf("round 3's review prompt lacks %q:\n%s", want, rp)
			}
		}
		for _, not := range []string{"- a.go (+3/-0)", "- b.go (+1/-0)", "git diff origin/main...HEAD", "R2-F2"} {
			if strings.Contains(rp, not) {
				t.Errorf("round 3's review prompt carries %q:\n%s", not, rp)
			}
		}
		for _, e := range eventsOf(t, d, KindRejected) {
			if e.Round == 3 {
				t.Errorf("round 3 rejected a reply: %+v", e)
			}
		}
		for _, e := range eventsOf(t, d, KindWarning) {
			if e.Round == 3 {
				t.Errorf("round 3 warned: %+v", e)
			}
		}
		if got := fileCallsCount(w.gh); got != before {
			t.Errorf("gh.Files was called %d times after the ready run, want none for round 3", got-before)
		}
		rev := roundFindings(t, d, 3)
		wantChange := &review.Change{
			Ready:     review.Ready{Round: 2, Commit: readyCommit},
			Commits:   2,
			Additions: 4,
			Deletions: 2,
		}
		if !reflect.DeepEqual(rev.Change, wantChange) {
			t.Errorf("round 3's change = %+v, want %+v", rev.Change, wantChange)
		}
		comment := commentOf(w, "round=3 kind=review")
		if want := "This review covers the change since round 2's review found the pull request ready, at `" + readyCommit[:10] + "`: 2 commits, 6 changed lines (+4/-2)."; !strings.Contains(comment, want) {
			t.Errorf("round 3's review comment lacks %q:\n%s", want, comment)
		}
	})
}

func TestAReopenSumsTheChangesLineCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		readyCommit := st.Reviewed
		w.repo.mu.Lock()
		w.repo.touched = map[string][]review.File{
			sha("fix: round 2"): {
				{Path: "c.go", Additions: 4, Deletions: 2},
				{Path: "d.go", Additions: 3, Deletions: 5},
			},
		}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		want := &review.Change{
			Ready:     review.Ready{Round: 2, Commit: readyCommit},
			Commits:   1,
			Additions: 7,
			Deletions: 7,
		}
		if !reflect.DeepEqual(rev.Change, want) {
			t.Errorf("round 3's change = %+v, want %+v", rev.Change, want)
		}
	})
}

func TestTheReviewAfterAReopenMustCoverTheChangesFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		w.repo.mu.Lock()
		w.repo.touched = map[string][]review.File{
			sha("fix: round 2"):                        {{Path: "c.go", Additions: 4, Deletions: 2}},
			sha("fix: what the person asked, round 2"): {},
		}
		w.repo.mu.Unlock()
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Reviewer && strings.Contains(prompt, "## What you review") && strings.Contains(prompt, "round 3") {
				n, z := 3, 0
				return reply("First reply.", review.Reviewed{
					Status: "reviewed", Findings: []review.Finding{},
					Coverage:      []review.Coverage{{Path: "a.go"}, {Path: "b.go"}},
					ClaimsChecked: &n, ClaimsWrong: &z, CodePaths: &n, Untested: []review.Untested{}, Behaviors: []review.Behavior{},
					Previous: []review.Ledger{{ID: "R2-F1", State: review.StateFixed}},
				}), false, true
			}
			return "", false, false
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "Keep the old flag as an alias."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rj := eventsOf(t, d, KindRejected)
		if len(rj) != 1 || !strings.Contains(rj[0].Text, "coverage omits 1 of 1 changed files: c.go") {
			t.Errorf("rejected replies = %+v, want one coverage omission of c.go", rj)
		}
	})
}

func TestBeforeAReopenAReviewCoversTheWholePullRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, _ := readyRun(t, w)
		if len(w.prompts["reviewer"]) != 2 {
			t.Fatalf("reviewer prompts = %d, want 2", len(w.prompts["reviewer"]))
		}
		for i, rp := range w.prompts["reviewer"] {
			for _, want := range []string{
				"The ENTIRE pull request as it stands now",
				"git diff origin/main...HEAD",
				"The pull request changes these 2 files:",
			} {
				if !strings.Contains(rp, want) {
					t.Errorf("round %d's review prompt lacks %q:\n%s", i+1, want, rp)
				}
			}
		}
		for round := 1; round <= 2; round++ {
			b, err := os.ReadFile(filepath.Join(d.RoundDir(round), "findings.json"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), `"change"`) {
				t.Errorf("round %d's findings.json has a change: %s", round, b)
			}
		}
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, "This review covers") {
				t.Errorf("a review comment before a reopen has the change header:\n%s", c.Body)
			}
		}
	})
}

func TestTheReviewAfterAReopenListsEachMerge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		moveMain(w)
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the merge: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		mergeSHA := sha("Merge origin/main at " + mainMoved[:10])
		rp := w.prompts["reviewer"][2]
		if want := "`git show --remerge-diff " + mergeSHA + "`"; !strings.Contains(rp, want) {
			t.Errorf("round 3's review prompt lacks %q:\n%s", want, rp)
		}
		rev := roundFindings(t, d, 3)
		if rev.Change == nil || !slices.Equal(rev.Change.Merges, []string{mergeSHA}) {
			t.Errorf("round 3's change merges = %+v, want [%s]", rev.Change, mergeSHA)
		}
	})
}

func TestAReopenChecksAndRecordsEveryMerge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		w.agent.findings = map[int][]review.Finding{
			2: belowTheGate[2],
			3: {{Severity: "med", Path: "a.go", Line: 3, What: "merge bug",
				Trigger: "an empty input", Consequence: "it panics"}},
		}
		w.agent.untested = map[int][]review.Untested{}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Say so in the help."); err != nil {
			t.Fatal(err)
		}
		merge1 := w.repo.commit("merge one")
		merge2 := w.repo.commit("merge two")
		w.repo.mu.Lock()
		if w.repo.merges == nil {
			w.repo.merges = map[string]string{}
		}
		w.repo.merges[merge1] = mainMoved
		w.repo.merges[merge2] = mainMoved
		w.repo.baseHistory = append(w.repo.baseHistory, mainMoved)
		w.repo.blame = map[string]string{"a.go:3": merge2}
		w.repo.mu.Unlock()
		st = mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work, and --max-rounds is 2") {
			t.Fatalf("status %s: %q, want round 3 needs-work", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		if rev.Change == nil || !slices.Equal(rev.Change.Merges, []string{merge1, merge2}) {
			t.Errorf("round 3's change merges = %+v, want [%s %s]", rev.Change, merge1, merge2)
		}
		if len(rev.Findings) != 1 || rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
			t.Errorf("round 3 findings = %+v, want Older empty and ExemptReopen false", rev.Findings)
		}
	})
}

func TestEveryReviewAfterAReopenCoversTheChangeSinceTheReadyCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		readyCommit := st.Reviewed
		st.Limits.MaxRounds = 5
		w.agent.findings = map[int][]review.Finding{
			2: belowTheGate[2],
			3: {{
				Severity: "med", Path: "a.go", Line: 3, What: "round three bug",
				Trigger: "an empty input", Consequence: "it panics",
			}},
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "Keep the old flag as an alias."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("after round 3's fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rp := w.prompts["reviewer"][3]
		for _, want := range []string{
			"The change since round 2's review found this pull request ready to merge",
			"`git log --first-parent --no-merges -p " + readyCommit + "..HEAD`",
			"They picked these of its findings\nfor the author to fix:\n\n- R2-F1 [low] `a.go:5`: the error names the wrong flag",
			"They asked the author for this:\n\n> Keep the old flag as an alias.",
		} {
			if !strings.Contains(rp, want) {
				t.Errorf("round 4's review prompt lacks %q:\n%s", want, rp)
			}
		}
		i := strings.Index(rp, "**Ledger.**")
		if i < 0 {
			t.Fatalf("round 4's review prompt has no ledger:\n%s", rp)
		}
		ledger := rp[i:]
		if j := strings.Index(ledger, "\nEvery finding must survive"); j >= 0 {
			ledger = ledger[:j]
		}
		if !strings.Contains(ledger, "R3-F1 [med]") || strings.Contains(ledger, "R2-F1") {
			t.Errorf("round 4's ledger:\n%s", ledger)
		}
		rev := roundFindings(t, d, 4)
		if rev.Change == nil || rev.Change.Commits != 3 ||
			rev.Change.Ready != (review.Ready{Round: 2, Commit: readyCommit}) {
			t.Errorf("round 4's change = %+v, want 3 commits since round 2 at %s", rev.Change, readyCommit)
		}
	})
}

func TestASecondReopenMovesTheChangesStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "First request."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the first reopen: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		round3Commit := st.Reviewed
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Second request."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("after the second reopen: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rp := w.prompts["reviewer"][3]
		for _, want := range []string{
			"The change since round 3's review found this pull request ready to merge",
			"`git log --first-parent --no-merges -p " + round3Commit + "..HEAD`",
			"> Second request.",
		} {
			if !strings.Contains(rp, want) {
				t.Errorf("round 4's review prompt lacks %q:\n%s", want, rp)
			}
		}
		if strings.Contains(rp, "First request.") {
			t.Errorf("round 4's review prompt quotes the first request:\n%s", rp)
		}
	})
}

func TestAReviewIsToldOfAPickThatWouldBlockNow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		st.Limits.BlockOn = "low"
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rp := w.prompts["reviewer"][2]
		if want := "They picked these of its findings\nfor the author to fix:\n\n- R2-F1 [low] `a.go:5`: the error names the wrong flag"; !strings.Contains(rp, want) {
			t.Errorf("round 3's review prompt lacks picked R2-F1 %q:\n%s", want, rp)
		}
	})
}

func TestAReviewAfterAReopenWarnsOfCoverageOutsideTheChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		w.repo.mu.Lock()
		w.repo.touched = map[string][]review.File{
			sha("fix: round 2"): {{Path: "c.go", Additions: 4, Deletions: 2}},
		}
		w.repo.mu.Unlock()
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Reviewer && strings.Contains(prompt, "## What you review") && strings.Contains(prompt, "round 3") {
				n, z := 3, 0
				return reply("First reply.", review.Reviewed{
					Status: "reviewed", Findings: []review.Finding{},
					Coverage:      []review.Coverage{{Path: "c.go"}, {Path: "z.go"}},
					ClaimsChecked: &n, ClaimsWrong: &z, CodePaths: &n, Untested: []review.Untested{}, Behaviors: []review.Behavior{},
					Previous: []review.Ledger{{ID: "R2-F1", State: review.StateFixed}},
				}), false, true
			}
			return "", false, false
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		const want = "review round 3: coverage lists z.go, which the change does not touch"
		found := false
		for _, e := range eventsOf(t, d, KindWarning) {
			if e.Text == want {
				found = true
			}
			if strings.Contains(e.Text, "which the PR does not change") {
				t.Errorf("warning uses the whole-PR wording: %q", e.Text)
			}
		}
		if !found {
			t.Errorf("warnings lack %q: %+v", want, eventsOf(t, d, KindWarning))
		}
	})
}

// When kingpin cannot work out the change since the ready review in a
// branch run, round 3's review covers the whole branch and warns so.
func TestABranchReviewAfterAReopenFallsBackToTheWholeBranch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyBranchRun(t, w)
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Keep the old flag as an alias."); err != nil {
			t.Fatal(err)
		}
		st = w.state(d)
		st.Reopened.Commit = ""
		if err := d.Save(st); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		const want = "review round 3 covers the whole branch, not only the change since round 2's review found it ready: the commit that review read is not recorded"
		found := false
		for _, e := range eventsOf(t, d, KindWarning) {
			if e.Text == want {
				found = true
			}
			if strings.Contains(e.Text, "covers the whole pull request") {
				t.Errorf("branch warning uses the pull request wording: %q", e.Text)
			}
		}
		if !found {
			t.Errorf("warnings lack %q: %+v", want, eventsOf(t, d, KindWarning))
		}
		b, err := os.ReadFile(filepath.Join(d.RoundDir(3), "findings.json"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"change"`) {
			t.Errorf("round 3's findings.json has a change: %s", b)
		}
	})
}

func TestAReviewAfterAReopenFallsBackToTheWholePullRequest(t *testing.T) {
	const request = "Keep the old flag as an alias."
	const prefix = "review round 3 covers the whole pull request"
	const warningHead = "review round 3 covers the whole pull request, not only the change since round 2's review found it ready: "
	warning := func(why string) string { return warningHead + why }
	checkWhole := func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		t.Helper()
		rp := w.prompts["reviewer"][2]
		for _, want := range []string{
			"The ENTIRE pull request as it stands now",
			"- a.go (+3/-0)",
			"- b.go (+1/-0)",
			"After round 2's review found the pull request ready, a person asked its author\nfor this, and the fix since then is the author's answer:\n\n> " + request + "\n",
		} {
			if !strings.Contains(rp, want) {
				t.Errorf("round 3's review prompt lacks %q:\n%s", want, rp)
			}
		}
		b, err := os.ReadFile(filepath.Join(d.RoundDir(3), "findings.json"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"change"`) {
			t.Errorf("round 3's findings.json has a change: %s", b)
		}
	}
	for _, c := range []struct {
		name   string
		before func(w *world)
		after  func(t *testing.T, w *world, d *run.Dir, st *run.State)
		want   func(w *world, d *run.Dir, st *run.State) string
	}{
		{
			name: "recorded commit is empty",
			after: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				st.Reopened.Commit = ""
				if err := d.Save(st); err != nil {
					t.Fatal(err)
				}
			},
			want: func(*world, *run.Dir, *run.State) string {
				return warning("the commit that review read is not recorded")
			},
		},
		{
			name: "recorded commit is not in the history",
			after: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				st.Reopened.Commit = sha("gone")
				if err := d.Save(st); err != nil {
					t.Fatal(err)
				}
			},
			want: func(w *world, d *run.Dir, st *run.State) string {
				return warning(fmt.Sprintf("%s, which that review read, is not in the history of %s",
					short(sha("gone")), short(st.Reviewed)))
			},
		},
		{
			name: "IsAncestor of the ready commit fails",
			after: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				w.repo.mu.Lock()
				w.repo.ancestorErrFor = st.Reopened.Commit
				w.repo.ancestorErr = errors.New("cannot read the ready commit's history")
				w.repo.mu.Unlock()
			},
			want: func(*world, *run.Dir, *run.State) string {
				return warning("cannot read the ready commit's history")
			},
		},
		{
			name: "Change fails",
			after: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				w.repo.mu.Lock()
				w.repo.changeErr = errors.New("cannot list the change's commits")
				w.repo.mu.Unlock()
			},
			want: func(*world, *run.Dir, *run.State) string {
				return warning("cannot list the change's commits")
			},
		},
		{
			name: "a merge brought in a commit not on origin/main",
			after: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				w.repo.mu.Lock()
				if w.repo.merges == nil {
					w.repo.merges = map[string]string{}
				}
				w.repo.merges[sha("fix: round 2")] = sha("another branch")
				w.repo.mu.Unlock()
			},
			want: func(*world, *run.Dir, *run.State) string {
				return warning(fmt.Sprintf("the merge %s brought in %s, which is not on origin/main",
					short(sha("fix: round 2")), short(sha("another branch"))))
			},
		},
		{
			name:   "IsAncestor of the merge's parent fails",
			before: func(w *world) { moveMain(w) },
			after: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				w.repo.mu.Lock()
				w.repo.ancestorErrFor = mainMoved + " origin/main"
				w.repo.ancestorErr = errors.New("cannot read origin/main's history")
				w.repo.mu.Unlock()
			},
			want: func(*world, *run.Dir, *run.State) string {
				return warning("cannot read origin/main's history")
			},
		},
		{
			name: "round 2's findings.json is gone",
			after: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				// The fix step reads round 2's review before the lead's turn;
				// removing it then leaves it missing when round 3 looks for it.
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					if role == profile.Lead && strings.Contains(prompt, "## Step: do what a person asked (round 2)") {
						if err := os.Remove(filepath.Join(d.RoundDir(2), "findings.json")); err != nil {
							t.Fatal(err)
						}
					}
					return "", false, false
				}
			},
			want: func(w *world, d *run.Dir, st *run.State) string {
				_, err := readFindings(d, 2)
				return warning(fmt.Sprintf("reading round 2's review from the run directory: %v", err))
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := readyRun(t, w)
				if c.before != nil {
					c.before(w)
				}
				if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), request); err != nil {
					t.Fatal(err)
				}
				st = w.state(d)
				if c.after != nil {
					c.after(t, w, d, st)
				}
				st = mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 3 {
					t.Fatalf("after the fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
				}
				checkWhole(t, w, d, st)
				var warnings []string
				for _, e := range eventsOf(t, d, KindWarning) {
					if strings.HasPrefix(e.Text, prefix) {
						warnings = append(warnings, e.Text)
					}
				}
				want := c.want(w, d, st)
				if len(warnings) != 1 || warnings[0] != want {
					t.Errorf("warnings = %q, want exactly [%q]", warnings, want)
				}
			})
		})
	}

	t.Run("no Reopened", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			d, st := readyRun(t, w)
			if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), request); err != nil {
				t.Fatal(err)
			}
			st = w.state(d)
			st.Reopened = nil
			if err := d.Save(st); err != nil {
				t.Fatal(err)
			}
			st = mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready || st.Round != 3 {
				t.Fatalf("after the fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
			}
			checkWhole(t, w, d, st)
			if ws := eventsOf(t, d, KindWarning); len(ws) != 0 {
				t.Errorf("warnings = %+v, want none", ws)
			}
		})
	})
}

func reopenWithOlder(t *testing.T, findings []review.Finding, untested []review.Untested, blame map[string]string) (w *world, d *run.Dir, ready string) {
	t.Helper()
	w = newWorld(t)
	d, st := readyRun(t, w)
	ready = st.Reviewed
	w.agent.findings = map[int][]review.Finding{2: belowTheGate[2], 3: findings}
	w.agent.untested = map[int][]review.Untested{3: untested}
	w.repo.mu.Lock()
	w.repo.blame = blame
	w.repo.mu.Unlock()
	if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Say so in the help."); err != nil {
		t.Fatal(err)
	}
	return w, d, ready
}

func roundWarnings(t *testing.T, d *run.Dir) []string {
	t.Helper()
	var out []string
	for _, e := range eventsOf(t, d, KindWarning) {
		out = append(out, e.Text)
	}
	return out
}

func TestAReopenKeepsAFindingOnTheChangeBlocking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, d, _ := reopenWithOlder(t, []review.Finding{{
			Severity: "med", Path: "a.go", Line: 3, What: "the change's bug",
			Trigger: "an empty input", Consequence: "it panics",
		}}, nil, map[string]string{"a.go:3": sha("fix: round 2")})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work, and --max-rounds is 2") {
			t.Fatalf("status %s: %q, want round 3 needs-work at --max-rounds 2", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
			t.Errorf("round 3 findings = %+v, want Older empty and ExemptReopen false", rev.Findings)
		}
		if ws := roundWarnings(t, d); len(ws) != 0 {
			t.Errorf("warnings = %q, want none", ws)
		}
	})
}

func TestAReopenExemptsFindingsOnOlderCode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		older := sha("feat: implement X")
		w, d, _ := reopenWithOlder(t, []review.Finding{
			{Severity: "med", Path: "a.go", Line: 3, What: "older med",
				Trigger: "an empty input", Consequence: "it panics"},
			{Severity: "low", Path: "a.go", Line: 5, What: "older low"},
		}, nil, map[string]string{"a.go:3": older, "a.go:5": older})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		wantVerdict := "round 3: ready-to-merge (0 findings blocking, 1 not blocking after the reopen; checks: 1 pass)"
		if got := verdictText(t, d, "round 3:"); got != wantVerdict {
			t.Errorf("round 3's verdict = %q, want %q", got, wantVerdict)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 2 {
			t.Fatalf("round 3 findings = %+v, want 2", rev.Findings)
		}
		for _, f := range rev.Findings {
			if f.Older != review.OlderReviewed || !f.ExemptReopen {
				t.Errorf("finding %s = %+v, want Older reviewed and ExemptReopen true", f.ID, f)
			}
		}
		comment := commentOf(w, "round=3 kind=review")
		for _, want := range []string{
			"(R3-F1, does not block)",
			" Does not block: it is on code that round 2's review found ready, not on the change since.",
			" It is on code that round 2's review found ready.",
		} {
			if !strings.Contains(comment, want) {
				t.Errorf("round 3's review comment lacks %q:\n%s", want, comment)
			}
		}
		if strings.Contains(comment, "(R3-F2, does not block)") {
			t.Errorf("the low finding is labeled does not block:\n%s", comment)
		}
	})
}

func TestAReopenDoesNotExemptAHighFindingOnOlderCode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		older := sha("feat: implement X")
		w, d, _ := reopenWithOlder(t, []review.Finding{{
			Severity: "high", Path: "a.go", Line: 3, What: "older high bug",
			Trigger: "an empty input", Consequence: "it panics",
		}}, nil, map[string]string{"a.go:3": older})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work, and --max-rounds is 2") {
			t.Fatalf("status %s: %q, want round 3 needs-work", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].Older != review.OlderReviewed || rev.Findings[0].ExemptReopen {
			t.Errorf("round 3 findings = %+v, want Older reviewed and ExemptReopen false", rev.Findings)
		}
		comment := commentOf(w, "round=3 kind=review")
		if !strings.Contains(comment, " It is on code that round 2's review found ready.") {
			t.Errorf("round 3's review comment lacks the older note:\n%s", comment)
		}
	})
}

func TestAReopenExemptsAFindingOnTheBaseBranch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newWorld(t)
		d, st := readyRun(t, old)
		old.agent.findings = map[int][]review.Finding{2: belowTheGate[2], 3: {{
			Severity: "med", Path: "a.go", Line: 3, What: "base's bug",
			Trigger: "an empty input", Consequence: "it panics",
		}}}
		old.agent.untested = map[int][]review.Untested{}
		old.repo.mu.Lock()
		old.repo.blame = map[string]string{"a.go:3": mainMoved}
		old.repo.mu.Unlock()
		moveMain(old)
		if _, err := Reopen(t.Context(), d, st, old.deps(), SplitPicks("none"), "Say so in the help."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, old, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].Older != review.OlderBase || !rev.Findings[0].ExemptReopen {
			t.Errorf("round 3 findings = %+v, want Older base and ExemptReopen true", rev.Findings)
		}
	})
}

func TestAReopenDoesNotExemptAFindingOnAMergeResolution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newWorld(t)
		d, st := readyRun(t, old)
		mergeSHA := sha("Merge origin/main at " + mainMoved[:10])
		old.agent.findings = map[int][]review.Finding{2: belowTheGate[2], 3: {{
			Severity: "med", Path: "a.go", Line: 3, What: "merge bug",
			Trigger: "an empty input", Consequence: "it panics",
		}}}
		old.agent.untested = map[int][]review.Untested{}
		old.repo.mu.Lock()
		old.repo.blame = map[string]string{"a.go:3": mergeSHA}
		old.repo.mu.Unlock()
		moveMain(old)
		if _, err := Reopen(t.Context(), d, st, old.deps(), SplitPicks("none"), "Say so in the help."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, old, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work, and --max-rounds is 2") {
			t.Fatalf("status %s: %q, want round 3 needs-work", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
			t.Errorf("round 3 findings = %+v, want Older empty and ExemptReopen false", rev.Findings)
		}
	})
}

func TestAReopenDoesNotExemptARelistedFindingOnOlderCode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		older := sha("feat: implement X")
		w := newWorld(t)
		d, st := readyRun(t, w)
		st.Limits.BlockOn = "low"
		w.agent.findings = map[int][]review.Finding{
			2: belowTheGate[2],
			3: {{Severity: "low", Path: "a.go", Line: 5, What: "the error names the wrong flag", Previous: "R2-F1"}},
		}
		w.agent.untested = map[int][]review.Untested{}
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{"a.go:5": older}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work, and --max-rounds is 2") {
			t.Fatalf("status %s: %q, want round 3 needs-work", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].Older != review.OlderReviewed || rev.Findings[0].ExemptReopen {
			t.Errorf("round 3 findings = %+v, want Older reviewed and ExemptReopen false", rev.Findings)
		}
	})
}

func TestAReopenCannotPlaceAFinding(t *testing.T) {
	older := sha("feat: implement X")
	med := func(path string, line int) review.Finding {
		return review.Finding{Severity: "med", Path: path, Line: line, What: "the finding",
			Trigger: "an empty input", Consequence: "it panics"}
	}
	warningText := func(why string) string {
		return fmt.Sprintf("review round 3: the reopen does not keep R3-F1 from blocking: kingpin cannot tell whether it is on code that round 2's review found ready (%s)", why)
	}
	for _, tc := range []struct {
		name        string
		finding     review.Finding
		untested    []review.Untested
		blame       map[string]string
		blameErr    error
		ancestorFor func(ready string) string
		ancestorErr error
		why         func(rev *review.Reviewed) string
	}{
		{
			name:    "the finding names no line",
			finding: med("a.go", 0),
			why:     func(*review.Reviewed) string { return "it names no line in a.go" },
		},
		{
			name: "its untested path names no line",
			finding: func() review.Finding {
				f := med("a.go", 3)
				f.MissingTest = true
				return f
			}(),
			untested: []review.Untested{{Path: "a.go", Line: 0, What: "the guard", Finding: 1}},
			blame:    map[string]string{"a.go:3": older},
			why:      func(*review.Reviewed) string { return "it names no line in a.go" },
		},
		{
			name:    "git does not know the line",
			finding: med("a.go", 3),
			why: func(rev *review.Reviewed) string {
				return fmt.Sprintf("fatal: no such line a.go:3 in %s", rev.Commit)
			},
		},
		{
			name:     "Blame fails",
			finding:  med("a.go", 3),
			blameErr: errors.New("blame failed"),
			why:      func(*review.Reviewed) string { return "blame failed" },
		},
		{
			name:    "IsAncestor of the blamed commit fails",
			finding: med("a.go", 3),
			blame:   map[string]string{"a.go:3": older},
			ancestorFor: func(ready string) string {
				return older + " " + ready
			},
			ancestorErr: errors.New("history is unreadable"),
			why:         func(*review.Reviewed) string { return "history is unreadable" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w, d, ready := reopenWithOlder(t, []review.Finding{tc.finding}, tc.untested, tc.blame)
				w.repo.mu.Lock()
				if tc.blameErr != nil {
					w.repo.blameErr = tc.blameErr
				}
				if tc.ancestorFor != nil {
					w.repo.ancestorErrFor = tc.ancestorFor(ready)
					w.repo.ancestorErr = tc.ancestorErr
				}
				w.repo.mu.Unlock()
				st := mustLoop(t, w, d)
				if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work, and --max-rounds is 2") {
					t.Fatalf("status %s: %q, want round 3 needs-work", st.Status, st.Reason)
				}
				rev := roundFindings(t, d, 3)
				if len(rev.Findings) != 1 || rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
					t.Errorf("round 3 findings = %+v, want Older empty and ExemptReopen false", rev.Findings)
				}
				want := []string{warningText(tc.why(rev))}
				if ws := roundWarnings(t, d); !slices.Equal(ws, want) {
					t.Errorf("warnings = %q, want %q", ws, want)
				}
			})
		})
	}

	t.Run("a high finding that names no line warns too", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w, d, _ := reopenWithOlder(t, []review.Finding{{
				Severity: "high", Path: "a.go", Line: 0, What: "the finding",
				Trigger: "an empty input", Consequence: "it panics",
			}}, nil, nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Stopped {
				t.Fatalf("status %s: %q, want stopped", st.Status, st.Reason)
			}
			want := []string{warningText("it names no line in a.go")}
			if ws := roundWarnings(t, d); !slices.Equal(ws, want) {
				t.Errorf("warnings = %q, want %q", ws, want)
			}
			rev := roundFindings(t, d, 3)
			if rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
				t.Errorf("finding = %+v, want Older empty and ExemptReopen false", rev.Findings[0])
			}
		})
	})

	t.Run("a low finding that names no line does not warn", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w, d, _ := reopenWithOlder(t, []review.Finding{{
				Severity: "low", Path: "a.go", Line: 0, What: "the finding",
			}}, nil, nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready || st.Round != 3 {
				t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
			}
			if ws := roundWarnings(t, d); len(ws) != 0 {
				t.Errorf("warnings = %q, want none", ws)
			}
			rev := roundFindings(t, d, 3)
			if rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
				t.Errorf("finding = %+v, want Older empty and ExemptReopen false", rev.Findings[0])
			}
		})
	})

	t.Run("a previous finding that names no line does not warn", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			d, st := readyRun(t, w)
			st.Limits.BlockOn = "low"
			w.agent.findings = map[int][]review.Finding{
				2: belowTheGate[2],
				3: {{Severity: "low", Path: "a.go", Line: 0, What: "stale comment", Previous: "R2-F1"}},
			}
			w.agent.untested = map[int][]review.Untested{}
			if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
				t.Fatal(err)
			}
			st = mustLoop(t, w, d)
			if st.Status != run.Stopped {
				t.Fatalf("status %s: %q, want stopped", st.Status, st.Reason)
			}
			if ws := roundWarnings(t, d); len(ws) != 0 {
				t.Errorf("warnings = %q, want none", ws)
			}
			rev := roundFindings(t, d, 3)
			if rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
				t.Errorf("finding = %+v, want Older empty and ExemptReopen false", rev.Findings[0])
			}
		})
	})

	t.Run("the change's line decides despite an unplaced untested path", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := med("a.go", 3)
			f.MissingTest = true
			w, d, _ := reopenWithOlder(t, []review.Finding{f},
				[]review.Untested{{Path: "a.go", Line: 0, What: "the guard", Finding: 1}},
				map[string]string{"a.go:3": sha("fix: round 2")})
			st := mustLoop(t, w, d)
			if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work") {
				t.Fatalf("status %s: %q, want round 3 needs-work", st.Status, st.Reason)
			}
			if ws := roundWarnings(t, d); len(ws) != 0 {
				t.Errorf("warnings = %q, want none", ws)
			}
			rev := roundFindings(t, d, 3)
			if rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
				t.Errorf("finding = %+v, want Older empty and ExemptReopen false", rev.Findings[0])
			}
		})
	})

	t.Run("two places one reviewed and one base is base", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			d, st := readyRun(t, w)
			w.agent.findings = map[int][]review.Finding{2: belowTheGate[2], 3: {{
				Severity: "med", Path: "a.go", Line: 3, What: "the finding",
				Trigger: "an empty input", Consequence: "it panics", MissingTest: true,
			}}}
			w.agent.untested = map[int][]review.Untested{3: {{Path: "a.go", Line: 5, What: "the guard", Finding: 1}}}
			w.repo.mu.Lock()
			w.repo.blame = map[string]string{"a.go:3": older, "a.go:5": mainMoved}
			w.repo.mu.Unlock()
			moveMain(w)
			if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Say so in the help."); err != nil {
				t.Fatal(err)
			}
			st = mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready || st.Round != 3 {
				t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
			}
			rev := roundFindings(t, d, 3)
			if len(rev.Findings) != 1 || rev.Findings[0].Older != review.OlderBase || !rev.Findings[0].ExemptReopen {
				t.Errorf("round 3 findings = %+v, want Older base and ExemptReopen true", rev.Findings)
			}
		})
	})

	changeLineBlocks := func(t *testing.T, w *world, d *run.Dir) {
		t.Helper()
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work, and --max-rounds is 2") {
			t.Fatalf("status %s: %q, want round 3 needs-work", st.Status, st.Reason)
		}
		if ws := roundWarnings(t, d); len(ws) != 0 {
			t.Errorf("warnings = %q, want none", ws)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
			t.Errorf("round 3 findings = %+v, want Older empty and ExemptReopen false", rev.Findings)
		}
	}

	t.Run("a line of the change after a place with no line", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := med("a.go", 0)
			f.MissingTest = true
			w, d, _ := reopenWithOlder(t, []review.Finding{f},
				[]review.Untested{{Path: "a.go", Line: 3, What: "the guard", Finding: 1}},
				map[string]string{"a.go:3": sha("fix: round 2")})
			changeLineBlocks(t, w, d)
		})
	})

	t.Run("a line of the change after a line git does not know", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := med("a.go", 3)
			f.MissingTest = true
			w, d, _ := reopenWithOlder(t, []review.Finding{f},
				[]review.Untested{{Path: "a.go", Line: 5, What: "the guard", Finding: 1}},
				map[string]string{"a.go:5": sha("fix: round 2")})
			changeLineBlocks(t, w, d)
		})
	})

	t.Run("a line of the change after a history error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := med("a.go", 3)
			f.MissingTest = true
			w, d, ready := reopenWithOlder(t, []review.Finding{f},
				[]review.Untested{{Path: "a.go", Line: 5, What: "the guard", Finding: 1}},
				map[string]string{"a.go:3": older, "a.go:5": sha("fix: round 2")})
			w.repo.mu.Lock()
			w.repo.ancestorErrFor = older + " " + ready
			w.repo.ancestorErr = errors.New("history is unreadable")
			w.repo.mu.Unlock()
			changeLineBlocks(t, w, d)
		})
	})

	t.Run("a line of the change after a base line", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			d, st := readyRun(t, w)
			w.agent.findings = map[int][]review.Finding{2: belowTheGate[2], 3: {{
				Severity: "med", Path: "a.go", Line: 3, What: "the finding",
				Trigger: "an empty input", Consequence: "it panics", MissingTest: true,
			}}}
			w.agent.untested = map[int][]review.Untested{3: {{Path: "a.go", Line: 5, What: "the guard", Finding: 1}}}
			w.repo.mu.Lock()
			w.repo.blame = map[string]string{"a.go:3": mainMoved, "a.go:5": sha("fix: round 2")}
			w.repo.mu.Unlock()
			moveMain(w)
			if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Say so in the help."); err != nil {
				t.Fatal(err)
			}
			changeLineBlocks(t, w, d)
			shas := w.repo.shas()
			iReady := slices.Index(shas, sha("fix: round 1")[:10])
			iFix := slices.Index(shas, sha("fix: round 2")[:10])
			if iReady < 0 || iFix <= iReady {
				t.Fatalf("commits = %v, want fix: round 2 after the ready commit", shas)
			}
		})
	})

	t.Run("the last place it cannot place gives the reason", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := med("a.go", 0)
			f.MissingTest = true
			w, d, _ := reopenWithOlder(t, []review.Finding{f},
				[]review.Untested{{Path: "a.go", Line: 4, What: "the guard", Finding: 1}},
				nil)
			st := mustLoop(t, w, d)
			if st.Status != run.Stopped || !strings.Contains(st.Reason, "round 3 is needs-work, and --max-rounds is 2") {
				t.Fatalf("status %s: %q, want round 3 needs-work", st.Status, st.Reason)
			}
			rev := roundFindings(t, d, 3)
			if len(rev.Findings) != 1 || rev.Findings[0].Older != "" || rev.Findings[0].ExemptReopen {
				t.Errorf("round 3 findings = %+v, want Older empty and ExemptReopen false", rev.Findings)
			}
			want := []string{warningText(fmt.Sprintf("fatal: no such line a.go:4 in %s", rev.Commit))}
			if ws := roundWarnings(t, d); !slices.Equal(ws, want) {
				t.Errorf("warnings = %q, want %q", ws, want)
			}
		})
	})
}

func fullReviewsRun(t *testing.T, w *world) (*run.Dir, *run.State) {
	t.Helper()
	w.gh.checksFor = passing
	w.agent.findings = map[int][]review.Finding{
		1: {{Severity: "med", Path: "a.go", Line: 3, What: "round one bug",
			Trigger: "an empty input", Consequence: "it panics"}},
		2: {{Severity: "low", Path: "a.go", Line: 5, What: "the error names the wrong flag"}},
	}
	w.agent.untested = map[int][]review.Untested{}
	d := w.newRun(func(st *run.State) {
		st.Limits.FullReviews = 1
		st.Limits.MaxRounds = 5
	})
	st := mustLoop(t, w, d)
	if st.Status != run.Ended || !st.Ready || st.Round != 2 {
		t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	return d, st
}

func TestFullReviewsExemptsAMissingTestOnOlderCodeAfterAReopen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := fullReviewsRun(t, w)
		w.agent.findings[3] = []review.Finding{candidateFinding()}
		w.agent.untested[3] = candidateUntested()
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{"a.go:7": sha("feat: implement X")}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		gotVerdict := verdictText(t, d, "round 3:")
		if !strings.Contains(gotVerdict, "1 not blocking after --full-reviews 1") || strings.Contains(gotVerdict, "after the reopen") {
			t.Errorf("round 3's verdict = %q, want the full_reviews count only", gotVerdict)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || !rev.Findings[0].Exempt || rev.Findings[0].ExemptReopen ||
			rev.Findings[0].Older != review.OlderReviewed {
			t.Errorf("round 3 findings = %+v, want Exempt true, ExemptReopen false, Older reviewed", rev.Findings)
		}
		comment := commentOf(w, "round=3 kind=review")
		if want := " Does not block: it is only a missing test, on code that round 2's review read, and round 3 is past --full-reviews 1."; !strings.Contains(comment, want) {
			t.Errorf("round 3's review comment lacks %q:\n%s", want, comment)
		}
	})
}

func TestFullReviewsLeavesOlderFindingsToTheReopenRule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := fullReviewsRun(t, w)
		w.agent.findings[3] = []review.Finding{{
			Severity: "med", Path: "a.go", Line: 9, What: "round three bug",
			Trigger: "an empty input", Consequence: "it panics",
		}}
		missing := func(line int, what string) review.Finding {
			return review.Finding{Severity: "med", Path: "a.go", Line: line, What: what,
				Trigger: "an empty input", Consequence: "it panics", MissingTest: true}
		}
		w.agent.findings[4] = []review.Finding{
			missing(3, "older missing test"),
			missing(5, "previous round missing test"),
			missing(7, "new fix missing test"),
		}
		w.agent.untested[4] = []review.Untested{
			{Path: "a.go", Line: 3, What: "older guard", Finding: 1},
			{Path: "a.go", Line: 5, What: "previous round guard", Finding: 2},
			{Path: "a.go", Line: 7, What: "new fix guard", Finding: 3},
		}
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{
			"a.go:9": sha("fix: round 2"),
			"a.go:3": sha("feat: implement X"),
			"a.go:5": sha("fix: round 2"),
			"a.go:7": sha("fix: round 3"),
		}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 5 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 4)
		if len(rev.Findings) != 3 {
			t.Fatalf("round 4 findings = %+v, want 3", rev.Findings)
		}
		f1, f2, f3 := rev.Findings[0], rev.Findings[1], rev.Findings[2]
		if f1.ID != "R4-F1" || !f1.ExemptReopen || f1.Exempt || f1.Older != review.OlderReviewed {
			t.Errorf("R4-F1 = %+v, want ExemptReopen true, Exempt false, Older reviewed", f1)
		}
		if f2.ID != "R4-F2" || !f2.Exempt || f2.ExemptReopen || f2.Older != "" {
			t.Errorf("R4-F2 = %+v, want Exempt true, ExemptReopen false, Older empty", f2)
		}
		if f3.ID != "R4-F3" || f3.Exempt || f3.ExemptReopen || f3.Older != "" {
			t.Errorf("R4-F3 = %+v, want blocking", f3)
		}
		for _, warning := range roundWarnings(t, d) {
			if strings.Contains(warning, "R4-F1") || strings.Contains(warning, "full_reviews") {
				t.Errorf("warning %q mentions R4-F1 or full_reviews", warning)
			}
		}
	})
}

func TestFullReviewsWarnsWhenThePreviousRoundReadOnlyTheChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := fullReviewsRun(t, w)
		w.agent.findings[3] = []review.Finding{{
			Severity: "med", Path: "a.go", Line: 9, What: "round three bug",
			Trigger: "an empty input", Consequence: "it panics",
		}}
		w.agent.findings[4] = []review.Finding{candidateFinding()}
		w.agent.untested[4] = candidateUntested()
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{
			"a.go:9": sha("fix: round 2"),
			"a.go:7": sha("feat: implement X"),
		}
		w.repo.mu.Unlock()
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "## Step: fix the review's findings (round 3)") {
				w.repo.mu.Lock()
				w.repo.changeErr = errors.New("cannot read the change")
				w.repo.mu.Unlock()
			}
			return "", false, false
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 5 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 4)
		if len(rev.Findings) != 1 || rev.Findings[0].Exempt || rev.Findings[0].ExemptReopen || rev.Findings[0].Older != "" {
			t.Errorf("round 4 findings = %+v, want blocking with no Older", rev.Findings)
		}
		want := "review round 4: the full_reviews rule does not apply to R4-F1: kingpin cannot tell whether it is on code that round 3's review read (round 3's review read only the change since round 2's review)"
		found := false
		for _, warning := range roundWarnings(t, d) {
			if warning == want {
				found = true
			}
		}
		if !found {
			t.Errorf("warnings lack %q: %q", want, roundWarnings(t, d))
		}
	})
}

func TestFullReviewsSkipsAFindingTheReopenCouldNotPlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := fullReviewsRun(t, w)
		w.agent.findings[3] = []review.Finding{{
			Severity: "med", Path: "a.go", Line: 0, What: "no line",
			Trigger: "an empty input", Consequence: "it panics", MissingTest: true,
		}}
		w.agent.untested[3] = []review.Untested{{Path: "a.go", Line: 0, What: "the guard", Finding: 1}}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].Exempt || rev.Findings[0].ExemptReopen || rev.Findings[0].Older != "" {
			t.Errorf("round 3 findings = %+v, want blocking with no Older", rev.Findings)
		}
		reopenWarn := "review round 3: the reopen does not keep R3-F1 from blocking: kingpin cannot tell whether it is on code that round 2's review found ready (it names no line in a.go)"
		warnings := roundWarnings(t, d)
		if !slices.Equal(warnings, []string{reopenWarn}) {
			t.Errorf("warnings = %q, want only the reopen warning %q", warnings, reopenWarn)
		}
	})
}

func TestTheFixAfterAReopenListsAnOlderFindingAsNotBlocking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		ready := st.Reviewed
		st.Limits.MaxRounds = 5
		w.agent.findings = map[int][]review.Finding{
			2: belowTheGate[2],
			3: {
				{Severity: "med", Path: "a.go", Line: 3, What: "change bug",
					Trigger: "an empty input", Consequence: "it panics"},
				{Severity: "med", Path: "a.go", Line: 5, What: "older med",
					Trigger: "an empty input", Consequence: "it panics"},
			},
		}
		w.agent.untested = map[int][]review.Untested{}
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{
			"a.go:3": sha("fix: round 2"),
			"a.go:5": sha("feat: implement X"),
		}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings (round 3)")
		if want := "\nThese findings rank below the gate, or do not block:\n\n- R3-F2 [med] `a.go:5`: older med"; !strings.Contains(fix, want) {
			t.Errorf("round 3's fix prompt lacks %q:\n%s", want, fix)
		}
		var olderLine string
		for _, line := range strings.Split(fix, "\n") {
			if strings.Contains(line, "R3-F2 [med]") {
				olderLine = line
			}
		}
		const wantEnd = " It does not block: it is on code that round 2's review found ready, not on the change since."
		if !strings.HasSuffix(olderLine, wantEnd) {
			t.Errorf("R3-F2's line = %q, want it to end with %q", olderLine, wantEnd)
		}
		if want := review.FixRules("origin/main", &review.Ready{Round: 2, Commit: ready}, "med", false); !strings.Contains(fix, want) {
			t.Errorf("round 3's fix prompt lacks the fix rules since round 2:\n%s", fix)
		}
		if len(w.prompts["reviewer"]) != 4 {
			t.Fatalf("reviewer prompts = %d, want 4", len(w.prompts["reviewer"]))
		}
		rp4 := w.prompts["reviewer"][3]
		i := strings.Index(rp4, "**Ledger.**")
		if i < 0 {
			t.Fatalf("round 4's review prompt has no ledger:\n%s", rp4)
		}
		ledger := rp4[i:]
		if j := strings.Index(ledger, "\nEvery finding must survive"); j >= 0 {
			ledger = ledger[:j]
		}
		if !strings.Contains(ledger, "R3-F1") || strings.Contains(ledger, "R3-F2") {
			t.Errorf("round 4's ledger:\n%s", ledger)
		}
	})
}

func TestTheFixAfterAReopenListsALowFindingOnOlderCodeAsBelowTheGate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		st.Limits.MaxRounds = 5
		w.agent.findings = map[int][]review.Finding{
			2: belowTheGate[2],
			3: {
				{Severity: "med", Path: "a.go", Line: 3, What: "change bug",
					Trigger: "an empty input", Consequence: "it panics"},
				{Severity: "low", Path: "a.go", Line: 5, What: "older low"},
			},
		}
		w.agent.untested = map[int][]review.Untested{}
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{
			"a.go:3": sha("fix: round 2"),
			"a.go:5": sha("feat: implement X"),
		}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		var low *review.Finding
		for i := range rev.Findings {
			if rev.Findings[i].ID == "R3-F2" {
				low = &rev.Findings[i]
			}
		}
		if low == nil || low.Older != review.OlderReviewed || !low.ExemptReopen {
			t.Fatalf("round 3 findings = %+v, want R3-F2 Older reviewed and ExemptReopen true", rev.Findings)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings (round 3)")
		if want := "\nThese findings rank below the gate:\n\n- R3-F2 [low] `a.go:5`: older low"; !strings.Contains(fix, want) {
			t.Errorf("round 3's fix prompt lacks %q:\n%s", want, fix)
		}
		if strings.Contains(fix, "or do not block") {
			t.Errorf("round 3's fix prompt says a low finding does not block:\n%s", fix)
		}
		var lowLine string
		for _, line := range strings.Split(fix, "\n") {
			if strings.Contains(line, "R3-F2 [low]") {
				lowLine = line
			}
		}
		if strings.Contains(lowLine, "It does not block") {
			t.Errorf("R3-F2's line = %q, want no does-not-block note", lowLine)
		}
	})
}

func TestTheFixAfterAFallbackReviewUsesTheWholeDiff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		st.Limits.MaxRounds = 5
		w.agent.findings = map[int][]review.Finding{
			2: belowTheGate[2],
			3: {{Severity: "med", Path: "a.go", Line: 3, What: "round three bug",
				Trigger: "an empty input", Consequence: "it panics"}},
		}
		w.agent.untested = map[int][]review.Untested{}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), ""); err != nil {
			t.Fatal(err)
		}
		w.repo.mu.Lock()
		w.repo.changeErr = errors.New("cannot read the change")
		w.repo.mu.Unlock()
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings (round 3)")
		if want := review.FixRules("origin/main", nil, "med", false); !strings.Contains(fix, want) {
			t.Errorf("round 3's fallback fix prompt lacks the whole-diff fix rules:\n%s", fix)
		}
		if strings.Contains(fix, "over the change since round 2") {
			t.Errorf("round 3's fallback fix prompt has the change fix rules:\n%s", fix)
		}
	})
}

func TestAPersonCanPickAFindingOnOlderCode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d, st := readyRun(t, w)
		w.agent.findings = map[int][]review.Finding{
			2: belowTheGate[2],
			3: {{Severity: "med", Path: "a.go", Line: 3, What: "older med",
				Trigger: "an empty input", Consequence: "it panics"}},
		}
		w.agent.untested = map[int][]review.Untested{}
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{"a.go:3": sha("feat: implement X")}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Say so in the help."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].ID != "R3-F1" || !rev.Findings[0].ExemptReopen || rev.Findings[0].Exempt {
			t.Fatalf("round 3 findings = %+v, want R3-F1 exempt by the reopen rule", rev.Findings)
		}
		round3Commit := st.Reviewed
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("R3-F1"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("after the picked fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		fix := leadPrompt(t, w, "findings for you to fix")
		for _, want := range []string{
			"picked these\nfindings for you to fix, though they do not block (--block-on med):\n\n- R3-F1 [med] `a.go:3`: older med",
			review.PickedFixRules("origin/main", &review.Ready{Round: 3, Commit: round3Commit}, false),
		} {
			if !strings.Contains(fix, want) {
				t.Errorf("the picked fix prompt lacks %q:\n%s", want, fix)
			}
		}
		if len(w.prompts["reviewer"]) != 4 {
			t.Fatalf("reviewer prompts = %d, want 4", len(w.prompts["reviewer"]))
		}
		rp4 := w.prompts["reviewer"][3]
		i := strings.Index(rp4, "**Ledger.**")
		if i < 0 {
			t.Fatalf("round 4's review prompt has no ledger:\n%s", rp4)
		}
		if !strings.Contains(rp4[i:], "R3-F1 [med] `a.go:3`") {
			t.Errorf("round 4's ledger lacks R3-F1:\n%s", rp4[i:])
		}
	})
}

func TestKillAtEveryPointAfterAReopen(t *testing.T) {
	setup := func(t *testing.T, w *world) *run.Dir {
		t.Helper()
		d, st := readyRun(t, w)
		st.Limits.MaxRounds = 5
		moveMain(w)
		w.agent.findings = map[int][]review.Finding{
			2: belowTheGate[2],
			3: {{Severity: "med", Path: "a.go", Line: 3, What: "change bug",
				Trigger: "an empty input", Consequence: "it panics"}},
			4: {
				{Severity: "med", Path: "a.go", Line: 8, What: "base bug",
					Trigger: "an empty input", Consequence: "it panics"},
				{Severity: "low", Path: "b.go", Line: 4, What: "older low"},
			},
		}
		w.agent.untested = map[int][]review.Untested{}
		w.repo.mu.Lock()
		w.repo.blame = map[string]string{
			"a.go:3": sha("fix: round 2"),
			"a.go:8": mainMoved,
			"b.go:4": sha("feat: implement X"),
		}
		w.repo.mu.Unlock()
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("low"), "Keep the old flag as an alias."); err != nil {
			t.Fatal(err)
		}
		return d
	}
	lastVerdict := func(t *testing.T, d *run.Dir, prefix string) string {
		t.Helper()
		last := ""
		for _, e := range eventsOf(t, d, KindVerdict) {
			if strings.HasPrefix(e.Text, prefix) {
				last = e.Text
			}
		}
		if last == "" {
			t.Fatalf("no verdict event starts with %q", prefix)
		}
		return last
	}
	findingsWithoutNotes := func(t *testing.T, d *run.Dir, round int) *review.Reviewed {
		t.Helper()
		rev, err := readFindings(d, round)
		if err != nil {
			t.Fatal(err)
		}
		rev.Notes = ""
		return rev
	}

	var (
		baseline         *world
		baselineState    *run.State
		baseline3        *review.Reviewed
		baseline4        *review.Reviewed
		baselineMarkers  map[string]int
		baselineComment  string
		baselineVerdict  string
		baselineWarnings []string
		baselineProblem  string
		base             int
	)
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(t, w)
		base = len(w.points)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 4 {
			t.Fatalf("baseline: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		wantVerdict := "round 4: ready-to-merge (0 findings blocking, 1 not blocking after the reopen; checks: 1 pass)"
		if got := lastVerdict(t, d, "round 4:"); got != wantVerdict {
			t.Fatalf("baseline: round 4 verdict = %q, want %q", got, wantVerdict)
		}
		baseline4 = findingsWithoutNotes(t, d, 4)
		if len(baseline4.Findings) != 2 {
			t.Fatalf("baseline: round 4 findings = %+v, want 2", baseline4.Findings)
		}
		med, low := baseline4.Findings[0], baseline4.Findings[1]
		if med.ID != "R4-F1" || med.Older != review.OlderBase || !med.ExemptReopen {
			baselineProblem = fmt.Sprintf("baseline: med = %+v, want Older base and ExemptReopen true", med)
		}
		if low.ID != "R4-F2" || low.Older != review.OlderReviewed {
			t.Fatalf("baseline: low = %+v, want Older reviewed", low)
		}
		if st.Reopened == nil || st.Reopened.Round != 2 || st.Reopened.Commit != sha("fix: round 1") {
			t.Fatalf("baseline: Reopened = %+v, want round 2 at %s", st.Reopened, sha("fix: round 1"))
		}
		baseline = w
		baselineState = st
		baseline3 = findingsWithoutNotes(t, d, 3)
		baselineMarkers = w.gh.markers()
		baselineComment = commentOf(w, "round=4 kind=review")
		baselineVerdict = lastVerdict(t, d, "round 4:")
		baselineWarnings = roundWarnings(t, d)
	})
	if baseline == nil {
		return
	}
	points := baseline.points[base:]
	t.Logf("%d crash points after the reopen: %s", len(points), strings.Join(points, " "))
	for k := 1; k <= len(points); k++ {
		t.Run(fmt.Sprintf("%02d-%s", k, points[k-1]), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := setup(t, w)
				base := len(w.points)
				w.crashAt = base + k
				crashed, err := w.loop(t.Context(), d)
				if crashed == "" {
					t.Fatalf("no crash at point %d (err %v)", k, err)
				}
				w.crashAt = 0
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 4 {
					t.Fatalf("after a crash at %s: %s ready %v round %d: %s", crashed, st.Status, st.Ready, st.Round, st.Reason)
				}
				m, bm := w.gh.markers(), baselineMarkers
				for marker, n := range m {
					if n != 1 {
						t.Errorf("comment marker %s posted %d times after a crash at %s", marker, n, crashed)
					}
				}
				// A fix's comment marker names its turn, which changes when a
				// crash before the turn starts makes the resume use a new turn.
				withoutTurn := func(m map[string]int) map[string]int {
					out := map[string]int{}
					for marker, n := range m {
						if i := strings.LastIndex(marker, "-t"); i >= 0 {
							marker = marker[:i]
						}
						out[marker] += n
					}
					return out
				}
				if got, want := withoutTurn(m), withoutTurn(bm); !reflect.DeepEqual(got, want) {
					t.Errorf("comment markers after a crash at %s = %v, baseline %v", crashed, got, want)
				}
				if !reflect.DeepEqual(w.completed, baseline.completed) {
					t.Errorf("completed turns after a crash at %s = %v, baseline %v", crashed, w.completed, baseline.completed)
				}
				if got, want := strings.Join(w.repo.shas(), " "), strings.Join(baseline.repo.shas(), " "); got != want {
					t.Errorf("commits after a crash at %s = %s, baseline %s", crashed, got, want)
				}
				if !reflect.DeepEqual(st.Reopened, baselineState.Reopened) {
					t.Errorf("Reopened after a crash at %s = %+v, baseline %+v", crashed, st.Reopened, baselineState.Reopened)
				}
				if got := findingsWithoutNotes(t, d, 3); !reflect.DeepEqual(got, baseline3) {
					t.Errorf("round 3 findings after a crash at %s = %+v, baseline %+v", crashed, got, baseline3)
				}
				if got := findingsWithoutNotes(t, d, 4); !reflect.DeepEqual(got, baseline4) {
					t.Errorf("round 4 findings after a crash at %s = %+v, baseline %+v", crashed, got, baseline4)
				}
				if got := commentOf(w, "round=4 kind=review"); got != baselineComment {
					t.Errorf("round 4 review comment after a crash at %s =\n%s\nbaseline\n%s", crashed, got, baselineComment)
				}
				if got := lastVerdict(t, d, "round 4:"); got != baselineVerdict {
					t.Errorf("last round 4 verdict after a crash at %s = %q, baseline %q", crashed, got, baselineVerdict)
				}
				for _, warning := range roundWarnings(t, d) {
					if !slices.Contains(baselineWarnings, warning) {
						t.Errorf("warning after a crash at %s is not in the baseline: %q", crashed, warning)
					}
				}
			})
		})
	}
	if baselineProblem != "" {
		t.Errorf("%s", baselineProblem)
	}
}
