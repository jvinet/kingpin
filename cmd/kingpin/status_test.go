package main

import (
	"regexp"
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
		{run.State{Status: run.Running}, 42, console.StyleStep},
		{run.State{Status: run.Running}, -1, console.StyleStep},
		{run.State{Status: run.Running}, 0, console.StyleYellow}, // its loop died
		{run.State{Status: run.Waiting}, 42, console.StyleAsk},
		{run.State{Status: run.Waiting}, 0, console.StyleAsk},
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

// On a terminal, status colors what a person acts on, and changes no
// character of what it shows.
func TestStatusIsColored(t *testing.T) {
	d, st := statusRun(t)
	var plain, painted strings.Builder
	showRun(&plain, d, st, console.Plain)
	showRun(&painted, d, st, console.ANSI)
	if plain.String() == painted.String() {
		t.Fatal("nothing is colored")
	}
	if got := sgr.ReplaceAllString(painted.String(), ""); got != plain.String() {
		t.Errorf("colored, the text changed:\n%s\nwant\n%s", got, plain.String())
	}
	for _, want := range []string{
		console.ANSI("stopped", console.StyleYellow) + ": the checks still fail",
		console.ANSI("lead", console.StyleCyan),
		console.ANSI("reviewer", console.StyleYellow),
		console.ANSI("https://github.com/o/r/pull/7", console.StyleBlue),
		console.ANSI("No loop is running: kingpin resume --run "+st.ID+" goes on.", console.StyleYellow),
		console.ANSI("STOP", console.StyleAlarm), // the last event, as watch colors it
	} {
		if !strings.Contains(painted.String(), want) {
			t.Errorf("no %q in\n%s", want, painted.String())
		}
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
