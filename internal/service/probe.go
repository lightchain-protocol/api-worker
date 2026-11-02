package service

import (
	"context"
	"sync"
	"time"
)

// apiProbeInterval is how often the heartbeat re-checks an inference API.
// The heartbeat itself runs every HEARTBEAT_INTERVAL (10s by default), and
// listing an API's models can return hundreds of kilobytes, so a result is
// reused for this long.
const apiProbeInterval = time.Minute

// cachedProbe wraps probe so it runs at most once per ttl; calls in between
// return the last result. A failed probe is cached too: the heartbeat then
// reports the API unreachable until the next check, not on every other tick.
func cachedProbe(ttl time.Duration, probe func(context.Context) error) func(context.Context) error {
	var (
		mu      sync.Mutex
		checked time.Time
		last    error
	)
	return func(ctx context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		if !checked.IsZero() && time.Since(checked) < ttl {
			return last
		}
		last = probe(ctx)
		checked = time.Now()
		return last
	}
}
