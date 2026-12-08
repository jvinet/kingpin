package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/tabwriter"
	"time"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
)

var sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")

// Unpainted, the grid writes what tabwriter wrote, to the byte; painted, it
// writes the same characters, in the same columns.
func TestGridIsTabwriter(t *testing.T) {
	rows := [][]string{
		{"RUN", "STATUS", "LOOP", "LAST EVENT"},
		{"123-fix-login", "running", "pid 42", "3m ago"},
		{"7-é-日本", "", "-", ""},
		{"", "ended", "", "19h56m ago"},
	}
	var want strings.Builder
	tw := tabwriter.NewWriter(&want, 0, 0, 2, ' ', 0)
	for _, r := range rows {
		tw.Write([]byte(strings.Join(r, "\t") + "\n"))
	}
	tw.Flush()
	for _, paint := range []console.Painter{console.Plain, console.ANSI} {
		g := &grid{paint: paint}
		for _, r := range rows {
			var cells []piece
			for i, c := range r {
				cells = append(cells, g.cell(c, console.Style(i+1)))
			}
			g.row(cells...)
		}
		var got strings.Builder
		g.write(&got)
		if plain := sgr.ReplaceAllString(got.String(), ""); plain != want.String() {
			t.Errorf("got\n%s\nwant\n%s", plain, want.String())
		}
	}
}

func TestStatusStyle(t *testing.T) {
	cases := []struct {
		st   run.State
		pid  int
		want console.Style
	}{
		{run.State{Status: run.Running}, 42, console.StyleGreen},
		{run.State{Status: run.Running}, -1, console.StyleGreen},
		{run.State{Status: run.Running}, 0, console.StyleYellow}, // its loop died
		{run.State{Status: run.Waiting}, 42, console.StyleYellow},
		{run.State{Status: run.Waiting}, 0, console.StyleYellow},
		{run.State{Status: run.Stopped}, 0, console.StyleYellow},
		{run.State{Status: run.Ended, Ready: true}, 0, console.StyleGreen},
		{run.State{Status: run.Ended}, 0, console.StyleRed},
	}
	for _, c := range cases {
		if got := statusStyle(&c.st, c.pid); got != c.want {
			t.Errorf("%s, ready %v, loop %d: style %d, want %d", c.st.Status, c.st.Ready, c.pid, got, c.want)
		}
	}
}

// A running loop needs nothing, so it is not colored; a missing one is
// yellow until the run has ended.
func TestLoopStyle(t *testing.T) {
	cases := []struct {
		status string
		pid    int
		want   console.Style
	}{
		{run.Running, 42, console.StyleNone},
		{run.Running, -1, console.StyleNone},
		{run.Running, 0, console.StyleYellow},
		{run.Stopped, 0, console.StyleYellow},
		{run.Ended, 0, console.StyleDim},
	}
	for _, c := range cases {
		if got := loopStyle(&run.State{Status: c.status}, c.pid); got != c.want {
			t.Errorf("%s, loop %d: style %d, want %d", c.status, c.pid, got, c.want)
		}
	}
}

// statusRun is a run that stopped in its first round, with a lead that has
// spent something.
func statusRun(t *testing.T) (*run.Dir, *run.State) {
	t.Helper()
	t.Setenv("KINGPIN_STATE_DIR", t.TempDir())
	d, err := run.Create(run.Root(), "123-fix-login")
	if err != nil {
		t.Fatal(err)
	}
	st := &run.State{
		ID: d.ID, Kind: run.KindShip, Created: time.Now(),
		Issue:  &run.Issue{Number: 123, Title: "Fix the login", URL: "https://github.com/o/r/issues/123"},
		PR:     &run.PR{Number: 7, URL: "https://github.com/o/r/pull/7"},
		Branch: "kingpin/123-fix-login", Worktree: "/work/r-123-fix-login",
		Bindings: profile.Bindings{Lead: profile.Binding{Name: "opus"}, Reviewer: profile.Binding{Name: "opus"}},
		Usage:    map[string]harness.Usage{profile.Lead: {OutputTokens: 1000, CostUSD: 1.5}},
		Prompts:  "default", Limits: profile.DefaultLimits,
		Status: run.Stopped, Reason: "the checks still fail", Step: flow.StepChecks, Round: 1,
	}
	if err := d.Save(st); err != nil {
		t.Fatal(err)
	}
	if err := d.Event(harness.Event{Time: time.Now(), Kind: flow.KindStopped, Text: "the checks still fail"}); err != nil {
		t.Fatal(err)
	}
	return d, st
}

// On a terminal, status colors by one rule, and changes no character of
// what it shows: every key is dim, every value plain, and only what needs a
// person (or says all is well) is colored.
func TestStatusColorsByOneRule(t *testing.T) {
	d, st := statusRun(t)
	var plain, painted strings.Builder
	showRun(&plain, d, st, console.Plain)
	showRun(&painted, d, st, console.ANSI)
	if got := sgr.ReplaceAllString(painted.String(), ""); got != plain.String() {
		t.Errorf("colored, the text changed:\n%s\nwant\n%s", got, plain.String())
	}
	var got []string
	for _, m := range regexp.MustCompile("\x1b\\[([0-9;]*)m(.*?)\x1b\\[0m").FindAllStringSubmatch(painted.String(), -1) {
		got = append(got, m[1]+" "+m[2])
	}
	want := []string{"2 run", "2 status", "33 stopped", "2 loop", "33 -", "2 issue", "2 pr", "2 worktree", "2 step", "2 lead", "2 reviewer", "2 prompts", "2 limits", "2 last",
		"33 No loop is running: kingpin resume --run " + st.ID + " goes on.",
		"2 Open a session only while that role has no turn running: two processes would write to one session."}
	if !slices.Equal(got, want) {
		t.Errorf("painted:\n%q\nwant:\n%q", got, want)
	}

	plain.Reset()
	painted.Reset()
	listRuns(&plain, console.Plain)
	listRuns(&painted, console.ANSI)
	if got := sgr.ReplaceAllString(painted.String(), ""); got != plain.String() || !strings.Contains(painted.String(), console.ANSI("stopped", console.StyleYellow)) {
		t.Errorf("the list, colored:\n%q\nplain:\n%q", painted.String(), plain.String())
	}
	st.Status, st.Ready = run.Ended, true
	if err := d.Save(st); err != nil {
		t.Fatal(err)
	}
	painted.Reset()
	listRuns(&painted, console.ANSI)
	for _, want := range []string{console.ANSI(st.ID, console.StyleDim), console.ANSI("ended", console.StyleGreen)} {
		if !strings.Contains(painted.String(), want) {
			t.Errorf("an ended run's row lacks %q:\n%q", want, painted.String())
		}
	}
}
