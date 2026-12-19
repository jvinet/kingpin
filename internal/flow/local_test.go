package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

// A local run goes to ready without fetching, pushing or reading origin.
func TestALocalRunPublishesWithNoRemote(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if w.repo.pushCalls != 0 || w.repo.fetchCalls != 0 || len(w.repo.remoteSHAs) != 0 {
			t.Errorf("pushCalls=%d fetchCalls=%d remoteSHAs=%v; want none", w.repo.pushCalls, w.repo.fetchCalls, w.repo.remoteSHAs)
		}
		w.repo.mu.Lock()
		head := w.repo.headLocked()
		diffs := append([]string(nil), w.repo.diffs...)
		w.repo.mu.Unlock()
		if st.Pushed != head {
			t.Errorf("Pushed = %q; want the fake repo's head %q", st.Pushed, head)
		}
		path := d.File(run.DescriptionFile)
		wantPublished := fmt.Sprintf("published %s on kingpin/1-do-x (no remote)", short(head))
		wantDescription := fmt.Sprintf("kingpin/1-do-x (local) holds the work, with no remote; its description is %s", path)
		var published, described int
		for _, e := range eventsOf(t, d, KindPublish) {
			if e.Text == wantPublished {
				published++
			}
			if e.Text == wantDescription {
				described++
			}
		}
		if published != 1 {
			t.Errorf("publish events = %+v; want one %q", eventsOf(t, d, KindPublish), wantPublished)
		}
		if described != 1 {
			t.Errorf("publish events = %+v; want one %q", eventsOf(t, d, KindPublish), wantDescription)
		}
		if evs := eventsOf(t, d, KindPush); len(evs) != 0 {
			t.Errorf("push events: %+v; want none", evs)
		}
		if evs := eventsOf(t, d, KindPR); len(evs) != 0 {
			t.Errorf("pr events: %+v; want none", evs)
		}
		var infos []string
		for _, e := range eventsOf(t, d, KindInfo) {
			infos = append(infos, e.Text)
		}
		for _, want := range []string{
			"keeps the branch in this repository, with no remote: this repository has no remote",
			"base: main (the branch checked out in /x/r)",
		} {
			if !slices.Contains(infos, want) {
				t.Errorf("info events = %v; want %q", infos, want)
			}
		}
		if want := "ready to merge: kingpin/1-do-x (local), round 1"; !strings.Contains(st.Reason, want) {
			t.Errorf("reason %q lacks %q", st.Reason, want)
		}
		evs, err := d.Events()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if strings.Contains(e.Text, "origin") || strings.Contains(e.Text, "pull request") {
				t.Errorf("event %s %q names origin or a pull request", e.Kind, e.Text)
			}
		}
		if len(diffs) == 0 {
			t.Error("DiffFiles was never called")
		}
		for _, df := range diffs {
			if !strings.HasPrefix(df, "refs/heads/main ") {
				t.Errorf("DiffFiles call %q; want base refs/heads/main", df)
			}
		}
	})
}

// A local push that cannot save run.json fails, changes nothing on disk, and
// logs no publish event.
func TestALocalPushThatCannotSaveFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := w.newRun(func(st *run.State) { localRun(st) })
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(d.File("run.json"))
		if err != nil {
			t.Fatal(err)
		}
		publishedBefore := len(eventsOf(t, d, KindPublish))
		if err := os.Chmod(d.Path, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(d.Path, 0o700) })
		if err := l.push(t.Context(), sha("new head")); err == nil {
			t.Fatal("push with an unwritable run directory returned nil")
		}
		after, err := os.ReadFile(d.File("run.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Error("run.json changed when the run directory could not be written")
		}
		if n := len(eventsOf(t, d, KindPublish)); n != publishedBefore {
			t.Errorf("publish events = %d, want %d", n, publishedBefore)
		}
	})
}

// A local run's setup infos leave out the reason when there is none.
func TestALocalSetupInfoWithoutWhy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) {
			localRun(st)
			st.PublishWhy, st.BaseWhy = "", ""
		})
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		var infos []string
		for _, e := range eventsOf(t, d, KindInfo) {
			infos = append(infos, e.Text)
		}
		for _, want := range []string{
			"keeps the branch in this repository, with no remote",
			"base: main",
		} {
			if !slices.Contains(infos, want) {
				t.Errorf("info events = %v; want %q", infos, want)
			}
		}
	})
}

// A fix in a local run publishes its range with a publish event and a
// comment that says Published.
func TestALocalRunsFixPublishesTheRange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		shas := w.repo.shas()
		if len(shas) < 2 {
			t.Fatalf("commits = %v; want a commit and a fix", shas)
		}
		from, to := shas[0], shas[1]
		want := fmt.Sprintf("published %s..%s on kingpin/1-do-x (no remote)", from, to)
		found := false
		for _, e := range eventsOf(t, d, KindPublish) {
			if e.Text == want {
				found = true
			}
		}
		if !found {
			t.Errorf("publish events = %+v; want %q", eventsOf(t, d, KindPublish), want)
		}
		files := branchComments(t, d)
		var fix string
		for name, body := range files {
			if strings.HasPrefix(name, "rounds/1/comments/fix-t") {
				fix = body
			}
		}
		if fix == "" {
			t.Fatalf("no fix comment under rounds/1/comments: %v", files)
		}
		if want := fmt.Sprintf("Published `%s..%s`.", from, to); !strings.Contains(fix, want) || strings.Contains(fix, "Pushed") {
			t.Errorf("fix comment lacks %q or names Pushed:\n%s", want, fix)
		}
		if w.repo.pushCalls != 0 {
			t.Errorf("pushCalls = %d; want 0", w.repo.pushCalls)
		}
	})
}

// A local run's fix of findings that makes no commit stops, saying it made
// no commit rather than that nothing was pushed.
func TestALocalFixThatMakesNoCommitStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		fixOnce(w, func() status.FixedStatus {
			return status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: "R1-F1", Rejected: "the map is made on line 2"}}}
		})
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Stopped || !strings.HasPrefix(st.Reason, "the lead's fix made no commit (") || strings.Contains(st.Reason, "pushed") {
			t.Errorf("status %s: %q; want a stop starting the lead's fix made no commit and no pushed", st.Status, st.Reason)
		}
		files := branchComments(t, d)
		var fix string
		for name, body := range files {
			if strings.HasPrefix(name, "rounds/1/comments/fix-t") {
				fix = body
			}
		}
		if fix == "" {
			t.Fatalf("no fix comment: %v", files)
		}
		var title string
		for _, line := range strings.Split(fix, "\n") {
			if strings.HasPrefix(line, "## ") {
				title = strings.TrimPrefix(line, "## ")
				break
			}
		}
		if !strings.HasSuffix(title, ": no commit") || strings.Contains(title, "nothing pushed") {
			t.Errorf("fix comment title = %q; want it to end : no commit", title)
		}
		if !strings.Contains(st.LeadInput, "made no new commit, so kingpin stopped") || strings.Contains(st.LeadInput, "pushed") {
			t.Errorf("LeadInput = %q; want the local nothingPushedPrompt and no pushed", st.LeadInput)
		}
		if w.repo.pushCalls != 0 {
			t.Errorf("pushCalls = %d; want 0", w.repo.pushCalls)
		}
	})
}

// requireClean passes local to uncommittedPrompt, so a local run says it
// publishes only commits.
func TestLocalRequireCleanUsesPublishingPrompt(t *testing.T) {
	w := newWorld(t)
	w.noGH = true
	d := w.newRun(func(st *run.State) { localRun(st) })
	l, err := newLoop(d, w.state(d), w.deps())
	if err != nil {
		t.Fatal(err)
	}
	w.repo.dirty = " M a.go"
	ok, err := l.requireClean(context.Background(), status.Fixed)
	if err != nil || ok {
		t.Fatalf("requireClean = %v, %v; want false, nil", ok, err)
	}
	if !strings.Contains(l.st.LeadInput, "kingpin publishes only commits") || strings.Contains(l.st.LeadInput, "kingpin pushes") {
		t.Errorf("requireClean's prompt = %q; want kingpin publishes only commits and no pushes", l.st.LeadInput)
	}
}

// A local run's conflict is merged from the local base branch, with no fetch.
func TestALocalRunsConflictMergesTheLocalBase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.repo.mu.Lock()
		w.repo.conflict = true
		w.repo.mu.Unlock()
		person := sha("person")
		w.repo.moveLocalBase(person)
		var d *run.Dir
		var prompt, conflictSeen, pushedSeen string
		w.agent.override = func(role, p string) (string, bool, bool) {
			if role != profile.Lead || prompt != "" || !strings.Contains(p, "git merge refs/heads/main") {
				return "", false, false
			}
			prompt = p
			st := w.state(d)
			conflictSeen, pushedSeen = st.Conflict, st.Pushed
			c := w.repo.mergeOrigin()
			return reply("Merged.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: ItemConflict, Commit: c[:10]}}}), false, true
		}
		d = w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if st.CheckFixSeq != 1 {
			t.Errorf("CheckFixSeq = %d; want 1", st.CheckFixSeq)
		}
		if conflictSeen != person {
			t.Errorf("Conflict at the check fix = %q; want %q", conflictSeen, person)
		}
		w.repo.mu.Lock()
		mergeTrees := append([]string(nil), w.repo.mergeTrees...)
		w.repo.mu.Unlock()
		if len(mergeTrees) == 0 || mergeTrees[0] != person+" "+pushedSeen {
			t.Errorf("first MergeTree = %v; want %q", mergeTrees, person+" "+pushedSeen)
		}
		for _, want := range []string{"`git merge refs/heads/main`", "the reviews read those commits"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("check-fix prompt lacks %q:\n%s", want, prompt)
			}
		}
		for _, bad := range []string{"origin", "fetch", "pushed"} {
			if strings.Contains(prompt, bad) {
				t.Errorf("check-fix prompt names %q:\n%s", bad, prompt)
			}
		}
		if w.repo.fetchCalls != 0 || w.repo.pushCalls != 0 {
			t.Errorf("fetchCalls=%d pushCalls=%d; want 0", w.repo.fetchCalls, w.repo.pushCalls)
		}
	})
}

// A local run's conflict check asks for a merge of refs/heads/main, with no
// fetch hint; a branch run still asks for a fetch of origin's base.
func TestALocalConflictCheckNamesNoFetch(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.noGH = true
	fix := w.repo.commit("fix: does not merge the base")
	conflict := sha("base moved")
	fs := status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: ItemConflict, Commit: fix[:10]}}}
	for _, c := range []struct {
		name, publish string
		wantFetch     bool
	}{
		{"local", run.PublishLocal, false},
		{"branch", run.PublishBranch, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := &Loop{
				st:   &run.State{Base: "main", Branch: "kingpin/x", Publish: c.publish, Conflict: conflict},
				deps: w.deps(),
			}
			problems := l.checkConflict(ctx, fs, []string{ItemConflict})
			if len(problems) != 1 {
				t.Fatalf("checkConflict = %v; want one problem", problems)
			}
			msg := problems[0]
			wantMerge := "git merge refs/heads/main"
			if c.wantFetch {
				wantMerge = "git merge origin/main"
			}
			if !strings.Contains(msg, "`"+wantMerge+"`") {
				t.Errorf("problem = %q; want %q", msg, wantMerge)
			}
			if got := strings.Contains(msg, "git fetch"); got != c.wantFetch {
				t.Errorf("problem = %q; want git fetch = %v", msg, c.wantFetch)
			}
		})
	}
}

// A local conflict check that cannot resolve its base names no commit, with
// no fetch.
func TestALocalBranchConflictNamesNoCommit(t *testing.T) {
	w := newWorld(t)
	w.noGH = true
	w.repo.resolveRefErrFor = "refs/heads/main"
	w.repo.resolveRefErr = errors.New("base boom")
	l := &Loop{
		st:   &run.State{Base: "main", Branch: "kingpin/x", Publish: run.PublishLocal, Pushed: sha("pushed")},
		deps: w.deps(),
	}
	_, err := l.branchConflict(context.Background())
	if err == nil || !strings.Contains(err.Error(), "refs/heads/main names no commit: base boom") || strings.Contains(err.Error(), "after a fetch") {
		t.Errorf("branchConflict = %v; want refs/heads/main names no commit: base boom, with no after a fetch", err)
	}
	if w.repo.fetchCalls != 0 {
		t.Errorf("fetchCalls = %d; want 0", w.repo.fetchCalls)
	}
}

// Every crash point of a local run resumes to a ready run without fetching
// or pushing, publishing each commit once.
func TestKillAtEveryPointLocal(t *testing.T) {
	setup := func(w *world) *run.Dir {
		w.noGH = true
		w.agent.delegate = true
		w.agent.question = status.Cheap
		w.agent.describe = true
		w.repo.mu.Lock()
		w.repo.conflict = true
		w.repo.mu.Unlock()
		w.repo.moveLocalBase(sha("main moved on"))
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && strings.Contains(prompt, "merge refs/heads/main in") {
				c := w.repo.mergeOrigin()
				return reply("Merged.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: ItemConflict, Commit: c[:10]}}}), false, true
			}
			return "", false, false
		}
		return w.newRun(func(st *run.State) {
			localRun(st)
			withSidekick(st)
			st.Unattended = true
		})
	}
	var baseline *world
	var baselineFiles map[string]string
	var baselineDesc string
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		d := setup(w)
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("baseline: %s: %s", st.Status, st.Reason)
		}
		if st.Round != 2 || st.CheckFixSeq != 1 || st.Tasks != 1 {
			t.Fatalf("baseline: round %d check fixes %d tasks %d", st.Round, st.CheckFixSeq, st.Tasks)
		}
		if w.repo.pushCalls != 0 || w.repo.fetchCalls != 0 {
			t.Errorf("baseline: pushCalls=%d fetchCalls=%d; want 0", w.repo.pushCalls, w.repo.fetchCalls)
		}
		if published := publishedEvents(t, d); len(published) != len(w.repo.shas()) {
			t.Errorf("baseline published events = %v for %d commits; want one per commit", published, len(w.repo.shas()))
		}
		baseline = w
		baselineFiles = branchComments(t, d)
		body, err := os.ReadFile(d.File(run.DescriptionFile))
		if err != nil {
			t.Fatal(err)
		}
		baselineDesc = string(body)
		for _, point := range []string{"describe:before", "describe:after", "comment:before", "comment:after"} {
			if !slices.Contains(w.points, point) {
				t.Errorf("the baseline has no crash point %q: %v", point, w.points)
			}
		}
	})
	if t.Failed() {
		return
	}
	t.Logf("%d crash points: %s", len(baseline.points), strings.Join(baseline.points, " "))
	for k := 1; k <= len(baseline.points); k++ {
		point := baseline.points[k-1]
		t.Run(fmt.Sprintf("%02d-%s", k, point), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d := setup(w)
				w.crashAt = k
				crashed, err := w.loop(t.Context(), d)
				if crashed == "" {
					t.Fatalf("no crash at point %d (err %v)", k, err)
				}
				w.crashAt = 0
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("after a crash at %s: %s: %s", crashed, st.Status, st.Reason)
				}
				if w.repo.pushCalls != 0 || w.repo.fetchCalls != 0 {
					t.Errorf("after a crash at %s: pushCalls=%d fetchCalls=%d; want 0", crashed, w.repo.pushCalls, w.repo.fetchCalls)
				}
				files := branchComments(t, d)
				var gotNames, wantNames []string
				for name := range files {
					gotNames = append(gotNames, withoutTurn(name))
				}
				for name := range baselineFiles {
					wantNames = append(wantNames, withoutTurn(name))
				}
				slices.Sort(gotNames)
				slices.Sort(wantNames)
				if !reflect.DeepEqual(gotNames, wantNames) {
					t.Errorf("comment files after a crash at %s = %v, baseline %v", crashed, gotNames, wantNames)
				}
				counts := branchMarkerCounts(files)
				if len(counts) == 0 {
					t.Errorf("after a crash at %s: no comment markers", crashed)
				}
				for marker, n := range counts {
					if n != 1 {
						t.Errorf("after a crash at %s: marker %s appears %d times", crashed, marker, n)
					}
				}
				body, err := os.ReadFile(d.File(run.DescriptionFile))
				if err != nil {
					t.Fatal(err)
				}
				if string(body) != baselineDesc {
					t.Errorf("the description after a crash at %s is not the baseline's:\n%s\nbaseline\n%s", crashed, body, baselineDesc)
				}
				if got, want := strings.Join(w.repo.shas(), " "), strings.Join(baseline.repo.shas(), " "); got != want {
					t.Errorf("commits after a crash at %s = %s, baseline %s", crashed, got, want)
				}
				if !reflect.DeepEqual(w.completed, baseline.completed) {
					t.Errorf("finished turns after a crash at %s = %v, baseline %v", crashed, w.completed, baseline.completed)
				}
				if w.removed != 1 {
					t.Errorf("worktree removed %d times after a crash at %s; want 1", w.removed, crashed)
				}
				if w.repo.branchDeleted() {
					t.Errorf("the branch was deleted after a crash at %s", crashed)
				}
				if published := publishedEvents(t, d); len(published) != len(w.repo.shas()) {
					t.Errorf("published events after a crash at %s = %v for %d commits; want one per commit", crashed, published, len(w.repo.shas()))
				}
			})
		})
	}
}

// publishedEvents returns the local run's "published ..." events.
func publishedEvents(t *testing.T, d *run.Dir) []string {
	t.Helper()
	var out []string
	for _, e := range eventsOf(t, d, KindPublish) {
		if strings.HasPrefix(e.Text, "published ") {
			out = append(out, e.Text)
		}
	}
	return out
}

// checkLocalPrompt fails when a local run's prompt says kingpin pushes,
// names origin, asks for a fetch, names a pull request, or writes the short
// base name in a git command. fixed is the local fixed part, whose sentence
// about pull requests is allowed.
func checkLocalPrompt(t *testing.T, name, prompt string) {
	t.Helper()
	rest := strings.ReplaceAll(prompt, kingpinDoesLocal("main"), "")
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`origin`),
		regexp.MustCompile(`git fetch`),
		regexp.MustCompile(`kingpin pushes`),
		regexp.MustCompile(`kingpin pushed`),
		regexp.MustCompile(`(?i)pull\s+request`),
		regexp.MustCompile(`\bPR\b`),
		regexp.MustCompile(`(^|[^/])\bmain\.\.\.`),
		regexp.MustCompile(`git merge main\b`),
		regexp.MustCompile(`git show main:`),
		regexp.MustCompile(`git diff main\b`),
	} {
		if got := re.FindString(rest); got != "" {
			t.Errorf("%s matches %s (%q):\n%s", name, re, got, prompt)
		}
	}
}

// A local run's worker prompts name the base in full, say the run has no
// remote, and forbid touching any other branch.
func TestALocalRunsPromptsNameTheLocalBase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.delegate = true
		w.agent.question = status.Expensive
		w.agent.describe = true
		w.repo.mu.Lock()
		w.repo.conflict = true
		w.repo.mu.Unlock()
		w.repo.moveLocalBase(sha("person"))
		rejected := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Sidekick && !rejected {
				rejected = true
				return reply("Done.", map[string]string{"status": "bogus"}), false, true
			}
			if role == profile.Lead && strings.Contains(prompt, "merge refs/heads/main in") {
				c := w.repo.mergeOrigin()
				return reply("Merged.", status.FixedStatus{Status: "fixed", Fixes: []status.Fix{{Item: ItemConflict, Commit: c[:10]}}}), false, true
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) {
			localRun(st)
			withSidekick(st)
		})
		done := make(chan *run.State)
		go func() { done <- mustLoop(t, w, d) }()
		synctest.Wait()
		st := w.state(d)
		if st.Status != run.Waiting || st.Waiting == nil {
			t.Fatalf("not waiting on the expensive question: %s %+v", st.Status, st.Waiting)
		}
		if err := d.Post(run.Message{Kind: run.MsgAnswers, Questions: st.Waiting.N, Answers: []run.Answer{{Default: true}}}); err != nil {
			t.Fatal(err)
		}
		st = <-done
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}

		all := ""
		for role, ps := range w.prompts {
			for i, p := range ps {
				checkLocalPrompt(t, fmt.Sprintf("%s[%d]", role, i), p)
				all += "\n" + p
			}
		}
		for _, want := range []string{
			"git diff refs/heads/main...HEAD",
			"`git merge refs/heads/main`",
			"the base branch, main, included",
			fmt.Sprintf("- Repository: the checkout %s, with no remote; base branch main. Name it in full in git commands, as `refs/heads/main`", st.Repo),
			"## Brief ",
			"## The sidekick's report",
			"## kingpin could not accept your status",
		} {
			if !strings.Contains(all, want) {
				t.Errorf("the run's prompts lack %q", want)
			}
		}
		reviewers := w.prompts[profile.Reviewer]
		if len(reviewers) == 0 {
			t.Fatal("the run has no reviewer prompts")
		}
		for i, p := range reviewers {
			if !strings.Contains(p, "git diff refs/heads/main...HEAD") {
				t.Errorf("reviewer prompt %d lacks git diff refs/heads/main...HEAD:\n%s", i+1, p)
			}
		}
		const rule = "This worktree shares the repository's branches with the person's own checkout. Do not commit to, reset, merge into or move any branch but this run's own, the base branch, main, included: it is the person's work. Merging the base branch into this run's branch, when kingpin asks, is allowed."
		for _, role := range []string{profile.Lead, profile.Sidekick} {
			ps := w.prompts[role]
			if len(ps) == 0 {
				t.Fatalf("no %s prompts", role)
			}
			if !strings.Contains(oneLine(ps[0]), rule) {
				t.Errorf("the first %s prompt lacks the base-branch rule:\n%s", role, ps[0])
			}
		}
	})

	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		d := w.newRun(func(st *run.State) {
			localRun(st)
			st.Step = StepImplement
			st.Round = 1
			st.Unattended = true
			st.Done = &status.DoneStatus{
				Status: "done", Title: "feat: X", Summary: "Makes X work.",
				Requirements: []status.Requirement{{Requirement: "X works", Commits: []string{"abc"}, Test: "TestX"}},
				CodePaths:    new(3),
			}
		})
		if err := d.WriteFile(run.DescriptionFile, []byte("Makes X work.\n\n## Requirements\n")); err != nil {
			t.Fatal(err)
		}
		l, err := newLoop(d, w.state(d), w.deps())
		if err != nil {
			t.Fatal(err)
		}
		l.st.Request = &run.Request{Round: 1, Text: "Keep the old flag as an alias."}
		l.st.Conflict = "abcdef1234567890"
		l.st.Reviewed = "head1234567890"
		rev := &review.Reviewed{}
		v := review.Verdict{}
		prompts := []struct {
			name, text string
		}{
			{"fixPrompt request and conflict", l.fixPrompt(rev, v)},
			{"takeoverPrompt", takeoverPrompt("fix round 1's findings", true)},
			{"fixedPart lead", l.fixedPart(profile.Lead)},
			{"fixedPart sidekick", l.fixedPart(profile.Sidekick)},
			{"correctionPrompt", correctionPrompt([]string{"done: no title"}, l.leadShape(status.Done))},
			{"uncommittedPrompt", uncommittedPrompt(" M a.go", "fixed", true)},
			{"nothingPushedPrompt", nothingPushedPrompt([]string{"R1-F1"}, true)},
		}
		for _, pr := range prompts {
			checkLocalPrompt(t, pr.name, pr.text)
		}
		if !strings.Contains(prompts[5].text, "kingpin publishes only commits") {
			t.Errorf("local uncommittedPrompt lacks kingpin publishes only commits:\n%s", prompts[5].text)
		}
		if !strings.Contains(prompts[6].text, "made no new commit, so kingpin stopped") || strings.Contains(prompts[6].text, "pushed") {
			t.Errorf("local nothingPushedPrompt:\n%s", prompts[6].text)
		}
		for _, i := range []int{2, 3} {
			if !strings.Contains(prompts[i].text, "This run has no remote") {
				t.Errorf("%s does not say This run has no remote:\n%s", prompts[i].name, prompts[i].text)
			}
		}
		if want := "The reviewer reviewed " + short("head1234567890") + " in a fresh session, and kingpin recorded its review.\n"; !strings.Contains(prompts[0].text, want) {
			t.Errorf("the fix prompt lacks %q:\n%s", want, prompts[0].text)
		}
	})
}

// Branch and pr prompt texts are unchanged by the local prompt work.
func TestBranchAndPRPromptsAreUnchanged(t *testing.T) {
	if got := uncommittedPrompt(" M a.go", "fixed", false); !strings.Contains(got, "kingpin pushes only commits") {
		t.Errorf("branch uncommittedPrompt:\n%s", got)
	}
	if got := nothingPushedPrompt([]string{"R1-F1"}, false); !strings.Contains(got, "so kingpin pushed\nnothing") {
		t.Errorf("branch nothingPushedPrompt:\n%s", got)
	}
	branch := &Loop{st: &run.State{Publish: run.PublishBranch}}
	if got := branch.whatKingpinDoes(); got != kingpinDoesNoPR {
		t.Errorf("branch whatKingpinDoes is not kingpinDoesNoPR:\n%s", got)
	}
	pr := &Loop{st: &run.State{}}
	if got := pr.whatKingpinDoes(); got != kingpinDoes {
		t.Errorf("pr whatKingpinDoes is not kingpinDoes:\n%s", got)
	}
}

// firstTurnOf returns the number of the first turn of role.
func firstTurnOf(t *testing.T, d *run.Dir, role string) int {
	t.Helper()
	for _, e := range eventsOf(t, d, KindTurn) {
		if e.Role == role {
			return e.Turn
		}
	}
	t.Fatalf("no turn of role %s", role)
	return 0
}

// movedWarnings returns the warnings whose text says the base moved during a
// turn.
func movedWarnings(t *testing.T, d *run.Dir) []string {
	t.Helper()
	var out []string
	for _, e := range eventsOf(t, d, KindWarning) {
		if strings.Contains(e.Text, "moved during") {
			out = append(out, e.Text)
		}
	}
	return out
}

// A local run warns when its base moves during a worker's turn, and goes on.
func TestTheBaseMovingDuringATurnIsAWarning(t *testing.T) {
	for _, c := range []struct {
		name, role string
		setup      func(*world, *run.State)
	}{
		{"lead", profile.Lead, nil},
		{"sidekick", profile.Sidekick, func(w *world, st *run.State) {
			w.agent.delegate = true
			withSidekick(st)
		}},
		{"reviewer", profile.Reviewer, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				w.noGH = true
				w.agent.findings = map[int][]review.Finding{1: {}}
				moved := false
				w.agent.override = func(role, prompt string) (string, bool, bool) {
					if role == c.role && !moved {
						moved = true
						w.repo.moveLocalBase(sha("person"))
					}
					return "", false, false
				}
				d := w.newRun(func(st *run.State) {
					localRun(st)
					if c.setup != nil {
						c.setup(w, st)
					}
				})
				st := mustLoop(t, w, d)
				if st.Status != run.Ended || !st.Ready {
					t.Fatalf("%s: %s", st.Status, st.Reason)
				}
				n := firstTurnOf(t, d, c.role)
				want := fmt.Sprintf("main moved during the %s's turn %d, from %s to %s: a worker may have moved it",
					c.name, n, short(sha("base")), short(sha("person")))
				warnings := movedWarnings(t, d)
				if len(warnings) != 1 || warnings[0] != want {
					t.Errorf("moved warnings = %v; want one %q", warnings, want)
				}
			})
		})
	}
}

// A local run whose base stays put logs no move warning.
func TestABaseThatStaysLogsNoWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if warnings := movedWarnings(t, d); len(warnings) != 0 {
			t.Errorf("moved warnings = %v; want none", warnings)
		}
	})
}

// A base read that fails logs no move warning, and the turn goes on.
func TestAnUnreadableBaseLogsNoWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		setErr := func(err error) {
			w.repo.mu.Lock()
			defer w.repo.mu.Unlock()
			if err == nil {
				w.repo.resolveRefErrFor, w.repo.resolveRefErr = "", nil
			} else {
				w.repo.resolveRefErrFor, w.repo.resolveRefErr = "refs/heads/main", err
			}
		}
		set, cleared := false, false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !set {
				set = true
				setErr(errors.New("boom"))
			} else if set && !cleared {
				cleared = true
				setErr(nil)
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if !set || !cleared {
			t.Fatalf("override set=%v cleared=%v; want both", set, cleared)
		}
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if warnings := movedWarnings(t, d); len(warnings) != 0 {
			t.Errorf("moved warnings = %v; want none", warnings)
		}
	})
}

// A branch run does not guard a base branch.
func TestABranchRunDoesNotGuardItsBase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		moved := false
		w.agent.override = func(role, prompt string) (string, bool, bool) {
			if role == profile.Lead && !moved {
				moved = true
				// Also move origin/main so a guard that forgot the Local check
				// would see a change.
				w.repo.moveLocalBase(sha("person"))
				w.repo.mu.Lock()
				w.repo.origin = sha("person")
				w.repo.fetched = sha("person")
				w.repo.mu.Unlock()
			}
			return "", false, false
		}
		d := w.newRun(func(st *run.State) { branchRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if warnings := movedWarnings(t, d); len(warnings) != 0 {
			t.Errorf("moved warnings = %v; want none", warnings)
		}
	})
}

// A local run's clean worktree goes at its end, and its branch stays.
func TestALocalRunsWorktreeGoesAndItsBranchStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.agent.findings = map[int][]review.Finding{1: {}}
		d := w.newRun(func(st *run.State) { localRun(st) })
		st := mustLoop(t, w, d)
		if st.Status != run.Ended || !st.Ready {
			t.Fatalf("%s: %s", st.Status, st.Reason)
		}
		if w.removed != 1 {
			t.Errorf("worktree removed %d times; want 1", w.removed)
		}
		if w.repo.branchDeleted() {
			t.Error("the local branch was deleted")
		}
		if w.repo.unpushedCalls != 0 || len(w.repo.remoteSHAs) != 0 {
			t.Errorf("unpushedCalls=%d remoteSHAs=%v; want none", w.repo.unpushedCalls, w.repo.remoteSHAs)
		}
		want := fmt.Sprintf("removed the worktree %s; the branch kingpin/1-do-x holds the work, and stays", w.wt)
		var infos []string
		for _, e := range eventsOf(t, d, KindInfo) {
			infos = append(infos, e.Text)
		}
		if !slices.Contains(infos, want) {
			t.Errorf("info events = %v; want %q", infos, want)
		}
	})
}

// A local run keeps its worktree when it has uncommitted changes or cannot be
// read or removed, and its clean worktree goes without asking about unpushed
// commits.
func TestWhyALocalWorktreeStays(t *testing.T) {
	ctx := context.Background()
	localState := func(w *world) *run.State {
		st := &run.State{Kind: run.KindShip, Repo: "/repo", Worktree: w.wt, Branch: w.repo.branch, Base: "main"}
		localRun(st)
		return st
	}
	t.Run("clean compared with a branch run", func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		w.repo.commit("feat: x")
		if err := os.MkdirAll(w.wt, 0o700); err != nil {
			t.Fatal(err)
		}
		local := localState(w)
		if got := WhyWorktreeStays(ctx, local, w.deps()); got != "" {
			t.Errorf("WhyWorktreeStays(local, clean) = %q; want empty", got)
		}
		if w.repo.unpushedCalls != 0 {
			t.Errorf("unpushedCalls = %d for a local run; want 0", w.repo.unpushedCalls)
		}
		branch := &run.State{Kind: run.KindShip, Repo: "/repo", Worktree: w.wt, Branch: w.repo.branch, Base: "main"}
		branchRun(branch)
		if got := WhyWorktreeStays(ctx, branch, w.deps()); got != "1 commit(s) on it are not pushed" {
			t.Errorf("WhyWorktreeStays(branch, clean) = %q; want 1 commit(s) on it are not pushed", got)
		}
	})
	t.Run("dirty", func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		if err := os.MkdirAll(w.wt, 0o700); err != nil {
			t.Fatal(err)
		}
		st := localState(w)
		w.repo.mu.Lock()
		w.repo.dirty = " M a.go"
		w.repo.mu.Unlock()
		got := RemoveWorktreeIfDone(ctx, st, w.deps())
		want := fmt.Sprintf("kept the worktree %s: it has uncommitted changes:\n M a.go", w.wt)
		if got != want {
			t.Errorf("RemoveWorktreeIfDone(dirty) = %q; want %q", got, want)
		}
		if _, err := os.Stat(w.wt); err != nil {
			t.Errorf("the dirty worktree is gone: %v", err)
		}
		if w.repo.branchDeleted() {
			t.Error("the branch was deleted")
		}
	})
	t.Run("status error", func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		if err := os.MkdirAll(w.wt, 0o700); err != nil {
			t.Fatal(err)
		}
		st := localState(w)
		w.repo.mu.Lock()
		w.repo.statusErr = errors.New("boom")
		w.repo.mu.Unlock()
		got := RemoveWorktreeIfDone(ctx, st, w.deps())
		if !strings.Contains(got, "git status failed") {
			t.Errorf("RemoveWorktreeIfDone(status error) = %q; want git status failed", got)
		}
		if _, err := os.Stat(w.wt); err != nil {
			t.Errorf("the worktree is gone after a status error: %v", err)
		}
		if w.repo.branchDeleted() {
			t.Error("the branch was deleted")
		}
	})
	t.Run("removing fails", func(t *testing.T) {
		w := newWorld(t)
		w.noGH = true
		if err := os.MkdirAll(w.wt, 0o700); err != nil {
			t.Fatal(err)
		}
		st := localState(w)
		deps := w.deps()
		deps.RemoveWorktree = func(context.Context, string, string) error { return errors.New("remove boom") }
		got := RemoveWorktreeIfDone(ctx, st, deps)
		want := fmt.Sprintf("kept the worktree %s: removing it failed: remove boom", w.wt)
		if got != want {
			t.Errorf("RemoveWorktreeIfDone(remove failure) = %q; want %q", got, want)
		}
		if w.repo.branchDeleted() {
			t.Error("the branch was deleted")
		}
		if w.repo.unpushedCalls != 0 {
			t.Errorf("unpushedCalls = %d; want 0", w.repo.unpushedCalls)
		}
	})
}

// A review stops when the worktree's HEAD is not the published commit: a
// local run says published, and a branch run says pushed.
func TestTheReviewStopsWhenHEADIsNotThePublishedCommit(t *testing.T) {
	for _, c := range []struct {
		name  string
		ready func(*testing.T, *world) (*run.Dir, *run.State)
		local bool
		verb  string
	}{
		{name: "local", ready: readyLocalRun, local: true, verb: "published"},
		{name: "branch", ready: readyBranchRun, verb: "pushed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t)
				d, st := c.ready(t, w)
				pushed := st.Pushed
				if pushed == "" {
					t.Fatal("the run's Pushed is empty")
				}
				st.Status, st.Step, st.Ended, st.Ready, st.Turn = run.Stopped, StepReview, time.Time{}, false, nil
				if err := d.Save(st); err != nil {
					t.Fatal(err)
				}
				if err := os.RemoveAll(d.RoundDir(st.Round)); err != nil {
					t.Fatal(err)
				}
				head := w.repo.commit("a person's commit")
				st = mustLoop(t, w, d)
				want := fmt.Sprintf("the worktree's HEAD %s is not the %s %s", short(head), c.verb, short(pushed))
				if st.Status != run.Stopped {
					t.Errorf("status = %s; want stopped", st.Status)
				}
				if !strings.Contains(st.Reason, want) {
					t.Errorf("reason = %q; want %q", st.Reason, want)
				}
				if c.local && strings.Contains(st.Reason, "pushed") {
					t.Errorf("local reason = %q; want no pushed", st.Reason)
				}
				if st.Reviewed == head {
					t.Errorf("st.Reviewed = %q, the new head; want the reviewed commit unchanged", st.Reviewed)
				}
			})
		})
	}
}

// A local run's cancel note names the branch that holds the work and the
// commands that delete it; a merged run gets none, and a branch run keeps its
// origin note.
func TestALocalRunsCancelNote(t *testing.T) {
	local := func(worktree string, merged bool) *run.State {
		st := &run.State{Kind: run.KindShip, Branch: "kingpin/x", Worktree: worktree}
		localRun(st)
		if merged {
			st.Merged = &run.Merge{Base: "main", Commit: "abc"}
		}
		return st
	}
	wt := t.TempDir()
	if got := ClosePRNote(local(wt, true)); got != "" {
		t.Errorf("ClosePRNote(merged local) = %q; want empty", got)
	}
	if got, want := ClosePRNote(local(wt, false)), fmt.Sprintf("the branch kingpin/x holds the work, and stays, checked out in the worktree %s; to delete both: git worktree remove --force %s && git branch -D kingpin/x", wt, wt); got != want {
		t.Errorf("ClosePRNote(local, worktree exists) = %q; want %q", got, want)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if got, want := ClosePRNote(local(gone, false)), "the branch kingpin/x holds the work, and stays; to delete it: git branch -D kingpin/x"; got != want {
		t.Errorf("ClosePRNote(local, worktree gone) = %q; want %q", got, want)
	}
	branch := &run.State{Kind: run.KindShip, Branch: "kingpin/x", Pushed: "abc", Worktree: gone}
	branchRun(branch)
	if got, want := ClosePRNote(branch), "the branch kingpin/x stays on origin; to delete it: git push origin --delete kingpin/x"; got != want {
		t.Errorf("ClosePRNote(branch) = %q; want %q", got, want)
	}
}

// A local run's fixed part speaks of no PR, never a pull request.
func TestLocalFixedPartAvoidsPullRequest(t *testing.T) {
	got := kingpinDoesLocal("main")
	if strings.Contains(got, "pull request") {
		t.Errorf("kingpinDoesLocal names a pull request:\n%s", got)
	}
	if !strings.Contains(got, "This run has no remote") || !strings.Contains(got, "the base branch, main, included") {
		t.Errorf("kingpinDoesLocal lacks its local facts:\n%s", got)
	}
}
