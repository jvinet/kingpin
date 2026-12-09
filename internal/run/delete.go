package run

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// retiredFile, under the root, lists the code and the ID of every run that
// Delete deleted, one run a line, so that NewCode never draws such a code
// again, and Find can say what became of the run a code named.
const retiredFile = "retired-codes"

// deletingPrefix marks a run directory that Delete is removing. scan skips
// it, so the run is gone from every listing before its files are.
const deletingPrefix = ".deleting-"

// Delete deletes the run's directory. The caller holds the run's lock, so
// that no loop runs the run, or starts to, while it goes. Delete retires the
// run's code first, then renames the directory out of the way, which takes
// the run out of every listing at once, and then removes it. A removal that
// fails part way leaves a directory whose name starts with a dot, which
// RemoveDeleted removes later.
func (d *Dir) Delete(code string) error {
	root := filepath.Dir(d.Path)
	if code != "" {
		if err := retire(root, code, d.ID); err != nil {
			return fmt.Errorf("retiring its code %s: %w", code, err)
		}
	}
	gone := filepath.Join(root, deletingPrefix+d.ID)
	if err := os.RemoveAll(gone); err != nil {
		return err
	}
	if err := os.Rename(d.Path, gone); err != nil {
		return err
	}
	if err := os.RemoveAll(gone); err != nil {
		return fmt.Errorf("%w; kingpin prune removes what is left the next time it runs", err)
	}
	return nil
}

// RemoveDeleted removes what a Delete that failed part way, or was killed,
// left under root.
func RemoveDeleted(root string) error {
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), deletingPrefix) {
			errs = append(errs, os.RemoveAll(filepath.Join(root, e.Name())))
		}
	}
	return errors.Join(errs...)
}

// Size is the bytes the run's files take, as their sizes add up.
func (d *Dir) Size() int64 {
	var n int64
	_ = filepath.WalkDir(d.Path, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil // a file that went, or cannot be read: it is not counted
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			n += info.Size()
		}
		return nil
	})
	return n
}

// retire adds a run's code to the retired codes. Each line is appended in
// one write, so two kingpin processes that retire codes at once do not mix
// their lines.
func retire(root, code, id string) error {
	f, err := os.OpenFile(filepath.Join(root, retiredFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(strings.ToUpper(code) + " " + id + "\n"); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// readRetired returns the retired codes, in upper case, each with the ID of
// the run that had it.
func readRetired(root string) (map[string]string, error) {
	b, err := os.ReadFile(filepath.Join(root, retiredFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if code, id, _ := strings.Cut(strings.TrimSpace(l), " "); code != "" {
			out[strings.ToUpper(code)] = id
		}
	}
	return out, nil
}

// retiredID returns the ID of the deleted run whose code query is, in any
// case, or "" when it is no retired code.
func retiredID(root, query string) string {
	retired, _ := readRetired(root)
	return retired[strings.ToUpper(query)]
}
