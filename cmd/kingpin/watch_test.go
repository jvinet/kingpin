package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pinpredict/kingpin/internal/flow"
	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/run"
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
