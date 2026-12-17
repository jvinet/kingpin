package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/run"
)

// publishUsage is --publish on ship.
const publishUsage = "How to publish: pr or branch (default: from origin)"

// way is how a new run publishes, why, and origin's URL as configured.
type way struct{ publish, why, origin string }

// usageErr is an error in what the person typed: the command reports it as a
// usage error (exit 2), not a failure.
type usageErr struct{ msg string }

func (e usageErr) Error() string { return e.msg }

// errNoOrigin refuses a repository with no origin.
var errNoOrigin = errors.New("this repository has no origin: kingpin pushes the run's branch to origin, and runs without a remote are not built yet")

// readOrigin returns origin's URL as configured and as git uses it, or
// errNoOrigin.
func readOrigin(ctx context.Context, primary string) (configured, effective string, err error) {
	configured, effective, err = git.Repo{Dir: primary}.OriginURLs(ctx)
	if err != nil {
		return "", "", err
	}
	if configured == "" && effective == "" {
		return "", "", errNoOrigin
	}
	return configured, effective, nil
}

// ghHostErr is onGitHub's error when gh fails to answer about host; its
// message names the host kingpin asked gh about.
type ghHostErr struct {
	host string
	err  error
}

func (e ghHostErr) Error() string {
	return fmt.Sprintf("asking gh whether it has an account for %s, origin's host: %v", e.host, e.err)
}

func (e ghHostErr) Unwrap() error { return e.err }

// onGitHub reports whether origin is on GitHub: either form names
// github.com, or a host that gh has an account for. kingpin asks gh about a
// host only when gh is on PATH, and never about github.com.
func onGitHub(ctx context.Context, configured, effective string) (bool, error) {
	var hosts []string
	for _, form := range []string{configured, effective} {
		h := github.HostOf(form)
		if h == "" || hosts != nil && contains(hosts, h) {
			continue
		}
		if h == "github.com" {
			return true, nil
		}
		hosts = append(hosts, h)
	}
	if _, err := exec.LookPath("gh"); err != nil {
		return false, nil
	}
	for _, host := range hosts {
		ok, err := github.HasAccount(ctx, host)
		if err != nil {
			return false, ghHostErr{host: host, err: err}
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// shipWay chooses how a new ship run publishes, from --publish (flag, "" when
// not given) and origin.
func shipWay(ctx context.Context, primary, flag string) (way, error) {
	if flag != "" && flag != "pr" && flag != "branch" {
		if flag == "local" {
			return way{}, usageErr{msg: "--publish takes pr or branch: a run with no remote is not built yet"}
		}
		return way{}, usageErr{msg: fmt.Sprintf("--publish takes pr or branch, not %q", flag)}
	}
	configured, effective, err := readOrigin(ctx, primary)
	if err != nil {
		return way{}, err
	}
	if flag == "branch" {
		return way{run.PublishBranch, "--publish branch chose it", configured}, nil
	}
	on, err := onGitHub(ctx, configured, effective)
	if err != nil {
		return way{}, fmt.Errorf("%w; --publish pr or --publish branch chooses how the run publishes instead", err)
	}
	if flag == "pr" && !on {
		return way{}, usageErr{msg: fmt.Sprintf("--publish pr opens a pull request on GitHub, and origin (%s) is not on GitHub", configured)}
	}
	if on {
		if _, err := exec.LookPath("gh"); err != nil {
			return way{}, fmt.Errorf("origin (%s) is on GitHub, and gh is not on PATH: install gh and sign in with gh auth login, or run with --publish branch for a run with no pull request", configured)
		}
		why := fmt.Sprintf("origin (%s) is on GitHub", configured)
		if flag == "pr" {
			why = "--publish pr chose it"
		}
		return way{run.PublishPR, why, configured}, nil
	}
	return way{run.PublishBranch, fmt.Sprintf("origin (%s) is not on GitHub", configured), configured}, nil
}

// contains reports whether s holds x.
func contains(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}
