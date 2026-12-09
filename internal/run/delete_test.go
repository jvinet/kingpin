package run

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A deleted run is gone from every listing, and its code is never drawn
// again: a code in a person's scrollback, or in $KINGPIN_RUN, never names a
// later run. --run with that code says what became of it.
func TestDeleteRetiresTheCode(t *testing.T) {
	root := t.TempDir()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	save(t, root, "r-1", "K7QX", t0)
	save(t, root, "r-2", "M3RT", t0.Add(time.Hour))
	d, err := Open(root, "r-1")
	if err != nil {
		t.Fatal(err)
	}
	// A leftover of an earlier delete of the same name does not stop this one.
	if err := os.MkdirAll(filepath.Join(root, deletingPrefix+"r-1", "turns"), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Delete("k7qx"); err != nil {
		t.Fatal(err)
	}
	l.Release()

	if ids, err := List(root); err != nil || !slices.Equal(ids, []string{"r-2"}) {
		t.Errorf("List = %v, %v; want [r-2]", ids, err)
	}
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		if e.Name() != "r-2" && e.Name() != retiredFile {
			t.Errorf("%s is left under the root", e.Name())
		}
	}
	defer func(r io.Reader) { codeRand = r }(codeRand)
	codeRand = bytes.NewReader(draws("K7QX", "M3RT", "P4ZW"))
	if code, err := NewCode(root); err != nil || code != "P4ZW" {
		t.Errorf("NewCode = %q, %v; want P4ZW: K7QX is retired, and M3RT taken", code, err)
	}
	_, err = Find(root, "k7qx")
	if err == nil || !strings.Contains(err.Error(), "kingpin prune deleted r-1, the run with that code") {
		t.Errorf("Find(k7qx): %v", err)
	}
	if _, err := Find(root, "Z9ZZ"); err == nil || strings.Contains(err.Error(), "prune") {
		t.Errorf("Find of a code no run ever had: %v", err)
	}
	// A run made before codes has none to retire.
	save(t, root, "r-3", "", t0.Add(2*time.Hour))
	d3, _ := Open(root, "r-3")
	if err := d3.Delete(""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, retiredFile)); string(b) != "K7QX r-1\n" {
		t.Errorf("%s holds %q", retiredFile, b)
	}
}

// A directory whose name starts with a dot is what a Delete left: it is no
// run, even with a run.json, and RemoveDeleted removes it, and nothing else.
func TestRemoveDeleted(t *testing.T) {
	root := t.TempDir()
	save(t, root, "r-1", "K7QX", time.Now())
	left := filepath.Join(root, deletingPrefix+"r-2")
	if err := os.MkdirAll(filepath.Join(left, "turns", "1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "run.json"), []byte(`{"id":"r-2","code":"M3RT"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ids, _ := List(root); !slices.Equal(ids, []string{"r-1"}) {
		t.Errorf("List = %v; want [r-1]", ids)
	}
	if _, err := Find(root, "M3RT"); err == nil {
		t.Error("Find took the code of a run being deleted")
	}
	if err := RemoveDeleted(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", left, err)
	}
	if ids, _ := List(root); !slices.Equal(ids, []string{"r-1"}) {
		t.Errorf("after RemoveDeleted, List = %v; want [r-1]", ids)
	}
	if err := RemoveDeleted(filepath.Join(root, "none")); err != nil {
		t.Errorf("RemoveDeleted with no root: %v", err)
	}
}

func TestSize(t *testing.T) {
	d, _ := Create(t.TempDir(), "r")
	if err := os.WriteFile(d.File("run.json"), make([]byte, 300), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.TurnDir(1)+".jsonl"), make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := d.Size(); n != 1300 {
		t.Errorf("Size = %d; want 1300", n)
	}
}
