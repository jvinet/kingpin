package flow

import (
	"slices"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// The round's findings.json keeps the reviewer's list of changed behaviors in
// order, with each entry's fields, including the place of the finding it names
// after the findings are sorted.
func TestFindingsJSONKeepsTheChangedBehaviors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {{Severity: "low", Path: "a.go", Line: 9, What: "stale comment"}}}
		w.agent.behaviors = map[int][]review.Behavior{1: {
			{Path: "a.go", Line: 3, What: "x", Stated: "issue"},
			{Path: "a.go", Line: 4, What: "y", Finding: 1},
		}}
		d := w.newRun(nil)
		if st := mustLoop(t, w, d); st.Status != run.Ended || st.Round != 1 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		rev, err := readFindings(d, 1)
		if err != nil {
			t.Fatal(err)
		}
		want := []review.Behavior{
			{Path: "a.go", Line: 3, What: "x", Stated: "issue"},
			{Path: "a.go", Line: 4, What: "y", Finding: 1},
		}
		if !slices.Equal(rev.Behaviors, want) {
			t.Errorf("findings.json: the changed behaviors are %+v, want %+v", rev.Behaviors, want)
		}
	})
}
