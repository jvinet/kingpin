package status

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	r, err := Parse("The brief.\n\nDo X.\n\n```json\n{\"status\": \"delegate\"}\n```\n\n")
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != Delegate || r.Text != "The brief.\n\nDo X." {
		t.Fatalf("%+v", r)
	}
	// An earlier code block in the text is part of the text.
	r, err = Parse("Run:\n```sh\ngo test ./...\n```\nthen\n~~~\n{\"status\":\"ready\"}\n~~~")
	if err != nil || r.Name != Ready || !strings.Contains(r.Text, "go test") {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestParseRejects(t *testing.T) {
	for name, reply := range map[string]string{
		"no block":         "all done",
		"text after":       "x\n```json\n{\"status\":\"done\"}\n```\nThanks!",
		"not json":         "x\n```json\nstatus: done\n```",
		"no status":        "x\n```json\n{\"title\":\"t\"}\n```",
		"empty status":     "x\n```json\n{\"status\":\"\"}\n```",
		"unopened":         "```",
		"only a close":     "x\n```",
		"json array":       "x\n```json\n[1]\n```",
		"mismatched fence": "x\n~~~json\n{\"status\":\"done\"}\n```",
	} {
		if r, err := Parse(reply); err == nil {
			t.Errorf("%s: accepted %+v", name, r)
		}
	}
}

func onBranch(known ...string) Commits {
	return func(ref string) (string, bool) {
		for _, k := range known {
			if strings.HasPrefix(k, ref) {
				return k, true
			}
		}
		return "", false
	}
}

func parse(t *testing.T, s string) Reply {
	t.Helper()
	r, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCheckDone(t *testing.T) {
	r := parse(t, "summary\n```json\n"+`{"status":"done","title":"feat: x","summary":"s","requirements":[`+
		`{"requirement":"a","commits":["abc1"],"test":"TestA"},`+
		`{"requirement":"b","commits":[],"no_test":"docs only"}],"code_paths":2,"untested_paths":[]}`+"\n```")
	s, p := CheckDone(r, onBranch("abc1234567"))
	if len(p) != 0 {
		t.Fatalf("problems %v", p)
	}
	if s.Requirements[0].Commits[0] != "abc1234567" {
		t.Errorf("commit not expanded to the full SHA: %v", s.Requirements[0].Commits)
	}
	r = parse(t, "x\n```json\n"+`{"status":"done","title":"","summary":"s","requirements":[{"requirement":"a","commits":["zzz"]}]}`+"\n```")
	_, p = CheckDone(r, onBranch("abc1234567"))
	joined := strings.Join(p, "\n")
	for _, want := range []string{"no PR title", `"zzz" is not on this branch`, "name the test"} {
		if !strings.Contains(joined, want) {
			t.Errorf("problems %v lack %q", p, want)
		}
	}
}

// A done status reports the lead's Paths pass: a count of the code paths, and
// the untested ones, each with the lead's reason for leaving it so. kingpin
// sends back a done with no report, and one whose untested path has no reason.
func TestCheckDoneReportsThePathsPass(t *testing.T) {
	done := func(paths string) Reply {
		return parse(t, "x\n```json\n"+`{"status":"done","title":"feat: x","summary":"s","requirements":[{"requirement":"a","commits":["abc1"],"test":"TestA"}]`+paths+"}\n```")
	}
	const (
		noCount = `done: no "code_paths" count: do the Paths pass over the whole diff, and give the number of new or changed code paths`
		noList  = `done: no "untested_paths" list: list every code path with no test that fails when it is broken, each with why, and give [] when every path has such a test`
	)
	for _, c := range []struct {
		name, paths string
		want        []string
	}{
		{name: "every path is tested", paths: `,"code_paths":4,"untested_paths":[]`},
		{name: "no code path", paths: `,"code_paths":0,"untested_paths":[]`},
		{name: "an untested path with its reason",
			paths: `,"code_paths":4,"untested_paths":[{"path":"a.go","line":8,"what":"the guard against a nil map","why":"no caller passes one"}]`},
		{name: "no report", want: []string{noCount, noList}},
		{name: "no count", paths: `,"untested_paths":[]`, want: []string{noCount}},
		{name: "no list", paths: `,"code_paths":4`, want: []string{noList}},
		{name: "a null list", paths: `,"code_paths":4,"untested_paths":null`, want: []string{noList}},
		{name: "an untested path with no reason", paths: `,"code_paths":4,"untested_paths":[{"path":"a.go","what":"the guard","why":" "}]`,
			want: []string{`untested_paths[1]: no reason: say in "why" why this path has no test, or give it one first`}},
		{name: "an untested path that names nothing", paths: `,"code_paths":4,"untested_paths":[{"path":"a.go","what":"the guard","why":"y"},{"why":"y"}]`,
			want: []string{"untested_paths[2]: no path", `untested_paths[2]: no "what": name the code path in "what", such as "the branch for an empty list"`}},
		{name: "the code path in a field kingpin does not read", paths: `,"code_paths":4,"untested_paths":[{"path":"a.go","description":"the guard","why":"y"}]`,
			want: []string{
				`untested_paths[1]: no "what": name the code path in "what", such as "the branch for an empty list"`,
				`untested_paths[1]: kingpin does not read "description"; it reads "path", "line", "what" and "why"`,
			}},
		{name: "a list of the wrong shape", paths: `,"code_paths":"four","untested_paths":["a.go"]`,
			want: []string{
				`code_paths: a string, where kingpin reads a whole number`,
				`untested_paths[1]: a string, where kingpin reads an object: {"path": "...", "line": 1, "what": "...", "why": "..."}`,
				"untested_paths[1]: no path", `untested_paths[1]: no "what": name the code path in "what", such as "the branch for an empty list"`,
				`untested_paths[1]: no reason: say in "why" why this path has no test, or give it one first`,
			}},
	} {
		s, p := CheckDone(done(c.paths), onBranch("abc1234567"))
		if !slices.Equal(p, c.want) {
			t.Errorf("%s: problems\n%q, want\n%q", c.name, p, c.want)
		}
		if c.name == "an untested path with its reason" && (len(s.Untested) != 1 || s.Untested[0].Where() != "a.go:8" || *s.CodePaths != 4) {
			t.Errorf("%s: read %+v, %d paths", c.name, s.Untested, *s.CodePaths)
		}
	}
	if got := (Untested{Path: "a.go"}).Where(); got != "a.go" {
		t.Errorf("a path with no line is at %q", got)
	}
}

func TestCheckFixed(t *testing.T) {
	r := parse(t, "x\n```json\n"+`{"status":"fixed","fixes":[{"item":"R1-F1","commit":"abc1"},{"item":"R1-F2","rejected":"the code already handles it: see TestX"}]}`+"\n```")
	if _, p := CheckFixed(r, []string{"R1-F1", "R1-F2"}, onBranch("abc1234567")); len(p) != 0 {
		t.Fatalf("problems %v", p)
	}
	_, p := CheckFixed(r, []string{"R1-F1", "R1-F2", "R1-F3"}, onBranch("abc1234567"))
	if len(p) != 1 || !strings.Contains(p[0], `no entry for "R1-F3"`) {
		t.Fatalf("problems %v", p)
	}
	r = parse(t, "x\n```json\n"+`{"status":"fixed","fixes":[{"item":"lint"}]}`+"\n```")
	if _, p := CheckFixed(r, []string{"lint"}, onBranch()); len(p) != 1 {
		t.Fatalf("an entry with neither commit nor reason: %v", p)
	}
}

// A fixed status corrects the pull request's description with a summary and
// a requirement map, and an entry can name the description as the place of
// its fix. The map is held to what done's is: a test or a reason for each
// requirement, and commits that are on the branch, which are written in full.
func TestCheckFixedCorrectsTheDescription(t *testing.T) {
	commits := onBranch("abc1234567")
	block := func(js string) Reply { return parse(t, "x\n```json\n"+js+"\n```") }
	fs, p := CheckFixed(block(`{"status":"fixed","fixes":[{"item":"R1-F1","description":true}],"summary":"s",
		"requirements":[{"requirement":"a","commits":["abc1"],"test":"TestA"}]}`), []string{"R1-F1"}, commits)
	if len(p) != 0 || !fs.Fixes[0].Description || fs.Summary != "s" || fs.Requirements[0].Commits[0] != "abc1234567" || !fs.Describes() {
		t.Fatalf("problems %v, status %+v", p, fs)
	}
	if fs, p := CheckFixed(block(`{"status":"fixed","fixes":[{"item":"R1-F1","commit":"abc1"}]}`), []string{"R1-F1"}, commits); len(p) != 0 || fs.Describes() {
		t.Fatalf("a fix with no correction: problems %v, describes %v", p, fs.Describes())
	}
	if fs, p := CheckFixed(block(`{"status":"fixed","fixes":[{"item":"R1-F1","commit":"abc1"}],"summary":" \n"}`), []string{"R1-F1"}, commits); len(p) != 0 || fs.Describes() {
		t.Fatalf("a blank summary: problems %v, describes %v", p, fs.Describes())
	}
	for name, c := range map[string]struct{ js, want string }{
		"an entry with no correction beside it": {`{"status":"fixed","fixes":[{"item":"R1-F1","description":true}]}`,
			`fixes: "R1-F1" is fixed in the description, and the status has neither the "summary" nor the "requirements" that correct it`},
		"an entry beside the map alone": {`{"status":"fixed","fixes":[{"item":"R1-F1","description":true}],"requirements":[{"requirement":"a","no_test":"prose"}]}`, ""},
		"a requirement with no test": {`{"status":"fixed","fixes":[{"item":"R1-F1","commit":"abc1"}],"requirements":[{"requirement":"a","commits":["abc1"]}]}`,
			`requirements[1]: name the test that shows it, or give the reason it has none in no_test`},
		"a commit that is not on the branch": {`{"status":"fixed","fixes":[{"item":"R1-F1","commit":"abc1"}],"requirements":[{"requirement":"a","commits":["fff"],"test":"TestA"}]}`,
			`requirements[1]: commit "fff" is not on this branch`},
		"a requirement with no text": {`{"status":"fixed","fixes":[{"item":"R1-F1","commit":"abc1"}],"requirements":[{"test":"TestA"}]}`,
			`requirements[1]: no requirement`},
	} {
		_, p := CheckFixed(block(c.js), []string{"R1-F1"}, commits)
		if c.want == "" && len(p) != 0 || c.want != "" && (len(p) != 1 || p[0] != c.want) {
			t.Errorf("%s: problems %q, want %q", name, p, c.want)
		}
	}
}

func TestCheckQuestionsAndReport(t *testing.T) {
	r := parse(t, "x\n```json\n"+`{"status":"questions","questions":[{"question":"q","options":["a","b"],"recommendation":"a","cost":"maybe"}]}`+"\n```")
	if _, p := CheckQuestions(r); len(p) != 1 || !strings.Contains(p[0], "cost") {
		t.Fatalf("problems %v", p)
	}
	r = parse(t, "report\n```json\n"+`{"status":"blocked"}`+"\n```")
	if _, p := CheckReport(r); len(p) != 1 || !strings.Contains(p[0], "no question") {
		t.Fatalf("problems %v", p)
	}
	if _, p := CheckDelegate(parse(t, "brief\n```json\n{\"status\":\"delegate\"}\n```"), false, 0); len(p) != 1 {
		t.Fatalf("delegate with no sidekick: %v", p)
	}
	if _, p := CheckDelegate(parse(t, "```json\n{\"status\":\"delegate\"}\n```"), true, 0); len(p) != 1 {
		t.Fatalf("delegate with no brief: %v", p)
	}
}

// In Implement, a brief can name the pieces of the plan it covers, by their
// numbers from 1. In any other step there is no plan to number, and the
// pieces are dropped.
func TestCheckDelegatePieces(t *testing.T) {
	brief := func(pieces string) Reply {
		return parse(t, "The brief.\n```json\n{\"status\":\"delegate\""+pieces+"}\n```")
	}
	if s, p := CheckDelegate(brief(`,"pieces":[3,1,3]`), true, 3); len(p) != 0 || !slices.Equal(s.Pieces, []int{1, 3}) {
		t.Errorf("pieces of a plan of 3, in order, each once: %+v %v", s, p)
	}
	if s, p := CheckDelegate(brief(""), true, 3); len(p) != 0 || s.Pieces != nil {
		t.Errorf("no pieces: %+v %v", s, p)
	}
	_, p := CheckDelegate(brief(`,"pieces":[0,4]`), true, 3)
	if len(p) != 2 || !strings.Contains(p[0], "no piece 0") || !strings.Contains(p[1], "no piece 4: number them from 1 to 3") {
		t.Errorf("pieces outside a plan of 3: %v", p)
	}
	if s, p := CheckDelegate(brief(`,"pieces":[7]`), true, 0); len(p) != 0 || s.Pieces != nil {
		t.Errorf("pieces where there is no plan: %+v %v", s, p)
	}
}

// The sidekick gets a delegate's text and nothing in its block, so a field
// kingpin does not read is a problem there, as in no other status. The
// correction says where the brief goes, and gives the block with the pieces
// the lead named. On 2026-12-09 a lead gave three briefs in a "brief" field,
// and the sidekick got only the line or two before each block.
func TestADelegateFieldKingpinDoesNotReadIsAProblem(t *testing.T) {
	const where = "delegate: the sidekick gets your reply's text, before the status block, and nothing in the block: " +
		"write the whole brief in the reply's text, and end with "
	for _, c := range []struct {
		name, text, body string
		plan             int
		want             []string
	}{
		{"the brief in a field", "Resending the brief in full.\n", `,"pieces":[4,4],"brief":"STEP 1. ..."`, 9, []string{
			where + "`{\"status\": \"delegate\", \"pieces\": [4]}`",
			`delegate: kingpin does not read "brief"; it reads "status" and "pieces"`,
		}},
		{"a summary beside the brief", "The whole brief.\n", `,"pieces":[3,2],"summary":"x"`, 9, []string{
			where + "`{\"status\": \"delegate\", \"pieces\": [2, 3]}`",
			`delegate: kingpin does not read "summary"; it reads "status" and "pieces"`,
		}},
		{"no text either", "", `,"brief":"x"`, 9, []string{
			where + "`{\"status\": \"delegate\"}`",
			`delegate: kingpin does not read "brief"; it reads "status" and "pieces"`,
		}},
		{"a step with no plan", "The brief.\n", `,"pieces":[4],"note":"x"`, 0, []string{
			where + "`{\"status\": \"delegate\"}`",
			`delegate: kingpin does not read "note"; it reads "status" and "pieces"`,
		}},
		{"a piece the plan does not have", "The brief.\n", `,"pieces":[12,4],"brief":"x"`, 9, []string{
			where + "`{\"status\": \"delegate\", \"pieces\": [4]}`",
			"pieces: your plan has no piece 12: number them from 1 to 9, in the plan's order",
			`delegate: kingpin does not read "brief"; it reads "status" and "pieces"`,
		}},
	} {
		r := parse(t, c.text+"```json\n{\"status\":\"delegate\""+c.body+"}\n```")
		if _, p := CheckDelegate(r, true, c.plan); !slices.Equal(p, c.want) {
			t.Errorf("%s: problems\n%q, want\n%q", c.name, p, c.want)
		}
	}
}

// A keep says why, and the pieces it names are among those kingpin waits on.
func TestCheckKeep(t *testing.T) {
	keep := func(body string) Reply {
		return parse(t, "I keep it.\n```json\n{\"status\":\"keep\""+body+"}\n```")
	}
	open := []int{2, 4}
	if s, p := CheckKeep(keep(`,"why":"one line"`), open); len(p) != 0 || s.Pieces != nil || s.Why != "one line" {
		t.Errorf("a keep of the asked piece: %+v %v", s, p)
	}
	if s, p := CheckKeep(keep(`,"pieces":[4,2,4],"why":"one line each"`), open); len(p) != 0 || !slices.Equal(s.Pieces, []int{2, 4}) {
		t.Errorf("a keep of both open pieces: %+v %v", s, p)
	}
	if _, p := CheckKeep(keep(`,"why":"  "`), open); len(p) != 1 || !strings.Contains(p[0], `say in "why"`) {
		t.Errorf("a keep with no reason: %v", p)
	}
	if _, p := CheckKeep(keep(`,"pieces":[3],"why":"x"`), open); len(p) != 1 || !strings.Contains(p[0], "no brief for piece 3; it waits on pieces 2 and 4") {
		t.Errorf("a keep of a piece kingpin does not wait on: %v", p)
	}
}

func TestNumbers(t *testing.T) {
	for _, c := range []struct {
		in   []int
		want string
	}{{nil, "no piece"}, {[]int{2}, "piece 2"}, {[]int{2, 3}, "pieces 2 and 3"}, {[]int{1, 2, 5}, "pieces 1, 2 and 5"}} {
		if got := Numbers(c.in); got != c.want {
			t.Errorf("Numbers(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// With a sidekick bound, ready says who does each piece of the plan, and why
// the lead keeps each piece it keeps. With none, work is not asked for, and is
// dropped when a lead sends it anyway.
func TestCheckReady(t *testing.T) {
	ready := func(work string) Reply {
		return parse(t, "The plan.\n```json\n{\"status\":\"ready\""+work+"}\n```")
	}
	if s, p := CheckReady(ready(""), false); len(p) != 0 || s.Work != nil {
		t.Errorf("no sidekick, no work: %+v %v", s, p)
	}
	if s, p := CheckReady(ready(`,"work":[{"piece":"x","by":"sidekick"}]`), false); len(p) != 0 || s.Work != nil {
		t.Errorf("no sidekick: work is kept: %+v %v", s, p)
	}
	if _, p := CheckReady(ready(""), true); len(p) != 1 || !strings.Contains(p[0], `"work" is missing or empty`) {
		t.Errorf("a sidekick and no work: %v", p)
	}
	s, p := CheckReady(ready(`,"work":[{"piece":"probe.sh and its tests","by":"sidekick"},`+
		`{"piece":"the skills' paths","by":" Lead ","why":"a brief would be longer than the edit"}]`), true)
	if len(p) != 0 || len(s.Work) != 2 || s.Work[1].By != ByLead {
		t.Errorf("valid work: %+v %v", s.Work, p)
	}
	_, p = CheckReady(ready(`,"work":[{"piece":" ","by":"sidekick"},{"piece":"docs","by":"lead"},{"piece":"x","by":"reviewer"}]`), true)
	want := []string{
		"work[1]: no piece",
		`work[2]: you keep this piece, so say why in "why"`,
		`work[3]: "by" must be "lead" or "sidekick", not "reviewer"`,
	}
	if !slices.Equal(p, want) {
		t.Errorf("problems\n%q, want\n%q", p, want)
	}
}

// A value of the wrong type does not stop the checks: one correction names
// every problem in the status, each value of the wrong type by its path. On
// 2026-12-09 a lead's ready status gave its decisions as strings. kingpin
// named only the first of them, so its correction never said that the work
// list used field names of its own, and the run stopped on the second reply.
func TestEveryProblemIsNamedAtOnce(t *testing.T) {
	r := parse(t, "The plan.\n```json\n"+`{"status":"ready",`+
		`"work":[{"piece":"the parser","by":5},{"piece":" ","by":"lead","why":["one line"]}],`+
		`"decisions":["keep the API",{"decision":"one migration","why":true}]}`+"\n```")
	_, p := CheckReady(r, true)
	want := []string{
		`work[1].by: the number 5, where kingpin reads a string`,
		`work[2].why: a list, where kingpin reads a string`,
		`decisions[1]: a string, where kingpin reads an object: {"decision": "...", "why": "..."}`,
		`decisions[2].why: true, where kingpin reads a string`,
		`work[1]: "by" must be "lead" or "sidekick", not ""`,
		`work[2]: no piece`,
		`work[2]: you keep this piece, so say why in "why"`,
		`decisions[1]: empty`,
	}
	if !slices.Equal(p, want) {
		t.Errorf("problems\n%q, want\n%q", p, want)
	}
}

// Every status's own checks run past a value of the wrong type.
func TestEveryCheckRunsPastAWrongType(t *testing.T) {
	commits := onBranch("abc1234567")
	for name, c := range map[string]struct {
		check func(Reply) []string
		block string
		want  []string
	}{
		"questions": {
			check: func(r Reply) []string { _, p := CheckQuestions(r); return p },
			block: `{"status":"questions","questions":[{"question":"q","options":"a or b","recommendation":"a","cost":"maybe"}]}`,
			want: []string{
				`questions[1].options: a string, where kingpin reads a list: ["..."]`,
				`questions[1]: cost must be "cheap" or "expensive": what a wrong guess would cost to undo`,
			},
		},
		// A skipped value is read as its type's zero value, so the checks
		// see a piece 0. The problem before theirs says where it came from.
		"delegate": {
			check: func(r Reply) []string { _, p := CheckDelegate(r, true, 2); return p },
			block: `{"status":"delegate","pieces":["1",3]}`,
			want: []string{
				`pieces[1]: a string, where kingpin reads a whole number`,
				`pieces: your plan has no piece 0: number them from 1 to 2, in the plan's order`,
				`pieces: your plan has no piece 3: number them from 1 to 2, in the plan's order`,
			},
		},
		"keep": {
			check: func(r Reply) []string { _, p := CheckKeep(r, []int{2}); return p },
			block: `{"status":"keep","pieces":[3],"why":7}`,
			want: []string{
				`why: the number 7, where kingpin reads a string`,
				`keep: say in "why" why you keep the piece: kingpin shows the reason to the person running the run`,
				`pieces: kingpin waits on no brief for piece 3; it waits on piece 2`,
			},
		},
		"done": {
			check: func(r Reply) []string { _, p := CheckDone(r, commits); return p },
			block: `{"status":"done","title":"feat: x","summary":["s"],"requirements":[{"requirement":"a","commits":["abc1"]}],"code_paths":1,"untested_paths":[]}`,
			want: []string{
				`summary: a list, where kingpin reads a string`,
				`done: no summary`,
				`requirements[1]: name the test that shows it, or give the reason it has none in no_test`,
			},
		},
		"fixed": {
			check: func(r Reply) []string { _, p := CheckFixed(r, []string{"R1-F1", "lint"}, commits); return p },
			block: `{"status":"fixed","fixes":[{"item":"R1-F1","commit":1234}]}`,
			want: []string{
				`fixes[1].commit: the number 1234, where kingpin reads a string`,
				`fixes: "R1-F1" has neither a commit nor a reason for rejecting it`,
				`fixes: no entry for "lint"`,
			},
		},
		"report": {
			check: func(r Reply) []string { _, p := CheckReport(r); return p },
			block: `{"status":"blocked","commits":"abc1"}`,
			want: []string{
				`commits: a string, where kingpin reads a list: ["..."]`,
				`blocked: no question`,
			},
		},
	} {
		if p := c.check(parse(t, "x\n```json\n"+c.block+"\n```")); !slices.Equal(p, c.want) {
			t.Errorf("%s: problems\n%q, want\n%q", name, p, c.want)
		}
	}
}

// A field kingpin does not read is named beside a problem, which it may
// explain, and is no problem of its own. On 2026-12-09 a lead whose session
// had compacted its history named each piece's fields "title" and "owner",
// and kingpin's correction said only that each had no piece and no "by".
func TestUnreadFieldsAreNamedBesideAProblem(t *testing.T) {
	ready := func(body string) Reply {
		return parse(t, "The plan.\n```json\n{\"status\":\"ready\","+body+"}\n```")
	}
	_, p := CheckReady(ready(`"plan":"x","work":[{"id":"W0","title":"the parser","owner":"sidekick"},`+
		`{"Piece":"the docs","BY":"lead","why":"one line"}]`), true)
	want := []string{
		`work[1]: no piece`,
		`work[1]: "by" must be "lead" or "sidekick", not ""`,
		`work[1]: kingpin does not read "id", "owner" or "title"; it reads "piece", "by" and "why"`,
		`ready: kingpin does not read "plan"; it reads "status", "work" and "decisions"`,
	}
	if !slices.Equal(p, want) {
		t.Errorf("problems\n%q, want\n%q", p, want)
	}
	s, p := CheckReady(ready(`"plan":"x","work":[{"piece":"the parser","by":"sidekick","owner":"me"}]`), true)
	if len(p) != 0 || len(s.Work) != 1 {
		t.Errorf("a valid status with fields kingpin does not read: %+v %v", s, p)
	}
}

// A problem that items of a list share is given once, naming the items, and
// each problem keeps the place where it first appears.
func TestFold(t *testing.T) {
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = fmt.Sprintf("work[%d]: no piece", i+1)
	}
	for _, c := range []struct {
		name     string
		in, want []string
	}{
		{"a run", nine, []string{"work[1] to work[9]: no piece"}},
		{"two", []string{"work[1]: x", "work[2]: x"}, []string{"work[1] and work[2]: x"}},
		{"runs and gaps", []string{"work[8]: x", "work[1]: x", "work[2]: x", "work[3]: x", "work[5]: x", "work[7]: x"},
			[]string{"work[1] to work[3], work[5], work[7] and work[8]: x"}},
		{"a field of each item", []string{"work[1].by: a list", "work[2].by: a list", "work[3].by: a list"},
			[]string{"work[1].by to work[3].by: a list"}},
		{"first places kept", []string{"work[1]: a", "decisions[1]: b", "work[2]: a", "done: c", "decisions[2]: b"},
			[]string{"work[1] and work[2]: a", "decisions[1] and decisions[2]: b", "done: c"}},
		{"different problems", []string{"work[1]: a", "work[2]: b", "work[3].by: a"},
			[]string{"work[1]: a", "work[2]: b", "work[3].by: a"}},
		{"the same problem twice", []string{"pieces: no piece 0", "pieces: no piece 0", "work[1]: a", "work[1]: a"},
			[]string{"pieces: no piece 0", "work[1]: a"}},
		{"no list item", []string{"findings[1] (high): name the trigger", "findings[2] (high): name the trigger"},
			[]string{"findings[1] (high): name the trigger", "findings[2] (high): name the trigger"}},
	} {
		if got := Fold(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: Fold\n%q, want\n%q", c.name, got, c.want)
		}
	}
}
