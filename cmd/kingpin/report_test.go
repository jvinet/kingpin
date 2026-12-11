package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/pinpredict/kingpin/internal/console"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
)

// When a run's loop returns, kingpin prints what each role it binds used:
// the tokens it read and wrote and what it cost, each figure at the right of
// its column, and their total. A role that finished no turn has no figures.
func TestTheUsageTable(t *testing.T) {
	st := &run.State{
		Bindings: profile.Bindings{
			Lead:     profile.Binding{Name: "opus-xh"},
			Sidekick: &profile.Binding{Name: "deepseek"},
			Reviewer: profile.Binding{Name: "opus-mx"},
		},
		Usage: map[string]harness.Usage{
			profile.Lead:     {InputTokens: 284, CacheReadTokens: 73_595_000, CacheWriteTokens: 1_704_716, OutputTokens: 291_200, CostUSD: 44.49},
			profile.Reviewer: {CacheReadTokens: 35_500_000, OutputTokens: 154_100, CostUSD: 20.95},
		},
	}
	want := "              in     out    cost\n" +
		"lead       75.3M  291.2k  $44.49\n" +
		"sidekick       -       -       -\n" +
		"reviewer   35.5M  154.1k  $20.95\n" +
		"total     110.8M  445.3k  $65.44\n"
	if got := usageTable(st, console.Plain); got != want {
		t.Errorf("the table:\n%s\nwant:\n%s", got, want)
	}
	// On a terminal, its keys are dim and its figures plain, as kingpin
	// status shows them, and the styles move no column.
	painted := usageTable(st, console.ANSI)
	if ansi.Strip(painted) != want {
		t.Errorf("styled, the table reads:\n%s", ansi.Strip(painted))
	}
	for _, dim := range []string{"\x1b[2mlead\x1b[0m", "\x1b[2mtotal\x1b[0m", "\x1b[2mcost\x1b[0m"} {
		if !strings.Contains(painted, dim) {
			t.Errorf("%q is not dim: %q", ansi.Strip(dim), painted)
		}
	}
	if strings.Contains(painted, "\x1b[2m$44.49") || strings.Contains(painted, "m75.3M") {
		t.Errorf("a figure is styled: %q", painted)
	}
	// Before any turn has finished, there is nothing to print.
	st.Usage = nil
	if got := usageTable(st, console.Plain); got != "" {
		t.Errorf("no turn yet: %q", got)
	}
}
