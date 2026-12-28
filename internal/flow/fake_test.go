package flow

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/checkrun"
	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/notify"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
	"github.com/jvinet/kingpin/internal/status"
)

func sha(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// fakeRepo is the run's worktree and its origin, in memory.
type fakeRepo struct {
	mu        sync.Mutex
	base      string
	commits   []git.Commit
	dirty     string
	statusErr error // when set, Status fails
	headErr   error // when set, Head fails
	branch    string
	remote    map[string]string
	pushedAt  map[string]time.Time
	pushes    int  // pushes that moved the remote
	deleted   bool // the local branch was deleted
	// branchAt is where refs/heads/<branch> is, "" while it is at the head.
	branchAt string
	// unpushedCalls counts every Unpushed call.
	unpushedCalls int
	// origin is where origin's base branch is, "" while it is at base; a
	// fetch brings it into fetched, which origin/main then names.
	origin, fetched string
	fetches         int
	// baseHistory holds each commit a Fetch brought into origin/main, besides
	// base.
	baseHistory []string
	// merges are the commits that merge the base branch in: commit -> the
	// base commit it merged.
	merges map[string]string
	// touched are the files each commit touches in Change, by commit SHA. A
	// commit not in it touches a.go (+3/-0), unless it is a merge, which
	// touches nothing. changeErr makes Change fail.
	touched   map[string][]review.File
	changeErr error
	// blame maps "path:line" to the commit that last changed it, as Blame
	// answers it; blames records each call. blameErr makes Blame fail.
	blame    map[string]string
	blames   []string
	blameErr error
	// files maps "ref:path" to the file's content as ref has it, as FileAt
	// answers it; fileAts records each call as "ref:path". fileErr makes
	// FileAt fail.
	files   map[string]string
	fileAts []string
	fileErr error
	// kinds maps "ref:path" to a kind other than a file, which EntryAt
	// answers with ""; entryAts records each EntryAt call as "ref:path";
	// entryErr makes EntryAt fail.
	kinds    map[string]git.EntryKind
	entryAts []string
	entryErr error
	// onFileAt, when set, is called with the number of each FileAt call
	// (from 1) before FileAt answers, outside the lock; a test cancels the
	// loop's context there, as a SIGTERM during the git call would.
	onFileAt func(n int)
	// ancestors records each IsAncestor call as "a b".
	ancestors []string
	// ancestorErr makes IsAncestor fail when a is ancestorErrFor.
	ancestorErrFor string
	ancestorErr    error
	// conflict: the branch conflicts with origin's base branch until its
	// head holds a merge of it.
	conflict bool
	// mergeTrees records each MergeTree call as "base head"; mergeTreeErr
	// makes it fail.
	mergeTrees   []string
	mergeTreeErr error
	// diffFiles is what DiffFiles returns; diffs records each call as "base
	// head"; diffErr makes DiffFiles fail.
	diffFiles []review.File
	diffs     []string
	diffErr   error
	// resolveErr makes Resolve("origin/main") fail; resolveEmpty makes it
	// return no commit and no error. resolveRefErr makes Resolve fail while
	// ref is resolveRefErrFor.
	resolveErr       error
	resolveEmpty     bool
	resolveRefErrFor string
	resolveRefErr    error
	// fetchErr makes Fetch fail; branchFetchErr makes Fetch(branch) fail and
	// leaves main's fetch alone.
	fetchErr       error
	branchFetchErr error
	// lacking makes Resolve fail for that commit while it is set; a fetch of
	// the branch clears it and counts branchFetches.
	lacking       string
	branchFetches int
	// parents records the parents each commit made by CommitTree has, and
	// commitTrees records each CommitTree call; onCommitTree runs first,
	// outside the lock, as a hook after the call; commitTreeErr makes it fail.
	parents       map[string][]string
	commitTrees   []commitTreeCall
	onCommitTree  func()
	commitTreeErr error
	// remoteSHAs records each RemoteSHA call; remoteSHAErr makes it fail.
	remoteSHAs   []string
	remoteSHAErr error
	// pushCommits records each PushCommit call; onPushCommit runs first,
	// outside the lock, as a pre-receive hook would; pushCommitErr makes it
	// fail.
	pushCommits   []pushCommitCall
	onPushCommit  func()
	pushCommitErr error
	// deletes records each DeleteRemoteBranch call; deleteRemoteErr makes it
	// fail.
	deletes         []deleteRemoteCall
	deleteRemoteErr error
	// localBase is where refs/heads/main is, "" while it is at base;
	// localHistory holds every commit the local base was moved to, and the
	// parents of each, as baseHistory does for origin.
	localBase    string
	localHistory []string
	// worktrees is what Worktrees returns; worktreesErr makes it fail.
	worktrees    []git.Worktree
	worktreesErr error
	// ffOnlys records each MergeFFOnly commit; ffOnlyErr makes it fail.
	ffOnlys   []string
	ffOnlyErr error
	// forceBranches records each ForceBranch call as "branch commit";
	// forceBranchErr makes it fail.
	forceBranches  []string
	forceBranchErr error
	// updateRefs records each UpdateRef call as "ref new old"; updateRefErr
	// makes it fail.
	updateRefs   []string
	updateRefErr error
	// fetchCalls and pushCalls count every Fetch and Push call, before any
	// error return; fetches and pushes count only some calls.
	fetchCalls int
	pushCalls  int
}

type commitTreeCall struct {
	tree, msg string
	parents   []string
}

type pushCommitCall struct {
	commit, branch string
}

type deleteRemoteCall struct {
	branch, at string
}

type checkCall struct {
	Command string
	Head    string
	Log     string
	Timeout time.Duration
}

func newFakeRepo(branch string) *fakeRepo {
	return &fakeRepo{
		base: sha("base"), branch: branch, remote: map[string]string{}, pushedAt: map[string]time.Time{},
		diffFiles: []review.File{{Path: "a.go", Additions: 3}, {Path: "b.go", Additions: 1}},
	}
}

func (r *fakeRepo) headLocked() string {
	if n := len(r.commits); n > 0 {
		return r.commits[n-1].SHA
	}
	return r.base
}

// originLocked is the commit origin's base branch is at.
func (r *fakeRepo) originLocked() string {
	if r.origin != "" {
		return r.origin
	}
	return r.base
}

// localBaseLocked is the commit refs/heads/main is at.
func (r *fakeRepo) localBaseLocked() string {
	if r.localBase != "" {
		return r.localBase
	}
	return r.base
}

// moveLocalBaseLocked moves refs/heads/main to c and records c and its
// parents in localHistory.
func (r *fakeRepo) moveLocalBaseLocked(c string) {
	r.localBase = c
	r.localHistory = append(r.localHistory, c)
	r.localHistory = append(r.localHistory, r.parents[c]...)
}

// moveLocalBase moves refs/heads/main to c, as a person committing to main
// during the run would.
func (r *fakeRepo) moveLocalBase(c string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.moveLocalBaseLocked(c)
}

func (r *fakeRepo) Fetch(_ context.Context, branch string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fetchCalls++
	if r.fetchErr != nil {
		return r.fetchErr
	}
	if branch == "main" {
		r.fetched = r.originLocked()
		r.baseHistory = append(r.baseHistory, r.fetched)
		r.baseHistory = append(r.baseHistory, r.parents[r.fetched]...)
		r.fetches++
	}
	if branch == r.branch {
		if r.branchFetchErr != nil {
			return r.branchFetchErr
		}
		r.lacking = ""
		r.branchFetches++
	}
	return nil
}

func (r *fakeRepo) Resolve(_ context.Context, ref string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lacking != "" && ref == r.lacking {
		return "", fmt.Errorf("unknown revision %s", ref)
	}
	if r.resolveRefErrFor != "" && ref == r.resolveRefErrFor && r.resolveRefErr != nil {
		return "", r.resolveRefErr
	}
	if ref == "refs/heads/"+r.branch {
		if r.deleted {
			return "", fmt.Errorf("unknown revision %s", ref)
		}
		if r.branchAt != "" {
			return r.branchAt, nil
		}
		return r.headLocked(), nil
	}
	if ref == "origin/main" {
		if r.resolveErr != nil {
			return "", r.resolveErr
		}
		if r.resolveEmpty {
			return "", nil
		}
		if r.fetched != "" {
			return r.fetched, nil
		}
		return r.base, nil
	}
	if ref == "refs/heads/main" {
		if r.resolveEmpty {
			return "", nil
		}
		return r.localBaseLocked(), nil
	}
	for _, c := range r.commits {
		if c.SHA == ref {
			return c.SHA, nil
		}
	}
	return "", fmt.Errorf("unknown revision %s", ref)
}

// IsAncestor answers for b HEAD, origin/main, or a commit of the branch: a
// is in its history when it is base, one of the branch's commits up to b, or
// a base commit one of those merged in. The history of origin/main is base
// and every commit a Fetch brought in.
func (r *fakeRepo) IsAncestor(_ context.Context, a, b string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ancestors = append(r.ancestors, a+" "+b)
	if r.ancestorErr != nil && (a == r.ancestorErrFor || a+" "+b == r.ancestorErrFor) {
		return false, r.ancestorErr
	}
	if b == "origin/main" {
		return a == r.base || slices.Contains(r.baseHistory, a), nil
	}
	if b == "refs/heads/main" {
		return a == r.base || slices.Contains(r.localHistory, a) || a == r.localBaseLocked(), nil
	}
	if b == "HEAD" {
		b = r.headLocked()
	}
	return r.holdsLocked(b, a), nil
}

// Change returns the branch's own commits from from to to, in order, with
// their merges and their files as the fake repo records them.
func (r *fakeRepo) Change(_ context.Context, from, to string) (git.Change, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.changeErr != nil {
		return git.Change{}, r.changeErr
	}
	start := -1
	if from == r.base {
		start = 0
	} else {
		for i, c := range r.commits {
			if c.SHA == from {
				start = i + 1
				break
			}
		}
	}
	if start < 0 {
		return git.Change{}, fmt.Errorf("unknown revision %s", from)
	}
	end := -2
	if to == r.base {
		end = 0
	} else {
		for i, c := range r.commits {
			if c.SHA == to {
				end = i + 1
				break
			}
		}
	}
	if end == -2 {
		return git.Change{}, fmt.Errorf("unknown revision %s", to)
	}
	if end < start {
		end = start
	}
	var ch git.Change
	sums := map[string]review.File{}
	for _, c := range r.commits[start:end] {
		files, ok := r.touched[c.SHA]
		if parent, merge := r.merges[c.SHA]; merge {
			ch.Merges = append(ch.Merges, git.Merge{SHA: c.SHA, From: []string{parent}})
			if !ok {
				files = nil
			}
		} else {
			ch.Commits = append(ch.Commits, c.SHA)
			if !ok {
				files = []review.File{{Path: "a.go", Additions: 3, Deletions: 0}}
			}
		}
		for _, f := range files {
			cur := sums[f.Path]
			cur.Path = f.Path
			cur.Additions += f.Additions
			cur.Deletions += f.Deletions
			sums[f.Path] = cur
		}
	}
	for _, f := range sums {
		ch.Files = append(ch.Files, f)
	}
	slices.SortFunc(ch.Files, func(a, b review.File) int { return strings.Compare(a.Path, b.Path) })
	return ch, nil
}

// Blame answers from the test's blame map, or fails as git does for a line
// not in the commit.
func (r *fakeRepo) Blame(_ context.Context, commit, path string, n int) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.blames = append(r.blames, fmt.Sprintf("%s %s:%d", commit, path, n))
	if r.blameErr != nil {
		return "", r.blameErr
	}
	if c, ok := r.blame[fmt.Sprintf("%s:%d", path, n)]; ok {
		return c, nil
	}
	return "", fmt.Errorf("fatal: no such line %s:%d in %s", path, n, commit)
}

// FileAt answers from the test's files map, or "" when it has no entry.
func (r *fakeRepo) FileAt(ctx context.Context, ref, path string) (string, error) {
	r.mu.Lock()
	r.fileAts = append(r.fileAts, ref+":"+path)
	n := len(r.fileAts)
	hook := r.onFileAt
	r.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fileErr != nil {
		return "", r.fileErr
	}
	return r.files[ref+":"+path], nil
}

// EntryAt answers from the test's kinds and files maps, or EntryNone when it
// has no entry.
func (r *fakeRepo) EntryAt(ctx context.Context, ref, path string) (git.EntryKind, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entryAts = append(r.entryAts, ref+":"+path)
	if err := ctx.Err(); err != nil {
		return git.EntryNone, "", err
	}
	if r.entryErr != nil {
		return git.EntryNone, "", r.entryErr
	}
	key := ref + ":" + path
	if kind, ok := r.kinds[key]; ok {
		return kind, "", nil
	}
	if content, ok := r.files[key]; ok {
		return git.EntryFile, content, nil
	}
	return git.EntryNone, "", nil
}

// holdsLocked reports whether commit at's history holds commit a.
func (r *fakeRepo) holdsLocked(at, a string) bool {
	if a == r.base || a == at {
		return true
	}
	for _, c := range r.commits {
		if c.SHA == a || r.merges[c.SHA] == a {
			return true
		}
		if c.SHA == at {
			break
		}
	}
	return false
}

// MergeTree merges head into base: clean unless the repo conflicts with the
// base branch and head does not hold base yet.
func (r *fakeRepo) MergeTree(_ context.Context, base, head string) (string, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mergeTrees = append(r.mergeTrees, base+" "+head)
	if r.mergeTreeErr != nil {
		return "", false, r.mergeTreeErr
	}
	tree := sha("tree " + base + " " + head)
	if r.conflict && !r.holdsLocked(head, base) {
		return tree, false, nil
	}
	return tree, true, nil
}

// DiffFiles returns the files changed between base and head.
func (r *fakeRepo) DiffFiles(_ context.Context, base, head string) ([]review.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.diffs = append(r.diffs, base+" "+head)
	if r.diffErr != nil {
		return nil, r.diffErr
	}
	return append([]review.File(nil), r.diffFiles...), nil
}

// RemoteSHA returns origin's branch head, or "" when origin has no such
// branch.
func (r *fakeRepo) RemoteSHA(_ context.Context, branch string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.remoteSHAs = append(r.remoteSHAs, branch)
	if r.remoteSHAErr != nil {
		return "", r.remoteSHAErr
	}
	return r.remote[branch], nil
}

// CommitTree records a merge commit made from tree with parents.
func (r *fakeRepo) CommitTree(_ context.Context, tree, message string, parents ...string) (string, error) {
	r.mu.Lock()
	c := sha("commit " + tree + " " + strings.Join(parents, " "))
	ps := append([]string(nil), parents...)
	r.commitTrees = append(r.commitTrees, commitTreeCall{tree: tree, msg: message, parents: ps})
	hook := r.onCommitTree
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.commitTreeErr != nil {
		return "", r.commitTreeErr
	}
	if r.parents == nil {
		r.parents = map[string][]string{}
	}
	r.parents[c] = ps
	return c, nil
}

// PushCommit pushes commit to origin's branch, rejecting a base branch that
// moved since the commit's first parent was fetched.
func (r *fakeRepo) PushCommit(_ context.Context, commit, branch string) error {
	r.mu.Lock()
	r.pushCommits = append(r.pushCommits, pushCommitCall{commit: commit, branch: branch})
	hook := r.onPushCommit
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pushCommitErr != nil {
		return r.pushCommitErr
	}
	if branch == "main" {
		ps := r.parents[commit]
		if len(ps) == 0 || ps[0] != r.originLocked() {
			return fmt.Errorf("! [remote rejected] %s -> main (incorrect old value provided)", short(commit))
		}
		r.origin = commit
		return nil
	}
	r.remote[branch] = commit
	return nil
}

// DeleteRemoteBranch deletes origin's branch while it is at at.
func (r *fakeRepo) DeleteRemoteBranch(_ context.Context, branch, at string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deletes = append(r.deletes, deleteRemoteCall{branch: branch, at: at})
	if r.deleteRemoteErr != nil {
		return r.deleteRemoteErr
	}
	if r.remote[branch] != at {
		return fmt.Errorf("git push --delete %s: stale info", branch)
	}
	delete(r.remote, branch)
	return nil
}

// mergeOrigin commits a merge of the fetched base branch, once, or of the
// local base branch when nothing was fetched.
func (r *fakeRepo) mergeOrigin() string {
	r.mu.Lock()
	at := r.fetched
	subject := "Merge origin/main at "
	if at == "" {
		at = r.localBaseLocked()
		subject = "Merge refs/heads/main at "
	}
	r.mu.Unlock()
	c := r.commit(subject + at[:10])
	r.mu.Lock()
	if r.merges == nil {
		r.merges = map[string]string{}
	}
	r.merges[c] = at
	r.mu.Unlock()
	return c
}

// Worktrees returns a copy of the fake's worktrees, or worktreesErr.
func (r *fakeRepo) Worktrees(context.Context) ([]git.Worktree, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.worktreesErr != nil {
		return nil, r.worktreesErr
	}
	return append([]git.Worktree(nil), r.worktrees...), nil
}

// MergeFFOnly fast-forwards the local base branch to commit while commit's
// first parent is the local base.
func (r *fakeRepo) MergeFFOnly(_ context.Context, commit string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ffOnlys = append(r.ffOnlys, commit)
	if r.ffOnlyErr != nil {
		return r.ffOnlyErr
	}
	ps := r.parents[commit]
	if len(ps) == 0 || ps[0] != r.localBaseLocked() {
		return fmt.Errorf("fatal: Not possible to fast-forward, aborting.") //nolint:revive // git's message
	}
	r.moveLocalBaseLocked(commit)
	return nil
}

// ForceBranch records the call and returns forceBranchErr.
func (r *fakeRepo) ForceBranch(_ context.Context, branch, commit string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forceBranches = append(r.forceBranches, branch+" "+commit)
	return r.forceBranchErr
}

// UpdateRef moves refs/heads/main to newSHA only while it is at oldSHA.
func (r *fakeRepo) UpdateRef(_ context.Context, ref, newSHA, oldSHA string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updateRefs = append(r.updateRefs, ref+" "+newSHA+" "+oldSHA)
	if r.updateRefErr != nil {
		return r.updateRefErr
	}
	if ref == "refs/heads/main" {
		cur := r.localBaseLocked()
		if cur != oldSHA {
			return fmt.Errorf("fatal: update_ref failed for ref 'refs/heads/main': cannot lock ref 'refs/heads/main': is at %s but expected %s", cur, oldSHA)
		}
		r.moveLocalBaseLocked(newSHA)
	}
	return nil
}

func (r *fakeRepo) Head(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.headErr != nil {
		return "", r.headErr
	}
	return r.headLocked(), nil
}

func (r *fakeRepo) Branch(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.branch, nil
}

func (r *fakeRepo) Status(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.statusErr != nil {
		return "", r.statusErr
	}
	return r.dirty, nil
}

func (r *fakeRepo) OnBranch(_ context.Context, _, ref string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.commits {
		if len(ref) >= 7 && strings.HasPrefix(c.SHA, ref) {
			return c.SHA, true
		}
	}
	return "", false
}

func (r *fakeRepo) Log(_ context.Context, from, _ string) ([]git.Commit, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	start := 0
	for i, c := range r.commits {
		if c.SHA == from {
			start = i + 1
		}
	}
	return append([]git.Commit(nil), r.commits[start:]...), nil
}

func (r *fakeRepo) Push(_ context.Context, branch string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pushCalls++
	if h := r.headLocked(); r.remote[branch] != h {
		r.remote[branch] = h
		r.pushedAt[h] = time.Now()
		r.pushes++
	}
	return nil
}

// Unpushed counts back from HEAD to origin's branch, or to the base: commits
// holds only the branch's own commits, on top of base.
func (r *fakeRepo) Unpushed(_ context.Context, branch, _ string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unpushedCalls++
	n := 0
	for i := len(r.commits) - 1; i >= 0 && r.commits[i].SHA != r.remote[branch]; i-- {
		n++
	}
	return n, nil
}

// deleteBranch deletes the local branch while it is at at, as git.Repo's
// DeleteBranch does.
func (r *fakeRepo) deleteBranch(branch, at string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if branch != r.branch || r.deleted {
		return fmt.Errorf("there is no branch %s", branch)
	}
	if h := r.headLocked(); h != at {
		return fmt.Errorf("the branch is at %.7s, not at %.7s, the commit that was checked", h, at)
	}
	r.deleted = true
	return nil
}

func (r *fakeRepo) branchDeleted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.deleted
}

// commit makes a commit once: an agent that is continued after a stop checks
// the worktree before it redoes anything.
func (r *fakeRepo) commit(subject string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.commits {
		if c.Subject == subject {
			return c.SHA
		}
	}
	c := git.Commit{SHA: sha(subject), Subject: subject}
	r.commits = append(r.commits, c)
	return c.SHA
}

func (r *fakeRepo) shas() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.commits {
		out = append(out, c.SHA[:10])
	}
	return out
}

// fakeGH is GitHub, in memory.
type fakeGH struct {
	mu        sync.Mutex
	repo      *fakeRepo
	issueURL  string
	prs       []*github.PR
	comments  []github.Comment
	creates   int
	edits     int
	files     []review.File
	fileCalls int
	// checksFor gives the checks on a commit, given how long ago it was
	// pushed; nil means none. checksErr makes Checks fail when set.
	checksFor func(sha string, since time.Duration) []review.CheckRun
	checksErr error
	// attempts is each workflow run's attempt, by its ID; a run not in it is
	// at attempt 1. A request that succeeds adds 1.
	attempts map[int64]int
	// reruns lists every RerunFailed call, in order, failed ones included;
	// rerunAt is when the last request that succeeded was made, by run ID.
	reruns  []int64
	rerunAt map[int64]time.Time
	// rerunErr fails RerunFailed, which then changes nothing but reruns;
	// attemptErr fails RunAttempt.
	rerunErr   error
	attemptErr error
	// rerunErrs fails RerunFailed for one run; rerunErr, when set, fails every run.
	// attemptErrs fails RunAttempt for one run; attemptErr, when set, fails every run.
	rerunErrs   map[int64]error
	attemptErrs map[int64]error
	// method is MergeMethod's answer; "" is squash. methodErr fails it.
	method    string
	methodErr error
	merges    []mergeCall
	// onMerge, when set, is what GitHub does with a merge instead of
	// merging: it may change the PR, and returns gh's error.
	onMerge func(p *github.PR) error
	// conflict: the PR conflicts with origin's base branch until its head
	// holds a merge of it.
	conflict bool
	// unknown is how many reads of a PR answer UNKNOWN for whether it
	// merges, before the answer.
	unknown int
	reads   int // reads of a PR
	// onRead, when set, changes what a read of a PR answers.
	onRead func(c *github.PR)
	// prErr makes PR fail.
	prErr error
	// commentErr makes Comment fail, recording nothing.
	commentErr error
}

// mergeCall is one call of Merge.
type mergeCall struct {
	n            int
	method, head string
	deleteBranch bool
}

// mergedAs is the commit the fake GitHub's merges make on the base branch.
var mergedAs = sha("merge commit")

func (g *fakeGH) Issue(_ context.Context, n int) (github.Issue, error) {
	return github.Issue{Number: n, Title: "Do X", URL: g.issueURL}, nil
}

func (g *fakeGH) livePR(p *github.PR) github.PR {
	c := *p
	g.reads++
	g.repo.mu.Lock()
	c.HeadRefOid = g.repo.remote[c.HeadRefName]
	origin := g.repo.originLocked()
	switch {
	case g.unknown > 0:
		g.unknown--
		c.Mergeable = github.Unknown
	case g.conflict && !g.repo.holdsLocked(c.HeadRefOid, origin):
		c.Mergeable = github.Conflicting
	default:
		c.Mergeable = github.Mergeable
	}
	g.repo.mu.Unlock()
	if g.onRead != nil {
		g.onRead(&c)
	}
	if g.issueURL != "" && strings.Contains(c.Body, "Closes "+g.issueURL) {
		c.Closing = []github.IssueRef{{Number: 1, URL: g.issueURL}}
	}
	return c
}

func (g *fakeGH) PR(_ context.Context, n int) (github.PR, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.prErr != nil {
		return github.PR{}, g.prErr
	}
	for _, p := range g.prs {
		if p.Number == n {
			return g.livePR(p), nil
		}
	}
	return github.PR{}, fmt.Errorf("no PR %d", n)
}

func (g *fakeGH) OpenPRFor(_ context.Context, branch string) (*github.PR, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.prs {
		if p.HeadRefName == branch {
			c := g.livePR(p)
			return &c, nil
		}
	}
	return nil, nil
}

func (g *fakeGH) CreatePR(_ context.Context, base, head, title, body string) (github.PR, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.creates++
	n := 6 + g.creates
	p := &github.PR{Number: n, URL: fmt.Sprintf("https://github.com/o/r/pull/%d", n), Title: title, Body: body, HeadRefName: head, BaseRefName: base, State: "OPEN"}
	g.prs = append(g.prs, p)
	return g.livePR(p), nil
}

func (g *fakeGH) EditBody(_ context.Context, n int, body string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.prs {
		if p.Number == n {
			p.Body = body
			g.edits++
			return nil
		}
	}
	return fmt.Errorf("no PR %d", n)
}

// firstBody is the first PR's body, for a test that records what a review
// saw in the PR's description.
func (g *fakeGH) firstBody() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.prs) == 0 {
		return ""
	}
	return g.prs[0].Body
}

func (g *fakeGH) Files(context.Context, int) ([]review.File, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fileCalls++
	return g.files, nil
}

func (g *fakeGH) Comments(context.Context, int) ([]github.Comment, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]github.Comment(nil), g.comments...), nil
}

func (g *fakeGH) Comment(_ context.Context, n int, body string) (github.Comment, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.commentErr != nil {
		return github.Comment{}, g.commentErr
	}
	id := int64(len(g.comments) + 1)
	c := github.Comment{ID: id, URL: fmt.Sprintf("https://github.com/o/r/pull/%d#issuecomment-%d", n, id), Body: body}
	g.comments = append(g.comments, c)
	return c, nil
}

func (g *fakeGH) Checks(_ context.Context, n int) ([]review.CheckRun, error) {
	g.mu.Lock()
	if g.checksErr != nil {
		err := g.checksErr
		g.mu.Unlock()
		return nil, err
	}
	var branch string
	for _, p := range g.prs {
		if p.Number == n {
			branch = p.HeadRefName
		}
	}
	g.mu.Unlock()
	g.repo.mu.Lock()
	head := g.repo.remote[branch]
	at := g.repo.pushedAt[head]
	g.repo.mu.Unlock()
	if g.checksFor == nil {
		return nil, nil
	}
	return g.checksFor(head, time.Since(at)), nil
}

func (g *fakeGH) RunAttempt(_ context.Context, id int64) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.attemptErr != nil {
		return 0, g.attemptErr
	}
	if err := g.attemptErrs[id]; err != nil {
		return 0, err
	}
	if n := g.attempts[id]; n > 0 {
		return n, nil
	}
	return 1, nil
}

func (g *fakeGH) RerunFailed(_ context.Context, id int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reruns = append(g.reruns, id)
	if g.rerunErr != nil {
		return g.rerunErr
	}
	if err := g.rerunErrs[id]; err != nil {
		return err
	}
	if g.attempts == nil {
		g.attempts = map[int64]int{}
	}
	if g.rerunAt == nil {
		g.rerunAt = map[int64]time.Time{}
	}
	n := g.attempts[id]
	if n < 1 {
		n = 1
	}
	g.attempts[id] = n + 1
	g.rerunAt[id] = time.Now()
	return nil
}

// rerunCalls returns the calls of RerunFailed so far.
func (g *fakeGH) rerunCalls() []int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]int64(nil), g.reruns...)
}

// rerunAge returns how long ago the last RerunFailed call that succeeded was
// made for id, and whether there was one.
func (g *fakeGH) rerunAge(id int64) (time.Duration, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := g.rerunAt[id]
	if !ok {
		return 0, false
	}
	return time.Since(at), true
}

func TestFakeGHRunAttemptAndRerunFailed(t *testing.T) {
	ctx := context.Background()
	g := &fakeGH{}
	if n, err := g.RunAttempt(ctx, 7); err != nil || n != 1 {
		t.Fatalf("before any rerun: %d, %v; want 1, nil", n, err)
	}
	if calls := g.rerunCalls(); len(calls) != 0 {
		t.Fatalf("reruns: %v; want none", calls)
	}
	if _, ok := g.rerunAge(7); ok {
		t.Fatal("rerunAge reported a rerun before any request")
	}

	g.rerunErr = fmt.Errorf("cannot rerun")
	if err := g.RerunFailed(ctx, 7); err == nil || err.Error() != "cannot rerun" {
		t.Fatalf("failed rerun: %v", err)
	}
	if n, err := g.RunAttempt(ctx, 7); err != nil || n != 1 {
		t.Fatalf("after a failed rerun: %d, %v; want 1, nil", n, err)
	}
	if _, ok := g.rerunAge(7); ok {
		t.Fatal("rerunAge reported a rerun after a failed request")
	}
	if calls := g.rerunCalls(); len(calls) != 1 || calls[0] != 7 {
		t.Fatalf("reruns after a failed request: %v; want [7]", calls)
	}

	g.rerunErr = nil
	if err := g.RerunFailed(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if n, err := g.RunAttempt(ctx, 7); err != nil || n != 2 {
		t.Fatalf("after one successful rerun: %d, %v; want 2, nil", n, err)
	}
	if age, ok := g.rerunAge(7); !ok || age < 0 {
		t.Fatalf("rerunAge after a successful request: %v, %v", age, ok)
	}
	if err := g.RerunFailed(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if n, err := g.RunAttempt(ctx, 7); err != nil || n != 3 {
		t.Fatalf("after two successful reruns: %d, %v; want 3, nil", n, err)
	}
	calls := g.rerunCalls()
	if len(calls) != 3 {
		t.Fatalf("reruns: %v; want three", calls)
	}
	calls[0] = 99
	if again := g.rerunCalls(); again[0] != 7 {
		t.Fatalf("rerunCalls did not return a copy: %v", again)
	}

	g.rerunErrs = map[int64]error{8: fmt.Errorf("run 8 is too old to rerun")}
	if err := g.RerunFailed(ctx, 8); err == nil || err.Error() != "run 8 is too old to rerun" {
		t.Fatalf("per-run rerun failure: %v", err)
	}
	if n, err := g.RunAttempt(ctx, 8); err != nil || n != 1 {
		t.Fatalf("after a per-run rerun failure: %d, %v; want 1, nil", n, err)
	}
	if _, ok := g.rerunAge(8); ok {
		t.Fatal("rerunAge reported a rerun after a per-run rerun failure")
	}
	if calls := g.rerunCalls(); len(calls) != 4 || calls[3] != 8 {
		t.Fatalf("reruns after a per-run failure: %v; want the failed call appended", calls)
	}

	g.attemptErr = fmt.Errorf("attempt failed")
	if _, err := g.RunAttempt(ctx, 7); err == nil || err.Error() != "attempt failed" {
		t.Fatalf("failed attempt: %v", err)
	}

	g.mu.Lock()
	g.attemptErr = nil
	g.rerunAt[8] = time.Now().Add(-time.Hour)
	g.mu.Unlock()
	if age, ok := g.rerunAge(8); !ok || age < time.Hour {
		t.Fatalf("rerunAge for an hour-old rerun: %v, %v", age, ok)
	}
}

// A per-run attempt error fails only that run's RunAttempt.
func TestFakeGHPerRunAttemptError(t *testing.T) {
	ctx := context.Background()
	g := &fakeGH{attemptErrs: map[int64]error{7: fmt.Errorf("run 7 attempt failed")}}
	if _, err := g.RunAttempt(ctx, 7); err == nil || err.Error() != "run 7 attempt failed" {
		t.Fatalf("per-run attempt failure: %v", err)
	}
	if n, err := g.RunAttempt(ctx, 8); err != nil || n != 1 {
		t.Fatalf("another run's attempt: %d, %v; want 1, nil", n, err)
	}
}

func TestFakeGHCommentErrorRecordsNothing(t *testing.T) {
	ctx := context.Background()
	g := &fakeGH{}
	if _, err := g.Comment(ctx, 7, "first"); err != nil {
		t.Fatal(err)
	}
	g.commentErr = fmt.Errorf("cannot comment")
	if _, err := g.Comment(ctx, 7, "second"); err == nil || err.Error() != "cannot comment" {
		t.Fatalf("failed comment: %v", err)
	}
	cs, err := g.Comments(ctx, 7)
	if err != nil || len(cs) != 1 || cs[0].Body != "first" {
		t.Fatalf("comments = %+v, %v; want only the first", cs, err)
	}
}

func TestFakeRepoLocalBase(t *testing.T) {
	ctx := context.Background()
	r := newFakeRepo("kingpin/x")
	base := sha("base")
	if got, err := r.Resolve(ctx, "refs/heads/main"); err != nil || got != base {
		t.Fatalf("Resolve(refs/heads/main) = %q, %v; want %q", got, err, base)
	}
	// resolveErr is for origin/main, not the local branch; resolveEmpty makes
	// the local base resolve empty too.
	r.resolveErr = fmt.Errorf("resolve failed")
	if got, err := r.Resolve(ctx, "refs/heads/main"); err != nil || got != base {
		t.Fatalf("Resolve(refs/heads/main) with resolveErr = %q, %v; want %q, nil", got, err, base)
	}
	r.resolveErr = nil
	r.resolveEmpty = true
	if got, err := r.Resolve(ctx, "refs/heads/main"); err != nil || got != "" {
		t.Fatalf("Resolve(refs/heads/main) with resolveEmpty = %q, %v; want empty, nil", got, err)
	}
	r.resolveEmpty = false
	moved := sha("moved")
	r.moveLocalBase(moved)
	if got, err := r.Resolve(ctx, "refs/heads/main"); err != nil || got != moved {
		t.Fatalf("Resolve(refs/heads/main) after moveLocalBase = %q, %v; want %q", got, err, moved)
	}
	if !slices.Contains(r.localHistory, moved) {
		t.Errorf("localHistory = %v; want it to hold %q", r.localHistory, moved)
	}

	// UpdateRef with a stale old value fails and moves nothing; with the
	// right one it moves the base.
	newSHA := sha("new")
	if err := r.UpdateRef(ctx, "refs/heads/main", newSHA, base); err == nil {
		t.Fatal("UpdateRef with a stale old value succeeded")
	}
	if want := "refs/heads/main " + newSHA + " " + base; r.updateRefs[0] != want {
		t.Errorf("updateRefs[0] = %q; want %q, recording the failed call", r.updateRefs[0], want)
	}
	if got, _ := r.Resolve(ctx, "refs/heads/main"); got != moved {
		t.Errorf("Resolve after a stale UpdateRef = %q; want %q", got, moved)
	}
	if err := r.UpdateRef(ctx, "refs/heads/main", newSHA, moved); err != nil {
		t.Fatalf("UpdateRef with the right old value: %v", err)
	}
	if got, _ := r.Resolve(ctx, "refs/heads/main"); got != newSHA {
		t.Errorf("Resolve after UpdateRef = %q; want %q", got, newSHA)
	}
	if ok, err := r.IsAncestor(ctx, newSHA, "refs/heads/main"); err != nil || !ok {
		t.Errorf("IsAncestor(new local base, refs/heads/main) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := r.IsAncestor(ctx, base, "refs/heads/main"); err != nil || !ok {
		t.Errorf("IsAncestor(base, refs/heads/main) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := r.IsAncestor(ctx, sha("nope"), "refs/heads/main"); err != nil || ok {
		t.Errorf("IsAncestor(unknown, refs/heads/main) = %v, %v; want false, nil", ok, err)
	}
	r.updateRefErr = fmt.Errorf("update-ref failed")
	if err := r.UpdateRef(ctx, "refs/heads/main", sha("x"), newSHA); err == nil || err.Error() != "update-ref failed" {
		t.Errorf("UpdateRef with updateRefErr = %v; want update-ref failed", err)
	}
	if got, _ := r.Resolve(ctx, "refs/heads/main"); got != newSHA {
		t.Errorf("Resolve after a failed UpdateRef = %q; want %q", got, newSHA)
	}
	r.updateRefErr = nil
	if want := "refs/heads/main " + newSHA + " " + moved; r.updateRefs[1] != want {
		t.Errorf("updateRefs[1] = %q; want %q", r.updateRefs[1], want)
	}
	if err := r.UpdateRef(ctx, "refs/heads/other", sha("o"), sha("stale")); err != nil {
		t.Fatalf("UpdateRef of another ref: %v", err)
	}
	if got, _ := r.Resolve(ctx, "refs/heads/main"); got != newSHA {
		t.Errorf("Resolve after UpdateRef of another ref = %q; want %q", got, newSHA)
	}
	if len(r.updateRefs) != 4 {
		t.Errorf("updateRefs = %v; want the four calls, failed ones included", r.updateRefs)
	}

	// MergeFFOnly of a commit whose first parent is the local base moves the
	// base, and then commits in its history are ancestors of it.
	c, err := r.CommitTree(ctx, "tree-c", "commit c", newSHA)
	if err != nil {
		t.Fatal(err)
	}
	merge, err := r.CommitTree(ctx, "tree-m", "merge c", newSHA, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MergeFFOnly(ctx, merge); err != nil {
		t.Fatalf("MergeFFOnly(merge) = %v; want nil", err)
	}
	if got, _ := r.Resolve(ctx, "refs/heads/main"); got != merge {
		t.Errorf("Resolve after MergeFFOnly = %q; want %q", got, merge)
	}
	if ok, err := r.IsAncestor(ctx, c, "refs/heads/main"); err != nil || !ok {
		t.Errorf("IsAncestor(c, refs/heads/main) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := r.IsAncestor(ctx, newSHA, "refs/heads/main"); err != nil || !ok {
		t.Errorf("IsAncestor(previous local base, refs/heads/main) = %v, %v; want true, nil", ok, err)
	}

	// A commit whose first parent is not the local base cannot be
	// fast-forwarded to.
	notAhead, err := r.CommitTree(ctx, "tree-x", "not ahead", newSHA)
	if err != nil {
		t.Fatal(err)
	}
	err = r.MergeFFOnly(ctx, notAhead)
	if err == nil || !strings.Contains(err.Error(), "Not possible to fast-forward") {
		t.Errorf("MergeFFOnly(notAhead) = %v; want Not possible to fast-forward", err)
	}
	if got, _ := r.Resolve(ctx, "refs/heads/main"); got != merge {
		t.Errorf("Resolve after a refused MergeFFOnly = %q; want %q", got, merge)
	}
	// A commit the fake knows no parents for cannot be fast-forwarded to.
	unknown := sha("unknown")
	err = r.MergeFFOnly(ctx, unknown)
	if err == nil || !strings.Contains(err.Error(), "Not possible to fast-forward") {
		t.Errorf("MergeFFOnly(unknown) = %v; want Not possible to fast-forward", err)
	}
	r.ffOnlyErr = fmt.Errorf("ff-only failed")
	if err := r.MergeFFOnly(ctx, merge); err == nil || err.Error() != "ff-only failed" {
		t.Errorf("MergeFFOnly with ffOnlyErr = %v; want ff-only failed", err)
	}
	r.ffOnlyErr = nil
	if want := []string{merge, notAhead, unknown, merge}; !slices.Equal(r.ffOnlys, want) {
		t.Errorf("ffOnlys = %v; want %v", r.ffOnlys, want)
	}

	// ForceBranch and Worktrees record and answer as configured.
	if err := r.ForceBranch(ctx, "main", merge); err != nil {
		t.Fatalf("ForceBranch = %v; want nil", err)
	}
	if want := "main " + merge; len(r.forceBranches) != 1 || r.forceBranches[0] != want {
		t.Errorf("forceBranches = %v; want [%q]", r.forceBranches, want)
	}
	r.forceBranchErr = fmt.Errorf("branch in use")
	if err := r.ForceBranch(ctx, "main", merge); err == nil || err.Error() != "branch in use" {
		t.Errorf("ForceBranch with forceBranchErr = %v; want branch in use", err)
	}
	if len(r.forceBranches) != 2 {
		t.Errorf("forceBranches = %v; want the failed call recorded too", r.forceBranches)
	}
	r.forceBranchErr = nil
	wts := []git.Worktree{{Path: "/x", Branch: "main"}}
	r.worktrees = wts
	got, err := r.Worktrees(ctx)
	if err != nil || len(got) != 1 || got[0] != wts[0] {
		t.Errorf("Worktrees = %+v, %v; want %+v", got, err, wts)
	}
	if len(got) > 0 {
		got[0].Path = "/changed"
		if r.worktrees[0].Path != "/x" {
			t.Error("Worktrees did not return a copy")
		}
	}
	r.worktreesErr = fmt.Errorf("worktree list failed")
	if _, err := r.Worktrees(ctx); err == nil || err.Error() != "worktree list failed" {
		t.Errorf("Worktrees with worktreesErr = %v; want worktree list failed", err)
	}
	r.worktreesErr = nil

	// mergeOrigin merges the local base when nothing was fetched.
	merged := r.mergeOrigin()
	r.mu.Lock()
	subject := r.commits[len(r.commits)-1].Subject
	from := r.merges[merged]
	r.mu.Unlock()
	if want := "Merge refs/heads/main at " + merge[:10]; subject != want {
		t.Errorf("mergeOrigin subject = %q; want %q", subject, want)
	}
	if from != merge {
		t.Errorf("mergeOrigin merged %q; want the local base %q", from, merge)
	}

	// fetchCalls and pushCalls count every call, including one that fails
	// and a push that moves nothing.
	r.fetchErr = fmt.Errorf("fetch failed")
	if err := r.Fetch(ctx, "main"); err == nil {
		t.Fatal("Fetch with fetchErr succeeded")
	}
	if r.fetchCalls != 1 {
		t.Errorf("fetchCalls after a failed Fetch = %d; want 1", r.fetchCalls)
	}
	r.fetchErr = nil
	if err := r.Fetch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if r.fetchCalls != 2 {
		t.Errorf("fetchCalls after two Fetches = %d; want 2", r.fetchCalls)
	}
	if err := r.Push(ctx, "kingpin/x"); err != nil {
		t.Fatal(err)
	}
	if err := r.Push(ctx, "kingpin/x"); err != nil {
		t.Fatal(err)
	}
	if r.pushCalls != 2 {
		t.Errorf("pushCalls = %d; want 2, counting a Push that moved nothing", r.pushCalls)
	}
	if r.pushes != 1 {
		t.Errorf("pushes = %d; want 1: the second Push moved nothing", r.pushes)
	}

	// IsAncestor answers for a local base set directly, even when
	// localHistory does not hold it.
	direct := newFakeRepo("kingpin/x")
	at := sha("direct")
	direct.localBase = at
	if ok, err := direct.IsAncestor(ctx, at, "refs/heads/main"); err != nil || !ok {
		t.Errorf("IsAncestor(direct local base, refs/heads/main) = %v, %v; want true, nil", ok, err)
	}

	// The run's branch resolves to the head, branchAt while set, and fails
	// when deleted; refs/heads/main honors resolveEmpty.
	br := newFakeRepo("kingpin/x")
	bc := br.commit("feat: x")
	if got, err := br.Resolve(ctx, "refs/heads/kingpin/x"); err != nil || got != bc {
		t.Errorf("Resolve(refs/heads/kingpin/x) = %q, %v; want head %q", got, err, bc)
	}
	movedBranch := sha("moved")
	br.branchAt = movedBranch
	if got, err := br.Resolve(ctx, "refs/heads/kingpin/x"); err != nil || got != movedBranch {
		t.Errorf("Resolve(refs/heads/kingpin/x) with branchAt = %q, %v; want %q", got, err, movedBranch)
	}
	br.deleted = true
	if _, err := br.Resolve(ctx, "refs/heads/kingpin/x"); err == nil {
		t.Error("Resolve(refs/heads/kingpin/x) with deleted = true returned nil error")
	}
	br.deleted = false
	br.resolveEmpty = true
	if got, err := br.Resolve(ctx, "refs/heads/main"); err != nil || got != "" {
		t.Errorf("Resolve(refs/heads/main) with resolveEmpty = %q, %v; want empty, nil", got, err)
	}
}

func (g *fakeGH) MergeMethod(context.Context) (string, error) {
	if g.methodErr != nil {
		return "", g.methodErr
	}
	if g.method == "" {
		return github.MethodSquash, nil
	}
	return g.method, nil
}

// Merge merges as GitHub does with --match-head-commit: only while the PR's
// head on origin is head.
func (g *fakeGH) Merge(_ context.Context, n int, method, head string, deleteBranch bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.merges = append(g.merges, mergeCall{n, method, head, deleteBranch})
	for _, p := range g.prs {
		if p.Number != n {
			continue
		}
		if g.onMerge != nil {
			return g.onMerge(p)
		}
		if live := g.livePR(p); live.HeadRefOid != head {
			return fmt.Errorf("gh pr merge: Head branch was modified. Review and try the merge again")
		}
		p.State, p.MergeCommit = "MERGED", &github.Commit{Oid: mergedAs}
		return nil
	}
	return fmt.Errorf("no PR %d", n)
}

// mergeCalls returns the calls of Merge so far.
func (g *fakeGH) mergeCalls() []mergeCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]mergeCall(nil), g.merges...)
}

func (g *fakeGH) markers() map[string]int {
	g.mu.Lock()
	defer g.mu.Unlock()
	m := map[string]int{}
	re := regexp.MustCompile(`<!-- kingpin run=\S+ round=(\d+) kind=(\S+) -->`)
	for _, c := range g.comments {
		for _, mm := range re.FindAllStringSubmatch(c.Body, -1) {
			m["round="+mm[1]+" kind="+mm[2]]++
		}
	}
	return m
}

// world is everything a loop runs against, shared by the loops of one run, so
// a loop that dies and the one that resumes it see the same repository,
// GitHub and agents.
type world struct {
	t     *testing.T
	repo  *fakeRepo
	gh    *fakeGH
	root  string
	wt    string
	agent *script

	mu        sync.Mutex
	completed map[string]int // finished turns per role
	prompts   map[string][]string
	points    []string
	crashAt   int
	removed   int
	restored  int
	takeovers int
	stopProcs int
	events    []harness.Event
	notices   []notify.Notice
	// checkCalls records every check kingpin ran; checkOutcome, when set,
	// answers for it; stoppedProcs are the procs StopProc was asked to stop,
	// and stopProcErr makes StopProc return it.
	checkCalls   []checkCall
	checkOutcome func(ctx context.Context, s checkrun.Spec, head string) (checkrun.Outcome, error)
	stoppedProcs []harness.Proc
	stopProcErr  error
	// notifyErr, when set, is what Notify returns once, as a failing notify
	// command's first failure.
	notifyErr error
	// noGH leaves GitHub nil in deps(), so any GitHub call from a branch run
	// panics in the test.
	noGH bool
	// turnCost is what every finished turn costs. spent lists, per role, the
	// SessionCostUSD that each of its sessions was opened with, one per turn.
	turnCost float64
	spent    map[string][]float64
	// stream and stderr are what every turn writes to its harness's.
	stream, stderr string
	// unread, when set, is asked about each reply: with a reason, the harness
	// cannot tell the reply, and the turn finishes with the reason instead.
	unread func(role, reply string) string
}

type crashPanic struct{ point string }

func newWorld(t *testing.T) *world {
	t.Helper()
	base := t.TempDir()
	repo := newFakeRepo("kingpin/1-do-x")
	w := &world{
		t:         t,
		repo:      repo,
		root:      filepath.Join(base, "runs"),
		wt:        filepath.Join(base, "r-1-do-x"),
		completed: map[string]int{},
		prompts:   map[string][]string{},
	}
	w.gh = &fakeGH{repo: repo, issueURL: "https://github.com/o/r/issues/1",
		files: []review.File{{Path: "a.go", Additions: 3}, {Path: "b.go", Additions: 1}}}
	w.agent = &script{w: w}
	return w
}

func (w *world) deps() Deps {
	var gh GitHub = w.gh
	if w.noGH {
		gh = nil
	}
	return Deps{
		GitHub: gh,
		Git:    func(string) Git { return w.repo },
		RemoveWorktree: func(_ context.Context, _, path string) error {
			w.mu.Lock()
			w.removed++
			w.mu.Unlock()
			return os.RemoveAll(path)
		},
		DeleteBranch: func(_ context.Context, _, branch, at string) error {
			return w.repo.deleteBranch(branch, at)
		},
		MakeWorktree: func(ctx context.Context, st *run.State) (string, error) {
			if err := os.MkdirAll(st.Worktree, 0o700); err != nil {
				return "", err
			}
			return w.repo.Head(ctx)
		},
		// The worktree comes back on origin's branch, and with it the local
		// branch that the run's end deleted.
		RestoreWorktree: func(ctx context.Context, st *run.State) (string, error) {
			w.mu.Lock()
			w.restored++
			w.mu.Unlock()
			if err := os.MkdirAll(st.Worktree, 0o700); err != nil {
				return "", err
			}
			w.repo.mu.Lock()
			w.repo.deleted = false
			w.repo.mu.Unlock()
			return w.repo.Head(ctx)
		},
		Open: w.open,
		StopProc: func(p harness.Proc, _ time.Duration) error {
			w.mu.Lock()
			w.stopProcs++
			w.stoppedProcs = append(w.stoppedProcs, p)
			err := w.stopProcErr
			w.mu.Unlock()
			return err
		},
		RunCheck: w.runCheck,
		Takeover: func(context.Context, []string, string) error {
			w.mu.Lock()
			w.takeovers++
			w.mu.Unlock()
			return nil
		},
		Crash: w.crash,
		Sink: func(e harness.Event) {
			w.mu.Lock()
			w.events = append(w.events, e)
			w.mu.Unlock()
		},
		Notify: func(n notify.Notice) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.notices = append(w.notices, n)
			err := w.notifyErr
			w.notifyErr = nil
			return err
		},
	}
}

// runCheck is the fake checkrunner: it records the call, reports the fake
// process, writes a default log, and answers from checkOutcome.
func (w *world) runCheck(ctx context.Context, s checkrun.Spec) (checkrun.Outcome, error) {
	head, err := w.repo.Head(ctx)
	if err != nil {
		return checkrun.Outcome{}, err
	}
	w.mu.Lock()
	w.checkCalls = append(w.checkCalls, checkCall{Command: s.Command, Head: head, Log: s.Log, Timeout: s.Timeout})
	fn := w.checkOutcome
	w.mu.Unlock()
	if s.Started != nil {
		s.Started(harness.Proc{PID: 4242, Start: "fake"})
	}
	if err := os.WriteFile(s.Log, []byte("log of "+s.Command+"\n"), 0o600); err != nil {
		return checkrun.Outcome{}, err
	}
	if fn != nil {
		return fn(ctx, s, head)
	}
	return checkrun.Outcome{Duration: time.Second}, nil
}

// noticed returns the notices Notify was told, and forgets them.
func (w *world) noticed() []notify.Notice {
	w.mu.Lock()
	defer w.mu.Unlock()
	ns := w.notices
	w.notices = nil
	return ns
}

func (w *world) crash(point string) {
	w.mu.Lock()
	w.points = append(w.points, point)
	hit := w.crashAt > 0 && len(w.points) == w.crashAt
	w.mu.Unlock()
	if hit {
		panic(crashPanic{point})
	}
}

// newRun writes a run directory as `kingpin ship` would, without git.
func (w *world) newRun(mod func(*run.State)) *run.Dir {
	w.t.Helper()
	st := &run.State{
		ID: "r-1", Kind: run.KindShip, Created: time.Now(), Repo: filepath.Dir(w.wt), Slug: "o/r", Base: "main",
		Issue:    &run.Issue{Number: 1, URL: w.gh.issueURL, Title: "Do X"},
		Worktree: w.wt, Branch: w.repo.branch,
		Bindings: profile.Bindings{
			Lead:     profile.Binding{Name: "lead", Profile: harness.Profile{Harness: "claude", Model: "opus"}},
			Reviewer: profile.Binding{Name: "rev", Profile: harness.Profile{Harness: "pi", Model: "x/y"}},
		},
		Prompts: "default", Limits: profile.DefaultLimits, Status: run.Running, Step: StepSetup,
	}
	if mod != nil {
		mod(st)
	}
	d, err := run.Create(w.root, st.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := d.WriteFile("issue.md", []byte("# Do X\n\nhttps://github.com/o/r/issues/1\n\nMake X work.\n")); err != nil {
		w.t.Fatal(err)
	}
	if err := d.Save(st); err != nil {
		w.t.Fatal(err)
	}
	return d
}

func withSidekick(st *run.State) {
	st.Bindings.Sidekick = &profile.Binding{Name: "side", Profile: harness.Profile{Harness: "hax", Model: "m"}}
}

// branchRun makes st a run with no pull request.
func branchRun(st *run.State) {
	st.Publish = run.PublishBranch
	st.Slug = ""
	st.Origin = "ssh://git@example.org/r.git"
	st.Issue = &run.Issue{Title: "Do X", Local: true}
}

// localRun makes st a run with no remote.
func localRun(st *run.State) {
	st.Publish = run.PublishLocal
	st.Slug, st.Origin = "", ""
	st.PublishWhy = "this repository has no remote"
	st.BaseWhy = "the branch checked out in /x/r"
	st.Issue = &run.Issue{Title: "Do X", Local: true}
}

// loop runs a loop on the run until it stops, ends or crashes.
func (w *world) loop(ctx context.Context, d *run.Dir) (crashed string, err error) {
	w.t.Helper()
	defer func() {
		if r := recover(); r != nil {
			cp, ok := r.(crashPanic)
			if !ok {
				panic(r)
			}
			crashed = cp.point
		}
	}()
	l, err := New(d, w.deps())
	if err != nil {
		return "", err
	}
	// A loop that waits on something that never comes fails here, after six
	// hours of virtual time, rather than at go test's timeout.
	ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
	defer cancel()
	return "", l.Run(ctx)
}

// merge runs a merge until it finishes or panics at a crash point.
func (w *world) merge(ctx context.Context, d *run.Dir, st *run.State) (said, crashed string, err error) {
	defer func() {
		if r := recover(); r != nil {
			cp, ok := r.(crashPanic)
			if !ok {
				panic(r)
			}
			crashed = cp.point
		}
	}()
	said, err = Merge(ctx, d, st, w.deps())
	return said, crashed, err
}

func (w *world) state(d *run.Dir) *run.State {
	w.t.Helper()
	st, err := d.Load()
	if err != nil {
		w.t.Fatal(err)
	}
	return st
}

// fakeSession answers turns from the world's script.
type fakeSession struct {
	w    *world
	role string
	spec harness.Spec
	id   string
}

func (w *world) open(spec harness.Spec) (harness.Session, error) {
	s := &fakeSession{w: w, spec: spec, id: spec.ID}
	for _, e := range spec.Env {
		if r, ok := strings.CutPrefix(e, "KINGPIN_ROLE="); ok {
			s.role = r
		}
	}
	if s.id == "" {
		s.id = fmt.Sprintf("%s-%d", s.role, time.Now().UnixNano())
		if spec.OnID != nil {
			spec.OnID(s.id)
		}
	}
	w.mu.Lock()
	if w.spent == nil {
		w.spent = map[string][]float64{}
	}
	w.spent[s.role] = append(w.spent[s.role], spec.SessionCostUSD)
	w.mu.Unlock()
	return s, nil
}

func (s *fakeSession) ID() string        { return s.id }
func (s *fakeSession) Established() bool { return false }
func (s *fakeSession) ResumeArgs() []string {
	return []string{s.spec.Profile.Harness, "--resume", s.id}
}

func (s *fakeSession) Turn(ctx context.Context, prompt string, tio harness.TurnIO) (harness.Result, error) {
	if tio.Started != nil {
		tio.Started(harness.Proc{})
	}
	if tio.Stream != nil {
		_, _ = io.WriteString(tio.Stream, s.w.stream)
	}
	if tio.Stderr != nil {
		_, _ = io.WriteString(tio.Stderr, s.w.stderr)
	}
	s.w.mu.Lock()
	s.w.prompts[s.role] = append(s.w.prompts[s.role], prompt)
	s.w.mu.Unlock()
	reply, block := s.w.agent.reply(s.role, prompt)
	if block {
		<-ctx.Done()
		return harness.Result{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return harness.Result{}, err
	}
	s.spec.Sink(harness.Event{Kind: harness.KindText, Text: firstLine(reply)})
	s.w.mu.Lock()
	s.w.completed[s.role]++
	cost := s.w.turnCost
	s.w.mu.Unlock()
	why := ""
	if s.w.unread != nil {
		if why = s.w.unread(s.role, reply); why != "" {
			reply = ""
		}
	}
	return harness.Result{Text: reply, NoReply: why, Usage: harness.Usage{OutputTokens: 10, CostUSD: cost},
		SessionCostUSD: s.spec.SessionCostUSD + cost}, nil
}

// script is the agents' behavior: a lead, a sidekick and a reviewer that do
// what their prompts ask, and remember what their sessions did.
type script struct {
	w *world

	mu       sync.Mutex
	step     string // the lead's step, as its last prompt with a step named it
	asked    bool
	question string // "", "cheap" or "expensive": the lead asks one question in Clarify
	// delegate: the lead delegates the implementation once, and each piece of
	// its plan that kingpin asks it to brief. Without it, the lead keeps each
	// piece kingpin asks for.
	delegate bool
	gave     bool
	// work is who does each piece of the lead's plan; default: the sidekick
	// gets X when delegate is set, and the lead keeps the rest.
	work []status.Piece
	// round -> findings the reviewer reports in that round; default: one med
	// finding in round 1 and none after.
	findings map[int][]review.Finding
	// files are the paths from the last prompt's file list, which the
	// reviewer's coverage names.
	files []string
	// ledger is the previous findings from the last prompt's Ledger pass,
	// which a correction prompt does not name.
	ledger []review.Ledger
	// round -> the untested paths the reviewer lists in that round; default:
	// none.
	untested map[int][]review.Untested
	// round -> the changes in behavior the reviewer lists in that round; default: none.
	behaviors map[int][]review.Behavior
	// bodyAt maps the round of each review to the PR body when it ran.
	bodyAt   map[int]string
	round    int
	fixRound string
	// describe: the lead's fix of a review's findings corrects the pull
	// request's description too, as a fix that changed what it says.
	describe bool
	// override replaces the script for one role's replies when it returns ok.
	override func(role, prompt string) (reply string, block, ok bool)
}

func reply(text string, v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return text + "\n\n```json\n" + string(b) + "\n```"
}

var (
	purposeRE  = regexp.MustCompile(`(?:It was for|Your turn (?:was|is) for): ([^\n]+)`)
	roundRE    = regexp.MustCompile(`round (\d+)`)
	idRE       = regexp.MustCompile(`R\d+-F\d+`)
	checkRE    = regexp.MustCompile(`(?m)^- (\S+) \((?:fail|cancel)\)`)
	askRE      = regexp.MustCompile(`## Next: piece (\d+) of your plan`)
	fileLineRE = regexp.MustCompile(`(?m)^- (.+) \(\+\d+/-\d+\)$`)
)

func (sc *script) reply(role, prompt string) (string, bool) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if role == profile.Lead {
		sc.noteStep(prompt)
	}
	if role == profile.Reviewer {
		sc.rememberPrompt(prompt)
	}
	if sc.override != nil {
		if r, block, ok := sc.override(role, prompt); ok {
			return r, block
		}
	}
	switch role {
	case profile.Lead:
		return sc.lead(prompt), false
	case profile.Sidekick:
		c := sc.w.repo.commit("feat: the sidekick's part")
		return reply("Done: implemented the part, ran go test ./...", status.ReportStatus{
			Status: "done", Commits: []string{c[:10]}, Verified: []status.Verification{{What: "tests", How: "go test ./... printed ok"}},
		}), false
	case profile.Reviewer:
		return sc.reviewer(prompt), false
	}
	panic("unknown role " + role)
}

// noteStep records the lead's step from a prompt that names one, as a lead
// remembers it from its session's context.
func (sc *script) noteStep(prompt string) {
	text := prompt
	if m := purposeRE.FindStringSubmatch(prompt); m != nil {
		text = m[1] + "\n" + prompt
	}
	for _, s := range []string{"Step: Clarify", "Clarify:", "Step: Implement", "Implement:", "Step: fix the review's findings", "findings (",
		"Step: do what a person asked", "Step: merge origin/main in", "Step: merge refs/heads/main in", "fix what round", "merge origin/main in to resolve",
		"Step: fix failing checks", "failing checks (", "the failing checks and the conflict"} {
		if strings.Contains(text, s) {
			sc.step = s
			return
		}
	}
}

func (sc *script) lead(prompt string) string {
	text := prompt
	if m := purposeRE.FindStringSubmatch(prompt); m != nil {
		text = m[1] + "\n" + prompt
	}
	switch sc.step {
	case "Step: Clarify", "Clarify:":
		if sc.question != "" && !sc.asked {
			sc.asked = true
			return reply("I need one decision.", status.QuestionsStatus{Status: "questions", Questions: []status.Question{
				{Question: "Which way?", Options: []string{"a", "b"}, Recommendation: "a", Cost: sc.question, Why: "a rewrite"},
			}})
		}
		work := sc.work
		if work == nil {
			work = []status.Piece{{Piece: "X in a.go", By: status.ByLead, Why: "a one-line change"}}
			if sc.delegate {
				work = []status.Piece{{Piece: "X in a.go, with its test", By: status.BySidekick},
					{Piece: "the doc line", By: status.ByLead, Why: "one line"}}
			}
		}
		// The split goes in every plan: without a sidekick, kingpin drops it.
		return reply("The plan: make X work, with a test.", status.ReadyStatus{Status: "ready", Work: work,
			Decisions: []status.Decision{{Decision: "keep the API", Why: "callers depend on it"}}})
	case "Step: Implement", "Implement:":
		if m := askRE.FindStringSubmatch(prompt); m != nil {
			if !sc.delegate {
				return reply("I keep piece "+m[1]+".", status.KeepStatus{Status: "keep", Why: "a one-line change"})
			}
			sc.gave = true
			return reply("Brief: implement piece "+m[1]+" in a.go, with a test; `go test ./...` must pass.", map[string]string{"status": "delegate"})
		}
		if sc.delegate && !sc.gave {
			sc.gave = true
			return reply("Brief: implement X in a.go, with a test; `go test ./...` must pass.", map[string]string{"status": "delegate"})
		}
		if !sc.delegate {
			sc.w.repo.commit("feat: implement X")
		}
		cs := sc.w.repo.shas()
		return reply("Done.", status.DoneStatus{Status: "done", Title: "feat: X", Summary: "Makes X work.",
			Requirements: []status.Requirement{{Requirement: "X works", Commits: cs, Test: "TestX"}},
			CodePaths:    new(3), Untested: []status.Untested{}})
	case "Step: fix the review's findings", "findings (", "Step: do what a person asked", "Step: merge origin/main in", "Step: merge refs/heads/main in", "fix what round", "merge origin/main in to resolve":
		if r := roundRE.FindStringSubmatch(text); r != nil {
			sc.fixRound = r[1]
		}
		c := sc.w.repo.commit("fix: round " + sc.fixRound)
		var fixes []status.Fix
		seen := map[string]bool{}
		block := prompt
		if i := strings.Index(prompt, "block the merge:"); i >= 0 {
			block = prompt[i:]
			if j := strings.Index(block, "\n\n"+"These findings rank below"); j >= 0 {
				block = block[:j]
			}
		}
		ids := idRE.FindAllString(block, -1)
		if i := strings.Index(prompt, "findings for you to fix"); i >= 0 {
			// The findings a person picked: up to the list of those the
			// person left alone, or to the rules.
			picked := prompt[i:]
			if j := strings.Index(picked, "\n\n- Check each finding"); j >= 0 {
				picked = picked[:j]
			}
			if j := strings.Index(picked, "The person left these"); j >= 0 {
				picked = picked[:j]
			}
			ids = idRE.FindAllString(picked, -1)
		}
		if m := purposeRE.FindStringSubmatch(prompt); m != nil && (strings.Contains(m[1], "findings (") || strings.Contains(m[1], " left (")) {
			ids = idRE.FindAllString(m[1], -1)
		}
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				fixes = append(fixes, status.Fix{Item: id, Commit: c[:10]})
			}
		}
		for _, m := range checkRE.FindAllStringSubmatch(prompt, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				fixes = append(fixes, status.Fix{Item: m[1], Commit: c[:10]})
			}
		}
		fixes = append(fixes, sc.extras(text)...)
		fs := status.FixedStatus{Status: "fixed", Fixes: fixes}
		if sc.describe {
			fs.Summary = "Makes X work, and round " + sc.fixRound + "'s fix."
		}
		return reply("Fixed.", fs)
	case "Step: fix failing checks", "failing checks (", "the failing checks and the conflict":
		c := sc.w.repo.commit(fmt.Sprintf("fix: checks %d", len(sc.w.repo.shas())))
		var fixes []status.Fix
		names := map[string]bool{}
		for _, m := range checkRE.FindAllStringSubmatch(prompt, -1) {
			names[m[1]] = true
		}
		if m := purposeRE.FindStringSubmatch(prompt); m != nil {
			if i := strings.Index(m[1], "("); i >= 0 {
				for _, n := range strings.Split(strings.TrimSuffix(strings.Split(m[1][i+1:], ")")[0], ")"), ", ") {
					names[n] = true
				}
			}
		}
		delete(names, ItemConflict)
		for n := range names {
			fixes = append(fixes, status.Fix{Item: n, Commit: c[:10]})
		}
		fixes = append(fixes, sc.extras(text)...)
		return reply("Fixed the build.", status.FixedStatus{Status: "fixed", Fixes: fixes})
	}
	panic("the fake lead cannot tell its step from: " + prompt)
}

// extras answers for a person's request and for a conflict with the base
// branch, when a fix's prompt, or its purpose, names them: the request with a
// commit of its own, the conflict with a merge of origin/main.
func (sc *script) extras(text string) []status.Fix {
	var fixes []status.Fix
	if strings.Contains(text, "asked you for this:") || strings.Contains(text, ItemRequest+", ") || strings.Contains(text, ", "+ItemRequest+")") {
		c := sc.w.repo.commit("fix: what the person asked, round " + sc.fixRound)
		fixes = append(fixes, status.Fix{Item: ItemRequest, Commit: c[:10]})
	}
	if strings.Contains(text, "kingpin has fetched") || strings.Contains(text, "git merge refs/heads/") || strings.Contains(text, "("+ItemConflict+")") || strings.Contains(text, ", "+ItemConflict+")") {
		fixes = append(fixes, status.Fix{Item: ItemConflict, Commit: sc.w.repo.mergeOrigin()[:10]})
	}
	return fixes
}

// rememberPrompt reads the files and the Ledger findings from a prompt's
// section, which a correction prompt or a continuation does not have.
func (sc *script) rememberPrompt(prompt string) {
	i := strings.Index(prompt, "## What you review")
	if i < 0 {
		return
	}
	section := prompt[i:]
	if j := strings.Index(section, "\n## "); j >= 0 {
		section = section[:j]
	}
	sc.files = nil
	for _, m := range fileLineRE.FindAllStringSubmatch(section, -1) {
		sc.files = append(sc.files, m[1])
	}
	sc.ledger = nil
	round := sc.round
	if m := roundRE.FindStringSubmatch(prompt); m != nil {
		round, _ = strconv.Atoi(m[1])
	}
	if j := strings.Index(prompt, "**Ledger.**"); j >= 0 {
		seen := map[string]bool{}
		for _, id := range idRE.FindAllString(prompt[j:], -1) {
			if !seen[id] && !strings.Contains(id, fmt.Sprintf("R%d-", round)) {
				seen[id] = true
				sc.ledger = append(sc.ledger, review.Ledger{ID: id, State: review.StateFixed})
			}
		}
	}
}

func (sc *script) reviewer(prompt string) string {
	if m := roundRE.FindStringSubmatch(prompt); m != nil {
		sc.round, _ = strconv.Atoi(m[1])
	}
	if sc.bodyAt == nil {
		sc.bodyAt = map[int]string{}
	}
	sc.bodyAt[sc.round] = sc.w.gh.firstBody()
	findings, ok := sc.findings[sc.round]
	if !ok && sc.round == 1 {
		findings = []review.Finding{{Severity: "med", Path: "a.go", Line: 3, What: "nil map write", Trigger: "empty input", Consequence: "panic"}}
	}
	per := map[string]int{}
	for _, f := range findings {
		per[f.Path]++
	}
	cov := []review.Coverage{}
	for _, path := range sc.files {
		cov = append(cov, review.Coverage{Path: path, Findings: per[path]})
	}
	n, z := 3, 0
	untested := sc.untested[sc.round]
	if untested == nil {
		untested = []review.Untested{}
	}
	behaviors := sc.behaviors[sc.round]
	if behaviors == nil {
		behaviors = []review.Behavior{}
	}
	rev := review.Reviewed{Status: "reviewed", Findings: findings, Coverage: cov, ClaimsChecked: &n, ClaimsWrong: &z, CodePaths: &n, Untested: untested, Behaviors: behaviors}
	for _, l := range sc.ledger {
		rev.Previous = append(rev.Previous, review.Ledger{ID: l.ID, State: review.StateFixed})
	}
	if rev.Findings == nil {
		rev.Findings = []review.Finding{}
	}
	return reply("Reviewed every hunk.", rev)
}

// passing is a CI check that runs for a minute after each push and passes.
func passing(_ string, since time.Duration) []review.CheckRun {
	if since < time.Minute {
		return []review.CheckRun{{Name: "ci", Bucket: review.BucketPending}}
	}
	return []review.CheckRun{{Name: "ci", Bucket: review.BucketPass}}
}
