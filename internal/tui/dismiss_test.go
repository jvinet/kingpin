package tui

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/blairham/tuikit/chrome"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// dismissApp is the foreground view of a run that stopped on a rejected fix,
// before its loop has returned. Its Dismiss records each call's ids.
func dismissApp(t *testing.T, f *fixture, err error) (*App, *[][]string) {
	t.Helper()
	calls := &[][]string{}
	a := New(Options{Dir: f.dir, Foreground: true,
		Resume: func(int) (string, error) { return "", nil },
		Dismiss: func(ids []string) (string, error) {
			*calls = append(*calls, ids)
			if err != nil {
				return "", err
			}
			return "Dismissed R1-F1 [med]: the review step reads round 1's findings again.", nil
		}})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return a, calls
}

// :dismiss asks before accepting the lead's rejection of the findings, once
// the loop has returned; n, esc and Enter cancel it, and y starts a new loop
// after the dismissal.
func TestDismissAsksThenDismisses(t *testing.T) {
	f := newFixture(t).rejected()
	a, calls := dismissApp(t, f, nil)
	if msg := colon(a, "dismiss R1-F1"); msg != "the loop has not returned yet: try again in a moment" {
		t.Errorf(":dismiss while the loop runs: %q", msg)
	}
	a.Update(loopDoneMsg{})
	if want := "The run stopped. :dismiss <findings|all> accepts the lead's rejections, :resume sends them back to the lead, and :q quits. Why: the lead's fix made no commit"; !strings.HasPrefix(a.flash, want) {
		t.Errorf("the flash when the loop returns is %q, want prefix %q", a.flash, want)
	}
	for _, want := range []string{"dismiss all", "dismiss R1-F1", "dismiss R1-F2"} {
		if !slices.Contains(a.suggestCommands(""), want) {
			t.Errorf("suggestions lack %q: %v", want, a.suggestCommands(""))
		}
	}
	if slices.Contains(a.suggestCommands(""), "dismiss ci") {
		t.Errorf("suggestions name the check ci: %v", a.suggestCommands(""))
	}
	if msg, _ := colonCmd(a, "dismiss r1-f1"); msg != "" || !a.modal.Active() {
		t.Fatalf(":dismiss r1-f1: error %q, modal %v", msg, a.modal.Active())
	}
	shows(t, a, "R1-F1 [med]")
	shows(t, a, "documented in the README")
	drain(a, update(a, keyMsg("esc")))
	if len(*calls) != 0 || a.modal.Active() || !a.loopDone {
		t.Fatalf("esc: %d calls, modal %v, loop done %v", len(*calls), a.modal.Active(), a.loopDone)
	}
	for _, key := range []string{"n", "esc", "enter"} {
		if msg, _ := colonCmd(a, "dismiss r1-f1"); msg != "" || !a.modal.Active() {
			t.Fatalf(":dismiss r1-f1 before %s: error %q, modal %v", key, msg, a.modal.Active())
		}
		drain(a, update(a, keyMsg(key)))
		if len(*calls) != 0 || a.modal.Active() || !a.loopDone {
			t.Fatalf("%s: %d calls, modal %v, loop done %v", key, len(*calls), a.modal.Active(), a.loopDone)
		}
	}
	if msg, _ := colonCmd(a, "dismiss r1-f1"); msg != "" || !a.modal.Active() {
		t.Fatalf(":dismiss r1-f1: error %q, modal %v", msg, a.modal.Active())
	}
	cmd := update(a, keyMsg("y"))
	if cmd == nil || len(*calls) != 0 || !strings.HasPrefix(a.flash, "Dismissing R1-F1") || a.loopDone {
		t.Fatalf("yes: command %v, calls %v, flash %q, loop done %v", cmd != nil, *calls, a.flash, a.loopDone)
	}
	if a.flash != "Dismissing R1-F1…" {
		t.Errorf("flash = %q, want Dismissing R1-F1…", a.flash)
	}
	a.Update(cmd())
	if len(*calls) != 1 || !slices.Equal((*calls)[0], []string{"R1-F1"}) {
		t.Errorf("calls = %v, want [[R1-F1]]", *calls)
	}
}

// colonCmd types a command after a colon, closes the command bar if it stays
// active, and returns what the bar said and the command the view answered.
func colonCmd(a *App, c string) (string, tea.Cmd) {
	press(a, ":")
	typeIn(a, c)
	cmd := update(a, keyMsg("enter"))
	msg := a.command.ErrMsg()
	if a.command.Active() {
		press(a, "esc")
	}
	return msg, cmd
}

// dismissPrompt lays out each finding with the lead's reason, cutting a long
// text at the last space before 80 runes and ending it with an ellipsis.
func TestDismissPromptShowsEachFindingWithTheLeadsReason(t *testing.T) {
	short := flow.RejectedFinding{
		Finding: review.Finding{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 5, What: "the error names the wrong flag"},
		Reason:  "the flag is documented in the README",
	}
	long := flow.RejectedFinding{
		Finding: review.Finding{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 9, What: "the wait has no test"},
		Reason:  "the test already covers this path through TestTheWaitReadsTheNewRun, which fails when the stale link is not counted as pending",
	}
	if got, want := dismissPrompt(1, []flow.RejectedFinding{short}),
		"Dismiss this finding of round 1's review, which the lead rejected? R1-F1 [med] the error names the wrong flag. The lead: the flag is documented in the README. kingpin records that you accept the rejection, and round 1's review step decides again."; got != want {
		t.Errorf("one finding:\n%q\nwant\n%q", got, want)
	}
	if got, want := dismissPrompt(1, []flow.RejectedFinding{short, long}),
		"Dismiss these findings of round 1's review, which the lead rejected? R1-F1 [med] the error names the wrong flag. The lead: the flag is documented in the README. R1-F2 [med] the wait has no test. The lead: the test already covers this path through TestTheWaitReadsTheNewRun, which… kingpin records that you accept each rejection, and round 1's review step decides again."; got != want {
		t.Errorf("two findings:\n%q\nwant\n%q", got, want)
	}
}

// dismissPrompt removes one trailing full stop from the finding and the
// lead's reason, omits the separator's stop after an ellipsis, and does not
// double punctuation.
func TestDismissPromptDoesNotDoubleAFullStop(t *testing.T) {
	short := flow.RejectedFinding{
		Finding: review.Finding{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "The map write panics on empty input."},
		Reason:  "The map is made on line 2.",
	}
	long := flow.RejectedFinding{
		Finding: review.Finding{ID: "R1-F2", Severity: "med", Path: "b.go", Line: 5, What: strings.Repeat("the map write panics on empty input, ", 3) + "and stops."},
		Reason:  "The map is made on line 2.",
	}
	for name, rf := range map[string]flow.RejectedFinding{"short": short, "long": long} {
		p := dismissPrompt(1, []flow.RejectedFinding{rf})
		if strings.Contains(p, "..") || strings.Contains(p, "….") {
			t.Errorf("%s: prompt has doubled punctuation: %q", name, p)
		}
		if rf.Finding.What == short.Finding.What {
			if want := "[med] The map write panics on empty input. The lead: The map is made on line 2. kingpin records"; !strings.Contains(p, want) {
				t.Errorf("short: prompt lacks %q: %q", want, p)
			}
		} else if !strings.Contains(p, "… The lead: ") {
			t.Errorf("long: prompt lacks %q: %q", "… The lead: ", p)
		}
	}
}

// :dismiss refuses any run that did not stop on a rejected fix, any word that
// is not a finding the lead rejected, and a view that runs no loop.
func TestDismissRefuses(t *testing.T) {
	calls := 0
	f := newFixture(t).rejected()
	a := New(Options{Dir: f.dir, Foreground: true, Dismiss: func([]string) (string, error) {
		calls++
		return "", nil
	}})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(loopDoneMsg{})
	for words, want := range map[string]string{
		"":       ":dismiss takes the findings the lead rejected, or all: R1-F1 [med] and R1-F2 [med]",
		" R1-F3": "the lead did not reject R1-F3",
		" ci":    `"ci" is not a finding the lead rejected`,
	} {
		if msg := colon(a, "dismiss"+words); !strings.Contains(msg, want) {
			t.Errorf(":dismiss%s: %q, want %q", words, msg, want)
		}
	}
	for name, f := range map[string]*fixture{
		"ready":       newFixture(t).shipRun(),
		"round limit": newFixture(t).stoppedAtTheLimit(),
	} {
		a := New(Options{Dir: f.dir, Foreground: true, Dismiss: func([]string) (string, error) {
			calls++
			return "", nil
		}})
		a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		a.Update(loopDoneMsg{})
		want := ":dismiss accepts the lead's rejections only after its fix of a review's findings made no commit and stopped the run, and run K7QX did not stop that way"
		if msg := colon(a, "dismiss R1-F1"); msg != want {
			t.Errorf("%s: %q, want %q", name, msg, want)
		}
	}
	fOnly := newFixture(t).rejected()
	fOnly.st.Rejected.Items = []run.Rejection{{Item: "ci", Reason: "a flaky test"}}
	fOnly.save()
	aOnly := New(Options{Dir: fOnly.dir, Foreground: true, Dismiss: func([]string) (string, error) {
		calls++
		return "", nil
	}})
	aOnly.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	aOnly.Update(loopDoneMsg{})
	if msg := colon(aOnly, "dismiss"); !strings.Contains(msg, "rejected no finding of round 1's review, only ci") {
		t.Errorf(":dismiss with no rejected finding: %q", msg)
	}
	watch := newFixture(t).rejected().app(false, 120, 40)
	if msg := colon(watch, "dismiss R1-F1"); msg != "a dismissal needs a loop to run it: kingpin resume --run K7QX --dismiss R1-F1" || watch.modal.Active() {
		t.Errorf("watching: %q, modal %v", msg, watch.modal.Active())
	}
	f = newFixture(t).rejected()
	watch = New(Options{Dir: f.dir, Foreground: false, Dismiss: func([]string) (string, error) {
		calls++
		return "", nil
	}})
	watch.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	lock, err := f.dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	watch.loadState()
	if msg, want := colon(watch, "dismiss R1-F1"), fmt.Sprintf("a loop runs the run (pid %d)", os.Getpid()); msg != want {
		t.Errorf("watching a running loop: %q, want %q", msg, want)
	}
	if calls != 0 {
		t.Errorf("Dismiss called %d times on refused commands", calls)
	}
}

// A dismissal that fails after its confirmation says why, in the flash and
// in a detail.
func TestADismissalThatFailsSaysWhy(t *testing.T) {
	err := errors.New("reading round 1's review from the run directory: no such file")
	f := newFixture(t).rejected()
	a, calls := dismissApp(t, f, err)
	a.Update(loopDoneMsg{})
	colon(a, "dismiss R1-F1")
	cmd := update(a, keyMsg("y"))
	if cmd == nil || len(*calls) != 0 {
		t.Fatalf("yes: command %v, calls %v", cmd != nil, *calls)
	}
	a.Update(cmd())
	if !a.loopDone || a.flashLvl != chrome.LevelError || a.flash != "dismiss: "+err.Error() {
		t.Errorf("after the failure: loop done %v, level %v, flash %q", a.loopDone, a.flashLvl, a.flash)
	}
	if a.detail == nil || a.detail.title != "dismiss refused" || a.detail.crumb != "dismiss" {
		t.Errorf("detail = %+v, want title dismiss refused", a.detail)
	}
}

// A dismissal shows in the timeline as a stretch of its own, after the stop.
func TestTheTimelineShowsADismissal(t *testing.T) {
	f := newFixture(t).rejected()
	f.log(harness.Event{Kind: flow.KindDismissed, Text: "a person dismissed R1-F1 [med], which the lead rejected in its fix of round 1's findings"})
	a := f.app(true, 120, 40)
	lines := navText(a)
	at := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "dismissed R1-F1") })
	stopped := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "stopped:") })
	if at < 0 || stopped < 0 || at < stopped {
		t.Errorf("the timeline:\n%s", strings.Join(lines, "\n"))
	}
}

// The review step's events after a dismissal join the dismissal's stretch,
// and once the review logs its verdict the stretch takes the verdict's label.
func TestTheTimelinePutsTheReviewAfterADismissalInItsStretch(t *testing.T) {
	f := newFixture(t).rejected()
	f.step, f.round = flow.StepReview, 1
	f.log(harness.Event{Kind: flow.KindDismissed, Text: "a person dismissed R1-F1 [med], which the lead rejected in its fix of round 1's findings"})
	f.log(harness.Event{Kind: flow.KindStep, Text: flow.StepReview})
	f.log(harness.Event{Kind: flow.KindComment, Text: "https://github.com/o/r/pull/9#issuecomment-1"})
	f.log(harness.Event{Kind: flow.KindVerdict, Text: "round 1: ready-to-merge (0 findings blocking, 1 dismissed by a person; checks: 3 pass)"})
	a := f.app(true, 120, 40)
	lines := navText(a)
	at := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "verdict: ready-to-merge") })
	stopped := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "stopped:") })
	if at < 0 || stopped < 0 || at < stopped {
		t.Errorf("the timeline:\n%s", strings.Join(lines, "\n"))
	}
	var row *row
	for _, g := range a.tl.groups {
		for _, r := range g.rows {
			hasDismissed, hasReadyVerdict := false, false
			for _, i := range r.events {
				e := a.tl.events[i]
				if e.Kind == flow.KindDismissed {
					hasDismissed = true
				}
				if e.Kind == flow.KindVerdict && strings.HasPrefix(e.Text, "round 1: ready-to-merge") {
					hasReadyVerdict = true
				}
			}
			if hasDismissed {
				if !hasReadyVerdict {
					t.Errorf("the dismissal's row lacks the ready verdict: events %v", r.events)
				}
				row = r
			}
			if hasReadyVerdict && !hasDismissed {
				t.Errorf("the ready verdict is in a row without the dismissal: events %v", r.events)
			}
		}
	}
	if row == nil {
		t.Fatal("no row holds both the dismissal and the verdict")
	}
	if got := a.tl.stretchLabel(row); got != "verdict: ready-to-merge" {
		t.Errorf("the stretch label = %q, want verdict: ready-to-merge", got)
	}
}

// cutAt leaves short text alone, cuts long text at its last space before n
// runes, and cuts at n runes when there is no space before it.
func TestCutAt(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"short text", 20, "short text"},
		{"abcdefghij", 10, "abcdefghij"},
		{"one two three", 10, "one two…"},
		{"abcde fghij", 6, "abcde…"},
		{"abcdefghij", 4, "abcd…"},
	} {
		if got := cutAt(c.in, c.n); got != c.want {
			t.Errorf("cutAt(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

// A dismissal says what messages it carries to the lead's next turn.
func TestDismissSaysWhatItCarries(t *testing.T) {
	f := newFixture(t).rejected()
	a, calls := dismissApp(t, f, nil)
	a.Update(loopDoneMsg{})
	message(a, "use the fixture")
	colon(a, "dismiss R1-F1")
	cmd := update(a, keyMsg("y"))
	if cmd == nil || len(*calls) != 0 {
		t.Fatalf("yes: command %v, calls %v", cmd != nil, *calls)
	}
	if want := "Dismissing R1-F1, with 1 message for the lead…"; a.flash != want {
		t.Errorf("flash = %q, want %q", a.flash, want)
	}
}

// A dismissal with no finding ID in its event is labeled dismissed.
func TestADismissalWithNoIDIsLabeledDismissed(t *testing.T) {
	f := newFixture(t).rejected()
	f.log(harness.Event{Kind: flow.KindDismissed, Text: "a person dismissed findings"})
	a := f.app(true, 120, 40)
	lines := navText(a)
	at := slices.IndexFunc(lines, func(l string) bool {
		trimmed := strings.TrimRight(l, " ")
		return strings.TrimSpace(trimmed) == "dismissed" || strings.HasSuffix(trimmed, " dismissed")
	})
	if at < 0 {
		t.Fatalf("no timeline line is labeled dismissed:\n%s", strings.Join(lines, "\n"))
	}
	for _, l := range lines[at+1:] {
		if strings.Contains(l, "stopped:") {
			t.Errorf("a stopped line follows the dismissal: %q", l)
		}
	}
	found := false
	for _, g := range a.tl.groups {
		for _, r := range g.rows {
			if r.turn == 0 && a.tl.stretchLabel(r) == "dismissed" {
				found = true
			}
		}
	}
	if !found {
		t.Error("no stretch label is exactly dismissed")
	}
}

// The timeline names every finding a dismissal event lists, in order.
func TestTheTimelineNamesEveryDismissedFinding(t *testing.T) {
	f := newFixture(t).rejected()
	f.log(harness.Event{Kind: flow.KindDismissed, Text: "a person dismissed R1-F1 [med], R2-F3 [low], which the lead rejected in its fix of round 1's findings"})
	a := f.app(true, 120, 40)
	found := false
	for _, g := range a.tl.groups {
		for _, r := range g.rows {
			if a.tl.stretchLabel(r) == "dismissed R1-F1, R2-F3" {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("no stretch is labeled dismissed R1-F1, R2-F3:\n%s", strings.Join(navText(a), "\n"))
	}
}

// The foreground help lists :dismiss with its description.
func TestTheForegroundHelpListsDismiss(t *testing.T) {
	found := false
	for _, s := range helpPanel(true).Sections {
		for _, e := range s.Entries {
			if e.Key == "<:>dismiss" && e.Desc == "Dismiss finding" {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("the foreground help lacks :dismiss: %+v", helpPanel(true).Sections)
	}
}

// The foreground's key help names dismiss among the colon commands.
func TestTheForegroundKeyHelpNamesDismiss(t *testing.T) {
	found := false
	for _, k := range Keys(true) {
		if k.Keys == ":" && strings.Contains(k.Does, "dismiss") {
			found = true
		}
	}
	if !found {
		t.Errorf("Keys(true) colon help lacks dismiss: %+v", Keys(true))
	}
}

// In the foreground the view holds the run's lock itself, and after its loop
// has returned it can still dismiss: the lock is its own loop's, not another.
func TestDismissWorksWhileTheViewHoldsTheRunLock(t *testing.T) {
	f := newFixture(t).rejected()
	a, _ := dismissApp(t, f, nil)
	a.Update(loopDoneMsg{})
	lock, err := f.dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	a.loadState()
	if msg, _ := colonCmd(a, "dismiss R1-F1"); msg != "" || !a.modal.Active() {
		t.Fatalf(":dismiss with the view holding the lock: error %q, modal %v", msg, a.modal.Active())
	}
	drain(a, update(a, keyMsg("esc")))
}

// A dismissal forgets the error of the loop before it, so the view no longer
// says that the old loop failed.
func TestADismissalClearsTheLastLoopsError(t *testing.T) {
	f := newFixture(t).rejected()
	a, _ := dismissApp(t, f, nil)
	a.Update(loopDoneMsg{err: errors.New("the old loop failed")})
	colon(a, "dismiss R1-F1")
	cmd := update(a, keyMsg("y"))
	if cmd == nil {
		t.Fatal("yes did not start a dismissal")
	}
	if out := a.outcome(); strings.Contains(out, "The loop failed") || !strings.Contains(out, ":dismiss <findings|all>") {
		t.Errorf("outcome after dismissing: %q", out)
	}
}

// A dismissal reads the inbox before it says what it carries, so a message
// queued outside the view is counted and logged.
func TestADismissalSeesAMessageQueuedOutsideTheView(t *testing.T) {
	f := newFixture(t).rejected()
	a, _ := dismissApp(t, f, nil)
	a.Update(loopDoneMsg{})
	if err := f.dir.Post(run.Message{Kind: run.MsgSteer, Text: "use the fixture"}); err != nil {
		t.Fatal(err)
	}
	colon(a, "dismiss R1-F1")
	cmd := update(a, keyMsg("y"))
	if cmd == nil {
		t.Fatal("yes did not start a dismissal")
	}
	if want := "Dismissing R1-F1, with 1 message for the lead…"; a.flash != want {
		t.Errorf("flash = %q, want %q", a.flash, want)
	}
}

// :dismiss suggestions appear only for a run whose rejected fix can be
// dismissed, once no loop runs it: not on another stop, not while the
// foreground loop has not returned, and not while a watched loop runs.
func TestDismissSuggestionsWaitForADismissableStoppedRun(t *testing.T) {
	dismiss := func([]string) (string, error) { return "", nil }
	hasDismiss := func(a *App) bool {
		return slices.ContainsFunc(a.suggestCommands(""), func(c string) bool {
			return strings.HasPrefix(c, "dismiss")
		})
	}
	f := newFixture(t).stoppedAtTheLimit()
	a := New(Options{Dir: f.dir, Foreground: true, Dismiss: dismiss})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(loopDoneMsg{})
	if hasDismiss(a) {
		t.Errorf("a run stopped at --max-rounds suggests dismiss: %v", a.suggestCommands(""))
	}
	foreground := newFixture(t).rejected()
	af := New(Options{Dir: foreground.dir, Foreground: true, Dismiss: dismiss})
	af.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if hasDismiss(af) {
		t.Errorf("a foreground view whose loop has not returned suggests dismiss: %v", af.suggestCommands(""))
	}
	watched := newFixture(t).rejected()
	aw := New(Options{Dir: watched.dir, Foreground: false, Dismiss: dismiss})
	aw.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	lock, err := watched.dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	aw.loadState()
	if hasDismiss(aw) {
		t.Errorf("a watched run with a loop running suggests dismiss: %v", aw.suggestCommands(""))
	}
}

// The outcome offers :dismiss only when the run can be dismissed and the view
// has a loop that runs it.
func TestOutcomeOffersDismissOnlyWhenTheRunCanBeDismissed(t *testing.T) {
	dismiss := func([]string) (string, error) { return "", nil }
	f := newFixture(t).stoppedAtTheLimit()
	a := New(Options{Dir: f.dir, Foreground: true, Dismiss: dismiss})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(loopDoneMsg{})
	if out := a.outcome(); strings.Contains(out, ":dismiss <findings|all>") {
		t.Errorf("outcome for a stop at --max-rounds offers dismiss: %q", out)
	}
	noLoop := newFixture(t).rejected()
	b := New(Options{Dir: noLoop.dir, Foreground: true})
	b.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	b.Update(loopDoneMsg{})
	if out := b.outcome(); strings.Contains(out, ":dismiss <findings|all>") {
		t.Errorf("outcome with no Dismiss option offers dismiss: %q", out)
	}
	worked := newFixture(t).rejected()
	worked.st.Turns = worked.st.Rejected.Turn + 1
	worked.save()
	c := New(Options{Dir: worked.dir, Foreground: true, Dismiss: dismiss})
	c.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	c.Update(loopDoneMsg{})
	if out := c.outcome(); strings.Contains(out, ":dismiss <findings|all>") {
		t.Errorf("outcome after the lead has had a turn since the fix offers dismiss: %q", out)
	}
}
