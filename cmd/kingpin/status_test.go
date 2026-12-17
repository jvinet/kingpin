package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"

	"github.com/jvinet/kingpin/internal/colleagues"
	"github.com/jvinet/kingpin/internal/console"
	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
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

// Given a width, the grid wraps a row's last cell under itself: at a space,
// dropping the spaces it breaks at, and cutting a word longer than a line.
func TestGridWrapsTheLastCellInItsColumn(t *testing.T) {
	g := &grid{paint: console.Plain, width: 31}
	g.row(g.cell("issue", console.StyleNone), g.cell("Retry adds the backoff,  cap first, with its rules", console.StyleNone))
	g.row(g.cell("pr", console.StyleNone), g.cell("https://github.com/acme-corp/payments/pull/1419", console.StyleNone))
	g.row(g.cell("lead", console.StyleNone), g.cell("short", console.StyleNone))
	var got strings.Builder
	g.write(&got)
	want := `issue  Retry adds the backoff,
       cap first, with its
       rules
pr     https://github.com/acme-
       corp/payments/pull/1419
lead   short
`
	if got.String() != want {
		t.Errorf("got\n%s\nwant\n%s", got.String(), want)
	}

	// With too little room left for the values, the terminal wraps them.
	g.width = len("issue  ") + minWrap - 1
	got.Reset()
	g.write(&got)
	if !strings.Contains(got.String(), "issue  Retry adds the backoff,  cap first, with its rules\n") {
		t.Errorf("wrapped to less than %d runes:\n%s", minWrap, got.String())
	}
}

// A command wraps between its words, never inside one, and each of its
// lines but the last ends in " \", so that the lines, pasted into a shell,
// are the same command, with the same words.
func TestGridWrapsACommandSoItStillPastes(t *testing.T) {
	words := []string{"cd", shellQuote("/work/the repo-123"), "&&", "claude", "--resume", "ca511f56-0ec9-4e06-be98", "--model", "opus", "--effort", "xhigh", "# round 1's review"}
	unwrapped := strings.Join(words, " ")
	const key = "lead session  "
	for width := len(key) + minWrap; width <= len(key)+len(unwrapped); width++ {
		g := &grid{paint: console.Plain, width: width}
		g.row(g.cell("lead session", console.StyleNone), g.command(words...))
		var out strings.Builder
		g.write(&out)
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if width < len(key)+len(unwrapped) && len(lines) == 1 {
			t.Fatalf("width %d: not wrapped: %q", width, out.String())
		}
		for i, l := range lines {
			if i > 0 && !strings.HasPrefix(l, strings.Repeat(" ", len(key))) {
				t.Errorf("width %d: line %d is not in the values' column: %q", width, i, l)
			}
			body, cont := strings.CutSuffix(l[len(key):], " \\")
			if cont == (i == len(lines)-1) {
				t.Errorf("width %d: line %d of %d ends with a backslash %v: %q", width, i, len(lines), cont, l)
			}
			// A line is longer than the width only when one word is.
			if utf8.RuneCountInString(l) > width && !slices.Contains(words, body) {
				t.Errorf("width %d: line %d is %d long: %q", width, i, utf8.RuneCountInString(l), l)
			}
		}
		value := strings.TrimPrefix(out.String(), key)
		if got, want := shellWords(t, value), shellWords(t, unwrapped); !slices.EqualFunc(got, want, slices.Equal) {
			t.Errorf("width %d: pasted, it runs %q, want %q:\n%s", width, got, want, out.String())
		}
	}
}

// shellWords is each simple command of a shell script, as the words it runs
// with, its quotes removed.
func shellWords(t *testing.T, src string) [][]string {
	t.Helper()
	f, err := syntax.NewParser().Parse(strings.NewReader(src), "")
	if err != nil {
		t.Fatalf("%v: %q", err, src)
	}
	var cmds [][]string
	syntax.Walk(f, func(n syntax.Node) bool {
		if c, ok := n.(*syntax.CallExpr); ok {
			var args []string
			for _, w := range c.Args {
				a, err := expand.Literal(nil, w)
				if err != nil {
					t.Fatal(err)
				}
				args = append(args, a)
			}
			cmds = append(cmds, args)
		}
		return true
	})
	return cmds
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
		ID: d.ID, Code: "K7QX", Kind: run.KindShip, Created: time.Now(),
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

// lastEvent grows its tail until it holds the whole last event, even when a
// colleagues event holds 300 KB of comments.
func TestLastEventReadsHoweverLong(t *testing.T) {
	d, err := run.Create(t.TempDir(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Event(harness.Event{Time: time.Now(), Kind: harness.KindText, Text: "earlier"}); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 300*1024)
	if err := d.Event(harness.Event{Time: time.Now(), Kind: harness.KindText, Text: long}); err != nil {
		t.Fatal(err)
	}
	e, ok := lastEvent(d)
	if !ok || e.Text != long {
		t.Errorf("lastEvent = %q, %v; want the 300 KB event", e.Text[:min(len(e.Text), 40)], ok)
	}
}

// A file with no whole event returns false rather than reading forever.
func TestLastEventWithNoWholeEvent(t *testing.T) {
	d, err := run.Create(t.TempDir(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.WriteFile("events.jsonl", []byte(`{"kind":"text","text":"cut`)); err != nil {
		t.Fatal(err)
	}
	if e, ok := lastEvent(d); ok || e.Kind != "" {
		t.Errorf("lastEvent = %+v, %v; want false", e, ok)
	}
}

// The last row shows only the first line of a colleagues event.
func TestStatusLastRowShowsFirstLineOfColleagues(t *testing.T) {
	d, st := statusRun(t)
	e := harness.Event{Time: time.Now(), Kind: flow.KindColleagues,
		Text: "2 unanswered: C1 bob internal/x.go:336, C2 ann's comment; carol requests changes\n\nC1 bob internal/x.go:336\nhttps://github.com/o/r/pull/7#discussion_r1\n\nplease look at this"}
	if err := d.Event(e); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	showRun(&out, d, st, console.Plain, 0)
	var row string
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(l, "last ") {
			row = l
		}
	}
	if !strings.Contains(row, "2 unanswered: C1 bob internal/x.go:336, C2 ann's comment; carol requests changes") ||
		strings.Contains(row, "please look at this") || strings.Contains(row, "https://") {
		t.Errorf("last row = %q", row)
	}
}

// On a terminal, status colors by one rule, and changes no character of
// what it shows: every key is dim, every value plain, and only what needs a
// person (or says all is well) is colored.
func TestStatusColorsByOneRule(t *testing.T) {
	d, st := statusRun(t)
	var plain, painted strings.Builder
	showRun(&plain, d, st, console.Plain, 0)
	showRun(&painted, d, st, console.ANSI, 0)
	if got := sgr.ReplaceAllString(painted.String(), ""); got != plain.String() {
		t.Errorf("colored, the text changed:\n%s\nwant\n%s", got, plain.String())
	}
	var got []string
	for _, m := range regexp.MustCompile("\x1b\\[([0-9;]*)m(.*?)\x1b\\[0m").FindAllStringSubmatch(painted.String(), -1) {
		got = append(got, m[1]+" "+m[2])
	}
	want := []string{"2 run", "2 id", "2 status", "33 stopped", "2 loop", "33 -", "2 issue", "2 pr", "2 worktree", "2 step", "2 lead", "2 reviewer", "2 prompts", "2 limits", "2 last",
		"33 No loop is running: kingpin resume --run K7QX goes on.",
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
	for _, want := range []string{console.ANSI("K7QX", console.StyleDim), console.ANSI(st.ID, console.StyleDim), console.ANSI("ended", console.StyleGreen)} {
		if !strings.Contains(painted.String(), want) {
			t.Errorf("an ended run's row lacks %q:\n%q", want, painted.String())
		}
	}
}

// status names a run by its code, and gives its ID on a row of its own; a run
// made before codes is named by its ID, which --run takes as it is.
func TestStatusNamesTheRunByItsCode(t *testing.T) {
	d, st := statusRun(t)
	var out strings.Builder
	showRun(&out, d, st, console.Plain, 0)
	for _, want := range []string{"run       K7QX (ship)\n", "id        123-fix-login\n", "kingpin resume --run K7QX goes on."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
	st.Code = ""
	out.Reset()
	showRun(&out, d, st, console.Plain, 0)
	if !strings.Contains(out.String(), "run       123-fix-login (ship)\n") || strings.Contains(out.String(), "\nid ") ||
		!strings.Contains(out.String(), "kingpin resume --run 123-fix-login goes on.") {
		t.Errorf("a run with no code:\n%s", out.String())
	}
}

// status lists the run's full_reviews limit among its limits.
func TestStatusShowsFullReviews(t *testing.T) {
	d, st := statusRun(t)
	var out strings.Builder
	showRun(&out, d, st, console.Plain, 0)
	want := "max-rounds 3, block-on med, full-reviews 2, max-check-fixes 2, max-tasks 20, checks-settle 1m0s, checks-wait 30m0s"
	if !strings.Contains(out.String(), want) {
		t.Errorf("status lacks %q:\n%s", want, out.String())
	}
}

// status shows a colleagues row right after pr: never read, nothing
// unanswered, something outstanding in yellow, or the load error.
func TestStatusColleaguesRow(t *testing.T) {
	when := time.Now().Add(-5 * time.Minute)
	open := colleagues.Record{
		At: when,
		Items: []colleagues.Item{
			{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: true},
			{ID: "C3", Kind: colleagues.KindReview, Author: "bob", Unanswered: true},
		},
		Requests: []colleagues.Request{{Author: "carol", URL: "u"}},
	}
	cases := []struct {
		name   string
		save   *colleagues.Record
		raw    []byte
		want   string
		yellow bool
	}{
		{name: "never read", save: &colleagues.Record{}},
		{name: "nothing outstanding", save: &colleagues.Record{At: when}, want: "nothing unanswered, read 5m ago"},
		{name: "outstanding", save: &open, want: "2 unanswered \u00b7 1 requests changes, read 5m ago", yellow: true},
		{name: "does not load", raw: []byte("not json"), want: "unknown: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, st := statusRun(t)
			if c.raw != nil {
				if err := d.WriteFile("colleagues.json", c.raw); err != nil {
					t.Fatal(err)
				}
			} else if c.save != nil {
				if err := c.save.Save(d); err != nil {
					t.Fatal(err)
				}
			}
			var plain, painted strings.Builder
			showRun(&plain, d, st, console.Plain, 0)
			showRun(&painted, d, st, console.ANSI, 0)
			if sgr.ReplaceAllString(painted.String(), "") != plain.String() {
				t.Errorf("colored, the text changed:\n%s\nwant\n%s", painted.String(), plain.String())
			}
			var row string
			prAt, rowAt, worktreeAt := -1, -1, -1
			for i, l := range strings.Split(plain.String(), "\n") {
				switch {
				case strings.HasPrefix(l, "pr "):
					prAt = i
				case strings.HasPrefix(l, "colleagues "):
					row, rowAt = l, i
				case strings.HasPrefix(l, "worktree "):
					worktreeAt = i
				}
			}
			if c.want == "" && c.name == "never read" {
				if row != "" {
					t.Errorf("never read still shows %q", row)
				}
				return
			}
			if row == "" {
				t.Fatalf("no colleagues row:\n%s", plain.String())
			}
			if prAt < 0 || rowAt != prAt+1 || worktreeAt != rowAt+1 {
				t.Errorf("colleagues row is not right after pr: pr %d, colleagues %d, worktree %d\n%s", prAt, rowAt, worktreeAt, plain.String())
			}
			value := strings.TrimPrefix(row, "colleagues  ")
			if c.name == "does not load" {
				if !strings.HasPrefix(row, "colleagues  unknown: ") || !strings.Contains(row, "colleagues.json") {
					t.Errorf("does-not-load row = %q", row)
				}
			} else if row != "colleagues  "+c.want {
				t.Errorf("row = %q, want %q", row, "colleagues  "+c.want)
			}
			if c.yellow {
				if !strings.Contains(painted.String(), console.ANSI(value, console.StyleYellow)) {
					t.Errorf("outstanding value is not painted whole in yellow: %q", painted.String())
				}
			} else {
				if strings.Contains(painted.String(), console.ANSI(value, console.StyleYellow)) {
					t.Errorf("plain row was painted yellow: %q", painted.String())
				}
				if !strings.Contains(painted.String(), value) {
					t.Errorf("plain value %q is not unpainted in %q", value, painted.String())
				}
			}
		})
	}
}

func TestColleaguesLine(t *testing.T) {
	when := time.Now().Add(-5 * time.Minute)
	outstanding := colleagues.Record{
		At: when,
		Items: []colleagues.Item{
			{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: true},
			{ID: "C3", Kind: colleagues.KindReview, Author: "bob", Unanswered: true},
		},
		Requests: []colleagues.Request{{Author: "carol", URL: "u"}},
	}
	t.Run("outstanding", func(t *testing.T) {
		d, st := statusRun(t)
		if err := outstanding.Save(d); err != nil {
			t.Fatal(err)
		}
		want := "2 comments from colleagues are unanswered, and carol's review requests changes (read 5m ago): " + st.PR.URL
		if got := colleaguesLine(d, st); got != want {
			t.Errorf("colleaguesLine = %q, want %q", got, want)
		}
	})
	t.Run("nothing outstanding", func(t *testing.T) {
		d, st := statusRun(t)
		rec := colleagues.Record{At: when}
		if err := rec.Save(d); err != nil {
			t.Fatal(err)
		}
		if got := colleaguesLine(d, st); got != "" {
			t.Errorf("colleaguesLine = %q, want empty", got)
		}
	})
	t.Run("never read", func(t *testing.T) {
		d, st := statusRun(t)
		if got := colleaguesLine(d, st); got != "" {
			t.Errorf("colleaguesLine = %q, want empty", got)
		}
	})
	t.Run("does not parse", func(t *testing.T) {
		d, st := statusRun(t)
		// Decodes At and Items, then fails on ids: the error must still make
		// colleaguesLine silent.
		raw := []byte(`{"at":"2026-12-16T12:00:00Z","items":[{"id":"C1","kind":"comment","unanswered":true}],"ids":"wrong"}`)
		if err := d.WriteFile("colleagues.json", raw); err != nil {
			t.Fatal(err)
		}
		if got := colleaguesLine(d, st); got != "" {
			t.Errorf("colleaguesLine = %q, want empty", got)
		}
	})
	t.Run("run with no PR", func(t *testing.T) {
		d, st := statusRun(t)
		st.PR = nil
		if err := outstanding.Save(d); err != nil {
			t.Fatal(err)
		}
		if got := colleaguesLine(d, st); got != "" {
			t.Errorf("colleaguesLine = %q, want empty", got)
		}
	})
}

// The list puts the newest run first, by when each run was created and not
// by its ID, and gives each one's code: "-" for a run made before codes.
func TestStatusListsTheNewestRunFirst(t *testing.T) {
	t.Setenv("KINGPIN_STATE_DIR", t.TempDir())
	t0 := time.Now().Add(-time.Hour)
	for i, r := range []struct{ id, code string }{
		{"payments-webhook-retry-20261208-105003", "AAAA"},
		{"payments-1424-mapping-20261208-155037", ""},
		{"payments-999-backoff-20261208-182926", "CCCC"},
	} {
		d, err := run.Create(run.Root(), r.id)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Save(&run.State{ID: r.id, Code: r.code, Kind: run.KindShip, Created: t0.Add(time.Duration(i) * time.Minute),
			Status: run.Ended, Step: flow.StepReview}); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	listRuns(&out, console.Plain)
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		f := strings.Fields(l)
		got = append(got, f[0]+" "+f[1])
	}
	want := []string{"CODE RUN", "CCCC payments-999-backoff-20261208-182926", "- payments-1424-mapping-20261208-155037", "AAAA payments-webhook-retry-20261208-105003"}
	if !slices.Equal(got, want) {
		t.Errorf("the list:\n%s\nwant (code, run):\n%s", out.String(), strings.Join(want, "\n"))
	}
}

// A last line that parses as JSON but has no event kind is skipped, and the
// event before it is returned.
func TestLastEventSkipsAnEventWithNoKind(t *testing.T) {
	d, err := run.Create(t.TempDir(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Event(harness.Event{Time: time.Now(), Kind: harness.KindText, Text: "ok"}); err != nil {
		t.Fatal(err)
	}
	b, err := d.ReadFile("events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.WriteFile("events.jsonl", append(b, []byte("{}\n")...)); err != nil {
		t.Fatal(err)
	}
	e, ok := lastEvent(d)
	if !ok || e.Kind != harness.KindText || e.Text != "ok" {
		t.Errorf("lastEvent = %+v, %v, want the earlier text event", e, ok)
	}
}
