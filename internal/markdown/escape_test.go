package markdown

import (
	"slices"
	"testing"
)

// A placeholder gets a backslash, so that GitHub shows it as written; code,
// HTML blocks and the tags that format are left as they are.
func TestEscapeLiteralTags(t *testing.T) {
	for src, want := range map[string]string{
		"side rounds_<a>_<b>, line NULL":               `side rounds_\<a>_\<b>, line NULL`,
		"aws --profile <Account>/<Role>":               `aws --profile \<Account>/\<Role>`,
		"| a | <n> rows |\n|---|---|\n| `<n>` | x |":   "| a | \\<n> rows |\n|---|---|\n| `<n>` | x |",
		"- **Q?** pick <repo> _A person's decision._":  `- **Q?** pick \<repo> _A person's decision._`,
		"### Use <name>":                               `### Use \<name>`,
		"a <Widget /> and a stray </div>":              `a \<Widget /> and a stray \</div>`,
		"<B>bold</b>, <br>, <li>x</li>, <!-- c -->":    "<B>bold</b>, <br>, <li>x</li>, <!-- c -->",
		"`<repo>` and\n\n```\ngit clone <repo>\n```\n": "`<repo>` and\n\n```\ngit clone <repo>\n```\n",
		"<!-- kingpin run=x round=1 kind=review -->\n\n<details><summary>Notes</summary>\n\nUse <n>.\n\n</details>\n": "<!-- kingpin run=x round=1 kind=review -->\n\n<details><summary>Notes</summary>\n\nUse \\<n>.\n\n</details>\n",
		"no tags at all": "no tags at all",
	} {
		if got := EscapeLiteralTags(src); got != want {
			t.Errorf("EscapeLiteralTags(%q):\n%q\nwant:\n%q", src, got, want)
		}
	}
}

// An escaped text is escaped already: a body read back from GitHub compares
// equal to the one kingpin sends. And the view shows it as it shows the
// text unescaped.
func TestEscapedTextIsStable(t *testing.T) {
	for _, src := range []string{
		"side rounds_<a>_<b>, <b>bold</b>, aws --profile <Account>/<Role>",
		"| x | moved.<br>`abc` adds <thing> |\n|---|---|\n| <ul><li>a</li><li>b <c></li></ul> | d |",
		"<!-- kingpin run=x round=1 kind=review -->\n\n<details><summary>Notes</summary>\n\nUse <n>.\n\n</details>\n",
	} {
		once := EscapeLiteralTags(src)
		if twice := EscapeLiteralTags(once); twice != once {
			t.Errorf("a second pass changed %q:\n%q", once, twice)
		}
		if got, want := texts(once, 80), texts(src, 80); !slices.Equal(got, want) {
			t.Errorf("the view shows %q escaped as:\n%q\nwant:\n%q", src, got, want)
		}
	}
}
