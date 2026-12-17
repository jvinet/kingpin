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
