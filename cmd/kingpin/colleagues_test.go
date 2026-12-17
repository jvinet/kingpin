package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/colleagues"
	"github.com/jvinet/kingpin/internal/flow"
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
	if !regexp.MustCompile(`(?m)^kingpin: warning: [^\n]*(?:\n[^\n]*)*; this loop runs without a notify command, and counts no bot's comments$`).MatchString(out) ||
		!strings.Contains(out, "field botz not found in type profile.Colleagues") {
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

func memberNode(id, login, url, body string, at time.Time) map[string]any {
	return map[string]any{
		"id": id, "url": url, "body": body, "state": "SUBMITTED",
		"isMinimized": false, "authorAssociation": "MEMBER", "viewerDidAuthor": false,
		"at":     at.Format(time.RFC3339),
		"author": map[string]any{"__typename": "User", "login": login},
	}
}

func reviewNode(id, login, url, body string, at time.Time) map[string]any {
	m := memberNode(id, login, url, body, at)
	m["state"] = "CHANGES_REQUESTED"
	return m
}

func threadNode(id, path string, line int, comments ...map[string]any) map[string]any {
	return map[string]any{
		"id": id, "isResolved": false, "isOutdated": false, "path": path, "line": line,
		"comments": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
			"nodes":    comments,
		},
	}
}

func lineContaining(out, sub string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

func TestColleaguesShipToReadyWithComments(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	const bobWords, carolWords = "BOB-UNIQUE-TEXT", "CAROL-UNIQUE-TEXT"
	bob := memberNode("comment-bob", "bob", "https://github.com/o/r/pull/1#discussion_r1", bobWords, now.Add(-2*time.Hour))
	carol := reviewNode("review-carol", "carol", "https://github.com/o/r/pull/1#pullrequestreview-1", carolWords, now.Add(-time.Hour))
	writeDiscussion(t, []map[string]any{carol}, []map[string]any{threadNode("thread-bob", "feature.txt", 1, bob)}, nil, []map[string]any{carol})

	dir, st, code, out := shipReadyForColleagues(t)
	if code != 0 || st.Status != run.Ended || !st.Ready {
		t.Fatalf("ship: exit %d, %s ready %v: %s\n%s", code, st.Status, st.Ready, st.Reason, out)
	}
	peersLine := lineContaining(out, "PEERS")
	if peersLine == "" || !strings.Contains(peersLine, "C1 bob feature.txt:1") || !strings.Contains(peersLine, "C2 carol's review") {
		t.Errorf("PEERS line does not name both:\n%s", out)
	}
	verdictAt := strings.Index(out, "round 1: ready-to-merge")
	peersAt := strings.Index(out, "PEERS")
	outcomeAt := strings.Index(out, "kingpin: ready to merge: ")
	reportAt := strings.Index(out, "kingpin: 2 comments from colleagues are unanswered, and carol's review requests changes (read ")
	usageAt := regexp.MustCompile(`(?m)^lead\s+`).FindStringIndex(out)
	if verdictAt < 0 || peersAt < 0 || outcomeAt < 0 || reportAt < 0 || usageAt == nil {
		t.Fatalf("output lacks an expected part (verdict %d, PEERS %d, outcome %d, report %d, usage %v):\n%s",
			verdictAt, peersAt, outcomeAt, reportAt, usageAt, out)
	}
	if verdictAt >= peersAt || peersAt >= outcomeAt || outcomeAt >= reportAt || reportAt >= usageAt[0] {
		t.Errorf("output order: verdict %d, PEERS %d, outcome %d, report %d, usage %d\n%s",
			verdictAt, peersAt, outcomeAt, reportAt, usageAt[0], out)
	}
	reportLine := lineContaining(out, "kingpin: 2 comments from colleagues are unanswered")
	if !strings.HasSuffix(strings.TrimSpace(reportLine), "): https://github.com/o/r/pull/1") {
		t.Errorf("report line = %q", reportLine)
	}
	if !regexp.MustCompile(`(?m)^kingpin: 2 comments from colleagues are unanswered, and carol's review requests changes \(read `).MatchString(out) {
		t.Errorf("the colleagues report line does not start a line:\n%s", out)
	}

	code, statusOut := kingpin(t, "status", "--run", st.Code)
	statusRow := lineContaining(statusOut, "colleagues ")
	if code != 0 || !strings.Contains(statusRow, "2 unanswered \u00b7 1 requests changes, read ") ||
		!strings.HasSuffix(strings.TrimSpace(statusRow), " ago") {
		t.Errorf("status (exit %d) lacks the colleagues row:\n%s", code, statusOut)
	}
	code, watchOut := kingpin(t, "watch", "--run", st.Code, "--plain", "--no-follow")
	if code != 0 || !strings.Contains(watchOut, "PEERS") || !strings.Contains(watchOut, "C1 bob feature.txt:1") || !strings.Contains(watchOut, "C2 carol's review") {
		t.Errorf("watch (exit %d) lacks the PEERS line:\n%s", code, watchOut)
	}

	for n := 1; n <= st.Turns; n++ {
		prompt, err := os.ReadFile(filepath.Join(dir.TurnDir(n), "prompt.md"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(prompt), bobWords) || strings.Contains(string(prompt), carolWords) {
			t.Errorf("turn %d's prompt carries a colleague's words:\n%s", n, prompt)
		}
	}
	if log, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log")); strings.Contains(string(log), bobWords) || strings.Contains(string(log), carolWords) {
		t.Errorf("claude.log carries a colleague's words:\n%s", log)
	}
	gh := loadGHFrom(t, e)
	for _, cs := range gh.Comments {
		for _, c := range cs {
			if strings.Contains(c.Body, bobWords) || strings.Contains(c.Body, carolWords) {
				t.Errorf("a GitHub comment carries a colleague's words: %q", c.Body)
			}
		}
	}
	if body := gh.PRs[0].Body; strings.Contains(body, bobWords) || strings.Contains(body, carolWords) {
		t.Errorf("the PR body carries a colleague's words:\n%s", body)
	}
}

func TestColleaguesNoControlCharacterInOutput(t *testing.T) {
	newEnv(t)
	now := time.Now()
	esc := "\x1b[31m"
	bob := memberNode("bob-"+esc, "bo"+esc+"b", "https://github.com/o/r/pull/1#discussion_"+esc+"1", "thread "+esc+" text", now.Add(-2*time.Hour))
	carol := reviewNode("carol-1", "carol", "https://github.com/o/r/pull/1#pullrequestreview-1", "needs work", now.Add(-time.Hour))
	writeDiscussion(t, []map[string]any{carol}, []map[string]any{threadNode("T1", "fea"+esc+"ture.txt", 1, bob)}, nil, []map[string]any{carol})

	_, st, code, out := shipReadyForColleagues(t)
	if code != 0 || st.Status != run.Ended || !st.Ready {
		t.Fatalf("ship: exit %d, %s ready %v: %s\n%q", code, st.Status, st.Ready, st.Reason, out)
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("ship output carries ESC: %q", out)
	}
	code, statusOut := kingpin(t, "status", "--run", st.Code)
	if code != 0 || strings.Contains(statusOut, "\x1b") {
		t.Errorf("status (exit %d) carries ESC: %q", code, statusOut)
	}
	code, watchOut := kingpin(t, "watch", "--run", st.Code, "--plain", "--no-follow")
	if code != 0 || strings.Contains(watchOut, "\x1b") {
		t.Errorf("watch (exit %d) carries ESC: %q", code, watchOut)
	}
}

func TestColleaguesLine(t *testing.T) {
	when := time.Now().Add(-5 * time.Minute)
	outstanding := colleagues.Record{
		At: when,
		Items: []colleagues.Item{
			{ID: "C1", Kind: colleagues.KindThread, Author: "bob", Place: "a.go:1", Unanswered: true},
			{ID: "C3", Kind: colleagues.KindReview, Author: "bob", Unanswered: true},
		},
		Requests: []colleagues.Request{{Author: "carol", URL: "u"}},
	}
	one := colleagues.Record{
		At: when,
		Items: []colleagues.Item{
			{ID: "C1", Kind: colleagues.KindComment, Author: "bob", Unanswered: true},
		},
	}
	save := func(t *testing.T, d *run.Dir, rec colleagues.Record) {
		t.Helper()
		if err := rec.Save(d); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, d *run.Dir, st *run.State)
		want  string
	}{
		{
			name: "no PR",
			setup: func(t *testing.T, d *run.Dir, st *run.State) {
				save(t, d, outstanding)
				st.PR = nil
			},
			want: "",
		},
		{
			name: "a PR and no record",
			want: "",
		},
		{
			name: "a record with only answered items",
			setup: func(t *testing.T, d *run.Dir, _ *run.State) {
				save(t, d, colleagues.Record{At: when, Items: []colleagues.Item{
					{ID: "C1", Kind: colleagues.KindComment, Author: "bob", Unanswered: false},
				}})
			},
			want: "",
		},
		{
			name: "a record that is not JSON",
			setup: func(t *testing.T, d *run.Dir, _ *run.State) {
				if err := d.WriteFile("colleagues.json", []byte("not json")); err != nil {
					t.Fatal(err)
				}
			},
			want: "",
		},
		{
			name: "a record that stops parsing at ids",
			setup: func(t *testing.T, d *run.Dir, _ *run.State) {
				raw := []byte(`{"at":"2026-12-16T12:00:00Z","items":[{"id":"C1","kind":"comment","unanswered":true}],"ids":"wrong"}`)
				if err := d.WriteFile("colleagues.json", raw); err != nil {
					t.Fatal(err)
				}
			},
			want: "",
		},
		{
			name: "outstanding items and requests",
			setup: func(t *testing.T, d *run.Dir, _ *run.State) {
				save(t, d, outstanding)
			},
			want: "2 comments from colleagues are unanswered, and carol's review requests changes (read 5m ago): https://github.com/o/r/pull/7",
		},
		{
			name: "one unanswered item",
			setup: func(t *testing.T, d *run.Dir, _ *run.State) {
				save(t, d, one)
			},
			want: "1 comment from a colleague is unanswered (read 5m ago): https://github.com/o/r/pull/7",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, st := statusRun(t)
			if c.setup != nil {
				c.setup(t, d, st)
			}
			if got := colleaguesLine(d, st); got != c.want {
				t.Errorf("colleaguesLine = %q, want %q", got, c.want)
			}
		})
	}
}

func TestColleaguesFailedReadAtExit(t *testing.T) {
	e := newEnv(t)
	if err := os.WriteFile(filepath.Join(e.fakes, "discussion.err"), []byte("gh: Something went wrong"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, st, code, out := shipReadyForColleagues(t)
	if code != 0 || st.Status != run.Ended || !st.Ready {
		t.Fatalf("ship: exit %d, %s ready %v: %s\n%s", code, st.Status, st.Ready, st.Reason, out)
	}
	want := "reading colleagues' comments on https://github.com/o/r/pull/1: gh api graphql: exit status 1: gh: Something went wrong; no verdict depends on them, and the last record stays"
	evs, err := dir.Events()
	if err != nil {
		t.Fatal(err)
	}
	var warnings []string
	for _, ev := range evs {
		if ev.Kind == flow.KindWarning {
			warnings = append(warnings, ev.Text)
		}
	}
	if len(warnings) != 1 || warnings[0] != want {
		t.Errorf("warnings = %q, want [%q]", warnings, want)
	}
	if !strings.Contains(out, "WARN") || !strings.Contains(out, "reading colleagues' comments on https://github.com/o/r/pull/1: gh api graphql: exit status 1: gh: Something went wrong") {
		t.Errorf("output lacks the WARN line:\n%s", out)
	}
	if strings.Contains(out, "comments from colleagues are unanswered") {
		t.Errorf("a failed read printed a report line:\n%s", out)
	}
	if regexp.MustCompile(`(?m)^kingpin:\s*$`).FindStringIndex(out) != nil {
		t.Errorf("a failed read printed an empty kingpin line:\n%s", out)
	}
	code, statusOut := kingpin(t, "status", "--run", st.Code)
	if code != 0 || regexp.MustCompile(`(?m)^colleagues\s`).MatchString(statusOut) {
		t.Errorf("status (exit %d) shows a colleagues row:\n%s", code, statusOut)
	}
}

func TestColleaguesReviewCountsNamedBot(t *testing.T) {
	e := newEnv(t)
	writeConfig(t, "colleagues:\n  bots: [review-bot]\n")
	writeDiscussion(t, nil, nil, []map[string]any{botDiscussionComment(t)}, nil)
	_, st, code, out := shipReadyForColleagues(t)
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
}
