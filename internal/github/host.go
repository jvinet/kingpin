package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
)

// HostOf returns the host of a git remote URL, in lower case: that of
// https://host/…, http://, git://, ssh://[user@]host[:port]/…, and the
// scp-like [user@]host:path, which git reads when a colon comes before any
// slash. It returns "" for a local path and for a file:// URL.
func HostOf(remote string) string {
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return ""
		}
		if u.Scheme == "file" {
			return ""
		}
		return strings.ToLower(u.Hostname())
	}
	colon := strings.IndexByte(remote, ':')
	if colon <= 0 {
		return ""
	}
	if slash := strings.IndexByte(remote, '/'); slash >= 0 && slash < colon {
		return ""
	}
	host := remote[:colon]
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	return strings.ToLower(host)
}

// ResolveHost returns the host of remote as gh reads it. For an ssh form — a
// URL whose scheme, case-insensitively, is ssh, git+ssh or ssh+git, or the
// scp-like [user@]host:path — it runs `ssh -G -- <host>` and takes the first
// non-empty hostname line from its output, lowercased; ssh -G prints the
// configuration for the host and connects to nothing. gh reads an ssh remote's
// host this way before it matches the remote to a host it knows: with a stub
// ssh on PATH that answered `ssh -G github-work` with hostname github.com,
// gh 2.107.0 took `git@github-work:…` for github.com (measured 2026-12-17).
// So an ssh host alias counts as the host it names, and ssh.github.com,
// GitHub's ssh over port 443, counts as github.com. Measured with OpenSSH
// 10.6p2 on 2026-12-17: it prints hostname in lower case, and with --, a host
// that starts with - is refused (`hostname contains invalid characters`, exit
// 255) instead of read as an option. When ssh is not on PATH, fails, or prints
// no hostname line, the URL's own host is the fallback.
func ResolveHost(ctx context.Context, remote string) string {
	host := HostOf(remote)
	if host == "" {
		return host
	}
	sshForm := true
	if i := strings.Index(remote, "://"); i >= 0 {
		switch strings.ToLower(remote[:i]) {
		case "ssh", "git+ssh", "ssh+git":
		default:
			sshForm = false
		}
	}
	if !sshForm {
		return host
	}
	if out, err := exec.CommandContext(ctx, "ssh", "-G", "--", host).Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			trimmed := strings.TrimLeft(line, " \t")
			fields := strings.Fields(trimmed)
			if len(fields) == 0 || fields[0] != "hostname" {
				continue
			}
			value := strings.TrimSpace(strings.TrimPrefix(trimmed, "hostname"))
			if value == "" {
				continue
			}
			host = strings.ToLower(value)
			break
		}
	}
	if host == "ssh.github.com" {
		return "github.com"
	}
	return host
}

// HasAccount reports whether gh has an account for host: whether
// `gh auth status --hostname <host> --json hosts` lists host under "hosts",
// whatever the account's state. Only the JSON decides. Measured with gh
// 2.107.0 on 2026-12-17, the command without --json exits 1 both for a host
// gh has no account for and for a GitHub host that did not answer just then,
// and with --json it exits 0 both times, printing {"hosts":{}} for the first.
// An answer with no "hosts" object is an error that carries gh's own.
func HasAccount(ctx context.Context, host string) (bool, error) {
	out, err := gh(ctx, "", "auth", "status", "--hostname", host, "--json", "hosts")
	var top map[string]json.RawMessage
	if jerr := json.Unmarshal(out, &top); jerr == nil {
		if raw, ok := top["hosts"]; ok {
			var hosts map[string]json.RawMessage
			if json.Unmarshal(raw, &hosts) == nil && hosts != nil {
				for h := range hosts {
					if strings.EqualFold(h, host) {
						return true, nil
					}
				}
				return false, nil
			}
		}
	}
	if err != nil {
		return false, err
	}
	return false, fmt.Errorf("gh auth status printed no hosts: %q", out)
}
