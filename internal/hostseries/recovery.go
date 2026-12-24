package hostseries

// RecoveryMemory describes only the two sampled page-counter differences.
// Zero is a predeclared reference for this observation, not an idle gate.
// Neither the minute-scale load average nor missing readings prove recovery.
func RecoveryMemory(p PhaseSummary) string {
	for _, c := range []CounterSummary{p.Pageouts, p.Swapouts} {
		if c.Status == Complete && c.Delta != nil && *c.Delta > 0 {
			return "activity_observed"
		}
	}
	if p.Pageouts.Status == Complete && p.Swapouts.Status == Complete &&
		p.Pageouts.Delta != nil && p.Swapouts.Delta != nil {
		return "no_increase_observed"
	}
	return "unknown"
}
