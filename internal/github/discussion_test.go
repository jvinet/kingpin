package github

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// loggedCalls reads fakeGH's log, splitting it at the start of each call. A
// call's GraphQL query has newlines, so a line is not a call.
func loggedCalls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(b), "api graphql ")
	if parts[0] != "" {
		t.Fatalf("log does not start with api graphql: %q", b)
	}
	var calls []string
	for _, p := range parts[1:] {
		calls = append(calls, strings.TrimSuffix(p, "\n"))
	}
	return calls
}

func remarkIDs(rs []Remark) []string {
	ids := make([]string, len(rs))
	for i, r := range rs {
		ids[i] = r.ID
	}
	return ids
}

func threadIDs(ts []Thread) []string {
	ids := make([]string, len(ts))
	for i, th := range ts {
		ids[i] = th.ID
	}
	return ids
}

// Every field of a review, a thread comment, a conversation comment and an
// opinion arrives, including a null author, a Bot, a draft comment and an
// outdated thread whose line is null.
func TestDiscussionReadsEveryField(t *testing.T) {
	fakeGH(t, `*"-F number=5 -F reviews=true -F reviewsAfter=null -F threads=true -F threadsAfter=null -F comments=true -F commentsAfter=null -F opinions=true -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false,"endCursor":"rv1"},"nodes":[
      {"id":"R1","url":"https://github.com/o/r/pull/5#pullrequestreview-1","body":"Summary text","state":"APPROVED","isMinimized":true,"authorAssociation":"MEMBER","viewerDidAuthor":false,"at":"2026-12-16T10:00:00Z","author":{"__typename":"User","login":"alice"}}
    ]},
    "reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":"th1"},"nodes":[
      {"id":"PRRT_1","isResolved":true,"isOutdated":true,"path":"internal/x.go","line":null,
       "comments":{"pageInfo":{"hasNextPage":false,"endCursor":"tc1"},"nodes":[
         {"id":"C1","url":"https://github.com/o/r/pull/5#discussion_r1","body":"Fix this","state":"SUBMITTED","isMinimized":false,"authorAssociation":"CONTRIBUTOR","viewerDidAuthor":true,"at":"2026-12-16T11:00:00Z","author":{"__typename":"Bot","login":"review-bot"}},
         {"id":"C2","url":"https://github.com/o/r/pull/5#discussion_r2","body":"Draft note","state":"PENDING","isMinimized":false,"authorAssociation":"NONE","viewerDidAuthor":false,"at":null,"author":null}
       ]}
      }
    ]},
    "comments":{"pageInfo":{"hasNextPage":false,"endCursor":"cm1"},"nodes":[
      {"id":"IC1","url":"https://github.com/o/r/pull/5#issuecomment-1","body":"Looks good","isMinimized":false,"authorAssociation":"OWNER","viewerDidAuthor":false,"at":"2026-12-16T12:00:00Z","author":{"__typename":"User","login":"bob"}}
    ]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false,"endCursor":"op1"},"nodes":[
      {"id":"R2","url":"https://github.com/o/r/pull/5#pullrequestreview-2","body":"Please fix","state":"CHANGES_REQUESTED","isMinimized":false,"authorAssociation":"MEMBER","viewerDidAuthor":false,"at":"2026-12-16T13:00:00Z","author":{"__typename":"User","login":"carol"}}
    ]}
  }}}}';;`)

	got, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	want := Discussion{
		Reviews: []Remark{{
			ID:          "R1",
			URL:         "https://github.com/o/r/pull/5#pullrequestreview-1",
			Body:        "Summary text",
			State:       "APPROVED",
			Minimized:   true,
			Association: "MEMBER",
			Mine:        false,
			At:          time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
			Author:      &Author{Type: "User", Login: "alice"},
		}},
		Threads: []Thread{{
			ID:       "PRRT_1",
			Resolved: true,
			Outdated: true,
			Path:     "internal/x.go",
			Line:     0,
			Comments: []Remark{
				{
					ID:          "C1",
					URL:         "https://github.com/o/r/pull/5#discussion_r1",
					Body:        "Fix this",
					State:       "SUBMITTED",
					Minimized:   false,
					Association: "CONTRIBUTOR",
					Mine:        true,
					At:          time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC),
					Author:      &Author{Type: "Bot", Login: "review-bot"},
				},
				{
					ID:          "C2",
					URL:         "https://github.com/o/r/pull/5#discussion_r2",
					Body:        "Draft note",
					State:       "PENDING",
					Minimized:   false,
					Association: "NONE",
					Mine:        false,
					At:          time.Time{},
					Author:      nil,
				},
			},
		}},
		Comments: []Remark{{
			ID:          "IC1",
			URL:         "https://github.com/o/r/pull/5#issuecomment-1",
			Body:        "Looks good",
			State:       "",
			Minimized:   false,
			Association: "OWNER",
			Mine:        false,
			At:          time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
			Author:      &Author{Type: "User", Login: "bob"},
		}},
		Opinions: []Remark{{
			ID:          "R2",
			URL:         "https://github.com/o/r/pull/5#pullrequestreview-2",
			Body:        "Please fix",
			State:       "CHANGES_REQUESTED",
			Minimized:   false,
			Association: "MEMBER",
			Mine:        false,
			At:          time.Date(2026, 12, 16, 13, 0, 0, 0, time.UTC),
			Author:      &Author{Type: "User", Login: "carol"},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got:\n%+v\nwant:\n%+v", got, want)
	}
}

// Each list continues from its own cursor, and a call asks only for the lists
// that have more; one list here has a third page.
func TestDiscussionFollowsEveryListsPages(t *testing.T) {
	log := fakeGH(t, `*"-F number=5 -F reviews=true -F reviewsAfter=null -F threads=true -F threadsAfter=null -F comments=true -F commentsAfter=null -F opinions=true -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":true,"endCursor":"r1"},"nodes":[{"id":"R1"}]},
    "reviewThreads":{"pageInfo":{"hasNextPage":true,"endCursor":"t1"},"nodes":[{"id":"T1"}]},
    "comments":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[{"id":"C1"}]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":true,"endCursor":"o1"},"nodes":[{"id":"O1"}]}
  }}}}';;
*"-f reviewsAfter=r1 -F threads=true -f threadsAfter=t1 -F comments=true -f commentsAfter=c1 -F opinions=true -f opinionsAfter=o1"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false,"endCursor":"r2"},"nodes":[{"id":"R2"}]},
    "reviewThreads":{"pageInfo":{"hasNextPage":true,"endCursor":"t2"},"nodes":[{"id":"T2"}]},
    "comments":{"pageInfo":{"hasNextPage":false,"endCursor":"c2"},"nodes":[{"id":"C2"}]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false,"endCursor":"o2"},"nodes":[{"id":"O2"}]}
  }}}}';;
*"-F reviews=false -F reviewsAfter=null -F threads=true -f threadsAfter=t2 -F comments=false -F commentsAfter=null -F opinions=false -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":"t3"},"nodes":[{"id":"T3"}]}
  }}}}';;`)

	d, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := remarkIDs(d.Reviews); !reflect.DeepEqual(got, []string{"R1", "R2"}) {
		t.Errorf("reviews = %v", got)
	}
	if got := threadIDs(d.Threads); !reflect.DeepEqual(got, []string{"T1", "T2", "T3"}) {
		t.Errorf("threads = %v", got)
	}
	if got := remarkIDs(d.Comments); !reflect.DeepEqual(got, []string{"C1", "C2"}) {
		t.Errorf("comments = %v", got)
	}
	if got := remarkIDs(d.Opinions); !reflect.DeepEqual(got, []string{"O1", "O2"}) {
		t.Errorf("opinions = %v", got)
	}

	calls := loggedCalls(t, log)
	if len(calls) != 3 {
		t.Fatalf("calls = %d, want 3:\n%s", len(calls), strings.Join(calls, "\n"))
	}
	if !strings.HasSuffix(calls[1], "-F number=5 -F reviews=true -f reviewsAfter=r1 -F threads=true -f threadsAfter=t1 -F comments=true -f commentsAfter=c1 -F opinions=true -f opinionsAfter=o1") {
		t.Errorf("second call:\n%s", calls[1])
	}
	if !strings.HasSuffix(calls[2], "-F number=5 -F reviews=false -F reviewsAfter=null -F threads=true -f threadsAfter=t2 -F comments=false -F commentsAfter=null -F opinions=false -F opinionsAfter=null") {
		t.Errorf("third call:\n%s", calls[2])
	}
}

// A list whose first page ends is never asked for again, and its nodes are
// kept once.
func TestDiscussionDoesNotAskForAnEndedListAgain(t *testing.T) {
	log := fakeGH(t, `*"-F number=5 -F reviews=true -F reviewsAfter=null -F threads=true -F threadsAfter=null -F comments=true -F commentsAfter=null -F opinions=true -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":true,"endCursor":"r1"},"nodes":[{"id":"R1"}]},
    "reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"T1"}]},
    "comments":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"C1"}]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"O1"}]}
  }}}}';;
*"-f reviewsAfter=r1 -F threads=false -F threadsAfter=null -F comments=false -F commentsAfter=null -F opinions=false -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"R2"}]}
  }}}}';;`)

	d, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := remarkIDs(d.Reviews); !reflect.DeepEqual(got, []string{"R1", "R2"}) {
		t.Errorf("reviews = %v", got)
	}
	if got := threadIDs(d.Threads); !reflect.DeepEqual(got, []string{"T1"}) {
		t.Errorf("threads = %v", got)
	}
	if got := remarkIDs(d.Comments); !reflect.DeepEqual(got, []string{"C1"}) {
		t.Errorf("comments = %v", got)
	}
	if got := remarkIDs(d.Opinions); !reflect.DeepEqual(got, []string{"O1"}) {
		t.Errorf("opinions = %v", got)
	}
	calls := loggedCalls(t, log)
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2:\n%s", len(calls), strings.Join(calls, "\n"))
	}
	for _, list := range []string{"threads", "comments", "opinions"} {
		if strings.Count(strings.Join(calls, "\n"), "-F "+list+"=true") != 1 {
			t.Errorf("%s was asked for more than once:\n%s", list, strings.Join(calls, "\n"))
		}
	}
}

// A thread with more than 100 comments is read with its own query, page by
// page, after the main lists; a thread with no more pages causes no call.
func TestDiscussionReadsTheRestOfAThread(t *testing.T) {
	log := fakeGH(t, `*"-F number=5 -F reviews=true -F reviewsAfter=null -F threads=true -F threadsAfter=null -F comments=true -F commentsAfter=null -F opinions=true -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[
      {"id":"T0","isResolved":false,"isOutdated":false,"path":"z.go","line":1,
       "comments":{"pageInfo":{"hasNextPage":false,"endCursor":"tc0"},"nodes":[{"id":"C0"}]}},
      {"id":"T1","isResolved":false,"isOutdated":false,"path":"a.go","line":10,
       "comments":{"pageInfo":{"hasNextPage":true,"endCursor":"tc1"},"nodes":[{"id":"C1"}]}},
      {"id":"T2","isResolved":false,"isOutdated":false,"path":"b.go","line":20,
       "comments":{"pageInfo":{"hasNextPage":false,"endCursor":"tc9"},"nodes":[{"id":"C9"}]}}
    ]},
    "comments":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]}
  }}}}';;
*"-f id=T1 -f after=tc1"*)
  echo '{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"tc2"},"nodes":[{"id":"C2"},{"id":"C3"}]}}}}';;
*"-f id=T1 -f after=tc2"*)
  echo '{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":false,"endCursor":"tc3"},"nodes":[{"id":"C4"}]}}}}';;`)

	d, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := threadIDs(d.Threads); !reflect.DeepEqual(got, []string{"T0", "T1", "T2"}) {
		t.Errorf("threads = %v", got)
	}
	for i, want := range []struct {
		path string
		line int
	}{{"z.go", 1}, {"a.go", 10}, {"b.go", 20}} {
		th := d.Threads[i]
		if th.Path != want.path || th.Line != want.line || th.Resolved || th.Outdated {
			t.Errorf("thread %d = %+v, want path %q line %d, not resolved or outdated", i, th, want.path, want.line)
		}
	}
	if got := remarkIDs(d.Threads[0].Comments); !reflect.DeepEqual(got, []string{"C0"}) {
		t.Errorf("T0 comments = %v", got)
	}
	if got := remarkIDs(d.Threads[1].Comments); !reflect.DeepEqual(got, []string{"C1", "C2", "C3", "C4"}) {
		t.Errorf("T1 comments = %v", got)
	}
	if got := remarkIDs(d.Threads[2].Comments); !reflect.DeepEqual(got, []string{"C9"}) {
		t.Errorf("T2 comments = %v", got)
	}

	calls := loggedCalls(t, log)
	if len(calls) != 3 {
		t.Fatalf("calls = %d, want 3:\n%s", len(calls), strings.Join(calls, "\n"))
	}
	if want := "-f query=" + discussionQuery + " -f owner=o -f name=r -F number=5 "; !strings.HasPrefix(calls[0], want) {
		t.Errorf("first call does not start with %q:\n%s", want, calls[0])
	}
	if want := "-f query=" + threadCommentsQuery + " -f id=T1 -f after=tc1"; calls[1] != want {
		t.Errorf("first thread call:\n got %q\nwant %q", calls[1], want)
	}
	if !strings.Contains(calls[2], "-f id=T1 -f after=tc2") {
		t.Errorf("second thread call:\n%s", calls[2])
	}
	for _, c := range calls[1:] {
		if strings.Contains(c, "id=T2") {
			t.Errorf("T2 was asked for again:\n%s", c)
		}
	}
}

// The fake gh answers any query, so only GitHub can check one. Run a changed
// query against GitHub, on a PR whose lists have more than one page, before
// you change its file.
func TestTheQueriesAreTheFilesOnes(t *testing.T) {
	for _, c := range []struct {
		name, file, want string
	}{
		{"discussion", "discussion.graphql", discussionQuery},
		{"thread comments", "thread-comments.graphql", threadCommentsQuery},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("testdata", c.file))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSuffix(string(b), "\n"); got != c.want {
				t.Errorf("testdata/%s differs from its constant", c.file)
			}
		})
	}
}

// A failed gh call names only gh api graphql, not the query.
func TestDiscussionGHFailure(t *testing.T) {
	fakeGH(t, `*"-f owner=o -f name=r -F number=5"*)
  echo "gh: Could not resolve to a PullRequest with the number of 5." >&2
  exit 1;;`)

	_, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	want := "gh api graphql: exit status 1: gh: Could not resolve to a PullRequest with the number of 5."
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

// A failed thread page returns its error.
func TestDiscussionThreadPageFailure(t *testing.T) {
	fakeGH(t, `*"-f owner=o -f name=r -F number=5"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[
      {"id":"T1","comments":{"pageInfo":{"hasNextPage":true,"endCursor":"tc1"},"nodes":[{"id":"C1"}]}}
    ]},
    "comments":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]}
  }}}}';;
*"-f id=T1 -f after=tc1"*)
  echo "gh: thread gone" >&2
  exit 1;;`)

	_, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	want := "gh api graphql: exit status 1: gh: thread gone"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

// Output that is not JSON is an error that names gh api graphql.
func TestDiscussionRejectsNonJSON(t *testing.T) {
	fakeGH(t, `*"-f owner=o -f name=r -F number=5"*)
  echo "this is not JSON"; exit 0;;`)

	_, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	if err == nil || !strings.HasPrefix(err.Error(), "gh api graphql: ") {
		t.Fatalf("error = %v", err)
	}
	var se *json.SyntaxError
	if !errors.As(err, &se) {
		t.Errorf("error %v is %T, want a *json.SyntaxError", err, err)
	}
}

// A null pull request is an error, not an empty Discussion, and so is a null
// repository.
func TestDiscussionRejectsANullPullRequest(t *testing.T) {
	fakeGH(t, `*"-f owner=o -f name=r -F number=5"*)
  echo '{"data":{"repository":{"pullRequest":null}}}'; exit 0;;
*"-f owner=o -f name=r -F number=6"*)
  echo '{"data":{"repository":null}}'; exit 0;;`)

	for _, n := range []int{5, 6} {
		_, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), n)
		want := "o/r#" + strconv.Itoa(n) + ": no pull request"
		if err == nil || err.Error() != want {
			t.Fatalf("n=%d: error = %v, want %q", n, err, want)
		}
	}
}

// An all-digit owner is sent as a string, not a number.
func TestDiscussionSendsAnAllDigitOwnerAsAString(t *testing.T) {
	log := fakeGH(t, `*"-f owner=123 -f name=r"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "comments":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]}
  }}}}';;`)

	if _, err := (&Client{Slug: "123/r"}).Discussion(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	if calls := loggedCalls(t, log); len(calls) != 1 || !strings.Contains(calls[0], "-f owner=123 -f name=r") {
		t.Errorf("calls:\n%s", strings.Join(calls, "\n"))
	}
}

// The last list still has pages after the other three have ended.
func TestDiscussionReadsTheLastListAlone(t *testing.T) {
	log := fakeGH(t, `*"-F number=5 -F reviews=true -F reviewsAfter=null -F threads=true -F threadsAfter=null -F comments=true -F commentsAfter=null -F opinions=true -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"R1"}]},
    "reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"T1"}]},
    "comments":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"C1"}]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":true,"endCursor":"o1"},"nodes":[{"id":"O1"}]}
  }}}}';;
*"-F reviews=false -F reviewsAfter=null -F threads=false -F threadsAfter=null -F comments=false -F commentsAfter=null -F opinions=true -f opinionsAfter=o1"*)
  echo '{"data":{"repository":{"pullRequest":{
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false,"endCursor":"o2"},"nodes":[{"id":"O2"}]}
  }}}}';;`)

	d, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := remarkIDs(d.Opinions); !reflect.DeepEqual(got, []string{"O1", "O2"}) {
		t.Errorf("opinions = %v, want O1, O2", got)
	}
	if calls := loggedCalls(t, log); len(calls) != 2 {
		t.Errorf("calls = %d, want 2:\n%s", len(calls), strings.Join(calls, "\n"))
	}
}

// The review threads list still has pages after the other three have ended.
func TestDiscussionReadsThreadsAlone(t *testing.T) {
	log := fakeGH(t, `*"-F number=5 -F reviews=true -F reviewsAfter=null -F threads=true -F threadsAfter=null -F comments=true -F commentsAfter=null -F opinions=true -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "reviewThreads":{"pageInfo":{"hasNextPage":true,"endCursor":"t1"},"nodes":[{"id":"T1","comments":{"pageInfo":{"hasNextPage":false},"nodes":[]}}]},
    "comments":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]}
  }}}}';;
*"-F reviews=false -F reviewsAfter=null -F threads=true -f threadsAfter=t1 -F comments=false -F commentsAfter=null -F opinions=false -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":"t2"},"nodes":[{"id":"T2","comments":{"pageInfo":{"hasNextPage":false},"nodes":[]}}]}
  }}}}';;`)

	d, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, th := range d.Threads {
		ids = append(ids, th.ID)
	}
	if !reflect.DeepEqual(ids, []string{"T1", "T2"}) {
		t.Errorf("threads = %v, want T1, T2", ids)
	}
	if calls := loggedCalls(t, log); len(calls) != 2 {
		t.Errorf("calls = %d, want 2:\n%s", len(calls), strings.Join(calls, "\n"))
	}
}

// The conversation comments list still has pages after the other three have
// ended.
func TestDiscussionReadsCommentsAlone(t *testing.T) {
	log := fakeGH(t, `*"-F number=5 -F reviews=true -F reviewsAfter=null -F threads=true -F threadsAfter=null -F comments=true -F commentsAfter=null -F opinions=true -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "reviews":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]},
    "comments":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[{"id":"M1"}]},
    "latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]}
  }}}}';;
*"-F reviews=false -F reviewsAfter=null -F threads=false -F threadsAfter=null -F comments=true -f commentsAfter=c1 -F opinions=false -F opinionsAfter=null"*)
  echo '{"data":{"repository":{"pullRequest":{
    "comments":{"pageInfo":{"hasNextPage":false,"endCursor":"c2"},"nodes":[{"id":"M2"}]}
  }}}}';;`)

	d, err := (&Client{Slug: "o/r"}).Discussion(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range d.Comments {
		ids = append(ids, c.ID)
	}
	if !reflect.DeepEqual(ids, []string{"M1", "M2"}) {
		t.Errorf("comments = %v, want M1, M2", ids)
	}
	if calls := loggedCalls(t, log); len(calls) != 2 {
		t.Errorf("calls = %d, want 2:\n%s", len(calls), strings.Join(calls, "\n"))
	}
}
