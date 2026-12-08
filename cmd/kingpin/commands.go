package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/tui"
)

var roles = []string{profile.Lead, profile.Sidekick, profile.Reviewer}

func cmdStatus(_ context.Context, args []string) int {
	fs := newFlags("status")
	runID := fs.String("run", "", "Any part of the run's ID (default $KINGPIN_RUN, else every run)")
	all := fs.Bool("all", false, "List every run, even when $KINGPIN_RUN names one")
	if pos, err := parse(fs, args); err != nil {
		return parsed(err)
	} else if len(pos) > 0 {
		return usageError("status", "name the run with --run")
	}
	paint := console.Plain
	if styled(isTerminal(os.Stdout), os.Getenv) {
		paint = console.ANSI
	}
	if *all || (*runID == "" && os.Getenv("KINGPIN_RUN") == "") {
		return listRuns(os.Stdout, paint)
	}
	dir, err := findRun(*runID)
	if err != nil {
		return errf("status", "%v", err)
	}
	st, err := dir.Load()
	if err != nil {
		return errf("status", "%v", err)
	}
	showRun(os.Stdout, dir, st, paint)
	return 0
}

// listRuns lists every run, the newest first. A run still going stands out
// by its status's color, and a run that has ended is dim.
func listRuns(w io.Writer, paint console.Painter) int {
	ids, err := run.List(run.Root())
	if err != nil {
		return errf("status", "%v", err)
	}
	if len(ids) == 0 {
		fmt.Fprintf(w, "no runs under %s\n", run.Root())
		return 0
	}
	g := &grid{paint: paint}
	var head []piece
	for _, h := range []string{"RUN", "STATUS", "STEP", "ROUND", "LOOP", "LAST EVENT"} {
		head = append(head, g.cell(h, console.StyleBold))
	}
	g.row(head...)
	for _, id := range slices.Backward(ids) {
		dir, err := run.Open(run.Root(), id)
		if err != nil {
			continue
		}
		st, err := dir.Load()
		if err != nil {
			g.row(g.cell(id, console.StyleNone), g.cell("?", console.StyleRed), piece{}, piece{}, piece{}, g.cell(err.Error(), console.StyleRed))
			continue
		}
		pid := dir.LoopPID()
		last := "-"
		if e, ok := lastEvent(dir); ok {
			last = console.Since(e.Time)
		}
		text := console.StyleNone
		if st.Status == run.Ended {
			text = console.StyleDim
		}
		g.row(g.cell(id, text), g.cell(st.Status, statusStyle(st, pid)), g.cell(st.Step, text), g.cell(fmt.Sprint(st.Round), text),
			g.cell(loopText(pid), loopStyle(st, pid)), g.cell(last, console.StyleDim))
	}
	g.write(w)
	return 0
}

// statusStyle colors a run's status by what it asks of a person: nothing
// while a loop runs it, an answer when it waits, a resume when it stopped
// or its loop died. An ended run is green when its PR is ready to merge, and
// red when it ended without.
func statusStyle(st *run.State, loopPID int) console.Style {
	switch {
	case st.Status == run.Ended && st.Ready:
		return console.StyleGreen
	case st.Status == run.Ended:
		return console.StyleRed
	case st.Status == run.Waiting:
		return console.StyleAsk
	case st.Status == run.Stopped, loopPID == 0:
		return console.StyleYellow
	}
	return console.StyleStep
}

// loopStyle colors the loop's PID green, and the absence of a loop yellow
// while the run has not ended: kingpin resume has to go on with it.
func loopStyle(st *run.State, loopPID int) console.Style {
	switch {
	case loopPID != 0:
		return console.StyleGreen
	case st.Status == run.Ended:
		return console.StyleDim
	}
	return console.StyleYellow
}

func loopText(pid int) string {
	switch {
	case pid > 0:
		return fmt.Sprintf("pid %d", pid)
	case pid < 0:
		return "running"
	}
	return "-"
}

// showRun shows a run: what it works on, where it stands, its roles and
// what they have cost, its last event, and how to open each role's session.
func showRun(w io.Writer, dir *run.Dir, st *run.State, paint console.Painter) {
	g := &grid{paint: paint}
	plain := func(s string) piece { return g.cell(s, console.StyleNone) }
	dim := func(s string) piece { return g.cell(s, console.StyleDim) }
	row := func(k string, v ...piece) { g.row(g.cell(k, console.StyleBold), join(v...)) }
	roleRow := func(role, k string, v ...piece) { g.row(g.cell(k, console.RoleStyle(role)), join(v...)) }
	pid := dir.LoopPID()
	row("run", plain(st.ID), dim(" ("+st.Kind+")"))
	status := []piece{g.cell(st.Status, statusStyle(st, pid))}
	if st.Reason != "" {
		status = append(status, plain(": "+st.Reason))
	}
	row("status", status...)
	row("loop", g.cell(loopText(pid), loopStyle(st, pid)))
	if st.Issue != nil {
		if st.Issue.Local {
			row("issue", plain(st.Issue.Title), dim(fmt.Sprintf(" (local, in %s)", dir.File("issue.md"))))
		} else {
			row("issue", plain(st.Issue.Title+" "), g.cell(st.Issue.URL, console.StyleBlue))
		}
	}
	if st.PR != nil {
		row("pr", g.cell(st.PR.URL, console.StyleBlue))
	}
	row("worktree", plain(st.Worktree), dim(", branch "), plain(st.Branch))
	row("step", g.cell(st.Step, console.StyleStep),
		plain(fmt.Sprintf(", round %d; %d turns, %d delegations, %d check fixes in a row", st.Round, st.Turns, st.Tasks, st.CheckFixes)))
	for _, role := range roles {
		if b := st.Bindings.Of(role); b != nil {
			use := piece{}
			if u, ok := st.Usage[role]; ok {
				use = dim("; used " + console.Usage(u))
			}
			roleRow(role, role, plain(b.String()), use)
		}
	}
	row("prompts", plain(st.Prompts))
	l := st.Limits
	row("limits", dim(fmt.Sprintf("max-rounds %d, block-on %s, max-check-fixes %d, max-tasks %d, checks-settle %s, checks-wait %s",
		l.MaxRounds, l.BlockOn, l.MaxCheckFixes, l.MaxTasks, l.ChecksSettle, l.ChecksWait)))
	if st.Unattended {
		row("", g.cell("unattended: the lead decides the questions it marks cheap to undo", console.StyleYellow))
	}
	if t := st.Turn; t != nil && !t.Finished {
		row("turn", plain(fmt.Sprintf("%d, the ", t.N)), g.cell(t.Role, console.RoleStyle(t.Role)), plain("'s: "+t.Purpose))
	}
	if e, ok := lastEvent(dir); ok {
		line := console.RenderWith(e, 0, paint)
		row("last", piece{text: console.Render(e, 0, false), painted: line}, dim(" ("+console.Since(e.Time)+")"))
	}
	if st.Waiting != nil {
		row("waiting", g.cell(fmt.Sprintf("on question set %d: kingpin answer --run %s, or at the console", st.Waiting.N, st.ID), console.StyleAsk))
	}
	if sessions, err := dir.Sessions(); err == nil {
		for _, role := range roles {
			s, ok := sessions[role]
			b := st.Bindings.Of(role)
			if !ok || b == nil || !s.Established {
				continue
			}
			sess, err := harness.Open(harness.Spec{Profile: b.Profile, Dir: st.Worktree, ID: s.ID, Established: true})
			if err != nil {
				continue
			}
			note := piece{}
			if role == profile.Reviewer {
				note = dim(fmt.Sprintf(" (round %d's review)", s.Round))
			}
			roleRow(role, role+" session", plain(fmt.Sprintf("cd %s && %s", shellQuote(st.Worktree), strings.Join(sess.ResumeArgs(), " "))), note)
		}
	}
	g.write(w)
	if st.Waiting != nil {
		fmt.Fprintf(w, "\n%s\n%s\n", paint("The lead asks:", console.StyleAsk), flow.RenderQuestions(st.Waiting))
	}
	switch {
	case st.Status == run.Ended:
	case pid == 0:
		fmt.Fprintf(w, "\n%s\n", paint(fmt.Sprintf("No loop is running: kingpin resume --run %s goes on.", st.ID), console.StyleYellow))
	}
	fmt.Fprintf(w, "\n%s\n", paint("Open a session only while that role has no turn running: two processes would write to one session.", console.StyleDim))
}

// lastEvent reads the last event in events.jsonl, from the end of the file.
func lastEvent(dir *run.Dir) (harness.Event, bool) {
	f, err := os.Open(dir.File("events.jsonl"))
	if err != nil {
		return harness.Event{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return harness.Event{}, false
	}
	const tail = 256 * 1024
	off := max(fi.Size()-tail, 0)
	b := make([]byte, fi.Size()-off)
	if _, err := f.ReadAt(b, off); err != nil && !errors.Is(err, io.EOF) {
		return harness.Event{}, false
	}
	lines := bytes.Split(b, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var e harness.Event
		if json.Unmarshal(lines[i], &e) == nil && e.Kind != "" {
			return e, true
		}
	}
	return harness.Event{}, false
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`;&|<>()*?[]#~!{}") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func cmdWatch(ctx context.Context, args []string) int {
	fs := newFlags("watch")
	runID := fs.String("run", "", runUsage)
	role := fs.String("role", "", "Print only this role's lines: lead, sidekick or reviewer")
	noFollow := fs.Bool("no-follow", false, "Print the events so far as lines, then exit")
	plain := fs.Bool("plain", false, "Print one line per event, not the full-screen view")
	if pos, err := parse(fs, args); err != nil {
		return parsed(err)
	} else if len(pos) > 0 {
		return usageError("watch", "name the run with --run")
	}
	if *role != "" && !slices.Contains(roles, *role) {
		return usageError("watch", "--role takes one of %s", strings.Join(roles, ", "))
	}
	dir, err := findRun(*runID)
	if err != nil {
		return errf("watch", "%v", err)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !*plain && !*noFollow && *role == "" && canView(isTerminal(os.Stdin), isTerminal(os.Stdout), os.Getenv) {
		return watchView(ctx, dir)
	}
	width := 0
	if isTerminal(os.Stdout) {
		if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			width = w
		}
	}
	color := styled(isTerminal(os.Stdout), os.Getenv)
	return follow(ctx, dir, os.Stdout, *role, width, color, !*noFollow, 250*time.Millisecond)
}

// watchView opens the full-screen view on a run, whether a loop runs it or
// not, until the person leaves it.
func watchView(ctx context.Context, dir *run.Dir) int {
	ui := tui.New(tui.Options{
		Dir: dir,
		Cancel: func() (string, error) {
			said, _, err := cancelRun(ctx, dir, io.Discard)
			return said, err
		},
	})
	if err := ui.Run(ctx); err != nil {
		return errf("watch", "the full-screen view failed: %v; --plain prints lines instead", err)
	}
	return 0
}

// follow prints the run's events, from the start, one line each, styled
// with color; following, it waits for more until the run ends or ctx is
// done.
func follow(ctx context.Context, dir *run.Dir, w io.Writer, role string, width int, color, following bool, poll time.Duration) int {
	var off int64
	var partial []byte
	for {
		ended := false
		if f, err := os.Open(dir.File("events.jsonl")); err == nil {
			if _, err := f.Seek(off, io.SeekStart); err == nil {
				data, _ := io.ReadAll(f)
				off += int64(len(data))
				data = append(partial, data...)
				i := bytes.LastIndexByte(data, '\n')
				partial = append([]byte(nil), data[i+1:]...)
				for _, l := range bytes.Split(data[:max(i, 0)], []byte("\n")) {
					var e harness.Event
					if json.Unmarshal(l, &e) != nil || e.Kind == "" {
						continue
					}
					ended = ended || e.Kind == flow.KindEnded
					if role != "" && e.Role != role {
						continue
					}
					if line := console.Render(e, width, color); line != "" {
						fmt.Fprintln(w, line)
					}
				}
			}
			f.Close()
		}
		if !following || ended {
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(poll):
		}
	}
}

func cmdSteer(_ context.Context, args []string) int {
	fs := newFlags("steer")
	runID := fs.String("run", "", runUsage)
	to := fs.String("to", profile.Lead, "The role the message is for: lead or sidekick")
	pos, err := parse(fs, args)
	if err != nil {
		return parsed(err)
	}
	text := strings.TrimSpace(strings.Join(pos, " "))
	if text == "" {
		return usageError("steer", "give the message")
	}
	dir, err := findRun(*runID)
	if err != nil {
		return errf("steer", "%v", err)
	}
	st, err := dir.Load()
	if err != nil {
		return errf("steer", "%v", err)
	}
	switch {
	case st.Status == run.Ended:
		return errf("steer", "run %s has ended: %s", st.ID, st.Reason)
	case *to == profile.Reviewer:
		return errf("steer", "the reviewer takes no messages: a review a person steered is no longer an independent sample")
	case *to == profile.Sidekick && st.Bindings.Sidekick == nil:
		return errf("steer", "run %s has no sidekick", st.ID)
	case *to != profile.Lead && *to != profile.Sidekick:
		return usageError("steer", "--to takes lead or sidekick")
	}
	if err := dir.Post(run.Message{Kind: run.MsgSteer, To: *to, Text: text}); err != nil {
		return errf("steer", "%v", err)
	}
	switch t := st.Turn; {
	case dir.LoopPID() == 0:
		fmt.Printf("No loop is running run %s: the message waits for kingpin resume, at the top of the %s's next turn.\n", st.ID, *to)
	case t != nil && !t.Finished && t.Role == *to:
		fmt.Printf("The %s's running turn stops, and goes on with your message.\n", *to)
	default:
		fmt.Printf("The message waits at the top of the %s's next turn.\n", *to)
	}
	return 0
}

func cmdAnswer(_ context.Context, args []string) int {
	fs := newFlags("answer")
	runID := fs.String("run", "", runUsage)
	file := fs.String("file", "", "Read the answers from a file, in the editor's format; - reads standard input")
	defaults := fs.Bool("defaults", false, "Take the lead's recommendation on every open question")
	if pos, err := parse(fs, args); err != nil {
		return parsed(err)
	} else if len(pos) > 0 {
		return usageError("answer", "name the run with --run")
	}
	if *defaults && *file != "" {
		return usageError("answer", "--defaults or --file, not both")
	}
	dir, err := findRun(*runID)
	if err != nil {
		return errf("answer", "%v", err)
	}
	st, err := dir.Load()
	if err != nil {
		return errf("answer", "%v", err)
	}
	p := st.Waiting
	if st.Status == run.Ended || p == nil {
		return errf("answer", "run %s waits on no questions", st.ID)
	}
	var answers []run.Answer
	switch {
	case *defaults:
		answers = defaultAnswers(p)
	case *file != "":
		text, err := readInput(*file)
		if err != nil {
			return errf("answer", "%v", err)
		}
		if answers, err = parseAnswers(p, text); err != nil {
			return errf("answer", "%s: %v", *file, err)
		}
		if answers == nil {
			return errf("answer", "%s holds no answers", *file)
		}
	default:
		if !isTerminal(os.Stdin) {
			return errf("answer", "$EDITOR needs a terminal: pass --file or --defaults")
		}
		text, err := edit(st.Repo, "answers.md", answersTemplate(p))
		if err != nil {
			return errf("answer", "%v", err)
		}
		answers, err = parseAnswers(p, text)
		if err != nil {
			draft := dir.File(fmt.Sprintf("answers-%d.draft.md", p.N))
			if werr := dir.WriteFile(fmt.Sprintf("answers-%d.draft.md", p.N), []byte(text)); werr == nil {
				return errf("answer", "%v\nWhat you wrote is in %s: fix it and run kingpin answer --run %s --file %s", err, draft, st.ID, draft)
			}
			return errf("answer", "%v", err)
		}
		if answers == nil {
			fmt.Println("No answers sent.")
			return 1
		}
	}
	if err := dir.Post(run.Message{Kind: run.MsgAnswers, Questions: p.N, Answers: answers}); err != nil {
		return errf("answer", "%v", err)
	}
	if dir.LoopPID() == 0 {
		fmt.Printf("Sent %d answer(s). No loop is running: kingpin resume --run %s delivers them.\n", len(answers), st.ID)
	} else {
		fmt.Printf("Sent %d answer(s) to the lead.\n", len(answers))
	}
	return 0
}

func cmdCancel(ctx context.Context, args []string) int {
	fs := newFlags("cancel")
	runID := fs.String("run", "", runUsage)
	if pos, err := parse(fs, args); err != nil {
		return parsed(err)
	} else if len(pos) > 0 {
		return usageError("cancel", "name the run with --run")
	}
	dir, err := findRun(*runID)
	if err != nil {
		return errf("cancel", "%v", err)
	}
	said, byLoop, err := cancelRun(ctx, dir, os.Stderr)
	if err != nil {
		return errf("cancel", "%v", err)
	}
	fmt.Println(said)
	if byLoop {
		return waitEnded(ctx, dir)
	}
	return 0
}

// cancelRun ends a run, and says what it did. When a loop runs the run, it
// asks the loop, which stops the running turn and then ends the run: byLoop
// is true. When none does, it ends the run itself, after stopping the worker
// a loop that died left behind; it writes to warn when that fails.
func cancelRun(ctx context.Context, dir *run.Dir, warn io.Writer) (said string, byLoop bool, err error) {
	st, err := dir.Load()
	if err != nil {
		return "", false, err
	}
	if st.Status == run.Ended {
		return fmt.Sprintf("Run %s has already ended: %s", st.ID, st.Reason), false, nil
	}
	lock, err := dir.Lock()
	var locked *run.LockedError
	if errors.As(err, &locked) {
		// A loop runs it: it ends the run when it reads the request.
		if err := dir.Post(run.Message{Kind: run.MsgCancel}); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("Asked the loop (pid %d) to end run %s.", locked.PID, st.ID), true, nil
	}
	if err != nil {
		return "", false, err
	}
	defer lock.Release()
	if st, err = dir.Load(); err != nil {
		return "", false, err
	}
	if t := st.Turn; t != nil && !t.Finished && t.Proc != nil {
		// The worker a loop that died left behind.
		if err := harness.StopProc(*t.Proc, harness.DefaultStopGrace); err != nil {
			fmt.Fprintf(warn, "kingpin cancel: stopping the %s's worker (pid %d): %v\n", t.Role, t.Proc.PID, err)
		}
	}
	reason := "canceled by a person"
	st.Status, st.Reason, st.Ended, st.Waiting = run.Ended, reason, time.Now(), nil
	if err := dir.Save(st); err != nil {
		return "", false, err
	}
	// Filed where the run stands, as a loop files its own events.
	place := func(e harness.Event) harness.Event {
		e.Step, e.Round = st.Step, st.Round
		if st.Task != nil {
			e.Task = st.Task.N
		}
		return e
	}
	_ = dir.Event(place(harness.Event{Kind: flow.KindEnded, Text: reason}))
	d := flow.Defaults(nil)
	why := flow.RemoveWorktreeIfDone(ctx, st, d.Git, d.RemoveWorktree)
	_ = dir.Event(place(harness.Event{Kind: flow.KindInfo, Text: why}))
	return fmt.Sprintf("Run %s ended: %s.\n%s", st.ID, reason, why), false, nil
}

// waitEnded waits, up to a minute, for a loop to end the run, which stops the
// running turn first.
func waitEnded(ctx context.Context, dir *run.Dir) int {
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if st, err := dir.Load(); err == nil && st.Status == run.Ended {
			fmt.Printf("Run %s ended: %s.\n", st.ID, st.Reason)
			return 0
		}
		select {
		case <-ctx.Done():
			return 1
		case <-time.After(250 * time.Millisecond):
		}
	}
	fmt.Println("The loop has not ended the run yet: kingpin status shows when it does.")
	return 0
}
