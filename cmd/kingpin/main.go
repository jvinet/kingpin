// Command kingpin runs a coding workflow in which any model can fill any
// role: a lead, an optional sidekick and a reviewer, each a profile in claude,
// pi or hax. See docs/design/architecture.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/run"
	"golang.org/x/term"
)

// exitUsage is a command line kingpin cannot act on.
const exitUsage = 2

func main() {
	os.Exit(Main(os.Args[1:]))
}

// commands are kingpin's commands, but for help and version.
var commands = map[string]func(context.Context, []string) int{
	"ship":   cmdShip,
	"review": cmdReview,
	"resume": cmdResume,
	"status": cmdStatus,
	"watch":  cmdWatch,
	"steer":  cmdSteer,
	"answer": cmdAnswer,
	"cancel": cmdCancel,
	"prune":  cmdPrune,
}

// Main runs a kingpin command and returns its exit status.
func Main(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, renderTop(styled(isTerminal(os.Stderr), os.Getenv)))
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "-help", "--help":
		return help(rest)
	case "version", "--version":
		fmt.Println("kingpin", version())
		return 0
	}
	f, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(os.Stderr, "kingpin: unknown command %q\nRun 'kingpin help' for the commands.\n", cmd)
		return exitUsage
	}
	if role := os.Getenv("KINGPIN_ROLE"); role != "" {
		// A worker that runs kingpin would answer its own questions or steer
		// itself. Not a security boundary: a command can unset the variable.
		fmt.Fprintf(os.Stderr, "kingpin %s: refused inside a kingpin worker ($KINGPIN_ROLE=%s). End your turn with a status instead: kingpin reads it and acts on it.\n", cmd, role)
		return exitUsage
	}
	return f(context.Background(), rest)
}

func version() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	v := bi.Main.Version
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" && (v == "" || v == "(devel)") {
			v = "devel " + s.Value
			if len(s.Value) > 12 {
				v = "devel " + s.Value[:12]
			}
		}
	}
	if v == "" {
		v = "(devel)"
	}
	return v
}

// errf prints an error for a command and returns exit status 1.
func errf(cmd, format string, a ...any) int {
	fmt.Fprintf(os.Stderr, "kingpin %s: %s\n", cmd, fmt.Sprintf(format, a...))
	return 1
}

// newFlags makes a command's flag set. The flag package prints nothing
// itself: parse prints the command's help page on -h, or the error.
func newFlags(cmd string) *flag.FlagSet {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// parse parses flags that may come before, between or after the positional
// arguments, as in `kingpin ship 123 --lead opus`; "--" ends the flags.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				printHelp(func(bold bool) string { return renderPage(fs.Name(), fs, bold) })
			} else {
				usageError(fs.Name(), "%s", dashes.ReplaceAllString(err.Error(), "$1--$2"))
			}
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		if i := len(args) - len(rest) - 1; i >= 0 && args[i] == "--" {
			return append(pos, rest...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// dashes finds a flag named with one dash, as the flag package's errors
// name them; kingpin's help and docs use two.
var dashes = regexp.MustCompile(`(^|\s)-(\w)`)

// parsed is the exit status after a flag-parsing failure, which parse has
// reported: 0 for -h, which printed the help page.
func parsed(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	return exitUsage
}

// setFlags names the flags given on the command line.
func setFlags(fs *flag.FlagSet) map[string]bool {
	m := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { m[f.Name] = true })
	return m
}

// roleFlags are the role bindings and the prompt set, for ship and review.
type roleFlags struct {
	lead, sidekick, reviewer, prompts string
}

func (r *roleFlags) add(fs *flag.FlagSet) {
	fs.StringVar(&r.lead, "lead", "", "The lead, which plans, delegates and decides")
	fs.StringVar(&r.sidekick, "sidekick", "", "The sidekick; none to have the lead work alone")
	fs.StringVar(&r.reviewer, "reviewer", "", "The reviewer, in a fresh session every round")
	fs.StringVar(&r.prompts, "prompts", "", "The prompt set: "+strings.Join(profile.BuiltinPromptSets(), ", ")+", a set in ~/.config/kingpin/prompts/, or a directory")
}

// bind resolves the bindings, the prompt set and the limits from the config
// and the flags.
func (r *roleFlags) bind(cfg *profile.Config) (profile.Bindings, string, error) {
	b, err := cfg.Bind(r.lead, r.sidekick, r.reviewer)
	if err != nil {
		return b, "", err
	}
	prompts := r.prompts
	if prompts == "" {
		prompts = cfg.Prompts
	}
	if prompts == "" {
		prompts = profile.DefaultPromptSet
	}
	if strings.ContainsRune(prompts, filepath.Separator) {
		// A directory: every later loop of the run reads it, from wherever it
		// is started.
		abs, err := filepath.Abs(prompts)
		if err != nil {
			return b, "", err
		}
		prompts = abs
	}
	if _, err := profile.LoadPromptSet(prompts); err != nil {
		return b, "", err
	}
	return b, prompts, nil
}

// limitFlags override the configured limits for one run.
type limitFlags struct {
	maxRounds, fullReviews, maxCheckFixes, maxTasks int
	blockOn                                         string
	checksSettle, checksWait                        time.Duration
	reviewDuringChecks                              *bool // nil when the flag is not given
	unattended                                      bool
}

func (l *limitFlags) add(fs *flag.FlagSet) {
	fs.IntVar(&l.maxRounds, "max-rounds", 0, "Stop after n reviews (default 3)")
	fs.StringVar(&l.blockOn, "block-on", "", "The lowest severity of finding that blocks a ready verdict: high, med or low (default med)")
	fs.IntVar(&l.fullReviews, "full-reviews", 0, "After n reviews, a new missing test on code already reviewed does not block (default 2)")
	fs.IntVar(&l.maxCheckFixes, "max-check-fixes", 0, "Stop after n check fixes in a row fail (default 2)")
	fs.IntVar(&l.maxTasks, "max-tasks", 0, "Stop after n delegations (default 20)")
	fs.DurationVar(&l.checksSettle, "checks-settle", 0, "Wait for GitHub's checks to start (default 60s)")
	fs.DurationVar(&l.checksWait, "checks-wait", 0, "Check wait and .kingpin.yaml timeout (default 30m)")
	// Not a BoolVar: --review-during-checks=false turns off what the config
	// turns on, and a flag that is not given leaves it.
	fs.BoolFunc("review-during-checks", "Review while GitHub's checks run (default off)", func(s string) error {
		on, err := strconv.ParseBool(s)
		if err != nil {
			return errors.New("it takes true or false")
		}
		l.reviewDuringChecks = &on
		return nil
	})
	fs.BoolVar(&l.unattended, "unattended", false, "The lead decides questions it marks cheap to undo")
}

func (l *limitFlags) limits() (profile.Limits, error) {
	if l.maxRounds < 0 || l.fullReviews < 0 || l.maxCheckFixes < 0 || l.maxTasks < 0 || l.checksSettle < 0 || l.checksWait < 0 {
		return profile.Limits{}, errors.New("limits cannot be negative")
	}
	o := profile.Limits{
		MaxRounds: l.maxRounds, BlockOn: l.blockOn, FullReviews: l.fullReviews, MaxCheckFixes: l.maxCheckFixes, MaxTasks: l.maxTasks,
		ChecksSettle: profile.Duration(l.checksSettle), ChecksWait: profile.Duration(l.checksWait),
		ReviewDuringChecks: l.reviewDuringChecks,
	}
	return o, o.Validate()
}

// runUsage describes --run, on every command but status, which says more.
const runUsage = "Its code or part of its ID (default $KINGPIN_RUN)"

// findRun resolves --run, which defaults to $KINGPIN_RUN.
func findRun(query string) (*run.Dir, error) {
	if query == "" {
		query = os.Getenv("KINGPIN_RUN")
	}
	if query == "" {
		ids, _ := run.List(run.Root())
		if len(ids) == 0 {
			return nil, fmt.Errorf("no runs under %s", run.Root())
		}
		return nil, errors.New("no run named: pass --run <code>, or set $KINGPIN_RUN; kingpin status lists the runs and their codes")
	}
	return run.Find(run.Root(), query)
}

// isTerminal reports whether f is a terminal. It asks the terminal driver:
// a character device such as /dev/null is not a terminal. It reaches the
// descriptor through SyscallConn, because Fd would put f in blocking mode.
func isTerminal(f *os.File) bool {
	sc, err := f.SyscallConn()
	if err != nil {
		return false
	}
	tty := false
	if err := sc.Control(func(fd uintptr) { tty = term.IsTerminal(int(fd)) }); err != nil {
		return false
	}
	return tty
}

// readInput reads a file, or standard input for "-".
func readInput(path string) (string, error) {
	var r io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(r)
	return string(b), err
}
