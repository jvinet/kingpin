package tui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
)

// usagePanel is the foot of the timeline's frame, as plain text: the usage
// panel's rule, its rows, and the frame's bottom. It is nil when the screen
// has no panel.
func usagePanel(a *App) []string {
	at := slices.IndexFunc(screen(a), func(r string) bool { return strings.HasPrefix(r, "├") })
	if at < 0 {
		return nil
	}
	var out []string
	for _, r := range screen(a)[at:] {
		left := string([]rune(r)[:a.navWidth()])
		out = append(out, left)
		if strings.HasPrefix(left, "╰") {
			break
		}
	}
	return out
}

// panelLine is the line of the screen, styles and all, whose plain text
// starts the timeline's frame with prefix.
func panelLine(t *testing.T, a *App, prefix string) string {
	t.Helper()
	for _, l := range strings.Split(a.View().Content, "\n") {
		if strings.HasPrefix(ansi.Strip(l), prefix) {
			return l
		}
	}
	t.Fatalf("no line starts with %q:\n%s", prefix, strings.Join(screen(a), "\n"))
	return ""
}

// The foot of the timeline's frame shows what each role the run binds has
// read, written and cost, under a rule that names the columns and crosses
// the frame. A role that has finished no turn has no figures yet.
func TestTheUsagePanel(t *testing.T) {
	f := newFixture(t).shipRun()
	f.st.Usage = map[string]harness.Usage{
		profile.Lead:     {InputTokens: 284, CacheReadTokens: 73_595_000, CacheWriteTokens: 1_704_716, OutputTokens: 291_200, CostUSD: 44.49},
		profile.Reviewer: {CacheReadTokens: 35_500_000, OutputTokens: 154_100, CostUSD: 20.95},
	}
	f.save()
	a := f.app(true, 120, 40)
	want := []string{
		"├─ usage ────── IN ─── OUT ─── COST┤",
		"│lead        75.3M  291.2k   $44.49│",
		"│sidekick        -       -        -│",
		"│reviewer    35.5M  154.1k   $20.95│",
		"╰──────────────────────────────────╯",
	}
	if got := usagePanel(a); !slices.Equal(got, want) {
		t.Errorf("the panel:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The list takes what the panel leaves, and still scrolls to the turn
	// the cursor is on.
	if a.nav.height != a.paneRows()-4 {
		t.Errorf("the timeline has %d rows of %d", a.nav.height, a.paneRows())
	}
	press(a, "G")
	if !slices.ContainsFunc(screen(a), func(r string) bool { return strings.Contains(r, "verdict: ready-to-merge") }) {
		t.Errorf("G went to the last row, and the screen does not show it:\n%s", strings.Join(screen(a), "\n"))
	}

	// Each role is named in its own color, as in the timeline, and no figure
	// is peach: no turn runs.
	for _, role := range roles {
		l := panelLine(t, a, "│"+role)
		if !strings.Contains(l, sgrFg(roleColor(role))) {
			t.Errorf("%s is not in its color: %q", role, l)
		}
		if strings.Contains(l, sgrFg(colorPeach)) {
			t.Errorf("%s's figures are peach with no turn running: %q", role, l)
		}
	}
	// A role's figures are plain, and the ones it does not have yet dim.
	if l := panelLine(t, a, "│lead"); !strings.Contains(l, sgrFg(colorText)) || strings.Contains(l, sgrFg(colorOverlay1)) {
		t.Errorf("the lead's figures are not plain: %q", l)
	}
	if l := panelLine(t, a, "│sidekick"); !strings.Contains(l, sgrFg(colorOverlay1)) {
		t.Errorf("the sidekick's missing figures are not dim: %q", l)
	}

	// With no sidekick bound, the panel has no row for one.
	f.st.Bindings.Sidekick = nil
	f.save()
	b := f.app(true, 120, 40)
	if got := usagePanel(b); len(got) != 4 || strings.Contains(strings.Join(got, "\n"), "sidekick") {
		t.Errorf("no sidekick:\n%s", strings.Join(got, "\n"))
	}
}

// sgrFg is the SGR parameters of a foreground in truecolor.
func sgrFg(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
}

// While a role's turn runs, its figures are peach, as the timeline's running
// turn is: they are as of its last finished turn, and grow when this one
// ends. Its name keeps its own color.
func TestTheRunningRolesFiguresArePeach(t *testing.T) {
	f := newFixture(t).running()
	f.st.Usage = map[string]harness.Usage{profile.Lead: {CacheReadTokens: 2_000_000, OutputTokens: 10_000, CostUSD: 1.5}}
	f.save()
	a := f.app(true, 120, 40)
	lead := panelLine(t, a, "│lead")
	if !strings.Contains(lead, sgrFg(colorPeach)) || !strings.Contains(lead, sgrFg(roleColor(profile.Lead))) {
		t.Errorf("the running lead's row: %q", lead)
	}
	for _, role := range roles[1:] {
		if l := panelLine(t, a, "│"+role); strings.Contains(l, sgrFg(colorPeach)) {
			t.Errorf("%s is peach while the lead's turn runs: %q", role, l)
		}
	}
	// Watched from another process, the turn runs while a loop holds the
	// run. When that loop dies with the turn open, nothing runs it any more.
	lock, err := f.dir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	b := f.app(false, 120, 40)
	if l := panelLine(t, b, "│lead"); !strings.Contains(l, sgrFg(colorPeach)) {
		t.Errorf("watched, while a loop runs the turn: %q", l)
	}
	lock.Release()
	b.Update(tickMsg{})
	if l := panelLine(t, b, "│lead"); strings.Contains(l, sgrFg(colorPeach)) {
		t.Errorf("peach after the loop died: %q", l)
	}
}

// The panel leaves the timeline at least minNavRows rows. On a shorter pane
// it is not drawn, and the list has the whole pane. A run with a sidekick
// keeps its panel on an 80x24 terminal, and loses it a row shorter.
func TestTheUsagePanelGivesWayToTheTimeline(t *testing.T) {
	f := newFixture(t).shipRun()
	for _, c := range []struct {
		height int
		shown  bool
	}{{24, true}, {23, false}} {
		a := f.app(true, 80, c.height)
		panel := usagePanel(a)
		switch {
		case c.shown && (panel == nil || a.nav.height != minNavRows):
			t.Errorf("80x%d: the panel shows %q, the timeline has %d of %d rows", c.height, panel, a.nav.height, a.paneRows())
		case !c.shown && (panel != nil || a.nav.height != a.paneRows()):
			t.Errorf("80x%d: the panel shows %q, the timeline has %d of %d rows", c.height, panel, a.nav.height, a.paneRows())
		}
	}
	// u hides it, and shows it again.
	a := f.app(true, 120, 40)
	press(a, "u")
	if usagePanel(a) != nil || a.nav.height != a.paneRows() {
		t.Errorf("u: the panel shows %q", usagePanel(a))
	}
	press(a, ":")
	typeIn(a, "usage")
	press(a, "enter")
	if usagePanel(a) == nil || a.nav.height != a.paneRows()-4 {
		t.Errorf(":usage: the panel shows %q, the timeline has %d rows", usagePanel(a), a.nav.height)
	}
}

// sgrBg is a color's SGR parameters as a background.
func sgrBg(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
}
