package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/blairham/tuikit/tail"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/run"
)

// detail shows one text whole, wrapped, in place of the two panes: an
// event's text, a turn's prompt or reply, or a round's review.
type detail struct {
	title string // the frame's title
	crumb string // the breadcrumb's last step
	view  *tail.Model
}

func newDetail(st *styles, title, crumb, text string) *detail {
	m := tail.New()
	m.SetWrap(true)
	m.SetFollow(false)
	m.SetBackground(colorBase)
	m.SetSearchStyles(st.t.SearchMatch, st.t.SearchCurrent)
	m.AppendLines(strings.Split(strings.TrimRight(safe(text), "\n"), "\n"))
	return &detail{title: title, crumb: crumb, view: m}
}

// resize fits the text to the frame, and keeps a new view at its top.
func (d *detail) resize(w, h int) {
	first := !d.view.Ready()
	d.view.Resize(w, h)
	if first {
		d.view.HandleScrollKey("g")
	}
}

// eventDetail is an event's whole text, under a line that says what it is.
func eventDetail(st *styles, e harness.Event) *detail {
	e = clean(e)
	who := e.Role
	if who == "" {
		who = "kingpin"
	}
	var head []string
	head = append(head, e.Time.Local().Format("2006-01-02 15:04:05"), who, console.Tag(e))
	if e.Turn > 0 {
		head = append(head, fmt.Sprintf("turn %d", e.Turn))
	}
	if e.Step != "" {
		at := e.Step
		if e.Round > 0 {
			at += fmt.Sprintf(", round %d", e.Round)
		}
		head = append(head, at)
	}
	if e.Task > 0 {
		head = append(head, fmt.Sprintf("brief %d", e.Task))
	}
	body := e.Text
	switch e.Kind {
	case harness.KindToolCall:
		if e.Tool != "" {
			body = e.Tool + "\n\n" + e.Text
		}
	case flow.KindTurn, flow.KindTurnEnd, harness.KindUsage, flow.KindSteer:
		// What kingpin writes about these says more than their bare text:
		// a turn's number, its cost, where a message went.
		body, _ = console.Text(e, console.Plain)
	}
	text := strings.Join(head, " · ") + "\n\n" + strings.TrimSpace(body)
	return newDetail(st, fmt.Sprintf("%s %s", who, console.Tag(e)), "event", text)
}

// turnFile is a turn's prompt.md or reply.md.
func turnFile(st *styles, d *run.Dir, r *row, name string) (*detail, error) {
	b, err := os.ReadFile(filepath.Join(d.TurnDir(r.turn), name))
	if err != nil {
		return nil, fmt.Errorf("turn %d has no %s yet", r.turn, name)
	}
	what := strings.TrimSuffix(name, ".md")
	return newDetail(st, fmt.Sprintf("turn %d · %s · %s", r.turn, r.role, what), what, string(b)), nil
}

// roundReview is a round's review comment, or its findings when the comment
// was not written.
func roundReview(st *styles, d *run.Dir, round int) (*detail, error) {
	dir := d.RoundDir(round)
	if b, err := os.ReadFile(filepath.Join(dir, "review.md")); err == nil {
		return newDetail(st, fmt.Sprintf("round %d · review", round), "review", string(b)), nil
	}
	b, err := os.ReadFile(filepath.Join(dir, "findings.json"))
	if err != nil {
		return nil, fmt.Errorf("round %d has no review yet", round)
	}
	var v any
	if json.Unmarshal(b, &v) == nil {
		if pretty, err := json.MarshalIndent(v, "", "  "); err == nil {
			b = pretty
		}
	}
	return newDetail(st, fmt.Sprintf("round %d · findings", round), "findings", string(b)), nil
}
