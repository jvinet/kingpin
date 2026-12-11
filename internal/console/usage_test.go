package console

import (
	"slices"
	"testing"

	"github.com/pinpredict/kingpin/internal/harness"
	"github.com/pinpredict/kingpin/internal/profile"
	"github.com/pinpredict/kingpin/internal/run"
)

// A usage table has a row for each role the run binds, in the order roles are
// listed: what each read (its input and the cache's reads and writes), wrote
// and cost. A role that has finished no turn, and a cost no harness reported,
// show as unknown, and the total adds up the roles that have figures.
func TestUsageRows(t *testing.T) {
	st := &run.State{
		Bindings: profile.Bindings{
			Lead:     profile.Binding{Name: "opus"},
			Sidekick: &profile.Binding{Name: "deepseek"},
			Reviewer: profile.Binding{Name: "opus"},
		},
		Usage: map[string]harness.Usage{
			profile.Reviewer: {InputTokens: 138, CacheReadTokens: 17_703_366, CacheWriteTokens: 686_364, OutputTokens: 83_923, CostUSD: 11},
			profile.Lead:     {InputTokens: 72, CacheReadTokens: 9_588_755, CacheWriteTokens: 659_246, OutputTokens: 59_739, CostUSD: 8.63},
		},
	}
	want := []UsageRow{
		{Name: "lead", In: "10.2M", Out: "59.7k", Cost: "$8.63"},
		{Name: "sidekick", In: Unknown, Out: Unknown, Cost: Unknown},
		{Name: "reviewer", In: "18.4M", Out: "83.9k", Cost: "$11.00"},
	}
	if got := UsageRows(st, false); !slices.Equal(got, want) {
		t.Errorf("rows:\n got %v\nwant %v", got, want)
	}
	total := UsageRow{Name: "total", In: "28.6M", Out: "143.7k", Cost: "$19.63"}
	if got := UsageRows(st, true); !slices.Equal(got, append(want, total)) {
		t.Errorf("rows with the total:\n got %v\nwant %v", got, append(want, total))
	}

	// With no sidekick bound, it has no row. A harness that reported tokens
	// and no cost leaves the cost unknown, not free.
	st.Bindings.Sidekick = nil
	st.Usage = map[string]harness.Usage{profile.Lead: {InputTokens: 1500, OutputTokens: 200}}
	want = []UsageRow{
		{Name: "lead", In: "1.5k", Out: "200", Cost: Unknown},
		{Name: "reviewer", In: Unknown, Out: Unknown, Cost: Unknown},
		{Name: "total", In: "1.5k", Out: "200", Cost: Unknown},
	}
	if got := UsageRows(st, true); !slices.Equal(got, want) {
		t.Errorf("no sidekick, no cost:\n got %v\nwant %v", got, want)
	}

	// Before any turn has finished, every figure is unknown.
	st.Usage = nil
	for _, r := range UsageRows(st, true) {
		if r.In != Unknown || r.Out != Unknown || r.Cost != Unknown {
			t.Errorf("no turn yet: %v", r)
		}
	}
}
