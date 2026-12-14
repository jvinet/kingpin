package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
)

// message types a message on the input line and sends it.
func message(a *App, text string) {
	press(a, "i")
	typeIn(a, text)
	press(a, "enter")
	press(a, "esc")
}

// queuedRows are the log's queued messages, as "role: text".
func queuedRows(a *App) []string {
	var out []string
	for _, id := range a.log.rows {
		if id < 0 {
			e := a.log.event(id)
			out = append(out, e.Role+": "+e.Text)
		}
	}
	return out
}

// reads does what a loop does as it reads the inbox: it logs each message's
// steer event, and only then removes the message. Between the two, the view
// reads the events.
func reads(t *testing.T, f *fixture, a *App) {
	t.Helper()
	ms := f.inbox()
	for _, m := range ms {
		f.at = m.Time.Add(-time.Second) // log puts the event a second on: when it was sent
	}
	for _, m := range ms {
		to := m.To
		if to == "" {
			to = profile.Lead
		}
		f.log(harness.Event{Kind: flow.KindSteer, Role: to, Tool: flow.SteerWaits, Text: m.Text})
	}
	a.Update(changedMsg{})
	for _, m := range ms {
		if err := f.dir.Consume(m); err != nil {
			t.Fatal(err)
		}
	}
	a.Update(tickMsg{})
}

// A message sent while no loop runs the run, as after the view's loop has
// returned on a stopped run, shows among the events at once, as queued, and
// a note that stays says what sends it. Once a loop reads it, the loop's own
// event takes its place, never beside it, and the note goes.
func TestAQueuedMessageShowsAtOnce(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	a, _ := resumeApp(t, f, nil)
	a.now = func() time.Time { return f.at }
	a.Update(loopDoneMsg{})
	title := ansi.Strip(a.logTitle())
	message(a, "use the fixture")
	if got := queuedRows(a); !slices.Equal(got, []string{"lead: use the fixture"}) {
		t.Fatalf("queued rows %q", got)
	}
	if last := a.log.rows[len(a.log.rows)-1]; last >= 0 || a.log.cursor != len(a.log.rows)-1 {
		t.Errorf("the queued row is not the last, or the cursor is not on it: row %d, cursor %d of %d", last, a.log.cursor, len(a.log.rows))
	}
	if !slices.ContainsFunc(screen(a), func(row string) bool {
		return strings.Contains(row, "person   steer    queued for the lead: use the fixture")
	}) {
		t.Errorf("the screen does not show the queued row:\n%s", strings.Join(screen(a), "\n"))
	}
	if got := ansi.Strip(a.logTitle()); got != title {
		t.Errorf("the title counts the queued message: %q, before it %q", got, title)
	}
	note := "→ lead: queued, since no loop runs the run. :resume 2 goes on with it, and the message goes at the top of the lead's next turn."
	if a.flash != note || !a.flashEnd.IsZero() {
		t.Errorf("the flash is\n%q (until %v)\nwant, until it is replaced,\n%q", a.flash, a.flashEnd, note)
	}
	// The flash a moment's command leaves goes, and the note stays.
	at := f.at.Add(time.Minute)
	a.now = func() time.Time { return at }
	a.Update(tickMsg{})
	if a.flash != note {
		t.Errorf("a minute later, the flash is %q", a.flash)
	}

	reads(t, f, a)
	var steers []string
	for _, id := range a.log.rows {
		if e := a.log.event(id); e.Kind == flow.KindSteer {
			steers = append(steers, e.Tool+": "+e.Text)
		}
	}
	if want := []string{flow.SteerWaits + ": use the fixture"}; !slices.Equal(steers, want) {
		t.Errorf("once the loop read it, the steer rows are %q, want %q", steers, want)
	}
	if a.flash != "" {
		t.Errorf("once the loop read it, the flash is %q", a.flash)
	}
}

// Between the loop's event and its removal of the message, the view shows
// the message once, as the loop's event.
func TestAMessageTheLoopLoggedIsNotQueued(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	a := f.app(true, 120, 40)
	a.Update(loopDoneMsg{})
	message(a, "use the fixture")
	sent := f.inbox()[0].Time
	f.at = sent.Add(-time.Second) // log puts the event a second on: when it was sent
	f.log(harness.Event{Kind: flow.KindSteer, Role: profile.Lead, Tool: flow.SteerWaits, Text: "use the fixture"})
	a.Update(changedMsg{})
	if got := queuedRows(a); len(got) != 0 || len(f.inbox()) != 1 {
		t.Errorf("queued %q, with %d messages in the inbox", got, len(f.inbox()))
	}
	// A message sent after the loop logged that one is another.
	if err := f.dir.Post(run.Message{Kind: run.MsgSteer, Text: "use the fixture", Time: sent.Add(time.Nanosecond)}); err != nil {
		t.Fatal(err)
	}
	a.Update(tickMsg{})
	if got := queuedRows(a); !slices.Equal(got, []string{"lead: use the fixture"}) {
		t.Errorf("the same words again: queued %q", got)
	}
}

// One event of the loop's stands for one message: of two with the same
// words, the one the loop has not read yet is still queued.
func TestOneEventStandsForOneMessage(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	a := f.app(true, 120, 40)
	a.Update(loopDoneMsg{})
	message(a, "again")
	message(a, "again")
	f.at = f.inbox()[1].Time.Add(-time.Second) // log puts the event a second on: when the second was sent
	f.log(harness.Event{Kind: flow.KindSteer, Role: profile.Lead, Tool: flow.SteerWaits, Text: "again"})
	a.Update(changedMsg{})
	if got := queuedRows(a); !slices.Equal(got, []string{"lead: again"}) {
		t.Errorf("queued %q, want the one message the loop has not read", got)
	}
}

// Queued messages are listed only where the run's next events go: under
// All, and under the last group, not under an earlier one.
func TestQueuedMessagesShowAtTheLiveEnd(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	a := f.app(true, 120, 40)
	a.Update(loopDoneMsg{})
	message(a, "use the fixture")
	message(a, "@sidekick and the race tests")
	want := []string{"lead: use the fixture", "sidekick: and the race tests"}
	for _, c := range []struct {
		cmd  string
		want []string
	}{{"implement", nil}, {"round 1", want}, {"implement", nil}, {"all", want}} {
		if msg := colon(a, c.cmd); msg != "" {
			t.Fatalf(":%s: %q", c.cmd, msg)
		}
		if got := queuedRows(a); !slices.Equal(got, c.want) {
			t.Errorf(":%s: queued %q, want %q", c.cmd, got, c.want)
		}
	}
	// Under All, a filter keeps the queued messages that match it.
	press(a, "/")
	typeIn(a, "race")
	press(a, "enter")
	if got := queuedRows(a); !slices.Equal(got, want[1:]) {
		t.Errorf("filtered on race: queued %q", got)
	}
}

// While a loop runs, a message for a role whose turn is not running waits in
// inbox/ until the running turn ends: it shows as queued meanwhile, and the
// note about it goes after a while, since the loop will read it.
func TestAMessageForAnotherRoleIsQueuedWhileATurnRuns(t *testing.T) {
	f := newFixture(t).running()
	a := f.app(true, 120, 40)
	message(a, "@sidekick and the race tests")
	if got := queuedRows(a); !slices.Equal(got, []string{"sidekick: and the race tests"}) {
		t.Errorf("queued %q", got)
	}
	if a.flash != "→ sidekick: the message waits at the top of its next turn" || a.flashEnd.IsZero() {
		t.Errorf("the flash is %q, until %v", a.flash, a.flashEnd)
	}
	// One for the running turn stops it: the loop reads it at once.
	message(a, "and the cache")
	if got := queuedRows(a); len(got) != 2 {
		t.Errorf("queued %q", got)
	}
	if !strings.Contains(a.flash, "its turn stops") {
		t.Errorf("the flash is %q", a.flash)
	}
}

// In a view that runs no loop, the note names kingpin resume, and goes once
// a loop somewhere has read the message. A message for the reviewer, which
// the loop drops, is never listed.
func TestTheNoteGoesOnceALoopReadsTheMessage(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	a := f.app(false, 120, 40)
	message(a, "use the fixture")
	if !strings.HasPrefix(a.flash, "→ lead: queued, since no loop runs the run. kingpin resume --max-rounds 2 goes on with it") {
		t.Errorf("the flash is %q", a.flash)
	}
	if err := f.dir.Post(run.Message{Kind: run.MsgSteer, To: profile.Reviewer, Text: "look again"}); err != nil {
		t.Fatal(err)
	}
	a.Update(tickMsg{}) // the clock's tick reads inbox/, where another terminal's message lands
	if got := queuedRows(a); !slices.Equal(got, []string{"lead: use the fixture"}) {
		t.Errorf("queued %q", got)
	}
	reads(t, f, a)
	if a.flash != "" || len(queuedRows(a)) != 0 {
		t.Errorf("once a loop read it: flash %q, queued %q", a.flash, queuedRows(a))
	}
}

// :resume says which messages the new loop carries to the workers: the ones
// queued in inbox/, and the ones an earlier loop read and kept for a turn
// that had not come.
func TestResumeSaysWhatItCarries(t *testing.T) {
	for _, c := range []struct {
		name     string
		kept     map[string][]string
		messages []string
		want     string
	}{
		{"none", nil, nil, "Resuming the run at --max-rounds 2…"},
		{"one", nil, []string{"use the fixture"}, "Resuming the run at --max-rounds 2, with 1 message for the lead…"},
		{
			"queued and kept", map[string][]string{profile.Lead: {"keep the API"}},
			[]string{"use the fixture", "@sidekick and the race tests"},
			"Resuming the run at --max-rounds 2, with 2 messages for the lead and 1 for the sidekick…",
		},
		{"only the sidekick's", nil, []string{"@sidekick and the race tests"}, "Resuming the run at --max-rounds 2, with 1 message for the sidekick…"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t).stoppedAtTheLimit()
			f.st.Queued = c.kept
			f.save()
			a, _ := resumeApp(t, f, nil)
			a.Update(loopDoneMsg{})
			for _, m := range c.messages {
				message(a, m)
			}
			resume(a, "")
			if a.flash != c.want {
				t.Errorf("the flash is\n%q\nwant\n%q", a.flash, c.want)
			}
		})
	}
}
