package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample = `profiles:
  opus: {harness: claude, model: opus, effort: high}
  deepseek: {harness: pi, model: opencode/deepseek-v4-pro}
  flash: {harness: hax, model: deepseek-v4.1-flash, args: ["--provider=opencode-zen"]}
roles:
  lead: deepseek
  sidekick: opus
  reviewer: flash
prompts: strong-lead
limits:
  max_rounds: 4
  block_on: low
  checks_settle: 45s
notify: ["/opt/pigeon/bin/pigeon", "hook", "kingpin"]
`

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadAndBind(t *testing.T) {
	c, err := Load(writeConfig(t, sample))
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Bind("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Lead.Profile.Model != "opencode/deepseek-v4-pro" || b.Sidekick == nil || b.Sidekick.Profile.Effort != "high" {
		t.Fatalf("bindings %+v", b)
	}
	if got := b.Reviewer.Profile.Args; len(got) != 1 || got[0] != "--provider=opencode-zen" {
		t.Fatalf("hax args %v", got)
	}
	// Flags win; "none" unbinds the sidekick; an inline profile needs no config.
	b, err = c.Bind("opus", None, "claude:fable")
	if err != nil {
		t.Fatal(err)
	}
	if b.Lead.Name != "opus" || b.Sidekick != nil || b.Reviewer.Profile.Model != "fable" {
		t.Fatalf("bindings %+v", b)
	}
	l := c.Limits.WithDefaults()
	if l.MaxRounds != 4 || l.BlockOn != "low" || l.MaxTasks != 20 || l.ChecksSettle.D() != 45*time.Second || l.ChecksWait.D() != 30*time.Minute {
		t.Fatalf("limits %+v", l)
	}
	if o := l.Override(Limits{MaxRounds: 7}); o.MaxRounds != 7 || o.BlockOn != "low" {
		t.Fatalf("override %+v", o)
	}
	if got := strings.Join(c.Notify, " "); got != "/opt/pigeon/bin/pigeon hook kingpin" {
		t.Fatalf("notify %q", got)
	}
}

func TestLoadRejects(t *testing.T) {
	for name, body := range map[string]string{
		"unknown key":           "rolez:\n  lead: x\n",
		"unknown harness":       "profiles:\n  x: {harness: opencode, model: m}\n",
		"bad effort":            "profiles:\n  x: {harness: claude, effort: extreme}\n",
		"bad block_on":          "limits:\n  block_on: nit\n",
		"negative full_reviews": "limits:\n  full_reviews: -1\n",
		"bad duration":          "limits:\n  checks_wait: soon\n",
		"bad review_during":     "limits:\n  review_during_checks: maybe\n",
		"notify string":         "notify: pigeon hook kingpin\n",
		"notify no prog":        "notify: [\"\", hook, kingpin]\n",
	} {
		if _, err := Load(writeConfig(t, body)); err == nil {
			t.Errorf("%s: Load accepted %q", name, body)
		}
	}
}

func TestFullReviews(t *testing.T) {
	c, err := Load(writeConfig(t, "limits:\n  full_reviews: 4\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Limits.FullReviews != 4 {
		t.Fatalf("loaded full_reviews %d, want 4", c.Limits.FullReviews)
	}
	if got := c.Limits.WithDefaults().FullReviews; got != 4 {
		t.Errorf("WithDefaults kept %d, want 4", got)
	}
	for _, body := range []string{"", "limits:\n  full_reviews: 0\n"} {
		c, err := Load(writeConfig(t, body))
		if err != nil {
			t.Fatal(err)
		}
		if got := c.Limits.WithDefaults().FullReviews; got != 2 {
			t.Errorf("config %q: WithDefaults full_reviews %d, want 2", body, got)
		}
	}
	l := Limits{FullReviews: 2}
	if got := l.Override(Limits{FullReviews: 5}); got.FullReviews != 5 {
		t.Errorf("Override(FullReviews: 5) gave %d, want 5", got.FullReviews)
	}
	if got := l.Override(Limits{}); got.FullReviews != 2 {
		t.Errorf("Override(Limits{}) changed full_reviews to %d, want 2", got.FullReviews)
	}
	b, err := json.Marshal(Limits{FullReviews: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"full_reviews":3`) {
		t.Errorf("JSON %s lacks \"full_reviews\":3", b)
	}
}

// review_during_checks is off until it is set. A config sets it either way, a
// flag's Override replaces it with on or off, and one that is not given
// leaves it.
func TestReviewDuringChecks(t *testing.T) {
	for body, want := range map[string]bool{
		"":                           false,
		"limits:\n  max_rounds: 4\n": false,
		"limits:\n  review_during_checks: false\n": false,
		"limits:\n  review_during_checks: true\n":  true,
	} {
		c, err := Load(writeConfig(t, body))
		if err != nil {
			t.Fatal(err)
		}
		l := c.Limits.WithDefaults()
		if got := l.ReviewsDuringChecks(); got != want {
			t.Errorf("config %q: %v, want %v", body, got, want)
		}
		if got := l.Override(Limits{}).ReviewsDuringChecks(); got != want {
			t.Errorf("config %q, no flag: %v, want %v", body, got, want)
		}
		for _, on := range []bool{true, false} {
			o := l.Override(Limits{ReviewDuringChecks: &on})
			if o.ReviewsDuringChecks() != on {
				t.Errorf("config %q, flag %v: %v", body, on, !on)
			}
			// A run keeps its limits in run.json.
			b, err := json.Marshal(o)
			if err != nil {
				t.Fatal(err)
			}
			var back Limits
			if err := json.Unmarshal(b, &back); err != nil || back.ReviewsDuringChecks() != on {
				t.Errorf("flag %v reads back from %s as %v, %v", on, b, back.ReviewsDuringChecks(), err)
			}
		}
	}
}

func TestMissingAndEmptyConfig(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil || c == nil {
		t.Fatalf("missing config: %v", err)
	}
	if _, err := Load(writeConfig(t, "")); err != nil {
		t.Fatalf("empty config: %v", err)
	}
	if _, err := c.Bind("", "", ""); err == nil || !strings.Contains(err.Error(), "no lead bound") {
		t.Fatalf("Bind with nothing bound: %v", err)
	}
	if _, err := c.Bind("nosuch", "", "claude:opus"); err == nil {
		t.Fatal("an unknown profile name was accepted")
	}
}

// The strong-lead set holds the rules that the first measured runs gave it.
// Across 12 runs on 2026-12-09 and 12-10, all on this set, 11 of the
// 12 blocking findings were a code path with no test that fails when it is
// broken, and one brief of 34 came after the plan's last. Each rule is one
// sentence of a prompt, which nothing else would miss.
func TestTheStrongLeadSetHoldsItsMeasuredRules(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ps, err := LoadPromptSet("strong-lead")
	if err != nil {
		t.Fatal(err)
	}
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for _, c := range []struct{ file, text, want string }{
		{"sidekick.md", ps.Sidekick, "- Before you report, list every branch, condition and error path you added or changed, each with the test that fails when it is broken. " +
			"Commit your work, then break each one, run its test, and restore it with git, so that no break stays in the code. " +
			"Report the ones whose test stayed green: add a test for each of those, or say why none can be written."},
		{"lead.md", ps.Lead, "- In a brief, name a test for every branch, guard and error path you prescribe. -"},
		{"lead.md", ps.Lead, "- Work you find after the last brief goes out on a brief too: tests, a new code path, a suite or mutation run, " +
			"the docs of a piece the sidekick wrote, and the tests a review asks for. Give the sidekick the facts a doc must state, not its text. -"},
		{"lead.md", ps.Lead, "- A path with no test that fails when it is broken costs a review round: the reviewer ranks it med whatever its trigger. " +
			"Have the sidekick test it, or remove it. If you leave it, give the reason in `done` and in your summary. Do not rank it low yourself."},
	} {
		if !strings.Contains(flat(c.text), c.want) {
			t.Errorf("strong-lead/%s lacks %q", c.file, c.want)
		}
	}
}

func TestPromptSets(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, name := range []string{"default", "strong-lead", "weak-lead"} {
		ps, err := LoadPromptSet(name)
		if err != nil {
			t.Fatal(err)
		}
		if ps.Source != "built-in" || !strings.Contains(ps.Lead, name) || !strings.Contains(ps.Sidekick, name) {
			t.Errorf("%s: %+v", name, ps)
		}
	}
	dir := filepath.Join(ConfigDir(), "prompts", "default")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPromptSet("default"); err == nil {
		t.Fatal("a user set with no files was accepted")
	}
	_ = os.WriteFile(filepath.Join(dir, "lead.md"), []byte("mine"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "sidekick.md"), []byte("mine too"), 0o600)
	ps, err := LoadPromptSet("default")
	if err != nil || ps.Lead != "mine" || ps.Source != dir {
		t.Fatalf("user set did not win: %+v %v", ps, err)
	}
	if _, err := LoadPromptSet("nosuch"); err == nil {
		t.Fatal("an unknown set was accepted")
	}
}
