//go:build !linux

package harness

import (
	"os/exec"
	"strconv"
	"strings"
)

// procStart returns an opaque token for when the process started: ps's lstart,
// to the second. It is "" when no such process exists.
func procStart(pid int) string {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

// descendants lists every process below pid in the process tree, with its
// start token, from one ps listing.
func descendants(pid int) []Proc {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,lstart=").Output()
	if err != nil {
		return nil
	}
	children := map[int][]Proc{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		p, err1 := strconv.Atoi(f[0])
		pp, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		children[pp] = append(children[pp], Proc{PID: p, Start: strings.Join(f[2:], " ")})
	}
	var out2 []Proc
	queue := []int{pid}
	seen := map[int]bool{pid: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range children[cur] {
			if seen[c.PID] {
				continue
			}
			seen[c.PID] = true
			out2 = append(out2, c)
			queue = append(queue, c.PID)
		}
	}
	return out2
}
