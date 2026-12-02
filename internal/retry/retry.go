// Package retry holds the reconnect policy.
//
// The client retries a dropped tunnel on a geometric backoff and then holds at a
// ceiling. The schedule is data, not code sprinkled through the loop, so the
// numbers can be asserted directly.
package retry

import (
	"context"
	"time"
)

// Policy is the retry schedule.
type Policy struct {
	// Delays is the wait before each attempt. The last value repeats forever.
	Delays []time.Duration
	// Limit is the number of attempts before the loop reports failure. Zero
	// means keep going.
	Limit int
}

// Default is the schedule the client ships with: quick recovery from a blip,
// then a five minute ceiling so a blocked endpoint is not hammered.
func Default() Policy {
	return Policy{
		Delays: []time.Duration{
			1 * time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second,
			30 * time.Second, 60 * time.Second, 120 * time.Second, 300 * time.Second,
		},
		Limit: 8,
	}
}

// Delay returns the wait before the given attempt, counting from 0.
func (p Policy) Delay(attempt int) time.Duration {
	if len(p.Delays) == 0 {
		return 0
	}
	if attempt < len(p.Delays) {
		return p.Delays[attempt]
	}
	return p.Delays[len(p.Delays)-1]
}

// Run calls fn until it succeeds, the limit is reached, or ctx is cancelled.
//
// It returns the number of attempts made and the last error, so a caller can
// report "failed after 4 attempts" rather than a bare failure.
func (p Policy) Run(ctx context.Context, sleep func(time.Duration), fn func(attempt int) error) (attempts int, err error) {
	for {
		attempts++
		if err = fn(attempts - 1); err == nil {
			return attempts, nil
		}
		if p.Limit > 0 && attempts >= p.Limit {
			return attempts, err
		}
		select {
		case <-ctx.Done():
			return attempts, ctx.Err()
		default:
		}
		if sleep != nil {
			sleep(p.Delay(attempts - 1))
		}
	}
}
