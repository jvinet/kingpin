package tui

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/blairham/tuikit/chrome"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/colleagues"
	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

// mergeView is the foreground view of a run that ended ready, before its loop
// has returned, with :fix and :merge. Its Merge counts its calls, and answers
// with err, or records the merge in run.json as flow.Merge does. Its
// Colleagues returns record and readErr and counts its reads.
type mergeView struct {
	app     *App
	f       *fixture
	merges  int
	reads   int
	record  colleagues.Record
	readErr error
	onRead  func()
}

func mergeApp(t *testing.T, err error) *mergeView {
	t.Helper()
	f := newFixture(t).shipRun().lowFindings()
	m := &mergeView{f: f}
	m.app = New(Options{Dir: f.dir, Foreground: true,
		Fix: func([]string, string) (string, error) { return "Reopened the run.", nil },
		Merge: func() (string, error) {
			m.merges++
			if err != nil {
				return "", err
			}
			f.st.Merged = &run.Merge{At: t0, Base: "main", Commit: "1a2b3c4d5e6f", Method: "squash"}
			f.st.Reason = "merged: https://github.com/o/r/pull/9 into main by squash, as 1a2b3c4d5e"
			f.save()
			return "Merged https://github.com/o/r/pull/9 into main by squash, as 1a2b3c4d5e.", nil
		},
		Colleagues: func() (colleagues.Record, error) {
			m.reads++
			if m.onRead != nil {
				m.onRead()
			}
			return m.record, m.readErr
		}})
	m.app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return m
}

// mergeColon types :merge, and returns what the command bar says, and the
// command the view answers with.
func mergeColon(a *App, words string) (string, tea.Cmd) {
	press(a, ":")
	typeIn(a, strings.TrimSpace("merge "+words))
	cmd := update(a, keyMsg("enter"))
	msg := a.command.ErrMsg()
	if a.command.Active() {
		press(a, "esc")
	}
	return msg, cmd
}

// mergeColonAndRead types :merge and delivers the read's message, so the
// dialog opens.
func mergeColonAndRead(t *testing.T, a *App) (string, tea.Cmd) {
	t.Helper()
	msg, cmd := mergeColon(a, "")
	if msg != "" || cmd == nil {
		return msg, cmd
	}
	return "", update(a, cmd())
}

// After a ready verdict, the view's last line names :merge first. :merge
// waits for the loop to return, and asks before it merges: no and Enter,
// on Cancel, merge nothing. Yes merges, off the event loop, and while the
// merge is under way neither :merge nor :fix starts. Once the run records the
// merge, the view says so, and offers neither again.
func TestMergeAsksThenMerges(t *testing.T) {
	m := mergeApp(t, nil)
	a := m.app
	if msg, _ := mergeColon(a, ""); msg != "the loop has not returned yet: try again in a moment" {
		t.Errorf(":merge while the loop runs: %q", msg)
	}
	a.Update(loopDoneMsg{})
	if !strings.HasPrefix(a.flash, "The run ended ready. :merge merges the PR, :fix reopens it for the lead, and :q quits. Ready to merge: ") {
		t.Errorf("the flash when the loop returns ready: %q", a.flash)
	}
	shows(t, a, "The run ended ready. :merge merges the PR")
	if s := a.suggestCommands(""); !slices.Contains(s, "merge") || !slices.Contains(s, "fix") {
		t.Errorf("suggestions %v", s)
	}
	if msg, _ := mergeColon(a, "squash"); msg != ":merge takes nothing: it merges by your own default method on GitHub" {
		t.Errorf(":merge squash: %q", msg)
	}

	// The dialog wraps the question in two lines, at 120 columns and at 80.
	ask := []string{"Merge PR #9 into main? GitHub merges it only at def4567890, the", "commit round 2's review read."}
	for _, key := range []string{"n", "esc", "enter"} {
		if msg, _ := mergeColonAndRead(t, a); msg != "" || !a.modal.Active() {
			t.Fatalf(":merge: error %q, asks %v", msg, a.modal.Active())
		}
		for _, line := range ask {
			shows(t, a, line)
		}
		drain(a, update(a, keyMsg(key)))
		if m.merges != 0 || a.modal.Active() || a.merging {
			t.Fatalf("%s: %d merges, asks %v, merging %v", key, m.merges, a.modal.Active(), a.merging)
		}
	}

	mergeColonAndRead(t, a)
	cmd := update(a, keyMsg("y"))
	if cmd == nil || m.merges != 0 || !a.merging || a.flash != "Merging the PR…" {
		t.Fatalf("yes: command %v, %d merges, merging %v, flash %q", cmd != nil, m.merges, a.merging, a.flash)
	}
	if msg, _ := mergeColon(a, ""); msg != "the merge is under way" {
		t.Errorf(":merge during the merge: %q", msg)
	}
	if msg := colon(a, "fix"); msg != "the merge is under way" {
		t.Errorf(":fix during the merge: %q", msg)
	}
	a.Update(cmd())
	if m.merges != 1 || a.merging || a.flashLvl != chrome.LevelInfo ||
		a.flash != "Merged https://github.com/o/r/pull/9 into main by squash, as 1a2b3c4d5e. :q quits." {
		t.Errorf("after the merge: %d merges, merging %v, flash %q", m.merges, a.merging, a.flash)
	}
	shows(t, a, "ended: merged: ")
	if msg, _ := mergeColon(a, ""); msg != "run K7QX's PR is merged: https://github.com/o/r/pull/9" {
		t.Errorf(":merge after the merge: %q", msg)
	}
	if msg := colon(a, "fix"); msg != "run K7QX's PR is merged (https://github.com/o/r/pull/9), so there is nothing to reopen" {
		t.Errorf(":fix after the merge: %q", msg)
	}
	if s := a.suggestCommands(""); slices.Contains(s, "merge") || slices.Contains(s, "fix") {
		t.Errorf("suggestions after the merge: %v", s)
	}
}

// A merge that fails says why, and :merge can ask again.
func TestMergeThatFailsSaysWhy(t *testing.T) {
	m := mergeApp(t, errors.New("merging https://github.com/o/r/pull/9: the base branch policy prohibits the merge"))
	a := m.app
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	drain(a, update(a, keyMsg("y")))
	if m.merges != 1 || a.merging || a.flashLvl != chrome.LevelError ||
		a.flash != "merge: merging https://github.com/o/r/pull/9: the base branch policy prohibits the merge" {
		t.Errorf("%d merges, merging %v, flash %q", m.merges, a.merging, a.flash)
	}
	if msg, _ := mergeColonAndRead(t, a); msg != "" || !a.modal.Active() {
		t.Errorf("a second :merge: %q, asks %v", msg, a.modal.Active())
	}
}

// :merge merges only the PR of a run that ended ready, and a view that runs
// no loop gives the gh command that does.
func TestMergeRefuses(t *testing.T) {
	merges := 0
	merge := func() (string, error) { merges++; return "", nil }
	view := func(o Options) *App {
		a := New(o)
		a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		return a
	}
	f := newFixture(t).running()
	a := view(Options{Dir: f.dir, Foreground: true, Merge: merge, Colleagues: func() (colleagues.Record, error) { return colleagues.Record{}, nil }})
	if msg, _ := mergeColon(a, ""); msg != "run K7QX has not ended: kingpin merges a PR only once a review finds it ready to merge" {
		t.Errorf("a running run: %q", msg)
	}
	f = newFixture(t).stoppedAtTheLimit()
	a = view(Options{Dir: f.dir, Foreground: true, Merge: merge, Colleagues: func() (colleagues.Record, error) { return colleagues.Record{}, nil }, Resume: func(int) (string, error) { return "", nil }})
	a.Update(loopDoneMsg{})
	if msg, _ := mergeColon(a, ""); msg != "run K7QX has not ended: a PR is merged once a review finds it ready, and :resume 2 goes on with the run" {
		t.Errorf("a stopped run: %q", msg)
	}
	f = newFixture(t).shipRun()
	f.st.Ready, f.st.Reason = false, "canceled by a person"
	f.save()
	a = view(Options{Dir: f.dir, Foreground: true, Merge: merge, Colleagues: func() (colleagues.Record, error) { return colleagues.Record{}, nil }})
	a.Update(loopDoneMsg{})
	if msg, _ := mergeColon(a, ""); !strings.Contains(msg, "ended without a ready verdict (canceled by a person)") {
		t.Errorf("a canceled run: %q", msg)
	}
	if s := a.suggestCommands(""); slices.Contains(s, "merge") {
		t.Errorf("suggestions on a canceled run: %v", s)
	}
	a = newFixture(t).shipRun().app(false, 120, 40)
	if msg, _ := mergeColon(a, ""); msg != "a merge needs the view that runs the run's loop: gh pr merge https://github.com/o/r/pull/9 --match-head-commit "+reviewedSHA {
		t.Errorf("watching: %q", msg)
	}
	if merges != 0 || a.modal.Active() {
		t.Errorf("%d merges, asks %v", merges, a.modal.Active())
	}
}

// A merge shows in the timeline under the ready review's round, in a row of
// its own: the verdict's row still names the verdict.
func TestTheTimelineShowsAMerge(t *testing.T) {
	f := newFixture(t).shipRun()
	f.log(harness.Event{Kind: flow.KindMerged, Text: "a person merged https://github.com/o/r/pull/9 into main by squash, as 1a2b3c4d5e"})
	a := f.app(true, 120, 40)
	lines := navText(a)
	at := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "merged") })
	verdict := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "verdict: ready-to-merge") })
	if at < 0 || verdict < 0 || at < verdict {
		t.Errorf("the timeline:\n%s", strings.Join(lines, "\n"))
	}
}

func mergeCommentsRecord() colleagues.Record {
	return colleagues.Record{
		At: t0,
		Items: []colleagues.Item{
			{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "internal/x.go:336", URL: "https://github.com/o/r/pull/9#discussion_r1", Text: "please fix", Unanswered: true},
			{ID: "C3", Kind: colleagues.KindReview, Author: "bob", URL: "https://github.com/o/r/pull/9#pullrequestreview-1", Text: "needs work", Unanswered: true},
		},
		Requests: []colleagues.Request{{Author: "carol", URL: "https://github.com/o/r/pull/9#pullrequestreview-2"}},
	}
}

func mergeLongListRecord() colleagues.Record {
	rec := colleagues.Record{At: t0}
	for i := 0; i < 40; i++ {
		rec.Items = append(rec.Items, colleagues.Item{
			ID: fmt.Sprintf("C%d", i+1), Kind: colleagues.KindThread, Author: "bob",
			Place: fmt.Sprintf("internal/x%d.go:%d", i, i+1),
			URL:   fmt.Sprintf("https://github.com/o/r/pull/9#discussion_%d", i+1),
			Text:  "a comment", Unanswered: true,
		})
	}
	rec.Requests = []colleagues.Request{{Author: "carol", URL: "https://github.com/o/r/pull/9#pullrequestreview-1"}}
	return rec
}

func checkMergeDialogOnScreen(t *testing.T, a *App, end string) {
	t.Helper()
	rows := screen(a)
	joined := strings.Join(rows, "\n")
	if !strings.Contains(joined, "<Confirm>") {
		t.Errorf("no dialog on the screen:\n%s", joined)
	}
	if !strings.Contains(joined, end) {
		t.Errorf("the screen does not show %q:\n%s", end, joined)
	}
	buttons := -1
	for i, r := range rows {
		if strings.Contains(r, "Cancel") && strings.Contains(r, "Merge") {
			buttons = i
		}
	}
	if buttons < 0 {
		t.Errorf("no row with both buttons:\n%s", joined)
		return
	}
	if buttons+1 >= len(rows) || !strings.Contains(rows[buttons+1], "╰") {
		t.Errorf("no bottom border under the buttons:\n%s", joined)
	}
}

// checkMergeDialogButtons checks the drawn confirm dialog's title and buttons.
func checkMergeDialogButtons(t *testing.T, a *App) {
	t.Helper()
	rows := screen(a)
	title := false
	buttons := false
	mergeRE := regexp.MustCompile(`(^|[^A-Za-z])Merge([^A-Za-z]|$)`)
	cancelRE := regexp.MustCompile(`(^|[^A-Za-z])Cancel([^A-Za-z]|$)`)
	for _, r := range rows {
		if strings.Contains(r, "<Confirm>") {
			title = true
		}
		if mergeRE.MatchString(r) && cancelRE.MatchString(r) {
			buttons = true
		}
	}
	joined := strings.Join(rows, "\n")
	if !title {
		t.Errorf("no <Confirm> title:\n%s", joined)
	}
	if !buttons {
		t.Errorf("no row with both Merge and Cancel:\n%s", joined)
	}
}

// mergeDialogWhole reports whether the screen holds the whole merge dialog, as
// checkMergeDialogOnScreen checks it.
func mergeDialogWhole(a *App) bool {
	rows := screen(a)
	if !strings.Contains(strings.Join(rows, "\n"), "<Confirm>") {
		return false
	}
	buttons := -1
	for i, r := range rows {
		if strings.Contains(r, "Cancel") && strings.Contains(r, "Merge") {
			buttons = i
		}
	}
	return buttons >= 0 && buttons+1 < len(rows) && strings.Contains(rows[buttons+1], "╰")
}

// :merge names colleagues' unanswered comments before it asks, and still
// merges on yes.
func TestMergeNamesUnansweredColleagues(t *testing.T) {
	m := mergeApp(t, nil)
	m.record = mergeCommentsRecord()
	a := m.app
	a.Update(loopDoneMsg{})
	if msg, _ := mergeColonAndRead(t, a); msg != "" {
		t.Fatalf(":merge: %q", msg)
	}
	if !a.modal.Active() {
		t.Fatal("no dialog")
	}
	want := "2 comments from colleagues are unanswered (C1 bob internal/x.go:336, C3 bob's review), and carol's review requests changes. Merge PR #9 into main anyway? GitHub merges it only at def4567890, the commit round 2's review read."
	if got := a.modal.Prompt(); got != want {
		t.Errorf("prompt:\n got %q\nwant %q", got, want)
	}
	// Focus starts on Cancel, so Enter merges nothing.
	drain(a, update(a, keyMsg("enter")))
	if m.merges != 0 || a.modal.Active() {
		t.Errorf("Enter: %d merges, modal %v", m.merges, a.modal.Active())
	}
	mergeColonAndRead(t, a)
	drain(a, update(a, keyMsg("y")))
	if m.merges != 1 {
		t.Errorf("%d merges after y", m.merges)
	}
}

// With nothing outstanding the question is today's, to the byte.
func TestMergeWithNothingOutstanding(t *testing.T) {
	m := mergeApp(t, nil)
	m.record = colleagues.Record{At: t0, Items: []colleagues.Item{
		{ID: "C1", Kind: colleagues.KindComment, Author: "bob", Unanswered: false},
	}}
	a := m.app
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	want := "Merge PR #9 into main? GitHub merges it only at def4567890, the commit round 2's review read."
	if got := a.modal.Prompt(); got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
}

// When only a request for changes stands, the dialog names it and asks anyway.
func TestMergeOnlyRequestOutstanding(t *testing.T) {
	m := mergeApp(t, nil)
	m.record = colleagues.Record{At: t0, Requests: []colleagues.Request{{Author: "carol"}}}
	a := m.app
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	want := "carol's review requests changes. Merge PR #9 into main anyway? GitHub merges it only at def4567890, the commit round 2's review read."
	if got := a.modal.Prompt(); got != want {
		t.Errorf("prompt:\n got %q\nwant %q", got, want)
	}
}

// A failed read is said in one safe line, and the dialog still offers Merge.
func TestMergeReadsColleaguesError(t *testing.T) {
	m := mergeApp(t, nil)
	m.readErr = errors.New("gh api graphql: exit status 1: gh:\t\x1b[31mno.\nsecond line")
	a := m.app
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	want := "kingpin could not read the PR's reviews: gh api graphql: exit status 1: gh: ␛[31mno. Merge PR #9 into main anyway? GitHub merges it only at def4567890, the commit round 2's review read."
	if got := a.modal.Prompt(); got != want {
		t.Errorf("prompt:\n got %q\nwant %q", got, want)
	}
	if strings.Contains(a.modal.Prompt(), "\x1b") || strings.Contains(a.modal.Prompt(), "second line") {
		t.Errorf("prompt has an escape or a later line: %q", a.modal.Prompt())
	}
	drain(a, update(a, keyMsg("y")))
	if m.merges != 1 {
		t.Errorf("%d merges after y", m.merges)
	}

	m2 := mergeApp(t, nil)
	a2 := m2.app
	a2.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	m2.readErr = errors.New(strings.Repeat("x", 2000))
	a2.Update(loopDoneMsg{})
	mergeColonAndRead(t, a2)
	const errPrefix = "kingpin could not read the PR's reviews: "
	const errSuffix = ". Merge PR #9 into main anyway? GitHub merges it only at def4567890, the commit round 2's review read."
	p2 := a2.modal.Prompt()
	if !strings.HasPrefix(p2, errPrefix) || !strings.HasSuffix(p2, errSuffix) {
		t.Fatalf("cut prompt = %q, want prefix %q and suffix %q", p2, errPrefix, errSuffix)
	}
	shown := strings.TrimSuffix(strings.TrimPrefix(p2, errPrefix), errSuffix)
	xs, ok := strings.CutSuffix(shown, "…")
	if !ok || xs == "" || strings.Trim(xs, "x") != "" {
		t.Fatalf("shown error = %q, want N x followed by …", shown)
	}
	n := len(xs)
	if (n+1)%10 != 0 {
		t.Errorf("shown error is %d x + … = %d cells, want a multiple of 10 cells", n, n+1)
	}
	wide := errPrefix + strings.Repeat("x", n+10) + "…" + errSuffix
	if a2.dialogFits(wide) {
		t.Errorf("the prompt with %d x plus … still fits", n+10)
	}
	checkMergeDialogOnScreen(t, a2, "read.")
}

// The list of unanswered comments names as many as fit at each size.
func TestMergeNamesAsManyAsFit(t *testing.T) {
	for _, c := range []struct {
		width, height int
		last, more    string
	}{
		{64, 20, "C3 bob internal/x2.go:3", "and 37 more"},
		{80, 24, "C15 bob internal/x14.go:15", "and 25 more"},
		{120, 40, "C40 bob internal/x39.go:40", ""},
	} {
		t.Run(fmt.Sprintf("%dx%d", c.width, c.height), func(t *testing.T) {
			m := mergeApp(t, nil)
			m.record = mergeLongListRecord()
			a := m.app
			a.Update(tea.WindowSizeMsg{Width: c.width, Height: c.height})
			a.Update(loopDoneMsg{})
			mergeColonAndRead(t, a)
			p := a.modal.Prompt()
			if !strings.Contains(p, c.last) {
				t.Errorf("prompt lacks %q:\n%s", c.last, p)
			}
			if c.more != "" {
				if !strings.Contains(p, c.more) {
					t.Errorf("prompt lacks %q:\n%s", c.more, p)
				}
			} else if strings.Contains(p, " more") {
				t.Errorf("prompt still cuts the list:\n%s", p)
			}
			checkMergeDialogOnScreen(t, a, "read.")
		})
	}
}

// When only the sentence that names no comment fits, it is shown.
func TestMergeNamesNoCommentWhenOnlyTheCountFits(t *testing.T) {
	m := mergeApp(t, nil)
	m.record = mergeLongListRecord()
	m.f.st.Base = strings.Repeat("b", 34)
	m.f.save()
	m.app.Update(tickMsg{})
	a := m.app
	a.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	want := "40 comments from colleagues are unanswered, and carol's review requests changes. Merge PR #9 into"
	if got := a.modal.Prompt(); !strings.HasPrefix(got, want) {
		t.Errorf("prompt = %q, want it to start with %q", got, want)
	}
}

// When not even the sentence that names no comment fits the long request list
// and base branch, the prompt falls back to Short().
func TestMergeFallsBackToShort(t *testing.T) {
	m := mergeApp(t, nil)
	rec := colleagues.Record{At: t0}
	for i := 0; i < 40; i++ {
		rec.Items = append(rec.Items, colleagues.Item{
			ID: fmt.Sprintf("C%d", i+1), Kind: colleagues.KindComment, Author: "bob", Unanswered: true,
		})
	}
	for i := 0; i < 12; i++ {
		rec.Requests = append(rec.Requests, colleagues.Request{Author: fmt.Sprintf("%02d", i) + strings.Repeat("x", 37)})
	}
	m.record = rec
	m.f.st.Base = strings.Repeat("b", 80)
	m.f.save()
	m.app.Update(tickMsg{})
	a := m.app
	a.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	want := "40 unanswered · 12 request changes. Merge PR #9 into"
	if got := a.modal.Prompt(); !strings.HasPrefix(got, want) {
		t.Errorf("prompt = %q, want it to start with %q", got, want)
	}
}

// When not even ten cells of a failed read's error fit, the dialog leaves the
// error out and says only that kingpin could not read the PR's reviews.
func TestMergeLeavesOutAnErrorThatDoesNotFit(t *testing.T) {
	m := mergeApp(t, nil)
	m.f.st.Base = strings.Repeat("b", 80)
	m.f.save()
	m.app.Update(tickMsg{})
	m.readErr = errors.New("gh api graphql: exit status 1: " + strings.Repeat("word ", 100))
	a := m.app
	a.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	want := "kingpin could not read the PR's reviews. Merge PR #9 into " + strings.Repeat("b", 80) +
		" anyway? GitHub merges it only at def4567890, the commit round 2's review read."
	if got := a.modal.Prompt(); got != want {
		t.Errorf("prompt:\n got %q\nwant %q", got, want)
	}
	if !a.modal.Active() {
		t.Error("the dialog is not open")
	}
}

// The dialog refits on resize, keeps the OK focus, and closes for good.
func TestMergeDialogResizes(t *testing.T) {
	m := mergeApp(t, nil)
	m.record = mergeLongListRecord()
	a := m.app
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	checkMergeDialogButtons(t, a)
	press(a, "tab")
	if !a.modal.OKFocused() {
		t.Fatal("tab did not focus OK")
	}
	a.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	checkMergeDialogButtons(t, a)
	p := a.modal.Prompt()
	if !strings.Contains(p, "C3 bob internal/x2.go:3, and 37 more") || strings.Contains(p, "C4 ") {
		t.Errorf("at 64x20: %q", p)
	}
	if !a.modal.OKFocused() {
		t.Error("resize lost the OK focus")
	}
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	checkMergeDialogButtons(t, a)
	if p := a.modal.Prompt(); !strings.Contains(p, "C40 bob internal/x39.go:40") || strings.Contains(p, " more") {
		t.Errorf("back at 120x40: %q", p)
	}
	press(a, "esc")
	if a.modal.Active() {
		t.Fatal("esc kept the dialog open")
	}
	a.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	if a.modal.Active() {
		t.Error("a resize opened a dialog after it had closed")
	}
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	mergeColonAndRead(t, a)
	press(a, "n")
	colon(a, "cancel")
	if !a.modal.Active() {
		t.Fatal("no cancel dialog")
	}
	cancelPrompt := a.modal.Prompt()
	a.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	if a.modal.Prompt() != cancelPrompt {
		t.Errorf("a resize changed the cancel dialog's prompt to %q", a.modal.Prompt())
	}
}

// A failed read's prompt stays after a resize.
func TestMergeFailedReadPersistsAcrossResize(t *testing.T) {
	m := mergeApp(t, nil)
	m.readErr = errors.New("gh: something went wrong")
	a := m.app
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	const prefix = "kingpin could not read the PR's reviews: "
	if got := a.modal.Prompt(); !strings.HasPrefix(got, prefix) {
		t.Fatalf("prompt = %q, want prefix %q", got, prefix)
	}
	a.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	if got := a.modal.Prompt(); !strings.HasPrefix(got, prefix) {
		t.Errorf("prompt after resize = %q, want prefix %q", got, prefix)
	}
}

// While the read is in flight :merge and :fix say so, and no dialog opens.
func TestMergeWhileReading(t *testing.T) {
	m := mergeApp(t, nil)
	m.record = mergeCommentsRecord()
	a := m.app
	a.Update(loopDoneMsg{})
	msg, cmd := mergeColon(a, "")
	if msg != "" || cmd == nil {
		t.Fatalf(":merge: message %q, command %v", msg, cmd != nil)
	}
	if !a.reading || a.modal.Active() {
		t.Fatalf("reading %v, dialog %v", a.reading, a.modal.Active())
	}
	if a.flash != "Reading colleagues' comments on the PR…" {
		t.Errorf("flash = %q", a.flash)
	}
	if msg := colon(a, "merge"); msg != "kingpin is reading the PR's comments, and asks next" {
		t.Errorf(":merge while reading: %q", msg)
	}
	if msg := colon(a, "fix"); msg != "kingpin is reading the PR's comments for :merge: try again in a moment" {
		t.Errorf(":fix while reading: %q", msg)
	}
	update(a, cmd())
	if m.reads != 1 || !a.modal.Active() {
		t.Fatalf("after the read: %d reads, dialog %v", m.reads, a.modal.Active())
	}
	drain(a, update(a, keyMsg("n")))
	if msg := colon(a, "fix"); msg != "" || a.mode != modeFix || !a.typing {
		t.Errorf(":fix after no: message %q, mode %d, typing %v", msg, a.mode, a.typing)
	}
}

// The reading, busy and outcome flashes are sticky.
func TestMergeFlashesAreSticky(t *testing.T) {
	m := mergeApp(t, nil)
	m.record = mergeCommentsRecord()
	a := m.app
	a.Update(loopDoneMsg{})
	msg, cmd := mergeColon(a, "")
	if msg != "" || cmd == nil {
		t.Fatalf(":merge: message %q, command %v", msg, cmd != nil)
	}
	if a.flash != "Reading colleagues' comments on the PR…" || !a.flashEnd.IsZero() {
		t.Errorf("reading flash = %q, ends %v", a.flash, a.flashEnd)
	}
	press(a, "i")
	update(a, cmd())
	if a.flash != "Colleagues' comments are read: :merge asks again." || !a.flashEnd.IsZero() {
		t.Errorf("busy flash = %q, ends %v", a.flash, a.flashEnd)
	}
	press(a, "esc")
	msg, cmd = mergeColon(a, "")
	if msg != "" || cmd == nil {
		t.Fatalf("second :merge: message %q, command %v", msg, cmd != nil)
	}
	update(a, cmd())
	if a.flash != a.outcome() || !a.flashEnd.IsZero() {
		t.Errorf("outcome flash = %q, want %q, ends %v", a.flash, a.outcome(), a.flashEnd)
	}
}

// The read does not open a dialog over something the person is doing.
func TestMergeReadArrivesWhileBusy(t *testing.T) {
	for _, name := range []string{"typing", "command", "filter", "cancel", "help"} {
		t.Run(name, func(t *testing.T) {
			m := mergeApp(t, nil)
			m.record = mergeCommentsRecord()
			a := m.app
			a.Update(loopDoneMsg{})
			cancelPrompt := ""
			switch name {
			case "typing":
				press(a, "i")
			case "command":
				press(a, ":")
			case "filter":
				press(a, "/")
			case "cancel":
				press(a, ":", "c", "a", "n", "c", "e", "l", "enter")
				if !a.modal.Active() {
					t.Fatal("no cancel dialog")
				}
				cancelPrompt = a.modal.Prompt()
			case "help":
				press(a, "?")
				if !a.showHelp {
					t.Fatal("help is not open")
				}
			}
			a.reading = true
			update(a, colleaguesMsg{rec: mergeCommentsRecord()})
			if a.reading {
				t.Error("still reading")
			}
			if name == "cancel" {
				if !a.modal.Active() || a.modal.Prompt() != cancelPrompt {
					t.Errorf("the cancel dialog changed: active %v, prompt %q", a.modal.Active(), a.modal.Prompt())
				}
			} else if a.modal.Active() {
				t.Error("a dialog opened while the person was busy")
			}
			if a.flash != "Colleagues' comments are read: :merge asks again." {
				t.Errorf("flash = %q", a.flash)
			}
			if name == "help" {
				if !a.showHelp {
					t.Error("the read closed the help")
				}
				press(a, "y")
				if m.merges != 0 {
					t.Errorf("%d merges after y behind the help", m.merges)
				}
			}
		})
	}
}

// After the read, the outcome line is back and the header shows what the read
// saved.
func TestMergeReadRestoresOutcomeAndHeader(t *testing.T) {
	m := mergeApp(t, nil)
	a := m.app
	a.Update(loopDoneMsg{})
	wantFlash := a.outcome()
	m.record = mergeCommentsRecord()
	saveColleagues(t, m.f, m.record)
	mergeColonAndRead(t, a)
	if a.flash != wantFlash {
		t.Errorf("flash = %q, want %q", a.flash, wantFlash)
	}
	if row := ansi.Strip(a.sizeHeader()[1]); !strings.Contains(row, "2 unanswered · 1 requests changes") {
		t.Errorf("header PR row = %q", row)
	}
}

// After the read, an event the loop logged during it is pulled into the view.
func TestMergeReadPullsNewEvent(t *testing.T) {
	m := mergeApp(t, nil)
	a := m.app
	a.Update(loopDoneMsg{})
	const evText = "logged while the read ran"
	m.onRead = func() {
		m.f.log(harness.Event{Kind: flow.KindWarning, Text: evText})
	}
	mergeColonAndRead(t, a)
	if !slices.ContainsFunc(a.tl.events, func(e harness.Event) bool { return e.Text == evText }) {
		t.Error("the read did not pull the event logged during it")
	}
}

// In watch mode the merge command is short, with the count before it when
// something is outstanding, and it asks Colleagues nothing.
func TestMergeWatchShowsColleaguesCount(t *testing.T) {
	cases := []struct {
		name string
		rec  colleagues.Record
		want string
	}{
		{
			name: "outstanding",
			rec: colleagues.Record{
				At: time.Now().Add(-5*time.Minute - 30*time.Second),
				Items: []colleagues.Item{
					{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: true},
					{ID: "C3", Kind: colleagues.KindReview, Author: "bob", Unanswered: true},
				},
				Requests: []colleagues.Request{{Author: "carol"}},
			},
			want: "2 unanswered · 1 requests changes, read 5m ago. Merge with: gh pr merge https://github.com/o/r/pull/9 --match-head-commit " + reviewedSHA,
		},
		{
			name: "nothing outstanding",
			rec:  colleagues.Record{At: t0, Items: []colleagues.Item{{ID: "C1", Kind: colleagues.KindComment, Author: "bob", Unanswered: false}}},
			want: "a merge needs the view that runs the run's loop: gh pr merge https://github.com/o/r/pull/9 --match-head-commit " + reviewedSHA,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t).shipRun()
			saveColleagues(t, f, c.rec)
			reads := 0
			a := New(Options{Dir: f.dir, Colleagues: func() (colleagues.Record, error) {
				reads++
				return colleagues.Record{}, nil
			}})
			a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			msg, _ := mergeColon(a, "")
			if msg != c.want {
				t.Errorf("watch :merge:\n got %q\nwant %q", msg, c.want)
			}
			if reads != 0 {
				t.Errorf("watch asked Colleagues %d times", reads)
			}
		})
	}
}

// When not even a ten-cell cut of the error fits, the dialog leaves the error
// out rather than taking the loop's empty zero-cell cut.
func TestMergeLeavesOutAnErrorWhenNoCutFits(t *testing.T) {
	m := mergeApp(t, nil)
	m.f.st.Base = strings.Repeat("b", 80)
	m.f.save()
	m.app.Update(tickMsg{})
	m.readErr = errors.New("gh api graphql: exit status 1: " + strings.Repeat("word ", 100))
	a := m.app
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	want := "kingpin could not read the PR's reviews. Merge PR #9 into " + strings.Repeat("b", 80) +
		" anyway? GitHub merges it only at def4567890, the commit round 2's review read."
	if got := a.modal.Prompt(); got != want {
		t.Errorf("prompt:\n got %q\nwant %q", got, want)
	}
}

// A long failed-read error that fits the dialog is shown whole, not cut.
func TestMergeShowsALongErrorWholeWhenItFits(t *testing.T) {
	m := mergeApp(t, nil)
	m.readErr = errors.New(strings.Repeat("x", 600))
	a := m.app
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	a.Update(loopDoneMsg{})
	mergeColonAndRead(t, a)
	p := a.modal.Prompt()
	if strings.Contains(p, "…") {
		t.Errorf("a fitting error was cut: %q", p)
	}
	if !strings.Contains(p, strings.Repeat("x", 600)) {
		t.Errorf("prompt does not hold all 600 x: %q", p)
	}
}

// :merge typed from the input line opens its dialog even when the line had
// the keys, empty or after a message.
func TestMergeFromTheInputLine(t *testing.T) {
	for _, c := range []struct {
		name  string
		start func(a *App)
	}{
		{
			name: "empty line",
			start: func(a *App) {
				press(a, "i")
			},
		},
		{
			name: "after a message",
			start: func(a *App) {
				press(a, "i")
				typeIn(a, "hello")
				press(a, "enter")
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := mergeApp(t, nil)
			m.record = mergeCommentsRecord()
			a := m.app
			a.Update(loopDoneMsg{})
			c.start(a)
			press(a, ":")
			typeIn(a, "merge")
			cmd := update(a, keyMsg("enter"))
			if cmd == nil {
				t.Fatal(":merge returned no read command")
			}
			if a.input.in.Focused() {
				t.Error("the input line kept the keys after :merge")
			}
			update(a, cmd())
			if !a.modal.Active() {
				t.Fatal("no dialog")
			}
			if got := a.modal.Prompt(); !strings.HasPrefix(got, "2 comments from colleagues are unanswered") {
				t.Errorf("prompt = %q", got)
			}
		})
	}
}

// dialogFits agrees with whether the drawn dialog fits, at each size.
func TestDialogFitsTheDrawnDialog(t *testing.T) {
	for _, sz := range []struct {
		width, height int
	}{
		{64, 20}, {80, 24}, {100, 30}, {120, 40},
	} {
		t.Run(fmt.Sprintf("%dx%d", sz.width, sz.height), func(t *testing.T) {
			m := mergeApp(t, nil)
			a := m.app
			a.Update(tea.WindowSizeMsg{Width: sz.width, Height: sz.height})
			a.Update(loopDoneMsg{})
			firstBad := 0
			sawFit, sawNot := false, false
			for k := 1; ; k++ {
				p := strings.Repeat("word ", k)
				fits := a.dialogFits(p)
				if fits {
					sawFit = true
				} else {
					sawNot = true
					if firstBad == 0 {
						firstBad = k
					}
				}
				a.ask(p, "Merge", nil)
				drawn := mergeDialogWhole(a)
				if drawn != fits {
					t.Errorf("k=%d: dialogFits=%v, drawn=%v\n%s", k, fits, drawn, strings.Join(screen(a), "\n"))
				}
				press(a, "esc")
				if firstBad > 0 && k >= firstBad+20 {
					break
				}
			}
			if !sawFit || !sawNot {
				t.Errorf("fit=%v notFit=%v, want both", sawFit, sawNot)
			}
		})
	}
}
