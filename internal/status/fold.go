package status

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// listItem matches a problem that names an item of a list by its number:
// `work[3]: no piece`, or a field of one, `work[3].by: ...`.
var listItem = regexp.MustCompile(`^([a-z_]+)\[([0-9]+)\]([^\s:]*): `)

// Fold gives each problem once. A problem that several items of a list share
// is given once for all of them, naming the items: `work[1]: no piece` for
// items 1 to 9 is `work[1] to work[9]: no piece`. Each problem keeps the place
// where it first appears. Before this, a plan of nine pieces whose fields had
// other names made a correction of eighteen lines, two to a piece, and the
// line saying why the run stopped repeated all eighteen.
func Fold(problems []string) []string {
	type entry struct {
		text   string // a problem that names no item of a list
		list   string // or the list whose items share it,
		suffix string // what follows an item's number up to the ": ",
		rest   string // the problem itself,
		items  []int  // and the items' numbers
	}
	var entries []*entry
	shared := map[string]*entry{}
	seen := map[string]bool{}
	for _, p := range problems {
		m := listItem.FindStringSubmatch(p)
		if m == nil {
			if !seen[p] {
				seen[p] = true
				entries = append(entries, &entry{text: p})
			}
			continue
		}
		n, err := strconv.Atoi(m[2])
		if err != nil {
			entries = append(entries, &entry{text: p})
			continue
		}
		rest := p[len(m[0]):]
		key := m[1] + "\x00" + m[3] + "\x00" + rest
		e, ok := shared[key]
		if !ok {
			e = &entry{list: m[1], suffix: m[3], rest: rest}
			shared[key] = e
			entries = append(entries, e)
		}
		if !slices.Contains(e.items, n) {
			e.items = append(e.items, n)
		}
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		if e.items == nil {
			out[i] = e.text
			continue
		}
		out[i] = items(e.list, e.suffix, e.items) + ": " + e.rest
	}
	return out
}

// items names items of a list by their numbers: "work[2]", "work[1] and
// work[2]", "work[1] to work[9]", "work[1] to work[3], work[5] and work[7]".
// suffix follows each number, as in "work[2].by".
func items(list, suffix string, ns []int) string {
	ns = slices.Sorted(slices.Values(ns))
	name := func(n int) string { return fmt.Sprintf("%s[%d]%s", list, n, suffix) }
	var parts []string
	for i := 0; i < len(ns); {
		j := i
		for j+1 < len(ns) && ns[j+1] == ns[j]+1 {
			j++
		}
		if j-i >= 2 {
			parts = append(parts, name(ns[i])+" to "+name(ns[j]))
		} else {
			for k := i; k <= j; k++ {
				parts = append(parts, name(ns[k]))
			}
		}
		i = j + 1
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
