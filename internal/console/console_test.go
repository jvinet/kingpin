package console

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/term"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

type rig struct {
	c     *Console
	dir   *run.Dir
	out   *bytes.Buffer
	exits *atomic.Int32
}

// newRig makes a plain-mode console on a run with a sidekick. Everything runs
// on the test's goroutine except the exit callback, which CtrlC and /exit
// start on their own: tests that reach it run in a synctest bubble and wait
// for it with synctest.Wait.
func newRig(t *testing.T) *rig {
	t.Helper()
	dir, err := run.Create(t.TempDir(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	side := profile.Binding{Name: "pi:x", Profile: harness.Profile{Harness: "pi", Model: "x"}}
	if err := dir.Save(&run.State{ID: "r-1", Status: run.Running, Bindings: profile.Bindings{Sidekick: &side}}); err != nil {
		t.Fatal(err)
	}
	r := &rig{dir: dir, out: &bytes.Buffer{}, exits: &atomic.Int32{}}
	r.c = &Console{dir: dir, exit: func() { r.exits.Add(1) }, wake: make(chan struct{}, 1), out: r.out}
	return r
}

// take returns the messages in the inbox, and empties it.
func (r *rig) take(t *testing.T) []run.Message {
	t.Helper()
	msgs, err := r.dir.Inbox()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if err := r.dir.Consume(m); err != nil {
			t.Fatal(err)
		}
	}
	return msgs
}

func (r *rig) event(kind, role string) {
	r.c.Sink(harness.Event{Kind: kind, Role: role, Time: time.Unix(0, 0), Text: "x"})
}

func one(t *testing.T, msgs []run.Message) run.Message {
	t.Helper()
	if len(msgs) != 1 {
		t.Fatalf("want one message, got %+v", msgs)
	}
	return msgs[0]
}

func TestALineSteersTheLead(t *testing.T) {
	r := newRig(t)
	r.event(flow.KindTurn, profile.Lead)
	r.c.Line("  use the cache  ")
	m := one(t, r.take(t))
	if m.Kind != run.MsgSteer || m.To != profile.Lead || m.Text != "use the cache" {
		t.Fatalf("%+v", m)
	}
	if !strings.Contains(r.out.String(), "its turn stops") {
		t.Errorf("the console did not say the running turn stops:\n%s", r.out)
	}
	select {
	case <-r.c.Wake():
	default:
		t.Error("posting did not wake the loop")
	}
	// With the lead's turn over, a message waits for its next one.
	r.event(flow.KindTurnEnd, profile.Lead)
	r.c.Line("and log it")
	one(t, r.take(t))
	if !strings.Contains(r.out.String(), "waits at the top of its next turn") {
		t.Errorf("the console did not say the message waits:\n%s", r.out)
	}
}

func TestAtAddressesARole(t *testing.T) {
	r := newRig(t)
	r.c.Line("@sidekick check the parser")
	if m := one(t, r.take(t)); m.To != profile.Sidekick || m.Text != "check the parser" {
		t.Fatalf("%+v", m)
	}
	r.c.Line("@sidekicks are good")
	if m := one(t, r.take(t)); m.To != profile.Lead || m.Text != "@sidekicks are good" {
		t.Fatalf("a word that only starts with @sidekick addressed the sidekick: %+v", m)
	}
	r.c.Line("@reviewer look at a.go")
	if msgs := r.take(t); len(msgs) != 0 {
		t.Fatalf("a message reached the reviewer: %+v", msgs)
	}
	if !strings.Contains(r.out.String(), "reviewer takes no messages") {
		t.Errorf("the console did not refuse:\n%s", r.out)
	}
}

func TestAnswersGoInTheOrderOfTheOpenQuestions(t *testing.T) {
	r := newRig(t)
	st, _ := r.dir.Load()
	q := func(s string) status.Question {
		return status.Question{Question: s, Recommendation: "r", Cost: status.Expensive}
	}
	st.Waiting = &run.Pending{N: 4, Questions: []status.Question{q("one"), q("two"), q("three")},
		Auto: []*run.Answer{nil, {Answer: "r", Default: true}, nil}}
	if err := r.dir.Save(st); err != nil {
		t.Fatal(err)
	}
	r.event(flow.KindQuestions, profile.Lead)
	if !strings.Contains(r.out.String(), "Answer questions 1 and 3") {
		t.Errorf("the console did not name the open questions:\n%s", r.out)
	}
	r.c.Line("the first way")
	if msgs := r.take(t); len(msgs) != 0 {
		t.Fatalf("answers went before every open question had one: %+v", msgs)
	}
	r.c.Line("")
	m := one(t, r.take(t))
	if m.Kind != run.MsgAnswers || m.Questions != 4 || len(m.Answers) != 2 ||
		m.Answers[0].Answer != "the first way" || m.Answers[0].Default || !m.Answers[1].Default {
		t.Fatalf("%+v", m)
	}
	// Answered: the next line is a message again.
	r.c.Line("thanks")
	if m := one(t, r.take(t)); m.Kind != run.MsgSteer {
		t.Fatalf("%+v", m)
	}
}

func TestCtrlCStopsTheTurnThenEnterContinuesIt(t *testing.T) {
	r := newRig(t)
	r.event(flow.KindTurn, profile.Lead)
	r.c.CtrlC()
	if m := one(t, r.take(t)); m.Kind != run.MsgInterrupt {
		t.Fatalf("%+v", m)
	}
	r.event(flow.KindTurnEnd, profile.Lead)
	r.event(flow.KindPaused, profile.Lead)
	if n := strings.Count(r.out.String(), "turn is stopped"); n != 1 {
		t.Errorf("the stopped turn's choices printed %d times:\n%s", n, r.out)
	}
	r.c.Line("")
	if m := one(t, r.take(t)); m.Kind != run.MsgContinue {
		t.Fatalf("%+v", m)
	}
	r.c.Line("next")
	if m := one(t, r.take(t)); m.Kind != run.MsgSteer || m.To != profile.Lead {
		t.Fatalf("after the continue, a line was not a plain message: %+v", m)
	}
}

func TestCtrlCThenAMessageContinuesTheStoppedRole(t *testing.T) {
	r := newRig(t)
	r.event(flow.KindTurn, profile.Sidekick)
	r.c.CtrlC()
	r.take(t)
	r.event(flow.KindTurnEnd, profile.Sidekick)
	r.c.Line("try the other parser")
	m := one(t, r.take(t))
	if m.Kind != run.MsgSteer || m.To != profile.Sidekick || m.Text != "try the other parser" {
		t.Fatalf("%+v", m)
	}
}

func TestTheStoppedReviewerTakesNoMessage(t *testing.T) {
	r := newRig(t)
	r.event(flow.KindTurn, profile.Reviewer)
	r.c.CtrlC()
	r.take(t)
	r.c.Line("look at a.go")
	if msgs := r.take(t); len(msgs) != 0 {
		t.Fatalf("a message reached the reviewer: %+v", msgs)
	}
	r.c.Line("")
	if m := one(t, r.take(t)); m.Kind != run.MsgContinue {
		t.Fatalf("Enter did not continue the reviewer: %+v", m)
	}
}

func TestCtrlCTwiceLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.event(flow.KindTurn, profile.Lead)
		r.c.CtrlC()
		synctest.Wait()
		if n := r.exits.Load(); n != 0 {
			t.Fatalf("the first Ctrl-C left (%d)", n)
		}
		r.c.CtrlC()
		synctest.Wait()
		if n := r.exits.Load(); n != 1 {
			t.Fatalf("the second Ctrl-C did not leave (%d)", n)
		}
		if m := one(t, r.take(t)); m.Kind != run.MsgInterrupt {
			t.Fatalf("%+v", m)
		}
	})
}

func TestCtrlCWithNoTurnAsksFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.c.CtrlC()
		synctest.Wait()
		if n := r.exits.Load(); n != 0 || len(r.take(t)) != 0 {
			t.Fatalf("a Ctrl-C with no turn running left (%d) or posted", n)
		}
		r.c.CtrlC()
		synctest.Wait()
		if n := r.exits.Load(); n != 1 {
			t.Fatalf("the second Ctrl-C did not leave (%d)", n)
		}
	})
}

// With nothing left to read the choice from, a Ctrl-C leaves at once rather
// than stopping a turn that nobody can continue from here.
func TestCtrlCAfterTheInputEndedLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.c.inputEnded.Store(true)
		r.event(flow.KindTurn, profile.Lead)
		r.c.CtrlC()
		synctest.Wait()
		if n := r.exits.Load(); n != 1 || len(r.take(t)) != 0 {
			t.Fatalf("exits %d", n)
		}
	})
}

// A Ctrl-C that reaches the loop after the turn ended stops nothing, and the
// loop never pauses: the next turn's start ends the stopped mode.
func TestATurnStartEndsAStaleStop(t *testing.T) {
	r := newRig(t)
	r.event(flow.KindTurn, profile.Lead)
	r.c.CtrlC()
	r.take(t)
	r.event(flow.KindTurnEnd, profile.Lead)
	r.event(flow.KindTurn, profile.Reviewer)
	r.c.Line("")
	if msgs := r.take(t); len(msgs) != 0 {
		t.Fatalf("Enter after a stale stop posted %+v", msgs)
	}
}

func TestSlashCommands(t *testing.T) {
	r := newRig(t)
	r.c.Line("/cancel")
	if m := one(t, r.take(t)); m.Kind != run.MsgCancel {
		t.Fatalf("%+v", m)
	}
	r.c.Line("/takeover lead")
	if msgs := r.take(t); len(msgs) != 0 {
		t.Fatalf("a takeover without a terminal posted %+v", msgs)
	}
	r.c.Line("/nope")
	if !strings.Contains(r.out.String(), "unknown command /nope") {
		t.Errorf("%s", r.out)
	}
}

func TestRender(t *testing.T) {
	e := harness.Event{Time: time.Date(2026, 12, 4, 10, 11, 12, 0, time.Local), Role: "lead", Kind: harness.KindText, Text: strings.Repeat("word ", 200)}
	plain := Render(e, 0, false)
	if !strings.HasPrefix(plain, "10:11:12 lead     says    word word") || strings.Contains(plain, "\n") {
		t.Errorf("%q", plain)
	}
	if n := len([]rune(plain)) - len([]rune("10:11:12 lead     says    ")); n != maxText {
		t.Errorf("plain text is %d runes, want %d", n, maxText)
	}
	if got := Render(e, 60, false); len([]rune(got)) != 60 || !strings.HasSuffix(got, "…") {
		t.Errorf("width 60: %q (%d runes)", got, len([]rune(got)))
	}
	q := Render(harness.Event{Kind: flow.KindQuestions, Role: "lead", Text: "1. Which?\n   A. a\n   B. b"}, 60, false)
	if !strings.Contains(q, "\n    1. Which?\n       A. a\n       B. b") {
		t.Errorf("questions are not printed whole:\n%s", q)
	}
	u := Render(harness.Event{Kind: flow.KindTurnEnd, Role: "lead", Turn: 3, Text: "finished", Usage: &harness.Usage{InputTokens: 1500, CacheReadTokens: 1_000_000, OutputTokens: 20, CostUSD: 0.5}}, 0, false)
	if !strings.HasSuffix(u, "turn 3 finished · 1.0M in, 20 out, $0.50") {
		t.Errorf("%q", u)
	}
}

// A colleagues' event shows only the first line of its text, before oneLine
// would join every comment into the row.
func TestColleaguesEventShowsItsFirstLine(t *testing.T) {
	e := harness.Event{Time: time.Date(2026, 12, 4, 10, 11, 12, 0, time.Local), Kind: flow.KindColleagues,
		Text: "2 unanswered: C1 bob internal/x.go:336, C2 ann's comment; carol requests changes\n\nC1 bob internal/x.go:336\nhttps://github.com/o/r/pull/9#discussion_r1\n\nplease look at this"}
	head := "10:11:12 kingpin  PEERS   "
	first := "2 unanswered: C1 bob internal/x.go:336, C2 ann's comment; carol requests changes"
	want := head + first
	if got := Render(e, 0, false); got != want {
		t.Errorf("width 0:\n got %q\nwant %q", got, want)
	}
	if got := Render(e, 200, false); got != want {
		t.Errorf("width 200:\n got %q\nwant %q", got, want)
	}
	if got := Render(e, 60, false); strings.Contains(got, "\n") || !strings.HasPrefix(got, head) || len([]rune(got)) != 60 || !strings.HasSuffix(got, "…") {
		t.Errorf("width 60: %q", got)
	}
}

// x/term's ReadLine returns io.EOF on a Ctrl-C without consuming it, and then
// on every later call. The reader keeps Ctrl-C and Ctrl-D from it, and a
// line typed around a Ctrl-C still reads.
func TestCtrlCNeverReachesXTerm(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()
	var ctrlCs atomic.Int32
	r := &ttyReader{f: pr, onCtrlC: func() { ctrlCs.Add(1) }}
	r.cond = sync.NewCond(&r.mu)
	tm := term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{r, io.Discard}, "> ")
	if _, err := pw.Write([]byte("ab\x03c\x04d\r")); err != nil {
		t.Fatal(err)
	}
	if line, err := tm.ReadLine(); err != nil || line != "abcd" {
		t.Fatalf("%q, %v", line, err)
	}
	if n := ctrlCs.Load(); n != 1 {
		t.Fatalf("%d Ctrl-Cs acted on", n)
	}
	if _, err := pw.Write([]byte("\x03\x04next\r")); err != nil {
		t.Fatal(err)
	}
	if line, err := tm.ReadLine(); err != nil || line != "next" {
		t.Fatalf("the line after a Ctrl-C: %q, %v", line, err)
	}
}

// A pause interrupts the console's read of the terminal, whenever it
// started, and leaves what is typed to the harness that has the terminal;
// a resume reads again.
func TestPauseLeavesInputToTheHarness(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pw.Close()
	r := &ttyReader{f: pr}
	r.cond = sync.NewCond(&r.mu)
	r.pause()
	// The deadline a pause sets fails a read at once, and per SetReadDeadline
	// it wakes a read already pending: the console's read in flight ends.
	if _, err := pr.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a read during the pause: %v", err)
	}
	got := make(chan string)
	go func() {
		b := make([]byte, 64)
		n, _ := r.Read(b)
		got <- string(b[:n])
	}()
	// The harness reads the terminal through a descriptor of its own.
	var dupFD int
	rc, err := pr.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	if err := rc.Control(func(fd uintptr) { dupFD, err = syscall.Dup(int(fd)) }); err != nil || dupFD == 0 {
		t.Fatal(err)
	}
	harness := os.NewFile(uintptr(dupFD), "harness")
	defer harness.Close()
	if _, err := pw.Write([]byte("for the harness\n")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 64)
	if n, err := harness.Read(b); err != nil || string(b[:n]) != "for the harness\n" {
		t.Fatalf("the harness read %q, %v", b[:n], err)
	}
	r.resume()
	if _, err := pw.Write([]byte("for kingpin")); err != nil {
		t.Fatal(err)
	}
	if s := <-got; s != "for kingpin" {
		t.Fatalf("the resumed console read %q", s)
	}
	r.close()
	pr.Close()
}
