package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// How often the loop asks GitHub about checks.
const (
	settlePoll = 5 * time.Second
	checksPoll = 20 * time.Second
)

// leadStep is one of the lead's steps: the status that ends it, and what its
// turns are for.
type leadStep struct {
	step     string
	terminal string
	purpose  string
	check    func(status.Reply) []string
}

func (l *Loop) leadCheck(s leadStep) func(status.Reply) []string {
	return func(r status.Reply) []string {
		switch r.Name {
		case status.Questions:
			_, p := status.CheckQuestions(r)
			return p
		case status.Delegate:
			_, p := status.CheckDelegate(r, l.st.Bindings.Sidekick != nil, l.planPieces())
			return p
		case status.Keep:
			if l.asking() > 0 {
				_, p := status.CheckKeep(r, l.st.OpenPieces)
				return p
			}
		case s.terminal:
			return s.check(r)
		}
		return []string{fmt.Sprintf("the status %q is not one this step takes: end with %s", r.Name, l.allowed(s.terminal))}
	}
}

// leadLoop runs the lead's turns in a step, with the questions, delegations
// and answers between them, until the lead ends with the step's own status.
func (l *Loop) leadLoop(ctx context.Context, s leadStep) (status.Reply, error) {
	for {
		if l.st.Task != nil {
			if err := l.runTask(ctx, s); err != nil {
				return status.Reply{}, err
			}
			continue
		}
		if l.st.Waiting != nil {
			if err := l.waitAnswers(ctx, s); err != nil {
				return status.Reply{}, err
			}
			continue
		}
		r, err := l.exchange(ctx, turnSpec{role: profile.Lead, purpose: s.purpose, prompt: l.st.LeadInput, check: l.leadCheck(s), shape: l.leadShape})
		if err != nil {
			return r, err
		}
		switch r.Name {
		case status.Questions:
			err = l.ask(ctx, r, s)
		case status.Delegate:
			err = l.delegate(ctx, r, s)
		case status.Keep:
			err = l.keep(r, s)
		default:
			return r, nil
		}
		if err != nil {
			return r, err
		}
	}
}

// ask makes the run wait on the lead's questions. In an unattended run,
// kingpin takes the lead's recommendation on every question it marked cheap,
// and only the others wait.
func (l *Loop) ask(ctx context.Context, r status.Reply, s leadStep) error {
	qs, _ := status.CheckQuestions(r)
	n := l.st.Turn.N
	p := &run.Pending{N: n, Questions: qs.Questions}
	if err := l.Dir.WriteJSON(filepath.Join(l.Dir.QuestionsDir(n), "questions.json"), p.Questions); err != nil {
		return err
	}
	if l.st.Unattended {
		p.Auto = make([]*run.Answer, len(qs.Questions))
		for i, q := range qs.Questions {
			if q.Cost == status.Cheap {
				p.Auto[i] = &run.Answer{Answer: q.Recommendation, Default: true}
			}
		}
		// For a reader of the set, such as the view's detail, which marks
		// the questions kingpin answered itself.
		if err := l.Dir.WriteJSON(filepath.Join(l.Dir.QuestionsDir(n), "auto.json"), p.Auto); err != nil {
			return err
		}
	}
	l.st.Turn, l.st.LeadInput = nil, ""
	if len(p.Open()) == 0 {
		return l.answered(ctx, p, nil, s)
	}
	l.st.Waiting, l.st.Status = p, run.Waiting
	if err := l.save(); err != nil {
		return err
	}
	l.showQuestions(p)
	return nil
}

// waitAnswers waits for a person's answers to the questions the run waits on:
// from the console or `kingpin answer`, both through inbox/, or by taking the
// lead over.
func (l *Loop) waitAnswers(ctx context.Context, s leadStep) error {
	p := l.st.Waiting
	if l.st.Status != run.Waiting {
		l.st.Status = run.Waiting
		if err := l.save(); err != nil {
			return err
		}
		l.showQuestions(p)
	}
	for {
		msgs, err := l.Dir.Inbox()
		if err != nil {
			return err
		}
		for _, m := range msgs {
			switch {
			case m.Kind == run.MsgCancel:
				return errCancel
			case m.Kind == run.MsgAnswers && m.Questions == p.N:
				if err := l.answered(ctx, p, m.Answers, s); err != nil {
					return err
				}
				return l.Dir.Consume(m)
			case m.Kind == run.MsgTakeover && target(m) == profile.Lead:
				_ = l.Dir.Consume(m)
				prompt, ok := l.takeoverWaiting(ctx, s.purpose)
				if ok {
					l.st.Waiting, l.st.Status, l.st.LeadInput = nil, run.Running, prompt
					l.st.LeadTakeover = true
					return l.save()
				}
			}
		}
		if err := l.drainInbox(ctx); err != nil {
			return err
		}
		if !l.waitPoll(ctx, l.deps.Poll) {
			return ctx.Err()
		}
	}
}

// takeoverWaiting hands the terminal to the lead while the run waits on its
// questions; the conversation answers them.
func (l *Loop) takeoverWaiting(ctx context.Context, purpose string) (string, bool) {
	if l.deps.Takeover == nil || !l.established(profile.Lead) {
		l.info("taking the lead over needs the terminal of kingpin ship, review or resume, and a lead session with a finished turn")
		return "", false
	}
	return l.takeover(ctx, profile.Lead, purpose), true
}

// answered records the answers as decisions and makes them the lead's next
// turn.
func (l *Loop) answered(ctx context.Context, p *run.Pending, answers []run.Answer, s leadStep) error {
	for i, q := range p.Questions {
		o := outcomeOf(p, answers, i)
		d := run.Decision{Question: oneLine(q.Question), Decision: o.says(q), By: run.ByPerson}
		switch o.how {
		case byKingpin:
			d.By = run.ByLead
			d.Why = "unattended run: the lead's recommendation, on a question it marked cheap to undo"
		case byDefault:
			d.Why = "took the lead's recommendation"
			if o.option >= 0 && o.words != "" {
				d.Why += ": " + oneLine(o.words)
			}
		}
		l.st.Decisions = append(l.st.Decisions, d)
	}
	if err := l.Dir.WriteJSON(filepath.Join(l.Dir.QuestionsDir(p.N), "answers.json"), answers); err != nil {
		return err
	}
	l.st.LeadInput = answersPrompt(p, answers, l.next(s.terminal, false, nil))
	l.st.Waiting, l.st.Status = nil, run.Running
	if err := l.save(); err != nil {
		return err
	}
	by := AnsweredByPerson
	if len(answers) == 0 {
		// Every question was one kingpin answers itself.
		by = AnsweredByKingpin
	}
	l.event(harness.Event{Kind: KindAnswers, Role: profile.Lead, Tool: by, Text: fmt.Sprintf("question set %d answered", p.N), Questions: p.N})
	l.syncDecisions(ctx)
	return nil
}

// delegate gives the lead's brief to the sidekick, within --max-tasks. In
// Implement, a brief that names no piece of the plan is for the piece kingpin
// asked for.
func (l *Loop) delegate(ctx context.Context, r status.Reply, s leadStep) error {
	if l.st.Tasks >= l.st.Limits.MaxTasks {
		l.st.Turn = nil
		l.st.LeadInput = fmt.Sprintf("## Your brief was not run\n\n"+
			"kingpin did not run your last brief: the run reached its limit of %d\n"+
			"delegations (--max-tasks) and stopped for a person, who has now resumed it. If\n"+
			"you still need the sidekick, delegate again: kingpin runs the brief if the\n"+
			"limit was raised, and stops again if not. Otherwise do the work yourself.\n\n"+
			"Your brief was:\n\n%s", l.st.Limits.MaxTasks, strings.TrimSpace(r.Text))
		if l.asking() > 0 {
			l.st.LeadInput += "\n\n" + l.next(s.terminal, false, nil)
		}
		if err := l.save(); err != nil {
			return err
		}
		return stopf("the lead asked for delegation %d, past --max-tasks %d", l.st.Tasks+1, l.st.Limits.MaxTasks)
	}
	head, err := l.git().Head(ctx)
	if err != nil {
		return err
	}
	ds, _ := status.CheckDelegate(r, true, l.planPieces())
	pieces := ds.Pieces
	if n := l.asking(); len(pieces) == 0 && n > 0 {
		pieces = []int{n}
	}
	l.st.Tasks++
	l.st.Task = &run.Task{N: l.st.Tasks, Brief: r.Text, Base: head, Pieces: pieces}
	l.st.Turn, l.st.LeadInput = nil, ""
	if err := l.save(); err != nil {
		return err
	}
	l.moveTo(func(p *place) { p.task = l.st.Tasks })
	// The line counts the brief's words, so that a person sees a brief of a
	// line or two for what it is. On 2026-12-09 three briefs reached the
	// sidekick as the line before the lead's status block, and the run's
	// lines said only that each went to the sidekick.
	words := plural(len(strings.Fields(r.Text)), "word", "words")
	if len(pieces) > 0 {
		l.info("brief %d goes to the sidekick, for %s of the plan (%s)", l.st.Tasks, status.Numbers(pieces), words)
	} else {
		l.info("brief %d goes to the sidekick (%s)", l.st.Tasks, words)
	}
	return nil
}

// keep records the lead's decision to keep pieces of its plan that kingpin
// asked it to brief, and shows the person running the run that decision and
// the lead's reason as the turn ends.
func (l *Loop) keep(r status.Reply, s leadStep) error {
	ks, _ := status.CheckKeep(r, l.st.OpenPieces)
	pieces := ks.Pieces
	if len(pieces) == 0 {
		pieces = []int{l.st.OpenPieces[0]}
	}
	turn := l.st.Turn.N
	l.st.OpenPieces = slices.DeleteFunc(l.st.OpenPieces, func(n int) bool { return slices.Contains(pieces, n) })
	l.st.Turn = nil
	l.st.LeadInput = fmt.Sprintf("## You keep %s\n\nkingpin showed your reason to the person running the run.\n\n", status.Numbers(pieces)) +
		l.next(s.terminal, len(l.st.OpenPieces) == 0, nil)
	if err := l.save(); err != nil {
		return err
	}
	l.event(harness.Event{Kind: KindPlan, Role: profile.Lead, Turn: turn,
		Text: fmt.Sprintf("%s: keeps %s (%s)", status.ByLead, status.Numbers(pieces), oneLine(ks.Why))})
	return nil
}

// asking returns the piece of the plan whose brief kingpin asks the lead for:
// in Implement, the first piece the plan gives the sidekick that is still
// open, and 0 at any other time.
func (l *Loop) asking() int {
	if l.st.Step != StepImplement || len(l.st.OpenPieces) == 0 {
		return 0
	}
	return l.st.OpenPieces[0]
}

// planPieces returns the number of pieces in the plan, in Implement, where a
// brief can name them, and 0 in any other step.
func (l *Loop) planPieces() int {
	if l.st.Step != StepImplement {
		return 0
	}
	return len(l.st.Work)
}

// runTask runs the sidekick on the brief, and makes its report, with what
// kingpin sees for itself, the lead's next turn.
func (l *Loop) runTask(ctx context.Context, s leadStep) error {
	t := l.st.Task
	r, err := l.exchange(ctx, turnSpec{
		role:    profile.Sidekick,
		purpose: fmt.Sprintf("brief %d from the lead", t.N),
		prompt:  briefPrompt(t),
		check: func(r status.Reply) []string {
			switch r.Name {
			case status.Done, status.Blocked, status.Failed:
			default:
				return []string{fmt.Sprintf("the status %q is not a sidekick's: end with done, blocked or failed", r.Name)}
			}
			_, p := status.CheckReport(r)
			return p
		},
		shape: func(string) string { return reportShape },
	})
	if err != nil {
		return err
	}
	rs, _ := status.CheckReport(r)
	g := l.git()
	commits, err := g.Log(ctx, t.Base, "HEAD")
	if err != nil {
		return err
	}
	porcelain, err := g.Status(ctx)
	if err != nil {
		return err
	}
	open := len(l.st.OpenPieces)
	if rs.Status == status.Done {
		l.st.OpenPieces = slices.DeleteFunc(l.st.OpenPieces, func(n int) bool { return slices.Contains(t.Pieces, n) })
	}
	closedLast := open > 0 && len(l.st.OpenPieces) == 0
	l.st.LeadInput = reportPrompt(t, r, rs, commits, porcelain, l.next(s.terminal, closedLast, t))
	l.st.Task, l.st.Turn = nil, nil
	l.moveTo(func(p *place) { p.task = 0 })
	return l.save()
}

// addDecisions records the decisions in a lead's status: the lead's own, or a
// person's when they came out of a takeover.
func (l *Loop) addDecisions(ds []status.Decision) {
	by := run.ByLead
	if l.st.LeadTakeover {
		by = run.ByPerson
	}
	for _, d := range ds {
		l.st.Decisions = append(l.st.Decisions, run.Decision{Decision: d.Decision, Why: d.Why, By: by})
	}
	l.st.LeadTakeover = false
}

func (l *Loop) commits(ctx context.Context) status.Commits {
	return func(ref string) (string, bool) { return l.git().OnBranch(ctx, l.baseRef(), ref) }
}

// requireClean gives the lead one turn to commit what it left uncommitted
// before kingpin pushes or publishes; it reports false when that turn is
// still to come.
func (l *Loop) requireClean(ctx context.Context, terminal string) (bool, error) {
	porcelain, err := l.git().Status(ctx)
	if err != nil {
		return false, err
	}
	if porcelain == "" {
		return true, nil
	}
	if l.st.CleanAsked {
		return false, stopf("the worktree still has uncommitted changes after the lead's turn to commit them:\n%s", porcelain)
	}
	l.st.CleanAsked, l.st.Turn = true, nil
	l.st.LeadInput = uncommittedPrompt(porcelain, terminal, l.st.Local())
	l.warn("the worktree has uncommitted changes; the lead gets one turn to commit them")
	return false, l.save()
}

// setup makes the run's worktree.
func (l *Loop) setup(ctx context.Context) error {
	l.enter(StepSetup)
	head, err := l.deps.MakeWorktree(ctx, l.st)
	if err != nil {
		return stopf("setting up the worktree %s: %v", l.st.Worktree, err)
	}
	if l.st.Local() {
		if l.st.PublishWhy != "" {
			l.info("keeps the branch in this repository, with no remote: %s", l.st.PublishWhy)
		} else {
			l.info("keeps the branch in this repository, with no remote")
		}
		if l.st.BaseWhy != "" {
			l.info("base: %s (%s)", l.st.Base, l.st.BaseWhy)
		} else {
			l.info("base: %s", l.st.Base)
		}
	}
	if l.st.Kind == run.KindReview {
		if l.st.Pushed != "" && head != l.st.Pushed {
			if l.st.NoPR() {
				return &End{Reason: fmt.Sprintf("the worktree's HEAD %s is not %s, the head of %s as the run was created, so the run ends: %s starts a new one on the branch as it is now",
					short(head), short(l.st.Pushed), l.prURL(), ReviewCommand(l.st))}
			}
			return stopf("the worktree's HEAD %s is not the pull request's head %s", short(head), short(l.st.Pushed))
		}
		if l.st.NoPR() {
			if err := l.syncDescription(); err != nil {
				return stopf("writing the description %s: %v", l.descriptionPath(), err)
			}
			l.info("the description of %s is %s", l.prURL(), l.descriptionPath())
		}
		l.st.Pushed, l.st.Step = head, StepChecks
		if l.st.Round == 0 {
			l.st.Round = 1
		}
	} else {
		l.st.Step, l.st.LeadInput = StepClarify, l.clarifyPrompt()
	}
	return l.save()
}

func (l *Loop) clarify(ctx context.Context) error {
	l.enter(StepClarify)
	sidekick := l.st.Bindings.Sidekick != nil
	r, err := l.leadLoop(ctx, leadStep{
		step:     StepClarify,
		terminal: status.Ready,
		purpose:  "Clarify: read the issue and the code, change nothing, and end with your plan (ready) or questions",
		check: func(r status.Reply) []string {
			_, p := status.CheckReady(r, sidekick)
			return p
		},
	})
	if err != nil {
		return err
	}
	guide, err := l.reviewGuide(ctx)
	if err != nil {
		return err
	}
	rs, _ := status.CheckReady(r, sidekick)
	turn := l.st.Turn.N
	l.addDecisions(rs.Decisions)
	l.st.Plan, l.st.Work, l.st.Turn = r.Text, rs.Work, nil
	l.st.OpenPieces = nil
	for i, w := range rs.Work {
		if w.By == status.BySidekick {
			l.st.OpenPieces = append(l.st.OpenPieces, i+1)
		}
	}
	l.st.ClarifyTasks = l.st.Tasks
	// The step first: the prompt names the piece kingpin asks for in it.
	l.st.Step = StepImplement
	l.st.LeadInput = l.withSet(l.implementPrompt(strings.TrimSpace(guide) != ""))
	if err := l.save(); err != nil {
		return err
	}
	l.logWork(turn)
	return nil
}

// logWork shows the person running the run who does each piece of the lead's
// plan, with the lead's reason for each piece it keeps, and warns when the
// sidekick gets none. Whether to delegate is the lead's decision; the person
// sees it as it is made, while a message can still change it.
func (l *Loop) logWork(turn int) {
	sk := l.st.Bindings.Sidekick
	if sk == nil || len(l.st.Work) == 0 {
		return
	}
	given := 0
	for i, w := range l.st.Work {
		if w.By == status.BySidekick {
			given++
		}
		text := fmt.Sprintf("%s: %d. %s", w.By, i+1, oneLine(w.Piece))
		if why := oneLine(w.Why); why != "" {
			text += " (" + why + ")"
		}
		l.event(harness.Event{Kind: KindPlan, Role: profile.Lead, Turn: turn, Text: text})
	}
	if given == 0 {
		l.warn("the lead will do the whole plan itself: no piece goes to the sidekick (%s)", sk.Name)
	}
}

func (l *Loop) implement(ctx context.Context) error {
	l.enter(StepImplement)
	r, err := l.leadLoop(ctx, leadStep{
		step:     StepImplement,
		terminal: status.Done,
		purpose:  "Implement: do the work to the bar, and end with done and the requirement map",
		check: func(r status.Reply) []string {
			if l.asking() > 0 {
				return []string{l.stillOpen()}
			}
			_, p := status.CheckDone(r, l.commits(ctx))
			if cs, err := l.git().Log(ctx, l.baseRef(), "HEAD"); err == nil && len(cs) == 0 {
				p = append(p, fmt.Sprintf("done: the branch has no commits past %s: commit your work first", l.baseRef()))
			}
			return p
		},
	})
	if err != nil {
		return err
	}
	ds, _ := status.CheckDone(r, l.commits(ctx))
	if ok, err := l.requireClean(ctx, status.Done); !ok {
		return err
	}
	l.addDecisions(ds.Decisions)
	l.st.Done = &ds
	l.st.Turn, l.st.LeadInput, l.st.OpenPieces = nil, "", nil
	l.st.Step = StepPublish
	if err := l.save(); err != nil {
		return err
	}
	l.warnIdleSidekick()
	l.logPaths(ds)
	return nil
}

// logPaths shows the person running the run what the lead's own Paths pass
// found, as Implement ends: how many code paths the change adds or changes,
// and each one the lead leaves with no test that fails when it is broken,
// with its reason. To leave a path untested is the lead's decision, and it
// was in the summary's prose when it was anywhere. It is also what a second
// review round most often comes from, so it is a warning.
func (l *Loop) logPaths(ds status.DoneStatus) {
	n := plural(*ds.CodePaths, "new or changed code path", "new or changed code paths")
	switch {
	case len(ds.Untested) > 0:
		text := fmt.Sprintf("the lead's Paths pass: %s, %d with no test that fails when it is broken", n, len(ds.Untested))
		if blockOn := l.st.Limits.BlockOn; review.Blocks("med", blockOn) {
			text += fmt.Sprintf("; a review ranks an untested path med, which blocks (--block-on %s)", blockOn)
		}
		l.warn("%s", text)
		for _, u := range ds.Untested {
			l.warn("untested: %s: %s (%s)", u.Where(), oneLine(u.What), oneLine(u.Why))
		}
	case *ds.CodePaths == 0:
		l.info("the lead's Paths pass: no new or changed code path")
	case *ds.CodePaths == 1:
		l.info("the lead's Paths pass: %s, with a test that fails when it is broken", n)
	default:
		l.info("the lead's Paths pass: %s, each with a test that fails when it is broken", n)
	}
}

// warnIdleSidekick warns, as Implement ends, when the lead sent the sidekick
// no brief in it: the lead did the implementation itself, whatever its plan
// said.
func (l *Loop) warnIdleSidekick() {
	sk := l.st.Bindings.Sidekick
	if sk == nil || l.st.Tasks > l.st.ClarifyTasks {
		return
	}
	text := fmt.Sprintf("implement ended with no brief to the sidekick (%s): the lead did the implementation itself", sk.Name)
	planned := 0
	for _, w := range l.st.Work {
		if w.By == status.BySidekick {
			planned++
		}
	}
	if planned > 0 {
		text += ", though its plan gave the sidekick " + plural(planned, "piece", "pieces")
	}
	l.warn("%s", text)
}

// briefs counts the run's briefs to the sidekick, for the line that ends it.
func (l *Loop) briefs() string {
	if l.st.Bindings.Sidekick == nil {
		return ""
	}
	return "; " + plural(l.st.Tasks, "brief", "briefs") + " to the sidekick"
}

// publish pushes the branch and opens the pull request, or finds the one an
// earlier loop opened. In a run with no pull request it pushes the branch and
// writes description.md instead.
func (l *Loop) publish(ctx context.Context) error {
	l.enter(StepPublish)
	g := l.git()
	head, err := g.Head(ctx)
	if err != nil {
		return err
	}
	if err := l.push(ctx, head); err != nil {
		return err
	}
	if l.st.NoPR() {
		return l.publishBranch()
	}
	body := forGitHub(l.prBody())
	gh := l.deps.GitHub
	pr, err := gh.OpenPRFor(ctx, l.st.Branch)
	if err != nil {
		return stopf("looking for an open pull request from %s: %v", l.st.Branch, err)
	}
	if pr == nil {
		l.crash("pr:before")
		created, err := gh.CreatePR(ctx, l.st.Base, l.st.Branch, l.st.Done.Title, body)
		if err != nil {
			return stopf("opening the pull request: %v", err)
		}
		pr = &created
		l.crash("pr:after")
	} else if pr.Body != body {
		if err := gh.EditBody(ctx, pr.Number, body); err != nil {
			l.warn("updating the description of %s: %v", pr.URL, err)
		}
	}
	l.st.PR = &run.PR{Number: pr.Number, URL: pr.URL}
	if l.st.Round == 0 {
		l.st.Round = 1
	}
	l.st.Step = StepChecks
	if err := l.save(); err != nil {
		return err
	}
	l.event(harness.Event{Kind: KindPR, Text: pr.URL})
	l.checkClosing(ctx)
	return nil
}

// checkClosing checks that GitHub links the pull request to the issue it
// closes: the link is what moves the issue on the board.
func (l *Loop) checkClosing(ctx context.Context) {
	if l.st.Issue == nil || l.st.Issue.Local || l.st.Issue.Number == 0 {
		return
	}
	pr, err := l.deps.GitHub.PR(ctx, l.st.PR.Number)
	if err != nil {
		l.warn("reading %s to check its closing issue: %v", l.prURL(), err)
		return
	}
	for _, c := range pr.Closing {
		if c.Number == l.st.Issue.Number {
			return
		}
	}
	l.warn("GitHub does not list %s among the issues %s closes", l.st.Issue.URL, l.prURL())
}

// push pushes HEAD to the run's branch. It never forces. A local run pushes
// nothing: it records head as published and logs a publish event.
func (l *Loop) push(ctx context.Context, head string) error {
	if l.st.Local() {
		from := l.st.Pushed
		l.st.Pushed = head
		if err := l.save(); err != nil {
			return err
		}
		if from != head {
			text := fmt.Sprintf("published %s on %s (no remote)", short(head), l.st.Branch)
			if from != "" {
				text = fmt.Sprintf("published %s..%s on %s (no remote)", short(from), short(head), l.st.Branch)
			}
			l.event(harness.Event{Kind: KindPublish, Text: text})
		}
		return nil
	}
	l.crash("push:before")
	if err := l.git().Push(ctx, l.st.Branch); err != nil {
		return stopf("pushing %s: %v", l.st.Branch, err)
	}
	l.crash("push:after")
	from := l.st.Pushed
	l.st.Pushed = head
	if err := l.save(); err != nil {
		return err
	}
	text := "pushed " + short(head) + " to " + l.st.Branch
	if from != "" && from != head {
		text = fmt.Sprintf("pushed %s..%s to %s", short(from), short(head), l.st.Branch)
	}
	l.event(harness.Event{Kind: KindPush, Text: text})
	return nil
}

// checks waits for the pushed commit's checks, and sends failing ones to the
// lead before any review. With review_during_checks it can go on to the review
// while GitHub's still run (canReviewEarly). In a run with no pull request it
// writes description.md if a resume came before decisions synced, checks for a
// conflict with merge-tree, and runs the base branch's .kingpin.yaml checks if
// it has any.
func (l *Loop) checks(ctx context.Context) error {
	l.enter(StepChecks)
	if l.st.NoPR() {
		// A loop killed while it wrote the decisions into the description
		// writes them here.
		if err := l.syncDescription(); err != nil {
			return stopf("writing the description %s: %v", l.descriptionPath(), err)
		}
	}
	// GitHub runs no pull_request workflow on a pull request that conflicts
	// with its base branch, so its checks would never come: the merge that
	// resolves the conflict is the next commit, and its checks run then.
	base, err := l.conflict(ctx, l.sleep)
	if err != nil {
		return err
	}
	if base != "" {
		l.event(harness.Event{Kind: KindChecks, Text: l.conflictNote(base) + ", before its checks"})
		return l.toCheckFix(ctx, nil, base)
	}
	local, err := l.repoChecks(ctx, !l.st.NoPR()) // a PR run fetches the base first; a branch run's conflict check already did
	if err != nil {
		return err
	}
	if len(local) > 0 {
		if err := l.startLocal(ctx, local); err != nil {
			return err
		}
		defer l.endLocal()
	}
	checks, early, err := l.waitChecks(ctx)
	if err != nil {
		return err
	}
	var failing []review.CheckRun
	for _, c := range checks {
		if c.Failed() {
			failing = append(failing, c)
		}
	}
	if len(failing) > 0 {
		return l.toCheckFix(ctx, failing, "")
	}
	l.st.EarlyReview = early
	if !early {
		// Before an early review, the count stands until the verdict knows
		// how the checks ended.
		l.st.CheckFixes = 0
	}
	l.st.Step = StepReview
	return l.save()
}

// canReviewEarly reports whether the round's review can start while GitHub's
// checks still run (review_during_checks). Not in the last round: a check that
// fails there after the review started would stop the run at --max-rounds, and
// one that fails before the review is fixed within the round. And not once the
// round has its review, after a check fix that pushed nothing.
func (l *Loop) canReviewEarly() bool {
	return l.st.Limits.ReviewsDuringChecks() && !l.st.RoundReviewed && l.st.Round < l.st.Limits.MaxRounds
}

// toCheckFix starts a check fix: of the failing checks, and of the conflict
// with the base branch at commit conflict, when that is not "".
func (l *Loop) toCheckFix(ctx context.Context, failing []review.CheckRun, conflict string) error {
	if err := l.checkFixesSpent(failing, conflict); err != nil {
		return err
	}
	head, err := l.git().Head(ctx)
	if err != nil {
		return err
	}
	l.st.CheckFixes++
	l.st.CheckFixSeq++
	l.st.Failing, l.st.Conflict, l.st.FixBase = failing, conflict, head
	l.st.Step = StepCheckFix
	l.st.LeadInput = l.withSet(l.checkFixPrompt())
	return l.save()
}

// checkFixesSpent is the stop at --max-check-fixes, or nil while the failing
// checks, and the conflict with the base branch at commit conflict, when that
// is not "", can have another fix.
func (l *Loop) checkFixesSpent(failing []review.CheckRun, conflict string) error {
	if l.st.CheckFixes >= l.st.Limits.MaxCheckFixes {
		what := plural(len(failing), "check", "checks") + " still failing"
		switch {
		case conflict != "" && len(failing) > 0:
			what += fmt.Sprintf(", and a conflict with %s,", l.st.Base)
		case conflict != "":
			if l.st.NoPR() {
				what = l.prURL() + " still conflicts with " + l.st.Base
			} else {
				what = "the pull request still conflicts with " + l.st.Base
			}
		}
		return stopf("%s on %s after %s in a row (--max-check-fixes %d)",
			what, short(l.st.Pushed), plural(l.st.CheckFixes, "fix", "fixes"), l.st.Limits.MaxCheckFixes)
	}
	return nil
}

// waitChecks waits until the PR's head is the pushed commit and a check is
// listed for it, or --checks-settle has passed with none; then until no check
// is pending, for at most --checks-wait. It returns the checks, and true when
// the round's review starts while some of them still run. In a run with no pull
// request it runs the base branch's checks, if any, or records that there are
// no checks.
func (l *Loop) waitChecks(ctx context.Context) ([]review.CheckRun, bool, error) {
	if l.st.NoPR() {
		if l.local != nil {
			local, err := l.waitLocal(ctx)
			if err != nil {
				return nil, false, err
			}
			l.event(harness.Event{Kind: KindChecks, Text: "checks on " + short(l.st.Pushed) + ": " + checksSummary(local)})
			return local, false, l.saveChecks(local)
		}
		text := "no checks: the run has no pull request"
		if l.st.Local() {
			text = "no checks: the run has no remote"
		}
		l.event(harness.Event{Kind: KindChecks, Text: text})
		return nil, false, l.saveChecks(nil)
	}
	listed, err := l.settleChecks(ctx)
	if err != nil {
		return nil, false, err
	}
	from := time.Now() // GitHub's --checks-wait counts from here, as before
	// .kingpin.yaml's checks run in the worktree, which a review reads and must
	// not find changed, so they finish before any review.
	var local []review.CheckRun
	if l.local != nil {
		if local, err = l.waitLocal(ctx); err != nil {
			return nil, false, err
		}
	}
	var checks []review.CheckRun
	early := false
	if listed {
		if checks, early, err = l.waitPending(ctx, from, local, l.canReviewEarly()); err != nil {
			return nil, false, err
		}
	} else {
		checks = local
		if len(local) > 0 {
			l.event(harness.Event{Kind: KindChecks, Text: "checks on " + short(l.st.Pushed) + ": " + checksSummary(local)})
		}
	}
	return checks, early, l.saveChecks(checks)
}

// settleChecks waits until the PR's head is the pushed commit and a GitHub
// check is listed for it, or --checks-settle has passed with none. It counts
// GitHub's checks only, never .kingpin.yaml's.
func (l *Loop) settleChecks(ctx context.Context) (bool, error) {
	gh, n := l.deps.GitHub, l.st.PR.Number
	settle := l.st.Limits.ChecksSettle.D()
	deadline := time.Now().Add(settle)
	for {
		pr, err := gh.PR(ctx, n)
		if err != nil {
			return false, stopf("reading %s: %v", l.prURL(), err)
		}
		if pr.HeadRefOid == l.st.Pushed {
			checks, err := gh.Checks(ctx, n)
			if err != nil {
				return false, stopf("reading the checks on %s: %v", l.prURL(), err)
			}
			if len(checks) > 0 {
				return true, nil
			}
		}
		if !time.Now().Before(deadline) {
			switch {
			case pr.HeadRefOid != l.st.Pushed:
				l.warn("the pull request's head is %s, not the pushed %s, after %s: going on without its checks", short(pr.HeadRefOid), short(l.st.Pushed), settle)
			case l.local != nil:
				l.event(harness.Event{Kind: KindChecks, Text: fmt.Sprintf("no GitHub checks reported for %s after %s: going on with .kingpin.yaml's", short(l.st.Pushed), settle)})
			default:
				l.event(harness.Event{Kind: KindChecks, Text: fmt.Sprintf("no checks reported for %s after %s: going on without them", short(l.st.Pushed), settle)})
			}
			return false, nil
		}
		if err := l.sleep(ctx, min(settlePoll, time.Until(deadline))); err != nil {
			return false, err
		}
	}
}

// rerunStale returns each check recorded in l.st.Rerun whose failed run's
// link the checks still show, in the order l.st.Rerun lists them, each
// once: its new run has not started. gh pr checks shows only the newest run
// of each check (gh 2.107's eliminateDuplicates), and a queued run has no
// start time, so a check shows its failed run's link until the new run
// starts. It returns nil when no request is outstanding.
func (l *Loop) rerunStale(checks []review.CheckRun) []run.RerunCheck {
	if l.st.Rerun == nil {
		return nil
	}
	shown := map[string]bool{}
	for _, c := range checks {
		shown[c.Link] = true
	}
	var stale []run.RerunCheck
	seen := map[run.RerunCheck]bool{}
	for _, rc := range l.st.Rerun.Checks {
		if seen[rc] {
			continue
		}
		if shown[rc.Link] {
			stale = append(stale, rc)
			seen[rc] = true
		}
	}
	return stale
}

// waitPending waits until no check on the PR is pending, for at most
// --checks-wait, and returns the checks as they then stand. A check whose
// link is still a recorded rerun's failed run counts as pending until its new
// run starts, for at most --checks-settle. With early, it does not wait for
// checks that run while none has failed, and returns true: the round's review
// starts now.
func (l *Loop) waitPending(ctx context.Context, from time.Time, local []review.CheckRun, early bool) ([]review.CheckRun, bool, error) {
	gh, n := l.deps.GitHub, l.st.PR.Number
	wait := l.st.Limits.ChecksWait.D()
	deadline := from.Add(wait)
	settle := l.st.Limits.ChecksSettle.D()
	settleBy := time.Now().Add(settle)
	announced := false
	for {
		checks, err := gh.Checks(ctx, n)
		if err != nil {
			return nil, false, stopf("reading the checks on %s: %v", l.prURL(), err)
		}
		all := append(slices.Clone(checks), local...)
		stale := l.rerunStale(checks)
		if l.st.Rerun != nil && len(stale) == 0 {
			started := make([]string, 0, len(l.st.Rerun.Checks))
			for _, rc := range l.st.Rerun.Checks {
				started = append(started, rc.Name)
			}
			l.st.Rerun = nil
			if err := l.save(); err != nil {
				return nil, false, err
			}
			l.event(harness.Event{Kind: KindChecks, Text: "GitHub started the new run of " + strings.Join(started, ", ")})
		}
		staleLinks := map[string]bool{}
		for _, rc := range stale {
			staleLinks[rc.Link] = true
		}
		pending := 0
		for _, c := range checks {
			if staleLinks[c.Link] || c.Pending() {
				pending++
			}
		}
		if pending == 0 {
			l.event(harness.Event{Kind: KindChecks, Text: "checks on " + short(l.st.Pushed) + ": " + checksSummary(all)})
			return all, false, nil
		}
		// A check that kingpin runs again shows its failed run until the new
		// one starts, so it holds the review back until then.
		if early && !slices.ContainsFunc(all, review.CheckRun.Failed) {
			l.event(harness.Event{Kind: KindChecks, Text: fmt.Sprintf("%s on %s: the review starts now, and its verdict waits for the checks", plural(pending, "pending check", "pending checks"), short(l.st.Pushed))})
			return all, true, nil
		}
		if len(stale) > 0 && !time.Now().Before(settleBy) {
			return nil, false, l.rerunDidNotStart(stale)
		}
		if len(stale) == 0 && !time.Now().Before(deadline) {
			l.event(harness.Event{Kind: KindChecks, Text: fmt.Sprintf("%s still pending after %s: %s", plural(pending, "check", "checks"), wait, checksSummary(all))})
			return all, false, nil
		}
		if !announced {
			l.event(harness.Event{Kind: KindChecks, Text: fmt.Sprintf("waiting for %s on %s (at most %s)", plural(pending, "pending check", "pending checks"), short(l.st.Pushed), wait)})
			announced = true
		}
		d := min(checksPoll, time.Until(deadline))
		if len(stale) > 0 {
			d = min(settlePoll, time.Until(settleBy))
		}
		if err := l.sleep(ctx, d); err != nil {
			return nil, false, err
		}
	}
}

// rerunDidNotStart stops the run when a check that kingpin ran again still
// shows its failed run after --checks-settle: GitHub did not start the new
// run. The run stops at step checks, with the request forgotten, so a resume
// reads the checks on the same commit again before it asks the lead anything.
func (l *Loop) rerunDidNotStart(stale []run.RerunCheck) error {
	staleNames := make([]string, 0, len(stale))
	staleLinks := make([]string, 0, len(stale))
	for _, rc := range stale {
		staleNames = append(staleNames, rc.Name)
		staleLinks = append(staleLinks, rc.Link)
	}
	l.st.Rerun = nil
	l.st.Step = StepChecks
	if err := l.save(); err != nil {
		return err
	}
	return stopf("GitHub did not start the new run of %s: after --checks-settle %s, the pull request still shows the failed run (%s). "+
		"Run the failed jobs again on GitHub, or fix what kept the new run from starting; a resume then reads the checks on %s again",
		strings.Join(staleNames, ", "), l.st.Limits.ChecksSettle, strings.Join(staleLinks, ", "), short(l.st.Pushed))
}

func checksSummary(checks []review.CheckRun) string {
	if len(checks) == 0 {
		return "none"
	}
	count := map[string]int{}
	var failing []string
	for _, c := range checks {
		count[c.Bucket]++
		if c.Failed() {
			failing = append(failing, c.Name)
		}
	}
	var parts []string
	for _, b := range []string{review.BucketPass, review.BucketFail, review.BucketCancel, review.BucketPending, review.BucketSkipping} {
		if count[b] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count[b], b))
		}
	}
	s := strings.Join(parts, ", ")
	if len(failing) > 0 {
		s += " (failing: " + strings.Join(failing, ", ") + ")"
	}
	return s
}

func (l *Loop) saveChecks(checks []review.CheckRun) error {
	if checks == nil {
		checks = []review.CheckRun{}
	}
	return l.Dir.WriteJSON(filepath.Join(l.Dir.RoundDir(l.st.Round), "checks.json"), checks)
}

func names(checks []review.CheckRun) []string {
	var out []string
	for _, c := range checks {
		out = append(out, c.Name)
	}
	return out
}

// fixedCheck checks a fixed status for items, the failing checks, findings
// and the rest that a fix is for. describable are the items among them that
// can be fixed in the description alone: the findings, and a person's
// request.
func (l *Loop) fixedCheck(ctx context.Context, items, describable []string) func(status.Reply) []string {
	return func(r status.Reply) []string {
		fs, p := status.CheckFixed(r, items, l.commits(ctx))
		p = append(p, l.checkConflict(ctx, fs, items)...)
		return append(p, l.checkDescription(fs, describable)...)
	}
}

func (l *Loop) checkFix(ctx context.Context) error {
	l.enter(StepCheckFix)
	items := names(l.st.Failing)
	purpose := "fix the failing checks (" + strings.Join(items, ", ") + ")"
	if l.st.Conflict != "" {
		items = append(items, ItemConflict)
		purpose = fmt.Sprintf("merge %s in to resolve the conflict (%s)", l.baseRef(), ItemConflict)
		if len(l.st.Failing) > 0 {
			purpose = fmt.Sprintf("fix the failing checks and the conflict with %s (%s)", l.st.Base, strings.Join(items, ", "))
		}
	}
	r, err := l.leadLoop(ctx, leadStep{
		step:     StepCheckFix,
		terminal: status.Fixed,
		purpose:  purpose + ", and end with fixed",
		check:    l.fixedCheck(ctx, items, nil),
	})
	if err != nil {
		return err
	}
	fs, _ := status.CheckFixed(r, items, l.commits(ctx))
	if ok, err := l.requireClean(ctx, status.Fixed); !ok {
		return err
	}
	when := "before"
	if l.st.RoundReviewed {
		when = "after"
	}
	title := fmt.Sprintf("kingpin: check fix %d, %s round %d's review", l.st.CheckFixSeq, when, l.st.Round)
	if l.st.Conflict != "" {
		title = fmt.Sprintf("kingpin: check fix %d, a merge of %s, %s round %d's review", l.st.CheckFixSeq, l.st.Base, when, l.st.Round)
	}
	return l.pushFix(ctx, fs, items, review.KindCheckFix, title, func() {
		if l.st.RoundReviewed {
			l.st.Round++
			l.st.RoundReviewed, l.st.Verdict = false, ""
		}
	})
}

func (l *Loop) fix(ctx context.Context) error {
	l.enter(StepFix)
	rev, err := l.findings(l.st.Round)
	if err != nil {
		return err
	}
	var items, findings []string
	for _, f := range rev.Findings {
		findings = append(findings, f.ID)
	}
	for _, f := range rev.Blocking(l.st.Limits.BlockOn) {
		items = append(items, f.ID)
	}
	picked := l.pickedIn(rev)
	for _, f := range picked {
		items = append(items, f.ID)
	}
	items = append(items, names(l.st.Failing)...)
	purpose := fmt.Sprintf("fix round %d's findings (%s), and end with fixed", l.st.Round, strings.Join(items, ", "))
	describable := findings
	if l.requestNow() {
		items = append(items, ItemRequest)
		describable = append(slices.Clip(describable), ItemRequest)
	}
	if l.st.Conflict != "" {
		items = append(items, ItemConflict)
	}
	if l.requestNow() || l.st.Conflict != "" {
		purpose = fmt.Sprintf("fix what round %d left (%s), and end with fixed", l.st.Round, strings.Join(items, ", "))
	}
	r, err := l.leadLoop(ctx, leadStep{
		step:     StepFix,
		terminal: status.Fixed,
		purpose:  purpose,
		check:    l.fixedCheck(ctx, items, describable),
	})
	if err != nil {
		return err
	}
	fs, _ := status.CheckFixed(r, items, l.commits(ctx))
	if ok, err := l.requireClean(ctx, status.Fixed); !ok {
		return err
	}
	title := fmt.Sprintf("kingpin: fixes for round %d's review", l.st.Round)
	switch {
	case len(picked) > 0:
		title = fmt.Sprintf("kingpin: fixes for the findings a person picked from round %d's review", l.st.Round)
	case l.requestNow():
		title = fmt.Sprintf("kingpin: a fix for what a person asked after round %d's review", l.st.Round)
	case l.st.Conflict != "" && len(rev.Blocking(l.st.Limits.BlockOn)) == 0:
		title = fmt.Sprintf("kingpin: a merge of %s after round %d's review", l.st.Base, l.st.Round)
	}
	return l.pushFix(ctx, fs, items, review.KindFix, title, func() {
		l.st.Round++
		l.st.RoundReviewed, l.st.Verdict = false, ""
	})
}

// pushFix pushes a fix, corrects the pull request's description with the
// summary and the requirement map the fix sends, if any, and posts the fix's
// map as a comment. A fix that made no commit is still posted, for its
// rejections. A check fix that made none asks GitHub to run the rejected
// checks again (rerunFailing) and goes back to the checks step: a flaky test
// or an outage passes when it runs again. A check fix for a conflict alone
// that made no commit sends no request and goes back to the checks step,
// where kingpin asks GitHub about the conflict again. A fix of a review's
// findings that made none stops the run: the lead and the reviewer disagree,
// and a person settles it. It does not stop when the description is where the
// fix of one of its items is, and the fix changed it: the next review reads
// the description again.
func (l *Loop) pushFix(ctx context.Context, fs status.FixedStatus, items []string, kind, title string, advance func()) error {
	checkFix := kind == review.KindCheckFix
	l.addDecisions(fs.Decisions)
	// The fix's own turn names its comment, so a fix after a resume is not
	// mistaken for the one before it.
	kind = fmt.Sprintf("%s-t%d", kind, l.st.Turn.N)
	head, err := l.git().Head(ctx)
	if err != nil {
		return err
	}
	from := l.st.FixBase
	done, described := l.corrected(fs)
	// The fix of an item kingpin asked about is in the description: the item
	// is then a finding, and the description changes by the fix
	// (checkDescription).
	inDescription := slices.ContainsFunc(fs.Fixes, func(f status.Fix) bool {
		return f.Description && slices.Contains(items, f.Item)
	})
	pushed := head != from
	if pushed {
		if err := l.push(ctx, head); err != nil {
			return err
		}
	} else {
		if l.st.Local() {
			title += ": no commit"
		} else {
			title += ": nothing pushed"
		}
		from, head = "", ""
	}
	if done != nil {
		if err := l.describe(ctx, done, described); err != nil {
			return err
		}
	}
	body := review.RenderFix(l.st.ID, l.st.Round, kind, title, fs, from, head, described, l.st.NoPR(), l.st.Local())
	rerun := !pushed && !inDescription && checkFix
	requested := rerun && len(l.st.Failing) > 0
	var unsent []int64
	var rerunErr error
	if requested {
		var note string
		note, unsent, rerunErr = l.rerunFailing(ctx)
		body += "\n" + note + "\n"
	}
	if err := l.postOnce(ctx, l.st.Round, kind, body); err != nil {
		return err
	}
	if done != nil {
		l.st.Done = done
	}
	if rerun {
		return l.afterRerun(ctx, requested, unsent, rerunErr)
	}
	if !pushed && !inDescription && l.st.RoundReviewed && l.st.Verdict == readyLabel {
		// A fix of what a person picked or asked for after a ready verdict,
		// which the lead rejected: the code is as the ready review read it.
		// A conflict cannot come here: its entry needs a commit that merges
		// the base branch in.
		l.st.Turn, l.st.CleanAsked, l.st.LeadInput, l.st.FixBase = nil, false, "", ""
		if err := l.save(); err != nil {
			return err
		}
		what := "the findings a person picked"
		if !slices.ContainsFunc(items, func(it string) bool { return it != ItemRequest }) {
			what = "what a person asked"
		} else if slices.Contains(items, ItemRequest) {
			what += " and what they asked"
		}
		return &End{Ready: true, Reason: fmt.Sprintf("ready to merge: %s, round %d%s; the lead's fix of %s made no commit (%s rejected)",
			l.prURL(), l.st.Round, l.briefs(), what, plural(len(items), "item", "items"))}
	}
	if !pushed && !inDescription {
		rej := &run.Rejected{Round: l.st.Round, Turn: l.st.Turn.N}
		for _, f := range fs.Fixes {
			if r := strings.TrimSpace(f.Rejected); r != "" {
				rej.Items = append(rej.Items, run.Rejection{Item: f.Item, Reason: r})
			}
		}
		l.st.Rejected = rej
		l.st.Turn, l.st.CleanAsked = nil, false
		l.st.LeadInput = nothingPushedPrompt(items, l.st.Local())
		if err := l.save(); err != nil {
			return err
		}
		l.syncDecisions(ctx)
		head := fmt.Sprintf("the lead's fix made no commit, so nothing was pushed (%s rejected: %s); a person settles it: ",
			plural(len(items), "item", "items"), strings.Join(items, ", "))
		if l.st.Local() {
			head = fmt.Sprintf("the lead's fix made no commit (%s rejected: %s); a person settles it: ",
				plural(len(items), "item", "items"), strings.Join(items, ", "))
		}
		return stopf("%s"+
			"kingpin resume --run %s --message '<what to do>' has the lead fix them, "+
			"and kingpin resume --run %s --dismiss <findings|all> accepts the lead's rejections of findings",
			head, l.st.Handle(), l.st.Handle())
	}
	advance()
	l.st.Failing, l.st.FixBase, l.st.Conflict = nil, "", ""
	l.st.Rejected = nil
	l.st.Turn, l.st.LeadInput, l.st.CleanAsked = nil, "", false
	l.st.Step = StepChecks
	if err := l.save(); err != nil {
		return err
	}
	l.syncDecisions(ctx)
	return nil
}

// rerunFailing runs the check fix's failing checks again on the pushed
// commit, after the lead rejected every failure and committed nothing: a
// flaky test or an outage passes when it runs again. A local check of
// .kingpin.yaml has no GitHub run: its record and log are set aside, so the
// next checks step finds no record and runs it again. GitHub's checks are
// asked to run their failed jobs again through GitHub; checks of one workflow
// run share one request. It records the request in run.json before it sends
// it, once per fix turn, with each workflow run's attempt, and sends no
// request for a run whose attempt is now higher: an earlier loop sent it. note
// is the line for the fix comment. unsent are the workflow runs whose request
// was not sent. err is a *Stop when kingpin could not run a check again.
func (l *Loop) rerunFailing(ctx context.Context) (note string, unsent []int64, err error) {
	var ghChecks, localChecks []review.CheckRun
	for _, c := range l.st.Failing {
		if c.Local != nil {
			localChecks = append(localChecks, c)
		} else {
			ghChecks = append(ghChecks, c)
		}
	}
	for _, c := range localChecks {
		if err := l.Dir.SetCheckAside(l.st.Pushed, c.Local.Name, l.st.Turn.N); err != nil {
			stop := stopf("setting aside the failed record of %s on %s to run it again: %v. Remove %s, and kingpin resume runs %s again; while it is there, a resume reuses the failure, which goes back to the lead within --max-check-fixes",
				c.Name, short(l.st.Pushed), err, l.Dir.CheckRecordPath(l.st.Pushed, c.Local.Name), c.Name)
			return "kingpin did not run the rejected checks again: " + stop.Error(), nil, stop
		}
	}
	var localNames []string
	for _, c := range localChecks {
		localNames = append(localNames, c.Name)
	}
	localJoined := strings.Join(localNames, ", ")
	if len(localChecks) > 0 && len(ghChecks) == 0 {
		return fmt.Sprintf("kingpin runs %s again on `%s`: the next checks step settles the lead's rejection, and a check that fails again goes back to the lead.", localJoined, short(l.st.Pushed)), nil, nil
	}
	if l.st.Rerun == nil || l.st.Rerun.Turn != l.st.Turn.N {
		var invalid []string
		records := make([]run.RerunCheck, 0, len(ghChecks))
		var order []int64
		namesByRun := map[int64][]string{}
		seenRun := map[int64]bool{}
		for _, c := range ghChecks {
			id, ok := github.ActionsRun(c.Link, l.st.Slug)
			if !ok {
				invalid = append(invalid, fmt.Sprintf("%s (%s)", c.Name, c.Link))
				continue
			}
			records = append(records, run.RerunCheck{Name: c.Name, Link: c.Link, Run: id})
			if !seenRun[id] {
				seenRun[id] = true
				order = append(order, id)
			}
			namesByRun[id] = append(namesByRun[id], c.Name)
		}
		if len(invalid) > 0 {
			stop := stopf("kingpin runs only the GitHub Actions jobs of %s again, and not %s. Run the check again on GitHub; a resume then reads the checks on %s again",
				l.st.Slug, strings.Join(invalid, ", "), short(l.st.Pushed))
			return "kingpin did not run the rejected checks again: " + stop.Error(), nil, stop
		}
		attempts := map[int64]int{}
		for _, id := range order {
			n, err := l.deps.GitHub.RunAttempt(ctx, id)
			if err != nil {
				stop := stopf("kingpin could not read workflow run %d to run %s again: %v. Run the failed jobs again on GitHub; a resume then reads the checks on %s again",
					id, strings.Join(namesByRun[id], ", "), err, short(l.st.Pushed))
				return "kingpin did not run the rejected checks again: " + stop.Error(), nil, stop
			}
			attempts[id] = n
		}
		for i := range records {
			records[i].Attempt = attempts[records[i].Run]
		}
		l.st.Rerun = &run.Rerun{Turn: l.st.Turn.N, Checks: records}
		if err := l.save(); err != nil {
			return "", nil, err
		}
	}
	l.crash("rerun:before")
	var order []int64
	namesByRun := map[int64][]string{}
	attemptByRun := map[int64]int{}
	seenRun := map[int64]bool{}
	for _, rc := range l.st.Rerun.Checks {
		if !seenRun[rc.Run] {
			seenRun[rc.Run] = true
			order = append(order, rc.Run)
			attemptByRun[rc.Run] = rc.Attempt
		}
		namesByRun[rc.Run] = append(namesByRun[rc.Run], rc.Name)
	}
	var texts []string
	for _, id := range order {
		names := strings.Join(namesByRun[id], ", ")
		now, err := l.deps.GitHub.RunAttempt(ctx, id)
		if err != nil {
			unsent = append(unsent, id)
			texts = append(texts, fmt.Sprintf("kingpin could not read workflow run %d to run %s again: %v", id, names, err))
			continue
		}
		if now > attemptByRun[id] {
			continue
		}
		if err := l.deps.GitHub.RerunFailed(ctx, id); err != nil {
			unsent = append(unsent, id)
			texts = append(texts, fmt.Sprintf("GitHub did not run %s again: %v", names, err))
		}
	}
	l.crash("rerun:after")
	if len(texts) > 0 {
		reason := strings.Join(texts, "; ") + ". Run the failed jobs again on GitHub, or fix what refused the request; a resume then reads the checks on " + short(l.st.Pushed) + " again"
		return "kingpin could not run every rejected check again: " + reason, unsent, &Stop{Reason: reason}
	}
	allNames := make([]string, 0, len(l.st.Rerun.Checks))
	for _, rc := range l.st.Rerun.Checks {
		allNames = append(allNames, rc.Name)
	}
	ghNote := fmt.Sprintf("kingpin asked GitHub to run the failed jobs of %s again on `%s`: the next run settles the lead's rejection, and a check that fails again goes back to the lead.",
		strings.Join(allNames, ", "), short(l.st.Pushed))
	if len(localChecks) > 0 {
		return ghNote + fmt.Sprintf(" kingpin runs %s again itself on the same commit.", localJoined), nil, nil
	}
	return ghNote, nil, nil
}

// afterRerun leaves a check fix that pushed nothing at the checks step, on
// the same commit, with no new round: the request to run its checks again,
// or the stop when kingpin could not send it. A check fix for a conflict
// alone that made no commit sends no request and keeps any request still
// outstanding, and goes back to the checks step, where kingpin asks GitHub
// about the conflict again. A workflow run whose request was not sent leaves
// the request, so a resume does not wait for its new run. CheckFixes does not
// change: a check that fails again starts another check fix, within
// --max-check-fixes.
func (l *Loop) afterRerun(ctx context.Context, requested bool, unsent []int64, stop error) error {
	var localNames []string
	hasGH := false
	for _, c := range l.st.Failing {
		if c.Local != nil {
			localNames = append(localNames, c.Name)
		} else {
			hasGH = true
		}
	}
	if l.st.Rerun != nil {
		if len(unsent) > 0 {
			l.st.Rerun.Checks = slices.DeleteFunc(l.st.Rerun.Checks, func(rc run.RerunCheck) bool {
				return slices.Contains(unsent, rc.Run)
			})
		}
		if len(l.st.Rerun.Checks) == 0 {
			l.st.Rerun = nil
		}
	}
	l.st.Failing, l.st.FixBase = nil, ""
	l.st.Turn, l.st.LeadInput, l.st.CleanAsked = nil, "", false
	l.st.Step = StepChecks
	if err := l.save(); err != nil {
		return err
	}
	if stop != nil {
		l.syncDecisions(ctx)
		return stop
	}
	if requested {
		var recordedNames []string
		if l.st.Rerun != nil {
			for _, rc := range l.st.Rerun.Checks {
				recordedNames = append(recordedNames, rc.Name)
			}
		}
		var text string
		switch {
		case !hasGH:
			text = fmt.Sprintf("kingpin runs %s again on %s, whose failures the lead rejected", strings.Join(localNames, ", "), short(l.st.Pushed))
		case len(localNames) == 0:
			text = fmt.Sprintf("kingpin asked GitHub to run %s again on %s, whose failures the lead rejected", strings.Join(recordedNames, ", "), short(l.st.Pushed))
		default:
			text = fmt.Sprintf("kingpin asked GitHub to run %s again, and runs %s again itself, on %s, whose failures the lead rejected", strings.Join(recordedNames, ", "), strings.Join(localNames, ", "), short(l.st.Pushed))
		}
		l.event(harness.Event{Kind: KindChecks, Text: text})
	} else {
		text := fmt.Sprintf("the lead's fix of the conflict pushed nothing: %s already holds %s of %s, so kingpin asks GitHub about the conflict again", short(l.st.Pushed), short(l.st.Conflict), l.st.Base)
		if l.st.Local() {
			text = fmt.Sprintf("the lead's fix of the conflict made no commit: %s already holds %s of %s, so kingpin checks the conflict again", short(l.st.Pushed), short(l.st.Conflict), l.st.Base)
		}
		l.event(harness.Event{Kind: KindChecks, Text: text})
	}
	l.syncDecisions(ctx)
	return nil
}

// review runs the round's review, posts it, and decides what follows.
func (l *Loop) review(ctx context.Context) error {
	l.enter(StepReview)
	round := l.st.Round
	rev, err := l.findings(round)
	if errors.Is(err, os.ErrNotExist) {
		rev, err = l.runReview(ctx)
	}
	if err != nil {
		return err
	}
	checks, v, err := l.verdict(ctx, rev)
	if err != nil {
		return err
	}
	if !l.st.RoundReviewed {
		body := review.RenderReview(review.Input{
			Run: l.st.ID, Round: round, Rev: rev, Verdict: v, Checks: checks, HeadSHA: l.st.Reviewed,
			Reviewer: "`" + l.st.Bindings.Reviewer.String() + "`", BlockOn: l.st.Limits.BlockOn, FullReviews: l.fullReviews(), Previous: l.previousFixed(round),
			NoPR: l.st.NoPR(),
		})
		if err := os.WriteFile(filepath.Join(l.Dir.RoundDir(round), "review.md"), []byte(body), 0o600); err != nil {
			return err
		}
		if err := l.postOnce(ctx, round, review.KindReview, body); err != nil {
			return err
		}
		l.st.RoundReviewed, l.st.Verdict, l.st.EarlyReview = true, v.Label(), false
		if err := l.save(); err != nil {
			return err
		}
	} else if d := l.st.Dismissal; d != nil && d.Round == round {
		if err := l.postOnce(ctx, round, fmt.Sprintf("dismissed-t%d", d.Turn), l.dismissalBody(rev, d, v, checks)); err != nil {
			return err
		}
		l.st.Verdict, l.st.Dismissal = v.Label(), nil
		if err := l.save(); err != nil {
			return err
		}
	} else if v.Label() != l.st.Verdict {
		// A resumed run whose checks have moved since its review was posted.
		body := fmt.Sprintf("%s\n## kingpin: round %d's verdict is now %s\n\nChecks on `%s`: %s\n",
			review.Marker(l.st.ID, round, "verdict"), round, v.Label(), short(l.st.Reviewed), checksSummary(checks))
		if v.Conflict != "" {
			if l.st.NoPR() {
				body += fmt.Sprintf("\nThe branch conflicts with %s at `%s`.\n", l.st.Base, short(v.Conflict))
			} else {
				body += fmt.Sprintf("\nThe pull request conflicts with %s at `%s`.\n", l.st.Base, short(v.Conflict))
			}
		}
		if err := l.postOnce(ctx, round, "verdict", body); err != nil {
			return err
		}
		l.st.Verdict = v.Label()
		if err := l.save(); err != nil {
			return err
		}
	}
	text := fmt.Sprintf("round %d: %s (%s blocking", round, v.Label(), plural(len(v.Blocking), "finding", "findings"))
	if n := len(v.Exempt); n > 0 {
		text += fmt.Sprintf(", %d not blocking after --full-reviews %d", n, l.fullReviews())
	}
	if n := len(v.ExemptReopen); n > 0 {
		text += fmt.Sprintf(", %d not blocking after the reopen", n)
	}
	if n := len(v.Dismissed); n > 0 {
		text += fmt.Sprintf(", %d dismissed by a person", n)
	}
	text += "; checks: " + checksSummary(checks)
	if v.Conflict != "" {
		text += fmt.Sprintf("; conflicts with %s at %s", l.st.Base, short(v.Conflict))
	}
	l.event(harness.Event{Kind: KindVerdict, Text: text + ")"})
	return l.decide(ctx, rev, v)
}

// reviewGuide returns the repository's review guide as the base branch has
// it, and "" when the base branch has none. A pull request cannot change the
// guide its own review reads. A git error is a warning, and the review or the
// lead's bar goes on without the guide: the guide helps a review, and a run
// does not stop for it. A loop that is stopped while it reads the guide
// returns the context's error, as at any other point, and reads the guide
// again when it resumes.
func (l *Loop) reviewGuide(ctx context.Context) (string, error) {
	text, err := l.git().FileAt(ctx, l.baseRef(), review.GuideFile)
	switch {
	case err == nil:
		return text, nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	}
	l.warn("reading %s from %s: %v: going on without the repository's review guide", review.GuideFile, l.baseRef(), err)
	return "", nil
}

// runReview runs the reviewer in a fresh session on the pull request, or on
// the change since a ready verdict after a reopen, checks its reply against
// the contract, and checks that it changed nothing.
func (l *Loop) runReview(ctx context.Context) (*review.Reviewed, error) {
	g, round := l.git(), l.st.Round
	if l.st.Turn == nil {
		head, err := g.Head(ctx)
		if err != nil {
			return nil, err
		}
		porcelain, err := g.Status(ctx)
		if err != nil {
			return nil, err
		}
		if head != l.st.Pushed {
			if l.st.Local() {
				return nil, stopf("the worktree's HEAD %s is not the published %s", short(head), short(l.st.Pushed))
			}
			return nil, stopf("the worktree's HEAD %s is not the pushed %s", short(head), short(l.st.Pushed))
		}
		l.st.Reviewed, l.st.ReviewStatus = head, porcelain
		if err := l.save(); err != nil {
			return nil, err
		}
	}
	in := review.PromptInput{
		Round: round, Branch: l.st.Branch,
		BaseSHA: l.baseRef(), HeadSHA: l.st.Reviewed, Issue: l.issueRef(),
		Previous: l.previousFixed(round), BlockOn: l.st.Limits.BlockOn,
	}
	if l.st.PR != nil {
		in.PR, in.URL = l.st.PR.Number, l.st.PR.URL
	}
	if l.st.NoPR() {
		in.NoPR, in.Base = true, l.st.Base
		in.Title = l.st.Headline()
		desc, err := l.Dir.ReadFile(run.DescriptionFile)
		if err != nil {
			in.Description = "(description.md is missing from the run directory)"
		} else {
			in.Description = string(desc)
		}
	}
	sc := l.changeSince(ctx, round)
	switch {
	case sc != nil:
		in.Files, in.Change, in.Picked, in.Request = sc.files, &sc.change, sc.picked, sc.request
	case l.st.NoPR():
		files, err := g.DiffFiles(ctx, l.baseRef(), l.st.Reviewed)
		if err != nil {
			return nil, stopf("listing the files %s changes: %v", l.prURL(), err)
		}
		in.Files, in.Request = files, l.requestBefore(round)
	default:
		gh := l.deps.GitHub
		files, err := gh.Files(ctx, l.st.PR.Number)
		if err != nil {
			return nil, stopf("listing the files %s changes: %v", l.prURL(), err)
		}
		in.Files, in.Request = files, l.requestBefore(round)
	}
	checks, err := l.readChecks(ctx)
	if err != nil {
		return nil, stopf("reading the checks on %s: %v", l.prURL(), err)
	}
	in.Checks, in.Early = checks, l.st.EarlyReview
	var paths []string
	for _, f := range in.Files {
		paths = append(paths, f.Path)
	}
	rctx := review.Context{Round: round, Files: paths, Previous: in.Previous, Change: in.Change != nil,
		Request: strings.TrimSpace(in.Request) != "", NoPR: l.st.NoPR()}
	if in.Guide, err = l.reviewGuide(ctx); err != nil {
		return nil, err
	}
	reply, err := l.exchange(ctx, turnSpec{
		role:    profile.Reviewer,
		purpose: fmt.Sprintf("review round %d of %s", round, l.prURL()),
		prompt:  review.Prompt(in),
		check: func(r status.Reply) []string {
			_, p, _ := review.Check(r, rctx)
			return p
		},
		retry: review.RetryPrompt,
	})
	if err != nil {
		return nil, err
	}
	rev, _, warnings := review.Check(reply, rctx)
	for _, w := range warnings {
		l.warn("review round %d: %s", round, w)
	}
	head, err := g.Head(ctx)
	if err != nil {
		return nil, err
	}
	branch, err := g.Branch(ctx)
	if err != nil {
		return nil, err
	}
	porcelain, err := g.Status(ctx)
	if err != nil {
		return nil, err
	}
	if head != l.st.Reviewed || branch != l.st.Branch || porcelain != l.st.ReviewStatus {
		return nil, stopf("the reviewer changed the worktree: it was on %s at %s with status %q, and is now on %q at %s with status %q",
			l.st.Branch, short(l.st.Reviewed), l.st.ReviewStatus, branch, short(head), porcelain)
	}
	rev.Commit, rev.Change = l.st.Reviewed, in.Change
	var unplaced map[int]bool
	if sc != nil {
		unplaced = l.exemptOlder(ctx, rev, round, sc.own)
	}
	l.exempt(ctx, rev, round, unplaced)
	if l.st.Reopened != nil {
		l.inheritDismissals(rev, round)
	}
	dir := l.Dir.RoundDir(round)
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte(rev.Notes), 0o600); err != nil {
		return nil, err
	}
	if err := l.Dir.WriteJSON(filepath.Join(dir, "findings.json"), rev); err != nil {
		return nil, err
	}
	l.st.Turn = nil
	return rev, l.save()
}

// findings reads a round's validated review.
func (l *Loop) findings(round int) (*review.Reviewed, error) { return readFindings(l.Dir, round) }

func readFindings(d *run.Dir, round int) (*review.Reviewed, error) {
	dir := d.RoundDir(round)
	var rev review.Reviewed
	if err := d.ReadJSON(filepath.Join(dir, "findings.json"), &rev); err != nil {
		return nil, err
	}
	notes, _ := os.ReadFile(filepath.Join(dir, "notes.md"))
	rev.Notes = string(notes)
	return &rev, nil
}

// previousFixed returns the findings the previous round's fix was for: its
// blocking findings, and those a person picked after a ready verdict. They
// are the ledger the reviewer re-checks against the current code. A finding
// a person dismissed is left out, even one they picked: it does not block,
// and the next review does not check it again.
func (l *Loop) previousFixed(round int) []review.Finding {
	if round <= 1 {
		return nil
	}
	prev, err := l.findings(round - 1)
	if err != nil {
		return nil
	}
	var out []review.Finding
	for _, f := range prev.Findings {
		if f.Dismissed == nil && (f.Blocks(l.st.Limits.BlockOn) || slices.Contains(l.st.Picked, f.ID)) {
			out = append(out, f)
		}
	}
	return out
}

// requestBefore is what a person asked the lead after the review before
// round's, or "": the fix since that review did it.
func (l *Loop) requestBefore(round int) string {
	if r := l.st.Request; r != nil && r.Round == round-1 {
		return r.Text
	}
	return ""
}

func (l *Loop) issueRef() string {
	st := l.st
	switch {
	case st.Issue != nil && st.Issue.Local:
		if st.NoPR() {
			return "written for this run and never filed; it is quoted word for word under \"## Issue\" in the description"
		}
		return "written for this run and never filed; it is quoted word for word under \"## Issue\" in the pull request's description"
	case st.Issue != nil && st.Issue.URL != "":
		return st.Issue.URL + " (read it with `gh issue view " + st.Issue.URL + "`)"
	case st.Kind == run.KindReview && st.NoPR():
		return "the branch's title and description, quoted below under \"## The description\""
	case st.Kind == run.KindReview:
		return "the issues the pull request closes, if any, and its description"
	}
	if st.NoPR() {
		return "the description"
	}
	return "the pull request's description"
}

// verdict computes the round's verdict. With no blocking finding but checks
// still pending, it waits for them first. After a review that started while
// they ran, it waits for them whatever the review found, so that one fix gets
// the findings and the checks that failed.
func (l *Loop) verdict(ctx context.Context, rev *review.Reviewed) ([]review.CheckRun, review.Verdict, error) {
	checks, err := l.readChecks(ctx)
	if err != nil {
		return nil, review.Verdict{}, stopf("reading the checks on %s: %v", l.prURL(), err)
	}
	v := review.Decide(rev, checks, l.st.Limits.BlockOn)
	if len(v.Pending) > 0 && (l.st.EarlyReview || len(v.Blocking) == 0 && len(v.Failing) == 0) {
		if checks, _, err = l.waitPending(ctx, time.Now(), l.localResults(), false); err != nil {
			return nil, review.Verdict{}, err
		}
		v = review.Decide(rev, checks, l.st.Limits.BlockOn)
	}
	if len(v.Failing) == 0 {
		// As the checks step does when it waits for them. Not only after an
		// early review: a run that stopped on a check can be resumed once the
		// check passes, and EarlyReview is cleared by then.
		l.st.CheckFixes = 0
	}
	// The base branch can move while the review runs, and a pull request
	// that no longer merges is not ready, whatever the review found.
	base, err := l.conflict(ctx, l.sleep)
	if err != nil {
		return nil, review.Verdict{}, err
	}
	return checks, v.WithConflict(base), l.saveChecks(checks)
}

// decide says what follows a round's review.
func (l *Loop) decide(ctx context.Context, rev *review.Reviewed, v review.Verdict) error {
	switch {
	case v.Ready:
		return &End{Ready: true, Reason: fmt.Sprintf("ready to merge: %s, round %d%s", l.prURL(), l.st.Round, l.briefs())}
	case len(v.Blocking) == 0 && len(v.Failing) == 0 && v.Conflict == "":
		return stopf("%s still pending on %s after --checks-wait %s, after a review with no blocking finding",
			plural(len(v.Pending), "check", "checks"), short(l.st.Reviewed), l.st.Limits.ChecksWait)
	case l.st.Round >= l.st.Limits.MaxRounds:
		return &Stop{
			Reason: fmt.Sprintf("round %d is needs-work, and --max-rounds is %d: no fix starts that no review would check", l.st.Round, l.st.Limits.MaxRounds),
			Rounds: l.st.Round + 1,
		}
	}
	if len(v.Blocking) == 0 {
		// Only failing checks, or a conflict: a check fix, and the next
		// round reviews it.
		return l.toCheckFix(ctx, v.Failing, v.Conflict)
	}
	if len(v.Failing) > 0 && l.st.Limits.ReviewsDuringChecks() {
		// With the setting, a check that fails goes to this fix when the
		// review found something, and not to a check fix before the review.
		// So this fix counts as one, or a check that no fix turns green would
		// go on until --max-rounds.
		if err := l.checkFixesSpent(v.Failing, v.Conflict); err != nil {
			return err
		}
		l.st.CheckFixes++
	}
	l.st.Failing, l.st.Conflict, l.st.FixBase = v.Failing, v.Conflict, l.st.Reviewed
	l.st.Step, l.st.LeadInput = StepFix, l.withSet(l.fixPrompt(rev, v))
	return l.save()
}

// postOnce posts a comment unless one with its marker is already on the PR.
// In a run with no pull request it writes the comment file in the run
// directory (recordOnce) instead.
func (l *Loop) postOnce(ctx context.Context, round int, kind, body string) error {
	if l.st.NoPR() {
		return l.recordOnce(round, kind, body)
	}
	gh, n := l.deps.GitHub, l.st.PR.Number
	comments, err := gh.Comments(ctx, n)
	if err != nil {
		return stopf("reading the comments on %s: %v", l.prURL(), err)
	}
	for _, c := range comments {
		if review.HasMarker(c.Body, l.st.ID, round, kind) {
			l.info("the %s comment for round %d is already posted: %s", kind, round, c.URL)
			return nil
		}
	}
	body = forGitHub(body)
	if len(body) > review.MaxComment {
		body = strings.ToValidUTF8(body[:review.MaxComment], "") + "\n\n(truncated: the whole text is in the run directory)\n"
	}
	l.crash("comment:before")
	c, err := gh.Comment(ctx, n, body)
	if err != nil {
		return stopf("posting the %s comment on %s: %v", kind, l.prURL(), err)
	}
	l.crash("comment:after")
	l.event(harness.Event{Kind: KindComment, Text: c.URL})
	return nil
}

// syncDecisions writes the run's decisions into the PR description. In a run
// with no pull request it rewrites description.md instead.
func (l *Loop) syncDecisions(ctx context.Context) {
	if l.st.NoPR() {
		if err := l.syncDescription(); err != nil {
			l.warn("updating the decisions in %s: %v", l.descriptionPath(), err)
		}
		return
	}
	if l.st.PR == nil || len(l.st.Decisions) == 0 {
		return
	}
	pr, err := l.deps.GitHub.PR(ctx, l.st.PR.Number)
	if err != nil {
		l.warn("reading %s to update its decisions: %v", l.prURL(), err)
		return
	}
	body := forGitHub(WithDecisions(pr.Body, l.st.Decisions))
	if body == pr.Body {
		return
	}
	if err := l.deps.GitHub.EditBody(ctx, pr.Number, body); err != nil {
		l.warn("updating the decisions in %s: %v", l.prURL(), err)
	}
}
