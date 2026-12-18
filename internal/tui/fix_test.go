package tui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// fixCall is one call of the view's Fix option.
type fixCall struct {
	ids     []string
	message string
}

// fixApp is the foreground view of a run that ended ready, with two findings
// below the gate, before its loop has returned. Its Fix records each call,
// and answers with err.
func fixApp(t *testing.T, err error) (*App, *fixture, *[]fixCall) {
	t.Helper()
	f := newFixture(t).shipRun().lowFindings()
	var calls []fixCall
	a := New(Options{Dir: f.dir, Foreground: true, Fix: func(ids []string, message string) (string, error) {
		calls = append(calls, fixCall{ids, message})
		if err != nil {
			return "", err
		}
		return "Reopened the run: the lead fixes R2-F1 [low].", nil
	}})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return a, f, &calls
}

// colon types a command after a colon, and returns what the command bar
// then says, closing it.
func colon(a *App, c string) string {
	press(a, ":")
	typeIn(a, c)
	press(a, "enter")
	msg := a.command.ErrMsg()
	if a.command.Active() {
		press(a, "esc")
	}
	return msg
}

// :fix waits for the loop to return, checks the findings, and asks for a
// message for the lead before it reopens the run with it.
func TestFixReopensTheRunWithAMessage(t *testing.T) {
	a, _, calls := fixApp(t, nil)
	if msg := colon(a, "fix low"); !strings.Contains(msg, "the loop has not returned yet") {
		t.Errorf(":fix while the loop runs: %q", msg)
	}
	a.Update(loopDoneMsg{})
	if !strings.Contains(a.flash, ":fix reopens it for the lead") {
		t.Errorf("the flash when the loop returns ready: %q", a.flash)
	}
	if msg := colon(a, "fix R2-F9"); !strings.Contains(msg, "round 2's review has no finding R2-F9") {
		t.Errorf(":fix R2-F9: %q", msg)
	}
	if msg := colon(a, "fix low"); msg != "" || a.mode != modeFix || !a.typing {
		t.Fatalf(":fix low: error %q, mode %d, typing %v", msg, a.mode, a.typing)
	}
	if !strings.Contains(a.flash, "Fix R2-F1 [low]: type anything else the lead is to do") {
		t.Errorf("flash %q", a.flash)
	}
	a.syncInput()
	if p := a.input.in.Prompt; !strings.HasPrefix(p, "fix> ") {
		t.Errorf("prompt %q", p)
	}
	typeIn(a, "keep the old flag as an alias")
	drain(a, update(a, keyMsg("enter")))
	if want := []fixCall{{[]string{"R2-F1"}, "keep the old flag as an alias"}}; !slices.EqualFunc(*calls, want, func(x, y fixCall) bool {
		return slices.Equal(x.ids, y.ids) && x.message == y.message
	}) {
		t.Errorf("Fix called with %+v, want %+v", *calls, want)
	}
	if a.loopDone || a.mode != modeNormal || a.typing || !strings.Contains(a.flash, "Reopened the run") {
		t.Errorf("after the reopen: loop done %v, mode %d, typing %v, flash %q", a.loopDone, a.mode, a.typing, a.flash)
	}
	// The new loop returns like the first.
	a.Update(loopDoneMsg{})
	if !a.loopDone {
		t.Error("the new loop's return is not seen")
	}
}

// On a review with no findings, :fix picks none, and the input line asks
// what the lead is to do: that is the request, and Enter on an empty line
// leaves the reopen to find a conflict. :fix none does the same on a review
// that has findings.
func TestFixWithNoFindingsTakesARequest(t *testing.T) {
	for _, c := range []struct {
		name, cmd, typed string
		findings         bool
	}{
		{name: "no findings, a request", cmd: "fix", typed: "merge main in and keep both rows"},
		{name: "no findings, an empty line", cmd: "fix"},
		{name: "none, a request", cmd: "fix none", typed: "rename the flag", findings: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t).shipRun()
			if c.findings {
				f.lowFindings()
			} else {
				if err := os.MkdirAll(f.dir.RoundDir(2), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := f.dir.WriteJSON(filepath.Join(f.dir.RoundDir(2), "findings.json"), review.Reviewed{}); err != nil {
					t.Fatal(err)
				}
			}
			var calls []fixCall
			a := New(Options{Dir: f.dir, Foreground: true, Fix: func(ids []string, message string) (string, error) {
				calls = append(calls, fixCall{ids, message})
				return "Reopened the run: the lead does what you asked.", nil
			}})
			a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			a.Update(loopDoneMsg{})
			if msg := colon(a, c.cmd); msg != "" || a.mode != modeFix || !a.typing || len(a.fixing) != 0 {
				t.Fatalf(":%s: error %q, mode %d, typing %v, fixing %v", c.cmd, msg, a.mode, a.typing, a.fixing)
			}
			if !strings.Contains(a.flash, "Fix: type what the lead is to do. Enter on an empty line reopens the run only if the PR conflicts with main") {
				t.Errorf("flash %q", a.flash)
			}
			typeIn(a, c.typed)
			drain(a, update(a, keyMsg("enter")))
			if len(calls) != 1 || len(calls[0].ids) != 0 || calls[0].message != c.typed {
				t.Errorf("Fix called with %+v, want no findings and %q", calls, c.typed)
			}
		})
	}
}

// esc drops the fix: Fix is not called, and the line is the run's again.
func TestFixEscDrops(t *testing.T) {
	a, _, calls := fixApp(t, nil)
	a.Update(loopDoneMsg{})
	colon(a, "fix")
	if !slices.Equal(a.fixing, []string{"R2-F1", "R2-F2"}) {
		t.Errorf(":fix alone picks %v, want every finding", a.fixing)
	}
	typeIn(a, "half a message")
	press(a, "esc")
	if len(*calls) != 0 || a.mode != modeNormal || a.fixing != nil || a.input.value() != "" || !strings.Contains(a.flash, "No fix") {
		t.Errorf("after esc: calls %v, mode %d, fixing %v, line %q, flash %q", *calls, a.mode, a.fixing, a.input.value(), a.flash)
	}
	// Enter on the run's line now does what it does on an ended run.
	press(a, "i")
	typeIn(a, "hello")
	press(a, "enter")
	if len(*calls) != 0 || !strings.Contains(a.flash, "The run has ended") {
		t.Errorf("a message after esc: calls %v, flash %q", *calls, a.flash)
	}
}

// A reopen that fails leaves the view on the ended run, and says why.
func TestFixThatFailsSaysWhy(t *testing.T) {
	a, _, calls := fixApp(t, errors.New("https://github.com/o/r/pull/9 is merged, so there is nothing to fix"))
	a.Update(loopDoneMsg{})
	colon(a, "fix nit")
	drain(a, update(a, keyMsg("enter")))
	if len(*calls) != 1 || !a.loopDone || !strings.Contains(a.flash, "fix: https://github.com/o/r/pull/9 is merged") {
		t.Errorf("calls %v, loop done %v, flash %q", *calls, a.loopDone, a.flash)
	}
	if a.detail == nil || a.detail.title != "fix refused" || a.detail.crumb != "fix" {
		t.Errorf("detail = %+v; want title fix refused, crumb fix", a.detail)
	}
}

// :fix reopens only a run that ended ready, and a view that runs no loop
// gives the command that does.
func TestFixRefuses(t *testing.T) {
	f := newFixture(t).running()
	if msg := colon(f.app(true, 120, 40), "fix"); !strings.Contains(msg, "has not ended, so there is nothing to reopen") {
		t.Errorf("a running run: %q", msg)
	}
	f = newFixture(t).shipRun().lowFindings()
	f.st.Ready, f.st.Reason = false, "canceled by a person"
	f.save()
	if msg := colon(f.app(true, 120, 40), "fix"); !strings.Contains(msg, "ended without a ready verdict") {
		t.Errorf("a canceled run: %q", msg)
	}
	f = newFixture(t).shipRun().lowFindings()
	a := f.app(false, 120, 40)
	if msg := colon(a, "fix R2-F2 low"); msg != "a fix needs a loop to run it: kingpin resume --run K7QX --fix R2-F1,R2-F2 --message '<what the lead is to do>'" {
		t.Errorf("watching: %q", msg)
	}
	if msg := colon(a, "fix none"); msg != "a fix needs a loop to run it: kingpin resume --run K7QX --fix none --message '<what the lead is to do>'" {
		t.Errorf("watching, none: %q", msg)
	}
	if a.mode != modeNormal || len(f.inbox()) != 0 {
		t.Errorf("watching: mode %d, inbox %v", a.mode, f.inbox())
	}
}

// A reopen shows in the timeline under its round, as a fix of what the
// person picked.
func TestTheTimelineShowsAReopen(t *testing.T) {
	f := newFixture(t).shipRun().lowFindings()
	f.in(flow.StepFix, 2)
	f.log(harness.Event{Kind: flow.KindReopened, Text: "a person picked R2-F1 [low] and R2-F2 [nit] from round 2's review, which did not block (--block-on med), for the lead to fix"})
	f.log(harness.Event{Kind: flow.KindLoop, Text: "loop started (pid 7) at step fix, round 2"})
	f.st.Status, f.st.Ready = run.Running, false
	f.save()
	a := f.app(true, 120, 40)
	lines := navText(a)
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "reopened to fix R2-F1") }) {
		t.Errorf("the timeline:\n%s", strings.Join(lines, "\n"))
	}
}

// In a branch run, :fix none flashes that the branch conflicts with the base,
// not a PR.
func TestFixABranchRunNamesTheBranchConflict(t *testing.T) {
	f := newFixture(t).shipRun().lowFindings()
	f.st.Publish = run.PublishBranch
	f.st.PR = nil
	f.save()
	a := New(Options{Dir: f.dir, Foreground: true, Fix: func([]string, string) (string, error) { return "", nil }})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(loopDoneMsg{})
	if msg := colon(a, "fix none"); msg != "" || a.mode != modeFix {
		t.Fatalf(":fix none: msg %q, mode %d", msg, a.mode)
	}
	if want := "Fix: type what the lead is to do. Enter on an empty line reopens the run only if the branch conflicts with main, for the lead to merge it in. esc drops it."; a.flash != want {
		t.Errorf("flash %q, want %q", a.flash, want)
	}
}
