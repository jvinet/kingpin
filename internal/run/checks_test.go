package run

import (
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/jvinet/kingpin/internal/harness"
)

func TestSetCheckAside(t *testing.T) {
	t.Run("both files", func(t *testing.T) {
		d := &Dir{Path: t.TempDir(), ID: "r"}
		if err := os.MkdirAll(d.File("checks", "abc"), 0o700); err != nil {
			t.Fatal(err)
		}
		record := d.CheckRecordPath("abc", "test")
		logPath := d.CheckLog("abc", "test")
		if err := os.WriteFile(record, []byte(`{"name":"test"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(logPath, []byte("log text\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := d.SetCheckAside("abc", "test", 3); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			from, to, want string
		}{
			{record, d.File("checks", "abc", "test.t3.json"), `{"name":"test"}`},
			{logPath, d.File("checks", "abc", "test.t3.log"), "log text\n"},
		} {
			if _, err := os.Stat(c.from); !os.IsNotExist(err) {
				t.Errorf("%s still exists: %v", c.from, err)
			}
			b, err := os.ReadFile(c.to)
			if err != nil {
				t.Fatalf("%s: %v", c.to, err)
			}
			if string(b) != c.want {
				t.Errorf("%s = %q, want %q", c.to, b, c.want)
			}
		}
		if err := d.SetCheckAside("abc", "test", 3); err != nil {
			t.Errorf("second SetCheckAside = %v, want nil", err)
		}
	})
	t.Run("log only", func(t *testing.T) {
		d := &Dir{Path: t.TempDir(), ID: "r"}
		if err := os.MkdirAll(d.File("checks", "abc"), 0o700); err != nil {
			t.Fatal(err)
		}
		logPath := d.CheckLog("abc", "test")
		if err := os.WriteFile(logPath, []byte("only a log\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := d.SetCheckAside("abc", "test", 2); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(d.File("checks", "abc", "test.t2.log"))
		if err != nil {
			t.Fatalf("renamed log: %v", err)
		}
		if string(b) != "only a log\n" {
			t.Errorf("renamed log = %q, want %q", b, "only a log\n")
		}
	})
}

func TestWriteCheckRecordFailsWhenChecksIsAFile(t *testing.T) {
	d := &Dir{Path: t.TempDir(), ID: "r"}
	if err := os.WriteFile(d.File("checks"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := d.WriteCheckRecord("commit", CheckRecord{Name: "test"})
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Op != "mkdir" {
		t.Fatalf("WriteCheckRecord error = %v, want a *fs.PathError with Op mkdir", err)
	}
}

func TestSetCheckProcFailsWhenChecksIsAFile(t *testing.T) {
	d := &Dir{Path: t.TempDir(), ID: "r"}
	if err := os.WriteFile(d.File("checks"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := d.SetCheckProc(&harness.Proc{PID: 1, Start: "x"})
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Op != "mkdir" {
		t.Fatalf("SetCheckProc error = %v, want a *fs.PathError with Op mkdir", err)
	}
}
