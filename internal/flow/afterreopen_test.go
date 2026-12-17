package flow

import (
	"testing"
	"testing/synctest"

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
