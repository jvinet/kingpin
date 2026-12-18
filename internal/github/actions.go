package github

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var actionsJobLink = regexp.MustCompile(`^https://[^/]+/([^/]+/[^/]+)/actions/runs/(\d+)/jobs?/(\d+)/?(?:[?#].*)?$`)

// ActionsRun returns the ID of the GitHub Actions workflow run that a check's
// link names, when the link is an Actions job of the repository slug
// (owner/name): https://<host>/<owner>/<name>/actions/runs/<run-id>/job/<job-id>.
// gh pr checks gives that form; the browser's form, .../jobs/<n>, and a query
// or fragment after the job ID are accepted too. The host is not checked: a
// Client knows only its slug. The owner and name are compared without regard
// to case. Any other link, such as another app's check run, a commit status,
// a workflow run with no job, or a job in another repository, returns false.
func ActionsRun(link, slug string) (int64, bool) {
	m := actionsJobLink.FindStringSubmatch(link)
	if len(m) != 4 || !strings.EqualFold(m[1], slug) {
		return 0, false
	}
	runID, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil || runID == 0 {
		return 0, false
	}
	return runID, true
}

// RunAttempt returns the attempt of a workflow run: 1 for its first run, and
// one more each time it is run again.
func (c *Client) RunAttempt(ctx context.Context, runID int64) (int, error) {
	out, err := gh(ctx, "", "run", "view", strconv.FormatInt(runID, 10), "--repo", c.Slug, "--json", "attempt")
	if err != nil {
		return 0, err
	}
	var v struct {
		Attempt int `json:"attempt"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return 0, fmt.Errorf("gh run view %d: %w", runID, err)
	}
	if v.Attempt < 1 {
		return 0, fmt.Errorf("gh run view %d printed no attempt: %q", runID, out)
	}
	return v.Attempt, nil
}

// RerunFailed asks GitHub to run a workflow run's failed jobs again, with the
// jobs that depend on them, on the run's own commit and workflow file.
func (c *Client) RerunFailed(ctx context.Context, runID int64) error {
	_, err := gh(ctx, "", "run", "rerun", strconv.FormatInt(runID, 10), "--failed", "--repo", c.Slug)
	return err
}
