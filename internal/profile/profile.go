// Package profile loads kingpin's configuration: profiles (a harness, a model,
// an effort and extra flags), the role bindings a run uses, the run's limits,
// and prompt sets.
package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/jvinet/kingpin/internal/harness"
)

// Roles.
const (
	Lead     = "lead"
	Sidekick = "sidekick"
	Reviewer = "reviewer"
)

// Config is ~/.config/kingpin/config.yaml.
type Config struct {
	Profiles map[string]harness.Profile `yaml:"profiles"`
	Roles    Roles                      `yaml:"roles"`
	Prompts  string                     `yaml:"prompts"`
	Limits   Limits                     `yaml:"limits"`
	// Notify is a command, a program and its arguments, that the process
	// running a run's loop runs each time the run's state changes (package
	// notify). It is not part of the run: each loop reads it.
	Notify []string `yaml:"notify"`
}

// Roles names the profile each role is bound to.
type Roles struct {
	Lead     string `yaml:"lead"`
	Sidekick string `yaml:"sidekick"`
	Reviewer string `yaml:"reviewer"`
}

// Limits bound a run. Zero values mean the defaults.
type Limits struct {
	MaxRounds     int      `yaml:"max_rounds" json:"max_rounds"`
	BlockOn       string   `yaml:"block_on" json:"block_on"`
	FullReviews   int      `yaml:"full_reviews" json:"full_reviews"`
	MaxCheckFixes int      `yaml:"max_check_fixes" json:"max_check_fixes"`
	MaxTasks      int      `yaml:"max_tasks" json:"max_tasks"`
	ChecksSettle  Duration `yaml:"checks_settle" json:"checks_settle"`
	ChecksWait    Duration `yaml:"checks_wait" json:"checks_wait"`
	// ReviewDuringChecks starts a review while GitHub's checks still run. It
	// is nil when it is not set, and then off: see ReviewsDuringChecks.
	ReviewDuringChecks *bool `yaml:"review_during_checks" json:"review_during_checks,omitempty"`
}

// ReviewsDuringChecks reports whether a review starts while GitHub's checks
// still run.
func (l Limits) ReviewsDuringChecks() bool {
	return l.ReviewDuringChecks != nil && *l.ReviewDuringChecks
}

// DefaultLimits are the design's defaults. max_tasks is a first guess.
var DefaultLimits = Limits{
	MaxRounds:     3,
	BlockOn:       "med",
	FullReviews:   2,
	MaxCheckFixes: 2,
	MaxTasks:      20,
	ChecksSettle:  Duration(60 * time.Second),
	ChecksWait:    Duration(30 * time.Minute),
}

// BlockOnValues are the severities --block-on accepts: a finding at or above
// it blocks a ready verdict.
var BlockOnValues = []string{"high", "med", "low"}

// WithDefaults fills every zero limit from DefaultLimits.
func (l Limits) WithDefaults() Limits {
	d := DefaultLimits
	if l.MaxRounds > 0 {
		d.MaxRounds = l.MaxRounds
	}
	if l.BlockOn != "" {
		d.BlockOn = l.BlockOn
	}
	if l.FullReviews > 0 {
		d.FullReviews = l.FullReviews
	}
	if l.MaxCheckFixes > 0 {
		d.MaxCheckFixes = l.MaxCheckFixes
	}
	if l.MaxTasks > 0 {
		d.MaxTasks = l.MaxTasks
	}
	if l.ChecksSettle > 0 {
		d.ChecksSettle = l.ChecksSettle
	}
	if l.ChecksWait > 0 {
		d.ChecksWait = l.ChecksWait
	}
	if l.ReviewDuringChecks != nil {
		d.ReviewDuringChecks = l.ReviewDuringChecks
	}
	return d
}

// Override returns l with every field that o sets applied: every number,
// severity and duration that is not zero, and ReviewDuringChecks on or off.
func (l Limits) Override(o Limits) Limits {
	if o.MaxRounds > 0 {
		l.MaxRounds = o.MaxRounds
	}
	if o.BlockOn != "" {
		l.BlockOn = o.BlockOn
	}
	if o.FullReviews > 0 {
		l.FullReviews = o.FullReviews
	}
	if o.MaxCheckFixes > 0 {
		l.MaxCheckFixes = o.MaxCheckFixes
	}
	if o.MaxTasks > 0 {
		l.MaxTasks = o.MaxTasks
	}
	if o.ChecksSettle > 0 {
		l.ChecksSettle = o.ChecksSettle
	}
	if o.ChecksWait > 0 {
		l.ChecksWait = o.ChecksWait
	}
	if o.ReviewDuringChecks != nil {
		l.ReviewDuringChecks = o.ReviewDuringChecks
	}
	return l
}

// Validate checks values that have a fixed set.
func (l Limits) Validate() error {
	if l.BlockOn != "" && !slices.Contains(BlockOnValues, l.BlockOn) {
		return fmt.Errorf("block_on %q is not one of %v", l.BlockOn, BlockOnValues)
	}
	if l.MaxRounds < 0 || l.FullReviews < 0 || l.MaxCheckFixes < 0 || l.MaxTasks < 0 {
		return errors.New("limits cannot be negative")
	}
	return nil
}

// Duration is a time.Duration written as "60s" or "30m" in YAML and JSON.
type Duration time.Duration

// D returns the time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

func (d Duration) String() string { return time.Duration(d).String() }

// UnmarshalYAML reads "60s".
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON writes "60s".
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

// UnmarshalJSON reads "60s".
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// ConfigDir is $XDG_CONFIG_HOME/kingpin, by default ~/.config/kingpin.
func ConfigDir() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "kingpin")
}

// ConfigPath is $KINGPIN_CONFIG, or config.yaml in ConfigDir.
func ConfigPath() string {
	if p := os.Getenv("KINGPIN_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(ConfigDir(), "config.yaml")
}

// Load reads the configuration file. A missing file is an empty config.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for name, p := range c.Profiles {
		if err := harness.Valid(p); err != nil {
			return nil, fmt.Errorf("%s: profile %s: %w", path, name, err)
		}
	}
	if err := c.Limits.Validate(); err != nil {
		return nil, fmt.Errorf("%s: limits: %w", path, err)
	}
	if len(c.Notify) > 0 && strings.TrimSpace(c.Notify[0]) == "" {
		return nil, fmt.Errorf("%s: notify: its first item is the program to run, and it is empty", path)
	}
	return &c, nil
}

// Binding is one role's profile, with the name it was chosen by.
type Binding struct {
	Name    string          `json:"name"`
	Profile harness.Profile `json:"profile"`
}

func (b Binding) String() string {
	p := b.Profile
	s := p.Harness
	if p.Model != "" {
		s += " " + p.Model
	}
	if p.Effort != "" {
		s += " (" + p.Effort + ")"
	}
	if b.Name != "" && !strings.Contains(b.Name, ":") {
		return b.Name + ": " + s
	}
	return s
}

// Bindings is a run's role bindings. A nil Sidekick means the lead does all
// the work itself: ship_issue.py's shape, and the baseline a pairing is
// evaluated against.
type Bindings struct {
	Lead     Binding  `json:"lead"`
	Sidekick *Binding `json:"sidekick,omitempty"`
	Reviewer Binding  `json:"reviewer"`
}

// Of returns a role's binding, or nil.
func (b Bindings) Of(role string) *Binding {
	switch role {
	case Lead:
		return &b.Lead
	case Sidekick:
		return b.Sidekick
	case Reviewer:
		return &b.Reviewer
	}
	return nil
}

// None is the value that leaves the sidekick unbound.
const None = "none"

// Resolve turns a role value into a binding: the name of a profile in the
// config, or an inline `harness:model[:effort]`, such as `claude:opus:high` or
// `pi:opencode/deepseek-v4-pro`. A model whose ID contains a colon needs a
// profile in the config.
func (c *Config) Resolve(value string) (Binding, error) {
	if p, ok := c.Profiles[value]; ok {
		return Binding{Name: value, Profile: p}, nil
	}
	parts := strings.Split(value, ":")
	if len(parts) >= 2 && len(parts) <= 3 && slices.Contains(harness.Names, parts[0]) {
		p := harness.Profile{Harness: parts[0], Model: parts[1]}
		if len(parts) == 3 {
			p.Effort = parts[2]
		}
		if err := harness.Valid(p); err != nil {
			return Binding{}, err
		}
		return Binding{Name: value, Profile: p}, nil
	}
	return Binding{}, fmt.Errorf("no profile %q in %s (profiles: %s), and it is not harness:model[:effort]",
		value, ConfigPath(), strings.Join(c.profileNames(), ", "))
}

func (c *Config) profileNames() []string {
	var names []string
	for n := range c.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return []string{"none defined"}
	}
	return names
}

// Bind resolves the role bindings: flags win over the config. A sidekick value
// of "none" leaves the sidekick unbound.
func (c *Config) Bind(lead, sidekick, reviewer string) (Bindings, error) {
	pick := func(flag, conf string) string {
		if flag != "" {
			return flag
		}
		return conf
	}
	var b Bindings
	leadV, sideV, revV := pick(lead, c.Roles.Lead), pick(sidekick, c.Roles.Sidekick), pick(reviewer, c.Roles.Reviewer)
	if leadV == "" {
		return b, fmt.Errorf("no lead bound: set roles.lead in %s or pass --lead", ConfigPath())
	}
	if revV == "" {
		return b, fmt.Errorf("no reviewer bound: set roles.reviewer in %s or pass --reviewer", ConfigPath())
	}
	var err error
	if b.Lead, err = c.Resolve(leadV); err != nil {
		return b, fmt.Errorf("lead: %w", err)
	}
	if b.Reviewer, err = c.Resolve(revV); err != nil {
		return b, fmt.Errorf("reviewer: %w", err)
	}
	if sideV != "" && sideV != None {
		s, err := c.Resolve(sideV)
		if err != nil {
			return b, fmt.Errorf("sidekick: %w", err)
		}
		b.Sidekick = &s
	}
	return b, nil
}
