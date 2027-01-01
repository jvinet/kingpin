package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
)

// timeline sorts a run's events, as they arrive, into the parts of the run a
// person moves between: a group for each step before the pull request and
// one for each round after it, and in each group a row for each turn and one
// for each stretch of kingpin's own events between turns.
type timeline struct {
	events []harness.Event
	groups []*group
	byKey  map[string]*group
	turns  map[int]*row
	open   *row // the turn that started and has not ended: events with no turn join it

	// calls counts the tool calls that follow an event, by its index, up to
	// the next event that is neither a tool call nor a result: with the tool
	// calls hidden, the events pane shows the count on that event's row.
	// caller is the event that the tool calls being added follow, or -1.
	calls  map[int]int
	caller int

	// Where an event that carries no step stands, for a run recorded before
	// events carried one: the step the last step event entered, and the
	// round worked out from the steps since.
	step     string
	round    int
	advance  bool // the next checks step starts a new round
	reviewed bool // the round's review ran
}

// A group is a step before the pull request, or a round.
type group struct {
	key        string // setup, clarify, implement, publish, or round-<n>
	title      string
	round      int
	start, end time.Time
	rows       []*row
	events     []int // every event of the group, in order
}

// A row is a turn, or a stretch of kingpin's own events between turns.
type row struct {
	g          *group
	turn       int // 0 for a stretch
	role       string
	task       int
	purpose    string
	status     string // the status the turn's reply ended with
	how        string // how the turn ended: finished, stopped, failed
	start, end time.Time
	ended      bool // the turn ended, or another started after it
	events     []int
}

// id names a row, so the cursor stays on it as rows are added.
func (r *row) id() string {
	if r.turn > 0 {
		return "t" + strconv.Itoa(r.turn)
	}
	for i, o := range r.g.rows {
		if o == r {
			return r.g.key + "/" + strconv.Itoa(i)
		}
	}
	return r.g.key
}

func newTimeline() *timeline {
	return &timeline{byKey: map[string]*group{}, turns: map[int]*row{}, calls: map[int]int{}, caller: -1}
}

// roundSteps are the steps that make up a round.
var roundSteps = map[string]bool{flow.StepChecks: true, flow.StepCheckFix: true, flow.StepReview: true, flow.StepFix: true}

var loopAt = regexp.MustCompile(`at step ([a-z-]+), round (\d+)`)

// briefPurpose is the purpose of a sidekick's turn on a brief.
var briefPurpose = regexp.MustCompile(`^brief (\d+) from the lead`)

// add files an event, and returns its index.
func (tl *timeline) add(e harness.Event) int {
	i := len(tl.events)
	tl.events = append(tl.events, e)
	switch e.Kind {
	case harness.KindToolCall:
		if tl.caller >= 0 {
			tl.calls[tl.caller]++
		}
	case harness.KindToolResult:
		// A result goes with its call: the calls after it count on the
		// same row.
	default:
		tl.caller = i
	}
	step, round := tl.place(e)
	switch e.Kind {
	case flow.KindLoop, flow.KindStopped, flow.KindEnded:
		// The loop that ran the open turn is gone, or the run is over: a
		// turn with no end of its own ends here.
		tl.closeOpen()
	}
	var r *row
	switch {
	case e.Kind == flow.KindTurn:
		tl.closeOpen()
		r = &row{turn: e.Turn, role: e.Role, task: e.Task, purpose: e.Text, start: e.Time}
		if m := briefPurpose.FindStringSubmatch(e.Text); r.task == 0 && r.role == profile.Sidekick && m != nil {
			// A run logged before events carried their brief: the
			// sidekick's turn names it.
			r.task, _ = strconv.Atoi(m[1])
		}
		r.g = tl.group(step, round, e.Time)
		r.g.rows = append(r.g.rows, r)
		tl.turns[e.Turn] = r
		tl.open = r
	case e.Turn > 0:
		r = tl.turns[e.Turn]
		if r == nil {
			// The turn started before the events this timeline has, or its
			// start was not logged.
			r = &row{turn: e.Turn, role: e.Role, task: e.Task, start: e.Time}
			r.g = tl.group(step, round, e.Time)
			r.g.rows = append(r.g.rows, r)
			tl.turns[e.Turn] = r
		}
		switch e.Kind {
		case flow.KindTurnEnd:
			r.ended, r.end = true, e.Time
			r.how, _, _ = strings.Cut(e.Text, ":")
			if strings.HasPrefix(r.how, "stopped") {
				r.how = "stopped"
			}
			if tl.open == r {
				tl.open = nil
			}
		case flow.KindStatus:
			r.status = e.Text
		}
	case tl.open != nil && e.Kind != flow.KindStep:
		r = tl.open
	default:
		g := tl.group(step, round, e.Time)
		// A reopen, a dismissal and a merge start a stretch of their own,
		// apart from the run's end before them. The review step's events
		// after a dismissal join the dismissal's stretch, and its verdict
		// then names it. A verdict that waited for the checks starts one too,
		// so that the row before it shows how they ended.
		if n := len(g.rows); n > 0 && g.rows[n-1].turn == 0 && e.Kind != flow.KindReopened && e.Kind != flow.KindDismissed && e.Kind != flow.KindMerged &&
			(e.Kind != flow.KindVerdict || !tl.countsChecks(g.rows[n-1])) {
			r = g.rows[n-1]
		} else {
			r = &row{g: g, start: e.Time}
			g.rows = append(g.rows, r)
		}
	}
	r.events = append(r.events, i)
	if !r.ended || r.turn == 0 {
		r.end = e.Time
	}
	r.g.events = append(r.g.events, i)
	r.g.end = e.Time
	return i
}

// countsChecks says whether a stretch holds the counts of how checks ended.
func (tl *timeline) countsChecks(r *row) bool {
	return slices.ContainsFunc(r.events, func(i int) bool {
		e := tl.events[i]
		return e.Kind == flow.KindChecks && checkCounts.MatchString(e.Text)
	})
}

// closeOpen ends the open turn where it stands: it logged no end, so it was
// cut off.
func (tl *timeline) closeOpen() {
	if tl.open != nil {
		tl.open.ended, tl.open.how = true, "cut off"
		tl.open = nil
	}
}

// place is the step and round an event belongs to: the ones it carries, or,
// for an event recorded before events carried them, the ones its run's step
// events and loop starts say.
func (tl *timeline) place(e harness.Event) (string, int) {
	if e.Step != "" {
		tl.step, tl.round = e.Step, e.Round
		return e.Step, e.Round
	}
	switch e.Kind {
	case flow.KindLoop:
		if m := loopAt.FindStringSubmatch(e.Text); m != nil {
			tl.step = m[1]
			tl.round, _ = strconv.Atoi(m[2])
			tl.advance, tl.reviewed = false, false
		}
	case flow.KindStep:
		tl.enter(e.Text)
	}
	return tl.step, tl.round
}

// enter follows the loop into a step, for a run whose events carry none: a
// round starts at the first checks after the pull request, and the next one
// at the checks after a fix, or after a check fix that followed the round's
// review.
func (tl *timeline) enter(step string) {
	switch {
	case !roundSteps[step]:
	case tl.round == 0:
		tl.round = 1
	case step == flow.StepChecks && tl.advance:
		tl.round++
		tl.advance, tl.reviewed = false, false
	case step == flow.StepReview:
		tl.reviewed = true
	case step == flow.StepFix || (step == flow.StepCheckFix && tl.reviewed):
		tl.advance = true
	}
	tl.step = step
}

// group is the group of a step and round, which starts at t if it is new.
func (tl *timeline) group(step string, round int, t time.Time) *group {
	key, title := step, stepTitle(step)
	switch {
	case roundSteps[step]:
		key, title = fmt.Sprintf("round-%d", round), fmt.Sprintf("Round %d", round)
	case step == "":
		key, title = flow.StepSetup, stepTitle(flow.StepSetup)
	}
	g := tl.byKey[key]
	if g == nil {
		g = &group{key: key, title: title, round: round, start: t}
		tl.byKey[key] = g
		tl.groups = append(tl.groups, g)
	}
	return g
}

func stepTitle(step string) string {
	if step == "" {
		return ""
	}
	return strings.ToUpper(step[:1]) + step[1:]
}

// turnRows are the turns, in order.
func (tl *timeline) turnRows() []*row {
	var out []*row
	for _, g := range tl.groups {
		for _, r := range g.rows {
			if r.turn > 0 {
				out = append(out, r)
			}
		}
	}
	return out
}

// quiet are the kinds that, on their own, are not worth a row in the list:
// a stretch of only these is folded into its group.
var quiet = map[string]bool{
	flow.KindStep:    true,
	flow.KindInfo:    true,
	flow.KindComment: true,
	flow.KindLoop:    true,
}

// shown says whether a row is listed: a turn always is, a stretch when
// something in it is worth a row. A loop start is, past the run's first
// event: it is a resume.
func (tl *timeline) shown(r *row) bool {
	if r.turn > 0 {
		return true
	}
	for _, i := range r.events {
		e := tl.events[i]
		if !quiet[e.Kind] || (e.Kind == flow.KindLoop && i > 0) {
			return true
		}
	}
	return false
}

// salience orders kingpin's own events by how much they say about a stretch:
// the first kind a stretch holds names it.
var salience = []string{
	flow.KindVerdict, flow.KindEnded, flow.KindStopped, flow.KindReopened, flow.KindDismissed, flow.KindMerged, flow.KindQuestions, flow.KindPR,
	flow.KindChecks, flow.KindCheck, flow.KindPush, flow.KindPublish, flow.KindPaused, flow.KindTakeover, flow.KindSteer,
	flow.KindAnswers, flow.KindWarning, flow.KindLoop, flow.KindComment, flow.KindInfo, flow.KindStep,
}

var (
	pullNumber     = regexp.MustCompile(`/pull/(\d+)`)
	verdictLabel   = regexp.MustCompile(`^round \d+: ([a-z-]+)`)
	checkCounts    = regexp.MustCompile(`^checks on \S+: ([^(]*)`)
	earlyReview    = regexp.MustCompile(`^(\d+) pending checks? on \S+: the review starts now`)
	pushedRange    = regexp.MustCompile(`^pushed (\S+)`)
	publishedRange = regexp.MustCompile(`^published (\S+)`)
	questionLine   = regexp.MustCompile(`(?m)^\d+\. `)
	findingIDs     = regexp.MustCompile(`\bR\d+-F\d+\b`)
)

// stretchLabel names a stretch of kingpin's events by the one that says the
// most about it.
func (tl *timeline) stretchLabel(r *row) string {
	last := map[string]harness.Event{}
	for _, i := range r.events {
		e := tl.events[i]
		if e.Kind == flow.KindLoop && i == 0 {
			continue
		}
		last[e.Kind] = e
	}
	for _, k := range salience {
		e, ok := last[k]
		if !ok {
			continue
		}
		switch k {
		case flow.KindEnded:
			return "ended: " + e.Text
		case flow.KindStopped:
			return "stopped: " + e.Text
		case flow.KindReopened:
			if ids := findingIDs.FindAllString(e.Text, -1); len(ids) > 0 {
				return "reopened to fix " + strings.Join(ids, ", ")
			}
			return "reopened"
		case flow.KindDismissed:
			if ids := findingIDs.FindAllString(e.Text, -1); len(ids) > 0 {
				return "dismissed " + strings.Join(ids, ", ")
			}
			return "dismissed"
		case flow.KindMerged:
			return "merged"
		case flow.KindQuestions:
			n := len(questionLine.FindAllString(e.Text, -1))
			if _, answered := last[flow.KindAnswers]; answered {
				return fmt.Sprintf("%s, answered", plural(n, "question", "questions"))
			}
			return fmt.Sprintf("asks %s", plural(n, "question", "questions"))
		case flow.KindVerdict:
			if m := verdictLabel.FindStringSubmatch(e.Text); m != nil {
				return "verdict: " + m[1]
			}
			return "verdict"
		case flow.KindPR:
			if m := pullNumber.FindStringSubmatch(e.Text); m != nil {
				return "PR #" + m[1]
			}
			if strings.Contains(e.Text, " is on origin") {
				return "branch on origin"
			}
			return "pull request"
		case flow.KindChecks:
			if m := checkCounts.FindStringSubmatch(e.Text); m != nil {
				return "checks: " + strings.TrimSpace(m[1])
			}
			if m := earlyReview.FindStringSubmatch(e.Text); m != nil {
				return "checks: " + m[1] + " pending"
			}
			return "checks: " + e.Text
		case flow.KindCheck:
			first, _, _ := strings.Cut(e.Text, "\n")
			if e.Tool == flow.CheckFailed {
				if i := strings.LastIndex(first, "; log: "); i >= 0 {
					first = first[:i]
				}
			}
			return first
		case flow.KindPush:
			if m := pushedRange.FindStringSubmatch(e.Text); m != nil {
				return "pushed " + m[1]
			}
			return "pushed"
		case flow.KindPublish:
			if m := publishedRange.FindStringSubmatch(e.Text); m != nil {
				return "published " + m[1]
			}
			if strings.Contains(e.Text, ", with no remote; its description is ") {
				return "branch (local)"
			}
			return "published"
		case flow.KindPaused:
			return "paused"
		case flow.KindTakeover:
			return "takeover"
		case flow.KindSteer:
			return "message to the " + e.Role
		case flow.KindAnswers:
			return "answered"
		case flow.KindLoop:
			return "loop started"
		default:
			return e.Text
		}
	}
	return ""
}

// turnLabel is what a turn row says after its role: the status its reply
// ended with, the brief a sidekick's turn worked on, or how it ended.
func (r *row) turnLabel() string {
	switch {
	case r.task > 0 && r.role == profile.Sidekick:
		return "brief " + strconv.Itoa(r.task)
	case r.status != "":
		return r.status
	case !r.ended:
		return "running"
	case r.how != "" && r.how != "finished":
		return r.how
	}
	return ""
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// duration formats a span in at most 6 cells: 42s, 5m07s, 1h02m.
func duration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	case d < 100*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// offset formats how far into the run t is: 05:10, or 1:02:03.
func offset(d time.Duration) string {
	d = d.Round(time.Second)
	if d < 0 {
		d = 0
	}
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}
