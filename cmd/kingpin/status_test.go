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

// status names review-during-checks among the limits of a run that has it on.
func TestStatusShowsReviewDuringChecks(t *testing.T) {
	for _, on := range []bool{true, false} {
		d, st := statusRun(t)
		st.Limits.ReviewDuringChecks = &on
		var out strings.Builder
		showRun(&out, d, st, console.Plain, 0)
		if got := strings.Contains(out.String(), "checks-wait 30m0s, review-during-checks\n"); got != on {
			t.Errorf("review_during_checks %v: status names it: %v\n%s", on, got, out.String())
		}
	}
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

// In a branch run, status names the branch on origin and the description
// file once it exists, in place of the PR's URL.
func TestStatusBranchRunRows(t *testing.T) {
	d, st := statusRun(t)
	st.PR = nil
	st.Publish = run.PublishBranch
	st.Branch = "kingpin/123-fix-login"
	st.Origin = "ssh://git@example.org/r.git"
	var out strings.Builder
	showRun(&out, d, st, console.Plain, 0)
	got := out.String()
	want := "none: the run publishes kingpin/123-fix-login to origin (ssh://git@example.org/r.git)"
	if !strings.Contains(got, want) {
		t.Errorf("status lacks %q:\n%s", want, got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "description") {
			t.Errorf("status shows a description row before description.md exists: %q", line)
		}
	}
	path := d.File(run.DescriptionFile)
	if err := d.WriteFile(run.DescriptionFile, []byte("Description body.")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	showRun(&out, d, st, console.Plain, 0)
	found := false
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "description") && strings.Contains(line, path) {
			found = true
		}
	}
	if !found {
		t.Errorf("status lacks a description row naming %s:\n%s", path, out.String())
	}
	// With no origin recorded, the pr row leaves the parentheses out.
	st.Origin = ""
	out.Reset()
	showRun(&out, d, st, console.Plain, 0)
	if want := "none: the run publishes kingpin/123-fix-login to origin"; !strings.Contains(out.String(), want) || strings.Contains(out.String(), want+" (") {
		t.Errorf("status without an origin:\n%s", out.String())
	}
}

// In a local run, status names the branch as local with no remote.
func TestStatusLocalRunRows(t *testing.T) {
	d, st := statusRun(t)
	st.PR = nil
	st.Publish = run.PublishLocal
	st.Branch = "kingpin/123-fix-login"
	st.Origin = ""
	var out strings.Builder
	showRun(&out, d, st, console.Plain, 0)
	got := out.String()
	if want := "none: kingpin/123-fix-login (local), with no remote"; !strings.Contains(got, want) {
		t.Errorf("status lacks %q:\n%s", want, got)
	}
	if strings.Contains(got, "origin") {
		t.Errorf("a local run's status names origin:\n%s", got)
	}
}

func TestStatusNamesABranchReviewsTitle(t *testing.T) {
	d, st := statusRun(t)
	st.PR = nil
	st.Kind = run.KindReview
	st.Publish = run.PublishLocal
	st.Branch = "kingpin/x"
	st.Origin = ""
	st.Title = "Make login work"
	var out strings.Builder
	showRun(&out, d, st, console.Plain, 0)
	found := false
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "title") && strings.Contains(line, "Make login work") {
			found = true
		}
	}
	if !found {
		t.Errorf("status lacks a title row naming Make login work:\n%s", out.String())
	}
	st.Title = ""
	out.Reset()
	showRun(&out, d, st, console.Plain, 0)
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "title") {
			t.Errorf("status has a title row with no title: %q:\n%s", line, out.String())
		}
	}
}

func TestStatusShowsTheChecks(t *testing.T) {
	const base = "abcdef1234567890abcdef1234567890abcdef12"
	for _, c := range []struct {
		name string
		lc   *run.LocalChecks
		want string
	}{
		{"nil", nil, ""},
		{"names", &run.LocalChecks{Ref: "origin/main", Base: base, Found: true, Names: []string{"test", "lint"}},
			"test, lint (.kingpin.yaml on origin/main at abcdef1234)"},
		{"no checks", &run.LocalChecks{Ref: "origin/main", Base: base, Found: true},
			"none: .kingpin.yaml on origin/main at abcdef1234 has no checks"},
		{"no file", &run.LocalChecks{Ref: "refs/heads/main", Base: base},
			"none: refs/heads/main at abcdef1234 has no .kingpin.yaml"},
		{"error", &run.LocalChecks{Ref: "origin/main", Base: base, Found: true, Error: "the error"},
			"the error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, st := statusRun(t)
			st.LocalChecks = c.lc
			var out strings.Builder
			showRun(&out, d, st, console.Plain, 0)
			if c.want == "" {
				if regexp.MustCompile(`(?m)^checks`).MatchString(out.String()) {
					t.Errorf("status has a checks row:\n%s", out.String())
				}
				return
			}
			re := regexp.MustCompile(`(?m)^checks +` + regexp.QuoteMeta(c.want) + `$`)
			if !re.MatchString(out.String()) {
				t.Errorf("status lacks the checks row %q:\n%s", c.want, out.String())
			}
		})
	}
}

func TestShortSHA(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"abc1234", "abc1234"},
		{"0123456789", "0123456789"},
		{"abcdef1234567890abcdef1234567890abcdef12", "abcdef1234"},
	} {
		if got := shortSHA(c.in); got != c.want {
			t.Errorf("shortSHA(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
