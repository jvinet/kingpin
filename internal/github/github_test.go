package github

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGH puts a gh on PATH that answers from a shell case statement, and logs
// its arguments.
func fakeGH(t *testing.T, cases string) (log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$*\" in\n" + cases + "\n*) echo \"unexpected: $*\" >&2; exit 2;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestChecks(t *testing.T) {
	fakeGH(t, `"pr checks 5 --repo o/r --json name,bucket,link")
  echo '[{"name":"ci","bucket":"pending","link":"https://ci/1"},{"name":"lint","bucket":"fail","link":"https://ci/2"}]'
  exit 8;;
"pr checks 6 --repo o/r --json name,bucket,link")
  echo "no checks reported on the 'x' branch" >&2
  exit 1;;
"pr checks 7 --repo o/r --json name,bucket,link")
  echo "HTTP 502" >&2
  exit 1;;`)
	c := &Client{Slug: "o/r"}
	ctx := context.Background()
	checks, err := c.Checks(ctx, 5)
	if err != nil || len(checks) != 2 || !checks[0].Pending() || !checks[1].Failed() {
		t.Fatalf("exit 8 with JSON: %+v, %v", checks, err)
	}
	if checks, err := c.Checks(ctx, 6); err != nil || len(checks) != 0 {
		t.Fatalf("no checks: %+v, %v", checks, err)
	}
	if _, err := c.Checks(ctx, 7); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("a failure was not an error: %v", err)
	}
}

func TestCreatePRReadsTheNumberFromItsURL(t *testing.T) {
	log := fakeGH(t, `"pr create --repo o/r --base main --head kingpin/1-x --title feat: x --body-file "*)
  echo "https://github.com/o/r/pull/12";;
"pr view 12 --repo o/r --json "*)
  echo '{"number":12,"url":"https://github.com/o/r/pull/12","headRefName":"kingpin/1-x","closingIssuesReferences":[{"number":1,"url":"u"}]}';;`)
	pr, err := (&Client{Slug: "o/r"}).CreatePR(context.Background(), "main", "kingpin/1-x", "feat: x", "Closes u")
	if err != nil || pr.Number != 12 || len(pr.Closing) != 1 {
		t.Fatalf("%+v, %v", pr, err)
	}
	b, _ := os.ReadFile(log)
	if strings.Count(string(b), "\n") != 2 {
		t.Errorf("calls:\n%s", b)
	}
}

func TestFilesPaginates(t *testing.T) {
	fakeGH(t, `"api repos/o/r/pulls/5/files?per_page=100 --paginate --slurp")
  echo '[[{"filename":"a.go","additions":3,"deletions":1}],[{"filename":"b.go","additions":0,"deletions":2}]]';;`)
	files, err := (&Client{Slug: "o/r"}).Files(context.Background(), 5)
	if err != nil || len(files) != 2 || files[1].Path != "b.go" || files[0].Additions != 3 {
		t.Fatalf("%+v, %v", files, err)
	}
}

func TestOpenPRForIgnoresForks(t *testing.T) {
	fakeGH(t, `"pr list --repo o/r --head b --state open --json "*)
  echo '[{"number":3,"headRefName":"b","isCrossRepository":true},{"number":4,"headRefName":"b","isCrossRepository":false}]';;`)
	pr, err := (&Client{Slug: "o/r"}).OpenPRFor(context.Background(), "b")
	if err != nil || pr == nil || pr.Number != 4 {
		t.Fatalf("%+v, %v", pr, err)
	}
}

func TestParseIssueRef(t *testing.T) {
	for in, want := range map[string]int{"12": 12, "#12": 12, "https://github.com/o/r/issues/12": 12, "https://github.com/O/R/issues/12/": 12} {
		if got, err := ParseIssueRef(in, "o/r"); err != nil || got != want {
			t.Errorf("ParseIssueRef(%q) = %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"https://github.com/x/y/issues/12", "twelve", "0"} {
		if _, err := ParseIssueRef(in, "o/r"); err == nil {
			t.Errorf("ParseIssueRef(%q) accepted", in)
		}
	}
}

// The merge method is GitHub's default for the person when the repository
// allows it, and otherwise the first it allows of squash, merge and rebase.
func TestMergeMethod(t *testing.T) {
	const call = `"repo view o/r --json viewerDefaultMergeMethod,squashMergeAllowed,mergeCommitAllowed,rebaseMergeAllowed")`
	for _, c := range []struct {
		repo, want, err string
	}{
		{repo: `{"viewerDefaultMergeMethod":"SQUASH","squashMergeAllowed":true}`, want: "squash"},
		{repo: `{"viewerDefaultMergeMethod":"REBASE","squashMergeAllowed":true,"mergeCommitAllowed":true,"rebaseMergeAllowed":true}`, want: "rebase"},
		{repo: `{"viewerDefaultMergeMethod":"MERGE","squashMergeAllowed":false,"mergeCommitAllowed":false,"rebaseMergeAllowed":true}`, want: "rebase"},
		{repo: `{"viewerDefaultMergeMethod":"SQUASH"}`, err: "o/r allows no merge method"},
	} {
		fakeGH(t, call+"\n  echo '"+c.repo+"';;")
		got, err := (&Client{Slug: "o/r"}).MergeMethod(context.Background())
		if got != c.want || (c.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%s: %q, %v; want %q, %q", c.repo, got, err, c.want, c.err)
		}
	}
}

// Merge merges only at the commit it is given, deletes the branch only
// when asked, and never bypasses the base branch's rules.
func TestMergeArgs(t *testing.T) {
	log := fakeGH(t, `"pr merge 5 --repo o/r --squash --match-head-commit abc --delete-branch") ;;
"pr merge 6 --repo o/r --rebase --match-head-commit def") ;;
"pr merge 7 --repo o/r --squash --match-head-commit abc")
  echo "X Pull request o/r#7 is not mergeable: the base branch policy prohibits the merge." >&2
  exit 1;;`)
	c := &Client{Slug: "o/r"}
	ctx := context.Background()
	if err := c.Merge(ctx, 5, MethodSquash, "abc", true); err != nil {
		t.Error(err)
	}
	if err := c.Merge(ctx, 6, MethodRebase, "def", false); err != nil {
		t.Error(err)
	}
	if err := c.Merge(ctx, 7, MethodSquash, "abc", false); err == nil || !strings.Contains(err.Error(), "the base branch policy prohibits the merge") {
		t.Errorf("a refused merge: %v", err)
	}
	if b, _ := os.ReadFile(log); strings.Contains(string(b), "--admin") || strings.Contains(string(b), "--auto") {
		t.Errorf("calls:\n%s", b)
	}
}
