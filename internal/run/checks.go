package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jvinet/kingpin/internal/checkrun"
	"github.com/jvinet/kingpin/internal/harness"
	"github.com/jvinet/kingpin/internal/profile"
	"github.com/jvinet/kingpin/internal/review"
)

// CheckRecord is the outcome of one of .kingpin.yaml's checks on one commit,
// in checks/<commit>/<name>.json.
type CheckRecord struct {
	Name             string           `json:"name"`
	Command          string           `json:"command"`
	Timeout          profile.Duration `json:"timeout"`
	checkrun.Outcome                  // exit, signal, timed_out, duration, changes
}

// LocalChecks is the base branch's .kingpin.yaml as the last checks step read
// it, and the outcomes of its checks on the published commit.
type LocalChecks struct {
	Ref     string            `json:"ref"`               // origin/<base>, or refs/heads/<base> in a run with no remote
	Base    string            `json:"base,omitempty"`    // the commit the file was read at
	Found   bool              `json:"found,omitempty"`   // the base has a .kingpin.yaml
	Names   []string          `json:"names,omitempty"`   // its checks, in the file's order
	Error   string            `json:"error,omitempty"`   // why it could not be read
	Commit  string            `json:"commit,omitempty"`  // the commit Results are for
	Results []review.CheckRun `json:"results,omitempty"` // set once every check has an outcome
}

// CheckLog is the path of the log of a check on a commit.
func (d *Dir) CheckLog(commit, name string) string {
	return d.File("checks", commit, name+".log")
}

// CheckRecordPath is the path of the record of a check on a commit.
func (d *Dir) CheckRecordPath(commit, name string) string {
	return d.File("checks", commit, name+".json")
}

// ReadCheckRecord reads the record of a check on a commit, or nil when there
// is none.
func (d *Dir) ReadCheckRecord(commit, name string) (*CheckRecord, error) {
	var r CheckRecord
	err := readJSON(d.CheckRecordPath(commit, name), &r)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// WriteCheckRecord writes the record of a check on a commit.
func (d *Dir) WriteCheckRecord(commit string, r CheckRecord) error {
	if err := os.MkdirAll(d.File("checks", commit), 0o700); err != nil {
		return err
	}
	return writeJSON(d.CheckRecordPath(commit, r.Name), r)
}

// CheckProc reads the process of the check that is running, or nil when none
// is.
func (d *Dir) CheckProc() (*harness.Proc, error) {
	var p harness.Proc
	err := readJSON(d.File("checks", "running.json"), &p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// SetCheckAside renames a check's record and log on commit to
// <name>.t<turn>.json and <name>.t<turn>.log, so the next checks step finds no
// record and runs the check again. A file that is not there is skipped, so a
// resumed loop can call it again.
func (d *Dir) SetCheckAside(commit, name string, turn int) error {
	for _, ext := range []string{".json", ".log"} {
		from := d.File("checks", commit, name+ext)
		to := d.File("checks", commit, fmt.Sprintf("%s.t%d%s", name, turn, ext))
		if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// SetCheckProc records the process of the check that is running, or removes
// the record when p is nil.
func (d *Dir) SetCheckProc(p *harness.Proc) error {
	path := d.File("checks", "running.json")
	if p == nil {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeJSON(path, *p)
}
