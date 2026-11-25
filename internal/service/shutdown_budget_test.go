package service

import (
	"testing"
	"time"
)

// One SHUTDOWN_TIMEOUT covers the whole stop: the jobs' drain ends early
// enough to leave the teardown its share, and the teardown ends on the budget.
func TestShutdownDeadlines_OneBudget(t *testing.T) {
	sig := time.Unix(1000, 0)
	for budget, wantDrain := range map[time.Duration]time.Duration{
		240 * time.Second: 230 * time.Second,
		30 * time.Second:  20 * time.Second,
		4 * time.Second:   2 * time.Second,
	} {
		drain, teardown := shutdownDeadlines(sig, budget)
		if got := drain.Sub(sig); got != wantDrain {
			t.Errorf("budget %v: drain ends after %v, want %v", budget, got, wantDrain)
		}
		if got := teardown.Sub(sig); got != budget {
			t.Errorf("budget %v: teardown ends after %v, want the budget", budget, got)
		}
	}
}
