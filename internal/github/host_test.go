package github

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostOf(t *testing.T) {
	for _, c := range []struct {
		remote, want string
	}{
		{"https://github.com/acme/r.git", "github.com"},
		{"ssh://git@github.com/acme/r.git", "github.com"},
		{"git@github.com:acme/r.git", "github.com"},
		{"ssh://git@example.org:2222/tool.git", "example.org"},
		{"https://user:tok@GHE.Corp.example/x", "ghe.corp.example"},
		{"git://example.org/r", "example.org"},
		{"/srv/r.git", ""},
		{"../r.git", ""},
		{"file:///srv/r.git", ""},
		{"dir/with:colon", ""},
		{"https://[::1", ""},
	} {
		if got := HostOf(c.remote); got != c.want {
			t.Errorf("HostOf(%q) = %q, want %q", c.remote, got, c.want)
		}
	}
}

func TestHasAccount(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
json=0
for a in "$@"; do
  [ "$a" = "--json" ] && json=1
done
if [ "$json" = 0 ]; then
  echo "not logged in" >&2
  exit 1
fi
printf '%s' "$FAKE_GH_OUT"
printf '%s' "$FAKE_GH_ERR" >&2
exit "${FAKE_GH_EXIT:-0}"
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		host     string
		out, err string
		exit     string
		want     bool
		wantErr  string
	}{
		{"no accounts", "github.com", `{"hosts":{}}`, "", "0", false, ""},
		{"listed with error state", "GHE.example", `{"hosts":{"ghe.example":[{"state":"error"}]}}`, "", "0", true, ""},
		{"listed with exit 1", "GHE.example", `{"hosts":{"ghe.example":[{"state":"error"}]}}`, "", "1", true, ""},
		{"fail with no JSON", "ghe.example", "", "boom", "1", false, "boom"},
		{"not JSON", "ghe.example", "not json", "", "0", false, "printed no hosts"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("FAKE_GH_OUT", c.out)
			t.Setenv("FAKE_GH_ERR", c.err)
			t.Setenv("FAKE_GH_EXIT", c.exit)
			got, err := HasAccount(ctx, c.host)
			if got != c.want || (c.wantErr == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.wantErr)) {
				t.Errorf("HasAccount(%q) = %v, %v; want %v, error holding %q", c.host, got, err, c.want, c.wantErr)
			}
		})
	}
}

func TestResolveHost(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_SSH_LOG"
printf '%b' "$FAKE_SSH_OUT"
exit "${FAKE_SSH_EXIT:-0}"
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := context.Background()
	for _, c := range []struct {
		name, remote, out, exit, want, logged string
	}{
		{"a", "https://ghe.example/o/r.git", "", "0", "ghe.example", ""},
		{"b", "git://example.org/r.git", "", "0", "example.org", ""},
		{"c", "/srv/r.git", "", "0", "", ""},
		{"d", "file:///srv/r.git", "", "0", "", ""},
		{"e", "git@github-work:o/r.git", "hostname github.com\nport 22\n", "0", "github.com", "-G -- github-work"},
		{"f", "ssh://git@Work-Alias:2222/o/r.git", "port 22\nhostname GHE.example\n", "0", "ghe.example", "-G -- work-alias"},
		{"g", "git+ssh://git@alias/o/r.git", "hostname github.com\n", "0", "github.com", "-G -- alias"},
		{"h", "ssh+git://git@alias/o/r.git", "hostname github.com\n", "0", "github.com", "-G -- alias"},
		{"i", "ssh://git@ssh.github.com:443/o/r.git", "hostname ssh.github.com\n", "0", "github.com", "-G -- ssh.github.com"},
		{"j", "git@alias:o/r.git", "hostname ssh.github.com\n", "0", "github.com", "-G -- alias"},
		{"k", "git@github-work:o/r.git", "hostname github.com\n", "255", "github-work", "-G -- github-work"},
		{"l", "git@github-work:o/r.git", "port 22\n", "0", "github-work", "-G -- github-work"},
		{"m", "git@github-work:o/r.git", "hostname \n", "0", "github-work", "-G -- github-work"},
	} {
		t.Run(c.name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "ssh.log")
			t.Setenv("FAKE_SSH_LOG", logPath)
			t.Setenv("FAKE_SSH_OUT", c.out)
			t.Setenv("FAKE_SSH_EXIT", c.exit)
			got := ResolveHost(ctx, c.remote)
			if got != c.want {
				t.Errorf("ResolveHost(%q) = %q, want %q", c.remote, got, c.want)
			}
			b, err := os.ReadFile(logPath)
			if c.logged == "" {
				if !os.IsNotExist(err) {
					t.Errorf("ssh was called: %q (%v); want no call", b, err)
				}
				return
			}
			if err != nil {
				t.Errorf("ssh log: %v; want %q", err, c.logged)
			} else if got := strings.TrimSpace(string(b)); got != c.logged {
				t.Errorf("ssh log = %q, want %q", got, c.logged)
			}
		})
	}
	t.Run("no ssh on PATH", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if got := ResolveHost(ctx, "git@github-work:o/r.git"); got != "github-work" {
			t.Errorf("ResolveHost without ssh = %q, want github-work", got)
		}
		if got := ResolveHost(ctx, "ssh://git@ssh.github.com:443/o/r.git"); got != "github.com" {
			t.Errorf("ResolveHost ssh.github.com without ssh = %q, want github.com", got)
		}
	})
}
