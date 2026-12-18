package github

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestActionsRun(t *testing.T) {
	for _, c := range []struct {
		link string
		want int64
		ok   bool
	}{
		{"https://github.com/o/r/actions/runs/123/job/456", 123, true},
		{"https://github.com/O/R/actions/runs/123/job/456", 123, true},
		{"https://github.com/o/r/actions/runs/123/jobs/456", 123, true},
		{"https://github.com/o/r/actions/runs/123/job/456?pr=5", 123, true},
		{"https://ghe.example.com/o/r/actions/runs/9/job/8", 9, true},
		{"https://github.com/other/r/actions/runs/123/job/456", 0, false},
		{"https://github.com/o/r2/actions/runs/123/job/456", 0, false},
		{"https://github.com/o/r/actions/runs/123", 0, false},
		{"https://github.com/o/r/runs/789", 0, false},
		{"https://ci.example/1", 0, false},
		{"", 0, false},
		{"https://github.com/o/r/actions/runs/0/job/1", 0, false},
		{"https://github.com/o/r/actions/runs/99999999999999999999/job/1", 0, false},
	} {
		got, ok := ActionsRun(c.link, "o/r")
		if got != c.want || ok != c.ok {
			t.Errorf("ActionsRun(%q) = %d, %v; want %d, %v", c.link, got, ok, c.want, c.ok)
		}
	}
}

func TestRunAttempt(t *testing.T) {
	fakeGH(t, `"run view 42 --repo o/r --json attempt")
  echo '{"attempt":3}';;
"run view 43 --repo o/r --json attempt")
  echo "HTTP 404: Not Found" >&2
  exit 1;;
"run view 44 --repo o/r --json attempt")
  echo '{}';;
"run view 45 --repo o/r --json attempt")
  echo '{"attempt":"three"}';;`)
	c := &Client{Slug: "o/r"}
	ctx := context.Background()
	n, err := c.RunAttempt(ctx, 42)
	if err != nil || n != 3 {
		t.Errorf("attempt: %d, %v; want 3, nil", n, err)
	}
	if _, err := c.RunAttempt(ctx, 43); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("a gh failure was not an error carrying HTTP 404: %v", err)
	}
	if _, err := c.RunAttempt(ctx, 44); err == nil {
		t.Errorf("a missing attempt was not an error")
	}
	if _, err := c.RunAttempt(ctx, 45); err == nil || !strings.Contains(err.Error(), "cannot unmarshal") {
		t.Errorf("malformed JSON was not reported: %v", err)
	}
}

func TestRerunFailed(t *testing.T) {
	log := fakeGH(t, `"run rerun 42 --failed --repo o/r") ;;
"run rerun 43 --failed --repo o/r")
  echo "run 43 cannot be rerun; its workflow file may be broken" >&2
  exit 1;;`)
	c := &Client{Slug: "o/r"}
	ctx := context.Background()
	if err := c.RerunFailed(ctx, 42); err != nil {
		t.Errorf("rerun 42: %v", err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != "run rerun 42 --failed --repo o/r" {
		t.Errorf("calls: %q", got)
	}
	if err := c.RerunFailed(ctx, 43); err == nil || !strings.Contains(err.Error(), "run 43 cannot be rerun; its workflow file may be broken") {
		t.Errorf("a refused rerun was not an error carrying gh's message: %v", err)
	}
}
