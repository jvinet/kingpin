package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/blairham/tuikit/chrome"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/colleagues"
	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
)

// Whatever is open, the screen is exactly the terminal's size: a row too
// many scrolls the frame's top off, and a row too wide wraps.
func TestTheScreenIsTheTerminalsSize(t *testing.T) {
	f := newFixture(t).shipRun()
	// A long row that a tool call follows, whose count stays in view when
	// the tool calls are hidden, and a long last row, which "text" opens.
	f.log(harness.Event{Kind: harness.KindText, Turn: 7, Role: profile.Reviewer, Text: strings.Repeat("a long call, ", 40)})
	f.log(harness.Event{Kind: harness.KindToolCall, Turn: 7, Role: profile.Reviewer, Tool: "bash", Text: "gh pr diff"})
	f.log(harness.Event{Kind: harness.KindText, Turn: 7, Role: profile.Reviewer, Text: strings.Repeat("a long line, ", 40)})
	// Figures wider than the usage panel's columns are made for.
	f.st.Usage = map[string]harness.Usage{
		profile.Lead:     {CacheReadTokens: 12_345_678_901, OutputTokens: 999_999_999, CostUSD: 123_456.78},
		profile.Reviewer: {CacheReadTokens: 999_900_000, OutputTokens: 999_900, CostUSD: 9999.99},
	}
	f.save()
	colleaguesFx := newFixture(t).shipRun()
	rec := colleagues.Record{At: t0}
	for i := 0; i < 123; i++ {
		author, place := "bob", "a.go:1"
		if i%3 == 0 {
			author = "山田"
		}
		if i%2 == 0 {
			place = strings.Repeat("internal/some/long/path/", 3) + fmt.Sprintf("file%d.go:%d", i, i+1)
		}
		kind := colleagues.KindComment
		switch i % 4 {
		case 0:
			kind = colleagues.KindThread
		case 1:
			kind = colleagues.KindReview
		}
		rec.Items = append(rec.Items, colleagues.Item{
			ID: fmt.Sprintf("C%d", i+1), Kind: kind, Author: author, Place: place,
			URL:  fmt.Sprintf("https://github.com/o/r/pull/9#discussion_%d", i+1),
			Text: fmt.Sprintf("comment text %d", i+1), Unanswered: true,
		})
	}
	for i := 0; i < 12; i++ {
		rec.Requests = append(rec.Requests, colleagues.Request{
			Author: fmt.Sprintf("山田%d", i), URL: fmt.Sprintf("https://github.com/o/r/pull/9#pullrequestreview-%d", i+1),
		})
	}
	saveColleagues(t, colleaguesFx, rec)
	colleaguesFx.log(harness.Event{Kind: flow.KindColleagues, Text: rec.Text()})
	wideFx := newFixture(t).shipRun()
	wideFx.log(harness.Event{Kind: flow.KindWarning, Text: strings.Repeat("ok ✅ 山田 1\ufe0f\u20e3 ", 100)})
	mergeFx := newFixture(t).shipRun().lowFindings()
	saveColleagues(t, mergeFx, mergeLongListRecord())
	states := map[string]func(a *App){
		"panes":           func(*App) {},
		"colleagues":      func(*App) {},
		"colleagues/text": func(a *App) { press(a, "tab", "enter") },
		"wide/text":       func(a *App) { press(a, "tab", "enter") },
		"merge": func(a *App) {
			a.opts.Merge = func() (string, error) { return "", nil }
			a.opts.Colleagues = func() (colleagues.Record, error) { return mergeLongListRecord(), nil }
			a.Update(loopDoneMsg{})
			press(a, ":")
			typeIn(a, "merge")
			if cmd := update(a, keyMsg("enter")); cmd != nil {
				update(a, cmd())
			}
		},
		"nousage":     func(a *App) { press(a, "u") },
		"notimeline":  func(a *App) { press(a, "z") },
		"notl/end":    func(a *App) { press(a, "z", "$") },
		"notl/wrap":   func(a *App) { press(a, "z", "w") },
		"notl/tools":  func(a *App) { press(a, "z", "t", "$") },
		"log":         func(a *App) { press(a, "tab", "w") },
		"scrolled":    func(a *App) { press(a, "tab", "$") },
		"tools":       func(a *App) { press(a, "tab", "t") },
		"tools/wrap":  func(a *App) { press(a, "tab", "t", "w") },
		"tools/end":   func(a *App) { press(a, "tab", "t", "$") },
		"help":        func(a *App) { press(a, "?") },
		"text":        func(a *App) { press(a, "tab", "enter") },
		"search":      func(a *App) { press(a, "tab", "enter", "/", "a") },
		"command":     func(a *App) { press(a, ":", "r") },
		"filter":      func(a *App) { press(a, "/", "x") },
		"typing":      func(a *App) { press(a, "i"); typeIn(a, strings.Repeat("y", 300)) },
		"flash":       func(a *App) { a.say(chrome.LevelWarn, false, "%s", strings.Repeat("a long flash ", 30)) },
		"modal":       func(a *App) { press(a, ":"); typeIn(a, "cancel"); press(a, "enter") },
		"noheader":    func(a *App) { press(a, "ctrl+e", "ctrl+g") },
		"questions":   func(a *App) { press(a, "tab", "k", "enter") },
		"answers":     func(a *App) { press(a, "tab", "enter") },
		"page":        func(a *App) { press(a, "i") },
		"page/chosen": func(a *App) { press(a, "i", "down") },
		"page/typed":  func(a *App) { press(a, "i"); typeIn(a, strings.Repeat("y", 300)) },
		"page/read":   func(a *App) { press(a, "i", "esc") },
		"page/review": func(a *App) { press(a, "i", "enter", "enter") },
	}
	// The states that open on another run than f's: a question set's text
	// needs a run whose lead asked, after a long reply, and the question
	// page one that waits on the answers.
	reply := strings.Repeat("a long reply, ", 60)
	answered := newFixture(t).askingAfter(reply).answered(run.Answer{Answer: "b"}, run.Answer{Answer: strings.Repeat("in my own words, ", 30)})
	on := map[string]*fixture{"questions": answered, "answers": answered, "colleagues": colleaguesFx, "colleagues/text": colleaguesFx, "wide/text": wideFx, "merge": mergeFx}
	asking := newFixture(t).askingAfter(reply)
	for name := range states {
		if strings.HasPrefix(name, "page") {
			on[name] = asking
		}
	}
	sizes := [][2]int{{64, 30}, {80, 24}, {100, 30}, {120, 40}, {200, 60}, {300, 25}, {40, 10}, {64, 12}, {1, 1}}
	for name, open := range states {
		fx := f
		if o, ok := on[name]; ok {
			fx = o
		}
		for _, size := range sizes {
			w, h := size[0], size[1]
			t.Run(fmt.Sprintf("%s/%dx%d", name, w, h), func(t *testing.T) {
				t.Parallel() // each reads the run, and none writes to it
				// Opened on one terminal, then resized: what is open has
				// to fit the new size, not only the one it was drawn for.
				a := fx.app(true, 120, 40)
				open(a)
				a.Update(tea.WindowSizeMsg{Width: w, Height: h})
				lines := strings.Split(a.View().Content, "\n")
				if len(lines) != h {
					t.Errorf("%d rows, want %d:\n%s", len(lines), h, ansi.Strip(a.View().Content))
				}
				for i, l := range lines {
					if got := ansi.StringWidth(l); got != w {
						t.Errorf("row %d is %d cells, want %d: %q", i, got, w, ansi.Strip(l))
					}
				}
			})
		}
	}
}

// z hides the timeline, and the events take the whole width; the events
// have the keys while it is hidden, and [ and ] still choose what they
// show. z, or :timeline, shows it again, as it was.
func TestZHidesTheTimeline(t *testing.T) {
	f := newFixture(t).shipRun()
	a := f.app(true, 100, 30)
	// The row the panes' frames start on, and how many frames start on it.
	frames := func() (string, int) {
		t.Helper()
		for _, r := range screen(a) {
			if strings.Contains(r, "events[") {
				return r, strings.Count(r, "╭")
			}
		}
		t.Fatalf("no events pane:\n%s", strings.Join(screen(a), "\n"))
		return "", 0
	}
	if row, n := frames(); n != 2 || !strings.Contains(row, "timeline") {
		t.Fatalf("before z: %d frames on %q", n, row)
	}
	narrow := a.log.width
	navTop := a.nav.top
	press(a, "z")
	if row, n := frames(); n != 1 || strings.Contains(row, "timeline") || !strings.HasPrefix(row, "╭") {
		t.Errorf("z: %d frames on %q", n, row)
	}
	if a.log.width != a.width-2 || a.log.width != narrow+a.navWidth() {
		t.Errorf("z: the events are %d cells wide, from %d, on %d", a.log.width, narrow, a.width)
	}
	if a.focus != focusLog {
		t.Error("z: the hidden timeline has the keys")
	}
	if !strings.Contains(strings.Join(screen(a)[:6], "\n"), "<z>      Show timeline") {
		t.Errorf("z: the header does not offer to show it:\n%s", strings.Join(screen(a)[:6], "\n"))
	}
	// tab has no other pane to go to.
	press(a, "tab")
	if a.focus != focusLog || !strings.Contains(a.flash, "z shows it again") {
		t.Errorf("tab: focus %d, flash %q", a.focus, a.flash)
	}
	// j moves in the events, not in the hidden timeline.
	on, cursor := a.nav.item().id, a.log.cursor
	press(a, "k")
	if a.nav.item().id != on || a.log.cursor != cursor-1 {
		t.Errorf("k: the timeline is on %s, from %s; the events' cursor on %d, from %d", a.nav.item().id, on, a.log.cursor, cursor)
	}
	// ] still chooses a turn, and the events' title names it.
	press(a, "]")
	if row, _ := frames(); a.nav.item().id != "t1" || !strings.Contains(row, "turn 1 · lead") {
		t.Errorf("]: on %s, the title %q", a.nav.item().id, row)
	}
	// u says where the usage it shows is.
	press(a, "u", "u")
	if !strings.Contains(a.flash, "which z shows") {
		t.Errorf("u twice: %q", a.flash)
	}
	if msg := colon(a, "timeline"); msg != "" {
		t.Fatalf(":timeline: %q", msg)
	}
	if row, n := frames(); n != 2 || !strings.Contains(row, "timeline") || a.log.width != narrow {
		t.Errorf(":timeline: %d frames on %q, the events %d cells wide", n, row, a.log.width)
	}
	if a.focus != focusLog || a.nav.item().id != "t1" || a.nav.top != navTop {
		t.Errorf(":timeline: focus %d, on %s, its top %d from %d", a.focus, a.nav.item().id, a.nav.top, navTop)
	}
	press(a, "tab")
	if a.focus != focusNav {
		t.Error("tab, with the timeline shown again")
	}
}

// On a terminal too small for the frame, the screen says so, and how big a
// terminal kingpin needs; ctrl-e and ctrl-g make room, and Ctrl-C still
// works.
func TestATerminalTooSmall(t *testing.T) {
	f := newFixture(t).running()
	a := f.app(true, 80, 14)
	text := strings.Join(screen(a), "\n")
	if !strings.Contains(text, "terminal too small") || !strings.Contains(text, "80x14, kingpin needs 64x") {
		t.Fatalf("screen:\n%s", text)
	}
	press(a, "ctrl+e")
	if text := strings.Join(screen(a), "\n"); strings.Contains(text, "terminal too small") {
		t.Errorf("without the header, 80x14 is still too small:\n%s", text)
	}
	b := f.app(true, 80, 14)
	press(b, "ctrl+c")
	if ms := f.inbox(); len(ms) != 1 {
		t.Errorf("Ctrl-C on a small terminal: inbox %v", ms)
	}
}

// The header says where the run stands and what it has cost, and the PR's
// row what its last review found.
func TestTheHeader(t *testing.T) {
	f := newFixture(t).shipRun()
	f.st.Usage = map[string]harness.Usage{profile.Lead: {CostUSD: 1.25}, profile.Reviewer: {CostUSD: 0.5}}
	f.save()
	a := f.app(true, 160, 40)
	head := strings.Join(screen(a)[:6], "\n")
	for _, want := range []string{
		"Run:      K7QX (ship) · 123-fix-login",
		"PR:       #9, for issue #123 · round 2: ready-to-merge, 0 blocking",
		"Roles:    lead=opus sidekick=deepseek reviewer=opus",
		"Limits:   rounds 3 · block-on med · tasks 20 · default prompts",
		"Now:      ended: ready to merge: https://github.com/o/r/pull/9",
		"Cost:     $1.75",
	} {
		if !strings.Contains(head, want) {
			t.Errorf("the header lacks %q:\n%s", want, head)
		}
	}
	// The cost has a row of its own, and a ready verdict is green.
	lines := a.sizeHeader()
	if got := ansi.Strip(lines[5]); got != "Cost:     $1.75" {
		t.Errorf("the cost's row: %q", got)
	}
	if !strings.Contains(lines[1], sgrFg(colorGreen)) {
		t.Errorf("the verdict is not green: %q", lines[1])
	}
	// So 80 columns, which cut the longer rows, still show it.
	if head := strings.Join(screen(f.app(true, 80, 24))[:6], "\n"); !strings.Contains(head, "Cost:     $1.75") {
		t.Errorf("at 80 columns, the header does not show the cost:\n%s", head)
	}
	// A run made before codes is named by its ID.
	f.st.Code = ""
	f.save()
	if head := strings.Join(screen(f.app(true, 160, 40))[:6], "\n"); !strings.Contains(head, "Run:      123-fix-login (ship)") || strings.Contains(head, "(ship) ·") {
		t.Errorf("a run with no code:\n%s", head)
	}
	// A run that asks says so, and a running turn says what it is for.
	g := newFixture(t).asking()
	if head := strings.Join(screen(g.app(true, 160, 40))[:6], "\n"); !strings.Contains(head, "Now:      waits on your answers to questions 1 and 2") {
		t.Errorf("asking:\n%s", head)
	}
	r := newFixture(t).running()
	if head := strings.Join(screen(r.app(true, 160, 40))[:6], "\n"); !strings.Contains(head, "Now:      turn 1, lead: Clarify: read the issue") {
		t.Errorf("running:\n%s", head)
	}
	// Before a review, the issue's row has no verdict, and no turn has cost
	// anything yet.
	lines = r.app(true, 160, 40).sizeHeader()
	if got := ansi.Strip(lines[1]); got != "Issue:    #123 Fix the login" {
		t.Errorf("the issue's row before a review: %q", got)
	}
	if got := ansi.Strip(lines[5]); got != "Cost:     $0.00" {
		t.Errorf("the cost's row before a turn ends: %q", got)
	}
}

func saveColleagues(t *testing.T, f *fixture, rec colleagues.Record) {
	t.Helper()
	if err := rec.Save(f.dir); err != nil {
		t.Fatal(err)
	}
}

func outstandingColleagues() colleagues.Record {
	return colleagues.Record{
		At: t0,
		Items: []colleagues.Item{
			{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: true},
			{ID: "C3", Kind: colleagues.KindReview, Author: "bob", Unanswered: true},
		},
		Requests: []colleagues.Request{{Author: "carol"}},
	}
}

// The PR row counts colleagues' unanswered comments right of the verdict,
// and gives way from the issue, then the verdict's end, then the verdict,
// so the count stays in view.
func TestTheHeaderCountsColleaguesComments(t *testing.T) {
	f := newFixture(t).shipRun()
	saveColleagues(t, f, outstandingColleagues())
	for _, c := range []struct {
		width int
		want  string
	}{
		{300, "PR:       #9, for issue #123 · round 2: ready-to-merge, 0 blocking · 2 unanswered · 1 requests changes"},
		{149, "PR:       #9, for issue #123 · round 2: ready-to-merge, 0 blocking · 2 unanswered · 1 requests changes"},
		{148, "PR:       #9 · round 2: ready-to-merge, 0 blocking · 2 unanswered · 1 requests changes"},
		{133, "PR:       #9 · round 2: ready-to-merge, 0 blocking · 2 unanswered · 1 requests changes"},
		{132, "PR:       #9 · round 2: ready-to-merge, 0 blocki… · 2 unanswered · 1 requests changes"},
		{120, "PR:       #9 · round 2: ready-to-mer… · 2 unanswered · 1 requests changes"},
		{110, "PR:       #9 · round 2: re… · 2 unanswered · 1 requests changes"},
		{109, "PR:       #9 · 2 unanswered · 1 requests changes"},
		{100, "PR:       #9 · 2 unanswered · 1 requests changes"},
		{80, "PR:       #9 · 2 unanswered · 1 …"},
		{64, "PR:       #9 · 2 unanswered …"},
	} {
		a := f.app(true, c.width, 40)
		if got := ansi.Strip(a.sizeHeader()[1]); got != c.want {
			t.Errorf("width %d:\n got %q\nwant %q", c.width, got, c.want)
		}
	}
	a := f.app(true, 300, 40)
	lines := a.sizeHeader()
	if !strings.Contains(lines[1], a.st.ask.Render("2 unanswered · 1 requests changes")) {
		t.Errorf("the count is not in the ask style: %q", lines[1])
	}
	if !strings.Contains(lines[1], sgrFg(colorGreen)) {
		t.Errorf("the verdict is not green: %q", lines[1])
	}
	if len(lines) != 6 {
		t.Errorf("the header has %d rows, want 6", len(lines))
	}
}

// A short, unrecognized verdict at the exact width where the base row fits
// still keeps it, rather than dropping it.
func TestTheHeaderColleaguesShortVerdict(t *testing.T) {
	f := newFixture(t).shipRun()
	f.log(harness.Event{Kind: flow.KindVerdict, Text: "ok"})
	saveColleagues(t, f, colleagues.Record{At: t0, Items: []colleagues.Item{
		{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: true},
		{ID: "C2", Kind: colleagues.KindComment, Author: "ann", Unanswered: true},
	}})
	a := f.app(true, 120, 40)
	want := "PR:       #9 · ok · 2 unanswered"
	if got := ansi.Strip(a.infoLines(35)[1]); got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

// A record with nothing outstanding, and a run with no PR, leave the row as
// it was.
func TestTheHeaderColleaguesRowsUnchanged(t *testing.T) {
	t.Run("nothing outstanding", func(t *testing.T) {
		f := newFixture(t).shipRun()
		saveColleagues(t, f, colleagues.Record{At: t0, Items: []colleagues.Item{
			{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: false},
		}})
		a := f.app(true, 160, 40)
		want := "PR:       #9, for issue #123 · round 2: ready-to-merge, 0 blocking"
		if got := ansi.Strip(a.sizeHeader()[1]); got != want {
			t.Errorf("row = %q, want %q", got, want)
		}
	})
	t.Run("no PR", func(t *testing.T) {
		f := newFixture(t).running()
		saveColleagues(t, f, outstandingColleagues())
		a := f.app(true, 160, 40)
		want := "Issue:    #123 Fix the login"
		if got := ansi.Strip(a.sizeHeader()[1]); got != want {
			t.Errorf("row = %q, want %q", got, want)
		}
	})
}

// A PR with no verdict yet keeps the issue and puts the count after it.
func TestTheHeaderColleaguesBeforeAVerdict(t *testing.T) {
	f := newFixture(t)
	f.st.PR = &run.PR{Number: 9, URL: "https://github.com/o/r/pull/9"}
	f.save()
	rec := colleagues.Record{At: t0, Items: []colleagues.Item{
		{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: true},
		{ID: "C2", Kind: colleagues.KindComment, Author: "ann", Unanswered: true},
	}}
	saveColleagues(t, f, rec)
	a := f.app(true, 160, 40)
	want := "PR:       #9, for issue #123 · 2 unanswered"
	if got := ansi.Strip(a.sizeHeader()[1]); got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

// The header follows colleagues.json on each tick, and keeps the last count
// when the file does not load.
func TestTheHeaderFollowsColleaguesFile(t *testing.T) {
	f := newFixture(t).shipRun()
	a := f.app(true, 160, 40)
	row := func() string { return ansi.Strip(a.sizeHeader()[1]) }
	if strings.Contains(row(), "unanswered") || strings.Contains(row(), "requests changes") {
		t.Fatalf("no record, but the row counts: %q", row())
	}
	saveColleagues(t, f, outstandingColleagues())
	a.Update(tickMsg{})
	if !strings.Contains(row(), "2 unanswered · 1 requests changes") {
		t.Errorf("after saving the record: %q", row())
	}
	if err := f.dir.WriteFile("colleagues.json", []byte("not json")); err != nil {
		t.Fatal(err)
	}
	a.Update(tickMsg{})
	if !strings.Contains(row(), "2 unanswered · 1 requests changes") {
		t.Errorf("after breaking the record, the last count is gone: %q", row())
	}
	saveColleagues(t, f, colleagues.Record{At: t0, Items: []colleagues.Item{
		{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: false},
	}})
	a.Update(tickMsg{})
	if strings.Contains(row(), "unanswered") || strings.Contains(row(), "requests changes") {
		t.Errorf("with nothing outstanding, the row still counts: %q", row())
	}
}

// sgr matches an SGR sequence, and its parameters.
var sgr = regexp.MustCompile(`\x1b\[([0-9;:]*)m`)

// marked lists the lines that set the SGR attribute attr.
func marked(lines []string, attr string) []int {
	var at []int
	for i, l := range lines {
		for _, m := range sgr.FindAllStringSubmatch(l, -1) {
			if slices.Contains(strings.Split(m[1], ";"), attr) {
				at = append(at, i)
				break
			}
		}
	}
	return at
}

// On a terminal that shows no colors, as under $NO_COLOR, the cursor's row
// is still marked. Bubble Tea drops the colors and keeps the attributes, so
// the row is reverse video in the pane that has the keys, and underlined in
// the other. With colors, its background marks it.
func TestTheCursorShowsWithoutColors(t *testing.T) {
	a := newFixture(t).shipRun().app(true, 120, 40)
	press(a, "]")
	// colorless is what a terminal with no colors gets of s.
	colorless := func(s string) []string {
		var b strings.Builder
		w := &colorprofile.Writer{Forward: &b, Profile: colorprofile.ASCII}
		if _, err := w.WriteString(s); err != nil {
			t.Fatal(err)
		}
		return strings.Split(b.String(), "\n")
	}
	turn := "1 lead     ready"
	at := a.tl.events[a.log.current()].Time.Local().Format("15:04:05")
	for _, p := range []colorprofile.Profile{colorprofile.TrueColor, colorprofile.ASCII} {
		a.Update(tea.ColorProfileMsg{Profile: p})
		nav, log := colorless(a.nav.view(true)), colorless(a.log.view(false))
		reversed, underlined := marked(nav, "7"), marked(log, "4")
		if p == colorprofile.TrueColor {
			if len(reversed)+len(underlined) > 0 {
				t.Errorf("with colors, attributes mark lines %v and %v", reversed, underlined)
			}
			continue
		}
		if len(reversed) != 1 || !strings.Contains(ansi.Strip(nav[reversed[0]]), turn) {
			t.Errorf("the list's reverse-video lines are %v, want the one of %q:\n%s", reversed, turn, ansi.Strip(strings.Join(nav, "\n")))
		}
		if len(underlined) != 1 || !strings.HasPrefix(ansi.Strip(log[underlined[0]]), at) {
			t.Errorf("the log's underlined lines are %v, want the one of the event at %s", underlined, at)
		}
		for _, l := range append(nav, log...) {
			if strings.Contains(l, "48;") {
				t.Fatalf("the colorless lines keep a background: %q", l)
			}
		}
	}
}

// A line longer than the input scrolls, so the end being typed stays in
// view, on a terminal that shrinks under it too.
func TestTheInputLineScrolls(t *testing.T) {
	a := newFixture(t).running().app(true, 120, 40)
	press(a, "i")
	typeIn(a, strings.Repeat("y", 299)+"Z")
	for _, w := range []int{120, 64} {
		a.Update(tea.WindowSizeMsg{Width: w, Height: 40})
		rows := screen(a)
		line := rows[len(rows)-4] // the input's row, over its frame's bottom, the status line and the footer
		if !strings.Contains(line, "yZ") || !strings.HasPrefix(strings.TrimLeft(line, "│ "), spinFrames[0]+" lead> ") {
			t.Errorf("%d wide: the input shows %q", w, line)
		}
	}
}

// inputRow is the input line's row as drawn, escapes included: under the
// top of the last frame.
func inputRow(a *App) string {
	rows := strings.Split(a.View().Content, "\n")
	for i := len(rows) - 2; i >= 0; i-- {
		if strings.HasPrefix(ansi.Strip(rows[i]), "╭") {
			return rows[i+1]
		}
	}
	return ""
}

// sgrBefore is the last SGR sequence before text in a row: the style text
// is drawn in.
func sgrBefore(row, text string) string {
	i := strings.Index(row, text)
	if i < 0 {
		return ""
	}
	j := strings.LastIndex(row[:i], "\x1b[")
	if j < 0 {
		return ""
	}
	return row[j:i]
}

// While a role's turn runs, a spinner turns before the prompt that names
// it. One spinMsg at a time turns it, and the one that arrives after the
// turn stopped or ended asks for no other; the next turn starts it again.
func TestTheSpinnerTurnsWhileATurnRuns(t *testing.T) {
	f := newFixture(t).running()
	a := f.app(true, 120, 40)
	shows := func(what, want string) {
		t.Helper()
		if got := strings.TrimLeft(ansi.Strip(inputRow(a)), "│ "); !strings.HasPrefix(got, want) {
			t.Errorf("%s: the input shows %q, want it to start %q", what, got, want)
		}
	}
	shows("the lead's turn", spinFrames[0]+" lead> ")
	if !a.spinning {
		t.Fatal("no spinMsg is on its way while the lead's turn runs")
	}
	for i := 1; i <= len(spinFrames); i++ {
		if update(a, spinMsg{}) == nil || !a.spinning {
			t.Fatalf("frame %d asked for no next frame", i)
		}
		shows(fmt.Sprintf("frame %d", i), spinFrames[i%len(spinFrames)]+" lead> ")
	}
	if update(a, tea.WindowSizeMsg{Width: 120, Height: 40}) != nil {
		t.Error("a second spinMsg was asked for while one is on its way")
	}

	// Ctrl-C stops the turn.
	press(a, "ctrl+c")
	shows("the stopped turn", "lead (stopped)> ")
	if update(a, spinMsg{}) != nil || a.spinning {
		t.Error("the spinMsg after the stop asked for another")
	}
	// The loop goes on with a message, in a new turn.
	f.log(harness.Event{Kind: flow.KindTurnEnd, Turn: 1, Role: profile.Lead, Text: "stopped: a person's message"})
	f.log(harness.Event{Kind: flow.KindTurn, Turn: 2, Role: profile.Lead, Text: "Clarify: read the issue"})
	f.st.Turn = &run.Turn{N: 2, Role: profile.Lead, Purpose: "Clarify: read the issue", Started: f.at}
	f.save()
	a.Update(changedMsg{})
	if !a.spinning {
		t.Error("the new turn asked for no spinMsg")
	}
	shows("the new turn", spinFrames[a.spinFrame]+" lead> ")

	// The turn ends.
	f.log(harness.Event{Kind: flow.KindTurnEnd, Turn: 2, Role: profile.Lead, Text: "finished"})
	f.st.Turn.Finished = true
	f.save()
	a.Update(changedMsg{})
	shows("after the turn", "kingpin> ")
	if update(a, spinMsg{}) != nil || a.spinning {
		t.Error("the spinMsg after the turn asked for another")
	}

	// Watched from another process, it turns while a loop runs the turn, and
	// stops when that loop dies with the turn open.
	g := newFixture(t).running()
	lock, err := g.dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	a = g.app(false, 120, 40)
	shows("watched, while a loop runs the turn", spinFrames[0]+" lead> ")
	lock.Release()
	a.Update(tickMsg{})
	shows("watched, after the loop died", "lead> ")
}

// Out of focus, the spinner turns with the clock's tick, once a second, and
// no spinMsg is asked for; back in focus, it turns at its own pace again. The
// end of a takeover is back in focus: the person was in this terminal.
func TestTheSpinnerSlowsOutOfFocus(t *testing.T) {
	f := newFixture(t).running()
	for _, size := range [][2]int{{0, 0}, {20, 10}, {120, 40}} {
		a := New(Options{Dir: f.dir, Foreground: true})
		a.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if !a.View().ReportFocus {
			t.Errorf("%dx%d: the screen does not ask the terminal to report its focus", size[0], size[1])
		}
	}
	a := f.app(true, 120, 40)
	shows := func(what string, frame int) {
		t.Helper()
		want := spinFrames[frame] + " lead> "
		if got := strings.TrimLeft(ansi.Strip(inputRow(a)), "│ "); !strings.HasPrefix(got, want) {
			t.Errorf("%s: the input shows %q, want it to start %q", what, got, want)
		}
	}
	update(a, tickMsg{})
	shows("in focus, after the clock's tick", 0)

	update(a, tea.BlurMsg{})
	if update(a, spinMsg{}) != nil || a.spinning {
		t.Error("out of focus, the spinMsg on its way asked for another")
	}
	shows("out of focus, after the spinMsg on its way", 0)
	for i := 1; i <= 2; i++ {
		update(a, tickMsg{})
		if a.spinning {
			t.Errorf("out of focus, tick %d asked for a spinMsg", i)
		}
		shows(fmt.Sprintf("out of focus, after tick %d", i), i)
	}

	if update(a, tea.FocusMsg{}) == nil || !a.spinning {
		t.Error("back in focus, no spinMsg was asked for")
	}
	if update(a, spinMsg{}) == nil {
		t.Error("back in focus, a spinMsg asked for no other")
	}
	shows("back in focus, after a spinMsg", 3)

	update(a, tea.BlurMsg{})
	update(a, spinMsg{})
	if update(a, takeoverDoneMsg{done: make(chan error, 1)}) == nil || !a.spinning {
		t.Error("after a takeover, no spinMsg was asked for")
	}
}

// The input line is dimmed while it does not have the keys, but its spinner
// never is: it is drawn as the prompt is when the line has them.
func TestTheSpinnerIsNeverDimmed(t *testing.T) {
	a := newFixture(t).running().app(true, 120, 40)
	peach, dim := sgrFg(colorPeach), sgrFg(colorOverlay1)
	for _, c := range []struct {
		name   string
		keys   []string
		prompt string
	}{
		{"without the keys", nil, dim},
		{"with the keys", []string{"i"}, peach},
	} {
		press(a, c.keys...)
		row := inputRow(a)
		if s := sgrBefore(row, spinFrames[0]); !strings.Contains(s, peach) {
			t.Errorf("%s: the spinner is drawn in %q, want peach:\n%q", c.name, s, row)
		}
		if s := sgrBefore(row, "lead> "); !strings.Contains(s, c.prompt) {
			t.Errorf("%s: the prompt is drawn in %q, want %q:\n%q", c.name, s, c.prompt, row)
		}
	}
}

// A pull request from a local issue shows only its number, with and without
// colleagues' comments waiting.
func TestTheHeaderShowsAPullRequestForALocalIssue(t *testing.T) {
	f := newFixture(t).shipRun()
	f.st.Issue.Local = true
	f.st.Issue.URL = ""
	f.save()
	a := f.app(true, 160, 40)
	if got, want := ansi.Strip(a.sizeHeader()[1]), "PR:       #9 · round 2: ready-to-merge, 0 blocking"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	saveColleagues(t, f, outstandingColleagues())
	a = f.app(true, 160, 40)
	if got, want := ansi.Strip(a.sizeHeader()[1]), "PR:       #9 · round 2: ready-to-merge, 0 blocking · 2 unanswered · 1 requests changes"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

// A pull request with no issue shows only its number, with and without
// colleagues' comments waiting.
func TestTheHeaderShowsAPullRequestWithoutAnIssue(t *testing.T) {
	f := newFixture(t).shipRun()
	f.st.Issue = nil
	f.save()
	a := f.app(true, 160, 40)
	if got, want := ansi.Strip(a.sizeHeader()[1]), "PR:       #9 · round 2: ready-to-merge, 0 blocking"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	saveColleagues(t, f, outstandingColleagues())
	a = f.app(true, 160, 40)
	if got, want := ansi.Strip(a.sizeHeader()[1]), "PR:       #9 · round 2: ready-to-merge, 0 blocking · 2 unanswered · 1 requests changes"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

// A local issue shows its title and "(local)".
func TestTheHeaderShowsALocalIssue(t *testing.T) {
	f := newFixture(t)
	f.st.Issue.Local = true
	f.st.Issue.URL = ""
	f.save()
	a := f.app(true, 160, 40)
	if got, want := ansi.Strip(a.sizeHeader()[1]), "Issue:    Fix the login (local)"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

// A run with neither an issue nor a PR draws the verdict with no separator
// before it.
func TestTheHeaderWithoutAnIssueOrPR(t *testing.T) {
	f := newFixture(t)
	f.st.Issue, f.st.PR = nil, nil
	f.log(harness.Event{Kind: flow.KindVerdict, Text: "round 1: ready-to-merge (0 findings blocking; checks: 3 pass)"})
	f.save()
	a := f.app(true, 160, 40)
	got := ansi.Strip(a.sizeHeader()[1])
	if !strings.HasPrefix(got, "Issue:") {
		t.Errorf("row = %q", got)
	}
	if want := "Issue:    round 1: ready-to-merge, 0 blocking"; got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
}

// At width 300 the PR row is cut to the info panel's cap.
func TestTheHeaderPanelCap(t *testing.T) {
	f := newFixture(t).shipRun()
	saveColleagues(t, f, outstandingColleagues())
	f.log(harness.Event{Kind: flow.KindVerdict, Text: strings.Repeat("v", 200)})
	a := f.app(true, 300, 40)
	lines := a.sizeHeader()
	if got := ansi.StringWidth(lines[1]); got != 117 {
		t.Errorf("PR row width = %d, want 117:\n%s", got, ansi.Strip(lines[1]))
	}
}
