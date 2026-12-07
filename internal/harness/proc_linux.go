package harness

import (
	"bytes"
	"os"
	"strconv"
)

// procStart returns an opaque token for when the process started: the start
// time field of /proc/<pid>/stat, in clock ticks since boot. It is "" when no
// such process exists.
func procStart(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	_, start, ok := parseStat(b)
	if !ok {
		return ""
	}
	return start
}

// parseStat reads the parent PID and the start time from a /proc/<pid>/stat
// line. The command name, field 2, is in parentheses and may itself contain
// spaces and parentheses, so the fields are counted from the last ')'.
func parseStat(b []byte) (ppid int, start string, ok bool) {
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, "", false
	}
	f := bytes.Fields(b[i+1:])
	// f[0] is field 3 (state), so field n is f[n-3]: ppid is field 4 and
	// starttime is field 22.
	if len(f) < 20 {
		return 0, "", false
	}
	ppid, err := strconv.Atoi(string(f[1]))
	if err != nil {
		return 0, "", false
	}
	return ppid, string(f[19]), true
}

// descendants lists every process below pid in the process tree, with its
// start token, by walking parent links in /proc.
func descendants(pid int) []Proc {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := map[int][]Proc{}
	for _, e := range ents {
		p, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		ppid, start, ok := parseStat(b)
		if !ok {
			continue
		}
		children[ppid] = append(children[ppid], Proc{PID: p, Start: start})
	}
	var out []Proc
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
			out = append(out, c)
			queue = append(queue, c.PID)
		}
	}
	return out
}
