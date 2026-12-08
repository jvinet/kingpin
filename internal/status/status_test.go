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
	if p := CheckDelegate(parse(t, "brief\n```json\n{\"status\":\"delegate\"}\n```"), false); len(p) != 1 {
		t.Fatalf("delegate with no sidekick: %v", p)
	}
	if p := CheckDelegate(parse(t, "```json\n{\"status\":\"delegate\"}\n```"), true); len(p) != 1 {
		t.Fatalf("delegate with no brief: %v", p)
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
