package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/jvinet/kingpin/internal/console"
	"github.com/jvinet/kingpin/internal/tui"
)

// helpWidth is the column the help pages wrap at.
const helpWidth = 80

// intro opens kingpin's own help page.
const intro = "kingpin runs a coding workflow in which any model can fill any role: a lead " +
	"that plans and decides, an optional sidekick that does the work the lead " +
	"delegates, and a reviewer. Each role is a profile: a harness (claude, pi or " +
	"hax), a model and an effort."

// page is a command's help page. The flags' descriptions come from the
// command's own flag set, so a page cannot describe a flag the command does
// not have. The page puts the flags in groups, and placeholders names the
// value each one takes.
type page struct {
	summary  string   // one line: in kingpin's command list, and atop the page
	usage    []string // each follows "kingpin <command> "
	about    string   // paragraphs after the usage, separated by blank lines
	groups   []group
	view     bool // the command opens the full-screen view: list its keys
	console  bool // the command runs a loop, under the view or a console: list what the console takes
	examples []string
	exits    bool // the command runs a loop: list its exit statuses
}

// group is a titled group of flags, with a note under them.
type group struct {
	title string
	flags []string
	note  string
}

// sections order kingpin's commands on its own help page.
var sections = []struct {
	title string
	names []string
}{
	{"Start a run", []string{"ship", "review"}},
	{"Work with a run", []string{"status", "watch", "steer", "answer", "resume", "cancel"}},
	{"Clean up", []string{"prune"}},
	{"More", []string{"help", "version"}},
}

// placeholders name the value each flag takes, the same on every page.
var placeholders = map[string]string{
	"file":            "path",
	"base":            "branch",
	"publish":         "way",
	"branch":          "name",
	"worktree":        "dir",
	"lead":            "profile",
	"sidekick":        "profile",
	"reviewer":        "profile",
	"prompts":         "set",
	"max-rounds":      "n",
	"block-on":        "severity",
	"full-reviews":    "n",
	"max-check-fixes": "n",
	"max-tasks":       "n",
	"checks-settle":   "duration",
	"checks-wait":     "duration",
	"run":             "run",
	"message":         "text",
	"fix":             "findings",
	"dismiss":         "findings",
	"role":            "role",
	"to":              "role",
	"older-than":      "age",
}

var (
	rolesGroup = group{
		title: "Roles",
		flags: []string{"lead", "sidekick", "reviewer", "prompts"},
		note: "A <profile> is a name from ~/.config/kingpin/config.yaml, or " +
			"harness:model[:effort], such as claude:opus:high. A flag binds the role " +
			"for this run, in place of the config's binding.",
	}
	displayGroup = group{
		title: "Display",
		flags: []string{"plain"},
		note: "On a terminal, the run shows in a full-screen view: its timeline, " +
			"its events, and a line at the bottom to message the lead. Off a " +
			"terminal, on one whose $TERM is dumb or unset, or with --plain, it " +
			"prints one line per event and reads lines at a prompt.",
	}
	limitFlagNames = []string{"max-rounds", "block-on", "full-reviews", "max-check-fixes", "max-tasks", "checks-settle", "checks-wait", "review-during-checks", "unattended"}
	limitsGroup    = group{
		title: "Limits",
		flags: limitFlagNames,
		note:  "A limit flag overrides the config for this run. A default applies when neither sets the limit.",
	}
)

var pages = map[string]page{
	"ship": {
		summary: "Take an issue to a PR, or a branch, ready to merge",
		usage:   []string{"<issue> [flags]", "--file <path> [flags]", "[flags]"},
		about: "<issue> is a GitHub issue number or URL. --file reads an issue written " +
			"locally: its first line is the title, and the rest is the body. With " +
			"neither, kingpin opens your editor on a template.\n\n" +
			"kingpin creates a worktree and a branch, and runs the loop in the " +
			"foreground: clarify, implement, open the PR, then checks, review and fixes " +
			"until a review finds the PR ready. It never merges on its own: :merge in " +
			"the view merges the PR when you ask. When origin is not on GitHub, ship " +
			"pushes the branch to origin and opens no PR, and keeps the description and " +
			"the review comments in the run directory. With no origin, it pushes " +
			"nothing: the branch stays in the repository and holds the work, and the " +
			"base branch is the one checked out in the primary checkout. --publish " +
			"chooses instead.",
		groups: []group{
			{title: "Issue and branch", flags: []string{"file", "base", "publish", "branch", "worktree"}},
			rolesGroup,
			limitsGroup,
			displayGroup,
		},
		view:    true,
		console: true,
		examples: []string{
			"kingpin ship 123",
			"kingpin ship 123 --lead claude:opus:high --sidekick none",
			"kingpin ship --file issue.md --max-rounds 5",
		},
		exits: true,
	},
	"review": {
		summary: "Take an existing PR, or a branch, through checks, review and fixes",
		usage:   []string{"<pr|branch> [flags]"},
		about: "<pr> is a PR number or URL. kingpin creates a worktree on the PR's " +
			"branch, and runs rounds of checks, review and fixes in the foreground until " +
			"a review finds the PR ready. It never merges on its own: :merge in the " +
			"view merges the PR when you ask.\n\n" +
			"When origin is not on GitHub, or with --publish branch, the argument is a " +
			"branch on origin: kingpin fetches it, makes the worktree on it, and pushes " +
			"the fixes to it. With no origin, or with --publish local, it is a local " +
			"branch, and fixes are commits on it. A branch named 123 is a branch. The " +
			"base is --base; otherwise origin's HEAD for a branch on origin, and the " +
			"branch checked out in the primary checkout for a local branch. --file says " +
			"what the branch is for: its first line " +
			"is the title, and the rest is the body. Without it, the branch's commit " +
			"messages say it, under the branch's name. The branch stays at the run's " +
			"end, and after :merge.",
		groups: []group{
			{title: "Branch and description", flags: []string{"publish", "base", "file"}},
			{title: "Worktree", flags: []string{"worktree"}},
			rolesGroup,
			limitsGroup,
			displayGroup,
		},
		view:    true,
		console: true,
		examples: []string{
			"kingpin review 456",
			"kingpin review 456 --reviewer claude:opus:high --block-on high",
			"kingpin review kingpin/fix-login --base main",
			"kingpin review fix-login --publish local --file why.md",
		},
		exits: true,
	},
	"resume": {
		summary: "Go on with a stopped run, in the foreground",
		usage:   []string{"[flags]"},
		about: "Picks the run up where it stopped, or where its loop exited. A run " +
			"that stopped at --max-rounds goes on only with a higher --max-rounds: " +
			"with the same one, it reads the same review and stops again.\n\n" +
			"After a ready verdict, --fix reopens the run, and its lead fixes findings " +
			"of the last review, which did not block: <findings> is a list of " +
			"finding IDs, such as R2-F3, and severities, such as low or nit, or all, " +
			"or none. --message says what else the lead is to do, and the lead " +
			"answers for it. When the PR now conflicts with its base branch, the lead " +
			"merges the base in, and needs neither findings nor a message for that. " +
			"The PR must be open and still at the commit that review read. In a run " +
			"with no PR, origin's branch must be at it, or, with no remote, the local " +
			"branch must be at it and the base branch must not already hold it. A review " +
			"of the fix follows, at the run's --block-on: it covers the change since the " +
			"ready verdict, and a finding on older code does not block unless it ranks " +
			"high or re-lists an earlier finding; a finding that re-lists one a person " +
			"dismissed does not block at all.\n\n" +
			"When the lead's fix of a review's findings rejects them and makes no commit, " +
			"the run stops. --message then has the lead fix them after all. --dismiss " +
			"accepts the lead's rejections: <findings> is a list of finding IDs that the " +
			"lead rejected, such as R2-F1, or all. kingpin records each dismissal, and a " +
			"dismissed finding does not block. The review step reads the round's findings " +
			"again: the run ends ready when nothing else blocks, and the lead gets what is " +
			"left otherwise. A dismissal starts no round and no review. --message with " +
			"--dismiss is for the lead's next turn: the fix of what still blocks, or, " +
			"when the run ends ready, the first turn of a later reopen.",
		groups: []group{
			{title: "Run", flags: []string{"run", "message", "fix", "dismiss"}},
			{title: "Limits", flags: limitFlagNames, note: "A limit flag replaces the run's limit from now on."},
			displayGroup,
		},
		view:    true,
		console: true,
		examples: []string{
			"kingpin resume --run K7QX",
			`kingpin resume --run 123-fix-login --max-rounds 5 --message "Go on"`,
			"kingpin resume --run K7QX --fix R2-F3,R2-F5",
			`kingpin resume --run K7QX --fix none --message "Keep the old flag as an alias"`,
			"kingpin resume --run K7QX --dismiss R2-F1",
		},
		exits: true,
	},
	"status": {
		summary: "List the runs, or show one in detail",
		usage:   []string{"[flags]"},
		about: "With no run named, status lists every run, newest first, with its code: " +
			"four characters, such as K7QX, that --run takes. With --run, or " +
			"$KINGPIN_RUN, it shows that run in detail: its roles and their usage, the " +
			"step and round, the turn in flight, the questions it waits on, and the " +
			"command that opens each role's session.",
		groups:   []group{{title: "Flags", flags: []string{"run", "all"}}},
		examples: []string{"kingpin status", "kingpin status --run K7QX"},
	},
	"watch": {
		summary: "Show a run's events as they happen",
		usage:   []string{"[flags]"},
		about: "On a terminal, opens the full-screen view on the run, whether a loop " +
			"runs it or not, until you leave it. Off a terminal, on one whose $TERM " +
			"is dumb or unset, or with --plain, --role or --no-follow, prints one " +
			"line per event, and follows the run until it ends. Ctrl-C stops the " +
			"watching, not the run.",
		groups:   []group{{title: "Flags", flags: []string{"run", "plain", "role", "no-follow"}}},
		view:     true,
		examples: []string{"kingpin watch --run K7QX", "kingpin watch --run 123-fix-login --role reviewer --no-follow"},
	},
	"steer": {
		summary: "Send a message to the lead or the sidekick",
		usage:   []string{"[flags] <message>"},
		about: "If that role's turn is running, kingpin stops it and continues the " +
			"session with the message. If not, the message waits at the top of the " +
			"role's next turn. The reviewer takes no messages.",
		groups: []group{{title: "Flags", flags: []string{"run", "to"}}},
		examples: []string{
			`kingpin steer --run K7QX "Keep the old API too"`,
			`kingpin steer --run 123-fix-login --to sidekick "Run the tests with -race"`,
		},
	},
	"answer": {
		summary: "Answer the questions a run is waiting on",
		usage:   []string{"[flags]"},
		about: "Opens your editor on the open questions, after the lead's reply that " +
			"asked them, each with its options under their letters and the lead's " +
			"recommendation. A letter picks that option, and an answer left blank " +
			"takes the recommendation.",
		groups:   []group{{title: "Flags", flags: []string{"run", "file", "defaults"}}},
		examples: []string{"kingpin answer --run K7QX", "kingpin answer --run 123-fix-login --defaults"},
	},
	"cancel": {
		summary: "End a run",
		usage:   []string{"[flags]"},
		about: "Ends the run, and stops its running turn, or with no loop running, the worker or .kingpin.yaml check that a loop which died left. Its worktree is removed unless " +
			"something in it is uncommitted or unpushed, and a ship run's local branch " +
			"with it. In a ship run with no remote the branch holds the work and always " +
			"stays, and the note gives `git branch -D <branch>` for a person who wants " +
			"it gone; a review run's branch stays with no such note. Origin's branch and " +
			"the PR stay, and for a ship run it prints the " +
			"command that closes the PR, or, with no PR, the one that deletes the " +
			"branch on origin. Leaving a run instead keeps all of it for kingpin " +
			"resume.",
		groups:   []group{{title: "Flags", flags: []string{"run"}}},
		examples: []string{"kingpin cancel --run K7QX"},
	},
	"prune": {
		summary: "Delete old runs",
		usage:   []string{"--older-than <age> [flags]"},
		about: "Deletes the runs that have ended and whose last event, which kingpin " +
			"status lists, is older than <age>: weeks, days or hours, as in 2w, 7d, " +
			"36h or 1w3d. An ended run's worktree stays as the run's end left it.\n\n" +
			"With --incomplete, prune deletes the runs that have not ended too, but " +
			"never one that a loop is running. First it does what kingpin cancel " +
			"does: it stops the worker, and the .kingpin.yaml check, that a loop which died left running, and " +
			"removes the worktree, and a ship run's local branch, unless something " +
			"in them is uncommitted or unpushed. In a ship run with no remote the branch " +
			"holds the work and always stays, and the note gives `git branch -D <branch>` " +
			"for a person who wants it gone; a review run's branch stays with no such " +
			"note. A run whose worktree stays is kept, " +
			"for kingpin resume. A worktree or a PR that a newer run names is that " +
			"run's, and stays as it is.\n\n" +
			"No later run is given a deleted run's code.",
		groups:   []group{{title: "Flags", flags: []string{"older-than", "incomplete", "dry-run"}}},
		examples: []string{"kingpin prune --older-than 2w", "kingpin prune --older-than 7d --incomplete --dry-run"},
	},
	"help": {
		summary: "Show the help for kingpin, or for a command",
		usage:   []string{"[<command>]"},
	},
	"version": {
		summary: "Print kingpin's version",
		usage:   []string{""},
	},
}

// exitStatuses are the exit statuses of a command that runs a loop.
var exitStatuses = [][2]string{
	{"0", "A review found the PR or branch ready to merge"},
	{"1", "The run stopped, or ended without a ready verdict, or kingpin failed"},
	{"2", "kingpin could not act on the command line"},
}

// help prints kingpin's help page, or a command's.
func help(args []string) int {
	switch {
	case len(args) == 0:
		printHelp(renderTop)
		return 0
	case len(args) > 1:
		fmt.Fprintln(os.Stderr, "kingpin help: name one command\nRun 'kingpin help' for the commands.")
		return exitUsage
	}
	name := args[0]
	if f, ok := commands[name]; ok {
		// A command prints its own page on --help, from its own flags,
		// before it does anything else.
		return f(context.Background(), []string{"--help"})
	}
	if _, ok := pages[name]; ok {
		printHelp(func(bold bool) string { return renderPage(name, nil, bold) })
		return 0
	}
	fmt.Fprintf(os.Stderr, "kingpin help: unknown command %q\nRun 'kingpin help' for the commands.\n", name)
	return exitUsage
}

// usageError reports a command line kingpin cannot act on, and where to read
// the command's usage.
func usageError(cmd, format string, a ...any) int {
	fmt.Fprintf(os.Stderr, "kingpin %s: %s\nRun 'kingpin help %s' for usage.\n", cmd, fmt.Sprintf(format, a...), cmd)
	return exitUsage
}

// printHelp prints a help page to standard output.
func printHelp(render func(bold bool) string) {
	fmt.Fprint(os.Stdout, render(styled(isTerminal(os.Stdout), os.Getenv)))
}

// styled reports whether output carries ANSI styles: the help's bold
// headings, and the colors of the console and of kingpin watch. Only on a
// terminal, and not when $NO_COLOR is set or $TERM is dumb.
func styled(tty bool, getenv func(string) string) bool {
	return tty && getenv("NO_COLOR") == "" && getenv("TERM") != "dumb"
}

// canView says whether the full-screen view can run: stdin and stdout are
// both terminals, and $TERM names one that can move the cursor. Emacs's
// shell, for one, is a terminal with TERM=dumb. With no $TERM, Bubble Tea
// styles nothing, and the view could not show its cursor.
func canView(stdin, stdout bool, getenv func(string) string) bool {
	t := getenv("TERM")
	return stdin && stdout && t != "" && t != "dumb"
}

// renderTop is kingpin's own help page.
func renderTop(bold bool) string {
	blocks := []string{
		paragraphs(intro, 0),
		heading("Usage", bold) + "\n  kingpin <command> [flags]",
	}
	w := 0
	for _, s := range sections {
		for _, n := range s.names {
			w = max(w, utf8.RuneCountInString(n))
		}
	}
	for _, s := range sections {
		rows := make([][2]string, len(s.names))
		for i, n := range s.names {
			rows[i] = [2]string{n, pages[n].summary}
		}
		blocks = append(blocks, heading(s.title, bold)+"\n"+table(rows, w))
	}
	blocks = append(blocks, paragraphs("Run 'kingpin help <command>' for a command's flags and examples.\n\n"+
		"The config is ~/.config/kingpin/config.yaml: profiles, role bindings, the prompt set and limits.", 0))
	return strings.Join(blocks, "\n\n") + "\n"
}

// renderPage is a command's help page. Its flags come from fs, which is nil
// for a command that has none. A flag that no group lists is shown under
// "Other flags", so that a page never hides one.
func renderPage(name string, fs *flag.FlagSet, bold bool) string {
	pg := pages[name]
	usage := make([]string, len(pg.usage))
	for i, u := range pg.usage {
		usage[i] = strings.TrimRight("  kingpin "+name+" "+u, " ")
	}
	blocks := []string{
		pg.summary + ".",
		heading("Usage", bold) + "\n" + strings.Join(usage, "\n"),
	}
	if pg.about != "" {
		blocks = append(blocks, paragraphs(pg.about, 0))
	}

	groups := pg.groups
	if fs != nil {
		listed := map[string]bool{}
		for _, g := range groups {
			for _, n := range g.flags {
				listed[n] = true
			}
		}
		var other []string
		fs.VisitAll(func(f *flag.Flag) {
			if !listed[f.Name] {
				other = append(other, f.Name)
			}
		})
		if len(other) > 0 {
			groups = append(groups, group{title: "Other flags", flags: other})
		}
	}
	// One column for every flag on the page, so its groups line up.
	rows := make([][][2]string, len(groups))
	w := 0
	for i, g := range groups {
		for _, n := range g.flags {
			var f *flag.Flag
			if fs != nil {
				f = fs.Lookup(n)
			}
			if f == nil {
				continue
			}
			left := flagName(f)
			w = max(w, utf8.RuneCountInString(left))
			rows[i] = append(rows[i], [2]string{left, flagUsage(f)})
		}
	}
	for i, g := range groups {
		if len(rows[i]) == 0 {
			continue
		}
		b := heading(g.title, bold) + "\n" + table(rows[i], w)
		if g.note != "" {
			b += "\n\n" + paragraphs(g.note, 2)
		}
		blocks = append(blocks, b)
	}

	if pg.view {
		keys := tui.Keys(pg.console)
		rows, cw := make([][2]string, len(keys)), 0
		for i, k := range keys {
			rows[i] = [2]string{k.Keys, k.Does}
			cw = max(cw, utf8.RuneCountInString(k.Keys))
		}
		blocks = append(blocks, heading("In the full-screen view", bold)+"\n"+table(rows, cw))
	}
	if pg.console {
		rows, cw := make([][2]string, len(console.Inputs)), 0
		for i, in := range console.Inputs {
			rows[i] = [2]string{in.Keys, in.Does}
			cw = max(cw, utf8.RuneCountInString(in.Keys))
		}
		blocks = append(blocks, heading("At the --plain console", bold)+"\n"+table(rows, cw))
	}
	if len(pg.examples) > 0 {
		blocks = append(blocks, heading("Examples", bold)+"\n  "+strings.Join(pg.examples, "\n  "))
	}
	if pg.exits {
		blocks = append(blocks, heading("Exit status", bold)+"\n"+table(exitStatuses, 1))
	}
	return strings.Join(blocks, "\n\n") + "\n"
}

// flagName is how a page shows a flag: --name, and the value it takes.
func flagName(f *flag.Flag) string {
	if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
		return "--" + f.Name
	}
	p := placeholders[f.Name]
	if p == "" {
		p = "value"
	}
	return "--" + f.Name + " <" + p + ">"
}

// flagUsage is a flag's description, with its default when it has one.
// Flags whose default comes from the config say so in their own words.
func flagUsage(f *flag.Flag) string {
	switch f.DefValue {
	case "", "0", "false", "0s":
		return f.Usage
	}
	return f.Usage + " (default " + f.DefValue + ")"
}

// heading is a section's title.
func heading(title string, bold bool) string {
	if bold {
		return "\033[1m" + title + ":\033[0m"
	}
	return title + ":"
}

// table lays out rows of two columns, indented by two spaces: the first
// padded to width, the second wrapped at helpWidth, its lines aligned.
func table(rows [][2]string, width int) string {
	col := 2 + width + 2
	var lines []string
	for _, r := range rows {
		left := "  " + r[0]
		desc := wrap(r[1], max(helpWidth-col, 20))
		if len(desc) == 0 {
			lines = append(lines, left)
			continue
		}
		lines = append(lines, left+strings.Repeat(" ", col-utf8.RuneCountInString(left))+desc[0])
		for _, d := range desc[1:] {
			lines = append(lines, strings.Repeat(" ", col)+d)
		}
	}
	return strings.Join(lines, "\n")
}

// paragraphs wraps text, whose paragraphs are separated by blank lines, at
// helpWidth, indenting every line by indent spaces.
func paragraphs(text string, indent int) string {
	pad := strings.Repeat(" ", indent)
	var out []string
	for _, p := range strings.Split(text, "\n\n") {
		lines := wrap(p, helpWidth-indent)
		for i := range lines {
			lines[i] = pad + lines[i]
		}
		out = append(out, strings.Join(lines, "\n"))
	}
	return strings.Join(out, "\n\n")
}

// wrap breaks text into lines of at most width columns, between words. A
// word longer than width gets a line of its own.
func wrap(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		switch {
		case line == "":
			line = word
		case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) <= width:
			line += " " + word
		default:
			lines = append(lines, line)
			line = word
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
