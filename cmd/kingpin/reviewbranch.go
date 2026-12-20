package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
)

// prLike reports whether arg reads as a pull request: a number, with or
// without '#', or a URL.
func prLike(arg string) bool {
	if strings.Contains(arg, "://") {
		return true
	}
	n, err := strconv.Atoi(strings.TrimPrefix(arg, "#"))
	return err == nil && n > 0
}

// reviewBranch builds a review run of a branch, in a run with no pull request,
// checking the branch, the base and the commits before it makes the run.
func reviewBranch(ctx context.Context, primary string, w way, name, flagBase, flagFile string,
	bindings profile.Bindings, prompts string, limits profile.Limits, unattended bool,
	worktree string) (flow.BranchReviewInput, error) {
	repo := git.Repo{Dir: primary}
	local := w.publish == run.PublishLocal

	// The branch exists.
	var head string
	if local {
		if !repo.BranchExists(ctx, name) {
			switch {
			case prLike(name):
				return flow.BranchReviewInput{}, fmt.Errorf("%s names no branch, and a run in this repository has no pull requests (%s): kingpin review takes a branch's name here", name, w.why)
			default:
				return flow.BranchReviewInput{}, fmt.Errorf("%s names no branch in this repository: git branch lists them", name)
			}
		}
	} else {
		var err error
		head, err = repo.RemoteSHA(ctx, name)
		if err != nil {
			return flow.BranchReviewInput{}, fmt.Errorf("asking origin for its branch %s: %w", name, err)
		}
		if head == "" {
			switch {
			case prLike(name):
				return flow.BranchReviewInput{}, fmt.Errorf("origin has no branch %s, and a run in this repository has no pull requests (%s): kingpin review takes the name of a branch on origin here", name, w.why)
			default:
				return flow.BranchReviewInput{}, fmt.Errorf("origin has no branch %s: git ls-remote --heads origin lists origin's branches", name)
			}
		}
	}

	// Not checked out elsewhere, before the base can default to the branch.
	dir, err := repo.CheckedOut(ctx, name)
	if err != nil {
		return flow.BranchReviewInput{}, err
	}
	if dir != "" {
		return flow.BranchReviewInput{}, fmt.Errorf("the branch %s is checked out in %s, and git allows a branch in one worktree only: switch that worktree to another branch, then run kingpin review again", name, dir)
	}

	// The base.
	var base, why string
	if local {
		base, why, err = localBase(ctx, primary, flagBase)
		if err != nil {
			return flow.BranchReviewInput{}, err
		}
	} else {
		base = flagBase
		if base == "" {
			base, err = repo.RemoteHead(ctx)
			if err != nil {
				return flow.BranchReviewInput{}, err
			}
			if base == "" {
				return flow.BranchReviewInput{}, fmt.Errorf("origin (%s) has no HEAD to name its default branch: name the base branch with --base", w.origin)
			}
		}
	}

	// Commits past the base.
	var from, to string
	if local {
		from, to = "refs/heads/"+base, "refs/heads/"+name
	} else {
		if err := repo.Fetch(ctx, base); err != nil {
			return flow.BranchReviewInput{}, fmt.Errorf("fetching %s from origin: %w", base, err)
		}
		if err := repo.Fetch(ctx, name); err != nil {
			return flow.BranchReviewInput{}, fmt.Errorf("fetching %s from origin: %w", name, err)
		}
		from, to = "refs/remotes/origin/"+base, "refs/remotes/origin/"+name
	}
	n, err := repo.Ahead(ctx, from, to)
	if err != nil {
		return flow.BranchReviewInput{}, err
	}
	if n == 0 {
		if local {
			return flow.BranchReviewInput{}, fmt.Errorf("%s has no commits past %s: there is nothing to review", name, base)
		}
		return flow.BranchReviewInput{}, fmt.Errorf("origin's %s has no commits past origin's %s: there is nothing to review", name, base)
	}

	// The head.
	head, err = repo.Resolve(ctx, to)
	if err != nil {
		return flow.BranchReviewInput{}, err
	}

	// A branch run makes its worktree on the local branch of the same name when
	// there is one (makeWorktree), so that branch must be at origin's head.
	if !local && repo.BranchExists(ctx, name) {
		mine, err := repo.Resolve(ctx, "refs/heads/"+name)
		if err != nil {
			return flow.BranchReviewInput{}, err
		}
		if mine != head {
			return flow.BranchReviewInput{}, fmt.Errorf("the local branch %[1]s is at %[2]s and origin's is at %[3]s, and a review of origin's branch makes its worktree on the local one: when the local branch is behind, git fetch origin %[1]s:%[1]s moves it to origin's; when origin's is behind, git push origin %[1]s publishes the local commits; otherwise reconcile the two. Then run kingpin review again", name, shortSHA(mine), shortSHA(head))
		}
	}

	if err := repo.CanWriteTree(ctx); err != nil {
		return flow.BranchReviewInput{}, err
	}

	// The description.
	var title, body string
	if flagFile != "" {
		text, err := readInput(flagFile)
		if err != nil {
			return flow.BranchReviewInput{}, fmt.Errorf("%s: %w", flagFile, err)
		}
		issue, err := flow.ParseLocalIssue(text, false)
		if err != nil {
			return flow.BranchReviewInput{}, fmt.Errorf("%s: %w", flagFile, err)
		}
		title, body = issue.Title, issue.Body
	} else {
		msgs, err := repo.Messages(ctx, from, to)
		if err != nil {
			return flow.BranchReviewInput{}, err
		}
		title, body = name, flow.BranchCommits(name, msgs)
	}

	return flow.BranchReviewInput{
		Root: run.Root(), Primary: primary, Branch: name, Head: head,
		Base: base, BaseWhy: why,
		Publish: w.publish, PublishWhy: w.why, Origin: w.origin,
		Title: title, Body: body,
		Bindings: bindings, Prompts: prompts, Limits: limits, Unattended: unattended,
		Worktree: worktree, Now: time.Now(),
	}, nil
}
