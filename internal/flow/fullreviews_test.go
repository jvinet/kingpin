package flow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// candidateFinding is C: a missing test on a.go:7, with no wrong behavior.
func candidateFinding() review.Finding {
	return review.Finding{
		Severity: "med", Path: "a.go", Line: 7,
		What:    "no test fails when the empty-list branch is broken",
		Trigger: "an empty list", Consequence: "a regression there goes unseen",
		MissingTest: true,
	}
}

// candidateUntested is C's untested path; the ./ is on purpose, to exercise
// review.FilePath.
func candidateUntested() []review.Untested {
	return []review.Untested{{Path: "./a.go", Line: 7, What: "the branch for an empty list", Finding: 1}}
}

// bugFinding is B: a finding that names wrong behavior, not only a missing test.
func bugFinding() review.Finding {
	return review.Finding{
		Severity: "med", Path: "b.go", Line: 2,
		What: "off by one", Trigger: "two items", Consequence: "one is dropped",
	}
}

func roundFindings(t *testing.T, d *run.Dir, round int) *review.Reviewed {
	t.Helper()
	rev, err := readFindings(d, round)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

// verdictText returns the text of the KindVerdict event that starts with prefix.
func verdictText(t *testing.T, d *run.Dir, prefix string) string {
	t.Helper()
	for _, e := range eventsOf(t, d, KindVerdict) {
		if strings.HasPrefix(e.Text, prefix) {
			return e.Text
		}
	}
	t.Fatalf("no verdict event starts with %q", prefix)
	return ""
}

// hasVerdictContaining reports whether a KindVerdict event's text contains sub.
func hasVerdictContaining(t *testing.T, d *run.Dir, sub string) bool {
	t.Helper()
	return slices.ContainsFunc(eventsOf(t, d, KindVerdict), func(e harness.Event) bool {
		return strings.Contains(e.Text, sub)
	})
}

// fullReviewsWarnings returns the text of each KindWarning event that mentions
// full_reviews.
func fullReviewsWarnings(t *testing.T, d *run.Dir) []string {
	t.Helper()
	var out []string
	for _, e := range eventsOf(t, d, KindWarning) {
		if strings.Contains(e.Text, "full_reviews") {
			out = append(out, e.Text)
		}
	}
	return out
}

// Within the default full_reviews rounds, a missing test blocks; the run then
// ends ready at round 3, and the rule made no git call.
func TestAFullRoundBlocksAMissingTest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		X, F1 := sha("feat: implement X"), sha("fix: round 1")
		w.agent.findings = map[int][]review.Finding{2: {candidateFinding()}}
		w.agent.untested = map[int][]review.Untested{2: candidateUntested()}
		w.repo.blame = map[string]string{"a.go:7": X}
		d := w.newRun(func(st *run.State) {
			st.Limits.FullReviews = 0
			st.Limits.MaxRounds = 3
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if text := verdictText(t, d, "round 2:"); !strings.Contains(text, "needs-work") {
			t.Errorf("round 2 verdict = %q, want needs-work", text)
		}
		rev := roundFindings(t, d, 2)
		if rev.Commit != F1 {
			t.Errorf("round 2 Commit = %q, want %q", rev.Commit, F1)
		}
		if len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" || rev.Findings[0].Exempt {
			t.Errorf("round 2 findings = %+v, want R2-F1 not exempt", rev.Findings)
		}
		if len(w.repo.blames) != 0 {
			t.Errorf("blames = %v, want none in a full round", w.repo.blames)
		}
	})
}

// After full_reviews, a new missing test on code the previous round's review
// read does not block: it is exempt, recorded so in findings.json, named in
// the review comment, and counted in the verdict, with no warning.
func TestAfterFullReviewsAMissingTestOnReviewedCodeDoesNotBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		X, F1, F2 := sha("feat: implement X"), sha("fix: round 1"), sha("fix: round 2")
		w.agent.findings = map[int][]review.Finding{2: {bugFinding()}, 3: {candidateFinding()}}
		w.agent.untested = map[int][]review.Untested{3: candidateUntested()}
		w.repo.blame = map[string]string{"a.go:7": X}
		d := w.newRun(func(st *run.State) {
			st.Limits.FullReviews = 0
			st.Limits.MaxRounds = 3
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev2, rev3 := roundFindings(t, d, 2), roundFindings(t, d, 3)
		if rev2.Commit != F1 || rev3.Commit != F2 {
			t.Errorf("commits round 2 %q, round 3 %q; want %q, %q", rev2.Commit, rev3.Commit, F1, F2)
		}
		if len(rev3.Findings) != 1 || rev3.Findings[0].ID != "R3-F1" || !rev3.Findings[0].Exempt {
			t.Fatalf("round 3 findings = %+v, want R3-F1 exempt", rev3.Findings)
		}
		wantBlames := []string{F2 + " a.go:7", F2 + " a.go:7"}
		if !slices.Equal(w.repo.blames, wantBlames) {
			t.Errorf("blames = %q, want %q", w.repo.blames, wantBlames)
		}
		body, err := os.ReadFile(filepath.Join(d.RoundDir(3), "review.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "(R3-F1, does not block)") {
			t.Errorf("round 3's review comment lacks the non-blocking note:\n%s", body)
		}
		if !strings.Contains(string(body), "Does not block: it is only a missing test, on code that round 2's review read, and round 3 is past --full-reviews 2.") {
			t.Errorf("round 3's review comment lacks the reason and --full-reviews:\n%s", body)
		}
		const wantVerdict = "round 3: ready-to-merge (0 findings blocking, 1 not blocking after --full-reviews 2; checks: 1 pass)"
		if got := verdictText(t, d, "round 3:"); got != wantVerdict {
			t.Errorf("round 3 verdict = %q, want %q", got, wantVerdict)
		}
		if warns := fullReviewsWarnings(t, d); len(warns) != 0 {
			t.Errorf("warnings mention full_reviews: %q", warns)
		}
	})
}

// A missing test on code changed since the previous round's review blocks,
// with no warning; on unchanged code it is exempt.
func TestAMissingTestOnChangedCodeBlocks(t *testing.T) {
	X, F1 := sha("feat: implement X"), sha("fix: round 1")
	extra := review.Untested{Path: "b.go", Line: 4, What: "the branch for two items", Finding: 1}
	for _, c := range []struct {
		name       string
		setup      func(w *world)
		wantExempt bool
	}{
		{
			name: "blamed on the fix commit",
			setup: func(w *world) {
				w.repo.blame = map[string]string{"a.go:7": F1}
			},
		},
		{
			name: "one of two places changed",
			setup: func(w *world) {
				w.agent.untested = map[int][]review.Untested{2: append(candidateUntested(), extra)}
				w.repo.blame = map[string]string{"a.go:7": X, "b.go:4": F1}
			},
		},
		{
			name: "both places on code the previous round read",
			setup: func(w *world) {
				w.agent.untested = map[int][]review.Untested{2: append(candidateUntested(), extra)}
				w.repo.blame = map[string]string{"a.go:7": X, "b.go:4": X}
			},
			wantExempt: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.findings = map[int][]review.Finding{2: {candidateFinding()}}
				w.agent.untested = map[int][]review.Untested{2: candidateUntested()}
				w.repo.blame = map[string]string{"a.go:7": X}
				c.setup(w)
				d := w.newRun(func(st *run.State) {
					st.Limits.FullReviews = 1
					st.Limits.MaxRounds = 2
				})
				st := mustLoop(t, w, d)
				rev := roundFindings(t, d, 2)
				if len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" {
					t.Fatalf("round 2 findings = %+v", rev.Findings)
				}
				if c.wantExempt {
					if st.Status != run.Ended || !st.Ready || st.Round != 2 {
						t.Errorf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
					}
					if !rev.Findings[0].Exempt {
						t.Error("R2-F1 is not exempt")
					}
					return
				}
				if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work") {
					t.Errorf("status %s: %q, want stopped at round 2 is needs-work", st.Status, st.Reason)
				}
				if rev.Findings[0].Exempt {
					t.Error("R2-F1 is exempt, want it blocking")
				}
				if warns := fullReviewsWarnings(t, d); len(warns) != 0 {
					t.Errorf("changed code warned as cannot tell: %q", warns)
				}
			})
		})
	}
}

// A finding that re-lists an earlier finding is not a new missing test.
func TestARelistedMissingTestBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		X := sha("feat: implement X")
		c := candidateFinding()
		c.Previous = "R1-F1"
		w.agent.findings = map[int][]review.Finding{2: {c}}
		w.agent.untested = map[int][]review.Untested{2: candidateUntested()}
		w.repo.blame = map[string]string{"a.go:7": X}
		d := w.newRun(func(st *run.State) {
			st.Limits.FullReviews = 1
			st.Limits.MaxRounds = 2
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work") {
			t.Fatalf("status %s: %q, want stopped at round 2 is needs-work", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 2)
		if len(rev.Findings) != 1 || rev.Findings[0].Exempt {
			t.Errorf("round 2 findings = %+v, want R2-F1 blocking", rev.Findings)
		}
	})
}

// A finding that is not only a missing test blocks.
func TestAFindingThatIsNotOnlyAMissingTestBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		X := sha("feat: implement X")
		c := candidateFinding()
		c.MissingTest = false
		w.agent.findings = map[int][]review.Finding{2: {c}}
		w.agent.untested = map[int][]review.Untested{2: candidateUntested()}
		w.repo.blame = map[string]string{"a.go:7": X}
		d := w.newRun(func(st *run.State) {
			st.Limits.FullReviews = 1
			st.Limits.MaxRounds = 2
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work") {
			t.Fatalf("status %s: %q, want stopped at round 2 is needs-work", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 2)
		if len(rev.Findings) != 1 || rev.Findings[0].Exempt {
			t.Errorf("round 2 findings = %+v, want R2-F1 blocking", rev.Findings)
		}
	})
}

// round1Commit makes round 2's reviewer prompt rewrite round 1's findings.json
// with commit as its Commit, once, and then let the script answer.
func round1Commit(t *testing.T, w *world, d *run.Dir, commit string) {
	done := false
	w.agent.override = func(role, prompt string) (string, bool, bool) {
		if role != profile.Reviewer || !strings.Contains(prompt, "round 2") || done {
			return "", false, false
		}
		done = true
		rev, err := readFindings(d, 1)
		if err != nil {
			t.Fatal(err)
		}
		rev.Commit = commit
		if err := d.WriteJSON(filepath.Join(d.RoundDir(1), "findings.json"), rev); err != nil {
			t.Fatal(err)
		}
		return "", false, false
	}
}

// When kingpin cannot tell whether the finding is on code the previous
// round's review read, it blocks and kingpin warns.
func TestWhenKingpinCannotTellAFindingBlocks(t *testing.T) {
	X := sha("feat: implement X")
	for _, c := range []struct {
		name   string
		reason string
		setup  func(t *testing.T, w *world, d *run.Dir)
	}{
		{
			name:   "the finding names no line",
			reason: "it names no line in a.go",
			setup: func(_ *testing.T, w *world, _ *run.Dir) {
				f := candidateFinding()
				f.Line = 0
				w.agent.findings = map[int][]review.Finding{2: {f}}
			},
		},
		{
			name:   "its untested entry names no line",
			reason: "it names no line in ./a.go",
			setup: func(_ *testing.T, w *world, _ *run.Dir) {
				w.agent.untested = map[int][]review.Untested{2: {
					{Path: "./a.go", Line: 0, What: "the branch for an empty list", Finding: 1},
				}}
			},
		},
		{
			name:   "git does not know the line",
			reason: "no such line a.go:7",
			setup: func(_ *testing.T, w *world, _ *run.Dir) {
				w.repo.blame = map[string]string{}
			},
		},
		{
			name:   "round 1 recorded no commit",
			reason: "the commit round 1's review read is not recorded",
			setup: func(t *testing.T, w *world, d *run.Dir) {
				round1Commit(t, w, d, "")
			},
		},
		{
			name:   "round 1's commit is not in this review's history",
			reason: "is not in the history of",
			setup: func(t *testing.T, w *world, d *run.Dir) {
				round1Commit(t, w, d, sha("elsewhere"))
			},
		},
		{
			name:   "git blame fails",
			reason: "git blame failed",
			setup: func(_ *testing.T, w *world, _ *run.Dir) {
				w.repo.blameErr = errors.New("git blame failed")
			},
		},
		{
			name:   "git merge-base fails on the previous review's commit",
			reason: "git merge-base failed",
			setup: func(_ *testing.T, w *world, _ *run.Dir) {
				// a line blamed on the base commit, which every commit holds, so the per-place merge-base call cannot fail: only the call on the previous review's commit can.
				w.repo.blame = map[string]string{"a.go:7": sha("base")}
				w.repo.ancestorErrFor = X
				w.repo.ancestorErr = errors.New("git merge-base failed")
			},
		},
		{
			name:   "round 1's review cannot be read",
			reason: "reading round 1's review",
			setup: func(t *testing.T, w *world, d *run.Dir) {
				done := false
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					if role != profile.Reviewer || !strings.Contains(prompt, "round 2") || done {
						return "", false, false
					}
					done = true
					if err := os.Remove(filepath.Join(d.RoundDir(1), "findings.json")); err != nil {
						t.Fatal(err)
					}
					return "", false, false
				}
			},
		},
		{
			name:   "git merge-base fails on a blamed commit",
			reason: "git merge-base failed",
			setup: func(_ *testing.T, w *world, _ *run.Dir) {
				w.repo.blame = map[string]string{"a.go:7": sha("fix: round 1")}
				w.repo.ancestorErrFor = sha("fix: round 1")
				w.repo.ancestorErr = errors.New("git merge-base failed")
			},
		},
		{
			name:   "the finding names no line, and git blame fails",
			reason: "it names no line in a.go",
			setup: func(_ *testing.T, w *world, _ *run.Dir) {
				f := candidateFinding()
				f.Line = 0
				w.agent.findings = map[int][]review.Finding{2: {f}}
				w.repo.blameErr = errors.New("git blame failed")
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.findings = map[int][]review.Finding{2: {candidateFinding()}}
				w.agent.untested = map[int][]review.Untested{2: candidateUntested()}
				w.repo.blame = map[string]string{"a.go:7": X}
				d := w.newRun(func(st *run.State) {
					st.Limits.FullReviews = 1
					st.Limits.MaxRounds = 2
				})
				c.setup(t, w, d)
				st := mustLoop(t, w, d)
				if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work") {
					t.Fatalf("status %s: %q, want stopped at round 2 is needs-work", st.Status, st.Reason)
				}
				rev := roundFindings(t, d, 2)
				if len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" || rev.Findings[0].Exempt {
					t.Errorf("round 2 findings = %+v, want R2-F1 blocking", rev.Findings)
				}
				warns := eventsOf(t, d, KindWarning)
				if !slices.ContainsFunc(warns, func(e harness.Event) bool {
					return strings.Contains(e.Text, "the full_reviews rule does not apply to R2-F1") &&
						strings.Contains(e.Text, c.reason)
				}) {
					t.Errorf("no warning that the full_reviews rule does not apply to R2-F1 with %q: %v", c.reason, warns)
				}
			})
		})
	}
}

// A full_reviews at or above --max-rounds makes every round a full one,
// including the review of a fix after a reopen past --max-rounds.
func TestFullReviewsAtOrAboveMaxRoundsHoldsAfterAReopen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		X := sha("feat: implement X")
		w.agent.findings = map[int][]review.Finding{
			2: {{Severity: "low", Path: "a.go", Line: 5, What: "stale comment"}},
			3: {candidateFinding()},
		}
		w.agent.untested = map[int][]review.Untested{3: candidateUntested()}
		w.repo.blame = map[string]string{"a.go:7": X}
		d := w.newRun(func(st *run.State) {
			st.Limits.FullReviews = 2
			st.Limits.MaxRounds = 2
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("R2-F1"), ""); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %q, want ready in round 3", st.Status, st.Ready, st.Round, st.Reason)
		}
		if got := verdictText(t, d, "round 3:"); !strings.Contains(got, "1 not blocking after the reopen") {
			t.Errorf("round 3's verdict = %q, want the reopen count", got)
		}
		rev := roundFindings(t, d, 3)
		if len(rev.Findings) != 1 || rev.Findings[0].ID != "R3-F1" ||
			!rev.Findings[0].ExemptReopen || rev.Findings[0].Exempt || rev.Findings[0].Older != review.OlderReviewed {
			t.Errorf("round 3 findings = %+v, want R3-F1 exempt by the reopen rule, not full_reviews", rev.Findings)
		}
		if !slices.ContainsFunc(w.repo.blames, func(b string) bool { return strings.HasSuffix(b, " a.go:7") }) {
			t.Errorf("blames = %v, want a blame of a.go:7 by the reopen rule", w.repo.blames)
		}
	})
}

// A line changed since the previous review settles it: the finding blocks,
// and kingpin does not go on to a place it cannot tell, nor warn.
func TestAChangedLineBlocksWithNoWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		F1 := sha("fix: round 1")
		w.agent.findings = map[int][]review.Finding{2: {candidateFinding()}}
		w.agent.untested = map[int][]review.Untested{2: {
			{Path: "./a.go", Line: 7, What: "the branch for an empty list", Finding: 1},
			{Path: "./a.go", Line: 0, What: "the empty-list guard", Finding: 1},
		}}
		w.repo.blame = map[string]string{"a.go:7": F1}
		d := w.newRun(func(st *run.State) {
			st.Limits.FullReviews = 1
			st.Limits.MaxRounds = 2
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work") {
			t.Fatalf("status %s: %q, want stopped at round 2 is needs-work", st.Status, st.Reason)
		}
		rev := roundFindings(t, d, 2)
		if len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" || rev.Findings[0].Exempt {
			t.Errorf("round 2 findings = %+v, want R2-F1 blocking", rev.Findings)
		}
		if warns := fullReviewsWarnings(t, d); len(warns) != 0 {
			t.Errorf("warnings mention full_reviews: %q", warns)
		}
	})
}

// Only the candidate of a round is exempt, not a bug beside it or a re-listed
// missing test beside it.
func TestOnlyTheCandidateOfARoundIsExempt(t *testing.T) {
	X, F1 := sha("feat: implement X"), sha("fix: round 1")
	relisted := review.Finding{
		Severity: "med", Path: "a.go", Line: 9,
		What: "no test fails when the retry is broken", Trigger: "a retry",
		Consequence: "a regression there goes unseen", MissingTest: true, Previous: "R1-F1",
	}
	for _, c := range []struct {
		name       string
		findings   []review.Finding
		untested   []review.Untested
		blame      map[string]string
		wantFirst  bool
		wantSecond bool
	}{
		{
			name:     "a bug beside a candidate",
			findings: []review.Finding{bugFinding(), candidateFinding()},
			untested: func() []review.Untested {
				u := candidateUntested()
				u[0].Finding = 2
				return u
			}(),
			blame:      map[string]string{"a.go:7": X, "b.go:2": X},
			wantFirst:  false,
			wantSecond: true,
		},
		{
			name:       "a re-listed missing test beside a candidate",
			findings:   []review.Finding{candidateFinding(), relisted},
			untested:   append(candidateUntested(), review.Untested{Path: "a.go", Line: 9, What: "the retry path", Finding: 2}),
			blame:      map[string]string{"a.go:7": X, "a.go:9": X},
			wantFirst:  true,
			wantSecond: false,
		},
		{
			name:     "a bug's untested entry on a changed line, beside a candidate",
			findings: []review.Finding{bugFinding(), candidateFinding()},
			untested: []review.Untested{
				{Path: "b.go", Line: 2, What: "the off-by-one path", Finding: 1},
				{Path: "./a.go", Line: 7, What: "the branch for an empty list", Finding: 2},
			},
			blame:      map[string]string{"a.go:7": X, "b.go:2": F1},
			wantFirst:  false,
			wantSecond: true,
		},
		{
			name:     "an entry that is no finding, on a changed line, beside a candidate",
			findings: []review.Finding{bugFinding(), candidateFinding()},
			untested: []review.Untested{
				{Path: "./a.go", Line: 7, What: "the branch for an empty list", Finding: 2},
				{Path: "a.go", Line: 3, What: "the nil guard", Why: "no input reaches it"},
			},
			blame:      map[string]string{"a.go:7": X, "a.go:3": F1},
			wantFirst:  false,
			wantSecond: true,
		},
		{
			name:     "an entry that is no finding and names no line, beside a candidate",
			findings: []review.Finding{bugFinding(), candidateFinding()},
			untested: []review.Untested{
				{Path: "./a.go", Line: 7, What: "the branch for an empty list", Finding: 2},
				{Path: "a.go", Line: 0, What: "the nil guard", Why: "no input reaches it"},
			},
			blame:      map[string]string{"a.go:7": X},
			wantFirst:  false,
			wantSecond: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.findings = map[int][]review.Finding{2: c.findings}
				w.agent.untested = map[int][]review.Untested{2: c.untested}
				w.repo.blame = c.blame
				d := w.newRun(func(st *run.State) {
					st.Limits.FullReviews = 1
					st.Limits.MaxRounds = 2
				})
				st := mustLoop(t, w, d)
				if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work") {
					t.Fatalf("status %s: %q, want stopped at round 2 is needs-work", st.Status, st.Reason)
				}
				rev := roundFindings(t, d, 2)
				if len(rev.Findings) != 2 || rev.Findings[0].ID != "R2-F1" || rev.Findings[1].ID != "R2-F2" {
					t.Fatalf("round 2 findings = %+v", rev.Findings)
				}
				if rev.Findings[0].Exempt != c.wantFirst || rev.Findings[1].Exempt != c.wantSecond {
					t.Errorf("round 2 Exempt = [%v, %v], want [%v, %v]",
						rev.Findings[0].Exempt, rev.Findings[1].Exempt, c.wantFirst, c.wantSecond)
				}
				if warns := fullReviewsWarnings(t, d); len(warns) != 0 {
					t.Errorf("warnings mention full_reviews: %q", warns)
				}
			})
		})
	}
}

// Without a candidate (a missing test that re-lists no earlier finding), the
// rule returns before its first git call: the loop makes the same calls as in
// a full round.
func TestARoundWithNoCandidateMakesNoRuleGitCall(t *testing.T) {
	relisted := review.Finding{
		Severity: "med", Path: "a.go", Line: 9,
		What: "no test fails when the retry is broken", Trigger: "a retry",
		Consequence: "a regression there goes unseen", MissingTest: true, Previous: "R1-F1",
	}
	runOnce := func(t *testing.T, full int, findings []review.Finding, untested []review.Untested, blame map[string]string) (ancestors, blames []string) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.gh.checksFor = passing
			w.agent.findings = map[int][]review.Finding{2: findings}
			if untested != nil {
				w.agent.untested = map[int][]review.Untested{2: untested}
			}
			w.repo.blame = blame
			d := w.newRun(func(st *run.State) {
				st.Limits.FullReviews = full
				st.Limits.MaxRounds = 2
			})
			st := mustLoop(t, w, d)
			if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work") {
				t.Fatalf("full %d: status %s: %q, want stopped at round 2 is needs-work", full, st.Status, st.Reason)
			}
			ancestors = append([]string(nil), w.repo.ancestors...)
			blames = append([]string(nil), w.repo.blames...)
		})
		return ancestors, blames
	}
	for _, c := range []struct {
		name     string
		findings []review.Finding
		untested []review.Untested
		blame    map[string]string
	}{
		{
			name:     "a bug alone",
			findings: []review.Finding{bugFinding()},
		},
		{
			name:     "a missing test that re-lists an earlier finding",
			findings: []review.Finding{relisted},
			untested: []review.Untested{{Path: "a.go", Line: 9, What: "the retry path", Finding: 1}},
			blame:    map[string]string{"a.go:9": sha("feat: implement X")},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ancestors1, blames1 := runOnce(t, 1, c.findings, c.untested, c.blame)
			ancestors2, blames2 := runOnce(t, 2, c.findings, c.untested, c.blame)
			if len(blames1) != 0 || len(blames2) != 0 {
				t.Errorf("blames: full 1 %v, full 2 %v; want none", blames1, blames2)
			}
			if !slices.Equal(ancestors1, ancestors2) {
				t.Errorf("ancestors differ: full 1 %v, full 2 %v", ancestors1, ancestors2)
			}
		})
	}
}

// An exempt finding below the gate stays below the gate in the fix prompt: no
// exempt heading and no exempt reason, and not counted among the verdict's
// exempt findings.
func TestAnExemptFindingBelowTheGateIsListedAsBelowTheGate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		X := sha("feat: implement X")
		l := review.Finding{Severity: "low", Path: "a.go", Line: 7,
			What: "no test fails when the empty-list branch is broken", MissingTest: true}
		w.agent.findings = map[int][]review.Finding{2: {bugFinding(), l}}
		w.agent.untested = map[int][]review.Untested{2: {
			{Path: "./a.go", Line: 7, What: "the branch for an empty list", Finding: 2},
		}}
		w.repo.blame = map[string]string{"a.go:7": X}
		d := w.newRun(func(st *run.State) {
			st.Limits.FullReviews = 1
			st.Limits.MaxRounds = 3
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 2)
		if len(rev.Findings) != 2 || rev.Findings[1].ID != "R2-F2" || !rev.Findings[1].Exempt {
			t.Fatalf("round 2 findings = %+v, want R2-F2 exempt", rev.Findings)
		}
		const wantVerdict = "round 2: needs-work (1 finding blocking; checks: 1 pass)"
		if got := verdictText(t, d, "round 2:"); got != wantVerdict {
			t.Errorf("round 2 verdict = %q, want %q", got, wantVerdict)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings (round 2)")
		want := "\nThese findings rank below the gate:\n\n- R2-F2 [low] `a.go:7`: "
		if !strings.Contains(fix, want) {
			t.Errorf("round 2's fix prompt lacks %q:\n%s", want, fix)
		}
		for _, not := range []string{"or do not block", "It does not block"} {
			if strings.Contains(fix, not) {
				t.Errorf("round 2's fix prompt mentions %q:\n%s", not, fix)
			}
		}
	})
}

// An exempt finding is below the gate in the fix: listed with the findings
// below the gate, saying why it is there; the next ledger leaves it out.
// The review comment names the run's --full-reviews, 1, not the default.
func TestAnExemptFindingIsBelowTheGateInTheFix(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		X := sha("feat: implement X")
		b, c := bugFinding(), candidateFinding()
		untested := candidateUntested()
		untested[0].Finding = 2
		w.agent.findings = map[int][]review.Finding{2: {b, c}}
		w.agent.untested = map[int][]review.Untested{2: untested}
		w.repo.blame = map[string]string{"a.go:7": X}
		d := w.newRun(func(st *run.State) {
			st.Limits.FullReviews = 1
			st.Limits.MaxRounds = 3
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 2)
		if len(rev.Findings) != 2 || rev.Findings[0].ID != "R2-F1" || rev.Findings[0].Exempt ||
			rev.Findings[1].ID != "R2-F2" || !rev.Findings[1].Exempt {
			t.Fatalf("round 2 findings = %+v, want R2-F1 blocking and R2-F2 exempt", rev.Findings)
		}
		const wantVerdict = "round 2: needs-work (1 finding blocking, 1 not blocking after --full-reviews 1; checks: 1 pass)"
		if got := verdictText(t, d, "round 2:"); got != wantVerdict {
			t.Errorf("round 2 verdict = %q, want %q", got, wantVerdict)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings (round 2)")
		for _, want := range []string{
			"block the merge:\n\n- R2-F1 [med] `b.go:2`: off by one",
			"\nThese findings rank below the gate, or do not block:\n\n- R2-F2 [med] `a.go:7`: " + c.What +
				" Trigger: " + c.Trigger + " Consequence: " + c.Consequence +
				" It does not block: it is only a missing test, on code that round 1's review read, and round 2 is past --full-reviews 1.\n",
			review.FixRules("origin/main", nil, "med", false),
		} {
			if !strings.Contains(fix, want) {
				t.Errorf("round 2's fix prompt lacks %q:\n%s", want, fix)
			}
		}
		if !slices.ContainsFunc(eventsOf(t, d, KindTurn), func(e harness.Event) bool {
			return e.Role == profile.Lead && e.Text == "fix round 2's findings (R2-F1), and end with fixed"
		}) {
			t.Error("no lead turn is for fixing only R2-F1")
		}
		if slices.ContainsFunc(w.prompts[profile.Lead], func(p string) bool {
			return strings.Contains(p, "R2-F1, R2-F2")
		}) {
			t.Error("a lead prompt names both R2-F1 and R2-F2")
		}
		reviewer3 := w.prompts[profile.Reviewer][2]
		i := strings.Index(reviewer3, "**Ledger.**")
		if i < 0 {
			t.Fatalf("round 3's reviewer prompt has no ledger:\n%s", reviewer3)
		}
		ledger := reviewer3[i:]
		if !strings.Contains(ledger, "R2-F1 [med]") || strings.Contains(ledger, "R2-F2") {
			t.Errorf("round 3's ledger:\n%s", ledger)
		}
		body, err := os.ReadFile(filepath.Join(d.RoundDir(2), "review.md"))
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(body), "and round 2 is past --full-reviews 1."); n != 2 {
			t.Errorf("round 2's review comment names --full-reviews 1 %d times, want 2:\n%s", n, body)
		}
	})
}

// After a ready verdict, a person can pick an exempt finding: the fix prompt
// says it does not block, and the next review's ledger checks it.
func TestAPersonCanPickAnExemptFinding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		X := sha("feat: implement X")
		w.agent.findings = map[int][]review.Finding{2: {candidateFinding()}}
		w.agent.untested = map[int][]review.Untested{2: candidateUntested()}
		w.repo.blame = map[string]string{"a.go:7": X}
		d := w.newRun(func(st *run.State) { st.Limits.FullReviews = 1 })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 {
			t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		rev := roundFindings(t, d, 2)
		if len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" || !rev.Findings[0].Exempt {
			t.Fatalf("round 2 findings = %+v, want R2-F1 exempt", rev.Findings)
		}
		readyCommit := st.Reviewed
		picked, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("R2-F1"), "")
		if err != nil {
			t.Fatal(err)
		}
		if got := ids(picked.Picked); !slices.Equal(got, []string{"R2-F1"}) {
			t.Errorf("picked = %v, want [R2-F1]", got)
		}
		re := eventsOf(t, d, KindReopened)
		if len(re) != 1 || !strings.Contains(re[0].Text, "picked R2-F1 [med] from round 2's review, which did not block (--block-on med)") {
			t.Errorf("reopen events = %+v", re)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 3 {
			t.Fatalf("after the picked fix: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
		}
		fix := leadPrompt(t, w, "findings for you to fix")
		for _, want := range []string{
			"picked these\nfindings for you to fix, though they do not block (--block-on med):\n\n- R2-F1 [med] `a.go:7`",
			review.PickedFixRules("origin/main", &review.Ready{Round: 2, Commit: readyCommit}, false),
		} {
			if !strings.Contains(fix, want) {
				t.Errorf("the fix prompt lacks %q:\n%s", want, fix)
			}
		}
		if strings.Contains(fix, "block the merge") {
			t.Errorf("the picked fix prompt says findings block the merge:\n%s", fix)
		}
		reviewer3 := w.prompts[profile.Reviewer][2]
		i := strings.Index(reviewer3, "**Ledger.**")
		if i < 0 {
			t.Fatalf("round 3's reviewer prompt has no ledger:\n%s", reviewer3)
		}
		if !strings.Contains(reviewer3[i:], "R2-F1 [med]") {
			t.Errorf("round 3's ledger lacks R2-F1:\n%s", reviewer3[i:])
		}
		var comment string
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, "round=2 kind=fix-") {
				comment = c.Body
			}
		}
		if !strings.Contains(comment, "| R2-F1 | fixed in") {
			t.Errorf("round 2's fix comment:\n%s", comment)
		}
	})
}

// A reopen lists an exempt finding the person did not pick under the person's
// heading, not with the findings below the gate.
func TestAReopenListsAnUnpickedExemptFindingAsLeftAlone(t *testing.T) {
	low := review.Finding{Severity: "low", Path: "b.go", Line: 2, What: "a stale comment", Trigger: "reading it", Consequence: "a wrong belief"}
	for _, c := range []struct {
		name    string
		picks   []string
		request string
		mark    string
	}{
		{name: "picked another finding", picks: SplitPicks("R2-F2"), mark: "findings for you to fix"},
		{name: "a request alone", picks: SplitPicks("none"), request: "rename the helper", mark: "## Step: do what a person asked (round 2)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				X := sha("feat: implement X")
				w.agent.findings = map[int][]review.Finding{2: {candidateFinding(), low}}
				w.agent.untested = map[int][]review.Untested{2: candidateUntested()}
				w.repo.blame = map[string]string{"a.go:7": X}
				d := w.newRun(func(st *run.State) { st.Limits.FullReviews = 1 })
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 2 {
					t.Fatalf("status %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
				}
				rev := roundFindings(t, d, 2)
				if len(rev.Findings) != 2 || rev.Findings[0].ID != "R2-F1" || rev.Findings[0].Severity != "med" ||
					rev.Findings[1].ID != "R2-F2" || rev.Findings[1].Severity != "low" {
					t.Fatalf("round 2 findings = %+v, want med R2-F1 and low R2-F2", rev.Findings)
				}
				if !rev.Findings[0].Exempt {
					t.Fatal("R2-F1 is not exempt")
				}
				if _, err := Reopen(t.Context(), d, st, w.deps(), c.picks, c.request); err != nil {
					t.Fatal(err)
				}
				if st = mustLoop(t, w, d); st.Status != run.Ended || !st.Ready || st.Round != 3 {
					t.Fatalf("after the reopen: %s ready %v round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
				}
				fix := leadPrompt(t, w, c.mark)
				if want := "\nThe person left these findings as they are. Do not fix them:\n\n- R2-F1 [med] `a.go:7`"; !strings.Contains(fix, want) {
					t.Errorf("the fix prompt lacks %q:\n%s", want, fix)
				}
				if strings.Contains(fix, "or do not block") {
					t.Errorf("the fix prompt says findings do not block:\n%s", fix)
				}
			})
		})
	}
}

// A full_reviews limit at or above max_rounds makes every review a full one:
// no git call, and the missing test blocks.
func TestFullReviewsAtOrAboveMaxRoundsKeepsEveryRoundFull(t *testing.T) {
	for _, full := range []int{2, 3} {
		t.Run(fmt.Sprintf("full_reviews %d", full), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				X := sha("feat: implement X")
				w.agent.findings = map[int][]review.Finding{2: {candidateFinding()}}
				w.agent.untested = map[int][]review.Untested{2: candidateUntested()}
				w.repo.blame = map[string]string{"a.go:7": X}
				d := w.newRun(func(st *run.State) {
					st.Limits.FullReviews = full
					st.Limits.MaxRounds = 2
				})
				st := mustLoop(t, w, d)
				if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "round 2 is needs-work") {
					t.Fatalf("status %s: %q, want stopped at round 2 is needs-work", st.Status, st.Reason)
				}
				rev := roundFindings(t, d, 2)
				if len(rev.Findings) != 1 || rev.Findings[0].Exempt {
					t.Errorf("round 2 findings = %+v, want R2-F1 blocking", rev.Findings)
				}
				if len(w.repo.blames) != 0 {
					t.Errorf("blames = %v, want none in a full round", w.repo.blames)
				}
			})
		})
	}
}
