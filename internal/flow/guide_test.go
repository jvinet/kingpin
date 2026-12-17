package flow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

func implementPromptOf(t *testing.T, w *world) string {
	t.Helper()
	for _, p := range w.prompts[profile.Lead] {
		if strings.Contains(p, "## Step: Implement") {
			return p
		}
	}
	t.Fatal("no Implement prompt")
	return ""
}

func TestTheReviewQuotesTheBaseBranchsGuide(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		w.repo.files = map[string]string{
			"origin/main:REVIEW.md": "Check the base rule.",
			"HEAD:REVIEW.md":        "Check the PR's rule.",
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 1 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		reviewer := w.prompts[profile.Reviewer][0]
		if !strings.Contains(reviewer, "> Check the base rule.") {
			t.Errorf("the reviewer's prompt does not quote the base branch's guide:\n%s", reviewer)
		}
		if strings.Contains(reviewer, "Check the PR's rule.") {
			t.Errorf("the reviewer's prompt quotes the PR's guide:\n%s", reviewer)
		}
		if len(w.repo.fileAts) == 0 {
			t.Error("the loop never read the guide")
		}
		for _, at := range w.repo.fileAts {
			if at != "origin/main:REVIEW.md" {
				t.Errorf("FileAt called for %q, want origin/main:REVIEW.md", at)
			}
		}
		if impl := implementPromptOf(t, w); !strings.Contains(impl, "`git show origin/main:REVIEW.md`") {
			t.Errorf("the implement prompt does not tell the lead to read the guide:\n%s", impl)
		}
	})
}

func TestThereIsNoGuideWhenTheBaseHasNone(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
	}{
		{name: "a PR that adds the file", files: map[string]string{"HEAD:REVIEW.md": "Check the PR's rule."}},
		{name: "a blank guide on the base", files: map[string]string{"origin/main:REVIEW.md": " \n\t "}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.findings = map[int][]review.Finding{1: {}}
				w.repo.files = c.files
				d := w.newRun(nil)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || st.Round != 1 {
					t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
				}
				if impl := implementPromptOf(t, w); strings.Contains(impl, "REVIEW.md") {
					t.Errorf("the implement prompt names REVIEW.md:\n%s", impl)
				}
				if reviewer := w.prompts[profile.Reviewer][0]; strings.Contains(reviewer, "review guide") {
					t.Errorf("the reviewer's prompt speaks of a review guide:\n%s", reviewer)
				}
				if warns := eventsOf(t, d, KindWarning); len(warns) != 0 {
					t.Errorf("warnings: %+v", warns)
				}
			})
		})
	}
}

func TestAStopWhileClarifyReadsTheGuideIsAStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		w.repo.files = map[string]string{"origin/main:REVIEW.md": "Check the base rule."}
		d := w.newRun(nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.repo.mu.Lock()
		w.repo.onFileAt = func(n int) {
			if n == 1 {
				cancel()
			}
		}
		w.repo.mu.Unlock()
		_, err := w.loop(ctx, d)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the stopped loop returned %v, want context.Canceled", err)
		}
		st := w.state(d)
		if st.Status != run.Stopped || st.Step != StepClarify || st.Turn == nil {
			t.Errorf("after the stop: status %q, step %q, turn %+v; want Stopped, clarify, a kept turn", st.Status, st.Step, st.Turn)
		}
		for _, e := range eventsOf(t, d, KindWarning) {
			if strings.Contains(e.Text, "going on without the repository's review guide") {
				t.Errorf("warning: %q", e.Text)
			}
		}
		w.repo.mu.Lock()
		w.repo.onFileAt = nil
		w.repo.mu.Unlock()
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 1 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		if impl := implementPromptOf(t, w); !strings.Contains(impl, "`git show origin/main:REVIEW.md`") {
			t.Errorf("the implement prompt does not name the guide:\n%s", impl)
		}
		clarifies := 0
		for _, p := range w.prompts[profile.Lead] {
			if strings.Contains(p, "## Step: Clarify") {
				clarifies++
			}
		}
		if clarifies != 1 {
			t.Errorf("the lead was asked to clarify %d times, want 1", clarifies)
		}
	})
}

func TestAStopWhileTheReviewReadsTheGuideIsAStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		w.repo.files = map[string]string{"origin/main:REVIEW.md": "Check the base rule."}
		d := w.newRun(nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.repo.mu.Lock()
		w.repo.onFileAt = func(n int) {
			if n == 2 {
				cancel()
			}
		}
		w.repo.mu.Unlock()
		_, err := w.loop(ctx, d)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the stopped loop returned %v, want context.Canceled", err)
		}
		st := w.state(d)
		if st.Status != run.Stopped || st.Step != StepReview {
			t.Errorf("after the stop: status %q, step %q; want Stopped, review", st.Status, st.Step)
		}
		for _, e := range eventsOf(t, d, KindWarning) {
			if strings.Contains(e.Text, "going on without the repository's review guide") {
				t.Errorf("warning: %q", e.Text)
			}
		}
		if n := len(w.prompts[profile.Reviewer]); n != 0 {
			t.Errorf("the stopped loop started %d reviewer turns, want 0", n)
		}
		w.repo.mu.Lock()
		w.repo.onFileAt = nil
		w.repo.mu.Unlock()
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 1 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		if n := len(w.prompts[profile.Reviewer]); n != 1 {
			t.Fatalf("the reviewer had %d prompts after the resume, want 1", n)
		}
		if p := w.prompts[profile.Reviewer][0]; !strings.Contains(p, "> Check the base rule.") {
			t.Errorf("the reviewer's prompt does not quote the guide:\n%s", p)
		}
	})
}

func TestAGuideThatCannotBeReadIsAWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		w.repo.fileErr = errors.New("fatal: bad object origin/main")
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 1 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		want := "reading REVIEW.md from origin/main: fatal: bad object origin/main: going on without the repository's review guide"
		warns := eventsOf(t, d, KindWarning)
		if len(warns) != 2 {
			t.Errorf("warnings: %d %+v, want 2", len(warns), warns)
		}
		for _, e := range warns {
			if !strings.Contains(e.Text, want) {
				t.Errorf("warning %q lacks %q", e.Text, want)
			}
		}
		if reviewer := w.prompts[profile.Reviewer][0]; strings.Contains(reviewer, "review guide") {
			t.Errorf("the reviewer's prompt speaks of a review guide:\n%s", reviewer)
		}
		if impl := implementPromptOf(t, w); strings.Contains(impl, "REVIEW.md") {
			t.Errorf("the implement prompt names REVIEW.md:\n%s", impl)
		}
	})
}
