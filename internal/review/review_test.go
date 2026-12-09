package review

import (
	"slices"
	"strings"
	"testing"

	"github.com/pinpredict/kingpin/internal/status"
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
 "claims_checked":4,"claims_wrong":0,"code_paths":3,"untested":0}`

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
	base := `"coverage":[{"path":"a.go","findings":0}],"claims_checked":1,"code_paths":1`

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
		"claims checked 4 (wrong 0)",
		"Summary: high 0 · med 1 · low 1 · nit 0",
		"Verdict: **needs-work**: 1 finding(s) rank high or med",
		"my notes",
		"at `abcdef1234`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("review comment lacks %q:\n%s", want, body)
		}
	}
	if !HasMarker(body, "r1", 1, KindReview) || HasMarker(body, "r1", 2, KindReview) || HasMarker(body, "r2", 1, KindReview) || HasMarker(body, "r1", 1, KindFix) {
		t.Error("HasMarker matches the wrong run, round or kind")
	}
}

func TestPromptCarriesTheContract(t *testing.T) {
	p := Prompt(PromptInput{PR: 7, URL: "u", Round: 2, Branch: "b", BaseSHA: "base", HeadSHA: "head",
		Issue: "https://github.com/o/r/issues/1", Files: []File{{Path: "a.go", Additions: 3, Deletions: 1}},
		Previous: []Finding{{ID: "R1-F1", Severity: "med", Path: "a.go", Line: 4, What: "x"}}, BlockOn: "med"})
	for _, want := range []string{"round 2", "- a.go (+3/-1)", "git diff base...HEAD", "**Claims.**", "**Paths.**",
		"**Ledger.**", "R1-F1 [med] `a.go:4`", "high or med", `"previous": [{"id": "R1-F1"`, "Do not change anything", AngleBrackets} {
		if !strings.Contains(p, want) {
			t.Errorf("reviewer prompt lacks %q", want)
		}
	}
	if strings.Contains(Prompt(PromptInput{Round: 1, BlockOn: "med"}), "Ledger") {
		t.Error("a first round has no ledger")
	}
}

// A value of the wrong type does not stop the review's own checks: the
// reviewer hears of every problem in one correction.
func TestCheckRunsPastAWrongType(t *testing.T) {
	_, problems, _ := Check(reply(t, "", `{"status":"reviewed","findings":[],"coverage":[{"path":"a.go","findings":"none"}],"code_paths":1}`),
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
