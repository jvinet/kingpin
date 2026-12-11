package console

import (
	"fmt"

	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
)

// Unknown is a figure a usage table does not have: a role that has finished
// no turn, or a cost that no harness reported.
const Unknown = "-"

// UsageRow is a line of a run's usage table: a role, or the total, with the
// tokens it read and wrote and what it cost, formatted as the console's
// lines show them.
type UsageRow struct {
	Name string
	In   string // input, cache reads and cache writes
	Out  string
	Cost string
}

// usageRoles are the roles a usage table lists, in the order kingpin lists
// roles everywhere.
var usageRoles = []string{profile.Lead, profile.Sidekick, profile.Reviewer}

// UsageRows is a run's usage table, from the figures run.json adds up when
// each turn finishes: a row for each role the run binds, and, with total, a
// last row named "total" that adds them up.
func UsageRows(st *run.State, total bool) []UsageRow {
	var rows []UsageRow
	var sum harness.Usage
	used := false
	for _, role := range usageRoles {
		if st.Bindings.Of(role) == nil {
			continue
		}
		u, ok := st.Usage[role]
		if !ok {
			rows = append(rows, UsageRow{Name: role, In: Unknown, Out: Unknown, Cost: Unknown})
			continue
		}
		rows = append(rows, usageRow(role, u))
		sum.Add(u)
		used = true
	}
	switch {
	case !total:
	case used:
		rows = append(rows, usageRow("total", sum))
	default:
		rows = append(rows, UsageRow{Name: "total", In: Unknown, Out: Unknown, Cost: Unknown})
	}
	return rows
}

func usageRow(name string, u harness.Usage) UsageRow {
	cost := Unknown
	if u.CostUSD > 0 {
		cost = fmt.Sprintf("$%.2f", u.CostUSD)
	}
	return UsageRow{Name: name, In: tokens(tokensIn(u)), Out: tokens(u.OutputTokens), Cost: cost}
}

// tokensIn are the tokens a turn read: its input, and the cache's reads and
// writes.
func tokensIn(u harness.Usage) int64 {
	return u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
}
