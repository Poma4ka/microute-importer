package main

import (
	"testing"
	"time"
)

func TestNextWait(t *testing.T) {
	const interval = 6 * time.Minute
	backoff := retryInterval
	var got []time.Duration
	for range 5 {
		var wait time.Duration
		wait, backoff = nextWait(false, backoff, interval)
		got = append(got, wait)
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, interval, interval}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("failure waits = %v, want %v", got, want)
		}
	}

	wait, backoff := nextWait(true, backoff, interval)
	if wait != interval || backoff != retryInterval {
		t.Fatalf("success: wait=%s backoff=%s", wait, backoff)
	}
}
