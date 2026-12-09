package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
	"github.com/pinpredict/kingpin/internal/status"
)

func TestWatchColorsOnlyWhenTold(t *testing.T) {
	dir, err := run.Create(t.TempDir(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.Event(harness.Event{Kind: flow.KindStep, Text: flow.StepSetup}); err != nil {
		t.Fatal(err)
	}
	for _, color := range []bool{false, true} {
		var out bytes.Buffer
		follow(context.Background(), dir, &out, "", 0, color, false, time.Millisecond)
		if !strings.Contains(out.String(), "setup") {
			t.Fatalf("watch printed %q", out.String())
		}
		if got := strings.Contains(out.String(), "\x1b["); got != color {
			t.Errorf("color %v: styles printed %v: %q", color, got, out.String())
		}
	}
}

// waitingOnASet makes a run that waits on question set 2, which the lead's
// reply in turn 2 asked, with the set's event last in its events.
func waitingOnASet(t *testing.T) *run.Dir {
	t.Helper()
	dir, err := run.Create(t.TempDir(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	qs := []status.Question{{Question: "Which store?", Options: []string{"postgres", "sqlite"}, Recommended: "A", Recommendation: "it is there", Cost: status.Cheap}}
	p := &run.Pending{N: 2, Questions: qs}
	if err := dir.Save(&run.State{ID: "r-1", Status: run.Waiting, Waiting: p}); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteJSON(filepath.Join(dir.QuestionsDir(2), "questions.json"), qs); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir.TurnDir(2), 0o700); err != nil {
		t.Fatal(err)
	}
	reply := "I read the issue.\n\n```json\n{\"status\":\"questions\"}\n```"
	if err := os.WriteFile(filepath.Join(dir.TurnDir(2), "reply.md"), []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dir.Event(harness.Event{Kind: flow.KindQuestions, Role: profile.Lead, Text: flow.RenderQuestions(p), Questions: 2}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// kingpin watch shows the reply that asked a question set before its
// questions, as the console does.
func TestWatchShowsTheReplyBeforeTheQuestions(t *testing.T) {
	dir := waitingOnASet(t)
	var out bytes.Buffer
	follow(context.Background(), dir, &out, "", 0, false, false, time.Millisecond)
	if got := out.String(); !strings.Contains(got, "the lead asks:\n    │ I read the issue.\n\n    1. Which store?\n       A. postgres\n") {
		t.Errorf("watch printed:\n%s", got)
	}
}

// kingpin status shows a question set's event as its first line, not its
// questions: a value with lines of its own would break the status's
// columns. The questions follow the columns, wrapped to the width.
func TestStatusShowsAQuestionSetInOneLine(t *testing.T) {
	dir := waitingOnASet(t)
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	showRun(&out, dir, st, console.Plain, 24)
	got := out.String()
	if !regexp.MustCompile(`\nlast +[0-9:]+ lead +ASK +the lead asks \(.*\)\nwaiting `).MatchString(got) {
		t.Errorf("the last row is not one line before the waiting row:\n%s", got)
	}
	if !strings.Contains(got, "\nThe lead asks:\n1. Which store?\n   A. postgres\n   B. sqlite\n   Recommended: A — it\n   is there\n") {
		t.Errorf("the questions are not wrapped to 24 columns:\n%s", got)
	}
}
