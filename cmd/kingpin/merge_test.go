package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/tui"
)

// shipToReady ships a local issue to a ready verdict in round 1, and returns
// the run.
func shipToReady(t *testing.T) (*run.Dir, *run.State) {
	t.Helper()
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s"); code != 0 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Reviewed == "" {
		t.Fatalf("status %s, ready %v, reviewed %q: %s", st.Status, st.Ready, st.Reviewed, st.Reason)
	}
	return dir, st
}

// The view's :merge, in the process that ran the run, merges the PR as the
// ready review read it, by the person's default method on GitHub, with the
// branch kingpin made: origin's main gets the work, and the run records the
// merge, which status, watch and resume then show.
func TestTheViewMergesAReadyRun(t *testing.T) {
	e := newEnv(t)
	dir, st := shipToReady(t)
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	// The view's loop has returned: a loop on the ended run returns at once.
	returns := make(loopReturns, 1)
	fg := &foreground{ctx: t.Context(), dir: dir, deps: loopDeps(&github.Client{Slug: st.Slug}, nil), ui: returns}
	l, err := flow.New(dir, fg.deps)
	if err != nil {
		t.Fatal(err)
	}
	fg.mu.Lock()
	fg.start(l)
	fg.mu.Unlock()
	<-returns
	said, err := fg.merge()
	main := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
	what := "https://github.com/o/r/pull/1 into main by squash, as " + main[:10]
	if err != nil || said != "Merged "+what+"." {
		ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Fatalf("merge: %q, %v\ngh calls:\n%s", said, err, ghLog)
	}
	ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
	if want := "pr merge 1 --repo o/r --squash --match-head-commit " + st.Reviewed + " --delete-branch\n"; !strings.Contains(string(ghLog), want) {
		t.Errorf("gh was not called with %q:\n%s", want, ghLog)
	}
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "show", "main:feature.txt"); got == "" {
		t.Error("origin's main lacks feature.txt")
	}
	if refs := sh(t, e.primary, "git", "--git-dir", e.origin, "branch", "--list", st.Branch); refs != "" {
		t.Errorf("origin still has the branch: %q", refs)
	}

	st, err = dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready || st.Reason != "merged: "+what || st.Merged == nil || st.Merged.Commit != main {
		t.Errorf("the run: %s, ready %v, merged %+v: %s", st.Status, st.Ready, st.Merged, st.Reason)
	}
	// As the view closes, the run it reports is the merged one, not the
	// one its loop last held.
	if final, _ := fg.close(); final.Reason != "merged: "+what {
		t.Errorf("the view closes on a run whose reason is %q", final.Reason)
	}
	lock.Release()
	if code, out := kingpin(t, "status", "--run", st.Code); code != 0 || !strings.Contains(out, "merged: "+what) {
		t.Errorf("status: exit %d:\n%s", code, out)
	}
	if code, out := kingpin(t, "watch", "--run", st.Code, "--plain", "--no-follow"); code != 0 || !strings.Contains(out, "MERGE   a person merged "+what) {
		t.Errorf("watch: exit %d:\n%s", code, out)
	}
	// Nothing goes on with a merged run, and kingpin says nothing of --fix.
	if code, out := kingpin(t, "resume", "--run", st.Code); code != 1 || !strings.Contains(out, "has ended (merged: ") || strings.Contains(out, "--fix") {
		t.Errorf("resume: exit %d:\n%s", code, out)
	}
	if code, out := kingpin(t, "resume", "--run", st.Code, "--fix", "all"); code != 1 || !strings.Contains(out, "PR is merged (https://github.com/o/r/pull/1), so there is nothing to reopen") {
		t.Errorf("resume --fix: exit %d:\n%s", code, out)
	}
	if _, err := (&foreground{ctx: t.Context(), dir: dir, deps: fg.deps}).merge(); err == nil || !strings.Contains(err.Error(), "PR is merged") {
		t.Errorf("a second merge: %v", err)
	}
	if n := strings.Count(string(ghLog), "pr merge "); n != 1 {
		t.Errorf("gh merged %d times", n)
	}
}

// With the garbage collector off, the console must release the run's lock
// itself: a lock that is never released is still closed when its *os.File is
// collected, at a time nobody controls.
func TestTheConsoleReleasesTheLock(t *testing.T) {
	old := debug.SetGCPercent(-1)
	t.Cleanup(func() { debug.SetGCPercent(old) })
	newEnv(t)
	dir, _ := shipToReady(t)
	lock, err := dir.Lock()
	if err != nil {
		t.Fatalf("after the console ship, the run's lock is still held: %v", err)
	}
	lock.Release()
}

// A merge that has begun when the person leaves the view goes on, and the
// run records it: GitHub may have merged by then. One that has not begun is
// refused, and so is one while a loop runs.
func TestTheViewsMergeOutlastsTheView(t *testing.T) {
	newEnv(t)
	dir, st := shipToReady(t)
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	deps := loopDeps(&github.Client{Slug: st.Slug}, nil)
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	for name, c := range map[string]struct {
		fg   *foreground
		want string
	}{
		"a loop runs":       {&foreground{ctx: ctx, dir: dir, deps: deps, running: true}, "the run's loop has not returned yet"},
		"the view has gone": {&foreground{ctx: ctx, dir: dir, deps: deps, closed: true}, "the view is closing"},
	} {
		if _, err := c.fg.merge(); err == nil || err.Error() != c.want {
			t.Errorf("%s merge: %v, want %q", name, err, c.want)
		}
		if _, err := c.fg.colleagues(); err == nil || err.Error() != c.want {
			t.Errorf("%s colleagues: %v, want %q", name, err, c.want)
		}
	}

	gate := t.TempDir()
	t.Setenv("FAKE_MERGE_GATE", gate)
	fg := &foreground{ctx: ctx, dir: dir, deps: deps}
	type result struct {
		said string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		said, err := fg.merge()
		done <- result{said, err}
	}()
	// gh is merging: the person leaves the view, which cancels its context.
	waitForFile(t, filepath.Join(gate, "merging"))
	leave()
	if err := os.WriteFile(filepath.Join(gate, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || !strings.HasPrefix(r.said, "Merged https://github.com/o/r/pull/1 into main by squash") {
		t.Fatalf("the merge: %q, %v", r.said, r.err)
	}
	if st, err := dir.Load(); err != nil || st.Merged == nil {
		t.Errorf("the run does not record the merge: %v", err)
	}
	if _, err := fg.merge(); err == nil || err.Error() != "the view is closing" {
		t.Errorf("a merge after the view left: %v", err)
	}
}

// viewPump drives the view as Bubble Tea does: every command runs in a
// goroutine and its message is handed to Update from the test's goroutine.
type viewPump struct {
	msgs chan tea.Msg
}

func newViewPump(t *testing.T, app *tui.App) *viewPump {
	t.Helper()
	p := &viewPump{msgs: make(chan tea.Msg, 256)}
	p.goCmd(app.Init())
	return p
}

func (p *viewPump) goCmd(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				p.goCmd(c)
			}
			return
		}
		if msg != nil {
			p.msgs <- msg
		}
	}()
}

func (p *viewPump) update(app *tui.App, msg tea.Msg) {
	_, cmd := app.Update(msg)
	p.goCmd(cmd)
}

func (p *viewPump) wait(t *testing.T, app *tui.App, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		if cond() {
			return
		}
		select {
		case msg := <-p.msgs:
			p.update(app, msg)
		case <-deadline:
			t.Fatalf("%s: screen:\n%s", what, ansi.Strip(app.View().Content))
		}
	}
}

func (p *viewPump) typeKeys(app *tui.App, keys string) {
	for _, r := range keys {
		p.update(app, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// dialogText returns the text inside the confirm dialog on screen, or "" when
// there is no dialog.
func dialogText(screen string) string {
	rows := strings.Split(ansi.Strip(screen), "\n")
	top := -1
	for i, row := range rows {
		if strings.Contains(row, "<Confirm>") {
			top = i
			break
		}
	}
	if top < 0 {
		return ""
	}
	row := rows[top]
	titleAt := strings.Index(row, "<Confirm>")
	titleEnd := titleAt + len("<Confirm>")
	l := strings.LastIndex(row[:titleAt], "╭")
	r := strings.Index(row[titleEnd:], "╮")
	if l < 0 || r < 0 {
		return ""
	}
	r += titleEnd
	lCol := ansi.StringWidth(row[:l])
	rCol := ansi.StringWidth(row[:r])
	var pieces []string
	foundBottom := false
	for _, row := range rows[top+1:] {
		if ansi.Cut(row, lCol, lCol+1) == "╰" {
			foundBottom = true
			break
		}
		if strings.Contains(row, "Merge") && strings.Contains(row, "Cancel") {
			continue
		}
		pieces = append(pieces, ansi.Cut(row, lCol+1, rCol))
	}
	if !foundBottom {
		return ""
	}
	return strings.Join(strings.Fields(strings.Join(pieces, "\n")), " ")
}

// The view reads colleagues' comments again before :merge asks, so a comment
// written since the run's last read is named in the dialog, and the read
// comes before the merge on gh.log.
func TestTheViewReadsColleaguesBeforeItMerges(t *testing.T) {
	e := newEnv(t)
	dir, st := shipToReady(t)
	now := time.Now()
	dave := memberNode("comment-dave", "dave", "https://github.com/o/r/pull/1#issuecomment-dave", "please look at this", now.Add(-time.Hour))
	writeDiscussion(t, nil, nil, []map[string]any{dave}, nil)
	before, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	deps := loopDeps(&github.Client{Slug: st.Slug}, nil)
	fg := &foreground{ctx: t.Context(), dir: dir, deps: deps}
	app := tui.New(fg.viewOptions(func() {}))
	p := newViewPump(t, app)
	p.update(app, tea.WindowSizeMsg{Width: 120, Height: 40})
	go app.LoopDone(nil)
	p.wait(t, app, "the loop returned", func() bool {
		return strings.Contains(ansi.Strip(app.View().Content), "The run ended ready")
	})
	p.typeKeys(app, ":merge")
	p.update(app, tea.KeyPressMsg{Code: tea.KeyEnter})
	p.wait(t, app, "the merge dialog opens", func() bool {
		return dialogText(app.View().Content) != ""
	})
	wantDialog := "1 comment from a colleague is unanswered (C1 dave's comment). Merge PR #1 into main anyway? GitHub merges it only at " +
		st.Reviewed[:10] + ", the commit round 1's review read."
	if got := dialogText(app.View().Content); got != wantDialog {
		t.Errorf("dialog text:\n got %q\nwant %q", got, wantDialog)
	}
	p.typeKeys(app, "y")
	p.wait(t, app, "the merge succeeded", func() bool {
		return strings.Contains(ansi.Strip(app.View().Content), "Merged https://github.com/o/r/pull/1")
	})
	after, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
	if err != nil {
		t.Fatal(err)
	}
	rest := string(after[len(before):])
	graphAt := strings.Index(rest, "api graphql")
	mergeAt := strings.Index(rest, "pr merge ")
	if graphAt < 0 || mergeAt < 0 || graphAt > mergeAt {
		t.Errorf("after ship ended, gh calls were:\n%s\nwant the graphql read before pr merge", rest)
	}
}

// blockingGitHub's Discussion closes started, then blocks until its context ends.
type blockingGitHub struct {
	*github.Client
	started chan struct{}
}

func (b *blockingGitHub) Discussion(ctx context.Context, _ int) (github.Discussion, error) {
	close(b.started)
	<-ctx.Done()
	return github.Discussion{}, ctx.Err()
}

// Leaving the view stops the colleagues read, and leaves the record alone.
func TestLeavingTheViewStopsTheColleaguesRead(t *testing.T) {
	newEnv(t)
	dir, st := shipToReady(t)
	before, err := dir.ReadFile("colleagues.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	bg := &blockingGitHub{Client: &github.Client{Slug: st.Slug}, started: make(chan struct{})}
	fg := &foreground{ctx: ctx, dir: dir, deps: loopDeps(bg, nil)}
	done := make(chan error, 1)
	go func() {
		_, err := fg.colleagues()
		done <- err
	}()
	select {
	case <-bg.started:
	case <-time.After(30 * time.Second):
		t.Fatal("the read did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Errorf("colleagues after leaving: %v, want context canceled", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("colleagues did not stop when the view left")
	}
	after, err := dir.ReadFile("colleagues.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("the record changed when the read was stopped:\n%s\nwant\n%s", after, before)
	}
}

// waitForFile waits until path exists, as the state a fake reached.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
	}
}

// The view's cancel asks the loop to cancel the run, and says so.
func TestViewOptionsCancelPostsTheRequest(t *testing.T) {
	dir, err := run.Create(t.TempDir(), "r-cancel")
	if err != nil {
		t.Fatal(err)
	}
	fg := &foreground{ctx: t.Context(), dir: dir}
	said, err := fg.viewOptions(nil).Cancel()
	if want := "Ending the run: the loop stops the running turn first."; err != nil || said != want {
		t.Fatalf("cancel: %q, %v; want %q", said, err, want)
	}
	msgs, err := dir.Inbox()
	if err != nil || len(msgs) != 1 || msgs[0].Kind != run.MsgCancel {
		t.Errorf("inbox = %+v, %v; want one cancel", msgs, err)
	}
}

// viewOptions wires every view hook to the foreground loop, and leaves Leave
// to the caller.
func TestViewOptionsAreWired(t *testing.T) {
	dir, err := run.Create(t.TempDir(), "r-opts")
	if err != nil {
		t.Fatal(err)
	}
	left := 0
	fg := &foreground{ctx: t.Context(), dir: dir, running: true}
	opts := fg.viewOptions(func() { left++ })
	if opts.Dir != dir {
		t.Errorf("Dir = %v, want %v", opts.Dir, dir)
	}
	if !opts.Foreground {
		t.Error("Foreground = false, want true")
	}
	if opts.Leave == nil {
		t.Fatal("Leave is nil")
	}
	opts.Leave()
	if left != 1 {
		t.Errorf("Leave called %d times, want 1", left)
	}
	if opts.Fix == nil {
		t.Fatal("Fix is nil")
	}
	if opts.Resume == nil {
		t.Fatal("Resume is nil")
	}
	if opts.Merge == nil {
		t.Fatal("Merge is nil")
	}
	if opts.Colleagues == nil {
		t.Fatal("Colleagues is nil")
	}
	const want = "the run's loop has not returned yet"
	if _, err := opts.Fix(nil, ""); err == nil || err.Error() != want {
		t.Errorf("Fix: %v, want %q", err, want)
	}
	if _, err := opts.Resume(0); err == nil || err.Error() != want {
		t.Errorf("Resume: %v, want %q", err, want)
	}
	if _, err := opts.Merge(); err == nil || err.Error() != want {
		t.Errorf("Merge: %v, want %q", err, want)
	}
	if _, err := opts.Colleagues(); err == nil || err.Error() != want {
		t.Errorf("Colleagues: %v, want %q", err, want)
	}
}

// The view's colleagues read needs the run's run.json; a broken one is an error
// before any read, with an empty record.
func TestTheViewsColleaguesReadNeedsTheRun(t *testing.T) {
	dir, err := run.Create(t.TempDir(), "r-bad")
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteFile("run.json", []byte("not json")); err != nil {
		t.Fatal(err)
	}
	fg := &foreground{ctx: t.Context(), dir: dir}
	rec, err := fg.colleagues()
	if err == nil {
		t.Fatal("colleagues succeeded on a broken run.json")
	}
	if len(rec.Items) != 0 || len(rec.Requests) != 0 || !rec.At.IsZero() || len(rec.IDs) != 0 {
		t.Errorf("record = %+v, want empty", rec)
	}
}

// The view's cancel says why it could not post the request, and says nothing
// else.
func TestViewOptionsCancelSaysWhyItFailed(t *testing.T) {
	dir, err := run.Create(t.TempDir(), "r-cancel")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir.File("inbox")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir.File("inbox"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	fg := &foreground{ctx: t.Context(), dir: dir}
	said, err := fg.viewOptions(nil).Cancel()
	if err == nil {
		t.Fatal("cancel succeeded with a file where inbox should be")
	}
	if said != "" {
		t.Errorf("cancel said %q, want empty", said)
	}
}

// A view whose context is already canceled refuses the colleagues read before
// loading the run.
func TestTheViewsColleaguesReadRefusesACanceledView(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dir, err := run.Create(t.TempDir(), "r-canceled")
	if err != nil {
		t.Fatal(err)
	}
	fg := &foreground{ctx: ctx, dir: dir}
	rec, err := fg.colleagues()
	if err == nil || err.Error() != "the view is closing" {
		t.Errorf("colleagues: %v, want the view is closing", err)
	}
	if len(rec.Items) != 0 || len(rec.Requests) != 0 || !rec.At.IsZero() || len(rec.IDs) != 0 {
		t.Errorf("record = %+v, want empty", rec)
	}
}
