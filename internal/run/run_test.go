package run

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pinpredict/kingpin/internal/harness"
)

func TestMain(m *testing.M) {
	// A child that takes a run's lock and then blocks, to be killed.
	if dir := os.Getenv("KINGPIN_LOCK_CHILD"); dir != "" {
		d := &Dir{Path: dir, ID: filepath.Base(dir)}
		if _, err := d.Lock(); err != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString("locked\n")
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCreateSaveLoad(t *testing.T) {
	root := t.TempDir()
	d, err := Create(root, "kingpin-12-20261204-120000")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Create(root, "kingpin-12-20261204-120000"); err == nil {
		t.Fatal("a second run with the same ID was created")
	}
	s := &State{ID: d.ID, Kind: KindShip, Step: "clarify", Status: Running,
		Turn: &Turn{N: 3, Role: "lead", Proc: &harness.Proc{PID: 42, Start: "777"}}}
	if err := d.Save(s); err != nil {
		t.Fatal(err)
	}
	got, err := d.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Turn == nil || got.Turn.Proc.Start != "777" || got.Step != "clarify" {
		t.Fatalf("loaded %+v", got)
	}
	for _, q := range []string{"kingpin-12-20261204-120000", "kingpin-12", "20261204"} {
		if f, err := Find(root, q); err != nil || f.ID != d.ID {
			t.Errorf("Find(%q) = %v, %v", q, f, err)
		}
	}
	d2, _ := Create(root, "kingpin-13-20261204-130000")
	if ids, _ := List(root); len(ids) != 1 {
		// The second run has no run.json yet, so it is not listed.
		t.Fatalf("List = %v", ids)
	}
	_ = d2.Save(&State{ID: d2.ID})
	if _, err := Find(root, "20261204"); err == nil || !strings.Contains(err.Error(), "2 runs match") {
		t.Fatalf("ambiguous Find: %v", err)
	}
}

// save writes a run with the given ID and creation time under root.
func save(t *testing.T, root, id string, created time.Time) {
	t.Helper()
	d, err := Create(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Save(&State{ID: id, Created: created}); err != nil {
		t.Fatal(err)
	}
}

// Runs are listed by when they were created, not by their IDs, which start
// with the repository and the issue: as text, "magellan-999" sorts after
// "magellan-1424". A run.json that does not parse lists first.
func TestListOldestFirst(t *testing.T) {
	root := t.TempDir()
	t0 := time.Date(2026, 12, 8, 10, 50, 3, 0, time.UTC)
	save(t, root, "magellan-nadex-cricket-20261208-105003", t0)
	save(t, root, "magellan-1424-mapping-20261208-155037", t0.Add(5*time.Hour))
	save(t, root, "magellan-999-mma-20261208-182926", t0.Add(8*time.Hour))
	d, err := Create(root, "broken")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.File("run.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	ids, err := List(root)
	want := []string{"broken", "magellan-nadex-cricket-20261208-105003", "magellan-1424-mapping-20261208-155037", "magellan-999-mma-20261208-182926"}
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("List = %v, %v\nwant %v", ids, err, want)
	}
}

func TestEventsAppend(t *testing.T) {
	d, _ := Create(t.TempDir(), "r")
	for i, k := range []string{"text", "tool_call", "done"} {
		if err := d.Event(harness.Event{Role: "lead", Turn: i, Kind: k}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := d.Events()
	if err != nil || len(evs) != 3 || evs[2].Kind != "done" || evs[0].Run != "r" {
		t.Fatalf("events %+v %v", evs, err)
	}
}

func TestInbox(t *testing.T) {
	d, _ := Create(t.TempDir(), "r")
	t0 := time.Now()
	_ = d.Post(Message{Kind: MsgSteer, To: "lead", Text: "second", Time: t0.Add(time.Second)})
	_ = d.Post(Message{Kind: MsgSteer, To: "lead", Text: "first", Time: t0})
	// A half-written file is never visible: Post renames into place, and
	// dotfiles are skipped.
	_ = os.WriteFile(d.File("inbox", ".partial.json"), []byte("{"), 0o600)
	ms, err := d.Inbox()
	if err != nil || len(ms) != 2 || ms[0].Text != "first" {
		t.Fatalf("inbox %+v %v", ms, err)
	}
	if err := d.Consume(ms[0]); err != nil {
		t.Fatal(err)
	}
	ms, _ = d.Inbox()
	if len(ms) != 1 || ms[0].Text != "second" {
		t.Fatalf("after consume %+v", ms)
	}
}

func TestLock(t *testing.T) {
	d, _ := Create(t.TempDir(), "r")
	if pid := d.LoopPID(); pid != 0 {
		t.Fatalf("LoopPID with no loop = %d", pid)
	}
	l, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if pid := d.LoopPID(); pid != os.Getpid() {
		t.Fatalf("LoopPID = %d, want %d", pid, os.Getpid())
	}
	var le *LockedError
	if _, err := d.Lock(); !errors.As(err, &le) || le.PID != os.Getpid() {
		t.Fatalf("second Lock: %v", err)
	}
	l.Release()
	l2, err := d.Lock()
	if err != nil {
		t.Fatalf("Lock after Release: %v", err)
	}
	l2.Release()
}

// The kernel releases the lock when its holder dies, however it dies.
func TestLockReleasedWhenHolderIsKilled(t *testing.T) {
	d, _ := Create(t.TempDir(), "r")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "KINGPIN_LOCK_CHILD="+d.Path)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 7)
	if _, err := out.Read(buf); err != nil || string(buf) != "locked\n" {
		t.Fatalf("child did not take the lock: %q %v", buf, err)
	}
	var le *LockedError
	if _, err := d.Lock(); !errors.As(err, &le) || le.PID != cmd.Process.Pid {
		t.Fatalf("Lock while the child holds it: %v", err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	l, err := d.Lock()
	if err != nil {
		t.Fatalf("Lock after the holder was killed: %v", err)
	}
	l.Release()
}
