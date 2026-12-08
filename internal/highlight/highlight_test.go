package highlight

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// classesOf returns the class of each byte of src, from spans that must
// join back to src.
func classesOf(t *testing.T, lang Lang, src string) []Class {
	t.Helper()
	spans, err := Highlight(lang, src)
	if err != nil {
		t.Fatalf("%s: %v", lang, err)
	}
	var out []Class
	var joined strings.Builder
	for _, s := range spans {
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

// want is a substring of a source and the class each of its bytes must have.
type want struct {
	sub   string
	class Class
}

// expect checks the wants in order through src: each substring is looked
// for after the end of the one before.
func expect(t *testing.T, lang Lang, src string, wants []want) {
	t.Helper()
	got := classesOf(t, lang, src)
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

func name(c Class) string {
	return [...]string{"Plain", "Keyword", "Command", "String", "Comment", "Variable", "Number", "Operator"}[c]
}

// The painter resolves nested paints in one pass over the bytes, whatever
// the depth: the last paint covering a byte decides its class.
func TestPainterLastPaintWins(t *testing.T) {
	p := &painter{src: "0123456789"}
	p.paint(0, 10, String)
	p.paint(2, 8, Plain)
	p.paint(3, 5, Command)
	p.paint(4, 6, Variable)
	p.paint(9, 20, Comment) // clipped to the source
	letters := "pkcsmvno"   // one letter per class, in order
	var got strings.Builder
	for _, s := range p.spans() {
		got.WriteString(strings.Repeat(letters[s.Class:s.Class+1], len(s.Text)))
	}
	if want := "sspcvvppsm"; got.String() != want {
		t.Fatalf("classes = %s, want %s", got.String(), want)
	}
}

// A run never ends inside a UTF-8 sequence, so escaping a run can't turn
// half a character into an invalid byte.
func TestSpansKeepCharactersWhole(t *testing.T) {
	src := "é日"
	p := &painter{src: src}
	p.paint(1, 2, Keyword) // the second byte of é
	p.paint(3, 4, String)  // the middle of 日
	var joined strings.Builder
	for _, s := range p.spans() {
		if !utf8.ValidString(s.Text) {
			t.Fatalf("span %q splits a character", s.Text)
		}
		joined.WriteString(s.Text)
	}
	if joined.String() != src {
		t.Fatalf("spans join to %q", joined.String())
	}
}

// FuzzHighlight: whatever the input, Highlight doesn't panic, and the runs it
// returns join back to exactly the source.
func FuzzHighlight(f *testing.F) {
	for _, seed := range []string{
		"", "echo hi\n", "cat <<EOF\nEOF-style aren't\nEOF\nrm -rf /x\n", "x=$(cat <<'E'\n$(no)\nE\n)\n",
		"SELECT E'it\\'s'; DELETE FROM users;\n", "\\echo it's\nDROP TABLE t;\n", "/* a /* b */ c */ $x$ y $x$ :'v' ::int",
		"f\"{d[\"a\"]:>{w}!r}\" # c\n", "'''it's\n''' rb'\\'' t'{x}'", "@dec\ndef f(): return exec(x)\n",
		"f\"\\N{EM DASH}{x}\"", "日本 = '語' # é\n", "$((1+2)) [[ -n $x ]] ((i++)) <(ls) 2>&1 &\n",
		"python3 - <<'EOF'\nprint('x')\nEOF\n", "psql -Atc \"SELECT 1\" <<SQL\nSELECT 2;\nSQL\n",
		"bash -c 'bash -c \"echo $x\"'", "```bash\necho hi\n```\n~~~py\nx = 1\n", "````\n```sql\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, src string) {
		for _, lang := range []Lang{Bash, Python, SQL} {
			spans, err := Highlight(lang, src)
			if err != nil {
				continue
			}
			var joined strings.Builder
			for i, s := range spans {
				if s.Text == "" {
					t.Fatalf("%s: span %d is empty", lang, i)
				}
				if i > 0 && spans[i-1].Class == s.Class {
					t.Fatalf("%s: spans %d and %d share a class", lang, i-1, i)
				}
				joined.WriteString(s.Text)
			}
			if joined.String() != src {
				t.Fatalf("%s: the spans join to %q", lang, joined.String())
			}
		}
		var joined strings.Builder
		for _, s := range Markdown(src) {
			joined.WriteString(s.Text)
		}
		if joined.String() != src {
			t.Fatalf("Markdown: the spans join to %q", joined.String())
		}
	})
}
