// Package status reads the status that ends every worker's reply: one fenced
// JSON block, the last thing in the reply. The text before it is for whoever
// reads the reply next: a brief, a report, a plan. The status tells kingpin
// what happens next.
package status

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Status names.
const (
	// Lead.
	Questions = "questions"
	Delegate  = "delegate"
	Keep      = "keep"
	Ready     = "ready"
	Done      = "done"
	Fixed     = "fixed"
	// Sidekick (also Done).
	Blocked = "blocked"
	Failed  = "failed"
	// Reviewer.
	Reviewed = "reviewed"
)

// Reply is a reply split into its text and its status.
type Reply struct {
	Text string          // everything before the status block, trimmed
	Name string          // the status's "status" field
	Raw  json.RawMessage // the status block's JSON
}

var (
	closeFence = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})[ \t]*$")
	openFence  = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})[ \t]*([A-Za-z0-9_-]*)[ \t]*$")
)

// Parse splits a reply into its text and its status. The reply must end with a
// fenced block, optionally tagged json, holding a JSON object with a string
// "status" field.
func Parse(reply string) (Reply, error) {
	lines := strings.Split(strings.TrimRight(reply, " \t\r\n"), "\n")
	last := len(lines) - 1
	m := closeFence.FindStringSubmatch(strings.TrimRight(lines[last], "\r"))
	if last < 1 || m == nil {
		return Reply{}, errors.New("the reply does not end with a fenced JSON status block (```json ... ```): the block must be the last thing in the reply")
	}
	fence := m[1]
	open := -1
	for i := last - 1; i >= 0; i-- {
		om := openFence.FindStringSubmatch(strings.TrimRight(lines[i], "\r"))
		if len(om) > 1 && om[1] != "" && om[1][0] == fence[0] && len(om[1]) <= len(fence) {
			open = i
			break
		}
	}
	if open < 0 {
		return Reply{}, errors.New("the reply's last line closes a fence that nothing opens")
	}
	body := strings.Join(lines[open+1:last], "\n")
	var head struct {
		Status *string `json:"status"`
	}
	if err := json.Unmarshal([]byte(body), &head); err != nil {
		return Reply{}, fmt.Errorf("the status block is not a JSON object: %v", err)
	}
	if head.Status == nil || *head.Status == "" {
		return Reply{}, errors.New(`the status block has no "status" field`)
	}
	return Reply{
		Text: strings.TrimSpace(strings.Join(lines[:open], "\n")),
		Name: *head.Status,
		Raw:  json.RawMessage(body),
	}, nil
}

// Question is one question for a person. Each gives the options, the lead's
// recommendation, and whether a wrong guess would be cheap or expensive to
// undo. kingpin shows the options under the letters A, B, C, … in their
// order (question.go). Recommended is the letter of the option the lead
// recommends, when it recommends one of them, and Recommendation then says
// why; for a question with no options, Recommendation is the answer the lead
// recommends.
type Question struct {
	Question       string   `json:"question"`
	Options        []string `json:"options,omitempty"`
	Recommended    string   `json:"recommended,omitempty"`
	Recommendation string   `json:"recommendation"`
	Cost           string   `json:"cost"`
	Why            string   `json:"why,omitempty"`
}

// Question costs.
const (
	Cheap     = "cheap"
	Expensive = "expensive"
)

// Decision is a choice the lead made, or the outcome of a person's answer.
type Decision struct {
	Decision string `json:"decision"`
	Why      string `json:"why,omitempty"`
}

// QuestionsStatus asks a person: the lead waits for the answers.
type QuestionsStatus struct {
	Status    string     `json:"status"`
	Questions []Question `json:"questions"`
}

// ReadyStatus ends Clarify: the reply's text is the plan. With a sidekick
// bound, Work says who does each piece of it.
type ReadyStatus struct {
	Status    string     `json:"status"`
	Work      []Piece    `json:"work,omitempty"`
	Decisions []Decision `json:"decisions,omitempty"`
}

// Piece is one piece of the lead's plan and who does it: the sidekick, on a
// brief, or the lead itself, which says why it keeps the piece.
type Piece struct {
	Piece string `json:"piece"`
	By    string `json:"by"`
	Why   string `json:"why,omitempty"`
}

// Who does a piece of the plan.
const (
	ByLead     = "lead"
	BySidekick = "sidekick"
)

// DelegateStatus hands the sidekick a brief: the reply's text. In Implement,
// Pieces names the pieces of the plan the brief covers, by their numbers from
// 1; without it, the brief is for the piece kingpin asked for.
type DelegateStatus struct {
	Status string `json:"status"`
	Pieces []int  `json:"pieces,omitempty"`
}

// KeepStatus answers kingpin's request, in Implement, for the brief of a piece
// the plan gives the sidekick: the lead does the piece itself after all, or
// finds it is not needed, and says why. Pieces names the pieces it keeps;
// without it, the lead keeps the piece kingpin asked for.
type KeepStatus struct {
	Status string `json:"status"`
	Pieces []int  `json:"pieces,omitempty"`
	Why    string `json:"why"`
}

// Requirement maps one requirement of the issue to the commits that meet it
// and the test that shows it, or to the reason it has no test.
type Requirement struct {
	Requirement string   `json:"requirement"`
	Commits     []string `json:"commits"`
	Test        string   `json:"test,omitempty"`
	NoTest      string   `json:"no_test,omitempty"`
}

// Untested is a new or changed code path that no test fails on when the path
// is broken, and the lead's reason for leaving it so.
type Untested struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	What string `json:"what"`
	Why  string `json:"why"`
}

// Where is `path:line`.
func (u Untested) Where() string {
	if u.Line > 0 {
		return u.Path + ":" + strconv.Itoa(u.Line)
	}
	return u.Path
}

// DoneStatus ends Implement. CodePaths and Untested are what the lead's own
// Paths pass found, which it does before it ends with done: the number of
// code paths the change adds or changes, and each one with no test that fails
// when it is broken. Both are nil in a run recorded before 2026-12-10.
type DoneStatus struct {
	Status       string        `json:"status"`
	Title        string        `json:"title"`
	Summary      string        `json:"summary"`
	Requirements []Requirement `json:"requirements"`
	CodePaths    *int          `json:"code_paths"`
	Untested     []Untested    `json:"untested_paths"`
	Decisions    []Decision    `json:"decisions,omitempty"`
}

// Fix maps one failing check or finding to the commit that fixes it, to the
// pull request's description, when the fix is the status's correction of it,
// or to the reason for rejecting it.
type Fix struct {
	Item        string `json:"item"`
	Commit      string `json:"commit,omitempty"`
	Description bool   `json:"description,omitempty"`
	Rejected    string `json:"rejected,omitempty"`
	Note        string `json:"note,omitempty"`
}

// FixedStatus ends a fix. Summary and Requirements correct the pull request's
// description, which the lead cannot edit: each takes the place of the one
// done gave. A fix sends them when a finding is about the description, or
// when the fix made the description untrue.
type FixedStatus struct {
	Status       string        `json:"status"`
	Fixes        []Fix         `json:"fixes"`
	Summary      string        `json:"summary,omitempty"`
	Requirements []Requirement `json:"requirements,omitempty"`
	Decisions    []Decision    `json:"decisions,omitempty"`
}

// Describes reports whether the status corrects the pull request's
// description.
func (s FixedStatus) Describes() bool {
	return strings.TrimSpace(s.Summary) != "" || len(s.Requirements) > 0
}

// Verification is something the sidekick checked, and how.
type Verification struct {
	What string `json:"what"`
	How  string `json:"how"`
}

// ReportStatus ends a sidekick turn: done, blocked or failed. The reply's text
// is the report.
type ReportStatus struct {
	Status   string         `json:"status"`
	Commits  []string       `json:"commits,omitempty"`
	Verified []Verification `json:"verified,omitempty"`
	Question string         `json:"question,omitempty"`
	Reason   string         `json:"reason,omitempty"`
}

// Commits checks a commit a status names: it returns the full SHA when the
// commit is on the run's branch, past its base.
type Commits func(ref string) (sha string, ok bool)

// CheckQuestions validates a questions status. A recommended letter is
// taken in either case, and with or without the parentheses or the period
// a person writes around one: "(b)" and "B." name option B.
func CheckQuestions(r Reply) (QuestionsStatus, []string) {
	var s QuestionsStatus
	shape := r.Decode(&s)
	var p []string
	if len(s.Questions) == 0 {
		p = append(p, "questions: the list is empty")
	}
	for i := range s.Questions {
		q, n := &s.Questions[i], i+1
		if strings.TrimSpace(q.Question) == "" {
			p = append(p, fmt.Sprintf("questions[%d]: no question", n))
		}
		if strings.TrimSpace(q.Recommendation) == "" {
			p = append(p, fmt.Sprintf("questions[%d]: no recommendation", n))
		}
		if q.Cost != Cheap && q.Cost != Expensive {
			p = append(p, fmt.Sprintf(`questions[%d]: cost must be "cheap" or "expensive": what a wrong guess would cost to undo`, n))
		}
		if len(q.Options) > maxOptions {
			p = append(p, fmt.Sprintf("questions[%d]: %d options; kingpin letters them A to Z, so give at most %d", n, len(q.Options), maxOptions))
		}
		q.Recommended = strings.ToUpper(strings.Trim(q.Recommended, " ().:"))
		switch {
		case q.Recommended == "":
		case len(q.Options) == 0:
			p = append(p, fmt.Sprintf(`questions[%d]: "recommended" names one of the options, and this question has none: put the answer you recommend in "recommendation"`, n))
		case q.recommended() < 0:
			p = append(p, fmt.Sprintf(`questions[%d]: "recommended" must be the letter of one of the options, %s, not %q; leave it out when you recommend none of them`, n, letters(len(q.Options)), q.Recommended))
		}
	}
	return s, shape.Problems(p)
}

// CheckReady validates a ready status: its text is the plan. With a sidekick
// bound, its work must say who does each piece of the plan, and why the lead
// keeps each piece it keeps. With none, the lead does all the work, and work
// is dropped.
func CheckReady(r Reply, sidekickBound bool) (ReadyStatus, []string) {
	var s ReadyStatus
	shape := r.Decode(&s)
	var p []string
	if r.Text == "" {
		p = append(p, "ready: the plan goes in the reply's text, before the status block, and it is empty")
	}
	if !sidekickBound {
		s.Work = nil
		return s, shape.Problems(append(p, checkDecisions(s.Decisions)...))
	}
	if len(s.Work) == 0 {
		p = append(p, `ready: "work" is missing or empty: list each piece of the plan and who does it, as {"piece": "...", "by": "sidekick"}, or {"piece": "...", "by": "lead", "why": "..."} for a piece you keep`)
	}
	for i := range s.Work {
		w, n := &s.Work[i], i+1
		w.By = strings.ToLower(strings.TrimSpace(w.By))
		if strings.TrimSpace(w.Piece) == "" {
			p = append(p, fmt.Sprintf("work[%d]: no piece", n))
		}
		switch w.By {
		case BySidekick:
		case ByLead:
			if strings.TrimSpace(w.Why) == "" {
				p = append(p, fmt.Sprintf(`work[%d]: you keep this piece, so say why in "why"`, n))
			}
		default:
			p = append(p, fmt.Sprintf(`work[%d]: "by" must be "lead" or "sidekick", not %q`, n, w.By))
		}
	}
	return s, shape.Problems(append(p, checkDecisions(s.Decisions)...))
}

// CheckDelegate validates a delegate status: its text is the brief. plan is
// the number of pieces in the lead's plan, in a step whose briefs can name
// them, and 0 in any other, where Pieces is dropped.
//
// A field kingpin does not read is a problem here, as in no other status: the
// sidekick gets the reply's text and nothing in the block, so what the lead
// put in such a field never reaches it. On 2026-12-09 a magellan run's lead,
// whose session had compacted its history, gave three briefs of 11 to 15 KB
// in a "brief" field. Each reply's text was the line or two before the block,
// and that was all the sidekick got.
func CheckDelegate(r Reply, sidekickBound bool, plan int) (DelegateStatus, []string) {
	var s DelegateStatus
	if !sidekickBound {
		return s, []string{"delegate: this run has no sidekick; do the work yourself"}
	}
	shape := r.Decode(&s)
	if plan == 0 {
		s.Pieces = nil
	}
	var p []string
	switch {
	case len(shape.Unread) > 0:
		p = append(p, "delegate: the sidekick gets your reply's text, before the status block, and nothing in the block: "+
			"write the whole brief in the reply's text, and end with `"+delegateBlock(s.Pieces, plan)+"`")
	case r.Text == "":
		p = append(p, "delegate: the brief goes in the reply's text, before the status block, and it is empty")
	}
	for _, n := range s.Pieces {
		if n < 1 || n > plan {
			p = append(p, fmt.Sprintf("pieces: your plan has no piece %d: number them from 1 to %d, in the plan's order", n, plan))
		}
	}
	s.Pieces = sorted(s.Pieces)
	return s, shape.Problems(p)
}

// delegateBlock is the status block of a delegate, as a correction shows it:
// with the pieces it names that the plan has, in order.
func delegateBlock(pieces []int, plan int) string {
	var in []string
	for _, n := range sorted(slices.Clone(pieces)) {
		if n >= 1 && n <= plan {
			in = append(in, strconv.Itoa(n))
		}
	}
	if len(in) == 0 {
		return `{"status": "delegate"}`
	}
	return `{"status": "delegate", "pieces": [` + strings.Join(in, ", ") + `]}`
}

// CheckKeep validates a keep status. open are the pieces kingpin waits on a
// brief for, by their numbers in the plan; a keep that names pieces must name
// some of these.
func CheckKeep(r Reply, open []int) (KeepStatus, []string) {
	var s KeepStatus
	shape := r.Decode(&s)
	var p []string
	if strings.TrimSpace(s.Why) == "" {
		p = append(p, `keep: say in "why" why you keep the piece: kingpin shows the reason to the person running the run`)
	}
	for _, n := range s.Pieces {
		if !slices.Contains(open, n) {
			p = append(p, fmt.Sprintf("pieces: kingpin waits on no brief for piece %d; it waits on %s", n, Numbers(open)))
		}
	}
	s.Pieces = sorted(s.Pieces)
	return s, shape.Problems(p)
}

// sorted returns the piece numbers in order, each once.
func sorted(pieces []int) []int {
	slices.Sort(pieces)
	return slices.Compact(pieces)
}

// Numbers names pieces by their numbers: "piece 2", "pieces 2 and 3".
func Numbers(pieces []int) string {
	switch len(pieces) {
	case 0:
		return "no piece"
	case 1:
		return fmt.Sprintf("piece %d", pieces[0])
	}
	ns := make([]string, len(pieces))
	for i, n := range pieces {
		ns[i] = strconv.Itoa(n)
	}
	return "pieces " + strings.Join(ns[:len(ns)-1], ", ") + " and " + ns[len(ns)-1]
}

// CheckDone validates a done status. Every commit it names must be on the
// branch, and every requirement must name a test or give a reason. kingpin
// cannot check that the map covers the issue: the reviewer does that.
//
// The status reports the lead's Paths pass: a count of the code paths, and a
// list of the untested ones, each with the lead's reason. kingpin checks that
// both are there, which shows that the pass ran, not how well. In the 12
// magellan runs of 2026-12-09 and 12-10, the lead's last reply in Implement
// said what the pass found only in prose, when it said it at all. The 5 leads
// that wrote that every code path had a test were ready in round 1. The 2
// that named untested paths and left them both needed a second round. Of the
// 5 that reported a few mutation checks and no pass over the paths, 3 needed
// one.
func CheckDone(r Reply, commits Commits) (DoneStatus, []string) {
	var s DoneStatus
	shape := r.Decode(&s)
	var p []string
	if strings.TrimSpace(s.Title) == "" {
		p = append(p, "done: no PR title")
	}
	if strings.TrimSpace(s.Summary) == "" {
		p = append(p, "done: no summary")
	}
	if len(s.Requirements) == 0 {
		p = append(p, "done: no requirements: map each requirement in the issue to its commits and test")
	}
	p = append(p, checkRequirements(s.Requirements, commits)...)
	if s.CodePaths == nil {
		p = append(p, `done: no "code_paths" count: do the Paths pass over the whole diff, and give the number of new or changed code paths`)
	}
	if s.Untested == nil {
		p = append(p, `done: no "untested_paths" list: list every code path with no test that fails when it is broken, each with why, and give [] when every path has such a test`)
	}
	for i, u := range s.Untested {
		n := i + 1
		if strings.TrimSpace(u.Path) == "" {
			p = append(p, fmt.Sprintf("untested_paths[%d]: no path", n))
		}
		if strings.TrimSpace(u.What) == "" {
			p = append(p, fmt.Sprintf(`untested_paths[%d]: no "what": name the code path in "what", such as "the branch for an empty list"`, n))
		}
		if strings.TrimSpace(u.Why) == "" {
			p = append(p, fmt.Sprintf(`untested_paths[%d]: no reason: say in "why" why this path has no test, or give it one first`, n))
		}
	}
	return s, shape.Problems(append(p, checkDecisions(s.Decisions)...))
}

// checkRequirements validates a requirement map, and writes each commit it
// names in full.
func checkRequirements(reqs []Requirement, commits Commits) []string {
	var p []string
	for i, req := range reqs {
		n := i + 1
		if strings.TrimSpace(req.Requirement) == "" {
			p = append(p, fmt.Sprintf("requirements[%d]: no requirement", n))
		}
		if strings.TrimSpace(req.Test) == "" && strings.TrimSpace(req.NoTest) == "" {
			p = append(p, fmt.Sprintf("requirements[%d]: name the test that shows it, or give the reason it has none in no_test", n))
		}
		for j, c := range req.Commits {
			full, ok := commits(c)
			if !ok {
				p = append(p, fmt.Sprintf("requirements[%d]: commit %q is not on this branch", n, c))
				continue
			}
			req.Commits[j] = full
		}
	}
	return p
}

// CheckFixed validates a fixed status: every item kingpin asked about has an
// entry, and every entry has a commit on the branch, a reason for rejecting
// it, or the description as the place of its fix, which the status then
// corrects. A requirement map it sends is held to what done's is.
func CheckFixed(r Reply, items []string, commits Commits) (FixedStatus, []string) {
	var s FixedStatus
	shape := r.Decode(&s)
	var p []string
	seen := map[string]bool{}
	for i := range s.Fixes {
		f := &s.Fixes[i]
		seen[f.Item] = true
		switch {
		case f.Commit == "" && !f.Description && strings.TrimSpace(f.Rejected) == "":
			p = append(p, fmt.Sprintf("fixes: %q has neither a commit nor a reason for rejecting it", f.Item))
		case f.Commit != "":
			full, ok := commits(f.Commit)
			if !ok {
				p = append(p, fmt.Sprintf("fixes: %q names commit %q, which is not on this branch", f.Item, f.Commit))
			} else {
				f.Commit = full
			}
		}
		if f.Description && !s.Describes() {
			p = append(p, fmt.Sprintf("fixes: %q is fixed in the description, and the status has neither the \"summary\" nor the \"requirements\" that correct it", f.Item))
		}
	}
	for _, it := range items {
		if !seen[it] {
			p = append(p, fmt.Sprintf("fixes: no entry for %q", it))
		}
	}
	p = append(p, checkRequirements(s.Requirements, commits)...)
	return s, shape.Problems(append(p, checkDecisions(s.Decisions)...))
}

// CheckReport validates a sidekick's status.
func CheckReport(r Reply) (ReportStatus, []string) {
	var s ReportStatus
	shape := r.Decode(&s)
	var p []string
	if s.Status == Blocked && strings.TrimSpace(s.Question) == "" {
		p = append(p, "blocked: no question")
	}
	if r.Text == "" {
		p = append(p, s.Status+": the report goes in the reply's text, before the status block, and it is empty")
	}
	return s, shape.Problems(p)
}

func checkDecisions(ds []Decision) []string {
	var p []string
	for i, d := range ds {
		if strings.TrimSpace(d.Decision) == "" {
			p = append(p, fmt.Sprintf("decisions[%d]: empty", i+1))
		}
	}
	return p
}
