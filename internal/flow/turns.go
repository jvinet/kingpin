package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/notify"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// turnSpec is one exchange with a role: a prompt, and what its reply must be.
type turnSpec struct {
	role    string
	purpose string // one line, restated when the turn has to be continued
	prompt  string // used when no turn of the role is in flight
	check   func(status.Reply) []string
	retry   func([]string) string // the correction prompt; default correctionPrompt
	// shape is what correctionPrompt shows for a reply whose status has the
	// name given ("" for a reply with no status), if anything: the status
	// block the turn ends with, or what the reply's text has to bring again.
	shape func(name string) string
}

// stopCause is why a running turn was stopped from outside: a message in
// inbox/.
type stopCause struct {
	kind string // a run.Msg* kind
	msg  run.Message
}

func (c *stopCause) Error() string { return "the turn was stopped: " + c.kind }

// exchange gets a valid reply from a role. A turn already in flight is
// continued, not repeated, and a finished one that was not acted on is read
// back, not asked again. A reply whose status is rejected gets one correction
// turn in the same session; a second rejection stops the run, and a resume
// grants one more correction.
func (l *Loop) exchange(ctx context.Context, ts turnSpec) (status.Reply, error) {
	var text string
	var err error
	if t := l.st.Turn; t != nil {
		if t.Role != ts.role {
			return status.Reply{}, fmt.Errorf("run.json has the %s's turn %d in flight where step %s expects the %s's", t.Role, t.N, l.st.Step, ts.role)
		}
		if t.Finished {
			var b []byte
			b, err = os.ReadFile(filepath.Join(l.Dir.TurnDir(t.N), "reply.md"))
			text = string(b)
		} else {
			text, err = l.continueTurn(ctx, t)
		}
	} else {
		if strings.TrimSpace(ts.prompt) == "" {
			return status.Reply{}, fmt.Errorf("step %s has nothing to send the %s", l.st.Step, ts.role)
		}
		text, err = l.runTurns(ctx, ts.role, ts.purpose, ts.prompt, false, false)
	}
	for {
		if err != nil {
			return status.Reply{}, err
		}
		r, perr := status.Parse(text)
		unread := perr != nil && l.st.Turn.NoReply != ""
		var problems []string
		switch {
		case unread:
			problems = []string{l.st.Turn.NoReply}
		case perr != nil:
			problems = []string{perr.Error()}
		default:
			problems = ts.check(r)
		}
		if len(problems) == 0 {
			l.event(harness.Event{Kind: KindStatus, Role: ts.role, Turn: l.st.Turn.N, Text: r.Name})
			return r, nil
		}
		problems = status.Fold(problems)
		t := l.st.Turn
		l.event(harness.Event{Kind: KindRejected, Role: ts.role, Turn: t.N, Text: strings.Join(problems, "; ")})
		if t.Correction && t.Rejected == "" {
			t.Rejected = strings.Join(problems, "\n")
			if err := l.save(); err != nil {
				return status.Reply{}, err
			}
			return status.Reply{}, stopf("the %s's reply failed validation twice (turn %d): %s", ts.role, t.N, strings.Join(problems, "; "))
		}
		var prompt string
		switch {
		case unread && ts.shape != nil:
			prompt = unreadPrompt(l.st.Turn.NoReply, ts.shape(""))
		case unread:
			prompt = unreadPrompt(l.st.Turn.NoReply, "")
		case ts.retry != nil:
			prompt = ts.retry(problems)
		case ts.shape != nil:
			prompt = correctionPrompt(problems, ts.shape(r.Name))
		default:
			prompt = correctionPrompt(problems, "")
		}
		text, err = l.runTurns(ctx, ts.role, t.Purpose, prompt, true, false)
	}
}

// continueTurn continues a turn that did not finish: the loop running it
// exited, its harness failed, or a person stopped it and the loop died before
// it went on.
func (l *Loop) continueTurn(ctx context.Context, t *run.Turn) (string, error) {
	var prompt string
	switch {
	case t.Stopped == run.MsgSteer && t.Message != "":
		prompt = steeredPrompt(t.Message, t.Purpose)
	case t.Error != "":
		prompt = interruptedPrompt(t.Purpose, "its harness failed: "+firstLine(t.Error))
	default:
		prompt = interruptedPrompt(t.Purpose, "the loop that ran it exited")
	}
	prompt, raw := l.withLostPrompt(t.Role, t.N, prompt)
	return l.runTurns(ctx, t.Role, t.Purpose, prompt, t.Correction, raw)
}

// runTurns runs a turn and continues it after every stop a person asks for,
// until a turn finishes.
func (l *Loop) runTurns(ctx context.Context, role, purpose, prompt string, correction, raw bool) (string, error) {
	for {
		text, err := l.runTurn(ctx, role, purpose, prompt, correction, raw)
		var sc *stopCause
		if !errors.As(err, &sc) {
			return text, err
		}
		stopped := l.st.Turn.N
		switch sc.kind {
		case run.MsgCancel:
			return "", errCancel
		case run.MsgSteer:
			l.event(harness.Event{Kind: KindSteer, Role: role, Tool: SteerStopped, Text: sc.msg.Text})
			if role == profile.Sidekick && l.st.Task != nil {
				l.st.Task.Steered = append(l.st.Task.Steered, sc.msg.Text)
				if err := l.save(); err != nil {
					return "", err
				}
			}
			prompt = steeredPrompt(sc.msg.Text, purpose)
		case run.MsgTakeover:
			prompt = l.takeover(ctx, role, purpose)
		case run.MsgInterrupt:
			p, err := l.pause(ctx, role, purpose)
			if err != nil {
				return "", err
			}
			prompt = p
		}
		prompt, raw = l.withLostPrompt(role, stopped, prompt)
	}
}

// withLostPrompt adds the whole prompt of a stopped or cut-off turn to its
// continuation when the harness may hold nothing of it: no turn of the role's
// session has finished, or the turn's stream says that it was not saved.
func (l *Loop) withLostPrompt(role string, n int, prompt string) (string, bool) {
	if l.established(role) && !l.unsaved(role, n) {
		return prompt, false
	}
	b, err := os.ReadFile(filepath.Join(l.Dir.TurnDir(n), "prompt.md"))
	if err != nil {
		return prompt, false
	}
	return prompt + "\n\n" + string(b), true
}

// unsaved reports whether turn n, which did not finish, may be missing from the
// role's session. A turn with no stream to read counts as one that never ran.
func (l *Loop) unsaved(role string, n int) bool {
	stream, _ := os.ReadFile(filepath.Join(l.Dir.TurnDir(n), "stream.jsonl"))
	stderr, _ := os.ReadFile(filepath.Join(l.Dir.TurnDir(n), "stderr.log"))
	return harness.Unsaved(l.st.Bindings.Of(role).Profile.Harness, stream, stderr)
}

// baseTip returns the commit the base branch is at, for a local run's guard
// on its base, or "" when the run is not local or git cannot read it.
func (l *Loop) baseTip(ctx context.Context) string {
	if !l.st.Local() {
		return ""
	}
	sha, err := l.deps.Git(l.st.Repo).Resolve(ctx, l.baseRef())
	if err != nil {
		return ""
	}
	return sha
}

// runTurn runs one turn: one harness process. In a local run the base branch
// is read before and after the turn; a move when both reads succeeded is a
// warning, whatever the turn's outcome.
func (l *Loop) runTurn(ctx context.Context, role, purpose, input string, correction, raw bool) (string, error) {
	if err := l.drainInbox(ctx); err != nil {
		return "", err
	}
	l.mu.Lock()
	prompt := l.compose(role, input, raw)
	l.st.Turns++
	n := l.st.Turns
	l.st.Turn = &run.Turn{N: n, Role: role, Purpose: purpose, Started: time.Now(), Correction: correction}
	l.mu.Unlock()
	dir := l.Dir.TurnDir(n)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte(prompt), 0o600); err != nil {
		return "", err
	}
	if err := l.save(); err != nil {
		return "", err
	}
	l.event(harness.Event{Kind: KindTurn, Role: role, Turn: n, Text: purpose})
	l.notify(notify.Notice{Event: notify.Running})
	l.crash("turn:before")

	sess, err := l.session(role, n)
	if err != nil {
		return "", l.turnFailed(role, n, err)
	}
	stream, _ := os.Create(filepath.Join(dir, "stream.jsonl"))
	stderr, _ := os.Create(filepath.Join(dir, "stderr.log"))
	defer stream.Close()
	defer stderr.Close()

	tctx, stopTurn := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		l.watchTurn(tctx, role, stopTurn)
	}()
	before := l.baseTip(ctx)
	res, terr := sess.Turn(tctx, prompt, harness.TurnIO{
		Stream: stream,
		Stderr: stderr,
		Started: func(p harness.Proc) {
			l.mu.Lock()
			if l.st.Turn != nil && l.st.Turn.N == n {
				l.st.Turn.Proc = &p
				_ = l.saveLocked()
			}
			l.mu.Unlock()
			l.crash("turn:started")
		},
	})
	after := l.baseTip(context.WithoutCancel(ctx))
	if before != "" && after != "" && before != after {
		l.warn("%s moved during the %s's turn %d, from %s to %s: a worker may have moved it", l.st.Base, role, n, short(before), short(after))
	}
	cause := context.Cause(tctx)
	stopTurn(nil)
	<-watched

	t := l.st.Turn
	t.Proc = nil
	var sc *stopCause
	switch {
	case terr == nil:
		if err := os.WriteFile(filepath.Join(dir, "reply.md"), []byte(res.Text), 0o600); err != nil {
			return "", err
		}
		l.saveSession(role, sess.ID(), true, res.SessionCostUSD)
		l.mu.Lock()
		t.Finished, t.NoReply = true, res.NoReply
		if l.st.Usage == nil {
			l.st.Usage = map[string]harness.Usage{}
		}
		u := l.st.Usage[role]
		u.Add(res.Usage)
		l.st.Usage[role] = u
		err := l.saveLocked()
		l.mu.Unlock()
		if err != nil {
			return "", err
		}
		l.event(harness.Event{Kind: KindTurnEnd, Role: role, Turn: n, Text: "finished", Usage: &res.Usage})
		l.crash("turn:finished")
		return res.Text, nil
	case ctx.Err() != nil:
		t.Stopped = "the loop exited"
		_ = l.save()
		l.event(harness.Event{Kind: KindTurnEnd, Role: role, Turn: n, Text: "stopped: the loop is exiting"})
		return "", ctx.Err()
	case errors.As(cause, &sc):
		t.Stopped, t.Message = sc.kind, sc.msg.Text
		if err := l.save(); err != nil {
			return "", err
		}
		if sc.kind != run.MsgCancel {
			_ = l.Dir.Consume(sc.msg)
		}
		l.event(harness.Event{Kind: KindTurnEnd, Role: role, Turn: n, Text: "stopped by a person (" + sc.kind + ")"})
		return "", sc
	}
	return "", l.turnFailed(role, n, terr)
}

func (l *Loop) turnFailed(role string, n int, err error) error {
	l.st.Turn.Error = err.Error()
	_ = l.save()
	l.event(harness.Event{Kind: KindTurnEnd, Role: role, Turn: n, Text: "failed: " + err.Error()})
	if errors.Is(err, harness.ErrSessionNotFound) {
		return stopf("the %s's session is gone from its harness (turn %d): %v", role, n, err)
	}
	return stopf("the %s's turn %d did not finish: %v", role, n, err)
}

// compose builds a turn's prompt: the role's fixed part on the first turn of
// its session, then any messages a person left for the role, then the input.
// raw means the input already holds the fixed part. Called with l.mu held.
func (l *Loop) compose(role, input string, raw bool) string {
	var parts []string
	if !raw && role != profile.Reviewer && !l.established(role) {
		parts = append(parts, l.fixedPart(role))
	}
	if q := l.st.Queued[role]; len(q) > 0 {
		parts = append(parts, messagesBlock(q))
		delete(l.st.Queued, role)
	}
	parts = append(parts, input)
	return strings.Join(parts, "\n\n")
}

// established reports whether a turn of the role's current session has
// finished.
func (l *Loop) established(role string) bool {
	m, err := l.Dir.Sessions()
	if err != nil {
		return false
	}
	s, ok := m[role]
	if !ok || !s.Established {
		return false
	}
	return role != profile.Reviewer || s.Round == l.st.Round
}

// session opens a role's harness session from sessions.json. The reviewer's
// session belongs to one round: each round's review is a fresh session.
func (l *Loop) session(role string, turn int) (harness.Session, error) {
	b := l.st.Bindings.Of(role)
	if b == nil {
		return nil, fmt.Errorf("no %s is bound in this run", role)
	}
	l.mu.Lock()
	m, err := l.Dir.Sessions()
	l.mu.Unlock()
	if err != nil {
		return nil, err
	}
	stored := m[role]
	if stored.Harness != b.Profile.Harness || (role == profile.Reviewer && stored.Round != l.st.Round) {
		stored = run.Session{}
	}
	return l.deps.Open(harness.Spec{
		Profile:        b.Profile,
		Dir:            l.st.Worktree,
		ID:             stored.ID,
		Established:    stored.Established,
		SessionCostUSD: stored.CostUSD,
		Env:            append([]string{"KINGPIN_RUN=" + l.st.ID, "KINGPIN_ROLE=" + role}, l.deps.Env...),
		Title:          fmt.Sprintf("kingpin %s %s", l.st.ID, role),
		Sink: func(e harness.Event) {
			e.Role, e.Turn = role, turn
			l.event(e)
		},
		OnID:      func(id string) { l.saveSession(role, id, false, 0) },
		StopGrace: l.deps.StopGrace,
	})
}

// saveSession records a role's session. cost is what the session has cost so
// far, by its last finished turn: 0 for a new session.
func (l *Loop) saveSession(role, id string, established bool, cost float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m, err := l.Dir.Sessions()
	if err != nil {
		m = map[string]run.Session{}
	}
	s := run.Session{ID: id, Harness: l.st.Bindings.Of(role).Profile.Harness, Established: established, CostUSD: cost}
	if role == profile.Reviewer {
		s.Round = l.st.Round
	}
	m[role] = s
	_ = l.Dir.SaveSessions(m)
}

// target is the role a message is for: a steer with no role is for the lead.
func target(m run.Message) string {
	if m.To == "" {
		return profile.Lead
	}
	return m.To
}

// watchTurn reads inbox/ while a turn runs, and stops the turn for a message
// that is for it. Other messages wait in inbox/ until the turn is over.
func (l *Loop) watchTurn(ctx context.Context, role string, stop context.CancelCauseFunc) {
	for {
		msgs, _ := l.Dir.Inbox()
		for _, m := range msgs {
			hit := false
			switch m.Kind {
			case run.MsgCancel, run.MsgInterrupt:
				hit = true
			case run.MsgSteer:
				hit = target(m) == role && role != profile.Reviewer
			case run.MsgTakeover:
				hit = target(m) == role
			}
			if hit {
				stop(&stopCause{kind: m.Kind, msg: m})
				return
			}
		}
		if !l.waitPoll(ctx, l.deps.Poll) {
			return
		}
	}
}

// waitPoll waits for d, a wake-up, or ctx; it reports false on ctx.
func (l *Loop) waitPoll(ctx context.Context, d time.Duration) bool {
	return l.waitPollFor(ctx, d, nil)
}

// waitPollFor is waitPoll, also returning true when wake receives.
func (l *Loop) waitPollFor(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-l.deps.Wake:
	case <-wake:
	case <-t.C:
	}
	return true
}

// drainInbox acts on the messages that need no turn to be running: a steer
// waits for its role's next turn, a cancel ends the run. Answers wait for the
// question set they answer.
func (l *Loop) drainInbox(ctx context.Context) error {
	msgs, err := l.Dir.Inbox()
	if err != nil {
		return err
	}
	for _, m := range msgs {
		switch m.Kind {
		case run.MsgCancel:
			return errCancel
		case run.MsgSteer:
			switch to := target(m); {
			case to == profile.Reviewer:
				l.info("dropped a message for the reviewer: the reviewer takes no messages")
			case to == profile.Sidekick && l.st.Bindings.Sidekick == nil:
				l.info("dropped a message for the sidekick: this run has none")
			default:
				l.mu.Lock()
				if l.st.Queued == nil {
					l.st.Queued = map[string][]string{}
				}
				l.st.Queued[to] = append(l.st.Queued[to], m.Text)
				err := l.saveLocked()
				l.mu.Unlock()
				if err != nil {
					return err
				}
				l.event(harness.Event{Kind: KindSteer, Role: to, Tool: SteerWaits, Text: m.Text})
			}
		case run.MsgAnswers:
			if l.st.Waiting != nil && m.Questions == l.st.Waiting.N {
				continue // waitAnswers takes it
			}
			l.info("dropped answers to question set %d: the run does not wait on it", m.Questions)
		case run.MsgTakeover:
			if l.st.Waiting != nil && target(m) == profile.Lead {
				continue // waitAnswers takes it
			}
			l.info("takeover %s: that role has no turn running, and the run waits on no question of its", target(m))
		case run.MsgInterrupt:
			l.info("a Ctrl-C came after the turn it was for had ended: nothing was stopped")
		default:
			// A continue with no stopped turn to act on.
		}
		if err := l.Dir.Consume(m); err != nil {
			return err
		}
	}
	return nil
}

// sleep waits for d while acting on inbox/.
func (l *Loop) sleep(ctx context.Context, d time.Duration) error {
	deadline := time.Now().Add(d)
	for {
		if err := l.drainInbox(ctx); err != nil {
			return err
		}
		if err := l.pumpLocal(ctx); err != nil {
			return err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil
		}
		if !l.waitPollFor(ctx, min(left, l.deps.Poll), l.checkWake()) {
			return ctx.Err()
		}
	}
}

// pause waits, after a Ctrl-C stopped the role's turn, for what a person
// wants next: a message, which continues the session with it; a continue,
// which continues it with only the note that it was stopped; a takeover; or a
// cancel.
func (l *Loop) pause(ctx context.Context, role, purpose string) (string, error) {
	l.event(harness.Event{Kind: KindPaused, Role: role, Text: purpose})
	l.notify(notify.Notice{Event: notify.Paused, Role: role})
	for {
		msgs, err := l.Dir.Inbox()
		if err != nil {
			return "", err
		}
		for _, m := range msgs {
			switch {
			case m.Kind == run.MsgCancel:
				return "", errCancel
			case m.Kind == run.MsgSteer && target(m) == role && role != profile.Reviewer:
				_ = l.Dir.Consume(m)
				l.event(harness.Event{Kind: KindSteer, Role: role, Tool: SteerContinues, Text: m.Text})
				return steeredPrompt(m.Text, purpose), nil
			case m.Kind == run.MsgContinue:
				_ = l.Dir.Consume(m)
				return continuePrompt(purpose), nil
			case m.Kind == run.MsgTakeover && target(m) == role:
				_ = l.Dir.Consume(m)
				return l.takeover(ctx, role, purpose), nil
			}
		}
		if err := l.drainInbox(ctx); err != nil {
			return "", err
		}
		if !l.waitPoll(ctx, l.deps.Poll) {
			return "", ctx.Err()
		}
	}
}

// takeover hands the terminal to the role's session, in its harness's own
// interface, and returns the prompt that asks the role for its status once
// the person is done.
func (l *Loop) takeover(ctx context.Context, role, purpose string) string {
	if role == profile.Reviewer {
		l.info("the reviewer cannot be taken over: a review a person steered is no longer an independent sample")
		return continuePrompt(purpose)
	}
	if l.deps.Takeover == nil {
		l.info("a takeover needs the terminal of kingpin ship, review or resume")
		return continuePrompt(purpose)
	}
	if !l.established(role) {
		l.info("the %s's session cannot be opened yet: no turn of it has finished", role)
		return continuePrompt(purpose)
	}
	sess, err := l.session(role, 0)
	if err != nil {
		l.warn("opening the %s's session: %v", role, err)
		return continuePrompt(purpose)
	}
	argv := sess.ResumeArgs()
	l.event(harness.Event{Kind: KindTakeover, Role: role, Text: strings.Join(argv, " ")})
	if err := l.deps.Takeover(ctx, argv, l.st.Worktree); err != nil {
		l.warn("the %s's own interface exited with an error: %v", role, err)
	}
	l.event(harness.Event{Kind: KindTakeover, Role: role, Text: "back from the takeover"})
	l.forgetNotified()
	return takeoverPrompt(purpose, l.st.NoPR())
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
