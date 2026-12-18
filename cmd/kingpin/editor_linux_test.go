//go:build linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/jvinet/kingpin/internal/flow"
	"github.com/jvinet/kingpin/internal/run"
)

// openPTY opens a pseudo-terminal pair, returning its master and slave.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := master.SyscallConn()
	if err != nil {
		master.Close()
		t.Fatal(err)
	}
	var unlock int32
	var n uint32
	var ioctlErr error
	if err := conn.Control(func(fd uintptr) {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TIOCSPTLCK), uintptr(unsafe.Pointer(&unlock))); errno != 0 {
			ioctlErr = errno
			return
		}
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TIOCGPTN), uintptr(unsafe.Pointer(&n))); errno != 0 {
			ioctlErr = errno
			return
		}
	}); err != nil {
		master.Close()
		t.Fatal(err)
	}
	if ioctlErr != nil {
		master.Close()
		t.Fatal(ioctlErr)
	}
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		master.Close()
		slave.Close()
	})
	return master, slave
}

// kingpinOnTTY runs kingpin like kingpin, with stdin on a pseudo-terminal.
func kingpinOnTTY(t *testing.T, args ...string) (int, string) {
	t.Helper()
	_, slave := openPTY(t)
	outF, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	oldIn, oldOut, oldErr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = slave, outF, outF
	code := Main(args)
	os.Stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr
	outF.Close()
	b, _ := os.ReadFile(outF.Name())
	return code, string(b)
}

// The editor that ship opens gets the template of the way the run publishes.
func TestShipOpensTheEditorWithTheWaysTemplate(t *testing.T) {
	for _, c := range []struct {
		name   string
		branch bool
		want   string
	}{
		{"pr", false, flow.IssueTemplate},
		{"branch", true, flow.IssueTemplateNoPR},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			if c.branch {
				branchOrigin(t, e)
			}
			script := filepath.Join(t.TempDir(), "editor")
			const body = "#!/bin/sh\ncp \"$1\" \"$FAKE_STATE/edited-issue.md\"\n: > \"$1\"\n"
			if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_EDITOR", script)
			code, out := kingpinOnTTY(t, "ship", "--lead", "claude:opus:high", "--reviewer", "claude:sonnet")
			if code != 1 || !strings.Contains(out, "the issue is empty: no run started") {
				t.Errorf("ship: exit %d:\n%s; want exit 1 saying the issue is empty", code, out)
			}
			got, err := os.ReadFile(filepath.Join(e.fakes, "edited-issue.md"))
			if err != nil {
				t.Fatalf("edited issue: %v", err)
			}
			if string(got) != c.want {
				t.Errorf("editor got:\n%s\nwant:\n%s", got, c.want)
			}
			if ids, _ := run.List(e.state); len(ids) != 0 {
				t.Errorf("a canceled run left run directories: %v", ids)
			}
		})
	}
}
