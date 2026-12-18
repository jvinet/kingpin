package flow

import (
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

func TestTheFixedPartSaysKingpinRunsARejectedCheckAgain(t *testing.T) {
	for _, want := range []string{
		"runs a failed check again when you reject its",
		"comment on a pull request, to run a check again, to remove the worktree",
	} {
		if !strings.Contains(kingpinDoes, want) {
			t.Errorf("kingpinDoes lacks %q", want)
		}
	}
	for _, bad := range []string{"a failed check again", "to run a check again"} {
		if strings.Contains(kingpinDoesNoPR, bad) {
			t.Errorf("kingpinDoesNoPR names %q", bad)
		}
	}
}

func TestTheCheckFixPromptTellsTheLeadNotToRunAChecksAgain(t *testing.T) {
	w := newWorld(t)
	d := w.newRun(func(st *run.State) {
		st.Step, st.Pushed, st.PR = StepCheckFix, sha("x"), &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
		st.Failing = []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: "https://github.com/o/r/actions/runs/11/job/1"}}
	})
	l, err := New(d, w.deps())
	if err != nil {
		t.Fatal(err)
	}
	p := l.checkFixPrompt()
	for _, want := range []string{
		"When you commit nothing at all, kingpin runs the failed jobs",
		"Do not run a check again yourself",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the check fix prompt lacks %q:\n%s", want, p)
		}
	}

	wc := newWorld(t)
	dc := wc.newRun(func(st *run.State) {
		st.Step, st.Pushed, st.PR = StepCheckFix, sha("x"), &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"}
		st.Failing = nil
		st.Conflict = sha("main")
	})
	lc, err := New(dc, wc.deps())
	if err != nil {
		t.Fatal(err)
	}
	cp := lc.checkFixPrompt()
	for _, bad := range []string{
		"When you commit nothing at all, kingpin runs the failed jobs",
		"Do not run a check again yourself",
	} {
		if strings.Contains(cp, bad) {
			t.Errorf("the conflict-only prompt names %q:\n%s", bad, cp)
		}
	}
}
