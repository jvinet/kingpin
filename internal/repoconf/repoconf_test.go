package repoconf

import (
	"strings"
	"testing"
	"time"
)

func TestParseAValidFile(t *testing.T) {
	text := `checks:
  - name: test
    run: make check
    timeout: 20m
  - name: lint
    run: golangci-lint run ./...
`
	cfg, err := Parse(text)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(cfg.Checks) != 2 {
		t.Fatalf("Parse returned %d checks, want 2", len(cfg.Checks))
	}
	test := cfg.Checks[0]
	if test.Name != "test" || test.Run != "make check" {
		t.Errorf("check 0 = %+v, want test / make check", test)
	}
	if test.Timeout == nil || test.Timeout.D() != 20*time.Minute {
		t.Errorf("check 0 timeout = %v, want 20m", test.Timeout)
	}
	if got := test.TimeoutOr(30 * time.Minute); got != 20*time.Minute {
		t.Errorf("test.TimeoutOr(30m) = %v, want 20m", got)
	}
	lint := cfg.Checks[1]
	if lint.Name != "lint" || lint.Run != "golangci-lint run ./..." {
		t.Errorf("check 1 = %+v, want lint / golangci-lint run ./...", lint)
	}
	if lint.Timeout != nil {
		t.Errorf("check 1 timeout = %v, want nil", lint.Timeout)
	}
	if got := lint.TimeoutOr(30 * time.Minute); got != 30*time.Minute {
		t.Errorf("lint.TimeoutOr(30m) = %v, want 30m", got)
	}

	long := "0" + strings.Repeat("a", 39)
	cfg, err = Parse("checks:\n  - name: a\n    run: x\n  - name: " + long + "\n    run: y\n")
	if err != nil {
		t.Fatalf("Parse of 1- and 40-character names: %v", err)
	}
	if len(cfg.Checks) != 2 || cfg.Checks[0].Name != "a" || cfg.Checks[1].Name != long {
		t.Errorf("Parse returned %+v, want checks a and %s", cfg.Checks, long)
	}
}

func TestParseNoChecks(t *testing.T) {
	for _, text := range []string{
		"",
		"  \n\n",
		"# no checks yet\n",
		"checks:\n",
		"checks: []\n",
	} {
		cfg, err := Parse(text)
		if err != nil {
			t.Errorf("Parse(%q) returned error %v, want nil", text, err)
			continue
		}
		if len(cfg.Checks) != 0 {
			t.Errorf("Parse(%q) returned %d checks, want 0", text, len(cfg.Checks))
		}
	}
}

func TestParseErrors(t *testing.T) {
	dup := "checks:\n" +
		"  - name: test\n    run: x\n" +
		"  - name: test\n    run: y\n" +
		"  - name: test\n    run: z\n"
	for _, c := range []struct {
		name string
		text string
		want []string
	}{
		{"unknown top-level key", "checks: []\nnope: 1\n", []string{"nope"}},
		{"unknown key in a check", "checks:\n  - name: a\n    run: x\n    cmd: y\n", []string{"cmd"}},
		{"duplicate name", dup, []string{"check 2", `"test"`, "check 1's"}},
		{"uppercase", "checks:\n  - name: Test\n    run: x\n", []string{`"Test"`, "a-z"}},
		{"slash", "checks:\n  - name: local/test\n    run: x\n", []string{`"local/test"`}},
		{"41 characters", "checks:\n  - name: " + strings.Repeat("a", 41) + "\n    run: x\n", []string{"must be 1 to 40"}},
		{"leading hyphen", "checks:\n  - name: \"-test\"\n    run: x\n", []string{`"-test"`}},
		{"missing name", "checks:\n  - run: x\n", []string{"check 1: name is required"}},
		{"blank run", "checks:\n  - name: a\n    run: \"   \"\n", []string{`check "a": run is required`}},
		{"missing run", "checks:\n  - name: a\n", []string{`check "a": run is required`}},
		{"timeout without a unit", "checks:\n  - name: a\n    run: x\n    timeout: 20\n", []string{"missing unit"}},
		{"zero timeout", "checks:\n  - name: a\n    run: x\n    timeout: 0s\n", []string{"must be above zero"}},
		{"negative timeout", "checks:\n  - name: a\n    run: x\n    timeout: -5m\n", []string{"must be above zero"}},
		{"checks not a list", "checks: make check\n", nil},
		{"two documents", "checks: []\n---\nchecks: []\n", []string{"more than one YAML document"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse(c.text)
			if err == nil {
				t.Fatalf("Parse(%q) returned nil error", c.text)
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Parse(%q) error %q does not contain %q", c.text, err, want)
				}
			}
		})
	}
}
