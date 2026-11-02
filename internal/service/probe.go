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

// cachedProbe wraps probe so a success is reused for ttl. A failure is not
// cached: the next call checks again, so a blip (or a slow first check at
// startup) reports the API unreachable for one heartbeat, not for ttl.
func cachedProbe(ttl time.Duration, probe func(context.Context) error) func(context.Context) error {
	var (
		mu sync.Mutex
		ok time.Time // last success; zero = none, or the last check failed
	)
	return func(ctx context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		if !ok.IsZero() && time.Since(ok) < ttl {
			return nil
		}
		if err := probe(ctx); err != nil {
			ok = time.Time{}
			return err
		}
		ok = time.Now()
		return nil
	}
}
