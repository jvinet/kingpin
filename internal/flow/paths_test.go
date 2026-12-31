package flow

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// pathsLines are the run's lines about the lead's Paths pass: its info lines
// and its warnings.
func pathsLines(w *world) (infos, warnings []string) {
	for _, e := range w.events {
		if !strings.HasPrefix(e.Text, "the lead's Paths pass: ") && !strings.HasPrefix(e.Text, "untested: ") {
			continue
		}
		switch e.Kind {
		case KindInfo:
			infos = append(infos, e.Text)
		case KindWarning:
			warnings = append(warnings, e.Text)
		}
	}
	return infos, warnings
}

// doneOnce replaces the lead's first done with one that reports paths as its
// Paths pass. The script answers a correction of it with its own done, which
// counts 3 code paths and leaves none untested.
func doneOnce(w *world, paths func(*status.DoneStatus)) {
	w.agent.override = func(role, prompt string) (string, bool, bool) {
		if role != profile.Lead || !strings.Contains(prompt, "## Step: Implement") {
			return "", false, false
		}
		ds := status.DoneStatus{Status: "done", Title: "feat: X", Summary: "Makes X work.",
			Requirements: []status.Requirement{{Requirement: "X works", Commits: []string{w.repo.commit("feat: implement X")}, Test: "TestX"}}}
		paths(&ds)
		return reply("Done.", ds), false, true
	}
}

// Implement asks the lead to report its Paths pass in done, and a done with
// no report is sent back, with the block that shows the report again.
func TestADoneWithNoPathsPassIsSentBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = map[int][]review.Finding{1: {}}
		doneOnce(w, func(*status.DoneStatus) {})
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 1 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		first := leadPrompt(t, w, "## Step: Implement")
		for _, want := range []string{
			"having no test, and report your Paths pass: the number of code paths, and each\npath you leave untested, with your reason. The reviewer ranks an untested path\n" +
				"med unless there is a reason it is no finding: for example, breaking the path\nchanges nothing a caller can observe, or no input reaches it. That its trigger\n" +
				"is unlikely is not a reason.\n\nThen end your turn with `done`:\n\n" + doneShape + "\n\n",
			"It shows the person\nrunning the run what your Paths pass found.",
		} {
			if !strings.Contains(first, want) {
				t.Errorf("Implement's prompt lacks %q:\n%s", want, first)
			}
		}
		sentBack := leadPrompt(t, w, "## kingpin could not accept your status")
		if want := "- done: no \"code_paths\" count: do the Paths pass over the whole diff, and give the number of new or changed code paths\n" +
			"- done: no \"untested_paths\" list: list every code path with no test that fails when it is broken, each with why, and give [] when every path has such a test\n" +
			"\n`done` ends this step, with this status block:\n\n" + doneShape + "\n\n" + replyReplaces; !strings.HasSuffix(sentBack, want) {
			t.Errorf("the correction of a done with no Paths pass:\n%s", sentBack)
		}
		infos, warnings := pathsLines(w)
		if want := []string{"the lead's Paths pass: 3 new or changed code paths, each with a test that fails when it is broken"}; !slices.Equal(infos, want) || len(warnings) != 0 {
			t.Errorf("the run's lines on the Paths pass: %q, warnings %q; want %q", infos, warnings, want)
		}
		if st.Done == nil || st.Done.CodePaths == nil || *st.Done.CodePaths != 3 || st.Done.Untested == nil {
			t.Errorf("run.json does not keep the Paths pass: %+v", st.Done)
		}
	})
}

// kingpin shows the person running the run what the lead's Paths pass found,
// as Implement ends. A path the lead leaves untested is a warning, with the
// lead's reason, and the warning says when a review would block on it.
func TestTheLeadsPathsPassIsShown(t *testing.T) {
	const blocks = "; a review ranks an untested path med, which blocks"
	untested := []status.Untested{
		{Path: "a.go", Line: 8, What: "the guard against\na nil map", Why: "no caller passes one"},
		{Path: "b.go", What: "the retry", Why: "it needs a live broker"},
	}
	lines := []string{"untested: a.go:8: the guard against a nil map (no caller passes one)", "untested: b.go: the retry (it needs a live broker)"}
	for _, c := range []struct {
		name     string
		blockOn  string
		paths    int
		untested []status.Untested
		infos    []string
		warnings []string
	}{
		{name: "every path tested", blockOn: "med", paths: 5,
			infos: []string{"the lead's Paths pass: 5 new or changed code paths, each with a test that fails when it is broken"}},
		{name: "one path", blockOn: "med", paths: 1,
			infos: []string{"the lead's Paths pass: 1 new or changed code path, with a test that fails when it is broken"}},
		{name: "no code path", blockOn: "med", paths: 0,
			infos: []string{"the lead's Paths pass: no new or changed code path"}},
		{name: "two untested, at the default gate", blockOn: "med", paths: 5, untested: untested,
			warnings: append([]string{"the lead's Paths pass: 5 new or changed code paths, 2 with no test that fails when it is broken" + blocks + " (--block-on med)"}, lines...)},
		{name: "two untested, at a gate below med", blockOn: "low", paths: 5, untested: untested,
			warnings: append([]string{"the lead's Paths pass: 5 new or changed code paths, 2 with no test that fails when it is broken" + blocks + " (--block-on low)"}, lines...)},
		{name: "two untested, at a gate above med", blockOn: "high", paths: 5, untested: untested,
			warnings: append([]string{"the lead's Paths pass: 5 new or changed code paths, 2 with no test that fails when it is broken"}, lines...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.findings = map[int][]review.Finding{1: {}}
				doneOnce(w, func(ds *status.DoneStatus) {
					ds.CodePaths, ds.Untested = new(c.paths), slices.Clone(c.untested)
					if ds.Untested == nil {
						ds.Untested = []status.Untested{}
					}
				})
				d := w.newRun(func(st *run.State) { st.Limits.BlockOn = c.blockOn })
				if st := mustLoop(t, w, d); st.Status != run.Ended {
					t.Fatalf("%s %q", st.Status, st.Reason)
				}
				if p := w.prompts[profile.Lead]; len(p) != 2 {
					t.Fatalf("the lead had %d turns, want Clarify's and Implement's", len(p))
				}
				infos, warnings := pathsLines(w)
				if !slices.Equal(infos, c.infos) || !slices.Equal(warnings, c.warnings) {
					t.Errorf("the run's lines on the Paths pass:\n%q\nwarnings\n%q\nwant\n%q\nwarnings\n%q", infos, warnings, c.infos, c.warnings)
				}
				// The lines are filed with Implement, the step they end.
				for _, e := range w.events {
					if strings.HasPrefix(e.Text, "the lead's Paths pass: ") && placeOf(e).step != StepImplement {
						t.Errorf("%q is filed at %+v", e.Text, placeOf(e))
					}
				}
			})
		})
	}
}

// reviewComments are the review comments kingpin posted, in order.
func reviewComments(w *world) []string {
	var out []string
	for _, c := range w.gh.comments {
		if strings.Contains(c.Body, "kind=review ") {
			out = append(out, c.Body)
		}
	}
	return out
}

// The lead that fixes a round's findings gets each untested path of a finding
// it fixes, listed under the finding, whose text may not name every one. It
// gets no other: not the paths of a finding below the gate, and not a path the
// reviewer says is no finding, which a fix does not test. The review comment
// lists them all, each with its finding or its reason, and so does the round's
// findings.json.
func TestAFixIsGivenThePathsOfItsFindings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		// The reviewer lists its low finding first: kingpin sorts the med one
		// ahead of it, so the untested paths' "finding": 2 is R1-F1.
		w.agent.findings = map[int][]review.Finding{
			1: {
				{Severity: "low", Path: "a.go", Line: 9, What: "nothing tests the log line"},
				{Severity: "med", Path: "a.go", Line: 3, What: "nothing tests an empty input", Trigger: "empty input", Consequence: "a regression there goes unseen"},
			},
			2: {},
		}
		w.agent.untested = map[int][]review.Untested{1: {
			{Path: "a.go", Line: 3, What: "the branch for an empty input", Finding: 2},
			{Path: "a.go", Line: 9, What: "the log line", Finding: 1},
			{Path: "a.go", Line: 10, What: "the log line's count", Finding: 1},
			{Path: "b.go", Line: 14, What: "the branch for\na nil list", Finding: 2},
			{Path: "a.go", Line: 20, What: "the guard against a closed channel", Why: "no caller\ncloses it"},
		}}
		d := w.newRun(nil)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Round != 2 {
			t.Fatalf("%s %q round %d", st.Status, st.Reason, st.Round)
		}
		fix := leadPrompt(t, w, "## Step: fix the review's findings")
		if want := "\n- R1-F1 [med] `a.go:3`: nothing tests an empty input Trigger: empty input Consequence: a regression there goes unseen\n" +
			"  The paths it says have no test:\n" +
			"  - `a.go:3`: the branch for an empty input\n" +
			"  - `b.go:14`: the branch for a nil list\n" +
			"\nThese findings rank below the gate:\n\n- R1-F2 [low] `a.go:9`: nothing tests the log line\n" +
			"\n" + review.FixRules("med") + "\n"; !strings.Contains(fix, want) {
			t.Errorf("the fix prompt does not list the paths of the finding it is for, and only those:\n%s", fix)
		}
		posted := reviewComments(w)
		if want := "\n### Untested paths\n\n" +
			"- `a.go:3`: the branch for an empty input: R1-F1 [med]\n" +
			"- `a.go:9`: the log line: R1-F2 [low]\n" +
			"- `a.go:10`: the log line's count: R1-F2 [low]\n" +
			"- `b.go:14`: the branch for a nil list: R1-F1 [med]\n" +
			"- `a.go:20`: the guard against a closed channel: not a finding: no caller closes it\n"; len(posted) != 2 || !strings.Contains(posted[0], want) {
			t.Errorf("round 1's review comment does not list the untested paths:\n%s", strings.Join(posted, "\n----\n"))
		}
		if len(posted) == 2 && (strings.Contains(posted[1], "Untested paths") || !strings.Contains(posted[1], "code paths 3 (untested 0);")) {
			t.Errorf("round 2's review, with no untested path:\n%s", posted[1])
		}
		var saved review.Reviewed
		if err := d.ReadJSON(filepath.Join(d.RoundDir(1), "findings.json"), &saved); err != nil {
			t.Fatal(err)
		}
		if f, ok := saved.FindingOf(saved.Untested[0]); len(saved.Untested) != 5 || !ok || f.ID != "R1-F1" {
			t.Errorf("findings.json: the untested paths %+v, the first's finding %+v", saved.Untested, f)
		}
	})
}

// A finding with no untested path, such as a bug, lists none. One with a single
// path lists it only when the path is at another place than the finding: at its
// own, the finding's line has said it.
func TestAFindingWithOneUntestedPathOrNone(t *testing.T) {
	const under = "  The paths it says have no test:\n"
	for _, c := range []struct {
		name  string
		paths []review.Untested
		want  string
	}{
		{name: "none", paths: []review.Untested{}},
		{name: "at the finding's place", paths: []review.Untested{{Path: "a.go", Line: 3, What: "the nil map", Finding: 1}}},
		{name: "on another line", paths: []review.Untested{{Path: "a.go", Line: 8, What: "the nil map", Finding: 1}},
			want: under + "  - `a.go:8`: the nil map\n"},
		{name: "in another file", paths: []review.Untested{{Path: "b.go", Line: 3, What: "the nil map", Finding: 1}},
			want: under + "  - `b.go:3`: the nil map\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.findings = map[int][]review.Finding{
					1: {{Severity: "med", Path: "a.go", Line: 3, What: "nothing tests a nil map", Trigger: "a nil map", Consequence: "a regression there goes unseen"}},
					2: {},
				}
				w.agent.untested = map[int][]review.Untested{1: c.paths}
				d := w.newRun(nil)
				if st := mustLoop(t, w, d); st.Status != run.Ended {
					t.Fatalf("%s %q", st.Status, st.Reason)
				}
				fix := leadPrompt(t, w, "## Step: fix the review's findings")
				if want := "Consequence: a regression there goes unseen\n" + c.want + "\n" + review.FixRules("med"); !strings.Contains(fix, want) {
					t.Errorf("the fix prompt lacks %q:\n%s", want, fix)
				}
			})
		})
	}
}
