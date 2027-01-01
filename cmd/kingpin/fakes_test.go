package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jvinet/kingpin/internal/github"
	"github.com/jvinet/kingpin/internal/review"
	"github.com/jvinet/kingpin/internal/status"
)

// The test binary stands in for claude and gh when it runs under their names:
// the end-to-end tests put symlinks to it on PATH. Their state is in files
// under $FAKE_STATE, and gh reads branches from the bare repository at
// $FAKE_ORIGIN.

// fakeClaude answers a turn the way `claude -p --output-format stream-json
// --verbose` does, with the reply that fakeReply picks for the role and the
// prompt.
func fakeClaude(args []string) int {
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("2.1.337 (Claude Code)")
		return 0
	}
	id := ""
	for i, a := range args {
		if (a == "--session-id" || a == "--resume") && i+1 < len(args) {
			id = args[i+1]
		}
	}
	if !slices.Contains(args, "-p") {
		// A takeover: the person talks to the session in claude's own
		// interface, here a line read from the terminal.
		fmt.Printf("fake claude, session %s: type a line to leave\n", id)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		logTo("claude.log", fmt.Sprintf("takeover %s %q\n", id, strings.TrimSpace(line)))
		return 0
	}
	prompt, _ := io.ReadAll(os.Stdin)
	logTo("claude.log", fmt.Sprintf("%s %s %s\n", os.Getenv("KINGPIN_ROLE"), id, strings.Join(args, " ")))
	if step := leadStep(string(prompt)); os.Getenv("KINGPIN_ROLE") == "lead" && slowOnce(step) {
		// A long turn, which only a stop ends: like claude on SIGTERM, exit
		// 143 with no result record.
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM)
		<-sig
		return 143
	}
	text, err := fakeReply(os.Getenv("KINGPIN_ROLE"), string(prompt))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake claude:", err)
		return 1
	}
	out := json.NewEncoder(os.Stdout)
	_ = out.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": id})
	_ = out.Encode(map[string]any{"type": "assistant", "message": map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
	}})
	// As claude does, total_cost_usd is the session's running total over every
	// resume: each turn adds $0.01 to it.
	_ = out.Encode(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": text,
		"total_cost_usd": 0.01 * float64(countTurn(id)), "usage": map[string]any{"input_tokens": 100, "output_tokens": 20}})
	return 0
}

// countTurn counts a finished turn of session id, and returns how many it has
// had.
func countTurn(id string) int {
	path := filepath.Join(os.Getenv("FAKE_STATE"), "turns-"+id)
	b, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	n++
	_ = os.WriteFile(path, []byte(strconv.Itoa(n)), 0o600)
	return n
}

func reply(text string, v any) string {
	b, _ := json.Marshal(v)
	return text + "\n\n```json\n" + string(b) + "\n```"
}

func fakeReply(role, prompt string) (string, error) {
	switch {
	case role == "reviewer":
		var names []string
		if i := strings.Index(prompt, "## What you review"); i >= 0 {
			section := prompt[i:]
			if j := strings.Index(section, "\n## "); j >= 0 {
				section = section[:j]
			}
			for _, m := range reviewFileRE.FindAllStringSubmatch(section, -1) {
				names = append(names, m[1])
			}
		} else {
			files, err := runGit("diff", "--name-only", "origin/main...HEAD")
			if err != nil {
				return "", err
			}
			names = strings.Fields(files)
		}
		rev := review.Reviewed{Status: "reviewed", Findings: []review.Finding{}, Untested: []review.Untested{}, Behaviors: []review.Behavior{}}
		if m := reviewRound.FindStringSubmatch(prompt); m != nil && m[1] == "1" {
			// $FAKE_LOW: round 1 finds one low, which does not block at the
			// default --block-on. $FAKE_MED: one med, which does.
			// $FAKE_TWO_MED: with $FAKE_MED, a second med on feature.txt:1.
			// $FAKE_MED_AFTER_REOPEN: a review of the change since a ready
			// verdict finds one med on feature.txt:1.
			for _, sev := range []string{"low", "med"} {
				if os.Getenv("FAKE_"+strings.ToUpper(sev)) != "" {
					rev.Findings = []review.Finding{{Severity: sev, Path: "feature.txt", Line: 1, What: "the line has no full stop",
						Trigger: "read feature.txt", Consequence: "the sentence never ends"}}
				}
			}
			if os.Getenv("FAKE_TWO_MED") != "" {
				rev.Findings = append(rev.Findings, review.Finding{
					Severity: "med", Path: "feature.txt", Line: 1, What: "the line starts with a lower-case letter",
					Trigger: "read feature.txt", Consequence: "the sentence reads as a fragment"})
			}
		}
		if os.Getenv("FAKE_MED_AFTER_REOPEN") != "" && strings.Contains(prompt, "The change since round") {
			rev.Findings = append(rev.Findings, review.Finding{
				Severity: "med", Path: "feature.txt", Line: 1, What: "the line has no full stop",
				Trigger: "read feature.txt", Consequence: "the sentence never ends",
			})
		}
		for _, f := range names {
			c := review.Coverage{Path: f}
			for _, x := range rev.Findings {
				if x.Path == f {
					c.Findings++
				}
			}
			rev.Coverage = append(rev.Coverage, c)
		}
		for _, m := range ledgerEntry.FindAllStringSubmatch(prompt, -1) {
			rev.Previous = append(rev.Previous, review.Ledger{ID: m[1], State: review.StateFixed})
		}
		n, z := 2, 0
		rev.ClaimsChecked, rev.ClaimsWrong, rev.CodePaths = &n, &z, &n
		return reply("Read every hunk; nothing blocks.", rev), nil
	case role == "lead" && leadStep(prompt) == "fix":
		return fakeFix(prompt)
	case role == "lead" && leadStep(prompt) == "check-fix":
		return fakeCheckFix(prompt)
	case role == "lead" && leadStep(prompt) == "implement":
		if err := os.WriteFile("feature.txt", []byte("the feature\n"), 0o600); err != nil {
			return "", err
		}
		if _, err := runGit("add", "feature.txt"); err != nil {
			return "", err
		}
		if _, err := runGit("commit", "--quiet", "-m", "feat: add the feature"); err != nil {
			return "", err
		}
		sha, err := runGit("rev-parse", "--short=10", "HEAD")
		if err != nil {
			return "", err
		}
		return reply("Added it.", status.DoneStatus{Status: "done", Title: "feat: add the feature", Summary: "Adds feature.txt.",
			Requirements: []status.Requirement{{Requirement: "the feature exists", Commits: []string{strings.TrimSpace(sha)}, Test: "TestFeature"}},
			CodePaths:    new(1), Untested: []status.Untested{}}), nil
	case role == "lead" && leadStep(prompt) == "clarify":
		return reply("Plan: add feature.txt.", status.ReadyStatus{Status: "ready"}), nil
	}
	return "", fmt.Errorf("no reply for the %s to:\n%s", role, prompt)
}

var (
	reviewRound  = regexp.MustCompile(`round (\d+)\. A program reads`)
	ledgerEntry  = regexp.MustCompile(`(?m)^   - (R\d+-F\d+) \[`)
	toFix        = regexp.MustCompile(`(?m)^- (R\d+-F\d+) \[`)
	reviewFileRE = regexp.MustCompile(`(?m)^- (.+) \(\+\d+/-\d+\)$`)
	mergeRef     = regexp.MustCompile("Merge it in with `git merge ([^`]+)`")
	checkItem    = regexp.MustCompile(`(?m)^- (\S+) \((?:fail|cancel)\): `)
)

// fakeFix is the lead's fix. A finding the prompt asks it to fix, and a
// request, get the full stop. A conflict with the base the prompt names gets
// a merge of it, whose conflicts it settles with the PR's side. With
// $FAKE_REJECT, the first fix that has findings to fix, no request and no
// merge rejects them and commits nothing.
func fakeFix(prompt string) (string, error) {
	head := func() (string, error) {
		sha, err := runGit("rev-parse", "--short=10", "HEAD")
		return strings.TrimSpace(sha), err
	}
	// The findings to fix are above the list of those to leave.
	asked := prompt
	for _, end := range []string{"\nThe person left these findings", "\nThese findings rank below the gate"} {
		asked, _, _ = strings.Cut(asked, end)
	}
	ids := toFix.FindAllStringSubmatch(asked, -1)
	request := strings.Contains(prompt, "as the item `request`")
	ref := ""
	if m := mergeRef.FindStringSubmatch(prompt); m != nil {
		ref = m[1]
	}
	merge := ref != ""
	var fixes []status.Fix
	if os.Getenv("FAKE_REJECT") != "" && len(ids) > 0 && !request && !merge && once("reject") {
		for _, id := range ids {
			fixes = append(fixes, status.Fix{Item: id[1], Rejected: fakeRejection})
		}
		return reply("Rejected.", status.FixedStatus{Status: "fixed", Fixes: fixes}), nil
	}
	if merge {
		if _, err := runGit("merge", "--no-edit", ref); err != nil {
			if _, err := runGit("checkout", "--ours", "--", "."); err != nil {
				return "", err
			}
			if _, err := runGit("commit", "--quiet", "-am", "Merge "+ref); err != nil {
				return "", err
			}
		}
		sha, err := head()
		if err != nil {
			return "", err
		}
		fixes = append(fixes, status.Fix{Item: "conflict", Commit: sha})
	}
	if len(ids) > 0 || request {
		if err := os.WriteFile("feature.txt", []byte("the feature.\n"), 0o600); err != nil {
			return "", err
		}
		if _, err := runGit("commit", "--quiet", "-am", "fix: end the line with a full stop"); err != nil {
			return "", err
		}
		sha, err := head()
		if err != nil {
			return "", err
		}
		for _, id := range ids {
			fixes = append(fixes, status.Fix{Item: id[1], Commit: sha})
		}
		if request {
			fixes = append(fixes, status.Fix{Item: "request", Commit: sha})
		}
	}
	return reply("Fixed.", status.FixedStatus{Status: "fixed", Fixes: fixes}), nil
}

// fakeCheckFix is the lead's fix of a failing .kingpin.yaml check: it adds
// fixed.txt and commits it, answering for every failing check in the prompt.
func fakeCheckFix(prompt string) (string, error) {
	var names []string
	if _, after, ok := strings.Cut(prompt, "These checks fail on"); ok {
		for _, m := range checkItem.FindAllStringSubmatch(after, -1) {
			names = append(names, m[1])
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no failing checks in the prompt:\n%s", prompt)
	}
	if err := os.WriteFile("fixed.txt", []byte("fixed\n"), 0o600); err != nil {
		return "", err
	}
	if _, err := runGit("add", "fixed.txt"); err != nil {
		return "", err
	}
	if _, err := runGit("commit", "--quiet", "-m", "fix: add fixed.txt"); err != nil {
		return "", err
	}
	sha, err := runGit("rev-parse", "--short=10", "HEAD")
	if err != nil {
		return "", err
	}
	short := strings.TrimSpace(sha)
	var fixes []status.Fix
	for _, name := range names {
		fixes = append(fixes, status.Fix{Item: name, Commit: short})
	}
	return reply("Fixed.", status.FixedStatus{Status: "fixed", Fixes: fixes}), nil
}

// leadStep tells the lead's step from its prompt: a step's own prompt, or a
// continuation that restates what the turn is for.
func leadStep(prompt string) string {
	switch {
	case strings.Contains(prompt, "## Step: fix failing checks"):
		return "check-fix"
	case strings.Contains(prompt, "## Step: fix the review's findings"),
		strings.Contains(prompt, "## Step: do what a person asked"),
		strings.Contains(prompt, "## Step: merge "):
		return "fix"
	case strings.Contains(prompt, "## Step: Implement"), strings.Contains(prompt, "for: Implement:"):
		return "implement"
	case strings.Contains(prompt, "## Step: Clarify"), strings.Contains(prompt, "for: Clarify:"):
		return "clarify"
	}
	return ""
}

const fakeRejection = "the line is a heading, and a heading takes no full stop"

// once reports whether this call created $FAKE_STATE/name.
func once(name string) bool {
	f, err := os.OpenFile(filepath.Join(os.Getenv("FAKE_STATE"), name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// slowOnce reports whether the step's first turn should run until it is
// stopped: $FAKE_SLOW lists the steps.
func slowOnce(step string) bool {
	if step == "" || !slices.Contains(strings.Split(os.Getenv("FAKE_SLOW"), ","), step) {
		return false
	}
	return once("slow-" + step)
}

// fakeSSH stands in for ssh when the test binary runs as ssh. It accepts only
// `ssh -G -- <host>`, logs the arguments, and answers with the host mapped by
// $FAKE_STATE/ssh-hosts.
func fakeSSH(args []string) int {
	logTo("ssh.log", strings.Join(args, " ")+"\n")
	if len(args) != 3 || args[0] != "-G" || args[1] != "--" {
		fmt.Fprintln(os.Stderr, "fake ssh: only ssh -G -- <host>")
		return 255
	}
	fmt.Printf("hostname %s\nport 22\n", fakeSSHHost(args[2]))
	return 0
}

// fakeSSHHost reads $FAKE_STATE/ssh-hosts, whose lines are <host> <hostname>.
func fakeSSHHost(host string) string {
	if b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_STATE"), "ssh-hosts")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) >= 2 && f[0] == host {
				return strings.ToLower(f[1])
			}
		}
	}
	return host
}

// fakeGit stands in for git when the test binary runs as git: with
// $FAKE_GIT_FAIL set, it fails any call whose joined arguments contain that
// text and forwards the rest to $FAKE_REAL_GIT, with no old-git answers; with
// it unset, it refuses --write-tree as an old git does, answers version, and
// forwards everything else to $FAKE_REAL_GIT.
func fakeGit(args []string) int {
	if f := os.Getenv("FAKE_GIT_FAIL"); f != "" {
		if strings.Contains(strings.Join(args, " "), f) {
			fmt.Fprintf(os.Stderr, "fatal: injected failure of %s\n", f)
			return 128
		}
		return forwardGit(args)
	}
	if slices.Contains(args, "merge-tree") && slices.Contains(args, "--write-tree") {
		fmt.Fprintln(os.Stderr, "error: unknown option `write-tree'")
		return 129
	}
	if slices.Contains(args, "version") {
		fmt.Println("git version 2.37.0")
		return 0
	}
	return forwardGit(args)
}

// forwardGit sends the call to $FAKE_REAL_GIT, returning its exit status.
func forwardGit(args []string) int {
	realGit := os.Getenv("FAKE_REAL_GIT")
	if realGit == "" {
		fmt.Fprintln(os.Stderr, "fake git: FAKE_REAL_GIT is not set")
		return 1
	}
	cmd := exec.Command(realGit, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "fake git:", err)
		return 1
	}
	return 0
}

func runGit(args ...string) (string, error) {
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w: %s", args, err, out)
	}
	return string(out), nil
}

// fakeNotify records each call of the config's notify command in notify.log:
// its arguments, and the variables kingpin sets for it.
func fakeNotify(args []string) int {
	line := strings.Join(args, " ")
	for _, v := range []string{"KINGPIN_PID", "KINGPIN_RUN", "KINGPIN_RUN_CODE", "KINGPIN_QUESTIONS", "KINGPIN_PAUSED_ROLE", "KINGPIN_REASON", "KINGPIN_READY"} {
		line += fmt.Sprintf(" %s=%q", v, os.Getenv(v))
	}
	logTo("notify.log", line+"\n")
	return 0
}

func logTo(name, line string) {
	f, err := os.OpenFile(filepath.Join(os.Getenv("FAKE_STATE"), name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = f.WriteString(line)
		_ = f.Close()
	}
}

// ghState is the fake GitHub: pull requests and their comments.
type ghState struct {
	PRs      []*ghPR                `json:"prs"`
	Comments map[string][]ghComment `json:"comments"`
	NextID   int64                  `json:"next_id"`
}

type ghPR struct {
	Number int    `json:"number"`
	Head   string `json:"head"`
	Base   string `json:"base"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	// Merged is the commit a squash merge made on Base: the PR is merged.
	Merged string `json:"merged,omitempty"`
}

type ghComment struct {
	ID   int64  `json:"id"`
	URL  string `json:"html_url"`
	Body string `json:"body"`
}

func loadGH() *ghState {
	st := &ghState{Comments: map[string][]ghComment{}}
	if b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_STATE"), "gh.json")); err == nil {
		_ = json.Unmarshal(b, st)
	}
	return st
}

func (st *ghState) save() {
	b, _ := json.MarshalIndent(st, "", "  ")
	_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_STATE"), "gh.json"), b, 0o600)
}

func (st *ghState) pr(n string) *ghPR {
	for _, p := range st.PRs {
		if strconv.Itoa(p.Number) == n {
			return p
		}
	}
	return nil
}

func originRev(ref string) string {
	out, err := exec.Command("git", "--git-dir", os.Getenv("FAKE_ORIGIN"), "rev-parse", "refs/heads/"+ref).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func prJSON(p *ghPR) map[string]any {
	state, merge := "OPEN", any(nil)
	if p.Merged != "" {
		state, merge = "MERGED", map[string]string{"oid": p.Merged}
	}
	return map[string]any{
		"number": p.Number, "url": fmt.Sprintf("https://github.com/o/r/pull/%d", p.Number),
		"title": p.Title, "body": p.Body, "state": state,
		"headRefName": p.Head, "headRefOid": originRev(p.Head), "baseRefName": p.Base, "baseRefOid": originRev(p.Base),
		"isCrossRepository": false, "changedFiles": 1, "closingIssuesReferences": []any{}, "mergeCommit": merge,
		"mergeable": mergeable(p),
	}
}

// mergeable is GitHub's answer to whether an open PR merges into its base:
// CONFLICTING when a merge of origin's two branches has a conflict.
func mergeable(p *ghPR) string {
	if p.Merged != "" {
		return "UNKNOWN"
	}
	err := exec.Command("git", "--git-dir", os.Getenv("FAKE_ORIGIN"), "merge-tree", "--write-tree", "refs/heads/"+p.Base, "refs/heads/"+p.Head).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return "MERGEABLE"
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return "CONFLICTING"
	}
	return "UNKNOWN"
}

// fakeMerge squash-merges a PR on origin, as GitHub does with
// --match-head-commit: only while the PR's head is that commit. With
// $FAKE_MERGE_GATE set, it first writes merging in that directory, and waits
// for a file named go there.
func fakeMerge(st *ghState, args []string) int {
	if gate := os.Getenv("FAKE_MERGE_GATE"); gate != "" {
		_ = os.WriteFile(filepath.Join(gate, "merging"), nil, 0o600)
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(gate, "go")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				fmt.Fprintln(os.Stderr, "fake gh: no go in", gate)
				return 1
			}
		}
	}
	p := st.pr(args[2])
	head := originRev(p.Head)
	if head != flagValue(args, "--match-head-commit") {
		fmt.Fprintln(os.Stderr, "Head branch was modified. Review and try the merge again.")
		return 1
	}
	git := func(a ...string) string {
		out, err := exec.Command("git", append([]string{"--git-dir", os.Getenv("FAKE_ORIGIN")}, a...)...).Output()
		if err != nil {
			fmt.Fprintf(os.Stderr, "fake gh: git %v: %v\n", a, err)
			os.Exit(1)
		}
		return strings.TrimSpace(string(out))
	}
	commit := git("commit-tree", head+"^{tree}", "-p", originRev(p.Base), "-m", fmt.Sprintf("%s (#%d)", p.Title, p.Number))
	git("update-ref", "refs/heads/"+p.Base, commit)
	if slices.Contains(args, "--delete-branch") {
		git("update-ref", "-d", "refs/heads/"+p.Head)
	}
	p.Merged = commit
	st.save()
	return 0
}

func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

var (
	filesPath    = regexp.MustCompile(`^repos/o/r/pulls/(\d+)/files\?per_page=100$`)
	commentsPath = regexp.MustCompile(`^repos/o/r/issues/(\d+)/comments(\?per_page=100)?$`)
)

// fakeGH answers the gh calls kingpin makes, for the repository o/r.
func fakeGH(args []string) int {
	logTo("gh.log", strings.Join(args, " ")+"\n")
	st := loadGH()
	out := json.NewEncoder(os.Stdout)
	sub := strings.Join(args[:min(2, len(args))], " ")
	switch {
	case sub == "auth status":
		if !slices.Contains(args, "--json") {
			fmt.Fprintln(os.Stderr, "You are not logged into any accounts")
			return 1
		}
		outBytes := []byte(`{"hosts":{}}`)
		if b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_STATE"), "gh-auth.json")); err == nil {
			outBytes = b
		}
		_, _ = os.Stdout.Write(outBytes)
		if b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_STATE"), "gh-auth.exit")); err == nil {
			if code, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && code != 0 {
				return code
			}
		}
		return 0
	case sub == "repo view":
		if b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_STATE"), "gh-repo-view.err")); err == nil {
			_, _ = os.Stderr.Write(b)
			return 1
		}
		git := os.Getenv("FAKE_REAL_GIT")
		if git == "" {
			git = "git"
		}
		remoteLines, _ := exec.Command(git, "config", "--get-regexp", `^remote\..*\.url$`).Output()
		authHosts := map[string]json.RawMessage{}
		if b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_STATE"), "gh-auth.json")); err == nil {
			var auth struct {
				Hosts map[string]json.RawMessage `json:"hosts"`
			}
			if json.Unmarshal(b, &auth) == nil && auth.Hosts != nil {
				authHosts = auth.Hosts
			}
		}
		known := false
		for _, line := range strings.Split(string(remoteLines), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			host := fakeSSHHost(github.HostOf(fields[1]))
			if host == "ssh.github.com" {
				host = "github.com"
			}
			if host == "github.com" {
				known = true
				break
			}
			if _, ok := authHosts[host]; ok && host != "" {
				known = true
				break
			}
		}
		if !known {
			fmt.Fprintln(os.Stderr, "none of the git remotes configured for this repository point to a known GitHub host. To tell gh about a new GitHub host, please use `gh auth login`")
			return 1
		}
		_ = out.Encode(map[string]any{"nameWithOwner": "o/r", "defaultBranchRef": map[string]any{"name": "main"},
			"viewerDefaultMergeMethod": "SQUASH", "squashMergeAllowed": true})
	case sub == "issue view":
		repo := flagValue(args, "--repo")
		if repo != "o/r" {
			fmt.Fprintf(os.Stderr, "GraphQL: Could not resolve to a Repository with the name '%s'.\n", repo)
			return 1
		}
		n, _ := strconv.Atoi(args[2])
		state := "OPEN"
		if b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_STATE"), "gh-issue-state")); err == nil {
			if s := strings.TrimSpace(string(b)); s != "" {
				state = s
			}
		}
		_ = out.Encode(map[string]any{
			"number": n,
			"title":  "Add the feature",
			"body":   "The repository needs feature.txt.",
			"url":    fmt.Sprintf("https://github.com/o/r/issues/%d", n),
			"state":  state,
		})
	case sub == "pr merge":
		return fakeMerge(st, args)
	case sub == "pr list":
		list := []any{}
		for _, p := range st.PRs {
			if p.Head == flagValue(args, "--head") {
				list = append(list, prJSON(p))
			}
		}
		_ = out.Encode(list)
	case sub == "pr create":
		body, _ := os.ReadFile(flagValue(args, "--body-file"))
		p := &ghPR{Number: len(st.PRs) + 1, Head: flagValue(args, "--head"), Base: flagValue(args, "--base"), Title: flagValue(args, "--title"), Body: string(body)}
		st.PRs = append(st.PRs, p)
		st.save()
		fmt.Printf("https://github.com/o/r/pull/%d\n", p.Number)
	case sub == "pr view":
		p := st.pr(args[2])
		if p == nil {
			fmt.Fprintln(os.Stderr, "no pull requests found")
			return 1
		}
		_ = out.Encode(prJSON(p))
	case sub == "pr edit":
		body, _ := os.ReadFile(flagValue(args, "--body-file"))
		st.pr(args[2]).Body = string(body)
		st.save()
	case sub == "pr checks":
		// $FAKE_CI_PENDING: ci still runs for that many reads of the checks.
		bucket := "pass"
		if n, _ := strconv.Atoi(os.Getenv("FAKE_CI_PENDING")); n > 0 {
			reads := filepath.Join(os.Getenv("FAKE_STATE"), "ci-reads")
			b, _ := os.ReadFile(reads)
			if len(b) < n {
				bucket = "pending"
			}
			_ = os.WriteFile(reads, append(b, '.'), 0o600)
		}
		_ = out.Encode([]map[string]string{{"name": "ci", "bucket": bucket, "link": "https://ci.example/1"}})
	case sub == "api --method":
		m := commentsPath.FindStringSubmatch(args[3])
		body, _ := os.ReadFile(strings.TrimPrefix(flagValue(args, "-F"), "body=@"))
		st.NextID++
		c := ghComment{ID: st.NextID, URL: fmt.Sprintf("https://github.com/o/r/pull/%s#issuecomment-%d", m[1], st.NextID), Body: string(body)}
		st.Comments[m[1]] = append(st.Comments[m[1]], c)
		st.save()
		_ = out.Encode(c)
	case len(args) > 1 && args[0] == "api" && filesPath.MatchString(args[1]):
		p := st.pr(filesPath.FindStringSubmatch(args[1])[1])
		numstat, _ := exec.Command("git", "--git-dir", os.Getenv("FAKE_ORIGIN"), "diff", "--numstat", p.Base+"..."+p.Head).Output()
		files := []map[string]any{}
		for _, l := range strings.Split(strings.TrimSpace(string(numstat)), "\n") {
			if f := strings.Fields(l); len(f) == 3 {
				a, _ := strconv.Atoi(f[0])
				d, _ := strconv.Atoi(f[1])
				files = append(files, map[string]any{"filename": f[2], "additions": a, "deletions": d})
			}
		}
		_ = out.Encode([]any{files})
	case len(args) > 1 && args[0] == "api" && commentsPath.MatchString(args[1]):
		cs := st.Comments[commentsPath.FindStringSubmatch(args[1])[1]]
		if cs == nil {
			cs = []ghComment{}
		}
		_ = out.Encode([]any{cs})
	default:
		fmt.Fprintf(os.Stderr, "fake gh: unexpected call: %q\n", args)
		return 2
	}
	return 0
}
