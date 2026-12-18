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
const publishUsage = "How to publish: pr or branch (default: from origin)"

// way is how a new run publishes, why, and origin's URL as configured.
type way struct{ publish, why, origin string }

// usageErr is an error in what the person typed: the command reports it as a
// usage error (exit 2), not a failure.
type usageErr struct{ msg string }

func (e usageErr) Error() string { return e.msg }

// errNoOrigin refuses a repository with no origin.
var errNoOrigin = errors.New("this repository has no origin: kingpin pushes the run's branch to origin, and runs without a remote are not built yet")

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

// onGitHub reports whether origin is on GitHub: either form names
// github.com, or a host that gh has an account for, or, when neither holds,
// gh is on PATH and origin names a host, gh repo view in primary finds the
// repository. kingpin asks gh only when gh is on PATH, never about
// github.com, and never about an origin that names no host.
func onGitHub(ctx context.Context, primary, configured, effective string) (bool, error) {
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
	// gh's own rules are the last word on an origin that names a host: it
	// resolves an ssh host alias with ssh -G and folds ssh.github.com into
	// github.com, and the two rules above cannot. Its failure is the usual
	// answer for an origin off GitHub. An origin that names no host, a path,
	// is never a GitHub repository to gh, so gh is not asked about it.
	if len(hosts) > 0 {
		if _, err := github.New(ctx, primary); err == nil {
			return true, nil
		}
	}
	return false, nil
}

// unaskedHost is origin's host when onGitHub could not ask gh about it,
// because gh is not on PATH: kingpin does not know whether it is a GitHub
// host. It is empty when gh is on PATH or origin names no host. Call it only
// once onGitHub has said false, so no form names github.com.
func unaskedHost(configured, effective string) string {
	if _, err := exec.LookPath("gh"); err == nil {
		return ""
	}
	for _, form := range []string{configured, effective} {
		if h := github.HostOf(form); h != "" {
			return h
		}
	}
	return ""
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
	on, err := onGitHub(ctx, primary, configured, effective)
	if err != nil {
		if flag == "pr" {
			// gh cannot say whether origin's host is a GitHub it has an account
			// for: the person's --publish pr decides, as the flag promises.
			return way{run.PublishPR, "--publish pr chose it", configured}, nil
		}
		return way{}, fmt.Errorf("%w; --publish pr or --publish branch chooses how the run publishes instead", err)
	}
	if flag == "pr" && !on {
		if host := unaskedHost(configured, effective); host != "" {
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
	if host := unaskedHost(configured, effective); host != "" {
		why := fmt.Sprintf("origin (%s) is not on github.com, and gh is not on PATH to ask whether %s is a GitHub host: with gh signed in to it (gh auth login --hostname %s), a new run opens a pull request", configured, host, host)
		return way{run.PublishBranch, why, configured}, nil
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
