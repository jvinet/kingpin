package main

import (
	"flag"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "claude":
		os.Exit(fakeClaude(os.Args[1:]))
	case "gh":
		os.Exit(fakeGH(os.Args[1:]))
	case "notify":
		os.Exit(fakeNotify(os.Args[1:]))
	case "git":
		os.Exit(fakeGit(os.Args[1:]))
	}
	// Every fake is this binary. Under -race, a process that exits with status
	// 0 first sleeps 1s for the race detector (atexit_sleep_ms), and those
	// sleeps would be nearly all of this package's test time. The fakes
	// inherit the setting; this process read GORACE as it started.
	_ = os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	os.Exit(m.Run())
}

type env struct {
	primary, origin, state, fakes, bin string
}

// newEnv makes a repository with a bare origin, puts the fake claude, gh and
// notify command on PATH, points kingpin's state and config at empty
// directories, and runs the test from the primary checkout.
func newEnv(t *testing.T) *env {
	t.Helper()
	base := t.TempDir()
	e := &env{origin: filepath.Join(base, "origin.git"), primary: filepath.Join(base, "repo"), state: filepath.Join(base, "state"), fakes: filepath.Join(base, "fakes")}
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
		"KINGPIN_STATE_DIR": e.state, "XDG_CONFIG_HOME": filepath.Join(base, "config"),
		"KINGPIN_CONFIG": filepath.Join(base, "config", "none.yaml"),
		"KINGPIN_RUN":    "", "KINGPIN_ROLE": "", "FAKE_STATE": e.fakes, "FAKE_ORIGIN": e.origin,
	} {
		t.Setenv(k, v)
	}
	bin := filepath.Join(base, "bin")
	e.bin = bin
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{bin, e.fakes} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"claude", "gh", "notify"} {
		if err := os.Symlink(self, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	sh(t, base, "git", "init", "--quiet", "--bare", "-b", "main", e.origin)
	sh(t, base, "git", "clone", "--quiet", e.origin, e.primary)
	sh(t, e.primary, "git", "config", "remote.origin.url", "https://github.com/o/r.git")
	sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", "https://github.com/o/r.git")
	if err := os.WriteFile(filepath.Join(e.primary, "README.md"), []byte("# r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, e.primary, "git", "add", "README.md")
	sh(t, e.primary, "git", "commit", "--quiet", "-m", "init")
	sh(t, e.primary, "git", "push", "--quiet", "origin", "main")
	t.Chdir(e.primary)
	return e
}

// branchOrigin makes origin the bare repository by path, not on GitHub.
func branchOrigin(t *testing.T, e *env) {
	t.Helper()
	sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
	sh(t, e.primary, "git", "config", "remote.origin.url", e.origin)
}

func sh(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v: %s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// kingpin runs a kingpin command in this process, with no input, and
// returns its exit status and what it printed.
func kingpin(t *testing.T, args ...string) (int, string) {
	t.Helper()
	outF, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	oldIn, oldOut, oldErr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = devnull, outF, outF
	code := Main(args)
	os.Stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr
	devnull.Close()
	b, _ := os.ReadFile(outF.Name())
	return code, string(b)
}

func onlyRun(t *testing.T) (*run.Dir, *run.State) {
	t.Helper()
	ids, err := run.List(run.Root())
	if err != nil || len(ids) != 1 {
		t.Fatalf("runs: %v, %v", ids, err)
	}
	dir, err := run.Open(run.Root(), ids[0])
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	return dir, st
}

// A local issue goes all the way to a ready verdict through the real claude
// adapter, real git, and gh: the worktree, two lead turns, the push, the PR,
// the checks, a review in a fresh session, its comment, and the clean-up.
func TestShipALocalIssueToReady(t *testing.T) {
	e := newEnv(t)
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s")
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Fatalf("exit %d:\n%s\nclaude calls:\n%s\ngh calls:\n%s", code, out, claudeLog, ghLog)
	}
	dir, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready || st.Round != 1 {
		t.Fatalf("status %s, ready %v, round %d: %s", st.Status, st.Ready, st.Round, st.Reason)
	}
	if !strings.Contains(out, "ready to merge: https://github.com/o/r/pull/1, round 1") {
		t.Errorf("the outcome was not printed:\n%s", out)
	}
	// The run has a code, which the banner names it by.
	if !regexp.MustCompile(`^[A-HJ-NP-Z2-9]{4}$`).MatchString(st.Code) {
		t.Errorf("the run's code is %q", st.Code)
	}
	for _, want := range []string{"run " + st.Code + ": Add the feature (a local issue)\n", "\n  id " + st.ID + "\n", "--run " + st.Code + "\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the banner lacks %q:\n%s", want, out)
		}
	}
	// claude reports a session's running total, and run.json adds up each
	// turn's own cost: $0.01 for each of the lead's two turns, and for the
	// review.
	if lead, rev := st.Usage["lead"].CostUSD, st.Usage["reviewer"].CostUSD; math.Abs(lead-0.02) > 1e-9 || math.Abs(rev-0.01) > 1e-9 {
		t.Errorf("run.json costs: lead $%g, reviewer $%g; want $0.02 and $0.01", lead, rev)
	}
	// After the outcome, what each role used: the fake reports 100 tokens in
	// and 20 out a turn.
	table := "           in  out   cost\n" +
		"lead      200   40  $0.02\n" +
		"reviewer  100   20  $0.01\n" +
		"total     300   60  $0.03\n"
	if at, outcome := strings.Index(out, table), strings.Index(out, "kingpin: ready to merge"); at < 0 || outcome < 0 || at < outcome {
		t.Errorf("the usage table does not follow the outcome; want\n%s\nin:\n%s", table, out)
	}

	gh := loadGHFrom(t, e)
	if len(gh.PRs) != 1 {
		t.Fatalf("%d PRs", len(gh.PRs))
	}
	pr := gh.PRs[0]
	if pr.Head != "kingpin/add-the-feature" || pr.Title != "feat: add the feature" {
		t.Errorf("PR %+v", pr)
	}
	for _, want := range []string{"## Issue", "> The repository needs feature.txt.", "| the feature exists |", "| TestFeature |"} {
		if !strings.Contains(pr.Body, want) {
			t.Errorf("the PR body lacks %q:\n%s", want, pr.Body)
		}
	}
	cs := gh.Comments["1"]
	if len(cs) != 1 || !review.HasMarker(cs[0].Body, st.ID, 1, review.KindReview) {
		t.Fatalf("want one round-1 review comment, got %+v", cs)
	}
	if head := sh(t, e.primary, "git", "--git-dir", e.origin, "show", "--format=%s", "-s", "kingpin/add-the-feature"); head != "feat: add the feature" {
		t.Errorf("origin's branch head: %q", head)
	}
	if _, err := os.Stat(st.Worktree); !os.IsNotExist(err) {
		t.Errorf("the worktree %s is still there: %v", st.Worktree, err)
	}
	if hasBranch(e.primary, "kingpin/add-the-feature") {
		t.Error("the local branch is still there, though origin has all its commits")
	}

	// Each turn ran in the right harness session: the lead's second turn
	// resumed its first, and the review ran in a session of its own.
	log, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	var calls []string
	for _, l := range lines {
		if !strings.HasSuffix(l, "--version") {
			calls = append(calls, l)
		}
	}
	if len(calls) != 3 {
		t.Fatalf("claude ran %d turns:\n%s", len(calls), log)
	}
	leadID := strings.Fields(calls[0])[1]
	if !strings.HasPrefix(calls[0], "lead "+leadID) || !strings.Contains(calls[0], "--session-id "+leadID) ||
		!strings.Contains(calls[0], "--model opus --effort high") ||
		!strings.Contains(calls[1], "--resume "+leadID) ||
		!strings.HasPrefix(calls[2], "reviewer ") || strings.Contains(calls[2], leadID) || !strings.Contains(calls[2], "--model sonnet") {
		t.Errorf("claude calls:\n%s", strings.Join(calls, "\n"))
	}
	for _, c := range calls {
		if strings.Contains(c, "--bare") {
			t.Errorf("a worker ran with --bare: %s", c)
		}
	}

	// What status and watch show of it.
	code, out = kingpin(t, "status", "--run", "add-the-feature")
	if code != 0 || !strings.Contains(out, "ended: ready to merge") || !strings.Contains(out, "lead session") || !strings.Contains(out, "claude --resume "+leadID) {
		t.Errorf("status (exit %d):\n%s", code, out)
	}
	// --run takes the code in any case.
	code, out = kingpin(t, "status", "--run", strings.ToLower(st.Code))
	if code != 0 || !strings.Contains(out, st.Code+" (ship)\n") || !strings.Contains(out, st.ID+"\n") {
		t.Errorf("status --run %s (exit %d):\n%s", strings.ToLower(st.Code), code, out)
	}
	code, out = kingpin(t, "watch", "--run", st.ID, "--role", "reviewer")
	if code != 0 || !strings.Contains(out, "reviewer turn") || strings.Contains(out, "lead ") {
		t.Errorf("watch --role reviewer (exit %d):\n%s", code, out)
	}
	code, out = kingpin(t, "watch", "--run", st.ID)
	if code != 0 || !strings.Contains(out, "kingpin  END") || !strings.Contains(out, "removed the worktree") {
		t.Errorf("watch (exit %d):\n%s", code, out)
	}
	_ = dir
}

// An origin ssh alias that gh's repo view resolves is a pr run end to end.
func TestShipAnSSHHostAliasToReady(t *testing.T) {
	e := newEnv(t)
	const alias = "git@github-work:o/r.git"
	sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
	sh(t, e.primary, "git", "config", "remote.origin.url", alias)
	sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", alias)
	if err := os.WriteFile(filepath.Join(e.fakes, "gh-repo-view-hosts"), []byte("github-work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s")
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		ghLog, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Fatalf("exit %d:\n%s\nclaude calls:\n%s\ngh calls:\n%s", code, out, claudeLog, ghLog)
	}
	_, st := onlyRun(t)
	if st.NoPR() || st.PR == nil || st.Publish != run.PublishPR {
		t.Errorf("run is publish %q, NoPR %v, PR %+v; want a pr run", st.Publish, st.NoPR(), st.PR)
	}
	if want := "opens a pull request on GitHub: origin (" + alias + ") is on GitHub\n"; !strings.Contains(out, want) {
		t.Errorf("the banner lacks %q:\n%s", want, out)
	}
}

func loadGHFrom(t *testing.T, e *env) *ghState {
	t.Helper()
	t.Setenv("FAKE_STATE", e.fakes)
	return loadGH()
}

// A run that waits on questions takes its answers from kingpin answer, with
// no loop running, and the next loop delivers them.
func TestAnswerWithNoLoopRunning(t *testing.T) {
	newEnv(t)
	dir, err := run.Create(run.Root(), "r-1")
	if err != nil {
		t.Fatal(err)
	}
	q := func(s string, cost string) status.Question {
		return status.Question{Question: s, Options: []string{"a", "b"}, Recommendation: "a", Cost: cost}
	}
	st := &run.State{ID: "r-1", Status: run.Stopped, Waiting: &run.Pending{N: 2,
		Questions: []status.Question{q("Which store?", status.Expensive), q("Which name?", status.Cheap), q("Which port?", status.Expensive)},
		Auto:      []*run.Answer{nil, {Answer: "", Default: true}, nil}}}
	if err := dir.Save(st); err != nil {
		t.Fatal(err)
	}
	tmpl := answersFile(dir, st.Waiting)
	if strings.Contains(tmpl, "## 2.") || !strings.Contains(tmpl, "## 1. Which store?") || !strings.Contains(tmpl, "## 3. Which port?") {
		t.Fatalf("the template does not hold exactly the open questions:\n%s", tmpl)
	}
	if strings.Contains(tmpl, "> ") {
		t.Fatalf("a reply shows that the run directory does not hold:\n%s", tmpl)
	}
	// With the set's files, the file starts with the reply that asked.
	if err := dir.WriteJSON(filepath.Join(dir.QuestionsDir(2), "questions.json"), st.Waiting.Questions); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir.TurnDir(2), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir.TurnDir(2), "reply.md"), []byte("Three decisions.\n\n```json\n{\"status\":\"questions\"}\n```"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := answersFile(dir, st.Waiting); !strings.HasPrefix(got, "> The lead's reply, which its questions refer to:\n>\n> Three decisions.\n\n## 1. Which store?") {
		t.Fatalf("the file does not start with the reply:\n%s", got)
	}
	filled := strings.Replace(tmpl, answerMark+"\n", answerMark+"\npostgres, because it is there\n", 1)
	f := filepath.Join(t.TempDir(), "answers.md")
	if err := os.WriteFile(f, []byte(filled), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "answer", "--run", "r-1", "--file", f)
	if code != 0 || !strings.Contains(out, "No loop is running: kingpin resume --run r-1 delivers them") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	msgs, _ := dir.Inbox()
	if len(msgs) != 1 || msgs[0].Kind != run.MsgAnswers || msgs[0].Questions != 2 || len(msgs[0].Answers) != 2 ||
		msgs[0].Answers[0].Answer != "postgres, because it is there" || !msgs[0].Answers[1].Default {
		t.Fatalf("%+v", msgs)
	}
}

// The answers file quotes the lead's reply, which the questions refer to,
// so that none of its lines reads as a question's heading; lays each open
// question out as everywhere else; and reads a letter that names none of
// the options as a slip.
func TestAnswersTemplate(t *testing.T) {
	p := &run.Pending{N: 1, Questions: []status.Question{
		{Question: "Which store?", Options: []string{"(a) postgres", "sqlite"}, Recommended: "B", Recommendation: "it is there", Cost: status.Cheap},
		{Question: "Which port?", Recommendation: "8080", Cost: status.Expensive, Why: "clients pin it."},
	}}
	tmpl := answersTemplate(p, "I read the issue.\n\n## 1. What I found\n\nThe cache is cold.")
	for _, want := range []string{
		"> The lead's reply, which its questions refer to:\n>\n> I read the issue.\n>\n> ## 1. What I found\n>\n> The cache is cold.\n\n## 1. Which store?\n",
		"## 1. Which store?\n   A. postgres\n   B. sqlite\n   Recommended: B — it is there\n   A wrong guess is cheap to undo.\n\n" + answerMark + "\n",
		"## 2. Which port?\n   Recommended: 8080\n   A wrong guess is expensive to undo: clients pin it.\n\n" + answerMark + "\n",
		"# A letter picks that option",
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("the template lacks %q:\n%s", want, tmpl)
		}
	}
	answer := func(first, second string) string {
		filled := strings.Replace(tmpl, answerMark+"\n\n\n## 2.", answerMark+"\n"+first+"\n\n## 2.", 1)
		return strings.Replace(filled, answerMark+"\n\n\n"+flow.Scissors, answerMark+"\n"+second+"\n\n"+flow.Scissors, 1)
	}
	got, err := parseAnswers(p, answer("a", "9090"))
	if want := []run.Answer{{Answer: "a"}, {Answer: "9090"}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("answers %+v, %v; want %+v", got, err, want)
	}
	if _, err := parseAnswers(p, answer("c", "")); err == nil || err.Error() != "question 1: there is no option C: the options are A to B, or answer in your own words" {
		t.Errorf("a letter that names no option: %v", err)
	}
	// A question with no options takes a letter as an answer.
	if got, err := parseAnswers(p, answer("", "c")); err != nil || got[1].Answer != "c" || !got[0].Default {
		t.Errorf("a letter for a question with no options: %+v, %v", got, err)
	}
}

func TestParseAnswers(t *testing.T) {
	p := &run.Pending{N: 1, Questions: []status.Question{{Question: "A?", Recommendation: "x", Cost: status.Expensive}, {Question: "B?", Recommendation: "y", Cost: status.Expensive}}}
	tmpl := answersTemplate(p, "")
	got, err := parseAnswers(p, strings.Replace(tmpl, answerMark+"\n\n\n## 2.", answerMark+"\n\nfirst\nline two\n\n## 2.", 1))
	if err != nil || len(got) != 2 || got[0].Answer != "first\nline two" || got[0].Default || !got[1].Default {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, err := parseAnswers(p, "nothing here"); got != nil || err != nil {
		t.Errorf("no headings: %+v, %v", got, err)
	}
	for name, text := range map[string]string{
		"a question missing": "## 1. A?\n" + answerMark + "\nx\n",
		"no answer mark":     "## 1. A?\nx\n## 2. B?\n" + answerMark + "\n",
		"an unknown number":  tmpl + "", // replaced below
	} {
		if name == "an unknown number" {
			text = strings.Replace(tmpl, "## 2.", "## 7.", 1)
		}
		if _, err := parseAnswers(p, text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFlagsMayFollowPositionals(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	lead := fs.String("lead", "", "")
	n := fs.Int("max-rounds", 0, "")
	pos, err := parse(fs, []string{"123", "--lead", "opus", "456", "--max-rounds", "4", "--", "--not-a-flag"})
	if err != nil || *lead != "opus" || *n != 4 || strings.Join(pos, ",") != "123,456,--not-a-flag" {
		t.Fatalf("%v %q %d %v", pos, *lead, *n, err)
	}
}

func TestRefusedInAWorker(t *testing.T) {
	newEnv(t)
	t.Setenv("KINGPIN_ROLE", "lead")
	for _, cmd := range []string{"answer", "steer", "ship", "cancel", "status"} {
		if code, out := kingpin(t, cmd, "--defaults"); code != exitUsage || !strings.Contains(out, "refused inside a kingpin worker") {
			t.Errorf("%s: exit %d: %s", cmd, code, out)
		}
	}
}

func TestSteerAndCancelWithNoLoop(t *testing.T) {
	newEnv(t)
	dir, err := run.Create(run.Root(), "r-2")
	if err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := dir.Save(&run.State{ID: "r-2", Status: run.Stopped, Worktree: filepath.Join(wt, "gone"), Step: flow.StepChecks, Round: 2}); err != nil {
		t.Fatal(err)
	}
	if code, out := kingpin(t, "steer", "--run", "r-2", "--to", "reviewer", "hi"); code != 1 || !strings.Contains(out, "reviewer takes no messages") {
		t.Errorf("steer the reviewer: exit %d: %s", code, out)
	}
	if code, out := kingpin(t, "steer", "--run", "r-2", "--to", "sidekick", "hi"); code != 1 || !strings.Contains(out, "has no sidekick") {
		t.Errorf("steer a missing sidekick: exit %d: %s", code, out)
	}
	code, out := kingpin(t, "steer", "--run", "r-2", "use", "the", "cache")
	if code != 0 || !strings.Contains(out, "waits for kingpin resume") {
		t.Errorf("steer: exit %d: %s", code, out)
	}
	if msgs, _ := dir.Inbox(); len(msgs) != 1 || msgs[0].Text != "use the cache" || msgs[0].To != "lead" {
		t.Errorf("%+v", msgs)
	}
	code, out = kingpin(t, "cancel", "--run", "r-2")
	if code != 0 || !strings.Contains(out, "canceled by a person") {
		t.Fatalf("cancel: exit %d: %s", code, out)
	}
	if st, _ := dir.Load(); st.Status != run.Ended || st.Ready {
		t.Errorf("status %s ready %v", st.Status, st.Ready)
	}
	// Filed where the run stood, as a loop files its own events.
	evs, _ := dir.Events()
	if len(evs) != 2 {
		t.Fatalf("events %+v", evs)
	}
	for _, e := range evs {
		if e.Step != flow.StepChecks || e.Round != 2 {
			t.Errorf("the %s event is filed at step %q, round %d", e.Kind, e.Step, e.Round)
		}
	}
	if code, out := kingpin(t, "resume", "--run", "r-2"); code != 1 || !strings.Contains(out, "has ended") {
		t.Errorf("resume an ended run: exit %d: %s", code, out)
	}
}

// stoppedShipRun writes a ship run that stopped in Clarify, with a worktree of
// its own on a branch that starts at origin's main and that origin has never
// had, as setup makes one.
func stoppedShipRun(t *testing.T, e *env, id, branch string) (*run.Dir, string) {
	t.Helper()
	wt := filepath.Join(filepath.Dir(e.primary), "repo-"+id)
	sh(t, e.primary, "git", "fetch", "--quiet", "origin")
	sh(t, e.primary, "git", "worktree", "add", "--quiet", "--no-track", "-b", branch, wt, "origin/main")
	dir, err := run.Create(run.Root(), id)
	if err != nil {
		t.Fatal(err)
	}
	st := &run.State{ID: id, Kind: run.KindShip, Repo: e.primary, Base: "main", Worktree: wt, Branch: branch,
		Status: run.Stopped, Step: flow.StepClarify}
	if err := dir.Save(st); err != nil {
		t.Fatal(err)
	}
	return dir, wt
}

// hasBranch reports whether the repository in dir has a local branch.
func hasBranch(dir, branch string) bool {
	return exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

// A run canceled before its first push has a branch that origin has never
// had. Its worktree and branch go when the branch holds only its base, which
// origin has, and stay when the branch has a commit of its own; neither count
// includes the base's history.
func TestCancelBeforeTheFirstPush(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "commit", "--quiet", "--allow-empty", "-m", "second")
	sh(t, e.primary, "git", "push", "--quiet", "origin", "main")

	_, bare := stoppedShipRun(t, e, "r-bare", "kingpin/bare")
	code, out := kingpin(t, "cancel", "--run", "r-bare")
	if code != 0 || !strings.Contains(out, "removed the worktree "+bare+" and the local branch kingpin/bare") || strings.Contains(out, "gh pr close") {
		t.Errorf("cancel a run with no commits of its own, and no PR: exit %d: %s", code, out)
	}
	if _, err := os.Stat(bare); !os.IsNotExist(err) {
		t.Errorf("the worktree %s is still there: %v", bare, err)
	}
	if hasBranch(e.primary, "kingpin/bare") {
		t.Error("the branch kingpin/bare is still there")
	}

	_, worked := stoppedShipRun(t, e, "r-worked", "kingpin/worked")
	if err := os.WriteFile(filepath.Join(worked, "x.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, worked, "git", "add", "x.txt")
	sh(t, worked, "git", "commit", "--quiet", "-m", "feat: x")
	code, out = kingpin(t, "cancel", "--run", "r-worked")
	if code != 0 || !strings.Contains(out, "kept the worktree "+worked+": 1 commit(s) on it are not pushed") {
		t.Errorf("cancel a run with a commit of its own: exit %d: %s", code, out)
	}
	if _, err := os.Stat(worked); err != nil {
		t.Errorf("the worktree with unpushed work is gone: %v", err)
	}
	if !hasBranch(e.primary, "kingpin/worked") {
		t.Error("the branch with unpushed work is gone")
	}
}

// A run canceled after its push and its PR loses its worktree and its local
// branch, keeps origin's branch, and says how to close the PR.
func TestCancelAfterThePROpened(t *testing.T) {
	e := newEnv(t)
	dir, wt := stoppedShipRun(t, e, "r-pr", "kingpin/pr")
	if err := os.WriteFile(filepath.Join(wt, "x.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, wt, "git", "add", "x.txt")
	sh(t, wt, "git", "commit", "--quiet", "-m", "feat: x")
	sh(t, wt, "git", "push", "--quiet", "origin", "HEAD:refs/heads/kingpin/pr")
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	const url = "https://github.com/o/r/pull/7"
	st.Step, st.PR = flow.StepChecks, &run.PR{Number: 7, URL: url}
	if err := dir.Save(st); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "cancel", "--run", "r-pr")
	note := "the PR " + url + " stays open; to close it and delete its branch: gh pr close " + url + " --delete-branch"
	if code != 0 || !strings.Contains(out, "removed the worktree "+wt+" and the local branch kingpin/pr") || !strings.HasSuffix(strings.TrimSpace(out), note) {
		t.Errorf("cancel: exit %d: %s", code, out)
	}
	if hasBranch(e.primary, "kingpin/pr") {
		t.Error("the local branch is still there, though origin has all its commits")
	}
	if !hasBranch(e.origin, "kingpin/pr") {
		t.Error("origin's branch is gone")
	}
}

// A run with no pull request goes through the whole CLI to a ready verdict:
// the branch is on origin, the description and the review comment are in the
// run directory, no gh is called beyond the repo view last check, and what
// ship, status and watch print names the branch and no pull request.
func TestShipABranchRunToReady(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("ship: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	dir, st := onlyRun(t)
	if b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log")); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if !strings.HasPrefix(line, "repo view ") {
				t.Errorf("a branch run called gh: %q", line)
			}
		}
	}
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "refs/heads/"+st.Branch); got != st.Reviewed {
		t.Errorf("origin's branch is at %q, want the reviewed commit %q", got, st.Reviewed)
	}
	desc, err := os.ReadFile(dir.File(run.DescriptionFile))
	if err != nil {
		t.Fatalf("description.md: %v", err)
	}
	if !strings.Contains(string(desc), "Add the feature") {
		t.Errorf("description.md lacks the issue title:\n%s", desc)
	}
	comments, err := filepath.Glob(dir.File("rounds", "1", "comments", "*.md"))
	if err != nil || len(comments) == 0 {
		t.Fatalf("no review comment file: %v, %v", comments, err)
	}
	comment, err := os.ReadFile(comments[0])
	if err != nil || !review.HasMarker(string(comment), st.ID, 1, review.KindReview) {
		t.Errorf("round 1's comment file = %v, %v; want the review's marker", comment, err)
	}
	banner := "  publishes the branch to origin, with no pull request: origin (" + e.origin + ") is not on GitHub\n"
	if !strings.Contains(out, banner) {
		t.Errorf("ship output lacks the banner %q:\n%s", banner, out)
	}
	if want := "ready to merge: " + st.Branch + " on origin, round 1"; !strings.Contains(out, want) {
		t.Errorf("ship output lacks %q:\n%s", want, out)
	}

	statusCode, statusOut := kingpin(t, "status", "--run", st.Code)
	if statusCode != 0 {
		t.Fatalf("status: exit %d:\n%s", statusCode, statusOut)
	}
	if want := "none: the run publishes " + st.Branch + " to origin (" + e.origin + ")"; !strings.Contains(statusOut, want) {
		t.Errorf("status lacks %q:\n%s", want, statusOut)
	}
	descPath := dir.File(run.DescriptionFile)
	descRow := false
	for _, line := range strings.Split(statusOut, "\n") {
		if strings.HasPrefix(line, "description") && strings.Contains(line, descPath) {
			descRow = true
		}
	}
	if !descRow {
		t.Errorf("status lacks a description row naming %s:\n%s", descPath, statusOut)
	}

	watchCode, watchOut := kingpin(t, "watch", "--run", st.Code, "--plain", "--no-follow")
	if watchCode != 0 {
		t.Fatalf("watch: exit %d:\n%s", watchCode, watchOut)
	}
	for name, text := range map[string]string{"ship": out, "status": statusOut, "watch": watchOut} {
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "gh ") {
				t.Errorf("%s output names gh: %q", name, line)
			}
			if strings.Contains(line, "pull request") && !strings.Contains(line, "no pull request") {
				t.Errorf("%s output names a pull request outside the banner: %q", name, line)
			}
		}
	}
}

// A branch run whose origin URL carries credentials records and shows the
// URL without them, and the token reaches no output, run file or prompt.
func TestOriginsCredentialsAreNotRecorded(t *testing.T) {
	e := newEnv(t)
	const tok = "https://oauth2:glpat-SECRET@gitlab.example.com/acme/x.git"
	const redacted = "https://gitlab.example.com/acme/x.git"
	const secret = "glpat-SECRET"
	sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
	sh(t, e.primary, "git", "config", "remote.origin.url", tok)
	sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", tok)
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 0 {
		claudeLog, _ := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
		t.Fatalf("ship: exit %d:\n%s\nclaude calls:\n%s", code, out, claudeLog)
	}
	dir, st := onlyRun(t)
	if st.Origin != redacted {
		t.Errorf("run.json origin = %q, want %q", st.Origin, redacted)
	}
	if !strings.Contains(out, "origin ("+redacted+") is not on GitHub") {
		t.Errorf("ship output lacks the redacted origin %q:\n%s", redacted, out)
	}
	if strings.Contains(out, secret) {
		t.Errorf("ship output holds the secret:\n%s", out)
	}

	statusCode, statusOut := kingpin(t, "status", "--run", st.Code)
	if statusCode != 0 {
		t.Fatalf("status: exit %d:\n%s", statusCode, statusOut)
	}
	if strings.Contains(statusOut, secret) {
		t.Errorf("status output holds the secret:\n%s", statusOut)
	}
	watchCode, watchOut := kingpin(t, "watch", "--run", st.Code, "--plain", "--no-follow")
	if watchCode != 0 {
		t.Fatalf("watch: exit %d:\n%s", watchCode, watchOut)
	}
	if strings.Contains(watchOut, secret) {
		t.Errorf("watch output holds the secret:\n%s", watchOut)
	}
	if err := filepath.WalkDir(dir.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), secret) {
			t.Errorf("run file %s holds the secret", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	claudeLog, err := os.ReadFile(filepath.Join(e.fakes, "claude.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(claudeLog), secret) {
		t.Errorf("claude.log holds the secret")
	}
}
