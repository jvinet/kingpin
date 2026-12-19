package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
)

// noGHPath makes a PATH holding git and no gh.
func noGHPath(t *testing.T) string {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func tempRepoWithOrigin(t *testing.T, configure func(dir string)) string {
	t.Helper()
	dir := t.TempDir()
	sh(t, dir, "git", "init", "--quiet", "-b", "main")
	configure(dir)
	return dir
}

func writeLocalIssue(t *testing.T) string {
	t.Helper()
	issue := filepath.Join(t.TempDir(), "issue.md")
	if err := os.WriteFile(issue, []byte("Add the feature\n\nThe repository needs feature.txt.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return issue
}

// redactURL removes an http(s) URL's whole userinfo and another scheme's
// password, and leaves a URL with no scheme untouched.
func TestRedactURL(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"https://oauth2:glpat-SECRET@gitlab.example.com/acme/x.git", "https://gitlab.example.com/acme/x.git"},
		{"https://ghp_TOKEN@github.com/o/r.git", "https://github.com/o/r.git"},
		{"HTTPS://u:p@Host/x", "HTTPS://Host/x"},
		{"http://u:p@h:8080/x", "http://h:8080/x"},
		{"https://u:p@h", "https://h"},
		{"https://u:p@h?x=@", "https://h?x=@"},
		{"https://a@b@h/r", "https://h/r"},
		{"https://h/a@b", "https://h/a@b"},
		{"https://h/x", "https://h/x"},
		{"ssh://git@example.org/r.git", "ssh://git@example.org/r.git"},
		{"ssh://git:pw@example.org/r.git", "ssh://git@example.org/r.git"},
		{"ssh://:pw@h/r", "ssh://h/r"},
		{"git+ssh://u:p@h/r", "git+ssh://u@h/r"},
		{"git@github.com:o/r.git", "git@github.com:o/r.git"},
		{"/srv/git/r.git", "/srv/git/r.git"},
		{"file:///srv/r.git", "file:///srv/r.git"},
		{"/tmp/x://u:p@h/r", "/tmp/x://u:p@h/r"},
		{"://u:p@h/r", "://u:p@h/r"},
		{"", ""},
	} {
		if got := redactURL(c.in); got != c.want {
			t.Errorf("redactURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Both ship and review need a checkout to find the repository's primary
// checkout.
func TestShipAndReviewNeedACheckout(t *testing.T) {
	newEnv(t)
	issue := writeLocalIssue(t)
	t.Chdir(t.TempDir())
	for _, c := range []struct {
		name string
		args []string
	}{
		{"ship", []string{"ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"}},
		{"review", []string{"review", "1", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, out := kingpin(t, c.args...)
			if code == 0 || !strings.Contains(out, "run kingpin in a checkout of the repository:") {
				t.Errorf("%s outside a checkout: exit %d:\n%s; want a non-zero exit naming \"run kingpin in a checkout of the repository\"", c.name, code, out)
			}
		})
	}
}

// --publish takes pr, branch or local; anything else names the value it was
// given.
func TestPublishRefusesAnUnknownWay(t *testing.T) {
	e := newEnv(t)
	issue := writeLocalIssue(t)
	code, out := kingpin(t, "ship", "--file", issue, "--publish", "bogus", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	const want = `--publish takes pr, branch or local, not "bogus"`
	if code != 2 || !strings.Contains(out, want) {
		t.Errorf("ship --publish bogus: exit %d:\n%s; want exit 2 holding %q", code, out, want)
	}
	if ids, _ := run.List(e.state); len(ids) != 0 {
		t.Errorf("a refused run left run directories: %v", ids)
	}
	_, err := shipWay(context.Background(), t.TempDir(), "bogus")
	if err == nil || err.Error() != want {
		t.Errorf("shipWay bogus = %v; want error %q", err, want)
	}
}

// --publish local chooses a local run without reading origin, and no origin
// with no flag gives one too, naming any other remotes in the reason.
func TestShipWayLocal(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	t.Run("--publish local in a GitHub repository", func(t *testing.T) {
		log := filepath.Join(e.fakes, "gh.log")
		_ = os.Remove(log)
		w, err := shipWay(ctx, e.primary, "local")
		if err != nil || w.publish != run.PublishLocal || w.why != "--publish local chose it" || w.origin != "" {
			t.Errorf("shipWay local = %+v, %v; want local, --publish local chose it, and no origin", w, err)
		}
		if _, err := os.Stat(log); !os.IsNotExist(err) {
			b, _ := os.ReadFile(log)
			t.Errorf("shipWay local called gh:\n%s", b)
		}
	})
	fresh := func(t *testing.T, remotes ...string) string {
		t.Helper()
		dir := t.TempDir()
		sh(t, dir, "git", "init", "--quiet", "-b", "main")
		for _, name := range remotes {
			sh(t, dir, "git", "remote", "add", name, "/nowhere-"+name)
		}
		return dir
	}
	t.Run("no remote", func(t *testing.T) {
		dir := fresh(t)
		w, err := shipWay(ctx, dir, "")
		if err != nil || w.publish != run.PublishLocal || w.why != "this repository has no remote" || w.origin != "" {
			t.Errorf("shipWay = %+v, %v; want local, this repository has no remote, and no origin", w, err)
		}
	})
	t.Run("one other remote", func(t *testing.T) {
		dir := fresh(t, "upstream")
		w, err := shipWay(ctx, dir, "")
		const why = "this repository has no origin; it has the remote upstream, and kingpin pushes to origin only, so the run pushes nothing"
		if err != nil || w.publish != run.PublishLocal || w.why != why || w.origin != "" {
			t.Errorf("shipWay = %+v, %v; want local, %q, and no origin", w, err, why)
		}
	})
	t.Run("other remotes", func(t *testing.T) {
		dir := fresh(t, "upstream", "backup")
		w, err := shipWay(ctx, dir, "")
		const why = "this repository has no origin; it has the remotes backup and upstream, and kingpin pushes to origin only, so the run pushes nothing"
		if err != nil || w.publish != run.PublishLocal || w.why != why || w.origin != "" {
			t.Errorf("shipWay = %+v, %v; want local, %q, and no origin", w, err, why)
		}
	})
	t.Run("three remotes", func(t *testing.T) {
		dir := fresh(t, "a", "b", "c")
		w, err := shipWay(ctx, dir, "")
		const why = "this repository has no origin; it has the remotes a, b and c, and kingpin pushes to origin only, so the run pushes nothing"
		if err != nil || w.publish != run.PublishLocal || w.why != why || w.origin != "" {
			t.Errorf("shipWay = %+v, %v; want local, %q, and no origin", w, err, why)
		}
	})
	t.Run("--publish branch and pr need origin", func(t *testing.T) {
		dir := fresh(t)
		for _, flag := range []string{"branch", "pr"} {
			_, err := shipWay(ctx, dir, flag)
			var ue usageErr
			if !errors.As(err, &ue) || !strings.Contains(ue.msg, "has no origin") || !strings.Contains(ue.msg, "--publish local") {
				t.Errorf("shipWay --publish %s with no origin = %v; want a usage error naming has no origin and --publish local", flag, err)
			}
		}
	})
}

// A git failure reading the remotes reads as a repository with no remote.
func TestNoOriginWhyWhenGitFails(t *testing.T) {
	newEnv(t)
	if got := noOriginWhy(context.Background(), t.TempDir()); got != "this repository has no remote" {
		t.Errorf("noOriginWhy outside a repository = %q; want %q", got, "this repository has no remote")
	}
}

// localBase takes --base when it names a local branch, otherwise the branch
// the primary checkout has checked out.
func TestLocalBase(t *testing.T) {
	ctx := context.Background()
	newEnv(t)
	repo := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		sh(t, dir, "git", "init", "--quiet", "-b", "main")
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, dir, "git", "add", "a.txt")
		sh(t, dir, "git", "commit", "--quiet", "-m", "init")
		sh(t, dir, "git", "checkout", "--quiet", "-b", "trunk")
		if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sh(t, dir, "git", "add", "b.txt")
		sh(t, dir, "git", "commit", "--quiet", "-m", "trunk")
		return dir
	}
	t.Run("checked out branch", func(t *testing.T) {
		dir := repo(t)
		base, why, err := localBase(ctx, dir, "")
		if err != nil || base != "trunk" || why != "the branch checked out in "+dir {
			t.Errorf("localBase = %q, %q, %v; want trunk and the branch checked out in %s", base, why, err, dir)
		}
	})
	t.Run("--base main", func(t *testing.T) {
		dir := repo(t)
		base, why, err := localBase(ctx, dir, "main")
		if err != nil || base != "main" || why != "--base chose it" {
			t.Errorf("localBase(--base main) = %q, %q, %v; want main, --base chose it, nil", base, why, err)
		}
	})
	t.Run("--base nosuch", func(t *testing.T) {
		dir := repo(t)
		_, _, err := localBase(ctx, dir, "nosuch")
		if err == nil || !strings.Contains(err.Error(), "--base nosuch names no branch") {
			t.Errorf("localBase(--base nosuch) = %v; want an error naming --base nosuch names no branch", err)
		}
	})
	t.Run("detached HEAD", func(t *testing.T) {
		dir := repo(t)
		sh(t, dir, "git", "checkout", "--quiet", "--detach")
		_, _, err := localBase(ctx, dir, "")
		if err == nil || !strings.Contains(err.Error(), "detached HEAD") || !strings.Contains(err.Error(), "--base") {
			t.Errorf("localBase on a detached HEAD = %v; want an error naming detached HEAD and --base", err)
		}
	})
	t.Run("detached HEAD with --base main", func(t *testing.T) {
		dir := repo(t)
		sh(t, dir, "git", "checkout", "--quiet", "--detach")
		base, why, err := localBase(ctx, dir, "main")
		if err != nil || base != "main" || why != "--base chose it" {
			t.Errorf("localBase(--base main) on a detached HEAD = %q, %q, %v; want main, --base chose it, nil", base, why, err)
		}
	})
	t.Run("unborn branch", func(t *testing.T) {
		dir := repo(t)
		sh(t, dir, "git", "checkout", "--orphan", "fresh")
		_, _, err := localBase(ctx, dir, "")
		want := fmt.Sprintf("the branch fresh checked out in %s has no commit yet: commit to it first", dir)
		if err == nil || err.Error() != want {
			t.Errorf("localBase on an unborn branch = %v; want %q", err, want)
		}
	})
	t.Run("not a repository", func(t *testing.T) {
		_, _, err := localBase(ctx, t.TempDir(), "")
		if err == nil || !strings.Contains(err.Error(), "not a git repository") {
			t.Errorf("localBase outside a repository = %v; want git's not a git repository error", err)
		}
	})
}

// A broken git config makes readOrigin fail with git's error, not the
// no-origin refusal.
func TestReadOriginReportsABadConfig(t *testing.T) {
	dir := tempRepoWithOrigin(t, func(string) {})
	f, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n[remote \"origin\"\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err = readOrigin(context.Background(), dir)
	if err == nil || errors.Is(err, errNoOrigin) {
		t.Errorf("readOrigin = %v; want an error that is not errNoOrigin", err)
	}
	if err != nil && !strings.Contains(err.Error(), "bad config line") {
		t.Errorf("readOrigin error = %v; want git's bad config line error", err)
	}
}

// When origin is not a repository git can reach, ship fails at ls-remote
// with git's error and starts no run.
func TestAShipFailsWhenOriginIsUnreachable(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	missing := filepath.Join(t.TempDir(), "missing.git")
	sh(t, e.primary, "git", "config", "remote.origin.url", missing)
	issue := writeLocalIssue(t)
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 1 {
		t.Fatalf("ship: exit %d:\n%s; want exit 1", code, out)
	}
	if !strings.Contains(out, "ls-remote") || !strings.Contains(out, "does not appear to be a git repository") {
		t.Errorf("ship output =\n%s\nwant git's ls-remote error", out)
	}
	if ids, _ := run.List(e.state); len(ids) != 0 {
		t.Errorf("a refused run left run directories: %v", ids)
	}
}

func TestTheseOriginsAreOnGitHub(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	cases := []struct {
		name string
		set  func(t *testing.T, dir string)
	}{
		{"https", func(t *testing.T, dir string) {
			sh(t, dir, "git", "config", "remote.origin.url", "https://github.com/acme/r.git")
		}},
		{"ssh", func(t *testing.T, dir string) {
			sh(t, dir, "git", "config", "remote.origin.url", "ssh://git@github.com/acme/r.git")
		}},
		{"scp", func(t *testing.T, dir string) {
			sh(t, dir, "git", "config", "remote.origin.url", "git@github.com:acme/r.git")
		}},
		{"insteadOf alias", func(t *testing.T, dir string) {
			sh(t, dir, "git", "config", "remote.origin.url", "gh:acme/r")
			sh(t, dir, "git", "config", "url.https://github.com/.insteadOf", "gh:")
		}},
		{"insteadOf to path", func(t *testing.T, dir string) {
			sh(t, dir, "git", "config", "remote.origin.url", "https://github.com/acme/r.git")
			sh(t, dir, "git", "config", "url."+filepath.Join(dir, "local.git")+".insteadOf", "https://github.com/acme/r.git")
		}},
	}
	for _, c := range cases {
		t.Run("no gh "+c.name, func(t *testing.T) {
			dir := tempRepoWithOrigin(t, func(dir string) { c.set(t, dir) })
			t.Setenv("PATH", noGHPath(t))
			_, err := shipWay(ctx, dir, "")
			if err == nil || !strings.Contains(err.Error(), "--publish branch") {
				t.Errorf("shipWay = %v; want the gh-not-on-PATH error naming --publish branch", err)
			}
		})
	}
	for _, c := range cases {
		t.Run("gh "+c.name, func(t *testing.T) {
			dir := tempRepoWithOrigin(t, func(dir string) { c.set(t, dir) })
			_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
			w, err := shipWay(ctx, dir, "")
			if err != nil || w.publish != run.PublishPR {
				t.Fatalf("shipWay = %+v, %v; want pr", w, err)
			}
			if b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log")); err == nil {
				if strings.Contains(string(b), "auth status --hostname github.com") {
					t.Errorf("gh was asked about github.com:\n%s", b)
				}
				if c.name != "insteadOf alias" && strings.Contains(string(b), "auth status") {
					t.Errorf("gh was asked about a GitHub origin:\n%s", b)
				}
			}
		})
	}
}

// ssh hosts count as the host ssh -G names, as gh reads them.
func TestSSHHostsResolveAsGHResolvesThem(t *testing.T) {
	ctx := context.Background()
	t.Run("ssh alias of github.com", func(t *testing.T) {
		e := newEnv(t)
		if err := os.WriteFile(filepath.Join(e.fakes, "ssh-hosts"), []byte("github-work github.com\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := tempRepoWithOrigin(t, func(d string) {
			sh(t, d, "git", "config", "remote.origin.url", "git@github-work:o/r.git")
		})
		w, err := shipWay(ctx, dir, "")
		if err != nil || w.publish != run.PublishPR || w.why != "origin (git@github-work:o/r.git) is on GitHub" {
			t.Errorf("shipWay = %+v, %v; want pr origin git@github-work:o/r.git", w, err)
		}
		w, err = shipWay(ctx, dir, "pr")
		if err != nil || w.publish != run.PublishPR {
			t.Errorf("shipWay --publish pr = %+v, %v; want pr", w, err)
		}
		if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
			t.Errorf("gh.log exists without a gh call: %v", err)
		}
		b, err := os.ReadFile(filepath.Join(e.fakes, "ssh.log"))
		if err != nil || !strings.Contains(string(b), "-G -- github-work\n") {
			t.Errorf("ssh.log = %q, %v; want -G -- github-work", b, err)
		}
	})
	t.Run("ssh.github.com", func(t *testing.T) {
		e := newEnv(t)
		dir := tempRepoWithOrigin(t, func(d string) {
			sh(t, d, "git", "config", "remote.origin.url", "ssh://git@ssh.github.com:443/o/r.git")
		})
		w, err := shipWay(ctx, dir, "")
		if err != nil || w.publish != run.PublishPR || w.why != "origin (ssh://git@ssh.github.com:443/o/r.git) is on GitHub" {
			t.Errorf("shipWay = %+v, %v; want pr origin ssh.github.com", w, err)
		}
		if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
			t.Errorf("gh.log exists without a gh call: %v", err)
		}
		b, err := os.ReadFile(filepath.Join(e.fakes, "ssh.log"))
		if err != nil || !strings.Contains(string(b), "-G -- ssh.github.com\n") {
			t.Errorf("ssh.log = %q, %v; want -G -- ssh.github.com", b, err)
		}
	})
	t.Run("ghe through ssh alias", func(t *testing.T) {
		e := newEnv(t)
		if err := os.WriteFile(filepath.Join(e.fakes, "ssh-hosts"), []byte("work-ghe ghe.example\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e.fakes, "gh-auth.json"), []byte(`{"hosts":{"ghe.example":[{"state":"success"}]}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := tempRepoWithOrigin(t, func(d string) {
			sh(t, d, "git", "config", "remote.origin.url", "git@work-ghe:o/r.git")
		})
		w, err := shipWay(ctx, dir, "")
		if err != nil || w.publish != run.PublishPR || w.why != "origin (git@work-ghe:o/r.git) is on GitHub" {
			t.Errorf("shipWay = %+v, %v; want pr origin git@work-ghe:o/r.git", w, err)
		}
		b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		if err != nil || !strings.Contains(string(b), "auth status --hostname ghe.example") || strings.Contains(string(b), "work-ghe") {
			t.Errorf("gh.log = %q, %v; want auth status for ghe.example and not work-ghe", b, err)
		}
	})
}

// ship reads its issue by number or URL in a pr run, and refuses another
// repository's URL.
func TestShipReadsItsIssueInAPRRun(t *testing.T) {
	const flagsLead = "claude:opus:high"
	const flagsReviewer = "claude:sonnet"
	t.Run("issue URL, closed", func(t *testing.T) {
		e := newEnv(t)
		if err := os.WriteFile(filepath.Join(e.fakes, "gh-issue-state"), []byte("CLOSED\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out := kingpin(t, "ship", "https://github.com/o/r/issues/5", "--lead", flagsLead, "--reviewer", flagsReviewer)
		if code != 1 || !strings.Contains(out, "https://github.com/o/r/issues/5 is closed") {
			t.Errorf("ship: exit %d:\n%s; want exit 1 saying the issue is closed", code, out)
		}
		b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		if err != nil || !strings.Contains(string(b), "issue view 5 --repo o/r") {
			t.Errorf("gh.log = %q, %v; want issue view 5 --repo o/r", b, err)
		}
		if ids, _ := run.List(e.state); len(ids) != 0 {
			t.Errorf("a refused run left run directories: %v", ids)
		}
	})
	t.Run("issue number, closed", func(t *testing.T) {
		e := newEnv(t)
		if err := os.WriteFile(filepath.Join(e.fakes, "gh-issue-state"), []byte("CLOSED\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out := kingpin(t, "ship", "5", "--lead", flagsLead, "--reviewer", flagsReviewer)
		if code != 1 || !strings.Contains(out, "https://github.com/o/r/issues/5 is closed") {
			t.Errorf("ship: exit %d:\n%s; want exit 1 saying the issue is closed", code, out)
		}
		b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		if err != nil || !strings.Contains(string(b), "issue view 5 --repo o/r") {
			t.Errorf("gh.log = %q, %v; want issue view 5 --repo o/r", b, err)
		}
		if ids, _ := run.List(e.state); len(ids) != 0 {
			t.Errorf("a refused run left run directories: %v", ids)
		}
	})
	t.Run("another repository's URL", func(t *testing.T) {
		e := newEnv(t)
		code, out := kingpin(t, "ship", "https://github.com/x/y/issues/5", "--lead", flagsLead, "--reviewer", flagsReviewer)
		if code != 1 || !strings.Contains(out, "https://github.com/x/y/issues/5 is in x/y, but this checkout is o/r") {
			t.Errorf("ship: exit %d:\n%s; want exit 1 naming the other repository", code, out)
		}
		b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		if err == nil && strings.Contains(string(b), "issue view") {
			t.Errorf("gh.log = %q; want no issue view", b)
		}
		if ids, _ := run.List(e.state); len(ids) != 0 {
			t.Errorf("a refused run left run directories: %v", ids)
		}
	})
}

func TestAnotherRemoteOnGitHubLeavesOriginOffGitHub(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"upstream", "mirror"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			const origin = "ssh://git@example.org/tool.git"
			sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
			sh(t, e.primary, "git", "config", "remote.origin.url", origin)
			sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", origin)
			sh(t, e.primary, "git", "remote", "add", name, "https://github.com/o/r.git")
			w, err := shipWay(ctx, e.primary, "")
			if err != nil || w.publish != run.PublishBranch || w.why != "origin ("+origin+") is not on GitHub" {
				t.Errorf("shipWay = %+v, %v; want branch origin %s", w, err, origin)
			}
			code, out := kingpin(t, "review", "1", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
			if code != 1 || !strings.Contains(out, "origin ("+origin+") is not on GitHub") {
				t.Errorf("review: exit %d:\n%s; want exit 1 saying origin is not on GitHub", code, out)
			}
		})
	}
}

func TestAGitHubAliasGHCannotReadStopsWithGHsError(t *testing.T) {
	e := newEnv(t)
	const alias = "git@github-work:o/r.git"
	sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
	sh(t, e.primary, "git", "config", "remote.origin.url", alias)
	sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", alias)
	if err := os.WriteFile(filepath.Join(e.fakes, "ssh-hosts"), []byte("github-work github.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.fakes, "gh-repo-view.err"), []byte("GraphQL: Could not resolve to a Repository with the name 'o/r'.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	w, err := shipWay(ctx, e.primary, "")
	if err != nil || w.publish != run.PublishPR || w.why != "origin ("+alias+") is on GitHub" {
		t.Errorf("shipWay = %+v, %v; want pr origin %s", w, err, alias)
	}
	issue := writeLocalIssue(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"ship --file", []string{"ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"}},
		{"ship --file --publish pr", []string{"ship", "--file", issue, "--publish", "pr", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"}},
		{"ship issue", []string{"ship", "12", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"}},
		{"review", []string{"review", "6", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, out := kingpin(t, c.args...)
			if code != 1 || !strings.Contains(out, "Could not resolve to a Repository") ||
				strings.Contains(out, "is not on GitHub") || strings.Contains(out, "issue numbers need a GitHub repository") {
				t.Errorf("exit %d:\n%s; want exit 1 with gh's error and no fallback", code, out)
			}
		})
	}
	if ids, _ := run.List(e.state); len(ids) != 0 {
		t.Errorf("a failed ship left run directories: %v", ids)
	}
}

func TestAnotherHostIsABranchRun(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	const origin = "ssh://git@example.org/tool.git"
	repo := func(t *testing.T) string {
		return tempRepoWithOrigin(t, func(dir string) {
			sh(t, dir, "git", "config", "remote.origin.url", origin)
		})
	}
	resetAuth := func() {
		for _, name := range []string{"gh-auth.json", "gh-auth.exit", "gh.log"} {
			_ = os.Remove(filepath.Join(e.fakes, name))
		}
	}
	t.Run("no account", func(t *testing.T) {
		resetAuth()
		w, err := shipWay(ctx, repo(t), "")
		if err != nil || w.publish != run.PublishBranch || w.why != "origin ("+origin+") is not on GitHub" {
			t.Errorf("shipWay = %+v, %v", w, err)
		}
	})
	t.Run("no account on ghe.example", func(t *testing.T) {
		resetAuth()
		const ghe = "https://ghe.example/o/r.git"
		dir := tempRepoWithOrigin(t, func(d string) {
			sh(t, d, "git", "config", "remote.origin.url", ghe)
		})
		w, err := shipWay(ctx, dir, "")
		if err != nil || w.publish != run.PublishBranch || w.why != "origin ("+ghe+") is not on GitHub" {
			t.Errorf("shipWay = %+v, %v; want branch origin %s", w, err, ghe)
		}
		b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		if err != nil || !strings.Contains(string(b), "auth status --hostname ghe.example") || strings.Contains(string(b), "repo view") {
			t.Errorf("gh.log = %q, %v; want auth status for ghe.example and no repo view", b, err)
		}
	})
	t.Run("account with error state", func(t *testing.T) {
		resetAuth()
		if err := os.WriteFile(filepath.Join(e.fakes, "gh-auth.json"), []byte(`{"hosts":{"example.org":[{"state":"error"}]}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		w, err := shipWay(ctx, repo(t), "")
		if err != nil || w.publish != run.PublishPR {
			t.Errorf("shipWay = %+v, %v; want pr", w, err)
		}
	})
	t.Run("gh exits 1 with empty json", func(t *testing.T) {
		resetAuth()
		if err := os.WriteFile(filepath.Join(e.fakes, "gh-auth.json"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e.fakes, "gh-auth.exit"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := repo(t)
		if _, err := shipWay(ctx, dir, ""); err == nil || !strings.HasSuffix(err.Error(), "; --publish pr or --publish branch chooses how the run publishes instead") {
			t.Errorf("shipWay = %v; want an error ending with the --publish choice", err)
		}
		w, err := shipWay(ctx, dir, "pr")
		if err != nil || w.publish != run.PublishPR || w.why != "--publish pr chose it" || w.origin != origin {
			t.Errorf("shipWay with --publish pr = %+v, %v; want pr origin %s", w, err, origin)
		}
	})
	t.Run("no gh on PATH", func(t *testing.T) {
		resetAuth()
		const ghe = "https://ghe.example/o/r.git"
		dir := tempRepoWithOrigin(t, func(d string) {
			sh(t, d, "git", "config", "remote.origin.url", ghe)
		})
		githubURL := tempRepoWithOrigin(t, func(d string) {
			sh(t, d, "git", "config", "remote.origin.url", "https://github.com/acme/r.git")
		})
		t.Setenv("PATH", noGHPath(t))
		w, err := shipWay(ctx, dir, "")
		wantWhy := "origin (" + ghe + ") is not on github.com, and gh is not on PATH to ask whether ghe.example is a GitHub host: with gh signed in to it (gh auth login --hostname ghe.example), a new run opens a pull request"
		if err != nil || w.publish != run.PublishBranch || w.origin != ghe || w.why != wantWhy {
			t.Errorf("shipWay = %+v, %v; want branch origin %s and why %q", w, err, ghe, wantWhy)
		}
		_, err = shipWay(ctx, dir, "pr")
		wantUsage := "--publish pr opens a pull request through gh, and gh is not on PATH to ask whether origin's host, ghe.example, is a GitHub host: install gh and sign in with gh auth login --hostname ghe.example"
		if err == nil || err.Error() != wantUsage {
			t.Errorf("shipWay pr without gh = %v; want %q", err, wantUsage)
		}
		if _, err := shipWay(ctx, githubURL, ""); err == nil || !strings.Contains(err.Error(), "gh is not on PATH") || !strings.Contains(err.Error(), "--publish branch") {
			t.Errorf("shipWay on github.com without gh = %v; want the error naming both ways out", err)
		}
	})
	t.Run("no host without gh", func(t *testing.T) {
		resetAuth()
		dir := tempRepoWithOrigin(t, func(d string) {
			sh(t, d, "git", "config", "remote.origin.url", e.origin)
		})
		t.Setenv("PATH", noGHPath(t))
		w, err := shipWay(ctx, dir, "")
		want := "origin (" + e.origin + ") is not on GitHub"
		if err != nil || w.publish != run.PublishBranch || w.why != want {
			t.Errorf("shipWay local origin without gh = %+v, %v; want branch why %q", w, err, want)
		}
	})
}

// onGitHub asks gh once about a host that both forms of origin name.
func TestShipWayAsksGHAboutAHostOnce(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"gh-auth.json", "gh-auth.exit", "gh.log"} {
		_ = os.Remove(filepath.Join(e.fakes, name))
	}
	dir := tempRepoWithOrigin(t, func(dir string) {
		sh(t, dir, "git", "config", "remote.origin.url", "https://ghe.example/o/r.git")
	})
	w, err := shipWay(context.Background(), dir, "")
	if err != nil || w.publish != run.PublishBranch {
		t.Fatalf("shipWay = %+v, %v; want branch", w, err)
	}
	b, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.Contains(line, "auth status") {
			calls++
		}
	}
	if calls != 1 {
		t.Errorf("gh got %d auth status calls, want 1:\n%s", calls, b)
	}
}

// shipWay records origin's URL, and names it in its whys and refusals,
// with its credentials removed.
func TestShipWayRedactsOrigin(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	const gitlabTok = "https://oauth2:glpat-SECRET@gitlab.example.com/acme/x.git"
	const gitlabRedacted = "https://gitlab.example.com/acme/x.git"
	const githubTok = "https://x-access-token:ghp_SECRET@github.com/o/r.git"
	const githubRedacted = "https://github.com/o/r.git"
	repo := func(t *testing.T, url string) string {
		t.Helper()
		return tempRepoWithOrigin(t, func(dir string) {
			sh(t, dir, "git", "config", "remote.origin.url", url)
		})
	}
	resetAuth := func() {
		for _, name := range []string{"gh-auth.json", "gh-auth.exit", "gh.log"} {
			_ = os.Remove(filepath.Join(e.fakes, name))
		}
	}
	t.Run("branch", func(t *testing.T) {
		resetAuth()
		w, err := shipWay(ctx, repo(t, gitlabTok), "")
		if err != nil || w.publish != run.PublishBranch || w.origin != gitlabRedacted ||
			w.why != "origin ("+gitlabRedacted+") is not on GitHub" {
			t.Errorf("shipWay = %+v, %v; want branch origin %s", w, err, gitlabRedacted)
		}
	})
	t.Run("pr", func(t *testing.T) {
		resetAuth()
		w, err := shipWay(ctx, repo(t, githubTok), "")
		if err != nil || w.publish != run.PublishPR || w.origin != githubRedacted ||
			w.why != "origin ("+githubRedacted+") is on GitHub" {
			t.Errorf("shipWay = %+v, %v; want pr origin %s", w, err, githubRedacted)
		}
	})
	t.Run("publish pr off GitHub", func(t *testing.T) {
		resetAuth()
		_, err := shipWay(ctx, repo(t, gitlabTok), "pr")
		if err == nil || !strings.Contains(err.Error(), "origin ("+gitlabRedacted+") is not on GitHub") || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("shipWay = %v; want refusal naming %s and no SECRET", err, gitlabRedacted)
		}
	})
	t.Run("no gh", func(t *testing.T) {
		resetAuth()
		dir := repo(t, githubTok)
		t.Setenv("PATH", noGHPath(t))
		_, err := shipWay(ctx, dir, "")
		if err == nil || !strings.Contains(err.Error(), "origin ("+githubRedacted+") is on GitHub, and gh is not on PATH") || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("shipWay = %v; want gh-not-on-PATH refusal naming %s and no SECRET", err, githubRedacted)
		}
	})
}

// A local ship is refused before a run is created when it cannot name a base
// branch, asked for a publish that needs origin, or given an issue number.
func TestALocalShipIsRefusedBeforeARun(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "remote", "remove", "origin")
	issue := writeLocalIssue(t)
	for _, c := range []struct {
		name  string
		setup func(t *testing.T)
		args  []string
		code  int
		text  string
	}{
		{"detached HEAD", func(t *testing.T) {
			sh(t, e.primary, "git", "checkout", "--quiet", "--detach")
		}, []string{"ship", "--file", issue}, 1, "--base"},
		{"--base nosuch", func(t *testing.T) {
			sh(t, e.primary, "git", "checkout", "--quiet", "main")
		}, []string{"ship", "--base", "nosuch", "--file", issue}, 1, "nosuch"},
		{"--publish branch", func(t *testing.T) {
			sh(t, e.primary, "git", "checkout", "--quiet", "main")
		}, []string{"ship", "--publish", "branch", "--file", issue}, 2, "--publish local"},
		{"issue number", func(t *testing.T) {
			sh(t, e.primary, "git", "checkout", "--quiet", "main")
		}, []string{"ship", "5"}, 2, "--file"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.setup(t)
			args := append(append([]string{}, c.args...), "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
			code, out := kingpin(t, args...)
			if code != c.code || !strings.Contains(out, c.text) {
				t.Errorf("ship: exit %d:\n%s; want exit %d holding %q", code, out, c.code, c.text)
			}
			if ids, _ := run.List(e.state); len(ids) != 0 {
				t.Errorf("a refused run left run directories: %v", ids)
			}
		})
	}
}

func TestPublishBranchInAGitHubRepositoryCallsNoGH(t *testing.T) {
	e := newEnv(t)
	issue := writeLocalIssue(t)
	code, out := kingpin(t, "ship", "--file", issue, "--publish", "branch", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 0 {
		t.Fatalf("ship: exit %d:\n%s", code, out)
	}
	_, st := onlyRun(t)
	if st.Status != run.Ended || !st.Ready {
		t.Fatalf("status %s ready %v: %s", st.Status, st.Ready, st.Reason)
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("a branch run called gh:\n%s", b)
	}
	if st.Publish != run.PublishBranch || st.PublishWhy != "--publish branch chose it" {
		t.Errorf("run.json publish = %q, why %q", st.Publish, st.PublishWhy)
	}
	if want := "  publishes the branch to origin, with no pull request: --publish branch chose it\n"; !strings.Contains(out, want) {
		t.Errorf("the banner lacks %q:\n%s", want, out)
	}
	if got := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", st.Branch); got == "" {
		t.Error("origin has no branch")
	}
}

func TestPublishPRNeedsGitHub(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	issue := writeLocalIssue(t)
	code, out := kingpin(t, "ship", "--file", issue, "--publish", "pr", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 2 || !strings.Contains(out, e.origin) {
		t.Errorf("ship: exit %d:\n%s; want exit 2 naming %s", code, out, e.origin)
	}
	if ids, _ := run.List(e.state); len(ids) != 0 {
		t.Errorf("a refused run left run directories: %v", ids)
	}
}

func TestABranchRunTakesNoIssueNumber(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	code, out := kingpin(t, "ship", "5", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 2 || !strings.Contains(out, "--file") {
		t.Errorf("ship 5: exit %d:\n%s; want exit 2 naming --file", code, out)
	}
	if ids, _ := run.List(e.state); len(ids) != 0 {
		t.Errorf("a refused run left run directories: %v", ids)
	}
}

func TestABranchRunNeedsOriginsHEAD(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	main := sh(t, e.primary, "git", "--git-dir", e.origin, "rev-parse", "main")
	sh(t, e.primary, "git", "--git-dir", e.origin, "update-ref", "--no-deref", "HEAD", main)
	issue := writeLocalIssue(t)
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 1 || !strings.Contains(out, "--base") {
		t.Errorf("ship without HEAD: exit %d:\n%s; want exit 1 naming --base", code, out)
	}
	if ids, _ := run.List(e.state); len(ids) != 0 {
		t.Errorf("a refused run left run directories: %v", ids)
	}
	code, out = kingpin(t, "ship", "--file", issue, "--base", "main", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 0 {
		t.Errorf("ship with --base main: exit %d:\n%s", code, out)
	}
}

func TestABranchRunNeedsMergeTreesWriteTree(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(self, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_REAL_GIT", realGit)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	issue := writeLocalIssue(t)
	code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 1 || !strings.Contains(out, "git version 2.37.0") || !strings.Contains(out, "write-tree") {
		t.Errorf("ship with an old git: exit %d:\n%s; want exit 1 naming the version and write-tree", code, out)
	}
	if ids, _ := run.List(e.state); len(ids) != 0 {
		t.Errorf("a refused run left run directories: %v", ids)
	}
}

func TestReviewIsRefusedWithoutGitHub(t *testing.T) {
	e := newEnv(t)
	branchOrigin(t, e)
	_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
	code, out := kingpin(t, "review", "1", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 1 || !strings.Contains(out, "origin ("+e.origin+") is not on GitHub") {
		t.Errorf("review: exit %d:\n%s; want exit 1 saying origin is not on GitHub", code, out)
	}
	if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
		b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		t.Errorf("review on a path origin called gh:\n%s", b)
	}
}

// Review reaches a github.com origin and an ssh alias ssh -G resolves to
// github.com, without an "is not on GitHub" refusal.
func TestReviewReachesGitHubOrigins(t *testing.T) {
	for _, c := range []struct {
		name   string
		alias  bool
		origin string
	}{
		{"github.com", false, "https://github.com/o/r.git"},
		{"ssh alias", true, "git@github-work:o/r.git"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
			sh(t, e.primary, "git", "config", "remote.origin.url", c.origin)
			if c.alias {
				sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", c.origin)
				if err := os.WriteFile(filepath.Join(e.fakes, "ssh-hosts"), []byte("github-work github.com\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			code, out := kingpin(t, "review", "1", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
			if code != 1 || strings.Contains(out, "is not on GitHub") || !strings.Contains(out, "no pull requests found") {
				t.Errorf("review: exit %d:\n%s; want exit 1 from the missing PR, with no \"is not on GitHub\"", code, out)
			}
		})
	}
}

// unaskedHost names the host of the first form of origin that has one,
// whichever form that is, and nothing while gh is on PATH to ask.
func TestUnaskedHost(t *testing.T) {
	ctx := context.Background()
	t.Run("no gh", func(t *testing.T) {
		t.Setenv("PATH", noGHPath(t))
		for _, c := range []struct{ configured, effective, want string }{
			{"https://ghe.example/o/r.git", "/srv/r.git", "ghe.example"},
			{"/srv/r.git", "https://ghe.example/o/r.git", "ghe.example"},
			{"/srv/r.git", "/srv/r.git", ""},
		} {
			if got := unaskedHost(ctx, c.configured, c.effective); got != c.want {
				t.Errorf("unaskedHost(%q, %q) = %q, want %q", c.configured, c.effective, got, c.want)
			}
		}
	})
	t.Run("gh on PATH", func(t *testing.T) {
		newEnv(t)
		if got := unaskedHost(ctx, "https://ghe.example/o/r.git", ""); got != "" {
			t.Errorf("unaskedHost with gh on PATH = %q, want none", got)
		}
	})
	t.Run("ssh alias without gh", func(t *testing.T) {
		dir := noGHPath(t)
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(self, filepath.Join(dir, "ssh")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		state := t.TempDir()
		t.Setenv("FAKE_STATE", state)
		if err := os.WriteFile(filepath.Join(state, "ssh-hosts"), []byte("work-alias ghe.example\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := unaskedHost(ctx, "git@work-alias:o/r.git", ""); got != "ghe.example" {
			t.Errorf("unaskedHost alias = %q, want ghe.example", got)
		}
	})
}

// Without gh on PATH, review says gh was not there to ask about a host it
// cannot check.
func TestReviewWithoutGHNamesUnaskedHost(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
	sh(t, e.primary, "git", "config", "remote.origin.url", "https://ghe.example/o/r.git")
	sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", "https://ghe.example/o/r.git")
	t.Setenv("PATH", noGHPath(t))
	code, out := kingpin(t, "review", "42", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	want := "gh auth login --hostname ghe.example"
	if code != 1 || !strings.Contains(out, want) || !strings.Contains(out, "origin has no branch 42, and a run in this repository has no pull requests") || strings.Contains(out, "none to review") {
		t.Errorf("review: exit %d:\n%s; want exit 1 holding %q and no \"none to review\"", code, out, want)
	}
}

// A review refusal names origin's URL with its credentials removed.
func TestReviewRefusalHidesOriginCredentials(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
	sh(t, e.primary, "git", "config", "remote.origin.url", "https://oauth2:glpat-SECRET@gitlab.example.com/acme/x.git")
	sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", "https://oauth2:glpat-SECRET@gitlab.example.com/acme/x.git")
	code, out := kingpin(t, "review", "1", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 1 || !strings.Contains(out, "origin (https://gitlab.example.com/acme/x.git) is not on GitHub") {
		t.Errorf("review: exit %d:\n%s; want exit 1 naming the redacted origin", code, out)
	}
	if strings.Contains(out, "SECRET") {
		t.Errorf("review output holds the origin's credentials:\n%s", out)
	}
}

// The editor's template matches how the run publishes.
func TestIssueTemplateMatchesThePublishWay(t *testing.T) {
	for _, c := range []struct {
		name, publish, want string
	}{
		{"branch", run.PublishBranch, flow.IssueTemplateNoPR},
		{"local", run.PublishLocal, flow.IssueTemplateNoPR},
		{"pr", run.PublishPR, flow.IssueTemplate},
		{"empty", "", flow.IssueTemplate},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := issueTemplate(c.publish); got != c.want {
				t.Errorf("issueTemplate(%q) = %q, want %q", c.publish, got, c.want)
			}
		})
	}
}

// A review that needs gh's answer about origin's host gets ship's error,
// which names --publish and says how to get gh's answer.
func TestReviewNeedsGHsAnswerForAHost(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "config", "remote.origin.url", "ssh://git@example.org/r.git")
	if err := os.WriteFile(filepath.Join(e.fakes, "gh-auth.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.fakes, "gh-auth.exit"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "review", "1", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 1 {
		t.Fatalf("review: exit %d:\n%s; want exit 1", code, out)
	}
	if !strings.Contains(out, "gh auth status --hostname example.org") || !strings.Contains(out, "--publish") || strings.Contains(out, "--hostname https://") {
		t.Errorf("review output =\n%s\nwant it naming gh auth status --hostname example.org and --publish", out)
	}
}

// The gh hint names the host kingpin asked gh about, even when insteadOf
// turns origin's configured URL into a local path with no host.
func TestReviewNamesTheHostGHWasAskedAbout(t *testing.T) {
	e := newEnv(t)
	sh(t, e.primary, "git", "config", "--unset", "url."+e.origin+".insteadOf")
	sh(t, e.primary, "git", "config", "url."+e.origin+".insteadOf", "https://ghe.example/x.git")
	sh(t, e.primary, "git", "config", "remote.origin.url", "https://ghe.example/x.git")
	if err := os.WriteFile(filepath.Join(e.fakes, "gh-auth.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.fakes, "gh-auth.exit"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := kingpin(t, "review", "1", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
	if code != 1 {
		t.Fatalf("review: exit %d:\n%s; want exit 1", code, out)
	}
	if !strings.Contains(out, "gh auth status --hostname ghe.example") || !strings.Contains(out, "--publish") || strings.Contains(out, "--hostname https://") {
		t.Errorf("review output =\n%s\nwant it naming gh auth status --hostname ghe.example and --publish, and no --hostname https://", out)
	}
}

// ghHostErr unwraps to gh's error, and errors.As finds it with its host.
func TestGHHostErrUnwraps(t *testing.T) {
	inner := errors.New("gh failed")
	err := fmt.Errorf("wrapped: %w", ghHostErr{host: "ghe.example", err: inner})
	if !errors.Is(err, inner) {
		t.Error("errors.Is(err, inner) = false, want true")
	}
	var h ghHostErr
	if !errors.As(err, &h) {
		t.Fatal("errors.As(err, &h) = false, want a ghHostErr")
	}
	if h.host != "ghe.example" {
		t.Errorf("ghHostErr.host = %q, want %q", h.host, "ghe.example")
	}
}

func TestResumeKeepsTheRecordedWay(t *testing.T) {
	t.Run("branch", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		issue := writeLocalIssue(t)
		if code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet"); code != 0 {
			t.Fatalf("ship: exit %d:\n%s", code, out)
		}
		dir, st := onlyRun(t)
		st.Status, st.Step, st.Ended, st.Ready = run.Stopped, flow.StepReview, time.Time{}, false
		if err := dir.Save(st); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
		code, out := kingpin(t, "resume", "--run", st.Code)
		if code != 0 {
			t.Errorf("resume: exit %d:\n%s", code, out)
		}
		if st, err := dir.Load(); err != nil || st.Status != run.Ended || !st.Ready {
			t.Errorf("resumed run = %s, ready %v, %v", st.Status, st.Ready, err)
		}
		if _, err := os.Stat(filepath.Join(e.fakes, "gh.log")); !os.IsNotExist(err) {
			b, _ := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
			t.Errorf("resuming a branch run called gh:\n%s", b)
		}
	})

	t.Run("pr with no publish key", func(t *testing.T) {
		e := newEnv(t)
		dir, st := shipToReady(t)
		st.Status, st.Step, st.Ended, st.Ready = run.Stopped, flow.StepReview, time.Time{}, false
		if err := dir.Save(st); err != nil {
			t.Fatal(err)
		}
		path := dir.File("run.json")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		delete(m, "publish")
		b, err = json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(e.fakes, "gh.log"))
		code, out := kingpin(t, "resume", "--run", st.Code)
		if code != 0 {
			t.Errorf("resume: exit %d:\n%s", code, out)
		}
		if st, err := dir.Load(); err != nil || st.Status != run.Ended || !st.Ready {
			t.Errorf("resumed run = %s, ready %v, %v", st.Status, st.Ready, err)
		}
		log, err := os.ReadFile(filepath.Join(e.fakes, "gh.log"))
		if err != nil || !strings.Contains(string(log), "pr checks") {
			t.Errorf("gh.log = %v, %v; want a pr checks call", string(log), err)
		}
	})
}

func TestTheBannerSaysHowTheRunPublishes(t *testing.T) {
	t.Run("branch", func(t *testing.T) {
		e := newEnv(t)
		branchOrigin(t, e)
		issue := writeLocalIssue(t)
		code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
		if code != 0 {
			t.Fatalf("ship: exit %d:\n%s", code, out)
		}
		if want := "publishes the branch to origin, with no pull request: origin (" + e.origin + ") is not on GitHub\n"; !strings.Contains(out, want) {
			t.Errorf("the banner lacks %q:\n%s", want, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "  worktree ") && strings.Contains(line, "(local)") {
				t.Errorf("a branch run's worktree line says local: %q", line)
			}
		}
	})
	t.Run("local", func(t *testing.T) {
		st := &run.State{
			ID: "r-1", Kind: run.KindShip, Issue: &run.Issue{Title: "Do X", Local: true},
			Worktree: "/work/r-x", Branch: "kingpin/x",
			Publish: run.PublishLocal, PublishWhy: "this repository has no remote",
			Bindings: profile.Bindings{Lead: profile.Binding{Name: "opus"}, Reviewer: profile.Binding{Name: "opus"}},
			Prompts:  "default",
		}
		out := banner(st)
		if want := "  keeps the branch in this repository, with no remote: this repository has no remote\n"; !strings.Contains(out, want) {
			t.Errorf("the banner lacks %q:\n%s", want, out)
		}
		if want := ", branch kingpin/x (local)\n"; !strings.Contains(out, want) {
			t.Errorf("the banner lacks %q:\n%s", want, out)
		}
		if strings.Contains(out, "origin") || strings.Contains(out, "pull request") {
			t.Errorf("a local run's banner names origin or a pull request:\n%s", out)
		}
	})
	t.Run("branch review", func(t *testing.T) {
		st := &run.State{
			ID: "r-1", Kind: run.KindReview, Title: "Make login work",
			Worktree: "/work/r-x", Branch: "kingpin/x",
			Publish: run.PublishLocal, PublishWhy: "this repository has no remote",
			Bindings: profile.Bindings{Lead: profile.Binding{Name: "opus"}, Reviewer: profile.Binding{Name: "opus"}},
			Prompts:  "default",
		}
		out := banner(st)
		line, _, _ := strings.Cut(out, "\n")
		if want := "run r-1: Make login work"; line != want {
			t.Errorf("the branch review banner's first line = %q, want %q:\n%s", line, want, out)
		}
	})
	t.Run("pr", func(t *testing.T) {
		newEnv(t)
		issue := writeLocalIssue(t)
		code, out := kingpin(t, "ship", "--file", issue, "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s")
		if code != 0 {
			t.Fatalf("ship: exit %d:\n%s", code, out)
		}
		if want := "opens a pull request on GitHub: origin (https://github.com/o/r.git) is on GitHub\n"; !strings.Contains(out, want) {
			t.Errorf("the banner lacks %q:\n%s", want, out)
		}
		_, st := onlyRun(t)
		if st.Publish != run.PublishPR || st.Origin != "https://github.com/o/r.git" {
			t.Errorf("run.json publish = %q, origin = %q", st.Publish, st.Origin)
		}
	})
	t.Run("pr flag", func(t *testing.T) {
		newEnv(t)
		issue := writeLocalIssue(t)
		code, out := kingpin(t, "ship", "--file", issue, "--publish", "pr", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet", "--checks-settle", "5s")
		if code != 0 {
			t.Fatalf("ship: exit %d:\n%s", code, out)
		}
		if want := "opens a pull request on GitHub: --publish pr chose it\n"; !strings.Contains(out, want) {
			t.Errorf("the banner lacks %q:\n%s", want, out)
		}
		_, st := onlyRun(t)
		if st.Publish != run.PublishPR || st.PublishWhy != "--publish pr chose it" {
			t.Errorf("run.json publish = %q, why = %q", st.Publish, st.PublishWhy)
		}
	})
}
