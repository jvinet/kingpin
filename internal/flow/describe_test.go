package flow

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pinpredict/kingpin/internal/github"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/review"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// aboutTheDescription is a finding about the pull request's description
// alone: no commit can fix it.
var aboutTheDescription = review.Finding{Severity: "low", Path: "PR description",
	What: "the description says X works on every input, and it fails on an empty one"}

// fixComments are the run's fix comments, in the order they were posted.
func fixComments(w *world) []string {
	var out []string
	for _, c := range w.gh.comments {
		if strings.Contains(c.Body, "kind=fix-") || strings.Contains(c.Body, "kind=check-fix-") {
			out = append(out, c.Body)
		}
	}
	return out
}

// infos are the run's info lines.
func infos(w *world) []string {
	var out []string
	for _, e := range w.events {
		if e.Kind == KindInfo {
			out = append(out, e.Text)
		}
	}
	return out
}

// fixOnce replaces the lead's first reply to a review's findings with fs.
func fixOnce(w *world, fs func() status.FixedStatus) {
	sent := false
	w.agent.override = func(role, prompt string) (string, bool, bool) {
		if role == profile.Lead && !sent && strings.Contains(prompt, "## Step: fix the review's findings") {
			sent = true
			return reply("Fixed.", fs()), false, true
		}
		return "", false, false
	}
}

// A fix corrects the pull request's description in its status: the lead
// cannot edit the description, and kingpin wrote it from done's summary and
// requirement map. kingpin writes it again with the fix's, keeps the parts
// that are its own, says so in its output and in the fix comment, and keeps
// the corrected text in run.json. Before this the description stayed as done
// wrote it: on 2026-12-09 a magellan run's three reviews each reported the
// same wrong sentence in it, and the pull request merged with it.
func TestAFixCorrectsTheDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
			aboutTheDescription,
		}}
		var fix string
		fixOnce(w, func() status.FixedStatus {
			fix = w.repo.commit("fix: round 1")
			return status.FixedStatus{Status: "fixed",
				Fixes:        []status.Fix{{Item: "R1-F1", Commit: fix[:10]}, {Item: "R1-F2", Commit: fix[:10], Description: true}},
				Summary:      "Makes X work, except on an empty input.",
				Requirements: []status.Requirement{{Requirement: "X works", Commits: []string{fix[:10]}, Test: "TestX and TestXEmpty"}}}
		})
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		body := w.gh.prs[0].Body
		for _, want := range []string{
			"Makes X work, except on an empty input.\n\n## Requirements\n\n| Requirement | Commits | Test |\n|---|---|---|\n" +
				"| X works | " + fix[:10] + " | TestX and TestXEmpty |\n\nCloses https://github.com/o/r/issues/1\n",
			"keep the API", "\n---\nOpened by kingpin run `r-1`.",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the description lacks %q:\n%s", want, body)
			}
		}
		if strings.Contains(body, "Makes X work.") || strings.Contains(body, "| TestX |") {
			t.Errorf("the description keeps what the fix corrected:\n%s", body)
		}
		if st.Done.Summary != "Makes X work, except on an empty input." || st.Done.Requirements[0].Test != "TestX and TestXEmpty" || st.Done.Requirements[0].Commits[0] != fix {
			t.Errorf("run.json's done is not the corrected one: %+v", st.Done)
		}
		if want := "corrected the description of " + w.gh.prs[0].URL + " with the lead's text: the summary and the requirement map"; !slices.Contains(infos(w), want) {
			t.Errorf("no line says %q: %q", want, infos(w))
		}
		fixes := fixComments(w)
		if len(fixes) != 1 || !strings.Contains(fixes[0], "| R1-F1 | fixed in "+fix[:10]+" |\n| R1-F2 | fixed in "+fix[:10]+" and in the description |\n") ||
			!strings.Contains(fixes[0], "\nkingpin corrected the pull request's description with the lead's text: the summary and the requirement map.\n") {
			t.Errorf("fix comments:\n%s", strings.Join(fixes, "\n====\n"))
		}
	})
}

// A finding about the description alone is fixed with no commit: its entry
// names the description, and the status corrects it. kingpin pushes nothing,
// and the run goes on to the next round, whose review reads the description
// again. A fix that only rejects still stops for a person.
func TestAFindingIsFixedInTheDescriptionAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {aboutTheDescription}}
		fixOnce(w, func() status.FixedStatus {
			return status.FixedStatus{Status: "fixed", Summary: "Makes X work, except on an empty input.",
				Fixes: []status.Fix{{Item: "R1-F1", Description: true, Note: "it now names the empty input"}}}
		})
		d := w.newRun(func(st *run.State) { st.Limits.BlockOn = "low" })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		if w.repo.pushes != 1 || len(w.repo.shas()) != 1 {
			t.Errorf("%d pushes and commits %v: a fix in the description pushes nothing", w.repo.pushes, w.repo.shas())
		}
		body := w.gh.prs[0].Body
		if !strings.HasPrefix(body, "Makes X work, except on an empty input.\n\n## Requirements\n") || !strings.Contains(body, "| TestX |") {
			t.Errorf("the description is not the corrected summary over the map it had:\n%s", body)
		}
		fixes := fixComments(w)
		if len(fixes) != 1 {
			t.Fatalf("%d fix comments", len(fixes))
		}
		for _, want := range []string{
			"## kingpin: fixes for round 1's review: nothing pushed\n",
			"| R1-F1 | fixed in the description. it now names the empty input |\n",
			"\nkingpin corrected the pull request's description with the lead's text: the summary.\n",
		} {
			if !strings.Contains(fixes[0], want) {
				t.Errorf("the fix comment lacks %q:\n%s", want, fixes[0])
			}
		}
		if strings.Contains(fixes[0], "Pushed `") {
			t.Errorf("the fix comment says something was pushed:\n%s", fixes[0])
		}
		if len(w.prompts[profile.Reviewer]) != 2 || !strings.Contains(w.prompts[profile.Reviewer][1], "round 2") {
			t.Errorf("no second review read the corrected description: %d reviews", len(w.prompts[profile.Reviewer]))
		}
	})
}

// A fix that rejects every item it was asked about made no commit, and stops
// for a person as before, even when it corrects the description for a finding
// below the gate. The correction is not lost: kingpin writes it before it
// stops.
func TestARejectionStopsWithTheDescriptionCorrected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
			aboutTheDescription,
		}}
		fixOnce(w, func() status.FixedStatus {
			return status.FixedStatus{Status: "fixed", Summary: "Makes X work, except on an empty input.",
				Fixes: []status.Fix{{Item: "R1-F1", Rejected: "the map is made on line 2"}, {Item: "R1-F2", Description: true}}}
		})
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "made no commit") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if body := w.gh.prs[0].Body; !strings.HasPrefix(body, "Makes X work, except on an empty input.\n") {
			t.Errorf("the description was not corrected before the stop:\n%s", body)
		}
		if st.Done.Summary != "Makes X work, except on an empty input." {
			t.Errorf("run.json's summary is %q", st.Done.Summary)
		}
		fixes := fixComments(w)
		if len(fixes) != 1 || !strings.Contains(fixes[0], "nothing pushed") || !strings.Contains(fixes[0], "| R1-F1 | rejected: the map is made on line 2 |") ||
			!strings.Contains(fixes[0], "| R1-F2 | fixed in the description |") || !strings.Contains(fixes[0], "description with the lead's text: the summary.") {
			t.Errorf("fix comments:\n%s", strings.Join(fixes, "\n====\n"))
		}
		if st = mustLoop(t, w, d); st.Status != run.Ended {
			t.Fatalf("after resume: %s: %s", st.Status, st.Reason)
		}
	})
}

// The turn kingpin gives the lead to commit what it left uncommitted ends with
// the step's status again, and kingpin reads that one in place of the first.
// So a fix's correction of the description has to come again with it, and
// the prompt asks for the whole status.
func TestTheTurnToCommitTakesTheWholeStatusAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			first := strings.Contains(prompt, "## Step: fix the review's findings")
			if role != profile.Lead || !first && !strings.Contains(prompt, "## Uncommitted changes") {
				return "", false, false
			}
			w.repo.dirty = ""
			if first {
				w.repo.dirty = "?? scratch.txt"
			}
			return reply("Fixed.", status.FixedStatus{Status: "fixed", Summary: "Makes X work, except on an empty input.",
				Fixes: []status.Fix{{Item: "R1-F1", Commit: w.repo.commit("fix: round 1")[:10]}}}), false, true
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		asked := leadPrompt(t, w, "## Uncommitted changes")
		if want := "Then end your turn with `fixed` again,\nwith its whole status block: kingpin reads the new status in place of the last\none."; !strings.HasSuffix(asked, want) {
			t.Errorf("the turn to commit does not ask for the whole status again:\n%s", asked)
		}
		if body := w.gh.prs[0].Body; !strings.HasPrefix(body, "Makes X work, except on an empty input.\n") {
			t.Errorf("the description is not the one the second status corrected:\n%s", body)
		}
	})
}

// kingpin sends back a correction of the description that it cannot take,
// and the correction shows the step's block again, with how a status corrects
// the description.
func TestADescriptionCorrectionKingpinCannotTake(t *testing.T) {
	for _, c := range []struct {
		name    string
		fixed   status.FixedStatus
		problem string
	}{
		{name: "an entry with no correction beside it",
			fixed:   status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Description: true}}},
			problem: `- fixes: "R1-F1" is fixed in the description, and the status has neither the "summary" nor the "requirements" that correct it` + "\n"},
		{name: "a summary and a map that change nothing",
			fixed: status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Description: true}}, Summary: " Makes X work.\n",
				Requirements: []status.Requirement{{Requirement: "X works", Commits: []string{sha("feat: implement X")[:10]}, Test: "TestX"}}},
			problem: `- fixes: "R1-F1" is fixed in the description, and the "summary" and "requirements" you sent are the ones it has: nothing in it would change` + "\n"},
		{name: "a summary with the parts kingpin writes",
			fixed: status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Description: true}},
				Summary: "Makes X work, except on an empty input.\n\n## Requirements\n\n| Requirement | Commits | Test |"},
			problem: `- summary: give only the description's text above "## Requirements": kingpin writes the requirement map from "requirements", and the issue, the decisions and the last line itself` + "\n"},
		{name: "a summary with kingpin's last line",
			fixed: status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Description: true}},
				Summary: "Makes X work, except on an empty input.\n\n---\nOpened by kingpin run `r-1`."},
			problem: `- summary: give only the description's text above "## Requirements"`},
		{name: "a summary with the decisions",
			fixed: status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Description: true}},
				Summary: "Makes X work, except on an empty input.\n\n<!-- kingpin:decisions -->\n## Decisions"},
			problem: `- summary: give only the description's text above "## Requirements"`},
		{name: "an entry that is not a finding",
			fixed: status.FixedStatus{Status: "fixed", Summary: "Makes X work, except on an empty input.",
				Fixes: []status.Fix{{Item: "R1-F1", Description: true}, {Item: "ci", Description: true}}},
			problem: `- fixes: "ci" is not one of the review's findings, and only a finding can be fixed in the description: name the commit that fixes it, or reject it` + "\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.findings = map[int][]review.Finding{1: {aboutTheDescription}}
				sent := false
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					switch {
					case role != profile.Lead:
					case !sent && strings.Contains(prompt, "## Step: fix the review's findings"):
						sent = true
						return reply("Fixed.", c.fixed), false, true
					case strings.Contains(prompt, "## kingpin could not accept your status"):
						return reply("Fixed.", status.FixedStatus{Status: "fixed", Summary: "Makes X work, except on an empty input.",
							Fixes: []status.Fix{{Item: "R1-F1", Description: true}}}), false, true
					}
					return "", false, false
				}
				d := w.newRun(func(st *run.State) { st.Limits.BlockOn = "low" })
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || st.Round != 2 {
					t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
				}
				correction := leadPrompt(t, w, "## kingpin could not accept your status")
				if !strings.Contains(correction, c.problem) {
					t.Errorf("the correction lacks %q:\n%s", c.problem, correction)
				}
				if n := strings.Count(correction, "\n- "); n != 1 {
					t.Errorf("the correction names %d problems, want this one alone:\n%s", n, correction)
				}
				if want := "`fixed` ends this step, with this status block:\n\n" + describedFix(7); !strings.Contains(correction, want) {
					t.Errorf("the correction does not show how a fix corrects the description:\n%s", correction)
				}
			})
		})
	}
}

// describedFix is what a fix of a review's findings is shown, in a run whose
// pull request, number pr, kingpin opened. describedCheckFix is what a fix of
// failing checks is shown there.
func describedFix(pr int) string {
	return "```json\n" +
		"{\"status\": \"fixed\", \"fixes\": [\n" +
		"  {\"item\": \"<finding ID>\", \"commit\": \"<sha>\", \"note\": \"...\"},\n" +
		"  {\"item\": \"<finding ID>\", \"description\": true, \"note\": \"...\"},\n" +
		"  {\"item\": \"<finding ID>\", \"rejected\": \"why the finding is wrong, with the evidence\"}],\n" +
		correctsTheDescription(pr) + " A finding\n" +
		"that is fixed there alone has `\"description\": true` in its entry, in place of\n" +
		"a commit."
}

func describedCheckFix(pr int) string {
	return "```json\n" +
		"{\"status\": \"fixed\", \"fixes\": [\n" +
		"  {\"item\": \"<check name>\", \"commit\": \"<sha>\", \"note\": \"...\"},\n" +
		"  {\"item\": \"<check name>\", \"rejected\": \"why, with the evidence\"}],\n" +
		correctsTheDescription(pr)
}

func correctsTheDescription(pr int) string {
	return " \"summary\": \"the corrected description, when it changes\",\n" +
		" \"requirements\": [{\"requirement\": \"...\", \"commits\": [\"<sha>\"], \"test\": \"...\"}]}\n" +
		"```\n\n" +
		"`summary` and `requirements` correct the pull request's description, which\n" +
		"kingpin wrote from your `done` and you cannot edit. Send them only when a\n" +
		"finding is about the description, or when your fix makes a sentence or a row of\n" +
		"it untrue (a count of tests, a name, a commit): `summary` is the whole text\n" +
		"above its Requirements heading, as it now reads, and `requirements` is the\n" +
		"whole map. Read the description as it stands with `gh pr view " + strconv.Itoa(pr) + "`."
}

// A fix is shown how its status corrects the description: the fix of a
// review's findings, and the fix of failing checks, which is not offered an
// entry for it, since no failing check is fixed in the description.
func TestAFixIsShownHowToCorrectTheDescription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		// The first pushed commit fails its check, as in TestKillAtEveryPoint.
		failed := map[string]bool{}
		w.gh.checksFor = func(sha string, since time.Duration) []review.CheckRun {
			switch {
			case since < time.Minute:
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPending}}
			case len(failed) == 0 || failed[sha]:
				failed[sha] = true
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: "https://ci/1"}}
			}
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass}}
		}
		d := w.newRun(nil)
		if st := mustLoop(t, w, d); st.Status != run.Ended || st.CheckFixSeq != 1 || st.Round != 2 {
			t.Fatalf("%s %q check fixes %d round %d", st.Status, st.Reason, st.CheckFixSeq, st.Round)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings")
		if want := "Then end your turn with `fixed`: one entry for each blocking finding, by its ID.\n\n" +
			describedFix(7) + "\n\nYou can still end with "; !strings.Contains(fix, want) {
			t.Errorf("the fix prompt does not say how a fix corrects the description:\n%s", fix)
		}
		checkFix := leadPrompt(t, w, "## Step: fix failing checks")
		if want := "Then end your turn with `fixed`: one entry for each failing check, by its name.\n\n" +
			describedCheckFix(7) + "\n\nYou can still end with "; !strings.Contains(checkFix, want) {
			t.Errorf("the check fix's prompt does not say how a fix corrects the description:\n%s", checkFix)
		}
	})
}

// In kingpin review, the pull request's description is a person's: kingpin
// did not write it and does not rewrite it. The fix is not shown the
// correction, and a status that sends one is sent back.
func TestAReviewRunLeavesTheDescriptionAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		head := w.repo.commit("feat: a person's change")
		if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
			t.Fatal(err)
		}
		const theirs = "A person's description.\n"
		pr := &github.PR{Number: 7, URL: "https://github.com/o/r/pull/7", Title: "feat: X", Body: theirs, HeadRefName: w.repo.branch, BaseRefName: "main", State: "OPEN"}
		w.gh.prs = append(w.gh.prs, pr)
		sent := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			first := !sent && strings.Contains(prompt, "## Step: fix the review's findings")
			if role != profile.Lead || !first && !strings.Contains(prompt, "## kingpin could not accept your status") {
				return "", false, false
			}
			sent = true
			fs := status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Commit: w.repo.commit("fix: round 1")[:10]}}}
			if first {
				fs.Summary = "A better description."
			}
			return reply("Fixed.", fs), false, true
		}
		d := w.newRun(func(st *run.State) {
			st.Kind, st.Issue, st.Pushed = run.KindReview, nil, head
			st.PR = &run.PR{Number: pr.Number, URL: pr.URL}
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings")
		if strings.Contains(fix, "summary") || strings.Contains(fix, `"description"`) ||
			!strings.Contains(fix, "  {\"item\": \"<finding ID>\", \"rejected\": \"why the finding is wrong, with the evidence\"}]}\n```\n\nYou can still end with") {
			t.Errorf("a review run's fix prompt offers to correct the description:\n%s", fix)
		}
		correction := leadPrompt(t, w, "## kingpin could not accept your status")
		if want := "- fixed: kingpin did not write this pull request's description and does not rewrite it: send no \"summary\", " +
			"no \"requirements\" and no \"description\"; reject a finding about the description alone, and say what the description should say\n"; !strings.Contains(correction, want) {
			t.Errorf("the correction lacks %q:\n%s", want, correction)
		}
		if w.gh.prs[0].Body != theirs || w.gh.edits != 0 {
			t.Errorf("kingpin edited a person's description %d times:\n%s", w.gh.edits, w.gh.prs[0].Body)
		}
	})
}
