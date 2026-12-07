package tui

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"

	"github.com/pinpredict/kingpin/internal/harness"
)

// Run shows the TUI until it quits. In the foreground it quits once the loop
// has returned and the person leaves; watching, whenever the person leaves.
func (a *App) Run(ctx context.Context) error {
	defer close(a.finished)
	opts := []tea.ProgramOption{tea.WithContext(ctx)}
	if a.opts.Foreground {
		// The caller catches SIGINT, SIGTERM and SIGHUP, and decides what
		// each does to the loop: a Ctrl-C typed while a session has the
		// terminal is one of them, and must not end kingpin.
		opts = append(opts, tea.WithoutSignalHandler())
	}
	opts = append(opts, a.progOpts...)
	_, err := tea.NewProgram(a, opts...).Run()
	switch {
	case errors.Is(err, tea.ErrInterrupted):
		return nil // a SIGINT, while watching: the person leaves
	case err != nil && ctx.Err() != nil:
		return nil
	}
	return err
}

// Sink takes an event the loop logged. The loop has written it to
// events.jsonl first, and the TUI reads it from there, as it reads every
// other event.
func (a *App) Sink(harness.Event) {
	select {
	case a.changed <- struct{}{}:
	default:
	}
}

// Wake receives whenever the TUI leaves a message in inbox/.
func (a *App) Wake() <-chan struct{} { return a.wake }

// Takeover runs a role's session in its harness's own interface, on the
// terminal, from dir, and returns when the session exits. The TUI gives the
// terminal back to the session for that time.
func (a *App) Takeover(ctx context.Context, argv []string, dir string) error {
	done := make(chan error, 1)
	if !a.send(takeoverMsg{ctx: ctx, argv: argv, dir: dir, done: done}) {
		return errClosed
	}
	// The session runs under ctx, so a stopped loop ends it, and done
	// follows. Returning before it, the loop would go on while the session
	// still has the terminal.
	select {
	case err := <-done:
		return err
	case <-a.finished:
		return errClosed
	}
}

var errClosed = errors.New("the TUI has closed: taking a session over needs it")

// Interrupt is a SIGINT: what a Ctrl-C does. While a session has the
// terminal, the Ctrl-C was the session's, and kingpin ignores it.
func (a *App) Interrupt() {
	if a.handing.Load() {
		return
	}
	a.send(interruptMsg{})
}

// LoopDone tells the TUI that the foreground loop has returned, and how.
func (a *App) LoopDone(err error) { a.send(loopDoneMsg{err: err}) }

// outsideMsg carries a message from another goroutine into the TUI.
type outsideMsg struct{ m tea.Msg }

// send gives the TUI a message from another goroutine. It reports false
// once the TUI has closed.
func (a *App) send(m tea.Msg) bool {
	select {
	case a.msgs <- m:
		return true
	case <-a.finished:
		return false
	}
}

// listen waits for the next message from another goroutine.
func (a *App) listen() tea.Cmd {
	msgs, finished := a.msgs, a.finished
	return func() tea.Msg {
		select {
		case m := <-msgs:
			return outsideMsg{m}
		case <-finished:
			return nil
		}
	}
}
