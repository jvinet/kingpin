// Package notify runs the command that the config's notify key names each time
// a run's state changes in a way a person would want to know: the run works,
// it waits on them, or it stopped or ended. A terminal multiplexer's plugin,
// such as Pigeon in tmux, colors the run's tab from it, because a headless
// worker has no interface that could tell it.
package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The events: the word kingpin appends to the command.
const (
	Running   = "running"   // the run works: a turn, a push, or the wait for checks
	Questions = "questions" // the run waits on a person's answers
	Paused    = "paused"    // a person stopped a turn, and the loop waits for what next
	Stopped   = "stopped"   // the run stopped; kingpin resume goes on
	Ended     = "ended"     // the run ended
	Exit      = "exit"      // the process that ran the loop exits
)

// Notice is one change of a run's state.
type Notice struct {
	Event     string
	Questions int    // Questions: how many wait on a person
	Role      string // Paused: the role whose turn a person stopped
	Reason    string // Stopped and Ended: why; the command gets its first line
	Ready     bool   // Ended: whether a review found the PR ready to merge
}

// timeout bounds one run of the command, as hangman's client bounds its own
// notify command.
var timeout = 5 * time.Second

// Command is the notify command of the process that runs a run's loop.
type Command struct {
	argv  []string
	runID string
	code  string

	mu     sync.Mutex
	failed bool
}

// New returns the command argv for the run with ID run and the given code,
// which is empty for a run made before codes, or nil when argv is empty. A
// nil *Command sends nothing.
func New(argv []string, run, code string) *Command {
	if len(argv) == 0 {
		return nil
	}
	return &Command{argv: argv, runID: run, code: code}
}

// Send runs the command with the notice's event appended, and the notice in
// its environment, and waits for it to exit, for at most 5 seconds. The
// command gets no shell, no input and no output: kingpin's terminal stays
// kingpin's. Send returns the command's first failure, and nil for each one
// after it, because the person has been told.
func (c *Command) Send(n Notice) error {
	if c == nil {
		return nil
	}
	err := c.run(n)
	if err == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failed {
		return nil
	}
	c.failed = true
	return err
}

func (c *Command) run(n Notice) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	argv := append(append([]string(nil), c.argv...), n.Event)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), c.env(n)...)
	// A group of its own, as each worker has: a Ctrl-C typed at the console
	// reaches kingpin, and does not cut the command off halfway.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("%s %s: still running after %s, so it was killed", argv[0], n.Event, timeout)
	default:
		return fmt.Errorf("%s %s: %w", argv[0], n.Event, err)
	}
}

// firstLine is a reason's first line: a stop's reason can end with a
// command's whole error output.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}

// env is the notice as the command sees it. Every variable is set, and is
// empty when the event has no value for it, so that a value in kingpin's own
// environment, such as a KINGPIN_RUN that a person exported, never reaches the
// command as this run's.
func (c *Command) env(n Notice) []string {
	var questions, role, reason, ready string
	switch n.Event {
	case Questions:
		questions = strconv.Itoa(n.Questions)
	case Paused:
		role = n.Role
	case Stopped:
		reason = firstLine(n.Reason)
	case Ended:
		reason, ready = firstLine(n.Reason), strconv.FormatBool(n.Ready)
	}
	return []string{
		"KINGPIN_PID=" + strconv.Itoa(os.Getpid()),
		"KINGPIN_RUN=" + c.runID,
		"KINGPIN_RUN_CODE=" + c.code,
		"KINGPIN_QUESTIONS=" + questions,
		"KINGPIN_PAUSED_ROLE=" + role,
		"KINGPIN_REASON=" + reason,
		"KINGPIN_READY=" + ready,
	}
}
