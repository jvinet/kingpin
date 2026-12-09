package status

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxOptions is how many options a question can give: one for each letter.
const maxOptions = 26

// Letter is the letter kingpin shows option i under: A for the first.
func Letter(i int) string { return string(rune('A' + i)) }

// letters names the letters of n options: "A", or "A to C".
func letters(n int) string {
	if n == 1 {
		return "A"
	}
	return "A to " + Letter(n-1)
}

// leadLabel is a label that a lead put at the start of an option or of its
// recommendation itself, as leads did before kingpin lettered the options:
// "A:", "(b)", "c)", "D.", "E —", "Option A:" or "2.". Its punctuation is
// part of it, so "A sixth type" starts with no label.
var leadLabel = regexp.MustCompile(`^(?i:option\s+)?(?:\(([A-Za-z]|[0-9]{1,2})\)[.:]?|([A-Za-z]|[0-9]{1,2})(?:[.):]|\s+[—–-]))(?:\s+|$)`)

// labeled returns the option that a label at the start of s names, by its
// index, and s after the label; -1 and s when s starts with no label.
func labeled(s string) (int, string) {
	m := leadLabel.FindStringSubmatch(s)
	if m == nil {
		return -1, s
	}
	l := m[1] + m[2]
	if n, err := strconv.Atoi(l); err == nil {
		return n - 1, s[len(m[0]):]
	}
	return int(unicode.ToUpper(rune(l[0])) - 'A'), s[len(m[0]):]
}

// Option is option i's text, without a label the lead put at its start that
// names it: kingpin shows the option under its own letter.
func (q Question) Option(i int) string {
	o := strings.TrimSpace(q.Options[i])
	if n, rest := labeled(o); n == i && strings.TrimSpace(rest) != "" {
		return strings.TrimSpace(rest)
	}
	return o
}

// Recommends returns the option the lead recommends, by its index, or -1
// when it recommends none of them; and its recommendation, without what
// names that option at its start. The option is the one Recommended names.
// Without it, as from a lead that labeled its options itself, it is the
// option the recommendation starts by naming: with a label ("B: …"), or in
// the option's own words.
func (q Question) Recommends() (int, string) {
	text := strings.TrimSpace(q.Recommendation)
	named, rest := q.named(text)
	if i := q.recommended(); i >= 0 {
		if named == i {
			return i, rest
		}
		return i, text
	}
	if named < 0 {
		return -1, text
	}
	return named, rest
}

// recommended is the option Recommended names, by its index, or -1.
func (q Question) recommended() int {
	r := strings.ToUpper(strings.Trim(q.Recommended, " ().:"))
	if len(r) != 1 || r[0] < 'A' || r[0] > 'Z' || int(r[0]-'A') >= len(q.Options) {
		return -1
	}
	return int(r[0] - 'A')
}

// endings are what may follow an option's own words where a recommendation
// starts with them: "Approve as proposed: it is …".
const endings = ".!?:;,—–-"

// named returns the option the start of text names, by its index, and the
// rest of text; -1 and text when it names none. A label names an option
// ("B:", "(b)"), and so does the option's own text, whole, followed by
// nothing or by punctuation. When options start alike, the longest that
// fits is the one named: "Keep both, …" names "Keep both", not "Keep".
func (q Question) named(text string) (int, string) {
	if n, rest := labeled(text); n >= 0 && n < len(q.Options) {
		return n, strings.TrimSpace(rest)
	}
	best, rest := -1, text
	for i := range q.Options {
		o := q.Option(i)
		if o == "" || len(o) > len(text) || !strings.EqualFold(text[:len(o)], o) {
			continue
		}
		gap := strings.TrimLeft(text[len(o):], " ")
		first, _ := utf8.DecodeRuneInString(gap)
		ends := strings.ContainsAny(o[len(o)-1:], ".!?:;")
		if gap != "" && !ends && !strings.ContainsRune(endings, first) {
			continue
		}
		if best < 0 || len(o) > len(q.Option(best)) {
			best, rest = i, strings.TrimSpace(strings.TrimLeft(gap, endings+" "))
		}
	}
	return best, rest
}

// pick is an answer that is only a letter: "b", "B.", "(b)", "option B".
var pick = regexp.MustCompile(`^(?i:option\s+)?(?:\(([A-Za-z])\)|([A-Za-z])[.):]?)$`)

// Picks returns the option an answer picks, by its index: an answer that is
// nothing but the option's letter, or its text whole. It returns -1 for any
// other answer, which is in the person's own words.
func (q Question) Picks(answer string) int {
	a := strings.TrimSpace(answer)
	if m := pick.FindStringSubmatch(a); m != nil {
		if i := int(unicode.ToUpper(rune((m[1] + m[2])[0])) - 'A'); i < len(q.Options) {
			return i
		}
		return -1
	}
	for i := range q.Options {
		if strings.EqualFold(a, q.Option(i)) {
			return i
		}
	}
	return -1
}

// CheckAnswer returns what is wrong with an answer to q, or "". An answer
// that is only a letter must name one of q's options: one that names none
// is a slip, not an answer in a person's own words. A question with no
// options takes any answer.
func (q Question) CheckAnswer(answer string) string {
	m := pick.FindStringSubmatch(strings.TrimSpace(answer))
	if m == nil || len(q.Options) == 0 || q.Picks(answer) >= 0 {
		return ""
	}
	return fmt.Sprintf("there is no option %s: the options are %s, or answer in your own words", strings.ToUpper(m[1]+m[2]), letters(len(q.Options)))
}
