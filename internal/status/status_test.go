package status

import (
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
		`{"requirement":"b","commits":[],"no_test":"docs only"}]}`+"\n```")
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
