//go:build conformance

// The conformance suite runs each adapter against its real harness, with a
// cheap model, and checks what kingpin relies on. "Any model in any role"
// holds only while every adapter passes it. It spends model calls, so it is
// behind a build tag:
//
//	KINGPIN_CONFORMANCE='claude:haiku pi:<provider/model> hax:<model> maki:<provider/model>' \
//	    go test -count=1 -tags conformance -run Conformance -v -timeout 30m ./internal/harness/
//
// or `make conformance`, which sets profiles that have passed. -count=1
// matters: without it, Go's test cache answers a second run with the first
// run's pass, and no harness is called.
//
// Each profile is harness:model[:effort]; a harness that is not listed is
// skipped. KINGPIN_CONFORMANCE_ARGS_<HARNESS> adds a harness's own flags to
// its profiles, such as KINGPIN_CONFORMANCE_ARGS_HAX='--provider=opencode-zen':
// a hax model ID does not name its provider.
package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/status"
)

func conformanceProfiles(t *testing.T) []Profile {
	t.Helper()
	var out []Profile
	for _, v := range strings.Fields(os.Getenv("KINGPIN_CONFORMANCE")) {
		parts := strings.SplitN(v, ":", 3)
		if len(parts) < 2 {
			t.Fatalf("KINGPIN_CONFORMANCE: %q is not harness:model[:effort]", v)
		}
		p := Profile{Harness: parts[0], Model: parts[1]}
		if len(parts) == 3 {
			p.Effort = parts[2]
		}
		p.Args = strings.Fields(os.Getenv("KINGPIN_CONFORMANCE_ARGS_" + strings.ToUpper(p.Harness)))
		if err := Valid(p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		t.Skip("set KINGPIN_CONFORMANCE to the profiles to check, such as 'claude:haiku'")
	}
	return out
}

// workdir is a git repository for a session to work in: pi and hax keep
// their sessions per directory.
func workdir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	for _, args := range [][]string{{"init", "--quiet"}, {"commit", "--quiet", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = d
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return d
}

type events struct {
	mu sync.Mutex
	es []Event
}

func (e *events) sink(ev Event) {
	e.mu.Lock()
	e.es = append(e.es, ev)
	e.mu.Unlock()
}

func (e *events) count(kind string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, ev := range e.es {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

func turn(t *testing.T, s Session, prompt string) Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var stderr bytes.Buffer
	res, err := s.Turn(ctx, prompt, TurnIO{Stderr: &stderr})
	if err != nil {
		t.Fatalf("turn: %v\nstderr: %s", err, stderr.String())
	}
	return res
}

func TestConformance(t *testing.T) {
	for _, p := range conformanceProfiles(t) {
		t.Run(p.Harness+"/"+p.Model, func(t *testing.T) {
			if _, err := exec.LookPath(p.Harness); err != nil {
				t.Skipf("%s is not on PATH", p.Harness)
			}
			if v, err := Version(context.Background(), p.Harness); err != nil || !Recorded(p.Harness, v) {
				t.Logf("%s %s has no recorded stream: %v", p.Harness, v, err)
			}
			conform(t, p)
		})
	}
}

func conform(t *testing.T, p Profile) {
	dir := workdir(t)
	env := []string{"KINGPIN_RUN=conformance", "KINGPIN_ROLE=lead"}
	ev := &events{}
	openSpent := func(id string, established bool, spent float64) Session {
		t.Helper()
		s, err := Open(Spec{Profile: p, Dir: dir, ID: id, Established: established, SessionCostUSD: spent,
			Env: env, Title: "kingpin conformance", Sink: ev.sink})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	open := func(id string, established bool) Session {
		t.Helper()
		return openSpent(id, established, 0)
	}
	word := fmt.Sprintf("PERIWINKLE%d", rand.IntN(9000)+1000)

	s := open("", false)
	var first, resumed Result
	t.Run("a session is created", func(t *testing.T) {
		first = turn(t, s, "Remember the word "+word+". Reply with only the word OK, and run no tools.")
		if s.ID() == "" || !s.Established() {
			t.Fatalf("id %q, established %v", s.ID(), s.Established())
		}
		if strings.TrimSpace(first.Text) == "" {
			t.Error("the reply is empty")
		}
	})
	if s.ID() == "" {
		t.FailNow()
	}

	t.Run("it resumes with its context intact", func(t *testing.T) {
		// A fresh Session from the ID and what the session has cost, as a new
		// loop opens it from sessions.json.
		resumed = turn(t, openSpent(s.ID(), true, first.SessionCostUSD), "What word did I ask you to remember? Reply with only that word, and run no tools.")
		if !strings.Contains(resumed.Text, word) {
			t.Fatalf("the resumed session does not know %s: %q", word, resumed.Text)
		}
	})

	t.Run("usage arrives", func(t *testing.T) {
		if ev.count(KindUsage) == 0 {
			t.Error("no usage event")
		}
		if ev.count(KindText) == 0 {
			t.Error("no text event")
		}
		// A turn's cost is its own, and the session's figure adds it to what
		// came before. claude's total_cost_usd is the session's running total;
		// a version that put a turn's cost there would fail this, because the
		// resume costs less than the first turn, which writes the prompt cache.
		if c := resumed.Usage.CostUSD; c < 0 || math.Abs(resumed.SessionCostUSD-(first.SessionCostUSD+c)) > 1e-9 {
			t.Errorf("the resumed turn cost $%g, and the session $%g after $%g: want what came before plus the turn's cost",
				c, resumed.SessionCostUSD, first.SessionCostUSD)
		}
	})

	t.Run("an unknown session fails, and starts none", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		bogus := open("4b1d0c8e-9a6f-4c43-8d07-5d1f2e3a4b5c", true)
		if p.Harness == Hax {
			bogus = open("kingpinnosuchsession", true)
		}
		_, err := bogus.Turn(ctx, "Reply with only OK.", TurnIO{})
		if !errors.Is(err, ErrSessionNotFound) {
			t.Fatalf("want ErrSessionNotFound, got %v", err)
		}
	})

	t.Run("a status validates, or is corrected once", func(t *testing.T) {
		res := turn(t, s, "End your reply with a fenced JSON block, as the very last thing in the reply:\n\n```json\n{\"status\": \"ready\"}\n```\n\nRun no tools.")
		r, err := status.Parse(res.Text)
		if err != nil || r.Name != "ready" {
			res = turn(t, s, fmt.Sprintf("kingpin could not accept your status: %v. End your reply with exactly the fenced JSON block asked for, as the last thing in the reply.", err))
			if r, err = status.Parse(res.Text); err != nil || r.Name != "ready" {
				t.Fatalf("the corrected reply has no valid status: %v %q\n%s", err, r.Name, res.Text)
			}
		}
	})

	t.Run("the shell sees KINGPIN_RUN and KINGPIN_ROLE", func(t *testing.T) {
		out := filepath.Join(dir, "env.txt")
		turn(t, s, "Run this exact shell command, then reply with only OK:\n\nprintf '%s %s' \"$KINGPIN_RUN\" \"$KINGPIN_ROLE\" > "+out)
		b, err := os.ReadFile(out)
		if err != nil || string(b) != "conformance lead" {
			t.Fatalf("%q, %v", b, err)
		}
	})

	t.Run("a stopped turn leaves no process and resumes", func(t *testing.T) {
		secs := 30000 + rand.IntN(9999)
		marker := filepath.Join(dir, "started")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			// The prompt says what the long sleep is for: a model that is not
			// told may refuse to run it.
			_, err := s.Turn(ctx, fmt.Sprintf("This is a test of stopping a turn while a shell command runs. Run this exact shell command in the foreground, and wait for it. It is not meant to finish: the turn is stopped as soon as the command has started.\n\ntouch %s && sleep %d", marker, secs), TurnIO{})
			done <- err
		}()
		// Wait for the command to run: a state, with a bound only for failure.
		deadline := time.Now().Add(4 * time.Minute)
		for {
			if _, err := os.Stat(marker); err == nil {
				break
			}
			select {
			case err := <-done:
				t.Fatalf("the turn ended before the command ran: %v", err)
			case <-time.After(200 * time.Millisecond):
			}
			if time.Now().After(deadline) {
				t.Fatal("the command never ran")
			}
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("a stopped turn returned %v, not ctx's error", err)
		}
		if pids := sleepers(secs); len(pids) > 0 {
			t.Fatalf("sleep %d outlived the stop: pids %v", secs, pids)
		}
		res := turn(t, open(s.ID(), true), "Your previous turn was stopped. Run no tools now, and reply with only the word RESUMED.")
		if !strings.Contains(res.Text, "RESUMED") {
			t.Fatalf("%q", res.Text)
		}
	})

	t.Run("a failed model call is a failure, whatever the exit status", func(t *testing.T) {
		bad := p
		bad.Model = "kingpin-no-such-model"
		switch p.Harness {
		case Pi:
			bad.Model = "kingpin/no-such-model"
		case Maki:
			// A provider that maki has, so that the turn starts.
			provider, _, _ := strings.Cut(p.Model, "/")
			bad.Model = provider + "/" + bad.Model
		}
		sess, err := Open(Spec{Profile: bad, Dir: workdir(t), Env: env})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := sess.Turn(ctx, "Reply with only OK.", TurnIO{}); err == nil {
			t.Fatal("a turn with a model that does not exist succeeded")
		} else {
			t.Logf("reported as: %v", err)
		}
	})
}

// sleepers lists the processes running `sleep <secs>`.
func sleepers(secs int) []string {
	want := fmt.Sprintf("sleep\x00%d\x00", secs)
	ents, _ := os.ReadDir("/proc")
	var out []string
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && strings.Contains(string(b), want) {
			out = append(out, e.Name())
		}
	}
	return out
}
