package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// t0 is when every fixture run starts.
var t0 = time.Date(2026, 12, 7, 13, 0, 0, 0, time.Local)

// fixture is a run directory, with a run.json and the events the loop
// logged, for the TUI to read.
type fixture struct {
	t   *testing.T
	dir *run.Dir
	st  *run.State
	at  time.Time // when the next event happens
	// Where the next event is filed, as the loop stamps it. unstamped
	// leaves the stamps off, as a run logged before events carried them.
	step      string
	round     int
	task      int
	unstamped bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d, err := run.Create(t.TempDir(), "123-fix-login")
	if err != nil {
		t.Fatal(err)
	}
	st := &run.State{
		ID: d.ID, Code: "K7QX", Kind: run.KindShip, Created: t0, Base: "main",
		Issue:  &run.Issue{Number: 123, Title: "Fix the login", URL: "https://github.com/o/r/issues/123"},
		Branch: "kingpin/123-fix-login", Worktree: "/work/r-123-fix-login",
		Bindings: profile.Bindings{
			Lead:     profile.Binding{Name: "opus"},
			Sidekick: &profile.Binding{Name: "deepseek"},
			Reviewer: profile.Binding{Name: "opus"},
		},
		Prompts: "default", Limits: profile.DefaultLimits,
		Status: run.Running, Step: flow.StepSetup,
	}
	f := &fixture{t: t, dir: d, st: st, at: t0}
	f.save()
	return f
}

func (f *fixture) save() {
	f.t.Helper()
	if err := f.dir.Save(f.st); err != nil {
		f.t.Fatal(err)
	}
}

// in files the events that follow under a step and round, as the loop's
// enter does, and logs the step's event.
func (f *fixture) in(step string, round int) *fixture {
	f.step, f.round = step, round
	return f.log(harness.Event{Kind: flow.KindStep, Text: step})
}

// after moves the clock on.
func (f *fixture) after(d time.Duration) *fixture {
	f.at = f.at.Add(d)
	return f
}

// log appends an event to events.jsonl, a second after the last.
func (f *fixture) log(e harness.Event) *fixture {
	f.t.Helper()
	f.at = f.at.Add(time.Second)
	e.Time, e.Run = f.at, f.dir.ID
	if !f.unstamped {
		e.Step, e.Round, e.Task = f.step, f.round, f.task
	}
	if err := f.dir.Event(e); err != nil {
		f.t.Fatal(err)
	}
	return f
}

// turn logs a whole turn: its start, what it says, its end and its status.
func (f *fixture) turn(n int, role, purpose, says, st string, took time.Duration) *fixture {
	f.log(harness.Event{Kind: flow.KindTurn, Turn: n, Role: role, Text: purpose})
	f.log(harness.Event{Kind: harness.KindText, Turn: n, Role: role, Text: says})
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: n, Role: role, Tool: "bash", Text: "go test ./..."})
	f.after(took)
	f.log(harness.Event{Kind: flow.KindTurnEnd, Turn: n, Role: role, Text: "finished"})
	return f.log(harness.Event{Kind: flow.KindStatus, Turn: n, Role: role, Text: st})
}

// shipRun logs a whole run as the loop logs one: setup, clarify, an
// implement step that delegates one brief, the pull request, a first round
// that needs work and its fix, and a second round that is ready to merge.
func (f *fixture) shipRun() *fixture {
	f.step = flow.StepSetup
	f.log(harness.Event{Kind: flow.KindLoop, Text: "loop started at step setup, round 0"})
	f.in(flow.StepSetup, 0).log(harness.Event{Kind: flow.KindInfo, Text: "created the worktree /work/r-123-fix-login"})
	f.in(flow.StepClarify, 0).turn(1, profile.Lead, "Clarify: read the issue", "The plan is clear.", "ready", 5*time.Minute)
	f.in(flow.StepImplement, 0).turn(2, profile.Lead, "Implement: do the work", "The sidekick can write it.", "delegate", time.Minute)
	f.task = 1
	f.log(harness.Event{Kind: flow.KindInfo, Text: "brief 1 goes to the sidekick"})
	f.turn(3, profile.Sidekick, "brief 1 from the lead", "Written, and the tests pass.", "done", 7*time.Minute)
	f.task = 0
	f.turn(4, profile.Lead, "Implement: do the work", "Verified the sidekick's work.", "done", 2*time.Minute)
	f.in(flow.StepPublish, 0).
		log(harness.Event{Kind: flow.KindPush, Text: "pushed abc1234567 to kingpin/123-fix-login"}).
		log(harness.Event{Kind: flow.KindPR, Text: "https://github.com/o/r/pull/9"})
	f.in(flow.StepChecks, 1).log(harness.Event{Kind: flow.KindChecks, Text: "checks on abc1234567: 3 pass"})
	f.in(flow.StepReview, 1).turn(5, profile.Reviewer, "review round 1 of https://github.com/o/r/pull/9", "One finding.", "reviewed", 4*time.Minute)
	f.log(harness.Event{Kind: flow.KindVerdict, Text: "round 1: needs-work (1 finding blocking; checks: 3 pass)"})
	f.log(harness.Event{Kind: flow.KindComment, Text: "posted the round 1 review"})
	f.in(flow.StepFix, 1).turn(6, profile.Lead, "Fix: address the findings", "Fixed it.", "fixed", 3*time.Minute)
	f.log(harness.Event{Kind: flow.KindPush, Text: "pushed abc1234567..def4567890 to kingpin/123-fix-login"})
	f.in(flow.StepChecks, 2).log(harness.Event{Kind: flow.KindChecks, Text: "checks on def4567890: 3 pass"})
	f.in(flow.StepReview, 2).turn(7, profile.Reviewer, "review round 2 of https://github.com/o/r/pull/9", "No findings.", "reviewed", 2*time.Minute)
	f.log(harness.Event{Kind: flow.KindVerdict, Text: "round 2: ready-to-merge (0 findings blocking; checks: 3 pass)"})
	f.log(harness.Event{Kind: flow.KindEnded, Text: "ready to merge: https://github.com/o/r/pull/9"})
	f.st.PR = &run.PR{Number: 9, URL: "https://github.com/o/r/pull/9"}
	f.st.Status, f.st.Ready, f.st.Reason = run.Ended, true, "ready to merge: https://github.com/o/r/pull/9"
	f.st.Step, f.st.Round = flow.StepReview, 2
	f.st.Reviewed = reviewedSHA
	f.save()
	return f
}

// reviewedSHA is the commit the ready review of shipRun read.
const reviewedSHA = "def4567890aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// stoppedAtTheLimit logs a run whose first review needs work at
// --max-rounds 1, and leaves it stopped after that review, as the loop does.
func (f *fixture) stoppedAtTheLimit() *fixture {
	f.step = flow.StepSetup
	f.log(harness.Event{Kind: flow.KindLoop, Text: "loop started at step setup, round 0"})
	f.in(flow.StepImplement, 0).turn(1, profile.Lead, "Implement: do the work", "Done.", "done", time.Minute)
	f.in(flow.StepPublish, 0).log(harness.Event{Kind: flow.KindPR, Text: "https://github.com/o/r/pull/9"})
	f.in(flow.StepReview, 1).turn(2, profile.Reviewer, "review round 1 of https://github.com/o/r/pull/9", "One finding.", "reviewed", 4*time.Minute)
	f.log(harness.Event{Kind: flow.KindVerdict, Text: "round 1: needs-work (1 finding blocking; checks: 3 pass)"})
	reason := "round 1 is needs-work, and --max-rounds is 1: no fix starts that no review would check"
	f.log(harness.Event{Kind: flow.KindStopped, Text: reason + " (kingpin resume --max-rounds 2 goes on)"})
	f.st.PR = &run.PR{Number: 9, URL: "https://github.com/o/r/pull/9"}
	f.st.Status, f.st.Reason, f.st.ResumeRounds = run.Stopped, reason, 2
	f.st.Step, f.st.Round, f.st.Limits.MaxRounds = flow.StepReview, 1, 1
	f.st.RoundReviewed, f.st.Verdict = true, "needs-work"
	f.save()
	return f
}

// rejected logs a run whose round 1 fix rejected its findings, made no
// commit, and stopped, as the loop leaves it.
func (f *fixture) rejected() *fixture {
	f.t.Helper()
	f.step = flow.StepSetup
	f.log(harness.Event{Kind: flow.KindLoop, Text: "loop started at step setup, round 0"})
	f.in(flow.StepImplement, 0).turn(1, profile.Lead, "Implement: do the work", "Done.", "done", time.Minute)
	f.in(flow.StepPublish, 0).log(harness.Event{Kind: flow.KindPR, Text: "https://github.com/o/r/pull/9"})
	f.in(flow.StepReview, 1).turn(2, profile.Reviewer, "review round 1 of https://github.com/o/r/pull/9", "Two findings.", "reviewed", 4*time.Minute)
	f.log(harness.Event{Kind: flow.KindVerdict, Text: "round 1: needs-work (2 findings blocking; checks: 3 pass)"})
	f.in(flow.StepFix, 1).turn(3, profile.Lead, "Fix: address the findings", "Fixed it.", "fixed", 3*time.Minute)
	reason := "the lead's fix made no commit, so nothing was pushed (3 items rejected: R1-F1, R1-F2, ci); a person settles it: kingpin resume --run K7QX --message '<what to do>' has the lead fix them, and kingpin resume --run K7QX --dismiss <findings|all> accepts the lead's rejections of findings"
	f.log(harness.Event{Kind: flow.KindStopped, Text: reason})
	f.st.PR = &run.PR{Number: 9, URL: "https://github.com/o/r/pull/9"}
	f.st.Status, f.st.Step, f.st.Round, f.st.Turns = run.Stopped, flow.StepFix, 1, 3
	f.st.RoundReviewed, f.st.Verdict = true, "needs-work"
	f.st.Reason = reason
	f.st.Rejected = &run.Rejected{Round: 1, Turn: 3, Items: []run.Rejection{
		{Item: "R1-F1", Reason: "the flag is documented in the README"},
		{Item: "R1-F2", Reason: "the test already covers this path through TestTheWaitReadsTheNewRun, which fails when the stale link is not counted as pending"},
		{Item: "ci", Reason: "a flaky test"},
	}}
	rev := review.Reviewed{Findings: []review.Finding{
		{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 5, What: "the error names the wrong flag"},
		{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 9, What: "the wait has no test"},
		{ID: "R1-F3", Severity: "low", Path: "c.go", Line: 1, What: "a typo"},
	}}
	if err := os.MkdirAll(f.dir.RoundDir(1), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := f.dir.WriteJSON(filepath.Join(f.dir.RoundDir(1), "findings.json"), rev); err != nil {
		f.t.Fatal(err)
	}
	f.save()
	return f
}

// lowFindings gives the ready round 2 of shipRun two findings below the
// gate, as the loop writes a review's findings.
func (f *fixture) lowFindings() *fixture {
	f.t.Helper()
	rev := review.Reviewed{Findings: []review.Finding{
		{ID: "R2-F1", Severity: "low", Path: "a.go", Line: 5, What: "the error names the wrong flag"},
		{ID: "R2-F2", Severity: "nit", Path: "b.go", Line: 1, What: "a typo"},
	}}
	if err := os.MkdirAll(f.dir.RoundDir(2), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := f.dir.WriteJSON(filepath.Join(f.dir.RoundDir(2), "findings.json"), rev); err != nil {
		f.t.Fatal(err)
	}
	return f
}

// failingCheck logs a .kingpin.yaml check that starts and fails in round
// 1's checks step, as the loop logs one: its log's tail after the first line.
func (f *fixture) failingCheck() *fixture {
	f.in(flow.StepChecks, 1)
	f.log(harness.Event{Kind: flow.KindCheck, Text: "check test: make check, on abc1234567"})
	lines := []string{"check test: fail (exit 2) after 41s; log: /r/checks/abc1234567/test.log"}
	for i := 1; i <= 149; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	lines = append(lines, "line 150 "+strings.Repeat("x", 291))
	f.log(harness.Event{Kind: flow.KindCheck, Tool: flow.CheckFailed, Text: strings.Join(lines, "\n")})
	return f
}

// asking logs a clarify turn that ends on two questions, and leaves the run
// waiting on them.
func (f *fixture) asking() *fixture {
	return f.askingAfter("Two things are unclear.")
}

// askingAfter is asking, with the lead's reply text before its status.
func (f *fixture) askingAfter(reply string) *fixture {
	f.t.Helper()
	return f.clarifying().asks(1, reply)
}

// clarifying logs a clarify turn of the lead's that ends on questions,
// which the run does not wait on yet: asks makes it.
func (f *fixture) clarifying() *fixture {
	f.step = flow.StepSetup
	f.log(harness.Event{Kind: flow.KindLoop, Text: "loop started at step setup, round 0"})
	return f.in(flow.StepClarify, 0).turn(1, profile.Lead, "Clarify: read the issue", "Two things are unclear.", "questions", time.Minute)
}

// asks leaves the run waiting on the questions qs, by default two, that the
// lead's turn n asked after reply: the set's files, its event and run.json,
// as the loop writes them.
func (f *fixture) asks(n int, reply string, qs ...status.Question) *fixture {
	f.t.Helper()
	if len(qs) == 0 {
		qs = []status.Question{
			{Question: "Keep the old API?", Options: []string{"keep it", "drop it"}, Recommendation: "keep it", Cost: status.Cheap},
			{Question: "Which error code?", Recommendation: "401", Cost: status.Expensive},
		}
	}
	p := &run.Pending{N: n, Questions: qs}
	if err := f.dir.WriteJSON(filepath.Join(f.dir.QuestionsDir(n), "questions.json"), p.Questions); err != nil {
		f.t.Fatal(err)
	}
	if err := os.MkdirAll(f.dir.TurnDir(n), 0o700); err != nil {
		f.t.Fatal(err)
	}
	block := "```json\n{\"status\":\"questions\"}\n```"
	if err := os.WriteFile(filepath.Join(f.dir.TurnDir(n), "reply.md"), []byte(reply+"\n\n"+block), 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.log(harness.Event{Kind: flow.KindQuestions, Role: profile.Lead, Text: flow.RenderQuestions(p), Questions: n})
	f.st.Status, f.st.Waiting, f.st.Step = run.Waiting, p, flow.StepClarify
	f.save()
	return f
}

// answered is asking, once the person has answered: their answers, in the
// order of the open questions, as the loop writes them, and the run goes on,
// and waits on no answers.
func (f *fixture) answered(answers ...run.Answer) *fixture {
	f.t.Helper()
	if err := f.dir.WriteJSON(filepath.Join(f.dir.QuestionsDir(1), "answers.json"), answers); err != nil {
		f.t.Fatal(err)
	}
	f.log(harness.Event{Kind: flow.KindAnswers, Role: profile.Lead, Text: "question set 1 answered", Questions: 1})
	f.st.Status, f.st.Waiting = run.Running, nil
	f.save()
	return f
}

// running logs the start of a lead's turn that has not ended.
func (f *fixture) running() *fixture {
	f.step = flow.StepSetup
	f.log(harness.Event{Kind: flow.KindLoop, Text: "loop started at step setup, round 0"})
	f.in(flow.StepClarify, 0)
	f.log(harness.Event{Kind: flow.KindTurn, Turn: 1, Role: profile.Lead, Text: "Clarify: read the issue"})
	f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: "Reading."})
	f.st.Step, f.st.Turns = flow.StepClarify, 1
	f.st.Turn = &run.Turn{N: 1, Role: profile.Lead, Purpose: "Clarify: read the issue", Started: f.at}
	f.save()
	return f
}

// app opens the TUI on the fixture's run, on a w×h terminal, at the time of
// the last event.
func (f *fixture) app(foreground bool, w, h int) *App {
	f.t.Helper()
	a := New(Options{Dir: f.dir, Foreground: foreground})
	at := f.at
	a.now = func() time.Time { return at }
	a.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return a
}

// inbox is what the TUI left for the loop.
func (f *fixture) inbox() []run.Message {
	f.t.Helper()
	ms, err := f.dir.Inbox()
	if err != nil {
		f.t.Fatal(err)
	}
	return ms
}

// press sends keys: a name Bubble Tea gives a key ("enter", "ctrl+c"), or
// one character.
func press(a *App, keys ...string) {
	for _, k := range keys {
		a.Update(keyMsg(k))
	}
}

// typeIn types text a character at a time.
func typeIn(a *App, text string) {
	for _, r := range text {
		a.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func keyMsg(k string) tea.KeyPressMsg {
	switch k {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	}
	if c, ok := strings.CutPrefix(k, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: rune(c[0]), Mod: tea.ModCtrl}
	}
	r := []rune(k)
	return tea.KeyPressMsg{Code: r[0], Text: k}
}

// screen is the screen as plain text, one string per row.
func screen(a *App) []string {
	return strings.Split(ansi.Strip(a.View().Content), "\n")
}

// logTexts are the messages of the events the log lists, as plain text: a
// queued message's too.
func logTexts(a *App) []string {
	var out []string
	for _, i := range a.log.rows {
		e := a.log.event(i)
		text := e.Text
		if e.Kind == harness.KindToolCall {
			text = e.Tool + ": " + e.Text
		}
		out = append(out, e.Kind+" "+text)
	}
	return out
}
