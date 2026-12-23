package harness

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// RecordedVersions lists, per harness, the versions whose streams are recorded
// as fixtures under testdata/, named <harness>-<version>-<case>.jsonl. A test
// keeps this list and the fixtures in step. Each harness versions its JSON
// stream on its own, so a run warns when it uses a version that has no
// fixture: its stream has not been checked against the parser.
var RecordedVersions = map[string][]string{
	Claude: {"2.1.337"},
	Pi:     {"1.8.0"},
	Hax:    {"0.7.0"},
	Maki:   {"0.8.2"},
}

var versionRE = regexp.MustCompile(`v?(\d+\.\d+\.\d+)`)

// Version runs `<binary> --version` and returns the harness's version number.
func Version(ctx context.Context, binary string) (string, error) {
	out, err := exec.CommandContext(ctx, binary, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w: %s", binary, err, strings.TrimSpace(string(out)))
	}
	v := parseVersion(string(out))
	if v == "" {
		return "", fmt.Errorf("%s --version printed no version: %q", binary, strings.TrimSpace(string(out)))
	}
	return v, nil
}

// parseVersion finds the first x.y.z in a --version line: "2.1.337 (Claude
// Code)", "1.8.0", "maki 0.8.2", or hax's "hax v0.7.0-8-g059d3ab+", a local
// build eight commits past 0.7.0.
func parseVersion(out string) string {
	m := versionRE.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return m[1]
}

// Recorded reports whether this harness version's streams are recorded.
func Recorded(harness, version string) bool {
	return slices.Contains(RecordedVersions[harness], version)
}
