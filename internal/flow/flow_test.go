package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

func mustLoop(t *testing.T, w *world, d *run.Dir) *run.State {
	t.Helper()
	if crashed, err := w.loop(t.Context(), d); crashed != "" || err != nil {
		t.Fatalf("loop: crashed at %q, err %v", crashed, err)
	}
	return w.state(d)
}

// The whole loop with no sidekick: clarify, implement, publish, checks,
// review round 1 with a blocking finding, a fix, and a clean round 2.
func TestShipToReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !strings.HasPrefix(st.Reason, "ready to merge") {
			t.Fatalf("status %s: %s", st.Status, st.Reason)
		}
		// With no sidekick, the line that ends the run counts no briefs.
		if want := "ready to merge: " + w.gh.prs[0].URL + ", round 2"; st.Reason != want {
			t.Errorf("reason %q, want %q", st.Reason, want)
		}
		if st.Round != 2 || w.gh.creates != 1 {
			t.Errorf("round %d, PRs created %d", st.Round, w.gh.creates)
		}
		body := w.gh.prs[0].Body
		for _, want := range []string{"Makes X work.", "| X works |", "| TestX |", "Closes https://github.com/o/r/issues/1",
			"**keep the API**", "_The lead's own choice._", "Opened by kingpin run `r-1`"} {
			if !strings.Contains(body, want) && (want != "**keep the API**" || !strings.Contains(body, "keep the API")) {
				t.Errorf("PR body lacks %q:\n%s", want, body)
			}
		}
		m := w.gh.markers()
		if m["round=1 kind=review"] != 1 || m["round=2 kind=review"] != 1 || len(m) != 3 {
			t.Errorf("comment markers: %v", m)
		}
		if w.removed != 1 {
			t.Errorf("worktree removed %d times", w.removed)
		}
		if !w.repo.branchDeleted() {
			t.Error("the local branch stayed, though origin has all its commits")
		}
		// A PR that is ready to merge is not one to close.
		evs, _ := d.Events()
		for _, e := range evs {
			if strings.Contains(e.Text, "gh pr close") {
				t.Errorf("a ready run says how to close its PR: %q", e.Text)
			}
		}
		// The fix answered R1-F1, and the second review checked it against the code.
		if !strings.Contains(w.prompts["reviewer"][1], "R1-F1 [med] `a.go:3`") {
			t.Errorf("round 2's reviewer was not given round 1's blocking finding:\n%s", w.prompts["reviewer"][1])
		}
		// Each round's review is a fresh session.
		s, _ := d.Sessions()
		if s["reviewer"].Round != 2 {
			t.Errorf("reviewer session %+v", s["reviewer"])
		}
		// The lead's first turn carries the fixed part, later turns do not.
		lead := w.prompts["lead"]
		if !strings.Contains(lead[0], "## What kingpin does, and you do not") || strings.Contains(lead[1], "## What kingpin does") {
			t.Error("the fixed part is not on the lead's first turn only")
		}
		if !strings.Contains(lead[0], review.AngleBrackets) {
			t.Error("the lead's fixed part does not ask for angle brackets in backticks")
		}
		// With no sidekick, the lead does all the work: the plan is not asked
		// who does each piece, and the split this lead sends anyway is dropped.
		if strings.Contains(lead[0], `"work"`) || st.Work != nil {
			t.Errorf("a run with no sidekick asks for the split, or keeps it: %+v", st.Work)
		}
		for _, e := range w.events {
			if e.Kind == KindPlan || (e.Kind == KindWarning && strings.Contains(e.Text, "sidekick")) {
				t.Errorf("a run with no sidekick logs %s %q", e.Kind, e.Text)
			}
		}
	})
}

// A turn's cost counts from what its session had cost when its last turn
// finished: the loop keeps that figure in sessions.json, gives it back in the
// next turn's Spec, and adds up the turns' own costs in run.json. Each round's
// review is a new session, which starts from nothing.
func TestSessionCostCarriesToTheNextTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.turnCost = 0.5
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 {
			t.Fatalf("status %s, round %d: %s", st.Status, st.Round, st.Reason)
		}
		leadTurns := w.completed[profile.Lead]
		var want []float64
		for i := range leadTurns {
			want = append(want, 0.5*float64(i))
		}
		if !slices.Equal(w.spent[profile.Lead], want) {
			t.Errorf("the lead's session was opened with %v; want %v, what its finished turns had cost", w.spent[profile.Lead], want)
		}
		if got := w.spent[profile.Reviewer]; !slices.Equal(got, []float64{0, 0}) {
			t.Errorf("the reviewer's sessions were opened with %v; want each round's from nothing", got)
		}
		s, _ := d.Sessions()
		if got := s[profile.Lead].CostUSD; got != 0.5*float64(leadTurns) {
			t.Errorf("sessions.json: the lead's session cost $%g; want $%g", got, 0.5*float64(leadTurns))
		}
		if got := s[profile.Reviewer].CostUSD; got != 0.5 {
			t.Errorf("sessions.json: round 2's review cost $%g; want $0.5", got)
		}
		if got := st.Usage[profile.Lead].CostUSD; got != 0.5*float64(leadTurns) {
			t.Errorf("run.json: the lead cost $%g over %d turns; want $%g", got, leadTurns, 0.5*float64(leadTurns))
		}
		if got := st.Usage[profile.Reviewer].CostUSD; got != 1 {
			t.Errorf("run.json: the reviews cost $%g; want $1", got)
		}
	})
}

// workEvents are the run's plan lines, and its warnings that name the
// sidekick, in order, each with where it is filed. The plan's lines are filed
// under the Clarify turn that made the plan, and a keep under the Implement
// turn that decided it.
func workEvents(t *testing.T, w *world) (plan, warnings []string) {
	t.Helper()
	for _, e := range w.events {
		switch {
		case e.Kind == KindPlan:
			at := place{StepClarify, 0, 0}
			if strings.HasPrefix(e.Text, "lead: keeps ") {
				at.step = StepImplement
			}
			if e.Role != profile.Lead || e.Turn == 0 || placeOf(e) != at {
				t.Errorf("plan line %q is the %q's, turn %d, filed at %+v", e.Text, e.Role, e.Turn, placeOf(e))
			}
			plan = append(plan, e.Text)
		case e.Kind == KindWarning && strings.Contains(e.Text, "sidekick"):
			warnings = append(warnings, fmt.Sprintf("%s: %s", e.Step, e.Text))
		}
	}
	return plan, warnings
}

// With a sidekick bound, the plan says who does each piece of it, and the
// person running the run sees that as the plan is accepted, a line a piece,
// under the lead's Clarify turn.
func TestThePlanShowsWhoDoesEachPiece(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || len(st.Work) != 2 || st.Tasks != 1 {
			t.Fatalf("%s %q work %+v tasks %d", st.Status, st.Reason, st.Work, st.Tasks)
		}
		if !strings.Contains(w.prompts["lead"][0], `"work": [`) {
			t.Errorf("the Clarify prompt does not ask who does each piece:\n%s", w.prompts["lead"][0])
		}
		plan, warnings := workEvents(t, w)
		if want := []string{"sidekick: 1. X in a.go, with its test", "lead: 2. the doc line (one line)"}; !slices.Equal(plan, want) {
			t.Errorf("plan lines %q, want %q", plan, want)
		}
		if len(warnings) != 0 {
			t.Errorf("a plan that gives the sidekick work, delegated, warns: %q", warnings)
		}
		if !strings.HasSuffix(st.Reason, ", round 2; 1 brief to the sidekick") {
			t.Errorf("the run's end does not count its briefs: %q", st.Reason)
		}
	})
}

// A plan that keeps every piece for the lead gives its reasons, and warns
// that the sidekick gets nothing, before Implement starts; Implement's end
// warns again, and the run's end counts no brief.
func TestAPlanThatKeepsEveryPieceWarns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Tasks != 0 {
			t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
		}
		plan, warnings := workEvents(t, w)
		if want := []string{"lead: 1. X in a.go (a one-line change)"}; !slices.Equal(plan, want) {
			t.Errorf("plan lines %q, want %q", plan, want)
		}
		want := []string{
			"clarify: the lead will do the whole plan itself: no piece goes to the sidekick (side)",
			"implement: implement ended with no brief to the sidekick (side): the lead did the implementation itself",
		}
		if !slices.Equal(warnings, want) {
			t.Errorf("warnings\n%q, want\n%q", warnings, want)
		}
		if !strings.HasSuffix(st.Reason, ", round 2; 0 briefs to the sidekick") {
			t.Errorf("the run's end does not count its briefs: %q", st.Reason)
		}
	})
}

// Implement's end warns when the lead sent the sidekick no brief in it, even
// when its plan gave the sidekick work, or the sidekick read for it in
// Clarify.
func TestImplementWithNoBriefWarns(t *testing.T) {
	const idle = "implement: implement ended with no brief to the sidekick (side): the lead did the implementation itself"
	for _, c := range []struct {
		name        string
		work        []status.Piece
		readFirst   bool // the lead delegates reading in Clarify
		warnings    []string
		briefsAtEnd string
	}{
		{name: "the plan gave the sidekick a piece",
			work:     []status.Piece{{Piece: "X in a.go, with its test", By: status.BySidekick}},
			warnings: []string{idle + ", though its plan gave the sidekick 1 piece"}, briefsAtEnd: "; 0 briefs to the sidekick"},
		{name: "the sidekick read in Clarify",
			work:        []status.Piece{{Piece: "X in a.go", By: status.ByLead, Why: "one line"}},
			readFirst:   true,
			warnings:    []string{"clarify: the lead will do the whole plan itself: no piece goes to the sidekick (side)", idle},
			briefsAtEnd: "; 1 brief to the sidekick"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.work = c.work
				read := !c.readFirst
				w.agent.override = func(role, _ string) (string, bool, bool) {
					if role == profile.Lead && !read {
						read = true
						return reply("Brief: read a.go and say what X touches.", map[string]string{"status": "delegate"}), false, true
					}
					return "", false, false
				}
				d := w.newRun(withSidekick)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended {
					t.Fatalf("%s %q", st.Status, st.Reason)
				}
				if _, warnings := workEvents(t, w); !slices.Equal(warnings, c.warnings) {
					t.Errorf("warnings\n%q, want\n%q", warnings, c.warnings)
				}
				if !strings.HasSuffix(st.Reason, c.briefsAtEnd) {
					t.Errorf("reason %q does not end with %q", st.Reason, c.briefsAtEnd)
				}
			})
		})
	}
}

// With a sidekick bound, a plan that does not say who does each piece is sent
// back for a correction, like any status that fails validation.
func TestAPlanWithoutTheSplitIsSentBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		sent := false
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Lead && !sent {
				sent = true
				return reply("The plan: make X work.", status.ReadyStatus{Status: "ready"}), false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || len(st.Work) != 1 {
			t.Fatalf("%s %q work %+v", st.Status, st.Reason, st.Work)
		}
		if p := w.prompts["lead"][1]; !strings.Contains(p, "## kingpin could not accept your status") || !strings.Contains(p, `"work" is missing or empty`) {
			t.Errorf("the correction does not ask for the split:\n%s", p)
		}
	})
}

// The ready that stopped an earlier run on 2026-12-09: decisions given as
// strings, and pieces whose fields have names of the lead's own. The
// correction names every problem at once, each once for the items that share
// it, and so does the reason the run stops after a second such reply. A resume
// grants one more correction.
func TestACorrectionNamesEveryProblemOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		bad := map[string]any{"status": "ready",
			"work": []map[string]string{
				{"title": "the parser", "owner": "sidekick"},
				{"title": "its tests", "owner": "sidekick"},
				{"title": "the docs", "owner": "lead", "why": "one line"}},
			"decisions": []string{"keep the API", "one migration"}}
		sent := 0
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Lead && sent < 2 {
				sent++
				return reply("The plan: make X work.", bad), false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "failed validation twice") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		problems := []string{
			`decisions[1] and decisions[2]: a string, where kingpin reads an object: {"decision": "...", "why": "..."}`,
			`work[1] to work[3]: no piece`,
			`work[1] to work[3]: "by" must be "lead" or "sidekick", not ""`,
			`decisions[1] and decisions[2]: empty`,
			`work[1] to work[3]: kingpin does not read "owner" or "title"; it reads "piece", "by" and "why"`,
		}
		p := w.prompts["lead"][1]
		if !strings.Contains(p, "\n- "+strings.Join(problems, "\n- ")+"\n") {
			t.Errorf("the correction does not name every problem once:\n%s", p)
		}
		if !strings.Contains(p, "`ready` ends this step, with this status block:\n\n"+readyWorkBlock) {
			t.Errorf("the correction does not show ready's block:\n%s", p)
		}
		if want := strings.Join(problems, "; "); !strings.HasSuffix(st.Reason, want) {
			t.Errorf("the reason the run stopped is\n%s\nwant it to end\n%s", st.Reason, want)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended {
			t.Fatalf("after resume: %s: %s", st.Status, st.Reason)
		}
	})
}

// A prompt after a step's first shows the block that ends the step again, as
// a brief after the sidekick's first shows its report's: a session that
// compacts its history can lose the first prompt, as a lead's did on
// 2026-12-09. While kingpin asks for a brief, done cannot end the step, and
// its block is not shown.
func TestLaterPromptsShowTheirStatusBlockAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		w.agent.question = status.Cheap
		w.agent.work = threePieces
		d := w.newRun(func(st *run.State) {
			withSidekick(st)
			st.Unattended = true
		})
		if st := mustLoop(t, w, d); st.Status != run.Ended || st.Tasks != 2 {
			t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
		}
		ready := "`ready` ends this step, with this status block:\n\n" + readyWorkBlock
		if p := leadPrompt(t, w, "## Answers to your questions"); !strings.Contains(p, ready) {
			t.Errorf("the answers do not show ready's block:\n%s", p)
		}
		done := "`done` ends this step, with this status block:\n\n" + doneBlock
		if p := leadPrompt(t, w, "## Every piece of the plan is briefed or kept"); !strings.Contains(p, done) {
			t.Errorf("the report that closed the last piece does not show done's block:\n%s", p)
		}
		if p := leadPrompt(t, w, "## The sidekick's report on brief 1"); strings.Contains(p, doneBlock) {
			t.Errorf("the report asks for piece 3's brief and shows done's block:\n%s", p)
		}
		briefs := w.prompts[profile.Sidekick]
		if len(briefs) != 2 || strings.Contains(briefs[0], reportShape) || !strings.Contains(briefs[1], reportShape) {
			t.Errorf("only the second brief should show the report's block again: %d briefs\n%s", len(briefs), strings.Join(briefs, "\n====\n"))
		}
	})
}

// A correction shows the block of the status the reply is to end with: the
// one that ends the lead's step, or the sidekick's report. A rejected
// questions status names what it lacks, and shows no other block: it is told
// that its context has to come again, because a person reads the text of the
// reply kingpin accepts beside the questions. Every correction ends by saying
// that its reply takes the place of the one sent back, text and status.
func TestACorrectionShowsTheStatusBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		var lead, side int
		w.agent.override = func(role, _ string) (string, bool, bool) {
			switch {
			case role == profile.Lead && lead == 0:
				lead++
				return reply("I need one decision.", status.QuestionsStatus{Status: "questions",
					Questions: []status.Question{{Question: "Which way?", Recommendation: "a", Cost: "maybe"}}}), false, true
			case role == profile.Sidekick && side == 0:
				side++
				return "Done, but I forgot the status block.", false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		if st := mustLoop(t, w, d); st.Status != run.Ended {
			t.Fatalf("%s %q", st.Status, st.Reason)
		}
		const replaces = "\n\nDo not redo work that is done. Reply again: kingpin reads this reply in place\n" +
			"of the one it sent back, its text as well as its status. End with the corrected\n" +
			"status block as the last thing in your reply."
		lead1 := leadPrompt(t, w, "## kingpin could not accept your status")
		if strings.Contains(lead1, "```json") {
			t.Errorf("the correction of a questions status shows a block:\n%s", lead1)
		}
		if want := "\n\nA person reads the text of the reply kingpin accepts beside its questions,\n" +
			"and not the text of the one it sent back. Give the context again in this\n" +
			"reply, before the corrected status block." + replaces; !strings.HasSuffix(lead1, want) {
			t.Errorf("the correction of a questions status does not ask for its context again:\n%s", lead1)
		}
		side1 := w.prompts[profile.Sidekick][1]
		if !strings.Contains(side1, "## kingpin could not accept your status") || !strings.HasSuffix(side1, reportShape+"\n"+replaces[1:]) {
			t.Errorf("the sidekick's correction does not show the report's block, then what its reply replaces:\n%s", side1)
		}
	})
}

// A review that is sent back has to bring its notes again: kingpin attaches
// the text of the reply it accepts to the review, and the rejected reply's
// notes reach neither notes.md nor the pull request.
func TestACorrectedReviewIsAskedForItsNotesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		sent := false
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Reviewer && !sent {
				sent = true
				n, z := 3, 0
				return reply("Pass 1: the first notes.", review.Reviewed{Status: "reviewed", Findings: []review.Finding{},
					ClaimsChecked: &n, ClaimsWrong: &z, CodePaths: &n, Untested: []review.Untested{}, Behaviors: []review.Behavior{}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 1 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		retry := w.prompts[profile.Reviewer][1]
		for _, want := range []string{
			"kingpin rejected your review's status block because:\n- coverage omits ",
			"Otherwise do not redo the review. Reply again: kingpin attaches the notes in\n" +
				"this reply to the review, in place of the reply it rejected, so write your\n" +
				"notes on the passes again. End with the corrected status block as the last\n" +
				"thing in your reply.\n",
		} {
			if !strings.Contains(retry, want) {
				t.Errorf("the retry lacks %q:\n%s", want, retry)
			}
		}
		notes, err := os.ReadFile(filepath.Join(d.RoundDir(1), "notes.md"))
		if err != nil || string(notes) != "Reviewed every hunk." {
			t.Errorf("notes.md holds %q (%v), want the accepted reply's text", notes, err)
		}
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, "Pass 1: the first notes.") {
				t.Errorf("a comment holds the rejected reply's notes:\n%s", c.Body)
			}
		}
	})
}

func placeOf(e harness.Event) place { return place{e.Step, e.Round, e.Task} }

// Every event is filed where it happened, in events.jsonl as in the sink: the
// pull request under the publish step that opened it, a fix's push and
// comment under the round they fix, and the sidekick's turn under its brief.
func TestEventsAreFiledWhereTheyHappen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 || st.Tasks != 1 {
			t.Fatalf("%s %q round %d tasks %d", st.Status, st.Reason, st.Round, st.Tasks)
		}
		onDisk, err := d.Events()
		if err != nil {
			t.Fatal(err)
		}
		for _, src := range []struct {
			name string
			evs  []harness.Event
		}{{"events.jsonl", onDisk}, {"the sink", w.events}} {
			var steps, pushes, comments []place
			sidekick := 0
			for _, e := range src.evs {
				at := placeOf(e)
				switch {
				case e.Kind == KindStep:
					steps = append(steps, at)
				case e.Kind == KindPush:
					pushes = append(pushes, at)
				case e.Kind == KindComment:
					comments = append(comments, at)
				case e.Kind == KindPR && at != (place{StepPublish, 0, 0}):
					t.Errorf("%s: the pull request is filed at %+v", src.name, at)
				case e.Kind == KindVerdict && (at.step != StepReview || !strings.HasPrefix(e.Text, fmt.Sprintf("round %d:", at.round))):
					t.Errorf("%s: the verdict %q is filed at %+v", src.name, e.Text, at)
				case e.Kind == KindInfo && strings.HasPrefix(e.Text, "brief 1 ") && at.task != 1:
					t.Errorf("%s: %q is filed at %+v", src.name, e.Text, at)
				case e.Role == profile.Sidekick:
					sidekick++
					if at != (place{StepImplement, 0, 1}) {
						t.Errorf("%s: the sidekick's %s event is filed at %+v", src.name, e.Kind, at)
					}
				case e.Role == profile.Lead && at.task != 0:
					t.Errorf("%s: the lead's turn %d %s event is filed under brief %d", src.name, e.Turn, e.Kind, at.task)
				}
			}
			if sidekick == 0 {
				t.Errorf("%s: no sidekick event", src.name)
			}
			want := []place{{StepSetup, 0, 0}, {StepClarify, 0, 0}, {StepImplement, 0, 0}, {StepPublish, 0, 0},
				{StepChecks, 1, 0}, {StepReview, 1, 0}, {StepFix, 1, 0}, {StepChecks, 2, 0}, {StepReview, 2, 0}}
			if !slices.Equal(steps, want) {
				t.Errorf("%s: steps filed at %+v, want %+v", src.name, steps, want)
			}
			if want := []place{{StepPublish, 0, 0}, {StepFix, 1, 0}}; !slices.Equal(pushes, want) {
				t.Errorf("%s: pushes filed at %+v, want %+v", src.name, pushes, want)
			}
			if want := []place{{StepReview, 1, 0}, {StepFix, 1, 0}, {StepReview, 2, 0}}; !slices.Equal(comments, want) {
				t.Errorf("%s: comments filed at %+v, want %+v", src.name, comments, want)
			}
		}
	})
}

// A loop resumed during the sidekick's turn says where the run stands, and
// files the turn under its brief as the first loop did.
func TestResumedLoopFilesEventsWhereTheRunStands(t *testing.T) {
	setup := func(w *world) *run.Dir {
		w.gh.checksFor = passing
		w.agent.delegate = true
		return w.newRun(withSidekick)
	}
	at := 0
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		mustLoop(t, w, setup(w))
		// The third turn is the sidekick's: clarify, the delegation, the brief.
		n := 0
		for i, p := range w.points {
			if p == "turn:before" {
				if n++; n == 3 {
					at = i + 1
					break
				}
			}
		}
	})
	if at == 0 {
		t.Fatal("the baseline has no third turn")
	}
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(w)
		w.crashAt = at
		if crashed, err := w.loop(t.Context(), d); crashed != "turn:before" {
			t.Fatalf("crashed at %q, err %v", crashed, err)
		}
		w.crashAt = 0
		first := len(w.events)
		mustLoop(t, w, d)
		resumed := w.events[first:]
		if e := resumed[0]; e.Kind != KindLoop || placeOf(e) != (place{StepImplement, 0, 1}) {
			t.Errorf("the resumed loop starts with %s %q at %+v", e.Kind, e.Text, placeOf(e))
		}
		sidekick := 0
		for _, e := range resumed {
			if e.Role == profile.Sidekick {
				sidekick++
				if placeOf(e) != (place{StepImplement, 0, 1}) {
					t.Errorf("the sidekick's %s event is filed at %+v", e.Kind, placeOf(e))
				}
			}
		}
		if sidekick == 0 {
			t.Error("the resumed loop ran no sidekick turn")
		}
	})
}

// A run killed at any point resumes and finishes with nothing done twice: one
// PR, each comment once, and no finished turn run again.
func TestKillAtEveryPoint(t *testing.T) {
	setup := func(w *world) *run.Dir {
		w.agent.delegate = true
		w.agent.question = status.Cheap
		w.agent.describe = true
		failedOnce := map[string]bool{}
		w.gh.checksFor = func(sha string, since time.Duration) []review.CheckRun {
			if since < time.Minute {
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketPending}}
			}
			// The first pushed commit fails its check once.
			if len(failedOnce) == 0 || failedOnce[sha] {
				failedOnce[sha] = true
				return []review.CheckRun{{Name: "ci", Bucket: review.BucketFail, Link: "https://ci/1"}}
			}
			return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass}}
		}
		w.agent.findings = map[int][]review.Finding{2: {candidateFinding()}}
		w.agent.untested = map[int][]review.Untested{2: {
			{Path: "a.go", Line: 7, What: "the branch for an empty list", Finding: 1},
		}}
		w.repo.blame = map[string]string{"a.go:7": sha("feat: the sidekick's part")}
		return w.newRun(func(st *run.State) {
			withSidekick(st)
			st.Unattended = true
			st.Limits.FullReviews = 1
		})
	}
	var baseline *world
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 || st.CheckFixSeq != 1 || st.Tasks != 1 {
			t.Fatalf("baseline: %s %q round %d check fixes %d tasks %d", st.Status, st.Reason, st.Round, st.CheckFixSeq, st.Tasks)
		}
		if body := w.gh.prs[0].Body; !strings.HasPrefix(body, "Makes X work, and round 1's fix.\n") {
			t.Fatalf("baseline: the fix did not correct the description:\n%s", body)
		}
		rev, err := readFindings(d, 2)
		if err != nil || len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" || !rev.Findings[0].Exempt {
			t.Fatalf("baseline: round 2 findings %+v, %v; want R2-F1 exempt", rev, err)
		}
		if !hasVerdictContaining(t, d, "1 not blocking after --full-reviews 1") {
			t.Fatal("baseline: no verdict event says 1 not blocking after --full-reviews 1")
		}
		baseline = w
	})
	if t.Failed() {
		return
	}
	t.Logf("%d crash points: %s", len(baseline.points), strings.Join(baseline.points, " "))
	for k := 1; k <= len(baseline.points); k++ {
		t.Run(fmt.Sprintf("%02d-%s", k, baseline.points[k-1]), func(t *testing.T) {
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
				if st.Status != run.Ended || !strings.HasPrefix(st.Reason, "ready to merge") {
					t.Fatalf("after a crash at %s: %s %q", crashed, st.Status, st.Reason)
				}
				if w.gh.creates != 1 {
					t.Errorf("%d PRs created", w.gh.creates)
				}
				m, bm := w.gh.markers(), baseline.gh.markers()
				for k, n := range m {
					if n != 1 {
						t.Errorf("comment %s posted %d times", k, n)
					}
				}
				if len(m) != len(bm) {
					t.Errorf("comments %v, baseline %v", m, bm)
				}
				for role, n := range baseline.completed {
					if w.completed[role] != n {
						t.Errorf("%s: %d finished turns, baseline %d", role, w.completed[role], n)
					}
				}
				if got, want := strings.Join(w.repo.shas(), " "), strings.Join(baseline.repo.shas(), " "); got != want {
					t.Errorf("commits %s, baseline %s", got, want)
				}
				if got, want := w.gh.prs[0].Body, baseline.gh.prs[0].Body; got != want {
					t.Errorf("the description is\n%s\nbaseline\n%s", got, want)
				}
				if w.gh.edits != baseline.gh.edits {
					t.Errorf("the description was edited %d times, baseline %d", w.gh.edits, baseline.gh.edits)
				}
				if got, want := w.state(d).Done.Summary, baseline.state(d).Done.Summary; got != want {
					t.Errorf("run.json's summary is %q, baseline %q", got, want)
				}
				if w.removed != 1 {
					t.Errorf("worktree removed %d times", w.removed)
				}
				rev, err := readFindings(d, 2)
				if err != nil || len(rev.Findings) != 1 || rev.Findings[0].ID != "R2-F1" || !rev.Findings[0].Exempt {
					t.Errorf("after a crash at %s: round 2 findings %+v, %v; want R2-F1 exempt", crashed, rev, err)
				}
				if !hasVerdictContaining(t, d, "1 not blocking after --full-reviews 1") {
					t.Errorf("after a crash at %s: no verdict event says 1 not blocking after --full-reviews 1", crashed)
				}
			})
		})
	}
}

// A question the lead marks expensive waits for a person's answer, which
// becomes the lead's next turn and a person's decision in the PR body.
func TestQuestionsWaitForAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.question = status.Expensive
		d := w.newRun(func(st *run.State) { st.Unattended = true })
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		st := w.state(d)
		if st.Status != run.Waiting || st.Waiting == nil || len(st.Waiting.Open()) != 1 {
			t.Fatalf("not waiting: %s %+v", st.Status, st.Waiting)
		}
		if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: st.Waiting.N, Answers: []run.Answer{{Answer: "b, because of the rewrite"}}}); err != nil {
			t.Fatal(err)
		}
		st = <-done
		if st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if !strings.Contains(w.prompts["lead"][1], "Answer: b, because of the rewrite") {
			t.Errorf("the lead's next turn lacks the answer:\n%s", w.prompts["lead"][1])
		}
		if body := w.gh.prs[0].Body; !strings.Contains(body, "**Which way?** b, because of the rewrite _A person's decision._") {
			t.Errorf("PR body lacks the person's decision:\n%s", body)
		}
	})
}

// A loop that resumes a run waiting on questions shows them again, so the
// console that starts with it can take the answers; and the questions are
// still answered once.
func TestResumeShowsTheQuestionsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.question = status.Expensive
		d := w.newRun(nil)
		ctx, cancel := context.WithCancel(context.Background())
		exited := make(chan error)
		go func() { _, err := w.loop(ctx, d); exited <- err }()
		synctest.Wait()
		if st := w.state(d); st.Status != run.Waiting {
			t.Fatalf("not waiting: %s", st.Status)
		}
		cancel()
		if err := <-exited; !errors.Is(err, context.Canceled) {
			t.Fatalf("the loop returned %v", err)
		}
		asked := func() int {
			w.mu.Lock()
			defer w.mu.Unlock()
			n := 0
			for _, e := range w.events {
				if e.Kind == KindQuestions {
					n++
				}
			}
			return n
		}
		if n := asked(); n != 1 {
			t.Fatalf("the first loop showed the questions %d times", n)
		}
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		if n := asked(); n != 2 {
			t.Fatalf("the resumed loop did not show the questions again (%d events)", n)
		}
		st := w.state(d)
		if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: st.Waiting.N, Answers: []run.Answer{{Default: true}}}); err != nil {
			t.Fatal(err)
		}
		if st = <-done; st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
	})
}

// In an unattended run, a question marked cheap takes the lead's
// recommendation without waiting.
func TestUnattendedTakesCheapRecommendation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.question = status.Cheap
		d := w.newRun(func(st *run.State) { st.Unattended = true })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		// The recommendation is option a's own words, so it names option A.
		if !strings.Contains(w.prompts["lead"][1], "kingpin took your\n   recommendation: A: a") {
			t.Errorf("the lead was not told kingpin took its recommendation:\n%s", w.prompts["lead"][1])
		}
		if d := st.Decisions[0]; d.By != run.ByLead || d.Decision != "A: a" {
			t.Errorf("decision %+v", d)
		}
	})
}

// An answer that is only an option's letter picks the option, and an empty
// answer takes the option the lead recommends: the lead, and the decisions
// the PR records, get the option's letter and its text, so that a reader who
// never saw the options knows what was picked. Any other answer is the
// person's own words.
func TestAnswersNameTheOptionTheyPick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		asked := false
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role != profile.Lead || asked {
				return "", false, false
			}
			asked = true
			return reply("Three decisions.", status.QuestionsStatus{Status: "questions", Questions: []status.Question{
				{Question: "Which store?", Options: []string{"postgres", "sqlite", "a file"}, Recommendation: "postgres: it is there", Cost: status.Cheap},
				{Question: "Which flag?", Options: []string{"on", "off"}, Recommended: "B", Recommendation: "nothing reads it yet", Cost: status.Expensive},
				{Question: "Which name?", Options: []string{"kp", "kingpin"}, Recommendation: "kingpin", Cost: status.Cheap},
			}}), false, true
		}
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		if st := w.state(d); st.Status != run.Waiting {
			t.Fatalf("not waiting: %s", st.Status)
		}
		answers := []run.Answer{{Answer: "c"}, {Default: true}, {Answer: "kp, it is shorter"}}
		if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: w.state(d).Waiting.N, Answers: answers}); err != nil {
			t.Fatal(err)
		}
		st := <-done
		if st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		prompt := w.prompts["lead"][1]
		for _, want := range []string{
			"1. Which store?\n   Answer: C: a file\n",
			"2. Which flag?\n   A person took your recommendation: B: off\n",
			"3. Which name?\n   Answer: kp, it is shorter\n",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("the answers prompt lacks %q:\n%s", want, prompt)
			}
		}
		want := []run.Decision{
			{Question: "Which store?", Decision: "C: a file", By: run.ByPerson},
			{Question: "Which flag?", Decision: "B: off", Why: "took the lead's recommendation: nothing reads it yet", By: run.ByPerson},
			{Question: "Which name?", Decision: "kp, it is shorter", By: run.ByPerson},
		}
		if got := st.Decisions[:3]; !slices.Equal(got, want) {
			t.Errorf("decisions:\n%+v\nwant:\n%+v", got, want)
		}
	})
}

// A worker's placeholder in angle brackets reaches GitHub escaped, in the PR
// description, in a decision added once the PR is open, and in a comment, so
// that GitHub shows it as written rather than hiding it as HTML; formatting
// and kingpin's own markers do not change, and the description is edited
// only for the new decision.
func TestGitHubShowsAPlaceholderAsWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {{Severity: "med", Path: "a.go", Line: 3, What: "writes to <path> unchecked", Trigger: "t", Consequence: "c"}}}
		asked := map[string]bool{}
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			step := "clarify"
			if strings.Contains(prompt, "Step: fix the review's findings") {
				step = "fix"
			}
			if role != profile.Lead || asked[step] {
				return "", false, false
			}
			asked[step] = true
			return reply("One decision.", status.QuestionsStatus{Status: "questions", Questions: []status.Question{
				{Question: "How is a " + step + " leg encoded?", Options: []string{"side " + step + "_<a>_<b>, <b>bold</b> as is", "a type of its own"}, Recommended: "A", Recommendation: "one type", Cost: status.Expensive},
			}}), false, true
		}
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		// Answer the clarify's set, then the fix's: each once the run waits
		// on it. Between the two, the loop runs on virtual time.
		last := 0
		for range 2 {
			synctest.Wait()
			st := w.state(d)
			for st.Status != run.Waiting || st.Waiting.N == last {
				if st.Status == run.Ended || st.Status == run.Stopped {
					t.Fatalf("not waiting: %s %s", st.Status, st.Reason)
				}
				time.Sleep(time.Second)
				synctest.Wait()
				st = w.state(d)
			}
			if last != 0 {
				// The fix's set: the PR is open, with the clarify's decision
				// in the description publish wrote, and no sync since.
				w.gh.mu.Lock()
				body := w.gh.prs[0].Body
				w.gh.mu.Unlock()
				if !strings.Contains(body, `side clarify_\<a>_\<b>, <b>bold</b> as is`) {
					t.Errorf("the description publish wrote lacks the escaped placeholder:\n%s", body)
				}
			}
			last = st.Waiting.N
			if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: last, Answers: []run.Answer{{Default: true}}}); err != nil {
				t.Fatal(err)
			}
		}
		st := <-done
		if st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		body := w.gh.prs[0].Body
		for _, want := range []string{`side clarify_\<a>_\<b>, <b>bold</b> as is`, `side fix_\<a>_\<b>, <b>bold</b> as is`, decisionsStart, decisionsEnd} {
			if !strings.Contains(body, want) {
				t.Errorf("the description lacks %q:\n%s", want, body)
			}
		}
		var rev string
		for _, c := range w.gh.comments {
			if review.HasMarker(c.Body, st.ID, 1, review.KindReview) {
				rev = c.Body
			}
		}
		if !strings.Contains(rev, `writes to \<path> unchecked`) {
			t.Errorf("the review comment, found by its marker, lacks the escaped placeholder:\n%s", rev)
		}
		if w.gh.edits != 1 {
			t.Errorf("%d edits of the description, want 1, for the decision made in the fix", w.gh.edits)
		}
	})
}

// A message for the role whose turn runs stops the turn, and its session
// goes on with the message.
func TestSteerStopsTheRunningTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		first := true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && first {
				first = false
				return "", true, true // a long turn: runs until it is stopped
			}
			return "", false, false
		}
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		if st := w.state(d); st.Turn == nil || st.Turn.Role != profile.Lead || st.Turn.Finished {
			t.Fatalf("the lead's turn is not running: %+v", st.Turn)
		}
		if err := d.Post(run.Message{Kind: run.MsgSteer, To: profile.Lead, Text: "use the v2 API"}); err != nil {
			t.Fatal(err)
		}
		st := <-done
		if st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		p := w.prompts["lead"][1]
		if !strings.Contains(p, "## A message from a person\n\nuse the v2 API") || !strings.Contains(p, "Your turn was for: Clarify") {
			t.Errorf("the continued turn's prompt:\n%s", p)
		}
		// No turn of the lead's session had finished, so the stopped turn's
		// whole prompt goes again, the fixed part and the issue included.
		if !strings.Contains(p, "## The issue") || strings.Count(p, "## What kingpin does, and you do not") != 1 {
			t.Errorf("the continued turn lost the stopped turn's prompt, or repeats the fixed part:\n%s", p)
		}
		inbox, _ := d.Inbox()
		if len(inbox) != 0 {
			t.Errorf("inbox not consumed: %+v", inbox)
		}
	})
}

// A stopped turn of a session that has finished turns is in the session, so its
// prompt does not go again: except under maki, which saves a turn as it ends,
// when the turn's stream shows no end, or its stderr that maki could not.
func TestALostTurnsPromptGoesAgain(t *testing.T) {
	const saved = `{"type":"result","subtype":"error"}` + "\n"
	for _, c := range []struct {
		name, harness, stream, stderr string
		again                         bool
	}{
		{"maki, killed", harness.Maki, `{"type":"system","subtype":"init"}` + "\n", "", true},
		{"maki, never started", harness.Maki, "", "", true},
		{"maki, saved", harness.Maki, saved, "maki: something else\n", false},
		{"maki, which could not save it", harness.Maki, saved, "maki: failed to save session 75GGuTddFF81XuScDd7Mf7: Permission denied (os error 13)\n", true},
		{"claude, which writes no result when it is stopped", harness.Claude, "", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.stream, w.stderr = c.stream, c.stderr
				turns := 0
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					if role == profile.Lead {
						turns++
					}
					return "", role == profile.Lead && turns == 2, role == profile.Lead && turns == 2
				}
				d := w.newRun(func(st *run.State) { st.Bindings.Lead.Profile.Harness = c.harness })
				done := make(chan *run.State)
				go func() { done <- mustLoop(t, w, d) }()
				synctest.Wait()
				if err := d.Post(run.Message{Kind: run.MsgSteer, To: profile.Lead, Text: "use the v2 API"}); err != nil {
					t.Fatal(err)
				}
				if st := <-done; st.Status != run.Ended {
					t.Fatalf("%s: %s", st.Status, st.Reason)
				}
				lost, next := w.prompts["lead"][1], w.prompts["lead"][2]
				if !strings.HasPrefix(next, "## A message from a person\n\nuse the v2 API") {
					t.Fatalf("the continued turn's prompt:\n%s", next)
				}
				if got := strings.HasSuffix(next, "\n\n"+lost); got != c.again {
					t.Errorf("the stopped turn's prompt went again: %v, want %v\n%s", got, c.again, next)
				}
			})
		})
	}
}

// A message for a role with no turn running waits, and goes at the top of
// that role's next prompt.
func TestSteerWaitsForTheNextTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		d := w.newRun(withSidekick)
		if err := d.Post(run.Message{Kind: run.MsgSteer, To: profile.Sidekick, Text: "keep it small"}); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		p := w.prompts["sidekick"][0]
		if !strings.Contains(p, "## A person's messages for you") || !strings.Contains(p, "> keep it small") {
			t.Errorf("the sidekick's prompt lacks the queued message:\n%s", p)
		}
		if !strings.Contains(p, review.AngleBrackets) {
			t.Error("the sidekick's fixed part does not ask for angle brackets in backticks")
		}
		if strings.Index(p, "keep it small") > strings.Index(p, "## Brief 1") {
			t.Error("the queued message is not above the brief")
		}
		// The report carries what kingpin sees, not only the sidekick's word.
		r := w.prompts["lead"][2]
		if !strings.Contains(r, "## The sidekick's report on brief 1: done") || !strings.Contains(r, "feat: the sidekick's part") || !strings.Contains(r, "The worktree is clean.") {
			t.Errorf("the lead's report prompt:\n%s", r)
		}
	})
}

// A reply whose status is rejected gets one correction turn; a second
// rejection stops the run, and a resume grants one more correction.
func TestCorrectionThenStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		bad := 2
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && bad > 0 {
				bad--
				return "no status block here", false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "failed validation twice") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if p := w.prompts["lead"][1]; !strings.Contains(p, "## kingpin could not accept your status") {
			t.Errorf("no correction prompt:\n%s", p)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended {
			t.Fatalf("after resume: %s: %s", st.Status, st.Reason)
		}
		if p := w.prompts["lead"][2]; !strings.Contains(p, "## kingpin could not accept your status") {
			t.Errorf("the resume did not grant a correction:\n%s", p)
		}
	})
}

// A harness that cannot tell a turn's reply gives none, and says why. The role
// is told that, and not that its reply lacked a status, and to write the reply
// again with the status it had: a lead that had sent a brief is not to end the
// step instead. A loop that is killed before it acts on such a turn does the
// same once it is resumed.
func TestAReplyThatTheHarnessCannotTell(t *testing.T) {
	const why = "the session was compacted"
	for _, killed := range []bool{false, true} {
		t.Run(fmt.Sprintf("killed=%v", killed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.delegate = true
				// kingpin asks for no brief, so the block that ends the step is
				// one the lead could take for the status to send.
				w.agent.work = []status.Piece{{Piece: "X in a.go", By: status.ByLead, Why: "a one-line change"}}
				w.agent.findings = map[int][]review.Finding{1: {}}
				lost := map[string]string{} // role -> its reply that was not read
				w.unread = func(role, reply string) string {
					if _, ok := lost[role]; ok || (role == profile.Lead && !strings.Contains(reply, `"delegate"`)) {
						return ""
					}
					lost[role] = reply
					if killed {
						w.mu.Lock()
						w.crashAt = len(w.points) + 1
						w.mu.Unlock()
					}
					return why
				}
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					again := strings.Contains(prompt, "## kingpin could not read your reply")
					return lost[role], false, again
				}
				d := w.newRun(withSidekick)
				crashes := 0
				for crashed := "first"; crashed != ""; {
					var err error
					if crashed, err = w.loop(t.Context(), d); err != nil {
						t.Fatal(err)
					}
					if crashed != "" && crashed != "turn:finished" {
						t.Fatalf("crashed at %q", crashed)
					}
					crashes += len(crashed) / len("turn:finished")
				}
				if want := map[bool]int{true: 3}[killed]; crashes != want {
					t.Errorf("the loop was killed %d times, want %d", crashes, want)
				}
				if st, err := d.Load(); err != nil || st.Status != run.Ended || !st.Ready || st.Round != 1 {
					t.Fatalf("%v, %+v", err, st)
				}
				shapes := map[string]string{profile.Lead: "\n\n`done` ends this step, with this status block:", profile.Sidekick: "\n\n" + reportShape, profile.Reviewer: ""}
				for role, shape := range shapes {
					var got []string
					for _, p := range w.prompts[role] {
						if strings.Contains(p, "## kingpin could not") {
							got = append(got, p)
						}
					}
					if len(got) != 1 {
						t.Fatalf("%s: %d such prompts:\n%s", role, len(got), strings.Join(got, "\n====\n"))
					}
					if !strings.HasPrefix(got[0], "## kingpin could not read your reply\n\n- "+why+shape) ||
						!strings.Contains(got[0], "with the status that it had, whichever that was: a\nbrief goes with `delegate` again.") {
						t.Errorf("%s:\n%s", role, got[0])
					}
				}
				if p := w.prompts[profile.Sidekick][0]; !strings.Contains(p, "Brief: implement X in a.go") {
					t.Errorf("the sidekick did not get the brief:\n%s", p)
				}
				for _, e := range w.events {
					if e.Kind == KindRejected && e.Text != why {
						t.Errorf("rejected for %q, want %q", e.Text, why)
					}
				}
			})
		})
	}
}

// --max-rounds stops after that round's review, without starting a fix that
// no review would check, and the stop names the --max-rounds that goes on: a
// plain resume reads the same review and stops again, and a resume with the
// named limit goes on to the fix.
func TestMaxRounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 1 })
		const reason = "round 1 is needs-work, and --max-rounds is 1: no fix starts that no review would check"
		stops := 0
		stoppedAtTheLimit := func(st *run.State) {
			t.Helper()
			stops++
			if st.Status != run.Stopped || st.Reason != reason || st.ResumeRounds != 2 {
				t.Fatalf("%s, resume rounds %d: %s", st.Status, st.ResumeRounds, st.Reason)
			}
			if got, want := ResumeCommand(st, "--run", st.Handle()), "kingpin resume --run r-1 --max-rounds 2"; got != want {
				t.Errorf("the command that goes on is %q, want %q", got, want)
			}
			evs := eventsOf(t, d, KindStopped)
			if len(evs) != stops {
				t.Fatalf("%d stop events, want %d", len(evs), stops)
			}
			if got, want := evs[stops-1].Text, reason+" (kingpin resume --max-rounds 2 goes on)"; got != want {
				t.Errorf("the stop's event is %q, want %q", got, want)
			}
			if got := CanReopen(st); !strings.Contains(got, ": kingpin resume --max-rounds 2 goes on with it,") {
				t.Errorf("a fix is refused with %q", got)
			}
			if w.repo.shas()[len(w.repo.shas())-1] != sha("feat: implement X")[:10] {
				t.Error("a fix started past --max-rounds")
			}
			if m := w.gh.markers(); m["round=1 kind=review"] != 1 || len(m) != 1 {
				t.Errorf("comments %v", m)
			}
		}
		stoppedAtTheLimit(mustLoop(t, w, d))
		// A plain resume reads round 1's review again, and stops again.
		st := mustLoop(t, w, d)
		stoppedAtTheLimit(st)

		st.Limits.MaxRounds = st.ResumeRounds
		if err := d.Save(st); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 || st.ResumeRounds != 0 {
			t.Fatalf("after resume: %s %q round %d, resume rounds %d", st.Status, st.Reason, st.Round, st.ResumeRounds)
		}
		if m := w.gh.markers(); m["round=1 kind=review"] != 1 {
			t.Errorf("round 1's review was posted again: %v", m)
		}
	})
}

// Only the stop at --max-rounds names a --max-rounds to resume with. Checks
// still pending after a clean review in the last round stop the run too, and
// a plain resume waits for them again.
func TestOnlyTheRoundLimitNamesRounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(string, time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "slow", Bucket: review.BucketPending}}
		}
		w.agent.findings = map[int][]review.Finding{1: nil}
		d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 1 })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "still pending") || st.ResumeRounds != 0 {
			t.Fatalf("%s, resume rounds %d: %s", st.Status, st.ResumeRounds, st.Reason)
		}
		evs := eventsOf(t, d, KindStopped)
		if got := evs[len(evs)-1].Text; !strings.HasSuffix(got, " (kingpin resume goes on)") {
			t.Errorf("the stop's event is %q", got)
		}
	})
}

// A fix that makes no commit is posted, for its rejections, and stops the
// run; the resumed lead is told the items are still open.
func TestFixThatPushesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		reject := true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && reject && strings.Contains(prompt, "Step: fix the review's findings") {
				reject = false
				return reply("The finding is wrong.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Rejected: "the map is made on line 2"}}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "made no commit") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		for _, want := range []string{
			"(1 item rejected: R1-F1)",
			"kingpin resume --run " + st.Handle() + " --message '<what to do>' has the lead fix them",
			"--dismiss <findings|all> accepts the lead's rejections of findings",
		} {
			if !strings.Contains(st.Reason, want) {
				t.Errorf("stop reason %q lacks %q", st.Reason, want)
			}
		}
		wantRejected := []run.Rejection{{Item: "R1-F1", Reason: "the map is made on line 2"}}
		if st.Rejected == nil || st.Rejected.Round != 1 || !slices.Equal(st.Rejected.Items, wantRejected) {
			t.Errorf("Rejected = %+v, want round 1 with %+v", st.Rejected, wantRejected)
		}
		var fixComment string
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, "kind=fix-") {
				fixComment = c.Body
			}
		}
		if !strings.Contains(fixComment, "rejected: the map is made on line 2") || !strings.Contains(fixComment, "nothing pushed") {
			t.Errorf("fix comment:\n%s", fixComment)
		}
		m := regexp.MustCompile(`kind=fix-t(\d+)`).FindStringSubmatch(fixComment)
		if m == nil {
			t.Fatalf("fix comment lacks kind=fix-t<N>:\n%s", fixComment)
		}
		turn, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatal(err)
		}
		if st.Rejected == nil || st.Rejected.Turn != turn {
			t.Errorf("Rejected = %+v, want Turn %d", st.Rejected, turn)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended {
			t.Fatalf("after resume: %s: %s", st.Status, st.Reason)
		}
		if st.Rejected != nil {
			t.Errorf("after the resume Rejected = %+v, want nil", st.Rejected)
		}
		last := w.prompts["lead"][len(w.prompts["lead"])-1]
		if !strings.Contains(last, "## Your fix made no commit") || !strings.Contains(last, "- R1-F1") ||
			!strings.Contains(last, "A person can accept your rejection") ||
			!strings.Contains(last, "Your last fix of the review's findings made no new commit") {
			t.Errorf("resumed lead prompt:\n%s", last)
		}
	})
}

// An entry that names a commit already on the branch and gives no rejected
// reason is not recorded as a rejection; only an entry with a rejected reason
// is.
func TestAnEntryWithACommitAndNoReasonIsNotARejection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
			{Severity: "med", Path: "b.go", Line: 5, What: "another bug", Trigger: "empty input", Consequence: "another panic"},
		}}
		old := sha("feat: implement X")[:10]
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "## Step: fix the review's findings") {
				return reply("Fixed.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Rejected: "the map is made on line 2"},
					{Item: "R1-F2", Commit: old},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "made no commit") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		want := []run.Rejection{{Item: "R1-F1", Reason: "the map is made on line 2"}}
		if st.Rejected == nil || !slices.Equal(st.Rejected.Items, want) {
			t.Errorf("Rejected.Items = %+v, want %+v", st.Rejected, want)
		}
	})
}

// With no blocking finding, the verdict waits for pending checks, and a run
// whose checks are still pending at the bound stops.
func TestPendingChecksAfterCleanReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = func(string, time.Duration) []review.CheckRun {
			return []review.CheckRun{{Name: "slow", Bucket: review.BucketPending}}
		}
		w.agent.findings = map[int][]review.Finding{1: nil}
		d := w.newRun(nil)
		start := time.Now()
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "still pending") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		// One --checks-wait before the review, one after it.
		if took := time.Since(start); took < 60*time.Minute || took > 62*time.Minute {
			t.Errorf("took %s of virtual time", took)
		}
	})
}

// The reviewer must leave the worktree as it found it.
func TestReviewerMustNotChangeTheWorktree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Reviewer {
				w.repo.mu.Lock()
				w.repo.dirty = "?? notes.txt"
				w.repo.mu.Unlock()
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "the reviewer changed the worktree") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if m := w.gh.markers(); len(m) != 0 {
			t.Errorf("a review was posted: %v", m)
		}
	})
}

// A cancel ends the run from any point; a worktree with unpushed work stays.
func TestCancelDuringTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "Step: Implement") {
				w.repo.commit("feat: half of X")
				return "", true, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		if err := d.Post(run.Message{Kind: run.MsgCancel}); err != nil {
			t.Fatal(err)
		}
		st := <-done
		if st.Status != run.Ended || st.Reason != "canceled by a person" {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if _, err := os.Stat(w.wt); err != nil || w.removed != 0 {
			t.Errorf("a worktree with unpushed work was removed (removed %d, stat %v)", w.removed, err)
		}
		if w.repo.branchDeleted() {
			t.Error("the branch of a worktree with unpushed work was deleted")
		}
	})
}

// ReviewCommand says how to start a new review of what the run worked on.
func TestReviewCommand(t *testing.T) {
	for _, c := range []struct {
		name string
		st   run.State
		want string
	}{
		{"pr", run.State{PR: &run.PR{Number: 7}}, "kingpin review 7"},
		{"pr legacy publish", run.State{Publish: "", PR: &run.PR{Number: 7}}, "kingpin review 7"},
		{"pr with no PR", run.State{Publish: run.PublishPR}, ""},
		{"branch", run.State{Publish: run.PublishBranch, PublishWhy: "origin (x) is not on GitHub", Branch: "kingpin/x", Base: "main"},
			"kingpin review kingpin/x --base main"},
		{"branch chosen by flag", run.State{Publish: run.PublishBranch, PublishWhy: "--publish branch chose it", Branch: "kingpin/x", Base: "main"},
			"kingpin review kingpin/x --publish branch --base main"},
		{"local", run.State{Publish: run.PublishLocal, PublishWhy: "this repository has no remote", Branch: "kingpin/x", Base: "trunk"},
			"kingpin review kingpin/x --base trunk"},
		{"local chosen by flag", run.State{Publish: run.PublishLocal, PublishWhy: "--publish local chose it", Branch: "kingpin/x", Base: "trunk"},
			"kingpin review kingpin/x --publish local --base trunk"},
		{"local with branch flag reason", run.State{Publish: run.PublishLocal, PublishWhy: "--publish branch chose it", Branch: "kingpin/x", Base: "trunk"},
			"kingpin review kingpin/x --base trunk"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ReviewCommand(&c.st); got != c.want {
				t.Errorf("ReviewCommand = %q, want %q", got, c.want)
			}
		})
	}
}

// Ending a run removes its worktree when nothing in it is uncommitted or
// unpushed, and a ship run's local branch with it. A review run's branch is
// the PR's, or the branch it reviews, and stays.
func TestRemoveWorktreeIfDone(t *testing.T) {
	for _, c := range []struct {
		name          string
		kind          string
		publish       string
		commit, push  bool   // the branch has a commit of its own; it is on origin
		dirty         string // the worktree's git status
		want          string
		removed, gone bool // the worktree was removed; the local branch is gone
	}{
		{name: "ship, nothing of its own, never pushed", kind: run.KindShip,
			want: "removed the worktree WT and the local branch kingpin/1-do-x: origin has all its commits", removed: true, gone: true},
		{name: "ship, pushed", kind: run.KindShip, commit: true, push: true,
			want: "removed the worktree WT and the local branch kingpin/1-do-x: origin has all its commits", removed: true, gone: true},
		{name: "ship, a commit not pushed", kind: run.KindShip, commit: true,
			want: "kept the worktree WT: 1 commit(s) on it are not pushed"},
		{name: "ship, uncommitted", kind: run.KindShip, dirty: "?? x.txt",
			want: "kept the worktree WT: it has uncommitted changes:\n?? x.txt"},
		{name: "review", kind: run.KindReview, commit: true, push: true,
			want: "removed the worktree WT; the branch kingpin/1-do-x is the PR's, so it stays", removed: true},
		{name: "review of a branch", kind: run.KindReview, publish: run.PublishBranch, commit: true, push: true,
			want: "removed the worktree WT; the branch kingpin/1-do-x was there before the run, so it stays", removed: true},
		{name: "local review", kind: run.KindReview, publish: run.PublishLocal, commit: true, push: true,
			want: "removed the worktree WT; the branch kingpin/1-do-x was there before the run, so it stays", removed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			if err := os.MkdirAll(w.wt, 0o700); err != nil {
				t.Fatal(err)
			}
			if c.commit {
				w.repo.commit("feat: x")
			}
			if c.push {
				if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
					t.Fatal(err)
				}
			}
			w.repo.dirty = c.dirty
			st := &run.State{Kind: c.kind, Publish: c.publish, Repo: filepath.Dir(w.wt), Base: "main", Worktree: w.wt, Branch: w.repo.branch}
			if got, want := RemoveWorktreeIfDone(t.Context(), st, w.deps()), strings.ReplaceAll(c.want, "WT", w.wt); got != want {
				t.Errorf("said %q, want %q", got, want)
			}
			if _, err := os.Stat(w.wt); os.IsNotExist(err) != c.removed {
				t.Errorf("worktree removed %v, want %v", os.IsNotExist(err), c.removed)
			}
			if w.repo.branchDeleted() != c.gone {
				t.Errorf("branch deleted %v, want %v", w.repo.branchDeleted(), c.gone)
			}
		})
	}
}

// A canceled ship run's PR stays open, and kingpin says how to close it: with
// its branch once no worktree holds the branch. A review run's PR was there
// before the run, so it is not kingpin's to close.
func TestClosePRNote(t *testing.T) {
	kept := t.TempDir()
	gone := filepath.Join(kept, "gone")
	const url = "https://github.com/o/r/pull/7"
	pr := &run.PR{Number: 7, URL: url}
	for _, c := range []struct {
		name string
		st   run.State
		want string
	}{
		{"ship, worktree removed", run.State{Kind: run.KindShip, Worktree: gone, PR: pr},
			"the PR " + url + " stays open; to close it and delete its branch: gh pr close " + url + " --delete-branch"},
		{"ship, worktree kept", run.State{Kind: run.KindShip, Worktree: kept, PR: pr},
			"the PR " + url + " stays open; to close it: gh pr close " + url},
		{"ship, no PR", run.State{Kind: run.KindShip, Worktree: gone}, ""},
		{"review", run.State{Kind: run.KindReview, Worktree: gone, PR: pr}, ""},
		{"branch ship, pushed", run.State{Kind: run.KindShip, Publish: run.PublishBranch, Branch: "kingpin/x", Pushed: "abc", Worktree: gone},
			"the branch kingpin/x stays on origin; to delete it: git push origin --delete kingpin/x"},
		{"branch ship, not pushed", run.State{Kind: run.KindShip, Publish: run.PublishBranch, Branch: "kingpin/x", Worktree: gone}, ""},
		{"branch ship, merged", run.State{Kind: run.KindShip, Publish: run.PublishBranch, Branch: "kingpin/x", Pushed: "abc",
			Merged: &run.Merge{Base: "main", Commit: "def", Method: "merge"}, Worktree: gone}, ""},
		{"branch review, pushed", run.State{Kind: run.KindReview, Publish: run.PublishBranch, Branch: "kingpin/x", Pushed: "abc", Worktree: gone}, ""},
	} {
		if got := ClosePRNote(&c.st); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A cancel after the PR opened removes the worktree and the local branch, and
// the run's last word is how to close the PR.
func TestCancelAfterThePR(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.repo.commit("feat: X")
		if err := w.repo.Push(t.Context(), w.repo.branch); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(w.wt, 0o700); err != nil {
			t.Fatal(err)
		}
		const url = "https://github.com/o/r/pull/1"
		d := w.newRun(func(st *run.State) { st.Step, st.PR = StepChecks, &run.PR{Number: 1, URL: url} })
		if err := d.Post(run.Message{Kind: run.MsgCancel}); err != nil {
			t.Fatal(err)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Reason != "canceled by a person" {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if w.removed != 1 || !w.repo.branchDeleted() {
			t.Errorf("worktree removed %d times, branch deleted %v", w.removed, w.repo.branchDeleted())
		}
		evs, _ := d.Events()
		want := "the PR " + url + " stays open; to close it and delete its branch: gh pr close " + url + " --delete-branch"
		if last := evs[len(evs)-1]; last.Kind != KindInfo || last.Text != want {
			t.Errorf("the last event is %s %q, want the note %q", last.Kind, last.Text, want)
		}
	})
}

// Ctrl-C stops the turn and waits for what next; a continue resumes the
// session with only the note that it was stopped.
func TestInterruptThenContinue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		first := true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && first {
				first = false
				return "", true, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		if err := d.Post(run.Message{Kind: run.MsgInterrupt}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if st := w.state(d); st.Turn == nil || st.Turn.Stopped != run.MsgInterrupt {
			t.Fatalf("not paused: %+v", st.Turn)
		}
		if n := len(w.prompts["lead"]); n != 1 {
			t.Fatalf("a turn ran while paused: %d lead prompts", n)
		}
		if err := d.Post(run.Message{Kind: run.MsgContinue}); err != nil {
			t.Fatal(err)
		}
		st := <-done
		if st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if p := w.prompts["lead"][1]; !strings.Contains(p, "## Your turn was stopped") {
			t.Errorf("continued prompt:\n%s", p)
		}
	})
}

// After --max-tasks delegations the run stops; the brief that was not run
// goes back to the lead on resume.
func TestMaxTasks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		d := w.newRun(func(st *run.State) {
			withSidekick(st)
			st.Limits.MaxTasks = 1
		})
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "## The sidekick's report on brief 1") {
				return reply("Brief: one more part.", map[string]string{"status": "delegate"}), false, true
			}
			return "", false, false
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "past --max-tasks 1") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if !strings.Contains(st.LeadInput, "Brief: one more part.") {
			t.Errorf("the brief is not kept for the lead: %q", st.LeadInput)
		}
	})
}

// The decisions section is replaced in place, and appended when absent.
func TestWithDecisions(t *testing.T) {
	ds := []run.Decision{{Question: "Q?", Decision: "a", By: run.ByPerson}}
	b := WithDecisions("body", ds)
	if !strings.HasPrefix(b, "body\n\n<!-- kingpin:decisions -->\n## Decisions\n\n- **Q?** a _A person's decision._") {
		t.Fatalf("appended: %q", b)
	}
	ds = append(ds, run.Decision{Decision: "b", Why: "w", By: run.ByLead})
	b2 := WithDecisions(b+"\ntail", ds)
	if strings.Count(b2, "## Decisions") != 1 || !strings.Contains(b2, "- b (w) _The lead's own choice._") || !strings.HasSuffix(b2, "\ntail") {
		t.Fatalf("replaced: %q", b2)
	}
}

func TestParseLocalIssue(t *testing.T) {
	li, err := ParseLocalIssue("# Add a flag\n\nIt does *this*.\n## Detail\nmore\n"+IssueTemplate, true)
	if err != nil || li.Title != "Add a flag" || li.Body != "It does *this*.\n## Detail\nmore" {
		t.Fatalf("%+v %v", li, err)
	}
	if _, err := ParseLocalIssue(IssueTemplate, true); err == nil {
		t.Fatal("an empty issue was accepted")
	}
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Fix the thing!": "fix-the-thing",
		"  ---  ":        "",
		"A very long title that goes on and on beyond forty bytes": "a-very-long-title-that-goes-on-and-on",
	} {
		if got := Slugify(in, 40); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseLocalIssueNoPRTemplate(t *testing.T) {
	li, err := ParseLocalIssue("# Add a flag\n\nIt does *this*.\n## Detail\nmore\n"+IssueTemplateNoPR, true)
	if err != nil || li.Title != "Add a flag" || li.Body != "It does *this*.\n## Detail\nmore" {
		t.Fatalf("%+v %v", li, err)
	}
	if _, err := ParseLocalIssue(IssueTemplateNoPR, true); err == nil {
		t.Fatal("an empty no-PR issue was accepted")
	}
	if strings.Contains(IssueTemplateNoPR, "pull request") {
		t.Errorf("IssueTemplateNoPR names a pull request:\n%s", IssueTemplateNoPR)
	}
}

// A rejection whose reason is only whitespace is not a rejection: the entry
// has a commit already on the branch and no reason to reject the finding.
func TestAnEntryWithAWhitespaceReasonIsNotARejection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
		}}
		old := sha("feat: implement X")[:10]
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "## Step: fix the review's findings") {
				return reply("Fixed.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Commit: old, Rejected: " \t\n"},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "made no commit") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if st.Rejected == nil || len(st.Rejected.Items) != 0 {
			t.Errorf("Rejected = %+v, want no rejected items", st.Rejected)
		}
	})
}

// A fix that pushes nothing and rejects two findings records both rejections,
// with each reason.
func TestAMixedRejectionRecordsEveryRejectedFinding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
			{Severity: "med", Path: "b.go", Line: 5, What: "another bug", Trigger: "empty input", Consequence: "another panic"},
		}}
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "## Step: fix the review's findings") {
				return reply("Both are wrong.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{
					{Item: "R1-F1", Rejected: "reason one"},
					{Item: "R1-F2", Rejected: "reason two"},
				}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "made no commit") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		want := []run.Rejection{
			{Item: "R1-F1", Reason: "reason one"},
			{Item: "R1-F2", Reason: "reason two"},
		}
		if st.Rejected == nil || !slices.Equal(st.Rejected.Items, want) {
			t.Errorf("Rejected = %+v, want items %+v", st.Rejected, want)
		}
	})
}

// A fix of findings that makes no commit writes its decisions into the PR body
// when it stops, and they stay there through a dismissal.
func TestADecisionOfAFixOfFindingsThatStopsReachesThePRBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		reject := true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && reject && strings.Contains(prompt, "Step: fix the review's findings") {
				reject = false
				return reply("The finding is wrong.", status.FixedStatus{Status: "fixed",
					Fixes: []status.Fix{{Item: "R1-F1", Rejected: "the map is made on line 2"}},
					Decisions: []status.Decision{
						{Decision: "keep the heading as it is", Why: "the heading is the issue title"},
					},
				}), false, true
			}
			return "", false, false
		}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "made no commit") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if body := w.gh.prs[0].Body; !strings.Contains(body, "keep the heading as it is") {
			t.Errorf("the PR body lacks the fix's decision after the stop:\n%s", body)
		}
		if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after dismissal: %s: %s", st.Status, st.Reason)
		}
		if body := w.gh.prs[0].Body; !strings.Contains(body, "keep the heading as it is") {
			t.Errorf("the PR body lacks the fix's decision after the dismissal:\n%s", body)
		}
	})
}

// A fix of findings that makes no commit writes its decisions into
// description.md in a run with no PR, and they stay there through a dismissal.
func TestADecisionOfAFixOfFindingsThatStopsReachesTheDescriptionInARunWithNoPR(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {
			{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"},
		}}
		reject := true
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && reject && strings.Contains(prompt, "Step: fix the review's findings") {
				reject = false
				return reply("The finding is wrong.", status.FixedStatus{Status: "fixed",
					Fixes: []status.Fix{{Item: "R1-F1", Rejected: "the map is made on line 2"}},
					Decisions: []status.Decision{
						{Decision: "keep the heading as it is", Why: "the heading is the issue title"},
					},
				}), false, true
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "made no commit") {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		body, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "keep the heading as it is") {
			t.Errorf("description.md lacks the fix's decision after the stop:\n%s", body)
		}
		if _, err := Dismiss(d, st, w.deps(), []string{"R1-F1"}); err != nil {
			t.Fatal(err)
		}
		st = mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("after dismissal: %s: %s", st.Status, st.Reason)
		}
		body, err = os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "keep the heading as it is") {
			t.Errorf("description.md lacks the fix's decision after the dismissal:\n%s", body)
		}
	})
}
