package profile

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PromptSet is the pairing-specific part of the lead's and the sidekick's
// prompts: how much a brief prescribes, whether the sidekick may push back,
// when the lead does a piece of work itself, and how strictly the lead applies
// the review contract before it declares done. The reviewer has no file in a
// set: its whole prompt is the review contract, the same for every pairing.
type PromptSet struct {
	Name     string
	Lead     string
	Sidekick string
	Source   string // "built-in", or the directory it was read from
}

//go:embed prompts
var builtin embed.FS

// BuiltinPromptSets lists the prompt sets compiled into kingpin.
func BuiltinPromptSets() []string {
	ents, _ := builtin.ReadDir("prompts")
	var names []string
	for _, e := range ents {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// DefaultPromptSet is used when neither the config nor a flag names one.
const DefaultPromptSet = "default"

// LoadPromptSet reads a prompt set: a directory under ConfigDir()/prompts/
// holding lead.md and sidekick.md wins over a built-in set of the same name.
// A name containing a path separator is read as a directory.
func LoadPromptSet(name string) (PromptSet, error) {
	if name == "" {
		name = DefaultPromptSet
	}
	dir := filepath.Join(ConfigDir(), "prompts", name)
	if strings.ContainsRune(name, filepath.Separator) {
		dir = name
	}
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		lead, err1 := os.ReadFile(filepath.Join(dir, "lead.md"))
		side, err2 := os.ReadFile(filepath.Join(dir, "sidekick.md"))
		if err := errors.Join(err1, err2); err != nil {
			return PromptSet{}, fmt.Errorf("prompt set %s: a set holds lead.md and sidekick.md: %w", dir, err)
		}
		return PromptSet{Name: name, Lead: string(lead), Sidekick: string(side), Source: dir}, nil
	}
	lead, err1 := fs.ReadFile(builtin, "prompts/"+name+"/lead.md")
	side, err2 := fs.ReadFile(builtin, "prompts/"+name+"/sidekick.md")
	if err1 != nil || err2 != nil {
		return PromptSet{}, fmt.Errorf("no prompt set %q: not a directory under %s, and not a built-in set (%s)",
			name, filepath.Join(ConfigDir(), "prompts"), strings.Join(BuiltinPromptSets(), ", "))
	}
	return PromptSet{Name: name, Lead: string(lead), Sidekick: string(side), Source: "built-in"}, nil
}
