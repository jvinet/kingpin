package run

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/status"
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

// save writes a run with the given ID, code and creation time under root.
func save(t *testing.T, root, id, code string, created time.Time) {
	t.Helper()
	d, err := Create(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Save(&State{ID: id, Code: code, Created: created}); err != nil {
		t.Fatal(err)
	}
}

// draws is the random bytes that draw the codes given, in order: each byte
// picks the alphabet's character at its low 5 bits.
func draws(codes ...string) []byte {
	var b []byte
	for _, c := range codes {
		for i := range len(c) {
			b = append(b, byte(strings.IndexByte(codeAlphabet, c[i])))
		}
	}
	return b
}

// The alphabet has 32 characters, so that a byte's low 5 bits pick one
// without bias, and none of them looks like another.
func TestCodeAlphabet(t *testing.T) {
	if len(codeAlphabet) != 32 || strings.ContainsAny(codeAlphabet, "IO01") {
		t.Fatalf("alphabet %q: %d characters", codeAlphabet, len(codeAlphabet))
	}
	for i := range len(codeAlphabet) {
		if strings.Count(codeAlphabet, codeAlphabet[i:i+1]) != 1 {
			t.Fatalf("%q is in the alphabet twice", codeAlphabet[i])
		}
	}
}

// A code of digits alone is drawn again, because it reads as an issue's or a
// PR's number, and so is a code a run already has.
func TestNewCode(t *testing.T) {
	r := draws("2345", "K7QX", "M3RT")
	for i := 8; i < 12; i++ {
		r[i] |= 0xe0 // the high bits choose nothing
	}
	code, err := newCode(bytes.NewReader(r), map[string]bool{"K7QX": true})
	if err != nil || code != "M3RT" {
		t.Fatalf("newCode = %q, %v; want M3RT", code, err)
	}
	// Out of random bytes: an error, not a loop.
	if code, err := newCode(bytes.NewReader(draws("2345")), nil); err == nil {
		t.Fatalf("newCode = %q with no letter left to draw", code)
	}
}

// A run that has ended keeps its code: NewCode never reuses one, so a code
// names one run for as long as its directory is there.
func TestNewCodeSkipsTheCodeOfARunThatEnded(t *testing.T) {
	root := t.TempDir()
	d, err := Create(root, "r-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Save(&State{ID: d.ID, Code: "K7QX", Status: Ended}); err != nil {
		t.Fatal(err)
	}
	defer func(r io.Reader) { codeRand = r }(codeRand)
	codeRand = bytes.NewReader(draws("K7QX", "M3RT"))
	if code, err := NewCode(root); err != nil || code != "M3RT" {
		t.Fatalf("NewCode = %q, %v; want M3RT", code, err)
	}
}

// --run takes a run's code in any case, as well as any part of its ID. A
// query that names two runs is refused, with each run's code, the newest
// first: even when one of them is named by its code.
func TestFindByCode(t *testing.T) {
	root := t.TempDir()
	t0 := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	save(t, root, "payments-1424-mapping-check-20261208-155037", "", t0) // made before codes
	save(t, root, "payments-999-retry-and-cap-20261208-182926", "K7QX", t0.Add(time.Hour))
	save(t, root, "payments-999-retry-and-cap-20261209-100456", "M3RT", t0.Add(2*time.Hour))
	save(t, root, "payments-1500-ledger-20261209-110000", "MAPP", t0.Add(3*time.Hour))
	for q, want := range map[string]string{
		"K7QX": "payments-999-retry-and-cap-20261208-182926",
		"m3rt": "payments-999-retry-and-cap-20261209-100456",
		"MAPP": "payments-1500-ledger-20261209-110000",
		"1424": "payments-1424-mapping-check-20261208-155037",
	} {
		if d, err := Find(root, q); err != nil || d.ID != want {
			t.Errorf("Find(%q) = %v, %v; want %s", q, d, err, want)
		}
	}
	_, err := Find(root, "retry")
	want := "2 runs match \"retry\":\n" +
		"  M3RT  payments-999-retry-and-cap-20261209-100456\n" +
		"  K7QX  payments-999-retry-and-cap-20261208-182926"
	if err == nil || err.Error() != want {
		t.Errorf("Find(\"retry\"): %v\nwant: %s", err, want)
	}
	// One run's code, and part of another's ID.
	_, err = Find(root, "mapp")
	want = "2 runs match \"mapp\":\n" +
		"  MAPP  payments-1500-ledger-20261209-110000\n" +
		"  -     payments-1424-mapping-check-20261208-155037"
	if err == nil || err.Error() != want {
		t.Errorf("Find(\"mapp\"): %v\nwant: %s", err, want)
	}
}

// Runs are listed by when they were created, not by their IDs, which start
// with the repository and the issue: as text, "payments-999" sorts after
// "payments-1424". A run.json that does not parse lists first.
func TestListOldestFirst(t *testing.T) {
	root := t.TempDir()
	t0 := time.Date(2026, 12, 8, 10, 50, 3, 0, time.UTC)
	save(t, root, "payments-webhook-retry-20261208-105003", "", t0)
	save(t, root, "payments-1424-mapping-20261208-155037", "", t0.Add(5*time.Hour))
	save(t, root, "payments-999-retry-20261208-182926", "", t0.Add(8*time.Hour))
	d, err := Create(root, "broken")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.File("run.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	ids, err := List(root)
	want := []string{"broken", "payments-webhook-retry-20261208-105003", "payments-1424-mapping-20261208-155037", "payments-999-retry-20261208-182926"}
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

func TestHeadline(t *testing.T) {
	for _, c := range []struct {
		name  string
		done  *status.DoneStatus
		title string
		want  string
	}{
		{"done title", &status.DoneStatus{Title: "A"}, "B", "A"},
		{"no done", nil, "B", "B"},
		{"empty done title", &status.DoneStatus{Title: ""}, "B", "B"},
		{"neither", nil, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &State{Done: c.done, Title: c.title}
			if got := s.Headline(); got != c.want {
				t.Errorf("Headline = %q, want %q", got, c.want)
			}
		})
	}
}

func TestPublishes(t *testing.T) {
	for _, c := range []struct {
		publish string
		want    string
		noPR    bool
		local   bool
	}{
		{"", PublishPR, false, false},
		{PublishPR, PublishPR, false, false},
		{PublishBranch, PublishBranch, true, false},
		{PublishLocal, PublishLocal, true, true},
	} {
		s := &State{Publish: c.publish}
		if got := s.Publishes(); got != c.want {
			t.Errorf("Publishes with %q = %q, want %q", c.publish, got, c.want)
		}
		if got := s.NoPR(); got != c.noPR {
			t.Errorf("NoPR with %q = %v, want %v", c.publish, got, c.noPR)
		}
		if got := s.Local(); got != c.local {
			t.Errorf("Local with %q = %v, want %v", c.publish, got, c.local)
		}
	}
}

func TestRunWithoutPublishLoadsAsPR(t *testing.T) {
	d, err := Create(t.TempDir(), "r")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.File("run.json"), []byte(`{"id":"r"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := d.Load()
	if err != nil {
		t.Fatal(err)
	}
	if s.Publishes() != PublishPR || s.NoPR() {
		t.Errorf("a run with no publish = %q (NoPR %v), want pr", s.Publishes(), s.NoPR())
	}
}

func TestCommentsDir(t *testing.T) {
	d := &Dir{Path: "/runs/r", ID: "r"}
	if got, want := d.CommentsDir(2), filepath.Join("/runs/r", "rounds", "2", "comments"); got != want {
		t.Errorf("CommentsDir(2) = %q, want %q", got, want)
	}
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
