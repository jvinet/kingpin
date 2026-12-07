package tui

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
)

// The tests in this file run the TUI as kingpin runs it, as a Bubble Tea
// program, on pipes rather than a terminal. What other goroutines send it
// (the loop's events, a takeover, a Ctrl-C, the loop's end) goes through the
// program's event loop, as it does in kingpin.

// patience bounds each wait for a state that must come. It decides only how
// long a broken TUI takes to fail, never whether a test passes.
const patience = 10 * time.Second

// program is a TUI running as a Bubble Tea program.
type program struct {
	t     *testing.T
	a     *App
	keys  *os.File      // the program's input: what is typed
	out   *syncBuffer   // its output: what the terminal shows
	seen  chan struct{} // a message went through the event loop
	ended chan struct{} // closed once Run has returned
	err   error         // what Run returned
}

func start(t *testing.T, a *App) *program {
	t.Helper()
	in, keys, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p := &program{t: t, a: a, keys: keys, out: &syncBuffer{}, seen: make(chan struct{}, 1), ended: make(chan struct{})}
	a.progOpts = []tea.ProgramOption{
		tea.WithInput(in), tea.WithOutput(p.out), tea.WithWindowSize(120, 40), tea.WithFilter(p.filter),
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(p.ended)
		p.err = a.Run(ctx)
	}()
	t.Cleanup(func() {
		defer func() {
			cancel()
			_ = keys.Close()
			_ = in.Close()
		}()
		select {
		case <-p.ended:
			return
		default:
		}
		// The program is ended as a person ends it, not through its
		// context: a program killed that way closes its input while
		// Bubble Tea's reader still polls it, and the race detector
		// reports the race.
		if p.a.send(quitMsg{}) {
			p.waitEnded("quit")
		}
	})
	return p
}

// quitMsg quits the program.
type quitMsg struct{}

// probeMsg runs fn on the event loop, between two messages, where the model
// may be read without a race.
type probeMsg struct {
	fn   func(*App)
	done chan struct{}
}

// probed takes a probe's place, so that Update still listens for the next
// message from another goroutine.
type probed struct{}

func (p *program) filter(m tea.Model, msg tea.Msg) tea.Msg {
	if o, ok := msg.(outsideMsg); ok {
		switch om := o.m.(type) {
		case probeMsg:
			om.fn(m.(*App))
			close(om.done)
			return outsideMsg{m: probed{}}
		case quitMsg:
			return tea.QuitMsg{}
		}
	}
	select {
	case p.seen <- struct{}{}:
	default:
	}
	return msg
}

// probe runs fn on the event loop.
func (p *program) probe(fn func(*App)) {
	p.t.Helper()
	pr := probeMsg{fn: fn, done: make(chan struct{})}
	if !p.a.send(pr) {
		p.t.Fatal("the TUI has ended")
	}
	select {
	case <-pr.done:
	case <-p.ended:
		p.t.Fatal("the TUI ended before it read the probe")
	}
}

// waitFor waits until cond holds, checking it on the event loop after each
// message that could have changed it.
func (p *program) waitFor(what string, cond func(*App) bool) {
	p.t.Helper()
	deadline := time.After(patience)
	for {
		ok := false
		p.probe(func(a *App) { ok = cond(a) })
		if ok {
			return
		}
		select {
		case <-p.seen:
		case <-deadline:
			p.t.Fatalf("%s: not after %v", what, patience)
		}
	}
}

// waitEnded waits for Run to return.
func (p *program) waitEnded(what string) {
	p.t.Helper()
	select {
	case <-p.ended:
	case <-time.After(patience):
		p.t.Fatalf("%s: the TUI still runs after %v", what, patience)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(b)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// What the loop logs shows: the loop writes the event to events.jsonl, and
// its sink tells the TUI to read it.
func TestTheProgramShowsWhatTheLoopLogs(t *testing.T) {
	f := newFixture(t).running()
	a := New(Options{Dir: f.dir, Foreground: true})
	p := start(t, a)
	for _, text := range []string{"Found it.", "Fixing it."} {
		f.log(harness.Event{Kind: harness.KindText, Turn: 1, Role: profile.Lead, Text: text})
		a.Sink(harness.Event{})
		p.waitFor("the event shows", func(a *App) bool {
			return slices.Contains(logTexts(a), "text "+text) && strings.Contains(strings.Join(screen(a), "\n"), text)
		})
	}
}

// A takeover hands the terminal to the session, in the directory it names,
// until the session exits. A Ctrl-C while the session has the terminal is
// the session's: it stops no turn.
func TestATakeoverHasTheTerminalUntilTheSessionExits(t *testing.T) {
	f := newFixture(t).running()
	a := New(Options{Dir: f.dir, Foreground: true})
	p := start(t, a)
	p.waitFor("the screen is sized", func(a *App) bool { return a.width == 120 })

	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	if err := syscall.Mkfifo(ready, 0o600); err != nil {
		t.Fatal(err)
	}
	// The session says it runs, then reads a line from the terminal, and
	// leaves a file where it ran.
	argv := []string{"sh", "-c", `echo > ready; read line; echo "the session read: $line"; echo "$line" > here`}
	took := make(chan error, 1)
	go func() { took <- a.Takeover(context.Background(), argv, dir) }()
	// Opening the FIFO blocks until the session opens it too, so it is
	// opened on a goroutine: a session that never runs then fails the test,
	// rather than hanging it.
	started := make(chan error, 1)
	go func() {
		fifo, err := os.Open(ready)
		if err == nil {
			_, err = fifo.Read(make([]byte, 1))
			_ = fifo.Close()
		}
		started <- err
	}()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-took:
		t.Fatalf("the takeover returned before the session ran: %v", err)
	case <-time.After(patience):
		t.Fatalf("the session did not start in %s", dir)
	}

	interrupted := make(chan struct{})
	go func() {
		a.Interrupt()
		close(interrupted)
	}()
	select {
	case <-interrupted:
	case <-time.After(patience):
		t.Fatal("a Ctrl-C during a takeover blocks")
	}
	if _, err := p.keys.WriteString("typed in the session\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-took:
		if err != nil {
			t.Fatalf("takeover: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("the takeover did not return when the session exited")
	}

	if b, err := os.ReadFile(filepath.Join(dir, "here")); err != nil || string(b) != "typed in the session\n" {
		t.Errorf("the session ran in %s and read %q (%v)", dir, b, err)
	}
	for _, want := range []string{"--- sh -c echo > ready;", ", in " + dir + ". Exit it to give the terminal back to kingpin. ---", "the session read: typed in the session"} {
		if !strings.Contains(p.out.String(), want) {
			t.Errorf("the terminal lacks %q", want)
		}
	}
	p.waitFor("back in kingpin", func(a *App) bool { return strings.Contains(a.flash, "Back in kingpin.") })
	p.probe(func(a *App) {
		if a.handing.Load() || a.mode != modeNormal {
			t.Errorf("after the takeover: handing %v, mode %d", a.handing.Load(), a.mode)
		}
	})
	if ms := f.inbox(); len(ms) != 0 {
		t.Errorf("the session's Ctrl-C reached the loop: %v", ms)
	}

	// A session that fails says so, and the TUI goes on.
	err := a.Takeover(context.Background(), []string{"sh", "-c", "exit 3"}, dir)
	if err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("a failed session: %v", err)
	}
	p.waitFor("back in kingpin", func(a *App) bool { return !a.handing.Load() })
}

// Leaving in the foreground stops the loop, and the TUI ends once the loop
// has returned. After that, what the loop's goroutines send it is dropped:
// nothing waits on a TUI that has gone.
func TestLeavingEndsTheProgramOnceTheLoopReturns(t *testing.T) {
	f := newFixture(t).running()
	left := make(chan struct{})
	a := New(Options{Dir: f.dir, Foreground: true, Leave: func() { close(left) }})
	p := start(t, a)
	a.Interrupt() // stops the running turn
	p.waitFor("the turn is stopped", func(a *App) bool { return a.mode == modeStopped })
	a.Interrupt() // leaves
	select {
	case <-left:
	case <-time.After(patience):
		t.Fatal("a second Ctrl-C did not stop the loop")
	}
	p.probe(func(a *App) {
		if !a.leaving {
			t.Error("the TUI does not say it is leaving")
		}
	})
	a.LoopDone(context.Canceled)
	p.waitEnded("the loop returned")
	if p.err != nil {
		t.Errorf("Run: %v", p.err)
	}
	if ms := f.inbox(); len(ms) != 1 || ms[0].Kind != run.MsgInterrupt {
		t.Errorf("inbox %v, want the one interrupt", ms)
	}

	gone := make(chan error, 1)
	go func() {
		a.Sink(harness.Event{})
		a.Interrupt()
		a.LoopDone(nil)
		gone <- a.Takeover(context.Background(), []string{"true"}, t.TempDir())
	}()
	select {
	case err := <-gone:
		if !errors.Is(err, errClosed) {
			t.Errorf("a takeover after the TUI ended: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("a call into a TUI that has ended blocks")
	}
}
