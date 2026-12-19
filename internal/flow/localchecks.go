package flow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/checkrun"
	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/printable"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/repoconf"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// localChecks is the base branch's checks on one commit, as the checks step
// runs them.
type localChecks struct {
	commit  string
	checks  []repoconf.Check
	next    int // the next check to start, or to take from its record
	running *runningCheck
	results []review.CheckRun
}

type runningCheck struct {
	check    repoconf.Check
	timeout  time.Duration
	cancel   context.CancelFunc
	finished chan struct{} // closed once out and err are set
	out      checkrun.Outcome
	err      error
}

// repoChecks reads .kingpin.yaml from the base branch.
func (l *Loop) repoChecks(ctx context.Context, fetch bool) ([]repoconf.Check, error) {
	ref := l.baseRef()
	g := l.deps.Git(l.st.Repo)
	if fetch && !l.st.Local() {
		if err := g.Fetch(ctx, l.st.Base); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, l.recordLocalChecks(&run.LocalChecks{Ref: ref},
				stopf("fetching %s to read its %s: %v. kingpin resume reads it again", l.st.Base, repoconf.File, err))
		}
	}
	base, err := g.Resolve(ctx, ref)
	if err != nil || base == "" {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, l.recordLocalChecks(&run.LocalChecks{Ref: ref},
			stopf("%s names no commit, so kingpin cannot read its %s: %v. kingpin resume reads it again", ref, repoconf.File, err))
	}
	kind, text, err := g.EntryAt(ctx, base, repoconf.File)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, l.recordLocalChecks(&run.LocalChecks{Ref: ref, Base: base, Found: kind != git.EntryNone},
			stopf("reading %s on %s at %s: %v. kingpin resume reads it again", repoconf.File, ref, short(base), err))
	}
	switch kind {
	case git.EntryNone:
		l.st.LocalChecks = &run.LocalChecks{Ref: ref, Base: base}
		if err := l.save(); err != nil {
			return nil, err
		}
		return nil, nil
	case git.EntryFile:
		cfg, err := repoconf.Parse(text)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, l.recordLocalChecks(&run.LocalChecks{Ref: ref, Base: base, Found: true},
				stopf("%s on %s at %s: %v. Fix it on %s, and kingpin resume reads it again", repoconf.File, ref, short(base), err, l.st.Base))
		}
		names := make([]string, len(cfg.Checks))
		for i, c := range cfg.Checks {
			names[i] = c.Name
		}
		l.st.LocalChecks = &run.LocalChecks{Ref: ref, Base: base, Found: true, Names: names}
		if err := l.save(); err != nil {
			return nil, err
		}
		return cfg.Checks, nil
	default:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, l.recordLocalChecks(&run.LocalChecks{Ref: ref, Base: base, Found: true},
			stopf("%s on %s at %s is %s, not a regular file: a check is a gate, and kingpin passes none it cannot read. Make it a regular file on %s, or remove it, and kingpin resume reads it again",
				repoconf.File, ref, short(base), kind, l.st.Base))
	}
}

// recordLocalChecks records lc, with stop's message as its error, in the state
// and saves it, then returns stop.
func (l *Loop) recordLocalChecks(lc *run.LocalChecks, stop error) error {
	lc.Error = stop.Error()
	l.st.LocalChecks = lc
	if err := l.save(); err != nil {
		return err
	}
	return stop
}

// startLocal prepares to run checks on the published commit.
func (l *Loop) startLocal(ctx context.Context, checks []repoconf.Check) error {
	head, err := l.git().Head(ctx)
	if err != nil {
		return err
	}
	if head != l.st.Pushed {
		return stopf("the worktree's HEAD %s is not the published %s: kingpin runs .kingpin.yaml's checks on the commit it published", short(head), short(l.st.Pushed))
	}
	l.local = &localChecks{commit: l.st.Pushed, checks: checks}
	l.st.LocalChecks.Commit = l.st.Pushed
	l.st.LocalChecks.Results = nil
	return l.save()
}

// endLocal stops a check that is still running, without writing a record for
// it, and forgets the local run.
func (l *Loop) endLocal() {
	if l.local != nil && l.local.running != nil {
		rc := l.local.running
		rc.cancel()
		<-rc.finished
	}
	l.local = nil
}

// checkWake is the running check's finished channel, or nil when no check is
// running.
func (l *Loop) checkWake() <-chan struct{} {
	if l.local == nil || l.local.running == nil {
		return nil
	}
	return l.local.running.finished
}

// pumpLocal advances the local checks by one step: it takes a finished
// check's outcome, or starts the next check.
func (l *Loop) pumpLocal(ctx context.Context) error {
	if l.local == nil {
		return nil
	}
	lr := l.local
	if rc := lr.running; rc != nil {
		select {
		case <-rc.finished:
			lr.running = nil
			if rc.err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return stopf("running the check %s on %s: %v. kingpin resume runs it again", rc.check.Name, short(lr.commit), rc.err)
			}
			if err := l.Dir.WriteCheckRecord(lr.commit, run.CheckRecord{
				Name:    rc.check.Name,
				Command: rc.check.Run,
				Timeout: profile.Duration(rc.timeout),
				Outcome: rc.out,
			}); err != nil {
				return err
			}
			l.crash("check:after")
			logPath := l.Dir.CheckLog(lr.commit, rc.check.Name)
			lr.results = append(lr.results, l.localResult(rc.check, rc.timeout, rc.out, logPath))
			tool := CheckFailed
			if rc.out.Passed() {
				tool = CheckPassed
			}
			l.event(harness.Event{Kind: KindCheck, Tool: tool, Text: localEndText(l.localName(rc.check.Name), rc.out, rc.timeout, logPath, "")})
		default:
		}
	}
	for lr.running == nil && lr.next < len(lr.checks) {
		c := lr.checks[lr.next]
		lr.next++
		timeout := c.TimeoutOr(l.st.Limits.ChecksWait.D())
		logPath := l.Dir.CheckLog(lr.commit, c.Name)
		rec, err := l.Dir.ReadCheckRecord(lr.commit, c.Name)
		if err != nil {
			l.warn("reading %s: %v: running the check again", l.Dir.CheckRecordPath(lr.commit, c.Name), err)
			rec = nil
		}
		if rec != nil && rec.Command == c.Run && rec.Timeout.D() == timeout {
			lr.results = append(lr.results, l.localResult(c, timeout, rec.Outcome, logPath))
			tool := CheckFailed
			if rec.Passed() {
				tool = CheckPassed
			}
			l.event(harness.Event{Kind: KindCheck, Tool: tool, Text: localEndText(l.localName(c.Name), rec.Outcome, timeout, logPath, " (recorded earlier, not run again)")})
			continue
		}
		l.crash("check:before")
		l.event(harness.Event{Kind: KindCheck, Text: fmt.Sprintf("check %s: %s, on %s", l.localName(c.Name), printable.Line(c.Run), short(lr.commit))})
		if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
			return err
		}
		cctx, cancel := context.WithCancel(ctx)
		rc := &runningCheck{
			check:    c,
			timeout:  timeout,
			cancel:   cancel,
			finished: make(chan struct{}),
		}
		lr.running = rc
		spec := checkrun.Spec{
			Command: c.Run,
			Dir:     l.st.Worktree,
			Timeout: timeout,
			Log:     logPath,
			Grace:   l.deps.StopGrace,
			Started: func(p harness.Proc) {
				if err := l.Dir.SetCheckProc(&p); err != nil {
					l.warn("recording the check's process (pid %d): %v", p.PID, err)
				}
			},
		}
		go func() {
			defer close(rc.finished)
			rc.out, rc.err = l.deps.RunCheck(cctx, spec)
			if err := l.Dir.SetCheckProc(nil); err != nil {
				l.warn("clearing the check's process: %v", err)
			}
		}()
	}
	return nil
}

// localName is how a check of .kingpin.yaml is named in results and events:
// local/<name> in a run with a pull request, to tell it from GitHub's, and
// as written otherwise.
func (l *Loop) localName(name string) string {
	if l.st.NoPR() {
		return name
	}
	return "local/" + name
}

// localResult is the check result recorded for one check's outcome.
func (l *Loop) localResult(c repoconf.Check, timeout time.Duration, out checkrun.Outcome, logPath string) review.CheckRun {
	bucket := review.BucketPass
	if !out.Passed() {
		bucket = review.BucketFail
	}
	return review.CheckRun{
		Name:   l.localName(c.Name),
		Bucket: bucket,
		Local: &review.LocalCheck{
			Name:    c.Name,
			Command: c.Run,
			Result:  out.Result(timeout),
			Log:     logPath,
			Changes: out.Changes,
		},
	}
}

// localEndText is the end event of a check.
func localEndText(name string, out checkrun.Outcome, timeout time.Duration, logPath, suffix string) string {
	dur := out.Duration.Round(time.Second).String()
	if out.Passed() {
		return fmt.Sprintf("check %s: pass after %s%s", name, dur, suffix)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "check %s: fail (%s) after %s%s; log: %s\n", name, out.Result(timeout), dur, suffix, logPath)
	if len(out.Changes) > 0 {
		b.WriteString("The check changed the worktree:\n")
		b.WriteString(strings.Join(out.Changes, "\n"))
		b.WriteString("\n\n")
	}
	b.WriteString(localTail(logPath))
	return b.String()
}

// localTail reads the end of a check's log for its end event.
func localTail(logPath string) string {
	tail, cut, err := checkrun.Tail(logPath)
	if err != nil {
		return fmt.Sprintf("(the log cannot be read: %v)", err)
	}
	if tail == "" {
		return "(the log is empty)"
	}
	if cut {
		return "(the log's last lines)\n" + tail
	}
	return tail
}

// localDone reports whether every local check has an outcome.
func (l *Loop) localDone() bool {
	return l.local != nil && l.local.running == nil && l.local.next >= len(l.local.checks)
}

// localResults returns the local checks' results when they are for the
// published commit, and nil otherwise.
func (l *Loop) localResults() []review.CheckRun {
	if l.st.LocalChecks == nil || l.st.LocalChecks.Commit != l.st.Pushed {
		return nil
	}
	return l.st.LocalChecks.Results
}

// waitLocal runs the local checks and returns their results.
func (l *Loop) waitLocal(ctx context.Context) ([]review.CheckRun, error) {
	for {
		if err := l.drainInbox(ctx); err != nil {
			return nil, err
		}
		if err := l.pumpLocal(ctx); err != nil {
			return nil, err
		}
		if l.localDone() {
			break
		}
		if !l.waitPollFor(ctx, l.deps.Poll, l.checkWake()) {
			return nil, ctx.Err()
		}
	}
	l.st.LocalChecks.Results = l.local.results
	if err := l.save(); err != nil {
		return nil, err
	}
	return l.local.results, nil
}
