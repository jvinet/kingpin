package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
)

// LocalIssue is an issue a person writes for a run, never filed: its first
// line is the title and the rest is the body, as on GitHub.
type LocalIssue struct {
	Title string
	Body  string
}

// Scissors ends what a person writes in the editor: everything from this line
// down is dropped, as in `git commit --cleanup=scissors`. A '#' cannot mark a
// comment, because an issue is Markdown.
const Scissors = "# ------------------------ >8 ------------------------"

// ParseLocalIssue reads a local issue. stripScissors drops the editor
// template's instructions.
func ParseLocalIssue(text string, stripScissors bool) (LocalIssue, error) {
	if stripScissors {
		if i := strings.Index(text, Scissors); i >= 0 {
			text = text[:i]
		}
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return LocalIssue{}, errors.New("the issue is empty")
	}
	title, body, _ := strings.Cut(text, "\n")
	title = strings.TrimSpace(strings.TrimLeft(title, "#"))
	if title == "" {
		return LocalIssue{}, errors.New("the issue's first line, its title, is empty")
	}
	return LocalIssue{Title: title, Body: strings.TrimSpace(body)}, nil
}

// IssueTemplate is what `kingpin ship` opens in $EDITOR for a local issue.
const IssueTemplate = "\n\n" + Scissors + `
# Write the issue above the line: the first line is its title, the rest its
# body, in Markdown. Everything from the line down is dropped. An empty issue
# cancels the run.
#
# The lead reads it in Clarify and asks about what it leaves open, and kingpin
# quotes it word for word in the pull request's description, where the
# reviewer checks the work against it.
`

// IssueTemplateNoPR is what `kingpin ship` opens in $EDITOR for a run with no
// pull request: the same, with the run's description in place of a PR's.
const IssueTemplateNoPR = "\n\n" + Scissors + `
# Write the issue above the line: the first line is its title, the rest its
# body, in Markdown. Everything from the line down is dropped. An empty issue
# cancels the run.
#
# The lead reads it in Clarify and asks about what it leaves open, and kingpin
# quotes it word for word in the run's description, where the reviewer checks
# the work against it.
`

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify makes a branch-safe description of at most limit bytes, cut at a word
// boundary.
func Slugify(s string, limit int) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	if i := strings.LastIndexByte(s, '-'); i > limit/2 {
		s = s[:i]
	}
	return strings.Trim(s, "-")
}

// RunID names a run: the repository, what it works on, and when it started.
func RunID(repo, desc string, now time.Time) string {
	return fmt.Sprintf("%s-%s-%s", repo, desc, now.Format("20060102-150405"))
}

// BranchCommits is what a branch is for when no file says it: its commits
// past the base, oldest first, each with its subject and body, as the
// description of a review run of the branch.
func BranchCommits(branch string, msgs []git.Message) string {
	if len(msgs) == 0 {
		return branch + " has no commits of its own but merges."
	}
	blocks := []string{fmt.Sprintf("The commits on %s, oldest first:", branch)}
	for _, m := range msgs {
		sha := m.SHA
		if len(sha) > 10 {
			sha = sha[:10]
		}
		block := fmt.Sprintf("### %s %s", sha, m.Subject)
		if body := strings.TrimSpace(m.Body); body != "" {
			block += "\n\n" + body
		}
		blocks = append(blocks, block)
	}
	return strings.Join(blocks, "\n\n")
}

// ShipInput is what `kingpin ship` starts a run from.
type ShipInput struct {
	Root       string // where run directories live: run.Root()
	Primary    string // the primary checkout
	Slug       string
	Publish    string
	PublishWhy string
	Origin     string
	Base       string
	BaseWhy    string
	Issue      *github.Issue // nil for a local issue
	Local      *LocalIssue
	Bindings   profile.Bindings
	Prompts    string
	Limits     profile.Limits
	Unattended bool
	Branch     string // "" for kingpin/<desc>
	Worktree   string // "" for ../<repo>-<desc>
	Harnesses  map[string]string
	Now        time.Time
}

// CreateShip writes a new ship run's directory. The loop's setup step makes
// its worktree.
func CreateShip(ctx context.Context, in ShipInput) (*run.Dir, error) {
	repo := filepath.Base(in.Primary)
	var desc, md string
	var issue *run.Issue
	switch {
	case in.Issue != nil:
		desc = fmt.Sprintf("%d-%s", in.Issue.Number, Slugify(in.Issue.Title, 40))
		issue = &run.Issue{Number: in.Issue.Number, URL: in.Issue.URL, Title: in.Issue.Title}
		md = fmt.Sprintf("# %s\n\n%s\n\n%s\n", in.Issue.Title, in.Issue.URL, strings.TrimSpace(in.Issue.Body))
	case in.Local != nil:
		desc = Slugify(in.Local.Title, 40)
		issue = &run.Issue{Title: in.Local.Title, Local: true}
		md = fmt.Sprintf("# %s\n\n%s\n", in.Local.Title, in.Local.Body)
	default:
		return nil, errors.New("no issue to work on")
	}
	if desc == "" || strings.HasSuffix(desc, "-") {
		desc = strings.TrimSuffix(desc, "-") + "-issue"
	}
	branch, worktree, err := freeNames(ctx, in.Primary, "kingpin/"+desc, filepath.Join(filepath.Dir(in.Primary), repo+"-"+desc), in.Branch, in.Worktree)
	if err != nil {
		return nil, err
	}
	st := &run.State{
		ID: RunID(repo, desc, in.Now), Kind: run.KindShip, Created: in.Now,
		Repo: in.Primary, Slug: in.Slug, Base: in.Base, BaseWhy: in.BaseWhy, Issue: issue,
		Publish: in.Publish, PublishWhy: in.PublishWhy, Origin: in.Origin,
		Worktree: worktree, Branch: branch, Bindings: in.Bindings, Prompts: in.Prompts,
		Harnesses: in.Harnesses, Limits: in.Limits.WithDefaults(), Unattended: in.Unattended,
		Status: run.Running, Step: StepSetup,
	}
	return create(in.Root, st, md)
}

// BranchReviewInput is what `kingpin review <branch>` starts a run from in a
// repository with no pull requests: a branch on origin (publish branch) or a
// local branch (publish local).
type BranchReviewInput struct {
	Root       string
	Primary    string
	Branch     string // the branch under review
	Head       string // the commit the branch is at as the run is created
	Base       string
	BaseWhy    string
	Publish    string // run.PublishBranch or run.PublishLocal
	PublishWhy string
	Origin     string
	Title      string // what the branch is for: a file's first line, or the branch's name
	Body       string // the rest of that file, or the branch's commits
	Bindings   profile.Bindings
	Prompts    string
	Limits     profile.Limits
	Unattended bool
	Worktree   string // "" for ../<repo>-review-<slug>
	Harnesses  map[string]string
	Now        time.Time
}

// CreateBranchReview writes a new review run's directory for a branch, in a
// run with no pull request.
func CreateBranchReview(ctx context.Context, in BranchReviewInput) (*run.Dir, error) {
	if in.Publish != run.PublishBranch && in.Publish != run.PublishLocal {
		return nil, fmt.Errorf("a review of a branch is a run with no pull request, and publish is %q", in.Publish)
	}
	repo := filepath.Base(in.Primary)
	s := Slugify(in.Branch, 40)
	if s == "" {
		s = "branch"
	}
	desc := "review-" + s
	_, worktree, err := freeNames(ctx, in.Primary, "", filepath.Join(filepath.Dir(in.Primary), repo+"-"+desc), "", in.Worktree)
	if err != nil {
		return nil, err
	}
	st := &run.State{
		ID: RunID(repo, desc, in.Now), Kind: run.KindReview, Created: in.Now,
		Repo: in.Primary, Base: in.Base, BaseWhy: in.BaseWhy,
		Publish: in.Publish, PublishWhy: in.PublishWhy, Origin: in.Origin,
		Worktree: worktree, Branch: in.Branch, Title: in.Title,
		Bindings: in.Bindings, Prompts: in.Prompts, Harnesses: in.Harnesses,
		Limits: in.Limits.WithDefaults(), Unattended: in.Unattended,
		Status: run.Running, Step: StepSetup, Round: 1, Pushed: in.Head,
	}
	md := fmt.Sprintf("# %s\n\n%s\n", in.Title, strings.TrimSpace(in.Body))
	return create(in.Root, st, md)
}

// ReviewInput is what `kingpin review` starts a run from.
type ReviewInput struct {
	Root       string
	Primary    string
	Slug       string
	PR         github.PR
	Bindings   profile.Bindings
	Prompts    string
	Limits     profile.Limits
	Unattended bool
	Worktree   string
	Harnesses  map[string]string
	Now        time.Time
}

// CreateReview writes a new review run's directory, for an existing PR.
func CreateReview(ctx context.Context, in ReviewInput) (*run.Dir, error) {
	if in.PR.IsCrossRepository {
		return nil, fmt.Errorf("%s comes from a fork: kingpin pushes fixes to the PR's branch, and cannot push to a fork", in.PR.URL)
	}
	repo := filepath.Base(in.Primary)
	desc := fmt.Sprintf("pr%d", in.PR.Number)
	_, worktree, err := freeNames(ctx, in.Primary, "", filepath.Join(filepath.Dir(in.Primary), repo+"-"+desc), "", in.Worktree)
	if err != nil {
		return nil, err
	}
	st := &run.State{
		ID: RunID(repo, desc, in.Now), Kind: run.KindReview, Created: in.Now,
		Repo: in.Primary, Slug: in.Slug, Base: in.PR.BaseRefName,
		Worktree: worktree, Branch: in.PR.HeadRefName,
		PR:       &run.PR{Number: in.PR.Number, URL: in.PR.URL},
		Publish:  run.PublishPR,
		Bindings: in.Bindings, Prompts: in.Prompts, Harnesses: in.Harnesses,
		Limits: in.Limits.WithDefaults(), Unattended: in.Unattended,
		Status: run.Running, Step: StepSetup, Round: 1, Pushed: in.PR.HeadRefOid,
	}
	md := fmt.Sprintf("# %s\n\n%s\n\n%s\n", in.PR.Title, in.PR.URL, strings.TrimSpace(in.PR.Body))
	return create(in.Root, st, md)
}

func create(root string, st *run.State, issueMD string) (*run.Dir, error) {
	if _, err := profile.LoadPromptSet(st.Prompts); err != nil {
		return nil, err
	}
	code, err := run.NewCode(root)
	if err != nil {
		return nil, fmt.Errorf("choosing the run's code: %w", err)
	}
	st.Code = code
	dir, err := run.Create(root, st.ID)
	if err != nil {
		return nil, err
	}
	if err := dir.WriteFile("issue.md", []byte(issueMD)); err != nil {
		return nil, err
	}
	if err := dir.Save(st); err != nil {
		return nil, err
	}
	return dir, nil
}

// freeNames picks a branch and a worktree path that are not taken. A name
// kingpin chooses gets the next free suffix, -2, -3 and so on; a name given
// explicitly must be free as it is.
func freeNames(ctx context.Context, primary, branch, worktree, wantBranch, wantWorktree string) (string, string, error) {
	repo := git.Repo{Dir: primary}
	taken := func(b, w string) bool {
		_, err := os.Stat(w)
		return err == nil || (b != "" && repo.BranchExists(ctx, b))
	}
	if wantBranch != "" || wantWorktree != "" {
		b, w := branch, worktree
		if wantBranch != "" {
			b = wantBranch
		}
		if wantWorktree != "" {
			w, _ = filepath.Abs(wantWorktree)
		}
		if _, err := os.Stat(w); err == nil {
			return "", "", fmt.Errorf("%s already exists", w)
		}
		if b != "" && repo.BranchExists(ctx, b) && wantBranch != "" {
			return "", "", fmt.Errorf("the branch %s already exists", b)
		}
		if wantBranch == "" && b != "" {
			for i := 2; repo.BranchExists(ctx, b); i++ {
				if i > 99 {
					return "", "", fmt.Errorf("no free name for %s", branch)
				}
				b = fmt.Sprintf("%s-%d", branch, i)
			}
		}
		return b, w, nil
	}
	b, w := branch, worktree
	for i := 2; taken(b, w); i++ {
		if i > 99 {
			return "", "", fmt.Errorf("no free name for %s", worktree)
		}
		if branch != "" {
			b = fmt.Sprintf("%s-%d", branch, i)
		}
		w = fmt.Sprintf("%s-%d", worktree, i)
	}
	return b, w, nil
}

// MakeWorktree creates the run's worktree as a sibling of the primary
// checkout, or checks the one an earlier loop made, and returns its HEAD. A
// ship run's branch starts at origin's base branch, or at the local base branch
// for a local run, with no fetch. A review run's worktree is on the PR's
// branch, or on the branch under review in a run with no PR: in a branch run, a
// local branch of that name made from origin's branch, or checked against it
// when one exists; in a local run, the local branch. Git allows either branch
// in one worktree only.
func MakeWorktree(ctx context.Context, st *run.State) (string, error) {
	return makeWorktree(ctx, st, st.Kind == run.KindReview)
}

// RestoreWorktree makes the worktree of a run reopened after a ready verdict
// again, at the run's path, and returns its HEAD. The run's end removed it,
// and with a ship run's worktree, its local branch; origin's branch is the
// PR's, so the worktree is made on it as a review run's is, whatever the
// run's kind. A local run's worktree is made again on its local branch, with
// no fetch. A worktree that the end kept is checked, not made.
func RestoreWorktree(ctx context.Context, st *run.State) (string, error) {
	return makeWorktree(ctx, st, true)
}

// makeWorktree makes the run's worktree: on origin's copy of the run's
// branch, or, for a local run, on its local branch with no fetch, or, for a
// ship run's first setup, on a new branch from origin's base, or from the
// local base branch for a local run, with no fetch.
func makeWorktree(ctx context.Context, st *run.State, onOrigin bool) (string, error) {
	primary, wt := git.Repo{Dir: st.Repo}, git.Repo{Dir: st.Worktree}
	if _, err := os.Stat(st.Worktree); err == nil {
		b, err := wt.Branch(ctx)
		if err != nil {
			return "", err
		}
		if b != st.Branch {
			return "", fmt.Errorf("%s exists and is on branch %q, not %s", st.Worktree, b, st.Branch)
		}
		return wt.Head(ctx)
	}
	if dir, err := primary.CheckedOut(ctx, st.Branch); err != nil {
		return "", err
	} else if dir != "" {
		return "", fmt.Errorf("the branch %s is checked out in %s, and git allows a branch in one worktree only", st.Branch, dir)
	}
	var err error
	switch {
	case onOrigin:
		if st.Local() {
			if primary.BranchExists(ctx, st.Branch) {
				err = primary.AddWorktreeOn(ctx, st.Worktree, st.Branch)
			} else {
				return "", fmt.Errorf("the branch %s is gone: the worktree is made again on it", st.Branch)
			}
		} else {
			if err := primary.Fetch(ctx, st.Branch); err != nil {
				return "", err
			}
			remote := "origin/" + st.Branch
			if primary.BranchExists(ctx, st.Branch) {
				local, _ := primary.Resolve(ctx, "refs/heads/"+st.Branch)
				theirs, _ := primary.Resolve(ctx, remote)
				if local != theirs {
					return "", fmt.Errorf("the local branch %s is at %s and origin's is at %s: reconcile them first", st.Branch, short(local), short(theirs))
				}
				err = primary.AddWorktreeOn(ctx, st.Worktree, st.Branch)
			} else {
				err = primary.AddWorktree(ctx, st.Worktree, st.Branch, remote)
			}
		}
	default:
		if st.Local() {
			if primary.BranchExists(ctx, st.Branch) {
				err = primary.AddWorktreeOn(ctx, st.Worktree, st.Branch)
			} else {
				err = primary.AddWorktree(ctx, st.Worktree, st.Branch, "refs/heads/"+st.Base)
			}
		} else {
			if err := primary.Fetch(ctx, st.Base); err != nil {
				return "", err
			}
			if primary.BranchExists(ctx, st.Branch) {
				err = primary.AddWorktreeOn(ctx, st.Worktree, st.Branch)
			} else {
				err = primary.AddWorktree(ctx, st.Worktree, st.Branch, "origin/"+st.Base)
			}
		}
	}
	if err != nil {
		return "", err
	}
	return wt.Head(ctx)
}

// HarnessVersions asks each bound harness for its version, and warns about a
// version whose stream is not recorded as a fixture: its format has not been
// checked against kingpin's parser.
func HarnessVersions(ctx context.Context, b profile.Bindings) (map[string]string, []string) {
	out := map[string]string{}
	var warnings []string
	for _, role := range []string{profile.Lead, profile.Sidekick, profile.Reviewer} {
		bb := b.Of(role)
		if bb == nil {
			continue
		}
		h := bb.Profile.Harness
		if _, ok := out[h]; ok {
			continue
		}
		v, err := harness.Version(ctx, h)
		if err != nil {
			out[h] = "unknown"
			warnings = append(warnings, err.Error())
			continue
		}
		out[h] = v
		if !harness.Recorded(h, v) {
			warnings = append(warnings, fmt.Sprintf("%s %s has no recorded stream (recorded: %s): its stream format has not been checked against kingpin's parser",
				h, v, strings.Join(harness.RecordedVersions[h], ", ")))
		}
	}
	return out, warnings
}

// Defaults returns the dependencies for a real run.
func Defaults(gh GitHub) Deps {
	return Deps{
		GitHub: gh,
		Git:    func(dir string) Git { return git.Repo{Dir: dir} },
		RemoveWorktree: func(ctx context.Context, primary, path string) error {
			return git.Repo{Dir: primary}.RemoveWorktree(ctx, path)
		},
		DeleteBranch: func(ctx context.Context, primary, branch, at string) error {
			return git.Repo{Dir: primary}.DeleteBranch(ctx, branch, at)
		},
	}
}
