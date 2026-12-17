package flow

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jvinet/kingpin/internal/colleagues"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

// discussionTimeout bounds the optional read of colleagues' comments: a gh
// that hangs must not hold the run.
const discussionTimeout = time.Minute

// readColleagues reads what colleagues wrote on the PR, records it and logs
// what is unanswered. A failed read is a warning, not a failure of the run.
func (l *Loop) readColleagues(ctx context.Context, atVerdict bool) (colleagues.Record, error) {
	last, err := colleagues.Load(l.Dir)
	if err != nil {
		return colleagues.Record{}, l.colleaguesError(err)
	}
	// Taken before the read, so a comment written during it is never older
	// than the record without being in it.
	at := time.Now()
	dctx, cancel := context.WithTimeout(ctx, discussionTimeout)
	defer cancel()
	d, err := l.deps.GitHub.Discussion(dctx, l.st.PR.Number)
	if err != nil {
		if dctx.Err() != nil && ctx.Err() == nil {
			err = fmt.Errorf("no answer within %s", discussionTimeout)
		}
		return colleagues.Record{}, l.colleaguesError(err)
	}
	l.crash("colleagues:read")
	rec := colleagues.Read(d, l.deps.Bots, last, at)
	if err := rec.Save(l.Dir); err != nil {
		return colleagues.Record{}, l.colleaguesError(err)
	}
	// The save comes before the event, so an ID a person has seen is always
	// on disk: a loop killed between the two gives the item the same ID.
	l.crash("colleagues:saved")
	if (atVerdict && rec.Outstanding()) || !rec.Same(last) {
		l.event(harness.Event{Kind: KindColleagues, Text: rec.Text()})
	}
	return rec, nil
}

func (l *Loop) colleaguesError(err error) error {
	e := fmt.Errorf("reading colleagues' comments on %s: %w; no verdict depends on them, and the last record stays", l.prURL(), err)
	l.warn("%s", e)
	return err
}

// ReadColleagues reads colleagues' comments on the run's PR again, for a
// person about to merge. The caller holds the run's lock, and st is the run's
// state.
func ReadColleagues(ctx context.Context, dir *run.Dir, st *run.State, deps Deps) (colleagues.Record, error) {
	if why := CanMerge(st); why != "" {
		return colleagues.Record{}, errors.New(why)
	}
	l, err := newLoop(dir, st, deps)
	if err != nil {
		return colleagues.Record{}, err
	}
	l.moveTo(func(p *place) { *p = place{step: st.Step, round: st.Round} })
	return l.readColleagues(ctx, false)
}
