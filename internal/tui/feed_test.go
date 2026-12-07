package tui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The feed returns each event once, holds a line the loop is still writing
// until its newline arrives, and skips a line that is not an event.
func TestFeedReadsWhatWasAdded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	f := &feed{path: path}
	write := func(s string) {
		t.Helper()
		fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fh.WriteString(s); err != nil {
			t.Fatal(err)
		}
		if err := fh.Close(); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []string {
		t.Helper()
		evs, err := f.read()
		if err != nil {
			t.Fatal(err)
		}
		var texts []string
		for _, e := range evs {
			texts = append(texts, e.Text)
		}
		return texts
	}
	for _, c := range []struct {
		write string
		want  []string
	}{
		{"", nil}, // no file yet: the loop has not started
		{`{"kind":"text","text":"one"}` + "\n" + `{"kind":"text","te`, []string{"one"}},
		{`xt":"two"}`, nil},
		{"\n" + `not json` + "\n" + `{"text":"no kind"}` + "\n" + `{"kind":"text","text":"three"}` + "\n", []string{"two", "three"}},
		{"", nil},
		{`{"kind":"text","text":"four ` + "\xc3", nil}, // cut inside a character
		{"\xa9\"}\n", []string{"four é"}},
	} {
		if c.write != "" {
			write(c.write)
		}
		if got := read(); !slices.Equal(got, c.want) {
			t.Errorf("after %q: read %q, want %q", c.write, got, c.want)
		}
	}
}
