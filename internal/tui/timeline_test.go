package tui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
)

// outline is a timeline as the list shows it: each group, and in it each
// turn and each stretch worth a row.
func outline(tl *timeline) []string {
	var out []string
	for _, g := range tl.groups {
		line := g.key + ":"
		for _, r := range g.rows {
			switch {
			case r.turn > 0:
				line += fmt.Sprintf(" t%d %s %s", r.turn, r.role, r.turnLabel())
			case tl.shown(r):
				line += " [" + tl.stretchLabel(r) + "]"
			}
		}
		out = append(out, line)
	}
	return out
}

// shipOutline is how the list shows the fixture's shipRun.
var shipOutline = []string{
	"setup:",
	"clarify: t1 lead ready",
	"implement: t2 lead delegate t3 sidekick brief 1 t4 lead done",
	"publish: [PR #9]",
	"round-1: [checks: 3 pass] t5 reviewer reviewed [verdict: needs-work] t6 lead fixed [pushed abc1234567..def4567890]",
	"round-2: [checks: 3 pass] t7 reviewer reviewed [verdict: ready-to-merge]",
}

func timelineOf(t *testing.T, f *fixture) *timeline {
	t.Helper()
	evs, err := f.dir.Events()
	if err != nil {
		t.Fatal(err)
	}
	tl := newTimeline()
	for _, e := range evs {
		tl.add(e)
	}
	return tl
}

// Each event goes where the loop filed it: the steps before the pull request
// are groups, each round after it is one, and a fix's turn and push are in
// the round they fix.
func TestTimelineFilesEachEventWhereTheLoopDid(t *testing.T) {
	tl := timelineOf(t, newFixture(t).shipRun())
	if got := outline(tl); !slices.Equal(got, shipOutline) {
		t.Fatalf("outline:\n%q\nwant\n%q", got, shipOutline)
	}
	// Every event is in exactly one group, and in one row of it.
	seen := map[int]int{}
	for _, g := range tl.groups {
		inRows := 0
		for _, r := range g.rows {
			inRows += len(r.events)
		}
		if inRows != len(g.events) {
			t.Errorf("%s: %d events, %d in its rows", g.key, len(g.events), inRows)
		}
		for _, i := range g.events {
			seen[i]++
		}
	}
	for i := range tl.events {
		if seen[i] != 1 {
			t.Errorf("event %d (%s %q) is in %d groups", i, tl.events[i].Kind, tl.events[i].Text, seen[i])
		}
	}
	// The sidekick's turn holds its own events, and the brief's.
	r := tl.turns[3]
	if r.g.key != flow.StepImplement || r.task != 1 || len(r.events) != 5 {
		t.Errorf("turn 3: group %s, brief %d, %d events; want implement, brief 1, 5", r.g.key, r.task, len(r.events))
	}
}

// A run logged before events carried their step, round and brief is grouped
// as the same run logged with them: from its step events and loop starts.
func TestTimelineGroupsAnOlderRunTheSameWay(t *testing.T) {
	f := newFixture(t)
	f.unstamped = true
	tl := timelineOf(t, f.shipRun())
	if got := outline(tl); !slices.Equal(got, shipOutline) {
		t.Fatalf("outline:\n%q\nwant\n%q", got, shipOutline)
	}
	stamped := timelineOf(t, newFixture(t).shipRun())
	for _, g := range stamped.groups {
		if !slices.Equal(tl.byKey[g.key].events, g.events) {
			t.Errorf("%s holds events %v, and %v when stamped", g.key, tl.byKey[g.key].events, g.events)
		}
	}
}

// A loop that died leaves its turn with no end: a later loop start, or the
// run's end, cuts it off. In a run whose events carry no stamps, the new
// loop's start line says where the run stands.
func TestTimelineCutsOffATurnALoopLeft(t *testing.T) {
	f := newFixture(t)
	f.unstamped = true
	f.log(harness.Event{Kind: flow.KindLoop, Text: "loop started at step setup, round 0"})
	f.in(flow.StepChecks, 1).in(flow.StepReview, 1).in(flow.StepFix, 1)
	f.log(harness.Event{Kind: flow.KindTurn, Turn: 9, Role: profile.Lead, Text: "Fix: address the findings"})
	f.log(harness.Event{Kind: harness.KindText, Turn: 9, Role: profile.Lead, Text: "Working."})
	f.log(harness.Event{Kind: flow.KindLoop, Text: "loop started at step fix, round 2"})
	f.log(harness.Event{Kind: flow.KindTurn, Turn: 10, Role: profile.Lead, Text: "Fix: address the findings"})
	tl := timelineOf(t, f)
	cut, next := tl.turns[9], tl.turns[10]
	if !cut.ended || cut.how != "cut off" || cut.turnLabel() != "cut off" {
		t.Errorf("turn 9: ended %v, how %q, label %q; want it cut off", cut.ended, cut.how, cut.turnLabel())
	}
	if next.ended || next.turnLabel() != "running" {
		t.Errorf("turn 10: ended %v, label %q; want it running", next.ended, next.turnLabel())
	}
	// The new loop is a row of its own, where it says the run stands.
	want := []string{"setup:", "round-1: t9 lead cut off", "round-2: [loop started] t10 lead running"}
	if got := outline(tl); !slices.Equal(got, want) {
		t.Errorf("outline:\n%q\nwant\n%q", got, want)
	}

	// The second loop dies too, and kingpin cancel, with no loop to ask,
	// ends the run: the turn it left is cut off there.
	tl.add(harness.Event{Kind: flow.KindEnded, Time: f.at.Add(time.Minute), Text: "canceled by a person"})
	if !next.ended || next.turnLabel() != "cut off" {
		t.Errorf("turn 10, after the run ended: ended %v, label %q; want it cut off", next.ended, next.turnLabel())
	}
	if tl.open != nil {
		t.Errorf("turn %d is still open after the run ended", tl.open.turn)
	}
}

// A turn that is stopped, or that fails, says so until a status says more.
func TestTurnLabels(t *testing.T) {
	for _, c := range []struct {
		r    row
		want string
	}{
		{row{turn: 1, role: profile.Lead}, "running"},
		{row{turn: 1, role: profile.Lead, ended: true, how: "finished"}, ""},
		{row{turn: 1, role: profile.Lead, ended: true, how: "stopped"}, "stopped"},
		{row{turn: 1, role: profile.Lead, ended: true, how: "failed"}, "failed"},
		{row{turn: 1, role: profile.Lead, ended: true, how: "finished", status: "delegate"}, "delegate"},
		{row{turn: 3, role: profile.Sidekick, task: 2, ended: true, status: "done"}, "brief 2"},
	} {
		if got := c.r.turnLabel(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}

func TestDurationsAndOffsets(t *testing.T) {
	for _, c := range []struct {
		d       time.Duration
		dur, at string
	}{
		{0, "0s", "00:00"},
		{42*time.Second + 400*time.Millisecond, "42s", "00:42"},
		{5*time.Minute + 7*time.Second, "5m07s", "05:07"},
		{62 * time.Minute, "1h02m", "1:02:00"},
		{99*time.Hour + 59*time.Minute, "99h59m", "99:59:00"},
		{100 * time.Hour, "4d", "100:00:00"},
		{-time.Second, "-1s", "00:00"},
	} {
		if got := duration(c.d); got != c.dur {
			t.Errorf("duration(%v) = %q, want %q", c.d, got, c.dur)
		}
		if got := offset(c.d); got != c.at {
			t.Errorf("offset(%v) = %q, want %q", c.d, got, c.at)
		}
	}
}

// A branch run's publish event is labeled "branch on origin".
func TestTimelineLabelsABranchPublish(t *testing.T) {
	f := newFixture(t)
	f.in(flow.StepPublish, 0).log(harness.Event{Kind: flow.KindPR, Text: "kingpin/123-fix-login is on origin, with no pull request; its description is /r/description.md"})
	tl := timelineOf(t, f)
	if got := outline(tl); len(got) != 1 || got[0] != "publish: [branch on origin]" {
		t.Errorf("outline = %q, want [publish: [branch on origin]]", got)
	}
}

// A local run's publish events are labeled "published <sha>" and
// "branch (local)".
func TestTimelineLabelsALocalPublish(t *testing.T) {
	for _, c := range []struct {
		name, text, want string
	}{
		{"published", "published abc1234567 on kingpin/x (no remote)", "published abc1234567"},
		{"description", "kingpin/123-fix-login (local) holds the work, with no remote; its description is /r/description.md", "branch (local)"},
		{"other", "a publish note", "published"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.in(flow.StepPublish, 0).log(harness.Event{Kind: flow.KindPublish, Text: c.text})
			tl := timelineOf(t, f)
			if got := outline(tl); len(got) != 1 || got[0] != "publish: ["+c.want+"]" {
				t.Errorf("outline = %q, want [publish: [%s]]", got, c.want)
			}
		})
	}
}

func TestTimelineLabelsACheck(t *testing.T) {
	for _, c := range []struct {
		name   string
		events []harness.Event
		want   string
	}{
		{
			"start", []harness.Event{
				{Kind: flow.KindCheck, Text: "check test: make check, on abc1234567"},
			},
			"check test: make check, on abc1234567",
		},
		{
			"fail", []harness.Event{
				{Kind: flow.KindCheck, Text: "check test: make check, on abc1234567"},
				{Kind: flow.KindCheck, Tool: flow.CheckFailed, Text: "check test: fail (exit 2) after 41s; log: /r/x.log\nline 1"},
			},
			"check test: fail (exit 2) after 41s",
		},
		{
			"fail whose tail names a log", []harness.Event{
				{Kind: flow.KindCheck, Text: "check test: make check, on abc1234567"},
				{Kind: flow.KindCheck, Tool: flow.CheckFailed, Text: "check test: fail (exit 2) after 41s; log: /r/x.log\nFAIL pkg/a\nsee the details; log: /tmp/go-build/out.txt"},
			},
			"check test: fail (exit 2) after 41s",
		},
		{
			"recorded fail", []harness.Event{
				{Kind: flow.KindCheck, Tool: flow.CheckFailed, Text: "check test: fail (exit 2) after 1s (recorded earlier, not run again); log: /r/x.log"},
			},
			"check test: fail (exit 2) after 1s (recorded earlier, not run again)",
		},
		{
			"pass", []harness.Event{
				{Kind: flow.KindCheck, Tool: flow.CheckPassed, Text: "check test: pass after 3m12s"},
			},
			"check test: pass after 3m12s",
		},
		{
			"start with log in command", []harness.Event{
				{Kind: flow.KindCheck, Text: "check test: make test; log: x, on abc1234567"},
			},
			"check test: make test; log: x, on abc1234567",
		},
		{
			"checks summary wins", []harness.Event{
				{Kind: flow.KindCheck, Text: "check test: make check, on abc1234567"},
				{Kind: flow.KindCheck, Tool: flow.CheckPassed, Text: "check test: pass after 41s"},
				{Kind: flow.KindChecks, Text: "checks on abc1234567: 1 pass"},
			},
			"checks: 1 pass",
		},
		{
			"a review that starts while checks run", []harness.Event{
				{Kind: flow.KindChecks, Text: "3 pending checks on abc1234: the review starts now, and its verdict waits for the checks"},
			},
			"checks: 3 pending",
		},
		{
			"a review that starts while one check runs", []harness.Event{
				{Kind: flow.KindChecks, Text: "1 pending check on abc1234: the review starts now, and its verdict waits for the checks"},
			},
			"checks: 1 pending",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.in(flow.StepChecks, 1)
			for _, e := range c.events {
				f.log(e)
			}
			tl := timelineOf(t, f)
			if got := outline(tl); len(got) != 1 || got[0] != "round-1: ["+c.want+"]" {
				t.Errorf("outline = %q, want [round-1: [%s]]", got, c.want)
			}
		})
	}
}

// A verdict that waited for the checks has a row of its own after theirs, so
// the list shows how they ended. One that did not wait is in one row with what
// came before it.
func TestTheTimelineShowsTheChecksThatAVerdictWaitedFor(t *testing.T) {
	verdict := harness.Event{Kind: flow.KindVerdict, Text: "round 1: needs-work (1 finding blocking; checks: 7 pass, 3 skipping)"}
	waiting := harness.Event{Kind: flow.KindChecks, Text: "waiting for 3 pending checks on abc1234 (at most 30m0s)"}
	for _, c := range []struct {
		name string
		then []harness.Event
		want string
	}{
		{
			"waited", []harness.Event{
				waiting,
				{Kind: flow.KindChecks, Text: "checks on abc1234: 7 pass, 3 skipping"},
				{Kind: flow.KindComment, Text: "https://github.com/o/r/pull/9#issuecomment-1"},
				verdict,
			},
			"[checks: 7 pass, 3 skipping] [verdict: needs-work]",
		},
		{"still waiting", []harness.Event{waiting}, "[checks: waiting for 3 pending checks on abc1234 (at most 30m0s)]"},
		{
			"did not wait", []harness.Event{
				{Kind: flow.KindComment, Text: "https://github.com/o/r/pull/9#issuecomment-1"},
				verdict,
			},
			"[verdict: needs-work]",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.in(flow.StepChecks, 1).log(harness.Event{Kind: flow.KindChecks, Text: "3 pending checks on abc1234: the review starts now, and its verdict waits for the checks"})
			f.in(flow.StepReview, 1).turn(1, profile.Reviewer, "review round 1", "One finding.", "reviewed", 4*time.Minute)
			for _, e := range c.then {
				f.log(e)
			}
			want := "round-1: [checks: 3 pending] t1 reviewer reviewed " + c.want
			if got := outline(timelineOf(t, f)); len(got) != 1 || got[0] != want {
				t.Errorf("outline = %q, want %q", got, want)
			}
		})
	}
}
