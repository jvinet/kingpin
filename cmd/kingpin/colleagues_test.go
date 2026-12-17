package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/colleagues"
	"github.com/jvinet/kingpin/internal/run"
)

func writeDiscussion(t *testing.T, reviews, threads, comments, opinions []map[string]any) {
	t.Helper()
	if reviews == nil {
		reviews = []map[string]any{}
	}
	if threads == nil {
		threads = []map[string]any{}
	}
	if comments == nil {
		comments = []map[string]any{}
	}
	if opinions == nil {
		opinions = []map[string]any{}
	}
	b, err := json.Marshal(map[string]any{
		"reviews":                  reviews,
		"reviewThreads":            threads,
		"comments":                 comments,
		"latestOpinionatedReviews": opinions,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("FAKE_STATE"), "discussion.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func botDiscussionComment(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{
		"id": "comment-bot", "url": "https://github.com/o/r/pull/1#issuecomment-bot",
		"body": "the bot's comment", "isMinimized": false, "authorAssociation": "NONE",
		"viewerDidAuthor": false, "at": time.Now().Add(-time.Hour).Format(time.RFC3339),
		"author": map[string]any{"__typename": "Bot", "login": "review-bot[bot]"},
	}
}

func shipReadyForColleagues(t *testing.T) (*run.Dir, *run.State, int, string) {
	t.Helper()
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s")
	dir, st := onlyRun(t)
	return dir, st, code, out
}

func TestColleaguesShipAndResumeConfig(t *testing.T) {
	newEnv(t)
	writeConfig(t, "colleagues:\n  bots: [review-bot]\n")
	writeDiscussion(t, nil, nil, []map[string]any{botDiscussionComment(t)}, nil)
	dir, st, code, out := shipReadyForColleagues(t)
	if code != 0 || st.Status != run.Ended || !st.Ready {
		t.Fatalf("ship: exit %d, %s ready %v: %s\n%s", code, st.Status, st.Ready, st.Reason, out)
	}
	rec, err := colleagues.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Items) != 1 || rec.Items[0].ID != "C1" || rec.Items[0].Author != "review-bot[bot]" {
		t.Fatalf("record items = %+v, want C1 by review-bot[bot]", rec.Items)
	}
	if !strings.Contains(out, "PEERS") || !strings.Contains(out, "C1 review-bot[bot]'s comment") {
		t.Errorf("the output lacks the PEERS line naming the bot:\n%s", out)
	}

	// A broken config: resume ends ready, warns with the whole warning, and
	// the record has no item.
	writeConfig(t, "colleagues: {botz: [x]}\n")
	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "none", "--message", "End the line with a full stop.")
	if code != 0 {
		t.Fatalf("resume: exit %d:\n%s", code, out)
	}
	st, err = dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != run.Ended || !st.Ready {
		t.Fatalf("after resume: %s ready %v: %s", st.Status, st.Ready, st.Reason)
	}
	if !strings.Contains(out, "kingpin: warning: ") ||
		!strings.Contains(out, "field botz not found in type profile.Colleagues") ||
		!strings.Contains(out, "; this loop runs without a notify command, and counts no bot's comments") {
		t.Errorf("resume lacks the whole config warning:\n%s", out)
	}
	rec, err = colleagues.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Items) != 0 {
		t.Errorf("record after a broken config has items: %+v", rec.Items)
	}
}

func TestColleaguesResumeReadsConfig(t *testing.T) {
	newEnv(t)
	writeDiscussion(t, nil, nil, []map[string]any{botDiscussionComment(t)}, nil)
	dir, st, code, out := shipReadyForColleagues(t)
	if code != 0 || st.Status != run.Ended || !st.Ready {
		t.Fatalf("ship: exit %d, %s ready %v: %s\n%s", code, st.Status, st.Ready, st.Reason, out)
	}
	if strings.Contains(out, "PEERS") {
		t.Errorf("a bot not named in the config gave a PEERS line:\n%s", out)
	}
	rec, err := colleagues.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Items) != 0 {
		t.Fatalf("record items = %+v, want none", rec.Items)
	}
	writeConfig(t, "colleagues:\n  bots: [review-bot]\n")
	code, out = kingpin(t, "resume", "--run", st.Code, "--fix", "none", "--message", "End the line with a full stop.")
	if code != 0 {
		t.Fatalf("resume: exit %d:\n%s", code, out)
	}
	rec, err = colleagues.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Items) != 1 || rec.Items[0].ID != "C1" || rec.Items[0].Author != "review-bot[bot]" {
		t.Errorf("record after resume = %+v, want C1 by review-bot[bot]", rec.Items)
	}
}

func TestColleaguesReviewCountsNamedBot(t *testing.T) {
	e := newEnv(t)
	writeConfig(t, "colleagues:\n  bots: [review-bot]\n")
	writeDiscussion(t, nil, nil, []map[string]any{botDiscussionComment(t)}, nil)
	dir, st, code, out := shipReadyForColleagues(t)
	if code != 0 || st.Status != run.Ended || !st.Ready {
		t.Fatalf("ship: exit %d, %s ready %v: %s\n%s", code, st.Status, st.Ready, st.Reason, out)
	}
	code, out = kingpin(t, "review", "1", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s")
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Fatalf("review: exit %d:\n%s\nclaude calls:\n%s\ngh calls:\n%s", code, out, claudeLog, ghLog)
	}
	ids, err := run.List(run.Root())
	if err != nil {
		t.Fatal(err)
	}
	var reviewDir *run.Dir
	var reviewState *run.State
	for _, id := range ids {
		d, err := run.Open(run.Root(), id)
		if err != nil {
			t.Fatal(err)
		}
		s, err := d.Load()
		if err != nil {
			t.Fatal(err)
		}
		if s.Kind == run.KindReview {
			reviewDir, reviewState = d, s
		}
	}
	if reviewDir == nil {
		t.Fatal("review opened no run")
	}
	if reviewState.Status != run.Ended || !reviewState.Ready {
		t.Fatalf("review run: %s ready %v: %s", reviewState.Status, reviewState.Ready, reviewState.Reason)
	}
	rec, err := colleagues.Load(reviewDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Items) != 1 || rec.Items[0].ID != "C1" || rec.Items[0].Author != "review-bot[bot]" {
		t.Errorf("review record = %+v, want C1 by review-bot[bot]", rec.Items)
	}
	_ = dir
}
