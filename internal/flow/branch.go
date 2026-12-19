package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/run"
)

// descriptionPath is the path of the description file of a run with no pull
// request.
func (l *Loop) descriptionPath() string { return l.Dir.File(run.DescriptionFile) }

// writeDescription writes body to description.md, unless the file already
// holds it. It says whether it wrote the file. The body is never escaped for
// GitHub: a worker reads the file as it is.
func (l *Loop) writeDescription(body string) (bool, error) {
	old, err := os.ReadFile(l.descriptionPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err == nil && string(old) == body {
		return false, nil
	}
	l.crash("describe:before")
	if err := l.Dir.WriteFile(run.DescriptionFile, []byte(body)); err != nil {
		return false, err
	}
	l.crash("describe:after")
	return true, nil
}

// syncDescription writes the run's description. A review run of a branch
// writes the body of issue.md with the decisions; a PR review run writes
// nothing. A ship run writes its description when Publish has written it
// before: before Done and Round are set there is nothing to write.
func (l *Loop) syncDescription() error {
	if l.st.Kind == run.KindReview {
		if !l.st.NoPR() {
			return nil // a PR review run's description is the PR's own
		}
		body, err := l.reviewDescription()
		if err != nil {
			return err
		}
		_, err = l.writeDescription(body)
		return err
	}
	if l.st.Done == nil || l.st.Round == 0 {
		return nil
	}
	_, err := l.writeDescription(l.prBody())
	return err
}

// reviewDescription is the description of a review run of a branch: the
// body of issue.md, below its title line, with the run's decisions after
// it. It is what the branch is for, as a person wrote it or as its commits
// say, so no fix rewrites it: only a decision changes it.
func (l *Loop) reviewDescription() (string, error) {
	b, err := l.Dir.ReadFile("issue.md")
	if err != nil {
		return "", err
	}
	_, body, _ := strings.Cut(strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n")), "\n")
	body = strings.TrimSpace(body)
	section := DecisionsSection(l.st.Decisions)
	switch {
	case body == "" && section == "":
		return "", nil
	case body == "":
		return section + "\n", nil
	case section == "":
		return body + "\n", nil
	}
	return body + "\n\n" + section + "\n", nil
}

// recordOnce writes a round's comment in the run directory unless a file
// there already carries its marker.
func (l *Loop) recordOnce(round int, kind, body string) error {
	dir := l.Dir.CommentsDir(round)
	ents, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return stopf("recording the %s comment for round %d in %s: %v", kind, round, dir, err)
	}
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		text, err := os.ReadFile(path)
		if err != nil {
			return stopf("recording the %s comment for round %d in %s: %v", kind, round, path, err)
		}
		if review.HasMarker(string(text), l.st.ID, round, kind) {
			l.info("the %s comment for round %d is already recorded: %s", kind, round, path)
			return nil
		}
	}
	name := filepath.Join("rounds", strconv.Itoa(round), "comments", kind+".md")
	path := l.Dir.File(name)
	l.crash("comment:before")
	if err := l.Dir.WriteFile(name, []byte(body)); err != nil {
		return stopf("recording the %s comment for round %d in %s: %v", kind, round, path, err)
	}
	l.crash("comment:after")
	l.event(harness.Event{Kind: KindComment, Text: path})
	return nil
}

// publishBranch publishes a run that opens no pull request: it writes the
// description file, records that the checks step is next, and logs where the
// branch and its description are. A local run logs that its branch holds the
// work, with no remote.
func (l *Loop) publishBranch() error {
	path := l.descriptionPath()
	if _, err := l.writeDescription(l.prBody()); err != nil {
		return stopf("writing the description %s: %v", path, err)
	}
	if l.st.Round == 0 {
		l.st.Round = 1
	}
	l.st.Step = StepChecks
	if err := l.save(); err != nil {
		return err
	}
	if l.st.Local() {
		l.event(harness.Event{Kind: KindPublish, Text: fmt.Sprintf("%s (local) holds the work, with no remote; its description is %s", l.st.Branch, path)})
		return nil
	}
	l.event(harness.Event{Kind: KindPR, Text: fmt.Sprintf("%s is on origin, with no pull request; its description is %s", l.st.Branch, path)})
	return nil
}

// branchConflict reports whether the pushed commit merges into the base
// branch as origin has it now, with no wait: it fetches the base branch,
// resolves it, and asks git whether the pushed commit merges into it. A local
// run fetches nothing and resolves the local base branch. It returns the
// commit the lead must merge in, or "" when the merge is clean.
func (l *Loop) branchConflict(ctx context.Context) (string, error) {
	g := l.deps.Git(l.st.Repo)
	if !l.st.Local() {
		if err := g.Fetch(ctx, l.st.Base); err != nil {
			return "", stopf("fetching %s to check that %s merges into it: %v", l.st.Base, l.prURL(), err)
		}
	}
	base, err := g.Resolve(ctx, l.baseRef())
	if err != nil || base == "" {
		if l.st.Local() {
			return "", stopf("%s names no commit: %v", l.baseRef(), err)
		}
		return "", stopf("%s names no commit after a fetch: %v", l.baseRef(), err)
	}
	_, clean, err := g.MergeTree(ctx, base, l.st.Pushed)
	if err != nil {
		return "", stopf("checking whether %s merges into %s: %v", l.prURL(), l.st.Base, err)
	}
	if clean {
		return "", nil
	}
	return base, nil
}

// readChecks returns the checks on the run: none for a run with no pull
// request, and GitHub's checks otherwise, with the base branch's .kingpin.yaml
// checks when they are for the published commit.
func (l *Loop) readChecks(ctx context.Context) ([]review.CheckRun, error) {
	var checks []review.CheckRun
	if !l.st.NoPR() {
		var err error
		checks, err = l.deps.GitHub.Checks(ctx, l.st.PR.Number)
		if err != nil {
			return nil, err
		}
	}
	checks = append(checks, l.localResults()...)
	return checks, nil
}
