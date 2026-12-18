package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/jvinet/kingpin/internal/git"
	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/run"
)

// publishUsage is --publish on ship.
const publishUsage = "How to publish: pr, branch or local (default: from origin)"

// way is how a new run publishes, why, and origin's URL as configured.
type way struct{ publish, why, origin string }

// usageErr is an error in what the person typed: the command reports it as a
// usage error (exit 2), not a failure.
type usageErr struct{ msg string }

func (e usageErr) Error() string { return e.msg }

// errNoOrigin is readOrigin's error when the repository has no origin.
var errNoOrigin = errors.New("this repository has no origin")

// redactURL removes the credentials from a URL with a scheme: all of an
// http(s) URL's userinfo, whose user field can itself be a token, and another
// scheme's password, keeping its user (ssh://git@host stays as it is). A URL
// with no scheme, scp-like or a path, is returned as it is.
func redactURL(u string) string {
	i := strings.Index(u, "://")
	if i <= 0 {
		return u
	}
	for j := 0; j < i; j++ {
		b := u[j]
		if (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && (b < '0' || b > '9') && b != '+' && b != '-' && b != '.' {
			return u
		}
	}
	rest := u[i+3:]
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	authority, tail := rest[:end], rest[end:]
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return u
	}
	userinfo, host := authority[:at], authority[at+1:]
	scheme := strings.ToLower(u[:i])
	if scheme == "http" || scheme == "https" {
		return u[:i+3] + host + tail
	}
	colon := strings.IndexByte(userinfo, ':')
	if colon < 0 {
		return u
	}
	user := userinfo[:colon]
	if user == "" {
		return u[:i+3] + host + tail
	}
	return u[:i+3] + user + "@" + host + tail
}

// readOrigin returns origin's URL as configured and as git uses it, each
// with its credentials removed (redactURL), or errNoOrigin.
func readOrigin(ctx context.Context, primary string) (configured, effective string, err error) {
	configured, effective, err = git.Repo{Dir: primary}.OriginURLs(ctx)
	if err != nil {
		return "", "", err
	}
	if configured == "" && effective == "" {
		return "", "", errNoOrigin
	}
	return redactURL(configured), redactURL(effective), nil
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

// originHosts returns the hosts of configured and effective, in order, with
// each read as gh reads it (github.ResolveHost), skipping empty ones and
// repeats.
func originHosts(ctx context.Context, configured, effective string) []string {
	var hosts []string
	for _, form := range []string{configured, effective} {
		h := github.ResolveHost(ctx, form)
		if h == "" || contains(hosts, h) {
			continue
		}
		hosts = append(hosts, h)
	}
	return hosts
}

// onGitHub reports whether origin is on GitHub: either form names github.com,
// or a host gh has an account for, each form's host read as gh reads it
// (github.ResolveHost). It decides from origin alone: gh repo view would
// answer about whichever of the checkout's remotes gh picks. kingpin asks gh
// only when gh is on PATH, never about github.com, and never about an origin
// that names no host.
func onGitHub(ctx context.Context, configured, effective string) (bool, error) {
	hosts := originHosts(ctx, configured, effective)
	for _, host := range hosts {
		if host == "github.com" {
			return true, nil
		}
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

// unaskedHost is origin's host when onGitHub could not ask gh about it,
// because gh is not on PATH: kingpin does not know whether it is a GitHub
// host. The host is resolved as onGitHub resolves it. It is empty when gh is
// on PATH or origin names no host. Call it only once onGitHub has said false,
// so no form names github.com.
func unaskedHost(ctx context.Context, configured, effective string) string {
	if _, err := exec.LookPath("gh"); err == nil {
		return ""
	}
	if hosts := originHosts(ctx, configured, effective); len(hosts) > 0 {
		return hosts[0]
	}
	return ""
}

// shipWay chooses how a new ship run publishes, from --publish (flag, "" when
// not given) and origin.
func shipWay(ctx context.Context, primary, flag string) (way, error) {
	if flag != "" && flag != "pr" && flag != "branch" && flag != "local" {
		return way{}, usageErr{msg: fmt.Sprintf("--publish takes pr, branch or local, not %q", flag)}
	}
	if flag == "local" {
		return way{run.PublishLocal, "--publish local chose it", ""}, nil
	}
	configured, effective, err := readOrigin(ctx, primary)
	if err != nil {
		if errors.Is(err, errNoOrigin) {
			if flag == "pr" || flag == "branch" {
				return way{}, usageErr{msg: fmt.Sprintf("--publish %s pushes the branch to origin, and this repository has no origin: leave --publish out, or pass --publish local, for a run that keeps its work in this repository", flag)}
			}
			return way{run.PublishLocal, noOriginWhy(ctx, primary), ""}, nil
		}
		return way{}, err
	}
	if flag == "branch" {
		return way{run.PublishBranch, "--publish branch chose it", configured}, nil
	}
	on, err := onGitHub(ctx, configured, effective)
	if err != nil {
		if flag == "pr" {
			// gh cannot say whether origin's host is a GitHub it has an account
			// for: the person's --publish pr decides, as the flag promises.
			return way{run.PublishPR, "--publish pr chose it", configured}, nil
		}
		return way{}, fmt.Errorf("%w; --publish pr or --publish branch chooses how the run publishes instead", err)
	}
	if flag == "pr" && !on {
		if host := unaskedHost(ctx, configured, effective); host != "" {
			return way{}, usageErr{msg: fmt.Sprintf("--publish pr opens a pull request through gh, and gh is not on PATH to ask whether origin's host, %s, is a GitHub host: install gh and sign in with gh auth login --hostname %s", host, host)}
		}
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
	if host := unaskedHost(ctx, configured, effective); host != "" {
		why := fmt.Sprintf("origin (%s) is not on github.com, and gh is not on PATH to ask whether %s is a GitHub host: with gh signed in to it (gh auth login --hostname %s), a new run opens a pull request", configured, host, host)
		return way{run.PublishBranch, why, configured}, nil
	}
	return way{run.PublishBranch, fmt.Sprintf("origin (%s) is not on GitHub", configured), configured}, nil
}

// noOriginWhy says why a repository with no origin makes a local run. It names
// the repository's other remotes, if any, since kingpin pushes to origin
// only.
func noOriginWhy(ctx context.Context, primary string) string {
	remotes, err := git.Repo{Dir: primary}.Remotes(ctx)
	if err != nil || len(remotes) == 0 {
		return "this repository has no remote"
	}
	const tail = ", and kingpin pushes to origin only, so the run pushes nothing"
	if len(remotes) == 1 {
		return "this repository has no origin; it has the remote " + remotes[0] + tail
	}
	names := strings.Join(remotes[:len(remotes)-1], ", ") + " and " + remotes[len(remotes)-1]
	return "this repository has no origin; it has the remotes " + names + tail
}

// localBase chooses the base branch of a local run: flagBase when --base names
// a local branch, otherwise the branch the primary checkout has checked out. It
// also says why, for the Setup event.
func localBase(ctx context.Context, primary, flagBase string) (base, why string, err error) {
	repo := git.Repo{Dir: primary}
	if flagBase != "" {
		if !repo.BranchExists(ctx, flagBase) {
			return "", "", fmt.Errorf("--base %s names no branch in this repository: a run with no remote merges into a local branch", flagBase)
		}
		return flagBase, "--base chose it", nil
	}
	b, err := repo.Branch(ctx)
	if err != nil {
		return "", "", err
	}
	if b == "" {
		return "", "", fmt.Errorf("the primary checkout %s has a detached HEAD, so it names no base branch: name it with --base", primary)
	}
	if !repo.BranchExists(ctx, b) {
		return "", "", fmt.Errorf("the branch %s checked out in %s has no commit yet: commit to it first, or name the base branch with --base", b, primary)
	}
	return b, fmt.Sprintf("the branch checked out in %s", primary), nil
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
