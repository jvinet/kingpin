// Package review is the review contract, ported from an earlier Python driver
// whose docstring recorded the evidence for it: an
// open-ended review samples the diff (three independent reviews of one SHA
// returned must-fix counts of 2, 1 and 1, with 9 distinct findings, 7 of them
// seen by only one reviewer), so a round is a set of bounded passes with
// counts kingpin checks:
//
//   - a review before the first reopen covers the whole PR, never only the
//     commits since the last round; a review after a reopen covers the change
//     since the ready verdict, all of it, because the rest has had a review
//     that found it ready;
//   - each round's reviewer is a fresh session;
//   - a review covers every changed file, reports `claims checked` and
//     `code paths` counts, and lists every untested path as a finding or with
//     the reason it is not one; a review missing any of them is sent back
//     once, in the same session;
//   - a review lists every change in behavior it finds, each with where it is
//     stated (the issue, the PR's description, its Decisions or the code's
//     comments, and in a review that quotes a person's request, the
//     request) or as a finding, and a finding of one is never only a missing
//     test; a review with no such list is sent back once, as one with no list
//     of untested paths is;
//   - a ledger: each round re-checks the findings the previous round's fix
//     was for against the current code, not the lead's fix comment;
//   - severity follows consequence, and a merge gate, --block-on, defaults to
//     med;
//   - a fix makes the narrowest change and touches nothing else.
//
// The passes and the severity rules live here, not in a prompt set, so every
// pairing is held to the same bar. The lead gets them too, before it declares
// done.
package review

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/status"
)

// Severities lists the finding severities, highest first.
var Severities = []string{"high", "med", "low", "nit"}

func rank(sev string) int { return slices.Index(Severities, sev) }

// Blocks reports whether a finding of severity sev blocks a ready verdict
// under the gate blockOn.
func Blocks(sev, blockOn string) bool {
	r, g := rank(sev), rank(blockOn)
	return r >= 0 && g >= 0 && r <= g
}

// GateNames lists the severities that block under blockOn, for prompts.
func GateNames(blockOn string) string {
	g := rank(blockOn)
	if g < 0 {
		g = 1
	}
	names := Severities[:g+1]
	switch len(names) {
	case 1:
		return names[0]
	case 2:
		return names[0] + " or " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// Finding is one problem the reviewer found.
type Finding struct {
	ID          string `json:"id,omitempty"` // assigned by kingpin: R<round>-F<n>
	Severity    string `json:"severity"`
	Path        string `json:"path"`
	Line        int    `json:"line,omitempty"`
	What        string `json:"what"`
	Trigger     string `json:"trigger,omitempty"`
	Consequence string `json:"consequence,omitempty"`
	Evidence    string `json:"evidence,omitempty"`
	Previous    string `json:"previous,omitempty"` // the earlier finding this re-lists
	// MissingTest: the reviewer says the finding is only that no test fails when
	// a path is broken, in code that does what the issue, the PR's description
	// and the code's comments say. Such a finding is the finding of at least one
	// untested path.
	MissingTest bool `json:"missing_test,omitempty"`
	// Exempt: the full_reviews rule keeps the finding from blocking. kingpin
	// sets it as it records the review; Check clears what a reviewer gave.
	Exempt bool `json:"exempt,omitempty"`
	// Older is set in a review after a reopen when no line the finding names
	// was changed by the pull request's own commits since the ready commit.
	// Its values are OlderReviewed when every such line is in the ready
	// commit's history, and OlderBase when at least one came in with a merge
	// of the base branch. kingpin sets it as it records the review; Check
	// clears what a reviewer gave.
	Older string `json:"older,omitempty"`
	// ExemptReopen: the reopen rule keeps the finding from blocking. kingpin
	// sets it as it records the review; Check clears what a reviewer gave.
	ExemptReopen bool `json:"exempt_reopen,omitempty"`
	// Dismissed: a person ruled for the lead on the finding, which then does
	// not block. kingpin sets it; Check clears what a reviewer gave.
	Dismissed *Dismissal `json:"dismissed,omitempty"`
}

// Older values, recording where the lines a finding names come from when no
// line was changed since the ready review.
const (
	OlderReviewed = "reviewed"
	OlderBase     = "base"
)

// Dismissal is a person's ruling for the lead on a finding that the lead
// rejected in a fix that made no commit: the finding does not block.
// kingpin resume --dismiss, or :dismiss in the view, records it.
type Dismissal struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`       // the lead's reason for rejecting the finding
	Of     string    `json:"of,omitempty"` // in a review after a reopen, the dismissed finding this one re-lists
}

// Blocks reports whether the finding blocks a ready verdict under the gate
// blockOn: a finding at or above the gate does, unless the full_reviews rule
// or the reopen rule exempts it, or a person dismissed it.
func (f Finding) Blocks(blockOn string) bool {
	return !f.Exempt && !f.ExemptReopen && f.Dismissed == nil && Blocks(f.Severity, blockOn)
}

// Where is `path:line`.
func (f Finding) Where() string {
	if f.Line > 0 {
		return f.Path + ":" + strconv.Itoa(f.Line)
	}
	return f.Path
}

// Untested is a new or changed code path that no test fails on when the path
// is broken. The Paths pass lists every one: as a finding, by that finding's
// place in the review's list, or with the reviewer's reason it is not one.
//
// Until 2026-12-10 a review gave only their number, and nothing tied the
// number to the findings. Of 19 reviews across 12 runs on
// 2026-12-09 and 12-10, 11 counted untested paths, 34 in all. Four of those
// 11 raised no blocking finding, and their verdicts were ready: one counted
// 13 untested paths of 55 and raised one finding on a missing test, a low.
// Why the others were no finding was in the reviewer's notes, when it was
// anywhere, and the lead that fixed a round's findings never saw the rest.
type Untested struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	What string `json:"what"`
	// Finding is the place of its finding in Findings, from 1, and 0 when it
	// is no finding. The reviewer gives the place in its own list; Check sorts
	// the findings, and writes the place in the sorted list here.
	Finding int    `json:"finding,omitempty"`
	Why     string `json:"why,omitempty"`
}

// Where is `path:line`.
func (u Untested) Where() string { return Finding{Path: u.Path, Line: u.Line}.Where() }

// Behavior is one way the change makes the program behave differently, as the
// review's Behavior pass lists it: from the base branch, or, in a review of the
// change since a ready verdict, from the commit that review read. It is stated
// in one of the texts the change is checked against, or a finding.
type Behavior struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	// What is the input, and what it now gets.
	What string `json:"what"`
	// Stated is where the change is stated, one of StatedIn, or StatedRequest
	// in a review that quotes a person's request, and "" when the change is a
	// finding.
	Stated string `json:"stated,omitempty"`
	// Finding is the place of its finding in Findings, from 1, and 0 when the
	// change is stated. The reviewer gives the place in its own list; Check
	// sorts the findings, and writes the place in the sorted list here.
	Finding int `json:"finding,omitempty"`
}

// Where a change in behavior can be stated.
const (
	StatedIssue       = "issue"
	StatedDescription = "description"
	StatedDecisions   = "decisions"
	StatedComments    = "comments"
)

// StatedIn lists the places a change in behavior can be stated.
var StatedIn = []string{StatedIssue, StatedDescription, StatedDecisions, StatedComments}

// StatedRequest is where a change that a person's request asks for is
// stated: the request after a ready verdict, which a review since the reopen
// quotes. Check takes it only from a review that quotes it (Context.Request).
const StatedRequest = "request"

// Coverage is one changed file and the findings in it.
type Coverage struct {
	Path     string `json:"path"`
	Findings int    `json:"findings"`
}

// Ledger is the state of one of the findings the previous round's fix was
// for: a blocking one, or one a person picked after a ready verdict.
type Ledger struct {
	ID    string `json:"id"`
	State string `json:"state"` // fixed or still_open
}

// Ledger states.
const (
	StateFixed     = "fixed"
	StateStillOpen = "still_open"
)

// Ready is the ready verdict a person reopened the run after.
type Ready struct {
	Round  int    `json:"round"`  // the round of the review that gave it
	Commit string `json:"commit"` // the commit that review read
}

// Change is what a review after a reopen covers: the pull request's own
// commits since the ready commit, and the conflict resolution of each merge
// of the base branch since then. Additions and Deletions count the lines of
// both.
type Change struct {
	Ready
	Commits   int      `json:"commits"`          // the pull request's own commits since, merges not counted
	Merges    []string `json:"merges,omitempty"` // the merges of the base branch since, oldest first
	Additions int      `json:"additions"`
	Deletions int      `json:"deletions"`
}

// String gives the change's size: its commits, merges of the base branch and
// changed lines.
func (c Change) String() string {
	var who string
	switch {
	case c.Commits > 0 && len(c.Merges) > 0:
		who = commitCount(c.Commits) + " and " + mergeCount(len(c.Merges))
	case c.Commits > 0:
		who = commitCount(c.Commits)
	case len(c.Merges) > 0:
		who = mergeCount(len(c.Merges))
	default:
		who = "no commits"
	}
	total := c.Additions + c.Deletions
	lines := fmt.Sprintf("%d changed lines", total)
	if total == 1 {
		lines = "1 changed line"
	}
	return fmt.Sprintf("%s, %s (+%d/-%d)", who, lines, c.Additions, c.Deletions)
}

// empty reports whether no commit was made since the ready review: no commit
// of the branch's own and no merge of the base branch.
func (c Change) empty() bool { return c.Commits == 0 && len(c.Merges) == 0 }

func commitCount(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}

func mergeCount(n int) string {
	if n == 1 {
		return "1 merge of the base branch"
	}
	return fmt.Sprintf("%d merges of the base branch", n)
}

// Reviewed is the reviewer's status.
type Reviewed struct {
	Status        string     `json:"status"`
	Findings      []Finding  `json:"findings"`
	Coverage      []Coverage `json:"coverage"`
	ClaimsChecked *int       `json:"claims_checked"`
	ClaimsWrong   *int       `json:"claims_wrong"`
	CodePaths     *int       `json:"code_paths"`
	// Untested is nil in a review recorded before 2026-12-10, which gave a
	// count in its place.
	Untested []Untested `json:"untested_paths"`
	// Behaviors is nil in a review recorded before 2026-12-16, which had no
	// Behavior pass.
	Behaviors []Behavior `json:"changed_behaviors"`
	Previous  []Ledger   `json:"previous,omitempty"`
	// Commit is the commit the review read. kingpin records it with the review;
	// Check clears what a reviewer gave. "" in a review recorded before
	// 2026-12-16.
	Commit string `json:"commit,omitempty"`
	// Change is what a review after a reopen covers. It is nil when the review
	// covered the whole pull request. kingpin sets it, and Check clears what a
	// reviewer gave.
	Change *Change `json:"change,omitempty"`
	Notes  string  `json:"-"` // the reply's text: the reviewer's notes on its passes
}

// FindingOf returns the finding an untested path is, and false when it is
// none.
func (r *Reviewed) FindingOf(u Untested) (Finding, bool) {
	if u.Finding < 1 || u.Finding > len(r.Findings) {
		return Finding{}, false
	}
	return r.Findings[u.Finding-1], true
}

// NoFinding returns the untested paths the reviewer raised no finding on,
// each with its reason.
func (r *Reviewed) NoFinding() []Untested {
	var out []Untested
	for _, u := range r.Untested {
		if _, ok := r.FindingOf(u); !ok {
			out = append(out, u)
		}
	}
	return out
}

// Unstated returns the changes in behavior that are a finding: no text the
// change is checked against states them, or one denies them.
func (r *Reviewed) Unstated() []Behavior {
	var out []Behavior
	for _, b := range r.Behaviors {
		if b.Finding >= 1 && b.Finding <= len(r.Findings) {
			out = append(out, b)
		}
	}
	return out
}

// Tally counts findings by severity.
func (r *Reviewed) Tally() map[string]int {
	t := map[string]int{}
	for _, f := range r.Findings {
		t[f.Severity]++
	}
	return t
}

// Blocking returns the findings that block: those at or above the gate that
// neither the full_reviews rule nor the reopen rule exempts, and that no
// person dismissed.
func (r *Reviewed) Blocking(blockOn string) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Blocks(blockOn) {
			out = append(out, f)
		}
	}
	return out
}

// Exempt returns the findings at or above the gate that the full_reviews rule
// keeps from blocking. A finding below the gate is not in this list: it would
// not block anyway.
func (r *Reviewed) Exempt(blockOn string) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Exempt && Blocks(f.Severity, blockOn) {
			out = append(out, f)
		}
	}
	return out
}

// ExemptReopen returns the findings at or above the gate that the reopen rule
// keeps from blocking. A finding below the gate is not in this list: it would
// not block anyway.
func (r *Reviewed) ExemptReopen(blockOn string) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.ExemptReopen && Blocks(f.Severity, blockOn) {
			out = append(out, f)
		}
	}
	return out
}

// Dismissed returns the findings at or above the gate that a person
// dismissed. A finding below the gate is not in this list: it would not
// block anyway.
func (r *Reviewed) Dismissed(blockOn string) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Dismissed != nil && Blocks(f.Severity, blockOn) {
			out = append(out, f)
		}
	}
	return out
}

// OlderNote says where a finding's lines come from, with the ready review's
// round. It is "" when the review has no change or the finding names no older
// code.
func (r *Reviewed) OlderNote(f Finding) string {
	if r.Change == nil {
		return ""
	}
	switch f.Older {
	case OlderReviewed:
		return fmt.Sprintf("on code that round %d's review found ready", r.Change.Round)
	case OlderBase:
		return fmt.Sprintf("on code that round %d's review found ready or a merge of the base branch brought in", r.Change.Round)
	}
	return ""
}

// Context is what a review is checked against.
type Context struct {
	Round int
	// Files is every file the PR changes, or the files the change touches when
	// Change is true.
	Files    []string
	Previous []Finding // the findings the previous round's fix was for
	// Change is true when the review covers only a reopen's change.
	Change bool
	// Request reports whether the review's prompt quotes a person's request
	// after a ready verdict, so that a change the request asks for is stated
	// there.
	Request bool
	// NoPR: the run has no pull request, so its branch is named in place of
	// the pull request.
	NoPR bool
}

// Check validates a reviewer's reply. Problems reject it (the reviewer is
// asked once, in the same session, to correct it); warnings are only logged.
// Findings get their IDs here.
func Check(r status.Reply, c Context) (rev *Reviewed, problems, warnings []string) {
	rev = &Reviewed{Notes: r.Text}
	if r.Name != status.Reviewed {
		return rev, []string{fmt.Sprintf("the status is %q; a review ends with status \"reviewed\"", r.Name)}, nil
	}
	shape := r.Decode(rev)
	rev.Notes = r.Text
	rev.Commit = ""
	rev.Change = nil
	p := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	w := func(format string, a ...any) { warnings = append(warnings, fmt.Sprintf(format, a...)) }

	// The findings are listed by severity. An untested path names its finding
	// by the place the reviewer gave it, so now[i] is the place, after the
	// sort, of the finding the reviewer listed at i.
	order := make([]int, len(rev.Findings))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return rank(rev.Findings[a].Severity) - rank(rev.Findings[b].Severity) })
	listed, now := rev.Findings, make([]int, len(order))
	rev.Findings = make([]Finding, len(order))
	for to, from := range order {
		rev.Findings[to], now[from] = listed[from], to
	}
	for i := range rev.Findings {
		f := &rev.Findings[i]
		n := i + 1
		f.Severity = strings.ToLower(strings.TrimSpace(f.Severity))
		if f.Severity == "medium" {
			f.Severity = "med"
		}
		if rank(f.Severity) < 0 {
			p("findings[%d]: severity %q is not one of %v", n, f.Severity, Severities)
		}
		if strings.TrimSpace(f.Path) == "" {
			p("findings[%d]: no path", n)
		}
		if strings.TrimSpace(f.What) == "" {
			p(`findings[%d]: no "what": say in "what" what is wrong`, n)
		}
		if (f.Severity == "high" || f.Severity == "med") && (strings.TrimSpace(f.Trigger) == "" || strings.TrimSpace(f.Consequence) == "") {
			p("findings[%d] (%s): name the trigger and the consequence; drop a finding you cannot trigger", n, f.Severity)
		}
		f.ID = fmt.Sprintf("R%d-F%d", c.Round, n)
		f.Exempt = false
		f.Older = ""
		f.ExemptReopen = false
		f.Dismissed = nil
	}

	covered := map[string]int{}
	for _, cv := range rev.Coverage {
		covered[normPath(cv.Path)] = cv.Findings
	}
	var absent []string
	for _, f := range c.Files {
		if _, ok := covered[f]; !ok {
			absent = append(absent, f)
		}
	}
	if len(absent) > 0 {
		shown := absent
		if len(shown) > 10 {
			shown = shown[:10]
		}
		p("coverage omits %d of %d changed files: %s%s; review those files and add an entry for each",
			len(absent), len(c.Files), strings.Join(shown, ", "), map[bool]string{true: " ...", false: ""}[len(absent) > 10])
	}
	inPR := map[string]bool{}
	for _, f := range c.Files {
		inPR[f] = true
	}
	perPath := map[string]int{}
	for _, f := range rev.Findings {
		perPath[normPath(f.Path)]++
	}
	for path, n := range covered {
		if !inPR[path] {
			switch {
			case c.Change:
				w("coverage lists %s, which the change does not touch", path)
			case c.NoPR:
				w("coverage lists %s, which the branch does not change", path)
			default:
				w("coverage lists %s, which the PR does not change", path)
			}
		} else if n != perPath[path] {
			w("coverage says %d finding(s) in %s; the findings list has %d", n, path, perPath[path])
		}
	}
	if rev.ClaimsChecked == nil {
		p("no claims_checked count: the Claims pass was not reported")
	}
	if rev.CodePaths == nil {
		p("no code_paths count: the Paths pass was not reported")
	}
	if rev.Untested == nil {
		p("no untested_paths list: the Paths pass was not reported; list every untested path, and give [] when there is none")
	}
	for i := range rev.Untested {
		u, n := &rev.Untested[i], i+1
		if strings.TrimSpace(u.Path) == "" {
			p("untested_paths[%d]: no path", n)
		}
		if strings.TrimSpace(u.What) == "" {
			p(`untested_paths[%d]: no "what": name the code path in "what", such as "the branch for an empty list"`, n)
		}
		switch {
		case u.Finding >= 1 && u.Finding <= len(now):
			u.Finding = now[u.Finding-1] + 1
		case u.Finding != 0:
			p(`untested_paths[%d]: "finding" is %d, and findings has %d: give the finding's number in findings, counting from 1`, n, u.Finding, len(now))
		case strings.TrimSpace(u.Why) == "":
			p(`untested_paths[%d]: neither a finding nor a reason: give the number of its finding in findings, counting from 1, in "finding", or say in "why" why it is not a finding`, n)
		}
	}
	places := StatedIn
	if c.Request {
		places = append(slices.Clone(StatedIn), StatedRequest)
	}
	if rev.Behaviors == nil {
		p("no changed_behaviors list: the Behavior pass was not reported; list every change in behavior, and give [] when the change alters none")
	}
	for i := range rev.Behaviors {
		b, n := &rev.Behaviors[i], i+1
		if strings.TrimSpace(b.Path) == "" {
			p("changed_behaviors[%d]: no path", n)
		}
		if strings.TrimSpace(b.What) == "" {
			p(`changed_behaviors[%d]: no "what": say in "what" which input now gets a different result, and what it gets`, n)
		}
		b.Stated = strings.ToLower(strings.TrimSpace(b.Stated))
		switch {
		case b.Stated != "" && b.Finding != 0:
			p(`changed_behaviors[%d]: both "stated" and "finding": a change that a text states is no finding; give one of the two`, n)
		case b.Finding >= 1 && b.Finding <= len(now):
			b.Finding = now[b.Finding-1] + 1
		case b.Finding != 0:
			p(`changed_behaviors[%d]: "finding" is %d, and findings has %d: give the finding's number in findings, counting from 1`, n, b.Finding, len(now))
		case b.Stated == "":
			p(`changed_behaviors[%d]: neither "stated" nor "finding": give in "stated" where the change is stated, one of %s, or give the number of its finding in findings, counting from 1, in "finding"`, n, oneOf(places))
		case !slices.Contains(places, b.Stated):
			p(`changed_behaviors[%d]: "stated" is %q: give one of %s`, n, b.Stated, oneOf(places))
		}
	}
	for i, f := range rev.Findings {
		if !f.MissingTest {
			continue
		}
		n := i + 1
		listed := order[i] + 1
		named := false
		for _, u := range rev.Untested {
			if u.Finding == n {
				named = true
				break
			}
		}
		if !named {
			p(`findings[%d] (%s) has "missing_test" set, and no entry of untested_paths names it: give its untested path an entry with "finding": %d, or leave missing_test out`, listed, f.Where(), listed)
		}
		for k, b := range rev.Behaviors {
			if b.Stated == "" && b.Finding == n {
				p(`findings[%d] (%s) has "missing_test" set, and changed_behaviors[%d] names it: a change in behavior that no text states is not only a missing test; leave missing_test out`, listed, f.Where(), k+1)
			}
		}
	}
	if rev.ClaimsWrong == nil {
		w("claims_wrong is missing")
	}

	ledger := map[string]string{}
	for _, l := range rev.Previous {
		ledger[l.ID] = l.State
	}
	relisted := map[string]Finding{}
	for _, f := range rev.Findings {
		if f.Previous != "" {
			relisted[f.Previous] = f
		}
	}
	for _, prev := range c.Previous {
		state, ok := ledger[prev.ID]
		switch {
		case !ok:
			p("previous: no entry for %s, a finding the previous round's fix was for; check the current code and mark it fixed or still_open", prev.ID)
		case state == StateStillOpen:
			cur, ok := relisted[prev.ID]
			if !ok {
				p("%s is still open, so list it again as a current finding with \"previous\": %q", prev.ID, prev.ID)
			} else if cur.Severity != prev.Severity {
				p("%s is still open: list it again at its severity, %s, not %s", prev.ID, prev.Severity, cur.Severity)
			}
		case state != StateFixed:
			p("previous: %s has state %q; it must be fixed or still_open", prev.ID, state)
		}
	}
	return rev, shape.Problems(problems), warnings
}

var lineSuffix = regexp.MustCompile(`:\d+(-\d+)?$`)

// FilePath reads `path:12`, `./path` or a path in backticks as the file it names.
func FilePath(p string) string { return normPath(p) }

// oneOf names words in quotes as a choice: `"a", "b" or "c"`.
func oneOf(words []string) string {
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = strconv.Quote(w)
	}
	return strings.Join(q[:len(q)-1], ", ") + " or " + q[len(q)-1]
}

// normPath reads `path:12` as the file it names.
func normPath(p string) string {
	p = strings.TrimSpace(strings.Trim(p, "`*_"))
	p = lineSuffix.ReplaceAllString(p, "")
	return strings.TrimPrefix(p, "./")
}

// Check results, as gh 2.106's `gh pr checks --json` buckets them.
const (
	BucketPass     = "pass"
	BucketFail     = "fail"
	BucketPending  = "pending"
	BucketSkipping = "skipping"
	BucketCancel   = "cancel"
)

// CheckRun is one check on a commit.
type CheckRun struct {
	Name   string      `json:"name"`
	Bucket string      `json:"bucket"`
	Link   string      `json:"link,omitempty"`
	Local  *LocalCheck `json:"local,omitempty"` // set for a check kingpin ran itself; nil for GitHub's
}

// LocalCheck is how one of kingpin's own checks, from the base branch's
// .kingpin.yaml, ended on a commit.
type LocalCheck struct {
	Name    string   `json:"name"` // the check's name as .kingpin.yaml writes it
	Command string   `json:"command"`
	Result  string   `json:"result"` // checkrun.Outcome.Result: "pass", "exit 2", "timed out after 20m0s", …
	Log     string   `json:"log"`    // the log's path, in the run directory
	Changes []string `json:"changes,omitempty"`
}

// Failed reports whether the check failed; kingpin counts a canceled check as
// a failure.
func (c CheckRun) Failed() bool { return c.Bucket == BucketFail || c.Bucket == BucketCancel }

// Pending reports whether the check has not finished.
func (c CheckRun) Pending() bool { return c.Bucket == BucketPending }

// Verdict is the round's outcome, computed by kingpin, never taken from the
// reviewer: ready when no finding blocks (Finding.Blocks, which applies the
// full_reviews rule, the reopen rule and a person's dismissal), every check on
// the reviewed commit has passed or been skipped, and the pull request merges
// cleanly into its base branch.
type Verdict struct {
	Ready    bool
	Blocking []Finding
	// Exempt is the findings at or above the gate that the full_reviews rule
	// kept from blocking.
	Exempt []Finding
	// ExemptReopen is the findings at or above the gate that the reopen rule
	// kept from blocking.
	ExemptReopen []Finding
	// Dismissed is the findings at or above the gate that a person dismissed.
	Dismissed []Finding
	Failing   []CheckRun
	Pending   []CheckRun
	// Conflict is the commit of the base branch that the pull request
	// conflicts with, or "".
	Conflict string
}

// WithConflict is the verdict on a pull request that conflicts with its base
// branch at commit base: not ready, whatever its findings and checks.
func (v Verdict) WithConflict(base string) Verdict {
	if base != "" {
		v.Conflict, v.Ready = base, false
	}
	return v
}

// Decide computes the verdict.
func Decide(rev *Reviewed, checks []CheckRun, blockOn string) Verdict {
	v := Verdict{
		Blocking:     rev.Blocking(blockOn),
		Exempt:       rev.Exempt(blockOn),
		ExemptReopen: rev.ExemptReopen(blockOn),
		Dismissed:    rev.Dismissed(blockOn),
	}
	for _, c := range checks {
		switch {
		case c.Failed():
			v.Failing = append(v.Failing, c)
		case c.Pending():
			v.Pending = append(v.Pending, c)
		}
	}
	v.Ready = len(v.Blocking) == 0 && len(v.Failing) == 0 && len(v.Pending) == 0
	return v
}

// Label is the verdict's last line, as ship_issue.py writes it.
func (v Verdict) Label() string {
	if v.Ready {
		return "ready-to-merge"
	}
	return "needs-work"
}
