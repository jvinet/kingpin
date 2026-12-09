package run

import (
	"crypto/rand"
	"io"
	"strings"
)

// A run's code is its short name for people: what kingpin prints when the
// run starts, what kingpin status lists, and what --run takes. The ID is the
// run's name everywhere else, because it describes itself: the run directory,
// $KINGPIN_RUN, and the markers on the PR's comments.
const (
	// codeLetters and codeDigits leave out the characters that look alike:
	// I and 1, O and 0. Hangman's request codes use the same 32.
	codeLetters  = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	codeDigits   = "23456789"
	codeAlphabet = codeLetters + codeDigits
	codeLen      = 4
)

// codeRand is where codes come from; a test replaces it.
var codeRand io.Reader = rand.Reader

// NewCode returns a code that no run under root has, and that no run Delete
// deleted had, so a code names one run for good: a code still in a person's
// scrollback, or in $KINGPIN_RUN, never names a later run. Two runs created
// at the same moment could draw the same code, about once in a million: --run
// then refuses it as naming two runs, and lists both.
func NewCode(root string) (string, error) {
	runs, err := scan(root)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, r := range runs {
		taken[strings.ToUpper(r.code)] = true
	}
	retired, err := readRetired(root)
	if err != nil {
		return "", err
	}
	for code := range retired {
		taken[code] = true
	}
	return newCode(codeRand, taken)
}

// newCode draws codes from r until one is not taken and has a letter in it:
// a code of digits alone would read as an issue's or a PR's number, and could
// be part of another run's ID, in its number or its time. The alphabet has 32
// characters, so the low 5 bits of a random byte choose one without bias.
func newCode(r io.Reader, taken map[string]bool) (string, error) {
	b := make([]byte, codeLen)
	for {
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		for i := range b {
			b[i] = codeAlphabet[b[i]&31]
		}
		if code := string(b); strings.ContainsAny(code, codeLetters) && !taken[code] {
			return code, nil
		}
	}
}

// Handle is how kingpin names the run to a person, and what it tells them to
// pass to --run: its code, or its ID for a run made before codes.
func (s *State) Handle() string {
	if s.Code != "" {
		return s.Code
	}
	return s.ID
}
