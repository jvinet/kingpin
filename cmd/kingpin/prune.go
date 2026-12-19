package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/console"
	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

func cmdPrune(ctx context.Context, args []string) int {
	fs := newFlags("prune")
	olderThan := fs.String("older-than", "", "Delete runs whose last event is older than this")
	incomplete := fs.Bool("incomplete", false, "Delete runs that have not ended too")
	dryRun := fs.Bool("dry-run", false, "Say what would be deleted, and delete nothing")
	if pos, err := parse(fs, args); err != nil {
		return parsed(err)
	} else if len(pos) > 0 {
		return usageError("prune", "give the age with --older-than, such as --older-than 7d")
	}
	if *olderThan == "" {
		return usageError("prune", "give --older-than, such as --older-than 7d")
	}
	age, err := parseAge(*olderThan)
	if err != nil {
		return usageError("prune", "--older-than: %v", err)
	}
	p := &pruner{
		ctx: ctx, out: os.Stdout, errs: os.Stderr, root: run.Root(),
		cutoff: time.Now().Add(-age), age: *olderThan, incomplete: *incomplete, dryRun: *dryRun,
	}
	return p.prune()
}

// agePattern splits an age into its weeks, its days, and the rest, which is
// a Go duration.
var agePattern = regexp.MustCompile(`^(?:(\d+)w)?(?:(\d+)d)?(.*)$`)

// maxAgeUnits bounds the weeks or days in an age, so that adding them up
// cannot overflow a time.Duration.
const maxAgeUnits = 100_000

// parseAge reads an age: weeks and days, as in 2w, 7d or 1w3d, then anything
// time.ParseDuration takes, as in 36h or 1d12h.
func parseAge(s string) (time.Duration, error) {
	bad := fmt.Errorf("%q is not an age such as 36h, 7d or 2w", s)
	if s == "" || strings.ContainsAny(s, "+-") {
		return 0, bad
	}
	m := agePattern.FindStringSubmatch(s)
	var d time.Duration
	for i, unit := range []time.Duration{7 * 24 * time.Hour, 24 * time.Hour} {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.Atoi(m[i+1])
		if err != nil || n > maxAgeUnits {
			return 0, fmt.Errorf("%q is too long an age", s)
		}
		d += time.Duration(n) * unit
	}
	if m[3] != "" {
		rest, err := time.ParseDuration(m[3])
		if err != nil {
			return 0, bad
		}
		if rest > math.MaxInt64-d {
			return 0, fmt.Errorf("%q is too long an age", s)
		}
		d += rest
	}
	if d <= 0 {
		return 0, fmt.Errorf("%q is no age: give one longer than 0", s)
	}
	return d, nil
}

// pruner deletes the runs whose last event is before cutoff.
type pruner struct {
	ctx       context.Context
	out, errs io.Writer
	root      string
	cutoff    time.Time
	age       string // --older-than as it was given
	// incomplete: delete runs that have not ended too.
	incomplete bool
	dryRun     bool
}

// pruneRun is one run, as kingpin prune reads it.
type pruneRun struct {
	dir  *run.Dir
	st   *run.State
	last time.Time
	// wtHeir and prHeir are the newest runs made after this one that name
	// its worktree and its PR, if any. setup never makes a worktree where
	// one is, so a worktree that several runs name is the newest one's: the
	// others' were gone when it was made. A PR that several runs name is the
	// newest one's to close.
	wtHeir, prHeir *run.State
}

// prune deletes the runs whose last event is before the cutoff: the runs
// that ended, and with --incomplete the others too. It says what it did with
// each, and returns the exit status: 1 when a run could not be deleted.
func (p *pruner) prune() int {
	status := 0
	if !p.dryRun {
		if err := run.RemoveDeleted(p.root); err != nil {
			fmt.Fprintf(p.errs, "kingpin prune: removing what an earlier prune left: %v\n", err)
			status = 1
		}
	}
	runs, err := p.read()
	if err != nil {
		return errf("prune", "%v", err)
	}
	var deleted, kept, left int
	var freed int64
	for _, r := range runs {
		switch {
		case !r.last.Before(p.cutoff):
			continue
		case r.st.Status != run.Ended && !p.incomplete:
			left++
			continue
		}
		o, err := p.one(r)
		if err != nil {
			fmt.Fprintf(p.errs, "kingpin prune: deleting %s: %v\n", r.st.ID, err)
			status = 1
			continue
		}
		verb := "deleted"
		if o.kept {
			verb = "kept"
			kept++
		} else {
			deleted++
			freed += o.size
		}
		if p.dryRun {
			verb = "would be " + verb
		}
		line := fmt.Sprintf("%s %s: %s, last event %s", verb, runName(o.st), o.st.Status, console.Since(o.last))
		if !o.kept {
			line += ", " + byteSize(o.size)
		}
		fmt.Fprintln(p.out, line)
		for _, n := range o.notes {
			fmt.Fprintln(p.out, "  "+strings.ReplaceAll(n, "\n", "\n  "))
		}
	}
	fmt.Fprintln(p.out, p.summary(deleted, kept, left, freed))
	return status
}

// read reads every run under the root, oldest first, with when each last did
// anything and which newer runs name its worktree and its PR. A run whose
// run.json does not read is left for a person, and named when it is old.
func (p *pruner) read() ([]pruneRun, error) {
	ids, err := run.List(p.root)
	if err != nil {
		return nil, err
	}
	var runs []pruneRun
	for _, id := range ids {
		dir, err := run.Open(p.root, id)
		if err != nil {
			continue
		}
		last := lastActive(dir)
		st, err := dir.Load()
		if err != nil {
			if last.Before(p.cutoff) {
				if e := errors.Unwrap(err); e != nil {
					err = e
				}
				fmt.Fprintf(p.out, "kept %s: its run.json does not read: %v\n  delete %s yourself if you no longer need it\n", id, err, dir.Path)
			}
			continue
		}
		runs = append(runs, pruneRun{dir: dir, st: st, last: last})
	}
	worktrees, prs := map[string]*run.State{}, map[string]*run.State{}
	for i := len(runs) - 1; i >= 0; i-- {
		r := &runs[i]
		if wt := r.st.Worktree; wt != "" {
			wt = filepath.Clean(wt)
			r.wtHeir = worktrees[wt]
			if r.wtHeir == nil {
				worktrees[wt] = r.st
			}
		}
		if r.st.PR != nil && r.st.PR.URL != "" {
			r.prHeir = prs[r.st.PR.URL]
			if r.prHeir == nil {
				prs[r.st.PR.URL] = r.st
			}
		}
	}
	return runs, nil
}

// pruned is what kingpin prune did with a run, or in a dry run would do.
type pruned struct {
	st   *run.State
	last time.Time
	kept bool
	size int64 // the bytes the run's directory took
	// notes say what else prune did, or why it kept the run.
	notes []string
}

// one deletes a run, or in a dry run says what deleting it would do.
func (p *pruner) one(r pruneRun) (pruned, error) {
	o := pruned{st: r.st, last: r.last}
	if p.dryRun {
		if pid := r.dir.LoopPID(); pid != 0 {
			o.kept, o.notes = true, []string{loopRuns(pid)}
			return o, nil
		}
		if r.st.Status == run.Ended {
			o.notes = endedWorktree(r)
			if r.st.NoPR() {
				if note := closeNote(r); note != "" {
					o.notes = append(o.notes, note)
				}
			}
		} else if o.notes, o.kept = p.wouldEnd(r); o.kept {
			return o, nil
		}
		o.size = r.dir.Size()
		return o, nil
	}
	lock, err := r.dir.Lock()
	var locked *run.LockedError
	if errors.As(err, &locked) {
		o.kept, o.notes = true, []string{loopRuns(locked.PID)}
		return o, nil
	}
	if err != nil {
		return o, err
	}
	defer lock.Release()
	// Read it again under the lock: a loop may have run it since.
	if r.st, err = r.dir.Load(); err != nil {
		return o, err
	}
	o.st, o.last = r.st, lastActive(r.dir)
	if !o.last.Before(p.cutoff) {
		o.kept, o.notes = true, []string{"a loop worked on it while kingpin prune ran"}
		return o, nil
	}
	if r.st.Status == run.Ended {
		o.notes = endedWorktree(r)
		if r.st.NoPR() {
			if note := closeNote(r); note != "" {
				o.notes = append(o.notes, note)
			}
		}
	} else if o.notes, o.kept = p.end(r); o.kept {
		return o, nil
	}
	o.size = r.dir.Size()
	return o, r.dir.Delete(r.st.Code)
}

// end does for a run that has not ended what kingpin cancel does for one that
// no loop runs: it stops the worker that a loop which died left behind, and
// removes the run's worktree, and a ship run's local branch, unless something
// in them is uncommitted or unpushed. A local run's branch always stays. keep
// is true when the worktree stays, or the worker may still run in it: the run
// then stays too, for kingpin resume, because it is the record of work that
// origin lacks. A worktree or a PR that a newer run names is that run's, and
// stays as it is.
func (p *pruner) end(r pruneRun) (notes []string, keep bool) {
	st := r.st
	if t := st.Turn; t != nil && !t.Finished && t.Proc != nil {
		if err := harness.StopProc(*t.Proc, harness.DefaultStopGrace); err != nil {
			return []string{fmt.Sprintf("stopping the %s's worker (pid %d) failed: %v", t.Role, t.Proc.PID, err)}, true
		}
	}
	if pid, err := stopLeftCheck(r.dir); err != nil {
		if pid == 0 {
			return []string{err.Error()}, true
		}
		return []string{fmt.Sprintf("stopping the .kingpin.yaml check (pid %d) failed: %v", pid, err)}, true
	}
	switch {
	case st.Worktree == "":
	case r.wtHeir != nil:
		if exists(st.Worktree) {
			notes = append(notes, fmt.Sprintf("left the worktree %s to run %s, which works in it", st.Worktree, r.wtHeir.Handle()))
		}
	default:
		why := flow.RemoveWorktreeIfDone(p.ctx, st, flow.Defaults(nil))
		if exists(st.Worktree) {
			return []string{why, "the run stays, for kingpin resume --run " + st.Handle()}, true
		}
		notes = append(notes, why)
	}
	if note := closeNote(r); note != "" {
		if r.prHeir != nil {
			note = fmt.Sprintf("the PR %s stays open: run %s works on it", st.PR.URL, r.prHeir.Handle())
		}
		notes = append(notes, note)
	}
	return notes, false
}

// closeNote is flow.ClosePRNote for a run prune deletes. A worktree that a
// newer run works in is that run's, so clearing it makes ClosePRNote advise
// closing the PR and deleting this run's branch, not closing the PR alone as
// it does while this run's worktree holds the branch.
func closeNote(r pruneRun) string {
	if r.wtHeir != nil {
		st := *r.st
		st.Worktree = ""
		return flow.ClosePRNote(&st)
	}
	return flow.ClosePRNote(r.st)
}

// wouldEnd says what end would do with a run, and changes nothing. A worker
// that a loop which died left running may still change the worktree before
// a prune that is not a dry run looks at it.
func (p *pruner) wouldEnd(r pruneRun) (notes []string, keep bool) {
	st := r.st
	if t := st.Turn; t != nil && !t.Finished && t.Proc != nil && harness.Alive(*t.Proc) {
		notes = append(notes, fmt.Sprintf("the %s's worker (pid %d), which a loop that died left running, would be stopped", t.Role, t.Proc.PID))
	}
	proc, err := r.dir.CheckProc()
	if err != nil {
		return append(notes, fmt.Sprintf("reading %s failed: %v", r.dir.File("checks", "running.json"), err), "the run would stay, for kingpin resume --run "+st.Handle()), true
	}
	if proc != nil && harness.Alive(*proc) {
		notes = append(notes, fmt.Sprintf("the .kingpin.yaml check (pid %d), which a loop that died left running, would be stopped", proc.PID))
	}
	switch {
	case st.Worktree == "" || !exists(st.Worktree):
	case r.wtHeir != nil:
		notes = append(notes, fmt.Sprintf("the worktree %s would stay for run %s, which works in it", st.Worktree, r.wtHeir.Handle()))
	default:
		if why := flow.WhyWorktreeStays(p.ctx, st, flow.Defaults(nil)); why != "" {
			return append(notes, fmt.Sprintf("the worktree %s would stay: %s", st.Worktree, why), "the run would stay, for kingpin resume --run "+st.Handle()), true
		}
		switch {
		case st.Local():
			notes = append(notes, fmt.Sprintf("the worktree %s would be removed; the branch %s holds the work, and stays", st.Worktree, st.Branch))
		case st.Kind == run.KindReview:
			notes = append(notes, fmt.Sprintf("the worktree %s would be removed", st.Worktree))
		default:
			notes = append(notes, fmt.Sprintf("the worktree %s and the local branch %s would be removed", st.Worktree, st.Branch))
		}
	}
	return notes, false
}

// endedWorktree notes the worktree that an ended run left, which stays as
// the run's end left it: with work in it that origin lacks. A local run's
// branch always stays.
func endedWorktree(r pruneRun) []string {
	if wt := r.st.Worktree; wt != "" && r.wtHeir == nil && exists(wt) {
		return []string{fmt.Sprintf("its worktree %s stays, as the run's end left it", wt)}
	}
	return nil
}

// summary is prune's last line: what it deleted and kept, and the runs it
// left because they have not ended.
func (p *pruner) summary(deleted, kept, left int, freed int64) string {
	var s string
	switch {
	case deleted == 0 && kept == 0 && p.incomplete:
		s = fmt.Sprintf("No run is older than %s.", p.age)
	case deleted == 0 && kept == 0:
		s = fmt.Sprintf("No run that has ended is older than %s.", p.age)
	default:
		del, keep := "Deleted", "Kept"
		if p.dryRun {
			del, keep = "Would delete", "Would keep"
		}
		if deleted == 0 {
			s = del + " none."
		} else {
			s = fmt.Sprintf("%s %s, %s.", del, runCount(deleted), byteSize(freed))
		}
		if kept > 0 {
			s += fmt.Sprintf(" %s %s.", keep, runCount(kept))
		}
	}
	switch {
	case left == 1:
		s += fmt.Sprintf(" 1 run that has not ended is older than %s: --incomplete deletes it too.", p.age)
	case left > 1:
		s += fmt.Sprintf(" %d runs that have not ended are older than %s: --incomplete deletes them too.", left, p.age)
	}
	return s
}

// lastActive is when a run last did anything: its last event, which kingpin
// status lists, or for a run with none, when its run.json was last written.
func lastActive(dir *run.Dir) time.Time {
	if e, ok := lastEvent(dir); ok {
		return e.Time
	}
	if fi, err := os.Stat(dir.File("run.json")); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// runName names a run by its code and its ID, or by its ID alone when it was
// made before codes.
func runName(st *run.State) string {
	if st.Code == "" {
		return st.ID
	}
	return st.Code + " " + st.ID
}

func loopRuns(pid int) string {
	if pid > 0 {
		return fmt.Sprintf("a loop is running it (pid %d)", pid)
	}
	return "a loop is running it"
}

func runCount(n int) string {
	if n == 1 {
		return "1 run"
	}
	return fmt.Sprintf("%d runs", n)
}

// byteSize is a size for a person, in powers of 1000.
func byteSize(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1_000_000:
		return fmt.Sprintf("%.0f kB", float64(n)/1e3)
	case n < 1_000_000_000:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
