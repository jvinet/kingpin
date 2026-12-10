package flow

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/pinpredict/kingpin/internal/review"
	"github.com/pinpredict/kingpin/internal/run"
)

// reviewComments are the review comments kingpin posted, in order.
func reviewComments(w *world) []string {
	var out []string
	for _, c := range w.gh.comments {
		if strings.Contains(c.Body, "kind=review ") {
			out = append(out, c.Body)
		}
	}
	return out
}

// The lead that fixes a round's findings gets every untested path the review
// lists, not only the ones the reviewer raised as findings: the rest come
// with the reviewer's reasons, so that one fix can close every gap the review
// saw. The review comment lists them all, each with its finding or its
// reason, and so does the round's findings.json.
func TestAFixIsGivenEveryUntestedPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		// The reviewer lists its low finding first: kingpin sorts the med one
		// ahead of it, so the untested path's "finding": 2 is R1-F1.
		w.agent.findings = map[int][]review.Finding{
			1: {
				{Severity: "low", Path: "a.go", Line: 9, What: "stale comment"},
				{Severity: "med", Path: "a.go", Line: 3, What: "nothing tests an empty input", Trigger: "empty input", Consequence: "a regression there goes unseen"},
			},
			2: {},
		}
		w.agent.untested = map[int][]review.Untested{1: {
			{Path: "a.go", Line: 3, What: "the branch for an empty input", Finding: 2},
			{Path: "a.go", Line: 20, What: "the guard against a closed channel", Why: "no caller\ncloses it"},
		}}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings")
		if want := "\nThese findings rank below the gate:\n\n- R1-F2 [low] `a.go:9`: stale comment\n" +
			"\nThe reviewer lists these code paths as untested, and says why each is not a\n" +
			"finding. They need no entry in your status:\n\n" +
			"- `a.go:20`: the guard against a closed channel. Not a finding: no caller closes it\n\n"; !strings.Contains(fix, want) {
			t.Errorf("the fix prompt does not list the untested path that is no finding:\n%s", fix)
		}
		if strings.Contains(fix, "the branch for an empty input") {
			t.Errorf("the fix prompt lists an untested path that is a finding a second time:\n%s", fix)
		}
		posted := reviewComments(w)
		if want := "\n### Untested paths\n\n" +
			"- `a.go:3`: the branch for an empty input: R1-F1 [med]\n" +
			"- `a.go:20`: the guard against a closed channel: not a finding: no caller closes it\n"; len(posted) != 2 || !strings.Contains(posted[0], want) {
			t.Errorf("round 1's review comment does not list the untested paths:\n%s", strings.Join(posted, "\n----\n"))
		}
		if len(posted) == 2 && (strings.Contains(posted[1], "Untested paths") || !strings.Contains(posted[1], "code paths 3 (untested 0).")) {
			t.Errorf("round 2's review, with no untested path:\n%s", posted[1])
		}
		var saved review.Reviewed
		if err := d.ReadJSON(filepath.Join(d.RoundDir(1), "findings.json"), &saved); err != nil {
			t.Fatal(err)
		}
		if f, ok := saved.FindingOf(saved.Untested[0]); len(saved.Untested) != 2 || !ok || f.ID != "R1-F1" {
			t.Errorf("findings.json: the untested paths %+v, the first's finding %+v", saved.Untested, f)
		}
	})
}

// A fix with nothing untested beside its findings is not told of any.
func TestAFixWithNoUntestedPathBesideItsFindings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.untested = map[int][]review.Untested{1: {{Path: "a.go", Line: 3, What: "the nil map", Finding: 1}}}
		d := w.newRun(nil)
		if st := mustLoop(t, w, d); st.Status != run.Ended {
			t.Fatalf("%s %q", st.Status, st.Reason)
		}
		if fix := leadPrompt(t, w, "## Step: fix the review's findings"); strings.Contains(fix, "The reviewer lists these code paths as untested") {
			t.Errorf("the fix prompt speaks of untested paths, and the review's only one is a finding:\n%s", fix)
		}
	})
}
