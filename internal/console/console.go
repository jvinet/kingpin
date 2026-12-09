package console

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
)

// Input modes.
const (
	modeNormal    = iota
	modeAnswering // reading answers to the lead's questions, one per line
	modeStopped   // a Ctrl-C stopped a turn: a message, Enter, /takeover or /cancel
	modeExit      // a Ctrl-C with no turn running: a second one exits
)

// Input is something a person can type at the console.
type Input struct {
	Keys string // what to type
	Does string // what it does
}

// Inputs lists what the console takes. Its /help prints them, and so do the
// help pages of the commands that run a console.
var Inputs = []Input{
	{"<message>", "Send the lead a message: it stops the running turn, or waits for the next one"},
	{"@sidekick <message>", "The same, for the sidekick"},
	{"Ctrl-C", "Stop the running turn. Then Enter continues it, a message continues it with the message, and Ctrl-C again leaves"},
	{"/takeover [role]", "Open the lead's or the sidekick's session in its harness, on this terminal"},
	{"/cancel", "End the run"},
	{"/exit", "Leave; kingpin resume goes on with the run"},
	{"/help", "List these"},
}

// help is the console's /help.
func help() string {
	w := 0
	for _, in := range Inputs {
		w = max(w, len(in.Keys))
	}
	var b strings.Builder
	b.WriteString("Lines you type:")
	for _, in := range Inputs {
		fmt.Fprintf(&b, "\n  %-*s  %s", w, in.Keys, in.Does)
	}
	return b.String()
}

// Console is the foreground terminal of `kingpin ship`, `review` and
// `resume`: it prints what `kingpin watch` prints and reads lines at a prompt
// on the last line. When stdin and stdout are not both terminals, it prints
// plain lines and reads plain lines from stdin until they end.
type Console struct {
	dir   *run.Dir
	exit  func()
	wake  chan struct{}
	out   io.Writer // plain mode's output
	stdin io.Reader // plain mode's input
	color bool      // the lines carry ANSI styles

	raw    bool
	tty    *os.File
	in     *ttyReader
	t      *term.Terminal
	state  *term.State
	winch  chan os.Signal
	closed atomic.Bool

	inputEnded atomic.Bool
	handing    atomic.Bool // the terminal is handed to a harness

	mu      sync.Mutex
	prompt  string // the prompt on the screen
	running string // the role whose turn runs
	mode    int
	stopped string // the role a Ctrl-C stopped
	pending *run.Pending
	open    []int
	answers []run.Answer
}

// New opens the console for a run. exit is called to leave: a second Ctrl-C,
// or /exit. color styles the lines; the caller decides it from standard
// output and the environment, as for kingpin watch.
func New(dir *run.Dir, exit func(), color bool) *Console {
	// Plain mode's input and output are taken here, not where they are used:
	// its reader outlives the loop, and nothing waits for it to see the end
	// of its input.
	c := &Console{dir: dir, exit: exit, wake: make(chan struct{}, 1), out: os.Stdout, stdin: os.Stdin, color: color}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return c
	}
	// A separate open of the terminal is non-blocking and registered with Go's
	// poller, so a takeover can interrupt a pending read with a deadline,
	// without changing the flags of the shell's own stdin.
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return c
	}
	c.tty = tty
	st, err := term.MakeRaw(c.fd())
	if err != nil {
		tty.Close()
		c.tty = nil
		return c
	}
	c.raw, c.state = true, st
	c.in = &ttyReader{f: tty, onCtrlC: c.CtrlC}
	c.in.cond = sync.NewCond(&c.in.mu)
	c.t = term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{c.in, tty}, "kingpin> ")
	c.prompt = "kingpin> "
	c.resize()
	c.winch = make(chan os.Signal, 1)
	signal.Notify(c.winch, syscall.SIGWINCH)
	go func() {
		for range c.winch {
			c.resize()
		}
	}()
	return c
}

// fd is the terminal's descriptor. (*os.File).Fd would put the file in
// blocking mode, and a read deadline, which a takeover pauses the reader
// with, would then no longer interrupt a read.
func (c *Console) fd() int {
	fd := -1
	if rc, err := c.tty.SyscallConn(); err == nil {
		_ = rc.Control(func(f uintptr) { fd = int(f) })
	}
	return fd
}

func (c *Console) resize() {
	if w, h, err := term.GetSize(c.fd()); err == nil {
		_ = c.t.SetSize(w, h)
	}
}

// Raw reports whether the console drives a terminal; only then can it hand
// the terminal over.
func (c *Console) Raw() bool { return c.raw }

// Wake receives whenever the console leaves a message in inbox/.
func (c *Console) Wake() <-chan struct{} { return c.wake }

// Println prints a line above the prompt.
func (c *Console) Println(s string) { c.println(s) }

// Close restores the terminal.
func (c *Console) Close() {
	if c.closed.Swap(true) || !c.raw {
		return
	}
	signal.Stop(c.winch)
	close(c.winch)
	c.in.close()
	_ = term.Restore(c.fd(), c.state)
	fmt.Fprint(c.tty, "\r\n")
	c.tty.Close()
}

func (c *Console) println(s string) {
	if c.handing.Load() || c.closed.Load() {
		return
	}
	if c.raw {
		_, _ = c.t.Write([]byte(s + "\n"))
		return
	}
	fmt.Fprintln(c.out, s)
}

func (c *Console) width() int {
	if !c.raw {
		return 0
	}
	w, _, err := term.GetSize(c.fd())
	if err != nil {
		return 0
	}
	return w
}

// Sink prints an event, and follows the run: which role's turn runs, and
// when the run waits on questions.
func (c *Console) Sink(e harness.Event) {
	c.mu.Lock()
	var notes []string
	switch e.Kind {
	case flow.KindTurn:
		// A turn starts: the run waits neither on answers nor on a stopped turn.
		c.running, c.mode = e.Role, modeNormal
	case flow.KindTurnEnd:
		c.running = ""
	case flow.KindQuestions:
		if st, err := c.dir.Load(); err == nil && st.Waiting != nil && len(st.Waiting.Open()) > 0 {
			c.pending, c.open, c.answers = st.Waiting, st.Waiting.Open(), nil
			c.mode = modeAnswering
			notes = append(notes, fmt.Sprintf("Answer %s one line at a time: a letter picks that option, and an empty line takes the lead's recommendation. /takeover lead talks it through instead.", numbers(c.open)))
		}
	case flow.KindAnswers:
		if c.mode == modeAnswering {
			c.mode = modeNormal
		}
	case flow.KindPaused:
		if c.mode != modeStopped {
			c.mode, c.stopped = modeStopped, e.Role
			notes = append(notes, stoppedHelp(e.Role))
		}
	}
	c.setPrompt()
	c.mu.Unlock()
	if line := Render(WithReply(c.dir, e), c.width(), c.color); line != "" {
		c.println(line)
	}
	for _, n := range notes {
		c.println(n)
	}
}

func numbers(idx []int) string {
	if len(idx) == 1 {
		return fmt.Sprintf("question %d", idx[0]+1)
	}
	var s []string
	for _, i := range idx {
		s = append(s, fmt.Sprint(i+1))
	}
	return "questions " + strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

func stoppedHelp(role string) string {
	if role == profile.Reviewer {
		return "The reviewer's turn is stopped. Press Enter to continue it, or type /cancel. The reviewer takes no messages. Ctrl-C again leaves the run for kingpin resume."
	}
	return fmt.Sprintf("The %s's turn is stopped. Type a message to continue it, press Enter to continue with only the note that it was stopped, or type /takeover or /cancel. Ctrl-C again leaves the run for kingpin resume.", role)
}

// setPrompt names what a typed line does, and redraws the prompt. Called with
// c.mu held.
func (c *Console) setPrompt() {
	if !c.raw || c.handing.Load() || c.closed.Load() {
		return
	}
	p := "kingpin> "
	switch {
	case c.mode == modeAnswering && len(c.answers) < len(c.open):
		p = fmt.Sprintf("answer %d> ", c.open[len(c.answers)]+1)
	case c.mode == modeStopped:
		p = c.stopped + " (stopped)> "
	case c.running != "":
		p = c.running + "> "
	}
	if p == c.prompt {
		return
	}
	c.prompt = p
	c.t.SetPrompt(p)
	// An empty write redraws the prompt, and what is typed after it, if they
	// are on the screen.
	_, _ = c.t.Write(nil)
}

func (c *Console) post(m run.Message) error {
	if err := c.dir.Post(m); err != nil {
		return err
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return nil
}

// Run reads lines until ctx is done or the input ends.
func (c *Console) Run(ctx context.Context) {
	defer c.inputEnded.Store(true)
	if !c.raw {
		c.runPlain(ctx)
		return
	}
	go func() {
		<-ctx.Done()
		c.in.close()
	}()
	c.println(help())
	for ctx.Err() == nil {
		line, err := c.t.ReadLine()
		if err != nil || c.in.closed.Load() {
			return
		}
		c.Line(line)
	}
}

func (c *Console) runPlain(ctx context.Context) {
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(c.stdin)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case l, ok := <-lines:
			if !ok {
				return // stdin ended: the run goes on without input
			}
			c.Line(l)
		}
	}
}

// CtrlC acts on a Ctrl-C, typed at the console or sent as SIGINT: it stops
// the running turn, and a second one leaves. With no input left to choose
// what next with, the first one leaves.
func (c *Console) CtrlC() {
	if c.handing.Load() {
		return // it was for the harness that has the terminal
	}
	c.mu.Lock()
	var say string
	leave := false
	switch {
	case c.inputEnded.Load() || c.mode == modeStopped || c.mode == modeExit:
		leave = true
	case c.running != "":
		if err := c.post(run.Message{Kind: run.MsgInterrupt}); err != nil {
			say = "kingpin: " + err.Error()
			break
		}
		c.mode, c.stopped = modeStopped, c.running
		say = stoppedHelp(c.stopped)
	default:
		c.mode = modeExit
		say = "No turn is running. Ctrl-C again leaves the run for kingpin resume."
	}
	c.setPrompt()
	c.mu.Unlock()
	if leave {
		c.println("Leaving; kingpin resume goes on with the run.")
		go c.exit()
		return
	}
	c.println(say)
}

// Line acts on a line a person typed.
func (c *Console) Line(line string) {
	c.mu.Lock()
	out := c.line(strings.TrimSpace(line))
	c.setPrompt()
	c.mu.Unlock()
	for _, s := range out {
		c.println(s)
	}
}

// line acts on a line and returns what to print. Called with c.mu held.
func (c *Console) line(text string) []string {
	if strings.HasPrefix(text, "/") {
		return c.command(text)
	}
	switch c.mode {
	case modeAnswering:
		if bad := c.pending.Questions[c.open[len(c.answers)]].CheckAnswer(text); bad != "" {
			return []string{"kingpin: " + bad + "."}
		}
		c.answers = append(c.answers, run.Answer{Answer: text, Default: text == ""})
		if len(c.answers) < len(c.open) {
			return nil
		}
		if err := c.post(run.Message{Kind: run.MsgAnswers, Questions: c.pending.N, Answers: c.answers}); err != nil {
			c.answers = c.answers[:len(c.answers)-1]
			return []string{"kingpin: " + err.Error()}
		}
		c.mode = modeNormal
		return []string{fmt.Sprintf("Sent %s to the lead.", plural(len(c.answers), "answer", "answers"))}
	case modeStopped:
		if text == "" {
			if err := c.post(run.Message{Kind: run.MsgContinue}); err != nil {
				return []string{"kingpin: " + err.Error()}
			}
			c.mode = modeNormal
			return []string{"The " + c.stopped + " goes on."}
		}
		if c.stopped == profile.Reviewer {
			return []string{"The reviewer takes no messages: press Enter to continue its turn, or type /cancel."}
		}
		if err := c.post(run.Message{Kind: run.MsgSteer, To: c.stopped, Text: text}); err != nil {
			return []string{"kingpin: " + err.Error()}
		}
		c.mode = modeNormal
		return []string{"The " + c.stopped + " goes on with your message."}
	}
	c.mode = modeNormal
	if text == "" {
		return nil
	}
	to := profile.Lead
	for _, r := range []string{profile.Lead, profile.Sidekick, profile.Reviewer} {
		if rest, ok := strings.CutPrefix(text, "@"+r); ok && (rest == "" || rest[0] == ' ') {
			to, text = r, strings.TrimSpace(rest)
		}
	}
	if to == profile.Reviewer {
		return []string{"The reviewer takes no messages: a review a person steered is no longer an independent sample."}
	}
	if text == "" {
		return nil
	}
	if err := c.post(run.Message{Kind: run.MsgSteer, To: to, Text: text}); err != nil {
		return []string{"kingpin: " + err.Error()}
	}
	if c.running == to {
		return []string{"→ " + to + ": its turn stops, and goes on with your message"}
	}
	return []string{"→ " + to + ": the message waits at the top of its next turn"}
}

// command runs a /command and returns what to print. Called with c.mu held.
func (c *Console) command(text string) []string {
	f := strings.Fields(text)
	switch f[0] {
	case "/cancel":
		if err := c.post(run.Message{Kind: run.MsgCancel}); err != nil {
			return []string{"kingpin: " + err.Error()}
		}
		return []string{"Canceling the run."}
	case "/exit", "/quit":
		go c.exit()
		return []string{"Leaving; kingpin resume goes on with the run."}
	case "/takeover":
		if !c.raw {
			return []string{"/takeover needs a terminal"}
		}
		role := c.running
		switch {
		case len(f) > 1:
			role = f[1]
		case c.mode == modeStopped:
			role = c.stopped
		case role == "":
			role = profile.Lead
		}
		if role != profile.Lead && role != profile.Sidekick {
			return []string{"/takeover takes lead or sidekick: the reviewer cannot be taken over"}
		}
		if err := c.post(run.Message{Kind: run.MsgTakeover, To: role}); err != nil {
			return []string{"kingpin: " + err.Error()}
		}
		if c.mode == modeStopped {
			c.mode = modeNormal
		}
		return []string{"Handing the terminal to the " + role + "'s session…"}
	case "/help":
		return []string{help()}
	}
	return []string{"unknown command " + f[0] + "\n" + help()}
}

// Takeover runs a role's session in its harness's own interface, on the
// terminal, from dir. The console's own reading pauses until it exits.
func (c *Console) Takeover(ctx context.Context, argv []string, dir string) error {
	if !c.raw || len(argv) == 0 {
		return errors.New("taking a session over needs the terminal")
	}
	c.mu.Lock()
	c.handing.Store(true)
	c.mu.Unlock()
	c.in.pause()
	_ = term.Restore(c.fd(), c.state)
	// A Ctrl-C typed while the harness runs reaches kingpin too, because they
	// share the terminal's process group: catch it, so it does not end
	// kingpin. A caught signal reverts to its default in the child; CtrlC
	// ignores it while the harness has the terminal.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	fmt.Fprintf(c.tty, "\n--- %s, in %s. Exit it to give the terminal back to kingpin. ---\n", strings.Join(argv, " "), dir)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	if st, rerr := term.MakeRaw(c.fd()); rerr == nil {
		c.state = st
	}
	c.in.resume()
	c.mu.Lock()
	c.handing.Store(false)
	c.setPrompt()
	c.mu.Unlock()
	c.println("--- back in kingpin ---")
	return err
}

// ttyReader reads the terminal for x/term. It acts on a Ctrl-C itself, and
// can be paused while a harness has the terminal.
//
// x/term never sees a Ctrl-C (0x03) or a Ctrl-D (0x04): on either, its
// ReadLine returns io.EOF without consuming the byte, so every later call
// returns io.EOF again (golang.org/x/term v0.48.0, terminal.go:827-833).
type ttyReader struct {
	f       *os.File
	onCtrlC func()
	closed  atomic.Bool

	mu     sync.Mutex
	cond   *sync.Cond
	paused bool
}

func (r *ttyReader) Read(p []byte) (int, error) {
	for {
		r.mu.Lock()
		for r.paused && !r.closed.Load() {
			r.cond.Wait()
		}
		r.mu.Unlock()
		if r.closed.Load() {
			return 0, io.EOF
		}
		n, err := r.f.Read(p)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue // a pause or a close interrupted the read
		}
		n = r.filter(p[:n])
		if n == 0 && err == nil {
			continue
		}
		return n, err
	}
}

// filter takes the Ctrl-C and Ctrl-D bytes out of b, acts on each Ctrl-C,
// and returns how many bytes are left.
func (r *ttyReader) filter(b []byte) int {
	k := 0
	for _, c := range b {
		switch c {
		case 0x03:
			if r.onCtrlC != nil {
				r.onCtrlC()
			}
		case 0x04:
		default:
			b[k] = c
			k++
		}
	}
	return k
}

func (r *ttyReader) pause() {
	r.mu.Lock()
	r.paused = true
	r.mu.Unlock()
	_ = r.f.SetReadDeadline(time.Now())
}

func (r *ttyReader) resume() {
	_ = r.f.SetReadDeadline(time.Time{})
	r.mu.Lock()
	r.paused = false
	r.cond.Broadcast()
	r.mu.Unlock()
}

func (r *ttyReader) close() {
	r.closed.Store(true)
	_ = r.f.SetReadDeadline(time.Now())
	r.mu.Lock()
	r.cond.Broadcast()
	r.mu.Unlock()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
