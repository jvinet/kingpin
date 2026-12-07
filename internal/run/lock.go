package run

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Lock is the exclusive lock on loop.lock that the process running a run's
// loop holds for as long as it runs. The kernel releases it when the process
// exits, however it exits, so it cannot go stale; Go opens files
// close-on-exec, so no worker inherits it.
type Lock struct {
	f *os.File
}

// LockedError names the process that holds a run's lock.
type LockedError struct {
	PID int
}

func (e *LockedError) Error() string {
	if e.PID > 0 {
		return fmt.Sprintf("a loop is already running this run (pid %d)", e.PID)
	}
	return "a loop is already running this run"
}

// Lock takes the run's loop lock, or returns a *LockedError naming the
// process that holds it.
func (d *Dir) Lock() (*Lock, error) {
	f, err := os.OpenFile(d.File("loop.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, &LockedError{PID: d.lockPID()}
		}
		return nil, err
	}
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	return &Lock{f: f}, nil
}

// Release releases the lock.
func (l *Lock) Release() {
	if l != nil && l.f != nil {
		_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
		_ = l.f.Close()
		l.f = nil
	}
}

// LoopPID returns the PID of the process running the run's loop, or 0 when no
// loop holds the lock.
func (d *Dir) LoopPID() int {
	f, err := os.OpenFile(d.File("loop.lock"), os.O_RDONLY, 0)
	if err != nil {
		return 0
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err == nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return 0
	}
	if pid := d.lockPID(); pid > 0 {
		return pid
	}
	return -1
}

func (d *Dir) lockPID() int {
	b, err := os.ReadFile(d.File("loop.lock"))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}
