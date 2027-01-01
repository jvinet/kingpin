package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// branchComments returns every file under rounds/*/comments/, by path under
// the run directory, with its content.
func branchComments(t *testing.T, d *run.Dir) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(d.File("rounds", "*", "comments", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, p := range paths {
		rel, err := filepath.Rel(d.Path, p)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.ToSlash(rel)] = string(b)
	}
	return out
}

var branchMarkerRE = regexp.MustCompile(`<!-- kingpin run=\S+ round=\d+ kind=\S+ -->`)

// withoutTurn drops a comment kind's turn suffix: a crash before a turn starts
// makes the resumed loop name a new turn for the same fix.
func withoutTurn(name string) string {
	re := regexp.MustCompile(`-t\d+\.md$`)
	return re.ReplaceAllString(name, ".md")
}

func branchMarkerCounts(files map[string]string) map[string]int {
	m := map[string]int{}
	for _, body := range files {
		for _, marker := range branchMarkerRE.FindAllString(body, -1) {
			m[marker]++
		}
	}
	return m
}

var promptNoPRRE = []*regexp.Regexp{
	regexp.MustCompile(`(?i)pull\s+request`),
	regexp.MustCompile(`pull_request`),
	regexp.MustCompile(`\bPR\b`),
	regexp.MustCompile(`\bgh\s`),
}

// checkBranchPrompt checks that prompt names no pull request or gh outside
// the fixed part, and that a fixed part it has says the run has no pull
// request.
func checkBranchPrompt(t *testing.T, name, prompt string) {
	t.Helper()
	const head = "## What kingpin does, and you do not"
	rest, fixed := prompt, ""
	if i := strings.Index(prompt, head); i >= 0 {
		end := len(prompt)
		if rel := strings.Index(prompt[i+len(head):], "\n## "); rel >= 0 {
			end = i + len(head) + rel + 1
		}
		fixed = prompt[i:end]
		rest = prompt[:i] + prompt[end:]
	}
	for _, re := range promptNoPRRE {
		if got := re.FindString(rest); got != "" {
			t.Errorf("%s: prompt outside the fixed part matches %s (%q):\n%s", name, re, got, prompt)
		}
	}
	if fixed != "" && !strings.Contains(fixed, "This run has no pull") {
		t.Errorf("%s: the fixed part does not say This run has no pull:\n%s", name, fixed)
	}
}

// checkNoPRText fails when a branch run's text names a pull request or PR.
func checkNoPRText(t *testing.T, name, text string) {
	t.Helper()
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`(?i)pull\s+request`), regexp.MustCompile(`\bPR\b`)} {
		if got := re.FindString(text); got != "" {
			t.Errorf("%s matches %s (%q):\n%s", name, re, got, text)
		}
	}
}

func TestABranchRunsPromptsNameNoPR(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.delegate = true
		w.agent.question = status.Expensive
		w.agent.describe = true
		moveMain(w)
		rejected := false
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Sidekick && !rejected {
				rejected = true
				return reply("Done.", map[string]string{"status": "bogus"}), false, true
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) {
			branchRun(st)
			if st.Origin == "" {
				st.Origin = "/srv/git/r.git"
			}
			withSidekick(st)
		})
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		st := w.state(d)
		if st.Status != run.Waiting || st.Waiting == nil {
			t.Fatalf("not waiting on the expensive question: %s %+v", st.Status, st.Waiting)
		}
		if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: st.Waiting.N, Answers: []run.Answer{{Default: true}}}); err != nil {
			t.Fatal(err)
		}
		st = <-done
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}

		all := ""
		for role, ps := range w.prompts {
			for i, p := range ps {
				checkBranchPrompt(t, fmt.Sprintf("%s[%d]", role, i), p)
				all += "\n" + p
			}
		}
		for _, want := range []string{
			"## Answers to your questions",
			"## Brief ",
			"## The sidekick's report",
			"## kingpin could not accept your status",
			"kingpin has fetched",
		} {
			if !strings.Contains(all, want) {
				t.Errorf("the run's prompts lack %q", want)
			}
		}
		first := w.prompts[profile.Lead][0]
		if want := fmt.Sprintf("- Repository: the checkout %s, whose origin is %s; base branch %s.\n", st.Repo, st.Origin, st.Base); !strings.Contains(first, want) {
			t.Errorf("the first lead prompt lacks %q:\n%s", want, first)
		}
		if want := fmt.Sprintf("- Issue: %q, written for this run and never filed.\n", st.Issue.Title); !strings.Contains(first, want) {
			t.Errorf("the first lead prompt lacks %q:\n%s", want, first)
		}
		reviewers := w.prompts[profile.Reviewer]
		if len(reviewers) != 2 {
			t.Fatalf("%d reviewer prompts, want 2", len(reviewers))
		}
		for i, p := range reviewers {
			for _, want := range []string{"## The description", "Title: feat: X", "> Makes X work"} {
				if !strings.Contains(p, want) {
					t.Errorf("reviewer prompt %d lacks %q:\n%s", i+1, want, p)
				}
			}
		}
		if !strings.Contains(reviewers[1], "**Ledger.**") {
			t.Errorf("round 2's reviewer prompt lacks a Ledger:\n%s", reviewers[1])
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings")
		if !strings.Contains(fix, `"description": true`) {
			t.Errorf("the fix prompt does not offer a description fix:\n%s", fix)
		}
	})

	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		d := w.newRun(func(st *run.State) {
			branchRun(st)
			st.Step = StepImplement
			st.Round = 1
			st.Unattended = true
			st.Done = &status.DoneStatus{
				Status: "done", Title: "feat: X", Summary: "Makes X work.",
				Requirements: []status.Requirement{{Requirement: "X works", Commits: []string{"abc"}, Test: "TestX"}},
				CodePaths:    new(3),
			}
		})
		if err := d.WriteFile(run.DescriptionFile, []byte("Makes X work.\n\n## Requirements\n")); err != nil {
			t.Fatal(err)
		}
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		l.st.Request = &run.Request{Round: 1, Text: "Keep the old flag as an alias."}
		l.st.Conflict = "abcdef1234567890"
		l.st.Reviewed = "head1234567890"
		rev := &review.Reviewed{}
		v := review.Verdict{}
		prompts := []struct {
			name, text string
		}{
			{"fixPrompt request and conflict", l.fixPrompt(rev, v)},
			{"takeoverPrompt", takeoverPrompt("fix round 1's findings", true)},
			{"fixedPart lead", l.fixedPart(profile.Lead)},
			{"fixedPart sidekick", l.fixedPart(profile.Sidekick)},
			{"correctionPrompt", correctionPrompt([]string{"done: no title"}, l.leadShape(status.Done))},
		}
		for _, pr := range prompts {
			checkBranchPrompt(t, pr.name, pr.text)
		}
		if !strings.Contains(prompts[0].text, `"description": true`) {
			t.Errorf("the fix prompt does not offer a description fix:\n%s", prompts[0].text)
		}
		if want := "The reviewer reviewed " + short("head1234567890") + " in a fresh session, and kingpin recorded its review.\n"; !strings.Contains(prompts[0].text, want) {
			t.Errorf("the fix prompt lacks %q:\n%s", want, prompts[0].text)
		}
		if !strings.Contains(prompts[2].text, "This run has no pull") || !strings.Contains(prompts[3].text, "This run has no pull") {
			t.Error("a fixed part does not say the run has no pull request")
		}
	})
}

func TestAPRRunsPromptsStillNameThePR(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		first := w.prompts[profile.Lead][0]
		if !strings.Contains(first, "opens the pull") {
			t.Errorf("the lead's fixed part does not say kingpin opens the pull request:\n%s", first)
		}
		if want := "- Repository: " + st.Slug + "; base branch " + st.Base + ".\n"; !strings.Contains(first, want) {
			t.Errorf("the first lead prompt lacks %q:\n%s", want, first)
		}
		if p := w.prompts[profile.Reviewer][0]; !strings.Contains(p, "gh pr view") {
			t.Errorf("the reviewer prompt lacks gh pr view:\n%s", p)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings")
		if want := "in a fresh session and posted its review on " + st.PR.URL + ".\n"; !strings.Contains(fix, want) {
			t.Errorf("the fix prompt lacks %q:\n%s", want, fix)
		}
	})
}

func TestABranchRunPublishesItsDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		d := w.newRun(func(st *run.State) { branchRun(st) })
		const issue = "# Do X\n\nKeep rounds_<a>_<b> as it is.\n"
		if err := os.WriteFile(d.File("issue.md"), []byte(issue), 0o600); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if want := "ready to merge: kingpin/1-do-x on origin, round 2"; st.Reason != want {
			t.Errorf("reason %q, want %q", st.Reason, want)
		}
		if st.PR != nil {
			t.Errorf("a branch run has PR %+v", st.PR)
		}
		body, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		desc := string(body)
		if !strings.HasPrefix(desc, "Makes X work.\n\n") {
			t.Errorf("the description does not start with the lead's summary:\n%s", desc)
		}
		if !strings.Contains(desc, "rounds_<a>_<b>") {
			t.Errorf("the description escaped the placeholder:\n%s", desc)
		}
		if strings.Contains(desc, `rounds_\<a>_\<b>`) {
			t.Errorf("the description has the GitHub-escaped placeholder:\n%s", desc)
		}
		path := d.File(run.DescriptionFile)
		ev := eventsOf(t, d, KindPR)
		if len(ev) != 1 || !strings.Contains(ev[0].Text, "kingpin/1-do-x is on origin, with no pull request; its description is "+path) {
			t.Errorf("the pr event: %+v; want the branch and %s", ev, path)
		}
	})
}

func TestABranchRunsCorrectionRewritesItsDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.describe = true
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		body, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		desc := string(body)
		if !strings.HasPrefix(desc, "Makes X work, and round 1's fix.\n\n") {
			t.Errorf("the description lacks the corrected summary:\n%s", desc)
		}
		if !slices.ContainsFunc(eventsOf(t, d, KindInfo), func(e harness.Event) bool {
			return strings.HasPrefix(e.Text, "corrected the description ") && strings.HasSuffix(e.Text, "the summary")
		}) {
			t.Errorf("no info event says the description was corrected with the summary: %+v", eventsOf(t, d, KindInfo))
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings")
		if !strings.Contains(fix, `"description": true`) {
			t.Errorf("the fix prompt does not offer a description fix:\n%s", fix)
		}
		if !strings.Contains(fix, "The description as it stands:\n\n> Makes X work.") {
			t.Errorf("the fix prompt does not quote the description:\n%s", fix)
		}
		if err := os.Remove(d.File(run.DescriptionFile)); err != nil {
			t.Fatal(err)
		}
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		shape := l.fixedShape(StepFix)
		if !strings.Contains(shape, "The description as it stands:\n\n(description.md is missing from the run directory)") {
			t.Errorf("the shape without a description lacks the missing note:\n%s", shape)
		}
	})
}

// After a reopen, the branch run's review comment names the branch.
func TestABranchReopenReviewCommentNamesTheBranch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("before the reopen: %s round %d: %s", st.Status, st.Round, st.Reason)
		}
		readyCommit := st.Reviewed
		if _, err := Reopen(t.Context(), d, st, w.deps(), SplitPicks("none"), "Tidy the help."); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 {
			t.Fatalf("after the reopen: %s round %d: %s", st.Status, st.Round, st.Reason)
		}
		body, err := os.ReadFile(d.File("rounds", "2", "comments", "review.md"))
		if err != nil {
			t.Fatal(err)
		}
		want := "This review covers the change since round 1's review found the branch ready, at `" + short(readyCommit) + "`:"
		if !strings.Contains(string(body), want) {
			t.Errorf("review comment lacks %q:\n%s", want, body)
		}
		checkNoPRText(t, "branch review comment", string(body))
	})
}

// A branch run's fix comment that corrects the description says description.
func TestABranchFixCommentNamesTheDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.describe = true
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		paths, err := filepath.Glob(d.File("rounds", "1", "comments", "fix*.md"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("fix comments: %v, %v", paths, err)
		}
		body, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		want := "\nkingpin corrected the description with the lead's text: the summary.\n"
		if !strings.Contains(string(body), want) {
			t.Errorf("fix comment lacks %q:\n%s", want, body)
		}
		checkNoPRText(t, "branch fix comment", string(body))
	})
}

// A branch run's coverage warning names the branch.
func TestABranchCoverageWarningNamesTheBranch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Reviewer && strings.Contains(prompt, "## What you review") && strings.Contains(prompt, "round 1") {
				n, z := 3, 0
				return reply("First reply.", review.Reviewed{
					Status: "reviewed", Findings: []review.Finding{},
					Coverage:      []review.Coverage{{Path: "a.go"}, {Path: "b.go"}, {Path: "z.go"}},
					ClaimsChecked: &n, ClaimsWrong: &z, CodePaths: &n, Untested: []review.Untested{}, Behaviors: []review.Behavior{},
				}), false, true
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		const want = "review round 1: coverage lists z.go, which the branch does not change"
		found := false
		for _, e := range eventsOf(t, d, KindWarning) {
			if e.Text == want {
				found = true
			}
		}
		if !found {
			t.Errorf("warnings lack %q: %+v", want, eventsOf(t, d, KindWarning))
		}
	})
}

// A branch run's prompt after a takeover names the description's decisions.
func TestABranchTakeoverPromptNamesTheDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		first := true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && first && strings.Contains(prompt, "Step: Implement") {
				first = false
				return "", true, true
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		if err := d.Post(run.Message{Kind: run.MsgTakeover, To: profile.Lead}); err != nil {
			t.Fatal(err)
		}
		st := <-done
		if st.Status != run.Ended || !st.Ready || w.takeovers != 1 {
			t.Fatalf("%s: %s, %d takeovers", st.Status, st.Reason, w.takeovers)
		}
		var prompt string
		for _, p := range w.prompts[profile.Lead] {
			if strings.Contains(p, "## After the takeover") {
				prompt = p
			}
		}
		if prompt == "" {
			t.Fatal("no lead prompt after the takeover")
		}
		if want := `record under the description's "## Decisions".`; !strings.Contains(prompt, want) {
			t.Errorf("takeover prompt lacks %q:\n%s", want, prompt)
		}
		checkNoPRText(t, "branch takeover prompt", prompt)
	})
}

// A branch run whose description.md is gone when a review starts tells the
// reviewer that it is missing from the run directory.
func TestAReviewWithoutItsDescriptionSaysItIsMissing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		deps := w.deps()
		sink := deps.Sink
		removed := false
		deps.Sink = func(e harness.Event) {
			if e.Kind == KindStep && e.Text == StepReview && !removed {
				removed = true
				if err := os.Remove(d.File(run.DescriptionFile)); err != nil {
					t.Errorf("removing description.md: %v", err)
				}
			}
			sink(e)
		}
		l, err := New(d, deps)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		st := w.state(d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if !removed {
			t.Fatal("description.md was never removed before the review")
		}
		prompt := w.prompts[profile.Reviewer][0]
		if !strings.Contains(prompt, "(description.md is missing from the run directory)") {
			t.Errorf("the reviewer's prompt lacks the missing description note:\n%s", prompt)
		}
	})
}

// A branch run with no issue names the description as what the reviewer
// reads.
func TestIssueRefWithoutAnIssueForABranch(t *testing.T) {
	l := &Loop{st: &run.State{Publish: run.PublishBranch}}
	if got := l.issueRef(); got != "the description" {
		t.Errorf("issueRef = %q, want %q", got, "the description")
	}
}

// A branch run's first review still writes review.md when a dot file in its
// comments directory carries the same marker.
func TestABranchRunRecordsReviewDespiteADotFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := w.state(d)
		dir := d.CommentsDir(1)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		marker := review.Marker(st.ID, 1, review.KindReview)
		if err := os.WriteFile(filepath.Join(dir, ".review.md"), []byte(marker+"\n\nhidden\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if _, err := os.Stat(filepath.Join(dir, "review.md")); err != nil {
			t.Errorf("review.md was not recorded: %v", err)
		}
	})
}

// syncDescription writes nothing before the run has a round.
func TestSyncDescriptionWaitsForRound(t *testing.T) {
	w := newWorld(t)
	w.noGH = true
	d := w.newRun(func(st *run.State) {
		branchRun(st)
		st.Round = 0
		st.Done = &status.DoneStatus{Status: "done", Title: "feat: X", Summary: "Makes X work."}
	})
	l, err := newLoop(d, w.state(d), w.deps())
	if err != nil {
		t.Fatal(err)
	}
	if err := l.syncDescription(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.File(run.DescriptionFile)); !os.IsNotExist(err) {
		t.Errorf("description.md exists with round 0: %v", err)
	}
}

func TestADescriptionThatWouldNotChangeIsNotWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		d := w.newRun(func(st *run.State) {
			branchRun(st)
			st.Round = 1
			st.Done = &status.DoneStatus{
				Status: "done", Title: "feat: X", Summary: "Makes X work.",
				Requirements: []status.Requirement{{Requirement: "X works", Commits: []string{"abc"}, Test: "TestX"}},
				CodePaths:    new(3),
			}
		})
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if err := l.syncDescription(); err != nil {
			t.Fatal(err)
		}
		path := d.File(run.DescriptionFile)
		first, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.syncDescription(); err != nil {
			t.Fatal(err)
		}
		second, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(first, second) {
			t.Error("a description that would not change was written again")
		}
		infos := len(eventsOf(t, d, KindInfo))
		if err := l.describe(context.Background(), l.st.Done, "the summary"); err != nil {
			t.Fatal(err)
		}
		if got := len(eventsOf(t, d, KindInfo)); got != infos {
			t.Error("a describe that wrote nothing logged a correction")
		}
		l.st.Decisions = append(l.st.Decisions, run.Decision{Decision: "Use a queue", Why: "one at a time", By: run.ByLead})
		if err := l.syncDescription(); err != nil {
			t.Fatal(err)
		}
		third, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(first, third) {
			t.Error("the description was not replaced after a decision was added")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "Use a queue") {
			t.Errorf("the description lacks the decision:\n%s", body)
		}
	})
}

func TestADecisionAfterPublishReachesTheDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		fixOnce(w, func() status.FixedStatus {
			c := w.repo.commit("fix: round 1 with a decision")
			return status.FixedStatus{
				Status:    "fixed",
				Fixes:     []status.Fix{{Item: "R1-F1", Commit: c[:10]}},
				Decisions: []status.Decision{{Decision: "Use a queue for retries", Why: "one at a time"}},
			}
		})
		d := w.newRun(func(st *run.State) { branchRun(st) })
		deps := w.deps()
		sink := deps.Sink
		checksSteps, decisionAtChecks := 0, false
		deps.Sink = func(e harness.Event) {
			if e.Kind == KindStep && e.Text == StepChecks {
				checksSteps++
				if checksSteps == 2 {
					b, _ := os.ReadFile(d.File(run.DescriptionFile))
					decisionAtChecks = strings.Contains(string(b), "Use a queue for retries")
				}
			}
			sink(e)
		}
		l, err := New(d, deps)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		st := w.state(d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if !decisionAtChecks {
			t.Error("the decision was not in the description when the checks step after the fix began")
		}
		body, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		desc := string(body)
		i := strings.Index(desc, "## Decisions")
		if i < 0 {
			t.Fatalf("the description lacks ## Decisions:\n%s", desc)
		}
		if !strings.Contains(desc[i:], "Use a queue for retries") {
			t.Errorf("## Decisions lacks the decision:\n%s", desc[i:])
		}
	})
}

func TestARecordedCommentIsWholeAndOnce(t *testing.T) {
	w := newWorld(t)
	w.noGH = true
	d := w.newRun(func(st *run.State) { branchRun(st) })
	l, err := newLoop(d, w.state(d), w.deps())
	if err != nil {
		t.Fatal(err)
	}
	body := review.Marker(d.ID, 1, review.KindReview) + "\n" +
		strings.Repeat("x", review.MaxComment) + "\nrounds_<a>_<b>\n"
	if len(body) <= review.MaxComment {
		t.Fatalf("the test body is not longer than MaxComment: %d", len(body))
	}
	ctx := context.Background()
	if err := l.postOnce(ctx, 1, review.KindReview, body); err != nil {
		t.Fatal(err)
	}
	path := d.File("rounds", "1", "comments", "review.md")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Errorf("the recorded comment is not the whole body: %d bytes, want %d", len(got), len(body))
	}
	if err := l.postOnce(ctx, 1, review.KindReview, body); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Error("the second post changed the recorded comment")
	}
	files := branchComments(t, d)
	if len(files) != 1 {
		t.Errorf("the comments dir holds %d files, want 1: %v", len(files), files)
	}
	if !slices.ContainsFunc(eventsOf(t, d, KindInfo), func(e harness.Event) bool {
		return strings.Contains(e.Text, "the review comment for round 1 is already recorded: ")
	}) {
		t.Errorf("no info event says the comment is already recorded: %+v", eventsOf(t, d, KindInfo))
	}
	ev := eventsOf(t, d, KindComment)
	if len(ev) != 1 || ev[0].Text != path {
		t.Errorf("the comment event = %+v; want one with path %s", ev, path)
	}

	// A dot file and a file that is not .md do not count as recorded
	// comments, even when they carry the marker.
	if err := os.MkdirAll(d.CommentsDir(2), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".hidden.md", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(d.CommentsDir(2), name), []byte(review.Marker(d.ID, 2, "verdict")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.postOnce(ctx, 2, "verdict", "the round 2 verdict"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(d.File("rounds", "2", "comments", "verdict.md")); err != nil || string(got) != "the round 2 verdict" {
		t.Errorf("verdict.md = %q, %v; want the round 2 verdict", got, err)
	}

	// A comment file that cannot be read is an error.
	if err := os.MkdirAll(d.CommentsDir(3), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(d.Path, "no-such-target"), filepath.Join(d.CommentsDir(3), "broken.md")); err != nil {
		t.Fatal(err)
	}
	if err := l.postOnce(ctx, 3, review.KindReview, "body"); err == nil || !strings.Contains(err.Error(), "recording the review comment for round 3 in") {
		t.Errorf("reading a broken comment file: %v", err)
	}

	// A comment that cannot be written is an error.
	if err := os.MkdirAll(filepath.Join(d.CommentsDir(4), "review.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := l.postOnce(ctx, 4, review.KindReview, "body"); err == nil || !strings.Contains(err.Error(), "recording the review comment for round 4 in") {
		t.Errorf("writing over a directory: %v", err)
	}

	// A comments path that is not a directory is an error.
	if err := os.MkdirAll(d.RoundDir(5), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.CommentsDir(5), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.postOnce(ctx, 5, review.KindReview, "body"); err == nil || !strings.Contains(err.Error(), "recording the review comment for round 5 in") {
		t.Errorf("comments path is a file: %v", err)
	}
}

// Errors from reading or writing the description are reported by each caller
// that writes it.
func TestABranchDescriptionWriteErrors(t *testing.T) {
	newBranch := func(t *testing.T, crash func(*run.Dir)) (*world, *run.Dir, *Loop) {
		t.Helper()
		w := newWorld(t)
		w.noGH = true
		d := w.newRun(func(st *run.State) {
			branchRun(st)
			st.Round = 1
			st.Done = &status.DoneStatus{
				Status: "done", Title: "feat: X", Summary: "Makes X work.",
				Requirements: []status.Requirement{{Requirement: "X works", Commits: []string{"abc"}, Test: "TestX"}},
				CodePaths:    new(3),
			}
		})
		deps := w.deps()
		if crash != nil {
			deps.Crash = func(point string) {
				if point == "describe:before" {
					crash(d)
				}
			}
		}
		l, err := newLoop(d, w.state(d), deps)
		if err != nil {
			t.Fatal(err)
		}
		return w, d, l
	}
	describeDir := func(t *testing.T, d *run.Dir) {
		t.Helper()
		if err := os.Mkdir(d.File(run.DescriptionFile), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("read error", func(t *testing.T) {
		_, d, l := newBranch(t, nil)
		describeDir(t, d)
		if err := l.syncDescription(); err == nil {
			t.Error("syncDescription with an unreadable description returned nil")
		}
	})
	t.Run("writeDescription write error", func(t *testing.T) {
		_, _, l := newBranch(t, func(d *run.Dir) { describeDir(t, d) })
		if _, err := l.writeDescription("body"); err == nil {
			t.Error("writeDescription with an unwritable description returned nil")
		}
	})
	t.Run("publishBranch", func(t *testing.T) {
		_, d, l := newBranch(t, func(d *run.Dir) { describeDir(t, d) })
		if err := l.publishBranch(); err == nil || !strings.Contains(err.Error(), "writing the description "+d.File(run.DescriptionFile)) {
			t.Errorf("publishBranch = %v; want a stop writing the description", err)
		}
	})
	t.Run("checks", func(t *testing.T) {
		_, d, l := newBranch(t, func(d *run.Dir) { describeDir(t, d) })
		if err := l.checks(context.Background()); err == nil || !strings.Contains(err.Error(), "writing the description "+d.File(run.DescriptionFile)) {
			t.Errorf("checks = %v; want a stop writing the description", err)
		}
	})
	t.Run("describe", func(t *testing.T) {
		_, d, l := newBranch(t, func(d *run.Dir) { describeDir(t, d) })
		if err := l.describe(context.Background(), l.st.Done, "the summary"); err == nil || !strings.Contains(err.Error(), "correcting the description "+d.File(run.DescriptionFile)) {
			t.Errorf("describe = %v; want a stop correcting the description", err)
		}
	})
	t.Run("syncDecisions warns", func(t *testing.T) {
		_, d, l := newBranch(t, func(d *run.Dir) { describeDir(t, d) })
		l.st.Decisions = append(l.st.Decisions, run.Decision{Decision: "Use a queue", By: run.ByLead})
		l.syncDecisions(context.Background())
		if !slices.ContainsFunc(eventsOf(t, d, KindWarning), func(e harness.Event) bool {
			return strings.HasPrefix(e.Text, "updating the decisions in "+d.File(run.DescriptionFile))
		}) {
			t.Errorf("no warning says updating the decisions failed: %+v", eventsOf(t, d, KindWarning))
		}
	})
	t.Run("publishBranch save error", func(t *testing.T) {
		_, d, l := newBranch(t, nil)
		if err := os.Remove(d.File("run.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(d.File("run.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := l.publishBranch(); err == nil {
			t.Error("publishBranch with an unwritable run.json returned nil")
		}
	})
	t.Run("waitChecks save error", func(t *testing.T) {
		_, d, l := newBranch(t, nil)
		if err := os.MkdirAll(filepath.Join(d.RoundDir(1), "checks.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := l.waitChecks(context.Background()); err == nil {
			t.Error("waitChecks with an unwritable checks.json returned nil")
		}
	})
}

func TestABranchRunsChecksTakeNoTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if took := time.Since(start); took != 0 {
			t.Errorf("the branch run took %s of virtual time, want 0", took)
		}
		body, err := os.ReadFile(d.File("rounds", "1", "checks.json"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(body)) != "[]" {
			t.Errorf("rounds/1/checks.json = %q, want []", body)
		}
		if !slices.ContainsFunc(eventsOf(t, d, KindChecks), func(e harness.Event) bool {
			return e.Text == "no checks: the run has no pull request"
		}) {
			t.Errorf("no checks event says no checks: %+v", eventsOf(t, d, KindChecks))
		}

		// Control: a pr run with no checks waits for --checks-settle.
		w2 := newWorld(t)
		w2.agent.findings = map[int][]review.Finding{1: {}}
		d2 := w2.newRun(nil)
		st2 := mustLoop(t, w2, d2)
		if st2.Status != run.Ended || !st2.Ready {
			t.Fatalf("the control run: %s: %s", st2.Status, st2.Reason)
		}
		settle := st2.Limits.ChecksSettle.D()
		if took := time.Since(start); took < settle {
			t.Errorf("the control run took %s, want at least %s", took, settle)
		}
	})
}

func TestMergeTreeDecidesABranchRunsConflict(t *testing.T) {
	var conflictSeen, pushedSeen string
	cases := []struct {
		name      string
		prepare   func(t *testing.T, w *world)
		beforeRun func(t *testing.T, w *world, d *run.Dir)
		check     func(t *testing.T, w *world, d *run.Dir, st *run.State)
	}{
		{
			name:    "conflict",
			prepare: func(t *testing.T, w *world) { moveMain(w) },
			beforeRun: func(t *testing.T, w *world, d *run.Dir) {
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					if role == profile.Lead && conflictSeen == "" && strings.Contains(prompt, "kingpin has fetched") {
						st := w.state(d)
						conflictSeen, pushedSeen = st.Conflict, st.Pushed
					}
					return "", false, false
				}
			},
			check: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("conflict run: %s: %s", st.Status, st.Reason)
				}
				if st.CheckFixSeq != 1 {
					t.Errorf("CheckFixSeq = %d, want 1", st.CheckFixSeq)
				}
				if conflictSeen != mainMoved {
					t.Errorf("the check fix started with Conflict %q, want %q", conflictSeen, mainMoved)
				}
				if len(w.repo.mergeTrees) == 0 || w.repo.mergeTrees[0] != mainMoved+" "+pushedSeen {
					t.Errorf("first MergeTree = %v; want %q", w.repo.mergeTrees, mainMoved+" "+pushedSeen)
				}
			},
		},
		{
			name: "clean",
			check: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("clean run: %s: %s", st.Status, st.Reason)
				}
				if st.CheckFixSeq != 0 {
					t.Errorf("CheckFixSeq = %d, want 0", st.CheckFixSeq)
				}
				if len(w.prompts[profile.Reviewer]) == 0 {
					t.Error("the clean run never reached a review")
				}
			},
		},
		{
			name: "mergeTreeErr",
			prepare: func(t *testing.T, w *world) {
				w.repo.mergeTreeErr = &git.Error{Args: []string{"merge-tree"}, Stderr: "merge-tree: nosuch - not something we can merge", Err: errors.New("exit status 1")}
			},
			check: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				if st.Status != run.Stopped || !strings.Contains(st.Reason, "nosuch") {
					t.Errorf("mergeTreeErr run: %s %q; want a stop naming nosuch", st.Status, st.Reason)
				}
				if st.CheckFixSeq != 0 {
					t.Errorf("CheckFixSeq = %d, want 0", st.CheckFixSeq)
				}
			},
		},
		{
			name: "second error",
			prepare: func(t *testing.T, w *world) {
				w.repo.mergeTreeErr = &git.Error{Args: []string{"merge-tree"}, Stderr: "fatal: refusing to merge unrelated histories", Err: errors.New("exit status 128")}
			},
			check: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				if st.Status != run.Stopped || !strings.Contains(st.Reason, "refusing to merge unrelated histories") {
					t.Errorf("second error run: %s %q; want a stop with git's error", st.Status, st.Reason)
				}
				if st.CheckFixSeq != 0 {
					t.Errorf("CheckFixSeq = %d, want 0", st.CheckFixSeq)
				}
			},
		},
		{
			name: "resolveErr",
			prepare: func(t *testing.T, w *world) {
				w.repo.resolveErr = errors.New("boom")
			},
			check: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				if st.Status != run.Stopped || !strings.Contains(st.Reason, "origin/main") {
					t.Errorf("resolveErr run: %s %q; want a stop naming origin/main", st.Status, st.Reason)
				}
				if st.CheckFixSeq != 0 {
					t.Errorf("CheckFixSeq = %d, want 0", st.CheckFixSeq)
				}
			},
		},
		{
			name: "empty resolve",
			prepare: func(t *testing.T, w *world) {
				w.repo.resolveEmpty = true
			},
			check: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				if st.Status != run.Stopped || !strings.Contains(st.Reason, "origin/main") {
					t.Errorf("empty resolve run: %s %q; want a stop naming origin/main", st.Status, st.Reason)
				}
				if st.CheckFixSeq != 0 {
					t.Errorf("CheckFixSeq = %d, want 0", st.CheckFixSeq)
				}
			},
		},
		{
			name: "fetch failure",
			prepare: func(t *testing.T, w *world) {
				w.repo.fetchErr = errors.New("fetch boom")
			},
			check: func(t *testing.T, w *world, d *run.Dir, st *run.State) {
				if st.Status != run.Stopped || !strings.Contains(st.Reason, "fetch boom") {
					t.Errorf("fetch failure run: %s %q; want a stop naming the fetch error", st.Status, st.Reason)
				}
				if st.CheckFixSeq != 0 {
					t.Errorf("CheckFixSeq = %d, want 0", st.CheckFixSeq)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conflictSeen, pushedSeen = "", ""
				w := newWorld(t)
				w.noGH = true
				if c.prepare != nil {
					c.prepare(t, w)
				}
				d := w.newRun(func(st *run.State) { branchRun(st) })
				if c.beforeRun != nil {
					c.beforeRun(t, w, d)
				}
				st := mustLoop(t, w, d)
				c.check(t, w, d, st)
			})
		})
	}

	t.Run("conflict at the verdict", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWorld(t)
			w.noGH = true
			w.agent.findings = map[int][]review.Finding{1: {}}
			moved := false
			w.agent.override = func(role, _ string) (string, bool, bool) {
				if role == profile.Reviewer && !moved {
					moved = true
					moveMain(w)
				}
				return "", false, false
			}
			d := w.newRun(func(st *run.State) { branchRun(st) })
			st := mustLoop(t, w, d)
			if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.CheckFixSeq != 1 {
				t.Fatalf("%s in round %d, %d check fixes: %s", st.Status, st.Round, st.CheckFixSeq, st.Reason)
			}
			if !slices.ContainsFunc(eventsOf(t, d, KindVerdict), func(e harness.Event) bool {
				return strings.HasPrefix(e.Text, "round 1:") && strings.Contains(e.Text, "conflicts with main at "+mainMoved[:10])
			}) {
				t.Errorf("round 1's verdict does not say it conflicts: %+v", eventsOf(t, d, KindVerdict))
			}
			if len(w.repo.mergeTrees) < 2 || !strings.HasPrefix(w.repo.mergeTrees[1], mainMoved+" ") {
				t.Errorf("the verdict's MergeTree calls = %v; want the second from %s", w.repo.mergeTrees, mainMoved)
			}
			if !slices.ContainsFunc(w.repo.commits, func(c git.Commit) bool {
				return strings.HasPrefix(c.Subject, "Merge origin/main at ")
			}) {
				t.Errorf("no merge of main was committed: %+v", w.repo.commits)
			}
		})
	})
}

func TestABranchRunsReviewReadsItsFilesFromGit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		w.repo.diffFiles = []review.File{{Path: "new.go", Additions: 5, Deletions: 2}, {Path: "other.go", Additions: 1}}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("%s round %d: %s", st.Status, st.Round, st.Reason)
		}
		if len(w.prompts[profile.Reviewer]) != 1 {
			t.Fatalf("%d reviewer prompts, want 1", len(w.prompts[profile.Reviewer]))
		}
		prompt := w.prompts[profile.Reviewer][0]
		for _, want := range []string{"- new.go (+5/-2)", "- other.go (+1/-0)"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("the reviewer prompt lacks %q:\n%s", want, prompt)
			}
		}
		if len(w.repo.diffs) == 0 || w.repo.diffs[0] != "origin/main "+st.Reviewed {
			t.Errorf("DiffFiles calls = %v; want origin/main %s", w.repo.diffs, st.Reviewed)
		}
		if !strings.Contains(prompt, "The checks on "+short(st.Reviewed)+": none reported.") {
			t.Errorf("the reviewer prompt does not say no checks: %v", grepLine(prompt, "The checks on"))
		}

		w2 := newWorld(t)
		w2.noGH = true
		w2.agent.findings = map[int][]review.Finding{1: {}}
		w2.repo.diffErr = errors.New("diff boom")
		d2 := w2.newRun(func(st *run.State) { branchRun(st) })
		st2 := mustLoop(t, w2, d2)
		if st2.Status != run.Stopped || !strings.Contains(st2.Reason, "listing the files kingpin/1-do-x on origin changes: diff boom") {
			t.Errorf("DiffFiles error: %s %q; want a stop listing the files", st2.Status, st2.Reason)
		}
	})
}

// grepLine returns the line of text that holds sub, for an error message.
func grepLine(text, sub string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, sub) {
			return line
		}
	}
	return ""
}

func TestKillAtEveryPointWithoutAPR(t *testing.T) {
	setup := func(w *world) *run.Dir {
		w.noGH = true
		w.agent.delegate = true
		w.agent.question = status.Cheap
		w.agent.describe = true
		moveMain(w)
		return w.newRun(func(st *run.State) {
			branchRun(st)
			withSidekick(st)
			st.Unattended = true
		})
	}
	var baseline *world
	var baselineFiles map[string]string
	var baselineDesc string
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("baseline: %s: %s", st.Status, st.Reason)
		}
		if st.Round != 2 || st.CheckFixSeq != 1 || st.Tasks != 1 {
			t.Fatalf("baseline: round %d check fixes %d tasks %d", st.Round, st.CheckFixSeq, st.Tasks)
		}
		baseline = w
		baselineFiles = branchComments(t, d)
		body, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		baselineDesc = string(body)
		for _, point := range []string{"describe:before", "describe:after", "comment:before", "comment:after"} {
			if !slices.Contains(w.points, point) {
				t.Errorf("the baseline has no crash point %q: %v", point, w.points)
			}
		}
	})
	if t.Failed() {
		return
	}
	t.Logf("%d crash points: %s", len(baseline.points), strings.Join(baseline.points, " "))
	for k := 1; k <= len(baseline.points); k++ {
		point := baseline.points[k-1]
		t.Run(fmt.Sprintf("%02d-%s", k, point), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := setup(w)
				w.crashAt = k
				crashed, err := w.loop(t.Context(), d)
				if crashed == "" {
					t.Fatalf("no crash at point %d (err %v)", k, err)
				}
				w.crashAt = 0
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("after a crash at %s: %s: %s", crashed, st.Status, st.Reason)
				}
				files := branchComments(t, d)
				var gotNames, wantNames []string
				for name := range files {
					gotNames = append(gotNames, withoutTurn(name))
				}
				for name := range baselineFiles {
					wantNames = append(wantNames, withoutTurn(name))
				}
				slices.Sort(gotNames)
				slices.Sort(wantNames)
				if !reflect.DeepEqual(gotNames, wantNames) {
					t.Errorf("comment files after a crash at %s = %v, baseline %v", crashed, gotNames, wantNames)
				}
				counts := branchMarkerCounts(files)
				if len(counts) == 0 {
					t.Errorf("after a crash at %s: no comment markers", crashed)
				}
				for marker, n := range counts {
					if n != 1 {
						t.Errorf("after a crash at %s: marker %s appears %d times", crashed, marker, n)
					}
				}
				body, err := os.ReadFile(d.File(run.DescriptionFile))
				if err != nil {
					t.Fatal(err)
				}
				if string(body) != baselineDesc {
					t.Errorf("the description after a crash at %s is not the baseline's:\n%s\nbaseline\n%s", crashed, body, baselineDesc)
				}
				if got, want := strings.Join(w.repo.shas(), " "), strings.Join(baseline.repo.shas(), " "); got != want {
					t.Errorf("commits after a crash at %s = %s, baseline %s", crashed, got, want)
				}
				if !reflect.DeepEqual(w.completed, baseline.completed) {
					t.Errorf("finished turns after a crash at %s = %v, baseline %v", crashed, w.completed, baseline.completed)
				}
				if w.removed != 1 {
					t.Errorf("worktree removed %d times after a crash at %s", w.removed, crashed)
				}
			})
		})
	}
}

func TestAChangedVerdictIsRecordedOnceWithoutAPR(t *testing.T) {
	setup := func(t *testing.T, w *world) *run.Dir {
		t.Helper()
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 1 {
			t.Fatalf("before the edit: %s round %d: %s", st.Status, st.Round, st.Reason)
		}
		st.Status = run.Stopped
		st.Step = StepReview
		st.Ended = time.Time{}
		st.Ready = false
		if err := d.Save(st); err != nil {
			t.Fatal(err)
		}
		moveMain(w)
		return d
	}
	var base, verdictBefore, verdictAfter int
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(t, w)
		base = len(w.points)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 || st.CheckFixSeq != 1 {
			t.Fatalf("after the resume: %s round %d, %d check fixes: %s", st.Status, st.Round, st.CheckFixSeq, st.Reason)
		}
		verdictPath := d.File("rounds", "1", "comments", "verdict.md")
		body, err := os.ReadFile(verdictPath)
		if err != nil {
			t.Fatalf("no verdict comment: %v", err)
		}
		marker := review.Marker(st.ID, 1, "verdict")
		if !strings.HasPrefix(string(body), marker) {
			t.Errorf("verdict.md does not start with its marker %q:\n%s", marker, body)
		}
		if !strings.Contains(string(body), "The branch conflicts with main at `"+short(mainMoved)+"`.") {
			t.Errorf("verdict.md lacks the branch conflict line:\n%s", body)
		}
		resumed := w.points[base:]
		for i, p := range resumed {
			switch {
			case p == "comment:before" && verdictBefore == 0:
				verdictBefore = base + i + 1
			case p == "comment:after" && verdictAfter == 0:
				verdictAfter = base + i + 1
			}
		}
		if verdictBefore == 0 || verdictAfter == 0 {
			t.Fatalf("the resumed run logged no verdict comment crash points: %v", resumed)
		}
	})
	if t.Failed() {
		return
	}
	for _, c := range []struct {
		name string
		at   int
	}{{"comment-before", verdictBefore}, {"comment-after", verdictAfter}} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := setup(t, w)
				delta := c.at - base
				w.crashAt = len(w.points) + delta
				crashed, err := w.loop(t.Context(), d)
				if crashed == "" {
					t.Fatalf("no crash at %s (err %v)", c.name, err)
				}
				w.crashAt = 0
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready || st.Round != 2 {
					t.Fatalf("after a crash at %s: %s round %d: %s", crashed, st.Status, st.Round, st.Reason)
				}
				marker := review.Marker(st.ID, 1, "verdict")
				files := branchComments(t, d)
				holders := 0
				for name, body := range files {
					if strings.Contains(body, marker) {
						holders++
						if name != "rounds/1/comments/verdict.md" {
							t.Errorf("the verdict marker is in %s", name)
						}
					}
				}
				if holders != 1 {
					t.Errorf("the verdict marker is in %d files, want 1: %v", holders, files)
				}
				if _, ok := files["rounds/1/comments/verdict.md"]; !ok {
					t.Errorf("verdict.md is missing: %v", files)
				}
			})
		})
	}
}
