package flow

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

// Each option is a line of its own under its letter, without a label the
// lead gave it; the recommendation names its option by the letter, or is
// the lead's answer when it names none; a question's paragraphs stay apart;
// and a blank line comes between two questions.
func TestRenderQuestions(t *testing.T) {
	p := &run.Pending{N: 1, Questions: []status.Question{
		{Question: "Which store\nshould the cache use?\n\nIt is read on every request.", Options: []string{"postgres", "(b) sqlite"},
			Recommended: "B", Recommendation: "it is there", Cost: status.Cheap, Why: "a rewrite"},
		{Question: "Which flag?", Options: []string{"on", "off"}, Recommendation: "A: nothing reads it yet", Cost: status.Expensive,
			Why: "it ships to prd."},
		{Question: "Which code?", Recommendation: "401", Cost: status.Cheap},
	}, Auto: []*run.Answer{nil, nil, {Answer: "401", Default: true}}}
	want := `1. Which store should the cache use?
   It is read on every request.
   A. postgres
   B. sqlite
   Recommended: B — it is there
   A wrong guess is cheap to undo: a rewrite.

2. Which flag?
   A. on
   B. off
   Recommended: A — nothing reads it yet
   A wrong guess is expensive to undo: it ships to prd.

3. Which code?
   Recommended: 401
   A wrong guess is cheap to undo.
   Unattended: kingpin took the recommendation.`
	if got := RenderQuestions(p); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// From question 10, a question's lines hang under its wider number.
	p = &run.Pending{N: 1}
	for range 10 {
		p.Questions = append(p.Questions, status.Question{Question: "Q?\n\nMore.", Recommendation: "r", Cost: status.Cheap})
	}
	got := RenderQuestions(p)
	if want := "10. Q?\n    More.\n    Recommended: r\n"; !strings.Contains(got, want) {
		t.Errorf("question 10 lacks %q:\n%s", want, got)
	}
}

// A question set's events name the set, and a reader of the set gets its
// questions, the answers kingpin took itself in an unattended run, and the
// text of the reply that asked, which the questions refer to.
func TestLoadQuestions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.question = status.Cheap
		d := w.newRun(func(st *run.State) { st.Unattended = true })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		var sets []int
		for _, e := range w.events {
			if e.Kind == KindAnswers || e.Kind == KindQuestions {
				sets = append(sets, e.Questions)
			}
			// No person answered: the view must not show the set's
			// answers as a person's.
			if e.Kind == KindAnswers && e.Tool != AnsweredByKingpin {
				t.Errorf("the answers event says %q answered, want %q", e.Tool, AnsweredByKingpin)
			}
		}
		// Unattended, the one question is cheap: it is answered at once,
		// and never shown.
		if !slices.Equal(sets, []int{1}) {
			t.Fatalf("the question sets of the answers and questions events: %v", sets)
		}
		set, err := LoadQuestions(d, 1)
		if err != nil {
			t.Fatal(err)
		}
		if set.Reply != "I need one decision." {
			t.Errorf("the reply: %q", set.Reply)
		}
		if len(set.Pending.Questions) != 1 || set.Pending.Questions[0].Question != "Which way?" {
			t.Errorf("the questions: %+v", set.Pending.Questions)
		}
		if len(set.Pending.Auto) != 1 || set.Pending.Auto[0] == nil {
			t.Errorf("kingpin's own answers: %+v", set.Pending.Auto)
		}
		// kingpin answered the whole set: it is answered, with no answer of
		// a person's, and its question took the recommendation.
		if !set.Answered || set.Answers != nil {
			t.Errorf("answered %v, a person's answers %+v", set.Answered, set.Answers)
		}
		if a := set.Answer(0); !a.Default || a.Answer != "a" {
			t.Errorf("the answer to question 1: %+v", a)
		}
		// Before its answers, a set is not answered.
		if err := os.Remove(filepath.Join(d.QuestionsDir(1), "answers.json")); err != nil {
			t.Fatal(err)
		}
		if set, err := LoadQuestions(d, 1); err != nil || set.Answered {
			t.Errorf("without answers.json: %+v, %v", set, err)
		}
		// Attended, there is no auto.json, and the questions still load.
		if err := os.Remove(filepath.Join(d.QuestionsDir(1), "auto.json")); err != nil {
			t.Fatal(err)
		}
		if set, err := LoadQuestions(d, 1); err != nil || set.Pending.Auto != nil {
			t.Errorf("without auto.json: %+v, %v", set, err)
		}
		if _, err := LoadQuestions(d, 2); err == nil {
			t.Error("a set that was never asked loads")
		}
	})
}

// The questions event of a set that waits names the set, as its answers
// event does, and the answers event says a person answered.
func TestQuestionsEventsNameTheSet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.question = status.Expensive
		d := w.newRun(nil)
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		n := w.state(d).Waiting.N
		if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: n, Answers: []run.Answer{{Answer: "b"}}}); err != nil {
			t.Fatal(err)
		}
		if st := <-done; st.Status != run.Ended {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		var got []string
		for _, e := range w.events {
			if e.Kind == KindAnswers || e.Kind == KindQuestions {
				if e.Questions != n || e.Role != profile.Lead {
					t.Errorf("%s event: set %d, role %q; want set %d, the lead", e.Kind, e.Questions, e.Role, n)
				}
				if e.Kind == KindAnswers && e.Tool != AnsweredByPerson {
					t.Errorf("the answers event says %q answered, want %q", e.Tool, AnsweredByPerson)
				}
				got = append(got, e.Kind)
			}
		}
		if !slices.Equal(got, []string{KindQuestions, KindAnswers}) {
			t.Errorf("events %v", got)
		}
	})
}
