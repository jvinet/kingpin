// Package flow is kingpin's loop: each status and what follows it, the wait
// for checks, every push and every PR comment.
//
// The loop records where it is in run.json before each step and each turn,
// so a new loop (`kingpin resume`) starts where an old one stopped: a turn
// that was cut off is continued, not repeated; a turn that finished but was
// not acted on is acted on without asking again; and every outward action is
// safe to repeat (a push of the same commits changes nothing, an open PR from
// the branch is looked for before one is opened, and every comment carries a
// marker that is looked for before posting).
package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jvinet/kingpin/internal/checkrun"
	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/notify"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// Steps.
const (
	StepSetup     = "setup"
	StepClarify   = "clarify"
	StepImplement = "implement"
	StepPublish   = "publish"
	StepChecks    = "checks"
	StepCheckFix  = "check-fix"
	StepReview    = "review"
	StepFix       = "fix"
)

// Event kinds kingpin adds to the harnesses' own (harness.Kind*).
const (
	KindLoop      = "loop"      // a loop started or exited
	KindStep      = "step"      // the loop entered a step
	KindTurn      = "turn"      // a turn started
	KindTurnEnd   = "turn_end"  // a turn finished, was stopped, or failed
	KindStatus    = "status"    // a reply's status was accepted
	KindPlan      = "plan"      // one piece of the lead's plan, and who does it
	KindRejected  = "rejected"  // a reply's status was rejected
	KindQuestions = "questions" // the run waits on a person's answers
	KindAnswers   = "answers"   // the answers arrived: Tool says who answered (Answered*)
	KindSteer     = "steer"     // a person's message: Tool says what it did (Steer*)
	KindPaused    = "paused"    // a turn was stopped on Ctrl-C; the loop waits for what next
	KindTakeover  = "takeover"  // the terminal went to a role's session
	KindPush      = "push"
	KindPR        = "pr"
	KindPublish   = "publish" // a local run recorded a commit as published, or its branch's description
	KindChecks    = "checks"
	KindCheck     = "check" // one of .kingpin.yaml's checks started or ended
	KindVerdict   = "verdict"
	KindComment   = "comment"
	KindWarning   = "warning"
	KindInfo      = "info"
	KindStopped   = "stopped"   // the run stopped; resume goes on
	KindEnded     = "ended"     // the run ended
	KindReopened  = "reopened"  // a person reopened a run that ended ready, for its lead to fix what they picked or asked
	KindDismissed = "dismissed" // a person dismissed findings the lead rejected in a fix that made no commit
	KindMerged    = "merged"    // a person merged the PR of a run that ended ready
)

// What a person's message did, in its steer event's Tool.
const (
	SteerStopped   = "stopped the turn"        // it stopped the role's running turn, which goes on with it
	SteerContinues = "continues the turn"      // it continues a turn that a Ctrl-C stopped
	SteerWaits     = "waits for its next turn" // it goes at the top of the role's next prompt
	// SteerQueued is the view's own, for a message that waits in inbox/ for
	// a loop to read it: no loop runs the run, or the message is for a role
	// whose turn is not the one running. No loop logs it.
	SteerQueued = "queued"
)

// Who answered a question set, in its answers event's Tool. In an unattended
// run, kingpin answers a set itself when the lead marked every question in it
// cheap to undo. An event logged before the Tool said so has neither.
const (
	AnsweredByPerson  = "a person"
	AnsweredByKingpin = "kingpin"
)

// How a check of .kingpin.yaml ended, in its end event's Tool. Its start
// event has no Tool.
const (
	CheckPassed = "pass"
	CheckFailed = "fail"
)

// GitHub is what the loop asks of GitHub. *github.Client implements it.
type GitHub interface {
	Issue(ctx context.Context, n int) (github.Issue, error)
	PR(ctx context.Context, n int) (github.PR, error)
	OpenPRFor(ctx context.Context, branch string) (*github.PR, error)
	CreatePR(ctx context.Context, base, head, title, body string) (github.PR, error)
	EditBody(ctx context.Context, n int, body string) error
	Files(ctx context.Context, n int) ([]review.File, error)
	Comments(ctx context.Context, n int) ([]github.Comment, error)
	Comment(ctx context.Context, n int, body string) (github.Comment, error)
	Checks(ctx context.Context, n int) ([]review.CheckRun, error)
	// RunAttempt returns the attempt of a GitHub Actions workflow run: 1 for
	// its first run, and one more each time it is run again.
	RunAttempt(ctx context.Context, runID int64) (int, error)
	// RerunFailed asks GitHub to run a workflow run's failed jobs again, on
	// the same commit.
	RerunFailed(ctx context.Context, runID int64) error
	MergeMethod(ctx context.Context) (string, error)
	Merge(ctx context.Context, n int, method, head string, deleteBranch bool) error
}

// Git is what the loop does in the run's worktree. git.Repo implements it.
type Git interface {
	Head(ctx context.Context) (string, error)
	Branch(ctx context.Context) (string, error)
	Status(ctx context.Context) (string, error)
	OnBranch(ctx context.Context, base, ref string) (string, bool)
	Log(ctx context.Context, from, to string) ([]git.Commit, error)
	Push(ctx context.Context, branch string) error
	Unpushed(ctx context.Context, branch, base string) (int, error)
	// Fetch fetches a branch from origin into origin/<branch>.
	Fetch(ctx context.Context, branch string) error
	// Resolve returns the commit a ref names.
	Resolve(ctx context.Context, ref string) (string, error)
	// IsAncestor reports whether a is in b's history.
	IsAncestor(ctx context.Context, a, b string) (bool, error)
	// Blame returns the commit that last changed line n of path, as path is at commit.
	Blame(ctx context.Context, commit, path string, n int) (string, error)
	// FileAt returns path's content as ref has it, and "" when ref has no
	// file at path.
	FileAt(ctx context.Context, ref, path string) (string, error)
	// EntryAt returns what ref has at path: its kind, and its content when
	// it is a regular file.
	EntryAt(ctx context.Context, ref, path string) (git.EntryKind, string, error)
	// Change returns what the branch's own commits changed from commit from to commit to.
	Change(ctx context.Context, from, to string) (git.Change, error)
	// MergeTree merges head into base without touching a checkout and returns
	// the resulting tree and whether the merge is clean. A conflict is not an
	// error: it returns the conflicted tree with clean false. Any other failure
	// is an *Error carrying git's stderr, including exit 128 (no common history)
	// and exit 1 with nothing on stdout. Exit 1 alone does not mean a conflict:
	// git's manual says a failed command exits with something other than 0 or 1,
	// but git 2.56.1 exits 1, with nothing on stdout, for a commit it cannot read
	// (`merge-tree: nosuch - not something we can merge`).
	MergeTree(ctx context.Context, base, head string) (tree string, clean bool, err error)
	// DiffFiles returns the files changed between base and head, as git diff -M
	// --numstat -z reports them. A renamed file is listed once, under its new
	// path, and a binary file is listed with 0 and 0. Without -z git prints
	// `old => new` where the path goes.
	DiffFiles(ctx context.Context, base, head string) ([]review.File, error)
	// RemoteSHA returns the commit origin's branch points at, or "" when
	// origin has no such branch.
	RemoteSHA(ctx context.Context, branch string) (string, error)
	// CommitTree creates a commit with tree as its tree, parents in the given
	// order, and message as its message. The author and committer are the ones
	// git uses in this repository. It returns the new commit's ID.
	CommitTree(ctx context.Context, tree, message string, parents ...string) (string, error)
	// PushCommit pushes commit to origin's branch by name. It never forces: git
	// rejects anything that is not a fast-forward.
	PushCommit(ctx context.Context, commit, branch string) error
	// DeleteRemoteBranch deletes origin's branch only while it is at commit at:
	// the push carries --force-with-lease, so git rejects it (`stale info`) when
	// the branch is at another commit.
	DeleteRemoteBranch(ctx context.Context, branch, at string) error
	// Worktrees lists the repository's worktrees, as git worktree list does.
	Worktrees(ctx context.Context) ([]git.Worktree, error)
	// MergeFFOnly fast-forwards the checked-out branch of this checkout to commit.
	MergeFFOnly(ctx context.Context, commit string) error
	// ForceBranch runs git branch -f branch commit: with the branch's own tip, it asks git whether a worktree uses the branch.
	ForceBranch(ctx context.Context, branch, commit string) error
	// UpdateRef moves ref to newSHA only while it is at oldSHA.
	UpdateRef(ctx context.Context, ref, newSHA, oldSHA string) error
}

// Deps is what a loop runs against. Tests replace every field.
type Deps struct {
	GitHub GitHub
	// Git returns the git operations for a directory: the worktree, or the
	// primary checkout for removing the worktree.
	Git            func(dir string) Git
	RemoveWorktree func(ctx context.Context, primary, path string) error
	// DeleteBranch deletes a local branch from the primary checkout, while
	// the branch is at commit at.
	DeleteBranch func(ctx context.Context, primary, branch, at string) error
	// MakeWorktree creates the run's worktree, or checks the one that is
	// there, and returns its HEAD; default MakeWorktree.
	MakeWorktree func(ctx context.Context, st *run.State) (string, error)
	// RestoreWorktree makes a reopened run's worktree again, on its branch as
	// origin has it, or checks the one that is there, and returns its HEAD;
	// default RestoreWorktree.
	RestoreWorktree func(ctx context.Context, st *run.State) (string, error)
	// Open opens a harness session; default harness.Open.
	Open func(harness.Spec) (harness.Session, error)
	// StopProc stops a worker an earlier loop left running; default
	// harness.StopProc.
	StopProc func(harness.Proc, time.Duration) error
	// RunCheck runs one of .kingpin.yaml's checks; default checkrun.Run.
	RunCheck func(ctx context.Context, s checkrun.Spec) (checkrun.Outcome, error)
	// Sink also receives every event, for the foreground view or console.
	Sink harness.EventSink
	// Wake, when it receives, makes the loop read inbox/ at once instead of at
	// its next poll.
	Wake <-chan struct{}
	// Takeover runs a role's session in its harness's own interface, attached
	// to the terminal, and returns when it exits. Nil when no foreground
	// view or console has a terminal.
	Takeover func(ctx context.Context, argv []string, dir string) error
	// Crash is called at every point where a killed loop must leave a run that
	// resumes cleanly. Tests panic there. May be nil.
	Crash func(point string)
	// Poll is how often the loop reads inbox/ while it waits; default 1s.
	Poll time.Duration
	// StopGrace is a stopped harness's grace before SIGKILL; default 10s.
	StopGrace time.Duration
	// Env is added to every worker's environment, after KINGPIN_RUN and
	// KINGPIN_ROLE.
	Env []string
	// Notify is told of each change in what the run asks of a person: it
	// works, it waits on them, or it stopped or ended. It returns an error
	// only for its first failure, as notify.Command.Send does. May be nil.
	Notify func(notify.Notice) error
}

// Loop runs one run.
type Loop struct {
	Dir  *run.Dir
	deps Deps
	set  profile.PromptSet

	mu sync.Mutex // guards st and the files the loop writes; callbacks run on other goroutines
	st *run.State

	// where is where the loop is, for the events it logs, which come from
	// the loop and from each turn's stream.
	whereMu sync.Mutex
	where   place

	// local is the base branch's checks on one commit, while the checks step
	// runs them. Only the loop goroutine reads or writes it.
	local *localChecks

	// notified is the last notice Notify was told, so that a notice that
	// changes nothing is not sent.
	notifyMu sync.Mutex
	notified notify.Notice
}

// place is where an event happens: the step the loop last entered, the round
// that step began in, and the brief the sidekick works on.
type place struct {
	step  string
	round int
	task  int
}

func (l *Loop) moveTo(f func(*place)) {
	l.whereMu.Lock()
	defer l.whereMu.Unlock()
	f(&l.where)
}

// New prepares a loop for the run in dir. The caller holds the run's lock.
func New(dir *run.Dir, deps Deps) (*Loop, error) {
	st, err := dir.Load()
	if err != nil {
		return nil, err
	}
	return newLoop(dir, st, deps)
}

// newLoop prepares a loop on a run's state, as it is in memory.
func newLoop(dir *run.Dir, st *run.State, deps Deps) (*Loop, error) {
	set, err := profile.LoadPromptSet(st.Prompts)
	if err != nil {
		return nil, err
	}
	if deps.Open == nil {
		deps.Open = harness.Open
	}
	if deps.StopProc == nil {
		deps.StopProc = harness.StopProc
	}
	if deps.RunCheck == nil {
		deps.RunCheck = checkrun.Run
	}
	if deps.Poll <= 0 {
		deps.Poll = time.Second
	}
	if deps.StopGrace <= 0 {
		deps.StopGrace = harness.DefaultStopGrace
	}
	if deps.Sink == nil {
		deps.Sink = func(harness.Event) {}
	}
	if deps.MakeWorktree == nil {
		deps.MakeWorktree = MakeWorktree
	}
	if deps.RestoreWorktree == nil {
		deps.RestoreWorktree = RestoreWorktree
	}
	return &Loop{Dir: dir, deps: deps, set: set, st: st}, nil
}

// State returns a copy of the run's state.
func (l *Loop) State() run.State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return *l.st
}

// Stop is a stop condition: the run stops and `kingpin resume` goes on.
// Rounds, for a stop at --max-rounds, is the least --max-rounds that lets a
// resume go on: a resume under it reads the same review and stops again.
type Stop struct {
	Reason string
	Rounds int
}

func (s *Stop) Error() string { return s.Reason }

func stopf(format string, a ...any) error { return &Stop{Reason: fmt.Sprintf(format, a...)} }

// ResumeCommand is the command that goes on with a run that no loop runs:
// kingpin resume, then args, such as --run and the run's code, then the
// --max-rounds the run needs, if it stopped at that limit.
func ResumeCommand(st *run.State, args ...string) string {
	w := append([]string{"kingpin", "resume"}, args...)
	if st.ResumeRounds > 0 {
		w = append(w, "--max-rounds", strconv.Itoa(st.ResumeRounds))
	}
	return strings.Join(w, " ")
}

// ReviewCommand is the command that starts a new review run on what a run
// worked on: its pull request, by number, or, in a run with no pull request,
// its branch against the run's base. It carries --publish when that flag
// chose the run's way, since the repository's own way may differ. It is ""
// for a pr run with no pull request.
func ReviewCommand(st *run.State) string {
	if !st.NoPR() {
		if st.PR == nil {
			return ""
		}
		return fmt.Sprintf("kingpin review %d", st.PR.Number)
	}
	w := []string{"kingpin", "review", st.Branch}
	if p := st.Publishes(); st.PublishWhy == "--publish "+p+" chose it" {
		w = append(w, "--publish", p)
	}
	return strings.Join(append(w, "--base", st.Base), " ")
}

// End ends the run: a ready verdict, a cancel, or, not ready, a review run of a
// branch whose branch moved before Setup.
type End struct {
	Reason string
	Ready  bool
}

func (e *End) Error() string { return e.Reason }

var errCancel = &End{Reason: "canceled by a person"}

// Run runs the loop until the run stops or ends, or ctx is canceled. It
// returns nil when the run stopped or ended in an orderly way: the state says
// which. It returns ctx's error when the loop was told to exit, after it has
// stopped the running turn.
func (l *Loop) Run(ctx context.Context) error {
	if l.st.Status == run.Ended {
		return fmt.Errorf("run %s has ended: %s", l.st.Handle(), l.st.Reason)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.mu.Lock()
	l.st.Status, l.st.Reason, l.st.ResumeRounds = run.Running, "", 0
	if l.st.Waiting != nil {
		l.st.Status = run.Waiting
	}
	err := l.saveLocked()
	l.mu.Unlock()
	if err != nil {
		return err
	}
	// A resume grants the lead one more turn to commit what it left
	// uncommitted.
	l.st.CleanAsked = false
	l.moveTo(func(p *place) {
		*p = place{step: l.st.Step, round: l.st.Round}
		if l.st.Task != nil {
			p.task = l.st.Task.N
		}
	})
	l.event(harness.Event{Kind: KindLoop, Text: fmt.Sprintf("loop started (pid %d) at step %s, round %d", os.Getpid(), l.st.Step, l.st.Round)})
	if l.st.Waiting != nil {
		// Shown again, so the console and watch of this loop show what the run
		// waits on.
		l.showQuestions(l.st.Waiting)
	} else {
		// The run works, though a step such as the wait for checks may run
		// no turn for a while.
		l.notify(notify.Notice{Event: notify.Running})
	}
	if t := l.st.Turn; t != nil && !t.Finished && t.Proc != nil {
		// The worker an earlier loop left: stop it before its session is used.
		if err := l.deps.StopProc(*t.Proc, l.deps.StopGrace); err != nil {
			l.warn("stopping the %s's worker that an earlier loop left (pid %d): %v", t.Role, t.Proc.PID, err)
		}
	}
	checkProcPath := l.Dir.File("checks", "running.json")
	if p, err := l.Dir.CheckProc(); err != nil {
		l.warn("reading the check an earlier loop left running (%s): %v", checkProcPath, err)
	} else if p != nil {
		if err := l.deps.StopProc(*p, l.deps.StopGrace); err != nil {
			l.warn("stopping the check an earlier loop left running (pid %d): %v", p.PID, err)
		}
	}
	if err := l.Dir.SetCheckProc(nil); err != nil {
		l.warn("clearing the check an earlier loop left running (%s): %v", checkProcPath, err)
	}
	for {
		if err := l.drainInbox(ctx); err != nil {
			return l.finish(ctx, err)
		}
		l.crash("step:" + l.st.Step)
		var err error
		switch l.st.Step {
		case StepSetup:
			err = l.setup(ctx)
		case StepClarify:
			err = l.clarify(ctx)
		case StepImplement:
			err = l.implement(ctx)
		case StepPublish:
			err = l.publish(ctx)
		case StepChecks:
			err = l.checks(ctx)
		case StepCheckFix:
			err = l.checkFix(ctx)
		case StepReview:
			err = l.review(ctx)
		case StepFix:
			err = l.fix(ctx)
		default:
			err = fmt.Errorf("run.json names an unknown step %q", l.st.Step)
		}
		if err != nil {
			return l.finish(ctx, err)
		}
	}
}

// finish records how the loop came to an end.
func (l *Loop) finish(ctx context.Context, err error) error {
	var stop *Stop
	var end *End
	switch {
	case errors.As(err, &end):
		l.end(context.WithoutCancel(ctx), end)
		return nil
	case ctx.Err() != nil:
		l.mu.Lock()
		l.st.Status = run.Stopped
		l.st.Reason = "the loop exited before the run finished; kingpin resume goes on"
		_ = l.saveLocked()
		l.mu.Unlock()
		l.event(harness.Event{Kind: KindStopped, Text: l.st.Reason})
		l.notify(notify.Notice{Event: notify.Stopped, Reason: l.st.Reason})
		return ctx.Err()
	case errors.As(err, &stop):
	default:
		stop = &Stop{Reason: err.Error()}
	}
	l.mu.Lock()
	l.st.Status, l.st.Reason, l.st.ResumeRounds = run.Stopped, stop.Reason, stop.Rounds
	_ = l.saveLocked()
	l.mu.Unlock()
	l.event(harness.Event{Kind: KindStopped, Text: fmt.Sprintf("%s (%s goes on)", stop.Reason, ResumeCommand(l.st))})
	l.notify(notify.Notice{Event: notify.Stopped, Reason: stop.Reason})
	return nil
}

// end ends the run, and removes its worktree and a ship run's local branch
// unless something in them is uncommitted or unpushed. A local run's branch
// always stays. After a cancel, it says how to close a ship run's PR.
func (l *Loop) end(ctx context.Context, e *End) {
	why := RemoveWorktreeIfDone(ctx, l.st, l.deps)
	l.mu.Lock()
	l.st.Status, l.st.Reason, l.st.Ended, l.st.Ready = run.Ended, e.Reason, time.Now(), e.Ready
	l.st.Waiting = nil
	_ = l.saveLocked()
	l.mu.Unlock()
	l.event(harness.Event{Kind: KindEnded, Text: e.Reason})
	l.notify(notify.Notice{Event: notify.Ended, Reason: e.Reason, Ready: e.Ready})
	l.event(harness.Event{Kind: KindInfo, Text: why})
	if e == errCancel {
		if note := ClosePRNote(l.st); note != "" {
			l.event(harness.Event{Kind: KindInfo, Text: note})
		}
	}
}

// RemoveWorktreeIfDone removes an ended run's worktree when nothing in it is
// uncommitted or unpushed, and with it a ship run's local branch, which then
// holds nothing that origin lacks: left behind, it only makes the next run of
// the issue take the name <branch>-2. A local run's branch is the work, so it
// stays. A review run's branch is the PR's, or the branch it reviews, which
// was there before the run, so it stays. Origin's branch and the PR always
// stay. It says what it did, and why anything stays.
func RemoveWorktreeIfDone(ctx context.Context, st *run.State, d Deps) string {
	if st.Worktree == "" {
		return "the run has no worktree"
	}
	if _, err := os.Stat(st.Worktree); err != nil {
		return "the worktree " + st.Worktree + " is already gone"
	}
	if why := WhyWorktreeStays(ctx, st, d); why != "" {
		return fmt.Sprintf("kept the worktree %s: %s", st.Worktree, why)
	}
	if st.Local() {
		if err := d.RemoveWorktree(ctx, st.Repo, st.Worktree); err != nil {
			return fmt.Sprintf("kept the worktree %s: removing it failed: %v", st.Worktree, err)
		}
		if st.Kind == run.KindReview {
			return fmt.Sprintf("removed the worktree %s; the branch %s was there before the run, so it stays", st.Worktree, st.Branch)
		}
		return fmt.Sprintf("removed the worktree %s; the branch %s holds the work, and stays", st.Worktree, st.Branch)
	}
	// The commit those checks were made on: the branch is deleted only while
	// it is still there.
	head, headErr := d.Git(st.Worktree).Head(ctx)
	if err := d.RemoveWorktree(ctx, st.Repo, st.Worktree); err != nil {
		return fmt.Sprintf("kept the worktree %s: removing it failed: %v", st.Worktree, err)
	}
	if st.Kind == run.KindReview {
		if st.NoPR() {
			return fmt.Sprintf("removed the worktree %s; the branch %s was there before the run, so it stays", st.Worktree, st.Branch)
		}
		return fmt.Sprintf("removed the worktree %s; the branch %s is the PR's, so it stays", st.Worktree, st.Branch)
	}
	if headErr != nil {
		return fmt.Sprintf("removed the worktree %s; kept the branch %s: reading the worktree's HEAD failed: %v", st.Worktree, st.Branch, headErr)
	}
	if err := d.DeleteBranch(ctx, st.Repo, st.Branch, head); err != nil {
		return fmt.Sprintf("removed the worktree %s; deleting the branch %s failed: %v", st.Worktree, st.Branch, err)
	}
	return fmt.Sprintf("removed the worktree %s and the local branch %s: origin has all its commits", st.Worktree, st.Branch)
}

// WhyWorktreeStays says why RemoveWorktreeIfDone would keep a run's worktree,
// which is there: something in it is uncommitted or unpushed, or git could
// not tell. A local run checks only for uncommitted changes: its branch holds
// the work, so nothing asks origin whether it is pushed. It is "" when the
// worktree would go. It changes nothing.
func WhyWorktreeStays(ctx context.Context, st *run.State, d Deps) string {
	g := d.Git(st.Worktree)
	porcelain, err := g.Status(ctx)
	if err != nil {
		return fmt.Sprintf("git status failed: %v", err)
	}
	if porcelain != "" {
		return "it has uncommitted changes:\n" + porcelain
	}
	if st.Local() {
		return ""
	}
	n, err := g.Unpushed(ctx, st.Branch, st.Base)
	if err != nil {
		return fmt.Sprintf("could not tell whether it is pushed: %v", err)
	}
	if n > 0 {
		return fmt.Sprintf("%d commit(s) on it are not pushed", n)
	}
	return ""
}

// ClosePRNote tells a person how to close the PR of a ship run they
// canceled, or how to delete the branch on origin of a ship run with no pull
// request. A local run's branch holds the work and always stays, so its note
// gives the commands that delete the worktree and the branch, and a merged
// local run gets no note. kingpin leaves the branch there, since a person may
// cancel a run to finish it by hand. A review run's PR or branch was there
// before the run, so it gets no note; neither does a branch run with nothing
// on origin, nor one that recorded its merge, even when its branch is still
// on origin: the merge's own message named the command that deletes it then.
// Call it after RemoveWorktreeIfDone: while the worktree stays, so does the
// branch checked out in it, which gh pr close --delete-branch would fail to
// delete.
func ClosePRNote(st *run.State) string {
	if st.Kind == run.KindReview {
		return ""
	}
	if st.Local() {
		if st.Merged != nil {
			return ""
		}
		if st.Worktree != "" {
			if _, err := os.Stat(st.Worktree); err == nil {
				return fmt.Sprintf("the branch %s holds the work, and stays, checked out in the worktree %s; to delete both: git worktree remove --force %s && git branch -D %s", st.Branch, st.Worktree, st.Worktree, st.Branch)
			}
		}
		return fmt.Sprintf("the branch %s holds the work, and stays; to delete it: git branch -D %s", st.Branch, st.Branch)
	}
	if st.NoPR() {
		if st.Pushed == "" || st.Merged != nil {
			return ""
		}
		return fmt.Sprintf("the branch %s stays on origin; to delete it: git push origin --delete %s", st.Branch, st.Branch)
	}
	if st.PR == nil || st.PR.URL == "" {
		return ""
	}
	if _, err := os.Stat(st.Worktree); st.Worktree != "" && err == nil {
		return fmt.Sprintf("the PR %s stays open; to close it: gh pr close %s", st.PR.URL, st.PR.URL)
	}
	return fmt.Sprintf("the PR %s stays open; to close it and delete its branch: gh pr close %s --delete-branch", st.PR.URL, st.PR.URL)
}

func (l *Loop) git() Git { return l.deps.Git(l.st.Worktree) }

// baseRef is what the branch's own commits are counted from: the local base
// branch in a local run, and origin's base branch otherwise.
func (l *Loop) baseRef() string {
	if l.st.Local() {
		return "refs/heads/" + l.st.Base
	}
	return "origin/" + l.st.Base
}

func (l *Loop) crash(point string) {
	if l.deps.Crash != nil {
		l.deps.Crash(point)
	}
}

// save writes run.json.
func (l *Loop) save() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.saveLocked()
}

func (l *Loop) saveLocked() error { return l.Dir.Save(l.st) }

// event logs an event and passes it to the console.
func (l *Loop) event(e harness.Event) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	e.Run = l.Dir.ID
	l.whereMu.Lock()
	e.Step, e.Round, e.Task = l.where.step, l.where.round, l.where.task
	l.whereMu.Unlock()
	_ = l.Dir.Event(e)
	l.deps.Sink(e)
}

// notify tells Notify of a change in what the run asks of a person, unless
// the last notice said the same: each turn starts with running, and only the
// first of a row of them is news.
func (l *Loop) notify(n notify.Notice) {
	if l.deps.Notify == nil {
		return
	}
	l.notifyMu.Lock()
	same := n == l.notified
	l.notified = n
	l.notifyMu.Unlock()
	if same {
		return
	}
	if err := l.deps.Notify(n); err != nil {
		l.warn("the notify command failed: %v (the run goes on, and kingpin reports no later failure of it)", err)
	}
}

// forgetNotified makes the next notice news, whatever it says. A takeover
// needs it: the harness's own interface had the terminal, and what it told
// the terminal's plugin about itself may have replaced kingpin's last notice.
func (l *Loop) forgetNotified() {
	l.notifyMu.Lock()
	l.notified = notify.Notice{}
	l.notifyMu.Unlock()
}

// showQuestions shows the questions the run waits on: in its events, and to
// the notify command.
func (l *Loop) showQuestions(p *run.Pending) {
	l.event(harness.Event{Kind: KindQuestions, Role: profile.Lead, Text: RenderQuestions(p), Questions: p.N})
	l.notify(notify.Notice{Event: notify.Questions, Questions: len(p.Open())})
}

func (l *Loop) info(format string, a ...any) {
	l.event(harness.Event{Kind: KindInfo, Text: fmt.Sprintf(format, a...)})
}

func (l *Loop) warn(format string, a ...any) {
	l.event(harness.Event{Kind: KindWarning, Text: fmt.Sprintf(format, a...)})
}

// enter logs that the loop enters a step. The events that follow, up to the
// next step, are the step's, in the round it began in.
func (l *Loop) enter(step string) {
	l.moveTo(func(p *place) { p.step, p.round = step, l.st.Round })
	l.event(harness.Event{Kind: KindStep, Text: step})
}

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}
