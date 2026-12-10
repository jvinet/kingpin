package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/pinpredict/kingpin/internal/github"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/review"
	"github.com/pinpredict/kingpin/internal/run"
)

// leadRules is the lead's file of the tests' own prompt set.
const leadRules = "## How you lead: the tests' set\n\n- Give the sidekick every piece it can do.\n"

// setNoteText is the note that comes with a prompt set sent again.
const setNoteText = "kingpin sends your prompt set again here: a session that compacts its history\n" +
	"can lose the first prompt, which held it. It holds in this step as before."

// promptSet writes a prompt set whose lead file is lead, and returns its
// directory, which a run names as its set.
func promptSet(t *testing.T, lead string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"lead.md": lead, "sidekick.md": "## How you work: the tests' set\n\n- Do what the brief asks.\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The lead's prompt set is in its session's first prompt, and a session that
// compacts its history can lose it. kingpin sends it again where the lead
// next decides who does the work: ahead of Implement's prompt and of each
// fix's, and when the last piece the plan gives the sidekick is briefed. That
// prompt also says that the sidekick is still there, and where a brief goes.
func TestTheLeadsPromptSetComesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = failingOnce()
		w.agent.delegate = true
		set := promptSet(t, leadRules)
		d := w.newRun(func(st *run.State) {
			withSidekick(st)
			st.Prompts = set
		})
		if st := mustLoop(t, w, d); st.Status != run.Ended || st.CheckFixSeq != 1 || st.Round != 2 || st.Tasks != 1 {
			t.Fatalf("%s %q check fixes %d round %d tasks %d", st.Status, st.Reason, st.CheckFixSeq, st.Round, st.Tasks)
		}
		rules := strings.TrimSpace(leadRules)
		again := setNoteText + "\n\n" + rules
		prompts := w.prompts[profile.Lead]
		if len(prompts) != 5 {
			t.Fatalf("the lead had %d turns, want Clarify's, Implement's two, and the two fixes':\n%s", len(prompts), strings.Join(prompts, "\n====\n"))
		}
		if first := prompts[0]; strings.Count(first, rules) != 1 || strings.Contains(first, setNoteText) || !strings.Contains(first, "## Step: Clarify") {
			t.Errorf("the session's first prompt holds the set once, in its fixed part, with no note:\n%s", first)
		}
		for i, step := range map[int]string{1: "## Step: Implement\n\n", 3: "## Step: fix failing checks\n\n", 4: "## Step: fix the review's findings (round 1)\n\n"} {
			if p := prompts[i]; !strings.HasPrefix(p, again+"\n\n"+step) || strings.Count(p, rules) != 1 {
				t.Errorf("the lead's prompt %d does not start with the set and then %q:\n%s", i+1, step, p)
			}
		}
		if want := "\n\n## Every piece of the plan is briefed or kept\n\n" +
			"Every piece your plan gives the sidekick is now briefed or kept, so kingpin\n" +
			"asks for no more briefs. The sidekick is still there: work that is left, and\n" +
			"work you find from here on, can go out on a brief with `delegate`, as before.\n" +
			"Finish the pieces you keep, check the whole change against the bar, and end\n" +
			"your turn with `done`. You can also end with `questions`.\n\n" +
			briefRule + "\n\n" + delegateBlock + "\n\n" + again +
			"\n\n`done` ends this step, with this status block:\n\n" + doneShape; !strings.HasSuffix(prompts[2], want) ||
			!strings.HasPrefix(prompts[2], "## The sidekick's report on brief 1: done") || strings.Count(prompts[2], rules) != 1 {
			t.Errorf("the report that closes the plan's last piece does not end with the set and done's block:\n%s", prompts[2])
		}
	})
}

// A lead with no sidekick has nobody to give work to: its set comes once, in
// its first prompt.
func TestThePromptSetComesOnceWithNoSidekick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = failingOnce()
		set := promptSet(t, leadRules)
		d := w.newRun(func(st *run.State) { st.Prompts = set })
		if st := mustLoop(t, w, d); st.Status != run.Ended || st.CheckFixSeq != 1 || st.Round != 2 {
			t.Fatalf("%s %q check fixes %d round %d", st.Status, st.Reason, st.CheckFixSeq, st.Round)
		}
		rules := strings.TrimSpace(leadRules)
		prompts := w.prompts[profile.Lead]
		if len(prompts) != 4 {
			t.Fatalf("the lead had %d turns, want 4", len(prompts))
		}
		for i, p := range prompts {
			if n := strings.Count(p, rules); strings.Contains(p, setNoteText) || (i == 0) != (n == 1) || n > 1 {
				t.Errorf("the lead's prompt %d holds the set %d times:\n%s", i+1, n, p)
			}
		}
	})
}

// A set whose lead file is empty has nothing to send again, and no note
// comes alone.
func TestAnEmptyPromptSetIsNotSentAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		set := promptSet(t, " \n")
		d := w.newRun(func(st *run.State) {
			withSidekick(st)
			st.Prompts = set
		})
		if st := mustLoop(t, w, d); st.Status != run.Ended || st.Tasks != 1 {
			t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
		}
		for i, p := range w.prompts[profile.Lead] {
			if strings.Contains(p, "kingpin sends your prompt set again") {
				t.Errorf("the lead's prompt %d sends an empty set again:\n%s", i+1, p)
			}
		}
		if p := leadPrompt(t, w, "## Step: Implement"); !strings.HasPrefix(p, "## Step: Implement\n\n") {
			t.Errorf("Implement's prompt:\n%s", p)
		}
	})
}

// In a review run, the lead's first prompt is a fix's: its fixed part holds
// the set, which is not sent a second time in the same prompt. The next fix's
// prompt is a later one in the session, and starts with the set.
func TestAReviewRunsFirstFixHoldsThePromptSetOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{
			2: {{Severity: "med", Path: "a.go", Line: 5, What: "a second gap", Trigger: "an empty list", Consequence: "a regression there goes unseen"}},
		}
		head := w.repo.commit("feat: a person's change")
		if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
			t.Fatal(err)
		}
		pr := &github.PR{Number: 7, URL: "https://github.com/o/r/pull/7", Title: "feat: X", Body: "A person's description.\n",
			HeadRefName: w.repo.branch, BaseRefName: "main", State: "OPEN"}
		w.gh.prs = append(w.gh.prs, pr)
		set := promptSet(t, leadRules)
		d := w.newRun(func(st *run.State) {
			withSidekick(st)
			st.Prompts = set
			st.Kind, st.Issue, st.Pushed = run.KindReview, nil, head
			st.PR = &run.PR{Number: pr.Number, URL: pr.URL}
		})
		if st := mustLoop(t, w, d); st.Status != run.Ended || st.Round != 3 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		rules := strings.TrimSpace(leadRules)
		prompts := w.prompts[profile.Lead]
		if len(prompts) != 2 {
			t.Fatalf("the lead had %d turns, want the two fixes'", len(prompts))
		}
		if first := prompts[0]; strings.Count(first, rules) != 1 || strings.Contains(first, setNoteText) ||
			!strings.HasPrefix(first, "# You are the lead in a kingpin run") || !strings.Contains(first, rules+"\n\n## Step: fix the review's findings (round 1)\n\n") {
			t.Errorf("the first fix's prompt holds the set once, in its fixed part:\n%s", first)
		}
		if second := prompts[1]; !strings.HasPrefix(second, setNoteText+"\n\n"+rules+"\n\n## Step: fix the review's findings (round 2)\n\n") || strings.Count(second, rules) != 1 {
			t.Errorf("the second fix's prompt does not start with the set:\n%s", second)
		}
	})
}
