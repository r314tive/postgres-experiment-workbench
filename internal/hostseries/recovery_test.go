package hostseries

import "testing"

func TestRecoveryMemory(t *testing.T) {
	zero, one := uint64(0), uint64(1)
	ok := CounterSummary{Status: Complete, Delta: &zero}
	active := CounterSummary{Status: Complete, Delta: &one}
	for _, c := range []struct {
		page, swap CounterSummary
		status     string
	}{
		{ok, ok, "no_increase_observed"},
		{CounterSummary{Status: Incomplete}, active, "activity_observed"},
		{ok, CounterSummary{Status: Unavailable}, "unknown"},
		{CounterSummary{Status: CounterReset}, ok, "unknown"},
		{CounterSummary{}, CounterSummary{}, "unknown"},
	} {
		if got := RecoveryMemory(PhaseSummary{Pageouts: c.page, Swapouts: c.swap}); got != c.status {
			t.Errorf("%+v: %s", c, got)
		}
	}
}
