package highlight

import "testing"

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
