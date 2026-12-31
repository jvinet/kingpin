package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jvinet/kingpin/internal/console"
	"github.com/jvinet/kingpin/internal/tui"
)

// kingpinStreams runs kingpin in-process, keeping standard output and
// standard error apart.
func kingpinStreams(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	outF, err := os.Create(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	errF, err := os.Create(filepath.Join(dir, "err"))
	if err != nil {
		t.Fatal(err)
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	oldIn, oldOut, oldErr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = devnull, outF, errF
	code = Main(args)
	os.Stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr
	for _, f := range []*os.File{outF, errF, devnull} {
		f.Close()
	}
	o, _ := os.ReadFile(outF.Name())
	e, _ := os.ReadFile(errF.Name())
	return code, string(o), string(e)
}

// checkLines fails a page with a line wider than helpWidth, or with a
// terminal escape: a page printed off a terminal is plain text.
func checkLines(t *testing.T, name, page string) {
	t.Helper()
	for _, l := range strings.Split(page, "\n") {
		if n := utf8.RuneCountInString(l); n > helpWidth {
			t.Errorf("%s: a line of %d columns:\n%s", name, n, l)
		}
	}
	if strings.Contains(page, "\033[") {
		t.Errorf("%s: a terminal escape off a terminal:\n%q", name, page)
	}
}

func TestEveryCommandIsListedOnce(t *testing.T) {
	var listed []string
	for _, s := range sections {
		listed = append(listed, s.names...)
	}
	want := []string{"help", "version"}
	for name := range commands {
		want = append(want, name)
	}
	slices.Sort(listed)
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Fatalf("the sections list %v; the commands are %v", listed, want)
	}
	for _, name := range want {
		if pages[name].summary == "" {
			t.Errorf("%s has no page", name)
		}
	}
}

func TestCommandPages(t *testing.T) {
	t.Setenv("KINGPIN_ROLE", "")
	for name := range commands {
		code, out, errOut := kingpinStreams(t, name, "--help")
		if code != 0 || errOut != "" {
			t.Errorf("kingpin %s --help: exit %d, stderr %q", name, code, errOut)
		}
		if _, viaHelp, _ := kingpinStreams(t, "help", name); viaHelp != out {
			t.Errorf("kingpin help %s differs from kingpin %s --help:\n%s\n---\n%s", name, name, viaHelp, out)
		}
		if !strings.HasPrefix(out, pages[name].summary+".\n") {
			t.Errorf("%s: the page does not open with its summary:\n%s", name, out)
		}
		if strings.Contains(out, "Other flags:") {
			t.Errorf("%s: a flag is in no group:\n%s", name, out)
		}
		if strings.Contains(out, "<value>") {
			t.Errorf("%s: a flag has no placeholder:\n%s", name, out)
		}
		for _, g := range pages[name].groups {
			for _, f := range g.flags {
				if !regexp.MustCompile(`(?m)^  --` + regexp.QuoteMeta(f) + `( |$)`).MatchString(out) {
					t.Errorf("%s: group %q lists --%s, which the command does not have", name, g.title, f)
				}
			}
		}
		if pages[name].console {
			for _, in := range console.Inputs {
				if !strings.Contains(out, "\n  "+in.Keys+" ") {
					t.Errorf("%s runs a console, and its page lacks %s", name, in.Keys)
				}
			}
		}
		opens := slices.Contains([]string{"ship", "review", "resume", "watch"}, name)
		if got := strings.Contains(out, "\nIn the full-screen view:\n"); got != opens || pages[name].view != opens {
			t.Errorf("%s: the view's keys shown %v, want %v", name, got, opens)
		}
		if pages[name].view {
			// The keys of a view in the foreground, which runs the loop,
			// or of one that watches a run.
			for _, k := range tui.Keys(pages[name].console) {
				if !strings.Contains(out, "\n  "+k.Keys+" ") || !strings.Contains(out, k.Does) {
					t.Errorf("%s opens the view, and its page lacks %s: %s", name, k.Keys, k.Does)
				}
			}
		}
		if got := strings.Contains(out, "\nExit status:\n"); got != pages[name].exits {
			t.Errorf("%s: exit statuses shown %v, want %v", name, got, pages[name].exits)
		}
		checkLines(t, name, out)
	}
	for _, name := range []string{"help", "version"} {
		code, out, _ := kingpinStreams(t, "help", name)
		if code != 0 || !strings.HasPrefix(out, pages[name].summary+".\n") {
			t.Errorf("kingpin help %s: exit %d:\n%s", name, code, out)
		}
	}
}

// The review page lists the branch flags, under their heading.
func TestReviewPageListsItsBranchFlags(t *testing.T) {
	t.Setenv("KINGPIN_ROLE", "")
	code, out, errOut := kingpinStreams(t, "help", "review")
	if code != 0 || errOut != "" {
		t.Fatalf("kingpin help review: exit %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, "kingpin review <pr|branch> [flags]") {
		t.Errorf("the review page lacks its usage line:\n%s", out)
	}
	i := strings.Index(out, "\nBranch and description:\n")
	if i < 0 {
		t.Fatalf("the review page lacks the Branch and description heading:\n%s", out)
	}
	rest := out[i+len("\nBranch and description:\n"):]
	if j := strings.Index(rest, "\n\n"); j >= 0 {
		rest = rest[:j]
	}
	for _, flag := range []string{"--publish", "--base", "--file"} {
		if !regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(flag) + ` `).MatchString(rest) {
			t.Errorf("the Branch and description group lacks --%s:\n%s", strings.TrimPrefix(flag, "--"), out)
		}
	}
	flat := strings.Join(strings.Fields(out), " ")
	if !strings.Contains(flat, "the branch checked out in the primary checkout for a local branch") {
		t.Errorf("the review page lacks the local default base sentence:\n%s", out)
	}
	if !strings.Contains(flat, "../<repo>-review-<slug>") || strings.Contains(out, "../<repo>-review-<branch>") {
		t.Errorf("the review page's --worktree default is wrong:\n%s", out)
	}
	checkLines(t, "review", out)
}

// The resume page says what the review after a reopen covers and when a finding
// on older code blocks.
func TestResumeHelpSaysWhatTheReviewCovers(t *testing.T) {
	t.Setenv("KINGPIN_ROLE", "")
	code, out, errOut := kingpinStreams(t, "resume", "--help")
	if code != 0 || errOut != "" {
		t.Fatalf("kingpin resume --help: exit %d, stderr %q", code, errOut)
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{
		"covers the change since the ready verdict",
		"a finding on older code does not block unless it ranks high or re-lists an earlier finding; a finding that re-lists one a person dismissed does not block at all",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("kingpin resume --help lacks %q:\n%s", want, out)
		}
	}
	if !regexp.MustCompile(`(?m)^  --dismiss <findings> +Accept the lead's rejections of findings, or`).MatchString(out) ||
		!strings.Contains(flat, "--dismiss <findings> Accept the lead's rejections of findings, or all") {
		t.Errorf("kingpin resume --help lacks the --dismiss flag with its placeholder and description:\n%s", out)
	}
	if !strings.Contains(out, "\n  kingpin resume --run K7QX --dismiss R2-F1\n") {
		t.Errorf("kingpin resume --help lacks the --dismiss example:\n%s", out)
	}
}

// Each command that takes the limits shows --full-reviews, with its placeholder.
func TestFullReviewsFlagInHelp(t *testing.T) {
	t.Setenv("KINGPIN_ROLE", "")
	for _, name := range []string{"ship", "review", "resume"} {
		code, out, errOut := kingpinStreams(t, "help", name)
		if code != 0 || errOut != "" || !regexp.MustCompile(`(?m)^  --full-reviews <n>`).MatchString(out) {
			t.Errorf("kingpin help %s: exit %d, stderr %q, lacks a line starting\"  --full-reviews <n>\":\n%s", name, code, errOut, out)
		}
	}
}

// --review-during-checks is a switch, so its help shows no value.
func TestReviewDuringChecksFlagInHelp(t *testing.T) {
	t.Setenv("KINGPIN_ROLE", "")
	for _, name := range []string{"ship", "review", "resume"} {
		_, out, _ := kingpinStreams(t, "help", name)
		if !regexp.MustCompile(`(?m)^  --review-during-checks +Review while GitHub's checks run \(default off\)$`).MatchString(out) {
			t.Errorf("kingpin help %s lacks --review-during-checks:\n%s", name, out)
		}
	}
}

// A flag's own default shows; a flag whose default comes from the config,
// whose own is the zero value, says so in its description instead.
func TestFlagDefaults(t *testing.T) {
	t.Setenv("KINGPIN_ROLE", "")
	_, out, _ := kingpinStreams(t, "help", "steer")
	if !regexp.MustCompile(`(?m)^  --to <role> +The role the message is for: lead or sidekick \(default lead\)$`).MatchString(out) {
		t.Errorf("--to's default is not shown:\n%s", out)
	}
	if strings.Contains(out, "(default )") || strings.Contains(out, "(default 0)") {
		t.Errorf("a zero default is shown:\n%s", out)
	}
}

func TestTopPage(t *testing.T) {
	code, out, errOut := kingpinStreams(t, "help")
	if code != 0 || errOut != "" {
		t.Fatalf("kingpin help: exit %d, stderr %q", code, errOut)
	}
	for _, s := range sections {
		for _, name := range s.names {
			row := regexp.MustCompile(`(?m)^  ` + name + ` +` + regexp.QuoteMeta(pages[name].summary) + `$`)
			if !row.MatchString(out) {
				t.Errorf("no row for %s:\n%s", name, out)
			}
		}
	}
	checkLines(t, "kingpin help", out)
	for _, args := range [][]string{{"-h"}, {"--help"}} {
		if _, o, _ := kingpinStreams(t, args...); o != out {
			t.Errorf("kingpin %s differs from kingpin help", args[0])
		}
	}
	// kingpin alone is a command line it cannot act on: the same page, on
	// standard error.
	code, o, e := kingpinStreams(t)
	if code != exitUsage || o != "" || e != out {
		t.Errorf("kingpin alone: exit %d, stdout %q, stderr:\n%s", code, o, e)
	}
}

func TestUsageErrors(t *testing.T) {
	t.Setenv("KINGPIN_ROLE", "")
	for _, c := range []struct {
		args       []string
		want, hint string
	}{
		{[]string{"nope"}, `kingpin: unknown command "nope"`, "Run 'kingpin help' for the commands."},
		{[]string{"help", "nope"}, `kingpin help: unknown command "nope"`, "Run 'kingpin help' for the commands."},
		{[]string{"help", "ship", "steer"}, "kingpin help: name one command", "Run 'kingpin help' for the commands."},
		{[]string{"ship", "--bogus"}, "kingpin ship: flag provided but not defined: --bogus", "Run 'kingpin help ship' for usage."},
		{[]string{"ship", "--max-rounds", "x"}, `kingpin ship: invalid value "x" for flag --max-rounds`, "Run 'kingpin help ship' for usage."},
		{[]string{"steer", "--to"}, "kingpin steer: flag needs an argument: --to", "Run 'kingpin help steer' for usage."},
		{[]string{"steer"}, "kingpin steer: give the message", "Run 'kingpin help steer' for usage."},
		{[]string{"status", "extra"}, "kingpin status: name the run with --run", "Run 'kingpin help status' for usage."},
	} {
		code, out, errOut := kingpinStreams(t, c.args...)
		if code != exitUsage || out != "" || !strings.Contains(errOut, c.want) || !strings.HasSuffix(errOut, c.hint+"\n") {
			t.Errorf("kingpin %v: exit %d, stdout %q, stderr %q", c.args, code, out, errOut)
		}
		if n := strings.Count(errOut, "\n"); n != 2 {
			t.Errorf("kingpin %v: %d lines on stderr, not the error and the hint:\n%s", c.args, n, errOut)
		}
	}
}

func TestWrap(t *testing.T) {
	for _, c := range []struct {
		text  string
		width int
		want  []string
	}{
		{"aa bb cc dd", 5, []string{"aa bb", "cc dd"}},
		{"aa bb cc dd", 4, []string{"aa", "bb", "cc", "dd"}},
		{"aa bb cc", 8, []string{"aa bb cc"}},
		{"a abcdefgh b", 4, []string{"a", "abcdefgh", "b"}},
		{"  spaced \n out  ", 20, []string{"spaced out"}},
		{"", 10, nil},
	} {
		if got := wrap(c.text, c.width); !slices.Equal(got, c.want) {
			t.Errorf("wrap(%q, %d) = %q, want %q", c.text, c.width, got, c.want)
		}
	}
}

func TestTableAlignsWrappedLines(t *testing.T) {
	long := strings.Repeat("word ", 30)
	got := strings.Split(table([][2]string{{"--a", "short"}, {"--bb <x>", long}}, 8), "\n")
	if got[0] != "  --a       short" {
		t.Errorf("%q", got[0])
	}
	if len(got) < 3 {
		t.Fatalf("the long row did not wrap: %q", got)
	}
	for _, l := range got[2:] {
		if !strings.HasPrefix(l, strings.Repeat(" ", 12)+"word") {
			t.Errorf("a wrapped line is not under its first: %q", l)
		}
	}
}

func TestStyled(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	for _, c := range []struct {
		tty  bool
		env  func(string) string
		want bool
	}{
		{true, env("TERM", "xterm-256color"), true},
		{false, env("TERM", "xterm-256color"), false},
		{true, env("TERM", "xterm-256color", "NO_COLOR", "1"), false},
		{true, env("TERM", "dumb"), false},
	} {
		if got := styled(c.tty, c.env); got != c.want {
			t.Errorf("tty %v: got %v", c.tty, got)
		}
	}
	if got := heading("Usage", true); got != "\033[1mUsage:\033[0m" {
		t.Errorf("%q", got)
	}
}

// The full-screen view needs stdin and stdout on a terminal that can move
// the cursor. NO_COLOR does not stop it: the view marks its cursor without
// colors.
func TestCanView(t *testing.T) {
	for _, c := range []struct {
		stdin, stdout bool
		term          string
		noColor       string
		want          bool
	}{
		{true, true, "xterm-256color", "", true},
		{true, true, "xterm-256color", "1", true},
		{false, true, "xterm-256color", "", false},
		{true, false, "xterm-256color", "", false},
		{true, true, "dumb", "", false},
		{true, true, "", "", false},
	} {
		env := map[string]string{"TERM": c.term, "NO_COLOR": c.noColor}
		if got := canView(c.stdin, c.stdout, func(k string) string { return env[k] }); got != c.want {
			t.Errorf("stdin %v, stdout %v, TERM %q, NO_COLOR %q: %v, want %v", c.stdin, c.stdout, c.term, c.noColor, got, c.want)
		}
	}
}

// A character device is not a terminal: /dev/null is one, and no
// terminal.
func TestIsTerminal(t *testing.T) {
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	plain, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	for _, f := range []*os.File{devnull, plain} {
		if isTerminal(f) {
			t.Errorf("%s reads as a terminal", f.Name())
		}
	}
}
