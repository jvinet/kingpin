package flow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/colleagues"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/run"
)

func discussionRemark(id, login string, at time.Time) github.Remark {
	return github.Remark{
		ID: id, URL: "https://github.com/o/r/" + id, Body: "body " + id,
		Association: "MEMBER", At: at,
		Author: &github.Author{Type: "User", Login: login},
	}
}

func personDiscussionRemark(id string, at time.Time) github.Remark {
	r := discussionRemark(id, "me", at)
	r.Mine = true
	return r
}

func withReadyRun(t *testing.T, setup func(t *testing.T, w *world, d *run.Dir), check func(t *testing.T, w *world, d *run.Dir, st *run.State)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.gh.checksFor = passing
		w.agent.findings = belowTheGate
		d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 2 })
		if setup != nil {
			setup(t, w, d)
		}
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 {
			t.Fatalf("the run is %s in round %d (ready %v): %s", st.Status, st.Round, st.Ready, st.Reason)
		}
		check(t, w, d, st)
	})
}

type readySnapshot struct {
	Status     string
	Ready      bool
	Round      int
	Verdict    string
	Reason     string
	Verdicts   []string
	Colleagues []harness.Event
	Events     []harness.Event
	Markers    map[string]int
	Record     colleagues.Record
	PRURL      string
}

func snapshotBase(t *testing.T, w *world, d *run.Dir, st *run.State) readySnapshot {
	t.Helper()
	evs, err := d.Events()
	if err != nil {
		t.Fatal(err)
	}
	s := readySnapshot{
		Status: st.Status, Ready: st.Ready, Round: st.Round, Verdict: st.Verdict, Reason: st.Reason,
		Events: evs, Markers: w.gh.markers(), PRURL: w.gh.prs[0].URL,
	}
	for _, e := range evs {
		switch e.Kind {
		case KindVerdict:
			s.Verdicts = append(s.Verdicts, e.Text)
		case KindColleagues:
			s.Colleagues = append(s.Colleagues, e)
		}
	}
	return s
}

func snapshotReady(t *testing.T, w *world, d *run.Dir, st *run.State) readySnapshot {
	t.Helper()
	s := snapshotBase(t, w, d, st)
	rec, err := colleagues.Load(d)
	if err != nil {
		t.Fatal(err)
	}
	s.Record = rec
	return s
}

func TestColleaguesEventWithEachVerdict(t *testing.T) {
	var base, with readySnapshot
	withReadyRun(t, nil, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		base = snapshotReady(t, w, d, st)
	})
	withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
		now := time.Now()
		bob := discussionRemark("bob", "bob", now.Add(-2*time.Hour))
		bob.Body = "please look at this line"
		bob.State = "SUBMITTED"
		bob.URL = "https://github.com/o/r/pull/6#discussion_r1"
		carol := discussionRemark("carol", "carol", now.Add(-time.Hour))
		carol.Body = "this needs work"
		carol.State = "CHANGES_REQUESTED"
		carol.URL = "https://github.com/o/r/pull/6#pullrequestreview-1"
		w.gh.discussion = github.Discussion{
			Threads:  []github.Thread{{ID: "T1", Path: "a.go", Line: 1, Comments: []github.Remark{bob}}},
			Reviews:  []github.Remark{carol},
			Opinions: []github.Remark{carol},
		}
	}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		with = snapshotReady(t, w, d, st)
		b, err := d.ReadFile("events.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"kind":"colleagues"`) {
			t.Errorf("events.jsonl lacks the raw colleagues kind:\n%s", b)
		}
	})

	if base.Status != with.Status || base.Ready != with.Ready || base.Round != with.Round ||
		base.Verdict != with.Verdict || base.Reason != with.Reason {
		t.Errorf("verdict changed: base %+v, with colleagues %+v", base, with)
	}
	if !slices.Equal(base.Verdicts, with.Verdicts) {
		t.Errorf("verdict events changed:\n base %q\n with %q", base.Verdicts, with.Verdicts)
	}
	if !maps.Equal(base.Markers, with.Markers) {
		t.Errorf("comment markers changed: base %v, with %v", base.Markers, with.Markers)
	}
	if len(with.Colleagues) != 2 {
		t.Fatalf("%d colleagues events, want 2:\n%+v", len(with.Colleagues), with.Colleagues)
	}
	verdicts := 0
	for i, e := range with.Events {
		if e.Kind != KindVerdict {
			continue
		}
		verdicts++
		if i+1 >= len(with.Events) || with.Events[i+1].Kind != KindColleagues {
			t.Errorf("verdict event %d is not followed by a colleagues event", i)
			continue
		}
		ce := with.Events[i+1]
		if ce.Step != StepReview || ce.Round != e.Round {
			t.Errorf("colleagues event %q filed at %s round %d, want review round %d", ce.Text, ce.Step, ce.Round, e.Round)
		}
	}
	if verdicts != 2 {
		t.Errorf("%d verdict events, want 2", verdicts)
	}
	wantFirst := "2 unanswered: C1 bob a.go:1, C2 carol's review; carol requests changes"
	if lines := strings.Split(with.Colleagues[0].Text, "\n"); lines[0] != wantFirst {
		t.Errorf("first line = %q, want %q", lines[0], wantFirst)
	}
	for _, ce := range with.Colleagues {
		if ce.Text != with.Record.Text() {
			t.Errorf("event text %q is not the record's Text() %q", ce.Text, with.Record.Text())
		}
	}
	if len(with.Record.Items) != 2 {
		t.Errorf("record items = %+v, want 2", with.Record.Items)
	}
	if !maps.Equal(with.Record.IDs, map[string]int{"T1": 1, "carol": 2}) {
		t.Errorf("record ids = %v", with.Record.IDs)
	}
	if with.Record.At.IsZero() || !with.Record.At.Equal(with.Colleagues[len(with.Colleagues)-1].Time) {
		t.Errorf("record At = %v, last colleagues event %v", with.Record.At, with.Colleagues[len(with.Colleagues)-1].Time)
	}
}

// The record is dated when the read began, not when it finished: a comment
// written during a slow read is then never older than the record without
// being in it.
func TestColleaguesReadAtIsWhenReadBegan(t *testing.T) {
	withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
		now := time.Now()
		bob := discussionRemark("bob", "bob", now.Add(-2*time.Hour))
		bob.Body = "please answer"
		w.gh.discussion.Comments = []github.Remark{bob}
		w.gh.onDiscuss = func(context.Context) error {
			time.Sleep(5 * time.Second)
			return nil
		}
	}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		s := snapshotReady(t, w, d, st)
		if len(s.Colleagues) == 0 {
			t.Fatal("no colleagues event")
		}
		last := s.Colleagues[len(s.Colleagues)-1]
		if s.Record.At.IsZero() || last.Time.Sub(s.Record.At) != 5*time.Second {
			t.Errorf("record At %v, event %v: want 5s between the start of the read and its event", s.Record.At, last.Time)
		}
	})
}

// A canceled read is not reported as the one-minute timeout: only the inner
// deadline is the timeout's own error.
func TestReadColleaguesCanceledContextError(t *testing.T) {
	withReadyRun(t, nil, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := make(chan struct{})
		w.gh.mu.Lock()
		w.gh.onDiscuss = func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return errors.New("signal: killed")
		}
		w.gh.mu.Unlock()
		done := make(chan error, 1)
		go func() {
			_, err := ReadColleagues(ctx, d, st, w.deps())
			done <- err
		}()
		<-started
		cancel()
		err := <-done
		if err == nil || !strings.Contains(err.Error(), "signal: killed") || strings.Contains(err.Error(), "no answer within") {
			t.Errorf("error = %v, want signal: killed and not a timeout", err)
		}
	})
}

func TestColleaguesTextGoesNowhere(t *testing.T) {
	const bobWords, carolWords = "SECRET-BOB-WORDS", "SECRET-CAROL-WORDS"
	withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
		now := time.Now()
		bob := discussionRemark("bob", "bob", now.Add(-2*time.Hour))
		bob.Body = bobWords
		carol := discussionRemark("carol", "carol", now.Add(-time.Hour))
		carol.Body = carolWords
		carol.State = "CHANGES_REQUESTED"
		w.gh.discussion = github.Discussion{
			Threads:  []github.Thread{{ID: "T1", Path: "a.go", Line: 1, Comments: []github.Remark{bob}}},
			Reviews:  []github.Remark{carol},
			Opinions: []github.Remark{carol},
		}
	}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		for role, prompts := range w.prompts {
			for _, p := range prompts {
				if strings.Contains(p, bobWords) || strings.Contains(p, carolWords) {
					t.Errorf("the %s's prompt carries a colleague's words:\n%s", role, p)
				}
			}
		}
		for _, c := range w.gh.posted {
			if strings.Contains(c.Body, bobWords) || strings.Contains(c.Body, carolWords) {
				t.Errorf("a posted comment carries a colleague's words: %q", c.Body)
			}
		}
		for _, c := range w.gh.comments {
			if strings.Contains(c.Body, bobWords) || strings.Contains(c.Body, carolWords) {
				t.Errorf("a GitHub comment carries a colleague's words: %q", c.Body)
			}
		}
		if body := w.gh.prs[0].Body; strings.Contains(body, bobWords) || strings.Contains(body, carolWords) {
			t.Errorf("the PR body carries a colleague's words:\n%s", body)
		}
	})
}

func TestColleaguesNothingUnanswered(t *testing.T) {
	t.Run("nobody's comments", func(t *testing.T) {
		withReadyRun(t, nil, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
			s := snapshotReady(t, w, d, st)
			if len(s.Colleagues) != 0 {
				t.Errorf("events = %+v, want none", s.Colleagues)
			}
			if s.Record.At.IsZero() || len(s.Record.Items) != 0 {
				t.Errorf("record = %+v, want a time and no items", s.Record)
			}
		})
	})
	t.Run("answered", func(t *testing.T) {
		withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
			now := time.Now()
			ann := discussionRemark("ann", "ann", now.Add(-2*time.Hour))
			answer := personDiscussionRemark("me-1", now.Add(-time.Hour))
			answer.Body = "answered"
			w.gh.discussion.Comments = []github.Remark{ann, answer}
		}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
			s := snapshotReady(t, w, d, st)
			if len(s.Colleagues) != 1 || s.Colleagues[0].Round != 1 || s.Colleagues[0].Step != StepReview {
				t.Errorf("events = %+v, want one at review round 1", s.Colleagues)
			}
			if len(s.Record.Items) != 1 || s.Record.Items[0].Unanswered {
				t.Errorf("items = %+v, want ann answered", s.Record.Items)
			}
		})
	})
}

func TestColleaguesAnsweredBetweenRounds(t *testing.T) {
	calls := 0
	withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
		now := time.Now()
		ann := discussionRemark("ann", "ann", now.Add(-2*time.Hour))
		ann.Body = "please answer"
		w.gh.discussion.Comments = []github.Remark{ann}
		w.gh.onDiscuss = func(context.Context) error {
			calls++
			if calls == 2 {
				answer := personDiscussionRemark("me-1", time.Now())
				answer.Body = "answered"
				w.gh.mu.Lock()
				w.gh.discussion.Comments = append(w.gh.discussion.Comments, answer)
				w.gh.mu.Unlock()
			}
			return nil
		}
	}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		s := snapshotReady(t, w, d, st)
		if len(s.Colleagues) != 2 {
			t.Fatalf("events = %+v, want 2", s.Colleagues)
		}
		if want := "nothing from colleagues is unanswered, and none requests changes"; s.Colleagues[1].Text != want {
			t.Errorf("round 2 event = %q, want %q", s.Colleagues[1].Text, want)
		}
		if len(s.Record.Items) != 1 || s.Record.Items[0].Unanswered {
			t.Errorf("items = %+v, want ann answered", s.Record.Items)
		}
	})
}

func TestColleaguesBot(t *testing.T) {
	botComment := func(t *testing.T, w *world) {
		now := time.Now()
		r := discussionRemark("bot-comment", "ci[bot]", now.Add(-2*time.Hour))
		r.Author = &github.Author{Type: "Bot", Login: "ci[bot]"}
		r.Association = "NONE"
		w.gh.discussion.Comments = []github.Remark{r}
	}
	t.Run("bot not named", func(t *testing.T) {
		withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
			botComment(t, w)
		}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
			s := snapshotReady(t, w, d, st)
			if len(s.Record.Items) != 0 {
				t.Errorf("items = %+v, want none", s.Record.Items)
			}
			if len(s.Colleagues) != 0 {
				t.Errorf("events = %+v, want none", s.Colleagues)
			}
		})
	})
	t.Run("bot named", func(t *testing.T) {
		withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
			botComment(t, w)
			w.bots = []string{"ci[bot]"}
		}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
			s := snapshotReady(t, w, d, st)
			if len(s.Record.Items) != 1 || s.Record.Items[0].Author != "ci[bot]" {
				t.Errorf("items = %+v, want one from ci[bot]", s.Record.Items)
			}
		})
	})
}

func TestColleaguesFailedRead(t *testing.T) {
	var baseVerdicts []string
	withReadyRun(t, nil, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		baseVerdicts = snapshotReady(t, w, d, st).Verdicts
	})

	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "GitHub fails at round 2",
			run: func(t *testing.T) {
				calls := 0
				var before []byte
				withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
					w.gh.onDiscuss = func(context.Context) error {
						calls++
						if calls == 2 {
							var err error
							before, err = os.ReadFile(d.File("colleagues.json"))
							if err != nil {
								t.Fatal(err)
							}
							return errors.New("GitHub down")
						}
						return nil
					}
				}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
					s := snapshotReady(t, w, d, st)
					if !slices.Equal(s.Verdicts, baseVerdicts) {
						t.Errorf("verdict events = %q, want %q", s.Verdicts, baseVerdicts)
					}
					want := fmt.Sprintf("reading colleagues' comments on %s: GitHub down; no verdict depends on them, and the last record stays", s.PRURL)
					warns := eventsOf(t, d, KindWarning)
					if len(warns) != 1 || warns[0].Text != want {
						t.Errorf("warnings = %+v, want [%q]", warns, want)
					}
					after, err := os.ReadFile(d.File("colleagues.json"))
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(after, before) {
						t.Errorf("record changed after a failed read:\n got %s\nwant %s", after, before)
					}
				})
			},
		},
		{
			name: "GitHub hangs at round 2",
			run: func(t *testing.T) {
				calls := 0
				var before []byte
				withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
					w.gh.onDiscuss = func(ctx context.Context) error {
						calls++
						if calls == 2 {
							var err error
							before, err = os.ReadFile(d.File("colleagues.json"))
							if err != nil {
								t.Fatal(err)
							}
							<-ctx.Done()
							return errors.New("signal: killed")
						}
						return nil
					}
				}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
					s := snapshotReady(t, w, d, st)
					if !slices.Equal(s.Verdicts, baseVerdicts) {
						t.Errorf("verdict events = %q, want %q", s.Verdicts, baseVerdicts)
					}
					want := fmt.Sprintf("reading colleagues' comments on %s: no answer within 1m0s; no verdict depends on them, and the last record stays", s.PRURL)
					warns := eventsOf(t, d, KindWarning)
					if len(warns) != 1 || warns[0].Text != want {
						t.Errorf("warnings = %+v, want [%q]", warns, want)
					}
					after, err := os.ReadFile(d.File("colleagues.json"))
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(after, before) {
						t.Errorf("record changed after a timed-out read:\n got %s\nwant %s", after, before)
					}
				})
			},
		},
		{
			name: "record does not parse from the start",
			run: func(t *testing.T) {
				var loadErr error
				withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
					if err := d.WriteFile("colleagues.json", []byte("not json")); err != nil {
						t.Fatal(err)
					}
					_, loadErr = colleagues.Load(d)
				}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
					s := snapshotBase(t, w, d, st)
					if !slices.Equal(s.Verdicts, baseVerdicts) {
						t.Errorf("verdict events = %q, want %q", s.Verdicts, baseVerdicts)
					}
					want := fmt.Sprintf("reading colleagues' comments on %s: %v; no verdict depends on them, and the last record stays", s.PRURL, loadErr)
					warns := eventsOf(t, d, KindWarning)
					if len(warns) != 2 || warns[0].Text != want || warns[1].Text != want {
						t.Errorf("warnings = %+v, want two of %q", warns, want)
					}
					if w.gh.discussions != 0 {
						t.Errorf("GitHub asked %d times, want 0", w.gh.discussions)
					}
					b, err := os.ReadFile(d.File("colleagues.json"))
					if err != nil {
						t.Fatal(err)
					}
					if string(b) != "not json" {
						t.Errorf("the file changed: %q", b)
					}
				})
			},
		},
		{
			name: "save fails at round 2",
			run: func(t *testing.T) {
				calls := 0
				withReadyRun(t, func(t *testing.T, w *world, d *run.Dir) {
					w.gh.onDiscuss = func(context.Context) error {
						calls++
						if calls == 2 {
							path := d.File("colleagues.json")
							if err := os.Remove(path); err != nil {
								t.Fatal(err)
							}
							if err := os.MkdirAll(path, 0o700); err != nil {
								t.Fatal(err)
							}
							if err := os.WriteFile(filepath.Join(path, "x"), []byte("x"), 0o600); err != nil {
								t.Fatal(err)
							}
						}
						return nil
					}
				}, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
					s := snapshotBase(t, w, d, st)
					if !slices.Equal(s.Verdicts, baseVerdicts) {
						t.Errorf("verdict events = %q, want %q", s.Verdicts, baseVerdicts)
					}
					warns := eventsOf(t, d, KindWarning)
					prefix := fmt.Sprintf("reading colleagues' comments on %s: ", s.PRURL)
					suffix := "; no verdict depends on them, and the last record stays"
					if len(warns) != 1 || !strings.HasPrefix(warns[0].Text, prefix) ||
						!strings.HasSuffix(warns[0].Text, suffix) || !strings.Contains(warns[0].Text, "colleagues.json") {
						t.Errorf("warnings = %+v, want one naming the failed save under %q", warns, prefix)
					}
				})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.run)
	}
}

func TestReadColleagues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		now := time.Now()
		bob := discussionRemark("bob", "bob", now.Add(-2*time.Hour))
		bob.Body = "please fix this"
		w.gh.discussion.Threads = []github.Thread{{ID: "T-bob", Path: "a.go", Line: 1, Comments: []github.Remark{bob}}}
		w.gh.checksFor = passing
		w.agent.findings = belowTheGate
		d := w.newRun(func(st *run.State) { st.Limits.MaxRounds = 2 })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready || st.Round != 2 {
			t.Fatalf("the run is %s in round %d: %s", st.Status, st.Round, st.Reason)
		}
		eventCount := func() int {
			evs, err := d.Events()
			if err != nil {
				t.Fatal(err)
			}
			return len(evs)
		}
		colleaguesCount := func() int { return len(eventsOf(t, d, KindColleagues)) }
		warningsCount := func() int { return len(eventsOf(t, d, KindWarning)) }

		first, err := colleagues.Load(d)
		if err != nil {
			t.Fatal(err)
		}
		if !first.Outstanding() {
			t.Fatalf("first record is not outstanding: %+v", first)
		}

		// Nothing new: no event, though an item is still outstanding.
		time.Sleep(time.Second)
		eventsBefore := eventCount()
		rec, err := ReadColleagues(t.Context(), d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if eventCount() != eventsBefore {
			t.Error("nothing new still logged an event")
		}
		if !rec.Same(first) || !rec.At.After(first.At) {
			t.Errorf("record = %+v, want same items with a newer time than %v", rec, first.At)
		}

		// A new comment: one event, filed under the review step in the last round.
		ann := discussionRemark("ann", "ann", time.Now())
		ann.Body = "another comment"
		w.gh.mu.Lock()
		w.gh.discussion.Comments = append(w.gh.discussion.Comments, ann)
		w.gh.mu.Unlock()
		eventsBefore = eventCount()
		colleaguesBefore := colleaguesCount()
		rec, err = ReadColleagues(t.Context(), d, st, w.deps())
		if err != nil {
			t.Fatal(err)
		}
		if eventCount() != eventsBefore+1 || colleaguesCount() != colleaguesBefore+1 {
			t.Errorf("new comment: events %d (was %d), colleagues %d (was %d)", eventCount(), eventsBefore, colleaguesCount(), colleaguesBefore)
		}
		ces := eventsOf(t, d, KindColleagues)
		last := ces[len(ces)-1]
		if last.Step != StepReview || last.Round != st.Round {
			t.Errorf("new comment event filed at %s round %d, want review round %d", last.Step, last.Round, st.Round)
		}
		if !slices.ContainsFunc(rec.Items, func(it colleagues.Item) bool { return it.Key == "ann" }) {
			t.Errorf("returned record lacks ann's comment: %+v", rec.Items)
		}

		// GitHub fails: the error, one warning, and the record as it was.
		before := rec
		fail := errors.New("GitHub down")
		w.gh.mu.Lock()
		w.gh.onDiscuss = func(context.Context) error { return fail }
		w.gh.mu.Unlock()
		warningsBefore := warningsCount()
		colleaguesBefore = colleaguesCount()
		eventsBefore = eventCount()
		_, err = ReadColleagues(t.Context(), d, st, w.deps())
		want := fmt.Sprintf("reading colleagues' comments on %s: GitHub down; no verdict depends on them, and the last record stays", w.gh.prs[0].URL)
		if err == nil || err.Error() != "GitHub down" || !errors.Is(err, fail) {
			t.Errorf("error = %v, want GitHub down", err)
		}
		warns := eventsOf(t, d, KindWarning)
		if warningsCount() != warningsBefore+1 || warns[len(warns)-1].Text != want {
			t.Errorf("warnings = %+v, want one more %q", warns, want)
		}
		if eventCount() != eventsBefore+1 || colleaguesCount() != colleaguesBefore {
			t.Errorf("failed read events: total %d (was %d), colleagues %d (was %d)", eventCount(), eventsBefore, colleaguesCount(), colleaguesBefore)
		}
		after, err := colleagues.Load(d)
		if err != nil {
			t.Fatal(err)
		}
		if !after.Same(before) || !after.At.Equal(before.At) {
			t.Errorf("record changed on a failed read: got %+v, want %+v", after, before)
		}

		// A run that did not end ready: CanMerge's reason, GitHub not asked, no event.
		notReady := *st
		notReady.Ready = false
		discussionsBefore := w.gh.discussions
		eventsBefore = eventCount()
		warningsBefore = warningsCount()
		_, err = ReadColleagues(t.Context(), d, &notReady, w.deps())
		if why := CanMerge(&notReady); err == nil || err.Error() != why {
			t.Errorf("error = %v, want %q", err, why)
		}
		if w.gh.discussions != discussionsBefore {
			t.Errorf("GitHub asked %d times, want %d", w.gh.discussions, discussionsBefore)
		}
		if eventCount() != eventsBefore || warningsCount() != warningsBefore {
			t.Error("a refused read logged an event")
		}

		// A run whose prompt set does not exist cannot build its loop: no
		// GitHub call and no event.
		bad := *st
		bad.Prompts = "no-such-prompt-set"
		discussionsBefore = w.gh.discussions
		eventsBefore = eventCount()
		rec, err = ReadColleagues(t.Context(), d, &bad, w.deps())
		if err == nil {
			t.Fatal("ReadColleagues with a missing prompt set succeeded")
		}
		if len(rec.Items) != 0 || len(rec.Requests) != 0 || !rec.At.IsZero() || len(rec.IDs) != 0 {
			t.Errorf("record = %+v, want empty", rec)
		}
		if w.gh.discussions != discussionsBefore {
			t.Errorf("GitHub asked %d times, want %d", w.gh.discussions, discussionsBefore)
		}
		if eventCount() != eventsBefore {
			t.Errorf("events = %d, want %d", eventCount(), eventsBefore)
		}
	})
}

// A run passes the crash points around reading colleagues' comments.
func TestColleaguesCrashPoints(t *testing.T) {
	withReadyRun(t, nil, func(t *testing.T, w *world, d *run.Dir, st *run.State) {
		for _, want := range []string{"colleagues:read", "colleagues:saved"} {
			if !slices.Contains(w.points, want) {
				t.Errorf("crash points %v lack %q", w.points, want)
			}
		}
	})
}
