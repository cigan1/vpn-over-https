package retry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBackoffSchedule(t *testing.T) {
	p := Default()
	want := []time.Duration{1, 2, 5, 15, 30, 60, 120, 300, 300, 300}
	for i, w := range want {
		if got := p.Delay(i); got != w*time.Second {
			t.Errorf("delay %d = %v, want %v", i, got, w*time.Second)
		}
	}
}

func TestSuccessStopsTheLoop(t *testing.T) {
	p := Default()
	fails := 2
	attempts, err := p.Run(context.Background(), func(time.Duration) {}, func(int) error {
		if fails > 0 {
			fails--
			return errors.New("not yet")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
}

func TestExhaustionReportsTheAttemptCountAndLastError(t *testing.T) {
	p := Default()
	p.Limit = 4
	last := errors.New("still down")
	attempts, err := p.Run(context.Background(), func(time.Duration) {}, func(int) error {
		return last
	})
	if attempts != 4 {
		t.Errorf("attempts = %d, want 4", attempts)
	}
	if !errors.Is(err, last) {
		t.Errorf("err = %v, want the last error", err)
	}
}

func TestCancellationStopsBetweenAttempts(t *testing.T) {
	p := Default()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	attempts, err := p.Run(ctx, func(time.Duration) {}, func(int) error {
		return errors.New("x")
	})
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
