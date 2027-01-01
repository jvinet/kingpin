package review

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/status"
)

func reply(t *testing.T, notes, js string) status.Reply {
	t.Helper()
	r, err := status.Parse(notes + "\n```json\n" + js + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const goodReview = `{"status":"reviewed",
 "findings":[
  {"severity":"low","path":"b.go","line":3,"what":"stale comment"},
  {"severity":"med","path":"a.go","line":10,"what":"nil map write","trigger":"empty input","consequence":"panic","evidence":"read a.go:10"}],
 "coverage":[{"path":"a.go","findings":1},{"path":"b.go","findings":1},{"path":"c.go","findings":0}],
 "claims_checked":4,"claims_wrong":0,"code_paths":3,
 "untested_paths":[
  {"path":"a.go","line":10,"what":"the branch for an empty input","finding":2},
  {"path":"c.go","line":7,"what":"the guard against a closed channel","why":"no caller closes it"}],
 "changed_behaviors":[
  {"path":"a.go","line":10,"what":"an empty input now panics","finding":2},
  {"path":"b.go","line":3,"what":"a blank line is now kept","stated":"description"},
  {"path":"c.go","line":7,"what":"a closed channel now ends the loop","stated":"comments"}]}`

const missingTestBullet = `- missing_test: set "missing_test": true on a finding that is only a missing
  test: the code does what the issue, the pull request's description and the
  code's own comments say it does, and the finding is that no test fails when
  the path is broken. Leave it out when the finding also names wrong behavior,
  or behavior one of those texts denies: a bug on an untested path is a bug. A
  finding with missing_test is the finding of at least one entry of
  untested_paths.
`

func TestCheckMissingTestNeedsItsUntestedPath(t *testing.T) {
	ctx := Context{Round: 1, Files: []string{"a.go"}}
	review := func(findings, untested string) string {
		return `{"status":"reviewed","findings":[` + findings + `],` +
			`"coverage":[{"path":"a.go","findings":2}],` +
			`"claims_checked":1,"claims_wrong":0,"code_paths":2,"untested_paths":` + untested + `,` +
			`"changed_behaviors":[]}`
	}
	const lowMed = `{"severity":"low","path":"a.go","what":"no test for the guard","missing_test":true},` +
		`{"severity":"med","path":"a.go","what":"nil map write","trigger":"empty input","consequence":"panic"}`

	// The untested entry names the low finding as listed, which sorts to place 2.
	rev, problems, warnings := Check(reply(t, "", review(lowMed, `[{"path":"a.go","what":"the guard","finding":1}]`)), ctx)
	if len(problems) != 0 || len(warnings) != 0 {
		t.Fatalf("problems %q, warnings %q", problems, warnings)
	}
	if len(rev.Findings) != 2 || rev.Findings[1].Severity != "low" || rev.Findings[1].ID != "R1-F2" || !rev.Findings[1].MissingTest {
		t.Fatalf("after the sort: %+v", rev.Findings)
	}

	// The problem names the low finding by the reviewer's own place, 1.
	wantLow := `findings[1] (a.go) has "missing_test" set, and no entry of untested_paths names it: give its untested path an entry with "finding": 1, or leave missing_test out`
	for _, untested := range []string{
		`[{"path":"a.go","what":"the nil map","finding":2}]`,
		`[]`,
	} {
		_, problems, _ := Check(reply(t, "", review(lowMed, untested)), ctx)
		if !slices.Equal(problems, []string{wantLow}) {
			t.Errorf("low/med, untested %s: problems %q, want %q", untested, problems, []string{wantLow})
		}
	}

	// Listed med first (a.go:5, missing_test), high second (a.go:9, a bug).
	// The reviewer's place 1 is the med finding, though it sorts to place 2.
	const medBug = `{"severity":"med","path":"a.go","line":5,"what":"no test for the guard","trigger":"an empty list","consequence":"a regression goes unseen","missing_test":true},` +
		`{"severity":"high","path":"a.go","line":9,"what":"nil map write","trigger":"empty input","consequence":"panic"}`
	wantMed := `findings[1] (a.go:5) has "missing_test" set, and no entry of untested_paths names it: give its untested path an entry with "finding": 1, or leave missing_test out`
	_, problems, _ = Check(reply(t, "", review(medBug, `[{"path":"a.go","line":9,"what":"the nil map","finding":2}]`)), ctx)
	if !slices.Equal(problems, []string{wantMed}) {
		t.Errorf("med/high, untested names the bug: problems %q, want %q", problems, []string{wantMed})
	}
	// Adding the entry naming the med finding as the reviewer listed it clears it.
	rev, problems, warnings = Check(reply(t, "", review(medBug, `[{"path":"a.go","line":9,"what":"the nil map","finding":2},{"path":"a.go","line":5,"what":"the guard","finding":1}]`)), ctx)
	if len(problems) != 0 || len(warnings) != 0 {
		t.Fatalf("med/high with both entries: problems %q, warnings %q", problems, warnings)
	}
	if len(rev.Findings) != 2 || rev.Findings[0].Severity != "high" || rev.Findings[1].Severity != "med" || !rev.Findings[1].MissingTest {
		t.Errorf("med/high after the sort: %+v", rev.Findings)
	}
}

func TestCheckClearsWhatKingpinRecords(t *testing.T) {
	js := `{"status":"reviewed","commit":"abc",
 "change":{"round":2,"commit":"def","commits":1,"additions":2,"deletions":3},
 "findings":[{"severity":"med","path":"a.go","what":"nil map write","trigger":"empty input","consequence":"panic","missing_test":true,"exempt":true,"older":"reviewed","exempt_reopen":true,"dismissed":{"at":"2026-12-17T10:00:00Z","reason":"x"}}],
 "coverage":[{"path":"a.go","findings":1}],
 "claims_checked":1,"claims_wrong":0,"code_paths":1,
 "untested_paths":[{"path":"a.go","what":"the nil map write","finding":1}],
 "changed_behaviors":[]}`
	rev, problems, _ := Check(reply(t, "", js), Context{Round: 1, Files: []string{"a.go"}})
	if len(problems) != 0 {
		t.Fatalf("problems %q", problems)
	}
	if rev.Commit != "" {
		t.Errorf("Commit = %q, want empty", rev.Commit)
	}
	if rev.Change != nil {
		t.Errorf("Change = %+v, want nil", rev.Change)
	}
	if len(rev.Findings) != 1 {
		t.Fatalf("findings: %+v", rev.Findings)
	}
	if rev.Findings[0].Exempt {
		t.Error("Check kept the reviewer's exempt flag")
	}
	if rev.Findings[0].Older != "" {
		t.Errorf("Check kept the reviewer's older field: %q", rev.Findings[0].Older)
	}
	if rev.Findings[0].ExemptReopen {
		t.Error("Check kept the reviewer's exempt_reopen flag")
	}
	if rev.Findings[0].Dismissed != nil {
		t.Error("Check kept the reviewer's dismissed field")
	}
	if !rev.Findings[0].MissingTest {
		t.Error("Check cleared missing_test")
	}
}

func TestExemptFindingsDoNotBlock(t *testing.T) {
	rev := &Reviewed{Findings: []Finding{
		{ID: "R3-F1", Severity: "med", Exempt: true},
		{ID: "R3-F2", Severity: "med"},
		{ID: "R3-F3", Severity: "low", Exempt: true},
	}}
	if rev.Findings[0].Blocks("med") {
		t.Error("an exempt med finding blocks at med")
	}
	if !rev.Findings[1].Blocks("med") {
		t.Error("a med finding does not block at med")
	}
	if got := rev.Blocking("med"); len(got) != 1 || got[0].ID != "R3-F2" {
		t.Errorf("Blocking(med) = %+v, want R3-F2", got)
	}
	if got := rev.Exempt("med"); len(got) != 1 || got[0].ID != "R3-F1" {
		t.Errorf("Exempt(med) = %+v, want R3-F1", got)
	}
	if got := rev.Exempt("low"); len(got) != 2 || got[0].ID != "R3-F1" || got[1].ID != "R3-F3" {
		t.Errorf("Exempt(low) = %+v, want R3-F1, R3-F3", got)
	}
	passing := []CheckRun{{Name: "ci", Bucket: BucketPass}}
	v := Decide(rev, passing, "med")
	if v.Ready || len(v.Blocking) != 1 || len(v.Exempt) != 1 {
		t.Errorf("Decide with a blocking finding: ready %v, blocking %+v, exempt %+v", v.Ready, v.Blocking, v.Exempt)
	}
	if len(v.Exempt) == 1 && v.Exempt[0].ID != "R3-F1" {
		t.Errorf("Decide's exempt: %+v, want R3-F1", v.Exempt)
	}
	rev.Findings = append(rev.Findings[:1], rev.Findings[2:]...)
	v = Decide(rev, passing, "med")
	if !v.Ready || len(v.Blocking) != 0 {
		t.Errorf("Decide with no blocking finding: ready %v, blocking %+v", v.Ready, v.Blocking)
	}
	if len(v.Exempt) != 1 || v.Exempt[0].ID != "R3-F1" {
		t.Errorf("Decide's exempt with no blocking finding: %+v, want R3-F1", v.Exempt)
	}
}

func TestRecordedFieldsRoundTrip(t *testing.T) {
	change := &Change{
		Ready:     Ready{Round: 2, Commit: "def456"},
		Commits:   1,
		Merges:    []string{"m1"},
		Additions: 4,
		Deletions: 2,
	}
	dismissedAt := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rev := &Reviewed{
		Commit: "abc123",
		Change: change,
		Findings: []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go", What: "x",
			MissingTest: true, Exempt: true, Older: OlderReviewed, ExemptReopen: true,
			Dismissed: &Dismissal{At: dismissedAt, Reason: "the map is made on line 2", Of: "R1-F2"}}},
		Behaviors: []Behavior{
			{Path: "a.go", Line: 3, What: "x", Stated: StatedIssue},
			{Path: "a.go", Line: 4, What: "y", Finding: 1},
		},
	}
	b, err := json.Marshal(rev)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"commit"`, `"missing_test"`, `"exempt"`, `"change"`, `"older"`, `"exempt_reopen"`, `"dismissed"`, `"changed_behaviors"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("JSON %s lacks %s", b, key)
		}
	}
	var got Reviewed
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Commit != rev.Commit || len(got.Findings) != 1 || !got.Findings[0].MissingTest ||
		!got.Findings[0].Exempt || !got.Findings[0].ExemptReopen || got.Findings[0].Older != OlderReviewed {
		t.Errorf("round trip gave %+v, want %+v", got, rev)
	}
	if d := got.Findings[0].Dismissed; d == nil || !d.At.Equal(dismissedAt) || d.Reason != "the map is made on line 2" || d.Of != "R1-F2" {
		t.Errorf("round trip gave dismissed %+v, want %+v", d, rev.Findings[0].Dismissed)
	}
	if !slices.Equal(got.Behaviors, rev.Behaviors) {
		t.Errorf("round trip gave behaviors %+v, want %+v", got.Behaviors, rev.Behaviors)
	}
	var old Reviewed
	if err := json.Unmarshal([]byte(`{"status":"reviewed","findings":[]}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Behaviors != nil {
		t.Errorf("an old review's behaviors are %+v, want nil", old.Behaviors)
	}
	if body := RenderReview(Input{Run: "r1", Round: 1, Rev: &old, Verdict: Decide(&old, nil, "med")}); !strings.Contains(body, "behaviors changed ?.\n") {
		t.Errorf("a review recorded with no changed_behaviors list:\n%s", body)
	}
	empty := &Reviewed{Behaviors: []Behavior{}}
	if body := RenderReview(Input{Run: "r1", Round: 1, Rev: empty, Verdict: Decide(empty, nil, "med")}); !strings.Contains(body, "behaviors changed 0 (not stated 0).\n") {
		t.Errorf("a review with no change in behavior:\n%s", body)
	}
	if !reflect.DeepEqual(got.Change, rev.Change) {
		t.Errorf("change round trip gave %+v, want %+v", got.Change, rev.Change)
	}

	bare := &Reviewed{Findings: []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go", What: "x"}}}
	bareJSON, err := json.Marshal(bare)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"change"`, `"older"`, `"exempt_reopen"`} {
		if strings.Contains(string(bareJSON), key) {
			t.Errorf("bare review JSON %s carries %s", bareJSON, key)
		}
	}

	cb, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(cb, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["round"] != float64(2) || fields["commit"] != "def456" {
		t.Errorf("change JSON %s has round=%v commit=%v at top level, want 2 and def456",
			cb, fields["round"], fields["commit"])
	}
	if _, ok := fields["Ready"]; ok {
		t.Errorf("change JSON %s nests Ready", cb)
	}
}

func TestUnstatedTakesOnlyAFindingInRange(t *testing.T) {
	rev := &Reviewed{
		Findings: []Finding{{ID: "R1-F1", Severity: "low", Path: "a.go", What: "x"}},
		Behaviors: []Behavior{
			{Path: "a.go", What: "in range", Finding: 1},
			{Path: "a.go", What: "above", Finding: 2},
			{Path: "a.go", What: "stated", Stated: StatedIssue},
			{Path: "a.go", What: "below", Finding: -1},
		},
	}
	got := rev.Unstated()
	if len(got) != 1 || got[0].What != "in range" {
		t.Errorf("Unstated() = %+v, want only the behavior in range", got)
	}
}

func TestPromptStatesTheMissingTestContract(t *testing.T) {
	for _, round := range []int{1, 3} {
		p := Prompt(PromptInput{Round: round, BlockOn: "med"})
		if !strings.Contains(p, missingTestBullet) {
			t.Errorf("round %d prompt lacks the missing_test bullet:\n%s", round, p)
		}
		if !strings.Contains(p, "only a finding ranked high or med\nblocks the merge.") {
			t.Errorf("round %d prompt lacks the gate sentence:\n%s", round, p)
		}
		for _, forbidden := range []string{"full_reviews", "full-reviews", "full review", "does not block"} {
			if strings.Contains(p, forbidden) {
				t.Errorf("round %d prompt mentions %q", round, forbidden)
			}
		}
	}
	for _, change := range []*Change{
		{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 1},
		{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Merges: []string{"1111111111111111111111111111111111111111"}},
	} {
		p := Prompt(PromptInput{
			PR: 7, URL: "u", Round: 3, Branch: "br", BaseSHA: "base", HeadSHA: "head1234567890",
			Issue: "issue", BlockOn: "med", Change: change,
			Picked:   []Finding{{ID: "R2-F1", Severity: "low", Path: "a.go", What: "x"}},
			Request:  "Keep the old flag as an alias.",
			Previous: []Finding{{ID: "R2-F2", Severity: "low", Path: "b.go", What: "y"}},
		})
		if !strings.Contains(p, missingTestBullet) {
			t.Errorf("change prompt lacks the missing_test bullet:\n%s", p)
		}
		if !strings.Contains(p, "only a finding ranked high or med\nblocks the merge.") {
			t.Errorf("change prompt lacks the gate sentence:\n%s", p)
		}
		for _, forbidden := range []string{"full_reviews", "full-reviews", "full review", "does not block"} {
			if strings.Contains(p, forbidden) {
				t.Errorf("change prompt mentions %q", forbidden)
			}
		}
	}
}

func TestFilePath(t *testing.T) {
	for in, want := range map[string]string{"./a.go:12": "a.go", "`b.go`": "b.go"} {
		if got := FilePath(in); got != want {
			t.Errorf("FilePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckGoodReview(t *testing.T) {
	rev, problems, warnings := Check(reply(t, "notes", goodReview), Context{Round: 2, Files: []string{"a.go", "b.go", "c.go"}})
	if len(problems) != 0 || len(warnings) != 0 {
		t.Fatalf("problems %v warnings %v", problems, warnings)
	}
	// Highest severity first, IDs by round and position.
	if rev.Findings[0].Severity != "med" || rev.Findings[0].ID != "R2-F1" || rev.Findings[1].ID != "R2-F2" {
		t.Fatalf("findings %+v", rev.Findings)
	}
	if rev.Notes != "notes" {
		t.Errorf("notes %q", rev.Notes)
	}
	if b := rev.Blocking("med"); len(b) != 1 || b[0].Path != "a.go" {
		t.Errorf("blocking at med: %+v", b)
	}
	if b := rev.Blocking("low"); len(b) != 2 {
		t.Errorf("blocking at low: %+v", b)
	}
	if b := rev.Blocking("high"); len(b) != 0 {
		t.Errorf("blocking at high: %+v", b)
	}
	// An untested path names its finding by the place the reviewer gave it.
	// The findings are sorted since, so the second it listed is now the first.
	if f, ok := rev.FindingOf(rev.Untested[0]); !ok || f.ID != "R2-F1" || rev.Untested[0].Finding != 1 {
		t.Errorf("the first untested path is finding %d (%+v, %v), want R2-F1", rev.Untested[0].Finding, f, ok)
	}
	if f, ok := rev.FindingOf(rev.Untested[1]); ok {
		t.Errorf("the second untested path, which gives a reason, is finding %+v", f)
	}
	if rest := rev.NoFinding(); len(rest) != 1 || rest[0].Where() != "c.go:7" || rest[0].Why != "no caller closes it" {
		t.Errorf("the untested paths that are no finding: %+v", rest)
	}
	// The behavior that names the med finding, the second the reviewer listed,
	// now names the first.
	if rev.Findings[0].ID != "R2-F1" || rev.Behaviors[0].Finding != 1 {
		t.Errorf("the first behavior is finding %d, and the first finding is %s", rev.Behaviors[0].Finding, rev.Findings[0].ID)
	}
}

// An untested path is a finding or gives a reason, and a review whose list
// says neither, or says nothing of the paths at all, is sent back.
func TestCheckTheUntestedPaths(t *testing.T) {
	ctx := Context{Round: 1, Files: []string{"a.go"}}
	review := func(findings, untested string) string {
		n := "0"
		if findings != "" {
			n = "1"
		}
		return `{"status":"reviewed","findings":[` + findings + `],"coverage":[{"path":"a.go","findings":` + n + `}],"claims_checked":1,"claims_wrong":0,"code_paths":2` + untested + `,"changed_behaviors":[]}`
	}
	const low = `{"severity":"low","path":"a.go","what":"x"}`
	const noWhat = `untested_paths[1]: no "what": name the code path in "what", such as "the branch for an empty list"`
	for _, c := range []struct {
		name, findings, untested string
		want                     []string
	}{
		{name: "no path is untested", untested: `,"untested_paths":[]`},
		{name: "a finding", findings: low, untested: `,"untested_paths":[{"path":"a.go","line":3,"what":"the else branch","finding":1}]`},
		{name: "a reason", untested: `,"untested_paths":[{"path":"a.go","what":"the else branch","why":"no input reaches it"}]`},
		{name: "no list",
			want: []string{"no untested_paths list: the Paths pass was not reported; list every untested path, and give [] when there is none"}},
		{name: "a null list", untested: `,"untested_paths":null`,
			want: []string{"no untested_paths list: the Paths pass was not reported; list every untested path, and give [] when there is none"}},
		{name: "neither a finding nor a reason", untested: `,"untested_paths":[{"path":"a.go","what":"the else branch","why":" "}]`,
			want: []string{`untested_paths[1]: neither a finding nor a reason: give the number of its finding in findings, counting from 1, in "finding", or say in "why" why it is not a finding`}},
		{name: "a finding the review does not have", findings: low, untested: `,"untested_paths":[{"path":"a.go","what":"the else branch","finding":2}]`,
			want: []string{`untested_paths[1]: "finding" is 2, and findings has 1: give the finding's number in findings, counting from 1`}},
		{name: "a finding counted from below 1", findings: low, untested: `,"untested_paths":[{"path":"a.go","what":"the else branch","finding":-1,"why":"y"}]`,
			want: []string{`untested_paths[1]: "finding" is -1, and findings has 1: give the finding's number in findings, counting from 1`}},
		{name: "no path and no description", untested: `,"untested_paths":[{"why":"y"}]`,
			want: []string{"untested_paths[1]: no path", noWhat}},
		// Run HX3N, 2026-12-15: a reviewer told only "no description of the
		// code path" guessed "description", and the run stopped on the
		// second rejection. The first message names the field.
		{name: "the code path in a field kingpin does not read", untested: `,"untested_paths":[{"path":"a.go","description":"the else branch","why":"y"}]`,
			want: []string{noWhat, `untested_paths[1]: kingpin does not read "description"; it reads "path", "line", "what", "finding" and "why"`}},
	} {
		rev, problems, warnings := Check(reply(t, "", review(c.findings, c.untested)), ctx)
		if !slices.Equal(problems, c.want) || len(warnings) != 0 {
			t.Errorf("%s: problems\n%q, want\n%q; warnings %q", c.name, problems, c.want, warnings)
		}
		// The review's last finding is one a path can name.
		if c.name == "a finding" {
			if f, ok := rev.FindingOf(rev.Untested[0]); !ok || f.ID != "R1-F1" || len(rev.NoFinding()) != 0 {
				t.Errorf("%s: the path's finding is %+v (%v), and %d paths have none", c.name, f, ok, len(rev.NoFinding()))
			}
		}
	}
}

func TestCheckTheChangedBehaviors(t *testing.T) {
	ctx := Context{Round: 1, Files: []string{"a.go"}}
	review := func(findings, behaviors string) string {
		n := "0"
		if findings != "" {
			n = "1"
		}
		return `{"status":"reviewed","findings":[` + findings + `],"coverage":[{"path":"a.go","findings":` + n + `}],"claims_checked":1,"claims_wrong":0,"code_paths":2,"untested_paths":[]` + behaviors + `}`
	}
	const low = `{"severity":"low","path":"a.go","what":"x"}`
	const noList = `no changed_behaviors list: the Behavior pass was not reported; list every change in behavior, and give [] when the change alters none`
	const neither = `changed_behaviors[1]: neither "stated" nor "finding": give in "stated" where the change is stated, one of "issue", "description", "decisions" or "comments", or give the number of its finding in findings, counting from 1, in "finding"`
	const both = `changed_behaviors[1]: both "stated" and "finding": a change that a text states is no finding; give one of the two`
	for _, c := range []struct {
		name, findings, behaviors string
		want                      []string
		check                     func(*testing.T, *Reviewed)
	}{
		{name: "no change in behavior", behaviors: `,"changed_behaviors":[]`},
		{name: "stated in the issue", behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":"issue"}]`},
		{name: "stated in the description", behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":"description"}]`},
		{name: "stated in the decisions", behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":"decisions"}]`},
		{name: "stated with spaces and case", behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":" Comments "}]`,
			check: func(t *testing.T, rev *Reviewed) {
				if rev.Behaviors[0].Stated != "comments" {
					t.Errorf("stated %q, want comments", rev.Behaviors[0].Stated)
				}
			}},
		{name: "a finding", findings: low, behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","finding":1}]`,
			check: func(t *testing.T, rev *Reviewed) {
				if len(rev.Unstated()) != 1 {
					t.Errorf("Unstated() = %+v, want 1 entry", rev.Unstated())
				}
			}},
		{name: "no list", want: []string{noList}},
		{name: "a null list", behaviors: `,"changed_behaviors":null`, want: []string{noList}},
		{name: "neither stated nor a finding", behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x"}]`, want: []string{neither}},
		{name: "both stated and a finding", findings: low, behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":"issue","finding":1}]`, want: []string{both}},
		{name: "a finding the review does not have", findings: low, behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","finding":2}]`,
			want: []string{`changed_behaviors[1]: "finding" is 2, and findings has 1: give the finding's number in findings, counting from 1`}},
		{name: "a finding counted from below 1", findings: low, behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","finding":-1}]`,
			want: []string{`changed_behaviors[1]: "finding" is -1, and findings has 1: give the finding's number in findings, counting from 1`}},
		{name: "stated in an unknown place", behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":"pr"}]`,
			want: []string{`changed_behaviors[1]: "stated" is "pr": give one of "issue", "description", "decisions" or "comments"`}},
		{name: "no path", behaviors: `,"changed_behaviors":[{"what":"x","stated":"issue"}]`,
			want: []string{"changed_behaviors[1]: no path"}},
		{name: "no what", behaviors: `,"changed_behaviors":[{"path":"a.go","stated":"issue"}]`,
			want: []string{`changed_behaviors[1]: no "what": say in "what" which input now gets a different result, and what it gets`}},
	} {
		rev, problems, warnings := Check(reply(t, "", review(c.findings, c.behaviors)), ctx)
		if !slices.Equal(problems, c.want) || len(warnings) != 0 {
			t.Errorf("%s: problems\n%q, want\n%q; warnings %q", c.name, problems, c.want, warnings)
		}
		if c.check != nil {
			c.check(t, rev)
		}
	}
}

func TestCheckTakesARequestOnlyFromAReviewThatQuotesOne(t *testing.T) {
	review := func(behaviors string) string {
		return `{"status":"reviewed","findings":[],"coverage":[{"path":"a.go","findings":0}],"claims_checked":1,"claims_wrong":0,"code_paths":2,"untested_paths":[]` + behaviors + `}`
	}
	for _, c := range []struct {
		name      string
		request   bool
		behaviors string
		want      []string
	}{
		{
			name:      "request stated in a request",
			request:   true,
			behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":"request"}]`,
		},
		{
			name:      "request stated with no request",
			request:   false,
			behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":"request"}]`,
			want:      []string{`changed_behaviors[1]: "stated" is "request": give one of "issue", "description", "decisions" or "comments"`},
		},
		{
			name:      "unknown place with a request",
			request:   true,
			behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x","stated":"pr"}]`,
			want:      []string{`changed_behaviors[1]: "stated" is "pr": give one of "issue", "description", "decisions", "comments" or "request"`},
		},
		{
			name:      "neither with a request",
			request:   true,
			behaviors: `,"changed_behaviors":[{"path":"a.go","what":"x"}]`,
			want:      []string{`changed_behaviors[1]: neither "stated" nor "finding": give in "stated" where the change is stated, one of "issue", "description", "decisions", "comments" or "request", or give the number of its finding in findings, counting from 1, in "finding"`},
		},
	} {
		ctx := Context{Round: 3, Files: []string{"a.go"}, Request: c.request}
		_, problems, warnings := Check(reply(t, "", review(c.behaviors)), ctx)
		if !slices.Equal(problems, c.want) || len(warnings) != 0 {
			t.Errorf("%s: problems\n%q, want\n%q; warnings %q", c.name, problems, c.want, warnings)
		}
	}
}

func TestThePromptTakesARequestAsStated(t *testing.T) {
	p := flat(Prompt(PromptInput{Round: 3, BlockOn: "med", Request: "Make an empty name an error."}))
	const want = `A change the person's request above asks for is stated there: give "stated": "request".`
	if !strings.Contains(p, want) {
		t.Errorf("the prompt with a request lacks %q", want)
	}
	if ordinary := flat(Prompt(PromptInput{Round: 1, BlockOn: "med"})); strings.Contains(ordinary, want) || strings.Contains(ordinary, `"stated": "request"`) {
		t.Errorf("the prompt without a request offers request as a place:\n%s", ordinary)
	}
}

// A change in behavior that no text states is a finding in its own right, never
// only a missing test: naming it as both is sent back.
func TestCheckAChangeInBehaviorIsNotOnlyAMissingTest(t *testing.T) {
	ctx := Context{Round: 1, Files: []string{"a.go"}}
	review := func(behaviors string) string {
		return `{"status":"reviewed","findings":[` +
			`{"severity":"low","path":"a.go","line":5,"what":"no test for the guard","missing_test":true},` +
			`{"severity":"high","path":"a.go","line":9,"what":"nil map write","trigger":"empty input","consequence":"panic"}],` +
			`"coverage":[{"path":"a.go","findings":2}],` +
			`"claims_checked":1,"claims_wrong":0,"code_paths":2,` +
			`"untested_paths":[{"path":"a.go","line":5,"what":"the guard","finding":1}],` +
			`"changed_behaviors":` + behaviors + `}`
	}
	const want = `findings[1] (a.go:5) has "missing_test" set, and changed_behaviors[1] names it: a change in behavior that no text states is not only a missing test; leave missing_test out`
	_, problems, warnings := Check(reply(t, "", review(`[{"path":"a.go","line":5,"what":"x","finding":1}]`)), ctx)
	if !slices.Equal(problems, []string{want}) || len(warnings) != 0 {
		t.Errorf("a behavior that names the missing_test finding: problems\n%q, want\n%q; warnings %q", problems, []string{want}, warnings)
	}
	for _, c := range []struct{ name, behaviors string }{
		{name: "the change stated in the description", behaviors: `[{"path":"a.go","line":5,"what":"x","stated":"description"}]`},
		{name: "the behavior names the high finding", behaviors: `[{"path":"a.go","line":9,"what":"x","finding":2}]`},
	} {
		_, problems, warnings := Check(reply(t, "", review(c.behaviors)), ctx)
		if len(problems) != 0 || len(warnings) != 0 {
			t.Errorf("%s: problems %q, warnings %q", c.name, problems, warnings)
		}
	}
	// A behavior with both "stated" and "finding" keeps the reviewer's number:
	// Check does not remap it, so the missing_test check must not take it for a
	// behavior that names the finding at that sorted place.
	both := `[{"path":"a.go","line":5,"what":"x","stated":"description","finding":2}]`
	wantBoth := `changed_behaviors[1]: both "stated" and "finding": a change that a text states is no finding; give one of the two`
	_, problems, warnings = Check(reply(t, "", review(both)), ctx)
	if !slices.Equal(problems, []string{wantBoth}) || len(warnings) != 0 {
		t.Errorf("a behavior with both stated and a finding: problems\n%q, want\n%q; warnings %q", problems, []string{wantBoth}, warnings)
	}
}

func TestCheckKeepsEachBehaviorOnItsFinding(t *testing.T) {
	js := `{"status":"reviewed","findings":[` +
		`{"severity":"low","path":"a.go","line":3,"what":"stale comment"},` +
		`{"severity":"high","path":"a.go","line":10,"what":"nil map write","trigger":"empty input","consequence":"panic"}],` +
		`"coverage":[{"path":"a.go","findings":2}],` +
		`"claims_checked":1,"claims_wrong":0,"code_paths":2,` +
		`"untested_paths":[],` +
		`"changed_behaviors":[` +
		`{"path":"a.go","line":3,"what":"x","finding":1},` +
		`{"path":"a.go","line":10,"what":"y","finding":2}]}`
	rev, problems, warnings := Check(reply(t, "", js), Context{Round: 1, Files: []string{"a.go"}})
	if len(problems) != 0 || len(warnings) != 0 {
		t.Fatalf("problems %q, warnings %q", problems, warnings)
	}
	if got := rev.Findings[rev.Behaviors[0].Finding-1].What; got != "stale comment" {
		t.Errorf("the first behavior names finding %d, %q, want stale comment", rev.Behaviors[0].Finding, got)
	}
	if got := rev.Findings[rev.Behaviors[1].Finding-1].What; got != "nil map write" {
		t.Errorf("the second behavior names finding %d, %q, want nil map write", rev.Behaviors[1].Finding, got)
	}
	if rev.Behaviors[0].Finding != 2 {
		t.Errorf("the low finding's behavior is finding %d, want 2", rev.Behaviors[0].Finding)
	}
}

// A review with no count of the wrong claims is taken, with a warning.
func TestCheckWarnsOfAMissingCount(t *testing.T) {
	_, problems, warnings := Check(reply(t, "", `{"status":"reviewed","findings":[],"coverage":[{"path":"a.go","findings":0}],"claims_checked":1,"code_paths":1,"untested_paths":[],"changed_behaviors":[]}`),
		Context{Round: 1, Files: []string{"a.go"}})
	if len(problems) != 0 || !slices.Equal(warnings, []string{"claims_wrong is missing"}) {
		t.Errorf("problems %q, warnings %q", problems, warnings)
	}
}

func TestCheckRejects(t *testing.T) {
	files := []string{"a.go", "b.go"}
	cases := map[string]struct {
		js, want string
	}{
		"coverage omits": {`{"status":"reviewed","findings":[],"coverage":[{"path":"a.go","findings":0}],"claims_checked":1,"code_paths":1}`, "coverage omits 1 of 2 changed files: b.go"},
		"no claims":      {`{"status":"reviewed","findings":[],"coverage":[{"path":"a.go"},{"path":"b.go"}],"code_paths":1}`, "no claims_checked"},
		"no paths":       {`{"status":"reviewed","findings":[],"coverage":[{"path":"a.go"},{"path":"b.go"}],"claims_checked":1}`, "no code_paths"},
		"bad severity":   {`{"status":"reviewed","findings":[{"severity":"critical","path":"a.go","what":"x"}],"coverage":[{"path":"a.go"},{"path":"b.go"}],"claims_checked":1,"code_paths":1}`, `severity "critical"`},
		"no what":        {`{"status":"reviewed","findings":[{"severity":"low","path":"a.go","description":"x"}],"coverage":[{"path":"a.go"},{"path":"b.go"}],"claims_checked":1,"code_paths":1}`, `findings[1]: no "what": say in "what" what is wrong`},
		"no trigger":     {`{"status":"reviewed","findings":[{"severity":"high","path":"a.go","what":"x"}],"coverage":[{"path":"a.go"},{"path":"b.go"}],"claims_checked":1,"code_paths":1}`, "name the trigger"},
		"wrong status":   {`{"status":"done"}`, `a review ends with status "reviewed"`},
	}
	for name, c := range cases {
		_, problems, _ := Check(reply(t, "", c.js), Context{Round: 1, Files: files})
		if !strings.Contains(strings.Join(problems, "\n"), c.want) {
			t.Errorf("%s: problems %v lack %q", name, problems, c.want)
		}
	}
}

func TestLedger(t *testing.T) {
	prev := []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go"}, {ID: "R1-F2", Severity: "high", Path: "b.go"}}
	ctx := Context{Round: 2, Files: []string{"a.go"}, Previous: prev}
	base := `"coverage":[{"path":"a.go","findings":0}],"claims_checked":1,"code_paths":1,"untested_paths":[],"changed_behaviors":[]`

	_, problems, _ := Check(reply(t, "", `{"status":"reviewed","findings":[],`+base+`}`), ctx)
	if !strings.Contains(strings.Join(problems, "\n"), "no entry for R1-F1") {
		t.Errorf("a missing ledger entry was accepted: %v", problems)
	}
	_, problems, _ = Check(reply(t, "", `{"status":"reviewed","findings":[],`+base+
		`,"previous":[{"id":"R1-F1","state":"fixed"},{"id":"R1-F2","state":"still_open"}]}`), ctx)
	if !strings.Contains(strings.Join(problems, "\n"), `list it again as a current finding with "previous": "R1-F2"`) {
		t.Errorf("a still-open finding that is not re-listed was accepted: %v", problems)
	}
	_, problems, _ = Check(reply(t, "", `{"status":"reviewed","findings":[{"severity":"low","path":"b.go","what":"x","previous":"R1-F2"}],`+base+
		`,"previous":[{"id":"R1-F1","state":"fixed"},{"id":"R1-F2","state":"still_open"}]}`), ctx)
	if !strings.Contains(strings.Join(problems, "\n"), "at its severity, high, not low") {
		t.Errorf("a re-listed finding at a lower severity was accepted: %v", problems)
	}
	_, problems, _ = Check(reply(t, "", `{"status":"reviewed","findings":[{"severity":"high","path":"b.go","what":"x","trigger":"t","consequence":"c","previous":"R1-F2"}],`+base+
		`,"previous":[{"id":"R1-F1","state":"fixed"},{"id":"R1-F2","state":"still_open"}]}`), ctx)
	if len(problems) != 0 {
		t.Errorf("a valid ledger was rejected: %v", problems)
	}
}

func TestDecide(t *testing.T) {
	rev := &Reviewed{Findings: []Finding{{Severity: "low"}}}
	if v := Decide(rev, []CheckRun{{Name: "ci", Bucket: BucketPass}, {Name: "x", Bucket: BucketSkipping}}, "med"); !v.Ready {
		t.Fatalf("low finding, passing checks: %+v", v)
	}
	if v := Decide(rev, nil, "low"); v.Ready {
		t.Fatal("a low finding did not block at --block-on low")
	}
	if v := Decide(rev, []CheckRun{{Name: "ci", Bucket: BucketCancel}}, "med"); v.Ready || len(v.Failing) != 1 {
		t.Fatalf("a canceled check is a failure: %+v", v)
	}
	if v := Decide(rev, []CheckRun{{Name: "ci", Bucket: BucketPending}}, "med"); v.Ready || len(v.Pending) != 1 {
		t.Fatalf("a pending check holds the verdict: %+v", v)
	}
}

// No review reaches this, since kingpin exempts only a finding with no
// previous; it pins that the reason a finding does not block wins.
func TestRenderAnExemptFindingDoesNotNameItsPrevious(t *testing.T) {
	rev := &Reviewed{Findings: []Finding{{ID: "R3-F1", Severity: "med", Path: "a.go", Line: 10,
		What: "no test for the guard", MissingTest: true, Exempt: true, Previous: "R2-F1"}}}
	body := RenderReview(Input{Run: "r1", Round: 3, FullReviews: 2, BlockOn: "med", Rev: rev,
		Verdict: Decide(rev, nil, "med"), HeadSHA: "abcdef1234567890", Reviewer: "`rev`"})
	if !strings.Contains(body, "(R3-F1, does not block)") {
		t.Errorf("review comment lacks the exempt label:\n%s", body)
	}
	if strings.Contains(body, "was R2-F1") {
		t.Errorf("review comment names the previous finding:\n%s", body)
	}
}

func TestRenderExemptFindings(t *testing.T) {
	rev, problems, _ := Check(reply(t, "", `{"status":"reviewed",
 "findings":[
  {"severity":"med","path":"a.go","line":10,"what":"nil map write","trigger":"empty input","consequence":"panic","missing_test":true},
  {"severity":"low","path":"a.go","line":20,"what":"stale comment"}],
 "coverage":[{"path":"a.go","findings":2}],
 "claims_checked":1,"claims_wrong":0,"code_paths":2,
 "untested_paths":[{"path":"a.go","line":10,"what":"the branch for an empty input","finding":1}],
 "changed_behaviors":[]}`),
		Context{Round: 3, Files: []string{"a.go"}})
	if len(problems) != 0 {
		t.Fatalf("problems %q", problems)
	}
	rev.Findings[0].Exempt = true
	rev.Findings[1].Exempt = true
	passing := []CheckRun{{Name: "ci", Bucket: BucketPass}}
	v := Decide(rev, passing, "med")
	body := RenderReview(Input{Run: "r1", Round: 3, FullReviews: 2, BlockOn: "med", Rev: rev, Verdict: v,
		HeadSHA: "abcdef1234567890", Reviewer: "`rev`", Checks: passing})
	for _, want := range []string{
		"(R3-F1, does not block)",
		" Does not block: it is only a missing test, on code that round 2's review read, and round 3 is past --full-reviews 2.",
		"Verdict: **ready-to-merge**.\n1 finding(s) rank high or med and do not block: each is only a missing test, on code that round 2's review read, and round 3 is past --full-reviews 2.\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("review comment lacks %q:\n%s", want, body)
		}
	}
	var lowLine string
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, "R3-F2") {
			lowLine = line
		}
	}
	if lowLine == "" {
		t.Fatalf("no line for R3-F2:\n%s", body)
	}
	if !strings.Contains(lowLine, "(R3-F2)") {
		t.Errorf("the low finding's line lacks (R3-F2): %s", lowLine)
	}
	if strings.Contains(strings.ToLower(lowLine), "does not block") {
		t.Errorf("the exempt finding below the gate was annotated: %s", lowLine)
	}
}

func TestRenderReviewMarksDismissedFindings(t *testing.T) {
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rev := &Reviewed{Findings: []Finding{
		{ID: "R3-F1", Severity: "med", Path: "a.go", Line: 3, What: "relit",
			Previous:  "R1-F1",
			Dismissed: &Dismissal{At: at, Reason: "the map is made on line 2", Of: "R1-F1"}},
		{ID: "R3-F2", Severity: "med", Path: "b.go", Line: 5, What: "dismissed",
			Dismissed: &Dismissal{At: at, Reason: "not a bug"}},
		{ID: "R3-F3", Severity: "med", Path: "c.go", Line: 7, What: "blocks"},
	}}
	body := RenderReview(Input{Run: "r1", Round: 3, FullReviews: 2, BlockOn: "med", Rev: rev,
		Verdict: Decide(rev, nil, "med"), HeadSHA: "abcdef1234567890", Reviewer: "`rev`"})
	for _, want := range []string{
		"(R3-F1, does not block)",
		" Does not block: it re-lists R1-F1, which a person dismissed after the lead rejected it: the map is made on line 2.",
		"(R3-F2, does not block)",
		" Does not block: a person dismissed it after the lead rejected it: not a bug.",
		"2 finding(s) rank " + GateNames("med") + " and do not block: a person dismissed each, or the finding it re-lists, after the lead rejected it.\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("review comment lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "(R3-F3, does not block)") {
		t.Errorf("the plain blocking finding is labeled does not block:\n%s", body)
	}
}

// A dismissed finding below the gate is not marked as not blocking: it ranks
// below the gate anyway, as an exempt finding there is not marked.
func TestRenderReviewLeavesABelowGateDismissalUnmarked(t *testing.T) {
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rev := &Reviewed{Findings: []Finding{
		{ID: "R3-F1", Severity: "low", Path: "a.go", Line: 3, What: "dismissed low",
			Dismissed: &Dismissal{At: at, Reason: "not a bug"}},
	}}
	body := RenderReview(Input{Run: "r1", Round: 3, FullReviews: 2, BlockOn: "med", Rev: rev,
		Verdict: Decide(rev, nil, "med"), HeadSHA: "abcdef1234567890", Reviewer: "`rev`"})
	for _, unwanted := range []string{"(R3-F1, does not block)", "Does not block: a person dismissed", "a person dismissed each"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("review comment for a below-gate dismissal has %q:\n%s", unwanted, body)
		}
	}
	if !strings.Contains(body, "(R3-F1)") {
		t.Errorf("the below-gate dismissed finding has no plain ID:\n%s", body)
	}
}

func TestGateNames(t *testing.T) {
	for in, want := range map[string]string{"high": "high", "med": "high or med", "low": "high, med or low"} {
		if got := GateNames(in); got != want {
			t.Errorf("GateNames(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderAndMarker(t *testing.T) {
	rev, _, _ := Check(reply(t, "my notes", goodReview), Context{Round: 1, Files: []string{"a.go", "b.go", "c.go"}})
	v := Decide(rev, []CheckRun{{Name: "ci", Bucket: BucketPass}}, "med")
	body := RenderReview(Input{Run: "r1", Round: 1, Rev: rev, Verdict: v, HeadSHA: "abcdef1234567890",
		Reviewer: "`rev` (claude opus)", BlockOn: "med", Checks: []CheckRun{{Name: "ci", Bucket: BucketPass}}})
	for _, want := range []string{
		"<!-- kingpin run=r1 round=1 kind=review -->",
		"**[med]** `a.go:10` (R1-F1): nil map write Trigger: empty input",
		"| `c.go` | clean |",
		"### Untested paths\n\n- `a.go:10`: the branch for an empty input: R1-F1 [med]\n- `c.go:7`: the guard against a closed channel: not a finding: no caller closes it\n\n### Coverage",
		"Passes: claims checked 4 (wrong 0); code paths 3 (untested 2); behaviors changed 3 (not stated 1).\n",
		"Summary: high 0 · med 1 · low 1 · nit 0",
		"Verdict: **needs-work**: 1 finding(s) rank high or med",
		"my notes",
		"at `abcdef1234`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("review comment lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "do not block") || strings.Contains(body, "does not block") {
		t.Errorf("a review with no exempt finding mentions exemption:\n%s", body)
	}
	if !HasMarker(body, "r1", 1, KindReview) || HasMarker(body, "r1", 2, KindReview) || HasMarker(body, "r2", 1, KindReview) || HasMarker(body, "r1", 1, KindFix) {
		t.Error("HasMarker matches the wrong run, round or kind")
	}
	// A review with no untested path has no list of them, and one recorded
	// before reviews listed them has no count either.
	rev.Untested = []Untested{}
	if body := RenderReview(Input{Run: "r1", Round: 1, Rev: rev, Verdict: v}); strings.Contains(body, "Untested paths") || !strings.Contains(body, "code paths 3 (untested 0);") {
		t.Errorf("a review with no untested path:\n%s", body)
	}
	rev.Untested = nil
	if body := RenderReview(Input{Run: "r1", Round: 1, Rev: rev, Verdict: v}); strings.Contains(body, "Untested paths") || !strings.Contains(body, "code paths 3 (untested ?);") {
		t.Errorf("a review recorded with no list of untested paths:\n%s", body)
	}
}

func promptSectionToCheckout(t *testing.T, p string) string {
	t.Helper()
	start := strings.Index(p, "## What you review")
	if start < 0 {
		t.Fatalf("prompt lacks What you review:\n%s", p)
	}
	end := strings.Index(p[start:], "The pull request is checked out")
	if end < 0 {
		t.Fatalf("prompt lacks the checkout paragraph:\n%s", p)
	}
	return p[start : start+end]
}

// In a branch run the reviewer's prompt names the branch and the base, quotes
// the description, and names no pull request or gh, while a pr run's prompt
// keeps its wording.
func TestABranchReviewPromptNamesNoPR(t *testing.T) {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`(?i)pull\s+request`),
		regexp.MustCompile(`pull_request`),
		regexp.MustCompile(`\bPR\b`),
		regexp.MustCompile(`\bgh\s`),
	}
	variants := []struct {
		name string
		mod  func(*PromptInput)
	}{
		{"plain", func(in *PromptInput) {}},
		{"previous", func(in *PromptInput) {
			in.Previous = []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 3, What: "x"}}
		}},
		{"request", func(in *PromptInput) { in.Request = "Keep the old flag as an alias." }},
		{"change commits", func(in *PromptInput) {
			in.Change = &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 2}
		}},
		{"empty change", func(in *PromptInput) {
			in.Change = &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}}
		}},
		{"guide", func(in *PromptInput) { in.Guide = "Always check X.\n" }},
	}
	base := func(noPR bool) PromptInput {
		in := PromptInput{
			Round: 1, Branch: "kingpin/1-x", BaseSHA: "origin/main", HeadSHA: "head1234567890",
			Issue: "the issue", BlockOn: "med",
			Files: []File{{Path: "a.go", Additions: 1, Deletions: 0}},
		}
		if noPR {
			in.NoPR, in.Base, in.Title = true, "main", "feat: x"
			in.Description = "Makes X.\n\n## Requirements"
		} else {
			in.PR, in.URL = 7, "https://github.com/o/r/pull/7"
		}
		return in
	}
	for _, v := range variants {
		t.Run("branch "+v.name, func(t *testing.T) {
			in := base(true)
			v.mod(&in)
			p := Prompt(in)
			for _, want := range []string{"## The description", "Title: feat: x", "> Makes X.", "Do not push or post anything:\nkingpin records your review."} {
				if !strings.Contains(p, want) {
					t.Errorf("branch prompt lacks %q:\n%s", want, p)
				}
			}
			if files, desc := strings.Index(p, "- a.go (+1/-0)"), strings.Index(p, "\n## The description\n"); files < 0 || desc < 0 || desc < files {
				t.Errorf("the description section is at %d, the file list at %d", desc, files)
			}
			for _, re := range patterns {
				if got := re.FindString(p); got != "" {
					t.Errorf("branch prompt matches %s: %q\n%s", re, got, p)
				}
			}
		})
		t.Run("pr "+v.name, func(t *testing.T) {
			in := base(false)
			v.mod(&in)
			p := Prompt(in)
			for _, want := range []string{"gh pr view", "pull request\n#7", "Do not post anything to GitHub:\nkingpin posts your review."} {
				if !strings.Contains(p, want) {
					t.Errorf("pr prompt lacks %q:\n%s", want, p)
				}
			}
		})
	}

	since := &Ready{Round: 2, Commit: "abcdef1234567890"}
	for _, c := range []struct {
		name string
		text string
	}{
		{"LeadBar", LeadBar("origin/main", "med", false, true)},
		{"FixRules", FixRules("origin/main", since, "med", true)},
		{"PickedFixRules", PickedFixRules("origin/main", since, true)},
		{"Severity", Severity(true)},
	} {
		for _, re := range patterns {
			if got := re.FindString(c.text); got != "" {
				t.Errorf("%s (no PR) matches %s: %q\n%s", c.name, re, got, c.text)
			}
		}
	}
	if got := flat(LeadBar("origin/main", "med", false, false)); !strings.Contains(got, "PR body") || !strings.Contains(got, "pull request") {
		t.Error("LeadBar (pr) lost its PR wording")
	}
	if got := flat(FixRules("origin/main", since, "med", false)); !strings.Contains(got, "pull request") {
		t.Error("FixRules (pr) lost its pull request wording")
	}
	if got := flat(PickedFixRules("origin/main", since, false)); !strings.Contains(got, "pull request") {
		t.Error("PickedFixRules (pr) lost its pull request wording")
	}
	if got := Severity(false); !strings.Contains(got, "PR body") {
		t.Error("Severity (pr) lost its PR body wording")
	}
}

func TestPromptWithoutChangeCoversTheWholePullRequest(t *testing.T) {
	files := []File{{Path: "a.go", Additions: 3, Deletions: 1}, {Path: "b.go", Additions: 0, Deletions: 2}}
	for _, round := range []int{1, 2} {
		in := PromptInput{
			PR: 7, URL: "https://github.com/o/r/pull/7", Round: round, Branch: "br",
			BaseSHA: "base", HeadSHA: "head1234567890",
			Issue: "https://github.com/o/r/issues/1", Files: files, BlockOn: "med",
			Picked: []Finding{{ID: "R1-F9", Severity: "low", Path: "picked.go", What: "picked finding"}},
		}
		if round == 2 {
			in.Previous = []Finding{{ID: "R1-F1", Severity: "low", Path: "a.go", What: "x"}}
			in.Request = "Keep the old flag as an alias."
			in.Checks = []CheckRun{{Name: "ci", Bucket: BucketPass}}
		}
		p := Prompt(in)
		for _, want := range []string{
			"The ENTIRE pull request as it stands now, on every round",
			"Read the change with `git diff base...HEAD` and the files as they",
			"Walk the whole diff (git diff base...HEAD) file by file",
			"The pull request changes these",
			"Do not propose other\nchanges to code the diff does not touch.",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("round %d prompt lacks %q", round, want)
			}
		}
		for _, not := range []string{
			"--first-parent", "--remerge-diff", "reopened the run", "The change touches",
			"R1-F9", "picked finding",
		} {
			if strings.Contains(p, not) {
				t.Errorf("round %d prompt carries %q", round, not)
			}
		}
	}
}

func TestPromptWithChangeSection(t *testing.T) {
	in := PromptInput{
		PR: 7, URL: "https://github.com/o/r/pull/7", Round: 4, Branch: "br",
		BaseSHA: "base", HeadSHA: "head1234567890", Issue: "issue", BlockOn: "med",
		Change: &Change{
			Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 2,
			Merges: []string{"1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"},
		},
		Picked:  []Finding{{ID: "R2-F1", Severity: "low", Path: "a.go", Line: 5, What: "the error names the wrong flag"}},
		Request: "Keep the old flag as an alias.",
	}
	got := promptSectionToCheckout(t, Prompt(in))
	want := "## What you review\n\n" +
		"The change since round 2's review found this pull request ready to merge, and\n" +
		"all of it. That review read commit abcdef1234. The change is:\n\n" +
		"- the author's own commits on the branch since then:\n" +
		"  `git log --first-parent --no-merges -p abcdef1234567890..HEAD`\n" +
		"- the conflict resolution of each merge of the base branch since then. The rest\n" +
		"  of what a merge brings in is the base branch's code, which is not part of the\n" +
		"  pull request:\n" +
		"  - `git show --remerge-diff 1111111111111111111111111111111111111111`\n" +
		"  - `git show --remerge-diff 2222222222222222222222222222222222222222`\n\n" +
		"Fixes of failing checks, and of the findings of any review since, are part of\n" +
		"the change too.\n\n" +
		"The rest of the pull request had a review that found it ready. Read it only to\n" +
		"judge the change: what the change calls, what calls the change, and what the\n" +
		"change makes untrue.\n\n" +
		"A person reopened the run after that review. They picked these of its findings\n" +
		"for the author to fix:\n\n" +
		"- R2-F1 [low] `a.go:5`: the error names the wrong flag\n\n" +
		"They asked the author for this:\n\n" +
		"> Keep the old flag as an alias.\n\n" +
		"A change the request asks for is part of the pull request now, though the issue\n" +
		"does not ask for it: review it as you review the rest of the change.\n\n"
	if got != want {
		t.Errorf("What you review through before checkout =\n%s\nwant\n%s", got, want)
	}
}

func TestPromptWithChangePieces(t *testing.T) {
	ready := Ready{Round: 2, Commit: "abcdef1234567890"}
	m1 := strings.Repeat("1", 40)
	m2 := strings.Repeat("2", 40)
	base := PromptInput{
		PR: 7, URL: "u", Round: 4, Branch: "br", BaseSHA: "base", HeadSHA: "head1234567890",
		Issue: "issue", BlockOn: "med",
	}
	for _, tc := range []struct {
		name    string
		change  *Change
		picked  []Finding
		request string
		want    []string
		not     []string
	}{
		{
			name:   "commits only",
			change: &Change{Ready: ready, Commits: 2},
			want: []string{
				"the author's own commits on the branch since then:\n  `git log --first-parent --no-merges -p abcdef1234567890..HEAD`",
				"A person reopened the run after that review, to have the base branch merged in.",
			},
			not: []string{"the conflict resolution of each merge", "No commit was made since"},
		},
		{
			name:   "merges only",
			change: &Change{Ready: ready, Merges: []string{m1, m2}},
			want: []string{
				"the conflict resolution of each merge of the base branch since then",
				"  - `git show --remerge-diff " + m1 + "`\n  - `git show --remerge-diff " + m2 + "`",
				"A person reopened the run after that review, to have the base branch merged in.",
			},
			not: []string{"the author's own commits", "No commit was made since"},
		},
		{
			name:   "neither commits nor merges",
			change: &Change{Ready: ready},
			want: []string{
				"all of it. That review read commit abcdef1234.\n\nNo commit was made since: a fix changed only the pull request's description.\n\nFixes of failing checks",
				"A person reopened the run after that review, to have the base branch merged in.",
			},
			not: []string{"The change is:", "the author's own commits", "the conflict resolution of each merge"},
		},
		{
			name:   "picked only",
			change: &Change{Ready: ready, Commits: 1},
			picked: []Finding{{ID: "R2-F1", Severity: "low", Path: "a.go", Line: 5, What: "the error names the wrong flag"}},
			want: []string{
				"A person reopened the run after that review. They picked these of its findings\nfor the author to fix:\n\n- R2-F1 [low] `a.go:5`: the error names the wrong flag",
			},
			not: []string{"They asked the author for this", "A change the request asks for", "to have the base branch merged in"},
		},
		{
			name:    "request only",
			change:  &Change{Ready: ready, Commits: 1},
			request: "Keep the old flag as an alias.",
			want: []string{
				"A person reopened the run after that review. They asked the author for this:\n\n> Keep the old flag as an alias.\n\nA change the request asks for is part of the pull request now, though the issue\ndoes not ask for it: review it as you review the rest of the change.",
			},
			not: []string{"They picked these of its findings", "to have the base branch merged in"},
		},
		{
			name:   "neither picked nor request",
			change: &Change{Ready: ready, Commits: 1},
			want:   []string{"A person reopened the run after that review, to have the base branch merged in."},
			not:    []string{"They picked these of its findings", "They asked the author for this", "A change the request asks for"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			in.Change, in.Picked, in.Request = tc.change, tc.picked, tc.request
			section := promptSectionToCheckout(t, Prompt(in))
			for _, want := range tc.want {
				if !strings.Contains(section, want) {
					t.Errorf("section lacks %q:\n%s", want, section)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(section, not) {
					t.Errorf("section carries %q:\n%s", not, section)
				}
			}
		})
	}
}

// A branch run's reopened review prompt names the change, not a pull
// request, for a request alone, picks with a request, and a merge.
func TestBranchPromptWithChangePieces(t *testing.T) {
	ready := Ready{Round: 2, Commit: "abcdef1234567890"}
	base := PromptInput{
		NoPR: true, Branch: "kingpin/1-x", Base: "main", BaseSHA: "base", HeadSHA: "head1234567890",
		Issue: "issue", BlockOn: "med", Title: "feat: x", Description: "Makes X.",
	}
	m1 := strings.Repeat("1", 40)
	patterns := []*regexp.Regexp{regexp.MustCompile(`(?i)pull\s+request`), regexp.MustCompile(`\bPR\b`)}
	for _, c := range []struct {
		name    string
		change  *Change
		picked  []Finding
		request string
		want    []string
	}{
		{
			name:    "request alone",
			change:  &Change{Ready: ready, Commits: 1},
			request: "Keep the old flag as an alias.",
			want:    []string{"A change the request asks for is part of the change now, though the issue\n"},
		},
		{
			name:    "picks and a request",
			change:  &Change{Ready: ready, Commits: 1},
			picked:  []Finding{{ID: "R2-F1", Severity: "low", Path: "a.go", Line: 5, What: "the error names the wrong flag"}},
			request: "Keep the old flag as an alias.",
			want: []string{
				"A change the request asks for is part of the change now, though the issue\n" +
					"does not ask for it: review it as you review the rest of the change.",
			},
		},
		{
			name:   "a merge",
			change: &Change{Ready: ready, Merges: []string{m1}},
			want:   []string{"which is not part of the\n  change:"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := base
			in.Change, in.Picked, in.Request = c.change, c.picked, c.request
			p := Prompt(in)
			for _, want := range c.want {
				if !strings.Contains(p, want) {
					t.Errorf("prompt lacks %q:\n%s", want, p)
				}
			}
			for _, re := range patterns {
				if got := re.FindString(p); got != "" {
					t.Errorf("branch prompt matches %s: %q\n%s", re, got, p)
				}
			}
		})
	}
}

func TestPromptWithChangeFiles(t *testing.T) {
	in := PromptInput{
		PR: 7, URL: "u", Round: 3, Branch: "br", BaseSHA: "base", HeadSHA: "head1234567890",
		Issue: "issue", BlockOn: "med",
		Change: &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 1},
		Files:  []File{{Path: "a.go", Additions: 3, Deletions: 1}, {Path: "b.go", Additions: 0, Deletions: 2}},
	}
	p := Prompt(in)
	want := "The change touches these 2 files:\n\n- a.go (+3/-1)\n- b.go (+0/-2)\n"
	if !strings.Contains(p, want) {
		t.Errorf("change prompt lacks file list %q:\n%s", want, p)
	}
	if strings.Contains(p, "The pull request changes these") {
		t.Errorf("change prompt has the old file heading:\n%s", p)
	}
	in.Files = nil
	p = Prompt(in)
	if !strings.Contains(p, "The change touches these 0 files:\n\n- (none)\n") {
		t.Errorf("change prompt lacks - (none):\n%s", p)
	}
	if strings.Contains(p, "- (no files reported)") {
		t.Errorf("change prompt has the old empty file list:\n%s", p)
	}
}

func TestPromptWithAnEmptyChangeNamesNoCommand(t *testing.T) {
	ready := Ready{Round: 2, Commit: "abcdef1234567890"}
	base := PromptInput{
		PR: 7, URL: "u", Round: 4, Branch: "br", BaseSHA: "base", HeadSHA: "head1234567890",
		Issue: "issue", BlockOn: "med",
	}
	for _, tc := range []struct {
		name   string
		change *Change
		want   []string
		not    []string
	}{
		{
			name:   "empty",
			change: &Change{Ready: ready},
			want: []string{
				"2. **Hunks.** No commit was made since, so there is no hunk to walk.",
				"With no commit to read, read the PR's description with\n`gh pr view 7`, and the files as they are in the working directory.",
			},
			not: []string{"commands above"},
		},
		{
			name:   "commits only",
			change: &Change{Ready: ready, Commits: 1},
			want: []string{
				"Walk the whole change, with the commands above",
				"Read the change with the commands above",
			},
			not: []string{"no hunk to walk", "With no commit to read"},
		},
		{
			name:   "merges only",
			change: &Change{Ready: ready, Merges: []string{strings.Repeat("1", 40)}},
			want: []string{
				"Walk the whole change, with the commands above",
				"Read the change with the commands above",
			},
			not: []string{"no hunk to walk", "With no commit to read"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			in.Change = tc.change
			p := Prompt(in)
			for _, want := range tc.want {
				if !strings.Contains(p, want) {
					t.Errorf("prompt lacks %q:\n%s", want, p)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(p, not) {
					t.Errorf("prompt carries %q:\n%s", not, p)
				}
			}
		})
	}
}

func TestPromptWithChangePasses(t *testing.T) {
	in := PromptInput{
		PR: 7, URL: "u", Round: 4, Branch: "br", BaseSHA: "base", HeadSHA: "head1234567890",
		Issue: "issue", BlockOn: "med",
		Change: &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 1},
	}
	p := Prompt(in)
	want := `1. **Intent.** Read the issue, the PR description, and what the person reopened
   the run for, above. Decisions under
   "## Decisions" are choices a person made or accepted: work that follows one
   is not a departure from the issue.
2. **Hunks.** Walk the whole change, with the commands above, and read every
   hunk before you judge anything.
3. **Claims.** Enumerate every factual claim the change adds or changes in
   prose: comments, docstrings, docs, log and error messages, the PR
   description where a fix since then changed it (the fix's comment on the pull
   request says when it did),
   commit messages. Numbers, file and line citations, issue citations, names of
   columns, keys, flags and functions, described behavior. Check each one
   against the code and the repository. Count the claims you checked and the
   wrong ones.
4. **Paths.** List every code path the change adds or changes (function, branch,
   condition, error path) and name the test that fails when it is broken. A test that
   only runs the path does not count. A path with no such test is untested.
   Count the paths, and list the untested ones.`
	if !strings.Contains(p, want) {
		t.Errorf("change prompt lacks the four passes:\n%s", p)
	}
	if strings.Contains(p, "git diff base...HEAD") {
		t.Errorf("change prompt carries git diff base...HEAD:\n%s", p)
	}
}

func TestPromptWithChangeLedger(t *testing.T) {
	in := PromptInput{
		PR: 7, URL: "u", Round: 4, Branch: "br", BaseSHA: "base", HeadSHA: "head1234567890",
		Issue: "issue", BlockOn: "med",
		Change:   &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 1},
		Previous: []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 5, What: "the nil map\nwrite"}},
	}
	p := Prompt(in)
	want := "Count the behaviors you list, and those that no text states.\n" +
		"6. **Ledger.** The previous round's fix was for the findings below. Check each one\n" +
		"   against the CURRENT code, not against the author's fix comment, and mark it\n" +
		"   fixed or still_open. List a still-open finding again as a current finding,\n" +
		"   at the same severity, with \"previous\" set to its ID.\n\n" +
		"   - R1-F1 [med] `a.go:5`: the nil map write\n"
	if !strings.Contains(p, want) {
		t.Errorf("change prompt lacks the Ledger pass:\n%s", p)
	}
}

func TestPromptWithChangeWhereAFindingGoes(t *testing.T) {
	in := PromptInput{
		PR: 7, URL: "u", Round: 4, Branch: "br", BaseSHA: "base", HeadSHA: "head1234567890",
		Issue: "issue", BlockOn: "med",
		Change: &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 1},
	}
	p := Prompt(in)
	start := strings.Index(p, "Every finding must survive")
	if start < 0 {
		t.Fatalf("prompt lacks the findings paragraph:\n%s", p)
	}
	end := strings.Index(p[start:], "\n\nSeverity follows")
	if end < 0 {
		t.Fatalf("prompt lacks the severity rules:\n%s", p)
	}
	got := p[start : start+end]
	want := "Every finding must survive your own check against the real code: name the\n" +
		"concrete input or state that triggers it and the consequence. Drop anything\n" +
		"you cannot trigger. An empty list is a normal result: do not manufacture\n" +
		"findings. Put a finding at the line of the change that causes it. When the\n" +
		"change makes a line elsewhere wrong, such as a caller, name that line in\n" +
		"`what`. When deleted lines cause it, give the file, leave `line` out, and name\n" +
		"the deleted lines in `what`. Do not propose changes to code the change does\n" +
		"not touch."
	if got != want {
		t.Errorf("findings paragraph =\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(p, "Do not propose changes to code the diff does not touch.") {
		t.Errorf("change prompt has the old sentence on the diff:\n%s", p)
	}
}

func TestPromptWithChangeOmitsTodaysRequestParagraph(t *testing.T) {
	in := PromptInput{
		PR: 7, URL: "u", Round: 4, Branch: "br", BaseSHA: "base", HeadSHA: "head1234567890",
		Issue: "issue", BlockOn: "med",
		Change:  &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 1},
		Request: "Keep the old flag as an alias.",
	}
	p := Prompt(in)
	for _, old := range []string{
		"a person asked its author",
		"the fix since then is the author's answer",
	} {
		if strings.Contains(p, old) {
			t.Errorf("change prompt has today's request paragraph (%q):\n%s", old, p)
		}
	}
}

func TestPromptCarriesTheContract(t *testing.T) {
	p := Prompt(PromptInput{PR: 7, URL: "u", Round: 2, Branch: "b", BaseSHA: "base", HeadSHA: "head",
		Issue: "https://github.com/o/r/issues/1", Files: []File{{Path: "a.go", Additions: 3, Deletions: 1}},
		Previous: []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 4, What: "x"}}, BlockOn: "med"})
	for _, want := range []string{"round 2", "- a.go (+3/-1)", "git diff base...HEAD", "**Claims.**", "**Paths.**",
		"**Ledger.**", "R1-F1 [med] `a.go:4`", "high or med", `"previous": [{"id": "R1-F1"`, "Do not change anything", AngleBrackets,
		"name the test that fails when it is broken. A test that\n   only runs the path does not count.",
		`"what": "the branch for an empty list", "finding": 1},`,
		`"what": "the guard against a nil map", "why": "why it is not a finding"}`,
		"- untested_paths: one entry for EVERY untested path of the Paths pass; [] when\n  there is none.",
		"That its trigger is unlikely is not a reason.",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("reviewer prompt lacks %q", want)
		}
	}
	if strings.Contains(Prompt(PromptInput{Round: 1, BlockOn: "med"}), "Ledger") {
		t.Error("a first round has no ledger")
	}
}

// A missing test is the one finding whose fix is not the narrowest change:
// the rule sends the author over the whole diff, read against the run's
// base, and says what the pass is, for an author that never saw the passes.
// A test is also a fix that a finding below the gate can have.
func TestTheFixRulesTakeAMissingTestOverTheWholeDiff(t *testing.T) {
	rules := FixRules("origin/release", nil, "high", false)
	want := `  and do not act on other observations you make along the way.
- A missing test is the exception. When you accept a finding that a code path
  has no test, do the review's Paths pass again over the whole diff
  (git diff origin/release...HEAD): list every new or changed code path with the test that
  fails when it is broken, and give each path that has none a test, not only
  the paths the finding names. The next review does that pass from a fresh
  session, and a path it then finds untested is a new finding, at the rank of
  this one. A test for a path the pull request adds or changes never widens a
  fix.
- Findings ranked below high, and the findings listed as not blocking: fix them
  only when the fix is a text-only edit (a comment, docstring, doc or message)
  or a test. Leave the ones that would change behavior or structure alone:
  they are for a person to decide.
`
	if !strings.Contains(rules, want) {
		t.Errorf("the fix rules:\n%s", rules)
	}
	picked := PickedFixRules("origin/main", nil, false)
	wantPicked := `- A missing test is the exception. When you accept a finding that a code path
  has no test, do the review's Paths pass again over the whole diff
  (git diff origin/main...HEAD): list every new or changed code path with the test that
  fails when it is broken, and give each path that has none a test, not only
  the paths the finding names. The next review does that pass from a fresh
  session, and a path it then finds untested is a new finding, at the rank of
  this one. A test for a path the pull request adds or changes never widens a
  fix.
`
	if !strings.Contains(picked, wantPicked) {
		t.Errorf("the picked fix rules lack the missing-test rule over the whole diff:\n%s", picked)
	}
	if !strings.Contains(picked, "picked these findings, though they do not\n  block.") {
		t.Errorf("the picked fix rules:\n%s", picked)
	}
}

func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestTheFixRulesTakeAMissingTestOverTheChangeSinceReady(t *testing.T) {
	since := &Ready{Round: 2, Commit: "abcdef1234567890"}
	missing := "- A missing test is the exception. When you accept a finding that a code path\n" +
		"  has no test, do the review's Paths pass again over the change since round 2's\n" +
		"  review found the pull request ready, this fix included\n" +
		"  (`git log --first-parent --no-merges -p abcdef1234567890..HEAD`, and\n" +
		"  `git show --remerge-diff <merge>` for each merge of the base branch since):\n" +
		"  list every new or changed code path with the test that\n" +
		"  fails when it is broken, and give each path that has none a test, not only\n" +
		"  the paths the finding names. The next review does that pass from a fresh\n" +
		"  session, and a path it then finds untested is a new finding, at the rank of\n" +
		"  this one. A test for a path the pull request adds or changes never widens a\n" +
		"  fix.\n"
	for _, tc := range []struct {
		name  string
		rules string
	}{
		{"FixRules", FixRules("origin/main", since, "med", false)},
		{"PickedFixRules", PickedFixRules("origin/main", since, false)},
	} {
		if !strings.Contains(tc.rules, missing) {
			t.Errorf("%s lack the missing-test rule over the change:\n%s", tc.name, tc.rules)
		}
		if strings.Contains(tc.rules, "git diff origin/main...HEAD") {
			t.Errorf("%s carry git diff origin/main...HEAD:\n%s", tc.name, tc.rules)
		}
	}
}

// The lead and the reviewer work to one rule for a path with no test: the
// lead's bar says what makes an untested path no finding in the words the
// reviewer's prompt uses.
func TestTheLeadsBarAndTheReviewShareTheUntestedRule(t *testing.T) {
	const rule = "for example, breaking the path changes nothing a caller can observe, or no input reaches it. That its trigger is unlikely is not a reason."
	for _, guide := range []bool{false, true} {
		bar := flat(LeadBar("origin/main", "med", guide, false))
		if want := "report your Paths pass: the number of code paths, and each path you leave untested, with your reason. " +
			"The reviewer ranks an untested path med unless there is a reason it is no finding: " + rule; !strings.HasSuffix(bar, want) {
			t.Errorf("the lead's bar (guide %v) does not end with the rule:\n%s", guide, bar)
		}
	}
	if p := flat(Prompt(PromptInput{Round: 1, BlockOn: "med"})); !strings.Contains(p, "Or say in `why` why it is not a finding: "+rule) {
		t.Errorf("the reviewer's prompt lacks the rule:\n%s", p)
	}
}

func TestThePassesEndWithBehavior(t *testing.T) {
	for _, c := range []struct{ name, text string }{
		{name: "reviewer prompt", text: Prompt(PromptInput{Round: 1, BlockOn: "med"})},
		{name: "lead bar", text: LeadBar("origin/main", "med", false, false)},
	} {
		text := flat(c.text)
		paths := strings.Index(text, "4. **Paths.**")
		behavior := strings.Index(text, "5. **Behavior.**")
		if paths < 0 || behavior < 0 || behavior < paths {
			t.Errorf("%s: Paths at %d, Behavior at %d", c.name, paths, behavior)
			continue
		}
		after := text[behavior:]
		for _, want := range []string{
			"**Inputs.**",
			"name the inputs that now get a different result, and what they get",
			"**Callers and twins.**",
			"read its callers, also those the diff does not touch",
			"check that the two still agree",
			"**Failure.**",
			"name what else stops when it fails",
			"**Restart.**",
			"follow a read that stops part way and starts again",
			"**Real input.**",
			"run the base branch's code",
			"**Doc or code.**",
			"decide which one is wrong before you file it. When the text says what the change was meant to do, the code is the finding.",
			"A difference that none of them states, or that one of them denies, is a finding.",
			"Count the behaviors you list, and those that no text states.",
		} {
			if !strings.Contains(after, want) {
				t.Errorf("%s lacks %q after the Behavior pass", c.name, want)
			}
		}
	}
	withLedger := flat(Prompt(PromptInput{Round: 2, BlockOn: "med", Previous: []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go", What: "x"}}}))
	if !strings.Contains(withLedger, "6. **Ledger.**") {
		t.Errorf("a review with a ledger lacks 6. **Ledger.**")
	}
	if strings.Contains(withLedger, "5. **Ledger.**") {
		t.Errorf("a review with a ledger still numbers the Ledger 5")
	}
	ledger := strings.Index(withLedger, "6. **Ledger.**")
	behavior := strings.Index(withLedger, "5. **Behavior.**")
	if ledger < 0 || behavior < 0 || ledger < behavior {
		t.Errorf("the Ledger is at %d, the Behavior pass at %d", ledger, behavior)
	}
}

func TestTheLeadsBarAsksForEachBehaviorStated(t *testing.T) {
	want := "State each change in behavior you mean to make in your summary or your decisions, which kingpin puts in the pull request's description: the reviewer's Behavior pass makes a finding of each change that no text states."
	if bar := flat(LeadBar("origin/main", "med", false, false)); !strings.Contains(bar, want) {
		t.Errorf("the lead's bar lacks %q:\n%s", want, bar)
	}
}

// The status block the prompt shows is a review Check accepts, and its
// changed_behaviors list has one entry that is a finding and one that is
// stated.
func TestTheExampleStatusIsAValidReview(t *testing.T) {
	p := Prompt(PromptInput{Round: 1, BlockOn: "med"})
	start := strings.Index(p, "```json\n")
	if start < 0 {
		t.Fatal("the prompt has no JSON status block")
	}
	start += len("```json\n")
	end := strings.Index(p[start:], "```")
	if end < 0 {
		t.Fatal("the JSON status block is not closed")
	}
	js := p[start : start+end]
	rev, problems, warnings := Check(reply(t, "", js), Context{Round: 1, Files: []string{"dir/file.go"}})
	if len(problems) != 0 || len(warnings) != 0 {
		t.Fatalf("the example status: problems %q, warnings %q", problems, warnings)
	}
	if len(rev.Behaviors) != 2 || len(rev.Unstated()) != 1 {
		t.Errorf("the example status: %d behaviors, %d unstated; want 2 and 1", len(rev.Behaviors), len(rev.Unstated()))
	}
}

func TestThePromptQuotesTheReviewGuide(t *testing.T) {
	in := PromptInput{Round: 1, BlockOn: "med", BaseSHA: "origin/main", Guide: "  Always check X.\nAnd Y.\n"}
	p := Prompt(in)
	guide := strings.Index(p, "## The repository's review guide")
	passes := strings.Index(p, "## Passes")
	if guide < 0 || passes < 0 || guide >= passes {
		t.Errorf("the review guide is at %d, ## Passes at %d", guide, passes)
	}
	if !strings.Contains(p, "> Always check X.\n> And Y.\n") {
		t.Errorf("the prompt does not quote the guide:\n%s", p)
	}
	f := flat(p)
	for _, want := range []string{
		"kingpin quotes it as origin/main has it, so a change the pull request makes to it is not in this quote.",
		"where the guide ranks findings its own way, or says what to post and when, follow kingpin's rules.",
	} {
		if !strings.Contains(f, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "kingpin cut the guide") {
		t.Errorf("a short guide was cut:\n%s", p)
	}
}

func TestThePromptWithNoReviewGuideIsAsBefore(t *testing.T) {
	for _, round := range []int{1, 2} {
		in := PromptInput{Round: round, BlockOn: "med", BaseSHA: "origin/main"}
		if round == 2 {
			in.Previous = []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go", What: "x"}}
		}
		none := Prompt(in)
		for _, guide := range []string{"", " \n\t "} {
			in.Guide = guide
			if got := Prompt(in); got != none {
				t.Errorf("round %d, guide %q: the prompt changed:\n%s", round, guide, got)
			}
		}
		if strings.Contains(none, "REVIEW.md") || strings.Contains(none, "review guide") {
			t.Errorf("round %d: the prompt with no guide names one:\n%s", round, none)
		}
	}
}

func TestALongReviewGuideIsCut(t *testing.T) {
	exact := strings.Repeat("é", MaxGuide)
	p := Prompt(PromptInput{Round: 1, BlockOn: "med", BaseSHA: "origin/main", Guide: exact})
	if want := "> " + exact + "\n"; !strings.Contains(p, want) {
		t.Errorf("a guide of exactly MaxGuide runes was not quoted whole")
	}
	if strings.Contains(p, "kingpin cut the guide") {
		t.Errorf("a guide of exactly MaxGuide runes was cut")
	}
	long := exact + "TAIL"
	p = Prompt(PromptInput{Round: 1, BlockOn: "med", BaseSHA: "origin/main", Guide: long})
	if want := "> " + exact + "\n"; !strings.Contains(p, want) {
		t.Errorf("the cut guide lacks the first MaxGuide runes")
	}
	if strings.Contains(p, "TAIL") {
		t.Errorf("the cut guide kept TAIL")
	}
	want := "kingpin cut the guide here: it has 20004 characters, and this prompt quotes the first 20000. Read the rest with `git show origin/main:REVIEW.md`."
	if !strings.Contains(flat(p), want) {
		t.Errorf("the cut guide's note is missing %q", want)
	}
}

func TestTheLeadsBarNamesTheReviewGuide(t *testing.T) {
	with := flat(LeadBar("origin/main", "med", true, false))
	para := "The base branch keeps a REVIEW.md: the repository's own list of what its reviews check, which the reviewer gets with the passes. Read it as the reviewer gets it, with `git show origin/main:REVIEW.md`, and apply its checks with the passes before you end with done. Where it ranks findings its own way, the severity rules below apply."
	if !strings.Contains(with, para) {
		t.Errorf("the lead's bar does not name the review guide:\n%s", with)
	}
	at := strings.Index(with, para)
	behaviors := strings.Index(with, "Count the behaviors you list")
	severity := strings.Index(with, "Severity follows the consequence")
	if at < 0 || behaviors < 0 || severity < 0 || at < behaviors || at >= severity {
		t.Errorf("the guide paragraph is at %d, Behavior count at %d, severity rules at %d", at, behaviors, severity)
	}
	if without := LeadBar("origin/main", "med", false, false); strings.Contains(without, "REVIEW.md") {
		t.Errorf("the lead's bar names a review guide when there is none:\n%s", without)
	}
}

func TestThePromptStatesTheChangedBehaviorsRule(t *testing.T) {
	p := flat(Prompt(PromptInput{Round: 1, BlockOn: "med"}))
	for _, want := range []string{
		"- changed_behaviors: one entry for EVERY change in behavior the Behavior pass lists; [] when the change alters no behavior.",
		"Give one of the two, never both. Such a finding is never only a missing test: leave missing_test out of it.",
		"report the counts and the lists they produce",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the reviewer's prompt lacks %q", want)
		}
	}
}

func TestAFindingIsAboutWhatTheChangeDoes(t *testing.T) {
	p := flat(Prompt(PromptInput{Round: 1, BlockOn: "med"}))
	want := `A finding is about what the change does: put it at the line of the change that causes it, and name in "what" each line outside the diff that the change makes wrong, such as a caller, a twin or a doc. Do not propose other changes to code the diff does not touch.`
	if !strings.Contains(p, want) {
		t.Errorf("the reviewer's prompt lacks %q", want)
	}
	if strings.Contains(p, "Do not propose changes to code the diff does not touch.") {
		t.Errorf("the reviewer's prompt still has the old sentence:\n%s", p)
	}
}

// A value of the wrong type does not stop the review's own checks: the
// reviewer hears of every problem in one correction.
func TestCheckRunsPastAWrongType(t *testing.T) {
	_, problems, _ := Check(reply(t, "", `{"status":"reviewed","findings":[],"coverage":[{"path":"a.go","findings":"none"}],"code_paths":1,"untested_paths":[],"changed_behaviors":[]}`),
		Context{Round: 1, Files: []string{"a.go", "b.go"}})
	want := []string{
		`coverage[1].findings: a string, where kingpin reads a whole number`,
		"coverage omits 1 of 2 changed files: b.go; review those files and add an entry for each",
		"no claims_checked count: the Claims pass was not reported",
	}
	if !slices.Equal(problems, want) {
		t.Errorf("problems\n%q, want\n%q", problems, want)
	}
}

func TestChangeString(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    Change
		want string
	}{
		{"commits and a merge", Change{Commits: 2, Merges: []string{"m"}, Additions: 30, Deletions: 15},
			"2 commits and 1 merge of the base branch, 45 changed lines (+30/-15)"},
		{"one commit", Change{Commits: 1, Additions: 1},
			"1 commit, 1 changed line (+1/-0)"},
		{"merges only", Change{Merges: []string{"a", "b"}, Additions: 4, Deletions: 2},
			"2 merges of the base branch, 6 changed lines (+4/-2)"},
		{"nothing", Change{}, "no commits, 0 changed lines (+0/-0)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.c.String(); got != tc.want {
				t.Errorf("Change.String() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExemptReopenFindings(t *testing.T) {
	rev := &Reviewed{Findings: []Finding{
		{ID: "R3-F1", Severity: "med", ExemptReopen: true},
		{ID: "R3-F2", Severity: "med"},
		{ID: "R3-F3", Severity: "low", ExemptReopen: true},
		{ID: "R3-F4", Severity: "med", Exempt: true},
	}}
	if rev.Findings[0].Blocks("med") {
		t.Error("a reopen-exempt med finding blocks at med")
	}
	if rev.Findings[2].Blocks("low") {
		t.Error("a reopen-exempt low finding blocks at low")
	}
	if !rev.Findings[1].Blocks("med") {
		t.Error("a plain med finding does not block at med")
	}
	if rev.Findings[3].Blocks("med") {
		t.Error("a full_reviews-exempt med finding blocks at med")
	}
	if got := rev.Blocking("med"); len(got) != 1 || got[0].ID != "R3-F2" {
		t.Errorf("Blocking(med) = %+v, want R3-F2", got)
	}
	if got := rev.Exempt("med"); len(got) != 1 || got[0].ID != "R3-F4" {
		t.Errorf("Exempt(med) = %+v, want R3-F4", got)
	}
	if got := rev.ExemptReopen("med"); len(got) != 1 || got[0].ID != "R3-F1" {
		t.Errorf("ExemptReopen(med) = %+v, want R3-F1", got)
	}
	if got := rev.ExemptReopen("low"); len(got) != 2 || got[0].ID != "R3-F1" || got[1].ID != "R3-F3" {
		t.Errorf("ExemptReopen(low) = %+v, want R3-F1, R3-F3", got)
	}
	passing := []CheckRun{{Name: "ci", Bucket: BucketPass}}
	v := Decide(rev, passing, "med")
	if v.Ready {
		t.Error("Decide is ready with a blocking finding")
	}
	if len(v.Blocking) != 1 || v.Blocking[0].ID != "R3-F2" {
		t.Errorf("Decide blocking = %+v, want R3-F2", v.Blocking)
	}
	if len(v.Exempt) != 1 || v.Exempt[0].ID != "R3-F4" {
		t.Errorf("Decide exempt = %+v, want R3-F4", v.Exempt)
	}
	if len(v.ExemptReopen) != 1 || v.ExemptReopen[0].ID != "R3-F1" {
		t.Errorf("Decide exempt reopen = %+v, want R3-F1", v.ExemptReopen)
	}
	rev.Findings = append(rev.Findings[:1], rev.Findings[2:]...)
	v = Decide(rev, passing, "med")
	if !v.Ready || len(v.Blocking) != 0 {
		t.Errorf("Decide with no blocking finding: ready %v, blocking %+v", v.Ready, v.Blocking)
	}
	if len(v.Exempt) != 1 || v.Exempt[0].ID != "R3-F4" ||
		len(v.ExemptReopen) != 1 || v.ExemptReopen[0].ID != "R3-F1" {
		t.Errorf("Decide with no blocking finding: exempt %+v, exempt reopen %+v", v.Exempt, v.ExemptReopen)
	}
}

func TestDismissedFindings(t *testing.T) {
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rev := &Reviewed{Findings: []Finding{
		{ID: "R2-F1", Severity: "med", Dismissed: &Dismissal{At: at, Reason: "x"}},
		{ID: "R2-F2", Severity: "med"},
		{ID: "R2-F3", Severity: "low", Dismissed: &Dismissal{At: at, Reason: "y"}},
	}}
	if rev.Findings[0].Blocks("med") {
		t.Error("a dismissed med finding blocks at med")
	}
	if rev.Findings[2].Blocks("low") {
		t.Error("a dismissed low finding blocks at low")
	}
	if !rev.Findings[1].Blocks("med") {
		t.Error("a plain med finding does not block at med")
	}
	if got := rev.Blocking("med"); len(got) != 1 || got[0].ID != "R2-F2" {
		t.Errorf("Blocking(med) = %+v, want R2-F2", got)
	}
	if got := rev.Dismissed("med"); len(got) != 1 || got[0].ID != "R2-F1" {
		t.Errorf("Dismissed(med) = %+v, want R2-F1", got)
	}
	if got := rev.Dismissed("low"); len(got) != 2 || got[0].ID != "R2-F1" || got[1].ID != "R2-F3" {
		t.Errorf("Dismissed(low) = %+v, want R2-F1, R2-F3", got)
	}
	v := Decide(rev, nil, "med")
	if v.Ready || len(v.Blocking) != 1 || v.Blocking[0].ID != "R2-F2" ||
		len(v.Dismissed) != 1 || v.Dismissed[0].ID != "R2-F1" {
		t.Errorf("Decide with a blocking finding: ready %v, blocking %+v, dismissed %+v", v.Ready, v.Blocking, v.Dismissed)
	}
	rev.Findings = append(rev.Findings[:1], rev.Findings[2:]...)
	v = Decide(rev, nil, "med")
	if !v.Ready || len(v.Blocking) != 0 || len(v.Dismissed) != 1 || v.Dismissed[0].ID != "R2-F1" {
		t.Errorf("Decide with no blocking finding: ready %v, blocking %+v, dismissed %+v", v.Ready, v.Blocking, v.Dismissed)
	}
}

func TestCheckCoverageWarningNamesTheChange(t *testing.T) {
	js := `{"status":"reviewed","findings":[],"coverage":[{"path":"a.go","findings":0},{"path":"extra.go","findings":0}],"claims_checked":1,"claims_wrong":0,"code_paths":1,"untested_paths":[],"changed_behaviors":[]}`
	for _, tc := range []struct {
		name   string
		change bool
		noPR   bool
		want   string
	}{
		{"whole pull request", false, false, "coverage lists extra.go, which the PR does not change"},
		{"whole branch", false, true, "coverage lists extra.go, which the branch does not change"},
		{"reopen's change", true, false, "coverage lists extra.go, which the change does not touch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problems, warnings := Check(reply(t, "", js), Context{Round: 1, Files: []string{"a.go"}, Change: tc.change, NoPR: tc.noPR})
			if len(problems) != 0 || !slices.Equal(warnings, []string{tc.want}) {
				t.Errorf("problems %q, warnings %q; want no problems and [%q]", problems, warnings, tc.want)
			}
		})
	}
}

func TestOlderNote(t *testing.T) {
	rev := &Reviewed{Change: &Change{Ready: Ready{Round: 2}}}
	for _, tc := range []struct {
		name   string
		older  string
		want   string
		review *Reviewed
	}{
		{"reviewed", OlderReviewed, "on code that round 2's review found ready", rev},
		{"base", OlderBase, "on code that round 2's review found ready or a merge of the base branch brought in", rev},
		{"empty older", "", "", rev},
		{"no change", OlderReviewed, "", &Reviewed{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.review.OlderNote(Finding{Older: tc.older}); got != tc.want {
				t.Errorf("OlderNote = %q, want %q", got, tc.want)
			}
		})
	}
}

func titleThroughFindings(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, "## kingpin review")
	if start < 0 {
		t.Fatalf("no title line:\n%s", body)
	}
	rest := body[start:]
	end := strings.Index(rest, "### Findings")
	if end < 0 {
		t.Fatalf("no Findings heading:\n%s", body)
	}
	return rest[:end+len("### Findings")]
}

func TestRenderReviewHeaderWithChange(t *testing.T) {
	rev := &Reviewed{Change: &Change{
		Ready:   Ready{Round: 2, Commit: "abcdef1234567890"},
		Commits: 2, Additions: 30, Deletions: 15,
	}}
	body := RenderReview(Input{Run: "r1", Round: 4, Rev: rev, Verdict: Decide(rev, nil, "med"),
		HeadSHA: "abcdef1234567890", Reviewer: "`rev`"})
	want := "## kingpin review, round 4: ready-to-merge\n\n" +
		"This review covers the change since round 2's review found the pull request ready, at `abcdef1234`: 2 commits, 45 changed lines (+30/-15).\n\n" +
		"### Findings"
	if got := titleThroughFindings(t, body); got != want {
		t.Errorf("title through Findings =\n%q\nwant\n%q", got, want)
	}
}

func TestRenderReviewHeaderWithoutChange(t *testing.T) {
	rev := &Reviewed{}
	body := RenderReview(Input{Run: "r1", Round: 1, Rev: rev, Verdict: Decide(rev, nil, "med"),
		HeadSHA: "abcdef1234567890", Reviewer: "`rev`"})
	want := "## kingpin review, round 1: ready-to-merge\n\n### Findings"
	if got := titleThroughFindings(t, body); got != want {
		t.Errorf("title through Findings =\n%q\nwant\n%q", got, want)
	}
}

func TestRenderReviewAfterReopen(t *testing.T) {
	rev := &Reviewed{
		Change: &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 2, Additions: 30, Deletions: 15},
		Findings: []Finding{
			{ID: "R3-F1", Severity: "med", Path: "a.go", Line: 1, What: "med reopen reviewed", ExemptReopen: true, Older: OlderReviewed},
			{ID: "R3-F2", Severity: "med", Path: "b.go", Line: 2, What: "med reopen base", ExemptReopen: true, Older: OlderBase},
			{ID: "R3-F3", Severity: "high", Path: "c.go", Line: 3, What: "high older", Older: OlderReviewed},
			{ID: "R3-F4", Severity: "low", Path: "d.go", Line: 4, What: "low reopen older", ExemptReopen: true, Older: OlderReviewed},
			{ID: "R3-F5", Severity: "med", Path: "e.go", Line: 5, What: "med previous older", Previous: "R2-F1", Older: OlderReviewed},
			{ID: "R3-F6", Severity: "med", Path: "f.go", Line: 6, What: "med full exempt older", Exempt: true, Older: OlderReviewed},
			{ID: "R3-F7", Severity: "med", Path: "g.go", Line: 7, What: "plain med"},
		},
	}
	passing := []CheckRun{{Name: "ci", Bucket: BucketPass}}
	v := Decide(rev, passing, "med")
	body := RenderReview(Input{Run: "r1", Round: 3, FullReviews: 2, BlockOn: "med", Rev: rev, Verdict: v,
		HeadSHA: "abcdef1234567890", Reviewer: "`rev`", Checks: passing})
	for _, want := range []string{
		"- **[med]** `a.go:1` (R3-F1, does not block): med reopen reviewed Does not block: it is on code that round 2's review found ready, not on the change since.",
		"- **[med]** `b.go:2` (R3-F2, does not block): med reopen base Does not block: it is on code that round 2's review found ready or a merge of the base branch brought in, not on the change since.",
		"- **[high]** `c.go:3` (R3-F3): high older It is on code that round 2's review found ready.",
		"- **[low]** `d.go:4` (R3-F4): low reopen older It is on code that round 2's review found ready.",
		"- **[med]** `e.go:5` (R3-F5, was R2-F1): med previous older It is on code that round 2's review found ready.",
		"- **[med]** `f.go:6` (R3-F6, does not block): med full exempt older Does not block: it is only a missing test, on code that round 2's review read, and round 3 is past --full-reviews 2.",
		"- **[med]** `g.go:7` (R3-F7): plain med",
		"1 finding(s) rank high or med and do not block: each is only a missing test, on code that round 2's review read, and round 3 is past --full-reviews 2.",
		"2 finding(s) rank high or med and do not block: each is outside the change this review covers.",
	} {
		found := false
		for _, line := range strings.Split(body, "\n") {
			if line == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("review comment lacks whole line %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "med full exempt older It is") {
		t.Errorf("full_reviews exempt finding got a reopen note:\n%s", body)
	}
}

func TestRenderReviewNoExemptReopen(t *testing.T) {
	rev := &Reviewed{
		Change: &Change{Ready: Ready{Round: 1, Commit: "abcdef1234567890"}, Commits: 1, Additions: 2},
		Findings: []Finding{
			{ID: "R2-F1", Severity: "med", Path: "a.go", Line: 1, What: "older med", Older: OlderReviewed},
			{ID: "R2-F2", Severity: "med", Path: "b.go", Line: 2, What: "full exempt", Exempt: true, Older: OlderReviewed},
		},
	}
	passing := []CheckRun{{Name: "ci", Bucket: BucketPass}}
	v := Decide(rev, passing, "med")
	body := RenderReview(Input{Run: "r1", Round: 2, FullReviews: 1, BlockOn: "med", Rev: rev, Verdict: v,
		HeadSHA: "abcdef1234567890", Reviewer: "`rev`", Checks: passing})
	if strings.Contains(body, "outside the change this review covers") {
		t.Errorf("a review with no ExemptReopen finding mentions the reopen verdict line:\n%s", body)
	}
}

// A review of the change since a ready verdict compares behavior with the
// commit that review read; a review of the whole pull request compares it
// with the base branch.
func TestTheBehaviorPassComparesWithWhatTheReviewCovers(t *testing.T) {
	whole := flat(Prompt(PromptInput{Round: 1, BaseSHA: "base", BlockOn: "med"}))
	change := flat(Prompt(PromptInput{Round: 4, BaseSHA: "base", BlockOn: "med",
		Change: &Change{Ready: Ready{Round: 2, Commit: "abcdef1234567890"}, Commits: 1}}))
	for _, c := range []struct {
		name, p string
		want    []string
		not     []string
	}{
		{"whole pull request", whole,
			[]string{"behave differently from the base branch, and check each one", "run the base branch's code (for example from git archive"},
			[]string{"the commit that round", "that commit's code"}},
		{"change since a ready verdict", change,
			[]string{"behave differently from the commit that round 2's review read, and check each one", "run that commit's code (for example from git archive"},
			[]string{"differently from the base branch", "run the base branch's code"}},
	} {
		for _, w := range c.want {
			if !strings.Contains(c.p, w) {
				t.Errorf("%s: the prompt lacks %q", c.name, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(c.p, n) {
				t.Errorf("%s: the prompt has %q", c.name, n)
			}
		}
	}
}

func TestRenderReviewHeaderWithChangeNoPR(t *testing.T) {
	rev := &Reviewed{Change: &Change{
		Ready:   Ready{Round: 2, Commit: "abcdef1234567890"},
		Commits: 2, Additions: 30, Deletions: 15,
	}}
	body := RenderReview(Input{Run: "r1", Round: 4, Rev: rev, Verdict: Decide(rev, nil, "med"),
		HeadSHA: "abcdef1234567890", Reviewer: "`rev`", NoPR: true})
	want := "This review covers the change since round 2's review found the branch ready, at `abcdef1234`: 2 commits, 45 changed lines (+30/-15).\n\n"
	if !strings.Contains(body, want) {
		t.Errorf("branch review header lacks %q:\n%s", want, body)
	}
	if strings.Contains(body, "pull request ready") {
		t.Errorf("branch review header names a pull request:\n%s", body)
	}
}

func TestRenderFixDescriptionNoPR(t *testing.T) {
	fs := status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Description: true}}}
	pr := RenderFix("r1", 1, "fix", "Kingpin: fixes", fs, "", "", "the summary", false, false)
	if !strings.Contains(pr, "\nkingpin corrected the pull request's description with the lead's text: the summary.\n") {
		t.Errorf("PR fix comment:\n%s", pr)
	}
	branch := RenderFix("r1", 1, "fix", "Kingpin: fixes", fs, "", "", "the summary", true, false)
	if !strings.Contains(branch, "\nkingpin corrected the description with the lead's text: the summary.\n") || strings.Contains(branch, "pull request") {
		t.Errorf("branch fix comment:\n%s", branch)
	}
}

// A local run publishes a fix's range; other runs push it.
func TestRenderFixPublishesLocally(t *testing.T) {
	fs := status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Commit: "a"}}}
	local := RenderFix("r1", 1, "fix", "Kingpin: fixes", fs, "a", "b", "", true, true)
	if !strings.Contains(local, "\nPublished `a..b`.") || strings.Contains(local, "Pushed") {
		t.Errorf("local fix comment:\n%s", local)
	}
	other := RenderFix("r1", 1, "fix", "Kingpin: fixes", fs, "a", "b", "", true, false)
	if !strings.Contains(other, "\nPushed `a..b`.") {
		t.Errorf("fix comment:\n%s", other)
	}
}

// A review that started while checks ran is told not to wait for one that
// still runs, and that neither that nor a check that failed since is a finding.
func TestAnEarlyReviewIsToldNotToWaitForTheChecks(t *testing.T) {
	const note = "This review started while the checks ran. Do not wait for one that still runs:\n" +
		"kingpin waits for every check before it decides the verdict, and gives the\n" +
		"author each one that failed. So that a check still runs, or fails, is no\n" +
		"finding by itself. A defect in the code that makes it fail is one.\n"
	pass, runs := CheckRun{Name: "lint", Bucket: BucketPass}, CheckRun{Name: "ci", Bucket: BucketPending}
	failed := CheckRun{Name: "ci", Bucket: BucketFail}
	const failing = "FAILING: ci (a failing check is evidence, not noise); 1 passing: lint.\n"
	for _, c := range []struct {
		name   string
		early  bool
		checks []CheckRun
		want   string
		noted  bool
	}{
		{"early, one runs", true, []CheckRun{pass, runs}, "still running: ci; 1 passing: lint.\n" + note, true},
		{"early, one failed since", true, []CheckRun{pass, failed}, failing + note, true},
		{"early, all passed since", true, []CheckRun{pass}, "1 passing: lint.\n", false},
		{"not early, one runs", false, []CheckRun{pass, runs}, "still running: ci; 1 passing: lint.\n", false},
		{"not early, one failed", false, []CheckRun{pass, failed}, failing, false},
	} {
		got := Prompt(PromptInput{PR: 7, Round: 1, HeadSHA: "abcdef1234567890", BaseSHA: "origin/main", Checks: c.checks, Early: c.early})
		if !strings.Contains(got, "The checks on "+short("abcdef1234567890")+": "+c.want) || strings.Contains(got, "This review started while") != c.noted {
			t.Errorf("%s: the prompt lacks %q, or has the note though it should not:\n%s", c.name, c.want, got)
		}
	}
}
