package flow

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// threePieces is a plan whose first and last pieces are the sidekick's.
var threePieces = []status.Piece{
	{Piece: "the parser, with its tests", By: status.BySidekick},
	{Piece: "the interface it fills", By: status.ByLead, Why: "it decides the shape"},
	{Piece: "the CLI flag, with its test", By: status.BySidekick},
}

// leadPrompt returns the lead's first prompt that holds every one of marks.
func leadPrompt(t *testing.T, w *world, marks ...string) string {
	t.Helper()
	for _, p := range w.prompts[profile.Lead] {
		if !slices.ContainsFunc(marks, func(m string) bool { return !strings.Contains(p, m) }) {
			return p
		}
	}
	t.Fatalf("no prompt of the lead holds %q", marks)
	return ""
}

// briefLines are the run's lines that send a brief to the sidekick.
func briefLines(w *world) []string {
	var lines []string
	for _, e := range w.events {
		if e.Kind == KindInfo && strings.HasPrefix(e.Text, "brief ") {
			lines = append(lines, e.Text)
		}
	}
	return lines
}

// In Implement, kingpin asks the lead for the brief of each piece its plan
// gives the sidekick, in the plan's order: the first prompt asks for the first
// one, each report asks for the next, and the report on the last one says
// that no piece is left.
func TestImplementAsksForEachSidekickPiece(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		w.agent.work = threePieces
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Tasks != 2 || st.OpenPieces != nil {
			t.Fatalf("%s %q tasks %d open %v", st.Status, st.Reason, st.Tasks, st.OpenPieces)
		}
		first := leadPrompt(t, w, "## Step: Implement")
		for _, want := range []string{
			"## Next: piece 1 of your plan, the sidekick's\n\nthe parser, with its tests\n\nWrite its brief",
			"name them all in its status,\nas in `\"pieces\": [1, 3]`.",
			`{"status": "keep", "why": "..."}`,
			"When no piece of your plan waits on a brief",
		} {
			if !strings.Contains(first, want) {
				t.Errorf("Implement's first prompt lacks %q:\n%s", want, first)
			}
		}
		if strings.Contains(first, "You can still end with") {
			t.Errorf("Implement's first prompt offers done while it asks for a brief:\n%s", first)
		}
		report1 := leadPrompt(t, w, "## The sidekick's report on brief 1")
		if want := "## Next: piece 3 of your plan, the sidekick's\n\nthe CLI flag, with its test\n\nWrite its brief"; !strings.Contains(report1, want) {
			t.Errorf("the report on brief 1 does not ask for piece 3:\n%s", report1)
		}
		report2 := leadPrompt(t, w, "## The sidekick's report on brief 2")
		if !strings.Contains(report2, "## Every piece of the plan is briefed or kept") || strings.Contains(report2, "## Next: piece") {
			t.Errorf("the report on the last piece does not say that every piece is briefed or kept:\n%s", report2)
		}
		want := []string{"brief 1 goes to the sidekick, for piece 1 of the plan (14 words)", "brief 2 goes to the sidekick, for piece 3 of the plan (14 words)"}
		if got := briefLines(w); !slices.Equal(got, want) {
			t.Errorf("brief lines %q, want %q", got, want)
		}
		if _, warnings := workEvents(t, w); len(warnings) != 0 {
			t.Errorf("a run that briefed every piece warns: %q", warnings)
		}
	})
}

// A lead that keeps a piece kingpin asked it to brief says why. The person
// running the run sees the decision and the reason as the turn ends, before
// the lead's next turn, and kingpin moves on to the next piece.
func TestAKeepIsShownAtOnceAndMovesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.work = []status.Piece{
			{Piece: "the parser", By: status.BySidekick},
			{Piece: "the CLI flag", By: status.BySidekick},
		}
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Tasks != 0 || st.OpenPieces != nil {
			t.Fatalf("%s %q tasks %d open %v", st.Status, st.Reason, st.Tasks, st.OpenPieces)
		}
		plan, warnings := workEvents(t, w)
		wantPlan := []string{"sidekick: 1. the parser", "sidekick: 2. the CLI flag",
			"lead: keeps piece 1 (a one-line change)", "lead: keeps piece 2 (a one-line change)"}
		if !slices.Equal(plan, wantPlan) {
			t.Errorf("plan lines\n%q, want\n%q", plan, wantPlan)
		}
		wantWarn := []string{"implement: implement ended with no brief to the sidekick (side): the lead did the implementation itself, though its plan gave the sidekick 2 pieces"}
		if !slices.Equal(warnings, wantWarn) {
			t.Errorf("warnings\n%q, want\n%q", warnings, wantWarn)
		}
		// Each keep line comes before any event of the lead's next turn.
		for i, e := range w.events {
			if e.Kind != KindPlan || !strings.HasPrefix(e.Text, "lead: keeps ") {
				continue
			}
			if j := slices.IndexFunc(w.events, func(n harness.Event) bool { return n.Role == profile.Lead && n.Turn > e.Turn }); j >= 0 && j < i {
				t.Errorf("%q, from turn %d, comes after an event of turn %d", e.Text, e.Turn, w.events[j].Turn)
			}
		}
		if p := leadPrompt(t, w, "## You keep piece 1"); !strings.Contains(p, "## Next: piece 2 of your plan, the sidekick's\n\nthe CLI flag") {
			t.Errorf("the prompt after the first keep does not ask for piece 2:\n%s", p)
		}
		if p := leadPrompt(t, w, "## You keep piece 2"); !strings.Contains(p, "## Every piece of the plan is briefed or kept") {
			t.Errorf("the prompt after the last keep does not say that every piece is briefed or kept:\n%s", p)
		}
	})
}

// Implement does not end while a piece the plan gives the sidekick is neither
// briefed nor kept: a done is sent back, naming the pieces, and a keep can
// name every piece at once.
func TestDoneWhileAPieceIsOpenIsSentBack(t *testing.T) {
	for _, c := range []struct {
		name    string
		work    []status.Piece
		problem string
		keep    []int
	}{
		{name: "one piece", work: []status.Piece{{Piece: "the parser", By: status.BySidekick}},
			problem: "done: your plan gives the sidekick piece 1 (the parser), and it is neither briefed nor kept"},
		{name: "two pieces", work: threePieces,
			problem: "done: your plan gives the sidekick pieces 1 and 3, which are neither briefed nor kept: write the brief for piece 1",
			keep:    []int{3, 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.work = c.work
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					switch {
					case role != profile.Lead:
					case strings.Contains(prompt, "## Step: Implement"):
						c := w.repo.commit("feat: all of it")
						return reply("Done.", status.DoneStatus{Status: "done", Title: "feat: X", Summary: "X.",
							Requirements: []status.Requirement{{Requirement: "X", Commits: []string{c}, Test: "TestX"}},
							CodePaths:    new(3), Untested: []status.Untested{}}), false, true
					case strings.Contains(prompt, "## kingpin could not accept your status"):
						return reply("I did them all.", status.KeepStatus{Status: "keep", Pieces: c.keep, Why: "done in my turn"}), false, true
					}
					return "", false, false
				}
				d := w.newRun(withSidekick)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || st.Tasks != 0 {
					t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
				}
				p := leadPrompt(t, w, "## kingpin could not accept your status")
				if !strings.Contains(p, c.problem) {
					t.Errorf("the correction lacks %q:\n%s", c.problem, p)
				}
				if strings.Contains(p, doneBlock) {
					t.Errorf("the correction shows done's block while done cannot end the step:\n%s", p)
				}
				plan, _ := workEvents(t, w)
				keeps := "lead: keeps piece 1 (done in my turn)"
				if c.keep != nil {
					keeps = "lead: keeps pieces 1 and 3 (done in my turn)"
				}
				if !slices.Contains(plan, keeps) {
					t.Errorf("plan lines %q lack %q", plan, keeps)
				}
			})
		})
	}
}

// A piece whose brief the sidekick reports blocked or failed stays open:
// kingpin asks for its brief again, and only a done report closes it.
func TestAnUnfinishedPieceIsAskedForAgain(t *testing.T) {
	for _, outcome := range []status.ReportStatus{
		{Status: status.Blocked, Question: "Which parser, the old or the new?"},
		{Status: status.Failed, Reason: "the tests do not build"},
	} {
		t.Run(outcome.Status, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.delegate = true
				w.agent.work = threePieces
				reported := false
				w.agent.override = func(role, _ string) (string, bool, bool) {
					if role == profile.Sidekick && !reported {
						reported = true
						return reply("I could not finish it.", outcome), false, true
					}
					return "", false, false
				}
				d := w.newRun(withSidekick)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || st.Tasks != 3 {
					t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
				}
				report1 := leadPrompt(t, w, "## The sidekick's report on brief 1: "+outcome.Status)
				if !strings.Contains(report1, "## Next: piece 1 of your plan, the sidekick's\n\nthe parser, with its tests\n\nYour last brief was for this piece, and the sidekick did not finish it.") {
					t.Errorf("the report on the unfinished brief does not ask for piece 1 again:\n%s", report1)
				}
				want := []string{
					"brief 1 goes to the sidekick, for piece 1 of the plan (14 words)",
					"brief 2 goes to the sidekick, for piece 1 of the plan (14 words)",
					"brief 3 goes to the sidekick, for piece 3 of the plan (14 words)",
				}
				if got := briefLines(w); !slices.Equal(got, want) {
					t.Errorf("brief lines\n%q, want\n%q", got, want)
				}
			})
		})
	}
}

// A brief can name the pieces it covers, in any order, and its done report
// closes every one of them.
func TestABriefCanNameItsPieces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		w.agent.work = threePieces
		named := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !named && strings.Contains(prompt, "## Step: Implement") {
				named = true
				w.agent.gave = true // the script's own brief is this one
				return reply("Brief: the flag and the parser, with their tests.", status.DelegateStatus{Status: "delegate", Pieces: []int{3, 1}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Tasks != 1 {
			t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
		}
		if got, want := briefLines(w), []string{"brief 1 goes to the sidekick, for pieces 1 and 3 of the plan (9 words)"}; !slices.Equal(got, want) {
			t.Errorf("brief lines %q, want %q", got, want)
		}
		if p := leadPrompt(t, w, "## The sidekick's report on brief 1"); !strings.Contains(p, "## Every piece of the plan is briefed or kept") {
			t.Errorf("a done report on both pieces leaves one open:\n%s", p)
		}
	})
}

// While kingpin asks for a piece's brief, a status the request does not take
// is sent back with the ones it does take: done is not one of them. A keep
// while no piece is open is sent back too.
func TestAStatusTheRequestDoesNotTakeIsSentBack(t *testing.T) {
	for _, c := range []struct {
		name    string
		work    []status.Piece
		reply   string
		problem string
	}{
		{name: "a fixed while kingpin asks for a piece", work: threePieces,
			reply:   reply("Fixed.", status.FixedStatus{Status: "fixed"}),
			problem: "the status \"fixed\" is not one this step takes: end with `delegate`, `keep` or `questions`"},
		{name: "a keep while no piece is open",
			work:    []status.Piece{{Piece: "X in a.go", By: status.ByLead, Why: "one line"}},
			reply:   reply("I keep it.", status.KeepStatus{Status: "keep", Why: "one line"}),
			problem: "the status \"keep\" is not one this step takes: end with `done`, `questions` or `delegate`"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.delegate = true
				w.agent.work = c.work
				sent := false
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					if role == profile.Lead && !sent && strings.Contains(prompt, "## Step: Implement") {
						sent = true
						return c.reply, false, true
					}
					return "", false, false
				}
				d := w.newRun(withSidekick)
				st := mustLoop(t, w, d)
				if st.Status != run.Ended {
					t.Fatalf("%s %q", st.Status, st.Reason)
				}
				if p := leadPrompt(t, w, "## kingpin could not accept your status"); !strings.Contains(p, c.problem) {
					t.Errorf("the correction lacks %q:\n%s", c.problem, p)
				}
			})
		})
	}
}

// The example of a status that names pieces names pieces kingpin waits on,
// and a plan that gives the sidekick a single piece has no such example.
func TestThePiecesExampleNamesOpenPieces(t *testing.T) {
	for _, c := range []struct {
		name string
		work []status.Piece
		want string // "" when there is no example
	}{
		{name: "two open pieces", work: threePieces, want: "`\"pieces\": [1, 3]`"},
		{name: "one open piece", work: []status.Piece{{Piece: "the parser", By: status.BySidekick}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.gh.checksFor = passing
				w.agent.delegate = true
				w.agent.work = c.work
				d := w.newRun(withSidekick)
				mustLoop(t, w, d)
				first := leadPrompt(t, w, "## Step: Implement")
				if got := strings.Contains(first, "can cover more than one piece"); got != (c.want != "") || !strings.Contains(first, c.want) {
					t.Errorf("want the example %q in Implement's first prompt:\n%s", c.want, first)
				}
			})
		})
	}
}

// A brief past --max-tasks is not run, and its piece stays open: the lead's
// prompt on resume still asks for the piece.
func TestMaxTasksKeepsThePieceOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		w.agent.work = threePieces
		d := w.newRun(func(st *run.State) {
			withSidekick(st)
			st.Limits.MaxTasks = 1
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.Contains(st.Reason, "past --max-tasks 1") || !slices.Equal(st.OpenPieces, []int{3}) {
			t.Fatalf("%s %q open %v", st.Status, st.Reason, st.OpenPieces)
		}
		for _, want := range []string{"Brief: implement piece 3", "## Next: piece 3 of your plan, the sidekick's"} {
			if !strings.Contains(st.LeadInput, want) {
				t.Errorf("the lead's prompt on resume lacks %q:\n%s", want, st.LeadInput)
			}
		}
	})
}

// Every request for a brief says where the brief goes and shows delegate's
// block: Implement's first prompt, the request again after an unfinished
// brief, and the request for the next piece. A session that compacts its
// history can lose the fixed part, which says it too.
func TestEveryRequestForABriefSaysWhereItGoes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		w.agent.work = threePieces
		reported := false
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Sidekick && !reported {
				reported = true
				return reply("I could not finish it.", status.ReportStatus{Status: status.Blocked, Question: "Which parser?"}), false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Tasks != 3 {
			t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
		}
		rule := "Put the whole brief in your reply's text, before the status block: kingpin\n" +
			"sends the sidekick that text, and nothing in the block.\n\n" +
			"```json\n{\"status\": \"delegate\"}\n```"
		for _, c := range []struct{ name, mark, ask string }{
			{"Implement's first prompt", "## Step: Implement", "## Next: piece 1 of your plan"},
			{"the request after an unfinished brief", "## The sidekick's report on brief 1: blocked", "## Next: piece 1 of your plan"},
			{"the request for the next piece", "## The sidekick's report on brief 2: done", "## Next: piece 3 of your plan"},
		} {
			p := leadPrompt(t, w, c.mark, c.ask)
			if ask := p[strings.Index(p, c.ask):]; !strings.Contains(ask, rule) {
				t.Errorf("%s does not say where the brief goes:\n%s", c.name, ask)
			}
		}
		if p := w.prompts[profile.Lead][0]; !strings.Contains(p, "kingpin sends the sidekick the text, and\n  nothing in the block.") {
			t.Errorf("the fixed part does not say where the brief goes:\n%s", p)
		}
	})
}

// A delegate whose block holds a field kingpin does not read is sent back,
// and the sidekick never gets its text. On 2026-12-09 a lead gave three
// briefs in a "brief" field, and the sidekick got only the line before each
// block. The correction says where the brief goes, and the corrected brief
// reaches the sidekick whole.
func TestABriefInTheStatusBlockIsSentBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		w.agent.work = threePieces
		const brief = "STEP 1. Write the parser in parse.go.\n\nSTEP 2. Test it: `go test ./...` must pass."
		sent := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			switch {
			case role != profile.Lead:
			case !sent && strings.Contains(prompt, "## Step: Implement"):
				sent = true
				return reply("Sending the parser's brief.", map[string]any{"status": "delegate", "pieces": []int{1}, "brief": brief}), false, true
			case strings.Contains(prompt, "## kingpin could not accept your status"):
				return reply(brief, status.DelegateStatus{Status: "delegate", Pieces: []int{1}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Tasks != 2 {
			t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
		}
		correction := leadPrompt(t, w, "## kingpin could not accept your status")
		for _, want := range []string{
			"- delegate: the sidekick gets your reply's text, before the status block, and nothing in the block: " +
				"write the whole brief in the reply's text, and end with `{\"status\": \"delegate\", \"pieces\": [1]}`\n",
			"- delegate: kingpin does not read \"brief\"; it reads \"status\" and \"pieces\"\n",
		} {
			if !strings.Contains(correction, want) {
				t.Errorf("the correction lacks %q:\n%s", want, correction)
			}
		}
		sidekick := w.prompts[profile.Sidekick]
		if !strings.Contains(sidekick[0], "## Brief 1, from your lead\n\n"+brief) {
			t.Errorf("the sidekick's first brief is not the corrected one:\n%s", sidekick[0])
		}
		for i, p := range sidekick {
			if strings.Contains(p, "Sending the parser's brief.") {
				t.Errorf("the sidekick's prompt %d holds the rejected reply's text:\n%s", i+1, p)
			}
		}
		want := []string{"brief 1 goes to the sidekick, for piece 1 of the plan (16 words)", "brief 2 goes to the sidekick, for piece 3 of the plan (14 words)"}
		if got := briefLines(w); !slices.Equal(got, want) {
			t.Errorf("brief lines\n%q, want\n%q", got, want)
		}
	})
}

// A delegate that is sent back for its block alone has to bring its brief
// again: kingpin sends the sidekick the text of the reply it accepts. On
// 2026-12-09 a lead ended a brief of 1,955 words with a block whose "pieces"
// held strings. The correction did not say where a brief goes, the lead
// answered "The brief above is unchanged." with the corrected block, and that
// sentence was the brief the sidekick got. The correction now says that the
// sidekick has seen none of the brief and asks for all of it again, and it no
// longer ends with a bare "Do not redo work that is done".
func TestACorrectedDelegateIsAskedForItsBriefAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.delegate = true
		w.agent.work = threePieces
		const brief = "STEP 1. Write the parser in parse.go.\n\nSTEP 2. Test it: `go test ./...` must pass."
		sent := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			switch {
			case role != profile.Lead:
			case !sent && strings.Contains(prompt, "## Step: Implement"):
				sent = true
				return reply(brief, map[string]any{"status": "delegate", "pieces": []string{"the parser"}}), false, true
			case strings.Contains(prompt, "## kingpin could not accept your status"):
				return reply(brief, status.DelegateStatus{Status: "delegate", Pieces: []int{1}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || st.Tasks != 2 {
			t.Fatalf("%s %q tasks %d", st.Status, st.Reason, st.Tasks)
		}
		correction := leadPrompt(t, w, "## kingpin could not accept your status")
		for _, want := range []string{
			"- pieces[1]: a string, where kingpin reads a whole number\n",
			"\n\nkingpin sends the sidekick the text of the reply it accepts, and it did not\n" +
				"accept your last one: the sidekick has seen none of that brief. Write the whole\n" +
				"brief again in this reply, before the corrected status block.\n\n" +
				"Do not redo work that is done. Reply again: kingpin reads this reply in place\n" +
				"of the one it sent back, its text as well as its status.",
		} {
			if !strings.Contains(correction, want) {
				t.Errorf("the correction lacks %q:\n%s", want, correction)
			}
		}
		if sidekick := w.prompts[profile.Sidekick]; !strings.Contains(sidekick[0], "## Brief 1, from your lead\n\n"+brief) {
			t.Errorf("the sidekick's first brief is not the corrected reply's text:\n%s", sidekick[0])
		}
	})
}

// The line that sends a brief counts its words, so that a person sees a brief
// of a line or two for what it is: in Implement beside the pieces it covers,
// as the tests above show, and in any other step on its own.
func TestTheBriefLineCountsItsWords(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.work = []status.Piece{{Piece: "X in a.go", By: status.ByLead, Why: "one line"}}
		read := false
		w.agent.override = func(role, _ string) (string, bool, bool) {
			if role == profile.Lead && !read {
				read = true
				return reply("Survey.", map[string]string{"status": "delegate"}), false, true
			}
			return "", false, false
		}
		d := w.newRun(withSidekick)
		if st := mustLoop(t, w, d); st.Status != run.Ended {
			t.Fatalf("%s %q", st.Status, st.Reason)
		}
		if got, want := briefLines(w), []string{"brief 1 goes to the sidekick (1 word)"}; !slices.Equal(got, want) {
			t.Errorf("brief lines %q, want %q", got, want)
		}
	})
}
