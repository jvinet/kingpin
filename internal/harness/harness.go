// Package harness runs coding-agent harnesses (claude, pi, hax and maki) as
// headless workers, one process per turn, and normalizes their JSON event
// streams.
//
// It is the only code that knows a harness's flags and stream format. Each
// adapter decides how a turn ended from the harness's stream, never from its
// exit status: claude exits 0 after SIGINT, pi and maki exit 0 when the model
// call fails, and hax exits 130 after a stop that saved its work (see the
// design, docs/design/architecture.md, "Stopping a turn").
package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

// Harness names.
const (
	Claude = "claude"
	Pi     = "pi"
	Hax    = "hax"
	Maki   = "maki"
)

// Names lists the harnesses kingpin supports.
var Names = []string{Claude, Pi, Hax, Maki}

// Profile is what a role is bound to: a harness, a model in that harness's own
// syntax, an effort, and extra flags passed through unchanged.
type Profile struct {
	Harness string   `json:"harness" yaml:"harness"`
	Model   string   `json:"model,omitempty" yaml:"model"`
	Effort  string   `json:"effort,omitempty" yaml:"effort"`
	Args    []string `json:"args,omitempty" yaml:"args"`
}

// Event kinds the adapters emit.
const (
	KindText       = "text"
	KindToolCall   = "tool_call"
	KindToolResult = "tool_result"
	KindUsage      = "usage"
	KindNotice     = "notice" // what the harness did that a person may wonder about, and that is no failure
	KindError      = "error"
	KindDone       = "done"
)

// Usage is what one turn cost, as the harness reports it: the turn's own
// figures, never the session's, so the loop can add them up. On a plan sign-in
// a cost is an API-equivalent figure, not money spent.
type Usage struct {
	InputTokens      int64   `json:"input_tokens,omitempty"`
	OutputTokens     int64   `json:"output_tokens,omitempty"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
}

// Add adds o to u.
func (u *Usage) Add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.CacheReadTokens += o.CacheReadTokens
	u.CacheWriteTokens += o.CacheWriteTokens
	u.CostUSD += o.CostUSD
}

// Event is one line of a harness's JSON stream, normalized, or one decision
// kingpin makes. Every adapter emits the same kinds, so the event log,
// `kingpin status` and cost accounting do not depend on the harness. Run, Role,
// Turn, Step, Round and Task are filled in by the loop.
type Event struct {
	Time time.Time `json:"time"`
	Run  string    `json:"run,omitempty"`
	Role string    `json:"role,omitempty"`
	Turn int       `json:"turn,omitempty"`
	// Step is the step the loop last entered, and Round the round that step
	// began in: a fix's push stays in the round it fixes, and the pull
	// request in the publish step that opened it. Task is the brief the
	// sidekick works on, from the delegation to its report.
	Step  string `json:"step,omitempty"`
	Round int    `json:"round,omitempty"`
	Task  int    `json:"task,omitempty"`
	// Questions is the question set that a set's questions or answers event
	// is about: its number, which is the number of the lead's turn that
	// asked, so that a reader finds questions/<n>/ and turns/<n>/reply.md.
	Questions int    `json:"questions,omitempty"`
	Kind      string `json:"kind"`
	Text      string `json:"text,omitempty"`
	Tool      string `json:"tool,omitempty"`
	// Input is a tool call's argument whole, as the worker wrote it, when
	// Text cuts it short: Text puts it on one line and clips it. An error or
	// a notice about a call that did not run carries it too. Lang is the
	// language the argument is written in, for coloring it: "bash" for a
	// shell command, "python" for a script a tool runs itself, and empty when
	// it is not code.
	Input string `json:"input,omitempty"`
	Lang  string `json:"lang,omitempty"`
	Usage *Usage `json:"usage,omitempty"`
}

// EventSink receives events as they happen. It is called from the goroutine
// that reads the harness's stream, so it must not block for long.
type EventSink func(Event)

// Result is a finished turn.
type Result struct {
	// Text is the final assistant message; the status is the JSON block that
	// ends it. It is empty when the stream does not say what the reply is:
	// NoReply then says why, for the caller to have the reply written again.
	Text    string
	NoReply string
	Usage   Usage // what this turn cost
	// SessionCostUSD is what the session has cost so far, this turn included.
	// The caller keeps it and passes it back as the next turn's
	// Spec.SessionCostUSD.
	SessionCostUSD float64
}

// Proc identifies a running process: its PID and an opaque start-time token,
// so that a PID reused by another process is not mistaken for it.
type Proc struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

// TurnIO is where one turn's raw output goes, and how its process is reported.
type TurnIO struct {
	Stream  io.Writer  // the harness's stdout, as it came; may be nil
	Stderr  io.Writer  // the harness's stderr; may be nil
	Started func(Proc) // called once the harness process runs; may be nil
}

// Session is one harness conversation. Its first turn creates it; later turns
// resume it by ID.
type Session interface {
	// Turn runs one harness process: it sends prompt, passes the harness's events
	// to the sink, and returns when the process has exited. The first Turn of a new
	// session creates the conversation; every later one resumes it by ID.
	//
	// The error is nil only when the harness's stream says that the turn finished:
	// an exit status does not say. A turn that the harness says it could not save is
	// an error too, because the session would not hold it. Canceling ctx stops the
	// turn, and Turn then returns ctx's error. The session stays resumable.
	Turn(ctx context.Context, prompt string, tio TurnIO) (Result, error)

	// ID is the harness's session ID, or "" while it is not known yet (hax reports
	// it in the first record of a new session's stream).
	ID() string

	// Established reports whether a turn of this session has finished, so the
	// harness certainly holds the conversation.
	Established() bool

	// ResumeArgs is the command that opens this session in its harness's own
	// interactive interface, for a person. pi and hax need it run from the
	// session's directory.
	ResumeArgs() []string
}

// Spec says which session to open and how to run its turns.
type Spec struct {
	Profile     Profile
	Dir         string // the directory the harness runs in: the run's worktree
	ID          string // "" for a new session
	Established bool   // a turn of the session with this ID has finished before
	// SessionCostUSD is what the session had cost when its last turn
	// finished: that turn's Result.SessionCostUSD, and 0 for a new session.
	// claude reports a session's running total, not a turn's cost, so its
	// adapter subtracts this from the total to get what a turn cost.
	SessionCostUSD float64
	Env            []string // added to the harness's environment, e.g. KINGPIN_ROLE=lead
	Title          string   // a display name for a new session, where the harness takes one
	Sink           EventSink
	// OnID is called as soon as a new session's ID is known, before any of the
	// turn's work, so the caller can record it. May be nil.
	OnID func(id string)
	// Binary overrides the executable (tests); default: the harness's name.
	Binary string
	// StopGrace is how long a stopped harness gets to exit after SIGTERM before
	// it and its descendants are killed. Default 10s, ship_issue.py's grace.
	StopGrace time.Duration
}

// DefaultStopGrace is the time a harness gets to exit after SIGTERM.
const DefaultStopGrace = 10 * time.Second

// Errors a turn can end with, besides ctx's error.
var (
	// ErrSessionNotFound: the harness has no session with the ID, in this
	// directory. A resume never silently starts an empty session instead.
	ErrSessionNotFound = errors.New("the harness has no session with this ID in this directory")
	// errSessionExists: claude or maki refused --session-id for a session that
	// exists.
	errSessionExists = errors.New("the session ID is already in use")
)

// TurnError is a turn that ran but did not finish, by its stream's account.
type TurnError struct {
	Harness string
	Reason  string // what the stream said, or that it said nothing
	Exit    int    // the process's exit status; -1 if it died of a signal
	Stderr  string // the end of its stderr
}

func (e *TurnError) Error() string {
	msg := fmt.Sprintf("%s turn did not finish: %s (exit %d)", e.Harness, e.Reason, e.Exit)
	if e.Stderr != "" {
		msg += "; stderr: " + e.Stderr
	}
	return msg
}

// Open returns the session with the given ID in dir, or a new one when the ID
// is empty. It starts no process. It is the only code that knows a harness's
// flags and stream format.
func Open(spec Spec) (Session, error) {
	if spec.Dir == "" {
		return nil, errors.New("harness: no directory to run in")
	}
	if spec.Sink == nil {
		spec.Sink = func(Event) {}
	}
	if spec.StopGrace <= 0 {
		spec.StopGrace = DefaultStopGrace
	}
	var a adapter
	switch spec.Profile.Harness {
	case Claude:
		a = claudeAdapter{}
	case Pi:
		a = piAdapter{}
	case Hax:
		a = haxAdapter{}
	case Maki:
		a = makiAdapter{}
	default:
		return nil, fmt.Errorf("harness: unknown harness %q (want one of %v)", spec.Profile.Harness, Names)
	}
	if err := a.validate(spec.Profile); err != nil {
		return nil, err
	}
	if spec.Binary == "" {
		spec.Binary = spec.Profile.Harness
	}
	s := &session{spec: spec, a: a, id: spec.ID, established: spec.Established && spec.ID != ""}
	if s.id == "" && a.choosesID() {
		// kingpin fixes the ID before the first turn where the harness allows it,
		// so resuming never depends on parsing the harness's output.
		s.id = newUUID()
		if spec.OnID != nil {
			spec.OnID(s.id)
		}
	}
	return s, nil
}

// Valid reports whether the profile names a supported harness with values the
// harness accepts, without opening a session.
func Valid(p Profile) error {
	switch p.Harness {
	case Claude:
		return claudeAdapter{}.validate(p)
	case Pi:
		return piAdapter{}.validate(p)
	case Hax:
		return haxAdapter{}.validate(p)
	case Maki:
		return makiAdapter{}.validate(p)
	}
	return fmt.Errorf("unknown harness %q (want one of %v)", p.Harness, Names)
}

// Unsaved reports whether a turn that did not finish may be missing from its
// session, by the turn's output (TurnIO's Stream and Stderr), so that the
// session's next prompt has to repeat the turn's. Only maki is known to save a
// turn as it ends, and not as it goes.
func Unsaved(harness string, stream, stderr []byte) bool {
	return harness == Maki && !makiSaved(stream, stderr)
}

func oneOf(v string, allowed []string) bool { return slices.Contains(allowed, v) }
