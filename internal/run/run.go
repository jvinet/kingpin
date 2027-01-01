// Package run keeps a run's state in a directory of files. There is no daemon,
// so any kingpin process can pick a run up from its directory:
//
//	run.json        the run: issue, repo, worktree, branch, PR, publish, bindings, limits; the loop's step and round, and the turn in flight
//	issue.md        the issue's title and body
//	description.md  the description of a run with no pull request
//	sessions.json   role -> harness session
//	events.jsonl    every normalized event, and every decision kingpin makes
//	turns/<n>/      one turn: turn.json, prompt.md, reply.md, stream.jsonl, stderr.log
//	rounds/<n>/     a round's checks, findings, review comment and fix comment; in a run with no pull request, the round's comments under comments/
//	questions/<n>/  the lead's questions and a person's answers
//	inbox/          messages, answers and a cancel request from other kingpin processes
//	loop.lock       held by the process running the loop, for as long as it runs
//
// Only the loop writes run.json, sessions.json and events.jsonl. Every other
// kingpin process reads them, and writes only to inbox/, by renaming a
// finished file into place, so the loop never reads half a message.
//
// Beside the run directories, retired-codes lists the codes of the runs that
// kingpin prune deleted, which NewCode never draws again.
package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/status"
)

// Kinds of run.
const (
	KindShip   = "ship"
	KindReview = "review"
)

// Run states.
const (
	Running = "running" // a loop is working on it (or was, until it died)
	Waiting = "waiting" // waiting for a person's answers
	Stopped = "stopped" // a stop condition: `kingpin resume` goes on
	Ended   = "ended"   // a ready verdict, a cancel, or a branch review run's branch that moved before Setup; only `kingpin resume --fix` reopens one, after a ready verdict
)

// Issue is the issue a run works on.
type Issue struct {
	Number int    `json:"number,omitempty"` // 0 for a local issue
	URL    string `json:"url,omitempty"`
	Title  string `json:"title"`
	Local  bool   `json:"local,omitempty"`
}

// PR is the run's pull request.
type PR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// How a run publishes, in run.json's publish.
const (
	PublishPR     = "pr"     // push the branch to origin and open a pull request on GitHub
	PublishBranch = "branch" // push the branch to origin, and open no pull request
	PublishLocal  = "local"  // push nothing: the run's branch stays in the repository, with no remote
)

// DescriptionFile is the description of a run with no pull request, in its directory.
const DescriptionFile = "description.md"

// Merge is how a run's PR was merged.
type Merge struct {
	At     time.Time `json:"at"`
	Base   string    `json:"base"`             // the branch it was merged into
	Commit string    `json:"commit,omitempty"` // the commit the merge made on Base
	// Method is how kingpin merged it: squash, merge or rebase. It is ""
	// when the PR was merged before a person asked kingpin to.
	Method string `json:"method,omitempty"`
}

// Turn is the turn in flight, or one that did not finish and has to be
// continued. A turn that finished but was not yet acted on keeps its reply in
// turns/<n>/reply.md, so a new loop acts on it instead of asking again.
type Turn struct {
	N        int           `json:"n"`
	Role     string        `json:"role"`
	Purpose  string        `json:"purpose"`
	Proc     *harness.Proc `json:"proc,omitempty"`
	Started  time.Time     `json:"started"`
	Finished bool          `json:"finished,omitempty"`
	Stopped  string        `json:"stopped,omitempty"` // why it was stopped, if it was
	Message  string        `json:"message,omitempty"` // a person's message to continue it with
	Error    string        `json:"error,omitempty"`   // why it failed, if it did
	// Correction: this turn corrects a reply whose status kingpin rejected. A
	// correction's reply that is rejected again stops the run, with the
	// problems in Rejected; a resume then grants one more correction.
	Correction bool   `json:"correction,omitempty"`
	Rejected   string `json:"rejected,omitempty"`
}

// Task is a delegation: one sidekick turn on a brief.
type Task struct {
	N       int      `json:"n"`
	Brief   string   `json:"brief"`
	Base    string   `json:"base"`              // HEAD when the brief was given
	Pieces  []int    `json:"pieces,omitempty"`  // the pieces of the lead's plan the brief is for, by their numbers from 1
	Steered []string `json:"steered,omitempty"` // a person's messages to the sidekick during the task
	Report  string   `json:"report,omitempty"`  // set once the sidekick has reported
}

// Decision is one entry under the PR body's `## Decisions`.
type Decision struct {
	Question string `json:"question,omitempty"`
	Decision string `json:"decision"`
	Why      string `json:"why,omitempty"`
	By       string `json:"by"` // "person" or "lead"
}

// Who made a decision.
const (
	ByPerson = "person"
	ByLead   = "lead"
)

// Pending is a set of questions the run waits on.
type Pending struct {
	N         int               `json:"n"` // questions/<n>/
	Questions []status.Question `json:"questions"`
	// Auto holds, per question, the answer kingpin already took for it: in an
	// unattended run, the recommendation on every question marked cheap. A
	// person answers only the others.
	Auto []*Answer `json:"auto,omitempty"`
}

// Open reports which questions still need a person's answer.
func (p *Pending) Open() []int {
	var out []int
	for i := range p.Questions {
		if i >= len(p.Auto) || p.Auto[i] == nil {
			out = append(out, i)
		}
	}
	return out
}

// Answer is a person's answer to one question; empty takes the recommendation.
type Answer struct {
	Answer  string `json:"answer"`
	Default bool   `json:"default,omitempty"`
}

// State is run.json.
type State struct {
	ID string `json:"id"`
	// Code is the run's short name for people: four characters, unique among
	// the runs under the root (see NewCode). A run made before codes has none.
	Code    string    `json:"code,omitempty"`
	Kind    string    `json:"kind"`
	Created time.Time `json:"created"`
	Repo    string    `json:"repo"` // the primary checkout
	Slug    string    `json:"slug"` // owner/name on GitHub
	Base    string    `json:"base"` // the base branch
	Issue   *Issue    `json:"issue,omitempty"`
	// Title is the title of a review run of a branch: the first line of the
	// file that says what the branch is for, or the branch's name. It is
	// empty in every other run.
	Title    string `json:"title,omitempty"`
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
	PR       *PR    `json:"pr,omitempty"`
	// Publish is how the run publishes (Publish*). A run recorded before
	// kingpin recorded it has none, and is a pr run: see Publishes.
	Publish string `json:"publish,omitempty"`
	// PublishWhy says why kingpin chose Publish as it created the run, for
	// the banner of every loop that runs it.
	PublishWhy string `json:"publish_why,omitempty"`
	// BaseWhy says why kingpin chose Base as it created a local run, for
	// the Setup event; empty in other runs.
	BaseWhy string `json:"base_why,omitempty"`
	// Origin is origin's URL as configured when the run was created, with
	// its credentials removed.
	Origin     string            `json:"origin,omitempty"`
	Bindings   profile.Bindings  `json:"bindings"`
	Prompts    string            `json:"prompts"`
	Harnesses  map[string]string `json:"harnesses,omitempty"` // harness -> version
	Limits     profile.Limits    `json:"limits"`
	Unattended bool              `json:"unattended,omitempty"`

	Status string    `json:"status"`
	Reason string    `json:"reason,omitempty"` // why it stopped or ended
	Ended  time.Time `json:"ended_at,omitempty"`
	Ready  bool      `json:"ready,omitempty"` // it ended on a ready verdict
	// ResumeRounds, when the run stopped at --max-rounds, is the least
	// --max-rounds that lets a resume go on: one past the round whose review
	// stopped it. Under it, the resumed loop reads that review again and
	// stops at once. A loop clears it as it starts, and a cancel as it ends
	// the run.
	ResumeRounds int `json:"resume_rounds,omitempty"`

	// Where the loop is.
	Step       string             `json:"step"`
	Round      int                `json:"round"`
	CheckFixes int                `json:"check_fixes"` // check fixes in a row; with Limits.ReviewDuringChecks, also fixes of findings that had a failing check
	Tasks      int                `json:"tasks"`       // delegations so far
	Turns      int                `json:"turns"`       // turns started so far
	LeadInput  string             `json:"lead_input,omitempty"`
	LeadNote   string             `json:"lead_note,omitempty"` // what the lead's pending input is for
	Waiting    *Pending           `json:"waiting,omitempty"`
	Task       *Task              `json:"task,omitempty"`
	Turn       *Turn              `json:"turn,omitempty"`
	Plan       string             `json:"plan,omitempty"`
	Work       []status.Piece     `json:"work,omitempty"` // who does each piece of the plan, with a sidekick bound
	Done       *status.DoneStatus `json:"done,omitempty"`
	Pushed     string             `json:"pushed,omitempty"` // the last commit kingpin pushed; in a run with no remote, the last commit it published, with no push
	FixBase    string             `json:"fix_base,omitempty"`
	Reviewed   string             `json:"reviewed,omitempty"` // the commit the round's review read
	// The worktree's `git status --porcelain` when the round's review began:
	// the reviewer must leave it as it was.
	ReviewStatus string `json:"review_status,omitempty"`
	// EarlyReview: the round's review started while GitHub's checks on its
	// commit still ran (Limits.ReviewDuringChecks), so its verdict waits for
	// every one of them. It is cleared once that review is posted.
	EarlyReview   bool   `json:"early_review,omitempty"`
	RoundReviewed bool   `json:"round_reviewed,omitempty"` // the round's review comment is posted
	Verdict       string `json:"verdict,omitempty"`        // the verdict that comment gave
	// CleanAsked: the lead was given its one turn to commit what it left
	// uncommitted before a push.
	CleanAsked bool `json:"clean_asked,omitempty"`
	// LeadTakeover: a person worked with the lead in its own interface, so the
	// decisions in its next status are that conversation's: a person's.
	LeadTakeover bool              `json:"lead_takeover,omitempty"`
	Failing      []review.CheckRun `json:"failing,omitempty"`       // the checks a check fix is for
	LocalChecks  *LocalChecks      `json:"local_checks,omitempty"`  // the base branch's .kingpin.yaml as the last checks step read it
	CheckFixSeq  int               `json:"check_fix_seq,omitempty"` // check fixes in the whole run; names their comments
	// Rerun is the checks kingpin asked GitHub to run again on the pushed
	// commit, after a check fix that rejected their failures and pushed
	// nothing. While a check still shows the link recorded here, its new run
	// has not started, and the wait counts it as pending. It is nil when no
	// such request is outstanding.
	Rerun *Rerun `json:"rerun,omitempty"`
	// Rejected is what the lead rejected in the fix of a review's findings
	// that made no commit and stopped the run: each item, with the lead's
	// reason. A person can rule for the lead on its findings (kingpin resume
	// --dismiss, or :dismiss in the view). kingpin sets it at that stop, and
	// clears it when a later fix pushes a commit, when a later fix fixes one
	// of its items in the PR's description, or when a person dismisses
	// findings.
	Rejected *Rejected `json:"rejected,omitempty"`
	// Dismissal is the findings a person dismissed whose comment the review
	// step has yet to post. It is nil otherwise.
	Dismissal    *Dismissal `json:"dismissal,omitempty"`
	ClarifyTasks int        `json:"clarify_tasks,omitempty"` // delegations made before Implement began
	// OpenPieces are the pieces the plan gives the sidekick, by their numbers
	// from 1, that are neither briefed to a done report nor kept by the lead,
	// in the plan's order. In Implement, kingpin asks the lead for the first
	// one's brief, and the step does not end while one is left.
	OpenPieces []int `json:"open_pieces,omitempty"`
	// Picked are the findings, by their IDs, that a person picked from a
	// ready review for the lead to fix, though they do not block:
	// `kingpin resume --fix`, or :fix in the view. An ID names its round, so
	// they count only in the fix of that round and in the next review's
	// ledger; every review of the change since then is told of them too.
	Picked []string `json:"picked,omitempty"`
	// Request is what a person asked the lead to do as they reopened a run
	// that ended ready: the text typed after :fix, or --message with
	// `kingpin resume --fix`. The lead answers for it in its fix, as the
	// item "request", and every review of the change since then is told of
	// it. kingpin also records the request among Decisions, so a review of
	// the whole pull request, or one after a later reopen, reads it in the
	// PR's description.
	Request *Request `json:"request,omitempty"`
	// Conflict is the commit of the base branch that the PR conflicts with,
	// as kingpin fetched it from origin, while the fix that merges it in is
	// still to be pushed. The lead answers for it as the item "conflict".
	Conflict string `json:"conflict,omitempty"`
	// Reopened is the ready review that a person last reopened the run after:
	// its round, and the commit it read. Every review since covers the change
	// since that commit. A later reopen replaces it. It is nil in a run that
	// was never reopened, and in one last reopened by a kingpin that did not
	// record it.
	Reopened *review.Ready `json:"reopened,omitempty"`
	// Merged is the merge of the run's PR, once a person merged it with
	// :merge in the view after a ready verdict, or :merge found it merged.
	// The run has ended, and stays ended: nothing reopens it.
	Merged *Merge `json:"merged,omitempty"`

	Decisions []Decision               `json:"decisions,omitempty"`
	Queued    map[string][]string      `json:"queued,omitempty"` // role -> messages for its next prompt
	Usage     map[string]harness.Usage `json:"usage,omitempty"`  // role -> totals
}

// Request is what a person asked the lead to do after a ready verdict.
type Request struct {
	Round int    `json:"round"` // the round of the ready review
	Text  string `json:"text"`
}

// Rerun is a request to run failed checks again on the same commit.
type Rerun struct {
	Turn   int          `json:"turn"` // the check fix's turn, whose rejections asked for it
	Checks []RerunCheck `json:"checks"`
}

// RerunCheck is one check that kingpin runs again.
type RerunCheck struct {
	Name    string `json:"name"`
	Link    string `json:"link"`    // the failed run's link, which the check shows until its new run starts
	Run     int64  `json:"run"`     // the GitHub Actions workflow run's ID
	Attempt int    `json:"attempt"` // the workflow run's attempt before the request
}

// Rejected is what a fix that made no commit rejected.
type Rejected struct {
	Round int         `json:"round"` // the round whose review the fix was for
	Turn  int         `json:"turn"`  // the fix's turn
	Items []Rejection `json:"items"`
}

// Rejection is one item a fix rejected, with the lead's reason.
type Rejection struct {
	Item   string `json:"item"`
	Reason string `json:"reason"`
}

// Dismissal is a person's ruling for the lead on findings it rejected in a
// fix that made no commit.
type Dismissal struct {
	Round    int      `json:"round"`    // the round whose review the findings are in
	Turn     int      `json:"turn"`     // the fix's turn; it names the comment
	Findings []string `json:"findings"` // by their IDs
}

// Publishes is how the run publishes: Publish, or PublishPR for a run recorded before kingpin recorded it.
func (s *State) Publishes() string {
	if s.Publish == "" {
		return PublishPR
	}
	return s.Publish
}

// Local reports whether the run pushes nothing: its branch stays in the
// repository, with no remote.
func (s *State) Local() bool { return s.Publishes() == PublishLocal }

// NoPR reports whether the run opens no pull request.
func (s *State) NoPR() bool { return s.Publishes() != PublishPR }

// Headline is the run's title: the title of the lead's done in a ship run,
// or Title in a review run of a branch. It is "" before a ship run's done,
// and in a review run of a pull request, whose title is the PR's own.
func (s *State) Headline() string {
	if s.Done != nil && s.Done.Title != "" {
		return s.Done.Title
	}
	return s.Title
}

// Session is one role's harness session.
type Session struct {
	ID          string `json:"id"`
	Harness     string `json:"harness"`
	Established bool   `json:"established,omitempty"`
	// Round: the reviewer's session belongs to one round; each round's review
	// is a fresh session.
	Round int `json:"round,omitempty"`
	// CostUSD is what the session had cost when its last turn finished, by
	// its harness's account. The next turn's harness.Spec carries it back.
	CostUSD float64 `json:"cost_usd,omitempty"`
}

// Root is $KINGPIN_STATE_DIR, or $XDG_STATE_HOME/kingpin/runs, by default
// ~/.local/state/kingpin/runs.
func Root() string {
	if d := os.Getenv("KINGPIN_STATE_DIR"); d != "" {
		return d
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "kingpin", "runs")
}

// Dir is one run's directory.
type Dir struct {
	Path string
	ID   string

	evMu sync.Mutex
}

// Create makes a new run directory under root.
func Create(root, id string) (*Dir, error) {
	p := filepath.Join(root, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		return nil, fmt.Errorf("run %s: %w", id, err)
	}
	for _, sub := range []string{"turns", "rounds", "questions", "inbox"} {
		if err := os.Mkdir(filepath.Join(p, sub), 0o700); err != nil {
			return nil, err
		}
	}
	return &Dir{Path: p, ID: id}, nil
}

// Open opens an existing run directory.
func Open(root, id string) (*Dir, error) {
	p := filepath.Join(root, id)
	if _, err := os.Stat(filepath.Join(p, "run.json")); err != nil {
		return nil, fmt.Errorf("no run %s under %s", id, root)
	}
	return &Dir{Path: p, ID: id}, nil
}

// Find resolves a run's code, in any case, its ID, or a unique part of its
// ID, under root. A query that names more than one run, such as one run's
// code that is part of another run's ID, is an error that lists them, the
// newest first.
func Find(root, query string) (*Dir, error) {
	if query == "" {
		return nil, errors.New("no run named: pass --run or set $KINGPIN_RUN")
	}
	if d, err := Open(root, query); err == nil {
		return d, nil
	}
	runs, err := scan(root)
	if err != nil {
		return nil, err
	}
	var hits []entry
	for _, r := range slices.Backward(runs) {
		if (r.code != "" && strings.EqualFold(r.code, query)) || strings.Contains(r.id, query) {
			hits = append(hits, r)
		}
	}
	switch len(hits) {
	case 0:
		if id := retiredID(root, query); id != "" {
			return nil, fmt.Errorf("no run matches %q under %s: kingpin prune deleted %s, the run with that code", query, root, id)
		}
		return nil, fmt.Errorf("no run matches %q under %s", query, root)
	case 1:
		return Open(root, hits[0].id)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d runs match %q:", len(hits), query)
	for _, r := range hits {
		code := r.code
		if code == "" {
			code = "-"
		}
		fmt.Fprintf(&b, "\n  %-4s  %s", code, r.id)
	}
	return nil, errors.New(b.String())
}

// List returns the IDs of every run under root, oldest first.
func List(root string) ([]string, error) {
	runs, err := scan(root)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.id
	}
	return ids, nil
}

// entry is what List, Find and NewCode read of a run.
type entry struct {
	id      string
	code    string
	created time.Time
}

// scan reads every run under root, oldest first: by when it was created, and
// by ID among runs created at the same instant. A directory is a run when it
// holds run.json and its name does not start with a dot, which marks a run
// that Delete is removing. A run.json that does not parse gives no code and
// no time, so its run sorts first, and kingpin status shows the error.
func scan(root string) ([]entry, error) {
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []entry
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(root, e.Name(), "run.json")
		if _, err := os.Stat(path); err != nil {
			continue
		}
		r := entry{id: e.Name()}
		var s struct {
			Code    string    `json:"code"`
			Created time.Time `json:"created"`
		}
		if readJSON(path, &s) == nil {
			r.code, r.created = s.Code, s.Created
		}
		runs = append(runs, r)
	}
	slices.SortFunc(runs, func(a, b entry) int {
		if c := a.created.Compare(b.created); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return runs, nil
}

// File returns the path of a file in the run directory.
func (d *Dir) File(parts ...string) string {
	return filepath.Join(append([]string{d.Path}, parts...)...)
}

// WriteFile writes a file in the run directory atomically.
func (d *Dir) WriteFile(name string, data []byte) error {
	return writeAtomic(d.File(name), data)
}

// ReadFile reads a file in the run directory.
func (d *Dir) ReadFile(name string) ([]byte, error) {
	return os.ReadFile(d.File(name))
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(b, '\n'))
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Save writes run.json.
func (d *Dir) Save(s *State) error { return writeJSON(d.File("run.json"), s) }

// Load reads run.json.
func (d *Dir) Load() (*State, error) {
	var s State
	if err := readJSON(d.File("run.json"), &s); err != nil {
		return nil, fmt.Errorf("run %s: %w", d.ID, err)
	}
	return &s, nil
}

// Sessions reads sessions.json.
func (d *Dir) Sessions() (map[string]Session, error) {
	m := map[string]Session{}
	err := readJSON(d.File("sessions.json"), &m)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	return m, err
}

// SaveSessions writes sessions.json.
func (d *Dir) SaveSessions(m map[string]Session) error {
	return writeJSON(d.File("sessions.json"), m)
}

// Event appends one event to events.jsonl.
func (d *Dir) Event(e harness.Event) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	e.Run = d.ID
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	d.evMu.Lock()
	defer d.evMu.Unlock()
	f, err := os.OpenFile(d.File("events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// Events reads every event in events.jsonl.
func (d *Dir) Events() ([]harness.Event, error) {
	b, err := os.ReadFile(d.File("events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []harness.Event
	for _, l := range strings.Split(string(b), "\n") {
		var e harness.Event
		if json.Unmarshal([]byte(l), &e) == nil && e.Kind != "" {
			out = append(out, e)
		}
	}
	return out, nil
}

// TurnDir is turns/<n>.
func (d *Dir) TurnDir(n int) string { return d.File("turns", strconv.Itoa(n)) }

// RoundDir is rounds/<n>.
func (d *Dir) RoundDir(n int) string { return d.File("rounds", strconv.Itoa(n)) }

// CommentsDir is rounds/<n>/comments: the comments of round n of a run with no pull request.
func (d *Dir) CommentsDir(n int) string {
	return d.File("rounds", strconv.Itoa(n), "comments")
}

// QuestionsDir is questions/<n>.
func (d *Dir) QuestionsDir(n int) string { return d.File("questions", strconv.Itoa(n)) }

// WriteJSON writes a JSON file at a path inside the run directory.
func (d *Dir) WriteJSON(path string, v any) error { return writeJSON(path, v) }

// ReadJSON reads a JSON file at a path inside the run directory.
func (d *Dir) ReadJSON(path string, v any) error { return readJSON(path, v) }

// Message is what another kingpin process, or the foreground view or
// console, leaves in inbox/.
type Message struct {
	Kind      string    `json:"kind"`           // see the Msg constants
	To        string    `json:"to,omitempty"`   // steer and takeover: the role
	Text      string    `json:"text,omitempty"` // steer: the message
	Questions int       `json:"questions,omitempty"`
	Answers   []Answer  `json:"answers,omitempty"`
	Time      time.Time `json:"time"`
	File      string    `json:"-"`
}

// Message kinds. steer, answers and cancel come from any terminal; the
// others only from the foreground view or console, after a Ctrl-C.
const (
	MsgSteer     = "steer"     // a message for a role: stops its running turn, or waits for its next one
	MsgAnswers   = "answers"   // answers to the questions the run waits on
	MsgCancel    = "cancel"    // end the run
	MsgInterrupt = "interrupt" // Ctrl-C: stop the running turn and wait for what to do next
	MsgContinue  = "continue"  // after a Ctrl-C: continue the stopped turn with only the note
	MsgTakeover  = "takeover"  // hand the terminal to a role's session
)

// Post leaves a message in inbox/, renaming a finished file into place.
func (d *Dir) Post(m Message) error {
	if m.Time.IsZero() {
		m.Time = time.Now()
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%020d-%d.json", m.Time.UnixNano(), os.Getpid())
	return writeAtomic(d.File("inbox", name), b)
}

// Inbox returns the messages waiting in inbox/, oldest first. A file that does
// not parse is skipped and left for a person to look at.
func (d *Dir) Inbox() ([]Message, error) {
	ents, err := os.ReadDir(d.File("inbox"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Message
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var m Message
		if readJSON(d.File("inbox", e.Name()), &m) != nil {
			continue
		}
		m.File = e.Name()
		out = append(out, m)
	}
	return out, nil
}

// Consume removes a message from inbox/ once the loop has acted on it.
func (d *Dir) Consume(m Message) error {
	err := os.Remove(d.File("inbox", m.File))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
