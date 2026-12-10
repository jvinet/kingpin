package flow

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/review"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// failingOnce are checks that fail on the first commit pushed and pass on
// every later one, so that a run has a fix of failing checks and then a fix
// of a review's findings.
func failingOnce() func(sha string, since time.Duration) []review.CheckRun {
	failed := map[string]bool{}
	return func(sha string, since time.Duration) []review.CheckRun {
		switch {
		case since < time.Minute:
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPending}}
		case len(failed) == 0 || failed[sha]:
			failed[sha] = true
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: "https://ci/1"}}
		}
		return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass}}
	}
}

// A fix's prompt carries the review contract's fix rules, with the base the
// whole diff is read against, and ends with what else a turn of the fix can
// end with. With a sidekick bound, that says a fix can go out on a brief, and
// where a brief goes; with none, it names no delegate.
func TestAFixPromptSaysAFixCanGoOutOnABrief(t *testing.T) {
	const onABrief = "\n\nYou can still end with `questions`, or with `delegate`: the sidekick can do a\n" +
		"fix, or write the tests one needs, on a brief.\n\nPut the whole brief in your reply's text, before the status block: kingpin\n" +
		"sends the sidekick that text, and nothing in the block.\n\n```json\n{\"status\": \"delegate\"}\n```"
	for _, c := range []struct {
		name     string
		sidekick bool
		ends     string
	}{
		{name: "no sidekick", ends: "\n\nYou can still end with `questions`."},
		{name: "a sidekick", sidekick: true, ends: onABrief},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = failingOnce()
				d := w.newRun(func(st *run.State) {
					if c.sidekick {
						withSidekick(st)
					}
				})
				if st := mustLoop(t, w, d); st.Status != run.Ended || st.CheckFixSeq != 1 || st.Round != 2 {
					t.Fatalf("%s %q check fixes %d round %d", st.Status, st.Reason, st.CheckFixSeq, st.Round)
				}
				fix := leadPrompt(t, w, "## Step: fix the review's findings")
				checkFix := leadPrompt(t, w, "## Step: fix failing checks")
				for name, p := range map[string]string{"the fix": fix, "the check fix": checkFix} {
					if !strings.HasSuffix(p, c.ends) {
						t.Errorf("%s's prompt does not end with %q:\n%s", name, c.ends, p)
					}
					if !c.sidekick && strings.Contains(p, "delegate") {
						t.Errorf("%s's prompt speaks of delegating, and the run has no sidekick:\n%s", name, p)
					}
				}
				if rules := "\n" + review.FixRules("origin/main", "med") + "\n\nThen end your turn with `fixed`"; !strings.Contains(fix, rules) {
					t.Errorf("the fix's prompt lacks the fix rules for this run's base and gate:\n%s", fix)
				}
			})
		})
	}
}

// A fix can go out on a brief: the lead ends a turn of the fix with delegate,
// the sidekick does the work, and its report comes back with fixed's block,
// which the lead ends the step with. The sidekick's commit is the fix that
// kingpin pushes and maps in the fix comment.
func TestAFixGoesOutOnABrief(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		const brief = "Brief: add the test that fails when a.go:3 writes to a nil map; `go test ./...` must pass."
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			switch {
			case role != profile.Lead:
			case strings.Contains(prompt, "## Step: fix the review's findings"):
				return reply(brief, map[string]string{"status": "delegate"}), false, true
			case strings.Contains(prompt, "## The sidekick's report on brief 1: done"):
				cs := w.repo.shas()
				return reply("The sidekick's test is right.", status.FixedStatus{Status: "fixed",
					Fixes: []status.Fix{{Item: "R1-F1", Commit: cs[len(cs)-1]}}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 || st.Tasks != 1 {
			t.Fatalf("%s %q round %d tasks %d", st.Status, st.Reason, st.Round, st.Tasks)
		}
		briefs := w.prompts[profile.Sidekick]
		if len(briefs) != 1 || !strings.HasSuffix(briefs[0], "## Brief 1, from your lead\n\n"+brief) {
			t.Fatalf("the sidekick's prompts:\n%s", strings.Join(briefs, "\n====\n"))
		}
		report := leadPrompt(t, w, "## The sidekick's report on brief 1: done")
		if want := "End your turn with `fixed`, `questions` or `delegate`.\n\n`fixed` ends this step, with this status block:\n\n" +
			describedFix(7); !strings.HasSuffix(report, want) {
			t.Errorf("the report does not show fixed's block again:\n%s", report)
		}
		cs := w.repo.shas()
		fixes := fixComments(w)
		if want := "| R1-F1 | fixed in " + cs[len(cs)-1][:10] + " |"; len(fixes) != 1 || !strings.Contains(fixes[0], want) {
			t.Errorf("the fix comment does not map the finding to the sidekick's commit (%q):\n%s", want, strings.Join(fixes, "\n----\n"))
		}
		if !strings.HasPrefix(st.Pushed, cs[len(cs)-1]) {
			t.Errorf("kingpin pushed %s, and the sidekick's commit is %s", st.Pushed, cs[len(cs)-1])
		}
		var sent []string
		for _, e := range w.events {
			if e.Kind == KindInfo && strings.HasPrefix(e.Text, "brief ") {
				sent = append(sent, e.Text)
				if at := placeOf(e); at.step != StepFix || at.round != 1 {
					t.Errorf("%q is filed at %+v, not with round 1's fix", e.Text, at)
				}
			}
		}
		if want := []string{"brief 1 goes to the sidekick (18 words)"}; !slices.Equal(sent, want) {
			t.Errorf("the lines that send a brief: %q, want %q", sent, want)
		}
	})
}
