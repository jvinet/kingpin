package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jvinet/kingpin/internal/console"
	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/notify"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/tui"
)

func cmdShip(ctx context.Context, args []string) int {
	fs := newFlags("ship")
	plain := fs.Bool("plain", false, plainUsage)
	var rf roleFlags
	var lf limitFlags
	rf.add(fs)
	lf.add(fs)
	file := fs.String("file", "", "Read the issue from a file; - reads standard input")
	base := fs.String("base", "", "The base branch (default: origin's HEAD, or the checked-out one)")
	publish := fs.String("publish", "", publishUsage)
	branch := fs.String("branch", "", "The new branch (default kingpin/<issue>-<title>)")
	worktree := fs.String("worktree", "", "The worktree (default ../<repo>-<issue>-<title>)")
	pos, err := parse(fs, args)
	if err != nil {
		return parsed(err)
	}
	if len(pos) > 1 || (len(pos) == 1 && *file != "") {
		return usageError("ship", "give one issue, or --file, not both")
	}
	cfg, err := profile.Load(profile.ConfigPath())
	if err != nil {
		return errf("ship", "%v", err)
	}
	bindings, prompts, err := rf.bind(cfg)
	if err != nil {
		return errf("ship", "%v", err)
	}
	limits, err := runLimits(cfg, &lf)
	if err != nil {
		return errf("ship", "%v", err)
	}
	primary, err := primaryCheckout(ctx)
	if err != nil {
		return errf("ship", "%v", err)
	}
	w, err := shipWay(ctx, primary, *publish)
	if err != nil {
		var ue usageErr
		if errors.As(err, &ue) {
			return usageError("ship", "%s", ue.msg)
		}
		return errf("ship", "%v", err)
	}
	var gh flow.GitHub
	in := flow.ShipInput{
		Root: run.Root(), Primary: primary, Base: *base,
		Bindings: bindings, Prompts: prompts, Limits: limits, Unattended: lf.unattended,
		Branch: *branch, Worktree: *worktree, Now: time.Now(),
		Publish: w.publish, PublishWhy: w.why, Origin: w.origin,
	}
	var slug string
	if w.publish == run.PublishPR {
		client, err := github.New(ctx, primary)
		if err != nil {
			return errf("ship", "%v", err)
		}
		gh, slug = client, client.Slug
		in.Slug = client.Slug
		if in.Base == "" {
			in.Base = client.DefaultBranch
		}
	} else {
		if len(pos) == 1 {
			return usageError("ship", "issue numbers need a GitHub repository, and this run opens no pull request: write the issue in a file and pass --file, or leave both out to write it in your editor")
		}
		if w.publish == run.PublishLocal {
			base, why, err := localBase(ctx, primary, *base)
			if err != nil {
				return errf("ship", "%v", err)
			}
			in.Base, in.BaseWhy = base, why
		} else if in.Base == "" {
			head, err := git.Repo{Dir: primary}.RemoteHead(ctx)
			if err != nil {
				return errf("ship", "%v", err)
			}
			if head == "" {
				return errf("ship", "origin (%s) has no HEAD to name its default branch: name the base branch with --base", w.origin)
			}
			in.Base = head
		}
		if err := (git.Repo{Dir: primary}).CanWriteTree(ctx); err != nil {
			return errf("ship", "%v", err)
		}
	}
	switch {
	case len(pos) == 1:
		n, err := github.ParseIssueRef(pos[0], slug)
		if err != nil {
			return errf("ship", "%v", err)
		}
		issue, err := gh.Issue(ctx, n)
		if err != nil {
			return errf("ship", "%v", err)
		}
		if !strings.EqualFold(issue.State, "open") {
			return errf("ship", "%s is %s", issue.URL, strings.ToLower(issue.State))
		}
		in.Issue = &issue
	case *file != "":
		text, err := readInput(*file)
		if err != nil {
			return errf("ship", "%v", err)
		}
		local, err := flow.ParseLocalIssue(text, false)
		if err != nil {
			return errf("ship", "%s: %v", *file, err)
		}
		in.Local = &local
	default:
		if !isTerminal(os.Stdin) {
			return errf("ship", "no issue: give an issue number, or --file; $EDITOR needs a terminal")
		}
		text, err := edit(primary, "issue.md", issueTemplate(w.publish))
		if err != nil {
			return errf("ship", "%v", err)
		}
		local, err := flow.ParseLocalIssue(text, true)
		if err != nil {
			return errf("ship", "%v: no run started", err)
		}
		in.Local = &local
	}
	if in.Harnesses, err = harnesses(ctx, bindings, nil); err != nil {
		return errf("ship", "%v", err)
	}
	dir, err := flow.CreateShip(ctx, in)
	if err != nil {
		return errf("ship", "%v", err)
	}
	lock, err := dir.Lock()
	if err != nil {
		return errf("ship", "%v", err)
	}
	return drive(dir, lock, gh, *plain, cfg.Notify)
}

// issueTemplate is the template the editor opens for a new local issue: the
// no-pull-request template when publish is PublishBranch or PublishLocal, and
// the pull request run's otherwise.
func issueTemplate(publish string) string {
	if publish == run.PublishBranch || publish == run.PublishLocal {
		return flow.IssueTemplateNoPR
	}
	return flow.IssueTemplate
}

func cmdReview(ctx context.Context, args []string) int {
	fs := newFlags("review")
	plain := fs.Bool("plain", false, plainUsage)
	var rf roleFlags
	var lf limitFlags
	rf.add(fs)
	lf.add(fs)
	publish := fs.String("publish", "", publishUsage)
	base := fs.String("base", "", "A branch's base (default: origin's HEAD, or the checked-out one)")
	file := fs.String("file", "", "What a branch is for; - reads standard input (default: its commits)")
	worktree := fs.String("worktree", "", "The worktree (default ../<repo>-pr<n> or ../<repo>-review-<slug>)")
	pos, err := parse(fs, args)
	if err != nil {
		return parsed(err)
	}
	if len(pos) != 1 {
		return usageError("review", "give one PR, by number or URL, or one branch")
	}
	cfg, err := profile.Load(profile.ConfigPath())
	if err != nil {
		return errf("review", "%v", err)
	}
	bindings, prompts, err := rf.bind(cfg)
	if err != nil {
		return errf("review", "%v", err)
	}
	limits, err := runLimits(cfg, &lf)
	if err != nil {
		return errf("review", "%v", err)
	}
	primary, err := primaryCheckout(ctx)
	if err != nil {
		return errf("review", "%v", err)
	}
	w, err := shipWay(ctx, primary, *publish)
	if err != nil {
		var ue usageErr
		if errors.As(err, &ue) {
			return usageError("review", "%s", ue.msg)
		}
		return errf("review", "%v", err)
	}
	if w.publish == run.PublishPR {
		if !prLike(pos[0]) {
			return usageError("review", "%q is not a pull request's number or URL, and a run here reviews a pull request (%s): --publish branch reviews origin's branch %s, and --publish local the local one", pos[0], w.why, pos[0])
		}
		if setFlags(fs)["base"] || setFlags(fs)["file"] {
			return usageError("review", "--base and --file are for a branch: a pull request has its own base and description")
		}
		gh, err := github.New(ctx, primary)
		if err != nil {
			return errf("review", "%v", err)
		}
		n, err := github.ParseIssueRef(pos[0], gh.Slug)
		if err != nil {
			return errf("review", "%v", err)
		}
		pr, err := gh.PR(ctx, n)
		if err != nil {
			return errf("review", "%v", err)
		}
		if !strings.EqualFold(pr.State, "open") {
			return errf("review", "%s is %s", pr.URL, strings.ToLower(pr.State))
		}
		versions, err := harnesses(ctx, bindings, nil)
		if err != nil {
			return errf("review", "%v", err)
		}
		dir, err := flow.CreateReview(ctx, flow.ReviewInput{
			Root: run.Root(), Primary: primary, Slug: gh.Slug, PR: pr,
			Bindings: bindings, Prompts: prompts, Limits: limits, Unattended: lf.unattended,
			Worktree: *worktree, Harnesses: versions, Now: time.Now(),
		})
		if err != nil {
			return errf("review", "%v", err)
		}
		lock, err := dir.Lock()
		if err != nil {
			return errf("review", "%v", err)
		}
		return drive(dir, lock, gh, *plain, cfg.Notify)
	}
	in, err := reviewBranch(ctx, primary, w, pos[0], *base, *file, bindings, prompts, limits, lf.unattended, *worktree)
	if err != nil {
		return errf("review", "%v", err)
	}
	if in.Harnesses, err = harnesses(ctx, bindings, nil); err != nil {
		return errf("review", "%v", err)
	}
	dir, err := flow.CreateBranchReview(ctx, in)
	if err != nil {
		return errf("review", "%v", err)
	}
	lock, err := dir.Lock()
	if err != nil {
		return errf("review", "%v", err)
	}
	return drive(dir, lock, nil, *plain, cfg.Notify)
}

func cmdResume(ctx context.Context, args []string) int {
	fs := newFlags("resume")
	plain := fs.Bool("plain", false, plainUsage)
	var lf limitFlags
	lf.add(fs)
	runID := fs.String("run", "", runUsage)
	message := fs.String("message", "", "A message at the top of the lead's next turn")
	fix := fs.String("fix", "", "Reopen a ready run, to fix these findings or none")
	dismiss := fs.String("dismiss", "", "Accept the lead's rejections of findings, or all")
	pos, err := parse(fs, args)
	if err != nil {
		return parsed(err)
	}
	if len(pos) > 0 {
		return usageError("resume", "name the run with --run")
	}
	reopen := setFlags(fs)["fix"]
	if reopen && strings.TrimSpace(*fix) == "" {
		return usageError("resume", "--fix takes the findings to fix: IDs such as R2-F3, a severity such as low, all, or none")
	}
	dismissing := setFlags(fs)["dismiss"]
	if dismissing && strings.TrimSpace(*dismiss) == "" {
		return usageError("resume", "--dismiss takes the findings the lead rejected: IDs such as R2-F1, or all")
	}
	if dismissing && reopen {
		return usageError("resume", "--dismiss and --fix do not go together: --dismiss follows a fix that made no commit, and --fix reopens a ready run")
	}
	dir, err := findRun(*runID)
	if err != nil {
		return errf("resume", "%v", err)
	}
	lock, err := dir.Lock()
	if err != nil {
		return errf("resume", "%v: kingpin watch and kingpin steer reach it", err)
	}
	st, err := dir.Load()
	if err != nil {
		lock.Release()
		return errf("resume", "%v", err)
	}
	if st.Status == run.Ended && !reopen {
		lock.Release()
		hint := endedHint(st)
		return errf("resume", "run %s has ended (%s)%s", st.Handle(), st.Reason, hint)
	}
	if reopen {
		if why := flow.CanReopen(st); why != "" {
			lock.Release()
			return errf("resume", "%s", why)
		}
	}
	o, err := lf.limits()
	if err != nil {
		lock.Release()
		return errf("resume", "%v", err)
	}
	st.Limits = st.Limits.Override(o)
	if set := setFlags(fs); set["unattended"] {
		st.Unattended = lf.unattended
	}
	if st.Harnesses, err = harnesses(ctx, st.Bindings, st.Harnesses); err != nil {
		lock.Release()
		return errf("resume", "%v", err)
	}
	var gh flow.GitHub
	if !st.NoPR() {
		gh = &github.Client{Slug: st.Slug}
	}
	if reopen {
		// Reopen writes the run, with the limits above, once its checks
		// pass, and changes nothing when they do not. The message is the
		// person's request, which the lead answers for in its fix.
		r, err := flow.Reopen(ctx, dir, st, flow.Defaults(gh), flow.SplitPicks(*fix), *message)
		if err != nil {
			lock.Release()
			return errf("resume", "%v", err)
		}
		fmt.Printf("kingpin: reopened run %s after round %d's review: its lead %s\n", st.Handle(), st.Round, r)
	} else if dismissing {
		picked, err := flow.Dismiss(dir, st, flow.Defaults(gh), flow.SplitPicks(*dismiss))
		if err != nil {
			lock.Release()
			return errf("resume", "%v", err)
		}
		found := make([]review.Finding, len(picked))
		for i, rf := range picked {
			found[i] = rf.Finding
		}
		fmt.Printf("kingpin: dismissed %s in run %s, which the lead rejected; the review step reads round %d's findings again\n", flow.ListFindings(found), st.Handle(), st.Round)
	} else if err := dir.Save(st); err != nil {
		lock.Release()
		return errf("resume", "%v", err)
	}
	if !reopen && strings.TrimSpace(*message) != "" {
		if err := dir.Post(run.Message{Kind: run.MsgSteer, To: profile.Lead, Text: *message}); err != nil {
			lock.Release()
			return errf("resume", "%v", err)
		}
	}
	// The run keeps what it started with, so only the notify command, which
	// is not part of it, comes from the config. A config that does not load
	// costs only that.
	var notifyArgv []string
	if cfg, err := profile.Load(profile.ConfigPath()); err != nil {
		fmt.Fprintf(os.Stderr, "kingpin: warning: %v; this loop runs without a notify command\n", err)
	} else {
		notifyArgv = cfg.Notify
	}
	return drive(dir, lock, gh, *plain, notifyArgv)
}

// endedHint is what kingpin resume adds when a run has ended and no reopen
// was asked for: how to reopen a ready run, or how to review again what a
// run that ended not ready worked on: a canceled run, or a review run of a
// branch that moved before Setup. A merged run gets none, and neither does a run
// with nothing to review: a pr run that opened no PR, or a run with no PR
// that published nothing.
func endedHint(st *run.State) string {
	switch {
	case st.Merged != nil:
		// Its reason says it is merged: nothing goes on with it.
		return ""
	case st.Ready:
		who := "the PR"
		if st.NoPR() {
			who = "the branch"
		}
		return fmt.Sprintf("; kingpin resume --run %s --fix <findings|none> --message <what to do> reopens it, "+
			"for its lead to fix findings of its last review, do what you ask, or merge %s in when %s conflicts with it", st.Handle(), st.Base, who)
	case st.PR != nil:
		return "; " + flow.ReviewCommand(st) + " starts a new run on its PR"
	case st.NoPR() && st.Pushed != "":
		return "; " + flow.ReviewCommand(st) + " starts a new run on its branch"
	}
	return ""
}

// runLimits applies the flags to the configured limits.
func runLimits(cfg *profile.Config, lf *limitFlags) (profile.Limits, error) {
	o, err := lf.limits()
	if err != nil {
		return profile.Limits{}, err
	}
	return cfg.Limits.WithDefaults().Override(o), nil
}

// primaryCheckout finds the primary checkout of the repository the command
// runs in.
func primaryCheckout(ctx context.Context) (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	primary, err := git.Primary(ctx, wd)
	if err != nil {
		return "", fmt.Errorf("run kingpin in a checkout of the repository: %w", err)
	}
	return primary, nil
}

// harnesses checks that every bound harness is on PATH, and returns their
// versions. It warns about a version with no recorded stream, and about one
// that changed since the run recorded it.
func harnesses(ctx context.Context, b profile.Bindings, recorded map[string]string) (map[string]string, error) {
	for _, role := range []string{profile.Lead, profile.Sidekick, profile.Reviewer} {
		if bb := b.Of(role); bb != nil {
			if _, err := exec.LookPath(bb.Profile.Harness); err != nil {
				return nil, fmt.Errorf("the %s's harness, %s, is not on PATH", role, bb.Profile.Harness)
			}
		}
	}
	versions, warnings := flow.HarnessVersions(ctx, b)
	for h, v := range versions {
		if was, ok := recorded[h]; ok && was != v {
			warnings = append(warnings, fmt.Sprintf("%s was %s when the run started, and is %s now", h, was, v))
		}
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "kingpin: warning:", w)
	}
	return versions, nil
}

// plainUsage is the --plain flag of the commands that run a loop.
const plainUsage = "Print lines at a prompt, not the full-screen view"

// drive runs the run's loop in the foreground, and reports how the run came
// out. On a terminal it runs under the full-screen view, unless plain; off a
// terminal, on a dumb one, or plain, under the line console. It releases the
// lock. notifyArgv, the config's notify command, is told of each change in
// what the run asks of a person, and that this process exits.
func drive(dir *run.Dir, lock *run.Lock, gh flow.GitHub, plain bool, notifyArgv []string) int {
	code := ""
	if st, err := dir.Load(); err == nil {
		code = st.Code
	}
	n := notify.New(notifyArgv, dir.ID, code)
	if !plain && canView(isTerminal(os.Stdin), isTerminal(os.Stdout), os.Getenv) {
		return driveView(dir, lock, gh, n)
	}
	return driveConsole(dir, lock, gh, n)
}

// loopDeps is what a foreground loop runs against.
func loopDeps(gh flow.GitHub, n *notify.Command) flow.Deps {
	deps := flow.Defaults(gh)
	if n != nil {
		deps.Notify = n.Send
	}
	return deps
}

// notifyExit tells the notify command that the process that ran the loop
// exits: a terminal's plugin stops showing the run in its pane.
func notifyExit(n *notify.Command) {
	if err := n.Send(notify.Notice{Event: notify.Exit}); err != nil {
		fmt.Fprintf(os.Stderr, "kingpin: warning: the notify command failed: %v\n", err)
	}
}

// driveConsole runs the run's loop in the foreground with the line console.
func driveConsole(dir *run.Dir, lock *run.Lock, gh flow.GitHub, n *notify.Command) int {
	defer lock.Release()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	defer stopLoop()
	c := console.New(dir, stopLoop, styled(isTerminal(os.Stdout), os.Getenv))
	defer c.Close()

	deps := loopDeps(gh, n)
	deps.Sink = c.Sink
	deps.Wake = c.Wake()
	if c.Raw() {
		deps.Takeover = c.Takeover
	}
	loop, err := flow.New(dir, deps)
	if err != nil {
		c.Close()
		return errf("run", "%v", err)
	}
	st := loop.State()
	c.Println(banner(&st))

	// Ctrl-C does what it does at the console. SIGTERM and SIGHUP, a closed
	// terminal among them, stop the running turn and leave the run for
	// kingpin resume.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	go func() {
		for {
			select {
			case <-loopCtx.Done():
				return
			case s := <-sigs:
				if s == os.Interrupt {
					c.CtrlC()
					continue
				}
				c.Println(fmt.Sprintf("kingpin: %v: stopping the running turn and leaving the run for kingpin resume", s))
				stopLoop()
			}
		}
	}()
	inputCtx, stopInput := context.WithCancel(loopCtx)
	defer stopInput()
	go c.Run(inputCtx)

	err = loop.Run(loopCtx)
	stopInput()
	c.Close()
	notifyExit(n)
	st = loop.State()
	return report(&st, err)
}

// driveView runs the run's loop in the foreground under the full-screen
// view, which stays open when the loop returns, until the person leaves it.
// After a ready verdict, :fix in the view reopens the run and runs a new loop
// on it, and :merge merges its PR; after a stop, :resume runs a new loop on
// the run. Each runs in this process, which holds the run's lock throughout.
func driveView(dir *run.Dir, lock *run.Lock, gh flow.GitHub, n *notify.Command) int {
	defer lock.Release()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	defer stopLoop()
	fg := &foreground{ctx: loopCtx, dir: dir}
	ui := tui.New(tui.Options{
		Dir:        dir,
		Foreground: true,
		Leave:      stopLoop,
		Cancel: func() (string, error) {
			// This process runs the loop: it ends the run when it reads
			// the request, after stopping the running turn.
			if err := dir.Post(run.Message{Kind: run.MsgCancel}); err != nil {
				return "", err
			}
			return "Ending the run: the loop stops the running turn first.", nil
		},
		Fix:          fg.fix,
		Resume:       fg.resume,
		Dismiss:      fg.dismiss,
		Merge:        fg.merge,
		BaseCheckout: fg.baseCheckout,
	})
	deps := loopDeps(gh, n)
	deps.Sink = ui.Sink
	deps.Wake = ui.Wake()
	deps.Takeover = ui.Takeover
	fg.deps, fg.ui = deps, ui
	loop, err := flow.New(dir, deps)
	if err != nil {
		return errf("run", "%v", err)
	}

	// The view reads the terminal in raw mode, so a Ctrl-C typed there is a
	// key, not a signal. A SIGINT comes from elsewhere, or from a Ctrl-C
	// typed while a session has the terminal, which the view ignores.
	// SIGTERM and SIGHUP, a closed terminal among them, stop the running
	// turn, leave the run for kingpin resume, and close the view.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	viewCtx, closeView := context.WithCancel(context.Background())
	defer closeView()
	go func() {
		for {
			select {
			case <-viewCtx.Done():
				return
			case s := <-sigs:
				if s == os.Interrupt {
					ui.Interrupt()
					continue
				}
				stopLoop()
				closeView()
				return
			}
		}
	}()

	fg.mu.Lock()
	fg.start(loop)
	fg.mu.Unlock()
	viewErr := ui.Run(viewCtx)
	// The person left, or the view failed: the loop stops, if it still runs.
	stopLoop()
	st, err := fg.close()
	notifyExit(n)
	if viewErr != nil {
		fmt.Fprintf(os.Stderr, "kingpin: the full-screen view failed: %v; --plain prints lines instead\n", viewErr)
	}
	return report(&st, err)
}

// foreground runs the loops of one view: the run's, and the loop of each fix
// that a person starts with :fix after a ready verdict, of each dismissal
// that a person starts with :dismiss after a stopped fix, and of each resume
// that a person starts with :resume after a stop. It also merges the PR when
// a person asks with :merge, after a ready verdict.
type foreground struct {
	ctx  context.Context
	dir  *run.Dir
	deps flow.Deps
	ui   loopWatcher

	mu      sync.Mutex
	loop    *flow.Loop // the last loop started
	done    chan struct{}
	err     error // what the last loop returned
	running bool
	closed  bool // the view has gone: no fix, dismissal or resume starts a loop
	// merged is the run as a merge recorded it, after the last loop
	// returned: that loop's state does not know of the merge.
	merged *run.State
}

// loopWatcher is told when each loop returns: the view.
type loopWatcher interface{ LoopDone(err error) }

// start runs a loop, and tells the view when it returns. f.mu is held.
func (f *foreground) start(l *flow.Loop) {
	done := make(chan struct{})
	f.loop, f.done, f.running = l, done, true
	go func() {
		err := l.Run(f.ctx)
		f.mu.Lock()
		f.err, f.running = err, false
		f.mu.Unlock()
		f.ui.LoopDone(err)
		close(done)
	}()
}

// fix reopens the run after a ready verdict, for the findings a person
// picked in the view, by their IDs, and for their message, which is a request
// the lead answers for, and runs a new loop on it. No IDs picks no finding.
// It says what it did.
func (f *foreground) fix(ids []string, message string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.closed:
		return "", errors.New("the view is closing")
	case f.running:
		return "", errors.New("the run's loop has not returned yet")
	}
	st, err := f.dir.Load()
	if err != nil {
		return "", err
	}
	words := ids
	if len(words) == 0 {
		words = []string{"none"}
	}
	r, err := flow.Reopen(f.ctx, f.dir, st, f.deps, words, message)
	if err != nil {
		return "", err
	}
	said := fmt.Sprintf("Reopened the run: the lead %s.", r)
	l, err := flow.New(f.dir, f.deps)
	if err != nil {
		return "", fmt.Errorf("the run is reopened, and its loop did not start: %w; kingpin resume --run %s goes on with it", err, st.Handle())
	}
	f.start(l)
	return said, nil
}

// resume goes on with the run after its loop returned, as kingpin resume
// does, and runs a new loop on it: with maxRounds as its --max-rounds when
// that is above 0. It says what it did.
func (f *foreground) resume(maxRounds int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.closed, f.ctx.Err() != nil:
		return "", errors.New("the view is closing")
	case f.running:
		return "", errors.New("the run's loop has not returned yet")
	}
	st, err := f.dir.Load()
	if err != nil {
		return "", err
	}
	if st.Status == run.Ended {
		return "", fmt.Errorf("run %s has ended (%s), so nothing goes on with it", st.Handle(), st.Reason)
	}
	said := "Resumed the run."
	if maxRounds > 0 && maxRounds != st.Limits.MaxRounds {
		st.Limits = st.Limits.Override(profile.Limits{MaxRounds: maxRounds})
		if err := f.dir.Save(st); err != nil {
			return "", err
		}
		said = fmt.Sprintf("Resumed the run, at --max-rounds %d.", maxRounds)
	}
	l, err := flow.New(f.dir, f.deps)
	if err != nil {
		return "", fmt.Errorf("the run's loop did not start: %w; %s goes on with it", err, flow.ResumeCommand(st, "--run", st.Handle()))
	}
	f.start(l)
	return said, nil
}

// dismiss accepts the lead's rejections of the findings its stopped fix
// rejected, for a person who confirmed it in the view, and runs a new loop
// on the run. It says what it did.
func (f *foreground) dismiss(ids []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.closed, f.ctx.Err() != nil:
		return "", errors.New("the view is closing")
	case f.running:
		return "", errors.New("the run's loop has not returned yet")
	}
	st, err := f.dir.Load()
	if err != nil {
		return "", err
	}
	picked, err := flow.Dismiss(f.dir, st, f.deps, ids)
	if err != nil {
		return "", err
	}
	found := make([]review.Finding, len(picked))
	for i, rf := range picked {
		found[i] = rf.Finding
	}
	said := fmt.Sprintf("Dismissed %s: the review step reads round %d's findings again.", flow.ListFindings(found), st.Round)
	l, err := flow.New(f.dir, f.deps)
	if err != nil {
		return "", fmt.Errorf("the findings are dismissed, and the run's loop did not start: %w; %s goes on with it", err, flow.ResumeCommand(st, "--run", st.Handle()))
	}
	f.start(l)
	return said, nil
}

// mergeWait bounds a merge, which goes on when the person leaves the view
// meanwhile: GitHub may have merged by then, and the run must record it.
const mergeWait = time.Minute

// baseCheckout returns the worktree that has the run's base branch checked
// out, or "" when none has it.
func (f *foreground) baseCheckout() (string, error) {
	f.mu.Lock()
	if f.closed || f.ctx.Err() != nil {
		f.mu.Unlock()
		return "", errors.New("the view is closing")
	}
	dir, deps, ctx := f.dir, f.deps, f.ctx
	f.mu.Unlock()
	st, err := dir.Load()
	if err != nil {
		return "", err
	}
	return flow.BaseCheckout(ctx, st, deps)
}

// merge merges the run's PR after a ready verdict, for a person who asked to
// in the view, once the run's loop has returned. It says what it did. A merge
// that has begun is not stopped when the person leaves the view: close waits
// for it, so the run records what GitHub did.
func (f *foreground) merge() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.closed, f.ctx.Err() != nil:
		return "", errors.New("the view is closing")
	case f.running:
		return "", errors.New("the run's loop has not returned yet")
	}
	st, err := f.dir.Load()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(f.ctx), mergeWait)
	defer cancel()
	said, err := flow.Merge(ctx, f.dir, st, f.deps)
	if st.Merged != nil {
		f.merged = st
	}
	return said, err
}

// close keeps a fix, a resume or a merge from starting, waits for a merge
// that has begun and for the last loop to return, and returns the run as it
// came out, with what the last loop returned: as a merge recorded it, after
// one, and otherwise as the last loop left it.
func (f *foreground) close() (run.State, error) {
	f.mu.Lock()
	f.closed = true
	l, done := f.loop, f.done
	f.mu.Unlock()
	<-done
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.merged != nil {
		return *f.merged, f.err
	}
	return l.State(), f.err
}

// report prints how the run came out and what each role used, and returns
// kingpin's exit status: 0 when a review found the PR ready to merge.
func report(st *run.State, err error) int {
	code := 1
	switch {
	case st.Status == run.Ended && st.Ready:
		fmt.Printf("kingpin: %s\n", st.Reason)
		code = 0
	case st.Status == run.Ended:
		fmt.Printf("kingpin: the run ended: %s\n", st.Reason)
	case err != nil && !errors.Is(err, context.Canceled):
		fmt.Printf("kingpin: the loop failed: %v\n%s goes on with the run.\n", err, flow.ResumeCommand(st, "--run", st.Handle()))
	default:
		fmt.Printf("kingpin: the run stopped: %s\n%s goes on with it.\n", st.Reason, flow.ResumeCommand(st, "--run", st.Handle()))
	}
	paint := console.Plain
	if styled(isTerminal(os.Stdout), os.Getenv) {
		paint = console.ANSI
	}
	fmt.Print(usageTable(st, paint))
	return code
}

// usageTable is what each role the run binds has used, and their total: the
// tokens read (input, cache reads and cache writes) and written, and the
// cost. Its keys are dim and its figures plain, as kingpin status shows
// them, and each figure is at the right of its column. It is "" until a turn
// has finished.
func usageTable(st *run.State, paint console.Painter) string {
	if len(st.Usage) == 0 {
		return ""
	}
	rows := console.UsageRows(st, true)
	heads := [3]string{"in", "out", "cost"}
	name, widths := 0, [3]int{}
	for i, h := range heads {
		widths[i] = len(h)
	}
	for _, r := range rows {
		name = max(name, len(r.Name))
		for i, v := range [3]string{r.In, r.Out, r.Cost} {
			widths[i] = max(widths[i], len(v))
		}
	}
	var b strings.Builder
	line := func(key string, cells [3]string, style console.Style) {
		b.WriteString(paint(key, console.StyleDim) + strings.Repeat(" ", name-len(key)))
		for i, c := range cells {
			b.WriteString(strings.Repeat(" ", 2+widths[i]-len(c)) + paint(c, style))
		}
		b.WriteByte('\n')
	}
	line("", heads, console.StyleDim)
	for _, r := range rows {
		line(r.Name, [3]string{r.In, r.Out, r.Cost}, console.StyleNone)
	}
	return b.String()
}

func banner(st *run.State) string {
	var b strings.Builder
	what := ""
	switch {
	case st.Issue != nil && st.Issue.Local:
		what = st.Issue.Title + " (a local issue)"
	case st.Issue != nil:
		what = st.Issue.URL
	case st.PR != nil:
		what = st.PR.URL
	case st.Title != "":
		what = st.Title
	}
	fmt.Fprintf(&b, "run %s: %s\n", st.Handle(), what)
	if st.PublishWhy != "" {
		switch {
		case st.Local():
			fmt.Fprintf(&b, "  keeps the branch in this repository, with no remote: %s\n", st.PublishWhy)
		case st.NoPR():
			fmt.Fprintf(&b, "  publishes the branch to origin, with no pull request: %s\n", st.PublishWhy)
		default:
			fmt.Fprintf(&b, "  opens a pull request on GitHub: %s\n", st.PublishWhy)
		}
	}
	if st.Code != "" {
		fmt.Fprintf(&b, "  id %s\n", st.ID)
	}
	if st.Local() {
		fmt.Fprintf(&b, "  worktree %s, branch %s (local)\n", st.Worktree, st.Branch)
	} else {
		fmt.Fprintf(&b, "  worktree %s, branch %s\n", st.Worktree, st.Branch)
	}
	fmt.Fprintf(&b, "  lead %s; ", st.Bindings.Lead)
	if s := st.Bindings.Sidekick; s != nil {
		fmt.Fprintf(&b, "sidekick %s; ", s)
	}
	fmt.Fprintf(&b, "reviewer %s; prompts %s\n", st.Bindings.Reviewer, st.Prompts)
	fmt.Fprintf(&b, "  from another terminal: kingpin watch|status|steer|answer|cancel --run %s", st.Handle())
	return b.String()
}

// edit opens text in the editor git would use, as git commit does, and
// returns what was saved. The file lives in the state directory and is kept
// if the editor fails, so nothing typed is lost.
func edit(repoDir, name, text string) (string, error) {
	if err := os.MkdirAll(run.Root(), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(run.Root(), ".edit-*-"+name)
	if err != nil {
		return "", err
	}
	path := f.Name()
	_, werr := f.WriteString(text)
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", err
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if out, err := exec.Command("git", "-C", repoDir, "var", "GIT_EDITOR").Output(); err == nil {
		editor = strings.TrimSpace(string(out))
	}
	if editor == "" {
		editor = "vi"
	}
	// The editor's value may carry arguments, as git allows.
	cmd := exec.Command("sh", "-c", editor+` "$@"`, editor, path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("the editor (%s) failed: %w; what you wrote is in %s", editor, err, path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	os.Remove(path)
	return string(b), nil
}
