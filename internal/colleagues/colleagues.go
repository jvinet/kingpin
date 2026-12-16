// Package colleagues decides which comments from colleagues on a pull request
// are unanswered, numbers them across reads, and writes the words that
// describe them.
package colleagues

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/printable"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// The kinds of item a colleague wrote.
const (
	KindThread  = "thread"
	KindComment = "comment"
	KindReview  = "review"
)

// Record is what the PR's discussion was on the last read, and the numbers
// every item ever read keeps.
type Record struct {
	At       time.Time      `json:"at"`       // when GitHub was read; zero: never
	Items    []Item         `json:"items"`    // answered ones too, by their numbers
	Requests []Request      `json:"requests"` // the requests for changes that stand, by author
	IDs      map[string]int `json:"ids"`      // every item ever read: GitHub's node ID → its number
}

// Item is a thread, comment or review a colleague wrote.
type Item struct {
	ID         string `json:"id"`   // C1, C2, …
	Key        string `json:"key"`  // GitHub's node ID
	Kind       string `json:"kind"` // KindThread, KindComment, KindReview: "thread", "comment", "review"
	Author     string `json:"author"`
	URL        string `json:"url"`
	Place      string `json:"place,omitempty"` // a thread's path:line, or its path when GitHub gives no line
	Outdated   bool   `json:"outdated,omitempty"`
	Text       string `json:"text"`
	Unanswered bool   `json:"unanswered"`
}

// Request is a review that requests changes and still stands.
type Request struct {
	Author string `json:"author"`
	URL    string `json:"url"`
}

type writer int

const (
	writerNobody writer = iota
	writerPerson
	writerColleague
)

func botKey(s string) string {
	s = strings.ToLower(s)
	return strings.TrimSuffix(s, "[bot]")
}

func isBotName(login string, bots []string) bool {
	key := botKey(login)
	for _, b := range bots {
		if botKey(b) == key {
			return true
		}
	}
	return false
}

func writerOf(r github.Remark, bots []string) writer {
	if r.Author == nil {
		return writerNobody
	}
	if r.Mine {
		return writerPerson
	}
	if r.Author.Type == "Bot" {
		if isBotName(r.Author.Login, bots) {
			return writerColleague
		}
		return writerNobody
	}
	switch r.Association {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return writerColleague
	}
	return writerNobody
}

func skipped(r github.Remark, w writer) bool {
	if r.Minimized || r.State == "PENDING" || r.State == "DISMISSED" {
		return true
	}
	return w == writerPerson && review.Marked(r.Body)
}

func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(printable.Text(s, '\t'))
}

func cleanLine(s string) string {
	return printable.Line(s)
}

type draft struct {
	item Item
	at   time.Time
	rank int
	num  int
}

// Read decides from one GitHub discussion what colleagues wrote that stands
// unanswered, and numbers every item, keeping last's numbers. It does not
// change last.
func Read(d github.Discussion, bots []string, last Record, now time.Time) Record {
	ids := make(map[string]int, len(last.IDs))
	for k, n := range last.IDs {
		ids[k] = n
	}
	out := Record{At: now, IDs: ids}

	// The person's last word in the conversation answers comments and reviews.
	var personAt time.Time
	personAnswered := false
	for _, r := range d.Comments {
		w := writerOf(r, bots)
		if w != writerPerson || skipped(r, w) {
			continue
		}
		if !personAnswered || r.At.After(personAt) {
			personAt = r.At
			personAnswered = true
		}
	}

	var drafts []draft
	for _, th := range d.Threads {
		var shown []github.Remark
		var lastColleague, lastPerson github.Remark
		var firstColleagueAt time.Time
		hasColleague, hasPerson, hasFirst := false, false, false
		for _, r := range th.Comments {
			w := writerOf(r, bots)
			if w == writerNobody || skipped(r, w) {
				continue
			}
			shown = append(shown, r)
			if w == writerColleague {
				if !hasColleague || !r.At.Before(lastColleague.At) {
					lastColleague = r
					hasColleague = true
				}
				if !hasFirst || r.At.Before(firstColleagueAt) {
					firstColleagueAt = r.At
					hasFirst = true
				}
				continue
			}
			if !hasPerson || !r.At.Before(lastPerson.At) {
				lastPerson = r
				hasPerson = true
			}
		}
		if !hasColleague {
			continue
		}
		sort.SliceStable(shown, func(i, j int) bool { return shown[i].At.Before(shown[j].At) })
		parts := make([]string, 0, len(shown))
		for _, r := range shown {
			parts = append(parts, cleanLine(r.Author.Login)+":\n"+cleanText(r.Body))
		}
		place := cleanLine(th.Path)
		if th.Line != 0 {
			place = fmt.Sprintf("%s:%d", place, th.Line)
		}
		unanswered := !th.Resolved && (!hasPerson || !lastPerson.At.After(lastColleague.At))
		drafts = append(drafts, draft{
			item: Item{
				Key:        th.ID,
				Kind:       KindThread,
				Author:     cleanLine(lastColleague.Author.Login),
				URL:        cleanLine(lastColleague.URL),
				Place:      place,
				Outdated:   th.Outdated,
				Text:       strings.Join(parts, "\n\n"),
				Unanswered: unanswered,
			},
			at:   firstColleagueAt,
			rank: 0,
		})
	}

	for _, r := range d.Comments {
		w := writerOf(r, bots)
		if w != writerColleague || skipped(r, w) {
			continue
		}
		drafts = append(drafts, draft{
			item: Item{
				Key:        r.ID,
				Kind:       KindComment,
				Author:     cleanLine(r.Author.Login),
				URL:        cleanLine(r.URL),
				Text:       cleanText(r.Body),
				Unanswered: !personAnswered || !personAt.After(r.At),
			},
			at:   r.At,
			rank: 1,
		})
	}

	for _, r := range d.Reviews {
		w := writerOf(r, bots)
		if w != writerColleague || skipped(r, w) {
			continue
		}
		text := cleanText(r.Body)
		if text == "" {
			continue
		}
		drafts = append(drafts, draft{
			item: Item{
				Key:        r.ID,
				Kind:       KindReview,
				Author:     cleanLine(r.Author.Login),
				URL:        cleanLine(r.URL),
				Text:       text,
				Unanswered: !personAnswered || !personAt.After(r.At),
			},
			at:   r.At,
			rank: 2,
		})
	}

	for _, r := range d.Opinions {
		w := writerOf(r, bots)
		if w != writerColleague || r.State != "CHANGES_REQUESTED" {
			continue
		}
		out.Requests = append(out.Requests, Request{
			Author: cleanLine(r.Author.Login),
			URL:    cleanLine(r.URL),
		})
	}
	sort.SliceStable(out.Requests, func(i, j int) bool { return out.Requests[i].Author < out.Requests[j].Author })

	next := 1
	for _, n := range last.IDs {
		if n >= next {
			next = n + 1
		}
	}
	var fresh []*draft
	for i := range drafts {
		if n, ok := ids[drafts[i].item.Key]; ok {
			drafts[i].num = n
			drafts[i].item.ID = "C" + strconv.Itoa(n)
			continue
		}
		fresh = append(fresh, &drafts[i])
	}
	sort.SliceStable(fresh, func(i, j int) bool {
		a, b := fresh[i], fresh[j]
		if !a.at.Equal(b.at) {
			return a.at.Before(b.at)
		}
		return a.rank < b.rank
	})
	for _, f := range fresh {
		f.num = next
		f.item.ID = "C" + strconv.Itoa(next)
		ids[f.item.Key] = next
		next++
	}
	sort.SliceStable(drafts, func(i, j int) bool { return drafts[i].num < drafts[j].num })
	out.Items = make([]Item, len(drafts))
	for i, dr := range drafts {
		out.Items[i] = dr.item
	}
	return out
}

// Load reads colleagues.json from a run directory. A run that has not read
// its pull request yet has no file, which is an empty Record.
func Load(dir *run.Dir) (Record, error) {
	path := dir.File("colleagues.json")
	var r Record
	if err := dir.ReadJSON(path, &r); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Record{}, nil
		}
		return Record{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// Save writes r to colleagues.json in the run directory.
func (r Record) Save(dir *run.Dir) error {
	return dir.WriteJSON(dir.File("colleagues.json"), r)
}

// Same reports whether r and o have the same items and requests. The time
// and the IDs map do not count, and nil is the same as empty.
func (r Record) Same(o Record) bool {
	return slices.Equal(r.Items, o.Items) && slices.Equal(r.Requests, o.Requests)
}

// Open returns the unanswered items, in their order.
func (r Record) Open() []Item {
	var open []Item
	for _, it := range r.Items {
		if it.Unanswered {
			open = append(open, it)
		}
	}
	return open
}

// Outstanding reports whether any item is unanswered or any request stands.
func (r Record) Outstanding() bool {
	if len(r.Requests) > 0 {
		return true
	}
	for _, it := range r.Items {
		if it.Unanswered {
			return true
		}
	}
	return false
}

// Label names an item in a line: its number, author and place or kind.
func (i Item) Label() string {
	switch i.Kind {
	case KindThread:
		return i.ID + " " + i.Author + " " + i.Place
	case KindComment:
		return i.ID + " " + i.Author + "'s comment"
	}
	return i.ID + " " + i.Author + "'s review"
}

func requestCount(n int) string {
	if n == 1 {
		return "1 requests changes"
	}
	return fmt.Sprintf("%d request changes", n)
}

// Short is the one-line summary of what is outstanding.
func (r Record) Short() string {
	var parts []string
	if n := len(r.Open()); n > 0 {
		parts = append(parts, fmt.Sprintf("%d unanswered", n))
	}
	if n := len(r.Requests); n > 0 {
		parts = append(parts, requestCount(n))
	}
	if len(parts) == 0 {
		return "nothing unanswered"
	}
	return strings.Join(parts, " · ")
}

func sentenceRequests(reqs []Request) string {
	switch len(reqs) {
	case 1:
		return reqs[0].Author + "'s review requests changes"
	case 2:
		return reqs[0].Author + "'s and " + reqs[1].Author + "'s reviews request changes"
	default:
		rest := len(reqs) - 2
		if rest == 1 {
			return fmt.Sprintf("%s's, %s's and 1 more review requests changes", reqs[0].Author, reqs[1].Author)
		}
		return fmt.Sprintf("%s's, %s's and %d more reviews request changes", reqs[0].Author, reqs[1].Author, rest)
	}
}

// Sentence is what is outstanding as part of a sentence, with at most n of
// the unanswered items named, and no full stop.
func (r Record) Sentence(n int) string {
	open := r.Open()
	var parts []string
	if len(open) > 0 {
		var b strings.Builder
		if len(open) == 1 {
			b.WriteString("1 comment from a colleague is unanswered")
		} else {
			fmt.Fprintf(&b, "%d comments from colleagues are unanswered", len(open))
		}
		if n > 0 {
			shown := min(n, len(open))
			labels := make([]string, 0, shown)
			for _, it := range open[:shown] {
				labels = append(labels, it.Label())
			}
			if len(open) > shown {
				fmt.Fprintf(&b, " (%s, and %d more)", strings.Join(labels, ", "), len(open)-shown)
			} else {
				fmt.Fprintf(&b, " (%s)", strings.Join(labels, ", "))
			}
		}
		parts = append(parts, b.String())
	}
	if len(r.Requests) > 0 {
		parts = append(parts, sentenceRequests(r.Requests))
	}
	return strings.Join(parts, ", and ")
}

func joinAnd(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	if len(names) == 2 {
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func textRequests(reqs []Request) string {
	names := make([]string, len(reqs))
	for i, r := range reqs {
		names[i] = r.Author
	}
	verb := "request changes"
	if len(names) == 1 {
		verb = "requests changes"
	}
	return joinAnd(names) + " " + verb
}

// Text is the whole event text: what is outstanding, then every open item's
// label, URL and words.
func (r Record) Text() string {
	open := r.Open()
	if len(open) == 0 && len(r.Requests) == 0 {
		return "nothing from colleagues is unanswered, and none requests changes"
	}
	var halves []string
	if len(open) > 0 {
		labels := make([]string, len(open))
		for i, it := range open {
			labels[i] = it.Label()
		}
		halves = append(halves, fmt.Sprintf("%d unanswered: %s", len(open), strings.Join(labels, ", ")))
	}
	if len(r.Requests) > 0 {
		halves = append(halves, textRequests(r.Requests))
	}
	out := strings.Join(halves, "; ")
	for _, it := range open {
		label := it.Label()
		if it.Outdated {
			label += " (outdated)"
		}
		out += "\n\n" + label + "\n" + it.URL + "\n\n" + it.Text
	}
	return out
}
