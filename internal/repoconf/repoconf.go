// Package repoconf reads a repository's own kingpin file, .kingpin.yaml at its
// root: the checks kingpin runs on each commit it publishes.
package repoconf

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/jvinet/kingpin/internal/profile"
)

// File is the repository's kingpin file, at its root.
const File = ".kingpin.yaml"

// Config is a repository's .kingpin.yaml. Only checks is defined; any other
// key is an error, which leaves the top level free for later keys.
type Config struct {
	Checks []Check `yaml:"checks"`
}

// Check is a command kingpin runs on each commit it publishes.
type Check struct {
	Name    string            `yaml:"name"`
	Run     string            `yaml:"run"`
	Timeout *profile.Duration `yaml:"timeout"`
}

// TimeoutOr returns the check's timeout, or def when it has none. The default
// is the run's --checks-wait.
func (c Check) TimeoutOr(def time.Duration) time.Duration {
	if c.Timeout != nil {
		return c.Timeout.D()
	}
	return def
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Parse decodes text, the content of a repository's .kingpin.yaml, and
// validates its checks.
func Parse(text string) (Config, error) {
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(text))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return Config{}, nil
		}
		return Config{}, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("it holds more than one YAML document")
	}
	seen := make(map[string]int)
	for i, check := range c.Checks {
		n := i + 1
		if strings.TrimSpace(check.Name) == "" {
			return Config{}, fmt.Errorf("check %d: name is required", n)
		}
		if !nameRE.MatchString(check.Name) {
			return Config{}, fmt.Errorf("check %d: name %q must be 1 to 40 characters of a-z, 0-9 and -, and start with a letter or a digit", n, check.Name)
		}
		if j, ok := seen[check.Name]; ok {
			return Config{}, fmt.Errorf("check %d: name %q is already check %d's", n, check.Name, j)
		}
		seen[check.Name] = n
		if strings.TrimSpace(check.Run) == "" {
			return Config{}, fmt.Errorf("check %q: run is required", check.Name)
		}
		if check.Timeout != nil && check.Timeout.D() <= 0 {
			return Config{}, fmt.Errorf("check %q: timeout %s must be above zero", check.Name, check.Timeout)
		}
	}
	return c, nil
}
