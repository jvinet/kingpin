package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/blairham/tuikit/chrome"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

// mergeApp is the foreground view of a run that ended ready, before its loop
// has returned, with :fix and :merge. Its Merge counts its calls, and
// answers with err, or records the merge in run.json as flow.Merge does.
func mergeApp(t *testing.T, err error) (*App, *fixture, *int) {
	t.Helper()
	f := newFixture(t).shipRun().lowFindings()
	calls := 0
	a := New(Options{Dir: f.dir, Foreground: true,
		Fix: func([]string, string) (string, error) { return "Reopened the run.", nil },
		Merge: func() (string, error) {
			calls++
			if err != nil {
				return "", err
			}
			f.st.Merged = &run.Merge{At: t0, Base: "main", Commit: "1a2b3c4d5e6f", Method: "squash"}
			f.st.Reason = "merged: https://github.com/o/r/pull/9 into main by squash, as 1a2b3c4d5e"
			f.save()
			return "Merged https://github.com/o/r/pull/9 into main by squash, as 1a2b3c4d5e.", nil
		}})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return a, f, &calls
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

// After a ready verdict, the view's last line names :merge first. :merge
// waits for the loop to return, and asks before it merges: no and Enter,
// on Cancel, merge nothing. Yes merges, off the event loop, and while the
// merge is under way neither :merge nor :fix starts. Once the run records the
// merge, the view says so, and offers neither again.
func TestMergeAsksThenMerges(t *testing.T) {
	a, _, calls := mergeApp(t, nil)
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
		if msg, _ := mergeColon(a, ""); msg != "" || !a.modal.Active() {
			t.Fatalf(":merge: error %q, asks %v", msg, a.modal.Active())
		}
		for _, line := range ask {
			shows(t, a, line)
		}
		drain(a, update(a, keyMsg(key)))
		if *calls != 0 || a.modal.Active() || a.merging {
			t.Fatalf("%s: %d merges, asks %v, merging %v", key, *calls, a.modal.Active(), a.merging)
		}
	}

	mergeColon(a, "")
	cmd := update(a, keyMsg("y"))
	if cmd == nil || *calls != 0 || !a.merging || a.flash != "Merging the PR…" {
		t.Fatalf("yes: command %v, %d merges, merging %v, flash %q", cmd != nil, *calls, a.merging, a.flash)
	}
	if msg, _ := mergeColon(a, ""); msg != "the merge is under way" {
		t.Errorf(":merge during the merge: %q", msg)
	}
	if msg := colon(a, "fix"); msg != "the merge is under way" {
		t.Errorf(":fix during the merge: %q", msg)
	}
	a.Update(cmd())
	if *calls != 1 || a.merging || a.flashLvl != chrome.LevelInfo ||
		a.flash != "Merged https://github.com/o/r/pull/9 into main by squash, as 1a2b3c4d5e. :q quits." {
		t.Errorf("after the merge: %d merges, merging %v, flash %q", *calls, a.merging, a.flash)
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
	a, _, calls := mergeApp(t, errors.New("merging https://github.com/o/r/pull/9: the base branch policy prohibits the merge"))
	a.Update(loopDoneMsg{})
	mergeColon(a, "")
	drain(a, update(a, keyMsg("y")))
	if *calls != 1 || a.merging || a.flashLvl != chrome.LevelError ||
		a.flash != "merge: merging https://github.com/o/r/pull/9: the base branch policy prohibits the merge" {
		t.Errorf("%d merges, merging %v, flash %q", *calls, a.merging, a.flash)
	}
	if a.detail == nil || a.detail.title != "merge refused" || a.detail.crumb != "merge" {
		t.Errorf("detail = %+v; want title merge refused, crumb merge", a.detail)
	}
	if msg, _ := mergeColon(a, ""); msg != "" || !a.modal.Active() {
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
	a := view(Options{Dir: f.dir, Foreground: true, Merge: merge})
	if msg, _ := mergeColon(a, ""); msg != "run K7QX has not ended: kingpin merges a PR only once a review finds it ready to merge" {
		t.Errorf("a running run: %q", msg)
	}
	f = newFixture(t).stoppedAtTheLimit()
	a = view(Options{Dir: f.dir, Foreground: true, Merge: merge, Resume: func(int) (string, error) { return "", nil }})
	a.Update(loopDoneMsg{})
	if msg, _ := mergeColon(a, ""); msg != "run K7QX has not ended: a PR is merged once a review finds it ready, and :resume 2 goes on with the run" {
		t.Errorf("a stopped run: %q", msg)
	}
	f = newFixture(t).shipRun()
	f.st.Ready, f.st.Reason = false, "canceled by a person"
	f.save()
	a = view(Options{Dir: f.dir, Foreground: true, Merge: merge})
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

// branchMergeFixture is a branch run that ended ready, with no PR and a
// primary checkout path.
func branchMergeFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t).shipRun()
	f.st.Publish = run.PublishBranch
	f.st.PR = nil
	f.st.Repo = "/src/repo"
	f.save()
	return f
}

// In a branch run, :merge asks about a merge commit kingpin pushes to
// origin's base, and says so while it merges.
func TestMergeABranchRunAsksThenMerges(t *testing.T) {
	f := branchMergeFixture(t)
	calls := 0
	a := New(Options{Dir: f.dir, Foreground: true,
		Merge: func() (string, error) {
			calls++
			f.st.Merged = &run.Merge{At: t0, Base: "main", Commit: "1a2b3c4d5e6f", Method: "merge"}
			f.st.Reason = "merged: kingpin/123-fix-login into main by merge, as 1a2b3c4d5e"
			f.save()
			return "Merged kingpin/123-fix-login into main by merge, as 1a2b3c4d5e.", nil
		}})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if msg, _ := mergeColon(a, ""); msg != "the loop has not returned yet: try again in a moment" {
		t.Errorf(":merge while the loop runs: %q", msg)
	}
	a.Update(loopDoneMsg{})
	if !strings.Contains(a.outcome(), ":merge merges the branch") {
		t.Errorf("outcome %q; want :merge merges the branch", a.outcome())
	}
	if msg, _ := mergeColon(a, "x"); msg != ":merge takes nothing: a run with no pull request merges with a merge commit" {
		t.Errorf(":merge x: %q", msg)
	}
	if msg, _ := mergeColon(a, ""); msg != "" || !a.modal.Active() {
		t.Fatalf(":merge: error %q, asks %v", msg, a.modal.Active())
	}
	for _, line := range []string{
		"Merge kingpin/123-fix-login into main on origin? kingpin merges only",
		"def4567890, the commit round 2's review read, and pushes the merge",
		"commit to origin.",
	} {
		shows(t, a, line)
	}
	cmd := update(a, keyMsg("y"))
	if cmd == nil || calls != 0 || !a.merging || a.flash != "Merging the branch…" {
		t.Fatalf("yes: command %v, %d merges, merging %v, flash %q", cmd != nil, calls, a.merging, a.flash)
	}
	if msg, _ := mergeColon(a, ""); msg != "the merge is under way" {
		t.Errorf(":merge during the merge: %q", msg)
	}
	a.Update(cmd())
	if calls != 1 || a.merging || a.flashLvl != chrome.LevelInfo ||
		a.flash != "Merged kingpin/123-fix-login into main by merge, as 1a2b3c4d5e. :q quits." {
		t.Errorf("after the merge: %d merges, merging %v, flash %q", calls, a.merging, a.flash)
	}
}

// wrapAtSpaces measures cells, not bytes, breaks only at spaces (never at a
// hyphen), keeps a word longer than the width whole, and keeps each line of
// the text apart.
func TestWrapAtSpaces(t *testing.T) {
	for _, c := range []struct {
		name, text string
		width      int
		want       []string
	}{
		{"cells, not bytes", "é é", 3, []string{"é é"}},
		{"breaks at a space", "aa bb cc", 5, []string{"aa bb", "cc"}},
		{"not at a hyphen", "x --force-with-lease=a-b", 10, []string{"x", "--force-with-lease=a-b"}},
		{"a long word stays whole", "a bbbbbb c", 3, []string{"a", "bbbbbb", "c"}},
		{"lines stay apart", "a\nb", 10, []string{"a", "b"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := wrapAtSpaces(c.text, c.width); !slices.Equal(got, c.want) {
				t.Errorf("wrapAtSpaces(%q, %d) = %q, want %q", c.text, c.width, got, c.want)
			}
		})
	}
}

// A refused branch :merge opens the whole refusal, including the git command
// that puts origin's branch back, in a detail as well as the one-row flash.
func TestMergeRefusalOfABranchRunShowsWhole(t *testing.T) {
	f := branchMergeFixture(t)
	a := New(Options{Dir: f.dir, Foreground: true})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	const branch = "kingpin/123-fix-login-redirect-loop"
	const at = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const reviewed = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	s := fmt.Sprintf("origin's %s is at %s, and round %d's review read %s: kingpin merges only the code a review found ready. git push --force-with-lease=refs/heads/%s:%s origin %s:refs/heads/%s puts it back",
		branch, at[:10], 2, reviewed[:10], branch, at, reviewed, branch)
	a.Update(mergedMsg{err: errors.New(s)})
	if a.detail == nil || a.detail.title != "merge refused" || a.detail.crumb != "merge" {
		t.Fatalf("detail = %+v; want title merge refused, crumb merge", a.detail)
	}
	if a.flash != "merge: "+s {
		t.Errorf("flash = %q, want %q", a.flash, "merge: "+s)
	}
	_, cmd, ok := strings.Cut(s, "ready. ")
	if !ok {
		t.Fatalf("test refusal lacks the command: %q", s)
	}
	cmd, _, ok = strings.Cut(cmd, " puts it back")
	if !ok {
		t.Fatalf("test refusal lacks the command's end: %q", s)
	}
	rendered := strings.Join(screen(a), "\n")
	for _, tok := range strings.Fields(cmd) {
		if len(tok) >= 120 {
			t.Fatalf("command token %q is not shorter than 120 columns", tok)
		}
		if !strings.Contains(rendered, tok) {
			t.Errorf("screen does not show command token %q:\n%s", tok, rendered)
		}
	}
}

// Watching a branch run, :merge opens the commands that merge by hand.
func TestMergeABranchRunWatchShowsTheHandCommands(t *testing.T) {
	f := branchMergeFixture(t)
	a := f.app(false, 120, 40)
	msg, cmd := mergeColon(a, "")
	if msg != "" || cmd != nil {
		t.Errorf(":merge while watching: msg %q, cmd %v", msg, cmd)
	}
	if a.detail == nil || a.detail.title != "merge by hand" || a.detail.crumb != "merge" {
		t.Fatalf("detail %+v", a.detail)
	}
	if a.flash != "a merge needs the view that runs the run's loop: the commands that merge by hand are open" {
		t.Errorf("flash %q", a.flash)
	}
	var lines []string
	for _, line := range a.detail.lines(200) {
		lines = append(lines, ansi.Strip(line))
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, flow.MergeByHand(f.st)) {
		t.Errorf("detail lacks the hand command %q:\n%s", flow.MergeByHand(f.st), joined)
	}
	if !strings.Contains(joined, "/src/repo") {
		t.Errorf("detail lacks the primary checkout path:\n%s", joined)
	}
	for _, line := range lines {
		if strings.Contains(line, "gh ") {
			t.Errorf("a branch merge-by-hand line names gh: %q", line)
		}
	}
}

// A branch run that has not ended names the branch and the way on.
func TestMergeRefusesABranchRunNotEnded(t *testing.T) {
	f := newFixture(t).stoppedAtTheLimit()
	f.st.Publish = run.PublishBranch
	f.st.PR = nil
	f.save()
	a := New(Options{Dir: f.dir, Foreground: true, Merge: func() (string, error) { return "", nil }, Resume: func(int) (string, error) { return "", nil }})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(loopDoneMsg{})
	if msg, _ := mergeColon(a, ""); msg != "run K7QX has not ended: a branch is merged once a review finds it ready, and :resume 2 goes on with the run" {
		t.Errorf("a stopped branch run: %q", msg)
	}
}

// A branch run that is already merged refuses :merge with CanMerge's text.
func TestMergeRefusesAMergedBranchRun(t *testing.T) {
	f := branchMergeFixture(t)
	f.st.Merged = &run.Merge{At: t0, Base: "main", Commit: "1a2b3c4d5e6f", Method: "merge"}
	f.st.Reason = "merged: kingpin/123-fix-login into main by merge, as 1a2b3c4d5e"
	f.save()
	a := New(Options{Dir: f.dir, Foreground: true, Merge: func() (string, error) { return "", nil }})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(loopDoneMsg{})
	if msg, _ := mergeColon(a, ""); msg != "run K7QX is merged: kingpin/123-fix-login went into main on origin, as 1a2b3c4d5e" {
		t.Errorf(":merge on a merged branch run: %q", msg)
	}
}

// localMergeFixture is a local run that ended ready, with no PR and a
// primary checkout path.
func localMergeFixture(t *testing.T) *fixture {
	t.Helper()
	f := branchMergeFixture(t)
	f.st.Publish = run.PublishLocal
	f.save()
	return f
}

// In a local run, :merge asks whether to move the local base, naming the
// worktree that fast-forwards it when one has it checked out, and refuses
// before asking when the worktrees cannot be listed.
func TestMergeALocalRunAsksThenMerges(t *testing.T) {
	f := localMergeFixture(t)
	calls := 0
	var checkout func() (string, error)
	a := New(Options{Dir: f.dir, Foreground: true,
		BaseCheckout: func() (string, error) { return checkout() },
		Merge: func() (string, error) {
			calls++
			f.st.Merged = &run.Merge{At: t0, Base: "main", Commit: "1a2b3c4d5e6f", Method: "merge"}
			f.st.Reason = "merged: kingpin/123-fix-login into main by merge, as 1a2b3c4d5e"
			f.save()
			return "Merged kingpin/123-fix-login into main by merge, as 1a2b3c4d5e.", nil
		}})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	checkout = func() (string, error) { return "/src/repo", nil }
	if msg, _ := mergeColon(a, ""); msg != "the loop has not returned yet: try again in a moment" {
		t.Errorf(":merge while the loop runs: %q", msg)
	}
	a.Update(loopDoneMsg{})
	if msg, _ := mergeColon(a, ""); msg != "" || !a.modal.Active() {
		t.Fatalf(":merge: error %q, asks %v", msg, a.modal.Active())
	}
	const ffQuestion = "Merge kingpin/123-fix-login into main? kingpin merges only def4567890, the commit round 2's review read, and fast-forwards main in /src/repo to the merge commit."
	if got := a.modal.Prompt(); got != ffQuestion {
		t.Errorf("fast-forward prompt = %q, want %q", got, ffQuestion)
	}
	if got := a.modal.Prompt(); strings.Contains(got, "origin") || strings.Contains(got, "push") {
		t.Errorf("the local merge prompt names origin or push: %q", got)
	}
	for _, line := range []string{
		"Merge kingpin/123-fix-login into main? kingpin merges only",
		"def4567890, the commit round 2's review read, and fast-forwards",
		"in /src/repo to the merge commit.",
	} {
		shows(t, a, line)
	}
	// Enter with the focus untouched (Cancel) merges nothing.
	drain(a, update(a, keyMsg("enter")))
	if calls != 0 || a.modal.Active() || a.merging {
		t.Fatalf("enter: %d merges, asks %v, merging %v", calls, a.modal.Active(), a.merging)
	}

	checkout = func() (string, error) { return "", nil }
	if msg, _ := mergeColon(a, ""); msg != "" || !a.modal.Active() {
		t.Fatalf(":merge without a checkout: error %q, asks %v", msg, a.modal.Active())
	}
	const moveQuestion = "Merge kingpin/123-fix-login into main? kingpin merges only def4567890, the commit round 2's review read, and moves main to the merge commit."
	if got := a.modal.Prompt(); got != moveQuestion {
		t.Errorf("move prompt = %q, want %q", got, moveQuestion)
	}
	drain(a, update(a, keyMsg("esc")))
	if calls != 0 || a.modal.Active() {
		t.Fatalf("esc: %d merges, asks %v", calls, a.modal.Active())
	}

	checkout = func() (string, error) { return "", errors.New("worktrees boom") }
	if msg, _ := mergeColon(a, ""); msg != "listing the worktrees to merge into main failed: worktrees boom" || a.modal.Active() {
		t.Errorf(":merge with a worktrees error: error %q, asks %v", msg, a.modal.Active())
	}

	checkout = func() (string, error) { return "/src/repo", nil }
	if msg, _ := mergeColon(a, ""); msg != "" || !a.modal.Active() {
		t.Fatalf(":merge: error %q, asks %v", msg, a.modal.Active())
	}
	cmd := update(a, keyMsg("y"))
	if cmd == nil || calls != 0 || !a.merging || a.flash != "Merging the branch…" {
		t.Fatalf("yes: command %v, %d merges, merging %v, flash %q", cmd != nil, calls, a.merging, a.flash)
	}
	a.Update(cmd())
	if calls != 1 || a.merging || a.flashLvl != chrome.LevelInfo ||
		a.flash != "Merged kingpin/123-fix-login into main by merge, as 1a2b3c4d5e. :q quits." {
		t.Errorf("after the merge: %d merges, merging %v, flash %q", calls, a.merging, a.flash)
	}
}

// Without a BaseCheckout callback, a local run's :merge asks the question
// that moves the base, not the one that names a worktree.
func TestMergeALocalRunWithNoBaseCheckout(t *testing.T) {
	f := localMergeFixture(t)
	a := New(Options{Dir: f.dir, Foreground: true, Merge: func() (string, error) { return "", nil }})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	a.Update(loopDoneMsg{})
	if msg, _ := mergeColon(a, ""); msg != "" || !a.modal.Active() {
		t.Fatalf(":merge: error %q, asks %v", msg, a.modal.Active())
	}
	const moveQuestion = "Merge kingpin/123-fix-login into main? kingpin merges only def4567890, the commit round 2's review read, and moves main to the merge commit."
	if got := a.modal.Prompt(); got != moveQuestion {
		t.Errorf("prompt = %q, want %q", got, moveQuestion)
	}
}

// Watching a local run, :merge opens the commands that merge the local
// branch by hand, with no gh, origin or push.
func TestMergeALocalRunWatchShowsTheHandCommands(t *testing.T) {
	f := localMergeFixture(t)
	a := f.app(false, 120, 40)
	msg, cmd := mergeColon(a, "")
	if msg != "" || cmd != nil {
		t.Errorf(":merge while watching: msg %q, cmd %v", msg, cmd)
	}
	if a.detail == nil || a.detail.title != "merge by hand" || a.detail.crumb != "merge" {
		t.Fatalf("detail %+v", a.detail)
	}
	if a.flash != "a merge needs the view that runs the run's loop: the commands that merge by hand are open" {
		t.Errorf("flash %q", a.flash)
	}
	var lines []string
	for _, line := range a.detail.lines(200) {
		lines = append(lines, ansi.Strip(line))
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "git checkout main && git merge --no-ff "+reviewedSHA) {
		t.Errorf("detail lacks the local hand command:\n%s", joined)
	}
	if !strings.Contains(joined, "/src/repo") {
		t.Errorf("detail lacks the primary checkout path:\n%s", joined)
	}
	for _, line := range lines {
		for _, bad := range []string{"gh ", "origin", "push"} {
			if strings.Contains(line, bad) {
				t.Errorf("a local merge-by-hand line names %q: %q", bad, line)
			}
		}
	}
}
