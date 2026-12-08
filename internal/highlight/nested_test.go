package highlight

import (
	"strings"
	"testing"
)

// A here-document that python reads is colored as python, and bash takes
// back over at the line that ends it. The commands are the shape workers
// run: a python heredoc after a cd.
func TestBashColorsAPythonHereDocument(t *testing.T) {
	src := "cd /x && python3 - <<'EOF'\nimport os\ns = open(p).read()  # c\nEOF\ngit status\n"
	expect(t, Bash, src, []want{
		{"cd", Command},
		{"python3", Command},
		{"<<", Operator},
		{"import", Keyword},
		{" os\ns ", Plain},
		{"=", Operator},
		{"open", Command},
		{"# c", Comment},
		{"EOF", Operator},
		{"git", Command},
	})
}

func TestBashColorsSQLForPsqlAndSqlite(t *testing.T) {
	expect(t, Bash, "psql \"$DB\" <<'SQL'\nSELECT count(*) FROM t; -- n\nSQL\n", []want{
		{"psql", Command},
		{"$DB", Variable},
		{"SELECT", Keyword},
		{" count(", Plain},
		{"*", Operator},
		{"-- n", Comment},
	})
	expect(t, Bash, "sqlite3 db.sqlite <<EOF\nselect 1;\nEOF\n", []want{
		{"select", Keyword},
		{"1", Number},
	})
	expect(t, Bash, `psql -X -Atc "SELECT 'a'"`, []want{
		{"SELECT", Keyword},
		{"'a'", String},
	})
	expect(t, Bash, `psql -d db --command 'DELETE FROM t'`, []want{
		{"DELETE", Keyword},
	})
}

// The script after -c is colored in its language, through the wrappers that
// run a program, and through option clusters that end in c.
func TestBashColorsTheScriptAfterC(t *testing.T) {
	expect(t, Bash, "uv run --quiet python -c 'print(len(x))'", []want{
		{"uv", Command},
		{"print", Command},
		{"(", Plain},
		{"len", Command},
	})
	expect(t, Bash, "timeout 30 env A=1 python3 -I -c 'pass'", []want{
		{"pass", Keyword},
	})
	expect(t, Bash, "sudo -u postgres python3.12 -Ic 'import x'", []want{
		{"import", Keyword},
	})
	expect(t, Bash, "bash -o pipefail -lc 'for i in 1; do echo $i; done'", []want{
		{"for", Keyword},
		{"echo", Command},
		{"$i", Variable},
		{"done", Keyword},
	})
}

// Text bash changes before the program reads it, or that the program does
// not read as code, stays a string.
func TestBashLeavesStringsThatAreNotScripts(t *testing.T) {
	// bash expands $HOME, so python reads something else.
	expect(t, Bash, "python3 - <<EOF\nprint(\"$HOME\")\nEOF\n", []want{
		{"print(\"", String},
		{"$HOME", Variable},
	})
	// cat is no interpreter.
	expect(t, Bash, "cat <<'EOF'\nimport os\nEOF\n", []want{
		{"import os\n", String},
	})
	// A script file ends python's options: -c is the script's.
	expect(t, Bash, "python3 script.py -c 'import x'", []want{
		{"'import x'", String},
	})
	// After a backslash, the text in the source is not the text python gets.
	expect(t, Bash, `python3 -c "print(\"hi\")"`, []want{
		{`"print(\"hi\")"`, String},
	})
	// A module takes the rest of the line: its name ends the options.
	expect(t, Bash, "python3 -m json.tool -c 'import x'", []want{
		{"'import x'", String},
	})
	// grep's -c counts.
	expect(t, Bash, "grep -c 'import x' f", []want{
		{"'import x'", String},
	})
}

// A script that its language can't color stays the string bash sees.
func TestBashKeepsAScriptThatDoesNotColorAString(t *testing.T) {
	expect(t, Bash, "bash -c 'if then fi'", []want{
		{"'if then fi'", String},
	})
	expect(t, Bash, "psql -c 'SET NAMES SJIS'", []want{
		{"'SET NAMES SJIS'", String},
	})
}

func TestNamed(t *testing.T) {
	for name, want := range map[string]Lang{
		"bash": Bash, "sh": Bash, "Shell": Bash, "zsh": Bash,
		"python": Python, "py": Python, "python3": Python,
		"sql": SQL, "postgresql": SQL, "psql": SQL, "sqlite": SQL,
		"bash title=x": Bash, "": None, "go": None, "json": None, "console": None,
	} {
		if got := Named(name); got != want {
			t.Errorf("Named(%q) = %q, want %q", name, got, want)
		}
	}
}

// markdownClasses returns the class of each byte of src, from runs that
// must join back to src.
func markdownClasses(t *testing.T, src string) []Class {
	t.Helper()
	var out []Class
	var joined strings.Builder
	for _, s := range Markdown(src) {
		joined.WriteString(s.Text)
		for range len(s.Text) {
			out = append(out, s.Class)
		}
	}
	if joined.String() != src {
		t.Fatalf("the spans join to %q, not the source", joined.String())
	}
	return out
}

// expectMarkdown is expect, for Markdown.
func expectMarkdown(t *testing.T, src string, wants []want) {
	t.Helper()
	got := markdownClasses(t, src)
	from := 0
	for _, w := range wants {
		at := strings.Index(src[from:], w.sub)
		if at < 0 {
			t.Fatalf("%q is not in the source after byte %d", w.sub, from)
		}
		at += from
		for i := at; i < at+len(w.sub); i++ {
			if got[i] != w.class {
				t.Errorf("%q: byte %d (%q) is %s, want %s", w.sub, i-at, src[i], name(got[i]), name(w.class))
				break
			}
		}
		from = at + len(w.sub)
	}
}

func TestMarkdownColorsFencedCode(t *testing.T) {
	src := "Run this, then `if` it:\n\n```bash\nif true; then echo hi; fi\n```\n\nand this:\n" +
		"~~~ python title=x\ndef f(): return 1\n~~~~\n\n```sql\nSELECT 1;\n```\n"
	expectMarkdown(t, src, []want{
		{"Run this, then `if` it:\n\n", Plain},
		{"```bash", Comment},
		{"if", Keyword},
		{"echo", Command},
		{"fi", Keyword},
		{"```", Comment},
		{"\n\nand this:\n", Plain},
		{"~~~ python title=x", Comment},
		{"def", Keyword},
		{"f", Command},
		{"~~~~", Comment},
		{"SELECT", Keyword},
		{"1", Number},
		{"```", Comment},
	})
}

func TestMarkdownLeavesOtherTextPlain(t *testing.T) {
	// A language with no lexer: the fences recede, the code is plain.
	expectMarkdown(t, "```json\n{\"status\": \"done\"}\n```\n", []want{
		{"```json", Comment},
		{"{\"status\": \"done\"}\n", Plain},
		{"```", Comment},
	})
	// A closing fence must be at least as long as the opening one, so
	// ``` inside a ```` block is code.
	expectMarkdown(t, "````python\nx = 1\n```\ny = 2\n````\n", []want{
		{"1", Number},
		{"```\ny ", Plain},
		{"2", Number},
		{"````", Comment},
	})
	// A block with no closing fence runs to the end; bash that does not
	// parse is not colored.
	expectMarkdown(t, "```bash\necho a\n", []want{{"echo", Command}})
	expectMarkdown(t, "```bash\necho $(\n", []want{{"echo $(\n", Plain}})
	// Indented four spaces, or with a backtick in its info string, it is no fence.
	expectMarkdown(t, "    ```bash\n    if\n``` a ` b\nif x\n", []want{
		{"    ```bash\n    if\n``` a ` b\nif x\n", Plain},
	})
	// Text with no fence at all.
	expectMarkdown(t, "plain words, if any\n", []want{{"plain words, if any\n", Plain}})
	expectMarkdown(t, "", nil)
}
