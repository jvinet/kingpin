package colleagues

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

var baseTime = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return baseTime.Add(time.Duration(sec) * time.Second) }

func user(login string) *github.Author { return &github.Author{Type: "User", Login: login} }

func botAuthor(login string) *github.Author { return &github.Author{Type: "Bot", Login: login} }

func remark(id, login string, when time.Time) github.Remark {
	return github.Remark{
		ID: id, URL: "https://github.com/o/r/" + id, Body: "text " + id,
		Association: "MEMBER", At: when, Author: user(login),
	}
}

func personRemark(id string, when time.Time) github.Remark {
	r := remark(id, "me", when)
	r.Mine = true
	return r
}

func withBody(r github.Remark, body string) github.Remark {
	r.Body = body
	return r
}

func withState(r github.Remark, state string) github.Remark {
	r.State = state
	return r
}

func minimized(r github.Remark) github.Remark {
	r.Minimized = true
	return r
}

func outsider(r github.Remark) github.Remark {
	r.Association = "NONE"
	return r
}

func TestThreadUnanswered(t *testing.T) {
	colleague := func(sec int) github.Remark { return remark("C", "bob", at(sec)) }
	person := func(sec int) github.Remark { return personRemark("P", at(sec)) }
	cases := []struct {
		name           string
		thread         github.Thread
		wantItems      int
		wantUnanswered bool
	}{
		{
			name:           "colleague last",
			thread:         github.Thread{ID: "T", Comments: []github.Remark{colleague(1)}},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name:           "person last",
			thread:         github.Thread{ID: "T", Comments: []github.Remark{colleague(1), person(2)}},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name:           "resolved",
			thread:         github.Thread{ID: "T", Resolved: true, Comments: []github.Remark{colleague(1)}},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name:           "person in the same second",
			thread:         github.Thread{ID: "T", Comments: []github.Remark{colleague(1), person(1)}},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name:           "minimized person last",
			thread:         github.Thread{ID: "T", Comments: []github.Remark{colleague(1), minimized(person(2))}},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name: "minimized colleague after person",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				colleague(1), person(2), minimized(remark("M", "bob", at(3))),
			}},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name:           "pending person last",
			thread:         github.Thread{ID: "T", Comments: []github.Remark{colleague(1), withState(person(2), "PENDING")}},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name: "last person comment decides",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				colleague(1), person(2), remark("C2", "bob", at(3)), person(4),
			}},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name: "person's comments listed out of order",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				colleague(3), person(5), person(1),
			}},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name: "last colleague comment decides",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				colleague(1), person(2), remark("C2", "bob", at(3)),
			}},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name: "outsider after person",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				colleague(1), person(2), outsider(remark("O", "ann", at(3))),
			}},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name: "outsider after colleague",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				colleague(1), outsider(remark("O", "ann", at(2))),
			}},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name: "outsider before colleague",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				outsider(remark("O", "ann", at(1))), colleague(2),
			}},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name: "outsider between colleague and person",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				colleague(1), outsider(remark("O", "ann", at(2))), person(3),
			}},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name: "person's marked comment last",
			thread: github.Thread{ID: "T", Comments: []github.Remark{
				colleague(1), withBody(person(2), review.Marker("r1", 1, review.KindReview)+"\nanswer"),
			}},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name:      "only the person's comments",
			thread:    github.Thread{ID: "T", Comments: []github.Remark{person(1)}},
			wantItems: 0,
		},
		{
			name:      "only an outsider's comment",
			thread:    github.Thread{ID: "T", Comments: []github.Remark{outsider(remark("O", "ann", at(1)))}},
			wantItems: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Read(github.Discussion{Threads: []github.Thread{tc.thread}}, nil, Record{}, baseTime)
			if len(d.Items) != tc.wantItems {
				t.Fatalf("items = %+v, want %d", d.Items, tc.wantItems)
			}
			if tc.wantItems == 1 && d.Items[0].Unanswered != tc.wantUnanswered {
				t.Errorf("unanswered = %v, want %v", d.Items[0].Unanswered, tc.wantUnanswered)
			}
		})
	}
}

func TestThreadsAfterOneWithNoColleague(t *testing.T) {
	d := Read(github.Discussion{Threads: []github.Thread{
		{ID: "T1", Comments: []github.Remark{personRemark("P", at(1))}},
		{ID: "T2", Comments: []github.Remark{remark("C", "bob", at(2))}},
	}}, nil, Record{}, baseTime)
	if len(d.Items) != 1 {
		t.Fatalf("items = %+v, want one", d.Items)
	}
	if it := d.Items[0]; it.Key != "T2" || !it.Unanswered {
		t.Errorf("item = %+v, want T2 unanswered", it)
	}
}

func TestThreadFieldsAndText(t *testing.T) {
	ann := remark("R-ann", "ann", at(3))
	ann.URL = "https://example/ann"
	ann.Body = "ann text"
	bob := remark("R-bob", "bob", at(1))
	bob.Body = "bob text"
	me := personRemark("R-me", at(2))
	me.Body = "me text"
	th := github.Thread{ID: "PRRT_1", Path: "internal/x.go", Line: 336, Outdated: true,
		Comments: []github.Remark{ann, bob, me}}
	th0 := github.Thread{ID: "PRRT_2", Path: "README.md", Line: 0,
		Comments: []github.Remark{remark("R-2", "bob", at(4))}}

	d := Read(github.Discussion{Threads: []github.Thread{th, th0}}, nil, Record{}, baseTime)
	if len(d.Items) != 2 {
		t.Fatalf("items = %+v", d.Items)
	}
	want := Item{
		ID:         "C1",
		Key:        "PRRT_1",
		Kind:       KindThread,
		Author:     "ann",
		URL:        "https://example/ann",
		Place:      "internal/x.go:336",
		Outdated:   true,
		Text:       "bob:\nbob text\n\nme:\nme text\n\nann:\nann text",
		Unanswered: true,
	}
	if !reflect.DeepEqual(d.Items[0], want) {
		t.Errorf("thread item:\n got %+v\nwant %+v", d.Items[0], want)
	}
	want0 := Item{
		ID:         "C2",
		Key:        "PRRT_2",
		Kind:       KindThread,
		Author:     "bob",
		URL:        "https://github.com/o/r/R-2",
		Place:      "README.md",
		Text:       "bob:\ntext R-2",
		Unanswered: true,
	}
	if !reflect.DeepEqual(d.Items[1], want0) {
		t.Errorf("thread with no line:\n got %+v\nwant %+v", d.Items[1], want0)
	}
}

func TestCommentUnanswered(t *testing.T) {
	colleague := func(sec int) github.Remark { return remark("C", "ann", at(sec)) }
	person := func(sec int) github.Remark { return personRemark("P", at(sec)) }
	cases := []struct {
		name           string
		comments       []github.Remark
		wantItems      int
		wantUnanswered bool
	}{
		{
			name:           "unanswered",
			comments:       []github.Remark{colleague(1)},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name:           "later person answers",
			comments:       []github.Remark{colleague(1), person(2)},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name:           "earlier person does not answer",
			comments:       []github.Remark{person(0), colleague(1)},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name:           "same second does not answer",
			comments:       []github.Remark{colleague(1), person(1)},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name:           "last person comment in order answers",
			comments:       []github.Remark{person(0), colleague(1), person(2)},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name:           "last person comment by time answers out of order",
			comments:       []github.Remark{person(2), colleague(1), person(0)},
			wantItems:      1,
			wantUnanswered: false,
		},
		{
			name: "later person with a marker does not answer",
			comments: []github.Remark{
				colleague(1), withBody(person(2), review.Marker("r1", 1, review.KindReview)),
			},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name:           "later minimized person does not answer",
			comments:       []github.Remark{colleague(1), minimized(person(2))},
			wantItems:      1,
			wantUnanswered: true,
		},
		{
			name:      "minimized colleague is no item",
			comments:  []github.Remark{minimized(colleague(1))},
			wantItems: 0,
		},
		{
			name: "colleague's marker counts",
			comments: []github.Remark{
				withBody(colleague(1), review.Marker("r1", 1, review.KindReview)+"\nfrom a colleague"),
			},
			wantItems:      1,
			wantUnanswered: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Read(github.Discussion{Comments: tc.comments}, nil, Record{}, baseTime)
			if len(d.Items) != tc.wantItems {
				t.Fatalf("items = %+v, want %d", d.Items, tc.wantItems)
			}
			if tc.wantItems == 1 && d.Items[0].Unanswered != tc.wantUnanswered {
				t.Errorf("unanswered = %v, want %v", d.Items[0].Unanswered, tc.wantUnanswered)
			}
		})
	}
}

func TestReviewItems(t *testing.T) {
	t.Run("states", func(t *testing.T) {
		r1 := withState(remark("R1", "bob", at(1)), "APPROVED")
		r1.Body = "approved body"
		r2 := withState(remark("R2", "bob", at(2)), "COMMENTED")
		r2.Body = "commented body"
		r3 := withState(remark("R3", "bob", at(3)), "CHANGES_REQUESTED")
		r3.Body = "changes body"
		d := Read(github.Discussion{Reviews: []github.Remark{r1, r2, r3}}, nil, Record{}, baseTime)
		if len(d.Items) != 3 {
			t.Fatalf("items = %+v", d.Items)
		}
		for i, wantState := range []string{"APPROVED", "COMMENTED", "CHANGES_REQUESTED"} {
			it := d.Items[i]
			if it.Kind != KindReview || !it.Unanswered || it.Text == "" {
				t.Errorf("%s item = %+v", wantState, it)
			}
		}
		if d.Items[0].ID != "C1" || d.Items[0].Author != "bob" || d.Items[0].Text != "approved body" || d.Items[0].URL != "https://github.com/o/r/R1" {
			t.Errorf("review fields = %+v", d.Items[0])
		}
	})

	t.Run("blank bodies", func(t *testing.T) {
		r1 := withBody(remark("R1", "bob", at(1)), "")
		r2 := withBody(remark("R2", "bob", at(2)), " \n\t ")
		d := Read(github.Discussion{Reviews: []github.Remark{r1, r2}}, nil, Record{}, baseTime)
		if len(d.Items) != 0 {
			t.Errorf("items = %+v, want none", d.Items)
		}
	})

	t.Run("pending and dismissed", func(t *testing.T) {
		r1 := withState(remark("R1", "bob", at(1)), "PENDING")
		r2 := withState(remark("R2", "bob", at(2)), "DISMISSED")
		d := Read(github.Discussion{Reviews: []github.Remark{r1, r2}}, nil, Record{}, baseTime)
		if len(d.Items) != 0 {
			t.Errorf("items = %+v, want none", d.Items)
		}
	})

	t.Run("the person's review before a colleague's", func(t *testing.T) {
		mine := personRemark("P", at(1))
		mine.Body = "my review"
		d := Read(github.Discussion{Reviews: []github.Remark{
			mine,
			withBody(remark("R1", "bob", at(2)), "please fix"),
		}}, nil, Record{}, baseTime)
		if len(d.Items) != 1 || d.Items[0].Author != "bob" || d.Items[0].Key != "R1" {
			t.Errorf("items = %+v, want one review by bob at R1", d.Items)
		}
	})

	t.Run("a blank review before one with text", func(t *testing.T) {
		d := Read(github.Discussion{Reviews: []github.Remark{
			withBody(remark("R1", "bob", at(1)), ""),
			withBody(remark("R2", "carol", at(2)), "please fix"),
		}}, nil, Record{}, baseTime)
		if len(d.Items) != 1 || d.Items[0].Author != "carol" {
			t.Errorf("items = %+v, want one review by carol", d.Items)
		}
	})

	t.Run("answered by a conversation comment only", func(t *testing.T) {
		rev := remark("R1", "bob", at(1))
		answer := personRemark("P", at(2))
		d := Read(github.Discussion{Reviews: []github.Remark{rev}, Comments: []github.Remark{answer}}, nil, Record{}, baseTime)
		if len(d.Items) != 1 || d.Items[0].Unanswered {
			t.Errorf("items = %+v, want the review answered", d.Items)
		}
	})

	t.Run("not answered by the person's review", func(t *testing.T) {
		rev := remark("R1", "bob", at(1))
		mine := personRemark("P", at(2))
		mine.Body = "my review"
		d := Read(github.Discussion{Reviews: []github.Remark{rev, mine}}, nil, Record{}, baseTime)
		if len(d.Items) != 1 || !d.Items[0].Unanswered {
			t.Errorf("items = %+v, want the review unanswered", d.Items)
		}
	})

	t.Run("same second comment does not answer", func(t *testing.T) {
		rev := remark("R1", "bob", at(1))
		answer := personRemark("P", at(1))
		d := Read(github.Discussion{Reviews: []github.Remark{rev}, Comments: []github.Remark{answer}}, nil, Record{}, baseTime)
		if len(d.Items) != 1 || !d.Items[0].Unanswered {
			t.Errorf("items = %+v, want the review unanswered", d.Items)
		}
	})
}

func TestRequests(t *testing.T) {
	change := func(login string) github.Remark {
		return withState(remark("O-"+login, login, at(1)), "CHANGES_REQUESTED")
	}
	cases := []struct {
		name      string
		opinions  []github.Remark
		wantCount int
		wantOrder []string
	}{
		{
			name:      "one stands",
			opinions:  []github.Remark{change("bob")},
			wantCount: 1,
			wantOrder: []string{"bob"},
		},
		{
			name:      "approved gives none",
			opinions:  []github.Remark{withState(remark("O", "bob", at(1)), "APPROVED")},
			wantCount: 0,
		},
		{
			name: "person's own gives none",
			opinions: []github.Remark{
				func() github.Remark { r := change("me"); r.Mine = true; return r }(),
			},
			wantCount: 0,
		},
		{
			name:      "outsider gives none",
			opinions:  []github.Remark{outsider(change("ann"))},
			wantCount: 0,
		},
		{
			name:      "minimized stands",
			opinions:  []github.Remark{minimized(change("bob"))},
			wantCount: 1,
			wantOrder: []string{"bob"},
		},
		{
			name: "approval before a request",
			opinions: []github.Remark{
				withState(remark("O-ann", "ann", at(1)), "APPROVED"),
				change("bob"),
			},
			wantCount: 1,
			wantOrder: []string{"bob"},
		},
		{
			name:      "two sorted",
			opinions:  []github.Remark{change("carol"), change("bob")},
			wantCount: 2,
			wantOrder: []string{"bob", "carol"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Read(github.Discussion{Opinions: tc.opinions}, nil, Record{}, baseTime)
			if len(d.Requests) != tc.wantCount {
				t.Fatalf("requests = %+v, want %d", d.Requests, tc.wantCount)
			}
			if len(tc.wantOrder) > 0 {
				var got []string
				for _, r := range d.Requests {
					got = append(got, r.Author)
				}
				if !reflect.DeepEqual(got, tc.wantOrder) {
					t.Errorf("order = %v, want %v", got, tc.wantOrder)
				}
			}
		})
	}
}

func TestWhoCounts(t *testing.T) {
	for _, assoc := range []string{"OWNER", "MEMBER", "COLLABORATOR", "CONTRIBUTOR", "FIRST_TIME_CONTRIBUTOR", "FIRST_TIMER", "MANNEQUIN", "NONE"} {
		t.Run("association "+assoc, func(t *testing.T) {
			r := remark("C1", "ann", at(1))
			r.Association = assoc
			d := Read(github.Discussion{Comments: []github.Remark{r}}, nil, Record{}, baseTime)
			want := 0
			if assoc == "OWNER" || assoc == "MEMBER" || assoc == "COLLABORATOR" {
				want = 1
			}
			if len(d.Items) != want {
				t.Errorf("association %s: items = %+v, want %d", assoc, d.Items, want)
			}
		})
	}

	t.Run("bot not named even as MEMBER", func(t *testing.T) {
		r := remark("C1", "ci", at(1))
		r.Author = botAuthor("ci")
		r.Association = "MEMBER"
		d := Read(github.Discussion{Comments: []github.Remark{r}}, nil, Record{}, baseTime)
		if len(d.Items) != 0 {
			t.Errorf("items = %+v, want none", d.Items)
		}
	})

	t.Run("another bot is named", func(t *testing.T) {
		r := remark("C1", "dependabot[bot]", at(1))
		r.Author = botAuthor("dependabot[bot]")
		r.Association = "NONE"
		d := Read(github.Discussion{Comments: []github.Remark{r}}, []string{"review-bot"}, Record{}, baseTime)
		if len(d.Items) != 0 {
			t.Errorf("items = %+v, want none", d.Items)
		}
	})

	for _, tc := range []struct {
		name  string
		bots  []string
		login string
	}{
		{name: "named without suffix, login with", bots: []string{"dependabot"}, login: "dependabot[bot]"},
		{name: "named with suffix, login without", bots: []string{"dependabot[bot]"}, login: "dependabot"},
		{name: "another case and suffix", bots: []string{"Dependabot[BOT]"}, login: "dependabot[bot]"},
		{name: "uppercase name", bots: []string{"DEPENDABOT"}, login: "Dependabot[bot]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := remark("C1", tc.login, at(1))
			r.Author = botAuthor(tc.login)
			r.Association = "NONE"
			d := Read(github.Discussion{Comments: []github.Remark{r}}, tc.bots, Record{}, baseTime)
			if len(d.Items) != 1 {
				t.Errorf("items = %+v, want one", d.Items)
			}
		})
	}

	t.Run("user with named bot's login and NONE", func(t *testing.T) {
		r := remark("C1", "dependabot", at(1))
		r.Author = user("dependabot")
		r.Association = "NONE"
		d := Read(github.Discussion{Comments: []github.Remark{r}}, []string{"dependabot"}, Record{}, baseTime)
		if len(d.Items) != 0 {
			t.Errorf("items = %+v, want none", d.Items)
		}
	})

	t.Run("nil author", func(t *testing.T) {
		r := remark("C1", "ann", at(1))
		r.Author = nil
		d := Read(github.Discussion{Comments: []github.Remark{r}}, nil, Record{}, baseTime)
		if len(d.Items) != 0 {
			t.Errorf("items = %+v, want none", d.Items)
		}
		r.Mine = true
		d = Read(github.Discussion{Comments: []github.Remark{r}}, nil, Record{}, baseTime)
		if len(d.Items) != 0 {
			t.Errorf("mine with nil author: items = %+v, want none", d.Items)
		}
	})
}

func TestIDs(t *testing.T) {
	keys := func(items []Item) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.Key
		}
		return out
	}
	ids := func(items []Item) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.ID
		}
		return out
	}

	t.Run("written order across kinds", func(t *testing.T) {
		d := github.Discussion{
			Threads: []github.Thread{{ID: "T", Comments: []github.Remark{remark("tc", "bob", at(2))}}},
			Comments: []github.Remark{
				remark("M2", "ann", at(3)),
				remark("M1", "ann", at(1)),
			},
			Reviews: []github.Remark{remark("R", "bob", at(4))},
		}
		rec := Read(d, nil, Record{}, baseTime)
		if got := keys(rec.Items); !reflect.DeepEqual(got, []string{"M1", "T", "M2", "R"}) {
			t.Errorf("order = %v", got)
		}
		if got := ids(rec.Items); !reflect.DeepEqual(got, []string{"C1", "C2", "C3", "C4"}) {
			t.Errorf("ids = %v", got)
		}
	})

	t.Run("tie puts threads before comments before reviews", func(t *testing.T) {
		d := github.Discussion{
			Threads:  []github.Thread{{ID: "T", Comments: []github.Remark{remark("tc", "bob", at(1))}}},
			Comments: []github.Remark{remark("M", "ann", at(1))},
			Reviews:  []github.Remark{remark("R", "bob", at(1))},
		}
		rec := Read(d, nil, Record{}, baseTime)
		if got := keys(rec.Items); !reflect.DeepEqual(got, []string{"T", "M", "R"}) {
			t.Errorf("order = %v", got)
		}
		if got := ids(rec.Items); !reflect.DeepEqual(got, []string{"C1", "C2", "C3"}) {
			t.Errorf("ids = %v", got)
		}
	})

	t.Run("thread number follows first colleague comment, not last", func(t *testing.T) {
		d := github.Discussion{
			Threads: []github.Thread{{ID: "T", Comments: []github.Remark{
				remark("tc1", "bob", at(1)), remark("tc2", "bob", at(5)),
			}}},
			Comments: []github.Remark{remark("M", "ann", at(3))},
		}
		rec := Read(d, nil, Record{}, baseTime)
		if got := keys(rec.Items); !reflect.DeepEqual(got, []string{"T", "M"}) {
			t.Errorf("order = %v", got)
		}
		if got := ids(rec.Items); !reflect.DeepEqual(got, []string{"C1", "C2"}) {
			t.Errorf("ids = %v", got)
		}
	})

	t.Run("thread number uses first colleague comment when listed out of order", func(t *testing.T) {
		d := github.Discussion{
			Threads: []github.Thread{{ID: "T", Comments: []github.Remark{
				remark("tc2", "bob", at(5)), remark("tc1", "bob", at(1)),
			}}},
			Comments: []github.Remark{remark("M", "ann", at(3))},
		}
		rec := Read(d, nil, Record{}, baseTime)
		if got := keys(rec.Items); !reflect.DeepEqual(got, []string{"T", "M"}) {
			t.Errorf("order = %v", got)
		}
		if got := ids(rec.Items); !reflect.DeepEqual(got, []string{"C1", "C2"}) {
			t.Errorf("ids = %v", got)
		}
	})

	t.Run("thread number ignores the thread's first comment by the person", func(t *testing.T) {
		d := github.Discussion{
			Threads: []github.Thread{{ID: "T", Comments: []github.Remark{
				personRemark("p", at(0)), remark("tc", "bob", at(4)),
			}}},
			Comments: []github.Remark{remark("M", "ann", at(2))},
		}
		rec := Read(d, nil, Record{}, baseTime)
		if got := keys(rec.Items); !reflect.DeepEqual(got, []string{"M", "T"}) {
			t.Errorf("order = %v", got)
		}
		if got := ids(rec.Items); !reflect.DeepEqual(got, []string{"C1", "C2"}) {
			t.Errorf("ids = %v", got)
		}
	})

	t.Run("same across two reads", func(t *testing.T) {
		d := github.Discussion{Comments: []github.Remark{remark("M", "ann", at(1))}}
		r1 := Read(d, nil, Record{}, baseTime)
		r2 := Read(d, nil, r1, at(60))
		if !reflect.DeepEqual(r1.IDs, r2.IDs) {
			t.Errorf("ids changed: %v vs %v", r1.IDs, r2.IDs)
		}
		if !reflect.DeepEqual(ids(r1.Items), ids(r2.Items)) {
			t.Errorf("item ids changed: %v vs %v", ids(r1.Items), ids(r2.Items))
		}
	})

	t.Run("a new item older than the others gets the next number", func(t *testing.T) {
		r1 := Read(github.Discussion{Comments: []github.Remark{remark("A", "ann", at(10))}}, nil, Record{}, baseTime)
		d2 := github.Discussion{Comments: []github.Remark{
			remark("A", "ann", at(10)),
			remark("B", "bob", at(1)),
		}}
		r2 := Read(d2, nil, r1, at(60))
		if got := keys(r2.Items); !reflect.DeepEqual(got, []string{"A", "B"}) {
			t.Errorf("order = %v", got)
		}
		if got := ids(r2.Items); !reflect.DeepEqual(got, []string{"C1", "C2"}) {
			t.Errorf("ids = %v", got)
		}
	})

	t.Run("answered then written in again keeps its ID", func(t *testing.T) {
		key := remark("K", "bob", at(1))
		r1 := Read(github.Discussion{Comments: []github.Remark{key, personRemark("P", at(2))}}, nil, Record{}, baseTime)
		if len(r1.Items) != 1 || r1.Items[0].ID != "C1" || r1.Items[0].Unanswered {
			t.Fatalf("first read = %+v", r1.Items)
		}
		r2 := Read(github.Discussion{Comments: []github.Remark{key}}, nil, r1, at(60))
		if len(r2.Items) != 1 || r2.Items[0].ID != "C1" || r2.Items[0].Key != "K" || !r2.Items[0].Unanswered {
			t.Errorf("second read = %+v", r2.Items)
		}
	})

	t.Run("gone and back keeps its ID and numbers stay above every number", func(t *testing.T) {
		r1 := Read(github.Discussion{Comments: []github.Remark{
			remark("K1", "ann", at(1)),
			remark("K2", "ann", at(2)),
		}}, nil, Record{}, baseTime)
		if got := ids(r1.Items); !reflect.DeepEqual(got, []string{"C1", "C2"}) {
			t.Fatalf("first ids = %v", got)
		}
		r2 := Read(github.Discussion{Comments: []github.Remark{
			remark("K3", "bob", at(0)),
		}}, nil, r1, at(60))
		if got := ids(r2.Items); !reflect.DeepEqual(got, []string{"C3"}) {
			t.Fatalf("second ids = %v", got)
		}
		if r2.IDs["K1"] != 1 || r2.IDs["K2"] != 2 || r2.IDs["K3"] != 3 {
			t.Errorf("ids map after second read = %v", r2.IDs)
		}
		r3 := Read(github.Discussion{Comments: []github.Remark{
			remark("K1", "ann", at(1)),
			remark("K3", "bob", at(0)),
			remark("K4", "carol", at(5)),
		}}, nil, r2, at(120))
		if got := keys(r3.Items); !reflect.DeepEqual(got, []string{"K1", "K3", "K4"}) {
			t.Errorf("third order = %v", got)
		}
		if got := ids(r3.Items); !reflect.DeepEqual(got, []string{"C1", "C3", "C4"}) {
			t.Errorf("third ids = %v, want K1 C1, K3 C3, K4 C4", got)
		}
		if r3.IDs["K2"] != 2 {
			t.Errorf("gone key K2 lost its number: %v", r3.IDs)
		}
	})

	t.Run("last is unchanged", func(t *testing.T) {
		last := Record{
			At: at(1),
			Items: []Item{{
				ID: "C1", Key: "K1", Kind: KindComment, Author: "bob", Text: "x", Unanswered: true,
			}},
			Requests: []Request{{Author: "carol", URL: "u"}},
			IDs:      map[string]int{"K1": 1},
		}
		before := Record{
			At:       last.At,
			Items:    slices.Clone(last.Items),
			Requests: slices.Clone(last.Requests),
			IDs:      maps.Clone(last.IDs),
		}
		Read(github.Discussion{Comments: []github.Remark{remark("K2", "ann", at(2))}}, nil, last, at(3))
		if !reflect.DeepEqual(last, before) {
			t.Errorf("last changed:\n got %+v\nwant %+v", last, before)
		}
	})
}

func TestCleaning(t *testing.T) {
	r := remark("K1", "ev\x1bil", at(1))
	r.URL = "https://example.com/\x1b[31m"
	r.Body = "bad\x1b[31m text\twith tab\r\nnext line"
	th := github.Thread{ID: "T1", Path: "pa\x1bth.go", Line: 42, Comments: []github.Remark{r}}
	op := withState(remark("O1", "ca\x1brol", at(1)), "CHANGES_REQUESTED")
	op.URL = "https://example.com/\x1b"
	rec := Read(github.Discussion{Threads: []github.Thread{th}, Opinions: []github.Remark{op}}, nil, Record{}, baseTime)
	if len(rec.Items) != 1 || len(rec.Requests) != 1 {
		t.Fatalf("record = %+v", rec)
	}
	it := rec.Items[0]
	for name, field := range map[string]string{
		"item author":    it.Author,
		"item url":       it.URL,
		"item place":     it.Place,
		"item text":      it.Text,
		"request author": rec.Requests[0].Author,
		"request url":    rec.Requests[0].URL,
		"short":          rec.Short(),
		"sentence":       rec.Sentence(5),
		"text":           rec.Text(),
	} {
		if strings.ContainsRune(field, '\x1b') {
			t.Errorf("%s still has ESC: %q", name, field)
		}
	}
	if it.Author != "ev\u241bil" {
		t.Errorf("author = %q", it.Author)
	}
	if it.Place != "pa\u241bth.go:42" {
		t.Errorf("place = %q", it.Place)
	}
	if it.Text != "ev\u241bil:\nbad\u241b[31m text\twith tab\nnext line" {
		t.Errorf("text = %q", it.Text)
	}

	crlf := Read(github.Discussion{Comments: []github.Remark{
		withBody(remark("C", "ann", at(1)), "a\r\nb"),
	}}, nil, Record{}, baseTime)
	if got := crlf.Items[0].Text; got != "a\nb" {
		t.Errorf("CRLF text = %q, want %q", got, "a\nb")
	}
	if strings.Contains(crlf.Items[0].Text, "\u240d") {
		t.Errorf("CRLF left a visible CR: %q", crlf.Items[0].Text)
	}

	whole := it.Author + it.URL + it.Place + it.Text +
		rec.Requests[0].Author + rec.Requests[0].URL +
		rec.Short() + rec.Sentence(5) + rec.Text()
	for _, ch := range whole {
		if unicode.IsControl(ch) && ch != '\n' && ch != '\t' {
			t.Errorf("output has control character %U", ch)
		}
	}
	for _, s := range []string{it.Label(), rec.Sentence(5)} {
		for _, ch := range s {
			if unicode.IsControl(ch) {
				t.Errorf("line has control character %U: %q", ch, s)
			}
		}
	}
}

func TestFileAndSame(t *testing.T) {
	t.Run("save and load", func(t *testing.T) {
		dir, err := run.Create(t.TempDir(), "r1")
		if err != nil {
			t.Fatal(err)
		}
		want := Record{
			At: at(5),
			Items: []Item{
				{ID: "C1", Key: "K1", Kind: KindThread, Author: "bob", URL: "u1", Place: "a.go:1", Outdated: true, Text: "hello", Unanswered: true},
				{ID: "C2", Key: "K2", Kind: KindComment, Author: "ann", URL: "u2", Text: "ok", Unanswered: false},
			},
			Requests: []Request{{Author: "carol", URL: "u3"}},
			IDs:      map[string]int{"K1": 1, "K2": 2, "Gone": 3},
		}
		if err := want.Save(dir); err != nil {
			t.Fatal(err)
		}
		b, err := dir.ReadFile("colleagues.json")
		if err != nil {
			t.Fatal(err)
		}
		var raw map[string]any
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatalf("saved file is not JSON: %v\n%s", err, b)
		}
		for _, key := range []string{"at", "items", "requests", "ids"} {
			if _, ok := raw[key]; !ok {
				t.Errorf("saved file lacks %q:\n%s", key, b)
			}
		}
		got, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("loaded:\n got %+v\nwant %+v", got, want)
		}
	})

	t.Run("missing is empty", func(t *testing.T) {
		dir, err := run.Create(t.TempDir(), "r2")
		if err != nil {
			t.Fatal(err)
		}
		got, err := Load(dir)
		if err != nil || !reflect.DeepEqual(got, Record{}) {
			t.Errorf("missing: %+v, %v", got, err)
		}
	})

	t.Run("not JSON names the file", func(t *testing.T) {
		dir, err := run.Create(t.TempDir(), "r3")
		if err != nil {
			t.Fatal(err)
		}
		if err := dir.WriteFile("colleagues.json", []byte("{")); err != nil {
			t.Fatal(err)
		}
		_, err = Load(dir)
		if want := dir.File("colleagues.json") + ": "; err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("error = %v, want it to start with %q", err, want)
		}
		var se *json.SyntaxError
		if !errors.As(err, &se) {
			t.Errorf("error %v is %T, want a *json.SyntaxError", err, err)
		}
	})

	base := Record{
		Items:    []Item{{ID: "C1", Text: "a", Unanswered: true}},
		Requests: []Request{{Author: "bob", URL: "u"}},
	}
	otherTime := base
	otherTime.At = at(99)
	otherTime.IDs = map[string]int{"x": 1}
	cases := []struct {
		name string
		a, b Record
		want bool
	}{
		{name: "another time", a: base, b: otherTime, want: true},
		{name: "nil and empty", a: Record{}, b: Record{Items: []Item{}, Requests: []Request{}}, want: true},
		{name: "item text", a: base, b: Record{
			Items:    []Item{{ID: "C1", Text: "b", Unanswered: true}},
			Requests: base.Requests,
		}, want: false},
		{name: "item unanswered", a: base, b: Record{
			Items:    []Item{{ID: "C1", Text: "a", Unanswered: false}},
			Requests: base.Requests,
		}, want: false},
		{name: "requests", a: base, b: Record{
			Items:    base.Items,
			Requests: []Request{{Author: "bob", URL: "different"}},
		}, want: false},
	}
	for _, tc := range cases {
		t.Run("same "+tc.name, func(t *testing.T) {
			if got := tc.a.Same(tc.b); got != tc.want {
				t.Errorf("Same = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWords(t *testing.T) {
	c1 := Item{ID: "C1", Kind: KindThread, Author: "bob", Place: "internal/x.go:336", URL: "https://example/1", Text: "fix this", Unanswered: true}
	c3 := Item{ID: "C3", Kind: KindReview, Author: "bob", URL: "https://example/3", Text: "please fix", Unanswered: true}
	oneReq := Request{Author: "carol", URL: "https://example/r"}

	t.Run("open and outstanding", func(t *testing.T) {
		answered := Record{Items: []Item{{ID: "C1", Kind: KindComment, Author: "bob", Text: "ok", Unanswered: false}}}
		if len(answered.Open()) != 0 || answered.Outstanding() {
			t.Error("an answered item is open or outstanding")
		}
		open := Record{Items: []Item{c1, c3}}
		if len(open.Open()) != 2 || !open.Outstanding() {
			t.Errorf("open = %+v, outstanding = %v", open.Open(), open.Outstanding())
		}
		req := Record{Requests: []Request{oneReq}}
		if len(req.Open()) != 0 || !req.Outstanding() {
			t.Errorf("a request: open = %+v, outstanding = %v", req.Open(), req.Outstanding())
		}
	})

	t.Run("labels", func(t *testing.T) {
		if got := c1.Label(); got != "C1 bob internal/x.go:336" {
			t.Errorf("thread label = %q", got)
		}
		if got := (Item{ID: "C2", Kind: KindComment, Author: "ann"}).Label(); got != "C2 ann's comment" {
			t.Errorf("comment label = %q", got)
		}
		if got := c3.Label(); got != "C3 bob's review" {
			t.Errorf("review label = %q", got)
		}
	})

	t.Run("short", func(t *testing.T) {
		cases := []struct {
			name string
			rec  Record
			want string
		}{
			{name: "nothing", rec: Record{}, want: "nothing unanswered"},
			{name: "answered only", rec: Record{Items: []Item{{ID: "C1", Unanswered: false}}}, want: "nothing unanswered"},
			{name: "unanswered only", rec: Record{Items: []Item{c1, c3}}, want: "2 unanswered"},
			{name: "one request", rec: Record{Requests: []Request{oneReq}}, want: "1 requests changes"},
			{name: "two requests", rec: Record{Requests: []Request{oneReq, {Author: "dave"}}}, want: "2 request changes"},
			{name: "both", rec: Record{Items: []Item{c1, c3}, Requests: []Request{oneReq}}, want: "2 unanswered \u00b7 1 requests changes"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := tc.rec.Short(); got != tc.want {
					t.Errorf("Short = %q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("sentence", func(t *testing.T) {
		five := []Item{
			c1,
			{ID: "C2", Kind: KindComment, Author: "ann", Unanswered: true},
			c3,
			{ID: "C4", Kind: KindComment, Author: "bob", Unanswered: true},
			{ID: "C5", Kind: KindReview, Author: "ann", Unanswered: true},
		}
		reqs := func(authors ...string) []Request {
			var out []Request
			for _, a := range authors {
				out = append(out, Request{Author: a})
			}
			return out
		}
		cases := []struct {
			name string
			rec  Record
			n    int
			want string
		}{
			{
				name: "both",
				rec:  Record{Items: []Item{c1, c3}, Requests: []Request{oneReq}},
				n:    2,
				want: "2 comments from colleagues are unanswered (C1 bob internal/x.go:336, C3 bob's review), and carol's review requests changes",
			},
			{
				name: "one",
				rec:  Record{Items: []Item{c1}},
				n:    2,
				want: "1 comment from a colleague is unanswered (C1 bob internal/x.go:336)",
			},
			{
				name: "more than n",
				rec:  Record{Items: five},
				n:    2,
				want: "5 comments from colleagues are unanswered (C1 bob internal/x.go:336, C2 ann's comment, and 3 more)",
			},
			{
				name: "n zero has no list",
				rec:  Record{Items: []Item{c1, c3}},
				n:    0,
				want: "2 comments from colleagues are unanswered",
			},
			{
				name: "n zero both",
				rec:  Record{Items: []Item{c1, c3}, Requests: []Request{oneReq}},
				n:    0,
				want: "2 comments from colleagues are unanswered, and carol's review requests changes",
			},
			{name: "one request", rec: Record{Requests: reqs("carol")}, n: 2, want: "carol's review requests changes"},
			{name: "two requests", rec: Record{Requests: reqs("carol", "dave")}, n: 2, want: "carol's and dave's reviews request changes"},
			{name: "three requests", rec: Record{Requests: reqs("carol", "dave", "erin")}, n: 2, want: "carol's, dave's and 1 more review requests changes"},
			{name: "four requests", rec: Record{Requests: reqs("carol", "dave", "erin", "frank")}, n: 2, want: "carol's, dave's and 2 more reviews request changes"},
			{name: "nothing", rec: Record{}, n: 2, want: ""},
			{name: "answered only", rec: Record{Items: []Item{{ID: "C1", Unanswered: false}}}, n: 2, want: ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := tc.rec.Sentence(tc.n); got != tc.want {
					t.Errorf("Sentence = %q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("text", func(t *testing.T) {
		if got := (&Record{}).Text(); got != "nothing from colleagues is unanswered, and none requests changes" {
			t.Errorf("nothing = %q", got)
		}
		answered := Record{Items: []Item{{ID: "C1", Unanswered: false}}}
		if got := answered.Text(); got != "nothing from colleagues is unanswered, and none requests changes" {
			t.Errorf("answered only = %q", got)
		}

		both := Record{Items: []Item{c1, c3}, Requests: []Request{oneReq}}
		wantBoth := "2 unanswered: C1 bob internal/x.go:336, C3 bob's review; carol requests changes" +
			"\n\nC1 bob internal/x.go:336\nhttps://example/1\n\nfix this" +
			"\n\nC3 bob's review\nhttps://example/3\n\nplease fix"
		if got := both.Text(); got != wantBoth {
			t.Errorf("Text = %q\nwant  %q", got, wantBoth)
		}

		outdated := Item{ID: "C1", Kind: KindThread, Author: "bob", Place: "a.go:1", URL: "u", Text: "t", Outdated: true, Unanswered: true}
		wantOutdated := "1 unanswered: C1 bob a.go:1\n\nC1 bob a.go:1 (outdated)\nu\n\nt"
		if got := (Record{Items: []Item{outdated}}).Text(); got != wantOutdated {
			t.Errorf("outdated Text = %q\nwant %q", got, wantOutdated)
		}

		for _, tc := range []struct {
			authors []string
			want    string
		}{
			{authors: []string{"carol"}, want: "carol requests changes"},
			{authors: []string{"carol", "dave"}, want: "carol and dave request changes"},
			{authors: []string{"carol", "dave", "erin"}, want: "carol, dave and erin request changes"},
		} {
			var reqs []Request
			for _, a := range tc.authors {
				reqs = append(reqs, Request{Author: a})
			}
			rec := Record{Requests: reqs}
			if got := rec.Text(); got != tc.want {
				t.Errorf("requests %v: Text = %q, want %q", tc.authors, got, tc.want)
			}
		}
	})
}

// Requests by the same author keep the order GitHub gave them.
func TestRequestsWithEqualAuthorsKeepTheirOrder(t *testing.T) {
	o1 := withState(remark("O1", "bob", at(1)), "CHANGES_REQUESTED")
	o1.URL = "https://example/1"
	o2 := withState(remark("O2", "bob", at(2)), "CHANGES_REQUESTED")
	o2.URL = "https://example/2"
	d := Read(github.Discussion{Opinions: []github.Remark{o1, o2}}, nil, Record{}, baseTime)
	if len(d.Requests) != 2 || d.Requests[0].URL != "https://example/1" || d.Requests[1].URL != "https://example/2" {
		t.Errorf("requests = %+v, want them in input order", d.Requests)
	}
}

// Existing items stay ordered by their numbers, not by the order the lists
// happened to arrive in.
func TestExistingItemsStayOrderedByTheirNumbers(t *testing.T) {
	last := Record{IDs: map[string]int{"M": 1, "T": 2}}
	d := github.Discussion{
		Threads:  []github.Thread{{ID: "T", Comments: []github.Remark{remark("tc", "bob", at(2))}}},
		Comments: []github.Remark{remark("M", "ann", at(1))},
	}
	rec := Read(d, nil, last, baseTime)
	if got := itemKeys(rec.Items); !reflect.DeepEqual(got, []string{"M", "T"}) {
		t.Errorf("items out of number order: %+v", rec.Items)
	}
	if got := itemIDs(rec.Items); !reflect.DeepEqual(got, []string{"C1", "C2"}) {
		t.Errorf("ids = %v, want C1, C2", got)
	}
}

// Items at the same time and of the same kind keep the order they were
// written in.
func TestItemsAtTheSameTimeOfTheSameKindKeepTheirOrder(t *testing.T) {
	d := github.Discussion{Comments: []github.Remark{
		remark("M1", "ann", at(1)),
		remark("M2", "bob", at(1)),
	}}
	rec := Read(d, nil, Record{}, baseTime)
	if got := itemKeys(rec.Items); !reflect.DeepEqual(got, []string{"M1", "M2"}) {
		t.Errorf("items out of written order: %+v", rec.Items)
	}
	if got := itemIDs(rec.Items); !reflect.DeepEqual(got, []string{"C1", "C2"}) {
		t.Errorf("ids = %v, want C1, C2", got)
	}
}

func itemKeys(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Key
	}
	return out
}

func itemIDs(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

// A named bot counts as a colleague in every list, and counts nowhere when not named.
func TestANamedBotCountsInEveryList(t *testing.T) {
	bot := func(id, body string) github.Remark {
		r := remark(id, "review-bot[bot]", at(1))
		r.Author = botAuthor("review-bot[bot]")
		r.Association = "NONE"
		r.Body = body
		return r
	}
	thread := bot("T1", "thread from bot")
	threadComments := github.Thread{ID: "T1", Comments: []github.Remark{thread}}
	review := bot("R1", "please fix")
	opinion := withState(bot("O1", "opinion"), "CHANGES_REQUESTED")
	for _, c := range []struct {
		name  string
		disc  github.Discussion
		check func(t *testing.T, rec Record)
	}{
		{
			name: "thread",
			disc: github.Discussion{Threads: []github.Thread{threadComments}},
			check: func(t *testing.T, rec Record) {
				if len(rec.Items) != 1 || rec.Items[0].Kind != KindThread || rec.Items[0].Author != "review-bot[bot]" {
					t.Errorf("items = %+v, want one thread by review-bot[bot]", rec.Items)
				}
			},
		},
		{
			name: "review",
			disc: github.Discussion{Reviews: []github.Remark{review}},
			check: func(t *testing.T, rec Record) {
				if len(rec.Items) != 1 || rec.Items[0].Kind != KindReview || rec.Items[0].Author != "review-bot[bot]" {
					t.Errorf("items = %+v, want one review by review-bot[bot]", rec.Items)
				}
			},
		},
		{
			name: "opinion",
			disc: github.Discussion{Opinions: []github.Remark{opinion}},
			check: func(t *testing.T, rec Record) {
				if len(rec.Requests) != 1 || rec.Requests[0].Author != "review-bot[bot]" {
					t.Errorf("requests = %+v, want one by review-bot[bot]", rec.Requests)
				}
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Run("named", func(t *testing.T) {
				rec := Read(c.disc, []string{"review-bot"}, Record{}, baseTime)
				c.check(t, rec)
			})
			t.Run("unnamed", func(t *testing.T) {
				rec := Read(c.disc, nil, Record{}, baseTime)
				if len(rec.Items) != 0 || len(rec.Requests) != 0 {
					t.Errorf("record = %+v, want no items or requests", rec)
				}
			})
		})
	}
}

// A single unanswered comment has singular words in Short and Sentence.
func TestOneUnansweredComment(t *testing.T) {
	rec := Record{Items: []Item{{ID: "C1", Kind: KindComment, Author: "ann", Unanswered: true}}}
	if got := rec.Sentence(0); got != "1 comment from a colleague is unanswered" {
		t.Errorf("Sentence(0) = %q", got)
	}
	if got := rec.Sentence(1); got != "1 comment from a colleague is unanswered (C1 ann's comment)" {
		t.Errorf("Sentence(1) = %q", got)
	}
	if got := rec.Short(); got != "1 unanswered" {
		t.Errorf("Short() = %q", got)
	}
}

// A comment's item carries its URL.
func TestCommentURL(t *testing.T) {
	rec := Read(github.Discussion{Comments: []github.Remark{remark("C1", "ann", at(1))}}, nil, Record{}, baseTime)
	if len(rec.Items) != 1 || rec.Items[0].URL != "https://github.com/o/r/C1" {
		t.Errorf("items = %+v, want C1 with its URL", rec.Items)
	}
}

// The on-disk record shows the kinds as thread, comment and review.
func TestTheRecordFileFormat(t *testing.T) {
	dir, err := run.Create(t.TempDir(), "r-format")
	if err != nil {
		t.Fatal(err)
	}
	rec := Record{
		At: baseTime,
		Items: []Item{
			{ID: "C1", Key: "T1", Kind: KindThread, Author: "bob", URL: "https://example/thread", Place: "a.go:1", Outdated: true, Text: "fix this", Unanswered: true},
			{ID: "C2", Key: "M1", Kind: KindComment, Author: "ann", URL: "https://example/comment", Text: "look", Unanswered: false},
			{ID: "C3", Key: "R1", Kind: KindReview, Author: "carol", URL: "https://example/review", Text: "please fix", Unanswered: true},
		},
		Requests: []Request{{Author: "carol", URL: "https://example/request"}},
		IDs:      map[string]int{"T1": 1, "M1": 2, "R1": 3},
	}
	if err := rec.Save(dir); err != nil {
		t.Fatal(err)
	}
	b, err := dir.ReadFile("colleagues.json")
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "at": "2026-12-16T12:00:00Z",
  "items": [
    {
      "id": "C1",
      "key": "T1",
      "kind": "thread",
      "author": "bob",
      "url": "https://example/thread",
      "place": "a.go:1",
      "outdated": true,
      "text": "fix this",
      "unanswered": true
    },
    {
      "id": "C2",
      "key": "M1",
      "kind": "comment",
      "author": "ann",
      "url": "https://example/comment",
      "text": "look",
      "unanswered": false
    },
    {
      "id": "C3",
      "key": "R1",
      "kind": "review",
      "author": "carol",
      "url": "https://example/review",
      "text": "please fix",
      "unanswered": true
    }
  ],
  "requests": [
    {
      "author": "carol",
      "url": "https://example/request"
    }
  ],
  "ids": {
    "M1": 2,
    "R1": 3,
    "T1": 1
  }
}
`
	if string(b) != want {
		t.Errorf("colleagues.json:\n got %q\nwant %q", string(b), want)
	}
}
