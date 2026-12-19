// Package git is the handful of git operations kingpin performs itself: the
// run's worktree and branch, every push, and the checks it makes on what
// agents committed. It also does what a run with no pull request needs: it
// reads origin's URLs and HEAD, lists the changed files, checks whether a
// branch merges, and makes and pushes a merge commit. For a run with no
// remote, it fast-forwards the checkout that has the base branch, asks git
// whether a worktree uses a branch, and moves a branch with update-ref only
// while it is at the commit kingpin read.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jvinet/kingpin/internal/review"
)

// Repo runs git in a directory: the primary checkout, or a worktree.
type Repo struct {
	Dir string
}

// Error is a git command that failed.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	return fmt.Sprintf("git %s: %v: %s", strings.Join(e.Args, " "), e.Err, strings.TrimSpace(e.Stderr))
}

func (e *Error) Unwrap() error { return e.Err }

// Run runs git with args and returns its trimmed stdout.
func (r Repo) Run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.Dir}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	// Never wait on a credential prompt or an editor.
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true")
	if err := cmd.Run(); err != nil {
		return "", &Error{Args: args, Stderr: errb.String(), Err: err}
	}
	return strings.TrimSpace(out.String()), nil
}

// output runs git with args and returns its stdout untrimmed, also when git
// fails; the error is an *Error, as Run's is.
func (r Repo) output(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.Dir}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	// Never wait on a credential prompt or an editor.
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true")
	if err := cmd.Run(); err != nil {
		return out.String(), &Error{Args: args, Stderr: errb.String(), Err: err}
	}
	return out.String(), nil
}

// Primary returns the primary checkout of the repository dir belongs to, even
// when dir is a linked worktree.
func Primary(ctx context.Context, dir string) (string, error) {
	common, err := Repo{Dir: dir}.Run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("%s is not in a git repository: %w", dir, err)
	}
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common), nil
	}
	// A bare repository has no primary checkout to make worktrees beside.
	return "", fmt.Errorf("%s belongs to a bare repository (%s)", dir, common)
}

// Head returns HEAD's commit.
func (r Repo) Head(ctx context.Context) (string, error) {
	return r.Run(ctx, "rev-parse", "HEAD")
}

// Branch returns the checked-out branch, or "" when HEAD is detached.
func (r Repo) Branch(ctx context.Context) (string, error) {
	out, err := r.Run(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) && strings.TrimSpace(ge.Stderr) == "" {
			return "", nil
		}
		return "", err
	}
	return strings.TrimPrefix(out, "refs/heads/"), nil
}

// Status returns `git status --porcelain`: empty when nothing is uncommitted.
// Untracked files count; ignored files do not.
func (r Repo) Status(ctx context.Context) (string, error) {
	return r.Run(ctx, "status", "--porcelain")
}

// Resolve returns the full SHA of a commit-ish, if it names a commit.
func (r Repo) Resolve(ctx context.Context, ref string) (string, error) {
	return r.Run(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
}

// IsAncestor reports whether a is an ancestor of b (or the same commit).
func (r Repo) IsAncestor(ctx context.Context, a, b string) (bool, error) {
	_, err := r.Run(ctx, "merge-base", "--is-ancestor", a, b)
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// Blame returns the commit that last changed line n (counting from 1) of
// path, as path is at commit. It reads the commit, not the worktree. Like
// every git blame, it follows a file renamed whole, so a line keeps its
// commit across the rename. It follows no line moved or copied within or
// between files, and ignores no whitespace (no -M, -C or -w), so a moved,
// copied or reindented line is the commit that moved, copied or reindented
// it.
func (r Repo) Blame(ctx context.Context, commit, path string, n int) (string, error) {
	if n < 1 {
		return "", fmt.Errorf("blame %s: %d is not a line number", path, n)
	}
	out, err := r.Run(ctx, "blame", "--porcelain", "-L", fmt.Sprintf("%d,%d", n, n), commit, "--", path)
	if err != nil {
		return "", err
	}
	firstLine, _, _ := strings.Cut(out, "\n")
	sha, _, _ := strings.Cut(firstLine, " ")
	if !isObjectID(sha) {
		return "", fmt.Errorf("blame %s:%d at %s: unexpected output %q", path, n, commit, firstLine)
	}
	return sha, nil
}

// EntryKind is what a commit has at a path.
type EntryKind int

// The kinds of entry a commit can have at a path.
const (
	EntryNone      EntryKind = iota // no entry at the path
	EntryFile                       // a regular file: mode 100644 or 100755
	EntryDir                        // a directory: mode 040000
	EntrySymlink                    // a symlink: mode 120000
	EntrySubmodule                  // a submodule: mode 160000
)

func (k EntryKind) String() string {
	switch k {
	case EntryNone:
		return "no entry"
	case EntryFile:
		return "a regular file"
	case EntryDir:
		return "a directory"
	case EntrySymlink:
		return "a symlink"
	case EntrySubmodule:
		return "a submodule"
	default:
		return fmt.Sprintf("entry kind %d", int(k))
	}
}

// entryKind maps an ls-tree object mode to its kind. It reports false for a
// mode it does not know.
func entryKind(mode string) (EntryKind, bool) {
	switch mode {
	case "100644", "100755":
		return EntryFile, true
	case "040000":
		return EntryDir, true
	case "120000":
		return EntrySymlink, true
	case "160000":
		return EntrySubmodule, true
	default:
		return EntryNone, false
	}
}

// EntryAt returns what commit-ish ref has at path: its kind, and its content
// when it is a regular file, trimmed as Run trims its output. It reads the
// commit, not the worktree. A symlink's blob is the path it points to, so its
// text is not returned. ls-tree's --format needs git 2.36 or later.
func (r Repo) EntryAt(ctx context.Context, ref, path string) (EntryKind, string, error) {
	out, err := r.Run(ctx, "ls-tree", "--full-tree", "--format=%(objectmode) %(objectname)", ref, "--", path)
	if err != nil {
		return EntryNone, "", err
	}
	if out == "" {
		return EntryNone, "", nil
	}
	mode, obj, _ := strings.Cut(out, " ")
	kind, ok := entryKind(mode)
	if !ok {
		return EntryNone, "", fmt.Errorf("ls-tree %s at %s: unexpected mode %q", path, ref, mode)
	}
	if kind != EntryFile {
		return kind, "", nil
	}
	text, err := r.Run(ctx, "cat-file", "blob", obj)
	if err != nil {
		return EntryNone, "", err
	}
	return kind, text, nil
}

// FileAt returns the content of path as commit-ish ref has it, trimmed as Run
// trims its output, and "" when ref has no regular file at path: no entry, or
// a directory, a submodule or a symlink there. EntryAt tells those cases apart.
// A symlink is no file: its blob is the path it points to, not that file's
// text. It reads the commit, not the worktree. ls-tree's --format needs git
// 2.36 or later.
func (r Repo) FileAt(ctx context.Context, ref, path string) (string, error) {
	_, text, err := r.EntryAt(ctx, ref, path)
	if err != nil {
		return "", err
	}
	return text, nil
}

// isObjectID reports whether s is a lowercase SHA-1 or SHA-256 object ID.
func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Change is what a branch's own commits changed in a range of its history.
type Change struct {
	Commits []string      // the commits that are not merges, oldest first
	Merges  []Merge       // the merges, oldest first
	Files   []review.File // the files they touch, by path, each with its counts summed
}

// Merge is a merge commit on the branch, and what it merged in.
type Merge struct {
	SHA  string
	From []string // its parents but the first
}

// Change returns what the branch's own commits changed from commit from to
// commit to. It follows the first-parent line only, so commits that a merge
// brought in are not listed. A merge counts only for its conflict resolution:
// its difference from the merge git would have made by itself. A renamed file
// is listed under its new name. The counts are summed over the commits, so a
// line added by one commit and removed by a later one counts twice. It needs
// git 2.36 or later for --diff-merges=remerge; an older git returns an error.
func (r Repo) Change(ctx context.Context, from, to string) (Change, error) {
	out, err := r.Run(ctx, "rev-list", "--first-parent", "--reverse", "--parents", from+".."+to)
	if err != nil {
		return Change{}, err
	}
	if out == "" {
		return Change{}, nil
	}
	var c Change
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			c.Merges = append(c.Merges, Merge{SHA: fields[0], From: append([]string(nil), fields[2:]...)})
			continue
		}
		c.Commits = append(c.Commits, fields[0])
	}
	out, err = r.Run(ctx, "log", "--first-parent", "--diff-merges=remerge", "-M", "--numstat", "-z", "--format=", from+".."+to)
	if err != nil {
		return Change{}, err
	}
	files, err := numstat(out)
	if err != nil {
		return Change{}, err
	}
	c.Files = files
	return c, nil
}

// numstat parses `git log --numstat -z` into files sorted by path, summing the
// counts of a path that more than one commit touched. A rename token is
// followed by its old and new paths, and is recorded under the new one.
func numstat(out string) ([]review.File, error) {
	if out == "" {
		return nil, nil
	}
	byPath := make(map[string]review.File)
	tokens := strings.Split(out, "\x00")
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "" {
			continue
		}
		addedText, rest, ok := strings.Cut(tok, "\t")
		if !ok {
			return nil, fmt.Errorf("numstat: bad entry %q: want three tab-separated fields", tok)
		}
		deletedText, path, ok := strings.Cut(rest, "\t")
		if !ok {
			return nil, fmt.Errorf("numstat: bad entry %q: want three tab-separated fields", tok)
		}
		added, err := numstatCount(addedText)
		if err != nil {
			return nil, fmt.Errorf("numstat: bad entry %q: added count %q: %w", tok, addedText, err)
		}
		deleted, err := numstatCount(deletedText)
		if err != nil {
			return nil, fmt.Errorf("numstat: bad entry %q: deleted count %q: %w", tok, deletedText, err)
		}
		if path == "" {
			if i+2 >= len(tokens) || tokens[i+1] == "" || tokens[i+2] == "" {
				return nil, fmt.Errorf("numstat: bad entry %q: rename without both paths", tok)
			}
			path = tokens[i+2]
			i += 2
		}
		f := byPath[path]
		f.Path = path
		f.Additions += added
		f.Deletions += deleted
		byPath[path] = f
	}
	files := make([]review.File, 0, len(byPath))
	for _, f := range byPath {
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b review.File) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// numstatCount reads a numstat count, where a binary file has "-" for 0.
func numstatCount(s string) (int, error) {
	if s == "-" {
		return 0, nil
	}
	return strconv.Atoi(s)
}

// OnBranch returns the full SHA of ref when it is a commit between base
// (exclusive) and HEAD (inclusive).
func (r Repo) OnBranch(ctx context.Context, base, ref string) (string, bool) {
	sha, err := r.Resolve(ctx, ref)
	if err != nil || sha == "" {
		return "", false
	}
	inHead, err1 := r.IsAncestor(ctx, sha, "HEAD")
	inBase, err2 := r.IsAncestor(ctx, sha, base)
	if err1 != nil || err2 != nil || !inHead || inBase {
		return "", false
	}
	return sha, true
}

// Ahead counts the commits in base..head.
func (r Repo) Ahead(ctx context.Context, base, head string) (int, error) {
	out, err := r.Run(ctx, "rev-list", "--count", base+".."+head)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// Commit is one commit.
type Commit struct {
	SHA     string
	Subject string
}

// Log returns the commits in from..to, oldest first.
func (r Repo) Log(ctx context.Context, from, to string) ([]Commit, error) {
	out, err := r.Run(ctx, "log", "--reverse", "--format=%H%x00%s", from+".."+to)
	if err != nil || out == "" {
		return nil, err
	}
	var cs []Commit
	for _, line := range strings.Split(out, "\n") {
		sha, subj, _ := strings.Cut(line, "\x00")
		cs = append(cs, Commit{SHA: sha, Subject: subj})
	}
	return cs, nil
}

// Message is one commit's message.
type Message struct {
	SHA     string
	Subject string
	Body    string
}

// Messages returns the messages of the commits in from..to that are not
// merges, oldest first.
func (r Repo) Messages(ctx context.Context, from, to string) ([]Message, error) {
	out, err := r.Run(ctx, "log", "--reverse", "--no-merges", "--format=%H%x00%s%x00%b%x1e", from+".."+to)
	if err != nil {
		return nil, err
	}
	var msgs []Message
	for _, rec := range strings.Split(out, "\x1e") {
		if strings.TrimSpace(rec) == "" {
			continue
		}
		parts := strings.Split(rec, "\x00")
		if len(parts) != 3 {
			continue
		}
		msgs = append(msgs, Message{
			SHA:     strings.TrimSpace(parts[0]),
			Subject: parts[1],
			Body:    strings.TrimSpace(parts[2]),
		})
	}
	return msgs, nil
}

// Fetch fetches a branch from origin into refs/remotes/origin/<branch>.
func (r Repo) Fetch(ctx context.Context, branch string) error {
	_, err := r.Run(ctx, "fetch", "--quiet", "origin", "+refs/heads/"+branch+":refs/remotes/origin/"+branch)
	return err
}

// Push pushes HEAD to origin's branch. It never forces: a rejected push stops
// the run for a person to look at.
func (r Repo) Push(ctx context.Context, branch string) error {
	_, err := r.Run(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return err
}

// RemoteSHA returns the commit origin's branch points at, or "" when origin
// has no such branch.
func (r Repo) RemoteSHA(ctx context.Context, branch string) (string, error) {
	out, err := r.Run(ctx, "ls-remote", "origin", "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	sha, _, _ := strings.Cut(out, "\t")
	return sha, nil
}

// Unpushed counts the commits on HEAD that origin does not have: those past
// origin's branch, or, while origin has no such branch, those past origin's
// base branch, which are the branch's own. All of HEAD would count the base's
// whole history too, which origin has.
func (r Repo) Unpushed(ctx context.Context, branch, base string) (int, error) {
	remote, err := r.RemoteSHA(ctx, branch)
	if err != nil {
		return 0, err
	}
	from := remote
	if remote == "" {
		if base == "" {
			return 0, fmt.Errorf("origin has no branch %s, and no base branch is named to count its own commits from", branch)
		}
		from = "refs/remotes/origin/" + base
	} else if _, err := r.Resolve(ctx, remote); err != nil {
		if err := r.Fetch(ctx, branch); err != nil {
			return 0, err
		}
	}
	out, err := r.Run(ctx, "rev-list", "--count", from+"..HEAD")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// BranchExists reports whether a local branch exists.
func (r Repo) BranchExists(ctx context.Context, branch string) bool {
	_, err := r.Run(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// Worktree is one entry of `git worktree list`.
type Worktree struct {
	Path   string
	Head   string
	Branch string // without refs/heads/; "" when detached
}

// Worktrees lists the repository's worktrees.
func (r Repo) Worktrees(ctx context.Context) ([]Worktree, error) {
	out, err := r.Run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var wts []Worktree
	var cur *Worktree
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(line, " ")
		switch k {
		case "worktree":
			wts = append(wts, Worktree{Path: v})
			cur = &wts[len(wts)-1]
		case "HEAD":
			if cur != nil {
				cur.Head = v
			}
		case "branch":
			if cur != nil {
				cur.Branch = strings.TrimPrefix(v, "refs/heads/")
			}
		}
	}
	return wts, nil
}

// CheckedOut returns the worktree that has branch checked out, if any.
func (r Repo) CheckedOut(ctx context.Context, branch string) (string, error) {
	wts, err := r.Worktrees(ctx)
	if err != nil {
		return "", err
	}
	for _, w := range wts {
		if w.Branch == branch {
			return w.Path, nil
		}
	}
	return "", nil
}

// AddWorktree creates a worktree at path on a new branch that starts at start.
// The branch tracks nothing: kingpin pushes it by name, and a branch that
// tracked origin/main would let a plain `git push` aim at main.
func (r Repo) AddWorktree(ctx context.Context, path, branch, start string) error {
	_, err := r.Run(ctx, "worktree", "add", "--quiet", "--no-track", "-b", branch, path, start)
	return err
}

// AddWorktreeOn creates a worktree at path on an existing local branch.
func (r Repo) AddWorktreeOn(ctx context.Context, path, branch string) error {
	_, err := r.Run(ctx, "worktree", "add", "--quiet", path, branch)
	return err
}

// RemoveWorktree removes a worktree. --force, because untracked build output
// that is ignored would otherwise block it; callers check first that nothing
// in it is uncommitted or unpushed.
func (r Repo) RemoveWorktree(ctx context.Context, path string) error {
	_, err := r.Run(ctx, "worktree", "remove", "--force", path)
	return err
}

// DeleteBranch deletes a local branch while it is at commit at, the one the
// caller checked: a branch that has moved since stays. git refuses, too, to
// delete a branch that a worktree has checked out.
func (r Repo) DeleteBranch(ctx context.Context, branch, at string) error {
	if !r.BranchExists(ctx, branch) {
		return fmt.Errorf("there is no branch %s", branch)
	}
	tip, err := r.Resolve(ctx, "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if tip != at {
		return fmt.Errorf("the branch is at %.7s, not at %.7s, the commit that was checked", tip, at)
	}
	_, err = r.Run(ctx, "branch", "--quiet", "-D", branch)
	return err
}

// OriginURLs returns origin's configured URL (git config --get
// remote.origin.url) and effective URL (git remote get-url origin, which
// applies url.<x>.insteadOf). When origin has no configured URL, both are "".
func (r Repo) OriginURLs(ctx context.Context) (configured, effective string, err error) {
	out, err := r.Run(ctx, "config", "--get", "remote.origin.url")
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", "", nil
		}
		return "", "", err
	}
	configured = out
	effective, err = r.Run(ctx, "remote", "get-url", "origin")
	if err != nil {
		return "", "", err
	}
	return configured, effective, nil
}

// RemoteHead returns the branch origin's HEAD points at, or "" when origin's
// HEAD is detached or origin has none.
func (r Repo) RemoteHead(ctx context.Context) (string, error) {
	out, err := r.Run(ctx, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "ref:" && strings.HasPrefix(fields[1], "refs/heads/") && fields[2] == "HEAD" {
			return strings.TrimPrefix(fields[1], "refs/heads/"), nil
		}
	}
	return "", nil
}

// MergeTree merges head into base without touching a checkout and returns
// the resulting tree and whether the merge is clean. A conflict is not an
// error: it returns the conflicted tree with clean false. Any other failure
// is an *Error carrying git's stderr, including exit 128 (no common history)
// and exit 1 with nothing on stdout. Exit 1 alone does not mean a conflict:
// git's manual says a failed command exits with something other than 0 or 1,
// but git 2.56.1 exits 1, with nothing on stdout, for a commit it cannot read
// (`merge-tree: nosuch - not something we can merge`).
func (r Repo) MergeTree(ctx context.Context, base, head string) (tree string, clean bool, err error) {
	out, err := r.output(ctx, "merge-tree", "--write-tree", "--no-messages", base, head)
	first, _, _ := strings.Cut(out, "\n")
	first = strings.TrimSpace(first)
	if err == nil {
		return first, true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 && isObjectID(first) {
		return first, false, nil
	}
	return "", false, err
}

// CanWriteTree reports whether this git has merge-tree --write-tree, by
// merging HEAD with itself. It fails for a git without --write-tree (dated to
// 2.38 by git's release notes) and for a HEAD that names no commit. The error
// names git's version, the command's stderr, and both needs.
func (r Repo) CanWriteTree(ctx context.Context) error {
	_, err := r.Run(ctx, "merge-tree", "--write-tree", "HEAD", "HEAD")
	if err == nil {
		return nil
	}
	version, verr := r.Run(ctx, "version")
	if verr != nil {
		version = "git (version unknown)"
	}
	stderr := ""
	var ge *Error
	if errors.As(err, &ge) {
		stderr = ge.Stderr
	}
	return fmt.Errorf("%s: git merge-tree --write-tree HEAD HEAD failed (%s); a run with no pull request needs merge-tree's --write-tree, which git's release notes date to 2.38, and a HEAD that names a commit", version, strings.TrimSpace(stderr))
}

// DiffFiles returns the files changed between base and head, as git diff -M
// --numstat -z reports them. A renamed file is listed once, under its new
// path, and a binary file is listed with 0 and 0. Without -z git prints
// `old => new` where the path goes.
func (r Repo) DiffFiles(ctx context.Context, base, head string) ([]review.File, error) {
	out, err := r.Run(ctx, "diff", "-M", "--numstat", "-z", base+"..."+head)
	if err != nil {
		return nil, err
	}
	return numstat(out)
}

// CommitTree creates a commit with tree as its tree, parents in the given
// order, and message as its message. The author and committer are the ones
// git uses in this repository. It returns the new commit's ID. It signs the
// commit when commit.gpgSign is true, as git merge would: commit-tree ignores
// commit.gpgSign, though with -S it signs with the configured key and format,
// so CommitTree passes -S when commit.gpgSign is true.
func (r Repo) CommitTree(ctx context.Context, tree, message string, parents ...string) (string, error) {
	signed, err := r.signs(ctx)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree"}
	if signed {
		args = append(args, "-S")
	}
	args = append(args, tree)
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	args = append(args, "-m", message)
	return r.Run(ctx, args...)
}

// signs reports whether commit.gpgSign asks git to sign commits in this
// repository. git commit and git merge read it; git commit-tree does not.
func (r Repo) signs(ctx context.Context) (bool, error) {
	out, err := r.Run(ctx, "config", "--type=bool", "--get", "commit.gpgsign")
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("reading commit.gpgsign: %w", err)
	}
	return out == "true", nil
}

// PushCommit pushes commit to origin's branch by name. It never forces: git
// rejects anything that is not a fast-forward.
func (r Repo) PushCommit(ctx context.Context, commit, branch string) error {
	_, err := r.Run(ctx, "push", "--quiet", "origin", commit+":refs/heads/"+branch)
	return err
}

// DeleteRemoteBranch deletes origin's branch only while it is at commit at:
// the push carries --force-with-lease, so git rejects it (`stale info`) when
// the branch is at another commit.
func (r Repo) DeleteRemoteBranch(ctx context.Context, branch, at string) error {
	_, err := r.Run(ctx, "push", "--quiet", "--force-with-lease=refs/heads/"+branch+":"+at, "origin", ":refs/heads/"+branch)
	return err
}

// MergeFFOnly fast-forwards the checked-out branch of this checkout to
// commit. kingpin runs it in the checkout that has the base branch checked
// out, to move that branch and that checkout to a merge commit. git keeps an
// uncommitted change to a file the merge does not touch. git refuses, and
// moves nothing, when the checkout's own changes would be overwritten (an
// untracked file in the way, or a change to a file the merge touches), when
// the checkout has unmerged files, and when the branch cannot fast-forward to
// the commit. Measured on git 2.56.1: with unmerged files, as a conflicted
// merge or rebase leaves them, `git merge --ff-only <descendant>` exits 128
// with `error: Merging is not possible because you have unmerged files.` and
// moves nothing; but in a rebase stopped with none, its conflict resolved and
// added, it fast-forwards the detached HEAD and exits 0. kingpin does not run
// it during a rebase: a stopped rebase shows the checkout detached, so
// BaseCheckout does not pick it, and ForceBranch refuses. When the branch
// already holds the commit, git prints `Already up to date.`, exits 0 and
// moves nothing.
func (r Repo) MergeFFOnly(ctx context.Context, commit string) error {
	_, err := r.Run(ctx, "merge", "--ff-only", commit)
	return err
}

// ForceBranch runs git branch -f branch commit. kingpin calls it with the
// branch's own tip, to ask git whether a worktree uses the branch. With the
// branch in use nowhere, it exits 0 and changes nothing. git refuses with
// `used by worktree at '<path>'` when a worktree has the branch checked out,
// and also when a rebase of the branch has stopped there, which
// `git worktree list` reports as detached.
func (r Repo) ForceBranch(ctx context.Context, branch, commit string) error {
	_, err := r.Run(ctx, "branch", "-f", branch, commit)
	return err
}

// UpdateRef runs git update-ref ref newSHA oldSHA. git refuses when the ref is
// no longer at oldSHA.
func (r Repo) UpdateRef(ctx context.Context, ref, newSHA, oldSHA string) error {
	_, err := r.Run(ctx, "update-ref", ref, newSHA, oldSHA)
	return err
}

// Remotes runs git remote. It returns the names in git's order, and nil when
// there are none.
func (r Repo) Remotes(ctx context.Context) ([]string, error) {
	out, err := r.Run(ctx, "remote")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range strings.Split(out, "\n") {
		if name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

var worktreeInUseRE = regexp.MustCompile("used by worktree at '([^']+)'")

// WorktreeInUse returns the path in `used by worktree at '<path>'` from err's
// *Error stderr, so a wrapped error works too. It returns "" when err is nil,
// is not an *Error, or has no such phrase.
func WorktreeInUse(err error) string {
	var ge *Error
	if !errors.As(err, &ge) {
		return ""
	}
	m := worktreeInUseRE.FindStringSubmatch(ge.Stderr)
	if m == nil {
		return ""
	}
	return m[1]
}
