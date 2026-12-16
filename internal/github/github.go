// Package github is the GitHub side of a run, through the gh CLI: the issue,
// the PR, its changed files, comments, checks, reviews and review threads, and
// its merge. Every call names the repository, so none depends on the directory
// it runs in.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jvinet/kingpin/internal/review"
)

// Issue is a GitHub issue.
type Issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"url"`
	State  string `json:"state"`
}

// PR is a pull request.
type PR struct {
	Number            int        `json:"number"`
	URL               string     `json:"url"`
	Title             string     `json:"title"`
	Body              string     `json:"body"`
	State             string     `json:"state"`
	HeadRefName       string     `json:"headRefName"`
	HeadRefOid        string     `json:"headRefOid"`
	BaseRefName       string     `json:"baseRefName"`
	BaseRefOid        string     `json:"baseRefOid"`
	IsCrossRepository bool       `json:"isCrossRepository"`
	ChangedFiles      int        `json:"changedFiles"`
	Closing           []IssueRef `json:"closingIssuesReferences"`
	// MergeCommit is the commit a merge made on the base branch, once the
	// PR is merged.
	MergeCommit *Commit `json:"mergeCommit"`
	// Mergeable is whether the PR merges cleanly into its base branch:
	// MERGEABLE, CONFLICTING, or UNKNOWN while GitHub works it out after a
	// push to either branch.
	Mergeable string `json:"mergeable"`
}

// GitHub's answers in a PR's mergeable field.
const (
	Mergeable   = "MERGEABLE"
	Conflicting = "CONFLICTING"
	Unknown     = "UNKNOWN"
)

// Commit is a commit, as GitHub names it.
type Commit struct {
	Oid string `json:"oid"`
}

// IssueRef is an issue a PR closes.
type IssueRef struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// Comment is an issue or PR comment.
type Comment struct {
	ID   int64  `json:"id"`
	URL  string `json:"html_url"`
	Body string `json:"body"`
}

// Client calls gh for one repository.
type Client struct {
	Slug          string // owner/name
	DefaultBranch string
}

// Error is a gh command that failed.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	return fmt.Sprintf("gh %s: %v: %s", strings.Join(e.Args, " "), e.Err, strings.TrimSpace(e.Stderr))
}

func (e *Error) Unwrap() error { return e.Err }

func gh(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		return out.Bytes(), &Error{Args: args, Stderr: errb.String(), Err: err}
	}
	return out.Bytes(), nil
}

// New finds the GitHub repository of the checkout in dir.
func New(ctx context.Context, dir string) (*Client, error) {
	out, err := gh(ctx, dir, "repo", "view", "--json", "nameWithOwner,defaultBranchRef")
	if err != nil {
		return nil, err
	}
	var v struct {
		NameWithOwner    string `json:"nameWithOwner"`
		DefaultBranchRef struct {
			Name string `json:"name"`
		} `json:"defaultBranchRef"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("gh repo view: %w", err)
	}
	return &Client{Slug: v.NameWithOwner, DefaultBranch: v.DefaultBranchRef.Name}, nil
}

func (c *Client) json(ctx context.Context, v any, args ...string) error {
	out, err := gh(ctx, "", args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("gh %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// Issue reads an issue.
func (c *Client) Issue(ctx context.Context, n int) (Issue, error) {
	var is Issue
	err := c.json(ctx, &is, "issue", "view", strconv.Itoa(n), "--repo", c.Slug, "--json", "number,title,body,url,state")
	return is, err
}

const prFields = "number,url,title,body,state,headRefName,headRefOid,baseRefName,baseRefOid,isCrossRepository,changedFiles,closingIssuesReferences,mergeCommit,mergeable"

// PR reads a pull request.
func (c *Client) PR(ctx context.Context, n int) (PR, error) {
	var pr PR
	err := c.json(ctx, &pr, "pr", "view", strconv.Itoa(n), "--repo", c.Slug, "--json", prFields)
	return pr, err
}

// OpenPRFor returns the open PR whose head is branch, if there is one.
func (c *Client) OpenPRFor(ctx context.Context, branch string) (*PR, error) {
	var prs []PR
	if err := c.json(ctx, &prs, "pr", "list", "--repo", c.Slug, "--head", branch, "--state", "open", "--json", prFields); err != nil {
		return nil, err
	}
	for i := range prs {
		if prs[i].HeadRefName == branch && !prs[i].IsCrossRepository {
			return &prs[i], nil
		}
	}
	return nil, nil
}

var prURL = regexp.MustCompile(`/pull/(\d+)\s*$`)

// CreatePR opens a pull request and returns it.
func (c *Client) CreatePR(ctx context.Context, base, head, title, body string) (PR, error) {
	f, err := writeTemp(body)
	if err != nil {
		return PR{}, err
	}
	defer os.Remove(f)
	out, err := gh(ctx, "", "pr", "create", "--repo", c.Slug, "--base", base, "--head", head, "--title", title, "--body-file", f)
	if err != nil {
		return PR{}, err
	}
	m := prURL.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return PR{}, fmt.Errorf("gh pr create printed no PR URL: %q", out)
	}
	n, _ := strconv.Atoi(m[1])
	return c.PR(ctx, n)
}

// EditBody replaces a PR's body.
func (c *Client) EditBody(ctx context.Context, n int, body string) error {
	f, err := writeTemp(body)
	if err != nil {
		return err
	}
	defer os.Remove(f)
	_, err = gh(ctx, "", "pr", "edit", strconv.Itoa(n), "--repo", c.Slug, "--body-file", f)
	return err
}

func (c *Client) paginated(ctx context.Context, path string) ([]json.RawMessage, error) {
	var pages [][]json.RawMessage
	if err := c.json(ctx, &pages, "api", path, "--paginate", "--slurp"); err != nil {
		return nil, err
	}
	var out []json.RawMessage
	for _, p := range pages {
		out = append(out, p...)
	}
	return out, nil
}

// Merge methods, as gh pr merge takes them.
const (
	MethodSquash = "squash"
	MethodMerge  = "merge"
	MethodRebase = "rebase"
)

// MergeMethod is how the person running kingpin merges a PR in the
// repository: GitHub's default for them, the method its merge button offers
// first, when the repository allows it, and otherwise the first that it
// allows of squash, merge and rebase.
func (c *Client) MergeMethod(ctx context.Context) (string, error) {
	var v struct {
		Default string `json:"viewerDefaultMergeMethod"`
		Squash  bool   `json:"squashMergeAllowed"`
		Merge   bool   `json:"mergeCommitAllowed"`
		Rebase  bool   `json:"rebaseMergeAllowed"`
	}
	if err := c.json(ctx, &v, "repo", "view", c.Slug, "--json", "viewerDefaultMergeMethod,squashMergeAllowed,mergeCommitAllowed,rebaseMergeAllowed"); err != nil {
		return "", err
	}
	allowed := map[string]bool{MethodSquash: v.Squash, MethodMerge: v.Merge, MethodRebase: v.Rebase}
	if d := strings.ToLower(v.Default); allowed[d] {
		return d, nil
	}
	for _, m := range []string{MethodSquash, MethodMerge, MethodRebase} {
		if allowed[m] {
			return m, nil
		}
	}
	return "", fmt.Errorf("%s allows no merge method: neither squash, nor a merge commit, nor rebase", c.Slug)
}

// Merge merges a PR by method, only while its head is still head: GitHub
// refuses the merge if anyone pushed since. deleteBranch also deletes the
// PR's branch on GitHub; with --repo, gh touches no local branch. It never
// bypasses the base branch's rules, and never waits for them: GitHub's
// refusal is the error.
func (c *Client) Merge(ctx context.Context, n int, method, head string, deleteBranch bool) error {
	args := []string{"pr", "merge", strconv.Itoa(n), "--repo", c.Slug, "--" + method, "--match-head-commit", head}
	if deleteBranch {
		args = append(args, "--delete-branch")
	}
	_, err := gh(ctx, "", args...)
	return err
}

// Files lists every file a PR changes. `gh pr view --json files` stops at 100
// (ship_issue.py measured 381 changed and 100 returned), so the REST list is
// paginated instead.
func (c *Client) Files(ctx context.Context, n int) ([]review.File, error) {
	raw, err := c.paginated(ctx, fmt.Sprintf("repos/%s/pulls/%d/files?per_page=100", c.Slug, n))
	if err != nil {
		return nil, err
	}
	var files []review.File
	for _, r := range raw {
		var f struct {
			Filename  string `json:"filename"`
			Additions int    `json:"additions"`
			Deletions int    `json:"deletions"`
		}
		if err := json.Unmarshal(r, &f); err != nil {
			return nil, err
		}
		files = append(files, review.File{Path: f.Filename, Additions: f.Additions, Deletions: f.Deletions})
	}
	return files, nil
}

// Comments lists a PR's comments, oldest first.
func (c *Client) Comments(ctx context.Context, n int) ([]Comment, error) {
	raw, err := c.paginated(ctx, fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", c.Slug, n))
	if err != nil {
		return nil, err
	}
	var out []Comment
	for _, r := range raw {
		var cm Comment
		if err := json.Unmarshal(r, &cm); err != nil {
			return nil, err
		}
		out = append(out, cm)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Comment posts a comment on a PR.
func (c *Client) Comment(ctx context.Context, n int, body string) (Comment, error) {
	f, err := writeTemp(body)
	if err != nil {
		return Comment{}, err
	}
	defer os.Remove(f)
	var cm Comment
	err = c.json(ctx, &cm, "api", "--method", "POST", fmt.Sprintf("repos/%s/issues/%d/comments", c.Slug, n), "-F", "body=@"+f)
	return cm, err
}

// Checks lists the checks on a PR's head commit. gh exits 8 while checks are
// pending and 1 when one failed, and prints the JSON either way.
func (c *Client) Checks(ctx context.Context, n int) ([]review.CheckRun, error) {
	out, err := gh(ctx, "", "pr", "checks", strconv.Itoa(n), "--repo", c.Slug, "--json", "name,bucket,link")
	var checks []review.CheckRun
	if jerr := json.Unmarshal(out, &checks); jerr == nil {
		return checks, nil
	}
	var ge *Error
	if errors.As(err, &ge) && strings.Contains(ge.Stderr, "no checks reported") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("gh pr checks printed no JSON: %q", out)
}

func writeTemp(body string) (string, error) {
	f, err := os.CreateTemp("", "kingpin-body-*.md")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(body); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// ParseIssueRef reads an issue argument: a number, or an issue URL in slug.
func ParseIssueRef(arg, slug string) (int, error) {
	if n, err := strconv.Atoi(strings.TrimPrefix(arg, "#")); err == nil && n > 0 {
		return n, nil
	}
	m := regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)/(?:issues|pull)/(\d+)/?$`).FindStringSubmatch(arg)
	if m == nil {
		return 0, fmt.Errorf("%q is not an issue number or a GitHub issue URL", arg)
	}
	if !strings.EqualFold(m[1], slug) {
		return 0, fmt.Errorf("%s is in %s, but this checkout is %s", arg, m[1], slug)
	}
	n, _ := strconv.Atoi(m[2])
	return n, nil
}
